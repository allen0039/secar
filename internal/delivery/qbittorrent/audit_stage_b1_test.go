package qbittorrent

import (
	"context"
	"errors"
	"testing"

	"mgb-light/internal/domain"
)

// AUDIT B1-7: qBittorrent must reject subtitle metadata before creating a job
// or making any HTTP request.
func TestAuditB1SubtitleApplyHasNoQbSideEffects(t *testing.T) {
	service, st, movie, _ := newServiceFixture(t, nil, 0)
	ctx := context.Background()
	resource := domain.Resource{
		SourceID: "agaghhh", MovieID: movie.ID, AssetType: "subtitle_file",
		URI:     "https://agaghhh.invalid/resources/audit-subtitle",
		URIHash: domain.HashName("audit subtitle"), Name: "MFYD-114 subtitle",
		Attachment: "audit-subtitle.zip", SizeBytes: 38_700,
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	before := len(serviceStateServer(t, service).Requests())
	if _, err := service.Apply(ctx, movie, resource); !errors.Is(err, ErrUnsupportedAsset) {
		t.Fatalf("subtitle apply error = %v, want ErrUnsupportedAsset", err)
	}
	if after := len(serviceStateServer(t, service).Requests()); after != before {
		t.Fatalf("subtitle apply made %d qB request(s)", after-before)
	}
	var jobs int
	if err := st.DB().QueryRowContext(ctx, `SELECT count(*) FROM delivery_jobs WHERE resource_id = $1`, resource.ID).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("subtitle apply created %d delivery job(s)", jobs)
	}
}
