# 使用指南总览

> 本组文档面向普通用户与平台使用者，说明账号、控制台、设备绑定、群组和在线收发等日常功能。部署与后台管理请参阅 [部署与运维](../operations/index.md)，接口字段请参阅 [API 参考](../api/index.md)。

## 文档目录

1. [账号、登录与权限](accounts-and-auth.md)：权限分层、注册审核、密码/邮箱/SSO/扫码登录与操作证审批。
2. [用户控制台](dashboard.md)：用户导航、仪表盘、个人中心与设备准入密码。
3. [设备与群组](devices-and-groups.md)：动态码绑定、SSID 规则、设备型号（含 `NetRadio`）、禁发/禁收与自主切组开关、群组管理。
4. [在线收发与通信记录](radio-and-records.md)：浏览器 PTT、多收与来源频道、通信记录、通联日志与电台预设。

## 系统定位

DraARL Server 是一个面向业余无线电场景的实时通信与管理平台。后端使用 Go + Gin + GORM，提供 HTTP API、WebSocket 在线收发和 UDP DraARLv1 设备接入；前端使用 React + TypeScript + Vite + Material UI，提供公共页面、用户控制台和管理员后台。

![DraARL 平台说明总览图](../assets/images/draarl-manual-overview.png)

核心能力包括：

- **实时语音转发**：UDP 普通设备、UDP 幽灵设备和 WebSocket 浏览器幽灵设备可在群组内通信。
- **设备管理**：支持设备绑定、设备配置同步、设备级禁发/禁收与禁止设备自主切组。
- **客户端资源分发**：统一管理安装包、模型、字库等通用资源，同时保留独立的设备固件 OTA 子系统。
- **用户和审核**：支持账号密码、邮箱验证码、Keycloak SSO、Web 扫码登录、注册审核与操作证审核。
- **群组与互联**：支持公开群组、私有群组和虚拟互联组。
- **在线收发**：浏览器通过 `/ws` 建立 WebSocket 幽灵设备，支持 PTT 语音和文本消息。
- **通信记录与通联日志**：支持平台发信记录、通信趋势、音频存储和 HAM 通联日志。
- **资源与站点配置**：支持资源中心、下载中心、Logo/Favicon、APRS、SMTP 与通信记录策略。

## 总体架构

![DraARL Server 系统架构](../assets/diagrams/system-architecture.svg)

## 主要页面入口

| 类型 | 路径 | 说明 |
|---|---|---|
| 公共首页 | `/` | 首页、登录、注册入口。 |
| 公共实时监听 | `/monitor` | 管理员开启后可用的免登录只读监听大屏。 |
| 登录 | `/login` | 密码登录、验证码登录、SSO 与扫码登录。 |
| 注册 | `/register` | 邮箱验证码注册，注册后等待审核。 |
| 用户仪表盘 | `/dashboard` | 当前用户统计、审核状态和系统信息。 |
| 设备管理 | `/devices` | 普通用户设备列表、配置、群组切换。 |
| 群组管理 | `/groups` | 公开/私有群组查看、加入、创建和管理。 |
| 在线收发 | `/radio` | 浏览器 PTT、文本消息和群组切换。 |
| 通信记录 | `/comm-records/platform` | 平台发信记录。 |
| 通联日志 | `/comm-records/logbook` | HAM 通联日志。 |
| 管理后台 | `/admin` | 管理员后台（见 [管理员后台](../operations/admin-console.md)）。 |
| 幽灵会话 | `/admin/radio-sessions` | 管理员查看并精确断开在线幽灵 Session。 |
| 客户端资源 | `/admin/client-resources` | 管理安装包、模型、字库等版本化资源。 |

## 文档约定

- `JWT` 表示需要 `Authorization: Bearer <access_token>`。
- `JWT + Approved` 表示需要登录且账号审核通过；管理员通常可绕过审核限制。
- `Admin` 表示管理员专用。
