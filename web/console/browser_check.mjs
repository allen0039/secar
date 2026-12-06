// Browser check for the real console assets. The server below serves the
// checked-in index.html/app.js/app.css (and the production CSP) and mocks only
// the HTTP API with synthetic data. It is deliberately not a DOM/CSS string
// test: every assertion waits for the browser to fetch, decode and paint an
// image, which is what the cover flow actually promises.
import { chromium } from "playwright";
import assert from "node:assert/strict";
import http from "node:http";
import { mkdir, readFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const consoleDir = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(consoleDir, "..", "..");
const evidenceDir = path.join(consoleDir, ".browser-evidence");
// Use the exact production header rather than a copy, so the check fails if the
// served directive stops allowing the object URLs this flow relies on.
const routerSource = await readFile(path.join(repoRoot, "internal", "api", "router.go"), "utf8");
const cspMatch = routerSource.match(/Set\("Content-Security-Policy", "([^"]+)"\)/);
if (!cspMatch) throw new Error("could not read the production console CSP from internal/api/router.go");
const CSP = cspMatch[1];
assert.ok(
  CSP.includes("img-src 'self' data: https: blob:"),
  `production CSP does not allow the blob cover previews this flow uses: ${CSP}`,
);

// A complete 1x1 PNG. Small is enough: the browser only has to decode it.
const GOOD_PNG = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==",
  "base64",
);
// A complete header followed by a cut-off body. This is the exact shape that
// used to pass a dimension-header check and then paint nothing.
const TRUNCATED_PNG = Buffer.concat([GOOD_PNG.subarray(0, 33), Buffer.from([0x00])]);

const longDescription = (
  "这是一段用于验证长描述布局的合成文本。封面与描述来自浏览器检查脚本的合成 API 数据，" +
  "不包含任何生产内容。长文本需要正确换行、折叠和展开，并且不能把封面挤出卡片或详情页。" +
  "The detail layout must keep the poster aligned while this description grows over many lines. "
).repeat(12);
const shortDescription = "短描述：仅用于验证短文本时详情页仍能正确显示封面。";

function movie(id, code, title, description) {
  return {
    id,
    normalized_code: code,
    title,
    description,
    release_date: "2026-01-01",
    maker: "Synthetic Studio",
    publisher: "",
    series: "",
    rating: 4.6,
    rating_count: 128,
    cover_url: "",
    tags: ["synthetic", "cover-check"],
    performers: [{ name: "Synthetic Actor" }],
  };
}

const movieLong = movie("browser-long", "LONG-001", "长描述测试影片", longDescription);
const movieShort = movie("browser-short", "SHORT-001", "短描述测试影片", shortDescription);

function coverView(target) {
  const good = `/api/movies/${target.id}/cover?candidate=good&v=1`;
  const bad = `/api/movies/${target.id}/cover?candidate=bad&v=1`;
  const alt = `/api/movies/${target.id}/cover?candidate=alt&v=1`;
  const short = target.id === movieShort.id;
  return {
    movie_id: target.id,
    version: 1,
    selection: "auto",
    manual: false,
    saved_candidate_id: "good",
    saved_source: "avfan",
    saved_source_label: "AVFan",
    display_source: "avfan",
    display_source_label: "AVFan",
    display_status: "unknown",
    display_url: `/api/movies/${target.id}/cover?v=1`,
    candidates: [
      {
        id: "good",
        source: "avfan",
        source_label: "AVFan",
        status: "unknown",
        thumbnail_url: good,
        original_url: good,
        current: !short,
        selected: true,
      },
      {
        id: "bad",
        source: "import",
        source_label: "导入",
        status: "failed",
        thumbnail_url: bad,
        original_url: bad,
        current: false,
        selected: false,
      },
      ...(short
        ? [{
            id: "alt",
            source: "avfan",
            source_label: "AVFan",
            status: "unknown",
            thumbnail_url: alt,
            original_url: alt,
            current: true,
            selected: false,
          }]
        : []),
    ],
  };
}

const dashboard = {
  csrf_token: "browser-check-csrf",
  version: "browser-check",
  counts: { movies: 2, resources: 0, delivery_jobs: 0, content_posts: 0 },
  integrations: {},
  emby_configured: false,
  ranking: {
    entries: [
      { rank: 1, movie: movieLong },
      { rank: 2, movie: movieShort },
    ],
  },
  tasks: [],
  deliveries: [],
};

const staticFiles = new Map([
  ["/", ["index.html", "text/html; charset=utf-8"]],
  ["/index.html", ["index.html", "text/html; charset=utf-8"]],
  ["/console/index.html", ["index.html", "text/html; charset=utf-8"]],
  ["/console/app.js", ["app.js", "text/javascript; charset=utf-8"]],
  ["/console/app.css", ["app.css", "text/css; charset=utf-8"]],
  ["/console/theme.js", ["theme.js", "text/javascript; charset=utf-8"]],
]);

const server = http.createServer(async (request, response) => {
  const pathname = new URL(request.url, "http://127.0.0.1").pathname;
  if (pathname === "/favicon.ico") {
    response.writeHead(204);
    response.end();
    return;
  }
  const entry = staticFiles.get(pathname);
  if (!entry) {
    response.writeHead(404);
    response.end("not found");
    return;
  }
  try {
    const body = await readFile(path.join(consoleDir, entry[0]));
    response.writeHead(200, {
      "Content-Type": entry[1],
      "Content-Length": String(body.length),
      "Content-Security-Policy": CSP,
      "X-Content-Type-Options": "nosniff",
    });
    response.end(body);
  } catch (error) {
    response.writeHead(500);
    response.end(String(error));
  }
});

await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
const base = `http://127.0.0.1:${server.address().port}`;

const browsers = [];
const consoleErrors = [];
const coverRequests = [];
let expectedCoverFailures = 0;
let selectPosts = 0;
let selectedCandidate = "";
let truncatedImageServed = false;

function json(route, value, status = 200) {
  return route.fulfill({
    status,
    headers: { "Content-Type": "application/json; charset=utf-8" },
    body: JSON.stringify(value),
  });
}

function image(route, body, headers = {}) {
  return route.fulfill({
    status: 200,
    headers: { "Content-Type": "image/png", ...headers },
    body,
  });
}

async function routeApi(page, route) {
  const request = route.request();
  const url = new URL(request.url());
  const pathname = url.pathname;
  if (pathname === "/healthz") {
    return json(route, { status: "ok", version: "browser-check", database: "ok", migration: "28" });
  }
  if (!pathname.startsWith("/api/")) return route.continue();

  if (pathname === "/api/dashboard") return json(route, dashboard);
  if (pathname === "/api/tasks") return json(route, { tasks: [] });
  if (pathname === "/api/movies/covers") {
    const ids = String(url.searchParams.get("ids") || "").split(",").filter(Boolean);
    const covers = {};
    for (const id of ids) {
      // The short movie's card opts into the list fallback: its first choice is
      // gone, so the list endpoint may serve another candidate. The long movie
      // keeps an exact first choice.
      const first = id === movieShort.id ? "broken" : "good";
      covers[id] = {
        movie_id: id,
        candidate_id: first,
        source: "avfan",
        source_label: "AVFan",
        status: "unknown",
        version: 1,
        url: `/api/movies/${id}/cover?candidate=${first}&fallback=1&v=1`,
        fallbacks: [`/api/movies/${id}/cover?candidate=bad&fallback=1&v=1`],
      };
    }
    return json(route, { covers });
  }
  const coverMatch = pathname.match(/^\/api\/movies\/([^/]+)\/cover$/);
  if (coverMatch) {
    const movieID = coverMatch[1];
    const candidate = url.searchParams.get("candidate") || "";
    const allowFallback = url.searchParams.get("fallback") === "1";
    coverRequests.push({ candidate, allowFallback });
    if (candidate === "bad") {
      if (allowFallback) {
        return image(route, GOOD_PNG, {
          "X-Cover-Source": "avfan",
          "X-Cover-Candidate": "good",
          "X-Cover-Fallback": "1",
        });
      }
      // The real API rejects an exact failed candidate instead of substituting
      // another image, so the panel's <img> must see an error here too.
      return route.fulfill({
        status: 502,
        headers: { "Content-Type": "application/json; charset=utf-8" },
        body: JSON.stringify({ error: "cover_fetch_failed" }),
      });
    }
    if (candidate === "good") {
      return image(route, GOOD_PNG, {
        "X-Cover-Source": "avfan",
        "X-Cover-Candidate": "good",
        "X-Cover-Fallback": "0",
      });
    }
    if (candidate === "alt") {
      return image(route, GOOD_PNG, {
        "X-Cover-Source": "avfan",
        "X-Cover-Candidate": "alt",
        "X-Cover-Fallback": "1",
      });
    }
    if (candidate === "broken" && allowFallback) {
      return image(route, GOOD_PNG, {
        "X-Cover-Source": "avfan",
        "X-Cover-Candidate": "good",
        "X-Cover-Fallback": "1",
      });
    }
    if (candidate === "broken") {
      return image(route, TRUNCATED_PNG, {
        "X-Cover-Source": "avfan",
        "X-Cover-Candidate": "broken",
        "X-Cover-Fallback": "0",
      });
    }
    if (movieID === movieShort.id) {
      // The saved candidate is "good" while the automatic choice landed on the
      // same-source candidate "alt": the console must say the displayed and
      // saved choices differ even though both labels are AVFan.
      return image(route, GOOD_PNG, {
        "X-Cover-Source": "avfan",
        "X-Cover-Candidate": "alt",
        "X-Cover-Fallback": "1",
      });
    }
    // The server's automatic choice produces a truncated body. The console must
    // not mark it loaded and must walk the remaining candidates.
    truncatedImageServed = true;
    return image(route, TRUNCATED_PNG, {
      "X-Cover-Source": "avfan",
      "X-Cover-Candidate": "broken",
      "X-Cover-Fallback": "0",
    });
  }
  const resourcesMatch = pathname.match(/^\/api\/movies\/([^/]+)\/resources$/);
  if (resourcesMatch) {
    const target = resourcesMatch[1] === movieShort.id ? movieShort : movieLong;
    return json(route, { movie: target, resources: [], emby_in_library: false });
  }
  if (/^\/api\/movies\/[^/]+\/emby$/.test(pathname)) return json(route, { items: [] });
  const candidatesMatch = pathname.match(/^\/api\/movies\/([^/]+)\/cover\/candidates$/);
  if (candidatesMatch) {
    return json(route, coverView(candidatesMatch[1] === movieShort.id ? movieShort : movieLong));
  }
  if (/^\/api\/movies\/[^/]+\/cover\/select$/.test(pathname) && request.method() === "POST") {
    selectPosts += 1;
    try {
      selectedCandidate = JSON.parse(request.postData() || "{}").candidate_id || "";
    } catch {
      selectedCandidate = "";
    }
    return json(route, coverView(movieLong));
  }
  if (/^\/api\/movies\/[^/]+\/view$/.test(pathname)) return json(route, { ok: true });
  return json(route, {});
}

async function openPage(width, height) {
  const browser = await chromium.launch();
  browsers.push(browser);
  const page = await browser.newPage({ viewport: { width, height } });
  page.on("console", (message) => {
    if (message.type() !== "error") return;
    const text = message.text();
    // The bad candidate's exact request is supposed to fail; Chromium logs the
    // 502 as a resource error. Count it rather than treating the deliberate
    // rejection as a console error, and still fail on every other message.
    if (/Failed to load resource: the server responded with a status of 502/.test(text)) {
      expectedCoverFailures += 1;
      return;
    }
    consoleErrors.push(text);
  });
  page.on("pageerror", (error) => consoleErrors.push(error.message));
  await page.route("**/*", (route) => routeApi(page, route));
  return page;
}

// waitFor polls a page predicate from Node. page.waitForFunction compiles its
// predicate with eval inside the page, which the production script-src 'self'
// CSP refuses intermittently; page.evaluate uses Runtime.callFunctionOn instead
// and is safe under the real header.
async function waitFor(page, predicate, description, timeout = 15000) {
  const deadline = Date.now() + timeout;
  for (;;) {
    if (await page.evaluate(predicate)) return;
    if (Date.now() >= deadline) throw new Error(`timed out waiting for ${description}`);
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
}

async function waitForCards(page) {
  await page.goto(`${base}/#home`, { waitUntil: "load" });
  await page.waitForSelector(".movie-card", { timeout: 15000 });
  await waitFor(
    page,
    () => document.querySelectorAll(".movie-card .cover.is-loaded img").length === 2,
    "both card covers to load",
  );
}

async function assertCardCoverGeometry(page) {
  const boxes = await page.locator(".movie-card .movie-poster").evaluateAll((covers) =>
    covers.map((cover) => {
      const coverBox = cover.getBoundingClientRect();
      const cardBox = cover.closest(".movie-card").getBoundingClientRect();
      return { coverWidth: coverBox.width, coverHeight: coverBox.height, cardWidth: cardBox.width };
    }),
  );
  assert.ok(boxes.length > 0, "movie cards did not render cover frames");
  for (const box of boxes) {
    const ratio = box.coverWidth / box.coverHeight;
    assert.ok(
      Math.abs(ratio - 16 / 10) < 0.02,
      `movie card cover ratio is ${ratio.toFixed(3)}, expected 1.6`,
    );
    assert.ok(
      box.cardWidth - box.coverWidth <= 2.5,
      `movie card cover is inset by ${(box.cardWidth - box.coverWidth).toFixed(1)}px instead of full-bleed`,
    );
  }
}

async function openDetail(page, code) {
  await page.locator(".movie-card", { hasText: code }).locator(".movie-title").click();
  await page.waitForSelector("#movie-dialog:not([hidden]) .detail-cover.is-loaded img", { timeout: 15000 });
}

async function assertOriginalConsistency(page) {
  const state = await page.evaluate(() => {
    const button = document.querySelector(".detail-poster-open");
    const shown = document.querySelector(".detail-cover img");
    return {
      original: button?.dataset.originalUrl || "",
      src: shown?.getAttribute("src") || "",
      disabled: Boolean(button?.disabled),
    };
  });
  assert.equal(state.disabled, false, "original button stayed disabled after a successful load");
  assert.ok(state.original.startsWith("blob:"), `original URL is not an object URL: ${state.original}`);
  assert.equal(state.original, state.src, "original URL and displayed cover diverged");
  return state.original;
}

async function checkDesktop() {
  const page = await openPage(1280, 900);
  await waitForCards(page);
  assert.equal(await page.locator(".movie-card").count(), 2, "expected two synthetic cards");
  await assertCardCoverGeometry(page);

  await openDetail(page, "LONG-001");
  const original = await assertOriginalConsistency(page);
  assert.ok(truncatedImageServed, "the automatic cover response was not the truncated fixture");
  const description = await page.locator("#movie-detail .detail-description").innerText();
  assert.ok(description.length > 500, "long description was not rendered in full");
  await waitFor(
    page,
    () => {
      const toggle = document.querySelector("#movie-detail .detail-description-toggle");
      return Boolean(toggle && !toggle.hidden);
    },
    "the long-description toggle",
    5000,
  );
  assert.ok(
    await page.locator("#movie-detail .detail-description-toggle").isVisible(),
    "long description did not expose its expand control",
  );

  // The original preview must display the same bytes under the production CSP.
  await page.locator(".detail-poster-open").click();
  await waitFor(
    page,
    () => {
      const image = document.querySelector("#image-preview-frame img");
      return Boolean(image && image.complete && image.naturalWidth > 0);
    },
    "the original preview image",
  );
  const previewSrc = await page.evaluate(() => document.querySelector("#image-preview-frame img")?.getAttribute("src") || "");
  assert.equal(previewSrc, original, "original preview is not the displayed cover");
  await page.evaluate(() => document.querySelector("#image-preview-dialog").close());

  // A candidate whose preview cannot load must not become selectable or saved.
  await page.getByRole("button", { name: "更换封面" }).click();
  await page.waitForSelector("#cover-dialog[open] .cover-candidate", { timeout: 15000 });
  await page.locator('.cover-candidate[data-candidate-id="bad"]').click();
  await waitFor(
    page,
    () => document.querySelector("#cover-dialog-status")?.textContent.includes("无法加载"),
    "the failed-preview message",
  );
  assert.equal(await page.locator("#cover-confirm").isDisabled(), true, "failed preview still allowed saving");
  assert.equal(selectPosts, 0, "a failed preview triggered a save request");
  const badRequest = coverRequests.find((item) => item.candidate === "bad");
  assert.ok(badRequest, "the bad candidate preview was never requested");
  assert.equal(badRequest.allowFallback, false, "the preview allowed the server to substitute another image");

  await page.locator('.cover-candidate[data-candidate-id="good"]').click();
  await waitFor(page, () => !document.querySelector("#cover-confirm").disabled, "the confirm button to enable");
  const lastGoodRequest = [...coverRequests].reverse().find((item) => item.candidate === "good");
  assert.ok(lastGoodRequest, "the good candidate preview was never requested");
  assert.equal(lastGoodRequest.allowFallback, false, "the good preview requested a fallback");
  await page.locator("#cover-confirm").click();
  await waitFor(page, () => document.querySelector("#cover-dialog")?.open === false, "the cover dialog to close");
  assert.equal(selectPosts, 1, "successful confirmation did not save exactly once");
  assert.equal(selectedCandidate, "good", "the saved candidate was not the previewed image");
  await page.waitForSelector("#movie-dialog:not([hidden]) .detail-cover.is-loaded img", { timeout: 15000 });

  await mkdir(evidenceDir, { recursive: true });
  await page.screenshot({ path: path.join(evidenceDir, "cover-desktop-1280.png"), fullPage: false });
  console.log("browser-check 1280px: cards, truncated-image fallback, original preview, save gating OK");
  return page;
}

async function checkMobile() {
  const page = await openPage(390, 844);
  await waitForCards(page);
  await openDetail(page, "SHORT-001");
  await assertOriginalConsistency(page);
  const sourceText = await page.locator("#movie-detail .detail-cover-source").innerText();
  assert.ok(
    sourceText.includes("与已保存候选不同") && sourceText.includes("已保存：AVFan"),
    `same-source fallback was not labelled from the response candidate: ${sourceText}`,
  );
  const description = await page.locator("#movie-detail .detail-description").innerText();
  assert.equal(description.trim(), shortDescription, "short description changed during rendering");
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  assert.ok(overflow <= 1, `mobile layout overflows horizontally by ${overflow}px`);
  const posterBox = await page.locator(".detail-poster").boundingBox();
  assert.ok(posterBox && posterBox.width <= 390, "poster is wider than the mobile viewport");
  await mkdir(evidenceDir, { recursive: true });
  await page.screenshot({ path: path.join(evidenceDir, "cover-mobile-390.png"), fullPage: false });
  console.log("browser-check 390px: short description, poster, no horizontal overflow OK");
}

try {
  await checkDesktop();
  await checkMobile();
  assert.deepEqual(consoleErrors, [], `browser console errors: ${consoleErrors.join(" | ")}`);
  assert.ok(expectedCoverFailures > 0, "the exact failing candidate was never exercised");
  console.log(`browser-check passed; evidence in ${evidenceDir}`);
} finally {
  for (const browser of browsers) await browser.close();
  await new Promise((resolve) => server.close(resolve));
}
