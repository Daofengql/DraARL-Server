# 设备接入与 API 快速对接

## 1. API 基础约定

| 项目 | 值 |
|---|---|
| HTTP 前缀 | `/api` |
| WebSocket 地址 | `/ws` |
| JSON Content-Type | `application/json` |
| 文件上传 | `multipart/form-data` |
| 常见时间格式 | `2006-01-02 15:04:05` |

详细接口见 [API 文档总览](../api/index.md) 和 [完整路由索引](../api/route-index.md)。

## 设备查询本站入口

管理员先在“站点配置 → 接入点”发布节点 ID、IP／域名和 UDP 端口。设备只需配置 HTTP API
地址和设备用户名／密码：调用 `POST /api/device/access-points/token` 获取发现凭证，
再用 Bearer 凭证请求 `GET /api/access-points`。`data.items` 包含一个本站接入点，
设备读取 `udp_host` 和 `udp_port`，通过 DraARLv1 完成 UDP 认证。

发布信息变化后，设备重新查询即可使用新入口。发现结果缓存 5 秒；连接持续失败时应退避并重查。
未单独配置时默认使用查询 HTTP API 的主机名和本站 UDP 监听端口。旧发布开关会被忽略。本站入口查询与管理员配置的独立站间互联分别管理。
请求和响应示例见[设备与配置 API](../api/devices.md)。

## 2. Access Token

受保护接口使用：

```http
Authorization: Bearer <access_token>
```

登录成功会返回 `token`、`refresh_token`、`expires_in`、`refresh_expires_in` 和 `user`。access token 默认有效期为 3 小时。

## 3. Refresh Token

浏览器推荐使用 HttpOnly Cookie：

- Cookie 名：`refresh_token`
- Path：`/api/auth`
- 过期：14 天

刷新接口：

```http
POST /api/auth/refresh
```

非浏览器客户端也可在 body 中传递 `refresh_token`。

## 4. 统一响应

大部分接口返回：

```json
{
  "code": 200,
  "message": "成功",
  "data": {}
}
```

常见错误：

```json
{ "code": 400, "message": "请求参数错误" }
{ "code": 401, "message": "未授权" }
{ "code": 403, "message": "需要管理员权限" }
{ "code": 404, "message": "资源不存在" }
{ "code": 429, "message": "请求过于频繁，请稍后重试", "data": { "retry_after": 9 } }
{ "code": 500, "message": "服务器内部错误" }
```

历史 AT 控制接口可能返回业务码 `20000/20001`。

## 5. 分页

常见请求参数：

- `page`
- `page_size`
- `limit`

常见返回字段：

- `total`
- `items` 或 `list`
- `page`
- `page_size`

## 6. 动态码设备绑定 API

设备端请求动态码：

```http
POST /api/device/request-code
Content-Type: application/json
```

```json
{
  "mac": "AA:BB:CC:DD:EE:FF"
}
```

Web 端绑定：

```http
POST /api/device/bind
Authorization: Bearer <access_token>
Content-Type: application/json
```

```json
{
  "dynamic_code": "735921"
}
```

Web 端提交配置：

```http
POST /api/device/submit-config
Authorization: Bearer <access_token>
Content-Type: application/json
```

```json
{
  "device_mac": "AA:BB:CC:DD:EE:FF",
  "ssid": 11
}
```

## 7. DraARLv1 UDP 协议摘要

协议核心：

- 协议标识：`DraA`
- 固定头长度：90 字节
- 最大包长：800 字节
- 字节序：大端序
- DMR ID 为 3 字节 uint24
- 心跳 GPS 固定区为 24 字节
- 心跳如需上报 MAC，只能追加到 `DATA[24:]`，不能写入 header

包类型：

| Type | 说明 |
|---:|---|
| `1` | JWT 认证包 |
| `2` | 心跳包 |
| `3` | 设备配置 |
| `4` | 文本消息 |
| `5` | Opus 16K 语音 |

更完整协议说明见：[DraARLv1 协议文档](draarl-v1.md)。

## 8. WebSocket 接入

WebSocket 入口：

```text
/ws
```

接入要求：

- 必须携带 `ws_token` HttpOnly Cookie。
- 需要先通过 `/api/auth/ws-token/sync` 同步 Cookie。
- 不支持 URL query 传 token。
- 消息体为 DraARLv1 二进制帧。
- 客户端通过 query 或 `X-DraARL-*` 请求头提交随机 UUID `client_instance_id`、`protocol_version=1` 和能力列表。
- 同账号幽灵客户端可多端在线；缺少实例 ID 或必需能力的客户端握手失败。

示例：

```javascript
const params = new URLSearchParams({
  client_instance_id: crypto.randomUUID(),
  protocol_version: '1',
  capabilities: 'multi_receive_v1,source_group_v1',
});
const ws = new WebSocket(`wss://server.example.com/ws?${params}`);
ws.binaryType = 'arraybuffer';
```

`client_instance_id` 应在安装范围持久化，不能每次重连都重新生成。认证成功后先处理 `auth_success` 文本控制消息，再发送 DraARLv1 二进制媒体帧。切组和多收订阅通过 `/api/radio/sessions/:session_id/routing` 更新。

## 9. 限流

| 路径 | 限流说明 |
|---|---|
| `/api/device/pre-check` | IP 每秒 1 次；MAC 每分钟 5 次。 |
| `/api/device/request-code` | IP 每 10 秒 1 次；MAC 每分钟 1 次。 |
| `/api/device/confirm-bind` | MAC 每 5 秒 1 次。 |
| `/api/device/bind` | 用户每分钟 5 次。 |
| `/api/device/submit-config` | 用户每分钟 10 次。 |
| `/api/public/relays` | IP 每分钟 10 次。 |

## 10. 关键对接接口

| Method | Path | Auth | 说明 |
|---|---|---|---|
| POST | `/api/auth/login` | Public | 账号密码登录。 |
| POST | `/api/auth/refresh` | Public | 刷新 access token。 |
| POST | `/api/auth/ws-token/sync` | JWT | 同步 `ws_token` Cookie。 |
| POST | `/api/device/pre-check` | Public | 设备预检查。 |
| POST | `/api/device/request-code` | Public | 请求动态码。 |
| POST | `/api/device/confirm-bind` | Public | 轮询绑定状态。 |
| GET | `/api/devices/:id/config` | JWT+Approved | 读取设备配置。 |
| POST | `/api/devices/:id/config/sync` | JWT+Approved | 下发设备配置。 |
| GET | `/api/public/firmware/latest` | Public | 查询指定型号最新固件。 |
| GET | `/ws` | Cookie(ws_token) | WebSocket 实时通联。 |

## 11. 普通设备自主切组 API（`/api/device/self/*`）

已绑定普通物理设备（`BoxV1`、`Box32`、`NetRadio` 及第三方硬件）可通过 HTTPS 设备级短期 Bearer 凭证查询状态、获取可用群组并主动切组。**切组不经过 UDP 通道**，仅允许操作令牌绑定的本机，且不能访问用户态接口。

| Method | Path | Auth | 说明 |
|---|---|---|---|
| POST | `/api/device/self/token` | Public（限流） | 使用用户名、设备密码、SSID 与 MAC 换取 1 小时 `device-control` 凭证。 |
| GET | `/api/device/self/status` | DeviceControl | 查询本机当前群组、收发控制与 `disable_self_switch` 状态。 |
| GET | `/api/device/self/groups` | DeviceControl | 获取公开群组与所有者已加入的私有群组；支持 `?compact=1&limit=20&offset=0`。 |
| PUT | `/api/device/self/group` | DeviceControl | 主动切组（`group_id: 0` 为未分组）；被禁切时返回 `403 self_switch_disabled`。 |
| GET | `/api/device/self/group/members` | DeviceControl | 获取当前群组成员；同样支持 `?compact=1&limit=20&offset=0`。 |

完整请求体、精简字段映射（MCU 低内存友好）及错误码见 [设备与配置 API](../api/devices.md)。
