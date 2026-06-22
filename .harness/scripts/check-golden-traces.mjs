#!/usr/bin/env node
// check-golden-traces.mjs — deterministic replay / golden-trace regression runner.
//
// Each golden case in .harness/golden/*.json describes:
//   - target script + argv + stdin payload
//   - fixture files to materialize in a hermetic tempdir
//   - expected exit code and stdout assertions
//
// The runner is hermetic: each case runs in its own mkdtemp dir. CLAUDE_PROJECT_DIR
// is set to that tempdir so scripts that read .harness/** find the fixtures.
//
// Script resolution order (documented):
//   1. If running from an installed harness project: {CLAUDE_PROJECT_DIR}/.harness/scripts/{script}
//   2. If running from the kit repo itself: src/templates/scripts/{script}
//   3. Fallback: scripts/{script} (kit-level wrappers)
//
// Exits:
//   0 — all cases passed
//   1 — argument / configuration error
//   2 — one or more golden cases regressed

import { mkdtemp, mkdir, writeFile, readFile, readdir, rm } from "node:fs/promises";
import { existsSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname, basename } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const SCRIPT_DIR = dirname(fileURLToPath(import.meta.url));
const KIT_ROOT = resolve(SCRIPT_DIR, "../../..");  // agent-harness-kit root when inside src/templates/scripts/

function parseArgs(argv) {
  const opts = {
    goldenDir: "",
    json: false,
    cwd: process.cwd(),
    only: "",
  };
  for (const arg of argv) {
    if (arg === "--json") opts.json = true;
    else if (arg.startsWith("--golden-dir=")) opts.goldenDir = arg.slice("--golden-dir=".length);
    else if (arg.startsWith("--cwd=")) opts.cwd = resolve(arg.slice("--cwd=".length));
    else if (arg.startsWith("--only=")) opts.only = arg.slice("--only=".length).trim();
  }
  return opts;
}

const opts = parseArgs(process.argv.slice(2));
const ROOT = resolve(opts.cwd);

function chooseGoldenDir() {
  if (opts.goldenDir) return resolve(ROOT, opts.goldenDir);
  for (const candidate of [
    ".harness/golden",
    "src/templates/.harness/golden",
  ]) {
    const p = resolve(ROOT, candidate);
    if (existsSync(p)) return p;
  }
  return resolve(ROOT, ".harness/golden");
}

// Resolve a target script name to an absolute path.
// Resolution order is documented in the file header above.
function resolveScript(scriptName, tempDir) {
  // 1. Installed harness project: tempdir has .harness/scripts/ populated from fixtures
  const inHarness = join(tempDir, ".harness", "scripts", scriptName);
  if (existsSync(inHarness)) return inHarness;

  // 2. Kit repo src/templates/scripts/ (where this runner lives)
  const inTemplates = join(SCRIPT_DIR, scriptName);
  if (existsSync(inTemplates)) return inTemplates;

  // 3. Kit-level scripts/ wrappers
  const inKitScripts = join(KIT_ROOT, "scripts", scriptName);
  if (existsSync(inKitScripts)) return inKitScripts;

  return null;
}

function loadJson(path) {
  try {
    return JSON.parse(readFileSync_sync(path));
  } catch (err) {
    return { _loadError: err.message };
  }
}

// Synchronous readFile (we use top-level await only for async fixtures)
import { readFileSync } from "node:fs";

function loadCase(path) {
  let raw;
  try {
    raw = readFileSync(path, "utf8");
  } catch (err) {
    return { _loadError: `cannot read ${path}: ${err.message}` };
  }
  try {
    return JSON.parse(raw);
  } catch (err) {
    return { _loadError: `invalid JSON in ${path}: ${err.message}` };
  }
}

async function listCaseFiles(goldenDir) {
  if (!existsSync(goldenDir)) return [];
  const entries = await readdir(goldenDir, { withFileTypes: true });
  return entries
    .filter((e) => e.isFile() && e.name.endsWith(".json"))
    .map((e) => join(goldenDir, e.name))
    .sort();
}

async function materializeFixtures(tempDir, fixtures) {
  for (const fixture of (fixtures || [])) {
    const abs = join(tempDir, fixture.path);
    await mkdir(dirname(abs), { recursive: true });
    const content =
      typeof fixture.content === "string"
        ? fixture.content
        : JSON.stringify(fixture.content, null, 2) + "\n";
    await writeFile(abs, content, "utf8");
  }
}

function getNestedValue(obj, dotPath) {
  const parts = dotPath.split(".");
  let current = obj;
  for (const part of parts) {
    if (current === null || current === undefined || typeof current !== "object") {
      return undefined;
    }
    current = current[part];
  }
  return current;
}

function runCase(goldenCase, tempDir) {
  const { target, expect: expected } = goldenCase;
  const scriptPath = resolveScript(target.script, tempDir);

  if (!scriptPath) {
    return {
      passed: false,
      reason: `script not found: ${target.script}`,
      assertions: [],
    };
  }

  const stdinInput =
    target.stdin === null || target.stdin === undefined
      ? ""
      : typeof target.stdin === "string"
      ? target.stdin
      : JSON.stringify(target.stdin);

  const env = {
    ...process.env,
    CLAUDE_PROJECT_DIR: tempDir,
    AHK_DISABLE_TELEMETRY: "1",  // prevent writes outside tempdir by default
    ...(target.env || {}),
  };

  // Choose executor based on script extension
  const isSh = target.script.endsWith(".sh");
  const cmd = isSh ? "bash" : "node";
  const args = isSh
    ? [scriptPath, ...(target.argv || [])]
    : [scriptPath, ...(target.argv || [])];

  const result = spawnSync(cmd, args, {
    cwd: tempDir,
    input: stdinInput,
    encoding: "utf8",
    env,
    timeout: 15000,
  });

  const assertions = [];
  let passed = true;

  // Exit code
  if (result.status !== expected.exitCode) {
    assertions.push({
      pass: false,
      field: "exitCode",
      expected: expected.exitCode,
      actual: result.status,
      detail: `expected exit ${expected.exitCode} got ${result.status}\nstdout: ${result.stdout?.slice(0, 400)}\nstderr: ${result.stderr?.slice(0, 400)}`,
    });
    passed = false;
  } else {
    assertions.push({ pass: true, field: "exitCode", expected: expected.exitCode, actual: result.status });
  }

  const stdout = result.stdout || "";

  // stdoutIncludes
  for (const needle of (expected.stdoutIncludes || [])) {
    if (!stdout.includes(needle)) {
      assertions.push({ pass: false, field: "stdoutIncludes", expected: needle, actual: "(not found)", detail: `stdout does not include: ${needle}` });
      passed = false;
    } else {
      assertions.push({ pass: true, field: "stdoutIncludes", expected: needle });
    }
  }

  // stdoutExcludes
  for (const needle of (expected.stdoutExcludes || [])) {
    if (stdout.includes(needle)) {
      assertions.push({ pass: false, field: "stdoutExcludes", expected: `absent: ${needle}`, actual: "(found)", detail: `stdout must not include: ${needle}` });
      passed = false;
    } else {
      assertions.push({ pass: true, field: "stdoutExcludes", expected: `absent: ${needle}` });
    }
  }

  // outputFiles
  for (const fileSpec of (expected.outputFiles || [])) {
    const filePath = join(tempDir, fileSpec.path);
    if (!existsSync(filePath)) {
      assertions.push({ pass: false, field: "outputFiles", expected: fileSpec.path, actual: "(not found)", detail: `output file not found: ${fileSpec.path}` });
      passed = false;
      continue;
    }
    let parsed;
    try {
      parsed = JSON.parse(readFileSync(filePath, "utf8"));
    } catch (err) {
      assertions.push({ pass: false, field: "outputFiles", expected: fileSpec.path, actual: "(invalid JSON)", detail: `output file is not valid JSON: ${err.message}` });
      passed = false;
      continue;
    }
    for (const jpe of (fileSpec.jsonPathEquals || [])) {
      const actual = getNestedValue(parsed, jpe.path);
      const expected_val = jpe.value;
      const eq = JSON.stringify(actual) === JSON.stringify(expected_val);
      if (!eq) {
        assertions.push({ pass: false, field: `outputFiles[${fileSpec.path}].${jpe.path}`, expected: expected_val, actual, detail: `jsonPath ${jpe.path}: expected ${JSON.stringify(expected_val)}, got ${JSON.stringify(actual)}` });
        passed = false;
      } else {
        assertions.push({ pass: true, field: `outputFiles[${fileSpec.path}].${jpe.path}`, expected: expected_val });
      }
    }
  }

  return { passed, assertions };
}

async function main() {
  const goldenDir = chooseGoldenDir();
  const caseFiles = await listCaseFiles(goldenDir);

  if (caseFiles.length === 0 && !existsSync(goldenDir)) {
    const msg = `golden traces: no golden directory found at ${goldenDir}`;
    if (opts.json) {
      console.log(JSON.stringify({ status: "error", error: msg, cases: [] }, null, 2));
    } else {
      console.error(msg);
    }
    process.exit(1);
  }

  const results = [];
  let regressions = 0;

  for (const caseFile of caseFiles) {
    const goldenCase = loadCase(caseFile);
    const id = goldenCase.id || basename(caseFile, ".json");

    if (goldenCase._loadError) {
      results.push({ id, file: caseFile, passed: false, error: goldenCase._loadError, assertions: [] });
      regressions += 1;
      continue;
    }

    if (opts.only && id !== opts.only) continue;

    let tempDir;
    try {
      tempDir = await mkdtemp(join(tmpdir(), `ahk-golden-${id.slice(0, 20)}-`));
      await materializeFixtures(tempDir, goldenCase.fixtures);
      const { passed, assertions, reason } = runCase(goldenCase, tempDir);

      results.push({
        id,
        description: goldenCase.description || "",
        file: caseFile,
        passed,
        reason: reason || null,
        assertions,
      });
      if (!passed) regressions += 1;
    } catch (err) {
      results.push({ id, file: caseFile, passed: false, error: err.message, assertions: [] });
      regressions += 1;
    } finally {
      if (tempDir) {
        try { await rm(tempDir, { recursive: true, force: true }); } catch { /* best effort */ }
      }
    }
  }

  const status = regressions === 0 ? "passed" : "regressed";
  const payload = {
    status,
    cases: results.length,
    regressions,
    results,
  };

  if (opts.json) {
    console.log(JSON.stringify(payload, null, 2));
  } else if (status === "passed") {
    console.log(`golden traces: OK (${results.length} cases, 0 regressions)`);
  } else {
    console.error(`golden traces: REGRESSED (${regressions}/${results.length} cases failed)`);
    for (const r of results) {
      if (r.passed) continue;
      console.error(`\n  FAIL: ${r.id}`);
      if (r.error) {
        console.error(`    error: ${r.error}`);
      } else {
        for (const a of r.assertions) {
          if (!a.pass) {
            console.error(`    [${a.field}] expected=${JSON.stringify(a.expected)} actual=${JSON.stringify(a.actual)}`);
            if (a.detail) console.error(`      detail: ${a.detail}`);
          }
        }
      }
    }
  }

  process.exit(regressions > 0 ? 2 : 0);
}

main().catch((err) => {
  console.error("golden-traces runner error:", err.message);
  process.exit(1);
});
