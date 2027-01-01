# 设备与协议总览

本栏目面向硬件固件、公网对讲机（PoC）、移动端/桌面端客户端及第三方集成开发者，集中收录接入指南与二进制/实时协议规范。

## 按接入对象选择

| 接入对象 | 推荐阅读顺序 |
|---|---|
| **ESP32 / 自制硬件（BoxV1 / Box32 / MCU）** | [设备接入与 API 快速对接](device-integration.md) → [DraARLv1 协议](draarl-v1.md) → [固件与 OTA 升级](../operations/firmware-ota.md) |
| **公网对讲机（NetRadio / `DevModel=5`）** | [设备接入与 API 快速对接](device-integration.md) → [DraARLv1 协议](draarl-v1.md)（`0x13`、`0x1A–0x1F`）→ [设备与配置 API](../api/devices.md)（`/api/device/self/*`） |
| **移动端 / 桌面端幽灵客户端** | [DraARLv1 协议](draarl-v1.md) → [WebSocket 协议](websocket.md) → [认证与扫码登录 API](../api/auth-and-sso.md) → [客户端资源分发](client-resources.md) |
| **Web / 小程序匿名只读监听** | [公共实时监听接口](../api/public-monitor.md) → [公共实时监听设计](../architecture/public-monitor.md) |

## 文档列表

- [设备接入与 API 快速对接](device-integration.md)：动态码绑定、入口发现、Token/限流与自主切组接口概览。
- [DraARLv1 协议](draarl-v1.md)：90 字节固定包头、Opus 16K 帧格式、设备型号表、TLV 配置同步与安全限制。
- [WebSocket 协议](websocket.md)：`/ws` Cookie 鉴权、幽灵客户端实例与 Session 路由。
- [客户端资源分发](client-resources.md)：安装包、模型、字库等版本化资源 manifest 与下载流程。
