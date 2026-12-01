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
