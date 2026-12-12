import { type ExplorePage } from "./components/workspace/Explore";
import { SessionProvider } from "./components/workspace/session";
import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  BarChart3,
  BookOpen,
  ChevronDown,
  ChevronRight,
  Clock,
  Folder,
  GitBranch,
  Kanban,
  Layers,
  LogOut,
  Moon,
  Orbit,
  Radio,
  Activity,
  Home,
  Network,
  PanelLeft,
  RefreshCw,
  Search,
  Settings,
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
import { formatRelativeTime } from "./lib/format";
import type { SpaceDetailTab } from "./views/SpacesManagerView";

const Explore = lazy(() => import("./components/workspace/Explore"));
const LoginView = lazy(() => import("./views/LoginView"));
const FrontDeskWorkspace = lazy(() => import("./views/FrontDeskWorkspace"));
const SpacesManagerView = lazy(() => import("./views/SpacesManagerView"));
const MattersBoardView = lazy(() => import("./views/MattersBoardView"));
const NodesView = lazy(() => import("./views/NodesView"));
const BrainVaultView = lazy(() => import("./views/BrainVaultView"));
const UsageView = lazy(() => import("./views/UsageView"));
const SettingsView = lazy(() => import("./views/SettingsView"));

type SecondarySection =
  ExplorePage | "workspace" | "spaces" | "board" | "nodes" | "brain" | "usage" | "settings";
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
    if (
      s === "topics" ||
      s === "timers" ||
      s === "activity" ||
      s === "events" ||
      s === "spaces" ||
      s === "nodes" ||
      s === "brain" ||
      s === "usage" ||
      s === "settings"
    ) {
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
  const [collapsedStreamTrees, setCollapsedStreamTrees] = useState<Record<string, boolean>>(() => {
    try {
      const raw = window.localStorage.getItem("alex_collapsed_stream_trees");
      return raw ? (JSON.parse(raw) as Record<string, boolean>) : {};
    } catch {
      return {};
    }
  });
  const [mobileRailOpen, setMobileRailOpen] = useState(false);
  const [railCollapsed, setRailCollapsed] = useState<boolean>(() => {
    try {
      return window.localStorage.getItem("alex_sidebar_collapsed") === "1";
    } catch {
      return false;
    }
  });
  const [brainInitialPath, setBrainInitialPath] = useState<string | null>(null);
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
  const [focusTopic, setFocusTopic] = useState("");
  const [pinnedTopics, setPinnedTopics] = useState<Record<string, string[]>>({});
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
        if (nextSpaceId !== activeSpaceIdRef.current) return;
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
          setPinnedTopics({});
          setDrafts({});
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

  const coreTimerRef = useRef<number | null>(null);
  const coreTimerUrgentRef = useRef<boolean>(false);
  const tokenTimerRef = useRef<number | null>(null);
  const lastCoreAtRef = useRef<number>(0);
  useEffect(() => {
    if (authState !== "authenticated") return;
    // Non-starving throttled refresh:
    // - Structural events (matter/thread/run lifecycle, gates, nodes) refresh the sidebar within <=250ms
    //   and can NEVER be starved by high-frequency streaming frames.
    // - High-frequency streaming events (run.message / run.tool_call / run.progress) bump refreshToken
    //   on a 450ms throttle and trigger a background sidebar sync at most once per 3s.
    const scheduleCoreRefresh = (immediate: boolean) => {
      const now = Date.now();
      const elapsed = now - lastCoreAtRef.current;
      if (immediate && elapsed >= 250) {
        if (coreTimerRef.current) {
          window.clearTimeout(coreTimerRef.current);
          coreTimerRef.current = null;
          coreTimerUrgentRef.current = false;
        }
        lastCoreAtRef.current = now;
        void refreshCore();
        setRefreshToken((x) => x + 1);
        return;
      }
      if (coreTimerRef.current) {
        if (!immediate || coreTimerUrgentRef.current) return; // keep existing deadline; never starve!
        window.clearTimeout(coreTimerRef.current);
        coreTimerRef.current = null;
      }
      const delay = immediate ? Math.max(80, 250 - elapsed) : Math.max(800, 3000 - elapsed);
      coreTimerUrgentRef.current = immediate;
      coreTimerRef.current = window.setTimeout(() => {
        coreTimerRef.current = null;
        coreTimerUrgentRef.current = false;
        lastCoreAtRef.current = Date.now();
        void refreshCore();
        setRefreshToken((x) => x + 1);
      }, delay);
    };

    const scheduleTokenBump = () => {
      if (tokenTimerRef.current) return; // non-starving throttle for active transcript pane
      tokenTimerRef.current = window.setTimeout(() => {
        tokenTimerRef.current = null;
        setRefreshToken((x) => x + 1);
      }, 450);
    };

    let everConnected = false;
    const unsub = subscribeSSE(
      (env) => {
        const ev = env.event;
        if (ev === "gate.opened") {
          notify("info", "有新的决策项等待你拍板");
        }
        const isStreamingOnly =
          ev === "run.message" || ev === "run.tool_call" || ev === "run.progress" || ev === "run.artifact";
        if (isStreamingOnly) {
          scheduleTokenBump();
          scheduleCoreRefresh(false);
        } else {
          scheduleCoreRefresh(true);
        }
      },
      (connected) => {
        setSseOnline(connected);
        if (connected && everConnected) {
          // Catch up any structural updates emitted while Hub restarted or network dropped.
          scheduleCoreRefresh(true);
        }
        if (connected) everConnected = true;
      },
    );

    const onFocusOrVisible = () => {
      if (document.visibilityState === "visible") {
        scheduleCoreRefresh(true);
      }
    };
    window.addEventListener("focus", onFocusOrVisible);
    document.addEventListener("visibilitychange", onFocusOrVisible);

    return () => {
      unsub();
      window.removeEventListener("focus", onFocusOrVisible);
      document.removeEventListener("visibilitychange", onFocusOrVisible);
      if (coreTimerRef.current) {
        window.clearTimeout(coreTimerRef.current);
        coreTimerRef.current = null;
      }
      if (tokenTimerRef.current) {
        window.clearTimeout(tokenTimerRef.current);
        tokenTimerRef.current = null;
      }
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

  const handleDraftChange = useCallback((key: string, update: string | ((previous: string) => string)) => {
    setDrafts((prev) => {
      const value = typeof update === "function" ? update(prev[key] || "") : update;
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
      setFocusTopic("");
      setMainThreadId(null);
      setStreams([]);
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
    setPinnedTopics({});
    setFocusTopic("");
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
    () =>
      matters.filter(
        (m) =>
          m.state !== "done" &&
          m.state !== "canceled" &&
          !(m.source_channel ?? "").trim().toLowerCase().startsWith("system:"),
      ).length,
    [matters],
  );
  const activeNodesCount = useMemo(
    () => nodes.filter((n) => !isNodeRevoked(n)).length,
    [nodes],
  );
  const latestMainActivity = useMemo(() => {
    const mainTh = threads.find((t) => t.id === mainThreadId);
    const ts = mainTh?.last_turn_at || mainTh?.updated_at;
    return ts ? formatRelativeTime(ts) : "";
  }, [threads, mainThreadId]);

  useEffect(() => {
    try {
      window.localStorage.setItem("alex_sidebar_collapsed", railCollapsed ? "1" : "0");
    } catch {
      // ignore
    }
  }, [railCollapsed]);

  useEffect(() => {
    try {
      window.localStorage.setItem(
        "alex_collapsed_stream_trees",
        JSON.stringify(collapsedStreamTrees),
      );
    } catch {
      // ignore
    }
  }, [collapsedStreamTrees]);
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

  const streamForest = useMemo(() => {
    // Build parent -> child trees BEFORE splitting by attention group so a running/needs_you/archived
    // child stays visibly nested under its open parent instead of getting ripped into a flat list.
    type StreamTreeNode = {
      stream: FrontDeskStreamItemDTO;
      children: StreamTreeNode[];
      effectiveGroup: "needs_you" | "working" | "active" | "archived";
    };

    const byId = new Map<string, FrontDeskStreamItemDTO>();
    for (const s of streams) byId.set(s.id, s);

    const openIds = new Set<string>();
    for (const s of streams) {
      if (s.group !== "archived") openIds.add(s.id);
    }

    // Attach children to parent if:
    // - both are open, OR
    // - child is archived while its parent is still open (keep recent derived sub-matters visible under parent), OR
    // - both are archived (preserve hierarchy inside 已沉降归档).
    const childrenByParent = new Map<string, FrontDeskStreamItemDTO[]>();
    const openRoots: FrontDeskStreamItemDTO[] = [];
    const archivedRoots: FrontDeskStreamItemDTO[] = [];

    for (const s of streams) {
      const pid = (s.origin_thread_id || "").trim();
      const parent = pid && pid !== s.id ? byId.get(pid) : undefined;
      const canAttach =
        Boolean(parent) &&
        (openIds.has(pid) || (s.group === "archived" && parent?.group === "archived"));
      if (canAttach) {
        const arr = childrenByParent.get(pid) ?? [];
        arr.push(s);
        childrenByParent.set(pid, arr);
      } else if (s.group === "archived") {
        archivedRoots.push(s);
      } else {
        openRoots.push(s);
      }
    }

    const rankGroup = (g: string): number =>
      g === "needs_you" ? 3 : g === "working" ? 2 : g === "active" ? 1 : 0;

    const buildTree = (
      s: FrontDeskStreamItemDTO,
      visiting: Set<string>,
    ): StreamTreeNode => {
      visiting.add(s.id);
      const rawChildren = childrenByParent.get(s.id) ?? [];
      const kids: StreamTreeNode[] = [];
      let bestGroup: StreamTreeNode["effectiveGroup"] =
        s.group === "needs_you" || s.group === "working" || s.group === "archived"
          ? s.group
          : "active";
      for (const ch of rawChildren) {
        if (visiting.has(ch.id)) continue;
        const childNode = buildTree(ch, visiting);
        kids.push(childNode);
        if (rankGroup(childNode.effectiveGroup) > rankGroup(bestGroup)) {
          bestGroup = childNode.effectiveGroup;
        }
      }
      visiting.delete(s.id);
      return { stream: s, children: kids, effectiveGroup: bestGroup };
    };

    const needsTrees: StreamTreeNode[] = [];
    const workingTrees: StreamTreeNode[] = [];
    const activeTrees: StreamTreeNode[] = [];

    for (const r of openRoots) {
      const tree = buildTree(r, new Set<string>());
      if (tree.effectiveGroup === "needs_you") {
        needsTrees.push(tree);
      } else if (tree.effectiveGroup === "working") {
        workingTrees.push(tree);
      } else {
        activeTrees.push(tree);
      }
    }

    const projectBuckets = new Map<
      string,
      { id: string; title: string; repoNames: Set<string>; nodes: StreamTreeNode[] }
    >();
    const standaloneActive: StreamTreeNode[] = [];

    for (const node of activeTrees) {
      const s = node.stream;
      if (s.project_id || s.project_title) {
        const key = s.project_id || `title:${s.project_title}`;
        const bucket = projectBuckets.get(key) ?? {
          id: key,
          title: s.project_title || "未命名项目",
          repoNames: new Set<string>(),
          nodes: [],
        };
        for (const rn of s.repo_names ?? []) {
          if (rn) bucket.repoNames.add(rn);
        }
        bucket.nodes.push(node);
        projectBuckets.set(key, bucket);
      } else {
        standaloneActive.push(node);
      }
    }

    const projects = Array.from(projectBuckets.values()).map((b) => ({
      id: b.id,
      title: b.title,
      repoNames: Array.from(b.repoNames),
      nodes: b.nodes,
      count: b.nodes.length,
    }));

    const archivedTrees = archivedRoots.map((r) => buildTree(r, new Set<string>()));

    return {
      byId,
      needsTrees,
      workingTrees,
      projects,
      standaloneActive,
      archivedTrees,
    };
  }, [streams]);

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

  const statusLabelForStream = (s: FrontDeskStreamItemDTO): string => {
    if (s.group === "needs_you") return "待你处理";
    if (s.dispatch_missing) return "未启动";
    if (s.group === "working" || Boolean(s.active_run_state)) return "运行中";
    if (s.group === "archived") {
      if (s.matter_state === "canceled") return "已取消";
      if (s.matter_state === "done") return "已完成";
      return "已归档";
    }
    if (s.matter_state === "verifying") return "待验收";
    if (s.matter_state === "done") return "已完成";
    if (s.matter_state === "canceled") return "已取消";
    return "空闲";
  };

  const dotClassForStream = (s: FrontDeskStreamItemDTO): string => {
    if (s.group === "needs_you") return "bg-orange";
    if (s.group === "working" || Boolean(s.active_run_state)) return "ade-live-dot bg-accent text-accent";
    if (s.group === "archived") return "border-[1.5px] border-line-strong/60 bg-transparent";
    if (s.matter_state === "verifying") return "bg-green";
    if (s.matter_state === "done") return "border-[1.5px] border-green/70 bg-transparent";
    return "border-[1.5px] border-line-strong bg-transparent";
  };

  const renderStreamRow = (
    s: FrontDeskStreamItemDTO,
    dotClass: string,
    opts?: {
      showRepo?: boolean;
      nested?: boolean;
      childCount?: number;
      treeCollapsed?: boolean;
      onToggleTree?: () => void;
      detachedParentTitle?: string;
    },
  ) => {
    const isSelected = section === "workspace" && selectedStreamId === s.id;
    const hasDraft = Boolean(drafts[s.id]?.trim());
    const hasTimers = (s.timer_count ?? 0) > 0;
    const primaryRepo = opts?.showRepo && s.repo_names && s.repo_names.length > 0 ? s.repo_names[0] : "";
    const statusLabel = statusLabelForStream(s);
    const isVerifying = s.group !== "working" && !s.active_run_state && s.group !== "needs_you" && s.group !== "archived" && s.matter_state === "verifying";
    const cleanStatus = stripTooltipMarkdown(s.status_line);
    const hasSubLabel = Boolean(opts?.detachedParentTitle);
    const hasChildren = Boolean(opts?.childCount && opts.childCount > 0 && opts?.onToggleTree);
    return (
      <div
        key={s.id}
        className={`mb-0.5 flex w-full items-center gap-0.5 rounded-[7px] transition-colors ${
          isSelected
            ? "bg-hover font-medium text-ink"
            : s.group === "archived" && opts?.nested
              ? "text-ink-3 hover:bg-hover/65 hover:text-ink-2"
              : "text-ink-2 hover:bg-hover/65 hover:text-ink"
        }`}
      >
        {hasChildren && (
          <button
            type="button"
            aria-label={opts?.treeCollapsed ? "展开子会话" : "收起子会话"}
            title={opts?.treeCollapsed ? `展开 ${opts?.childCount} 个子会话` : "收起子会话"}
            onClick={opts?.onToggleTree}
            className="ml-1 inline-flex size-5 shrink-0 items-center justify-center rounded-[5px] text-ink-3 transition-colors hover:bg-inset hover:text-ink"
          >
            {opts?.treeCollapsed ? (
              <ChevronRight className="size-3" />
            ) : (
              <ChevronDown className="size-3" />
            )}
          </button>
        )}
        <button
          type="button"
          onClick={() => selectStream(s.id)}
          title={[
            `[${statusLabel}] ${s.title}`,
            opts?.detachedParentTitle ? `源自父会话: ${opts.detachedParentTitle}` : "",
            s.repo_names?.length ? `仓库: ${s.repo_names.join(", ")}` : "",
            cleanStatus,
          ]
            .filter(Boolean)
            .join("\n")}
          className={`flex min-w-0 flex-1 items-center justify-between gap-2 text-left ${
            hasChildren ? "pr-2 pl-0.5" : "px-2"
          } ${hasSubLabel ? "py-1.5" : "h-[32px]"}`}
        >
          <span className="flex min-w-0 flex-1 items-center gap-1.5">
            {opts?.nested && (
              <span className="shrink-0 font-mono text-[10px] text-ink-3/80">└</span>
            )}
            <span className={`size-1.5 shrink-0 rounded-full ${dotClass}`} title={statusLabel} />
            <span className="min-w-0 flex-1">
              <span className={`block truncate ${opts?.nested ? "text-[12px]" : "text-[12.5px]"}`}>
                {s.title}
              </span>
              {opts?.detachedParentTitle && (
                <span className="block truncate text-[10.5px] text-ink-3">
                  ↳ 源自 {opts.detachedParentTitle}
                </span>
              )}
            </span>
          </span>
          <span className="flex shrink-0 items-center gap-1.5">
            {isVerifying && !primaryRepo && (
              <span className="shrink-0 text-[10px] font-medium text-green/90">
                待验收
              </span>
            )}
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
        {hasChildren && (
          <button
            type="button"
            onClick={opts?.onToggleTree}
            title={opts?.treeCollapsed ? `展开 ${opts?.childCount} 个子会话` : `收起 ${opts?.childCount} 个子会话`}
            className="mr-1.5 shrink-0 rounded-full bg-inset px-1.5 py-0.5 font-mono text-[10px] text-ink-3 tabular-nums transition-colors hover:text-ink"
          >
            +{opts?.childCount}
          </button>
        )}
      </div>
    );
  };

  type RenderableTree = {
    stream: FrontDeskStreamItemDTO;
    children: RenderableTree[];
  };

  const renderStreamTree = (
    node: RenderableTree,
    opts?: { showRepo?: boolean; depth?: number },
  ) => {
    const depth = opts?.depth ?? 0;
    const pid = (node.stream.origin_thread_id || "").trim();
    const detachedParent =
      depth === 0 && pid && pid !== node.stream.id && pid !== mainThreadId
        ? streamForest.byId.get(pid)?.title ||
          threads.find((t) => t.id === pid)?.title ||
          ""
        : "";
    const hasChildren = node.children.length > 0;
    const treeCollapsed = hasChildren && Boolean(collapsedStreamTrees[node.stream.id]);
    return (
      <div key={node.stream.id}>
        {renderStreamRow(node.stream, dotClassForStream(node.stream), {
          showRepo: opts?.showRepo,
          nested: depth > 0,
          childCount: node.children.length,
          treeCollapsed,
          onToggleTree: hasChildren
            ? () =>
                setCollapsedStreamTrees((cur) => ({
                  ...cur,
                  [node.stream.id]: !cur[node.stream.id],
                }))
            : undefined,
          detachedParentTitle: detachedParent || undefined,
        })}
        {hasChildren && !treeCollapsed && (
          <div className="ml-2.5 border-l border-line pl-1.5">
            {node.children.map((ch) =>
              renderStreamTree(ch, {
                showRepo: opts?.showRepo,
                depth: depth + 1,
              }),
            )}
          </div>
        )}
      </div>
    );
  };

  const totalScheduledTimers = streams.reduce((acc, s) => acc + (s.timer_count ?? 0), 0);

  const navItemClass = (active: boolean) =>
    `flex h-[32px] w-full items-center justify-between gap-2 rounded-[8px] px-2.5 text-left text-[12.5px] transition-colors ${
      active
        ? "bg-hover font-medium text-ink"
        : "text-ink-2 hover:bg-hover/65 hover:text-ink"
    }`;

  const pins = pinnedTopics[activeSpaceId] ?? [];
  const togglePin = (name: string) => {
    const next = pins.filter((p) => p !== name);
    if (next.length === pins.length) {
      if (next.length === 3) {
        notify("info", "最多置顶三个话题，请先取消一个置顶");
        return;
      }
      next.unshift(name);
    }
    setPinnedTopics({ ...pinnedTopics, [activeSpaceId]: next });
  };
  const destination = (s: SecondarySection) => {
    if (s === "topics") setFocusTopic("");
    if (s === "workspace") return selectFrontDesk();
    if (s === "spaces") return handleOpenManageSpace();
    setSection(s);
    setMobileRailOpen(false);
  };
  const destinations = [
    ["workspace", "总台", Home],
    ["topics", "话题", Orbit],
    ["board", "事项看板", Kanban],
    ["timers", "定时任务", Clock],
    ["events", "事件流", Radio],
    ["brain", "知识库与密钥", BookOpen],
    ["spaces", "空间与仓库", Layers],
    ["nodes", "Hub 与节点", Network],
    ["activity", "运行与诊断", Activity],
    ["usage", "用量与额度", BarChart3],
    ["settings", "设置", Settings],
  ] as const;
  const mark = (
    <svg viewBox="0 0 32 32" width="32" height="32" aria-hidden="true">
      <rect width="32" height="32" rx="10" fill="#006f5e" />
      <path d="M6 24 15 6h2l9 18h-5l-5-10-5 10z" fill="white" />
      <path d="m14 22 2-4 2 4-2 2z" fill="#80ecd3" />
    </svg>
  );
  const unifiedSidebarContent = (
    <div className="ws-rail flex h-full flex-col select-none">
      <button className="ws-brand" onClick={selectFrontDesk}>
        {mark}Alex
      </button>
      {/* Unified Sidebar Top Bar (52px): Space Switcher + Search + Explicit Collapse */}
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
            title="搜索话题、事项或页面 (⌘K)"
            aria-label="搜索或跳转"
            onClick={() => setCmdKOpen(true)}
            className="inline-flex size-7 items-center justify-center rounded-[7px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
          >
            <Search className="size-3.5" />
          </button>
          <button
            type="button"
            title="收起侧栏 (⌘B)"
            aria-label="收起侧栏"
            onClick={() => setRailCollapsed(true)}
            className="hidden size-7 items-center justify-center rounded-[7px] text-ink-3 transition-colors hover:bg-hover hover:text-ink md:inline-flex"
          >
            <PanelLeft className="size-3.5" />
          </button>
          <button
            type="button"
            aria-label="关闭侧栏"
            onClick={() => setMobileRailOpen(false)}
            className="size-7 items-center justify-center rounded-[7px] text-ink-3 hover:bg-hover hover:text-ink md:hidden"
          >
            <X className="size-4" />
          </button>
        </div>
      </div>

      {/* Hero Entry Card: Alex FrontDesk Main Conversation */}
      <div className="shrink-0 px-2.5 pt-2.5 pb-1">
        <button
          type="button"
          onClick={selectFrontDesk}
          className={`flex w-full items-center gap-2.5 rounded-[11px] border px-2.5 py-2 text-left transition-colors ${
            section === "workspace" && selectedStreamId === "frontdesk"
              ? "border-accent/45 bg-surface shadow-hairline"
              : "border-line bg-surface/75 hover:border-line-strong hover:bg-surface"
          }`}
        >
          <Home size={17} />
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5">
              <span className="truncate text-[12.5px] font-semibold text-ink">总台</span>
              <span
                className={`text-[11px] ${
                  needsStreams.length > 0
                    ? "text-orange"
                    : workingStreams.length > 0
                      ? "text-accent"
                      : "text-green"
                }`}
              >
                {needsStreams.length > 0
                  ? `${needsStreams.length} 待拍板`
                  : workingStreams.length > 0
                    ? `${workingStreams.length} 推进中`
                    : "空闲"}
              </span>
            </div>
            <div className="truncate text-[11px] text-ink-3">
              {Boolean(drafts[`frontdesk:${activeSpaceId || "default"}`]?.trim())
                ? "有未发草稿"
                : latestMainActivity
                  ? `上次活跃 ${latestMainActivity}`
                  : "主对话 · 随时派活"}
            </div>
          </div>
        </button>
      </div>

      {/* Primary Labeled Navigation + Collapsible "更多" Group */}
      <nav aria-label="主导航" className="shrink-0 space-y-0.5 px-2 pt-1 pb-1.5">
        {destinations.map(([s, name, Icon]) =>
          s === "topics" || s === "activity" || s === "timers" || s === "events" ? (
            <button key={s} onClick={() => destination(s)} className={navItemClass(section === s)}>
              <span className="flex items-center gap-2">
                <Icon size={16} />
                {name}
              </span>
              {s === "timers" && totalScheduledTimers > 0 && <small>{totalScheduledTimers}</small>}
            </button>
          ) : null,
        )}
        <button
          type="button"
          onClick={() => {
            setSection("board");
            setMobileRailOpen(false);
          }}
          className={navItemClass(section === "board")}
        >
          <span className="flex min-w-0 items-center gap-2">
            <Kanban className="size-3.5 shrink-0 text-ink-3" />
            <span className="truncate">事项看板</span>
          </span>
          {needsStreams.length > 0 ? (
            <span className="flex h-4 min-w-4 items-center justify-center rounded-full bg-orange px-1 font-mono text-[10px] font-bold text-black tabular-nums">
              {needsStreams.length}
            </span>
          ) : openMatterCount > 0 ? (
            <span className="font-mono text-[11px] text-ink-3 tabular-nums">
              {openMatterCount}
            </span>
          ) : null}
        </button>

        <button
          type="button"
          onClick={() => {
            setBrainInitialPath(null);
            setSection("brain");
            setMobileRailOpen(false);
          }}
          className={navItemClass(section === "brain")}
        >
          <span className="flex min-w-0 items-center gap-2">
            <BookOpen className="size-3.5 shrink-0 text-ink-3" />
            <span className="truncate">知识库与密钥</span>
          </span>
        </button>

            <button
              type="button"
              onClick={() => handleOpenManageSpace()}
              className={navItemClass(section === "spaces")}
            >
              <span className="flex min-w-0 items-center gap-2">
                <Layers className="size-3.5 shrink-0 text-ink-3" />
                <span className="truncate">空间与仓库</span>
              </span>
              <span className="font-mono text-[11px] text-ink-3 tabular-nums">
                {spaces.length}
              </span>
            </button>

            <button
              type="button"
              onClick={() => {
                setSection("nodes");
                setMobileRailOpen(false);
              }}
              className={navItemClass(section === "nodes")}
            >
              <span className="flex min-w-0 items-center gap-2">
                <Network className="size-3.5 shrink-0 text-ink-3" />
                <span className="truncate">Hub 与节点</span>
              </span>
              {nodeAttentionCount > 0 ? (
                <span className="flex h-4 min-w-4 items-center justify-center rounded-full bg-orange px-1 font-mono text-[10px] font-bold text-black tabular-nums">
                  {nodeAttentionCount}
                </span>
              ) : (
                <span className="font-mono text-[11px] text-green tabular-nums">
                  {onlineNodeCount}/{activeNodesCount || nodes.length}
                </span>
              )}
            </button>

            <button
              type="button"
              onClick={() => {
                setSection("usage");
                setMobileRailOpen(false);
              }}
              className={navItemClass(section === "usage")}
            >
              <span className="flex min-w-0 items-center gap-2">
                <BarChart3 className="size-3.5 shrink-0 text-ink-3" />
                <span className="truncate">用量与额度</span>
              </span>
            </button>

      </nav>

      {runningNowTasks.length > 0 && (
        <div className="shrink-0 px-2.5 pb-1.5">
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
              openAll: "查看事项看板",
              empty: "当前无后台任务",
              idle: "当前空闲",
            }}
          />
        </div>
      )}

      <div className="mx-3 h-px shrink-0 bg-line" />

      {/* Scrollable Unified Conversation & Matter Tree */}
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pt-2 pb-3">
        {pins.length > 0 && (
          <div className="mb-2">
            <span className="px-2 text-xs text-ink-3">置顶话题</span>
            {pins.map((p) => (
              <button
                key={p}
                className={navItemClass(false)}
                onClick={() => {
                  setFocusTopic(p);
                  setSection("topics");
                  setMobileRailOpen(false);
                }}
              >
                <span className="truncate">{p}</span>
                <ChevronRight size={14} />
              </button>
            ))}
          </div>
        )}
        {streamForest.needsTrees.length > 0 && (
          <div className="mb-2">
            <div className="flex items-center justify-between px-2 pt-1 pb-1 text-[11px] font-medium text-ink-3">
              <span>待拍板</span>
              <span className="font-mono">{needsStreams.length}</span>
            </div>
            {streamForest.needsTrees.map((node) => renderStreamTree(node, { showRepo: true }))}
          </div>
        )}

        {streamForest.workingTrees.length > 0 && (
          <div className="mb-2">
            <div className="flex items-center justify-between px-2 pt-1 pb-1 text-[11px] font-medium text-ink-3">
              <span>进行中</span>
              <span className="font-mono">{workingStreams.length}</span>
            </div>
            {streamForest.workingTrees.map((node) => renderStreamTree(node, { showRepo: true }))}
          </div>
        )}

        {streamForest.projects.length > 0 && (
          <div className="mb-2 space-y-1">
            <div className="flex items-center justify-between px-2 pt-1 pb-0.5 text-[11px] font-medium text-ink-3">
              <span>项目与仓库</span>
              <span className="font-mono">{streamForest.projects.length}</span>
            </div>
            {streamForest.projects.map((proj) => {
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
                      {proj.nodes.map((node) =>
                        renderStreamTree(node, { showRepo: proj.repoNames.length > 1 }),
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}

        {streamForest.standaloneActive.length > 0 && (
          <div className="mb-2">
            <div className="flex items-center justify-between px-2 pt-1 pb-1 text-[11px] font-medium text-ink-3">
              <span>最近会话</span>
              <button onClick={() => destination("topics")}>
                全部 {streamForest.standaloneActive.length}
              </button>
            </div>
            {streamForest.standaloneActive
              .slice(0, 4)
              .map((node) => renderStreamTree(node, { showRepo: true }))}
          </div>
        )}

        {streamForest.archivedTrees.length > 0 && (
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
              streamForest.archivedTrees.map((node) => renderStreamTree(node, { showRepo: false }))}
          </div>
        )}
      </div>

      {/* Pinned Bottom Footer: Settings + Theme + Account Popover */}
      <div className="flex shrink-0 items-center justify-between gap-1.5 border-t border-line px-2 py-2">
        <button
          type="button"
          onClick={() => {
            setSection("settings");
            setMobileRailOpen(false);
          }}
          className={`flex h-8 min-w-0 flex-1 items-center gap-2 rounded-[8px] px-2.5 text-left text-[12.5px] transition-colors ${
            section === "settings"
              ? "bg-hover font-medium text-ink"
              : "text-ink-2 hover:bg-hover/65 hover:text-ink"
          }`}
        >
          <Settings className="size-3.5 shrink-0 text-ink-3" />
          <span className="truncate">系统设置</span>
        </button>

        <button
          type="button"
          aria-label="切换深浅色"
          title={dark ? "切换为浅色主题" : "切换为深色主题"}
          onClick={() => setDark((d) => !d)}
          className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
        >
          {dark ? <Sun className="size-3.5" /> : <Moon className="size-3.5" />}
        </button>

        <div ref={accountMenuRef} className="relative shrink-0">
          {accountMenuOpen && (
            <div
              role="menu"
              aria-label="账号菜单"
              className="absolute right-0 bottom-10 z-50 w-56 rounded-[12px] border border-line-strong bg-surface p-1.5 shadow-overlay"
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
                  setSection("usage");
                  setAccountMenuOpen(false);
                }}
                className="flex w-full items-center justify-between gap-2 rounded-[8px] px-2.5 py-2 text-left text-[13px] text-ink-2 transition-colors hover:bg-hover hover:text-ink"
              >
                <span>用量与订阅额度</span>
                <span className="text-[11px] text-ink-3">实时</span>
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
            title={`Owner (${hubId} · ${sseOnline ? "实时在线" : "重连中"})`}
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
    </div>
  );

  return (
    <div className="flex h-dvh w-full overflow-hidden bg-page text-ink">
      {railCollapsed && (
        <nav className="ws-mini hidden md:flex" aria-label="折叠导航">
          <button title="展开侧栏" onClick={() => setRailCollapsed(false)}>
            {mark}
          </button>
          <button title="搜索" onClick={() => setCmdKOpen(true)}>
            <Search />
          </button>
          {destinations.map(([s, name, Icon]) => (
            <button
              key={s}
              aria-label={name}
              title={name}
              aria-pressed={section === s}
              onClick={() => destination(s)}
            >
              <Icon />
            </button>
          ))}
        </nav>
      )}
      {!railCollapsed && (
        <aside
          aria-label="主导航与会话栏"
          className="hidden w-[240px] shrink-0 border-r border-line bg-inset/40 md:block"
        >
          {unifiedSidebarContent}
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
            {unifiedSidebarContent}
          </aside>
        </div>
      )}

      {/* Main Single-Focus Stage */}
      <main className="min-w-0 flex-1 overflow-hidden">
        <SessionProvider key={activeSpaceId}>
          <Suspense
            fallback={
              <div className="flex h-48 items-center justify-center">
                <LoadingState variant="Dots" label="Loading…" />
              </div>
            }
          >
            {(section === "topics" ||
              section === "events" ||
              section === "timers" ||
              section === "activity") && (
              <Explore
                focus={focusTopic}
                matters={matters}
                pins={pins}
                togglePin={togglePin}
                key={section + activeSpaceId + focusTopic}
                page={section}
                space={activeSpaceId}
                threads={threads}
                streams={streams}
                nodes={nodes}
                select={selectStream}
                menu={() => setMobileRailOpen(true)}
                refresh={() => refreshCore()}
                revision={refreshToken}
                main={mainThreadId || ""}
              />
            )}
            {section === "workspace" && (
              <FrontDeskWorkspace
                matters={matters}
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
                showSidebarToggle={railCollapsed}
                onExpandSidebar={() => setRailCollapsed(false)}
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
                showSidebarToggle={railCollapsed}
                onExpandSidebar={() => setRailCollapsed(false)}
                onRefreshSpaces={() => refreshCore()}
                onNotify={notify}
              />
            )}
            {section === "board" && (
              <MattersBoardView
                drafts={drafts}
                onDraftChange={handleDraftChange}
                matters={matters}
                gates={gates}
                nodes={nodes}
                activeSpaceId={activeSpaceId || defaultSpaceId}
                refreshToken={refreshToken}
                activeMatterId={boardMatterId}
                showSidebarToggle={railCollapsed}
                onExpandSidebar={() => setRailCollapsed(false)}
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
                showSidebarToggle={railCollapsed}
                onExpandSidebar={() => setRailCollapsed(false)}
                onRefresh={() => refreshCore()}
                onNotify={notify}
              />
            )}
            {section === "brain" && (
              <BrainVaultView
                spaces={spaces}
                defaultSpaceId={activeSpaceId || defaultSpaceId}
                initialDocPath={brainInitialPath}
                showSidebarToggle={railCollapsed}
                onExpandSidebar={() => setRailCollapsed(false)}
                onNotify={notify}
              />
            )}
            {section === "usage" && (
              <UsageView
                refreshToken={refreshToken}
                showSidebarToggle={railCollapsed}
                onExpandSidebar={() => setRailCollapsed(false)}
                onNotify={notify}
              />
            )}
            {section === "settings" && (
              <SettingsView
                spaces={spaces}
                defaultSpaceId={activeSpaceId || defaultSpaceId}
                nodes={nodes}
                threads={threads}
                showSidebarToggle={railCollapsed}
                onExpandSidebar={() => setRailCollapsed(false)}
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
        </SessionProvider>
      </main>

      <CmdKSwitcher
        key={activeSpaceId}
        space={activeSpaceId}
        onDoc={(path) => {
          setBrainInitialPath(path);
          setSection("brain");
          setMobileRailOpen(false);
        }}
        open={cmdKOpen}
        streams={streams}
        onClose={() => setCmdKOpen(false)}
        onSelectFrontDesk={selectFrontDesk}
        onSelectStream={selectStream}
        onSelectSection={destination}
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
