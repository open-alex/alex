import { useEffect, useMemo, useRef, useState } from "react";
import {
  FolderGit2,
  Info,
  Loader2,
  MoreHorizontal,
  Plus,
  RefreshCw,
  Trash2,
} from "lucide-react";
import type {
  NodeDTO,
  RepoNodeBindingDTO,
  RepositoryDTO,
  RepoVerifyStatus,
  SpaceDTO,
} from "../../api/client";
import {
  formatBindingEffectivePath,
  humanizeGitError,
  repoAllowsMultiNode,
  repoKindCategory,
  repoMountLabel,
  repoVerifyMeta,
  resolveNodeDisplayName,
  singleNodeLockHint,
  summarizeRepoLocation,
} from "../../lib/topology";
import { Button } from "../beautifui/Button";
import GlideMenu from "../beautifui/GlideMenu";
import { NodeIcon, type NodeIconStatus } from "./NodeIcon";
import { RepoKindIcon } from "./RepoKindIcon";

interface SpaceRepositoriesTabProps {
  space: SpaceDTO;
  repositories: RepositoryDTO[];
  nodes: NodeDTO[];
  loading: boolean;
  highlightedRepoId: string | null;
  verifyingKey: string | null;
  indexingId: string | null;
  onRetryIndex: (repo: RepositoryDTO) => void;
  onRegisterRepo: () => void;
  onOpenBind: (repo: RepositoryDTO) => void;
  onOpenDetail: (repo: RepositoryDTO) => void;
  onVerify: (repo: RepositoryDTO, binding: RepoNodeBindingDTO) => void;
  onRequestDelete: (repo: RepositoryDTO) => void;
  onJumpToProject: (projectId: string) => void;
}

function bindingIconStatus(verifyStatus: RepoVerifyStatus, nodeOnline: boolean): NodeIconStatus {
  if (!nodeOnline) return "offline";
  switch (verifyStatus) {
    case "ok_rw":
    case "ok_ro":
      return "none";
    case "pending":
    case "stale":
      return "warn";
    case "failed":
      return "err";
  }
}

export function SpaceRepositoriesTab({
  space,
  repositories,
  nodes,
  loading,
  highlightedRepoId,
  verifyingKey,
  indexingId,
  onRetryIndex,
  onRegisterRepo,
  onOpenBind,
  onOpenDetail,
  onVerify,
  onRequestDelete,
  onJumpToProject,
}: SpaceRepositoriesTabProps) {
  const [openMenuKey, setOpenMenuKey] = useState<string | null>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const nodeMap = useMemo(() => new Map(nodes.map((n) => [n.id, n])), [nodes]);

  const derivedNodesByRepo = useMemo(() => {
    const map = new Map<string, string[]>();
    for (const r of space.node_binding.derived_reasons) {
      if (r.source_type !== "repository") continue;
      const list = map.get(r.source_id) ?? [];
      if (!list.includes(r.node_id)) list.push(r.node_id);
      map.set(r.source_id, list);
    }
    return map;
  }, [space.node_binding.derived_reasons]);

  useEffect(() => {
    if (!openMenuKey) return;
    const onDown = (ev: MouseEvent) => {
      if (menuRef.current && !menuRef.current.contains(ev.target as Node)) {
        setOpenMenuKey(null);
      }
    };
    window.addEventListener("mousedown", onDown);
    return () => window.removeEventListener("mousedown", onDown);
  }, [openMenuKey]);

  if (loading && repositories.length === 0) {
    return (
      <div className="ade-lift px-6 py-10 text-center text-[13px] text-ink-3">
        正在加载目录与仓库…
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-3.5">
      <p className="text-[12.5px] text-ink-3">
        归属当前空间，不跨空间共享，解绑本地目录不删宿主文件。
      </p>

      {repositories.length === 0 ? (
        <div className="ade-lift flex flex-col items-center gap-3 px-6 py-12 text-center">
          <FolderGit2 className="h-6 w-6 text-ink-3" strokeWidth={1.5} />
          <div>
            <p className="text-[13.5px] font-medium text-ink">还没有目录或仓库</p>
            <p className="mt-1 text-[12.5px] text-ink-3">
              可直接从主机浏览并选择目录（自动识别 Git 仓库与普通目录），或登记 Git 远端克隆镜像。
            </p>
          </div>
          <Button type="button" variant="primary" size="sm" onClick={onRegisterRepo}>
            <Plus className="h-3.5 w-3.5" />
            添加目录或仓库
          </Button>
        </div>
      ) : (
        <div className="ade-lift px-4 py-1.5 sm:px-5">
          <div className="-mx-2.5 flex flex-col divide-y divide-line-soft">
            {repositories.map((repo) => {
              const highlighted = highlightedRepoId === repo.id;
              const repoMenuKey = `repo:${repo.id}`;
              const repoMenuOpen = openMenuKey === repoMenuKey;
              const canDelete = repo.linked_project_count === 0;
              const canAddHost = repoAllowsMultiNode(repo);
              const cat = repoKindCategory(repo);
              const lockHint = singleNodeLockHint(repo);
              const firstBinding = repo.bindings[0];
              const loc = summarizeRepoLocation(repo, repo.bindings);
              const linkedProjects = repo.linked_projects ?? [];
              const visibleProjects = linkedProjects.slice(0, 2);
              const overflowProjectCount = Math.max(0, linkedProjects.length - visibleProjects.length);
              const branchPart = repo.default_branch ? ` · ${repo.default_branch}` : "";
              const kindDesc =
                cat === "directory"
                  ? "普通目录 · 原目录写互斥"
                  : cat === "git_local"
                    ? `git（无远端）${branchPart}`
                    : `git${branchPart} · worktree`;
              const derived = derivedNodesByRepo.get(repo.id) ?? [];
              const abnormalBindings = repo.bindings.filter(
                (b) => b.verify_status !== "ok_rw" && b.verify_status !== "ok_ro",
              );
              const recheckingLocal =
                cat === "git_local" &&
                firstBinding &&
                verifyingKey === `${repo.id}:${firstBinding.node_id}`;

              return (
                <div
                  key={repo.id}
                  id={`repo-entry-${repo.id}`}
                  ref={repoMenuOpen ? menuRef : undefined}
                  className={`group flex flex-col gap-1.5 rounded-[8px] px-2.5 py-2.5 transition-colors hover:bg-hover ${
                    highlighted ? "bg-[var(--orange-tint)]" : ""
                  }`}
                >
                  <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between sm:gap-3">
                    <div className="flex min-w-0 flex-1 items-center gap-2">
                      <div className="flex min-w-0 flex-1 items-start gap-3">
                        <button
                          type="button"
                          onClick={() => onOpenDetail(repo)}
                          aria-label={`查看 ${repo.name} 详情`}
                          className="mt-0.5 shrink-0"
                        >
                          <RepoKindIcon vcsType={repo.vcs_type} tile="md" />
                        </button>
                        <div className="min-w-0 flex-1">
                          <button
                            type="button"
                            onClick={() => onOpenDetail(repo)}
                            className="block w-full min-w-0 text-left"
                          >
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="truncate text-[13.5px] font-medium text-ink">
                                {repo.name}
                              </span>
                              {!repo.last_profile_error && !repo.deep_profile_status && repo.profile_revision && (
                                <small className="text-xs text-ink-2">基础索引已更新 · {repo.profile_revision.slice(0, 10)}</small>
                              )}
                              {repo.deep_profile_status && (
                                <small className="text-xs text-ink-2" title={repo.last_profile_error || undefined}>
                                  {({"partial":"基础索引已更新 · 草稿待核验","rebuilding":"正在重建基础索引","refresh_failed":"索引更新失败","running":"正在分析","ready":"画像已核验","deferred":"分析已暂停","deferred_quota":"等待可用额度","failed":"分析失败","awaiting_approval":"等待确认"} as Record<string,string>)[repo.deep_profile_status] ?? "画像待核对"}
                                </small>
                              )}
                              {cat === "git_local" && (
                                <span
                                  title={lockHint || undefined}
                                  className="rounded-[5px] bg-inset px-1.5 py-0.5 text-[10.5px] font-medium text-ink-2"
                                >
                                  仅本机
                                </span>
                              )}
                            </div>
                            <div
                              title={[loc.fullTitle, lockHint].filter(Boolean).join("\n") || undefined}
                              className="mt-0.5 flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11.8px] text-ink-2"
                            >
                              <span className="min-w-0 truncate font-mono">{loc.primary}</span>
                              {loc.extraLocalCount > 0 && (
                                <span className="shrink-0 rounded-[4px] bg-inset px-1 py-px font-mono text-[10.5px] text-ink-2">
                                  +{loc.extraLocalCount} 路径
                                </span>
                              )}
                              {loc.secondary && (
                                <>
                                  <span aria-hidden="true" className="hidden shrink-0 text-ink-3 sm:inline">
                                    ·
                                  </span>
                                  <span className="min-w-0 truncate font-mono text-[11.5px] text-ink-3">
                                    {loc.secondary}
                                  </span>
                                </>
                              )}
                            </div>
                          </button>
                          <div className="mt-1 flex flex-wrap items-center gap-x-1.5 gap-y-1 text-[11.3px] text-ink-3">
                            {repo.last_profile_error && repo.vcs_type === "git" && repo.deep_profile_status !== "rebuilding" && (
                              <div className="flex w-full flex-wrap items-center gap-2">
                                <span className="text-orange">{repo.profile_revision ? "索引更新失败，已保留旧版" : "尚未建好索引"}</span>
                                <button
                                  type="button"
                                  aria-label={`仅重试 ${repo.name} 的基础索引`}
                                  className="rounded border border-line px-2 py-1 text-ink hover:bg-inset disabled:opacity-50"
                                  disabled={indexingId !== null}
                                  onClick={() => onRetryIndex(repo)}
                                >
                                  {indexingId === repo.id ? "正在读取远端版本…" : "重试基础索引"}
                                </button>
                                <span>只读，不调用模型</span>
                              </div>
                            )}
                            <span className="shrink-0 whitespace-nowrap">{kindDesc}</span>
                            <span aria-hidden="true">·</span>
                            {linkedProjects.length > 0 ? (
                              <span className="inline-flex flex-wrap items-center gap-1">
                                {visibleProjects.map((lp) => (
                                  <button
                                    key={lp.project_id}
                                    type="button"
                                    title={`跳转到项目「${lp.title}」（别名 ${lp.alias}）`}
                                    onClick={() => onJumpToProject(lp.project_id)}
                                    className="inline-flex max-w-[140px] items-center rounded-[5px] bg-inset px-1.5 py-px text-[11px] font-medium text-ink-2 transition-colors hover:bg-hover-2 hover:text-ink"
                                  >
                                    <span className="truncate">{lp.title}</span>
                                  </button>
                                ))}
                                {overflowProjectCount > 0 && (
                                  <button
                                    type="button"
                                    title={linkedProjects
                                      .slice(2)
                                      .map((lp) => lp.title)
                                      .join("、")}
                                    onClick={() => onOpenDetail(repo)}
                                    className="rounded-[5px] bg-inset px-1.5 py-px text-[10.5px] font-medium text-ink-3 hover:bg-hover-2 hover:text-ink"
                                  >
                                    +{overflowProjectCount}
                                  </button>
                                )}
                              </span>
                            ) : (
                              <span className="whitespace-nowrap text-ink-3">未关联项目</span>
                            )}
                            {derived.length > 0 && (
                              <span className="hidden shrink-0 items-center gap-1.5 whitespace-nowrap text-amber-700 dark:text-amber-300 lg:inline-flex">
                                <span aria-hidden="true">·</span>
                                <span>
                                  抬升{" "}
                                  {derived.map((id) => resolveNodeDisplayName(id, nodeMap)).join("、")}
                                </span>
                              </span>
                            )}
                          </div>
                        </div>
                      </div>

                      {/* Keep overflow menu aligned to title row on narrow mobile screens */}
                      <div className="relative shrink-0 sm:hidden">
                        <button
                          type="button"
                          aria-label={`${repo.name} 更多操作`}
                          onClick={() => setOpenMenuKey(repoMenuOpen ? null : repoMenuKey)}
                          className="inline-flex h-7 w-7 items-center justify-center rounded-lg text-ink-3 hover:bg-surface hover:text-ink"
                        >
                          <MoreHorizontal className="h-4 w-4" />
                        </button>
                      </div>
                    </div>

                    <div className="flex shrink-0 flex-wrap items-center gap-1.5 pl-12 sm:max-w-[46%] sm:flex-nowrap sm:justify-end sm:pl-0">
                      <div className="flex flex-wrap items-center gap-1.5 sm:justify-end">
                        {repo.bindings.map((b) => {
                          const node = nodeMap.get(b.node_id);
                          const nodeName = resolveNodeDisplayName(b.node_id, nodeMap);
                          const nodeOnline = node?.state === "online";
                          const meta = repoVerifyMeta(b.verify_status);
                          const ok = b.verify_status === "ok_rw" || b.verify_status === "ok_ro";
                          const failed = b.verify_status === "failed";
                          const cacheKey = `${repo.space_id}/${repo.slug}`;
                          const isCached =
                            b.mount_mode === "managed" &&
                            Array.isArray(node?.cached_repo_keys) &&
                            node.cached_repo_keys.includes(cacheKey);
                          const pathDisp = formatBindingEffectivePath(b);
                          const tip = [
                            nodeName,
                            `${repoMountLabel(b.mount_mode)}${isCached ? "（已缓存）" : b.mount_mode === "managed" ? "（首次调度时按需克隆）" : ""}`,
                            meta.label,
                            pathDisp.full,
                            "点击查看详情与管理",
                          ]
                            .filter(Boolean)
                            .join(" · ");
                          const toneClass = failed
                            ? "bg-[var(--red-tint)] text-[var(--red)] hover:opacity-85"
                            : !ok
                              ? "bg-[var(--orange-tint)] text-amber-700 hover:opacity-85 dark:text-amber-300"
                              : "bg-inset text-ink-2 hover:bg-hover-2 hover:text-ink";
                          const ringClass = failed
                            ? "ring-[var(--red-tint)]"
                            : !ok
                              ? "ring-[var(--orange-tint)]"
                              : "ring-[var(--inset)]";

                          return (
                            <button
                              key={b.id}
                              type="button"
                              title={tip}
                              onClick={() => onOpenDetail(repo)}
                              className={`inline-flex h-6 items-center gap-1.5 rounded-[6px] px-2 text-[11.5px] transition-colors ${toneClass}`}
                            >
                              <NodeIcon
                                node={node}
                                nodeId={b.node_id}
                                size={12.5}
                                status={bindingIconStatus(b.verify_status, nodeOnline)}
                                ringClassName={ringClass}
                              />
                              <span className="whitespace-nowrap">{nodeName}</span>
                            </button>
                          );
                        })}
                      </div>

                      {canAddHost ? (
                        <button
                          type="button"
                          title="绑定其他主机"
                          aria-label={`为 ${repo.name} 绑定其他主机`}
                          onClick={() => onOpenBind(repo)}
                          className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-[6px] border border-dashed border-line-strong text-ink-3 transition-colors hover:border-ink-2 hover:bg-surface hover:text-ink"
                        >
                          <Plus className="h-3 w-3" />
                        </button>
                      ) : cat === "git_local" && firstBinding ? (
                        <button
                          type="button"
                          disabled={Boolean(recheckingLocal)}
                          title={lockHint || "重新检测远端地址以解锁跨主机绑定"}
                          aria-label={`重新检测 ${repo.name} 远端地址`}
                          onClick={() => onVerify(repo, firstBinding)}
                          className="inline-flex h-6 shrink-0 items-center justify-center gap-1 rounded-[6px] px-2 text-[11.5px] text-ink-3 transition-colors hover:bg-surface hover:text-ink disabled:opacity-50 sm:w-6 sm:px-0"
                        >
                          {recheckingLocal ? (
                            <Loader2 className="h-3 w-3 animate-spin" />
                          ) : (
                            <RefreshCw className="h-3 w-3" />
                          )}
                          <span className="whitespace-nowrap sm:hidden">重新检测</span>
                        </button>
                      ) : (
                        <span aria-hidden="true" className="hidden h-6 w-6 shrink-0 sm:inline-block" />
                      )}

                      <div className="relative hidden sm:block">
                        <button
                          type="button"
                          aria-label={`${repo.name} 更多操作`}
                          onClick={() => setOpenMenuKey(repoMenuOpen ? null : repoMenuKey)}
                          className="inline-flex h-6 w-6 items-center justify-center rounded-md text-ink-3 opacity-60 transition-opacity group-hover:opacity-100 hover:bg-surface hover:text-ink focus:opacity-100"
                        >
                          <MoreHorizontal className="h-3.5 w-3.5" />
                        </button>
                        {repoMenuOpen && (
                          <div className="absolute top-7 right-0 z-30 w-44 rounded-xl bg-surface p-1 shadow-overlay">
                            <GlideMenu>
                              <button
                                type="button"
                                data-menu-row
                                onClick={() => {
                                  setOpenMenuKey(null);
                                  onOpenDetail(repo);
                                }}
                                className="relative z-10 flex w-full items-center gap-2 px-2.5 py-1.5 text-left text-[12.5px] text-ink"
                              >
                                <Info className="h-3.5 w-3.5 text-ink-3" />
                                详情与主机绑定
                              </button>
                              {canAddHost && (
                                <button
                                  type="button"
                                  data-menu-row
                                  onClick={() => {
                                    setOpenMenuKey(null);
                                    onOpenBind(repo);
                                  }}
                                  className="relative z-10 flex w-full items-center gap-2 px-2.5 py-1.5 text-left text-[12.5px] text-ink"
                                >
                                  <Plus className="h-3.5 w-3.5 text-ink-3" />
                                  绑定其他主机
                                </button>
                              )}
                              {cat === "git_local" && firstBinding && (
                                <button
                                  type="button"
                                  data-menu-row
                                  disabled={Boolean(recheckingLocal)}
                                  onClick={() => {
                                    setOpenMenuKey(null);
                                    onVerify(repo, firstBinding);
                                  }}
                                  className="relative z-10 flex w-full items-center gap-2 px-2.5 py-1.5 text-left text-[12.5px] text-ink disabled:opacity-45"
                                >
                                  <RefreshCw className="h-3.5 w-3.5 text-ink-3" />
                                  重新检测远端
                                </button>
                              )}
                              <div className="my-1 h-px bg-line-soft" />
                              <button
                                type="button"
                                data-menu-row
                                disabled={!canDelete}
                                title={canDelete ? "删除该目录或仓库" : "仍被项目关联，请先解除关联"}
                                onClick={() => {
                                  setOpenMenuKey(null);
                                  onRequestDelete(repo);
                                }}
                                className="relative z-10 flex w-full items-center gap-2 px-2.5 py-1.5 text-left text-[12.5px] text-red-600 disabled:cursor-not-allowed disabled:opacity-45 dark:text-red-400"
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                                {canDelete ? "删除记录" : "需先解除项目关联"}
                              </button>
                            </GlideMenu>
                          </div>
                        )}
                      </div>
                    </div>
                  </div>

                  {/* Mobile inline overflow dropdown */}
                  {repoMenuOpen && (
                    <div className="relative sm:hidden">
                      <div className="flex flex-wrap items-center gap-1.5 pl-12 pt-0.5 text-[12px]">
                        <button
                          type="button"
                          onClick={() => {
                            setOpenMenuKey(null);
                            onOpenDetail(repo);
                          }}
                          className="rounded-[6px] bg-inset px-2 py-1 text-ink-2"
                        >
                          详情与主机绑定
                        </button>
                        {canAddHost && (
                          <button
                            type="button"
                            onClick={() => {
                              setOpenMenuKey(null);
                              onOpenBind(repo);
                            }}
                            className="rounded-[6px] bg-inset px-2 py-1 text-ink-2"
                          >
                            绑定其他主机
                          </button>
                        )}
                        <button
                          type="button"
                          disabled={!canDelete}
                          onClick={() => {
                            setOpenMenuKey(null);
                            onRequestDelete(repo);
                          }}
                          className="rounded-[6px] bg-inset px-2 py-1 text-red-600 disabled:opacity-45 dark:text-red-400"
                        >
                          {canDelete ? "删除记录" : "需先解除项目关联"}
                        </button>
                      </div>
                    </div>
                  )}

                  {/* Only expand abnormal bindings inline so healthy rows stay compact */}
                  {abnormalBindings.length > 0 && (
                    <div className="flex flex-col gap-1 pl-12 pt-0.5">
                      {abnormalBindings.map((b) => {
                        const meta = repoVerifyMeta(b.verify_status);
                        const nodeName = resolveNodeDisplayName(b.node_id, nodeMap);
                        const busy = verifyingKey === `${repo.id}:${b.node_id}`;
                        const detail = b.last_error ? humanizeGitError(b.last_error) : meta.label;
                        return (
                          <div
                            key={b.id}
                            className="flex items-center justify-between gap-2 text-[11.5px]"
                          >
                            <button
                              type="button"
                              onClick={() => onOpenDetail(repo)}
                              className={`flex min-w-0 items-center gap-1.5 text-left hover:underline ${
                                b.verify_status === "failed"
                                  ? "text-[var(--red)]"
                                  : "text-[var(--orange)]"
                              }`}
                            >
                              <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${meta.dotClass}`} />
                              <span className="truncate">
                                {nodeName}：{detail}
                              </span>
                            </button>
                            {meta.needsRecheck && (
                              <Button
                                type="button"
                                variant="secondary"
                                size="xs"
                                disabled={busy}
                                className="h-6 shrink-0 px-2 text-[11.5px]"
                                onClick={() => onVerify(repo, b)}
                              >
                                {busy ? <Loader2 className="h-3 w-3 animate-spin" /> : "重检"}
                              </Button>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
}
