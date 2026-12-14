import { runUsage } from "../../lib/cacheUsage";
import { TokenUsage } from "../ade/TokenUsage";
import {matterStatus} from "../../lib/decisions";
import { TopicNotes } from "./TopicNotes";
import { useState } from "react";
import {
  api,
  type ThreadDetailResponse,
  type MatterDTO,
  type ScheduledTimerDTO,
  type NodeDTO,
} from "../../api/client";
import { Pending, useRead } from "./session";
import { Clock, Plus } from "lucide-react";

export function Schedule({threadId,refresh,delivery="",space,saved}: {threadId:string;refresh:()=>Promise<void>;delivery?:string;space?:string;saved?:(id:string)=>void}) {
  const [open, toggle] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, fail] = useState("");
  const [mode, change] = useState("once");
  const repeat= mode!=="once";
  return open ? (
    <form
      className="ws-form"
      onSubmit={async (e) => {
        e.preventDefault();
        if (busy) return;
        const fields = new FormData(e.currentTarget);
        const value = (name: string) => String(fields.get(name) || "").trim();
        try {
          setBusy(true);
          const when = new Date(value("when"));
          if (!repeat && !(when.getTime() > Date.now())) throw Error("请选择将来的时间");
          if (!value("prompt")) throw Error("填写执行内容");
          const [hour,minute]=value("clock").split(":").map(Number);
          const cron=mode==="cron"?value("cron"):[minute,hour,"*","*",mode==="weekdays"?"1-5":mode==="weekly"?value("weekday"):"*"].join(" ");
          const result=await api.scheduleWakeupTimer({
            ...(delivery?{space_id:space,delivery}:{thread_id:threadId}),
            prompt: value("prompt"),
            timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
            ...(repeat
              ? { cron_expr: cron, max_runs: Number(value("limit")) }
              : { fire_at: when.toISOString() }),
          });
          saved?.(result.id);
          toggle(false);
          await refresh();
        } catch (e) {
          fail(e instanceof Error ? e.message : "定时任务创建失败");
        } finally {
          setBusy(false);
        }
      }}
    >
      <select
        value={mode}
        aria-label="执行频次"
        onChange={(e) => change(e.target.value)}
      >
        <option value="once">只执行一次</option>
        <option value="daily">每天</option>
        <option value="weekdays">每周一至周五</option>
        <option value="weekly">每周</option>
        <option value="cron">自定义周期（Cron）</option>
      </select>
      {repeat ? (
        <>
          {mode==="weekly"&&<label>每周哪天<select name="weekday" defaultValue="1">{["日","一","二","三","四","五","六"].map((d,i)=><option key={d} value={i}>星期{d}</option>)}</select></label>}
          {mode==="cron"?<label>Cron 表达式<input name="cron" required placeholder="0 9 * * 1-5" /></label>:
            <label>时间<input type="time" name="clock" defaultValue="09:00" required/></label>}
          <label>
            到几次后停止
            <input name="limit" type="number" min="1" max="100" required defaultValue="5" />
          </label>
        </>
      ) : (
        <label>
          执行时间
          <input type="datetime-local" name="when" required />
        </label>
      )}
      <small>{Intl.DateTimeFormat().resolvedOptions().timeZone} · {delivery==="reminder"?"只发送提醒":delivery==="independent"?"独立执行 · 只读":"在原会话执行"}</small>
      <textarea name="prompt" required placeholder={delivery==="reminder"?"需要提醒你什么？":"希望 Alex 届时做什么？"} />
      {error && <p role="alert">{error}</p>}
      <div>
        <button disabled={busy || !(delivery?space:threadId)}>{delivery==="reminder"?"保存提醒":"确认跟进"}</button>
        <button type="button" onClick={() => toggle(false)}>
          取消
        </button>
      </div>
    </form>
  ) : (
    <button
      className="ws-link"
      onClick={() => {
        fail("");
        toggle(true);
      }}
    >
      <Clock />
      {delivery==="reminder"?"添加提醒":delivery==="independent"?"安排检查":"添加定时任务"}
    </button>
  );
}
function describeFrequency(cron?:string){
 if(!cron)return "单次";
 const fields=cron.split(/\s+/);
 if(fields.length!==5 || !/^\d+$/.test(fields[0])||!/^\d+$/.test(fields[1])||fields[2]!=="*"||fields[3]!=="*")return cron;
 if(fields[4]==="1-5")return "每周一至周五";
 if(fields[4]==="*")return "每天";
 return /^[0-6]$/.test(fields[4])?"每周"+"日一二三四五六"[Number(fields[4])]:cron;
}
export function TimerRow({ timer, refresh }: { timer: ScheduledTimerDTO; refresh: () => Promise<void> }) {
  const [error, fail] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmingCancel, setConfirmingCancel] = useState(false);
  const paused = timer.state === "paused";
  const remaining = Math.max(10, Math.ceil((Date.parse(timer.fire_at) - Date.parse(timer.updated_at)) / 1000));
  const delay = remaining < 60 ? remaining+" 秒" : "约 "+Math.ceil(remaining/60)+" 分钟";
  async function update(action: "pause" | "resume" | "cancel") {
    if (busy) return;
    setBusy(true);
    fail("");
    try {
      if(action==="cancel"){
        const result=await api.cancelScheduledTimer(timer.id);
        if(!result.canceled) fail("跟进状态已变化，请核对最新安排。");
        setConfirmingCancel(false);
      } else {
        if(!timer.space_id) return;
        await api.changeTimerSchedule(timer.id,{action,updated_at:timer.updated_at,space_id:timer.space_id});
      }
      await refresh();
    } catch (e) {
      fail(e instanceof Error ? e.message : "跟进更新失败，请刷新后核对。");
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="ws-run">
      <b>{timer.prompt}</b>
      <p>
        {paused ? "已暂停" : new Date(timer.fire_at).toLocaleString()} · {describeFrequency(timer.cron_expr)} {timer.timezone}
        {!paused && (timer.state === "leased" ? " · 正在触发" : " · 等待触发")}
        {timer.max_runs ? " · 已触发 "+(timer.run_count||0)+" / "+timer.max_runs+" 次，到达上限自动停止" : ""}
      </p>
      {paused && <p>{timer.cron_expr ? "恢复后从下一次计划时间继续，暂停期间不补跑。" : "恢复后还需等待 "+delay+"，不会立即触发。"}</p>}
      <div className="flex flex-wrap items-center gap-3">
        {timer.space_id && (paused || timer.state === "scheduled") && (
          <button type="button" className="ws-link" disabled={busy} onClick={()=>void update(paused?"resume":"pause")}>
            {paused?"恢复跟进":"暂停跟进"}
          </button>
        )}
        {(paused || timer.state === "scheduled" || timer.state === "leased") && (
          confirmingCancel ? (
            <span className="inline-flex items-center gap-2 text-xs text-ink-2">
              <span>取消后无法恢复：</span>
              <button type="button" className="ws-link text-red" disabled={busy} onClick={()=>void update("cancel")}>确认取消</button>
              <button type="button" className="ws-link" disabled={busy} onClick={()=>setConfirmingCancel(false)}>保留</button>
            </span>
          ) : (
            <button type="button" className="ws-link" disabled={busy} onClick={()=>setConfirmingCancel(true)}>取消定时任务</button>
          )
        )}
      </div>
      {error && <span role="alert">{error}</span>}
    </div>
  );
}
export function Timeline({ id }: { id: string }) {
  const result = useRead(id, () => api.inspectRun(id));
  if (!result.data) return <Pending {...result} />;
  const { run, events } = result.data;
  return (
    <div className="ws-timeline">
      <b>
        {run.model || run.harness_instance_id} · {run.state}
      </b>
      <p>{run.error_message || run.summary}</p>
      <small>
        {runUsage(run)} ·{" "}
        {run.cost_usd == null ? "未计费" : "$" + run.cost_usd.toFixed(4)}
      </small>
      {events.map((e) => (
        <div key={e.id}>
          <small>
            {new Date(e.occurred_at).toLocaleTimeString()} · {e.kind}
          </small>
          <p>{e.summary}</p>
        </div>
      ))}
      <details>
        <summary>诊断标识</summary>运行 {id}
        <br />
        Trace {run.trace_id || "无"}
      </details>
    </div>
  );
}
function Group({
  detail,
  onSelect,
  onRefresh,
}: {
  detail: ThreadDetailResponse;
  onSelect: (id: string) => void;
  onRefresh: () => Promise<void>;
}) {
  const { thread } = detail;
  const [topic, setTopic] = useState(thread.topic || "");
  const [err, fail] = useState("");
  const [busy, setBusy] = useState(false);
  const related = useRead(thread.space_id + ":" + thread.topic, (signal) =>
    api.threadCatalog(thread.space_id, "", "", thread.topic || "", signal),
  );
  return (
    <section className="ws-form">
      <label>
        所在话题
        <input
          placeholder="留空为独立会话"
          maxLength={100}
          value={topic}
          onChange={(e) => setTopic(e.target.value)}
        />
      </label>
      <button
        disabled={busy || topic.trim() === (thread.topic || "")}
        onClick={async () => {
          try {
            setBusy(true);
            await api.updateThread(thread.id, { topic: topic.trim() });
            await onRefresh();
          } catch (e) {
            fail(e instanceof Error ? e.message : "更新失败");
          } finally {
            setBusy(false);
          }
        }}
      >
        保存归属
      </button>
      {err && <p role="alert">{err}</p>}
      {related.error && <Pending {...related} />}
      <small>{thread.topic ? "同话题会话" : "当前空间的会话"}</small>
      {related.data
        ?.filter((t) => t.id !== thread.id)
        .map((t) => (
          <button key={t.id} onClick={() => onSelect(t.id)}>
            {t.title || "未命名会话"}
          </button>
        ))}
      {thread.topic && (
        <button
          disabled={busy}
          onClick={async () => {
            try {
              setBusy(true);
              const t = await api.createThread({ space_id: thread.space_id, topic: thread.topic });
              await onRefresh();
              onSelect(t.id);
            } catch (e) {
              fail(e instanceof Error ? e.message : "创建失败");
            } finally {
              setBusy(false);
            }
          }}
        >
          <Plus />
          同话题新建会话
        </button>
      )}
    </section>
  );
}
interface Props {
  matters: MatterDTO[];
  cite?: (text: string) => void;
  info: string;
  detail: ThreadDetailResponse;
  timers: ScheduledTimerDTO[];
  nodes: NodeDTO[];
  onSelect: (id: string) => void;
  onFiles: () => void;
  onRefresh: () => Promise<void>;
}
export function SessionInfo({
  matters,
  cite,
  info,
  detail,
  nodes,
  timers,
  onSelect,
  onFiles,
  onRefresh,
}: Props) {
  const { thread, matter } = detail;
  const pack = matter?.context_pack;
  const latest = detail.runs.at(-1);
  if (info === "执行")
    return (
      <>
        <TokenUsage runs={detail.runs} />
        <b>执行记录 · {detail.runs.length}</b>
        {detail.steps?.map((s) => (
          <div key={s.id}>
            {s.name} · {s.state}
          </div>
        ))}
        {detail.runs
          .slice()
          .reverse()
          .map((r) => (
            <details key={r.id} className="ws-run">
              <summary>
                {r.model || r.harness_instance_id} · {r.state}
                <p>
                  {nodes.find((n) => n.id === r.node_id)?.name || r.node_id} ·{" "}
                  {r.created_at && new Date(r.created_at).toLocaleString()}
                </p>
              </summary>
              <RunExpand id={r.id} />
            </details>
          ))}
        {!latest && <p>还没有执行记录</p>}
      </>
    );
  if (info === "上下文")
    return (
      <>
        {thread.topic && (
          <TopicNotes
            key={thread.id + thread.topic}
            thread={thread}
            matters={matters}
            select={onSelect}
            cite={cite}
          />
        )}
        <strong>{pack ? "事项上下文 · " + pack.version : "会话上下文"}</strong>
        <p>{pack?.intent || thread.status_line || "当前对话共 " + detail.turns.length + " 轮"}</p>
        {pack?.background && <p>{pack.background}</p>}
        {pack?.acceptance_criteria?.map((c, i) => (
          <p key={i}>验收 · {c}</p>
        ))}
        {pack?.pointers?.map((s, i) => (
          <p key={i}>{s}</p>
        ))}
        <p>
          {latest?.readonly ? "只读" : "工作目录"} · {latest?.worktree_path || latest?.workdir || "未绑定"}
        </p>
        {latest && (
          <p>
            最近运行 · {runUsage(latest)}
          </p>
        )}
        <button className="ws-link" onClick={onFiles}>
          查看会话文件
        </button>
      </>
    );
  if (info === "关联")
    return (
      <>
        {thread.kind !== "main" && <Group key={thread.id} {...{ detail, onSelect, onRefresh }} />}
        {thread.topic && (
          <TopicNotes
            key={thread.id + thread.topic}
            thread={thread}
            matters={matters}
            select={onSelect}
            cite={cite}
          />
        )}
        {matter && (
          <p>
            当前事项 · {matter.title} · {matterStatus(matter)}
          </p>
        )}
        {matter?.origin_thread_id && (
          <button className="ws-link" onClick={() => onSelect(matter.origin_thread_id!)}>
            返回来源会话
          </button>
        )}
        <strong>派生事项 · {detail.spawned_matters?.length || 0}</strong>
        {detail.spawned_matters?.map((m) => (
          <button
            className="ws-link"
            key={m.id}
            disabled={!m.thread_id}
            onClick={() => onSelect(m.thread_id!)}
          >
            {m.title} · {matterStatus(m)}
          </button>
        ))}
        <Schedule threadId={thread.id} refresh={onRefresh} />
        {timers.map((t) => (
          <TimerRow timer={t} key={t.id} refresh={onRefresh} />
        ))}
      </>
    );
  return (
    <>
      <p>
        {thread.topic || "未归入话题"} · {detail.turns.length} 轮 · {thread.source_channel}
      </p>
      {latest && (
        <div className="ws-run">
          <strong>
            {latest.harness_instance_id} · {latest.model || "默认模型"}
          </strong>
          <p>
            {latest.state} · {latest.reasoning_effort} {nodes.find((n) => n.id === latest.node_id)?.name}
          </p>
        </div>
      )}
      <button className="ws-link" onClick={onFiles}>
        查看会话文件
      </button>
    </>
  );
}

function RunExpand({ id }: { id: string }) {
  const [show, set] = useState(false);
  return show ? (
    <Timeline id={id} />
  ) : (
    <button className="ws-link" onClick={() => set(true)}>
      查看因果时间线
    </button>
  );
}
