import { MCPConnect } from "./MCPConnect";
import { ToolAccess, NewSkill } from "./ToolAccess";
import type { ToolDirectory } from "../api/client";
import { Agents } from "./Agents";
import type { AgentDirectory } from "../api/client";
import { useCallback } from "react";
import { useRef, useState, useEffect } from "react";
import {
  ArrowUpRight,
  ChevronLeft,
  BookOpen,
  Orbit,
  Search,
  Target,
  MessagesSquare,
  Network,
  History,
  ListChecks,
  RotateCcw,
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
    (t) => t.space_id === props.space && !t.source_channel.startsWith("system:"),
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
  function mcp() {
    filter("MCP");
    choose("");
    search("");
    more(24);
    container.current?.scrollTo({ top: 0 });
  }
  const [query, search] = useState(""),
    [kind, filter] = useState("全部"),
    [device, choose] = useState("");
  const [access, setAccess] = useState<ToolDirectory>();
  const refreshAccess = useCallback(async () => {
    try {
      setAccess(await api.toolPolicies(space));
    } catch {
      setAccess(undefined);
    }
  }, [space]);
  useEffect(() => {
    void refreshAccess();
  }, [refreshAccess]);
  const effectiveNodes = (key: string) => {
    const p = access?.policies.find((item) => item.key === key);
    return access
      ? nodes
          .filter(
            (n) =>
              !n.revoked &&
              (!p ? key.startsWith("skill:") : p.enabled && (!p.nodes.length || p.nodes.includes(n.id))),
          )
          .map((n) => n.id)
      : [];
  };
  type Cap = {
    identity?: string;
    type: string;
    name: string;
    provider: string;
    detail: string;
    devices: string[];
    action: string;
    open: () => void;
  };
  const [directory, setDirectory] = useState<AgentDirectory>();
  const [unavailable, missing] = useState(false);
  const refresh = useCallback(async () => {
    try {
      setDirectory(await api.agents(space));
      missing(false);
    } catch {
      missing(true);
    }
  }, [space]);
  useEffect(() => {
    void refresh();
  }, [refresh]);
  const records: Cap[] = [];
  for (const agent of directory?.agents || []) {
    if (agent.retired) continue;
    records.push({
      type: "A2A",
      name: agent.name,
      provider: agent.endpoint,
      detail: (agent.enabled ? "逐次确认" : "已停用") + " · " + agent.skills.join("、"),
      devices: [],
      action: "管理委托",
      open: () => {
        filter("A2A");
        choose("");
        search(agent.name);
      },
    });
  }
  const configure = () => {
    const url = new URL(window.location.href);
    url.searchParams.set("tab", "capabilities");
    window.history.replaceState(null, "", url);
    go("settings");
  };
  for (const n of nodes) {
    if (n.revoked) continue;
    for (const descriptor of n.harness_descriptors ?? []) {
      const names = new Set(
        [descriptor.default_model, ...(descriptor.available_models || [])].filter((m): m is string => !!m),
      );
      for (const model of names)
        records.push({
          type: "模型",
          name: model,
          provider: n.name + " · " + descriptor.id,
          detail: [
            n.state === "online" ? "在线" : "离线",
            model === descriptor.default_model ? "默认模型" : "",
            descriptor.models_probed ? "来自设备探测" : "来自设备配置",
            descriptor.supported_efforts?.join(" / "),
          ]
            .filter(Boolean)
            .join(" · "),
          devices: [n.id],
          action: "查看设备",
          open: () => go("nodes"),
        });
    }
    for (const harness of n.harness_instances || [])
      records.push({
        type: "执行器",
        name: harness,
        provider: n.name,
        detail: n.state === "online" ? "节点在线 · 已报告此执行器" : "最近一次节点报告 · 当前未在线",
        devices: [n.id],
        action: "查看节点",
        open: () => go("nodes"),
      });
  }
  for (const cap of data.caps) {
    const ids = cap.allowed_node_ids || [];
    const devices = nodes.filter(
      (n) =>
        !n.revoked &&
        (!ids.length || ids.includes(n.id)) &&
        n.harness_instances?.includes(cap.harness_instance_id),
    );
    records.push({
      type: "派工规则",
      name: cap.name,
      provider: cap.harness_instance_id + " · " + (cap.model || "默认模型"),
      detail: [
        cap.enabled ? "已启用" : "已停用",
        cap.when_to_use,
        devices.length ? "匹配设备 · " + devices.map((n) => n.name).join("、") : "暂无匹配设备",
      ]
        .filter(Boolean)
        .join(" · "),
      devices: devices.map((n) => n.id),
      action: "管理派工规则",
      open: configure,
    });
  }
  for (const d of data.docs.filter((d) => /^skills$/i.test(d.category)))
    records.push({
      type: "技能",
      name: d.title,
      provider: "知识库 · " + d.path,
      detail: "已保存技能文档，执行器是否加载需以本轮记录为准。",
      identity: "skill:" + d.path,
      devices: effectiveNodes("skill:" + d.path),
      action: "查看技能",
      open: () => doc(d.path),
    });
  for (const server of data.servers)
    records.push({
      type: "MCP",
      name: server.name,
      provider: "Hub · " + (server.command ? "本地服务 · " + server.command : "远端服务 · " + server.url),
      detail: [
        server.external_safe ? "允许外部安全场景" : "仅限内部",
        server.tools?.length ? server.tools.join("、") : "暂无工具清单",
      ].join(" · "),
      identity: server.policy_key,
      devices: effectiveNodes(server.policy_key),
      action: "查看接入",
      open: () => {
        mcp();
        search(server.name);
      },
    });
  const [limit, more] = useState(24);
  const grouped = new Map<string, Cap>();
  const options: Cap[] = [];
  for (const row of records) {
    if (device && !row.devices.includes(device)) continue;
    if (row.type !== "模型") {
      options.push(row);
      continue;
    }
    const k = row.name;
    const old = grouped.get(k);
    if (old) {
      old.provider += "、" + row.provider;
      old.devices = [...new Set([...old.devices, ...row.devices])];
      old.detail += "\n" + row.provider + " · " + row.detail;
    } else grouped.set(k, { ...row, detail: row.provider + " · " + row.detail });
  }
  options.push(...grouped.values());
  const list = options.filter(
    (c) =>
      (kind === "全部" || c.type === kind) &&
      (!device || c.devices.includes(device)) &&
      [c.name, c.provider, c.detail, c.type].join(" ").toLowerCase().includes(query.trim().toLowerCase()),
  );
  return (
    <div ref={container} className="kg-page">
      <header className="library-between">
        <div>
          <h2>
            <Network />
            能力接入
          </h2>
          <small>查看设备提供的执行器、派工规则和 Hub 接入。已配置的能力不代表本次执行调用过。</small>
        </div>
        <div className="library-row">
          <NewSkill space={space} open={doc} />
          <button className="library-sub" onClick={configure}>
            模型与派工规则
          </button>
          <button className="library-cta" onClick={mcp}>
            接入 MCP
          </button>
        </div>
      </header>
      <div className="library-row">
        {["全部", "执行器", "模型", "派工规则", "技能", "MCP", "A2A"].map((k) => (
          <button
            className="library-sub"
            aria-pressed={k === kind}
            key={k}
            onClick={() => {
              filter(k);
              more(24);
              choose("");
            }}
          >
            {k} {k === "全部" ? options.length : options.filter((x) => x.type === k).length}
          </button>
        ))}
      </div>
      <div className="library-row my-4">
        <input
          type="search"
          aria-label="搜索能力"
          placeholder="名称、提供方或工具"
          value={query}
          onChange={(e) => {
            search(e.target.value);
            more(24);
          }}
        />
        {kind !== "A2A" && (
          <select
            value={device}
            aria-label="按设备筛选"
            onChange={(e) => {
              choose(e.target.value);
              more(24);
            }}
          >
            <option value="">全部设备与 Hub</option>
            {nodes
              .filter((n) => !n.revoked)
              .map((n) => (
                <option key={n.id} value={n.id}>
                  {n.name}
                </option>
              ))}
          </select>
        )}
      </div>
      {kind === "MCP" && (
        <MCPConnect
          servers={data.servers}
          unavailable={data.errors.includes("MCP")}
          refresh={() => {
            search("");
            choose("");
            refreshCatalog();
            void refreshAccess();
          }}
        />
      )}
      {kind === "A2A" ? (
        <>
          {unavailable && <p role="alert">无法获取外部委托记录，请重新加载。</p>}
          <Agents data={directory} refresh={refresh} space={space} query={query} />
        </>
      ) : (
        <div className="cap-list">
          {list.slice(0, limit).map((item, i) => (
            <article className="cap-card" key={[item.type, item.provider, item.name, i].join(":")}>
              <small>
                {item.type} · {item.provider}
              </small>
              <strong>{item.name}</strong>
              {item.type === "模型" ? (
                <details>
                  <summary>查看设备配置 · {item.devices.length} 台</summary>
                  <p style={{ whiteSpace: "pre-line" }}>{item.detail}</p>
                </details>
              ) : (
                <p>{item.detail}</p>
              )}
              {item.identity && (
                <ToolAccess
                  key={item.identity}
                  access={access}
                  identity={item.identity}
                  title={item.name}
                  space={space}
                  nodes={nodes}
                  refresh={refreshAccess}
                  select={select}
                />
              )}
              <button className="library-sub" onClick={item.open}>
                {item.action}
                <ArrowUpRight size={14} />
              </button>
            </article>
          ))}
          {list.length > limit && (
            <button className="library-sub" onClick={() => more(limit + 24)}>
              显示更多 · 还有 {list.length - limit} 条
            </button>
          )}
          {!list.length && (
            <p>
              {query || device
                ? "没有匹配的能力。"
                : kind === "技能"
                  ? "当前空间还没有技能文档。"
                  : "当前没有此类接入。"}
            </p>
          )}
        </div>
      )}
    </div>
  );
}
