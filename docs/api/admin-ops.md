# 运维与管理接口

## 1. 用户审批（Admin）

### `GET /api/approvals/pending`

参数：

- `status=0|1|2`
- `page`
- `limit`

返回包含用户基础信息和证书列表（`certs`）。

### `PUT /api/approvals/:id/approve`

请求：

```json
{ "status": 1, "note": "审核通过" }
```

- `status=1` 通过
- `status=2` 拒绝

## 2. 操作证审批（Admin）

### `GET /api/certificate-approvals`

参数：`status=-1|0|1|2`、`page`、`limit`

### `PUT /api/operator-certificates/:id/approve`

请求：

```json
{ "status": 1, "note": "证件清晰，予以通过" }
```

## 3. 中继台与服务器（Admin）

### 中继台

- `GET /api/relays`
- `GET /api/relay/list`（兼容）
- `POST /api/relay/create`
- `POST /api/relay/update`
- `POST /api/relay/delete`

中继台请求示例（create/update）：

```json
{
  "id": 1,
  "name": "深圳 439.500",
  "up_freq": "431.500",
  "down_freq": "439.500",
  "send_ctss": "88.5",
  "recive_ctss": "88.5",
  "location": "广东省 深圳市 南山区",
  "status": 1,
  "note": "主站"
}
```

删除请求：

```json
{ "id": 1 }
```

## 6. 缓存与实时通信指标（Admin）

- `GET /api/cache/metrics`
- `POST /api/cache/metrics/reset`
- `POST /api/cache/clear`
- `GET /api/udp/metrics`：UDP 入站、fan-out、接收者快照、录音、WebSocket 投递、
  Ghost Session/包拒绝、频道消息 API 和 socket buffer 指标。

`/api/udp/metrics` 的主要层级：

- `ghost_sessions`：在线 Session/账号、平台与传输分布、订阅量、注册/替换/清理及限额拒绝。
- `ghost_packets`：无效 tag、身份不匹配、端点不匹配和注册表状态拒绝。
- `receiver_cache`：快照命中/重建、候选目标、端点去重、构建条目和构建耗时。
- `websocket`：写队列、丢弃、fan-out 候选、Session 去重和最终投递。
- `message_api`：列表/详情请求、HTTP 状态、权限/参数/游标拒绝、查询错误、可见群组、返回行数、音频 URL 授权成功/失败，以及请求/查询耗时累计直方图。

消息耗时直方图使用 `query_le_*` 和 `request_le_*` 累计桶，边界为 1ms、5ms、10ms、
25ms、50ms、100ms、250ms、500ms、1s 和 5s；监控系统可据此计算延迟分位。

指标返回示例：

```json
{
  "code": 200,
  "message": "success",
  "data": {
    "l1_hits": 1234,
    "l1_misses": 321,
    "l1_hit_rate": 0.79,
    "total_requests": 1555,
    "invalidations": 42,
    "errors": 0,
    "latency": { "get_avg_ns": 1200, "set_avg_ns": 2400, "del_avg_ns": 1800 },
    "uptime_seconds": 98765
  }
}
```

## 7. 公开中继查询（无登录）

### `GET /api/public/relays?location=广东省`

返回：

```json
{ "code": 200, "message": "成功", "data": { "items": [] } }
```
