# Security Policy

## Reporting a Vulnerability

If you discover a security vulnerability in Folio, please report it privately via GitHub Security Advisories at:

https://github.com/petal-labs/folio/security/advisories/new

Please do **not** open a public GitHub issue for security-sensitive reports. Include:
- Affected Folio version (`folio --version`)
- Steps to reproduce or proof-of-concept
- Potential impact

## Security Model & Best Practices

- **Never store plaintext tokens in `config.yaml`:** Always use `folio token create --name <agent> --save` (which writes only SHA-256 digests with `0600` file permissions) or `token_env` environment variable references.
- **Bind to loopback by default:** `folio serve` binds to `127.0.0.1:9820` by default. If you bind `--host 0.0.0.0`, always enable authentication (`auth.tokens` or `auth.oauth2`) and terminate TLS (`--tls-cert`/`--tls-key` or a reverse proxy such as Caddy/Tailscale).
- **DNS rebinding & CORS defense:** Folio uses Cortex's `pkg/mcpauth` Origin/Host validation middleware, which rejects non-loopback browser origins unless explicitly listed in `server.allowed_origins`.
- **Per-agent namespace scoping:** Use `--projects <slug1,slug2>` with `folio token create` to restrict individual agent credentials to specific projects.
