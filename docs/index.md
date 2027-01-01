---
title: DraARL Server 文档
---

<div class="docs-hero">
  <div>
    <p class="docs-kicker">DRAARL SERVER / DOCUMENTATION</p>
    <h1>从部署到设备接入，按角色快速查找。</h1>
    <p class="docs-lead">这套文档面向部署运维、平台管理员、普通用户、设备开发者和客户端开发者。所有目录与文件名均统一为英文路径，内容随 DraARL Server 源码维护，行为事实以当前代码、配置模板和根目录 <code>VERSION</code> 为准。</p>
    <div class="docs-actions">
      <a class="md-button md-button--primary" href="operations/deployment/">开始部署</a>
      <a class="md-button" href="api/">查看 API</a>
      <a class="md-button" href="protocols/draarl-v1/">DraARLv1 协议</a>
    </div>
  </div>
  <div class="docs-hero-meta">
    <span class="docs-meta-label">DOCUMENT STATUS</span>
    <strong>持续维护</strong>
    <span>GitHub Pages · MkDocs Material</span>
    <span>支持日/暗色主题切换、Mermaid 图表、全文搜索和代码复制</span>
  </div>
</div>

## 按场景进入

<div class="docs-card-grid">
  <a class="docs-card" href="operations/">
    <span class="docs-card-index">01</span>
    <strong>部署与运维</strong>
    <span>环境准备、Docker Compose、完整配置项、数据库迁移、后台、OTA 与故障排查。</span>
    <small>进入部署与运维 →</small>
  </a>
  <a class="docs-card" href="guide/">
    <span class="docs-card-index">02</span>
    <strong>使用指南</strong>
    <span>账号登录（含 Web 扫码）、控制台、设备绑定、群组、在线收发和通联日志。</span>
    <small>进入使用指南 →</small>
  </a>
  <a class="docs-card" href="protocols/">
    <span class="docs-card-index">03</span>
    <strong>设备与协议</strong>
    <span>设备快速接入、自主切组、DraARLv1 UDP 报文、WebSocket 与客户端资源分发。</span>
    <small>进入设备与协议 →</small>
  </a>
  <a class="docs-card" href="api/">
    <span class="docs-card-index">04</span>
    <strong>API 参考</strong>
    <span>完整 HTTP REST 接口、错误码、路由索引与自动生成的 OpenAPI 3.1 规范。</span>
    <small>进入 API 参考 →</small>
  </a>
  <a class="docs-card" href="architecture/">
    <span class="docs-card-index">05</span>
    <strong>架构与性能</strong>
    <span>系统架构图、数据字典、多中心互联、公共大屏设计与压测报告。</span>
    <small>进入架构与性能 →</small>
  </a>
  <a class="docs-card" href="releases/">
    <span class="docs-card-index">06</span>
    <strong>版本记录</strong>
    <span>各版本变更说明以及跨版本升级与回滚指引。</span>
    <small>进入版本记录 →</small>
  </a>
</div>

## 推荐阅读路径

### 新部署或运维人员

1. [系统架构总览](architecture/system-overview.md) 了解模块边界、数据流和部署形态。
2. [部署与发布](operations/deployment.md) 完成服务安装、启动与发布构建。
3. [配置文件与存储迁移参考](operations/configuration.md) 核对 `config.yaml` 与对象存储参数。
4. [数据库迁移与回退](operations/database-migrations.md) 与 [运维与排障](operations/troubleshooting.md) 处理升级和异常排查。

### 平台管理员与普通用户

1. [使用指南总览](guide/index.md) 了解站点导航与核心能力。
2. [账号、登录与权限](guide/accounts-and-auth.md) 完成注册、SSO 或 Web 扫码登录。
3. [设备与群组](guide/devices-and-groups.md) 与 [在线收发与通信记录](guide/radio-and-records.md) 使用设备绑定、切组与实时通联。
4. [管理员后台](operations/admin-console.md) 管理用户审批、设备、群组、站点配置与资源中心。

### 设备或客户端开发者

1. [设备与协议总览](protocols/index.md) 选择硬件、公网对讲机（NetRadio）、幽灵客户端或监听大屏接入路径。
2. [设备接入与 API 快速对接](protocols/device-integration.md) 了解动态码绑定与 `/api/device/self/*` 自主切组。
3. [DraARLv1 协议](protocols/draarl-v1.md) 实现 UDP 报文、设备型号与 TLV 参数同步。
4. [API 参考总览](api/index.md) 与 [WebSocket 协议](protocols/websocket.md) 完成前后端与实时媒体对接。

## 文档约定

- 版本事实以仓库根目录 `VERSION` 为准；配置默认值以 `config.yaml.example` 和 `internal/config/config.go` 为准。
- API 路由以 `internal/server/server.go` 和对应 handler 为准；机器可读规范位于 `docs/api/openapi.json`。
- `JWT` 表示 `Authorization: Bearer <access_token>`；`Admin` 表示管理员权限；`DeviceControl` 表示设备级短期自控凭证。
- 历史审计与验证报告归档在仓库 `docs/archive/` 目录中，默认不发布到在线文档站。

## 本地预览与构建

```bash
pip install -r docs/requirements.txt
mkdocs serve
```

严格构建检查：

```bash
mkdocs build --strict
```

GitHub Actions 工作流位于 `.github/workflows/docs-pages.yml`，会在 `master` 分支文档变更、手动触发或 Release 工作流成功后自动构建并发布到 [GitHub Pages](https://daofengql.github.io/DraARL-Server/)。
