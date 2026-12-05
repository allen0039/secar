package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mgb-light/internal/api"
	"mgb-light/internal/store"
)

type memoryCredentialStore struct {
	data      map[string][]byte
	saveError error
}

func (m *memoryCredentialStore) LoadSetting(_ context.Context, key string) ([]byte, bool, error) {
	if m.data == nil {
		return nil, false, store.ErrNotFound
	}
	value, ok := m.data[key]
	if !ok {
		return nil, false, store.ErrNotFound
	}
	return append([]byte(nil), value...), true, nil
}

func (m *memoryCredentialStore) SaveSetting(_ context.Context, key string, value []byte, _ bool) error {
	if m.saveError != nil {
		return m.saveError
	}
	if m.data == nil {
		m.data = make(map[string][]byte)
	}
	m.data[key] = append([]byte(nil), value...)
	return nil
}

func TestUpdateCredentialsRotatesLoginAndInvalidatesOldSession(t *testing.T) {
	ctx := context.Background()
	st := &memoryCredentialStore{}
	auth, err := newSessionAuth("admin", "old-password-1")
	if err != nil {
		t.Fatal(err)
	}
	auth.SetStore(st)

	// Capture a valid session before the rotation.
	recorder := httptest.NewRecorder()
	auth.setSessionCookie(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	oldCookie := recorder.Result().Cookies()
	if len(oldCookie) != 1 || oldCookie[0].Value == "" {
		t.Fatal("session cookie was not issued")
	}

	if err := auth.UpdateCredentials(ctx, "wrong-password", "", "new-password-2"); !errors.Is(err, api.ErrCurrentPasswordIncorrect) {
		t.Fatalf("wrong current password error = %v", err)
	}
	if err := auth.UpdateCredentials(ctx, "old-password-1", "", ""); !errors.Is(err, api.ErrAccountUnchanged) {
		t.Fatalf("no-op update error = %v", err)
	}
	if err := auth.UpdateCredentials(ctx, "old-password-1", "admin", "old-password-1"); !errors.Is(err, api.ErrAccountUnchanged) {
		t.Fatalf("same-password update error = %v", err)
	}
	if err := auth.UpdateCredentials(ctx, "old-password-1", "", "short"); !errors.Is(err, api.ErrInvalidAccountPassword) {
		t.Fatalf("weak password error = %v", err)
	}
	if err := auth.UpdateCredentials(ctx, "old-password-1", "bad user", "new-password-2"); !errors.Is(err, api.ErrInvalidAccountUsername) {
		t.Fatalf("invalid username error = %v", err)
	}
	if err := auth.UpdateCredentials(ctx, "old-password-1", "newadmin", "new-password-2"); err != nil {
		t.Fatalf("update failed: %v", err)
	}

	if got := auth.Username(); got != "newadmin" {
		t.Fatalf("Username() = %q", got)
	}
	if auth.verify("admin", "old-password-1") {
		t.Fatal("old credentials still authenticate")
	}
	if !auth.verify("newadmin", "new-password-2") {
		t.Fatal("new credentials do not authenticate")
	}

	// The session key rotated, so the old cookie must be rejected.
	protected := auth.wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), func() bool { return false })
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	request.AddCookie(oldCookie[0])
	response := httptest.NewRecorder()
	protected.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("old session after rotation status = %d", response.Code)
	}

	// Both Basic Auth and the login handler use the same verification path, so a
	// successful Basic request proves the new credentials are live.
	basic := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	basic.SetBasicAuth("newadmin", "new-password-2")
	response = httptest.NewRecorder()
	protected.ServeHTTP(response, basic)
	if response.Code != http.StatusOK {
		t.Fatalf("new credentials rejected by auth middleware: %d", response.Code)
	}
	stale := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	stale.SetBasicAuth("admin", "old-password-1")
	response = httptest.NewRecorder()
	protected.ServeHTTP(response, stale)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("old credentials accepted after rotation: %d", response.Code)
	}

	raw, ok := st.data[credentialSettingKey]
	if !ok {
		t.Fatal("rotated credentials were not persisted")
	}
	if bytes.Contains(raw, []byte("new-password-2")) || bytes.Contains(raw, []byte("old-password-1")) {
		t.Fatalf("plaintext password persisted: %s", raw)
	}
	var record storedCredential
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatalf("stored record is not JSON: %v", err)
	}
	if record.Username != "newadmin" || !strings.HasPrefix(record.PasswordHash, "$2") {
		t.Fatalf("unexpected stored record: %#v", record)
	}
}

func TestCredentialsSurviveRestartFromStoredHash(t *testing.T) {
	ctx := context.Background()
	st := &memoryCredentialStore{}
	first, err := newSessionAuth("admin", "old-password-1")
	if err != nil {
		t.Fatal(err)
	}
	first.SetStore(st)
	if err := first.UpdateCredentials(ctx, "old-password-1", "renamed", "new-password-2"); err != nil {
		t.Fatal(err)
	}

	// Simulate a restart with the environment still holding the bootstrap values.
	restarted, err := newSessionAuth("admin", "old-password-1")
	if err != nil {
		t.Fatal(err)
	}
	restarted.SetStore(st)
	if err := restarted.LoadStoredCredential(ctx); err != nil {
		t.Fatal(err)
	}
	if got := restarted.Username(); got != "renamed" {
		t.Fatalf("loaded username = %q", got)
	}
	if restarted.verify("admin", "old-password-1") {
		t.Fatal("bootstrap credentials survived a stored rotation")
	}
	if !restarted.verify("renamed", "new-password-2") {
		t.Fatal("stored credentials do not work after reload")
	}
}

func TestIndependentUsernameAndPasswordChanges(t *testing.T) {
	ctx := context.Background()
	st := &memoryCredentialStore{}

	usernameOnly, err := newSessionAuth("admin", "old-password-1")
	if err != nil {
		t.Fatal(err)
	}
	usernameOnly.SetStore(st)
	if err := usernameOnly.UpdateCredentials(ctx, "old-password-1", "operator", ""); err != nil {
		t.Fatalf("username-only update failed: %v", err)
	}
	if !usernameOnly.verify("operator", "old-password-1") {
		t.Fatal("username-only change lost the password")
	}

	passwordOnly, err := newSessionAuth("admin", "old-password-1")
	if err != nil {
		t.Fatal(err)
	}
	passwordOnly.SetStore(&memoryCredentialStore{})
	if err := passwordOnly.UpdateCredentials(ctx, "old-password-1", "", "new-password-2"); err != nil {
		t.Fatalf("password-only update failed: %v", err)
	}
	if !passwordOnly.verify("admin", "new-password-2") {
		t.Fatal("password-only change lost the username")
	}
}

func TestUpdateCredentialsRequiresStoreAndPersistsAtomically(t *testing.T) {
	ctx := context.Background()
	auth, err := newSessionAuth("admin", "old-password-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.UpdateCredentials(ctx, "old-password-1", "", "new-password-2"); err == nil {
		t.Fatal("update without a store unexpectedly succeeded")
	}
	if auth.verify("admin", "new-password-2") {
		t.Fatal("failed update mutated live credentials")
	}

	saveFailure := errors.New("disk full")
	st := &memoryCredentialStore{saveError: saveFailure}
	auth.SetStore(st)
	if err := auth.UpdateCredentials(ctx, "old-password-1", "", "new-password-2"); !errors.Is(err, saveFailure) {
		t.Fatalf("save failure = %v", err)
	}
	if auth.verify("admin", "new-password-2") || !auth.verify("admin", "old-password-1") {
		t.Fatal("live credentials changed before persistence succeeded")
	}
}

func TestLoadStoredCredentialToleratesMissingAndCorruptRecords(t *testing.T) {
	ctx := context.Background()
	auth, err := newSessionAuth("admin", "old-password-1")
	if err != nil {
		t.Fatal(err)
	}
	auth.SetStore(&memoryCredentialStore{})
	if err := auth.LoadStoredCredential(ctx); err != nil {
		t.Fatalf("missing record error = %v", err)
	}
	if !auth.verify("admin", "old-password-1") {
		t.Fatal("missing record changed credentials")
	}

	corrupt := &memoryCredentialStore{data: map[string][]byte{
		credentialSettingKey: []byte(`{"username":"admin","password_hash":"not-a-bcrypt-hash"}`),
	}}
	auth.SetStore(corrupt)
	if err := auth.LoadStoredCredential(ctx); err == nil {
		t.Fatal("invalid stored hash unexpectedly accepted")
	}
	if !auth.verify("admin", "old-password-1") {
		t.Fatal("corrupt record changed credentials")
	}
}
