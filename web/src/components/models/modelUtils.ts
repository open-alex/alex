import type { HarnessCatalog, HarnessHealth, ModelCandidate, ModelTier, NodeHarness, NodeInfo } from "@/api/client";

export const EFFORT_LABELS: Record<string, string> = {
  none: "无 (none)",
  low: "低 (low)",
  medium: "中 (medium)",
  high: "高 (high)",
  xhigh: "极高 (xhigh)",
  max: "最高 (max)",
  ultra: "超高 (ultra)",
  persistent: "持久 (persistent)",
};

export function effortLabel(effort?: string): string {
  if (!effort) return "默认";
  return EFFORT_LABELS[effort] ?? effort;
}

export function effortShort(effort?: string): string {
  if (!effort) return "默认";
  const map: Record<string, string> = {
    none: "无",
    low: "低",
    medium: "中",
    high: "高",
    xhigh: "极高",
    max: "最高",
    ultra: "超高",
    persistent: "持久",
  };
  return map[effort] ?? effort;
}

export function harnessDisplayName(h?: string): string {
  switch (h) {
    case "codex":
      return "Codex";
    case "cc":
    case "claude":
      return "Claude Code";
    case "agy":
    case "antigravity":
      return "Antigravity";
    case "pi":
      return "Pi";
    case "fake":
      return "Fake";
    default:
      return h || "自动";
  }
}

export function harnessDotColor(h?: string): string {
  if (h === "codex") return "var(--brand-codex)";
  if (h === "cc") return "var(--brand-claude)";
  if (h === "agy") return "var(--brand-agy)";
  return "var(--working)";
}

export function formatTokens(n: number): string {
  if (!n) return "0";
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
  return String(n);
}

export function formatRelativeTime(iso?: string): string {
  if (!iso) return "—";
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return "—";
  const diffSec = Math.max(0, Math.round((Date.now() - ts) / 1000));
  if (diffSec < 10) return "刚刚";
  if (diffSec < 60) return `${diffSec}s 前`;
  const diffMin = Math.round(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m 前`;
  const diffHr = Math.round(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h 前`;
  return `${Math.round(diffHr / 24)}d 前`;
}

/** Names the day and clock time in the offset the Hub sent, which may differ from the browser's zone. */
export function formatRunTime(iso: string, now: number): string {
  const clock = new Date(iso.slice(0, 19) + "Z");
  const today = new Date(now + clock.getTime() - Date.parse(iso));
  const days = Math.floor(clock.getTime() / 864e5) - Math.floor(today.getTime() / 864e5);
  const day = ["今天", "明天", "后天"][days] ?? clock.toLocaleDateString("zh-CN", {
    timeZone: "UTC",
    year: clock.getUTCFullYear() === today.getUTCFullYear() ? undefined : "numeric",
    month: "long",
    day: "numeric",
    weekday: "short",
  });
  const zone = iso.endsWith("+08:00") ? "北京时间" : iso.endsWith("Z") ? "UTC" : `UTC${iso.slice(-6)}`;
  return `${day} ${iso.slice(11, 16)}（${zone}）`;
}

export function healthBadgeMeta(
  health?: HarnessHealth | null,
  nodeOnline = true,
  harnessStatus?: string,
): {
  label: string;
  tone: "success" | "warning" | "danger" | "neutral";
} {
  if (!nodeOnline) return { label: "离线", tone: "neutral" };
  const status = (harnessStatus ?? "").toLowerCase();
  const st = (health?.state ?? "healthy").toLowerCase();
  if (st === "needs_auth" || status === "needs_auth") return { label: "待认证", tone: "warning" };
  if (st === "degraded" || status === "degraded") return { label: "降级", tone: "warning" };
  if (st === "unavailable" || status === "unavailable" || status === "missing") return { label: "不可用", tone: "danger" };
  if (st === "half_open") return { label: "探测恢复中", tone: "warning" };
  if (st === "rate_limited") return { label: "限流冷却", tone: "warning" };
  if (st === "healthy") return { label: "就绪", tone: "success" };
  return { label: "不可用", tone: "danger" };
}

/** 干活途中碰到要批准的步骤却没法来问你的执行器，说明原因；能问的返回空。asks 只有新版设备的 Claude 会报。 */
export function cannotAsk(h: NodeHarness): string {
  if (h.Harness === "agy") return "不能中途问你，碰到要批准的步骤按它自己的规则处理。";
  if (h.Harness !== "cc" || h.Capabilities?.asks) return "";
  return h.Capabilities?.asks === false
    ? "这台设备限定了目录，它在这里不能运行命令，也不能中途问你。"
    : "这台设备的 Alex 版本较旧，它在这里不能中途问你，要批准的步骤会跳过。";
}

export function pickDefaultHarness(hs: NodeHarness[]): NodeHarness | undefined {
  for (const want of ["codex", "cc", "agy", "fake"]) {
    const m = hs.find((h) => h.Harness === want && (!h.Status || h.Status === "ready"));
    if (m) return m;
  }
  return hs.find((h) => !h.Status || h.Status === "ready") ?? hs[0];
}

export function resolveCatalog(nodes: NodeInfo[], nodeRef: string, harness: string): HarnessCatalog | undefined {
  const online = nodes.filter((n) => n.Status === "online");
  const pool = online.length > 0 ? online : nodes;
  if (nodeRef) {
    const n = nodes.find((x) => x.Name === nodeRef || x.ID === nodeRef);
    if (n) {
      const hs = n.Harnesses ?? [];
      const h = harness ? hs.find((x) => x.Harness === harness) : pickDefaultHarness(hs);
      return h?.Capabilities?.catalog;
    }
    return undefined;
  }
  if (harness) {
    for (const n of pool) {
      const h = (n.Harnesses ?? []).find((x) => x.Harness === harness);
      if (h?.Capabilities?.catalog) return h.Capabilities.catalog;
    }
    return undefined;
  }
  for (const n of pool) {
    const h = pickDefaultHarness(n.Harnesses ?? []);
    if (h?.Capabilities?.catalog) return h.Capabilities.catalog;
  }
  return undefined;
}

export function effortsForSelection(cat: HarnessCatalog | undefined, modelId: string): string[] {
  if (modelId && cat?.models) {
    const found = cat.models.find((m) => m.id === modelId);
    if (found?.supported_efforts?.length) return found.supported_efforts;
  }
  if (cat?.supported_efforts?.length) return cat.supported_efforts;
  return ["low", "medium", "high", "xhigh", "max"];
}

export function allDiscoveredHarnesses(nodes: NodeInfo[]): string[] {
  const set = new Set<string>();
  for (const n of nodes) {
    for (const h of n.Harnesses ?? []) {
      set.add(h.Harness);
    }
  }
  const ordered = ["codex", "cc", "agy", "fake"].filter((x) => set.has(x));
  for (const x of set) {
    if (!ordered.includes(x)) ordered.push(x);
  }
  return ordered.length > 0 ? ordered : ["codex", "cc", "agy"];
}

export function resolveCandidateModelLabel(cand: ModelCandidate, nodes: NodeInfo[]): string {
  if (cand.model) return cand.model;
  const cat = resolveCatalog(nodes, "", cand.harness);
  if (cat?.default_model) return `${cat.default_model}（默认）`;
  return "CLI 默认";
}

export type TierAvailabilityState = "primary_usable" | "fallback_only" | "recovering" | "unavailable";

export interface TierAvailability {
  state: TierAvailabilityState;
  label: string;
  tone: "success" | "warning" | "danger";
  activeCandidate?: ModelCandidate;
  activeNode?: NodeInfo;
  candidateIndex: number;
}

function candidateMatchesNodes(cand: ModelCandidate, nodes: NodeInfo[]) {
  const online = nodes.filter((n) => n.Status === "online");
  const matches: Array<{ node: NodeInfo; harness: NodeHarness }> = [];
  for (const n of online) {
    if (cand.allowed_node_ids && cand.allowed_node_ids.length > 0) {
      if (!cand.allowed_node_ids.includes(n.ID) && !cand.allowed_node_ids.includes(n.Name)) {
        continue;
      }
    }
    const nh = (n.Harnesses ?? []).find((h) => h.Harness === cand.harness);
    if (nh) matches.push({ node: n, harness: nh });
  }
  return matches;
}

export function computeTierAvailability(tier: ModelTier, nodes: NodeInfo[]): TierAvailability {
  let recoveringHit: { cand: ModelCandidate; node: NodeInfo; idx: number } | null = null;
  let fallbackHit: { cand: ModelCandidate; node: NodeInfo; idx: number } | null = null;

  for (let i = 0; i < tier.candidates.length; i++) {
    const cand = tier.candidates[i]!;
    const matches = candidateMatchesNodes(cand, nodes);
    for (const { node, harness } of matches) {
      const hStatus = (harness.Status ?? "").toLowerCase();
      const st = (harness.Health?.state ?? "healthy").toLowerCase();
      if (st === "healthy" && hStatus !== "needs_auth" && hStatus !== "degraded" && hStatus !== "unavailable") {
        if (i === 0) {
          return {
            state: "primary_usable",
            label: "主选可用",
            tone: "success",
            activeCandidate: cand,
            activeNode: node,
            candidateIndex: 0,
          };
        }
        if (!fallbackHit) {
          fallbackHit = { cand, node, idx: i };
        }
      } else if (st === "half_open" || st === "rate_limited" || st === "degraded" || hStatus === "degraded") {
        if (!recoveringHit) {
          recoveringHit = { cand, node, idx: i };
        }
      }
    }
  }

  if (fallbackHit) {
    return {
      state: "fallback_only",
      label: `降级 · 仅备用 #${fallbackHit.idx + 1} 可用`,
      tone: "warning",
      activeCandidate: fallbackHit.cand,
      activeNode: fallbackHit.node,
      candidateIndex: fallbackHit.idx,
    };
  }
  if (recoveringHit) {
    return {
      state: "recovering",
      label: "限流恢复中",
      tone: "warning",
      activeCandidate: recoveringHit.cand,
      activeNode: recoveringHit.node,
      candidateIndex: recoveringHit.idx,
    };
  }
  return {
    state: "unavailable",
    label: "暂无可用",
    tone: "danger",
    candidateIndex: -1,
  };
}
