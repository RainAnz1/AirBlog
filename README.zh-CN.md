# AirBlog

[English](README.md)

AirBlog 是一个用 Go 和 SQLite 开发的轻量动态博客。Web 后台支持 Markdown 编辑和导入、文章附件、立即或定时发布、浏览量统计和访客 IP 明细。AI Agent 可以使用独立令牌连接内置的 MCP 接口。

## 本地启动

需要 Go 1.26 或更新版本。按提示输入至少 12 个字符的后台密码。

```sh
printf 'AirBlog 后台密码: '
read -rs AIRBLOG_ADMIN_PASSWORD
printf '\n'
export AIRBLOG_ADMIN_PASSWORD
go run ./cmd/airblog
```

启动后打开[博客首页](http://127.0.0.1:8080/)或 [Web 管理后台](http://127.0.0.1:8080/admin/)。数据库默认保存到 `data/airblog.sqlite3`。

在后台创建 Agent 后，用 Bearer 令牌连接 `http://127.0.0.1:8080/mcp`，传输方式为 Streamable HTTP。Codex 接入示例和部署参数见[首版框架与配置](docs/initial-framework.md)。

## 参与贡献

反馈问题、提出需求或提交改动，请参阅[贡献指南](CONTRIBUTING.md)。

## 许可证

AirBlog 使用 [MIT 许可证](LICENSE)。
