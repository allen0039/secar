package web

import (
	"strings"
	"testing"
)

func TestConsolePageLoadsThemeScript(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `<script src="/console/theme.js"></script>`) {
		t.Fatal("console page does not load the theme bootstrap script")
	}

	theme, err := Files.ReadFile("console/theme.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`const key = "secar.theme";`,
		`prefers-color-scheme: dark`,
		`document.documentElement.dataset.theme`,
		`localStorage.removeItem(key)`,
	} {
		if !strings.Contains(string(theme), want) {
			t.Fatalf("theme bootstrap lost expected behavior: %q", want)
		}
	}
}

func TestConsoleAssetKeepsSecurityFixes(t *testing.T) {
	data, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	for _, want := range []string{
		`/^\/covers\/[^/]+$/i`,
		"try {\n      payload = JSON.parse(raw);",
		"reportError(error);",
		"conditions: rule.conditions ? JSON.parse(JSON.stringify(rule.conditions)) : {}",
		"save_path: rule.save_path || \"\"",
		"const existing = state.editingPushRule?.conditions || {};",
		"save_path: state.editingPushRuleId ? (state.editingPushRule?.save_path || \"\") : \"\"",
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("console asset lost expected security fix: %q", want)
		}
	}
	if strings.Contains(source, `.catch((error) => toast(`) {
		t.Fatal("a promise chain still surfaces raw errors without reportError")
	}
}

func TestConsoleShowsSingleCollectionCoverAndMovieMedia(t *testing.T) {
	data, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	for _, want := range []string{
		`const coverURL = safeImageURL(movie.cover_url) || images[0] || "";`,
		`function collectionIsDecorativeImage(url)`,
		`function collectionCoverImageScore(image, url)`,
		`function selectCollectionCover(images)`,
		`scheduleCollectionCoverSelection(item, cover, images)`,
		`function movieScreenshots(movie)`,
		`function movieTrailerURL(movie)`,
		`className: "detail-trailer"`,
		`className: "detail-gallery"`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("console media rendering is missing %q", want)
		}
	}
	if strings.Contains(source, `for (const url of images.slice(0, 4))`) {
		t.Fatal("resource pool still renders a four-image collage")
	}
	if strings.Contains(source, `const coverURL = safeImageURL(movie.cover_url) || images[0] || "";`) &&
		!strings.Contains(source, `scheduleCollectionCoverSelection(item, cover, images)`) {
		t.Fatal("resource pool does not refine the first collected image as a cover")
	}
}

func TestConsoleSeparatesCollectionWorkspace(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	source := string(page)
	for _, want := range []string{
		`data-view="collect"`,
		`id="view-collect"`,
		`id="open-collect-import-drawer"`,
		`id="collection-plan-list"`,
		`id="collect-tasks"`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("console collection workspace is missing %q", want)
		}
	}
	poolStart := strings.Index(source, `id="view-pool"`)
	downloadStart := strings.Index(source, `id="view-downloads"`)
	if poolStart < 0 || downloadStart <= poolStart {
		t.Fatal("console resource pool section is missing")
	}
	pool := source[poolStart:downloadStart]
	for _, unwanted := range []string{`id="collection-plan-list"`, `id="collect-tasks"`, `id="sehuatang-forum"`} {
		if strings.Contains(pool, unwanted) {
			t.Fatalf("resource pool still contains collection controls: %q", unwanted)
		}
	}
	if !strings.Contains(pool, `id="collect-results"`) {
		t.Fatal("resource pool no longer shows collected results")
	}
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`state.collectionForums = collectionForums;`,
		`for (const forum of collectionForums)`,
	} {
		if !strings.Contains(string(script), want) {
			t.Fatalf("console collection forum filtering is missing %q", want)
		}
	}
}

func TestConsoleUsesX1080LanguageAndSourceExports(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	source := string(page)
	for _, want := range []string{
		`导入 x1080`,
		`id="export-sehuatang"`,
		`id="export-x1080"`,
		`导出 x1080`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("console x1080 language/export control is missing %q", want)
		}
	}
	if strings.Contains(source, `MOMO`) {
		t.Fatal("console still shows MOMO branding")
	}
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`function exportSource(source, label)`,
		`exportSource("sehuatang", "sehuatang")`,
		`exportSource("agaghhh", "x1080")`,
	} {
		if !strings.Contains(string(script), want) {
			t.Fatalf("console source export is missing %q", want)
		}
	}
}

func TestConsoleShowsX1080UploadProgress(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`id="momo-upload-progress"`,
		`id="momo-upload-progress-percent"`,
		`id="momo-upload-progress-bar"`,
	} {
		if !strings.Contains(string(page), want) {
			t.Fatalf("console upload progress markup is missing %q", want)
		}
	}
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`xhr.upload.addEventListener("progress"`,
		`onProgress: ({ loaded, total, percent })`,
		`q("#momo-upload-progress-percent")`,
	} {
		if !strings.Contains(string(script), want) {
			t.Fatalf("console upload progress logic is missing %q", want)
		}
	}
}

func TestConsoleUsesServerCollectionPagination(t *testing.T) {
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	source := string(script)
	for _, want := range []string{
		`page_size: String(filters.pageSize)`,
		`params.set("q", filters.query.trim())`,
		`state.collection.total = Number(data?.total) || 0`,
		`state.collection.facets = data?.facets ||`,
		`Number(stats.image_posts || 0)`,
		`requestToken !== filters.requestToken`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("console collection pagination is missing %q", want)
		}
	}
}

func TestConsoleSupportsCronCollectionSchedule(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`id="collection-plan-schedule-type"`,
		`id="collection-plan-cron-expression"`,
		`id="collection-plan-cron-timezone"`,
		`data-cron="0 3 * * *"`,
	} {
		if !strings.Contains(string(page), want) {
			t.Fatalf("console cron schedule form is missing %q", want)
		}
	}
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`function collectionScheduleLabel(plan)`,
		`function syncCollectionScheduleFields()`,
		`schedule_type: q("#collection-plan-schedule-type").value`,
		`cron_expression:`,
		`cron_timezone:`,
	} {
		if !strings.Contains(string(script), want) {
			t.Fatalf("console cron schedule behavior is missing %q", want)
		}
	}
}
