package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestTelegramSettingsAPIMasksAndClearsToken(t *testing.T) {
	env := newEnvironment(t, nil)
	token := "{{SECRET_q8r4vnce}}"
	csrf := env.csrf(t)

	status, body, _ := env.request(t, http.MethodPut, "/api/settings/integrations", map[string]any{
		"telegram_bot_token":             token,
		"telegram_chat_id":               "-100555",
		"telegram_notifications_enabled": true,
		"telegram_commands_enabled":      true,
		"telegram_import_enabled":        true,
		"telegram_allowed_user_ids":      []string{"42"},
	}, csrf)
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	settings, _ := body["settings"].(map[string]any)
	if settings["telegram_bot_token_present"] != true || settings["telegram_notifications_ready"] != true {
		t.Fatalf("saved Telegram settings are not reflected: %#v", settings)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), token) {
		t.Fatal("integration response leaked the Telegram bot token")
	}

	// A fresh GET must keep masking the saved token.
	status, body, _ = env.request(t, http.MethodGet, "/api/settings/integrations", nil, "")
	if status != http.StatusOK {
		t.Fatalf("get status=%d body=%#v", status, body)
	}
	encoded, err = json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), token) {
		t.Fatal("integration read leaked the Telegram bot token")
	}

	// An explicit empty token clears it and stops the notifier.
	csrf = env.csrf(t)
	status, body, _ = env.request(t, http.MethodPut, "/api/settings/integrations", map[string]any{
		"telegram_bot_token": "",
	}, csrf)
	if status != http.StatusOK {
		t.Fatalf("clear status=%d body=%#v", status, body)
	}
	settings, _ = body["settings"].(map[string]any)
	if settings["telegram_bot_token_present"] != false || settings["telegram_ready"] != false {
		t.Fatalf("explicit token clear was ignored: %#v", settings)
	}
}

func TestTelegramSettingsAPIRejectsEnablingWithoutAllowedUsers(t *testing.T) {
	env := newEnvironment(t, nil)
	token := "{{SECRET_qvq2m9xg}}"
	csrf := env.csrf(t)
	status, body, _ := env.request(t, http.MethodPut, "/api/settings/integrations", map[string]any{
		"telegram_bot_token":        token,
		"telegram_commands_enabled": true,
	}, csrf)
	if status != http.StatusBadRequest {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), token) {
		t.Fatal("validation error leaked the Telegram bot token")
	}
}
