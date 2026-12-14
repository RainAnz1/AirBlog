# AirBlog 首版框架

## 开发需求

- 首页单独展示最新文章，其他文章可以切换列表或网格视图。归档和标题搜索只显示已发布文章，正文保持单栏阅读。后台支持按标题和发布状态筛选、编辑、发布、定时发布和转回草稿。
- 首页从每篇文章开头的 1500 个字符中提取首段文字和首张可用的 HTTPS 或站内资源图片。最新文章使用固定的湖景插画，列表前两项缺图时使用内置插画。
- 编辑器可以用工具栏插入 Markdown 格式。预览由登录后的 `POST /admin/posts/preview` 生成，沿用公开正文的渲染规则，不保存文章。按 Ctrl 或 Command 加 S 会保存并保持现有发布状态。已发布文章的修改会立即生效，定时发布需要单独确认。
- 导入 UTF-8 的 `.md` 或 `.markdown` 文件时，按 YAML 的 `title`、`slug`、开头一级标题和文件名识别相应字段。后台会将文件解析到编辑器，提交时选择保存为草稿或发布。导入上限为 512 KiB。
- 后台显示最近 30 天的浏览量、独立访客 IP、页面统计和最近 100 条访问记录，明细可以按 IP 或页面路径筛选。浏览量统计成功打开的公开页面，访客量按 IP 去重。原始 IP 明细仅供管理员查看，过期记录自动清理。
- 每个 Agent 使用独立令牌，可在后台创建和撤销。只读 Agent 可以读取文章和汇总数据，编辑权限还可以创建、更新、导入、发布和定时发布文章。

## 技术选型

Go 的 `net/http` 与 `html/template` 提供路由和服务端渲染，模板、CSS、原生 JavaScript 和插画随二进制一起打包。文章、登录会话、Agent 和访问记录保存在一个 SQLite 数据库中。Markdown 由 Goldmark 渲染，原始 HTML 和危险链接保持禁用。

界面参考 [Liquid Glass UI 布局指南](https://liquidglass.onemorethink.dev/docs/layout)，使用原生控件实现，未引入 React。首页卡片在 WebGL2 可用时对本地插画做折射，静止时无需逐帧渲染。浏览器不支持 WebGL2 时使用 CSS 磨砂背景。主题和布局偏好保存在浏览器本地。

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
