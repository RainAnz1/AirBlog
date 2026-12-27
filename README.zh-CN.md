<div align="center">

<img src="cmd/airblog/assets/airblog.svg" alt="AirBlog" width="72" />

# AirBlog

**基于 Go 与 SQLite 构建的轻量级单文件动态个人博客系统。**

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)](go.mod)
[![SQLite](https://img.shields.io/badge/Database-SQLite-003B57?logo=sqlite&logoColor=white)](https://sqlite.org/)
[![MCP Ready](https://img.shields.io/badge/MCP-Streamable%20HTTP-6E56CF)](docs/initial-framework.md)

[English](README.md) · [需求与设计文档](docs/README.md) · [贡献指南](CONTRIBUTING.md) · [安全策略](SECURITY.md)

</div>

**AirBlog** 在提供清爽阅读体验的同时，内置了 Web 管理后台、分片文章附件、轻量级访问统计、可选的 Cloudflare Turnstile 人机验证，以及面向 AI Agent 的原生 **MCP（Model Context Protocol）** 接口。

---

## 核心特性

- **单二进制部署** — 使用纯 Go SQLite（`CGO_ENABLED=0`），模板、样式、原生 JS 与内置插画随程序打包。迁移时一并保留数据库、附件目录及已启用的验证配置。
- **站点个性化与订阅** — 自定义站名、首页简介和公开网址，提供 RSS 订阅、规范链接和 XML 站点地图。
- **Liquid Glass 阅读体验** — 支持列表和网格视图、归档、标题搜索与深浅色主题。长文有折叠目录，代码块可一键复制，文末可继续阅读相邻文章。浏览器不支持 WebGL2 时使用 CSS 磨砂背景。
- **Markdown 写作与迁移** — 导入带 YAML 元数据的 Markdown，预览后按 `Ctrl/Cmd+S` 保存。可下载当前文稿或[导出全部文稿](docs/initial-framework.md#文稿导出与回收站)，误删的文章可从回收站恢复为草稿。
- **灵活的发布工作流** — 支持草稿、立即发布与定时发布；发布时间按 UTC 存储、按配置时区展示，无需额外任务队列。
- **分片文章附件** — 支持最大 500 MB 的单文件附件，采用 1 MiB 分片上传并支持断点重试、HTTP Range 断点下载、与文章发布状态联动的访问控制，以及孤儿附件自动清理。
- **内置访问统计** — 按 IP 和页面路径筛选近 30 天的浏览量、独立访客 IP 和热门页面。汇总覆盖全部匹配记录，仅管理员可查看最近 100 条明细。
- **原生 MCP 接口** — 可在后台为不同 AI Agent 签发独立的只读或编辑 Bearer 令牌，通过 Streamable HTTP 连接 `/mcp`，实现文章查询、统计读取、草稿写入、Markdown 导入与定时发布。
- **默认安全** — Goldmark 渲染禁用原始 HTML 与危险链接，内置跨站请求保护、严格 CSP、登录限流、可信代理 CIDR 校验，并支持启动时加载的 Cloudflare Turnstile 验证。

---

## 快速开始

### 环境要求

- **Go 1.26** 或更高版本

### 本地运行

按提示设置至少 12 字节的后台管理密码后启动服务：

```sh
printf 'AirBlog 后台密码: '
read -rs AIRBLOG_ADMIN_PASSWORD
printf '\n'
export AIRBLOG_ADMIN_PASSWORD
go run ./cmd/airblog
```

启动后可访问：

- **博客首页**：[http://127.0.0.1:8080/](http://127.0.0.1:8080/)
- **Web 管理后台**：[http://127.0.0.1:8080/admin/](http://127.0.0.1:8080/admin/)
- **健康检查**：[http://127.0.0.1:8080/healthz](http://127.0.0.1:8080/healthz)

默认情况下，SQLite 数据库保存在 `data/airblog.sqlite3`，文章附件保存在 `data/airblog.sqlite3.attachments/`。

**从旧版升级前请先备份。** 本版首次启动时会把数据库升级到 v3，旧版程序无法直接读取 v3。请在停服后一起备份 SQLite 数据库、附件目录和已启用的验证配置。文稿 ZIP 只包含文章文本和元数据。

### 构建单文件二进制

```sh
CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o airblog ./cmd/airblog
```

---

## 环境变量配置

AirBlog 通过环境变量进行配置：

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `AIRBLOG_ADMIN_PASSWORD` | *（必填）* | Web 后台管理密码（至少 12 字节） |
| `AIRBLOG_ADDR` | `127.0.0.1:8080` | HTTP 监听地址 |
| `AIRBLOG_DB` | `data/airblog.sqlite3` | SQLite 数据库文件路径 |
| `AIRBLOG_TIMEZONE` | `Asia/Shanghai` | 后台时间展示与定时发布使用的时区 |
| `AIRBLOG_SITE_NAME` | `AirBlog` | 站点名称，最多 60 个字符 |
| `AIRBLOG_SITE_DESCRIPTION` | *（空）* | 首页和订阅简介，最多 200 个字符 |
| `AIRBLOG_SITE_URL` | *（空）* | 站点公开地址，例如 `https://blog.example.com`，不带路径 |
| `AIRBLOG_SECURE_COOKIES` | `false` | 通过 HTTPS 提供服务时请设为 `true` |
| `AIRBLOG_TRUSTED_PROXIES` | *（空）* | 可信反向代理的 CIDR 列表（逗号分隔），用于解析 `X-Forwarded-For` |

配置 `AIRBLOG_SITE_URL` 后，首页和文章页提供规范链接。未启用访客验证时，读者可以通过页脚的 `/feed.xml` 订阅最新 20 篇公开文章，搜索引擎可以读取 `/sitemap.xml`。未设置站点地址或启用 Turnstile 时，两个 XML 地址均返回 404。

> 反向代理需要为附件分片、文章保存和 MCP 请求分别允许 `1 MiB`、`2 MiB` 和 `4 MiB` 的请求体。可以统一设置为 `4 MiB`，由 AirBlog 按路由进一步限制。HTTPS 环境下请开启 `AIRBLOG_SECURE_COOKIES=true` 并正确配置 `AIRBLOG_TRUSTED_PROXIES`。

### 可选：Cloudflare Turnstile 人机验证

如需为公开页面、附件下载和后台登录启用 Cloudflare Turnstile 验证，请在服务器创建权限为 `0600` 的 `<AIRBLOG_DB>.turnstile.json` 文件，配置 `SiteKey`、`SecretKey`、`Hostname` 和 32 字节十六进制 `SigningKey`。程序仅在启动时读取该文件，Web 后台不提供密钥配置入口。详细步骤请参阅 [首版框架与配置](docs/initial-framework.md)。

---

## AI Agent 与 MCP 接入

AirBlog 在 `/mcp` 提供基于 Streamable HTTP 的 MCP 接口：

1. 登录 `/admin/`，进入 **Agent 管理**（`/admin/agents`）。
2. 创建新令牌并选择 **只读** 或 **编辑** 权限（令牌仅展示一次，请妥善保存）。
3. 在 MCP 客户端中配置服务地址 `http://127.0.0.1:8080/mcp`，并附加请求头 `Authorization: Bearer <令牌>`。

Codex CLI 接入示例：

```sh
export AIRBLOG_MCP_TOKEN="<your-agent-token>"
codex mcp add airblog --url http://127.0.0.1:8080/mcp --bearer-token-env-var AIRBLOG_MCP_TOKEN
```

内置 MCP 工具列表：

- **只读权限**：`list_posts`、`get_post`、`site_stats`
- **编辑权限**：`save_post`、`import_markdown`、`set_publication`

只读权限可以查看草稿。用 `list_posts` 的 `query` 查标题、别名片段或精确的 `/posts/别名` 路径，用 `status` 筛选 `draft`、`scheduled` 或 `published`。更新文章时省略 `slug` 即可保留原链接。

---

## 开发与测试

```sh
go vet ./...
go test -count=1 ./...
```

浏览器导航回归测试位于 [`tests/navigation.test.cjs`](tests/navigation.test.cjs)，并在 [GitHub Actions 构建工作流](.github/workflows/build.yml) 中自动执行。

更多架构设计、附件管理、Turnstile 配置及部署说明，请参阅 [`docs/initial-framework.md`](docs/initial-framework.md)。

---

## 参与贡献与社区

- **贡献指南**：提交 Bug 反馈、功能建议或 Pull Request 前，请阅读 [CONTRIBUTING.md](CONTRIBUTING.md)。
- **安全反馈**：如发现安全漏洞，请按照 [SECURITY.md](SECURITY.md) 中的指引进行私密反馈。
- **行为准则**：参与本项目讨论与协作需遵守 [行为准则](CODE_OF_CONDUCT.md)。

## 开源许可证

AirBlog 基于 [MIT 许可证](LICENSE) 开源。
