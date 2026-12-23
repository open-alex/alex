import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import type { ApprovalInfo } from "@/api/client";
import { stripAlexDelta } from "@/components/brand/ProductLogo";
import { waitTime } from "@/lib/workStatus";

export interface PresentedApproval {
  kindLabel: string;
  title: string;
  command?: string;
  target?: string;
  cwd?: string;
  detail?: string;
  nodeLabel?: string;
  threadTitle?: string;
  rawJson: string;
}

const APPROVAL_KIND_LABELS: Record<string, string> = {
  tool_perm: t`工具权限`,
  plan_confirm: t`方案确认`,
  secret_access: t`密钥访问`,
  rsi_proposal: t`巡检提案`,
};

const MCP_TOOL_LABELS: Record<string, string> = {
  alex_write_file_scoped: t`写入文件`,
  alex_read_file_scoped: t`读取文件`,
  alex_search_knowledge: t`检索知识库`,
  alex_write_knowledge: t`写入知识库`,
  alex_send_to_session: t`跨会话发送`,
  alex_ask_approval: t`人工审批`,
  alex_manage_mission: t`更新事项`,
  write: t`写入文件`,
  edit: t`编辑文件`,
  webfetch: t`打开网页`,
  websearch: t`网络检索`,
};

function cleanThreadTitle(raw?: string): string | undefined {
  if (!raw) return undefined;
  const cleaned = stripAlexDelta(raw).replace(/`+/g, "").trim();
  return cleaned || undefined;
}

function humanizeMcpTool(name: string): string {
  const lower = name.trim().toLowerCase();
  const bare = lower.replace(/^mcp__[^_]+__/, "");
  if (MCP_TOOL_LABELS[bare]) return MCP_TOOL_LABELS[bare];
  if (MCP_TOOL_LABELS[lower]) return MCP_TOOL_LABELS[lower];
  return name
    .trim()
    .replace(/^mcp__[^_]+__/i, "")
    .replace(/^alex_/i, "")
    .replace(/_/g, " ")
    .trim() || t`工具调用`;
}

/** Strips outer shell wrapper such as `/bin/zsh -lc '...'` while keeping inner quotes intact. */
export function cleanShellCommand(raw: string): string {
  const s = raw.trim();
  const m = s.match(/^(?:\/bin\/(?:zsh|bash|sh)|zsh|bash|sh)\s+-[a-z]*c\s+([\s\S]+)$/);
  if (!m) return s;
  const inner = m[1].trim();
  if (
    inner.length >= 2 &&
    ((inner.startsWith("'") && inner.endsWith("'")) ||
      (inner.startsWith('"') && inner.endsWith('"')))
  ) {
    return inner.slice(1, -1).trim();
  }
  return inner;
}

function truncateLine(s: string, max = 120): string {
  const oneLine = s.replace(/[\r\n\s]+/g, " ").trim();
  if (oneLine.length <= max) return oneLine;
  return `${oneLine.slice(0, max - 1)}…`;
}

function formatRawPayload(raw: string): string {
  if (!raw) return "";
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}

function pickString(obj: Record<string, unknown>, key: string): string | undefined {
  const v = obj[key];
  return typeof v === "string" && v.trim() ? v.trim() : undefined;
}

function extractCommandFromObj(obj: Record<string, unknown>): string | undefined {
  const actions = obj.commandActions;
  if (Array.isArray(actions)) {
    for (const act of actions) {
      if (act && typeof act === "object") {
        const cmd = pickString(act as Record<string, unknown>, "command");
        if (cmd) return cleanShellCommand(cmd);
      }
    }
  }
  const direct = pickString(obj, "command");
  if (direct) return cleanShellCommand(direct);

  const amend = obj.proposedExecpolicyAmendment;
  if (Array.isArray(amend) && amend.every((x) => typeof x === "string")) {
    const joined = (amend as string[]).join(" ").trim();
    if (joined) return cleanShellCommand(joined);
  }
  return undefined;
}

export function presentApproval(
  approval: ApprovalInfo,
  opts?: { nodeName?: string; threadTitle?: string },
): PresentedApproval {
  const raw = approval.Payload ?? "";
  const rawJson = formatRawPayload(raw);
  const nodeLabel = opts?.nodeName?.trim() || approval.NodeID || undefined;
  const threadTitle = cleanThreadTitle(opts?.threadTitle);
  const fallbackKind = APPROVAL_KIND_LABELS[approval.Kind] ?? t`敏感操作`;

  let parsed: Record<string, unknown> | null = null;
  if (raw.trim().startsWith("{")) {
    try {
      const val = JSON.parse(raw);
      if (val && typeof val === "object" && !Array.isArray(val)) {
        parsed = val as Record<string, unknown>;
      }
    } catch {
      parsed = null;
    }
  }

  if (parsed) {
    // 1. Codex / shell command approval shape
    const isCommand =
      parsed.kind === "command" ||
      typeof parsed.command === "string" ||
      Array.isArray(parsed.commandActions) ||
      Array.isArray(parsed.proposedExecpolicyAmendment);
    if (isCommand) {
      const command = extractCommandFromObj(parsed);
      const reason = pickString(parsed, "reason");
      const cwd = pickString(parsed, "cwd");
      return {
        kindLabel: t`命令执行`,
        title: reason || (command ? t`请求执行终端命令` : t`请求执行命令`),
        command,
        cwd,
        nodeLabel,
        threadTitle,
        rawJson,
      };
    }

    // 2. MCP scoped tool approval shape ({ tool, args })
    const toolName = pickString(parsed, "tool");
    if (toolName) {
      const toolLabel = humanizeMcpTool(toolName);
      const args =
        parsed.args && typeof parsed.args === "object" && !Array.isArray(parsed.args)
          ? (parsed.args as Record<string, unknown>)
          : undefined;
      const target = args
        ? pickString(args, "path") ||
          pickString(args, "file_path") ||
          pickString(args, "target") ||
          pickString(args, "command") ||
          pickString(args, "url") ||
          pickString(args, "query")
        : undefined;
      const contentLen =
        args && typeof args.content === "string" ? args.content.length : undefined;
      return {
        kindLabel: t`工具权限`,
        title: target ? t`请求${toolLabel}：${truncateLine(target, 96)}` : t`请求${toolLabel}`,
        target,
        detail: contentLen !== undefined ? t`写入内容约 ${contentLen} 字符` : undefined,
        nodeLabel,
        threadTitle,
        rawJson,
      };
    }

    // 3. RSI proposal shape
    const rsiTitle = pickString(parsed, "title");
    const rsiRec = pickString(parsed, "recommendation");
    if (approval.Kind === "rsi_proposal" || (rsiTitle && rsiRec)) {
      return {
        kindLabel: t`巡检提案`,
        title: rsiTitle || t`待审批巡检提案`,
        detail: rsiRec,
        nodeLabel,
        threadTitle,
        rawJson,
      };
    }

    // 4. Generic structured payload
    const genericTitle =
      pickString(parsed, "summary") ||
      pickString(parsed, "reason") ||
      pickString(parsed, "title") ||
      pickString(parsed, "message");
    const genericTarget =
      pickString(parsed, "path") || pickString(parsed, "target") || pickString(parsed, "url");
    return {
      kindLabel: fallbackKind,
      title: genericTitle ? truncateLine(genericTitle, 120) : fallbackKind,
      target: genericTarget,
      cwd: pickString(parsed, "cwd"),
      nodeLabel,
      threadTitle,
      rawJson,
    };
  }

  // Plain-text payload fallback
  const lines = raw
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter(Boolean);
  const title = lines.length > 0 ? truncateLine(lines[0], 120) : fallbackKind;
  const detail = lines.length > 1 ? lines.slice(1).join(" ") : undefined;
  return {
    kindLabel: fallbackKind,
    title,
    detail,
    nodeLabel,
    threadTitle,
    rawJson,
  };
}

/** 到几点作废，以及它挡着几件事。 */
export function approvalDeadline(a: ApprovalInfo): string {
  const at = new Date(a.ExpiresAt);
  const sameDay = (offset: number) => at.toDateString() === new Date(Date.now() + offset).toDateString();
  const day = sameDay(0) ? t`今天` : sameDay(86_400_000) ? t`明天` : "";
  const time = at.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" });
  const deadline = t`有效到${day ? `${day} ${time}` : ` ${waitTime(a.ExpiresAt)}`}`;
  return a.Behind ? t`${deadline} · 同一目录还有 ${a.Behind} 件任务在等它` : deadline;
}
