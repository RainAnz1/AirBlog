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

## 文章附件

在编辑器正文下方点击「添加附件」，或将多个文件拖到编辑区。单个文件上限为 500 MB（524,288,000 字节）。文件按 1 MiB 分片传输，反向代理需要允许至少 1 MiB 的请求体。上传中断时，在当前编辑页点击「重试」可从上个成功的分片继续。关闭或刷新页面后，未保存的文件需要重新选择。

上传完成后保存文章。附件显示在文章末尾，读者可以按文件名和大小选择下载，支持 HTTP Range 断点下载。公开链接只在所属文章已发布时有效，启用 Turnstile 后直接访问下载链接也需要访客验证。草稿和未到发布时间的文章只允许管理员在编辑器中下载附件。移除已保存的附件可在保存前撤销。MCP 修改文章时保留原附件。

数据库升级到版本 2 时新增附件表。文件内容保存在数据库文件路径追加 `.attachments` 的私有目录中，不要通过静态服务器公开该目录。首次升级前请备份数据库，旧版程序无法直接读取版本 2。升级后备份或迁移时请一起保存数据库和附件目录。程序启动时和每小时清理已移除、已取消以及超过 24 小时未更新的未绑定附件。

## GitHub Actions 构建

在 Actions 中选择 [Build AirBlog](../.github/workflows/build.yml)，点击 Run workflow 并选择分支。工作流在 GitHub 托管的临时环境里校验依赖，运行 Go 检查、测试及浏览器导航回归测试。测试使用临时数据库和随机密码，无需配置生产凭据。

成功后可下载 `airblog-linux-amd64-<提交 SHA>`，保留 7 天。压缩包中只有 `airblog` 和 `SHA256SUMS`。解压后可用 `sha256sum -c SHA256SUMS` 校验文件。构建不会登录服务器或部署。

提交前请检查暂存的文件及内容。将真实配置、数据库、备份、访客记录和密钥保存在仓库外。工作流会拦截部分误提交的敏感文件，但不能清除已推送的 Git 历史。

## 可选的 Cloudflare Turnstile 人机验证

1. 在 [Cloudflare Turnstile](https://dash.cloudflare.com/?to=/:account/turnstile) 添加小组件，主机名填博客使用的域名，不含协议、端口和路径。选择全球版（Rest of World）及托管模式，关闭预通行。支持仅 DNS 解析的站点，无需改动代理模式。
2. 由服务器管理员在数据库文件路径后追加 `.turnstile.json` 创建私有配置文件，权限设为 `0600`。JSON 对象包含四个字符串字段 `SiteKey`、`SecretKey`、`Hostname`（组件绑定的主机名）和 `SigningKey`（独立生成的 32 字节随机数，使用十六进制编码）。旧版配置可以直接沿用。不要将配置或备份放进仓库、静态资源或构建产物。
3. 程序仅在启动时读取配置。文件不存在时默认关闭，配置无效时拒绝启动。更换密钥需在服务端更新文件并重启服务，后台没有设置页面或修改接口。更换 `SigningKey` 会使旧访客凭证失效。
4. 启用后，访客首次访问首页、搜索、归档、文章或附件时会先验证，通过后同一浏览器可通行 24 小时。每次后台登录都需要独立验证和密码。服务端调用 [Siteverify](https://developers.cloudflare.com/turnstile/get-started/server-side-validation/) 校验结果、域名和用途。已经登录的会话继续有效。验证页不记入浏览量。MCP 仍使用 Bearer 令牌，健康检查和静态资源无需验证。

启用后，无法执行 JavaScript 或保存 Cookie 的客户端可能无法读取正文，包括搜索引擎。验证服务不可用时，未通过验证的请求不会被放行。

## 接入 Agent

1. 登录后台，在「Agent 管理」中创建令牌并选择权限。令牌只显示一次。
2. 在 MCP 客户端添加 Streamable HTTP 服务，URL 为站点地址加 `/mcp`，请求头使用 `Authorization: Bearer <令牌>`。
3. 用 `list_posts` 和 `get_post` 查看文章及当前版本，`site_stats` 查看汇总。授予编辑权限后，客户端还会发现 `save_post`、`import_markdown` 和 `set_publication`。定时发布传入带时区偏移的 RFC 3339 时间，例如 `2027-01-01T09:00:00+08:00`。

Codex 的 Streamable HTTP 配置示例。先将令牌放入启动 Codex 的环境变量 `AIRBLOG_MCP_TOKEN`，再注册服务。

```sh
codex mcp add airblog --url http://127.0.0.1:8080/mcp --bearer-token-env-var AIRBLOG_MCP_TOKEN
```
