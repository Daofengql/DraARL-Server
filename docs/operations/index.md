# 部署与运维总览

本栏目面向部署工程师、站点管理员与运维人员，覆盖从首次安装、参数配置、版本升级到日常排障与后台管理的完整流程。

## 文档导航

| 文档 | 适用场景 |
|---|---|
| [部署与发布](deployment.md) | 环境要求、Docker Compose、手动部署、发布构建、容量预算与备份。 |
| [配置文件与存储迁移参考](configuration.md) | `config.yaml` 各模块参数详解与跨引擎存储迁移工具。 |
| [数据库迁移与回退](database-migrations.md) | 显式 `-auto-migrate`、预检指纹、备份恢复与版本回退边界。 |
| [会话安全与 HTTP 代理](proxy-and-security.md) | 会话版本、`HTTPTrustedProxyCIDRs` 反代配置、HTTPS 与麦克风要求。 |
| [管理员后台](admin-console.md) | 用户审核、设备/群组管理、站点配置、资源与缓存监控。 |
| [固件与 OTA 升级](firmware-ota.md) | ESP32 系列（`DevModel 1–4`）固件发布、版本查询与安全校验。 |
| [APRS 与位置服务](aprs-location.md) | APRS-IS / APRS.TV 配置、位置上报与隐私控制。 |
| [运维与排障](troubleshooting.md) | 常见启动、登录、WebSocket、设备上线、音频与备份排查清单。 |

## 相关专题

- 跨站点中心互联设计与边界见 [多中心群组互联](../architecture/interconnect.md)。
- 数据库表、字段与索引说明见 [数据字典](../architecture/data-dictionary.md)。
- 历史大版本升级指引见 [版本记录](../releases/index.md)。
