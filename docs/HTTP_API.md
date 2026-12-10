# HTTP API

`prism serve` exposes the same tools as the MCP server over plain HTTP, for
clients that don't speak JSON-RPC stdio (curl, custom automation, CI glue).

```sh
prism serve [--port 8888] [dir]
```

Port resolution: `--port` flag > `port:` in `prism.yaml` > `8888`. If the
chosen port is busy, up to 5 free alternatives are offered (non-interactive
runs take the first automatically). The server indexes the project on startup.

## Security

The listener binds to `127.0.0.1` and every request is checked:

- `Host` must be a loopback name. This defeats DNS rebinding.
- `Origin`, when sent, must be the server's own origin.
- `POST` bodies must be `Content-Type: application/json`, so a cross-site
  form or `text/plain` post is refused.
- `Authorization: Bearer <token>` is required on every route except
  `GET /health`. The token is generated per run, printed once on stderr,
  and written to `.grove/serve.token` (mode 0600).
- Bodies are capped at 1 MB; the server has read and idle timeouts.

```sh
prism serve &
curl -s -H "Authorization: Bearer $(cat .grove/serve.token)" \
     -H "Content-Type: application/json" \
     -d '{"name":"Client.Status"}' http://127.0.0.1:8888/prism_lookup
```

To listen on another address, pass `--listen <addr>` with
`--token-file <file>`; the server refuses a non-loopback address without
one. There is still no TLS: put a TLS proxy in front of anything that
leaves the machine. Tools read arbitrary files under the project root.

## Routes

One fixed GET route:

| Route | Returns |
|---|---|
| `GET /health` | `{"status":"ok","version":"vX.Y.Z"}` |

Every dispatchable tool is a POST route named after the tool. The route list
derives from `core.DispatchableTools()`, the same list `pkg/kit` dispatches,
so the surfaces cannot drift:

```
POST /prism_query        POST /prism_change_impact           POST /prism_index
POST /prism_read         POST /prism_missing_implementations POST /prism_drift
POST /prism_search       POST /prism_dead_code               POST /prism_compact
POST /prism_lookup       POST /prism_rename_plan             POST /prism_feedback
POST /prism_node         POST /prism_map                     POST /prism_test_plan
POST /prism_references   POST /prism_cycles
POST /prism_resolve      POST /prism_verify
POST /prism_edges        POST /prism_arch_check
```

This is the dispatch surface (21 tools). Agents see one MCP tool, `prism`,
whose `op` covers search, query, read, lookup, change_impact, verify and
missing_implementations; the other routes are CLI and operator tools kept off
the agent's menu, callable by name here. `prism_savings` was removed in
v2.0.0.

## Request / response contract

- **Request body**: a single JSON object holding the tool's arguments. The
  argument names and types are each tool's schema in
  `internal/core/schema_tools.go` (since 2.0, MCP `tools/list` shows only the
  `prism` tool, not these). An empty body is allowed for tools with no
  required arguments.
- **Responses**:
  - `200` — tool result as JSON (shape identical to the MCP result payload)
  - `400` — request body was not valid JSON: `{"error":"..."}`
  - `500` — the tool returned an error (bad arguments included):
    `{"error":"..."}`
  - `401`, `403`, `415` — refused by the security checks below, as plain text:
    a missing or wrong bearer token, a non-loopback `Host` or foreign
    `Origin`, or a `POST` that is not `Content-Type: application/json`.

Argument validation errors surface as `500` with the tool's own message.

## Examples

Every request needs the token and the JSON content type:

```sh
H=(-H "Authorization: Bearer $(cat .grove/serve.token)" -H "Content-Type: application/json")

# Complete change set for a signature change
curl -s "${H[@]}" localhost:8888/prism_change_impact \
  -d '{"query": "ResponseWriter.Status"}'

# Context around anchor terms (terms is REQUIRED)
curl -s "${H[@]}" localhost:8888/prism_query \
  -d '{"terms": ["ledger"]}'

# Pure grep over the repo
curl -s "${H[@]}" localhost:8888/prism_search \
  -d '{"query": "TODO", "scope": "text", "limit": 50}'

# Diff completeness gate (nonzero "missed" means incomplete)
curl -s "${H[@]}" localhost:8888/prism_verify -d '{"base": "HEAD~1"}'

# No-argument tools take an empty body
curl -s "${H[@]}" -X POST localhost:8888/prism_drift
```
