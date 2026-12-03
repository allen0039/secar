// Package exchange validates portable mgb-light resource bundles and safely
// reads ZIP attachment packages.
package exchange

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"mgb-light/internal/domain"
)

const (
	MaxBundleBytes     = 768 << 20
	MaxArchiveBytes    = 512 << 20
	MaxArchiveExpanded = 1 << 30
	MaxArchiveFile     = 32 << 20
	MaxBundleMovies    = 200000
	MaxBundlePosts     = 200000
	MaxBundleResources = 500000
)

type Attachment struct {
	ResourceID string
	Name       string
	Data       []byte
	SHA256     string
}

type Archive struct {
	Bundle      *domain.ExchangeBundle
	Attachments []Attachment
}

func Decode(reader io.Reader) (*domain.ExchangeBundle, error) {
	limited := &io.LimitedReader{R: reader, N: MaxBundleBytes + 1}
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()
	bundle, err := decodeBundle(decoder)
	if err != nil {
		return nil, fmt.Errorf("decode exchange bundle: %w", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err != nil {
			return nil, fmt.Errorf("exchange bundle must contain one JSON object: %w", err)
		}
		return nil, errors.New("exchange bundle must contain one JSON object")
	}
	if limited.N == 0 {
		return nil, errors.New("exchange bundle exceeds byte limit")
	}
	if err := Validate(bundle); err != nil {
		return nil, err
	}
	return bundle, nil
}

func decodeBundle(decoder *json.Decoder) (*domain.ExchangeBundle, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if token != json.Delim('{') {
		return nil, errors.New("expected a JSON object")
	}
	var bundle domain.ExchangeBundle
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		field := token.(string)
		switch {
		case strings.EqualFold(field, "format"):
			err = decoder.Decode(&bundle.Format)
		case strings.EqualFold(field, "exported_at"):
			err = decoder.Decode(&bundle.ExportedAt)
		case strings.EqualFold(field, "movies"):
			bundle.Movies, err = decodeBundleItems[domain.Movie](decoder, MaxBundleMovies)
		case strings.EqualFold(field, "posts"):
			bundle.Posts, err = decodeBundleItems[domain.ExchangePost](decoder, MaxBundlePosts)
		case strings.EqualFold(field, "resources"):
			bundle.Resources, err = decodeBundleItems[domain.ExchangeResource](decoder, MaxBundleResources)
		default:
			return nil, fmt.Errorf("unknown field %q", field)
		}
		if err != nil {
			return nil, err
		}
	}
	_, err = decoder.Token()
	return &bundle, err
}

func decodeBundleItems[Item any](decoder *json.Decoder, limit int) ([]Item, error) {
	token, err := decoder.Token()
	if err != nil || token == nil {
		return nil, err
	}
	if token != json.Delim('[') {
		return nil, errors.New("expected a JSON array")
	}
	items := []Item{}
	for decoder.More() {
		if len(items) == limit {
			return nil, errors.New("exchange bundle exceeds item limits")
		}
		var item Item
		if err := decoder.Decode(&item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	_, err = decoder.Token()
	return items, err
}

func Encode(writer io.Writer, bundle *domain.ExchangeBundle) error {
	if bundle == nil {
		return errors.New("exchange bundle is required")
	}
	if bundle.Format == "" {
		bundle.Format = domain.ExchangeFormat
	}
	if bundle.ExportedAt.IsZero() {
		bundle.ExportedAt = time.Now().UTC()
	}
	if err := Validate(bundle); err != nil {
		return err
	}
	buffer := bufio.NewWriter(writer)
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	if _, err := buffer.WriteString(`{"format":`); err != nil {
		return err
	}
	if err := encoder.Encode(bundle.Format); err != nil {
		return err
	}
	if _, err := buffer.WriteString(`,"exported_at":`); err != nil {
		return err
	}
	if err := encoder.Encode(bundle.ExportedAt); err != nil {
		return err
	}
	if err := encodeBundleItems(buffer, encoder, `,"movies":`, bundle.Movies); err != nil {
		return err
	}
	if err := encodeBundleItems(buffer, encoder, `,"posts":`, bundle.Posts); err != nil {
		return err
	}
	if err := encodeBundleItems(buffer, encoder, `,"resources":`, bundle.Resources); err != nil {
		return err
	}
	if _, err := buffer.WriteString("}\n"); err != nil {
		return err
	}
	return buffer.Flush()
}

func encodeBundleItems[Item any](buffer *bufio.Writer, encoder *json.Encoder, field string, items []Item) error {
	if _, err := buffer.WriteString(field); err != nil {
		return err
	}
	if items == nil {
		_, err := buffer.WriteString("null")
		return err
	}
	if err := buffer.WriteByte('['); err != nil {
		return err
	}
	for index := range items {
		if index > 0 {
			if err := buffer.WriteByte(','); err != nil {
				return err
			}
		}
		if err := encoder.Encode(&items[index]); err != nil {
			return err
		}
	}
	return buffer.WriteByte(']')
}

func Validate(bundle *domain.ExchangeBundle) error {
	if bundle == nil {
		return errors.New("exchange bundle is required")
	}
	if bundle.Format != domain.ExchangeFormat {
		return fmt.Errorf("unsupported exchange format %q", bundle.Format)
	}
	if len(bundle.Movies) > MaxBundleMovies || len(bundle.Posts) > MaxBundlePosts ||
		len(bundle.Resources) > MaxBundleResources {
		return errors.New("exchange bundle exceeds item limits")
	}
	for index := range bundle.Movies {
		if strings.TrimSpace(bundle.Movies[index].Title) == "" {
			return fmt.Errorf("movie %d has no title", index)
		}
	}
	for index := range bundle.Resources {
		resource := &bundle.Resources[index]
		if strings.TrimSpace(resource.SourceID) == "" || strings.TrimSpace(resource.AssetType) == "" ||
			strings.TrimSpace(resource.URI) == "" {
			return fmt.Errorf("resource %d requires source_id, asset_type, and uri", index)
		}
		if resource.PayloadBase64 != "" {
			data, err := base64.StdEncoding.DecodeString(resource.PayloadBase64)
			if err != nil || len(data) == 0 || len(data) > 5<<20 {
				return fmt.Errorf("resource %d has an invalid payload", index)
			}
		}
	}
	return nil
}

func ResourcePayload(resource domain.ExchangeResource) (*domain.TorrentPayload, error) {
	if resource.PayloadBase64 == "" {
		return nil, nil
	}
	data, err := base64.StdEncoding.DecodeString(resource.PayloadBase64)
	if err != nil {
		return nil, errors.New("exchange resource payload is not valid base64")
	}
	if len(data) == 0 || len(data) > domainTorrentPayloadLimit {
		return nil, errors.New("exchange resource payload size is invalid")
	}
	name := strings.TrimSpace(resource.PayloadName)
	if name == "" {
		name = "attachment.torrent"
	}
	mimeType := strings.TrimSpace(resource.PayloadMIME)
	if mimeType == "" {
		mimeType = "application/x-bittorrent"
	}
	sum := resource.PayloadSHA256
	if sum == "" {
		digest := sha256.Sum256(data)
		sum = hex.EncodeToString(digest[:])
	}
	return &domain.TorrentPayload{
		FileName: name, MIMEType: mimeType, Size: int64(len(data)),
		SHA256: strings.ToLower(sum), Data: data,
	}, nil
}

// Keep this local so exchange does not import store (which imports domain).
const domainTorrentPayloadLimit = 5 << 20

// ReadArchive expects bundle.json at the root plus optional
// attachments/<resource-id>/<filename> members. It rejects traversal, symlinks,
// oversized members, and duplicate attachment destinations.
//
// The expanded-byte budget is enforced against bytes actually decompressed, not
// the (attacker-controlled) UncompressedSize64 header, so a forged header
// cannot smuggle a decompression bomb past MaxArchiveExpanded.
func ReadArchive(reader io.ReaderAt, size int64) (*Archive, error) {
	if size <= 0 || size > MaxArchiveBytes {
		return nil, errors.New("exchange archive is empty or too large")
	}
	archive, err := zip.NewReader(reader, size)
	if err != nil {
		return nil, errors.New("exchange archive is not a valid ZIP file")
	}
	var bundle *domain.ExchangeBundle
	var attachments []Attachment
	seen := map[string]bool{}
	var expanded uint64
	for _, entry := range archive.File {
		raw := strings.ReplaceAll(entry.Name, `\`, "/")
		name := path.Clean(raw)
		if name == "." || name == ".." || strings.HasPrefix(name, "../") ||
			strings.HasPrefix(name, "/") || strings.Contains(raw, "\x00") {
			return nil, errors.New("exchange archive contains an unsafe path")
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("exchange archive member %s is a symbolic link", name)
		}
		if entry.FileInfo().IsDir() {
			continue
		}
		// bundle.json may be as large as a standalone bundle; every attachment
		// is capped at MaxArchiveFile. Both count toward MaxArchiveExpanded.
		memberLimit := int64(MaxArchiveFile)
		if name == "bundle.json" {
			memberLimit = int64(MaxBundleBytes)
		} else if entry.UncompressedSize64 > uint64(memberLimit) {
			return nil, fmt.Errorf("exchange archive member %s is too large", name)
		}
		remaining := int64(MaxArchiveExpanded) - int64(expanded)
		if remaining <= 0 {
			return nil, errors.New("exchange archive expands beyond the total size limit")
		}
		switch {
		case name == "bundle.json":
			file, err := entry.Open()
			if err != nil {
				return nil, err
			}
			limited := &countingLimitReader{reader: file, remaining: memberLimit + 1}
			bundle, err = Decode(limited)
			closeErr := file.Close()
			if err != nil {
				return nil, err
			}
			if closeErr != nil {
				return nil, closeErr
			}
			if limited.read > memberLimit {
				return nil, fmt.Errorf("exchange archive member %s is too large", name)
			}
			expanded += uint64(limited.read)
			if expanded > MaxArchiveExpanded {
				return nil, errors.New("exchange archive expands beyond the total size limit")
			}
		case strings.HasPrefix(name, "attachments/"):
			parts := strings.Split(strings.TrimPrefix(name, "attachments/"), "/")
			if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
				return nil, fmt.Errorf("invalid attachment path %s", name)
			}
			key := parts[0] + "/" + parts[1]
			if seen[key] {
				return nil, fmt.Errorf("duplicate attachment %s", key)
			}
			seen[key] = true
			file, err := entry.Open()
			if err != nil {
				return nil, err
			}
			budget := memberLimit
			if remaining < budget {
				budget = remaining
			}
			limited := &countingLimitReader{reader: file, remaining: budget + 1}
			data, readErr := io.ReadAll(limited)
			closeErr := file.Close()
			if readErr != nil {
				return nil, readErr
			}
			if closeErr != nil {
				return nil, closeErr
			}
			expanded += uint64(limited.read)
			if expanded > MaxArchiveExpanded {
				return nil, errors.New("exchange archive expands beyond the total size limit")
			}
			if len(data) == 0 || len(data) > MaxArchiveFile {
				return nil, fmt.Errorf("attachment %s is empty or too large", key)
			}
			digest := sha256.Sum256(data)
			attachments = append(attachments, Attachment{
				ResourceID: parts[0], Name: parts[1], Data: data,
				SHA256: hex.EncodeToString(digest[:]),
			})
		}
	}
	if bundle == nil {
		return nil, errors.New("exchange archive has no bundle.json")
	}
	resourceIDs := make(map[string]struct{}, len(bundle.Resources))
	for index := range bundle.Resources {
		resourceIDs[bundle.Resources[index].ID] = struct{}{}
	}
	for index := range attachments {
		attachment := &attachments[index]
		if _, ok := resourceIDs[attachment.ResourceID]; !ok {
			return nil, fmt.Errorf("attachment %s references an unknown resource", attachment.ResourceID)
		}
	}
	return &Archive{Bundle: bundle, Attachments: attachments}, nil
}

// countingLimitReader tracks how many bytes were actually read, so the caller
// can charge the real expanded size against the archive budget even when the
// ZIP header lies about it.
type countingLimitReader struct {
	reader    io.Reader
	remaining int64
	read      int64
}

func (c *countingLimitReader) Read(p []byte) (int, error) {
	if c.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > c.remaining {
		p = p[:c.remaining]
	}
	n, err := c.reader.Read(p)
	c.remaining -= int64(n)
	c.read += int64(n)
	return n, err
}

func MergeAttachments(bundle *domain.ExchangeBundle, attachments []Attachment) error {
	if bundle == nil {
		return errors.New("exchange bundle is required")
	}
	byID := make(map[string]*domain.ExchangeResource, len(bundle.Resources))
	for index := range bundle.Resources {
		byID[bundle.Resources[index].ID] = &bundle.Resources[index]
	}
	for _, attachment := range attachments {
		resource := byID[attachment.ResourceID]
		if resource == nil {
			return fmt.Errorf("attachment references unknown resource %s", attachment.ResourceID)
		}
		if resource.PayloadBase64 != "" {
			return fmt.Errorf("resource %s already has a payload", resource.ID)
		}
		resource.PayloadBase64 = base64.StdEncoding.EncodeToString(attachment.Data)
		resource.PayloadName = attachment.Name
		resource.PayloadMIME = "application/x-bittorrent"
		resource.PayloadSHA256 = attachment.SHA256
	}
	return Validate(bundle)
}

func EncodeArchive(writer io.Writer, bundle *domain.ExchangeBundle, attachments map[string]Attachment) error {
	if bundle == nil {
		return errors.New("exchange bundle is required")
	}
	// The bundle is written into the archive, so inline base64 payloads would
	// double every attachment. EncodeArchive owns attachments/ members via the
	// map, and MergeAttachments restores the payload on import; callers pass
	// bundles whose payloads have already been lifted out (see
	// AttachmentsFromBundle).
	zipWriter := zip.NewWriter(writer)
	bundleEntry, err := zipWriter.Create("bundle.json")
	if err != nil {
		return err
	}
	if err := Encode(bundleEntry, bundle); err != nil {
		zipWriter.Close()
		return err
	}
	for _, attachment := range attachments {
		entry, err := zipWriter.Create("attachments/" + attachment.ResourceID + "/" + path.Base(attachment.Name))
		if err != nil {
			zipWriter.Close()
			return err
		}
		if _, err := io.Copy(entry, bytes.NewReader(attachment.Data)); err != nil {
			zipWriter.Close()
			return err
		}
	}
	return zipWriter.Close()
}

// AttachmentsFromBundle moves inline base64 payloads out of the bundle and
// returns them as a map ready for EncodeArchive. It mutates the bundle in
// place; callers that need the payloads should treat the bundle as consumed.
func AttachmentsFromBundle(bundle *domain.ExchangeBundle) (map[string]Attachment, error) {
	if bundle == nil {
		return nil, errors.New("exchange bundle is required")
	}
	attachments := map[string]Attachment{}
	for index := range bundle.Resources {
		resource := &bundle.Resources[index]
		if resource.PayloadBase64 == "" {
			continue
		}
		payload, err := ResourcePayload(*resource)
		if err != nil {
			return nil, err
		}
		if payload == nil {
			continue
		}
		name := payload.FileName
		if path.Ext(name) == "" {
			name += ".torrent"
		}
		attachments[resource.ID] = Attachment{
			ResourceID: resource.ID, Name: name, Data: payload.Data, SHA256: payload.SHA256,
		}
		resource.PayloadBase64 = ""
		resource.PayloadName = ""
		resource.PayloadMIME = ""
		resource.PayloadSHA256 = ""
	}
	return attachments, nil
}
