# DraARL v2.0.1-alpha15

本版本新增管理员可控的公共实时监听大屏（`/monitor`）及多色实时语音跃动频谱，并对配置缓存与 WebSocket 扇出链路进行安全与性能优化。

- 新增公共实时监听大屏与匿名只读协议 `/ws/monitor`、`GET /api/public/monitor/config`、管理员接口 `GET/PUT /api/config/public-monitor`，并在 `/api/config/public` 中联动下发 `monitor_enabled` 控制公共顶栏/菜单入口。
- 严格遵循只读与隐私脱敏边界：禁止任何上行发送、零历史消息与零 WAV 留存、跳过 Type 4 文本并清零包头 `Username` 与 `DevicePassword` 字段，仅展示 `#群组ID · 群组名称` 与当前发言的 `呼号-SSID`；支持全局并发/单 IP 并发限制、单连接控制指令限流、握手-关闭并发防竞争及无效历史群组自动剔除告警。
- 前端支持两层白名单与二次分组看板切换、虚拟互联组唯一落位去重、配置热更新原地无感刷新、`256` 点 120Hz–4.4kHz 对数语音频谱分析与呼号正下方 28×12 多色分段 LED 跃动频谱展示。
- 顺带补齐 `GET /api/config/public` 的 `RegistrationConfig` 缓存、优化全站 `writeQueue` 底层切片回绕复用及单群组广播热路径内存分配，并在 `/metrics` 补充匿名大屏连接与上行拦截统计。

本版本复用现有 `site_configs` 键值表与既有迁移引擎，**无需手动调整数据库结构**（迁移版本仍为 5）；设备 DraARLv1 协议与既有硬件/客户端完全兼容。

发布前已通过全量 Go 单测与 `-race` 竞争检测、`go vet`、`golangci-lint`、OpenAPI 校验、前端 `eslint`/`tsc`/单测与构建、Hyper-V 实机 8 阶段 E2E 以及真实 Chromium UI 端到端验证。
