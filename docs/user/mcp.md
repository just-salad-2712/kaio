# Using KAIO with an AI assistant (MCP)

`kaio mcp serve` is a [Model Context Protocol](https://modelcontextprotocol.io)
server on stdin/stdout (spec 300). It gives an assistant KAIO's diagnostics and
knowledge, and nothing else: every tool only reads, whatever the identity can do.

## Set up

1. Create the read-only identity and use it in a kubeconfig context
   (`kaio rbac --role reader -f kaio.yaml | kubectl apply -f -`, then bind your user or a ServiceAccount to `kaio-reader`).
2. Register the server with your MCP client. Most clients take a command and
   arguments, for example:

   ```json
   {
     "mcpServers": {
       "kaio": {
         "command": "kaio",
         "args": ["mcp", "serve", "-f", "/path/to/kaio.yaml", "--context", "demo-cluster-reader",
                  "--knowledge-dir", "/path/to/runbooks", "--audit-log", "/path/to/kaio-mcp.audit.jsonl"]
       }
     }
   }
   ```

The server reads `kaio.yaml` at start (it must be valid) and contacts the
cluster on the first call that needs it. If the identity can apply, it prints a
warning on stderr and stays read-only.

## What the assistant gets

| Tool | What it does |
|---|---|
| `kaio_list_addons` | built-in addons and how `kaio.yaml` configures them |
| `kaio_status` | installed versions and workload readiness (installation record) |
| `kaio_doctor` | findings with evidence and remediation; paginated with `cursor` |
| `kaio_explain_finding` | the knowledge document of a rule ID |
| `kaio_plan` | what `kaio apply` would change (client mode; changes nothing) |
| `kaio_validate` | offline validation of a `kaio.yaml` sent as text; not stored |
| `kaio_search_knowledge` | BM25 search over the knowledge pack and your runbooks |
| `kaio_get_runbook` | an addon's runbook, or its sections relevant to a symptom |

Resources: `kaio://config` (effective config, redacted), `kaio://catalog`,
`kaio://findings/{rule-id}`, `kaio://knowledge/{path}`.
Prompts: `troubleshoot-addon`, `security-review`.

Every tool result is an envelope (`schemaVersion: kaio.io/mcp/v1alpha1`):
`data` is computed by KAIO; `clusterData.items` holds text copied from cluster
objects (event and condition messages), marked untrusted, stripped of control,
ANSI, zero-width and bidi characters, NFKC-normalized, redacted and limited to
2 KiB each. A result stays under 64 KiB; longer lists continue with `nextCursor`.
Errors are `isError` results with `{code, message, hint}`.

## What leaves your machine

KAIO sends nothing anywhere. Your MCP client decides what reaches its model:
tool results, which never contain Secret data (KAIO never reads Secrets, and
secret-shaped strings are redacted as a second line of defense), and your
local runbooks when the assistant searches them.

## Audit

Every tool call, resource read and prompt is one JSON line: time, actor (OS
user), transport, client name/version, tool, SHA-256 of the canonical
arguments, result and error code, duration and bytes returned. Arguments are
never logged. Records go to `--audit-log`, else to the file of `spec.audit`,
else to stderr (stdout carries the protocol).
