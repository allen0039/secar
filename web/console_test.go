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

func TestConsoleFrostedThemeAndConsolidatedControls(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	consoleHTML := string(page)
	for _, want := range []string{
		`<meta name="theme-color" content="#EEF3F9">`,
		`class="utility-dock"`,
		`id="discover-tools" class="popover-menu"`,
		`id="pool-actions-menu" class="popover-menu"`,
		`class="filter-row-main"`,
		`class="filter-row-facets"`,
		`class="toggle-tile"`,
		`class="switch-input"`,
	} {
		if !strings.Contains(consoleHTML, want) {
			t.Fatalf("console page is missing consolidated UI element %q", want)
		}
	}

	theme, err := Files.ReadFile("console/theme.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`#0C1220`, `#EEF3F9`} {
		if !strings.Contains(string(theme), want) {
			t.Fatalf("theme bootstrap missing Style D theme color %q", want)
		}
	}

	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), `details.popover-menu[open]`) {
		t.Fatal("console script missing popover menu auto-close handler")
	}

	login, err := Files.ReadFile("login/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(login), `<meta name="theme-color" content="#EEF3F9">`) {
		t.Fatal("login page missing Style D theme-color meta tag")
	}

	proxy, err := Files.ReadFile("settings/proxy.html")
	if err != nil {
		t.Fatal(err)
	}
	proxyHTML := string(proxy)
	for _, want := range []string{
		`<meta name="theme-color" content="#EEF3F9">`,
		`id="enabled" name="enabled" class="switch-input"`,
		`id="test-before-apply" class="switch-input"`,
	} {
		if !strings.Contains(proxyHTML, want) {
			t.Fatalf("proxy page is missing Style D control %q", want)
		}
	}
}

func TestConsoleSeparatesDeliveryHistoryFromTaskCenter(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	source := string(page)
	for _, want := range []string{
		`id="view-downloads"`,
		`id="view-tasks"`,
		`data-view="tasks"`,
		`id="delivery-target-filter"`,
		`id="task-running-list"`,
		`id="task-recent-list"`,
		`id="task-kind-filter"`,
		`id="task-log-drawer"`,
		`data-view="downloads"`,
		`<span class="nav-label" data-short="推送">推送历史</span>`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("console task split is missing %q", want)
		}
	}
	for _, unwanted := range []string{
		`data-download-tab="tasks"`,
		`id="download-tasks-panel"`,
		`id="task-log-dialog"`,
		`后台任务</button>`,
	} {
		if strings.Contains(source, unwanted) {
			t.Fatalf("console still mixes tasks into downloads: %q", unwanted)
		}
	}

	downloadsStart := strings.Index(source, `id="view-downloads"`)
	tasksStart := strings.Index(source, `id="view-tasks"`)
	if downloadsStart < 0 || tasksStart <= downloadsStart {
		t.Fatal("console task center section is missing")
	}
	if strings.Contains(source[downloadsStart:tasksStart], `id="task-recent-list"`) {
		t.Fatal("downloads view still renders background tasks")
	}

	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(script)
	for _, want := range []string{
		`function loadTaskCenter()`,
		`function renderTaskCenter()`,
		`tasks: loadTaskCenter,`,
		`function closeTaskLog()`,
		`openDrawer("task-log")`,
		`state.deliveryTargetFilter`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("console task center logic is missing %q", want)
		}
	}
	if strings.Contains(source, `<span>下载</span>`) {
		t.Fatal("downloads navigation still uses the old label")
	}
	if strings.Contains(js, `tasks: "downloads"`) {
		t.Fatal("task center hash still resolves to the downloads view")
	}
	if strings.Contains(js, `async function loadTasks()`) {
		t.Fatal("downloads view still owns the background task loader")
	}
}

func TestConsoleRendersRecommendationReason(t *testing.T) {
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	source := string(script)
	for _, want := range []string{
		// One real reason per recommendation card, taken from the API payload.
		`function recommendationCards(payload)`,
		`reason: item.reason || ""`,
		`createMovieCard(movie, movie?.rank || 0, movie?.reason || "")`,
		`className: "movie-reason"`,
		// Both recommendation surfaces use the shared helper so home and discover
		// stay consistent.
		`const movies = recommendationCards(data);`,
		`以成功推送历史为主要依据`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("console recommendations are missing %q", want)
		}
	}
	// The old copy claimed the list came from browsing even when it did not.
	if strings.Contains(source, `根据最近浏览与搜索生成`) {
		t.Fatal("discover still claims recommendations come from browsing")
	}
	if strings.Contains(source, `浏览或搜索几部影片后，这里会出现推荐。`) {
		t.Fatal("empty recommendation copy still only mentions browsing")
	}

	css, err := Files.ReadFile("console/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), ".movie-reason") {
		t.Fatal("recommendation reason has no style")
	}
}
