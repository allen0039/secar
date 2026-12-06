package app

import (
	"testing"

	"mgb-light/internal/config"
	"mgb-light/internal/domain"
	"mgb-light/internal/store"
)

func TestCoverRequestHeadersUseTheSourceOwnReferer(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	application.Config.Sources["sehuatang"] = config.Source{BaseURL: "https://sehuatang.net"}
	application.Config.Sources["agaghhh"] = config.Source{BaseURL: "https://agaghhh.invalid"}
	application.Config.Sources["x1080"] = config.Source{BaseURL: "https://1080xin.invalid"}

	x1080 := application.coverRequestHeaders("x1080", "https://sehuatang.net/thread/1", "https://1080xin.invalid/a.jpg")
	if got := x1080["Referer"]; got != "https://1080xin.invalid/" {
		t.Fatalf("x1080 referer = %q, want its own source origin", got)
	}
	if got := x1080["Cookie"]; got != "" {
		t.Fatalf("x1080 received Sehuatang credentials: %q", got)
	}
	agaghhh := application.coverRequestHeaders("agaghhh", "", "https://agaghhh.invalid/a.jpg")
	if got := agaghhh["Referer"]; got != "https://agaghhh.invalid/" {
		t.Fatalf("agaghhh referer = %q", got)
	}
	sehuatang := application.coverRequestHeaders("sehuatang", "", "https://sehuatang.net/a.jpg")
	if got := sehuatang["Referer"]; got != "https://sehuatang.net/" {
		t.Fatalf("sehuatang referer = %q", got)
	}
}

func TestCoverRequestHeadersWithoutConfiguredX1080FallsBackToAgaghhh(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	application.Config.Sources["agaghhh"] = config.Source{BaseURL: "https://agaghhh.invalid"}
	delete(application.Config.Sources, "x1080")
	headers := application.coverRequestHeaders("x1080", "", "https://agaghhh.invalid/a.jpg")
	if got := headers["Referer"]; got != "https://agaghhh.invalid/" {
		t.Fatalf("x1080 fallback referer = %q", got)
	}
	if headers["Cookie"] != "" {
		t.Fatalf("x1080 fallback received credentials: %q", headers["Cookie"])
	}
}

func TestOrderCoverCandidatesPrefersCachedCrawlerImage(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	snapshot := &store.CoverSnapshot{
		MovieID:  "movie-cached",
		CoverURL: "https://avfan.invalid/new.jpg",
		State:    domain.CoverState{MovieID: "movie-cached"},
	}
	avfan := domain.CoverCandidate{
		ID: "avfan-new", MovieID: snapshot.MovieID, Source: "avfan",
		URL: "https://avfan.invalid/new.jpg",
	}
	imported := domain.CoverCandidate{
		ID: "import-cached", MovieID: snapshot.MovieID, Source: "import",
		URL: "https://import.invalid/cached.jpg",
	}
	if _, err := application.CoverProxy.Cache.Put(
		snapshot.MovieID, imported.ID, "image/jpeg", 16, 16, testJPEGBytes(t),
	); err != nil {
		t.Fatal(err)
	}
	ordered := application.orderCoverCandidates(snapshot, []domain.CoverCandidate{avfan, imported})
	if len(ordered) != 2 || ordered[0].ID != imported.ID {
		t.Fatalf("cached import should be first, got %#v", ordered)
	}
	if _, err := application.CoverProxy.Cache.Put(
		snapshot.MovieID, avfan.ID, "image/jpeg", 16, 16, testJPEGBytes(t),
	); err != nil {
		t.Fatal(err)
	}
	ordered = application.orderCoverCandidates(snapshot, []domain.CoverCandidate{imported, avfan})
	if len(ordered) != 2 || ordered[0].ID != avfan.ID {
		t.Fatalf("source precedence should break cached ties, got %#v", ordered)
	}
}
