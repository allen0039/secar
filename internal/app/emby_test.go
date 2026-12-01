package app

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"mgb-light/internal/config"
	"mgb-light/internal/domain"
	"mgb-light/internal/emby"
	"mgb-light/internal/store/storetest"
)

func TestLinkEmbyItemOnlyFlagsNewAssociation(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	movie := domain.Movie{NormalizedCode: "EMB-100", Title: "existing"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	application := &App{
		Config: config.Defaults(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store:  st,
	}
	item := emby.Item{ID: "emby-100", Name: "existing", Code: "EMB-100"}
	first, err := application.linkEmbyItem(ctx, item)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Linked || first.Created || first.MovieID != movie.ID {
		t.Fatalf("first link = %#v", first)
	}
	second, err := application.linkEmbyItem(ctx, item)
	if err != nil {
		t.Fatal(err)
	}
	if second.Linked || second.Created || second.MovieID != movie.ID {
		t.Fatalf("second link = %#v", second)
	}
	if pushed, failed := application.autoPushEmbyMovie(ctx, movie.ID); pushed != 0 || failed != 0 {
		t.Fatalf("disabled auto push = pushed:%d failed:%d", pushed, failed)
	}
}
