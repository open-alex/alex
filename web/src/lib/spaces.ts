import type {
  SpaceDTO,
  SpaceSubscriptionState,
  SpaceTone,
  SpaceUsageCountsDTO,
} from "../api/client";

export interface SpaceToneStyle {
  id: SpaceTone;
  label: string;
  dotClass: string;
  pillClass: string;
}

export const SPACE_TONES: SpaceToneStyle[] = [
  {
    id: "accent",
    label: "蓝",
    dotClass: "bg-blue-500 dark:bg-blue-400",
    pillClass: "bg-blue-500/12 text-blue-600 dark:bg-blue-400/15 dark:text-blue-300",
  },
  {
    id: "emerald",
    label: "绿",
    dotClass: "bg-emerald-500 dark:bg-emerald-400",
    pillClass: "bg-emerald-500/12 text-emerald-700 dark:bg-emerald-400/15 dark:text-emerald-300",
  },
  {
    id: "amber",
    label: "琥珀",
    dotClass: "bg-amber-500 dark:bg-amber-400",
    pillClass: "bg-amber-500/14 text-amber-700 dark:bg-amber-400/15 dark:text-amber-300",
  },
  {
    id: "violet",
    label: "紫",
    dotClass: "bg-violet-500 dark:bg-violet-400",
    pillClass: "bg-violet-500/12 text-violet-700 dark:bg-violet-400/15 dark:text-violet-300",
  },
  {
    id: "rose",
    label: "玫红",
    dotClass: "bg-rose-500 dark:bg-rose-400",
    pillClass: "bg-rose-500/12 text-rose-700 dark:bg-rose-400/15 dark:text-rose-300",
  },
  {
    id: "slate",
    label: "石板灰",
    dotClass: "bg-slate-500 dark:bg-slate-400",
    pillClass: "bg-slate-500/12 text-slate-700 dark:bg-slate-400/15 dark:text-slate-300",
  },
];

const TONE_MAP = new Map<string, SpaceToneStyle>(SPACE_TONES.map((t) => [t.id, t]));

export function getSpaceToneStyle(tone?: string): SpaceToneStyle {
  return TONE_MAP.get(tone || "") ?? SPACE_TONES[0];
}

export const RESERVED_SPACE_IDS = new Set(["shared", "default", "me", "agents", "system"]);

export function validateNewSpaceId(raw: string, existingIds: Iterable<string>): string {
  const id = raw.trim();
  if (!id) return "请输入不可变 Space ID";
  if (id.length > 64) return "长度不能超过 64 个字符";
  if (!/^[a-z0-9][a-z0-9_-]{0,63}$/.test(id)) {
    return "仅允许小写字母、数字、_、-，且须以字母或数字开头";
  }
  if (RESERVED_SPACE_IDS.has(id) || id.startsWith("_")) {
    return `“${id}”为系统保留命名空间，不可使用`;
  }
  for (const cur of existingIds) {
    if (cur === id) return `空间 ID “${id}”已存在`;
  }
  return "";
}

export function resolveDefaultSpaceId(spaces: SpaceDTO[], fallback = ""): string {
  const def = spaces.find((s) => s.is_default);
  if (def) return def.id;
  const visible = spaces.find((s) => s.subscription.state !== "hidden");
  if (visible) return visible.id;
  return spaces[0]?.id || fallback;
}

export function formatSpaceNodeSummary(space: SpaceDTO, totalNodes?: number): string {
  const eff = space.node_binding.effective_node_ids.length;
  const derived = space.node_binding.derived_node_ids.length;
  if (space.node_policy_mode === "all") {
    const count = totalNodes ?? eff;
    return `全部节点 · ${count}`;
  }
  return `${eff} 台节点${derived > 0 ? ` · ${derived} 派生` : ""}`;
}

export function subscriptionStateLabel(state: SpaceSubscriptionState): string {
  switch (state) {
    case "active":
      return "关注中";
    case "muted":
      return "已静音";
    case "hidden":
      return "已隐藏";
  }
}

export function getSpaceBlockingReasons(usage?: SpaceUsageCountsDTO): string[] {
  if (!usage) return [];
  const out: string[] = [];
  if (usage.projects > 0) out.push(`${usage.projects} 个项目`);
  if ((usage.repositories ?? 0) > 0) out.push(`${usage.repositories} 个代码仓库`);
  if (usage.active_matters > 0) out.push(`${usage.active_matters} 个活跃事项`);
  if (usage.agents > 0) out.push(`${usage.agents} 个分身`);
  if (usage.channel_instances > 0) out.push(`${usage.channel_instances} 个渠道实例`);
  if (usage.secrets > 0) out.push(`${usage.secrets} 条 Vault 密钥`);
  return out;
}

export function findSpaceById(spaces: SpaceDTO[], id?: string): SpaceDTO | undefined {
  if (!id) return undefined;
  return spaces.find((s) => s.id === id);
}
