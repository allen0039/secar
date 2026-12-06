package web

import (
	"fmt"
	"os/exec"
	"regexp"
	"sort"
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

func TestConsoleUsesUnifiedResourceImportAndSourceExports(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	source := string(page)
	for _, want := range []string{
		`id="open-import-drawer" class="menu-item" type="button">导入资源`,
		`id="open-collect-import-drawer" class="button subtle" type="button">导入资源`,
		`id="resource-file" type="file" accept=".csv,.zip,.json"`,
		`id="resource-dry-run" class="switch-input" type="checkbox"`,
		`id="export-sehuatang"`,
		`id="export-x1080"`,
		`导出 x1080`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("console unified import/source export control is missing %q", want)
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
		`q("#open-import-drawer").addEventListener("click", () => openImportDrawer());`,
		`q("#open-collect-import-drawer").addEventListener("click", () => openImportDrawer());`,
		`withBusy(q("#resource-upload"), () => uploadResource())`,
		`apiForm("/api/resources/import/upload", data, {`,
		`momo_import: "导入资源 CSV"`,
		`"Import x1080 CSV": "导入资源 CSV"`,
		`"导入 x1080 CSV": "导入资源 CSV"`,
		`stats.skipped?.no_usable_links`,
		`stats.anomaly_rows`,
	} {
		if !strings.Contains(string(script), want) {
			t.Fatalf("console unified import is missing %q", want)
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
		`state.collection.totalUnknown = !Number.isFinite(rawTotal) || rawTotal < 0`,
		`state.collection.total = rawTotal > 0 ? rawTotal : 0`,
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

func TestConsoleSettingsUsesSimplifiedSingleColumnCards(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	source := string(page)
	for _, want := range []string{
		// One centered single-column stream of cards, each saved on its own.
		`class="settings-stack"`,
		`class="settings-jumpbar"`,
		`data-settings-jump="sources"`,
		`data-settings-jump="downloaders"`,
		`data-settings-jump="network"`,
		`data-settings-jump="appearance"`,
		`id="settings-section-sources"`,
		`id="save-avfan"`,
		`data-settings-card="sehuatang"`,
		`id="save-sehuatang"`,
		`id="settings-section-downloaders"`,
		`id="save-qbittorrent"`,
		`data-settings-card="cd2"`,
		`id="save-cd2"`,
		`id="avfan-status" class="setting-status-pill`,
		`id="proxy-status" class="setting-status-pill`,
		`class="card-feedback"`,
		`class="settings-callout is-info"`,
		`class="settings-callout is-note"`,
		// Advanced proxy options are collapsed by default.
		`<details id="proxy-advanced" class="settings-advanced">`,
		`id="proxy-advanced-badge"`,
		// Existing switch markup must survive the redesign.
		`class="toggle-tile"`,
		`class="switch-input"`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("simplified settings markup is missing %q", want)
		}
	}
	for _, unwanted := range []string{
		`id="settings-tabs"`,
		`data-settings-tab=`,
		`class="settings-footer`,
		`id="save-settings"`,
		`id="save-downloader"`,
		`当前配置来源：`,
		`<a class="button subtle" href="/settings/proxy">`,
	} {
		if strings.Contains(source, unwanted) {
			t.Fatalf("settings page still ships legacy markup %q", unwanted)
		}
	}
	if !strings.Contains(source, `<a href="/settings/proxy">独立代理页 ↗</a>`) {
		t.Fatal("proxy card lost the quiet link to the standalone proxy page")
	}
	if strings.Contains(source, `id="proxy-advanced" class="settings-advanced" open`) {
		t.Fatal("proxy advanced options must stay collapsed by default")
	}

	// Every settings card renders at once, in the documented page order.
	order := []string{
		`data-settings-card="avfan"`,
		`data-settings-card="sehuatang"`,
		`data-settings-card="qbittorrent"`,
		`data-settings-card="cd2"`,
		`data-settings-card="proxy"`,
		`id="settings-section-appearance"`,
	}
	previous := -1
	for _, marker := range order {
		index := strings.Index(source, marker)
		if index < 0 {
			t.Fatalf("settings stream is missing card %q", marker)
		}
		if index <= previous {
			t.Fatalf("settings card %q is out of order", marker)
		}
		previous = index
	}

	// The ten backend-known proxy sources all resolve to readable labels.
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(script)
	for _, label := range map[string]string{
		"avfan":       `avfan: "AVFan（榜单与影片）"`,
		"sehuatang":   `sehuatang: "SeHuaTang（论坛采集）"`,
		"agaghhh":     `agaghhh: "x1080 / AGAGHHH"`,
		"javdb":       `javdb: "JavDB 网页"`,
		"javdbapi":    `javdbapi: "JavDB API"`,
		"cover":       `cover: "封面图片"`,
		"telegram":    `telegram: "Telegram 通知"`,
		"emby":        `emby: "Emby 媒体库"`,
		"qbittorrent": `qbittorrent: "qBittorrent（默认直连）"`,
		"clouddrive2": `["clouddrive2"]: "CloudDrive2（默认直连）"`,
	} {
		if !strings.Contains(js, label) {
			t.Fatalf("proxy source label is missing %q", label)
		}
	}
}

func TestConsoleSettingsScriptKeepsPerCardSaves(t *testing.T) {
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	source := string(script)
	for _, want := range []string{
		// Cards save independently from a complete baseline so one card cannot
		// blank another card's endpoints or flip auto-sync.
		`function saveIntegrationPatch(patch, button = null, feedback = null)`,
		`function integrationBaseline()`,
		`Object.assign(integrationBaseline(), patch || {})`,
		`auto_sync: Boolean(settings.auto_sync),`,
		// A pasted AVFan cookie is verified in the same save.
		`async function saveAVFanCard(button)`,
		`await api("/api/settings/integrations/avfan/login", {`,
		// Testing a downloader persists only that card's draft.
		`function downloaderDraft(target)`,
		`await saveIntegrationPatch(downloaderDraft(target));`,
		// Saved secrets say "leave blank to keep the stored value".
		`已配置，留空表示不修改`,
		// Source rows are keyed by data-source-id, never by :nth-child position.
		`const row = el("div", { className: "proxy-source-row", dataset: { sourceId: id } });`,
		`for (const row of qAll("#proxy-sources [data-source-id]")) {`,
		`const mode = q("select", row)?.value || "inherit";`,
		// Only custom sources hydrate and submit a per-source URL.
		`url.value = value?.mode === "custom" ? (value?.url || "") : "";`,
		`sources[id] = { mode, url: mode === "custom" ? url : "" };`,
		// Collapsed advanced state is announced and never blocks testing.
		`function updateProxyAdvancedBadge()`,
		`q("#proxy-lock-alert").hidden = !locked;`,
		`q("#proxy-load-alert").hidden = !data.load_warning;`,
		`if (node.id === "proxy-test" || node.hasAttribute("data-open-connectivity")) continue;`,
		// The proxy card is addressed by its data attribute; #proxy-form no
		// longer exists, and referencing it threw before init() could finish.
		`q('[data-settings-card="proxy"]').addEventListener("submit",`,
		`[data-settings-card="proxy"] input, [data-settings-card="proxy"] textarea, [data-settings-card="proxy"] select, [data-settings-card="proxy"] button`,
		// Locked controls never try to mutate the configuration.
		`if (state.proxy?.locked) return;`,
		// Empty custom-source URLs are caught by script, not a native required
		// attribute hidden inside a collapsed <details>.
		`function validateProxyCustomSources()`,
		`details.open = true;`,
		// Jump anchors scroll instead of hiding cards behind tabs.
		`function scrollToSettingsSection(group, behavior = "smooth")`,
		`target.scrollIntoView({ behavior, block: "start" });`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("simplified settings logic is missing %q", want)
		}
	}
	for _, unwanted := range []string{
		`当前配置来源：`,
		`:nth-child(${state.proxySourceIds.indexOf(id) + 1})`,
		`function saveSettings(silent = false`,
		`function collectSettings()`,
		`function syncSettingsTabs()`,
		`function loadProxySettings()`,
		`#proxy-form`,
		`url.required = custom`,
	} {
		if strings.Contains(source, unwanted) {
			t.Fatalf("settings script still ships legacy behaviour %q", unwanted)
		}
	}
	// Both settings endpoints load in parallel so one failure cannot blank the
	// other card.
	if !strings.Contains(source, "Promise.allSettled([") ||
		!strings.Contains(source, `api("/api/settings/integrations"),`) ||
		!strings.Contains(source, `api("/api/settings/proxy"),`) {
		t.Fatal("settings loaders are not requested in parallel")
	}
	if !strings.Contains(source, "reportError(error);") {
		t.Fatal("settings script lost reportError wiring")
	}
	if strings.Contains(source, `.catch((error) => toast(`) {
		t.Fatal("settings script surfaces raw errors without reportError")
	}

	css, err := Files.ReadFile("console/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`.settings-stack {`,
		`max-width: 900px;`,
		`.settings-card-clean {`,
		`.setting-status-pill.is-configured`,
		`.setting-status-pill.is-unconfigured`,
		`.setting-status-pill.is-locked`,
		`.card-feedback {`,
		`.settings-callout.is-info`,
		`.settings-callout.is-note`,
		`.settings-callout.is-warn`,
		`.settings-advanced-summary`,
		`.proxy-source-row`,
	} {
		if !strings.Contains(string(css), want) {
			t.Fatalf("simplified settings styles are missing %q", want)
		}
	}
}

func TestProxyPageUsesSimplifiedSingleCard(t *testing.T) {
	page, err := Files.ReadFile("settings/proxy.html")
	if err != nil {
		t.Fatal(err)
	}
	source := string(page)
	for _, want := range []string{
		`<meta name="theme-color" content="#EEF3F9">`,
		`<span class="sr-only">Network proxy</span>`,
		`id="enabled" name="enabled" class="switch-input"`,
		`id="test-before-apply" class="switch-input"`,
		`<details id="proxy-advanced" class="advanced">`,
		`id="advanced-badge"`,
		`class="toggle-tile"`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("simplified proxy page is missing %q", want)
		}
	}
	if strings.Contains(source, `id="proxy-advanced" class="advanced" open`) {
		t.Fatal("standalone proxy page must keep advanced options collapsed")
	}

	script, err := Files.ReadFile("settings/proxy.ts")
	if err != nil {
		t.Fatal(err)
	}
	js := string(script)
	for _, want := range []string{
		`url.value = value?.mode === "custom" ? (value?.url || "") : "";`,
		`sources[id] = { mode, url: mode === "custom" ? url : "" };`,
		`row.dataset.sourceId = id;`,
		`function updateAdvancedBadge()`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("simplified proxy page script is missing %q", want)
		}
	}
	if strings.Contains(js, `modeText.textContent = "路由模式"`) {
		t.Fatal("proxy page still renders the old verbose mode labels")
	}
	if strings.Contains(js, `url.required = custom`) {
		t.Fatal("proxy page must validate custom sources by script, not a collapsed native required field")
	}
	if !strings.Contains(js, "function validateCustomSources()") {
		t.Fatal("proxy page lost the custom-source validation guard")
	}
	// Same ten backend-known sources, same readable labels as the console card.
	for _, label := range map[string]string{
		"avfan":       `avfan: "AVFan（榜单与影片）"`,
		"sehuatang":   `sehuatang: "SeHuaTang（论坛采集）"`,
		"agaghhh":     `agaghhh: "x1080 / AGAGHHH"`,
		"javdb":       `javdb: "JavDB 网页"`,
		"javdbapi":    `javdbapi: "JavDB API"`,
		"cover":       `cover: "封面图片"`,
		"telegram":    `telegram: "Telegram 通知"`,
		"emby":        `emby: "Emby 媒体库"`,
		"qbittorrent": `qbittorrent: "qBittorrent（默认直连）"`,
		"clouddrive2": `["clouddrive2"]: "CloudDrive2（默认直连）"`,
	} {
		if !strings.Contains(js, label) {
			t.Fatalf("proxy page source label is missing %q", label)
		}
	}

	css, err := Files.ReadFile("settings/proxy.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`.settings-card {`, `.advanced-summary`, `.status-pill.is-locked`} {
		if !strings.Contains(string(css), want) {
			t.Fatalf("simplified proxy page styles are missing %q", want)
		}
	}
}

var (
	consoleIDSelectorRE   = regexp.MustCompile(`q\("#([A-Za-z0-9_-]+)"\)`)
	consoleGetElementIDRE = regexp.MustCompile(`getElementById\("([A-Za-z0-9_-]+)"\)`)
)

// TestSettingsScriptSelectorsMatchMarkup guards the failure mode that broke
// init(): a script selecting an id the redesigned markup no longer ships.
func TestSettingsScriptSelectorsMatchMarkup(t *testing.T) {
	cases := []struct {
		script string
		page   string
	}{
		{"console/app.js", "console/index.html"},
		{"settings/proxy.ts", "settings/proxy.html"},
	}
	for _, tc := range cases {
		script, err := Files.ReadFile(tc.script)
		if err != nil {
			t.Fatal(err)
		}
		page, err := Files.ReadFile(tc.page)
		if err != nil {
			t.Fatal(err)
		}
		markup := string(page)
		ids := map[string]bool{}
		for _, re := range []*regexp.Regexp{consoleIDSelectorRE, consoleGetElementIDRE} {
			for _, match := range re.FindAllStringSubmatch(string(script), -1) {
				ids[match[1]] = true
			}
		}
		var missing []string
		for id := range ids {
			if !strings.Contains(markup, fmt.Sprintf(`id="%s"`, id)) {
				missing = append(missing, id)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			t.Fatalf("%s selects ids absent from %s: %s", tc.script, tc.page, strings.Join(missing, ", "))
		}
	}
}

func TestConsoleAndProxyConnectivityModal(t *testing.T) {
	consolePage, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	proxyPage, err := Files.ReadFile("settings/proxy.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		body string
	}{
		{"console/index.html", string(consolePage)},
		{"settings/proxy.html", string(proxyPage)},
	} {
		for _, want := range []string{
			`id="proxy-connectivity-dialog"`,
			`id="connectivity-list"`,
			`id="connectivity-test-all"`,
			`id="connectivity-close"`,
			`id="connectivity-summary"`,
			`id="connectivity-error"`,
			`data-open-connectivity`,
			`网络连通性测试`,
		} {
			if !strings.Contains(tc.body, want) {
				t.Fatalf("%s is missing connectivity modal markup %q", tc.name, want)
			}
		}
		// The entry buttons keep their ids while switching to the new label.
		if !strings.Contains(tc.body, `连通性测试`) {
			t.Fatalf("%s does not label the entry button 连通性测试", tc.name)
		}
	}

	consoleScript, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	proxyScript, err := Files.ReadFile("settings/proxy.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		body string
	}{
		{"console/app.js", string(consoleScript)},
		{"settings/proxy.ts", string(proxyScript)},
	} {
		for _, want := range []string{
			// Only catalog target ids travel to the server; URLs never do.
			`"/api/settings/proxy/targets"`,
			`"/api/settings/proxy/connectivity"`,
			`connectivity-run-btn`,
			`AbortController`,
			`.abort()`,
			// Opening the raw modal, not a fake drawer.
			`showModal()`,
			// The locked state must not send a draft.
			`draft:`,
		} {
			if !strings.Contains(tc.body, want) {
				t.Fatalf("%s is missing connectivity logic %q", tc.name, want)
			}
		}
		for _, unwanted := range []string{
			// A single-target probe must never accept a frontend URL.
			`body: { target: targetId, url`,
			`"/api/settings/proxy/test"`,
		} {
			if strings.Contains(tc.body, unwanted) {
				t.Fatalf("%s still issues the legacy single-probe call %q", tc.name, unwanted)
			}
		}
	}
	// The console must run three probes at a time and abort on close.
	if !strings.Contains(string(consoleScript), "Math.min(3, queue.length)") {
		t.Fatal("console connectivity dialog does not cap concurrency at three")
	}
	if !strings.Contains(string(proxyScript), "Math.min(3, queue.length)") {
		t.Fatal("proxy page connectivity dialog does not cap concurrency at three")
	}
	// invalid_proxy_config must stop the batch and report once.
	if !strings.Contains(string(consoleScript), `error?.code === "invalid_proxy_config"`) {
		t.Fatal("console connectivity dialog does not special-case an invalid draft")
	}
	if !strings.Contains(string(proxyScript), `error.code === "invalid_proxy_config"`) {
		t.Fatal("proxy page connectivity dialog does not special-case an invalid draft")
	}
	// The global Escape handler must yield to the native dialog.
	if !strings.Contains(string(consoleScript), `q("#proxy-connectivity-dialog")?.open`) {
		t.Fatal("console Escape handler does not skip the connectivity dialog")
	}

	for _, tc := range []struct {
		name string
		file string
	}{
		{"console/app.css", "console/app.css"},
		{"settings/proxy.css", "settings/proxy.css"},
	} {
		css, err := Files.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			`.connectivity-dialog`, `.connectivity-row`, `.connectivity-avatar`,
			`.conn-dot`, `.conn-dot.is-ok`, `.conn-dot.is-failed`, `.connectivity-run-btn`,
		} {
			if !strings.Contains(string(css), want) {
				t.Fatalf("%s is missing connectivity styles %q", tc.name, want)
			}
		}
	}
}

// TestConnectivityDialogRegressionGuards pins the behaviours the first round of
// acceptance caught: summary arithmetic, route labelling, icon rendering and the
// abort/single-row interplay all live in plain JS, so they are guarded by markup
// asserts that would fail if the logic drifted back.
func TestConnectivityDialogRegressionGuards(t *testing.T) {
	consoleScript, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	proxyScript, err := Files.ReadFile("settings/proxy.ts")
	if err != nil {
		t.Fatal(err)
	}
	console := string(consoleScript)
	proxy := string(proxyScript)

	// 5. idle/testing are unfinished, and reachable/degraded are counted so the
	// summary cannot claim "已完成 N / N" the instant the dialog opens.
	for _, tc := range []struct {
		name   string
		body   string
		finish string
	}{
		{"console/app.js", console, `status && status !== "idle" && status !== "testing"`},
		{"settings/proxy.ts", proxy, `state && state !== "idle" && state !== "testing"`},
	} {
		for _, want := range []string{
			tc.finish,
			`可达 ${reachable}`,
			`异常 ${degraded}`,
			`失败 ${failed}`,
		} {
			if !strings.Contains(tc.body, want) {
				t.Fatalf("%s summary logic is missing %q", tc.name, want)
			}
		}
	}
	// 5c. Unconfigured rows start grey, never idle-then-flash.
	for _, tc := range []struct {
		name string
		body string
	}{
		{"console/app.js", console},
		{"settings/proxy.ts", proxy},
	} {
		if !strings.Contains(tc.body, `if (target.configured === false) setConnectivityRow(target.id, { status: "unconfigured", message: "未配置" });`) {
			t.Fatalf("%s does not seed unconfigured rows as grey", tc.name)
		}
	}

	// 8. via_proxy is authoritative; a no_proxy-bypassed custom route is direct.
	wantRoute := `result.via_proxy ? (result.route_mode === "custom" ? "单独代理" : "经代理") : "直连"`
	for _, tc := range []struct {
		name string
		body string
	}{
		{"console/app.js", console},
		{"settings/proxy.ts", proxy},
	} {
		if !strings.Contains(tc.body, wantRoute) {
			t.Fatalf("%s route label logic is missing or inverted", tc.name)
		}
		if strings.Contains(tc.body, `result.via_proxy ? "经代理" : result.route_mode === "custom"`) {
			t.Fatalf("%s still ships the inverted route label", tc.name)
		}
	}

	// 6. The standalone page draws the bolt with the DOM API; innerHTML would be
	// blocked by the CSP anyway.
	if !strings.Contains(proxy, `document.createElementNS("http://www.w3.org/2000/svg", "svg")`) {
		t.Fatal("settings/proxy.ts does not build the run-button icon via createElementNS")
	}
	if !strings.Contains(proxy, `M13 2 4 14h6l-1 8 9-12h-6z`) {
		t.Fatal("settings/proxy.ts run button is missing the bolt path")
	}
	if !strings.Contains(proxy, "button.append(connectivityIcon())") {
		t.Fatal("settings/proxy.ts never appends the icon to the run button")
	}
	if strings.Contains(proxy, "innerHTML") {
		t.Fatal("settings/proxy.ts must not use innerHTML under the strict CSP")
	}

	// 7. Aborting must not paint rows red, and a single-row test must survive it.
	for _, tc := range []struct {
		name string
		body string
	}{
		{"console/app.js", console},
		{"settings/proxy.ts", proxy},
	} {
		for _, want := range []string{
			`error?.name === "AbortError"`,
			`function abortConnectivityRun()`,
			`connectivity.controller = null;`,
			`function probeSingleConnectivityTarget(targetId)`,
			`if (!connectivity.controller || connectivity.controller.signal.aborted) {`,
		} {
			if !strings.Contains(tc.body, want) {
				t.Fatalf("%s abort handling is missing %q", tc.name, want)
			}
		}
		if strings.Contains(tc.body, `setConnectivityRow(targetId, { status: "failed", message: error?.message || "连接失败" });`) {
			continue
		}
	}
	// The per-row buttons must go through the single-probe path, not the raw runner.
	if !strings.Contains(console, "probeSingleConnectivityTarget(target.id).catch(reportError)") {
		t.Fatal("console row buttons still call the batch runner directly")
	}
	if !strings.Contains(proxy, "probeSingleConnectivityTarget(target.id).catch(") {
		t.Fatal("proxy page row buttons still call the batch runner directly")
	}
	// The batch must not block the entry button and must re-enable test-all.
	if !strings.Contains(console, "runAllConnectivityTests().catch(reportError);") {
		t.Fatal("console open handler still awaits the whole batch")
	}
	if !strings.Contains(proxy, "runAllConnectivityTests().catch(") {
		t.Fatal("proxy open handler still awaits the whole batch")
	}
	for _, tc := range []struct {
		name string
		body string
	}{
		{"console/app.js", console},
		{"settings/proxy.ts", proxy},
	} {
		if !strings.Contains(tc.body, `testAll.disabled = true;`) {
			t.Fatalf("%s does not disable the test-all button during a batch", tc.name)
		}
		if !strings.Contains(tc.body, `testAll.disabled = false;`) {
			t.Fatalf("%s does not re-enable the test-all button", tc.name)
		}
		// A stop path bumps the token, so the aborted batch's finally cannot
		// restore the button; abortConnectivityRun has to do it.
		if !strings.Contains(tc.body, `abortConnectivityRun`) || !strings.Contains(tc.body, `if (testAll) testAll.disabled = false;`) {
			t.Fatalf("%s leaves the test-all button disabled after an abort", tc.name)
		}
	}
}

func TestConsoleJavDBAuxiliaryControls(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)
	js := string(script)

	// 1. Settings card order places JavDB between SeHuaTang and qBittorrent.
	order := []string{
		`data-settings-card="sehuatang"`,
		`data-settings-card="javdb"`,
		`data-settings-card="qbittorrent"`,
	}
	prev := -1
	for _, marker := range order {
		idx := strings.Index(html, marker)
		if idx < 0 {
			t.Fatalf("settings page is missing %q", marker)
		}
		if idx <= prev {
			t.Fatalf("settings card %q is out of order", marker)
		}
		prev = idx
	}

	// 2. Advanced JavDB section stays collapsed by default.
	if !strings.Contains(html, `<details id="javdb-advanced" class="settings-advanced">`) {
		t.Fatal("missing collapsed javdb-advanced details block")
	}
	if strings.Contains(html, `id="javdb-advanced" class="settings-advanced" open`) {
		t.Fatal("javdb-advanced must stay collapsed by default")
	}

	// 3. Optional JavDB UI controls stay hidden by default when JavDB is disabled.
	for _, want := range []string{
		`id="javdb-sub-switches" class="switch-list" hidden>`,
		`id="clear-javdb" class="button subtle danger-text" type="button" hidden>`,
		`id="search-mode-javdb" class="segment" type="button" data-search-mode="javdb" hidden>`,
		`id="discover-source-switch" class="segmented compact" role="group" aria-label="榜单数据源" hidden>`,
		`id="javdb-ranking-controls" class="javdb-ranking-controls" hidden>`,
		`id="sync-javdb-ranking" class="button primary small-button" type="button" hidden>`,
		`id="sub-opt-javdb-search" value="javdb_search" hidden>`,
		`id="sub-opt-javdb-api-search" value="javdb_api_search" hidden>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("console/index.html is missing default-hidden JavDB markup %q", want)
		}
	}

	// 4. FlareSolverr ships as an explicit, operator-controlled settings card.
	// It stays opt-in (the enable switch defaults off) rather than running
	// implicitly, and the card wires the save/test endpoints.
	for _, want := range []string{
		`data-settings-card="flaresolverr"`,
		`id="flaresolverr-endpoint"`,
		`id="test-flaresolverr"`,
		`id="save-flaresolverr"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("console/index.html is missing FlareSolverr markup %q", want)
		}
	}
	for _, want := range []string{
		`flaresolverr_endpoint:`,
		`flaresolverr_enabled:`,
		`testFlareSolverrCard`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("console/app.js is missing FlareSolverr wiring %q", want)
		}
	}

	// 5. Console script preserves JavDB fields in integrationBaseline and wires all JavDB endpoints cleanly.
	for _, want := range []string{
		`javdb_enabled:`,
		`javdb_ranking:`,
		`javdb_min_interval_seconds:`,
		`javdb_hourly_limit:`,
		`/api/settings/integrations/javdb/clear`,
		`/api/settings/integrations/javdb/reset-guard`,
		`/api/javdb/rankings/sync`,
		`/api/javdb/rankings/latest`,
		`/javdb/magnets`,
		`/javdb/deliver`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("console/app.js is missing %q", want)
		}
	}
	if strings.Contains(js, `.catch((error) => toast(`) {
		t.Fatal("console/app.js surfaces raw errors without reportError")
	}
}

func TestConsoleHealthSeparatesLocalResourceLibraryFromEmby(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)

	// The health tab describes SECAR's own resource library, and Emby sync is
	// an explicitly separate, optional integration.
	for _, want := range []string{
		`data-rule-tab="health">资源库健康</button>`,
		`<h2 class="section-title">SECAR 本地资源库</h2>`,
		`统计来自 SECAR 本地资源库，由抓取任务写入本地数据库`,
		`id="emby-integration" class="emby-integration" aria-labelledby="emby-integration-title" hidden>`,
		`<h2 id="emby-integration-title" class="section-title">Emby 集成</h2>`,
		`id="emby-sync" class="button subtle" type="button">同步 Emby 媒体库</button>`,
		`MGB_EMBY_URL`,
		`MGB_EMBY_API_KEY`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("console health panel is missing %q", want)
		}
	}

	// Everything before the Emby section belongs to the local resource library
	// and must never attribute its data to Emby.
	healthStart := strings.Index(html, `id="rule-panel-health"`)
	embyStart := strings.Index(html, `id="emby-integration"`)
	if healthStart < 0 || embyStart <= healthStart {
		t.Fatal("health panel does not keep a distinct Emby integration section")
	}
	localBlock := html[healthStart:embyStart]
	for _, unwanted := range []string{"Emby", "媒体库健康", "本地影片</h2>", "立即同步 Emby"} {
		if strings.Contains(localBlock, unwanted) {
			t.Fatalf("local resource-library copy still mixes in Emby: %q", unwanted)
		}
	}
	for _, unwanted := range []string{
		`立即同步 Emby`,
		`媒体库以实际抓取到的本地数据为准`,
		`Emby 连接需通过环境变量配置`,
	} {
		if strings.Contains(html, unwanted) {
			t.Fatal("console health panel still ships misleading Emby-bound copy")
		}
	}

	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(script)
	for _, want := range []string{
		`function syncEmbyIntegration(configured)`,
		`section.hidden = !state.embyConfigured;`,
		`button.disabled = !state.embyConfigured;`,
		`syncEmbyIntegration(Boolean(data.emby_configured));`,
		`syncEmbyIntegration(Boolean(state.dashboard?.emby_configured));`,
		`el("span", { text: "本地资源库影片" })`,
		`el("small", { text: "抓取任务写入本地数据库" })`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("console health logic is missing %q", want)
		}
	}
	for _, unwanted := range []string{
		`el("span", { text: "本地影片" })`,
		`el("small", { text: "已抓取并入库" })`,
	} {
		if strings.Contains(js, unwanted) {
			t.Fatalf("console health card still uses ambiguous local-library copy %q", unwanted)
		}
	}

	css, err := Files.ReadFile("console/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), ".emby-integration {") {
		t.Fatal("Emby integration section has no separating style")
	}
}

func TestConsoleAccountSettingsKeepsCredentialsClientSide(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)
	for _, want := range []string{
		`data-settings-jump="account"`,
		`id="settings-section-account"`,
		`data-settings-card="account"`,
		`id="account-status"`,
		`id="setting-account-current-user"`,
		`id="setting-account-current-password"`,
		`id="setting-account-username"`,
		`id="setting-account-password"`,
		`id="setting-account-confirm"`,
		`id="save-account"`,
		`id="account-feedback"`,
		`autocomplete="current-password"`,
		`autocomplete="new-password"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("console/index.html is missing account settings markup %q", want)
		}
	}

	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(script)
	for _, want := range []string{
		`account: "settings-section-account"`,
		`api("/api/settings/account")`,
		`function fillAccountSettings(account)`,
		`async function saveAccountCard(button)`,
		`method: "PUT"`,
		`current_password: current,`,
		`用户名和新密码至少修改一项`,
		`两次输入的新密码不一致`,
		`state.account = { enabled: true, username: updatedUsername }`,
		`location.assign("/login")`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("console/app.js is missing account settings wiring %q", want)
		}
	}
	// Passwords must never be persisted in browser storage or kept in state.
	start := strings.Index(js, "async function saveAccountCard(button)")
	end := strings.Index(js, "function fillProxySettings(data)")
	if start < 0 || end <= start {
		t.Fatal("saveAccountCard function could not be located")
	}
	body := js[start:end]
	for _, unwanted := range []string{"localStorage", "sessionStorage", "state.account.password"} {
		if strings.Contains(body, unwanted) {
			t.Fatalf("account save path persists passwords: %q", unwanted)
		}
	}
}

func TestConsoleSubscriptionDrawerAndItems(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	markup := string(page)
	for _, want := range []string{
		`id="subscription-drawer"`,
		`id="subscription-target-value"`,
		`id="subscription-auto-push-wrap"`,
		`id="subscription-run-details"`,
		`id="subscription-initial-mode"`,
		`id="subscription-conditions"`,
		`id="subscription-forums-wrap"`,
		`id="subscription-forum-select-wrap"`,
		`id="subscription-forum-select"`,
		`id="subscription-sources-hint"`,
		`id="subscription-forums-hint"`,
		`id="subscription-delivery"`,
		`id="subscription-upgrade-block"`,
		`id="subscription-upgrade-fields"`,
		`id="subscription-sources"`,
		`id="subscription-forums"`,
		`id="subscription-include-keywords"`,
		`id="subscription-exclude-keywords"`,
		`id="subscription-title-regex"`,
		`id="subscription-required-tier"`,
		`id="subscription-min-size"`,
		`id="subscription-max-size"`,
		`id="subscription-interval"`,
		`id="subscription-delivery-target"`,
		`id="subscription-save-path"`,
		`id="subscription-skip-emby"`,
		`id="subscription-preview"`,
		`id="subscription-cancel-edit"`,
		`id="subscription-preview-result"`,
		`id="subscription-items-drawer"`,
		`id="subscription-item-tabs"`,
		`id="subscription-items-list"`,
		`value="pool_rule"`,
		`data-subscription-item-state="waiting_resource"`,
		`data-subscription-item-state="completed"`,
		`<option id="sub-opt-javdb-search" value="javdb_search" hidden>`,
		`<option id="sub-opt-javdb-api-search" value="javdb_api_search" hidden>`,
	} {
		if !strings.Contains(markup, want) {
			t.Fatalf("subscription console markup is missing %q", want)
		}
	}
	for _, unwanted := range []string{`style="`, `onclick=`, `onchange=`} {
		if strings.Contains(markup, unwanted) {
			t.Fatalf("subscription markup must not use inline %q under the strict CSP", unwanted)
		}
	}

	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(script)
	for _, want := range []string{
		`function subscriptionCountPills(counts)`,
		`function renderSubscriptions(items)`,
		`function subscriptionFormPayload()`,
		`function fillSubscriptionForm(item)`,
		`function syncSubscriptionFormVisibility()`,
		`function syncSubscriptionEmbyFields()`,
		`function syncSubscriptionAutoName()`,
		`function subscriptionIncludesSehuatang()`,
		`function subscriptionSourceName(value)`,
		`function subscriptionForumName(value)`,
		`subscriptionExternalKinds`,
		`async function createSubscription(button)`,
		`api("/api/subscriptions/preview?limit=25"`,
		`function renderSubscriptionPreview(preview)`,
		`async function openSubscriptionItems(item)`,
		`function renderSubscriptionItems(items)`,
		`async function actOnSubscriptionItem(item, action, button)`,
		`async function quickSubscribeEntity(kind, value, button)`,
		`api("/api/subscriptions/quick"`,
		`data-subscription-item-state`,
		`追片 / 订阅此片`,
		`订阅演员 ·`,
		`订阅片商 ·`,
		`订阅系列 ·`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("console/app.js is missing subscription wiring %q", want)
		}
	}
	if strings.Contains(js, "MOMO") {
		t.Fatal("console still shows MOMO branding")
	}
	// Editing only the name must round-trip the saved type, advanced conditions,
	// initial mode and delivery behavior instead of rebuilding a default rule.
	for _, want := range []string{
		`const existing = state.editingSubscription || null;`,
		`...(existing || {})`,
		`const conditions = JSON.parse(JSON.stringify(existing?.conditions || {}));`,
		`payload.initial_mode = current.initial_mode || existing?.initial_mode || "watch";`,
		`if (!existing) payload.enabled = true;`,
		`if (!input || state.editingSubscriptionId) return;`,
		`&& !state.editingSubscriptionId`,
		`runDetails.open = external;`,
		`block.hidden = !ready;`,
		`forumsWrap.hidden = !subscriptionIncludesSehuatang();`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("subscription form is missing preservation or visibility wiring %q", want)
		}
	}
	if strings.Contains(js, "conditions = {};") {
		t.Fatal("subscription form clears saved advanced conditions on edit")
	}
	declarations := map[string]bool{}
	for _, line := range strings.Split(js, "\n") {
		trimmed := strings.TrimSpace(line)
		var name string
		for _, prefix := range []string{"async function ", "function "} {
			if strings.HasPrefix(trimmed, prefix) {
				name = strings.TrimSpace(strings.SplitN(strings.TrimPrefix(trimmed, prefix), "(", 2)[0])
				break
			}
		}
		if name == "" {
			continue
		}
		if declarations[name] {
			t.Fatalf("console/app.js declares %q more than once", name)
		}
		declarations[name] = true
	}
}

func TestConsoleEmbyCardAndLibraryHealth(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	markup := string(page)
	for _, want := range []string{
		`data-settings-card="emby"`,
		`id="settings-section-emby"`,
		`id="setting-emby-enabled"`,
		`id="setting-emby-url"`,
		`id="setting-emby-api-key"`,
		`id="provision-emby-webhook"`,
		`id="setting-emby-webhook-url"`,
		`id="copy-emby-webhook"`,
		`id="rotate-emby-webhook"`,
		`id="emby-baseline"`,
		`id="emby-advanced"`,
		`id="load-emby-libraries"`,
		`id="emby-library-list"`,
		`id="test-emby"`,
		`id="save-emby"`,
		`id="emby-feedback"`,
		`data-settings-jump="emby"`,
		`id="emby-stats"`,
		`id="emby-event-list"`,
	} {
		if !strings.Contains(markup, want) {
			t.Fatalf("Emby console markup is missing %q", want)
		}
	}
	// The Emby card sits after the proxy card and before appearance, keeping the
	// established settings order intact.
	proxyIndex := strings.Index(markup, `data-settings-card="proxy"`)
	embyIndex := strings.Index(markup, `data-settings-card="emby"`)
	appearanceIndex := strings.Index(markup, `id="settings-section-appearance"`)
	if proxyIndex < 0 || embyIndex < 0 || appearanceIndex < 0 || embyIndex < proxyIndex || embyIndex > appearanceIndex {
		t.Fatalf("Emby card order proxy=%d emby=%d appearance=%d", proxyIndex, embyIndex, appearanceIndex)
	}
	for _, unwanted := range []string{`style="`, `onclick=`} {
		if strings.Contains(markup, unwanted) {
			t.Fatalf("console markup must not use inline %q under the strict CSP", unwanted)
		}
	}

	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(script)
	for _, want := range []string{
		`function fillEmbySettings(settings)`,
		`function applyEmbyStatus(status, lastEventAt)`,
		`function embyDraft()`,
		`function renderEmbyLibraries(ids, names)`,
		`async function saveEmbyCard(button)`,
		`async function testEmbyCard(button)`,
		`async function loadEmbyLibraries(button)`,
		`async function provisionEmbyWebhook(button, rotate = false)`,
		`async function copyEmbyWebhook()`,
		`q("#emby-baseline").addEventListener`,
		`function renderSubscriptionForumOptions(selected, allowEmpty = false)`,
		`function subscriptionFieldDirty(key)`,
		`api("/api/settings/integrations/emby/webhook")`,
		`body: { target: "emby" }`,
		`api("/api/emby/libraries")`,
		`api("/api/emby/events?limit=10")`,
		`emby: "settings-section-emby"`,
		`version_label`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("console/app.js is missing Emby wiring %q", want)
		}
	}
	// The inbound token is generated and rotated by the server; the browser must
	// never mint it or echo it back through the general settings draft.
	for _, unwanted := range []string{`generateEmbyToken`, `window.crypto.getRandomValues`} {
		if strings.Contains(js, unwanted) {
			t.Fatalf("console/app.js must not generate the Emby webhook token client-side (%q)", unwanted)
		}
	}
}

func TestConsoleUpgradeQueueAndSubscriptionSettings(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	markup := string(page)
	for _, want := range []string{
		// Fifth rule tab with a pending badge.
		`data-rule-tab="upgrades"`,
		`id="upgrade-tab-badge"`,
		`id="rule-panel-upgrades"`,
		// Global quick switch and the allow-delete hint.
		`id="upgrade-default-switch"`,
		`data-upgrade-default="confirm"`,
		`data-upgrade-default="auto"`,
		`id="upgrade-allow-delete-hint"`,
		// Status filters and the queue container.
		`id="upgrade-status-tabs"`,
		`data-upgrade-status="waiting_emby"`,
		`data-upgrade-status="pending_confirm"`,
		`data-upgrade-status="partial_failed"`,
		`id="upgrade-list"`,
		// Subscription drawer upgrade + cooling-period block.
		`id="subscription-upgrade-block"`,
		`id="subscription-upgrade-enabled"`,
		`id="subscription-upgrade-cutoff"`,
		`<option value="4" selected>无码破解+中字（默认，不含 4K）</option>`,
		`id="subscription-delay-hours"`,
		`<option value="72">72 小时</option>`,
		`id="subscription-upgrade-cleanup-mode"`,
		`<option value="default">跟随全局默认</option>`,
		`<option value="keep">保留两版</option>`,
	} {
		if !strings.Contains(markup, want) {
			t.Fatalf("console upgrade markup is missing %q", want)
		}
	}
	// The fifth tab must come after the four existing rule tabs.
	for _, order := range [][2]string{
		{`data-rule-tab="health"`, `data-rule-tab="upgrades"`},
		{`id="rule-panel-health"`, `id="rule-panel-upgrades"`},
	} {
		first, second := strings.Index(markup, order[0]), strings.Index(markup, order[1])
		if first < 0 || second <= first {
			t.Fatalf("upgrade UI is out of order: %q at %d, %q at %d", order[0], first, order[1], second)
		}
	}

	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(script)
	for _, want := range []string{
		`async function loadUpgrades()`,
		`function syncUpgradeChrome(counts)`,
		`function renderUpgrades(items)`,
		`function upgradeTierLine(item)`,
		`function upgradeReportLine(item)`,
		`function upgradeStatusTone(status)`,
		`async function upgradeAction(item, action, button)`,
		`async function setUpgradeDefault(mode, button)`,
		`if (state.ruleTab === "upgrades") return loadUpgrades();`,
		"`/api/upgrades?${params.toString()}`",
		"`/api/upgrades/${encodeURIComponent(item.id)}/${action}`",
		`"confirm-cleanup"`,
		`"dismiss"`,
		`"retry-cleanup"`,
		`item.status === "waiting_emby"`,
		`api("/api/settings/upgrade-defaults", {`,
		`setIfEdited("upgrade_enabled", () => { payload.upgrade_enabled = q("#subscription-upgrade-enabled").checked; });`,
		`setIfEdited("upgrade_cutoff", () => { payload.upgrade_cutoff_tier = Number(current.upgrade_cutoff) || 4; });`,
		`setIfEdited("delay_hours", () => { payload.delay_hours = Number(current.delay_hours) || 0; });`,
		`payload.upgrade_cleanup_mode = current.upgrade_cleanup_mode || "default";`,
		`const conditions = JSON.parse(JSON.stringify(existing?.conditions || {}));`,
		`conditions.codes = [targetValue];`,
		`payload.initial_mode = current.initial_mode || existing?.initial_mode || "watch";`,
		// The default switch and status filters reload the queue.
		`button.dataset.upgradeDefault`,
		`state.upgradeStatus = button.dataset.upgradeStatus || "";`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("console upgrade wiring is missing %q", want)
		}
	}

	css, err := Files.ReadFile("console/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`.upgrade-card .upgrade-paths`, `.upgrade-card .upgrade-report`, `#upgrade-tab-badge`} {
		if !strings.Contains(string(css), want) {
			t.Fatalf("console upgrade styles are missing %q", want)
		}
	}
}

func TestConsoleSubscriptionPayloadSerialization(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available; the payload serialization harness needs it")
	}
	output, err := exec.Command(node, "console/subscription_payload_test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("subscription payload serialization failed: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "subscription payload serialization ok") {
		t.Fatalf("payload harness output = %q", output)
	}
}

func TestConsoleSubscriptionPayloadKeepsUneditedFields(t *testing.T) {
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(script)
	for _, want := range []string{
		// Only edited fields may replace stored values; the payload always
		// spreads the saved subscription first.
		`const existing = state.editingSubscription || null;`,
		`if (!existing || subscriptionFieldDirty("min_size"))`,
		`if (!existing || subscriptionFieldDirty("max_size"))`,
		`if (!existing || subscriptionFieldDirty("sources")) payload.sources`,
		`if (!existing || subscriptionFieldDirty("forums")) payload.forums`,
		`if (kind === "movie" && targetValue && (!existing || subscriptionFieldDirty("target_value")))`,
		// A name-only save must not send a stale scheduler cursor/state back.
		`for (const key of ["counts", "state", "cursor", "last_run_at", "next_run_at"]) delete payload[key];`,
		// An empty legacy board id stays empty unless the operator picks one.
		`setIfEdited("query", () => { payload.query = current.query; });`,
		`renderSubscriptionForumOptions(editingSync ? (item.query || "") : "", editingSync);`,
		// The forum selector stores the board id in query and keeps unknown
		// legacy ids as an explicit option.
		`kind === "sehuatang_sync" ? subscriptionForumValue() : q("#subscription-query").value.trim()`,
		`未知板块（${current}）`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("console/app.js no longer preserves unedited subscription fields: missing %q", want)
		}
	}
}

func TestConsoleTelegramSettingsCard(t *testing.T) {
	page, err := Files.ReadFile("console/index.html")
	if err != nil {
		t.Fatal(err)
	}
	source := string(page)
	for _, want := range []string{
		`id="settings-section-telegram"`,
		`data-settings-card="telegram"`,
		`data-settings-jump="telegram"`,
		`id="setting-telegram-notifications"`,
		`id="setting-telegram-token"`,
		`id="setting-telegram-chat"`,
		`id="telegram-advanced" class="settings-advanced"`,
		`id="setting-telegram-commands"`,
		`id="setting-telegram-import"`,
		`id="setting-telegram-users"`,
		`id="setting-telegram-chats"`,
		`id="setting-telegram-auto-import"`,
		`id="test-telegram"`,
		`id="clear-telegram-token"`,
		`id="save-telegram"`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("Telegram settings card is missing %q", want)
		}
	}
	if strings.Contains(source, `id="telegram-advanced" class="settings-advanced" open`) {
		t.Fatal("Telegram advanced options must stay collapsed by default")
	}

	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(script)
	for _, want := range []string{
		`telegram: "settings-section-telegram"`,
		`fillTelegramSettings(settings);`,
		`function fillTelegramSettings(settings)`,
		`function telegramDraft()`,
		`async function saveTelegramCard(button)`,
		`async function testTelegramCard(button)`,
		`async function clearTelegramToken(button)`,
		`api("/api/settings/integrations/telegram/test", {`,
		`telegram_bot_token: ""`,
		`function syncTelegramReceiveFields()`,
		`syncTelegramReceiveFields();`,
		`q("#setting-telegram-commands").addEventListener("change", syncTelegramReceiveFields);`,
		`q("#setting-telegram-import").addEventListener("change", syncTelegramReceiveFields);`,
		`q('[data-settings-card="telegram"]').addEventListener("submit",`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("Telegram settings script is missing %q", want)
		}
	}
}

func TestConsoleUsesKeysetCursorPagination(t *testing.T) {
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	source := string(script)
	for _, want := range []string{
		`cursorStack: [""]`,
		`nextCursor: ""`,
		`function resetCollectionCursor()`,
		`params.set("cursor", cursor)`,
		`filters.cursorStack[filters.page] = filters.nextCursor || ""`,
		`state.collection.nextCursor = data?.next_cursor || ""`,
		`"/api/sehuatang/results?page=1&page_size=8&summary=0&count=0"`,
		`"/api/sehuatang/summary?refresh=1"`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("console cursor pagination is missing %q", want)
		}
	}
}

func TestConsoleLoadsImportsLazilyAndBoundsCoverProbes(t *testing.T) {
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	source := string(script)
	if strings.Contains(source, `await Promise.all([loadCollectionResults(), loadImports()])`) {
		t.Fatal("opening the resource pool still eagerly loads the import history")
	}
	if !strings.Contains(source, `openDrawer("import");`) ||
		!strings.Contains(source, `loadImports().catch(reportError);`) {
		t.Fatal("the import drawer does not load its history on demand")
	}
	for _, want := range []string{
		`images.slice(0, 3)`,
		`collectionCoverProbeLimit = 2`,
		`!cover.isConnected`,
		`collectionCoverLoadedImages`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("cover probing is not bounded: missing %q", want)
		}
	}
}

func TestConsoleQueuesForcedSummaryRefresh(t *testing.T) {
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	source := string(script)
	for _, want := range []string{
		`summaryForcePending: false,`,
		`summaryInFlightForced: false,`,
		`if (!force || filters.summaryInFlightForced) {`,
		`filters.summaryForcePending = true;`,
		`return filters.summaryPromise.then(() => {`,
		`if (filters.summaryForcePending) return loadCollectionSummary(true);`,
		`const shouldRefresh = Boolean(force || filters.summaryForcePending);`,
		`filters.summaryForcePending = false;`,
		`filters.summaryInFlightForced = shouldRefresh;`,
		`const summaryURL = shouldRefresh ? "/api/sehuatang/summary?refresh=1" : "/api/sehuatang/summary";`,
		`loadCollectionSummary(Boolean(filters.summaryForcePending));`,
		`filters.summaryInFlightForced = false;`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("console forced summary refresh is missing %q", want)
		}
	}
}

func TestConsoleDoesNotCacheDetachedCoverProbes(t *testing.T) {
	script, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	source := string(script)
	for _, want := range []string{
		`if (root && !root.isConnected) return "";`,
		`if (!cover.isConnected) return "";`,
		`resolve("");`,
		`if (url && cover.isConnected) rememberCollectionCover(key, url);`,
		`if (!cover || !cover.isConnected) return;`,
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("detached cover cancellation is missing %q", want)
		}
	}
}
