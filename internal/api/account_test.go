package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"mgb-light/internal/api"
)

type fakeAccountCredentials struct {
	username    string
	updateErr   error
	lastCurrent string
	lastUser    string
	lastPass    string
	calls       int
}

func (f *fakeAccountCredentials) Username() string { return f.username }

func (f *fakeAccountCredentials) UpdateCredentials(_ context.Context, currentPassword, newUsername, newPassword string) error {
	f.calls++
	f.lastCurrent = currentPassword
	f.lastUser = newUsername
	f.lastPass = newPassword
	if f.updateErr != nil {
		return f.updateErr
	}
	if strings.TrimSpace(newUsername) != "" {
		f.username = strings.TrimSpace(newUsername)
	}
	return nil
}

func TestAccountSettingsDisabledWithoutCredentials(t *testing.T) {
	env := newEnvironment(t, nil)
	status, body, _ := env.request(t, http.MethodGet, "/api/settings/account", nil, "")
	if status != http.StatusOK {
		t.Fatalf("GET account status=%d body=%#v", status, body)
	}
	if body["enabled"] != false || body["username"] != "" {
		t.Fatalf("unexpected disabled account view: %#v", body)
	}
	if body["csrf_token"] == "" {
		t.Fatal("account view missing CSRF token")
	}

	token := env.csrf(t)
	status, body, _ = env.request(t, http.MethodPut, "/api/settings/account", map[string]any{
		"current_password": "whatever",
		"username":         "admin2",
		"password":         "New-password-2",
	}, token)
	if status != http.StatusConflict || body["error"].(map[string]any)["code"] != "account_auth_disabled" {
		t.Fatalf("disabled update status=%d body=%#v", status, body)
	}
}

func TestAccountSettingsReadAndUpdateNeverEchoSecrets(t *testing.T) {
	env := newEnvironment(t, nil)
	credentials := &fakeAccountCredentials{username: "admin"}
	env.server.Credentials = credentials

	status, body, _ := env.request(t, http.MethodGet, "/api/settings/account", nil, "")
	if status != http.StatusOK {
		t.Fatalf("GET account status=%d body=%#v", status, body)
	}
	if body["enabled"] != true || body["username"] != "admin" {
		t.Fatalf("unexpected account view: %#v", body)
	}
	token, _ := body["csrf_token"].(string)
	if token == "" {
		t.Fatal("account view missing CSRF token")
	}
	serialized, _ := json.Marshal(body)
	if strings.Contains(string(serialized), "_hash") || strings.Contains(strings.ToLower(string(serialized)), "bcrypt") {
		t.Fatalf("account view leaked hash metadata: %s", serialized)
	}

	newPassword := "New-password-2"
	status, body, _ = env.request(t, http.MethodPut, "/api/settings/account", map[string]any{
		"current_password": "current-secret",
		"username":         "operator",
		"password":         newPassword,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("PUT account status=%d body=%#v", status, body)
	}
	if body["ok"] != true || body["re_login_required"] != true || body["username"] != "operator" {
		t.Fatalf("unexpected update response: %#v", body)
	}
	serialized, _ = json.Marshal(body)
	if strings.Contains(string(serialized), newPassword) ||
		strings.Contains(string(serialized), "current-secret") ||
		strings.Contains(strings.ToLower(string(serialized)), "_hash") {
		t.Fatalf("update response leaked credentials: %s", serialized)
	}
	if credentials.lastCurrent != "current-secret" || credentials.lastUser != "operator" || credentials.lastPass != newPassword {
		t.Fatalf("handler did not forward the submitted values: %#v", credentials)
	}
}

func TestAccountSettingsMapsCredentialErrors(t *testing.T) {
	cases := []struct {
		err  error
		code string
	}{
		{api.ErrCurrentPasswordIncorrect, "invalid_current_password"},
		{api.ErrInvalidAccountUsername, "invalid_account_username"},
		{api.ErrInvalidAccountPassword, "invalid_account_password"},
		{api.ErrAccountUnchanged, "account_unchanged"},
	}
	for _, testCase := range cases {
		t.Run(testCase.code, func(t *testing.T) {
			env := newEnvironment(t, nil)
			env.server.Credentials = &fakeAccountCredentials{username: "admin", updateErr: testCase.err}
			token := env.csrf(t)
			status, body, _ := env.request(t, http.MethodPut, "/api/settings/account", map[string]any{
				"current_password": "current-secret",
				"username":         "operator",
				"password":         "New-password-2",
			}, token)
			if status != http.StatusBadRequest || body["error"].(map[string]any)["code"] != testCase.code {
				t.Fatalf("status=%d body=%#v", status, body)
			}
			serialized, _ := json.Marshal(body)
			if strings.Contains(string(serialized), "current-secret") || strings.Contains(string(serialized), "New-password-2") {
				t.Fatalf("error response leaked credentials: %s", serialized)
			}
		})
	}
}

func TestAccountSettingsRequireCSRF(t *testing.T) {
	env := newEnvironment(t, nil)
	env.server.Credentials = &fakeAccountCredentials{username: "admin"}
	status, body, _ := env.request(t, http.MethodPut, "/api/settings/account", map[string]any{
		"current_password": "current-secret",
		"username":         "operator",
		"password":         "New-password-2",
	}, "")
	if status != http.StatusForbidden || body["error"].(map[string]any)["code"] != "csrf_invalid" {
		t.Fatalf("status=%d body=%#v", status, body)
	}
}
