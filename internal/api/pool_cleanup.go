package api

import (
	"errors"
	"net/http"
	"slices"

	"mgb-light/internal/app"
	"mgb-light/internal/store"
)

func (s *Server) cleanResourcePool(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Scope   string `json:"scope"`
		Source  string `json:"source"`
		JobID   string `json:"job_id"`
		Confirm string `json:"confirm"`
	}
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_cleanup", "清理请求无效")
		return
	}
	sources := collectionSourceIDs()
	valid := false
	switch request.Scope {
	case "all":
		valid = request.Source == "" && request.JobID == "" && request.Confirm == "清空资源池"
	case "source":
		valid = slices.Contains(sources, request.Source) && request.JobID == "" && request.Confirm == request.Source
		sources = []string{request.Source}
	case "import":
		valid = request.Source == "" && request.JobID != "" && request.Confirm == request.JobID
	}
	if !valid {
		writeError(w, http.StatusBadRequest, "invalid_cleanup", "请选择有效的清理范围并确认操作")
		return
	}
	operation, err := s.App.StartPoolCleanup(r.Context(), sources, request.JobID)
	switch {
	case errors.Is(err, app.ErrPoolCleanupBusy), errors.Is(err, app.ErrPoolImportUnavailable):
		writeError(w, http.StatusConflict, "pool_cleanup_unavailable", err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "import_not_found", "导入批次不存在")
	case err != nil:
		s.internalError(w, err)
	default:
		writeJSON(w, http.StatusAccepted, operation)
	}
}
