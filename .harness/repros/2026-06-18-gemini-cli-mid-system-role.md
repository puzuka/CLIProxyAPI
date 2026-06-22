# Repro: Gemini CLI 400 on Claude mid-conversation system message

## Environment

- Repo: `/Users/puzuka/Projects/year2026/DuckLabs/UpgradeCLIProxy/CLIProxyAPI`
- Date: 2026-06-18
- Endpoint observed in local error log: `POST /v1/messages?beta=true`
- Provider path: Claude-compatible request routed to `gemini-cli`
- Model: `gemini-3.1-pro-preview`

## Steps

1. Send a Claude Messages request through the proxy with model `gemini-3.1-pro-preview`.
2. Include Claude Code beta headers that allow mid-conversation system messages, including `mid-conversation-system-2026-04-07`.
3. Include a `messages` entry with `role: "system"` after the first user message.
4. Route the request to provider `gemini-cli`.

Minimal failing shape before the fix:

```json
{
  "model": "gemini-3.1-pro-preview",
  "stream": true,
  "messages": [
    {
      "role": "user",
      "content": [{"type": "text", "text": "hello"}]
    },
    {
      "role": "system",
      "content": "SessionStart hook additional context"
    }
  ]
}
```

## Expected

The Gemini CLI upstream request should not contain `request.contents[].role == "system"`. System text should be represented as `request.systemInstruction`.

## Actual

The previous `gemini-cli` path translated the mid-conversation system message into:

```json
{
  "request": {
    "contents": [
      {"role": "user", "parts": [{"text": "hello"}]},
      {"role": "system", "parts": [{"text": "SessionStart hook additional context"}]}
    ]
  }
}
```

Cloud Code Assist rejected the request with:

```json
{
  "type": "error",
  "error": {
    "type": "invalid_request_error",
    "message": "Request contains an invalid argument."
  }
}
```

## Evidence

- Local error log: `logs/error-v1-messages-2026-06-18T103424-3e8fdb31.log`
- Raw request summary from the log:
  - `model`: `gemini-3.1-pro-preview`
  - `stream`: `true`
  - `max_tokens`: `32000`
  - `output_config.effort`: `high`
  - `message_count`: `2`
  - `system_blocks`: `3`
  - `tool_count`: `114`
  - second message role: `system`
- Source path before fix: `internal/translator/gemini-cli/claude/gemini-cli_claude_request.go` converted only `assistant` to `model` and preserved `system` as a content role.

## Fix

Normalize Gemini CLI payloads in `internal/runtime/executor/gemini_cli_executor.go` after translation and before upstream execution:

- Move `request.contents` entries with `role == "system"` into `request.systemInstruction.parts.0.text`.
- Preserve existing top-level system instruction by appending mid-conversation system text with a blank line separator.
- Delete the invalid `system` content turn before sending to Cloud Code Assist.
- Apply the same normalization to non-stream, stream, and countTokens paths.

## Verification

```text
go test ./internal/runtime/executor -run 'TestNormalizeGeminiCLIMidConversationSystem|TestGeminiExecutorExecuteCapsMaxOutputTokens|TestCapGeminiMaxOutputTokens'
ok github.com/router-for-me/CLIProxyAPI/v7/internal/runtime/executor

go build -o test-output ./cmd/server && rm test-output
pass
```

`go test ./...` was also run and failed in an unrelated Antigravity credits path:

```text
fatal error: sync: unlock of unlocked mutex
github.com/router-for-me/CLIProxyAPI/v7/internal/runtime/executor.(*AntigravityExecutor).updateAntigravityCreditsBalance
internal/runtime/executor/antigravity_executor.go:1934
```
