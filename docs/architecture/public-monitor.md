# 公共实时监听大屏（Public Live Monitor）设计方案

> **文档状态**：本设计已在 `v2.0.1` 落地，对外接口契约以 [公共实时监听接口](../api/public-monitor.md) 为准  
> **适用仓库**：`DraARL-Server`

---

## 1. 目标定位与核心原则

在现有平台之上增加一个**由管理员可控开启的公共、免登录、纯实时无线电监听大屏页面**，定位为台站值守、俱乐部展示、活动现场投屏及访客即时旁听看板。

### 核心边界（Must Have / Must Not）

| 维度 | 设计约束 |
|---|---|
| **访问权限** | 公开免登录、无需账号审核；管理员可通过后台开关随时开启或关闭 |
| **顶栏入口** | 公共顶栏及移动端菜单动态联动：开启时显示入口，关闭时彻底隐藏 |
| **配置范围** | 第一层：**总的可监听群组池**（仅限启用的公开群组 `type=1`）；第二层：**二次分组**（按场景把白名单组拆成多个大屏看板，避免单屏订阅过多影响性能） |
| **并发保护** | 管理员后台可配置**全局最大匿名监听连接数**与**单 IP 最大并发连接数** |
| **消息与历史** | **零历史记录**：不拉取、不展示、不存储任何历史消息或 WAV 录音；**只处理并显示 Type 5 (`DraARLTypeOpus16K`) 音频**，忽略 Type 4 文本消息 |
| **隐私脱敏** | 隐藏在线设备数、用户总数、旁听人数、用户名、昵称、头像；**仅显示 `#群组ID · 群组名称` 与当前发言的 `呼号-SSID`** |
| **只读安全** | 无 PTT、不申请麦克风权限、禁止上行发送任何音频或文本；不占用 `ghostsession` 个人配额，不写入设备表和通信录音 |
| **混音与调音** | 前端客户端多流 Opus 混音；卡片上的静音/音量滑块**仅调整前端音量**，后端不维护单访客单频道静音映射 |
| **互联组去重** | 虚拟互联组跨组转发时，即使多个互联组同时在当前看板被选中，也保证**画面只显示一次、音频只播放一次** |
| **视觉与结构** | 延续项目现有 Blueprint 蓝图视觉主题（直角边框、日/夜间模式），借鉴“实时监控多卡片网格”结构：PC 端多个并列卡片（一卡一组），底部带实时音频条，有语音时卡片周围发光 |

---

## 2. 整体架构设计

### 2.1 数据流与隔离边界

```mermaid
flowchart LR
    Admin["管理员后台 SiteConfigPage"] -->|"配置开关/白名单/二次分组/并发上限"| ConfigDB["MySQL site_configs + 内存缓存"]
    ConfigDB -->|"公开开关"| PublicConfigAPI["GET /api/config/public"]
    ConfigDB -->|"白名单/分组/互联映射"| MonitorMetaAPI["GET /api/public/monitor/config"]

    UDP["UDP 设备 / Ghost WS 发言"] -->|"Type 5 Opus16K"| Hub["udphub.MessageRouter"]
    Hub -->|"BroadcastToGroups (sharedWritePayload)"| Adapter["WSManagerAdapter"]

    Adapter -->|"已认证路径 (完整包)"| AuthWS["/ws (Ghost Session)"]
    Adapter -->|"匿名只读路径 (仅 Type 5 + 清空 Username)"| MonitorWS["/ws/monitor (Public Monitor)"]

    MonitorWS -->|"Opus 帧 + SourceGroupID"| Mixer["前端 MultiChannelAudioMixer"]
    Mixer -->|"每频道 GainNode + AnalyserNode"| Cards["PC 多列监听卡片 + 发光 + 音频条"]
```

### 2.2 为什么必须与现有 `/ws` 和 `/api/radio/*` 隔离

1. **认证与配额隔离**：现有 `pkg/websocket/auth.go` 强依赖 HttpOnly Cookie `ws_token`（JWT）、已审核用户及 `ghostsession.Global`（要求 `OwnerID > 0`，受 `MaxSessionsPerOwner = 8` 限制）。匿名监听不应伪造用户账号，也不能污染在线设备列表。
2. **数据与内存隔离**：现有 `www/src/services/radioService.ts` 与 `RadioPage.tsx` 会把语音转存为 WAV Blob、每 15 秒同步 `/api/groups/:id/messages` 历史记录，并启用 `RadioTabCoordinator` 单标签互斥。监听大屏去掉这些逻辑后，7×24 小时挂机不会持续累积内存，也不会触发多标签互相踢下线。
3. **转发与播放性能控制**：通过“二次分组”，访客同一时刻只订阅当前选中分组内的群组（例如建议单分组最多 8~16 个频道），后端扇出流量与浏览器 WASM `OpusDecoder` 并发解码数始终可控。

---

## 3. 后台配置与数据模型设计

### 3.1 配置存储方案

复用项目现有的 `SiteConfigRepository`（`internal/gormdb/site_config.go`）与 `cache.GetConfigCache()` 体系，新增配置分类 `CategoryPublicMonitor = "public_monitor"`（与 `aprs`、`comm_config`、`registration`、`access_discovery` 模式一致），无需修改核心业务表外键结构。

建议配置结构（JSON 序列化或按 key 存储在 `site_configs`）：

```go
type PublicMonitorGroupBoard struct {
    ID       string `json:"id"`        // 二次分组唯一标识（如 uuid/slug）
    Name     string `json:"name"`      // 二次分组名称（如 "全网值守"、"华东区"）
    GroupIDs []int  `json:"group_ids"` // 该看板包含的群组 ID（必须在 AllowedGroupIDs 内，且去重保序）
}

type PublicMonitorConfig struct {
    Enabled              bool                      `json:"enabled"`                 // 公共大屏总开关（默认 false）
    AllowedGroupIDs      []int                     `json:"allowed_group_ids"`       // 总的可监听公开群组白名单
    Boards               []PublicMonitorGroupBoard `json:"boards"`                  // 二次分组列表
    MaxConnections       int                       `json:"max_connections"`         // 全局最大匿名监听并发数（如默认 100）
    MaxConnectionsPerIP  int                       `json:"max_connections_per_ip"`  // 单 IP 最大匿名连接数（如默认 3）
    MaxGroupsPerBoard    int                       `json:"max_groups_per_board"`    // 单二次分组上限保护（如默认 12，硬上限 <= 16）
}
```

### 3.2 后台校验规则

1. **群组白名单合法性**：
   * `allowed_group_ids` 必须过滤掉不存在、已禁用（`status != 1`）、虚拟互联组（`is_virtual = true`）及**私有群组（`type != 1`）**。
   * 群组 999（`models.GroupIDPublicMin`）作为全网互联默认公开组，在组列表选择中应可被正常勾选。
2. **二次分组校验**：
   * 每个 `board.group_ids` 只能包含 `allowed_group_ids` 中的群组 ID；
   * 单个二次分组的频道数不得超过上限（例如 `MaxGroupsPerBoard`，硬上限建议不超过 16），从后台保存时就卡住“单屏过多频道拖垮转发与前端解码”的风险；
   * **兼容兜底**：如果管理员开启了大屏并选了 `allowed_group_ids`，但尚未手动建立二次分组（`boards` 为空），后台校验可提示至少建一个分组，或自动按固定分片/默认分组（截断在上限内）提供，建议直接在后台 UI 引导“从总白名单选入二次分组”，逻辑最清晰。
3. **并发限制参数范围**：
   * `max_connections`：允许范围例如 `1 ~ 5000`（默认 `100`）；
   * `max_connections_per_ip`：允许范围例如 `1 ~ 20`（默认 `3`）。
4. **群组变更联动**：
   * 当某个公开群组在后台被改为私有、禁用或删除时，公开配置读取接口和 WS 路由校验实时过滤掉不再符合条件的群组，并对已连接的匿名端立即生效（或强制断开刷新）。

---

## 4. 后端 API 与匿名 WebSocket 协议设计

### 4.1 HTTP 接口设计

#### 1) 扩展现有公开配置接口 `GET /api/config/public`

在 `SiteConfigHandler.GetPublicConfigs`（`internal/handler/site_config.go`）返回字段中增加轻量布尔字段：

```json
{
  "monitor_enabled": true
}
```

* **用途**：供未登录和已登录前端在 `ConfigContext` 启动时判断顶栏是否显示“实时大屏”入口，避免未开启大屏时产生多余请求。

#### 2) 公共大屏元数据接口 `GET /api/public/monitor/config`（无需认证，带 IP 限流）

* 当 `Enabled == false` 时返回 `404` / `403`（如 `monitor_disabled`）。
* 当 `Enabled == true` 时，**仅返回公开展示必需的最小字段**（绝不返回设备数、在线数、用户名、私有组）：

```json
{
  "code": 200,
  "data": {
    "enabled": true,
    "boards": [
      {
        "id": "board-1",
        "name": "重点值守频道",
        "groups": [
          {
            "id": 999,
            "name": "全网互联",
            "linked_source_group_ids": [1001, 1002]
          },
          {
            "id": 1005,
            "name": "应急频道",
            "linked_source_group_ids": []
          }
        ]
      }
    ]
  }
}
```

> **关于 `linked_source_group_ids`**：由后端基于 `udphub.GetHalfDuplexDomainGroupIDs(groupID)` 计算该卡片所属互联连通域内的所有源群组 ID，用于前端唯一路由与展示跨组互联过来的语音（见第 5 节）。

#### 3) 管理员配置接口（挂在 `admin` 路由组）

* `GET /api/config/public-monitor`：读取当前配置 + 可选公开群组列表（供后台选择器使用）。
* `PUT /api/config/public-monitor`：校验并保存配置，使缓存失效；**若 `enabled` 从开变为关，或并发上限/白名单缩小，立即通知运行态对现有匿名监听连接执行一次校验/裁剪或断开**；同时写入操作审计日志 `oplog.AddLog`。

---

### 4.2 匿名只读 WebSocket `/ws/monitor` 设计

#### 1) 握手与准入控制

* **路由**：`GET /ws/monitor`（挂载在 `s.engine`，经 `originGuardMiddleware` 与 `checkOrigin` 校验）。
* **前置检查**：
  1. 检查 `PublicMonitorConfig.Enabled == true`；
  2. 检查全局匿名连接数 `< max_connections`；
  3. 检查客户端真实 IP（`c.ClientIP()`，尊重 `HTTPTrustedProxyCIDRs`）当前活跃连接数 `< max_connections_per_ip`；
  4. 不校验 `ws_token`，不查询用户表，不注册 `ghostsession.Global`。
* **初始订阅**：
  * 可通过 query 参数指定 `board_id`（例如 `/ws/monitor?board_id=board-1`），若未传或无效则默认取第一个可用 `board`。
  * **绝对不接受客户端任意传入 `group_ids` 数组**，所有订阅群组集合完全由服务端根据 `board_id` 在后台已保存的 `Boards` 白名单中查出！这从根本上杜绝了客户端越权订阅私有组或绕过单组上限的可能。

#### 2) 帧处理与安全只读策略

* **客户端 -> 服务端**：
  * **文本控制帧**（JSON）：仅支持切换二次分组，例如 `{"type":"select_board","board_id":"board-2"}`。服务端校验合法性后原子更新该连接订阅的 `RxGroupIDs`，并回推 `{"type":"board_updated","data":{"board_id":"board-2","group_ids":[...]}}`；
  * **心跳/Pong**：WebSocket 标准 Ping/Pong 保活（如 30s Ping，90s 读超时），也可兼容轻量 JSON/Binary 心跳；
  * **二进制 `DraARLTypeOpus16K` / `DraARLTypeTextMessage`**：匿名连接**一律禁止上行发射**，收到直接丢弃并记录异常计数（或直接按协议违规关闭连接 `ClosePolicyViolation`）。
* **服务端 -> 客户端（与 `WSManagerAdapter.BroadcastToGroups` 集成）**：
  * 复用 `WSConnectionManager` 的 `globalGroupIndex`（或独立的 `monitorGroupIndex` + `monitorConns`）：建议在 `WSConnectionManager` 中单独维护 `monitorConns` 与按 `groupID` 索引的 `monitorGroupIndex`（或复用 `WSManagerAdapter.BroadcastToGroups` 统一遍历），实现一次音频帧构造、零拷贝共享写队列投递。
  * **严格类型过滤**：`BroadcastToGroups` 在向匿名大屏连接扇出时，**仅投递 `packetType == protocol.DraARLTypeOpus16K`（Type 5）**，直接跳过 `DraARLTypeTextMessage`（Type 4）。
  * **数据包头脱敏**：
    * 发往匿名连接前，基于已有 `WithSourceGroupID` 副本进一步擦除 `Username`（偏移 `6:38` 清零）和 `DevicePassword`（偏移 `38:48` 清零），仅保留 `CallSign`（偏移 `54:86`）、`SSID`（偏移 `50`）、`SourceGroupID`（偏移 `86:90`）与 `DATA`（Opus 载荷）。
    * 同一 `groupID` 域内的所有匿名连接共享同一份“已脱敏的 `sharedWritePayload`”，即使几百个访客同时监听，服务端也**只构造 1 份脱敏包**，内存与 CPU 开销极低。
  * **慢连接保护**：沿用 `writeQueue`（有界队列 + `wsMaxVoiceFrameAge` 过期丢帧 + 写超时断连），防止个别网络极差的游客卡死广播协程。

---

## 5. 互联组（GroupLink）唯一性映射方案

当用户启用两个或多组互联时，遵循**“后端只发 1 份，前端唯一归属 1 张卡片”**的原则：

1. **后端天然去重**：
   * `WSManagerAdapter.BroadcastToGroups` 内部对每条 WS 连接使用 `seenSessions` 去重。即便某次二次分组同时选了互相连通的组 A 和组 B，组 A 发言时，服务端只会向该大屏 WS 连接发送 **1 帧**数据包，包头里的 `SourceGroupID = A`。
2. **前端唯一落位算法**：
   * 设当前看板中按展示顺序排列的卡片群组列表为 `boardGroups = [G1, G2, ..., Gn]`。
   * 收到 `SourceGroupID = S` 的 Type 5 语音包时，确定其归属目标卡片 `targetGroupId`：
     * **情况 1（直接命中）**：若 `S` 本身就在 `boardGroups` 中 -> `targetGroupId = S`（即使同屏还有与 `S` 互联的其他组，也只亮 `S` 这张卡，不重复显示在其他卡片上）。
     * **情况 2（跨互联组命中）**：若 `S` 不在 `boardGroups` 中，按 `boardGroups` 顺序查找第一个满足 `group.linked_source_group_ids.includes(S)` 的卡片 `Gk` -> `targetGroupId = Gk`。
     * **情况 3（未命中）**：若均不匹配（例如切换分组瞬间残留的在途包），直接丢弃。
3. **混音流唯一性**：
   * `MultiChannelAudioMixer` 使用 `streamKey = "${targetGroupId}:${callsign}-${ssid}"`（配合 `S` 作为来源标识校验），且由于后端已去重下发，同一发言者无论关联了多少互联组，在前端都只会产生**唯一 1 个解码流、唯一 1 路混音、唯一 1 张高亮卡片**。
   * 音量控制直接作用在 `targetGroupId` 对应的 `GainNode` 上（如果某卡片被访客静音，`targetGroupId` 的 `GainNode` 为 `0`，声音静音但该卡片仍继续点亮显示 `呼号-SSID`）。

---

## 6. 前端架构与页面交互设计

### 6.1 路由与顶栏联动

1. **路由注册（`www/src/App.tsx`）**：
   * 新增公开懒加载路由 `/monitor` -> `PublicMonitorPage`，放在公开路由区（无需 `ProtectedRoute` / `ApprovedRoute`）。
2. **顶栏入口（`www/src/components/layout/PublicHeader.tsx`）**：
   * 在 `navItems` 中根据 `useConfig().config.monitor_enabled` 条件插入 `{ label: '实时大屏', path: '/monitor', icon: <GraphicEqIcon /> }`（桌面端导航栏与移动端折叠菜单同步联动）。
   * 管理员在后台关闭开关后，触发 `window.dispatchEvent(new CustomEvent('config-updated'))`，`PublicHeader` 立即隐藏入口。

### 6.2 后台配置页面（`www/src/pages/settings/`）

在 `SiteConfigPage.tsx` 新增 Tab：**`公共大屏`**（对应 `PublicMonitorTab.tsx`），包含：

1. **基础与并发设置**：
   * 总开关：`开启公共实时监听大屏`（Switch）
   * 并发限制：`全局最大匿名连接数`、`单 IP 最大并发连接数`、`单分组频道上限`
2. **第一层：总的可监听组选择**：
   * 从公开群组列表（`type = 1, status = 1`）中多选勾选“允许上大屏的群组”（明确提示私有群组不可选）。
3. **第二层：二次分组编排**：
   * 支持新建/重命名/删除/排序二次分组（例如卡片式或列表编辑器），从第一层白名单中勾选分配到对应二次分组，实时显示 `已选 X / 上限 N` 提示，防止单组超限。

### 6.3 前端大屏页面（`www/src/pages/monitor/PublicMonitorPage.tsx`）

采用 `PublicPageLayout` + Blueprint 主题（等宽字体、直角网格、自适应亮/暗模式），结构借鉴参考图中间的 `实时监控` 极简卡片流：

#### 1) 顶部监控控制栏

* **左侧**：页面标题 / **二次分组切换栏（Tabs）**——如果只有 1 个分组则简洁展示分组名；多个分组可一键切换（切换时调用 WS `select_board` 并清理旧卡片状态）。
* **右侧**：
  * 连接状态指示灯（已连接 / 连接中 / 已断开 / 达到并发上限提示）；
  * **音频激活与总控**：针对浏览器自动播放策略，初始显示醒目的`点击开启监听音频`按钮（激活 `AudioContext`）；激活后变为`全局静音/恢复`按钮 + **总音量滑块**；
  * 可选：`全屏大屏模式`按钮（隐藏页眉或全屏 API，适合台站投屏值守）。

#### 2) PC 端多列并列卡片网格（手机端自适应 1~2 列）

每个二次分组内的群组渲染为一个独立卡片（例如 PC 宽屏 3~4 列并排，中屏 2 列，手机 1~2 列）：

```text
+--------------------------------------------------+
|  #999 · 全网互联                  [静音] [===o=]  |  <- 头部：仅群组 ID/名称 + 前端混音音量
|--------------------------------------------------|
|                                                  |
|   ● BG7XXX-7                                     |  <- 主体：空闲态显示"待机监听"；发言时大字显示 呼号-SSID
|                                                  |
|  ||||||||||||||||||||||||||||||||||||||||||||||  |  <- 底部：真实实时音频电平条 (AnalyserNode)
+--------------------------------------------------+
```

* **发光动效（Active TX Glow）**：
  * 当卡片正在接收 Type 5 语音包时（未过 600ms 释放超时），卡片激活：`borderColor` 切换为主题高亮色（如 `primary.main` / `secondary.main`），叠加柔和外发光 `boxShadow` 脉冲（尊重 `@media (prefers-reduced-motion: reduce)`）；
  * 一旦语音结束超过 600ms，发光熄灭，主区恢复为空闲待机提示，不留历史文本或时间记录。
* **底部实时音频条（Real Audio Bar）**：
  * 在 `MultiChannelAudioMixer`（`www/src/services/radio/opus.ts`）中为每个 `groupId` 的节点链增加可选的 `AnalyserNode`（挂在单频道解码汇聚节点后、`channelGain` 前或后按需配置）。
  * 通过 `requestAnimationFrame` 读取实时频域/时域能量绘制轻量级音频条（Canvas 或 20~30 根紧凑柱状条），只在有活跃流时启动动画帧，全部空闲时自动停止 `rAF` 节省 CPU。
* **零历史 / 零泄漏机制**：
  * 复用轻量化的 `MonitorRadioService`（仅包含匿名 WS 客户端 + `MultiChannelAudioMixer`，**不包含** `AudioCapture`、`opusFramesToWav`、`messageSyncService`、`RadioTabCoordinator`）。
  * 每个流只保留解码播放与 UI 600ms 熄灭定时器，收到帧直接进 `OpusDecoder` 解码进 Web Audio，不攒帧、不生成 Blob。

---

## 7. 待开工拆分清单（Implementation Roadmap）

确认开始实施后，建议按以下 5 个阶段推进并验证：

1. **阶段一：配置与数据层**
   * 在 `internal/gormdb/site_config.go`、`pkg/cache`、`internal/handler/site_config.go` 增加 `PublicMonitorConfig` 读写、校验与公开开关下发；
   * 编写配置校验单元测试（禁止私有组、禁止虚拟组、超限校验、并发参数边界）。
2. **阶段二：匿名只读 WS 与扇出隔离**
   * 在 `pkg/websocket/` 增加匿名监控连接管理、全局与单 IP 并发计数器、只读帧拦截、数据包头 `Username` 脱敏、`BroadcastToGroups` 仅 Type 5 扇出与共享 payload；
   * 在 `internal/server/server.go` 注册 `/api/public/monitor/config`、`/api/config/public-monitor` 与 `/ws/monitor`；
   * 编写后端单元测试（并发上限拒绝、单 IP 超限、上行语音/文本拦截、脱敏验证、互联组去重与关停实时断开）。
3. **阶段三：音频引擎增强（Per-Channel Analyser）**
   * 扩展 `www/src/services/radio/opus.ts` 中的 `MultiChannelAudioMixer`，为每个 `groupId` 提供低开销的实时电平读取方法（供卡片底部音频条使用）与独立音量控制，并补单元测试。
4. **阶段四：管理后台配置页与顶栏入口**
   * 在 `www/src/pages/settings/` 新增 `PublicMonitorTab.tsx` 并接入 `SiteConfigPage.tsx`；
   * 更新 `ConfigContext.tsx` 与 `PublicHeader.tsx` 实现入口按开关显示/隐藏。
5. **阶段五：公共监听大屏页面与验证**
   * 新增 `www/src/services/monitorService.ts` 与 `www/src/pages/monitor/PublicMonitorPage.tsx`（含多列并列卡片、发光边框、底部音频条、互联组唯一落位、桌面/移动端自适应及浏览器音频激活引导）；
   * 运行 `go test ./...`、前端 `npm run lint` / `npm run typecheck` / `npm run test` / `npm run build` 全量验证。
