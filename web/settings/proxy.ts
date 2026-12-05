// This file is browser-native JavaScript with optional TypeScript-compatible
// annotations omitted so the single Go binary needs no Node build chain.
const form = document.getElementById("proxy-form");
const notice = document.getElementById("notice");
const sourcesRoot = document.getElementById("sources");
const saveButton = document.getElementById("save");
const testButton = document.getElementById("test");
const resetButton = document.getElementById("reset");
const statusPill = document.getElementById("status-pill");
const credentialBadge = document.getElementById("credential-badge");
const lockAlert = document.getElementById("lock-alert");
const loadAlert = document.getElementById("load-alert");
const advancedBadge = document.getElementById("advanced-badge");
const meta = document.getElementById("meta");

let csrfToken = "";
let current = null;
let locked = false;
let sourceIds = [];

// Mirrors internal/proxy/proxy.go knownSourceNames so every routable source has
// a readable label instead of a raw id.
const sourceNames = {
  avfan: "AVFan（榜单与影片）",
  sehuatang: "SeHuaTang（论坛采集）",
  agaghhh: "x1080 / AGAGHHH",
  javdb: "JavDB 网页",
  javdbapi: "JavDB API",
  cover: "封面图片",
  telegram: "Telegram 通知",
  emby: "Emby 媒体库",
  qbittorrent: "qBittorrent（默认直连）",
  ["clouddrive2"]: "CloudDrive2（默认直连）",
};

const sourceOrder = [
  "avfan",
  "sehuatang",
  "agaghhh",
  "javdb",
  "javdbapi",
  "cover",
  "telegram",
  "emby",
  "qbittorrent",
  "clouddrive2",
];

const modeLabels = {
  inherit: "跟随全局",
  direct: "直连",
  custom: "单独代理",
};

function field(id) {
  return document.getElementById(id);
}

function lineList(value) {
  return value.split(/[\n,]+/).map((item) => item.trim()).filter(Boolean);
}

function setNotice(message, kind = "") {
  notice.textContent = message || "";
  notice.className = `card-feedback ${kind}`.trim();
  notice.hidden = !message;
}

function setStatus(label, tone) {
  statusPill.className = `status-pill ${tone}`;
  statusPill.textContent = label;
}

function sourceRow(id, value) {
  const row = document.createElement("div");
  row.className = "source-row";
  row.dataset.sourceId = id;

  const name = document.createElement("span");
  name.className = "source-name";
  name.textContent = sourceNames[id] || id;

  const mode = document.createElement("select");
  mode.className = "source-mode";
  mode.id = `source-${id}-mode`;
  mode.setAttribute("aria-label", `${sourceNames[id] || id} 路由模式`);
  for (const [optionValue, label] of Object.entries(modeLabels)) {
    const option = document.createElement("option");
    option.value = optionValue;
    option.textContent = label;
    mode.append(option);
  }
  mode.value = value?.mode || (id === "qbittorrent" || id === "clouddrive2" ? "direct" : "inherit");
  mode.disabled = locked;

  const url = document.createElement("input");
  url.type = "url";
  url.className = "source-url";
  url.id = `source-${id}-url`;
  url.autocomplete = "off";
  url.spellcheck = false;
  url.placeholder = "http://192.168.50.3:7890";
  // The API echoes the global URL into sources[].url for inherit mode, so the
  // field is hydrated only for genuinely custom sources.
  url.value = value?.mode === "custom" ? (value?.url || "") : "";

  const sync = () => {
    const custom = mode.value === "custom";
    url.hidden = !custom;
    url.disabled = locked || !custom;
    updateAdvancedBadge();
  };
  mode.addEventListener("change", sync);
  sync();

  row.append(name, mode, url);
  sourcesRoot.append(row);
}

// The badge stops a forgotten per-source override from hiding inside a
// collapsed <details>.
function updateAdvancedBadge() {
  const count = Array.from(sourcesRoot.querySelectorAll("[data-source-id]"))
    .filter((row) => row.querySelector("select")?.value === "custom").length;
  advancedBadge.hidden = count === 0;
  advancedBadge.textContent = count ? `已自定义 ${count} 个分源` : "";
}

function renderMeta(data) {
  const origin = data.config_source === "database" ? "数据库" : "引导配置";
  meta.textContent = `生效来源：${origin} · 版本 r${data.revision || 0}`;
}

function populate(data) {
  current = data;
  locked = Boolean(data.locked);
  csrfToken = data.csrf_token || "";
  const discovered = Object.keys(data.sources || {});
  sourceIds = sourceOrder.filter((id) => discovered.includes(id));
  for (const id of discovered) {
    if (!sourceIds.includes(id)) sourceIds.push(id);
  }
  field("enabled").checked = Boolean(data.enabled);
  field("url").value = data.url || "";
  field("no-proxy").value = (data.no_proxy || []).join("\n");
  field("connect-timeout").value = data.connect_timeout || "";
  field("request-timeout").value = data.request_timeout || "";
  credentialBadge.hidden = !data.credential_present;
  lockAlert.hidden = !locked;
  loadAlert.hidden = !data.load_warning;
  if (locked) setStatus("环境锁定", "is-locked");
  else if (Boolean(data.enabled) && Boolean(data.url)) setStatus("已启用", "is-configured");
  else setStatus("未启用", "is-unconfigured");

  // Only form controls are disabled while locked: <details> stays expandable so
  // a locked deployment can still be inspected, and the connectivity entry
  // points keep working because probing the effective config is read-only.
  for (const input of form.querySelectorAll("input, textarea, select, button")) {
    if (input.id === "test" || input.hasAttribute("data-open-connectivity")) continue;
    input.disabled = locked;
  }
  sourcesRoot.replaceChildren();
  const values = data.sources || {};
  for (const id of sourceIds) sourceRow(id, values[id]);
  updateAdvancedBadge();
  renderMeta(data);
}

function payload() {
  const sources = {};
  for (const id of sourceIds) {
    const mode = field(`source-${id}-mode`).value;
    const url = field(`source-${id}-url`).value.trim();
    sources[id] = { mode, url: mode === "custom" ? url : "" };
  }
  // Advanced inputs stay in the payload even while the <details> is collapsed.
  return {
    enabled: field("enabled").checked,
    url: field("url").value.trim(),
    no_proxy: lineList(field("no-proxy").value),
    connect_timeout: field("connect-timeout").value.trim(),
    request_timeout: field("request-timeout").value.trim(),
    sources,
    test_before_apply: field("test-before-apply").checked,
  };
}

// A native required check inside a collapsed <details> silently blocks submit
// with no visible message, so custom sources are validated here instead.
function validateCustomSources() {
  for (const id of sourceIds) {
    if (field(`source-${id}-mode`).value !== "custom") continue;
    const url = field(`source-${id}-url`);
    if (url.value.trim()) continue;
    const advanced = document.getElementById("proxy-advanced");
    if (advanced) advanced.open = true;
    setNotice(`请为「${sourceNames[id] || id}」填写单独代理地址，或切换回跟随全局 / 直连。`, "is-error");
    url.focus();
    return true;
  }
  return false;
}

async function request(path, options = {}) {
  const requestOptions = {
    credentials: "same-origin",
    cache: "no-store",
    ...options,
    headers: {
      Accept: "application/json",
      ...(options.body ? { "Content-Type": "application/json" } : {}),
      ...(options.method && options.method !== "GET" ? { "X-CSRF-Token": csrfToken } : {}),
      ...(options.headers || {}),
    },
  };
  const response = await fetch(path, requestOptions);
  let body = null;
  try {
    body = await response.json();
  } catch {
    body = null;
  }
  if (!response.ok) {
    const message = body?.error?.message || `请求失败（HTTP ${response.status}）`;
    const code = body?.error?.code || "request_failed";
    const error = new Error(`${code}: ${message}`);
    // The connectivity dialog keys its "one bad draft stops the batch" rule off
    // this code, so it has to survive on the error object.
    error.code = code;
    error.status = response.status;
    throw error;
  }
  return body;
}

async function load() {
  try {
    const data = await request("/api/settings/proxy");
    populate(data);
  } catch (error) {
    setNotice(error.message, "is-error");
  }
}

form.addEventListener("submit", async (event) => {
  event.preventDefault();
  if (locked) return;
  if (validateCustomSources()) return;
  saveButton.disabled = true;
  setNotice("正在校验、加密并应用代理配置…");
  try {
    const data = await request("/api/settings/proxy", {
      method: "PUT",
      body: JSON.stringify(payload()),
    });
    populate(data);
    setNotice(`配置已保存并生效，版本 r${data.revision}，无需重启服务。`, "is-ok");
  } catch (error) {
    setNotice(error.message, "is-error");
  } finally {
    saveButton.disabled = locked;
  }
});

// --- Connectivity dialog -------------------------------------------------
// The catalog is fixed server-side; the browser only ever sends a target id, so
// a compromised page cannot turn this dialog into an SSRF probe.
const connectivityDialog = document.getElementById("proxy-connectivity-dialog");
const connectivity = {
  targets: [],
  results: new Map(),
  runToken: 0,
  controller: null,
};

const connectivityStatusText = {
  idle: "未测试",
  testing: "测试中…",
  unconfigured: "未配置",
};

function connectivityRouteHint(target) {
  if (target.source_id === "global") return field("enabled").checked ? "经代理" : "直连";
  const mode = field(`source-${target.source_id}-mode`)?.value || "inherit";
  if (mode === "custom") return "单独代理";
  if (mode === "direct") return "直连";
  return field("enabled").checked ? "经代理" : "直连";
}

function connectivityScopeLabel() {
  if (locked) return "代理已被环境锁定，正在测试当前生效配置";
  if (!field("enabled").checked) return "正在测试当前表单草稿 · 全局代理未开启（直连）";
  const address = field("url").value.trim();
  return address ? `正在测试当前表单草稿 · 全局代理 ${address}` : "正在测试当前表单草稿 · 全局代理地址为空";
}

// connectivityIcon builds the bolt glyph with the DOM API instead of parsing a
// markup string, which the strict CSP forbids anyway.
function connectivityIcon() {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  const path = document.createElementNS("http://www.w3.org/2000/svg", "path");
  path.setAttribute("d", "M13 2 4 14h6l-1 8 9-12h-6z");
  svg.append(path);
  return svg;
}

function connectivityRowNode(target) {
  const row = document.createElement("div");
  row.className = "connectivity-row";
  row.dataset.targetId = target.id;
  row.setAttribute("role", "listitem");

  const avatar = document.createElement("span");
  avatar.className = `connectivity-avatar tone-${target.id}`;
  avatar.textContent = (target.name || target.id).trim().slice(0, 2).toUpperCase();
  avatar.setAttribute("aria-hidden", "true");

  const main = document.createElement("div");
  main.className = "connectivity-main";
  const top = document.createElement("div");
  top.className = "connectivity-top";
  const name = document.createElement("span");
  name.className = "connectivity-name";
  name.textContent = target.name;
  const host = document.createElement("span");
  host.className = "connectivity-host";
  host.textContent = target.host || "—";
  const route = document.createElement("span");
  route.className = "connectivity-route";
  route.textContent = connectivityRouteHint(target);
  top.append(name, host, route);

  const bottom = document.createElement("div");
  bottom.className = "connectivity-bottom";
  const dot = document.createElement("span");
  dot.className = "conn-dot is-idle";
  const status = document.createElement("span");
  status.className = "connectivity-status";
  status.textContent = connectivityStatusText.idle;
  const latency = document.createElement("span");
  latency.className = "connectivity-latency";
  bottom.append(dot, status, latency);
  main.append(top, bottom);

  const button = document.createElement("button");
  button.type = "button";
  button.className = "connectivity-run-btn";
  button.setAttribute("aria-label", `测试 ${target.name}`);
  button.title = "单独测试";
  button.disabled = target.configured === false;
  button.append(connectivityIcon());
  button.addEventListener("click", () => {
    probeSingleConnectivityTarget(target.id).catch((error) => setConnectivityError(error.message));
  });

  row.append(avatar, main, button);
  return row;
}

function setConnectivityRow(targetId, update = {}) {
  const row = connectivityDialog?.querySelector(`[data-target-id="${targetId}"]`);
  if (!row) return;
  const state = update.status || "idle";
  const target = connectivity.targets.find((item) => item.id === targetId) || {};
  const dot = row.querySelector(".conn-dot");
  dot.className = `conn-dot is-${state}`;
  const status = row.querySelector(".connectivity-status");
  const latency = row.querySelector(".connectivity-latency");
  if (state === "idle" || state === "testing" || state === "unconfigured") {
    status.textContent = connectivityStatusText[state];
    latency.textContent = "";
  } else {
    status.textContent = update.message || connectivityStatusText[state] || "";
    latency.textContent = Number.isFinite(update.latencyMs) ? `${update.latencyMs} ms` : "";
  }
  if (update.routeLabel) row.querySelector(".connectivity-route").textContent = update.routeLabel;
  const button = row.querySelector(".connectivity-run-btn");
  if (button) button.disabled = state === "testing" || target.configured === false;
  if (update.status) connectivity.results.set(targetId, state);
  updateConnectivitySummary();
}

function connectivityCount(state) {
  return connectivity.targets.filter(
    (target) => target.configured !== false && connectivity.results.get(target.id) === state,
  ).length;
}

function updateConnectivitySummary() {
  const summary = document.getElementById("connectivity-summary");
  if (!summary) return;
  const configured = connectivity.targets.filter((target) => target.configured !== false);
  if (configured.length === 0) {
    summary.textContent = "";
    return;
  }
  // idle and testing are unfinished; counting idle claimed "已完成 N / N" on open.
  const done = configured.filter((target) => {
    const state = connectivity.results.get(target.id);
    return state && state !== "idle" && state !== "testing";
  });
  let text = `已完成 ${done.length} / ${configured.length} · 正常 ${connectivityCount("ok")}`;
  const reachable = connectivityCount("reachable");
  if (reachable > 0) text += ` · 可达 ${reachable}`;
  const degraded = connectivityCount("degraded");
  if (degraded > 0) text += ` · 异常 ${degraded}`;
  const failed = connectivityCount("failed");
  if (failed > 0) text += ` · 失败 ${failed}`;
  summary.textContent = text;
}

function setConnectivityError(message) {
  const node = document.getElementById("connectivity-error");
  if (!node) return;
  node.textContent = message || "";
  node.hidden = !message;
}

async function loadConnectivityTargets() {
  const data = await request("/api/settings/proxy/targets");
  csrfToken = data.csrf_token || csrfToken;
  connectivity.targets = Array.isArray(data.targets) ? data.targets : [];
  const list = document.getElementById("connectivity-list");
  list.replaceChildren();
  for (const target of connectivity.targets) list.append(connectivityRowNode(target));
  connectivity.results.clear();
  const scope = document.getElementById("connectivity-scope");
  if (scope) scope.textContent = connectivityScopeLabel();
  setConnectivityError("");
  for (const target of connectivity.targets) {
    // An unconfigured source never runs, so it starts grey rather than flashing
    // "未测试" and then settling on "未配置".
    if (target.configured === false) setConnectivityRow(target.id, { status: "unconfigured", message: "未配置" });
    else setConnectivityRow(target.id, { status: "idle" });
  }
}

// connectivityRowIsTesting reads the live row so a cancelled probe can be told
// apart from a real failure and returned to idle instead of painted red.
function connectivityRowIsTesting(targetId) {
  const dot = connectivityDialog?.querySelector(`[data-target-id="${targetId}"] .conn-dot`);
  return Boolean(dot?.classList.contains("is-testing"));
}

function connectivityResetTestingRows() {
  for (const target of connectivity.targets) {
    if (connectivityRowIsTesting(target.id)) setConnectivityRow(target.id, { status: "idle" });
  }
}

// abortConnectivityRun invalidates the batch and clears the controller so the
// next single-row test builds a fresh, unaborted signal.
function abortConnectivityRun() {
  connectivity.runToken += 1;
  connectivity.controller?.abort();
  connectivity.controller = null;
  connectivityResetTestingRows();
  // The aborted batch's finally skips its re-enable (the token moved), so restore
  // the button here instead of leaving it disabled after a stop.
  const testAll = document.getElementById("connectivity-test-all");
  if (testAll) testAll.disabled = false;
}

async function runConnectivityTarget(targetId) {
  const target = connectivity.targets.find((item) => item.id === targetId);
  if (!target) return;
  if (target.configured === false) {
    setConnectivityRow(targetId, { status: "unconfigured", message: "未配置" });
    return;
  }
  const runToken = connectivity.runToken;
  const signal = connectivity.controller?.signal;
  setConnectivityRow(targetId, { status: "testing" });
  try {
    const result = await request("/api/settings/proxy/connectivity", {
      method: "POST",
      signal,
      body: JSON.stringify({ target: targetId, draft: locked ? null : payload() }),
    });
    if (runToken !== connectivity.runToken) return;
    setConnectivityRow(targetId, {
      status: result.status,
      message: result.message,
      latencyMs: result.latency_ms,
      // via_proxy is the ground truth: a custom route bypassed by no_proxy is
      // direct, not "单独代理".
      routeLabel: result.via_proxy ? (result.route_mode === "custom" ? "单独代理" : "经代理") : "直连",
    });
  } catch (error) {
    if (runToken !== connectivity.runToken) return;
    // A cancellation is not a failure; otherwise aborted workers go red with
    // "The user aborted a request".
    if (error?.name === "AbortError") {
      if (connectivityRowIsTesting(targetId)) setConnectivityRow(targetId, { status: "idle" });
      return;
    }
    // One invalid draft invalidates every remaining row, so the batch stops and
    // the dialog shows a single clear message instead of eleven duplicates.
    if (error.code === "invalid_proxy_config") {
      setConnectivityError(error.message);
      abortConnectivityRun();
      throw error;
    }
    setConnectivityRow(targetId, { status: "failed", message: error.message || "连接失败" });
    throw error;
  }
}

// The per-row button outlives a batch abort, so an edited draft can be re-probed
// immediately instead of reusing a dead signal.
async function probeSingleConnectivityTarget(targetId) {
  if (!connectivity.controller || connectivity.controller.signal.aborted) {
    connectivity.controller = new AbortController();
    connectivity.runToken += 1;
    setConnectivityError("");
    const scope = document.getElementById("connectivity-scope");
    if (scope) scope.textContent = connectivityScopeLabel();
  }
  await runConnectivityTarget(targetId);
}

// Three concurrent probes keep the dialog responsive without saturating the proxy.
async function runAllConnectivityTests() {
  const runToken = ++connectivity.runToken;
  connectivity.controller?.abort();
  connectivity.controller = new AbortController();
  setConnectivityError("");
  const scope = document.getElementById("connectivity-scope");
  if (scope) scope.textContent = connectivityScopeLabel();
  for (const target of connectivity.targets) {
    setConnectivityRow(target.id, {
      status: target.configured === false ? "unconfigured" : "idle",
      message: target.configured === false ? "未配置" : "",
    });
  }
  const testAll = document.getElementById("connectivity-test-all");
  if (testAll) testAll.disabled = true;
  try {
    const queue = connectivity.targets.filter((target) => target.configured !== false).map((target) => target.id);
    const worker = async () => {
      while (queue.length > 0 && runToken === connectivity.runToken) {
        try {
          await runConnectivityTarget(queue.shift());
        } catch {
          // The row (or the shared error bar) already shows the failure, and the
          // queue must keep draining so one dead host cannot stall the dialog.
        }
      }
    };
    const workers = [];
    for (let index = 0; index < Math.min(3, queue.length); index += 1) workers.push(worker());
    await Promise.all(workers);
  } finally {
    if (testAll && runToken === connectivity.runToken) testAll.disabled = false;
  }
}

async function openConnectivityDialog() {
  if (!locked && validateCustomSources()) return;
  if (!connectivityDialog || connectivityDialog.open) return;
  abortConnectivityRun();
  document.getElementById("connectivity-scope").textContent = connectivityScopeLabel();
  document.getElementById("connectivity-summary").textContent = "";
  document.getElementById("connectivity-list").replaceChildren();
  connectivityDialog.showModal();
  try {
    await loadConnectivityTargets();
  } catch (error) {
    setConnectivityError(error.message || "无法读取测试目标");
    throw error;
  }
  // The batch runs detached: awaiting it would disable the entry button for as
  // long as the probes take.
  runAllConnectivityTests().catch((error) => setConnectivityError(error.message));
}

function closeConnectivityDialog() {
  // Bumping the token discards late responses while abort() stops in-flight ones.
  abortConnectivityRun();
  if (connectivityDialog?.open) connectivityDialog.close();
}

testButton.addEventListener("click", () => {
  openConnectivityDialog().catch((error) => setNotice(error.message, "is-error"));
});
document.getElementById("connectivity-close").addEventListener("click", closeConnectivityDialog);
document.getElementById("connectivity-test-all").addEventListener("click", () => {
  runAllConnectivityTests().catch((error) => setConnectivityError(error.message));
});
for (const entry of document.querySelectorAll("[data-open-connectivity]")) {
  entry.addEventListener("click", () => {
    openConnectivityDialog().catch((error) => setNotice(error.message, "is-error"));
  });
}
// A backdrop click lands on the dialog element itself, never on a child.
connectivityDialog.addEventListener("click", (event) => {
  if (event.target === connectivityDialog) closeConnectivityDialog();
});
connectivityDialog.addEventListener("close", closeConnectivityDialog);

resetButton.addEventListener("click", async () => {
  if (!window.confirm("确定移除数据库中的代理覆盖配置，并恢复引导配置吗？")) return;
  resetButton.disabled = true;
  try {
    const data = await request("/api/settings/proxy/reset", { method: "POST", body: "{}" });
    populate(data);
    setNotice("已移除运行时覆盖，恢复引导配置。", "is-ok");
  } catch (error) {
    setNotice(error.message, "is-error");
  } finally {
    resetButton.disabled = locked;
  }
});

load();
