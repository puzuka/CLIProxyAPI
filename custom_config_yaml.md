# CLIProxyAPI `config.yaml` Settings Reference

> Consolidated configuration reference. The `config.yaml` settings below were
> extracted from `DEPLOY.md`; the Kiro section additionally documents the custom
> `kiro-system-prompt-mode` option.
>
> Default config template: `config.example.yaml`. Copy it to `config.yaml`:
> ```bash
> cp config.example.yaml config.yaml
> ```
> Config is hot-reloaded automatically. `.env` is auto-loaded from the working
> directory for environment-variable overrides.

## Table of Contents

- [Management & Security](#management--security)
- [TLS](#tls)
- [Logging](#logging)
- [Usage Statistics](#usage-statistics)
- [Performance Tuning](#performance-tuning)
- [Gemini CLI / WebSocket](#gemini-cli--websocket)
- [Context Compaction](#context-compaction)
- [Kiro / AWS](#kiro--aws)

---

## Management & Security

```yaml
# Management panel password (auto-hashed on startup)
remote-management:
  secret-key: "your-password-here"

# Allow remote (non-localhost) access to the management API. Default: false
allow-remote: false

# Proxy API keys for client authentication
api-keys:
  - "your-api-key"
```

| Setting | Description |
|---|---|
| `remote-management.secret-key` | Management panel / management API password. Auto-hashed on startup. Required for `/management.html` and `/v0/management/*`. |
| `allow-remote` | When `false` (default) the management API only accepts localhost connections. Set `true` to allow remote access. |
| `api-keys` | List of API keys clients must present to use the proxy. |

> Security notes: always set a strong management password; by default management
> is localhost-only; keep real keys out of the tracked repo config.

## TLS

```yaml
tls:
  enable: true
  cert: "/path/to/cert.pem"
  key: "/path/to/key.pem"
```

| Setting | Description |
|---|---|
| `tls.enable` | Enable HTTPS for production. |
| `tls.cert` | Path to the TLS certificate (PEM). |
| `tls.key` | Path to the TLS private key (PEM). |

## Logging

```yaml
logging-to-file: true
logs-max-total-size-mb: 1000
```

| Setting | Description |
|---|---|
| `logging-to-file` | Write logs to files instead of stdout/stderr only. |
| `logs-max-total-size-mb` | Maximum total size (MB) of on-disk logs before rotation/pruning. |

## Usage Statistics

```yaml
usage-statistics-enabled: true
usage-store:
  type: postgres
  dsn: postgresql://user:pass@localhost:5432/cliproxy
  schema: ""
  events-table: usage_events
  hourly-rollup-table: usage_rollups_hourly
  daily-rollup-table: usage_rollups_daily
  rollups-enabled: true
  rollup-query-min-events: 50000
```

| Setting | Description |
|---|---|
| `usage-statistics-enabled` | Collect token/request history. Required for the end-user usage portal (`/usage`) and analytics. |
| `usage-store.type` | Storage backend for usage analytics (e.g. `postgres`). |
| `usage-store.dsn` | Postgres DSN. Can be overridden by `USAGESTORE_DSN` env var. When `PGSTORE_DSN` is set and no explicit usage-store DSN is configured, the same Postgres DSN is reused. |
| `usage-store.schema` | Optional Postgres schema. |
| `usage-store.events-table` | Append-only events table name. |
| `usage-store.hourly-rollup-table` / `daily-rollup-table` | Rollup table names for larger datasets. |
| `usage-store.rollups-enabled` | Enable hourly/daily rollups. |
| `usage-store.rollup-query-min-events` | Minimum events before rollup queries are used. |

> `USAGESTORE_*` environment variables can override these YAML values.

## Performance Tuning

```yaml
# Reduce memory usage under high concurrency
commercial-mode: true

# Retry behavior
request-retry: 3
max-retry-credentials: 5
max-retry-interval: 30

# Session affinity for consistent routing
routing:
  session-affinity: true
  session-affinity-ttl: "1h"

# Streaming keep-alives
streaming:
  keepalive-seconds: 15
  bootstrap-retries: 1
```

| Setting | Description |
|---|---|
| `commercial-mode` | Reduce memory usage under high concurrency. |
| `request-retry` | Number of request retries. |
| `max-retry-credentials` | Max credentials to try when retrying. |
| `max-retry-interval` | Max interval (seconds) between retries. |
| `routing.session-affinity` | Keep a session pinned to the same credential/route. |
| `routing.session-affinity-ttl` | TTL for session affinity (e.g. `1h`). |
| `streaming.keepalive-seconds` | Streaming keep-alive interval (seconds). |
| `streaming.bootstrap-retries` | Retries while bootstrapping a stream. |

## Gemini CLI / WebSocket

```yaml
# Enable Gemini CLI internal endpoints (/v1internal:*), disabled by default
enable-gemini-cli-endpoint: true

# Require auth for the WebSocket API (WS /v1/ws)
ws-auth: true
```

| Setting | Description |
|---|---|
| `enable-gemini-cli-endpoint` | Enable Gemini CLI internal endpoints (`/v1internal:*`). Disabled by default. |
| `ws-auth` | When `true`, the WebSocket API (`WS /v1/ws`) requires authentication. |

## Context Compaction

Codex CLI sends `POST /v1/responses/compact` to compress conversation context
when a session runs long. Without compact routing, only Codex-native models
handle this endpoint and other providers return `501 Not Implemented`. The
shipped `config.example.yaml` enables a two-stage fallback: try Codex compact
first when a Codex auth is available, then fall back to LLM-based custom compact.

### Option A: Compact Fallback (route through Codex)

```yaml
compact-fallback:
  enabled: true
  model: "gpt-5.5"                                # any compact-capable model served by a codex provider
  applies-to-providers: ["openai-compatibility"]  # or ["*"] for all non-codex
  trigger-log: true                               # optional: log compact I/O to logs/
```

| Field | Description |
|---|---|
| `enabled` | Toggle. Zero-value default `false`; shipped default config sets `true`. |
| `model` | Codex-capable substitute model (e.g. `gpt-5.5`). Must resolve to an active Codex auth. |
| `applies-to-providers` | Provider identifiers that trigger the fallback. `["*"]` or `[]` matches every non-Codex provider. |
| `trigger-log` | When `true`, each call writes a private JSON log (`logs/compact-*.log`, mode `0600`) with request input and response output, in a background goroutine. Zero-value default `false`; shipped default config sets `true`. |

### Option B: Custom Compact (LLM-based secondary fallback)

When compact-fallback is disabled, unavailable, or fails, the proxy compacts
locally by calling any registered model via `/chat/completions`.

```yaml
compact-fallback:
  enabled: true           # custom compact is used if this is unavailable or fails

custom-compact:
  enabled: true
  # model omitted: use the original requested model via /chat/completions
  # model: "deepseek-v4-pro" # optional: force any model registered in CLIProxy
  max-tokens: 4096            # optional, default 4096
  temperature: 0.2            # optional, default 0.2
  max-retries: 1              # optional, default 1
  trigger-log: true           # optional: log compact I/O to logs/
```

| Field | Description |
|---|---|
| `enabled` | Toggle. Default `false`. |
| `model` | Optional. When empty, uses the original requested model via `/chat/completions`. When set, any model registered in CLIProxy. |
| `max-tokens` | Max tokens for the LLM response. Default `4096`. |
| `temperature` | Sampling temperature. Lower = more deterministic. Default `0.2`. |
| `max-retries` | Retry attempts when LLM output is missing required sections. Default `1`. |
| `trigger-log` | When `true`, writes a private JSON log (`logs/compact-*.log`, mode `0600`). Default `false`. |

### Priority Order

1. **Codex-native** — requested model belongs to a Codex provider → native compact (no rewrite).
2. **Compact fallback** — `compact-fallback.enabled: true` → rewrite model, route to Codex.
3. **Custom compact** — `custom-compact.enabled: true` → LLM-based compaction when Codex fallback is disabled, unavailable, or fails.
4. **Passthrough** — none of the above → forward to original provider (usually returns `501`).

## Kiro / AWS

```yaml
# Default preferred Kiro endpoint/quota for all Kiro providers.
# "codewhisperer" (default, IDE quota) or "amazonq" (CLI quota).
# kiro-preferred-endpoint: "codewhisperer"

# Idle read timeout (seconds) for Kiro streaming responses. Default 300 when <= 0.
# kiro-streaming-read-timeout: 300

# Timeout (seconds) for the first byte of a Kiro streaming response.
# 0 (default) disables it and falls back to kiro-streaming-read-timeout —
# safest for slow "thinking" models.
# kiro-first-token-timeout: 0

# Controls how the system prompt is embedded into the Kiro user content.
# kiro-system-prompt-mode: "wrapped"
```

| Setting | Description |
|---|---|
| `kiro-preferred-endpoint` | Global default Kiro endpoint/quota: `codewhisperer` (default, IDE quota) or `amazonq` (CLI quota). Can also be set per-credential via `kiro[].preferred-endpoint`. |
| `kiro-streaming-read-timeout` | Idle read timeout (seconds) for Kiro streaming: if no bytes arrive within this window the upstream connection is closed so the stream finalizes instead of hanging. Defaults to `300` when `<= 0`. |
| `kiro-first-token-timeout` | First-byte timeout (seconds) for Kiro streaming. `0` (default) disables it and falls back to `kiro-streaming-read-timeout`. |
| `kiro-system-prompt-mode` | Controls how the system prompt is embedded into the Kiro user content. See below. |

### `kiro-system-prompt-mode` (custom)

Kiro/AWS has **no native system-prompt field**, so the proxy folds system
instructions into the first user message. By default that block is wrapped in
explicit `--- SYSTEM PROMPT ---` / `--- END SYSTEM PROMPT ---` markers. Some
AWS/Kiro models detect this labelled block as a **prompt injection** and refuse
it (e.g. the model replies that it is "Kiro" and ignores the injected
instructions). This option chooses how the system prompt is embedded:

```yaml
# "wrapped" (default) | "plain" | "disabled"
kiro-system-prompt-mode: "plain"
```

| Mode | Behavior |
|---|---|
| `wrapped` *(default)* | Embed wrapped in `--- SYSTEM PROMPT ---` markers (original behavior). Empty value behaves the same. |
| `plain` | Embed the system prompt **without** the markers. Less likely to be flagged as an injection while still delivering all instructions (including thinking / tool_choice hints). **Recommended first try** for models that refuse the wrapped form. |
| `disabled` | **Never inject** the system prompt — it is dropped entirely. Hard fallback for models that reject any injected instructions. Note: this also drops the functional thinking / tool_choice hints that ride along in the system prompt. |

**Recommendation:** if an AWS/Kiro model refuses the injected prompt, try
`plain` first (keeps functionality). If it still refuses due to an identity
conflict (e.g. a "You are Codex" persona vs. "Kiro"), fall back to `disabled`.

**Scope:** applies to all Kiro/AWS provider requests regardless of client
format (Claude, OpenAI Chat Completions, and Codex `/v1/responses`).

**Implementation:**
- `internal/config/config.go` — `KiroSystemPromptMode` field (`kiro-system-prompt-mode`).
- `internal/translator/kiro/common/constants.go` — mode constants + shared `RenderSystemPrompt`.
- `internal/runtime/executor/kiro_executor.go` — threads the mode into the builders.
- `internal/translator/kiro/{claude,openai}/*_request.go` — apply the mode.
