# SECAR

`SECAR` 是一个单二进制、可自托管的影片发现与资源编排工具。核心资料由
AVBase/AVFan 提供，JavDB 只作为可选的补充发现与补全来源，默认关闭：

```text
管理台
  -> AVBase/AVFan 四类榜单、搜索与详情补全
  -> JavDB 可选搜索和 fill-only 字段补全
  -> SeHuaTang 论坛采集、论坛订阅与新增资源检测
  -> x1080 CSV 导入，兼容磁力、ED2K 和附件
  -> 自动推送规则、qBittorrent / CloudDrive2 投递
  -> Emby 库同步、webhook、封面修复
  -> 推荐、资源交换包、Telegram 控制与通知
```

AVFan 榜单默认每 30 分钟自动更新；SeHuaTang 采集、订阅、Emby 同步、封面
修复、投递刷新和推荐都可以通过后台任务或内置调度器运行。qBittorrent 支持
磁力与种子附件；CloudDrive2 通过官方 gRPC `AddOfflineFiles` 接收磁力和
ED2K 离线链接。工具不会绕过登录、验证码、Cloudflare 或付费墙。

## Requirements

- Go 1.23+ locally (`go.mod` declares `go 1.23.0`); the Docker builder image
  uses `golang:1.25-alpine` so the container build always has a newer toolchain
- PostgreSQL 17 (the Compose stack starts one)
- No CGO is required; the driver is pure Go (`github.com/jackc/pgx/v5`)
- No Node.js build step and no Redis service

## Quick start

```bash
# Start the throwaway test PostgreSQL (port 55432)
docker compose -f compose.test.yaml up -d --wait

export MGB_DATABASE_URL='postgres://mgb:mgb@127.0.0.1:55432/mgb_test?sslmode=disable'
export MGB_DATA_DIR=/tmp/mgb-dev

go build ./cmd/mgbd
./mgbd migrate
./mgbd doctor
./mgbd sync sehuatang --fixture-manifest testdata/sehuatang/manifest.json --once
./mgbd search --code EBWH-361 --dry-run
./mgbd deliver --code EBWH-361 --target qbittorrent --dry-run
./mgbd serve
```

All persistence goes to PostgreSQL; there is no SQLite fallback. The legacy
`data/mgb.db` file is kept only as a rollback artifact for the pre-migration
image and is never read, written, or migrated by this version.

The default listener is `127.0.0.1:8080`, and the default data directory is
`./data`. The management console is available at `/`; the advanced source
proxy page remains at `/settings/proxy`.

## Management console

The root page provides:

- dashboard counts and recent activity;
- AVFan 24-hour, 7-day, 30-day, and FANZA ranking views;
- automatic ranking updates with a configurable interval;
- local search across codes, titles, performers, makers, series, and stored
  metadata;
- asynchronous remote AVFan search with detail enrichment;
- SeHuaTang list/thread crawling with selectable forum boards and a
  configurable page limit; one board per run keeps request volume bounded;
- SeHuaTang forum subscriptions with `new -> baseline -> watch` state and
  optional immediate backfill;
- movie detail with cover, cast, tags, and linked resources;
- one-click link copy and qBittorrent or CloudDrive2 delivery;
- delivery history with status/target filters and one-click status refresh;
- a dedicated task center for collection, subscription, sync, archive and
  cleanup runs, grouped into running and finished with live execution logs in
  a side drawer;
- encrypted runtime settings for AVFan, SeHuaTang, qBittorrent, and CD2;
- x1080 CSV upload/import with source, forum, image metadata, streaming
  analysis progress, and idempotent reruns;
- a unified resource pool for Sehuatang and imported x1080 posts, with
  source filters and server-side pagination/search across the full library.
  Page results load separately from the cached pool summary;
- source-scoped exchange export for both Sehuatang and x1080, including
  image-only posts, unmatched resources, images, and post metadata;
- push-rule create/edit/delete, preview, apply, and audit history;
- Emby coverage, webhook ingestion, library sync, and missing-metadata counts;
- local recommendations led by accepted push history, with browse, rankings,
  and actor/maker/series/tag affinity as secondary inputs.

The task log refreshes while open. It shows the current phase, progress, elapsed
time, and any terminal error. CSV imports report rows read during analysis and
rows written during import. The existing PostgreSQL database retains the most
recent 200 finished logs, with at most 48 entries per task; results and raw
input files are not stored in the log. Only tasks run after the upgrade have
execution logs.

Newly crawled SeHuaTang codes create a minimal local movie entry when the code
has not been seen yet. A later AVFan ranking or search updates that same entry
with cover, performers, maker, series, rating, and description.

## Feature map

- **Primary metadata**: AVBase/AVFan. Existing fields are never overwritten by
  JavDB. `MGB_JAVDB_ENABLED` is false by default.
  The current adapter is the AVFan HTML implementation; an independently hosted
  AVBase API would need its own provider adapter rather than pretending the two
  endpoints are interchangeable.
- **JavDB supplement**: optional discovery, metadata fill-only, on-demand
  supplemental magnets, cover repair fallback, and manual supplemental
  rankings (`censored`/`uncensored`/`playback` + `Top250`). Configurable in the
  management console (`设置 → JavDB 配置`) or via `MGB_JAVDB_ENABLED=true`;
  protected by single cross-channel concurrency (`1`), `5s + 1.5~3.5s` jitter,
  `5/min` and `60/hr` soft quotas, zero retries, and automatic 60-minute
  cooldown on 429/403/challenge.
- **JavDB App API**: `MGB_JAVDB_APP_ENABLED=true` plus `MGB_JAVDB_API_KEY`
  switches search/magnets to the mobile JSON endpoints, which carry more fields
  than the HTML page. Requests are signed with
  `jdSignature = <unix-second>.<version>.md5(second+KEY)`. The key is
  per-account material, never a default; without it the App path stays off and
  the HTML provider is used. `POST /v1/sessions` is only attempted when
  `MGB_JAVDB_API_USERNAME`/`MGB_JAVDB_API_PASSWORD` are set, so anonymous public
  search still works.
- **Forum subscription**: kind `sehuatang_sync`; uses the configured SeHuaTang
  cookie. Set `query` to a numeric forum id (for example `36` for 亚洲无码);
  an empty value uses `103`. Conditions remain the same
  code/actor/maker/series/tag filters as other subscriptions.
- **JavDB App API subscription**: kind `javdb_api_search`; requires the signing
  key plus `MGB_JAVDB_DISCOVERY=true`.
- **x1080 import**: `import_jobs` / `import_items`, streaming two-pass parser,
  global magnet/ED2K dedupe, batched transactions, idempotent reruns, dry-run
  reports, and optional post-import automatic push.
- **Emby**: library scan, `POST /emby/webhook`, code extraction, item-to-movie
  index, distinct linked-movie coverage, missing cover/description/performers/
  maker statistics, optional scheduled sync, and optional auto-push for newly
  linked movies.
- **Archive extraction**: watch folders plus an audited run history. ZIP is
  unpacked in Go (GBK member names decoded, a single repeated top-level folder
  folded away, path traversal and zip bombs rejected); RAR/7z delegate to `7z`
  or `unrar` with a member listing pre-check. A fingerprint of path + size +
  mtime is recorded in `archive_processed`, so the scheduler never re-extracts
  an unchanged file.
- **Resource exchange**: JSON bundles plus ZIP packages with torrent attachments.
  ZIP paths, duplicate destinations, per-member size, total expanded size, and
  payload size are validated before import.
- **ED2K**: parsed and deduplicated globally; qBittorrent never receives ED2K.
  CloudDrive2 receives only `ed2k://` URIs and deduplicates by ED2K hash.
- **Recommendations**: accepted push history (from `delivery_attempts`) is the
  primary signal, matched on actor/series/maker/tags. Detail views and searches
  are a low-weight auxiliary signal, and ranking position, rating and release
  recency only reorder non-matching movies; with no accepted history the
  previous hot ordering is kept. A delivery counts only when a target actually
  accepted the submission (`delivery_attempts.status = 'success'`): previews,
  queued jobs, duplicates and failed submissions never count. Movies the target
  accepted and that later failed keep their signal. Cards prefer movies that are
  not yet pushed and hold a locally deliverable resource; each card carries one
  real reason (for example "和已推送影片同系列" or "近期热门").

## Docker deployment

The repository includes a multi-stage image, two-service Compose stack (mgbd and PostgreSQL), persistent data volumes, container health checks, and backup/restore
scripts. Detailed instructions are in `deploy/README.md`.

Prebuilt multi-architecture images are published to GitHub Container Registry:

```bash
docker pull ghcr.io/allen0039/secar:0.3.28
```

`0.3.28` is the current public test release. Pin an exact version in production;
the image is not published with a `latest` tag.

```bash
cp .env.example .env
# Set MGB_AUTH_PASSWORD for the web login page. Other credentials can be
# entered in the web UI.
docker compose pull
docker compose up -d
docker compose ps
```

mgbd serves HTTP directly at `http://127.0.0.1:18088/` by default. PostgreSQL
is reachable only inside Compose. For HTTPS, point your existing host reverse
proxy at this listener. When upgrading from the three-container stack, keep the
same project name, `.env`, and volume configuration. Run `docker compose up -d --remove-orphans` with the same Compose files to retire the old proxy.

To keep source, configuration, and runtime data inside one directory, use the
bind-mount Compose override:

```bash
cd /srv/secar
mkdir -p data/app data/postgres
sudo chown -R 10001:10001 data/app
sudo chown -R 70:70 data/postgres
docker compose \
  -f compose.yaml \
  -f deploy/compose.bind.yaml \
  up -d
```

With the bind-mount override, the generated `master.key` lives in
`/srv/secar/data/app`, and the PostgreSQL data directory lives in
`/srv/secar/data/postgres`.
The supplied `deploy/backup.sh` writes a `pg_dump -Fc` snapshot plus
`master.key`; see `deploy/README.md` for backup, restore, upgrade, and rollback.

Still run exactly one `mgbd` instance. The in-process updater, scheduler and task
manager assume a single leader; PostgreSQL does not provide leader election for
them. Delivery submission runs synchronously inside the HTTP request or CLI
command that triggers it; a scheduler refreshes active delivery states every
two minutes.

## CLI

```text
mgbd migrate
mgbd serve
mgbd doctor
mgbd doctor --online
mgbd db stats
mgbd proxy reset
mgbd sync avfan --kind hot_24h
mgbd sync sehuatang --once
mgbd sync sehuatang --fixture-manifest testdata/sehuatang/manifest.json --once
mgbd import x1080 --file x1080x_all.csv --dry-run --report report.json
mgbd import x1080 --file x1080x_all.csv --batch-size 1000
mgbd search --code EBWH-361 --dry-run
mgbd javdb search --q EBWH-361 --limit 20
mgbd javdb app-search --q EBWH-361 --limit 20
mgbd archive add --name qb --watch /downloads --output /media --min-age-seconds 300
mgbd archive list
mgbd archive remove --id RULE_ID
mgbd archive run
mgbd deliver --code EBWH-361 --target qbittorrent --dry-run
mgbd deliver --code EBWH-361 --target qbittorrent --apply
mgbd delivery status --code EBWH-361 --target qbittorrent --once
mgbd delivery refresh
mgbd push --code EBWH-361
mgbd push --code EBWH-361 --apply
mgbd recommend --limit 20
mgbd subscribe create --name "S1 new" --kind avfan_ranking --query hot_24h --auto-push
mgbd subscribe create --name "forum" --kind sehuatang_sync --pages 3
mgbd subscribe list
mgbd subscribe run --id SUBSCRIPTION_ID
mgbd emby sync
mgbd cover repair --limit 100
mgbd exchange export --out library.json
mgbd exchange import --file library.json --dry-run
mgbd exchange export --out library.zip --include-payload
mgbd exchange import --file library.zip
```

`sync avfan` accepts a public ranking kind (`hot_24h`, `hot_7d`,
`hot_30d`, or `fanza_ranking`). For offline smoke tests, pass
`--fixture testdata/avfan/ranking-last24h.html` or set
`MGB_AVFAN_FIXTURE`.

`mgbd doctor` is offline by default. `--online` makes one no-cookie request to
the configured AVFan base URL through the active proxy.

`sync sehuatang --once` performs one source pass through the configured cookie.
Fixture mode is strictly local and never performs network access. `deliver`
without `--apply` is a read-only dry-run; only explicit `--apply` may create a
job or call a delivery target. ED2K is never submitted to qBittorrent.
The management console selects one Sehuatang forum per crawl and reports list
page and per-thread progress. Requests stay serialized at the source's 2-second
minimum interval, so a one-page run can still take over a minute.
Captured posts are shown in the dedicated resource pool, with source, forum,
post time, detected code, image count, resource types, total size and a detail
view for every magnet, torrent or ED2K link. Imported x1080 posts use the
same pool and retain their CSV images and forum metadata.

`import x1080` supports x1080x CSV exports with magnet and ED2K links.
Dry-run mode streams the file twice, reports link/degraded statistics, and never
needs a database. A real import writes images and source/forum metadata,
deduplicates links globally, and is safe to rerun; reruns backfill metadata on
posts imported by older versions.

The resource pool can export Sehuatang or x1080 as a ZIP exchange bundle. A
source export includes every captured post, including image-only posts and
resources that are not matched to a movie, so it can be imported on another
instance without losing images or forum metadata.

In **资源池 → 数据管理 → 导入色花堂 / x1080 资源包**, choose a SECAR ZIP
or JSON exchange bundle. The form defaults to a read-only check. Clear
**仅预检** to apply the import. Use **导入资源 CSV** for unified resource CSV files; each record keeps its own source_site.

In **资源池 → 清理资源池**, clear one source or the entire pool. To clean a
single completed or failed CSV or exchange import, choose **查看导入批次** and
**清理此批次**. Batch cleanup is available for imports recorded after this feature
is installed. It removes data created exclusively by that batch and leaves
updates to existing records in place. Cleanup keeps movies, download history,
resources still referenced by other posts or delivery jobs, and collection
plans. Enabled plans can populate the pool again.

`subscribe create --kind sehuatang_sync` runs the configured forum list as a
subscription. The first run is a baseline unless `--mode backfill` is used;
later runs notify only unseen movie codes.

## Source and 4K scope

Sehuatang and agaghhh have source-aware routing. Sehuatang magnets and valid
`.torrent` attachments, including `[4K原版]` content, route to qbittorrent.
The `[4K原版]` marker is content metadata; it does not create a special source,
asset type, or delivery target. Agaghhh BT magnets route to the configured
CloudDrive2 target, while subtitles do not create delivery jobs.

Sehuatang ED2K resources route to CloudDrive2. Agaghhh magnets and ED2K also
route to CloudDrive2; subtitles and torrent files without a configured target
remain non-deliverable. qBittorrent accepts only magnets and `.torrent`
attachments and rejects ED2K before any network request.

### Anti-bot responses

- AVFan needs the complete login cookie, not just `sess_af`: copy the browser's
  `Cookie` request header so `remember_token` is included. Without a valid
  session the site answers with a login page or Cloudflare challenge.
- Some data-center and proxy egress IPs receive the AVFan copyright block page.
  Route AVFan through an egress that can open `avfan.com` normally; the synced
  error names the block instead of treating it as an expired cookie.
- Sehuatang can answer with a `safeid` / `static/safe/js` interstitial or a
  Cloudflare challenge. Refresh the cookie from a browser session; the source
  pauses for 15 minutes after a challenge.
- FlareSolverr is optional and off by default. When enabled with a reachable
  service, a request that comes back as a Cloudflare/Turnstile challenge is
  retried once through FlareSolverr. Login pages and regional block pages are
  never routed through it.
- The task center names the affected source in its error message.

## Proxy configuration

Configuration is loaded from YAML and then overridden by environment variables.
Runtime settings saved through `/settings/proxy` take precedence unless
`MGB_PROXY_LOCK=1` is set. In locked mode the page is read-only and
YAML/environment configuration is authoritative.

Supported proxy schemes are `http://`, `https://`, `socks5://`, and
`socks5h://`. Each source has its own `http.Transport`, and each source can be
configured as `inherit`, `direct`, or `custom`.

Cover images use a verified CONNECT path when the `cover` source inherits an
HTTP(S) proxy: the target hostname is resolved and every answer is checked
against the public-address policy, then the approved concrete `ip:port` is what
the proxy receives in `CONNECT`. TLS still verifies the original image host, so
the proxy cannot redirect the tunnel to another peer. Redirect hops repeat the
check. A plaintext HTTP cover can use the same pinned tunnel, but the proxy can
observe or modify plaintext, so cookies and authorization are stripped on every
proxied cover request. `socks5`/`socks5h` keep their existing local validation
path.

A container whose system DNS returns fake-IP answers for image hosts can set
`MGB_COVER_PROXY_DNS=cloudflare` (or `google`). That option applies only to
cover target resolution, whether a cover is fetched directly or through a
proxy, and uses a fixed, certificate-verified HTTPS DoH endpoint with fixed
bootstrap addresses; it is empty by default, so the system resolver and every
other source keep their existing behaviour. Only cover image hostnames are sent
to that provider — never URL paths, queries, referers, or cookies. If the
provider is unreachable, cover fetches fail closed with a generic error; every
non-cover source, and the global system resolver outside cover fetching, is
unaffected.

Supported application variables:

```text
MGB_CONFIG
MGB_DATA_DIR
MGB_LISTEN
MGB_LOG_LEVEL
MGB_AUTH_USER
MGB_AUTH_PASSWORD
MGB_MASTER_KEY
MGB_DATABASE_URL
MGB_DB_HOST
MGB_DB_PORT
MGB_DB_NAME
MGB_DB_USER
MGB_DB_PASSWORD
MGB_DB_SSLMODE
MGB_PROXY_URL
MGB_NO_PROXY
MGB_PROXY_CONNECT_TIMEOUT
MGB_PROXY_REQUEST_TIMEOUT
MGB_PROXY_LOCK
MGB_COVER_PROXY_DNS
MGB_FLARESOLVERR_URL
MGB_FLARESOLVERR_ENABLED
MGB_FLARESOLVERR_TIMEOUT
MGB_SEHUATANG_BASE_URL
MGB_SEHUATANG_COOKIE
MGB_QB_URL
MGB_QB_USERNAME
MGB_QB_PASSWORD
MGB_QB_SAVE_ROOT
MGB_CD2_URL
MGB_CD2_AUTH_MODE
MGB_CD2_TOKEN
MGB_CD2_USERNAME
MGB_CD2_PASSWORD
MGB_CD2_SAVE_DIR
MGB_AVFAN_COOKIE
MGB_AVFAN_AUTO_SYNC
MGB_AVFAN_SYNC_INTERVAL_MINUTES
MGB_JAVDB_ENABLED
MGB_JAVDB_DISCOVERY
MGB_JAVDB_METADATA
MGB_JAVDB_RANKING
MGB_JAVDB_BASE_URL
MGB_JAVDB_COOKIE
MGB_JAVDB_MIN_INTERVAL_SECONDS
MGB_JAVDB_HOURLY_LIMIT
MGB_JAVDB_APP_ENABLED
MGB_JAVDB_APP_BASE_URL
MGB_JAVDB_API_KEY
MGB_JAVDB_API_USERNAME
MGB_JAVDB_API_PASSWORD
MGB_EMBY_ENABLED
MGB_EMBY_URL
MGB_EMBY_API_KEY
MGB_EMBY_USER_ID
MGB_EMBY_WEBHOOK_TOKEN
MGB_EMBY_AUTO_SYNC
MGB_EMBY_SYNC_INTERVAL_MINUTES
MGB_TELEGRAM_ENABLED
MGB_TELEGRAM_BOT_TOKEN
MGB_TELEGRAM_CHAT_ID
MGB_TELEGRAM_ALLOWED_USER_IDS
MGB_TELEGRAM_BASE_URL
MGB_TELEGRAM_ALLOWED_CHAT_IDS
MGB_TELEGRAM_IMPORT_ENABLED
MGB_TELEGRAM_AUTO_IMPORT
MGB_TELEGRAM_IMPORT_MAX_BYTES
MGB_COVER_AUTO_REPAIR
MGB_COVER_REPAIR_INTERVAL_MINUTES
MGB_COVER_REPAIR_LIMIT
MGB_PUSH_AUTO_ON_IMPORT
MGB_PUSH_AUTO_IMPORT_LIMIT
MGB_PUSH_AUTO_ON_EMBY
MGB_ARCHIVE_AUTO_EXTRACT
MGB_ARCHIVE_EXTRACT_INTERVAL_MINUTES
MGB_ARCHIVE_EXTRACT_MIN_AGE_SECONDS
MGB_ARCHIVE_EXTRACT_MAX_TOTAL_BYTES
MGB_ARCHIVE_EXTRACT_PASSWORDS
```

`MGB_DATABASE_URL` is a complete `postgres://` or `postgresql://` URL and wins
over the structured `MGB_DB_*` variables. Otherwise the structured variables are
used with defaults `MGB_DB_HOST=127.0.0.1`, `MGB_DB_PORT=5432`, `MGB_DB_NAME=mgb`,
`MGB_DB_USER=mgb`, `MGB_DB_SSLMODE=disable`. Passwords are escaped with
`net/url`, so `@ : / ? #` are safe. For any non-local database set
`MGB_DB_SSLMODE=require` or `verify-full`; do not rely on the libpq default.
All CLI output and logs show only a redacted DSN (`postgres://user:xxxxx@...`).

`HTTP_PROXY`, `HTTPS_PROXY`, and `NO_PROXY` are accepted as fallbacks.
Application-specific variables win over standard variables for the same field;
setting only an MGB timeout does not suppress a standard proxy URL.

Runtime integration and proxy credentials are encrypted with AES-256-GCM in the
`settings` table. If
`MGB_MASTER_KEY` is not set, the service creates `master.key` with mode `0600`
inside the data directory. Proxy URLs returned by the API are always redacted.
Saving runtime settings hot-swaps source transports and the request timeout for
subsequent requests without restarting `mgbd`; in-flight requests retain their
previous snapshot, including every retry attempt in the same logical fetch.

CloudDrive2 accepts two credential styles, selected with `MGB_CD2_AUTH_MODE` or
the management UI:

- `token` (default): a long-lived API token created in the CloudDrive2 UI, which
  can be scoped to a single root folder.
- `password`: the CloudDrive2 account e-mail and password, exchanged for a JWT
  through the public `GetToken` RPC. The token is cached, renewed before it
  expires, and re-requested once if CloudDrive2 rejects it. Accounts with
  two-factor authentication cannot use this mode because `GetToken` requires a
  TOTP code.

Either way the save folder must already exist inside CloudDrive2; a missing or
out-of-scope folder now fails the connection test with
`CloudDrive2 folder <path> does not exist or is not visible to these credentials`.

The management UI never renders saved cookies, passwords, API tokens, full
magnet/ED2K URIs, or torrent payloads. Secret fields left blank keep the
existing encrypted value. A copied link is fetched only on demand and the API
response is marked `Cache-Control: no-store`.

`mgbd proxy reset` removes the database override and restores bootstrap
configuration, including when the encrypted runtime setting is corrupt.

## Automation and APIs

The built-in scheduler runs Emby sync, due subscriptions, due forum capture
plans, delivery refresh and optional cover repair. Forum capture plans support
fixed intervals or five-field cron expressions in an explicit IANA timezone.
It assumes one `mgbd` process; there is no PostgreSQL leader election.

Key API groups:

- `/api/imports` and `/api/imports/upload` for resource CSV jobs;
- `/api/tasks/{id}/logs` for a task's execution timeline and status;
- `/api/sehuatang/results?summary=0` for paginated pool items without global
  aggregates, and `/api/sehuatang/summary` for pool statistics and facets;
- `/api/exchange/export?source=sehuatang|x1080&format=zip` for source-scoped
  Sehuatang or x1080 export;
- `/api/subscriptions`, `/api/subscription-runs` for ranking/search/forum
  subscriptions;
- `/api/push-rules`, `/api/push-runs`, `/api/movies/{id}/push` for rule
  preview/apply/audit;
- `/api/emby/*` for library coverage;
- `/api/sehuatang/results` for the captured-post gallery and its source stats;
- `/api/collection-plans` and `/api/collection-plan-runs` for recurring forum
  capture (page range, fixed interval or cron schedule, include/exclude
  keywords, pause and history);
- `/api/archive/rules`, `/api/archive/runs`, `/api/archive/extract` for
  automatic archive extraction;
- `/api/exchange/export|import|import/upload` for JSON/ZIP exchange;
- `/api/recommendations` and `/api/movies/{id}/view` for recommendations.
  Each entry keeps the previous fields (`movie`, `score`, `reasons`,
  `ranking_score`, `last_ranked_at`) and adds `reason` (one display line) and
  `has_deliverable_resource`. Raw delivery records, links and target details are
  never exposed;
- `/api/javdb/search`, `/api/movies/{id}/enrich/javdb`,
  `/api/movies/{id}/javdb/magnets`, `/api/movies/{id}/javdb/deliver`, and
  `/api/javdb/rankings/latest|sync` for optional JavDB.

Telegram bot commands are `/status`, `/search`, `/push`, `/sub`,
`/subscriptions`, `/import`, and `/cancel`.

The bot can also import an x1080/MOMO CSV that a user forwards or sends to a
private chat, group, or supergroup. The file name must end in `.csv`
(case-insensitive). Everything else is ignored, and a non-CSV attachment in a
group without an explicit command gets no reply.

Import access is stricter than the read-only commands:

- `MGB_TELEGRAM_ALLOWED_USER_IDS` must be non-empty. An empty user allow-list
  keeps `/status`, `/search`, `/push`, and subscriptions usable but rejects
  every CSV import.
- Group and supergroup imports require the chat id in
  `MGB_TELEGRAM_ALLOWED_CHAT_IDS`. When that list is set, private chats must
  also match it.
- `MGB_TELEGRAM_IMPORT_ENABLED` (default `true`) gates the import feature
  without disabling the rest of the bot.
- `MGB_TELEGRAM_IMPORT_MAX_BYTES` (default `20971520`, 20 MiB) is a hard limit
  checked before and after download. The official Bot API generally limits
  `getFile` downloads to about 20 MB; only a self-hosted Bot API can serve
  larger files. Increase the value only when the Bot API supports it. The
  maximum accepted value is `67108864` (64 MiB); larger values are rejected at
  startup, because the fetcher reads every response body into memory.

With the default `MGB_TELEGRAM_AUTO_IMPORT=false`, the bot replies with the file
name and size and waits for `/import` in the same chat (or a reply to that
confirmation). `/cancel` drops the newest pending file. Set
`MGB_TELEGRAM_AUTO_IMPORT=true` to download and start the import as soon as a
valid `.csv` arrives. The import reuses the existing x1080 CSV pipeline, writes
the upload to `data/imports` with mode `0600`, validates the header, removes the
temporary file when the task ends, and posts the row/resource/movie/ED2K
statistics back to the chat. A repeated `file_unique_id` is reported as
in-flight or already imported instead of being downloaded again.

For groups, the bot only receives file messages when either BotFather
`/setprivacy` has disabled privacy mode or the bot has been added as a group
administrator.

## Offline tests

```bash
docker compose -f compose.test.yaml up -d --wait
export MGB_TEST_DATABASE_URL='postgres://mgb:mgb@127.0.0.1:55432/mgb_test?sslmode=disable'
go test -count=1 ./...
go test -race -count=1 ./...
go vet ./...
go build ./cmd/mgbd
```

All database tests run against a real PostgreSQL 17 instance. Each test creates
its own schema (`test_<timestamp>_<random>`) and drops it on cleanup, so tests
never share table data. There are no SQLite test doubles and no skipped
PostgreSQL tests. Tests also use local fixtures, `httptest.Server`, an offline
HTTP/CONNECT fake proxy, an offline SOCKS5 server, and a fake qBittorrent
endpoint. They do not access real sites or real delivery services.

The five AVFan fixtures live under `testdata/avfan/`. Anonymous CSRF values,
direct and URL-encoded magnet links, Cloudflare/Sentry/Google Analytics
telemetry, and one signed video content URL were replaced with inert
placeholders before delivery; the surrounding DOM used by the parser is
unchanged. A fixture scan test rejects live magnet/ED2K URIs, encoded BitTorrent
hashes, third-party telemetry identifiers, and the removed signed URL.

Fixture note: the supplied `search.html` is a `PNME-290` result page rather than
an `EBWH-361` result page. Tests verify the search request URL and record the
actual fixture code without fabricating a replacement page. `EBWH-361` detail
coverage comes from `detail.html`.

SeHuaTang fixtures live under `testdata/sehuatang/`. Their manifest uses an
invalid base host, inert resource identifiers, synthetic authors and content,
and a local bencoded torrent attachment. The role inventory records the retained
DOM selectors and every substitution.

## Safety boundaries

- Dry-run never creates delivery jobs, writes matches, or calls qBittorrent.
- ED2K is never submitted to qBittorrent. CloudDrive2 receives ED2K only through
  its offline-link API, with hash-based deduplication.
- Candidate matching deduplicates overlapping infohash, ED2K, torrent SHA-1,
  and URI identities, while delivery keys prefer the hash appropriate to the
  asset type.
- qBittorrent uses its own direct transport; global source proxy changes do not
  re-route delivery traffic.
- Login-expired, unauthorized, challenge, and rate-limit pages fail closed and
  never create posts, resources, or jobs.
- Proxy or fetch failures return errors instead of silently falling back to
  direct connections.
- Exchange ZIPs reject traversal, symlinks, duplicate attachments, oversized
  members, oversized payloads, and archives whose total expanded size exceeds
  the configured safety limit.
- Credentials, cookies, tokens, proxy userinfo, torrent bytes, and full resource
  URIs are not logged or exported in list APIs.
