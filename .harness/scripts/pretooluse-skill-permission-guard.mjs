#!/usr/bin/env node
import { existsSync, readFileSync, appendFileSync, mkdirSync } from "node:fs";
import { resolve } from "node:path";
import {
  normalizePermission,
  overbroadSensitiveBashPermission,
  permissionMatchesTool,
  canonicalKiroToolName,
  singleShellCommand,
} from "./_lib/permission-matching.mjs";

const ROOT = process.env.CLAUDE_PROJECT_DIR || process.cwd();
const POLICY_PATH = resolve(ROOT, ".harness/permissions.json");
const CONFIG_PATH = resolve(ROOT, ".harness/config.json");
const TELEMETRY_PATH = resolve(ROOT, ".harness/telemetry.jsonl");
const ACTIVE_TASK_PATH = resolve(ROOT, ".harness/state/active-task.txt");
const ACTIVE_SKILL_EVENTS = new Set(["skill_started", "skill_active"]);
const INACTIVE_SKILL_EVENTS = new Set([
  "skill_completed",
  "skill_complete",
  "skill_exited",
  "skill_finished",
  "skill_failed",
  "skill_cancelled",
]);
const MUTATING_TOOLS = new Set(["Edit", "Write", "MultiEdit", "apply_patch"]);
const CODEX_BOOKKEEPING_TOOL_NAMES = new Set([
  "create_goal",
  "functions.create_goal",
  "get_goal",
  "functions.get_goal",
  "update_goal",
  "functions.update_goal",
  "update_plan",
  "functions.update_plan",
]);
const TASK_RECOVERY_TOOL_NAMES = new Set([
  "codex_app.read_thread_terminal",
  "mcp__code_review_graph.detect_changes_tool",
  "mcp__code_review_graph.find_large_functions_tool",
  "mcp__code_review_graph.get_affected_flows_tool",
  "mcp__code_review_graph.get_architecture_overview_tool",
  "mcp__code_review_graph.get_bridge_nodes_tool",
  "mcp__code_review_graph.get_community_tool",
  "mcp__code_review_graph.get_flow_tool",
  "mcp__code_review_graph.get_hub_nodes_tool",
  "mcp__code_review_graph.get_impact_radius_tool",
  "mcp__code_review_graph.get_knowledge_gaps_tool",
  "mcp__code_review_graph.get_minimal_context_tool",
  "mcp__code_review_graph.get_review_context_tool",
  "mcp__code_review_graph.get_suggested_questions_tool",
  "mcp__code_review_graph.get_surprising_connections_tool",
  "mcp__code_review_graph.list_communities_tool",
  "mcp__code_review_graph.list_flows_tool",
  "mcp__code_review_graph.list_graph_stats_tool",
  "mcp__code_review_graph.query_graph_tool",
  "mcp__code_review_graph.semantic_search_nodes_tool",
  "mcp__code_review_graph.traverse_graph_tool",
]);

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

function parseJson(text, fallback = null) {
  try {
    return JSON.parse(text);
  } catch {
    return fallback;
  }
}

function readPolicy() {
  if (!existsSync(POLICY_PATH)) return null;
  return parseJson(readFileSync(POLICY_PATH, "utf8"));
}

function readConfig() {
  if (!existsSync(CONFIG_PATH)) return {};
  return parseJson(readFileSync(CONFIG_PATH, "utf8"), {}) || {};
}

function readJsonFile(path) {
  if (!existsSync(path)) return null;
  return parseJson(readFileSync(path, "utf8"));
}

function findStringByKeys(value, keys, depth = 0) {
  if (!value || typeof value !== "object" || depth > 6) return "";
  for (const key of keys) {
    const candidate = value[key];
    if (typeof candidate === "string" && candidate.trim()) return candidate;
  }
  for (const child of Object.values(value)) {
    if (child && typeof child === "object") {
      const found = findStringByKeys(child, keys, depth + 1);
      if (found) return found;
    }
  }
  return "";
}

function inferSkillFromTelemetry(sessionId) {
  if (!sessionId || !existsSync(TELEMETRY_PATH)) return "";
  const lines = readFileSync(TELEMETRY_PATH, "utf8").trim().split("\n").filter(Boolean).slice(-500);
  for (let i = lines.length - 1; i >= 0; i -= 1) {
    const row = parseJson(lines[i]);
    if (!row || (row.session_id || row.sessionId || "") !== sessionId) continue;
    const event = String(row.event || "");
    if (INACTIVE_SKILL_EVENTS.has(event)) return "";
    if (ACTIVE_SKILL_EVENTS.has(event) && row.skill) return row.skill;
  }
  return "";
}

function inferTaskFromTelemetry(sessionId) {
  if (!sessionId || !existsSync(TELEMETRY_PATH)) return "";
  const lines = readFileSync(TELEMETRY_PATH, "utf8").trim().split("\n").filter(Boolean).slice(-500);
  for (let i = lines.length - 1; i >= 0; i -= 1) {
    const row = parseJson(lines[i]);
    if (!row) continue;
    if ((row.session_id || row.sessionId || "") !== sessionId) continue;
    const taskId = row.task_id || row.taskId || row.eval_task_id || row.regression_task_id || "";
    if (taskId) return taskId;
  }
  return "";
}

function activeTaskFromState() {
  if (!existsSync(ACTIVE_TASK_PATH)) return "";
  return readFileSync(ACTIVE_TASK_PATH, "utf8").trim();
}

function activeSkill(payload) {
  return (
    process.env.AHK_ACTIVE_SKILL ||
    payload.active_skill ||
    payload.activeSkill ||
    payload.skill ||
    payload.tool_input?.active_skill ||
    payload.tool_input?.skill_context ||
    inferSkillFromTelemetry(payload.session_id || payload.sessionId) ||
    ""
  );
}

function activeTask(payload) {
  return (
    process.env.AHK_ACTIVE_TASK ||
    process.env.AHK_ACTIVE_TASK_ID ||
    payload.active_task ||
    payload.activeTask ||
    payload.task_id ||
    payload.taskId ||
    payload.tool_input?.active_task ||
    payload.tool_input?.activeTask ||
    payload.tool_input?.task_id ||
    payload.tool_input?.taskId ||
    inferTaskFromTelemetry(payload.session_id || payload.sessionId) ||
    activeTaskFromState() ||
    ""
  );
}

function toolCommand(payload) {
  return (
    payload.tool_input?.command ||
    payload.tool_input?.cmd ||
    payload.input?.command ||
    payload.input?.cmd ||
    payload.command ||
    payload.cmd ||
    payload.tool_input?.pattern ||
    payload.tool_input?.file_path ||
    findStringByKeys(payload, ["command", "cmd"]) ||
    ""
  );
}

function isRecoveryBash(payload) {
  if ((payload.tool_name || "") !== "Bash") return false;
  const command = singleShellCommand(toolCommand(payload));
  if (!command) return false;
  return /^(?:node\s+)?\.harness\/scripts\/(?:task-evidence-check|check-evidence-attestation|explain)\.mjs(?:\s|$)/.test(command)
    || /^node\s+scripts\/(?:task-evidence-check|check-evidence-attestation|explain)\.mjs(?:\s|$)/.test(command)
    || /^npx\s+agent-harness-kit\s+explain(?:\s|$)/.test(command);
}

function isAdvisorTask(payload) {
  if ((payload.tool_name || "") !== "Task") return false;
  const input = payload.tool_input || payload.input || {};
  return [input.subagent_type, input.subagentType, input.agent, input.agent_id, input.agentId]
    .some((value) => String(value || "") === "advisor");
}

function patchText(payload) {
  return (
    payload.tool_input?.command ||
    payload.tool_input?.patch ||
    payload.input?.command ||
    payload.input?.patch ||
    payload.command ||
    payload.patch ||
    ""
  );
}

function patchMutationTargets(payload) {
  const text = String(patchText(payload));
  return [
    ...text.matchAll(/^\*\*\* (?:Add|Update|Delete) File: (.+)$/gm),
    ...text.matchAll(/^\*\*\* Move to: (.+)$/gm),
  ]
    .map((match) => match[1]?.trim())
    .filter(Boolean);
}

function mutationTargets(payload) {
  if (!MUTATING_TOOLS.has(payload.tool_name || "")) return [];
  const direct = (
    payload.tool_input?.file_path ||
    payload.tool_input?.path ||
    payload.tool_input?.file ||
    payload.input?.file_path ||
    payload.input?.path ||
    payload.input?.file ||
    payload.file_path ||
    payload.path ||
    ""
  );
  if (direct) return [direct];
  if ((payload.tool_name || "") === "apply_patch") return patchMutationTargets(payload);
  return [];
}

function mutationTarget(payload) {
  return mutationTargets(payload)[0] || "";
}

function normalizedProjectPath(value) {
  const text = String(value || "").trim();
  if (!text || hasUrlScheme(text)) return "";
  const abs = resolve(ROOT, text);
  return insideRoot(abs) ? relPath(abs) : "";
}

function relPath(path) {
  if (!path) return "";
  const raw = String(path).replace(/\\/g, "/");
  const root = ROOT.replace(/\\/g, "/");
  if (raw === root) return "";
  if (raw.startsWith(`${root}/`)) return raw.slice(root.length + 1);
  return raw.replace(/^\.\//, "");
}

function insideRoot(path) {
  const root = ROOT.replace(/\\/g, "/");
  const target = String(path || "").replace(/\\/g, "/");
  return target === root || target.startsWith(`${root}/`);
}

function payloadWorkdir(payload) {
  return (
    payload.tool_input?.cwd ||
    payload.tool_input?.workdir ||
    payload.tool_input?.working_directory ||
    payload.tool_input?.workingDirectory ||
    payload.input?.cwd ||
    payload.input?.workdir ||
    payload.cwd ||
    payload.workdir ||
    payload.working_directory ||
    payload.workingDirectory ||
    findStringByKeys(payload, ["cwd", "workdir", "working_directory", "workingDirectory"]) ||
    ""
  );
}

function commandDeclaredWorkdir(payload) {
  const command = String(toolCommand(payload) || "");
  const patterns = [
    /^\s*cd\s+(['"]?)([^'";&|]+)\1\s*(?:&&|;)/,
    /(?:^|\s)git\s+-C\s+(['"]?)([^'"\s;&|]+)\1(?:\s|$)/,
    /(?:^|\s)npm\s+(?:--prefix|-C)\s+(['"]?)([^'"\s;&|]+)\1(?:\s|$)/,
  ];
  for (const pattern of patterns) {
    const match = command.match(pattern);
    if (match?.[2]) return match[2].trim();
  }
  return "";
}

function toolRunsOutsideRoot(payload) {
  const dir = String(payloadWorkdir(payload) || commandDeclaredWorkdir(payload) || "").trim();
  if (!dir || hasUrlScheme(dir)) return false;
  return !insideRoot(resolve(ROOT, dir));
}

function hasUrlScheme(value) {
  return /^[a-z][a-z0-9+.-]*:/i.test(String(value || ""));
}

function stableId(value) {
  return /^[a-z0-9][a-z0-9._-]*$/.test(String(value || ""));
}

function resolveRepoLocal(value) {
  const text = String(value || "").trim();
  if (!text || hasUrlScheme(text)) return "";
  const abs = resolve(ROOT, text);
  return insideRoot(abs) ? abs : "";
}

function layerForPath(config, filePath) {
  const rel = relPath(filePath);
  if (!rel) return null;
  const domains = Array.isArray(config.domains) ? config.domains : [];
  for (const domain of domains) {
    const root = String(domain.root || "").replace(/^\.?\//, "").replace(/\/$/, "");
    const layers = Array.isArray(domain.layers) ? domain.layers : [];
    const pattern = domain.layerDirPattern || "{layer}";
    if (!root || !rel.startsWith(`${root}/`)) continue;
    for (const layer of layers) {
      const layerDir = String(pattern).replaceAll("{layer}", layer);
      if (rel === `${root}/${layerDir}` || rel.startsWith(`${root}/${layerDir}/`)) {
        return { domain: domain.name || "default", layer, rel };
      }
    }
    return { domain: domain.name || "default", layer: "", rel };
  }
  return null;
}

function knownLayers(config) {
  const layers = new Set();
  for (const domain of Array.isArray(config.domains) ? config.domains : []) {
    for (const layer of Array.isArray(domain.layers) ? domain.layers : []) layers.add(layer);
  }
  return layers;
}

function isHarnessProofArtifact(file) {
  return (
    file === ".harness/feature_list.json" ||
    file === ".harness/PROGRESS.md" ||
    file.startsWith(".harness/evidence/") ||
    file.startsWith(".harness/task-contracts/") ||
    file.startsWith(".harness/reviews/") ||
    file.startsWith(".harness/state/") ||
    file.startsWith(".harness/failures/records/")
  );
}

function isProofArtifactMutation(payload) {
  const targets = mutationTargets(payload).map(normalizedProjectPath).filter(Boolean);
  return targets.length > 0 && targets.every(isHarnessProofArtifact);
}

function isTaskRecoveryTool(payload) {
  const toolName = String(payload.tool_name || "");
  return CODEX_BOOKKEEPING_TOOL_NAMES.has(toolName)
    || TASK_RECOVERY_TOOL_NAMES.has(toolName)
    || isRecoveryBash(payload)
    || isAdvisorTask(payload)
    || isProofArtifactMutation(payload);
}

function isTechnicalMutationTarget(file) {
  return (
    /(^|\/)package(?:-lock)?\.json$/.test(file) ||
    /(^|\/)(pnpm-lock\.yaml|yarn\.lock|bun\.lockb)$/.test(file) ||
    /(^|\/)(tsconfig[^/]*\.json|jsconfig\.json)$/.test(file) ||
    /(^|\/)(next|vite|eslint|prettier|tailwind|postcss)\.config\.[cm]?[jt]s$/.test(file) ||
    /(^|\/)(pyproject\.toml|poetry\.lock|requirements[^/]*\.txt)$/.test(file) ||
    /(^|\/)(Cargo\.toml|Cargo\.lock|go\.mod|go\.sum|Package\.swift)$/.test(file) ||
    /(^|\/)(build\.gradle(?:\.kts)?|settings\.gradle(?:\.kts)?)$/.test(file) ||
    /(^|\/)Dockerfile[^/]*$/.test(file) ||
    /(^|\/)docker-compose[^/]*\.ya?ml$/.test(file) ||
    /^\.github\/workflows\/[^/]+\.ya?ml$/.test(file) ||
    /^\.harness\/config\.json$/.test(file) ||
    /^\.claude\/settings\.json$/.test(file) ||
    /^\.codex\/hooks\.json$/.test(file) ||
    /(^|\/)\.env\.(example|sample)$/.test(file)
  );
}

function taskContractsEnabled(config) {
  return config.taskContracts?.enabled !== false;
}

function requiresActiveTaskForMutationTargets(config) {
  return taskContractsEnabled(config) && config.taskContracts?.requireActiveTaskForMutationTargets === true;
}

function taskRequiredMutationTarget(config, payload) {
  if (!requiresActiveTaskForMutationTargets(config)) return "";
  for (const target of mutationTargets(payload)) {
    const normalized = normalizedProjectPath(target);
    if (!normalized || isHarnessProofArtifact(normalized)) continue;
    if (layerForPath(config, normalized)) return normalized;
    if (isTechnicalMutationTarget(normalized)) return normalized;
  }
  return "";
}

function permissionMatches(permission, payload) {
  return permissionMatchesTool(permission, {
    toolName: payload.tool_name || "",
    command: toolCommand(payload),
  });
}

function policyForSkill(policy, skill) {
  if (!skill) return null;
  const skillPolicy = policy?.skills?.[skill];
  if (!skillPolicy) {
    return {
      allow: [],
      deny: policy?.default?.deny ?? [],
    };
  }
  return {
    allow: skillPolicy.allow ?? policy?.default?.allow ?? [],
    deny: [...(policy?.default?.deny ?? []), ...(skillPolicy.deny ?? [])],
  };
}

function policyForTask(config, taskId, { requireExisting = false } = {}) {
  if (!taskId) return null;
  if (!stableId(taskId)) {
    return {
      id: taskId,
      invalidTaskId: true,
    };
  }
  const contractsDir = config.taskContracts?.contractsDir || ".harness/task-contracts";
  const resolvedContractsDir = resolveRepoLocal(contractsDir);
  if (!resolvedContractsDir) {
    return {
      id: taskId,
      invalidContractsDir: contractsDir,
    };
  }
  const contract = readJsonFile(resolve(resolvedContractsDir, `${taskId}.json`));
  if (!contract) {
    return requireExisting
      ? {
          id: taskId,
          missingTaskContract: true,
          contractsDir,
        }
      : null;
  }
  if (contract.id && contract.id !== taskId) {
    return {
      id: taskId,
      mismatchedTaskId: contract.id,
    };
  }
  if (contract.riskTier === "high-risk") {
    const allow = contract.permissions?.allow;
    const allowedLayers = contract.scope?.allowedLayers;
    const invalidAllow = !Array.isArray(allow)
      || allow.length === 0
      || allow
        .map(normalizePermission)
        .some((permission) => permission === "*" || permission === "Bash(*)" || overbroadSensitiveBashPermission(permission));
    const invalidLayerScope = !Array.isArray(allowedLayers) || allowedLayers.length === 0;
    if (!contract.permissions || invalidAllow || invalidLayerScope) {
      const missing = [];
      if (!contract.permissions || invalidAllow) missing.push("non-wildcard permissions.allow");
      if (invalidLayerScope) missing.push("scope.allowedLayers");
      return {
        id: contract.id || taskId,
        invalidHighRiskControls: true,
        invalidHighRiskControlsReason: missing.join(" and "),
        allow: ["Read", "Grep", "Glob", "LS", "Bash(git status*)", "Bash(git diff*)"],
        deny: ["Edit", "Write", "MultiEdit", "Bash(*)"],
      };
    }
  }
  // A typo'd layer name in scope.allowedLayers used to deny every mutation
  // with an unhelpful "file is in layer X" message. Validate the names against
  // the layers declared in .harness/config.json#domains so the contract author
  // gets told the actual mistake and the valid options.
  const scopedLayers = contract.scope?.allowedLayers;
  if (Array.isArray(scopedLayers) && scopedLayers.length > 0) {
    const declared = knownLayers(config);
    if (declared.size > 0) {
      const unknown = scopedLayers.filter((layer) => !declared.has(layer));
      if (unknown.length > 0) {
        return {
          id: contract.id || taskId,
          unknownLayers: unknown,
          declaredLayers: [...declared],
        };
      }
    }
  }
  if (!contract.permissions) {
    return requireExisting
      ? {
          id: contract.id || taskId,
          missingTaskPermissions: true,
        }
      : null;
  }
  return {
    id: contract.id || taskId,
    allow: contract.permissions.allow || [],
    deny: contract.permissions.deny || [],
    allowedLayers: contract.scope?.allowedLayers || [],
  };
}

function enforcePolicy({ label, id, rule, payload }) {
  if (!rule) return "";
  if (rule.invalidTaskId) {
    return `${label} "${id}" is not a stable lowercase id; task-scoped tools require a valid task contract id.`;
  }
  if (rule.invalidContractsDir) {
    return `${label} "${id}" cannot load task contracts because contractsDir must stay inside the project root.`;
  }
  if (rule.mismatchedTaskId) {
    return `${label} "${id}" cannot use task contract "${rule.mismatchedTaskId}" because the contract id does not match the active task.`;
  }
  if (rule.missingTaskContract) {
    return `${label} "${id}" requires ${rule.contractsDir}/${id}.json before mutating source or technical config files.`;
  }
  if (rule.missingTaskPermissions) {
    return `${label} "${id}" must declare permissions.allow before mutating source or technical config files.`;
  }
  if (rule.unknownLayers) {
    if (mutationTargets(payload).length === 0) return "";
    return `${label} "${id}" declares unknown layer(s) ${rule.unknownLayers.join(", ")} in scope.allowedLayers; layers defined in .harness/config.json#domains are: ${rule.declaredLayers.join(", ")}. Fix the task contract before mutating files.`;
  }
  if (rule.invalidHighRiskControls) {
    const readOnlyAllowed = (rule.allow || []).some((permission) => permissionMatches(permission, payload));
    if (!readOnlyAllowed) {
      return `${label} "${id}" is high-risk and must declare ${rule.invalidHighRiskControlsReason} before mutating tools can run.`;
    }
    return "";
  }
  const denied = (rule.deny || []).find((permission) => permissionMatches(permission, payload));
  if (denied) {
    return `${label} "${id}" is not allowed to use ${payload.tool_name || "this tool"} by deny rule ${denied}.`;
  }
  if (Array.isArray(rule.allow) && rule.allow.length > 0) {
    const allowed = rule.allow.some((permission) => permissionMatches(permission, payload));
    if (!allowed) {
      const canonical = canonicalKiroToolName(payload.tool_name || "");
      const aliasHint = canonical && canonical !== (payload.tool_name || "")
        ? ` This tool maps to "${canonical}" — add "${canonical}" to the task contract's permissions.allow.`
        : "";
      return `${label} "${id}" is not allowed to use ${payload.tool_name || "this tool"} by its allow list.${aliasHint}`;
    }
  }
  return "";
}

function enforceTaskRequiredMutationTarget({ target, taskId }) {
  if (!target || taskId) return "";
  return `Mutation of "${target}" requires an active task contract. Create or activate .harness/task-contracts/<task-id>.json before editing source or technical config files.`;
}

function enforceTaskScope({ taskId, taskRule, config, payload }) {
  if (!taskRule || !Array.isArray(taskRule.allowedLayers) || taskRule.allowedLayers.length === 0) {
    return "";
  }
  for (const target of mutationTargets(payload)) {
    const layer = layerForPath(config, target);
    if (!layer) continue;
    if (!layer.layer) {
      return `Task "${taskId}" allows layer(s) ${taskRule.allowedLayers.join(", ")} but ${layer.rel} is unlayered under domain "${layer.domain}".`;
    }
    if (!taskRule.allowedLayers.includes(layer.layer)) {
      return `Task "${taskId}" allows layer(s) ${taskRule.allowedLayers.join(", ")} but ${layer.rel} is in layer "${layer.layer}".`;
    }
  }
  return "";
}

// Early advisor-proof validation: a decision that references a runtime proof
// which doesn't exist yet (or was invented) used to be caught only by the Stop
// hook, far from the write that caused it. For full-content writes we can
// verify the referenced proof row at write time. Edits/patches with partial
// content are skipped — the Stop hook remains the final gate.
function advisorDecisionEarlyCheck(payload) {
  if ((payload.tool_name || "") !== "Write") return "";
  const target = normalizedProjectPath(mutationTarget(payload));
  const match = target.match(/^\.harness\/reviews\/([^/]+)\/advisor-decision\.json$/);
  if (!match) return "";
  const content = payload.tool_input?.content ?? payload.input?.content ?? "";
  const decision = parseJson(String(content));
  if (!decision || typeof decision !== "object") return "";
  const proof = decision.provenance?.runtimeProof;
  if (!proof || typeof proof !== "object") return "";
  const proofRel = typeof proof.path === "string" && proof.path
    ? proof.path
    : `.harness/state/advisor-runs/${match[1]}.jsonl`;
  const proofAbs = resolveRepoLocal(proofRel);
  if (!proofAbs || !existsSync(proofAbs)) {
    return `Advisor decision for task "${match[1]}" references runtime proof ${proofRel} but that proof file does not exist yet. Run the advisor (subagent or .harness/scripts/codex-advisor-run.mjs) before persisting the decision.`;
  }
  const rows = readFileSync(proofAbs, "utf8")
    .trim()
    .split("\n")
    .map((line) => parseJson(line))
    .filter(Boolean);
  const bound = rows.some((row) => row.eventId === proof.eventId && row.inputHash === proof.inputHash);
  if (!bound) {
    return `Advisor decision for task "${match[1]}" references runtime proof eventId=${proof.eventId || "(missing)"} which is not present in ${proofRel}. Copy eventId and inputHash from the latest advisor proof row instead of inventing them.`;
  }
  return "";
}

function deny(reason) {
  logPermissionDenied({ skill, taskId, payload, reason });
  const out = {
    hookSpecificOutput: {
      hookEventName: "PreToolUse",
      permissionDecision: "deny",
      permissionDecisionReason: reason,
    },
  };
  process.stdout.write(JSON.stringify(out));
}

function logPermissionDenied({ skill, taskId, payload, reason }) {
  if (process.env.AHK_DISABLE_TELEMETRY === "1") return;
  mkdirSync(resolve(ROOT, ".harness"), { recursive: true });
  const row = {
    schemaVersion: 1,
    ts: new Date().toISOString(),
    event: "permission_denied",
    rule: "skill-permission-guard",
    hook: "PreToolUse",
    skill,
    task_id: taskId,
    tool: payload.tool_name || "",
    reason,
  };
  appendFileSync(TELEMETRY_PATH, JSON.stringify(row) + "\n");
}

function logBypass({ skill, taskId, payload, reason }) {
  mkdirSync(resolve(ROOT, ".harness"), { recursive: true });
  const row = {
    ts: new Date().toISOString(),
    bypass: process.env.AHK_ALLOW_BYPASS === "1" ? "AHK_ALLOW_BYPASS" : "AHK_SKILL_PERMISSIONS_MODE=warn",
    rule: "skill-permission-guard",
    skill,
    task_id: taskId,
    tool: payload.tool_name || "",
    reason,
  };
  appendFileSync(resolve(ROOT, ".harness/bypass.log"), JSON.stringify(row) + "\n");
}

const input = await readStdin();
const payload = parseJson(input, {});
if (process.env.AHK_RUNTIME === "kiro" && payload && typeof payload === "object") {
  payload.tool_name = canonicalKiroToolName(payload.tool_name);
}
if (toolRunsOutsideRoot(payload)) process.exit(0);
const policy = readPolicy();
if (!policy) process.exit(0);
const config = readConfig();

const skill = activeSkill(payload);
const taskId = activeTask(payload);
const requiredMutationTarget = taskRequiredMutationTarget(config, payload);
if (!skill && !taskId && !requiredMutationTarget) process.exit(0);

const skillRule = policyForSkill(policy, skill);
const taskRule = policyForTask(config, taskId, { requireExisting: Boolean(requiredMutationTarget) });
const recoveryAllowed = isTaskRecoveryTool(payload);
const reason =
  enforceTaskRequiredMutationTarget({ target: requiredMutationTarget, taskId }) ||
  advisorDecisionEarlyCheck(payload) ||
  (recoveryAllowed ? "" : enforcePolicy({ label: "Skill", id: skill, rule: skillRule, payload })) ||
  (recoveryAllowed ? "" : enforcePolicy({ label: "Task", id: taskId, rule: taskRule, payload })) ||
  enforceTaskScope({ taskId, taskRule, config, payload });

if (!reason) process.exit(0);

if (process.env.AHK_ALLOW_BYPASS === "1" || process.env.AHK_SKILL_PERMISSIONS_MODE === "warn") {
  logBypass({ skill, taskId, payload, reason });
  process.exit(0);
}

deny(reason);
