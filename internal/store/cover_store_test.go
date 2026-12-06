package store

import (
	"context"
	"errors"
	"testing"

	"mgb-light/internal/covermeta"
	"mgb-light/internal/domain"
)

func TestCoverCandidateRegistrationIsIdempotent(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	movie := domain.Movie{ID: "cover-movie", NormalizedCode: "COV-001", Title: "cover", SourceID: "avfan"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	candidate := domain.CoverCandidate{
		Source: "avfan", URL: "https://img.test/one.jpg", Referer: "https://avfan.test/",
	}
	created, err := st.RegisterMovieCoverCandidate(ctx, movie.ID, candidate)
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("first registration did not create a candidate")
	}
	created, err = st.RegisterMovieCoverCandidate(ctx, movie.ID, candidate)
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("second registration created a duplicate candidate")
	}
	candidates, err := st.MovieCoverCandidates(ctx, movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].Source != "avfan" || candidates[0].URL != candidate.URL {
		t.Fatalf("candidates = %#v", candidates)
	}
	if candidates[0].ID != covermeta.CandidateID("avfan", candidate.URL) {
		t.Fatalf("candidate id = %q", candidates[0].ID)
	}
}

func TestCoverCandidateRejectsInvalidURL(t *testing.T) {
	st := newTestStore(t)
	movie := domain.Movie{ID: "cover-invalid", Title: "invalid", SourceID: "import"}
	if err := st.UpsertMovie(context.Background(), &movie); err != nil {
		t.Fatal(err)
	}
	for _, rawURL := range []string{"", "ftp://img.test/a.jpg", "file:///etc/passwd", "http://user@img.test/a.jpg"} {
		created, err := st.RegisterMovieCoverCandidate(context.Background(), movie.ID,
			domain.CoverCandidate{Source: "import", URL: rawURL})
		if err != nil {
			t.Fatal(err)
		}
		if created {
			t.Fatalf("invalid URL %q was registered", rawURL)
		}
	}
	candidates, err := st.MovieCoverCandidates(context.Background(), movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 0 {
		t.Fatalf("invalid candidates = %#v", candidates)
	}
}

func TestCoverStateDefaultsToAutomatic(t *testing.T) {
	st := newTestStore(t)
	state, err := st.MovieCoverState(context.Background(), "missing-movie")
	if err != nil {
		t.Fatal(err)
	}
	if state.ManualCandidateID != "" || state.Version != 0 {
		t.Fatalf("state = %#v", state)
	}
}

func TestManualCoverSelectionAndRestore(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	movie := domain.Movie{ID: "manual-movie", Title: "manual", SourceID: "avfan"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	candidate := domain.CoverCandidate{Source: "avfan", URL: "https://img.test/manual.jpg"}
	if _, err := st.RegisterMovieCoverCandidate(ctx, movie.ID, candidate); err != nil {
		t.Fatal(err)
	}
	id := covermeta.CandidateID("avfan", candidate.URL)
	version, err := st.SetMovieCoverManual(ctx, movie.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	if version != 1 {
		t.Fatalf("version = %d", version)
	}
	state, err := st.MovieCoverState(ctx, movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.ManualCandidateID != id || state.Version != 1 || state.ManualUpdatedAt == nil {
		t.Fatalf("state = %#v", state)
	}
	version, err = st.SetMovieCoverManual(ctx, movie.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	if version != 2 {
		t.Fatalf("version after reselect = %d", version)
	}
	version, err = st.ClearMovieCoverManual(ctx, movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if version != 3 {
		t.Fatalf("version after restore = %d", version)
	}
	state, err = st.MovieCoverState(ctx, movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.ManualCandidateID != "" || state.Version != 3 {
		t.Fatalf("restored state = %#v", state)
	}
}

func TestManualCoverRejectsCandidateFromAnotherMovie(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	for _, id := range []string{"movie-a", "movie-b"} {
		movie := domain.Movie{ID: id, Title: id, SourceID: "avfan"}
		if err := st.UpsertMovie(ctx, &movie); err != nil {
			t.Fatal(err)
		}
	}
	candidate := domain.CoverCandidate{Source: "avfan", URL: "https://img.test/a.jpg"}
	if _, err := st.RegisterMovieCoverCandidate(ctx, "movie-a", candidate); err != nil {
		t.Fatal(err)
	}
	id := covermeta.CandidateID("avfan", candidate.URL)
	if _, err := st.SetMovieCoverManual(ctx, "movie-b", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-movie selection error = %v", err)
	}
	if _, err := st.SetMovieCoverManual(ctx, "movie-b", "arbitrary"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("arbitrary selection error = %v", err)
	}
}

func TestUpsertMovieRegistersCoverProvenance(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	movie := domain.Movie{
		ID: "prov-movie", Title: "prov", SourceID: "avfan",
		CoverURL: "https://img.test/avfan.jpg", URL: "https://avfan.test/detail/1",
	}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	candidates, err := st.MovieCoverCandidates(ctx, movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 {
		t.Fatalf("candidates = %#v", candidates)
	}
	if candidates[0].Source != "avfan" || candidates[0].Referer != "https://avfan.test/" {
		t.Fatalf("candidate = %#v", candidates[0])
	}
}

func TestSecondaryImportDoesNotOverwritePrimaryFields(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	primary := domain.Movie{
		ID: "merge-movie", NormalizedCode: "MERGE-001", Title: "AVFan title",
		Description: "AVFan description", ReleaseDate: "2024-01-01",
		CoverURL: "https://img.test/avfan.jpg", SourceID: "avfan",
		Performers: []domain.Performer{{Name: "AVFan performer"}},
	}
	if err := st.UpsertMovie(ctx, &primary); err != nil {
		t.Fatal(err)
	}
	secondary := domain.Movie{
		ID: "merge-movie", NormalizedCode: "MERGE-001", Title: "import title",
		Description: "import description", ReleaseDate: "2025-02-02",
		CoverURL: "https://img.test/import.jpg", SourceID: "import",
		Maker: "import maker", Performers: []domain.Performer{{Name: "import performer"}},
		Tags: []string{"import-tag"},
	}
	if err := st.UpsertMovie(ctx, &secondary); err != nil {
		t.Fatal(err)
	}
	stored, err := st.MovieByID(ctx, "merge-movie")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Title != "AVFan title" || stored.Description != "AVFan description" ||
		stored.ReleaseDate != "2024-01-01" || stored.CoverURL != "https://img.test/avfan.jpg" {
		t.Fatalf("secondary import overwrote primary fields: %#v", stored)
	}
	if stored.Maker != "import maker" {
		t.Fatalf("secondary source did not fill an empty field: maker=%q", stored.Maker)
	}
	if len(stored.Performers) != 1 || stored.Performers[0].Name != "AVFan performer" {
		t.Fatalf("performers = %#v", stored.Performers)
	}
	if len(stored.Tags) != 1 || stored.Tags[0] != "import-tag" {
		t.Fatalf("tags were not merged: %#v", stored.Tags)
	}
	candidates, err := st.MovieCoverCandidates(ctx, "merge-movie")
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 {
		t.Fatalf("provenance candidates were not kept separately: %#v", candidates)
	}
}

func TestLatePrimaryCoverUpgradesImportedCover(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	imported := domain.Movie{
		ID: "late-movie", Title: "imported", Description: "import description",
		CoverURL: "https://img.test/import.jpg", SourceID: "import",
	}
	if err := st.UpsertMovie(ctx, &imported); err != nil {
		t.Fatal(err)
	}
	primary := domain.Movie{
		ID: "late-movie", Title: "primary", CoverURL: "https://img.test/avfan.jpg",
		SourceID: "avfan",
	}
	if err := st.UpsertMovie(ctx, &primary); err != nil {
		t.Fatal(err)
	}
	stored, err := st.MovieByID(ctx, "late-movie")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Title != "primary" || stored.CoverURL != "https://img.test/avfan.jpg" {
		t.Fatalf("late primary did not upgrade: %#v", stored)
	}
	if stored.Description != "import description" {
		t.Fatalf("late primary erased a previously filled field: %q", stored.Description)
	}
	candidates, err := st.MovieCoverCandidates(ctx, "late-movie")
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 {
		t.Fatalf("candidates = %#v", candidates)
	}
}

func TestEmptyImportKeepsExistingCover(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	primary := domain.Movie{
		ID: "empty-movie", Title: "primary", CoverURL: "https://img.test/avfan.jpg",
		SourceID: "avfan",
	}
	if err := st.UpsertMovie(ctx, &primary); err != nil {
		t.Fatal(err)
	}
	empty := domain.Movie{ID: "empty-movie", Title: "", CoverURL: "", SourceID: "import"}
	if err := st.UpsertMovie(ctx, &empty); err != nil {
		t.Fatal(err)
	}
	stored, err := st.MovieByID(ctx, "empty-movie")
	if err != nil {
		t.Fatal(err)
	}
	if stored.CoverURL != "https://img.test/avfan.jpg" || stored.Title != "primary" {
		t.Fatalf("empty import changed the movie: %#v", stored)
	}
	candidates, err := st.MovieCoverCandidates(ctx, "empty-movie")
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].Source != "avfan" {
		t.Fatalf("candidates = %#v", candidates)
	}
}

func TestLegacyCoverIsRegisteredWithUnknownSource(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	movie := domain.Movie{ID: "legacy-movie", Title: "legacy", CoverURL: "https://img.test/legacy.jpg"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	candidates, err := st.MovieCoverCandidates(ctx, "legacy-movie")
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].Source != "unknown" {
		t.Fatalf("candidates = %#v", candidates)
	}
	if covermeta.SourceLabel(candidates[0].Source) != "来源未知" {
		t.Fatalf("label = %q", covermeta.SourceLabel(candidates[0].Source))
	}
}
