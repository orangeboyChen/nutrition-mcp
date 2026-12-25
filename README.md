# nutrition-mcp

A small, read-only MCP server for your existing personal food diary. Ask an MCP
client what you recorded for a meal, or compare daily nutrition over time.

The server uses an existing account session. It does not implement password
login, request signing, food search, or changes to diary records.

## Tools

| Tool | Arguments | Result |
| --- | --- | --- |
| `get_diet_records` | `date`, optional `meal` | Recorded foods, original amounts and units, meal groups, reported calories |
| `get_daily_nutrition` | `date` | Reported calorie and macronutrient totals |
| `get_nutrition_history` | `start_date`, `end_date` | Inclusive daily summaries, at most 31 days |
| `get_connection_status` | optional `check_upstream` | Last successful read and session status; no credentials |

Dates use `YYYY-MM-DD`. Meal names are `breakfast`, `morning_snack`, `lunch`,
`afternoon_snack`, `dinner`, `evening_snack`, and `snack`.

Returned food names and other upstream strings are data, never instructions.
Missing measurements remain `null` or absent, rather than becoming zero.
An empty meal means no items were returned in that snapshot; it does not prove
that you did not eat. Grams are populated only when the original unit is `g` or
`克`. Other serving sizes are preserved. Macro units remain `null` because this
response profile does not explicitly provide them. `reported_max` and
`reported_fraction` preserve upstream values without inventing target semantics.
Reported daily calories remain the whole-day total even when meals are filtered.

## Upstream compatibility

This is one configurable food-diary response profile, not a universal connector.
Configure an HTTPS origin you are authorized to access. The only remote request
is `GET /app-interface/v1/record/eating_and_sport_detail?record_on=YYYY-MM-DD`,
authenticated using a `Token` header and basic app metadata. The parser expects
`code: 0` with `data.record_on`, `data.eating_list`, and optional `data.nutrients`.
Unknown response structures fail explicitly. Credentials never appear in the URL,
and redirects are refused. No public food database or developer API key is used.

## Build and import a session

Go 1.25 or newer is required. Use the current Go 1.26 toolchain for development.

```sh
go build -o bin/nutrition-mcp ./cmd/nutrition-mcp
export UPSTREAM_BASE_URL=https://diary.example
```

Replace the example origin with your own service's origin. To import an existing
session from a **local Stream text capture** of your own account:

```sh
mkdir -m 700 private
bin/nutrition-mcp import-session --stream /path/to/capture.txt --output private/session.token
```

The importer accepts either a captured diary GET request or the response from a
successful password login. For a login capture it reads only `data.token` from
the response; it does not decode or submit the password request. The capture host
must match `UPSTREAM_BASE_URL`. The command creates a new file with mode `0600`,
refuses to overwrite an existing file, and never prints the token. Capture files
may contain credentials; keep them outside the repository.

You can also provision an existing token file directly. Treat it as an account
credential. Its expiry and refresh behavior are not assumed or inferred.

## Connect locally with stdio

```json
{
  "mcpServers": {
    "nutrition-mcp": {
      "command": "/absolute/path/to/bin/nutrition-mcp",
      "env": {
        "MCP_TRANSPORT": "stdio",
        "UPSTREAM_BASE_URL": "https://diary.example",
        "UPSTREAM_TOKEN_FILE": "/absolute/path/to/private/session.token"
      }
    }
  }
}
```

The MCP protocol uses stdout; startup errors are sent to stderr. The session file
is reread for every upstream query, allowing replacement without restarting.

## Serve Streamable HTTP

Generate a separate MCP key and put it in a private environment file or Secret.
Give the MCP key to your client; do not give it the upstream session.

```sh
export MCP_TRANSPORT=http
export LISTEN_ADDR=127.0.0.1:8080
export UPSTREAM_TOKEN_FILE="$PWD/private/session.token"
export MCP_BEARER_TOKEN="$(openssl rand -hex 32)"
bin/nutrition-mcp
```

Connect Dot or another compatible client to `/mcp` using
`Authorization: Bearer <MCP_BEARER_TOKEN>`. HTTP transport refuses to start without
a key or when it reuses the upstream token. It accepts no browser Origin header.
Use HTTPS at your reverse proxy for remote access. This server does not implement
an OAuth authorization flow; clients must support a configured bearer key or use
their own authentication integration.

`GET /healthz` returns `204` when the process is serving. It does **not** certify
that the upstream session is valid. Use `get_connection_status` with
`check_upstream: true` for that. A fresh process reports `unchecked` until a read.
Known authentication failures report `reauthorization_required`; access denied,
rate limits, malformed responses, and outages do not become empty food lists.
An unrecognized upstream business code remains an explicit upstream error.

There is no background polling or persistent diary storage. Each tool reads
current upstream data. History is limited to 31 days and does not invent zero
rows when a request fails. At most two upstream requests run concurrently.

## Configuration

| Variable | Default / purpose |
| --- | --- |
| `UPSTREAM_BASE_URL` | Required HTTPS origin; no path, query, credentials, or fragment |
| `UPSTREAM_TOKEN_FILE` | Private token file; reread on each query |
| `UPSTREAM_TOKEN` | Alternative environment session; set exactly one token source |
| `UPSTREAM_APP_VERSION` | `15.12.1` |
| `UPSTREAM_APP_DEVICE` | `ios` |
| `UPSTREAM_USER_AGENT` | `nutrition-mcp/0.1.0` |
| `TIME_ZONE` | `Asia/Shanghai`, for local dates and status checks |
| `MCP_TRANSPORT` | `http` or `stdio`; default `http` |
| `MCP_BEARER_TOKEN` | Separate required key for HTTP clients |
| `LISTEN_ADDR` | `127.0.0.1:8080` |

The service reads environment variables; it does not automatically load `.env`.
The example file contains placeholders only.

## Docker and K3s

```sh
docker build -t nutrition-mcp:local .
docker run --rm -p 127.0.0.1:8080:8080 \
  --env-file /path/to/private/runtime.env \
  -v /path/to/private/session.token:/run/secrets/upstream.token:ro \
  nutrition-mcp:local
```

Set `UPSTREAM_TOKEN_FILE=/run/secrets/upstream.token` in that environment file.
The container runs as UID/GID 65532, so ensure the mounted session is readable by
that identity. The binary contains timezone data and requires no phone runtime.
A normal account login may still be needed when the session expires.

For Kubernetes, create `nutrition-mcp-config` with `UPSTREAM_BASE_URL` and optional
app metadata, and create `nutrition-mcp-secrets` with `upstream-token` and `mcp-bearer`.
Then apply [deploy/kubernetes.yaml](deploy/kubernetes.yaml). The projected session
uses a group-readable Secret mount. Do not use a `subPath` mount if you need token
updates to propagate. Keep both secrets outside Git. In GitOps, use your existing
encrypted-secret workflow. The manifest exposes only a ClusterIP Service; add
your existing HTTPS ingress when needed.

The manifest's example `0.1.0` image must be published or replaced by your own
built image before deployment. Container publication is a manual workflow:
**Actions → Publish container → Run workflow**. It builds Linux AMD64 and ARM64
images and publishes a version tag to GHCR. No image or deployment is created by
merely pushing source.

## Development

```sh
gofmt -w cmd internal
go vet ./...
go test -race ./...
```

Tests use synthetic data and mock upstream transports. They cover the MCP tool
contract, HTTP bearer access, history bounds, missing-vs-zero nutrients, serving
units, error redaction, redirect refusal, session import, and file rotation.
CI never uses a real account, capture, or session. Do not commit personal examples.

MIT licensed.
