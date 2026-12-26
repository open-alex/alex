import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import type { ApprovalInfo, ThreadInfo, ToolRunSummary, WorktreeDiffResponse } from "@/api/client";
import { stripAlexDelta } from "@/components/brand/ProductLogo";

/** Strips <alex_delta> blocks, stray inline markdown backticks & formatting noise from titles. */
export function stripTitleMarkdown(raw?: string): string {
  const noDelta = stripAlexDelta(raw);
  if (!noDelta) return t`未命名对话`;
  return (
    noDelta
      .replace(/`+/g, "")
      .replace(/\*\*/g, "")
      .replace(/\s+/g, " ")
      .trim() || t`未命名对话`
  );
}

/** Splits any injected <alex_delta>...</alex_delta> block out of user message prose. */
export function extractDeltaBlock(raw?: string): { clean: string; delta: string | null } {
  if (!raw) return { clean: "", delta: null };
  const matches: string[] = [];
  const clean = raw
    .replace(/<alex_delta>([\s\S]*?)(?:<\/alex_delta>|$)/gi, (_full, inner: string) => {
      const trimmed = (inner ?? "").trim();
      if (trimmed) matches.push(trimmed);
      return "";
    })
    .replace(/\n{3,}/g, "\n\n")
    .trim();
  return {
    clean,
    delta: matches.length > 0 ? matches.join("\n\n") : null,
  };
}

/** Compact relative timestamp suited for Codex-style quiet thread rails. */
export function formatRelativeShort(iso?: string): string {
  if (!iso) return "";
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return "";
  const diffSec = Math.max(0, Math.round((Date.now() - ts) / 1000));
  if (diffSec < 60) return t`刚刚`;
  const min = Math.floor(diffSec / 60);
  if (min < 60) return `${min}m`;
  const hr = Math.floor(min / 60);
  if (hr < 24) return `${hr}h`;
  const day = Math.floor(hr / 24);
  if (day === 1) return t`昨天`;
  if (day < 30) return `${day}d`;
  return new Date(ts).toLocaleDateString(locale, { month: "numeric", day: "numeric" });
}

export interface ThreadGroup {
  label: string;
  items: ThreadInfo[];
}

/** 今天、昨天、最近 7 天，再往前按月。传进来的要从新到旧。 */
export function groupThreadsByRecency(threads: ThreadInfo[]): ThreadGroup[] {
  const now = new Date();
  const midnight = (daysAgo: number) => new Date(now.getFullYear(), now.getMonth(), now.getDate() - daysAgo).getTime();
  const near: [number, string][] = [[midnight(0), t`今天`], [midnight(1), t`昨天`], [midnight(6), t`最近 7 天`]];
  const out: ThreadGroup[] = [];
  for (const th of threads) {
    const at = new Date(th.UpdatedAt || th.CreatedAt);
    const label =
      near.find(([from]) => at.getTime() >= from)?.[1] ??
      at.toLocaleDateString(locale, { month: "long", year: at.getFullYear() === now.getFullYear() ? undefined : "numeric" });
    if (out.at(-1)?.label === label) out.at(-1)!.items.push(th);
    else out.push({ label, items: [th] });
  }
  return out;
}

/** Only what reads as JSON is called that. "[ok] done" begins like it, too. */
export function isJson(text: string): boolean {
  if (!/^\s*[{[]/.test(text)) return false;
  try {
    JSON.parse(text);
    return true;
  } catch {
    return false;
  }
}

export function formatDurationMs(ms?: number): string {
  if (!ms || ms <= 0) return "";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(ms >= 10_000 ? 0 : 2).replace(/\.00$/, "")}s`;
  const min = Math.floor(ms / 60_000);
  const sec = Math.round((ms % 60_000) / 1000);
  return sec > 0 ? `${min}m${sec}s` : `${min}m`;
}

/**
 * What the owner was asked about these steps, and what came of it. A step was open
 * while the request stood. Of several that were the same, it is the first to end
 * once that was settled.
 */
export function withDecisions(runs: ToolRunSummary[], approvals: ApprovalInfo[]): ToolRunSummary[] {
  const steps = runs.map((r) => ({ ...r }));
  for (const a of approvals) {
    const asked = Date.parse(a.CreatedAt), settled = Date.parse(a.ResolvedAt ?? "") || Date.now();
    const ended = (r: ToolRunSummary) => Date.parse(r.completed_at ?? "") || Number.MAX_VALUE;
    const isAbout = askedAbout(a.Payload);
    const [step] = steps
      .filter((r) => (r.session_id ?? a.SessionID) === a.SessionID && isAbout(r) && Date.parse(r.started_at ?? "") <= asked && ended(r) >= settled)
      .sort((x, y) => ended(x) - ended(y));
    if (!step) continue;
    step.waited = [...(step.waited ?? []), [asked, settled]];
    if (a.Status === "pending") step.status = "asking";
    else if (a.Status === "denied") step.status = a.Resolver === "changed_mind" ? "given_up" : "denied";
    // Void is not a no: nobody answered in time, the turn ended, or the device never took the yes.
    else if (a.Status !== "approved" && step.status !== "ok") step.status = "interrupted";
  }
  return steps;
}

/** Codex names the step it asks about. Claude says the tool and what goes into it, and a step shows the start of that. */
function askedAbout(payload: string): (r: ToolRunSummary) => boolean {
  type Asked = { itemId?: string; tool?: string; args?: Record<string, unknown> } & Record<string, unknown>;
  let body: Asked;
  try {
    body = JSON.parse(payload) as Asked;
  } catch {
    return () => false;
  }
  const into = body.args ?? body;
  const target = ["command", "file_path", "path", "pattern", "query", "url"].map((k) => into[k]).find((v) => v && typeof v === "string") ?? "";
  return (r) => {
    if (body.itemId) return r.id === body.itemId;
    const [shown, cut] = (r.target ?? "").split("\n...[clipped]");
    return (!body.tool || r.tool === body.tool) && (cut === undefined ? target === shown : String(target).startsWith(shown));
  };
}

/** How long steps stood waiting for the owner. What stood at the same time counts once. */
export function computeWaitedMs(steps: ToolRunSummary[]): number {
  let total = 0, until = 0;
  for (const [from, to] of steps.flatMap((s) => s.waited ?? []).sort((a, b) => a[0] - b[0])) {
    total += Math.max(0, to - Math.max(from, until));
    until = Math.max(until, to);
  }
  return total;
}

/** How long steps took, without the time they waited for the owner. */
export function computeTurnDurationMs(steps: ToolRunSummary[]): number {
  let minStart = Number.POSITIVE_INFINITY;
  let maxEnd = 0;
  for (const s of steps) {
    if (s.started_at) {
      const t = Date.parse(s.started_at);
      if (Number.isFinite(t) && t < minStart) minStart = t;
    }
    if (s.completed_at) {
      const t = Date.parse(s.completed_at);
      if (Number.isFinite(t) && t > maxEnd) maxEnd = t;
    }
  }
  if (Number.isFinite(minStart) && maxEnd > minStart) {
    return Math.max(1, maxEnd - minStart - computeWaitedMs(steps));
  }
  return steps.reduce((sum, s) => sum + (s.duration_ms ?? 0), 0);
}

export function formatTurnDuration(ms?: number): string {
  if (!ms || ms <= 0) return "";
  if (ms < 1000) return "<1s";
  const sec = Math.round(ms / 1000);
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  const rem = sec % 60;
  return rem > 0 ? `${min}m ${rem}s` : `${min}m`;
}

export type ToolCategory =
  | "command"
  | "file"
  | "file_edit"
  | "search"
  | "knowledge"
  | "history"
  | "comms"
  | "security"
  | "mission"
  | "thinking"
  | "tool";

interface LocalToolMeta {
  displayName: string;
  category: ToolCategory;
  isInternal?: boolean;
}

const HUMAN_TOOL_MAP: Record<string, LocalToolMeta> = {
  // Internal tools (mirrors internal/protocol/tool_labels.go)
  alex_scan_repositories: { displayName: t`扫描已授权仓库`, category: "file", isInternal: true },
  alex_list_projects: { displayName: t`列出项目`, category: "file", isInternal: true },
  alex_list_repositories: { displayName: t`查看仓库清单`, category: "file", isInternal: true },
  alex_get_project_meta: { displayName: t`查看项目仓库关系`, category: "file", isInternal: true },
  alex_suggest_project_repositories: { displayName: t`识别相关仓库`, category: "file", isInternal: true },
  alex_prepare_project: { displayName: t`准备项目关联建议`, category: "file", isInternal: true },
  alex_read_file_scoped: { displayName: t`读取文件`, category: "file", isInternal: true },
  alex_write_file_scoped: { displayName: t`写入文件`, category: "file_edit", isInternal: true },
  alex_worktree_info: { displayName: t`查看工作区`, category: "file", isInternal: true },
  alex_history_recent: { displayName: t`查看近期对话`, category: "history", isInternal: true },
  alex_history_search: { displayName: t`检索对话历史`, category: "history", isInternal: true },
  alex_thread_list: { displayName: t`查看对话列表`, category: "history", isInternal: true },
  alex_thread_search: { displayName: t`检索历史消息`, category: "history", isInternal: true },
  alex_extension_list: { displayName: t`查看授权工具`, category: "tool", isInternal: true },
  alex_extension_call: { displayName: t`调用授权工具`, category: "tool", isInternal: true },
  alex_kb_search: { displayName: t`检索知识库`, category: "knowledge", isInternal: true },
  alex_kb_read: { displayName: t`读取知识文档`, category: "knowledge", isInternal: true },
  alex_kb_write: { displayName: t`写入知识库`, category: "knowledge", isInternal: true },
  alex_kb_links: { displayName: t`查看知识关联`, category: "knowledge", isInternal: true },
  alex_kb_forget: { displayName: t`遗忘知识文档`, category: "knowledge", isInternal: true },
  alex_session_send: { displayName: t`跨会话发送`, category: "comms", isInternal: true },
  alex_im_history: { displayName: t`读取飞书历史`, category: "comms", isInternal: true },
  alex_im_search: { displayName: t`搜索飞书消息`, category: "comms", isInternal: true },
  alex_secret_list: { displayName: t`查看凭据清单`, category: "security", isInternal: true },
  alex_secret_use: { displayName: t`调用受控凭据`, category: "security", isInternal: true },
  alex_approval_request: { displayName: t`发起审批请求`, category: "security", isInternal: true },
  alex_mission_status: { displayName: t`查看事项状态`, category: "mission", isInternal: true },
  alex_owner_request: { displayName: t`按你的要求登记`, category: "mission", isInternal: true },
  alex_mission_revise: { displayName: t`修订事项记录`, category: "mission", isInternal: true },
  alex_mission_instruct: { displayName: t`下发事项指令`, category: "mission", isInternal: true },
  alex_task_update: { displayName: t`更新任务进展`, category: "mission", isInternal: true },
  alex_device_list: { displayName: t`查看设备`, category: "tool", isInternal: true },
  alex_ping: { displayName: t`连通性探测`, category: "tool", isInternal: true },
  // Native CLI tools
  commandexecution: { displayName: t`运行命令`, category: "command" },
  shell: { displayName: t`运行命令`, category: "command" },
  bash: { displayName: t`运行命令`, category: "command" },
  filechange: { displayName: t`已编辑`, category: "file_edit" },
  file_change: { displayName: t`已编辑`, category: "file_edit" },
  edit: { displayName: t`已编辑`, category: "file_edit" },
  write: { displayName: t`写入文件`, category: "file_edit" },
  read: { displayName: t`读取文件`, category: "file" },
  read_file: { displayName: t`读取文件`, category: "file" },
  write_file: { displayName: t`写入文件`, category: "file_edit" },
  edit_file: { displayName: t`已编辑`, category: "file_edit" },
  search_web: { displayName: t`网络检索`, category: "search" },
  glob: { displayName: t`查找文件`, category: "file" },
  grep: { displayName: t`搜索代码`, category: "search" },
  websearch: { displayName: t`网络检索`, category: "search" },
  web_search: { displayName: t`网络检索`, category: "search" },
  webfetch: { displayName: t`打开网页`, category: "search" },
  reasoning: { displayName: t`思考过程`, category: "thinking" },
};

function stripRawToolPrefixes(raw?: string): string {
  let s = (raw ?? "").trim();
  for (const prefix of ["mcp__alex__", "alex/", "alex:", "mcp:"]) {
    if (s.toLowerCase().startsWith(prefix)) {
      s = s.slice(prefix.length);
      break;
    }
  }
  return s;
}

function hasLeakedToolPrefix(raw?: string): boolean {
  if (!raw) return false;
  const low = raw.toLowerCase();
  return low.includes("alex_") || low.startsWith("mcp") || low.includes("mcp__");
}

/** Strips any raw MCP/alex_ prefixes so users never see internal plumbing names. */
export function sanitizeDisplayText(raw?: string): string {
  if (!raw) return "";
  return raw
    .replace(/mcp__alex__([a-z0-9_]+)/gi, (_m, name: string) => {
      const hit = HUMAN_TOOL_MAP[name.toLowerCase()];
      return hit ? hit.displayName : t`内部操作`;
    })
    .replace(/\balex_([a-z0-9_]+)\b/gi, (full) => {
      const hit = HUMAN_TOOL_MAP[full.toLowerCase()];
      return hit ? hit.displayName : t`内部操作`;
    })
    .replace(/\bMCP\s*[·:：]\s*/gi, "")
    .trim();
}

export interface HumanizedTool {
  displayName: string;
  category: ToolCategory;
  isInternal: boolean;
  isCommand: boolean;
  isFileEdit: boolean;
  target: string;
  shortTarget: string;
}

/** 同意的是看过的哪一份清单。旧版本的设备只认其中被忽略的那部分。 */
export const agreesTo = (diff?: WorktreeDiffResponse) => diff?.key ?? diff?.ignored_key;

/** 副本里还有没回到你目录里的东西，放得回去的和放不回去的都算。 */
export const awaitsReturn = (diff?: WorktreeDiffResponse) => !!diff && (diff.files.length > 0 || !!diff.ahead_count || !!diff.clash?.length);

/** 文件都已经在你的目录里，副本里只剩提交。提交不带过来，所以这时没有什么会再放回去。 */
export const onlyCommits = (diff?: WorktreeDiffResponse) => !!diff?.ahead_count && diff.files.length === 0 && !diff.clash?.length;

/** 会少掉文件、换成这条对话处理好的版本、有放不了的、副本留不留得下、只剩提交，都先看过再放。 */
export const looksFirst = (diff?: WorktreeDiffResponse) => onlyCommits(diff) || !!(diff?.clash?.length || diff?.less?.length || diff?.merged?.length || diff?.ignored?.length);

export function cleanFileBasename(path?: string): string {
  if (!path) return "";
  const clean = path.replace(/\\/g, "/").trim();
  const idx = clean.lastIndexOf("/");
  if (idx >= 0 && idx < clean.length - 1) return clean.slice(idx + 1);
  return clean;
}

export function humanizeToolRun(step: ToolRunSummary): HumanizedTool {
  const strippedName = stripRawToolPrefixes(step.tool);
  const lowName = strippedName.toLowerCase();
  const meta = HUMAN_TOOL_MAP[lowName];
  const rawKind = (step.kind ?? "").toLowerCase();

  let displayName =
    step.display_name && !hasLeakedToolPrefix(step.display_name)
      ? step.display_name.trim()
      : meta?.displayName || "";

  if (!displayName) {
    if (rawKind === "command") displayName = t`运行命令`;
    else if (rawKind === "file") displayName = t`操作文件`;
    else if (rawKind === "search") displayName = t`检索`;
    else if (rawKind === "thinking") displayName = t`思考过程`;
    else if (hasLeakedToolPrefix(step.tool) || step.is_internal) displayName = t`内部操作`;
    else displayName = strippedName && !hasLeakedToolPrefix(strippedName) ? strippedName : t`执行工具`;
  }

  let category: ToolCategory = meta?.category ?? "tool";
  if (rawKind === "command" || category === "command") {
    category = "command";
  } else if (category === "file_edit") {
    // The Hub names the tool, the conversation reads better with what was done.
    displayName = meta!.displayName;
  } else if (rawKind === "file") {
    category = "file";
  } else if (rawKind === "search") {
    category = category === "knowledge" || category === "history" || category === "comms" ? category : "search";
  } else if (rawKind === "thinking") {
    category = "thinking";
  }

  const rawTarget = step.path || step.target || "";
  const cleanedTarget = hasLeakedToolPrefix(rawTarget)
    ? sanitizeDisplayText(rawTarget)
    : rawTarget.trim();

  // Avoid echoing the exact tool name as target
  const target =
    cleanedTarget && cleanedTarget.toLowerCase() !== (step.tool ?? "").toLowerCase()
      ? cleanedTarget
      : "";

  const isFileEdit = category === "file_edit";
  const isCommand = category === "command";
  const isInternal = Boolean(step.is_internal || meta?.isInternal || hasLeakedToolPrefix(step.tool));
  const shortTarget = isFileEdit ? cleanFileBasename(target) : target;

  return {
    displayName,
    category,
    isInternal,
    isCommand,
    isFileEdit,
    target,
    shortTarget,
  };
}

/** Unwraps MCP JSON envelopes like {"content":[{"type":"text","text":"..."}]} into readable text. */
export function unwrapToolOutput(raw?: string): string {
  if (!raw) return "";
  const trimmed = raw.trim();
  if (!trimmed) return "";

  const tryParse = (s: string): unknown => {
    if (!(s.startsWith("{") || s.startsWith("["))) return undefined;
    try {
      return JSON.parse(s) as unknown;
    } catch {
      return undefined;
    }
  };

  const parsed = tryParse(trimmed);
  if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
    const obj = parsed as Record<string, unknown>;
    if (Array.isArray(obj.content)) {
      const texts: string[] = [];
      for (const item of obj.content) {
        if (item && typeof item === "object") {
          const entry = item as Record<string, unknown>;
          if (typeof entry.text === "string" && entry.text.trim()) {
            texts.push(entry.text);
          } else if (typeof entry.data === "string" && entry.data.trim()) {
            texts.push(entry.data);
          }
        } else if (typeof item === "string" && item.trim()) {
          texts.push(item);
        }
      }
      if (texts.length > 0) {
        const joined = texts.join("\n").trim();
        // Handle double-wrapped JSON text string cleanly if it's itself an envelope
        const inner = tryParse(joined);
        if (inner && typeof inner === "object" && !Array.isArray(inner) && Array.isArray((inner as Record<string, unknown>).content)) {
          return unwrapToolOutput(joined);
        }
        return joined;
      }
    }
    if (typeof obj.output === "string" && obj.output.trim()) return obj.output.trim();
    if (typeof obj.result === "string" && obj.result.trim()) return obj.result.trim();
    if (typeof obj.text === "string" && obj.text.trim()) return obj.text.trim();
    return JSON.stringify(obj, null, 2);
  }

  return trimmed;
}

export function extractCommandText(step: ToolRunSummary): string {
  const input = (step.input_preview ?? "").trim();
  if (input) {
    if (input.startsWith("{")) {
      try {
        const obj = JSON.parse(input) as Record<string, unknown>;
        if (typeof obj.command === "string") return obj.command;
        if (typeof obj.cmd === "string") return obj.cmd;
        if (Array.isArray(obj.command)) return obj.command.map(String).join(" ");
      } catch {
        // fall through
      }
    }
    return input.replace(/^\$\s*/, "");
  }
  return (step.target || step.summary || "").replace(/^\$\s*/, "").trim();
}

export function extractOutputText(step: ToolRunSummary): string {
  const raw = step.output || step.output_preview || "";
  return unwrapToolOutput(raw);
}

/** Extracts lightweight +add -del counts from a summary or patch preview string when present. */
export function parseDiffStats(text?: string): { added: number; removed: number } | null {
  if (!text) return null;
  const plusMatch = text.match(/(?:^|\s)\+(\d+)(?:\s|$|[,;])/);
  const minusMatch = text.match(/(?:^|\s)-(\d+)(?:\s|$|[,;])/);
  if (plusMatch || minusMatch) {
    return {
      added: plusMatch ? Number(plusMatch[1]) : 0,
      removed: minusMatch ? Number(minusMatch[1]) : 0,
    };
  }
  return null;
}

/** Generates a natural Codex-style Chinese group summary like "编辑了文件运行了命令". */
export function summarizeTurnActions(steps: ToolRunSummary[]): string {
  if (steps.length === 0) return "";
  let hasEdit = false;
  let hasCmd = false;
  let hasRead = false;
  let hasSearch = false;
  let hasOther = false;

  for (const s of steps) {
    const h = humanizeToolRun(s);
    if (h.isFileEdit) hasEdit = true;
    else if (h.isCommand) hasCmd = true;
    else if (h.category === "file") hasRead = true;
    else if (h.category === "search" || h.category === "knowledge" || h.category === "history") hasSearch = true;
    else hasOther = true;
  }

  const phrases: string[] = [];
  if (hasEdit) phrases.push(t`编辑了文件`);
  if (hasCmd) phrases.push(t`运行了命令`);
  if (!hasEdit && hasRead) phrases.push(t`读取了文件`);
  if (hasSearch && phrases.length < 2) phrases.push(t`检索了上下文`);
  if (phrases.length === 0 && hasOther) phrases.push(t`执行了 ${steps.length} 次操作`);
  return phrases.join("");
}

/** Legacy helper kept humanized (never leaks MCP or alex_ prefixes). */
export function toolVerbLabel(kind?: string, name?: string): string {
  return humanizeToolRun({ kind, tool: name }).displayName;
}

export function statusLabelZh(status?: string): string {
  switch (status) {
    case "running":
      return t`运行中`;
    case "waiting_approval":
      return t`待审批`;
    case "completed":
      return t`已完成`;
    case "failed":
      return t`没做完`;
    case "interrupted":
      return t`已停止`;
    case "outcome_unknown":
      return t`已中断`;
    case "detached_external":
      return t`终端接管`;
    case "paused_quota":
      return t`限流暂停`;
    default:
      return status || t`空闲`;
  }
}

export function harnessShortFromSender(senderId = "", fallback = ""): string {
  const s = senderId.toLowerCase();
  if (s.includes("codex") || s.includes("openai")) return "codex";
  if (s.includes("claude") || s === "cc") return "cc";
  if (s.includes("agy") || s.includes("antigravity")) return "agy";
  if (s.includes("gemini")) return "gemini";
  return s === "pi" || s === "fake" ? s : fallback;
}

/**
 * A turn that ends without a reply (an error or an interruption) leaves its
 * tool runs unattached. Place each one before the first message that came
 * after it, so the feed stays in time order. Runs newer than every message
 * belong to the current turn at the tail. Hub writes both timestamps.
 * With older messages left out, runs before the first one here belong to those.
 */
export function placeLooseRuns<T extends { started_at?: string }>(
  runs: T[],
  messages: { ID: string; CreatedAt: string }[],
  older = false,
): { before: Map<string, T[]>; tail: T[] } {
  const times = messages.map((m) => Date.parse(m.CreatedAt));
  const before = new Map<string, T[]>();
  const tail: T[] = [];
  for (const run of runs) {
    const t = Date.parse(run.started_at ?? "");
    const i = Number.isNaN(t) ? -1 : times.findIndex((at) => at > t);
    if (i < 0) {
      tail.push(run);
      continue;
    }
    if (i === 0 && older) continue;
    const id = messages[i].ID;
    before.set(id, [...(before.get(id) ?? []), run]);
  }
  return { before, tail };
}
