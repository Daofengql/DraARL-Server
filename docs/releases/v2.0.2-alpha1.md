# DraARL v2.0.2-alpha1

本版本基于 `v2.0.1`，修复 UDP 设备上线接收者缓存竞态并补充 `FanoutSender` 限频错误日志，同时合入 Go 1.27.5 / 前端依赖与 MinIO 构建修复。

- **UDP 在线接收者缓存竞态修复**：离线设备重新上线时先写入 `OnlineTime` 与 `ISOnline = true`，再调用 `syncDeviceConnPool(...)`，并在并发离线残留同地址槽位时兜底调用 `InvalidateDomainReceiverCache()`，避免最长 30 秒的下行黑洞。
- **FanoutSender 限频可观测日志**：新增基于原子 CAS 的 10 秒限频日志，在 UDP 写错误（含 `enobufs` / `would_block` / `too_large` 与样例地址）、过期/世代失效丢帧、writer 队列挤出及同步兜底写入失败时输出 `[UDP][FANOUT]` 上下文日志。
- **依赖与容器构建修复**：合入 `v2.0.1` 后的安全依赖升级（Go 1.27.5、npm 开发依赖、MinIO 模块固定伪版本并在构建镜像中安装 git）。
- **回归测试**：补充 `TestHeartbeatOfflineToOnlineImmediatelyVisibleInReceiverCache` 与 `TestAllowFanoutLogRateLimits`，已通过 `go test -race` 定向竞态测试与 `go build ./...`。

本版本不涉及数据库迁移或协议字段变更，与既有 DraARLv1 设备和客户端完全兼容。
