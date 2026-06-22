#!/usr/bin/env node
// loop-detection-on-edit.mjs — PostToolUse hook that watches for doom-loop
// patterns: the same file edited >= N times within M minutes.
//
// When a loop is detected the hook emits a hookSpecificOutput additionalContext
// message (Claude reads it inline) and appends a telemetry row.
//
// Config keys read from .harness/config.json#loopDetection:
//   enabled        — boolean (default true)
//   threshold      — integer, edits per file (default 5)
//   windowMinutes  — integer, sliding window in minutes (default 10)
//
// Env overrides:
//   AHK_DISABLE_LOOP_DETECTION=1  — fully disables the hook
//   AHK_DISABLE_TELEMETRY=1       — skips telemetry append
//
// Contract: exit 0 always; never blocks.

import { existsSync, mkdirSync, appendFileSync, readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";

const ROOT = process.env.CLAUDE_PROJECT_DIR || process.env.CODEX_PROJECT_DIR || process.cwd();
const HISTORY_PATH = resolve(ROOT, ".harness/state/edit-history.jsonl");
const TELEMETRY_PATH = resolve(ROOT, ".harness/telemetry.jsonl");
const CONFIG_PATH = resolve(ROOT, ".harness/config.json");
const HISTORY_CAP = 200;
const EDIT_TOOLS = new Set(["Edit", "Write", "MultiEdit"]);

function readStdin() {
  return new Promise((res) => {
    let buf = "";
    process.stdin.setEncoding("utf8");
    process.stdin.on("data", (c) => { buf += c; });
    process.stdin.on("end", () => res(buf));
  });
}

function parseJson(text, fallback = null) {
  try { return JSON.parse(text); } catch { return fallback; }
}

function readConfig() {
  if (!existsSync(CONFIG_PATH)) return {};
  return parseJson(readFileSync(CONFIG_PATH, "utf8"), {}) || {};
}

function mutationFile(payload) {
  // Extract the primary file path from Edit/Write/MultiEdit payloads.
  return (
    payload.tool_input?.file_path ||
    payload.tool_input?.path ||
    payload.tool_input?.file ||
    payload.input?.file_path ||
    payload.input?.path ||
    payload.file_path ||
    payload.path ||
    ""
  );
}

function normalizeFile(raw) {
  const text = String(raw || "").trim();
  if (!text) return "";
  // Make relative to ROOT for consistent keying.
  const abs = resolve(ROOT, text);
  const root = ROOT.replace(/\\/g, "/");
  const target = abs.replace(/\\/g, "/");
  if (target === root) return "";
  if (target.startsWith(`${root}/`)) return target.slice(root.length + 1);
  return text.replace(/^\.\//, "");
}

function readHistory() {
  if (!existsSync(HISTORY_PATH)) return [];
  const lines = readFileSync(HISTORY_PATH, "utf8").split("\n").filter(Boolean);
  return lines.map((l) => parseJson(l)).filter(Boolean);
}

function appendHistory(entry) {
  mkdirSync(resolve(ROOT, ".harness/state"), { recursive: true });
  appendFileSync(HISTORY_PATH, JSON.stringify(entry) + "\n");
}

function trimHistory() {
  // Cap the history file at HISTORY_CAP lines (rewrite-trim, same as telemetry rotation).
  if (!existsSync(HISTORY_PATH)) return;
  const lines = readFileSync(HISTORY_PATH, "utf8").split("\n").filter(Boolean);
  if (lines.length <= HISTORY_CAP) return;
  const trimmed = lines.slice(lines.length - HISTORY_CAP);
  writeFileSync(HISTORY_PATH, trimmed.join("\n") + "\n");
}

function appendTelemetry(row) {
  if (process.env.AHK_DISABLE_TELEMETRY === "1") return;
  mkdirSync(resolve(ROOT, ".harness"), { recursive: true });
  appendFileSync(TELEMETRY_PATH, JSON.stringify(row) + "\n");
}

// Check whether a loop warning was already emitted for this file in the current
// window. Prevents spamming repeated warnings on edit 6, 7, 8 …
// We look for a loop_detected telemetry event for the same file within the
// same window. Reading telemetry is cheap (we only tail the last 200 lines).
function alreadyWarnedInWindow(file, windowMs) {
  if (!existsSync(TELEMETRY_PATH)) return false;
  const now = Date.now();
  const lines = readFileSync(TELEMETRY_PATH, "utf8").split("\n").filter(Boolean).slice(-200);
  for (let i = lines.length - 1; i >= 0; i--) {
    const rec = parseJson(lines[i]);
    if (!rec) continue;
    if (rec.event !== "loop_detected") continue;
    if (rec.file !== file) continue;
    const recTs = new Date(rec.ts).getTime();
    if (!Number.isFinite(recTs)) continue;
    if (now - recTs <= windowMs) return true;
  }
  return false;
}

const input = await readStdin();
const payload = parseJson(input, {});

// Respect global and per-env disable flags.
if (process.env.AHK_DISABLE_LOOP_DETECTION === "1") process.exit(0);

const toolName = payload.tool_name || payload.toolName || "";
if (!EDIT_TOOLS.has(toolName)) process.exit(0);

const rawFile = mutationFile(payload);
const file = normalizeFile(rawFile);
if (!file) process.exit(0);

const config = readConfig();
const loopCfg = config.loopDetection || {};
if (loopCfg.enabled === false) process.exit(0);

const threshold = typeof loopCfg.threshold === "number" && loopCfg.threshold > 0
  ? loopCfg.threshold
  : 5;
const windowMinutes = typeof loopCfg.windowMinutes === "number" && loopCfg.windowMinutes > 0
  ? loopCfg.windowMinutes
  : 10;
const windowMs = windowMinutes * 60 * 1000;

const ts = new Date().toISOString();

// Append current edit to history first, then trim.
appendHistory({ ts, file });
trimHistory();

// Count edits to this file within the window.
const history = readHistory();
const now = Date.now();
const recentEdits = history.filter((entry) => {
  if (entry.file !== file) return false;
  const entryTs = new Date(entry.ts).getTime();
  return Number.isFinite(entryTs) && now - entryTs <= windowMs;
});

if (recentEdits.length < threshold) process.exit(0);

// Threshold crossed — check if we already warned for this file in the window.
if (alreadyWarnedInWindow(file, windowMs)) process.exit(0);

// Emit the doom-loop warning to Claude and record telemetry.
const count = recentEdits.length;
const message =
  `[ahk] possible doom loop: ${file} edited ${count} times in ${windowMinutes} min. ` +
  `Step back: re-read the failing output in full, state your hypothesis before the next edit, ` +
  `or try a different strategy (smaller change, add a test, or revert to last green).`;

const out = {
  hookSpecificOutput: {
    hookEventName: "PostToolUse",
    additionalContext: message,
  },
};
process.stdout.write(JSON.stringify(out));

appendTelemetry({
  schemaVersion: 1,
  ts,
  event: "loop_detected",
  source: "PostToolUse",
  file,
  count,
});
