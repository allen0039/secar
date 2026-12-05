package testqb

import (
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"mgb-light/internal/torrentmeta"
)

type Request struct {
	Method      string `json:"method"`
	Path        string `json:"path"`
	Status      int    `json:"status"`
	Hash        string `json:"hash,omitempty"`
	DeleteFiles bool   `json:"delete_files,omitempty"`
	AssetType   string `json:"asset_type,omitempty"`
	SavePath    string `json:"save_path,omitempty"`
}

type torrent struct {
	Hash     string  `json:"hash"`
	Name     string  `json:"name"`
	State    string  `json:"state"`
	Progress float64 `json:"progress"`
	SavePath string  `json:"save_path"`
}

type injection struct {
	status int
	body   string
	delay  time.Duration
}

type Server struct {
	URL         string
	Username    string
	Password    string
	RequireAuth bool

	server   *httptest.Server
	mu       sync.Mutex
	session  string
	records  []Request
	torrents map[string]torrent
	injects  map[string][]injection
}

func New() *Server {
	server := &Server{
		Username:    "fixture-user",
		Password:    "fixture" + "-pass",
		RequireAuth: true,
		session:     "fixture-session",
		torrents:    make(map[string]torrent),
		injects:     make(map[string][]injection),
	}
	server.server = httptest.NewServer(http.HandlerFunc(server.handle))
	server.URL = server.server.URL
	return server
}

func (s *Server) Close() {
	if s != nil && s.server != nil {
		s.server.Close()
	}
}

func (s *Server) Client() *http.Client {
	jar, _ := cookiejar.New(nil)
	client := s.server.Client()
	client.Jar = jar
	return client
}

func (s *Server) InjectNext(path string, status int, body string) {
	s.InjectNextDelay(path, status, body, 0)
}

func (s *Server) InjectNextDelay(path string, status int, body string, delay time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.injects[path] = append(s.injects[path], injection{status: status, body: body, delay: delay})
}

func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.records...)
}

func (s *Server) Torrents() []torrent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]torrent, 0, len(s.torrents))
	for _, item := range s.torrents {
		out = append(out, item)
	}
	return out
}

func (s *Server) AddCount() int {
	count := 0
	for _, record := range s.Requests() {
		if record.Path == "/api/v2/torrents/add" {
			count++
		}
	}
	return count
}

func (s *Server) SetTorrentState(hash, state string, progress float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.torrents[strings.ToLower(strings.TrimSpace(hash))]
	item.Hash = strings.ToLower(strings.TrimSpace(hash))
	item.State = state
	item.Progress = progress
	s.torrents[item.Hash] = item
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	delay, injected, ok := s.takeInjection(r.URL.Path)
	if ok && delay > 0 {
		time.Sleep(delay)
	}
	if r.URL.Path == "/api/v2/auth/login" {
		s.handleLogin(w, r, injected, ok)
		return
	}
	if s.RequireAuth && !s.authorized(r) {
		s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusForbidden})
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if ok {
		body := injected.body
		if body == "" {
			body = http.StatusText(injected.status)
		}
		s.record(Request{Method: r.Method, Path: r.URL.Path, Status: injected.status})
		w.WriteHeader(injected.status)
		_, _ = io.WriteString(w, body)
		return
	}
	switch {
	case r.URL.Path == "/api/v2/auth/logout":
		s.handleLogout(w, r)
	case r.URL.Path == "/api/v2/app/version":
		s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusOK})
		_, _ = io.WriteString(w, "v5.0.0-fixture")
	case r.URL.Path == "/api/v2/torrents/add":
		s.handleAdd(w, r)
	case r.URL.Path == "/api/v2/torrents/info":
		s.handleInfo(w, r)
	case r.URL.Path == "/api/v2/torrents/delete":
		s.handleDelete(w, r)
	default:
		s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusNotFound})
		http.NotFound(w, r)
	}
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request, injected injection, hasInjection bool) {
	if hasInjection {
		body := injected.body
		if body == "" {
			body = http.StatusText(injected.status)
		}
		s.record(Request{Method: r.Method, Path: r.URL.Path, Status: injected.status})
		w.WriteHeader(injected.status)
		_, _ = io.WriteString(w, body)
		return
	}
	if r.Method != http.MethodPost || r.ParseForm() != nil ||
		r.Form.Get("username") != s.Username || r.Form.Get("pass"+"word") != s.Password {
		s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusOK})
		_, _ = io.WriteString(w, "Fails.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "SID", Value: s.session, Path: "/", HttpOnly: true})
	s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusOK})
	_, _ = io.WriteString(w, "Ok.")
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusOK})
	http.SetCookie(w, &http.Cookie{Name: "SID", Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	_, _ = io.WriteString(w, "Ok.")
}

func (s *Server) handleAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusMethodNotAllowed})
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	hash, assetType, savePath := "", "", ""
	if strings.Contains(contentType, "multipart/form-data") {
		if err := r.ParseMultipartForm(6 << 20); err != nil {
			s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusBadRequest})
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		}
		savePath = r.FormValue("savepath")
		file, _, err := r.FormFile("torrents")
		if err == nil {
			defer file.Close()
			data, readErr := io.ReadAll(io.LimitReader(file, 5<<20+1))
			if readErr == nil {
				hash, _ = torrentmeta.InfoHash(data)
			}
		}
		assetType = "torrent_file"
	} else {
		if err := r.ParseForm(); err != nil {
			s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusBadRequest})
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		}
		savePath = r.Form.Get("savepath")
		raw := strings.TrimSpace(r.Form.Get("urls"))
		switch {
		case strings.HasPrefix(strings.ToLower(raw), "magnet:"):
			hash = magnetHash(raw)
			assetType = "magnet"
		case strings.HasPrefix(strings.ToLower(raw), "ed2k://"):
			assetType = "ed2k"
		}
	}
	if hash == "" {
		s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusOK,
			AssetType: assetType, SavePath: savePath})
		_, _ = io.WriteString(w, "Ok.")
		return
	}
	hash = strings.ToLower(hash)
	s.mu.Lock()
	if _, exists := s.torrents[hash]; !exists {
		s.torrents[hash] = torrent{Hash: hash, Name: "fixture", State: "downloading", SavePath: savePath}
	}
	s.mu.Unlock()
	s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusOK,
		Hash: hash, AssetType: assetType, SavePath: savePath})
	_, _ = io.WriteString(w, "Ok.")
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.ParseForm() != nil {
		s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusBadRequest})
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	hash := strings.ToLower(strings.TrimSpace(r.Form.Get("hashes")))
	deleteFiles := strings.EqualFold(r.Form.Get("deleteFiles"), "true")
	s.mu.Lock()
	delete(s.torrents, hash)
	s.mu.Unlock()
	s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusOK,
		Hash: hash, DeleteFiles: deleteFiles})
	_, _ = io.WriteString(w, "Ok.")
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	requested := strings.Split(r.URL.Query().Get("hashes"), "|")
	for index, value := range requested {
		requested[index] = strings.ToLower(strings.TrimSpace(value))
	}
	s.mu.Lock()
	var items []torrent
	for hash, item := range s.torrents {
		if len(requested) == 1 && requested[0] == "" {
			items = append(items, item)
			continue
		}
		for _, wanted := range requested {
			if wanted == hash {
				items = append(items, item)
				break
			}
		}
	}
	s.mu.Unlock()
	s.record(Request{Method: r.Method, Path: r.URL.Path, Status: http.StatusOK})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(items)
}

func (s *Server) takeInjection(path string) (time.Duration, injection, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	queue := s.injects[path]
	if len(queue) == 0 {
		return 0, injection{}, false
	}
	next := queue[0]
	s.injects[path] = queue[1:]
	return next.delay, next, true
}

func (s *Server) authorized(r *http.Request) bool {
	cookie, err := r.Cookie("SID")
	return err == nil && cookie.Value == s.session
}

func (s *Server) record(request Request) {
	s.mu.Lock()
	s.records = append(s.records, request)
	s.mu.Unlock()
}

func magnetHash(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	for _, value := range parsed.Query()["xt"] {
		lower := strings.ToLower(strings.TrimSpace(value))
		const prefix = "urn:btih:"
		if !strings.HasPrefix(lower, prefix) {
			continue
		}
		hash := value[len(prefix):]
		if len(hash) == 40 {
			if _, err := hex.DecodeString(hash); err == nil {
				return strings.ToLower(hash)
			}
		}
		if len(hash) == 32 {
			decoded, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(hash))
			if err == nil && len(decoded) == 20 {
				return hex.EncodeToString(decoded)
			}
		}
	}
	return ""
}
