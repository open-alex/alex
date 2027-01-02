import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AtSign, MessageCircle, Star } from "lucide-react";
import { useState } from "react";
import { request, type Room, type Source, type View, type Watch, type Writer } from "@/api/personal";
import { Button } from "@/components/kit/button";
import { Dialog, Drawer } from "@/components/kit/dialog";
import { AreaField, Chips, LookupField, Switch } from "@/components/kit/form";
import { Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Empty, Glyph, Row } from "@/components/kit/parts";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { Trouble } from "../settings/capability";

export const KEY = ["messages"];
const tells = (s: Source, mark: "to_me" | "private") => !!s.App.Marks?.includes(mark);
export const watches = (w?: Watch) => !!w && !!(w.At || w.Direct || w.Rooms?.length);

const asker = (w: Writer | null | undefined, view?: View) => w ? [view?.Devices?.find((d) => d.ID === w.Node)?.Name, harnessDisplayName(w.Harness), w.Model].filter(Boolean).join(" · ") : t`现在没有能用的设备或模型`;
const useWatch = (s: Source, done?: () => void) => {
  const qc = useQueryClient();
  return useMutation({ mutationFn: (Watch: Watch) => request({ Action: "watch", ID: s.ID, Watch }), onSuccess: () => { void qc.invalidateQueries({ queryKey: KEY }); done?.(); } });
};

/** Nothing is handed to a model before he said so here. */
export function Start({ s, writer, onRooms }: { s: Source; writer?: Writer | null; onRooms: () => void }) {
  const save = useWatch(s);
  return (
    <Stack className="gap-3">
      <Empty icon={<MessageCircle />} title={t`让 Alex 替你看${s.App.Name}`} note={t`@你的和私聊你的，会整理成「谁要你做什么」，附上建议回复。有人等你回时，机器人私聊提醒你。Alex 不会替你发消息。`} action={tells(s, "to_me") || tells(s, "private") ? <Button variant="primary" loading={save.isPending} onClick={() => save.mutate({ At: tells(s, "to_me"), Direct: tells(s, "private") })}>{t`开始整理`}</Button> : <Button variant="primary" onClick={onRooms}>{t`选重点群`}</Button>} />
      <Text block size="xs" tone="soft" className="text-center leading-5">{t`从现在起的消息会交给模型：${asker(writer)}。会持续产生费用，随时可以关。`}</Text>
      <Trouble of={save.error} />
    </Stack>
  );
}

/** What is looked at for him, for each app on its own. */
export function WatchSettings({ sources, view, ...shown }: { sources: Source[]; view: View; open: boolean; onOpenChange: (open: boolean) => void }) {
  const [pick, setPick] = useState(""), s = sources.find((it) => it.ID === pick) ?? sources[0]!;
  return (
    <Drawer {...shown} title={t`关注什么`} note={t`打开就生效。只整理给你看，不会替你发消息。`}>
      {sources.length > 1 && <Chips wide label={t`哪个来源`} value={s.ID} onChange={setPick} of={sources.map((it) => ({ value: it.ID, label: it.App.Name }))} />}
      <Watched key={s.ID} s={s} view={view} />
    </Drawer>
  );
}

/** A switch counts at once. */
function Watched({ s, view }: { s: Source; view: View }) {
  const [room, setRoom] = useState<{ n: number; open: boolean; of?: Room }>({ n: 0, open: false }), w = s.Watch ?? {}, rooms = w.Rooms ?? [], save = useWatch(s, () => setRoom((was) => ({ ...was, open: false })));
  const ask = (of?: Room) => { save.reset(); setRoom((was) => ({ n: was.n + 1, open: true, of })); }, flip = (patch: Watch) => save.mutate({ ...w, ...patch }), today = view.Asked ?? 0;
  return (
    <>
      {(tells(s, "to_me") || tells(s, "private")) && <Sec name={t`一直盯着`}>
        {tells(s, "to_me") && <Row lead={<Glyph><AtSign /></Glyph>} title={t`@我的`} note={t`所有群里 @ 到你的消息，@所有人 不算`} control={[<Switch key="at" label={t`@我的`} checked={!!w.At} disabled={save.isPending} onChange={(At) => flip({ At })} />]} />}
        {tells(s, "private") && <Row lead={<Glyph><MessageCircle /></Glyph>} title={t`私聊我的`} note={t`所有人发给你的私聊，机器人通知不算`} control={[<Switch key="dm" label={t`私聊我的`} checked={!!w.Direct} disabled={save.isPending} onChange={(Direct) => flip({ Direct })} />]} />}
      </Sec>}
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
    </>
  );
}

function OneRoom({ s, of, rooms, busy, error, onSave, ...shown }: { s: Source; of?: Room; rooms: Room[]; busy: boolean; error: Error | null; onSave: (rooms: Room[]) => void; open: boolean; onOpenChange: (open: boolean) => void }) {
  const [chat, setChat] = useState<string>(), [want, setWant] = useState(of?.Want ?? ""), known = useQuery({ queryKey: ["personal-known", s.ID], queryFn: () => request({ Action: "known", ID: s.ID }), enabled: shown.open && !of, gcTime: 0, retry: false });
  const free = (known.data?.Known ?? []).filter((it) => it.Kind === "chat" && !it.Direct && !rooms.some((r) => r.Chat === it.ID));
  return (
    <Dialog hold {...shown} title={of ? s.Called?.[of.Chat] || t`重点群` : t`添加重点群`} note={t`闲聊、客套和重复播报会略过。`}
      foot={<>{of && <Button variant="ghost" disabled={busy} onClick={() => onSave(rooms.filter((r) => r !== of))}>{t`不再关注`}</Button>}<Button variant="primary" loading={busy} disabled={!of && !chat} onClick={() => onSave(of ? rooms.map((r) => r === of ? { ...r, Want: want } : r) : [...rooms, { Chat: chat!, Want: want }])}>{of ? t`保存` : t`关注这个群`}</Button></>}>
      {!of && <LookupField name={t`哪个群`} placeholder={known.isFetching ? t`正在读群名单` : t`选一个群`} hint={t`搜群名或编号`} none={t`没有这个群。收到过消息的群才会出现。`} value={chat} onChange={setChat} of={free.map((it) => ({ value: it.ID, label: it.Name, note: it.Open?.slice(0, 11) }))} />}
      <AreaField name={t`留意什么`} rows={2} maxLength={200} placeholder={t`例：只看没自动恢复的突增`} note={t`可以不写，由 Alex 判断什么要紧。`} value={want} onChange={setWant} />
      <Trouble of={known.error ?? error} />
    </Dialog>
  );
}
