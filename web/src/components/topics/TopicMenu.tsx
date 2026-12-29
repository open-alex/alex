import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { Archive, ArchiveRestore, Bookmark } from "lucide-react";
import { useLayoutEffect, useRef, useState, type RefObject } from "react";
import { useLocation } from "wouter";
import { api, type Regrouped, type ThreadInfo, type Topic } from "@/api/client";
import { useThreadList } from "@/components/chat/useThreadPages";
import { lookFrom } from "@/components/home/left";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { usePhone } from "@/components/look/Look";
import { Head, Item, Line, Menu, Note, Seek } from "@/components/look/Menu";
import { toast } from "@/components/shell/Toast";
import { useWorkStatus } from "@/lib/workStatus";
import { TopicNotes } from "./TopicNotes";
import { onlyPath, useOnly } from "./only";
import { lastOf, takeBack, useRegroup } from "./useRegroup";

/** 不搜的时候先列这么多件。 */
const FIRST = 8;
type Frame = Pick<Parameters<typeof Menu>[0], "open" | "onClose" | "anchor">;

/** 从它开出来的也跟着走了，说一声几条。 */
const along = (words: string, { moved }: Regrouped) => (moved.length > 1 ? t`${words}，连同从它开出来的 ${moved.length - 1} 条` : words);

/** 归档，或者取回来。说一声，旁边就能反悔。 */
async function putAway(qc: QueryClient, thread: { id: string; title: string }, archived: boolean, undo = true) {
  await api.changeThread(thread.id, { archived });
  toast(archived ? t`归档了《${thread.title}》` : t`取回了《${thread.title}》`, undo ? { act: { name: t`撤回`, run: () => putAway(qc, thread, !archived, false).catch((e: Error) => toast(e.message, { bad: true })) } } : {});
  for (const key of ["threads", "thread", "progress"]) void qc.invalidateQueries({ queryKey: [key] });
}

/** 一条对话能怎么办，归到哪件事，和这件事自己能怎么办。从哪一行点开的，都是这一张。 */
export function TopicMenu({ thread, topic, own, onDone, ...frame }: Frame & {
  /** 是哪条对话。只说一件事的时候没有。 */
  thread?: { id: string; title: string; no_matter?: boolean };
  topic?: Topic;
  /** 说的是这条对话自己，也能改名、复制编号。知道它归档了没有，才能归档、取回。时间线上一句话的旁边没有。 */
  own?: { archived?: boolean; handover?: boolean; pinned?: boolean; /** 左栏里才能置顶 */ onPin?: () => void; /** 左栏里才能改归在哪个项目，now 是现在的 */ filing?: { now?: ThreadInfo["project"] } };
  /** 改成了，现在在哪件里。 */
  onDone?: (topic?: Topic) => void;
}) {
  const { open, onClose, anchor } = frame;
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const only = useOnly();
  const canKeep = useWorkStatus(false).data?.can_answer && !thread?.no_matter && !own?.archived;
  const noteSource = thread?.id ?? topic?.id;
  const [step, setStep] = useState<"" | "file" | "merge" | "name" | "title" | "notes" | "project">("");
  const regroup = useRegroup((at) => {
    onClose();
    onDone?.(at);
  });
  const change = useMutation({ mutationFn: (act: () => Promise<unknown>) => act(), onSuccess: onClose });
  const { reset } = regroup, { reset: again } = change;
  useLayoutEffect(() => {
    if (!open) return;
    setStep("");
    reset();
    again();
  }, [open, reset, again]);
  const busy = regroup.isPending || change.isPending, error = regroup.error ?? change.error;
  const wrong = error && <p role="alert" className="hm-note hm-bad">{error.message}</p>;

  if (open && step === "notes" && canKeep && noteSource)
    return <TopicNotes key={noteSource} thread={noteSource} title={topic?.title ?? thread?.title ?? ""} close={onClose} />;
  if (step === "name" && topic) return <Rename key={step} {...frame} title={t`给这件事改名`} label={t`名字`} id={topic.id} was={topic.title} />;
  if (step === "title" && thread) return <Rename key={step} {...frame} title={t`给这条对话改名`} label={t`对话名字`} id={thread.id} was={thread.title} />;
  if (step === "project" && thread && own?.filing) return <Filing key={step} {...frame} thread={thread} now={own.filing.now} />;
  if (step === "merge" && topic)
    return (
      <Pick key={step} {...frame} title={t`和哪件合成一件`} note={t`《${topic.title}》整件并过去，以后用选中那件的名字。`} busy={busy} wrong={wrong} not={(th) => th.topic?.id === topic.id}
        onPick={(into) => regroup.mutate({ act: () => api.mergeTopic(topic.id, into), did: (res) => t`合成一件了，叫《${res.topic?.title ?? ""}》` })} />
    );
  if (step === "file" && thread)
    return (
      <Pick key={step} {...frame} title={t`归到哪件事`} note={t`从《${thread.title}》开出来的对话跟着一起过去。`} busy={busy} wrong={wrong} not={(th) => th.ID === thread.id || (!!topic && th.topic?.id === topic.id)}
        onPick={(into) => regroup.mutate({ act: () => api.fileThread(thread.id, into), did: (res) => along(t`归到《${res.topic?.title ?? ""}》了`, res) })} />
    );
  const was = lastOf(thread?.id, topic?.id);
  return (
    <Menu key="acts" {...frame} title={thread?.title ?? topic?.title ?? ""}>
      {thread && own && <Item icon="edit" name={t`改名…`} disabled={busy} onPick={() => setStep("title")} />}
      {own?.onPin && <Item icon="pin" name={own.pinned ? t`取消置顶` : t`置顶`} disabled={busy} onPick={() => {
        onClose();
        own.onPin!();
      }} />}
      {thread && own?.archived !== undefined && <Item icon={own.archived ? <ArchiveRestore className="i sm" aria-hidden="true" /> : <Archive className="i sm" aria-hidden="true" />} name={own.archived ? t`取回` : t`归档`} disabled={busy} onPick={() => change.mutate(() => putAway(qc, thread, !own.archived))} />}
      {thread && own && <Item icon="copy" name={t`复制对话 ID`} onPick={() => change.mutate(() => navigator.clipboard.writeText(thread.id).then(() => toast(t`已复制 ID`)))} />}
      {thread && own?.handover && <Item icon="term" name={t`终端接管`} disabled={busy} onPick={() => change.mutate(async () => {
        await api.detachThread(thread.id, "owner took over CLI from Web ADE");
        for (const key of ["threads", "thread", "status"]) void qc.invalidateQueries({ queryKey: [key] });
        navigate("/c/" + thread.id);
      })} />}
      {thread && own?.filing && <Item icon="folder" name={t`归到项目…`} sub={own.filing.now && (own.filing.now.by === "alex" ? t`${own.filing.now.name}，Alex 归的` : own.filing.now.name)} disabled={busy} onPick={() => setStep("project")} />}
      {thread && !thread.no_matter && own && <Line />}
      {thread && !thread.no_matter && <Item icon="suites" name={t`归到哪件事…`} disabled={busy} onPick={() => setStep("file")} />}
      {thread && topic && <Item icon="branch" name={t`不是一件事`} sub={t`从《${topic.title}》里拿出来`} disabled={busy} onPick={() => regroup.mutate({ act: () => api.splitThread(thread.id), did: (res) => along(t`从《${topic.title}》里拿出来了`, res) })} />}
      {thread && topic && <Line />}
      {thread && topic && <Head>{t`《${topic.title}》 · ${topic.n} 条`}</Head>}
      {topic && !only && <Item icon="search" name={t`只看这件事`} data-only-this onPick={() => {
        onClose();
        lookFrom(topic.id, anchor.current ?? undefined);
        navigate(onlyPath(topic.id));
      }} />}
      {topic && <Item icon="context" name={t`和别的合成一件…`} disabled={busy} onPick={() => setStep("merge")} />}
      {topic && <Item icon="edit" name={t`给这件事改名…`} disabled={busy} onPick={() => setStep("name")} />}
      {canKeep && noteSource && <Item icon={<Bookmark className="i sm" aria-hidden="true" />} name={t`决定与经验`} disabled={busy} onPick={() => setStep("notes")} />}
      {was && <Line />}
      {was && <Item icon="undo" name={t`撤回上一次`} sub={was.did} onPick={() => {
        onClose();
        void takeBack(qc, was.change);
      }} />}
      {wrong}
    </Menu>
  );
}

/** 列在哪个项目下面。改完说一声，旁边就能反悔。 */
async function fileIn(qc: QueryClient, thread: { id: string; title: string }, to: string, name: string, was?: { id: string; name: string }) {
  await api.fileInProject(thread.id, to);
  toast(to ? t`《${thread.title}》归到「${name}」了` : t`《${thread.title}》不归项目了`, {
    act: { name: t`撤回`, run: () => fileIn(qc, thread, was?.id ?? "", was?.name ?? "", to ? { id: to, name } : undefined).catch((e: Error) => toast(e.message, { bad: true })) },
  });
  void qc.invalidateQueries({ queryKey: ["threads"] });
}

function Filing({ thread, now, ...frame }: Frame & { thread: { id: string; title: string }; now?: ThreadInfo["project"] }) {
  const qc = useQueryClient();
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects });
  const file = useMutation({ mutationFn: ({ to, name }: { to: string; name: string }) => fileIn(qc, thread, to, name, now), onSuccess: frame.onClose });
  const error = file.error ?? projects.error;
  return (
    <Menu {...frame} title={t`归到项目`}>
      <Note>{now?.by === "alex" ? t`Alex 按内容归到了「${now.name}」。只影响列在哪里，不换目录和会话。` : t`只影响列在哪里，不换目录和会话。`}</Note>
      {projects.data?.map((p) => <Item key={p.id} icon="folder" name={p.name} on={p.id === now?.id} disabled={file.isPending} onPick={() => (p.id === now?.id ? frame.onClose() : file.mutate({ to: p.id, name: p.name }))} />)}
      {projects.data?.length === 0 && <Note>{t`还没有项目`}</Note>}
      {projects.isPending && <p className="hm-note"><Spin /></p>}
      <Line />
      <Item icon="x" name={t`不归项目`} on={!now} disabled={file.isPending} onPick={() => (now ? file.mutate({ to: "", name: "" }) : frame.onClose())} />
      {error && <p role="alert" className="hm-note hm-bad">{error.message}</p>}
    </Menu>
  );
}

/** 挑一件：好几条是一件事的只列一次，单独的一条也能挑。 */
function Pick({ title, note, busy, wrong, not, onPick, ...frame }: Frame & { title: string; note: string; busy: boolean; wrong: React.ReactNode; not: (th: ThreadInfo) => boolean; onPick: (id: string) => void }) {
  const phone = usePhone();
  const [query, setQuery] = useState("");
  const list = useThreadList(query, {}, frame.open);
  const all = new Map<string, ThreadInfo>();
  for (const th of list.rows) if (!th.no_matter && !not(th) && !all.has(th.topic?.id ?? th.ID)) all.set(th.topic?.id ?? th.ID, th);
  const shown = [...all].slice(0, list.words ? undefined : FIRST);
  return (
    <Menu {...frame} role="dialog" title={title} wide>
      <Note>{note}</Note>
      <Seek value={query} onChange={setQuery} placeholder={t`按标题或说过的话找`} first={!phone} />
      {list.words && list.failed && <p role="alert" className="hm-note">{t`说过的话现在搜不了，只按标题找了`}</p>}
      {shown.map(([id, th]) => <Item key={id} icon={th.topic ? "suites" : "chat"} name={th.topic?.title ?? list.activities.get(th.ID)?.title} sub={th.topic && t`${th.topic.n} 条对话`} disabled={busy} onPick={() => onPick(id)} />)}
      {!list.words && all.size > FIRST && <Note>{t`先列最近的 ${FIRST} 件，别的在上面搜`}</Note>}
      {list.words && list.more && <Item name={t`再找更早的`} disabled={list.busy} onPick={() => void list.next()} />}
      {!shown.length && list.current && !list.failed && <Note>{list.words ? t`没有匹配的对话` : t`没有别的对话了`}</Note>}
      {(!list.current && !list.failed || busy) && <p className="hm-note"><Spin /></p>}
      {wrong}
    </Menu>
  );
}

/** label 是那一格叫什么，was 是现在的名字。 */
function Rename({ title, label, id, was, ...frame }: Frame & { title: string; label: string; id: string; was: string }) {
  const qc = useQueryClient();
  const [name, setName] = useState(was);
  const rename = useMutation({
    mutationFn: () => api.changeThread(id, { title: name.trim() }),
    onSuccess: () => {
      frame.onClose();
      for (const key of ["threads", "timeline", "thread", "progress"]) void qc.invalidateQueries({ queryKey: [key] });
    },
  });
  const can = !!name.trim() && name.trim() !== was && !rename.isPending;
  return (
    <Menu {...frame} role="dialog" title={title} wide>
      <form onSubmit={(e) => {
        e.preventDefault();
        if (can) rename.mutate();
      }}>
        <div className="input-wrap hm-seek">
          <input data-first aria-label={label} value={name} maxLength={200} onFocus={(e) => e.target.select()} onChange={(e) => setName(e.target.value)} />
          <button type="submit" className="btn xs primary" disabled={!can}>{t`改名`}</button>
        </div>
      </form>
      {rename.isError && <p role="alert" className="hm-note hm-bad">{rename.error.message}</p>}
    </Menu>
  );
}

/** 气泡旁边的那个小按钮。选单要读对话的清单，点过才装上，免得每一行都带着一份。 */
export function TopicTool({ thread }: { thread: { id: string; title: string; topic?: Topic; no_matter?: boolean } }) {
  const button = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState<boolean>();
  const name = t`这条对话归到哪件事`;
  if (thread.no_matter) return null;
  return (
    <>
      <button ref={button} type="button" className="companion-msg-icon-btn" aria-haspopup="menu" aria-expanded={!!open} aria-label={name} title={name} onClick={() => setOpen(!open)}><Icon name="suites" className="xs" /></button>
      {open !== undefined && <TopicMenu open={open} onClose={() => setOpen(false)} anchor={button as RefObject<HTMLElement | null>} thread={thread} topic={thread.topic} />}
    </>
  );
}
