package api

import (
	"context"
	"errors"
	"net/http"

	"mgb-light/internal/proxy"
)

// AccountCredentials is implemented by the web authentication layer
// (cmd/mgbd). It exposes only the operations the console needs: read the
// current username and rotate the login credentials. Stored hashes and
// passwords never cross this interface.
type AccountCredentials interface {
	Username() string
	UpdateCredentials(ctx context.Context, currentPassword, newUsername, newPassword string) error
}

// Errors returned by AccountCredentials.UpdateCredentials. Handlers map them to
// stable API codes; the messages never contain passwords.
var (
	ErrCurrentPasswordIncorrect = errors.New("current password is incorrect")
	ErrInvalidAccountUsername   = errors.New("invalid account username")
	ErrInvalidAccountPassword   = errors.New("invalid account password")
	ErrAccountUnchanged         = errors.New("at least one credential must change")
)

const minAccountPasswordLength = 8

type accountView struct {
	Enabled           bool   `json:"enabled"`
	Username          string `json:"username"`
	MinPasswordLength int    `json:"min_password_length"`
	CSRFToken         string `json:"csrf_token"`
}

func (s *Server) getAccountSettings(w http.ResponseWriter, r *http.Request) {
	token := s.ensureCSRF(w, r)
	view := accountView{
		Enabled:           s.Credentials != nil,
		MinPasswordLength: minAccountPasswordLength,
		CSRFToken:         token,
	}
	if s.Credentials != nil {
		view.Username = s.Credentials.Username()
	}
	writeJSON(w, http.StatusOK, view)
}

type accountUpdateRequest struct {
	CurrentPassword string `json:"current_password"`
	Username        string `json:"username"`
	Password        string `json:"password"`
}

func (s *Server) updateAccountSettings(w http.ResponseWriter, r *http.Request) {
	if s.Credentials == nil {
		writeError(w, http.StatusConflict, "account_auth_disabled",
			"Web 登录未启用：请先在服务端配置 MGB_AUTH_USER 与 MGB_AUTH_PASSWORD")
		return
	}
	var request accountUpdateRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid account update request")
		return
	}
	if err := s.Credentials.UpdateCredentials(r.Context(), request.CurrentPassword, request.Username, request.Password); err != nil {
		switch {
		case errors.Is(err, ErrCurrentPasswordIncorrect):
			writeError(w, http.StatusBadRequest, "invalid_current_password", "当前密码不正确")
		case errors.Is(err, ErrInvalidAccountUsername):
			writeError(w, http.StatusBadRequest, "invalid_account_username", "用户名需为 1-64 个字符，且不能包含空格或控制字符")
		case errors.Is(err, ErrInvalidAccountPassword):
			writeError(w, http.StatusBadRequest, "invalid_account_password", "新密码不符合强度要求：至少 8 位；少于 12 位时需混合字母与数字/符号")
		case errors.Is(err, ErrAccountUnchanged):
			writeError(w, http.StatusBadRequest, "account_unchanged", "用户名和新密码至少修改一项，且新密码不能与当前密码相同")
		default:
			s.Logger.Error("web login credential update failed", "error", proxy.RedactText(err.Error()))
			writeError(w, http.StatusInternalServerError, "account_update_failed", "账号更新失败，请稍后重试")
		}
		return
	}
	token := s.ensureCSRF(w, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"username":          s.Credentials.Username(),
		"re_login_required": true,
		"csrf_token":        token,
	})
}
