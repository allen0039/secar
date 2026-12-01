package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The three upload endpoints share a small concurrency budget. A client with
// valid credentials can otherwise open many slow multipart bodies and keep
// them alive for the long-request grace period.
const maxConcurrentUploads = 2

// uploadFields collects the non-file multipart fields while the file part is
// streamed to disk. FormData order is controlled by the client, so fields may
// arrive before or after the file and must not require ParseMultipartForm.
type uploadFields map[string]string

func (f uploadFields) boolValue(name string) bool {
	value := strings.ToLower(strings.TrimSpace(f[name]))
	return value == "1" || value == "true"
}

func (f uploadFields) intValue(name string) int {
	parsed, err := strconv.Atoi(strings.TrimSpace(f[name]))
	if err != nil {
		return 0
	}
	return parsed
}

// maxUploadFieldBytes caps a non-file multipart field so a hostile body cannot
// use fields to blow past memory limits.
const maxUploadFieldBytes = 4096

type receivedUpload struct {
	Path     string
	FileName string
	Fields   uploadFields
}

// receiveMultipartFile streams the first "file" part into dir using a unique
// temporary name. It never calls ParseMultipartForm, so large bodies are not
// buffered in the container /tmp tmpfs. The caller owns cleanup of the path.
func (s *Server) receiveMultipartFile(w http.ResponseWriter, r *http.Request, dir, prefix string, allowedExts ...string) (*receivedUpload, error) {
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, errInvalidMultipart
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	fields := uploadFields{}
	var received *receivedUpload
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			cleanupUpload(received)
			return nil, err
		}
		name := part.FormName()
		if name != "file" {
			value, readErr := io.ReadAll(io.LimitReader(part, maxUploadFieldBytes))
			part.Close()
			if readErr != nil {
				cleanupUpload(received)
				return nil, readErr
			}
			fields[name] = strings.TrimSpace(string(value))
			continue
		}
		if received != nil {
			// Only one file part is honoured; ignore extras instead of letting
			// a client smuggle a second path past validation.
			part.Close()
			continue
		}
		fileName := filepath.Base(strings.TrimSpace(part.FileName()))
		if fileName == "." || fileName == string(filepath.Separator) {
			part.Close()
			return nil, errInvalidUploadExtension
		}
		ext := strings.ToLower(filepath.Ext(fileName))
		if len(allowedExts) > 0 && !containsStringFold(allowedExts, ext) {
			part.Close()
			return nil, errInvalidUploadExtension
		}
		suffix := make([]byte, 8)
		if _, err := rand.Read(suffix); err != nil {
			part.Close()
			return nil, err
		}
		destination := filepath.Join(dir, prefix+hex.EncodeToString(suffix)+ext)
		output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			part.Close()
			return nil, err
		}
		written, copyErr := io.Copy(output, part)
		closeErr := output.Close()
		part.Close()
		if copyErr != nil {
			_ = os.Remove(destination)
			return nil, copyErr
		}
		if closeErr != nil {
			_ = os.Remove(destination)
			return nil, closeErr
		}
		if written == 0 {
			_ = os.Remove(destination)
			return nil, errEmptyUpload
		}
		received = &receivedUpload{Path: destination, FileName: fileName}
	}
	if received == nil {
		return nil, errUploadFileRequired
	}
	received.Fields = fields
	return received, nil
}

var (
	errInvalidMultipart       = errors.New("invalid multipart body")
	errInvalidUploadExtension = errors.New("invalid upload file extension")
	errUploadFileRequired     = errors.New("upload file part is required")
	errEmptyUpload            = errors.New("upload file is empty")
)

func cleanupUpload(upload *receivedUpload) {
	if upload != nil && upload.Path != "" {
		_ = os.Remove(upload.Path)
	}
}

func containsStringFold(values []string, target string) bool {
	for _, value := range values {
		if strings.EqualFold(value, target) {
			return true
		}
	}
	return false
}

// acquireUploadSlot reserves one of the global upload slots without blocking.
// A full budget is a retryable 429 rather than a slow queue.
func (s *Server) acquireUploadSlot(w http.ResponseWriter) (release func(), ok bool) {
	if s.uploadSlots == nil {
		return func() {}, true
	}
	select {
	case s.uploadSlots <- struct{}{}:
		return func() { <-s.uploadSlots }, true
	default:
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusTooManyRequests, "upload_busy", "too many concurrent uploads; retry shortly")
		return func() {}, false
	}
}

// handleBodyError maps a request-body failure to the correct status. A body
// that exceeded MaxBytesReader is 413; every other decode/multipart problem is
// the caller-provided 400-class error.
func handleBodyError(w http.ResponseWriter, err error, code, message string) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeError(w, http.StatusRequestEntityTooLarge, "request_too_large", "request body exceeds the configured limit")
		return
	}
	if errors.Is(err, errInvalidUploadExtension) {
		writeError(w, http.StatusUnprocessableEntity, "invalid_file_type", message)
		return
	}
	if errors.Is(err, errUploadFileRequired) {
		writeError(w, http.StatusBadRequest, "file_required", `multipart field "file" is required`)
		return
	}
	if errors.Is(err, errEmptyUpload) {
		writeError(w, http.StatusUnprocessableEntity, "empty_file", "uploaded file is empty")
		return
	}
	if errors.Is(err, errInvalidMultipart) {
		writeError(w, http.StatusBadRequest, "invalid_upload", "request is not a valid multipart upload")
		return
	}
	writeError(w, http.StatusBadRequest, code, "upload failed")
}

// writeRequestError is the JSON-body counterpart of handleBodyError. It maps
// an oversized body to 413 while preserving each endpoint's 400 error code.
func writeRequestError(w http.ResponseWriter, err error, code, message string) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeError(w, http.StatusRequestEntityTooLarge, "request_too_large", "request body exceeds the configured limit")
		return
	}
	writeError(w, http.StatusBadRequest, code, message)
}

// tempUploadDir is on the data volume, never the small read-only /tmp tmpfs.
func (s *Server) tempUploadDir(name string) string {
	return filepath.Join(s.App.Config.App.DataDir, "tmp", name)
}
