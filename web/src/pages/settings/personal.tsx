import { t } from "@lingui/core/macro";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { groupsApi } from "@/api/groups";
import { request, type Device, type Entry, type Input, type Source, type Writer } from "@/api/personal";
import { Button } from "@/components/kit/button";
import { Confirm, Dialog, Drawer } from "@/components/kit/dialog";
import { AreaField, CheckField, Find, PickField, SwitchField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Notice, Sec } from "@/components/kit/page";
import { Facts, Fold, Row, Tag, type Tone } from "@/components/kit/parts";
import { Badge } from "@/components/ui/badge";
import { toast } from "@/components/shell/Toast";
import { Reading } from "@/components/Unread";
import { Said, Who } from "../messages/said";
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
            return <Row key={s.ID} title={s.Binding.Name} opens={t`打开 ${s.Binding.Name}`} onOpen={() => { setSeen(s.ID); setOpen(true); }} note={[devices.find((d) => d.ID === s.Node)?.Name, accountOf(s), t`保留 ${s.Days} 天`].filter(Boolean).join(" · ")} value={<Tag tone={tone}>{word}</Tag>} />;
          })}
          {!list.length && <Row title={<Text tone="soft">{t`还没有来源。选一台已经登记好只读来源的设备，核对账号后开始。`}</Text>} />}
        </Sec>
        <Text block size="xs" tone="soft" className="leading-5">{t`个人资料存在 Alex 所在的设备上，和机器人的群聊权限分开。只读，不会用你的身份发消息。`}</Text>
      </Stack>
      {one && <Archive key={one.ID} s={one} able={!!q.data.Writer} open={open} onOpenChange={setOpen} refresh={() => void q.refetch()} />}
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

function Archive({ s, able, refresh, ...shown }: Shown & { s: Source; able: boolean; refresh: () => void }) {
  const [forget, setForget] = useState(false), [text, setText] = useState("");
  const search = useMutation({ mutationFn: (Query: string) => request({ Action: "search", ID: s.ID, Query }) }), rows = search.data?.Records;
  const change = useMutation({
    mutationFn: (q: Input) => request({ ...q, ID: s.ID }),
    onError: () => { if (search.data) search.mutate(search.variables ?? ""); },
    onSuccess: (_, args) => { refresh(); if (args.Action === "forget") search.reset(); else if (search.data) search.mutate(search.variables ?? ""); },
  });
  const send = (Action: string, args = {}) => change.mutate({ Action, ...args }), busy = change.isPending;
  return (
    <Drawer wide {...shown} title={s.Binding.Name} note={`${s.Binding.Provider} · ${accountOf(s)} · ${t`保留 ${s.Days} 天`}`}>
      <Health s={s} />
      <SwitchField name={t`收新消息`} note={t`关掉后历史仍然能查，新消息不再收，也不再整理。`} checked={s.Enabled} disabled={busy} onChange={(on) => send(on ? "resume" : "pause")} />
      <SwitchField name={t`允许网页对话里的 Agent 检索`} note={t`只有你自己在网页上的对话能用。`} checked={s.Agent} disabled={busy} onChange={(on) => send(on ? "allow" : "deny")} />
      <Trouble of={change.error} />

      {s.Binding.LiveOnly && <Sec name={t`整理`}><Row title={t`@我的、私聊我的和重点群`} opens={t`去消息页`} to="/messages" note={t`整理成谁要你做什么，在「消息」页看，也在那里开关。`} /></Sec>}

      <Sec bare name={t`查档案`}>
        <Stack as="form" onSubmit={(e) => { e.preventDefault(); search.mutate(text); }}><Flex><Find grow hint={t`搜索个人档案`} placeholder={t`正文、群名、人名或 oc_ 编号，留空查最近记录`} value={text} onChange={setText} /><Button type="submit" loading={search.isPending}>{t`查档案`}</Button></Flex></Stack>
        <Trouble of={search.error} />
        {rows?.length === 0 && <Text block size="xs" tone="soft" className="pt-1">{t`已同步的范围内没有匹配记录。`}</Text>}
        {rows?.map((r) => <Record key={r.Key} r={r} s={s} busy={busy} able={able} send={(op, args) => send(op, { ...args, Key: r.Key })} query={search.variables ?? ""} />)}
      </Sec>

      {s.Binding.Provider === "openlark" && s.Binding.HistoryDays > 0 && s.Enabled && !s.Resuming && <Online s={s} busy={busy} change={send} />}
      {!s.Enabled && !s.Agent && <Sec name={t`不要了`}><Row title={t`清除个人档案`} note={t`删掉存着的原文、索引和草稿。飞书里的原件、已有的备份和对话不变。`} control={[<Button key="forget" variant="destructive" onClick={() => setForget(true)}>{t`清除`}</Button>]} /></Sec>}
      <Confirm danger open={forget} onOpenChange={setForget} title={t`清除个人档案？`} note={t`清除这个账号在 Alex 里的原文、索引和草稿，无法撤销。飞书原件、已有备份和对话不变。`} yes={t`确认清除档案`} onYes={async () => { await change.mutateAsync({ Action: "forget", Pin: s.Binding.Pin }); shown.onOpenChange(false); }} />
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
        <Text block size="xs" tone="soft" className="leading-5">{t`这些时间里的消息可能没收到，也就没有整理。恢复后已经自动接着收，不用你操作。`}</Text>
        {cuts.map((it) => <Text key={it.To} block size="xs" tone="soft" className="leading-5 tabular-nums">{cut(it)}</Text>)}
      </Stack></Fold>}
      {!!lines.length && <Fold name={t`同步与缺口核对`}><Stack className="gap-1 pt-1">{lines.filter(Boolean).map((line) => <Text key={line as string} block size="xs" tone="soft" className="leading-5 [overflow-wrap:anywhere]">{line}</Text>)}</Stack></Fold>}
    </Stack>
  );
}

const tail = (id: string) => id.slice(-4);
/** Names come from Feishu a little later than the message, and a few never. */
const whoSaid = (r: Entry, s: Source) => r.Sender === s.Binding.Account ? t`我` : r.SenderName || (r.Sender ? t`未知发送人（尾号 ${tail(r.Sender)}）` : r.Kind);
const whereSaid = (r: Entry) => !r.Chat ? "" : r.Direct ? (r.ChatName && t`和 ${r.ChatName}`) : r.ChatName || t`未知会话（尾号 ${tail(r.Chat)}）`;
/** One kept message, and what was made of it. */
function Record({ r, s, busy, able, query, send }: { r: Entry; s: Source; busy: boolean; able: boolean; query: string; send: (action: string, args?: object) => void }) {
  const [ids, setIds] = useState(false);
  return (
    <Stack as="article" className="gap-2 border-t py-3">
      <Flex className="items-start justify-between gap-3">
        <Stack className="min-w-0 flex-1 gap-0.5">
          <Who r={r} name={whoSaid(r, s)} />
          <Flex wrap className="gap-x-2 gap-y-1">{(r.Direct || r.ChatName) && <Badge variant="outline">{r.Direct ? t`私聊` : t`群聊`}</Badge>}<Text size="xs" tone="soft" className="[overflow-wrap:anywhere]">{[whereSaid(r), date(r.At), r.Metadata && t`仅元信息`].filter(Boolean).join(" · ")}</Text></Flex>
        </Stack>
        <Button variant="ghost" aria-expanded={ids} onClick={() => setIds(!ids)}>{t`编号`}</Button>
      </Flex>
      {ids && <Facts wide of={[[t`会话`, r.ChatOpen || r.Chat], [t`发送人`, r.Sender], [t`消息`, r.ID]]} />}
      <Said r={r} />
      {r.Draft && <Stack className="gap-1 rounded-md bg-fill px-3 py-2"><Text size="xs" tone="soft">{t`私有草稿`}</Text><Text block className="leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]">{r.Draft}</Text></Stack>}
      {["extracting", "review"].includes(r.Task) && <Text size="xs" tone="soft">{r.Task === "review" ? t`请本人核对` : t`等待处理结果，请稍后重新查询`}</Text>}
      <Flex wrap className="empty:hidden">
        {r.NoteID ? <Button disabled={busy} onClick={() => send("remove-note", { NoteID: r.NoteID })}>{t`取消收录，保留原文`}</Button>
          : s.Agent && r.Review && !s.Gap && !s.Resuming && !s.Partial && <Button disabled={busy} title={t`仅本人和获授权的网页 Agent 可读`} onClick={() => send("keep-note", { Review: r.Review })}>{t`已核对，收录为飞书私有知识`}</Button>}
        {s.Agent && !r.Metadata && ["", "draft", "review"].includes(r.Task) && <>
          <Button variant="ghost" disabled={busy || !able || !!r.NoteID} onClick={() => send("extract", { Query: query })}>{t`提炼这条记录`}</Button>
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
