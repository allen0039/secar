package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/store"
)

type memorySettingStore struct {
	data map[string][]byte
}

func (s *memorySettingStore) LoadSetting(_ context.Context, key string) ([]byte, bool, error) {
	raw, ok := s.data[key]
	if !ok {
		return nil, false, store.ErrNotFound
	}
	return append([]byte(nil), raw...), true, nil
}

func (s *memorySettingStore) SaveSetting(_ context.Context, key string, value []byte, _ bool) error {
	if s.data == nil {
		s.data = make(map[string][]byte)
	}
	s.data[key] = append([]byte(nil), value...)
	return nil
}

func (s *memorySettingStore) DeleteSetting(_ context.Context, key string) error {
	delete(s.data, key)
	return nil
}

func boolPtr(v bool) *bool { return &v }
func intPtr(v int) *int    { return &v }

func TestJavDBDefaultsUpdateClearAndSessionPersistence(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{}
	cfg := config.Defaults()
	mgr := NewManager(ctx, st, cfg)

	initial := mgr.View()
	if initial.LoadWarning != "" {
		t.Fatalf("unexpected initial LoadWarning: %q", initial.LoadWarning)
	}
	if initial.JavDBEnabled || initial.JavDBRanking || !initial.JavDBMetadata || !initial.JavDBSearch {
		t.Fatalf("unexpected initial JavDB flags: %#v", initial)
	}
	if initial.JavDBMinIntervalSec != 5 || initial.JavDBHourlyLimit != 60 {
		t.Fatalf("unexpected initial limits: interval=%d hourly=%d", initial.JavDBMinIntervalSec, initial.JavDBHourlyLimit)
	}

	view, err := mgr.Update(ctx, Update{
		AVFanBaseURL:        "https://avfan.com",
		JavDBEnabled:        boolPtr(true),
		JavDBRanking:        boolPtr(true),
		JavDBCookie:         "secret-cookie-val",
		JavDBAppKey:         "secret-api-key",
		JavDBAppUsername:    "secret-user",
		JavDBAppPassword:    "secret-pass",
		JavDBMinIntervalSec: intPtr(6),
		JavDBHourlyLimit:    intPtr(45),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !view.JavDBEnabled || !view.JavDBRanking || !view.JavDBHasLogin || !view.JavDBAppReady || view.JavDBActiveChannel != "app" {
		t.Fatalf("unexpected updated view: %#v", view)
	}
	serialized, _ := json.Marshal(view)
	for _, secret := range []string{"secret-cookie-val", "secret-api-key", "secret-user", "secret-pass"} {
		if bytes.Contains(serialized, []byte(secret)) {
			t.Fatalf("view leaked secret %q: %s", secret, serialized)
		}
	}
	if mgr.Settings().JavDBDeviceID == "" {
		t.Fatal("expected generated stable JavDB device id")
	}

	// Partial update of another card (like AVFan or qB) must never reset JavDB flags.
	viewAfterOther, err := mgr.Update(ctx, Update{
		QBittorrentURL: "http://qb.local:8080",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !viewAfterOther.JavDBEnabled || !viewAfterOther.JavDBRanking || !viewAfterOther.JavDBCookiePresent || viewAfterOther.JavDBHourlyLimit != 45 {
		t.Fatalf("partial update wiped JavDB settings: %#v", viewAfterOther)
	}

	// Saving session persists token & device id.
	expires := time.Now().Add(20 * time.Minute).UTC()
	if err := mgr.SaveJavDBSession(ctx, "dev-123", "tok-abc", expires); err != nil {
		t.Fatal(err)
	}
	if got := mgr.Settings(); got.JavDBDeviceID != "dev-123" || got.JavDBAppToken != "tok-abc" {
		t.Fatalf("session not persisted: %#v", got)
	}

	// Changing App API credentials invalidates cached token.
	if _, err := mgr.Update(ctx, Update{JavDBAppPassword: "new-password"}); err != nil {
		t.Fatal(err)
	}
	if got := mgr.Settings(); got.JavDBAppToken != "" || got.JavDBAppTokenExpiresAt != "" {
		t.Fatalf("credential change did not invalidate cached token: %#v", got)
	}

	// ClearJavDB clears only JavDB fields and keeps other cards intact.
	cleared, err := mgr.ClearJavDB(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.JavDBEnabled || cleared.JavDBRanking || cleared.JavDBCookiePresent || cleared.JavDBAppKeyPresent || cleared.JavDBConfigured {
		t.Fatalf("JavDB not cleanly cleared: %#v", cleared)
	}
	if cleared.QBittorrentURL != "http://qb.local:8080" {
		t.Fatalf("ClearJavDB touched other integrations: %#v", cleared)
	}
}

func TestLegacyStoredSettingsReceiveJavDBDefaults(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{
		data: map[string][]byte{
			DBKey: []byte(`{"avfan_base_url":"https://avfan.com","auto_sync":true,"sync_interval_minutes":30}`),
		},
	}
	mgr := NewManager(ctx, st, config.Defaults())
	view := mgr.View()
	if view.JavDBEnabled || !view.JavDBMetadata || !view.JavDBSearch || view.JavDBRanking {
		t.Fatalf("legacy load JavDB defaults = %#v", view)
	}
	if view.JavDBBaseURL != "https://javdb.com" || view.JavDBMinIntervalSec != 5 || view.JavDBHourlyLimit != 60 {
		t.Fatalf("legacy load missing defaults = %#v", view)
	}
}

func TestValidateRejectsUnsafeJavDBLimitsAndURLs(t *testing.T) {
	cases := []Settings{
		{JavDBBaseURL: "ftp://javdb.com"},
		{JavDBAppBaseURL: "not-a-url"},
		{JavDBMinIntervalSec: 2},
		{JavDBHourlyLimit: 121},
		{JavDBCookie: "a=1\nb=2"},
	}
	for idx, tc := range cases {
		if err := Validate(tc); err == nil {
			t.Fatalf("case %d (%#v) unexpectedly passed validation", idx, tc)
		}
	}
	if err := Validate(Settings{
		JavDBBaseURL:        "https://javdb.com",
		JavDBAppBaseURL:     "https://jdforrepam.com/api",
		JavDBMinIntervalSec: 3,
		JavDBHourlyLimit:    120,
	}); err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	if !strings.Contains(strings.ToLower("https://javdb.com"), "javdb") {
		t.Fatal("unreachable")
	}
}

func TestFlareSolverrSettingsPersistAndValidate(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{}
	cfg := config.Defaults()
	mgr := NewManager(ctx, st, cfg)

	if mgr.View().FlareSolverrConfigured || mgr.View().FlareSolverrEnabled {
		t.Fatalf("FlareSolverr should default to off: %#v", mgr.View())
	}

	enabled := true
	endpoint := "http://192.168.50.24:18999/v1/"
	view, err := mgr.Update(ctx, Update{
		FlareSolverrEnabled:  boolPtr(enabled),
		FlareSolverrEndpoint: &endpoint,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !view.FlareSolverrEnabled || !view.FlareSolverrConfigured {
		t.Fatalf("FlareSolverr not saved: %#v", view)
	}
	if mgr.Settings().FlareSolverrEndpoint != "http://192.168.50.24:18999/v1" {
		t.Fatalf("endpoint not normalised: %q", mgr.Settings().FlareSolverrEndpoint)
	}

	// Saving an unrelated card must not clear FlareSolverr.
	view, err = mgr.Update(ctx, Update{QBittorrentURL: "http://qb.local:8080"})
	if err != nil {
		t.Fatal(err)
	}
	if !view.FlareSolverrEnabled || !view.FlareSolverrConfigured {
		t.Fatalf("partial update wiped FlareSolverr: %#v", view)
	}

	badEndpoint := "ftp://flare:21"
	if _, err := mgr.Update(ctx, Update{FlareSolverrEndpoint: &badEndpoint}); err == nil {
		t.Fatal("invalid FlareSolverr URL should be rejected")
	}
}

func TestLegacyStoredSettingsReceiveFlareSolverrBootstrap(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{
		data: map[string][]byte{
			DBKey: []byte(`{"avfan_base_url":"https://avfan.com","auto_sync":true,"sync_interval_minutes":30}`),
		},
	}
	cfg := config.Defaults()
	cfg.FlareSolverr.Enabled = true
	cfg.FlareSolverr.Endpoint = "http://192.168.1.1:18191/v1"
	mgr := NewManager(ctx, st, cfg)
	view := mgr.View()
	if !view.FlareSolverrConfigured || !view.FlareSolverrEnabled {
		t.Fatalf("legacy settings did not inherit FlareSolverr bootstrap: %#v", view)
	}
}

func TestExplicitlyEmptyFlareSolverrStaysDisabled(t *testing.T) {
	ctx := context.Background()
	st := &memorySettingStore{}
	cfg := config.Defaults()
	cfg.FlareSolverr.Enabled = true
	cfg.FlareSolverr.Endpoint = "http://192.168.1.1:18191/v1"
	mgr := NewManager(ctx, st, cfg)

	// Operator clears the endpoint; that choice must survive a reload even though
	// the environment still carries a bootstrap endpoint.
	empty := ""
	if _, err := mgr.Update(ctx, Update{FlareSolverrEndpoint: &empty}); err != nil {
		t.Fatal(err)
	}
	reloaded := NewManager(ctx, st, cfg)
	view := reloaded.View()
	if view.FlareSolverrConfigured || view.FlareSolverrEnabled {
		t.Fatalf("cleared endpoint was resurrected from bootstrap: %#v", view)
	}
}
