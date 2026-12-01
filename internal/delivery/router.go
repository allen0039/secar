package delivery

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"mgb-light/internal/domain"
)

var safeComponent = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

const (
	TargetQBittorrent = "qbittorrent"
	TargetCloudDrive2 = "cloud" + "drive2"
	DefaultSourceID   = "sehuatang"
	SourceAgaghhh     = "agaghhh"
)

var ErrUnsupportedRoute = errors.New("unsupported delivery route")

func Capability(target, assetType string) domain.DeliveryCapability {
	target = normalizeTarget(target)
	assetType = strings.ToLower(strings.TrimSpace(assetType))
	if rules, ok := capabilityTable[target]; ok {
		if capability, ok := rules[assetType]; ok {
			return capability
		}
	}
	return domain.DeliveryCapability{Target: target, AssetType: assetType, Reason: "unsupported target or asset type"}
}

var capabilityTable = map[string]map[string]domain.DeliveryCapability{
	TargetQBittorrent: {
		"magnet":       {Target: TargetQBittorrent, AssetType: "magnet", Supported: true},
		"torrent_file": {Target: TargetQBittorrent, AssetType: "torrent_file", Supported: true},
		"ed2k": {
			Target: TargetQBittorrent, AssetType: "ed2k",
			Reason: "qBittorrent does not support ED2K",
		},
	},
	TargetCloudDrive2: {
		"magnet": {Target: TargetCloudDrive2, AssetType: "magnet", Supported: true},
		"ed2k":   {Target: TargetCloudDrive2, AssetType: "ed2k", Supported: true},
		"torrent_file": {
			Target: TargetCloudDrive2, AssetType: "torrent_file",
			Reason: "CloudDrive2 interactive delivery currently supports magnet links only",
		},
	},
}

// RouteForSource is the M2 source-aware routing table used by dry-run planning.
// Apply paths still enforce target capabilities before making any request.
func RouteForSource(sourceID, assetType string) (string, error) {
	sourceID = strings.ToLower(strings.TrimSpace(sourceID))
	assetType = strings.ToLower(strings.TrimSpace(assetType))
	rules, ok := sourceRoutes[sourceID]
	if !ok {
		return "", fmt.Errorf("%w: unknown source %q", ErrUnsupportedRoute, sourceID)
	}
	target, ok := rules[assetType]
	if !ok {
		return "", fmt.Errorf("%w: source %q does not support asset type %q", ErrUnsupportedRoute, sourceID, assetType)
	}
	return target, nil
}

var sourceRoutes = map[string]map[string]string{
	DefaultSourceID: {
		"magnet":       TargetQBittorrent,
		"torrent_file": TargetQBittorrent,
		"ed2k":         TargetCloudDrive2,
	},
	SourceAgaghhh: {
		"magnet": TargetCloudDrive2,
		"ed2k":   TargetCloudDrive2,
	},
}

func normalizeTarget(target string) string {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case TargetQBittorrent, "qb":
		return TargetQBittorrent
	case TargetCloudDrive2, "cd2":
		return TargetCloudDrive2
	default:
		return strings.ToLower(strings.TrimSpace(target))
	}
}

func SavePath(sourceID, releaseDate, code string) string {
	return SavePathWithRoot(sourceID, releaseDate, code, "/downloads")
}

// SavePathForResource derives the delivery folder from the resource's real
// source, falling back to the default content source when it is unknown.
func SavePathForResource(sourceID, releaseDate, code, root string) string {
	source := strings.TrimSpace(sourceID)
	if source == "" {
		source = DefaultSourceID
	}
	return SavePathWithRoot(source, releaseDate, code, root)
}

func SavePathWithRoot(sourceID, releaseDate, code, root string) string {
	source := sanitizeComponent(sourceID)
	if source == "" {
		source = "unknown"
	}
	year := "undated"
	if len(releaseDate) >= 4 && releaseDate[:4] >= "1900" && releaseDate[:4] <= "2200" {
		year = releaseDate[:4]
	}
	componentCode := sanitizeComponent(code)
	if componentCode == "" {
		componentCode = "unknown"
	}
	root = strings.TrimSpace(root)
	if root == "" {
		root = "/downloads"
	}
	root = path.Clean("/" + strings.TrimLeft(root, "/"))
	if root == "/" {
		root = "/downloads"
	}
	return path.Join(root, source, year, componentCode)
}

func sanitizeComponent(value string) string {
	value = strings.TrimSpace(value)
	value = strings.NewReplacer("/", "-", "\\", "-", "..", "-").Replace(value)
	value = safeComponent.ReplaceAllString(value, "-")
	value = strings.Trim(value, ".-_")
	return value
}

func DeliveryKey(target string, resource domain.Resource) string {
	target = strings.ToLower(strings.TrimSpace(target))
	assetType := strings.ToLower(strings.TrimSpace(resource.AssetType))
	var candidates []string
	switch assetType {
	case "ed2k":
		candidates = []string{resource.ED2KHash, resource.Infohash, resource.TorrentSHA1}
	case "magnet":
		candidates = []string{resource.Infohash, resource.TorrentSHA1}
	case "torrent_file":
		candidates = []string{resource.TorrentSHA1, resource.Infohash}
	default:
		candidates = []string{resource.Infohash, resource.ED2KHash, resource.TorrentSHA1}
	}
	candidates = append(candidates,
		resource.Infohash, resource.ED2KHash, resource.TorrentSHA1, resource.URIHash)
	hash := ""
	for _, candidate := range candidates {
		if hash = strings.ToLower(strings.TrimSpace(candidate)); hash != "" {
			break
		}
	}
	if hash == "" {
		hash = domain.HashName(strings.TrimSpace(resource.Name))
	}
	return target + ":" + assetType + ":" + hash
}
