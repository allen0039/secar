package momo

import (
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	ed2kutil "mgb-light/internal/ed2k"
	"mgb-light/internal/match"
)

var (
	tagPattern   = regexp.MustCompile(`[\p{Han}A-Za-z0-9][\p{Han}A-Za-z0-9_+.-]{1,30}`)
	sizePattern  = regexp.MustCompile(`(?i)^([0-9]+(?:\.[0-9]+)?)\s*(B|KB|KIB|MB|MIB|GB|GIB|TB|TIB)?$`)
	qualityTerms = []string{"8K", "4K", "2160P", "1440P", "1080P", "720P", "60FPS", "HEVC", "H265", "H264", "VR"}
)

type Magnet struct {
	URI      string `json:"uri"`
	Infohash string `json:"infohash"`
	Display  string `json:"display,omitempty"`
	Index    int    `json:"index"`
}

type ED2KLink struct {
	URI   string `json:"uri"`
	Hash  string `json:"hash"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Index int    `json:"index"`
}

type Row struct {
	RowNumber int

	ID          string
	Title       string
	Content     string
	URL         string
	Images      []string
	Magnets     []Magnet
	ED2K        []ED2KLink
	Code        string
	RawCode     string
	SizeBytes   int64
	Uncensored  bool
	Author      string
	ForumID     string
	ForumType   string
	ForumName   string
	MagnetKey   string
	PublishedAt string
	CreatedAt   string
	SourceSite  string
	// TitleFromSource reports whether the export supplied its own title. The
	// parser still fills Title from the code or an untitled placeholder, so a
	// record without usable links must not treat that fallback as usable post
	// information.
	TitleFromSource bool
	// URLValid reports whether the export's post URL is an absolute http(s)
	// URL. It helps decide whether a link-less record still carries an
	// identifiable post worth retaining.
	URLValid bool
	// NoUsableLinks marks a record whose link field was read but produced no
	// valid magnet or ED2K link. It is a record-level data anomaly, not a
	// structural CSV error: the rest of the row still carries a usable post.
	NoUsableLinks bool
	Duration      string
	Resolution    string
	Format        string
	Language      string
	Subtitles     bool
	CoverURL      string
	Screenshots   []string
	Posters       []string
	Tags          []string
	Categories    []string
	Rating        float64
	InEmby        bool
	EmbyItemID    string
	Downloaded    bool
	ImportID      string
	Quality       []string
	Warnings      []string
}

func parseRecord(header map[string]int, record []string, rowNumber int) (*Row, error) {
	read := func(key string) string {
		index, ok := header[key]
		if !ok || index < 0 || index >= len(record) {
			return ""
		}
		return strings.TrimSpace(strings.TrimPrefix(record[index], "\ufeff"))
	}
	row := &Row{
		RowNumber:       rowNumber,
		ID:              read("id"),
		Title:           strings.TrimSpace(read("title")),
		TitleFromSource: read("title") != "",
		Content:         read("content"),
		URL:             read("url"),
		RawCode:         read("code"),
		Author:          read("author"),
		ForumID:         read("forum_id"),
		ForumType:       read("forum_type"),
		ForumName:       read("forum_name"),
		MagnetKey:       read("magnet_hash"),
		PublishedAt:     read("published_at"),
		CreatedAt:       read("created_at"),
		SourceSite:      strings.ToLower(read("source_site")),
		Duration:        read("duration"),
		Resolution:      read("resolution"),
		Format:          read("format"),
		Language:        read("language"),
		CoverURL:        read("cover_url"),
		EmbyItemID:      read("emby_item_id"),
		ImportID:        read("import_identity"),
	}
	if row.ID == "" {
		return nil, errors.New("id is empty")
	}
	row.Code = match.NormalizeCode(row.RawCode)
	row.SizeBytes, row.Warnings = ParseSize(read("size"))
	row.Uncensored = parseBool(read("is_uncensored"))
	row.Subtitles = parseBool(read("subtitles"))
	row.InEmby = parseBool(read("in_emby"))
	row.Downloaded = parseBool(read("is_downloaded"))
	if raw := read("rating"); raw != "" {
		if value, err := strconv.ParseFloat(raw, 64); err == nil {
			row.Rating = value
		}
	}
	row.Images = ParseStringList(read("images"), &row.Warnings)
	row.Screenshots = ParseStringList(read("screenshot_urls"), &row.Warnings)
	row.Posters = ParseStringList(read("poster_urls"), &row.Warnings)
	row.Tags = ParseStringList(read("tags"), &row.Warnings)
	row.Categories = ParseStringList(read("categories"), &row.Warnings)
	if row.CoverURL == "" && len(row.Images) > 0 {
		row.CoverURL = row.Images[0]
	}
	if row.SourceSite == "" {
		row.SourceSite = sourceSiteFromURL(row.URL)
	}
	if row.SourceSite == "" {
		row.SourceSite = "momo"
	}
	if row.Title == "" {
		row.Title = row.Code
	}
	if row.Title == "" {
		row.Title = "untitled-" + row.ID
	}
	if row.URL != "" {
		if parsed, err := url.Parse(row.URL); err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") {
			row.URLValid = true
		} else {
			row.Warnings = append(row.Warnings, "invalid_url")
		}
	}
	magnetValues := ParseStringList(read("magnets"), &row.Warnings)
	for index, raw := range magnetValues {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "ed2k://") {
			link, err := ParseED2K(raw)
			if err != nil {
				row.Warnings = append(row.Warnings, fmt.Sprintf("ed2k_%d_invalid", index))
				continue
			}
			link.Index = len(row.ED2K)
			row.ED2K = append(row.ED2K, link)
			continue
		}
		magnet, err := ParseMagnet(raw)
		if err != nil {
			row.Warnings = append(row.Warnings, fmt.Sprintf("magnet_%d_invalid", index))
			continue
		}
		magnet.Index = len(row.Magnets)
		row.Magnets = append(row.Magnets, magnet)
	}
	if len(row.Magnets) == 0 && len(row.ED2K) == 0 {
		// A record whose link field yields nothing usable is a data anomaly,
		// not a reason to abort the whole file: real exports contain a small
		// number of them. Keep the parsed post and let the planner decide
		// whether it can be retained or must be skipped.
		row.NoUsableLinks = true
	}
	row.Quality = inferQuality(row.Title, row.Resolution)
	row.Warnings = uniqueStrings(row.Warnings)
	return row, nil
}

// ParseED2K accepts the canonical ed2k://|file|name|size|hash|/ form. The
// optional h= AICH field is ignored for identity purposes.
func ParseED2K(raw string) (ED2KLink, error) {
	link, err := ed2kutil.Parse(raw)
	if err != nil {
		return ED2KLink{}, err
	}
	return ED2KLink{URI: link.URI, Hash: link.Hash, Name: link.Name, Size: link.Size}, nil
}

func sourceSiteFromURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	host = strings.TrimPrefix(host, "www.")
	if index := strings.LastIndex(host, "."); index > 0 {
		parts := strings.Split(host, ".")
		if len(parts) >= 2 {
			return parts[len(parts)-2]
		}
	}
	return host
}

func ParseMagnet(raw string) (Magnet, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Magnet{}, errors.New("empty magnet")
	}
	parsed, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(parsed.Scheme, "magnet") {
		return Magnet{}, errors.New("not a magnet URI")
	}
	query := parsed.Query()
	infohash := ""
	for _, xt := range query["xt"] {
		candidate := strings.TrimSpace(xt)
		if index := strings.Index(strings.ToLower(candidate), "urn:btih:"); index >= 0 {
			candidate = candidate[index+len("urn:btih:"):]
		}
		normalized, err := normalizeInfohash(candidate)
		if err == nil {
			infohash = normalized
			break
		}
	}
	if infohash == "" {
		return Magnet{}, errors.New("magnet has no valid btih")
	}
	return Magnet{
		URI:      raw,
		Infohash: infohash,
		Display:  strings.TrimSpace(query.Get("dn")),
	}, nil
}

func normalizeInfohash(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "{")
	raw = strings.TrimSuffix(raw, "}")
	if len(raw) == 40 {
		if _, err := hex.DecodeString(raw); err == nil {
			return strings.ToLower(raw), nil
		}
	}
	if len(raw) == 32 {
		decoded, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(raw))
		if err == nil && len(decoded) == 20 {
			return hex.EncodeToString(decoded), nil
		}
	}
	return "", errors.New("btih must be 40 hex or 32 base32 characters")
}

// ParseSize accepts the formats present in MOMO exports, including unknown
// placeholders such as "#GB" and "# B".
func ParseSize(raw string) (int64, []string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	normalized := strings.ToUpper(strings.ReplaceAll(raw, ",", ""))
	normalized = strings.Join(strings.Fields(normalized), " ")
	if strings.HasPrefix(normalized, "#") {
		return 0, []string{"size_unknown_marker"}
	}
	matches := sizePattern.FindStringSubmatch(normalized)
	if len(matches) != 3 {
		return 0, []string{"size_unparseable"}
	}
	number, err := strconv.ParseFloat(matches[1], 64)
	if err != nil || number < 0 {
		return 0, []string{"size_unparseable"}
	}
	unit := matches[2]
	if unit == "" {
		unit = "B"
	}
	multiplier := float64(1)
	switch unit {
	case "KB", "KIB":
		multiplier = 1 << 10
	case "MB", "MIB":
		multiplier = 1 << 20
	case "GB", "GIB":
		multiplier = 1 << 30
	case "TB", "TIB":
		multiplier = 1 << 40
	}
	value := number * multiplier
	if value > math.MaxInt64 {
		return 0, []string{"size_overflow"}
	}
	return int64(math.Round(value)), nil
}

func ParseStringList(raw string, warnings *[]string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" || strings.EqualFold(raw, "null") {
		return nil
	}
	var values []string
	if strings.HasPrefix(raw, "[") {
		if err := json.Unmarshal([]byte(raw), &values); err == nil {
			return cleanStrings(values)
		}
		if warnings != nil {
			*warnings = append(*warnings, "json_list_invalid")
		}
	}
	raw = strings.Trim(raw, "[]")
	for _, part := range strings.Split(raw, ",") {
		part = strings.Trim(strings.TrimSpace(part), `"'`)
		if part != "" {
			values = append(values, part)
		}
	}
	return cleanStrings(values)
}

func parseBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "t", "true", "1", "yes", "y":
		return true
	default:
		return false
	}
}

func releaseDate(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 10 {
		if _, err := time.Parse("2006-01-02", raw[:10]); err == nil {
			return raw[:10]
		}
	}
	return ""
}

func inferQuality(values ...string) []string {
	joined := strings.ToUpper(strings.Join(values, " "))
	var out []string
	for _, term := range qualityTerms {
		if strings.Contains(joined, term) {
			out = append(out, strings.ToLower(term))
		}
	}
	return out
}

func cleanStrings(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		out = append(out, value)
	}
	return out
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range cleanStrings(values) {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func extractTags(values []string) []string {
	var tags []string
	for _, value := range values {
		tags = append(tags, tagPattern.FindAllString(value, -1)...)
	}
	return cleanStrings(tags)
}
