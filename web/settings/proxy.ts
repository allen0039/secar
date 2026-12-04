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
  // a locked deployment can still be inspected, and #test keeps probing the
  // currently active configuration.
  for (const input of form.querySelectorAll("input, textarea, select, button")) {
    if (input.id !== "test") input.disabled = locked;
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
    throw new Error(`${code}: ${message}`);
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

testButton.addEventListener("click", async () => {
  testButton.disabled = true;
  setNotice("正在用当前草稿探测代理连通性…");
  try {
    const result = await request("/api/settings/proxy/test", {
      method: "POST",
      body: JSON.stringify(payload()),
    });
    setNotice(`代理探测成功，耗时 ${result.latency_ms} ms；设置尚未修改。`, "is-ok");
  } catch (error) {
    setNotice(error.message, "is-error");
  } finally {
    testButton.disabled = false;
  }
});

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
