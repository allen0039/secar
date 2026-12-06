// Package covermeta holds the cover identity and source rules shared by the
// store and the cover proxy. It deliberately depends only on the standard
// library: the store needs these rules, and the cover package depends on the
// controlled fetcher, which in turn depends on the store. Keeping them here
// avoids an import cycle while leaving one source of truth for candidate ids,
// URL validation and source labels.
package covermeta

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// CandidateID is stable for source+URL. A changed URL therefore creates a new
// candidate and a new cache key.
func CandidateID(source, rawURL string) string {
	sum := sha256.Sum256([]byte(source + "\x00" + rawURL))
	return fmt.Sprintf("%x", sum[:])[:32]
}

// ValidateCoverURL is a cheap syntactic check used before a candidate is
// registered. Network-level public-address checks run on every fetch and every
// redirect hop.
func ValidateCoverURL(rawURL string) error {
	if len(rawURL) == 0 || len(rawURL) > 4096 {
		return errors.New("cover URL length is invalid")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return errors.New("cover URL is invalid")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("cover URL must be http or https")
	}
	if parsed.User != nil || parsed.Hostname() == "" {
		return errors.New("cover URL host is invalid")
	}
	return nil
}

// NormalizeSource maps aliases and untraceable values to the canonical source
// ids used by precedence, labels and the database. Imports often carry a site
// with a domain suffix (sehuatang.cc, sehuatang.invalid); those identify the
// same image host as the bare source id, so they are folded together here.
func NormalizeSource(source string) string {
	source = strings.ToLower(strings.TrimSpace(source))
	if index := strings.IndexByte(source, '.'); index > 0 {
		switch source[:index] {
		case "sehuatang", "agaghhh", "x1080", "momo":
			source = source[:index]
		}
	}
	switch source {
	case "", "unknown", "legacy":
		return "unknown"
	case "avbase":
		return "avfan"
	case "javdbapi":
		return "javdb"
	default:
		return source
	}
}

// SourceFromURL is the last-resort attribution for a cover that predates the
// candidate table and has no stored authorship. Records upgraded from older
// versions can have a crawled movies.cover_url but no field_authorship and no
// source id (the movies table has neither a source nor a url column), so the
// only surviving provenance is the image host itself. Only whole host labels
// are matched: an unrelated domain that merely contains a source name as a
// substring must not be attributed to it.
func SourceFromURL(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "unknown"
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "" {
		return "unknown"
	}
	for _, label := range strings.Split(host, ".") {
		switch label {
		case "avfan", "avbase":
			return "avfan"
		case "javdb", "jdforrepam":
			return "javdb"
		case "sehuatang":
			return "sehuatang"
		case "agaghhh", "1080xin", "x1080":
			return "x1080"
		case "momo":
			return "momo"
		}
	}
	return "unknown"
}

// ImporterSource reports whether an id names an import pipeline rather than the
// site that hosted an image. MOMO CSV rows are labelled momo by the importer,
// but their image belongs to the row's source_site; treating the importer name
// as an image source would send the wrong request headers and show the wrong
// origin.
func ImporterSource(source string) bool {
	switch NormalizeSource(source) {
	case "momo", "import", "collection":
		return true
	default:
		return false
	}
}

// ResolveImageSource picks the most specific traceable image host from a list
// ordered by authority. Importer ids are skipped while a concrete site is
// available, and an untraceable list stays "unknown" instead of guessing from
// an unrelated field.
func ResolveImageSource(values ...string) string {
	for _, value := range values {
		source := NormalizeSource(value)
		if source == "unknown" || ImporterSource(source) {
			continue
		}
		return source
	}
	for _, value := range values {
		if source := NormalizeSource(value); source != "unknown" {
			return source
		}
	}
	return "unknown"
}

// SourceTier is the automatic-selection precedence: AVFan first, then an
// enabled JavDB, then imported or collected covers, then legacy records whose
// source cannot be traced.
func SourceTier(source string) int {
	switch NormalizeSource(source) {
	case "avfan":
		return 40
	case "javdb":
		return 30
	case "sehuatang", "agaghhh", "x1080", "momo", "import", "collection":
		return 20
	case "manual":
		return 50
	default:
		return 10
	}
}

// SourceLabel is the short operator-facing source name.
func SourceLabel(source string) string {
	switch NormalizeSource(source) {
	case "avfan":
		return "AVFan"
	case "javdb":
		return "JavDB"
	case "sehuatang":
		return "色花堂"
	case "agaghhh", "x1080":
		return "x1080"
	case "momo":
		return "MOMO 导入"
	case "import":
		return "导入"
	case "collection":
		return "采集"
	case "screenshot":
		return "剧照"
	default:
		normalized := NormalizeSource(source)
		if normalized == "unknown" {
			return "来源未知"
		}
		return normalized
	}
}
