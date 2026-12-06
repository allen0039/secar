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
// ids used by precedence, labels and the database.
func NormalizeSource(source string) string {
	source = strings.ToLower(strings.TrimSpace(source))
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
