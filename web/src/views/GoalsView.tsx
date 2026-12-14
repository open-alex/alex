import {GoalLinkEditor,GoalLinks,goalDates} from "./GoalLinks";
import { GoalChecks, missingChecks, GoalWorkDetail, expired, goalSummary, historicalProof, needsAttention, proofLabel, workLabel } from "./GoalProgress";
import { MetricFields, readMetrics } from "./GoalMetrics";
import { useEffect, useRef, useState, type FormEvent } from "react";
import {
  api,
  type Goal,
  type ProjectDTO,
  type GoalChange,
  type ThreadDTO,
  type MatterDTO,
  type TopicEntry,
} from "../api/client";
import { Menu, ChevronDown, ChevronRight, Plus } from "lucide-react";
import GoalImport from "./GoalImport";
import "./goals.css";

const actions: Record<string, string> = {
  vision: "新建愿景",
  create: "新建目标",
  adopt: "采用导入内容",
  edit: "编辑标准",
  decision: "修改决策",
  progress: "记录进展",
  pause: "暂停",
  resume: "继续",
  finish: "复盘并验收",
  stage: "开启下一阶段",
  share: "迁入话题共享",
  dispatch: "步骤已派发",
  result: "步骤结果",
};
const state = (g: Goal) =>
  g.status === "done"
    ? "已完成"
    : g.status === "paused"
      ? "已暂停"
      : g.blocker
        ? "受阻"
        : "进行中";
function hasExactToken(text: string, token: string): boolean {
  if (!text || !token) return false;
  const escaped = token.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return new RegExp(`(?:^|[^A-Za-z0-9_-])${escaped}(?:$|[^A-Za-z0-9_-])`).test(text);
}
function listsChildCriterion(parent: Goal, child: Goal): boolean {
  const cid = (child.id || "").trim();
  if (!cid) return false;
  if (parent.required_children?.includes(cid)) return true;
  if (hasExactToken(parent.standard || "", cid)) return true;
  return (parent.checks || []).some((c) => hasExactToken(c.criterion || "", cid));
}
function problem(g: Goal, all: Goal[]) {
  if (g.status === "paused") return "请先对齐并恢复";
  if (g.blocker) return "卡点未解除";
  if (g.work?.pending_gates) return "关联任务仍有待处理的审批";
  if (g.work?.execution?.state === "outcome_unknown") return "执行结果仍在核对";
  if (g.work?.active_run_states?.length) return "关联任务尚有执行未结束";
  const missing = missingChecks(g);
  if (missing.length) return "还需核对 " + missing.length + " 项，请先记录进展和证据。";
  if (!g.evidence || expired(g)) return "缺少本阶段有效证据";
  if (
    g.metrics.some((m) =>
      m.direction === "down" ? m.current > m.target : m.current < m.target,
    )
  )
    return "指标尚未达标";
  if (all.some((x) => x.parent === g.id && x.status !== "done" && listsChildCriterion(g, x)))
    return "仍有完成标准列明的未完成子目标";
  return "";
}
type Props = {
  initialGoal?: string;
  goalRevision?: number;
  topic:(name:string)=>void;
  space: string;
  threads: ThreadDTO[];
  matters: MatterDTO[];
  select: (id: string) => void;
  resume: (name: string) => void;
  menu: () => void;
};
export default function GoalsView({
  initialGoal="",
  goalRevision=0,
  topic,
  space,
  threads,
  matters,
  select,
  resume,
  menu,
}: Props) {
  const [projects,setProjects]=useState<ProjectDTO[]>()
  const [project,filterProject]=useState("")
  useEffect(()=>{
    let live=true
    void api.listProjects(space,true).then(ps=>{if(live)setProjects(ps.filter(p=>p.space_id===space))}).catch(()=>{if(live)setProjects(undefined)})
    return ()=>{live=false}
  },[space])
  const projectTitles=new Map((projects||[]).map(p=>[p.id,p.title||p.slug]))
  const related=(x:Goal)=> (x.project_ids||[]).map(id=>projectTitles.get(id)||"未能读取项目").join("、")
  const [rows, setRows] = useState<Goal[]>([]),
    [history, setHistory] = useState<Goal[]>([]);
  const [id, pick] = useState(initialGoal),
    [action, setAction] = useState(""),
    [tab, setTab] = useState("工作日志");
  const [q, search] = useState(""),
    [filter, flag] = useState("全部"),
    [cycle, period] = useState(""),
    [closed, collapse] = useState<string[]>([]);
  const [error, fail] = useState(""),
    [busy, lock] = useState(false),
    [loading, load] = useState(true);
  const [pages, setPages] = useState<string[]>([]);
  const [pageBusy, reading] = useState(false);
  const [pageStatus, reportPage] = useState("");
  const cursor = pages.at(-1) ?? "";
  const [entries, notes] = useState<TopicEntry[]>([]),
    [thread, source] = useState("");
  const [vision, group] = useState(""),
    [parent, child] = useState("");
  const pane = useRef<HTMLDivElement>(null),
    offset = useRef(0),
    key = useRef(""),
    sequence = useRef(0);
  const g = rows.find((x) => x.id === id),
    visions = rows.filter((x) => x.status === "vision"),
    goals = rows.filter((x) => x.status !== "vision");
  const visible = goals.filter(
    (x) =>
      (!project || x.project_ids?.includes(project)) &&
      (!cycle || cycle === x.cycle) &&
      (filter === "全部" ||
        (filter === "需关注"
          ? needsAttention(x)
          : filter === "进行中"
            ? x.status === "active"
            : state(x) === filter)) &&
      [
        x.name,
        related(x),
        ...(x.topics || []),
        x.owner,
        x.next,
        x.blocker,
        x.evidence,
        ...(x.checks || []).map(c=>c.evidence),
        x.standard,
        x.pending,
        workLabel(x),
        x.source,
        x.kind,
        visions.find((v) => v.id === x.vision)?.name,
      ]
        .join(" ")
        .toLowerCase()
        .includes(q.toLowerCase().trim()),
  );
  async function refresh() {
    const n = ++sequence.current;
    try {
      const data = await api.goals(space);
      if (sequence.current === n) setRows(data);
    } catch (e) {
      fail(String(e));
    } finally {
      load(false);
    }
  }
  useEffect(() => {
    void refresh();
    return () => {
      sequence.current++;
    };
  }, [space, goalRevision]);
  useEffect(() => {
    let live = true;
    setHistory([]);
    if (id)
      api
        .goals(space, id)
        .then((h) => {
          if (live) setHistory(h);
        })
        .catch((e) => {
          if (live) fail(String(e));
        });
    return () => {
      live = false;
    };
  }, [space, id, g?.version]);
  useEffect(() => {
    if (pane.current) pane.current.scrollTop = id ? 0 : offset.current;
  }, [id]);
  useEffect(() => {
    let live = true;
    notes([]);
    if (thread && action === "share") {
      reading(true);
      api
        .topicEntries(thread, cursor, undefined, true)
        .then((r) => {
          if (live) notes(r);
        })
        .catch((e) => {
          if (live) fail(String(e));
        })
        .finally(() => { if (live) reading(false); });
    }
    return () => {
      live = false;
    };
  }, [thread, action, pages]);
  function open(next: string) {
    if (!id) offset.current = pane.current?.scrollTop || 0;
    pick(next);
    setTab("工作日志");
    fail("");
  }
  function showPage(next: string[], status = "") {
    notes([]);
    setPages(next);
    reportPage(status);
    fail("");
    key.current = crypto.randomUUID();
  }
  function form(a: string, v = "", p = "") {
    showPage([]);
    setAction(a);
    group(v);
    child(p);
    source("");
    notes([]);
    key.current = crypto.randomUUID();
    fail("");
  }
  async function submit(ev: FormEvent<HTMLFormElement>) {
    ev.preventDefault();
    if (busy) return;
    const data = new FormData(ev.currentTarget),
      val = (s: string) => String(data.get(s) || "").trim();
    const fresh = action === "create" || action === "vision";
    const change: GoalChange = {
      action,
      id: fresh ? undefined : g?.id,
      version: fresh ? 0 : g?.version,
      ...Object.fromEntries(
        [...data]
          .filter(([k]) => !k.startsWith("metric-") && !k.startsWith("review-") && !k.startsWith("project_ids") && !k.startsWith("related_threads") && !k.startsWith("required_children"))
          .map(([k, v]) => [k, String(v).trim()]),
      ),
    };
    for(const key of ["project_ids","related_threads","required_children"] as const){
      if(data.has(key+"-defined")) change[key]=data.getAll(key).map(String)
    }
    if (action === "progress" && data.has("criterion")) {
      if (val("evidence") && !val("criterion")) {
        fail("请选择这份证据对应的完成标准。");
        return;
      }
      if (val("criterion") && !val("evidence")) {
        fail("请填写这条标准的核对结果，或选择仅记录进展。");
        return;
      }
      if (val("criterion")) change.criterion = Number(val("criterion"));
      else delete change.criterion;
    }
    if (action === "create" || action === "edit") change.metrics = readMetrics(data);
    if (action === "progress" && g)
      change.metrics = g.metrics.map((m, i) => ({
        ...m,
        current: Number(val("metric-" + i)),
      }));
    if (action === "share") {
      change.thread = thread;
      change.entry = entries[0]?.id;
      change.cursor = cursor;
      change.reviews = entries.map((x) => ({
        entry: x.id,
        role: val("review-role-" + x.id) || x.kind,
        plans: selectedPlans(x, data),
        reason: val("review-reason-" + x.id),
      }));
    }
    const batchKey = key.current;
    lock(true);
    fail("");
    try {
      await api.changeGoals(space, { key: batchKey, changes: [change] });
      if (action === "share" && entries.length === 50) {
        await refresh();
        showPage([...pages, entries[49].id], "本页已确认。重复来源不会重复建项。");
        return;
      }
      setAction("");
      await refresh();
      if (fresh) {
        search("");
        period("");
        filterProject("");
        flag("全部");
        collapse([]);
        open("");
      }
    } catch (e) {
      fail(String(e));
    } finally {
      lock(false);
    }
  }
  const sources = (x: Goal) => (
    <div className="gw-bar">
      {x.work?.origin_thread && <button onClick={() => select(x.work!.origin_thread)}>原始会话</button>}
      {x.thread && x.thread !== x.work?.origin_thread && <button onClick={() => select(x.thread)}>来源会话</button>}
      {x.import_thread && x.import_thread!==x.thread && <button onClick={()=>select(x.import_thread!)}>查看导入来源</button>}
      {x.proofSource && x.action === "progress" && <button onClick={() => select(x.proofSource)}>证据会话</button>}
      {x.decisionSource && <button onClick={() => select(x.decisionSource)}>决策会话</button>}
      {x.work?.origin_entry && x.work.origin_entry !== x.entry && <small>原始共享 {x.work.origin_entry}</small>}
      {x.matter && (!x.work || x.work.matter_thread) && (
        <button
          onClick={() => {
            const t = x.work ? x.work.matter_thread : matters.find((m) => m.id === x.matter && m.space_id === space)?.thread_id;
            if (t) select(t);
            else fail("事项不在当前可见列表");
          }}
        >
          关联事项
        </button>
      )}
      {x.entry && <small>共享记录 {x.entry}</small>}
      {x.turn && <small>轮次 {x.turn}</small>}
    </div>
  );
  return (
    <div className="gw" ref={pane}>
      <header className="gw-bar">
        <button aria-label="菜单" onClick={menu}>
          <Menu size={17} />
        </button>
        {g ? (
          <button onClick={() => open("")}>‹ 目标列表</button>
        ) : (
          <h2>目标</h2>
        )}
        <span className="grow" />
        <button
          onClick={() => {
            fail("");
            void refresh();
          }}
        >
          刷新
        </button>
        {!g && (
          <>
            <button onClick={() => form("import")}>对话导入</button>
            <button onClick={() => form("vision")}>新建愿景</button>
            <button className="main" onClick={() => form("create")}>
              <Plus size={14} />
              新建目标
            </button>
          </>
        )}
      </header>
      {error && !action && <p role="alert">{error}</p>}
      {!g ? (
        <div className="gw-body">
          <div className="gw-bar">
            {["全部", "需关注", "进行中", "已暂停", "已完成"].map((x) => (
              <button
                className={filter === x ? "selected" : ""}
                key={x}
                onClick={() => flag(x)}
              >
                {x}
              </button>
            ))}
            <span className="grow" />
            <input
              type="search"
              value={q}
              onChange={(ev) => search(ev.target.value)}
              placeholder="搜索目标、标准、项目或话题"
            />
            {!!projects?.length&&<select aria-label="关联项目" value={project} onChange={e=>filterProject(e.target.value)}><option value="">全部项目</option>{projects.map(p=><option key={p.id} value={p.id}>{p.title||p.slug}</option>)}</select>}
            <select
              aria-label="周期"
              value={cycle}
              onChange={(ev) => period(ev.target.value)}
            >
              <option value="">全部周期</option>
              {Array.from(
                new Set(goals.map((x) => x.cycle).filter(Boolean)),
              ).map((c) => (
                <option key={c}>{c}</option>
              ))}
            </select>
          </div>
          {loading ? (
            <p>读取中…</p>
          ) : !rows.length ? (
            <div className="space-y-3">
              <h3>你想让 Alex 帮你达成什么？</h3>
              <p>项目里的仓库不会自动变成目标。可以从已有讨论开始，先核对范围和完成标准，再决定要不要执行。</p>
              <button type="button" onClick={()=>form("create")}>创建第一个目标</button>
              {Array.from(new Set(threads.filter(t=>t.space_id===space && t.topic && !t.source_channel.startsWith("system:")).map(t=>t.topic))).slice(0,5).map(topic=>
                <button type="button" key={topic} onClick={()=>{const origin=threads.find(t=>t.space_id===space && t.topic===topic && !t.source_channel.startsWith("system:"));if(origin)select(origin.id);}}>回看「{topic}」的讨论</button>)}
            </div>
          ) : (
            <>
              <div className="gw-grid gw-label">
                {[
                  "目标",
                  "状态",
                  "卡点 / 下一步",
                  "截止或复查",
                  "最近证据",
                  "来源",
                ].map((x) => (
                  <span key={x}>{x}</span>
                ))}
              </div>
              {[...visions, { id: "", name: "独立目标" }].map((v) => {
                const items = visible.filter((x) => x.vision === v.id);
                if (!items.length && (q || cycle || project || filter !== "全部"))
                  return null;
                return (
                  <section key={v.id}>
                    <div className="gw-bar gw-group">
                      <button
                        onClick={() =>
                          collapse(
                            closed.includes(v.id)
                              ? closed.filter((i) => i !== v.id)
                              : [...closed, v.id],
                          )
                        }
                      >
                        {closed.includes(v.id) ? (
                          <ChevronRight size={14} />
                        ) : (
                          <ChevronDown size={14} />
                        )}
                        {v.name} <small>{(q || cycle || project || filter !== "全部") && "筛选内 · "}{goalSummary(items)}</small>
                      </button>
                      <span className="grow" />
                      <button onClick={() => form("create", v.id)}>
                        ＋ 目标
                      </button>
                      <GoalLinks rows={items} topic={topic}/>
                    </div>
                    {!closed.includes(v.id) &&
                      items.map((x) => (
                        <button
                          className="gw-grid gw-row"
                          key={x.id}
                          onClick={() => open(x.id)}
                        >
                          <span>
                            <b>{x.name}</b>
                            {related(x)&&<small>{related(x)}</small>}
                            <small>{goalDates([x])} · {x.topics?.length||0} 个话题</small>
                            <small className="gw-standard">第 {x.phase} 阶段 · {x.standard}</small>
                            <small>
                              {x.parent
                                ? "↳ " +
                                  goals.find((y) => y.id === x.parent)?.name
                                : [x.kind, x.cycle, x.owner]
                                    .filter(Boolean)
                                    .join(" · ")}
                            </small>
                          </span>
                          <span className={x.blocker ? "warn" : "label"}>
                            ● {state(x)}
                            <small>{workLabel(x)}</small>
                          </span>
                          <span>
                            <strong className="warn">{x.blocker}</strong>
                            {x.status === "done" ? "已复盘" : x.next}
                            {x.pending && <small>待讨论 · {x.pending.slice(0,80)}</small>}
                          </span>
                          <span>{x.due}</span>
                          <span>
                            <strong className={expired(x) ? "warn" : ""}>{proofLabel(x)}</strong>
                            {x.evidence && <small>{x.evidence}</small>}
                          </span>
                          <small>
                            {x.import_thread || x.turn
                              ? "对话导入"
                              : x.entry
                                ? "话题共享"
                                : x.thread
                                  ? "会话"
                                  : x.matter
                                    ? "事项"
                                    : "本地"}
                          </small>
                        </button>
                      ))}
                  </section>
                );
              })}
              {!visible.length && goals.length > 0 && <p>没有匹配的目标</p>}
            </>
          )}
        </div>
      ) : (
        <div className="gw-body gw-detail">
          <small>
            {visions.find((v) => v.id === g.vision)?.name || "独立目标"} · 第{" "}
            {g.phase} 阶段 · {[g.cycle,g.due,state(g),g.owner].filter(Boolean).join(" · ")}
          </small>
          <h2>{g.name}</h2>
          <GoalLinks rows={[g]} topic={topic}/>
          {related(g)&&<p>关联项目 · {related(g)}</p>}
          {(g.related_threads||[]).map(id=>threads.find(t=>t.id===id && t.space_id===space)).map(t=>t&&<button key={t.id} onClick={()=>select(t.id)}>回看 · {t.title}</button>)}
          {g.follow_step && g.status === "active" && !g.blocker && (
            <button disabled={busy} onClick={async () => {
              lock(true);
              fail("");
              try {
                await api.changeGoals(space, {key:crypto.randomUUID(), changes:[{action:"request_next",id:g.id,version:g.version}]});
                await refresh();
              } catch (e) { fail(String(e)); } finally { lock(false); }
            }}>申请下一步独立授权</button>
          )}
          <div className="gw-note">
            {g.blocker && <p className="warn">{g.blocker}</p>}
            <p>下一步　{g.next}</p>
            <GoalWorkDetail goal={g} select={select} />
            {g.pending && <p>待讨论　{g.pending}</p>}
            <small>
              最近变化　{actions[g.action]} · {g.note || g.reason} ·{" "}
              {new Date(g.recorded).toLocaleString()}
            </small>
          </div>
          <div className="gw-bar">
            {(g.status === "done"
              ? ["stage"]
              : [
                  "progress",
                  "decision",
                  g.status === "paused" ? "resume" : "pause",
                  "finish",
                  "share",
                ]
            ).map((a) => (
              <button
                key={a}
                className={a === "progress" ? "main" : ""}
                onClick={() => form(a)}
              >
                {actions[a]}
              </button>
            ))}
            <button onClick={() => resume(g.name + "（" + g.id + "）")}>
              总台接续
            </button>
          </div>
          <article>
            <div className="gw-bar">
              <b>完成标准</b>
              {g.status !== "done" && (
                <button onClick={() => form("edit")}>编辑标准</button>
              )}
            </div>
            <GoalChecks goal={g} select={select} />
            {g.metrics.map((m, i) => (
              <p key={i}>
                {g.kind} · {m.name}　基线 {m.baseline} → 当前 {m.current}　目标{" "}
                {m.direction === "down" ? "≤" : "≥"} {m.target} {m.unit}
                <small>
                  实际值　
                  {history
                    .filter(
                      (x) =>
                        x.phase === g.phase &&
                        ["create", "stage", "progress", "adopt"].includes(x.action) &&
                        x.metrics[i],
                    )
                    .map((x) => x.metrics[i].current)
                    .reverse()
                    .join(" → ")}{" "}
                  {m.unit}
                </small>
              </p>
            ))}
            <p>
              {proofLabel(g)} · 只统计本人按标准记录且有效的证据。执行结束不会自动通过验收。
            </p>
            {g.evidence && !g.checks?.some(c=>c.evidence) && <p>原有整体验证记录，需逐项复核 · {g.evidence}</p>}
            {g.source && <p>来源摘录　{g.source}</p>}
            {sources(g)}
          </article>
          <article>
            <b>当前决策</b>
            <p>{g.decision || "暂无记录"}</p>
            <small>{g.rationale}</small>
          </article>
          {goals.some(x => x.parent === id) && <small>子目标 · {goalSummary(goals.filter(x => x.parent === id))}</small>}
          <div className="gw-bar">
            {g.parent && (
              <button onClick={() => open(g.parent)}>上级目标</button>
            )}
            {goals
              .filter((x) => x.parent === id)
              .map((x) => (
                <button key={x.id} onClick={() => open(x.id)}>
                  {x.name} · 第 {x.phase} 阶段 · {state(x)}{x.blocker ? " · " + x.blocker : ""}
                </button>
              ))}
            {g.status !== "done" && (
              <button onClick={() => form("create", g.vision, id)}>
                ＋ 子目标
              </button>
            )}
          </div>
          <div className="gw-bar">
            {["工作日志", "决策历史", "阶段复盘"].map((t) => (
              <button
                className={tab === t ? "selected" : ""}
                key={t}
                onClick={() => setTab(t)}
              >
                {t}
              </button>
            ))}
          </div>
          {history
            .filter(
              (x) =>
                tab === "工作日志" ||
                (tab === "决策历史"
                  ? x.action === "decision" || (x.action === "share" && (x.share_role === "conclusion" || x.decision === x.note))
                  : ["stage", "pause", "finish", "resume"].includes(x.action)),
            )
            .map((x) => (
              <article key={x.version}>
                <small>
                  版本 {x.version} · {new Date(x.recorded).toLocaleString()} ·{" "}
                  {actions[x.action]}
                </small>
                <p>
                  {x.action === "decision" ||
                  (x.action === "share" && x.decision === x.note)
                    ? [x.previous, x.decision].filter(Boolean).join(" → ")
                    : x.note}
                </p>
                {x.action==="adopt" && <small>
                  {[x.owner,x.due].filter(Boolean).join(" · ")}
                </small>}
                {related(x)&&<small>当时关联的项目 · {related(x)}</small>}
                {x.reason && <p>原因　{x.reason}</p>}
                <p>
                  {x.standard} · {x.next} {x.blocker}
                </p>
                {x.evidence && x.action === "progress" && (!x.checks?.some(c=>c.version) || x.checks.some(c=>c.version===x.version)) && <small>
                  第 {x.phase} 阶段 · {historicalProof(x,g)} {x.evidence !== x.note && x.evidence}
                  {x.expires && " · 有效至 " + x.expires}
                </small>}
                {x.metrics.map((m) => (
                  <small key={m.name}>
                    {m.name} {m.current} {m.unit}
                  </small>
                ))}
                {sources(x)}
              </article>
            ))}
          {(history.at(-1)?.version || 0) > 1 && (
            <button
              onClick={async () => {
                try {
                  setHistory([
                    ...history,
                    ...(await api.goals(space, id, history.at(-1)?.version)),
                  ]);
                } catch (e) {
                  fail(String(e));
                }
              }}
            >
              更早记录
            </button>
          )}
        </div>
      )}

      {action === "import" ? (
        <GoalImport
          space={space}
          close={() => form("")}
          saved={() => {
            form("");
            search("");
            period("");
        filterProject("");
            flag("全部");
            collapse([]);
            void refresh();
          }}
        />
      ) : (
        action && (
          <dialog
            ref={(el) => {
              if (el && !el.open) el.showModal();
            }}
            onCancel={() => form("")}
          >
            <form onSubmit={submit}>
              <h2>{parent ? "新建子目标" : actions[action]}</h2>
              {action === "edit" && (
                <>
                  <label>
                    目标名称
                    <input name="name" required defaultValue={g?.name} />
                  </label>
                  <label>
                    负责人
                    <input name="owner" defaultValue={g?.owner} />
                  </label>
                  <MetricFields
                    key={`edit-metrics:${g?.id}:${g?.version}`}
                    goals={goals}
                    initialKind={g?.kind}
                    initialMetrics={g?.metrics}
                  />
                  {g && goals.some((x) => x.parent === g.id) && (
                    <fieldset className="gw-choices">
                      <legend>验收必须完成的子目标（勾选后未完成将阻塞父目标验收）</legend>
                      <input type="hidden" name="required_children-defined" value="1" />
                      <div>
                        {goals
                          .filter((x) => x.parent === g.id)
                          .map((ch) => (
                            <label key={ch.id}>
                              <input
                                type="checkbox"
                                name="required_children"
                                value={ch.id}
                                defaultChecked={Boolean(g.required_children?.includes(ch.id))}
                              />
                              <span>
                                {ch.name} · {state(ch)}
                              </span>
                            </label>
                          ))}
                      </div>
                    </fieldset>
                  )}
                </>
              )}
              {["vision", "create"].includes(action) && (
                <label>
                  名称
                  <input required name="name" />
                </label>
              )}
              {action === "create" && (
                <>
                  <label>
                    愿景
                    <select
                      name="vision"
                      value={vision}
                      onChange={(ev) => {
                        group(ev.target.value);
                        child("");
                      }}
                    >
                      <option value="">独立目标</option>
                      {visions.map((v) => (
                        <option key={v.id} value={v.id}>
                          {v.name}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label>
                    上级目标
                    <select
                      name="parent"
                      value={parent}
                      onChange={(ev) => child(ev.target.value)}
                    >
                      <option value="">无</option>
                      {goals
                        .filter(
                          (x) => x.vision === vision && x.status !== "done",
                        )
                        .map((x) => (
                          <option key={x.id} value={x.id}>
                            {x.name}
                          </option>
                        ))}
                    </select>
                  </label>
                  <label>
                    负责人
                    <input name="owner" />
                  </label>
                  <MetricFields goals={goals} />
                </>
              )}
              {(action==="create"||action==="edit")&&<GoalLinkEditor projects={projects} threads={threads.filter(t=>t.space_id===space)} goal={action==="edit"?g:undefined}/>}
              {["create", "edit", "stage"].includes(action) && (
                <>
                  <label>
                    周期
                    <input
                      name="cycle"
                      defaultValue={action === "edit" ? g?.cycle : ""}
                    />
                  </label>
                  <label>
                    截止 / 复查日期
                    <input
                      type="date"
                      required
                      name="due"
                      defaultValue={action === "edit" ? g?.due : ""}
                    />
                  </label>
                  <label>
                    可验证完成标准
                    <textarea
                      required
                      name="standard"
                      placeholder="每行一条，可分别验证"
                      rows={3}
                      defaultValue={action === "edit" ? g?.standard : ""}
                    />
                    <small>每行一项，最多 64 项。修改标准、周期、项目或关联事项后需要重新核对，旧证据仍在工作日志里。</small>
                  </label>
                </>
              )}
              {["progress", "create", "edit", "stage"].includes(action) && (
                <>
                  <label>
                    卡点
                    <input
                      name="blocker"
                      defaultValue={
                        ["progress", "edit"].includes(action) ? g?.blocker : ""
                      }
                    />
                  </label>
                  <label>
                    下一步
                    <input
                      name="next"
                      required
                      defaultValue={
                        ["progress", "edit"].includes(action) ? g?.next : ""
                      }
                    />
                  </label>
                </>
              )}
              {action === "progress" && (
                <>
                  {(g?.checks?.length ?? 0) > 1 && (
                    <label>本次核对的完成标准
                      <select name="criterion" defaultValue="">
                        <option value="">仅记录进展</option>
                        {g?.checks?.map((c,i)=><option key={i} value={i+1}>{i+1}. {c.criterion}</option>)}
                      </select>
                    </label>
                  )}
                  <label>
                    证据或观察原文
                    <textarea name="evidence" placeholder="填写即表示你已核对这项标准，留空只记录进展" />
                    <small>更新指标数值或更换关联事项会使原证据失效，需按最新数值重新核对。</small>
                  </label>
                  <label>
                    证据有效至（可选，UTC 日期）
                    <input type="date" name="expires" />
                  </label>
                  {g?.metrics.map((m, i) => (
                    <label key={i}>
                      {m.name} · {m.unit}
                      <input
                        type="number"
                        required
                        step="any"
                        name={"metric-" + i}
                        defaultValue={m.current}
                      />
                    </label>
                  ))}
                </>
              )}
              {["decision", "progress", "finish"].includes(action) && (
                <label>
                  {action === "decision"
                    ? "新决定"
                    : action === "finish"
                      ? "复盘结论与依据"
                      : "工作进展"}
                  <textarea name="note" required />
                </label>
              )}
              {["decision", "edit", "pause", "resume", "stage"].includes(
                action,
              ) && (
                <label>
                  原因 / 阶段对齐
                  <textarea name="reason" required />
                </label>
              )}
              {["decision", "progress", "create"].includes(action) && (
                <>
                  <label>
                    来源会话
                    <select name="thread">
                      <option value="">无</option>
                      {threads
                        .filter((t) => t.space_id === space)
                        .map((t) => (
                          <option key={t.id} value={t.id}>
                            {t.kind==="main"?"总台 · 主对话":t.title || "未命名会话"}
                          </option>
                        ))}
                    </select>
                  </label>
                  <label>
                    关联事项
                    <select name="matter">
                      <option value="">无</option>
                      {matters
                        .filter((m) => m.space_id === space)
                        .map((m) => (
                          <option key={m.id} value={m.id}>
                            {m.title}
                          </option>
                        ))}
                    </select>
                  </label>
                </>
              )}
              {action === "share" && (
                <>
                  <label>
                    选择已共享话题的会话
                    <select
                      required
                      value={thread}
                      onChange={(ev) => {
                        showPage([]);
                        source(ev.target.value);
                      }}
                    >
                      <option value="">选择会话</option>
                      {threads
                        .filter((t) => t.space_id === space && t.topic)
                        .map((t) => (
                          <option key={t.id} value={t.id}>
                            {t.topic} · {t.kind==="main"?"总台 · 主对话":t.title || "未命名会话"}
                          </option>
                        ))}
                    </select>
                  </label>
                  <p>
                    每页最多 50 条，仅确认当前页。翻页不保存未确认选择。勾选后确认建立或关联只读核对待办，沿用阶段截止日。不会执行，执行需另行审批。
                  </p>
                  {thread && <div className="gw-bar">
                    <button type="button" disabled={busy || pageBusy} onClick={() => showPage([])}>刷新最新</button>
                    <button type="button" disabled={busy || pageBusy || !cursor} onClick={() => showPage(pages.slice(0,-1))}>较新记录</button>
                    <button type="button" disabled={busy || pageBusy || entries.length !== 50} onClick={() => showPage([...pages, entries[49].id])}>更早记录</button>
                    <small role="status">{pageStatus} {pageBusy ? "读取中" : entries.length ? "第 " + (pages.length + 1) + " 页 · " + entries.length + " 条" : "本页无记录"}</small>
                  </div>}
                  {entries.map((x) => (
                    <article key={x.id}>
                      {x.kind} · {new Date(x.created_at).toLocaleString()}
                      <p>{x.body}</p>
                      <TopicPlanPreview entry={x} entries={entries} />
                      {x.kind !== "question" && (
                        <select name={"review-role-" + x.id} aria-label="迁入用途" defaultValue={reviewRole(x, entries)}>
                          {x.kind === "conclusion" && <option value="conclusion">决策</option>}
                          {x.kind === "matter" && <option value="matter">关联事项</option>}
                          <option value="log">工作日志</option>
                          {!x.plans?.length && <option value="work">建立待核验子目标</option>}
                        </select>
                      )}
                      {x.kind === "conclusion" && <input name={"review-reason-" + x.id} placeholder="决策变更原因（可选）" />}
                    </article>
                  ))}
                </>
              )}
              {action === "finish" && g && (
                <>
                  <p>{problem(g,goals) || "核对以下证据后确认达成，下一阶段不会自动开始。"}</p>
                  <GoalChecks goal={g}/>
                </>
              )}
              {error && <p role="alert">{error}</p>}
              <footer className="gw-bar">
                <button type="button" disabled={busy} onClick={() => form("")}>
                  取消
                </button>
                <button
                  className="main"
                  disabled={
                    busy ||
                    (action === "finish" && !!g && !!problem(g, goals)) ||
                    (action === "share" && !entries.length)
                  }
                >
                  {action === "finish"
                    ? "确认达成"
                    : action === "share"
                      ? entries.length === 50 ? "确认本页并查看更早记录" : "确认本页及勾选的计划"
                      : "保存"}
                </button>
              </footer>
            </form>
          </dialog>
        )
      )}
    </div>
  );
}

// A duplicate link still belongs in the history, but should not replace the latest decision.
export function reviewRole(entry: TopicEntry, entries: TopicEntry[]) {
  if (entry.kind !== "conclusion") return entry.kind;
  const referencesPlan = entries.some(row => row.plans?.some(p => entry.body.includes("t=" + p.thread)));
  return entry.plans?.length || referencesPlan ? "log" : entry.kind;
}

export function TopicPlanPreview({ entry: x, entries }: { entry: TopicEntry; entries: TopicEntry[] }) {
  return <>
    {x.plans?.map(p => (
      <fieldset key={p.thread} className="gw-plan">
        <label><input type="checkbox" name={"review-plan-" + p.thread} />{p.matter ? "关联待办" : "建立待办"} · {p.title}</label>
        <p>建议　{p.next}</p>
        <p>完成标准　{p.standard}</p>
        <small>来源会话 {p.thread} · 共享 {x.id}</small>
        {(p.questions.length > 0 || entries.some(q => q.kind === "question")) && <details open={p.questions.length > 0}>
          <summary>未结问题 · {p.questions.length ? "先对齐以下依赖" : "可补选阻塞项"}</summary>
          {p.questions.filter(id => !entries.some(e => e.id === id)).map(id => (
            <p key={id}>跨页依赖 · {p.question_bodies?.[id]} <small>共享记录 {id}</small></p>
          ))}
          {entries.filter(q => q.kind === "question").map(q => (
            <label key={q.id}><input type="checkbox" name={"review-question-" + p.thread} value={q.id}
              defaultChecked={p.questions.includes(q.id)} disabled={p.questions.includes(q.id)} />{q.body}</label>
          ))}
        </details>}
      </fieldset>
    ))}
  </>;
}

export function selectedPlans(x: TopicEntry, data: FormData) {
  return (x.plans ?? [])
    .filter(p => data.has("review-plan-" + p.thread))
    .map(p => ({
      ...p, question_bodies: undefined,
      questions: [...new Set([...p.questions, ...data.getAll("review-question-" + p.thread).map(String)])],
    }));
}
