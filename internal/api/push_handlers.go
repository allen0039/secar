package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/rules"
	"mgb-light/internal/store"
)

func (s *Server) listPushRules(w http.ResponseWriter, r *http.Request) {
	items, err := s.App.Store.ListPushRules(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": items})
}

func (s *Server) getPushRule(w http.ResponseWriter, r *http.Request) {
	rule, err := s.App.Store.PushRuleByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "push_rule_not_found", "push rule not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

func (s *Server) savePushRule(w http.ResponseWriter, r *http.Request) {
	var rule rules.Rule
	if err := decodeJSON(w, r, &rule); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid push rule")
		return
	}
	if id := strings.TrimSpace(chi.URLParam(r, "id")); id != "" {
		rule.ID = id
	}
	if strings.TrimSpace(rule.ID) == "" {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d", rule.Name, timeNowUnixNano())))
		rule.ID = "push_" + hex.EncodeToString(sum[:])[:16]
	}
	if err := s.App.Store.SavePushRule(r.Context(), &rule); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_push_rule", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

func (s *Server) deletePushRule(w http.ResponseWriter, r *http.Request) {
	if err := s.App.Store.DeletePushRule(r.Context(), chi.URLParam(r, "id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "push_rule_not_found", "push rule not found")
			return
		}
		s.internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) previewPush(w http.ResponseWriter, r *http.Request) {
	plan, err := s.App.EvaluatePush(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "movie_not_found", "movie not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

type pushRequest struct {
	Apply bool `json:"apply"`
}

func (s *Server) applyPush(w http.ResponseWriter, r *http.Request) {
	var request pushRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &request); err != nil {
			writeRequestError(w, err, "invalid_json", "invalid push request")
			return
		}
	}
	plan, err := s.App.ApplyPush(r.Context(), chi.URLParam(r, "id"), request.Apply)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "movie_not_found", "movie not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) listPushRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.App.Store.PushRuleRuns(r.Context(), r.URL.Query().Get("movie_id"),
		parseLimit(r.URL.Query().Get("limit"), 50, 200))
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

// Kept behind a function to make tests able to replace time without adding a
// global clock dependency to the handler.
var timeNowUnixNano = func() int64 { return time.Now().UnixNano() }
