# 安全策略 / Security Policy

[简体中文](#简体中文) · [English](#english)

## 简体中文

### 支持的版本

AirBlog 目前处于持续演进阶段，安全修复仅针对 `main` 分支的最新提交提供。

### 报告安全漏洞

如果你在 AirBlog 中发现了安全漏洞（如认证绕过、XSS、路径遍历、附件越权下载、MCP 鉴权问题等），**请勿通过公开 Issue 报告**。

请通过以下私密方式提交：

- 在 GitHub 仓库的 **Security → Advisories** 页面点击 **Report a vulnerability**（私密漏洞报告）。

提交时请尽量包含：

- 漏洞类型与影响范围
- 最小可复现步骤或概念验证（PoC）
- 可能的修复建议（可选）

### 部署安全建议

- 为 `AIRBLOG_ADMIN_PASSWORD` 设置高强度随机密码（至少 12 字节）。
- 生产环境务必通过 HTTPS 反向代理对外服务，并设置 `AIRBLOG_SECURE_COOKIES=true`。
- 仅在 `AIRBLOG_TRUSTED_PROXIES` 中配置真实可信的反向代理网段。
- 数据库文件、`.attachments` 目录及 `.turnstile.json` 文件均包含敏感或私有数据，请确保权限受限且不被静态文件服务器公开，也切勿提交到 Git 仓库。

---

## English

### Supported Versions

Security fixes are provided on the latest `main` branch.

### Reporting a Vulnerability

If you discover a security vulnerability in AirBlog (such as authentication bypass, XSS, path traversal, unauthorized attachment access, or MCP token issues), **please do not report it in a public GitHub issue**.

Instead, please report it privately via:

- **GitHub Private Vulnerability Reporting**: go to the repository's **Security → Advisories** tab and click **Report a vulnerability**.

Please include:

- A clear description of the vulnerability and its potential impact
- Minimal steps to reproduce or a proof of concept
- Suggested remediation (if you have one)

### Deployment Security Checklist

- Use a strong, unique value for `AIRBLOG_ADMIN_PASSWORD` (at least 12 bytes).
- Serve AirBlog behind an HTTPS reverse proxy in production and set `AIRBLOG_SECURE_COOKIES=true`.
- Only list trusted proxy CIDRs in `AIRBLOG_TRUSTED_PROXIES`.
- Keep the SQLite database, `.attachments` directory, and `.turnstile.json` (`0600`) outside public web roots and never commit them to version control.
