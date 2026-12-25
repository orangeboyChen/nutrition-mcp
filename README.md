# nutrition-mcp

A small, read-only MCP server for your existing personal food diary. Ask an MCP
client what you recorded for a meal, or compare daily nutrition over time.

The server stores the session token and user key together in a local bbolt database.
If a diary read fails while the request is active, the server signs in once
and retries the read once. A failed refresh or second failed read clears both
values. Failed logins have a 30-second cooldown.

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

The server decodes the fixed origin, user agent and signing key from Base64 at startup. Anyone with the source can recover these values.
The server sends a signed JSON POST to
`/app-interface/v1/account/password_login` and uses
`data.token` and `data.user.user_key` as the Token and User-Key headers for diary reads.
A refresh includes the previous user key in the signed context. The initial login sends empty strings for
`user_key`, `token`, and `device_token` by default. When configured, the client sends the effective
`Device-Token` header and copies its value into the signed JSON field
`device_token`. The session `Token` comes from each successful login. The diary request
is `GET /app-interface/v1/record/eating_and_sport_detail?record_on=YYYY-MM-DD`,
authenticated using the session headers and basic app metadata. The parser expects
`code: 0` with `data.record_on`, `data.eating_list`, and optional `data.nutrients`.
Unknown response structures fail explicitly. Credentials never appear in the URL,
and redirects are refused. No public food database or developer API key is used.

## Run over HTTP

Use Go 1.26 and provide the credentials through your environment.

```sh
go build -o bin/nutrition-mcp ./cmd/nutrition-mcp
export UPSTREAM_USERNAME='your-login'
export UPSTREAM_PASSWORD='your-password'
export LISTEN_ADDR=127.0.0.1:8080
export MCP_BEARER_TOKEN="$(openssl rand -hex 32)"
bin/nutrition-mcp
```

Connect Dot or another compatible client to `/mcp` using
`Authorization: Bearer <MCP_BEARER_TOKEN>`. HTTP transport refuses to start without
a key or when it reuses the account password. It accepts no browser Origin header.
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
| `UPSTREAM_USERNAME` | Account login |
| `UPSTREAM_PASSWORD` | Account password |
| `UPSTREAM_DEVICE_TOKEN` | Optional device identifier. Overrides Device-Token in JSON. |
| `UPSTREAM_HEADERS_JSON` | Optional JSON object of fixed headers, e.g. `{"User-Agent":"example","App-Version":"1.0"}` |
| `MCP_BEARER_TOKEN` | Separate required key for HTTP clients |
| `SESSION_DB_PATH` | Local session file. Defaults to nutrition-mcp/session.db under the OS user config directory. |
| `LISTEN_ADDR` | `127.0.0.1:8080` |

JSON overrides the built-in defaults for User-Agent, UserAgent, Os-Version,
channel, App-Device, Phone-Model, Utc-Offset, Accept-Language, Phone-Platform,
Accept, Content-Type, App-Version, Phone-Device and App-Key. The effective
App-Key also participates in signing. Device-Token and Anonymous-Token are
optional additions. Names are case-insensitive and must be unique. Other
headers (including Token, Cookie and Authorization) fail startup. Store both
settings as secrets. Requests use the fixed upstream origin and refuse redirects.


The service reads environment variables; it does not automatically load `.env`.
The example file contains placeholders only.

The database contains plaintext credentials (file mode 0600). Use a private
directory per account and one process per file. The image uses /data/session.db.
Mount a writable volume at /data for persistence across container replacement.
The Kubernetes example uses emptyDir, which lasts for the lifetime of the pod.

## Docker and K3s

```sh
docker build -t nutrition-mcp:local .
docker run --rm -p 127.0.0.1:8080:8080 \
  --env-file /path/to/private/runtime.env \
  nutrition-mcp:local
```

For Kubernetes, create Secret `nutrition-mcp-secrets` with keys `username`,
`password` and `mcp-bearer`. Apply [deploy/kubernetes.yaml](deploy/kubernetes.yaml).
Keep credentials outside Git.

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
units, error redaction, redirect refusal, password login, and session refresh.
CI never uses a real account, capture, or session. Do not commit personal examples.

MIT licensed.
