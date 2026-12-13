import { useEffect, useMemo, useRef, useState } from "react";
import {
  Archive,
  ArchiveRestore,
  FolderGit2,
  Link2,
  Lock,
  MoreHorizontal,
  Pencil,
  Plus,
  SlidersHorizontal,
  Trash2,
  Unlink,
} from "lucide-react";
import type { NodeDTO, ProjectDTO, RepositoryDTO, RepoVerifyStatus } from "../../api/client";
import {
  formatBindingEffectivePath,
  projectPolicyLabel,
  repoKindCategory,
  repoMountLabel,
  resolveNodeDisplayName,
  summarizeRepoLocation,
} from "../../lib/topology";
import { Button } from "../beautifui/Button";
import GlideMenu from "../beautifui/GlideMenu";
import { NodeIcon, type NodeIconStatus } from "./NodeIcon";
import { RepoKindIcon } from "./RepoKindIcon";

interface SpaceProjectsTabProps {
  projects: ProjectDTO[];
  repositories: RepositoryDTO[];
  nodes: NodeDTO[];
  loading: boolean;
  highlightedProjectId: string | null;
  includeArchived: boolean;
  onToggleArchived: (next: boolean) => void;
  onCreateProject: () => void;
  onEditProject: (project: ProjectDTO) => void;
  onEditPolicy: (project: ProjectDTO) => void;
  onLinkRepo: (project: ProjectDTO) => void;
  onRegisterAndLinkRepo: (project: ProjectDTO) => void;
  onUnlinkRepo: (project: ProjectDTO, repoId: string, alias: string) => void;
  onToggleProjectArchive: (project: ProjectDTO) => void;
  onDeleteProject: (project: ProjectDTO) => void;
  onJumpToRepo: (repoId: string) => void;
}

function bindingIconStatus(verifyStatus: RepoVerifyStatus): NodeIconStatus {
  switch (verifyStatus) {
    case "ok_rw":
    case "ok_ro":
      return "online";
    case "pending":
    case "stale":
      return "warn";
    case "failed":
      return "err";
  }
}

export function SpaceProjectsTab({
  projects,
  repositories,
  nodes,
  loading,
  highlightedProjectId,
  includeArchived,
  onToggleArchived,
  onCreateProject,
  onEditProject,
  onEditPolicy,
  onLinkRepo,
  onRegisterAndLinkRepo,
  onUnlinkRepo,
  onToggleProjectArchive,
  onDeleteProject,
  onJumpToRepo,
}: SpaceProjectsTabProps) {
  const [openMenuId, setOpenMenuId] = useState<string | null>(null);
  const [repositorySearch, setRepositorySearch] = useState("");
  const [unfolded, toggle] = useState<Record<string,boolean>>({});
  const term = repositorySearch.trim().toLowerCase();
  const matches = (p:ProjectDTO) => p.repositories.filter(item =>
    [item.alias, item.repository.slug, item.repository.name, item.repository.default_branch, item.repository.normalized_remote].some(v=>v?.toLowerCase().includes(term))
  );
  const shown = term ? projects.filter(p=>[p.title,p.slug].some(x=>x.toLowerCase().includes(term)) || matches(p).length) : projects;
  const menuRef = useRef<HTMLDivElement>(null);
  const nodeMap = useMemo(() => new Map(nodes.map((n) => [n.id, n])), [nodes]);

  useEffect(() => {
    if (!openMenuId) return;
    const onDown = (ev: MouseEvent) => {
      if (menuRef.current && !menuRef.current.contains(ev.target as Node)) {
        setOpenMenuId(null);
      }
    };
    window.addEventListener("mousedown", onDown);
    return () => window.removeEventListener("mousedown", onDown);
  }, [openMenuId]);

  if (loading && projects.length === 0) {
    return (
      <div className="rounded-2xl bg-surface px-6 py-10 text-center text-[13px] text-ink-3 shadow-card">
        正在加载项目…
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-[12.5px] text-ink-3">
          同一空间内的目录与仓库可按不同目录别名复用到多个项目。
        </span>
        <label className="inline-flex cursor-pointer items-center gap-1.5 text-[12px] text-ink-3 hover:text-ink-2">
          <input
            type="checkbox"
            checked={includeArchived}
            onChange={(ev) => onToggleArchived(ev.target.checked)}
            className="h-3.5 w-3.5 accent-ink"
          />
          <span>含已归档</span>
        </label>
      </div>

      {projects.length>0 && <div className="flex flex-wrap items-center gap-2">
        <input type="search" aria-label="搜索项目和仓库" className="min-w-0 flex-1 rounded-lg border border-line bg-surface px-3 py-2 text-sm" placeholder="搜索项目、仓库、别名或分支" value={repositorySearch} onChange={e=>setRepositorySearch(e.target.value)} />
        <button className="text-sm text-ink-2" disabled={!!term} onClick={()=>toggle(Object.fromEntries(shown.map(p=>[p.id,false])))}>全部收起</button>
        {term && <button onClick={()=>setRepositorySearch("")}>清除搜索</button>}
      </div>}
      {!shown.length && term && <p role="status">没有匹配的项目或仓库</p>}
      {projects.length === 0 ? (
        <div className="flex flex-col items-center gap-3 rounded-2xl bg-surface px-6 py-12 text-center shadow-card">
          <FolderGit2 className="h-6 w-6 text-ink-3" strokeWidth={1.5} />
          <div>
            <p className="text-[13.5px] font-medium text-ink">还没有项目</p>
            <p className="mt-1 text-[12.5px] text-ink-3">
              创建项目以组织多个代码仓库、统一执行主机策略与默认标签约束。
            </p>
          </div>
          <Button type="button" variant="primary" size="sm" onClick={onCreateProject}>
            <Plus className="h-3.5 w-3.5" />
            新建项目
          </Button>
        </div>
      ) : (
        <div className="flex flex-col gap-3.5">
          {shown.map((p) => {
            const matching = term ? matches(p) : p.repositories;
            const items = matching.length ? matching : p.repositories;
            const isOpen = !!term || (unfolded[p.id] ?? (p.repositories.length<=3 || highlightedProjectId===p.id));
            const archived = p.status === "archived";
            const highlighted = highlightedProjectId === p.id;
            const linkedIds = new Set(p.repositories.map((r) => r.repository_id));
            const availableCount = repositories.reduce(
              (acc, r) => (linkedIds.has(r.id) ? acc : acc + 1),
              0,
            );
            const derivedNames = p.node_binding.derived_node_ids.map((id) =>
              resolveNodeDisplayName(id, nodeMap),
            );
            const menuOpen = openMenuId === p.id;
            return (
              <div
                key={p.id}
                id={`project-entry-${p.id}`}
                className={`ade-lift flex flex-col gap-2.5 px-4 pt-4 pb-3 transition-colors sm:px-5 ${archived ? "opacity-60" : ""} ${
                  highlighted ? "ring-2 ring-[var(--accent)] bg-[var(--accent-tint)]/35" : ""
                }`}
              >
                <div className="flex items-start justify-between gap-3">
                  <div className="flex min-w-0 flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
                    <h3 className="text-[14.5px] font-semibold tracking-tight text-ink">
                      {p.title}
                    </h3>
                    <span className="font-mono text-[12px] text-ink-3">{p.slug}</span>
                  </div>

                  <div className="flex shrink-0 items-center gap-2 text-[12px] text-ink-3">
                    {archived ? (
                      <>
                        <span className="hidden sm:inline">已归档 · 不抬升空间节点</span>
                        <span className="sm:hidden">已归档</span>
                        <button
                          type="button"
                          onClick={() => onToggleProjectArchive(p)}
                          className="ml-1 font-medium text-ink hover:underline"
                        >
                          恢复
                        </button>
                      </>
                    ) : (
                      <>
                        <span className="hidden rounded-[5px] bg-inset px-1.5 py-0.5 text-[11px] font-medium text-ink-2 sm:inline">
                          {projectPolicyLabel(p.node_policy_mode)}
                        </span>
                        {derivedNames.length > 0 && (
                          <span className="hidden items-center gap-1 rounded-[5px] bg-[var(--orange-tint)] px-1.5 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300 md:inline-flex">
                            <Lock className="h-2.5 w-2.5" />
                            <span>派生 {derivedNames.join("、")}</span>
                          </span>
                        )}
                      </>
                    )}

                    <div className="relative" ref={menuOpen ? menuRef : undefined}>
                      <button
                        type="button"
                        aria-label={`${p.title} 更多操作`}
                        onClick={() => setOpenMenuId(menuOpen ? null : p.id)}
                        className="inline-flex h-7 w-7 items-center justify-center rounded-lg text-ink-2 opacity-65 transition-opacity hover:bg-hover hover:opacity-100"
                      >
                        <MoreHorizontal className="h-4 w-4" />
                      </button>
                      {menuOpen && (
                        <div className="absolute top-8 right-0 z-30 w-44 rounded-xl bg-surface p-1 shadow-overlay">
                          <GlideMenu>
                            <button
                              type="button"
                              data-menu-row
                              onClick={() => {
                                setOpenMenuId(null);
                                onLinkRepo(p);
                              }}
                              className="relative z-10 flex w-full items-center gap-2 px-2.5 py-1.5 text-left text-[12.5px] text-ink"
                            >
                              <Link2 className="h-3.5 w-3.5 text-ink-3" />
                              关联空间已有
                            </button>
                            <button
                              type="button"
                              data-menu-row
                              onClick={() => {
                                setOpenMenuId(null);
                                onRegisterAndLinkRepo(p);
                              }}
                              className="relative z-10 flex w-full items-center gap-2 px-2.5 py-1.5 text-left text-[12.5px] text-ink"
                            >
                              <Plus className="h-3.5 w-3.5 text-ink-3" />
                              添加目录或仓库
                            </button>
                            <button
                              type="button"
                              data-menu-row
                              onClick={() => {
                                setOpenMenuId(null);
                                onEditPolicy(p);
                              }}
                              className="relative z-10 flex w-full items-center gap-2 px-2.5 py-1.5 text-left text-[12.5px] text-ink"
                            >
                              <SlidersHorizontal className="h-3.5 w-3.5 text-ink-3" />
                              主机策略
                            </button>
                            <button
                              type="button"
                              data-menu-row
                              onClick={() => {
                                setOpenMenuId(null);
                                onEditProject(p);
                              }}
                              className="relative z-10 flex w-full items-center gap-2 px-2.5 py-1.5 text-left text-[12.5px] text-ink"
                            >
                              <Pencil className="h-3.5 w-3.5 text-ink-3" />
                              编辑信息
                            </button>
                            <div className="my-1 h-px bg-line-soft" />
                            <button
                              type="button"
                              data-menu-row
                              onClick={() => {
                                setOpenMenuId(null);
                                onToggleProjectArchive(p);
                              }}
                              className="relative z-10 flex w-full items-center gap-2 px-2.5 py-1.5 text-left text-[12.5px] text-ink"
                            >
                              {archived ? (
                                <ArchiveRestore className="h-3.5 w-3.5 text-ink-3" />
                              ) : (
                                <Archive className="h-3.5 w-3.5 text-ink-3" />
                              )}
                              {archived ? "恢复活跃" : "归档项目"}
                            </button>
                            <button
                              type="button"
                              data-menu-row
                              onClick={() => {
                                setOpenMenuId(null);
                                onDeleteProject(p);
                              }}
                              className="relative z-10 flex w-full items-center gap-2 px-2.5 py-1.5 text-left text-[12.5px] text-red-600 dark:text-red-400"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                              删除项目
                            </button>
                          </GlideMenu>
                        </div>
                      )}
                    </div>
                  </div>
                </div>

                {p.description && (
                  <p className="-mt-1 max-w-[62ch] text-[13px] leading-relaxed text-ink-2">
                    {p.description}
                  </p>
                )}

                {p.repositories.length > 0 && (
                  <div>
                    <button type="button" className="text-[13px] font-medium text-ink-2" disabled={!!term} aria-expanded={isOpen} onClick={()=>toggle(v=>({...v,[p.id]:!isOpen}))}>
                      {isOpen?"▾":"▸"} 关联仓库与目录 · {term && items.length!==p.repositories.length ? items.length+" / " : ""}{p.repositories.length}
                    </button>
                    {isOpen && <div className="-mx-2.5 flex flex-col divide-y divide-line-soft">
                    {items.map((item) => {
                      const cat = repoKindCategory(item.repository);
                      const loc = summarizeRepoLocation(item.repository, item.bindings);
                      const kindDesc =
                        cat === "directory"
                          ? "普通目录 · 原目录写互斥"
                          : cat === "git_local"
                            ? `git（无远端）${item.repository.default_branch ? ` · ${item.repository.default_branch}` : ""}`
                            : `git${item.repository.default_branch ? ` · ${item.repository.default_branch}` : ""} · worktree`;
                      return (
                        <div
                          key={item.repository_id}
                          className="group flex flex-col gap-2 rounded-[8px] px-2.5 py-2.5 transition-colors hover:bg-hover sm:flex-row sm:items-center sm:justify-between sm:gap-3"
                        >
                          <button
                            type="button"
                            onClick={() => onJumpToRepo(item.repository_id)}
                            className="flex min-w-0 flex-1 items-center gap-3 text-left"
                          >
                            <RepoKindIcon vcsType={item.repository.vcs_type} tile="md" />
                            <div className="min-w-0 flex-1">
                              <div className="flex flex-wrap items-center gap-1.5">
                                <span className="truncate text-[13.5px] font-medium text-ink">
                                  {item.alias}
                                </span>
                                {item.is_primary && (
                                  <span className="rounded-[5px] bg-[var(--accent-tint)] px-1.5 py-0.5 text-[10.5px] font-medium text-[var(--accent-ink)]">
                                    主仓
                                  </span>
                                )}
                                {cat === "git_local" && (
                                  <span className="rounded-[5px] bg-inset px-1.5 py-0.5 text-[10.5px] font-medium text-ink-2">
                                    仅本机
                                  </span>
                                )}
                              </div>
                              <div
                                title={loc.fullTitle}
                                className="mt-0.5 flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11.8px] text-ink-3"
                              >
                                <span className="min-w-0 truncate font-mono">{loc.primary}</span>
                                {loc.extraLocalCount > 0 && (
                                  <span className="shrink-0 rounded-[4px] bg-inset px-1 py-px font-mono text-[10.5px] text-ink-2">
                                    +{loc.extraLocalCount}
                                  </span>
                                )}
                                {loc.secondary && (
                                  <>
                                    <span aria-hidden="true" className="hidden shrink-0 sm:inline">
                                      ·
                                    </span>
                                    <span className="hidden min-w-0 truncate font-mono sm:inline">
                                      {loc.secondary}
                                    </span>
                                  </>
                                )}
                                <span aria-hidden="true" className="hidden shrink-0 sm:inline">
                                  ·
                                </span>
                                <span className="shrink-0 whitespace-nowrap">{kindDesc}</span>
                              </div>
                            </div>
                          </button>

                          <div className="flex flex-wrap items-center gap-1.5 pl-12 sm:justify-end sm:pl-0">
                            {item.bindings.map((b) => {
                              const node = nodeMap.get(b.node_id);
                              const ok = b.verify_status === "ok_rw" || b.verify_status === "ok_ro";
                              const st = ok ? "none" : bindingIconStatus(b.verify_status);
                              const pathDisp = formatBindingEffectivePath(b);
                              const nodeName = resolveNodeDisplayName(b.node_id, nodeMap);
                              const tip = [nodeName, repoMountLabel(b.mount_mode), pathDisp.full]
                                .filter(Boolean)
                                .join(" · ");
                              return (
                                <span
                                  key={b.id}
                                  title={tip}
                                  className={`inline-flex h-6 items-center gap-1.5 rounded-[6px] bg-inset px-2 text-[11.5px] ${
                                    ok ? "text-ink-2" : "text-ink-3"
                                  }`}
                                >
                                  <NodeIcon
                                    node={node}
                                    nodeId={b.node_id}
                                    size={12.5}
                                    status={st}
                                    ringClassName="ring-[var(--inset)]"
                                  />
                                  <span className="whitespace-nowrap">
                                    {resolveNodeDisplayName(b.node_id, nodeMap)}
                                  </span>
                                </span>
                              );
                            })}
                            {!archived && (
                              <button
                                type="button"
                                title={`解除关联 ${item.alias}`}
                                aria-label={`解除关联 ${item.alias}`}
                                onClick={() => onUnlinkRepo(p, item.repository_id, item.alias)}
                                className="inline-flex h-6 w-6 items-center justify-center rounded-md text-ink-3 opacity-0 transition-opacity group-hover:opacity-100 hover:bg-surface hover:text-ink focus:opacity-100"
                              >
                                <Unlink className="h-3 w-3" />
                              </button>
                            )}
                          </div>
                        </div>
                      );
                    })}
                    </div>}
                  </div>
                )}

                {!archived && (
                  <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
                    {availableCount > 0 ? (
                      <>
                        <button
                          type="button"
                          onClick={() => onLinkRepo(p)}
                          className="inline-flex h-7 items-center gap-1.5 rounded-[7px] bg-inset px-2.5 text-[12px] font-medium text-ink shadow-[inset_0_0_0_1px_var(--line)] transition-colors hover:bg-hover-2"
                        >
                          <Link2 className="h-3.5 w-3.5 text-ink-2" />
                          <span>关联空间已有 ({availableCount})</span>
                        </button>
                        <button
                          type="button"
                          onClick={() => onRegisterAndLinkRepo(p)}
                          className="inline-flex h-7 items-center gap-1.5 rounded-[7px] px-2 text-[12px] font-medium text-ink-3 transition-colors hover:bg-hover hover:text-ink"
                        >
                          <Plus className="h-3.5 w-3.5" />
                          <span>新建目录或仓库</span>
                        </button>
                      </>
                    ) : (
                      <button
                        type="button"
                        onClick={() => onRegisterAndLinkRepo(p)}
                        className="-ml-1.5 inline-flex h-7 items-center gap-1.5 rounded-[7px] px-2 text-[12px] font-medium text-ink-3 transition-colors hover:bg-hover hover:text-ink"
                      >
                        <Plus className="h-3.5 w-3.5" />
                        <span>添加目录或仓库</span>
                      </button>
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
