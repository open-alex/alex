import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { nameAmong, plainName } from "@/lib/modelNames";
import type { HarnessCatalog, HarnessHealth, ModelOption, ModelCandidate, ModelTier, NodeHarness, NodeInfo, PermissionMode } from "@/api/client";

export const EFFORT_LABELS: Record<string, string> = {
  none: t`无 (none)`,
  low: t`低 (low)`,
  medium: t`中 (medium)`,
  high: t`高 (high)`,
  xhigh: t`极高 (xhigh)`,
  max: t`最高 (max)`,
  ultra: t`超高 (ultra)`,
  persistent: t`持久 (persistent)`,
};

export function effortLabel(effort?: string): string {
  if (!effort) return t`默认`;
  return EFFORT_LABELS[effort] ?? effort;
}

export function effortShort(effort?: string): string {
  if (!effort) return t`默认`;
  const map: Record<string, string> = {
    none: t`无`,
    low: t`低`,
    medium: t`中`,
    high: t`高`,
    xhigh: t`极高`,
    max: t`最高`,
    ultra: t`超高`,
    persistent: t`持久`,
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
      return h || t`自动`;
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
  if (diffSec < 10) return t`刚刚`;
  if (diffSec < 60) return t`${diffSec} 秒前`;
  const diffMin = Math.round(diffSec / 60);
  if (diffMin < 60) return t`${diffMin} 分钟前`;
  const diffHr = Math.round(diffMin / 60);
  if (diffHr < 24) return t`${diffHr} 小时前`;
  const diffDay = Math.round(diffHr / 24);
  return t`${diffDay} 天前`;
}

/** Names the day and clock time in the offset the Hub sent, which may differ from the browser's zone. */
export function formatDayTime(iso: string, now: number): string {
  const clock = new Date(iso.slice(0, 19) + "Z");
  const today = new Date(now + clock.getTime() - Date.parse(iso));
  const days = Math.floor(clock.getTime() / 864e5) - Math.floor(today.getTime() / 864e5);
  const day = [t`昨天`, t`今天`, t`明天`, t`后天`][days + 1] ?? clock.toLocaleDateString(locale, {
    timeZone: "UTC",
    year: clock.getUTCFullYear() === today.getUTCFullYear() ? undefined : "numeric",
    month: "long",
    day: "numeric",
    weekday: "short",
  });
  return `${day} ${iso.slice(11, 16)}`;
}

export function formatRunTime(iso: string, now: number): string {
  const zone = iso.endsWith("+08:00") ? t`北京时间` : iso.endsWith("Z") ? "UTC" : `UTC${iso.slice(-6)}`;
  const at = formatDayTime(iso, now);
  return t`${at}（${zone}）`;
}

export function healthBadgeMeta(
  health?: HarnessHealth | null,
  nodeOnline = true,
  harnessStatus?: string,
): {
  label: string;
  tone: "success" | "warning" | "danger" | "neutral";
} {
  if (!nodeOnline) return { label: t`离线`, tone: "neutral" };
  const status = (harnessStatus ?? "").toLowerCase();
  const st = (health?.state ?? "healthy").toLowerCase();
  if (status === "stuck") return { label: t`启动没反应`, tone: "danger" };
  if (st === "needs_auth" || status === "needs_auth") return { label: t`待认证`, tone: "warning" };
  if (st === "degraded" || status === "degraded") return { label: t`没读到模型`, tone: "warning" };
  if (st === "unavailable" || status === "unavailable" || status === "missing") return { label: t`不可用`, tone: "danger" };
  if (st === "rate_limited") return { label: t`限流冷却`, tone: "warning" };
  // half_open：停用的时间过了，下一句照常派给它。
  if (st === "healthy" || st === "half_open") return { label: t`就绪`, tone: "success" };
  return { label: t`不可用`, tone: "danger" };
}

/** 有毛病的执行器，原因和怎么变好。 */
export function healthNote(h: NodeHarness): string {
  switch (h.Status) {
    case "stuck":
      return t`装了，但启动后没有反应，先不派任务给它。在这台设备上修好后，一分钟左右自动变回可用。`;
    case "degraded":
      return t`没读到它的模型列表，照样能用。Alex 会自己再试，也可以点「刷新目录」现在就试。`;
    case "needs_auth":
      return t`还没有登录。在这台设备上登录后，直接发一句就行。`;
  }
  return h.Health?.state === "half_open" ? "" : (h.Health?.note ?? "");
}

/** 能不能派活。没读到模型列表的也能；停用时间过了的，下一句就派给它。 */
export function harnessUsable(h: NodeHarness): boolean {
  return ["", "ready", "degraded"].includes(h.Status ?? "") && ["healthy", "half_open", "degraded"].includes(h.Health?.state || "healthy");
}

/** 动手之前不会来问你的执行器，说明它在这里能做到哪一步；会问的返回空。edits 是限定了目录的设备报的，说明它在哪里会直接改文件。 */
export function cannotAsk(h: NodeHarness): string {
  if (h.Harness === "agy") return h.Capabilities?.full_access
    ? t`这台设备上的 Antigravity 只能用于「完全放开」。`
    : t`不能中途问你，碰到要批准的步骤按它自己的规则处理。`;
  const edits = h.Capabilities?.edits;
  if (h.Harness === "codex" && typeof edits === "string") return t`这台设备限定了目录，目录里的文件会直接改，不会先问。`;
  if (h.Harness !== "cc" || h.Capabilities?.asks) return "";
  if (typeof edits !== "string") return t`这台设备的 Alex 版本较旧，它在这里不能中途问你，要批准的步骤会跳过。`;
  return edits
    ? t`这台设备限定了目录，目录里的文件会直接改，不会先问。Claude 只改 ${edits} 里的，别处只能读；不能运行命令。`
    : t`这台设备限定了目录，Claude 在这里只能读，不能改文件、不能运行命令。`;
}

/** 设备限定了目录，但主人在那台设备上放开了什么。设备页要说出来，不然旁边 Codex 的那句会让人以为都被限定着。 */
export function unrestrictedHere(h: NodeHarness): string {
  return [
    h.Harness === "cc" && h.Capabilities?.unrestricted &&
      t`这台设备限定了目录，但你放开了 Claude：替你做事时，它能运行命令、联网，也能读写你的账号在这台设备上碰得到的所有文件。`,
    h.Harness !== "pi" && h.Capabilities?.full_access && t`你许可了「完全放开」：选这一档时，它不受目录限制。`,
  ].filter(Boolean).join(" ");
}

/** 在线设备上现在能接活、默认模型也没被拒过的执行器。 */
export function workingHarnesses(nodes: NodeInfo[]): string[] {
  const all = nodes.filter((n) => n.Status === "online").flatMap((n) => n.Harnesses ?? []);
  return [...new Set(all.filter((h) => harnessUsable(h) && !h.defaultRemoved && !h.Capabilities?.refused_models?.includes("")).map((h) => h.Harness))];
}

/** 选了「询问」，动手之前不会问的执行器就不会接这句话，和 Hub 挑人时一样。一个都不剩时原样返回，由 Hub 说明原因。 */
export function tiersIn(mode: PermissionMode | undefined, tiers: ModelTier[]): ModelTier[] {
  if (mode !== "default") return tiers;
  return tiers.map((tier) => {
    const left = tier.candidates.filter((c) => c.harness !== "agy");
    return left.length ? { ...tier, candidates: left } : tier;
  });
}

export function pickDefaultHarness(hs: NodeHarness[]): NodeHarness | undefined {
  const order = ["codex", "cc", "agy", "fake"];
  const rank = (h: NodeHarness) => (harnessUsable(h) ? 0 : 100) + (h.Status === "degraded" ? 10 : 0) + (order.indexOf(h.Harness) + 1 || 9);
  return [...hs].sort((a, b) => rank(a) - rank(b))[0];
}

export function resolveCatalog(nodes: NodeInfo[], nodeRef: string, harness: string): HarnessCatalog | undefined {
  const reports = nodes.filter(n => !nodeRef || n.ID === nodeRef || n.Name === nodeRef)
    .sort((a, b) => a.ID.localeCompare(b.ID))
    .flatMap(n => n.Harnesses?.find(h => h.Harness === harness)?.Capabilities?.catalog ?? []);
  if (reports.length < 2) return reports[0];
  const defaults = new Set(reports.map(r => r.default_model));
  const models = new Map<string, ModelOption>();
  const merge = (a?: string[], b?: string[]) => a || b ? [...new Set([...(a ?? []), ...(b ?? [])])] : undefined;
  // 几台设备的清单合在一起时，同一个模型只列一行，用最短的那个名字。派出去时 Hub 换成那台设备上的叫法。
  for (const cat of reports) for (const m of cat.models ?? []) {
    const key = plainName(m.id), prior = models.get(key);
    const shorter = !prior || (m.id.split("/").length - prior.id.split("/").length || m.id.length - prior.id.length) < 0;
    models.set(key, { ...(shorter ? m : prior), names: [...new Set([...(prior?.names ?? []), m.id])],
      is_default: !!prior?.is_default || defaults.size === 1 && m.is_default,
      supported_efforts: merge(prior?.supported_efforts, m.supported_efforts ?? cat.supported_efforts) });
  }
  return {
    default_model: defaults.size === 1 ? reports[0]?.default_model : undefined,
    supported_efforts: reports.reduce<string[] | undefined>((list, cat) => merge(list, cat.supported_efforts), undefined),
    models: [...models.values()].sort((a, b) => a.id.localeCompare(b.id)),
  };
}

export function resolveHarness(nodes: NodeInfo[], nodeRef: string, harness: string): NodeHarness | undefined {
  const online = nodes.filter((n) => n.Status === "online");
  const pool = nodeRef ? nodes.filter((n) => n.Name === nodeRef || n.ID === nodeRef) : online.length > 0 ? online : nodes;
  const found = pool.flatMap((n) => {
    const h = harness ? n.Harnesses?.find((x) => x.Harness === harness) : pickDefaultHarness(n.Harnesses ?? []);
    return h ? [h] : [];
  });
  return found.find((h) => h.Capabilities?.catalog) ?? found[0];
}

/** 下一句会交给哪个执行器，以及可能接手的设备上它做不到什么。没有定下设备时，每台各说各的。 */
export function whoRuns(nodes: NodeInfo[], tiers: ModelTier[], tierId: string, picked: { harness: string; node: string; mode?: PermissionMode }): { harness?: string; limits: string[]; autoLimit?: string } {
  const tier = tiers.find((x) => x.id === tierId) ?? tiers.find((x) => x.is_default) ?? tiers[0];
  const cand = tier && computeTierAvailability(tier, nodes).activeCandidate;
  const harness = picked.harness || cand?.harness;
  if (!harness) return { limits: [] };
  const hosts = candidateMatchesNodes(picked.harness || !cand ? { harness } : cand, nodes)
    .filter(({ node }) => !picked.node || [node.ID, node.Name].includes(picked.node));
  // For a choice of devices, identify those where Antigravity cannot
  // run in Auto. When all are restricted, replace the generic Auto note.
  if (harness === "agy" && hosts.length && hosts.every(({ harness: h }) => h.Capabilities?.full_access))
    return { harness, limits: [], autoLimit: cannotAsk(hosts[0].harness) };
  const limits = hosts.flatMap(({ node, harness: h }) => {
    if (h.Harness === "agy" && !h.Capabilities?.full_access) return [];
    const text = h.Harness !== "agy" && picked.mode === "bypass" && h.Capabilities?.full_access ? unrestrictedHere(h) : cannotAsk(h);
    return text ? [picked.node ? text : t`${node.Name}：${text}`] : [];
  });
  return { harness, limits };
}

/** 清单里的哪一行是这个模型。名字一样的优先，没有就找同一个模型的另一种叫法。 */
export const listedAs = (models: ModelOption[], id: string, usual = ""): ModelOption | undefined => models[nameAmong(models.map((m) => m.id), usual, id)];

/** 选中的模型在每台设备上叫什么。只列叫法不止一种的，都一样就不用说。 */
export function namesOn(nodes: NodeInfo[], c: ModelCandidate): { node: string; name: string }[] {
  if (!c.model) return [];
  const rows = inScope(nodes, c).flatMap((n) => {
    const cat = n.Harnesses?.find((h) => h.Harness === c.harness)?.Capabilities?.catalog;
    const name = cat?.models && listedAs(cat.models, c.model!, cat.default_model)?.id;
    return name ? [{ node: n.Name, name }] : [];
  });
  return rows.every((r) => r.name === c.model) ? [] : rows;
}

export function effortsForSelection(cat: HarnessCatalog | undefined, modelId: string): string[] {
  if (modelId && cat?.models) {
    const found = listedAs(cat.models, modelId);
    if (found?.supported_efforts) return found.supported_efforts;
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
  const cat = resolveCatalog(inScope(nodes, cand), "", cand.harness);
  if (cand.model) return listedAs(cat?.models ?? [], cand.model)?.id ?? cand.model;
  if (cat?.default_model) return t`${cat.default_model}（默认）`;
  return t`CLI 默认`;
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

export function inScope(nodes: NodeInfo[], c: ModelCandidate) {
  return nodes.filter(n => [c.allowed_node_ids, c.inherited_node_ids].every(ids => !ids?.length || ids.includes(n.ID) || ids.includes(n.Name)));
}

export function modelSupport(n: NodeInfo, c: ModelCandidate) {
  const h = n.Harnesses?.find(h => h.Harness === c.harness);
  const cat = h?.Capabilities?.catalog;
  const model = c.model ? listedAs(cat?.models ?? [], c.model, cat?.default_model) : undefined;
  if (!h || !inScope([n], c).length || h.Capabilities?.refused_models?.includes(model?.id ?? (c.model || ""))) return "no";
  if (h.Status === "degraded" || !cat?.models?.length || cat.source?.includes("fallback")) return "unknown";
  const id = c.model || cat.default_model;
  if (!id) return "unknown";
  const listed = model ?? cat.models.find(m => m.id === id);
  if (!listed) return "no";
  const levels = listed.supported_efforts ?? cat.supported_efforts;
  return c.effort && levels?.length && !levels.includes(c.effort) ? "no" : "yes";
}

export function supportText(nodes: NodeInfo[], c: ModelCandidate) {
  const states = inScope(nodes, c).map(n => modelSupport(n, c));
  const yes = states.filter(s => s === "yes").length, unknown = states.filter(s => s === "unknown").length;
  return t`${yes} 台报告支持，${unknown} 台待核实`;
}

function candidateMatchesNodes(cand: ModelCandidate, nodes: NodeInfo[]) {
  const online = inScope(nodes, cand).filter(n => n.Status === "online");
  const known = cand.listed || nodes.some(n => n.Harnesses?.some(h => h.Harness === cand.harness && cand.model && listedAs(h.Capabilities?.catalog?.models ?? [], cand.model)));
  const matches: Array<{ node: NodeInfo; harness: NodeHarness }> = [];
  for (const n of online) {
    if (known && modelSupport(n, cand) === "no") continue;
    const nh = (n.Harnesses ?? []).find((h) => h.Harness === cand.harness);
    if (nh && (!nh.defaultRemoved || (cand.model && cand.model !== "default"))) matches.push({ node: n, harness: nh });
  }
  return matches.sort((a, b) => Number(modelSupport(a.node, cand) !== "yes") - Number(modelSupport(b.node, cand) !== "yes") || a.node.ID.localeCompare(b.node.ID));
}

export function computeTierAvailability(tier: ModelTier, nodes: NodeInfo[], skip?: (c: ModelCandidate) => boolean): TierAvailability {
  let recoveringHit: { cand: ModelCandidate; node: NodeInfo; idx: number } | null = null;
  let fallbackHit: { cand: ModelCandidate; node: NodeInfo; idx: number } | null = null;

  for (let i = 0; i < tier.candidates.length; i++) {
    const cand = tier.candidates[i]!;
    if (skip?.(cand)) continue;
    const matches = candidateMatchesNodes(cand, nodes);
    for (const { node, harness } of matches) {
      if (harnessUsable(harness)) {
        if (i === 0) {
          return {
            state: "primary_usable",
            label: t`主选可用`,
            tone: "success",
            activeCandidate: cand,
            activeNode: node,
            candidateIndex: 0,
          };
        }
        if (!fallbackHit) {
          fallbackHit = { cand, node, idx: i };
        }
      } else if (harness.Health?.state === "rate_limited") {
        if (!recoveringHit) {
          recoveringHit = { cand, node, idx: i };
        }
      }
    }
  }

  if (fallbackHit) {
    return {
      state: "fallback_only",
      label: t`降级 · 仅备用 #${fallbackHit.idx + 1} 可用`,
      tone: "warning",
      activeCandidate: fallbackHit.cand,
      activeNode: fallbackHit.node,
      candidateIndex: fallbackHit.idx,
    };
  }
  if (recoveringHit) {
    return {
      state: "recovering",
      label: t`限流恢复中`,
      tone: "warning",
      activeCandidate: recoveringHit.cand,
      activeNode: recoveringHit.node,
      candidateIndex: recoveringHit.idx,
    };
  }
  return {
    state: "unavailable",
    label: t`暂无可用`,
    tone: "danger",
    candidateIndex: -1,
  };
}
