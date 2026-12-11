import { useEffect, useMemo, useRef, useState } from "react";
import { Check, Loader2, RefreshCw, X } from "lucide-react";
import {
  ApiError,
  api,
  type InspectNodePathResponse,
  type NodeDTO,
  type ProjectDTO,
  type ProjectMutationResponse,
  type RepoAccessMode,
  type RepoBindingRequest,
  type RepositoryDTO,
  type RepositoryMutationResponse,
  type SpaceDTO,
} from "../../api/client";
import { nodeHasCapability } from "../../lib/devices";
import { nameFromPath } from "../../lib/dirBrowse";
import {
  computePreviewDerivedNodes,
  deriveSlugFromRemoteOrPath,
  extractNodeBoundaryLocked,
  formatShortRemote,
  hasEmbeddedRemoteCredentials,
  isShareableGitRemote,
  repoAccessLabel,
  repoKindCategory,
  resolveNodeDisplayName,
  summarizeRepoLocation,
  validateEntitySlug,
} from "../../lib/topology";
import { Button } from "../beautifui/Button";
import { DirBrowser } from "./DirBrowser";
import { NodeIcon } from "./NodeIcon";
import { RepoKindIcon } from "./RepoKindIcon";
import { SlidingTabs, type SlidingTabItem } from "./SlidingTabs";

export type RegisterRepoPickerMode = "browse" | "remote" | "existing";
type PickerMode = RegisterRepoPickerMode;

interface RemoteNodeDraft {
  selected: boolean;
  accessMode: RepoAccessMode;
  allowPending: boolean;
}

interface RegisterRepoModalProps {
  open: boolean;
  space: SpaceDTO;
  nodes: NodeDTO[];
  projects: ProjectDTO[];
  repositories?: RepositoryDTO[];
  initialProjectId?: string;
  initialMode?: RegisterRepoPickerMode;
  onClose: () => void;
  onCreated: (res: RepositoryMutationResponse) => Promise<void> | void;
  onLinkedExisting?: (res: ProjectMutationResponse) => Promise<void> | void;
}

function nodeShortHint(node: NodeDTO): string {
  if (node.state !== "online") return "离线";
  const osRaw = (node.labels?.os || "").toLowerCase();
  const os =
    osRaw === "macos" || osRaw === "darwin"
      ? node.os_version
        ? `macOS ${node.os_version}`
        : "macOS"
      : osRaw === "linux"
        ? "Linux"
        : node.os_version || "";
  const browse = nodeHasCapability(node, "fs_browse") ? "可浏览" : "手动输入路径";
  return os ? `${os} · ${browse}` : browse;
}

export function RegisterRepoModal({
  open,
  space,
  nodes,
  projects,
  repositories = [],
  initialProjectId = "",
  initialMode,
  onClose,
  onCreated,
  onLinkedExisting,
}: RegisterRepoModalProps) {
  const activeProjects = useMemo(
    () => projects.filter((p) => p.status !== "archived"),
    [projects],
  );
  const nodeMap = useMemo(() => new Map(nodes.map((n) => [n.id, n])), [nodes]);
  const selectableNodes = useMemo(
    () =>
      nodes
        .filter((n) => n.state !== "revoked")
        .sort((a, b) => {
          const rank = (n: NodeDTO) =>
            n.state === "online" ? (nodeHasCapability(n, "fs_browse") ? 0 : 1) : 2;
          const diff = rank(a) - rank(b);
          if (diff !== 0) return diff;
          return (a.name || a.id).localeCompare(b.name || b.id);
        }),
    [nodes],
  );

  const [mode, setMode] = useState<PickerMode>("browse");
  const [projectId, setProjectId] = useState("");
  const [slug, setSlug] = useState("");
  const [slugTouched, setSlugTouched] = useState(false);
  const [name, setName] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [alias, setAlias] = useState("");
  const [isPrimary, setIsPrimary] = useState(false);
  const [reuseRemote, setReuseRemote] = useState(true);

  // Tab 1: Pick directory on a Node
  const [primaryNodeId, setPrimaryNodeId] = useState("");
  const [localPath, setLocalPath] = useState("");
  const [includeHidden, setIncludeHidden] = useState(false);
  const [primaryAccess, setPrimaryAccess] = useState<RepoAccessMode>("read_write");
  const [primaryAllowPending, setPrimaryAllowPending] = useState(false);
  const [browseUnsupported, setBrowseUnsupported] = useState(false);
  const [nodeHomeDir, setNodeHomeDir] = useState("");
  const [inspecting, setInspecting] = useState(false);
  const [inspectResult, setInspectResult] = useState<InspectNodePathResponse | null>(null);
  const [inspectErr, setInspectErr] = useState<string | null>(null);
  const [inspectNonce, setInspectNonce] = useState(0);
  const [extraNodes, setExtraNodes] = useState<Record<string, { selected: boolean; accessMode: RepoAccessMode; allowPending: boolean }>>({});

  // Tab 2: Clone from Git remote (managed bare mirror)
  const [remoteUrl, setRemoteUrl] = useState("");
  const [remoteDrafts, setRemoteDrafts] = useState<Record<string, RemoteNodeDraft>>({});

  // Tab 3: Reuse an existing repository/directory already registered in this Space
  const [existingRepoId, setExistingRepoId] = useState("");

  const [submitting, setSubmitting] = useState(false);
  const [errorText, setErrorText] = useState<string | null>(null);
  const inspectKeyRef = useRef(0);

  const targetProject = useMemo(
    () => activeProjects.find((p) => p.id === projectId) ?? null,
    [activeProjects, projectId],
  );
  const linkedRepoIdsInProject = useMemo(
    () => new Set((targetProject?.repositories ?? []).map((r) => r.repository_id)),
    [targetProject],
  );
  const unlinkedCountInProject = useMemo(
    () => repositories.reduce((acc, r) => (linkedRepoIdsInProject.has(r.id) ? acc : acc + 1), 0),
    [repositories, linkedRepoIdsInProject],
  );
  const canShowExistingTab = Boolean(onLinkedExisting && repositories.length > 0 && activeProjects.length > 0);

  const modeItems = useMemo<readonly SlidingTabItem<PickerMode>[]>(() => {
    const base: SlidingTabItem<PickerMode>[] = [
      { id: "browse", label: "从主机目录选择" },
      { id: "remote", label: "Git 远端克隆" },
    ];
    if (!canShowExistingTab) return base;
    const existingTab: SlidingTabItem<PickerMode> = {
      id: "existing",
      label:
        targetProject && unlinkedCountInProject > 0
          ? `复用空间已有 (${unlinkedCountInProject})`
          : "复用空间已有",
    };
    if (targetProject && unlinkedCountInProject > 0) {
      return [existingTab, ...base];
    }
    return [...base, existingTab];
  }, [canShowExistingTab, targetProject, unlinkedCountInProject]);

  useEffect(() => {
    if (!open) return;
    const preferredNode =
      selectableNodes.find((n) => n.state === "online" && nodeHasCapability(n, "fs_browse"))?.id ??
      selectableNodes.find((n) => n.state === "online")?.id ??
      selectableNodes[0]?.id ??
      "";
    const initRemote: Record<string, RemoteNodeDraft> = {};
    const initExtra: Record<string, { selected: boolean; accessMode: RepoAccessMode; allowPending: boolean }> = {};
    for (const n of selectableNodes) {
      const outdated = n.state !== "online" || !nodeHasCapability(n, "fs_browse");
      initRemote[n.id] = {
        selected: n.id === preferredNode,
        accessMode: "read_write",
        allowPending: outdated,
      };
      initExtra[n.id] = {
        selected: false,
        accessMode: "read_write",
        allowPending: outdated,
      };
    }
    const initProj = projects.find((p) => p.id === initialProjectId && p.status !== "archived") ?? null;
    const initLinkedSet = new Set((initProj?.repositories ?? []).map((r) => r.repository_id));
    const firstUnlinked = repositories.find((r) => !initLinkedSet.has(r.id)) ?? null;
    const allowExisting = Boolean(onLinkedExisting && repositories.length > 0 && activeProjects.length > 0);
    const resolvedMode: PickerMode =
      initialMode === "existing"
        ? allowExisting
          ? "existing"
          : "browse"
        : initialMode === "remote"
          ? "remote"
          : initialMode === "browse"
            ? "browse"
            : initProj && firstUnlinked && allowExisting
              ? "existing"
              : "browse";
    const effectiveInitProjId =
      resolvedMode === "existing" && !initialProjectId ? activeProjects[0]?.id ?? "" : initialProjectId || "";
    const resolvedProj = projects.find((p) => p.id === effectiveInitProjId) ?? null;
    const resolvedLinkedSet = new Set((resolvedProj?.repositories ?? []).map((r) => r.repository_id));
    const preselectRepo =
      resolvedMode === "existing" ? repositories.find((r) => !resolvedLinkedSet.has(r.id)) ?? null : null;

    setMode(resolvedMode);
    setProjectId(effectiveInitProjId);
    setSlug("");
    setSlugTouched(false);
    setName("");
    setNameTouched(false);
    setAlias(preselectRepo?.slug ?? "");
    setIsPrimary(Boolean(preselectRepo && (resolvedProj?.repositories.length ?? 0) === 0));
    setReuseRemote(true);
    setPrimaryNodeId(preferredNode);
    setLocalPath("");
    setIncludeHidden(false);
    setPrimaryAccess("read_write");
    setPrimaryAllowPending(false);
    setBrowseUnsupported(false);
    setNodeHomeDir("");
    setInspecting(false);
    setInspectResult(null);
    setInspectErr(null);
    setExtraNodes(initExtra);
    setRemoteUrl("");
    setRemoteDrafts(initRemote);
    setExistingRepoId(preselectRepo?.id ?? "");
    setErrorText(null);
    setSubmitting(false);
  }, [open, initialProjectId, initialMode, selectableNodes, projects, activeProjects, repositories, onLinkedExisting]);

  useEffect(() => {
    if (!open) return;
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === "Escape" && !submitting) onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, submitting, onClose]);

  const primaryNode = nodeMap.get(primaryNodeId) ?? null;
  const primarySupportsBrowse =
    primaryNode?.state === "online" && nodeHasCapability(primaryNode, "fs_browse") && !browseUnsupported;

  // Live non-mutating inspect whenever user picks or finishes typing a directory on a capable Node.
  useEffect(() => {
    if (!open || mode !== "browse" || !primaryNodeId || !primarySupportsBrowse) {
      setInspecting(false);
      setInspectResult(null);
      setInspectErr(null);
      return;
    }
    const clean = localPath.trim();
    if (!clean || clean === "/" || clean === "~" || (nodeHomeDir && clean.replace(/\/+$/, "") === nodeHomeDir.replace(/\/+$/, ""))) {
      setInspecting(false);
      setInspectResult(null);
      setInspectErr(null);
      return;
    }
    const seq = ++inspectKeyRef.current;
    const ctrl = new AbortController();
    const timer = window.setTimeout(async () => {
      setInspecting(true);
      setInspectErr(null);
      try {
        const res = await api.inspectNodePath(
          primaryNodeId,
          { local_path: clean, access_mode: primaryAccess },
          ctrl.signal,
        );
        if (ctrl.signal.aborted || seq !== inspectKeyRef.current) return;
        setInspectResult(res);
      } catch (e) {
        if (ctrl.signal.aborted || seq !== inspectKeyRef.current) return;
        setInspectResult(null);
        if (e instanceof ApiError && (e.status === 501 || e.code === "node_capability_unsupported")) {
          setBrowseUnsupported(true);
        } else {
          setInspectErr(e instanceof Error ? e.message : "探测目录失败");
        }
      } finally {
        if (!ctrl.signal.aborted && seq === inspectKeyRef.current) setInspecting(false);
      }
    }, 180);
    return () => {
      window.clearTimeout(timer);
      ctrl.abort();
    };
  }, [open, mode, primaryNodeId, primarySupportsBrowse, localPath, primaryAccess, nodeHomeDir, inspectNonce]);

  // Auto-derive name & slug from chosen path or remote URL until manually edited.
  useEffect(() => {
    if (!open || mode === "existing") return;
    const src = mode === "browse" ? localPath.trim() : remoteUrl.trim();
    if (!src) return;
    if (!nameTouched) {
      const derivedName = nameFromPath(src);
      if (derivedName) setName(derivedName);
    }
    if (!slugTouched) {
      const derivedSlug = deriveSlugFromRemoteOrPath(src);
      if (derivedSlug) setSlug(derivedSlug);
    }
  }, [open, mode, localPath, remoteUrl, nameTouched, slugTouched]);

  const detectedIsShareableGit = Boolean(
    inspectResult?.ok &&
      inspectResult.vcs_type === "git" &&
      (inspectResult.shareable ||
        isShareableGitRemote(inspectResult.detected_remote_url, inspectResult.normalized_origin)),
  );
  const detectedIsLocalGit = Boolean(
    inspectResult?.ok && inspectResult.vcs_type === "git" && !detectedIsShareableGit,
  );
  const detectedIsPlainDir = Boolean(
    inspectResult?.ok && inspectResult.vcs_type === "directory",
  );

  const otherNodes = useMemo(
    () => selectableNodes.filter((n) => n.id !== primaryNodeId),
    [selectableNodes, primaryNodeId],
  );

  const selectedNodeIdsForPreview = useMemo(() => {
    if (mode === "existing") {
      const r = repositories.find((x) => x.id === existingRepoId);
      return r ? r.bindings.map((b) => b.node_id) : [];
    }
    if (mode === "remote") {
      return Object.entries(remoteDrafts)
        .filter(([, d]) => d.selected)
        .map(([id]) => id);
    }
    const ids = primaryNodeId ? [primaryNodeId] : [];
    if (detectedIsShareableGit) {
      for (const n of otherNodes) {
        if (extraNodes[n.id]?.selected) ids.push(n.id);
      }
    }
    return ids;
  }, [mode, repositories, existingRepoId, remoteDrafts, primaryNodeId, detectedIsShareableGit, otherNodes, extraNodes]);

  const previewDerived = useMemo(
    () => computePreviewDerivedNodes(space, selectedNodeIdsForPreview),
    [space, selectedNodeIdsForPreview],
  );

  if (!open) return null;

  const handleSubmit = async (ev: React.FormEvent) => {
    ev.preventDefault();
    setErrorText(null);

    if (mode === "existing") {
      const pid = projectId || activeProjects[0]?.id || "";
      if (!pid) {
        setErrorText("请先选择要关联的目标项目。");
        return;
      }
      const chosen = repositories.find((r) => r.id === existingRepoId);
      if (!chosen) {
        setErrorText("请选择一个空间内已有的目录或仓库。");
        return;
      }
      const finalAlias = (alias.trim() || chosen.slug).toLowerCase();
      const aliasErr = validateEntitySlug(finalAlias, "目录别名");
      if (aliasErr) {
        setErrorText(aliasErr);
        return;
      }
      setSubmitting(true);
      try {
        const res = await api.linkProjectRepository(pid, {
          repository_id: chosen.id,
          alias: finalAlias,
          is_primary: isPrimary,
        });
        await onLinkedExisting?.(res);
        onClose();
      } catch (err) {
        setErrorText(formatSubmitErr(err, nodeMap));
      } finally {
        setSubmitting(false);
      }
      return;
    }

    const cleanSlug = slug.trim().toLowerCase();
    const slugErr = validateEntitySlug(cleanSlug, "标识");
    if (slugErr) {
      setErrorText(slugErr);
      return;
    }
    if (projectId && alias.trim()) {
      const aliasErr = validateEntitySlug(alias.trim().toLowerCase(), "目录别名");
      if (aliasErr) {
        setErrorText(aliasErr);
        return;
      }
    }

    const bindings: RepoBindingRequest[] = [];
    let bodyRemote: string | undefined;
    let bodyVCS: "git" | "directory" | undefined;

    if (mode === "browse") {
      if (!primaryNodeId) {
        setErrorText("请先选择目录所在的主机。");
        return;
      }
      const cleanPath = localPath.trim();
      if (!cleanPath || (!cleanPath.startsWith("/") && cleanPath !== "~" && !cleanPath.startsWith("~/"))) {
        setErrorText("请选择或输入绝对路径（或以 ~/ 开头的路径）。");
        return;
      }
      if (inspectResult && !inspectResult.ok && !primaryAllowPending) {
        setErrorText(inspectResult.message || "该路径未通过权限校验，请检查后再试。");
        return;
      }
      bindings.push({
        node_id: primaryNodeId,
        mount_mode: "attached",
        local_path: inspectResult?.canonical_path || cleanPath,
        access_mode: primaryAccess,
        allow_pending: primaryAllowPending || undefined,
      });
      if (detectedIsPlainDir) {
        bodyVCS = "directory";
      } else if (detectedIsShareableGit) {
        bodyVCS = "git";
        bodyRemote = inspectResult?.detected_remote_url || undefined;
        for (const n of otherNodes) {
          const ex = extraNodes[n.id];
          if (ex?.selected) {
            bindings.push({
              node_id: n.id,
              mount_mode: "managed",
              access_mode: ex.accessMode,
              allow_pending: ex.allowPending || undefined,
            });
          }
        }
      } else if (detectedIsLocalGit) {
        bodyVCS = "git";
        bodyRemote = inspectResult?.detected_remote_url || undefined;
      }
    } else {
      const cleanRemote = remoteUrl.trim();
      if (!cleanRemote) {
        setErrorText("请输入 Git 远端地址（HTTPS / SSH）。");
        return;
      }
      if (hasEmbeddedRemoteCredentials(cleanRemote)) {
        setErrorText("禁止在远端地址中写入密码或访问令牌，请改用主机 SSH Key 或凭据助手。");
        return;
      }
      const chosenIds = Object.entries(remoteDrafts)
        .filter(([, d]) => d.selected)
        .map(([id]) => id);
      if (chosenIds.length === 0) {
        setErrorText("至少选择 1 台执行主机。");
        return;
      }
      if (chosenIds.length > 1 && !isShareableGitRemote(cleanRemote)) {
        setErrorText("仅 SSH / HTTPS 远端仓库支持同时绑定多台主机。");
        return;
      }
      bodyVCS = "git";
      bodyRemote = cleanRemote;
      for (const nid of chosenIds) {
        const d = remoteDrafts[nid];
        bindings.push({
          node_id: nid,
          mount_mode: "managed",
          access_mode: d.accessMode,
          allow_pending: d.allowPending || undefined,
        });
      }
    }

    setSubmitting(true);
    try {
      const res = await api.createRepository(space.id, {
        slug: cleanSlug,
        name: name.trim() || cleanSlug,
        vcs_type: bodyVCS,
        remote_url: bodyRemote,
        initial_bindings: bindings,
        reuse_if_remote_exists: reuseRemote,
        project_id: projectId || undefined,
        alias: projectId ? alias.trim().toLowerCase() || undefined : undefined,
        is_primary: projectId ? isPrimary : undefined,
      });
      await onCreated(res);
      onClose();
    } catch (err) {
      setErrorText(formatSubmitErr(err, nodeMap));
    } finally {
      setSubmitting(false);
    }
  };

  const footerHint = () => {
    if (previewDerived.length > 0) {
      const names = previewDerived.map((id) => resolveNodeDisplayName(id, nodeMap)).join("、");
      return (
        <span className={space.lock_node_boundary ? "text-[var(--red)]" : "text-[var(--orange)]"}>
          {space.lock_node_boundary
            ? `已锁定边界，无法派生 ${names}`
            : `将为空间自动派生 ${names}`}
        </span>
      );
    }
    if (mode === "browse") {
      if (detectedIsPlainDir) return <span>锁定单主机 · 原目录运行</span>;
      if (detectedIsLocalGit) return <span>锁定单主机 · worktree 隔离</span>;
      if (detectedIsShareableGit) {
        return <span>将绑定 {selectedNodeIdsForPreview.length} 台主机</span>;
      }
      return <span>解绑永不删宿主机原文件</span>;
    }
    if (mode === "remote") {
      return <span>已选 {selectedNodeIdsForPreview.length} 台主机 · 托管镜像</span>;
    }
    return <span>按别名挂载到所选项目</span>;
  };

  const submitLabel =
    mode === "existing"
      ? "关联到项目"
      : mode === "remote"
        ? "校验并添加"
        : detectedIsPlainDir
          ? "添加普通目录"
          : "校验并添加";

  return (
    <div
      className="ade-sheet-backdrop fixed inset-0 z-50 flex items-center justify-center bg-black/28 p-4 backdrop-blur-[5px] dark:bg-black/58"
      onMouseDown={(ev) => {
        if (ev.target === ev.currentTarget && !submitting) onClose();
      }}
    >
      <form
        onSubmit={handleSubmit}
        role="dialog"
        aria-modal="true"
        aria-labelledby="add-resource-title"
        className="ade-sheet-dialog flex max-h-[90vh] w-full max-w-[560px] flex-col overflow-hidden rounded-2xl bg-surface shadow-overlay"
      >
        <div className="ade-sheet-grip" />
        <div className="flex items-start justify-between gap-3 px-5 pt-4.5 pb-3.5 sm:px-6 sm:pt-5">
          <div className="min-w-0">
            <h2 id="add-resource-title" className="text-[16px] font-semibold tracking-tight text-ink">
              添加目录或仓库
            </h2>
            <p className="mt-0.5 text-[12.5px] leading-snug text-ink-2">
              {mode === "existing"
                ? targetProject
                  ? `从「${space.name} · 目录与仓库」选择已有条目关联到「${targetProject.title}」。`
                  : `从「${space.name} · 目录与仓库」复用已有条目并关联到项目。`
                : targetProject
                  ? `将同步保存至「${space.name} · 目录与仓库」并关联到「${targetProject.title}」。`
                  : `登记至「${space.name} · 目录与仓库」，后续可复用到任意项目。`}
            </p>
          </div>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            aria-label="关闭"
            className="inline-flex size-7 shrink-0 items-center justify-center rounded-lg text-ink-3 hover:bg-hover hover:text-ink disabled:opacity-40"
          >
            <X className="size-4" />
          </button>
        </div>

        <div className="flex flex-1 flex-col gap-3.5 overflow-y-auto px-5 pb-4 sm:px-6">
          <SlidingTabs
            items={modeItems}
            value={mode}
            onChange={(next) => {
              setMode(next);
              setErrorText(null);
              if (next === "existing") {
                const nextPid = projectId || activeProjects[0]?.id || "";
                if (nextPid !== projectId) setProjectId(nextPid);
                const nextProj = projects.find((p) => p.id === nextPid) ?? null;
                const linkedSet = new Set((nextProj?.repositories ?? []).map((r) => r.repository_id));
                if (!existingRepoId || linkedSet.has(existingRepoId)) {
                  const first = repositories.find((r) => !linkedSet.has(r.id)) ?? null;
                  setExistingRepoId(first?.id ?? "");
                  setAlias(first?.slug ?? "");
                  setIsPrimary(Boolean(first && (nextProj?.repositories.length ?? 0) === 0));
                }
              }
            }}
            variant="segmented"
            className="w-full"
          />

          {mode === "browse" && (
            <>
              <div className="flex flex-col gap-1.5">
                <span className="text-[12px] font-medium text-ink-2">选择所在主机</span>
                {selectableNodes.length === 0 ? (
                  <div className="rounded-[10px] bg-inset px-3 py-3 text-[12px] text-ink-3">
                    暂无可用主机，请先前往「Hub 与节点」配对。
                  </div>
                ) : (
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    {selectableNodes.map((n) => {
                      const active = primaryNodeId === n.id;
                      const outdated = n.state === "online" && !nodeHasCapability(n, "fs_browse");
                      return (
                        <button
                          key={n.id}
                          type="button"
                          onClick={() => {
                            setPrimaryNodeId(n.id);
                            setBrowseUnsupported(false);
                            setLocalPath("");
                            setInspectResult(null);
                            setInspectErr(null);
                            setPrimaryAllowPending(n.state !== "online" || outdated);
                          }}
                          className={`flex items-center gap-2.5 rounded-[10px] border px-3 py-2 text-left transition-colors ${
                            active
                              ? "border-ink bg-surface text-ink shadow-hairline"
                              : "border-transparent bg-inset text-ink-2 hover:bg-hover"
                          }`}
                        >
                          <NodeIcon
                            node={n}
                            size={15}
                            status={n.state !== "online" ? "offline" : outdated ? "warn" : "none"}
                            ringClassName={active ? "ring-surface" : "ring-[var(--inset)]"}
                          />
                          <div className="min-w-0 flex-1">
                            <div className="truncate text-[12.5px] font-medium text-ink">
                              {n.name || n.id}
                            </div>
                            <div className="truncate text-[11px] text-ink-3">{nodeShortHint(n)}</div>
                          </div>
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>

              {primaryNodeId && (
                <div className="flex flex-col gap-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <label htmlFor="browse-local-path" className="text-[12px] font-medium text-ink-2">
                      目录路径
                    </label>
                    {primarySupportsBrowse && (
                      <label className="inline-flex cursor-pointer items-center gap-1.5 text-[11.5px] text-ink-3 hover:text-ink-2">
                        <input
                          type="checkbox"
                          checked={includeHidden}
                          onChange={(ev) => setIncludeHidden(ev.target.checked)}
                          className="size-3 accent-ink"
                        />
                        <span>显示隐藏目录</span>
                      </label>
                    )}
                  </div>
                  <input
                    id="browse-local-path"
                    type="text"
                    value={localPath}
                    onChange={(ev) => setLocalPath(ev.target.value)}
                    placeholder={
                      primarySupportsBrowse
                        ? "点选下方目录，或输入路径（支持 ~ 与前缀筛选）"
                        : "例如 /home/dev/project"
                    }
                    autoComplete="off"
                    autoCapitalize="off"
                    spellCheck={false}
                    className="h-9 w-full rounded-[8px] border border-line-strong bg-inset px-3 font-mono text-[12px] text-ink outline-none placeholder:font-sans placeholder:text-ink-3 focus:border-ink-2 focus:bg-surface"
                  />
                  {primarySupportsBrowse ? (
                    <DirBrowser
                      nodeId={primaryNodeId}
                      path={localPath}
                      includeHidden={includeHidden}
                      onPick={(nextPath) => setLocalPath(nextPath)}
                      onUnsupported={() => {
                        setBrowseUnsupported(true);
                        setPrimaryAllowPending(true);
                      }}
                      onHomeResolved={setNodeHomeDir}
                    />
                  ) : (
                    <div className="rounded-[10px] bg-inset px-3 py-2.5 text-[12px] leading-relaxed text-ink-2">
                      {primaryNode?.state !== "online"
                        ? "该主机当前离线，可手动填写绝对路径并先登记为待校验。"
                        : "该主机运行旧版节点程序，暂不支持目录浏览与实时探测；请直接输入绝对路径。"}
                      <label className="mt-2 inline-flex cursor-pointer items-center gap-1.5 text-[11.5px] text-ink-3">
                        <input
                          type="checkbox"
                          checked={primaryAllowPending}
                          onChange={(ev) => setPrimaryAllowPending(ev.target.checked)}
                          className="size-3 accent-ink"
                        />
                        <span>节点离线或旧版超时时先登记为待校验</span>
                      </label>
                    </div>
                  )}
                </div>
              )}

              {/* Live detection card */}
              {primarySupportsBrowse && (inspecting || inspectResult || inspectErr) && (
                <div
                  aria-live="polite"
                  className="flex items-start gap-2.5 rounded-[10px] bg-inset px-3.5 py-2.5"
                >
                  {inspecting ? (
                    <>
                      <Loader2 className="mt-0.5 size-4 shrink-0 animate-spin text-ink-3" />
                      <span className="text-[12px] text-ink-2">正在探测目录类型与读写权限…</span>
                    </>
                  ) : inspectErr ? (
                    <div className="flex flex-1 items-center justify-between gap-2 text-[12px] text-[var(--red)]">
                      <span>{inspectErr}</span>
                      <button
                        type="button"
                        onClick={() => setInspectNonce((v) => v + 1)}
                        className="inline-flex shrink-0 items-center gap-1 text-ink-2 hover:text-ink"
                      >
                        <RefreshCw className="size-3" />
                        重试
                      </button>
                    </div>
                  ) : inspectResult && !inspectResult.ok ? (
                    <div className="flex flex-1 items-start justify-between gap-2">
                      <div className="min-w-0 text-[12px]">
                        <div className="font-medium text-[var(--red)]">目录未通过校验</div>
                        <div className="mt-0.5 break-all text-ink-2">
                          {inspectResult.message || inspectResult.error_code}
                        </div>
                      </div>
                      <button
                        type="button"
                        onClick={() => setInspectNonce((v) => v + 1)}
                        className="inline-flex shrink-0 items-center gap-1 text-[11.5px] text-ink-2 hover:text-ink"
                      >
                        <RefreshCw className="size-3" />
                        重检
                      </button>
                    </div>
                  ) : detectedIsShareableGit ? (
                    <>
                      <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[7px] bg-surface text-ink shadow-hairline">
                        <RepoKindIcon vcsType="git" size={16} />
                      </span>
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5 text-[12.5px] font-semibold text-ink">
                          <span>已识别为 Git 仓库</span>
                          <span className="rounded-[5px] bg-[var(--accent-tint)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--accent-ink)]">
                            可跨主机扩展
                          </span>
                        </div>
                        <div className="mt-0.5 break-all text-[11.5px] leading-relaxed text-ink-2">
                          <span className="font-mono">
                            {formatShortRemote(
                              inspectResult?.detected_remote_url,
                              inspectResult?.normalized_origin,
                            )}
                          </span>
                          {inspectResult?.resolved_default_branch
                            ? ` · ${inspectResult.resolved_default_branch}`
                            : ""}
                          {" · 独立 worktree 隔离运行"}
                        </div>
                      </div>
                    </>
                  ) : detectedIsLocalGit ? (
                    <>
                      <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[7px] bg-surface text-ink shadow-hairline">
                        <RepoKindIcon vcsType="git" size={16} />
                      </span>
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5 text-[12.5px] font-semibold text-ink">
                          <span>已识别为本机 Git 仓库</span>
                          <span className="rounded-[5px] bg-surface px-1.5 py-0.5 text-[11px] font-medium text-ink-2 shadow-hairline">
                            仅绑定 {resolveNodeDisplayName(primaryNodeId, nodeMap)}
                          </span>
                        </div>
                        <div className="mt-0.5 text-[11.5px] leading-relaxed text-ink-2">
                          未检测到 SSH/HTTPS 远端，支持独立 worktree；配好远端后点「重新检测」可解锁多主机。
                        </div>
                      </div>
                    </>
                  ) : detectedIsPlainDir ? (
                    <>
                      <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[7px] bg-surface text-ink shadow-hairline">
                        <RepoKindIcon vcsType="directory" size={16} />
                      </span>
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5 text-[12.5px] font-semibold text-ink">
                          <span>已识别为普通目录</span>
                          <span className="rounded-[5px] bg-surface px-1.5 py-0.5 text-[11px] font-medium text-ink-2 shadow-hairline">
                            仅绑定 {resolveNodeDisplayName(primaryNodeId, nodeMap)}
                          </span>
                        </div>
                        <div className="mt-0.5 text-[11.5px] leading-relaxed text-ink-2">
                          未检测到 .git，无法扩展到其他主机。原目录直接运行（多只读并发、写任务串行排队），解绑永不删文件。
                        </div>
                      </div>
                    </>
                  ) : null}
                </div>
              )}

              {/* Optional sibling Nodes when detected as shareable Git */}
              {detectedIsShareableGit && otherNodes.length > 0 && (
                <div className="flex flex-col gap-1.5">
                  <div className="flex items-center justify-between text-[12px]">
                    <span className="font-medium text-ink-2">同时绑定到其他主机（可选）</span>
                    <span className="text-[11px] text-ink-3">托管镜像</span>
                  </div>
                  <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] bg-inset">
                    {otherNodes.map((n) => {
                      const ex = extraNodes[n.id] ?? {
                        selected: false,
                        accessMode: "read_write" as RepoAccessMode,
                        allowPending: n.state !== "online" || !nodeHasCapability(n, "fs_browse"),
                      };
                      const outdated = n.state === "online" && !nodeHasCapability(n, "fs_browse");
                      return (
                        <div key={n.id} className="flex flex-col gap-1.5 px-3 py-2">
                          <div className="flex items-center justify-between gap-2">
                            <button
                              type="button"
                              onClick={() =>
                                setExtraNodes((prev) => ({
                                  ...prev,
                                  [n.id]: { ...ex, selected: !ex.selected },
                                }))
                              }
                              className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
                            >
                              <span
                                className={`inline-flex size-4 shrink-0 items-center justify-center rounded-[4px] border transition-colors ${
                                  ex.selected
                                    ? "border-ink bg-ink text-canvas"
                                    : "border-line-strong bg-surface"
                                }`}
                              >
                                {ex.selected && <Check className="size-2.5 stroke-[2.6]" />}
                              </span>
                              <NodeIcon
                                node={n}
                                size={14}
                                status={n.state !== "online" ? "offline" : outdated ? "warn" : "none"}
                                ringClassName="ring-[var(--inset)]"
                              />
                              <div className="min-w-0">
                                <div className="truncate text-[12.5px] font-medium text-ink">
                                  {n.name || n.id}
                                </div>
                                <div className="truncate text-[11px] text-ink-3">
                                  {n.state !== "online"
                                    ? "离线 · 先登记为待校验"
                                    : outdated
                                      ? "旧版节点 · 建议先登记为待校验"
                                      : "在线 · 立即探活"}
                                </div>
                              </div>
                            </button>
                            {ex.selected && (
                              <select
                                value={ex.accessMode}
                                onChange={(ev) =>
                                  setExtraNodes((prev) => ({
                                    ...prev,
                                    [n.id]: { ...ex, accessMode: ev.target.value as RepoAccessMode },
                                  }))
                                }
                                className="ade-select-chevron h-7 rounded-[6px] bg-surface pr-7 pl-2 text-[11.5px] text-ink-2 shadow-hairline outline-none"
                              >
                                <option value="read_write">可读写</option>
                                <option value="read_only">仅只读</option>
                              </select>
                            )}
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </div>
              )}

              <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                <div className="flex flex-col gap-1">
                  <label htmlFor="browse-slug" className="text-[12px] font-medium text-ink-2">
                    {projectId ? "目录标识 / 默认别名" : "目录标识（不可变）"}
                  </label>
                  <input
                    id="browse-slug"
                    type="text"
                    value={slug}
                    onChange={(ev) => {
                      setSlug(ev.target.value.toLowerCase());
                      setSlugTouched(true);
                    }}
                    placeholder="例如 alex"
                    className="h-9 w-full rounded-[8px] border border-line-strong bg-inset px-3 font-mono text-[12px] text-ink outline-none placeholder:font-sans placeholder:text-ink-3 focus:border-ink-2 focus:bg-surface"
                  />
                </div>
                <div className="flex flex-col gap-1">
                  <label htmlFor="browse-access" className="text-[12px] font-medium text-ink-2">
                    访问权限
                  </label>
                  <select
                    id="browse-access"
                    value={primaryAccess}
                    onChange={(ev) => setPrimaryAccess(ev.target.value as RepoAccessMode)}
                    className="ade-select-chevron h-9 w-full rounded-[8px] border border-line-strong bg-inset pr-8 pl-3 text-[12.5px] text-ink outline-none focus:border-ink-2 focus:bg-surface"
                  >
                    <option value="read_write">可读写</option>
                    <option value="read_only">仅只读</option>
                  </select>
                </div>
              </div>
            </>
          )}

          {mode === "remote" && (
            <>
              <div className="flex flex-col gap-1.5">
                <label htmlFor="remote-url" className="text-[12px] font-medium text-ink-2">
                  Git 远端地址
                </label>
                <input
                  id="remote-url"
                  type="text"
                  value={remoteUrl}
                  onChange={(ev) => setRemoteUrl(ev.target.value)}
                  placeholder="git@github.com:org/repo.git 或 https://..."
                  autoComplete="off"
                  autoCapitalize="off"
                  spellCheck={false}
                  className="h-9 w-full rounded-[8px] border border-line-strong bg-inset px-3 font-mono text-[12px] text-ink outline-none placeholder:font-sans placeholder:text-ink-3 focus:border-ink-2 focus:bg-surface"
                />
                <p className="text-[11.5px] text-ink-3">
                  由 Alex 在所选主机维护独立裸镜像（bare mirror），执行时派生隔离 worktree；请勿嵌入密码或令牌。
                </p>
              </div>

              <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                <div className="flex flex-col gap-1">
                  <label htmlFor="remote-slug" className="text-[12px] font-medium text-ink-2">
                    仓库标识（不可变）
                  </label>
                  <input
                    id="remote-slug"
                    type="text"
                    value={slug}
                    onChange={(ev) => {
                      setSlug(ev.target.value.toLowerCase());
                      setSlugTouched(true);
                    }}
                    placeholder="例如 core-api"
                    className="h-9 w-full rounded-[8px] border border-line-strong bg-inset px-3 font-mono text-[12px] text-ink outline-none placeholder:font-sans placeholder:text-ink-3 focus:border-ink-2 focus:bg-surface"
                  />
                </div>
                <div className="flex flex-col gap-1">
                  <label htmlFor="remote-name" className="text-[12px] font-medium text-ink-2">
                    显示名称（可选）
                  </label>
                  <input
                    id="remote-name"
                    type="text"
                    value={name}
                    onChange={(ev) => {
                      setName(ev.target.value);
                      setNameTouched(true);
                    }}
                    placeholder="默认与标识一致"
                    className="h-9 w-full rounded-[8px] border border-line-strong bg-inset px-3 text-[12.5px] text-ink outline-none placeholder:text-ink-3 focus:border-ink-2 focus:bg-surface"
                  />
                </div>
              </div>

              <div className="flex flex-col gap-1.5">
                <span className="text-[12px] font-medium text-ink-2">绑定执行主机（至少 1 台）</span>
                <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] bg-inset">
                  {selectableNodes.map((n) => {
                    const d = remoteDrafts[n.id] ?? {
                      selected: false,
                      accessMode: "read_write" as RepoAccessMode,
                      allowPending: n.state !== "online",
                    };
                    const outdated = n.state === "online" && !nodeHasCapability(n, "fs_browse");
                    return (
                      <div key={n.id} className="flex flex-col gap-1.5 px-3 py-2.5">
                        <div className="flex items-center justify-between gap-2">
                          <label className="flex min-w-0 flex-1 cursor-pointer items-center gap-2.5">
                            <input
                              type="checkbox"
                              checked={d.selected}
                              onChange={(ev) =>
                                setRemoteDrafts((prev) => ({
                                  ...prev,
                                  [n.id]: { ...d, selected: ev.target.checked },
                                }))
                              }
                              className="size-3.5 accent-ink"
                            />
                            <NodeIcon
                              node={n}
                              size={15}
                              status={n.state !== "online" ? "offline" : outdated ? "warn" : "none"}
                              ringClassName="ring-[var(--inset)]"
                            />
                            <div className="min-w-0">
                              <div className="truncate text-[12.5px] font-medium text-ink">
                                {n.name || n.id}
                              </div>
                              <div className="truncate text-[11px] text-ink-3">
                                {n.state !== "online"
                                  ? "离线"
                                  : outdated
                                    ? "旧版节点 · 可勾选待校验"
                                    : "在线 · 立即探活"}
                              </div>
                            </div>
                          </label>
                          {d.selected && (
                            <select
                              value={d.accessMode}
                              onChange={(ev) =>
                                setRemoteDrafts((prev) => ({
                                  ...prev,
                                  [n.id]: { ...d, accessMode: ev.target.value as RepoAccessMode },
                                }))
                              }
                              className="ade-select-chevron h-7 rounded-[6px] bg-surface pr-7 pl-2 text-[11.5px] text-ink-2 shadow-hairline outline-none"
                            >
                              <option value="read_write">{repoAccessLabel("read_write")}</option>
                              <option value="read_only">{repoAccessLabel("read_only")}</option>
                            </select>
                          )}
                        </div>
                        {d.selected && (
                          <label className="ml-6 inline-flex cursor-pointer items-center gap-1.5 text-[11.5px] text-ink-3">
                            <input
                              type="checkbox"
                              checked={d.allowPending}
                              onChange={(ev) =>
                                setRemoteDrafts((prev) => ({
                                  ...prev,
                                  [n.id]: { ...d, allowPending: ev.target.checked },
                                }))
                              }
                              className="size-3 accent-ink"
                            />
                            <span>节点离线或旧版超时时先登记为待校验</span>
                          </label>
                        )}
                      </div>
                    );
                  })}
                </div>
              </div>
            </>
          )}

          {mode === "existing" && (
            <div className="flex flex-col gap-1.5">
              <div className="max-h-60 space-y-1 overflow-y-auto rounded-[12px] bg-inset p-1">
                {repositories.map((repo) => {
                  const alreadyLinked = linkedRepoIdsInProject.has(repo.id);
                  const selected = existingRepoId === repo.id;
                  const cat = repoKindCategory(repo);
                  const kindBadge =
                    cat === "directory" ? "普通目录" : cat === "git_local" ? "本机 Git" : "Git";
                  const loc = summarizeRepoLocation(repo, repo.bindings);
                  return (
                    <button
                      key={repo.id}
                      type="button"
                      disabled={alreadyLinked}
                      onClick={() => {
                        setExistingRepoId(repo.id);
                        setAlias(repo.slug);
                      }}
                      className={`flex w-full items-center gap-2.5 rounded-[8px] px-2.5 py-2 text-left transition-colors ${
                        alreadyLinked
                          ? "cursor-not-allowed opacity-55"
                          : selected
                            ? "bg-surface text-ink shadow-hairline"
                            : "hover:bg-hover"
                      }`}
                    >
                      <RepoKindIcon vcsType={repo.vcs_type} tile="sm" />
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="truncate text-[13px] font-medium text-ink">
                            {repo.name || repo.slug}
                          </span>
                          <span className="rounded-[4px] bg-surface px-1.5 py-px text-[10px] font-medium text-ink-3 shadow-[inset_0_0_0_1px_var(--line-soft)]">
                            {kindBadge}
                          </span>
                          {alreadyLinked && (
                            <span className="rounded-[5px] bg-surface px-1.5 py-0.5 text-[10.5px] text-ink-3">
                              已关联
                            </span>
                          )}
                        </div>
                        <div
                          title={loc.fullTitle}
                          className="mt-0.5 flex min-w-0 items-center gap-1 font-mono text-[11px] text-ink-3"
                        >
                          <span className="min-w-0 truncate">{loc.primary}</span>
                          {loc.extraLocalCount > 0 && (
                            <span className="shrink-0 rounded-[4px] bg-surface px-1 text-[10px] text-ink-2">
                              +{loc.extraLocalCount}
                            </span>
                          )}
                          {loc.secondary && (
                            <span className="hidden min-w-0 truncate sm:inline">
                              · {loc.secondary}
                            </span>
                          )}
                        </div>
                      </div>
                      <div className="flex shrink-0 items-center gap-1">
                        {repo.bindings.slice(0, 3).map((b) => (
                          <NodeIcon
                            key={b.id}
                            node={nodeMap.get(b.node_id)}
                            nodeId={b.node_id}
                            size={12}
                            tile="xs"
                          />
                        ))}
                      </div>
                    </button>
                  );
                })}
              </div>
              <p className="px-0.5 text-[11px] text-ink-3">
                仅列出当前空间「{space.name}」的条目。
              </p>
            </div>
          )}

          {activeProjects.length > 0 && (
            <div className={`grid grid-cols-1 gap-2.5 ${projectId ? "sm:grid-cols-2" : ""}`}>
              <div className="flex flex-col gap-1">
                <label htmlFor="repo-link-project" className="text-[12px] font-medium text-ink-2">
                  {mode === "existing" ? "目标项目" : "关联到项目（可选）"}
                </label>
                <select
                  id="repo-link-project"
                  value={projectId}
                  onChange={(ev) => {
                    const nextPid = ev.target.value;
                    setProjectId(nextPid);
                    if (mode === "existing") {
                      const nextProj = projects.find((p) => p.id === nextPid) ?? null;
                      const linkedSet = new Set((nextProj?.repositories ?? []).map((r) => r.repository_id));
                      if (!existingRepoId || linkedSet.has(existingRepoId)) {
                        const first = repositories.find((r) => !linkedSet.has(r.id)) ?? null;
                        setExistingRepoId(first?.id ?? "");
                        setAlias(first?.slug ?? "");
                      }
                    }
                  }}
                  className="ade-select-chevron h-9 w-full rounded-[8px] border border-line-strong bg-inset pr-8 pl-3 text-[12.5px] text-ink outline-none focus:border-ink-2 focus:bg-surface"
                >
                  {mode !== "existing" && <option value="">暂不关联，仅登记到空间</option>}
                  {activeProjects.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.title} ({p.slug})
                    </option>
                  ))}
                </select>
              </div>
              {projectId && (
                <div className="flex flex-col gap-1">
                  <label htmlFor="repo-link-alias" className="text-[12px] font-medium text-ink-2">
                    项目内目录别名
                  </label>
                  <input
                    id="repo-link-alias"
                    type="text"
                    value={alias}
                    onChange={(ev) => setAlias(ev.target.value.toLowerCase())}
                    placeholder={slug || "默认与标识一致"}
                    className="h-9 w-full rounded-[8px] border border-line-strong bg-inset px-3 font-mono text-[12px] text-ink outline-none placeholder:font-sans placeholder:text-ink-3 focus:border-ink-2 focus:bg-surface"
                  />
                </div>
              )}
            </div>
          )}

          <div className="flex flex-wrap items-center gap-4 text-[12px] text-ink-2">
            {projectId && (
              <label className="inline-flex cursor-pointer items-center gap-1.5">
                <input
                  type="checkbox"
                  checked={isPrimary}
                  onChange={(ev) => setIsPrimary(ev.target.checked)}
                  className="size-3.5 accent-ink"
                />
                <span>设为项目主仓</span>
              </label>
            )}
            {mode !== "existing" && (mode === "remote" || detectedIsShareableGit) && (
              <label className="inline-flex cursor-pointer items-center gap-1.5">
                <input
                  type="checkbox"
                  checked={reuseRemote}
                  onChange={(ev) => setReuseRemote(ev.target.checked)}
                  className="size-3.5 accent-ink"
                />
                <span>同空间已有相同远端时自动复用</span>
              </label>
            )}
          </div>

          {errorText && (
            <div className="rounded-[10px] bg-[var(--red-tint)] px-3 py-2 text-[12px] leading-relaxed text-[var(--red)]">
              {errorText}
            </div>
          )}
        </div>

        <div className="flex items-center justify-between gap-3 border-t border-line-soft px-5 py-3 sm:px-6">
          <div className="min-w-0 truncate text-[11.5px] text-ink-3">{footerHint()}</div>
          <div className="flex shrink-0 items-center gap-2">
            <Button type="button" variant="secondary" size="sm" disabled={submitting} onClick={onClose}>
              取消
            </Button>
            <Button
              type="submit"
              variant="primary"
              size="sm"
              disabled={
                submitting ||
                (space.lock_node_boundary && previewDerived.length > 0) ||
                (mode === "existing" && !existingRepoId)
              }
            >
              {submitting && <Loader2 className="size-3.5 animate-spin" />}
              {submitLabel}
            </Button>
          </div>
        </div>
      </form>
    </div>
  );
}

function formatSubmitErr(err: unknown, nodeMap: Map<string, NodeDTO>): string {
  const locked = extractNodeBoundaryLocked(err);
  if (locked) {
    const names = Array.from(new Set(locked.map((r) => resolveNodeDisplayName(r.node_id, nodeMap)))).join("、");
    return names
      ? `当前空间已锁定节点边界，拒绝自动派生主机 ${names}。`
      : "当前空间已锁定节点边界，无法添加边界外的主机。";
  }
  if (err instanceof ApiError && err.code === "single_node_only") {
    return "普通目录或未配置 SSH/HTTPS 远端的本地 Git 仓库仅支持绑定单台主机。";
  }
  return err instanceof Error ? err.message : "保存失败，请稍后重试。";
}
