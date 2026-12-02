const state = {
  csrf: "",
  view: "dashboard",
  rankingKind: "hot_24h",
  settings: null,
  dashboard: null,
  searchToken: 0,
  taskPollBusy: false,
  lastRunning: 0,
  collectRunning: 0,
  editingPushRuleId: "",
  editingArchiveRuleId: "",
};

const kindLabels = {
  hot_24h: "24 小时热度榜",
  hot_7d: "7 天热度榜",
  hot_30d: "30 天热度榜",
  fanza_ranking: "FANZA 排行",
};

const assetTypeLabels = {
  magnet: "磁力",
  torrent_file: "种子",
  ed2k: "ED2K",
};

const taskStateLabels = {
  running: "进行中",
  succeeded: "已完成",
  failed: "失败",
  canceled: "已取消",
};

const deliveryStateLabels = {
  pending: "待提交",
  submitted: "已提交",
  downloading: "下载中",
  completed: "已完成",
  skipped_duplicate: "已存在",
  failed: "失败",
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
    return "AVFan 触发了人机验证，远程请求已暂停约 15 分钟；请先在设置页保存有效的 AVFan Cookie，或更换出口网络后重试。";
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

function $(selector, root = document) {
  return root.querySelector(selector);
}

function $all(selector, root = document) {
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

async function apiForm(path, formData) {
  if (!state.csrf) throw new APIError("页面令牌尚未加载，请刷新页面", 403, "csrf_missing");
  const response = await fetch(path, {
    method: "POST",
    headers: { Accept: "application/json", "X-CSRF-Token": state.csrf },
    cache: "no-store",
    body: formData,
  });
  const raw = await response.text();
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
  if (!response.ok) {
    if (payload?.error?.code === "auth_required") {
      redirectToLogin();
      throw new APIError("登录已失效，正在转到登录页…", response.status, "auth_required");
    }
    let message = payload?.error?.message || `请求失败（HTTP ${response.status}）`;
    if (response.status === 413) message = "文件超出大小限制，请压缩或拆分后重试。";
    else if (response.status === 429) message = "服务器正在处理其他上传，请稍后重试。";
    else if (response.status === 502 || response.status === 504) message = "网关超时：上传耗时过长，请稍后重试。";
    throw new APIError(message, response.status, payload?.error?.code || "request_failed");
  }
  return payload;
}

let toastTimer = 0;
function toast(message, isError = false) {
  const node = $("#toast");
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
  // Every caller funnels through here, so a rejected operation is surfaced as
  // an error toast once. Callers may still .catch(reportError) without
  // duplicating it.
  if (!button) {
    try {
      return await operation();
    } catch (error) {
      reportError(error);
      throw error;
    }
  }
  const label = button.textContent;
  button.disabled = true;
  try {
    return await operation();
  } catch (error) {
    reportError(error);
    throw error;
  } finally {
    button.disabled = false;
    button.textContent = label;
  }
}

function reportError(error) {
  // withBusy already toasted the failure; a second toast would just flicker.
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

function safeImageURL(url) {
  const value = String(url || "").trim();
  if (/^\/covers\/[^/]+$/i.test(value)) return value;
  if (/^\/api\/sehuatang\/image\?url=/i.test(value)) return value;
  if (/^https:\/\/[^/]/i.test(value)) return value;
  return "";
}

function createCover(url, label, className = "cover", fallbackURL = "") {
  const cover = el("div", { className });
  const candidates = [safeImageURL(url), safeImageURL(fallbackURL)]
    .filter((value, index, values) => value && values.indexOf(value) === index);
  if (!candidates.length) {
    cover.append(el("span", { className: "cover-placeholder", text: label || "SECAR" }));
    return cover;
  }
  const image = el("img", { src: candidates[0], alt: "", loading: "lazy" });
  image.referrerPolicy = "no-referrer";
  let candidateIndex = 0;
  image.addEventListener("error", () => {
    candidateIndex += 1;
    if (candidateIndex < candidates.length) {
      image.src = candidates[candidateIndex];
      return;
    }
    image.remove();
    cover.append(el("span", { className: "cover-placeholder", text: label || "SECAR" }));
  });
  cover.append(image);
  return cover;
}

function createMovieCard(movie, rank = 0) {
  const performers = normalizePerformers(movie);
  const card = el(
    "article",
    {
      className: "movie-card",
      tabIndex: 0,
      role: "button",
      attrs: { "aria-label": `查看 ${movie.normalized_code || movie.title || "影片"} 详情` },
    },
    createCover(movie.cover_url, movie.normalized_code || "SECAR"),
  );
  if (rank) card.querySelector(".cover").append(el("span", { className: "movie-rank", text: rank }));
  const footer = el(
    "div",
    { className: "movie-footer" },
    el("span", { className: "rating", text: movie.rating ? `★ ${Number(movie.rating).toFixed(1)}` : "" }),
    el("span", { className: "movie-meta", text: movie.release_date || "" }),
  );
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
  container.className = "movie-grid";
  if (!Array.isArray(movies) || movies.length === 0) {
    container.append(emptyState(emptyMessage));
    return;
  }
  for (const movie of movies) container.append(createMovieCard(movie, movie?.rank || 0));
}

function collectionAssetLabel(type) {
  return assetTypeLabels[String(type || "").toLowerCase()] || String(type || "资源").toUpperCase();
}

function collectionTypeText(item) {
  const types = (item.resource_types || []).map(collectionAssetLabel);
  return types.length ? types.join(" / ") : "无资源";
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
  if (!item.total_size) return "未知";
  return `${item.size_complete ? "" : "≥ "}${formatBytes(item.total_size)}`;
}

function collectionImages(item) {
  const images = (item.post?.images || [])
    .map((value) => {
      const safe = safeImageURL(value);
      if (!safe || safe.startsWith("/")) return safe;
      return `/api/sehuatang/image?url=${encodeURIComponent(safe)}`;
    })
    .filter(Boolean);
  return images.filter((value, index, values) => values.indexOf(value) === index);
}

function collectionStatus(movie) {
  if (!movie) return { label: "未匹配", className: "failed" };
  if (!movie.cover_url || !movie.description || !(movie.performers || []).length) {
    return { label: "待补全", className: "running" };
  }
  return { label: "已匹配", className: "succeeded" };
}

function collectionFact(label, value) {
  return el(
    "div",
    { className: "collection-fact" },
    el("span", { text: label }),
    el("b", { text: value || "—" }),
  );
}

function createCollectionCard(item) {
  const post = item.post || {};
  const movie = item.movie || null;
  const resources = item.resources || [];
  const images = collectionImages(item);
  const code = movie?.normalized_code || "NO CODE";
  const status = collectionStatus(movie);
  const cover = createCover(images[0], code, "cover collection-cover", movie?.cover_url);
  if (images.length) {
    cover.append(el("span", { className: "collection-image-count", text: `${images.length} 图` }));
  }
  const card = el(
    "article",
    {
      className: "collection-card",
    },
    cover,
  );
  const facts = el(
    "div",
    { className: "collection-facts" },
    collectionFact("板块", item.forum_name || post.forum_id || "未标注"),
    collectionFact("发帖", formatShortTime(post.published_at || post.fetched_at)),
    collectionFact("资源", `${resources.length} 个 · ${collectionTypeText(item)}`),
    collectionFact("大小", collectionSizeText(item)),
  );
  const tags = el("div", { className: "tag-row collection-tags" });
  tags.append(el("span", { className: "tag", text: collectionResolution(item) }));
  if (post.author) tags.append(el("span", { className: "tag", text: post.author }));

  const detailButton = el("button", { className: "button subtle", type: "button", text: "查看详情" });
  detailButton.addEventListener("click", (event) => {
    event.stopPropagation();
    openCollection(item);
  });
  const copyButton = el("button", { className: "button ghost", type: "button", text: "复制链接" });
  copyButton.disabled = !resources.length;
  copyButton.addEventListener("click", (event) => {
    event.stopPropagation();
    if (resources[0]?.id) withBusy(copyButton, () => copyResourceLink(resources[0].id)).catch(reportError);
  });

  card.append(el(
    "div",
    { className: "collection-card-body" },
    el("div", { className: "collection-card-kicker" },
      el("span", { className: `status-badge ${status.className}`, text: status.label }),
      el("span", { className: "movie-code", text: code }),
    ),
    el("h3", { className: "collection-title", text: post.title || movie?.title || "未命名采集结果" }),
    facts,
    tags,
    el("div", { className: "collection-card-actions" }, detailButton, copyButton),
  ));
  card.addEventListener("click", () => openCollection(item));
  return card;
}

function renderCollectionResults(data) {
  const statsNode = $("#collect-results-stats");
  const list = $("#collect-results");
  const stats = data?.stats || {};
  clear(statsNode);
  statsNode.className = "collection-kpis";
  const kpis = [
    ["采集帖子", Number(stats.posts || 0).toLocaleString("zh-CN"), "已落库"],
    ["资源", Number(stats.resources || 0).toLocaleString("zh-CN"), "磁力 / 种子 / ED2K"],
    ["匹配影片", Number(stats.movies || 0).toLocaleString("zh-CN"), "可查看详情与推送"],
    ["最近采集", stats.last_captured_at ? formatShortTime(stats.last_captured_at) : "—", "最新入库时间"],
  ];
  for (const [index, [label, value, note]] of kpis.entries()) {
    statsNode.append(el(
      "article",
      { className: index === kpis.length - 1 ? "collection-kpi is-time" : "collection-kpi" },
      el("span", { text: label }),
      el("strong", { text: String(value) }),
      el("small", { text: note }),
    ));
  }

  const items = Array.isArray(data?.items) ? data.items : [];
  const meta = $("#collect-results-meta");
  meta.textContent = items.length
    ? `共 ${Number(stats.posts || 0).toLocaleString("zh-CN")} 个帖子 · ${Number(stats.resources || 0).toLocaleString("zh-CN")} 个资源，最近采集 ${formatTime(stats.last_captured_at)}`
    : "采集完成后，帖子、番号、图片和资源会直接显示在这里。";
  clear(list);
  list.className = "collection-grid";
  if (!items.length) {
    list.append(emptyState("还没有采集结果。先选择分区并开始采集，下方会自动刷新。"));
    return;
  }
  for (const item of items) list.append(createCollectionCard(item));
}

async function loadCollectionResults() {
  const list = $("#collect-results");
  showLoading(list, "正在读取采集结果…");
  try {
    const data = await api("/api/sehuatang/results?limit=60");
    renderCollectionResults(data);
  } catch (error) {
    const statsNode = $("#collect-results-stats");
    clear(statsNode);
    statsNode.className = "collection-kpis";
    statsNode.append(emptyState(error.message));
    $("#collect-results-meta").textContent = "采集结果读取失败。";
    clear(list);
    list.className = "collection-grid";
    list.append(emptyState(error.message));
  }
}

function openCollection(item) {
  detailMovieId = "";
  const backdrop = $("#movie-dialog");
  backdrop.hidden = false;
  document.body.style.overflow = "hidden";
  renderCollectionDetail(item);
}

function renderCollectionDetail(item) {
  const content = $("#movie-detail");
  clear(content);
  const post = item.post || {};
  const movie = item.movie || null;
  const resources = item.resources || [];
  const images = collectionImages(item);
  const status = collectionStatus(movie);
  const code = movie?.normalized_code || "NO CODE";

  const hero = el("div", { className: "detail-hero" });
  hero.append(createCover(images[0], code, "detail-cover", movie?.cover_url));
  const copy = el("div", { className: "detail-copy" });
  copy.append(el(
    "div",
    { className: "collection-detail-flags" },
    el("span", { className: `status-badge ${status.className}`, text: status.label }),
    el("span", { className: "tag", text: item.forum_name || post.forum_id || "未标注板块" }),
  ));
  copy.append(el("span", { className: "detail-code", text: code }));
  copy.append(el("h2", { id: "dialog-title", text: post.title || movie?.title || "未命名采集结果" }));
  if (movie?.title && movie.title !== post.title) {
    copy.append(el("p", { className: "detail-description", text: movie.title }));
  }
  if (item.excerpt) copy.append(el("p", { className: "detail-description", text: item.excerpt }));

  const meta = el("div", { className: "meta-grid" });
  const metaRows = [
    ["大小", collectionSizeText(item)],
    ["分辨率", collectionResolution(item)],
    ["类型", collectionTypeText(item)],
    ["板块", item.forum_name || post.forum_id],
    ["发帖时间", post.published_at ? formatTime(post.published_at) : ""],
    ["采集时间", post.fetched_at ? formatTime(post.fetched_at) : ""],
    ["资源数量", `${resources.length}`],
    ["片商", movie?.maker || movie?.publisher || ""],
    ["女优", normalizePerformers(movie).join("、")],
  ];
  for (const [label, value] of metaRows) {
    if (!value) continue;
    meta.append(el("div", { className: "meta-item" }, el("span", { text: label }), el("b", { text: value })));
  }
  if (meta.childElementCount) copy.append(meta);

  const actions = el("div", { className: "collection-detail-actions" });
  if (post.url && /^https:\/\//i.test(post.url)) {
    actions.append(el("a", {
      className: "button ghost",
      href: post.url,
      target: "_blank",
      rel: "noreferrer",
      text: "打开原始帖子 ↗",
    }));
  }
  if (movie?.id) {
    const movieButton = el("button", { className: "button primary", type: "button", text: "查看影片资料" });
    movieButton.addEventListener("click", () => openMovie(movie.id));
    actions.append(movieButton);
  }
  if (actions.childElementCount) copy.append(actions);
  hero.append(copy);
  content.append(hero);

  if (images.length > 1) {
    const gallery = el(
      "section",
      { className: "detail-section" },
      el("h3", { text: `原帖图片（${images.length}）` }),
    );
    const shots = el("div", { className: "collection-gallery" });
    for (const url of images.slice(0, 12)) {
      const shot = el("a", { className: "collection-shot", href: url, target: "_blank", rel: "noreferrer" });
      const image = el("img", { src: url, alt: "", loading: "lazy" });
      image.referrerPolicy = "no-referrer";
      shot.append(image);
      shots.append(shot);
    }
    gallery.append(shots);
    content.append(gallery);
  }

  const section = el(
    "section",
    { className: "detail-section" },
    el("h3", { text: `采集到的资源（${resources.length}）` }),
  );
  if (!resources.length) {
    section.append(el("p", { className: "notice is-warn", text: "这个帖子没有解析到可用的磁力、种子或 ED2K 资源。" }));
  } else {
    const list = el("div", { className: "resource-list" });
    for (const resource of resources) {
      list.append(movie ? createResourceCard(movie, resource) : createStandaloneResourceCard(resource));
    }
    section.append(list);
  }
  content.append(section);
}

function createStandaloneResourceCard(resource) {
  const type = String(resource.asset_type || "").toLowerCase();
  const typeLabel = type === "torrent_file" ? "TORRENT" : type.toUpperCase();
  const details = [
    resource.quality?.length ? resource.quality.join(" / ") : "",
    formatBytes(resource.size_bytes) || "大小未知",
    resource.published_at,
    resource.infohash ? `BTIH ${resource.infohash.slice(0, 12)}…` : "",
  ].filter(Boolean).join(" · ");
  const copyButton = el("button", { className: "button subtle", type: "button", text: "复制链接" });
  copyButton.addEventListener("click", () => withBusy(copyButton, () => copyResourceLink(resource.id)).catch(reportError));
  return el(
    "div",
    { className: "resource-card" },
    el("span", { className: "asset-mark", text: typeLabel }),
    el(
      "div",
      {},
      el("b", { text: resource.name || `${typeLabel} 资源` }),
      el("small", { text: details }),
    ),
    el("div", { className: "resource-actions" }, copyButton),
  );
}

async function checkHealth() {
  const pill = $("#health-pill");
  const label = $("#health-text");
  if (!pill || !label) return;
  pill.className = "status-pill is-loading";
  label.textContent = "检查服务";
  try {
    const response = await fetch("/healthz", { cache: "no-store" });
    if (response.status === 401) {
      redirectToLogin();
      return;
    }
    const health = await response.json();
    if (!response.ok || health.status !== "ok") throw new Error("degraded");
    pill.className = "status-pill is-ok";
    label.textContent = `${health.version || "online"} · 正常`;
    pill.title = `数据库 ${health.database}，迁移 ${health.migration}`;
  } catch {
    pill.className = "status-pill is-error";
    label.textContent = "服务异常";
    pill.title = "健康检查未通过";
  }
}

function statePill(label, stateName) {
  const node = el("span", { className: `mini-state ${stateName}`, text: label });
  return node;
}

function renderDashboard(data) {
  state.dashboard = data;
  state.settings = data.integrations;
  state.csrf = data.csrf_token || state.csrf;
  const counts = data.counts || {};
  $("#stat-movies").textContent = Number(counts.movies || 0).toLocaleString("zh-CN");
  $("#stat-resources").textContent = Number(counts.resources || 0).toLocaleString("zh-CN");
  $("#stat-posts").textContent = Number(counts.content_posts || 0).toLocaleString("zh-CN");
  $("#stat-deliveries").textContent = Number(counts.delivery_jobs || 0).toLocaleString("zh-CN");

  const integrations = data.integrations || {};
  setReadiness($("#ready-avfan"), Boolean(integrations.avfan_cookie_present), "会话已保存", "未登录");
  setReadiness($("#ready-sehuatang"), Boolean(integrations.integrated_sources_ready), "就绪", "待配置");
  setReadiness($("#ready-qb"), Boolean(integrations.qbittorrent_ready), "就绪", "待配置");
  setReadiness($("#ready-cd2"), Boolean(integrations.cd2_ready), "就绪", "待配置");

  $("#auto-sync-summary").textContent = integrations.auto_sync
    ? `每 ${integrations.sync_interval_minutes || 30} 分钟自动更新四类榜单，并补全影片详情。`
    : "自动榜单更新当前已关闭。你可以随时手动更新，或在设置中开启自动同步。";
  const collectHint = $("#collect-readiness");
  collectHint.textContent = integrations.integrated_sources_ready
    ? "SeHuaTang Cookie 已配置，可以开始采集。"
    : "SeHuaTang 尚未配置 Cookie。请先在设置中填写登录 Cookie。";
  collectHint.className = integrations.integrated_sources_ready ? "fine-print" : "fine-print muted";

  const rankingNode = $("#dashboard-ranking");
  const entries = data.ranking?.entries || [];
  clear(rankingNode);
  rankingNode.className = "ranking-strip";
  if (entries.length === 0) {
    rankingNode.append(emptyState("还没有榜单数据。点击“更新全部榜单”开始同步。"));
  } else {
    for (const entry of entries.slice(0, 8)) {
      const mini = el(
        "article",
        { className: "rank-mini", tabIndex: 0, role: "button" },
        createCover(entry.movie?.cover_url, `#${entry.rank}`),
      );
      mini.querySelector(".cover").append(el("span", { className: "movie-rank", text: entry.rank }));
      mini.append(
        el(
          "div",
          { className: "rank-mini-copy" },
          el("b", { text: entry.movie?.normalized_code || "NO CODE" }),
          el("small", { text: entry.movie?.title || "未命名影片" }),
        ),
      );
      mini.addEventListener("click", () => openMovie(entry.movie?.id));
      mini.addEventListener("keydown", (event) => {
        if (event.key === "Enter" || event.key === " ") {
          event.preventDefault();
          openMovie(entry.movie?.id);
        }
      });
      rankingNode.append(mini);
    }
  }
  renderTaskList($("#dashboard-tasks"), data.tasks || [], true);
  state.lastRunning = (data.tasks || []).filter((task) => task.state === "running").length;
}

function setReadiness(node, ready, okLabel, fallback) {
  if (!node) return;
  node.className = `mini-state ${ready ? "is-ok" : "is-warn"}`;
  node.textContent = ready ? okLabel : fallback;
}

async function loadDashboard() {
  const data = await api("/api/dashboard");
  renderDashboard(data);
}

let detailMovieId = "";
async function openMovie(id) {
  if (!id) return;
  detailMovieId = id;
  const backdrop = $("#movie-dialog");
  const content = $("#movie-detail");
  backdrop.hidden = false;
  document.body.style.overflow = "hidden";
  clear(content);
  content.append(el("p", { className: "loading-block", text: "正在读取影片与资源…" }));
  try {
    const data = await api(`/api/movies/${encodeURIComponent(id)}/resources`);
    if (detailMovieId !== id) return;
    renderMovieDetail(data.movie, data.resources || []);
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
  $("#movie-dialog").hidden = true;
  document.body.style.overflow = "";
}

function renderMovieDetail(movie, resources) {
  const content = $("#movie-detail");
  clear(content);
  const performers = normalizePerformers(movie);
  const hero = el("div", { className: "detail-hero" });
  hero.append(createCover(movie.cover_url, movie.normalized_code || "SECAR", "detail-cover"));
  const copy = el(
    "div",
    { className: "detail-copy" },
    el("span", { className: "detail-code", text: movie.normalized_code || "NO CODE" }),
    el("h2", { id: "dialog-title", text: movie.title || "未命名影片" }),
  );
  if (movie.description) copy.append(el("p", { className: "detail-description", text: movie.description }));
  const meta = el("div", { className: "meta-grid" });
  for (const [label, value] of [
    ["发行日期", movie.release_date],
    ["片商", movie.maker || movie.publisher],
    ["系列", movie.series],
    ["时长", movie.duration_minutes ? `${movie.duration_minutes} 分钟` : ""],
    ["评分", movie.rating ? `${Number(movie.rating).toFixed(1)}${movie.rating_count ? ` / ${movie.rating_count} 人` : ""}` : ""],
    ["资源数量", `${resources.length}`],
  ]) {
    if (!value) continue;
    meta.append(el("div", { className: "meta-item" }, el("span", { text: label }), el("b", { text: value })));
  }
  if (meta.childElementCount) copy.append(meta);
  if (performers.length) {
    copy.append(el("p", { className: "detail-description" }, el("b", { text: "女优：" }), performers.join("、")));
  }
  if (Array.isArray(movie.tags) && movie.tags.length) {
    const tags = el("div", { className: "tag-row" });
    for (const tag of movie.tags.slice(0, 12)) tags.append(el("span", { className: "tag", text: tag }));
    copy.append(tags);
  }
  if (movie.url && /^https:\/\//i.test(movie.url)) {
    copy.append(
      el("p", {}, el("a", { className: "text-button", href: movie.url, target: "_blank", rel: "noreferrer", text: "打开 AVFan 原始页面 ↗" })),
    );
  }
  hero.append(copy);
  content.append(hero);

  const section = el(
    "section",
    { className: "detail-section" },
    el("h3", { text: `资源（${resources.length}）` }),
  );
  if (resources.length === 0) {
    section.append(
      el("p", {
        className: "notice is-warn",
        text: "这部影片还没有关联资源。先运行 SeHuaTang 采集，再按番号搜索回来查看。",
      }),
    );
  } else {
    const list = el("div", { className: "resource-list" });
    for (const resource of resources) list.append(createResourceCard(movie, resource));
    section.append(list);
  }
  content.append(section);
}

function createResourceCard(movie, resource) {
  const type = String(resource.asset_type || "").toLowerCase();
  const typeLabel = type === "torrent_file" ? "TORRENT" : type.toUpperCase();
  const details = [
    resource.quality?.length ? resource.quality.join(" / ") : "",
    formatBytes(resource.size_bytes),
    resource.published_at,
  ].filter(Boolean).join(" · ");
  const actions = el("div", { className: "resource-actions" });
  const copyButton = el("button", { className: "button subtle", type: "button", text: "复制链接" });
  copyButton.addEventListener("click", () => withBusy(copyButton, () => copyResourceLink(resource.id)));
  actions.append(copyButton);

  const qbSupported = resource.qbittorrent_capability?.supported === true;
  const qbButton = el("button", {
    className: "button primary",
    type: "button",
    text: "送往 qB",
    title: qbSupported ? "" : resource.qbittorrent_capability?.reason || "不支持",
  });
  qbButton.disabled = !qbSupported;
  qbButton.addEventListener("click", () => withBusy(qbButton, () => deliverResource(movie, resource, "qbittorrent")));
  actions.append(qbButton);

  const cd2Supported = resource.cd2_capability?.supported === true;
  const cd2Button = el("button", {
    className: "button ghost",
    type: "button",
    text: "送往 CD2",
    title: cd2Supported ? "" : resource.cd2_capability?.reason || "不支持",
  });
  cd2Button.disabled = !cd2Supported;
  cd2Button.addEventListener("click", () => withBusy(cd2Button, () => deliverResource(movie, resource, "cd2")));
  actions.append(cd2Button);

  return el(
    "div",
    { className: "resource-card" },
    el("span", { className: "asset-mark", text: typeLabel }),
    el(
      "div",
      {},
      el("b", { text: resource.name || `${typeLabel} 资源` }),
      el("small", {
        text: [details, resource.infohash ? `BTIH ${resource.infohash.slice(0, 12)}…` : ""].filter(Boolean).join(" · "),
      }),
    ),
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
    body: {
      movie_id: movie.id,
      resource_id: resource.id,
      target,
      apply: true,
    },
  });
  const destination = target === "qbittorrent" ? "qBittorrent" : "CloudDrive2";
  if (result?.duplicate) toast(`${destination} 中已存在该资源，未重复提交`);
  else if (result?.added) toast(`已提交到 ${destination}${result.result_path ? `：${result.result_path}` : ""}`);
  else toast(`请求已提交到 ${destination}`);
  if (state.view === "deliveries") await loadDeliveries();
  if (state.view === "dashboard") await loadDashboard();
}

async function loadRankings() {
  const container = $("#ranking-grid");
  showLoading(container, "正在读取榜单…");
  try {
    const pages = Math.max(1, Number($("#ranking-pages").value) || 1);
    const data = await api(`/api/rankings/latest?kind=${encodeURIComponent(state.rankingKind)}&pages=${pages}`);
    $("#ranking-title").textContent = kindLabels[state.rankingKind] || state.rankingKind;
    const ranking = data.ranking;
    if (!ranking) {
      $("#ranking-meta").textContent = "尚未同步";
      renderMovies(container, [], "还没有这个榜单的数据，点击“更新当前榜单”开始同步。");
      return;
    }
    const pageLabel = ranking.pages > 1 ? ` · ${ranking.pages} 页` : "";
    $("#ranking-meta").textContent = `${ranking.entries?.length || 0} 条${pageLabel} · ${formatTime(ranking.captured_at)}`;
    const movies = (ranking.entries || [])
      .filter((entry) => entry?.movie)
      .map((entry) => ({ ...entry.movie, rank: entry.rank || 0 }));
    renderMovies(container, movies, "这个榜单暂时没有条目。");
  } catch (error) {
    $("#ranking-meta").textContent = "";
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
    await navigate("tasks");
    highlightTask(task.id);
  });
}

async function loadSearch() {
  const input = $("#search-input");
  const mode = $("#search-mode").value;
  if (mode === "remote") return;
  const query = input.value.trim();
  const container = $("#search-results");
  showLoading(container, "正在搜索本地片库…");
  try {
    const data = await api(`/api/search?q=${encodeURIComponent(query)}&limit=60`);
    $("#search-count").textContent = `${data.movies?.length || 0} 个结果`;
    renderMovies(container, data.movies || [], query ? "本地片库没有匹配结果。切换到“远程 AVFan”再试。" : "本地片库还是空的，先同步榜单或远程搜索。");
  } catch (error) {
    showLoading(container, error.message);
  }
}

async function runSearch() {
  const mode = $("#search-mode").value;
  if (mode === "local") return loadSearch();
  const query = $("#search-input").value.trim();
  if (!query) {
    toast("远程搜索需要输入关键词", true);
    return;
  }
  const enrich = $("#search-enrich").checked;
  const container = $("#search-results");
  const token = ++state.searchToken;
  clear(container);
  container.className = "task-list";
  const card = el("article", { className: "task-card" });
  const copy = el("div", {}, el("span", { className: "status-badge running", text: "远程搜索" }));
  const progress = progressBar(5, "task-progress");
  const message = el("p", { text: "正在提交搜索…" });
  copy.append(progress, message);
  card.append(copy);
  container.append(card);
  $("#search-count").textContent = "";
  try {
    const task = await api("/api/search", {
      method: "POST",
      body: { query, enrich, limit: enrich ? 12 : 30 },
    });
    await waitForSearchTask(task.id, token);
  } catch (error) {
    if (token !== state.searchToken) return;
    renderMovies(container, [], error.message);
    toast(error.message, true);
  }
}

async function waitForSearchTask(taskId, token) {
  const container = $("#search-results");
  while (token === state.searchToken) {
    const task = await api(`/api/tasks/${encodeURIComponent(taskId)}`);
    const card = container.querySelector(".task-card");
    if (card) {
      card.querySelector(".status-badge").textContent = taskStateLabels[task.state] || task.state;
      card.querySelector(".task-progress i").style.width = `${Math.max(5, Number(task.progress) || 0)}%`;
      card.querySelector("p").textContent = `${task.message || "处理中"} ${task.progress || 0}%`;
    }
    if (task.state === "succeeded") {
      const movies = task.result?.movies || [];
      $("#search-count").textContent = `${movies.length} 个远程结果`;
      renderMovies(container, movies, "AVFan 没有返回匹配结果。");
      if (task.result?.warnings?.length) {
        toast(`搜索完成，但有 ${task.result.warnings.length} 条详情加载失败`, false);
      } else {
        toast(`远程搜索完成，共 ${movies.length} 条`);
      }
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

async function loadDeliveries() {
  const table = $("#delivery-table");
  table.replaceChildren(el("tr", {}, el("td", { className: "empty-cell", colSpan: 7, text: "正在读取…" })));
  try {
    const data = await api("/api/deliveries?limit=200");
    clear(table);
    if (!data.deliveries?.length) {
      table.append(el("tr", {}, el("td", { className: "empty-cell", colSpan: 7, text: "还没有投递记录。" })));
      return;
    }
    for (const job of data.deliveries) table.append(createDeliveryRow(job));
  } catch (error) {
    table.replaceChildren(el("tr", {}, el("td", { className: "empty-cell", colSpan: 7, text: error.message })));
  }
}

function createDeliveryRow(job) {
  const targetLabel = job.target_id === "qbittorrent" ? "qBittorrent" : "CloudDrive2";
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
  }));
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
    }));
    actions.append(retry);
  }
  return el(
    "tr",
    {},
    el("td", {}, el("strong", { text: job.movie_code || "NO CODE" }), el("small", { text: job.movie_title || "" })),
    el("td", {}, el("span", { className: "tag", text: targetLabel })),
    el("td", {}, el("span", { text: String(job.asset_type || "").toUpperCase() }), el("small", { text: job.name || "" })),
    el("td", {}, status),
    el("td", {}, el("span", { className: "path", text: job.save_path || "—" })),
    el("td", {}, el("span", { text: formatTime(job.updated_at) })),
    el("td", {}, actions),
  );
}

async function loadTasks() {
  const container = $("#task-list");
  showLoading(container, "正在读取任务…");
  try {
    const data = await api("/api/tasks?limit=60");
    renderTaskList(container, data.tasks || [], false);
    const running = (data.tasks || []).filter((task) => task.state === "running").length;
    if (state.lastRunning > 0 && running === 0 && state.view === "dashboard") await loadDashboard();
    state.lastRunning = running;
  } catch (error) {
    container.className = "task-list";
    clear(container);
    container.append(emptyState(error.message));
  }
}

async function loadAutomation() {
  const [imports, subscriptions, recommendations, emby, pushRules, scrape, unscraped, archiveRules, archiveRuns] = await Promise.allSettled([
    api("/api/imports?limit=12"),
    api("/api/subscriptions"),
    api("/api/recommendations?limit=12"),
    api("/api/emby/stats"),
    api("/api/push-rules"),
    api("/api/stats/scrape"),
    api("/api/movies/unscraped?limit=12"),
    api("/api/archive/rules"),
    api("/api/archive/runs?limit=8"),
  ]);
  renderImports(imports.status === "fulfilled" ? imports.value.imports || [] : [], imports.reason);
  renderSubscriptions(subscriptions.status === "fulfilled" ? subscriptions.value.subscriptions || [] : [], subscriptions.reason);
  renderRecommendations(recommendations.status === "fulfilled" ? recommendations.value.recommendations || [] : [], recommendations.reason);
  renderEmbyStats(emby.status === "fulfilled" ? emby.value : null, emby.reason);
  renderPushRules(pushRules.status === "fulfilled" ? pushRules.value.rules || [] : [], pushRules.reason);
  renderArchiveRules(
    archiveRules.status === "fulfilled" ? archiveRules.value.rules || [] : [], archiveRules.reason,
  );
  renderArchiveRuns(
    archiveRuns.status === "fulfilled" ? archiveRuns.value.runs || [] : [], archiveRuns.reason,
  );
  renderScrapeStats(
    scrape.status === "fulfilled" ? scrape.value : null,
    unscraped.status === "fulfilled" ? unscraped.value.movies || [] : [],
    scrape.reason || unscraped.reason,
  );
}

function renderArchiveRules(items, error) {
  const container = $("#archive-rule-list");
  clear(container);
  container.className = "compact-list";
  if (error) return container.append(emptyState(error.message));
  if (!items.length) return container.append(emptyState("还没有解压规则。填写监控目录和输出目录即可创建。"));
  for (const rule of items) {
    const edit = el("button", { className: "text-button", type: "button", text: "编辑" });
    edit.addEventListener("click", () => editArchiveRule(rule));
    const remove = el("button", { className: "text-button", type: "button", text: "删除" });
    remove.addEventListener("click", () => withBusy(remove, async () => {
      await api(`/api/archive/rules/${encodeURIComponent(rule.id)}`, { method: "DELETE" });
      if (state.editingArchiveRuleId === rule.id) resetArchiveRuleForm();
      toast("解压规则已删除");
      await loadAutomation();
    }));
    container.append(el(
      "div",
      { className: "compact-item" },
      el("span", { className: `status-badge ${rule.enabled ? "succeeded" : "failed"}`, text: rule.enabled ? "启用" : "停用" }),
      el("span", {}, el("b", { text: rule.name || rule.id }),
        el("small", { text: `${rule.watch_path} → ${rule.output_path}` })),
      el("span", { className: "toolbar-actions" },
        el("small", { text: `等待 ${rule.min_age_seconds}s` }), edit, remove),
    ));
  }
}

function renderArchiveRuns(items, error) {
  const container = $("#archive-run-list");
  clear(container);
  container.className = "compact-list";
  if (error) return container.append(emptyState(error.message));
  if (!items.length) return;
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

function renderImports(items, error) {
  const container = $("#import-list");
  clear(container);
  container.className = "compact-list";
  if (error) return container.append(emptyState(error.message));
  if (!items.length) return container.append(emptyState("还没有导入记录。"));
  for (const job of items) {
    const stats = job.stats || {};
    container.append(el(
      "div",
      { className: "compact-item" },
      el("span", { className: `status-badge ${job.status === "completed" ? "succeeded" : job.status === "failed" ? "failed" : "running"}`, text: job.status }),
      el("span", {},
        el("b", { text: job.file_name || job.id }),
        el("small", { text: `行 ${Number(stats.rows_total || 0).toLocaleString("zh-CN")} · 资源新增 ${Number(stats.resources_created || 0).toLocaleString("zh-CN")} · 跳过 ${Number(stats.resources_skipped || 0).toLocaleString("zh-CN")} · 影片新增 ${Number(stats.movies_created || 0).toLocaleString("zh-CN")}` }),
      ),
      el("small", { text: formatTime(job.finished_at || job.started_at) }),
    ));
  }
}

function renderSubscriptions(items, error) {
  const container = $("#subscription-list");
  clear(container);
  container.className = "compact-list";
  if (error) return container.append(emptyState(error.message));
  if (!items.length) return container.append(emptyState("还没有订阅。创建一个榜单或搜索订阅后，系统会按间隔检查。"));
  for (const item of items) {
    const run = el("button", { className: "text-button", type: "button", text: "立即运行" });
    run.addEventListener("click", () => withBusy(run, async () => {
      const task = await api(`/api/subscriptions/${encodeURIComponent(item.id)}/run`, { method: "POST", body: {} });
      toast("订阅检查已启动");
      await navigate("tasks");
      highlightTask(task.id);
    }));
    const remove = el("button", { className: "text-button", type: "button", text: "删除" });
    remove.addEventListener("click", () => withBusy(remove, async () => {
      await api(`/api/subscriptions/${encodeURIComponent(item.id)}`, { method: "DELETE" });
      toast("订阅已删除");
      await loadAutomation();
    }));
    container.append(el(
      "div",
      { className: "compact-item" },
      el("span", { className: `status-badge ${item.enabled ? "succeeded" : "failed"}`, text: item.state }),
      el("span", {},
        el("b", { text: item.name }),
        el("small", { text: `${item.kind} · ${item.query || "默认"} · 每 ${item.interval_minutes} 分钟 · 下次 ${formatTime(item.next_run_at)}` }),
      ),
      el("span", { className: "toolbar-actions" }, run, remove),
    ));
  }
}

function renderRecommendations(items, error) {
  const container = $("#recommendation-list");
  clear(container);
  container.className = "compact-list";
  if (error) return container.append(emptyState(error.message));
  if (!items.length) return container.append(emptyState("浏览或搜索几部影片后，这里会出现推荐。"));
  for (const item of items) {
    const movie = item.movie || {};
    const button = el("button", { className: "compact-item compact-button", type: "button" },
      el("span", { className: "status-badge succeeded", text: `★ ${Number(item.score || 0).toFixed(0)}` }),
      el("span", {}, el("b", { text: `${movie.normalized_code || "NO CODE"} · ${movie.title || ""}` }),
        el("small", { text: (item.reasons || []).join(" · ") })),
      el("small", { text: movie.maker || movie.release_date || "" }),
    );
    button.addEventListener("click", () => openMovie(movie.id));
    container.append(button);
  }
}

function renderEmbyStats(stats, error) {
  const container = $("#emby-stats");
  clear(container);
  container.className = "stat-grid";
  if (error || !stats) return container.append(emptyState(error?.message || "Emby 状态不可用"));
  for (const [label, value, note] of [
    ["条目", stats.items, "Emby 影片"],
    ["已关联", stats.linked_movies, "本地影片"],
    ["覆盖率", `${Number(stats.coverage_percent || 0).toFixed(1)}%`, "库同步"],
    ["缺失", stats.movies_without_emby, "本地无 Emby"],
  ]) {
    container.append(el("article", { className: "stat-card" },
      el("span", { text: label }), el("strong", { text: String(value ?? "—") }), el("small", { text: note })));
  }
}

function renderPushRules(items, error) {
  const container = $("#push-rule-list");
  clear(container);
  container.className = "compact-list";
  if (error) return container.append(emptyState(error.message));
  if (!items.length) return container.append(emptyState("还没有推送规则。在上方填写番号前缀即可创建第一条。"));
  for (const rule of items) {
    const conditions = Object.entries(rule.conditions || {})
      .filter(([, value]) => value !== null && value !== "" && (!Array.isArray(value) || value.length))
      .map(([key, value]) => `${key}=${Array.isArray(value) ? value.join("/") : value}`)
      .join(" · ");
    const edit = el("button", { className: "text-button", type: "button", text: "编辑" });
    edit.addEventListener("click", () => editPushRule(rule));
    const remove = el("button", { className: "text-button", type: "button", text: "删除" });
    remove.addEventListener("click", () => withBusy(remove, async () => {
      await api(`/api/push-rules/${encodeURIComponent(rule.id)}`, { method: "DELETE" });
      if (state.editingPushRuleId === rule.id) resetPushRuleForm();
      toast("推送规则已删除");
      await loadAutomation();
    }));
    container.append(el(
      "div",
      { className: "compact-item" },
      el("span", { className: `status-badge ${rule.enabled ? "succeeded" : "failed"}`, text: rule.auto_apply ? "AUTO" : "MANUAL" }),
      el("span", {}, el("b", { text: `${rule.name} → ${rule.target}` }), el("small", { text: conditions || "无额外条件" })),
      el("span", { className: "toolbar-actions" },
        el("small", { text: `优先级 ${rule.priority}` }), edit, remove),
    ));
  }
}

function renderScrapeStats(stats, movies, error) {
  const container = $("#scrape-stats");
  clear(container);
  container.className = "stat-grid";
  if (error || !stats) {
    container.append(emptyState(error?.message || "刮削统计不可用"));
    return;
  }
  for (const [label, value, note] of [
    ["影片", stats.movies, "本地片库"],
    ["未刮削", stats.unscraped, "缺封面/简介/女优/片商"],
    ["完整率", `${Number(stats.scrape_complete_ratio || 0).toFixed(1)}%`, "四项完整"],
    ["缺封面", stats.missing_cover, "本地封面"],
    ["缺简介", stats.missing_description, "AVBase 资料"],
    ["缺女优", stats.missing_performers, "演职员"],
    ["缺片商", stats.missing_maker, "制作信息"],
  ]) {
    container.append(el("article", { className: "stat-card" },
      el("span", { text: label }), el("strong", { text: String(value ?? "—") }), el("small", { text: note })));
  }
  const list = $("#unscraped-list");
  clear(list);
  list.className = "compact-list";
  if (!movies.length) {
    list.append(emptyState("当前没有待补全的影片。"));
    return;
  }
  for (const movie of movies) {
    const button = el("button", { className: "compact-item compact-button", type: "button" },
      el("span", { className: "status-badge failed", text: "待补全" }),
      el("span", {}, el("b", { text: movie.normalized_code || "NO CODE" }),
        el("small", { text: movie.title || "未命名影片" })),
      el("small", { text: [movie.cover_url ? "" : "无封面", movie.description ? "" : "无简介",
        (movie.performers || []).length ? "" : "无女优", movie.maker ? "" : "无片商"].filter(Boolean).join(" · ") }),
    );
    button.addEventListener("click", () => openMovie(movie.id));
    list.append(button);
  }
}

function editPushRule(rule) {
  state.editingPushRuleId = rule.id;
  // Keep the full conditions/save_path so unrelated fields survive an edit.
  state.editingPushRule = {
    conditions: rule.conditions ? JSON.parse(JSON.stringify(rule.conditions)) : {},
    save_path: rule.save_path || "",
  };
  $("#push-rule-name").value = rule.name || "";
  $("#push-rule-target").value = String(rule.target || "qbittorrent").toLowerCase().includes("cloud") ? "clouddrive2" : "qbittorrent";
  $("#push-rule-prefix").value = (rule.conditions?.code_prefixes || []).join(",");
  $("#push-rule-sources").value = (rule.conditions?.sources || []).join(",");
  $("#push-rule-priority").value = rule.priority ?? 100;
  $("#push-rule-enabled").checked = Boolean(rule.enabled);
  $("#push-rule-auto").checked = Boolean(rule.auto_apply);
  $("#push-rule-notify").checked = Boolean(rule.notify_telegram);
  $("#push-rule-save").textContent = "保存规则";
  $("#push-rule-cancel").hidden = false;
  $("#push-rule-name").focus();
}

function resetPushRuleForm() {
  state.editingPushRuleId = "";
  state.editingPushRule = null;
  $("#push-rule-name").value = "";
  $("#push-rule-target").value = "qbittorrent";
  $("#push-rule-prefix").value = "";
  $("#push-rule-sources").value = "";
  $("#push-rule-priority").value = "100";
  $("#push-rule-enabled").checked = true;
  $("#push-rule-auto").checked = true;
  $("#push-rule-notify").checked = false;
  $("#push-rule-save").textContent = "创建规则";
  $("#push-rule-cancel").hidden = true;
}

function csvValues(value) {
  return String(value || "").split(",").map((item) => item.trim()).filter(Boolean);
}

function editArchiveRule(rule) {
  state.editingArchiveRuleId = rule.id;
  $("#archive-rule-name").value = rule.name || "";
  $("#archive-rule-watch").value = rule.watch_path || "";
  $("#archive-rule-output").value = rule.output_path || "";
  $("#archive-rule-min-age").value = rule.min_age_seconds ?? 120;
  $("#archive-rule-delete").checked = Boolean(rule.delete_after_ok);
  $("#archive-rule-enabled").checked = Boolean(rule.enabled);
  $("#archive-rule-save").textContent = "保存规则";
  $("#archive-rule-cancel").hidden = false;
  $("#archive-rule-name").focus();
}

function resetArchiveRuleForm() {
  state.editingArchiveRuleId = "";
  $("#archive-rule-name").value = "";
  $("#archive-rule-watch").value = "";
  $("#archive-rule-output").value = "";
  $("#archive-rule-min-age").value = "120";
  $("#archive-rule-delete").checked = false;
  $("#archive-rule-enabled").checked = true;
  $("#archive-rule-save").textContent = "创建规则";
  $("#archive-rule-cancel").hidden = true;
}

async function saveArchiveRuleFromForm(button) {
  const watch = $("#archive-rule-watch").value.trim();
  const output = $("#archive-rule-output").value.trim();
  if (!watch) throw new Error("请填写监控目录");
  if (!output) throw new Error("请填写输出目录");
  const item = {
    name: $("#archive-rule-name").value.trim() || watch.split("/").filter(Boolean).pop() || "archive",
    watch_path: watch,
    output_path: output,
    enabled: $("#archive-rule-enabled").checked,
    min_age_seconds: Number($("#archive-rule-min-age").value) || 0,
    delete_after_ok: $("#archive-rule-delete").checked,
  };
  const editing = state.editingArchiveRuleId;
  const path = editing ? `/api/archive/rules/${encodeURIComponent(editing)}` : "/api/archive/rules";
  const method = editing ? "PUT" : "POST";
  await withBusy(button, async () => {
    await api(path, { method, body: item });
    resetArchiveRuleForm();
    toast(editing ? "解压规则已更新" : "解压规则已创建");
    await loadAutomation();
  });
}

async function savePushRuleFromForm(button) {
  const name = $("#push-rule-name").value.trim();
  const prefixes = csvValues($("#push-rule-prefix").value);
  const sources = csvValues($("#push-rule-sources").value);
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
    enabled: $("#push-rule-enabled").checked,
    priority: Number($("#push-rule-priority").value) || 100,
    conditions,
    target: $("#push-rule-target").value,
    save_path: state.editingPushRuleId ? (state.editingPushRule?.save_path || "") : "",
    auto_apply: $("#push-rule-auto").checked,
    notify_telegram: $("#push-rule-notify").checked,
  };
  if (!item.save_path) delete item.save_path;
  const editing = state.editingPushRuleId;
  const path = editing ? `/api/push-rules/${encodeURIComponent(editing)}` : "/api/push-rules";
  const method = editing ? "PUT" : "POST";
  await withBusy(button, async () => {
    await api(path, { method, body: item });
    resetPushRuleForm();
    toast(editing ? "推送规则已更新" : "推送规则已创建");
    await loadAutomation();
  });
}

async function uploadMomo(button) {
  const file = $("#momo-file").files?.[0];
  if (!file) throw new Error("请选择 MOMO CSV 文件");
  const data = new FormData();
  data.append("file", file);
  if ($("#momo-dry-run").checked) data.append("dry_run", "1");
  $("#momo-upload-status").textContent = "正在上传，大文件可能需要几十秒…";
  let result;
  try {
    result = await apiForm("/api/imports/upload", data);
  } catch (error) {
    // Without this the status line stays on "正在上传…" forever.
    $("#momo-upload-status").textContent = `上传失败：${error.message}`;
    throw error;
  }
  $("#momo-upload-status").textContent = "导入任务已启动，可在任务中心查看进度。";
  toast("MOMO 导入已启动");
  await navigate("tasks");
  highlightTask(result.operation?.id);
}

async function createSubscription(button) {
  const name = $("#subscription-name").value.trim();
  if (!name) throw new Error("请填写订阅名称");
  const prefixes = $("#subscription-prefix").value.split(",").map((item) => item.trim()).filter(Boolean);
  const item = {
    name,
    enabled: true,
    kind: $("#subscription-kind").value,
    query: $("#subscription-query").value.trim(),
    conditions: prefixes.length ? { code_prefixes: prefixes } : {},
    interval_minutes: 60,
    initial_mode: "watch",
    max_pages: 1,
    auto_push: $("#subscription-auto-push").checked,
    notify_telegram: $("#subscription-auto-push").checked,
  };
  await api("/api/subscriptions", { method: "POST", body: item });
  toast("订阅已创建");
  $("#subscription-name").value = "";
  $("#subscription-query").value = "";
  $("#subscription-prefix").value = "";
  await loadAutomation();
}

function renderTaskList(container, tasks, compact) {
  if (!container) return;
  clear(container);
  container.className = compact ? "compact-list" : "task-list";
  if (!tasks.length) {
    container.append(emptyState(compact ? "暂无任务。" : "还没有任务。榜单同步或采集启动后会显示在这里。"));
    return;
  }
  for (const task of tasks) {
    if (compact) {
      container.append(createCompactTask(task));
    } else {
      container.append(createTaskCard(task));
    }
  }
}

function progressBar(value, className) {
  const fill = el("i");
  fill.style.width = `${Math.max(2, Number(value) || 0)}%`;
  return el("span", { className }, fill);
}

function createCompactTask(task) {
  const warningCount = Array.isArray(task.result?.warnings) ? task.result.warnings.length : 0;
  return el(
    "div",
    { className: "compact-item" },
    el("span", { className: `status-badge ${task.state}`, text: taskStateLabels[task.state] || task.state }),
    el("span", {}, el("b", { text: task.label }), el("small", { text: `${task.message || ""}${warningCount ? ` · ${warningCount} 条详情未补全` : ""}` })),
    task.state === "running"
      ? progressBar(task.progress, "progress-bar")
      : el("small", { text: formatTime(task.finished_at || task.started_at) }),
  );
}

function createTaskCard(task) {
  const card = el("article", { className: "task-card", dataset: { taskId: task.id } });
  const warningCount = Array.isArray(task.result?.warnings) ? task.result.warnings.length : 0;
  const copy = el(
    "div",
    {},
    el("span", { className: `status-badge ${task.state}`, text: taskStateLabels[task.state] || task.state }),
    el("h3", { text: task.label }),
    el("p", {
      text: `${task.message || ""}${task.state === "running" ? ` ${task.progress || 0}%` : ""}${warningCount ? ` · ${warningCount} 条详情未补全` : ""}`,
    }),
  );
  if (task.state === "running") {
    copy.append(progressBar(task.progress, "task-progress"));
  }
  if (task.error) copy.append(el("p", { className: "notice is-warn", text: taskErrorMessage(task.error, task.kind) }));
  const actions = el("div", { className: "task-actions" }, el("span", { className: "fine-print", text: formatTime(task.started_at) }));
  if (task.state === "running") {
    const cancel = el("button", { className: "button danger", type: "button", text: "取消" });
    cancel.addEventListener("click", () => withBusy(cancel, async () => {
      await api(`/api/tasks/${encodeURIComponent(task.id)}/cancel`, { method: "POST", body: {} });
      toast("已请求取消任务");
      if (state.view === "tasks") await loadTasks();
    }));
    actions.append(cancel);
  }
  card.append(copy, actions);
  return card;
}

async function loadCollect() {
  const settings = state.settings || {};
  const ready = Boolean(settings.integrated_sources_ready);
  $("#sehuatang-status").textContent = ready
    ? "Cookie 已配置，等待开始采集。"
    : "尚未配置 Cookie，请先到设置页完成。";
  const hint = $("#collect-config-hint");
  hint.className = ready ? "notice" : "notice is-warn";
  hint.textContent = ready
    ? "采集为后台任务。完成后，帖子与资源会直接出现在上方“采集结果”区，也可以继续按番号搜索。"
    : "缺少 SeHuaTang Cookie。打开“设置”填写 Cookie 后再回来采集。";
  const container = $("#collect-tasks");
  showLoading(container, "正在读取采集任务…");
  loadSehuatangForums().catch(reportError);
  loadCollectionResults();
  try {
    const data = await api("/api/tasks?limit=40");
    const tasks = (data.tasks || []).filter((task) => task.kind === "sehuatang_sync");
    renderTaskList(container, tasks, true);
    state.collectRunning = tasks.filter((task) => task.state === "running").length;
  } catch (error) {
    renderTaskList(container, [], true);
    state.collectRunning = 0;
  }
}

async function loadSehuatangForums() {
  const select = $("#sehuatang-forum");
  const data = await api("/api/sehuatang/forums");
  const previous = localStorage.getItem("sehuatang.forum_id") || data.default_forum_id || "103";
  clear(select);
  for (const forum of data.forums || []) {
    select.append(el("option", { value: forum.id, text: forum.name }));
  }
  select.value = Array.from(select.options).some((option) => option.value === previous)
    ? previous
    : (data.default_forum_id || "103");
}

async function syncSehuatang(pages, forumId, button) {
  await withBusy(button, async () => {
    const task = await api("/api/sehuatang/sync", {
      method: "POST",
      body: {
        max_pages: Number(pages) || 1,
        forum_id: String(forumId || ""),
      },
    });
    toast("SeHuaTang 采集任务已启动");
    if (state.view !== "collect") await navigate("collect");
    loadCollect();
    highlightTask(task.id);
  });
}

function highlightTask(id) {
  window.setTimeout(() => {
    const target = $(`.task-card[data-task-id="${CSS.escape(id)}"]`);
    if (target) {
      target.scrollIntoView({ behavior: "smooth", block: "center" });
      target.style.outline = "3px solid rgb(30 107 85 / 22%)";
    }
  }, 250);
}

async function loadSettings() {
  const data = await api("/api/settings/integrations");
  state.csrf = data.csrf_token || state.csrf;
  state.settings = data.settings;
  fillSettings(data.settings);
}

function fillSettings(settings) {
  if (!settings) return;
  $("#setting-avfan-url").value = settings.avfan_base_url || "";
  $("#setting-avfan-cookie").value = "";
  $("#setting-auto-sync").checked = Boolean(settings.auto_sync);
  $("#setting-sync-interval").value = settings.sync_interval_minutes || 30;
  $("#setting-sehuatang-url").value = settings.sehuatang_base_url || "";
  $("#setting-sehuatang-cookie").value = "";
  $("#setting-qb-url").value = settings.qbittorrent_url || "";
  $("#setting-qb-user").value = settings.qbittorrent_user || "";
  $("#setting-qb-pass").value = "";
  $("#setting-qb-save").value = settings.qbittorrent_save_dir || "";
  $("#setting-cd2-url").value = settings.cd2_url || "";
  $("#setting-cd2-auth").value = settings.cd2_auth_mode || "token";
  $("#setting-cd2-user").value = settings.cd2_username || "";
  $("#setting-cd2-pass").value = "";
  $("#setting-cd2-token").value = "";
  $("#setting-cd2-save").value = settings.cd2_save_dir || "";
  syncCD2AuthFields();
  setSecretState($("#avfan-secret-state"), settings.avfan_cookie_present, "登录态");
  setSecretState($("#sehuatang-secret-state"), settings.sehuatang_cookie_present, "Cookie");
  setSecretState($("#qb-secret-state"), settings.qbittorrent_password_present, "密码");
  const cd2SecretLabel = settings.cd2_auth_mode === "password" ? "密码" : "Token";
  const cd2SecretPresent = settings.cd2_auth_mode === "password"
    ? Boolean(settings.cd2_password_present)
    : Boolean(settings.cd2_token_present);
  setSecretState($("#cd2-secret-state"), cd2SecretPresent, cd2SecretLabel);
  if (settings.load_warning) toast(settings.load_warning, true);
}

function setSecretState(node, present, label) {
  if (!node) return;
  node.className = present ? "secret-state is-present" : "secret-state";
  node.textContent = present ? `${label}已加密保存` : `${label}尚未保存`;
}

function collectSettings() {
  const update = {
    avfan_base_url: $("#setting-avfan-url").value.trim(),
    sehuatang_base_url: $("#setting-sehuatang-url").value.trim(),
    qbittorrent_url: $("#setting-qb-url").value.trim(),
    qbittorrent_user: $("#setting-qb-user").value.trim(),
    qbittorrent_save_dir: $("#setting-qb-save").value.trim(),
    cd2_url: $("#setting-cd2-url").value.trim(),
    cd2_auth_mode: $("#setting-cd2-auth").value,
    cd2_save_dir: $("#setting-cd2-save").value.trim(),
    auto_sync: $("#setting-auto-sync").checked,
    sync_interval_minutes: Number($("#setting-sync-interval").value) || 30,
  };
  const cookie = $("#setting-sehuatang-cookie").value.trim();
  const qbPassword = $("#setting-qb-pass").value;
  if (cookie) update.sehuatang_cookie = cookie;
  if (qbPassword) update.qbittorrent_password = qbPassword;
  const cd2User = $("#setting-cd2-user").value.trim();
  if (cd2User) update.cd2_username = cd2User;
  const cd2Password = $("#setting-cd2-pass").value;
  if (cd2Password) update.cd2_password = cd2Password;
  const cd2Token = $("#setting-cd2-token").value.trim();
  if (cd2Token) update.cd2_token = cd2Token;
  return update;
}

function syncCD2AuthFields() {
  const passwordMode = $("#setting-cd2-auth").value === "password";
  const passwordFields = $("#cd2-password-fields");
  if (passwordFields) passwordFields.hidden = !passwordMode;
  const tokenField = $("#cd2-token-field");
  if (tokenField) tokenField.hidden = passwordMode;
}

async function saveSettings(silent = false, button = null) {
  const operation = async () => {
    const data = await api("/api/settings/integrations", {
      method: "PUT",
      body: collectSettings(),
    });
    state.settings = data.settings;
    state.csrf = data.csrf_token || state.csrf;
    fillSettings(data.settings);
    if (!silent) toast("设置已加密保存");
    return data.settings;
  };
  return button ? withBusy(button, operation) : operation();
}

async function loginAVFan(button) {
  await withBusy(button, async () => {
    const cookie = $("#setting-avfan-cookie").value.trim();
    if (!cookie) throw new Error("请先粘贴 AVFan 登录 Cookie");
    const data = await api("/api/settings/integrations/avfan/login", {
      method: "POST",
      body: { cookie },
    });
    state.settings = data.settings;
    state.csrf = data.csrf_token || state.csrf;
    fillSettings(data.settings);
    toast("AVFan 登录态验证成功并已加密保存");
  });
}

async function testIntegration(target, button) {
  await withBusy(button, async () => {
    await saveSettings(true);
    const result = await api("/api/settings/integrations/test", {
      method: "POST",
      body: { target },
    });
    toast(`${target === "cd2" ? "CloudDrive2" : "qBittorrent"} 连接正常 · ${result.latency_ms ?? 0} ms`);
  });
}

const loaders = {
  dashboard: loadDashboard,
  rankings: loadRankings,
  search: loadSearch,
  collect: loadCollect,
  deliveries: loadDeliveries,
  automation: loadAutomation,
  tasks: loadTasks,
  settings: loadSettings,
};

async function navigate(view, updateHash = true) {
  if (!loaders[view]) view = "dashboard";
  state.view = view;
  for (const tab of $all(".tab")) tab.classList.toggle("is-active", tab.dataset.view === view);
  for (const section of $all(".view")) section.classList.toggle("is-active", section.id === `view-${view}`);
  if (updateHash) history.replaceState(null, "", `#${view}`);
  const titles = {
    dashboard: "总览",
    rankings: "AVFan 榜单",
    search: "搜索",
    collect: "SeHuaTang 采集",
    deliveries: "投递记录",
    automation: "自动化",
    tasks: "任务中心",
    settings: "设置",
  };
  document.title = `${titles[view]} · SECAR`;
  try {
    await loaders[view]();
  } catch (error) {
    toast(error.message, true);
  }
  window.scrollTo({ top: 0, behavior: "smooth" });
}

function bindEvents() {
  for (const tab of $all(".tab")) {
    tab.addEventListener("click", () => navigate(tab.dataset.view));
  }
  document.addEventListener("click", (event) => {
    const go = event.target.closest("[data-go]");
    if (go) navigate(go.dataset.go);
  });
  $("#global-refresh").addEventListener("click", async () => {
    await checkHealth();
    try {
      await loaders[state.view]();
      toast("当前页面已刷新");
    } catch (error) {
      toast(error.message, true);
    }
  });
  $("#quick-sync").addEventListener("click", () => syncRanking("all", 1, true, $("#quick-sync")));
  $("#quick-sehuatang").addEventListener("click", () => {
    if (!state.settings?.integrated_sources_ready) return navigate("settings");
    syncSehuatang(1, localStorage.getItem("sehuatang.forum_id") || "", $("#quick-sehuatang"));
  });
  $("#momo-upload-form").addEventListener("submit", (event) => {
    event.preventDefault();
    withBusy($("#momo-upload"), () => uploadMomo()).catch(reportError);
  });
  $("#subscription-form").addEventListener("submit", (event) => {
    event.preventDefault();
    withBusy($("#subscription-create"), () => createSubscription()).catch(reportError);
  });
  $("#push-rule-form").addEventListener("submit", (event) => {
    event.preventDefault();
    savePushRuleFromForm($("#push-rule-save")).catch(reportError);
  });
  $("#push-rule-cancel").addEventListener("click", resetPushRuleForm);
  $("#archive-rule-form").addEventListener("submit", (event) => {
    event.preventDefault();
    saveArchiveRuleFromForm($("#archive-rule-save")).catch(reportError);
  });
  $("#archive-rule-cancel").addEventListener("click", resetArchiveRuleForm);
  $("#archive-run").addEventListener("click", () => withBusy($("#archive-run"), async () => {
    const task = await api("/api/archive/extract", { method: "POST", body: {} });
    toast("解压任务已启动");
    await navigate("tasks");
    highlightTask(task.id);
  }));
  $("#emby-sync").addEventListener("click", () => withBusy($("#emby-sync"), async () => {
    const task = await api("/api/emby/sync", { method: "POST", body: {} });
    toast("Emby 同步已启动");
    await navigate("tasks");
    highlightTask(task.id);
  }));

  for (const button of $all(".kind-pill")) {
    button.addEventListener("click", async () => {
      state.rankingKind = button.dataset.kind;
      for (const item of $all(".kind-pill")) item.classList.toggle("is-active", item === button);
      await loadRankings();
    });
  }
  $("#sync-ranking").addEventListener("click", () => syncRanking(
    state.rankingKind,
    $("#ranking-pages").value,
    $("#ranking-enrich").checked,
    $("#sync-ranking"),
  ));
  $("#ranking-pages").addEventListener("change", () => {
    if (state.view === "rankings") loadRankings();
  });

  const searchMode = $("#search-mode");
  searchMode.addEventListener("change", () => {
    $("#enrich-wrap").hidden = searchMode.value !== "remote";
  });
  $("#search-form").addEventListener("submit", (event) => {
    event.preventDefault();
    runSearch();
  });

  $("#sync-sehuatang").addEventListener("click", () => syncSehuatang(
    $("#sehuatang-pages").value,
    $("#sehuatang-forum").value,
    $("#sync-sehuatang"),
  ));
  $("#refresh-collect-results").addEventListener("click", () => withBusy(
    $("#refresh-collect-results"),
    () => loadCollectionResults(),
  ).catch(reportError));
  $("#sehuatang-forum").addEventListener("change", (event) => {
    localStorage.setItem("sehuatang.forum_id", event.target.value);
  });
  $("#refresh-deliveries").addEventListener("click", () => loadDeliveries());
  $("#refresh-tasks").addEventListener("click", () => loadTasks());

  $("#settings-form").addEventListener("submit", (event) => {
    event.preventDefault();
    saveSettings(false, $("#save-settings")).catch(reportError);
  });
  for (const button of $all("[data-test-integration]")) {
    button.addEventListener("click", () => testIntegration(
      button.dataset.testIntegration,
      button,
    ).catch(reportError));
  }
  $("#login-avfan").addEventListener("click", () => loginAVFan($("#login-avfan"))
    .catch(reportError));
  $("#setting-cd2-auth").addEventListener("change", syncCD2AuthFields);

  $("#dialog-close").addEventListener("click", closeMovie);
  $("#movie-dialog").addEventListener("click", (event) => {
    if (event.target.id === "movie-dialog") closeMovie();
  });
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && !$("#movie-dialog").hidden) closeMovie();
  });
  window.addEventListener("hashchange", () => {
    const target = location.hash.slice(1);
    if (loaders[target] && target !== state.view) navigate(target, false);
  });
}

async function pollRunningTasks() {
  if (state.taskPollBusy) return;
  state.taskPollBusy = true;
  try {
    const data = await api("/api/tasks?limit=30");
    const tasks = data.tasks || [];
    const running = tasks.filter((task) => task.state === "running");
    const collectTasks = tasks.filter((task) => task.kind === "sehuatang_sync");
    const collectRunning = collectTasks.filter((task) => task.state === "running").length;
    const collectFinished = state.collectRunning > 0 && collectRunning === 0;
    if (state.view === "dashboard") {
      renderTaskList($("#dashboard-tasks"), tasks.slice(0, 6), true);
    } else if (state.view === "collect") {
      renderTaskList($("#collect-tasks"), collectTasks, true);
    } else if (state.view === "tasks" && running.length) {
      renderTaskList($("#task-list"), tasks, false);
    }
    if (collectFinished) loadCollectionResults();
    state.collectRunning = collectRunning;
    if (state.lastRunning > 0 && running.length === 0 && state.view === "dashboard") {
      await loadDashboard();
    }
    state.lastRunning = running.length;
  } catch {
    // A transient poll failure should not interrupt the current page.
  } finally {
    state.taskPollBusy = false;
  }
}

async function boot() {
  bindEvents();
  await checkHealth();
  const initial = location.hash.slice(1);
  try {
    await loadDashboard();
  } catch (error) {
    toast(error.message, true);
  }
  await navigate(loaders[initial] ? initial : "dashboard", false);
  window.setInterval(pollRunningTasks, 5000);
  window.setInterval(checkHealth, 30000);
}

  boot().catch(reportError);
