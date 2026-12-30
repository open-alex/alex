import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useState, type ReactNode } from "react";
import {
  api,
  type MessageInfo,
  type SessionInfo,
  type TierInEffect,
  type ToolRunSummary,
  type UndoTurnResponse,
  type WorktreeDiffResponse,
} from "@/api/client";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { agreesTo, awaitsReturn, cleanFileBasename, humanizeToolRun, onlyCommits, statusLabelZh } from "./chatUtils";
import { FileTypeIcon } from "./FileTypeIcon";
import { WrappableCodeBlock } from "./MarkdownMessage";
import { formatBytes, MessageAttachments } from "./MediaAttachments";
import { Steps } from "@/components/home/Steps";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { Seg } from "@/components/look/Seg";
import { nameInEffect } from "@/lib/permission";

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
  permissionActual?: TierInEffect | null;
  /** 没绑目录的对话，设备把它的文件放在哪。 */
  workDir?: string;
  nodeName?: string;
  /** Set while the turn that ran at the takeover has not stopped yet. */
  stopping?: string;
  threadId?: string;
  /** 这一轮还没做完，副本先不能动。 */
  busy?: boolean;
  toolRuns?: ToolRunSummary[];
  messages?: MessageInfo[];
  initialTab?: PaneTab;
  initialFilePath?: string;
  initialConfirm?: "merge" | "clean" | null;
  mode?: "drawer" | "tab";
}

export function WorktreeDrawer({
  open,
  onClose,
  session,
  permissionActual,
  workDir,
  nodeName,
  stopping,
  threadId,
  busy = false,
  toolRuns = [],
  messages = [],
  initialTab = "diff",
  initialFilePath,
  initialConfirm = null,
  mode = "drawer",
}: Props) {
  const qc = useQueryClient();
  const [tab, setTab] = useState<PaneTab>(initialTab);
  const [selectedFileIdx, setSelectedFileIdx] = useState(0);
  const [confirmAction, setConfirmAction] = useState<"merge" | "clean" | "undo" | null>(initialConfirm);
  const [scope, setScope] = useState<"all" | "turn">("all");
  const [forceClean, setForceClean] = useState(false);
  const [keepDir, setKeepDir] = useState(false);
  const [feedback, setFeedback] = useState<{ tone: "success" | "danger"; text: string } | null>(null);

  useEffect(() => {
    if (!open) return;
    setTab(initialTab);
    setForceClean(false);
    setKeepDir(false);
    setConfirmAction(initialConfirm);
    setFeedback(null);
    if (!initialFilePath) setSelectedFileIdx(0);
  }, [open, initialTab, initialConfirm, initialFilePath, session?.ID]);

  const bound = !!session?.CWD && session.CWD !== ".";
  const diffQ = useQuery({
    queryKey: ["worktree-diff", session?.ID],
    queryFn: () => api.worktreeDiff(session!.ID),
    enabled: open && bound && (tab === "diff" || tab === "outputs"),
    retry: false,
  });

  const turnQ = useQuery({
    queryKey: ["worktree-diff", session?.ID, "turn"],
    queryFn: () => api.worktreeDiff(session!.ID, "turn"),
    enabled: open && bound && scope === "turn" && tab === "diff",
    retry: false,
  });

  // What can be done with the changes goes by all of them, whichever are on show.
  const diff = diffQ.isError ? undefined : diffQ.data;
  const shownQ = scope === "turn" ? turnQ : diffQ;
  const shown = shownQ.isError ? undefined : shownQ.data;
  const files = shown?.files ?? [];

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
    return qc.invalidateQueries({ queryKey: ["worktree-diff", session?.ID] });
  };

  // Said by the device just now. The next look at the files takes a moment.
  const copyIsGone = (left: Partial<WorktreeDiffResponse>) =>
    qc.setQueryData<WorktreeDiffResponse>(["worktree-diff", session?.ID], (d) => d && { ...d, ...left, isolated: false });

  const mergeMut = useMutation({
    mutationFn: () => api.worktreeMerge(session!.ID, keepDir, agreesTo(diff)),
    onSuccess: (res) => {
      setConfirmAction(null);
      setFeedback({ tone: res.merged || res.waits ? "success" : "danger", text: res.message });
      if (res.cleaned) copyIsGone({});
      invalidateThread();
    },
    onError: (e: Error) => {
      setConfirmAction(null);
      setFeedback({ tone: "danger", text: t`没有放回去：${e.message}` });
      return invalidateThread(); // what goes with the directory may have changed
    },
  });

  const cleanMut = useMutation({
    mutationFn: () => api.worktreeClean(session!.ID, forceClean, forceClean ? diff?.losses_key : diff?.ignored_key),
    onSuccess: () => {
      setConfirmAction(null);
      setFeedback({ tone: "success", text: t`副本已经丢掉。你的目录没有动。` });
      copyIsGone({ files: [], diff: "", can_undo: false });
      invalidateThread();
    },
    onError: (e: Error) => {
      setConfirmAction(null);
      setFeedback({ tone: "danger", text: t`没有丢掉：${e.message}` });
      return invalidateThread();
    },
  });

  const confirm = (what: "merge" | "clean") => {
    setFeedback(null); // it was about the last try
    setConfirmAction(what);
  };
  const undoFailed = (e: Error) => {
    setConfirmAction(null);
    setFeedback({ tone: "danger", text: t`撤销失败：${e.message}` });
    return invalidateThread();
  };
  // First what it would do to which files, then the same again for real.
  const planMut = useMutation({
    mutationFn: () => api.undoPlan(session!.ID),
    onMutate: () => setFeedback(null),
    onSuccess: () => setConfirmAction("undo"),
    onError: undoFailed,
  });
  const undoMut = useMutation({
    mutationFn: (plan: UndoTurnResponse) => api.undoTurn(session!.ID, plan.turn),
    onSuccess: ({ back = [], removed = [], committed, aside = "", aside_files, aside_bytes }) => {
      setConfirmAction(null);
      const files = [...back, ...removed];
      const names = files.slice(0, 3).join(t`、`);
      const text = files.length > 3
        ? t`已把 ${files.length} 个文件改回这一轮之前：${names} 等`
        : t`已把 ${files.length} 个文件改回这一轮之前：${names}`;
      setFeedback({
        tone: "success",
        text: [
          text,
          committed && t`这一轮的改动已经提交过，那次提交还在，改回来的内容还没有提交`,
          aside_files && t`删掉和改掉的 ${aside_files} 个文件没有真的删除，撤销前的样子留在设备上的 ${aside}（${formatBytes(aside_bytes)}），按原来的路径放着，要拿回来就从那里复制`,
        ].filter(Boolean).join(t`。`),
      });
      return invalidateThread(); // the button goes away with the changes
    },
    onError: undoFailed,
  });

  const parsedDiffs = useMemo(
    () => parseUnifiedDiff(shown?.diff ?? ""),
    [shown?.diff],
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

  const inCopy = !!diff?.isolated;
  const pending = awaitsReturn(diff);
  const commits = onlyCommits(diff);
  const theirs = diff?.repo_root || session?.CWD || "";
  const saved = inCopy && diff.saved_branch;
  const branchLabel = saved || (inCopy ? t`副本` : diff?.branch || t`更改`);
  const committed = saved && !pending && !diff.losses?.length;
  const against = !shown ? "" : scope === "turn" ? t`和这一轮之前比` : inCopy ? (pending && !commits ? t`还没放回 ${theirs}` : t`没有要放回去的改动`) : shown.whole ? t`和这条对话动手之前比` : t`和这次动手之前比`;
  const totalAdded = files.reduce((s, f) => s + f.added, 0);
  const totalRemoved = files.reduce((s, f) => s + f.removed, 0);

  const plan = planMut.data;
  const aside = plan?.aside ?? "";
  const cancel = () => setConfirmAction(null);
  const clash = diff?.clash ?? [], less = diff?.less ?? [];
  const anew = (diff?.merged ?? []).filter((name) => diff?.files.some((f) => f.path === name && f.status === "added"));
  const merged = (diff?.merged ?? []).filter((name) => !anew.includes(name));
  const nothingFits = clash.length > 0 && (diff?.goes ?? (diff?.files.length ?? 0) - clash.length) === 0;
  const copyGoes = clash.length === 0;
  const goesWithIt = !!diff?.ignored?.length && <Names label={t`Git 忽略的这些不在改动里，会跟着副本一起删掉：`} names={diff.ignored} />;
  const confirmation =
    confirmAction === "merge" ? (
      <Confirm
        tone={less.length > 0 ? "danger" : "working"}
        title={nothingFits ? t`现在没有能放回去的` : commits ? t`文件都在 ${theirs} 里了` : t`把改动放回 ${theirs}？`}
        act={mergeMut.isPending ? t`正在放…` : t`确认放回去`}
        busy={mergeMut.isPending || nothingFits}
        onAct={() => mergeMut.mutate()}
        onCancel={cancel}
        choice={copyGoes ? { label: t`放回去以后留着副本`, on: keepDir, set: setKeepDir } : undefined}
      >
        {!nothingFits && <div>
          {!commits && t`一个文件一个文件地放，不会替你提交。你原有的文件要是被换掉或删掉，会先在设备上留一份。`}
          {copyGoes && t`放完副本就删掉。`}
        </div>}
        {!nothingFits && !!diff?.ahead_count && <div>{t`副本里有 ${diff.ahead_count} 个提交，只带回内容，不带提交记录。`}</div>}
        {less.length > 0 && <Names label={t`会从你的目录里删掉这 ${less.length} 个：`} names={less} />}
        {!!diff?.both?.length && <Names label={t`你的目录里也改过，改的不是同一处，会合到一起：`} names={diff.both} />}
        {merged.length > 0 && <Names label={t`你的目录里也改了同一处，会换成这条对话处理好的版本：`} names={merged} />}
        {anew.length > 0 && <Names label={t`你的目录里已经删掉了，会重新放一个：`} names={anew} />}
        {clash.length > 0 && <Names label={t`这些不放，你的文件不动，副本也先留着：`} names={clash.map((name) => diff?.why?.[name] ? t`${name}：${diff.why[name]}` : name)} />}
        {clash.length > 0 && <div>{t`可以在这条对话里让它处理好，再放一次。`}</div>}
        {copyGoes && !keepDir && goesWithIt}
      </Confirm>
    ) : confirmAction === "clean" ? (
      <Confirm
        tone="danger"
        title={t`丢掉这份副本？`}
        act={cleanMut.isPending ? t`正在丢…` : t`确认丢掉`}
        busy={cleanMut.isPending}
        onAct={() => cleanMut.mutate()}
        onCancel={cancel}
        choice={committed ? undefined : { label: t`没放回去的改动也不要了`, on: forceClean, set: setForceClean }}
      >
        {saved && <div>{t`提交仍保留在分支 ${saved} 上。`}</div>}
        {committed ? <div><Trans>只删掉副本 <code>{diff.worktree_path}</code>，你的目录不动。</Trans></div> : <div><Trans>
          会删掉 <code>{diff?.worktree_path}</code>，你的目录不动。里面还有没放回去的改动时不会删，除非勾上下面这一项。
        </Trans></div>}
        {!!diff?.losses?.length && <Names label={t`这些只在副本里，会一起丢掉：`} names={diff.losses} />}
        {goesWithIt}
      </Confirm>
    ) : confirmAction === "undo" && plan ? (
      <Confirm
        tone="danger"
        title={t`撤销最后一轮的改动？`}
        act={undoMut.isPending ? t`撤销中…` : t`确认撤销`}
        busy={undoMut.isPending}
        onAct={() => undoMut.mutate(plan)}
        onCancel={cancel}
      >
        {diff?.isolated && <div>{t`只撤最后一轮。副本里更早几轮的改动不动。`}</div>}
        {!!plan.back?.length && <Names label={t`改回这一轮之前的 ${plan.back.length} 个文件：`} names={plan.back} />}
        {!!plan.removed?.length && <Names label={t`这一轮新加、会删掉的 ${plan.removed.length} 个文件：`} names={plan.removed} />}
        {!!plan.kept?.length && <Names label={t`这一轮之前 Git 就忽略的 ${plan.kept.length} 个文件，不删：`} names={plan.kept} />}
        {!!plan.aside_files && <div>{t`删掉和改掉的 ${plan.aside_files} 个文件不会真的删除，现在的样子会留在设备上的 ${aside} 里，按原来的路径放着。`}</div>}
        <div>{t`这一轮进行时你自己改的文件也算在内，请核对。Git 忽略的文件没有记录，不会改回。`}</div>
      </Confirm>
    ) : null;
  const undoNote = !diff?.can_undo && diff?.undo_note;
  const tell = feedback && <div role={feedback.tone === "success" ? "status" : "alert"} className="hm-tell" data-tone={feedback.tone}>{feedback.text}</div>;
  const scopes = (
    <Seg label={t`看哪些改动`} value={scope} options={[["all", t`整条对话`], ["turn", t`只看这一轮`]]} onPick={(v) => {
      setScope(v);
      setSelectedFileIdx(0);
    }} />
  );
  const moving = mergeMut.isPending || cleanMut.isPending; // until the list is up to date again
  const copyActions = inCopy && session && (
    <>
      <button type="button" className="btn sm danger" disabled={busy || moving} onClick={() => {
        setForceClean(false);
        confirm("clean");
      }}><Icon name="trash" className="xs" />{t`丢掉副本`}</button>
      {pending && <button type="button" className="btn sm primary" disabled={busy || moving} onClick={() => {
        setKeepDir(false);
        confirm("merge");
      }}><Icon name="check" className="xs" />{t`放回去`}</button>}
    </>
  );
  const undoButton = diff?.can_undo && session && (
    <button type="button" className="btn sm" disabled={planMut.isPending || confirmAction === "undo"} onClick={() => planMut.mutate()}><Icon name="undo" className="xs" />{t`撤销上轮`}</button>
  );
  const lines = <span className="diffn"><span className="p">+{totalAdded}</span><span className="m">-{totalRemoved}</span></span>;
  /** 还没有改动可列的时候，说一句为什么。 */
  const none = !session ? t`暂无关联会话。` : !bound ? t`这个对话没有绑定目录。` : shownQ.isLoading ? <><Spin /> {t`正在加载改动…`}</>
    : shownQ.isError ? <><b>{t`现在看不到改动`}</b><br />{shownQ.error.message}</> : files.length === 0 && !activeDiff ? (scope === "all" && committed ? t`改动已提交到分支 ${saved}` : t`没有改动文件。`) : undefined;
  const list = (
    <div className="hm-flist">
      {files.map((f, i) => <FileRow key={f.path} file={f} on={i === selectedFileIdx} onPick={() => setSelectedFileIdx(i)} />)}
      {shown?.clipped && <p className="hm-sub hm-warn">{t`改动太多，这里只列出一部分。`}</p>}
    </div>
  );
  /** 从步骤里点过来的那个文件。 */
  const lookAt = (path?: string) => {
    setTab("diff");
    const i = path ? files.findIndex((f) => f.path === path || f.path.endsWith(path) || cleanFileBasename(f.path) === cleanFileBasename(path)) : -1;
    if (i >= 0) setSelectedFileIdx(i);
  };

  if (mode === "tab")
    return (
      <div role="region" aria-label={t`代码改动`} data-diff-tab-panel className="hm-diff">
        <div className="hm-diff-top">
          <Icon name="branch" className="xs" />
          <span className="hm-diff-at"><b className="ell">{branchLabel}</b><span className="hm-sub ell" title={against}>{against}</span>{files.length > 0 && lines}</span>
          <span className="hm-acts">{session && bound && scopes}{undoButton}{copyActions}</span>
        </div>
        {(tell || confirmation) && <div className="hm-diff-say">{tell}{confirmation}</div>}
        <Notes diff={diff} undoNote={undoNote} />
        {none ? <p className="hm-note hm-pad">{none}</p> : (
          <div className="hm-diff-body">
            {list}
            <div className="hm-diff-text">{activeDiff ? <Text of={activeDiff} /> : <p className="hm-note">{t`这个文件改了什么没有列出来。`}</p>}</div>
          </div>
        )}
      </div>
    );

  const failedToo = commandSummary.failed > 0 ? t` / ${commandSummary.failed} 失败` : "";
  return (
    <aside role="region" aria-label={t`更改、来源与输出内容`} data-worktree-drawer className="hm-diff hm-drawer">
      <div className="hm-diff-top">
        <Seg tabs label={t`更改、来源与输出内容`} value={tab} options={[["diff", t`更改`, files.length], ["sources", t`来源`, sourceRuns.length], ["outputs", t`输出内容`, allAttachments.length]]} onPick={(v) => {
          setTab(v);
          setConfirmAction(null);
        }} />
        <span className="hm-sp" />
        <button type="button" className="ibtn sm" aria-label={t`关闭右侧面板`} title={t`关闭右侧面板`} onClick={onClose}><Icon name="x" /></button>
      </div>

      <div className="hm-drawer-body">
        {tell}
        {tab === "diff" ? (
          <>
            {session && bound && scopes}
            {none ? <p className="hm-note">{none}</p> : (
              <>
                <p className="hm-diff-at"><span className="hm-sub ell" title={against}>{branchLabel} {against}</span>{lines}</p>
                {list}
                {activeDiff && <Text of={activeDiff} />}
              </>
            )}
          </>
        ) : tab === "sources" ? (
          <>
            {session ? (
              <dl className="hm-kv">
                <Kv label={t`执行器`} value={HARNESS_DISPLAY[session.Harness]?.label || session.Harness} mark={<ExecutorLogo executor={session.Harness} size="xs" variant="glyph" />} />
                <Kv label={t`设备`} value={nodeName || session.NodeID || "—"} />
                <Kv label={t`模型`} value={session.Model || t`默认模型`} />
                <Kv label={t`推理强度`} value={session.Effort || t`默认`} />
                <Kv label={t`权限`} value={nameInEffect(session.PermissionMode, permissionActual)} />
                <Kv label={t`状态`} value={statusLabelZh(session.Status)} />
                <Kv label={t`目录`} value={(session.CWD === "." ? workDir : session.CWD) || t`未绑定`} />
                {session.WorktreePath && <Kv label={t`副本`} value={session.WorktreePath} />}
              </dl>
            ) : <p className="hm-note">{t`暂无关联会话。`}</p>}

            {toolRuns.length > 0 && (
              <section className="hm-sect">
                <h3>{t`引用与执行记录`}<span className="num">{toolRuns.length}</span></h3>
                <Steps steps={toolRuns} active={busy} live={false} thoughts onAll={() => {}} onOpenDiff={lookAt} />
              </section>
            )}

            {session?.CLIResumeCmd && (
              <section className="hm-sect">
                <h3>{t`终端接管命令`}</h3>
                {stopping ? <p className="hm-sub">{t`${stopping}停下以后，这里给出终端命令。`}</p> : (
                  <>
                    <WrappableCodeBlock code={session.CLIResumeCmd} language="bash" filename="resume" defaultWrap />
                    {session.CLIResumeCmd.includes(" node resume ") && <p className="hm-sub">{t`在「${nodeName || session.NodeID}」那台设备的终端里运行，会回到原来的目录接上这段对话，网页、飞书和定时任务从那时起不再往里写，直到你在这里点「交还给 Alex」。终端里不受 Alex 的目录授权限制。`}</p>}
                  </>
                )}
              </section>
            )}

            {session && (
              <details className="hm-sect">
                <summary>{t`工程标识`}</summary>
                <dl className="hm-kv">
                  <Kv label="Session" value={session.ID} />
                  {session.Tier && <Kv label="Tier" value={session.Tier} />}
                  {session.HandoffFromSessionID && <Kv label={t`交接来源`} value={session.HandoffFromSessionID} />}
                  <Kv label="PrefixHash" value={session.PrefixHash.slice(0, 12)} />
                  <Kv label="ToolsHash" value={session.ToolsHash.slice(0, 12)} />
                </dl>
              </details>
            )}
          </>
        ) : (
          <>
            <section className="hm-sect">
              <h3>{t`本会话产物汇总`}</h3>
              <p className="hm-sub">
                {[
                  t`${files.length} 个改动文件`,
                  commandSummary.total > 0 && t`命令 ${commandSummary.passed} 通过${failedToo}`,
                  allAttachments.length > 0 && t`${allAttachments.length} 个附件`,
                ].filter(Boolean).join(" · ")}
              </p>
              {files.length > 0 && <div className="hm-flist">{files.map((f) => <FileRow key={f.path} file={f} onPick={() => lookAt(f.path)} />)}</div>}
            </section>
            {allAttachments.length > 0
              ? <section className="hm-sect"><h3>{t`对话附件与媒体`}</h3><MessageAttachments attachments={allAttachments} align="start" /></section>
              : files.length === 0 && commandSummary.total === 0 && <p className="hm-note">{t`暂无生成的补丁或附件输出。`}</p>}
          </>
        )}
      </div>

      <div className="hm-drawer-foot">
        <Notes diff={diff} undoNote={undoNote} />
        {confirmation || (
          <div className="hm-diff-at">
            <span className="hm-sub">{diff && (!inCopy ? t`直接改在你的目录里` : pending ? t`改在一份副本里，还没放回你的目录` : t`没有要放回去的改动`)}</span>
            <span className="hm-acts">{undoButton}<button type="button" className="btn sm" onClick={onClose}>{t`关闭`}</button>{copyActions}</span>
          </div>
        )}
      </div>
    </aside>
  );
}

function FileRow({ file: f, on, onPick }: { file: { path: string; added: number; removed: number }; on?: boolean; onPick: () => void }) {
  return (
    <button type="button" className="hm-frow" aria-current={on || undefined} title={f.path} onClick={onPick}>
      <FileTypeIcon path={f.path} size={14} className="shrink-0" />
      <span className="ell">{cleanFileBasename(f.path)}</span>
      <span className="diffn"><span className="p">+{f.added}</span><span className="m">-{f.removed}</span></span>
    </button>
  );
}

function Text({ of }: { of: ParsedFileDiff }) {
  return (
    <section className="hm-diff-file" aria-label={of.path}>
      <h3 className="ell" title={of.path}>{of.path}</h3>
      <div className="alex-diff-scroll">
        <table className="alex-diff-table">
          <tbody>
            {of.lines.map((ln, i) => ln.kind === "hunk" ? <tr key={i} className="alex-diff-line is-hunk"><td colSpan={4}>{ln.text}</td></tr> : (
              <tr key={i} className={"alex-diff-line " + (ln.kind === "add" ? "is-add" : ln.kind === "del" ? "is-del" : "")}>
                <td className="alex-diff-ln">{ln.oldNo}</td>
                <td className="alex-diff-ln">{ln.newNo}</td>
                <td className="alex-diff-sign">{ln.sign}</td>
                <td className="alex-diff-code">{ln.text}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

/** 这些改动该怎么看：混了别人的，或者为什么不能撤。 */
function Notes({ diff, undoNote }: { diff?: WorktreeDiffResponse; undoNote?: string | false }) {
  if (!diff?.shared && !undoNote) return null;
  return (
    <div className="hm-diff-note hm-sub">
      {diff?.shared && <p className="hm-warn">{t`这期间别的对话也在这个目录里做事，下面可能混着它们改的文件。`}</p>}
      {undoNote && <p>{undoNote}</p>}
    </div>
  );
}

function Confirm({ tone, title, children, choice, act, busy, onAct, onCancel }: {
  tone: "working" | "danger";
  title: string;
  children: ReactNode;
  choice?: { label: string; on: boolean; set: (on: boolean) => void };
  act: string;
  busy: boolean;
  onAct: () => void;
  onCancel: () => void;
}) {
  return (
    <div className="hm-confirm" data-tone={tone}>
      <b>{title}</b>
      {children}
      <div className="hm-diff-at">
        {choice && <label><input type="checkbox" checked={choice.on} onChange={(e) => choice.set(e.target.checked)} /><span>{choice.label}</span></label>}
        <span className="hm-acts">
          <button type="button" className="btn sm" onClick={onCancel}>{t`取消`}</button>
          <button type="button" className={"btn sm " + (tone === "working" ? "primary" : "danger solid")} disabled={busy} onClick={onAct}>{act}</button>
        </span>
      </div>
    </div>
  );
}

function Names({ label, names }: { label: string; names: string[] }) {
  return (
    <div>
      <div>{label}</div>
      <ul className="hm-names">{names.map((name) => <li key={name}>{name}</li>)}</ul>
    </div>
  );
}

function Kv({ label, value, mark }: { label: string; value: string; mark?: ReactNode }) {
  return <div><dt>{label}</dt><dd title={value}>{mark}<span className="ell">{value}</span></dd></div>;
}
