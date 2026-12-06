package api

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/domain"
	"mgb-light/internal/exchange"
	"mgb-light/internal/importer/momo"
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
			writeError(w, http.StatusConflict, "task_running", "a resource CSV import is already running")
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
			writeError(w, http.StatusConflict, "task_running", "a resource CSV import is already running")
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

// Unified resource import. The resource pool and the capture page both open
// one drawer whose file picker accepts a CSV export or a SECAR ZIP/JSON
// package. The route is decided by the bytes on disk, never by the name or by
// a user-selected source: an operator cannot accidentally send a sehuatang CSV
// through the x1080 parser or import a misnamed file under the wrong parser.

const (
	resourceImportCSV  = "csv"
	resourceImportZIP  = "zip"
	resourceImportJSON = "json"
	// A JSON exchange bundle is allowed to be larger than an archive, so the
	// upload ceiling follows the bundle limit. Both existing parsers keep
	// enforcing their own archive/expanded-byte budgets after this.
	resourceImportMaxUpload = exchange.MaxBundleBytes
	// legacyCSVUploadMaxBytes is the ceiling the dedicated CSV upload endpoint
	// always enforced. The unified endpoint accepts larger ZIP/JSON packages,
	// but CSV content must still be rejected at the same bound before it can
	// reach the background importer.
	legacyCSVUploadMaxBytes int64 = 512 << 20
)

// csvResourceImportTooLarge reports whether CSV content exceeds the legacy CSV
// upload ceiling. It is a pure size check so tests can exercise the boundary
// without staging a real 512 MiB file.
func csvResourceImportTooLarge(size int64) bool {
	return size > legacyCSVUploadMaxBytes
}

// detectResourceImport inspects the actual content and returns the parser that
// must handle it. For JSON it returns the already-decoded bundle so a large
// document is parsed once.
func detectResourceImport(path string) (string, *domain.ExchangeBundle, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	header := make([]byte, 512)
	n, readErr := io.ReadFull(file, header)
	closeErr := file.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return "", nil, readErr
	}
	if closeErr != nil {
		return "", nil, closeErr
	}
	header = header[:n]
	trimmed := bytes.TrimLeft(header, " \t\r\n")
	if len(trimmed) >= 4 && trimmed[0] == 'P' && trimmed[1] == 'K' &&
		(trimmed[2] == 3 || trimmed[2] == 5 || trimmed[2] == 7) &&
		(trimmed[3] == 4 || trimmed[3] == 6 || trimmed[3] == 8) {
		return resourceImportZIP, nil, nil
	}
	if len(trimmed) > 0 && trimmed[0] == '{' {
		file, err := os.Open(path)
		if err != nil {
			return "", nil, err
		}
		bundle, decodeErr := exchange.Decode(file)
		closeErr := file.Close()
		if decodeErr != nil {
			return "", nil, fmt.Errorf("JSON 资源包无效：%w", decodeErr)
		}
		if closeErr != nil {
			return "", nil, closeErr
		}
		return resourceImportJSON, bundle, nil
	}
	file, err = os.Open(path)
	if err != nil {
		return "", nil, err
	}
	_, headerErr := momo.NewReader(file)
	closeErr = file.Close()
	if headerErr != nil {
		return "", nil, fmt.Errorf(
			"不支持的文件格式：既不是资源 CSV（%v），也不是 SECAR ZIP/JSON 资源包",
			headerErr,
		)
	}
	if closeErr != nil {
		return "", nil, closeErr
	}
	return resourceImportCSV, nil, nil
}

func (s *Server) uploadResourceImport(w http.ResponseWriter, r *http.Request) {
	allowLongRequest(w)
	release, ok := s.acquireUploadSlot(w)
	if !ok {
		return
	}
	defer release()
	r.Body = http.MaxBytesReader(w, r.Body, resourceImportMaxUpload)
	upload, err := s.receiveMultipartFile(w, r,
		filepath.Join(s.App.Config.App.DataDir, "imports"), "resource-",
		".csv", ".zip", ".json")
	if err != nil {
		handleBodyError(w, err, "invalid_upload", "resource import must be .csv, .zip or .json")
		return
	}
	kind, bundle, err := detectResourceImport(upload.Path)
	if err != nil {
		_ = os.Remove(upload.Path)
		writeError(w, http.StatusUnprocessableEntity, "invalid_file_format", err.Error())
		return
	}
	dryRun := upload.Fields.boolValue("dry_run")
	if kind == resourceImportCSV {
		// CSV keeps the legacy 512 MiB ceiling even though the unified endpoint
		// accepts larger resource packages. Reject it after content detection
		// but before any import job exists or an importer can read the file.
		info, statErr := os.Stat(upload.Path)
		if statErr != nil {
			_ = os.Remove(upload.Path)
			s.internalError(w, statErr)
			return
		}
		if csvResourceImportTooLarge(info.Size()) {
			_ = os.Remove(upload.Path)
			writeError(w, http.StatusRequestEntityTooLarge, "request_too_large",
				"CSV file exceeds the 512 MiB import limit")
			return
		}
		// The CSV task owns the temp file and removes it on every terminal
		// state. Starting the existing background task keeps the asynchronous
		// response semantics and the persisted import history unchanged.
		operation, err := s.App.StartMomoImportWithCleanup(upload.Path, dryRun,
			upload.Fields.intValue("batch_size"), func(path string) { _ = os.Remove(path) })
		if err != nil {
			_ = os.Remove(upload.Path)
			if errors.Is(err, tasks.ErrAlreadyRunning) {
				writeError(w, http.StatusConflict, "task_running", "a resource CSV import is already running")
				return
			}
			writeError(w, http.StatusBadRequest, "invalid_import", err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"kind": resourceImportCSV, "dry_run": dryRun, "file_name": upload.FileName,
			"stored_as": upload.Path, "operation": operation,
		})
		return
	}
	// Resource packages are processed synchronously, matching the exchange
	// endpoint: the caller receives final statistics in the same response.
	defer os.Remove(upload.Path)
	if kind == resourceImportZIP {
		file, openErr := os.Open(upload.Path)
		if openErr != nil {
			s.internalError(w, openErr)
			return
		}
		info, statErr := file.Stat()
		if statErr != nil {
			file.Close()
			s.internalError(w, statErr)
			return
		}
		archive, archiveErr := exchange.ReadArchive(file, info.Size())
		file.Close()
		if archiveErr != nil {
			writeError(w, http.StatusUnprocessableEntity, "invalid_exchange", archiveErr.Error())
			return
		}
		if mergeErr := exchange.MergeAttachments(archive.Bundle, archive.Attachments); mergeErr != nil {
			writeError(w, http.StatusUnprocessableEntity, "invalid_exchange", mergeErr.Error())
			return
		}
		bundle = archive.Bundle
	}
	if bundle == nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_exchange", "exchange bundle is empty")
		return
	}
	stats, err := s.App.ImportExchange(r.Context(), bundle, domain.ExchangeImportOptions{
		FileName: upload.FileName, DryRun: dryRun, BatchSize: 250, ImportPosts: true,
	})
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "exchange_import_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind": kind, "dry_run": dryRun, "file_name": upload.FileName, "stats": stats,
	})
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
