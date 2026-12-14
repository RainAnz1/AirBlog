# AirBlog 首版框架

## 开发需求

- 公开前台保持单栏排版，提供文章列表和正文。管理员可以通过 Web 后台新建、编辑、发布、定时发布和转回草稿。
- 导入 UTF-8 的 `.md` 或 `.markdown` 文件时，按 YAML 的 `title`、`slug`、开头一级标题和文件名识别相应字段。后台会将文件解析到编辑器，提交时选择保存为草稿或发布。导入上限为 512 KiB。
- 后台显示最近 30 天的浏览量、独立访客 IP、页面统计和最近 100 条访问记录，明细可以按 IP 或页面路径筛选。浏览量统计成功打开的公开页面，访客量按 IP 去重。原始 IP 明细仅供管理员查看，过期记录自动清理。
- 每个 Agent 使用独立令牌，可在后台创建和撤销。只读 Agent 可以读取文章和汇总数据，编辑权限还可以创建、更新、导入、发布和定时发布文章。

## 技术选型

Go 的 `net/http` 与 `html/template` 提供路由和服务端渲染，模板和 CSS 随二进制一起打包。文章、登录会话、Agent 和访问记录保存在一个 SQLite 数据库中。Markdown 由 Goldmark 渲染，原始 HTML 和危险链接保持禁用。

发布时间以 UTC 保存，后台根据配置的时区解释和显示时间。公开页面只查询已经到达发布时间的文章，所以到点发布和服务重启都无需恢复队列。Web 编辑器和 MCP 共用数据校验和文章版本号，过期编辑会返回冲突。

## 运行配置

| 环境变量 | 默认值 | 用途 |
| --- | --- | --- |
| `AIRBLOG_ADMIN_PASSWORD` | 启动时必填 | Web 后台至少 12 字节的管理密码 |
| `AIRBLOG_ADDR` | `127.0.0.1:8080` | HTTP 监听地址 |
| `AIRBLOG_DB` | `data/airblog.sqlite3` | SQLite 文件路径 |
| `AIRBLOG_TIMEZONE` | `Asia/Shanghai` | 后台时间显示及定时发布的时区 |
| `AIRBLOG_SECURE_COOKIES` | `false` | 通过 HTTPS 访问时设为 `true` |
| `AIRBLOG_TRUSTED_PROXIES` | 空 | 可信反向代理的 CIDR，以逗号分隔 |

部署时可将二进制留在回环地址，由 HTTPS 反向代理保留站点的 `Host` 并转发客户端 IP。仅当请求来自已配置的可信代理时，AirBlog 才读取 `X-Forwarded-For`。`/healthz` 提供数据库连通性检查。

```sh
mkdir -p build
CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o build/airblog ./cmd/airblog
go test ./...
```

## 接入 Agent

1. 登录后台，在「Agent 管理」中创建令牌并选择权限。令牌只显示一次。
2. 在 MCP 客户端添加 Streamable HTTP 服务，URL 为站点地址加 `/mcp`，请求头使用 `Authorization: Bearer <令牌>`。
3. 用 `list_posts` 和 `get_post` 查看文章及当前版本，`site_stats` 查看汇总。授予编辑权限后，客户端还会发现 `save_post`、`import_markdown` 和 `set_publication`。定时发布传入带时区偏移的 RFC 3339 时间，例如 `2027-01-01T09:00:00+08:00`。

Codex 的 Streamable HTTP 配置示例。先将令牌放入启动 Codex 的环境变量 `AIRBLOG_MCP_TOKEN`，再注册服务。

```sh
codex mcp add airblog --url http://127.0.0.1:8080/mcp --bearer-token-env-var AIRBLOG_MCP_TOKEN
```
