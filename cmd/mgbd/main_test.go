package main

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/domain"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store"
	"mgb-light/internal/store/storetest"
	"mgb-light/internal/testqb"
)

func TestCommandProxyResetRecoversCorruptRuntimeSettings(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "cli-reset-test-master-key")
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Database.URL = storetest.DSN(t)
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	if err := application.Migrate(ctx); err != nil {
		application.Close()
		t.Fatal(err)
	}
	if _, err := application.Store.DB().ExecContext(ctx, `
		INSERT INTO settings(key, value_encrypted, is_secret, updated_at)
		VALUES($1, $2, TRUE, $3)`,
		proxy.DBProxyKey, []byte("corrupt-ciphertext"), time.Now().UTC(),
	); err != nil {
		application.Close()
		t.Fatal(err)
	}
	if err := application.Close(); err != nil {
		t.Fatal(err)
	}

	if code := commandProxyReset(ctx, cfg, logger); code != 0 {
		t.Fatalf("proxy reset exit code = %d", code)
	}

	reopened, err := openApp(ctx, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.ProxyManager.LoadError() != nil {
		t.Fatalf("reset retained load error: %v", reopened.ProxyManager.LoadError())
	}
	if reopened.ProxyManager.Origin() != "default" {
		t.Fatalf("origin after reset = %q", reopened.ProxyManager.Origin())
	}
	var count int
	if err := reopened.Store.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM settings WHERE key = $1`, proxy.DBProxyKey,
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("reset left %d runtime setting(s)", count)
	}
}

func TestAuthMiddlewareWebhookExemptionIsNarrow(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	auth, err := newSessionAuth("user", "pass")
	if err != nil {
		t.Fatal(err)
	}
	protected := auth.wrap(next, func() bool { return true })
	cases := []struct {
		name   string
		method string
		path   string
		user   string
		pass   string
		want   int
	}{
		{name: "webhook exempt", method: http.MethodPost, path: "/emby/webhook", want: http.StatusOK},
		{name: "webhook get still protected", method: http.MethodGet, path: "/emby/webhook", want: http.StatusUnauthorized},
		{name: "other path protected", method: http.MethodPost, path: "/api/search", want: http.StatusUnauthorized},
		{name: "healthz protected", method: http.MethodGet, path: "/healthz", want: http.StatusUnauthorized},
		{name: "wrong credentials", method: http.MethodGet, path: "/healthz", user: "user", pass: "wrong", want: http.StatusUnauthorized},
		{name: "valid credentials", method: http.MethodGet, path: "/healthz", user: "user", pass: "pass", want: http.StatusOK},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(testCase.method, testCase.path, nil)
			if testCase.user != "" || testCase.pass != "" {
				request.SetBasicAuth(testCase.user, testCase.pass)
			}
			recorder := httptest.NewRecorder()
			protected.ServeHTTP(recorder, request)
			if recorder.Code != testCase.want {
				t.Fatalf("status = %d, want %d", recorder.Code, testCase.want)
			}
			if recorder.Header().Get("WWW-Authenticate") != "" {
				t.Fatal("middleware must not trigger the browser Basic Auth prompt")
			}
		})
	}

	withoutExemption := auth.wrap(next, func() bool { return false })
	recorder := httptest.NewRecorder()
	withoutExemption.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/emby/webhook", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("webhook without configured token was exempted: %d", recorder.Code)
	}
}

func TestAuthMiddlewareInternalHealthCheckIsLoopbackOnly(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	auth, err := newSessionAuth("user", "pass")
	if err != nil {
		t.Fatal(err)
	}
	protected := auth.wrap(next, func() bool { return false })
	cases := []struct {
		name       string
		method     string
		remoteAddr string
		want       int
	}{
		{name: "IPv4 loopback", method: http.MethodGet, remoteAddr: "127.0.0.1:43210", want: http.StatusOK},
		{name: "IPv6 loopback", method: http.MethodGet, remoteAddr: "[::1]:43210", want: http.StatusOK},
		{name: "non-loopback", method: http.MethodGet, remoteAddr: "172.17.0.1:43210", want: http.StatusUnauthorized},
		{name: "loopback write", method: http.MethodPost, remoteAddr: "127.0.0.1:43210", want: http.StatusUnauthorized},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(testCase.method, "/internal/healthz", nil)
			request.RemoteAddr = testCase.remoteAddr
			recorder := httptest.NewRecorder()
			protected.ServeHTTP(recorder, request)
			if recorder.Code != testCase.want {
				t.Fatalf("status = %d, want %d", recorder.Code, testCase.want)
			}
		})
	}

	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	request.RemoteAddr = "127.0.0.1:43210"
	recorder := httptest.NewRecorder()
	protected.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("public health endpoint bypassed auth: %d", recorder.Code)
	}
}

func TestSessionLoginFlow(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	auth, err := newSessionAuth("user", "pass")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	auth.now = func() time.Time { return now }
	protected := auth.wrap(next, func() bool { return false })

	fetchLoginCSRF := func(t *testing.T) (string, *http.Cookie) {
		t.Helper()
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/login", nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("csrf page status = %d", recorder.Code)
		}
		match := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(recorder.Body.String())
		if len(match) != 2 {
			t.Fatalf("csrf token missing from login page: %q", recorder.Body.String())
		}
		for _, cookie := range recorder.Result().Cookies() {
			if cookie.Name == loginCSRFCookieName {
				return match[1], cookie
			}
		}
		t.Fatal("login CSRF cookie missing")
		return "", nil
	}

	t.Run("home page renders the login page", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.Header.Set("Accept", "text/html")
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
		}
		if body := recorder.Body.String(); !strings.Contains(body, `action="/login"`) {
			t.Fatalf("home page body = %q", body)
		}
	})

	t.Run("other browser pages redirect to login page", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodGet, "/settings/proxy", nil)
		request.Header.Set("Accept", "text/html")
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusSeeOther)
		}
		if location := recorder.Header().Get("Location"); location != "/login?next=%2Fsettings%2Fproxy" {
			t.Fatalf("location = %q", location)
		}
	})

	t.Run("api returns json 401 without auth challenge", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "/api/settings/integrations", nil)
		request.Header.Set("Accept", "application/json")
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want %d", recorder.Code, http.StatusUnauthorized)
		}
		if recorder.Header().Get("WWW-Authenticate") != "" {
			t.Fatal("API rejection must not trigger the browser Basic Auth prompt")
		}
		if body := recorder.Body.String(); !strings.Contains(body, `"code":"auth_required"`) {
			t.Fatalf("body = %q", body)
		}
	})

	t.Run("login page is available before authentication", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/login", nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d", recorder.Code)
		}
		if body := recorder.Body.String(); !strings.Contains(body, `action="/login"`) {
			t.Fatalf("login page body = %q", body)
		}
	})

	t.Run("wrong password keeps the login page", func(t *testing.T) {
		csrf, csrfCookie := fetchLoginCSRF(t)
		form := url.Values{"username": {"user"}, "password": {"wrong"}}
		form.Set("csrf_token", csrf)
		request := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.AddCookie(csrfCookie)
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", recorder.Code)
		}
		if body := recorder.Body.String(); !strings.Contains(body, "用户名或密码不正确") {
			t.Fatalf("body = %q", body)
		}
	})

	var sessionCookie *http.Cookie
	t.Run("successful login sets a persistent session cookie", func(t *testing.T) {
		csrf, csrfCookie := fetchLoginCSRF(t)
		form := url.Values{"username": {"user"}, "password": {"pass"}, "next": {"/#settings"}}
		form.Set("csrf_token", csrf)
		request := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.AddCookie(csrfCookie)
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusSeeOther {
			t.Fatalf("status = %d", recorder.Code)
		}
		if location := recorder.Header().Get("Location"); location != "/#settings" {
			t.Fatalf("location = %q", location)
		}
		cookies := recorder.Result().Cookies()
		for _, cookie := range cookies {
			if cookie.Name == sessionCookieName {
				sessionCookie = cookie
			}
		}
		if sessionCookie == nil || sessionCookie.Value == "" {
			t.Fatal("session cookie was not set")
		}
		if !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteLaxMode {
			t.Fatalf("cookie flags = %+v", sessionCookie)
		}
		if sessionCookie.MaxAge != int(sessionTTL.Seconds()) {
			t.Fatalf("cookie max age = %d", sessionCookie.MaxAge)
		}
	})

	t.Run("opaque browser origin is accepted with a valid login token", func(t *testing.T) {
		csrf, csrfCookie := fetchLoginCSRF(t)
		form := url.Values{"username": {"user"}, "password": {"pass"}}
		form.Set("csrf_token", csrf)
		request := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Origin", "null")
		request.AddCookie(csrfCookie)
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusSeeOther {
			t.Fatalf("status = %d", recorder.Code)
		}
	})

	t.Run("cross-origin login is rejected even with a valid token", func(t *testing.T) {
		csrf, csrfCookie := fetchLoginCSRF(t)
		form := url.Values{"username": {"user"}, "password": {"pass"}}
		form.Set("csrf_token", csrf)
		request := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Origin", "https://evil.example")
		request.AddCookie(csrfCookie)
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("status = %d", recorder.Code)
		}
	})

	t.Run("session cookie authorizes API requests", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "/api/settings/integrations", nil)
		request.AddCookie(sessionCookie)
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d", recorder.Code)
		}
	})

	t.Run("tampered session cookie is rejected", func(t *testing.T) {
		tampered := &http.Cookie{Name: sessionCookie.Name, Value: sessionCookie.Value + "x"}
		request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		request.AddCookie(tampered)
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", recorder.Code)
		}
	})

	t.Run("expired session cookie is rejected", func(t *testing.T) {
		now = now.Add(sessionTTL + time.Second)
		request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		request.AddCookie(sessionCookie)
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d", recorder.Code)
		}
	})

	t.Run("logout clears the session cookie", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "/logout", nil)
		request.Header.Set("Origin", "null")
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusSeeOther || recorder.Header().Get("Location") != "/login" {
			t.Fatalf("status = %d location = %q", recorder.Code, recorder.Header().Get("Location"))
		}
		cookies := recorder.Result().Cookies()
		for _, cookie := range cookies {
			if cookie.Name == sessionCookieName && cookie.MaxAge < 0 {
				return
			}
		}
		t.Fatal("logout did not expire the session cookie")
	})

	t.Run("open redirects are discarded", func(t *testing.T) {
		for _, raw := range []string{"https://evil.example/", "//evil.example/", `/\evil.example`} {
			if got := safeNext(raw); got != "/" {
				t.Fatalf("safeNext(%q) = %q", raw, got)
			}
		}
	})

	t.Run("basic auth remains available for scripts", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		request.SetBasicAuth("user", "pass")
		recorder := httptest.NewRecorder()
		protected.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d", recorder.Code)
		}
	})
}

func TestFixtureSyncDryRunAndApplyAreIdempotent(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "cli-test-master-key")
	t.Setenv("MGB_DATA_DIR", t.TempDir())
	t.Setenv("MGB_DATABASE_URL", storetest.DSN(t))
	t.Setenv("MGB_SEHUATANG_COOKIE", "fixture-cookie-not-a-secret")
	fake := testqb.New()
	defer fake.Close()
	t.Setenv("MGB_QB_URL", fake.URL)
	t.Setenv("MGB_QB_USERNAME", fake.Username)
	t.Setenv("MGB_QB_PASSWORD", fake.Password)
	t.Setenv("MGB_QB_SAVE_ROOT", "/downloads")

	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	if err := application.Migrate(ctx); err != nil {
		application.Close()
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "EBWH-361", Title: "fixture movie", ReleaseDate: "2026-01-02"}
	if err := application.Store.UpsertMovie(ctx, &movie); err != nil {
		application.Close()
		t.Fatal(err)
	}
	if err := application.Close(); err != nil {
		t.Fatal(err)
	}

	manifest := filepath.Join("..", "..", "testdata", "sehuatang", "manifest.json")
	if code := commandSyncSehuatang(ctx, cfg, logger, []string{"--fixture-manifest", manifest, "--once"}); code != 0 {
		t.Fatalf("fixture sync exit code = %d", code)
	}
	application, err = openApp(ctx, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	assertTableCount(t, application.Store.DB(), ctx, "content_posts", 3)
	assertTableCount(t, application.Store.DB(), ctx, "resources", 3)
	assertTableCount(t, application.Store.DB(), ctx, "resource_payloads", 1)
	assertTableCount(t, application.Store.DB(), ctx, "delivery_jobs", 0)
	var body string
	if err := application.Store.DB().QueryRowContext(ctx,
		`SELECT string_agg(coalesce(body_text,''), E'\n') FROM content_posts`,
	).Scan(&body); err != nil {
		application.Close()
		t.Fatal(err)
	}
	if strings.Contains(body, "magnet:") || strings.Contains(body, "ed2k://") {
		application.Close()
		t.Fatal("content body retained a complete resource URI")
	}
	application.Close()

	var sourcesBefore, sourcesAfter string
	application, err = openApp(ctx, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	if err := application.Store.DB().QueryRowContext(ctx, `
		SELECT string_agg(id || ':' || updated_at::text, '|')
		FROM (SELECT id, updated_at FROM sources ORDER BY id) AS ordered
	`).Scan(&sourcesBefore); err != nil {
		application.Close()
		t.Fatal(err)
	}
	application.Close()
	if code := commandDeliver(ctx, cfg, logger, []string{"--code", "EBWH-361", "--target", "qbittorrent", "--dry-run"}); code != 0 {
		t.Fatalf("dry-run exit code = %d", code)
	}
	application, err = openApp(ctx, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	assertTableCount(t, application.Store.DB(), ctx, "delivery_jobs", 0)
	if err := application.Store.DB().QueryRowContext(ctx, `
		SELECT string_agg(id || ':' || updated_at::text, '|')
		FROM (SELECT id, updated_at FROM sources ORDER BY id) AS ordered
	`).Scan(&sourcesAfter); err != nil {
		application.Close()
		t.Fatal(err)
	}
	application.Close()
	if sourcesAfter != sourcesBefore {
		t.Fatal("dry-run updated source rows")
	}
	if got := len(fake.Requests()); got != 0 {
		t.Fatalf("dry-run made %d qB request(s)", got)
	}

	if code := commandDeliver(ctx, cfg, logger, []string{"--code", "EBWH-361", "--target", "qbittorrent", "--apply"}); code != 0 {
		t.Fatalf("first apply exit code = %d", code)
	}
	if code := commandDeliver(ctx, cfg, logger, []string{"--code", "EBWH-361", "--target", "qbittorrent", "--apply"}); code != 0 {
		t.Fatalf("repeated apply exit code = %d", code)
	}
	if got := fake.AddCount(); got != 1 {
		t.Fatalf("add count after repeated apply = %d", got)
	}
	application, err = openApp(ctx, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	assertTableCount(t, application.Store.DB(), ctx, "delivery_jobs", 1)
	var jobID string
	if err := application.Store.DB().QueryRowContext(ctx, `SELECT id FROM delivery_jobs`).Scan(&jobID); err != nil {
		application.Close()
		t.Fatal(err)
	}
	var attempts int
	if err := application.Store.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM delivery_attempts WHERE job_id = $1`, jobID,
	).Scan(&attempts); err != nil {
		application.Close()
		t.Fatal(err)
	}
	if attempts != 1 {
		t.Fatalf("delivery attempts = %d", attempts)
	}
	application.Close()

	if code := commandSyncSehuatang(ctx, cfg, logger, []string{"--fixture-manifest", manifest, "--once"}); code != 0 {
		t.Fatalf("repeated fixture sync exit code = %d", code)
	}
	application, err = openApp(ctx, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	assertTableCount(t, application.Store.DB(), ctx, "content_posts", 3)
	assertTableCount(t, application.Store.DB(), ctx, "resources", 3)
	assertTableCount(t, application.Store.DB(), ctx, "delivery_jobs", 1)
	application.Close()

	fake.SetTorrentState(strings.Repeat("1", 40), "uploading", 1)
	if code := commandDeliveryStatus(ctx, cfg, logger, []string{"--code", "EBWH-361", "--target", "qbittorrent", "--once"}); code != 0 {
		t.Fatalf("delivery status exit code = %d", code)
	}
	application, err = openApp(ctx, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	var state string
	if err := application.Store.DB().QueryRowContext(ctx, `SELECT state FROM delivery_jobs WHERE id = $1`, jobID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "completed" {
		t.Fatalf("delivery state = %q", state)
	}
}

func TestApplyRejectsEd2kOnlyCandidate(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "cli"+"-ed2k-test-master-key")
	t.Setenv("MGB_DATA_DIR", t.TempDir())
	t.Setenv("MGB_DATABASE_URL", storetest.DSN(t))
	fake := testqb.New()
	defer fake.Close()
	t.Setenv("MGB_QB_URL", fake.URL)
	t.Setenv("MGB_QB_USERNAME", fake.Username)
	t.Setenv("MGB_QB_PASSWORD", fake.Password)
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	if err := application.Migrate(ctx); err != nil {
		application.Close()
		t.Fatal(err)
	}
	movie := domain.Movie{NormalizedCode: "EBWH-363", Title: "fixture ED2K", ReleaseDate: "2026-01-04"}
	if err := application.Store.UpsertMovie(ctx, &movie); err != nil {
		application.Close()
		t.Fatal(err)
	}
	application.Close()
	if code := commandSyncSehuatang(ctx, cfg, logger, []string{
		"--fixture-manifest", filepath.Join("..", "..", "testdata", "sehuatang", "manifest.json"), "--once",
	}); code != 0 {
		t.Fatalf("fixture sync exit code = %d", code)
	}
	if code := commandDeliver(ctx, cfg, logger, []string{
		"--code", "EBWH-363", "--target", "qbittorrent", "--apply",
	}); code == 0 {
		t.Fatal("ED2K-only apply unexpectedly succeeded")
	}
	if got := len(fake.Requests()); got != 0 {
		t.Fatalf("ED2K-only apply made %d qB request(s)", got)
	}
}

func TestUnauthorizedLoginAndChallengeWriteNothing(t *testing.T) {
	cases := []struct {
		name   string
		status int
		file   string
	}{
		{name: "unauthorized", status: http.StatusUnauthorized, file: ""},
		{name: "login-page", status: http.StatusOK, file: "login-expired.html"},
		{name: "challenge", status: http.StatusForbidden, file: "challenge.html"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv("MGB_MASTER_KEY", "source-stop-test-master-key")
			t.Setenv("MGB_DATA_DIR", t.TempDir())
			t.Setenv("MGB_DATABASE_URL", storetest.DSN(t))
			body := []byte("authentication required")
			if testCase.file != "" {
				var err error
				body, err = os.ReadFile(filepath.Join("..", "..", "testdata", "sehuatang", testCase.file))
				if err != nil {
					t.Fatal(err)
				}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(testCase.status)
				_, _ = w.Write(body)
			}))
			defer server.Close()
			t.Setenv("MGB_SEHUATANG_BASE_URL", server.URL)
			cfg, err := config.Load("")
			if err != nil {
				t.Fatal(err)
			}
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			ctx := context.Background()
			if code := commandSyncSehuatang(ctx, cfg, logger, []string{"--once"}); code == 0 {
				t.Fatal("source-stop response unexpectedly succeeded")
			}
			application, err := openApp(ctx, cfg, logger)
			if err != nil {
				t.Fatal(err)
			}
			defer application.Close()
			for _, table := range []string{"movies", "content_posts", "resources", "resource_payloads", "delivery_jobs", "delivery_attempts"} {
				assertTableCount(t, application.Store.DB(), ctx, table, 0)
			}
		})
	}
}

func assertTableCount(t *testing.T, db *sql.DB, ctx context.Context, table string, want int) {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != want {
		t.Fatalf("%s count = %d, want %d", table, count, want)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = writer
	done := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(reader)
		done <- string(data)
	}()
	fn()
	writer.Close()
	os.Stdout = original
	return <-done
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stderr
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = writer
	done := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(reader)
		done <- string(data)
	}()
	fn()
	writer.Close()
	os.Stderr = original
	return <-done
}

func TestSearchDryRunFailsForUnknownCode(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "cli"+"-search-not-found-master-key")
	t.Setenv("MGB_DATA_DIR", t.TempDir())
	t.Setenv("MGB_DATABASE_URL", storetest.DSN(t))
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	if err := application.Migrate(ctx); err != nil {
		application.Close()
		t.Fatal(err)
	}
	application.Close()

	var code int
	var stdout string
	stderr := captureStderr(t, func() {
		stdout = captureStdout(t, func() {
			code = commandSearch(ctx, cfg, logger, []string{"--code", "EBWH-361", "--dry-run"})
		})
	})
	if code == 0 {
		t.Fatalf("search for a missing code exited 0\nstdout=%s", stdout)
	}
	if strings.Contains(stdout, "mgb-demo://") {
		t.Fatalf("search printed M0 demo data:\n%s", stdout)
	}
	if !strings.Contains(stderr, "not found") {
		t.Fatalf("search stderr lacks a clear message: %q", stderr)
	}
}

func TestDoctorRequiresMigrations(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "doctor-test-master-key")
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Database.URL = storetest.DSN(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()

	var unmigratedCode int
	unmigratedOutput := captureStdout(t, func() {
		unmigratedCode = commandDoctor(ctx, cfg, logger, nil)
	})
	if unmigratedCode == 0 {
		t.Fatalf("doctor on an unmigrated database exited 0:\n%s", unmigratedOutput)
	}
	if !strings.Contains(unmigratedOutput, "mgbd migrate") {
		t.Fatalf("doctor did not suggest mgbd migrate:\n%s", unmigratedOutput)
	}

	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	if err := application.Migrate(ctx); err != nil {
		application.Close()
		t.Fatal(err)
	}
	application.Close()

	var migratedCode int
	migratedOutput := captureStdout(t, func() {
		migratedCode = commandDoctor(ctx, cfg, logger, nil)
	})
	if migratedCode != 0 {
		t.Fatalf("doctor on a migrated database exited %d:\n%s", migratedCode, migratedOutput)
	}
	if !strings.Contains(migratedOutput, store.LatestMigrationVersion()) {
		t.Fatalf("doctor did not report the migration version:\n%s", migratedOutput)
	}
	display := cfg.DatabaseDisplay()
	if !strings.Contains(migratedOutput, display) {
		t.Fatalf("doctor did not show the redacted DSN %q:\n%s", display, migratedOutput)
	}
	if strings.Contains(migratedOutput, "xxxxx") && strings.Contains(migratedOutput, "mgb:mgb@") {
		t.Fatalf("doctor printed an unredacted DSN:\n%s", migratedOutput)
	}
}

func TestDBStatsReportsPostgreSQL(t *testing.T) {
	t.Setenv("MGB_MASTER_KEY", "stats-test-master-key")
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Database.URL = storetest.DSN(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	if err := application.Migrate(ctx); err != nil {
		application.Close()
		t.Fatal(err)
	}
	application.Close()

	var code int
	output := captureStdout(t, func() {
		code = commandDBStats(ctx, cfg, logger)
	})
	if code != 0 {
		t.Fatalf("db stats exited %d:\n%s", code, output)
	}
	for _, want := range []string{
		`"journal_mode": "postgresql"`,
		`"integrity_result": "ok"`,
		`"migration": "` + store.LatestMigrationVersion() + `"`,
		`"server_version"`,
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("db stats missing %s:\n%s", want, output)
		}
	}
	if strings.Contains(output, "mgb:mgb@") {
		t.Fatalf("db stats printed an unredacted DSN:\n%s", output)
	}
}
