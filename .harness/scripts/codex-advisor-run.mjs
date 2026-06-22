#!/usr/bin/env node
import { createHash } from "node:crypto";
import { existsSync } from "node:fs";
import { mkdir, readFile, writeFile, appendFile } from "node:fs/promises";
import { dirname, join, resolve } from "node:path";
import { spawnSync } from "node:child_process";

const DEFAULT_TIMEOUT_MS = 240_000;
const DEFAULT_RETRIES = 1;
const MAX_BACKOFF_MS = 15_000;

function parseArgs(argv) {
  const retriesEnv = Number.parseInt(process.env.AHK_CODEX_ADVISOR_RETRIES || "", 10);
  const opts = {
    cwd: process.cwd(),
    taskId: "",
    codex: process.env.AHK_CODEX_BINARY || "codex",
    timeoutMs: Number.parseInt(process.env.AHK_CODEX_ADVISOR_TIMEOUT_MS || "", 10) || DEFAULT_TIMEOUT_MS,
    retries: Number.isInteger(retriesEnv) && retriesEnv >= 0 ? retriesEnv : DEFAULT_RETRIES,
    json: false,
  };
  for (let idx = 0; idx < argv.length; idx += 1) {
    const arg = argv[idx];
    if (arg === "--task") opts.taskId = String(argv[++idx] || "");
    else if (arg.startsWith("--task=")) opts.taskId = arg.slice("--task=".length);
    else if (arg === "--cwd") opts.cwd = resolve(String(argv[++idx] || process.cwd()));
    else if (arg.startsWith("--cwd=")) opts.cwd = resolve(arg.slice("--cwd=".length));
    else if (arg === "--codex") opts.codex = String(argv[++idx] || opts.codex);
    else if (arg.startsWith("--codex=")) opts.codex = arg.slice("--codex=".length);
    else if (arg === "--timeout-ms") opts.timeoutMs = Number.parseInt(String(argv[++idx] || ""), 10);
    else if (arg.startsWith("--timeout-ms=")) opts.timeoutMs = Number.parseInt(arg.slice("--timeout-ms=".length), 10);
    else if (arg === "--retries") opts.retries = Number.parseInt(String(argv[++idx] || ""), 10);
    else if (arg.startsWith("--retries=")) opts.retries = Number.parseInt(arg.slice("--retries=".length), 10);
    else if (arg === "--json") opts.json = true;
  }
  return opts;
}

function sleepMs(ms) {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
}

function sha256(value) {
  return `sha256:${createHash("sha256").update(String(value || "")).digest("hex")}`;
}

async function firstLine(path) {
  try {
    return (await readFile(path, "utf8")).split(/\r?\n/)[0].trim();
  } catch {
    return "";
  }
}

function stableTaskId(value) {
  return /^[A-Za-z0-9._-]+$/.test(String(value || ""));
}

function parsedObject(candidate) {
  try {
    const parsed = JSON.parse(String(candidate || "").trim());
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) return parsed;
  } catch {
    // Try the next candidate.
  }
  return null;
}

function extractJsonDecisions(text) {
  const raw = String(text || "");
  const candidates = [];
  for (const match of raw.matchAll(/```(?:json)?\s*([\s\S]*?)```/gi)) {
    candidates.push(match[1]);
  }
  const first = raw.indexOf("{");
  const last = raw.lastIndexOf("}");
  if (first >= 0 && last > first) candidates.push(raw.slice(first, last + 1));
  return candidates.map(parsedObject).filter(Boolean);
}

function extractJsonDecision(text) {
  const decisions = extractJsonDecisions(text);
  return decisions[decisions.length - 1] || null;
}

function collectStrings(value, output = []) {
  if (typeof value === "string") output.push(value);
  else if (Array.isArray(value)) {
    for (const item of value) collectStrings(item, output);
  } else if (value && typeof value === "object") {
    for (const item of Object.values(value)) collectStrings(item, output);
  }
  return output;
}

function extractCodexJsonDecision(stdout) {
  let latest = null;
  for (const line of String(stdout || "").split(/\r?\n/)) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    const event = parsedObject(trimmed);
    if (!event) continue;
    for (const text of collectStrings(event)) {
      for (const decision of extractJsonDecisions(text)) {
        if (decision.reviewer === "advisor") latest = decision;
      }
    }
  }
  return latest;
}

function fail(message, detail = "") {
  const output = { status: "fail", error: message, detail };
  console.error(JSON.stringify(output, null, 2));
  process.exit(1);
}

function gitSha(cwd) {
  const result = spawnSync("git", ["rev-parse", "--short", "HEAD"], { cwd, encoding: "utf8" });
  return result.status === 0 ? result.stdout.trim() : "no-git";
}

function buildPrompt({ taskId, advisorText }) {
  return [
    "Run the mandatory advisor review for this repository.",
    "Read and follow the Codex advisor definition below. Inspect only repository files and read-only git state.",
    `Active task: ${taskId}`,
    "",
    "Return exactly one fenced json block matching .harness/schemas/review-decision.schema.json.",
    "Do not create or modify files. The harness runner will persist the decision and runtime proof.",
    "",
    "Advisor definition:",
    advisorText,
  ].join("\n");
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  if (!Number.isInteger(opts.timeoutMs) || opts.timeoutMs < 1) fail("--timeout-ms must be a positive integer");
  if (!Number.isInteger(opts.retries) || opts.retries < 0) fail("--retries must be a non-negative integer");

  const root = resolve(opts.cwd);
  const taskId = opts.taskId || await firstLine(join(root, ".harness/state/active-task.txt"));
  if (!stableTaskId(taskId)) {
    fail("Stable active task id is required", "Pass --task <taskId> or set .harness/state/active-task.txt.");
  }

  const advisorPath = ".codex/agents/advisor.toml";
  const advisorAbs = join(root, advisorPath);
  if (!existsSync(advisorAbs)) fail("Codex advisor definition is missing", advisorPath);

  const stateDir = join(root, ".harness/state");
  await mkdir(stateDir, { recursive: true });
  await writeFile(join(stateDir, "active-task.txt"), `${taskId}\n`);

  const advisorText = await readFile(advisorAbs, "utf8");
  const prompt = buildPrompt({ taskId, advisorText });
  const codexArgs = [
    "exec",
    "--json",
    "--ephemeral",
    "--sandbox",
    "read-only",
    "--config",
    'approval_policy="never"',
    "-C",
    root,
    prompt,
  ];
  const proofPath = `.harness/state/advisor-runs/${taskId}.jsonl`;
  // Retry transient failures (timeout, non-zero exit, spawn errors other than a
  // missing binary). A hung Codex CLI previously blocked the task until manual
  // intervention; each retry is recorded in the runtime-proof JSONL.
  const maxAttempts = opts.retries + 1;
  let run;
  for (let attempt = 1; attempt <= maxAttempts; attempt += 1) {
    run = spawnSync(opts.codex, codexArgs, {
      cwd: root,
      encoding: "utf8",
      timeout: opts.timeoutMs,
    });
    if (!run.error && run.status === 0) break;
    if (run.error?.code === "ENOENT" || attempt === maxAttempts) break;
    const reason = run.error ? (run.error.code || "spawn-error") : `exit-${run.status}`;
    const backoffMs = Math.min(MAX_BACKOFF_MS, 1000 * 2 ** (attempt - 1)) + Math.floor(Math.random() * 250);
    await mkdir(dirname(join(root, proofPath)), { recursive: true });
    await appendFile(join(root, proofPath), `${JSON.stringify({
      schemaVersion: 1,
      ts: new Date().toISOString(),
      event: "codex_advisor_retry",
      source: "CodexAdvisorRun",
      subagent: "advisor",
      taskId,
      attempt,
      maxAttempts,
      reason,
      backoffMs,
    })}\n`);
    console.error(`codex advisor attempt ${attempt}/${maxAttempts} failed (${reason}); retrying in ${backoffMs}ms`);
    sleepMs(backoffMs);
  }
  if (run.error && run.error.code === "ENOENT") {
    fail(`codex binary not found: ${opts.codex}`, "Install the Codex CLI or pass --codex <path>.");
  }
  if (run.error || run.status !== 0) {
    fail(
      `codex advisor run exited ${Number.isInteger(run.status) ? run.status : 1} after ${maxAttempts} attempt(s)`,
      `signal=${run.signal || ""}\nerror=${run.error?.code || ""}\nstderr=${(run.stderr || "").slice(-2000)}\nstdout=${(run.stdout || "").slice(-2000)}`,
    );
  }

  const decision = extractCodexJsonDecision(run.stdout) || extractJsonDecision(run.stdout);
  if (!decision) fail("Codex advisor output did not contain a JSON decision", String(run.stdout || "").slice(-2000));
  if (decision.reviewer !== "advisor") fail("Codex advisor decision reviewer must be advisor");
  // Any decision carrying a different taskId must not be persisted into the
  // active task's paths — a mis-targeted fail decision would otherwise land in
  // (and gate) the wrong task. Pass decisions additionally require an explicit
  // matching taskId.
  if (decision.taskId && decision.taskId !== taskId) {
    fail("Advisor decision taskId must match the active task", `decision.taskId=${decision.taskId} taskId=${taskId}`);
  }
  if (decision.decision === "pass" && decision.taskId !== taskId) {
    fail("Passing advisor decision taskId must match the active task", `decision.taskId=${decision.taskId || ""} taskId=${taskId}`);
  }

  const ts = new Date().toISOString();
  const decisionPath = `.harness/reviews/${taskId}/advisor-decision.json`;
  const proofInput = JSON.stringify({
    taskId,
    advisorPath,
    promptHash: sha256(prompt),
    stdoutHash: sha256(run.stdout || ""),
    outputHash: sha256(run.stdout || ""),
    decision,
  });
  const inputHash = sha256(proofInput);
  const eventId = `codex-${Date.now().toString(36)}-${inputHash.slice(7, 19)}`;
  const runtimeProof = {
    type: "codex-advisor-run",
    eventId,
    inputHash,
    path: proofPath,
  };
  const boundDecision = {
    ...decision,
    schemaVersion: decision.schemaVersion ?? 1,
    taskId: decision.taskId || taskId,
    featureId: decision.featureId || decision.taskId || taskId,
    createdAt: decision.createdAt || ts,
    provenance: {
      ...(decision.provenance || {}),
      source: "advisor-agent",
      trigger: decision.provenance?.trigger || "claim-done",
      createdBy: "advisor",
      runtimeProof,
    },
  };
  const proofRecord = {
    schemaVersion: 1,
    ts,
    event: "codex_advisor_run",
    source: "CodexAdvisorRun",
    subagent: "advisor",
    taskId,
    eventId,
    inputHash,
    proofPath,
    decisionPath,
    advisorPath,
    sha: gitSha(root),
  };

  await mkdir(dirname(join(root, proofPath)), { recursive: true });
  await appendFile(join(root, proofPath), `${JSON.stringify(proofRecord)}\n`);
  await mkdir(dirname(join(root, decisionPath)), { recursive: true });
  await writeFile(join(root, decisionPath), `${JSON.stringify(boundDecision, null, 2)}\n`);

  const payload = { status: "pass", taskId, decisionPath, proofPath, eventId, inputHash };
  if (opts.json) console.log(JSON.stringify(payload, null, 2));
  else {
    console.log(`codex advisor run: ${boundDecision.decision}`);
    console.log(`decision: ${decisionPath}`);
    console.log(`runtime proof: ${proofPath} eventId=${eventId}`);
  }
}

main().catch((error) => fail(error.message || String(error), error.stack || ""));
