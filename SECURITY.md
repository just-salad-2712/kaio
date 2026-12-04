# Security Policy

## Reporting a vulnerability

**Do not open a public issue.** Report privately via
[GitHub Security Advisories](../../security/advisories/new).

Please include: affected version/commit, reproduction steps, and impact.
We aim to acknowledge within 3 business days and to provide a fix or
mitigation plan within 30 days.

## Supported versions

Pre-1.0: only the latest release receives security fixes.

## Accidentally committed a secret?

1. **Revoke/rotate the credential first** — assume it is compromised the moment it is pushed.
2. Notify the maintainers privately.
3. History rewrite is secondary; rotation is what actually protects you.

## Security design principles

- KAIO never reads or returns Kubernetes `Secret` values through the CLI output or MCP tools.
- The MCP server is read-only by default; write tools require `--allow-write` and an approved plan ID.
- All MCP tool calls are audit-logged.
- Release artifacts are signed (cosign) and ship with an SBOM.
