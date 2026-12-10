import { useEffect, useMemo, useState, type FormEvent } from "react";
import { Loader2, Lock, Plus, X } from "lucide-react";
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
  validateEntitySlug,
} from "../../lib/topology";
import { Button } from "../beautifui/Button";
import { NodeIcon } from "./NodeIcon";
import { SlidingTabs, type SlidingTabItem } from "./SlidingTabs";

const POLICY_ITEMS: readonly SlidingTabItem<ProjectNodePolicyMode>[] = [
  { id: "inherit", label: "继承空间" },
  { id: "all", label: "全部节点" },
  { id: "explicit", label: "仅指定节点" },
];

const SELECT_BG = "ade-select-chevron";

interface ProjectEditorModalProps {
  open: boolean;
  space: SpaceDTO;
  nodes: NodeDTO[];
  project?: ProjectDTO | null;
  onClose: () => void;
  onSaved: (res: ProjectMutationResponse, isEdit: boolean) => Promise<void> | void;
}

export function ProjectEditorModal({
  open,
  space,
  nodes,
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
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const nodeMap = useMemo(() => new Map(nodes.map((n) => [n.id, n])), [nodes]);

  useEffect(() => {
    if (!open) return;
    setTitle(project?.title ?? "");
    setSlug(project?.slug ?? "");
    setSlugTouched(Boolean(project));
    setDescription(project?.description ?? "");
    setMode(project?.node_policy_mode ?? "inherit");
    setExplicitIds(project?.node_binding.explicit_node_ids ?? []);
    setSaving(false);
    setError(null);
  }, [open, project]);

  const previewDerived = useMemo(() => {
    if (isEdit) return [];
    if (mode === "all") return computePreviewDerivedNodes(space, nodes.map((n) => n.id));
    if (mode === "explicit") return computePreviewDerivedNodes(space, explicitIds);
    return [];
  }, [isEdit, mode, space, nodes, explicitIds]);

  if (!open) return null;

  const toggleNode = (id: string) => {
    setExplicitIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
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
        className="flex w-full max-w-[490px] flex-col overflow-hidden rounded-[20px] bg-surface shadow-overlay"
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

        <div className="flex flex-col gap-4 px-6 py-5">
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
        className="flex w-full max-w-[490px] flex-col overflow-hidden rounded-[20px] bg-surface shadow-overlay"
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

interface LinkRepoModalProps {
  open: boolean;
  project: ProjectDTO | null;
  repositories: RepositoryDTO[];
  onClose: () => void;
  onLinked: (res: ProjectMutationResponse) => Promise<void> | void;
  onCreateNewRepo: (projectId: string) => void;
}

export function LinkRepoModal({
  open,
  project,
  repositories,
  onClose,
  onLinked,
  onCreateNewRepo,
}: LinkRepoModalProps) {
  const available = useMemo(() => {
    if (!project) return [];
    const linked = new Set(project.repositories.map((r) => r.repository_id));
    return repositories.filter((r) => !linked.has(r.id));
  }, [project, repositories]);

  const [repoId, setRepoId] = useState("");
  const [alias, setAlias] = useState("");
  const [isPrimary, setIsPrimary] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    const first = available[0];
    setRepoId(first?.id ?? "");
    setAlias(first?.slug ?? "");
    setIsPrimary((project?.repositories.length ?? 0) === 0);
    setSaving(false);
    setError(null);
  }, [open, available, project]);

  if (!open || !project) return null;

  const handleSubmit = async (ev: FormEvent) => {
    ev.preventDefault();
    if (!repoId) return;
    setError(null);
    const cleanAlias = alias.trim();
    if (cleanAlias) {
      const err = validateEntitySlug(cleanAlias, "目录别名");
      if (err) {
        setError(err);
        return;
      }
    }
    setSaving(true);
    try {
      const res = await api.linkProjectRepository(project.id, {
        repository_id: repoId,
        alias: cleanAlias || undefined,
        is_primary: isPrimary,
      });
      await onLinked(res);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "关联仓库失败");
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
        className="flex w-full max-w-[460px] flex-col overflow-hidden rounded-[20px] bg-surface shadow-overlay"
      >
        <div className="flex items-start justify-between gap-3 px-6 pt-5.5">
          <div>
            <h2 className="text-[16px] font-semibold tracking-tight text-ink">
              关联代码仓库
            </h2>
            <p className="mt-1 text-[12.5px] text-ink-3">
              从当前空间仓库池选择并挂载到「{project.title}」。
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
          {available.length === 0 ? (
            <div className="rounded-xl bg-inset px-4 py-4 text-[13px] text-ink-2">
              当前空间内没有尚未关联的仓库，可以直接注册一个新仓库并一步挂载到本项目。
            </div>
          ) : (
            <>
              <div className="flex flex-col gap-1.5">
                <label htmlFor="link-repo-select" className="text-[12px] font-medium text-ink-2">
                  选择仓库
                </label>
                <select
                  id="link-repo-select"
                  value={repoId}
                  onChange={(ev) => {
                    const id = ev.target.value;
                    setRepoId(id);
                    const hit = available.find((r) => r.id === id);
                    if (hit) setAlias(hit.slug);
                  }}
                  className={`h-9 w-full rounded-[10px] bg-field pr-8 pl-3 text-[13px] text-ink shadow-[inset_0_0_0_1px_var(--line)] outline-none ${SELECT_BG}`}
                >
                  {available.map((r) => (
                    <option key={r.id} value={r.id}>
                      {r.name} ({r.slug}) · {r.vcs_type === "directory" ? "普通目录" : "Git"}
                    </option>
                  ))}
                </select>
              </div>
              <div className="flex flex-col gap-1.5">
                <label htmlFor="link-repo-alias" className="text-[12px] font-medium text-ink-2">
                  目录别名（项目内唯一）
                </label>
                <input
                  id="link-repo-alias"
                  type="text"
                  value={alias}
                  onChange={(ev) => setAlias(ev.target.value.toLowerCase())}
                  placeholder="例如 api"
                  className="h-9 w-full rounded-[10px] bg-field px-3 font-mono text-[12.5px] text-ink shadow-[inset_0_0_0_1px_var(--line)] outline-none"
                />
              </div>
              <label className="inline-flex w-fit cursor-pointer items-center gap-2 text-[12.5px] text-ink-2">
                <input
                  type="checkbox"
                  checked={isPrimary}
                  onChange={(ev) => setIsPrimary(ev.target.checked)}
                  className="h-3.5 w-3.5 accent-ink"
                />
                <span>设为主仓</span>
              </label>
            </>
          )}

          {error && (
            <div className="rounded-xl bg-[var(--red-tint)] px-3.5 py-2.5 text-[12.5px] text-red-700 dark:text-red-300">
              {error}
            </div>
          )}
        </div>

        <div className="flex items-center justify-between gap-2 border-t border-line-soft px-6 py-3.5">
          <button
            type="button"
            onClick={() => {
              const pid = project.id;
              onClose();
              onCreateNewRepo(pid);
            }}
            className="inline-flex items-center gap-1 text-[12.5px] font-medium text-ink-2 hover:text-ink"
          >
            <Plus className="h-3.5 w-3.5" />
            注册新仓库并关联
          </button>
          <div className="flex items-center gap-2">
            <Button type="button" variant="secondary" size="sm" disabled={saving} onClick={onClose}>
              取消
            </Button>
            {available.length > 0 && (
              <Button type="submit" variant="primary" size="sm" disabled={saving || !repoId}>
                {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                关联
              </Button>
            )}
          </div>
        </div>
      </form>
    </div>
  );
}
