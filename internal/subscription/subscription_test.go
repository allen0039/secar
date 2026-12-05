package subscription

import (
	"testing"

	"mgb-light/internal/domain"
)

func TestConditionsMatch(t *testing.T) {
	uncensored := true
	conditions := Conditions{
		CodePrefixes: []string{"SSIS-"},
		Actors:       []string{"Yua"},
		MinRating:    4,
		Uncensored:   &uncensored,
	}
	movie := domain.Movie{
		NormalizedCode: "SSIS-123",
		Title:          "Sample",
		Rating:         4.5,
		Performers:     []domain.Performer{{Name: "Yua"}},
		Metadata: map[string]any{
			"import": map[string]any{"uncensored": true},
		},
	}
	if !conditions.Match(movie) {
		t.Fatal("expected match")
	}
	movie.Rating = 3
	if conditions.Match(movie) {
		t.Fatal("expected rating mismatch")
	}
}

func TestSehuatangSubscriptionNormalizesSource(t *testing.T) {
	item := Subscription{ID: "sub-1", Name: "forum", Kind: KindSeHuaTang}
	item.Normalize()
	if item.SourceID != "sehuatang" {
		t.Fatalf("source_id = %q", item.SourceID)
	}
	if err := item.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestJavDBAPISubscriptionNormalizesSource(t *testing.T) {
	item := Subscription{ID: "sub-2", Name: "app", Kind: KindJavDBAPISearch, Query: "SSIS-001"}
	item.Normalize()
	if item.SourceID != "javdbapi" {
		t.Fatalf("source_id = %q", item.SourceID)
	}
	if err := item.Validate(); err != nil {
		t.Fatal(err)
	}
	missing := Subscription{ID: "sub-3", Name: "app", Kind: KindJavDBAPISearch}
	if err := missing.Validate(); err == nil {
		t.Fatal("App API subscription without a query must be rejected")
	}
}

func TestV2KindsValidateAndNormalize(t *testing.T) {
	movie := Subscription{ID: "m", Name: "movie", Kind: KindMovie, TargetValue: "ssis-001"}
	movie.Normalize()
	if movie.TargetValue != "SSIS-001" || movie.TargetType != "movie" {
		t.Fatalf("movie normalized = %#v", movie)
	}
	if err := movie.Validate(); err != nil {
		t.Fatal(err)
	}
	fromCodes := Subscription{ID: "m2", Name: "movie", Kind: KindMovie, Conditions: Conditions{Codes: []string{"abc-123"}}}
	fromCodes.Normalize()
	if fromCodes.TargetValue != "ABC-123" {
		t.Fatalf("conditions fallback target = %q", fromCodes.TargetValue)
	}
	if err := (Subscription{ID: "m3", Name: "movie", Kind: KindMovie}).Validate(); err == nil {
		t.Fatal("movie subscription without a code must be rejected")
	}

	actor := Subscription{ID: "a", Name: "actor", Kind: KindActor, TargetValue: "Yua"}
	if err := actor.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (Subscription{ID: "a2", Name: "actor", Kind: KindActor}).Validate(); err == nil {
		t.Fatal("actor subscription without a target must be rejected")
	}
	maker := Subscription{ID: "k", Name: "maker", Kind: KindMaker, TargetValue: "S1"}
	if err := maker.Validate(); err != nil {
		t.Fatal(err)
	}
	series := Subscription{ID: "s", Name: "series", Kind: KindSeries, TargetValue: "Series A"}
	if err := series.Validate(); err != nil {
		t.Fatal(err)
	}

	pool := Subscription{ID: "p", Name: "pool", Kind: KindPoolRule}
	if err := pool.Validate(); err == nil {
		t.Fatal("pool rule without filters must be rejected")
	}
	pool.IncludeKeywords = []string{"中文字幕"}
	if err := pool.Validate(); err != nil {
		t.Fatal(err)
	}

	badTarget := Subscription{ID: "b", Name: "bad", Kind: KindPoolRule, IncludeKeywords: []string{"x"},
		DeliveryTarget: "ftp"}
	if err := badTarget.Validate(); err == nil {
		t.Fatal("unsupported delivery target must be rejected")
	}
	badTier := Subscription{ID: "t", Name: "tier", Kind: KindPoolRule, IncludeKeywords: []string{"x"},
		RequiredTier: 5}
	if err := badTier.Validate(); err == nil {
		t.Fatal("required tier outside 0..4 must be rejected")
	}
	badSizes := Subscription{ID: "z", Name: "sizes", Kind: KindPoolRule, IncludeKeywords: []string{"x"},
		MinSizeBytes: 10, MaxSizeBytes: 5}
	if err := badSizes.Validate(); err == nil {
		t.Fatal("min size above max size must be rejected")
	}
}

func TestV2KindsMatchMovies(t *testing.T) {
	movie := domain.Movie{
		NormalizedCode: "SSIS-100",
		Title:          "Sample Title",
		Maker:          "S1",
		Series:         "Sample Series",
		Performers:     []domain.Performer{{Name: "Yua"}},
	}
	actor := Subscription{Kind: KindActor, TargetValue: "Yua"}
	if ok, _ := actor.MatchMovie(movie); !ok {
		t.Fatal("actor subscription did not match performer")
	}
	if ok, _ := (Subscription{Kind: KindActor, TargetValue: "Other"}).MatchMovie(movie); ok {
		t.Fatal("actor mismatch matched")
	}
	maker := Subscription{Kind: KindMaker, TargetValue: "s1"}
	if ok, _ := maker.MatchMovie(movie); !ok {
		t.Fatal("maker match should be case-insensitive")
	}
	series := Subscription{Kind: KindSeries, TargetValue: "Sample Series"}
	if ok, _ := series.MatchMovie(movie); !ok {
		t.Fatal("series subscription did not match")
	}
	wrongMovie := Subscription{Kind: KindMovie, TargetValue: "SSIS-999"}
	if ok, _ := wrongMovie.MatchMovie(movie); ok {
		t.Fatal("movie subscription matched a different code")
	}
}

func TestMatchResourceFiltersAndDeliveryCompatibility(t *testing.T) {
	movie := domain.Movie{NormalizedCode: "SSIS-200", Title: "Sample Title"}
	base := domain.Resource{
		SourceID: "sehuatang", MovieID: "movie-1", AssetType: "magnet",
		URI:      "magnet:?xt=urn:btih:" + "0123456789abcdef0123456789abcdef01234567",
		Infohash: "0123456789abcdef0123456789abcdef01234567",
		Name:     "SSIS-200 中文字幕 1080p", SizeBytes: 4 << 30,
		Metadata: map[string]any{"import": map[string]any{"forum_id": "103", "forum_name": "中文字幕"}},
	}
	sub := Subscription{DeliveryTarget: DeliveryQB, RequiredTier: 2, MinSizeBytes: 1 << 30,
		MaxSizeBytes: 8 << 30, IncludeKeywords: []string{"中文字幕"}, ExcludeKeywords: []string{"合集"},
		Sources: []string{"sehuatang"}, Forums: []string{"103"}}
	sub.Normalize()
	if ok, reasons := sub.MatchResource(movie, base); !ok {
		t.Fatalf("base resource rejected: %#v", reasons)
	}

	collection := base
	collection.Metadata = map[string]any{"import": map[string]any{"kind": "collection"}}
	if ok, _ := sub.MatchResource(movie, collection); ok {
		t.Fatal("collection must be rejected")
	}
	wrongSource := base
	wrongSource.SourceID = "avfan"
	if ok, _ := sub.MatchResource(movie, wrongSource); ok {
		t.Fatal("source filter not applied")
	}
	wrongForum := base
	wrongForum.Metadata = map[string]any{"import": map[string]any{"forum_id": "999"}}
	if ok, _ := sub.MatchResource(movie, wrongForum); ok {
		t.Fatal("forum filter not applied")
	}
	tooSmall := base
	tooSmall.SizeBytes = 1 << 20
	if ok, _ := sub.MatchResource(movie, tooSmall); ok {
		t.Fatal("min size filter not applied")
	}
	tooBig := base
	tooBig.SizeBytes = 20 << 30
	if ok, _ := sub.MatchResource(movie, tooBig); ok {
		t.Fatal("max size filter not applied")
	}
	excluded := base
	excluded.Name = "SSIS-200 中文字幕 合集"
	if ok, _ := sub.MatchResource(movie, excluded); ok {
		t.Fatal("exclude keyword not applied")
	}
	plain := base
	plain.Name = "SSIS-200 1080p"
	plain.Metadata = map[string]any{"import": map[string]any{"forum_id": "103"}}
	if ok, _ := sub.MatchResource(movie, plain); ok {
		t.Fatal("include keyword not applied")
	}
	lowTier := base
	lowTier.Name = "SSIS-200 1080p"
	lowTier.Metadata = map[string]any{"import": map[string]any{"forum_id": "103"}}
	lowSub := Subscription{DeliveryTarget: DeliveryAuto}
	if ok, _ := lowSub.MatchResource(movie, lowTier); !ok {
		t.Fatal("no required tier should accept a plain resource")
	}

	ed2k := base
	ed2k.AssetType = "ed2k"
	ed2k.ED2KHash = "0123456789abcdef0123456789abcdef"
	if ok, _ := (Subscription{DeliveryTarget: DeliveryQB}).MatchResource(movie, ed2k); ok {
		t.Fatal("qBittorrent must reject ED2K")
	}
	torrentFile := base
	torrentFile.AssetType = "torrent_file"
	if ok, _ := (Subscription{DeliveryTarget: DeliveryCD2}).MatchResource(movie, torrentFile); ok {
		t.Fatal("CloudDrive2 must reject torrent_file")
	}
	unsupported := base
	unsupported.AssetType = "nzb"
	if ok, _ := (Subscription{DeliveryTarget: DeliveryAuto}).MatchResource(movie, unsupported); ok {
		t.Fatal("unsupported asset types must be rejected")
	}
}
