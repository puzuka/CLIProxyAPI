#!/usr/bin/env node
// context-budget.mjs — explicit token-budget orchestration for SessionStart
// context injection. Without a budget, memory + observations + skill hints
// grow unbounded and silently crowd out the conversation window; with one,
// each source gets an explicit character allocation, highest-value first,
// and unused allocation rolls over to the next source.
//
// Sources (priority order — earlier sources evict later ones, never the
// reverse):
//   1. active-tasks   .harness/state/active-tasks.json (or active-task.txt)
//   2. memory         .harness/memory/*.md (project memory notes)
//   3. observations   .harness/memory/observations/*.json (newest first)
//   4. skills         .harness/skill-index.json (name — description lines)
//
// Config (.harness/config.json#contextBudget):
//   { "enabled": true, "totalChars": 24000,
//     "weights": { "activeTasks": 0.15, "memory": 0.45, "observations": 0.2, "skills": 0.2 } }
//
// Usage:
//   node .harness/scripts/context-budget.mjs            # budgeted packet (text)
//   node .harness/scripts/context-budget.mjs --json     # packet + per-source accounting
//   node .harness/scripts/context-budget.mjs --report   # accounting only
// Exit 0 always — context assembly must never block a session.
import { existsSync, readFileSync, readdirSync, realpathSync } from "node:fs";
import { pathToFileURL } from "node:url";
import { resolve, join } from "node:path";

const ROOT = process.env.CLAUDE_PROJECT_DIR || process.cwd();
const DEFAULT_TOTAL_CHARS = 24_000;
const DEFAULT_WEIGHTS = { activeTasks: 0.15, memory: 0.45, observations: 0.2, skills: 0.2 };

function readJson(path, fallback = null) {
  try {
    return JSON.parse(readFileSync(path, "utf8"));
  } catch {
    return fallback;
  }
}

function budgetConfig() {
  const cfg = readJson(resolve(ROOT, ".harness/config.json"), {}) || {};
  const raw = cfg.contextBudget || {};
  const weights = { ...DEFAULT_WEIGHTS };
  for (const [key, value] of Object.entries(raw.weights || {})) {
    if (key in weights && typeof value === "number" && value >= 0) weights[key] = value;
  }
  return {
    enabled: raw.enabled !== false,
    totalChars: Number.isInteger(raw.totalChars) && raw.totalChars > 0 ? raw.totalChars : DEFAULT_TOTAL_CHARS,
    weights,
  };
}

function activeTasksSource() {
  const registry = readJson(resolve(ROOT, ".harness/state/active-tasks.json"));
  if (registry && Array.isArray(registry.tasks) && registry.tasks.length > 0) {
    return registry.tasks
      .map((task) => `- ${task.id || task.taskId || "(unnamed)"}${task.status ? ` [${task.status}]` : ""}${task.summary ? `: ${task.summary}` : ""}`)
      .join("\n");
  }
  try {
    const single = readFileSync(resolve(ROOT, ".harness/state/active-task.txt"), "utf8").split(/\r?\n/)[0].trim();
    return single ? `- ${single}` : "";
  } catch {
    return "";
  }
}

function memorySource() {
  const dir = resolve(ROOT, ".harness/memory");
  if (!existsSync(dir)) return "";
  const chunks = [];
  for (const name of readdirSync(dir).filter((f) => f.endsWith(".md")).sort()) {
    chunks.push(readFileSync(join(dir, name), "utf8").trim());
  }
  return chunks.filter(Boolean).join("\n\n");
}

function observationsSource() {
  const dir = resolve(ROOT, ".harness/memory/observations");
  if (!existsSync(dir)) return "";
  const files = readdirSync(dir).filter((f) => f.endsWith(".json")).sort().reverse();
  const lines = [];
  for (const name of files) {
    const obs = readJson(join(dir, name));
    if (!obs) continue;
    const tasks = Array.isArray(obs.taskIds) && obs.taskIds.length ? obs.taskIds.join(",") : "-";
    const files_ = Array.isArray(obs.filesTouched) ? obs.filesTouched.length : 0;
    const failures = Array.isArray(obs.failures) ? obs.failures.length : 0;
    const intent = String(obs.lastUserIntent || "").replace(/\s+/g, " ").slice(0, 160);
    lines.push(`- ${obs.ts || name} task=${tasks} files=${files_} failures=${failures}${intent ? `: ${intent}` : ""}`);
  }
  return lines.join("\n");
}

function skillsSource() {
  const index = readJson(resolve(ROOT, ".harness/skill-index.json"));
  if (!index || !Array.isArray(index.skills)) return "";
  return index.skills
    .map((skill) => `- ${skill.name}${skill.description ? ` — ${String(skill.description).slice(0, 120)}` : ""}`)
    .join("\n");
}

// Trim to a char allocation on a line boundary so we never emit half a
// sentence; a truncation marker tells the agent more exists on disk.
function fitToAllocation(text, allocation, sourcePath) {
  if (text.length <= allocation) return { text, truncated: false };
  let cut = text.lastIndexOf("\n", allocation);
  if (cut < allocation * 0.5) cut = allocation;
  return {
    text: `${text.slice(0, cut).trimEnd()}\n… [truncated by context budget — full content in ${sourcePath}]`,
    truncated: true,
  };
}

export function assemble({ totalChars, weights } = budgetConfig()) {
  const sources = [
    { name: "activeTasks", title: "Active tasks", text: activeTasksSource(), path: ".harness/state/active-tasks.json" },
    { name: "memory", title: "Project memory", text: memorySource(), path: ".harness/memory/" },
    { name: "observations", title: "Recent session observations", text: observationsSource(), path: ".harness/memory/observations/" },
    { name: "skills", title: "Available skills", text: skillsSource(), path: ".harness/skill-index.json" },
  ];
  const accounting = [];
  const parts = [];
  let carryover = 0;
  for (const source of sources) {
    const baseAllocation = Math.floor(totalChars * (weights[source.name] ?? 0));
    const allocation = baseAllocation + carryover;
    if (!source.text) {
      accounting.push({ source: source.name, allocated: baseAllocation, used: 0, truncated: false });
      carryover = allocation;
      continue;
    }
    const fitted = fitToAllocation(source.text, allocation, source.path);
    accounting.push({ source: source.name, allocated: baseAllocation, used: fitted.text.length, truncated: fitted.truncated });
    carryover = Math.max(0, allocation - fitted.text.length);
    parts.push(`## ${source.title}\n${fitted.text}`);
  }
  return { packet: parts.join("\n\n"), accounting, totalChars };
}

const argv = process.argv.slice(2);
const opts = { json: argv.includes("--json"), report: argv.includes("--report"), budget: 0 };
const budgetArg = argv.find((a) => a.startsWith("--budget="));
if (budgetArg) opts.budget = Number.parseInt(budgetArg.slice("--budget=".length), 10) || 0;
const budgetIdx = argv.indexOf("--budget");
if (budgetIdx >= 0) opts.budget = Number.parseInt(argv[budgetIdx + 1] || "", 10) || 0;

// realpath both sides: import.meta.url resolves symlinks (macOS /tmp →
// /private/tmp) while argv[1] does not — a plain string compare misfires.
function invokedDirectly() {
  try {
    return import.meta.url === pathToFileURL(realpathSync(process.argv[1])).href;
  } catch {
    return false;
  }
}

if (invokedDirectly()) {
  const config = budgetConfig();
  if (!config.enabled) process.exit(0);
  if (opts.budget > 0) config.totalChars = opts.budget;
  const { packet, accounting, totalChars } = assemble(config);
  if (opts.report) {
    console.log(JSON.stringify({ totalChars, accounting }, null, 2));
  } else if (opts.json) {
    console.log(JSON.stringify({ totalChars, accounting, packet }, null, 2));
  } else if (packet) {
    console.log(packet);
  }
}
