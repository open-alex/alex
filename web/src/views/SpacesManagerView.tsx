import { useCallback, useEffect, useMemo, useState } from "react";
import { ArrowUpRight, ChevronRight, Lock, Menu, PanelLeft, Plus, Trash2 } from "lucide-react";
import {
  ApiError,
  api,
  type NodeDTO,
  type ProjectDTO,
  type ProjectMutationResponse,
  type RepoNodeBindingDTO,
  type RepositoryDTO,
  type RepositoryMutationResponse,
  type SpaceDTO,
  type SpaceNodePolicyMode,
  type SpaceNotifyMode,
  type SpaceSubscriptionState,
  type SpaceTone,
} from "../api/client";
import { NodeIcon } from "../components/ade/NodeIcon";
import {
  ProjectEditorModal,
  ProjectNodePolicyModal,
} from "../components/ade/ProjectModals";
import {
  RegisterRepoModal,
  type RegisterRepoPickerMode,
} from "../components/ade/RegisterRepoModal";
import {
  BindRepoNodeModal,
  ConfirmManagedCleanupModal,
  RepositoryDetailDrawer,
} from "../components/ade/RepositoryModals";
import { SlidingTabs, type SlidingTabItem } from "../components/ade/SlidingTabs";
import { SpaceProjectsTab } from "../components/ade/SpaceProjectsTab";
import { SpaceRepositoriesTab } from "../components/ade/SpaceRepositoriesTab";
import { Button } from "../components/beautifui/Button";
import {
  RESERVED_SPACE_IDS,
  SPACE_TONES,
  formatSpaceNodeSummary,
  getSpaceBlockingReasons,
  getSpaceToneStyle,
  subscriptionStateLabel,
} from "../lib/spaces";
import {
  extractNodeBoundaryLocked,
  formatAutoExpansionToast,
  formatUsageSummaryLine,
  resolveNodeDisplayName,
} from "../lib/topology";

export type SpaceDetailTab = "overview" | "projects" | "repos";

interface SpacesManagerViewProps {
  spaces: SpaceDTO[];
  nodes: NodeDTO[];
  initialSelectedId?: string | null;
  initialTab?: SpaceDetailTab;
  refreshToken: number;
  onEnterSpace: (spaceId: string) => void;
  onOpenCreate: () => void;
  onOpenMobileRail: () => void;
  showSidebarToggle?: boolean;
  onExpandSidebar?: () => void;
  onRefreshSpaces: () => Promise<void>;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

type FilterKey = "all" | SpaceSubscriptionState;

type CleanupPromptState =
  | { kind: "unbind"; repo: RepositoryDTO; binding: RepoNodeBindingDTO }
  | { kind: "delete-repo"; repo: RepositoryDTO }
  | { kind: "delete-project"; project: ProjectDTO };

const SELECT_BG = "ade-select-chevron";

const POLICY_MODE_TABS: readonly SlidingTabItem<SpaceNodePolicyMode>[] = [
  { id: "all", label: "全部节点" },
  { id: "explicit", label: "仅指定节点" },
];

export default function SpacesManagerView({
  spaces,
  nodes,
  initialSelectedId,
  initialTab = "overview",
  refreshToken,
  onEnterSpace,
  onOpenCreate,
  onOpenMobileRail,
  showSidebarToggle = false,
  onExpandSidebar,
  onRefreshSpaces,
  onNotify,
}: SpacesManagerViewProps) {
  const [filter, setFilter] = useState<FilterKey>("all");
  const [selectedId, setSelectedId] = useState<string>(initialSelectedId || spaces[0]?.id || "");
  const [activeTab, setActiveTab] = useState<SpaceDetailTab>(initialTab);
  const [detail, setDetail] = useState<SpaceDTO | null>(null);
  const [loadingDetail, setLoadingDetail] = useState(false);

  // Space projects & repositories state
  const [projects, setProjects] = useState<ProjectDTO[]>([]);
  const [includeArchived, setIncludeArchived] = useState(false);
  const [loadingProjects, setLoadingProjects] = useState(false);
  const [repositories, setRepositories] = useState<RepositoryDTO[]>([]);
  const [loadingRepos, setLoadingRepos] = useState(false);
  const [highlightedRepoId, setHighlightedRepoId] = useState<string | null>(null);
  const [highlightedProjectId, setHighlightedProjectId] = useState<string | null>(null);
  const [indexingId, setIndexingId] = useState<string | null>(null);
  const [verifyingKey, setVerifyingKey] = useState<string | null>(null);

  // Modals & inspector drawer
  const [registerRepoOpen, setRegisterRepoOpen] = useState(false);
  const [registerInitialProjectId, setRegisterInitialProjectId] = useState("");
  const [registerInitialMode, setRegisterInitialMode] = useState<RegisterRepoPickerMode>("browse");
  const [projectEditorTarget, setProjectEditorTarget] = useState<ProjectDTO | null | undefined>(
    undefined,
  );
  const [policyProject, setPolicyProject] = useState<ProjectDTO | null>(null);
  const [bindNodeRepo, setBindNodeRepo] = useState<RepositoryDTO | null>(null);
  const [detailRepoId, setDetailRepoId] = useState<string | null>(null);
  const [cleanupPrompt, setCleanupPrompt] = useState<CleanupPromptState | null>(null);
  const [cleanupBusy, setCleanupBusy] = useState(false);

  // Metadata form fields
  const [editName, setEditName] = useState("");
  const [editDesc, setEditDesc] = useState("");
  const [editTone, setEditTone] = useState<SpaceTone>("accent");
  const [savingMeta, setSavingMeta] = useState(false);
  const [savingSub, setSavingSub] = useState(false);
  const [savingPolicy, setSavingPolicy] = useState(false);
  const [boundaryError, setBoundaryError] = useState<string | null>(null);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);

  useEffect(() => {
    if (initialSelectedId && spaces.some((s) => s.id === initialSelectedId)) {
      setSelectedId(initialSelectedId);
    }
  }, [initialSelectedId, spaces]);

  useEffect(() => {
    setActiveTab(initialTab);
  }, [initialTab]);

  useEffect(() => {
    if (spaces.length === 0) {
      setSelectedId("");
      setDetail(null);
      return;
    }
    if (!selectedId || !spaces.some((s) => s.id === selectedId)) {
      setSelectedId(spaces[0].id);
    }
  }, [spaces, selectedId]);

  const loadDetail = useCallback(
    async (id: string) => {
      if (!id) return;
      setLoadingDetail(true);
      try {
        const full = await api.getSpace(id);
        setDetail(full);
        setEditName(full.name);
        setEditDesc(full.description || "");
        setEditTone(full.tone || "accent");
      } catch (err) {
        if (!(err instanceof ApiError && err.status === 404)) {
          onNotify("error", err instanceof Error ? err.message : "加载空间详情失败");
        }
      } finally {
        setLoadingDetail(false);
      }
    },
    [onNotify],
  );

  const loadProjects = useCallback(
    async (id: string, withArchived: boolean) => {
      if (!id) return;
      setLoadingProjects(true);
      try {
        const list = await api.listProjects(id, withArchived);
        setProjects(list ?? []);
      } catch (err) {
        onNotify("error", err instanceof Error ? err.message : "加载项目列表失败");
      } finally {
        setLoadingProjects(false);
      }
    },
    [onNotify],
  );

  const loadRepositories = useCallback(
    async (id: string) => {
      if (!id) return;
      setLoadingRepos(true);
      try {
        const list = await api.listRepositories(id);
        setRepositories(list ?? []);
      } catch (err) {
        onNotify("error", err instanceof Error ? err.message : "加载代码仓库失败");
      } finally {
        setLoadingRepos(false);
      }
    },
    [onNotify],
  );

  const reloadAllForSpace = useCallback(
    async (id: string, withArchived = includeArchived) => {
      await Promise.all([
        loadDetail(id),
        loadProjects(id, withArchived),
        loadRepositories(id),
        onRefreshSpaces(),
      ]);
    },
    [includeArchived, loadDetail, loadProjects, loadRepositories, onRefreshSpaces],
  );

  useEffect(() => {
    setBoundaryError(null);
    setConfirmDelete(false);
    setDetailRepoId(null);
    setHighlightedRepoId(null);
    if (!selectedId) {
      setProjects([]);
      setRepositories([]);
      return;
    }
    const summary = spaces.find((s) => s.id === selectedId);
    if (summary) {
      setEditName(summary.name);
      setEditDesc(summary.description || "");
      setEditTone(summary.tone || "accent");
    }
    void loadDetail(selectedId);
    void loadRepositories(selectedId);
  }, [selectedId, refreshToken, loadDetail, loadRepositories]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!selectedId) return;
    void loadProjects(selectedId, includeArchived);
  }, [selectedId, includeArchived, refreshToken, loadProjects]);

  useEffect(() => {
    if (!highlightedRepoId) return;
    const timer = window.setTimeout(() => setHighlightedRepoId(null), 2600);
    return () => window.clearTimeout(timer);
  }, [highlightedRepoId]);

  useEffect(() => {
    if (!highlightedProjectId) return;
    const timer = window.setTimeout(() => setHighlightedProjectId(null), 2600);
    return () => window.clearTimeout(timer);
  }, [highlightedProjectId]);

  const counts = useMemo(
    () => ({
      all: spaces.length,
      active: spaces.filter((s) => s.subscription.state === "active").length,
      muted: spaces.filter((s) => s.subscription.state === "muted").length,
      hidden: spaces.filter((s) => s.subscription.state === "hidden").length,
    }),
    [spaces],
  );

  const filteredSpaces = useMemo(
    () => (filter === "all" ? spaces : spaces.filter((s) => s.subscription.state === filter)),
    [spaces, filter],
  );

  const current = useMemo(() => {
    if (detail && detail.id === selectedId) return detail;
    return spaces.find((s) => s.id === selectedId) ?? spaces[0] ?? null;
  }, [detail, selectedId, spaces]);

  const nodeMap = useMemo(() => {
    const m = new Map<string, NodeDTO>();
    for (const n of nodes) m.set(n.id, n);
    return m;
  }, [nodes]);

  const allNodeEntries = useMemo(() => {
    const seen = new Set<string>();
    const list: { id: string; label: string; online: boolean; node?: NodeDTO }[] = [];
    for (const n of nodes) {
      seen.add(n.id);
      list.push({ id: n.id, label: n.name || n.id, online: n.state === "online", node: n });
    }
    if (current) {
      for (const id of [
        ...current.node_binding.explicit_node_ids,
        ...current.node_binding.derived_node_ids,
      ]) {
        if (seen.has(id)) continue;
        seen.add(id);
        const match = nodeMap.get(id);
        list.push({
          id,
          label: match?.name || id,
          online: match?.state === "online",
          node: match,
        });
      }
    }
    return list;
  }, [nodes, current, nodeMap]);

  const derivedSourceByNode = useMemo(() => {
    const map = new Map<string, { label: string; repoId?: string }>();
    if (!current) return map;
    for (const r of current.node_binding.derived_reasons) {
      if (map.has(r.node_id)) continue;
      map.set(r.node_id, {
        label: r.source_label || r.source_id,
        repoId: r.source_type === "repository" ? r.source_id : undefined,
      });
    }
    return map;
  }, [current]);

  const detailRepo = useMemo(
    () => (detailRepoId ? repositories.find((r) => r.id === detailRepoId) ?? null : null),
    [detailRepoId, repositories],
  );

  const activeProjectCount = useMemo(() => {
    if (current?.usage) return current.usage.projects;
    return projects.filter((p) => p.status === "active").length;
  }, [current, projects]);

  const repoCount = current?.usage?.repositories ?? repositories.length;

  const detailTabs = useMemo<SlidingTabItem<SpaceDetailTab>[]>(
    () => [
      { id: "overview", label: "概览与策略" },
      {
        id: "projects",
        label: (
          <span className="inline-flex items-center gap-1.5">
            <span>项目</span>
            <span className="text-[11px] font-normal text-ink-3 tabular-nums">
              {activeProjectCount}
            </span>
          </span>
        ),
      },
      {
        id: "repos",
        label: (
          <span className="inline-flex items-center gap-1.5">
            <span>目录与仓库</span>
            <span className="text-[11px] font-normal text-ink-3 tabular-nums">{repoCount}</span>
          </span>
        ),
      },
    ],
    [activeProjectCount, repoCount],
  );

  const jumpToRepo = useCallback((repoId: string) => {
    setActiveTab("repos");
    setHighlightedRepoId(repoId);
    window.requestAnimationFrame(() => {
      document.getElementById(`repo-entry-${repoId}`)?.scrollIntoView({
        behavior: "smooth",
        block: "center",
      });
    });
  }, []);

  const jumpToProject = useCallback(
    (projectId: string) => {
      setDetailRepoId(null);
      const visible = projects.some((p) => p.id === projectId);
      if (!visible && !includeArchived) {
        setIncludeArchived(true);
      }
      setActiveTab("projects");
      setHighlightedProjectId(projectId);
      window.setTimeout(
        () => {
          document.getElementById(`project-entry-${projectId}`)?.scrollIntoView({
            behavior: "smooth",
            block: "center",
          });
        },
        visible ? 30 : 220,
      );
    },
    [projects, includeArchived],
  );

  const handleSaveMeta = async () => {
    if (!current || savingMeta) return;
    const trimmedName = editName.trim();
    if (!trimmedName) {
      onNotify("error", "显示名称不能为空");
      return;
    }
    setSavingMeta(true);
    try {
      const updated = await api.updateSpace(current.id, {
        name: trimmedName,
        description: editDesc.trim(),
        tone: editTone,
      });
      setDetail(updated);
      await onRefreshSpaces();
      onNotify("success", `已保存「${updated.name}」基础信息`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存基础信息失败");
    } finally {
      setSavingMeta(false);
    }
  };

  const handleSetDefault = async () => {
    if (!current || current.is_default || savingMeta) return;
    setSavingMeta(true);
    try {
      const updated = await api.updateSpace(current.id, { is_default: true });
      setDetail(updated);
      await onRefreshSpaces();
      onNotify("success", `已将「${updated.name}」设为默认空间`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "设置默认空间失败");
    } finally {
      setSavingMeta(false);
    }
  };

  const handleUpdateSubscription = async (patch: {
    state?: SpaceSubscriptionState;
    pinned?: boolean;
    notify_mode?: SpaceNotifyMode;
  }) => {
    if (!current || savingSub) return;
    setSavingSub(true);
    try {
      const updated = await api.updateSpaceSubscription(current.id, patch);
      setDetail(updated);
      await onRefreshSpaces();
      if (patch.state) {
        onNotify("info", `「${updated.name}」已切换为${subscriptionStateLabel(patch.state)}`);
      } else if (patch.notify_mode) {
        onNotify("success", "已更新外发通知偏好");
      }
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "更新订阅状态失败");
    } finally {
      setSavingSub(false);
    }
  };

  const applyNodePolicy = async (
    nextMode: SpaceNodePolicyMode,
    options?: { explicitIds?: string[]; lockBoundary?: boolean; removedDerivedId?: string },
  ) => {
    if (!current || savingPolicy) return;
    setSavingPolicy(true);
    setBoundaryError(null);
    try {
      const res = await api.updateSpaceNodePolicy(current.id, {
        node_policy_mode: nextMode,
        ...(options?.lockBoundary !== undefined ? { lock_node_boundary: options.lockBoundary } : {}),
        ...(options?.explicitIds !== undefined ? { explicit_node_ids: options.explicitIds } : {}),
      });
      setDetail(res.space);
      await Promise.all([loadProjects(current.id, includeArchived), onRefreshSpaces()]);
      const expMsg = formatAutoExpansionToast(res.auto_expanded, nodeMap);
      if (expMsg && res.space.node_binding.derived_node_ids.length > 0) {
        onNotify("info", expMsg);
      } else if (options?.removedDerivedId) {
        onNotify(
          "info",
          `${resolveNodeDisplayName(options.removedDerivedId, nodeMap)} 已移出显式列表，仍因下级绑定保留`,
        );
      } else if (options?.lockBoundary !== undefined) {
        onNotify("success", options.lockBoundary ? "已锁定节点边界" : "已允许自动向上派生");
      }
    } catch (err) {
      const lockedReasons = extractNodeBoundaryLocked(err);
      if (lockedReasons !== null) {
        const names = [...new Set(lockedReasons.map((r) => resolveNodeDisplayName(r.node_id, nodeMap)))];
        setBoundaryError(
          names.length > 0
            ? `存在派生主机 ${names.join("、")}，请先加入显式列表或解除对应仓库关联。`
            : err instanceof Error
              ? err.message
              : "存在派生主机，无法锁定边界。",
        );
      } else {
        onNotify("error", err instanceof Error ? err.message : "更新节点策略失败");
      }
    } finally {
      setSavingPolicy(false);
    }
  };

  const handleToggleExplicitNode = (nodeId: string) => {
    if (!current) return;
    const explicit = current.node_binding.explicit_node_ids;
    const derived = current.node_binding.derived_node_ids;
    const isExplicit = explicit.includes(nodeId);
    const next = isExplicit ? explicit.filter((x) => x !== nodeId) : [...explicit, nodeId];
    void applyNodePolicy("explicit", {
      explicitIds: next,
      removedDerivedId: isExplicit && derived.includes(nodeId) ? nodeId : undefined,
    });
  };

  const handleDeleteSpace = async () => {
    if (!current || deleting) return;
    setDeleting(true);
    try {
      const deletedName = current.name;
      await api.deleteSpace(current.id);
      setConfirmDelete(false);
      await onRefreshSpaces();
      onNotify("success", `已删除空间「${deletedName}」`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "删除空间失败");
    } finally {
      setDeleting(false);
    }
  };

  const handleRepoCreated = async (res: RepositoryMutationResponse) => {
    if (!current) return;
    await reloadAllForSpace(current.id);
    const expMsg = formatAutoExpansionToast(res.auto_expanded, nodeMap);
    const base = res.reused
      ? `已复用仓库「${res.repository.name}」`
      : `已添加「${res.repository.name}」`;
    onNotify(expMsg ? "info" : "success", expMsg ? `${base}；${expMsg}` : base);
  };

  const handleRepoBound = async (res: RepositoryMutationResponse) => {
    if (!current) return;
    await reloadAllForSpace(current.id);
    const expMsg = formatAutoExpansionToast(res.auto_expanded, nodeMap);
    onNotify(expMsg ? "info" : "success", expMsg ? `绑定成功；${expMsg}` : "主机绑定已校验并保存");
  };

  const handleRetryIndex = async (repo: RepositoryDTO) => {
    if (!current || indexingId || current.id !== repo.space_id) return;
    setIndexingId(repo.id);
    try {
      const result = await api.retryRepositoryIndex(repo.id);
      if (result.error || result.skipped || !result.fetched || !result.revision || !result.profile_path) {
        onNotify("error", result.skipped && !result.error
          ? "已有作业或等待确认，本次未重复执行"
          : "未能核实远端版本，请检查仓库连接");
        return;
      }
      const updated = await api.getRepository(repo.id);
      setRepositories(list => list.map(r => r.id === repo.id ? updated : r));
      if (updated.profile_revision !== result.revision || updated.last_profile_error) {
        onNotify("error", "写入后的仓库版本仍需核对");
        return;
      }
      onNotify("success", `${repo.name} 基础索引已更新 · ${result.revision.slice(0, 10)}`);
    } catch {
      onNotify("error", "基础索引未确认，请检查节点在线状态和远端连接");
    } finally {
      setIndexingId(null);
    }
  };

  const handleVerifyBinding = async (repo: RepositoryDTO, binding: RepoNodeBindingDTO) => {
    if (!current) return;
    const key = `${repo.id}:${binding.node_id}`;
    setVerifyingKey(key);
    try {
      const updated = await api.verifyRepositoryNodeBinding(repo.id, binding.node_id);
      await Promise.all([loadRepositories(current.id), loadProjects(current.id, includeArchived)]);
      const host = resolveNodeDisplayName(binding.node_id, nodeMap);
      if (updated.verify_status === "ok_rw" || updated.verify_status === "ok_ro") {
        onNotify("success", `${repo.name} · ${host} 校验通过`);
      } else {
        onNotify("error", `${repo.name} · ${host} 校验未通过：${updated.last_error || updated.verify_status}`);
      }
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "重新校验失败");
    } finally {
      setVerifyingKey(null);
    }
  };

  const handleProjectSaved = async (res: ProjectMutationResponse, isEdit: boolean) => {
    if (!current) return;
    await reloadAllForSpace(current.id);
    const expMsg = formatAutoExpansionToast(res.auto_expanded, nodeMap);
    const linkedCount = res.project.repositories.length;
    const base = isEdit
      ? `已更新项目「${res.project.title}」`
      : linkedCount > 0
        ? `已创建项目「${res.project.title}」并关联 ${linkedCount} 项目录/仓库`
        : `已创建项目「${res.project.title}」`;
    onNotify(expMsg ? "info" : "success", expMsg ? `${base}；${expMsg}` : base);
  };

  const handleProjectPolicySaved = async (res: ProjectMutationResponse) => {
    if (!current) return;
    await reloadAllForSpace(current.id);
    const expMsg = formatAutoExpansionToast(res.auto_expanded, nodeMap);
    onNotify(expMsg ? "info" : "success", expMsg ? `主机策略已更新；${expMsg}` : "项目主机策略已更新");
  };

  const handleProjectRepoLinked = async (res: ProjectMutationResponse) => {
    if (!current) return;
    await reloadAllForSpace(current.id);
    const expMsg = formatAutoExpansionToast(res.auto_expanded, nodeMap);
    onNotify(expMsg ? "info" : "success", expMsg ? `仓库已关联；${expMsg}` : "仓库已关联到项目");
  };

  const handleUnlinkProjectRepoById = async (
    projectId: string,
    projectTitle: string,
    repoId: string,
    alias: string,
  ) => {
    if (!current) return;
    try {
      await api.unlinkProjectRepository(projectId, repoId);
      await reloadAllForSpace(current.id);
      onNotify("info", `已从「${projectTitle}」解除关联 ${alias}`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "解除关联失败");
    }
  };

  const handleUnlinkProjectRepo = async (project: ProjectDTO, repoId: string, alias: string) => {
    await handleUnlinkProjectRepoById(project.id, project.title, repoId, alias);
  };

  const handleToggleProjectArchive = async (project: ProjectDTO) => {
    if (!current) return;
    const nextStatus = project.status === "archived" ? "active" : "archived";
    try {
      const res = await api.updateProject(project.id, { status: nextStatus });
      await reloadAllForSpace(current.id);
      const expMsg = formatAutoExpansionToast(res.auto_expanded, nodeMap);
      const base =
        nextStatus === "archived"
          ? `已归档项目「${project.title}」`
          : `已恢复项目「${project.title}」`;
      onNotify("info", expMsg ? `${base}；${expMsg}` : base);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "更新项目状态失败");
    }
  };

  const handleConfirmCleanup = async (cleanupManaged: boolean) => {
    if (!current || !cleanupPrompt) return;
    setCleanupBusy(true);
    try {
      if (cleanupPrompt.kind === "unbind") {
        const res = await api.unbindRepositoryNode(
          cleanupPrompt.repo.id,
          cleanupPrompt.binding.node_id,
          cleanupManaged,
        );
        await reloadAllForSpace(current.id);
        onNotify(
          res.cleanup_warning ? "info" : "success",
          res.cleanup_warning
            ? `已解绑主机（镜像清理提示：${res.cleanup_warning}）`
            : `已解绑主机「${resolveNodeDisplayName(cleanupPrompt.binding.node_id, nodeMap)}」`,
        );
      } else if (cleanupPrompt.kind === "delete-repo") {
        await api.deleteRepository(cleanupPrompt.repo.id, cleanupManaged);
        if (detailRepoId === cleanupPrompt.repo.id) setDetailRepoId(null);
        await reloadAllForSpace(current.id);
        onNotify("success", `已删除仓库「${cleanupPrompt.repo.name}」`);
      } else {
        await api.deleteProject(cleanupPrompt.project.id);
        await reloadAllForSpace(current.id);
        onNotify("success", `已删除项目「${cleanupPrompt.project.title}」`);
      }
      setCleanupPrompt(null);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "操作失败");
    } finally {
      setCleanupBusy(false);
    }
  };

  const blockers = getSpaceBlockingReasons(current?.usage);
  const isReserved = current
    ? RESERVED_SPACE_IDS.has(current.id) || current.id.startsWith("_")
    : false;
  const canDelete = Boolean(
    current && current.usage && !current.is_default && !isReserved && blockers.length === 0,
  );
  const currentTone = getSpaceToneStyle(current?.tone);
  const metaDirty = Boolean(
    current &&
      (editName.trim() !== current.name ||
        editDesc.trim() !== (current.description || "") ||
        editTone !== current.tone),
  );

  const openRegisterModal = (initialPid = "", initialMode: RegisterRepoPickerMode = "browse") => {
    setRegisterInitialProjectId(initialPid);
    setRegisterInitialMode(initialMode);
    setRegisterRepoOpen(true);
  };

  return (
    <div className="flex h-full min-h-0 w-full min-w-0 flex-col overflow-x-hidden bg-page">
      <header className="flex h-[54px] shrink-0 items-center justify-between gap-2 border-b border-line px-3.5 sm:px-6">
        <div className="flex min-w-0 items-center gap-2.5">
          <button
            type="button"
            aria-label="打开侧栏"
            onClick={onOpenMobileRail}
            className="inline-flex size-7 shrink-0 items-center justify-center rounded-lg text-ink-3 hover:bg-hover hover:text-ink md:hidden"
          >
            <Menu className="size-4" />
          </button>
          {showSidebarToggle && onExpandSidebar && (
            <button
              type="button"
              title="展开侧栏 (⌘B)"
              aria-label="展开侧栏"
              onClick={onExpandSidebar}
              className="hidden size-7 shrink-0 items-center justify-center rounded-lg text-ink-3 transition-colors hover:bg-hover hover:text-ink md:inline-flex"
            >
              <PanelLeft className="size-4" />
            </button>
          )}
          <h1 className="hidden truncate text-[14px] font-semibold tracking-tight text-ink sm:block">
            空间管理与关注
          </h1>
          <span className="hidden text-[12px] text-ink-3 tabular-nums sm:inline">
            {spaces.length} 个空间
          </span>
          {current ? (
            <span className="inline-flex min-w-0 items-center gap-2 text-[14px] font-semibold text-ink sm:hidden">
              <span className={`size-2 shrink-0 rounded-full ${currentTone.dotClass}`} />
              <span className="truncate">{current.name}</span>
            </span>
          ) : (
            <span className="text-[14px] font-semibold text-ink sm:hidden">空间管理</span>
          )}
        </div>

        <div className="flex shrink-0 items-center gap-2">
          {current && activeTab === "projects" && (
            <Button
              type="button"
              variant="primary"
              size="xs"
              className="sm:hidden"
              onClick={() => setProjectEditorTarget(null)}
            >
              <Plus className="size-3.5" />
              <span>新建项目</span>
            </Button>
          )}
          {current && activeTab === "repos" && (
            <Button
              type="button"
              variant="primary"
              size="xs"
              className="sm:hidden"
              onClick={() => openRegisterModal("")}
            >
              <Plus className="size-3.5" />
              <span>添加目录</span>
            </Button>
          )}
          <Button
            type="button"
            variant={activeTab === "overview" ? "primary" : "secondary"}
            size="xs"
            className={activeTab !== "overview" ? "hidden sm:inline-flex" : ""}
            onClick={onOpenCreate}
          >
            <Plus className="size-3.5" />
            <span>新建空间</span>
          </Button>
        </div>
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto lg:grid lg:grid-cols-[276px_minmax(0,1fr)] lg:overflow-hidden">
        {/* Left Master Space List */}
        <div className="flex min-w-0 flex-col border-b border-line px-3 py-3 lg:min-h-0 lg:border-r lg:border-b-0 lg:px-3.5 lg:py-4">
          <div className="mb-2.5 flex flex-wrap gap-1 px-0.5">
            {(
              [
                ["all", `全部 ${counts.all}`],
                ["active", `关注 ${counts.active}`],
                ["muted", `静音 ${counts.muted}`],
                ["hidden", `隐藏 ${counts.hidden}`],
              ] as [FilterKey, string][]
            ).map(([key, label]) => (
              <button
                key={key}
                type="button"
                onClick={() => setFilter(key)}
                className={`h-[25px] rounded-full px-2.5 text-[11.5px] font-medium transition-colors tabular-nums ${
                  filter === key
                    ? "bg-ink text-canvas"
                    : "text-ink-3 hover:bg-hover hover:text-ink"
                }`}
              >
                {label}
              </button>
            ))}
          </div>

          <div className="flex gap-2 overflow-x-auto pb-1 lg:min-h-0 lg:flex-1 lg:flex-col lg:gap-1.5 lg:overflow-x-visible lg:overflow-y-auto lg:pb-0">
            {filteredSpaces.length === 0 ? (
              <div className="w-full py-6 text-center text-[12.5px] text-ink-3">
                当前筛选下暂无空间
              </div>
            ) : (
              filteredSpaces.map((sp) => {
                const spTone = getSpaceToneStyle(sp.tone);
                const selected = sp.id === current?.id;
                return (
                  <button
                    key={sp.id}
                    type="button"
                    onClick={() => setSelectedId(sp.id)}
                    className={`flex min-w-[168px] shrink-0 flex-col gap-1 rounded-[13px] px-3 py-2.5 text-left transition-all lg:w-full lg:min-w-0 ${
                      selected
                        ? "bg-surface shadow-[0_0_0_1px_var(--line-strong),0_2px_8px_oklch(0_0_0/0.04)] dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.05),0_0_0_1px_rgb(255_255_255/0.11)]"
                        : "hover:bg-hover"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="flex min-w-0 items-center gap-2">
                        <span className={`size-2 shrink-0 rounded-full ${spTone.dotClass}`} />
                        <span className="truncate text-[13.5px] font-medium text-ink">
                          {sp.name}
                        </span>
                      </span>
                      {sp.is_default && (
                        <span
                          className={`shrink-0 rounded-full px-1.5 py-0.5 text-[10px] font-medium ${spTone.pillClass}`}
                        >
                          默认
                        </span>
                      )}
                    </div>
                    <p className="hidden truncate pl-4 text-[12px] text-ink-3 lg:block">
                      {sp.description || "暂无描述"}
                    </p>
                    <div className="flex items-center justify-between gap-2 pl-4 text-[11.5px] text-ink-3 tabular-nums">
                      <span className="truncate">{formatSpaceNodeSummary(sp, nodes.length)}</span>
                      <span className="hidden lg:inline">
                        {subscriptionStateLabel(sp.subscription.state)}
                      </span>
                    </div>
                  </button>
                );
              })
            )}
          </div>
        </div>

        {/* Right Detail Reading Canvas */}
        <div className="min-w-0 px-3.5 py-4 sm:px-8 sm:py-7 lg:min-h-0 lg:overflow-y-auto">
          {!current ? (
            <div className="py-16 text-center text-[13px] text-ink-3">请选择或新建一个空间</div>
          ) : (
            <div className="mx-auto flex w-full max-w-[760px] min-w-0 flex-col gap-5 pb-12">
              {/* Desktop Hero */}
              <div className="hidden items-start justify-between gap-4 sm:flex">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-baseline gap-2.5">
                    <h2 className="inline-flex items-center gap-2.5 text-[20px] font-semibold tracking-tight text-ink">
                      <span className={`size-2.5 shrink-0 rounded-full ${currentTone.dotClass}`} />
                      <span className="truncate">{current.name}</span>
                    </h2>
                    <span className="font-mono text-[12px] text-ink-3">{current.id}</span>
                  </div>
                  {current.description && (
                    <p className="mt-1 pl-5 text-[13px] text-ink-2">{current.description}</p>
                  )}
                </div>
                <div className="flex shrink-0 items-center gap-2">
                  {!current.is_default && (
                    <Button
                      type="button"
                      variant="quiet"
                      size="sm"
                      disabled={savingMeta}
                      className="text-ink-2"
                      onClick={() => void handleSetDefault()}
                    >
                      设为默认
                    </Button>
                  )}
                  {current.subscription.state !== "hidden" && (
                    <Button
                      type="button"
                      variant="secondary"
                      size="sm"
                      onClick={() => onEnterSpace(current.id)}
                    >
                      进入总台
                    </Button>
                  )}
                </div>
              </div>

              {/* 3-Tab Segmented Switcher + Contextual Single Primary CTA */}
              <div className="flex items-center justify-between gap-3">
                <SlidingTabs
                  items={detailTabs}
                  value={activeTab}
                  onChange={setActiveTab}
                  variant="segmented"
                  className="grid w-full grid-cols-3 p-[3px] sm:inline-flex sm:w-fit [&>button]:h-7 [&>button]:px-3 [&>button]:text-[12.5px]"
                  ariaLabel="空间详情分区"
                />
                {activeTab === "projects" && (
                  <Button
                    type="button"
                    variant="primary"
                    size="sm"
                    className="hidden shrink-0 sm:inline-flex"
                    onClick={() => setProjectEditorTarget(null)}
                  >
                    <Plus className="size-3.5" />
                    <span>新建项目</span>
                  </Button>
                )}
                {activeTab === "repos" && (
                  <Button
                    type="button"
                    variant="primary"
                    size="sm"
                    className="hidden shrink-0 sm:inline-flex"
                    onClick={() => openRegisterModal("")}
                  >
                    <Plus className="size-3.5" />
                    <span>添加目录或仓库</span>
                  </Button>
                )}
              </div>

              {activeTab === "projects" && (
                <SpaceProjectsTab
                  projects={projects}
                  repositories={repositories}
                  nodes={nodes}
                  loading={loadingProjects}
                  highlightedProjectId={highlightedProjectId}
                  includeArchived={includeArchived}
                  onToggleArchived={setIncludeArchived}
                  onCreateProject={() => setProjectEditorTarget(null)}
                  onEditProject={(p) => setProjectEditorTarget(p)}
                  onEditPolicy={(p) => setPolicyProject(p)}
                  onLinkRepo={(p) => openRegisterModal(p.id, "existing")}
                  onRegisterAndLinkRepo={(p) => openRegisterModal(p.id, "browse")}
                  onUnlinkRepo={(p, repoId, alias) => void handleUnlinkProjectRepo(p, repoId, alias)}
                  onToggleProjectArchive={(p) => void handleToggleProjectArchive(p)}
                  onDeleteProject={(p) => setCleanupPrompt({ kind: "delete-project", project: p })}
                  onJumpToRepo={jumpToRepo}
                />
              )}

              {activeTab === "repos" && (
                <SpaceRepositoriesTab
                  space={current}
                  repositories={repositories}
                  nodes={nodes}
                  loading={loadingRepos}
                  highlightedRepoId={highlightedRepoId}
                  verifyingKey={verifyingKey}
                  indexingId={indexingId}
                  onRetryIndex={(repo) => void handleRetryIndex(repo)}
                  onRegisterRepo={() => openRegisterModal("")}
                  onOpenBind={(repo) => setBindNodeRepo(repo)}
                  onOpenDetail={(repo) => setDetailRepoId(repo.id)}
                  onVerify={(repo, b) => void handleVerifyBinding(repo, b)}
                  onRequestDelete={(repo) => setCleanupPrompt({ kind: "delete-repo", repo })}
                  onJumpToProject={jumpToProject}
                />
              )}

              {activeTab === "overview" && (
                <div className="flex flex-col gap-4.5">
                  {/* 1. Execution Node Policy */}
                  <section className="flex flex-col gap-4.5 rounded-2xl bg-surface p-5 shadow-card sm:p-6">
                    <div className="flex flex-wrap items-start justify-between gap-3">
                      <div className="min-w-0 flex-1">
                        <h3 className="text-[14px] font-semibold tracking-tight text-ink">
                          执行主机策略
                        </h3>
                        <p className="mt-0.5 text-[12.5px] text-ink-3">
                          实线为本空间显式授权；虚线锁标由下级项目或仓库自动派生，解除关联后自动收回。
                        </p>
                      </div>
                      <SlidingTabs
                        items={POLICY_MODE_TABS}
                        value={current.node_policy_mode}
                        onChange={(next) => {
                          if (!savingPolicy && next !== current.node_policy_mode) {
                            void applyNodePolicy(next);
                          }
                        }}
                        variant="segmented"
                        className="shrink-0 p-[3px] [&>button]:h-6.5 [&>button]:px-2.5 [&>button]:text-[12px]"
                        ariaLabel="执行主机模式"
                      />
                    </div>

                    <div className="flex flex-wrap gap-2">
                      {allNodeEntries.length === 0 ? (
                        <span className="text-[12.5px] text-ink-3">当前暂无已接入主机。</span>
                      ) : (
                        allNodeEntries.map((entry) => {
                          if (current.node_policy_mode === "all") {
                            return (
                              <span
                                key={entry.id}
                                className={`inline-flex h-9 items-center gap-2 rounded-[11px] px-3.5 text-[13px] font-medium text-ink ${
                                  entry.online
                                    ? "bg-[var(--green-tint)] shadow-[inset_0_0_0_1px_color-mix(in_oklch,var(--green)_26%,transparent)]"
                                    : "bg-inset text-ink-2 shadow-[inset_0_0_0_1px_var(--line-strong)]"
                                }`}
                              >
                                <NodeIcon
                                  node={entry.node}
                                  nodeId={entry.id}
                                  size={14}
                                  status={entry.online ? "online" : "offline"}
                                  ringClassName="ring-surface"
                                />
                                <span>{entry.label}</span>
                                <span
                                  className={`text-[11.5px] font-normal ${
                                    entry.online
                                      ? "text-emerald-700 dark:text-emerald-300"
                                      : "text-ink-3"
                                  }`}
                                >
                                  {entry.online ? "在线" : "离线"}
                                </span>
                              </span>
                            );
                          }

                          const isExp = current.node_binding.explicit_node_ids.includes(entry.id);
                          const isDer = current.node_binding.derived_node_ids.includes(entry.id);
                          const src = derivedSourceByNode.get(entry.id);

                          if (isDer && !isExp) {
                            return (
                              <button
                                key={entry.id}
                                type="button"
                                disabled={savingPolicy}
                                title="点击定位来源仓库；也可点击加入显式列表"
                                onClick={() => {
                                  if (src?.repoId) {
                                    jumpToRepo(src.repoId);
                                  } else {
                                    handleToggleExplicitNode(entry.id);
                                  }
                                }}
                                className="inline-flex h-9 items-center gap-2 rounded-[11px] border border-dashed border-amber-500/45 bg-[var(--orange-tint)] px-3.5 text-[13px] font-medium text-ink transition-opacity hover:opacity-85"
                              >
                                <Lock className="size-3.5 text-amber-700 dark:text-amber-300" />
                                <NodeIcon
                                  node={entry.node}
                                  nodeId={entry.id}
                                  size={14}
                                  status={entry.online ? "online" : "offline"}
                                  ringClassName="ring-surface"
                                />
                                <span>{entry.label}</span>
                                {src && (
                                  <span className="text-[12px] font-normal text-amber-700 dark:text-amber-300">
                                    来自 {src.label}
                                  </span>
                                )}
                                {src?.repoId && (
                                  <ArrowUpRight className="size-3.5 text-amber-700/70 dark:text-amber-300/70" />
                                )}
                              </button>
                            );
                          }

                          return (
                            <button
                              key={entry.id}
                              type="button"
                              disabled={savingPolicy}
                              onClick={() => handleToggleExplicitNode(entry.id)}
                              className={`inline-flex h-9 items-center gap-2 rounded-[11px] px-3.5 text-[13px] font-medium transition-colors disabled:opacity-55 ${
                                isExp
                                  ? "bg-[var(--green-tint)] text-ink shadow-[inset_0_0_0_1px_color-mix(in_oklch,var(--green)_28%,transparent)]"
                                  : "bg-inset text-ink-2 shadow-[inset_0_0_0_1px_var(--line-strong)] hover:text-ink"
                              }`}
                            >
                              <NodeIcon
                                node={entry.node}
                                nodeId={entry.id}
                                size={14}
                                status={entry.online ? "online" : "offline"}
                                ringClassName="ring-inset"
                              />
                              <span>{entry.label}</span>
                              <span
                                className={`text-[11.5px] font-normal ${
                                  isExp
                                    ? "text-emerald-700 dark:text-emerald-300"
                                    : "text-ink-3"
                                }`}
                              >
                                {isExp ? (entry.online ? "在线" : "离线") : "未选"}
                              </span>
                            </button>
                          );
                        })
                      )}
                    </div>

                    <div className="flex items-center justify-between gap-5 border-t border-line-soft pt-4">
                      <div className="min-w-0">
                        <div className="text-[13px] font-medium text-ink">严格锁定节点边界</div>
                        <p className="mt-0.5 text-[12px] text-ink-3">
                          开启后将拦截需要向上派生新主机的变更；同空间跨主机产物中转仍默认直通并留审计。
                        </p>
                      </div>
                      <button
                        type="button"
                        role="switch"
                        aria-checked={current.lock_node_boundary}
                        aria-label="严格锁定节点边界"
                        disabled={savingPolicy}
                        onClick={() => {
                          const nextLock = !current.lock_node_boundary;
                          void applyNodePolicy(current.node_policy_mode, {
                            lockBoundary: nextLock,
                          });
                        }}
                        className={`relative h-[22px] w-[38px] shrink-0 rounded-full transition-colors disabled:opacity-50 ${
                          current.lock_node_boundary ? "bg-ink" : "bg-line-strong"
                        }`}
                      >
                        <span
                          className={`absolute top-[2.5px] left-[2.5px] h-[17px] w-[17px] rounded-full bg-surface shadow-xs transition-transform ${
                            current.lock_node_boundary ? "translate-x-4" : "translate-x-0"
                          }`}
                        />
                      </button>
                    </div>

                    {current.node_binding.derived_node_ids.length > 0 && !boundaryError && (
                      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl bg-inset px-3.5 py-2.5 text-[12px] text-ink-2">
                        <span className="inline-flex min-w-0 items-center gap-2">
                          <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-[var(--orange)]" />
                          <span className="truncate">
                            当前有 {current.node_binding.derived_node_ids.length} 台派生主机（
                            {current.node_binding.derived_node_ids
                              .map((id) => resolveNodeDisplayName(id, nodeMap))
                              .join("、")}
                            ），开启边界锁前需加入显式列表或解除关联。
                          </span>
                        </span>
                        <button
                          type="button"
                          onClick={() => setActiveTab("repos")}
                          className="shrink-0 font-medium text-ink hover:underline"
                        >
                          查看仓库
                        </button>
                      </div>
                    )}

                    {boundaryError && (
                      <div className="rounded-xl bg-[var(--red-tint)] px-3.5 py-2.5 text-[12px] text-red-700 dark:text-red-300">
                        {boundaryError}
                      </div>
                    )}

                    <details className="group text-[12px] text-ink-3">
                      <summary className="inline-flex cursor-pointer list-none items-center gap-1 select-none hover:text-ink-2">
                        <ChevronRight className="size-3.5 transition-transform group-open:rotate-90" />
                        原始拓扑契约 JSON
                      </summary>
                      <pre className="mt-2 overflow-x-auto rounded-xl bg-inset px-3.5 py-2.5 font-mono text-[11px] leading-relaxed text-ink-2">
                        {JSON.stringify(
                          {
                            node_policy_mode: current.node_policy_mode,
                            lock_node_boundary: current.lock_node_boundary,
                            default_requires: current.default_requires,
                            node_binding: current.node_binding,
                          },
                          null,
                          2,
                        )}
                      </pre>
                    </details>
                  </section>

                  {/* 2. Subscription & Notifications */}
                  <section className="flex flex-col gap-4 rounded-2xl bg-surface p-5 shadow-card sm:p-6">
                    <div className="flex items-start justify-between gap-3">
                      <div>
                        <h3 className="text-[14px] font-semibold tracking-tight text-ink">
                          关注与通知
                        </h3>
                        <p className="mt-0.5 text-[12.5px] text-ink-3">
                          仅调整你在侧栏与外发通道中的视图偏好，不影响隔离边界。
                        </p>
                      </div>
                      <Button
                        type="button"
                        variant="secondary"
                        size="xs"
                        disabled={savingSub}
                        onClick={() =>
                          void handleUpdateSubscription({ pinned: !current.subscription.pinned })
                        }
                      >
                        {current.subscription.pinned ? "取消置顶" : "置顶"}
                      </Button>
                    </div>

                    <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2">
                      <div className="flex flex-col gap-1.5">
                        <span className="text-[12px] font-medium text-ink-2">侧栏状态</span>
                        <div className="inline-flex w-fit items-center gap-0.5 rounded-full bg-inset p-[3px] shadow-hairline">
                          {(
                            [
                              ["active", "关注中"],
                              ["muted", "静音"],
                              ["hidden", "隐藏"],
                            ] as [SpaceSubscriptionState, string][]
                          ).map(([st, lbl]) => {
                            const disabled = savingSub || (st === "hidden" && current.is_default);
                            return (
                              <button
                                key={st}
                                type="button"
                                disabled={disabled}
                                title={
                                  st === "hidden" && current.is_default
                                    ? "默认空间不能隐藏，请先将其他空间设为默认"
                                    : undefined
                                }
                                onClick={() => void handleUpdateSubscription({ state: st })}
                                className={`h-6.5 rounded-full px-3 text-[12px] font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-40 ${
                                  current.subscription.state === st
                                    ? "bg-surface text-ink shadow-btn"
                                    : "text-ink-3 hover:text-ink"
                                }`}
                              >
                                {lbl}
                              </button>
                            );
                          })}
                        </div>
                      </div>

                      <label className="flex flex-col gap-1.5">
                        <span className="text-[12px] font-medium text-ink-2">外发通知</span>
                        <select
                          value={current.subscription.notify_mode}
                          disabled={savingSub}
                          onChange={(e) =>
                            void handleUpdateSubscription({
                              notify_mode: e.target.value as SpaceNotifyMode,
                            })
                          }
                          className={`h-9 w-full rounded-[10px] bg-field pr-8 pl-3 text-[13px] text-ink shadow-[inset_0_0_0_1px_var(--line)] outline-none ${SELECT_BG}`}
                        >
                          <option value="all">全部动态</option>
                          <option value="deliverables_only">仅交付与待确认</option>
                          <option value="mentions_only">仅直接提及</option>
                        </select>
                      </label>
                    </div>
                  </section>

                  {/* 3. Basic Metadata */}
                  <section className="flex flex-col gap-4 rounded-2xl bg-surface p-5 shadow-card sm:p-6">
                    <div>
                      <h3 className="text-[14px] font-semibold tracking-tight text-ink">
                        基础信息
                      </h3>
                      <p className="mt-0.5 text-[12.5px] text-ink-3">
                        名称与标识色可随时调整；底层 ID 创建后不可变。
                      </p>
                    </div>
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <label className="flex flex-col gap-1.5">
                        <span className="text-[12px] font-medium text-ink-2">显示名称</span>
                        <input
                          type="text"
                          value={editName}
                          onChange={(e) => setEditName(e.target.value)}
                          maxLength={80}
                          className="h-9 rounded-[10px] bg-field px-3 text-[13px] text-ink shadow-[inset_0_0_0_1px_var(--line)] outline-none"
                        />
                      </label>
                      <label className="flex flex-col gap-1.5">
                        <span className="text-[12px] font-medium text-ink-2">不可变 ID</span>
                        <input
                          type="text"
                          value={current.id}
                          disabled
                          className="h-9 cursor-not-allowed rounded-[10px] bg-inset px-3 font-mono text-[12.5px] text-ink-3 shadow-[inset_0_0_0_1px_var(--line-soft)]"
                        />
                      </label>
                    </div>
                    <label className="flex flex-col gap-1.5">
                      <span className="text-[12px] font-medium text-ink-2">用途说明</span>
                      <textarea
                        rows={2}
                        value={editDesc}
                        onChange={(e) => setEditDesc(e.target.value)}
                        placeholder="简述该空间的隔离范围或协作边界…"
                        maxLength={500}
                        className="resize-none rounded-[10px] bg-field px-3 py-2 text-[13px] text-ink shadow-[inset_0_0_0_1px_var(--line)] outline-none placeholder:text-ink-3"
                      />
                    </label>
                    <div className="flex flex-wrap items-center justify-between gap-3">
                      <div className="flex flex-wrap gap-1.5">
                        {SPACE_TONES.map((t) => (
                          <button
                            key={t.id}
                            type="button"
                            onClick={() => setEditTone(t.id)}
                            className={`inline-flex h-7 items-center gap-1.5 rounded-full px-2.5 text-[12px] transition-colors ${
                              editTone === t.id
                                ? "bg-hover font-medium text-ink shadow-[inset_0_0_0_1px_var(--line-strong)]"
                                : "text-ink-3 hover:bg-hover hover:text-ink"
                            }`}
                          >
                            <span className={`size-2 rounded-full ${t.dotClass}`} />
                            <span>{t.label}</span>
                          </button>
                        ))}
                      </div>
                      <Button
                        type="button"
                        variant="primary"
                        size="xs"
                        disabled={!metaDirty || savingMeta}
                        onClick={() => void handleSaveMeta()}
                      >
                        {savingMeta ? "保存中…" : "保存"}
                      </Button>
                    </div>
                  </section>

                  {/* 4. Safe Delete (compact single-line usage summary) */}
                  <section className="flex flex-col gap-2 rounded-2xl bg-surface px-5 py-4.5 shadow-card sm:px-6">
                    <div className="flex flex-wrap items-center justify-between gap-3">
                      <div className="min-w-0">
                        <h3 className="text-[14px] font-semibold tracking-tight text-ink">
                          删除空间
                        </h3>
                        <p className="mt-0.5 text-[12.2px] text-ink-3 tabular-nums">
                          {formatUsageSummaryLine(current.usage)}
                        </p>
                      </div>
                      {confirmDelete ? (
                        <div className="flex shrink-0 items-center gap-2">
                          <Button
                            type="button"
                            variant="secondary"
                            size="xs"
                            disabled={deleting}
                            onClick={() => setConfirmDelete(false)}
                          >
                            取消
                          </Button>
                          <Button
                            type="button"
                            variant="primary"
                            size="xs"
                            disabled={deleting}
                            className="bg-red-600 text-white hover:bg-red-700 dark:bg-red-500 dark:text-white"
                            onClick={() => void handleDeleteSpace()}
                          >
                            {deleting ? "删除中…" : "确认删除"}
                          </Button>
                        </div>
                      ) : (
                        <Button
                          type="button"
                          variant="secondary"
                          size="xs"
                          disabled={!canDelete || loadingDetail}
                          className="text-red-600 dark:text-red-400"
                          onClick={() => setConfirmDelete(true)}
                        >
                          <Trash2 className="size-3" />
                          <span>删除空间</span>
                        </Button>
                      )}
                    </div>
                    {(current.is_default || isReserved || blockers.length > 0) && (
                      <p className="text-[11.5px] text-ink-3">
                        {current.is_default
                          ? "默认空间不可删除，请先将其他空间设为默认。"
                          : isReserved
                            ? "系统保留空间不可删除。"
                            : `需先清理 ${blockers.join("、")} 后方可删除。`}
                      </p>
                    )}
                  </section>
                </div>
              )}
            </div>
          )}
        </div>
      </div>

      {/* Modals & Drawer */}
      {current && (
        <>
          <RegisterRepoModal
            open={registerRepoOpen}
            space={current}
            nodes={nodes}
            projects={projects}
            repositories={repositories}
            initialProjectId={registerInitialProjectId}
            initialMode={registerInitialMode}
            onClose={() => setRegisterRepoOpen(false)}
            onCreated={handleRepoCreated}
            onLinkedExisting={handleProjectRepoLinked}
          />
          <ProjectEditorModal
            open={projectEditorTarget !== undefined}
            space={current}
            nodes={nodes}
            repositories={repositories}
            project={projectEditorTarget ?? null}
            onClose={() => setProjectEditorTarget(undefined)}
            onSaved={handleProjectSaved}
          />
          <ProjectNodePolicyModal
            open={policyProject !== null}
            space={current}
            project={policyProject}
            nodes={nodes}
            onClose={() => setPolicyProject(null)}
            onSaved={handleProjectPolicySaved}
          />
          <BindRepoNodeModal
            open={bindNodeRepo !== null}
            space={current}
            repository={bindNodeRepo}
            nodes={nodes}
            onClose={() => setBindNodeRepo(null)}
            onBound={handleRepoBound}
          />
          <RepositoryDetailDrawer
            repository={detailRepo}
            projects={projects}
            nodes={nodes}
            verifyingKey={verifyingKey}
            onClose={() => setDetailRepoId(null)}
            onVerify={(repo, b) => void handleVerifyBinding(repo, b)}
            onOpenBind={(repo) => setBindNodeRepo(repo)}
            onRequestUnbind={(repo, b) => setCleanupPrompt({ kind: "unbind", repo, binding: b })}
            onRequestDelete={(repo) => setCleanupPrompt({ kind: "delete-repo", repo })}
            onJumpToProject={jumpToProject}
            onLinkedProject={handleProjectRepoLinked}
            onUnlinkProject={handleUnlinkProjectRepoById}
          />
          <ConfirmManagedCleanupModal
            open={cleanupPrompt !== null}
            title={
              cleanupPrompt?.kind === "unbind"
                ? `解绑主机「${resolveNodeDisplayName(cleanupPrompt.binding.node_id, nodeMap)}」？`
                : cleanupPrompt?.kind === "delete-repo"
                  ? `删除仓库「${cleanupPrompt.repo.name}」？`
                  : cleanupPrompt?.kind === "delete-project"
                    ? `删除项目「${cleanupPrompt.project.title}」？`
                    : ""
            }
            description={
              cleanupPrompt?.kind === "unbind"
                ? cleanupPrompt.binding.mount_mode === "attached"
                  ? "仅移除主机绑定记录，不会删除宿主本地仓库目录中的任何文件。"
                  : "移除后该主机将不再调度本仓库任务，空间自动派生的多余主机也会随之收回。"
                : cleanupPrompt?.kind === "delete-repo"
                  ? "将删除该代码仓库的注册记录及所有主机绑定（不会删除任何 attached 宿主目录）。"
                  : "删除后将解除该项目与仓库的关联关系（不会删除空间仓库池中的仓库记录）。"
            }
            confirmLabel={cleanupPrompt?.kind === "unbind" ? "确认解绑" : "确认删除"}
            showCleanupManaged={
              cleanupPrompt?.kind === "unbind"
                ? cleanupPrompt.binding.mount_mode === "managed"
                : cleanupPrompt?.kind === "delete-repo"
                  ? cleanupPrompt.repo.bindings.some((b) => b.mount_mode === "managed")
                  : false
            }
            busy={cleanupBusy}
            onCancel={() => setCleanupPrompt(null)}
            onConfirm={(clean) => void handleConfirmCleanup(clean)}
          />
        </>
      )}
    </div>
  );
}
