import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Database,
  FilePenLine,
  FileText,
  History,
  MessageSquare,
  Search,
  Shield,
  Sparkles,
  Target,
  Terminal,
  Wrench,
  X,
} from "lucide-react";
import { useState, type ReactNode } from "react";
import type { ToolRunSummary } from "@/api/client";
import { Spinner } from "@/components/affect/spinner-clean";
import {
  cleanFileBasename,
  computeTurnDurationMs,
  computeWaitedMs,
  extractCommandText,
  extractOutputText,
  formatDurationMs,
  formatTurnDuration,
  humanizeToolRun,
  isJson,
  parseDiffStats,
  sanitizeDisplayText,
  type ToolCategory,
} from "./chatUtils";
import { FileTypeIcon, isLikelyFilePath } from "./FileTypeIcon";
import { MarkdownMessage, WrappableCodeBlock } from "./MarkdownMessage";

export function isFailedStatus(status?: string): boolean {
  const s = (status ?? "").toLowerCase();
  return s === "fail" || s === "failed" || s === "error";
}

/** Not run, because the owner said no. */
export function isDeniedStatus(status?: string): boolean {
  return (status ?? "").toLowerCase() === "denied" || isGivenUp(status);
}

/** Not run, because a rule does not allow it. The owner was not asked. */
export function isRefusedStatus(status?: string): boolean {
  return (status ?? "").toLowerCase() === "refused";
}

/** Not run yet: it waits for a yes or a no. */
export function isAskingStatus(status?: string): boolean {
  return status === "asking";
}

/** The program's own check did not let it through. */
export function isBlockedStatus(status?: string): boolean {
  return (status ?? "").toLowerCase() === "blocked";
}

/** 等批准时本人改了主意，这一步就没有做：不是拒绝，按钮没有按过。 */
export function isGivenUp(status?: string): boolean {
  return status === "given_up";
}

export function isRunningStatus(status?: string): boolean {
  const s = (status ?? "").toLowerCase();
  return s === "running" || s === "pending" || s === "started";
}

export function isInterruptedStatus(status?: string): boolean {
  const s = (status ?? "").toLowerCase();
  return (
    s === "interrupted" ||
    s === "aborted" ||
    s === "cancelled" ||
    s === "canceled" ||
    s === "outcome_unknown"
  );
}

/** A step that was cut off. One whose outcome nobody knows may well have been carried out, so that is said. */
export function cutOffLabel(status?: string): string {
  return status === "outcome_unknown" ? t`结果不明` : t`已中断`;
}

function categoryIcon(category: ToolCategory) {
  switch (category) {
    case "command":
      return Terminal;
    case "file_edit":
      return FilePenLine;
    case "file":
      return FileText;
    case "search":
      return Search;
    case "knowledge":
      return Database;
    case "history":
      return History;
    case "comms":
      return MessageSquare;
    case "security":
      return Shield;
    case "mission":
      return Target;
    case "thinking":
      return Sparkles;
    default:
      return Wrench;
  }
}

/** Codex Shell execution card (follows light/dark theme tokens). */
export function ShellCard({
  command,
  output,
  durationMs,
  status,
  sessionActive = true,
}: {
  command: string;
  output?: string;
  durationMs?: number;
  status?: string;
  sessionActive?: boolean;
}) {
  const [copied, setCopied] = useState(false);
  const failed = isFailedStatus(status);
  const unasked = isAskingStatus(status) ? t`等你批准` : isGivenUp(status) ? t`你改了主意，没有执行` : isDeniedStatus(status) ? t`你没批准，没有执行` : "";
  const running = sessionActive && isRunningStatus(status);
  const interrupted = isInterruptedStatus(status) || (!sessionActive && isRunningStatus(status));
  const dur = formatDurationMs(durationMs);

  const handleCopy = () => {
    const text = [command ? `$ ${command}` : "", output ?? ""].filter(Boolean).join("\n");
    void navigator.clipboard?.writeText(text).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1400);
    });
  };

  return (
    <div className="alex-shell-card" data-shell-card>
      <div className="alex-shell-head">
        <span className="font-medium text-[var(--shell-ink)]">Shell</span>
        <div className="flex items-center gap-2">
          {dur && <span className="tabular-nums">{dur}</span>}
          <button
            type="button"
            onClick={handleCopy}
            aria-label={t`复制命令与输出`}
            className="inline-flex size-5 items-center justify-center rounded text-[var(--shell-muted)] transition-colors hover:bg-[var(--shell-hover)] hover:text-[var(--shell-ink)]"
          >
            {copied ? (
              <Check className="size-3 text-[var(--shell-ok)]" strokeWidth={1.75} />
            ) : (
              <Copy className="size-3" strokeWidth={1.75} />
            )}
          </button>
        </div>
      </div>

      <div className="alex-shell-body">
        {command && (
          <div className="font-medium text-[var(--shell-ink)]">
            <span className="mr-1.5 select-none text-[var(--shell-muted)]">$</span>
            <span>{command}</span>
          </div>
        )}
        {output ? (
          <div className={`${command ? "mt-2" : ""} text-[var(--shell-output)]`}>{output}</div>
        ) : running ? (
          <div className="mt-2 text-[var(--shell-muted)]">{t`正在等待输出…`}</div>
        ) : interrupted ? (
          <div className="mt-2 text-[var(--shell-muted)]">{t`执行已中断，未收到完整输出`}</div>
        ) : null}
      </div>

      <div className="alex-shell-foot">
        {unasked ? (
          <span className="text-[var(--shell-muted)]">{unasked}</span>
        ) : running ? (
          <span className="inline-flex items-center gap-1.5 text-[var(--shell-muted)]">
            <Spinner size={10} />{t`运行中`}</span>
        ) : interrupted ? (
          <span className="inline-flex items-center gap-1 text-[var(--shell-muted)]">{cutOffLabel(status)}</span>
        ) : failed ? (
          <span className="inline-flex items-center gap-1 text-[var(--shell-muted)]">
            <X className="size-3" strokeWidth={1.75} />{t`退出码非 0`}</span>
        ) : (
          <span className="inline-flex items-center gap-1 text-[var(--shell-muted)]">
            <Check className="size-3" strokeWidth={1.75} />{t`成功`}</span>
        )}
      </div>
    </div>
  );
}

function formatExpandedToolBody(step: ToolRunSummary): { code: string; lang: string } | null {
  const code = extractOutputText(step).trim() || (step.input_preview ?? "").trim();
  return code ? { code, lang: isJson(code) ? "json" : "text" } : null;
}

export function StepTimelineList({
  steps,
  defaultOpenIds,
  defaultExpandFirstCommand = false,
  sessionActive = true,
  onOpenDiff,
}: {
  steps: ToolRunSummary[];
  defaultOpenIds?: string[];
  defaultExpandFirstCommand?: boolean;
  sessionActive?: boolean;
  onOpenDiff?: (path?: string) => void;
}) {
  const [openMap, setOpenMap] = useState<Record<string, boolean>>(() => {
    const init: Record<string, boolean> = {};
    for (const id of defaultOpenIds ?? []) init[id] = true;
    if (defaultExpandFirstCommand) {
      const failedCmd = steps.find(
        (s) => humanizeToolRun(s).isCommand && isFailedStatus(s.status),
      );
      const firstCmd = failedCmd ?? steps.find((s) => humanizeToolRun(s).isCommand);
      if (firstCmd) {
        const idx = steps.indexOf(firstCmd);
        init[firstCmd.id ?? `step-${idx}`] = true;
      }
    }
    return init;
  });

  if (steps.length === 0) {
    return <div className="text-[12px] text-[var(--ink-3)]">{t`暂无工具执行记录。`}</div>;
  }

  return (
    <div className="flex flex-col gap-1">
      {steps.map((step, idx) => {
        const key = step.id ?? `step-${idx}`;
        const info = humanizeToolRun(step);
        const blocked = isBlockedStatus(step.status);
        const failed = isFailedStatus(step.status);
        const denied = isDeniedStatus(step.status);
        const asking = isAskingStatus(step.status);
        const running = sessionActive && isRunningStatus(step.status);
        const interrupted =
          isInterruptedStatus(step.status) || (!sessionActive && isRunningStatus(step.status));
        const dur = formatDurationMs(step.duration_ms);
        const open = openMap[key] ?? false;

        if (info.category === "thinking") {
          const text = sanitizeDisplayText(
            extractOutputText(step) || step.summary || step.input_preview || info.target,
          );
          if (!text) return null;
          return (
            <div
              key={key}
              data-trace-thinking
              className={`py-1 text-[13px] leading-relaxed whitespace-pre-wrap break-words text-[var(--ink-2)] ${
                running ? "max-h-[240px] overflow-y-auto" : ""
              }`}
            >
              {text}
            </div>
          );
        }

        if (info.isCommand) {
          const cmd = extractCommandText(step) || info.target;
          const out = extractOutputText(step);
          const hasDetails = Boolean(cmd || out);
          const headline = blocked
            ? t`没有执行 ${cmd || t`命令`}`
            : isGivenUp(step.status)
              ? t`你改了主意，没有执行 ${cmd || t`命令`}`
              : denied
                ? t`你没批准 ${cmd || t`命令`}`
                : asking
                  ? t`等你批准 ${cmd || t`命令`}`
                  : interrupted
                    ? `${cutOffLabel(step.status)} ${cmd || t`命令`}`
                    : running
                      ? t`正在运行 ${cmd || t`命令`}`
                      : t`已运行 ${cmd || t`命令`}`;

          return (
            <div key={key} className="flex min-w-0 flex-col gap-1.5">
              <button
                type="button"
                disabled={!hasDetails}
                data-trace-cmd
                aria-expanded={open}
                data-trace-status={blocked ? "blocked" : denied ? "denied" : asking ? "asking" : failed ? "failed" : interrupted ? "interrupted" : running ? "running" : "ok"}
                onClick={() => setOpenMap((prev) => ({ ...prev, [key]: !open }))}
                className={`group -ml-1.5 inline-flex max-w-full self-start items-center gap-1.5 rounded-[7px] px-1.5 py-1 text-left text-[12.5px] text-[var(--ink-3)] transition-colors ${
                  hasDetails ? "hover:bg-[var(--fill)] hover:text-[var(--ink-2)]" : "cursor-default"
                }`}
              >
                <span className="inline-flex size-4 shrink-0 items-center justify-center">
                  <Terminal
                    className={`size-3.5 ${running ? "animate-pulse text-[var(--ink-2)]" : "text-[var(--ink-3)]"}`}
                    strokeWidth={1.75}
                  />
                </span>
                <span className="min-w-0 truncate font-mono text-[12px]">{headline}</span>
                {failed && <span className="shrink-0 text-[11px] opacity-75">{t`退出码非 0`}</span>}
                {dur && (
                  <span className="shrink-0 font-mono text-[11px] tabular-nums opacity-65">
                    {dur}
                  </span>
                )}
                {hasDetails &&
                  (open ? (
                    <ChevronDown className="size-3.5 shrink-0 opacity-60 transition-opacity group-hover:opacity-100" strokeWidth={1.75} />
                  ) : (
                    <ChevronRight className="size-3.5 shrink-0 opacity-55 transition-opacity group-hover:opacity-100" strokeWidth={1.75} />
                  ))}
              </button>

              {open && hasDetails && (
                <div
                  data-trace-branch="l2"
                  className="ml-[7px] min-w-0 border-l border-[var(--border)] pl-3 sm:pl-4"
                >
                  <ShellCard command={cmd} output={out} durationMs={step.duration_ms} status={step.status} sessionActive={sessionActive} />
                </div>
              )}
            </div>
          );
        }

        if (info.isFileEdit && info.target) {
          const stats = parseDiffStats(step.summary || step.output_preview);
          const body = formatExpandedToolBody(step);
          const clickableDiff = Boolean(onOpenDiff);

          const hasAction = clickableDiff || Boolean(body);
          return (
            <div key={key} className="flex min-w-0 flex-col gap-1">
              <button
                type="button"
                data-trace-edit
                onClick={() => {
                  if (clickableDiff) {
                    onOpenDiff?.(info.target);
                  } else if (body) {
                    setOpenMap((prev) => ({ ...prev, [key]: !open }));
                  }
                }}
                className={`group -ml-1.5 inline-flex max-w-full self-start items-center gap-1.5 rounded-[7px] px-1.5 py-1 text-left text-[12.5px] text-[var(--ink-3)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink-2)] ${
                  running ? "animate-pulse" : ""
                }`}
                title={clickableDiff ? t`${info.target}（点击查看 Diff）` : info.target}
              >
                <span className="shrink-0">{info.displayName}</span>
                <FileTypeIcon path={info.target} size={14} className="shrink-0" />
                <span
                  className={`min-w-0 truncate font-mono text-[12px] text-[var(--ink-3)] transition-colors group-hover:text-[var(--ink-2)] ${
                    clickableDiff ? "border-b border-dotted border-[var(--border-strong)]" : ""
                  }`}
                >
                  {info.shortTarget || info.target}
                </span>
                {stats && (
                  <span className="flex shrink-0 items-center gap-1 font-mono text-[11px] tabular-nums opacity-75">
                    <span>+{stats.added}</span>
                    <span>-{stats.removed}</span>
                  </span>
                )}
                {interrupted && (
                  <span className="shrink-0 text-[11px] opacity-75">{cutOffLabel(step.status)}</span>
                )}
                {blocked && (
                  <span className="shrink-0 text-[11px] opacity-75">{t`被拦下`}</span>
                )}
                {!interrupted && failed && (
                  <span className="shrink-0 text-[11px] opacity-75">{t`未通过`}</span>
                )}
                {(denied || asking) && (
                  <span className="shrink-0 text-[11px] opacity-75">{isGivenUp(step.status) ? t`你改了主意` : denied ? t`你没批准` : t`等你批准`}</span>
                )}
                {dur && (
                  <span className="shrink-0 font-mono text-[11px] tabular-nums opacity-65">
                    {dur}
                  </span>
                )}
                {hasAction &&
                  (!clickableDiff && open ? (
                    <ChevronDown className="size-3.5 shrink-0 opacity-60 transition-opacity group-hover:opacity-100" strokeWidth={1.75} />
                  ) : (
                    <ChevronRight className="size-3.5 shrink-0 opacity-55 transition-opacity group-hover:opacity-100" strokeWidth={1.75} />
                  ))}
              </button>
              {!clickableDiff && body && open && (
                <div
                  data-trace-branch="l2"
                  className="mb-1 ml-[7px] min-w-0 border-l border-[var(--border)] pl-3 sm:pl-4"
                >
                  <WrappableCodeBlock
                    code={body.code}
                    language={body.lang}
                    filename={info.shortTarget || info.displayName}
                    maxHeight={220}
                    defaultWrap
                  />
                </div>
              )}
            </div>
          );
        }

        const Icon = categoryIcon(info.category);
        const body = formatExpandedToolBody(step);
        const cleanSummary = step.summary ? sanitizeDisplayText(step.summary) : "";
        const targetLabel = info.target || cleanSummary;
        const showFileIcon = info.category === "file" || isLikelyFilePath(targetLabel);
        const displayTarget = showFileIcon ? cleanFileBasename(targetLabel) || targetLabel : targetLabel;

        return (
          <div key={key} className="flex min-w-0 flex-col gap-1">
            <button
              type="button"
              disabled={!body}
              data-trace-tool
              aria-expanded={open}
              title={showFileIcon && targetLabel !== displayTarget ? targetLabel : undefined}
              onClick={() => setOpenMap((prev) => ({ ...prev, [key]: !open }))}
              className={`group -ml-1.5 inline-flex max-w-full self-start items-center gap-1.5 rounded-[7px] px-1.5 py-1 text-left text-[12.5px] text-[var(--ink-3)] transition-colors ${
                body ? "hover:bg-[var(--fill)] hover:text-[var(--ink-2)]" : "cursor-default"
              } ${open ? "bg-[var(--fill)] text-[var(--ink-2)]" : ""} ${running ? "animate-pulse" : ""}`}
            >
              {showFileIcon ? (
                <>
                  <span className="shrink-0">{info.displayName}</span>
                  <FileTypeIcon path={targetLabel} size={14} className="shrink-0" />
                </>
              ) : (
                <>
                  <span className="inline-flex size-4 shrink-0 items-center justify-center">
                    <Icon
                      className={`size-3.5 ${running ? "text-[var(--ink-2)]" : "text-[var(--ink-3)]"}`}
                      strokeWidth={1.75}
                    />
                  </span>
                  <span className="shrink-0">{info.displayName}</span>
                </>
              )}

              {displayTarget && (
                <span className="min-w-0 truncate font-mono text-[12px] text-[var(--ink-3)] group-hover:text-[var(--ink-2)]">
                  {displayTarget}
                </span>
              )}

              {interrupted && (
                <span className="shrink-0 text-[11px] opacity-75">{cutOffLabel(step.status)}</span>
              )}
              {blocked && (
                <span className="shrink-0 text-[11px] opacity-75">{t`被拦下`}</span>
              )}
              {!interrupted && failed && (
                <span className="shrink-0 text-[11px] opacity-75">{t`未通过`}</span>
              )}
              {(denied || asking) && (
                <span className="shrink-0 text-[11px] opacity-75">{isGivenUp(step.status) ? t`你改了主意` : denied ? t`你没批准` : t`等你批准`}</span>
              )}
              {isRefusedStatus(step.status) && (
                <span className="shrink-0 text-[11px] opacity-75">{t`不允许`}</span>
              )}
              {dur && (
                <span className="shrink-0 font-mono text-[11px] tabular-nums opacity-65">
                  {dur}
                </span>
              )}
              {body &&
                (open ? (
                  <ChevronDown className="size-3.5 shrink-0 opacity-60 transition-opacity group-hover:opacity-100" strokeWidth={1.75} />
                ) : (
                  <ChevronRight className="size-3.5 shrink-0 opacity-55 transition-opacity group-hover:opacity-100" strokeWidth={1.75} />
                ))}
            </button>

            {body && open && (
              <div
                data-trace-branch="l2"
                className="mb-1 ml-[7px] min-w-0 border-l border-[var(--border)] pl-3 sm:pl-4"
              >
                <WrappableCodeBlock
                  code={body.code}
                  language={body.lang}
                  filename={info.displayName}
                  maxHeight={220}
                  defaultWrap
                />
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
}

type Group = { id: string; text: string; steps: ToolRunSummary[] };

// Group only adjacent calls. Empty provider reasoning markers are neither
// commands nor user-visible text and must not split a group.
function consecutiveCalls(steps: ToolRunSummary[]) {
  const groups: Group[] = [];
  for (const step of steps) {
    if (step.kind === "thinking") continue;
    const text = step.progress_before?.trim() ?? "";
    if (text || groups.length === 0) {
      groups.push({ id: step.id ?? String(groups.length), text, steps: [] });
    }
    groups[groups.length - 1].steps.push(step);
  }
  return groups;
}

interface TurnProps {
  steps: ToolRunSummary[];
  answer?: string;
  active?: boolean;
  /** Why an active turn is not going on, or not known to. */
  held?: string;
  /** It goes on once the owner has decided. */
  asking?: boolean;
  /** The turn goes on further down, where it says how it stands. */
  earlier?: boolean;
  expanded: Record<string, boolean>;
  onToggle: (id: string) => void;
  onOpenDiff?: (path?: string) => void;
}

function ActionGroup({ group, active, held, expanded, onToggle, onOpenDiff }: Omit<TurnProps, "steps"> & { group: Group }) {
  const { id, text, steps } = group;
  const open = expanded[id] ?? false;
  const running = active && !held && steps.some((s) => isRunningStatus(s.status));
  const commands = steps.every((s) => humanizeToolRun(s).isCommand);
  // A command that ends in something other than 0 mostly just had nothing to
  // find or something to tell apart. It says so where it is unfolded.
  const failed = commands ? 0 : steps.filter((s) => isFailedStatus(s.status)).length;
  const blocked = steps.filter((s) => isBlockedStatus(s.status));
  const changed = steps.filter((s) => isGivenUp(s.status)).length;
  const denied = steps.filter((s) => isDeniedStatus(s.status)).length - changed;
  const refused = steps.filter((s) => isRefusedStatus(s.status)).length;
  const asking = steps.some((s) => isAskingStatus(s.status));
  const done = steps.filter((s) => !isBlockedStatus(s.status) && !isDeniedStatus(s.status) && !isRefusedStatus(s.status) && !isAskingStatus(s.status)).length;
  const incomplete = steps.some(s => isInterruptedStatus(s.status) || (!active && isRunningStatus(s.status)));
  const Icon = commands ? Terminal : Wrench;
  const duration = done > 0 && formatTurnDuration(computeTurnDurationMs(steps));
  const waited = computeWaitedMs(steps);
  return (
    <>
      {text && <div className="min-w-0" data-turn-progress><MarkdownMessage content={text} /></div>}
      <div className="flex min-w-0 flex-col gap-1.5" data-trace-disclosure>
        <button
          type="button"
          aria-expanded={open}
          onClick={() => onToggle(id)}
          className="group/trace -ml-1.5 inline-flex min-h-7 max-w-full flex-wrap items-center gap-x-2 self-start rounded-md px-1.5 text-left text-[13px] text-[var(--ink-3)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink-2)]"
        >
          {running ? <Spinner size={14} /> : <Icon className="size-3.5 shrink-0" strokeWidth={1.75} />}
          <span className="tabular-nums">{running ? t`正在执行` : done ? t`执行了` : ""} {done || steps.length} {commands ? t`条命令` : t`次操作`}</span>
          {!!failed && <span>{t`${failed} 次失败`}</span>}
          {!!blocked.length && <span className="text-[var(--attention-fg)]">{t`${blocked.length} 次被拦下`}</span>}
          {!!denied && <span>{done ? t`${denied} 次你没批准` : t`你没批准`}</span>}
          {!!changed && <span>{done || denied ? t`${changed} 次你改了主意` : t`你改了主意`}</span>}
          {!!refused && <span>{done ? t`${refused} 次不允许` : t`不允许`}</span>}
          {asking && <span className="text-[var(--attention-fg)]">{t`等你批准`}</span>}
          {incomplete && <span>{cutOffLabel(steps.find((s) => s.status === "outcome_unknown")?.status)}</span>}
          {!running && duration && <span className="text-[11.5px] tabular-nums">{duration}</span>}
          {!!done && waited >= 1000 && <span className="text-[11.5px] tabular-nums">{t`另等你批准 ${formatTurnDuration(waited)}`}</span>}
          {open ? <ChevronDown className="size-3.5 shrink-0" /> : <ChevronRight className="size-3.5 shrink-0" />}
        </button>
        {open && (
          <div data-trace-branch="l1" className="ml-[6px] min-w-0 border-l border-[var(--border-strong)] py-0.5 pl-3">
            <StepTimelineList steps={steps} sessionActive={!!active} onOpenDiff={onOpenDiff} />
          </div>
        )}
        {blocked.map((step, i) => {
          const info = humanizeToolRun(step);
          const whole = info.isCommand ? extractCommandText(step) || info.displayName : `${info.displayName} ${info.shortTarget || info.target}`.trim();
          const what = whole.length > 160 ? whole.slice(0, 160) + "…" : whole;
          const why = extractOutputText(step);
          return (
            <div
              key={step.id ?? i}
              data-blocked-step
              className="flex min-w-0 items-start gap-2 text-[12.5px] leading-snug text-[var(--ink-2)]"
            >
              <Shield className="mt-[2px] size-3.5 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
              <span className="min-w-0 [overflow-wrap:anywhere]">
                {why
                  ? <Trans>自动模式拦下了 <code className="font-mono text-[12px]">{what}</code>：{why}</Trans>
                  : <Trans>自动模式拦下了 <code className="font-mono text-[12px]">{what}</code></Trans>}
              </span>
            </div>
          );
        })}
      </div>
    </>
  );
}

/** 一轮里写过的话和做过的步骤：边做边写的几句各带着它后面的步骤，剩下的是最后那段回答。 */
export function turnParts(steps: ToolRunSummary[], answer: string | undefined, writing: boolean | undefined) {
  const groups = consecutiveCalls(steps);
  // Some adapters return the entire transcript at completion, others only
  // return the final answer. Only strip a complete, exact repeated prefix.
  let final = answer ?? "";
  const preface = groups.map(g => g.text).filter(Boolean);
  if (!writing && preface.length) {
    for (const joiner of ["\n\n", "\n", ""]) {
      const prefix = preface.join(joiner);
      if (final.startsWith(prefix)) {
        final = final.slice(prefix.length).trimStart();
        break;
      }
    }
  }
  return { groups, final };
}

export function TurnTimeline({ steps, answer, active, held, asking, earlier, children, ...props }: TurnProps & { children?: ReactNode }) {
  const writing = active && !earlier;
  const { groups, final } = turnParts(steps, answer, writing);
  if (!writing && !groups.length && !final) return null;
  return (
    <div className="flex min-w-0 flex-col gap-2.5" data-live-activity={writing || undefined}>
      {groups.map(group => <ActionGroup key={group.id} group={group} active={active} held={held} {...props} />)}
      {final && <div data-turn-answer className="min-w-0"><MarkdownMessage content={final} live={writing} answer={!writing} /></div>}
      {writing && held && <div role="status" className="text-[12.5px] text-[var(--ink-2)]">{held}</div>}
      {writing && !held && !asking && children}
    </div>
  );
}
