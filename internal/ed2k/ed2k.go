// Package ed2k parses canonical ed2k:// file links and provides helpers for
// identifying split archives. It does not contact an eMule client.
package ed2k

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

var (
	extPartPattern = regexp.MustCompile(`(?i)\.part\d+\.rar$`)
	rarPartPattern = regexp.MustCompile(`(?i)\.r\d{2,3}$`)
	sevenZPattern  = regexp.MustCompile(`(?i)\.7z\.\d{3}$`)
	zipPartPattern = regexp.MustCompile(`(?i)\.z\d{2,3}$`)
	numericPattern = regexp.MustCompile(`(?i)\.\d{3}$`)
	partPattern    = regexp.MustCompile(`(?i)^(.*)[._ -](?:part|pt)[._ -]*\d{1,3}(?:\.[a-z0-9]+)?$`)
)

type Link struct {
	URI     string `json:"uri"`
	Hash    string `json:"hash"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	AICH    string `json:"aich,omitempty"`
	Sources int    `json:"sources,omitempty"`
	Index   int    `json:"index,omitempty"`
}

// Parse accepts the canonical ed2k://|file|name|size|hash|/ form, including
// optional p= and h= fields used by some generators.
func Parse(raw string) (Link, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(raw), "ed2k://") {
		return Link{}, errors.New("not an ED2K URI")
	}
	if len(raw) > 16<<10 || strings.ContainsAny(raw, "\r\n\x00") {
		return Link{}, errors.New("ED2K URI is invalid")
	}
	parts := strings.Split(raw, "|")
	if len(parts) < 5 || !strings.EqualFold(strings.TrimSpace(parts[1]), "file") {
		return Link{}, errors.New("invalid ED2K file URI")
	}
	name := strings.TrimSpace(parts[2])
	if decoded, err := url.PathUnescape(name); err == nil {
		name = decoded
	}
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	if name == "." || name == "/" {
		name = ""
	}
	hash := strings.ToLower(strings.TrimSpace(parts[4]))
	if len(hash) != 32 {
		return Link{}, errors.New("invalid ED2K hash")
	}
	decodedHash, err := hex.DecodeString(hash)
	if err != nil || len(decodedHash) != 16 {
		return Link{}, errors.New("invalid ED2K hash")
	}
	size, err := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64)
	if err != nil || size < 0 {
		size = 0
	}
	link := Link{URI: raw, Hash: hash, Name: name, Size: size}
	if link.Name == "" {
		link.Name = "ed2k-" + hash[:8]
	}
	for _, part := range parts[5:] {
		part = strings.TrimSpace(part)
		switch {
		case strings.HasPrefix(strings.ToLower(part), "h="):
			link.AICH = strings.ToLower(strings.TrimSpace(part[2:]))
		case strings.HasPrefix(strings.ToLower(part), "p="):
			if count, err := strconv.Atoi(strings.TrimSpace(part[2:])); err == nil && count > 0 {
				link.Sources = count
			}
		}
	}
	return link, nil
}

func Build(name string, size int64, hash string) (string, error) {
	name = path.Base(strings.TrimSpace(strings.ReplaceAll(name, `\`, "/")))
	hash = strings.ToLower(strings.TrimSpace(hash))
	if name == "" || name == "." {
		return "", errors.New("ED2K filename is required")
	}
	if size < 0 {
		return "", errors.New("ED2K size cannot be negative")
	}
	if len(hash) != 32 {
		return "", errors.New("ED2K hash must be 32 hex characters")
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return "", errors.New("ED2K hash must be 32 hex characters")
	}
	return fmt.Sprintf("ed2k://|file|%s|%d|%s|/", url.PathEscape(name), size, hash), nil
}

// MultipartGroup returns a stable key for split archives. A single-file link
// returns "". The grouping is intentionally conservative: it only recognizes
// common RAR, 7z, ZIP, numeric segment, and "part N" naming schemes.
func MultipartGroup(name string) string {
	base := path.Base(strings.TrimSpace(strings.ReplaceAll(name, `\`, "/")))
	if base == "" || base == "." {
		return ""
	}
	lower := strings.ToLower(base)
	switch {
	case extPartPattern.MatchString(base):
		return strings.TrimSuffix(lower, extPartPattern.FindString(base))
	case sevenZPattern.MatchString(lower):
		return strings.TrimSuffix(lower, sevenZPattern.FindString(lower))
	case zipPartPattern.MatchString(lower):
		return strings.TrimSuffix(lower, zipPartPattern.FindString(lower))
	case rarPartPattern.MatchString(lower):
		extension := rarPartPattern.FindString(lower)
		return strings.TrimSuffix(lower, extension)
	case numericPattern.MatchString(lower):
		return strings.TrimSuffix(lower, numericPattern.FindString(lower))
	}
	if captures := partPattern.FindStringSubmatch(base); len(captures) == 2 {
		return strings.ToLower(strings.TrimSpace(captures[1]))
	}
	return ""
}

func IsMultipart(name string) bool {
	return MultipartGroup(name) != ""
}

type Group struct {
	Key   string `json:"key"`
	Links []Link `json:"links"`
	Bytes int64  `json:"bytes"`
}

// GroupMultipart separates standalone files from split archives. It keeps
// every member so callers can import them all, while the group total lets a
// rule engine select or reject the package as one logical resource.
func GroupMultipart(links []Link) (standalone []Link, groups []Group) {
	index := make(map[string]int)
	for _, link := range links {
		key := MultipartGroup(link.Name)
		if key == "" {
			standalone = append(standalone, link)
			continue
		}
		position, ok := index[key]
		if !ok {
			position = len(groups)
			index[key] = position
			groups = append(groups, Group{Key: key})
		}
		groups[position].Links = append(groups[position].Links, link)
		groups[position].Bytes += link.Size
	}
	return standalone, groups
}
