# SECAR 单机部署

这套部署面向单实例、单机运行：

```text
Browser / API client
        |
  mgbd :8080            non-root, read-only root filesystem
        |
  postgres :5432        PostgreSQL 17, pg_data volume
```

应用直接提供 HTTP 服务。管理台位于 `/`，高级代理设置位于
`/settings/proxy`。Compose 强制要求 `MGB_AUTH_USER` / `MGB_AUTH_PASSWORD`
登录账号；未登录时首页会显示登录卡片，登录一次后 Cookie 会话保持 30 天。
默认只绑定宿主机回环地址 `127.0.0.1:18088`。

## 1. 前置条件

- Docker Engine 24+ 或 Docker Desktop
- Docker Compose v2
- 至少 1 CPU、1 GB 内存（PostgreSQL + mgbd）
- 两个持久化 Docker 数据卷：`mgb-light-pg-data` 和 `mgb-light-data`

迁移到 PostgreSQL 后仍然只运行一个 `mgbd` 实例。AVFan 自动更新、任务管理
和投递都在进程内，数据库不提供 leader election 或分布式调度。不要对
`mgbd` 做多副本水平扩容。

## 2. 准备配置

```bash
cp .env.example .env
openssl rand -base64 32
```

编辑 `.env`：

```dotenv
MGB_AUTH_USER=admin
MGB_AUTH_PASSWORD=<粘贴生成的随机密码>
POSTGRES_DB=mgb
POSTGRES_USER=mgb
POSTGRES_PASSWORD=<粘贴生成的随机密码>
MGB_DB_SSLMODE=disable
```

`MGB_AUTH_PASSWORD` 或 `POSTGRES_PASSWORD` 为空时 Compose 会拒绝启动。
`MGB_DB_HOST=postgres` 是 Compose 内部地址；宿主机上直接运行 CLI 时使用
`127.0.0.1:5432` 或完整 `MGB_DATABASE_URL`。如果数据库不在本 Compose 内
（例如托管 PostgreSQL），请设置完整 `MGB_DATABASE_URL`，并把
`MGB_DB_SSLMODE` 设为 `require` 或 `verify-full`；这种外部数据库必须使用
它自己的备份机制，`deploy/backup.sh` 会拒绝执行。

真实 Cookie、qBittorrent 密码和代理凭据只放在未跟踪的 `.env` 或部署平台的
Secret 中。

如果 qBittorrent 运行在 Docker 宿主机上，容器内通常使用：

```dotenv
MGB_QB_URL=http://host.docker.internal:8080
MGB_QB_SAVE_ROOT=/downloads
```

`MGB_QB_SAVE_ROOT` 必须是 **qBittorrent 容器内可见**的路径，不是 mgbd
容器内路径。mgbd 只通过 qB API 提交任务，不读取下载文件。

CloudDrive2 使用官方 gRPC 接口，默认 HTTP gRPC 端口是 `19798`：

```dotenv
MGB_CD2_URL=http://host.docker.internal:19798
MGB_CD2_TOKEN=<CloudDrive2 API Token>
# 或者用账号密码登录（二选一，MGB_CD2_AUTH_MODE=password）
# MGB_CD2_AUTH_MODE=password
# MGB_CD2_USERNAME=<CloudDrive2 登录邮箱>
# MGB_CD2_PASSWORD=<CloudDrive2 登录密码>
MGB_CD2_SAVE_DIR=/115/Downloads
```

`MGB_CD2_SAVE_DIR` 是 CloudDrive2 端可见的绝对目录。部署后也可以直接在
管理台“设置”里填写，数据库中的加密运行配置优先于 `.env` 引导值。

AVFan 自动榜单默认开启，每 30 分钟更新四类榜单。可在管理台关闭或修改：

```dotenv
MGB_AVFAN_AUTO_SYNC=true
MGB_AVFAN_SYNC_INTERVAL_MINUTES=30
```

如果来源请求需要宿主机代理：

```dotenv
MGB_PROXY_URL=http://host.docker.internal:7890
```

不要填写 `http://127.0.0.1:7890`；在容器里 `127.0.0.1` 指向 mgbd 容器自身。

### 资源占用

单机 Compose 默认使用以下配置，均可通过 `.env` 覆盖。

| 容器 | 默认配置 | 调整项 |
| --- | --- | --- |
| PostgreSQL | 256 MiB 容器上限，16 MiB 共享缓冲，24 个连接，关闭并行工作进程和 JIT | `MGB_POSTGRES_MEM_LIMIT`、`MGB_POSTGRES_SHARED_BUFFERS`、`MGB_POSTGRES_MAX_CONNECTIONS`、`MGB_POSTGRES_PARALLEL_WORKERS` |
| mgbd | 96 MiB Go 内存软目标，Go 并行度 2，容器无硬上限 | `MGB_APP_GO_MEM_LIMIT`、`MGB_APP_GO_MAX_PROCS`、`MGB_APP_MEM_LIMIT` |

Go 软目标由垃圾回收器调节。大批量交换导入、导出和外部解压进程可使
mgbd 容器超过 96 MiB。若为 NAS 设置 `MGB_APP_MEM_LIMIT`，请用实际最大
批量任务验证余量；达到容器上限时，Docker 可能终止进程。PostgreSQL 的
低内存配置可能使大查询增加临时磁盘 I/O；可按需提高对应容器上限和
`.env.example` 中的查询或维护内存参数。外部数据库需在其服务端单独配置。
如果不需要自动更新榜单，在管理台关闭 AVFan 自动同步可减少后台采集；
已有部署的管理台设置优先于 `.env`。

已有部署可在保留现有 `.env`、Compose 项目名和数据卷配置的情况下，
沿用相同的 Compose 文件组合，更新项目文件并执行 `docker compose up -d --build --remove-orphans`，移除旧代理容器并将原 HTTP 端口交给 mgbd。若旧代理负责 HTTPS，升级前请先在宿主机反向代理配置域名与证书。这会重建配置有变的
容器，期间服务会短暂中断。首次升级还会重建采集搜索索引，已有大量采集
记录时请为启动预留时间。用 `docker compose stats --no-stream` 分别查看
空闲及采集、导入或导出期间的内存与 CPU。

## 3. 启动和验证

```bash
docker compose config -q
docker compose up -d --build
docker compose ps
```

`postgres` 和 `mgbd` 都应显示 `healthy`。`mgbd` 通过
`depends_on: postgres: condition: service_healthy` 等待数据库就绪后才启动。
应用容器健康检查会使用 `MGB_AUTH_USER` / `MGB_AUTH_PASSWORD` 请求
`/healthz`，因此能同时验证 HTTP 服务、数据库连接和迁移状态。

验证入口：

```bash
curl -i http://127.0.0.1:18088/healthz
curl -fsS -u "$MGB_AUTH_USER:$MGB_AUTH_PASSWORD" \
  http://127.0.0.1:18088/healthz
docker inspect --format '{{.State.Health.Status}}' \
  "$(docker compose ps -q mgbd)"
```

第一条请求应返回 `401`（JSON，不再触发浏览器登录弹窗），证明访问控制生效；
第二条应返回 `status: ok` 及当前 `migration` 版本。脚本和健康检查仍可
使用 HTTP Basic Auth，浏览器则使用登录页 Cookie 会话。管理台与代理设置页位于：

```text
http://127.0.0.1:18088/
http://127.0.0.1:18088/settings/proxy
```

首次打开管理台后，建议按顺序完成：

1. 在“设置”确认 AVFan 地址并决定是否开启自动榜单；
2. 填写 AVFan 完整 Cookie（请求头里的 `sess_af` + `remember_token`，
   只复制 `sess_af` 不足以登录）；
3. 填写 qBittorrent API 地址、账号、密码和容器内保存目录；
4. 如使用 CloudDrive2，填写 gRPC 地址、API Token 和远端目录；
5. 使用“测试连接”验证 qBittorrent / CD2，再运行一次 AVFan 榜单更新；
6. 运行 1 页 SeHuaTang 采集，回到“搜索”按番号查找并在详情中投递。

查看日志：

```bash
docker compose logs --tail=100 postgres mgbd
```

## 4. 网络、反向代理和 HTTPS

mgbd 直接提供 HTTP，默认只监听宿主机回环地址。

如果本机以外需要直接访问，先把 `MGB_BIND_ADDR` 改成 `0.0.0.0`，并配置
主机防火墙。不要在不可信网络上直接暴露 HTTP。

如果已有 Nginx、Traefik、Cloudflare Tunnel 或 NAS 反向代理，保持默认
`MGB_BIND_ADDR=127.0.0.1`，让上游访问
`http://127.0.0.1:18088` 即可。上游必须保留 `Host`、`X-Forwarded-For` 和
`X-Forwarded-Proto`。

## 5. 数据持久化

以下两个卷由 Compose 管理：

```text
mgb-light-pg-data       PostgreSQL 17 PGDATA
mgb-light-data          /data: master.key (旧 mgb.db 仅作回滚保留)
```

查看位置：

```bash
docker volume inspect mgb-light-pg-data
docker compose exec postgres psql -U mgb -d mgb -c 'select version();'
docker compose exec mgbd ls -la /data
docker compose exec mgbd mgbd db stats
```

所有业务数据都在 PostgreSQL 中；`mgb-light-data` 只保存 `master.key`。
必须同时保留 PostgreSQL dump 和 `master.key`。只恢复数据库而丢失密钥时，
数据库中加密的资源 URI、payload、Cookie、Token、密码和代理配置将无法解密。
旧 `data/mgb.db` 只作为回滚凭据保留，不参与新版本运行，也不被自动导入。

`mgbd db stats` 输出的 `path` 是脱敏 DSN（密码固定为 `xxxxx`），
`journal_mode` 为 `postgresql`，`integrity_result` 为 `ok`。

不要用 `docker compose down -v`，除非确定要删除数据库和应用密钥。
普通停服使用 `docker compose down`，不要加 `-v`。

如果部署规范要求 **所有运行数据都必须位于 Compose 项目目录内**，使用绑定
挂载覆盖：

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

此时 `master.key` 位于 `./data/app`，PostgreSQL 数据位于
`./data/postgres`。Alpine 版 `postgres` 镜像以
UID/GID `70:70` 运行，绑定挂载的 `data/postgres` 必须归该用户所有（以
`docker compose exec postgres id postgres` 的实测值为准）。根文件系统是只读
的，`/tmp` 与 `/var/run/postgresql` 通过 tmpfs 提供；不要改成
`chmod 777`，也不要移除 `pg_data` 卷。

## 6. 备份

备份脚本不停止 `mgbd`：它用在线 `pg_dump -Fc` 获取一致快照，然后从
`mgbd` 数据卷导出 `master.key`。两者必须来自同一时间点的部署。

```bash
BACKUP_DIR=/absolute/path/to/secure-backups ./deploy/backup.sh
```

脚本通过 `docker compose exec -T postgres pg_dump` 执行，不依赖宿主机安装
PostgreSQL 客户端；必须在含 `.env` 的部署目录运行。如果
`MGB_DATABASE_URL` 或非 Compose 的 `MGB_DB_HOST` 指向外部数据库，脚本会
直接拒绝并提示使用外部数据库自身的备份机制。

每次备份生成：

```text
backups/mgb-light-<timestamp>/
  database.dump
  master.key
  manifest.txt
  SHA256SUMS
backups/mgb-light-<timestamp>.tar.gz
backups/mgb-light-<timestamp>.tar.gz.sha256
```

`manifest.txt` 只记录时间、Compose 项目、数据库名、PostgreSQL 版本、迁移
版本和格式，不包含密码、Token 或 Cookie。目录为 `0700`，文件为 `0600`。

如果使用第 5 节的绑定挂载部署，必须把 Compose 文件列表传给脚本，
否则脚本会操作默认命名卷：

```bash
COMPOSE_FILES="compose.yaml deploy/compose.bind.yaml" \
  BACKUP_DIR=/srv/secar/backups \
  ./deploy/backup.sh
```

脚本输出：

```text
mgb-light-YYYYMMDDTHHMMSSZ.tar.gz
mgb-light-YYYYMMDDTHHMMSSZ.tar.gz.sha256
```

备份包含 `master.key`，应按机密资料保存：至少 `0600`，离机前加密，并限制
备份目录访问。`.env` 不在归档内，应单独放入密码管理器或部署平台 Secret。

恢复前先为当前数据做一次新备份：

```bash
compose_files="compose.yaml deploy/compose.bind.yaml"
COMPOSE_FILES="$compose_files" ./deploy/backup.sh
COMPOSE_FILES="$compose_files" RESTORE_CONFIRM=replace-mgb-data \
  ./deploy/restore.sh \
  /srv/secar/backups/mgb-light-YYYYMMDDTHHMMSSZ.tar.gz
docker compose -f compose.yaml -f deploy/compose.bind.yaml ps
```

恢复脚本会：

1. 先做外部数据库拦截：如果 `MGB_DATABASE_URL` 或非 Compose 的
   `MGB_DB_HOST` 指向外部数据库，在解压归档、停止 `mgbd`、`dropdb` 之前
   直接以退出码 1 拒绝，错误写到 stderr；
2. 校验归档 tar 与 SHA256；
3. 停止 `mgbd`，避免恢复期间继续写入；
4. 终止该数据库现有连接后 `dropdb --force` + `createdb`；
5. 用 `pg_restore --no-owner --no-privileges` 恢复 `database.dump`；
6. 恢复 `master.key` 到 `mgb-light-data` 卷（权限 `0600`）；
7. 启动 `mgbd` 并等待 healthy，然后打印表计数。

不会删除整个 PostgreSQL 集群，只重建 `POSTGRES_DB` 指定的数据库。没有
`RESTORE_CONFIRM=replace-mgb-data` 时会拒绝执行。绑定挂载部署必须把同一组
Compose 文件传给恢复脚本：

```bash
COMPOSE_FILES="compose.yaml deploy/compose.bind.yaml" \
  RESTORE_CONFIRM=replace-mgb-data \
  ./deploy/restore.sh \
  /srv/secar/backups/mgb-light-YYYYMMDDTHHMMSSZ.tar.gz
```

## 7. 升级和回滚

升级前先做备份，然后：

```bash
docker compose build --pull
docker compose up -d
docker compose ps
docker compose logs --tail=100 mgbd
```

启动时 `serve` 会自动执行向前迁移。迁移没有自动回滚。需要回滚时，应使用
上一版本镜像，并同时恢复与该版本匹配的数据备份。

```dotenv
MGB_IMAGE=ghcr.io/allen0039/secar:previous
```

## 8. 常用命令

```bash
# 配置检查
docker compose config -q

# 重建并启动
docker compose up -d --build

# 查看状态和健康检查
docker compose ps

# 查看日志
docker compose logs -f --tail=100

# 在容器内执行 CLI
docker compose exec mgbd mgbd doctor
docker compose exec mgbd mgbd db stats
docker compose exec mgbd mgbd sync avfan --kind hot_24h

# 停止但保留卷
docker compose down

# 清空全部容器和卷（仅用于确认删除数据）
docker compose down -v
```
