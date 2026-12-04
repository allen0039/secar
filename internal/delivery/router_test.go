package delivery

import (
	"errors"
	"strings"
	"testing"

	"mgb-light/internal/domain"
)

// The source-aware table is a B0 contract only. Execution paths remain on the
// existing target-based route until B2/B3 explicitly wire them.
func TestRouteForSourceM2Matrix(t *testing.T) {
	cases := []struct {
		sourceID  string
		assetType string
		target    string
		supported bool
	}{
		{DefaultSourceID, "magnet", TargetQBittorrent, true},
		{DefaultSourceID, "torrent_file", TargetQBittorrent, true},
		{SourceAgaghhh, "magnet", TargetCloudDrive2, true},
		{DefaultSourceID, "ed2k", TargetCloudDrive2, true},
		{SourceAgaghhh, "ed2k", TargetCloudDrive2, true},
		{SourceAgaghhh, "torrent_file", "", false},
		{SourceAgaghhh, "subtitle_file", "", false},
		{DefaultSourceID, "subtitle_file", "", false},
		{DefaultSourceID, "unknown", "", false},
		{"unknown-source", "magnet", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.sourceID+"/"+tc.assetType, func(t *testing.T) {
			target, err := RouteForSource(tc.sourceID, tc.assetType)
			if !tc.supported {
				if err == nil || !errors.Is(err, ErrUnsupportedRoute) {
					t.Fatalf("unsupported route returned target=%q err=%v", target, err)
				}
				return
			}
			if err != nil || target != tc.target {
				t.Fatalf("route = %q err=%v, want %q", target, err, tc.target)
			}
		})
	}
}

func TestRouteForSourceNormalizesInput(t *testing.T) {
	target, err := RouteForSource(" SEHUATANG ", " Torrent_File ")
	if err != nil || target != TargetQBittorrent {
		t.Fatalf("normalized route = %q err=%v", target, err)
	}
}

func TestAnySourceED2KRoutesOnlyToCloudDrive2(t *testing.T) {
	for _, sourceID := range []string{DefaultSourceID, SourceAgaghhh} {
		target, err := RouteForSource(sourceID, "ed2k")
		if err != nil || target != TargetCloudDrive2 {
			t.Fatalf("%s ED2K route = %q err=%v, want %q", sourceID, target, err, TargetCloudDrive2)
		}
	}
	if target, err := RouteForSource("unknown-source", "ed2k"); err == nil || target == TargetQBittorrent {
		t.Fatalf("unknown source ED2K route target=%q err=%v", target, err)
	}
}

func TestED2KCapabilityAndRoutes(t *testing.T) {
	if capability := Capability("qbittorrent", "ed2k"); capability.Supported {
		t.Fatal("qBittorrent ED2K capability must be unsupported")
	}
	if capability := Capability("clouddrive2", "ed2k"); !capability.Supported {
		t.Fatalf("CloudDrive2 ED2K capability = %#v", capability)
	}
	for _, source := range []string{DefaultSourceID, SourceAgaghhh} {
		target, err := RouteForSource(source, "ed2k")
		if err != nil || target != TargetCloudDrive2 {
			t.Fatalf("%s ED2K route = %q err=%v, want %q", source, target, err, TargetCloudDrive2)
		}
	}
}

func TestMagnetAndTorrentCapabilities(t *testing.T) {
	for _, assetType := range []string{"magnet", "torrent_file"} {
		if capability := Capability("qbittorrent", assetType); !capability.Supported {
			t.Fatalf("qB %s should be supported", assetType)
		}
	}
	if capability := Capability("clouddrive2", "magnet"); !capability.Supported {
		t.Fatal("CloudDrive2 magnet should be supported")
	}
	if capability := Capability("clouddrive2", "torrent_file"); capability.Supported {
		t.Fatal("CloudDrive2 torrent is unverified in M0")
	}
}

func TestSavePathSanitization(t *testing.T) {
	path := SavePath("../sehuatang", "2026-09-11", "EBWH-361")
	if path != "/downloads/sehuatang/2026/EBWH-361" {
		t.Fatalf("path = %q", path)
	}
	if strings.Contains(path, "..") {
		t.Fatalf("path traversal not removed: %q", path)
	}
	if got := SavePath("source", "", "EBWH-361"); got != "/downloads/source/undated/EBWH-361" {
		t.Fatalf("undated path = %q", got)
	}
	if got := SavePathWithRoot("../data", "2026-01-02", "../EBWH-361", "/mnt/../downloads/"); got != "/downloads/data/2026/EBWH-361" {
		t.Fatalf("rooted sanitized path = %q", got)
	}
}

func TestSavePathForResourceUsesResourceSource(t *testing.T) {
	cases := []struct {
		source string
		want   string
	}{
		{"sehuatang", "/downloads/sehuatang/2026/EBWH-361"},
		{"agaghhz", "/downloads/agaghhz/2026/EBWH-361"},
		{"", "/downloads/sehuatang/2026/EBWH-361"},
		{"  ", "/downloads/sehuatang/2026/EBWH-361"},
	}
	for _, tc := range cases {
		if got := SavePathForResource(tc.source, "2026-09-11", "EBWH-361", "/downloads"); got != tc.want {
			t.Fatalf("SavePathForResource(%q) = %q, want %q", tc.source, got, tc.want)
		}
	}
}

func TestDeliveryKeyUsesStableHash(t *testing.T) {
	first := DeliveryKey("qbittorrent", domain.Resource{AssetType: "magnet", Infohash: "AABB"})
	second := DeliveryKey("qbittorrent", domain.Resource{AssetType: "magnet", Infohash: "aabb"})
	if first != second {
		t.Fatalf("delivery keys differ: %q %q", first, second)
	}
}

func TestDeliveryKeyNormalizesWhitespaceAndAssetType(t *testing.T) {
	first := DeliveryKey(" qBittorrent ", domain.Resource{
		AssetType: " Magnet ",
		Infohash:  " AABBCCDD ",
	})
	second := DeliveryKey("qbittorrent", domain.Resource{
		AssetType: "magnet",
		Infohash:  "aabbccdd",
	})
	if first != second || first != "qbittorrent:magnet:aabbccdd" {
		t.Fatalf("delivery key normalization = %q vs %q", first, second)
	}

	fallsThroughBlankHash := DeliveryKey("cloud-drive-default", domain.Resource{
		AssetType: "ed2k",
		Infohash:  "   ",
		ED2KHash:  " 00112233 ",
	})
	if fallsThroughBlankHash != "cloud-drive-default:ed2k:00112233" {
		t.Fatalf("blank infohash did not fall through to ED2K: %q", fallsThroughBlankHash)
	}
}

func TestDeliveryKeyUsesAssetSpecificHash(t *testing.T) {
	resource := domain.Resource{
		Infohash:  "AABBCCDDEEFF",
		ED2KHash:  "001122334455",
		AssetType: "ed2k",
	}
	if got := DeliveryKey("clouddrive2", resource); got != "clouddrive2:ed2k:001122334455" {
		t.Fatalf("ED2K delivery key = %q", got)
	}

	resource.AssetType = "magnet"
	if got := DeliveryKey("qbittorrent", resource); got != "qbittorrent:magnet:aabbccddeeff" {
		t.Fatalf("magnet delivery key = %q", got)
	}
}

// DeliverableRoutes is the single source of truth the recommendation candidate
// SQL uses to decide whether a stored resource can be handed to a target. It must
// agree with RouteForSource and stay limited to asset types the target supports.
func TestDeliverableRoutesMatchRoutingAndCapabilities(t *testing.T) {
	routes := DeliverableRoutes()
	if len(routes) == 0 {
		t.Fatal("no deliverable routes")
	}
	seen := map[string]bool{}
	for _, route := range routes {
		key := route.SourceID + "/" + route.AssetType
		if seen[key] {
			t.Fatalf("duplicate deliverable route %s", key)
		}
		seen[key] = true
		target, err := RouteForSource(route.SourceID, route.AssetType)
		if err != nil {
			t.Fatalf("deliverable route %s is not routable: %v", key, err)
		}
		if target != route.Target {
			t.Fatalf("deliverable route %s target = %q, RouteForSource = %q",
				key, route.Target, target)
		}
		if !Capability(target, route.AssetType).Supported {
			t.Fatalf("deliverable route %s targets an unsupported asset type", key)
		}
	}
	// The unsupported pair must never be advertised as deliverable.
	for _, route := range routes {
		if route.SourceID == SourceAgaghhh && route.AssetType == "torrent_file" {
			t.Fatal("agaghhh torrent_file is not routable but was listed as deliverable")
		}
	}
	if len(routes) != 5 {
		t.Fatalf("deliverable route count = %d, want the 5 supported pairs", len(routes))
	}
}
