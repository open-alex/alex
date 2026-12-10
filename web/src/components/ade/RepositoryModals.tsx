import { useEffect, useMemo, useState, type FormEvent } from "react";
import { ChevronRight, Loader2, RefreshCw, Trash2, Unlink, X } from "lucide-react";
import {
  api,
  type NodeDTO,
  type RepoAccessMode,
  type RepoMountMode,
  type RepoNodeBindingDTO,
  type RepositoryDTO,
  type RepositoryMutationResponse,
  type SpaceDTO,
} from "../../api/client";
import {
  computePreviewDerivedNodes,
  formatRelativeTime,
  repoAccessLabel,
  repoMountLabel,
  repoVerifyMeta,
  resolveNodeDisplayName,
} from "../../lib/topology";
import { Button } from "../beautifui/Button";
import { NodeIcon } from "./NodeIcon";
import { RepoKindIcon } from "./RepoKindIcon";
import {
  repoAllowsMultiNode,
  repoKindCategory,
  singleNodeLockHint,
} from "../../lib/topology";
import { homeTilde } from "../../lib/dirBrowse";
import { SlidingTabs, type SlidingTabItem } from "./SlidingTabs";

const MOUNT_ITEMS: readonly SlidingTabItem<RepoMountMode>[] = [
  { id: "managed", label: "托管镜像" },
  { id: "attached", label: "本地已有目录" },
];

const ACCESS_ITEMS: readonly SlidingTabItem<RepoAccessMode>[] = [
  { id: "read_write", label: "可读写" },
  { id: "read_only", label: "仅只读" },
];

const SELECT_BG = "ade-select-chevron";

interface BindRepoNodeModalProps {
  open: boolean;
  space: SpaceDTO;
  repository: RepositoryDTO | null;
  nodes: NodeDTO[];
  onClose: () => void;
  onBound: (res: RepositoryMutationResponse) => Promise<void> | void;
}

export function BindRepoNodeModal({
  open,
  space,
  repository,
  nodes,
  onClose,
  onBound,
}: BindRepoNodeModalProps) {
  const nodeMap = useMemo(() => new Map(nodes.map((n) => [n.id, n])), [nodes]);
  const [nodeId, setNodeId] = useState("");
  const [mountMode, setMountMode] = useState<RepoMountMode>("managed");
  const [localPath, setLocalPath] = useState("");
  const [accessMode, setAccessMode] = useState<RepoAccessMode>("read_write");
  const [allowPending, setAllowPending] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open || !repository) return;
    const bound = new Set(repository.bindings.map((b) => b.node_id));
    const preferred = nodes.find((n) => !bound.has(n.id)) ?? nodes[0];
    setNodeId(preferred?.id ?? "");
    setMountMode(repository.remote_url ? "managed" : "attached");
    setLocalPath("");
    setAccessMode("read_write");
    setAllowPending(preferred ? preferred.state !== "online" : false);
    setSaving(false);
    setError(null);
  }, [open, repository, nodes]);

  const previewDerived = useMemo(
    () => (nodeId ? computePreviewDerivedNodes(space, [nodeId]) : []),
    [space, nodeId],
  );

  if (!open || !repository) return null;

  const selectedNode = nodeMap.get(nodeId);

  const handleSubmit = async (ev: FormEvent) => {
    ev.preventDefault();
    setError(null);
    if (!nodeId) {
      setError("请选择要绑定的执行主机。");
      return;
    }
    if (mountMode === "attached" && !localPath.trim()) {
      setError("本地目录模式需要填写主机上的绝对路径。");
      return;
    }
    setSaving(true);
    try {
      const res = await api.bindRepositoryNode(repository.id, {
        node_id: nodeId,
        mount_mode: mountMode,
        local_path: mountMode === "attached" ? localPath.trim() : undefined,
        access_mode: accessMode,
        allow_pending: allowPending,
      });
      await onBound(res);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "绑定主机失败");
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
        className="flex w-full max-w-[470px] flex-col overflow-hidden rounded-[20px] bg-surface shadow-overlay"
      >
        <div className="flex items-start justify-between gap-3 px-6 pt-5.5">
          <div>
            <h2 className="text-[16px] font-semibold tracking-tight text-ink">
              绑定执行主机 · {repository.name}
            </h2>
            <p className="mt-1 text-[12.5px] text-ink-3">保存前将在所选主机探测 Git 访问权限。</p>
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
            <label htmlFor="bind-node-select" className="text-[12px] font-medium text-ink-2">
              选择主机
            </label>
            <div className="flex items-center gap-2.5">
              <NodeIcon
                node={selectedNode}
                nodeId={nodeId}
                size={16}
                status={selectedNode?.state === "online" ? "online" : "offline"}
                ringClassName="ring-surface"
                className="text-ink-2"
              />
              <select
                id="bind-node-select"
                value={nodeId}
                onChange={(ev) => {
                  const id = ev.target.value;
                  setNodeId(id);
                  const n = nodeMap.get(id);
                  if (n) setAllowPending(n.state !== "online");
                }}
                className={`h-9 flex-1 rounded-[10px] bg-field pr-8 pl-3 text-[13px] text-ink shadow-[inset_0_0_0_1px_var(--line)] outline-none ${SELECT_BG}`}
              >
                {nodes.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name || n.id} · {n.state === "online" ? "在线" : "离线"}
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <span className="text-[12px] font-medium text-ink-2">接入方式</span>
              <SlidingTabs
                items={MOUNT_ITEMS}
                value={mountMode}
                onChange={setMountMode}
                variant="segmented"
                className="w-fit p-0.5 [&>button]:h-7 [&>button]:px-2.5 [&>button]:text-[12px]"
                ariaLabel="绑定接入方式"
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <span className="text-[12px] font-medium text-ink-2">权限要求</span>
              <SlidingTabs
                items={ACCESS_ITEMS}
                value={accessMode}
                onChange={setAccessMode}
                variant="segmented"
                className="w-fit p-0.5 [&>button]:h-7 [&>button]:px-2.5 [&>button]:text-[12px]"
                ariaLabel="访问权限要求"
              />
            </div>
          </div>

          {mountMode === "attached" && (
            <div className="flex flex-col gap-1.5">
              <label htmlFor="bind-local-path" className="text-[12px] font-medium text-ink-2">
                主机本地路径
              </label>
              <input
                id="bind-local-path"
                type="text"
                value={localPath}
                onChange={(ev) => setLocalPath(ev.target.value)}
                placeholder="/Users/name/work/repo"
                className="h-9 w-full rounded-[10px] bg-field px-3 font-mono text-[12.5px] text-ink shadow-[inset_0_0_0_1px_var(--line)] outline-none placeholder:font-sans placeholder:text-ink-3"
              />
            </div>
          )}

          <label className="inline-flex w-fit cursor-pointer items-center gap-2 text-[12px] text-ink-2">
            <input
              type="checkbox"
              checked={allowPending}
              onChange={(ev) => setAllowPending(ev.target.checked)}
              className="h-3.5 w-3.5 accent-ink"
            />
            <span>节点离线或旧版超时时先登记为待校验</span>
          </label>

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
                将为空间派生 {resolveNodeDisplayName(previewDerived[0], nodeMap)}
              </span>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button type="button" variant="secondary" size="sm" disabled={saving} onClick={onClose}>
              取消
            </Button>
            <Button type="submit" variant="primary" size="sm" disabled={saving || !nodeId}>
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {saving ? "校验中…" : "校验并绑定"}
            </Button>
          </div>
        </div>
      </form>
    </div>
  );
}

interface RepositoryDetailDrawerProps {
  repository: RepositoryDTO | null;
  nodes: NodeDTO[];
  verifyingKey: string | null;
  onClose: () => void;
  onVerify: (repo: RepositoryDTO, binding: RepoNodeBindingDTO) => void;
  onOpenBind: (repo: RepositoryDTO) => void;
  onRequestUnbind: (repo: RepositoryDTO, binding: RepoNodeBindingDTO) => void;
  onRequestDelete: (repo: RepositoryDTO) => void;
}

export function RepositoryDetailDrawer({
  repository,
  nodes,
  verifyingKey,
  onClose,
  onVerify,
  onOpenBind,
  onRequestUnbind,
  onRequestDelete,
}: RepositoryDetailDrawerProps) {
  const nodeMap = useMemo(() => new Map(nodes.map((n) => [n.id, n])), [nodes]);

  useEffect(() => {
    if (!repository) return;
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [repository, onClose]);

  if (!repository) return null;

  const canDelete = repository.linked_project_count === 0;
  const canUnbind = repository.bindings.length > 1;
  const canAddHost = repoAllowsMultiNode(repository);
  const kindCat = repoKindCategory(repository);
  const lockHint = singleNodeLockHint(repository);

  return (
    <div
      className="fixed inset-0 z-50 flex justify-end bg-black/30 backdrop-blur-[4px] dark:bg-black/55"
      onMouseDown={(ev) => {
        if (ev.target === ev.currentTarget) onClose();
      }}
    >
      <aside
        role="dialog"
        aria-modal="true"
        className="flex h-full w-full max-w-[430px] flex-col bg-surface shadow-overlay"
      >
        <div className="flex items-start justify-between gap-3 border-b border-line-soft px-5 py-4">
          <div className="flex min-w-0 items-center gap-3">
            <RepoKindIcon vcsType={repository.vcs_type} tile="sm" />
            <div className="min-w-0">
              <h2 className="truncate text-[15.5px] font-semibold tracking-tight text-ink">
                {repository.name}
              </h2>
              <p className="mt-0.5 font-mono text-[11.5px] text-ink-3">
                {repository.slug}
                {kindCat !== "directory" && repository.default_branch
                  ? ` · ${repository.default_branch}`
                  : ""}
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="关闭详情"
            className="inline-flex h-7 w-7 items-center justify-center rounded-lg text-ink-3 hover:bg-hover hover:text-ink"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="flex flex-1 flex-col gap-5 overflow-y-auto px-5 py-5">
          <div className="flex flex-col gap-2 text-[12.5px]">
            <div className="flex items-baseline justify-between gap-3">
              <span className="shrink-0 text-ink-3">类型与隔离</span>
              <span className="text-right text-ink-2">
                {kindCat === "directory"
                  ? "普通目录 · 原目录运行（写互斥）"
                  : kindCat === "git_local"
                    ? "本机 Git 仓库 · worktree 隔离"
                    : "Git 仓库 · worktree 隔离"}
              </span>
            </div>
            {kindCat !== "directory" && (
              <div className="flex items-baseline justify-between gap-3">
                <span className="shrink-0 text-ink-3">远端地址</span>
                <span className="min-w-0 break-all text-right font-mono text-[11.5px] text-ink-2">
                  {repository.remote_url || "未配置"}
                </span>
              </div>
            )}
            <div className="flex items-baseline justify-between gap-3">
              <span className="shrink-0 text-ink-3">关联项目</span>
              <span className="tabular-nums text-ink-2">
                {repository.linked_project_count > 0
                  ? `${repository.linked_project_count} 个项目`
                  : "未关联项目"}
              </span>
            </div>
          </div>

          <div className="flex flex-col gap-2.5">
            <div className="flex items-center justify-between">
              <span className="text-[12.5px] font-medium text-ink">
                主机绑定（{repository.bindings.length}）
              </span>
              {canAddHost && (
                <Button type="button" variant="quiet" size="xs" onClick={() => onOpenBind(repository)}>
                  绑定其他主机
                </Button>
              )}
            </div>
            <div className="divide-y divide-line-soft overflow-hidden rounded-xl bg-inset shadow-[inset_0_0_0_1px_var(--line-soft)]">
              {repository.bindings.map((b) => {
                const node = nodeMap.get(b.node_id);
                const meta = repoVerifyMeta(b.verify_status);
                const busy = verifyingKey === `${repository.id}:${b.node_id}`;
                return (
                  <div key={b.id} className="flex flex-col gap-2 px-3.5 py-3">
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex min-w-0 items-center gap-2">
                        <NodeIcon
                          node={node}
                          nodeId={b.node_id}
                          size={15}
                          status={node?.state === "online" ? "none" : "offline"}
                          ringClassName="ring-[var(--inset)]"
                          className="text-ink-2"
                        />
                        <span className="truncate text-[13px] font-medium text-ink">
                          {resolveNodeDisplayName(b.node_id, nodeMap)}
                        </span>
                      </div>
                      <span className={`inline-flex items-center gap-1.5 text-[12px] ${meta.textClass}`}>
                        <span className={`h-1.5 w-1.5 rounded-full ${meta.dotClass}`} />
                        {meta.label}
                      </span>
                    </div>
                    <div className="text-[12px] text-ink-3">
                      {repoMountLabel(b.mount_mode)} · {repoAccessLabel(b.access_mode)}
                      {b.verified_at ? ` · 校验于 ${formatRelativeTime(b.verified_at)}` : ""}
                    </div>
                    {b.local_path && (
                      <div title={b.local_path} className="break-all font-mono text-[11.5px] text-ink-3">
                        {homeTilde(b.local_path)}（解绑永不删宿主目录）
                      </div>
                    )}
                    {b.last_error && (
                      <div className="break-all rounded-lg bg-[var(--red-tint)] px-2.5 py-1.5 font-mono text-[11px] text-red-700 dark:text-red-300">
                        {b.last_error}
                      </div>
                    )}
                    <div className="flex items-center gap-2 pt-0.5">
                      <Button
                        type="button"
                        variant="secondary"
                        size="xs"
                        disabled={busy}
                        onClick={() => onVerify(repository, b)}
                      >
                        {busy ? (
                          <Loader2 className="h-3 w-3 animate-spin" />
                        ) : (
                          <RefreshCw className="h-3 w-3" />
                        )}
                        重新校验
                      </Button>
                      <Button
                        type="button"
                        variant="quiet"
                        size="xs"
                        disabled={!canUnbind}
                        title={canUnbind ? "移除此主机绑定" : "仓库至少保留 1 台主机，请改用删除仓库"}
                        onClick={() => onRequestUnbind(repository, b)}
                      >
                        <Unlink className="h-3 w-3" />
                        {canUnbind ? "解绑" : "至少保留 1 台"}
                      </Button>
                    </div>
                  </div>
                );
              })}
            </div>
            {lockHint && (
              <p className="text-[11.5px] leading-relaxed text-ink-3">{lockHint}</p>
            )}
          </div>

          <details className="group text-[12px] text-ink-3">
            <summary className="inline-flex cursor-pointer list-none items-center gap-1 hover:text-ink-2">
              <ChevronRight className="h-3.5 w-3.5 transition-transform group-open:rotate-90" />
              工程契约详情
            </summary>
            <pre className="mt-2 max-h-48 overflow-auto rounded-xl bg-inset p-3 font-mono text-[11px] leading-relaxed text-ink-2">
              {JSON.stringify(
                {
                  id: repository.id,
                  space_id: repository.space_id,
                  normalized_remote: repository.normalized_remote,
                  bindings: repository.bindings.map((b) => ({
                    node_id: b.node_id,
                    mount_mode: b.mount_mode,
                    access_mode: b.access_mode,
                    verify_status: b.verify_status,
                  })),
                },
                null,
                2,
              )}
            </pre>
          </details>
        </div>

        <div className="flex items-center justify-between gap-2 border-t border-line-soft px-5 py-3.5">
          <span className="text-[11.5px] text-ink-3">
            {canDelete ? "可安全删除仓库记录" : "需先解除全部项目关联"}
          </span>
          <Button
            type="button"
            variant="secondary"
            size="xs"
            disabled={!canDelete}
            className="text-red-600 dark:text-red-400"
            onClick={() => onRequestDelete(repository)}
          >
            <Trash2 className="h-3 w-3" />
            删除仓库
          </Button>
        </div>
      </aside>
    </div>
  );
}

interface ConfirmManagedCleanupModalProps {
  open: boolean;
  title: string;
  description: string;
  confirmLabel: string;
  showCleanupManaged: boolean;
  busy: boolean;
  onCancel: () => void;
  onConfirm: (cleanupManaged: boolean) => void;
}

export function ConfirmManagedCleanupModal({
  open,
  title,
  description,
  confirmLabel,
  showCleanupManaged,
  busy,
  onCancel,
  onConfirm,
}: ConfirmManagedCleanupModalProps) {
  const [cleanupManaged, setCleanupManaged] = useState(false);

  useEffect(() => {
    if (open) setCleanupManaged(false);
  }, [open]);

  if (!open) return null;

  return (
    <div
      className="fixed inset-0 z-[60] flex items-center justify-center bg-black/35 p-4 backdrop-blur-[6px] dark:bg-black/60"
      onMouseDown={(ev) => {
        if (ev.target === ev.currentTarget && !busy) onCancel();
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        className="w-full max-w-[400px] overflow-hidden rounded-[18px] bg-surface shadow-overlay"
      >
        <div className="px-5.5 pt-5 pb-4">
          <h3 className="text-[15px] font-semibold text-ink">{title}</h3>
          <p className="mt-1.5 text-[12.5px] leading-relaxed text-ink-2">{description}</p>
          {showCleanupManaged && (
            <label className="mt-3.5 inline-flex cursor-pointer items-center gap-2 text-[12px] text-ink-2">
              <input
                type="checkbox"
                checked={cleanupManaged}
                onChange={(ev) => setCleanupManaged(ev.target.checked)}
                className="h-3.5 w-3.5 accent-ink"
              />
              <span>同时清理 Alex 托管的 bare mirror 缓存目录</span>
            </label>
          )}
        </div>
        <div className="flex items-center justify-end gap-2 border-t border-line-soft px-5.5 py-3">
          <Button type="button" variant="secondary" size="sm" disabled={busy} onClick={onCancel}>
            取消
          </Button>
          <Button
            type="button"
            variant="primary"
            size="sm"
            disabled={busy}
            className="bg-red-600 text-white hover:bg-red-700 dark:bg-red-500 dark:text-white"
            onClick={() => onConfirm(cleanupManaged)}
          >
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            {confirmLabel}
          </Button>
        </div>
      </div>
    </div>
  );
}
