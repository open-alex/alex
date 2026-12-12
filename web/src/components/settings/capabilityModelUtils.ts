import type {
  CapabilityCandidateDTO,
  CapabilityProfileDTO,
  HarnessDescriptorDTO,
  ModelCatalogResponse,
  ModelIntelDTO,
  NodeDTO,
} from "../../api/client";

export type DispatchTemplateId = "general" | "engineering" | "research" | "minimal";
export type CapabilityTierId = "frontier" | "workhorse" | "review" | "fast_worker";

export const HARNESS_LABELS: Record<string, string> = {
  "claude-code": "Claude Code",
  codex: "Codex",
  agy: "Antigravity (AGY)",
  acp: "ACP",
  mock: "Mock",
};

export function harnessLabel(id: string): string {
  return HARNESS_LABELS[id] || id;
}

export const EFFORT_OPTIONS: { id: string; label: string }[] = [
  { id: "", label: "默认" },
  { id: "low", label: "低" },
  { id: "medium", label: "中" },
  { id: "high", label: "高" },
  { id: "xhigh", label: "极深" },
];

export function effortLabel(id?: string): string {
  const clean = (id || "").trim().toLowerCase();
  return EFFORT_OPTIONS.find((e) => e.id === clean)?.label || clean || "默认";
}

export const TIER_OPTIONS: { id: CapabilityTierId; label: string; desc: string }[] = [
  {
    id: "frontier",
    label: "顶级推理 (SOTA)",
    desc: "优先匹配最新前沿旗舰模型，适合复杂决策与顶层规划",
  },
  {
    id: "workhorse",
    label: "日常主力",
    desc: "综合质量与速度均衡，适合大多数日常核心任务",
  },
  {
    id: "review",
    label: "独立把关 / 审校",
    desc: "跨模型独立复核，避免同源盲区",
  },
  {
    id: "fast_worker",
    label: "低成本批量执行",
    desc: "按明确指令高效落地，也兼作后台轻量画像兜底",
  },
];

export function tierLabel(id?: string): string {
  return TIER_OPTIONS.find((t) => t.id === (id || "").trim().toLowerCase())?.label || "自定义";
}

export const TEMPLATE_OPTIONS: { id: DispatchTemplateId; label: string; desc: string }[] = [
  {
    id: "general",
    label: "通用个人助理（3 个分工）",
    desc: "不限定行业：日常主力 + 深度思考与规划 + 轻量快速处理",
  },
  {
    id: "engineering",
    label: "软件研发四层混合（5 个分工）",
    desc: "架构规划 → 日常编码与细化 → 知识文档 → 评审验收 → 低成本实现",
  },
  {
    id: "research",
    label: "研究与内容创作（4 个分工）",
    desc: "深度调研立项 → 长文写作润色 → 事实核查审校 → 资料抓取摘要",
  },
  {
    id: "minimal",
    label: "极简自定义（1 个默认分工）",
    desc: "仅保留默认兜底分工，按需点击「+ 新建分工」自由规划",
  },
];

export function isOnlineNode(n: NodeDTO): boolean {
  return n.state === "online";
}

export function nodeDescriptor(node: NodeDTO, harnessId: string): HarnessDescriptorDTO | undefined {
  return (node.harness_descriptors || []).find((d) => d.id === harnessId);
}

export function nodeCompat(
  node: NodeDTO,
  harnessId: string,
  model?: string,
): { ok: boolean; reason: string } {
  const cleanH = harnessId.trim();
  const cleanM = (model || "").trim();
  const hasInst =
    (node.harness_instances || []).includes(cleanH) || Boolean(nodeDescriptor(node, cleanH));
  if (!hasInst) {
    return { ok: false, reason: `未安装 ${harnessLabel(cleanH)}` };
  }
  const desc = nodeDescriptor(node, cleanH);
  if (!cleanM) {
    return {
      ok: true,
      reason: desc?.default_model ? `已探测 · 本机默认 ${desc.default_model}` : "使用本机默认模型",
    };
  }
  const avail = desc?.available_models || [];
  if (avail.length === 0) {
    return { ok: false, reason: "节点尚未探测到可用模型清单（Fail-Closed）" };
  }
  if (avail.includes(cleanM)) {
    return {
      ok: true,
      reason: desc?.default_model === cleanM ? "已探测 · 本机默认" : "已探测支持",
    };
  }
  return { ok: false, reason: `不含 ${cleanM}` };
}

export function candidateActiveNodes(cand: CapabilityCandidateDTO, nodes: NodeDTO[]): NodeDTO[] {
  const online = nodes.filter(isOnlineNode);
  const compat = online.filter((n) => nodeCompat(n, cand.harness_instance_id, cand.model).ok);
  const allowed = cand.allowed_node_ids || [];
  if (allowed.length === 0) {
    return compat;
  }
  const out: NodeDTO[] = [];
  for (const nid of allowed) {
    const hit = compat.find((n) => n.id === nid);
    if (hit) out.push(hit);
  }
  return out;
}

export function effectiveCandidatesOfRole(
  role: Pick<
    CapabilityProfileDTO,
    "id" | "candidates" | "harness_instance_id" | "model" | "reasoning_effort" | "allowed_node_ids" | "follow_capability_id"
  >,
  allRoles: CapabilityProfileDTO[],
): CapabilityCandidateDTO[] {
  const byId = new Map(allRoles.map((r) => [r.id, r]));
  let cur = role;
  const visited = new Set<string>([role.id]);
  while (cur.follow_capability_id) {
    const fid = cur.follow_capability_id.trim();
    if (!fid || visited.has(fid)) break;
    const next = byId.get(fid);
    if (!next) break;
    visited.add(fid);
    cur = next;
  }
  if (cur.candidates && cur.candidates.length > 0) {
    return cur.candidates;
  }
  if (cur.harness_instance_id) {
    return [
      {
        harness_instance_id: cur.harness_instance_id,
        model: cur.model,
        reasoning_effort: cur.reasoning_effort,
        allowed_node_ids: cur.allowed_node_ids || [],
      },
    ];
  }
  return [];
}

export interface RoleCoverageSummary {
  covered: NodeDTO[];
  missing: NodeDTO[];
  byNodeId: Map<string, { candidate: CapabilityCandidateDTO; index: number }>;
  total: number;
}

export function computeRoleCoverage(
  candidates: CapabilityCandidateDTO[],
  nodes: NodeDTO[],
): RoleCoverageSummary {
  const online = nodes.filter(isOnlineNode);
  const byNodeId = new Map<string, { candidate: CapabilityCandidateDTO; index: number }>();
  for (const n of online) {
    for (let i = 0; i < candidates.length; i++) {
      const active = candidateActiveNodes(candidates[i], online);
      if (active.some((x) => x.id === n.id)) {
        byNodeId.set(n.id, { candidate: candidates[i], index: i });
        break;
      }
    }
  }
  return {
    covered: online.filter((n) => byNodeId.has(n.id)),
    missing: online.filter((n) => !byNodeId.has(n.id)),
    byNodeId,
    total: online.length,
  };
}

export interface DiscoveredModelOption {
  model: string;
  nodeIds: string[];
  intel?: ModelIntelDTO;
  runs30d: number;
  successRate?: number;
}

export function discoverHarnesses(nodes: NodeDTO[]): { id: string; label: string; onlineCount: number }[] {
  const counts = new Map<string, number>();
  for (const n of nodes) {
    if (!isOnlineNode(n)) continue;
    const seen = new Set<string>();
    for (const h of n.harness_instances || []) {
      if (h && h !== "mock") seen.add(h);
    }
    for (const d of n.harness_descriptors || []) {
      if (d.id && d.id !== "mock") seen.add(d.id);
    }
    for (const h of seen) {
      counts.set(h, (counts.get(h) || 0) + 1);
    }
  }
  for (const base of ["codex", "claude-code", "agy"]) {
    if (!counts.has(base)) counts.set(base, 0);
  }
  return Array.from(counts.entries())
    .map(([id, onlineCount]) => ({ id, label: harnessLabel(id), onlineCount }))
    .sort((a, b) => b.onlineCount - a.onlineCount || a.label.localeCompare(b.label));
}

export function discoverHarnessModels(
  nodes: NodeDTO[],
  harnessId: string,
  catalog: ModelCatalogResponse | null,
): DiscoveredModelOption[] {
  const byModel = new Map<string, Set<string>>();
  for (const n of nodes) {
    if (!isOnlineNode(n)) continue;
    const desc = nodeDescriptor(n, harnessId);
    if (!desc) continue;
    const all = [
      ...(desc.default_model ? [desc.default_model] : []),
      ...(desc.available_models || []),
    ];
    for (const raw of all) {
      const m = raw.trim();
      if (!m) continue;
      if (!byModel.has(m)) byModel.set(m, new Set());
      byModel.get(m)!.add(n.id);
    }
  }
  const out: DiscoveredModelOption[] = [];
  for (const [model, nodeSet] of byModel.entries()) {
    const intel = catalog?.models?.[model];
    let runs30d = 0;
    let succeeded30d = 0;
    if (catalog?.local_stats) {
      for (const st of Object.values(catalog.local_stats)) {
        if (st.harness_instance_id === harnessId && st.model === model) {
          runs30d += st.runs_30d;
          succeeded30d += st.succeeded_30d;
        }
      }
    }
    out.push({
      model,
      nodeIds: Array.from(nodeSet).sort(),
      intel,
      runs30d,
      successRate: runs30d > 0 ? succeeded30d / runs30d : undefined,
    });
  }
  out.sort((a, b) => {
    const aKnown = a.intel?.found_in_catalog ? 1 : 0;
    const bKnown = b.intel?.found_in_catalog ? 1 : 0;
    if (aKnown !== bKnown) return bKnown - aKnown;
    if (a.nodeIds.length !== b.nodeIds.length) return b.nodeIds.length - a.nodeIds.length;
    if (a.runs30d !== b.runs30d) return b.runs30d - a.runs30d;
    return a.model.localeCompare(b.model);
  });
  return out;
}

export function slugifyRoleId(name: string, existingIds: Set<string>): string {
  const ascii = name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 32);
  const base = ascii ? `role-${ascii}` : `role-${Date.now().toString(36).slice(-5)}`;
  if (!existingIds.has(base)) return base;
  for (let i = 2; i <= 50; i++) {
    const cand = `${base}-${i}`;
    if (!existingIds.has(cand)) return cand;
  }
  return `role-${Date.now().toString(36)}`;
}
