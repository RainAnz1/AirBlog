# 贡献指南 / Contributing to AirBlog

[简体中文](#简体中文) · [English](#english)

感谢你关注并参与 AirBlog 的开发！欢迎提交问题反馈、功能建议、文档完善和代码改动。

Thank you for your interest in contributing to AirBlog! Bug reports, feature proposals, documentation improvements, and pull requests are all welcome.

---

## 简体中文

### 提交 Issue

- **反馈 Bug**：请附上复现步骤、预期行为、实际结果以及 Go/浏览器版本。**提交前请务必移除日志或示例中的密码、会话 Cookie、MCP 令牌、Turnstile 密钥及真实访客 IP。**
- **功能建议**：请说明使用场景、希望解决的问题及预期交互。项目的需求与设计文档归档在 [`docs/`](docs/README.md)。
- **安全漏洞**：请勿在公开 Issue 中披露，请参阅 [SECURITY.md](SECURITY.md)。

### 本地开发与验证

1. Fork 本仓库并克隆到本地，确保已安装 **Go 1.26+**。
2. 从 `main` 分支切出你的功能或修复分支。
3. 修改代码后，请在提交前运行基础检查与测试：

```sh
gofmt -w ./cmd
go vet ./...
go test -count=1 ./...
```

如涉及前端导航、主题或交互改动，可按 [`.github/workflows/build.yml`](.github/workflows/build.yml) 中的步骤运行 `tests/navigation.test.cjs` 浏览器回归测试。

### 提交 Pull Request

- 保持改动聚焦，单个 PR 尽量只解决一个明确的问题或需求。
- 如果改动影响配置项、MCP 工具或用户可见行为，请同步更新 `README.md`、`README.zh-CN.md` 或 `docs/` 中的相关文档。
- 提交前检查 `git status` 与 `git diff`，确认未误提交数据库文件（`*.sqlite*`）、本地附件、Turnstile 配置或测试凭据。
- 在 PR 描述中简要说明改动内容、原因以及你的验证方式。

### 行为准则

参与本项目即表示你同意遵守 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)。

---

## English

### Opening Issues

- **Bug reports**: Include reproduction steps, expected behavior, actual behavior, and your Go/browser version. **Always redact passwords, session cookies, MCP tokens, Turnstile secrets, and real visitor IPs before sharing logs or examples.**
- **Feature proposals**: Describe the use case, problem to solve, and expected behavior. Project requirements and design notes live in [`docs/`](docs/README.md).
- **Security issues**: Do not open a public issue; please follow [SECURITY.md](SECURITY.md).

### Local Development & Verification

1. Fork and clone the repository with **Go 1.26+** installed.
2. Create a topic branch from `main`.
3. Format, vet, and test your changes before committing:

```sh
gofmt -w ./cmd
go vet ./...
go test -count=1 ./...
```

For frontend navigation, layout, or interactive UI changes, you can also run the Playwright browser suite in `tests/navigation.test.cjs` following [`.github/workflows/build.yml`](.github/workflows/build.yml).

### Pull Requests

- Keep changes focused on a single issue or feature.
- Update `README.md`, `README.zh-CN.md`, or `docs/` whenever configuration, MCP tools, or user-facing behavior changes.
- Inspect `git status` and `git diff` before pushing to ensure no SQLite files, local attachments, Turnstile configs, or credentials are staged.
- Explain what changed, why, and how you verified it in the PR description.

### Code of Conduct

Participation in this project is governed by [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).
