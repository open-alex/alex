import { MCPConnect } from "./MCPConnect";
import { ToolAccess } from "./ToolAccess";
import type { ToolDirectory } from "../api/client";
import { Agents } from "./Agents";
import type { AgentDirectory } from "../api/client";
import { useCallback, useEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  ArrowUpRight,
  ChevronLeft,
  ChevronRight,
  BookOpen,
  Monitor,
  Network,
  Orbit,
  Plug,
  Plus,
  Search,
  Server,
  Target,
  MessagesSquare,
  History,
  ListChecks,
  RotateCcw,
  Workflow,
  X,
} from "lucide-react";
import {
  api,
  type ThreadDTO,
  type FrontDeskStreamItemDTO,
  type MatterDTO,
  type Goal,
  type BrainDocDTO,
  type NodeDTO,
  type CapabilityProfileDTO,
  type ExternalMCPServerDTO,
} from "../api/client";
import { matterStatus } from "../lib/decisions";
import "./library.css";

type Props = {
  page: "graph" | "integrations";
  space: string;
  threads: ThreadDTO[];
  streams: FrontDeskStreamItemDTO[];
  matters: MatterDTO[];
  nodes: NodeDTO[];
  select: (id: string) => void;
  go: (id: "goals" | "spaces" | "nodes" | "brain" | "topics" | "settings") => void;
  doc: (path: string) => void;
  topic: (name: string) => void;
  goal: (id: string) => void;
};
type Catalog = {
  docs: BrainDocDTO[];
  goals: Goal[];
  caps: CapabilityProfileDTO[];
  servers: ExternalMCPServerDTO[];
  errors: string[];
};
export default function Library(props: Props) {
  const [data, setData] = useState<Catalog>();
  const [attempt, retry] = useState(0);
  useEffect(() => {
    let alive = true;
    const errors: string[] = [];
    const safe = <T,>(name: string, req: Promise<T[]>): Promise<T[]> =>
      req.catch(() => {
        errors.push(name);
        return [];
      });
    const graph = props.page === "graph";
    void Promise.all([
      safe("知识", api.listBrainDocs("", props.space)),
      graph ? safe("目标", api.goals(props.space)) : [],
      graph ? [] : safe("派工配置", api.listCapabilities()),
      graph ? [] : safe("MCP", api.listExternalMCP()),
    ]).then(([docs, goals, caps, servers]) => {
      if (alive)
        setData({
          docs: docs.filter(
            (d) =>
              d.space_id === props.space ||
              d.space_id === "shared" ||
              (!d.space_id && d.path.startsWith("shared/")),
          ),
          goals,
          caps,
          servers,
          errors,
        });
    });
    return () => {
      alive = false;
    };
  }, [props.page, props.space, attempt]);
  if (!data)
    return (
      <p role="status" className="p-5">
        正在读取当前空间…
      </p>
    );
  return (
    <div className="flex h-full min-h-0 flex-col">
      {data.errors.length > 0 && (
        <p role="alert" className="p-2 text-sm text-orange">
          {data.errors.join("、")}读取失败，结果可能不完整。
          <button onClick={() => retry(attempt + 1)}>重新加载</button>
        </p>
      )}
      <div className="min-h-0 flex-1">
        {props.page === "graph" ? (
          <Atlas {...props} data={data} />
        ) : (
          <Connections {...props} data={data} refreshCatalog={() => retry((n) => n + 1)} />
        )}
      </div>
    </div>
  );
}

const kinds = {
  知识: BookOpen,
  目标: Target,
  话题: Orbit,
  会话: MessagesSquare,
  决定: History,
  任务: ListChecks,
};
type Kind = keyof typeof kinds;
type Source = "明确关联" | "人工确认" | "推测" | "来源未记录";
type Node = { id: string; title: string; kind: Kind; info: string; open: () => void; action: string };
type Link = { a: string; b: string; name: string; source: Source; proof: string };
function model(props: Props & { data: Catalog }) {
  const nodes = new Map<string, Node>(),
    edges: Link[] = [];
  function add(id: string, kind: Kind, title: string, info: string, action: string, open: () => void) {
    nodes.set(id, { id, title, kind, info, action, open });
  }
  const pairs = new Set<string>();
  function link(a: string, b: string, name: string, source: Source, proof: string) {
    if (a !== b && nodes.has(a) && nodes.has(b) && !pairs.has([a, b, name, source].join("\0"))) {
      pairs.add([a, b, name, source].join("\0"));
      edges.push({ a, b, name, source, proof });
    }
  }
  const threads = props.threads.filter(
    (t) =>
      t.space_id === props.space &&
      !t.source_channel.startsWith("system:") &&
      !t.source_channel.includes("goal-import") &&
      !(t.title || "").startsWith("目标导入"),
  );
  const topicCounts = new Map<string, number>();
  for (const t of threads) if (t.topic) topicCounts.set(t.topic, (topicCounts.get(t.topic) || 0) + 1);
  for (const [name, n] of topicCounts)
    add("t/" + name, "话题", name, n + " 段可见会话", "打开话题", () => props.topic(name));
  for (const t of threads) {
    add(
      "c/" + t.id,
      "会话",
      t.kind === "main" ? "总台" : t.title || "未命名会话",
      [t.topic, t.state === "archived" ? "已归档" : "可继续", t.source_channel].filter(Boolean).join(" · "),
      "回到会话",
      () => props.select(t.id),
    );
    if (t.topic) link("c/" + t.id, "t/" + t.topic, "归属话题", "明确关联", "来源为会话的话题归属记录。");
  }
  for (const m of props.matters) {
    if (m.space_id !== props.space || m.source_channel?.startsWith("system:")) continue;
    const thread = m.thread_id;
    add("m/" + m.id, "任务", m.title, matterStatus(m), thread ? "查看任务会话" : "查看目标", () =>
      thread ? props.select(thread) : props.go("goals"),
    );
    link("m/" + m.id, "c/" + thread, "执行会话", "明确关联", "来源为任务的执行会话。");
    link("m/" + m.id, "c/" + m.origin_thread_id, "原始委托", "明确关联", "该任务的委托从这段会话发起。");
  }
  for (const g of props.data.goals)
    add("g/" + g.id, "目标", g.name, [g.standard, g.next].filter(Boolean).join(" · "), "打开目标", () =>
      props.goal(g.id),
    );
  for (const g of props.data.goals) {
    const key = "g/" + g.id;
    for (const tid of g.related_threads || [])
      link(key, "c/" + tid, "关联讨论", "人工确认", "目标版本 " + g.version + " 的关联记录");
    link(key, "m/" + g.matter, "关联任务", "明确关联", "目标版本 " + g.version + " 指向此任务。");
    link(key, "c/" + g.thread, "原始讨论", "明确关联", "来源为目标关联的会话。");
    link(key, "g/" + (g.parent || g.vision), "目标归属", "明确关联", "当前目标的上级记录。");
    if (g.decision) {
      add("d/" + g.id, "决定", g.decision, g.rationale || g.reason, "查看决定", () => props.goal(g.id));
      link("d/" + g.id, key, "当前决定", "明确关联", g.rationale || g.reason || "来源为当前目标的决策记录。");
      link("d/" + g.id, "c/" + g.decisionSource, "决策来源", "明确关联", "决定原始会话。");
    }
  }
  const entity = new Map<string, string>();
  const duplicates = new Set<string>();
  for (const d of props.data.docs) {
    if (d.entity_id) {
      if (entity.has(d.entity_id)) duplicates.add(d.entity_id);
      entity.set(d.entity_id, d.path);
    }
    add("k/" + d.path, "知识", d.title || d.path, d.snippet || d.path, "查看原文", () => props.doc(d.path));
    if (d.category) {
      add("folder/" + d.category, "知识", d.category, "知识分类", "进入知识库", () => props.go("brain"));
      link("k/" + d.path, "folder/" + d.category, "所在分类", "明确关联", "按保存时的知识分类归组。");
    }
  }
  const kinds: Record<string, string> = {
    belongs_to: "归属",
    depends_on: "依赖",
    calls: "调用",
    documents: "记录",
    references: "引用",
  };
  for (const d of props.data.docs)
    for (const r of d.relations ?? []) {
      const path = entity.get(r.target);
      if (!path || duplicates.has(r.target)) continue;
      const src =
        r.source === "manual"
          ? "人工确认"
          : r.source === "deterministic"
            ? "明确关联"
            : r.source === "inferred"
              ? "推测"
              : "来源未记录";
      if (src === "推测" && !r.evidence?.trim()) continue;
      const reason = [
        r.evidence || "未附证据",
        src === "推测" ? "不用于验收或派工" : "",
        src === "推测" && r.confidence ? "置信度 " + Math.round(r.confidence * 100) + "%" : "",
      ]
        .filter(Boolean)
        .join(" · ");
      link("k/" + d.path, "k/" + path, kinds[r.type] || r.type, src, reason);
    }
  return { nodes, edges };
}
const icons: Record<Kind, string> = {
  知识: "jade",
  目标: "blue",
  会话: "violet",
  话题: "indigo",
  决定: "amber",
  任务: "rose",
};
function Glyph({ kind }: { kind: Kind }) {
  const Icon = kinds[kind];
  return (
    <i className={"kg-symbol " + icons[kind]}>
      <Icon size={16} />
    </i>
  );
}
function Atlas(props: Props & { data: Catalog }) {
  const detail = useRef<HTMLElement>(null);
  function choose(d: string) {
    pick(d);
    if (matchMedia("(max-width:1130px)").matches)
      requestAnimationFrame(() => detail.current?.scrollIntoView({ block: "start" }));
  }
  const { nodes, edges } = model(props);
  const root =
    edges.find((x) => x.a.startsWith("k/") && x.b.startsWith("k/"))?.a ||
    edges.find((x) => x.b.startsWith("t/"))?.b ||
    edges[0]?.a ||
    nodes.keys().next().value ||
    "";
  const [id, focus] = useState(""),
    [trail, history] = useState<string[]>([]),
    [q, search] = useState(""),
    [source, filter] = useState("全部"),
    [picked, pick] = useState("");
  const center = nodes.get(id) || nodes.get(root);
  if (!center)
    return (
      <div className="kg-page">
        <h2>知识图谱</h2>
        <p>这个空间还没有可查看的记录。先从一段对话开始。</p>
        <button onClick={() => props.go("topics")}>打开话题</button>
      </div>
    );
  const current = center.id;
  const related = edges
    .filter((l) => (l.a === center.id || l.b === center.id) && (source === "全部" || l.source === source))
    .map((l) => ({
      item: nodes.get(l.a === center.id ? l.b : l.a)!,
      edge: {
        ...l,
        name: (l.a === center.id ? "→ " : "← ") + l.name,
        proof: nodes.get(l.a)!.title + " → " + nodes.get(l.b)!.title + " · " + l.proof,
      },
    }));
  const neighbors = Array.from(
    related
      .reduce((byID, row) => {
        const prev = byID.get(row.item.id);
        if (!prev) byID.set(row.item.id, row);
        else
          byID.set(row.item.id, {
            ...prev,
            edge: {
              ...prev.edge,
              proof: prev.edge.proof + "；" + row.edge.name + "（" + row.edge.source + "）" + row.edge.proof,
            },
          });
        return byID;
      }, new Map<string, (typeof related)[number]>())
      .values(),
  );
  const selected = neighbors.find((t) => t.item.id === picked),
    item = selected?.item || center;
  function move(to: string) {
    detail.current?.closest(".kg-page")?.scrollTo(0, 0);
    if (current !== to) history([...trail, current]);
    focus(to);
    pick("");
    filter("全部");
    search("");
  }
  const results = [...nodes.values()].filter((d) =>
    [d.title, d.info, d.kind].join(" ").toLowerCase().includes(q.toLowerCase().trim()),
  );
  const visible = neighbors.slice(0, 12);
  const height = Math.max(360, Math.ceil(visible.length / 2) * 110 + 54);
  return (
    <div className="kg-page">
      <header className="library-between">
        <div>
          <h2>
            <Network />
            知识图谱
          </h2>
          <small>从一条记录出发，查看它与目标、任务和讨论的关系。</small>
        </div>
        <div className="kg-search">
          <Search size={15} />
          <input
            type="search"
            aria-label="搜索图谱"
            placeholder="搜索知识、目标或话题"
            value={q}
            onChange={(e) => search(e.target.value)}
          />
          {q && (
            <div>
              {results.map((d) => (
                <button key={d.id} onClick={() => move(d.id)}>
                  <Glyph kind={d.kind} />
                  {d.title}
                  <small>{d.kind}</small>
                </button>
              ))}
              {!results.length && <p>没有找到相关记录</p>}
            </div>
          )}
        </div>
      </header>
      <div className="kg-layout">
        <div className="kg-map">
          <div className="kg-actions">
            <button
              disabled={!trail.length}
              onClick={() => {
                focus(trail.at(-1)!);
                history(trail.slice(0, -1));
                filter("全部");
                pick("");
              }}
            >
              <ChevronLeft size={16} />
              上一步
            </button>
            <button
              onClick={() => {
                focus(root);
                pick("");
                filter("全部");
                search("");
                history([]);
              }}
            >
              <RotateCcw size={14} />
              复位
            </button>
            <span className="grow" />
            <select
              aria-label="关系来源"
              value={source}
              onChange={(e) => {
                filter(e.target.value);
                pick("");
              }}
            >
              {["全部", ...new Set(edges.map((e) => e.source))].map((s) => (
                <option key={s} value={s}>
                  {s === "全部" ? "全部来源" : s}
                </option>
              ))}
            </select>
          </div>
          <div className="kg-canvas" style={{ height }}>
            <svg
              className="kg-lines"
              viewBox={`0 0 1000 ${height}`}
              preserveAspectRatio="none"
              aria-hidden="true"
            >
              {visible.map(({ item: d, edge }, j) => {
                const y = (position(j, visible.length) * height) / 100,
                  x = j % 2 ? 850 : 150;
                return (
                  <path
                    d={`M500 ${height / 2} C ${x > 500 ? 690 : 310} ${height / 2}, ${x > 500 ? 620 : 380} ${y}, ${x} ${y}`}
                    key={d.id}
                    className={d.id === picked ? "active" : ""}
                    strokeDasharray={edge.source === "推测" ? "5 4" : undefined}
                  />
                );
              })}
            </svg>
            <button className="kg-node kg-center" onClick={() => pick("")}>
              <Glyph kind={center.kind} />
              <span>
                <small>{center.kind} · 当前中心</small>
                <strong>{center.title}</strong>
              </span>
            </button>
            {visible.map(({ item: d, edge }, j) => (
              <button
                className="kg-node"
                aria-pressed={d.id === picked}
                key={d.id}
                style={{ left: j % 2 ? "85%" : "15%", top: position(j, visible.length) + "%" }}
                onClick={() => choose(d.id)}
              >
                <Glyph kind={d.kind} />
                <span>
                  <small>
                    {edge.name}
                    {edge.source === "推测" ? " · 推测" : ""}
                  </small>
                  <strong>{d.title}</strong>
                </span>
              </button>
            ))}
          </div>
          <div className="kg-legend">
            {neighbors.length} 条直接关系
            {neighbors.length > visible.length ? " · 图中展示前 12 条，全部关系见列表" : ""}
            {" · 实线为已记录关系，虚线为推测"}
          </div>
        </div>
        <section ref={detail} className="kg-side">
          <div className="library-row">
            <Glyph kind={item.kind} />
            <small>{item.kind}</small>
          </div>
          <h3>{item.title}</h3>
          <p>{item.info}</p>
          {selected && (
            <div className="kg-proof">
              <strong>
                {selected.edge.name} · {selected.edge.source}
              </strong>
              <p>{selected.edge.proof}</p>
            </div>
          )}
          <div className="library-row">
            <button className="library-cta" onClick={item.open}>
              {item.action}
              <ArrowUpRight size={14} />
            </button>
            {selected && (
              <button className="library-sub" onClick={() => move(item.id)}>
                以此为中心
              </button>
            )}
          </div>
          <h4>{center.title} · 相邻记录</h4>
          {neighbors.map(({ item: d, edge }) => (
            <button
              key={d.id}
              className="kg-edge"
              aria-pressed={picked === d.id}
              onClick={() => choose(d.id)}
            >
              {d.title}
              <small>{edge.source}</small>
            </button>
          ))}
          {!neighbors.length && <p>没有匹配的直接关系，可切换来源或搜索其他记录。</p>}
        </section>
      </div>
    </div>
  );
}
function position(i: number, n: number) {
  const count = Math.ceil((n - (i % 2)) / 2);
  return ((Math.floor(i / 2) + 0.5) * 100) / count;
}

type CapKind = "技能" | "MCP" | "A2A";
const CAP_ICONS: Record<CapKind, typeof BookOpen> = {
  技能: BookOpen,
  MCP: Plug,
  A2A: Workflow,
};
const CAP_HELP: Record<CapKind, string> = {
  技能: "教 Alex 按特定方法做事（SKILL.md）",
  MCP: "连接外部工具、服务与数据源",
  A2A: "把指定工作委托给其他 Agent（逐次确认）",
};

function CapIcon({ kind }: { kind: CapKind }) {
  const Glyph = CAP_ICONS[kind];
  return (
    <span className={"cap-icon cap-" + kind}>
      <Glyph size={19} />
    </span>
  );
}

function CapStatePill({ text }: { text: string }) {
  const tone =
    text === "可用"
      ? "ok"
      : text === "逐次确认" || text === "未启用" || text === "待配置"
        ? "warn"
        : "idle";
  return (
    <span className="cap-state" data-tone={tone}>
      {text}
    </span>
  );
}

function AddCapabilityModal({
  space,
  initialKind,
  servers,
  unavailableMCP,
  agentDir,
  onClose,
  onOpenDoc,
  onRefreshAll,
}: {
  space: string;
  initialKind: CapKind;
  servers: ExternalMCPServerDTO[];
  unavailableMCP: boolean;
  agentDir?: AgentDirectory;
  onClose: () => void;
  onOpenDoc: (path: string) => void;
  onRefreshAll: () => void;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const [kind, setKind] = useState<CapKind>(initialKind);
  const [step, setStep] = useState<"edit" | "review">("edit");
  const [skillTitle, setSkillTitle] = useState("");
  const [skillBody, setSkillBody] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  useEffect(() => {
    const dlg = ref.current;
    if (dlg && !dlg.open) dlg.showModal();
  }, []);

  async function saveSkill() {
    if (!skillTitle.trim() || !skillBody.trim() || busy) return;
    setBusy(true);
    setErr("");
    try {
      const saved = await api.writeBrainDoc({
        space_id: space,
        category: "skills",
        title: skillTitle.trim(),
        body: skillBody.trim(),
        visibility: "space",
      });
      onRefreshAll();
      onClose();
      onOpenDoc(saved.path);
    } catch (e) {
      setErr(e instanceof Error ? e.message : "保存技能失败");
    } finally {
      setBusy(false);
    }
  }

  return (
    <dialog
      ref={ref}
      aria-label="添加能力"
      className="lw-modal cap-add-dialog"
      onCancel={(e) => {
        if (busy) e.preventDefault();
        else onClose();
      }}
    >
      <div className="cap-dlg-hd">
        <h2>{step === "review" ? "确认影响" : "添加能力"}</h2>
        <button type="button" aria-label="关闭接入窗口" onClick={onClose}>
          <X size={16} />
        </button>
      </div>

      {step === "edit" && (
        <div className="cap-choices">
          {(["技能", "MCP", "A2A"] as const).map((k) => (
            <button
              key={k}
              type="button"
              aria-pressed={kind === k}
              onClick={() => {
                setKind(k);
                setErr("");
              }}
            >
              <strong>{k}</strong>
              <small>{CAP_HELP[k]}</small>
            </button>
          ))}
        </div>
      )}

      {kind === "技能" && step === "edit" && (
        <div className="cap-form">
          <label>
            技能名称
            <input
              value={skillTitle}
              placeholder="例如：代码评审清单"
              onChange={(e) => setSkillTitle(e.target.value)}
            />
          </label>
          <label>
            技能正文（Markdown）
            <textarea
              rows={6}
              value={skillBody}
              placeholder="描述触发条件、操作步骤与验收标准…"
              onChange={(e) => setSkillBody(e.target.value)}
            />
          </label>
          {err && <p role="alert" className="text-xs text-red">{err}</p>}
          <div className="cap-actions justify-end">
            <button type="button" className="lw-sub" onClick={onClose}>
              取消
            </button>
            <button
              type="button"
              className="lw-cta"
              disabled={!skillTitle.trim() || !skillBody.trim()}
              onClick={() => setStep("review")}
            >
              预览影响 <ChevronRight size={14} />
            </button>
          </div>
        </div>
      )}

      {kind === "技能" && step === "review" && (
        <div className="cap-form">
          <p>
            <strong>新增技能文档</strong> · {skillTitle.trim()}
          </p>
          <p className="text-xs text-ink-2">
            将保存到当前空间知识库（skills/）并自动提交 Git 历史。只影响后续匹配，不改动在途任务。
          </p>
          {err && <p role="alert" className="text-xs text-red">{err}</p>}
          <div className="cap-actions justify-end">
            <button type="button" className="lw-sub" disabled={busy} onClick={() => setStep("edit")}>
              上一步
            </button>
            <button type="button" className="lw-cta" disabled={busy} onClick={() => void saveSkill()}>
              {busy ? "保存中…" : "确认添加技能"}
            </button>
          </div>
        </div>
      )}

      {kind === "MCP" && (
        <div className="cap-form">
          <MCPConnect
            servers={servers}
            unavailable={unavailableMCP}
            refresh={() => {
              onRefreshAll();
            }}
          />
          <div className="cap-actions justify-end pt-2">
            <button type="button" className="lw-sub" onClick={onClose}>
              完成
            </button>
          </div>
        </div>
      )}

      {kind === "A2A" && (
        <div className="cap-form">
          <div className="cap-warning">
            无论是否启用，每次外部 A2A 委托前都须先确认接收方和外发内容。登记阶段不会发出任何委托。
          </div>
          <Agents
            space={space}
            query=""
            data={agentDir}
            refresh={async () => {
              onRefreshAll();
            }}
          />
          <div className="cap-actions justify-end pt-2">
            <button type="button" className="lw-sub" onClick={onClose}>
              完成
            </button>
          </div>
        </div>
      )}
    </dialog>
  );
}

function Connections({
  data,
  nodes,
  go,
  refreshCatalog,
  doc,
  space,
  select,
}: Props & { data: Catalog; refreshCatalog: () => void }) {
  const container = useRef<HTMLDivElement>(null);
  const [query, search] = useState("");
  const [kind, filter] = useState<"全部" | CapKind>("全部");
  const [device, chooseDevice] = useState("");
  const [originFilter, setOriginFilter] = useState("全部来源");
  const [selectedId, setSelectedId] = useState("");
  const [mobileDetail, setMobileDetail] = useState(false);
  const [addModalKind, setAddModalKind] = useState<CapKind | null>(null);
  const [access, setAccess] = useState<ToolDirectory>();
  const [directory, setDirectory] = useState<AgentDirectory>();
  const [unavailableA2A, setUnavailableA2A] = useState(false);

  const refreshAccess = useCallback(async () => {
    try {
      setAccess(await api.toolPolicies(space));
    } catch {
      setAccess(undefined);
    }
  }, [space]);

  const refreshAgents = useCallback(async () => {
    try {
      setDirectory(await api.agents(space));
      setUnavailableA2A(false);
    } catch {
      setUnavailableA2A(true);
    }
  }, [space]);

  useEffect(() => {
    void refreshAccess();
    void refreshAgents();
  }, [refreshAccess, refreshAgents]);

  const refreshAll = useCallback(() => {
    refreshCatalog();
    void refreshAccess();
    void refreshAgents();
  }, [refreshCatalog, refreshAccess, refreshAgents]);

  const activeNodes = nodes.filter((n) => !n.revoked);

  const policyFor = (key?: string) => (key ? access?.policies.find((item) => item.key === key) : undefined);

  const effectiveNodeIds = (key?: string) => {
    if (!key) return [];
    const p = policyFor(key);
    return activeNodes
      .filter((n) => (!p ? key.startsWith("skill:") : p.enabled && (!p.nodes.length || p.nodes.includes(n.id))))
      .map((n) => n.id);
  };

  type CapEntry = {
    id: string;
    identity?: string;
    kind: CapKind;
    name: string;
    origin: string;
    stateText: string;
    enabled: boolean;
    description: string;
    tools: string[];
    devices: string[];
    docPath?: string;
    historyKey?: string;
  };

  const entries: CapEntry[] = [];
  for (const d of data.docs.filter((item) => /^skills$/i.test(item.category))) {
    const idKey = "skill:" + d.path;
    const pol = policyFor(idKey);
    const enabled = pol ? pol.enabled : true;
    entries.push({
      id: idKey,
      identity: idKey,
      kind: "技能",
      name: d.title || d.path,
      origin: "空间共享技能",
      stateText: enabled ? "可用" : "已停用",
      enabled,
      description: d.snippet || "已保存技能文档（SKILL.md），按任务相关性注入上下文。",
      tools: [d.path],
      devices: effectiveNodeIds(idKey),
      docPath: d.path,
      historyKey: idKey,
    });
  }
  for (const srv of data.servers) {
    const pol = policyFor(srv.policy_key);
    const enabled = Boolean(pol?.enabled);
    entries.push({
      id: "mcp:" + srv.policy_key,
      identity: srv.policy_key,
      kind: "MCP",
      name: srv.name,
      origin: srv.command ? "Hub 本地接入" : "Hub 远端接入",
      stateText: enabled ? "可用" : pol?.version ? "已停用" : "未启用",
      enabled,
      description: [
        srv.command ? `命令：${srv.command}` : srv.url ? `地址：${srv.url}` : "外部 MCP 服务",
        srv.external_safe ? "允许外部安全场景" : "仅限内部私有空间",
      ].join(" · "),
      tools: srv.tools ?? [],
      devices: effectiveNodeIds(srv.policy_key),
      historyKey: "mcp:" + srv.name,
    });
  }
  for (const agent of directory?.agents ?? []) {
    if (agent.retired) continue;
    entries.push({
      id: "a2a:" + agent.id,
      kind: "A2A",
      name: agent.name,
      origin: "外部 Agent 委托",
      stateText: agent.enabled ? "逐次确认" : "已停用",
      enabled: agent.enabled,
      description: agent.endpoint,
      tools: agent.skills ?? [],
      devices: [],
    });
  }

  const origins = ["全部来源", ...new Set(entries.map((e) => e.origin))];
  const matchesBase = (r: CapEntry) =>
    (!device || r.devices.includes(device)) &&
    (originFilter === "全部来源" || r.origin === originFilter) &&
    [r.name, r.origin, r.kind, r.description, ...r.tools]
      .join(" ")
      .toLowerCase()
      .includes(query.trim().toLowerCase());

  const filtered = entries.filter(matchesBase);
  const list = filtered.filter((r) => kind === "全部" || r.kind === kind);
  const current = list.find((r) => r.id === selectedId) ?? list[0];
  const enabledCount = entries.filter((e) => e.enabled).length;
  const pendingCount = entries.filter((e) => e.stateText === "未启用" || e.stateText === "逐次确认").length;

  const configureModels = () => {
    const url = new URL(window.location.href);
    url.searchParams.set("tab", "capabilities");
    window.history.replaceState(null, "", url);
    go("settings");
  };

  const clearFilters = () => {
    filter("全部");
    chooseDevice("");
    setOriginFilter("全部来源");
    search("");
    setMobileDetail(false);
  };

  const receipts =
    current?.historyKey && access
      ? access.receipts.filter((r) => r.key === current.historyKey)
      : [];

  return (
    <div ref={container} className="cap-page">
      <div className="cap-wrap">
        <div className="library-between cap-hd">
          <div>
            <h1>能力接入</h1>
            <p>
              当前空间 · {entries.length} 项能力，{enabledCount} 项已启用，{pendingCount} 项待配置或逐次确认
            </p>
          </div>
          <div className="cap-actions">
            <button type="button" className="lw-sub" onClick={configureModels}>
              模型与派工规则 <ArrowUpRight size={14} />
            </button>
            <button
              type="button"
              className="lw-cta"
              onClick={() => setAddModalKind(kind === "全部" ? "MCP" : kind)}
            >
              <Plus size={15} />
              添加能力
            </button>
          </div>
        </div>

        <div className="cap-grid" data-detail={mobileDetail && Boolean(current)}>
          <section className="cap-left">
            <div className="cap-tabs">
              {(["全部", "技能", "MCP", "A2A"] as const).map((k) => (
                <button
                  key={k}
                  type="button"
                  aria-pressed={kind === k}
                  onClick={() => {
                    filter(k);
                    setMobileDetail(false);
                  }}
                >
                  {k}{" "}
                  <small>{filtered.filter((r) => k === "全部" || r.kind === k).length}</small>
                </button>
              ))}
            </div>

            <div className="cap-find">
              <label>
                <Search size={14} />
                <input
                  type="search"
                  aria-label="搜索能力"
                  placeholder="搜索能力、工具或来源"
                  value={query}
                  onChange={(e) => search(e.target.value)}
                />
              </label>
              <select
                aria-label="按来源过滤"
                value={originFilter}
                onChange={(e) => setOriginFilter(e.target.value)}
              >
                {origins.map((o) => (
                  <option key={o} value={o}>
                    {o}
                  </option>
                ))}
              </select>
              <select
                aria-label="按设备过滤"
                value={device}
                onChange={(e) => chooseDevice(e.target.value)}
              >
                <option value="">全部设备</option>
                {activeNodes.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name}
                  </option>
                ))}
              </select>
            </div>

            <div className="cap-list-panel">
              {list.map((r) => (
                <button
                  key={r.id}
                  type="button"
                  className="cap-option"
                  aria-current={current?.id === r.id ? "true" : undefined}
                  onClick={() => {
                    setSelectedId(r.id);
                    setMobileDetail(true);
                  }}
                >
                  <CapIcon kind={r.kind} />
                  <span className="cap-copy">
                    <strong>{r.name}</strong>
                    <small>
                      {r.kind} · {r.origin}
                      {r.devices.length > 0 ? ` · ${r.devices.length} 台设备` : ""}
                    </small>
                  </span>
                  <CapStatePill text={r.stateText} />
                  <ChevronRight size={15} className="shrink-0 text-ink-3" />
                </button>
              ))}
              {!list.length && (
                <div className="cap-empty">
                  没有匹配的能力。
                  <button type="button" className="lw-link" onClick={clearFilters}>
                    清空筛选
                  </button>
                </div>
              )}
            </div>

            <details className="cap-explain">
              <summary>技能、MCP 与 A2A 的权限边界说明</summary>
              <p>
                空间共享技能按任务选用；Hub 接入的 MCP 工具受空间与只读边界双重约束；A2A 外部委托每次发包前均需人工确认。
              </p>
            </details>
          </section>

          <section className="cap-detail" aria-label="能力详情">
            {current ? (
              <>
                <button
                  type="button"
                  className="cap-back"
                  onClick={() => setMobileDetail(false)}
                >
                  <ArrowLeft size={14} /> 返回列表
                </button>
                <div className="cap-title">
                  <CapIcon kind={current.kind} />
                  <div className="min-w-0 flex-1">
                    <strong>{current.name}</strong>
                    <small>
                      {current.kind} · {current.origin}
                    </small>
                  </div>
                  <CapStatePill text={current.stateText} />
                </div>

                <p>{current.description}</p>

                {current.tools.length > 0 && (
                  <div className="cap-section">
                    <h3>
                      <Server size={15} />
                      {current.kind === "技能"
                        ? "技能文件"
                        : current.kind === "MCP"
                          ? `可用工具 (${current.tools.length})`
                          : `声明技能 (${current.tools.length})`}
                    </h3>
                    <div className="cap-tools">
                      {current.tools.map((t) => (
                        <span key={t} className="cap-tool-chip">
                          {t}
                        </span>
                      ))}
                    </div>
                  </div>
                )}

                {current.kind !== "A2A" && activeNodes.length > 0 && (
                  <div className="cap-section">
                    <h3>
                      <Monitor size={15} />
                      按设备可用矩阵
                    </h3>
                    <div className="cap-matrix">
                      {activeNodes.map((n) => {
                        const allowed = current.devices.includes(n.id);
                        return (
                          <div key={n.id} className="cap-machine">
                            <span className="truncate font-medium text-ink">{n.name}</span>
                            <small className="ml-auto">
                              {n.state === "online" ? "在线" : "离线"}
                            </small>
                            <CapStatePill text={allowed ? "可用" : "未启用"} />
                          </div>
                        );
                      })}
                    </div>
                  </div>
                )}

                {current.identity && (
                  <div className="cap-section">
                    <ToolAccess
                      key={current.identity}
                      access={access}
                      identity={current.identity}
                      title={current.name}
                      space={space}
                      nodes={nodes}
                      refresh={refreshAccess}
                      select={select}
                    />
                  </div>
                )}

                {current.docPath && (
                  <div className="cap-actions pt-2">
                    <button
                      type="button"
                      className="lw-sub"
                      onClick={() => doc(current.docPath!)}
                    >
                      打开技能原文 <ArrowUpRight size={14} />
                    </button>
                  </div>
                )}

                {current.kind === "A2A" && (
                  <div className="cap-section">
                    {unavailableA2A && <p role="alert">无法获取外部委托记录，请重新加载。</p>}
                    <Agents
                      space={space}
                      query={current.name}
                      data={directory}
                      refresh={refreshAgents}
                    />
                  </div>
                )}

                {receipts.length > 0 && (
                  <div className="cap-section">
                    <h3>
                      <History size={15} />
                      最近调用回执 ({receipts.length})
                    </h3>
                    <div>
                      {receipts.slice(0, 8).map((r) => (
                        <div key={r.run + r.at} className="cap-receipt">
                          <div className="min-w-0 flex-1">
                            <div className="truncate text-xs font-medium text-ink">
                              {r.action} · {r.ok ? "成功" : "失败"}
                            </div>
                            <small>
                              {new Date(r.at).toLocaleString("zh-CN")} ·{" "}
                              {activeNodes.find((n) => n.id === r.node)?.name || r.node}
                            </small>
                          </div>
                          {r.thread && (
                            <button
                              type="button"
                              className="lw-link shrink-0"
                              onClick={() => select(r.thread)}
                            >
                              回到会话 <ArrowUpRight size={13} />
                            </button>
                          )}
                        </div>
                      ))}
                    </div>
                  </div>
                )}
              </>
            ) : (
              <div className="cap-empty">
                <p>从左侧选择一项能力查看设备可用矩阵、工具列表与调用回执。</p>
                <button
                  type="button"
                  className="lw-cta mt-2"
                  onClick={() => setAddModalKind("MCP")}
                >
                  <Plus size={14} /> 添加第一项能力
                </button>
              </div>
            )}
          </section>
        </div>
      </div>

      {addModalKind && (
        <AddCapabilityModal
          space={space}
          initialKind={addModalKind}
          servers={data.servers}
          unavailableMCP={data.errors.includes("MCP")}
          agentDir={directory}
          onClose={() => setAddModalKind(null)}
          onOpenDoc={doc}
          onRefreshAll={refreshAll}
        />
      )}
    </div>
  );
}
