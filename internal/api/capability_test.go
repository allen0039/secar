package api

import (
	"testing"

	"mgb-light/internal/delivery"
	"mgb-light/internal/delivery/cd2"
	"mgb-light/internal/domain"
)

// TestCapabilitySingleSourceOfTruth asserts that the delivery table, the CD2
// service, and the API layer always return the same verdict for every
// target/asset combination.
func TestCapabilitySingleSourceOfTruth(t *testing.T) {
	cases := []struct {
		target    string
		assetType string
		supported bool
	}{
		{delivery.TargetQBittorrent, "magnet", true},
		{delivery.TargetQBittorrent, "torrent_file", true},
		{delivery.TargetQBittorrent, "ed2k", false},
		{delivery.TargetCloudDrive2, "magnet", true},
		{delivery.TargetCloudDrive2, "torrent_file", false},
		{delivery.TargetCloudDrive2, "ed2k", true},
	}
	for _, tc := range cases {
		t.Run(tc.target+"/"+tc.assetType, func(t *testing.T) {
			base := delivery.Capability(tc.target, tc.assetType)
			if base.Supported != tc.supported {
				t.Fatalf("delivery.Capability = %#v, want supported=%v", base, tc.supported)
			}
			fromAPI := targetCapability(tc.target, tc.assetType)
			if fromAPI != base {
				t.Fatalf("targetCapability = %#v, delivery.Capability = %#v", fromAPI, base)
			}
			if tc.target == delivery.TargetCloudDrive2 {
				service := &cd2.Service{}
				fromService := service.Capability(tc.assetType)
				if fromService != base {
					t.Fatalf("cd2.Service.Capability = %#v, delivery.Capability = %#v", fromService, base)
				}
			}
		})
	}
}

func TestED2KIsOfferedToCloudDrive2Delivery(t *testing.T) {
	capability := targetCapability(cd2.TargetID, "ed2k")
	if !capability.Supported {
		t.Fatalf("ED2K capability = %#v", capability)
	}
	if _, ok := normalizeTarget("cd2"); !ok {
		t.Fatal("cd2 alias must resolve to CloudDrive2")
	}
	if got := targetCapability(cd2.TargetID, "magnet"); !got.Supported {
		t.Fatalf("magnet capability = %#v", got)
	}
	var _ domain.DeliveryCapability = capability
}
