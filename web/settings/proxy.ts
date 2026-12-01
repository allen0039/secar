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

function sourceCard(id, value) {
  const card = document.createElement("div");
  card.className = "source-card";
  const title = document.createElement("h2");
  title.textContent = id;
  if (value && value.credential_present) {
    const badge = document.createElement("span");
    badge.className = "credential";
    badge.textContent = "credential stored";
    title.append(" ", badge);
  }
  const modeLabel = document.createElement("label");
  modeLabel.innerHTML = "<span>Mode</span>";
  const mode = document.createElement("select");
  mode.id = `source-${id}-mode`;
  for (const optionValue of ["inherit", "direct", "custom"]) {
    const option = document.createElement("option");
    option.value = optionValue;
    option.textContent = optionValue;
    mode.append(option);
  }
  mode.value = value?.mode || (id === "qbittorrent" || id === "clouddrive2" ? "direct" : "inherit");
  modeLabel.append(mode);

  const urlLabel = document.createElement("label");
  urlLabel.className = "custom-url";
  urlLabel.innerHTML = "<span>Custom proxy URL</span>";
  const url = document.createElement("input");
  url.type = "url";
  url.id = `source-${id}-url`;
  url.autocomplete = "off";
  url.spellcheck = false;
  url.placeholder = "Only used in custom mode";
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
  sourcesRoot.replaceChildren();
  const values = data.sources || {};
  for (const id of sourceIds) sourceCard(id, values[id]);
  const inputs = form.querySelectorAll("input, textarea, select, button");
  for (const input of inputs) {
    if (input.id !== "test") input.disabled = locked;
  }
  if (locked) {
    saveButton.disabled = true;
    resetButton.disabled = true;
    setNotice("Locked by MGB_PROXY_LOCK=1. Bootstrap YAML/environment configuration is active and this page is read-only.", "");
  } else {
    const origin = data.config_source || "default";
    const warning = data.load_warning ? " Stored runtime settings are invalid; bootstrap values are active." : "";
    setNotice(`Active configuration source: ${origin}.${warning}`, warning ? "error" : "");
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
    const message = body?.error?.message || `Request failed (${response.status})`;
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
  setNotice("Validating, encrypting, and applying proxy configuration…");
  try {
    const data = await request("/api/settings/proxy", {
      method: "PUT",
      body: JSON.stringify(payload()),
    });
    populate(data);
    setNotice(`Applied configuration revision ${data.revision} without restarting mgbd.`, "ok");
  } catch (error) {
    setNotice(error.message, "error");
  } finally {
    saveButton.disabled = locked;
  }
});

testButton.addEventListener("click", async () => {
  testButton.disabled = true;
  setNotice("Testing the fixed probe target through the current draft…");
  try {
    const result = await request("/api/settings/proxy/test", {
      method: "POST",
      body: JSON.stringify(payload()),
    });
    setNotice(`Proxy probe succeeded in ${result.latency_ms} ms. No settings were changed.`, "ok");
  } catch (error) {
    setNotice(error.message, "error");
  } finally {
    testButton.disabled = false;
  }
});

resetButton.addEventListener("click", async () => {
  if (!window.confirm("Remove the database proxy override and restore bootstrap configuration?")) return;
  resetButton.disabled = true;
  try {
    const data = await request("/api/settings/proxy/reset", { method: "POST", body: "{}" });
    populate(data);
    setNotice("Database proxy override removed. Bootstrap configuration restored.", "ok");
  } catch (error) {
    setNotice(error.message, "error");
  } finally {
    resetButton.disabled = locked;
  }
});

load();
