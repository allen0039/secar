package delivery

import (
	"errors"
	"path"
	"regexp"
	"strings"
	"unicode"
)

const DefaultRemoteRoot = "/AV"

var normalizedCodeComponent = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// versionedTierSegment is the safe, isolated folder name for each version tier.
// Every upgrade delivery lands in its own child directory so cleaning the old
// version can never touch a shared parent or the new version.
var versionedTierSegment = map[int]string{
	1: "v1_base",
	2: "v2_zh_sub",
	3: "v3_uncensored",
	4: "v4_uncensored_zh_sub",
}

var versionedSegmentPattern = regexp.MustCompile(`^v[0-4]_[a-z0-9_]+$`)
var versionedSuffixPattern = regexp.MustCompile(`[^a-z0-9]+`)

// TierFolderSegment returns the isolated folder name for a tier. Unknown tiers
// still get a unique directory (v0_unknown) so they are never mixed with a
// versioned directory.
func TierFolderSegment(tier int) string {
	if segment, ok := versionedTierSegment[tier]; ok {
		return segment
	}
	return "v0_unknown"
}

// TierFolderSegmentSuffix returns the isolated folder name for a tier with an
// optional sanitized delivery-specific suffix. The suffix is the durable path
// identity an upgrade records so a later same-tier delivery or residue at the
// bare tier folder can never be mistaken for this delivery's version.
func TierFolderSegmentSuffix(tier int, uniqueSuffix string) string {
	segment := TierFolderSegment(tier)
	if suffix := sanitizeVersionSuffix(uniqueSuffix); suffix != "" {
		return segment + "_" + suffix
	}
	return segment
}

// VersionedCD2Path appends the tier folder to a movie base path, producing a
// physically isolated CloudDrive2 directory such as /AV/2026/SSIS-123/v2_zh_sub.
// An optional suffix keeps two deliveries of the same tier from colliding.
func VersionedCD2Path(basePath string, tier int, uniqueSuffix string) (string, error) {
	base, err := cleanAbsolutePath(basePath, "")
	if err != nil {
		return "", err
	}
	return path.Join(base, TierFolderSegmentSuffix(tier, uniqueSuffix)), nil
}

func sanitizeVersionSuffix(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = versionedSuffixPattern.ReplaceAllString(value, "")
	if len(value) > 16 {
		value = value[:16]
	}
	return value
}

// IsSafeVersionedCD2Path reports whether cloudPath is a tier-isolated child of
// saveRoot. It is the last line of defence before an upgrade cleanup deletes a
// CloudDrive2 folder: a legacy layout (/AV/2026/CODE) or a shared root is
// always rejected, even if it was recorded by an older delivery.
func IsSafeVersionedCD2Path(cloudPath, saveRoot string) bool {
	cloud, err := cleanAbsolutePath(cloudPath, "")
	if err != nil {
		return false
	}
	root, err := cleanAbsolutePath(saveRoot, "")
	if err != nil {
		return false
	}
	if cloud == root {
		return false
	}
	if root == "/" {
		if !strings.HasPrefix(cloud, "/") {
			return false
		}
	} else if !strings.HasPrefix(cloud, root+"/") {
		return false
	}
	base := path.Base(cloud)
	if base == "." || base == "/" || base == ".." {
		return false
	}
	return versionedSegmentPattern.MatchString(base)
}

// VersionedQBPath appends the tier folder to a qBittorrent save directory. The
// optional suffix records this delivery's path identity so an upgrade cleanup
// never accepts a same-tier residue at the bare folder as the new version.
func VersionedQBPath(basePath string, tier int, uniqueSuffix string) string {
	segment := TierFolderSegmentSuffix(tier, uniqueSuffix)
	base := strings.TrimSpace(basePath)
	if base == "" || base == "/" {
		return "/" + segment
	}
	return path.Join(base, segment)
}

type PathMapping struct {
	RemotePrefix string
	LocalPrefix  string
}

// RemotePath builds the configured CD2 path template without contacting CD2
// or inspecting the local filesystem.
func RemotePath(remoteRoot, releaseDate, normalizedCode string) (string, error) {
	root, err := cleanAbsolutePath(remoteRoot, DefaultRemoteRoot)
	if err != nil {
		return "", err
	}
	code := strings.TrimSpace(normalizedCode)
	if code == "" || code == "." || strings.Contains(code, "..") ||
		!normalizedCodeComponent.MatchString(code) {
		return "", errors.New("normalized code must be a safe single path component")
	}
	year := remotePathYear(releaseDate)
	return path.Join(root, year, code), nil
}

// MapRemotePath maps a CD2 path to a local prefix using path-boundary matching.
// The longest matching remote prefix wins. No filesystem access is performed.
func MapRemotePath(remotePath string, mappings []PathMapping) (string, error) {
	remote, err := cleanAbsolutePath(remotePath, "")
	if err != nil {
		return "", err
	}
	if len(mappings) == 0 {
		return "", errors.New("path mappings are required")
	}

	bestRemote := ""
	bestLocal := ""
	seenPrefixes := make(map[string]string, len(mappings))
	for _, mapping := range mappings {
		remotePrefix, err := cleanAbsolutePath(mapping.RemotePrefix, "")
		if err != nil {
			return "", errors.New("remote path mapping prefix is invalid")
		}
		localPrefix, err := cleanAbsolutePath(mapping.LocalPrefix, "")
		if err != nil {
			return "", errors.New("local path mapping prefix is invalid")
		}
		if previousLocal, exists := seenPrefixes[remotePrefix]; exists {
			if previousLocal != localPrefix {
				return "", errors.New("ambiguous path mappings for the same remote prefix")
			}
			continue
		}
		seenPrefixes[remotePrefix] = localPrefix
		if !pathWithin(remote, remotePrefix) {
			continue
		}
		if len(remotePrefix) > len(bestRemote) {
			bestRemote = remotePrefix
			bestLocal = localPrefix
		}
	}
	if bestRemote == "" {
		return "", errors.New("remote path has no matching prefix")
	}

	relative := strings.TrimPrefix(remote, bestRemote)
	relative = strings.TrimPrefix(relative, "/")
	mapped := path.Join(bestLocal, relative)
	if !pathWithin(mapped, bestLocal) {
		return "", errors.New("mapped path escapes local prefix")
	}
	return mapped, nil
}

func cleanAbsolutePath(raw, fallback string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		value = fallback
	}
	if value == "" {
		return "", errors.New("absolute path is required")
	}
	if strings.Contains(value, `\`) || !path.IsAbs(value) {
		return "", errors.New("path must be absolute and use forward slashes")
	}
	if strings.HasPrefix(value, "//") {
		return "", errors.New("path must use a single leading slash")
	}
	for _, value := range value {
		if unicode.IsControl(value) {
			return "", errors.New("path contains a control character")
		}
	}
	if value == "/" {
		return value, nil
	}
	withoutLeading := strings.TrimPrefix(value, "/")
	withoutTrailing := strings.TrimSuffix(withoutLeading, "/")
	for _, component := range strings.Split(withoutTrailing, "/") {
		if component == "" {
			return "", errors.New("path contains an empty component")
		}
		if component == "." || component == ".." {
			return "", errors.New("path traversal components are not allowed")
		}
	}
	cleaned := path.Clean(value)
	if !path.IsAbs(cleaned) {
		return "", errors.New("path must be absolute")
	}
	return cleaned, nil
}

func remotePathYear(releaseDate string) string {
	value := strings.TrimSpace(releaseDate)
	if len(value) < 4 {
		return "undated"
	}
	year := value[:4]
	for _, digit := range year {
		if digit < '0' || digit > '9' {
			return "undated"
		}
	}
	if year < "1900" || year > "2200" {
		return "undated"
	}
	return year
}

func pathWithin(value, prefix string) bool {
	if value == prefix {
		return true
	}
	if prefix == "/" {
		return strings.HasPrefix(value, "/")
	}
	return strings.HasPrefix(value, prefix+"/")
}
