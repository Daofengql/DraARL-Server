# API 参考总览

> 随 DraARL Server 源码发布，版本以仓库根目录 `VERSION` 为准，基于当前代码实现整理（`internal/server/server.go` + `internal/handler/*`）。

## 基础规范与索引

- [约定与鉴权](conventions.md)：请求前缀、响应格式、Token/Cookie 生命周期与基础约定。
- [错误码与状态码](error-codes.md)：HTTP 状态、业务错误码及 `error_code` 映射。
- [完整路由索引](route-index.md)：按 `setupRoutes()` 整理的公开、JWT、Approved、Admin、DeviceControl 与群主权限清单。
- [OpenAPI 3.1 规范 (`openapi.json`)](openapi.json)：由 `tools/openapi` 自动生成。

## 账号与业务接口

- [认证、扫码登录与 SSO](auth-and-sso.md)：密码/邮箱登录、Web 扫码登录、Keycloak SSO 与管理员切换用户。
- [用户与资料](users.md)：个人资料、呼号操作证审核、用户审批与默认群组。
- [设备与配置](devices.md)：动态码绑定、设备管理、TLV 参数配置与 `/api/device/self/*` 设备自控 API。
- [群组与互联](groups.md)：公开/私有群组、成员与设备收发控制、跨中心互联。
- [无线电与实时通信](radio.md)：幽灵 Session 路由、多收订阅、PTT 与频道消息历史。
- [通联记录与日志](records.md)：平台发信记录、个人统计、音频与 HAM 通联日志。

## 扩展、管理与专题接口

- [资源上传与站点配置](storage-and-site.md)：对象存储、站点品牌/Logo、SMTP、APRS 与系统设置。
- [群组自动播报](broadcasts.md)：播报音频、计划与虚拟组策略。
- [公共实时监听接口](public-monitor.md)：面向第三方 / 小程序 / Web 的匿名只读 `/api/public/monitor/config` 与 `/ws/monitor`。
- [运维与管理接口](admin-ops.md)：管理后台统计、缓存、审计日志与系统运维。

## 相关协议文档

WebSocket 二进制媒体帧和客户端通用资源分发已归入「设备与协议」栏目：

- [WebSocket 协议详解](../protocols/websocket.md)
- [客户端资源分发](../protocols/client-resources.md)
- [DraARLv1 UDP 协议](../protocols/draarl-v1.md)

## 接口约定摘要

- 优先使用推荐新路径，兼容旧路径会在对应章节注明。
- 接口统一返回 `code/message/data`，少量历史 AT 控制接口返回业务码 `20000/20001`。
- WebSocket 鉴权使用 `HttpOnly Cookie(ws_token)`，不支持 URL 透传 token。
- 收发控制（`disable_send` / `disable_recv`）和禁自切（`disable_self_switch`）均是设备级状态，由 `devices` 表统一维护。
- 频道历史使用 `/api/groups/:id/messages` 的不透明游标；`/api/comm-records` 是本人发信/审计视图，不能替代频道历史。

## 自动生成的 OpenAPI

执行 `go run ./tools/openapi` 更新 [openapi.json](openapi.json)，执行 `go run ./tools/openapi -check` 检查是否与代码一致；CI 会校验生成文件是否过期。

生成器分析实际 Gin 路由、分组、鉴权中间件、handler 注释及 `ShouldBindJSON`/`ShouldBindBodyWith` 请求类型，输出 OpenAPI 3.1。业务条件校验、文件上传、WebSocket 二进制与 UDP 协议仍请结合本栏目人工文档查阅。
