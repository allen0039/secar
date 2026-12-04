# SECAR 设置页极简风格重构改造方案

## 1. 改造目标与核心原则

将 SECAR 管理台的**设置页（`#view-settings`）**以及**独立代理页（`/settings/proxy`）**重构为「单栏纵向卡片流 + 简洁主配置 + 折叠高级选项 + 每卡独立保存与测试 + 清晰状态胶囊与说明框」的极简风格。

参考视觉对比：
- **改造前复杂界面**：`.planning/settings-redesign/current-before.jpg`
- **改造目标风格**：`.planning/settings-redesign/reference-style.jpg`

### 必须遵守的硬性约束
1. **只改前端，不破坏后端 API 契约**：所有既有 `/api/settings/integrations*` 和 `/api/settings/proxy*` 接口保持完全兼容。
2. **保留双主题体系**：保留 `web/console/theme.js` 的「跟随系统 / 浅色 / 深色」机制，在浅色与深色模式下均呈现清爽、高对比度、低噪声的卡片视觉。
3. **零构建链与严守 CSP**：前端由 Go `web/embed.go` 直接内嵌，使用原生 HTML/CSS/ES Module JS。**禁止引入前端构建工具，禁止在 HTML 或 JS 中写任何内联 `style="..."` 或内联 `<script>` / `onclick` 等内联事件处理器**（遵循 `internal/api/router.go` 的 `Content-Security-Policy`）。
4. **禁止提交代码**：**不要执行 `git commit` 或 `git push`**，修改保留在工作区以便验收。

---

## 2. 涉及文件清单

1. `web/console/index.html` — 重构 `#view-settings` 区域 HTML 结构并按需补充 SVG 图标 symbol
2. `web/console/app.css` — 重写设置页单栏卡片、状态胶囊、操作栏、提示框、折叠高级区样式（兼顾浅色/深色主题与移动端响应式）
3. `web/console/app.js` — 重构设置页加载、单卡独立保存、AVFan 登录态联动、代理主/高级区状态同步、全部 10 个分源中文标签与事件绑定
4. `web/settings/proxy.html`、`web/settings/proxy.ts`、`web/settings/proxy.css` — 同步简化独立代理页，保持与主控台代理卡片一致的极简风格与折叠高级区
5. `web/console_test.go` — 补充新设置页结构与关键交互回归测试（如 `TestConsoleSettingsUsesSimplifiedSingleColumnCards`），并保证所有既有单测持续通过

---

## 3. 页面整体布局与统一卡片规范

### 3.1 页面骨架
- **单栏居中容器**：`.settings-stack`，`max-width: 900px; margin: 0 auto; display: grid; gap: 1.15rem;`
- **精简页头**：
  - 标题：`设置`
  - 副文案：`各项配置独立保存，修改后立即生效，无需重启；敏感凭据加密存储且不会回显。`
  - **移除页头右上角突兀的「独立代理页 ↗」按钮**（`/settings/proxy` 路由仍保留，仅在代理卡片高级选项底部放置低调文字链接）。
- **轻量快捷定位条（替代原先隐藏内容的 3 个 Tab）**：
  - 所有 6 张卡片**默认全部纵向平铺展示**，移除会隐藏其它卡片的 `#settings-tabs` 切换机制。
  - 顶部保留一行轻量锚点胶囊（`数据源`、`下载器`、`网络代理`、`外观`），点击后平滑滚动（`scrollIntoView({ behavior: "smooth", block: "start" })`）到对应分组首卡。
  - 进入设置页时（`loadSettings()`）使用 `Promise.allSettled` **并行请求** `/api/settings/integrations` 与 `/api/settings/proxy`，确保所有卡片与状态徽章一次性就绪，单接口失败不阻塞其余卡片。
  - **兼容既有调用**：若代码或入口调用 `openView("settings", { settingsTab })`（`"sources"` / `"downloaders"` / `"network"`），自动映射到对应卡片锚点并滚动定位。

### 3.2 统一卡片四层结构（对标 `reference-style.jpg`）
每张设置卡片（`.settings-card-clean`）统一采用更干净、实底、低噪声的层次：浅色模式下纯白底 `#FFFFFF`（或接近实白）+ 1px 清晰边框 + 极轻阴影；深色模式下实感深蓝灰底 + 清晰边框，去掉设置页内过多半透明叠层与嵌套边框。

1. **头部行（Header）**：
   - 左：18px 线性 SVG 图标 + 粗体标题（`1rem / 700`）
   - 右：语义状态胶囊（`.setting-status-pill`）：
     - `is-configured`（蓝/绿）：`已配置` / `已登录` / `已启用`
     - `is-unconfigured`（浅灰）：`未配置` / `未启用`
     - `is-locked`（浅黄）：`环境锁定`
   - 标题下方：1 行柔和副标题说明用途。
2. **字段区（Fields）**：
   - 清晰字段标签 + 全宽输入框 + 输入框下方 1 行灰色格式提示（`.field-hint`）。
   - 已保存的密文字段（Cookie、密码、Token）统一将 `placeholder` 动态设为 **`已配置，留空表示不修改`**；未配置时显示清晰引导占位文案。
3. **卡片内操作行（Action Bar）**：
   - 左对齐按钮组（对齐 `reference-style.jpg` 风格）：
     - 次操作按钮（描边白底/浅底 + 图标）：`测试连接` / `验证登录态`
     - 主操作按钮（品牌蓝实心 + 图标）：`保存配置`
   - 紧邻操作行下方的**卡片内反馈条**（`.card-feedback`，平时隐藏，测试/保存/报错后展示耗时、结果或错误详情）。
   - **移除所有跨多卡共用的底部大保存栏**（`.settings-footer`）。
4. **底部说明框（Callout Box，`.settings-callout`）**：
   - 支持三种柔和语义变体：`is-info`（浅蓝，用于配置步骤）、`is-note`（浅灰，用于使用说明）、`is-warn`（浅黄，用于锁定/风险提示）。

---

## 4. 逐卡详细设计（按页面自上而下顺序）

### 卡片 1：`AVFan 配置`（分组锚点 `#settings-section-sources`）
- **状态胶囊**：`avfan_cookie_present ? "已登录" : "未配置登录态"`
- **副标题**：`配置榜单、番号、女优与片商数据来源及自动更新频率`
- **表单字段**：
  1. `站点地址`（`#setting-avfan-url`），格式提示：`格式：https://avfan.com`
  2. `登录 Cookie`（`#setting-avfan-cookie`，`rows="2"`），已保存时 placeholder 为 `已配置，留空表示不修改`，下方提示：`请复制完整 Cookie（至少包含 sess_af 与 remember_token）`
  3. **自动更新榜单区块**（**必须保留 `class="toggle-tile"` 与 `class="switch-input"`** 以满足 `web/console_test.go` 现有测试断言，视觉美化为 `reference-style.jpg`「图片加速」的清爽横向开关卡）：
     - 开关 `#setting-auto-sync`：`自动更新榜单`（副文：`按设定间隔在后台同步 AVFan 榜单`）
     - 数字输入 `#setting-sync-interval`：`更新间隔（分钟）`（`min="5" max="1440" step="5"`）
- **操作按钮**：
  - `[验证登录态]`（`#login-avfan`，调用 `POST /api/settings/integrations/avfan/login`）
  - `[保存配置]`（独立保存 AVFan 配置；**关键交互**：先通过 `saveIntegrationPatch` 保存站点地址与自动更新配置；若检测到 `#setting-avfan-cookie` 非空，自动衔接执行 `POST /api/settings/integrations/avfan/login` 校验并保存 Cookie，避免用户填完 Cookie 点保存却没生效）
- **底部说明框（浅蓝 `is-info`）**：3 步简明获取 Cookie 指引（DevTools → Network → 文档请求 Cookie）+ 「加密存储、不回显」说明。

### 卡片 2：`SeHuaTang 配置`
- **状态胶囊**：`integrated_sources_ready ? "已配置" : "未配置"`
- **副标题**：`配置论坛采集站点地址与登录 Cookie，修改后对所有采集任务立即生效`
- **表单字段**：
  1. `站点地址`（`#setting-sehuatang-url`），格式提示：`格式：https://sehuatang.net（更换可用域名后直接保存，无需重启）`
  2. `登录 Cookie`（`#setting-sehuatang-cookie`，`rows="2"`），已保存时 placeholder 为 `已配置，留空表示不修改`
- **操作按钮**：`[保存配置]`（独立保存 SeHuaTang 配置）
- **底部说明框（浅灰 `is-note`）**：说明 Cookie 加密存储不回显，修改地址后立即对新采集任务生效。

### 卡片 3：`qBittorrent 配置`（分组锚点 `#settings-section-downloaders`）
- **状态胶囊**：`qbittorrent_ready ? "已配置" : "未配置"`
- **副标题**：`推送磁力链接与种子附件到 qBittorrent`
- **表单字段**：
  1. `Web API 地址`（`#setting-qb-url`），格式提示：`格式：http://你的IP:8080（Docker 环境请用宿主机 IP 或 host.docker.internal）`
  2. 两列：`用户名`（`#setting-qb-user`） + `密码`（`#setting-qb-pass`，已保存时 placeholder `已配置，留空表示不修改`）
  3. `容器内保存根目录`（`#setting-qb-save`），提示：`下载内容将自动归类到 根目录/sehuatang/年份/番号`
- **操作按钮**：`[测试连接]`（`data-test-integration="qbittorrent"`） + `[保存配置]`
- **底部说明框（浅灰 `is-note`）**：说明测试连接会自动先保存当前草稿（空白密码不覆盖旧值）；默认直连不经过全局代理。

### 卡片 4：`CloudDrive2 配置`
- **状态胶囊**：`cd2_ready ? "已配置" : "未配置"`
- **副标题**：`通过官方 gRPC 接口提交磁力离线下载任务`
- **表单字段**：
  1. `gRPC 地址`（`#setting-cd2-url`），格式提示：`格式：http://你的IP:19798`
  2. `认证方式`（`#setting-cd2-auth`）：`账号密码（自动换取并刷新 Token）` / `API Token`
  3. 动态凭据区：密码模式显示 `CD2 用户名`（`#setting-cd2-user`） + `CD2 密码`（`#setting-cd2-pass`）；Token 模式显示 `API Token`（`#setting-cd2-token`）（已配置均提示 `已配置，留空表示不修改`）
  4. `默认保存目录`（`#setting-cd2-save`），提示：`必须是 CloudDrive2 中已存在的绝对路径（例如：/115open/云下载）`
- **操作按钮**：`[测试连接]`（`data-test-integration="cd2"`） + `[保存配置]`
- **底部说明框（浅灰 `is-note`）**：说明测试连接会同时校验目录权限；默认直连不经过全局代理。

### 卡片 5：`网络代理`（核心精简重构，分组锚点 `#settings-section-network`）
- **状态胶囊**：
  - `locked === true` → `环境锁定`（`is-locked` 浅黄）
  - `enabled && url` → `已启用`（`is-configured` 绿/蓝）
  - 其余 → `未启用`（`is-unconfigured` 浅灰）
- **副标题**：`为外网数据源抓取提供代理通道；下载器默认直连，修改后立即生效，无需重启`
- **锁定 / 回退告警框**（条件渲染，样式对标 `reference-style.jpg`「爬虫代理」浅黄警告框）：
  - 若 `data.locked === true`：显示 `检测到代理配置已被部署环境变量（MGB_PROXY_LOCK）锁定，当前为只读状态；请在 Compose 或宿主机环境中修改。`
  - 若 `data.load_warning === true`：显示 `已保存的运行时代理配置无效，当前正使用引导配置，重新保存即可覆盖。`
- **主配置区（极简，仅 2 项）**：
  1. 简洁开关行（仿 `reference-style.jpg`「图片加速」开关卡）：**`启用全局代理`**（`#proxy-enabled`，`class="switch-input"`，副文：`开启后，数据源请求将通过下方代理发出`）
  2. 单行输入框：**`代理地址`**（`#proxy-url`，placeholder `http://192.168.50.3:7890`；若 `data.credential_present` 为真，Label 旁显示绿色小标签 `已保存凭据`；格式提示：`支持 http://、https://、socks5://、socks5h://；支持账号密码，同一地址留空凭据将保留旧值`）
- **操作按钮**：
  - `[测试连接]`（`#proxy-test`，即使锁定也可点击测试当前生效配置）
  - `[保存配置]`（`#proxy-save`）
  - 卡片内反馈条（`#proxy-notice`，仅在执行测试/保存/重置或发生错误时显示，平时隐藏；**不再常驻显示 `当前配置来源：database。`**）
- **折叠「高级选项」**（`<details id="proxy-advanced" class="settings-advanced">`，**默认收起**）：
  - `<summary>`：标题 `高级选项` + 副说明 `分源路由、免代理地址与超时设置` + 右侧动态徽标：
    - 当存在任意分源 `mode === "custom"` 时，显示醒目小胶囊（如 **`已自定义 N 个分源`**），防止用户遗忘单独分源覆盖。
  - 展开内容（清晰 3 段）：
    1. **分源路由**：紧凑单行列表（每行使用 `data-source-id="${id}"`），左侧为中文可读名称，右侧为中文下拉选择：
       - `inherit` → `跟随全局`
       - `direct` → `直连`
       - `custom` → `单独代理`
       - **关键交互**：仅当该项选择 `custom` 时才显示该行的自定义代理 URL 输入框；选 `inherit` 或 `direct` 时隐藏输入框。
       - **补全全部 10 个后端已知源的友好中文标签**（对应 `internal/proxy/proxy.go` 的 `knownSourceNames`）：
         - `avfan`: `AVFan（榜单与影片）`
         - `sehuatang`: `SeHuaTang（论坛采集）`
         - `agaghhh`: `x1080 / AGAGHHH`
         - `javdb`: `JavDB 网页`
         - `javdbapi`: `JavDB API`
         - `cover`: `封面图片`
         - `telegram`: `Telegram 通知`
         - `emby`: `Emby 媒体库`
         - `qbittorrent`: `qBittorrent（默认直连）`
         - `clouddrive2`: `CloudDrive2（默认直连）`
    2. **免代理地址与超时**：
       - `免代理地址（no_proxy）`（`#proxy-no-proxy`，每行一个域名/IP/CIDR，白话说明：`内网地址与容器服务名填写在此处以绕过代理`）
       - 两列紧凑输入：`连接超时`（`#proxy-connect-timeout`，placeholder `10s`）与 `请求超时`（`#proxy-request-timeout`，placeholder `30s`）
    3. **应用策略与恢复默认**：
       - 开关：`保存前自动验证 AVFan 连通性`（`#proxy-test-before`，`class="switch-input"`）
       - 底部辅助行：左侧低调元数据（`生效来源：数据库 / 引导配置 · 版本 rN` + 低调链接 `<a href="/settings/proxy">独立代理页 ↗</a>`），右侧危险描边按钮 `[恢复引导配置]`（`#proxy-reset`，保留二次确认）。
- **底部说明框（浅灰 `is-note`）**：
  - `• 常规使用只需开启「启用全局代理」并填写代理地址，无需修改高级选项。`
  - `• Docker 容器内访问宿主机代理请填写局域网 IP 或 host.docker.internal，不要使用 localhost。`
  - `• 代理异常时不会静默回退直连，保存前可先点击「测试连接」验证可用性。`

### 卡片 6：`外观设置`（分组锚点 `#settings-section-appearance`）
- **状态胶囊**：实时显示当前模式（`跟随系统` / `浅色` / `深色`）
- **副标题**：`选择界面显示主题，切换后实时生效`（去除 `localStorage` 等技术实现描述）
- **内容**：保留 `#theme-choices` 三个带缩略预览的主题卡片（`data-theme-mode="system|light|dark"`），视觉与新设置卡片风格统一。

---

## 5. 独立代理页（`/settings/proxy`）同步简化

同步调整 `web/settings/proxy.html`、`web/settings/proxy.ts`、`web/settings/proxy.css`：
- 采用相同的「单栏极简卡片（全局开关 + 代理地址 + 测试/保存按钮）+ 默认折叠 `<details id="proxy-advanced">` 高级选项（分源路由 + no_proxy + 超时 + 保存前探测 + 恢复引导）+ 底部使用说明框」布局。
- **必须严格保留以下既有测试依赖的标记与 ID**：
  - `<meta name="theme-color" content="#EEF3F9">`
  - `<span class="sr-only">Network proxy</span>`（`internal/api/api_test.go` `TestProxyPageSecurityHeaders` 校验）
  - `id="enabled" name="enabled" class="switch-input"`（`web/console_test.go` 校验）
  - `id="test-before-apply" class="switch-input"`（`web/console_test.go` 校验）

---

## 6. 实现关键细节与避坑清单（必读）

1. **单卡保存不能意外覆盖其他卡片配置**：
   - `internal/integrations/manager.go` 的 `Update()` 对 `AutoSync`（`bool`）是直接赋值而非 `firstNonEmpty`。
   - 前端实现 `saveIntegrationPatch(patch, button, feedbackEl)` 时，必须以 `state.settings` 为基线构建完整的 `integrations.Update`（包含 `avfan_base_url`, `sehuatang_base_url`, `qbittorrent_url`, `qbittorrent_user`, `qbittorrent_save_dir`, `cd2_url`, `cd2_auth_mode`, `cd2_username`, `cd2_save_dir`, `auto_sync`, `sync_interval_minutes`，**不传未填写的密文字段**），仅用当前卡片的 `patch` 覆盖本卡字段，再调用 `PUT /api/settings/integrations`。
   - 注意后端 `internal/api/router.go` 开启了 `decoder.DisallowUnknownFields()`，提交的 JSON **不能多出任何 `integrations.Update` / `proxyUpdate` 结构体之外的字段**。
   - **同时注意**：如果用户在 `qBittorrent` 卡片改了输入框但还没点保存，直接点 `测试连接`，`testIntegration()` 原先调用 `saveSettings(true)` —— 改造后也应采集对应下载器表单字段并用 `saveIntegrationPatch(...)` 保存，或合理保存草稿后再调用 `POST /api/settings/integrations/test`，且避免把其他卡片未保存的草稿或旧状态弄乱。
2. **折叠态保存代理设置不能丢失高级配置**：
   - 即使 `#proxy-advanced` 收起，DOM 中的 `#proxy-no-proxy`、超时输入与各分源行仍正常渲染和赋值，`proxyPayload()` 必须完整提交所有字段。
3. **修复 `inherit` 模式下回显全局 URL 的混淆问题**：
   - `internal/api/proxy_handlers.go` 在 `mode === "inherit"` 时会将全局 URL 填进 `sources[name].url`。
   - 前端渲染分源行时，**仅当 `value?.mode === "custom"` 才把 `value.url` 填入自定义 URL 输入框**；其他模式下输入框隐藏且 `proxyPayload()` 仅在 `mode === "custom"` 时提交其 `url`（非 `custom` 提交 `""`），避免用户刚切到 `custom` 就带出全局地址或在非 `custom` 下产生视觉混淆。
4. **分源 DOM 查询改用 `data-source-id`**：
   - 原 `web/console/app.js` 使用 `:nth-child(...)` 极易因新增结构节点错位，改用 `[data-source-id="${id}"]` 精确读取。
5. **锁定态（`locked: true`）不能锁死 `<details>` 展开**：
   - 禁用表单控件时只针对 `input, textarea, select, button`（保留 `#proxy-test` 可点击），确保用户依然能展开「高级选项」查看只读配置。
6. **错误处理规范**：
   - 遵守 `web/console_test.go` 的 `TestConsoleAssetKeepsSecurityFixes` 断言，所有 Promise 异常必须经 `reportError(error)`，不得使用 `.catch((error) => toast(`。
7. **不要破坏 `web/console_test.go` 现有所有测试**：
   - 检查 `TestConsoleFrostedThemeAndConsolidatedControls`（如 `class="utility-dock"`, `class="toggle-tile"`, `class="switch-input"` 等）以及全部测试，确保全部通过。

---

## 7. 验证命令与测试要求

完成后请执行并报告结果：
1. 在 `web/console_test.go` 中新增测试 `TestConsoleSettingsUsesSimplifiedSingleColumnCards`，断言：
   - 设置页使用单栏卡片结构（`.settings-stack`）与每卡独立保存操作，移除了旧的多卡共用 `#settings-tabs` 隐藏面板和页头「独立代理页 ↗」按钮
   - 代理设置包含默认折叠的 `#proxy-advanced` 高级选项区与全部 10 个分源标签映射（`avfan`, `sehuatang`, `agaghhh`, `javdb`, `javdbapi`, `cover`, `telegram`, `emby`, `qbittorrent`, `clouddrive2`）
   - 不再在主视图常驻显示 `当前配置来源：` 提示条
   - 代理分源仅在 `custom` 模式回填和提交自定义 URL
2. 运行完整相关测试：
   ```bash
   go test ./web/... ./internal/api/... ./internal/proxy/...
   ```
3. 同时检查 `git diff --check` 确保无格式/尾随空白问题。
4. **再次提醒：不要执行 `git commit` 或 `git push`。**
