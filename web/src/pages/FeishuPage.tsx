import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AtSign, Check, MessageCircle, Settings2, Star } from "lucide-react";
import { useState } from "react";
import { useLocation, useSearch } from "wouter";
import { request, type Entry, type Matter, type Room, type Source, type View, type Watch, type Writer } from "@/api/personal";
import { Away, Button, Go, IconButton } from "@/components/kit/button";
import { Dialog, Drawer } from "@/components/kit/dialog";
import { AreaField, Chips, LookupField, Switch } from "@/components/kit/form";
import { Stack, Text } from "@/components/kit/layout";
import { Column, Detail, Notice, Page, Pager, Sec, Split, Tools } from "@/components/kit/page";
import { Empty, Glyph, Group, Panel, Row } from "@/components/kit/parts";
import { usePhone } from "@/components/look/Look";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { locale } from "@/i18n";
import { toast } from "@/components/shell/Toast";
import { when } from "@/components/shell/twigs";
import { isUnread, Reading, Unread } from "@/components/Unread";
import { Said, Who } from "./feishu/message";
import { Trouble } from "./settings/capability";

const KEY = ["feishu-matters"], KINDS = ["at", "dm", "room"] as const;
const mark = { at: <AtSign />, dm: <MessageCircle />, room: <Star /> };
const on = (w?: Watch) => !!w && !!(w.At || w.Direct || w.Rooms?.length);
const lastOf = (m: Matter) => m.Messages[m.Messages.length - 1]!;
const titleOf = (m: Matter) => m.Failed ? t`有新消息，没整理出来，请看原话` : m.Title;
/** Who and where, in the words of Feishu. */
const placeOf = (m: Matter) => { const it = lastOf(m), who = it.SenderName || t`未知发送人`; return `${who} · ${m.Kind === "dm" ? t`私聊` : it.ChatName || t`未知的群`}`; };
/** The day as well, unless it is today. */
const clock = (at: number) => { const day = when(at), time = new Date(at).toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" }); return day === time ? time : `${day} ${time}`; };
const chatIn = (it: Entry) => it.ChatOpen && "https://applink.feishu.cn/client/chat/open?openChatId=" + encodeURIComponent(it.ChatOpen);

/** What came in Feishu for the owner: who waits for him, and what he should know. Alex never answers there. */
export function FeishuPage() {
  const [, go] = useLocation(), q = new URLSearchParams(useSearch()), asked = q.get("at") ?? "", [kind, setKind] = useState("all"), [set, setSet] = useState(false), phone = usePhone(), qc = useQueryClient();
  const data = useQuery({ queryKey: KEY, queryFn: () => request({ Action: "matters" }), refetchInterval: 10_000, retry: false }), name = t`飞书`;
  const open = (id: string) => go("/feishu" + (id ? "?at=" + encodeURIComponent(id) : ""), { replace: !!asked && !!id });
  const settle = useMutation({
    mutationFn: ({ m, done }: { m: Matter; done: boolean }) => request({ Action: done ? "matter-done" : "matter-back", ID: m.Source, MatterID: m.ID }),
    onMutate: ({ m, done }) => { if (done) qc.setQueryData<View>(KEY, (was) => was && { ...was, Matters: was.Matters?.filter((it) => it.ID !== m.ID) }); },
    onSuccess: (_, { m, done }) => { if (done) toast(t`已收起`, { act: { name: t`放回去`, run: () => settle.mutate({ m, done: false }) } }); },
    onError: (e: Error) => toast(t`没收起来：${e.message}`, { bad: true }), onSettled: () => void data.refetch(),
  });
  if (!data.data) return <Page name={name}><Column>{isUnread(data) ? <Unread of={data} /> : <Reading of={data} />}</Column></Page>;
  const source = data.data.Sources.find((s) => s.Binding.LiveOnly), all = [...(data.data.Matters ?? [])].sort((a, b) => b.At - a.At);
  if (!source) return <Page name={name}><Column><Empty icon={<MessageCircle />} title={t`还没接上你的飞书`} note={t`接上以后，@你的、私聊你的和重点群里的要紧事，会整理好放在这里。`} action={<Go to="/settings?section=mine" variant="primary">{t`去接飞书`}</Go>} /></Column></Page>;
  const drawer = <Settings key={source.ID} s={source} view={data.data} open={set} onOpenChange={setSet} />, gear = <IconButton label={t`关注什么`} icon={<Settings2 />} onClick={() => setSet(true)} />;
  if (!on(source.Watch)) return <Page name={name} act={gear}><Column><Start s={source} writer={data.data.Writer} />{drawer}</Column></Page>;

  const shown = all.filter((m) => kind === "all" || m.Kind === kind), need = shown.filter((m) => m.Need), know = shown.filter((m) => !m.Need), list = [...need, ...know];
  const now = list.find((m) => m.ID === asked) ?? (phone ? undefined : list[0]), n = now ? list.indexOf(now) : -1;
  const row = (m: Matter) => <Row key={m.ID} hooks={{ "data-matter": m.Kind }} lead={<Glyph>{mark[m.Kind]}</Glyph>} title={titleOf(m)} time={when(m.At)} note={placeOf(m)} current={m === now} onOpen={() => open(m.ID)} />;
  const group = (label: string, of: Matter[]) => !!of.length && <Group name={label} count={of.length}>{of.map(row)}</Group>;
  const stuck = !source.Enabled ? t`「收新消息」关着，新的不会进来。` : source.Problem ? t`飞书那边断开了，正在重连。已经整理好的还在。` : !data.data.Writer ? t`现在没有能用的设备或模型，新消息先排着，恢复后接着整理。` : "";
  const quiet = <Empty icon={<Check />} title={t`没有要你看的`} note={t`有人 @ 你、私聊你，或重点群里有要紧事，会整理好放在这里。`} />;
  return (
    <Page pane name={name} act={gear}>
      <Split open={!!asked && !!now} back={name} onBack={() => open("")}
        tools={<><Tools pane><Chips label={t`只看`} value={kind} onChange={setKind} of={[{ value: "all", label: t`全部` }, { value: "at", label: t`@我` }, { value: "dm", label: t`私聊` }, { value: "room", label: t`重点群` }]} /></Tools>{stuck && <Stack className="px-2 pb-2"><Notice>{stuck}</Notice></Stack>}</>}
        list={list.length ? <>{group(t`要你回`, need)}{group(t`知道就行`, know)}</> : phone ? quiet : undefined}
        detail={now ? <One key={now.ID} m={now} at={n} of={list.length} busy={settle.isPending} onSettle={() => { const next = list[n + 1] ?? list[n - 1]; settle.mutate({ m: now, done: true }); open(phone ? "" : next?.ID ?? ""); }} onPrev={n > 0 ? () => open(list[n - 1]!.ID) : undefined} onNext={n < list.length - 1 ? () => open(list[n + 1]!.ID) : undefined} /> : quiet} />
      {drawer}
    </Page>
  );
}

function One({ m, at, of, busy, onSettle, onPrev, onNext }: { m: Matter; at: number; of: number; busy: boolean; onSettle: () => void; onPrev?: () => void; onNext?: () => void }) {
  const replies = m.Replies ?? [], [pick, setPick] = useState("0"), [edit, setEdit] = useState<string>(), to = chatIn(lastOf(m)), text = edit ?? replies[Number(pick)]?.Text ?? "";
  const copy = () => navigator.clipboard.writeText(text).then(() => { toast(to ? t`复制好了，在飞书里粘贴发送` : t`复制好了`); if (to) window.open(to, "_blank", "noopener"); }, () => toast(t`这个浏览器不让写剪贴板`, { bad: true }));
  return (
    <Detail title={titleOf(m)} facts={<Text size="xs" tone="soft">{placeOf(m)} · {clock(m.At)}</Text>} acts={to && <Away href={to} variant="ghost">{t`去飞书`}</Away>} nav={<Pager at={at + 1} of={of} onPrev={onPrev} onNext={onNext} />}>
      {m.Need && !!replies.length ? (
        <Panel title={t`可以这样回`} act={replies.length > 1 && <Chips label={t`你的意思`} value={pick} onChange={(to) => { setPick(to); setEdit(undefined); }} of={replies.map((r, i) => ({ value: String(i), label: r.When }))} />}
          foot={<><Button variant="primary" disabled={!text.trim()} onClick={() => void copy()}>{to ? t`复制，去飞书回` : t`复制`}</Button>{edit === undefined && <Button onClick={() => setEdit(text)}>{t`改一改`}</Button>}<Button variant="ghost" disabled={busy} onClick={onSettle}>{t`不用回`}</Button></>}>
          {edit === undefined ? <Text block className="leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]">{text}</Text> : <AreaField name={t`回复内容`} value={edit} onChange={setEdit} />}
        </Panel>
      ) : <Stack className="items-start"><Button disabled={busy} onClick={onSettle}>{m.Need ? t`不用回` : t`知道了`}</Button></Stack>}
      <Sec name={t`原话`} bare><Stack className="gap-4">{m.Messages.map((it) => <Stack key={it.Key} className="gap-1"><Who r={it} end={clock(it.At)} /><Said r={it} /></Stack>)}</Stack></Sec>
    </Detail>
  );
}

const asker = (w: Writer | null | undefined, view?: View) => w ? [view?.Devices?.find((d) => d.ID === w.Node)?.Name, harnessDisplayName(w.Harness), w.Model].filter(Boolean).join(" · ") : t`现在没有能用的设备或模型`;
const useWatch = (s: Source, done?: () => void) => {
  const qc = useQueryClient();
  return useMutation({ mutationFn: (Watch: Watch) => request({ Action: "watch", ID: s.ID, Watch }), onSuccess: () => { void qc.invalidateQueries({ queryKey: KEY }); done?.(); } });
};

/** Nothing is handed to a model before he said so here. */
function Start({ s, writer }: { s: Source; writer?: Writer | null }) {
  const save = useWatch(s);
  return (
    <Stack className="gap-3">
      <Empty icon={<MessageCircle />} title={t`让 Alex 替你看飞书`} note={t`@你的和私聊你的，会整理成「谁要你做什么」，附上建议回复。有人等你回时，机器人私聊提醒你。Alex 不会替你发消息。`} action={<Button variant="primary" loading={save.isPending} onClick={() => save.mutate({ At: true, Direct: true })}>{t`开始整理`}</Button>} />
      <Text block size="xs" tone="soft" className="text-center leading-5">{t`从现在起的消息会交给模型：${asker(writer)}。会持续产生费用，随时可以关。`}</Text>
      <Trouble of={save.error} />
    </Stack>
  );
}

/** What is looked at for him. A switch counts at once. */
function Settings({ s, view, ...shown }: { s: Source; view: View; open: boolean; onOpenChange: (open: boolean) => void }) {
  const [room, setRoom] = useState<{ n: number; open: boolean; of?: Room }>({ n: 0, open: false }), w = s.Watch ?? {}, rooms = w.Rooms ?? [], save = useWatch(s, () => setRoom((was) => ({ ...was, open: false })));
  const ask = (of?: Room) => { save.reset(); setRoom((was) => ({ n: was.n + 1, open: true, of })); }, flip = (patch: Watch) => save.mutate({ ...w, ...patch }), today = view.Asked ?? 0;
  return (
    <Drawer {...shown} title={t`关注什么`} note={t`打开就生效。只整理给你看，不会替你发消息。`}>
      <Sec name={t`一直盯着`}>
        <Row lead={<Glyph><AtSign /></Glyph>} title={t`@我的`} note={t`所有群里 @ 到你的消息，@所有人 不算`} control={[<Switch key="at" label={t`@我的`} checked={!!w.At} disabled={save.isPending} onChange={(At) => flip({ At })} />]} />
        <Row lead={<Glyph><MessageCircle /></Glyph>} title={t`私聊我的`} note={t`所有人发给你的私聊，机器人通知不算`} control={[<Switch key="dm" label={t`私聊我的`} checked={!!w.Direct} disabled={save.isPending} onChange={(Direct) => flip({ Direct })} />]} />
      </Sec>
      <Sec name={t`重点群`} note={t`一刻钟看一次，只留要紧的`} acts={<Button onClick={() => ask()}>{t`添加群`}</Button>}>
        {rooms.map((r) => <Row key={r.Chat} lead={<Glyph><Star /></Glyph>} title={s.Called?.[r.Chat] || t`未知的群`} opens={t`改「${s.Called?.[r.Chat] || r.Chat}」`} note={r.Want || t`由 Alex 判断`} onOpen={() => ask(r)} />)}
        {!rooms.length && <Row title={<Text tone="soft">{t`还没有。加上以后，闲聊略过，要紧的放进「知道就行」。`}</Text>} />}
      </Sec>
      <Sec name={t`怎么整理`}>
        <Row title={t`由谁来看`} opens={t`换谁来看`} to="/settings?section=tiers" note={asker(view.Writer, view)} value={today ? t`今天问了 ${today} 次` : undefined} />
        <Row title={t`提醒和免打扰`} to="/settings?section=notice" note={t`有人等你回时私聊提醒，同一件事只提醒一次`} />
        <Row title={t`查聊天记录`} to="/settings?section=mine" note={t`收到的消息都在那里，也在那里停收`} />
      </Sec>
      {!room.open && <Trouble of={save.error} />}
      <OneRoom key={room.n} s={s} of={room.of} rooms={rooms} open={room.open} onOpenChange={(to) => setRoom((was) => ({ ...was, open: to }))} busy={save.isPending} error={save.error} onSave={(Rooms) => flip({ Rooms })} />
    </Drawer>
  );
}

function OneRoom({ s, of, rooms, busy, error, onSave, ...shown }: { s: Source; of?: Room; rooms: Room[]; busy: boolean; error: Error | null; onSave: (rooms: Room[]) => void; open: boolean; onOpenChange: (open: boolean) => void }) {
  const [chat, setChat] = useState<string>(), [want, setWant] = useState(of?.Want ?? ""), known = useQuery({ queryKey: ["personal-known", s.ID], queryFn: () => request({ Action: "known", ID: s.ID }), enabled: shown.open && !of, gcTime: 0, retry: false });
  const free = (known.data?.Known ?? []).filter((it) => it.Kind === "chat" && !it.Direct && !rooms.some((r) => r.Chat === it.ID));
  return (
    <Dialog hold {...shown} title={of ? s.Called?.[of.Chat] || t`重点群` : t`添加重点群`} note={t`闲聊、客套和重复播报会略过。`}
      foot={<>{of && <Button variant="ghost" disabled={busy} onClick={() => onSave(rooms.filter((r) => r !== of))}>{t`不再关注`}</Button>}<Button variant="primary" loading={busy} disabled={!of && !chat} onClick={() => onSave(of ? rooms.map((r) => r === of ? { ...r, Want: want } : r) : [...rooms, { Chat: chat!, Want: want }])}>{of ? t`保存` : t`关注这个群`}</Button></>}>
      {!of && <LookupField name={t`哪个群`} placeholder={known.isFetching ? t`正在读群名单` : t`选一个群`} hint={t`搜群名或 oc_ 编号`} none={t`没有这个群。收到过消息的群才会出现。`} value={chat} onChange={setChat} of={free.map((it) => ({ value: it.ID, label: it.Name, note: it.Open?.slice(0, 11) }))} />}
      <AreaField name={t`留意什么`} rows={2} maxLength={200} placeholder={t`例：只看没自动恢复的突增`} note={t`可以不写，由 Alex 判断什么要紧。`} value={want} onChange={setWant} />
      <Trouble of={known.error ?? error} />
    </Dialog>
  );
}
