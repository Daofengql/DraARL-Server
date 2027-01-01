# 14. 公共实时监听接口（第三方 / 小程序 / Web 通用）

> 本文档面向第三方客户端开发者（独立 Web 站点、微信小程序、移动端 App、桌面端、监控大屏或中转服务），说明如何匿名、只读地接入 DraARL Server 的公共实时监听大屏接口。
> 内容基于当前服务端源码实现整理（`internal/server/server.go`、`internal/handler/public_monitor.go`、`internal/publicmonitor/config.go`、`internal/protocol/draarl.go`、`pkg/websocket/monitor.go`、`pkg/websocket/adapter.go`）。

## 1. 接入定位与安全边界

公共实时监听接口为**免登录、单向只读**实时语音订阅通道，与已登录账号的双向收发 `/ws` 连接完全隔离：

- **无需用户凭证**：不需要账号登录、JWT Token 或 `ws_token` Cookie，直接通过公共配置接口与 `/ws/monitor` 接入。
- **仅转发脱敏语音流**：服务端仅广播 `Type = 5`（Opus 16kHz）语音包，且已通过 `SanitizeForPublicMonitor` 将报文中的 **用户名（bytes `6..37`）** 与 **设备准入密码（bytes `38..47`）** 全部清零。
- **严格隐私隔离**：
  - 不推送 `Type = 4`（群组文本消息），不提供历史消息、历史录音拉取接口。
  - 不暴露在线设备列表、在线设备总数、旁听观众人数或 IP 列表。
  - 不进入在线设备表或幽灵会话池（`ghostsession`）。
- **禁止上行发射**：匿名连接严禁发送任何语音、文本消息或二进制帧；除切换看板（`select_board`）与保活心跳（`ping`）外，任何二进制帧都会导致服务端立即以关闭码 `1008`（`read_only_monitor`）断开连接。

---

## 2. 接入流程总览

第三方客户端完整接入生命周期如下：

```text
第三方客户端                                     DraARL Server
    │                                                 │
    ├── 1. GET /api/public/monitor/config ───────────▶│ 校验开关、过滤有效公开实体群组
    │◀─ 200 { enabled, boards[id, name, groups[]] } ──┤ （未开启返回 403 monitor_disabled）
    │                                                 │
    ├── 2. WS Connect /ws/monitor?board_id=<id> ─────▶│ Origin 校验 + 全局/单 IP 并发检查
    │◀─ 101 Switching Protocols ──────────────────────┤ 预留槽位并注册监听索引
    │◀─ Text: {"type":"board_updated", ...} ──────────┤ 下发最终生效的 board_id 与 group_ids
    │                                                 │
    │◀─ Binary: [90B 脱敏 DraARLv1 头 + Opus 负载] ───┼── 实时单向语音广播（多路径自动去重）
    │◀─ Ping (每 30s) ───────────────────────────────▶│ Pong（读超时 90s）
    │                                                 │
    ├── Text: {"type":"select_board","board_id":".."}▶│ 原连接热切换监听看板（无需重连）
    │◀─ Text: {"type":"board_updated", ...} ──────────┤
    │                                                 │
    │◀─ Text: {"type":"config_changed"} ──────────────┤ 后台修改群组名或互联拓扑时通知
    ├── GET /api/public/monitor/config ──────────────▶│ 静默刷新元数据，不中断当前 WS
```

---

## 3. 跨域、Origin 校验与小程序适配

第三方对接前务必确认部署环境的 `Web.AllowedOrigins` 配置（服务端配置文件 `config.yaml`）。服务端对 HTTP 与 WebSocket 采用了**不同的源站检查粒度**：

| 通道 | 检查 Header | 当携带校验 Header 时 | 当完全不携带时 |
|---|---|---|---|
| HTTP `GET /api/public/monitor/config` | 优先取 `Origin`；若无则提取 `Referer` 的协议+主机+端口 | 必须在 `Web.AllowedOrigins` 白名单内，否则返回 `403 {"code":403,"message":"origin_not_allowed"}` | **直接放行** |
| WebSocket `GET /ws/monitor` | 仅检查 `Origin` | 必须在 `Web.AllowedOrigins` 白名单内，否则升级握手返回 HTTP `403` | **直接放行** |

### 不同终端接入注意事项

1. **第三方独立 Web / H5 站点**：
   - 浏览器自动附带 `Origin`（如 `https://radio.example.org`），需由站长将该前端完整 Origin（协议+域名+端口，小写、无末尾 `/`）加入 `Web.AllowedOrigins`。
   - 跨域预检（`OPTIONS`）和正式响应均受 `AllowedOrigins` 放行，返回 `Access-Control-Allow-Origin`、`Access-Control-Allow-Credentials: true` 等标准响应头。
2. **微信小程序（重点注意事项）**：
   - 小程序调用 `wx.request` 时，微信运行时默认会携带 `Referer: https://servicewechat.com/<appid>/<version>/page-frame.html`。
   - 服务端 `originGuardMiddleware` 会将 `Referer` 解析为 `https://servicewechat.com`。**如果服务端 `Web.AllowedOrigins` 未包含 `https://servicewechat.com`，小程序直接请求 `/api/public/monitor/config` 会触发 `403 origin_not_allowed`。**
   - 微信小程序使用 `wx.connectSocket` 建立 WSS 连接时，真机环境通常不发送浏览器 `Origin`（部分调试基础库或工具可能附带）；若出现握手 403，请核对开发者工具/真机实际发送的 `Origin` 是否在白名单中。
   - 若部署方出于浏览器 CORS 收敛考虑，不希望开放全量 `https://servicewechat.com`，可采用**第三方自有后端聚合代理 HTTP 元数据**，或仅在 Nginx 等前置反代层针对小程序 `Referer` 与公开接口路径按需放行/改写策略。
   - 务必在微信公众平台后台将接入域名加入 **request 合法域名**（`https://`）和 **socket 合法域名**（`wss://`）。
3. **原生 App（Android / iOS）/ 桌面端（Windows / macOS / Flutter / Electron 主进程）/ 后端服务**：
   - 不附带 `Origin` 与 `Referer` 时，HTTP 与 WS 均无需白名单即可直接连接。

---

## 4. 公开元数据 HTTP 接口

### `GET /api/public/monitor/config`

查询公共监听大屏开关状态、看板列表、频道目录及互联归属关系。无需登录；响应固定携带 `Cache-Control: no-store, max-age=0`。

#### 请求参数

无 Query 或 Body 参数。

#### 限流规则

- 基于客户端 IP 限流（`public-monitor-config-ip`）：**同一 IP 每分钟最多 `60` 次**。
- 超限时返回 HTTP `429`：

```json
{
  "code": 429,
  "message": "请求过于频繁，请稍后重试",
  "data": {
    "retry_after": 9
  }
}
```

> 若服务端部署在 Nginx / Cloudflare / Caddy 等反向代理之后，需确保服务端 `System.HTTPTrustedProxyCIDRs` 已信任反代网段，否则多个不同用户的请求会被归为同一个反代 IP 共享配额并受单 IP 并发限制影响。

#### 成功响应（`200 OK`）

```json
{
  "code": 200,
  "message": "获取成功",
  "data": {
    "enabled": true,
    "boards": [
      {
        "id": "board-main",
        "name": "重点值守频道",
        "groups": [
          {
            "id": 999,
            "name": "全网公共频道",
            "linked_source_group_ids": [1001, 1002]
          },
          {
            "id": 1005,
            "name": "华东应急频率",
            "linked_source_group_ids": []
          }
        ]
      },
      {
        "id": "board-south",
        "name": "华南区域看板",
        "groups": [
          {
            "id": 1001,
            "name": "华南互联主组",
            "linked_source_group_ids": [999, 1002]
          }
        ]
      }
    ]
  }
}
```

#### 字段说明

| 字段 | 类型 | 说明 |
|---|---|---|
| `data.enabled` | `boolean` | 公共实时监听大屏是否开启 |
| `data.boards` | `array` | 管理员编排的二次分组看板数组（只包含当前有效且至少有 1 个合法公开群组的看板） |
| `data.boards[].id` | `string` | 看板唯一 ID（规则 `^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`），用于 WS `board_id` 与 `select_board` |
| `data.boards[].name` | `string` | 看板展示名称 |
| `data.boards[].groups` | `array` | 该看板下允许公开收听的实体公开群组列表（受管理员 `max_groups_per_board` 限制，硬上限 16 路） |
| `data.boards[].groups[].id` | `integer` | 实体公开群组 ID（非零正整数） |
| `data.boards[].groups[].name` | `string` | 群组显示名称 |
| `data.boards[].groups[].linked_source_group_ids` | `integer[]` | 当前因启用中的**虚拟互联组**而与该群组互通的其他群组 ID 列表（已排序，不含自身，已隐藏虚拟组名称与内部拓扑详情） |

#### 失败与关闭状态

| HTTP | `error` | 含义与处理 |
|---:|---|---|
| `403` | `monitor_disabled` | 大屏总开关已关闭。响应体示例：`{"code":403,"error":"monitor_disabled","message":"公共实时监听大屏未开启"}`。客户端应展示未开放提示并停止连接 `/ws/monitor` |
| `403` | （`message: "origin_not_allowed"`） | 当前请求携带的 `Origin` 或 `Referer` 未列入服务端 `Web.AllowedOrigins` |
| `429` | — | 超过同 IP 每分钟 60 次限制，按 `data.retry_after` 秒等待后再请求 |
| `500` | — | 服务端加载配置或群组数据失败 |

> 注意：当 `enabled` 为 `true` 但管理员所选群组均已转为私有/停用/删除，或尚未创建有效分组时，接口仍返回 `200`，但 `data.boards` 为 `[]`，客户端应提示暂无可收听频道。

---

## 5. WebSocket 接口：`GET /ws/monitor`

### 5.1 建立连接

```text
wss://<server-host>/ws/monitor?board_id=<board_id>
```

| Query 参数 | 是否必填 | 说明 |
|---|---|---|
| `board_id` | 可选 | 期望订阅的看板 ID。服务端**严禁客户端自定义群组 ID 列表**；若未传或目标 `board_id` 在服务端已失效，服务端会自动回落到 `boards[0]` 并通过首帧 `board_updated` 告知客户端 |

### 5.2 握手失败（升级前 HTTP 错误）

未进入 WebSocket 协议升级前，若被策略拦截，服务端直接返回 JSON 错误响应：

| HTTP | `error` | `message` 示例 | 客户端建议 |
|---:|---|---|---|
| `403` | `monitor_disabled` | `公共实时监听大屏未开启` | 停止连接与重连 |
| `403` | `monitor_no_boards` | `公共实时监听大屏尚未配置可用频道` | 刷新 HTTP 元数据确认是否有可用看板 |
| `403` | — | Origin 不匹配时框架拒绝升级 | 检查客户端是否携带异常 `Origin` 或补充 `Web.AllowedOrigins` |
| `429` | `monitor_ip_limit_reached` | `当前 IP 并发监听连接数已达上限` | 提示关闭多余标签页/连接后手动重试 |
| `503` | `monitor_capacity_reached` | `当前匿名监听连接数已达上限，请稍后再试` | 退避或由用户手动重试，禁止死循环高频重连 |
| `503` | `monitor_unavailable` | `监听大屏配置加载失败，请稍后重试` | 按指数退避重试 |

### 5.3 下行文本控制事件（服务端 → 客户端）

连接期间，服务端会向客户端发送 UTF-8 JSON 文本帧（`TextMessage`）。客户端解析前必须区分 WebSocket 文本帧与二进制帧，切勿把 JSON 文本交给二进制包解析器。

#### (1) `board_updated` — 订阅生效/更新通知

在连接握手完成、客户端 `select_board` 切换成功、或管理员实时删改看板/群组权限触发收缩时推送：

```json
{
  "type": "board_updated",
  "data": {
    "board_id": "board-main",
    "group_ids": [999, 1005]
  }
}
```

客户端应以服务端下发的 `board_id` 与 `group_ids` 为准同步本地状态（例如初始未传 `board_id` 时据此选中实际看板，或实时隐藏被移除的频道）。

#### (2) `config_changed` — 元数据刷新通知

当管理员修改公开群组名称，或增删启用虚拟互联组改变 `linked_source_group_ids` 拓扑时，服务端向在线监听连接推送：

```json
{
  "type": "config_changed"
}
```

客户端收到后应调用 `GET /api/public/monitor/config` 原位更新频道名称与 `linked_source_group_ids`，**保持当前 WebSocket 连接不断开**，以确保语音播放无停顿。

#### (3) `pong` — 应用层心跳响应

响应客户端主动发送的 `{"type":"ping"}`：

```json
{
  "type": "pong"
}
```

#### (4) `error` — 控制指令错误提示

当客户端上行控制指令格式非法、目标分组无效或触发频率限制时，服务端推送该消息（不会断开 WebSocket）：

```json
{
  "type": "error",
  "error": "board_not_found",
  "message": "目标监听分组不存在或已不可用"
}
```

| `error` 标识 | 含义 | 说明 |
|---|---|---|
| `rate_limited` | 控制指令过于频繁 | 触发令牌桶限制 |
| `invalid_control_message` | JSON 解析失败 | 非法 JSON 文本帧 |
| `board_not_found` | `board_id` 不存在或已空 | 建议重新拉取 `/api/public/monitor/config` |
| `monitor_unavailable` | 临时读取监听分组失败 | 稍后重试切换 |
| `unsupported_command` | 不支持的 `type` 值 | 当前仅支持 `select_board` 和 `ping`；该操作还会累计非法上行指标 |

### 5.4 上行文本控制指令（客户端 → 服务端）

客户端仅允许发送小体积（单帧上限 **`8 KB`**）的 JSON 文本帧：

| 指令 `type` | 请求示例 | 说明 |
|---|---|---|
| `select_board` | `{"type":"select_board","board_id":"board-south"}` | 切换至另一个有效看板。切换成功后服务端推送 `board_updated` 并立即将二进制广播索引切至新分组；若此时大屏已被管理员关闭，则直接下发 `1008 monitor_disabled` 关闭连接 |
| `ping` | `{"type":"ping"}` | 应用层保活心跳，服务端返回 `{"type":"pong"}` 并刷新 90s 读超时窗口 |

#### 上行约束与限流

- **控制指令令牌桶**：突发容量 `10` 次，持续速率 `2` 次/秒；超限触发 `error: "rate_limited"`。
- **严禁发送二进制帧**：连接仅用于只读监听，发送任何 `BinaryMessage` 都会触发服务端以 Close Code `1008`、Reason `read_only_monitor` 立即断开连接。

### 5.5 保活、读超时与关闭码

- **服务端心跳**：每 `30s` 发送协议层 WebSocket `Ping`；滚动读超时为 `90s`（覆盖 3 个周期），单次写超时为 `30s`。
- **端侧保活建议**：浏览器 / Go / 原生标准库通常会自动响应底层 `Ping -> Pong`；若运行在部分受限嵌入式或小程序环境下需要额外确认链路健康，可每 `25s` 发送一次应用层文本 `{"type":"ping"}`。
- **服务端写队列满保护**：当客户端接收过慢时，服务端发送队列会自动淘汰旧语音帧、优先投递 `board_updated` / `config_changed` 等控制帧与 `CloseMessage`，不会因单个慢连接拖垮全局推送。

#### WebSocket 关闭码（Close Code & Reason）

当服务器主动断开时，通常使用标准策略违规码 **`1008`** 配合稳定 `reason` 字符串：

| Close Code | `reason` | 含义 | 推荐重连策略 |
|---:|---|---|---|
| `1008` | `monitor_disabled` | 管理员关闭了公共监听大屏 | **禁止重连**，展示大屏已关闭状态 |
| `1008` | `board_unavailable` | 当前观看看板已被删除、变空或全部白名单频道已失效 | 停止盲目重连；刷新 `GET /api/public/monitor/config` 确认是否仍有其他可用看板后再连接 |
| `1008` | `monitor_ip_limit_reached` | 当前来源 IP 并发连接数超出上限（当管理员在线下调配额时会保留较早连接，断开最新超出连接） | **停止自动重连**，提示用户关闭其他标签页/实例后手动重试 |
| `1008` | `monitor_capacity_reached` | 站内总匿名并发人数达到上限，新超出配额连接被裁剪 | **停止自动重连**，提示通道已满，稍后手动重连 |
| `1008` | `read_only_monitor` | 客户端违规上行了二进制帧 | **禁止自动重连**，排查发送代码 |
| `1006` 等 | — | 网络波动、服务重启或代理超时断连 | 建议先请求 HTTP 配置确认可用性，再采用指数退避（例如 `1s -> 2s -> 4s ... max 30s` + 随机抖动）重连 |

---

## 6. 下行二进制语音协议与解码规范

### 6.1 脱敏 DraARLv1 帧格式

服务端下行的每个 `BinaryMessage` 均为标准 `DraARLv1` 报文，固定头部 **`90` 字节**，多字节整型均采用 **大端序（Big-Endian）**，后接 Opus 负载：

```text
+--------+--------+------------------+------------------+------+----------+------+-------+------------------+---------------+---------------------+
| 0..3   | 4..5   | 6..37            | 38..47           | 48   | 49       | 50   | 51..53| 54..85           | 86..89        | 90..N               |
| Ver    | Length | Username         | DevicePassword   | Type | DevModel | SSID | DMRID | CallSign         | SourceGroupID | OpusPayload         |
| "DraA" | uint16 | 32B (已全清 0x00) | 10B (已全清 0x00) | 0x05 | byte     | byte | 3B    | 32B UTF-8 C-Str  | uint32 BE     | 变长 Opus 帧数据     |
+--------+--------+------------------+------------------+------+----------+------+-------+------------------+---------------+---------------------+
```

| 偏移 | 长度 | 字段名 | 类型 | 解码要求与脱敏状态 |
|---|---|---|---|---|
| `0..3` | `4B` | `Version` | ASCII String | 固定为 `"DraA"`（`0x44 0x72 0x61 0x41`），不匹配应丢弃 |
| `4..5` | `2B` | `Length` | `uint16 BE` | 报文总长度，必须严格等于实际收到二进制 `byteLength` |
| `6..37` | `32B` | `Username` | Zeroed | **脱敏清零**（全为 `0x00`），禁止读取或依赖 |
| `38..47` | `10B` | `DevicePassword` | Zeroed | **脱敏清零**（全为 `0x00`） |
| `48` | `1B` | `Type` | `uint8` | 仅会收到 `5`（`TypeOpus16K`）；防御性建议校验 `=== 5` |
| `49` | `1B` | `DevModel` | `uint8` | 非敏感发送端型号，见下表（`0` 表示未知，可选择隐藏或展示） |
| `50` | `1B` | `SSID` | `uint8` | 设备子号（`0..255`），通常与呼号组合展示为 `<CallSign>-<SSID>` |
| `51..53` | `3B` | `DMRID` | `uint24 BE` | DMR 数字 ID（若发送端未设置则为 `0`） |
| `54..85` | `32B` | `CallSign` | UTF-8 (`\0` 填充) | 发射台站/用户呼号，按首个 `0x00` 字节截断解码为 UTF-8 字符串 |
| `86..89` | `4B` | `SourceGroupID` | `uint32 BE` | 该帧语音真实来源群组 ID（必为 `> 0`） |
| `90+` | 变长 | `OpusPayload` | Bytes | Opus 16kHz 单声道语音负载（需大于 0 字节），支持单帧及多帧打包格式 |

#### 常见 `DevModel` 字节常量参考（非敏感终端类型展示）

| 值 | 名称/标识 | 值 | 名称/标识 |
|---:|---|---:|---|
| `1` | `BoxV1-RF` | `102` | `iOS 客户端` |
| `2` | `BoxV1-EX` | `103` | `Windows 客户端` |
| `3` | `Box32-ANA` | `104` | `macOS 客户端` |
| `4` | `Box32-ANA-E` | `105` | `浏览器客户端` |
| `100` | `微信小程序` | `236` | `南山对讲软件桥接器` |
| `101` | `Android 客户端` | `237` | `涛涛对讲软件桥接器` |
| — | — | `238` / `239` | `本视（HT）桥接器` / `NRL2 桥接器` |

> 其他区间：`3..99` 为互联硬件产品，`151..255` 为扩展软件/桥接型号。详情亦可参阅 [DraARLv1 协议](../protocols/draarl-v1.md)「设备型号」章节。

---

### 6.2 多组互联归属判定（必须实现）

服务端广播语音时，如果某组既处于当前看板内、又因虚拟互联与其他组连通：

- **同一次转发服务端按 WebSocket 连接 ID 去重，每条连接最多下发 1 帧**。
- `SourceGroupID` 记录的是**发言人真正所在的原始实体群组 ID**，它可能**不在**当前看板卡片列表中，但位于某个卡片的 `linked_source_group_ids` 中！

第三方客户端应按如下优先级解析该语音归属于当前看板中的哪个频道卡片（与官方前端 `resolveMonitorTargetGroupId` 一致）：

1. **直接命中**：遍历当前看板 `board.groups`，若存在 `group.id === sourceGroupId`，即归属该频道（直接发言）。
2. **跨互联组命中**：否则按 `board.groups` 顺序查找**第一个**满足 `group.linked_source_group_ids.includes(sourceGroupId)` 的频道并归属之（跨组互联转发，此时可在界面上标识 `来自 #<sourceGroupId> 互联`）。
3. **均不命中**：丢弃或忽略（通常是切换看板瞬间在途的上一看板残留语音包）。

---

### 6.3 Opus 负载解包与多频道播放规范

服务端转发的 `OpusPayload`（`bytes[90:]`）同时兼容来自硬件直发的**原始单帧**与客户端（如浏览器）发送的**长度前缀合并多帧**：

- **音频参数**：采样率 **`16000 Hz`（16kHz）**、声道数 **`1`（Mono）**、单帧时长 **`60 ms`（960 样本）**。
- **合并帧布局**：`[uint16 BE FrameLen][FrameBytes][uint16 BE FrameLen][FrameBytes]...`（典型为 2 帧每包，约每 120ms 发送一次）。

#### 兼容解包算法（JS/TS 参考）

```typescript
export function splitOpusPayload(data: Uint8Array): Uint8Array[] {
  const frames: Uint8Array[] = []
  let offset = 0
  while (offset + 2 <= data.length) {
    const frameLength = (data[offset] << 8) | data[offset + 1]
    // 单帧合法范围 1..1000 字节且不得越界；若首个头部即不满足，说明来源是未加前缀的原始单帧 Opus 包
    if (frameLength === 0 || frameLength > 1000 || offset + 2 + frameLength > data.length) {
      return offset === 0 ? [data] : frames
    }
    frames.push(data.slice(offset + 2, offset + 2 + frameLength))
    offset += 2 + frameLength
  }
  return frames.length > 0 ? frames : [data]
}
```

#### 多并发频道播放与 UI 状态建议

1. **独立解码器实例隔离**：看板内多个互不关联的频道可能**同时**有人说话！请按 `streamKey = "${targetGroupId}:${callsign}-${ssid}"` 为每个频道的并发说话者维护独立的 `OpusDecoder` 实例与播放时间戳队列，**禁止多个频道复用同一个 `OpusDecoder`**，否则声码器内部预测状态相互污染会导致严重爆音或杂音。
2. **静噪超时释放在前端维护**：`DraARLv1` 没有专门的“松手结束包”。收到有效语音帧即点亮频道激活态并启动约 **`600ms`** 的释放定时器，后续持续来包则重置定时器；连续 600ms 无新帧后清除当前说话人显示与通联计时。
3. **自动播放与手动兜底**：Web 端与部分移动端 WebView 若无手势无法直接启动音频上下文，请设计静默等待 + 手动开启按钮/页面点击触发激活。

---

## 7. 管理配置接口参考（管理员 JWT）

下列接口供站点管理员或第三方管理控制台配置公共大屏开关、白名单及并发限制（均需 `Authorization: Bearer <admin-jwt>`）：

| Method | Path | 说明 |
|---|---|---|
| `GET` | `/api/config/public-monitor` | 读取当前大屏配置 `config`、可选公开实体群组 `available_groups`、已自动剔除的无效组 `pruned_group_ids`、允许区间 `limits` 及实时运行态计数 `stats`（`active_connections`、`uplink_rejected_total`） |
| `PUT` | `/api/config/public-monitor` | 全量校验并保存大屏全局开关、并发配额与看板目录，持久化后实时通知 `WSConnectionManager.ReconcileMonitorConnections` 对当前在线匿名连接进行分组同步或超限断开 |
| `PUT` | `/api/admin/groups/:id/public-monitor` | 单群组粒度接口（供群组弹窗设置调用）：以 `{"allowed": true, "board_ids": ["board-main"]}` 原子更新单个公开群组的公共大屏准入资格与所属看板归属，并立即在线收敛 |

> 安全约束：`public_monitor.*` 为保留配置前缀，通用配置修改接口（`PUT /api/config`）会显式拒绝写入该前缀。

### 配置参数范围与默认值

| 字段 | 默认值 | 允许范围 | 说明 |
|---|---:|---|---|
| `enabled` | `false` | `true` / `false` | 开启时要求 `allowed_group_ids` 与 `boards` 均非空 |
| `allowed_group_ids` | `[]` | 仅限已启用公开实体群组 | 对应数据库 `type = 1, status = 1, is_virtual = false`；私有组与虚拟互联组不可入选 |
| `boards` | `[]` | 最多 `32` 个看板 | 每个看板需含非空 `name`（≤64 字符）及合法 `id`（留空自动生成），至少含 1 个白名单内群组 |
| `max_connections` | `100` | `1 ~ 5000` | 全局匿名监听连接上限（同时仍受全局总 WS 池 `20000` 上限约束） |
| `max_connections_per_ip` | `3` | `1 ~ 20` | 单来源 IP 最大同时在线匿名连接数 |
| `max_groups_per_board` | `12` | `1 ~ 16` | 单个看板允许包含的最大频道数（硬上限 `16`） |

---

## 8. 多平台快速对接示例

### 8.1 Web / TypeScript 协议解析示例

```typescript
const HEADER_SIZE = 90

export interface MonitorVoicePacket {
  callsign: string
  devModel: number
  ssid: number
  sourceGroupId: number
  opusPayload: Uint8Array
}

function decodeCString(bytes: Uint8Array, start: number, len: number): string {
  let end = start
  const max = Math.min(bytes.length, start + len)
  while (end < max && bytes[end] !== 0) end++
  return new TextDecoder('utf-8').decode(bytes.subarray(start, end)).trim()
}

export function decodeMonitorPacket(buffer: ArrayBuffer): MonitorVoicePacket | null {
  if (buffer.byteLength <= HEADER_SIZE) return null
  const bytes = new Uint8Array(buffer)
  const view = new DataView(buffer)

  // 1. 魔数校验 "DraA" + 长度一致性校验 + Type=5 校验
  if (
    bytes[0] !== 0x44 || bytes[1] !== 0x72 || bytes[2] !== 0x61 || bytes[3] !== 0x41 ||
    view.getUint16(4, false) !== buffer.byteLength ||
    bytes[48] !== 5
  ) {
    return null
  }

  const devModel = bytes[49]
  const ssid = bytes[50]
  const callsign = decodeCString(bytes, 54, 32) || 'UNKNOWN'
  const sourceGroupId = view.getUint32(86, false)
  if (!Number.isInteger(sourceGroupId) || sourceGroupId <= 0) return null

  const opusPayload = bytes.subarray(HEADER_SIZE)
  if (opusPayload.length === 0) return null

  return { callsign, devModel, ssid, sourceGroupId, opusPayload }
}
```

### 8.2 微信小程序对接示例

> 上线提示：需在微信公众平台配置 `request` 与 `socket` 合法域名；由于小程序 `wx.request` 会携带 `Referer: https://servicewechat.com/...`，若直连服务端需确认部署方已在 `Web.AllowedOrigins` 放行 `https://servicewechat.com`（或经自有业务后端中转 `/api/public/monitor/config`）。此外，小程序内置 `<audio>` / `InnerAudioContext` 无法直接播放裸 Opus 帧，需借助小程序可用的 Opus WASM 解码库解码为 16kHz PCM 后通过微信 `WebAudioContext`（`wx.createWebAudioContext()`）输出播放。

```javascript
const BASE_HTTP = 'https://your-draarl-domain.example'
const BASE_WS = 'wss://your-draarl-domain.example'

// 1. 获取监听看板配置
wx.request({
  url: `${BASE_HTTP}/api/public/monitor/config`,
  method: 'GET',
  success(res) {
    if (res.statusCode !== 200 || !res.data?.data?.enabled) {
      console.warn('公共监听未开启:', res.data)
      return
    }
    const boards = res.data.data.boards || []
    if (boards.length === 0) return

    const activeBoard = boards[0]
    connectMonitorSocket(activeBoard)
  },
  fail(err) {
    console.error('拉取监听配置失败:', err)
  },
})

function connectMonitorSocket(initialBoard) {
  let currentBoard = initialBoard
  const socketTask = wx.connectSocket({
    url: `${BASE_WS}/ws/monitor?board_id=${encodeURIComponent(initialBoard.id)}`,
  })

  let pingTimer = null

  socketTask.onOpen(() => {
    // 建议每 25s 发送应用层文本心跳（严禁发送二进制帧）
    pingTimer = setInterval(() => {
      socketTask.send({ data: JSON.stringify({ type: 'ping' }) })
    }, 25000)
  })

  socketTask.onMessage((ev) => {
    // A. 控制消息（string）
    if (typeof ev.data === 'string') {
      try {
        const msg = JSON.parse(ev.data)
        if (msg.type === 'board_updated') {
          // 同步当前实际订阅的 board_id 与 group_ids
          console.log('看板订阅更新:', msg.data.board_id, msg.data.group_ids)
        } else if (msg.type === 'config_changed') {
          // 静默重新调用 GET /api/public/monitor/config 刷新组名和互联关系，无需重建 socketTask
        } else if (msg.type === 'error') {
          console.warn('控制指令告警:', msg.error, msg.message)
        }
      } catch (e) {
        console.warn('忽略非法控制消息:', e)
      }
      return
    }

    // B. 语音二进制帧（ArrayBuffer）
    if (ev.data instanceof ArrayBuffer) {
      // 调用第 8.1 节 decodeMonitorPacket(ev.data)
      // 调用第 6.2 节逻辑按 currentBoard.groups（直接命中 || linked_source_group_ids）归属频道
      // 调用第 6.3 节 splitOpusPayload 拆包后送入对应频道 Opus->PCM 解码器与播放器
    }
  })

  socketTask.onClose((res) => {
    if (pingTimer) clearInterval(pingTimer)
    console.log('连接关闭:', res.code, res.reason)
    // 注意：若 res.code === 1008 且 reason 为 monitor_disabled / monitor_capacity_reached /
    // monitor_ip_limit_reached / read_only_monitor 时不要无限自动重连
  })

  // 切换看板示例：socketTask.send({ data: JSON.stringify({ type: 'select_board', board_id: nextBoardId }) })
}
```
