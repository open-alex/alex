import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { GitBranch, Undo2 } from "lucide-react";
import { api, type SessionInfo, type UndoTurnResponse, type WorktreeDiffResponse } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Checkbox, Chips } from "@/components/kit/form";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Empty, Panel } from "@/components/kit/parts";
import { agreesTo, awaitsReturn, cleanFileBasename, copyStatus, onlyCommits } from "./chatUtils";
import { DiffTable, parseUnifiedDiff } from "./DiffLines";
import { FileRows, Lines } from "./FileRows";
import { formatBytes } from "./MediaAttachments";

export type Ask = "merge" | "clean" | "undo";

interface Props {
  /** The copy on show. An earlier one of the conversation has its own. */
  session: SessionInfo | null;
  threadId?: string;
  /** 这一轮还没做完，副本先不能动。 */
  busy?: boolean;
  /** The file that was pressed on the way here. */
  path?: string;
  /** What was asked for on the way here, still to be agreed to. */
  ask?: Ask | null;
}

/** What the conversation changed, file by file, and what can be done with it. */
export function ChangesView({ session, threadId, busy = false, path, ask = null }: Props) {
  const qc = useQueryClient();
  const [selectedFileIdx, setSelectedFileIdx] = useState(0);
  const [confirmAction, setConfirmAction] = useState<Ask | null>(ask === "undo" ? null : ask);
  const [scope, setScope] = useState<"all" | "turn">("all");
  const [forceClean, setForceClean] = useState(false);
  const [keepDir, setKeepDir] = useState(false);
  const [feedback, setFeedback] = useState<{ tone: "success" | "danger"; text: string } | null>(null);

  useEffect(() => {
    setScope("all");
    setForceClean(false);
    setKeepDir(false);
    setConfirmAction(ask === "undo" ? null : ask);
    setFeedback(null);
    if (!path) setSelectedFileIdx(0);
  }, [ask, path, session?.ID]);

  const bound = !!session?.CWD && session.CWD !== ".";
  const diffQ = useQuery({
    queryKey: ["worktree-diff", session?.ID],
    queryFn: () => api.worktreeDiff(session!.ID),
    enabled: bound,
    retry: false,
  });

  const turnQ = useQuery({
    queryKey: ["worktree-diff", session?.ID, "turn"],
    queryFn: () => api.worktreeDiff(session!.ID, "turn"),
    enabled: bound && scope === "turn",
    retry: false,
  });

  // What can be done with the changes goes by all of them, whichever are on show.
  const diff = diffQ.isError ? undefined : diffQ.data;
  const shownQ = scope === "turn" ? turnQ : diffQ;
  const shown = shownQ.isError ? undefined : shownQ.data;
  const files = shown?.files ?? [];

  // Select clicked file when jumping from conversation "已编辑 <file>" row
  useEffect(() => {
    if (!path || files.length === 0) return;
    const base = cleanFileBasename(path);
    const idx = files.findIndex(
      (f) => f.path === path || f.path.endsWith(path) || cleanFileBasename(f.path) === base,
    );
    if (idx >= 0) setSelectedFileIdx(idx);
  }, [path, files]);

  const invalidateThread = () => {
    if (threadId) void qc.invalidateQueries({ queryKey: ["thread", threadId] });
    void qc.invalidateQueries({ queryKey: ["threads"] });
    void qc.invalidateQueries({ queryKey: ["progress"] });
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
      setFeedback({ tone: "danger", text: t`未能应用到原目录。${e.message}` });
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

  const wantsUndo = ask === "undo" && !!session;
  useEffect(() => { if (wantsUndo) planMut.mutate(); }, [wantsUndo, session?.ID]); // eslint-disable-line react-hooks/exhaustive-deps

  const parsedDiffs = useMemo(
    () => parseUnifiedDiff(shown?.diff ?? ""),
    [shown?.diff],
  );
  const activeFile = files[selectedFileIdx] ?? files[0];
  const activeDiff = useMemo(() => {
    return parsedDiffs.find((p) => p.path === activeFile?.path);
  }, [parsedDiffs, activeFile]);

  const inCopy = !!diff?.isolated;
  const pending = awaitsReturn(diff);
  const commits = onlyCommits(diff);
  const theirs = diff?.repo_root || session?.CWD || "";
  const saved = inCopy && diff.saved_branch;
  const branchLabel = inCopy && pending ? copyStatus(diff) : saved || (inCopy ? t`副本` : diff?.branch || t`更改`);
  const committed = saved && !pending && !diff.losses?.length;
  const against = !shown ? "" : scope === "turn" ? t`和这一轮之前比` : inCopy ? (pending && !commits ? t`原目录 ${theirs}` : t`没有可应用的文件改动`) : shown.whole ? t`和这条对话动手之前比` : t`和这次动手之前比`;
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
  const confirmation = !diff || diff.read_only ? null :
    confirmAction === "merge" && inCopy && pending && !commits ? (
      <Confirm
        tone={less.length > 0 ? "danger" : "working"}
        title={nothingFits ? t`目前没有可应用的文件` : t`将文件改动应用到 ${theirs}？`}
        act={mergeMut.isPending ? t`正在应用…` : t`确认应用`}
        busy={busy || mergeMut.isPending || diffQ.isFetching || nothingFits}
        onAct={() => mergeMut.mutate()}
        onCancel={cancel}
        choice={copyGoes ? { label: t`应用后保留副本`, on: keepDir, set: setKeepDir } : undefined}
      >
        {!nothingFits && <Text block>
          {t`只更新原目录里的文件，不合并分支，也不会提交、推送或上线。你原有的文件要是被换掉或删掉，会先在设备上留一份。`}
          {copyGoes && !keepDir && t`应用后会删除副本。`}
        </Text>}
        {!nothingFits && !!diff?.ahead_count && <Text block>{t`副本里有 ${diff.ahead_count} 个提交，只带回内容，不带提交记录。`}</Text>}
        {less.length > 0 && <Names label={t`会从你的目录里删掉这 ${less.length} 个：`} names={less} />}
        {!!diff?.both?.length && <Names label={t`你的目录里也改过，改的不是同一处，会合到一起：`} names={diff.both} />}
        {merged.length > 0 && <Names label={t`你的目录里也改了同一处，会换成这条对话处理好的版本：`} names={merged} />}
        {anew.length > 0 && <Names label={t`你的目录里已经删掉了，会重新放一个：`} names={anew} />}
        {clash.length > 0 && <Names label={t`以下文件不会应用，原文件和副本都保留`} names={clash.map((name) => diff?.why?.[name] ? t`${name}：${diff.why[name]}` : name)} />}
        {clash.length > 0 && <Text block>{t`可以在原对话里处理冲突，再重新应用。`}</Text>}
        {copyGoes && !keepDir && goesWithIt}
      </Confirm>
    ) : confirmAction === "clean" && inCopy ? (
      <Confirm
        tone="danger"
        title={t`丢掉这份副本？`}
        act={cleanMut.isPending ? t`正在丢…` : t`确认丢掉`}
        busy={busy || cleanMut.isPending || diffQ.isFetching}
        onAct={() => cleanMut.mutate()}
        onCancel={cancel}
        choice={committed ? undefined : { label: t`同时丢弃副本独有的改动和提交`, on: forceClean, set: setForceClean }}
      >
        {saved && <Text block>{t`提交仍保留在分支 ${saved} 上。`}</Text>}
        {committed ? <Text block>{t`只删掉副本 ${diff.worktree_path}，你的目录不动。`}</Text> : <Text block>{t`会删掉 ${diff?.worktree_path ?? ""}，你的目录不动。副本独有的改动或提交会保留，除非勾选下方选项。`}</Text>}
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
        {diff?.isolated && <Text block>{t`只撤最后一轮。副本里更早几轮的改动不动。`}</Text>}
        {!!plan.back?.length && <Names label={t`改回这一轮之前的 ${plan.back.length} 个文件：`} names={plan.back} />}
        {!!plan.removed?.length && <Names label={t`这一轮新加、会删掉的 ${plan.removed.length} 个文件：`} names={plan.removed} />}
        {!!plan.kept?.length && <Names label={t`这一轮之前 Git 就忽略的 ${plan.kept.length} 个文件，不删：`} names={plan.kept} />}
        {!!plan.aside_files && <Text block>{t`删掉和改掉的 ${plan.aside_files} 个文件不会真的删除，现在的样子会留在设备上的 ${aside} 里，按原来的路径放着。`}</Text>}
        <Text block>{t`这一轮进行时你自己改的文件也算在内，请核对。Git 忽略的文件没有记录，不会改回。`}</Text>
      </Confirm>
    ) : null;
  const undoNote = !diff?.can_undo && diff?.undo_note;
  const moving = mergeMut.isPending || cleanMut.isPending; // until the list is up to date again
  const mine = inCopy && !diff.read_only && !!session;
  const undoes = !!diff?.can_undo && !diff.read_only && !!session;
  /** 还没有改动可列的时候，说一句为什么。 */
  const none = !session ? { title: t`暂无关联会话。` } : !bound ? { title: t`这个对话没有绑定目录。` } : shownQ.isLoading ? { title: t`正在加载改动…` }
    : shownQ.isError ? { title: t`现在看不到改动`, note: shownQ.error.message } : files.length === 0 && !activeDiff ? { title: scope === "all" && committed ? t`改动已提交到分支 ${saved}` : t`没有改动文件。` } : undefined;

  return (
    <Stack role="region" aria-label={t`代码改动`} data-diff-tab-panel className="kit min-h-0 flex-1">
      <Flex wrap className="min-h-12 shrink-0 gap-x-3 gap-y-1.5 border-b px-4 py-2 max-md:items-start">
        <GitBranch className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <Text strong clip>{branchLabel}</Text>
        <Text size="xs" tone="soft" clip title={against} className="max-md:basis-full max-md:order-last">{against}</Text>
        {files.length > 0 && <Lines added={totalAdded} removed={totalRemoved} />}
        <Grow />
        <Flex wrap className="gap-1.5">
          {session && bound && <Chips label={t`看哪些改动`} value={scope} onChange={(v) => {
            setConfirmAction(null);
            setScope(v);
            setSelectedFileIdx(0);
          }} of={[{ value: "all", label: t`整条对话` }, { value: "turn", label: t`只看这一轮` }]} />}
          {undoes && <Button variant="ghost" icon={<Undo2 />} disabled={planMut.isPending || confirmAction === "undo"} onClick={() => planMut.mutate()}>{t`撤销上轮`}</Button>}
          {mine && <Button variant="ghost" disabled={busy || moving} onClick={() => {
            setForceClean(false);
            confirm("clean");
          }}>{t`丢掉副本`}</Button>}
          {mine && pending && !commits && <Button disabled={busy || moving || diffQ.isFetching} onClick={() => {
            setScope("all");
            setKeepDir(false);
            confirm("merge");
          }}>{t`应用到原目录`}</Button>}
        </Flex>
      </Flex>
      {(feedback || confirmation) && <Stack className="max-h-[60%] shrink-0 gap-3 overflow-y-auto border-b p-4">
        {feedback && <Text block role={feedback.tone === "success" ? "status" : "alert"} tone={feedback.tone === "success" ? "ok" : "bad"}>{feedback.text}</Text>}
        {confirmation}
      </Stack>}
      <ChangeNotes diff={diff} undoNote={undoNote} className="border-b px-4 py-2" />
      {none ? <Stack className="flex-1 justify-center"><Empty {...none} /></Stack> : (
        <Flex className="min-h-0 flex-1 items-stretch gap-0 max-md:flex-col">
          <Stack className="w-60 shrink-0 overflow-y-auto border-r bg-pane p-2 max-md:max-h-40 max-md:w-full max-md:border-r-0 max-md:border-b">
            <FileRows files={files} at={selectedFileIdx} onPick={setSelectedFileIdx} />
            {shown?.clipped && <Text block size="xs" tone="warn" className="px-2 py-1.5">{t`改动太多，这里只列出一部分。`}</Text>}
          </Stack>
          <Stack className="min-h-0 flex-1 overflow-auto p-4">{activeDiff ? <DiffTable of={activeDiff} /> : <Text block tone="soft">{t`这个文件改了什么没有列出来。`}</Text>}</Stack>
        </Flex>
      )}
    </Stack>
  );
}

/** 这些改动该怎么看：混了别人的，或者为什么不能撤。 */
export function ChangeNotes({ diff, undoNote, className }: { diff?: WorktreeDiffResponse; undoNote?: string | false; className?: string }) {
  if (!diff?.shared && !undoNote) return null;
  return (
    <Stack className={className}>
      {diff?.shared && <Text block size="xs" tone="warn">{t`这期间别的对话也在这个目录里做事，下面可能混着它们改的文件。`}</Text>}
      {undoNote && <Text block size="xs" tone="soft">{undoNote}</Text>}
    </Stack>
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
    <Panel title={title} foot={<>
      {choice && <Flex as="label" className="text-sm"><Checkbox label={choice.label} checked={choice.on} onChange={choice.set} />{choice.label}</Flex>}
      <Grow />
      <Button variant="ghost" onClick={onCancel}>{t`取消`}</Button>
      <Button variant={tone === "working" ? "primary" : "destructive"} disabled={busy} onClick={onAct}>{act}</Button>
    </>}>
      <Stack className="gap-2 text-sm leading-6">{children}</Stack>
    </Panel>
  );
}

function Names({ label, names }: { label: string; names: string[] }) {
  return (
    <Stack>
      <Text block>{label}</Text>
      <Stack as="ul" className="max-h-40 overflow-y-auto">{names.map((name) => <Stack as="li" key={name}><Text mono className="break-all">{name}</Text></Stack>)}</Stack>
    </Stack>
  );
}
