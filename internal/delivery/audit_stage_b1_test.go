package delivery

import (
	"errors"
	"testing"
)

// AUDIT B1-6: subtitle and torrent-file metadata must never resolve to a
// delivery target, regardless of capability-table drift.
func TestAuditB1SubtitleAndTorrentHaveNoSourceRoute(t *testing.T) {
	for _, assetType := range []string{"subtitle_file", "torrent_file"} {
		if target, err := RouteForSource(SourceAgaghhh, assetType); !errors.Is(err, ErrUnsupportedRoute) {
			t.Fatalf("RouteForSource(agaghhh,%s) = %q err=%v, want ErrUnsupportedRoute", assetType, target, err)
		}
	}
	for _, target := range []string{TargetQBittorrent, TargetCloudDrive2} {
		if capability := Capability(target, "subtitle_file"); capability.Supported {
			t.Fatalf("%s advertises subtitle delivery support: %#v", target, capability)
		}
	}
}
