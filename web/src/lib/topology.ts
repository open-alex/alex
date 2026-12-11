import {
  ApiError,
  type NodeDTO,
  type ProjectNodePolicyMode,
  type RepoAccessMode,
  type RepoMountMode,
  type RepoNodeBindingDTO,
  type RepoVerifyStatus,
  type SpaceDTO,
  type SpaceUsageCountsDTO,
  type TopologyAutoExpansionDTO,
  type TopologyDerivedReasonDTO,
} from "../api/client";
import { homeTilde } from "./dirBrowse";

export type RepoKindCategory = "git" | "git_local" | "directory";

export function isPlainDirectory(repo?: { vcs_type?: string | null } | null): boolean {
  return (repo?.vcs_type || "").trim().toLowerCase() === "directory";
}

/** Matches backend `domain.IsShareableGitRemote`: only non-empty SSH/HTTP(S) remotes unlock multi-node binding. */
export function isShareableGitRemote(remoteUrl?: string | null, normalizedRemote?: string | null): boolean {
  const norm = (normalizedRemote || "").trim().toLowerCase();
  if (norm) return !norm.startsWith("file://");
  const raw = (remoteUrl || "").trim().toLowerCase();
  if (!raw || raw.startsWith("file://") || raw.startsWith("/")) return false;
  return raw.startsWith("https://") || raw.startsWith("http://") || raw.startsWith("ssh://") || raw.includes(":");
}

export function repoKindCategory(repo?: {
  vcs_type?: string | null;
  remote_url?: string | null;
  normalized_remote?: string | null;
} | null): RepoKindCategory {
  if (isPlainDirectory(repo)) return "directory";
  return isShareableGitRemote(repo?.remote_url, repo?.normalized_remote) ? "git" : "git_local";
}

export function repoAllowsMultiNode(repo?: {
  vcs_type?: string | null;
  remote_url?: string | null;
  normalized_remote?: string | null;
} | null): boolean {
  return repoKindCategory(repo) === "git";
}

export function singleNodeLockHint(repo?: {
  vcs_type?: string | null;
  remote_url?: string | null;
  normalized_remote?: string | null;
} | null): string {
  const cat = repoKindCategory(repo);
  if (cat === "directory") {
    return "普通目录仅绑定此主机；支持多只读并发，读写任务串行排队，解绑永不删宿主机文件。";
  }
  if (cat === "git_local") {
    return "配置 SSH/HTTPS 远端后点「重新检测」，即可解锁绑定其他主机。";
  }
  return "";
}

export function validateEntitySlug(raw: string, label = "标识"): string {
  const slug = raw.trim();
  if (!slug) return `请输入${label}`;
  if (slug.length > 64) return `${label}长度不能超过 64 个字符`;
  if (!/^[a-z0-9][a-z0-9_-]{0,63}$/.test(slug)) {
    return `${label}仅支持小写字母、数字、- 和 _，且需以字母或数字开头`;
  }
  return "";
}

export function hasEmbeddedRemoteCredentials(raw: string): boolean {
  const s = raw.trim();
  if (!s) return false;
  if (/^https?:\/\/[^/\s@]+@/i.test(s)) return true;
  if (/^file:\/\/[^/\s@]+@/i.test(s)) return true;
  if (/^ssh:\/\/[^/\s:@]+:[^/\s@]+@/i.test(s)) return true;
  if (!s.includes("://") && /^[^/\s:@]+:[^/\s@]+@[^/\s:]+:/.test(s)) return true;
  return false;
}

export function deriveSlugFromRemoteOrPath(raw: string): string {
  const s = raw.trim().replace(/[\\/]+$/, "");
  if (!s) return "";
  const lastSlash = Math.max(s.lastIndexOf("/"), s.lastIndexOf(":"), s.lastIndexOf("\\"));
  const tail = (lastSlash >= 0 ? s.slice(lastSlash + 1) : s).replace(/\.git$/i, "");
  const slug = tail
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, "-")
    .replace(/^[^a-z0-9]+/, "")
    .replace(/-+$/, "")
    .slice(0, 64);
  return slug;
}

export function formatShortRemote(remoteUrl?: string, normalizedRemote?: string): string {
  const base = (normalizedRemote || remoteUrl || "").trim();
  if (!base) return "仅本地目录（未配置远端）";
  return base
    .replace(/^https?:\/\//i, "")
    .replace(/^ssh:\/\/(?:[^@]+@)?/i, "")
    .replace(/^file:\/\//i, "")
    .replace(/\.git$/i, "");
}

export interface RepoVerifyMeta {
  label: string;
  dotClass: string;
  textClass: string;
  needsRecheck: boolean;
}

export function repoVerifyMeta(status: RepoVerifyStatus): RepoVerifyMeta {
  switch (status) {
    case "ok_rw":
      return {
        label: "可读写",
        dotClass: "bg-[var(--green)]",
        textClass: "text-emerald-700 dark:text-emerald-300",
        needsRecheck: false,
      };
    case "ok_ro":
      return {
        label: "仅只读",
        dotClass: "bg-[var(--accent)]",
        textClass: "text-[var(--accent-ink)]",
        needsRecheck: false,
      };
    case "pending":
      return {
        label: "待校验",
        dotClass: "bg-[var(--orange)]",
        textClass: "text-amber-700 dark:text-amber-300",
        needsRecheck: true,
      };
    case "failed":
      return {
        label: "校验失败",
        dotClass: "bg-[var(--red)]",
        textClass: "text-red-700 dark:text-red-300",
        needsRecheck: true,
      };
    case "stale":
      return {
        label: "需复检",
        dotClass: "bg-ink-3",
        textClass: "text-ink-3",
        needsRecheck: true,
      };
  }
}

export function repoMountLabel(mode: RepoMountMode): string {
  return mode === "managed" ? "托管镜像" : "本地目录";
}

export function compactManagedPathHint(effectivePathHint?: string | null): string {
  const clean = (effectivePathHint || "").trim();
  if (!clean) return "";
  const marker = "/repos/";
  const idx = clean.indexOf(marker);
  if (idx >= 0) return clean.slice(idx + 1);
  return clean;
}

export interface BindingPathDisplay {
  short: string;
  full: string;
  copyValue: string;
}

export function formatBindingEffectivePath(
  binding: Pick<RepoNodeBindingDTO, "mount_mode" | "local_path" | "effective_path_hint">,
): BindingPathDisplay {
  const hint = (binding.effective_path_hint || binding.local_path || "").trim();
  if (!hint) return { short: "", full: "", copyValue: "" };
  if (binding.mount_mode === "attached") {
    return {
      short: homeTilde(hint),
      full: hint,
      copyValue: hint,
    };
  }
  const full = hint.startsWith("$ALEX_HOME/") || hint.startsWith("/") ? hint : `$ALEX_HOME/${hint}`;
  return {
    short: compactManagedPathHint(hint),
    full,
    copyValue: full,
  };
}

export interface RepoLocationSummary {
  primary: string;
  secondary?: string;
  extraLocalCount: number;
  fullTitle: string;
}

export function summarizeRepoLocation(
  repo: {
    slug: string;
    vcs_type?: string | null;
    remote_url?: string | null;
    normalized_remote?: string | null;
  },
  bindings: ReadonlyArray<Pick<RepoNodeBindingDTO, "mount_mode" | "local_path" | "effective_path_hint">>,
): RepoLocationSummary {
  const cat = repoKindCategory(repo);
  const rawAttached: string[] = [];
  const shortAttached: string[] = [];
  const fullManaged: string[] = [];
  let compactManaged = "";

  for (const b of bindings) {
    if (b.mount_mode === "attached") {
      const raw = (b.effective_path_hint || b.local_path || "").trim();
      if (raw && !rawAttached.includes(raw)) {
        rawAttached.push(raw);
        shortAttached.push(homeTilde(raw));
      }
    } else if (b.mount_mode === "managed") {
      const disp = formatBindingEffectivePath(b);
      if (disp.full && !fullManaged.includes(disp.full)) {
        fullManaged.push(disp.full);
      }
      if (!compactManaged && disp.short) {
        compactManaged = disp.short;
      }
    }
  }

  const hasRemote = Boolean((repo.normalized_remote || repo.remote_url || "").trim());
  const shortRemote = hasRemote
    ? formatShortRemote(repo.remote_url ?? undefined, repo.normalized_remote ?? undefined)
    : "";
  const extraLocalCount = Math.max(0, shortAttached.length - 1);

  if (cat === "directory") {
    const primary = shortAttached[0] || repo.slug;
    return {
      primary,
      extraLocalCount,
      fullTitle: rawAttached.join("\n") || primary,
    };
  }

  if (shortAttached.length > 0) {
    const primary = shortAttached[0];
    const secondary = shortRemote && shortRemote !== primary ? shortRemote : undefined;
    return {
      primary,
      secondary,
      extraLocalCount,
      fullTitle: [...rawAttached, repo.remote_url?.trim() || shortRemote, ...fullManaged]
        .filter(Boolean)
        .join("\n"),
    };
  }

  const primary = shortRemote || (compactManaged ? `托管镜像 · ${compactManaged}` : repo.slug);
  const secondary = shortRemote
    ? compactManaged
      ? `托管镜像 · ${compactManaged}`
      : "托管镜像"
    : undefined;
  return {
    primary,
    secondary,
    extraLocalCount: 0,
    fullTitle: [repo.remote_url?.trim() || shortRemote, ...fullManaged].filter(Boolean).join("\n") || primary,
  };
}

export function repoAccessLabel(mode: RepoAccessMode): string {
  return mode === "read_only" ? "仅只读" : "可读写";
}

export function projectPolicyLabel(mode: ProjectNodePolicyMode): string {
  switch (mode) {
    case "inherit":
      return "继承空间";
    case "all":
      return "全部节点";
    case "explicit":
      return "仅指定节点";
  }
}

export function resolveNodeDisplayName(nodeId: string, nodeMap: Map<string, NodeDTO>): string {
  const n = nodeMap.get(nodeId);
  return n?.name?.trim() || nodeId;
}

export function computePreviewDerivedNodes(space: SpaceDTO, candidateNodeIds: string[]): string[] {
  if (space.node_policy_mode !== "explicit") return [];
  const effective = new Set(space.node_binding.effective_node_ids);
  const added: string[] = [];
  for (const id of candidateNodeIds) {
    const clean = id.trim();
    if (clean && !effective.has(clean) && !added.includes(clean)) {
      added.push(clean);
    }
  }
  return added;
}

export function formatAutoExpansionToast(
  expansions: TopologyAutoExpansionDTO[] | undefined,
  nodeMap: Map<string, NodeDTO>,
): string | null {
  if (!expansions || expansions.length === 0) return null;
  const parts: string[] = [];
  for (const exp of expansions) {
    const who = exp.entity_type === "space" ? "空间" : "项目";
    if (exp.expanded_to_all) {
      parts.push(`${who}已自动扩展为全部节点`);
    } else if (exp.added_node_ids.length > 0) {
      const names = exp.added_node_ids.map((id) => resolveNodeDisplayName(id, nodeMap)).join("、");
      parts.push(`${who}已自动派生节点 ${names}`);
    }
  }
  return parts.length > 0 ? parts.join("；") : null;
}

export function extractDisjointRepoNodes(err: unknown): Record<string, string[]> | null {
  if (!(err instanceof ApiError) || err.status !== 409 || err.code !== "disjoint_repo_nodes") {
    return null;
  }
  const raw = err.data?.repo_nodes;
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return null;
  const out: Record<string, string[]> = {};
  for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
    if (Array.isArray(v)) {
      out[k] = v.filter((x): x is string => typeof x === "string");
    }
  }
  return Object.keys(out).length > 0 ? out : null;
}

export function extractNodeBoundaryLocked(err: unknown): TopologyDerivedReasonDTO[] | null {
  if (!(err instanceof ApiError) || err.status !== 409 || err.code !== "node_boundary_locked") {
    return null;
  }
  const raw = err.data?.reasons;
  if (!Array.isArray(raw)) return [];
  return raw as TopologyDerivedReasonDTO[];
}

export function formatUsageSummaryLine(usage?: SpaceUsageCountsDTO): string {
  if (!usage) return "正在统计空间引用…";
  const repos = usage.repositories ?? 0;
  const items = [
    `${usage.projects} 个项目`,
    `${repos} 个目录与仓库`,
    `${usage.active_matters} 个活跃事项`,
    `${usage.open_threads} 个话题`,
  ];
  if (usage.agents > 0) items.push(`${usage.agents} 个分身`);
  if (usage.channel_instances > 0) items.push(`${usage.channel_instances} 个渠道`);
  if (usage.secrets > 0) items.push(`${usage.secrets} 项凭据`);
  return `当前引用：${items.join(" · ")}`;
}

export function formatRelativeTime(iso?: string | null): string {
  if (!iso) return "";
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return "";
  const diffSec = Math.max(0, Math.round((Date.now() - ts) / 1000));
  if (diffSec < 60) return "刚刚";
  const diffMin = Math.round(diffSec / 60);
  if (diffMin < 60) return `${diffMin} 分钟前`;
  const diffHr = Math.round(diffMin / 60);
  if (diffHr < 24) return `${diffHr} 小时前`;
  const diffDay = Math.round(diffHr / 24);
  return `${diffDay} 天前`;
}

export function repoVerifyAllows(status: RepoVerifyStatus, mode: RepoAccessMode): boolean {
  if (mode === "read_only") return status === "ok_ro" || status === "ok_rw";
  return status === "ok_rw";
}

export function humanizeGitError(raw: string): string {
  const s = raw.trim();
  if (!s) return "";
  if (s.includes("remote_mismatch")) return "本地 origin 与仓库远端地址不一致";
  if (s.includes("node_revoked")) return "节点凭据已吊销，请重新配对或解绑";
  if (s.includes("sensitive_path_denied")) return "目标路径位于受保护的系统或 Alex 目录";
  if (s.includes("path_not_found")) return "节点上找不到该本地目录";
  if (s.includes("not_a_git_repo")) return "目标目录不是有效的 Git 仓库";
  if (s.includes("gitdir_readonly")) return "节点对该仓库 .git 目录缺少写入权限";
  if (s.includes("predates M2.9B") || s.includes("timed out")) return "节点响应校验超时（网络较慢或节点版本需升级）";
  if (s.includes("offline at binding time")) return "登记时节点离线，上线后可点击重检";
  return s.length > 72 ? `${s.slice(0, 72)}…` : s;
}
