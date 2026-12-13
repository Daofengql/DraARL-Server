# DraARL v2.0.1

本版本为 `v2.0.1` 正式版，在先前公共实时监听大屏（`/monitor`）预览版本的基础上，补齐第三方/小程序接入文档、后台群组级大屏配置交互重构及全系统自查修复。

- **公共实时监听大屏与第三方开放文档**：
  - 新增 [公共实时监听接口](api/14-公共实时监听接口.md) 文档（覆盖 `/api/public/monitor/config` 与 `/ws/monitor` 匿名只读二进制语音流/控制帧协议、小程序/第三方集成规范），并同步更新总览、路由索引、WebSocket 协议详解、错误码及 OpenAPI 规范。
  - 支持 `/monitor?board=<board_id>` URL 深度直达与浏览器 tab 同步，以及全屏大屏值守期间的 `Screen Wake Lock` 屏幕常亮管理。
- **管理员后台交互与监控体验优化**：
  - 将公共大屏群组白名单与看板分配操作从「站点配置 → 公共大屏」拆入「群组管理」弹窗及专用设置弹窗（`PUT /api/admin/groups/:id/public-monitor`），并在管理员群组列表返回 `public_monitor_allowed` 与 `public_monitor_boards` 摘要；站点配置侧新增实时匿名连接数与拦截数统计展示。
- **稳定性与状态同步修复**：
  - 修复公共大屏在看板改名、新增/删除副看板、变更其他看板群组及管理员删除用户触发级联删组时，在线 `/monitor` 连接与持久化配置未同步的问题。
  - 修复管理员「设备管理」分页切换未重新拉取后端数据、第 2 页发起搜索携带旧页码及总条数未传给分页器的问题。
  - 修复管理员「群组管理」首次打开重复请求 `/api/admin/groups`、「系统概览」接口恢复后错误状态未自动清除，以及监听卡片每秒时钟刷新导致 `React.memo` 失效的问题。

本版本复用现有数据库结构与 `site_configs` 键值存储，**无需手动调整数据库结构**；设备 DraARLv1 协议与既有硬件/客户端完全兼容。

发布前已通过本地 `go vet ./...`、`go test -count=1 ./...`、`go run ./tools/openapi -check`、`mkdocs build --strict`，以及前端 `eslint --max-warnings=0`、`tsc -b`、全量单测与生产构建验证。
