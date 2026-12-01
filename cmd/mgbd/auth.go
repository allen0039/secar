package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"mgb-light/web"
)

const (
	sessionCookieName   = "mgb_session"
	sessionTTL          = 30 * 24 * time.Hour
	loginCSRFCookieName = "mgb_login_csrf"
	loginCSRFTTL        = 15 * time.Minute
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

type sessionAuth struct {
	username string
	password string
	key      []byte
	template *template.Template
	now      func() time.Time
}

func newSessionAuth(username, password string) (*sessionAuth, error) {
	keyMAC := hmac.New(sha256.New, []byte("mgb-light session v1"))
	_, _ = keyMAC.Write([]byte(username))
	_, _ = keyMAC.Write([]byte{0})
	_, _ = keyMAC.Write([]byte(password))
	page, err := template.New("login").ParseFS(web.Files, "login/index.html")
	if err != nil {
		return nil, fmt.Errorf("parse login page: %w", err)
	}
	return &sessionAuth{
		username: username,
		password: password,
		key:      keyMAC.Sum(nil),
		template: page,
		now:      time.Now,
	}, nil
}

func (a *sessionAuth) wrap(next http.Handler, webhookExempt bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if webhookExempt && r.Method == http.MethodPost && r.URL.Path == "/emby/webhook" {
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
		userMatch := subtle.ConstantTimeCompare([]byte(username), []byte(a.username)) == 1
		passMatch := subtle.ConstantTimeCompare([]byte(password), []byte(a.password)) == 1
		if !userMatch || !passMatch {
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
		subtle.ConstantTimeCompare([]byte(claims.Username), []byte(a.username)) == 1
}

func (a *sessionAuth) basicAuthValid(r *http.Request) bool {
	username, password, ok := r.BasicAuth()
	if !ok {
		return false
	}
	userMatch := subtle.ConstantTimeCompare([]byte(username), []byte(a.username)) == 1
	passMatch := subtle.ConstantTimeCompare([]byte(password), []byte(a.password)) == 1
	return userMatch && passMatch
}

func (a *sessionAuth) setSessionCookie(w http.ResponseWriter, r *http.Request) {
	now := a.now()
	payload, err := json.Marshal(sessionClaims{
		Username: a.username,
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
	mac := hmac.New(sha256.New, a.key)
	_, _ = mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func isHTMLNavigation(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if r.URL.Path == "/healthz" ||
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
