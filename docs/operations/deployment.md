# 部署与发布

> 完整的 `config.yaml` 参数说明与跨引擎对象存储迁移步骤已拆分至 [配置文件与存储迁移参考](configuration.md)。

## 1. 环境要求

| 依赖 | 建议版本 | 必需性 | 说明 |
|---|---:|---|---|
| Go | 见根目录 go.mod | 必需 | 当前 toolchain 为 1.26.8；后端构建使用该版本。 |
| Node.js | 20+ | 前端构建必需 | `www` 使用 Vite 7 和 React 19。 |
| MySQL/MariaDB | MySQL 5.7+ / MariaDB 10.3+ | 必需 | 主业务数据库。 |
| Redis | 6.0+ | release 构建必需 | refresh token、登录失败和注册/验证码保护存储；development/test 构建不可用时可降级到内存。 |
| MinIO | 兼容 minio-go/v7 | 可选 | 对象存储；也可改用本地磁盘（`Storage.Driver=local`）。 |
| Keycloak | 可选 | 可选 | SSO 登录。 |

## Docker Compose 快速部署（Linux）

仓库根目录的 `compose.yaml` 提供 DraARL、MySQL、Redis 和 MinIO 的完整
单机部署。DraARL 镜像使用多阶段构建，最终镜像包含静态 Go 二进制、证书、
时区数据、配置生成工具及固定版本的 ffmpeg/ffprobe，并以非 root 用户运行。

```bash
cp .env.example .env
```

部署前必须修改 `.env` 中的 MySQL、Redis、MinIO 密码，并核对：

- `DRAARL_PUBLIC_URL`：浏览器访问 DraARL 的 Origin，例如
  `https://radio.example.com`。
- `DRAARL_MINIO_ENDPOINT`：DraARL 容器和浏览器都可以直接访问的 MinIO 已发布地址
  `host:port` 或反代域名；不要填写 Compose 内部服务名 `minio:9000`。
- `DRAARL_MINIO_USE_SSL`：上述已发布地址是否使用 HTTPS。
- `DRAARL_HTTP_PORT`、`DRAARL_UDP_PORT`：宿主机发布端口。
- `DRAARL_BROADCAST_ENABLED`：自动播报部署级硬开关，默认 `false`；由负责接入射频
  设备的台站管理员按其设备管理责任显式启用。
- `DRAARL_GO_PROXY`：仅影响镜像构建时的 Go 模块下载；默认使用官方代理，所在
  网络无法访问时可改为可信的兼容代理。

启动并检查健康状态：

```bash
docker compose up -d --build
docker compose ps
curl -fsS http://127.0.0.1:${DRAARL_HTTP_PORT:-9000}/healthz
docker compose logs draarl
```

首次启动过程如下：

1. MySQL、Redis、MinIO 分别通过健康检查。
2. DraARL 入口脚本在 `draarl-config` 命名卷中生成一次
   `/var/lib/draarl/config.yaml`；未显式提供的 JWT/AES 密钥使用系统随机源生成。
3. 默认携带 `-auto-migrate` 初始化或升级结构；旧版 `minio` 驱动会在桶不存在时
   创建 MinIO bucket，并输出首次管理员凭据。
4. 后续重启复用同一配置和全部数据卷，不会重新生成密钥。

DraARL 容器使用只读根文件系统，临时转码只允许写入 64 MiB、`noexec/nosuid`
的 `/tmp`。Docker 健康检查除请求 `/healthz` 外，还会用 60ms 的 16kHz 单声道
PCM 实际编码 Opus 并通过 ffprobe 校验输出；因此容器显示 `healthy` 时也证明自动
播报转码工具链可用。

Compose 默认将 MinIO 设为 `MINIO_BROWSER=off`，只发布 9000 S3 API 端口，
不启动或发布 9001 Web Console。DraARL 不会修改 bucket policy；安装包、固件和
其他对象都通过短期预签名 URL 访问，桶应始终保持私有。前端静态资源由 DraARL
主程序直接提供，不写入对象存储。

`DRAARL_AUTO_MIGRATE=false` 可关闭后续容器启动时的显式迁移；完全空库仍会按
DraARL 的空库规则自动初始化。Compose 环境变量只负责首次生成配置，已有配置
不会被重写，包括 `DRAARL_BROADCAST_ENABLED`。需要修改完整配置时可导出、编辑
并放回命名卷：

```bash
docker compose cp draarl:/var/lib/draarl/config.yaml ./config.yaml
# 编辑 config.yaml
docker compose cp ./config.yaml draarl:/var/lib/draarl/config.yaml
docker compose restart draarl
```

`docker compose down` 保留数据；`docker compose down -v` 会删除数据库、Redis、
MinIO 和 DraARL 配置卷，仅限明确需要清空部署时使用。生产升级前应备份命名卷，
并在宿主机按需要提高 UDP `rmem_max`/`wmem_max`，容器不能突破宿主机内核上限。

## 2. 创建数据库

```sql
CREATE DATABASE draarl CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
```

建议为 DraARL 单独创建数据库账号，并只授予该数据库所需权限。

## 3. 配置文件

默认配置文件为 `config.yaml`。如果命令行未指定 `-c`，程序会在可执行文件所在目录查找 `config.yaml`。

```bash
cp config.yaml.example config.yaml
```

Windows：

```powershell
Copy-Item config.yaml.example config.yaml
```

所有字段含义、`Storage` 命名 profile、Redis、SSO、互联与自动播报参数请查阅 [配置文件与存储迁移参考](configuration.md)。

## 4. 后端运行

```bash
go mod download
go build -o draarl ./cmd/draarl
./draarl -c config.yaml
```

常用启动参数：

| 参数 | 说明 |
|---|---|
| `-c <path>` | 指定配置文件。 |
| `-v` | 打印版本信息。 |
| `-p json` | 打印关键配置。 |
| `-auto-migrate` | 显式创建或升级数据库结构；目标数据库完全没有表时，省略该参数也会自动初始化。 |
| `-reset-admin-pass <password>` | 重置管理员密码。 |
| `-migrate-storage <from:to>` | 跨存储驱动或 profile 迁移对象（如 `minio:local` 或 `minio-prod:r2-prod`），纯命令行，不启动主服务。 |
| `-migrate-dry-run` | 配合 `-migrate-storage`，仅统计迁移计划，不实际写入。 |
| `-migrate-delete-source` | 配合 `-migrate-storage`，迁移并校验成功后删除源端对象（默认保留）。 |
| `-migrate-max-bytes-per-second` | 配合 `-migrate-storage`，限制所有迁移 worker 合计读取源端的速率（字节/秒；默认 `0` 不限速）。 |

## 5. 数据库迁移

当目标数据库完全没有表时，普通启动会自动执行 GORM 迁移并初始化表结构：

```bash
./draarl -c config.yaml
```

只要数据库中已经存在任意一张表，普通启动就不会修改数据库结构。创建缺失表、升级已有结构或清理遗留字段时，必须显式传入 `-auto-migrate`：

```bash
./draarl -c config.yaml -auto-migrate
```

群组自身呼号和设备准入白名单停用后，普通启动会直接忽略历史
`public_groups.call_sign`、`public_groups.allow_callsign_ssid` 列；显式执行
`-auto-migrate` 时会删除遗留列。表或列已经不存在时会安全跳过。
如果准入白名单列仍有非空配置，迁移会中止并要求先人工确认清理，避免静默丢失数据。

自动迁移会：

- 清理部分重复或孤儿数据。
- 自动创建/更新核心表结构。
- 建立级联外键约束。
- 确保 `users.callsign`、`devices(owner_id, ssid)` 等唯一索引。
- 删除 `group_members` 历史设备级字段。

生产环境首次升级前建议备份数据库。

历史 `v1.1.5-alpha1` 的 Type 0 首次上线资料见[历史升级说明](../releases/upgrade-v1.1.5-alpha1.md)。
从更早版本升级到 `v2.0.0-alpha3` 时，幽灵多端、频道消息和投递快照迁移见[历史升级说明](../releases/upgrade-v2.0.0-alpha3.md)。

## 6. 管理员初始化

首次启动时，如果数据库中不存在名为 `admin` 的用户，程序会创建默认管理员并在日志输出随机密码。该用户：

- 用户名：`admin`
- 角色：`admin`
- 审核状态：已通过

重置管理员密码：

```bash
./draarl -c config.yaml -reset-admin-pass "NewPassword123"
```

## 7. 前端开发运行

```bash
cd www
npm install
npm run dev
```

当前 `vite.config.ts` 中开发服务器端口为 `9001`，并将 `/api` 代理到 `http://localhost:9002`。如果后端 Web 端口不是 `9002`，需要调整开发环境的 API 地址或代理配置。

## 8. 发布构建

Unix/macOS/Linux：

```bash
./build.sh v1.2.3
```

Windows：

```powershell
.\build.bat v1.2.3
```

发布脚本流程：

1. 清理旧产物。
2. 构建 `www/dist`。
3. 将前端产物复制到 `internal/server/web/dist`。
4. 使用 `-tags=embed` 构建后端，将前端嵌入二进制。
5. 清理临时嵌入目录。

发布模式下，Go 二进制可同时提供 API 和前端页面。非 `embed` 构建只提供 API，访问前端路由会返回 `frontend not embedded, build with -tags=embed`。

## 9. 相关 API

| Method | Path | Auth | 说明 |
|---|---|---|---|
| GET | `/api/platform/info` | Public | 平台信息。 |
| GET | `/api/platform/totalstats` | Public | 平台统计。 |
| GET | `/api/config/public` | Public | 公开站点配置。 |
| GET | `/api/config/category/:category` | JWT | 分类配置读取。 |
| GET | `/api/config/all` | Admin | 全部配置。 |


## 10. 生产容量与连接预算

数据库默认每个池 MaxOpenConns=25、MaxIdleConns=5、MaxLifetime=300 秒、MaxIdleTime=30 秒。当前中心同时有 GORM 池和 legacy database/sql 池，配置应用到两者；估算连接预算时按两份计算，并为迁移、备份与运维连接留余量。例如 2 个中心各 25×2，共可能占用 100 个连接。根据真实池等待和数据库负载调整，不能只增加上限。

观察 `/metrics` 中 GORM 的 connections_open/in_use/idle、pool_wait_total/pool_wait_seconds_total 和独立 legacy 池指标。持续等待且数据库 CPU/IO 已饱和时，先查慢查询、索引与请求量。设备列表缓存有效期 30 秒，详情 5 分钟；分页、owner、关键词、群组、在线状态参与缓存键，更新触发失效。当前 L1 缓存属于单中心进程，多实例不共享失效事件。

UDP 接收/发送缓冲应结合启动日志、系统实际 SO_RCVBUF/SO_SNDBUF、队列丢包和帧年龄观察；先建立微基准，再用接近真实收发比例的设备压力测试做容量决策。后台认证、转码、存储和广播也会占用 CPU/连接，需共同预留。

## 11. 高可用部署边界

中心在内存中维护设备会话、路由与 L1 缓存，不支持将多个独立中心当成无状态 HTTP 副本共享一个数据库。推荐一个活动中心配合故障恢复实例；故障切换先隔离旧中心，确认它停止接收和写入，再恢复新中心并等待设备重认证。多个站点使用既有中心互联，每个站点有独立数据库和稳定 CenterID。

Redis 可独立部署并开启持久化/故障恢复，MySQL 使用受支持的备份与复制方案。配置当前只接受一个 Redis Host/Port，没有 Sentinel/Cluster 自动发现；需要高可用时使用能保持该接口语义的受控访问入口。HTTP 反代需转发 WebSocket 并正确设置 HTTPTrustedProxyCIDRs。UDP 使用 socket 对端地址，旧 PROXY v2 及其选项均忽略，无须先修改旧配置文件。

## 12. 备份、升级和镜像维护

数据库、对象/本地存储、JWT/AES 密钥、站点配置与发布镜像摘要应作为配套备份。停止写入后做一致性快照；数据库使用一致性逻辑备份或经过验证的物理备份，不能直接复制正在写入的数据目录。恢复到新环境先检验行数/外键、空群组设备、登录、文件下载和 UDP/WS，再切入口。具体迁移及回退见 [数据库迁移与回退](database-migrations.md)。

Compose 默认构建三个维护镜像：MySQL 8.4.13 保留官方 server/entrypoint、更新发行版包、以 Go 1.27.5 重建上游 gosu，并移除服务不使用的 mysql-shell/Python 工具树；Redis 7.4.12 使用 Alpine 并更新系统包；MinIO 从上游 RELEASE.2025-10-15T17-29-55Z 安全版本源码构建，更新指定 Go 依赖。版本及仍存公告见仓库归档 `docs/archive/todo-validation-2026-11-07.md`。`docker compose build --pull` 会重新获取发行版修复，发布时保存镜像摘要和扫描报告；构建并非字节级可复现，应保存实际构建产物用于回退。

MinIO 新镜像以 UID/GID 10001 运行。新卷继承镜像目录权限；已有卷升级前停写、离线备份并检查所有权，在隔离副本上确认该 UID 可读写后再迁移。需要修正所有权时仅针对已确认的 MinIO 数据卷执行，不能对未核实的宿主目录递归操作。保持旧镜像与升级前数据快照，回退时先停新实例；不要并发挂载同一卷。保留源码、许可证和改动说明，按所用版本的 AGPL 义务分发。

存储镜像可通过 DRAARL_MYSQL_IMAGE/DRAARL_REDIS_IMAGE/DRAARL_MINIO_IMAGE 指定已验证的自建镜像。与上游相比，MySQL 镜像不再附带 mysqlsh；管理工作站可另外安装对应上游客户端，不影响 mysql/mysqladmin 与服务协议。
