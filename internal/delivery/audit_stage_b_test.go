package delivery

import (
	"errors"
	"testing"

	"mgb-light/internal/config"
	"mgb-light/internal/discovery/agaghhh"
)

// AUDIT B0-2: the route table must match M2-PLAN 4.5 exactly. This table is
// written independently of the implementation test so a shared typo cannot
// make both pass.
func TestAuditB0RouteTableMatchesM2Plan(t *testing.T) {
	want := map[string]map[string]string{
		"sehuatang": {
			"magnet":       TargetQBittorrent,
			"torrent_file": TargetQBittorrent,
			"ed2k":         TargetCloudDrive2,
		},
		"agaghhh": {
			"magnet": TargetCloudDrive2,
			"ed2k":   TargetCloudDrive2,
		},
	}
	if len(sourceRoutes) != len(want) {
		t.Fatalf("route table has %d sources, want %d", len(sourceRoutes), len(want))
	}
	for source, rules := range want {
		if len(sourceRoutes[source]) != len(rules) {
			t.Fatalf("%s has %d routes, want %d", source, len(sourceRoutes[source]), len(rules))
		}
		for asset, target := range rules {
			got, err := RouteForSource(source, asset)
			if err != nil || got != target {
				t.Fatalf("RouteForSource(%q,%q) = %q err=%v, want %q", source, asset, got, err, target)
			}
		}
	}

	unsupported := [][2]string{
		{"agaghhh", "torrent_file"},
		{"agaghhh", "subtitle_file"},
		{"sehuatang", "subtitle_file"},
		{"", "magnet"},
		{"   ", "magnet"},
		{"agaghhz", "magnet"},
		{"avfan", "magnet"},
		{"unknown-source", "magnet"},
	}
	for _, pair := range unsupported {
		target, err := RouteForSource(pair[0], pair[1])
		if err == nil || !errors.Is(err, ErrUnsupportedRoute) {
			t.Fatalf("RouteForSource(%q,%q) = %q err=%v, want ErrUnsupportedRoute", pair[0], pair[1], target, err)
		}
	}
}

// ED2K is delivered through CloudDrive2 only, never qBittorrent.
func TestED2KNeverRoutesToQbittorrent(t *testing.T) {
	for source, rules := range sourceRoutes {
		if rules["ed2k"] == TargetQBittorrent {
			t.Fatalf("%s routes ED2K to qBittorrent", source)
		}
	}
}

// AUDIT B0-2: the discovery package and the delivery constant must name the
// same configured source; otherwise B1 parsers would publish resources that
// the router cannot resolve.
func TestAuditB0SourceIdentifiersAgree(t *testing.T) {
	if agaghhh.SourceID != SourceAgaghhh {
		t.Fatalf("discovery SourceID %q != delivery %q", agaghhh.SourceID, SourceAgaghhh)
	}
	cfg := config.Defaults()
	for _, source := range []string{DefaultSourceID, agaghhh.SourceID} {
		if _, ok := cfg.Sources[source]; !ok {
			t.Fatalf("source %q is routable but not configured", source)
		}
		if _, err := RouteForSource(source, "magnet"); err != nil {
			t.Fatalf("configured source %q has no magnet route: %v", source, err)
		}
	}
}
