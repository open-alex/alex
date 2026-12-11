import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  BookOpen,
  ChevronDown,
  ChevronRight,
  Clock,
  Folder,
  GitBranch,
  Kanban,
  Layers,
  LogOut,
  MessageSquare,
  Moon,
  Network,
  PanelLeft,
  RefreshCw,
  Search,
  Settings,
  SquarePen,
  Sun,
  X,
} from "lucide-react";
import {
  ApiError,
  api,
  clearCsrfToken,
  subscribeSSE,
  type ChannelInstanceDTO,
  type ChannelPluginDTO,
  type FrontDeskStreamItemDTO,
  type GateDTO,
  type MatterDTO,
  type NodeDTO,
  type SpaceDTO,
  type ThreadDTO,
} from "./api/client";
import { CreateSpaceModal } from "./components/ade/CreateSpaceModal";
import { setChannelMetaRegistry } from "./components/ade/SourceBadge";
import { SpaceSwitcher } from "./components/ade/SpaceSwitcher";
import { ToastStack, type ToastItem } from "./components/ade/ToastStack";
import { RunningNow, type RunningTask } from "./components/affect/RunningNow";
import { Button } from "./components/beautifui/Button";
import LoadingState from "./components/beautifui/LoadingState";
import { CmdKSwitcher } from "./components/streams/CmdKSwitcher";
import { resolveDefaultSpaceId } from "./lib/spaces";
import { foldNodeStatus, isNodeRevoked } from "./lib/devices";
import type { SpaceDetailTab } from "./views/SpacesManagerView";

const LoginView = lazy(() => import("./views/LoginView"));
const FrontDeskWorkspace = lazy(() => import("./views/FrontDeskWorkspace"));
const SpacesManagerView = lazy(() => import("./views/SpacesManagerView"));
const MattersBoardView = lazy(() => import("./views/MattersBoardView"));
const NodesView = lazy(() => import("./views/NodesView"));
const BrainVaultView = lazy(() => import("./views/BrainVaultView"));
const SettingsView = lazy(() => import("./views/SettingsView"));

type SecondarySection = "workspace" | "spaces" | "board" | "nodes" | "brain" | "settings";
type AuthState = "checking" | "unauthenticated" | "authenticated" | "boot_error";

function readInitialRoute(): {
  section: SecondarySection;
  streamTarget: string;
  matterId: string | null;
  spaceId: string;
} {
  let savedSpace = "";
  try {
    savedSpace = window.localStorage.getItem("alex_active_space") || "";
  } catch {
    // ignore
  }
  try {
    const params = new URLSearchParams(window.location.search);
    const s = params.get("s");
    const t = params.get("t");
    const m = params.get("m");
    const spaceId = (params.get("space") || savedSpace).trim();
    if (s === "spaces" || s === "nodes" || s === "brain" || s === "settings") {
      return { section: s, streamTarget: "frontdesk", matterId: null, spaceId };
    }
    if (s === "matters" || s === "board") {
      return { section: "board", streamTarget: "frontdesk", matterId: m || null, spaceId };
    }
    if (t) {
      return { section: "workspace", streamTarget: t, matterId: m || null, spaceId };
    }
    return { section: "workspace", streamTarget: "frontdesk", matterId: m || null, spaceId };
  } catch {
    return { section: "workspace", streamTarget: "frontdesk", matterId: null, spaceId: savedSpace };
  }
}

export function App() {
  const initialRoute = useMemo(() => readInitialRoute(), []);
  const pendingMatterDeepLinkRef = useRef<string | null>(
    initialRoute.section === "workspace" && initialRoute.streamTarget === "frontdesk"
      ? initialRoute.matterId
      : null,
  );

  const [authState, setAuthState] = useState<AuthState>("checking");
  const [bootError, setBootError] = useState<string | null>(null);
  const [hubId, setHubId] = useState("default");
  const [section, setSection] = useState<SecondarySection>(initialRoute.section);
  const [selectedStreamId, setSelectedStreamId] = useState<string>(initialRoute.streamTarget);
  const [mainThreadId, setMainThreadId] = useState<string | null>(null);
  const [boardMatterId, setBoardMatterId] = useState<string | null>(initialRoute.matterId);
  const [archivedOpen, setArchivedOpen] = useState(false);
  const [collapsedProjects, setCollapsedProjects] = useState<Record<string, boolean>>({});
  const [mobileRailOpen, setMobileRailOpen] = useState(false);
  const [railCollapsed, setRailCollapsed] = useState(false);
  const [accountMenuOpen, setAccountMenuOpen] = useState(false);
  const [cmdKOpen, setCmdKOpen] = useState(false);
  const [drafts, setDrafts] = useState<Record<string, string>>({});

  const [spaces, setSpaces] = useState<SpaceDTO[]>([]);
  const [activeSpaceId, setActiveSpaceId] = useState<string>(initialRoute.spaceId);
  const activeSpaceIdRef = useRef<string>(initialRoute.spaceId);
  const [manageSpaceId, setManageSpaceId] = useState<string | null>(null);
  const [manageSpaceTab, setManageSpaceTab] = useState<SpaceDetailTab>("overview");
  const [createSpaceOpen, setCreateSpaceOpen] = useState(false);

  const [streams, setStreams] = useState<FrontDeskStreamItemDTO[]>([]);
  const [threads, setThreads] = useState<ThreadDTO[]>([]);
  const [matters, setMatters] = useState<MatterDTO[]>([]);
  const [gates, setGates] = useState<GateDTO[]>([]);
  const [nodes, setNodes] = useState<NodeDTO[]>([]);
  const [channelInstances, setChannelInstances] = useState<ChannelInstanceDTO[]>([]);
  const [sseOnline, setSseOnline] = useState(false);
  const [refreshToken, setRefreshToken] = useState(0);
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const accountMenuRef = useRef<HTMLDivElement | null>(null);

  const [dark, setDark] = useState<boolean>(() => {
    try {
      const saved = window.localStorage.getItem("alex_theme");
      if (saved === "dark") return true;
      if (saved === "light") return false;
    } catch {
      // ignore
    }
    return window.matchMedia?.("(prefers-color-scheme: dark)").matches ?? true;
  });

  const firstThemeMountRef = useRef(true);
  useEffect(() => {
    const root = document.documentElement;
    if (!firstThemeMountRef.current) root.classList.add("theme-switching");
    firstThemeMountRef.current = false;
    root.classList.toggle("dark", dark);
    root.dataset.theme = dark ? "dark" : "light";
    try {
      window.localStorage.setItem("alex_theme", dark ? "dark" : "light");
    } catch {
      // ignore
    }
    const raf = window.requestAnimationFrame(() => {
      window.requestAnimationFrame(() => root.classList.remove("theme-switching"));
    });
    return () => window.cancelAnimationFrame(raf);
  }, [dark]);

  const defaultSpaceId = useMemo(
    () => resolveDefaultSpaceId(spaces, activeSpaceId),
    [spaces, activeSpaceId],
  );
  const activeSpace = useMemo(
    () => spaces.find((s) => s.id === activeSpaceId) ?? spaces.find((s) => s.is_default) ?? spaces[0],
    [spaces, activeSpaceId],
  );

  // Keep URL query synced cleanly across reloads.
  useEffect(() => {
    try {
      const url = new URL(window.location.href);
      if (activeSpaceId && activeSpaceId !== defaultSpaceId) {
        url.searchParams.set("space", activeSpaceId);
      } else {
        url.searchParams.delete("space");
      }
      if (section === "workspace") {
        url.searchParams.delete("s");
        url.searchParams.delete("tab");
        url.searchParams.delete("m");
        if (selectedStreamId !== "frontdesk") {
          url.searchParams.set("t", selectedStreamId);
        } else {
          url.searchParams.delete("t");
        }
      } else {
        url.searchParams.set("s", section);
        url.searchParams.delete("t");
        if (section !== "settings") url.searchParams.delete("tab");
        if (section === "board" && boardMatterId) {
          url.searchParams.set("m", boardMatterId);
        } else {
          url.searchParams.delete("m");
        }
      }
      window.history.replaceState(null, "", url.pathname + url.search + url.hash);
    } catch {
      // ignore restricted history
    }
  }, [section, selectedStreamId, boardMatterId, activeSpaceId, defaultSpaceId]);

  const notify = useCallback((tone: "success" | "error" | "info", message: string) => {
    const id = `${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
    setToasts((cur) => [...cur.slice(-3), { id, tone, message }]);
    window.setTimeout(() => {
      setToasts((cur) => cur.filter((t) => t.id !== id));
    }, 4200);
  }, []);

  const syncChannelMeta = useCallback(
    (_list: ChannelInstanceDTO[], plugins: ChannelPluginDTO[]) => {
      setChannelMetaRegistry(plugins, _list);
    },
    [],
  );

  const refreshCore = useCallback(
    async (overrideSpaceId?: string) => {
      try {
        const spList = await api.listSpaces(true);
        const preferred = (overrideSpaceId ?? activeSpaceIdRef.current).trim();
        const preferredEntry = spList.find((s) => s.id === preferred);
        const nextSpaceId =
          preferredEntry && preferredEntry.subscription.state !== "hidden"
            ? preferredEntry.id
            : resolveDefaultSpaceId(spList, preferred);
        setSpaces(spList);
        if (nextSpaceId && nextSpaceId !== activeSpaceIdRef.current) {
          activeSpaceIdRef.current = nextSpaceId;
          setActiveSpaceId(nextSpaceId);
          try {
            window.localStorage.setItem("alex_active_space", nextSpaceId);
          } catch {
            // ignore
          }
        }
        const [fd, th, m, g, n, ch, plugs] = await Promise.all([
          api.listFrontDeskStreams(nextSpaceId || undefined),
          api.listThreads(),
          api.listMatters(),
          api.listOpenGates(),
          api.listNodes(),
          api.listChannelInstances().catch(() => [] as ChannelInstanceDTO[]),
          api.listChannelPlugins().catch(() => [] as ChannelPluginDTO[]),
        ]);
        syncChannelMeta(ch, plugs);
        setChannelInstances(ch);
        setMainThreadId(fd.main_thread_id);
        setStreams(fd.streams);
        setThreads(th);
        setMatters(m);
        setGates(g);
        setNodes(n);

        // Resolve legacy ?m=<matterId> deep link directly into its owning Stream.
        if (pendingMatterDeepLinkRef.current) {
          const mid = pendingMatterDeepLinkRef.current;
          pendingMatterDeepLinkRef.current = null;
          const matched = fd.streams.find((s) => s.matter_id === mid);
          if (matched) {
            setSelectedStreamId(matched.id);
            setSection("workspace");
          }
        }
        setBootError(null);
        setAuthState("authenticated");
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          clearCsrfToken();
          setAuthState("unauthenticated");
          return;
        }
        const msg = err instanceof Error ? err.message : "Unable to reach Alex Hub";
        setBootError(msg);
        setAuthState((cur) => (cur === "authenticated" ? "authenticated" : "boot_error"));
      }
    },
    [syncChannelMeta],
  );

  const boot = useCallback(async () => {
    setAuthState("checking");
    setBootError(null);
    try {
      const h = await api.healthz();
      setHubId(h.hub_id || "default");
    } catch {
      // continue
    }
    try {
      await api.getSession();
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        clearCsrfToken();
        setAuthState("unauthenticated");
        return;
      }
      const msg = err instanceof Error ? err.message : "Unable to reach Alex Hub";
      setBootError(msg);
      setAuthState("boot_error");
      return;
    }
    await refreshCore();
  }, [refreshCore]);

  useEffect(() => {
    void boot();
  }, [boot]);

  const refreshTimerRef = useRef<number | null>(null);
  useEffect(() => {
    if (authState !== "authenticated") return;
    const unsub = subscribeSSE(
      (env) => {
        if (env.event === "gate.opened") {
          notify("info", "有新的决策项等待你拍板");
        }
        if (refreshTimerRef.current) window.clearTimeout(refreshTimerRef.current);
        refreshTimerRef.current = window.setTimeout(() => {
          void refreshCore();
          setRefreshToken((x) => x + 1);
        }, 200);
      },
      (connected) => setSseOnline(connected),
    );
    return () => {
      unsub();
      if (refreshTimerRef.current) window.clearTimeout(refreshTimerRef.current);
    };
  }, [authState, refreshCore, notify]);

  const needsStreams = useMemo(
    () => streams.filter((s) => s.group === "needs_you"),
    [streams],
  );
  const workingStreams = useMemo(
    () => streams.filter((s) => s.group === "working"),
    [streams],
  );
  const activeStreams = useMemo(
    () => streams.filter((s) => s.group === "active"),
    [streams],
  );
  const archivedStreams = useMemo(
    () => streams.filter((s) => s.group === "archived"),
    [streams],
  );

  const orderedQuickIds = useMemo(
    () => [
      "frontdesk",
      ...needsStreams.map((s) => s.id),
      ...workingStreams.map((s) => s.id),
      ...activeStreams.map((s) => s.id),
    ],
    [needsStreams, workingStreams, activeStreams],
  );

  // Global keyboard shortcuts: Cmd+K switcher & Cmd+ArrowUp/Down instant lane switching.
  useEffect(() => {
    if (authState !== "authenticated") return;
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setCmdKOpen((v) => !v);
        return;
      }
      if ((e.metaKey || e.ctrlKey) && (e.key === "ArrowDown" || e.key === "ArrowUp")) {
        e.preventDefault();
        if (orderedQuickIds.length === 0) return;
        const curIdx = section === "workspace" ? orderedQuickIds.indexOf(selectedStreamId) : -1;
        const nextIdx =
          e.key === "ArrowDown"
            ? (curIdx + 1) % orderedQuickIds.length
            : (curIdx - 1 + orderedQuickIds.length) % orderedQuickIds.length;
        setSection("workspace");
        setSelectedStreamId(orderedQuickIds[nextIdx]);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [authState, orderedQuickIds, section, selectedStreamId]);

  const handleDraftChange = useCallback((key: string, value: string) => {
    setDrafts((prev) => {
      if (!value) {
        if (!(key in prev)) return prev;
        const next = { ...prev };
        delete next[key];
        return next;
      }
      return { ...prev, [key]: value };
    });
  }, []);

  const selectFrontDesk = useCallback(() => {
    setSection("workspace");
    setSelectedStreamId("frontdesk");
    setMobileRailOpen(false);
  }, []);

  const handleSelectSpace = useCallback(
    (spaceId: string) => {
      activeSpaceIdRef.current = spaceId;
      setActiveSpaceId(spaceId);
      try {
        window.localStorage.setItem("alex_active_space", spaceId);
      } catch {
        // ignore
      }
      setSection("workspace");
      setSelectedStreamId("frontdesk");
      setMobileRailOpen(false);
      void api.updateSpaceSubscription(spaceId, { mark_viewed: true }).catch(() => undefined);
      void refreshCore(spaceId);
    },
    [refreshCore],
  );

  const handleOpenManageSpace = useCallback((spaceId?: string, tab: SpaceDetailTab = "overview") => {
    setManageSpaceId(spaceId ?? activeSpaceIdRef.current ?? null);
    setManageSpaceTab(tab);
    setSection("spaces");
    setMobileRailOpen(false);
  }, []);

  const selectStream = useCallback(
    (streamId: string) => {
      if (streamId === mainThreadId) {
        selectFrontDesk();
        return;
      }
      setSection("workspace");
      setSelectedStreamId(streamId);
      setMobileRailOpen(false);
    },
    [mainThreadId, selectFrontDesk],
  );

  const openSettingsTab = useCallback((tab: string) => {
    try {
      const url = new URL(window.location.href);
      url.searchParams.set("s", "settings");
      url.searchParams.set("tab", tab);
      window.history.replaceState(null, "", url.pathname + url.search);
    } catch {
      // ignore
    }
    setSection("settings");
    setMobileRailOpen(false);
  }, []);

  const handleSignOut = async () => {
    await api.logout().catch(() => clearCsrfToken());
    setSpaces([]);
    setStreams([]);
    setThreads([]);
    setMatters([]);
    setGates([]);
    setNodes([]);
    setDrafts({});
    setSection("workspace");
    setSelectedStreamId("frontdesk");
    setMobileRailOpen(false);
    setAuthState("unauthenticated");
    notify("info", "已退出登录");
  };

  const onlineNodeCount = useMemo(
    () => nodes.filter((n) => n.state === "online").length,
    [nodes],
  );
  const openMatterCount = useMemo(
    () => matters.filter((m) => m.state !== "done" && m.state !== "canceled").length,
    [matters],
  );
  const nodeAttentionCount = useMemo(
    () =>
      nodes.filter(
        (n) => !isNodeRevoked(n) && foldNodeStatus(n).kind !== "online",
      ).length,
    [nodes],
  );

  const accountSectionActive = section === "brain" || section === "settings";

  // Close ProfileMenu popover on outside click or Escape, and support Cmd+B rail toggle.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "b") {
        e.preventDefault();
        setRailCollapsed((v) => !v);
      } else if (e.key === "Escape" && accountMenuOpen) {
        setAccountMenuOpen(false);
      }
    };
    const onMouseDown = (e: MouseEvent) => {
      if (
        accountMenuOpen &&
        accountMenuRef.current &&
        !accountMenuRef.current.contains(e.target as Node)
      ) {
        setAccountMenuOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    window.addEventListener("mousedown", onMouseDown);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("mousedown", onMouseDown);
    };
  }, [accountMenuOpen]);

  const runningNowTasks: RunningTask[] = useMemo(() => {
    const out: RunningTask[] = [];
    for (const s of streams) {
      if (s.group === "archived") continue;
      const hasOpenGate = (s.open_gate_count ?? 0) > 0 || s.group === "needs_you";
      const isWorking = s.group === "working" || Boolean(s.active_run_state);
      const hasTimer = (s.timer_count ?? 0) > 0;
      if (!hasOpenGate && !isWorking && !hasTimer) continue;
      const state: RunningTask["state"] = hasOpenGate
        ? "needs-you"
        : isWorking
          ? "running"
          : "paused";
      const stepLabel = hasOpenGate
        ? `等待拍板（${s.open_gate_count || 1} 项）`
        : isWorking
          ? [s.active_node_id, s.active_harness, s.status_line].filter(Boolean).join(" · ") || "后台执行中"
          : `定时唤醒中（${s.timer_count}）`;
      out.push({
        id: s.id,
        title: s.title,
        step: stepLabel,
        done: hasOpenGate ? 1 : 0,
        total: hasOpenGate ? 2 : 1,
        state,
      });
    }
    return out;
  }, [streams]);

  const activeStreamTree = useMemo(() => {
    // Group active streams into a clean collapsible tree:
    // 1) Project folders (with associated repo names), preserving parent -> child origin_thread_id nesting;
    // 2) Ungrouped independent topics.
    const byId = new Map<string, FrontDeskStreamItemDTO>();
    for (const s of activeStreams) byId.set(s.id, s);

    type TreeNode = { stream: FrontDeskStreamItemDTO; children: FrontDeskStreamItemDTO[] };
    const buildNodes = (list: FrontDeskStreamItemDTO[]): TreeNode[] => {
      const localIds = new Set(list.map((s) => s.id));
      const childrenByParent = new Map<string, FrontDeskStreamItemDTO[]>();
      const roots: FrontDeskStreamItemDTO[] = [];
      for (const s of list) {
        const pid = s.origin_thread_id;
        if (pid && pid !== s.id && localIds.has(pid)) {
          const arr = childrenByParent.get(pid) ?? [];
          arr.push(s);
          childrenByParent.set(pid, arr);
        } else {
          roots.push(s);
        }
      }
      return roots.map((r) => ({ stream: r, children: childrenByParent.get(r.id) ?? [] }));
    };

    const projectBuckets = new Map<
      string,
      { id: string; title: string; repoNames: Set<string>; items: FrontDeskStreamItemDTO[] }
    >();
    const standalone: FrontDeskStreamItemDTO[] = [];

    for (const s of activeStreams) {
      if (s.project_id || s.project_title) {
        const key = s.project_id || `title:${s.project_title}`;
        const bucket = projectBuckets.get(key) ?? {
          id: key,
          title: s.project_title || "未命名项目",
          repoNames: new Set<string>(),
          items: [],
        };
        for (const rn of s.repo_names ?? []) {
          if (rn) bucket.repoNames.add(rn);
        }
        bucket.items.push(s);
        projectBuckets.set(key, bucket);
      } else {
        standalone.push(s);
      }
    }

    const projects = Array.from(projectBuckets.values()).map((b) => ({
      id: b.id,
      title: b.title,
      repoNames: Array.from(b.repoNames),
      nodes: buildNodes(b.items),
      count: b.items.length,
    }));

    return { projects, standalone: buildNodes(standalone) };
  }, [activeStreams]);

  if (authState === "checking") {
    return (
      <div className="flex min-h-dvh items-center justify-center bg-page text-ink">
        <LoadingState variant="Orbit" label="Connecting to Alex Hub…" />
      </div>
    );
  }

  if (authState === "boot_error") {
    return (
      <div className="flex min-h-dvh items-center justify-center bg-page p-4 text-ink">
        <div className="ade-card w-full max-w-md space-y-4 p-6">
          <div className="flex items-center gap-2.5 text-orange">
            <AlertTriangle className="size-5 shrink-0" />
            <h1 className="text-[15px] font-semibold text-ink">Cannot reach Alex Hub</h1>
          </div>
          <p className="text-[13px] leading-relaxed text-ink-2">
            {bootError || "Unable to restore session."}
          </p>
          <div className="flex items-center gap-2">
            <Button variant="primary" size="sm" onClick={() => void boot()}>
              <RefreshCw className="size-3.5" />
              Retry
            </Button>
            <Button
              variant="secondary"
              size="sm"
              onClick={() => {
                clearCsrfToken();
                setAuthState("unauthenticated");
              }}
            >
              Sign in with token
            </Button>
          </div>
        </div>
      </div>
    );
  }

  if (authState === "unauthenticated") {
    return (
      <Suspense fallback={null}>
        <LoginView hubId={hubId} onAuthenticated={() => void refreshCore()} />
        <ToastStack
          toasts={toasts}
          onDismiss={(id) => setToasts((cur) => cur.filter((t) => t.id !== id))}
        />
      </Suspense>
    );
  }

function stripTooltipMarkdown(text?: string): string {
  if (!text) return "";
  return text
    .replace(/\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)/g, "$1")
    .replace(/[`*_~]/g, "")
    .replace(/\s+/g, " ")
    .trim();
}

  const renderStreamRow = (
    s: FrontDeskStreamItemDTO,
    dotClass: string,
    opts?: { showRepo?: boolean; nested?: boolean },
  ) => {
    const isSelected = section === "workspace" && selectedStreamId === s.id;
    const hasDraft = Boolean(drafts[s.id]?.trim());
    const hasTimers = (s.timer_count ?? 0) > 0;
    const primaryRepo = opts?.showRepo && s.repo_names && s.repo_names.length > 0 ? s.repo_names[0] : "";
    const cleanStatus = stripTooltipMarkdown(s.status_line);
    return (
      <button
        key={s.id}
        type="button"
        onClick={() => selectStream(s.id)}
        title={[s.title, s.repo_names?.length ? `仓库: ${s.repo_names.join(", ")}` : "", cleanStatus]
          .filter(Boolean)
          .join("\n")}
        className={`mb-0.5 flex h-[32px] w-full items-center justify-between gap-2 rounded-[7px] px-2 text-left text-[12.5px] transition-colors ${
          isSelected
            ? "bg-hover font-medium text-ink"
            : "text-ink-2 hover:bg-hover/65 hover:text-ink"
        }`}
      >
        <span className="flex min-w-0 items-center gap-2">
          {opts?.nested ? (
            <span className="shrink-0 font-mono text-[10px] text-ink-3">└</span>
          ) : (
            <span className={`size-1.5 shrink-0 rounded-full ${dotClass}`} />
          )}
          <span className="truncate">{s.title}</span>
        </span>
        <span className="flex shrink-0 items-center gap-1.5">
          {primaryRepo && (
            <span className="max-w-[62px] truncate rounded-[4px] bg-inset px-1.5 py-0.5 font-mono text-[10px] text-ink-3">
              {primaryRepo}
            </span>
          )}
          {hasTimers && (
            <span title={`已设 ${s.timer_count} 个定时唤醒`} className="text-orange">
              <Clock className="size-3" />
            </span>
          )}
          {hasDraft && <span className="size-1.5 rounded-full bg-accent" title="有未发草稿" />}
        </span>
      </button>
    );
  };

  const firstTimerStream = streams.find((s) => (s.timer_count ?? 0) > 0);
  const totalScheduledTimers = streams.reduce((acc, s) => acc + (s.timer_count ?? 0), 0);
  const showDesktopSessionDrawer = section === "workspace" && !railCollapsed;

  const sessionDrawerContent = (
    <div className="flex h-full flex-col select-none">
      {/* Dedicated Session Drawer Top Bar (52px, aligned with workspace header) */}
      <div className="flex h-[52px] shrink-0 items-center justify-between gap-1.5 border-b border-line px-2.5">
        <div className="min-w-0 flex-1">
          <SpaceSwitcher
            spaces={spaces}
            activeSpace={activeSpace}
            totalNodes={nodes.length}
            variant="pill"
            onSelectSpace={handleSelectSpace}
            onOpenCreate={() => {
              setMobileRailOpen(false);
              setCreateSpaceOpen(true);
            }}
            onOpenManage={() => handleOpenManageSpace()}
          />
        </div>
        <div className="flex shrink-0 items-center gap-0.5">
          <button
            type="button"
            title="回到总台主对话"
            aria-label="回到总台主对话"
            onClick={selectFrontDesk}
            className="inline-flex size-7 items-center justify-center rounded-[7px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
          >
            <SquarePen className="size-3.5" />
          </button>
          <button
            type="button"
            title="收起会话列表 (⌘B)"
            aria-label="收起会话列表"
            onClick={() => setRailCollapsed(true)}
            className="hidden size-7 items-center justify-center rounded-[7px] text-ink-3 transition-colors hover:bg-hover hover:text-ink md:inline-flex"
          >
            <PanelLeft className="size-3.5" />
          </button>
          <button
            type="button"
            aria-label="关闭侧栏"
            onClick={() => setMobileRailOpen(false)}
            className="inline-flex size-7 items-center justify-center rounded-[7px] text-ink-3 hover:bg-hover hover:text-ink md:hidden"
          >
            <X className="size-4" />
          </button>
        </div>
      </div>

      {/* Search & Optional Live Task Strip */}
      <div className="shrink-0 space-y-2 px-2.5 pt-2.5 pb-1.5">
        <button
          type="button"
          onClick={() => setCmdKOpen(true)}
          className="flex h-[31px] w-full items-center justify-between gap-2 rounded-[8px] border border-line bg-surface px-2.5 text-left text-[12px] text-ink-3 shadow-hairline transition-colors hover:border-line-strong hover:text-ink-2"
        >
          <span className="flex items-center gap-2 truncate">
            <Search className="size-3.5 shrink-0 opacity-75" />
            <span className="truncate">搜索话题、事项…</span>
          </span>
          <kbd className="rounded-[5px] border border-line px-1 py-0.5 font-mono text-[10px] text-ink-3">
            ⌘K
          </kbd>
        </button>

        {runningNowTasks.length > 0 && (
          <RunningNow
            tasks={runningNowTasks}
            align="start"
            onOpen={(id) => selectStream(id)}
            onOpenAll={() => {
              setSection("board");
              setMobileRailOpen(false);
            }}
            labels={{
              title: "后台推进中",
              running: "运行中",
              needsYou: "待拍板",
              needsYouOne: "待拍板",
              needsYouBadge: "待拍板",
              paused: "定时唤醒",
              pausedCount: "定时唤醒",
              done: "已完成",
              pause: "暂停",
              resume: "恢复",
              open: "打开",
              openAll: "查看总览看板",
              empty: "当前无后台任务",
              idle: "当前空闲",
            }}
          />
        )}
      </div>

      {/* Pure Conversation & Project Tree */}
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pt-1 pb-3">
        <button
          type="button"
          onClick={selectFrontDesk}
          className={`mb-2 flex h-[32px] w-full items-center justify-between rounded-[7px] px-2 text-left text-[12.5px] transition-colors ${
            section === "workspace" && selectedStreamId === "frontdesk"
              ? "bg-hover font-medium text-ink"
              : "text-ink-2 hover:bg-hover/65 hover:text-ink"
          }`}
        >
          <span className="flex items-center gap-2">
            <span className="text-[12px] text-accent">✦</span>
            <span>总台 · 主对话</span>
          </span>
          {Boolean(drafts[`frontdesk:${activeSpaceId || "default"}`]?.trim()) && (
            <span className="size-1.5 rounded-full bg-accent" title="有未发草稿" />
          )}
        </button>

        {needsStreams.length > 0 && (
          <div className="mb-2">
            <div className="flex items-center justify-between px-2 pt-1.5 pb-1 text-[11px] font-medium text-ink-3">
              <span>待拍板</span>
              <span className="font-mono">{needsStreams.length}</span>
            </div>
            {needsStreams.map((s) => renderStreamRow(s, "bg-orange", { showRepo: true }))}
          </div>
        )}

        {workingStreams.length > 0 && (
          <div className="mb-2">
            <div className="flex items-center justify-between px-2 pt-1.5 pb-1 text-[11px] font-medium text-ink-3">
              <span>进行中</span>
              <span className="font-mono">{workingStreams.length}</span>
            </div>
            {workingStreams.map((s) =>
              renderStreamRow(s, "ade-live-dot bg-accent text-accent", { showRepo: true }),
            )}
          </div>
        )}

        {activeStreamTree.projects.length > 0 && (
          <div className="mb-2 space-y-1">
            <div className="flex items-center justify-between px-2 pt-1.5 pb-0.5 text-[11px] font-medium text-ink-3">
              <span>项目与仓库</span>
              <span className="font-mono">{activeStreamTree.projects.length}</span>
            </div>
            {activeStreamTree.projects.map((proj) => {
              const collapsed = Boolean(collapsedProjects[proj.id]);
              return (
                <div key={proj.id}>
                  <button
                    type="button"
                    onClick={() =>
                      setCollapsedProjects((cur) => ({ ...cur, [proj.id]: !cur[proj.id] }))
                    }
                    className="flex h-[30px] w-full items-center justify-between gap-1.5 rounded-[7px] px-2 text-left text-[12px] font-medium text-ink-2 transition-colors hover:bg-hover/65 hover:text-ink"
                  >
                    <span className="flex min-w-0 items-center gap-1.5">
                      {collapsed ? (
                        <ChevronRight className="size-3 shrink-0 text-ink-3" />
                      ) : (
                        <ChevronDown className="size-3 shrink-0 text-ink-3" />
                      )}
                      <Folder className="size-3.5 shrink-0 text-ink-3" />
                      <span className="truncate">{proj.title}</span>
                    </span>
                    <span className="flex shrink-0 items-center gap-1">
                      {proj.repoNames.length > 0 && (
                        <span className="inline-flex max-w-[74px] items-center gap-0.5 truncate rounded-[4px] bg-inset px-1.5 py-0.5 font-mono text-[10px] text-ink-3">
                          <GitBranch className="size-2.5 shrink-0" />
                          <span className="truncate">{proj.repoNames[0]}</span>
                        </span>
                      )}
                      <span className="font-mono text-[10.5px] text-ink-3">{proj.count}</span>
                    </span>
                  </button>
                  {!collapsed && (
                    <div className="mt-0.5 ml-3 border-l border-line pl-2">
                      {proj.nodes.map((node) => (
                        <div key={node.stream.id}>
                          {renderStreamRow(
                            node.stream,
                            node.stream.matter_state === "verifying"
                              ? "bg-accent"
                              : "border-[1.5px] border-line-strong bg-transparent",
                            { showRepo: proj.repoNames.length > 1 },
                          )}
                          {node.children.length > 0 && (
                            <div className="ml-2 border-l border-line/70 pl-1.5">
                              {node.children.map((ch) =>
                                renderStreamRow(
                                  ch,
                                  "border-[1.5px] border-line-strong bg-transparent",
                                  { nested: true },
                                ),
                              )}
                            </div>
                          )}
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}

        {activeStreamTree.standalone.length > 0 && (
          <div className="mb-2">
            <div className="flex items-center justify-between px-2 pt-1.5 pb-1 text-[11px] font-medium text-ink-3">
              <span>{activeStreamTree.projects.length > 0 ? "独立话题" : "近期"}</span>
              <span className="font-mono">{activeStreamTree.standalone.length}</span>
            </div>
            {activeStreamTree.standalone.map((node) => (
              <div key={node.stream.id}>
                {renderStreamRow(
                  node.stream,
                  "border-[1.5px] border-line-strong bg-transparent",
                  { showRepo: true },
                )}
                {node.children.length > 0 && (
                  <div className="ml-3 border-l border-line pl-2">
                    {node.children.map((ch) =>
                      renderStreamRow(
                        ch,
                        "border-[1.5px] border-line-strong bg-transparent",
                        { nested: true, showRepo: true },
                      ),
                    )}
                  </div>
                )}
              </div>
            ))}
          </div>
        )}

        {archivedStreams.length > 0 && (
          <div className="mt-2">
            <button
              type="button"
              onClick={() => setArchivedOpen((v) => !v)}
              className="flex w-full items-center justify-between px-2 py-1.5 text-[11px] font-medium text-ink-3 hover:text-ink-2"
            >
              <span>已沉降归档 ({archivedStreams.length})</span>
              <span>{archivedOpen ? "▾" : "▸"}</span>
            </button>
            {archivedOpen &&
              archivedStreams.map((s) =>
                renderStreamRow(s, "border-[1.5px] border-line-strong/60 bg-transparent"),
              )}
          </div>
        )}
      </div>

      {/* Mobile-only compact bottom section switcher inside drawer */}
      <div className="flex shrink-0 items-center justify-around border-t border-line px-2 py-2 md:hidden">
        <button
          type="button"
          aria-label="总览看板"
          onClick={() => {
            setSection("board");
            setMobileRailOpen(false);
          }}
          className={`inline-flex size-8 items-center justify-center rounded-[8px] ${
            section === "board" ? "bg-hover text-ink" : "text-ink-3"
          }`}
        >
          <Kanban className="size-4" />
        </button>
        <button
          type="button"
          aria-label="空间管理"
          onClick={() => handleOpenManageSpace()}
          className={`inline-flex size-8 items-center justify-center rounded-[8px] ${
            section === "spaces" ? "bg-hover text-ink" : "text-ink-3"
          }`}
        >
          <Layers className="size-4" />
        </button>
        <button
          type="button"
          aria-label="Hub 与节点"
          onClick={() => {
            setSection("nodes");
            setMobileRailOpen(false);
          }}
          className={`inline-flex size-8 items-center justify-center rounded-[8px] ${
            section === "nodes" ? "bg-hover text-ink" : "text-ink-3"
          }`}
        >
          <Network className="size-4" />
        </button>
        <button
          type="button"
          aria-label="知识库与密钥"
          onClick={() => {
            setSection("brain");
            setMobileRailOpen(false);
          }}
          className={`inline-flex size-8 items-center justify-center rounded-[8px] ${
            section === "brain" ? "bg-hover text-ink" : "text-ink-3"
          }`}
        >
          <BookOpen className="size-4" />
        </button>
        <button
          type="button"
          aria-label="系统设置"
          onClick={() => {
            setSection("settings");
            setMobileRailOpen(false);
          }}
          className={`inline-flex size-8 items-center justify-center rounded-[8px] ${
            section === "settings" ? "bg-hover text-ink" : "text-ink-3"
          }`}
        >
          <Settings className="size-4" />
        </button>
        <button
          type="button"
          aria-label="切换深浅色"
          onClick={() => setDark((d) => !d)}
          className="inline-flex size-8 items-center justify-center rounded-[8px] text-ink-3"
        >
          {dark ? <Sun className="size-4" /> : <Moon className="size-4" />}
        </button>
      </div>
    </div>
  );

  const navIconButtonClass = (active: boolean) =>
    `relative inline-flex size-9 items-center justify-center rounded-[9px] transition-colors ${
      active
        ? "bg-hover text-ink"
        : "text-ink-3 hover:bg-hover/70 hover:text-ink"
    }`;

  return (
    <div className="flex h-dvh w-full overflow-hidden bg-page text-ink">
      {/* Column 1: Slim 48px Primary App Navigation Rail (always visible on desktop) */}
      <nav
        aria-label="主菜单"
        className="hidden w-12 shrink-0 flex-col items-center border-r border-line bg-inset/55 py-2.5 select-none md:flex"
      >
        <button
          type="button"
          title="Alex · 回到总台主对话"
          onClick={() => {
            setRailCollapsed(false);
            selectFrontDesk();
          }}
          className="mb-1.5 flex size-8 items-center justify-center rounded-[8px] bg-ink text-[13px] font-semibold text-canvas transition-opacity hover:opacity-85"
        >
          ✦
        </button>

        <button
          type="button"
          title="搜索或跳转 (⌘K)"
          aria-label="搜索或跳转"
          onClick={() => setCmdKOpen(true)}
          className={navIconButtonClass(false)}
        >
          <Search className="size-[17px]" />
        </button>

        <div className="my-2 h-px w-5 bg-line" />

        <div className="flex flex-col items-center gap-1">
          <button
            type="button"
            title={
              section === "workspace"
                ? railCollapsed
                  ? "展开会话列表 (⌘B)"
                  : "收起会话列表 (⌘B)"
                : "总台与对话"
            }
            aria-label="总台与对话"
            onClick={() => {
              if (section === "workspace") {
                setRailCollapsed((v) => !v);
              } else {
                setSection("workspace");
              }
            }}
            className={navIconButtonClass(section === "workspace")}
          >
            {section === "workspace" && (
              <span className="absolute top-2 bottom-2 -left-1.5 w-[2.5px] rounded-r bg-accent" />
            )}
            <MessageSquare className="size-[17px]" />
            {needsStreams.length > 0 ? (
              <span className="absolute top-0.5 right-0.5 flex h-3.5 min-w-3.5 items-center justify-center rounded-full bg-orange px-1 text-[9px] font-bold text-black tabular-nums">
                {needsStreams.length}
              </span>
            ) : workingStreams.length > 0 ? (
              <span className="absolute top-1.5 right-1.5 size-1.5 rounded-full bg-accent" />
            ) : null}
          </button>

          <button
            type="button"
            title={`总览看板${openMatterCount > 0 ? ` (${openMatterCount})` : ""}`}
            aria-label="总览看板"
            onClick={() => setSection("board")}
            className={navIconButtonClass(section === "board")}
          >
            {section === "board" && (
              <span className="absolute top-2 bottom-2 -left-1.5 w-[2.5px] rounded-r bg-accent" />
            )}
            <Kanban className="size-[17px]" />
          </button>

          <button
            type="button"
            title={`空间与仓库管理 (${spaces.length})`}
            aria-label="空间与仓库管理"
            onClick={() => handleOpenManageSpace()}
            className={navIconButtonClass(section === "spaces")}
          >
            {section === "spaces" && (
              <span className="absolute top-2 bottom-2 -left-1.5 w-[2.5px] rounded-r bg-accent" />
            )}
            <Layers className="size-[17px]" />
          </button>

          <button
            type="button"
            title={`Hub 与节点 (${onlineNodeCount} 在线)`}
            aria-label="Hub 与节点"
            onClick={() => setSection("nodes")}
            className={navIconButtonClass(section === "nodes")}
          >
            {section === "nodes" && (
              <span className="absolute top-2 bottom-2 -left-1.5 w-[2.5px] rounded-r bg-accent" />
            )}
            <Network className="size-[17px]" />
            {nodeAttentionCount > 0 ? (
              <span className="absolute top-0.5 right-0.5 flex h-3.5 min-w-3.5 items-center justify-center rounded-full bg-orange px-1 text-[9px] font-bold text-black tabular-nums">
                {nodeAttentionCount}
              </span>
            ) : onlineNodeCount > 0 ? (
              <span className="absolute top-1.5 right-1.5 size-1.5 rounded-full bg-green" />
            ) : null}
          </button>

          <button
            type="button"
            title="知识库与密钥"
            aria-label="知识库与密钥"
            onClick={() => setSection("brain")}
            className={navIconButtonClass(section === "brain")}
          >
            {section === "brain" && (
              <span className="absolute top-2 bottom-2 -left-1.5 w-[2.5px] rounded-r bg-accent" />
            )}
            <BookOpen className="size-[17px]" />
          </button>
        </div>

        <div className="flex-1" />

        <div className="flex flex-col items-center gap-1">
          {totalScheduledTimers > 0 && firstTimerStream && (
            <button
              type="button"
              title={`${totalScheduledTimers} 个定时唤醒等待中`}
              aria-label="查看定时唤醒"
              onClick={() => {
                setRailCollapsed(false);
                selectStream(firstTimerStream.id);
              }}
              className="relative inline-flex size-9 items-center justify-center rounded-[9px] text-orange transition-colors hover:bg-hover/70"
            >
              <Clock className="size-[17px]" />
              <span className="absolute top-0.5 right-0.5 flex h-3.5 min-w-3.5 items-center justify-center rounded-full bg-orange px-1 text-[9px] font-bold text-black tabular-nums">
                {totalScheduledTimers}
              </span>
            </button>
          )}

          <button
            type="button"
            aria-label="切换深浅色"
            title={dark ? "切换为浅色主题" : "切换为深色主题"}
            onClick={() => setDark((d) => !d)}
            className={navIconButtonClass(false)}
          >
            {dark ? <Sun className="size-[17px]" /> : <Moon className="size-[17px]" />}
          </button>

          <button
            type="button"
            title="系统设置"
            aria-label="系统设置"
            onClick={() => setSection("settings")}
            className={navIconButtonClass(section === "settings")}
          >
            {section === "settings" && (
              <span className="absolute top-2 bottom-2 -left-1.5 w-[2.5px] rounded-r bg-accent" />
            )}
            <Settings className="size-[17px]" />
          </button>

          <div ref={accountMenuRef} className="relative mt-1">
            {accountMenuOpen && (
              <div
                role="menu"
                aria-label="账号菜单"
                className="absolute bottom-0 left-11 z-50 w-56 rounded-[12px] border border-line-strong bg-surface p-1.5 shadow-overlay"
              >
                <div className="mb-1 flex items-center gap-2.5 border-b border-line px-2 py-2">
                  <span className="flex size-8 shrink-0 items-center justify-center rounded-full bg-accent-tint text-[12.5px] font-semibold text-accent">
                    A
                  </span>
                  <div className="min-w-0">
                    <div className="truncate text-[13px] font-semibold text-ink">Hub Owner</div>
                    <div className="flex items-center gap-1.5 text-[11px] text-ink-3">
                      <span
                        className={`size-1.5 rounded-full ${sseOnline ? "bg-green" : "bg-orange"}`}
                      />
                      <span className="truncate">
                        {hubId} · {sseOnline ? "实时在线" : "重连中"}
                      </span>
                    </div>
                  </div>
                </div>

                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    openSettingsTab("owner");
                    setAccountMenuOpen(false);
                  }}
                  className="flex w-full items-center justify-between gap-2 rounded-[8px] px-2.5 py-2 text-left text-[13px] text-ink-2 transition-colors hover:bg-hover hover:text-ink"
                >
                  <span>我的档案与环境</span>
                  <span className="text-[11px] text-ink-3">L0 · 飞书</span>
                </button>

                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setSection("settings");
                    setAccountMenuOpen(false);
                  }}
                  className="flex w-full items-center justify-between gap-2 rounded-[8px] px-2.5 py-2 text-left text-[13px] text-ink-2 transition-colors hover:bg-hover hover:text-ink"
                >
                  <span>系统设置</span>
                  <span className="text-[11px] text-ink-3">分诊 · Bot</span>
                </button>

                <div className="my-1 h-px bg-line" />

                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setAccountMenuOpen(false);
                    void handleSignOut();
                  }}
                  className="flex w-full items-center gap-2 rounded-[8px] px-2.5 py-2 text-left text-[13px] text-red transition-colors hover:bg-red-tint"
                >
                  <LogOut className="size-3.5" />
                  <span>退出登录</span>
                </button>
              </div>
            )}

            <button
              type="button"
              aria-expanded={accountMenuOpen}
              title={`Owner (${hubId})`}
              onClick={() => setAccountMenuOpen((v) => !v)}
              className={`relative flex size-8 items-center justify-center rounded-full bg-accent-tint text-[11.5px] font-semibold text-accent transition-opacity hover:opacity-90 ${
                accountMenuOpen || accountSectionActive ? "ring-2 ring-accent/40" : ""
              }`}
            >
              A
              <span
                className={`absolute -right-0.5 -bottom-0.5 size-2 rounded-full ring-[1.5px] ring-page ${
                  sseOnline ? "bg-green" : "bg-orange"
                }`}
              />
            </button>
          </div>
        </div>
      </nav>

      {/* Column 2: Dedicated Session List Drawer (auto-hides on board/spaces/nodes/brain/settings) */}
      {showDesktopSessionDrawer && (
        <aside className="hidden w-[254px] shrink-0 border-r border-line bg-inset/25 md:block">
          {sessionDrawerContent}
        </aside>
      )}

      {/* Mobile Rail Drawer */}
      {mobileRailOpen && (
        <div className="fixed inset-0 z-40 flex md:hidden">
          <div
            className="fixed inset-0 bg-black/45"
            onClick={() => setMobileRailOpen(false)}
          />
          <aside className="relative z-10 w-[82%] max-w-[286px] border-r border-line bg-page shadow-overlay">
            {sessionDrawerContent}
          </aside>
        </div>
      )}

      {/* Main Single-Focus Stage */}
      <main className="min-w-0 flex-1 overflow-hidden">
        <Suspense
          fallback={
            <div className="flex h-48 items-center justify-center">
              <LoadingState variant="Dots" label="Loading…" />
            </div>
          }
        >
          {section === "workspace" && (
            <FrontDeskWorkspace
              spaceId={activeSpaceId}
              spaces={spaces}
              activeSpace={activeSpace}
              targetId={selectedStreamId}
              mainThreadId={mainThreadId}
              streams={streams}
              nodes={nodes}
              gates={gates}
              channels={channelInstances}
              refreshToken={refreshToken}
              drafts={drafts}
              onDraftChange={handleDraftChange}
              onSelectFrontDesk={selectFrontDesk}
              onSelectStream={selectStream}
              onSelectSpace={handleSelectSpace}
              onOpenCreateSpace={() => setCreateSpaceOpen(true)}
              onOpenManageSpace={handleOpenManageSpace}
              onOpenSettingsTriage={() => openSettingsTab("triage")}
              onOpenMobileRail={() => setMobileRailOpen(true)}
              onRefreshStreams={() => refreshCore()}
              onNotify={notify}
            />
          )}
          {section === "spaces" && (
            <SpacesManagerView
              spaces={spaces}
              nodes={nodes}
              initialSelectedId={manageSpaceId}
              initialTab={manageSpaceTab}
              refreshToken={refreshToken}
              onEnterSpace={handleSelectSpace}
              onOpenCreate={() => setCreateSpaceOpen(true)}
              onOpenMobileRail={() => setMobileRailOpen(true)}
              onRefreshSpaces={() => refreshCore()}
              onNotify={notify}
            />
          )}
          {section === "board" && (
            <MattersBoardView
              matters={matters}
              gates={gates}
              nodes={nodes}
              refreshToken={refreshToken}
              activeMatterId={boardMatterId}
              onSelectMatter={setBoardMatterId}
              onOpenThread={(tid) => selectStream(tid)}
              onStartNewTask={selectFrontDesk}
              onRefresh={() => refreshCore()}
              onNotify={notify}
            />
          )}
          {section === "nodes" && (
            <NodesView
              nodes={nodes}
              onOpenMobileRail={() => setMobileRailOpen(true)}
              onRefresh={() => refreshCore()}
              onNotify={notify}
            />
          )}
          {section === "brain" && (
            <BrainVaultView
              spaces={spaces}
              defaultSpaceId={activeSpaceId || defaultSpaceId}
              onNotify={notify}
            />
          )}
          {section === "settings" && (
            <SettingsView
              spaces={spaces}
              defaultSpaceId={activeSpaceId || defaultSpaceId}
              nodes={nodes}
              threads={threads}
              onNotify={notify}
              onChannelsChanged={syncChannelMeta}
              onSpaceUpdated={(updated) =>
                setSpaces((prev) => prev.map((sp) => (sp.id === updated.id ? updated : sp)))
              }
              onSessionInvalidated={() => {
                clearCsrfToken();
                setAuthState("unauthenticated");
              }}
            />
          )}
        </Suspense>
      </main>

      <CmdKSwitcher
        open={cmdKOpen}
        streams={streams}
        onClose={() => setCmdKOpen(false)}
        onSelectFrontDesk={selectFrontDesk}
        onSelectStream={selectStream}
        onSelectSection={(sec) => {
          setSection(sec);
          setMobileRailOpen(false);
        }}
      />

      <CreateSpaceModal
        open={createSpaceOpen}
        spaces={spaces}
        nodes={nodes}
        onClose={() => setCreateSpaceOpen(false)}
        onCreated={(created) => handleSelectSpace(created.id)}
        onNotify={notify}
      />

      <ToastStack
        toasts={toasts}
        onDismiss={(id) => setToasts((cur) => cur.filter((t) => t.id !== id))}
      />
    </div>
  );
}

export default App;
