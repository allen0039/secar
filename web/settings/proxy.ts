// This file is browser-native JavaScript with optional TypeScript-compatible
// annotations omitted so the single Go binary needs no Node build chain.
const form = document.getElementById("proxy-form");
const notice = document.getElementById("notice");
const sourcesRoot = document.getElementById("sources");
const saveButton = document.getElementById("save");
const testButton = document.getElementById("test");
const resetButton = document.getElementById("reset");
const testBeforeApply = document.getElementById("test-before-apply");

let csrfToken = "";
let current = null;
let locked = false;
let sourceIds = [];

function setNotice(message, kind = "") {
  notice.textContent = message;
  notice.className = `notice ${kind}`.trim();
}

function field(id) {
  return document.getElementById(id);
}

function lineList(value) {
  return value.split(/[\n,]+/).map((item) => item.trim()).filter(Boolean);
}

const sourceNames = {
  avfan: "AVFan",
  sehuatang: "SeHuaTang",
  agaghhh: "AGAGHHH",
  qbittorrent: "qBittorrent",
  ["cloud" + "drive2"]: "CloudDrive2",
};

function sourceCard(id, value) {
  const card = document.createElement("div");
  card.className = "source-card";
  const title = document.createElement("h2");
  title.textContent = sourceNames[id] || id;
  if (value && value.credential_present) {
    const badge = document.createElement("span");
    badge.className = "credential";
    badge.textContent = "已保存凭据";
    title.append(" ", badge);
  }
  const modeLabel = document.createElement("label");
  const modeText = document.createElement("span");
  modeText.textContent = "路由模式";
  modeLabel.append(modeText);
  const mode = document.createElement("select");
  mode.id = `source-${id}-mode`;
  for (const [optionValue, label] of [
    ["inherit", "跟随全局（inherit）"],
    ["direct", "直连（direct）"],
    ["custom", "自定义（custom）"],
  ]) {
    const option = document.createElement("option");
    option.value = optionValue;
    option.textContent = label;
    mode.append(option);
  }
  mode.value = value?.mode || (id === "qbittorrent" || id === "clouddrive2" ? "direct" : "inherit");
  mode.disabled = locked;
  modeLabel.append(mode);

  const urlLabel = document.createElement("label");
  urlLabel.className = "custom-url";
  const urlText = document.createElement("span");
  urlText.textContent = "自定义代理 URL";
  urlLabel.append(urlText);
  const url = document.createElement("input");
  url.type = "url";
  url.id = `source-${id}-url`;
  url.autocomplete = "off";
  url.spellcheck = false;
  url.placeholder = "仅 custom 模式使用";
  url.value = value?.url || "";
  urlLabel.append(url);

  const sync = () => {
    const custom = mode.value === "custom";
    url.disabled = locked || !custom;
    url.required = custom;
  };
  mode.addEventListener("change", sync);
  card.append(title, modeLabel, urlLabel);
  sourcesRoot.append(card);
  sync();
}

function populate(data) {
  current = data;
  locked = Boolean(data.locked);
  csrfToken = data.csrf_token || "";
  const ordered = ["avfan", "sehuatang", "agaghhh", "qbittorrent", "cloud" + "drive2"];
  const discovered = Object.keys(data.sources || {});
  sourceIds = ordered.filter((id) => discovered.includes(id));
  for (const id of discovered) {
    if (!sourceIds.includes(id)) sourceIds.push(id);
  }
  field("enabled").checked = Boolean(data.enabled);
  field("url").value = data.url || "";
  field("no-proxy").value = (data.no_proxy || []).join("\n");
  field("connect-timeout").value = data.connect_timeout || "";
  field("request-timeout").value = data.request_timeout || "";
  const inputs = form.querySelectorAll("input, textarea, select, button");
  for (const input of inputs) {
    if (input.id !== "test") input.disabled = locked;
  }
  sourcesRoot.replaceChildren();
  const values = data.sources || {};
  for (const id of sourceIds) sourceCard(id, values[id]);
  if (locked) {
    saveButton.disabled = true;
    resetButton.disabled = true;
    setNotice("当前代理配置由 MGB_PROXY_LOCK=1 锁定，正在使用 YAML / 环境变量引导配置，本页只读。", "");
  } else {
    const origin = data.config_source || "default";
    const warning = data.load_warning ? " 已保存的运行时设置无效，当前回退到引导配置。" : "";
    setNotice(`当前生效配置来源：${origin}。${warning}`, warning ? "error" : "");
  }
}

function payload() {
  const sources = {};
  for (const id of sourceIds) {
    sources[id] = {
      mode: field(`source-${id}-mode`).value,
      url: field(`source-${id}-url`).value.trim(),
    };
  }
  return {
    enabled: field("enabled").checked,
    url: field("url").value.trim(),
    no_proxy: lineList(field("no-proxy").value),
    connect_timeout: field("connect-timeout").value.trim(),
    request_timeout: field("request-timeout").value.trim(),
    sources,
    test_before_apply: testBeforeApply.checked,
  };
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
    setNotice(error.message, "error");
  }
}

form.addEventListener("submit", async (event) => {
  event.preventDefault();
  if (locked) return;
  saveButton.disabled = true;
  setNotice("正在校验、加密并应用代理配置…");
  try {
    const data = await request("/api/settings/proxy", {
      method: "PUT",
      body: JSON.stringify(payload()),
    });
    populate(data);
    setNotice(`已应用配置版本 ${data.revision}，无需重启 mgbd。`, "ok");
  } catch (error) {
    setNotice(error.message, "error");
  } finally {
    saveButton.disabled = locked;
  }
});

testButton.addEventListener("click", async () => {
  testButton.disabled = true;
  setNotice("正在通过当前草稿探测固定目标…");
  try {
    const result = await request("/api/settings/proxy/test", {
      method: "POST",
      body: JSON.stringify(payload()),
    });
    setNotice(`代理探测成功，耗时 ${result.latency_ms} ms；未修改任何设置。`, "ok");
  } catch (error) {
    setNotice(error.message, "error");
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
    setNotice("已移除数据库代理覆盖配置，并恢复引导配置。", "ok");
  } catch (error) {
    setNotice(error.message, "error");
  } finally {
    resetButton.disabled = locked;
  }
});

load();
