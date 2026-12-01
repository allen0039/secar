package qbittorrent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"mgb-light/internal/domain"
)

// AUDIT B0-3: Refresh must reject ED2K before it depends on the qB external id,
// so an ED2K job can never cause a login or torrent query.
func TestAuditB0RefreshRejectsED2KBeforeExternalIDCheck(t *testing.T) {
	service, st, movie, _ := newServiceFixture(t, nil, 0)
	ctx := context.Background()
	resource := domain.Resource{
		SourceID: "agaghhh", MovieID: movie.ID, AssetType: "ed2k",
		URI:      "ed2k://|file|audit-refresh.bin|1024|" + strings.Repeat("c", 32) + "|/",
		ED2KHash: strings.Repeat("c", 32), Name: "audit ED2K refresh",
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	job, _, err := st.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qbittorrent",
		SavePath:    "/downloads/agaghhh/2026/AUD-B0-2",
		DeliveryKey: "qbittorrent:audit-b0:refresh-order",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, resource.ED2KHash); err != nil {
		t.Fatal(err)
	}
	// Remove the external id so a capability check placed after the hash check
	// would fail with "external id is unavailable" instead of ErrUnsupportedAsset.
	if _, err := st.DB().ExecContext(ctx,
		`UPDATE delivery_jobs SET external_id = '' WHERE id = $1`, job.ID,
	); err != nil {
		t.Fatal(err)
	}
	job, err = st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	beforeAttempts, err := st.DeliveryAttemptCount(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}

	refreshed, err := service.Refresh(ctx, job)
	if !errors.Is(err, ErrUnsupportedAsset) {
		t.Fatalf("refresh error = %v, want ErrUnsupportedAsset", err)
	}
	if refreshed == nil || refreshed.State != domain.DeliverySubmitted {
		t.Fatalf("refresh returned %#v", refreshed)
	}
	if got := len(serviceStateServer(t, service).Requests()); got != 0 {
		t.Fatalf("ED2K refresh caused %d qB request(s)", got)
	}
	afterAttempts, err := st.DeliveryAttemptCount(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterAttempts != beforeAttempts {
		t.Fatalf("ED2K refresh wrote delivery attempts: %d -> %d", beforeAttempts, afterAttempts)
	}
}

// AUDIT B0-3: Retry must refuse ED2K before leaving the failed state, and it
// must not consume or reset the retry round.
func TestAuditB0RetryRejectsED2KWithoutConsumingRound(t *testing.T) {
	service, st, movie, _ := newServiceFixture(t, nil, 0)
	ctx := context.Background()
	resource := domain.Resource{
		SourceID: "agaghhh", MovieID: movie.ID, AssetType: "ed2k",
		URI:      "ed2k://|file|audit-retry.bin|1024|" + strings.Repeat("d", 32) + "|/",
		ED2KHash: strings.Repeat("d", 32), Name: "audit ED2K retry",
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	job, _, err := st.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qbittorrent",
		SavePath:    "/downloads/agaghhh/2026/AUD-B0-3",
		DeliveryKey: "qbittorrent:audit-b0:retry-round",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, resource.ED2KHash); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx,
		`UPDATE delivery_jobs SET retry_round = 5 WHERE id = $1`, job.ID,
	); err != nil {
		t.Fatal(err)
	}
	job, err = st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := service.Retry(ctx, job); !errors.Is(err, ErrUnsupportedAsset) {
		t.Fatalf("retry error = %v, want ErrUnsupportedAsset", err)
	}
	reloaded, err := st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.State != domain.DeliveryFailed || reloaded.RetryRound != 5 {
		t.Fatalf("rejected retry changed job: state=%s round=%d", reloaded.State, reloaded.RetryRound)
	}
	if got := len(serviceStateServer(t, service).Requests()); got != 0 {
		t.Fatalf("ED2K retry caused %d qB request(s)", got)
	}
}
