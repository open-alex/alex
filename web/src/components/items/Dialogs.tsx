import { t } from "@lingui/core/macro";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { api, type MissionDetail, type ThreadInfo } from "@/api/client";
import { Button, Go } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { AreaField, CheckField, PickField, TextField } from "@/components/kit/form";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Code } from "@/components/kit/parts";
import { lines, useRefreshWork } from "@/components/MissionActions";
import { toast } from "@/components/shell/Toast";
import { locale } from "@/i18n";
import { useTextDraft } from "@/lib/composer";
import { missionDisplay, originalInstruction, useWorkStatus, waitForMission } from "@/lib/workStatus";

/* Everything that needs more than a press. What is typed is kept with its item: it is still there when the dialog is closed,
   another item is opened, or the page is loaded again. */

export interface Shared { onClose: () => void }
const Wrong = ({ error }: { error: Error | null | undefined }) => error ? <Text size="xs" tone="bad" role="alert" block>{error.message}</Text> : null;
const Two = ({ onClose, busy, children }: Shared & { busy?: boolean; children: React.ReactNode }) => <><Button size="md" disabled={busy} onClick={onClose}>{t`取消`}</Button>{children}</>;

/** Back to the conversation that made it, in his words. */
export function Say({ id, title, name, note, send, onClose }: Shared & { id: string; title: string; name: string; note: string; send: (words: string) => Promise<unknown> }) {
  const [words, setWords] = useTextDraft("item-say:" + id);
  const say = useMutation({ mutationFn: () => send(words.trim()), onSuccess: () => { setWords(""); toast(t`已送到原来的对话，这里会跟着变`); onClose(); } });
  return (
    <Dialog open onOpenChange={(v) => !v && onClose()} title={title} note={note} foot={<Two onClose={onClose}><Button size="md" variant="primary" disabled={!words.trim()} loading={say.isPending} onClick={() => say.mutate()}>{t`发送`}</Button></Two>}>
      <AreaField name={name} rows={4} value={words} readOnly={say.isPending} onChange={setWords} /><Wrong error={say.error} />
    </Dialog>
  );
}

const runDraft = (id: string) => "mission-run:" + id;
/** The next step, in a conversation of it or in a new one on a device and a directory of its project. */
export function Run({ data, disabled, repair, onClose }: Shared & { data: MissionDetail; disabled?: boolean; /** The last check did not pass: the words to have it checked again */ repair?: boolean }) {
  const { mission: m, threads, workspace } = data, refresh = useRefreshWork();
  const project = useQuery({ queryKey: ["projects"], queryFn: api.projects, retry: false }).data?.find((p) => p.id === workspace.project_id);
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data, wait = waitForMission(useWorkStatus().data, m.ID);
  const [words, setWords] = useTextDraft(runDraft(m.ID)), [target, setTarget] = useState(threads[0]?.ID ?? ""), [folder, setFolder] = useState("");
  const again = t`请在当前事项的原工作区复验上一次未通过的检查，回报结果和证据。不要提交或部署。`;
  const [filled, fill] = useState(false);
  if (repair && !filled) { fill(true); if (!words) setWords(again); }
  const current = threads.find((th) => th.ID === target), directory = project?.folders.find((f) => JSON.stringify(f) === folder), node = nodes?.find((n) => n.ID === directory?.node_id);
  // The Hub may have taken it although the answer was lost. The same words to the same place go out under the same number.
  const intent = useRef<{ key: string; id: string } | null>(null);
  const run = useMutation({
    mutationFn: () => {
      const payload = { instruction: words.trim(), thread_id: target || undefined, tier: target ? undefined : "default", node: target ? undefined : node?.Name, cwd: target ? undefined : directory?.path, resume: m.Status === "paused" };
      const key = JSON.stringify(payload);
      if (intent.current?.key !== key) intent.current = { key, id: Array.from(crypto.getRandomValues(new Uint32Array(4))).join("-") };
      return api.instructMission(m.ID, { ...payload, request_id: intent.current.id });
    },
    onSuccess: (res) => { intent.current = null; if (res.item.error) return; setWords(""); toast(t`已交给它接着做`); onClose(); },
    onSettled: () => refresh(),
  });
  const named = (th: ThreadInfo) => wait?.thread_id === th.ID && wait.commit && th.Title.includes(wait.commit) ? wait.title : th.Title;
  const busy = !!target && (!current || !["released", "idle"].includes(current.SlotState)), away = !target && !!folder && node?.Status !== "online";
  const where = (f: NonNullable<typeof project>["folders"][number]) => [project?.repositories?.find((r) => r.id === f.repository_id)?.alias, nodes?.find((n) => n.ID === f.node_id)?.Name || t`设备不可用`, f.path].filter(Boolean).join(" · ");
  return (
    <Dialog open onOpenChange={(v) => !v && onClose()} size="lg" title={t`交代下一步`} note={m.Status === "paused" ? t`已暂停，继续时将恢复派发` : target ? t`在原对话中执行` : t`执行时创建并关联对话`}
      foot={<Two onClose={onClose}><Button size="md" variant="primary" loading={run.isPending} disabled={!words.trim() || disabled || busy || away} onClick={() => run.mutate()}>{m.Status === "paused" ? t`恢复并执行` : disabled ? t`正在推进` : t`开始执行`}</Button></Two>}>
      <PickField name={t`执行对话`} value={target} onChange={setTarget} of={[...threads.map((th) => ({ value: th.ID, label: named(th) })), { value: "", label: t`新对话 · 默认档位` }]} note={busy && !disabled ? t`这条对话正在忙，等它空下来，或者换一条新对话。` : undefined} />
      {!target && !!project?.folders.length && <PickField name={t`执行目录`} value={folder} onChange={setFolder} of={[{ value: "", label: t`自动选择设备 · 项目的目录` }, ...project.folders.map((f) => ({ value: JSON.stringify(f), label: where(f) }))]} note={away ? t`这台设备不在线` : undefined} />}
      <AreaField name={t`下一步指令`} rows={4} value={words} disabled={run.isPending} onChange={setWords} placeholder={t`例如，复测上次失败的一步，给出结果和证据。`} />
      <Wrong error={run.error ?? (run.data?.item.error ? new Error(run.data.item.error) : null)} />
    </Dialog>
  );
}

const branchRef = (value: string) => { const b = value.trim(); return b.startsWith("refs/") ? b : (b.startsWith("origin/") ? "refs/remotes/" : "refs/heads/") + b; };
type Kind = "time" | "mission" | "confirmed" | "git" | "check";
/** Waiting costs nothing: no model runs until what it waits for is there. */
export function Wait({ id, thread, onClose, onDone }: Shared & { id: string; thread?: string; onDone: (receipt: string) => void }) {
  const progress = useWorkStatus().data, refresh = useRefreshWork();
  const [kind, setKind] = useState<Kind>("time"), [target, setTarget] = useState(""), [at, setAt] = useState(""), [commit, setCommit] = useState(""), [subject, setSubject] = useState("");
  const [branch, setBranch] = useState("main"), [check, setCheck] = useState("ci"), [instruction, setInstruction] = useTextDraft("mission-wait:" + id), [answerOnly, setAnswerOnly] = useState(false);
  const first = kind === "mission" || kind === "confirmed", list = useQuery({ queryKey: ["missions"], queryFn: api.missions, enabled: first });
  const wait = useMutation({
    mutationFn: () => api.controlMission(id, "wait", {
      kind: first ? "mission" : kind, instruction: instruction.trim(), answer_only: answerOnly, thread_id: thread,
      ...(kind === "time" ? { at: new Date(at).toISOString(), deadline: new Date(at).toISOString() } : first ? { mission_id: target, early: kind === "mission" }
        : kind === "git" ? { commit: commit.trim(), branch: branchRef(branch), subject: subject.trim() } : { check }),
    }),
    onSuccess: async ({ receipt }) => { setInstruction(""); onDone(receipt); onClose(); await refresh(); },
  });
  const valid = kind === "time" ? new Date(at).getTime() > Date.now() : first ? !!target : kind === "check" ? !!check.trim() : commit.trim().length >= 7 && !!branch.trim();
  return (
    <Dialog open onOpenChange={(v) => !v && onClose()} title={t`等条件再开始`} note={t`等待时不调用模型。到点或条件满足后，继续推进原事项。`} foot={<Two onClose={onClose}><Button size="md" variant="primary" disabled={!valid || !instruction.trim()} loading={wait.isPending} onClick={() => wait.mutate()}>{t`登记等待`}</Button></Two>}>
      <PickField name={t`等什么`} value={kind} onChange={(v) => setKind(v as Kind)} note={kind !== "time" ? t`每 60 秒检查一次。一小时仍未满足时询问你，条件先满足则自动继续。` : undefined} of={[{ value: "time", label: t`到指定时间` }, { value: "mission", label: t`另一个事项做完` }, { value: "confirmed", label: t`我确认另一个事项做完` }, { value: "git", label: t`提交进入指定分支` }, { value: "check", label: t`项目检查通过` }]} />
      {kind === "time" && <TextField name={t`本地时间`} type="datetime-local" value={at} onChange={setAt} />}
      {first && <PickField name={t`前置事项`} value={target || undefined} onChange={setTarget} placeholder={t`选择另一事项`} of={(list.data ?? []).filter((m) => m.ID !== id && m.Status !== "archived").map((m) => ({ value: m.ID, label: missionDisplay(m, progress).title }))} />}
      {kind === "git" && <><TextField name={t`改动名称（可选）`} value={subject} onChange={setSubject} placeholder={t`留空时从仓库读取提交说明`} /><TextField name={t`提交编号`} value={commit} onChange={setCommit} /><TextField name={t`目标分支`} value={branch} onChange={setBranch} placeholder={t`例如 main 或 origin/main`} /></>}
      {kind === "check" && <TextField name={t`设备已登记的检查名`} value={check} onChange={setCheck} />}
      <AreaField name={t`满足后做什么`} value={instruction} onChange={setInstruction} placeholder={t`例如，验证新版本的手机界面并回报结果。`} />
      <CheckField name={t`到时只查看和回答，不改文件`} checked={answerOnly} onChange={setAnswerOnly} />
      <Wrong error={wait.error ?? list.error} />
    </Dialog>
  );
}

/** A new version of the goal. The one before stays, and what was ticked off has to be looked at again. */
export function Revise({ data, onClose }: Shared & { data: MissionDetail }) {
  const id = data.mission.ID, now = data.revisions?.at(-1), refresh = useRefreshWork();
  const [goal, setGoal] = useTextDraft("mission-goal:" + id), [reason, setReason] = useTextDraft("mission-why:" + id), [checks, setChecks] = useTextDraft("mission-checks:" + id), [own, setOwn] = useState(!!checks);
  const shown = own ? checks : now?.Milestones?.join("\n") ?? "";
  const revise = useMutation({
    mutationFn: () => api.reviseMission(id, goal.trim() || now?.Goal || "", reason.trim() || t`调整目标`, own ? lines(checks) : now?.Milestones ?? [], now?.Constraints ?? []),
    onSuccess: async () => { setGoal(""); setReason(""); setChecks(""); toast(t`已保存为新的一版`); onClose(); await refresh(); },
  });
  return (
    <Dialog open onOpenChange={(v) => !v && onClose()} size="lg" title={t`调整目标`} note={t`保留原目标和约束。保存新版本后需要重新确认验收条件。`} foot={<Two onClose={onClose}><Button size="md" variant="primary" loading={revise.isPending} disabled={!goal.trim() && !(own && checks.trim() !== (now?.Milestones ?? []).join("\n"))} onClick={() => revise.mutate()}>{t`保存新版本`}</Button></Two>}>
      <AreaField name={t`新目标`} aria-label={t`修订后的目标描述`} rows={4} placeholder={now?.Goal} value={goal} onChange={setGoal} note={t`留空就沿用现在的目标`} />
      <AreaField name={t`验收条件（每行一条）`} rows={4} value={shown} onChange={(v) => { setOwn(true); setChecks(v); }} />
      <TextField name={t`修订原因`} value={reason} onChange={setReason} placeholder={t`修订原因`} />
      <Wrong error={revise.error} />
    </Dialog>
  );
}
export function Versions({ data, first, onClose }: Shared & { data: MissionDetail; /** The first goal of something that only waits is a commit. This says it in words */ first?: string }) {
  return (
    <Dialog open onOpenChange={(v) => !v && onClose()} size="lg" title={t`历史版本`} note={t`目标每改一次就多一版，旧的都留着。`}>
      <Stack as="section" aria-label={t`修订历史`} className="divide-y">
        {[...data.revisions ?? []].reverse().map((r) => (
          <Stack key={r.ID} className="gap-1 py-3 first:pt-0">
            <Flex wrap><Text strong>{t`第 ${r.RevisionNo} 版`}</Text><Text size="xs" tone="soft">{new Date(r.CreatedAt).toLocaleString(locale)} · {r.AuthorID.startsWith("owner") ? t`本人` : r.AuthorID}</Text><Grow /><Text size="xs" tone="soft">{r.Reason === "initial mission creation" ? t`创建事项` : r.Reason}</Text></Flex>
            <Text block className="leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]">{r.RevisionNo === 1 && first ? first : originalInstruction(r.Goal)}</Text>
            {!!r.Constraints?.length && <Text size="xs" tone="soft" block>{t`约束　${r.Constraints.join(" · ")}`}</Text>}
            {!!r.Milestones?.length && <Text size="xs" tone="soft" block>{t`验收　${r.Milestones.join(" · ")}`}</Text>}
          </Stack>
        ))}
      </Stack>
    </Dialog>
  );
}

/** Where it belongs. Nothing starts and nothing is said by it. */
export function Belong({ data, onClose }: Shared & { data: MissionDetail }) {
  const { mission: m, workspace } = data, refresh = useRefreshWork(), projects = useQuery({ queryKey: ["projects"], queryFn: api.projects, retry: false });
  const [to, setTo] = useState(workspace.project_id);
  const save = useMutation({ mutationFn: () => api.changeMission(m.ID, m.CurrentRevisionNo, { project_id: to }), onSuccess: async () => { toast(to ? t`已换到「${projects.data?.find((p) => p.id === to)?.name ?? ""}」` : t`已移出项目`); onClose(); await refresh(); } });
  return (
    <Dialog open onOpenChange={(v) => !v && onClose()} size="sm" title={t`选择所属项目`} note={t`只调整归属，不会启动任务或发送消息。`} foot={<><Go to="/projects" size="md">{t`管理项目`}</Go><Grow /><Button size="md" variant="primary" disabled={to === workspace.project_id} loading={save.isPending} onClick={() => save.mutate()}>{t`保存归属`}</Button></>}>
      <PickField name={t`所属项目`} value={to} onChange={setTo} of={[{ value: "", label: t`独立事项` }, ...(projects.data ?? []).map((p) => ({ value: p.id, label: p.name }))]} /><Wrong error={save.error ?? projects.error} />
    </Dialog>
  );
}
export function Link({ data, onClose }: Shared & { data: MissionDetail }) {
  const refresh = useRefreshWork(), chats = useQuery({ queryKey: ["threads"], queryFn: api.threads }), [choice, setChoice] = useState("");
  const free = chats.data?.filter((th) => !th.MissionID && ["released", "idle"].includes(th.SlotState)) ?? [];
  const link = useMutation({ mutationFn: () => api.linkMission(data.mission.ID, choice), onSuccess: async () => { toast(t`已关联`); onClose(); await refresh(); } });
  return (
    <Dialog open onOpenChange={(v) => !v && onClose()} title={t`关联已有对话`} note={t`只调整归属，不会启动任务或发送消息。`} foot={<Two onClose={onClose}><Button size="md" variant="primary" disabled={!choice} loading={link.isPending} onClick={() => link.mutate()}>{t`确认关联`}</Button></Two>}>
      <PickField name={t`可关联对话`} value={choice || undefined} onChange={setChoice} disabled={!free.length} placeholder={free.length ? t`选择空闲对话` : t`暂无空闲且未关联的对话`} of={free.map((th) => ({ value: th.ID, label: th.Title || t`没有标题` }))} /><Wrong error={link.error ?? chats.error} />
    </Dialog>
  );
}
export function Rename({ id, title, onClose, onDone }: Shared & { id: string; title: string; onDone: () => Promise<unknown> }) {
  const [name, setName] = useState(title);
  const save = useMutation({ mutationFn: () => api.changeResult(id, { title: name.trim() }), onSuccess: async () => { onClose(); await onDone(); } });
  return (
    <Dialog open onOpenChange={(v) => !v && onClose()} size="sm" title={t`改名`} foot={<Two onClose={onClose}><Button size="md" variant="primary" disabled={!name.trim()} loading={save.isPending} onClick={() => save.mutate()}>{t`保存`}</Button></Two>}>
      <TextField name={t`事项名称`} maxLength={60} value={name} onChange={setName} onKeyDown={(e) => { if (e.key === "Enter" && !e.nativeEvent.isComposing && name.trim()) save.mutate(); }} /><Wrong error={save.error} />
    </Dialog>
  );
}
export const Raw = ({ data, onClose }: Shared & { data: MissionDetail }) => (
  <Dialog open onOpenChange={(v) => !v && onClose()} size="lg" title={t`原始状态 JSON`} note={t`排查问题时用，只读。`}><Code label={t`原始状态 JSON`}>{JSON.stringify(data.mission.Ledger, null, 2)}</Code></Dialog>
);
