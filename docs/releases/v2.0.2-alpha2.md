# DraARL v2.0.2-alpha2

本版本基于 `v2.0.2-alpha1`，对齐 `DraARL-Box32 v1.0.0` 硬件型号定义并扩展 Box32 云端在线配置能力。

- **Box32 型号定义对齐**：确立 `3=Box32-ANA`（内置射频模拟版）、`4=Box32-ANA-E`（外置电台模拟版，固定低电平触发，不再下发极性配置），移除废弃的 `5=Box32-MIX` 并保持 `BoxV1-RF (1)` / `BoxV1-EX (2)` 完全兼容；固件管理白名单同步收敛至 `1–4`。
- **Box32 云端在线配置扩展（TLV `0x16–0x19`）**：为 `Box32-ANA (3)` 与 `Box32-ANA-E (4)` 新增 OLED 亮度（`oled_brightness`，`0x16`）、OLED 自动息屏（`oled_sleep_s`，`0x17`）、BLE HID PTT 开关（`ble_enabled`，`0x18`）与 HID 按键码（`ble_key`，`0x19`）的双向配置同步、严格参数校验及前后端配置弹窗支持。
- **前端频率卡修复与构建**：补全 `Box32-ANA (3)` 默认频率卡解析，同步更新 `openapi.json`、协议文档与 API 说明。
- **回归测试**：新增并更新 `internal/udphub`、`internal/handler`、`internal/protocol` 及前端 `deviceModel` 单元测试，通过 `go test`、`go build ./...`、Vitest 与前端生产构建验证。

本版本不涉及数据库表结构迁移，新增 TLV 字段与既有 `BoxV1` 及旧版 `Box32` 固件向后兼容。
