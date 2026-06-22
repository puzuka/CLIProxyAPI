#!/usr/bin/env node
// observation-compress.mjs — deterministic session observer (no LLM calls).
//
// Reads a Claude Code transcript JSONL and writes a dense observation record
// to .harness/memory/observations/<sessionId-or-ts>.json. Called from the
// PreCompact and SessionEnd hook scripts. Never blocks — exit 0 always.
//
// Observation schema (schemaVersion: 1):
//   {
//     schemaVersion: 1,
//     ts: "<ISO>",
//     sessionId: "<id or ts-fallback>",
//     taskIds: [],            // from tool_use UpdateTodo / active-task env
//     filesTouched: [],       // unique paths from Edit/Write tool_use events
//     toolCounts: {},         // { ToolName: N, ... }
//     failures: [],           // error/block strings, max 10, truncated 200 chars
//     decisions: [],          // lines matching /decided|chose|root cause/i, max 10, 200 chars
//     lastUserIntent: ""      // last user message, truncated 300 chars
//   }
//
// Cap: keeps only the 20 most recent observation files (deletes oldest).
//
// Usage:
//   node observation-compress.mjs [--transcript <path>] [--session-id <id>]
//   or pipe a PreCompact/SessionEnd JSON payload via stdin.

import {
  existsSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  realpathSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { dirname, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const OBSERVATIONS_DIR = ".harness/memory/observations";
const MAX_OBSERVATIONS = 20;
const MAX_FAILURES = 10;
const MAX_DECISIONS = 10;
const TRUNC_SHORT = 200;
const TRUNC_INTENT = 300;

function nowIso() {
  return new Date().toISOString();
}

function trunc(str, max) {
  if (!str || str.length <= max) return str;
  return str.slice(0, max) + "…";
}

function parseArgs(argv) {
  const opts = {};
  for (let i = 0; i < argv.length; i++) {
    const token = argv[i];
    if (!token.startsWith("--")) continue;
    const body = token.slice(2);
    const eq = body.indexOf("=");
    if (eq === -1) {
      const next = argv[i + 1];
      if (next && !next.startsWith("--")) {
        opts[body] = next;
        i++;
      } else {
        opts[body] = true;
      }
    } else {
      opts[body.slice(0, eq)] = body.slice(eq + 1);
    }
  }
  return opts;
}

function readStdinIfPiped() {
  if (process.stdin.isTTY) return "";
  try {
    return readFileSync(0, "utf8");
  } catch {
    return "";
  }
}

function parseJsonl(text) {
  const out = [];
  for (const line of (text || "").split("\n")) {
    const t = line.trim();
    if (!t) continue;
    try {
      out.push(JSON.parse(t));
    } catch {
      // skip malformed lines
    }
  }
  return out;
}

/**
 * Extract the observation record from a parsed transcript array.
 * Each entry in the transcript is a JSONL object from Claude Code.
 */
function extractObservation(entries, sessionId, ts) {
  const taskIdSet = new Set();
  const fileTouchedSet = new Set();
  const toolCounts = {};
  const failures = [];
  const decisions = [];
  let lastUserIntent = "";

  for (const entry of entries) {
    const type = entry.type;

    // User messages → capture last user intent
    if (type === "user" || type === "human") {
      const content = entry.message || entry.content || entry.text || entry.input || "";
      const text = typeof content === "string" ? content
        : Array.isArray(content) ? content.map((c) => (typeof c === "string" ? c : c?.text || "")).join(" ")
        : String(content || "");
      if (text.trim()) lastUserIntent = text.trim();
    }

    // Assistant messages → extract decisions
    if (type === "assistant") {
      const content = entry.message || entry.content || entry.text || "";
      const text = typeof content === "string" ? content
        : Array.isArray(content) ? content.map((c) => (typeof c === "string" ? c : c?.text || "")).join(" ")
        : String(content || "");
      if (text) {
        for (const line of text.split("\n")) {
          if (/decided|chose|root cause/i.test(line)) {
            if (decisions.length < MAX_DECISIONS) {
              decisions.push(trunc(line.trim(), TRUNC_SHORT));
            }
          }
        }
      }
    }

    // Tool use events
    if (type === "tool_use" || type === "tool_call") {
      const name = entry.name || entry.tool || "";
      if (name) {
        toolCounts[name] = (toolCounts[name] || 0) + 1;
      }
      const input = entry.input || entry.params || {};

      // Files touched: Edit, Write, MultiEdit
      if (name === "Edit" || name === "Write" || name === "str_replace_editor") {
        const path = input.file_path || input.path || input.filename || "";
        if (path) fileTouchedSet.add(path);
      }
      if (name === "MultiEdit") {
        const path = input.file_path || input.path || "";
        if (path) fileTouchedSet.add(path);
      }

      // Task IDs from task tool calls
      if (name === "TodoWrite" || name === "UpdateTodo" || name === "TaskUpdate") {
        const id = input.id || input.task_id || input.taskId || "";
        if (id) taskIdSet.add(String(id));
      }
    }

    // Hook output / tool result failures
    if (type === "tool_result" || type === "hook_output") {
      const content = entry.content || entry.output || entry.error || "";
      const text = typeof content === "string" ? content
        : Array.isArray(content) ? content.map((c) => (typeof c === "string" ? c : c?.text || "")).join(" ")
        : "";
      if (text && /error|block|fail|denied/i.test(text)) {
        if (failures.length < MAX_FAILURES) {
          failures.push(trunc(text.trim(), TRUNC_SHORT));
        }
      }
    }
  }

  return {
    schemaVersion: 1,
    ts,
    sessionId,
    taskIds: [...taskIdSet],
    filesTouched: [...fileTouchedSet],
    toolCounts,
    failures,
    decisions,
    lastUserIntent: trunc(lastUserIntent, TRUNC_INTENT),
  };
}

function capObservationsDir(dir) {
  if (!existsSync(dir)) return;
  const files = readdirSync(dir)
    .filter((f) => f.endsWith(".json"))
    .map((f) => ({ name: f, mtime: statSync(join(dir, f)).mtimeMs }))
    .sort((a, b) => a.mtime - b.mtime); // oldest first
  while (files.length > MAX_OBSERVATIONS) {
    const oldest = files.shift();
    try {
      rmSync(join(dir, oldest.name));
    } catch {
      // best-effort
    }
  }
}

function main(argv) {
  if (process.env.AHK_DISABLE_OBSERVATIONS === "1") {
    process.exit(0);
  }

  const opts = parseArgs(argv);
  const cwd = process.cwd();
  const ts = nowIso();

  // Read payload from stdin (hook context) to get transcript_path + session_id
  const stdinText = readStdinIfPiped();
  let payload = {};
  if (stdinText.trim()) {
    try {
      payload = JSON.parse(stdinText);
    } catch {
      // malformed stdin — continue with defaults
    }
  }

  const transcriptPath = opts.transcript || payload.transcript_path || payload.transcriptPath || "";
  const sessionId = opts["session-id"] || opts.session_id || payload.session_id || payload.sessionId || ts;

  if (!transcriptPath || !existsSync(resolve(cwd, transcriptPath))) {
    // No transcript available — write a minimal stub so the hook can track this session at least
    const obsDir = resolve(cwd, OBSERVATIONS_DIR);
    mkdirSync(obsDir, { recursive: true });
    const safeSid = sessionId.replace(/[^a-zA-Z0-9_-]/g, "-").slice(0, 60);
    const outPath = join(obsDir, `${safeSid}.json`);
    const obs = {
      schemaVersion: 1,
      ts,
      sessionId,
      taskIds: [],
      filesTouched: [],
      toolCounts: {},
      failures: [],
      decisions: [],
      lastUserIntent: "",
    };
    writeFileSync(outPath, JSON.stringify(obs, null, 2) + "\n");
    capObservationsDir(obsDir);
    process.exit(0);
  }

  let transcriptText = "";
  try {
    transcriptText = readFileSync(resolve(cwd, transcriptPath), "utf8");
  } catch {
    process.exit(0);
  }

  const entries = parseJsonl(transcriptText);
  const obs = extractObservation(entries, sessionId, ts);

  const obsDir = resolve(cwd, OBSERVATIONS_DIR);
  mkdirSync(obsDir, { recursive: true });
  const safeSid = sessionId.replace(/[^a-zA-Z0-9_-]/g, "-").slice(0, 60);
  const outPath = join(obsDir, `${safeSid}.json`);
  writeFileSync(outPath, JSON.stringify(obs, null, 2) + "\n");
  capObservationsDir(obsDir);
  process.exit(0);
}

// Use realpathSync to resolve symlinks (e.g. /tmp → /private/tmp on macOS)
// so the guard works correctly when the script is invoked via a symlinked path.
function toFileUrl(p) {
  try {
    return pathToFileURL(realpathSync(p)).href;
  } catch {
    return pathToFileURL(resolve(p)).href;
  }
}
const invokedPath = process.argv[1] ? toFileUrl(process.argv[1]) : "";
if (import.meta.url === invokedPath) {
  try {
    main(process.argv.slice(2));
  } catch {
    // Never block — observers exit 0 always
    process.exit(0);
  }
}

export { extractObservation, capObservationsDir };
