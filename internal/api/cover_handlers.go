package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/app"
	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
)

func (s *Server) repairMovieCover(w http.ResponseWriter, r *http.Request) {
	result, err := s.App.RepairMovieCover(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "movie_not_found", "movie not found")
		return
	}
	if errors.Is(err, app.ErrCoverUnavailable) {
		writeError(w, http.StatusUnprocessableEntity, "cover_unavailable", "没有可用的封面候选，原有记录已保留")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

type coverRepairRequest struct {
	Limit int `json:"limit"`
}

func (s *Server) repairCovers(w http.ResponseWriter, r *http.Request) {
	var request coverRepairRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &request); err != nil {
			writeRequestError(w, err, "invalid_json", "invalid cover repair request")
			return
		}
	}
	operation, err := s.App.StartCoverRepair(request.Limit)
	if err != nil {
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, "task_running", "a cover repair task is already running")
			return
		}
		writeError(w, http.StatusBadRequest, "cover_repair_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, operation)
}

func (s *Server) movieCoverCandidates(w http.ResponseWriter, r *http.Request) {
	view, err := s.App.MovieCoverCandidates(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "movie_not_found", "movie not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

type coverSelectRequest struct {
	CandidateID string `json:"candidate_id"`
	// Version is the state version the console rendered. When present, a stale
	// dialog cannot overwrite a newer choice made elsewhere.
	Version *int64 `json:"version,omitempty"`
}

func (s *Server) selectMovieCover(w http.ResponseWriter, r *http.Request) {
	var request coverSelectRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid cover selection request")
		return
	}
	if strings.TrimSpace(request.CandidateID) == "" {
		writeError(w, http.StatusBadRequest, "candidate_required", "candidate_id is required")
		return
	}
	view, err := s.App.SelectMovieCover(r.Context(), chi.URLParam(r, "id"), request.CandidateID, request.Version)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "cover_candidate_not_found", "cover candidate not found")
		return
	}
	if errors.Is(err, app.ErrCoverCandidateUnusable) {
		writeError(w, http.StatusUnprocessableEntity, "cover_candidate_unusable", "封面候选无法作为图片加载，原选择已保留")
		return
	}
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "cover_state_conflict", "封面已被其他操作更新，请重新打开候选面板")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

type coverRestoreRequest struct {
	Version *int64 `json:"version,omitempty"`
}

func (s *Server) restoreMovieCover(w http.ResponseWriter, r *http.Request) {
	var request coverRestoreRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &request); err != nil {
			writeRequestError(w, err, "invalid_json", "invalid cover restore request")
			return
		}
	}
	view, err := s.App.RestoreAutomaticCover(r.Context(), chi.URLParam(r, "id"), request.Version)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "movie_not_found", "movie not found")
		return
	}
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "cover_state_conflict", "封面已被其他操作更新，请重新打开候选面板")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// movieCoverCards resolves list posters in one batch so a page of cards does
// not trigger a movie, candidate and state lookup per image.
func (s *Server) movieCoverCards(w http.ResponseWriter, r *http.Request) {
	ids := strings.Split(r.URL.Query().Get("ids"), ",")
	cards, err := s.App.MovieCoverCards(r.Context(), ids)
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"covers": cards})
}

func (s *Server) serveMovieCover(w http.ResponseWriter, r *http.Request) {
	candidateID := strings.TrimSpace(r.URL.Query().Get("candidate"))
	// A named candidate is an exact preview: the panel renders those bytes and
	// later saves that same candidate, so serving a different candidate after a
	// failure would show the wrong source and fail the save. Only the automatic
	// path and the list-card opt-in may fall back.
	allowFallback := candidateID == "" || r.URL.Query().Get("fallback") == "1"
	media, err := s.App.ServeMovieCover(r.Context(), chi.URLParam(r, "id"), candidateID, allowFallback)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "cover_candidate_not_found", "cover candidate not found")
		return
	}
	if errors.Is(err, app.ErrCoverUnavailable) {
		writeError(w, http.StatusNotFound, "cover_unavailable", "cover unavailable")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "cover_fetch_failed", "cover fetch failed")
		return
	}
	if len(media.Data) == 0 {
		writeError(w, http.StatusNotFound, "cover_unavailable", "cover unavailable")
		return
	}
	w.Header().Set("Content-Type", media.ContentType)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Cover-Source", media.Source)
	w.Header().Set("X-Cover-Candidate", media.CandidateID)
	if media.Fallback {
		w.Header().Set("X-Cover-Fallback", "1")
	}
	if media.FromCache {
		w.Header().Set("X-Cover-Cache", "hit")
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(media.Data)
	}
}

func (s *Server) serveCover(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(strings.TrimSpace(chi.URLParam(r, "file")))
	if name == "." || name != chi.URLParam(r, "file") || !strings.HasSuffix(strings.ToLower(name), ".jpg") {
		writeError(w, http.StatusNotFound, "not_found", "cover not found")
		return
	}
	path := filepath.Join(s.App.Config.App.DataDir, "covers", name)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		writeError(w, http.StatusNotFound, "not_found", "cover not found")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeFile(w, r, path)
}
