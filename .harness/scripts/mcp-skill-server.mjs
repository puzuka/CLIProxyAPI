#!/usr/bin/env node
// mcp-skill-server.mjs — expose this project's harness skills over MCP
// (stdio, newline-delimited JSON-RPC 2.0). The four rendered surfaces
// (.claude/.agents/.kiro) cover their own runtimes; this server makes the
// same skills loadable from ANY MCP-capable client without re-rendering.
// Register in .mcp.json: { "command": "node", "args": [".harness/scripts/mcp-skill-server.mjs"] }
//
// Tools:
//   list_skills — name, description, surface, version (from skill.json) per skill
//   load_skill  — full SKILL.md instructions for one named skill
//
// No dependencies; discovery mirrors skill-discovery.mjs (kept inline so the
// server stays a single self-contained file like the other hook scripts).
import { existsSync, readFileSync, readdirSync } from "node:fs";
import { resolve, join } from "node:path";
import { createInterface } from "node:readline";

const ROOT = process.env.CLAUDE_PROJECT_DIR || process.cwd();
const PROTOCOL_VERSION = "2025-06-18";

function serverVersion() {
  try {
    return JSON.parse(readFileSync(resolve(ROOT, ".harness/installed.json"), "utf8")).version || "0.0.0";
  } catch {
    return "0.0.0";
  }
}

function parseFrontmatter(text) {
  const m = text.match(/^---\n([\s\S]*?)\n---/);
  if (!m) return {};
  const fields = {};
  const lines = m[1].split("\n");
  for (let i = 0; i < lines.length; i += 1) {
    const entry = lines[i].match(/^([^:]+):\s*(.*)$/);
    if (!entry) continue;
    const key = entry[1].trim();
    let value = entry[2].trim();
    if (/^[>|][+-]?$/.test(value)) {
      const folded = value.startsWith(">");
      const chunks = [];
      while (i + 1 < lines.length && (lines[i + 1] === "" || /^\s/.test(lines[i + 1]))) {
        i += 1;
        chunks.push(lines[i].replace(/^\s{2}/, ""));
      }
      value = folded ? chunks.join(" ").trim() : chunks.join("\n").trim();
    }
    fields[key] = value;
  }
  return fields;
}

function discoverSkills() {
  const byName = new Map();
  for (const surface of [".claude/skills", ".agents/skills", ".kiro/skills"]) {
    const dir = resolve(ROOT, surface);
    if (!existsSync(dir)) continue;
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      if (!entry.isDirectory()) continue;
      const skillPath = join(dir, entry.name, "SKILL.md");
      if (!existsSync(skillPath)) continue;
      const fm = parseFrontmatter(readFileSync(skillPath, "utf8"));
      const name = fm.name || entry.name;
      if (byName.has(name)) continue;
      let version = "";
      const skillJsonPath = join(dir, entry.name, "skill.json");
      if (existsSync(skillJsonPath)) {
        try {
          version = JSON.parse(readFileSync(skillJsonPath, "utf8")).version || "";
        } catch {
          version = "";
        }
      }
      byName.set(name, {
        name,
        description: fm.description || "",
        path: `${surface}/${entry.name}/SKILL.md`,
        surface,
        version,
      });
    }
  }
  return [...byName.values()].sort((a, b) => a.name.localeCompare(b.name));
}

const TOOLS = [
  {
    name: "list_skills",
    description: "List the harness skills available in this project (name, description, surface, version).",
    inputSchema: { type: "object", properties: {}, additionalProperties: false },
  },
  {
    name: "load_skill",
    description: "Load the full SKILL.md instructions for one skill by name (names come from list_skills).",
    inputSchema: {
      type: "object",
      properties: { name: { type: "string", description: "Skill name from list_skills" } },
      required: ["name"],
      additionalProperties: false,
    },
  },
];

function textResult(text, isError = false) {
  const result = { content: [{ type: "text", text }] };
  if (isError) result.isError = true;
  return result;
}

function callTool(name, args) {
  if (name === "list_skills") {
    const skills = discoverSkills();
    return textResult(JSON.stringify({ count: skills.length, skills }, null, 2));
  }
  if (name === "load_skill") {
    const wanted = String(args?.name || "");
    const skill = discoverSkills().find((s) => s.name === wanted);
    if (!skill) return textResult(`Unknown skill "${wanted}". Call list_skills for available names.`, true);
    return textResult(readFileSync(resolve(ROOT, skill.path), "utf8"));
  }
  return textResult(`Unknown tool "${name}".`, true);
}

function handleRequest(method, params) {
  if (method === "initialize") {
    return {
      protocolVersion: params?.protocolVersion || PROTOCOL_VERSION,
      capabilities: { tools: {} },
      serverInfo: { name: "agent-harness-kit-skills", version: serverVersion() },
    };
  }
  if (method === "tools/list") return { tools: TOOLS };
  if (method === "tools/call") return callTool(params?.name, params?.arguments);
  if (method === "ping") return {};
  return undefined;
}

function send(message) {
  process.stdout.write(JSON.stringify(message) + "\n");
}

const rl = createInterface({ input: process.stdin, terminal: false });
rl.on("line", (line) => {
  const trimmed = line.trim();
  if (!trimmed) return;
  let msg;
  try {
    msg = JSON.parse(trimmed);
  } catch {
    return; // not JSON-RPC — ignore rather than crash the transport
  }
  if (!msg || typeof msg.method !== "string") return;
  if (msg.id === undefined || msg.id === null) return; // notification — nothing to answer
  try {
    const result = handleRequest(msg.method, msg.params);
    if (result === undefined) {
      send({ jsonrpc: "2.0", id: msg.id, error: { code: -32601, message: `Method not found: ${msg.method}` } });
      return;
    }
    send({ jsonrpc: "2.0", id: msg.id, result });
  } catch (error) {
    send({ jsonrpc: "2.0", id: msg.id, error: { code: -32603, message: error.message || String(error) } });
  }
});
rl.on("close", () => process.exit(0));
