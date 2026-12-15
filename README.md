<div align="center">

<img src="cmd/airblog/assets/airblog.svg" alt="AirBlog" width="72" />

# AirBlog

**A lightweight, single-binary dynamic personal blog built with Go and SQLite.**

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)](go.mod)
[![SQLite](https://img.shields.io/badge/Database-SQLite-003B57?logo=sqlite&logoColor=white)](https://sqlite.org/)
[![MCP Ready](https://img.shields.io/badge/MCP-Streamable%20HTTP-6E56CF)](docs/initial-framework.md)

[简体中文](README.zh-CN.md) · [Documentation](docs/README.md) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

</div>

**AirBlog** combines a calm, distraction-free reading experience with a built-in Web admin dashboard, chunked file attachments, privacy-conscious traffic analytics, optional Cloudflare Turnstile protection, and a native **Model Context Protocol (MCP)** endpoint for AI agents.

---

## Highlights

- **Single Binary, Zero External Services** — Pure-Go SQLite (`CGO_ENABLED=0`) with embedded HTML templates, CSS, vanilla JavaScript, and illustrations. Deploy one executable and one database file.
- **Liquid Glass Reading Experience** — Featured latest-post hero, list/grid layout switcher, chronological archive, title search, dark/light theme toggle, and optional WebGL2 refraction with CSS frosted-glass fallback.
- **Markdown Writing & Import** — Built-in Markdown editor with formatting toolbar, server-side preview, `Ctrl/Cmd+S` quick save, optimistic revision locking, and `.md` / `.markdown` file import with YAML frontmatter parsing.
- **Flexible Publishing** — Save drafts, publish immediately, or schedule future posts in your configured timezone (stored in UTC; no background job queue required).
- **Chunked Article Attachments** — Attach downloadable files up to 500 MB via 1 MiB resumable chunks, with HTTP Range download support, publication-aware access control, and automatic orphan cleanup.
- **Built-in Traffic Analytics** — Track 30-day page views, distinct visitor IPs, top pages, and recent visit logs with IP/path filtering (admin-only).
- **Native MCP Integration** — Issue revocable per-agent Bearer tokens (`read` or `write` scope) so AI agents such as Codex or other MCP clients can read stats, draft posts, import Markdown, and schedule publications over Streamable HTTP.
- **Security by Default** — Goldmark rendering with raw HTML and unsafe links disabled, Cross-Origin protection, strict CSP, login rate limiting, trusted proxy CIDR support, and optional startup-configured Cloudflare Turnstile verification.

---

## Quick Start

### Prerequisites

- **Go 1.26** or later

### Run Locally

Set an admin password of at least 12 bytes and start the server:

```sh
printf 'AirBlog admin password: '
read -rs AIRBLOG_ADMIN_PASSWORD
printf '\n'
export AIRBLOG_ADMIN_PASSWORD
go run ./cmd/airblog
```

Once running, open:

- **Blog**: [http://127.0.0.1:8080/](http://127.0.0.1:8080/)
- **Admin Dashboard**: [http://127.0.0.1:8080/admin/](http://127.0.0.1:8080/admin/)
- **Health Check**: [http://127.0.0.1:8080/healthz](http://127.0.0.1:8080/healthz)

By default, data is stored in `data/airblog.sqlite3` and uploaded attachments in `data/airblog.sqlite3.attachments/`.

### Build a Static Binary

```sh
CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o airblog ./cmd/airblog
```

---

## Configuration

AirBlog is configured through environment variables:

| Variable | Default | Description |
| --- | --- | --- |
| `AIRBLOG_ADMIN_PASSWORD` | *(required)* | Admin dashboard password (minimum 12 bytes) |
| `AIRBLOG_ADDR` | `127.0.0.1:8080` | HTTP listen address |
| `AIRBLOG_DB` | `data/airblog.sqlite3` | Path to the SQLite database file |
| `AIRBLOG_TIMEZONE` | `Asia/Shanghai` | Timezone for admin timestamps and scheduled publishing |
| `AIRBLOG_SECURE_COOKIES` | `false` | Set to `true` when serving over HTTPS |
| `AIRBLOG_TRUSTED_PROXIES` | *(empty)* | Comma-separated trusted reverse-proxy CIDRs for `X-Forwarded-For` |

> **Reverse Proxy Note**: When enabling article attachments behind Nginx/Caddy/etc., ensure the proxy allows request bodies of at least `1 MiB` (for chunked uploads). For HTTPS deployments, set `AIRBLOG_SECURE_COOKIES=true` and configure `AIRBLOG_TRUSTED_PROXIES`.

### Optional Cloudflare Turnstile

To protect public pages, attachment downloads, and admin sign-in with Cloudflare Turnstile, create a `0600` JSON file at `<AIRBLOG_DB>.turnstile.json` containing `SiteKey`, `SecretKey`, `Hostname`, and a 32-byte hex `SigningKey`. AirBlog loads this file at startup only and never exposes Turnstile keys via the web UI. See [docs/initial-framework.md](docs/initial-framework.md) for full instructions.

---

## AI Agent & MCP Integration

AirBlog exposes a Streamable HTTP MCP endpoint at `/mcp`:

1. Sign in to `/admin/` and open **Agent Management** (`/admin/agents`).
2. Create an agent token with **Read** or **Write** permission (tokens are shown once).
3. Connect your MCP client to `http://127.0.0.1:8080/mcp` with `Authorization: Bearer <token>`.

Example with Codex CLI:

```sh
export AIRBLOG_MCP_TOKEN="<your-agent-token>"
codex mcp add airblog --url http://127.0.0.1:8080/mcp --bearer-token-env-var AIRBLOG_MCP_TOKEN
```

Available MCP tools:

- **Read scope**: `list_posts`, `get_post`, `site_stats`
- **Write scope**: `save_post`, `import_markdown`, `set_publication`

---

## Development & Testing

```sh
go vet ./...
go test -count=1 ./...
```

End-to-end browser navigation tests live in [`tests/navigation.test.cjs`](tests/navigation.test.cjs) and are also run automatically in the [GitHub Actions build workflow](.github/workflows/build.yml).

For detailed architecture, database schema notes, attachment behavior, and deployment details, see [`docs/initial-framework.md`](docs/initial-framework.md).

---

## Contributing & Community

- **Contributing**: See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines on reporting bugs, proposing features, and opening pull requests.
- **Security**: Please report security vulnerabilities privately as described in [SECURITY.md](SECURITY.md).
- **Code of Conduct**: Participation in this project is governed by the [Code of Conduct](CODE_OF_CONDUCT.md).

## License

AirBlog is open-source software licensed under the [MIT License](LICENSE).
