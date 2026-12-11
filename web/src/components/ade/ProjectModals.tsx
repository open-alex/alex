import { useEffect, useMemo, useState, type FormEvent } from "react";
import { Check, Loader2, Lock, X } from "lucide-react";
import {
  api,
  type NodeDTO,
  type ProjectDTO,
  type ProjectMutationResponse,
  type ProjectNodePolicyMode,
  type RepositoryDTO,
  type SpaceDTO,
} from "../../api/client";
import {
  computePreviewDerivedNodes,
  deriveSlugFromRemoteOrPath,
  resolveNodeDisplayName,
  summarizeRepoLocation,
  validateEntitySlug,
} from "../../lib/topology";
import { Button } from "../beautifui/Button";
import { NodeIcon } from "./NodeIcon";
import { RepoKindIcon } from "./RepoKindIcon";
import { SlidingTabs, type SlidingTabItem } from "./SlidingTabs";

const POLICY_ITEMS: readonly SlidingTabItem<ProjectNodePolicyMode>[] = [
  { id: "inherit", label: "继承空间" },
  { id: "all", label: "全部节点" },
  { id: "explicit", label: "仅指定节点" },
];

interface ProjectEditorModalProps {
  open: boolean;
  space: SpaceDTO;
  nodes: NodeDTO[];
  repositories?: RepositoryDTO[];
  project?: ProjectDTO | null;
  onClose: () => void;
  onSaved: (res: ProjectMutationResponse, isEdit: boolean) => Promise<void> | void;
}

export function ProjectEditorModal({
  open,
  space,
  nodes,
  repositories = [],
  project,
  onClose,
  onSaved,
}: ProjectEditorModalProps) {
  const isEdit = Boolean(project);
  const [title, setTitle] = useState("");
  const [slug, setSlug] = useState("");
  const [slugTouched, setSlugTouched] = useState(false);
  const [description, setDescription] = useState("");
  const [mode, setMode] = useState<ProjectNodePolicyMode>("inherit");
  const [explicitIds, setExplicitIds] = useState<string[]>([]);
  const [selectedRepoIds, setSelectedRepoIds] = useState<string[]>([]);
  const [primaryRepoId, setPrimaryRepoId] = useState<string>("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const nodeMap = useMemo(() => new Map(nodes.map((n) => [n.id, n])), [nodes]);
  const repoMap = useMemo(() => new Map(repositories.map((r) => [r.id, r])), [repositories]);

  useEffect(() => {
    if (!open) return;
    setTitle(project?.title ?? "");
    setSlug(project?.slug ?? "");
    setSlugTouched(Boolean(project));
    setDescription(project?.description ?? "");
    setMode(project?.node_policy_mode ?? "inherit");
    setExplicitIds(project?.node_binding.explicit_node_ids ?? []);
    setSelectedRepoIds([]);
    setPrimaryRepoId("");
    setSaving(false);
    setError(null);
  }, [open, project]);

  const previewDerived = useMemo(() => {
    if (isEdit) return [];
    const candidateIds: string[] = [];
    if (mode === "all") candidateIds.push(...nodes.map((n) => n.id));
    if (mode === "explicit") candidateIds.push(...explicitIds);
    for (const rid of selectedRepoIds) {
      const repo = repoMap.get(rid);
      if (repo) candidateIds.push(...repo.bindings.map((b) => b.node_id));
    }
    return computePreviewDerivedNodes(space, candidateIds);
  }, [isEdit, mode, space, nodes, explicitIds, selectedRepoIds, repoMap]);

  if (!open) return null;

  const toggleNode = (id: string) => {
    setExplicitIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  const toggleInitialRepo = (id: string) => {
    setSelectedRepoIds((prev) => {
      if (prev.includes(id)) {
        const next = prev.filter((x) => x !== id);
        if (primaryRepoId === id) {
          setPrimaryRepoId(next[0] ?? "");
        }
        return next;
      }
      const next = [...prev, id];
      if (!primaryRepoId) {
        setPrimaryRepoId(id);
      }
      return next;
    });
  };

  const handleSubmit = async (ev: FormEvent) => {
    ev.preventDefault();
    setError(null);
    const cleanTitle = title.trim();
    if (!cleanTitle) {
      setError("请输入项目名称。");
      return;
    }
    if (!isEdit) {
      const sErr = validateEntitySlug(slug, "项目标识");
      if (sErr) {
        setError(sErr);
        return;
      }
    }
    setSaving(true);
    try {
      const res =
        isEdit && project
          ? await api.updateProject(project.id, {
              title: cleanTitle,
              description: description.trim(),
            })
          : await api.createProject(space.id, {
              slug: slug.trim(),
              title: cleanTitle,
              description: description.trim(),
              node_policy_mode: mode,
              explicit_node_ids: mode === "explicit" ? explicitIds : undefined,
              initial_repositories:
                selectedRepoIds.length > 0
                  ? selectedRepoIds.map((rid) => ({
                      repository_id: rid,
                      is_primary: rid === (primaryRepoId || selectedRepoIds[0]),
                    }))
                  : undefined,
            });
      await onSaved(res, isEdit);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "保存项目失败");
    } finally {
      setSaving(false);
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/35 p-4 backdrop-blur-[6px] dark:bg-black/60"
      onMouseDown={(ev) => {
        if (ev.target === ev.currentTarget && !saving) onClose();
      }}
    >
      <form
        onSubmit={handleSubmit}
        role="dialog"
        aria-modal="true"
        className="flex max-h-[90vh] w-full max-w-[510px] flex-col overflow-hidden rounded-[20px] bg-surface shadow-overlay"
      >
        <div className="flex items-start justify-between gap-3 px-6 pt-5.5">
          <div>
            <h2 className="text-[16px] font-semibold tracking-tight text-ink">
              {isEdit ? "编辑项目" : "新建项目"}
            </h2>
            <p className="mt-1 text-[12.5px] text-ink-3">归属空间「{space.name}」。</p>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="关闭"
            className="inline-flex h-7 w-7 items-center justify-center rounded-lg text-ink-3 hover:bg-hover hover:text-ink"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="flex flex-1 flex-col gap-4 overflow-y-auto px-6 py-5">
          <div className="flex flex-col gap-1.5">
            <label htmlFor="proj-title" className="text-[12px] font-medium text-ink-2">
              项目名称
            </label>
            <input
              id="proj-title"
              type="text"
              value={title}
              onChange={(ev) => {
                setTitle(ev.target.value);
                if (!slugTouched && !isEdit) {
                  const candidate = deriveSlugFromRemoteOrPath(ev.target.value);
                  if (candidate) setSlug(candidate);
                }
              }}
              placeholder="例如 智能检索平台"
              className="h-9 w-full rounded-[10px] bg-field px-3 text-[13px] text-ink shadow-[inset_0_0_0_1px_var(--line)] outline-none placeholder:text-ink-3"
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <label htmlFor="proj-slug" className="text-[12px] font-medium text-ink-2">
              项目标识（不可变）
            </label>
            <input
              id="proj-slug"
              type="text"
              value={slug}
              disabled={isEdit}
              onChange={(ev) => {
                setSlug(ev.target.value.toLowerCase());
                setSlugTouched(true);
              }}
              placeholder="例如 search-platform"
              className="h-9 w-full rounded-[10px] bg-field px-3 font-mono text-[12.5px] text-ink shadow-[inset_0_0_0_1px_var(--line)] outline-none placeholder:font-sans placeholder:text-ink-3 disabled:opacity-60"
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <label htmlFor="proj-desc" className="text-[12px] font-medium text-ink-2">
              简介（可选）
            </label>
            <textarea
              id="proj-desc"
              rows={2}
              value={description}
              onChange={(ev) => setDescription(ev.target.value)}
              placeholder="简要说明项目目标或覆盖的服务边界…"
              className="w-full resize-none rounded-[10px] bg-field px-3 py-2 text-[13px] text-ink shadow-[inset_0_0_0_1px_var(--line)] outline-none placeholder:text-ink-3"
            />
          </div>

          {!isEdit && (
            <div className="flex flex-col gap-2">
              <span className="text-[12px] font-medium text-ink-2">执行主机策略</span>
              <SlidingTabs
                items={POLICY_ITEMS}
                value={mode}
                onChange={setMode}
                variant="segmented"
                className="w-fit p-0.5 [&>button]:h-7 [&>button]:px-3 [&>button]:text-[12px]"
                ariaLabel="项目主机策略"
              />
              {mode === "explicit" && (
                <div className="flex flex-wrap gap-2 pt-1">
                  {nodes.map((n) => {
                    const checked = explicitIds.includes(n.id);
                    return (
                      <button
                        key={n.id}
                        type="button"
                        onClick={() => toggleNode(n.id)}
                        className={`inline-flex h-8 items-center gap-2 rounded-[10px] px-3 text-[12.5px] transition-colors ${
                          checked
                            ? "bg-[var(--green-tint)] font-medium text-ink shadow-[inset_0_0_0_1px_color-mix(in_oklch,var(--green)_30%,transparent)]"
                            : "bg-inset text-ink-2 shadow-[inset_0_0_0_1px_var(--line)] hover:text-ink"
                        }`}
                      >
                        <NodeIcon
                          node={n}
                          size={14}
                          status={n.state === "online" ? "online" : "offline"}
                          ringClassName="ring-inset"
                        />
                        <span>{n.name || n.id}</span>
                      </button>
                    );
                  })}
                </div>
              )}
            </div>
          )}

          {!isEdit && (
            <div className="flex flex-col gap-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-[12px] font-medium text-ink-2">
                  关联目录与仓库（可选）
                </span>
                {selectedRepoIds.length > 0 && (
                  <span className="text-[11px] text-ink-3 tabular-nums">
                    已选 {selectedRepoIds.length} 项
                  </span>
                )}
              </div>
              {repositories.length === 0 ? (
                <p className="text-[12px] text-ink-3">
                  当前空间暂无目录或仓库，创建后可从项目卡片或「目录与仓库」添加。
                </p>
              ) : (
                <div className="max-h-44 space-y-1 overflow-y-auto rounded-[12px] bg-inset p-1.5">
                  {repositories.map((repo) => {
                    const checked = selectedRepoIds.includes(repo.id);
                    const isPrim = checked && (primaryRepoId || selectedRepoIds[0]) === repo.id;
                    const loc = summarizeRepoLocation(repo, repo.bindings);
                    return (
                      <div
                        key={repo.id}
                        className={`flex items-center gap-2 rounded-[8px] px-2 py-1.5 transition-colors ${
                          checked ? "bg-surface shadow-hairline" : "hover:bg-hover"
                        }`}
                      >
                        <button
                          type="button"
                          onClick={() => toggleInitialRepo(repo.id)}
                          className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
                        >
                          <span
                            className={`inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-[5px] border transition-colors ${
                              checked
                                ? "border-ink bg-ink text-canvas"
                                : "border-line-strong bg-surface"
                            }`}
                          >
                            {checked && <Check className="h-2.5 w-2.5 stroke-[2.5]" />}
                          </span>
                          <RepoKindIcon vcsType={repo.vcs_type} tile="sm" />
                          <div className="min-w-0 flex-1">
                            <div className="truncate text-[12.5px] font-medium text-ink">
                              {repo.name || repo.slug}
                            </div>
                            <div
                              title={loc.fullTitle}
                              className="truncate font-mono text-[11px] text-ink-3"
                            >
                              {loc.primary}
                              {loc.extraLocalCount > 0 ? ` +${loc.extraLocalCount}` : ""}
                              {loc.secondary ? ` · ${loc.secondary}` : ""}
                            </div>
                          </div>
                        </button>
                        <div className="flex shrink-0 items-center gap-1">
                          {checked && (
                            <button
                              type="button"
                              onClick={() => setPrimaryRepoId(repo.id)}
                              className={`rounded-[5px] px-1.5 py-0.5 text-[10.5px] font-medium transition-colors ${
                                isPrim
                                  ? "bg-[var(--accent-tint)] text-[var(--accent-ink)]"
                                  : "text-ink-3 hover:bg-hover hover:text-ink"
                              }`}
                            >
                              {isPrim ? "主仓" : "设为主仓"}
                            </button>
                          )}
                          {repo.bindings.slice(0, 2).map((b) => (
                            <NodeIcon
                              key={b.id}
                              node={nodeMap.get(b.node_id)}
                              nodeId={b.node_id}
                              size={11.5}
                              tile="xs"
                            />
                          ))}
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          )}

          {error && (
            <div className="rounded-xl bg-[var(--red-tint)] px-3.5 py-2.5 text-[12.5px] text-red-700 dark:text-red-300">
              {error}
            </div>
          )}
        </div>

        <div className="flex items-center justify-between gap-3 border-t border-line-soft px-6 py-3.5">
          <div className="min-w-0 flex-1 text-[12px]">
            {previewDerived.length > 0 && (
              <span className="truncate text-amber-700 dark:text-amber-300">
                将为空间派生 {previewDerived.map((id) => resolveNodeDisplayName(id, nodeMap)).join("、")}
              </span>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button type="button" variant="secondary" size="sm" disabled={saving} onClick={onClose}>
              取消
            </Button>
            <Button type="submit" variant="primary" size="sm" disabled={saving}>
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {isEdit ? "保存" : "创建项目"}
            </Button>
          </div>
        </div>
      </form>
    </div>
  );
}

interface ProjectNodePolicyModalProps {
  open: boolean;
  space: SpaceDTO;
  project: ProjectDTO | null;
  nodes: NodeDTO[];
  onClose: () => void;
  onSaved: (res: ProjectMutationResponse) => Promise<void> | void;
}

export function ProjectNodePolicyModal({
  open,
  space,
  project,
  nodes,
  onClose,
  onSaved,
}: ProjectNodePolicyModalProps) {
  const [mode, setMode] = useState<ProjectNodePolicyMode>("inherit");
  const [explicitIds, setExplicitIds] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const nodeMap = useMemo(() => new Map(nodes.map((n) => [n.id, n])), [nodes]);

  useEffect(() => {
    if (!open || !project) return;
    setMode(project.node_policy_mode);
    setExplicitIds(project.node_binding.explicit_node_ids);
    setSaving(false);
    setError(null);
  }, [open, project]);

  const previewDerived = useMemo(() => {
    if (mode === "all") return computePreviewDerivedNodes(space, nodes.map((n) => n.id));
    if (mode === "explicit") return computePreviewDerivedNodes(space, explicitIds);
    return [];
  }, [mode, space, nodes, explicitIds]);

  if (!open || !project) return null;

  const derivedSet = new Set(project.node_binding.derived_node_ids);

  const toggleNode = (id: string) => {
    setExplicitIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  const handleSubmit = async (ev: FormEvent) => {
    ev.preventDefault();
    setError(null);
    setSaving(true);
    try {
      const res = await api.updateProjectNodePolicy(project.id, {
        node_policy_mode: mode,
        explicit_node_ids: explicitIds,
      });
      await onSaved(res);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "更新节点策略失败");
    } finally {
      setSaving(false);
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/35 p-4 backdrop-blur-[6px] dark:bg-black/60"
      onMouseDown={(ev) => {
        if (ev.target === ev.currentTarget && !saving) onClose();
      }}
    >
      <form
        onSubmit={handleSubmit}
        role="dialog"
        aria-modal="true"
        className="flex max-h-[90vh] w-full max-w-[510px] flex-col overflow-hidden rounded-[20px] bg-surface shadow-overlay"
      >
        <div className="flex items-start justify-between gap-3 px-6 pt-5.5">
          <div>
            <h2 className="text-[16px] font-semibold tracking-tight text-ink">
              主机策略 · {project.title}
            </h2>
            <p className="mt-1 text-[12.5px] text-ink-3">
              项目有效主机始终包含已关联仓库绑定的全部主机。
            </p>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="关闭"
            className="inline-flex h-7 w-7 items-center justify-center rounded-lg text-ink-3 hover:bg-hover hover:text-ink"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="flex flex-col gap-4 px-6 py-5">
          <SlidingTabs
            items={POLICY_ITEMS}
            value={mode}
            onChange={setMode}
            variant="segmented"
            className="w-fit p-0.5 [&>button]:h-7 [&>button]:px-3 [&>button]:text-[12.5px]"
            ariaLabel="项目主机策略"
          />

          {mode === "explicit" && (
            <div className="flex flex-wrap gap-2">
              {nodes.map((n) => {
                const checked = explicitIds.includes(n.id);
                const isDerived = derivedSet.has(n.id);
                return (
                  <button
                    key={n.id}
                    type="button"
                    onClick={() => toggleNode(n.id)}
                    className={`inline-flex h-9 items-center gap-2 rounded-[11px] px-3 text-[13px] transition-colors ${
                      checked
                        ? "bg-[var(--green-tint)] font-medium text-ink shadow-[inset_0_0_0_1px_color-mix(in_oklch,var(--green)_28%,transparent)]"
                        : isDerived
                          ? "border border-dashed border-amber-500/45 bg-[var(--orange-tint)] text-ink"
                          : "bg-inset text-ink-2 shadow-[inset_0_0_0_1px_var(--line)] hover:text-ink"
                    }`}
                  >
                    {isDerived && !checked ? (
                      <Lock className="h-3.5 w-3.5 text-amber-600 dark:text-amber-400" />
                    ) : null}
                    <NodeIcon
                      node={n}
                      size={14}
                      status={n.state === "online" ? "online" : "offline"}
                      ringClassName="ring-inset"
                    />
                    <span>{n.name || n.id}</span>
                  </button>
                );
              })}
            </div>
          )}

          {mode !== "explicit" && (
            <p className="text-[12.5px] text-ink-2">
              {mode === "inherit"
                ? `继承空间「${space.name}」的声明范围；若关联了其他主机上的仓库，将自动并入有效集合。`
                : "允许本项目在全部已接入主机上运行；若空间为指定节点且未锁边界，将自动向上扩展。"}
            </p>
          )}

          {error && (
            <div className="rounded-xl bg-[var(--red-tint)] px-3.5 py-2.5 text-[12.5px] text-red-700 dark:text-red-300">
              {error}
            </div>
          )}
        </div>

        <div className="flex items-center justify-between gap-3 border-t border-line-soft px-6 py-3.5">
          <div className="min-w-0 flex-1 text-[12px]">
            {previewDerived.length > 0 && (
              <span className="truncate text-amber-700 dark:text-amber-300">
                将为空间派生 {previewDerived.map((id) => resolveNodeDisplayName(id, nodeMap)).join("、")}
              </span>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button type="button" variant="secondary" size="sm" disabled={saving} onClick={onClose}>
              取消
            </Button>
            <Button type="submit" variant="primary" size="sm" disabled={saving}>
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              保存策略
            </Button>
          </div>
        </div>
      </form>
    </div>
  );
}


