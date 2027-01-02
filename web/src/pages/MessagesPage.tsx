import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, MessageCircle, Settings2 } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Redirect, useSearch } from "wouter";
import { cn } from "cn";
import { request, type Matter, type Source, type View } from "@/api/personal";
import { ChannelLogo, resolveChannelBrand } from "@/components/brand/ProductLogo";
import { Badge } from "@/components/ui/badge";
import { Away, Button, Go, IconButton } from "@/components/kit/button";
import { AreaField, Chips } from "@/components/kit/form";
import { Flex, Grow, Stack, Text, Title } from "@/components/kit/layout";
import { Column, Notice, Page, Tools } from "@/components/kit/page";
import { Empty } from "@/components/kit/parts";
import { toast } from "@/components/shell/Toast";
import { when } from "@/components/shell/twigs";
import { isUnread, Reading, Unread } from "@/components/Unread";
import { plain, Talk } from "./messages/said";
import { KEY, Start, WatchSettings, watches } from "./messages/watch";

const lastOf = (m: Matter) => m.Messages[m.Messages.length - 1]!;
const whoOf = (m: Matter) => lastOf(m).SenderName || t`未知发送人`;
const roomOf = (m: Matter) => m.Kind === "dm" ? t`私聊` : lastOf(m).ChatName || t`未知的群`;
const titleOf = (m: Matter) => m.Failed ? t`有新消息，没整理出来，请看原话` : m.Title;
/** Its own mark, or its name when there is none to know it by. */
const From = ({ m }: { m: Matter }) => !resolveChannelBrand(m.App.ID) ? <Badge variant="secondary" title={m.App.Name}>{m.App.Name}</Badge> : <Flex title={m.App.Name} className="shrink-0"><ChannelLogo channel={m.App.ID} size="xs" variant="glyph" /><Text className="sr-only">{m.App.Name}</Text></Flex>;
type Settle = (of: Matter[], done: boolean) => void;

/** The page was called after the one app it was for. */
export const WasFeishu = () => <Redirect to={"/messages" + (useSearch() && "?" + useSearch())} replace />;

/** What others wrote to the owner, whatever app it came in: who waits for him, and what he should know. Alex never answers there. */
export function MessagesPage() {
  const asked = new URLSearchParams(useSearch()).get("at") ?? "", [from, setFrom] = useState("all"), [set, setSet] = useState(false), qc = useQueryClient();
  const data = useQuery({ queryKey: KEY, queryFn: () => request({ Action: "matters" }), refetchInterval: 10_000, retry: false }), name = t({ message: "消息", context: "导航" });
  const change = useMutation({
    mutationFn: ({ of, done }: { of: Matter[]; done: boolean }) => Promise.all(of.map((m) => request({ Action: done ? "matter-done" : "matter-back", ID: m.Source, MatterID: m.ID }))),
    onMutate: ({ of, done }) => { if (done) qc.setQueryData<View>(KEY, (was) => was && { ...was, Matters: was.Matters?.filter((it) => !of.some((m) => m.ID === it.ID)) }); },
    onSuccess: (_, { of, done }) => { if (done) toast(of.length > 1 ? t`已收起 ${of.length} 件` : t`已收起`, { act: { name: t`放回去`, run: () => settle(of, false) } }); },
    onError: (e: Error) => toast(t`没收起来：${e.message}`, { bad: true }), onSettled: () => void data.refetch(),
  });
  const settle: Settle = (of, done) => change.mutate({ of, done });
  if (!data.data) return <Page name={name}><Column>{isUnread(data) ? <Unread of={data} /> : <Reading of={data} />}</Column></Page>;
  const sources = data.data.Sources.filter((s) => s.Binding.LiveOnly), on = sources.filter((s) => watches(s.Watch));
  if (!sources.length) return <Page name={name}><Column><Empty icon={<MessageCircle />} title={t`还没接上消息来源`} note={t`接上以后，@你的、私聊你的和重点群里的要紧事，会整理好放在这里。目前能接飞书。`} action={<Go to="/settings?section=mine" variant="primary">{t`去接上`}</Go>} /></Column></Page>;
  const settings = <WatchSettings sources={sources} view={data.data} open={set} onOpenChange={setSet} />, gear = <IconButton label={t`关注什么`} icon={<Settings2 />} onClick={() => setSet(true)} />;
  if (!on.length) return <Page name={name} act={gear}><Column><Start s={sources[0]!} writer={data.data.Writer} onRooms={() => setSet(true)} />{settings}</Column></Page>;

  const all = [...(data.data.Matters ?? [])].sort((a, b) => b.At - a.At), shown = all.filter((m) => from === "all" || m.Source === from);
  const need = shown.filter((m) => m.Need), know = shown.filter((m) => !m.Need), rooms = byRoom(know);
  const gone = !!asked && !all.some((m) => m.ID === asked), waits = stuck(on, data.data);
  return (
    <Page wide name={name} act={gear}>
      {sources.length > 1 && <Tools><Chips label={t`来自`} value={from} onChange={setFrom} of={[{ value: "all", label: t`全部` }, ...sources.map((s) => ({ value: s.ID, label: callOf(s, sources) }))]} /></Tools>}
      <Column wide>
        {(!!waits.length || gone) && <Stack className="gap-2">{waits.map((it) => <Notice key={it}>{it}</Notice>)}{gone && <Notice tone="calm">{t`链接里的那件事不在这里了：已经收起，或者你在原会话里回过了。`}</Notice>}</Stack>}
        {!shown.length ? <Empty icon={<Check />} title={t`没有要你看的`} note={t`有人 @ 你、私聊你，或重点群里有要紧事，会整理好放在这里。`} /> : (
          <Stack className={cn("gap-10", !!need.length && !!know.length && "lg:grid lg:grid-cols-[minmax(0,1fr)_minmax(320px,400px)] lg:items-start lg:gap-x-12", !(need.length && know.length) && "mx-auto w-full max-w-[720px]")}>
            {!!need.length && <Part name={t`等你回`} n={need.length}><Stack className="gap-3">{need.map((m) => <Waits key={m.ID} m={m} at={m.ID === asked} busy={change.isPending} settle={settle} />)}</Stack></Part>}
            {!!know.length && <Part name={t`知道就行`} n={know.length}><Stack className="gap-6">{rooms.map((of) => <RoomNews key={of[0]!.Source + lastOf(of[0]!).Chat} of={of} asked={asked} busy={change.isPending} settle={settle} />)}</Stack></Part>}
          </Stack>
        )}
        {settings}
      </Column>
    </Page>
  );
}

/** What goes on in one conversation together, where there was something last first. */
function byRoom(list: Matter[]) {
  const rooms = new Map<string, Matter[]>();
  for (const m of list) { const key = m.Source + " " + lastOf(m).Chat; rooms.set(key, [...(rooms.get(key) ?? []), m]); }
  return [...rooms.values()];
}
/** By its app, and by the account as well when two are of the same one. */
const callOf = (s: Source, all: Source[]) => all.filter((it) => it.App.ID === s.App.ID).length > 1 ? `${s.App.Name} · ${s.Called?.[s.Binding.Account] || s.Binding.Name}` : s.App.Name;
function stuck(on: Source[], view: View) {
  const lines = on.map((s) => !s.Enabled ? t`${callOf(s, on)}的「收新消息」关着，新的不会进来。` : s.Problem ? t`${callOf(s, on)}那边断开了，正在重连。已经整理好的还在。` : "").filter(Boolean);
  return view.Writer ? lines : [...lines, t`现在没有能用的设备或模型，新消息先排着，恢复后接着整理。`];
}

const Part = ({ name, n, children }: { name: string; n: number; children: React.ReactNode }) => (
  <Stack as="section" aria-label={name} className="gap-3"><Flex className="gap-1.5"><Title className="text-muted-foreground">{name}</Title><Text size="xs" tone="faint" className="tabular-nums">{n}</Text></Flex>{children}</Stack>
);
/** The one that a notice led to comes into view once, and stands out. */
function useLedTo(at: boolean) {
  const box = useRef<HTMLElement>(null);
  useEffect(() => { if (at) box.current?.scrollIntoView({ block: "center" }); }, [at]);
  return box;
}

/** Somebody waits for his answer: what they want, in their own words, and what he could say. */
function Waits({ m, at, busy, settle }: { m: Matter; at: boolean; busy: boolean; settle: Settle }) {
  const replies = m.Replies ?? [], [pick, setPick] = useState("0"), [edit, setEdit] = useState<string>(), [open, setOpen] = useState(m.Failed), box = useLedTo(at);
  const text = edit ?? replies[Number(pick)]?.Text ?? "", app = m.App.Name, rest = m.Messages.length, quote = m.Messages.slice(-3).map((it) => plain(it)).filter(Boolean);
  const long = rest > quote.length || m.Messages.some((it) => it.Look) || quote.join("").length > 90;
  const copy = () => navigator.clipboard.writeText(text).then(() => { toast(m.Link ? t`复制好了，在${app}里粘贴发送` : t`复制好了`); if (m.Link) window.open(m.Link, "_blank", "noopener"); }, () => toast(t`这个浏览器不让写剪贴板`, { bad: true }));
  return (
    <Stack ref={box} as="article" data-matter={m.Kind} aria-label={titleOf(m)} className={cn("gap-3 rounded-xl bg-raise p-4 max-md:p-3.5", at && "ring-1 ring-ring")}>
      <Stack className="gap-1">
        <Flex className="gap-2"><From m={m} /><Text size="xs" tone="soft" clip>{whoOf(m)} · {roomOf(m)}{m.Kind === "at" && ` · ${t`@你`}`}</Text><Grow /><Text size="xs" tone="faint" className="shrink-0 tabular-nums">{when(m.At)}</Text></Flex>
        <Title level={3} className="text-base/6 [overflow-wrap:anywhere]">{titleOf(m)}</Title>
        {open ? <Stack className="pt-1"><Talk of={m.Messages} /></Stack> : !!quote.length && <Text block tone="soft" className="line-clamp-2 leading-[22px] [overflow-wrap:anywhere]">{quote.map((it) => `「${it}」`).join("")}</Text>}
        {long && <Button variant="ghost" size="xs" className="-ml-2 self-start text-muted-foreground" aria-expanded={!!open} onClick={() => setOpen(!open)}>{open ? t`收起原话` : t`看原话，${rest} 条`}</Button>}
      </Stack>
      {!!replies.length && <Stack className="gap-2 border-t pt-3">
        {replies.length > 1 && <Chips label={t`你的意思`} value={pick} onChange={(to) => { setPick(to); setEdit(undefined); }} of={replies.map((r, i) => ({ value: String(i), label: r.When }))} />}
        {edit === undefined ? <Text block className="leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]">{text}</Text> : <AreaField name={t`回复内容`} value={edit} onChange={setEdit} />}
      </Stack>}
      <Flex wrap className="gap-2">
        {replies.length ? <><Button variant="primary" disabled={!text.trim()} onClick={() => void copy()}>{m.Link ? t`复制，去${app}回` : t`复制`}</Button>{edit === undefined && <Button onClick={() => setEdit(text)}>{t`改一改`}</Button>}</> : m.Link && <Away href={m.Link}>{t`去${app}回`}</Away>}
        <Button variant="ghost" disabled={busy} onClick={() => settle([m], true)}>{t`不用回`}</Button>
      </Flex>
    </Stack>
  );
}

/** What went on in one conversation, a line for each. */
function RoomNews({ of, asked, busy, settle }: { of: Matter[]; asked: string; busy: boolean; settle: Settle }) {
  const m = of[0]!, room = m.Kind === "dm" ? `${whoOf(m)} · ${t`私聊`}` : roomOf(m);
  return (
    <Stack as="section" aria-label={room}>
      <Flex className="min-h-8 border-b pb-1"><From m={m} /><Text size="xs" tone="soft" clip className="font-medium">{room}</Text><Grow />{m.Link && <Away href={m.Link} variant="ghost" size="xs">{t`打开`}</Away>}<Button variant="ghost" size="xs" disabled={busy} className="-mr-2 text-muted-foreground" onClick={() => settle(of, true)}>{of.length > 1 ? t`都知道了` : t`知道了`}</Button></Flex>
      {of.map((it) => <News key={it.ID} m={it} at={it.ID === asked} alone={of.length === 1} busy={busy} settle={settle} />)}
    </Stack>
  );
}
function News({ m, at, alone, busy, settle }: { m: Matter; at: boolean; alone: boolean; busy: boolean; settle: Settle }) {
  const [open, setOpen] = useState(at || !!m.Failed), box = useLedTo(at), people = new Set(m.Messages.map((it) => it.Sender)).size;
  return (
    <Stack ref={box} as="article" data-matter={m.Kind} aria-label={titleOf(m)} className={cn("border-b py-2 last:border-b-0", at && "bg-fill")}>
      <Stack as="button" aria-expanded={open} onClick={() => setOpen(!open)} className="cursor-pointer gap-0.5 rounded-md text-left outline-none focus-visible:ring-2 focus-visible:ring-ring">
        <Flex as="span" className="items-start gap-3"><Text className="leading-[22px] [overflow-wrap:anywhere]">{titleOf(m)}</Text><Grow /><Text size="xs" tone="faint" className="shrink-0 leading-[22px] tabular-nums">{when(m.At)}</Text></Flex>
        <Text size="xs" tone="faint">{people > 1 ? t`${people} 人 · ${m.Messages.length} 条` : t`${whoOf(m)} · ${m.Messages.length} 条`}</Text>
      </Stack>
      {open && <Stack className="mt-2 gap-2 rounded-lg bg-raise p-3"><Talk of={m.Messages} first={4} />{!alone && <Button variant="ghost" size="xs" disabled={busy} className="-ml-2 self-start text-muted-foreground" onClick={() => settle([m], true)}>{t`知道了`}</Button>}</Stack>}
    </Stack>
  );
}
