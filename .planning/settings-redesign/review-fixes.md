# SECAR 设置页初轮验收问题与修复清单

经逐文件代码审查与 DOM/JS 一致性检查，初版改造整体结构清晰，但存在 **1 个阻断启动的 bug** 与 **5 个视觉/交互/单测缺陷**，需逐条修复后再做最终验收。

---

## 1. [阻断项 · 启动崩溃 & 锁定态失效] `web/console/app.js` 仍引用已不存在的 `#proxy-form`

- **问题定位**：
  - `web/console/index.html` 第 763 行的代理表单为：
    `<form id="settings-section-network" class="settings-card-clean" data-settings-card="proxy" ...>`
    页面中已不再有 `id="proxy-form"`。
  - `web/console/app.js` 第 4320 行 `q("#proxy-form").addEventListener("submit", ...)` 会对 `null` 调用 `addEventListener` 并抛出 `TypeError`，**直接中断 `init()` 执行**，导致 `#proxy-test`、`#proxy-reset`、弹窗关闭、图片预览、快捷键等后续所有绑定全部失效。
  - `web/console/app.js` 第 3449 行 `qAll("#proxy-form input, #proxy-form textarea, #proxy-form select, #proxy-form button")` 匹配为空，导致 `MGB_PROXY_LOCK=1` 锁定态在主控台设置页下无法禁用控件。
- **修复要求**：
  1. 将 `web/console/app.js` 中两处 `#proxy-form` 全部改为 `[data-settings-card="proxy"]`。
  2. **严格注意 `fillProxySettings()` 中的执行顺序**：
     **先**执行锁定态禁用循环（遍历 `[data-settings-card="proxy"] input, [data-settings-card="proxy"] textarea, [data-settings-card="proxy"] select, [data-settings-card="proxy"] button`，跳过 `node.id === "proxy-test"`），**再**清空并渲染 `#proxy-sources` 内的 `proxySourceRow(...)`（与 `web/settings/proxy.ts` 保持一致）。否则 `locked === false` 时该循环会把非 `custom` 模式下隐藏的 `.proxy-source-url` 输入框误改为 `disabled = false`。
  3. 在 `saveProxy()` 和 `resetProxy()` 开头增加 `if (state.proxy?.locked) return;` 防御。

---

## 2. [视觉缺陷] 代理卡片单开关 `.toggle-tile` 右侧出现空白且浅色底对比度不足

- **问题定位**：
  - `web/console/app.css` 第 747 行 `.toggle-tile` 固定为两列网格 `grid-template-columns: minmax(0, 1fr) 8.2rem;`（原仅适配 AVFan 的「开关 + 更新间隔数字框」），导致代理卡片里的「启用全局代理」和「保存前自动验证 AVFan 连通性」只有左侧一个开关时，右侧凭空留出 `8.2rem` 空白。
  - 浅色模式下 `--surface-soft`（`rgba(255,255,255,0.54)`）叠加在实白卡片 `--surface-solid`（`#FFFFFF`）上几乎看不出开关区域底色与输入框边框层次。
- **修复要求**：
  1. 在 `web/console/index.html` 中为两个仅含单开关的代理 `.toggle-tile` 加上 `is-single` 类（即 `<div class="toggle-tile is-single">`），并在 `web/console/app.css` 增加：
     ```css
     .toggle-tile.is-single,
     .toggle-tile:not(:has(.toggle-tile-number)) {
       grid-template-columns: minmax(0, 1fr);
     }
     ```
  2. 在 `web/console/app.css` 为 `.settings-card-clean .toggle-tile`、以及在 `web/settings/proxy.css` 为 `.toggle-tile` 设置柔和微灰底色：
     `background: color-mix(in srgb, var(--muted) 6%, var(--surface-solid));`
  3. 将 `.settings-card-clean input:not([type="checkbox"]), .settings-card-clean select, .settings-card-clean textarea`（以及 `web/settings/proxy.css` 中对应输入控件）的默认背景/边框提升清晰度（例如 `background: var(--surface-solid); border-color: var(--line-strong);` 或合适浅灰微底+清晰边框），确保浅色和深色模式下都像参考图那样轮廓分明。

---

## 3. [视觉对齐缺陷] 设置页页头 `#view-settings .page-heading` 未与 900px 卡片流左对齐

- **问题定位**：`.shell` 最宽 `1460px`，而 `.settings-jumpbar` 与 `.settings-stack` 居中且 `max-width: 900px`，大屏下标题「设置」会偏移在最左侧，与下方居中卡片流不对齐。
- **修复要求**：在 `web/console/app.css` 中增加：
  ```css
  #view-settings .page-heading {
    max-width: 900px;
    margin-inline: auto;
  }
  ```

---

## 4. [交互隐患] 折叠 `<details id="proxy-advanced">` 内含原生 `required` 输入框会静默拦截保存

- **问题定位**：`web/console/app.js` 第 3492 行和 `web/settings/proxy.ts` 第 111 行对 `custom` 分源设置了 `url.required = custom`。当用户某分源选择「单独代理」却留空地址、随后折叠「高级选项」并点击「保存配置」时，浏览器的原生 `required` 校验因元素处于折叠不可聚焦容器内，会静默阻止表单 `submit` 而不给出任何 UI 报错。
- **修复要求**：
  1. 移除 `web/console/app.js` 与 `web/settings/proxy.ts` 中的 `url.required = custom;`。
  2. 在 `saveProxy()`（以及 `web/settings/proxy.ts` 的 `submit` 回调）中，提交前校验每个 `mode === "custom"` 的分源：若其自定义 URL 为空，则自动展开 `#proxy-advanced`（`details.open = true`），聚焦对应 URL 输入框，并在卡片反馈条（`#proxy-notice` / `#notice`）显示清晰中文提示（例如：`请为「${label}」填写单独代理地址，或切换回跟随全局 / 直连。`），同时中止本次提交。

---

## 5. [交互细节] `saveAVFanCard` 缺少成功 `toast` 且登录态校验失败时会清空刚粘贴的 Cookie

- **问题定位**：`web/console/app.js` 第 3298–3321 行：
  - 不带 Cookie 保存 AVFan 设置时仅更新了 `#avfan-feedback`，未弹出右上/底部 `toast` 提示。
  - 带 Cookie 保存时先执行 `saveIntegrationPatch(...)` 会调用 `fillSettings(data.settings)` 清空 `#setting-avfan-cookie`；若随后 `POST /api/settings/integrations/avfan/login` 失败（如 Cookie 不完整/已过期），用户刚粘贴的 Cookie 会丢失，必须重新粘贴。
- **修复要求**：
  1. 不带 Cookie 保存成功时调用 `toast("AVFan 配置已保存")`。
  2. 带 Cookie 验证并保存成功时调用 `toast("AVFan 配置与登录态已保存")`。
  3. 若 `/api/settings/integrations/avfan/login` 失败，将先前捕获的 `cookie` 恢复回 `q("#setting-avfan-cookie").value`，并在 `#avfan-feedback` 展示清晰错误（如 ``AVFan 基础配置已保存，但登录态验证失败：${error?.message || "请检查 Cookie 是否完整"}``），再重新抛出异常以走 `reportError`。

---

## 6. [单测缺陷] 修复 `web/console_test.go` 的 map 遍历 bug 并补强选择器完整性断言

- **问题定位**：
  - `web/console_test.go` 第 503 行写成了 `for label := range map[string]string{...}`，在 Go 中单变量 `range map` 拿到的是 **key**（如 `"avfan"`）而非中文 value（如 `avfan: "AVFan（榜单与影片）"`），导致 10 个分源中文标签的断言实际并未生效。
- **修复要求**：
  1. 修复为 `for _, label := range ...` 校验全部 10 个中文标签，并对 `settings/proxy.ts` 同样校验这 10 个中文标签。
  2. 在 `TestConsoleSettingsScriptKeepsPerCardSaves` 中补充断言：`console/app.js` 不得再包含 `#proxy-form`，必须使用 `[data-settings-card="proxy"]`，且不再设置会导致折叠拦截的 `url.required = custom`。
  3. 确保 `web/console/index.html` 与 `web/console/app.js` 中所有 `q("#...")` ID 选择器一一对应存在。
  4. **不要执行 `git commit` 或 `git push`**。
