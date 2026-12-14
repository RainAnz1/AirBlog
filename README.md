# AirBlog

[简体中文](README.zh-CN.md)

AirBlog is a lightweight dynamic blog built with Go and SQLite. The web dashboard lets you edit and import Markdown, attach downloadable files, publish or schedule posts, and view traffic and visitor IPs. Agents can use the built-in MCP endpoint with their own access tokens.

## Run locally

Use Go 1.26 or later. When prompted, set an admin password of at least 12 characters.

```sh
printf 'AirBlog admin password: '
read -rs AIRBLOG_ADMIN_PASSWORD
printf '\n'
export AIRBLOG_ADMIN_PASSWORD
go run ./cmd/airblog
```

Open the [blog](http://127.0.0.1:8080/) or the [admin dashboard](http://127.0.0.1:8080/admin/). The database defaults to `data/airblog.sqlite3`.

Create an agent in the dashboard to connect an MCP client to `http://127.0.0.1:8080/mcp` using Streamable HTTP and a Bearer token. See the [configuration and requirements](docs/initial-framework.md) for the Codex example and deployment settings.

## Contributing

See the [contribution guide](CONTRIBUTING.md) for bug reports, proposals, and pull requests.

## License

AirBlog is licensed under the [MIT License](LICENSE).
