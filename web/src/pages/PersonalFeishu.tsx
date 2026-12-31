import { t } from "@lingui/core/macro";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { groupsApi } from "@/api/groups";
import { reqJSON, webHeaders } from "@/api/client";
import { Button } from "@/components/affect/button-clean";

type Binding = {
  Name: string; Provider: string; LiveOnly?: boolean; Tenant: string; Account: string; Pin: string;
  HistoryDays: number; DocIDs?: string[]; Chats?: string[]; Exclude?: string[]; Calendar: boolean; Documents: boolean;
};
type Device = { ID: string; Name: string };
type Source = {
  ID: string; Binding: Binding; Node: string; Days: number; Updated: number; Enabled: boolean;
  Agent: boolean; Online: boolean; Gap: boolean; Problem: string; Partial?: string; Resuming?: boolean;
  Coverage?: {
    Sequence: string; Head: string; HistoryPending: boolean; HistoryPages: number;
    Checking: boolean; LastCheck: number; CheckedRecords: number; NeedsDirectory: boolean;
    GapCount: number; GapFrom?: string; GapTo?: string;
  };
  Rules?: Delegation[]; Progress?: Record<string, Progress>;
};
type Entry = {
  Review?: string; NoteID?: string; Revision?: string;
  Transfer: { ID: string; By: string; Room: string; Chat: string; Summary: string; Until: number; Receipt: string };
  Thread?: string; Due?: number; RuleID?: string; Key: string; Kind: string; ID: string; Chat: string; Sender: string; At: number;
  Text: string; Draft: string; Task: string; Metadata: boolean; Incoming: boolean;
};
type Citation = {
  Source: string; Name: string; NoteID: string; Key: string; Content: string; Object: string;
  Kind: string; Chat: string; Sender: string; Revision: string; At: number; Excerpt: string;
};
type View = { Trial?: Trial; Profiles?: Device[]; Notes?: Citation[]; Live?: Entry[]; Incomplete?: boolean; Names?: string[]; Sources: Source[]; Devices: Device[] | null; Preview?: Binding; Records?: Entry[] };
type Input = { Action: string; [name: string]: unknown };
function request(data: Input) {
  return reqJSON<View>("/api/v1/channels/feishu/personal", {
    method: "POST", headers: webHeaders, cache: "no-store", body: JSON.stringify(data),
  });
}
const small = "text-[12px] leading-relaxed text-[var(--ink-3)] [overflow-wrap:anywhere]";
const line = "flex flex-wrap items-center gap-2";
const field = "max-w-full rounded-lg border border-[var(--hairline)] bg-[var(--surface)] px-2 py-1.5 text-[13px]";
const date = (ms: number) => new Date(ms).toLocaleString();

function DevicePicker({ devices, value, change, label }: { devices: Device[]; value: string; change: (s: string) => void; label: string }) {
  return <select className={field} aria-label={label} value={value} onChange={e => change(e.target.value)}>
    <option value="">{label}</option>
    {devices.map(d => <option key={d.ID} value={d.ID}>{d.Name}</option>)}
  </select>;
}

function Transfer({ entry: r, busy, send }: { entry: Entry; busy: boolean; send: (action: string, args: object) => void }) {
  const [open, setOpen] = useState(false);
  const [summary, setSummary] = useState("");
  const [target, setTarget] = useState("");
  const groups = useQuery({ queryKey: ["groups"], queryFn: groupsApi.list, enabled: open });
  const targets = groups.data?.groups.filter(g => g.voice === "only" && g.open && !g.off) ?? [];
  const selected = targets.find(g => g.connection + "/" + g.chat_id === target);
  const x = r.Transfer;
  if (r.Task === "unknown") return <p role="alert" className={small}>{t`发送结果未知，请核对原群，不要重复发送。`} {x.By} · {x.Room} · {x.Chat}</p>;
  if (r.Task === "sent") return <p className={small}>{t`飞书已确认`} · {x.By} · {x.Chat} · {x.Receipt}</p>;
  if (r.Task === "staged") return <div className="grid gap-2 rounded-lg border border-[var(--hairline)] p-3">
    <strong className="text-sm">{t`由机器人发到群里`} · {x.By} → {x.Room} · {x.Chat}</strong>
    <p className="whitespace-pre-wrap text-sm [overflow-wrap:anywhere]">{x.Summary}</p>
    <div className={line}>
      <Button size="sm" variant="secondary" disabled={busy} onClick={() => send("cancel", { Transfer: x.ID })}>{t`取消`}</Button>
      <Button size="sm" disabled={busy || x.Until <= Date.now()} onClick={() => send("confirm", { Transfer: x.ID })}>{t`确认发送此摘要`}</Button>
      <span className={small}>{t`确认有效至 ${date(x.Until)}`}</span>
    </div>
  </div>;
  if (r.Task !== "draft") return null;
  return <details onToggle={e => setOpen(e.currentTarget.open)} className={small}>
    <summary className="cursor-pointer">{t`另写一份给群里的摘要`}</summary>
    <div className="mt-2 grid gap-2">
      <p>{t`只列出指定发言机器人的群。下一步核对内容，确认后才发送。`}</p>
      <select className={field + " min-w-0"} aria-label={t`目标群和机器人`} value={target} onChange={e => setTarget(e.target.value)}>
        <option value="">{t`选择目标群`}</option>
        {targets.map(g => <option key={g.connection + "/" + g.chat_id} value={g.connection + "/" + g.chat_id}>{g.by} → {g.name || g.chat_id}</option>)}
      </select>
      <textarea className={field} aria-label={t`可公开的摘要`} placeholder={t`只填写可以发给群成员的内容`} value={summary} onChange={e => setSummary(e.target.value)} />
      <Button size="sm" disabled={busy || !selected || !summary.trim()} onClick={() => send("stage", { Connection: selected?.connection, Chat: selected?.chat_id, Summary: summary })}>{t`核对摘要和收件群`}</Button>
    </div>
  </details>;
}

function SourceProgress({ source: s }: { source: Source }) {
  const c = s.Coverage;
  const tracking = s.Binding.Provider === "openlark" && c && (c.Head !== "0" || c.Sequence !== "0" || c.HistoryPending || c.LastCheck || c.GapCount);
  return <div className={small}>
    <p>{s.Enabled ? s.Problem || (s.Resuming ? t`正在恢复订阅` : t`同步已开启`) : t`采集已暂停，历史仍可查`} · {s.Updated ? t`上次同步 ${date(s.Updated)}` : t`尚未同步`}</p>
    {s.Binding.LiveOnly && c && <p>{t`LarkAgentX 实时消息 · 已存至序号 ${c.Sequence}，插件报告至 ${c.Head}。断线期间可能缺失消息。`}</p>}
    {s.Partial && <p role="alert">{s.Partial}</p>}
    {s.Gap && <p role="alert">{t`来源记录有缺口，自动处理已暂停。`}</p>}
    {!!tracking && c && <details className="mt-1">
      <summary className="cursor-pointer text-[var(--ink-2)]">{t`同步与缺口核对`}</summary>
      <div className="mt-1 grid gap-1">
        <p>{t`已保存到序号 ${c.Sequence}，网关最近报告到 ${c.Head}。`}</p>
        {c.Head !== c.Sequence && <p>{t`网关会过滤未订阅的事件，序号差不能换算成缺失消息数。`}</p>}
        {c.GapCount > 0 && c.GapFrom && c.GapTo && <p>{t`已记录 ${c.GapCount} 次缺口，最近一次为 ${c.GapFrom} 至 ${c.GapTo}。`}</p>}
        {s.Binding.HistoryDays > 0 ? <>
          <p>{c.HistoryPending ? t`正在补历史，已保存 ${c.HistoryPages} 页。` : t`首次历史补拉已结束。`}</p>
          {c.NeedsDirectory && <p>{t`没有会话目录权限，无法核对全部会话。`}</p>}
          {c.Checking && <p>{t`正在逐页核对已授权的会话。`}</p>}
          {!!c.LastCheck && <p>{t`最近核对至 ${date(c.LastCheck)}，读取 ${c.CheckedRecords} 条记录。`}</p>}
        </> : <p>{t`未授权历史读取，仅接收变更。`}</p>}
        {s.Gap && <p>{t`补拉不能证明所有撤回均已收到，自动处理将保持暂停。`}</p>}
      </div>
    </details>}
  </div>;
}

/** Explicit opt-in for a live read. Results never enter the stored list. */
function OnlineSearch({ source: s, change, busy }: { source: Source; change: (action: string) => void; busy: boolean }) {
  const [query, setQuery] = useState("");
  const [chat, setChat] = useState("");
  const live = useMutation({ mutationFn: () => request({ Action: "online", ID: s.ID, Query: query.trim(), Chat: chat.trim() }), retry: false, gcTime: 0 });
  return <details className={small} onToggle={e => { if (!e.currentTarget.open) live.reset(); }}>
    <summary className="cursor-pointer text-[var(--ink-2)]">{t`在线搜索 · OpenLark MCP`}</summary>
    <div className="mt-2 grid gap-2">
      <p>{t`只查指定会话和已授权的历史时段。结果不加入档案，也不触发规则。需要采集设备在线并配置只读 MCP。`}</p>
      <form className={line} onSubmit={e => { e.preventDefault(); live.mutate(); }}>
        <input className={field} aria-label={t`会话编号`} placeholder={t`会话编号`} value={chat} onChange={e => { setChat(e.target.value); live.reset(); }} />
        <input className={field} aria-label={t`在线关键词`} placeholder={t`在线关键词`} value={query} onChange={e => { setQuery(e.target.value); live.reset(); }} />
        <Button size="sm" type="submit" disabled={!chat.trim() || !query.trim()} loading={live.isPending}>{t`在线查询`}</Button>
      </form>
      {live.error && <p role="alert">{live.error.message}</p>}
      {live.data?.Incomplete && <p role="status">{t`只显示已核实的部分结果。`}</p>}
      {live.data?.Live?.length === 0 && !live.data.Incomplete && <p>{t`这次在线查询没有匹配记录。`}</p>}
      {live.data?.Live?.map(r => <div key={r.ID}>
        <p>{date(r.At)} · {r.Chat} · {r.Sender} · {r.ID}</p>
        <p className="whitespace-pre-wrap text-[var(--ink)]">{r.Text}</p>
      </div>)}
      {s.Agent && <div><Button size="sm" variant="secondary" disabled={busy} onClick={() => change(s.Online ? "deny-online" : "allow-online")}>
        {s.Online ? t`撤销 Agent 在线查询` : t`另行允许本人网页 Agent 按会话在线查询`}
      </Button></div>}
    </div>
  </details>;
}

export function PersonalKnowledge() {
  const [open, setOpen] = useState(false);
  const [text, setText] = useState("");
  const [query, setQuery] = useState("");
  const notes = useQuery({
    queryKey: ["personal-feishu-library", query],
    queryFn: () => request({ Action: "library", Query: query }),
    enabled: open, gcTime: 0, retry: false, refetchInterval: open ? 15000 : false,
  });
  const remove = useMutation({
    mutationFn: (n: Citation) => request({ Action: "remove-note", ID: n.Source, Key: n.Key, NoteID: n.NoteID }),
    onSettled: () => void notes.refetch(),
  });
  return <details className="mb-3 rounded-xl border border-[var(--hairline)] p-3" onToggle={e => setOpen(e.currentTarget.open)}>
    <summary className="cursor-pointer text-sm font-medium">{t`飞书私有知识`}</summary>
    {open && <div className="mt-2 grid gap-2">
      <p className={small}>{t`仅本人和获授权的网页 Agent 可读。来源撤回、修改或过期后，同步到的变更会让关联知识失效。`}</p>
      <form className={line} onSubmit={e => { e.preventDefault(); setQuery(text.trim()); }}>
        <input className={field} aria-label={t`搜索飞书私有知识`} placeholder={t`搜索飞书私有知识`} value={text} onChange={e => setText(e.target.value)} />
        <Button size="sm" type="submit">{t`搜索`}</Button>
      </form>
      {(notes.error || remove.error) && <p role="alert" className={small}>{(notes.error || remove.error)?.message}</p>}
      {!notes.error && notes.data?.Notes?.length === 0 && <p className={small}>{t`没有匹配的已审核知识。可在渠道页核对原文后收录。`}</p>}
      {!notes.error && notes.data?.Notes?.map(n => <article key={n.NoteID} className="grid min-w-0 gap-1.5 border-t border-[var(--hairline)] py-2 [overflow-wrap:anywhere]">
        <p className="whitespace-pre-wrap text-sm">{n.Content}</p>
        <div className={small}>{n.Name} · {date(n.At)} · {n.Chat || n.Kind} · {n.Sender} · {n.Object} {n.Revision}</div>
        <details className={small}><summary className="cursor-pointer">{t`核对原文片段`}</summary><p className="whitespace-pre-wrap">{n.Excerpt}</p></details>
        <div><Button size="sm" variant="secondary" disabled={remove.isPending} onClick={() => remove.mutate(n)}>{t`取消收录，保留原文`}</Button></div>
      </article>)}
    </div>}
  </details>;
}

type Delegation = {
  ID: string; Label: string; ProfileName: string; Model: string; Executor: string; Harness: string;
  Chat: string; Sender: string; Thread: string; Anchor: string; Instruction: string;
  DelaySeconds: number; Hourly: number; Until: number; Once: boolean;
};
type Progress = { Waiting: number; Running: number; Drafts: number; Review: number; Calls: number; Next: number; Last: number };
type Trial = { Pin: string; At: number; Matches: number; Sample: number; Rule: Delegation };

function Scope({ rule: r, devices }: { rule: Delegation; devices: Device[] }) {
  const target = r.Anchor ? t`只跟进对消息 ${r.Anchor} 的直接回复` : r.Thread ? t`只跟进话题 ${r.Thread}` : t`该人在此会话的全部新消息`;
  return <div className={small}>
    <p>{r.Chat} · {r.Sender} · {target}</p>
    <p>{r.ProfileName || t`个人拟稿助理`} · {devices.find(d => d.ID === r.Executor)?.Name || r.Executor} · {r.Harness} {r.Model}</p>
    <p>{r.Once ? t`只处理一次` : r.Hourly ? t`每小时最多 ${r.Hourly} 次` : t`沿用原委托`}
      {r.DelaySeconds > 0 && t`，等待 ${r.DelaySeconds} 秒`}{r.Until > 0 && t`，截至 ${date(r.Until)}`}</p>
    <p>{r.Instruction}</p>
  </div>;
}

function RuleLog({ source, rule }: { source: string; rule: string }) {
  const [open, setOpen] = useState(false);
  const rows = useQuery({
    queryKey: ["personal-work", source, rule],
    queryFn: () => request({ Action: "work", ID: source, RuleID: rule }),
    enabled: open, retry: false, gcTime: 0, refetchInterval: open ? 15000 : false,
  });
  return <details className={small} onToggle={e => setOpen(e.currentTarget.open)}>
    <summary className="cursor-pointer text-[var(--ink-2)]">{t`处理记录`}</summary>
    {open && rows.error && <p role="alert">{rows.error.message}</p>}
    {open && !rows.error && rows.data?.Records?.length === 0 && <p>{t`还没有匹配的新消息。`}</p>}
    {open && !rows.error && rows.data?.Records?.map(r => <section key={r.Key} className="mt-2 grid gap-1 border-t border-[var(--hairline)] pt-2">
      <div>{date(r.At)} · {r.ID}</div>
      <p className="whitespace-pre-wrap">{r.Text}</p>
      {r.Draft && <p className="whitespace-pre-wrap text-[var(--ink)]">{t`私有草稿`} · {r.Draft}</p>}
      {r.Task === "pending" && !!r.Due && <p>{t`最早处理时间 ${date(r.Due)}`}</p>}
      {r.Task === "running" && <p>{t`正在拟稿`}</p>}
      {r.Task === "review" && <p>{t`请本人核对`}</p>}
      {r.Task === "unknown" && <p role="alert">{t`发送结果未知，请核对原群，不要重复发送。`}</p>}
    </section>)}
  </details>;
}

function Delegations({ source: s, devices, stop, busy }: {
  source: Source; devices: Device[]; stop: (id: string) => void; busy: boolean;
}) {
  if (!s.Rules?.length) return null;
  return <section className="grid gap-2" aria-label={t`场景委托`}>
    {s.Rules.map(r => {
      const p = s.Progress?.[r.ID];
      const state = r.Until && r.Until <= Date.now() ? t`已到期` :
        s.Gap || s.Problem || s.Resuming || s.Partial ? t`暂停处理` :
        p?.Running ? t`正在拟稿` : r.Once && p?.Calls ? t`一次委托已使用` :
        p?.Waiting ? t`等待处理` : t`等待新消息`;
      return <article key={r.ID} className="grid min-w-0 gap-2 rounded-lg border border-[var(--hairline)] p-3">
        <div className={line}>
          <strong className="flex-1 text-sm [overflow-wrap:anywhere]">{r.Label || r.Sender}</strong>
          <span className={small}>{state}</span>
          <Button size="sm" variant="secondary" disabled={busy} onClick={() => stop(r.ID)}>{t`接手并停止`}</Button>
        </div>
        <Scope rule={r} devices={devices} />
        {p && <span className={small}>{t`已调用 ${p.Calls} 次，${p.Drafts} 条草稿，${p.Review} 条待核对`}{p.Next > 0 && t`，下次最早 ${date(p.Next)}`}</span>}
        <RuleLog source={s.ID} rule={r.ID} />
      </article>;
    })}
  </section>;
}

function DelegateForm({ s, seed, executor, harness, devices, profiles, close, refresh }: {
  s: Source; seed: Entry; executor: string; harness: string; devices: Device[]; profiles: Device[];
  close: () => void; refresh: () => void;
}) {
  const [label, setLabel] = useState("");
  const [job, setJob] = useState("");
  const [profile, setProfile] = useState("");
  const [scope, setScope] = useState(seed.Thread ? "thread" : "chat");
  const [once, setOnce] = useState(true);
  const [hours, setHours] = useState("24");
  const [limit, setLimit] = useState("3");
  const [delay, setDelay] = useState("0");
  const data = {
    ID: s.ID, Key: seed.Key, Executor: executor, Harness: harness, Scope: scope, Hours: Number(hours),
    Rule: { Label: label, Instruction: job, Profile: profile, Once: once, Hourly: once ? 1 : Number(limit), DelaySeconds: Number(delay) },
  };
  const trial = useMutation({ mutationFn: request, retry: false });
  const enable = useMutation({ mutationFn: request, retry: false, onSuccess: () => { refresh(); close(); } });
  const preview = JSON.stringify(trial.variables) === JSON.stringify({ Action: "preview-rule", ...data }) ? trial.data?.Trial : undefined;
  return <div className="grid gap-2 rounded-lg border border-[var(--hairline)] p-3">
    <strong className="text-sm">{t`新建场景委托`}</strong>
    <label className={small}>{t`事项名称`} <input className={field} maxLength={50} value={label} onChange={e => setLabel(e.target.value)} /></label>
    <label className={small}>{t`跟进范围`} <select className={field} value={scope} onChange={e => setScope(e.target.value)}>
      <option value="chat">{t`这个人在本会话的新消息`}</option>
      {seed.Thread && <option value="thread">{t`仅当前话题`}</option>}
      <option value="reply">{t`仅直接回复这条消息`}</option>
    </select></label>
    <label className={small}>{t`执行档案`} <select className={field} value={profile} onChange={e => setProfile(e.target.value)}>
      <option value="">{t`个人拟稿助理`}</option>
      {profiles.map(p => <option key={p.ID} value={p.ID}>{p.Name}</option>)}
    </select></label>
    <p className={small}>{t`仅使用所选档案的职责和表达方式。只能生成私有草稿，不能调用工具、审批或发送。`}</p>
    <textarea className={field} aria-label={t`拟稿要求`} placeholder={t`拟稿要求`} value={job} onChange={e => setJob(e.target.value)} />
    <div className={line}>
      <select aria-label={t`执行次数`} className={field} value={once ? "once" : "repeat"} onChange={e => setOnce(e.target.value === "once")}>
        <option value="once">{t`只处理一次`}</option><option value="repeat">{t`持续跟进`}</option>
      </select>
      {!once && <label className={small}>{t`每小时上限`} <input className={field + " w-20"} type="number" min={1} max={20} value={limit} onChange={e => setLimit(e.target.value)} /></label>}
      <label className={small}>{t`有效小时`} <input className={field + " w-20"} type="number" min={1} max={168} value={hours} onChange={e => setHours(e.target.value)} /></label>
      <label className={small}>{t`等待秒数`} <input className={field + " w-20"} type="number" min={0} max={3600} value={delay} onChange={e => setDelay(e.target.value)} /></label>
    </div>
    {!executor && <span className={small}>{t`请先在上方选择执行设备。`}</span>}
    <div className={line}>
      <Button size="sm" variant="secondary" disabled={enable.isPending} onClick={close}>{t`取消`}</Button>
      <Button size="sm" variant="secondary" disabled={!executor || !job.trim() || enable.isPending} loading={trial.isPending} onClick={() => trial.mutate({ Action: "preview-rule", ...data })}>{t`预演匹配`}</Button>
    </div>
    {(trial.error || enable.error) && <p role="alert" className={small}>{(trial.error || enable.error)?.message}</p>}
    {preview && <div className="grid gap-2 border-t border-[var(--hairline)] pt-2">
      <p className="text-sm">{t`最近 ${preview.Sample} 条里有 ${preview.Matches} 条符合范围。预演不调用模型，历史不会触发。`}</p>
      <Scope rule={preview.Rule} devices={devices} />
      <div><Button size="sm" loading={enable.isPending} onClick={() => enable.mutate({ Action: "rule", ...data, Pin: preview.Pin, PreviewAt: preview.At })}>{t`确认委托拟稿`}</Button></div>
    </div>}
  </div>;
}

function Archive({ source: s, devices, profiles, refresh }: { source: Source; devices: Device[]; profiles: Device[]; refresh: () => void }) {
  const [forget, setForget] = useState(false);
  const [text, setText] = useState("");
  const [executor, setExecutor] = useState("");
  const [harness, setHarness] = useState("codex");
  const [picked, setPicked] = useState("");
  const search = useMutation({ mutationFn: (Query: string) => request({ Action: "search", ID: s.ID, Query }) });
  const change = useMutation({
    mutationFn: (q: Input) => request({ ...q, ID: s.ID }),
    onError: () => { if (search.data) search.mutate(search.variables ?? ""); },
    onSuccess: (_, args) => {
      refresh();
      if (args.Action === "forget") { search.reset(); return; }
      if (search.data) search.mutate(search.variables ?? "");
    },
  });
  const send = (Action: string, args = {}) => change.mutate({ Action, ...args });
  const busy = change.isPending;
  return <article className="grid min-w-0 gap-3 border-t border-[var(--hairline)] pt-3">
    <div className={line}>
      <strong className="text-sm">{s.Binding.Name}</strong>
      <span className={small}>{s.Binding.Provider} · {s.Binding.Tenant} / {s.Binding.Account} · {t`保留 ${s.Days} 天`}</span>
    </div>
    <SourceProgress source={s} />
    <div className={line}>
      <Button size="sm" variant="secondary" disabled={busy} onClick={() => send(s.Enabled ? "pause" : "resume")}>{s.Enabled ? t`暂停采集并停止规则` : t`继续采集`}</Button>
      <Button size="sm" variant="secondary" disabled={busy} onClick={() => send(s.Agent ? "deny" : "allow")}>{s.Agent ? t`撤销 Agent 访问并停止规则` : t`允许本人网页对话的 Agent 检索此档案`}</Button>
    </div>
    {!s.Enabled && !s.Agent && <div className={line}>
      {!forget ? <Button size="sm" variant="secondary" onClick={() => setForget(true)}>{t`清除个人档案`}</Button> : <>
        <p className={small}>{t`清除这个账号在 Hub 的原文、索引和草稿，无法撤销。飞书原件、已有备份和对话不变。`}</p>
        <Button size="sm" variant="secondary" onClick={() => setForget(false)}>{t`取消`}</Button>
        <Button size="sm" disabled={busy} onClick={() => send("forget", { Pin: s.Binding.Pin })}>{t`确认清除档案`}</Button>
      </>}
    </div>}
    {s.Agent && <div className="grid gap-2">
      <p className={small}>{t`提炼和规则会把选中的消息交给指定设备的模型，可能产生费用。只生成私有草稿，不调用工具或发送消息。`}</p>
      <div className={line}>
        <DevicePicker label={t`执行设备`} devices={devices} value={executor} change={setExecutor} />
        <select aria-label={t`执行器`} className={field} value={harness} onChange={e => setHarness(e.target.value)}>
          <option value="codex">Codex</option><option value="cc">Claude Code</option>
        </select>
      </div>
      <Delegations source={s} devices={devices} stop={RuleID => send("stop", { RuleID })} busy={busy} />
    </div>}
    {s.Binding.Provider === "openlark" && s.Binding.HistoryDays > 0 && s.Enabled && !s.Resuming &&
      <OnlineSearch source={s} change={send} busy={busy} />}
    <form className={line} onSubmit={e => { e.preventDefault(); setPicked(""); search.mutate(text); }}>
      <input className={field + " min-w-0 flex-1"} aria-label={t`搜索个人档案`} placeholder={t`正文、会话或发送人编号，留空查最近记录`} value={text} onChange={e => setText(e.target.value)} />
      <Button size="sm" type="submit" loading={search.isPending}>{t`查档案`}</Button>
    </form>
    {(change.error || search.error) && <p role="alert" className={small}>{(change.error || search.error)?.message}</p>}
    {search.data?.Records?.length === 0 && <p className={small}>{t`已同步的范围内没有匹配记录。`}</p>}
    {search.data?.Records?.map(r => <section key={r.Key} className="grid min-w-0 gap-1.5 border-t border-[var(--hairline)] pt-2">
      <div className={small}>{date(r.At)} · {r.Chat || r.Kind} · {r.Sender} · {r.ID} {r.Metadata && t`仅元信息`}</div>
      <p className="max-h-48 overflow-auto whitespace-pre-wrap text-sm [overflow-wrap:anywhere]">{r.Text}</p>
      {r.Draft && <p className="whitespace-pre-wrap rounded-lg bg-[var(--sunken)] p-2 text-sm [overflow-wrap:anywhere]">{t`私有草稿`} · {r.Draft}</p>}
      {["running","extracting","pending","review"].includes(r.Task) && <p className={small}>{r.Task === "review" ? t`请本人核对` : t`等待处理结果，请稍后重新查询`}</p>}
      {r.NoteID ? <div><Button size="sm" variant="secondary" disabled={busy} onClick={() => send("remove-note", { Key: r.Key, NoteID: r.NoteID })}>{t`取消收录，保留原文`}</Button></div> :
        s.Agent && r.Review && !s.Gap && !s.Resuming && !s.Partial && <div className={line}>
          <Button size="sm" disabled={busy} onClick={() => send("keep-note", { Key: r.Key, Review: r.Review })}>{t`已核对，收录为飞书私有知识`}</Button>
          <span className={small}>{t`仅本人和获授权的网页 Agent 可读`}</span>
        </div>}
      {s.Agent && <Transfer entry={r} busy={busy} send={(op, args) => send(op, { ...args, Key: r.Key, Query: search.variables || "" })} />}
      {s.Agent && !r.Metadata && ["", "draft", "review"].includes(r.Task) && <div className={line}>
        <Button size="sm" variant="secondary" disabled={busy || !executor || !!r.NoteID} onClick={() => send("extract", { Executor: executor, Harness: harness, Key: r.Key, Query: search.variables || "" })}>{t`提炼这条记录`}</Button>
        {r.Incoming && s.Enabled && !s.Resuming && !s.Problem && !s.Partial && !s.Gap && <Button size="sm" variant="secondary" onClick={() => setPicked(r.Key)}>{t`跟进这个人在本会话的新消息`}</Button>}
      </div>}
      {picked === r.Key && s.Agent && s.Enabled && !s.Gap && <DelegateForm s={s} seed={r} executor={executor} harness={harness} devices={devices} profiles={profiles} refresh={refresh} close={() => setPicked("")} />}
    </section>)}
  </article>;
}

export function PersonalFeishu() {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [node, setNode] = useState("");
  const [days, setDays] = useState("90");
  const list = useQuery({ queryKey: ["personal-feishu"], queryFn: () => request({ Action: "list" }), enabled: open, refetchInterval: open ? 20000 : false, gcTime: 0, retry: false });
  const sources = useQuery({
    queryKey: ["personal-feishu-sources", node],
    queryFn: () => request({ Action: "sources", Node: node }),
    enabled: open && !!node, gcTime: 0, retry: false,
  });
  const names = sources.data?.Names ?? [];
  const connect = useMutation({ mutationFn: request, onSuccess: data => { if (!data.Preview) { setName(""); void list.refetch(); } } });
  const preview = connect.variables?.Node === node && connect.variables.Name === name ? connect.data?.Preview : undefined;
  const devices = list.data?.Devices ?? [];
  return <details className="rounded-xl border border-[var(--hairline)] bg-[var(--surface)] p-4" onToggle={e => setOpen(e.currentTarget.open)}>
    <summary className="cursor-pointer text-sm font-medium">{t`个人飞书档案`}</summary>
    {open && <div className="mt-3 grid gap-3">
      <p className={small}>{t`个人资料保存在 Hub，与机器人的群聊权限分开。选择设备后只列出来源名称，核对账号时不读取消息。`}</p>
      {(list.error || connect.error) && <p role="alert" className={small}>{(list.error || connect.error)?.message}</p>}
      {list.data?.Sources.map(s => <Archive key={s.ID} source={s} devices={devices} profiles={list.data?.Profiles ?? []} refresh={() => void list.refetch()} />)}
      <div className={line}>
        <DevicePicker label={t`采集设备`} devices={devices} value={node} change={v => { setNode(v); setName(""); connect.reset(); }} />
        {sources.error ? (
          <input className={field} aria-label={t`来源名称`} placeholder={t`来源名称`} value={name} onChange={e => { setName(e.target.value); connect.reset(); }} />
        ) : (
          <select className={field} aria-label={t`来源名称`} disabled={!node || !names.length || sources.isFetching}
            value={name} onChange={e => { setName(e.target.value); connect.reset(); }}>
            <option value="">{sources.isFetching ? t`正在查找来源` : t`选择只读来源`}</option>
            {names.map(n => <option key={n} value={n}>{n}</option>)}
          </select>
        )}
        <Button variant="secondary" size="sm" disabled={!node || !name.trim() || (!sources.error && !names.includes(name))} loading={connect.isPending} onClick={() => connect.mutate({ Action: "preview", Node: node, Name: name.trim() })}>{t`核对授权范围`}</Button>
      </div>
      {node && (sources.error || (sources.data && !names.length)) && (
        <div className={small}>
          <p>{sources.error ? t`无法列出来源，请检查设备连接和版本，或手填已登记的名称。` : t`这台设备还没有只读来源。请在 Node 目录的 feishu-sources.json 登记 LarkAgentX 只读插件，凭据只保存在设备上。`}</p>
          <Button size="sm" variant="secondary" loading={sources.isFetching} onClick={() => { setName(""); connect.reset(); void sources.refetch(); }}>{t`重新查找`}</Button>
        </div>
      )}
      {preview && <div className="grid gap-2 rounded-lg border border-[var(--hairline)] p-3">
        <strong className="text-sm">{preview.Name} · {t`仅归档，不调用模型或代发`}</strong>
        <p className={small}>{preview.Provider} · {preview.Tenant} / {preview.Account} · {preview.Chats?.join(", ") || t`全部获准的会话`} {preview.Exclude?.length ? t`排除 ${preview.Exclude.join(", ")}` : ""} {preview.Calendar && t`日程`} {preview.Documents && t`近期文档标题`}</p>
        {preview.LiveOnly && <p className={small}>{t`LarkAgentX 只接收开启后的消息和话题，不补历史，不读取日程或文档。暂停后恢复从当时开始，撤回与编辑可能无法同步。`}</p>}
        {preview.HistoryDays > 0 && <p className={small}>{t`另导入最近 ${preview.HistoryDays} 天的聊天记录，保留天数不能更短。`}</p>}
        {!!preview.DocIDs?.length && <p className={small}>{t`允许归档正文的文档编号：${preview.DocIDs.join(", ")}`}</p>}
        <p className={small}>{t`从连接后开始同步，已归档的内容进入 Hub 的加密存储和数据库备份。不授予代发权限。`}</p>
        <div className={line}>
          <label className={small}>{t`保留天数`} <input className={field} type="number" min="1" max="3650" value={days} onChange={e => setDays(e.target.value)} /></label>
          <Button size="sm" disabled={connect.isPending || !days || Number(days) < preview.HistoryDays} onClick={() => connect.mutate({ Action: "bind", Name: preview.Name, Pin: preview.Pin, Node: node, Days: Number(days) })}>{t`确认并开启归档`}</Button>
        </div>
      </div>}
    </div>}
  </details>;
}
