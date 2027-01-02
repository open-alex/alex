import { t } from "@lingui/core/macro";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { groupsApi } from "@/api/groups";
import { request, type Delegation, type Device, type Entry, type Input, type Source, type Writer } from "@/api/personal";
import { Button } from "@/components/kit/button";
import { Confirm, Dialog, Drawer } from "@/components/kit/dialog";
import { AreaField, CheckField, ChipsField, Find, LookupField, PickField, SwitchField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Notice, Sec } from "@/components/kit/page";
import { Facts, Fold, Row, Tag, type Tone } from "@/components/kit/parts";
import { Badge } from "@/components/ui/badge";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { useTierOptions } from "@/components/models/tierOptions";
import { toast } from "@/components/shell/Toast";
import { Reading } from "@/components/Unread";
import { Trouble } from "./capability";

const date = (ms: number) => new Date(ms).toLocaleString();
const accountOf = (s: Source) => s.Called?.[s.Binding.Account] || `${s.Binding.Tenant} / ${s.Binding.Account}`;
type Shown = { open: boolean; onOpenChange: (open: boolean) => void };

/** The owner's own messages, kept to be found again. Read only, and apart from what the bots may see. */
export function Personal() {
  const q = useQuery({ queryKey: ["personal-feishu"], queryFn: () => request({ Action: "list" }), refetchInterval: 20_000, gcTime: 0, retry: false }), [seen, setSeen] = useState(""), [open, setOpen] = useState(false), [adding, setAdding] = useState<{ n: number; open: boolean }>({ n: 0, open: false });
  if (!q.data) return <Sec name={t`个人飞书档案`} bare>{q.error ? <Trouble of={q.error} /> : <Reading of={q} />}</Sec>;
  const list = q.data.Sources, devices = q.data.Devices ?? [], one = list.find((it) => it.ID === seen);
  const state = (s: Source): [Tone, string] => !s.Enabled ? ["faint", t`已暂停`] : s.Gap || s.Partial || s.Problem ? ["warn", t`要看一下`] : s.Resuming ? ["live", t`正在恢复`] : ["good", t`同步中`];
  return (
    <>
      <Stack className="gap-2">
        <Sec name={t`个人飞书档案`} note={t`把你自己收到的消息存下来，以后好找`} acts={<Button onClick={() => setAdding((was) => ({ n: was.n + 1, open: true }))}>{t`加一个来源`}</Button>}>
          {list.map((s) => {
            const [tone, word] = state(s);
            return <Row key={s.ID} title={s.Binding.Name} opens={t`打开 ${s.Binding.Name}`} onOpen={() => { setSeen(s.ID); setOpen(true); }} note={[devices.find((d) => d.ID === s.Node)?.Name, accountOf(s), t`保留 ${s.Days} 天`, !!s.Rules?.length && t`${s.Rules.length} 项委托`].filter(Boolean).join(" · ")} value={<Tag tone={tone}>{word}</Tag>} />;
          })}
          {!list.length && <Row title={<Text tone="soft">{t`还没有来源。选一台已经登记好只读来源的设备，核对账号后开始。`}</Text>} />}
        </Sec>
        <Text block size="xs" tone="soft" className="leading-5">{t`个人资料存在 Alex 所在的设备上，和机器人的群聊权限分开。只读，不会用你的身份发消息。`}</Text>
      </Stack>
      {one && <Archive key={one.ID} s={one} writer={q.data.Writer} devices={devices} profiles={q.data.Profiles ?? []} open={open} onOpenChange={setOpen} refresh={() => void q.refetch()} />}
      <Add key={"add" + adding.n} devices={devices} open={adding.open} onOpenChange={(to) => setAdding((was) => ({ ...was, open: to }))} refresh={() => void q.refetch()} />
    </>
  );
}

/** Only the names of the sources are listed. Nothing is read before the account and its range were checked. */
function Add({ devices, refresh, ...shown }: Shown & { devices: Device[]; refresh: () => void }) {
  const [node, setNode] = useState(""), [name, setName] = useState(""), [days, setDays] = useState("90");
  const sources = useQuery({ queryKey: ["personal-feishu-sources", node], queryFn: () => request({ Action: "sources", Node: node }), enabled: shown.open && !!node, gcTime: 0, retry: false }), names = sources.data?.Names ?? [];
  const check = useMutation({ mutationFn: request }), bind = useMutation({ mutationFn: request, onSuccess: () => { shown.onOpenChange(false); refresh(); toast(t`已开启归档`); } });
  const it = check.variables?.Node === node && check.variables.Name === name.trim() ? check.data?.Preview : undefined, fine = Number(days) >= Math.max(1, it?.HistoryDays ?? 1) && Number(days) <= 3650;
  const again = (to: () => void) => { to(); check.reset(); bind.reset(); };
  return (
    <Dialog hold {...shown} title={t`加一个来源`} note={t`先核对账号和范围，核对时不读取消息。`} foot={it
      ? <Button variant="primary" loading={bind.isPending} disabled={!fine} onClick={() => bind.mutate({ Action: "bind", Name: it.Name, Pin: it.Pin, Node: node, Days: Number(days) })}>{t`确认并开启归档`}</Button>
      : <Button variant="primary" loading={check.isPending} disabled={!node || !name.trim() || (!sources.error && !names.includes(name))} onClick={() => check.mutate({ Action: "preview", Node: node, Name: name.trim() })}>{t`核对授权范围`}</Button>}>
      <PickField name={t`采集设备`} placeholder={t`选一台设备`} value={node || undefined} onChange={(to) => again(() => { setNode(to); setName(""); })} of={devices.map((d) => ({ value: d.ID, label: d.Name }))} />
      {sources.error ? <TextField name={t`来源名称`} value={name} onChange={(to) => again(() => setName(to))} />
        : <PickField name={t`来源名称`} placeholder={sources.isFetching ? t`正在查找来源` : t`选择只读来源`} disabled={!names.length || sources.isFetching} value={name || undefined} onChange={(to) => again(() => setName(to))} of={names} />}
      {node && (sources.error || (sources.data && !names.length)) && <Flex wrap className="items-start justify-between"><Text size="xs" tone="warn" className="flex-1 basis-64 leading-5">{sources.error ? t`无法列出来源，请检查设备连接和版本，或手填已登记的名称。` : t`这台设备还没有只读来源。请在设备程序目录的 feishu-sources.json 登记 LarkAgentX 只读插件，凭据只保存在设备上。`}</Text><Button loading={sources.isFetching} onClick={() => again(() => { setName(""); void sources.refetch(); })}>{t`重新查找`}</Button></Flex>}
      {it && <>
        <Facts wide of={[[t`账号`, `${it.Tenant} / ${it.Account}`], [t`来源`, `${it.Name} · ${it.Provider}`], [t`会话`, it.Chats?.join(", ") || t`全部获准的会话`], [t`排除`, it.Exclude?.join(", ")], [t`也读取`, [it.Calendar && t`日程`, it.Documents && t`近期文档标题`].filter(Boolean).join("、")], [t`归档正文的文档`, it.DocIDs?.join(", ")], [t`以前的消息`, it.HistoryDays > 0 && t`导入最近 ${it.HistoryDays} 天，保留天数不能更短`]]} />
        {it.LiveOnly && <Text block size="xs" tone="soft" className="leading-5">{t`LarkAgentX 只接收开启后的消息和话题，不补历史，不读取日程或文档。暂停后恢复从当时开始，撤回与编辑可能无法同步。`}</Text>}
        <TextField type="number" min={1} max={3650} name={t`保留天数`} value={days} onChange={setDays} error={!fine && t`填 ${Math.max(1, it.HistoryDays)} 到 3650`} />
        <Text block size="xs" tone="soft" className="leading-5">{t`从连接后开始同步，存下的内容加密保存，也会进数据库备份。只归档，不调用模型，也不代你发。`}</Text>
      </>}
      <Trouble of={check.error ?? bind.error} />
    </Dialog>
  );
}

/** A tier by its name, and who in it would be asked now. */
const LIGHT = "fast", useTierName = () => { const all = useTierOptions(); return (id: string) => all.find((it) => it.value === (id || LIGHT))?.label ?? id; };
const writerNow = (w: Writer | null | undefined, devices: Device[]) => w ? t`现在是 ${devices.find((d) => d.ID === w.Node)?.Name || w.Node} 上的 ${[harnessDisplayName(w.Harness), w.Model].filter(Boolean).join(" · ")}` : t`现在没有能用的设备或模型`;

function Archive({ s, writer, devices, profiles, refresh, ...shown }: Shown & { s: Source; writer?: Writer | null; devices: Device[]; profiles: Device[]; refresh: () => void }) {
  const [forget, setForget] = useState(false), [text, setText] = useState(""), tierName = useTierName(), [picked, setPicked] = useState<{ n: number; seed?: Entry }>({ n: 0 }), [asking, setAsking] = useState(false), follow = (seed?: Entry) => { setPicked((was) => ({ n: was.n + 1, seed })); setAsking(true); };
  const search = useMutation({ mutationFn: (Query: string) => request({ Action: "search", ID: s.ID, Query }) }), rows = search.data?.Records;
  const change = useMutation({
    mutationFn: (q: Input) => request({ ...q, ID: s.ID }),
    onError: () => { if (search.data) search.mutate(search.variables ?? ""); },
    onSuccess: (_, args) => { refresh(); if (args.Action === "forget") search.reset(); else if (search.data) search.mutate(search.variables ?? ""); },
  });
  const send = (Action: string, args = {}) => change.mutate({ Action, ...args }), busy = change.isPending, calm = s.Enabled && !s.Resuming && !s.Problem && !s.Partial && !s.Gap;
  return (
    <Drawer wide {...shown} title={s.Binding.Name} note={`${s.Binding.Provider} · ${accountOf(s)} · ${t`保留 ${s.Days} 天`}`}>
      <Health s={s} />
      <SwitchField name={t`收新消息`} note={t`关掉后历史仍然能查，委托也停。`} checked={s.Enabled} disabled={busy} onChange={(on) => send(on ? "resume" : "pause")} />
      <SwitchField name={t`允许网页对话里的 Agent 检索`} note={t`只有你自己在网页上的对话能用。关掉后委托也停。`} checked={s.Agent} disabled={busy} onChange={(on) => send(on ? "allow" : "deny")} />
      <Trouble of={change.error} />

      {s.Agent && <Sec name={t`提炼和拟稿`}>
        <Row title={t`由谁来写`} opens={t`换谁来提炼和拟稿`} to="/settings?section=tiers" note={`${writerNow(writer, devices)}${t`。只有你点了提炼或建了委托的消息才会交给它，可能产生费用。`}`} value={tierName(LIGHT)} />
      </Sec>}

      {s.Agent && <Sec name={t`场景委托`} note={t`替你盯着某个群、某个人或某类事，写好草稿等你看`} acts={s.Binding.LiveOnly && <Button disabled={!calm} title={calm ? undefined : t`等恢复同步后再建`} onClick={() => follow()}>{t`新建委托`}</Button>}>
        {s.Rules?.map((r) => <Rule key={r.ID} s={s} r={r} devices={devices} busy={busy} onStop={() => send("stop", { RuleID: r.ID })} />)}
        {!s.Rules?.length && <Row title={<Text tone="soft">{s.Binding.LiveOnly ? t`还没有委托。点「新建委托」，选好盯哪里、什么情况才处理。` : t`还没有委托。在下面找到那个人的一条消息，从它开始。`}</Text>} />}
      </Sec>}

      <Sec bare name={t`查档案`}>
        <Stack as="form" onSubmit={(e) => { e.preventDefault(); search.mutate(text); }}><Flex><Find grow hint={t`搜索个人档案`} placeholder={t`正文、群名、人名或 oc_ 编号，留空查最近记录`} value={text} onChange={setText} /><Button type="submit" loading={search.isPending}>{t`查档案`}</Button></Flex></Stack>
        <Trouble of={search.error} />
        {rows?.length === 0 && <Text block size="xs" tone="soft" className="pt-1">{t`已同步的范围内没有匹配记录。`}</Text>}
        {rows?.map((r) => <Record key={r.Key} r={r} s={s} busy={busy} calm={calm} able={!!writer} send={(op, args) => send(op, { ...args, Key: r.Key })} query={search.variables ?? ""} onFollow={() => follow(r)} />)}
      </Sec>

      {s.Binding.Provider === "openlark" && s.Binding.HistoryDays > 0 && s.Enabled && !s.Resuming && <Online s={s} busy={busy} change={send} />}
      {!s.Enabled && !s.Agent && <Sec name={t`不要了`}><Row title={t`清除个人档案`} note={t`删掉存着的原文、索引和草稿。飞书里的原件、已有的备份和对话不变。`} control={[<Button key="forget" variant="destructive" onClick={() => setForget(true)}>{t`清除`}</Button>]} /></Sec>}
      <Confirm danger open={forget} onOpenChange={setForget} title={t`清除个人档案？`} note={t`清除这个账号在 Alex 里的原文、索引和草稿，无法撤销。飞书原件、已有备份和对话不变。`} yes={t`确认清除档案`} onYes={async () => { await change.mutateAsync({ Action: "forget", Pin: s.Binding.Pin }); shown.onOpenChange(false); }} />
      {!!picked.n && <Delegate key={picked.n} s={s} seed={picked.seed} devices={devices} profiles={profiles} open={asking} onOpenChange={setAsking} refresh={refresh} />}
    </Drawer>
  );
}

const cut = (it: { From: number; To: number }) => it.From ? t`${date(it.From)} 至 ${date(it.To)}` : t`${date(it.To)} 之前`;
function Health({ s }: { s: Source }) {
  const cuts = [...(s.Breaks ?? [])].reverse();
  const c = s.Coverage, tracking = s.Binding.Provider === "openlark" && c && (c.Head !== "0" || c.Sequence !== "0" || c.HistoryPending || c.LastCheck || c.GapCount);
  const lines = !tracking ? [] : [
    t`已保存到序号 ${c.Sequence}，网关最近报告到 ${c.Head}。`, c.Head !== c.Sequence && t`网关会过滤未订阅的事件，序号差不能换算成缺失消息数。`, c.GapCount > 0 && c.GapFrom && c.GapTo && t`已记录 ${c.GapCount} 次缺口，最近一次为 ${c.GapFrom} 至 ${c.GapTo}。`,
    ...(s.Binding.HistoryDays > 0 ? [c.HistoryPending ? t`正在补历史，已保存 ${c.HistoryPages} 页。` : t`首次历史补拉已结束。`, c.NeedsDirectory && t`没有会话目录权限，无法核对全部会话。`, c.Checking && t`正在逐页核对已授权的会话。`, !!c.LastCheck && t`最近核对至 ${date(c.LastCheck)}，读取 ${c.CheckedRecords} 条记录。`] : [t`未授权历史读取，仅接收变更。`]),
    s.Gap && t`补拉不能证明所有撤回均已收到，自动处理将保持暂停。`,
  ];
  return (
    <Stack className="gap-1.5">
      {s.Partial && <Notice>{s.Partial}</Notice>}
      {s.Gap && !s.Binding.LiveOnly && <Notice>{t`来源记录有缺口，自动处理已暂停。`}</Notice>}
      <Text block size="xs" tone="soft" className="leading-5">{s.Enabled ? s.Problem || (s.Resuming ? t`正在恢复订阅` : t`同步已开启`) : t`采集已暂停，历史仍可查`} · {s.Updated ? t`上次同步 ${date(s.Updated)}` : t`尚未同步`}</Text>
      {s.Binding.LiveOnly && c && <Text block size="xs" tone="soft" className="leading-5">{t`LarkAgentX 实时消息 · 已存至序号 ${c.Sequence}，插件报告至 ${c.Head}。断线期间可能缺失消息。`}</Text>}
      {!!cuts.length && <Fold name={t`断过的时间`} note={t`最近一次 ${cut(cuts[0]!)}`}><Stack className="gap-1 pt-1">
        <Text block size="xs" tone="soft" className="leading-5">{t`这些时间里的消息可能没收到，委托也没处理。恢复后已经自动接着跑，不用你操作。`}</Text>
        {cuts.map((it) => <Text key={it.To} block size="xs" tone="soft" className="leading-5 tabular-nums">{cut(it)}</Text>)}
      </Stack></Fold>}
      {!!lines.length && <Fold name={t`同步与缺口核对`}><Stack className="gap-1 pt-1">{lines.filter(Boolean).map((line) => <Text key={line as string} block size="xs" tone="soft" className="leading-5 [overflow-wrap:anywhere]">{line}</Text>)}</Stack></Fold>}
    </Stack>
  );
}

const tail = (id: string) => id.slice(-4);
/** Names come from Feishu a little later than the message, and a few never. */
const whoSaid = (r: Entry, s: Source) => r.Sender === s.Binding.Account ? t`我` : r.SenderName || (r.Sender ? t`未知发送人（尾号 ${tail(r.Sender)}）` : r.Kind);
/** What Feishu puts beside a name: the one behind it is no person, or let an app speak for him. */
const marksOf = (r: Entry) => [r.SenderIs === "agent" ? t`数字员工` : r.SenderIs === "bot" && t`机器人`, r.App && (r.AppName ? t`发自 ${r.AppName}` : t`由应用代发`)].filter((it): it is string => !!it);
const whereSaid = (r: Entry) => !r.Chat ? "" : r.Direct ? (r.ChatName && t`和 ${r.ChatName}`) : r.ChatName || t`未知会话（尾号 ${tail(r.Chat)}）`;
const looks = (): Record<string, string> => ({ card: t`卡片`, image: t`图片`, file: t`文件`, video: t`视频`, audio: t`语音`, sticker: t`表情包`, forward: t`合并转发`, place: t`位置`, system: t`系统消息`, person: t`名片`, group: t`群分享`, event: t`日程`, gift: t`红包`, meeting: t`视频会议`, mail: t`邮件` });

/** What was said, as Feishu would show it. Others wrote it, so it loads no pictures. */
function Said({ r }: { r: Entry }) {
  const look = r.Look ? looks()[r.Look] : "", body = r.Shown ?? r.Text;
  return (
    <Stack className="gap-1">
      {look && <Text size="xs" tone="faint">{look}</Text>}
      {!!body && (r.Look ? <Stack className="md max-h-80 overflow-auto [overflow-wrap:anywhere]"><MarkdownMessage evidence content={body} /></Stack>
        : <Text block className="max-h-48 overflow-auto leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]">{body}</Text>)}
      {r.Cut ? <Text size="xs" tone="soft">{t`只存下了前面一部分，全文请在飞书里看。`}</Text> : r.Look === "card" && !body && <Text size="xs" tone="soft">{t`这张卡片读不出内容，请在飞书里看。`}</Text>}
    </Stack>
  );
}

/** One kept message, and what was made of it. */
function Record({ r, s, busy, calm, able, query, send, onFollow }: { r: Entry; s: Source; busy: boolean; calm: boolean; able: boolean; query: string; send: (action: string, args?: object) => void; onFollow: () => void }) {
  const [ids, setIds] = useState(false);
  return (
    <Stack as="article" className="gap-2 border-t py-3">
      <Flex className="items-start justify-between gap-3">
        <Stack className="min-w-0 flex-1 gap-0.5">
          <Flex wrap className="gap-x-2 gap-y-1"><Text strong className="[overflow-wrap:anywhere]">{whoSaid(r, s)}</Text>{r.SenderMail && <Text size="xs" tone="soft" className="[overflow-wrap:anywhere]">{r.SenderMail}</Text>}{marksOf(r).map((it) => <Badge key={it} variant="secondary">{it}</Badge>)}</Flex>
          <Flex wrap className="gap-x-2 gap-y-1">{(r.Direct || r.ChatName) && <Badge variant="outline">{r.Direct ? t`私聊` : t`群聊`}</Badge>}<Text size="xs" tone="soft" className="[overflow-wrap:anywhere]">{[whereSaid(r), date(r.At), r.Metadata && t`仅元信息`].filter(Boolean).join(" · ")}</Text></Flex>
        </Stack>
        <Button variant="ghost" aria-expanded={ids} onClick={() => setIds(!ids)}>{t`编号`}</Button>
      </Flex>
      {ids && <Facts wide of={[[t`会话`, r.ChatOpen || r.Chat], [t`发送人`, r.Sender], [t`消息`, r.ID]]} />}
      <Said r={r} />
      {r.Draft && <Stack className="gap-1 rounded-md bg-fill px-3 py-2"><Text size="xs" tone="soft">{t`私有草稿`}</Text><Text block className="leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]">{r.Draft}</Text></Stack>}
      {["running", "extracting", "pending", "review"].includes(r.Task) && <Text size="xs" tone="soft">{r.Task === "review" ? t`请本人核对` : t`等待处理结果，请稍后重新查询`}</Text>}
      <Flex wrap className="empty:hidden">
        {r.NoteID ? <Button disabled={busy} onClick={() => send("remove-note", { NoteID: r.NoteID })}>{t`取消收录，保留原文`}</Button>
          : s.Agent && r.Review && !s.Gap && !s.Resuming && !s.Partial && <Button disabled={busy} title={t`仅本人和获授权的网页 Agent 可读`} onClick={() => send("keep-note", { Review: r.Review })}>{t`已核对，收录为飞书私有知识`}</Button>}
        {s.Agent && !r.Metadata && ["", "draft", "review", "passed", "capped"].includes(r.Task) && <>
          <Button variant="ghost" disabled={busy || !able || !!r.NoteID} onClick={() => send("extract", { Query: query })}>{t`提炼这条记录`}</Button>
          {(r.Incoming || r.SenderIs === "bot" || r.SenderIs === "agent") && calm && <Button variant="ghost" onClick={onFollow}>{t`跟进这个人在本会话的新消息`}</Button>}
        </>}
      </Flex>
      {s.Agent && <Share r={r} busy={busy} send={(op, args) => send(op, { ...args, Query: query })} />}
    </Stack>
  );
}

/** Another text for a group, in the words the owner lets out. A bot sends it, and only after it was checked. */
function Share({ r, busy, send }: { r: Entry; busy: boolean; send: (action: string, args: object) => void }) {
  const [open, setOpen] = useState(false), [summary, setSummary] = useState(""), [target, setTarget] = useState(""), groups = useQuery({ queryKey: ["groups"], queryFn: groupsApi.list, enabled: open });
  const to = groups.data?.groups.filter((g) => g.voice === "only" && g.open && !g.off) ?? [], one = to.find((g) => g.connection + "/" + g.chat_id === target), x = r.Transfer;
  if (r.Task === "unknown") return <Text block size="xs" tone="bad" role="alert">{t`发送结果未知，请核对原群，不要重复发送。`} {x.By} · {x.Room} · {x.Chat}</Text>;
  if (r.Task === "sent") return <Text block size="xs" tone="soft">{t`飞书已确认`} · {x.By} · {x.Chat} · {x.Receipt}</Text>;
  if (r.Task === "staged") return (
    <Stack className="gap-2 rounded-md bg-fill px-3 py-2">
      <Text size="xs" strong>{t`由机器人发到群里`} · {x.By} → {x.Room} · {x.Chat}</Text><Text block className="leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]">{x.Summary}</Text>
      <Flex wrap><Button variant="primary" disabled={busy || x.Until <= Date.now()} onClick={() => send("confirm", { Transfer: x.ID })}>{t`确认发送此摘要`}</Button><Button variant="ghost" disabled={busy} onClick={() => send("cancel", { Transfer: x.ID })}>{t`取消`}</Button><Text size="xs" tone="soft">{t`确认有效至 ${date(x.Until)}`}</Text></Flex>
    </Stack>
  );
  if (r.Task !== "draft") return null;
  return (
    <Fold name={t`另写一份给群里的摘要`} open={open} onOpenChange={setOpen}>
      <Stack className="gap-3 pt-2">
        <PickField name={t`目标群和机器人`} note={t`只列出指定发言机器人的群。下一步核对内容，确认后才发送。`} placeholder={t`选择目标群`} value={target || undefined} onChange={setTarget} of={to.map((g) => ({ value: g.connection + "/" + g.chat_id, label: `${g.by} → ${g.name || g.chat_id}` }))} />
        <AreaField name={t`可公开的摘要`} placeholder={t`只填写可以发给群成员的内容`} value={summary} onChange={setSummary} />
        <Flex><Button disabled={busy || !one || !summary.trim()} onClick={() => send("stage", { Connection: one?.connection, Chat: one?.chat_id, Summary: summary })}>{t`核对摘要和收件群`}</Button></Flex>
      </Stack>
    </Fold>
  );
}

/** Asked for one conversation at a time. What comes back is shown and not kept. */
function Online({ s, change, busy }: { s: Source; change: (action: string) => void; busy: boolean }) {
  const [query, setQuery] = useState(""), [chat, setChat] = useState(""), live = useMutation({ mutationFn: () => request({ Action: "online", ID: s.ID, Query: query.trim(), Chat: chat.trim() }), retry: false, gcTime: 0 });
  return (
    <Fold name={t`在线搜索 · OpenLark MCP`} onOpenChange={(open) => { if (!open) live.reset(); }}>
      <Stack className="gap-3 pt-2">
        <Text block size="xs" tone="soft" className="leading-5">{t`只查指定会话和已授权的历史时段。结果不加入档案，也不触发规则。需要采集设备在线并配置只读 MCP。`}</Text>
        <TextField name={t`会话编号`} value={chat} onChange={(to) => { setChat(to); live.reset(); }} /><TextField name={t`在线关键词`} value={query} onChange={(to) => { setQuery(to); live.reset(); }} />
        <Flex wrap><Button disabled={!chat.trim() || !query.trim()} loading={live.isPending} onClick={() => live.mutate()}>{t`在线查询`}</Button></Flex>
        <Trouble of={live.error} />
        {live.data?.Incomplete && <Text size="xs" tone="soft" role="status">{t`只显示已核实的部分结果。`}</Text>}
        {live.data?.Live?.length === 0 && !live.data.Incomplete && <Text size="xs" tone="soft">{t`这次在线查询没有匹配记录。`}</Text>}
        {live.data?.Live?.map((r) => <Stack key={r.ID} className="gap-1 border-t pt-2"><Text size="xs" tone="soft" className="[overflow-wrap:anywhere]">{date(r.At)} · {r.Chat} · {r.Sender} · {r.ID}</Text><Text block className="leading-6 whitespace-pre-wrap">{r.Text}</Text></Stack>)}
        {s.Agent && <CheckField name={t`网页对话里的 Agent 也能这样按会话查`} checked={s.Online} disabled={busy} onChange={(on) => change(on ? "allow-online" : "deny-online")} />}
      </Stack>
    </Fold>
  );
}

const rangeOf = (r: Delegation) => r.Anchor ? t`只跟进对消息 ${r.Anchor} 的直接回复` : r.Thread ? t`只跟进话题 ${r.Thread}` : [r.Chat ? "" : t`所有会话`, r.Sender ? t`这个人的新消息` : r.Bots ? t`所有人和机器人的新消息` : t`所有人的新消息`].filter(Boolean).join(" · ");
const placeOf = (r: Delegation, devices: Device[], tierName: (id: string) => string) => [r.Tier ? tierName(r.Tier) : r.Profile ? t`档案指定的模型` : tierName(LIGHT), r.Executor ? t`只用 ${devices.find((d) => d.ID === r.Executor)?.Name || r.Executor}` : t`自动选设备`].join(" · ");
const Terms = ({ r, devices, chat, sender, tierName, writer }: { r: Delegation; devices: Device[]; chat?: string; sender?: string; tierName: (id: string) => string; writer?: Writer | null }) => <Facts wide of={[
  [t`跟进谁`, [r.Chat ? chat || r.Chat : t`所有会话`, r.Sender ? sender || r.Sender : t`任何人`].join(" · ")], [t`范围`, rangeOf(r)], [t`什么情况`, r.When || t`每条都处理`], [t`谁来写`, `${r.ProfileName || t`个人拟稿助理`} · ${placeOf(r, devices, tierName)}`], [t`交给谁`, writer !== undefined && writerNow(writer, devices)],
  [t`多少次`, [r.Once ? t`只处理一次` : r.Hourly ? t`每小时最多 ${r.Hourly} 次` : t`沿用原委托`, r.DelaySeconds > 0 && t`等待 ${r.DelaySeconds} 秒`, r.Until > 0 ? t`截至 ${date(r.Until)}` : t`一直有效，直到你停掉`].filter(Boolean).join(" · ")], [t`要求`, r.Instruction]]} />;

function Rule({ s, r, devices, busy, onStop }: { s: Source; r: Delegation; devices: Device[]; busy: boolean; onStop: () => void }) {
  const tierName = useTierName(), [open, setOpen] = useState(false), who = s.Called?.[r.Sender], named = r.Label || (r.Sender ? who || r.Sender : s.Called?.[r.Chat] || r.Chat), p = s.Progress?.[r.ID], log = useQuery({ queryKey: ["personal-work", s.ID, r.ID], queryFn: () => request({ Action: "work", ID: s.ID, RuleID: r.ID }), enabled: open, retry: false, gcTime: 0, refetchInterval: open ? 15_000 : false });
  const state = r.Until && r.Until <= Date.now() ? t`已到期` : s.Gap || s.Problem || s.Resuming || s.Partial ? t`暂停处理` : p?.Running ? t`正在拟稿` : r.Once && p && p.Calls > p.Passed ? t`一次委托已使用` : p?.Waiting ? t`等待处理` : t`等待新消息`;
  return (
    <>
      <Row title={named} opens={t`看「${named}」的处理记录`} onOpen={() => setOpen(true)} note={[rangeOf(r), p && t`已调用 ${p.Calls} 次，${p.Drafts} 条草稿，${p.Review} 条待核对`, !!p?.Passed && t`${p.Passed} 条不是这类事`, !!p?.Capped && t`${p.Capped} 条到上限没处理`, !!p?.Next && t`下次最早 ${date(p.Next)}`].filter(Boolean).join(" · ")} value={state} control={[<Button key="stop" disabled={busy} onClick={onStop}>{t`接手并停止`}</Button>]} />
      <Dialog open={open} onOpenChange={setOpen} title={named} note={t`只写草稿给你看，不替你发。`}>
        <Terms r={r} tierName={tierName} devices={devices} chat={s.Called?.[r.Chat]} sender={who} />
        {!log.data ? log.error ? <Trouble of={log.error} /> : <Reading of={log} /> : !log.data.Records?.length ? <Text size="xs" tone="soft">{t`还没有匹配的新消息。`}</Text> : log.data.Records.map((it) => (
          <Stack key={it.Key} className="gap-1 border-t pt-3">
            <Text size="xs" tone="soft" className="[overflow-wrap:anywhere]">{[whoSaid(it, s), whereSaid(it), date(it.At)].filter(Boolean).join(" · ")}</Text><Said r={it} />
            {it.Draft && <Text block tone="soft" className="leading-6 whitespace-pre-wrap">{t`私有草稿`} · {it.Draft}</Text>}
            {it.Task === "unknown" ? <Text size="xs" tone="bad" role="alert">{t`发送结果未知，请核对原群，不要重复发送。`}</Text> : <Text size="xs" tone="soft">{it.Task === "pending" && !!it.Due ? t`最早处理时间 ${date(it.Due)}` : it.Task === "running" ? t`正在拟稿` : it.Task === "review" ? t`请本人核对` : it.Task === "passed" ? t`不是这类事，没写` : it.Task === "capped" ? t`到次数上限，没处理` : ""}</Text>}
          </Stack>
        ))}
      </Dialog>
    </>
  );
}

/** It is tried on what came in lately before it counts, and only that very setting can then be turned on. */
function Delegate({ s, seed, devices, profiles, refresh, ...shown }: Shown & { s: Source; /** The message it was started from, if any */ seed?: Entry; devices: Device[]; profiles: Device[]; refresh: () => void }) {
  const [label, setLabel] = useState(""), [job, setJob] = useState(""), [profile, setProfile] = useState(""), [scope, setScope] = useState(seed?.Thread ? "thread" : "chat"), [chat, setChat] = useState<string>(), [sender, setSender] = useState(""), [bots, setBots] = useState(false), [when, setWhen] = useState(""), [once, setOnce] = useState(!!seed), [hours, setHours] = useState(seed ? "24" : "168"), [limit, setLimit] = useState("3"), [delay, setDelay] = useState("0"), [tier, setTier] = useState(LIGHT), [executor, setExecutor] = useState(""), tiers = useTierOptions(), tierName = useTierName();
  const known = useQuery({ queryKey: ["personal-known", s.ID], queryFn: () => request({ Action: "known", ID: s.ID }), enabled: shown.open && !seed, gcTime: 0, retry: false }), all = known.data?.Known ?? [], nameOf = (id?: string) => all.find((it) => it.ID === id)?.Name;
  const about = { Chat: chat ?? "", Sender: sender, Bots: !sender && bots }, aimed = !!seed || (chat !== undefined && !!(chat || sender));
  const data = { ID: s.ID, ...(seed && { Key: seed.Key, Scope: scope }), Hours: Number(hours), Rule: { ...(!seed && about), When: when, Label: label, Tier: tier, Executor: executor, Instruction: job, Profile: profile, Once: once, Hourly: once ? 1 : Number(limit), DelaySeconds: Number(delay) } };
  const trial = useMutation({ mutationFn: request, retry: false }), enable = useMutation({ mutationFn: request, retry: false, onSuccess: () => { refresh(); shown.onOpenChange(false); } });
  const seen = JSON.stringify(trial.variables) === JSON.stringify({ Action: "preview-rule", ...data }) ? trial.data?.Trial : undefined;
  return (
    <Dialog hold {...shown} title={t`新建场景委托`} note={t`仅使用所选档案的职责和表达方式。只能生成私有草稿，不能调用工具、审批或发送。`}
      foot={<><Button disabled={!aimed || !job.trim() || enable.isPending} loading={trial.isPending} onClick={() => trial.mutate({ Action: "preview-rule", ...data })}>{t`预演匹配`}</Button><Button variant="primary" disabled={!seen} loading={enable.isPending} onClick={() => seen && enable.mutate({ Action: "rule", ...data, Pin: seen.Pin, PreviewAt: seen.At })}>{t`确认委托拟稿`}</Button></>}>
      <TextField name={t`事项名称`} maxLength={50} value={label} onChange={setLabel} />
      {!seed ? <>
        <LookupField name={t`盯哪个会话`} placeholder={known.isFetching ? t`正在读会话` : t`选一个群或私聊`} hint={t`搜群名、人名或 oc_ 编号`} none={t`没有这个会话。档案里收到过消息的才会出现。`} value={chat} onChange={setChat}
          of={[{ value: "", label: t`所有会话`, note: t`要再选一个人` }, ...all.filter((it) => it.Kind === "chat").map((it) => ({ value: it.ID, label: it.Direct ? t`和 ${it.Name} 的私聊` : it.Name, note: it.Open?.slice(0, 11) }))]} />
        <LookupField name={t`谁发的`} hint={t`搜人名或邮箱前缀`} none={t`没有这个人。档案里发过消息的才会出现。`} value={sender} onChange={setSender} error={chat === "" && !sender && t`盯所有会话时，要选定一个人。`}
          of={[{ value: "", label: t`任何人` }, ...all.filter((it) => it.Kind === "person").map((it) => ({ value: it.ID, label: it.Name, note: it.Is === "agent" ? t`数字员工` : it.Is === "bot" ? t`机器人` : it.Mail }))]} />
        {!sender && <CheckField name={t`机器人和数字员工发的也算`} note={t`比如告警、巡检、工单通知。`} checked={bots} onChange={setBots} />}
        <Trouble of={known.error} />
      </> : <PickField name={t`跟进范围`} value={scope} onChange={setScope} of={[{ value: "chat", label: t`这个人在本会话的新消息` }, ...(seed.Thread ? [{ value: "thread", label: t`仅当前话题` }] : []), { value: "reply", label: t`仅直接回复这条消息` }]} />}
      <AreaField name={t`什么情况才处理`} rows={2} maxLength={300} placeholder={t`例：有人问缓存迁移的进度，或者催我审批`} note={t`由模型逐条判断，每小时最多看 60 条，不符合的不写草稿。留空就每条都处理。`} value={when} onChange={setWhen} />
      <PickField name={t`执行档案`} value={profile} onChange={setProfile} of={[{ value: "", label: t`个人拟稿助理` }, ...profiles.map((p) => ({ value: p.ID, label: p.Name }))]} />
      <AreaField name={t`拟稿要求`} value={job} onChange={setJob} />
      <ChipsField name={t`执行次数`} value={once ? "once" : "repeat"} onChange={(to) => setOnce(to === "once")} of={[{ value: "once", label: t`只处理一次` }, { value: "repeat", label: t`持续跟进` }]} />
      <Flex wrap className="items-start *:flex-1 *:basis-32">
        {!once && <TextField type="number" min={1} max={20} name={t`每小时上限`} value={limit} onChange={setLimit} />}
        <PickField name={t`有效期`} value={hours} onChange={setHours} of={[{ value: "24", label: t`1 天` }, { value: "168", label: t`7 天` }, { value: "720", label: t`30 天` }, { value: "-1", label: t`一直有效` }]} /><TextField type="number" min={0} max={3600} name={t`等待秒数`} value={delay} onChange={setDelay} />
      </Flex>
      <Fold name={t`单独指定谁来写`} note={placeOf({ Tier: tier, Executor: executor } as Delegation, devices, tierName)}>
        <Stack className="gap-3 pt-2">
          <Flex wrap className="items-start *:flex-1 *:basis-52"><PickField name={t`档位`} value={tier} onChange={setTier} of={tiers} /><PickField name={t`设备`} value={executor} onChange={setExecutor} of={[{ value: "", label: t`自动选设备` }, ...devices.map((d) => ({ value: d.ID, label: d.Name }))]} /></Flex>
          <Text block size="xs" tone="soft" className="leading-5">{t`额度用完会换这一档里的下一个。指定了设备，就只在那台上找，它离线超过 5 分钟就转给你核对。所选档案自带模型时，按档案的来。`}</Text>
        </Stack>
      </Fold>
      <Trouble of={trial.error ?? enable.error} />
      {seen && <Stack className="gap-3 border-t pt-3"><Text block className="leading-6">{t`最近 ${seen.Sample} 条里有 ${seen.Matches} 条符合范围。预演不调用模型，历史不会触发。`}{seen.Rule.When && t`是不是你说的情况，要等新消息来了由模型判断。`}</Text><Terms r={seen.Rule} tierName={tierName} writer={seen.Writer ?? null} devices={devices} chat={seed ? seed.ChatName : nameOf(seen.Rule.Chat)} sender={seed ? seed.SenderName : nameOf(seen.Rule.Sender)} /></Stack>}
    </Dialog>
  );
}
