#!/usr/bin/env bash
# SubagentStop hook — fires when a subagent finishes its turn (Task tool).
# Triggers the same structural-test that PostToolUse(Edit) runs, because a
# subagent can edit files in batches that individually pass but jointly drift
# off-layer. Running the check at subagent boundary catches that drift early.
#
# Contract:
#   - Never blocks (exit 0 even on failure — the parent Stop hook handles the
#     final gate). We only emit a stderr summary that Claude reads.
#   - Telemetry append to .harness/telemetry.jsonl as {event:"subagent_stop"}.
#   - For the mandatory advisor, writes a runtime proof to
#     .harness/state/advisor-runs/<taskId>.jsonl. The stopping subagent is
#     identified by its agent type (Claude Code provides agent_type; Codex/Kiro
#     use subagent_type/subagent), with a transcript-signature fallback. Reading
#     the wrong identity field previously deadlocked the advisor gate (issue #32),
#     so this must keep reading agent_type. The JS heredoc below is deliberately
#     comment-free: stray quotes/parens/backticks break the bash $(...) parser.
#   - Skipped when .harness/config.json#structuralTest.engine === "none" (the
#     "structural test not yet wired" escape hatch used by polyglot scaffolds).
set -eo pipefail

INPUT=$(cat)
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
_LIB_DIR="$SCRIPT_DIR/_lib"
. "$_LIB_DIR/jp.sh"
. "$_LIB_DIR/telemetry.sh"

TS=$(date -u +%Y-%m-%dT%H:%M:%SZ)
SHA=$(git rev-parse --short HEAD 2>/dev/null || echo 'no-git')
SUBAGENT="(unknown)"
LINE=""

if command -v node >/dev/null 2>&1; then
  META=$(AHK_SUBAGENT_TS="$TS" AHK_SUBAGENT_SHA="$SHA" node - "$INPUT" <<'NODE' 2>/dev/null || true
const fs = require("node:fs");
const crypto = require("node:crypto");
const path = require("node:path");

const input = process.argv[2] || "";
let payload = {};
try {
  payload = JSON.parse(input);
} catch {
  payload = {};
}

function firstString(values, fallback = "") {
  for (const value of values) {
    if (typeof value === "string" && value.trim()) return value.trim();
  }
  return fallback;
}

function advisorRoleValue(value) {
  return String(value || "").trim().toLowerCase() === "advisor";
}

function activeTaskFromState() {
  try {
    return fs.readFileSync(".harness/state/active-task.txt", "utf8").split(/\r?\n/)[0].trim();
  } catch {
    return "";
  }
}

function stableTaskId(value) {
  return /^[A-Za-z0-9._-]+$/.test(String(value || ""));
}

function transcriptMentionsAdvisor(transcriptPath) {
  try {
    if (!transcriptPath) return false;
    const raw = fs.readFileSync(transcriptPath, "utf8").replace(/\s+/g, "");
    return raw.includes('"agent_type":"advisor"')
      || raw.includes('"subagent_type":"advisor"')
      || raw.includes('"name":"advisor"');
  } catch {
    return false;
  }
}

// Codex and Claude Code SubagentStop expose the agent role as a flat
// `agent_type` string. The Codex wire schema (agent_id + agent_type only) has
// no nested agent/metadata objects, so role candidates stay flat. The
// advisorRoleValue filter keeps only an explicit "advisor", which means a UUID
// identity (agent_id / a UUID subagent string) can never masquerade as the
// role. A UUID-only payload that carries no "advisor" role is treated as a
// non-advisor subagent and writes no proof (anti-forgery). For a deterministic
// Codex advisor proof regardless of how the subagent is spawned, use
// .harness/scripts/codex-advisor-run.mjs.
const advisorCandidates = [
  payload.agent_type,
  payload.agentType,
  payload.subagent_type,
  payload.subagentType,
  typeof payload.subagent === "string" ? payload.subagent : "",
  typeof payload.agent === "string" ? payload.agent : "",
];
const advisorRole = firstString(advisorCandidates.filter(advisorRoleValue));
const subagent = firstString([
  advisorRole,
  typeof payload.subagent === "string" ? payload.subagent : "",
  typeof payload.agent === "string" ? payload.agent : "",
  payload.agent_id,
  payload.agentId,
  payload.session_id,
  payload.sessionId,
], "unknown");
const transcriptPath = firstString([payload.transcript_path, payload.transcriptPath]);
const isAdvisor = Boolean(advisorRole) || transcriptMentionsAdvisor(transcriptPath);
const taskId = firstString([
  process.env.AHK_ACTIVE_TASK,
  payload.taskId,
  payload.task_id,
  payload.activeTask,
  payload.active_task,
  payload.tool_input?.taskId,
  payload.tool_input?.activeTask,
  activeTaskFromState(),
]);
const sessionId = firstString([payload.session_id, payload.sessionId]);
const inputHash = `sha256:${crypto.createHash("sha256").update(input).digest("hex")}`;
const eventId = `${Date.now().toString(36)}-${inputHash.slice(7, 19)}`;
const base = {
  schemaVersion: 1,
  ts: process.env.AHK_SUBAGENT_TS || new Date().toISOString(),
  source: "SubagentStop",
  subagent,
  taskId: taskId || undefined,
  session_id: sessionId || undefined,
  eventId,
  inputHash,
  sha: process.env.AHK_SUBAGENT_SHA || "no-git",
};
for (const key of Object.keys(base)) {
  if (base[key] === undefined || base[key] === "") delete base[key];
}

let proofPath = "";
let advisorUnattributed = false;
if (isAdvisor && stableTaskId(taskId)) {
  const relPath = `.harness/state/advisor-runs/${taskId}.jsonl`;
  proofPath = relPath;
  fs.mkdirSync(path.dirname(relPath), { recursive: true });
  fs.appendFileSync(
    relPath,
    `${JSON.stringify({ ...base, subagent: "advisor", event: "advisor_subagent_stop", proofPath: relPath })}\n`,
  );
} else if (isAdvisor) {
  advisorUnattributed = true;
}

process.stdout.write(JSON.stringify({
  subagent,
  taskId,
  eventId,
  inputHash,
  proofPath,
  advisorUnattributed,
  telemetryLine: JSON.stringify({ ...base, event: "subagent_stop" }),
}));
NODE
)
  if [ -n "$META" ] && have_jp; then
    SUBAGENT=$(printf '%s' "$META" | jp '.subagent // "unknown"' 2>/dev/null || echo "unknown")
    LINE=$(printf '%s' "$META" | jp '.telemetryLine // empty' 2>/dev/null || true)
    ADVISOR_UNATTRIBUTED=$(printf '%s' "$META" | jp '.advisorUnattributed // false' 2>/dev/null || echo "false")
  fi
elif have_jp; then
  SUBAGENT=$(echo "$INPUT" | jp '.agent_type // .subagent_type // .subagent // .session_id // "unknown"' 2>/dev/null || echo "unknown")
fi

# Telemetry first so we record every subagent boundary, even if the
# structural-test bails below. telemetry_append handles rotation.
if [ -z "$LINE" ]; then
  LINE=$(printf '{"schemaVersion":1,"ts":"%s","event":"subagent_stop","source":"SubagentStop","subagent":"%s","sha":"%s"}' \
    "$TS" "$SUBAGENT" "$SHA")
fi
telemetry_append "$LINE"

# Fail loudly when an advisor subagent stopped without a stable active task id:
# the mandatory-advisor proof could not be written, so the parent Stop gate will
# block on a proof it can never find. Surface it instead of a silent deadlock
# (issue #32).
if [ "${ADVISOR_UNATTRIBUTED:-false}" = "true" ]; then
  echo "[ahk] subagent_stop: advisor finished but no stable active task id was set (.harness/state/active-task.txt is empty and AHK_ACTIVE_TASK is unset). The advisor runtime proof was NOT written, so the mandatory-advisor gate will block. Set the active task before spawning the advisor subagent." >&2
  telemetry_append "$(printf '{"schemaVersion":1,"ts":"%s","event":"advisor_subagent_stop_unattributed","source":"SubagentStop","sha":"%s"}' "$TS" "$SHA")"
fi

# Skip if structural test disabled.
if [ -f .harness/config.json ] \
   && grep -qE '"engine"[[:space:]]*:[[:space:]]*"none"' .harness/config.json; then
  exit 0
fi

# AHK_HOOK_MODE=warn → log only, don't run.
if [ "${AHK_HOOK_MODE:-}" = "warn" ]; then
  exit 0
fi

# Fingerprint the working tree so repeated SubagentStop firings on an
# unchanged tree don't re-run an identical (and expensive) workspace-wide
# structural scan. The fingerprint is sha256(HEAD + source-diff): cheap,
# deterministic, and sensitive to every non-harness source change.
#
# Cache contract:
#   - Only a "pass" result is cached. Failures are always re-run so the agent
#     sees the violation on the next subagent boundary without stale skip.
#   - AHK_DISABLE_STRUCTURAL_CACHE=1 bypasses the cache entirely — useful
#     when the fingerprint itself is suspected to be stale (e.g. submodules).
#   - When git is not available the fingerprint cannot be computed reliably, so
#     we never cache (fall through to the unconditional run below).
CACHE_FILE=".harness/state/structural-check-cache.json"
TREE_FP=""
SKIP_RUN=0
if [ "${AHK_DISABLE_STRUCTURAL_CACHE:-}" != "1" ] && command -v git >/dev/null 2>&1; then
  _HEAD=$(git rev-parse HEAD 2>/dev/null || true)
  # Fingerprint source-file changes only; exclude .harness/ (telemetry, state,
  # cache) so that harness bookkeeping writes on each run don't invalidate the
  # cache. `git diff HEAD -- ':!.harness'` gives us tracked modifications to
  # non-harness files; combined with HEAD it covers both committed and in-flight
  # source edits without being poisoned by our own telemetry writes.
  _DIFF=$(git diff HEAD -- ':!.harness' 2>/dev/null || true)
  if [ -n "$_HEAD" ] && command -v node >/dev/null 2>&1; then
    TREE_FP=$(node -e '
      const crypto = require("node:crypto");
      const h = process.argv[1];
      const d = process.argv[2];
      process.stdout.write(crypto.createHash("sha256").update(h + "\n" + d).digest("hex"));
    ' "$_HEAD" "$_DIFF" 2>/dev/null || true)
  fi
  # Check cache: if fingerprint matches and last run was a pass, skip.
  if [ -n "$TREE_FP" ] && [ -f "$CACHE_FILE" ] && command -v node >/dev/null 2>&1; then
    _CACHED_FP=$(node -e '
      try {
        const d = JSON.parse(require("node:fs").readFileSync(process.argv[1], "utf8"));
        process.stdout.write(d.fingerprint || "");
      } catch { process.stdout.write(""); }
    ' "$CACHE_FILE" 2>/dev/null || true)
    _CACHED_STATUS=$(node -e '
      try {
        const d = JSON.parse(require("node:fs").readFileSync(process.argv[1], "utf8"));
        process.stdout.write(d.status || "");
      } catch { process.stdout.write(""); }
    ' "$CACHE_FILE" 2>/dev/null || true)
    if [ "$_CACHED_FP" = "$TREE_FP" ] && [ "$_CACHED_STATUS" = "pass" ]; then
      echo "[ahk] subagent_stop: tree unchanged since last passing structural check — skipped" >&2
      SKIP_RUN=1
    fi
  fi
fi

if [ "$SKIP_RUN" = "1" ]; then
  exit 0
fi

# Run structural test workspace-wide. Subagents typically touch multiple
# files; per-file scoping would miss the cross-file drift case. Cap output
# to 30 lines on stderr so the parent agent sees the summary without flood.
#
# After each run, store the result in the cache file so the next identical
# tree can skip. Failures are never stored (always re-run on next boundary).
_structural_run_and_cache() {
  local cmd="$1"; shift
  local result_status=0
  if eval "$cmd" 2>&1 | tail -30 >&2; then
    result_status=0
  else
    result_status=$?
    echo "[ahk] subagent_stop: structural-test reported violations (see above). Continuing — parent Stop hook will gate." >&2
  fi
  # Cache only on pass, and only when we have a fingerprint.
  if [ "$result_status" = "0" ] && [ -n "$TREE_FP" ] && command -v node >/dev/null 2>&1; then
    node -e '
      const fs = require("node:fs");
      const path = require("node:path");
      const f = process.argv[1];
      const fp = process.argv[2];
      const ts = new Date().toISOString();
      fs.mkdirSync(path.dirname(f), { recursive: true });
      fs.writeFileSync(f, JSON.stringify({ fingerprint: fp, status: "pass", ts }) + "\n");
    ' "$CACHE_FILE" "$TREE_FP" 2>/dev/null || true
  fi
  return "$result_status"
}

RAN=0
if [ -f .harness/runners/structural-check.mjs ] && command -v node >/dev/null 2>&1; then
  RAN=1
  _structural_run_and_cache "node .harness/runners/structural-check.mjs" || true
elif [ -f .harness/runners/structural_check.go ] && command -v go >/dev/null 2>&1; then
  RAN=1
  _structural_run_and_cache "go run .harness/runners/structural_check.go" || true
elif [ -f .harness/runners/structural_test.py ] && command -v python >/dev/null 2>&1; then
  RAN=1
  _structural_run_and_cache "python .harness/runners/structural_test.py" || true
elif command -v npm >/dev/null 2>&1 && [ -f package.json ] \
     && grep -q '"harness:check"' package.json 2>/dev/null; then
  RAN=1
  _structural_run_and_cache "npm run --silent harness:check" || true
fi
if [ "$RAN" = "0" ]; then
  # No structural-test entry point. Skip silently — already logged in telemetry.
  exit 0
fi
exit 0
