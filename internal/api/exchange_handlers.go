package api

import (
	"errors"
	"net/http"
	"os"
	"strings"

	"mgb-light/internal/domain"
	"mgb-light/internal/exchange"
)

func (s *Server) exportExchange(w http.ResponseWriter, r *http.Request) {
	movieID := strings.TrimSpace(r.URL.Query().Get("movie_id"))
	sourceID := strings.TrimSpace(r.URL.Query().Get("source"))
	if strings.EqualFold(sourceID, "x1080") {
		sourceID = "agaghhh"
	}
	limit, maximum := 5000, 50000
	if sourceID != "" {
		limit, maximum = 500000, 500000
	}
	limit = parseLimit(r.URL.Query().Get("limit"), limit, maximum)
	includePayload := r.URL.Query().Get("include_payload") == "1"
	bundle, err := s.App.ExportExchange(r.Context(), movieID, sourceID, limit, includePayload)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "zip") {
		attachments, err := exchange.AttachmentsFromBundle(bundle)
		if err != nil {
			s.internalError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="`+exchangeExportName(sourceID, "zip")+`"`)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if err := exchange.EncodeArchive(w, bundle, attachments); err != nil {
			s.Logger.Warn("write exchange zip export", "error", err.Error())
		}
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+exchangeExportName(sourceID, "json")+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := exchange.Encode(w, bundle); err != nil {
		s.Logger.Warn("write exchange export", "error", err.Error())
	}
}

func exchangeExportName(sourceID, extension string) string {
	name := "mgb-exchange"
	switch strings.TrimSpace(sourceID) {
	case "sehuatang":
		name = "sehuatang-exchange"
	case "agaghhh", "x1080":
		name = "x1080-exchange"
	}
	return name + "." + extension
}

func (s *Server) importExchange(w http.ResponseWriter, r *http.Request) {
	allowLongRequest(w)
	release, ok := s.acquireUploadSlot(w)
	if !ok {
		return
	}
	defer release()
	// Keep a single MaxBytesReader so an oversized body surfaces as
	// *http.MaxBytesError (413) rather than a generic decode error.
	bundle, err := exchange.Decode(http.MaxBytesReader(w, r.Body, exchange.MaxBundleBytes))
	if err != nil {
		writeRequestError(w, err, "invalid_exchange", "exchange bundle is invalid")
		return
	}
	dryRun := r.URL.Query().Get("dry_run") == "1"
	stats, err := s.App.ImportExchange(r.Context(), bundle, domain.ExchangeImportOptions{
		DryRun: dryRun, BatchSize: 250, ImportPosts: true,
	})
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "exchange_import_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dry_run": dryRun, "stats": stats})
}

func (s *Server) uploadExchange(w http.ResponseWriter, r *http.Request) {
	allowLongRequest(w)
	release, ok := s.acquireUploadSlot(w)
	if !ok {
		return
	}
	defer release()
	r.Body = http.MaxBytesReader(w, r.Body, exchange.MaxArchiveBytes)
	upload, err := s.receiveMultipartFile(w, r, s.tempUploadDir("exchange"), "exchange-", ".json", ".zip")
	if err != nil {
		handleBodyError(w, err, "invalid_upload", "exchange upload must be .json or .zip")
		return
	}
	defer os.Remove(upload.Path)
	name := strings.ToLower(upload.FileName)
	var bundle *domain.ExchangeBundle
	switch {
	case strings.HasSuffix(name, ".json"):
		file, openErr := os.Open(upload.Path)
		if openErr != nil {
			s.internalError(w, openErr)
			return
		}
		bundle, err = exchange.Decode(file)
		file.Close()
	case strings.HasSuffix(name, ".zip"):
		// ReadArchive needs io.ReaderAt; the archive stays on disk and is
		// never loaded into memory as a whole.
		file, openErr := os.Open(upload.Path)
		if openErr != nil {
			s.internalError(w, openErr)
			return
		}
		info, statErr := file.Stat()
		if statErr != nil {
			file.Close()
			err = statErr
			break
		}
		archive, archiveErr := exchange.ReadArchive(file, info.Size())
		err = archiveErr
		if archiveErr == nil {
			err = exchange.MergeAttachments(archive.Bundle, archive.Attachments)
			bundle = archive.Bundle
		}
		file.Close()
	default:
		writeError(w, http.StatusUnprocessableEntity, "invalid_file_type", "exchange upload must be .json or .zip")
		return
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.internalError(w, err)
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_exchange", err.Error())
		return
	}
	dryRun := upload.Fields.boolValue("dry_run")
	stats, err := s.App.ImportExchange(r.Context(), bundle, domain.ExchangeImportOptions{
		FileName: upload.FileName, DryRun: dryRun, BatchSize: 250, ImportPosts: true,
	})
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "exchange_import_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dry_run": dryRun, "file_name": upload.FileName, "stats": stats,
	})
}
