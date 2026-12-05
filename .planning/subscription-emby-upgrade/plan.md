# SECAR Emby 监控底座 + 统一订阅引擎 + Emby 闭环洗版方案

## 1. 业务目标与媒体流水线模型

面向实际自建链路：

```text
SECAR
  --(CloudDrive2 gRPC AddOfflineFiles)--> 115 云盘独立子目录 (/AV/2026/CODE/v1_base)
  --(CMS 生成 .strm)--> NAS 目录A（保持原始结构干净）
  --(MDCx 刮削 + 硬链接)--> NAS 目录B（.strm + .nfo + 封面）
  --(Emby 扫库 / Webhook)--> Emby 媒体库（唯一事实源）
```

围绕这条链路补齐三大能力：
1. **Emby 媒体库监控底座**：在线配置与媒体库筛选、真实媒体流/MDCx `.strm` 版本画像识别、Webhook 入库/删减实时事件分流、全量差集对账（带空库熔断）、媒体库变更流水、用户手动删片防重下保护。
2. **统一订阅引擎**：同时覆盖 **A 单部追片（`movie`）**、**B 演员/片商/系列追踪（`actor` / `maker` / `series`）**、**C 资源池规则订阅（`pool_rule`，类 MagnetBoard）**，以资源入池（SeHuaTang 采集 / x1080 CSV / 交换包）作为事件驱动，自带投递目标与命中示例预览（Dry-run），并打通 Emby 库存去重与 TG 快捷订阅。
3. **Emby 闭环洗版与旧版清理**：
   - 默认四档版本阶梯（**不含 4K**）：`普通版 (1) < 中文字幕 (2) < 无码破解 (3) < 无码破解+中字 (4)`，严格单调升级并支持每条订阅自定义封顶（Cutoff）与可选冷静期（0h/24h/48h/72h）。
   - 版本隔离目录投递 + 等待新版真正进入 Emby 并验收通过后再清理旧版。
   - 默认采用 **`confirm`（新版入 Emby 后通知 + 控制台一键确认删旧）**，可在验证后切换为 **`auto`（校验通过自动删旧）**。
   - 删旧时执行安全双检（绝不删光、兼容 Emby 多版本合并），并按层清理：CD2 删除 115 云盘旧版独立子目录（进而让 CMS 自动回收目录A旧 `.strm`） + Emby `DELETE /Items/{old_emby_id}`（清理目录B硬链接） + 若旧版走 qB 则删旧种子及文件。

---

## 2. 分阶段实施路线

### Phase 1：Emby 媒体库监控底座 + 版本识别 + 删除原语
- 新增 `internal/quality`：资源与 Emby `.strm`/MDCx 条目的版本画像与四档阶梯分类。
- 新增迁移 `019_emby_monitoring.sql`：扩展 `emby_items`（`library_id`, `media_sources_json`, `tags_json`, `genres_json`, `version_tier`, `version_profile_json`, `is_strm`, `file_size`, `content_fingerprint`, `status`, `removed_at`, `removal_cause`, `last_sync_run_id`）与 `emby_sync_runs`；新增 `emby_events` 流水表；所有库存统计均限定 `status = 'active'`。
- 将 Emby 配置迁入 `internal/integrations` 运行时配置（动态刷新 Webhook 鉴权豁免、自动同步调度、连接探针与媒体库勾选）。
- 升级 `internal/emby/client.go` & `internal/app/emby.go`：拉取 `MediaSources`/`Tags`/`Genres`/库列表/单条详情；支持 `DELETE /Items/{id}`；实现 Webhook 实时分流与全量差集删减检测（含空库熔断）+ `user_deleted` 标记。
- 补齐 `internal/delivery/cd2` `DeleteFile` gRPC 原语（仅修改 `clouddrive.proto`、`clouddrive_grpc.pb.go`、`service.go`，不动 `clouddrive.pb.go`）与 `internal/delivery/qbittorrent` `DeleteTorrent` 原语。
- 控制台新增 Emby 设置卡片、Webhook 一键复制、媒体库选择、以及媒体库健康页的变更流水与版本标签展示。

### Phase 2：统一订阅引擎（A/B/C 三大场景 + 资源入池驱动 + 命中预览）
- 新增迁移 `020_subscriptions_v2.sql`：扩展 `subscriptions`（场景类型、投递目标/路径、关键词/板块/来源/体积/最低版本过滤、Emby 去重、洗版预留字段）与 `subscription_items`（完整生命周期状态机：`waiting_resource`, `waiting_delay`, `pending_review`, `pushed`, `upgrading`, `pending_cleanup`, `completed`, `skipped_emby`, `user_deleted`, `ignored`, `baseline`）。
- 实现 `OnResourcesIngested` 入池事件驱动，挂载到 SeHuaTang 同步/定时采集、x1080 CSV 导入、交换包导入后执行；修复原订阅无资源时标记 `seen` 导致永久错过的问题；接入 Emby 入库收敛与 `user_deleted` 防重下。
- 新增只读 `POST /api/subscriptions/preview` 命中示例预览、`POST /api/subscriptions/quick` 一键订阅、`GET /api/subscriptions/{id}/items` 明细列表与单条动作接口，以及 Telegram `/sub` 指令。
- 控制台升级订阅新建/编辑抽屉、命中示例预览、明细抽屉、以及榜单/详情页一键订阅影片/演员/片商/系列入口。

### Phase 3：Emby 闭环洗版与删旧版引擎
- 新增迁移 `021_upgrade_cleanup.sql`：新增 `upgrade_cleanups` 洗版删旧队列与逐层审计报告表。
- 实现 CD2 / qB 版本隔离子目录投递及 CD2 删除路径安全边界校验（只允许删除版本隔离子目录，禁止误删共享父目录）。
- 实现 `internal/app/upgrade.go`：洗版触发判断、冷静期到期调度、Emby 新版入库双保险验收（`VerifyPendingUpgradesOnEmbyArrival`）、以及三层清理执行器（`ExecuteUpgradeCleanup`，兼容 Emby 多版本合并防误删保护）。
- 新增 `/api/upgrades*` 接口与控制台「洗版队列」子 Tab（待确认红点、一键确认删旧/保留/重试、以及全局 `confirm`/`auto` 一键切换开关）。

### Phase 4：Codex 全量验收与云端 CI 验证
- 全面代码审查、边界与并发验证、补齐缺口测试。
- 全程严格在云端 GitHub Actions CI（Go 1.25 + PostgreSQL 17 + `-race`）跑通全部构建、Vet 与测试，禁止本地启动 Docker 或编译测试。
