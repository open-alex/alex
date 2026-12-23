import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronDown, GitBranch, Trash2, Undo2, X } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import {
  api,
  normalizePermissionMode,
  type MessageInfo,
  type SessionInfo,
  type ToolRunSummary,
  type WorktreeStatus,
} from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { cleanFileBasename, humanizeToolRun, statusLabelZh } from "./chatUtils";
import { FileTypeIcon } from "./FileTypeIcon";
import { StepTimelineList } from "./LiveExecutionTimeline";
import { WrappableCodeBlock } from "./MarkdownMessage";
import { MessageAttachments } from "./MediaAttachments";

interface DiffLine {
  kind: "hunk" | "add" | "del" | "ctx";
  oldNo: string;
  newNo: string;
  sign: string;
  text: string;
}

interface ParsedFileDiff {
  path: string;
  lines: DiffLine[];
}

function parseUnifiedDiff(raw: string): ParsedFileDiff[] {
  if (!raw.trim()) return [];
  const files: ParsedFileDiff[] = [];
  let current: ParsedFileDiff | null = null;
  let oldLn = 0;
  let newLn = 0;

  for (const line of raw.split(/\r?\n/)) {
    if (line.startsWith("diff --git ")) {
      const match = line.match(/ b\/(.+)$/);
      current = { path: match ? match[1] : line.slice(11), lines: [] };
      files.push(current);
      continue;
    }
    if (line.startsWith("+++ b/") && current) {
      current.path = line.slice(6);
      continue;
    }
    if (
      line.startsWith("--- ") ||
      line.startsWith("+++ ") ||
      line.startsWith("index ") ||
      line.startsWith("new file mode") ||
      line.startsWith("deleted file mode")
    ) {
      continue;
    }
    if (line.startsWith("@@")) {
      if (!current) {
        current = { path: "diff", lines: [] };
        files.push(current);
      }
      const m = line.match(/@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/);
      if (m) {
        oldLn = Number(m[1]);
        newLn = Number(m[2]);
      }
      current.lines.push({ kind: "hunk", oldNo: "", newNo: "", sign: "", text: line });
      continue;
    }
    if (!current) {
      current = { path: "diff", lines: [] };
      files.push(current);
    }
    if (line.startsWith("+")) {
      current.lines.push({
        kind: "add",
        oldNo: "",
        newNo: String(newLn++),
        sign: "+",
        text: line.slice(1),
      });
    } else if (line.startsWith("-")) {
      current.lines.push({
        kind: "del",
        oldNo: String(oldLn++),
        newNo: "",
        sign: "-",
        text: line.slice(1),
      });
    } else if (line.startsWith(" ")) {
      current.lines.push({
        kind: "ctx",
        oldNo: String(oldLn++),
        newNo: String(newLn++),
        sign: " ",
        text: line.slice(1),
      });
    }
  }
  return files;
}

export type PaneTab = "diff" | "sources" | "outputs";

interface Props {
  open: boolean;
  onClose: () => void;
  session: SessionInfo | null;
  nodeName?: string;
  /** Set while the turn that ran at the takeover has not stopped yet. */
  stopping?: string;
  threadId?: string;
  worktree?: WorktreeStatus | null;
  toolRuns?: ToolRunSummary[];
  messages?: MessageInfo[];
  undoRefs?: string[];
  initialTab?: PaneTab;
  initialFilePath?: string;
  initialConfirm?: "merge" | "clean" | null;
  mode?: "drawer" | "tab";
}

const PERM_LABEL_ZH: Record<string, string> = {
  default: t`默认询问`,
  accept_edits: t`自动编辑`,
  plan: t`只读规划`,
  bypass: t`完全放行`,
};

export function WorktreeDrawer({
  open,
  onClose,
  session,
  nodeName,
  stopping,
  threadId,
  worktree,
  toolRuns = [],
  messages = [],
  undoRefs = [],
  initialTab = "diff",
  initialFilePath,
  initialConfirm = null,
  mode = "drawer",
}: Props) {
  const qc = useQueryClient();
  const [tab, setTab] = useState<PaneTab>(initialTab);
  const [selectedFileIdx, setSelectedFileIdx] = useState(0);
  const [confirmAction, setConfirmAction] = useState<"merge" | "clean" | null>(initialConfirm);
  const [forceClean, setForceClean] = useState(false);
  const [feedback, setFeedback] = useState<{ tone: "success" | "danger"; text: string } | null>(null);

  useEffect(() => {
    if (!open) return;
    setTab(initialTab);
    setForceClean(false);
    setConfirmAction(initialConfirm);
    setFeedback(null);
    if (!initialFilePath) setSelectedFileIdx(0);
  }, [open, initialTab, initialConfirm, initialFilePath, session?.ID]);

  const bound = !!worktree || (!!session?.CWD && session.CWD !== ".");
  const diffQ = useQuery({
    queryKey: ["worktree-diff", session?.ID],
    queryFn: () => api.worktreeDiff(session!.ID),
    enabled: open && bound && (tab === "diff" || tab === "outputs"),
    retry: false,
  });

  // The session retains its historical path after removal. Only a current
  // worktree returned by the Hub can be merged or cleaned.
  const diff = diffQ.isError ? undefined : diffQ.data;
  const files = diff?.files ?? [];

  // Select clicked file when jumping from conversation "已编辑 <file>" row
  useEffect(() => {
    if (!open || !initialFilePath || files.length === 0) return;
    const base = cleanFileBasename(initialFilePath);
    const idx = files.findIndex(
      (f) => f.path === initialFilePath || f.path.endsWith(initialFilePath) || cleanFileBasename(f.path) === base,
    );
    if (idx >= 0) setSelectedFileIdx(idx);
  }, [open, initialFilePath, files]);

  const invalidateThread = () => {
    if (threadId) void qc.invalidateQueries({ queryKey: ["thread", threadId] });
    void qc.invalidateQueries({ queryKey: ["threads"] });
    if (session?.ID) void qc.invalidateQueries({ queryKey: ["worktree-diff", session.ID] });
  };

  const mergeMut = useMutation({
    mutationFn: () => api.worktreeMerge(session!.ID, false),
    onSuccess: (res) => {
      setConfirmAction(null);
      setFeedback({
        tone: "success",
        text: res.message || t`已合并分支 ${res.branch}${res.commit ? ` (${res.commit.slice(0, 8)})` : ""}`,
      });
      invalidateThread();
    },
    onError: (e: Error) => {
      setConfirmAction(null);
      setFeedback({ tone: "danger", text: t`合并失败：${e.message}` });
    },
  });

  const cleanMut = useMutation({
    mutationFn: () => api.worktreeClean(session!.ID, forceClean),
    onSuccess: (res) => {
      setConfirmAction(null);
      setFeedback({
        tone: "success",
        text: t`已清理工作树${res.branch ? ` (${res.branch})` : ""}`,
      });
      invalidateThread();
    },
    onError: (e: Error) => {
      setConfirmAction(null);
      setFeedback({ tone: "danger", text: t`清理失败：${e.message}` });
    },
  });

  const undoMut = useMutation({
    mutationFn: () => api.undoSession(session!.ID, undoRefs[0], false),
    onSuccess: (res) => {
      setFeedback({
        tone: "success",
        text: t`已回退到快照 ${res.restored_ref}${res.turn_index !== undefined ? ` (turn ${res.turn_index})` : ""}`,
      });
      invalidateThread();
    },
    onError: (e: Error) => {
      setFeedback({ tone: "danger", text: t`撤销失败：${e.message}` });
    },
  });

  const parsedDiffs = useMemo(
    () => parseUnifiedDiff(diff?.diff ?? ""),
    [diff?.diff],
  );
  const activeFile = files[selectedFileIdx] ?? files[0];
  const activeDiff = useMemo(() => {
    return parsedDiffs.find((p) => p.path === activeFile?.path);
  }, [parsedDiffs, activeFile]);

  const allAttachments = useMemo(
    () => messages.flatMap((m) => (m.Attachments ?? [])),
    [messages],
  );

  const sourceRuns = useMemo(
    () =>
      toolRuns.filter((r) => {
        const h = humanizeToolRun(r);
        return h.category === "file" || h.category === "knowledge" || h.category === "history" || h.category === "search" || h.category === "comms";
      }),
    [toolRuns],
  );

  const commandSummary = useMemo(() => {
    const cmds = toolRuns.filter((r) => humanizeToolRun(r).isCommand);
    const failed = cmds.filter((r) => {
      const s = (r.status ?? "").toLowerCase();
      return s === "fail" || s === "failed" || s === "error";
    }).length;
    return { total: cmds.length, failed, passed: Math.max(0, cmds.length - failed) };
  }, [toolRuns]);

  if (!open) return null;

  const branchLabel = diff?.branch || worktree?.branch || t`更改`;
  const pathSubtitle = diff?.worktree_path || worktree?.worktree_path || session?.CWD || t`未绑定目录`;
  const hasWorktree = Boolean(worktree && !diffQ.isError);
  const against = hasWorktree || diff?.isolated ? `→ ${diff?.base_ref || t`目标仓库`}` : diff ? t`和这次动手之前比` : "";
  const canonicalPerm = normalizePermissionMode(session?.PermissionMode);
  const totalAdded = files.reduce((s, f) => s + f.added, 0);
  const totalRemoved = files.reduce((s, f) => s + f.removed, 0);

  if (mode === "tab") {
    return (
      <div
        role="region"
        aria-label={t`代码改动统一 Diff`}
        data-diff-tab-panel
        className="flex min-h-0 flex-1 flex-col overflow-hidden bg-[var(--surface)]"
      >
        {/* Top Action Toolbar */}
        <div className="flex min-h-[42px] shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--hairline)] px-4 py-1.5">
          <div className="flex min-w-0 items-center gap-2 text-[12px]">
            <GitBranch className="size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
            <span className="truncate font-mono text-[12px] text-[var(--ink)]">{branchLabel}</span>
            <span className="truncate text-[var(--ink-3)]">{against}</span>
            {files.length > 0 && (
              <span className="flex shrink-0 items-center gap-1 font-mono text-[11px] tabular-nums">
                <span className="text-[var(--success-fg)]">+{totalAdded}</span>
                <span className="text-[var(--danger-fg)]">-{totalRemoved}</span>
              </span>
            )}
          </div>
          <div className="flex shrink-0 flex-wrap items-center gap-1.5">
            {undoRefs.length > 0 && session && (
              <Button
                variant="secondary"
                size="sm"
                disabled={undoMut.isPending}
                icon={<Undo2 className="size-3" strokeWidth={1.75} />}
                onClick={() => undoMut.mutate()}
              >{t`撤销上轮`}</Button>
            )}
            {hasWorktree && session && (
              <>
                <Button
                  variant="destructive"
                  size="sm"
                  icon={<Trash2 className="size-3" strokeWidth={1.75} />}
                  onClick={() => { setForceClean(false); setConfirmAction("clean"); }}
                >{t`清理工作树`}</Button>
                <Button
                  variant="primary"
                  size="sm"
                  icon={<GitBranch className="size-3" strokeWidth={1.75} />}
                  onClick={() => setConfirmAction("merge")}
                >{t`合并到 ${diff?.base_ref || t`目标仓库`}`}
                </Button>
              </>
            )}
          </div>
        </div>

        {/* Inline Feedback & Safe 2-Step Confirmations */}
        {(feedback || confirmAction) && (
          <div className="flex shrink-0 flex-col gap-2 border-b border-[var(--hairline)] px-4 py-2.5">
            {feedback && (
              <div
                className={`rounded-lg border px-3 py-2 text-[12px] ${
                  feedback.tone === "success"
                    ? "border-[var(--success)]/30 bg-[var(--success-soft)] text-[var(--success-fg)]"
                    : "border-[var(--danger)]/35 bg-[var(--danger-soft)] text-[var(--danger-fg)]"
                }`}
              >
                {feedback.text}
              </div>
            )}
            {confirmAction === "merge" && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--working)]/35 bg-[var(--working-soft)] p-3 text-[12px]">
                <div className="min-w-0 flex-1">
                  <div className="font-semibold text-[var(--working-fg)]">{t`确认合并 ${branchLabel} 到 ${diff?.base_ref || t`目标仓库`}？`}</div>
                  <div className="mt-0.5 text-[var(--ink-2)]">{t`目标仓库需保持干净。将合并提交，应用工作树中的未提交改动，复制未跟踪文件，并在成功后移除工作树。`}</div>
                </div>
                <div className="flex shrink-0 gap-2">
                  <Button variant="secondary" size="sm" onClick={() => setConfirmAction(null)}>{t`取消`}</Button>
                  <Button
                    variant="primary"
                    size="sm"
                    disabled={mergeMut.isPending}
                    onClick={() => mergeMut.mutate()}
                  >
                    {mergeMut.isPending ? t`合并中…` : t`确认合并`}
                  </Button>
                </div>
              </div>
            )}
            {confirmAction === "clean" && (
              <div className="flex flex-col gap-2 rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] p-3 text-[12px]">
                <div className="font-semibold text-[var(--danger-fg)]">{t`确认清理隔离工作树？`}</div>
                <div className="text-[var(--ink-2)]"><Trans>
                  将移除目录 <code className="font-mono text-[11px]">{pathSubtitle}</code>，未提交改动可能丢失。
                </Trans></div>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <label className="flex cursor-pointer items-center gap-2 text-[11.5px] text-[var(--ink-2)]">
                    <input
                      type="checkbox"
                      checked={forceClean}
                      onChange={(e) => setForceClean(e.target.checked)}
                      className="size-3.5 accent-[var(--danger-fg)]"
                    />
                    <span>{t`强制清理未提交改动 (force)`}</span>
                  </label>
                  <div className="flex gap-2">
                    <Button variant="secondary" size="sm" onClick={() => setConfirmAction(null)}>{t`取消`}</Button>
                    <Button
                      variant="destructive"
                      size="sm"
                      disabled={cleanMut.isPending}
                      onClick={() => cleanMut.mutate()}
                    >
                      {cleanMut.isPending ? t`清理中…` : t`确认清理`}
                    </Button>
                  </div>
                </div>
              </div>
            )}
          </div>
        )}

        {/* Full-width Split: Left 260px file list + Right full-width unified diff */}
        <div className="flex min-h-0 flex-1 flex-col overflow-hidden lg:flex-row">
          {!session ? (
            <div className="p-5 text-[12.5px] text-[var(--ink-3)]">{t`暂无关联会话。`}</div>
          ) : !bound ? (
            <div className="p-4 text-[12.5px] text-[var(--ink-3)]">{t`这个对话没有绑定目录。`}</div>
          ) : diffQ.isLoading ? (
            <div className="flex items-center gap-2 p-5 text-[12.5px] text-[var(--ink-3)]">
              <Spinner size={14} />{" "}{t`正在加载改动 Diff…`}</div>
          ) : diffQ.isError ? (
            <div className="m-4 rounded-lg border border-[var(--border)] bg-[var(--sunken)] p-4 text-[12px] text-[var(--ink-2)]">
              <div className="font-medium text-[var(--ink)]">{t`现在看不到改动`}</div>
              <div className="mt-1 text-[var(--ink-2)]">{diffQ.error.message}</div>
            </div>
          ) : files.length === 0 && !activeDiff ? (
            <div className="m-4 rounded-lg border border-[var(--border)] bg-[var(--card)] p-5 text-[12.5px] text-[var(--ink-3)]">{t`没有改动文件。`}</div>
          ) : (
            <>
              <div className="flex max-h-[180px] w-full shrink-0 flex-col gap-1 overflow-y-auto border-b border-[var(--border)] bg-[var(--surface-l2)] p-2.5 lg:max-h-none lg:w-[260px] lg:border-r lg:border-b-0">
                {files.map((f, idx) => (
                  <button
                    key={f.path}
                    type="button"
                    onClick={() => setSelectedFileIdx(idx)}
                    className={`flex w-full items-center justify-between gap-2 rounded-[7px] px-2.5 py-1.5 text-left text-[12px] transition-colors ${
                      idx === selectedFileIdx
                        ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                        : "text-[var(--ink-2)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
                    }`}
                  >
                    <span className="flex min-w-0 flex-1 items-center gap-1.5">
                      <FileTypeIcon path={f.path} size={14} className="shrink-0" />
                      <span className="truncate font-mono text-[11.5px]" title={f.path}>
                        {cleanFileBasename(f.path)}
                      </span>
                    </span>
                    <span className="flex shrink-0 gap-1.5 font-mono text-[11px] tabular-nums">
                      <span className="text-[var(--success-fg)]">+{f.added}</span>
                      <span className="text-[var(--danger-fg)]">-{f.removed}</span>
                    </span>
                  </button>
                ))}
                {diff?.clipped && <div className="px-2.5 py-1.5 text-[11.5px] text-[var(--attention-fg)]">{t`改动太多，这里只列出一部分。`}</div>}
              </div>

              <div className="min-h-0 min-w-0 flex-1 overflow-auto bg-[var(--surface)] p-3.5">
                {activeDiff ? (
                  <div className="overflow-hidden rounded-lg border border-[var(--border)] bg-[var(--card)]">
                    <div className="flex items-center justify-between gap-2 border-b border-[var(--hairline)] bg-[var(--sunken)] px-3 py-2 font-mono text-[11.5px] text-[var(--ink-2)]">
                      <span className="truncate">{activeDiff.path}</span>
                      <span className="shrink-0 text-[var(--ink-3)]">unified diff</span>
                    </div>
                    <div className="alex-diff-scroll">
                      <table className="alex-diff-table">
                        <tbody>
                          {activeDiff.lines.map((ln, i) =>
                            ln.kind === "hunk" ? (
                              <tr key={i} className="alex-diff-line is-hunk">
                                <td colSpan={4}>{ln.text}</td>
                              </tr>
                            ) : (
                              <tr
                                key={i}
                                className={`alex-diff-line ${
                                  ln.kind === "add" ? "is-add" : ln.kind === "del" ? "is-del" : ""
                                }`}
                              >
                                <td className="alex-diff-ln">{ln.oldNo}</td>
                                <td className="alex-diff-ln">{ln.newNo}</td>
                                <td className="alex-diff-sign">{ln.sign}</td>
                                <td className="alex-diff-code">{ln.text}</td>
                              </tr>
                            ),
                          )}
                        </tbody>
                      </table>
                    </div>
                  </div>
                ) : (
                  <div className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 text-[12.5px] text-[var(--ink-3)]">{t`这个文件改了什么没有列出来。`}</div>
                )}
              </div>
            </>
          )}
        </div>
      </div>
    );
  }

  return (
    <aside
      role="region"
      aria-label={t`更改、来源与输出内容`}
      data-worktree-drawer
      className="fixed inset-0 z-40 flex h-full w-full min-w-0 flex-col overflow-hidden border-l border-[var(--hairline)] bg-[var(--surface)] xl:static xl:z-auto xl:w-[420px] xl:shrink-0"
    >
      {/* Header with affectUI SegmentedControl tray */}
      <div className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-[var(--hairline)] px-3.5">
        <SegmentedControl<PaneTab>
          size="sm"
          variant="tray"
          kind="tabs"
          value={tab}
          onChange={(v) => {
            setTab(v);
            setConfirmAction(null);
          }}
          options={[
            { value: "diff", label: t`更改`, count: files.length > 0 ? files.length : undefined },
            { value: "sources", label: t`来源`, count: sourceRuns.length > 0 ? sourceRuns.length : undefined },
            {
              value: "outputs",
              label: t`输出内容`,
              count: allAttachments.length > 0 ? allAttachments.length : undefined,
            },
          ]}
        />
        <IconButton
          label={t`关闭右侧面板`}
          size="sm"
          onClick={onClose}
          icon={<X className="size-4" strokeWidth={1.75} />}
        />
      </div>

      {/* Scrollable Body */}
      <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto overflow-x-hidden px-3.5 py-3.5">
        {feedback && (
          <div
            className={`shrink-0 rounded-lg border px-3 py-2 text-[12px] ${
              feedback.tone === "success"
                ? "border-[var(--success)]/30 bg-[var(--success-soft)] text-[var(--success-fg)]"
                : "border-[var(--danger)]/35 bg-[var(--danger-soft)] text-[var(--danger-fg)]"
            }`}
          >
            {feedback.text}
          </div>
        )}

        {tab === "diff" ? (
          !session ? (
            <div className="text-[12.5px] text-[var(--ink-3)]">{t`暂无关联会话。`}</div>
          ) : !bound ? (
            <div className="p-4 text-[12.5px] text-[var(--ink-3)]">{t`这个对话没有绑定目录。`}</div>
          ) : diffQ.isLoading ? (
            <div className="flex items-center gap-2 py-4 text-[12.5px] text-[var(--ink-3)]">
              <Spinner size={14} />{" "}{t`正在加载改动 Diff…`}</div>
          ) : diffQ.isError ? (
            <div className="shrink-0 rounded-lg border border-[var(--border)] bg-[var(--sunken)] p-3 text-[12px] text-[var(--ink-2)]">
              <div className="font-medium text-[var(--ink)]">{t`现在看不到改动`}</div>
              <div className="mt-1 text-[var(--ink-2)]">{diffQ.error.message}</div>
            </div>
          ) : files.length === 0 && !activeDiff ? (
            <div className="shrink-0 rounded-lg border border-[var(--border)] bg-[var(--surface)] p-4 text-[12.5px] text-[var(--ink-3)]">{t`没有改动文件。`}</div>
          ) : (
            <>
              <div className="flex shrink-0 items-center justify-between gap-2 text-[12px]">
                <span className="truncate font-mono text-[11.5px] text-[var(--ink-2)]">
                  {branchLabel} {against}
                </span>
                <span className="flex shrink-0 items-center gap-1.5 font-mono text-[11.5px] tabular-nums">
                  <span className="text-[var(--success-fg)]">+{totalAdded}</span>
                  <span className="text-[var(--danger-fg)]">-{totalRemoved}</span>
                </span>
              </div>

              {files.length > 0 && (
                <div className="flex shrink-0 flex-col gap-1">
                  {files.map((f, idx) => (
                    <button
                      key={f.path}
                      type="button"
                      onClick={() => setSelectedFileIdx(idx)}
                      className={`flex w-full items-center justify-between gap-2 rounded-[7px] border px-2.5 py-1.5 text-left text-[11.5px] transition-colors ${
                        idx === selectedFileIdx
                          ? "border-[var(--ink)] bg-[var(--fill)] font-medium"
                          : "border-[var(--border)] bg-[var(--card)] hover:border-[var(--border-strong)]"
                      }`}
                    >
                      <span className="flex min-w-0 flex-1 items-center gap-1.5">
                        <FileTypeIcon path={f.path} size={14} className="shrink-0" />
                        <span className="truncate font-mono">{f.path}</span>
                      </span>
                      <span className="flex shrink-0 gap-1.5 font-mono text-[11px] tabular-nums">
                        <span className="text-[var(--success-fg)]">+{f.added}</span>
                        <span className="text-[var(--danger-fg)]">-{f.removed}</span>
                      </span>
                    </button>
                  ))}
                </div>
              )}

              {diff?.clipped && <div className="text-[11.5px] text-[var(--attention-fg)]">{t`改动太多，这里只列出一部分。`}</div>}
              {activeDiff && (
                <div className="shrink-0 overflow-hidden rounded-lg border border-[var(--border)] bg-[var(--card)]">
                  <div className="flex items-center justify-between gap-2 border-b border-[var(--hairline)] bg-[var(--surface)] px-2.5 py-1.5 font-mono text-[11px] text-[var(--ink-2)]">
                    <span className="truncate">{activeDiff.path}</span>
                    <span className="shrink-0 text-[var(--ink-3)]">unified diff</span>
                  </div>
                  <div className="alex-diff-scroll">
                    <table className="alex-diff-table">
                      <tbody>
                        {activeDiff.lines.map((ln, i) =>
                          ln.kind === "hunk" ? (
                            <tr key={i} className="alex-diff-line is-hunk">
                              <td colSpan={4}>{ln.text}</td>
                            </tr>
                          ) : (
                            <tr
                              key={i}
                              className={`alex-diff-line ${
                                ln.kind === "add" ? "is-add" : ln.kind === "del" ? "is-del" : ""
                              }`}
                            >
                              <td className="alex-diff-ln">{ln.oldNo}</td>
                              <td className="alex-diff-ln">{ln.newNo}</td>
                              <td className="alex-diff-sign">{ln.sign}</td>
                              <td className="alex-diff-code">{ln.text}</td>
                            </tr>
                          ),
                        )}
                      </tbody>
                    </table>
                  </div>
                </div>
              )}
            </>
          )
        ) : tab === "sources" ? (
          <div className="flex shrink-0 flex-col gap-3.5">
            {session ? (
              <div className="divide-y divide-[var(--hairline)] overflow-hidden rounded-lg border border-[var(--border)] bg-[var(--card)] text-[12px]">
                <div className="flex items-center justify-between gap-3 px-3 py-2">
                  <span className="shrink-0 text-[var(--ink-3)]">{t`执行器`}</span>
                  <span className="inline-flex min-w-0 items-center gap-1.5 font-medium text-[var(--ink)]">
                    <ExecutorLogo executor={session.Harness} size="xs" variant="glyph" />
                    <span className="truncate">
                      {HARNESS_DISPLAY[session.Harness]?.label || session.Harness}
                    </span>
                  </span>
                </div>
                <KvRow label={t`设备`} value={nodeName || session.NodeID || "—"} />
                <KvRow label={t`模型`} value={session.Model || t`默认模型`} />
                <KvRow label={t`推理强度`} value={session.Effort || t`默认`} />
                <KvRow label={t`权限模式`} value={PERM_LABEL_ZH[canonicalPerm] || canonicalPerm} />
                <KvRow label={t`状态`} value={statusLabelZh(session.Status)} />
                <KvRow label={t`目录`} value={session.CWD === "." ? t`默认目录` : session.CWD || t`未绑定`} />
                {worktree?.worktree_path && <KvRow label={t`工作树`} value={worktree.worktree_path} />}
              </div>
            ) : (
              <div className="text-[12.5px] text-[var(--ink-3)]">{t`暂无关联会话。`}</div>
            )}

            {toolRuns.length > 0 && (
              <div className="flex flex-col gap-1.5">
                <div className="flex items-center justify-between text-[11.5px] font-medium text-[var(--ink-3)]">
                  <span>{t`引用与执行记录`}</span>
                  <span className="tabular-nums">{toolRuns.length}</span>
                </div>
                <div className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-2">
                  <StepTimelineList
                    steps={toolRuns}
                    onOpenDiff={(path) => {
                      setTab("diff");
                      if (path) {
                        const base = cleanFileBasename(path);
                        const idx = files.findIndex(
                          (f) => f.path === path || f.path.endsWith(path) || cleanFileBasename(f.path) === base,
                        );
                        if (idx >= 0) setSelectedFileIdx(idx);
                      }
                    }}
                  />
                </div>
              </div>
            )}

            {session?.CLIResumeCmd && stopping && (
              <div className="flex flex-col gap-1">
                <div className="text-[11.5px] font-medium text-[var(--ink-3)]">{t`终端接管命令`}</div>
                <div className="text-[11.5px] text-[var(--ink-2)]">{t`${stopping}停下以后，这里给出终端命令。`}</div>
              </div>
            )}

            {session?.CLIResumeCmd && !stopping && (
              <div className="flex flex-col gap-1">
                <div className="text-[11.5px] font-medium text-[var(--ink-3)]">{t`终端接管命令`}</div>
                <WrappableCodeBlock
                  code={session.CLIResumeCmd}
                  language="bash"
                  filename="resume"
                  defaultWrap
                />
                {session.CLIResumeCmd.includes(" node resume ") && (
                  <div className="text-[11.5px] text-[var(--ink-3)]">{t`在「${nodeName || session.NodeID}」那台设备的终端里运行，会回到原来的目录接上这段对话，网页、飞书和定时任务从那时起不再往里写，直到你在这里点「交还给 Alex」。终端里不受 Alex 的目录授权限制。`}</div>
                )}
              </div>
            )}

            {undoRefs.length > 0 && session && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--border)] bg-[var(--card)] px-3 py-2.5 text-[12px]">
                <div className="min-w-0 flex-1">
                  <div className="font-medium text-[var(--ink)]">{t`快照回退`}</div>
                  <div className="mt-0.5 truncate font-mono text-[11px] text-[var(--ink-3)]">
                    {undoRefs[0]}
                  </div>
                </div>
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={undoMut.isPending}
                  icon={<Undo2 className="size-3" strokeWidth={1.75} />}
                  onClick={() => undoMut.mutate()}
                >{t`撤销上轮`}</Button>
              </div>
            )}

            {session && (
              <details className="rounded-lg border border-[var(--border)] bg-[var(--sunken)]/60 text-[11.5px]">
                <summary className="flex cursor-pointer list-none items-center justify-between px-3 py-2 text-[var(--ink-3)] hover:text-[var(--ink)]">
                  <span>{t`工程标识`}</span>
                  <ChevronDown className="size-3.5" strokeWidth={1.75} />
                </summary>
                <div className="divide-y divide-[var(--hairline)] border-t border-[var(--hairline)]">
                  <KvRow label="Session" value={session.ID} />
                  {session.Tier && <KvRow label="Tier" value={session.Tier} />}
                  {session.HandoffFromSessionID && (
                    <KvRow label={t`交接来源`} value={session.HandoffFromSessionID} />
                  )}
                  <KvRow label="PrefixHash" value={session.PrefixHash.slice(0, 12)} />
                  <KvRow label="ToolsHash" value={session.ToolsHash.slice(0, 12)} />
                </div>
              </details>
            )}
          </div>
        ) : (
          <div className="flex shrink-0 flex-col gap-3">
            <div className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-3">
              <div className="text-[12.5px] font-medium text-[var(--ink)]">{t`本会话产物汇总`}</div>
              <div className="mt-2 flex flex-wrap items-center gap-1.5 text-[11.5px]">
                <Badge size="sm">{t`${files.length} 个改动文件`}</Badge>
                {commandSummary.total > 0 && (
                  <Badge size="sm" tone={commandSummary.failed > 0 ? "danger" : "success"}>{t`命令 ${commandSummary.passed} 通过${commandSummary.failed > 0 ? t` / ${commandSummary.failed} 失败` : ""}`}
                  </Badge>
                )}
                {allAttachments.length > 0 && (
                  <Badge size="sm">{t`${allAttachments.length} 个附件`}</Badge>
                )}
              </div>
              {files.length > 0 && (
                <div className="mt-2.5 flex flex-col gap-1 border-t border-[var(--hairline)] pt-2">
                  {files.map((f, idx) => (
                    <button
                      key={f.path}
                      type="button"
                      onClick={() => {
                        setSelectedFileIdx(idx);
                        setTab("diff");
                      }}
                      className="flex items-center justify-between gap-2 rounded px-1.5 py-1 text-left font-mono text-[11.5px] text-[var(--ink-2)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
                    >
                      <span className="truncate">{f.path}</span>
                      <span className="flex shrink-0 gap-1 tabular-nums">
                        <span className="text-[var(--success-fg)]">+{f.added}</span>
                        <span className="text-[var(--danger-fg)]">-{f.removed}</span>
                      </span>
                    </button>
                  ))}
                </div>
              )}
            </div>

            {allAttachments.length > 0 ? (
              <div className="flex flex-col gap-1.5">
                <div className="text-[11.5px] font-medium text-[var(--ink-3)]">{t`对话附件与媒体`}</div>
                <MessageAttachments attachments={allAttachments} align="start" />
              </div>
            ) : files.length === 0 && commandSummary.total === 0 ? (
              <div className="rounded-lg border border-[var(--border)] bg-[var(--surface)] p-4 text-[12.5px] text-[var(--ink-3)]">{t`暂无生成的补丁或附件输出。`}</div>
            ) : null}
          </div>
        )}
      </div>

      {/* Footer with Safe 2-Step Inline Confirmations */}
      <div className="flex shrink-0 flex-col gap-2 border-t border-[var(--hairline)] bg-[var(--surface)] px-4 py-3">
        {confirmAction === "merge" ? (
          <div className="flex flex-col gap-2 rounded-lg border border-[var(--working)]/35 bg-[var(--working-soft)] p-3 text-[12px]">
            <div className="font-semibold text-[var(--working-fg)]">{t`确认合并 ${branchLabel} 到 ${diff?.base_ref || t`目标仓库`}？`}</div>
            <div className="text-[var(--ink-2)]">{t`目标仓库需保持干净。将合并提交，应用工作树中的未提交改动，复制未跟踪文件，并在成功后移除工作树。`}</div>
            <div className="flex justify-end gap-2">
              <Button variant="secondary" size="sm" onClick={() => setConfirmAction(null)}>{t`取消`}</Button>
              <Button
                variant="primary"
                size="sm"
                disabled={mergeMut.isPending}
                onClick={() => mergeMut.mutate()}
              >
                {mergeMut.isPending ? t`合并中…` : t`确认合并`}
              </Button>
            </div>
          </div>
        ) : confirmAction === "clean" ? (
          <div className="flex flex-col gap-2 rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] p-3 text-[12px]">
            <div className="font-semibold text-[var(--danger-fg)]">{t`确认清理隔离工作树？`}</div>
            <div className="text-[var(--ink-2)]"><Trans>
              将移除目录 <code className="font-mono text-[11px]">{pathSubtitle}</code>，未提交改动可能丢失。
            </Trans></div>
            <label className="flex cursor-pointer items-center gap-2 text-[11.5px] text-[var(--ink-2)]">
              <input
                type="checkbox"
                checked={forceClean}
                onChange={(e) => setForceClean(e.target.checked)}
                className="size-3.5 accent-[var(--danger-fg)]"
              />
              <span>{t`强制清理未提交改动 (force)`}</span>
            </label>
            <div className="flex justify-end gap-2">
              <Button variant="secondary" size="sm" onClick={() => setConfirmAction(null)}>{t`取消`}</Button>
              <Button
                variant="destructive"
                size="sm"
                disabled={cleanMut.isPending}
                onClick={() => cleanMut.mutate()}
              >
                {cleanMut.isPending ? t`清理中…` : t`确认清理`}
              </Button>
            </div>
          </div>
        ) : (
          <div className="flex flex-wrap items-center justify-between gap-2">
            {hasWorktree && session ? (
              <Button
                variant="destructive"
                size="sm"
                icon={<Trash2 className="size-3" strokeWidth={1.75} />}
                onClick={() => { setForceClean(false); setConfirmAction("clean"); }}
              >{t`清理工作树`}</Button>
            ) : (
              <span className="text-[11.5px] text-[var(--ink-3)]">{t`未绑定隔离工作树`}</span>
            )}
            <div className="flex items-center gap-1.5">
              {undoRefs.length > 0 && session && (
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={undoMut.isPending}
                  icon={<Undo2 className="size-3" strokeWidth={1.75} />}
                  onClick={() => undoMut.mutate()}
                >{t`撤销上轮`}</Button>
              )}
              <Button variant="secondary" size="sm" onClick={onClose}>{t`关闭`}</Button>
              {hasWorktree && session && (
                <Button
                  variant="primary"
                  size="sm"
                  icon={<GitBranch className="size-3" strokeWidth={1.75} />}
                  onClick={() => setConfirmAction("merge")}
                >{t`合并到 ${diff?.base_ref || t`目标仓库`}`}
                </Button>
              )}
            </div>
          </div>
        )}
      </div>
    </aside>
  );
}

function KvRow({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex items-center justify-between gap-3 px-3 py-2">
      <span className="shrink-0 text-[var(--ink-3)]">{label}</span>
      <span className="min-w-0 truncate font-mono text-[11px] text-[var(--ink)]" title={value}>
        {value}
      </span>
    </div>
  );
}
