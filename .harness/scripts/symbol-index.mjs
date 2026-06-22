#!/usr/bin/env node
// symbol-index.mjs — symbol-indexed navigation for the harness.
// Builds a lightweight symbol index (functions/classes/exports per file) so
// agents can jump to a symbol's file:line instead of reading whole files into
// context. Deliberately regex-based and dependency-free: this is navigation,
// not analysis — the structural test owns correctness, this owns "where is X".
//
// Usage:
//   node .harness/scripts/symbol-index.mjs                  # full index
//   node .harness/scripts/symbol-index.mjs --update <file>  # one file, incremental
//   node .harness/scripts/symbol-index.mjs --query <name>   # find a symbol
//   node .harness/scripts/symbol-index.mjs --query <name> --json
//   node .harness/scripts/symbol-index.mjs --from-hook      # PostToolUse mode:
//     reads the hook payload from stdin and incrementally updates the edited
//     file — but only when an index already exists (no surprise full scans).
//
// Index lives at .harness/state/symbol-index.json. Always exits 0 on
// query-miss (empty result is an answer, not an error).
import { existsSync, mkdirSync, readFileSync, readdirSync, statSync, writeFileSync } from "node:fs";
import { resolve, join, relative, extname } from "node:path";

const ROOT = process.env.CLAUDE_PROJECT_DIR || process.cwd();
const INDEX_PATH = resolve(ROOT, ".harness/state/symbol-index.json");
const MAX_FILE_BYTES = 512 * 1024;
const SKIP_DIRS = new Set([
  "node_modules", ".git", ".harness", ".claude", ".codex", ".kiro", ".agents",
  "dist", "build", "target", "vendor", "__pycache__", ".next", ".venv", "venv", "coverage",
]);

// kind extractors per extension. Each pattern's first capture group is the
// symbol name; "kind" labels the match for query output.
const EXTRACTORS = {
  ".ts": jsExtractors(), ".tsx": jsExtractors(), ".mts": jsExtractors(), ".cts": jsExtractors(),
  ".js": jsExtractors(), ".jsx": jsExtractors(), ".mjs": jsExtractors(), ".cjs": jsExtractors(),
  ".py": [
    { kind: "function", pattern: /^\s*(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)/ },
    { kind: "class", pattern: /^\s*class\s+([A-Za-z_][A-Za-z0-9_]*)/ },
  ],
  ".go": [
    { kind: "function", pattern: /^func(?:\s+\([^)]*\))?\s+([A-Za-z_][A-Za-z0-9_]*)/ },
    { kind: "type", pattern: /^type\s+([A-Za-z_][A-Za-z0-9_]*)/ },
  ],
  ".rs": [
    { kind: "function", pattern: /^\s*(?:pub\s+)?(?:async\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)/ },
    { kind: "type", pattern: /^\s*(?:pub\s+)?(?:struct|enum|trait)\s+([A-Za-z_][A-Za-z0-9_]*)/ },
  ],
  ".swift": [
    { kind: "function", pattern: /^\s*(?:public\s+|private\s+|internal\s+|open\s+)*func\s+([A-Za-z_][A-Za-z0-9_]*)/ },
    { kind: "type", pattern: /^\s*(?:public\s+|private\s+|internal\s+|open\s+|final\s+)*(?:class|struct|enum|protocol)\s+([A-Za-z_][A-Za-z0-9_]*)/ },
  ],
  ".kt": [
    { kind: "function", pattern: /^\s*(?:public\s+|private\s+|internal\s+|suspend\s+|override\s+)*fun\s+(?:<[^>]+>\s+)?([A-Za-z_][A-Za-z0-9_]*)/ },
    { kind: "type", pattern: /^\s*(?:public\s+|private\s+|internal\s+|data\s+|sealed\s+|abstract\s+|open\s+)*(?:class|interface|object)\s+([A-Za-z_][A-Za-z0-9_]*)/ },
  ],
};

function jsExtractors() {
  return [
    { kind: "function", pattern: /^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s*\*?\s*([A-Za-z_$][A-Za-z0-9_$]*)/ },
    { kind: "class", pattern: /^\s*(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\s+([A-Za-z_$][A-Za-z0-9_$]*)/ },
    { kind: "const", pattern: /^\s*export\s+(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)/ },
    { kind: "type", pattern: /^\s*(?:export\s+)?(?:type|interface|enum)\s+([A-Za-z_$][A-Za-z0-9_$]*)/ },
  ];
}

function extractSymbols(absPath) {
  const extractors = EXTRACTORS[extname(absPath)];
  if (!extractors) return null;
  let text;
  try {
    if (statSync(absPath).size > MAX_FILE_BYTES) return [];
    text = readFileSync(absPath, "utf8");
  } catch {
    return [];
  }
  const symbols = [];
  const lines = text.split("\n");
  for (let i = 0; i < lines.length; i += 1) {
    for (const { kind, pattern } of extractors) {
      const match = lines[i].match(pattern);
      if (match) {
        symbols.push({ name: match[1], kind, line: i + 1 });
        break;
      }
    }
  }
  return symbols;
}

function walk(dir, files = []) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.name.startsWith(".") && entry.isDirectory()) continue;
    if (SKIP_DIRS.has(entry.name)) continue;
    const abs = join(dir, entry.name);
    if (entry.isDirectory()) walk(abs, files);
    else if (EXTRACTORS[extname(entry.name)]) files.push(abs);
  }
  return files;
}

function readIndex() {
  try {
    return JSON.parse(readFileSync(INDEX_PATH, "utf8"));
  } catch {
    return { schemaVersion: 1, generatedAt: "", files: {} };
  }
}

function writeIndex(index) {
  mkdirSync(resolve(ROOT, ".harness/state"), { recursive: true });
  index.generatedAt = new Date().toISOString();
  writeFileSync(INDEX_PATH, JSON.stringify(index, null, 2) + "\n");
}

function fullIndex() {
  const index = { schemaVersion: 1, generatedAt: "", files: {} };
  for (const abs of walk(ROOT)) {
    const symbols = extractSymbols(abs);
    if (symbols && symbols.length > 0) index.files[relative(ROOT, abs)] = symbols;
  }
  writeIndex(index);
  return index;
}

function updateOne(relFile) {
  const abs = resolve(ROOT, relFile);
  const index = readIndex();
  const rel = relative(ROOT, abs);
  if (!existsSync(abs)) {
    delete index.files[rel];
  } else {
    const symbols = extractSymbols(abs);
    if (symbols === null) return index; // unsupported extension — nothing to do
    if (symbols.length > 0) index.files[rel] = symbols;
    else delete index.files[rel];
  }
  writeIndex(index);
  return index;
}

function query(index, name) {
  const needle = name.toLowerCase();
  const matches = [];
  for (const [file, symbols] of Object.entries(index.files)) {
    for (const symbol of symbols) {
      const exact = symbol.name === name;
      if (exact || symbol.name.toLowerCase().includes(needle)) {
        matches.push({ file, line: symbol.line, name: symbol.name, kind: symbol.kind, exact });
      }
    }
  }
  matches.sort((a, b) => Number(b.exact) - Number(a.exact) || a.file.localeCompare(b.file) || a.line - b.line);
  return matches.slice(0, 50);
}

function readStdin() {
  return new Promise((resolveRead) => {
    let input = "";
    process.stdin.setEncoding("utf8");
    process.stdin.on("data", (chunk) => {
      input += chunk;
    });
    process.stdin.on("end", () => resolveRead(input));
  });
}

const args = process.argv.slice(2);
const opts = { update: "", query: "", json: false, fromHook: args.includes("--from-hook") };
for (let i = 0; i < args.length; i += 1) {
  if (args[i] === "--update") opts.update = String(args[++i] || "");
  else if (args[i].startsWith("--update=")) opts.update = args[i].slice("--update=".length);
  else if (args[i] === "--query") opts.query = String(args[++i] || "");
  else if (args[i].startsWith("--query=")) opts.query = args[i].slice("--query=".length);
  else if (args[i] === "--json") opts.json = true;
}

if (opts.fromHook) {
  // PostToolUse passthrough: never block, never full-scan. Only refresh files
  // in an index the user (or a skill) already chose to build.
  if (process.env.AHK_DISABLE_SYMBOL_INDEX === "1" || !existsSync(INDEX_PATH)) process.exit(0);
  let payload = {};
  try {
    payload = JSON.parse(await readStdin());
  } catch {
    process.exit(0);
  }
  const target = payload?.tool_input?.file_path || payload?.tool_input?.path || "";
  if (target) {
    try {
      updateOne(target);
    } catch {
      // navigation index must never fail an edit
    }
  }
  process.exit(0);
}

if (opts.update) {
  const index = updateOne(opts.update);
  console.log(JSON.stringify({ updated: opts.update, files: Object.keys(index.files).length }));
} else if (opts.query) {
  const index = existsSync(INDEX_PATH) ? readIndex() : fullIndex();
  const matches = query(index, opts.query);
  if (opts.json) {
    console.log(JSON.stringify({ query: opts.query, matches }, null, 2));
  } else if (matches.length === 0) {
    console.log(`no symbols matching "${opts.query}" (index: ${Object.keys(index.files).length} files)`);
  } else {
    for (const m of matches) console.log(`${m.file}:${m.line}\t${m.kind}\t${m.name}`);
  }
} else {
  const index = fullIndex();
  const symbolCount = Object.values(index.files).reduce((acc, list) => acc + list.length, 0);
  console.log(JSON.stringify({ outPath: ".harness/state/symbol-index.json", files: Object.keys(index.files).length, symbols: symbolCount }, null, 2));
}
