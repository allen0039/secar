package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
)

type importRequest struct {
	Path      string `json:"path"`
	DryRun    bool   `json:"dry_run"`
	BatchSize int    `json:"batch_size"`
}

func (s *Server) createImport(w http.ResponseWriter, r *http.Request) {
	var request importRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid import request")
		return
	}
	operation, err := s.App.StartMomoImport(request.Path, request.DryRun, request.BatchSize)
	if err != nil {
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, "task_running", "an x1080 import is already running")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_import", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, operation)
}

func (s *Server) uploadImport(w http.ResponseWriter, r *http.Request) {
	const maxUpload = 512 << 20
	allowLongRequest(w)
	release, ok := s.acquireUploadSlot(w)
	if !ok {
		return
	}
	defer release()
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	upload, err := s.receiveMultipartFile(w, r, filepath.Join(s.App.Config.App.DataDir, "imports"), "momo-", ".csv")
	if err != nil {
		handleBodyError(w, err, "invalid_upload", "only .csv files are accepted")
		return
	}
	// The uploaded CSV is owned by the import task and removed when it
	// finishes. A path supplied through POST /api/imports is never touched.
	operation, err := s.App.StartMomoImportWithCleanup(upload.Path, upload.Fields.boolValue("dry_run"),
		upload.Fields.intValue("batch_size"), func(path string) { _ = os.Remove(path) })
	if err != nil {
		_ = os.Remove(upload.Path)
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, "task_running", "an x1080 import is already running")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_import", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"operation": operation,
		"file_name": upload.FileName,
		"stored_as": upload.Path,
	})
}

func (s *Server) listImports(w http.ResponseWriter, r *http.Request) {
	limit := parseLimit(r.URL.Query().Get("limit"), 20, 100)
	jobs, err := s.App.Store.ListImportJobs(r.Context(), limit)
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"imports": jobs})
}

func (s *Server) getImport(w http.ResponseWriter, r *http.Request) {
	job, err := s.App.Store.GetImportJob(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "import_not_found", "import job not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}
