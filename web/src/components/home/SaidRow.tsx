import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { createContext, memo, useContext, useState } from "react";
import { Link, useLocation } from "wouter";
import { api, type RouteRecord, type TimelineRow, type WaitingWords } from "@/api/client";
import { ChannelLogo } from "@/components/brand/ProductLogo";
import { extractDeltaBlock } from "@/components/chat/chatUtils";
import { Copy, SaidBubble, Tool } from "@/components/home/Bubble";
import { Line } from "@/components/home/Line";
import { MoveMenu } from "@/components/home/MoveMenu";
import { Icon } from "@/components/look/Icon";
import { TopicTool } from "@/components/topics/TopicMenu";
import { TopicName } from "@/components/topics/TopicName";
import { locale } from "@/i18n";
import type { Quoted } from "@/lib/choice";
import { routeExplanation, routedBy } from "@/lib/routes";

/** 日子写在分隔的那一行上，每一行只写钟点。 */
export const hourOf = (at: string) => new Date(at).toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" });

/** 从哪儿说的。 */
export function From({ from }: { from?: TimelineRow["from"] }) {
  const entry = from?.entry ?? "web";
  const name = entry === "feishu" ? (from?.bot ? t`飞书 · ${from.bot}` : t`飞书`) : entry === "domain" ? t`域名` : t`网页`;
  return (
    <span data-from={entry} className="hm-from">
      {entry === "feishu" ? <span className="hm-fs"><ChannelLogo channel="feishu" size="xs" variant="glyph" /></span> : <Icon name="globe" className="xs" />}
      {name}
    </span>
  );
}

export function WhyHere({ route }: { route: RouteRecord }) {
  const [open, setOpen] = useState(false);
  if (!route.classification) return null;
  return <>
    <button type="button" className="hm-to" aria-expanded={open} onClick={() => setOpen(!open)}>{t`为什么到这里`}</button>
    {open && <span data-classification className="order-last basis-full text-right text-balance break-words">{routeExplanation(route)}</span>}
  </>;
}

/** 刚过去的话，「换」一直在；早先的、答案就在下面的，指到这一行才出来。 */
const FRESH = 120_000;

/** 本人说的一句，下面写着从哪儿说的、归到了哪件事。 */
export const SaidRow = memo(function SaidRow({ row, latest, answered, onPutBack, onQuote, onAsked }: {
  row: TimelineRow;
  /** 这件事他最后说的就是这句，点开就是对话现在的样子；更早的点开停在那一句。 */
  latest: boolean;
  /** 紧挨着的下一行就是它的回答。 */
  answered: boolean;
  onPutBack: (row: TimelineRow) => void;
  onQuote: (it: Quoted) => void;
  onAsked: (id: string) => boolean;
}) {
  const [, navigate] = useLocation();
  if (row.state === "apart") return <Moved words={row} />;
  const { route, thread, quote, also } = row;
  const clean = extractDeltaBlock(row.text).clean;
  const kept = !!row.words && (row.state === "queued" || row.state === "unsent");
  const by = route && routedBy(route.picked ? "owner" : route.by);
  const at = hourOf(row.at);
  return (
    <SaidBubble text={row.text} files={row.attachments} at={at} pending={!kept ? undefined : row.state === "unsent" ? "rejected" : "queued_offline"}
      quote={quote && { who: quote.kind === "said" ? t`你说的` : quote.thread.title, text: quote.text }}
      onQuote={quote && (() => onAsked(quote.id) || navigate(`/c/${quote.thread.id}?reply=${encodeURIComponent(quote.id)}`))}
      tools={clean && (
        <>
          {!row.words && !also && <Tool icon="reply" label={t`引用这句`} onClick={() => onQuote({ id: row.id, who: t`你说的`, text: clean.slice(0, 80), thread })} />}
          <Tool icon="edit" label={t`改了重发`} onClick={() => onPutBack(row)} />
          <Copy text={clean} label={t`复制这句话`} />
          <TopicTool thread={thread} />
        </>
      )}>
      {kept && <Kept id={row.words!} at={row.state === "unsent" ? "unsent" : row.sending ? "sending" : "held"} note={row.note ?? ""} why={row.decision} now={row.now} stopNext={row.stop_next} apart={row.apart} auto={row.auto} onDropped={() => onPutBack(row)} />}
      <div className={"hm-go" + (answered && Date.now() - Date.parse(row.at) > FRESH ? " is-quiet" : "")}>
        <From from={row.from} />
        <time dateTime={row.at}>{at}</time>
        <span data-goes-to className="hm-dot" title={[route?.why, by].filter(Boolean).join(" · ") || undefined}>
          {also ? t`第一件` : !route ? t`说在` : (route.picked || route.choice) === "say_new" ? t`新开` : t`归到`}
          <Link href={`/c/${thread.id}${latest ? "" : `?reply=${encodeURIComponent(row.id)}`}`} className="hm-to" title={t`打开《${thread.title}》`}><span className="ell">{thread.title}</span></Link>
        </span>
        <TopicName of={thread} />
        {!kept && row.state === "queued" && row.note && <span role="status" className="hm-st">{row.note}</span>}
        {route && <WhyHere route={route} />}
        {route?.movable && <MoveMenu route={route} threadId={thread.id} />}
      </div>
      {also && (
        <div className="hm-go">
          <span data-goes-to>
            {t`第二件`}
            <Link href={`/c/${also.thread.id}?reply=${encodeURIComponent(also.id)}`} className="hm-to" title={t`打开《${also.thread.title}》`}><span className="ell">{also.thread.title}</span></Link>
          </span>
          <TopicName of={also.thread} />
          {also.route.movable && <MoveMenu route={also.route} threadId={also.thread.id} />}
        </div>
      )}
    </SaidBubble>
  );
});

/** 他停下或接到终端去的，后面没有别的行说这件事。 */
export const Stopped = ({ row, onGoOn }: { row: TimelineRow; onGoOn: (thread: string) => void }) => (
  <Line icon="stop" data-halted="">
    <span>{row.note || t`你停下了`}</span>
    {!row.note && <button type="button" className="companion-msg-system-link" onClick={() => onGoOn(row.thread.id)}>{t`接着做`}</button>}
  </Line>
);

export function Moved({ words }: { words: Pick<WaitingWords, "moved_to" | "moved_title" | "decision"> }) {
  const { moved_to: to, moved_title: title, decision } = words;
  if (!to) return null;
  return (
    <div className="hm-go">
      <Link href={`/c/${to}`} data-moved-to={to} className="hm-to" title={decision}>
        <span className="ell">{title || t`未命名对话`}</span><Icon name="chev" className="xs" />
      </Link>
    </div>
  );
}

/** 清单只有开头。首页删除时先取回原话和附件，成功后和时间线一样放回输入框。 */
export const RestoreWords = createContext<((words: WaitingWords) => void) | null>(null);

/** 还没交给执行器的一句：正在等，或者没有送到。等着的可以插话，也可以拿出来另开一条。 */
export function Kept({ id, thread, at, note, why, now, stopNext, apart, auto, onDropped, onApart = () => {} }: {
  id: string; thread?: string; at: "held" | "sending" | "unsent"; note: string; why?: string; now?: boolean; stopNext?: string; apart?: boolean; auto?: boolean; onDropped?: () => void; onApart?: (thread: string) => void;
}) {
  const qc = useQueryClient();
  const unsent = at === "unsent";
  const restore = useContext(RestoreWords);
  const drop = async (words: string) => {
    const original = thread && restore && (await api.threadDetail(thread)).followups?.find((w) => w.id === words);
    await api.dropWords(words);
    if (original) restore(original);
    onDropped?.();
  };
  const change = useMutation({
    mutationFn: (act: (id: string) => Promise<unknown>) => act(id),
    onSettled: () => Promise.all(["thread", "threads", "timeline", "progress"].map((key) => qc.invalidateQueries({ queryKey: [key] }))), // 被拒就是页面上的已经过时
  });
  return (
    <>
      <div data-waiting={at} className="companion-outbox-recovery" data-state={unsent ? "rejected" : "queued"}>
        <span className="companion-outbox-recovery-copy"><Icon name={unsent ? "x" : "clock"} className="xs" /><span role="status" title={why}>{note}</span></span>
        <span className="companion-outbox-recovery-acts">
          {unsent && <button type="button" className="btn xs" disabled={change.isPending} onClick={() => change.mutate((words) => api.resendWords(words, auto))}>{auto ? t`按自动发` : t`重发`}</button>}
          {stopNext && <button type="button" className="btn xs" disabled={change.isPending} title={t`已做的改动会保留，停下后先发这句`} onClick={() => change.mutate((words) => api.stopNext(words, stopNext))}>{t`停下当前这轮，接着做这句`}</button>}
          {now && <button type="button" className="btn xs" disabled={change.isPending} title={t`尝试把这句送入当前轮，不支持时继续排队`} onClick={() => change.mutate(api.sayNow)}>{t`插话`}</button>}
          {apart && <button type="button" className="btn xs" disabled={change.isPending} title={t`从这里拿出来，在新对话里马上开始；这边照常做`} onClick={() => change.mutate((words) => api.sayApart(words).then((res) => onApart(res.thread_id)))}>{t`另开对话`}</button>}
          {at !== "sending" && <button type="button" className="btn xs ghost" disabled={change.isPending} onClick={() => change.mutate(drop)}>{unsent ? t`删除` : t`撤回`}</button>}
        </span>
      </div>
      {change.isError && <p role="alert" className="hm-note hm-bad">{change.error.message}</p>}
    </>
  );
}
