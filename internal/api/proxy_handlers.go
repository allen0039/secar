package api

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"mgb-light/internal/app"
	"mgb-light/internal/fetch"
	"mgb-light/internal/proxy"
)

type proxySourceView struct {
	Mode              string `json:"mode"`
	URL               string `json:"url"`
	CredentialPresent bool   `json:"credential_present"`
}

type proxyView struct {
	Enabled           bool                       `json:"enabled"`
	URL               string                     `json:"url"`
	CredentialPresent bool                       `json:"credential_present"`
	NoProxy           []string                   `json:"no_proxy"`
	ConnectTimeout    string                     `json:"connect_timeout"`
	RequestTimeout    string                     `json:"request_timeout"`
	Sources           map[string]proxySourceView `json:"sources"`
	ConfigSource      string                     `json:"config_source"`
	Locked            bool                       `json:"locked"`
	LoadWarning       bool                       `json:"load_warning"`
	Revision          uint64                     `json:"revision"`
	CSRFToken         string                     `json:"csrf_token,omitempty"`
}

type proxySourceUpdate struct {
	Mode string `json:"mode"`
	URL  string `json:"url"`
}

type proxyUpdate struct {
	Enabled         bool                         `json:"enabled"`
	URL             string                       `json:"url"`
	NoProxy         []string                     `json:"no_proxy"`
	ConnectTimeout  string                       `json:"connect_timeout"`
	RequestTimeout  string                       `json:"request_timeout"`
	Sources         map[string]proxySourceUpdate `json:"sources"`
	TestBeforeApply bool                         `json:"test_before_apply"`
}

func (s *Server) getProxySettings(w http.ResponseWriter, r *http.Request) {
	token := s.ensureCSRF(w, r)
	writeJSON(w, http.StatusOK, s.proxyView(token))
}

func (s *Server) putProxySettings(w http.ResponseWriter, r *http.Request) {
	if s.App.ProxyManager.Locked() {
		writeError(w, http.StatusLocked, "proxy_locked", "proxy settings are locked by MGB_PROXY_LOCK")
		return
	}
	var update proxyUpdate
	if err := decodeJSON(w, r, &update); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid proxy settings body")
		return
	}
	next, err := s.settingsFromUpdate(update)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_proxy_config", err.Error())
		return
	}
	snapshot, err := s.App.ProxyManager.Save(r.Context(), next, update.TestBeforeApply, s.Probe)
	if err != nil {
		switch {
		case errors.Is(err, proxy.ErrLocked):
			writeError(w, http.StatusLocked, "proxy_locked", "proxy settings are locked by MGB_PROXY_LOCK")
		case errors.Is(err, proxy.ErrInvalidConfig):
			writeError(w, http.StatusBadRequest, "invalid_proxy_config", err.Error())
		case errors.Is(err, proxy.ErrProbeFailed):
			writeError(w, http.StatusBadGateway, "proxy_test_failed", sanitizeProbeError(err))
		default:
			s.internalError(w, err)
		}
		return
	}
	token := s.ensureCSRF(w, r)
	view := s.proxyView(token)
	view.Revision = snapshot.Revision
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) testProxySettings(w http.ResponseWriter, r *http.Request) {
	var update proxyUpdate
	if err := decodeJSON(w, r, &update); err != nil && !errors.Is(err, io.EOF) {
		writeRequestError(w, err, "invalid_json", "invalid proxy settings body")
		return
	}
	var settings proxy.Settings
	if update.URL == "" && len(update.Sources) == 0 {
		settings = s.App.ProxyManager.Settings()
	} else {
		var err error
		settings, err = s.settingsFromUpdate(update)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_proxy_config", err.Error())
			return
		}
	}
	start := time.Now()
	probe := s.Probe
	if probe == nil {
		probe = s.App.ProbeSettings
	}
	if err := probe(r.Context(), settings); err != nil {
		writeError(w, http.StatusBadGateway, "proxy_test_failed", sanitizeProbeError(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"target":     "fixed_avfan_probe",
		"latency_ms": time.Since(start).Milliseconds(),
	})
}

func (s *Server) resetProxySettings(w http.ResponseWriter, r *http.Request) {
	if s.App.ProxyManager.Locked() {
		writeError(w, http.StatusLocked, "proxy_locked", "proxy settings are locked by MGB_PROXY_LOCK")
		return
	}
	if _, err := s.App.ProxyManager.Reset(r.Context()); err != nil {
		s.internalError(w, err)
		return
	}
	token := s.ensureCSRF(w, r)
	writeJSON(w, http.StatusOK, s.proxyView(token))
}

// proxyConnectivityRequest carries only a catalog target id plus an optional
// unsaved draft. No URL is accepted here: the target id is the whole SSRF
// boundary, so an unknown id is rejected rather than fetched.
type proxyConnectivityRequest struct {
	Target string       `json:"target"`
	Draft  *proxyUpdate `json:"draft,omitempty"`
}

func (s *Server) getProxyTargets(w http.ResponseWriter, r *http.Request) {
	token := s.ensureCSRF(w, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"targets":    s.App.ConnectivityTargets(),
		"csrf_token": token,
	})
}

func (s *Server) probeProxyConnectivity(w http.ResponseWriter, r *http.Request) {
	var request proxyConnectivityRequest
	if err := decodeJSON(w, r, &request); err != nil && !errors.Is(err, io.EOF) {
		writeRequestError(w, err, "invalid_json", "invalid connectivity probe body")
		return
	}
	if strings.TrimSpace(request.Target) == "" {
		writeError(w, http.StatusBadRequest, "invalid_target", "target is required")
		return
	}
	// A locked deployment must never let a client test a proxy that is not the
	// one actually in force, so the draft is ignored there.
	settings := s.App.ProxyManager.Settings()
	if !s.App.ProxyManager.Locked() && request.Draft != nil {
		candidate, err := s.settingsFromUpdate(*request.Draft)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_proxy_config", err.Error())
			return
		}
		settings = candidate
	}
	probe := s.ConnectivityProbe
	if probe == nil {
		probe = s.App.ProbeConnectivity
	}
	result, err := probe(r.Context(), settings, request.Target)
	if err != nil {
		if errors.Is(err, app.ErrUnknownConnectivityTarget) {
			writeError(w, http.StatusBadRequest, "invalid_target", "unknown connectivity target")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_proxy_config", err.Error())
		return
	}
	// An unreachable site is still a successful measurement: the dialog renders
	// the red row from status/message instead of an error envelope.
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) proxyView(token string) proxyView {
	settings := s.App.ProxyManager.Settings()
	current := s.App.ProxyManager.Registry().Current()
	view := proxyView{
		Enabled:           settings.Enabled,
		URL:               proxy.RedactURL(settings.URL),
		CredentialPresent: proxy.CredentialPresent(settings.URL),
		NoProxy:           append([]string(nil), settings.NoProxy...),
		ConnectTimeout:    settings.ConnectTimeout.String(),
		RequestTimeout:    settings.RequestTimeout.String(),
		Sources:           make(map[string]proxySourceView),
		ConfigSource:      s.App.ProxyManager.Origin(),
		Locked:            s.App.ProxyManager.Locked(),
		LoadWarning:       s.App.ProxyManager.LoadError() != nil,
		CSRFToken:         token,
	}
	if current != nil {
		view.Revision = current.Revision
	}
	for name, source := range settings.Sources {
		sourceURL := source.URL
		if source.Mode == proxy.ModeInherit {
			sourceURL = settings.URL
		}
		view.Sources[name] = proxySourceView{
			Mode:              source.Mode,
			URL:               proxy.RedactURL(sourceURL),
			CredentialPresent: proxy.CredentialPresent(sourceURL),
		}
	}
	return view
}

func (s *Server) settingsFromUpdate(update proxyUpdate) (proxy.Settings, error) {
	current := s.App.ProxyManager.Settings()
	connectTimeout, err := parsePositiveDuration(update.ConnectTimeout, current.ConnectTimeout)
	if err != nil {
		return proxy.Settings{}, errors.New("invalid connect timeout")
	}
	requestTimeout, err := parsePositiveDuration(update.RequestTimeout, current.RequestTimeout)
	if err != nil {
		return proxy.Settings{}, errors.New("invalid request timeout")
	}
	next := proxy.Settings{
		Enabled:        update.Enabled,
		URL:            proxy.MergeProxyURL(strings.TrimSpace(update.URL), current.URL),
		NoProxy:        normalizeList(update.NoProxy),
		ConnectTimeout: connectTimeout,
		RequestTimeout: requestTimeout,
		Sources:        make(map[string]proxy.SourceSettings, len(current.Sources)),
	}
	for name, source := range current.Sources {
		next.Sources[name] = source
	}
	for name, source := range update.Sources {
		mode := strings.ToLower(strings.TrimSpace(source.Mode))
		if mode == "" {
			mode = current.Sources[name].Mode
		}
		oldURL := current.Sources[name].URL
		newURL := strings.TrimSpace(source.URL)
		switch mode {
		case proxy.ModeCustom:
			newURL = proxy.MergeProxyURL(newURL, oldURL)
			if newURL == "" {
				return proxy.Settings{}, errors.New("custom mode requires a proxy URL")
			}
		default:
			newURL = ""
		}
		next.Sources[name] = proxy.SourceSettings{Mode: mode, URL: newURL}
	}
	if err := proxy.ValidateSettings(next); err != nil {
		return proxy.Settings{}, errors.New(err.Error())
	}
	return next, nil
}

func normalizeList(values []string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(values))
	for _, value := range values {
		for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == '\n' }) {
			part = strings.TrimSpace(part)
			if part == "" || seen[part] {
				continue
			}
			seen[part] = true
			out = append(out, part)
		}
	}
	return out
}

func sanitizeProbeError(err error) string {
	if err == nil {
		return "proxy probe failed"
	}
	var fetchErr *fetch.Error
	if errors.As(err, &fetchErr) {
		return fetchErr.Error()
	}
	return "proxy probe failed: network_error"
}
