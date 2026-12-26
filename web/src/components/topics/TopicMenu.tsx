import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState, type RefObject } from "react";
import { useLocation } from "wouter";
import { api, type Regrouped, type ThreadInfo, type Topic } from "@/api/client";
import { useThreadList } from "@/components/chat/useThreadPages";
import { lookFrom } from "@/components/home/left";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { usePhone } from "@/components/look/Look";
import { Head, Item, Line, Menu, Note, Seek } from "@/components/look/Menu";
import { onlyPath, useOnly } from "./only";
import { lastOf, takeBack, useRegroup } from "./useRegroup";

/** 不搜的时候先列这么多件。 */
const FIRST = 8;
type Frame = Pick<Parameters<typeof Menu>[0], "open" | "onClose" | "anchor">;

/** 从它开出来的也跟着走了，说一声几条。 */
const along = (words: string, { moved }: Regrouped) => (moved.length > 1 ? t`${words}，连同从它开出来的 ${moved.length - 1} 条` : words);

/** 一条对话归到哪件事，和这件事自己能怎么办。从哪一行点开的，都是这一张。 */
export function TopicMenu({ thread, topic, onDone, ...frame }: Frame & {
  /** 是哪条对话。只说一件事的时候没有。 */
  thread?: { id: string; title: string };
  topic?: Topic;
  /** 改成了，现在在哪件里。 */
  onDone?: (topic?: Topic) => void;
}) {
  const { open, onClose, anchor } = frame;
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const only = useOnly();
  const [step, setStep] = useState<"" | "file" | "merge" | "name">("");
  const regroup = useRegroup((at) => {
    onClose();
    onDone?.(at);
  });
  const { reset } = regroup;
  useLayoutEffect(() => {
    if (!open) return;
    setStep("");
    reset();
  }, [open, reset]);
  const { isPending: busy, error } = regroup;
  const wrong = error && <p role="alert" className="hm-note hm-bad">{error.message}</p>;

  if (step === "name" && topic) return <Rename key={step} {...frame} topic={topic} />;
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
      {thread && <Item icon="suites" name={t`归到哪件事…`} disabled={busy} onPick={() => setStep("file")} />}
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
      {was && <Line />}
      {was && <Item icon="undo" name={t`撤回上一次`} sub={was.did} onPick={() => {
        onClose();
        void takeBack(qc, was.change);
      }} />}
      {wrong}
    </Menu>
  );
}

/** 挑一件：好几条是一件事的只列一次，单独的一条也能挑。 */
function Pick({ title, note, busy, wrong, not, onPick, ...frame }: Frame & { title: string; note: string; busy: boolean; wrong: React.ReactNode; not: (th: ThreadInfo) => boolean; onPick: (id: string) => void }) {
  const phone = usePhone();
  const [query, setQuery] = useState("");
  const list = useThreadList(query, {}, frame.open);
  const all = new Map<string, ThreadInfo>();
  for (const th of list.rows) if (!not(th) && !all.has(th.topic?.id ?? th.ID)) all.set(th.topic?.id ?? th.ID, th);
  const shown = [...all].slice(0, list.words ? undefined : FIRST);
  return (
    <Menu {...frame} role="dialog" title={title} wide>
      <Note>{note}</Note>
      <Seek value={query} onChange={setQuery} placeholder={t`按标题或说过的话找`} first={!phone} />
      {list.words && list.failed && <p role="alert" className="hm-note">{t`说过的话现在搜不了，只按标题找了`}</p>}
      {shown.map(([id, th]) => <Item key={id} icon={th.topic ? "suites" : "chat"} name={th.topic?.title ?? list.activities.get(th.ID)?.title} sub={th.topic && t`${th.topic.n} 条对话`} disabled={busy} onPick={() => onPick(id)} />)}
      {list.words && list.more && <Item name={t`再找更早的`} disabled={list.busy} onPick={() => void list.next()} />}
      {!shown.length && list.current && !list.failed && <Note>{list.words ? t`没有匹配的对话` : t`没有别的对话了`}</Note>}
      {(!list.current && !list.failed || busy) && <p className="hm-note"><Spin /></p>}
      {wrong}
    </Menu>
  );
}

function Rename({ topic, ...frame }: Frame & { topic: Topic }) {
  const qc = useQueryClient();
  const [name, setName] = useState(topic.title);
  const rename = useMutation({
    mutationFn: () => api.changeThread(topic.id, { title: name.trim() }),
    onSuccess: () => {
      frame.onClose();
      for (const key of ["threads", "timeline", "thread"]) void qc.invalidateQueries({ queryKey: [key] });
    },
  });
  const can = !!name.trim() && name.trim() !== topic.title && !rename.isPending;
  return (
    <Menu {...frame} role="dialog" title={t`给这件事改名`} wide>
      <form onSubmit={(e) => {
        e.preventDefault();
        if (can) rename.mutate();
      }}>
        <div className="input-wrap hm-seek">
          <input data-first aria-label={t`名字`} value={name} maxLength={120} onFocus={(e) => e.target.select()} onChange={(e) => setName(e.target.value)} />
          <button type="submit" className="btn xs primary" disabled={!can}>{t`改名`}</button>
        </div>
      </form>
      {rename.isError && <p role="alert" className="hm-note hm-bad">{rename.error.message}</p>}
    </Menu>
  );
}

/** 气泡旁边的那个小按钮。选单要读对话的清单，点过才装上，免得每一行都带着一份。 */
export function TopicTool({ thread }: { thread: { id: string; title: string; topic?: Topic } }) {
  const button = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState<boolean>();
  const name = t`这条对话归到哪件事`;
  return (
    <>
      <button ref={button} type="button" className="companion-msg-icon-btn" aria-haspopup="menu" aria-expanded={!!open} aria-label={name} title={name} onClick={() => setOpen(!open)}><Icon name="suites" className="xs" /></button>
      {open !== undefined && <TopicMenu open={open} onClose={() => setOpen(false)} anchor={button as RefObject<HTMLElement | null>} thread={thread} topic={thread.topic} />}
    </>
  );
}
