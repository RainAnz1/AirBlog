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

- **Single Binary** — Pure-Go SQLite (`CGO_ENABLED=0`) with embedded HTML templates, CSS, vanilla JavaScript, and illustrations. When moving a site, keep the database, attachments directory, and any Turnstile configuration together.
- **Site identity and subscriptions** — Configure your blog name, description, public URL, RSS feed, canonical links, and XML sitemap. Share a stable `/p/<id>` link that follows the post when its slug changes.
- **Liquid Glass Reading Experience** — List and grid layouts, archives, title search, dark and light themes, collapsible outlines, code copying, and links to adjacent posts. WebGL2 refraction falls back to frosted glass in CSS.
- **Markdown Writing & Portability** — Import Markdown with YAML frontmatter, paste screenshots, preview posts, and save with `Ctrl/Cmd+S`. Restore previous versions, export active posts as a ZIP, or recover trashed posts as drafts.
- **Flexible Publishing** — Save drafts, publish immediately, or schedule future posts in your configured timezone (stored in UTC; no background job queue required).
- **Chunked Article Attachments** — Attach downloadable files up to 500 MB via 1 MiB resumable chunks, with HTTP Range download support, publication-aware access control, and automatic orphan cleanup.
- **Built-in Traffic Analytics** — Filter 30 days of page views, distinct visitor IPs, and top pages by IP or path. Totals cover every match. Only admins can view the latest 100 matching visits.
- **Native MCP Integration** — Give each agent a revocable Bearer token with read, draft-only, or publishing access over Streamable HTTP. A writing assistant can prepare drafts for human review.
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

**Back up before upgrading.** The first start upgrades the database to schema v4. Older binaries cannot open it. Stop the old service and back up the database, attachment directory, and any Turnstile configuration together. The Markdown ZIP excludes images, attachments, and version history.

### Writing and recovery

- Use **插入图片** to select a PNG, JPEG, GIF, or WebP image up to 10 MiB. You can also paste or drop an image into the Markdown body. **添加附件** keeps files in the download section.
- **历史版本** lets you load and review the last 10 text versions of a post, including edits made through MCP. Saving restores the title, slug, and Markdown while keeping the current attachments and publication state.
- **复制永久链接** copies the post's stable link. It opens only while the article is public.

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
| `AIRBLOG_SITE_NAME` | `AirBlog` | Blog name, up to 60 characters |
| `AIRBLOG_SITE_DESCRIPTION` | *(empty)* | Homepage and RSS description, up to 200 characters |
| `AIRBLOG_SITE_URL` | *(empty)* | Public origin such as `https://blog.example.com`, without a path |
| `AIRBLOG_SECURE_COOKIES` | `false` | Set to `true` when serving over HTTPS |
| `AIRBLOG_TRUSTED_PROXIES` | *(empty)* | Comma-separated trusted reverse-proxy CIDRs for `X-Forwarded-For` |

Setting `AIRBLOG_SITE_URL` enables canonical links on the homepage and individual posts. With visitor verification off, the footer links to `/feed.xml` for the 20 latest public posts. A sitemap is available at `/sitemap.xml`. Both XML endpoints return 404 if the public URL is missing or Turnstile is enabled.

In the article library, **导入与导出** exports all drafts, scheduled posts, and published articles, regardless of the active filters. The archive excludes attachments and trashed posts. Extract the ZIP to import individual Markdown files as drafts. **回收站** keeps a post's slug and attachments until you restore it or confirm permanent deletion by typing the slug. There is no automatic purge.

> Allow request bodies of `1 MiB` for attachment chunks, `2 MiB` for post saves, and `4 MiB` for MCP. If your reverse proxy uses one limit, set it to `4 MiB`. AirBlog still applies the smaller limits per route. For HTTPS deployments, set `AIRBLOG_SECURE_COOKIES=true` and configure `AIRBLOG_TRUSTED_PROXIES`.

### Optional Cloudflare Turnstile

To protect public pages, attachment downloads, and admin sign-in with Cloudflare Turnstile, create a `0600` JSON file at `<AIRBLOG_DB>.turnstile.json` containing `SiteKey`, `SecretKey`, `Hostname`, and a 32-byte hex `SigningKey`. AirBlog loads this file at startup only and never exposes Turnstile keys via the web UI. See [docs/initial-framework.md](docs/initial-framework.md) for full instructions.

---

## AI Agent & MCP Integration

AirBlog exposes a Streamable HTTP MCP endpoint at `/mcp`:

1. Sign in to `/admin/` and open **Agent Management** (`/admin/agents`).
2. Create a **Read**, **Draft only**, or **Edit and publish** token. Copy it before leaving the page.
3. Connect your MCP client to `http://127.0.0.1:8080/mcp` with `Authorization: Bearer <token>`.

Example with Codex CLI:

```sh
export AIRBLOG_MCP_TOKEN="<your-agent-token>"
codex mcp add airblog --url http://127.0.0.1:8080/mcp --bearer-token-env-var AIRBLOG_MCP_TOKEN
```

| Permission | Access |
| --- | --- |
| Read (`read`) | `list_posts`, `get_post`, and `site_stats`, including access to drafts and scheduled posts |
| Draft only (`draft`) | All read tools, plus `save_post` and `import_markdown` for creating, importing, or editing drafts |
| Edit and publish (`write`) | All active posts, including scheduled and published content, plus `set_publication` |

In `list_posts`, use `query` for a title or slug fragment or an exact `/posts/<slug>` or `/p/<id>` path. Filter by `status` with `draft`, `scheduled`, or `published`. Omit `slug` in `save_post` to keep an existing URL.

---

## Development & Testing

```sh
go vet ./...
go test -count=1 ./...
```

The manually triggered [GitHub Actions build workflow](.github/workflows/build.yml) runs the [navigation](tests/navigation.test.cjs) and [editor](tests/editor.test.cjs) browser tests on a disposable instance.

For detailed architecture, database schema notes, attachment behavior, and deployment details, see [`docs/initial-framework.md`](docs/initial-framework.md).

---

## Contributing & Community

- **Contributing**: See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines on reporting bugs, proposing features, and opening pull requests.
- **Security**: Please report security vulnerabilities privately as described in [SECURITY.md](SECURITY.md).
- **Code of Conduct**: Participation in this project is governed by the [Code of Conduct](CODE_OF_CONDUCT.md).

## License

AirBlog is open-source software licensed under the [MIT License](LICENSE).
