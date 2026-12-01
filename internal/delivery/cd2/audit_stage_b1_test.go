package cd2

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"

	"mgb-light/internal/delivery/cd2pb"
	"mgb-light/internal/domain"
)

type auditB1CD2 struct {
	cd2pb.UnimplementedCloudDriveFileSrvServer
	mu    sync.Mutex
	calls int
}

func (f *auditB1CD2) count() {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
}

func (f *auditB1CD2) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *auditB1CD2) AddOfflineFiles(context.Context, *cd2pb.AddOfflineFileRequest) (*cd2pb.FileOperationResult, error) {
	f.count()
	return &cd2pb.FileOperationResult{}, nil
}

func (f *auditB1CD2) ListOfflineFilesByPath(context.Context, *cd2pb.FileRequest) (*cd2pb.OfflineFileListResult, error) {
	f.count()
	return &cd2pb.OfflineFileListResult{}, nil
}

// AUDIT B1-8: CloudDrive2 must reject subtitle metadata before any RPC or job
// creation.
func TestAuditB1SubtitleApplyHasNoCloudDriveRPC(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fake := &auditB1CD2{}
	server := grpc.NewServer()
	cd2pb.RegisterCloudDriveFileSrvServer(server, fake)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})

	st := openDeliveryStore(t)
	ctx := context.Background()
	movie := domain.Movie{NormalizedCode: "MFYD-114", Title: "audit subtitle movie"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	resource := domain.Resource{
		SourceID: "agaghhh", MovieID: movie.ID, AssetType: "subtitle_file",
		URI:     "https://agaghhh.invalid/resources/audit-subtitle",
		URIHash: domain.HashName(strings.Repeat("subtitle", 2)), Name: "MFYD-114 subtitle",
		Attachment: "audit-subtitle.zip", SizeBytes: 38_700,
	}
	if err := st.UpsertResource(ctx, &resource); err != nil {
		t.Fatal(err)
	}
	service, err := NewService(ctx, Config{
		Endpoint: "http://" + listener.Addr().String(),
		Token:    "audit-token",
		SaveRoot: "/115/Downloads",
		Timeout:  3 * time.Second,
		Store:    st,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	if _, err := service.Apply(ctx, movie, resource, "/115/Downloads"); err == nil {
		t.Fatal("subtitle apply unexpectedly succeeded")
	} else if !strings.Contains(err.Error(), "CloudDrive2 delivery rejected") {
		t.Fatalf("subtitle apply error = %v", err)
	}
	if calls := fake.callCount(); calls != 0 {
		t.Fatalf("subtitle apply made %d CloudDrive2 RPC call(s)", calls)
	}
	var jobs int
	if err := st.DB().QueryRowContext(ctx, `SELECT count(*) FROM delivery_jobs WHERE resource_id = $1`, resource.ID).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("subtitle apply created %d delivery job(s)", jobs)
	}
}
