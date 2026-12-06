package web

import (
	"strings"
	"testing"
)

func mustAsset(t *testing.T, name string) string {
	t.Helper()
	data, err := Files.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestConsoleCoverDialogHooks(t *testing.T) {
	source := mustAsset(t, "console/app.js")
	for _, want := range []string{
		"function movieCoverURL(movie, candidateId = \"\", version = 0)",
		"/api/movies/",
		"function openCoverDialog(movie)",
		"function confirmCoverSelection()",
		"function restoreAutomaticCover()",
		"/cover/candidates",
		"/cover/select",
		"/cover/auto",
		`text: "更换封面"`,
		"预览中，尚未保存。",
		"coverDialogReady",
		"function refreshCoverDialogAfterConflict(movieId, dialog)",
		"candidate_id: candidateId, version",
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("console cover interaction is missing %q", want)
		}
	}
	if strings.Contains(source, "修复封面") {
		t.Fatal("console still offers the old cover repair wording")
	}
}

func TestConsoleDetailLayoutHooks(t *testing.T) {
	source := mustAsset(t, "console/app.js")
	for _, want := range []string{
		"function renderDetailDescription(movie)",
		"function renderDetailPerformers(movie, performers)",
		"function renderDetailTags(movie)",
		"async function loadDetailCover(movie, view, cover, sourceNode, coverButton)",
		"coverButton.dataset.originalUrl",
		"X-Cover-Source",
		"X-Cover-Fallback",
		"X-Cover-Candidate",
		"saved_candidate_id",
		"与已保存候选不同",
		`movieCoverURL(movie, candidateId, view?.version || 0)`,
		"function waitForCoverImage(url)",
		"function hydrateMovieCovers(entries)",
		"/api/movies/covers?ids=",
		"封面加载中…",
		"封面：",
		"手动选择",
		"自动选择",
		"openImagePreview([url], 0, coverButton, \"封面原图\")",
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("detail rendering is missing %q", want)
		}
	}
	// A separate HEAD probe guessed the source after the image had already
	// loaded, which could disagree with the fallback the browser received.
	if strings.Contains(source, `method: "HEAD"`) {
		t.Fatal("detail still guesses the cover source with a second HEAD request")
	}
	style := mustAsset(t, "console/app.css")
	for _, want := range []string{
		".movie-poster { aspect-ratio: 2 / 3; }",
		".movie-poster img { object-fit: contain;",
		".movie-card .movie-poster { aspect-ratio: 16 / 10;",
		".movie-card .movie-poster img { object-fit: cover; }",
		".detail-hero { display: grid; grid-template-columns: 180px minmax(0, 1fr);",
		".detail-cover { width: 100%; aspect-ratio: 2 / 3;",
		".detail-cover img { object-fit: contain;",
		".cover-loading",
		".detail-description.is-clamped",
		".cover-dialog-body",
		".detail-hero { grid-template-columns: 112px minmax(0, 1fr);",
		".detail-hero { grid-template-columns: 96px minmax(0, 1fr);",
	} {
		if !strings.Contains(style, want) {
			t.Fatalf("cover/detail styling is missing %q", want)
		}
	}
}

func TestCoverDialogMarkup(t *testing.T) {
	page := mustAsset(t, "console/index.html")
	for _, want := range []string{
		`<dialog id="cover-dialog"`,
		`<h2 id="cover-dialog-title">更换封面</h2>`,
		`id="cover-dialog-status"`,
		`id="cover-restore-auto"`,
		`id="cover-confirm"`,
		`预览和关闭不会保存；只有确认后才会更换封面。`,
		`批量刷新封面候选`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("cover dialog markup is missing %q", want)
		}
	}
}
