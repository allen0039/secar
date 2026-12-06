const state = {
  csrf: "",
  view: "home",
  dashboard: null,
  settings: null,
  account: null,
  rankingKind: "hot_24h",
  searchMode: "local",
  discoverKind: "hot_24h",
  discoverSource: "avfan",
  javdbCategory: "censored",
  javdbPeriod: "daily",
  javdbYear: "all",
  homeSegment: "hot",
  quickMode: "local",
  deliveryFilter: "all",
  deliveryTargetFilter: "",
  deliveries: [],
  taskStateFilter: "",
  taskKindFilter: "",
  ruleTab: "subscription",
  settingsTab: "",
  collection: {
    items: [],
    stats: {},
    query: "",
    source: "",
    forum: "",
    type: "",
    status: "",
    sort: "recent",
    page: 1,
    pageSize: 12,
    pages: 1,
    total: 0,
    // Keyset pagination for the default "最新采集" order. cursorStack[i] holds
    // the cursor that requests page i+1; "" means use the plain first page.
    cursorStack: [""],
    nextCursor: "",
    facets: { forums: [], resource_types: [] },
    requestToken: 0,
    controller: null,
    loaded: false,
    sources: [],
    summaryLoadedAt: 0,
    summaryAvailable: false,
    summaryPromise: null,
    summaryGeneration: 0,
    summaryForcePending: false,
    summaryInFlightForced: false,
  },
  forums: [],
  collectionForums: [],
  defaultForumId: "103",
  tasks: [],
  lastRunning: 0,
  lastRunningKinds: new Set(),
  editingPushRuleId: "",
  editingPushRule: null,
  editingArchiveRuleId: "",
  searchToken: 0,
  taskPollBusy: false,
  proxy: null,
  proxySourceIds: [],
  collectionPlans: [],
  editingCollectionPlanId: "",
  editingCollectionPlan: null,
  editingSubscriptionId: "",
  editingSubscription: null,
  subscriptionItemsId: "",
  subscriptionItemsState: "",
  upgradeStatus: "",
  upgradeDefaults: { mode: "confirm", allowDelete: false },
  upgradeCounts: {},
};

let collectionSearchTimer = 0;

const kindLabels = {
  hot_24h: "24 小时热度榜",
  hot_7d: "7 天热度榜",
  hot_30d: "30 天热度榜",
  fanza_ranking: "FANZA 排行",
  recommend: "为你推荐",
  local: "本地片库",
};

const subscriptionKindLabels = {
  movie: "单部追片",
  actor: "演员追更",
  maker: "片商追更",
  series: "系列追更",
  pool_rule: "资源池规则",
  avfan_ranking: "AVFan 榜单",
  avfan_search: "AVFan 搜索",
  javdb_search: "JavDB 搜索",
  javdb_api_search: "JavDB App API",
  sehuatang_sync: "SeHuaTang 论坛",
};

const subscriptionStateLabels = {
  waiting_resource: "等待资源",
  waiting_delay: "等待冷静期",
  pending_review: "待确认",
  pushed: "已推送",
  upgrading: "洗版中",
  pending_cleanup: "待清理",
  completed: "已入库",
  skipped_emby: "已跳过",
  user_deleted: "用户已删",
  ignored: "已忽略",
  baseline: "基线",
};

const subscriptionDeliveryLabels = {
  auto: "自动路由",
  cd2: "CloudDrive2",
  qbittorrent: "qBittorrent",
  push_rules: "全局推送规则",
};

const subscriptionCountFields = [
  ["waiting_resource", "等待资源"],
  ["pending_review", "待确认"],
  ["pushed", "已推送"],
  ["completed", "已入库"],
  ["skipped_emby", "已跳过"],
  ["user_deleted", "用户已删"],
];

const upgradeStatusLabels = {
  waiting_emby: "等待入 Emby",
  pending_confirm: "待确认删旧",
  cleaning: "清理中",
  completed: "已完成",
  partial_failed: "部分失败",
  failed: "失败",
  dismissed: "已保留",
};

const upgradeCleanupModeLabels = {
  default: "跟随全局默认",
  confirm: "确认后删旧",
  auto: "自动删除旧版",
  keep: "保留两版",
};

const upgradeLayerLabels = {
  deleted: "已删除",
  failed: "失败",
  skipped_no_path: "无旧路径",
  skipped_same_path: "新旧同路径",
  skipped_unsafe_path: "非隔离子目录，已拒绝",
  skipped_merged_version: "Emby 已合并多版本，跳过",
  skipped_no_ids: "无旧条目",
  skipped_delete_disabled: "Emby 删除未开启",
  skipped_no_hash: "无旧种子",
  skipped_keep_mode: "保留两版",
};

const viewTitles = {
  home: "工作台",
  discover: "发现",
  collect: "采集",
  pool: "资源池",
  downloads: "推送历史",
  tasks: "任务中心",
  rules: "规则",
  settings: "设置",
};

const aliases = {
  dashboard: "home",
  rankings: "discover",
  search: "discover",
  deliveries: "downloads",
  automation: "rules",
};

const assetTypeLabels = {
  magnet: "磁力",
  torrent_file: "种子",
  ed2k: "ED2K",
  subtitle_file: "字幕",
  archive_file: "压缩包",
  image_file: "图片附件",
  attachment_file: "附件",
  external_link: "外链",
};

const taskStateLabels = {
  running: "进行中",
  succeeded: "已完成",
  failed: "失败",
  canceled: "已取消",
};

const taskEventLabels = {
  started: "任务开始",
  succeeded: "任务完成",
  failed: "任务失败",
  canceled: "任务已取消",
};
const legacyTaskLabels = {
  "Automatic AVFan ranking update": "自动更新 AVFan 榜单",
  "Scheduled Emby sync": "定时同步 Emby 媒体库",
  "Scheduled subscription checks": "定时检查订阅",
  "Scheduled collection plans": "定时执行采集计划",
  "Scheduled delivery refresh": "定时刷新投递状态",
  "Scheduled cover repair": "定时刷新影片封面候选",
  "Scheduled archive extraction": "定时解压下载文件",
  "Sync Emby library": "同步 Emby 媒体库",
  "Repair movie covers": "刷新影片封面候选",
  "Extract downloaded archives": "解压下载文件",
  "Import x1080 CSV": "导入资源 CSV",
  "导入 x1080 CSV": "导入资源 CSV",
};
const taskKindLabels = {
  avfan_auto_sync: "自动更新 AVFan 榜单",
  avfan_ranking: "同步 AVFan 榜单",
  avfan_search: "搜索 AVFan",
  javdb_ranking: "同步 JavDB 榜单",
  subscription_run: "运行订阅",
  collection_plan: "定时执行采集计划",
  delivery_refresh: "定时刷新投递状态",
  cover_repair: "刷新影片封面候选",
  archive_extract: "解压下载文件",
  emby_sync: "同步 Emby 媒体库",
  momo_import: "导入资源 CSV",
  sehuatang_sync: "采集资源",
  pool_cleanup: "清理资源池",
};
const taskMessageLabels = {
  starting: "正在启动",
  completed: "任务完成",
  failed: "任务失败",
  canceled: "任务已取消",
  "timed out": "任务超时",
};

function taskDisplayLabel(task) {
  const label = String(task?.label || "").trim();
  if (!label) return taskKindLabels[task?.kind] || "后台任务";
  if (legacyTaskLabels[label]) return legacyTaskLabels[label];
  let match = label.match(/^Sync AVFan (.+)$/);
  if (match) return `同步 AVFan ${kindLabels[match[1]] || match[1]}`;
  match = label.match(/^Search AVFan:\s*(.*)$/);
  if (match) return `搜索 AVFan：${match[1]}`;
  match = label.match(/^Run subscription\s+(.+)$/);
  if (match) return `运行订阅：${match[1]}`;
  return label;
}

function taskDisplayMessage(message) {
  const text = String(message || "").trim();
  if (!text) return "";
  if (taskMessageLabels[text]) return taskMessageLabels[text];
  let match = text.match(/^fetching (.+)$/);
  if (match) return `正在获取 ${kindLabels[match[1]] || match[1]}`;
  match = text.match(/^enriching (.+)$/);
  if (match) return `正在补全 ${kindLabels[match[1]] || match[1]}详情`;
  return text;
}

const taskLogTime = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
let openTaskLogSession = null;

const deliveryStateLabels = {
  pending: "待提交",
  submitted: "已提交",
  downloading: "下载中",
  completed: "已完成",
  skipped_duplicate: "已存在",
  failed: "失败",
};

// proxySourceLabels mirrors internal/proxy/proxy.go knownSourceNames so every
// routable source has a readable Chinese label in the settings card.
const proxySourceLabels = {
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

const proxySourceOrder = [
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

const proxyModeLabels = {
  inherit: "跟随全局",
  direct: "直连",
  custom: "单独代理",
};

function taskErrorMessage(error, kind = "") {
  const message = String(error || "").trim();
  const source = String(kind || "");
  if (/login required|login page|session is invalid|session is expired/i.test(message)) {
    if (source.startsWith("sehuatang")) {
      return "站点登录态缺失或已过期，请到设置页验证并保存新的 Cookie。";
    }
    return "AVFan 登录态缺失或已过期，请到设置页验证并保存新的登录 Cookie。";
  }
  if (/challenge|source paused/i.test(message)) {
    if (source.startsWith("sehuatang")) {
      return "站点触发反爬验证，远程请求已暂停约 15 分钟；请确认 Cookie 有效或稍后重试。";
    }
    return "AVFan 触发了人机验证，远程请求已暂停约 15 分钟；请先保存有效的 AVFan Cookie，或更换出口网络后重试。";
  }
  return message || "请求失败";
}

class APIError extends Error {
  constructor(message, status, code) {
    super(message);
    this.name = "APIError";
    this.status = status;
    this.code = code;
  }
}

function redirectToLogin() {
  const next = `${location.pathname}${location.search}${location.hash}` || "/";
  location.assign(`/login?next=${encodeURIComponent(next)}`);
}

function q(selector, root = document) {
  return root.querySelector(selector);
}

function qAll(selector, root = document) {
  return Array.from(root.querySelectorAll(selector));
}

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props || {})) {
    if (value === undefined || value === null || value === false) continue;
    if (key === "className") node.className = value;
    else if (key === "text") node.textContent = value;
    else if (key === "dataset") Object.assign(node.dataset, value);
    else if (key === "attrs") {
      for (const [name, attrValue] of Object.entries(value)) {
        if (attrValue !== undefined && attrValue !== null) node.setAttribute(name, String(attrValue));
      }
    } else if (key.startsWith("on") && typeof value === "function") {
      node.addEventListener(key.slice(2).toLowerCase(), value);
    } else if (key in node) {
      node[key] = value;
    } else {
      node.setAttribute(key, String(value));
    }
  }
  appendChildren(node, children);
  return node;
}

function appendChildren(node, children) {
  for (const child of children.flat(Infinity)) {
    if (child === undefined || child === null || child === false) continue;
    node.append(child instanceof Node ? child : document.createTextNode(String(child)));
  }
}

function icon(name, className = "icon") {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("class", className);
  svg.setAttribute("aria-hidden", "true");
  const use = document.createElementNS("http://www.w3.org/2000/svg", "use");
  use.setAttribute("href", `#i-${name}`);
  svg.append(use);
  return svg;
}

function clear(node) {
  if (node) node.replaceChildren();
}

function showLoading(node, message) {
  if (!node) return;
  node.className = "loading-block";
  node.textContent = message;
}

function emptyState(message) {
  return el("div", { className: "empty-state", text: message });
}

function collectionEmptyState(message) {
  const node = emptyState(message);
  const goCollect = el("button", { className: "button subtle", type: "button" });
  goCollect.append(icon("radar"), document.createTextNode("去采集"));
  goCollect.addEventListener("click", () => navigate("collect"));
  node.append(goCollect);
  return node;
}

async function api(path, options = {}) {
  const method = (options.method || "GET").toUpperCase();
  const headers = { Accept: "application/json" };
  if (options.body !== undefined) headers["Content-Type"] = "application/json";
  if (method !== "GET" && method !== "HEAD") {
    if (!state.csrf) throw new APIError("页面令牌尚未加载，请刷新页面", 403, "csrf_missing");
    headers["X-CSRF-Token"] = state.csrf;
  }
  const response = await fetch(path, {
    method,
    headers,
    cache: "no-store",
    signal: options.signal,
    body: options.body === undefined ? undefined : JSON.stringify(options.body),
  });
  const raw = await response.text();
  let payload = null;
  if (raw) {
    try {
      payload = JSON.parse(raw);
    } catch {
      payload = null;
    }
  }
  if (!response.ok) {
    const code = payload?.error?.code || "request_failed";
    if (code === "auth_required") {
      redirectToLogin();
      throw new APIError("登录已失效，正在转到登录页…", response.status, code);
    }
    let message = payload?.error?.message || `请求失败（HTTP ${response.status}）`;
    if (code === "login_required") {
      message =
        "AVFan 登录态无效：请复制完整 Cookie（至少包含 sess_af 和 remember_token）。只复制 sess_af 不足以登录。";
    } else if (code === "avfan_cookie_incomplete") {
      message =
        "AVFan Cookie 不完整：还需要 remember_token。请在 Chrome DevTools → Application → Cookies → avfan.com 复制 remember_token，与 sess_af 一起粘贴。";
    } else if (code === "network_blocked") {
      message =
        "AVFan 拒绝了服务器当前网络出口（版权限制）：请确认 Mac 上的 Surge 和 AVFan 反向隧道在线，或更换可访问 AVFan 的出口。";
    } else if (code === "challenge_detected") {
      message =
        "AVFan 触发了 Cloudflare/反爬验证：请确认出口网络可正常打开 avfan.com，或更换出口后重试。";
    }
    throw new APIError(message, response.status, code);
  }
  return payload;
}

async function apiForm(path, formData, options = {}) {
  if (!state.csrf) throw new APIError("页面令牌尚未加载，请刷新页面", 403, "csrf_missing");
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("POST", path);
    xhr.setRequestHeader("Accept", "application/json");
    xhr.setRequestHeader("X-CSRF-Token", state.csrf);
    xhr.setRequestHeader("Cache-Control", "no-store");
    xhr.upload.addEventListener("progress", (event) => {
      if (typeof options.onProgress !== "function") return;
      const total = event.lengthComputable ? event.total : 0;
      options.onProgress({
        loaded: event.loaded,
        total,
        percent: total > 0 ? Math.min(100, Math.round((event.loaded / total) * 100)) : null,
      });
    });
    xhr.addEventListener("load", () => {
      const raw = xhr.responseText;
      // A 413/429/502/504 from Caddy or a proxy is often plain text or HTML.
      // Parsing it blindly throws a raw SyntaxError and leaves the upload status
      // stuck on "uploading…", so degrade to a generic APIError instead.
      let payload = null;
      if (raw) {
        try {
          payload = JSON.parse(raw);
        } catch {
          payload = null;
        }
      }
      if (xhr.status < 200 || xhr.status >= 300) {
        if (payload?.error?.code === "auth_required") {
          redirectToLogin();
          reject(new APIError("登录已失效，正在转到登录页…", xhr.status, "auth_required"));
          return;
        }
        let message = payload?.error?.message || `请求失败（HTTP ${xhr.status}）`;
        if (xhr.status === 413) message = "文件超出大小限制，请压缩或拆分后重试。";
        else if (xhr.status === 429) message = "服务器正在处理其他上传，请稍后重试。";
        else if (xhr.status === 502 || xhr.status === 504) message = "网关超时：上传耗时过长，请稍后重试。";
        reject(new APIError(message, xhr.status, payload?.error?.code || "request_failed"));
        return;
      }
      resolve(payload);
    });
    xhr.addEventListener("error", () => {
      reject(new APIError("网络连接中断，请检查网络后重试。", 0, "network_error"));
    });
    xhr.addEventListener("abort", () => {
      reject(new APIError("上传已取消。", 0, "upload_aborted"));
    });
    xhr.send(formData);
  });
}

let toastTimer = 0;
function toast(message, isError = false) {
  const node = q("#toast");
  if (!node) return;
  clearTimeout(toastTimer);
  node.textContent = message;
  node.className = isError ? "toast is-error" : "toast";
  node.hidden = false;
  toastTimer = window.setTimeout(() => {
    node.hidden = true;
  }, isError ? 6500 : 3800);
}

async function withBusy(button, operation) {
  if (!button) {
    try {
      return await operation();
    } catch (error) {
      reportError(error);
      throw error;
    }
  }
  button.disabled = true;
  try {
    return await operation();
  } catch (error) {
    reportError(error);
    throw error;
  } finally {
    button.disabled = false;
  }
}

function reportError(error) {
  if (error && error.toastShown) return;
  const message = error?.message || String(error || "未知错误");
  toast(message, true);
  if (error && typeof error === "object") {
    try {
      error.toastShown = true;
    } catch {
      /* frozen error objects are fine to report twice */
    }
  }
}

function formatTime(value) {
  if (!value) return "未知时间";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return String(value);
  return date.toLocaleString("zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function formatShortTime(value) {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return String(value);
  return date.toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function formatBytes(value) {
  const bytes = Number(value || 0);
  if (!bytes) return "";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let size = bytes;
  let index = 0;
  while (size >= 1024 && index < units.length - 1) {
    size /= 1024;
    index += 1;
  }
  return `${size >= 10 || index === 0 ? size.toFixed(0) : size.toFixed(1)} ${units[index]}`;
}

function normalizePerformers(movie) {
  if (!Array.isArray(movie?.performers)) return [];
  return movie.performers.map((item) => item?.name || "").filter(Boolean);
}

function movieMetadataList(movie, key) {
  const value = movie?.metadata?.[key];
  return Array.isArray(value) ? value : [];
}

function movieScreenshots(movie) {
  return movieMetadataList(movie, "screenshots")
    .map((value) => safeImageURL(value))
    .filter((value, index, values) => value && values.indexOf(value) === index);
}

function movieTrailerURL(movie) {
  const value = String(movie?.metadata?.trailer_url || "").trim();
  return /^https:\/\/[^/]/i.test(value) ? value : "";
}

function safeImageURL(url) {
  const value = String(url || "").trim();
  if (/^\/covers\/[^/]+$/i.test(value)) return value;
  if (/^\/api\/sehuatang\/image\?url=/i.test(value)) return value;
  if (/^\/api\/movies\/[^/]+\/cover(\?.*)?$/i.test(value)) return value;
  if (/^https:\/\/[^/]/i.test(value)) return value;
  return "";
}

// movieCoverURL always uses the same-origin cover endpoint: the server resolves
// the saved selection and only fetches registered candidates. A version query
// keeps a manual change from being masked by the browser cache.
function movieCoverURL(movie, candidateId = "", version = 0) {
  if (!movie?.id) return safeImageURL(movie?.cover_url);
  const params = new URLSearchParams();
  if (candidateId) params.set("candidate", candidateId);
  if (version) params.set("v", String(version));
  const query = params.toString();
  return `/api/movies/${encodeURIComponent(movie.id)}/cover${query ? `?${query}` : ""}`;
}

function createCover(url, label, className = "cover", fallbackURL = "") {
  const cover = el("div", { className });
  cover.dataset.coverLabel = label || "SECAR";
  const candidates = [safeImageURL(url), ...(Array.isArray(fallbackURL) ? fallbackURL : [fallbackURL])
    .map((value) => safeImageURL(value))]
    .filter((value, index, values) => value && values.indexOf(value) === index);
  if (!candidates.length) {
    cover.append(el("span", { className: "cover-placeholder", text: label || "SECAR" }));
    cover.classList.add("is-empty");
    return cover;
  }
  setCoverSource(cover, candidates[0], label, candidates.slice(1));
  return cover;
}

// setCoverSource fills a cover frame after its URL is known. List cards start
// empty and receive one batch-resolved URL, so a page of cards does not ask the
// proxy about movies that have no usable cover.
function setCoverSource(cover, url, label = "", fallbackURLs = [], eager = false) {
  const candidates = [safeImageURL(url), ...fallbackURLs.map((value) => safeImageURL(value))]
    .filter((value, index, values) => value && values.indexOf(value) === index);
  if (!cover || !candidates.length) return false;
  // Cards may carry an overlay (a rank badge) appended next to the placeholder;
  // replacing the image must not drop it.
  const overlays = Array.from(cover.children).filter((child) => !child.classList?.contains("cover-placeholder"));
  clear(cover);
  cover.classList.remove("is-empty", "is-loaded", "is-pending");
  const image = el("img", { src: candidates[0], alt: "", loading: eager ? "eager" : "lazy" });
  if (eager) image.setAttribute("fetchpriority", "high");
  image.referrerPolicy = "no-referrer";
  let candidateIndex = 0;
  image.addEventListener("load", () => {
    cover.classList.remove("is-empty");
    cover.classList.add("is-loaded");
  });
  image.addEventListener("error", () => {
    candidateIndex += 1;
    if (candidateIndex < candidates.length) {
      image.src = candidates[candidateIndex];
      return;
    }
    image.remove();
    cover.append(el("span", { className: "cover-placeholder", text: cover.dataset.coverLabel || label || "SECAR" }));
    cover.classList.add("is-empty");
    cover.classList.remove("is-loaded");
  });
  cover.append(image);
  for (const overlay of overlays) cover.append(overlay);
  return true;
}

// hydrateMovieCovers resolves every visible card in one API call and only then
// points the image at the proxy. The explicit candidate id keeps each image GET
// on the indexed candidate lookup instead of a movie/candidate/state scan.
async function hydrateMovieCovers(entries) {
  const unique = [];
  const seen = new Set();
  for (const [movie] of entries) {
    if (!movie?.id || seen.has(movie.id)) continue;
    seen.add(movie.id);
    unique.push(movie.id);
    if (unique.length >= 100) break;
  }
  if (!unique.length) return;
  let covers = {};
  try {
    const data = await api(`/api/movies/covers?ids=${encodeURIComponent(unique.join(","))}`);
    covers = data?.covers || {};
  } catch {
    // The batch endpoint is an optimisation; if it is unavailable, let the
    // per-card image route resolve the saved cover rather than showing a blank
    // grid.
    for (const [movie, card] of entries) {
      const cover = card?.querySelector?.(".cover");
      if (cover) setCoverSource(cover, movieCoverURL(movie), movie.normalized_code || "SECAR");
    }
    return;
  }
  let index = 0;
  for (const [movie, card] of entries) {
    const info = covers[movie?.id];
    const cover = card?.querySelector?.(".cover");
    const eager = index < 10;
    index += 1;
    if (!cover || !info?.url) continue;
    // The batch already ordered the candidates. Its fallbacks let a card whose
    // first image fails to decode recover without another API round-trip.
    setCoverSource(cover, info.url, movie.normalized_code || "SECAR", Array.isArray(info.fallbacks) ? info.fallbacks : [], eager);
  }
}

function createMovieCard(movie, rank = 0, reason = "") {
  const performers = normalizePerformers(movie);
  const card = el(
    "article",
    {
      className: "movie-card",
      tabIndex: 0,
      role: "button",
      attrs: { "aria-label": `查看 ${movie.normalized_code || movie.title || "影片"} 详情` },
    },
    createCover("", movie.normalized_code || "SECAR", "cover movie-poster is-empty"),
  );
  if (rank) card.querySelector(".cover").append(el("span", { className: "movie-rank", text: rank }));
  const footer = el(
    "div",
    { className: "movie-footer" },
    el("span", { className: "rating", text: movie.rating ? `★ ${Number(movie.rating).toFixed(1)}` : "" }),
    el("span", { className: "movie-meta", text: movie.release_date || "" }),
  );
  if (movie.normalized_code) {
    const subscribe = el("button", { className: "text-button small-button", type: "button", text: "追片" });
    subscribe.addEventListener("click", (event) => {
      event.stopPropagation();
      quickSubscribeEntity("movie", movie.normalized_code, subscribe).catch(reportError);
    });
    subscribe.addEventListener("keydown", (event) => event.stopPropagation());
    footer.append(subscribe);
  }
  const reasonLine = reason ? el("p", { className: "movie-reason", text: reason }) : null;
  card.append(
    el(
      "div",
      { className: "movie-card-body" },
      el("span", { className: "movie-code", text: movie.normalized_code || "NO CODE" }),
      el("h3", { className: "movie-title", text: movie.title || "未命名影片" }),
      el("div", {
        className: "movie-meta",
        text: [performers.slice(0, 2).join(" · "), movie.maker || ""].filter(Boolean).join(" · "),
      }),
      reasonLine,
      footer,
    ),
  );
  card.addEventListener("click", () => openMovie(movie.id));
  card.addEventListener("keydown", (event) => {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      openMovie(movie.id);
    }
  });
  return card;
}

function renderMovies(container, movies, emptyMessage) {
  if (!container) return;
  clear(container);
  container.className = "movie-grid movie-grid-5";
  if (!Array.isArray(movies) || movies.length === 0) {
    container.append(emptyState(emptyMessage));
    return;
  }
  const entries = [];
  for (const movie of movies) {
    const card = createMovieCard(movie, movie?.rank || 0, movie?.reason || "");
    entries.push([movie, card]);
    container.append(card);
  }
  hydrateMovieCovers(entries).catch(() => {});
}

// recommendationCards keeps the server's per-card reason. The movie payload
// itself stays untouched so a card opened from a recommendation is identical to
// the same card opened from a ranking.
function recommendationCards(payload) {
  return (payload?.recommendations || [])
    .filter((item) => item && item.movie)
    .map((item) => ({ ...item.movie, reason: item.reason || "" }));
}

function collectionAssetLabel(type) {
  return assetTypeLabels[String(type || "").toLowerCase()] || String(type || "资源").toUpperCase();
}

function collectionTypeText(item) {
  const types = (item.resource_types || []).map(collectionAssetLabel);
  return types.length ? types.join(" / ") : "无资源";
}

function collectionMovieStatus(item) {
  if (!item?.movie) return { label: "未匹配", className: "failed" };
  return { label: "已匹配", className: "succeeded" };
}

function collectionResourceStatus(item) {
  const resources = item?.resources || [];
  const types = item?.resource_types || [];
  if (!resources.length) {
    return (item?.image_count || 0) > 0
      ? { label: "图文 · 无下载", className: "warning" }
      : { label: "无资源帖", className: "failed" };
  }
  if (types.length === 1 && types[0] === "external_link") {
    return { label: "仅外链", className: "running" };
  }
  return null;
}

function collectionResolution(item) {
  const movie = item.movie || {};
  const resources = item.resources || [];
  const text = [
    item.post?.title,
    movie.title,
    ...resources.flatMap((resource) => resource.quality || []),
  ].filter(Boolean).join(" ");
  const match = text.match(/(?:^|\W)(8K|4K|2160P|1080P|720P|540P|480P)(?:\W|$)/i);
  return match ? match[1].toUpperCase() : "N/A";
}

function collectionSizeText(item) {
  const total = Number(item.total_size || 0);
  const hint = Number(item.size_hint || 0);
  if (hint && (!total || hint > total)) return `约 ${formatBytes(hint)}`;
  if (!total) return "未知";
  return `${item.size_complete ? "" : "≥ "}${formatBytes(total)}`;
}

function collectionImages(item) {
  const images = (item.post?.images || [])
    .map((value) => {
      const safe = safeImageURL(value);
      if (!safe || safe.startsWith("/")) return safe;
      return `/api/sehuatang/image?url=${encodeURIComponent(safe)}`;
    })
    .filter((value) => value && !collectionIsDecorativeImage(value));
  return images.filter((value, index, values) => values.indexOf(value) === index);
}

function collectionSourceURL(url) {
  const value = String(url || "").trim();
  if (!value.startsWith("/api/sehuatang/image?")) return value;
  try {
    return new URL(value, window.location.origin).searchParams.get("url") || value;
  } catch {
    return value;
  }
}

function collectionIsDecorativeImage(url) {
  const source = collectionSourceURL(url).toLowerCase();
  return source.includes("/static/image/");
}

const collectionCoverCache = new Map();
const collectionCoverPending = new Map();
// A card's primary <img> has usually already fetched images[0]; reuse that
// element for scoring instead of issuing a duplicate request. The card root is
// kept so detached cards stop probing after pagination.
const collectionCoverLoadedImages = new WeakMap();
const collectionCoverProbeRoots = new WeakMap();
const collectionCoverProbeQueue = [];
const collectionCoverProbeLimit = 2;
let collectionCoverProbesActive = 0;

function enqueueCollectionCoverProbe(probe) {
  return new Promise((resolve) => {
    collectionCoverProbeQueue.push({ probe, resolve });
    drainCollectionCoverProbeQueue();
  });
}

function drainCollectionCoverProbeQueue() {
  while (collectionCoverProbesActive < collectionCoverProbeLimit && collectionCoverProbeQueue.length) {
    const job = collectionCoverProbeQueue.shift();
    collectionCoverProbesActive += 1;
    Promise.resolve()
      .then(job.probe)
      .then((value) => job.resolve(value), () => job.resolve(""))
      .finally(() => {
        collectionCoverProbesActive -= 1;
        drainCollectionCoverProbeQueue();
      });
  }
}

function collectionCoverKey(item, images) {
  const post = item.post || {};
  return String(post.id || post.external_id || post.url || images[0] || "");
}

function rememberCollectionCover(key, url) {
  if (!key || !url) return;
  if (!collectionCoverCache.has(key) && collectionCoverCache.size >= 200) {
    collectionCoverCache.delete(collectionCoverCache.keys().next().value);
  }
  collectionCoverCache.set(key, url);
}

function applyCollectionCover(cover, url) {
  if (!cover || !cover.isConnected) return;
  const image = cover.querySelector("img");
  if (!image || !url || image.getAttribute("src") === url) return;
  image.src = url;
}

function loadCollectionCoverImage(url) {
  return new Promise((resolve) => {
    const image = new Image();
    let timer = 0;
    const finish = (value) => {
      if (timer) clearTimeout(timer);
      image.onload = null;
      image.onerror = null;
      resolve(value);
    };
    timer = setTimeout(() => finish(null), 7000);
    image.decoding = "async";
    image.onload = () => finish(image);
    image.onerror = () => finish(null);
    image.src = url;
  });
}

function collectionCoverPixelStats(image) {
  const size = 80;
  const canvas = document.createElement("canvas");
  canvas.width = size;
  canvas.height = size;
  const context = canvas.getContext("2d", { willReadFrequently: true });
  if (!context) return { flat: false, grid: false };
  context.drawImage(image, 0, 0, size, size);
  let pixels;
  try {
    pixels = context.getImageData(0, 0, size, size).data;
  } catch {
    return { flat: false, grid: false };
  }
  const luminance = new Float32Array(size * size);
  let sum = 0;
  let sumSquares = 0;
  for (let index = 0; index < luminance.length; index += 1) {
    const offset = index * 4;
    const value = pixels[offset] * 0.2126 + pixels[offset + 1] * 0.7152 + pixels[offset + 2] * 0.0722;
    luminance[index] = value;
    sum += value;
    sumSquares += value * value;
  }
  const mean = sum / luminance.length;
  const deviation = Math.sqrt(Math.max(0, sumSquares / luminance.length - mean * mean));
  let verticalLines = 0;
  for (let x = 1; x < size; x += 1) {
    let strong = 0;
    for (let y = 0; y < size; y += 1) {
      const index = y * size + x;
      if (Math.abs(luminance[index] - luminance[index - 1]) > 32) strong += 1;
    }
    if (strong >= size * 0.58) verticalLines += 1;
  }
  let horizontalLines = 0;
  for (let y = 1; y < size; y += 1) {
    let strong = 0;
    for (let x = 0; x < size; x += 1) {
      const index = y * size + x;
      if (Math.abs(luminance[index] - luminance[index - size]) > 32) strong += 1;
    }
    if (strong >= size * 0.58) horizontalLines += 1;
  }
  return {
    flat: deviation < 14,
    grid: (verticalLines >= 2 && horizontalLines >= 2) ||
      verticalLines >= 5 || horizontalLines >= 5,
  };
}

function collectionCoverImageScore(image, url) {
  const width = Number(image?.naturalWidth || 0);
  const height = Number(image?.naturalHeight || 0);
  if (!width || !height) return { score: -Infinity, acceptable: false };
  const ratio = width / height;
  const source = collectionSourceURL(url).toLowerCase();
  const stats = collectionCoverPixelStats(image);
  let score = Math.log2(width * height);
  if (ratio >= 0.45 && ratio <= 2.5) score += 4;
  else score -= 6;
  if (width >= 640 && height >= 420) score += 2;
  else if (width < 400 || height < 300) score -= 8;
  if (stats.flat) score -= 14;
  if (stats.grid) score -= 20;
  if (/\.gif(?:$|[?#])/i.test(source)) score -= 1;
  return {
    score,
    acceptable: !stats.flat && !stats.grid &&
      width >= 480 && height >= 300 && ratio >= 0.42 && ratio <= 2.8,
  };
}

async function selectCollectionCover(images) {
  let bestURL = images[0] || "";
  let bestScore = -Infinity;
  const reuse = collectionCoverLoadedImages.get(images) || null;
  const root = collectionCoverProbeRoots.get(images) || null;
  for (const [index, url] of images.slice(0, 3).entries()) {
    // Cancellation, not a scored result: the caller must not cache images[0].
    if (root && !root.isConnected) return "";
    const image = index === 0 && reuse && reuse.complete && reuse.naturalWidth > 0
      ? reuse
      : await loadCollectionCoverImage(url);
    if (!image) continue;
    const result = collectionCoverImageScore(image, url);
    if (result.score > bestScore) {
      bestScore = result.score;
      bestURL = url;
    }
    if (result.acceptable) return url;
  }
  return bestURL;
}

function scheduleCollectionCoverSelection(item, cover, images) {
  if (images.length < 2) return;
  const key = collectionCoverKey(item, images);
  if (!key) return;
  const cached = collectionCoverCache.get(key);
  if (cached) {
    applyCollectionCover(cover, cached);
    return;
  }
  const pending = collectionCoverPending.get(key);
  if (pending) {
    pending.then((url) => applyCollectionCover(cover, url)).catch(() => {});
    return;
  }
  // The card's primary <img> has probably requested images[0] by the time the
  // idle probe runs; score that element instead of a duplicate Image().
  collectionCoverProbeRoots.set(images, cover);
  const task = new Promise((resolve) => {
    const start = () => {
      if (!cover.isConnected) {
        // "" signals a detached cancellation: there is no scored result to
        // cache, so the pool must not remember images[0] for this post.
        resolve("");
        return;
      }
      // At most two cards probe the network at once; the rest queue and are
      // skipped on arrival when their card has been detached meanwhile.
      enqueueCollectionCoverProbe(() => {
        if (!cover.isConnected) return "";
        const existing = cover.querySelector("img");
        if (existing && existing.complete && existing.naturalWidth > 0) {
          collectionCoverLoadedImages.set(images, existing);
        }
        return selectCollectionCover(images);
      }).then(resolve);
    };
    if ("requestIdleCallback" in window) window.requestIdleCallback(start, { timeout: 1200 });
    else setTimeout(start, 100);
  })
    .then((url) => {
      // Only a probe that finished while the card was still mounted is a real
      // result; detached cancellations resolve "" and must never poison the
      // per-post cache with an unscored images[0] fallback.
      if (url && cover.isConnected) rememberCollectionCover(key, url);
      return url;
    })
    .finally(() => collectionCoverPending.delete(key));
  collectionCoverPending.set(key, task);
  task.then((url) => applyCollectionCover(cover, url)).catch(() => {});
}

function collectionCover(item, code) {
  const images = collectionImages(item);
  const movie = item.movie || {};
  const coverURL = safeImageURL(movie.cover_url) || images[0] || "";
  if (!coverURL) {
    const cover = el("div", { className: "cover collection-cover collection-cover-empty" });
    const kinds = (item.resource_types || []).map(collectionAssetLabel).join(" · ") ||
      (Number(item.image_count || 0) > 0 ? "图片帖" : "无资源");
    cover.append(el(
      "div",
      { className: "collection-empty-cover" },
      el("span", { text: code || "无番号" }),
      el("small", { text: kinds }),
    ));
    return cover;
  }
  const cover = createCover(
    coverURL,
    code,
    "cover collection-cover",
    images.filter((url) => url !== coverURL).slice(0, 4),
  );
  if (!safeImageURL(movie.cover_url)) scheduleCollectionCoverSelection(item, cover, images);
  if (images.length) {
    cover.append(el("span", { className: "collection-image-count", text: `${images.length} 图` }));
  }
  return cover;
}

function collectionTypeChips(item) {
  const row = el("div", { className: "collection-resource-chips" });
  const counts = new Map();
  for (const type of item.resource_types || []) counts.set(type, (counts.get(type) || 0) + 1);
  for (const [type, count] of counts) {
    row.append(el("span", {
      className: `resource-chip resource-chip-${String(type).replace(/[^a-z_]/gi, "")}`,
      text: `${collectionAssetLabel(type)}${count > 1 ? ` ×${count}` : ""}`,
    }));
  }
  const imageCount = Number(item.image_count || 0);
  if (imageCount > 0) row.append(el("span", { className: "resource-chip image-chip", text: `图片 ${imageCount}` }));
  if (!row.childElementCount) row.append(el("span", { className: "resource-chip is-empty", text: "无下载资源" }));
  return row;
}

function collectionCopyButton(resource, label = "复制") {
  const button = el("button", { className: "button ghost small-button", type: "button", text: label });
  button.addEventListener("click", (event) => {
    event.stopPropagation();
    withBusy(button, () => copyResourceLink(resource.id)).catch(reportError);
  });
  return button;
}

function collectionDeliveryButton(item, resource, target) {
  const movie = item.movie;
  const capability = target === "qbittorrent"
    ? resource.qbittorrent_capability
    : resource.cd2_capability;
  const label = target === "qbittorrent" ? "QB" : "CD2";
  const button = el("button", {
    className: "button subtle small-button", type: "button", text: label,
    title: capability?.supported ? "" : capability?.reason || "不支持",
  });
  button.disabled = !movie?.id || capability?.supported !== true;
  button.addEventListener("click", (event) => {
    event.stopPropagation();
    withBusy(button, () => deliverResource(movie, resource, target)).catch(reportError);
  });
  return button;
}

function createCollectionCard(item) {
  const post = item.post || {};
  const movie = item.movie || null;
  const resources = item.resources || [];
  const code = movie?.normalized_code || "NO CODE";
  const cover = collectionCover(item, code);
  const card = el(
    "article",
    {
      className: "collection-card",
      tabIndex: 0,
      role: "button",
      attrs: { "aria-label": `查看 ${post.title || "采集结果"} 详情` },
    },
    cover,
  );
  const metaLine = [
    item.source_name || "",
    item.forum_name || post.forum_id || "未标注板块",
    item.thread_type || "",
    post.author || "",
    post.published_at ? formatShortTime(post.published_at) : formatShortTime(post.fetched_at),
  ].filter(Boolean).join(" · ");
  const detailButton = el("button", { className: "button subtle small-button", type: "button", text: "详情" });
  detailButton.addEventListener("click", (event) => {
    event.stopPropagation();
    openCollection(item);
  });
  const actions = el("div", { className: "collection-card-actions" }, detailButton);
  if (resources[0]?.id) {
    actions.append(collectionCopyButton(resources[0], "复制"));
    if (movie?.id) {
      if (resources[0].qbittorrent_capability?.supported) {
        actions.append(collectionDeliveryButton(item, resources[0], "qbittorrent"));
      }
      if (resources[0].cd2_capability?.supported) {
        actions.append(collectionDeliveryButton(item, resources[0], "cd2"));
      }
    }
  }
  card.append(el(
    "div",
    { className: "collection-card-body" },
    el("span", { className: "movie-code", text: code }),
    el("h3", { className: "collection-title", text: post.title || movie?.title || "未命名采集结果", title: post.title || "" }),
    el("p", { className: "collection-card-meta", text: metaLine }),
    collectionTypeChips(item),
    actions,
  ));
  card.addEventListener("click", () => openCollection(item));
  card.addEventListener("keydown", (event) => {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      openCollection(item);
    }
  });
  return card;
}

function renderCollectionStats(stats) {
  const statsNode = q("#collect-results-stats");
  if (!statsNode) return;
  clear(statsNode);
  statsNode.className = "stat-strip";
  const kpis = [
    ["采集帖子", Number(stats.posts || 0).toLocaleString("zh-CN")],
    ["下载资源", Number(stats.resources || 0).toLocaleString("zh-CN")],
    ["图文帖", Number(stats.image_posts || 0).toLocaleString("zh-CN")],
    ["匹配影片", Number(stats.movies || 0).toLocaleString("zh-CN")],
  ];
  for (const [label, value] of kpis) {
    statsNode.append(el("div", { className: "stat-strip-item" }, el("span", { text: label }), el("strong", { text: value })));
  }
}

function fillCollectionSelect(node, options, selected) {
  if (!node) return "";
  clear(node);
  for (const option of options) node.append(el("option", { value: option.value, text: option.label }));
  node.value = Array.from(node.options).some((option) => option.value === selected) ? selected : "";
  return node.value;
}

function renderCollectionFilterOptions(items, availableSources = [], facets = {}) {
  const sourceNode = q("#collect-source-filter");
  if (sourceNode) {
    const sources = new Map();
    for (const source of availableSources) {
      if (source?.id) sources.set(String(source.id), source.name || source.id);
    }
    for (const item of items) {
      if (item.source_id) sources.set(item.source_id, item.source_name || item.source_id);
    }
    const options = [
      { value: "", label: "全部来源" },
      ...[...sources].map(([value, label]) => ({ value, label })),
    ];
    state.collection.source = fillCollectionSelect(sourceNode, options, state.collection.source);
  }
  const forumNode = q("#collect-forum-filter");
  if (forumNode) {
    const previous = state.collection.forum;
    clear(forumNode);
    forumNode.append(el("option", { value: "", text: "全部板块" }));
    const groups = new Map();
    const forums = Array.isArray(facets?.forums) && facets.forums.length
      ? facets.forums
      : items.map((item) => ({
        source_id: item.source_id,
        forum_id: item.post?.forum_id,
        name: item.forum_name,
        group: item.forum_group,
      }));
    for (const forum of forums) {
      const id = forum.forum_id || "";
      if (!id || (state.collection.source && forum.source_id !== state.collection.source)) continue;
      const group = forum.group || "其他";
      if (!groups.has(group)) groups.set(group, new Map());
      groups.get(group).set(`${forum.source_id || ""}:${id}`, forum.name || id);
    }
    for (const [group, forums] of groups) {
      const optgroup = el("optgroup", { label: group });
      for (const [id, name] of forums) optgroup.append(el("option", { value: id, text: name }));
      forumNode.append(optgroup);
    }
    forumNode.value = Array.from(forumNode.options).some((option) => option.value === previous) ? previous : "";
    state.collection.forum = forumNode.value;
  }
  const typeNode = q("#collect-type-filter");
  if (typeNode) {
    const types = new Set();
    for (const type of facets?.resource_types || []) types.add(type);
    for (const item of items) for (const type of item.resource_types || []) types.add(type);
    const options = [
      { value: "", label: "全部资源" },
      ...[...types].sort().map((type) => ({ value: type, label: collectionAssetLabel(type) })),
      { value: "none", label: "无下载资源" },
      { value: "image", label: "有图片" },
    ];
    state.collection.type = fillCollectionSelect(typeNode, options, state.collection.type);
  }
}

function renderCollectionPagination(total, pages, hasMore = false, totalUnknown = false) {
  const node = q("#collect-pagination");
  if (!node) return;
  clear(node);
  if (totalUnknown) {
    const filters = state.collection;
    node.hidden = filters.page <= 1 && !hasMore;
    if (node.hidden) return;
    const previous = el("button", { className: "button ghost small-button", type: "button", text: "上一页" });
    previous.disabled = filters.page <= 1;
    previous.addEventListener("click", () => {
      filters.page = Math.max(1, filters.page - 1);
      loadCollectionResults().catch(reportError);
    });
    const next = el("button", { className: "button ghost small-button", type: "button", text: "下一页" });
    next.disabled = !hasMore;
    next.addEventListener("click", () => {
      if (!filters.hasMore) return;
      // Remember the cursor that fetches the page we are advancing to.
      filters.cursorStack[filters.page] = filters.nextCursor || "";
      filters.page += 1;
      loadCollectionResults().catch(reportError);
    });
    node.append(previous, next, el("span", {
      className: "pagination-meta",
      text: `第 ${filters.page} 页 · ${hasMore ? "还有更多" : "已到末页"}`,
    }));
    return;
  }
  node.hidden = total === 0;
  if (!total) return;
  const filters = state.collection;
  const previous = el("button", { className: "button ghost small-button", type: "button", text: "上一页" });
  previous.disabled = filters.page <= 1;
  previous.addEventListener("click", () => {
    filters.page = Math.max(1, filters.page - 1);
    loadCollectionResults().catch(reportError);
  });
  node.append(previous);
  const start = Math.max(1, Math.min(filters.page - 2, pages - 4));
  const end = Math.min(pages, start + 4);
  for (let page = start; page <= end; page++) {
    const button = el("button", {
      className: page === filters.page ? "button primary small-button" : "button ghost small-button",
      type: "button", text: String(page),
    });
    button.addEventListener("click", () => {
      filters.page = page;
      loadCollectionResults().catch(reportError);
    });
    node.append(button);
  }
  const next = el("button", { className: "button ghost small-button", type: "button", text: "下一页" });
  next.disabled = filters.page >= pages;
  next.addEventListener("click", () => {
    filters.page = Math.min(pages, filters.page + 1);
    loadCollectionResults().catch(reportError);
  });
  node.append(next);
  node.append(el("span", {
    className: "pagination-meta",
    text: `第 ${filters.page} / ${pages} 页 · 共 ${total.toLocaleString("zh-CN")} 帖`,
  }));
}

function applyCollectionFilters() {
  const list = q("#collect-results");
  if (!list) return;
  const filters = state.collection;
  const items = filters.items;
  list.className = "collection-grid";
  clear(list);
  if (!items.length) {
    list.append(state.collection.items.length
      ? emptyState("当前筛选条件下没有结果，试试放宽关键词或切换板块。")
      : collectionEmptyState("还没有采集结果。前往采集页发起手动或定时采集，结果会自动汇聚到这里。"));
  } else {
    for (const item of items) list.append(createCollectionCard(item));
  }
  const summary = q("#collect-filter-summary");
  if (summary) {
    summary.textContent = filters.totalUnknown
      ? `当前第 ${filters.page} 页${filters.hasMore ? "，还有更多结果" : ""}`
      : filters.total
        ? `当前筛选共 ${Number(filters.total || 0).toLocaleString("zh-CN")} 帖`
        : "";
  }
  renderCollectionPagination(filters.total, filters.pages, filters.hasMore, filters.totalUnknown);
}

function renderCollectionResults(data) {
  const items = Array.isArray(data?.items) ? data.items : [];
  state.collection.items = items;
  state.collection.page = Number(data?.page) || 1;
  state.collection.pages = Math.max(1, Number(data?.pages) || 1);
  state.collection.nextCursor = data?.next_cursor || "";
  const rawTotal = Number(data?.total);
  state.collection.totalUnknown = !Number.isFinite(rawTotal) || rawTotal < 0;
  state.collection.total = rawTotal > 0 ? rawTotal : 0;
  state.collection.hasMore = Boolean(data?.has_more);
  state.collection.loaded = true;
  if (!state.collection.sources.length) state.collection.sources = data?.sources || [];
  renderCollectionFilterOptions(items, state.collection.sources, state.collection.facets);
  applyCollectionFilters();
}

function renderCollectionSummary(data) {
  const stats = data?.stats || {};
  state.collection.stats = stats;
  state.collection.sources = data?.sources || [];
  state.collection.facets = data?.facets || { forums: [], resource_types: [] };
  renderCollectionStats(stats);
  renderCollectionFilterOptions(state.collection.items, state.collection.sources, state.collection.facets);
  const meta = q("#collect-results-meta");
  if (meta) {
    meta.textContent = Number(stats.posts || 0)
      ? `共 ${Number(stats.posts || 0).toLocaleString("zh-CN")} 个帖子 · ${Number(stats.resources || 0).toLocaleString("zh-CN")} 个资源，最近采集 ${formatTime(stats.last_captured_at)}`
      : "采集完成后，帖子、番号、图片和资源会直接显示在这里。";
  }
}

function loadCollectionSummary(force = false) {
  const filters = state.collection;
  if (filters.summaryPromise) {
    if (!force || filters.summaryInFlightForced) {
      return filters.summaryPromise;
    }
    filters.summaryLoadedAt = 0;
    filters.summaryGeneration++;
    // Remember that a forced read is owed even when a non-forced request is
    // already in flight; the queued refresh below picks it up.
    filters.summaryForcePending = true;
    // Resolve only after the queued forced refresh runs. The in-flight
    // request's finally() restarts with force when the generation changed,
    // so this chain returns that promise instead of issuing a duplicate.
    return filters.summaryPromise.then(() => {
      if (filters.summaryForcePending) return loadCollectionSummary(true);
      if (filters.summaryPromise) return filters.summaryPromise;
    });
  }
  const shouldRefresh = Boolean(force || filters.summaryForcePending);
  if (shouldRefresh) {
    filters.summaryLoadedAt = 0;
    filters.summaryGeneration++;
  } else if (filters.summaryLoadedAt && Date.now() - filters.summaryLoadedAt < 60000) {
    return Promise.resolve();
  }
  filters.summaryForcePending = false;
  filters.summaryInFlightForced = shouldRefresh;
  const generation = filters.summaryGeneration;
  const summaryURL = shouldRefresh ? "/api/sehuatang/summary?refresh=1" : "/api/sehuatang/summary";
  filters.summaryPromise = api(summaryURL).then((data) => {
    if (generation !== filters.summaryGeneration) return;
    filters.summaryLoadedAt = Date.now();
    filters.summaryAvailable = true;
    renderCollectionSummary(data);
  }).catch((error) => {
    if (!filters.summaryAvailable && generation === filters.summaryGeneration) {
      q("#collect-results-meta").textContent = "统计暂时不可用，可点击刷新重试。";
      const statsNode = q("#collect-results-stats");
      statsNode.className = "stat-strip";
      statsNode.replaceChildren(emptyState("统计读取失败，请稍后刷新。"));
    }
  }).finally(() => {
    filters.summaryPromise = null;
    filters.summaryInFlightForced = false;
    if (generation !== filters.summaryGeneration || filters.summaryForcePending) {
      loadCollectionSummary(Boolean(filters.summaryForcePending));
    }
  });
  return filters.summaryPromise;
}

function startCollectionLoading() {
  const filters = state.collection;
  filters.controller?.abort();
  filters.requestToken++;
  const list = q("#collect-results");
  list.setAttribute("aria-busy", "true");
  q("#collect-pagination").hidden = true;
  if (filters.loaded) {
    list.classList.add("is-updating");
    list.inert = true;
    q("#collect-filter-summary").textContent = "正在更新结果，暂时显示上一次的内容…";
  } else {
    showLoading(list, "正在读取采集结果…");
    q("#collect-filter-summary").textContent = "";
  }
}

function resetCollectionCursor() {
  const filters = state.collection;
  filters.page = 1;
  filters.cursorStack = [""];
  filters.nextCursor = "";
}

async function loadCollectionResults() {
  window.clearTimeout(collectionSearchTimer);
  const list = q("#collect-results");
  const filters = state.collection;
  startCollectionLoading();
  const requestToken = filters.requestToken;
  const controller = new AbortController();
  filters.controller = controller;
  try {
    const params = new URLSearchParams({
      page: String(filters.page),
      page_size: String(filters.pageSize),
      sort: filters.sort,
      summary: "0",
      count: "0",
    });
    if (filters.query.trim()) params.set("q", filters.query.trim());
    let source = filters.source;
    let forum = filters.forum;
    if (forum.includes(":")) {
      const separator = forum.indexOf(":");
      const forumSource = forum.slice(0, separator);
      forum = forum.slice(separator + 1);
      if (!source) source = forumSource;
    }
    if (source) params.set("source", source);
    if (forum) params.set("forum", forum);
    if (filters.type) params.set("type", filters.type);
    if (filters.status) params.set("status", filters.status);
    // Keyset cursor only exists for the default fetched_desc, id order. Other
    // sort modes keep plain page numbers.
    const cursorSort = ["", "fetched", "recent"].includes(String(filters.sort || "").trim().toLowerCase());
    const cursor = cursorSort ? filters.cursorStack[filters.page - 1] || "" : "";
    if (cursor) params.set("cursor", cursor);
    const data = await api(`/api/sehuatang/results?${params.toString()}`, { signal: controller.signal });
    if (requestToken !== filters.requestToken) return;
    renderCollectionResults(data);
  } catch (error) {
    if (requestToken !== filters.requestToken || error.name === "AbortError") return;
    if (filters.loaded) {
      q("#collect-filter-summary").textContent = "结果更新失败，以下是上一次的内容。请点击刷新重试。";
    } else {
      list.className = "collection-grid";
      list.replaceChildren(emptyState(`读取失败：${error.message}`));
      q("#collect-filter-summary").textContent = "请点击刷新重试。";
    }
  } finally {
    if (requestToken === filters.requestToken) {
      filters.controller = null;
      list.classList.remove("is-updating");
      list.removeAttribute("aria-busy");
      list.inert = false;
    }
  }
}

function openCollection(item) {
  q("#collection-drawer-backdrop").hidden = false;
  q("#collection-drawer").hidden = false;
  document.body.classList.add("is-locked");
  renderCollectionDetail(item);
  q("#collection-drawer").scrollTop = 0;
  // The list is a summary payload; the drawer upgrades to the complete stored
  // post through the authenticated detail endpoint when one is available.
  const postID = String(item?.post?.id || "").trim();
  if (!postID) return;
  api(`/api/sehuatang/results/${encodeURIComponent(postID)}`).then((detail) => {
    if (q("#collection-drawer").hidden || !detail?.item) return;
    if (state.collectionDetailRequest !== postID) return;
    renderCollectionDetail(detail.item);
  }).catch(() => {
    /* keep the summary rendering when the detail request fails */
  });
  state.collectionDetailRequest = postID;
}

function closeCollectionDrawer() {
  q("#collection-drawer").hidden = true;
  q("#collection-drawer-backdrop").hidden = true;
  syncBodyLock();
}

function renderCollectionDetail(item) {
  const content = q("#collection-drawer-content");
  clear(content);
  const post = item.post || {};
  const movie = item.movie || null;
  const resources = item.resources || [];
  const images = collectionImages(item);
  const status = collectionMovieStatus(item);
  const resourceStatus = collectionResourceStatus(item);
  const code = movie?.normalized_code || "NO CODE";
  const hero = el("div", { className: "collection-detail-hero" });
  hero.append(collectionCover(item, code));
  const copy = el("div", { className: "detail-copy" });
  copy.append(el(
    "div",
    { className: "collection-detail-flags" },
    el("span", { className: `status-badge ${status.className}`, text: status.label }),
    resourceStatus ? el("span", { className: `status-badge ${resourceStatus.className}`, text: resourceStatus.label }) : false,
    item.source_name ? el("span", { className: "tag", text: item.source_name }) : false,
    el("span", { className: "tag", text: item.forum_name || post.forum_id || "未标注板块" }),
    item.thread_type ? el("span", { className: "tag", text: item.thread_type }) : false,
  ));
  copy.append(el("span", { className: "detail-code", text: code }));
  copy.append(el("h2", { text: post.title || movie?.title || "未命名采集结果" }));
  if (movie?.title && movie.title !== post.title) copy.append(el("p", { className: "detail-description", text: movie.title }));
  // The list payload only carries an excerpt; once the authenticated detail
  // request lands, `body_text` holds the complete stored post text.
  const description = item.body_text || item.excerpt;
  if (description) copy.append(el("p", { className: "detail-description", text: description }));
  if (!movie) {
    copy.append(el("p", { className: "notice is-warn", text: "这个帖子还没有匹配到影片，资源可以直接复制使用。" }));
  }
  const meta = el("div", { className: "meta-grid" });
  for (const [label, value] of [
    ["来源", item.source_name],
    ["大小", collectionSizeText(item)],
    ["分辨率", collectionResolution(item)],
    ["类型", collectionTypeText(item)],
    ["板块", item.forum_name || post.forum_id],
    ["主题", item.thread_type],
    ["作者", post.author],
    ["发帖时间", post.published_at ? formatTime(post.published_at) : ""],
    ["采集时间", post.fetched_at ? formatTime(post.fetched_at) : ""],
    ["资源数量", `${resources.length}`],
    ["图片数量", item.image_count ? `${item.image_count} 张` : ""],
    ["片商", movie?.maker || movie?.publisher || ""],
    ["女优", normalizePerformers(movie).join("、")],
  ]) {
    if (!value) continue;
    meta.append(el("div", { className: "meta-item" }, el("span", { text: label }), el("b", { text: value })));
  }
  if (meta.childElementCount) copy.append(meta);
  const actions = el("div", { className: "detail-actions" });
  if (post.url && /^https:\/\//i.test(post.url)) {
    actions.append(el("a", {
      className: "button ghost", href: post.url, target: "_blank", rel: "noreferrer",
    }, "打开原帖", icon("external")));
  }
  if (movie?.id) {
    const movieButton = el("button", { className: "button primary", type: "button", text: "查看影片详情" });
    movieButton.addEventListener("click", () => {
      closeCollectionDrawer();
      openMovie(movie.id);
    });
    actions.append(movieButton);
  }
  if (resources.length) {
    const copyAll = el("button", { className: "button subtle", type: "button", text: "复制全部链接" });
    copyAll.addEventListener("click", () => withBusy(copyAll, () => copyAllCollectionLinks(resources)).catch(reportError));
    actions.append(copyAll);
  }
  if (actions.childElementCount) copy.append(actions);
  hero.append(copy);
  content.append(hero);

  if (images.length) {
    const gallery = el("section", { className: "detail-section" }, el("h3", { text: `原帖图片（${images.length}）` }));
    const shots = el("div", { className: "collection-gallery" });
    for (const [index, url] of images.entries()) {
      const image = el("img", { src: url, alt: "", loading: "lazy", referrerPolicy: "no-referrer" });
      const shot = el("button", {
        className: "collection-shot", type: "button", "aria-label": `查看第 ${index + 1} 张原帖图片`, "aria-haspopup": "dialog",
      }, image);
      shot.addEventListener("click", () => openImagePreview(images, index, shot, "原帖图片"));
      shots.append(shot);
    }
    gallery.append(shots);
    content.append(gallery);
  }
  const section = el("section", { className: "detail-section" }, el("h3", { text: `采集到的资源（${resources.length}）` }));
  if (!resources.length) {
    section.append(el("p", { className: "notice is-warn", text: collectionEmptyResourceText(item) }));
  } else {
    const list = el("div", { className: "resource-list" });
    for (const resource of resources) list.append(movie ? createResourceCard(movie, resource) : createStandaloneResourceCard(resource));
    section.append(list);
  }
  content.append(section);
  if (javdbSearchEnabled()) {
    const javdbSection = el("section", { className: "detail-section" });
    const head = el("div", { className: "javdb-magnet-head" }, el("h3", { text: "JavDB 补充磁力" }));
    const lookupBtn = el("button", { className: "button subtle small-button", type: "button", text: "查找 JavDB 补充磁力" });
    const body = el("div", { className: "javdb-magnet-body" },
      el("p", { className: "fine-print", text: "按需查询 JavDB 补充磁力，不会自动写入资源池。" }));
    lookupBtn.addEventListener("click", () => withBusy(lookupBtn, async () => {
      clear(body);
      body.append(el("p", { className: "fine-print", text: "正在按需查询 JavDB 补充磁力…" }));
      const data = await api(`/api/movies/${encodeURIComponent(movie.id)}/javdb/magnets`);
      renderJavDBMagnetList(body, movie, data);
    }).catch((error) => {
      clear(body);
      body.append(el("p", { className: "notice is-warn", text: error?.message || "JavDB 查询失败" }));
      reportError(error);
    }));
    head.append(lookupBtn);
    javdbSection.append(head, body);
    content.append(javdbSection);
  }
}

function renderJavDBMagnetList(container, movie, data) {
  clear(container);
  const items = Array.isArray(data?.magnets) ? data.magnets : [];
  if (!items.length) {
    container.append(el("p", { className: "notice is-warn", text: "JavDB 暂未返回可用磁力。" }));
    return;
  }
  const list = el("div", { className: "resource-list" });
  for (const item of items) {
    const meta = el("small");
    const details = [
      item.size_text || formatBytes(item.size_bytes),
      item.published_at || "",
      data?.cached ? "缓存" : "",
    ].filter(Boolean).join(" · ");
    if (details) meta.append(details);
    if (item.hash) {
      if (details) meta.append(" · ");
      meta.append(el("code", { className: "hash", text: `BTIH ${item.hash.slice(0, 12)}…` }));
    }
    const badges = el("div", { className: "javdb-magnet-badges" });
    badges.append(el("span", { className: "tag", text: "JavDB 补充" }));
    if (item.hd) badges.append(el("span", { className: "status-badge succeeded", text: "HD" }));
    if (item.subtitle) badges.append(el("span", { className: "status-badge running", text: "中字" }));
    if (item.already_in_pool) badges.append(el("span", { className: "status-badge", text: "已在资源池" }));

    const copyBtn = el("button", { className: "button subtle small-button", type: "button", text: "复制链接" });
    copyBtn.addEventListener("click", () => withBusy(copyBtn, async () => {
      await copyText(item.uri);
      toast("JavDB 补充磁力已复制");
    }).catch(reportError));

    const qbBtn = el("button", { className: "button primary small-button", type: "button", text: "送往 qB" });
    qbBtn.addEventListener("click", () => withBusy(qbBtn, () => deliverJavDBMagnet(movie, item, "qbittorrent")).catch(reportError));

    const cd2Btn = el("button", { className: "button ghost small-button", type: "button", text: "送往 CD2" });
    cd2Btn.addEventListener("click", () => withBusy(cd2Btn, () => deliverJavDBMagnet(movie, item, "cd2")).catch(reportError));

    list.append(
      el(
        "div",
        { className: "resource-card" },
        el("span", { className: "asset-mark", text: "MAGNET" }),
        el("div", { className: "resource-copy" },
          el("b", { text: item.name || movie.normalized_code || "JavDB 磁力" }),
          badges,
          meta),
        el("div", { className: "resource-actions" }, copyBtn, qbBtn, cd2Btn),
      ),
    );
  }
  container.append(list);
}

async function deliverJavDBMagnet(movie, item, target) {
  const result = await api(`/api/movies/${encodeURIComponent(movie.id)}/javdb/deliver`, {
    method: "POST",
    body: {
      uri: item.uri,
      name: item.name || "",
      size_bytes: Number(item.size_bytes) || 0,
      hd: Boolean(item.hd),
      subtitle: Boolean(item.subtitle),
      published_at: item.published_at || "",
      target,
    },
  });
  const destination = target === "qbittorrent" ? "qBittorrent" : "CloudDrive2";
  if (result?.duplicate) toast(`${destination} 中已存在该资源，未重复提交`);
  else if (result?.added) toast(`已从 JavDB 补充提交到 ${destination}${result.result_path ? `：${result.result_path}` : ""}`);
  else toast(`请求已提交到 ${destination}`);
  if (state.view === "downloads") await loadDeliveries();
}

function collectionEmptyResourceText(item) {
  const images = Number(item.image_count || 0);
  switch (item.forum_kind) {
    case "image":
      return `这是图片帖，已采集 ${images} 张图片，没有可推送的下载资源。`;
    case "literature":
      return "这是文学/文本帖，已保留标题、正文摘要和附件信息，没有磁力或 ED2K 资源。";
    case "discussion":
      return images
        ? `这是讨论/图文帖，已采集 ${images} 张图片，没有可推送的下载资源。`
        : "这是讨论帖，已保留标题、作者和正文摘要，没有可推送的下载资源。";
    default:
      return images
        ? `这个帖子没有解析到可下载资源，但已采集 ${images} 张图片。`
        : "这个帖子没有解析到可用的磁力、种子、ED2K 或附件资源。";
  }
}

async function copyAllCollectionLinks(resources) {
  const links = [];
  for (const resource of resources) {
    const payload = await api(`/api/resources/${encodeURIComponent(resource.id)}/link`);
    if (payload?.link) links.push(payload.link);
  }
  if (!links.length) throw new Error("没有可复制的链接");
  await copyText(links.join("\n"));
  toast(`已复制 ${links.length} 条链接`);
}

function createStandaloneResourceCard(resource) {
  const type = String(resource.asset_type || "").toLowerCase();
  const typeLabel = collectionAssetLabel(type);
  const details = [
    resource.quality?.length ? resource.quality.join(" / ") : "",
    formatBytes(resource.size_bytes) || "大小未知",
    resource.published_at,
    resource.metadata?.provider || "",
  ].filter(Boolean).join(" · ");
  const meta = el("small");
  if (details) meta.append(details);
  if (resource.infohash) {
    if (details) meta.append(" · ");
    meta.append(el("code", { className: "hash", text: `BTIH ${resource.infohash.slice(0, 12)}…` }));
  }
  return el(
    "div",
    { className: "resource-card" },
    el("span", { className: "asset-mark", text: typeLabel }),
    el("div", { className: "resource-copy" }, el("b", { text: resource.name || `${typeLabel} 资源` }), meta),
    el("div", { className: "resource-actions" }, collectionCopyButton(resource, "复制链接")),
  );
}

async function checkHealth() {
  const pill = q("#health-pill");
  if (!pill) return null;
  const label = q("#health-text");
  pill.className = "health-pill is-loading";
  pill.title = "正在检查服务";
  try {
    const response = await fetch("/healthz", { cache: "no-store" });
    if (response.status === 401) {
      redirectToLogin();
      return null;
    }
    const health = await response.json();
    if (!response.ok || health.status !== "ok") throw new Error("degraded");
    pill.className = "health-pill is-ok";
    if (label) label.textContent = health.version ? `v${health.version}` : "v—";
    pill.title = `服务正常 · 版本 ${health.version || "—"} · 数据库 ${health.database} · 迁移 ${health.migration}`;
    return health;
  } catch {
    pill.className = "health-pill is-error";
    pill.title = "健康检查未通过";
    return null;
  }
}

function statePill(label, stateName) {
  return el("span", { className: `mini-state ${stateName}`, text: label });
}

function setReadiness(node, ready, okLabel, fallback) {
  if (!node) return;
  node.className = `mini-state ${ready ? "is-ok" : "is-warn"}`;
  node.textContent = ready ? okLabel : fallback;
}

async function loadDashboard() {
  const [dashboard] = await Promise.allSettled([api("/api/dashboard")]);
  if (dashboard.status === "rejected") throw dashboard.reason;
  renderDashboard(dashboard.value);
}

function renderDashboard(data) {
  state.dashboard = data;
  state.settings = data.integrations;
  state.csrf = data.csrf_token || state.csrf;
  const counts = data.counts || {};
  q("#stat-movies").textContent = Number(counts.movies || 0).toLocaleString("zh-CN");
  q("#stat-resources").textContent = Number(counts.resources || 0).toLocaleString("zh-CN");
  q("#stat-deliveries").textContent = Number(counts.delivery_jobs || 0).toLocaleString("zh-CN");
  q("#stat-posts").textContent = Number(counts.content_posts || 0).toLocaleString("zh-CN");
  const integrations = data.integrations || {};
  setReadiness(q("#ready-avfan"), Boolean(integrations.avfan_cookie_present), "已连接", "未配置");
  setReadiness(q("#ready-sehuatang"), Boolean(integrations.integrated_sources_ready), "就绪", "待配置");
  setReadiness(q("#ready-qb"), Boolean(integrations.qbittorrent_ready), "就绪", "待配置");
  setReadiness(q("#ready-cd2"), Boolean(integrations.cd2_ready), "就绪", "待配置");
  updateOnboarding(integrations);
  syncJavDBVisibility();
  syncEmbyIntegration(Boolean(data.emby_configured));
  renderHomeContent(data.ranking);
}

// The local resource library is SECAR's own database: it must never look like
// an Emby media library. Emby is an optional integration, so its sync controls
// only appear once the server reports that Emby is enabled and configured.
function syncEmbyIntegration(configured) {
  state.embyConfigured = Boolean(configured);
  const section = q("#emby-integration");
  if (section) {
    section.hidden = !state.embyConfigured;
    const button = q("#emby-sync");
    if (button) button.disabled = !state.embyConfigured;
  }
  syncSubscriptionEmbyFields();
}

function javdbEnabled() {
  return Boolean(state.settings?.javdb_enabled);
}

function javdbMetadataEnabled() {
  return javdbEnabled() && Boolean(state.settings?.javdb_metadata);
}

function javdbSearchEnabled() {
  return javdbEnabled() && Boolean(state.settings?.javdb_search);
}

function javdbRankingEnabled() {
  return javdbEnabled() && Boolean(state.settings?.javdb_ranking);
}

function javdbAppReady() {
  return javdbEnabled() && Boolean(state.settings?.javdb_app_ready);
}

function syncJavDBVisibility() {
  const searchAllowed = javdbSearchEnabled();
  const rankingAllowed = javdbRankingEnabled();
  const searchBtn = q("#search-mode-javdb");
  if (searchBtn) searchBtn.hidden = !searchAllowed;
  if (!searchAllowed && state.searchMode === "javdb") {
    state.searchMode = "local";
    if (state.discoverKind === "search") state.discoverKind = "local";
  }
  const sourceSwitch = q("#discover-source-switch");
  if (sourceSwitch) sourceSwitch.hidden = !rankingAllowed;
  if (!rankingAllowed && state.discoverSource === "javdb") {
    state.discoverSource = "avfan";
    if (state.discoverKind === "javdb_ranking") state.discoverKind = state.rankingKind || "hot_24h";
  }
  const subOptWeb = q("#sub-opt-javdb-search");
  if (subOptWeb) {
    subOptWeb.hidden = !searchAllowed;
    subOptWeb.disabled = !searchAllowed;
  }
  const subOptApp = q("#sub-opt-javdb-api-search");
  const appSubAllowed = searchAllowed && javdbAppReady();
  if (subOptApp) {
    subOptApp.hidden = !appSubAllowed;
    subOptApp.disabled = !appSubAllowed;
  }
  const subKind = q("#subscription-kind");
  // Never rewrite the kind of a subscription being edited: the operator may
  // only be changing its name, and the saved type must survive even while a
  // source is temporarily unavailable.
  if (subKind && subKind.selectedOptions?.[0]?.disabled && !state.editingSubscriptionId) {
    subKind.value = "avfan_ranking";
  }
  syncSearchModeUI();
}

function updateOnboarding(integrations) {
  const banner = q("#onboarding-banner");
  if (!banner) return;
  const missing = [];
  if (!integrations.avfan_cookie_present) missing.push("AVFan");
  if (!integrations.integrated_sources_ready) missing.push("SeHuaTang");
  if (!integrations.qbittorrent_ready) missing.push("qBittorrent");
  if (!integrations.cd2_ready) missing.push("CloudDrive2");
  const dismissed = localStorage.getItem("secar.onboarding.dismissed") === "1";
  banner.hidden = !missing.length || dismissed;
  if (missing.length) q("#onboarding-text").textContent = `${missing.join("、")} 尚未配置，先连好这些服务再开始。`;
}

async function renderHomeContent(ranking = null) {
  const container = q("#home-grid");
  if (!container) return;
  for (const button of qAll("#home-segments [data-home-segment]")) {
    button.classList.toggle("is-active", button.dataset.homeSegment === state.homeSegment);
  }
  if (state.homeSegment === "hot") {
    const entries = ranking?.entries || state.dashboard?.ranking?.entries || [];
    const movies = entries
      .filter((entry) => entry?.movie)
      .slice(0, 10)
      .map((entry) => ({ ...entry.movie, rank: entry.rank || 0 }));
    renderMovies(container, movies, "还没有榜单数据。点击“一键同步榜单”开始。");
    return;
  }
  if (state.homeSegment === "recommend") {
    showLoading(container, "正在计算推荐…");
    try {
      const data = await api("/api/recommendations?limit=10");
      const movies = recommendationCards(data);
      renderMovies(container, movies, "还没有可推荐的影片，先同步榜单或推送一部影片。");
    } catch (error) {
      renderMovies(container, [], error.message);
    }
    return;
  }
  showLoading(container, "正在读取最新采集…");
  try {
    const data = await api("/api/sehuatang/results?page=1&page_size=8&summary=0&count=0");
    const items = (data.items || []).slice(0, 8);
    clear(container);
    container.className = "collection-grid";
    if (!items.length) {
      container.append(emptyState("还没有采集到可展示的帖子。去采集页发起采集。"));
      return;
    }
    for (const item of items) container.append(createCollectionCard(item));
  } catch (error) {
    clear(container);
    container.className = "collection-grid";
    container.append(emptyState(error.message));
  }
}

let detailMovieId = "";
let imagePreviewURLs = [];
let imagePreviewIndex = 0;
async function openMovie(id) {
  if (!id) return;
  detailMovieId = id;
  const backdrop = q("#movie-dialog");
  const content = q("#movie-detail");
  backdrop.hidden = false;
  document.body.classList.add("is-locked");
  clear(content);
  content.append(el("p", { className: "loading-block", text: "正在读取影片与资源…" }));
  try {
    const [data, embyData, coverData] = await Promise.all([
      api(`/api/movies/${encodeURIComponent(id)}/resources`),
      api(`/api/movies/${encodeURIComponent(id)}/emby`).catch(() => ({ items: [] })),
      api(`/api/movies/${encodeURIComponent(id)}/cover/candidates`).catch(() => null),
    ]);
    if (detailMovieId !== id) return;
    renderMovieDetail(data.movie, data.resources || [], Boolean(data.emby_in_library), embyData.items || [], coverData);
    api(`/api/movies/${encodeURIComponent(id)}/view`, {
      method: "POST",
      body: { event_type: "view", source: "console" },
    }).catch(() => {});
  } catch (error) {
    if (detailMovieId !== id) return;
    clear(content);
    content.append(el("p", { className: "notice is-warn", text: error.message }));
  }
}

function closeMovie() {
  detailMovieId = "";
  cancelDetailCover();
  if (q("#cover-dialog")?.open) q("#cover-dialog").close();
  q("#image-preview-dialog").close();
  q("#movie-dialog").hidden = true;
  syncBodyLock();
}

let coverDialogMovie = null;
let coverDialogView = null;
let coverDialogChoice = "";
let coverDialogPreviewToken = 0;
let coverDialogReady = false;
// coverDialogGeneration changes whenever the panel is opened or closed, so a
// response that started in an earlier session can never repaint or close a
// dialog that was reopened for the same movie.
let coverDialogGeneration = 0;

function coverStatusLabel(status) {
  switch (status) {
    case "ready": return "已加载";
    case "failed": return "加载失败";
    case "local": return "本地旧封面";
    case "empty": return "暂无封面";
    default: return "待加载";
  }
}

function coverDimensions(candidate) {
  return candidate?.width && candidate?.height ? `${candidate.width}×${candidate.height}` : "尺寸待读取";
}

function coverDialogStillOpen(movieId, dialog) {
  return Boolean(coverDialogMovie && coverDialogMovie.id === movieId && dialog?.open);
}

async function openCoverDialog(movie) {
  if (!movie?.id) return;
  const generation = ++coverDialogGeneration;
  coverDialogMovie = movie;
  coverDialogView = null;
  coverDialogChoice = "";
  coverDialogReady = false;
  coverDialogPreviewToken += 1;
  const dialog = q("#cover-dialog");
  q("#cover-dialog-status").textContent = "正在读取封面候选…";
  q("#cover-confirm").disabled = true;
  q("#cover-restore-auto").disabled = true;
  q("#cover-preview-meta").textContent = "";
  const previewFrame = q("#cover-preview-frame");
  clear(previewFrame);
  previewFrame.append(el("p", { className: "cover-loading", text: "正在加载当前封面…" }));
  const list = q("#cover-candidate-list");
  clear(list);
  list.append(el("p", { className: "fine-print", text: "正在加载候选…" }));
  dialog.showModal();
  try {
    const view = await api(`/api/movies/${encodeURIComponent(movie.id)}/cover/candidates`);
    if (generation !== coverDialogGeneration || !coverDialogStillOpen(movie.id, dialog)) return;
    renderCoverDialog(view);
  } catch (error) {
    if (generation !== coverDialogGeneration || !coverDialogStillOpen(movie.id, dialog)) return;
    q("#cover-dialog-status").textContent = error?.message || "读取封面候选失败";
    clear(list);
    list.append(el("p", { className: "notice is-warn", text: "候选读取失败，可稍后重试；原有封面不会被修改。" }));
  }
}

function renderCoverDialog(view) {
  coverDialogView = view;
  coverDialogChoice = "";
  coverDialogReady = false;
  coverDialogPreviewToken += 1;
  const list = q("#cover-candidate-list");
  clear(list);
  q("#cover-confirm").disabled = true;
  q("#cover-restore-auto").disabled = !view?.manual;
  q("#cover-dialog-status").textContent = view?.candidates?.length
    ? `共 ${view.candidates.length} 个候选 · 已保存：${view.saved_source_label || "来源未知"}（${view.manual ? "手动" : "自动"}）`
    : "没有可用的封面候选。";
  if (view?.display_url) {
    const previewFrame = q("#cover-preview-frame");
    const image = el("img", { src: view.display_url, alt: "当前封面预览", referrerPolicy: "no-referrer" });
    image.addEventListener("load", () => {
      if (image.naturalWidth && image.naturalHeight) {
        q("#cover-preview-meta").textContent =
          `当前显示：${view.display_source_label || "来源未知"} · ${image.naturalWidth}×${image.naturalHeight}`;
      }
    });
    image.addEventListener("error", () => {
      clear(previewFrame);
      previewFrame.append(el("p", { className: "cover-preview-error", text: "当前封面暂不可用，可在右侧选择其他候选。" }));
    });
    clear(previewFrame);
    previewFrame.append(image);
    q("#cover-preview-meta").textContent = `当前显示：${view.display_source_label || "来源未知"} · ${coverStatusLabel(view.display_status)}`;
  }
  if (!view?.candidates?.length) {
    list.append(el("p", { className: "notice is-warn", text: "暂无可选封面。可先刷新封面候选，或导入包含封面的记录。" }));
    return;
  }
  for (const candidate of view.candidates) {
    const item = el("button", {
      className: "cover-candidate", type: "button",
      attrs: { "aria-pressed": candidate.selected ? "true" : "false", "data-candidate-id": candidate.id },
    });
    item.classList.toggle("is-current", Boolean(candidate.current));
    const thumb = el("span", { className: "cover-candidate-thumb" });
    const detail = el("small", {
      text: `${coverDimensions(candidate)} · ${candidate.manual_only ? "仅手动可用" : coverStatusLabel(candidate.status)}`,
    });
    const image = el("img", { src: candidate.thumbnail_url, alt: "", loading: "lazy", referrerPolicy: "no-referrer" });
    image.addEventListener("load", () => {
      item.classList.add("is-ready");
      if (image.naturalWidth && image.naturalHeight) {
        candidate.width = image.naturalWidth;
        candidate.height = image.naturalHeight;
        detail.textContent = `${image.naturalWidth}×${image.naturalHeight} · ${candidate.manual_only ? "仅手动可用" : "已加载"}`;
      }
    });
    image.addEventListener("error", () => {
      thumb.classList.add("is-failed");
      thumb.replaceChildren(el("span", { className: "cover-placeholder", text: "加载失败" }));
      detail.textContent = "这张候选暂时无法加载";
      if (coverDialogChoice === candidate.id) {
        coverDialogReady = false;
        q("#cover-confirm").disabled = true;
        q("#cover-dialog-status").textContent = "这张候选无法加载，未做任何保存。";
      }
    });
    thumb.append(image);
    const copy = el("span", { className: "cover-candidate-copy" },
      el("b", { text: candidate.source_label || "来源未知" }), detail);
    const badges = el("span", { className: "cover-candidate-badges" });
    if (candidate.selected) badges.append(el("span", { className: "cover-badge is-saved", text: "已保存" }));
    if (candidate.current) badges.append(el("span", { className: "cover-badge", text: "当前显示" }));
    item.append(thumb, copy, badges);
    item.addEventListener("click", () => previewCoverCandidate(candidate, item));
    list.append(item);
  }
}

function previewCoverCandidate(candidate, trigger) {
  const token = ++coverDialogPreviewToken;
  coverDialogChoice = candidate.id;
  coverDialogReady = false;
  q("#cover-confirm").disabled = true;
  for (const item of qAll("#cover-candidate-list .cover-candidate")) {
    item.setAttribute("aria-pressed", item === trigger ? "true" : "false");
  }
  const previewFrame = q("#cover-preview-frame");
  const image = el("img", { src: candidate.thumbnail_url, alt: `封面候选预览：${candidate.source_label}`, referrerPolicy: "no-referrer" });
  image.addEventListener("load", () => {
    if (token !== coverDialogPreviewToken || coverDialogChoice !== candidate.id) return;
    coverDialogReady = true;
    q("#cover-confirm").disabled = false;
    const size = image.naturalWidth && image.naturalHeight ? ` · ${image.naturalWidth}×${image.naturalHeight}` : "";
    q("#cover-preview-meta").textContent = `预览：${candidate.source_label}${size}（未保存）`;
    q("#cover-dialog-status").textContent = "预览中，尚未保存。";
  });
  image.addEventListener("error", () => {
    if (token !== coverDialogPreviewToken || coverDialogChoice !== candidate.id) return;
    thumbFailed(trigger);
    clear(previewFrame);
    previewFrame.append(el("p", { className: "cover-preview-error", text: "这张候选无法加载，未做任何保存。" }));
    q("#cover-preview-meta").textContent = `预览：${candidate.source_label} · 加载失败（未保存）`;
    q("#cover-dialog-status").textContent = "这张候选无法加载，未做任何保存。";
  });
  clear(previewFrame);
  previewFrame.append(image);
  q("#cover-preview-meta").textContent = `预览：${candidate.source_label} · ${coverDimensions(candidate)}（未保存）`;
  q("#cover-dialog-status").textContent = "预览加载中…";
}

function thumbFailed(trigger) {
  const thumb = trigger?.querySelector?.(".cover-candidate-thumb");
  if (!thumb) return;
  thumb.classList.add("is-failed");
  thumb.replaceChildren(el("span", { className: "cover-placeholder", text: "加载失败" }));
}

async function refreshCoverDialogAfterConflict(movieId, dialog) {
  if (!coverDialogStillOpen(movieId, dialog)) return;
  q("#cover-dialog-status").textContent = "封面已被其他操作更新，正在刷新候选…";
  try {
    const view = await api(`/api/movies/${encodeURIComponent(movieId)}/cover/candidates`);
    if (!coverDialogStillOpen(movieId, dialog)) return;
    renderCoverDialog(view);
    q("#cover-dialog-status").textContent = "候选已刷新，请重新选择。";
  } catch {
    q("#cover-dialog-status").textContent = "候选刷新失败，请关闭后重新打开。";
  }
}

async function confirmCoverSelection() {
  if (!coverDialogMovie || !coverDialogChoice || !coverDialogReady) return;
  const movieId = coverDialogMovie.id;
  const candidateId = coverDialogChoice;
  const dialog = q("#cover-dialog");
  const version = coverDialogView ? coverDialogView.version : undefined;
  const confirm = q("#cover-confirm");
  const restore = q("#cover-restore-auto");
  const keepDetail = detailMovieId === movieId;
  const generation = coverDialogGeneration;
  confirm.disabled = true;
  restore.disabled = true;
  q("#cover-dialog-status").textContent = "正在保存封面选择…";
  try {
    const view = await api(`/api/movies/${encodeURIComponent(movieId)}/cover/select`, {
      method: "POST",
      body: { candidate_id: candidateId, version },
    });
    if (coverDialogMovie?.id !== movieId) return;
    if (generation === coverDialogGeneration) {
      if (dialog.open) dialog.close();
      toast("封面已保存");
    } else if (coverDialogStillOpen(movieId, dialog)) {
      // The panel was closed and reopened while the save was in flight. Update
      // that newer session instead of closing it as if it were the old one.
      coverDialogView = view;
      renderCoverDialog(view);
      q("#cover-dialog-status").textContent = "封面已保存";
    } else {
      toast("封面已保存");
    }
    coverDialogView = view;
    if (keepDetail && detailMovieId === movieId) await openMovie(movieId);
  } catch (error) {
    if (coverDialogMovie?.id !== movieId) return;
    if (error?.status === 409) {
      await refreshCoverDialogAfterConflict(movieId, dialog);
      return;
    }
    if (generation !== coverDialogGeneration) {
      reportError(error);
      return;
    }
    q("#cover-dialog-status").textContent = error?.message || "保存失败，原有封面未改变";
    confirm.disabled = !coverDialogReady;
    restore.disabled = !coverDialogView?.manual;
    reportError(error);
  }
}

async function restoreAutomaticCover() {
  if (!coverDialogMovie) return;
  const movieId = coverDialogMovie.id;
  const dialog = q("#cover-dialog");
  const version = coverDialogView ? coverDialogView.version : undefined;
  const keepDetail = detailMovieId === movieId;
  const generation = coverDialogGeneration;
  const restore = q("#cover-restore-auto");
  const confirm = q("#cover-confirm");
  restore.disabled = true;
  confirm.disabled = true;
  q("#cover-dialog-status").textContent = "正在恢复自动封面…";
  try {
    await api(`/api/movies/${encodeURIComponent(movieId)}/cover/auto`, { method: "POST", body: { version } });
    if (coverDialogMovie?.id !== movieId) return;
    if (generation === coverDialogGeneration) {
      if (dialog.open) dialog.close();
    }
    toast("已恢复自动封面");
    if (keepDetail && detailMovieId === movieId) await openMovie(movieId);
  } catch (error) {
    if (coverDialogMovie?.id !== movieId) return;
    if (error?.status === 409) {
      await refreshCoverDialogAfterConflict(movieId, dialog);
      return;
    }
    if (generation !== coverDialogGeneration) {
      reportError(error);
      return;
    }
    q("#cover-dialog-status").textContent = error?.message || "恢复自动封面失败";
    restore.disabled = !coverDialogView?.manual;
    confirm.disabled = !coverDialogReady;
    reportError(error);
  }
}

function openImagePreview(urls, index, trigger, title = "图片预览") {
  imagePreviewURLs = urls;
  imagePreviewIndex = index;
  q("#image-preview-title").textContent = title;
  q("#image-preview-prev").hidden = urls.length < 2;
  q("#image-preview-next").hidden = urls.length < 2;
  renderImagePreview();
  trigger.focus({ preventScroll: true });
  q("#image-preview-dialog").showModal();
}

function renderImagePreview() {
  const description = `第 ${imagePreviewIndex + 1} 张，共 ${imagePreviewURLs.length} 张`;
  q("#image-preview-position").textContent = description;
  const message = el("p", { role: "status", text: "正在加载图片…" });
  const image = el("img", { alt: description, hidden: true, decoding: "async", referrerPolicy: "no-referrer" });
  image.addEventListener("load", () => {
    message.hidden = true;
    image.hidden = false;
  });
  image.addEventListener("error", () => {
    message.textContent = "这张图片加载失败。";
  });
  q("#image-preview-frame").replaceChildren(message, image);
  image.src = imagePreviewURLs[imagePreviewIndex];
}

function stepImagePreview(offset) {
  const total = imagePreviewURLs.length;
  if (total < 2) return;
  imagePreviewIndex = (imagePreviewIndex + offset + total) % total;
  renderImagePreview();
}

let detailMovie = null;
let detailCoverView = null;

function coverLabelFromSource(source) {
  switch (String(source || "").toLowerCase()) {
    case "avfan":
    case "avbase": return "AVFan";
    case "javdb":
    case "javdbapi": return "JavDB";
    case "sehuatang": return "色花堂";
    case "agaghhh":
    case "x1080": return "x1080";
    case "momo": return "导入";
    case "import": return "导入";
    case "collection": return "采集";
    case "screenshot": return "剧照";
    default: return "来源未知";
  }
}

let detailCoverAbort = null;
let detailCoverObjectURL = "";
let detailCoverToken = 0;

// cancelDetailCover aborts an in-flight poster download and releases the blob
// the previous detail page displayed. A stale response must never paint over a
// newly opened movie.
function cancelDetailCover() {
  detailCoverToken += 1;
  if (detailCoverAbort) {
    detailCoverAbort.abort();
    detailCoverAbort = null;
  }
  if (detailCoverObjectURL) {
    URL.revokeObjectURL(detailCoverObjectURL);
    detailCoverObjectURL = "";
  }
}

// waitForCoverImage resolves only after the browser has decoded the image
// source. fetch() resolving does not mean the bytes are displayable: a truncated
// body, an unsupported decoder or the CSP image policy can still fail here.
function waitForCoverImage(url) {
  return new Promise((resolve, reject) => {
    const image = el("img", { src: url, alt: "当前封面" });
    image.referrerPolicy = "no-referrer";
    image.addEventListener("load", () => resolve(image), { once: true });
    image.addEventListener("error", () => reject(new Error("cover image cannot be displayed")), { once: true });
  });
}

// loadDetailCover fetches the cover once and uses that same response for the
// displayed image, the source line and the "original" preview. The server
// reports the candidate that actually produced the bytes, so a fallback cannot
// leave the original pointing at the failed first choice. "Loaded" is set only
// after the image decoder accepts the bytes; a failed automatic choice then
// walks the remaining usable candidates before showing a placeholder.
async function loadDetailCover(movie, view, cover, sourceNode, coverButton) {
  cancelDetailCover();
  const token = detailCoverToken;
  const controller = new AbortController();
  detailCoverAbort = controller;
  cover.classList.add("is-pending");
  clear(cover);
  cover.append(el("span", { className: "cover-loading", text: "封面加载中…" }));
  coverButton.disabled = true;
  coverButton.dataset.originalUrl = "";
  const stale = () => token !== detailCoverToken || detailMovie?.id !== movie.id;

  const fetchCover = async (candidateId) => {
    const response = await fetch(movieCoverURL(movie, candidateId, view?.version || 0), {
      credentials: "same-origin",
      cache: "no-store",
      signal: controller.signal,
    });
    if (!response.ok) throw new Error("cover unavailable");
    const blob = await response.blob();
    const objectURL = URL.createObjectURL(blob);
    try {
      await waitForCoverImage(objectURL);
    } catch (error) {
      URL.revokeObjectURL(objectURL);
      throw error;
    }
    return { response, objectURL };
  };

  // The server's own choice first, then a bounded set of the remaining
  // candidates. Candidates already known to have failed are not retried here;
  // after the failure TTL the list marks them usable again.
  const attempts = [""];
  for (const candidate of Array.isArray(view?.candidates) ? view.candidates : []) {
    const id = String(candidate?.id || "");
    if (!id || attempts.includes(id)) continue;
    if (candidate.manual_only && id !== view?.saved_candidate_id) continue;
    if (candidate.status === "failed" && id !== view?.saved_candidate_id) continue;
    attempts.push(id);
    if (attempts.length >= 4) break;
  }

  let lastError = null;
  for (const candidateId of attempts) {
    if (stale()) return;
    try {
      const loaded = await fetchCover(candidateId);
      if (stale()) {
        URL.revokeObjectURL(loaded.objectURL);
        return;
      }
      if (detailCoverObjectURL) URL.revokeObjectURL(detailCoverObjectURL);
      detailCoverObjectURL = loaded.objectURL;
      cover.classList.remove("is-pending", "is-empty");
      cover.classList.add("is-loaded");
      clear(cover);
      const image = el("img", { src: loaded.objectURL, alt: "当前封面" });
      image.referrerPolicy = "no-referrer";
      cover.append(image);
      coverButton.dataset.originalUrl = loaded.objectURL;
      coverButton.disabled = false;
      const source = coverLabelFromSource(loaded.response.headers.get("X-Cover-Source"));
      // The header names the candidate that produced these exact bytes. Compare
      // it with the saved selection: a fallback can land on another candidate
      // from the same site, where comparing source labels alone would look
      // identical even though the displayed and saved images differ.
      const actualCandidate = String(loaded.response.headers.get("X-Cover-Candidate") || "");
      const savedCandidate = String(view?.saved_candidate_id || "");
      const differsFromSaved = Boolean(actualCandidate && savedCandidate && actualCandidate !== savedCandidate);
      const fallback = loaded.response.headers.get("X-Cover-Fallback") === "1";
      const saved = view?.saved_source_label || "";
      if (sourceNode) {
        if (differsFromSaved) {
          sourceNode.textContent = `当前显示：${source}（与已保存候选不同） · 已保存：${saved || "来源未知"}`;
        } else if (fallback && saved && saved !== source) {
          sourceNode.textContent = `当前显示：${source}（候选暂不可用） · 已保存：${saved}`;
        } else if (view) {
          sourceNode.textContent = `封面：${source} · ${view.manual ? "手动选择" : "自动选择"}`;
        } else {
          sourceNode.textContent = `封面：${source}`;
        }
      }
      return;
    } catch (error) {
      if (error?.name === "AbortError" || stale()) return;
      lastError = error;
    }
  }
  if (lastError) {
    cover.classList.remove("is-pending", "is-loaded");
    cover.classList.add("is-empty");
    clear(cover);
    cover.append(el("span", { className: "cover-placeholder", text: movie.normalized_code || "SECAR" }));
    coverButton.dataset.originalUrl = "";
    coverButton.disabled = true;
    if (sourceNode) {
      sourceNode.textContent = view?.display_status === "empty"
        ? "暂无封面，可在“更换封面”中选择候选"
        : `封面暂不可用 · 已保存：${view?.saved_source_label || "来源未知"}`;
    }
  }
}

function renderMovieDetail(movie, resources, embyInLibrary = false, embyItems = [], coverView = null) {
  detailMovie = movie;
  detailCoverView = coverView;
  const content = q("#movie-detail");
  clear(content);
  const performers = normalizePerformers(movie);
  const hero = el("div", { className: "detail-hero" });

  const poster = el("div", { className: "detail-poster" });
  const coverNode = el("div", { className: "cover detail-cover movie-poster is-pending" },
    el("span", { className: "cover-loading", text: "封面加载中…" }));
  coverNode.dataset.coverLabel = movie.normalized_code || "SECAR";
  const coverButton = el("button", {
    className: "detail-poster-open",
    type: "button",
    "aria-label": "查看当前封面原图",
    "aria-haspopup": "dialog",
    disabled: "",
  }, coverNode);
  coverButton.addEventListener("click", () => {
    const url = coverButton.dataset.originalUrl || "";
    if (!url) return;
    openImagePreview([url], 0, coverButton, "封面原图");
  });
  poster.append(coverButton);
  const coverSourceNode = el("p", { className: "detail-cover-source", text: "封面加载中…", role: "note" });
  poster.append(coverSourceNode);

  const copy = el("div", { className: "detail-copy" });
  const codeRow = el("div", { className: "detail-code-row" });
  codeRow.append(el("span", { className: "detail-code", text: movie.normalized_code || "NO CODE" }));
  const copyCode = el("button", { className: "icon-button tiny", type: "button", title: "复制番号", "aria-label": "复制番号" }, icon("copy"));
  copyCode.addEventListener("click", () => withBusy(copyCode, async () => {
    await copyText(movie.normalized_code || "");
    toast("番号已复制");
  }).catch(reportError));
  codeRow.append(copyCode);
  if (embyInLibrary) codeRow.append(el("span", { className: "status-badge succeeded", text: "Emby 已入库" }));
  for (const item of embyItems) {
    const label = item.version_label || "未识别";
    const parts = [label];
    if (item.resolution) parts.push(item.resolution);
    if (item.is_strm) parts.push("STRM");
    codeRow.append(el("span", { className: "status-badge", text: parts.join(" · ") }));
  }
  copy.append(codeRow);
  copy.append(el("h2", { id: "dialog-title", text: movie.title || "未命名影片" }));
  if (movie.rating) {
    copy.append(el("p", { className: "detail-rating", text: `★ ${Number(movie.rating).toFixed(1)}${movie.rating_count ? ` · ${movie.rating_count} 人评分` : ""}` }));
  }
  const meta = el("div", { className: "meta-grid" });
  for (const [label, value] of [
    ["发行日期", movie.release_date],
    ["片商", movie.maker || movie.publisher],
    ["系列", movie.series],
    ["时长", movie.duration_minutes ? `${movie.duration_minutes} 分钟` : ""],
    ["资源数量", `${resources.length}`],
  ]) {
    if (!value) continue;
    meta.append(el("div", { className: "meta-item" }, el("span", { text: label }), el("b", { text: value })));
  }
  if (meta.childElementCount) copy.append(meta);

  const actions = el("div", { className: "detail-actions" });
  const subscribeThis = el("button", { className: "button primary", type: "button", text: "追片 / 订阅此片" });
  subscribeThis.addEventListener("click", () => quickSubscribeEntity("movie", movie.normalized_code, subscribeThis).catch(reportError));
  actions.append(subscribeThis);
  const changeCover = el("button", { className: "button subtle", type: "button", text: "更换封面", "aria-haspopup": "dialog" });
  changeCover.addEventListener("click", () => openCoverDialog(movie).catch(reportError));
  actions.append(changeCover);

  const more = el("details", { className: "popover-menu detail-more" });
  more.append(el("summary", { className: "button subtle popover-trigger" }, el("span", { text: "更多" }), icon("chevron-down", "icon caret")));
  const morePanel = el("div", { className: "popover-menu-panel" });
  const addMore = (child) => { if (child) morePanel.append(child); };
  if (movie.maker || movie.publisher) {
    const maker = el("button", { className: "menu-item", type: "button", text: `订阅片商 · ${movie.maker || movie.publisher}` });
    maker.addEventListener("click", () => quickSubscribeEntity("maker", movie.maker || movie.publisher, maker).catch(reportError));
    addMore(maker);
  }
  if (movie.series) {
    const series = el("button", { className: "menu-item", type: "button", text: `订阅系列 · ${movie.series}` });
    series.addEventListener("click", () => quickSubscribeEntity("series", movie.series, series).catch(reportError));
    addMore(series);
  }
  if (javdbMetadataEnabled()) {
    const enrichBtn = el("button", { className: "menu-item", type: "button", text: "从 JavDB 补全资料" });
    enrichBtn.addEventListener("click", () => withBusy(enrichBtn, async () => {
      const res = await api(`/api/movies/${encodeURIComponent(movie.id)}/enrich/javdb`, { method: "POST", body: {} });
      const filledCount = Array.isArray(res?.filled_fields) ? res.filled_fields.length : 0;
      toast(filledCount > 0 ? `已从 JavDB 补全 ${filledCount} 项空缺资料` : "主源资料已完整，没有可补全的空缺字段");
      await openMovie(movie.id);
    }).catch(reportError));
    addMore(enrichBtn);
  }
  if (movie.url && /^https:\/\//i.test(movie.url)) {
    const isJavDB = /javdb/i.test(movie.url);
    addMore(el("a", { className: "menu-item", href: movie.url, target: "_blank", rel: "noreferrer" },
      el("span", { text: isJavDB ? "打开 JavDB" : "打开 AVFan" }), icon("external")));
  }
  if (morePanel.childElementCount) {
    more.append(morePanel);
    actions.append(more);
  }
  copy.append(actions);
  hero.append(poster, copy);
  content.append(hero);

  content.append(renderDetailDescription(movie));
  content.append(renderDetailPerformers(movie, performers));
  content.append(renderDetailTags(movie));

  const trailerURL = movieTrailerURL(movie);
  if (trailerURL) {
    const trailerSection = el("section", { className: "detail-section" }, el("h3", { text: "预告片" }));
    const player = el("video", {
      className: "detail-trailer",
      attrs: { controls: "", preload: "metadata", playsinline: "" },
    });
    player.src = trailerURL;
    if (movie.cover_url) player.poster = movieCoverURL(movie, "", coverView?.version || 0);
    player.referrerPolicy = "no-referrer";
    trailerSection.append(player);
    content.append(trailerSection);
  }
  const screenshots = movieScreenshots(movie);
  if (screenshots.length) {
    const gallery = el(
      "section",
      { className: "detail-section" },
      el("h3", { text: `剧照预览（${screenshots.length}）` }),
    );
    const grid = el("div", { className: "detail-gallery" });
    for (const [index, url] of screenshots.entries()) {
      const image = el("img", { src: url, alt: "", loading: "lazy", referrerPolicy: "no-referrer" });
      const shot = el("button", {
        className: "detail-shot", type: "button", "aria-label": `查看第 ${index + 1} 张剧照`, "aria-haspopup": "dialog",
      }, image);
      shot.addEventListener("click", () => openImagePreview(screenshots, index, shot, "剧照预览"));
      grid.append(shot);
    }
    gallery.append(grid);
    content.append(gallery);
  }
  const section = el("section", { className: "detail-section" }, el("h3", { text: `关联资源（${resources.length}）` }));
  if (resources.length === 0) {
    const goPool = el("button", { className: "button subtle", type: "button", text: "去资源池按此番号筛选" });
    goPool.addEventListener("click", () => {
      closeMovie();
      state.collection.query = movie.normalized_code || "";
      q("#collect-search").value = state.collection.query;
      resetCollectionCursor();
      navigate("pool");
    });
    section.append(el("p", { className: "notice is-warn", text: "这部影片还没有关联资源。" }), goPool);
  } else {
    const list = el("div", { className: "resource-list" });
    for (const resource of resources) list.append(createResourceCard(movie, resource));
    section.append(list);
  }
  content.append(section);
  if (javdbSearchEnabled()) {
    const javdbSection = el("section", { className: "detail-section" });
    const head = el("div", { className: "javdb-magnet-head" }, el("h3", { text: "JavDB 补充磁力" }));
    const lookupBtn = el("button", { className: "button subtle small-button", type: "button", text: "查找 JavDB 补充磁力" });
    const body = el("div", { className: "javdb-magnet-body" },
      el("p", { className: "fine-print", text: "按需查询 JavDB 补充磁力，不会自动写入资源池。" }));
    lookupBtn.addEventListener("click", () => withBusy(lookupBtn, async () => {
      clear(body);
      body.append(el("p", { className: "fine-print", text: "正在按需查询 JavDB 补充磁力…" }));
      const data = await api(`/api/movies/${encodeURIComponent(movie.id)}/javdb/magnets`);
      renderJavDBMagnetList(body, movie, data);
    }).catch((error) => {
      clear(body);
      body.append(el("p", { className: "notice is-warn", text: error?.message || "JavDB 查询失败" }));
      reportError(error);
    }));
    head.append(lookupBtn);
    javdbSection.append(head, body);
    content.append(javdbSection);
  }
  void loadDetailCover(movie, coverView, coverNode, coverSourceNode, coverButton);
}

function renderDetailDescription(movie) {
  const text = String(movie.description || "").trim();
  const section = el("section", { className: "detail-section detail-description-section" }, el("h3", { text: "简介" }));
  if (!text) {
    section.append(el("p", { className: "detail-description is-empty", text: "暂无简介。" }));
    return section;
  }
  const paragraph = el("p", { className: "detail-description is-clamped", text });
  const toggle = el("button", { className: "text-button detail-description-toggle", type: "button", text: "展开简介", hidden: true, attrs: { "aria-expanded": "false" } });
  toggle.addEventListener("click", () => {
    const expanded = paragraph.classList.toggle("is-expanded");
    paragraph.classList.toggle("is-clamped", !expanded);
    toggle.textContent = expanded ? "收起简介" : "展开简介";
    toggle.setAttribute("aria-expanded", expanded ? "true" : "false");
  });
  section.append(paragraph, toggle);
  requestAnimationFrame(() => measureDescriptionOverflow(paragraph, toggle));
  return section;
}

// measureDescriptionOverflow decides whether the 4-line clamp actually hides
// text. A hidden clone is measured at the same width because scrollHeight is
// unreliable under -webkit-line-clamp. It runs again on resize so the toggle
// tracks real overflow instead of the first rendered width.
function measureDescriptionOverflow(paragraph, toggle) {
  if (!paragraph || !toggle || !paragraph.isConnected) return;
  const probe = paragraph.cloneNode(true);
  probe.classList.remove("is-clamped", "is-expanded");
  probe.classList.add("is-measuring");
  probe.style.width = `${paragraph.clientWidth}px`;
  paragraph.parentElement.append(probe);
  const lineHeight = Number.parseFloat(getComputedStyle(paragraph).lineHeight) || 22;
  const overflows = probe.getBoundingClientRect().height > lineHeight * 4 + 2;
  probe.remove();
  const expanded = paragraph.classList.contains("is-expanded");
  toggle.hidden = !overflows && !expanded;
  if (!expanded) paragraph.classList.toggle("is-clamped", overflows);
}

function renderDetailPerformers(movie, performers) {
  if (!performers.length) return document.createComment("no-performers");
  const section = el("section", { className: "detail-section" }, el("h3", { text: `演员（${performers.length}）` }));
  const row = el("div", { className: "performer-row" });
  const extra = el("div", { className: "performer-row", hidden: true });
  const limit = 8;
  performers.forEach((name, index) => {
    const chip = el("span", { className: "performer-chip" });
    const filter = el("button", { className: "tag tag-button performer-name", type: "button", text: name });
    filter.addEventListener("click", () => searchLocalFromDetail(name));
    const subscribe = el("button", {
      className: "performer-subscribe", type: "button", text: "订阅",
      title: `订阅演员 · ${name}`, "aria-label": `订阅演员 · ${name}`,
    });
    subscribe.addEventListener("click", () => quickSubscribeEntity("actor", name, subscribe).catch(reportError));
    chip.append(filter, subscribe);
    (index < limit ? row : extra).append(chip);
  });
  section.append(row);
  if (extra.childElementCount) {
    const toggle = el("button", { className: "text-button performer-toggle", type: "button", text: `显示全部 ${performers.length} 位演员`, attrs: { "aria-expanded": "false" } });
    toggle.addEventListener("click", () => {
      extra.hidden = !extra.hidden;
      toggle.textContent = extra.hidden ? `显示全部 ${performers.length} 位演员` : "收起演员";
      toggle.setAttribute("aria-expanded", extra.hidden ? "false" : "true");
    });
    section.append(extra, toggle);
  }
  return section;
}

function renderDetailTags(movie) {
  const tags = Array.isArray(movie.tags) ? movie.tags.filter(Boolean) : [];
  if (!tags.length) return document.createComment("no-tags");
  const section = el("section", { className: "detail-section" }, el("h3", { text: "标签" }));
  const row = el("div", { className: "tag-row" });
  const extra = el("div", { className: "tag-row", hidden: true });
  const limit = 10;
  tags.forEach((tag, index) => (index < limit ? row : extra).append(filterTag(tag)));
  section.append(row);
  if (extra.childElementCount) {
    const toggle = el("button", { className: "text-button tag-toggle", type: "button", text: `展开全部 ${tags.length} 个标签`, attrs: { "aria-expanded": "false" } });
    toggle.addEventListener("click", () => {
      extra.hidden = !extra.hidden;
      toggle.textContent = extra.hidden ? `展开全部 ${tags.length} 个标签` : "收起标签";
      toggle.setAttribute("aria-expanded", extra.hidden ? "false" : "true");
    });
    section.append(extra, toggle);
  }
  return section;
}

function filterTag(value) {
  const tag = el("button", { className: "tag tag-button", type: "button", text: value });
  tag.addEventListener("click", () => searchLocalFromDetail(value));
  return tag;
}

function searchLocalFromDetail(query) {
  closeMovie();
  closeCollectionDrawer();
  state.searchMode = "local";
  state.discoverKind = "search";
  q("#search-input").value = query;
  syncSearchModeUI();
  navigate("discover");
}

function createResourceCard(movie, resource) {
  const type = String(resource.asset_type || "").toLowerCase();
  const typeLabel = type === "torrent_file" ? "TORRENT" : type.toUpperCase();
  const details = [
    resource.quality?.length ? resource.quality.join(" / ") : "",
    formatBytes(resource.size_bytes),
    resource.published_at,
  ].filter(Boolean).join(" · ");
  const meta = el("small");
  if (details) meta.append(details);
  if (resource.infohash) {
    if (details) meta.append(" · ");
    meta.append(el("code", { className: "hash", text: `BTIH ${resource.infohash.slice(0, 12)}…` }));
  }
  const actions = el("div", { className: "resource-actions" });
  const copyButton = el("button", { className: "button subtle small-button", type: "button", text: "复制链接" });
  copyButton.addEventListener("click", () => withBusy(copyButton, () => copyResourceLink(resource.id)).catch(reportError));
  actions.append(copyButton);
  const qbSupported = resource.qbittorrent_capability?.supported === true;
  const qbButton = el("button", {
    className: "button primary small-button", type: "button", text: "送往 qB",
    title: qbSupported ? "" : resource.qbittorrent_capability?.reason || "不支持",
  });
  qbButton.disabled = !qbSupported;
  qbButton.addEventListener("click", () => withBusy(qbButton, () => deliverResource(movie, resource, "qbittorrent")).catch(reportError));
  actions.append(qbButton);
  const cd2Supported = resource.cd2_capability?.supported === true;
  const cd2Button = el("button", {
    className: "button ghost small-button", type: "button", text: "送往 CD2",
    title: cd2Supported ? "" : resource.cd2_capability?.reason || "不支持",
  });
  cd2Button.disabled = !cd2Supported;
  cd2Button.addEventListener("click", () => withBusy(cd2Button, () => deliverResource(movie, resource, "cd2")).catch(reportError));
  actions.append(cd2Button);
  return el(
    "div",
    { className: "resource-card" },
    el("span", { className: "asset-mark", text: typeLabel }),
    el("div", { className: "resource-copy" },
      el("b", { text: resource.name || `${typeLabel} 资源` }),
      meta),
    actions,
  );
}

async function copyResourceLink(resourceId) {
  const payload = await api(`/api/resources/${encodeURIComponent(resourceId)}/link`);
  if (!payload?.link) throw new Error("链接不可用");
  await copyText(payload.link);
  toast(`${String(payload.asset_type || "资源").toUpperCase()} 链接已复制`);
}

async function copyText(value) {
  if (navigator.clipboard && window.isSecureContext) {
    await navigator.clipboard.writeText(value);
    return;
  }
  const textarea = el("textarea", { value, className: "sr-only" });
  textarea.setAttribute("readonly", "");
  document.body.append(textarea);
  textarea.select();
  const copied = document.execCommand("copy");
  textarea.remove();
  if (!copied) throw new Error("浏览器未允许复制，请打开链接后手动复制");
}

async function deliverResource(movie, resource, target) {
  const result = await api("/api/delivery", {
    method: "POST",
    body: { movie_id: movie.id, resource_id: resource.id, target, apply: true },
  });
  const destination = target === "qbittorrent" ? "qBittorrent" : "CloudDrive2";
  if (result?.duplicate) toast(`${destination} 中已存在该资源，未重复提交`);
  else if (result?.added) toast(`已提交到 ${destination}${result.result_path ? `：${result.result_path}` : ""}`);
  else toast(`请求已提交到 ${destination}`);
  if (state.view === "downloads") await loadDeliveries();
}

async function loadRankings() {
  const container = q("#ranking-grid");
  q("#search-count").textContent = "";
  showLoading(container, "正在读取榜单…");
  try {
    const pages = Math.max(1, Number(q("#ranking-pages")?.value) || 1);
    const data = await api(`/api/rankings/latest?kind=${encodeURIComponent(state.rankingKind)}&pages=${pages}`);
    const ranking = data.ranking;
    if (!ranking) {
      q("#ranking-meta").textContent = "尚未同步";
      renderMovies(container, [], "还没有这个榜单的数据，点击“更新当前榜单”开始同步。");
      return;
    }
    const pageLabel = ranking.pages > 1 ? ` · ${ranking.pages} 页` : "";
    q("#ranking-meta").textContent = `${ranking.entries?.length || 0} 条${pageLabel} · ${formatTime(ranking.captured_at)}`;
    const movies = (ranking.entries || [])
      .filter((entry) => entry?.movie)
      .map((entry) => ({ ...entry.movie, rank: entry.rank || 0 }));
    renderMovies(container, movies, "这个榜单暂时没有条目。");
  } catch (error) {
    q("#ranking-meta").textContent = "";
    renderMovies(container, [], error.message);
  }
}

async function syncRanking(kind, pages, enrich, button) {
  await withBusy(button, async () => {
    const task = await api("/api/rankings/sync", {
      method: "POST",
      body: { kind, pages: Number(pages) || 1, enrich: Boolean(enrich) },
    });
    toast(kind === "all" ? "四类榜单更新任务已启动" : "榜单更新任务已启动");
    await refreshTasks();
    highlightTask(task.id);
  });
}

function currentJavDBRankingKind() {
  if (state.javdbCategory === "top250") {
    return state.javdbYear && state.javdbYear !== "all" ? `top250_${state.javdbYear}` : "top250_all";
  }
  return `${state.javdbCategory || "censored"}_${state.javdbPeriod || "daily"}`;
}

async function loadJavDBRankings() {
  const container = q("#ranking-grid");
  q("#search-count").textContent = "";
  showLoading(container, "正在读取 JavDB 榜单…");
  try {
    const kind = currentJavDBRankingKind();
    const data = await api(`/api/javdb/rankings/latest?kind=${encodeURIComponent(kind)}&pages=1`);
    const ranking = data.ranking;
    if (!ranking) {
      q("#ranking-meta").textContent = "尚未同步";
      renderMovies(container, [], "还没有这个 JavDB 榜单的数据，点击“更新当前榜单”手动同步（不会后台自动抓取）。");
      return;
    }
    q("#ranking-meta").textContent = `${ranking.entries?.length || 0} 条 · ${formatTime(ranking.captured_at)}`;
    const movies = (ranking.entries || [])
      .filter((entry) => entry?.movie)
      .map((entry) => ({ ...entry.movie, rank: entry.rank || 0 }));
    renderMovies(container, movies, "这个 JavDB 榜单暂时没有条目。");
  } catch (error) {
    q("#ranking-meta").textContent = "";
    renderMovies(container, [], error.message);
  }
}

async function syncJavDBRanking(button) {
  await withBusy(button, async () => {
    const task = await api("/api/javdb/rankings/sync", {
      method: "POST",
      body: { kind: currentJavDBRankingKind(), pages: 1 },
    });
    toast("JavDB 榜单更新任务已启动");
    await refreshTasks();
    highlightTask(task.id);
  });
}

function renderMoviesWithJavDBFallback(container, movies, emptyMessage, query) {
  renderMovies(container, movies, emptyMessage);
  if ((!Array.isArray(movies) || movies.length === 0) && query && javdbSearchEnabled()) {
    const emptyNode = container.querySelector(".empty-state");
    if (emptyNode) {
      const btn = el("button", { className: "button subtle", type: "button", text: "尝试用 JavDB 搜索" });
      btn.addEventListener("click", () => {
        state.searchMode = "javdb";
        state.discoverKind = "search";
        q("#search-input").value = query;
        syncSearchModeUI();
        runSearch();
      });
      emptyNode.append(btn);
    }
  }
}

async function loadSearch() {
  const input = q("#search-input");
  const query = input.value.trim();
  const container = q("#ranking-grid");
  showLoading(container, "正在搜索本地片库…");
  try {
    const data = await api(`/api/search?q=${encodeURIComponent(query)}&limit=60`);
    q("#search-count").textContent = `${data.movies?.length || 0} 个结果`;
    q("#ranking-meta").textContent = query ? `本地搜索：${query}` : "本地片库";
    renderMoviesWithJavDBFallback(
      container,
      data.movies || [],
      query ? "本地片库没有匹配结果。切换到“远程 AVFan”或 JavDB 补充搜索再试。" : "本地片库还是空的，先同步榜单或远程搜索。",
      query,
    );
  } catch (error) {
    showLoading(container, error.message);
  }
}

async function runSearch() {
  if (state.searchMode === "local") {
    state.discoverKind = "local";
    syncDiscoverKindUI();
    return loadSearch();
  }
  const query = q("#search-input").value.trim();
  if (!query) {
    toast("远程搜索需要输入关键词", true);
    return;
  }
  if (state.searchMode === "javdb") {
    const container = q("#ranking-grid");
    const token = ++state.searchToken;
    state.discoverKind = "search";
    syncDiscoverKindUI();
    showLoading(container, "正在从 JavDB 补充搜索…");
    q("#search-count").textContent = "";
    q("#ranking-meta").textContent = `JavDB 补充搜索：${query}`;
    try {
      const data = await api(`/api/javdb/search?q=${encodeURIComponent(query)}&limit=20`);
      if (token !== state.searchToken) return;
      const movies = data.movies || [];
      q("#search-count").textContent = `${movies.length} 个 JavDB 结果`;
      q("#ranking-meta").textContent = `JavDB 补充搜索：${query}${data.cached ? " · 缓存命中" : ""}`;
      renderMovies(container, movies, "JavDB 没有返回匹配结果。");
    } catch (error) {
      if (token !== state.searchToken) return;
      renderMovies(container, [], error.message);
      toast(error.message, true);
    }
    return;
  }
  const enrich = q("#search-enrich").checked;
  const container = q("#ranking-grid");
  const token = ++state.searchToken;
  clear(container);
  container.className = "task-list";
  const card = el("article", { className: "task-card" });
  const copy = el("div", {}, el("span", { className: "status-badge running", text: "远程搜索" }));
  const progress = progressBar(5, "progress-bar task-progress");
  const message = el("p", { text: "正在提交搜索…" });
  copy.append(progress, message);
  card.append(copy);
  container.append(card);
  q("#search-count").textContent = "";
  q("#ranking-meta").textContent = `远程搜索：${query}`;
  state.discoverKind = "search";
  try {
    const task = await api("/api/search", {
      method: "POST",
      body: { query, enrich, limit: enrich ? 12 : 30 },
    });
    card.append(el("div", { className: "task-actions" }, taskLogButton(task)));
    await waitForSearchTask(task.id, token, query);
  } catch (error) {
    if (token !== state.searchToken) return;
    renderMovies(container, [], error.message);
    toast(error.message, true);
  }
}

async function waitForSearchTask(taskId, token, query = "") {
  const container = q("#ranking-grid");
  while (token === state.searchToken) {
    const task = await api(`/api/tasks/${encodeURIComponent(taskId)}`);
    const card = container.querySelector(".task-card");
    if (card) {
      card.querySelector(".status-badge").textContent = taskStateLabels[task.state] || task.state;
      card.querySelector(".task-progress i").style.width = `${Math.max(5, Number(task.progress) || 0)}%`;
      card.querySelector("p").textContent = `${taskDisplayMessage(task.message) || "处理中"} ${task.progress || 0}%`;
    }
    if (task.state === "succeeded") {
      const movies = task.result?.movies || [];
      q("#search-count").textContent = `${movies.length} 个远程结果`;
      renderMoviesWithJavDBFallback(container, movies, "AVFan 没有返回匹配结果。", query);
      if (task.result?.warnings?.length) toast(`搜索完成，但有 ${task.result.warnings.length} 条详情加载失败`, false);
      else toast(`远程搜索完成，共 ${movies.length} 条`);
      return;
    }
    if (task.state === "failed" || task.state === "canceled") {
      const message = taskErrorMessage(task.error, task.kind);
      renderMovies(container, [], message);
      toast(message, true);
      return;
    }
    await sleep(1200);
  }
}

function sleep(milliseconds) {
  return new Promise((resolve) => window.setTimeout(resolve, milliseconds));
}

async function loadRecommendations() {
  const container = q("#ranking-grid");
  showLoading(container, "正在计算推荐…");
  state.discoverKind = "recommend";
  try {
    const data = await api("/api/recommendations?limit=30");
    const movies = recommendationCards(data);
    q("#ranking-meta").textContent = "以成功推送历史为主要依据";
    q("#search-count").textContent = `${movies.length} 个推荐`;
    renderMovies(container, movies, "还没有可推荐的影片，先同步榜单或推送一部影片。");
  } catch (error) {
    renderMovies(container, [], error.message);
  }
}

async function loadDiscover() {
  syncSearchModeUI();
  if (state.discoverSource === "javdb" && state.discoverKind === "javdb_ranking" && javdbRankingEnabled()) {
    await loadJavDBRankings();
    return;
  }
  if (state.discoverKind === "recommend") {
    await loadRecommendations();
    return;
  }
  if (state.discoverKind === "local") {
    await loadSearch();
    return;
  }
  if (state.discoverKind === "search") {
    const query = q("#search-input").value.trim();
    if (state.searchMode === "remote") {
      if (query) await runSearch();
      else {
        q("#ranking-meta").textContent = "远程 AVFan";
        q("#search-count").textContent = "";
        renderMovies(q("#ranking-grid"), [], "输入关键词后按回车开始远程搜索。");
      }
    } else if (state.searchMode === "javdb") {
      if (query) await runSearch();
      else {
        q("#ranking-meta").textContent = "远程 JavDB（辅助搜索）";
        q("#search-count").textContent = "";
        renderMovies(q("#ranking-grid"), [], "输入关键词后按回车开始 JavDB 补充搜索。");
      }
    } else {
      await loadSearch();
    }
    return;
  }
  state.rankingKind = state.discoverKind;
  await loadRankings();
}

function syncSearchModeUI() {
  for (const button of qAll("#search-mode [data-search-mode]")) {
    button.classList.toggle("is-active", button.dataset.searchMode === state.searchMode);
  }
  const enrich = q("#enrich-wrap");
  if (enrich) enrich.hidden = state.searchMode !== "remote";
  for (const button of qAll("#quick-search-mode [data-quick-mode]")) {
    button.classList.toggle("is-active", button.dataset.quickMode === state.quickMode);
  }
  syncDiscoverKindUI();
}

function syncDiscoverKindUI() {
  const inJavDBRanking = javdbRankingEnabled() && state.discoverSource === "javdb" && state.discoverKind === "javdb_ranking";
  for (const button of qAll("#discover-source-switch [data-discover-source]")) {
    button.classList.toggle("is-active", button.dataset.discoverSource === (inJavDBRanking ? "javdb" : "avfan"));
  }
  const avfanKinds = q("#discover-kinds");
  if (avfanKinds) avfanKinds.hidden = inJavDBRanking;
  for (const button of qAll("#discover-kinds [data-kind]")) {
    button.classList.toggle("is-active", button.dataset.kind === state.discoverKind);
  }
  const javdbControls = q("#javdb-ranking-controls");
  if (javdbControls) javdbControls.hidden = !inJavDBRanking;
  for (const button of qAll("#javdb-ranking-categories [data-javdb-category]")) {
    button.classList.toggle("is-active", button.dataset.javdbCategory === state.javdbCategory);
  }
  const periodSelect = q("#javdb-ranking-period");
  if (periodSelect) {
    periodSelect.value = state.javdbPeriod;
    periodSelect.hidden = state.javdbCategory === "top250";
  }
  const yearSelect = q("#javdb-ranking-year");
  if (yearSelect) {
    yearSelect.value = state.javdbYear;
    yearSelect.hidden = state.javdbCategory !== "top250";
  }
  const rankingTools = q("#discover-tools");
  const isRanking = !inJavDBRanking && ["hot_24h", "hot_7d", "hot_30d", "fanza_ranking"].includes(state.discoverKind);
  if (rankingTools) rankingTools.hidden = !isRanking;
  const syncJavdbBtn = q("#sync-javdb-ranking");
  if (syncJavdbBtn) syncJavdbBtn.hidden = !inJavDBRanking;
}

async function loadDeliveries() {
  const table = q("#delivery-table");
  if (!table) return;
  table.replaceChildren(el("tr", {}, el("td", { className: "empty-cell", colSpan: 7, text: "正在读取…" })));
  try {
    const data = await api("/api/deliveries?limit=200");
    state.deliveries = data.deliveries || [];
    renderDeliveries();
  } catch (error) {
    table.replaceChildren(el("tr", {}, el("td", { className: "empty-cell", colSpan: 7, text: error.message })));
  }
}

function renderDeliveries() {
  const table = q("#delivery-table");
  if (!table) return;
  clear(table);
  const filter = state.deliveryFilter;
  const target = state.deliveryTargetFilter;
  const jobs = state.deliveries.filter((job) => {
    if (target && deliveryTargetKey(job.target_id) !== target) return false;
    if (filter === "active") return ["pending", "submitted", "downloading"].includes(job.state);
    if (filter === "completed") return ["completed", "skipped_duplicate"].includes(job.state);
    if (filter === "failed") return job.state === "failed";
    return true;
  });
  if (!jobs.length) {
    table.append(el("tr", {}, el("td", {
      className: "empty-cell", colSpan: 7,
      text: state.deliveries.length ? "当前筛选下没有投递记录。" : "还没有投递记录。",
    })));
    return;
  }
  for (const job of jobs) table.append(createDeliveryRow(job));
}

function deliveryTargetLabel(targetID) {
  return deliveryTargetKey(targetID) === "qbittorrent" ? "qBittorrent" : "CloudDrive2";
}

function deliveryTargetKey(targetID) {
  const target = String(targetID || "").trim().toLowerCase();
  return target === "qbittorrent" || target === "qb" ? "qbittorrent" : "cd2";
}

function createDeliveryRow(job) {
  const targetLabel = deliveryTargetLabel(job.target_id);
  const status = el("span", {
    className: `status-badge ${job.state}`,
    text: deliveryStateLabels[job.state] || job.state,
  });
  const actions = el("div", { className: "row-actions" });
  const action = el("button", { className: "text-button", type: "button", text: "刷新" });
  action.addEventListener("click", () => withBusy(action, async () => {
    const updated = await api(`/api/deliveries/${encodeURIComponent(job.id)}/refresh`, { method: "POST", body: {} });
    status.className = `status-badge ${updated.state}`;
    status.textContent = deliveryStateLabels[updated.state] || updated.state;
    toast("投递状态已刷新");
  }).catch(reportError));
  actions.append(action);
  if (job.state === "failed") {
    const retry = el("button", { className: "text-button", type: "button", text: "重试" });
    retry.addEventListener("click", () => withBusy(retry, async () => {
      const result = await api(`/api/deliveries/${encodeURIComponent(job.id)}/retry`, { method: "POST", body: {} });
      const next = result?.job?.state || "pending";
      status.className = `status-badge ${next}`;
      status.textContent = deliveryStateLabels[next] || next;
      toast(`已重新提交${result?.duplicate ? "：任务已存在" : result?.added ? "并添加成功" : ""}`);
      await loadDeliveries();
    }).catch(reportError));
    actions.append(retry);
  }
  const movieCell = el("td", {});
  if (job.movie_id) {
    const link = el("button", { className: "text-button code-link", type: "button", text: job.movie_code || "NO CODE" });
    link.addEventListener("click", () => openMovie(job.movie_id));
    movieCell.append(link, el("small", { text: job.movie_title || "" }));
  } else {
    movieCell.append(el("strong", { text: job.movie_code || "NO CODE" }), el("small", { text: job.movie_title || "" }));
  }
  return el(
    "tr",
    {},
    movieCell,
    el("td", {}, el("span", { className: "tag", text: targetLabel })),
    el("td", {}, el("span", { text: String(job.asset_type || "").toUpperCase() }), el("small", { text: job.name || "" })),
    el("td", {}, status),
    el("td", {}, el("span", { className: "path", text: job.save_path || "—" })),
    el("td", {}, el("span", { text: formatTime(job.updated_at) })),
    el("td", {}, actions),
  );
}

async function loadTaskCenter() {
  const runningContainer = q("#task-running-list");
  const recentContainer = q("#task-recent-list");
  showLoading(runningContainer, "正在读取任务…");
  showLoading(recentContainer, "正在读取任务…");
  try {
    const data = await api("/api/tasks?limit=100");
    state.tasks = data.tasks || [];
    renderTaskCenter();
    state.lastRunning = state.tasks.filter((task) => task.state === "running").length;
  } catch (error) {
    for (const container of [runningContainer, recentContainer]) {
      container.className = "task-list";
      clear(container);
      container.append(emptyState(error.message));
    }
  }
}

async function loadDownloads() {
  await loadDeliveries();
}

function renderTaskCenter() {
  const tasks = state.tasks || [];
  const running = tasks.filter((task) => task.state === "running");
  const filter = state.taskStateFilter;
  const kind = state.taskKindFilter;
  const settled = tasks.filter((task) => task.state !== "running");
  const recent = settled.filter((task) => {
    if (kind && task.kind !== kind) return false;
    if (filter) return task.state === filter;
    return true;
  });
  const summary = q("#task-summary");
  if (summary) {
    const failed = settled.filter((task) => task.state === "failed").length;
    const completed = settled.filter((task) => task.state === "succeeded").length;
    const signature = JSON.stringify([running.length, completed, failed]);
    if (summary.dataset.summarySignature !== signature) {
      summary.dataset.summarySignature = signature;
      clear(summary);
      summary.append(
        taskSummaryChip("进行中", running.length, "running"),
        taskSummaryChip("已完成", completed, "succeeded"),
        taskSummaryChip("失败", failed, failed ? "failed" : "muted"),
      );
    }
  }
  const runningCount = q("#task-running-count");
  if (runningCount) runningCount.textContent = running.length ? `${running.length} 个任务执行中` : "";
  renderTaskList(q("#task-running-list"), running, false, "当前没有执行中的任务。");
  renderTaskList(q("#task-recent-list"), recent, false, filter || kind ? "当前筛选下没有任务。" : "还没有已结束的任务。");
}

function taskSummaryChip(label, value, tone) {
  return el("div", { className: `task-summary-chip is-${tone}` },
    el("strong", { text: String(value) }),
    el("span", { text: label }));
}

async function loadRules() {
  syncRuleTabs();
  if (state.ruleTab === "subscription") return loadSubscriptions();
  if (state.ruleTab === "push") return loadPushRules();
  if (state.ruleTab === "archive") return loadArchiveRules();
  if (state.ruleTab === "upgrades") return loadUpgrades();
  return loadHealth();
}

function syncRuleTabs() {
  for (const button of qAll("#rule-tabs [data-rule-tab]")) {
    button.classList.toggle("is-active", button.dataset.ruleTab === state.ruleTab);
  }
  for (const panel of qAll(".rule-panel")) panel.hidden = panel.id !== `rule-panel-${state.ruleTab}`;
}

async function loadSubscriptions() {
  const container = q("#subscription-list");
  showLoading(container, "正在读取订阅…");
  try {
    const data = await api("/api/subscriptions");
    renderSubscriptions(data.subscriptions || []);
  } catch (error) {
    clear(container);
    container.className = "card-list";
    container.append(emptyState(error.message));
  }
}

function subscriptionCountPills(counts) {
  const row = el("div", { className: "subscription-counts" });
  for (const [key, label] of subscriptionCountFields) {
    const value = Number(counts?.[key] || 0);
    if (value <= 0) continue;
    row.append(el("span", { className: `count-pill state-${key}`, text: `${label} ${value}` }));
  }
  return row;
}

function renderSubscriptions(items) {
  const container = q("#subscription-list");
  clear(container);
  container.className = "card-list";
  if (!items.length) {
    container.append(emptyState("还没有订阅。点击“新建订阅”按番号、演员、片商或资源池规则持续追踪。"));
    return;
  }
  for (const item of items) {
    const run = el("button", { className: "button subtle small-button", type: "button", text: "立即运行" });
    run.addEventListener("click", () => withBusy(run, async () => {
      const task = await api(`/api/subscriptions/${encodeURIComponent(item.id)}/run`, { method: "POST", body: {} });
      toast("订阅检查已启动");
      await refreshTasks();
      highlightTask(task.id);
    }).catch(reportError));
    const details = el("button", { className: "button subtle small-button", type: "button", text: "查看明细" });
    details.addEventListener("click", () => openSubscriptionItems(item).catch(reportError));
    const edit = el("button", { className: "button subtle small-button", type: "button", text: "编辑" });
    edit.addEventListener("click", () => editSubscription(item));
    const toggle = el("button", { className: "text-button", type: "button", text: item.enabled ? "停用" : "启用" });
    toggle.addEventListener("click", () => withBusy(toggle, async () => {
      const payload = { ...item, enabled: !item.enabled };
      delete payload.counts;
      await api(`/api/subscriptions/${encodeURIComponent(item.id)}`, { method: "PUT", body: payload });
      toast(item.enabled ? "订阅已停用" : "订阅已启用");
      await loadSubscriptions();
    }).catch(reportError));
    const remove = el("button", { className: "text-button danger-text", type: "button", text: "删除" });
    remove.addEventListener("click", () => withBusy(remove, async () => {
      await api(`/api/subscriptions/${encodeURIComponent(item.id)}`, { method: "DELETE" });
      toast("订阅已删除");
      await loadSubscriptions();
    }).catch(reportError));
    const counts = item.counts || {};
    container.append(el(
      "article",
      { className: "rule-card subscription-card" },
      el("div", { className: "rule-card-head" },
        el("span", { className: `status-badge ${item.enabled ? "succeeded" : "failed"}`, text: item.enabled ? "启用" : "停用" }),
        el("span", { className: "status-badge", text: subscriptionKindLabels[item.kind] || item.kind }),
        el("h3", { text: item.name || "未命名订阅" })),
      el("div", { className: "meta-grid compact" },
        el("div", { className: "meta-item" }, el("span", { text: "目标" }), el("b", { text: item.target_value || item.query || item.conditions?.code_prefixes?.join(", ") || "—" })),
        el("div", { className: "meta-item" }, el("span", { text: "投递" }), el("b", { text: subscriptionDeliveryLabels[item.delivery_target] || item.delivery_target || "自动路由" })),
        el("div", { className: "meta-item" }, el("span", { text: "频率" }), el("b", { text: `每 ${item.interval_minutes} 分钟` })),
        el("div", { className: "meta-item" }, el("span", { text: "下次执行" }), el("b", { text: formatTime(item.next_run_at) })),
      ),
      subscriptionCountPills(counts),
      el("div", { className: "rule-card-actions" }, details, edit, run, toggle, remove),
    ));
  }
}

async function loadUpgrades() {
  const container = q("#upgrade-list");
  showLoading(container, "正在读取洗版队列…");
  try {
    const params = new URLSearchParams({ limit: "100" });
    if (state.upgradeStatus) params.set("status", state.upgradeStatus);
    const data = await api(`/api/upgrades?${params.toString()}`);
    state.upgradeDefaults = {
      mode: data.default_cleanup_mode || "confirm",
      allowDelete: Boolean(data.emby_allow_delete),
    };
    syncUpgradeChrome(data.counts || {});
    renderUpgrades(data.upgrades || []);
  } catch (error) {
    clear(container);
    container.className = "card-list";
    container.append(emptyState(error.message));
  }
}

function syncUpgradeChrome(counts) {
  if (counts) state.upgradeCounts = counts;
  const badge = q("#upgrade-tab-badge");
  const pending = Number((state.upgradeCounts || {}).pending_confirm || 0);
  if (badge) {
    badge.hidden = pending <= 0;
    badge.textContent = pending > 0 ? String(pending) : "";
  }
  const defaults = state.upgradeDefaults || { mode: "confirm", allowDelete: false };
  for (const button of qAll("#upgrade-default-switch [data-upgrade-default]")) {
    button.classList.toggle("is-active", button.dataset.upgradeDefault === defaults.mode);
  }
  const hint = q("#upgrade-allow-delete-hint");
  if (hint) {
    hint.textContent = defaults.allowDelete
      ? "Emby 删除已允许：确认删旧后会调用 Emby DELETE /Items/{旧条目}。"
      : "Emby 删除未允许：仅清理 115 云盘旧版目录；如需同时删除 Emby 旧条目，请在「设置 → 媒体库」开启允许删除。";
  }
  for (const button of qAll("#upgrade-status-tabs [data-upgrade-status]")) {
    button.classList.toggle("is-active", (button.dataset.upgradeStatus || "") === state.upgradeStatus);
  }
}

function upgradeTierLine(item) {
  const oldLabel = item.old_tier_label || "未识别";
  const newLabel = item.new_tier_label || "未识别";
  return `${oldLabel} → ${newLabel}`;
}

function upgradeReportLine(item) {
  const report = item.cleanup_report || {};
  const parts = [];
  for (const [key, label] of [["cd2", "云盘"], ["emby", "Emby"], ["qb", "种子"]]) {
    if (!report[key]) continue;
    parts.push(`${label}：${upgradeLayerLabels[report[key]] || report[key]}`);
  }
  if (report.verify_signal) parts.push(`验收：${report.verify_signal}`);
  return parts.join(" · ");
}

function renderUpgrades(items) {
  const container = q("#upgrade-list");
  clear(container);
  container.className = "card-list";
  if (!items.length) {
    container.append(emptyState("洗版队列为空。订阅开启「Emby 闭环洗版」后，发现更高版本会自动进入这里。"));
    return;
  }
  for (const item of items) {
    const buttons = el("div", { className: "rule-card-actions" });
    if (item.status === "pending_confirm") {
      const confirm = el("button", { className: "button primary small-button", type: "button", text: "确认删除旧版" });
      confirm.addEventListener("click", () => upgradeAction(item, "confirm-cleanup", confirm).catch(reportError));
      buttons.append(confirm);
    }
    if (item.status === "pending_confirm" || item.status === "waiting_emby") {
      const dismiss = el("button", { className: "button subtle small-button", type: "button", text: "保留两版" });
      dismiss.addEventListener("click", () => upgradeAction(item, "dismiss", dismiss).catch(reportError));
      buttons.append(dismiss);
    }
    if (item.status === "partial_failed" || item.status === "failed") {
      const retry = el("button", { className: "button subtle small-button", type: "button", text: "重试清理" });
      retry.addEventListener("click", () => upgradeAction(item, "retry-cleanup", retry).catch(reportError));
      buttons.append(retry);
    }
    const paths = [];
    if (item.old_cd2_path) paths.push(`旧 ${item.old_cd2_path}`);
    if (item.new_cd2_path) paths.push(`新 ${item.new_cd2_path}`);
    const reportLine = upgradeReportLine(item);
    container.append(el(
      "article",
      { className: "rule-card upgrade-card" },
      el("div", { className: "rule-card-head" },
        el("span", { className: `status-badge ${upgradeStatusTone(item.status)}`, text: upgradeStatusLabels[item.status] || item.status }),
        el("span", { className: "status-badge", text: upgradeTierLine(item) }),
        el("h3", { text: `${item.code || item.movie_id || "未知番号"} · ${item.movie_title || "未命名影片"}` })),
      el("div", { className: "meta-grid compact" },
        el("div", { className: "meta-item" }, el("span", { text: "订阅" }), el("b", { text: item.subscription_name || "—" })),
        el("div", { className: "meta-item" }, el("span", { text: "删旧策略" }), el("b", { text: upgradeCleanupModeLabels[item.mode] || item.mode || "跟随全局" })),
        el("div", { className: "meta-item" }, el("span", { text: "创建时间" }), el("b", { text: formatTime(item.created_at) })),
        el("div", { className: "meta-item" }, el("span", { text: "更新时间" }), el("b", { text: formatTime(item.updated_at) })),
      ),
      el("p", { className: "fine-print upgrade-paths", text: paths.join(" · ") || "暂无版本隔离路径记录" }),
      reportLine ? el("p", { className: "fine-print upgrade-report", text: reportLine }) : null,
      buttons,
    ));
  }
}

function upgradeStatusTone(status) {
  switch (status) {
    case "completed":
      return "succeeded";
    case "partial_failed":
    case "failed":
      return "failed";
    case "pending_confirm":
      return "review";
    default:
      return "running";
  }
}

async function upgradeAction(item, action, button) {
  const labels = { "confirm-cleanup": "已提交清理", dismiss: "已保留两版", "retry-cleanup": "已重试清理" };
  await withBusy(button, async () => {
    await api(`/api/upgrades/${encodeURIComponent(item.id)}/${action}`, { method: "POST", body: {} });
    toast(labels[action] || "操作完成");
    await loadUpgrades();
  });
}

async function setUpgradeDefault(mode, button) {
  await withBusy(button, async () => {
    const result = await api("/api/settings/upgrade-defaults", {
      method: "PUT",
      body: { upgrade_cleanup_default_mode: mode },
    });
    state.upgradeDefaults = {
      mode: result.default_cleanup_mode || mode,
      allowDelete: Boolean(result.emby_allow_delete),
    };
    toast(`全局删旧策略：${upgradeCleanupModeLabels[state.upgradeDefaults.mode] || state.upgradeDefaults.mode}`);
    await loadUpgrades();
  });
}

async function loadPushRules() {
  const container = q("#push-rule-list");
  showLoading(container, "正在读取规则…");
  try {
    const data = await api("/api/push-rules");
    renderPushRules(data.rules || []);
  } catch (error) {
    clear(container);
    container.className = "card-list";
    container.append(emptyState(error.message));
  }
}

function renderPushRules(items) {
  const container = q("#push-rule-list");
  clear(container);
  container.className = "card-list";
  if (!items.length) {
    container.append(emptyState("还没有推送规则。点击“新建推送规则”创建第一条。"));
    return;
  }
  for (const rule of items) {
    const conditions = Object.entries(rule.conditions || {})
      .filter(([, value]) => value !== null && value !== "" && (!Array.isArray(value) || value.length))
      .map(([key, value]) => `${key}=${Array.isArray(value) ? value.join("/") : value}`)
      .join(" · ");
    const edit = el("button", { className: "button subtle small-button", type: "button", text: "编辑" });
    edit.addEventListener("click", () => editPushRule(rule));
    const remove = el("button", { className: "text-button danger-text", type: "button", text: "删除" });
    remove.addEventListener("click", () => withBusy(remove, async () => {
      await api(`/api/push-rules/${encodeURIComponent(rule.id)}`, { method: "DELETE" });
      if (state.editingPushRuleId === rule.id) resetPushRuleForm();
      toast("推送规则已删除");
      await loadPushRules();
    }).catch(reportError));
    container.append(el(
      "article",
      { className: "rule-card" },
      el("div", { className: "rule-card-head" },
        el("span", { className: "status-badge succeeded", text: rule.auto_apply ? "自动" : "手动" }),
        el("span", { className: `status-badge ${rule.enabled ? "succeeded" : "failed"}`, text: rule.enabled ? "启用" : "停用" }),
        el("h3", { text: rule.name || "未命名规则" })),
      el("div", { className: "meta-grid compact" },
        el("div", { className: "meta-item" }, el("span", { text: "目标" }), el("b", { text: rule.target })),
        el("div", { className: "meta-item" }, el("span", { text: "优先级" }), el("b", { text: String(rule.priority) })),
        el("div", { className: "meta-item wide" }, el("span", { text: "条件" }), el("b", { text: conditions || "无额外条件" })),
      ),
      el("div", { className: "rule-card-actions" }, edit, remove),
    ));
  }
}

async function loadArchiveRules() {
  const container = q("#archive-rule-list");
  showLoading(container, "正在读取解压规则…");
  try {
    const [rules, runs] = await Promise.all([
      api("/api/archive/rules"),
      api("/api/archive/runs?limit=8"),
    ]);
    renderArchiveRules(rules.rules || []);
    renderArchiveRuns(runs.runs || []);
  } catch (error) {
    clear(container);
    container.className = "card-list";
    container.append(emptyState(error.message));
  }
}

function renderArchiveRules(items) {
  const container = q("#archive-rule-list");
  clear(container);
  container.className = "card-list";
  if (!items.length) {
    container.append(emptyState("还没有解压规则。设置监控目录和输出目录即可创建。"));
    return;
  }
  for (const rule of items) {
    const edit = el("button", { className: "button subtle small-button", type: "button", text: "编辑" });
    edit.addEventListener("click", () => editArchiveRule(rule));
    const remove = el("button", { className: "text-button danger-text", type: "button", text: "删除" });
    remove.addEventListener("click", () => withBusy(remove, async () => {
      await api(`/api/archive/rules/${encodeURIComponent(rule.id)}`, { method: "DELETE" });
      if (state.editingArchiveRuleId === rule.id) resetArchiveRuleForm();
      toast("解压规则已删除");
      await loadArchiveRules();
    }).catch(reportError));
    container.append(el(
      "article",
      { className: "rule-card" },
      el("div", { className: "rule-card-head" },
        el("span", { className: `status-badge ${rule.enabled ? "succeeded" : "failed"}`, text: rule.enabled ? "启用" : "停用" }),
        el("h3", { text: rule.name || rule.id })),
      el("div", { className: "meta-grid compact" },
        el("div", { className: "meta-item wide" }, el("span", { text: "路径" }), el("b", { text: `${rule.watch_path} → ${rule.output_path}` })),
        el("div", { className: "meta-item" }, el("span", { text: "等待" }), el("b", { text: `${rule.min_age_seconds}s` })),
        el("div", { className: "meta-item" }, el("span", { text: "解压后删除" }), el("b", { text: rule.delete_after_ok ? "是" : "否" })),
      ),
      el("div", { className: "rule-card-actions" }, edit, remove),
    ));
  }
}

function renderArchiveRuns(items) {
  const container = q("#archive-run-list");
  clear(container);
  container.className = "compact-list";
  if (!items.length) {
    container.append(emptyState("还没有解压记录。"));
    return;
  }
  for (const run of items) {
    const stateName = run.status === "succeeded" ? "succeeded" : run.status === "partial" ? "running" : "failed";
    container.append(el(
      "div",
      { className: "compact-item" },
      el("span", { className: `status-badge ${stateName}`, text: run.status }),
      el("span", {}, el("b", { text: run.rule_name || run.rule_id || "全部规则" }),
        el("small", { text: `扫描 ${run.scanned} · 解压 ${run.extracted} · 失败 ${run.failed} · ${formatBytes(run.bytes_total)}` })),
      el("small", { text: formatTime(run.started_at) }),
    ));
  }
}

async function loadHealth() {
  loadEmbyHealth().catch(() => {});
  const container = q("#library-stats");
  if (!container) return;
  let counts = state.dashboard?.counts || null;
  if (!counts) {
    try {
      const data = await api("/api/dashboard");
      state.dashboard = data;
      counts = data.counts || {};
    } catch (error) {
      clear(container);
      container.className = "stat-grid";
      container.append(emptyState(error.message));
      return;
    }
  }
  syncEmbyIntegration(Boolean(state.dashboard?.emby_configured));
  clear(container);
  container.className = "stat-grid";
  container.append(el("article", { className: "stat-card" },
    el("span", { text: "本地资源库影片" }),
    el("strong", { text: Number(counts.movies || 0).toLocaleString("zh-CN") }),
    el("small", { text: "抓取任务写入本地数据库" })));
}

function embyTierLabel(tier) {
  switch (Number(tier) || 0) {
    case 1: return "普通版";
    case 2: return "中文字幕";
    case 3: return "无码破解";
    case 4: return "无码破解+中字";
    default: return "未识别";
  }
}

function embyEventKindLabel(type) {
  switch (type) {
    case "added": return "入库";
    case "updated": return "版本变化";
    case "removed": return "移除";
    default: return type || "变更";
  }
}

async function loadEmbyHealth() {
  const statsContainer = q("#emby-stats");
  const eventContainer = q("#emby-event-list");
  if (!statsContainer || !eventContainer) return;
  const [statsResult, eventsResult] = await Promise.allSettled([
    api("/api/emby/stats"),
    api("/api/emby/events?limit=10"),
  ]);
  clear(statsContainer);
  statsContainer.className = "stat-grid";
  if (statsResult.status === "fulfilled") {
    const stats = statsResult.value || {};
    const coverage = Number(stats.coverage_percent || 0);
    statsContainer.append(el("article", { className: "stat-card" },
      el("span", { text: "库内条目" }),
      el("strong", { text: Number(stats.items || 0).toLocaleString("zh-CN") }),
      el("small", { text: `已关联 ${Number(stats.linked_movies || 0).toLocaleString("zh-CN")} 部影片` })));
    statsContainer.append(el("article", { className: "stat-card" },
      el("span", { text: "影片覆盖率" }),
      el("strong", { text: `${coverage.toFixed(1)}%` }),
      el("small", { text: `${Number(stats.movies_without_emby || 0).toLocaleString("zh-CN")} 部影片未入库` })));
    statsContainer.append(el("article", { className: "stat-card" },
      el("span", { text: "最近同步" }),
      el("strong", { text: stats.last_sync_at ? formatTime(stats.last_sync_at) : "尚未同步" }),
      el("small", { text: `${Number(stats.items_without_code || 0).toLocaleString("zh-CN")} 个条目未识别番号` })));
  } else {
    statsContainer.append(emptyState(statsResult.reason?.message || "读取 Emby 统计失败。"));
  }

  clear(eventContainer);
  eventContainer.className = "compact-list";
  if (eventsResult.status !== "fulfilled") {
    eventContainer.append(emptyState(eventsResult.reason?.message || "读取媒体库变更失败。"));
    return;
  }
  const events = eventsResult.value?.events || [];
  if (!events.length) {
    eventContainer.append(emptyState("还没有媒体库变更记录。"));
    return;
  }
  for (const event of events) {
    const kind = embyEventKindLabel(event.event_type);
    const cause = event.cause === "upgrade_cleanup" ? "升级清理" : event.cause === "user_deleted" ? "用户删除" : "";
    const tier = event.event_type === "updated"
      ? `${embyTierLabel(event.old_tier)} → ${embyTierLabel(event.new_tier)}`
      : embyTierLabel(event.event_type === "removed" ? event.old_tier : event.new_tier);
    const identity = event.code || event.path || event.emby_id || "未知条目";
    const detail = [tier, cause, event.source === "webhook" ? "Webhook" : event.source === "sync" ? "扫描" : ""]
      .filter(Boolean).join(" · ");
    eventContainer.append(el("div", { className: "compact-item" },
      el("div", {},
        el("b", { text: `${kind} · ${identity}` }),
        el("small", { text: detail })),
      el("small", { text: formatTime(event.created_at) })));
  }
}

function editPushRule(rule) {
  state.editingPushRuleId = rule.id;
  // Keep the full conditions/save_path so unrelated fields survive an edit.
  state.editingPushRule = {
    conditions: rule.conditions ? JSON.parse(JSON.stringify(rule.conditions)) : {},
    save_path: rule.save_path || ""
  };
  q("#push-rule-name").value = rule.name || "";
  q("#push-rule-target").value = String(rule.target || "qbittorrent").toLowerCase().includes("cloud") ? "clouddrive2" : "qbittorrent";
  q("#push-rule-prefix").value = (rule.conditions?.code_prefixes || []).join(",");
  q("#push-rule-sources").value = (rule.conditions?.sources || []).join(",");
  q("#push-rule-priority").value = rule.priority ?? 100;
  q("#push-rule-enabled").checked = Boolean(rule.enabled);
  q("#push-rule-auto").checked = Boolean(rule.auto_apply);
  q("#push-rule-notify").checked = Boolean(rule.notify_telegram);
  q("#push-rule-save").textContent = "保存规则";
  q("#push-rule-cancel").hidden = false;
  q("#push-drawer-title").textContent = "编辑推送规则";
  openDrawer("push");
  q("#push-rule-name").focus();
}

function resetPushRuleForm() {
  state.editingPushRuleId = "";
  state.editingPushRule = null;
  q("#push-rule-name").value = "";
  q("#push-rule-target").value = "qbittorrent";
  q("#push-rule-prefix").value = "";
  q("#push-rule-sources").value = "";
  q("#push-rule-priority").value = "100";
  q("#push-rule-enabled").checked = true;
  q("#push-rule-auto").checked = true;
  q("#push-rule-notify").checked = false;
  q("#push-rule-save").textContent = "创建规则";
  q("#push-rule-cancel").hidden = true;
  q("#push-drawer-title").textContent = "新建推送规则";
}

function csvValues(value) {
  return String(value || "").split(",").map((item) => item.trim()).filter(Boolean);
}

function editArchiveRule(rule) {
  state.editingArchiveRuleId = rule.id;
  q("#archive-rule-name").value = rule.name || "";
  q("#archive-rule-watch").value = rule.watch_path || "";
  q("#archive-rule-output").value = rule.output_path || "";
  q("#archive-rule-min-age").value = rule.min_age_seconds ?? 120;
  q("#archive-rule-delete").checked = Boolean(rule.delete_after_ok);
  q("#archive-rule-enabled").checked = Boolean(rule.enabled);
  q("#archive-rule-save").textContent = "保存规则";
  q("#archive-rule-cancel").hidden = false;
  q("#archive-drawer-title").textContent = "编辑解压规则";
  openDrawer("archive");
  q("#archive-rule-name").focus();
}

function resetArchiveRuleForm() {
  state.editingArchiveRuleId = "";
  q("#archive-rule-name").value = "";
  q("#archive-rule-watch").value = "";
  q("#archive-rule-output").value = "";
  q("#archive-rule-min-age").value = "120";
  q("#archive-rule-delete").checked = false;
  q("#archive-rule-enabled").checked = true;
  q("#archive-rule-save").textContent = "创建规则";
  q("#archive-rule-cancel").hidden = true;
  q("#archive-drawer-title").textContent = "新建解压规则";
}

async function saveArchiveRuleFromForm(button) {
  const watch = q("#archive-rule-watch").value.trim();
  const output = q("#archive-rule-output").value.trim();
  if (!watch) throw new Error("请填写监控目录");
  if (!output) throw new Error("请填写输出目录");
  const item = {
    name: q("#archive-rule-name").value.trim() || watch.split("/").filter(Boolean).pop() || "archive",
    watch_path: watch,
    output_path: output,
    enabled: q("#archive-rule-enabled").checked,
    min_age_seconds: Number(q("#archive-rule-min-age").value) || 0,
    delete_after_ok: q("#archive-rule-delete").checked,
  };
  const editing = state.editingArchiveRuleId;
  const path = editing ? `/api/archive/rules/${encodeURIComponent(editing)}` : "/api/archive/rules";
  const method = editing ? "PUT" : "POST";
  await withBusy(button, async () => {
    await api(path, { method, body: item });
    resetArchiveRuleForm();
    closeDrawer("archive");
    toast(editing ? "解压规则已更新" : "解压规则已创建");
    await loadArchiveRules();
  });
}

async function savePushRuleFromForm(button) {
  const name = q("#push-rule-name").value.trim();
  const prefixes = csvValues(q("#push-rule-prefix").value);
  const sources = csvValues(q("#push-rule-sources").value);
  if (!name) throw new Error("请填写规则名称");
  if (!prefixes.length && !sources.length) throw new Error("至少填写一个番号前缀或来源");
  // Start from the preserved conditions (min_size, max_size, title_regex, …)
  // so editing a rule only replaces the two fields this form owns.
  const existing = state.editingPushRule?.conditions || {};
  const conditions = JSON.parse(JSON.stringify(existing));
  if (prefixes.length) conditions.code_prefixes = prefixes;
  else delete conditions.code_prefixes;
  if (sources.length) conditions.sources = sources;
  else delete conditions.sources;
  const item = {
    name,
    enabled: q("#push-rule-enabled").checked,
    priority: Number(q("#push-rule-priority").value) || 100,
    conditions,
    target: q("#push-rule-target").value,
    save_path: state.editingPushRuleId ? (state.editingPushRule?.save_path || "") : "",
    auto_apply: q("#push-rule-auto").checked,
    notify_telegram: q("#push-rule-notify").checked,
  };
  if (!item.save_path) delete item.save_path;
  const editing = state.editingPushRuleId;
  const path = editing ? `/api/push-rules/${encodeURIComponent(editing)}` : "/api/push-rules";
  const method = editing ? "PUT" : "POST";
  await withBusy(button, async () => {
    await api(path, { method, body: item });
    resetPushRuleForm();
    closeDrawer("push");
    toast(editing ? "推送规则已更新" : "推送规则已创建");
    await loadPushRules();
  });
}

async function uploadResource(button) {
  const file = q("#resource-file").files?.[0];
  if (!file) throw new Error("请选择 CSV、ZIP 或 JSON 文件");
  const dryRun = q("#resource-dry-run").checked;
  const data = new FormData();
  data.append("file", file);
  if (dryRun) data.append("dry_run", "1");
  const progress = q("#momo-upload-progress");
  const progressLabel = q("#momo-upload-progress-label");
  const progressPercent = q("#momo-upload-progress-percent");
  const progressBar = q("#momo-upload-progress-bar");
  const status = q("#resource-upload-status");
  progress.hidden = false;
  progress.setAttribute("aria-valuenow", "0");
  progressLabel.textContent = "正在上传…";
  progressPercent.textContent = "0%";
  progressBar.style.width = "0%";
  status.textContent = `正在上传 ${file.name}（${formatBytes(file.size)}）…`;
  let result;
  try {
    result = await apiForm("/api/resources/import/upload", data, {
      onProgress: ({ loaded, total, percent }) => {
        if (percent === null) {
          progressLabel.textContent = `已上传 ${formatBytes(loaded)}`;
          progressPercent.textContent = "—";
          return;
        }
        const shownPercent = percent;
        progress.setAttribute("aria-valuenow", String(shownPercent));
        progressPercent.textContent = `${shownPercent}%`;
        progressBar.style.width = `${shownPercent}%`;
        progressLabel.textContent = percent >= 100 || (total > 0 && loaded >= total)
          ? (dryRun ? "上传完成，正在预检…" : "上传完成，正在处理…")
          : `已上传 ${formatBytes(loaded)} / ${formatBytes(total)}`;
      },
    });
  } catch (error) {
    status.textContent = `上传失败：${error.message}`;
    throw error;
  }
  progress.setAttribute("aria-valuenow", "100");
  progressPercent.textContent = "100%";
  progressBar.style.width = "100%";
  progressLabel.textContent = "上传完成";
  if (result?.kind === "csv") {
    status.replaceChildren(
      dryRun
        ? "预检任务已启动，将统计可导入记录与数据异常，不会写入数据库。"
        : "导入任务已启动，资源来源按每条记录识别，完成后可在导入记录中查看。",
      result.operation?.id ? taskLogButton(result.operation) : "",
    );
    toast(dryRun ? "资源 CSV 预检已启动" : "资源 CSV 导入已启动");
    await refreshTasks();
    await loadImports();
    highlightTask(result.operation?.id);
    return;
  }
  if (!result?.stats) throw new Error("服务器未返回导入结果");
  const stats = result.stats;
  status.textContent = dryRun
    ? `预检通过，包内有 ${stats.posts_updated} 个帖子、${stats.resources_created} 个资源；数据库未写入。`
    : `导入完成，新增帖子 ${stats.posts_created}，处理已有帖子 ${stats.posts_updated}，新增资源 ${stats.resources_created}，跳过资源 ${stats.resources_skipped}。`;
  toast(dryRun ? "资源包预检通过" : "资源包导入完成");
  if (!dryRun) {
    if (state.view === "pool") {
      resetCollectionCursor();
      await loadPool(true);
    } else {
      state.collection.summaryLoadedAt = 0;
      await loadImports();
    }
  }
}

function openImportDrawer() {
  q("#import-drawer-title").textContent = "导入资源";
  q("#momo-upload-progress").hidden = true;
  openDrawer("import");
  // Loaded on demand: the drawer is hidden until opened, so fetching the
  // import history eagerly on pool load was wasted work.
  loadImports().catch(reportError);
}

function exportSource(source, label) {
  const params = new URLSearchParams({
    source,
    format: "zip",
    limit: "500000",
  });
  const link = document.createElement("a");
  link.href = `/api/exchange/export?${params.toString()}`;
  link.download = `${label}-exchange.zip`;
  document.body.append(link);
  link.click();
  link.remove();
  toast(`正在导出 ${label} 资源包`);
}

async function loadImports() {
  const container = q("#import-list");
  if (!container) return;
  showLoading(container, "正在读取导入记录…");
  try {
    const data = await api("/api/imports?limit=12");
    renderImports(data.imports || []);
  } catch (error) {
    clear(container);
    container.className = "compact-list";
    container.append(emptyState(error.message));
  }
}

function renderImports(items) {
  const container = q("#import-list");
  clear(container);
  container.className = "compact-list";
  if (!items.length) {
    container.append(emptyState("还没有导入记录。"));
    return;
  }
  for (const job of items) {
    const stats = job.stats || {};
    const anomalyCount = Number(stats.skipped?.no_usable_links || 0);
    const anomalyRows = Array.isArray(stats.anomaly_rows) ? stats.anomaly_rows : [];
    let summary = `行 ${Number(stats.rows_total || 0).toLocaleString("zh-CN")} · 资源新增 ${Number(stats.resources_created || 0).toLocaleString("zh-CN")} · 跳过 ${Number(stats.resources_skipped || 0).toLocaleString("zh-CN")}`;
    if (anomalyCount > 0) {
      const shown = anomalyRows.slice(0, 8).join("、");
      summary += ` · 数据异常 ${Number(anomalyCount).toLocaleString("zh-CN")} 条`;
      if (shown) summary += `（行 ${shown}${anomalyCount > anomalyRows.length ? " 等" : ""}）`;
    }
    const cleanup = job.tracks_pool_data && ["completed", "failed"].includes(job.status)
      ? el("button", { className: "text-button danger-text", type: "button", text: "清理此批次" })
      : false;
    if (cleanup) cleanup.addEventListener("click", () => withBusy(cleanup, () => cleanPool("import", job.id, job.file_name)).catch(reportError));
    container.append(el(
      "div",
      { className: "compact-item" },
      el("span", { className: `status-badge ${job.status === "completed" ? "succeeded" : job.status === "failed" ? "failed" : "running"}`, text: job.status }),
      el("span", {},
        el("b", { text: job.file_name || job.id }),
        el("small", { text: summary }),
      ),
      el("span", {}, el("small", { text: formatTime(job.finished_at || job.started_at) }), cleanup ||
        (!job.tracks_pool_data && el("small", { text: "旧批次，仅支持按来源清理" }))),
    ));
  }
}

function confirmPoolCleanup(title, message) {
  const dialog = q("#pool-cleanup-confirm");
  if (dialog.open) return Promise.resolve(false);
  q("#pool-cleanup-confirm-title").textContent = title;
  q("#pool-cleanup-confirm-message").textContent = message;
  dialog.returnValue = "";
  dialog.showModal();
  return new Promise((resolve) => {
    dialog.addEventListener("close", () => resolve(dialog.returnValue === "confirm"), { once: true });
  });
}

async function cleanPool(scope, value = "", label = "") {
  const description = scope === "all" ? "整个资源池" : scope === "source" ? label : `导入批次「${label || value}」`;
  const confirmation = scope === "all" ? "清空资源池" : value;
  const message = `将清理${description}中的帖子和资源。其他帖子共用的资源、投递记录引用的资源以及影片资料会保留。` +
    (scope === "import" ? "此操作只删除本批次独有的新增数据，不回滚对旧记录的更新。" : "");
  const title = scope === "all" ? "清空资源池？" : `清理${description}？`;
  if (!await confirmPoolCleanup(title, message)) return;
  const task = await api("/api/resource-pool/cleanup", {
    method: "POST",
    body: { scope, source: scope === "source" ? value : "", job_id: scope === "import" ? value : "", confirm: confirmation },
  });
  toast("清理任务已启动");
  refreshTasks();
  for (;;) {
    const status = await api(`/api/tasks/${encodeURIComponent(task.id)}`);
    if (status.state === "succeeded") {
      const result = status.result || {};
      toast(`已清理 ${result.posts_deleted || 0} 个帖子、${result.resources_deleted || 0} 个资源，保留 ${result.resources_retained || 0} 个关联资源`);
      resetCollectionCursor();
      await loadPool(true);
      return;
    }
    if (status.state === "failed" || status.state === "canceled") throw new Error(taskErrorMessage(status.error, status.kind));
    await sleep(1200);
  }
}

function choosePoolCleanup() {
  const select = q("#pool-cleanup-scope");
  if (!select.value) return;
  if (select.value === "all") return cleanPool("all");
  return cleanPool("source", select.value, select.selectedOptions[0].textContent);
}

// Subscription kinds split into three UI shapes: a single target (movie /
// actor / maker / series), free-form pool filters, and external
// ranking/search queries that are polled on an interval.
const subscriptionExternalKinds = ["avfan_ranking", "avfan_search", "javdb_search", "javdb_api_search"];
const subscriptionTargetKinds = ["movie", "actor", "maker", "series"];
const subscriptionSourceNames = {
  sehuatang: "色花堂",
  avfan: "AVFan",
  javdb: "JavDB",
  javdbapi: "JavDB App",
  agaghhh: "AGAGHHH",
};
const subscriptionKindNames = {
  movie: "追片",
  actor: "演员",
  maker: "片商",
  series: "系列",
  pool_rule: "资源池规则",
  avfan_ranking: "AVFan 榜单",
  avfan_search: "AVFan 搜索",
  javdb_search: "JavDB 搜索",
  javdb_api_search: "JavDB App 搜索",
  sehuatang_sync: "色花堂同步",
};

function subscriptionCSV(id) {
  return csvValues(q(id).value);
}

function subscriptionKindIsExternal(kind) {
  return subscriptionExternalKinds.includes(kind);
}

function subscriptionSourceName(value) {
  const key = String(value || "").trim();
  return subscriptionSourceNames[key.toLowerCase()] || key;
}

function subscriptionForumName(value) {
  const id = String(value || "").trim();
  const forums = (state.collectionForums?.length ? state.collectionForums : state.forums) || [];
  const forum = forums.find((entry) => String(entry.id) === id);
  return forum?.name ? `${forum.name}（${id}）` : id;
}

// sehuatang_sync stores the board id in its query field. The drawer shows the
// board catalogue by name and keeps an unknown legacy id as an explicit option
// instead of silently replacing or dropping it. An existing subscription with
// an empty query keeps an explicit empty option: the backend maps it to the
// default board, and a name-only save must not silently switch boards.
function renderSubscriptionForumOptions(selected, allowEmpty = false) {
  const select = q("#subscription-forum-select");
  if (!select) return;
  const current = String(selected ?? select.value ?? "").trim();
  const defaultID = String(state.defaultForumId || "103").trim();
  clear(select);
  if (allowEmpty) {
    select.append(el("option", { value: "", text: `默认板块（${defaultID}）` }));
  }
  const forums = (state.collectionForums?.length ? state.collectionForums : state.forums) || [];
  const seen = new Set();
  let firstForumID = "";
  for (const forum of forums) {
    const id = String(forum.id || "").trim();
    if (!id || seen.has(id)) continue;
    seen.add(id);
    if (!firstForumID) firstForumID = id;
    const label = forum.name ? `${forum.name}（${id}）` : id;
    select.append(el("option", { value: id, text: label }));
  }
  if (current && !seen.has(current)) {
    select.append(el("option", { value: current, text: `未知板块（${current}）` }));
  }
  if (!select.options.length) {
    select.append(el("option", { value: defaultID, text: `默认板块（${defaultID}）` }));
  }
  if (current) {
    select.value = current;
  } else if (allowEmpty) {
    select.value = "";
  } else {
    select.value = seen.has(defaultID) ? defaultID : (firstForumID || select.options[0].value);
  }
}

function subscriptionForumValue() {
  return String(q("#subscription-forum-select")?.value || "").trim();
}

// The stored board id seeds the first render only. If the operator changes the
// select while the catalogue is still loading (or while any other input
// refreshes the form), the explicit selection must survive the rebuild instead
// of being reset to the subscription's original query.
function subscriptionForumSelection() {
  const editingSync = state.editingSubscription?.kind === "sehuatang_sync";
  if (!editingSync) {
    return { selected: subscriptionForumValue(), allowEmpty: false };
  }
  const current = subscriptionForumValue();
  const stored = String(state.editingSubscription?.query || "").trim();
  const baseline = state.subscriptionBaseline;
  const touched = Boolean(baseline) && Object.prototype.hasOwnProperty.call(baseline, "query") &&
    baseline.query !== current;
  return { selected: touched ? current : stored, allowEmpty: true };
}

// subscriptionBytesInput mirrors the read-only display value, so an untouched
// threshold keeps its original byte count even when it is not a round 0.1 GiB.
function subscriptionBytesInput(value) {
  return value ? String(Math.round((value / (1024 * 1024 * 1024)) * 10) / 10) : "0";
}

function subscriptionFormSnapshot() {
  const kind = q("#subscription-kind").value;
  return {
    name: q("#subscription-name").value.trim(),
    kind,
    target_value: q("#subscription-target-value").value.trim(),
    query: kind === "sehuatang_sync" ? subscriptionForumValue() : q("#subscription-query").value.trim(),
    prefix: q("#subscription-prefix").value.trim(),
    sources: q("#subscription-sources").value.trim(),
    forums: q("#subscription-forums").value.trim(),
    include_keywords: q("#subscription-include-keywords").value.trim(),
    exclude_keywords: q("#subscription-exclude-keywords").value.trim(),
    title_regex: q("#subscription-title-regex").value.trim(),
    min_size: q("#subscription-min-size").value.trim(),
    max_size: q("#subscription-max-size").value.trim(),
    required_tier: q("#subscription-required-tier").value,
    upgrade_enabled: q("#subscription-upgrade-enabled").checked ? "1" : "0",
    upgrade_cutoff: q("#subscription-upgrade-cutoff").value,
    delay_hours: q("#subscription-delay-hours").value,
    upgrade_cleanup_mode: q("#subscription-upgrade-cleanup-mode").value,
    interval: q("#subscription-interval").value,
    initial_mode: q("#subscription-initial-mode").value,
    delivery_target: q("#subscription-delivery-target").value,
    save_path: q("#subscription-save-path").value.trim(),
    skip_emby: q("#subscription-skip-emby").checked ? "1" : "0",
    auto_push: q("#subscription-auto-push").checked ? "1" : "0",
    notify: q("#subscription-notify").checked ? "1" : "0",
  };
}

function subscriptionFieldDirty(key) {
  const baseline = state.subscriptionBaseline;
  if (!baseline) return true;
  return baseline[key] !== subscriptionFormSnapshot()[key];
}

// The board filter only means something for Sehuatang resources, so it stays
// hidden unless the rule explicitly includes that source (or is a Sehuatang /
// pool rule, which defaults to it).
function subscriptionIncludesSehuatang() {
  const kind = q("#subscription-kind")?.value || "movie";
  const sources = subscriptionCSV("#subscription-sources").map((value) => value.toLowerCase());
  if (sources.length) return sources.includes("sehuatang");
  // An unrestricted rule can still match Sehuatang resources; external
  // ranking/search sources never expose boards, so keep the field hidden.
  return !subscriptionKindIsExternal(kind);
}

function syncSubscriptionNameHints() {
  const sources = subscriptionCSV("#subscription-sources");
  const sourceHint = q("#subscription-sources-hint");
  if (sourceHint) {
    sourceHint.textContent = sources.length
      ? `已选：${sources.map(subscriptionSourceName).join("、")}`
      : "常用：色花堂、AVFan、JavDB；留空表示全部来源";
  }
  const forums = subscriptionCSV("#subscription-forums");
  const forumHint = q("#subscription-forums-hint");
  if (forumHint) {
    forumHint.textContent = forums.length
      ? `已选：${forums.map(subscriptionForumName).join("、")}`
      : "仅在来源包含色花堂时显示；留空表示全部板块";
  }
}

function syncSubscriptionFormVisibility() {
  const kind = q("#subscription-kind")?.value || "movie";
  const external = subscriptionKindIsExternal(kind);
  const targetWrap = q("#subscription-target-wrap");
  const queryWrap = q("#subscription-query-wrap");
  const targetLabel = q("#subscription-target-label");
  const queryLabel = q("#subscription-query-label");
  if (targetWrap) targetWrap.hidden = !subscriptionTargetKinds.includes(kind);
  if (queryWrap) queryWrap.hidden = !external;
  const forumSelectWrap = q("#subscription-forum-select-wrap");
  if (forumSelectWrap) forumSelectWrap.hidden = kind !== "sehuatang_sync";
  if (kind === "sehuatang_sync") {
    const selection = subscriptionForumSelection();
    renderSubscriptionForumOptions(selection.selected, selection.allowEmpty);
  }
  if (targetLabel) {
    targetLabel.textContent = { movie: "番号", actor: "演员名", maker: "片商名", series: "系列名" }[kind] || "目标值";
  }
  if (queryLabel) {
    queryLabel.textContent = kind === "avfan_ranking" ? "榜单类型（如 hot_24h）" : "搜索关键词";
  }
  const runDetails = q("#subscription-run-details");
  if (runDetails) runDetails.open = external;
  const conditions = q("#subscription-conditions");
  if (conditions) conditions.open = kind === "pool_rule";
  const forumsWrap = q("#subscription-forums-wrap");
  if (forumsWrap) forumsWrap.hidden = !subscriptionIncludesSehuatang();
  syncSubscriptionNameHints();
}

// Emby-dependent fields are hidden until Emby is ready; the upgrade details
// expand only after the operator explicitly turns the feature on.
function syncSubscriptionEmbyFields() {
  const block = q("#subscription-upgrade-block");
  if (!block) return;
  const ready = Boolean(state.embyConfigured || state.settings?.emby_ready);
  block.hidden = !ready;
  const fields = q("#subscription-upgrade-fields");
  if (fields) fields.hidden = !q("#subscription-upgrade-enabled").checked;
}

function autoSubscriptionName() {
  const kind = q("#subscription-kind")?.value || "movie";
  const label = subscriptionKindNames[kind] || "订阅";
  let value = "";
  if (subscriptionExternalKinds.includes(kind)) {
    value = q("#subscription-query").value.trim();
  } else if (kind === "sehuatang_sync") {
    value = subscriptionForumName(subscriptionForumValue());
  } else if (subscriptionTargetKinds.includes(kind)) {
    value = q("#subscription-target-value").value.trim();
  }
  return [label, value].filter(Boolean).join(" ");
}

// The generated name is a convenience only: it is replaced while the operator
// has not typed a name of their own, and never touched while editing an
// existing subscription.
function syncSubscriptionAutoName() {
  const input = q("#subscription-name");
  if (!input || state.editingSubscriptionId) return;
  const current = input.value.trim();
  if (current && current !== state.subscriptionAutoName) return;
  const generated = autoSubscriptionName();
  if (!generated) return;
  input.value = generated;
  state.subscriptionAutoName = generated;
}

function subscriptionGBToBytes(value) {
  const number = Number(value);
  if (!Number.isFinite(number) || number <= 0) return 0;
  return Math.round(number * 1024 * 1024 * 1024);
}

function subscriptionFormPayload() {
  const kind = q("#subscription-kind").value;
  const existing = state.editingSubscription || null;
  const current = subscriptionFormSnapshot();
  const targetValue = current.target_value;
  const conditions = JSON.parse(JSON.stringify(existing?.conditions || {}));
  // Only fields the operator actually changed may replace stored values.
  // Everything else travels unchanged in the spread below, including hidden
  // advanced options and legacy digest/cursor data.
  const setIfEdited = (key, assign) => {
    if (!existing || subscriptionFieldDirty(key)) assign();
  };
  const payload = { ...(existing || {}) };
  // Scheduling progress belongs to the server. A stale drawer snapshot must
  // never put an old cursor/state/next-run back after the scheduler advanced.
  for (const key of ["counts", "state", "cursor", "last_run_at", "next_run_at"]) delete payload[key];
  if (!existing) payload.enabled = true;
  setIfEdited("name", () => { payload.name = current.name; });
  setIfEdited("kind", () => { payload.kind = kind; });
  if (!existing || subscriptionFieldDirty("kind")) {
    payload.target_type = ["movie", "actor", "maker", "series", "pool_rule"].includes(kind) ? kind : "source";
  }
  setIfEdited("target_value", () => { payload.target_value = targetValue; });
  setIfEdited("query", () => { payload.query = current.query; });
  // An untouched query (including the legacy empty value that means the
  // backend default board) is never rewritten by a name-only save.
  if (kind === "movie" && targetValue && (!existing || subscriptionFieldDirty("target_value"))) {
    conditions.codes = [targetValue];
  }
  if (!existing || subscriptionFieldDirty("prefix")) {
    const prefixes = subscriptionCSV("#subscription-prefix");
    if (prefixes.length) conditions.code_prefixes = prefixes;
    else delete conditions.code_prefixes;
  }
  if (!existing || subscriptionFieldDirty("title_regex")) {
    if (current.title_regex) conditions.title_regex = current.title_regex;
    else delete conditions.title_regex;
  }
  payload.conditions = conditions;
  setIfEdited("required_tier", () => { payload.required_tier = Number(current.required_tier) || 0; });
  setIfEdited("upgrade_enabled", () => { payload.upgrade_enabled = q("#subscription-upgrade-enabled").checked; });
  setIfEdited("upgrade_cutoff", () => { payload.upgrade_cutoff_tier = Number(current.upgrade_cutoff) || 4; });
  setIfEdited("delay_hours", () => { payload.delay_hours = Number(current.delay_hours) || 0; });
  setIfEdited("upgrade_cleanup_mode", () => {
    payload.upgrade_cleanup_mode = current.upgrade_cleanup_mode || "default";
  });
  setIfEdited("interval", () => { payload.interval_minutes = Number(current.interval) || 60; });
  setIfEdited("initial_mode", () => {
    payload.initial_mode = current.initial_mode || existing?.initial_mode || "watch";
  });
  setIfEdited("delivery_target", () => { payload.delivery_target = current.delivery_target; });
  setIfEdited("save_path", () => { payload.save_path = current.save_path; });
  setIfEdited("skip_emby", () => { payload.skip_emby_existing = q("#subscription-skip-emby").checked; });
  setIfEdited("auto_push", () => { payload.auto_push = q("#subscription-auto-push").checked; });
  setIfEdited("notify", () => { payload.notify_telegram = q("#subscription-notify").checked; });
  if (!existing) payload.max_pages = 1;
  if (!existing || subscriptionFieldDirty("sources")) payload.sources = subscriptionCSV("#subscription-sources");
  if (!existing || subscriptionFieldDirty("forums")) payload.forums = subscriptionCSV("#subscription-forums");
  if (!existing || subscriptionFieldDirty("include_keywords")) payload.include_keywords = subscriptionCSV("#subscription-include-keywords");
  if (!existing || subscriptionFieldDirty("exclude_keywords")) payload.exclude_keywords = subscriptionCSV("#subscription-exclude-keywords");
  if (!existing || subscriptionFieldDirty("min_size")) {
    payload.min_size_bytes = subscriptionGBToBytes(q("#subscription-min-size").value);
  }
  if (!existing || subscriptionFieldDirty("max_size")) {
    payload.max_size_bytes = subscriptionGBToBytes(q("#subscription-max-size").value);
  }
  return payload;
}

function fillSubscriptionForm(item) {
  state.editingSubscriptionId = item?.id || "";
  state.editingSubscription = item || null;
  state.subscriptionAutoName = "";
  // A previous subscription's baseline must not make the new form's board
  // look user-modified before the real baseline is captured below.
  state.subscriptionBaseline = null;
  q("#subscription-name").value = item?.name || "";
  q("#subscription-kind").value = item?.kind || "movie";
  q("#subscription-target-value").value = item?.target_value || "";
  q("#subscription-query").value = item?.query || "";
  // Only a Sehuatang sync subscription stores a board id in query; do not
  // turn another kind's search text into a fake forum option. A stored empty
  // query keeps an explicit empty option instead of defaulting the selection.
  const editingSync = Boolean(item && item.kind === "sehuatang_sync");
  renderSubscriptionForumOptions(editingSync ? (item.query || "") : "", editingSync);
  q("#subscription-prefix").value = (item?.conditions?.code_prefixes || []).join(",");
  q("#subscription-sources").value = (item?.sources || []).join(",");
  q("#subscription-forums").value = (item?.forums || []).join(",");
  q("#subscription-include-keywords").value = (item?.include_keywords || []).join(",");
  q("#subscription-exclude-keywords").value = (item?.exclude_keywords || []).join(",");
  q("#subscription-title-regex").value = item?.conditions?.title_regex || "";
  q("#subscription-required-tier").value = String(item?.required_tier || 0);
  q("#subscription-upgrade-enabled").checked = Boolean(item?.upgrade_enabled);
  q("#subscription-upgrade-cutoff").value = String(item?.upgrade_cutoff_tier || 4);
  q("#subscription-delay-hours").value = String(item?.delay_hours || 0);
  q("#subscription-upgrade-cleanup-mode").value = item?.upgrade_cleanup_mode || "default";
  q("#subscription-min-size").value = subscriptionBytesInput(item?.min_size_bytes);
  q("#subscription-max-size").value = subscriptionBytesInput(item?.max_size_bytes);
  q("#subscription-interval").value = String(item?.interval_minutes || 60);
  q("#subscription-initial-mode").value = item?.initial_mode || "watch";
  q("#subscription-delivery-target").value = item?.delivery_target || "auto";
  q("#subscription-save-path").value = item?.save_path || "";
  q("#subscription-skip-emby").checked = item ? Boolean(item.skip_emby_existing) : true;
  q("#subscription-auto-push").checked = Boolean(item?.auto_push);
  q("#subscription-notify").checked = Boolean(item?.notify_telegram);
  q("#subscription-preview-result").hidden = true;
  q("#subscription-preview-result").replaceChildren();
  q("#subscription-drawer-title").textContent = item ? "编辑订阅" : "新建订阅";
  q("#subscription-create").textContent = item ? "保存修改" : "创建订阅";
  q("#subscription-cancel-edit").hidden = !item;
  syncSubscriptionFormVisibility();
  syncSubscriptionEmbyFields();
  syncSubscriptionAutoName();
  // Capture the untouched field values now; save compares against this
  // snapshot so rounding or hidden fields can never rewrite old data.
  state.subscriptionBaseline = item ? subscriptionFormSnapshot() : null;
}

function resetSubscriptionForm() {
  fillSubscriptionForm(null);
  q("#subscription-name").value = "";
  q("#subscription-target-value").value = "";
  q("#subscription-query").value = "";
  q("#subscription-prefix").value = "";
  q("#subscription-sources").value = "";
  q("#subscription-forums").value = "";
  q("#subscription-include-keywords").value = "";
  q("#subscription-exclude-keywords").value = "";
  q("#subscription-title-regex").value = "";
  q("#subscription-required-tier").value = "0";
  q("#subscription-upgrade-enabled").checked = false;
  q("#subscription-upgrade-cutoff").value = "4";
  q("#subscription-delay-hours").value = "0";
  q("#subscription-upgrade-cleanup-mode").value = "default";
  q("#subscription-min-size").value = "0";
  q("#subscription-max-size").value = "0";
  q("#subscription-interval").value = "60";
  q("#subscription-initial-mode").value = "watch";
  q("#subscription-delivery-target").value = "auto";
  q("#subscription-save-path").value = "";
  q("#subscription-skip-emby").checked = true;
  q("#subscription-auto-push").checked = false;
  q("#subscription-notify").checked = false;
  state.subscriptionAutoName = "";
  syncSubscriptionFormVisibility();
  syncSubscriptionEmbyFields();
  syncSubscriptionAutoName();
}

function editSubscription(item) {
  if (!item) return;
  fillSubscriptionForm(item);
  openDrawer("subscription");
  loadSehuatangForums().then(() => {
    // The catalogue may have arrived after the form was seeded. Keep an
    // explicit board change made in the meantime; otherwise rebuild around the
    // stored id so an unknown or empty legacy value survives untouched.
    const selection = subscriptionForumSelection();
    renderSubscriptionForumOptions(selection.selected, selection.allowEmpty);
    syncSubscriptionNameHints();
  }).catch(() => {});
}

async function createSubscription(button) {
  const payload = subscriptionFormPayload();
  if (!payload.name) throw new Error("请填写订阅名称");
  const editing = Boolean(state.editingSubscriptionId);
  await withBusy(button, async () => {
    if (editing) {
      await api(`/api/subscriptions/${encodeURIComponent(state.editingSubscriptionId)}`, { method: "PUT", body: payload });
    } else {
      await api("/api/subscriptions", { method: "POST", body: payload });
    }
    toast(editing ? "订阅已更新" : "订阅已创建");
    resetSubscriptionForm();
    closeDrawer("subscription");
    await loadSubscriptions();
  });
}

async function previewSubscription(button) {
  const payload = subscriptionFormPayload();
  if (!payload.name) payload.name = "命中预览";
  await withBusy(button, async () => {
    const preview = await api("/api/subscriptions/preview?limit=25", { method: "POST", body: payload });
    renderSubscriptionPreview(preview);
  });
}

function renderSubscriptionPreview(preview) {
  const container = q("#subscription-preview-result");
  clear(container);
  container.hidden = false;
  const summary = [
    `扫描 ${Number(preview?.scanned || 0)}`,
    `命中 ${Number(preview?.matched || 0)}`,
    `等待资源 ${Number(preview?.waiting_resource || 0)}`,
    `可推送 ${Number(preview?.ready_to_push || 0)}`,
    `待确认 ${Number(preview?.pending_review || 0)}`,
    `Emby 已有 ${Number(preview?.skipped_emby || 0)}`,
  ].join(" · ");
  container.append(el("p", { className: "preview-summary", text: summary }));
  const samples = preview?.samples || [];
  if (!samples.length) {
    container.append(emptyState("当前表单没有命中任何影片。请放宽筛选条件后重试。"));
    return;
  }
  for (const sample of samples) {
    container.append(el(
      "div",
      { className: "preview-sample" },
      el("div", { className: "preview-sample-head" },
        el("b", { text: sample.code || "NO CODE" }),
        el("span", { className: `count-pill state-${sample.action || "waiting_resource"}`, text: subscriptionStateLabels[sample.action] || sample.action || "—" })),
      el("p", { text: [sample.title, sample.tier_label, sample.in_emby ? "Emby 已有" : "Emby 未入库"].filter(Boolean).join(" · ") }),
      el("p", { className: "fine-print", text: [sample.resource_name, sample.forum_name, sample.source_id].filter(Boolean).join(" · ") || "暂无可用资源" }),
    ));
  }
}

async function openSubscriptionItems(item) {
  if (!item?.id) return;
  state.subscriptionItemsId = item.id;
  state.subscriptionItemsState = "";
  q("#subscription-items-title").textContent = `订阅明细 · ${item.name || item.id}`;
  syncSubscriptionItemTabs();
  openDrawer("subscription-items");
  await loadSubscriptionItems();
}

function syncSubscriptionItemTabs() {
  for (const button of qAll("#subscription-item-tabs [data-subscription-item-state]")) {
    button.classList.toggle("is-active", (button.dataset.subscriptionItemState || "") === state.subscriptionItemsState);
  }
}

async function loadSubscriptionItems() {
  const container = q("#subscription-items-list");
  if (!state.subscriptionItemsId) return;
  showLoading(container, "正在读取订阅明细…");
  try {
    const params = new URLSearchParams({ limit: "200" });
    if (state.subscriptionItemsState) params.set("state", state.subscriptionItemsState);
    const data = await api(`/api/subscriptions/${encodeURIComponent(state.subscriptionItemsId)}/items?${params.toString()}`);
    renderSubscriptionItems(data.items || []);
  } catch (error) {
    clear(container);
    container.className = "card-list";
    container.append(emptyState(error.message));
  }
}

function renderSubscriptionItems(items) {
  const container = q("#subscription-items-list");
  clear(container);
  container.className = "card-list";
  if (!items.length) {
    container.append(emptyState("该状态下还没有订阅项。"));
    return;
  }
  for (const item of items) {
    const title = item.movie?.title || item.code || item.item_key;
    const waitingReason = item.metadata?.waiting_reason === "emby_baseline_pending"
      ? "等待 Emby 首次完整同步（自动推送已暂缓）"
      : item.metadata?.waiting_reason === "emby_baseline_check_failed"
        ? "暂时无法确认 Emby 入库状态（自动推送已暂缓）"
        : "";
    const meta = [
      el("div", { className: "meta-item" }, el("span", { text: "当前版本" }), el("b", { text: item.current_tier_label || "未识别" })),
      el("div", { className: "meta-item" }, el("span", { text: "目标版本" }), el("b", { text: item.desired_tier_label || "未识别" })),
      el("div", { className: "meta-item" }, el("span", { text: "资源" }), el("b", { text: item.resource?.name || item.resource_id || "—" })),
      el("div", { className: "meta-item" }, el("span", { text: "更新时间" }), el("b", { text: formatTime(item.updated_at) })),
    ];
    if (waitingReason) {
      meta.push(el("div", { className: "meta-item" }, el("span", { text: "暂缓原因" }), el("b", { text: waitingReason })));
    }
    const buttons = el("div", { className: "rule-card-actions" });
    if (item.state === "pending_review" || item.state === "waiting_resource") {
      const push = el("button", { className: "button primary small-button", type: "button", text: "立即推送" });
      push.disabled = !item.resource_id && !item.movie_id;
      push.addEventListener("click", () => actOnSubscriptionItem(item, "push", push).catch(reportError));
      buttons.append(push);
    }
    if (item.state !== "ignored") {
      const ignore = el("button", { className: "text-button", type: "button", text: "忽略" });
      ignore.addEventListener("click", () => actOnSubscriptionItem(item, "ignore", ignore).catch(reportError));
      buttons.append(ignore);
    }
    if (["user_deleted", "ignored", "completed", "skipped_emby"].includes(item.state)) {
      const retry = el("button", { className: "button subtle small-button", type: "button", text: "重新追片" });
      retry.addEventListener("click", () => actOnSubscriptionItem(item, "retry", retry).catch(reportError));
      buttons.append(retry);
    }
    container.append(el(
      "article",
      { className: "rule-card subscription-item-card" },
      el("div", { className: "rule-card-head" },
        el("span", { className: "status-badge", text: subscriptionStateLabels[item.state] || item.state }),
        el("h3", { text: `${item.code || item.item_key} · ${title}` })),
      el("div", { className: "meta-grid compact" },
        ...meta,
      ),
      buttons,
    ));
  }
}

async function actOnSubscriptionItem(item, action, button) {
  await withBusy(button, async () => {
    const updated = await api(`/api/subscriptions/${encodeURIComponent(item.subscription_id)}/items/${encodeURIComponent(item.item_key)}/action`, {
      method: "POST",
      body: { action },
    });
    const labels = { push: "已提交投递", ignore: "已忽略该订阅项", retry: "已重新追片" };
    toast(labels[action] || "操作完成");
    if (updated?.state) toast(`${updated.code || updated.item_key}：${subscriptionStateLabels[updated.state] || updated.state}`);
    await loadSubscriptionItems();
  });
}

async function quickSubscribeEntity(kind, value, button) {
  const normalized = String(value || "").trim();
  if (!normalized) throw new Error("缺少订阅目标");
  await withBusy(button, async () => {
    const created = await api("/api/subscriptions/quick", {
      method: "POST",
      body: { kind, value: normalized, auto_push: true, notify_telegram: false },
    });
    toast(`已订阅 ${created?.target_value || normalized}`);
  });
}

function renderTaskList(container, tasks, compact, emptyMessage) {
  if (!container) return;
  const signature = JSON.stringify(tasks.map((task) => [task.id, task.state, task.message, task.progress, task.error, task.result?.warnings?.length]));
  if (container.dataset.taskSignature === signature && !container.classList.contains("loading-block")) return;
  container.dataset.taskSignature = signature;
  clear(container);
  container.className = compact ? "compact-list" : "task-list";
  if (!tasks.length) {
    container.append(emptyState(emptyMessage || (compact ? "暂无任务。" : "还没有任务。榜单同步或采集启动后会显示在这里。")));
    return;
  }
  for (const task of tasks) {
    if (compact) container.append(createCompactTask(task));
    else container.append(createTaskCard(task));
  }
}

function progressBar(value, className) {
  const fill = el("i");
  fill.style.width = `${Math.max(2, Number(value) || 0)}%`;
  return el("span", { className }, fill);
}

function taskLogButton(task) {
  const label = taskDisplayLabel(task);
  return el("button", {
    className: "text-button",
    type: "button",
    text: "查看详情",
    attrs: { "aria-label": `查看详情：${label || "任务"}`, "aria-controls": "task-log-drawer" },
    onClick: () => openTaskLog(task),
  });
}

function stopTaskLog() {
  window.clearTimeout(openTaskLogSession?.timer);
  openTaskLogSession = null;
}

function openTaskLog(task) {
  stopTaskLog();
  const session = { id: task.id, signature: null, timer: null };
  openTaskLogSession = session;
  q("#task-log-title").textContent = taskDisplayLabel(task);
  q("#task-log-state").className = "status-badge";
  q("#task-log-state").textContent = "读取中";
  q("#task-log-duration").textContent = "";
  q("#task-log-percent").textContent = "";
  q("#task-log-progress").removeAttribute("value");
  q("#task-log-note").textContent = "正在读取日志…";
  q("#task-log-scroll").hidden = true;
  q("#task-log-entries").replaceChildren();
  closeQuickAccessDialog();
  openDrawer("task-log");
  refreshTaskLog(session);
}

function closeTaskLog() {
  stopTaskLog();
  closeDrawer("task-log");
}

function taskLogOpen() {
  const drawer = q("#task-log-drawer");
  return Boolean(drawer && !drawer.hidden);
}

async function refreshTaskLog(session) {
  let refresh = true;
  try {
    const data = await api(`/api/tasks/${encodeURIComponent(session.id)}/logs`);
    if (openTaskLogSession !== session || !taskLogOpen()) return;
    renderTaskLog(session, data);
    refresh = data.task.state === "running";
  } catch (error) {
    if (openTaskLogSession !== session || !taskLogOpen()) return;
    refresh = error.status !== 404 && error.code !== "auth_required";
    q("#task-log-note").textContent = refresh ? "暂时无法读取日志，正在重试…" : "这条任务日志已不在保留范围内。";
    if (!refresh) q("#task-log-state").textContent = "无法读取";
  } finally {
    if (refresh && openTaskLogSession === session && taskLogOpen()) {
      session.timer = window.setTimeout(() => refreshTaskLog(session), 2000);
    }
  }
}

function renderTaskLog(session, { task, entries = [], omitted = 0, omitted_after: omittedAfter = 1 }) {
  const running = task.state === "running";
  const elapsed = Math.max(0, Math.floor(((running ? Date.now() : Date.parse(task.finished_at)) - Date.parse(task.started_at)) / 1000));
  const stateBadge = q("#task-log-state");
  stateBadge.className = `status-badge ${task.state}`;
  stateBadge.textContent = taskStateLabels[task.state] || task.state;
  q("#task-log-duration").textContent = Number.isFinite(elapsed)
    ? `${running ? "已运行" : "耗时"} ${elapsed >= 60 ? `${Math.floor(elapsed / 60)} 分 ` : ""}${elapsed % 60} 秒` : "";
  q("#task-log-percent").textContent = `${task.progress}%`;
  q("#task-log-progress").value = task.progress;
  q("#task-log-note").textContent = ["task timed out", "任务运行超时"].includes(task.error) ? "超过任务运行时限。"
    : ["task canceled", "任务已取消"].includes(task.error) ? "任务已停止。"
    : task.error ? taskErrorMessage(task.error, task.kind)
    : running ? "运行中 · 每 2 秒更新" : "任务已结束 · 以下为执行记录";

  const signature = JSON.stringify([entries, omitted]);
  if (session.signature === signature) return;
  session.signature = signature;
  const scroll = q("#task-log-scroll");
  const follow = scroll.hidden || scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 24;
  const rows = entries.map((entry) => {
    const terminal = ["succeeded", "failed", "canceled"].includes(entry.event);
    const message = taskEventLabels[entry.event] || taskDisplayMessage(entry.message);
    return el("li", { className: `task-log-entry${terminal ? " is-terminal" : ""}${entry.event === "failed" ? " is-failed" : ""}` },
      el("time", { dateTime: entry.at, title: formatTime(entry.at), text: taskLogTime.format(new Date(entry.at)) }),
      el("span", { className: "task-log-step", text: `${entry.progress}%` }),
      el("span", { text: message }));
  });
  if (omitted > 0) rows.splice(omittedAfter, 0, el("li", { className: "task-log-omitted", text: `已省略 ${omitted} 条中间进度记录` }));
  q("#task-log-entries").replaceChildren(...rows);
  scroll.hidden = rows.length === 0;
  if (follow) scroll.scrollTop = scroll.scrollHeight;
}

function createCompactTask(task) {
  const warningCount = Array.isArray(task.result?.warnings) ? task.result.warnings.length : 0;
  const message = taskDisplayMessage(task.message);
  return el(
    "div",
    { className: "compact-item", dataset: { taskId: task.id } },
    el("span", { className: `status-badge ${task.state}`, text: taskStateLabels[task.state] || task.state }),
    el("span", {}, el("b", { text: taskDisplayLabel(task) }), el("small", { text: `${message}${warningCount ? ` · ${warningCount} 条详情未补全` : ""}` })),
    el("span", {}, task.state === "running" ? progressBar(task.progress, "progress-bar")
      : el("small", { text: formatTime(task.finished_at || task.started_at) }), taskLogButton(task)),
  );
}

function createTaskCard(task) {
  const card = el("article", { className: "task-card", dataset: { taskId: task.id } });
  const warningCount = Array.isArray(task.result?.warnings) ? task.result.warnings.length : 0;
  const message = taskDisplayMessage(task.message);
  const copy = el(
    "div",
    { className: "task-card-copy" },
    el("span", { className: `status-badge ${task.state}`, text: taskStateLabels[task.state] || task.state }),
    el("h3", { text: taskDisplayLabel(task) }),
    el("p", {
      text: `${message}${task.state === "running" ? ` ${task.progress || 0}%` : ""}${warningCount ? ` · ${warningCount} 条详情未补全` : ""}`,
    }),
  );
  if (task.state === "running") copy.append(progressBar(task.progress, "progress-bar task-progress"));
  if (task.error) copy.append(el("p", { className: "notice is-warn", text: taskErrorMessage(task.error, task.kind) }));
  const actions = el("div", { className: "task-actions" },
    el("span", { className: "fine-print", text: formatTime(task.started_at) }), taskLogButton(task));
  if (task.state === "running") {
    const cancel = el("button", { className: "button danger small-button", type: "button", text: "取消" });
    cancel.addEventListener("click", () => withBusy(cancel, async () => {
      await api(`/api/tasks/${encodeURIComponent(task.id)}/cancel`, { method: "POST", body: {} });
      toast("已请求取消任务");
      await refreshTasks();
      if (state.view === "tasks") await loadTaskCenter();
    }).catch(reportError));
    actions.append(cancel);
  }
  card.append(copy, actions);
  return card;
}

async function loadPool(forceSummary = false) {
  loadCollectionSummary(forceSummary);
  // Import history is loaded lazily when its drawer opens; opening the pool
  // must not fire /api/imports on every visit.
  await loadCollectionResults();
}

async function loadCollect() {
  const settings = state.settings || {};
  const ready = Boolean(settings.integrated_sources_ready);
  const status = q("#sehuatang-status");
  if (status) status.textContent = ready ? "Cookie 已配置，可以开始采集。" : "尚未配置 Cookie，请先到设置页完成。";
  await Promise.all([loadCollectionPlans(), loadCollectTasks()]);
  await loadSehuatangForums().catch(reportError);
  renderCollectionPlans();
}

async function loadCollectTasks() {
  const container = q("#collect-tasks");
  if (!container) return;
  showLoading(container, "正在读取采集任务…");
  try {
    const data = await api("/api/tasks?limit=40");
    const tasks = (data.tasks || []).filter((task) => task.kind === "sehuatang_sync");
    renderTaskList(container, tasks, true);
  } catch (error) {
    renderTaskList(container, [], true);
  }
}

const collectionIntervalLabels = {
  30: "每 30 分钟",
  60: "每小时",
  180: "每 3 小时",
  360: "每 6 小时",
  720: "每 12 小时",
  1440: "每天",
  4320: "每 3 天",
  10080: "每周",
};

function collectionForumLabel(plan) {
  const forum = (state.forums || []).find((item) => item.id === String(plan.forum_id || ""));
  const name = forum?.name || `分区 ${plan.forum_id || "—"}`;
  if (!plan.type_id) return name;
  if (plan.type_id === "all") return `${name} · 全部类型`;
  const type = (forum?.thread_types || []).find((item) => item.id === String(plan.type_id));
  return `${name} · ${type?.name || plan.type_id}`;
}

function collectionForumAllowed(forumID) {
  return (state.collectionForums || []).some((forum) => forum.id === String(forumID || ""));
}

function collectionIntervalLabel(minutes) {
  return collectionIntervalLabels[Number(minutes)] || `每 ${Number(minutes) || 0} 分钟`;
}

function collectionScheduleLabel(plan) {
  if (plan?.schedule_type === "cron") {
    const timezone = plan.cron_timezone || "Asia/Shanghai";
    return `Cron ${plan.cron_expression || "—"} · ${timezone}`;
  }
  return collectionIntervalLabel(plan?.interval_minutes);
}

function collectionPageLabel(plan) {
  const start = Math.max(1, Number(plan.start_page) || 1);
  const end = Math.max(start, Number(plan.end_page) || start);
  return start === end ? `第 ${start} 页` : `第 ${start}–${end} 页`;
}

async function loadCollectionPlans() {
  const container = q("#collection-plan-list");
  if (!container) return;
  showLoading(container, "正在读取采集计划…");
  try {
    const data = await api("/api/collection-plans");
    state.collectionPlans = Array.isArray(data.plans) ? data.plans : [];
    renderCollectionPlans();
  } catch (error) {
    clear(container);
    container.className = "collection-plan-list";
    container.append(emptyState(error.message));
  }
}

function renderCollectionPlans() {
  const container = q("#collection-plan-list");
  if (!container) return;
  clear(container);
  container.className = "collection-plan-list";
  const plans = state.collectionPlans || [];
  if (!plans.length) {
    const empty = emptyState("还没有定时采集计划。新建后可选择固定间隔或 Cron 表达式自动抓取并落库。");
    empty.className += " collection-plan-empty";
    container.append(empty);
    return;
  }
  for (const plan of plans) container.append(createCollectionPlanCard(plan));
}

function createCollectionPlanCard(plan) {
  const forumAvailable = collectionForumAllowed(plan.forum_id);
  const statusClass = !forumAvailable ? "failed" : !plan.enabled ? "pending" : plan.last_status === "failed" ? "failed" :
    plan.last_status === "running" ? "running" : plan.last_status === "completed" ? "succeeded" : "pending";
  const statusText = !forumAvailable ? "分区已停用" : !plan.enabled ? "已暂停" : plan.last_status === "failed" ? "上次失败" :
    plan.last_status === "running" ? "运行中" : "正常";
  const card = el("article", { className: `collection-plan-card${plan.enabled ? "" : " is-paused"}` });
  const head = el("div", { className: "collection-plan-head" },
    el("span", { className: `status-badge ${statusClass}`, text: statusText }),
    el("h3", { text: plan.name || "未命名计划", title: plan.name || "" }));
  const tags = el("div", { className: "collection-plan-tags" },
    el("span", { className: "tag", text: collectionForumLabel(plan) }),
    el("span", { className: "tag", text: collectionPageLabel(plan) }),
    el("span", { className: "tag", text: collectionScheduleLabel(plan) }));
  if ((plan.include_keywords || []).length) {
    tags.append(el("span", { className: "tag", text: `含 ${(plan.include_keywords || []).join(" / ")}` }));
  }
  if ((plan.exclude_keywords || []).length) {
    tags.append(el("span", { className: "tag", text: `排除 ${(plan.exclude_keywords || []).join(" / ")}` }));
  }
  if (!forumAvailable) {
    tags.append(el("span", { className: "tag", text: "原分区已不在定时采集范围，请编辑并重新选择" }));
  }
  const times = el("div", { className: "collection-plan-times" },
    el("span", {}, "上次 ", el("b", { text: plan.last_run_at ? formatTime(plan.last_run_at) : "尚未执行" })),
    el("span", {}, "下次 ", el("b", { text: plan.enabled ? formatTime(plan.next_run_at) : "已暂停" })));
  const stats = el("div", { className: "collection-plan-stats" },
    collectionPlanStat("帖子", plan.last_posts),
    collectionPlanStat("资源", plan.last_resources),
    collectionPlanStat("上次", plan.last_status === "completed" ? "完成" : plan.last_status === "failed" ? "失败" : "—"));
  const run = el("button", { className: "button subtle small-button", type: "button", text: "立即运行" });
  run.disabled = !plan.enabled || !forumAvailable;
  run.addEventListener("click", () => withBusy(run, async () => {
    const task = await api(`/api/collection-plans/${encodeURIComponent(plan.id)}/run`, { method: "POST", body: {} });
    toast("采集计划已开始运行");
    await refreshTasks();
    await loadCollectTasks();
    highlightTask(task.id);
  }).catch(reportError));
  const toggle = el("button", {
    className: "button ghost small-button", type: "button",
    text: plan.enabled ? "暂停" : "启用",
  });
  toggle.disabled = !forumAvailable;
  toggle.addEventListener("click", () => withBusy(toggle, async () => {
    await saveCollectionPlanPayload(plan.id, collectionPlanPayloadFromPlan(plan, { enabled: !plan.enabled }));
    toast(plan.enabled ? "采集计划已暂停" : "采集计划已启用");
    await loadCollectionPlans();
  }).catch(reportError));
  const edit = el("button", { className: "button ghost small-button", type: "button", text: "编辑" });
  edit.addEventListener("click", () => openCollectionPlanEditor(plan));
  const remove = el("button", { className: "text-button danger-text", type: "button", text: "删除" });
  remove.addEventListener("click", () => withBusy(remove, async () => {
    if (!window.confirm(`删除定时采集「${plan.name}」？已采集的数据不会被删除。`)) return;
    await api(`/api/collection-plans/${encodeURIComponent(plan.id)}`, { method: "DELETE" });
    if (state.editingCollectionPlanId === plan.id) resetCollectionPlanForm();
    toast("采集计划已删除");
    await loadCollectionPlans();
  }).catch(reportError));
  card.append(head, tags, times, stats,
    el("div", { className: "collection-plan-actions" }, run, toggle, edit, remove));
  return card;
}

function collectionPlanStat(label, value) {
  const text = typeof value === "number" ? Number(value).toLocaleString("zh-CN") : String(value ?? "—");
  return el("div", { className: "collection-plan-stat" }, el("span", { text: label }), el("strong", { text }));
}

function collectionPlanPayloadFromPlan(plan, overrides = {}) {
  return {
    name: plan.name || "",
    enabled: overrides.enabled ?? Boolean(plan.enabled),
    forum_id: String(plan.forum_id || ""),
    type_id: String(plan.type_id || ""),
    start_page: Number(plan.start_page) || 1,
    end_page: Number(plan.end_page) || 1,
    interval_minutes: Number(plan.interval_minutes) || 360,
    schedule_type: plan.schedule_type === "cron" ? "cron" : "interval",
    cron_expression: plan.cron_expression || "",
    cron_timezone: plan.cron_timezone || "Asia/Shanghai",
    include_keywords: plan.include_keywords || [],
    exclude_keywords: plan.exclude_keywords || [],
  };
}

async function loadSehuatangForums() {
  const data = await api("/api/sehuatang/forums");
  const forums = Array.isArray(data.forums) ? data.forums : [];
  const collectionForums = Array.isArray(data.collection_forums) ? data.collection_forums : forums;
  state.forums = forums;
  state.collectionForums = collectionForums;
  state.defaultForumId = String(data.default_forum_id || "103").trim() || "103";
  const select = q("#sehuatang-forum");
  if (!select) return;
  const previous = localStorage.getItem("sehuatang.forum_id") || data.default_forum_id || "103";
  clear(select);
  const groups = new Map();
  for (const forum of collectionForums) {
    const group = forum.group || "其他";
    if (!groups.has(group)) groups.set(group, []);
    groups.get(group).push(forum);
  }
  for (const [group, entries] of groups) {
    const optgroup = el("optgroup", { label: group });
    for (const forum of entries) optgroup.append(el("option", { value: forum.id, text: forum.name }));
    select.append(optgroup);
  }
  select.value = Array.from(select.options).some((option) => option.value === previous)
    ? previous
    : (collectionForums.some((forum) => forum.id === String(data.default_forum_id || "103"))
      ? String(data.default_forum_id || "103")
      : (collectionForums[0]?.id || ""));
  updateSehuatangThreadTypes();
}

function selectedSehuatangForum() {
  const forumId = q("#sehuatang-forum")?.value || "";
  return (state.forums || []).find((forum) => forum.id === forumId) || null;
}

function updateSehuatangThreadTypes() {
  const forum = selectedSehuatangForum();
  const wrap = q("#sehuatang-thread-type-wrap");
  const select = q("#sehuatang-thread-type");
  const note = q("#sehuatang-forum-note");
  if (!select || !wrap || !note) return;
  const types = Array.isArray(forum?.thread_types) ? forum.thread_types : [];
  clear(select);
  wrap.hidden = !types.length;
  if (!types.length) {
    note.textContent = forum?.note || "按分区单独采集，固定串行请求并由源站限速（默认 2 秒/次），不要同时开多个采集任务。";
    return;
  }
  for (const threadType of types) {
    select.append(el("option", {
      value: threadType.id,
      text: `${threadType.name}${threadType.recommended ? "（推荐）" : ""}`,
    }));
  }
  select.append(el("option", { value: "all", text: "全部类型（可能含版务 / 新闻）" }));
  const saved = localStorage.getItem(`sehuatang.type.${forum.id}`) || forum.default_thread_type_id || "";
  select.value = Array.from(select.options).some((option) => option.value === saved) ? saved : "all";
  note.textContent = forum.note || "该板块包含多种主题，默认只采内容主题，避免把版务和新闻当资源。";
}

async function syncSehuatang(pages, forumId, typeId, button) {
  await withBusy(button, async () => {
    const task = await api("/api/sehuatang/sync", {
      method: "POST",
      body: {
        max_pages: Number(pages) || 1,
        forum_id: String(forumId || ""),
        type_id: String(typeId || ""),
      },
    });
    toast("SeHuaTang 采集任务已启动");
    const status = q("#sehuatang-status");
    if (status) status.replaceChildren("采集任务已启动。", taskLogButton(task));
    await refreshTasks();
    await loadCollectTasks();
    highlightTask(task.id);
  });
}

function highlightTask(id) {
  if (!id) return;
  window.setTimeout(() => {
    const target = q(`[data-task-id="${CSS.escape(id)}"]`);
    if (target) target.scrollIntoView({ behavior: "smooth", block: "center" });
  }, 250);
}

// Settings cards are saved independently. Every card renders at once, so the
// jump bar only scrolls instead of hiding the other cards behind tabs.
const settingsAnchorMap = {
  sources: "settings-section-sources",
  downloaders: "settings-section-downloaders",
  network: "settings-section-network",
  emby: "settings-section-emby",
  telegram: "settings-section-telegram",
  account: "settings-section-account",
  appearance: "settings-section-appearance",
};

async function loadSettings() {
  // Every endpoint is requested in parallel so all cards and status pills are
  // ready at once; one failing endpoint must not blank the other cards.
  const [integrations, proxy, account] = await Promise.allSettled([
    api("/api/settings/integrations"),
    api("/api/settings/proxy"),
    api("/api/settings/account"),
  ]);
  if (integrations.status === "fulfilled") {
    const data = integrations.value;
    state.csrf = data.csrf_token || state.csrf;
    state.settings = data.settings;
    fillSettings(data.settings);
  }
  if (proxy.status === "fulfilled") {
    fillProxySettings(proxy.value);
  } else {
    showCardFeedback(q("#proxy-notice"), "读取网络代理配置失败，请稍后重试。", "is-error");
  }
  if (account.status === "fulfilled") {
    state.csrf = account.value.csrf_token || state.csrf;
    fillAccountSettings(account.value);
  } else {
    fillAccountSettings({ enabled: false });
    showCardFeedback(q("#account-feedback"), "读取登录账号状态失败，请稍后重试。", "is-error");
  }
  if (state.settingsTab) {
    scrollToSettingsSection(state.settingsTab);
    state.settingsTab = "";
  }
  if (integrations.status === "rejected") throw integrations.reason;
  if (proxy.status === "rejected") throw proxy.reason;
}

function scrollToSettingsSection(group, behavior = "smooth") {
  const anchor = settingsAnchorMap[group];
  if (!anchor) return;
  const target = document.getElementById(anchor);
  if (target) target.scrollIntoView({ behavior, block: "start" });
}

function setCardStatus(node, label, tone) {
  if (!node) return;
  node.className = `setting-status-pill ${tone}`;
  node.textContent = label;
}

// Saved secrets never round-trip through the API, so a filled field means
// "leave unchanged" and the placeholder has to say so.
function setSecretPlaceholder(node, present, hint) {
  if (!node) return;
  node.placeholder = present ? "已配置，留空表示不修改" : hint;
}

function showCardFeedback(node, message, tone = "") {
  if (!node) return;
  node.textContent = message || "";
  node.className = `card-feedback ${tone}`.trim();
  node.hidden = !message;
}

function fillAccountSettings(account) {
  if (!account) return;
  state.account = account;
  state.csrf = account.csrf_token || state.csrf;
  const enabled = Boolean(account.enabled);
  q("#setting-account-current-user").value = account.username || "";
  for (const node of qAll('[data-settings-card="account"] input, [data-settings-card="account"] button')) {
    node.disabled = !enabled;
  }
  setCardStatus(
    q("#account-status"),
    enabled ? "已启用" : "未启用",
    enabled ? "is-configured" : "is-unconfigured",
  );
  const feedback = q("#account-feedback");
  if (!enabled) {
    showCardFeedback(
      feedback,
      "Web 登录未启用：请先在服务端配置 MGB_AUTH_USER 与 MGB_AUTH_PASSWORD，重启后即可在此修改账号。",
      "is-error",
    );
  } else if (feedback && !feedback.hidden && feedback.textContent.startsWith("Web 登录未启用")) {
    showCardFeedback(feedback, "");
  }
}

// Account credentials never enter state or localStorage. The browser submits
// them once over the same-origin JSON API and the fields are cleared.
async function saveAccountCard(button) {
  const feedback = q("#account-feedback");
  await withCardFeedback(button, feedback, async () => {
    if (!state.account?.enabled) {
      throw new Error("Web 登录未启用，无法修改账号");
    }
    const current = q("#setting-account-current-password").value;
    const username = q("#setting-account-username").value.trim();
    const password = q("#setting-account-password").value;
    const confirm = q("#setting-account-confirm").value;
    if (!current) {
      throw new Error("请输入当前密码");
    }
    if (!username && !password) {
      throw new Error("用户名和新密码至少修改一项");
    }
    if (password && password.length < 8) {
      throw new Error("新密码至少需要 8 位");
    }
    if (password && password !== confirm) {
      throw new Error("两次输入的新密码不一致");
    }
    const data = await api("/api/settings/account", {
      method: "PUT",
      body: {
        current_password: current,
        username,
        password,
      },
    });
    for (const id of [
      "#setting-account-current-password",
      "#setting-account-username",
      "#setting-account-password",
      "#setting-account-confirm",
    ]) {
      const node = q(id);
      if (node) node.value = "";
    }
    const updatedUsername = data?.username || username || state.account.username;
    state.account = { enabled: true, username: updatedUsername };
    q("#setting-account-current-user").value = updatedUsername || "";
    showCardFeedback(feedback, "账号已更新，当前会话已失效，正在转到登录页…", "is-ok");
    toast("账号已更新，请使用新账号重新登录");
    window.setTimeout(() => {
      location.assign("/login");
    }, 1500);
  });
}

function fillSettings(settings) {
  if (!settings) return;
  q("#setting-avfan-url").value = settings.avfan_base_url || "";
  const avfanCookie = q("#setting-avfan-cookie");
  avfanCookie.value = "";
  setSecretPlaceholder(avfanCookie, settings.avfan_cookie_present, "粘贴完整 Cookie，至少包含 sess_af 与 remember_token");
  q("#setting-auto-sync").checked = Boolean(settings.auto_sync);
  q("#setting-sync-interval").value = settings.sync_interval_minutes || 30;
  q("#setting-sehuatang-url").value = settings.sehuatang_base_url || "";
  const sehuatangCookie = q("#setting-sehuatang-cookie");
  sehuatangCookie.value = "";
  setSecretPlaceholder(sehuatangCookie, settings.sehuatang_cookie_present, "粘贴完整 Cookie");
  q("#setting-javdb-enabled").checked = Boolean(settings.javdb_enabled);
  q("#setting-javdb-metadata").checked = settings.javdb_metadata !== false;
  q("#setting-javdb-search").checked = settings.javdb_search !== false;
  q("#setting-javdb-ranking").checked = Boolean(settings.javdb_ranking);
  const javdbUser = q("#setting-javdb-user");
  javdbUser.value = "";
  setSecretPlaceholder(javdbUser, settings.javdb_app_username_present, "可选，用于 App API 登录");
  const javdbPass = q("#setting-javdb-pass");
  javdbPass.value = "";
  setSecretPlaceholder(javdbPass, settings.javdb_app_password_present, "可选，留空表示不修改");
  const javdbCookie = q("#setting-javdb-cookie");
  javdbCookie.value = "";
  setSecretPlaceholder(javdbCookie, settings.javdb_cookie_present, "可选，用于网页通道搜索、详情与 Top250");
  const javdbApiKey = q("#setting-javdb-api-key");
  javdbApiKey.value = "";
  setSecretPlaceholder(javdbApiKey, settings.javdb_app_key_present, "可选，填入后优先走 App JSON 接口");
  q("#setting-javdb-url").value = settings.javdb_base_url || "https://javdb.com";
  q("#setting-javdb-app-url").value = settings.javdb_app_base_url || "https://jdforrepam.com/api";
  q("#setting-javdb-interval").value = settings.javdb_min_interval_seconds || 5;
  q("#setting-javdb-hourly-limit").value = settings.javdb_hourly_limit || 60;
  syncJavDBFormState(settings);
  q("#setting-qb-url").value = settings.qbittorrent_url || "";
  q("#setting-qb-user").value = settings.qbittorrent_user || "";
  const qbPasswordField = q("#setting-qb-pass");
  qbPasswordField.value = "";
  setSecretPlaceholder(qbPasswordField, settings.qbittorrent_password_present, "请输入 qBittorrent 密码");
  q("#setting-qb-save").value = settings.qbittorrent_save_dir || "";
  q("#setting-cd2-url").value = settings.cd2_url || "";
  q("#setting-cd2-auth").value = settings.cd2_auth_mode === "password" ? "password" : "token";
  q("#setting-cd2-user").value = settings.cd2_username || "";
  const cd2PasswordField = q("#setting-cd2-pass");
  cd2PasswordField.value = "";
  setSecretPlaceholder(cd2PasswordField, settings.cd2_password_present, "请输入 CloudDrive2 密码");
  const cd2TokenField = q("#setting-cd2-token");
  cd2TokenField.value = "";
  setSecretPlaceholder(cd2TokenField, settings.cd2_token_present, "请输入 CloudDrive2 API Token");
  q("#setting-cd2-save").value = settings.cd2_save_dir || "";
  syncCD2AuthFields();
  q("#flaresolverr-endpoint").value = settings.flaresolverr_endpoint || "";
  fillEmbySettings(settings);
  fillTelegramSettings(settings);
  state.upgradeDefaults = {
    mode: settings.upgrade_cleanup_default_mode || "confirm",
    allowDelete: Boolean(settings.emby_allow_delete),
  };
  syncUpgradeChrome();
  setCardStatus(
    q("#avfan-status"),
    settings.avfan_cookie_present ? "已登录" : "未配置登录态",
    settings.avfan_cookie_present ? "is-configured" : "is-unconfigured",
  );
  setCardStatus(
    q("#sehuatang-status"),
    settings.integrated_sources_ready ? "已配置" : "未配置",
    settings.integrated_sources_ready ? "is-configured" : "is-unconfigured",
  );
  setCardStatus(
    q("#qbittorrent-status"),
    settings.qbittorrent_ready ? "已配置" : "未配置",
    settings.qbittorrent_ready ? "is-configured" : "is-unconfigured",
  );
  setCardStatus(
    q("#cd2-status"),
    settings.cd2_ready ? "已配置" : "未配置",
    settings.cd2_ready ? "is-configured" : "is-unconfigured",
  );
  setCardStatus(
    q("#flaresolverr-status"),
    settings.flaresolverr_configured
      ? settings.flaresolverr_enabled
        ? "已启用"
        : "已配置 · 未启用"
      : "未配置",
    settings.flaresolverr_configured && settings.flaresolverr_enabled ? "is-configured" : "is-unconfigured",
  );
  syncJavDBVisibility();
  syncSubscriptionEmbyFields();
  if (settings.load_warning) toast(settings.load_warning, true);
}

function fillEmbySettings(settings) {
  q("#setting-emby-enabled").checked = Boolean(settings.emby_enabled);
  q("#setting-emby-url").value = settings.emby_url || "";
  const apiKey = q("#setting-emby-api-key");
  apiKey.value = "";
  setSecretPlaceholder(apiKey, settings.emby_api_key_present, "已配置，留空表示不修改");
  q("#setting-emby-user-id").value = settings.emby_user_id || "";
  q("#setting-emby-auto-sync").checked = Boolean(settings.emby_auto_sync);
  q("#setting-emby-interval").value = settings.emby_sync_interval_minutes || 60;
  q("#setting-emby-allow-delete").checked = Boolean(settings.emby_allow_delete);
  renderEmbyLibraries(settings.emby_library_ids || [], settings.emby_library_names || {});
  const baseline = q("#emby-baseline");
  if (baseline) baseline.disabled = !(settings.emby_enabled && settings.emby_ready);
  renderEmbyWebhookURL("");
  const present = Boolean(settings.emby_webhook_token_present);
  q("#emby-webhook-box").hidden = !present;
  if (present) {
    loadEmbyWebhookURL().catch(() => {});
  }
  applyEmbyStatus(settings.emby_status, settings.emby_last_event_at);
}

// applyEmbyStatus distinguishes "never configured", "configured but no callback
// received yet" and "a real media event was accepted", with the event time.
function applyEmbyStatus(status, lastEventAt) {
  const node = q("#emby-status");
  const detail = q("#emby-status-detail");
  if (!node) return;
  const when = lastEventAt ? formatTime(lastEventAt) : "";
  if (status === "active") {
    setCardStatus(node, "回调已验证", "is-configured");
    node.title = when ? `最近一次有效回调：${when}` : "已收到有效回调";
    if (detail) detail.textContent = when ? `最近收到有效回调：${when}` : "已收到有效回调。";
    return;
  }
  if (status === "awaiting_callback") {
    setCardStatus(node, "等待回调验证", "is-configured");
    node.title = "连接已配置，尚未收到有效回调；请在 Emby 中触发一次入库、更新或删除。";
    if (detail) detail.textContent = "连接已配置，尚未收到有效回调；可在 Emby 中触发一次入库、更新或删除来验证回调。";
    return;
  }
  setCardStatus(node, "未配置", "is-unconfigured");
  node.title = "填写 Emby 地址与 API Key 后验证连接并生成 Webhook。";
  if (detail) detail.textContent = "";
}

function renderEmbyWebhookURL(value) {
  const box = q("#emby-webhook-box");
  const input = q("#setting-emby-webhook-url");
  if (input) input.value = value || "";
  if (box) box.hidden = !value;
}

// loadEmbyWebhookURL asks the server to re-derive the copyable URL from the
// stored token; the token itself never enters the settings payload.
async function loadEmbyWebhookURL() {
  const result = await api("/api/settings/integrations/emby/webhook");
  renderEmbyWebhookURL(result.webhook_url || "");
  return result.webhook_url || "";
}


// renderEmbyLibraries keeps the saved selection visible even before the Emby
// server is reachable; "读取媒体库" later merges in the server's real list.
function renderEmbyLibraries(ids, names) {
  const container = q("#emby-library-list");
  if (!container) return;
  clear(container);
  const selected = new Set((ids || []).map((id) => String(id)));
  const entries = [];
  const seen = new Set();
  for (const id of selected) {
    const key = String(id);
    seen.add(key);
    entries.push({ id: key, name: (names || {})[key] || key });
  }
  for (const [id, name] of Object.entries(names || {})) {
    if (seen.has(String(id))) continue;
    entries.push({ id: String(id), name: name || String(id) });
  }
  if (!entries.length) {
    container.append(el("small", { className: "field-hint", text: "尚未读取媒体库；不选择表示监控全部电影库。" }));
    return;
  }
  for (const entry of entries) {
    const checkbox = el("input", { type: "checkbox", className: "switch-input" });
    checkbox.checked = selected.has(entry.id);
    checkbox.dataset.libraryId = entry.id;
    checkbox.dataset.libraryName = entry.name || "";
    container.append(el("label", { className: "switch-row compact" },
      el("span", { className: "switch-text" },
        el("b", { text: entry.name || entry.id }),
        el("small", { text: entry.id })),
      checkbox));
  }
}

function embyLibrarySelection() {
  const ids = [];
  const names = {};
  for (const input of qAll("#emby-library-list input[data-library-id]")) {
    if (!input.checked) continue;
    const id = input.dataset.libraryId || "";
    if (!id) continue;
    ids.push(id);
    names[id] = input.dataset.libraryName || id;
  }
  return { ids, names };
}

// embyDraft owns only this card's fields; a blank API key is omitted so a save
// never overwrites the encrypted secret with an empty string. The webhook token
// is provisioned and rotated server-side, never typed into this form.
function embyDraft() {
  const selection = embyLibrarySelection();
  const patch = {
    emby_enabled: q("#setting-emby-enabled").checked,
    emby_url: q("#setting-emby-url").value.trim(),
    emby_user_id: q("#setting-emby-user-id").value.trim(),
    emby_auto_sync: q("#setting-emby-auto-sync").checked,
    emby_sync_interval_minutes: Number(q("#setting-emby-interval").value) || 60,
    emby_library_ids: selection.ids,
    emby_library_names: selection.names,
    emby_allow_delete: q("#setting-emby-allow-delete").checked,
  };
  const apiKey = q("#setting-emby-api-key").value.trim();
  if (apiKey) patch.emby_api_key = apiKey;
  return patch;
}

async function provisionEmbyWebhook(button, rotate = false) {
  const feedback = q("#emby-feedback");
  await withCardFeedback(button, feedback, async () => {
    showCardFeedback(feedback, rotate ? "正在轮换 Webhook 令牌…" : "正在验证 Emby 连接并生成 Webhook…");
    const result = await api("/api/settings/integrations/emby/webhook", {
      method: "POST",
      body: {
        url: q("#setting-emby-url").value.trim(),
        api_key: q("#setting-emby-api-key").value.trim(),
        rotate,
      },
    });
    renderEmbyWebhookURL(result.webhook_url || "");
    if (result.settings) {
      q("#setting-emby-enabled").checked = Boolean(result.settings.emby_enabled);
      applyEmbyStatus(result.settings.emby_status, result.settings.emby_last_event_at);
    }
    const message = rotate
      ? "Webhook 令牌已轮换，请把新地址更新到 Emby。"
      : "Emby 连接正常，Webhook 地址已生成，请复制到 Emby Webhook 插件。";
    showCardFeedback(feedback, message, "is-ok");
    toast(rotate ? "Webhook 令牌已轮换" : "Webhook 地址已生成");
  });
}

async function copyEmbyWebhook() {
  const input = q("#setting-emby-webhook-url");
  const value = input?.value || (await loadEmbyWebhookURL());
  if (!value) throw new Error("Webhook 地址尚未生成");
  await copyText(value);
  toast("Webhook 地址已复制");
}

async function saveEmbyCard(button) {
  const feedback = q("#emby-feedback");
  await withCardFeedback(button, feedback, async () => {
    const draft = embyDraft();
    await saveIntegrationPatch(draft);
    showCardFeedback(feedback, draft.emby_enabled ? "Emby 配置已保存并生效。" : "Emby 配置已保存（当前未启用）。", "is-ok");
    toast("Emby 配置已保存");
  });
}

async function testEmbyCard(button) {
  const feedback = q("#emby-feedback");
  await withCardFeedback(button, feedback, async () => {
    showCardFeedback(feedback, "正在保存当前草稿并测试 Emby 连接…");
    await saveIntegrationPatch(embyDraft());
    const result = await api("/api/settings/integrations/test", {
      method: "POST",
      body: { target: "emby" },
    });
    const identity = [result?.server_name, result?.version].filter(Boolean).join(" · ");
    const message = `Emby 连接正常${identity ? `（${identity}）` : ""} · ${result?.latency_ms ?? 0} ms`;
    showCardFeedback(feedback, message, "is-ok");
    toast(message);
  });
}

async function loadEmbyLibraries(button) {
  const feedback = q("#emby-feedback");
  await withCardFeedback(button, feedback, async () => {
    showCardFeedback(feedback, "正在保存当前草稿并读取 Emby 媒体库…");
    await saveIntegrationPatch(embyDraft());
    const result = await api("/api/emby/libraries");
    const selected = new Set(embyLibrarySelection().ids);
    const names = {};
    let offered = 0;
    for (const library of result.libraries || []) {
      if (!library?.id) continue;
      if (library.collection_type && library.collection_type !== "movies") continue;
      names[String(library.id)] = library.name || String(library.id);
      offered += 1;
    }
    renderEmbyLibraries(Array.from(selected), names);
    showCardFeedback(feedback, `已读取 ${offered} 个电影媒体库，勾选后保存。`, "is-ok");
  });
}

function syncJavDBFormState(settings = state.settings || {}) {
  const enabledInput = q("#setting-javdb-enabled");
  const subSwitches = q("#javdb-sub-switches");
  if (subSwitches && enabledInput) subSwitches.hidden = !enabledInput.checked;
  const clearBtn = q("#clear-javdb");
  if (clearBtn) clearBtn.hidden = !Boolean(settings.javdb_configured);
  const guardAlert = q("#javdb-guard-alert");
  const guardMessage = q("#javdb-guard-message");
  const guardState = settings.javdb_guard_state || "ok";
  if (guardAlert && guardMessage) {
    const showAlert = Boolean(settings.javdb_enabled) && guardState !== "ok";
    guardAlert.hidden = !showAlert;
    guardMessage.textContent = settings.javdb_guard_reason || "JavDB 当前处于风控保护状态。";
  }
  const statusPill = q("#javdb-status");
  if (!settings.javdb_enabled) {
    setCardStatus(statusPill, "未启用", "is-unconfigured");
  } else if (guardState === "blocked") {
    setCardStatus(statusPill, "风控熔断", "is-locked");
  } else if (guardState === "cooldown") {
    setCardStatus(statusPill, "风控冷却", "is-locked");
  } else if (guardState === "quota") {
    setCardStatus(statusPill, "配额暂停", "is-locked");
  } else if (settings.javdb_active_channel === "app") {
    setCardStatus(statusPill, settings.javdb_has_login ? "已启用 · App API" : "已启用 · App匿名", "is-configured");
  } else {
    setCardStatus(statusPill, settings.javdb_has_login ? "已启用 · 网页登录" : "已启用 · 网页匿名", "is-configured");
  }
  const advBadge = q("#javdb-advanced-badge");
  if (advBadge) {
    const active = [];
    if (settings.javdb_app_key_present) active.push("App Key");
    if ((settings.javdb_base_url && settings.javdb_base_url !== "https://javdb.com") ||
      (settings.javdb_app_base_url && settings.javdb_app_base_url !== "https://jdforrepam.com/api")) {
      active.push("自定义地址");
    }
    const interval = Number(settings.javdb_min_interval_seconds) || 5;
    const hourly = Number(settings.javdb_hourly_limit) || 60;
    if (interval !== 5 || hourly !== 60) active.push(`${interval}s/${hourly}次`);
    advBadge.hidden = active.length === 0;
    advBadge.textContent = active.join(" · ");
  }
}

function syncCD2AuthFields() {
  const passwordMode = q("#setting-cd2-auth").value === "password";
  const passwordFields = q("#cd2-password-fields");
  if (passwordFields) passwordFields.hidden = !passwordMode;
  const tokenField = q("#cd2-token-field");
  if (tokenField) tokenField.hidden = passwordMode;
}

// integrationBaseline rebuilds a complete integrations.Update payload from the
// last saved settings. internal/integrations/manager.go assigns AutoSync
// directly instead of via firstNonEmpty, so a per-card save has to submit the
// whole baseline and then override only its own fields — otherwise saving one
// card would flip another card's auto-sync or blank its endpoints. Blank secret
// fields are omitted, which keeps the encrypted values stored server-side.
function integrationBaseline() {
  const settings = state.settings || {};
  return {
    avfan_base_url: settings.avfan_base_url || "",
    sehuatang_base_url: settings.sehuatang_base_url || "",
    qbittorrent_url: settings.qbittorrent_url || "",
    qbittorrent_user: settings.qbittorrent_user || "",
    qbittorrent_save_dir: settings.qbittorrent_save_dir || "",
    cd2_url: settings.cd2_url || "",
    cd2_auth_mode: settings.cd2_auth_mode || "token",
    cd2_username: settings.cd2_username || "",
    cd2_save_dir: settings.cd2_save_dir || "",
    auto_sync: Boolean(settings.auto_sync),
    sync_interval_minutes: Number(settings.sync_interval_minutes) || 30,
    javdb_enabled: Boolean(settings.javdb_enabled),
    javdb_metadata: settings.javdb_metadata !== false,
    javdb_search: settings.javdb_search !== false,
    javdb_ranking: Boolean(settings.javdb_ranking),
    javdb_base_url: settings.javdb_base_url || "https://javdb.com",
    javdb_app_base_url: settings.javdb_app_base_url || "https://jdforrepam.com/api",
    javdb_min_interval_seconds: Number(settings.javdb_min_interval_seconds) || 5,
    javdb_hourly_limit: Number(settings.javdb_hourly_limit) || 60,
    flaresolverr_enabled: Boolean(settings.flaresolverr_enabled),
    emby_enabled: Boolean(settings.emby_enabled),
    emby_url: settings.emby_url || "",
    emby_user_id: settings.emby_user_id || "",
    emby_auto_sync: Boolean(settings.emby_auto_sync),
    emby_sync_interval_minutes: Number(settings.emby_sync_interval_minutes) || 60,
    emby_library_ids: settings.emby_library_ids || [],
    emby_library_names: settings.emby_library_names || {},
    emby_allow_delete: Boolean(settings.emby_allow_delete),
  };
}

async function saveIntegrationPatch(patch, button = null, feedback = null) {
  const payload = Object.assign(integrationBaseline(), patch || {});
  const operation = async () => {
    const data = await api("/api/settings/integrations", {
      method: "PUT",
      body: payload,
    });
    state.settings = data.settings;
    state.csrf = data.csrf_token || state.csrf;
    fillSettings(data.settings);
    return data.settings;
  };
  if (!button && !feedback) return operation();
  return withCardFeedback(button, feedback, operation);
}

// withCardFeedback keeps every card's result (success, timing, or the exact
// error) next to the button that produced it instead of a shared footer bar.
async function withCardFeedback(button, feedback, operation) {
  try {
    return await withBusy(button, operation);
  } catch (error) {
    showCardFeedback(feedback, error?.message || "操作失败，请稍后重试。", "is-error");
    throw error;
  }
}

function syncIntervalFromForm() {
  const raw = Number(q("#setting-sync-interval").value);
  if (!Number.isFinite(raw)) return 30;
  return Math.min(1440, Math.max(5, Math.round(raw)));
}

async function saveAVFanCard(button) {
  const feedback = q("#avfan-feedback");
  const cookieInput = q("#setting-avfan-cookie");
  const cookie = cookieInput.value.trim();
  await withCardFeedback(button, feedback, async () => {
    await saveIntegrationPatch({
      avfan_base_url: q("#setting-avfan-url").value.trim(),
      auto_sync: q("#setting-auto-sync").checked,
      sync_interval_minutes: syncIntervalFromForm(),
    });
    if (!cookie) {
      showCardFeedback(feedback, "AVFan 基础配置已保存。", "is-ok");
      toast("AVFan 配置已保存");
      return;
    }
    // A pasted cookie is only useful once the login endpoint verifies and
    // encrypts it, so saving the card chains straight into that call instead of
    // silently dropping what the user just typed.
    try {
      const data = await api("/api/settings/integrations/avfan/login", {
        method: "POST",
        body: { cookie },
      });
      state.settings = data.settings;
      state.csrf = data.csrf_token || state.csrf;
      fillSettings(data.settings);
      showCardFeedback(feedback, "AVFan 登录态验证成功，Cookie 已加密保存。", "is-ok");
      toast("AVFan 配置与登录态已保存");
    } catch (error) {
      // fillSettings() cleared the field above; restore the pasted cookie so a
      // transient verification failure does not force the user to paste again.
      cookieInput.value = cookie;
      throw new Error(`AVFan 基础配置已保存，但登录态验证失败：${error?.message || "请检查 Cookie 是否完整"}`);
    }
  });
}

async function loginAVFan(button) {
  const feedback = q("#avfan-feedback");
  const cookie = q("#setting-avfan-cookie").value.trim();
  if (!cookie) {
    showCardFeedback(feedback, "请先粘贴 AVFan 登录 Cookie。", "is-error");
    toast("请先粘贴 AVFan 登录 Cookie", true);
    return;
  }
  await withCardFeedback(button, feedback, async () => {
    const data = await api("/api/settings/integrations/avfan/login", {
      method: "POST",
      body: { cookie },
    });
    state.settings = data.settings;
    state.csrf = data.csrf_token || state.csrf;
    fillSettings(data.settings);
    showCardFeedback(feedback, "AVFan 登录态验证成功，Cookie 已加密保存。", "is-ok");
    toast("AVFan 登录态验证成功并已加密保存");
  });
}

async function saveSehuatangCard(button) {
  const feedback = q("#sehuatang-feedback");
  const cookie = q("#setting-sehuatang-cookie").value.trim();
  const patch = { sehuatang_base_url: q("#setting-sehuatang-url").value.trim() };
  if (cookie) patch.sehuatang_cookie = cookie;
  await withCardFeedback(button, feedback, async () => {
    await saveIntegrationPatch(patch);
    showCardFeedback(
      feedback,
      cookie ? "站点地址与登录 Cookie 已加密保存。" : "站点地址已保存，留空的 Cookie 保持不变。",
      "is-ok",
    );
    toast("SeHuaTang 配置已保存");
  });
}

function javdbDraft() {
  const intervalRaw = Number(q("#setting-javdb-interval").value);
  const intervalSec = Number.isFinite(intervalRaw) ? Math.min(60, Math.max(3, Math.round(intervalRaw))) : 5;
  const hourlyRaw = Number(q("#setting-javdb-hourly-limit").value);
  const hourlyLimit = Number.isFinite(hourlyRaw) ? Math.min(120, Math.max(10, Math.round(hourlyRaw))) : 60;
  const patch = {
    javdb_enabled: q("#setting-javdb-enabled").checked,
    javdb_metadata: q("#setting-javdb-metadata").checked,
    javdb_search: q("#setting-javdb-search").checked,
    javdb_ranking: q("#setting-javdb-ranking").checked,
    javdb_base_url: q("#setting-javdb-url").value.trim() || "https://javdb.com",
    javdb_app_base_url: q("#setting-javdb-app-url").value.trim() || "https://jdforrepam.com/api",
    javdb_min_interval_seconds: intervalSec,
    javdb_hourly_limit: hourlyLimit,
  };
  const user = q("#setting-javdb-user").value.trim();
  const pass = q("#setting-javdb-pass").value;
  const cookie = q("#setting-javdb-cookie").value.trim();
  const apiKey = q("#setting-javdb-api-key").value.trim();
  if (user) patch.javdb_app_username = user;
  if (pass) patch.javdb_app_password = pass;
  if (cookie) patch.javdb_cookie = cookie;
  if (apiKey) patch.javdb_app_key = apiKey;
  return patch;
}

async function saveJavDBCard(button) {
  const feedback = q("#javdb-feedback");
  await withCardFeedback(button, feedback, async () => {
    const saved = await saveIntegrationPatch(javdbDraft());
    showCardFeedback(
      feedback,
      saved.javdb_enabled ? "JavDB 辅助配置已保存并即时生效。" : "JavDB 配置已保存（当前处于关闭状态）。",
      "is-ok",
    );
    toast("JavDB 配置已保存");
  });
}

async function testJavDBCard(button) {
  const feedback = q("#javdb-feedback");
  await withCardFeedback(button, feedback, async () => {
    showCardFeedback(feedback, "正在保存当前草稿并测试 JavDB 连接…");
    await saveIntegrationPatch(javdbDraft());
    const result = await api("/api/settings/integrations/test", {
      method: "POST",
      body: { target: "javdb" },
    });
    if (result?.settings) {
      state.settings = result.settings;
      fillSettings(result.settings);
    }
    const message = `${result?.message || "JavDB 连接正常"} · ${result?.latency_ms ?? 0} ms`;
    showCardFeedback(feedback, message, "is-ok");
    toast(message);
  });
}

async function clearJavDBCard(button) {
  const feedback = q("#javdb-feedback");
  await withCardFeedback(button, feedback, async () => {
    const data = await api("/api/settings/integrations/javdb/clear", { method: "POST", body: {} });
    state.settings = data.settings;
    state.csrf = data.csrf_token || state.csrf;
    fillSettings(data.settings);
    showCardFeedback(feedback, "JavDB 账号、Cookie 与缓存会话已清除。", "is-ok");
    toast("JavDB 配置已清除");
  });
}

async function resetJavDBGuardCard(button) {
  const feedback = q("#javdb-feedback");
  await withCardFeedback(button, feedback, async () => {
    const data = await api("/api/settings/integrations/javdb/reset-guard", { method: "POST", body: {} });
    state.settings = data.settings;
    state.csrf = data.csrf_token || state.csrf;
    fillSettings(data.settings);
    showCardFeedback(feedback, "JavDB 风控冷却与熔断状态已重置。", "is-ok");
    toast("JavDB 保护状态已重置");
  });
}

// downloaderDraft collects only the fields one downloader card owns, so "test
// connection" can persist that card's unsaved draft without disturbing others.
function downloaderDraft(target) {
  if (target === "qbittorrent") {
    const patch = {
      qbittorrent_url: q("#setting-qb-url").value.trim(),
      qbittorrent_user: q("#setting-qb-user").value.trim(),
      qbittorrent_save_dir: q("#setting-qb-save").value.trim(),
    };
    const qbPassword = q("#setting-qb-pass").value;
    if (qbPassword) patch.qbittorrent_password = qbPassword;
    return patch;
  }
  const patch = {
    cd2_url: q("#setting-cd2-url").value.trim(),
    cd2_auth_mode: q("#setting-cd2-auth").value,
    cd2_username: q("#setting-cd2-user").value.trim(),
    cd2_save_dir: q("#setting-cd2-save").value.trim(),
  };
  if (q("#setting-cd2-auth").value === "password") {
    const cd2Password = q("#setting-cd2-pass").value;
    if (cd2Password) patch.cd2_password = cd2Password;
  } else {
    const token = q("#setting-cd2-token").value.trim();
    if (token) patch.cd2_token = token;
  }
  return patch;
}

function downloaderFeedbackId(target) {
  return target === "cd2" ? "cd2-feedback" : "qbittorrent-feedback";
}

function downloaderLabel(target) {
  return target === "cd2" ? "CloudDrive2" : "qBittorrent";
}

async function saveDownloaderCard(target, button) {
  const feedback = q(`#${downloaderFeedbackId(target)}`);
  await withCardFeedback(button, feedback, async () => {
    await saveIntegrationPatch(downloaderDraft(target));
    showCardFeedback(feedback, `${downloaderLabel(target)} 配置已保存。`, "is-ok");
    toast(`${downloaderLabel(target)} 配置已保存`);
  });
}

async function testIntegration(target, button) {
  const feedback = q(`#${downloaderFeedbackId(target)}`);
  await withCardFeedback(button, feedback, async () => {
    showCardFeedback(feedback, "正在保存当前草稿并测试连接…");
    await saveIntegrationPatch(downloaderDraft(target));
    const result = await api("/api/settings/integrations/test", {
      method: "POST",
      body: { target },
    });
    const message = `${downloaderLabel(target)} 连接正常 · ${result.latency_ms ?? 0} ms`;
    showCardFeedback(feedback, message, "is-ok");
    toast(message);
  });
}

// FlareSolverrDraft owns only this card's fields so "test connection" can probe
// the unsaved endpoint without touching any other integration settings.
function flaresolverrDraft() {
  const endpoint = q("#flaresolverr-endpoint").value.trim();
  return {
    // An endpoint is the on switch, matching the single-field config card:
    // entering one enables the fallback, clearing it disables the feature.
    flaresolverr_enabled: Boolean(endpoint),
    flaresolverr_endpoint: endpoint,
  };
}

async function saveFlareSolverrCard(button) {
  const feedback = q("#flaresolverr-feedback");
  await withCardFeedback(button, feedback, async () => {
    const draft = flaresolverrDraft();
    await saveIntegrationPatch(draft);
    showCardFeedback(
      feedback,
      draft.flaresolverr_enabled
        ? "FlareSolverr 配置已保存，挑战页将自动回退求解。"
        : "FlareSolverr 配置已保存（当前未启用）。",
      "is-ok",
    );
    toast("FlareSolverr 配置已保存");
  });
}

async function testFlareSolverrCard(button) {
  const feedback = q("#flaresolverr-feedback");
  await withCardFeedback(button, feedback, async () => {
    const endpoint = q("#flaresolverr-endpoint").value.trim();
    if (!endpoint) {
      throw new Error("请先填写 FlareSolverr 服务地址");
    }
    showCardFeedback(feedback, "正在测试 FlareSolverr 服务…");
    const result = await api("/api/settings/integrations/test", {
      method: "POST",
      body: { target: "flaresolverr", endpoint },
    });
    const message = `FlareSolverr 连接正常 · ${result.latency_ms ?? 0} ms`;
    showCardFeedback(feedback, message, "is-ok");
    toast(message);
  });
}

function telegramList(value) {
  return String(value || "")
    .split(/[\s,;，；]+/)
    .map((item) => item.trim())
    .filter(Boolean);
}

// CSV delivery is part of the receive loop: without bot commands no file can
// ever arrive, so the import switches are disabled and cleared together.
function syncTelegramReceiveFields() {
  const commands = q("#setting-telegram-commands").checked;
  const importSwitch = q("#setting-telegram-import");
  const autoSwitch = q("#setting-telegram-auto-import");
  if (!commands) {
    importSwitch.checked = false;
    autoSwitch.checked = false;
  }
  if (!importSwitch.checked) autoSwitch.checked = false;
  importSwitch.disabled = !commands;
  autoSwitch.disabled = !commands || !importSwitch.checked;
}

function fillTelegramSettings(settings) {
  if (!settings) return;
  q("#setting-telegram-notifications").checked = Boolean(settings.telegram_notifications_enabled);
  q("#setting-telegram-commands").checked = Boolean(settings.telegram_commands_enabled);
  q("#setting-telegram-import").checked = Boolean(settings.telegram_import_enabled);
  q("#setting-telegram-auto-import").checked = Boolean(settings.telegram_auto_import);
  syncTelegramReceiveFields();
  q("#setting-telegram-chat").value = settings.telegram_chat_id || "";
  const token = q("#setting-telegram-token");
  token.value = "";
  setSecretPlaceholder(token, settings.telegram_bot_token_present, "在 BotFather 创建 Bot 后粘贴 Token");
  q("#setting-telegram-users").value = (settings.telegram_allowed_user_ids || []).join("\n");
  q("#setting-telegram-chats").value = (settings.telegram_allowed_chat_ids || []).join("\n");
  const clearToken = q("#clear-telegram-token");
  if (clearToken) clearToken.hidden = !settings.telegram_bot_token_present;
  const hint = q("#telegram-deploy-hint");
  if (hint) {
    const baseURL = settings.telegram_base_url || "https://api.telegram.org";
    const limit = Number(settings.telegram_import_max_bytes || 0);
    hint.textContent = `Bot API：${baseURL} · 单文件上限：${limit > 0 ? formatBytes(limit) : "由服务端决定"}`;
  }
  const detail = q("#telegram-status-detail");
  if (!settings.telegram_bot_token_present) {
    setCardStatus(q("#telegram-status"), "未配置", "is-unconfigured");
    if (detail) detail.textContent = "填写 Bot Token 后可发送通知或启用机器人。";
  } else if (settings.telegram_notifications_ready) {
    setCardStatus(q("#telegram-status"), "通知已启用", "is-configured");
    if (detail) detail.textContent = `通知发送到 Chat ID ${settings.telegram_chat_id || ""}。`;
  } else if (settings.telegram_commands_ready) {
    setCardStatus(q("#telegram-status"), "命令已启用", "is-configured");
    if (detail) detail.textContent = "机器人正在接收命令；通知未启用或缺少 Chat ID。";
  } else {
    setCardStatus(q("#telegram-status"), "已配置 · 未启用", "is-unconfigured");
    if (detail) detail.textContent = "Token 已保存；开启通知或机器人命令后生效。";
  }
}

function telegramDraft() {
  const patch = {
    telegram_notifications_enabled: q("#setting-telegram-notifications").checked,
    telegram_commands_enabled: q("#setting-telegram-commands").checked,
    telegram_import_enabled: q("#setting-telegram-import").checked,
    telegram_auto_import: q("#setting-telegram-auto-import").checked,
    telegram_chat_id: q("#setting-telegram-chat").value.trim(),
    telegram_allowed_user_ids: telegramList(q("#setting-telegram-users").value),
    telegram_allowed_chat_ids: telegramList(q("#setting-telegram-chats").value),
  };
  const token = q("#setting-telegram-token").value.trim();
  // An empty field means "keep the saved token"; clearing is a separate
  // explicit action that sends an empty string.
  if (token) patch.telegram_bot_token = token;
  return patch;
}

function telegramCandidate() {
  const body = {};
  const token = q("#setting-telegram-token").value.trim();
  const chatID = q("#setting-telegram-chat").value.trim();
  if (token) body.bot_token = token;
  if (chatID) body.chat_id = chatID;
  return body;
}

async function saveTelegramCard(button) {
  const feedback = q("#telegram-feedback");
  await withCardFeedback(button, feedback, async () => {
    await saveIntegrationPatch(telegramDraft());
    showCardFeedback(feedback, "Telegram 配置已保存并生效。", "is-ok");
    toast("Telegram 配置已保存");
  });
}

async function testTelegramCard(button) {
  const feedback = q("#telegram-feedback");
  await withCardFeedback(button, feedback, async () => {
    showCardFeedback(feedback, "正在发送测试通知…");
    const result = await api("/api/settings/integrations/telegram/test", {
      method: "POST",
      body: telegramCandidate(),
    });
    const message = `测试通知已发送到 Chat ID ${result.chat_id || ""}（消息 ${result.message_id ?? "—"}，${result.latency_ms ?? 0} ms）`;
    showCardFeedback(feedback, message, "is-ok");
    toast("Telegram 测试通知已发送");
  });
}

async function clearTelegramToken(button) {
  const feedback = q("#telegram-feedback");
  await withCardFeedback(button, feedback, async () => {
    await saveIntegrationPatch({ telegram_bot_token: "" });
    showCardFeedback(feedback, "Bot Token 已清除，通知与机器人已停止。", "is-ok");
    toast("Telegram Token 已清除");
  });
}

function fillProxySettings(data) {
  if (!data) return;
  state.proxy = data;
  state.csrf = data.csrf_token || state.csrf;
  const locked = Boolean(data.locked);
  q("#proxy-enabled").checked = Boolean(data.enabled);
  q("#proxy-url").value = data.url || "";
  q("#proxy-no-proxy").value = (data.no_proxy || []).join("\n");
  q("#proxy-connect-timeout").value = data.connect_timeout || "";
  q("#proxy-request-timeout").value = data.request_timeout || "";
  q("#proxy-credential-badge").hidden = !data.credential_present;
  q("#proxy-lock-alert").hidden = !locked;
  q("#proxy-load-alert").hidden = !data.load_warning;
  if (locked) setCardStatus(q("#proxy-status"), "环境锁定", "is-locked");
  else if (Boolean(data.enabled) && Boolean(data.url)) setCardStatus(q("#proxy-status"), "已启用", "is-configured");
  else setCardStatus(q("#proxy-status"), "未启用", "is-unconfigured");

  // Only form controls are disabled while locked: <details> must stay
  // expandable to inspect the read-only configuration, and the connectivity
  // entry points stay live because probing the effective config is read-only.
  // This runs before the source rows are rendered so the loop cannot override
  // proxySourceRow's own rule, which keeps a hidden non-custom URL disabled.
  for (const node of qAll('[data-settings-card="proxy"] input, [data-settings-card="proxy"] textarea, [data-settings-card="proxy"] select, [data-settings-card="proxy"] button')) {
    if (node.id === "proxy-test" || node.hasAttribute("data-open-connectivity")) continue;
    node.disabled = locked;
  }
  const discovered = Object.keys(data.sources || {});
  state.proxySourceIds = proxySourceOrder.filter((id) => discovered.includes(id));
  for (const id of discovered) if (!state.proxySourceIds.includes(id)) state.proxySourceIds.push(id);
  const root = q("#proxy-sources");
  clear(root);
  for (const id of state.proxySourceIds) root.append(proxySourceRow(id, data.sources?.[id], locked));
  updateProxyAdvancedBadge();
  renderProxyMeta(data);
}

function renderProxyMeta(data) {
  const meta = q("#proxy-meta");
  if (!meta) return;
  const origin = data.config_source === "database" ? "数据库" : "引导配置";
  clear(meta);
  meta.append(
    document.createTextNode(`生效来源：${origin} · 版本 r${data.revision || 0} · `),
    el("a", { href: "/settings/proxy", text: "独立代理页 ↗" }),
  );
}

function proxySourceRow(id, value, locked) {
  const row = el("div", { className: "proxy-source-row", dataset: { sourceId: id } });
  row.append(el("span", { className: "proxy-source-name", text: proxySourceLabels[id] || id }));
  const mode = el("select", {
    className: "proxy-source-mode",
    attrs: { "aria-label": `${proxySourceLabels[id] || id} 路由模式` },
  });
  for (const [optionValue, label] of Object.entries(proxyModeLabels)) {
    mode.append(el("option", { value: optionValue, text: label }));
  }
  mode.value = value?.mode || (id === "qbittorrent" || id === "clouddrive2" ? "direct" : "inherit");
  mode.disabled = locked;
  const url = el("input", {
    type: "url",
    className: "proxy-source-url",
    autocomplete: "off",
    placeholder: "http://192.168.50.3:7890",
  });
  url.spellcheck = false;
  // internal/api/proxy_handlers.go fills sources[].url with the global URL for
  // inherit mode, so the field is hydrated only for genuinely custom sources.
  // Otherwise flipping to custom would silently reuse the global proxy.
  url.value = value?.mode === "custom" ? (value?.url || "") : "";
  const sync = () => {
    const custom = mode.value === "custom";
    url.hidden = !custom;
    url.disabled = locked || !custom;
    updateProxyAdvancedBadge();
  };
  mode.addEventListener("change", sync);
  sync();
  row.append(mode, url);
  return row;
}

// The badge stops a forgotten per-source override from hiding inside a
// collapsed <details>.
function updateProxyAdvancedBadge() {
  const badge = q("#proxy-advanced-badge");
  if (!badge) return;
  const count = qAll("#proxy-sources [data-source-id]").filter((row) => q("select", row)?.value === "custom").length;
  badge.hidden = count === 0;
  badge.textContent = count ? `已自定义 ${count} 个分源` : "";
}

function proxyPayload() {
  const sources = {};
  for (const row of qAll("#proxy-sources [data-source-id]")) {
    const id = row.dataset.sourceId;
    if (!id) continue;
    const mode = q("select", row)?.value || "inherit";
    const url = q('input[type="url"]', row)?.value.trim() || "";
    sources[id] = { mode, url: mode === "custom" ? url : "" };
  }
  // Advanced inputs stay in the payload even while the <details> is collapsed.
  return {
    enabled: q("#proxy-enabled").checked,
    url: q("#proxy-url").value.trim(),
    no_proxy: q("#proxy-no-proxy").value.split(/[\n,]+/).map((item) => item.trim()).filter(Boolean),
    connect_timeout: q("#proxy-connect-timeout").value.trim(),
    request_timeout: q("#proxy-request-timeout").value.trim(),
    sources,
    test_before_apply: q("#proxy-test-before").checked,
  };
}

// validateProxyCustomSources replaces the browser's native required check:
// an empty custom URL would otherwise live inside a collapsed <details>, where
// the native bubble cannot be shown and the form just silently refuses to submit.
function validateProxyCustomSources() {
  for (const row of qAll("#proxy-sources [data-source-id]")) {
    if (q("select", row)?.value !== "custom") continue;
    const url = q('input[type="url"]', row);
    if (!url || url.value.trim()) continue;
    const details = q("#proxy-advanced");
    if (details) details.open = true;
    const label = proxySourceLabels[row.dataset.sourceId] || row.dataset.sourceId;
    showCardFeedback(
      q("#proxy-notice"),
      `请为「${label}」填写单独代理地址，或切换回跟随全局 / 直连。`,
      "is-error",
    );
    url.focus();
    toast("请为单独代理的分源填写地址", true);
    return true;
  }
  return false;
}

async function saveProxy(button) {
  if (state.proxy?.locked) return;
  if (validateProxyCustomSources()) return;
  const feedback = q("#proxy-notice");
  await withCardFeedback(button, feedback, async () => {
    const data = await api("/api/settings/proxy", { method: "PUT", body: proxyPayload() });
    fillProxySettings(data);
    showCardFeedback(feedback, `配置已保存并生效，版本 r${data.revision}，无需重启服务。`, "is-ok");
    toast("网络代理设置已保存");
  });
}

// Connectivity dialog state. runToken invalidates in-flight rows when the user
// closes and reopens the dialog, and controller aborts the network calls so a
// closed dialog does not keep probing in the background.
const connectivity = {
  targets: [],
  results: new Map(),
  runToken: 0,
  controller: null,
  running: 0,
};

const connectivityStatusText = {
  idle: "未测试",
  testing: "测试中…",
  unconfigured: "未配置",
};

// Route hints mirror the backend classification but are computed from the form
// draft, so the row can label its route before the probe answers.
function connectivityRouteHint(target) {
  if (target.source_id === "global") {
    return q("#proxy-enabled").checked ? "经代理" : "直连";
  }
  const row = q(`#proxy-sources [data-source-id="${target.source_id}"]`);
  const mode = q("select", row)?.value || "inherit";
  if (mode === "custom") return "单独代理";
  if (mode === "direct") return "直连";
  return q("#proxy-enabled").checked ? "经代理" : "直连";
}

function connectivityScopeLabel() {
  if (state.proxy?.locked) return "代理已被环境锁定，正在测试当前生效配置";
  if (!q("#proxy-enabled").checked) return "正在测试当前表单草稿 · 全局代理未开启（直连）";
  const address = q("#proxy-url").value.trim();
  return address ? `正在测试当前表单草稿 · 全局代理 ${address}` : "正在测试当前表单草稿 · 全局代理地址为空";
}

function connectivityRowNode(target) {
  const row = el("div", { className: "connectivity-row", dataset: { targetId: target.id } });
  row.setAttribute("role", "listitem");

  const avatar = el("span", {
    className: `connectivity-avatar tone-${target.id}`,
    text: (target.name || target.id).trim().slice(0, 2).toUpperCase(),
  });
  avatar.setAttribute("aria-hidden", "true");

  const main = el("div", { className: "connectivity-main" });
  const top = el("div", { className: "connectivity-top" });
  top.append(
    el("span", { className: "connectivity-name", text: target.name }),
    el("span", { className: "connectivity-host", text: target.host || "—" }),
    el("span", { className: "connectivity-route", text: connectivityRouteHint(target) }),
  );
  const bottom = el("div", { className: "connectivity-bottom" });
  bottom.append(
    el("span", { className: "conn-dot is-idle" }),
    el("span", { className: "connectivity-status", text: connectivityStatusText.idle }),
    el("span", { className: "connectivity-latency" }),
  );
  main.append(top, bottom);

  const button = el("button", {
    className: "connectivity-run-btn",
    type: "button",
    attrs: { "aria-label": `测试 ${target.name}`, title: "单独测试" },
  });
  button.append(icon("bolt"));
  button.disabled = target.configured === false;
  button.addEventListener("click", () => {
    probeSingleConnectivityTarget(target.id).catch(reportError);
  });

  row.append(avatar, main, button);
  return row;
}

function setConnectivityRow(targetId, update = {}) {
  const row = q(`#connectivity-list [data-target-id="${targetId}"]`);
  if (!row) return;
  const status = update.status || "idle";
  const target = connectivity.targets.find((item) => item.id === targetId) || {};
  const dot = q(".conn-dot", row);
  dot.className = `conn-dot is-${status}`;
  const statusNode = q(".connectivity-status", row);
  const latency = q(".connectivity-latency", row);
  const route = q(".connectivity-route", row);
  if (status === "idle" || status === "testing" || status === "unconfigured") {
    statusNode.textContent = connectivityStatusText[status];
    latency.textContent = "";
  } else {
    statusNode.textContent = update.message || connectivityStatusText[status] || "";
    latency.textContent = Number.isFinite(update.latencyMs) ? `${update.latencyMs} ms` : "";
  }
  if (update.routeLabel) route.textContent = update.routeLabel;
  const button = q(".connectivity-run-btn", row);
  if (button) {
    button.disabled = status === "testing" || target.configured === false;
  }
  if (update.status) connectivity.results.set(targetId, status);
  updateConnectivitySummary();
}

// Connectivity results are recorded per target so the summary can count each
// finished category instead of guessing from the row markup.
function connectivityCount(status) {
  return connectivity.targets.filter(
    (target) => target.configured !== false && connectivity.results.get(target.id) === status,
  ).length;
}

function updateConnectivitySummary() {
  const summary = q("#connectivity-summary");
  if (!summary) return;
  const configured = connectivity.targets.filter((target) => target.configured !== false);
  if (configured.length === 0) {
    summary.textContent = "";
    return;
  }
  // idle and testing are not finished: counting idle here made the summary claim
  // "已完成 N / N" the instant the dialog opened.
  const done = configured.filter((target) => {
    const status = connectivity.results.get(target.id);
    return status && status !== "idle" && status !== "testing";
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

function resetConnectivityRows() {
  connectivity.results.clear();
  const scope = q("#connectivity-scope");
  if (scope) scope.textContent = connectivityScopeLabel();
  showConnectivityError("");
  for (const target of connectivity.targets) {
    // An unconfigured source never gets tested, so it starts (and stays) grey
    // instead of flashing "未测试" and then settling.
    if (target.configured === false) setConnectivityRow(target.id, { status: "unconfigured", message: "未配置" });
    else setConnectivityRow(target.id, { status: "idle" });
  }
}

function showConnectivityError(message) {
  const error = q("#connectivity-error");
  if (!error) return;
  error.textContent = message || "";
  error.hidden = !message;
}

async function loadConnectivityTargets() {
  const data = await api("/api/settings/proxy/targets");
  state.csrf = data.csrf_token || state.csrf;
  connectivity.targets = Array.isArray(data.targets) ? data.targets : [];
  const list = q("#connectivity-list");
  clear(list);
  for (const target of connectivity.targets) list.append(connectivityRowNode(target));
  resetConnectivityRows();
}

// connectivityRowState reads the live row so a cancelled request can be told
// apart from a real failure: an aborted probe must return to idle, never red.
function connectivityRowIsTesting(targetId) {
  const dot = q(`#connectivity-list [data-target-id="${targetId}"] .conn-dot`);
  return Boolean(dot?.classList.contains("is-testing"));
}

function connectivityResetTestingRows() {
  for (const target of connectivity.targets) {
    if (connectivityRowIsTesting(target.id)) setConnectivityRow(target.id, { status: "idle" });
  }
}

// abortConnectivityRun invalidates the current batch and drops in-flight rows
// back to idle. The controller reference is cleared so the next single-row test
// starts from a fresh, unaborted signal.
function abortConnectivityRun() {
  connectivity.runToken += 1;
  connectivity.controller?.abort();
  connectivity.controller = null;
  connectivityResetTestingRows();
  // The aborting batch's own finally skips its re-enable (the token moved), so
  // the button is restored here instead of staying disabled after a stop.
  const testAll = q("#connectivity-test-all");
  if (testAll) testAll.disabled = false;
}

// runConnectivityTarget probes one row. A rejected request keeps the row in a
// failed state so the list never shows a stale green after an error.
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
    const result = await api("/api/settings/proxy/connectivity", {
      method: "POST",
      signal,
      body: {
        target: targetId,
        draft: state.proxy?.locked ? null : proxyPayload(),
      },
    });
    if (runToken !== connectivity.runToken) return;
    setConnectivityRow(targetId, {
      status: result.status,
      message: result.message,
      latencyMs: result.latency_ms,
      // via_proxy is the ground truth: a custom route that no_proxy bypassed is
      // direct, not "单独代理".
      routeLabel: result.via_proxy ? (result.route_mode === "custom" ? "单独代理" : "经代理") : "直连",
    });
    return result;
  } catch (error) {
    if (runToken !== connectivity.runToken) return;
    // A cancellation is not a failure. Without this the aborted batch workers
    // painted rows red with "The user aborted a request".
    if (error?.name === "AbortError") {
      if (connectivityRowIsTesting(targetId)) setConnectivityRow(targetId, { status: "idle" });
      return;
    }
    if (error?.code === "invalid_proxy_config") {
      // One bad draft invalidates every remaining row, so stop the batch and
      // report once at the top of the dialog instead of eleven times.
      showConnectivityError(error.message);
      abortConnectivityRun();
      throw error;
    }
    setConnectivityRow(targetId, { status: "failed", message: error?.message || "连接失败" });
    throw error;
  }
}

// probeSingleConnectivityTarget is the per-row button path. It outlives a batch
// abort: after an invalid draft stopped the queue, tapping a row must actually
// probe again with the freshly edited form instead of reusing a dead signal.
async function probeSingleConnectivityTarget(targetId) {
  if (!connectivity.controller || connectivity.controller.signal.aborted) {
    connectivity.controller = new AbortController();
    connectivity.runToken += 1;
    showConnectivityError("");
    const scope = q("#connectivity-scope");
    if (scope) scope.textContent = connectivityScopeLabel();
  }
  const runToken = connectivity.runToken;
  try {
    await runConnectivityTarget(targetId);
  } catch (error) {
    if (runToken === connectivity.runToken) reportError(error);
  }
}

// Three concurrent probes keep the dialog responsive without hammering the proxy.
async function runAllConnectivityTests() {
  const runToken = ++connectivity.runToken;
  connectivity.controller?.abort();
  connectivity.controller = new AbortController();
  showConnectivityError("");
  const scope = q("#connectivity-scope");
  if (scope) scope.textContent = connectivityScopeLabel();
  for (const target of connectivity.targets) {
    setConnectivityRow(target.id, { status: target.configured === false ? "unconfigured" : "idle", message: target.configured === false ? "未配置" : "" });
  }
  const testAll = q("#connectivity-test-all");
  if (testAll) testAll.disabled = true;
  try {
    const queue = connectivity.targets.filter((target) => target.configured !== false).map((target) => target.id);
    const worker = async () => {
      while (queue.length > 0 && runToken === connectivity.runToken) {
        const targetId = queue.shift();
        try {
          await runConnectivityTarget(targetId);
        } catch {
          // Errors surface on their own row (or the shared error bar); the queue
          // must keep draining so a single failure cannot stall the dialog.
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
  // Opened from the global quick-access entry, the settings view may never have
  // loaded, so hydrate the proxy draft first to keep scope hints and the draft
  // payload accurate. An existing draft (possibly unsaved edits) is left alone.
  if (!state.proxy) {
    try {
      fillProxySettings(await api("/api/settings/proxy"));
    } catch {
      toast("无法读取网络代理配置，暂时无法测试连通性", true);
      return;
    }
  }
  if (state.proxy?.locked !== true && validateProxyCustomSources()) return;
  const dialog = q("#proxy-connectivity-dialog");
  if (!dialog || dialog.open) return;
  abortConnectivityRun();
  q("#connectivity-scope").textContent = connectivityScopeLabel();
  q("#connectivity-summary").textContent = "";
  clear(q("#connectivity-list"));
  dialog.showModal();
  try {
    await loadConnectivityTargets();
  } catch (error) {
    showConnectivityError(error?.message || "无法读取测试目标");
    throw error;
  }
  // The batch runs in the background on purpose: awaiting it here would keep the
  // entry button busy for as long as the probes take.
  runAllConnectivityTests().catch(reportError);
}

function closeConnectivityDialog() {
  // Bumping the token discards late responses; aborting stops the ones in flight.
  abortConnectivityRun();
  const dialog = q("#proxy-connectivity-dialog");
  if (dialog?.open) dialog.close();
}

async function resetProxy(button) {
  if (state.proxy?.locked) return;
  if (!window.confirm("删除数据库中的代理覆盖并恢复引导配置？")) return;
  const feedback = q("#proxy-notice");
  await withCardFeedback(button, feedback, async () => {
    const data = await api("/api/settings/proxy/reset", { method: "POST", body: {} });
    fillProxySettings(data);
    showCardFeedback(feedback, "已移除运行时覆盖，恢复引导配置。", "is-ok");
    toast("已恢复引导配置");
  });
}

const themeModeLabels = {
  system: "跟随系统",
  light: "浅色",
  dark: "深色",
};

function initTheme() {
  const manager = window.__secarTheme;
  if (!manager) return;
  const mode = manager.getMode();
  state.themeMode = mode;
  for (const button of qAll("#theme-choices [data-theme-mode]")) {
    button.classList.toggle("is-active", button.dataset.themeMode === mode);
  }
  setCardStatus(q("#theme-status"), themeModeLabels[mode] || "跟随系统", "is-configured");
}

function toggleTheme() {
  const manager = window.__secarTheme;
  if (!manager) return;
  manager.toggle();
  state.themeMode = manager.getMode();
  initTheme();
}

async function refreshTasks() {
  try {
    const data = await api("/api/tasks?limit=30");
    state.tasks = data.tasks || [];
    renderTaskPill();
  } catch {
    /* transient task polling failures should not interrupt browsing */
  }
}

function openQuickAccessDialog() {
  const dialog = q("#quick-access-dialog");
  if (!dialog || dialog.open) return;
  dialog.showModal();
  q("#quick-access-button")?.setAttribute("aria-expanded", "true");
  refreshQuickHealth().catch(reportError);
}

function renderTaskPill() {
  const pill = q("#task-pill");
  const label = q("#task-pill-text");
  if (!pill || !label) return;
  const running = state.tasks.filter((task) => task.state === "running");
  if (!running.length) {
    pill.className = "task-pill is-idle";
    label.textContent = "任务";
    pill.title = "没有运行中的后台任务 · 查看全部任务";
    return;
  }
  const progress = Math.round(running.reduce((sum, task) => sum + Number(task.progress || 0), 0) / running.length);
  pill.className = "task-pill is-running";
  label.textContent = `${running.length > 1 ? `${running.length} 个任务` : "任务"} ${progress}%`;
  pill.title = running.map((task) => `${taskDisplayLabel(task)} ${task.progress || 0}%`).join("\n");
}

function closeQuickAccessDialog() {
  const dialog = q("#quick-access-dialog");
  if (dialog?.open) dialog.close();
  q("#quick-access-button")?.setAttribute("aria-expanded", "false");
}

async function refreshQuickHealth() {
  const status = q("#quick-health-status");
  if (!status) return;
  status.textContent = "正在检测延迟…";
  const started = performance.now();
  const health = await checkHealth();
  const latency = Math.max(0, Math.round(performance.now() - started));
  if (health && health.status === "ok") {
    status.textContent = health.version ? `服务正常 · v${health.version} · ${latency} ms` : `服务正常 · ${latency} ms`;
  } else {
    status.textContent = `健康检查未通过 · ${latency} ms · 点击重试`;
  }
}

async function pollRunningTasks() {
  if (state.taskPollBusy) return;
  state.taskPollBusy = true;
  try {
    const limit = state.view === "tasks" ? 100 : state.view === "collect" ? 40 : 30;
    const data = await api(`/api/tasks?limit=${limit}`);
    state.tasks = data.tasks || [];
    renderTaskPill();
    const running = state.tasks.filter((task) => task.state === "running");
    const runningKinds = new Set(running.map((task) => task.kind));
    const finishedKinds = [...state.lastRunningKinds].filter((kind) => !runningKinds.has(kind));
    const poolChanged = finishedKinds.some((kind) => ["sehuatang_sync", "momo_import", "pool_cleanup"].includes(kind));
    if (poolChanged) {
      state.collection.summaryLoadedAt = 0;
      if (state.view === "pool") {
        resetCollectionCursor();
        loadCollectionSummary(true);
        await loadCollectionResults();
      }
    }
    if (finishedKinds.some((kind) => String(kind).startsWith("sehuatang"))) {
      if (state.view === "collect") {
        await Promise.all([loadCollectTasks(), loadCollectionPlans()]);
        if (state.editingCollectionPlanId) await loadCollectionPlanRuns(state.editingCollectionPlanId);
      }
      if (state.view === "home" && state.homeSegment === "latest") await renderHomeContent();
    }
    if (state.view === "collect" && limit === 40) {
      renderTaskList(q("#collect-tasks"), state.tasks.filter((task) => task.kind === "sehuatang_sync"), true);
    }
    if (state.view === "tasks") renderTaskCenter();
    if (state.view === "discover" && finishedKinds.some((kind) => kind === "javdb_ranking")) {
      if (state.discoverSource === "javdb" && state.discoverKind === "javdb_ranking") await loadJavDBRankings();
    }
    if (state.view === "downloads" && finishedKinds.some((kind) => ["delivery_refresh"].includes(kind))) await loadDeliveries();
    if (state.view === "home" && state.lastRunning > 0 && running.length === 0) await loadDashboard();
    state.lastRunning = running.length;
    state.lastRunningKinds = runningKinds;
  } catch {
    /* keep the current view on transient poll failures */
  } finally {
    state.taskPollBusy = false;
  }
}

function openDrawer(name) {
  for (const drawer of qAll(".side-drawer")) if (!drawer.hidden) drawer.hidden = true;
  const drawer = q(`#${name}-drawer`);
  const backdrop = q("#operation-drawer-backdrop");
  if (!drawer || !backdrop) return;
  drawer.hidden = false;
  backdrop.hidden = false;
  document.body.classList.add("is-locked");
  drawer.scrollTop = 0;
  const body = drawer.querySelector(".drawer-body");
  if (body) body.scrollTop = 0;
  if (name === "collect" || name === "collection-plan") {
    loadSehuatangForums().then(() => {
      if (name === "collection-plan") fillCollectionPlanForums(state.editingCollectionPlan);
    }).catch(reportError);
  }
  if (name === "subscription") syncJavDBVisibility();
}

function closeDrawer(name) {
  const drawer = q(`#${name}-drawer`);
  if (name === "task-log") stopTaskLog();
  if (drawer) drawer.hidden = true;
  if (qAll(".side-drawer").every((node) => node.hidden)) {
    const backdrop = q("#operation-drawer-backdrop");
    if (backdrop) backdrop.hidden = true;
  }
  syncBodyLock();
}

function closeAllDrawers() {
  if (taskLogOpen()) stopTaskLog();
  for (const drawer of qAll(".side-drawer")) drawer.hidden = true;
  const backdrop = q("#operation-drawer-backdrop");
  if (backdrop) backdrop.hidden = true;
  syncBodyLock();
}

function openCollectionPlanEditor(plan = null) {
  state.editingCollectionPlanId = plan?.id || "";
  state.editingCollectionPlan = plan;
  q("#collection-plan-drawer-title").textContent = plan ? "编辑定时采集" : "新建定时采集";
  q("#collection-plan-name").value = plan?.name || "";
  q("#collection-plan-start-page").value = Number(plan?.start_page) || 1;
  q("#collection-plan-end-page").value = Number(plan?.end_page) || 1;
  q("#collection-plan-enabled").checked = plan ? Boolean(plan.enabled) : true;
  q("#collection-plan-include").value = (plan?.include_keywords || []).join(", ");
  q("#collection-plan-exclude").value = (plan?.exclude_keywords || []).join(", ");
  setCollectionInterval(Number(plan?.interval_minutes) || 360);
  setCollectionSchedule(plan);
  clear(q("#collection-plan-runs"));
  q("#collection-plan-runs").append(emptyState(plan ? "正在读取运行记录…" : "保存计划后显示运行记录。"));
  fillCollectionPlanForums(plan);
  if (plan) loadCollectionPlanRuns(plan.id).catch(reportError);
  openDrawer("collection-plan");
}

function fillCollectionPlanForums(plan = null, preserveSelection = false) {
  const select = q("#collection-plan-forum");
  if (!select) return;
  const previousForum = select.value;
  const previousType = q("#collection-plan-type")?.value || "";
  clear(select);
  select.append(el("option", { value: "", text: "正在读取分区…" }));
  const forums = state.collectionForums || [];
  if (!forums.length) return;
  const planForumID = String(plan?.forum_id || "");
  const planForumAvailable = !planForumID || collectionForumAllowed(planForumID);
  const groups = new Map();
  for (const forum of forums) {
    const group = forum.group || "其他";
    if (!groups.has(group)) groups.set(group, []);
    groups.get(group).push(forum);
  }
  clear(select);
  select.append(el("option", {
    value: "",
    text: planForumAvailable ? "请选择分区" : "原分区已不在定时采集范围，请重新选择",
  }));
  for (const [group, forums] of groups) {
    const optgroup = el("optgroup", { label: group });
    for (const forum of forums) optgroup.append(el("option", { value: forum.id, text: forum.name }));
    select.append(optgroup);
  }
  let selectedForum = "";
  if (planForumID) {
    selectedForum = planForumAvailable ? planForumID : "";
  } else {
    const candidate = (preserveSelection ? previousForum : "") ||
      localStorage.getItem("sehuatang.forum_id") || "103";
    selectedForum = collectionForumAllowed(candidate) ? candidate : (forums[0]?.id || "");
  }
  select.value = String(selectedForum);
  if (!Array.from(select.options).some((option) => option.value === select.value)) select.value = "";
  updateCollectionPlanThreadTypes(plan?.type_id || (preserveSelection ? previousType : "") || "");
}

function setCollectionInterval(minutes) {
  const select = q("#collection-plan-interval");
  if (!select) return;
  if (!Array.from(select.options).some((option) => Number(option.value) === Number(minutes))) {
    select.append(el("option", { value: String(minutes), text: `每 ${minutes} 分钟` }));
  }
  select.value = String(minutes);
}

function setCollectionSchedule(plan = null) {
  const cron = plan?.schedule_type === "cron";
  const browserTimezone = Intl.DateTimeFormat().resolvedOptions().timeZone || "Asia/Shanghai";
  q("#collection-plan-schedule-type").value = cron ? "cron" : "interval";
  q("#collection-plan-cron-expression").value = plan?.cron_expression || "0 3 * * *";
  q("#collection-plan-cron-timezone").value = plan?.cron_timezone || browserTimezone;
  syncCollectionScheduleFields();
}

function syncCollectionScheduleFields() {
  const cron = q("#collection-plan-schedule-type")?.value === "cron";
  const intervalWrap = q("#collection-plan-interval-wrap");
  const cronWrap = q("#collection-plan-cron-wrap");
  if (intervalWrap) intervalWrap.hidden = cron;
  if (cronWrap) cronWrap.hidden = !cron;
  const hint = q("#collection-plan-cron-hint");
  if (hint && cron) {
    const timezone = q("#collection-plan-cron-timezone")?.value.trim() || "Asia/Shanghai";
    hint.textContent = `五段格式：分 时 日 月 周；支持 @daily、@weekly。下次执行按 ${timezone} 计算。`;
  }
}

function updateCollectionPlanThreadTypes(preferred = "") {
  const forumID = q("#collection-plan-forum")?.value || "";
  const forum = (state.collectionForums || []).find((item) => item.id === forumID);
  const wrap = q("#collection-plan-type-wrap");
  const select = q("#collection-plan-type");
  if (!wrap || !select) return;
  const types = Array.isArray(forum?.thread_types) ? forum.thread_types : [];
  wrap.hidden = !types.length;
  clear(select);
  if (!types.length) return;
  select.append(el("option", { value: "all", text: "全部类型" }));
  for (const type of types) {
    select.append(el("option", {
      value: type.id,
      text: `${type.name}${type.recommended ? "（推荐）" : ""}`,
    }));
  }
  const value = preferred || forum.default_thread_type_id || "";
  select.value = Array.from(select.options).some((option) => option.value === value) ? value : "";
}

async function loadCollectionPlanRuns(planID) {
  const container = q("#collection-plan-runs");
  if (!container || !planID) return;
  const data = await api(`/api/collection-plan-runs?plan_id=${encodeURIComponent(planID)}&limit=8`);
  clear(container);
  container.className = "compact-list";
  const runs = Array.isArray(data.runs) ? data.runs : [];
  if (!runs.length) {
    container.append(emptyState("还没有运行记录。"));
    return;
  }
  for (const run of runs) {
    container.append(el("div", { className: "compact-item" },
      el("span", {
        className: `status-badge ${run.status === "completed" ? "succeeded" : run.status === "failed" ? "failed" : "running"}`,
        text: run.status === "completed" ? "完成" : run.status === "failed" ? "失败" : "运行中",
      }),
      el("span", {}, el("b", { text: `帖子 ${run.posts || 0} · 资源 ${run.resources || 0}${run.skipped ? ` · 跳过 ${run.skipped}` : ""}` }),
        run.error ? el("small", { text: run.error }) : el("small", { text: `第 ${run.start_page}–${run.end_page} 页` })),
      el("small", { text: formatTime(run.finished_at || run.started_at) })));
  }
}

function collectionPlanPayloadFromForm() {
  return {
    name: q("#collection-plan-name").value.trim(),
    enabled: q("#collection-plan-enabled").checked,
    forum_id: q("#collection-plan-forum").value,
    type_id: q("#collection-plan-type-wrap").hidden ? "" : q("#collection-plan-type").value,
    start_page: Number(q("#collection-plan-start-page").value) || 1,
    end_page: Number(q("#collection-plan-end-page").value) || 1,
    interval_minutes: Number(q("#collection-plan-interval").value) || 360,
    schedule_type: q("#collection-plan-schedule-type").value,
    cron_expression: q("#collection-plan-schedule-type").value === "cron" ?
      q("#collection-plan-cron-expression").value.trim() : "",
    cron_timezone: q("#collection-plan-schedule-type").value === "cron" ?
      q("#collection-plan-cron-timezone").value.trim() : "",
    include_keywords: csvValues(q("#collection-plan-include").value),
    exclude_keywords: csvValues(q("#collection-plan-exclude").value),
  };
}

async function saveCollectionPlanPayload(id, payload) {
  const path = id ? `/api/collection-plans/${encodeURIComponent(id)}` : "/api/collection-plans";
  return api(path, { method: id ? "PUT" : "POST", body: payload });
}

async function saveCollectionPlanFromForm(button) {
  const payload = collectionPlanPayloadFromForm();
  if (!payload.name) throw new Error("请填写任务名称");
  if (!payload.forum_id) throw new Error("请选择论坛分区");
  if (payload.end_page < payload.start_page) throw new Error("结束页码不能小于开始页码");
  if (payload.schedule_type === "cron" && !payload.cron_expression) {
    throw new Error("请填写 Cron 表达式");
  }
  await withBusy(button, async () => {
    const saved = await saveCollectionPlanPayload(state.editingCollectionPlanId, payload);
    toast(state.editingCollectionPlanId ? "采集计划已更新" : "定时采集已创建");
    state.editingCollectionPlanId = saved?.id || state.editingCollectionPlanId;
    await loadCollectionPlans();
    if (saved?.id) await loadCollectionPlanRuns(saved.id);
  });
}

function resetCollectionPlanForm() {
  state.editingCollectionPlanId = "";
  state.editingCollectionPlan = null;
  q("#collection-plan-drawer-title").textContent = "新建定时采集";
  q("#collection-plan-form")?.reset();
  q("#collection-plan-start-page").value = "1";
  q("#collection-plan-end-page").value = "1";
  q("#collection-plan-enabled").checked = true;
  setCollectionInterval(360);
  setCollectionSchedule();
  updateCollectionPlanThreadTypes("");
  closeDrawer("collection-plan");
}

function syncBodyLock() {
  const open = !q("#movie-dialog").hidden ||
    !q("#collection-drawer").hidden ||
    !q("#collection-drawer-backdrop").hidden ||
    qAll(".side-drawer").some((node) => !node.hidden);
  document.body.classList.toggle("is-locked", open);
}

function normalizeView(view) {
  return aliases[view] || view || "home";
}

const loaders = {
  home: loadDashboard,
  discover: loadDiscover,
  collect: loadCollect,
  pool: loadPool,
  downloads: loadDownloads,
  tasks: loadTaskCenter,
  rules: loadRules,
  settings: loadSettings,
};

async function navigate(view, options = {}) {
  const target = normalizeView(view);
  if (!loaders[target]) return navigate("home", options);
  if (options.ruleTab) state.ruleTab = options.ruleTab;
  if (options.settingsTab) state.settingsTab = options.settingsTab;
  if (options.discoverKind) state.discoverKind = options.discoverKind;
  if (target !== state.view) {
    if (taskLogOpen()) closeTaskLog();
    closeQuickAccessDialog();
  }
  state.view = target;
  for (const tab of qAll(".module-link")) tab.classList.toggle("is-active", tab.dataset.view === target);
  for (const section of qAll(".view")) section.classList.toggle("is-active", section.id === `view-${target}`);
  if (options.updateHash !== false) {
    const hash = target === "home" ? "home" : target;
    history.replaceState(null, "", `#${hash}`);
  }
  document.title = `${viewTitles[target]} · SECAR`;
  try {
    await loaders[target]();
  } catch (error) {
    toast(error.message, true);
  }
  if (options.scroll !== false) window.scrollTo({ top: 0, behavior: "smooth" });
}

let descriptionResizeFrame = 0;
function bindEvents() {
  document.addEventListener("click", (event) => {
    const viewButton = event.target.closest("[data-view]");
    if (viewButton) {
      const options = {};
      if (viewButton.dataset.ruleTab) options.ruleTab = viewButton.dataset.ruleTab;
      if (viewButton.dataset.settingsTab) options.settingsTab = viewButton.dataset.settingsTab;
      if (viewButton.dataset.discoverMode) {
        state.searchMode = viewButton.dataset.discoverMode;
        state.discoverKind = viewButton.dataset.discoverMode === "local" ? "local" : "search";
        if (viewButton.dataset.discoverMode === "local") q("#search-input").value = "";
      }
      closeQuickAccessDialog();
      navigate(viewButton.dataset.view, options);
    }
    const activeMenu = event.target.closest("details.popover-menu");
    for (const menu of qAll("details.popover-menu[open]")) {
      if (menu !== activeMenu) menu.open = false;
    }
    const menuAction = event.target.closest(".popover-menu-panel button");
    if (menuAction && activeMenu) activeMenu.open = false;
  });

  q("#theme-toggle").addEventListener("click", toggleTheme);
  q("#health-pill").addEventListener("click", async () => {
    await checkHealth();
    try {
      await loaders[state.view]();
      toast("服务状态与当前视图已刷新");
    } catch (error) {
      toast(error.message, true);
    }
  });
  q("#quick-access-button").addEventListener("click", openQuickAccessDialog);
  q("#quick-access-close").addEventListener("click", closeQuickAccessDialog);
  const quickDialog = q("#quick-access-dialog");
  quickDialog.addEventListener("click", (event) => {
    if (event.target === quickDialog) closeQuickAccessDialog();
  });
  quickDialog.addEventListener("close", () => {
    q("#quick-access-button")?.setAttribute("aria-expanded", "false");
  });
  q("#quick-health-tile").addEventListener("click", () => refreshQuickHealth().catch(reportError));
  q("#onboarding-dismiss").addEventListener("click", () => {
    localStorage.setItem("secar.onboarding.dismissed", "1");
    q("#onboarding-banner").hidden = true;
  });

  q("#quick-search-form").addEventListener("submit", (event) => {
    event.preventDefault();
    const query = q("#quick-search-input").value.trim();
    state.searchMode = state.quickMode;
    state.discoverKind = state.quickMode === "remote" ? "search" : "local";
    q("#search-input").value = query;
    syncSearchModeUI();
    navigate("discover");
  });
  for (const button of qAll("#quick-search-mode [data-quick-mode]")) {
    button.addEventListener("click", () => {
      state.quickMode = button.dataset.quickMode;
      syncSearchModeUI();
    });
  }
  for (const button of qAll("[data-quick-action]")) {
    button.addEventListener("click", async () => {
      const action = button.dataset.quickAction;
      if (action === "hot") {
        state.discoverKind = "hot_24h";
        await navigate("discover");
      } else if (action === "latest") {
        await navigate("pool");
      } else if (action === "sync") {
        syncRanking("all", 1, true, button).catch(reportError);
      }
    });
  }

  for (const button of qAll("#home-segments [data-home-segment]")) {
    button.addEventListener("click", () => {
      state.homeSegment = button.dataset.homeSegment;
      renderHomeContent();
    });
  }
  q("#home-view-all").addEventListener("click", () => {
    if (state.homeSegment === "latest") {
      navigate("pool");
      return;
    }
    navigate("discover", { discoverKind: state.homeSegment === "recommend" ? "recommend" : "hot_24h" });
  });

  for (const button of qAll("#search-mode [data-search-mode]")) {
    button.addEventListener("click", () => {
      state.searchMode = button.dataset.searchMode;
      state.discoverKind = state.searchMode === "local" ? "local" : "search";
      syncSearchModeUI();
      if (state.searchMode === "local") {
        q("#search-input").value = "";
        loadSearch();
      } else if (!q("#search-input").value.trim()) {
        loadDiscover();
      }
    });
  }
  q("#search-form").addEventListener("submit", (event) => {
    event.preventDefault();
    runSearch();
  });
  for (const button of qAll("#discover-source-switch [data-discover-source]")) {
    button.addEventListener("click", async () => {
      const source = button.dataset.discoverSource;
      if (source === "javdb") {
        state.discoverSource = "javdb";
        state.discoverKind = "javdb_ranking";
      } else {
        state.discoverSource = "avfan";
        if (state.discoverKind === "javdb_ranking") state.discoverKind = state.rankingKind || "hot_24h";
      }
      syncDiscoverKindUI();
      await loadDiscover();
    });
  }
  for (const button of qAll("#javdb-ranking-categories [data-javdb-category]")) {
    button.addEventListener("click", async () => {
      state.javdbCategory = button.dataset.javdbCategory;
      state.discoverSource = "javdb";
      state.discoverKind = "javdb_ranking";
      syncDiscoverKindUI();
      await loadJavDBRankings();
    });
  }
  q("#javdb-ranking-period").addEventListener("change", async (event) => {
    state.javdbPeriod = event.target.value;
    await loadJavDBRankings();
  });
  q("#javdb-ranking-year").addEventListener("change", async (event) => {
    state.javdbYear = event.target.value;
    await loadJavDBRankings();
  });
  q("#sync-javdb-ranking").addEventListener("click", () => syncJavDBRanking(q("#sync-javdb-ranking")).catch(reportError));
  for (const button of qAll("#discover-kinds [data-kind]")) {
    button.addEventListener("click", async () => {
      state.discoverSource = "avfan";
      state.discoverKind = button.dataset.kind;
      syncDiscoverKindUI();
      if (state.discoverKind === "local") q("#search-input").value = "";
      if (state.discoverKind === "recommend") await loadRecommendations();
      else if (state.discoverKind === "local") await loadSearch();
      else {
        state.rankingKind = state.discoverKind;
        await loadRankings();
      }
    });
  }
  q("#ranking-pages").addEventListener("change", () => loadRankings());
  q("#sync-ranking").addEventListener("click", () => syncRanking(
    state.rankingKind,
    q("#ranking-pages").value,
    q("#ranking-enrich").checked,
    q("#sync-ranking"),
  ).catch(reportError));
  q("#sync-all-rankings").addEventListener("click", () => syncRanking(
    "all",
    1,
    true,
    q("#sync-all-rankings"),
  ).catch(reportError));

  q("#open-import-drawer").addEventListener("click", () => openImportDrawer());
  q("#clean-pool").addEventListener("click", () => {
    q("#pool-cleanup-scope").value = "";
    openDrawer("pool-cleanup");
  });
  q("#pool-cleanup-form").addEventListener("submit", (event) => {
    event.preventDefault();
    withBusy(q("#pool-cleanup-submit"), choosePoolCleanup).catch(reportError);
  });
  q("#pool-cleanup-imports").addEventListener("click", () => openImportDrawer());
  q("#open-collect-import-drawer").addEventListener("click", () => openImportDrawer());
  q("#new-collection-plan").addEventListener("click", () => openCollectionPlanEditor());
  q("#refresh-collect-tasks").addEventListener("click", () => withBusy(
    q("#refresh-collect-tasks"), () => loadCollectTasks(),
  ).catch(reportError));
  q("#refresh-collection-plans").addEventListener("click", () => withBusy(
    q("#refresh-collection-plans"), () => loadCollectionPlans(),
  ).catch(reportError));
  q("#collection-plan-form").addEventListener("submit", (event) => {
    event.preventDefault();
    saveCollectionPlanFromForm(q("#collection-plan-save")).catch(reportError);
  });
  q("#collection-plan-cancel").addEventListener("click", resetCollectionPlanForm);
  q("#collection-plan-schedule-type").addEventListener("change", syncCollectionScheduleFields);
  q("#collection-plan-cron-timezone").addEventListener("input", syncCollectionScheduleFields);
  for (const button of qAll("[data-cron]")) {
    button.addEventListener("click", () => {
      q("#collection-plan-cron-expression").value = button.dataset.cron || "";
      syncCollectionScheduleFields();
    });
  }
  q("#collection-plan-forum").addEventListener("change", () => updateCollectionPlanThreadTypes(""));
  for (const button of qAll("[data-close-drawer]")) {
    button.addEventListener("click", () => closeDrawer(button.dataset.closeDrawer));
  }
  q("#operation-drawer-backdrop").addEventListener("click", closeAllDrawers);
  q("#sync-sehuatang").addEventListener("click", () => syncSehuatang(
    q("#sehuatang-pages").value,
    q("#sehuatang-forum").value,
    q("#sehuatang-thread-type").value,
    q("#sync-sehuatang"),
  ).catch(reportError));
  q("#sehuatang-forum").addEventListener("change", (event) => {
    localStorage.setItem("sehuatang.forum_id", event.target.value);
    updateSehuatangThreadTypes();
  });
  q("#sehuatang-thread-type").addEventListener("change", (event) => {
    const forum = selectedSehuatangForum();
    if (forum) localStorage.setItem(`sehuatang.type.${forum.id}`, event.target.value);
  });
  q("#resource-upload-form").addEventListener("submit", (event) => {
    event.preventDefault();
    withBusy(q("#resource-upload"), () => uploadResource()).catch(reportError);
  });
  q("#export-sehuatang").addEventListener("click", () => exportSource("sehuatang", "sehuatang"));
  q("#export-x1080").addEventListener("click", () => exportSource("agaghhh", "x1080"));
  q("#refresh-collect-results").addEventListener("click", () => withBusy(
    q("#refresh-collect-results"),
    () => {
      resetCollectionCursor();
      loadCollectionSummary(true);
      return loadCollectionResults();
    },
  ).catch(reportError));
  const collectionFilters = {
    "#collect-search": "query",
    "#collect-source-filter": "source",
    "#collect-forum-filter": "forum",
    "#collect-type-filter": "type",
    "#collect-status-filter": "status",
    "#collect-sort": "sort",
  };
  for (const [selector, key] of Object.entries(collectionFilters)) {
    const node = q(selector);
    node.addEventListener(selector === "#collect-search" ? "input" : "change", (event) => {
      window.clearTimeout(collectionSearchTimer);
      state.collection[key] = event.target.value;
      resetCollectionCursor();
      if (key === "source") {
        state.collection.forum = "";
        renderCollectionFilterOptions(state.collection.items, state.collection.sources, state.collection.facets);
      }
      if (key === "forum" && event.target.value.includes(":")) {
        state.collection.source = event.target.value.slice(0, event.target.value.indexOf(":"));
        q("#collect-source-filter").value = state.collection.source;
      }
      if (key === "query") {
        startCollectionLoading();
        collectionSearchTimer = window.setTimeout(() => {
          loadCollectionResults().catch(reportError);
        }, 250);
        return;
      }
      loadCollectionResults().catch(reportError);
    });
  }
  q("#collect-page-size").addEventListener("change", (event) => {
    window.clearTimeout(collectionSearchTimer);
    state.collection.pageSize = Number(event.target.value) || 12;
    resetCollectionCursor();
    loadCollectionResults().catch(reportError);
  });

  for (const button of qAll("#delivery-filters [data-delivery-filter]")) {
    button.addEventListener("click", () => {
      state.deliveryFilter = button.dataset.deliveryFilter;
      for (const item of qAll("#delivery-filters [data-delivery-filter]")) item.classList.toggle("is-active", item === button);
      renderDeliveries();
    });
  }
  q("#delivery-target-filter").addEventListener("change", (event) => {
    state.deliveryTargetFilter = event.target.value;
    renderDeliveries();
  });
  q("#refresh-deliveries").addEventListener("click", () => loadDeliveries());
  q("#refresh-tasks").addEventListener("click", () => loadTaskCenter());
  q("#task-kind-filter").addEventListener("change", (event) => {
    state.taskKindFilter = event.target.value;
    renderTaskCenter();
  });
  q("#task-state-filter").addEventListener("change", (event) => {
    state.taskStateFilter = event.target.value;
    renderTaskCenter();
  });
  q("#task-log-close").addEventListener("click", closeTaskLog);

  for (const button of qAll("#rule-tabs [data-rule-tab]")) {
    button.addEventListener("click", async () => {
      state.ruleTab = button.dataset.ruleTab;
      await loadRules();
    });
  }
  for (const button of qAll("#upgrade-default-switch [data-upgrade-default]")) {
    button.addEventListener("click", () => setUpgradeDefault(button.dataset.upgradeDefault, button).catch(reportError));
  }
  for (const button of qAll("#upgrade-status-tabs [data-upgrade-status]")) {
    button.addEventListener("click", () => {
      state.upgradeStatus = button.dataset.upgradeStatus || "";
      syncUpgradeChrome();
      loadUpgrades().catch(reportError);
    });
  }
  q("#new-subscription").addEventListener("click", () => {
    resetSubscriptionForm();
    openDrawer("subscription");
    loadSehuatangForums().then(() => {
      renderSubscriptionForumOptions(subscriptionForumValue());
      syncSubscriptionNameHints();
    }).catch(() => {});
  });
  q("#subscription-kind").addEventListener("change", () => {
    syncSubscriptionFormVisibility();
    syncSubscriptionAutoName();
  });
  for (const id of ["#subscription-target-value", "#subscription-query"]) {
    q(id).addEventListener("input", syncSubscriptionAutoName);
  }
  q("#subscription-forum-select").addEventListener("change", syncSubscriptionAutoName);
  for (const id of ["#subscription-sources", "#subscription-forums"]) {
    q(id).addEventListener("input", syncSubscriptionFormVisibility);
  }
  q("#subscription-upgrade-enabled").addEventListener("change", syncSubscriptionEmbyFields);
  q("#subscription-form").addEventListener("submit", (event) => {
    event.preventDefault();
    createSubscription(q("#subscription-create")).catch(reportError);
  });
  q("#subscription-preview").addEventListener("click", () => previewSubscription(q("#subscription-preview")).catch(reportError));
  q("#subscription-cancel-edit").addEventListener("click", resetSubscriptionForm);
  for (const button of qAll("#subscription-item-tabs [data-subscription-item-state]")) {
    button.addEventListener("click", () => {
      state.subscriptionItemsState = button.dataset.subscriptionItemState || "";
      syncSubscriptionItemTabs();
      loadSubscriptionItems().catch(reportError);
    });
  }
  q("#new-push-rule").addEventListener("click", () => {
    resetPushRuleForm();
    openDrawer("push");
  });
  q("#push-rule-form").addEventListener("submit", (event) => {
    event.preventDefault();
    savePushRuleFromForm(q("#push-rule-save")).catch(reportError);
  });
  q("#push-rule-cancel").addEventListener("click", resetPushRuleForm);
  q("#new-archive-rule").addEventListener("click", () => {
    resetArchiveRuleForm();
    openDrawer("archive");
  });
  q("#archive-rule-form").addEventListener("submit", (event) => {
    event.preventDefault();
    saveArchiveRuleFromForm(q("#archive-rule-save")).catch(reportError);
  });
  q("#archive-rule-cancel").addEventListener("click", resetArchiveRuleForm);
  q("#archive-run").addEventListener("click", () => withBusy(q("#archive-run"), async () => {
    const task = await api("/api/archive/extract", { method: "POST", body: {} });
    toast("解压任务已启动");
    await refreshTasks();
    highlightTask(task.id);
  }).catch(reportError));
  q("#emby-sync").addEventListener("click", () => withBusy(q("#emby-sync"), async () => {
    const task = await api("/api/emby/sync", { method: "POST", body: {} });
    toast("Emby 同步已启动");
    await refreshTasks();
    highlightTask(task.id);
  }).catch(reportError));
  q("#emby-baseline").addEventListener("click", () => withBusy(q("#emby-baseline"), async () => {
    // The baseline action reuses the same reconciliation as the manual sync, so
    // a rerun is a safe, explicit re-inventory rather than a second code path.
    const task = await api("/api/emby/sync", { method: "POST", body: {} });
    toast("初始档案扫描已启动，完成后可在变更记录中人工核对");
    await refreshTasks();
    highlightTask(task.id);
  }).catch(reportError));
  q("#repair-covers").addEventListener("click", () => withBusy(q("#repair-covers"), async () => {
    const task = await api("/api/covers/repair", { method: "POST", body: {} });
    toast("批量刷新封面候选任务已启动");
    await refreshTasks();
    highlightTask(task.id);
  }).catch(reportError));

  for (const button of qAll(".settings-jump[data-settings-jump]")) {
    button.addEventListener("click", () => scrollToSettingsSection(button.dataset.settingsJump));
  }
  q('[data-settings-card="avfan"]').addEventListener("submit", (event) => {
    event.preventDefault();
    saveAVFanCard(q("#save-avfan")).catch(reportError);
  });
  q('[data-settings-card="sehuatang"]').addEventListener("submit", (event) => {
    event.preventDefault();
    saveSehuatangCard(q("#save-sehuatang")).catch(reportError);
  });
  q('[data-settings-card="javdb"]').addEventListener("submit", (event) => {
    event.preventDefault();
    saveJavDBCard(q("#save-javdb")).catch(reportError);
  });
  q("#setting-javdb-enabled").addEventListener("change", () => syncJavDBFormState());
  q("#test-javdb").addEventListener("click", () => testJavDBCard(q("#test-javdb")).catch(reportError));
  q("#clear-javdb").addEventListener("click", () => clearJavDBCard(q("#clear-javdb")).catch(reportError));
  q("#javdb-reset-guard").addEventListener("click", () => resetJavDBGuardCard(q("#javdb-reset-guard")).catch(reportError));
  q('[data-settings-card="qbittorrent"]').addEventListener("submit", (event) => {
    event.preventDefault();
    saveDownloaderCard("qbittorrent", q("#save-qbittorrent")).catch(reportError);
  });
  q('[data-settings-card="cd2"]').addEventListener("submit", (event) => {
    event.preventDefault();
    saveDownloaderCard("cd2", q("#save-cd2")).catch(reportError);
  });
  q('[data-settings-card="account"]').addEventListener("submit", (event) => {
    event.preventDefault();
    saveAccountCard(q("#save-account")).catch(reportError);
  });
  q('[data-settings-card="flaresolverr"]').addEventListener("submit", (event) => {
    event.preventDefault();
    saveFlareSolverrCard(q("#save-flaresolverr")).catch(reportError);
  });
  q("#test-flaresolverr").addEventListener("click", () => testFlareSolverrCard(q("#test-flaresolverr")).catch(reportError));
  q('[data-settings-card="emby"]').addEventListener("submit", (event) => {
    event.preventDefault();
    saveEmbyCard(q("#save-emby")).catch(reportError);
  });
  q("#test-emby").addEventListener("click", () => testEmbyCard(q("#test-emby")).catch(reportError));
  q('[data-settings-card="telegram"]').addEventListener("submit", (event) => {
    event.preventDefault();
    saveTelegramCard(q("#save-telegram")).catch(reportError);
  });
  q("#test-telegram").addEventListener("click", () => testTelegramCard(q("#test-telegram")).catch(reportError));
  q("#clear-telegram-token").addEventListener("click", () => clearTelegramToken(q("#clear-telegram-token")).catch(reportError));
  q("#setting-telegram-commands").addEventListener("change", syncTelegramReceiveFields);
  q("#setting-telegram-import").addEventListener("change", syncTelegramReceiveFields);
  q("#load-emby-libraries").addEventListener("click", () => loadEmbyLibraries(q("#load-emby-libraries")).catch(reportError));
  q("#provision-emby-webhook").addEventListener("click", () => provisionEmbyWebhook(q("#provision-emby-webhook")).catch(reportError));
  q("#rotate-emby-webhook").addEventListener("click", () => provisionEmbyWebhook(q("#rotate-emby-webhook"), true).catch(reportError));
  q("#copy-emby-webhook").addEventListener("click", () => copyEmbyWebhook().catch(reportError));
  for (const button of qAll("[data-test-integration]")) {
    button.addEventListener("click", () => testIntegration(button.dataset.testIntegration, button).catch(reportError));
  }
  q("#login-avfan").addEventListener("click", () => loginAVFan(q("#login-avfan")).catch(reportError));
  q("#setting-cd2-auth").addEventListener("change", syncCD2AuthFields);
  for (const button of qAll("#theme-choices [data-theme-mode]")) {
    button.addEventListener("click", () => {
      window.__secarTheme?.setMode(button.dataset.themeMode);
      state.themeMode = button.dataset.themeMode;
      initTheme();
    });
  }
  q('[data-settings-card="proxy"]').addEventListener("submit", (event) => {
    event.preventDefault();
    saveProxy(q("#proxy-save")).catch(reportError);
  });
  q("#proxy-reset").addEventListener("click", () => resetProxy(q("#proxy-reset")).catch(reportError));
  for (const entry of qAll("[data-open-connectivity]")) {
    entry.addEventListener("click", () => {
      closeQuickAccessDialog();
      openConnectivityDialog().catch(reportError);
    });
  }
  const connectivityDialog = q("#proxy-connectivity-dialog");
  q("#connectivity-close").addEventListener("click", closeConnectivityDialog);
  q("#connectivity-test-all").addEventListener("click", () => {
    runAllConnectivityTests().catch(reportError);
  });
  // A click on the backdrop lands on the <dialog> element itself, never a child.
  connectivityDialog.addEventListener("click", (event) => {
    if (event.target === connectivityDialog) closeConnectivityDialog();
  });
  connectivityDialog.addEventListener("close", closeConnectivityDialog);

  q("#dialog-close").addEventListener("click", closeMovie);
  q("#movie-dialog").addEventListener("click", (event) => {
    if (event.target.id === "movie-dialog") closeMovie();
  });
  const coverDialog = q("#cover-dialog");
  q("#cover-confirm").addEventListener("click", () => confirmCoverSelection());
  q("#cover-restore-auto").addEventListener("click", () => restoreAutomaticCover());
  coverDialog.addEventListener("click", (event) => {
    if (event.target === coverDialog) coverDialog.close();
  });
  coverDialog.addEventListener("close", () => {
    coverDialogGeneration += 1;
    coverDialogMovie = null;
    coverDialogView = null;
    coverDialogChoice = "";
    coverDialogReady = false;
    coverDialogPreviewToken += 1;
    q("#cover-confirm").disabled = true;
  });
  const imagePreviewDialog = q("#image-preview-dialog");
  q("#image-preview-prev").addEventListener("click", () => stepImagePreview(-1));
  q("#image-preview-next").addEventListener("click", () => stepImagePreview(1));
  imagePreviewDialog.addEventListener("keydown", (event) => {
    if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
    event.preventDefault();
    stepImagePreview(event.key === "ArrowLeft" ? -1 : 1);
  });
  imagePreviewDialog.addEventListener("click", (event) => {
    if (event.target === imagePreviewDialog) imagePreviewDialog.close();
  });
  imagePreviewDialog.addEventListener("close", () => {
    if (imagePreviewDialog.open) return;
    imagePreviewURLs = [];
    clear(q("#image-preview-frame"));
  });
  q("#collection-drawer-close").addEventListener("click", closeCollectionDrawer);
  q("#collection-drawer-backdrop").addEventListener("click", closeCollectionDrawer);
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Escape" || imagePreviewDialog.open || q("#pool-cleanup-confirm").open) return;
    // The connectivity dialog is a native <dialog>: let the browser run its own
    // close (and our close handler) instead of also tearing down other layers.
    if (q("#proxy-connectivity-dialog")?.open) return;
    if (q("#quick-access-dialog")?.open) return;
    if (q("#cover-dialog")?.open) return;
    if (taskLogOpen()) closeTaskLog();
    else if (qAll(".side-drawer").some((node) => !node.hidden)) closeAllDrawers();
    else if (!q("#collection-drawer").hidden) closeCollectionDrawer();
    else if (!q("#movie-dialog").hidden) closeMovie();
    else if (q("details.popover-menu[open]")) {
      for (const menu of qAll("details.popover-menu[open]")) menu.open = false;
    }
  });
  window.addEventListener("resize", () => {
    if (descriptionResizeFrame) cancelAnimationFrame(descriptionResizeFrame);
    descriptionResizeFrame = requestAnimationFrame(() => {
      descriptionResizeFrame = 0;
      const paragraph = q("#movie-detail .detail-description");
      const toggle = q("#movie-detail .detail-description-toggle");
      if (paragraph && toggle) measureDescriptionOverflow(paragraph, toggle);
    });
  });
  window.addEventListener("hashchange", () => {
    const target = normalizeView(location.hash.slice(1));
    if (target !== state.view) navigate(target, { updateHash: false });
  });
  window.addEventListener("storage", (event) => {
    if (event.key === "secar.theme") initTheme();
  });
  window.addEventListener("secar:theme", initTheme);
}

async function boot() {
  bindEvents();
  initTheme();
  await checkHealth();
  const initial = location.hash.slice(1);
  const view = normalizeView(initial);
  const options = { updateHash: false, scroll: false };
  if (initial === "search") {
    state.searchMode = "remote";
    state.discoverKind = "search";
    options.discoverKind = "search";
  }
  if (view !== "home" && view !== "settings") {
    try {
      const data = await api("/api/settings/integrations");
      state.csrf = data.csrf_token || state.csrf;
      state.settings = data.settings;
      syncJavDBVisibility();
    } catch {}
  }
  await navigate(view, options);
  await refreshTasks();
  window.setInterval(pollRunningTasks, 5000);
  window.setInterval(checkHealth, 30000);
}

boot().catch(reportError);
