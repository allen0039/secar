package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"mgb-light/internal/api"
	"mgb-light/internal/store"
	"mgb-light/web"
)

const (
	sessionCookieName   = "mgb_session"
	sessionTTL          = 30 * 24 * time.Hour
	loginCSRFCookieName = "mgb_login_csrf"
	loginCSRFTTL        = 15 * time.Minute
	// credentialSettingKey stores the rotated web-login credentials encrypted at
	// rest through store.SaveSetting. The record holds a bcrypt hash, never the
	// plaintext password.
	credentialSettingKey = "auth.credentials.v1"
	minAccountPassword   = 8
	maxAccountPassword   = 72 // bcrypt input limit in bytes
)

type sessionClaims struct {
	Username string `json:"u"`
	Expires  int64  `json:"e"`
}

type loginPageData struct {
	Next      string
	Username  string
	Error     string
	CSRFToken string
}

// storedCredential is the persisted form of the web login. Only the username
// and a bcrypt hash are stored; the hash remains secret inside the encrypted
// settings blob and is never included in API responses or logs.
type storedCredential struct {
	Username     string `json:"username"`
	PasswordHash string `json:"password_hash"`
	UpdatedAt    string `json:"updated_at,omitempty"`
}

// credentialStore is the subset of *store.Store needed to persist rotated
// credentials. Tests supply an in-memory implementation.
type credentialStore interface {
	LoadSetting(ctx context.Context, key string) ([]byte, bool, error)
	SaveSetting(ctx context.Context, key string, value []byte, isSecret bool) error
}

type sessionAuth struct {
	mu           sync.RWMutex
	username     string
	password     string
	passwordHash string
	key          []byte
	store        credentialStore
	template     *template.Template
	now          func() time.Time
}

func newSessionAuth(username, password string) (*sessionAuth, error) {
	page, err := template.New("login").ParseFS(web.Files, "login/index.html")
	if err != nil {
		return nil, fmt.Errorf("parse login page: %w", err)
	}
	return &sessionAuth{
		username: username,
		password: password,
		key:      deriveSessionKey(username, password),
		template: page,
		now:      time.Now,
	}, nil
}

// deriveSessionKey binds the signed session cookie to the current username and
// credential material. Rotating either value invalidates every existing cookie,
// which is exactly the "log in again" behavior we want after an account change.
func deriveSessionKey(username, secret string) []byte {
	keyMAC := hmac.New(sha256.New, []byte("mgb-light session v1"))
	_, _ = keyMAC.Write([]byte(username))
	_, _ = keyMAC.Write([]byte{0})
	_, _ = keyMAC.Write([]byte(secret))
	return keyMAC.Sum(nil)
}

// SetStore attaches the encrypted settings store used to persist rotated
// credentials. Without a store the account card can display the username but
// refuses updates instead of pretending they were saved.
func (a *sessionAuth) SetStore(credentials credentialStore) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.store = credentials
}

// Username returns the currently effective login name. It is safe to call from
// HTTP handlers while a credential rotation is in flight.
func (a *sessionAuth) Username() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.username
}

// LoadStoredCredential applies credentials persisted by an earlier update. A
// missing record is not an error: the environment-provided login stays active.
func (a *sessionAuth) LoadStoredCredential(ctx context.Context) error {
	a.mu.RLock()
	st := a.store
	a.mu.RUnlock()
	record, err := loadStoredCredential(ctx, st)
	if err != nil || record == nil {
		return err
	}
	return a.applyStoredCredential(record)
}

func loadStoredCredential(ctx context.Context, st credentialStore) (*storedCredential, error) {
	if st == nil {
		return nil, nil
	}
	data, _, err := st.LoadSetting(ctx, credentialSettingKey)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || store.IsMissingRelation(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("load stored credentials: %w", err)
	}
	var record storedCredential
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, errors.New("decode stored credentials")
	}
	if strings.TrimSpace(record.Username) == "" || strings.TrimSpace(record.PasswordHash) == "" {
		return nil, errors.New("stored credentials are incomplete")
	}
	return &record, nil
}

func (a *sessionAuth) applyStoredCredential(record *storedCredential) error {
	if err := validateAccountUsername(strings.TrimSpace(record.Username)); err != nil {
		return errors.New("stored credentials contain an invalid username")
	}
	if _, err := bcrypt.Cost([]byte(record.PasswordHash)); err != nil {
		return errors.New("stored credentials contain an invalid password hash")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.username = strings.TrimSpace(record.Username)
	a.password = ""
	a.passwordHash = record.PasswordHash
	a.key = deriveSessionKey(a.username, a.passwordHash)
	return nil
}

// UpdateCredentials verifies the current password, validates the new
// values, persists a bcrypt hash and rotates the session signing key. The key
// rotation invalidates every existing session cookie, including the caller's,
// so the UI must send the browser back to the login page.
//
// The username and password can be changed independently; at least one
// must differ from the current credentials. An empty new password means "keep
// the current password" and is re-hashed from the verified current value so the
// stored record always contains a hash.
func (a *sessionAuth) UpdateCredentials(ctx context.Context, currentPassword, newUsername, newPassword string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.verifyLocked(a.username, currentPassword) {
		return api.ErrCurrentPasswordIncorrect
	}
	username := strings.TrimSpace(newUsername)
	if username != "" {
		if err := validateAccountUsername(username); err != nil {
			return err
		}
	} else {
		username = a.username
	}
	passwordChanged := newPassword != ""
	if passwordChanged {
		if err := validateAccountPassword(username, newPassword); err != nil {
			return err
		}
	}
	usernameChanged := username != a.username
	if !usernameChanged && !passwordChanged {
		return api.ErrAccountUnchanged
	}
	if !usernameChanged && a.verifyLocked(a.username, newPassword) {
		// Re-submitting the existing password is not a change either.
		return api.ErrAccountUnchanged
	}
	if a.store == nil {
		return errors.New("credential storage is unavailable")
	}
	secret := newPassword
	if secret == "" {
		secret = currentPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.DefaultCost)
	if err != nil {
		return errors.New("hash new password")
	}
	record := storedCredential{
		Username:     username,
		PasswordHash: string(hash),
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return errors.New("encode stored credentials")
	}
	if err := a.store.SaveSetting(ctx, credentialSettingKey, encoded, true); err != nil {
		return fmt.Errorf("save stored credentials: %w", err)
	}
	a.username = username
	a.password = ""
	a.passwordHash = string(hash)
	a.key = deriveSessionKey(username, a.passwordHash)
	return nil
}

func validateAccountUsername(username string) error {
	if username == "" || utf8.RuneCountInString(username) > 64 {
		return api.ErrInvalidAccountUsername
	}
	for _, r := range username {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return api.ErrInvalidAccountUsername
		}
	}
	return nil
}

func validateAccountPassword(username, password string) error {
	if len(password) < minAccountPassword || len(password) > maxAccountPassword {
		return api.ErrInvalidAccountPassword
	}
	hasLetter, hasDigit, hasSymbol := false, false, false
	for _, r := range password {
		switch {
		case unicode.IsControl(r):
			return api.ErrInvalidAccountPassword
		case unicode.IsLetter(r):
			hasLetter = true
		case unicode.IsDigit(r):
			hasDigit = true
		case !unicode.IsSpace(r):
			hasSymbol = true
		}
	}
	classes := 0
	for _, present := range []bool{hasLetter, hasDigit, hasSymbol} {
		if present {
			classes++
		}
	}
	if classes < 2 && utf8.RuneCountInString(password) < 12 {
		return api.ErrInvalidAccountPassword
	}
	if strings.EqualFold(password, username) {
		return api.ErrInvalidAccountPassword
	}
	return nil
}

func (a *sessionAuth) verify(username, password string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.verifyLocked(username, password)
}

// verifyLocked is called with a.mu held. It always performs both comparisons so
// a wrong username does not short-circuit the password check.
func (a *sessionAuth) verifyLocked(username, password string) bool {
	userMatch := subtle.ConstantTimeCompare([]byte(username), []byte(a.username)) == 1
	passMatch := false
	if a.passwordHash != "" {
		passMatch = bcrypt.CompareHashAndPassword([]byte(a.passwordHash), []byte(password)) == nil
	} else {
		passMatch = subtle.ConstantTimeCompare([]byte(password), []byte(a.password)) == 1
	}
	return userMatch && passMatch
}

func (a *sessionAuth) wrap(next http.Handler, webhookExempt func() bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if webhookExempt != nil && webhookExempt() && r.Method == http.MethodPost && r.URL.Path == "/emby/webhook" {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/internal/healthz" && isLoopbackRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		switch r.URL.Path {
		case "/login":
			a.handleLogin(w, r)
			return
		case "/logout":
			a.handleLogout(w, r)
			return
		}
		authenticated := a.cookieValid(r)
		if !authenticated && a.basicAuthValid(r) {
			authenticated = true
			if isHTMLNavigation(r) {
				a.setSessionCookie(w, r)
			}
		}
		if authenticated {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			a.renderLogin(w, r, http.StatusOK, loginPageData{Next: "/"})
			return
		}
		a.reject(w, r)
	})
}

func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = strings.Trim(r.RemoteAddr, "[]")
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (a *sessionAuth) handleLogin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		next := safeNext(r.URL.Query().Get("next"))
		if a.cookieValid(r) || a.basicAuthValid(r) {
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		a.renderLogin(w, r, http.StatusOK, loginPageData{Next: next})
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if err := r.ParseForm(); err != nil {
			a.renderLogin(w, r, http.StatusBadRequest, loginPageData{
				Next:  safeNext(r.FormValue("next")),
				Error: "登录请求格式不正确，请重试。",
			})
			return
		}
		if !loginOriginAllowed(r) {
			a.renderLogin(w, r, http.StatusForbidden, loginPageData{
				Next:  safeNext(r.PostForm.Get("next")),
				Error: "跨站登录请求已被拒绝，请从管理台重新登录。",
			})
			return
		}
		if !a.loginCSRFValid(r) {
			a.renderLogin(w, r, http.StatusForbidden, loginPageData{
				Next:  safeNext(r.PostForm.Get("next")),
				Error: "登录请求已过期，请刷新页面后重试。",
			})
			return
		}
		username := r.PostForm.Get("username")
		password := r.PostForm.Get("password")
		next := safeNext(r.PostForm.Get("next"))
		if !a.verify(username, password) {
			a.renderLogin(w, r, http.StatusUnauthorized, loginPageData{
				Next:     next,
				Username: username,
				Error:    "用户名或密码不正确。",
			})
			return
		}
		a.setSessionCookie(w, r)
		a.clearLoginCSRFCookie(w, r)
		http.Redirect(w, r, next, http.StatusSeeOther)
	default:
		w.Header().Set("Allow", "GET, HEAD, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a *sessionAuth) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !loginOriginAllowed(r) {
		http.Error(w, "cross-origin logout rejected", http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
	a.clearLoginCSRFCookie(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (a *sessionAuth) renderLogin(w http.ResponseWriter, r *http.Request, status int, data loginPageData) {
	token, err := newLoginCSRFToken()
	if err != nil {
		http.Error(w, "login page unavailable", http.StatusInternalServerError)
		return
	}
	data.CSRFToken = token
	a.setLoginCSRFCookie(w, r, token)

	var body bytes.Buffer
	if err := a.template.ExecuteTemplate(&body, "index.html", data); err != nil {
		http.Error(w, "login page unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_, _ = w.Write(body.Bytes())
}

func newLoginCSRFToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func (a *sessionAuth) setLoginCSRFCookie(w http.ResponseWriter, r *http.Request, token string) {
	now := a.now()
	http.SetCookie(w, &http.Cookie{
		Name:     loginCSRFCookieName,
		Value:    token,
		Path:     "/login",
		MaxAge:   int(loginCSRFTTL.Seconds()),
		Expires:  now.Add(loginCSRFTTL),
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *sessionAuth) clearLoginCSRFCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     loginCSRFCookieName,
		Value:    "",
		Path:     "/login",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *sessionAuth) loginCSRFValid(r *http.Request) bool {
	cookie, err := r.Cookie(loginCSRFCookieName)
	if err != nil || len(cookie.Value) < 32 {
		return false
	}
	formToken := r.PostForm.Get("csrf_token")
	if len(formToken) < 32 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(formToken), []byte(cookie.Value)) == 1
}

func (a *sessionAuth) reject(w http.ResponseWriter, r *http.Request) {
	if isHTMLNavigation(r) {
		next := ""
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			next = r.URL.RequestURI()
		}
		target := "/login"
		if next != "" {
			target += "?next=" + url.QueryEscape(next)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":{"code":"auth_required","message":"登录已失效，请重新登录"}}`))
}

func (a *sessionAuth) cookieValid(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	claims, ok := a.parseSession(cookie.Value)
	if !ok {
		return false
	}
	return claims.Expires > a.now().Unix() &&
		subtle.ConstantTimeCompare([]byte(claims.Username), []byte(a.Username())) == 1
}

func (a *sessionAuth) basicAuthValid(r *http.Request) bool {
	username, password, ok := r.BasicAuth()
	if !ok {
		return false
	}
	return a.verify(username, password)
}

func (a *sessionAuth) setSessionCookie(w http.ResponseWriter, r *http.Request) {
	now := a.now()
	username := a.Username()
	payload, err := json.Marshal(sessionClaims{
		Username: username,
		Expires:  now.Add(sessionTTL).Unix(),
	})
	if err != nil {
		return
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    encoded + "." + a.sign(encoded),
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		Expires:  now.Add(sessionTTL),
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *sessionAuth) parseSession(token string) (sessionClaims, bool) {
	var claims sessionClaims
	if len(token) > 2048 {
		return claims, false
	}
	encoded, signature, ok := strings.Cut(token, ".")
	if !ok || encoded == "" || signature == "" {
		return claims, false
	}
	if !hmac.Equal([]byte(signature), []byte(a.sign(encoded))) {
		return claims, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return claims, false
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return claims, false
	}
	if claims.Username == "" || claims.Expires == 0 {
		return claims, false
	}
	return claims, true
}

func (a *sessionAuth) sign(payload string) string {
	a.mu.RLock()
	key := append([]byte(nil), a.key...)
	a.mu.RUnlock()
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func isHTMLNavigation(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if r.URL.Path == "/healthz" ||
		r.URL.Path == "/internal/healthz" ||
		strings.HasPrefix(r.URL.Path, "/api/") ||
		strings.HasPrefix(r.URL.Path, "/covers/") {
		return false
	}
	if r.URL.Path == "/" {
		return true
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html")
}

func sameOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" {
		return false
	}
	return strings.EqualFold(parsed.Host, r.Host)
}

func loginOriginAllowed(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" || strings.EqualFold(origin, "null") {
		return true
	}
	return sameOrigin(r)
}

func safeNext(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") ||
		strings.ContainsAny(raw, "\\\r\n") {
		return "/"
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" {
		return "/"
	}
	if parsed.Path == "/login" || parsed.Path == "/logout" {
		return "/"
	}
	return raw
}

func requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	forwarded := strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")
	return len(forwarded) > 0 && strings.EqualFold(strings.TrimSpace(forwarded[0]), "https")
}
