# Supervisor 自动部署

Release 工作流先运行 `verify` 回归门禁（Go 单测/`go vet`/OpenAPI 校验、前端 lint/typecheck/test/audit 及部署脚本测试），全部通过后完成五个平台构建、校验文件上传和发布，再调用 `Deploy production` 工作流。GitHub runner 下载**本次 tag** 的 Linux AMD64 安装包，经受限 SSH 传到生产机；两端都校验 SHA256，不依赖 latest 指针，生产机无需直连 GitHub 下载大文件。alpha 预发布同样会自动部署。

部署仅提取程序文件，保留现有配置。每次更新按以下顺序执行：

1. 停服前检查配置文件可读、`$APP_DIR` 与 `$STATE_DIR` 磁盘剩余空间（默认 ≥ 200 MB），校验安装包 SHA256、程序版本与 `-migrate-only` 能力。
2. 若新程序支持 `-migrate-check` 与 `-schema-fingerprint`，在**不停服**状态下计算离线 schema 指纹并执行只读数据库预检：
   - 预检返回异常或不兼容版本（如库版本高于程序支持版本）时，直接终止部署，生产服务零中断。
   - 预检返回 `0`（无需迁移）且本地记录的 `schema-fingerprint` 与新程序一致（且未设置 `FORCE_MIGRATE=1`）时，跳过 `-migrate-only`。
   - 预检返回 `10`、指纹缺失/变化或旧版程序缺少 `-migrate-check` 时，标记本次部署需要执行迁移。
3. 原子备份旧程序到 `$STATE_DIR/server.previous`，停止指定的 Supervisor 程序并轮询确认状态进入 `STOPPED`/`EXITED`/`FATAL`。
4. 仅在需要迁移时运行 `-migrate-only`（完成后写入新的 `schema-fingerprint` 并清理超出保留数量的 `migration-*.log`）。数据库由宝塔定时备份，部署期间不额外导出 SQL。
5. 在同一文件系统内原子替换程序，由 Supervisor 启动，然后检查进程状态为 `RUNNING`、`/readyz` 返回 HTTP 200 且包含 `"status":"ok"`、以及 `/api/platform/info` 版本号匹配；首次就绪后等待 `HEALTH_STABILITY_DELAY`（默认 3 秒）再复检一次以拦截启动闪退。

**回滚策略**：
- 停服前校验/磁盘/预检失败：不停止旧服务，零停机终止。
- **未执行数据库迁移**但新程序启动失败或稳定性复检失败：自动将 `$STATE_DIR/server.previous` 原子恢复回 `$APP_DIR/server`，拉起旧服务并复核健康状态，不写入 `deployment-failed` 锁定文件。
- **已开始数据库迁移**后的失败：停止部署、保持服务停止并写入 `deployment-failed` 标记，保留旧程序和迁移日志；后续自动部署也会暂停。管理员核对数据库状态及程序版本、完成恢复后再清除标记，需要恢复数据库时使用宝塔备份。MySQL DDL 可能已经提交，因此迁移开始后不自动恢复数据库或启动旧程序。

重复部署相同且健康的程序会直接返回，不重复迁移或重启。部署脚本不保存 SSH 连接信息；主机、端口、用户名、私钥及主机公钥记录全部从 GitHub Environment Secrets 注入，由 GitHub 遮蔽日志中的实际值。`Deploy production` 工作流会把脱敏后的远端部署结果写入 `$GITHUB_STEP_SUMMARY`。

## 可选环境变量（`/etc/draarl-deploy.conf`）

| 变量 | 默认值 | 说明 |
|---|---|---|
| `MIN_FREE_MB` | `200` | `$APP_DIR` 与 `$STATE_DIR` 最低剩余磁盘空间（MB），设为 `0` 禁用检查 |
| `STOP_ATTEMPTS` / `STOP_INTERVAL` | `30` / `1` | 等待 Supervisor 确认停服的重试次数与间隔（秒） |
| `HEALTH_ATTEMPTS` / `HEALTH_INTERVAL` | `30` / `2` | 等待首次就绪的重试次数与间隔（秒） |
| `HEALTH_STABILITY_DELAY` | `3` | 首次就绪后的防闪退复检等待（秒），设为 `0` 禁用复检 |
| `MIGRATION_CHECK_TIMEOUT` | `60` | `-migrate-check` 只读预检超时（秒） |
| `MIGRATION_TIMEOUT` | `300` | `-migrate-only` 迁移超时（秒） |
| `MIGRATION_LOG_KEEP` | `20` | 保留最新 `migration-*.log` 日志数量，设为 `0` 不清理 |
| `FORCE_MIGRATE` | `0` | 设为 `1` 时强制执行 `-migrate-only` |

## 生产机准备

由管理员安装下列文件，全部由 root 持有：

| 仓库文件 | 服务器路径 | 权限 |
|---|---|---|
| `deploy.sh` | `/usr/local/sbin/draarl-deploy` | `0755` |
| `ssh-entrypoint.sh` | `/usr/local/libexec/draarl-deploy-ssh` | `0755` |
| `production.conf.example` | `/etc/draarl-deploy.conf` | `0600` |

如果生产机已完成初始部署、仅需升级部署脚本（`ssh-entrypoint.sh`、sudoers、GitHub Secrets 均无需修改），由 root 更新 `/usr/local/sbin/draarl-deploy` 即可：

```sh
sudo install -o root -g root -m 0755 deploy/supervisor/deploy.sh /usr/local/sbin/draarl-deploy
```

仓库配置仅包含示例路径。按实际情况在生产机填写程序目录、Supervisor 路径和程序名、HTTP 地址，实际生产配置不提交到仓库。部署账户使用独立 SSH 密钥，其 `authorized_keys` 必须限制为：

```text
restrict,command="/usr/local/libexec/draarl-deploy-ssh" ssh-ed25519 PUBLIC_KEY draarl-production
```

在 `/etc/sudoers.d/draarl-deploy` 配置并用 `visudo -cf` 校验：

```sudoers
DEPLOY_USER ALL=(root) NOPASSWD: /usr/local/sbin/draarl-deploy *
```

将示例中的 `DEPLOY_USER` 替换为实际部署账户；不要将该值提交到仓库。该密钥仅能向固定的部署程序传入版本号，不能开启终端、执行其他 SSH 命令或转发端口。原有应用的 Supervisor 配置和运行用户不变。修改部署脚本时，需要由管理员同步更新生产机上的 root 文件。

部署脚本不需要独立的 MySQL 客户端凭据；迁移预检与执行直接读取生产机原应用配置。部署账户不得修改上述配置、脚本及 sudoers 文件。

## GitHub 配置

创建 `production` Environment，设置以下 Secrets。连接信息全部作为 Secret 保存，不使用普通 Variables：

| 类型 | 名称 | 内容 |
|---|---|---|
| Secret | `DRAARL_DEPLOY_HOST` | SSH 主机地址 |
| Secret | `DRAARL_DEPLOY_PORT` | SSH 端口 |
| Secret | `DRAARL_DEPLOY_USER` | 部署账户名 |
| Secret | `DRAARL_DEPLOY_PRIVATE_KEY` | 专用 SSH 私钥 |
| Secret | `DRAARL_DEPLOY_KNOWN_HOSTS` | 经核对的主机公钥记录 |

无须将 root 密码或数据库密码存入 GitHub。生产部署串行执行。

首次启用可手动运行 `Deploy production`，输入支持 `-migrate-only` 的 Release tag（从 `v2.0.1-alpha13` 起），验证完整部署链路。之后推送新版本 tag 即会在 Release 发布成功后自动部署。若需要暂停自动更新，移除 Release 工作流中的 `deploy-production` 调用即可。

## 验证

Linux 上运行：

```sh
bash -n deploy/supervisor/deploy.sh deploy/supervisor/ssh-entrypoint.sh
python3 deploy/supervisor/test_deploy.py
```

测试通过本地 HTTP、隔离的 Supervisor/数据库边界执行实际部署脚本，覆盖成功更新、重复部署、跳过迁移快路径、指纹变化触发迁移、预检返回 `10` 触发迁移、预检出错停服前拦截、无迁移启动失败自动回滚、闪退复检拦截回滚、`FORCE_MIGRATE` 覆盖、磁盘不足拦截、停服状态超时、旧版二进制兼容、日志轮转清理、部分迁移失败停服、迁移后就绪失败停服、校验和错误、版本不符、缺少迁移入口和非法 SSH 命令。

## 路线 B：类 Nginx 无停机热升级（`draarl-master`）

当不需要执行数据库迁移且新旧版本监听地址未变更时，部署脚本支持通过常驻 `draarl-master` 进程进行 **Socket FD 互斥热交接**：

- `draarl-master` 由宝塔 Supervisor 托管并长期持有 TCP/UDP 监听 FD；
- 热升级按 **Standby 预热（旧进程零中断）→ 语音静默窗口等待 → 释放活跃权并导出在线设备快照 → 新进程接管 FD 并恢复设备路由 → 健康与防闪退复检 → 旧进程排空退出** 的两阶段流程完成；
- 预热失败直接中止并还原旧二进制（**零停机**）；激活/健康检查失败自动还原旧二进制并通过 `-recover` 恢复（携带缓存的在线设备快照）；若需要数据库迁移或改动了监听端口，自动回退到路线 A 冷切换流程。

启用步骤（一次性）：
1. 安装 `DraARL-master-linux-amd64` 至 `/usr/local/sbin/draarl-master`（权限 `0755`）；
2. 将 Supervisor 启动命令改为：
   ```sh
   /usr/local/sbin/draarl-master -c /srv/draarl/config.yaml -bin /srv/draarl/server -ctl /var/lib/draarl-deploy/master.sock
   ```
3. 在 `/etc/draarl-deploy.conf` 中启用：
   ```sh
   MASTER_BIN=/usr/local/sbin/draarl-master
   MASTER_CTL_SOCK=/var/lib/draarl-deploy/master.sock
   ```

日常运维命令与可观测指标：
- **紧急手动回滚**：`sudo /usr/local/sbin/draarl-deploy --rollback`（拒绝在 `deployment-failed` 锁定状态下运行，并在回滚前对 `server.previous` 执行只读 `-migrate-check`；若支持 `hotreload-v1` 则优先无停机热切回上一版本，否则自动走冷切换）。
- **配置热重载（类 `nginx -s reload`）**：向 `draarl-master` 发送 `kill -HUP <master_pid>` 即可在监听地址未变更的情况下原地热重载配置与 worker。
- **Master 状态与指标**：`draarl-master -ctl /var/lib/draarl-deploy/master.sock -status` 返回 JSON，包含 `worker_pid`、`worker_version`、`state`、`reload_count`、`cached_devices`、`uptime_s`、`worker_restarts` 与 `last_handoff_ms`。
- **回滚看门狗**：激活失败进入 `awaiting_rollback` 后，若在 `-rollback-grace-ms`（默认 `20000`）内未收到 `-recover`，`draarl-master` 会自动使用缓存快照尝试自愈拉起 worker（失败则非零退出交由 Supervisor 重启），避免长期停留在 0 worker 状态。
- **Master 版本漂移提醒**：普通部署若检测到安装包内 `./DraARL-master-linux-amd64` 与本机 `$MASTER_BIN` 不一致，会输出非致命 `NOTICE` 提醒由 root 择机手动更新（部署脚本不会自动覆盖 root 持有的 `draarl-master`）。
