# 架构与性能总览

本栏目收录 DraARL Server 的系统模块设计、数据库模型、关键专题架构、前端工程规范与性能压测报告。

## 架构与数据模型

| 文档 | 内容说明 |
|---|---|
| [系统架构总览](system-overview.md) | 整体模块划分、UDP 核心、认证、语音转发、缓存与部署架构图。 |
| [数据字典](data-dictionary.md) | 数据库核心表、字段类型、索引、外键及 ER 图。 |
| [多中心群组互联](interconnect.md) | 独立站点间 HTTP 邀请准入、UDP 音频转发、仲裁与故障边界。 |
| [公共实时监听大屏设计](public-monitor.md) | 免登录只读 `/monitor` 的隔离边界、看板分组与多流混音设计。 |
| [前端组件规范](frontend-components.md) | `www` 前端公共组件、props、交互状态与可访问性要求。 |

## 性能与压测

| 文档 | 内容说明 |
|---|---|
| [UDP 转发压力测试](udp-benchmark.md) | 单机 fan-out 转发实测、瓶颈分析、Writer A/B 与容量建议。 |
| [幽灵多收与消息查询性能验证](ghost-message-benchmark.md) | 多收放大模型、百万行频道消息与十二万行发信记录分页验证。 |
