import { useEffect, useRef } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { api } from "./client";
import { monitorPage } from "./pageTiming";
import { ifOlder } from "./revision";
import { forgetWaits } from "./waits";
import { checkLogin, loginExpired, onLoggedIn, useOwnerPage } from "./webAccess";

const EVENT_QUERY_KEYS: Record<string, string[]> = {
  "node.updated": ["desk", "nodes", "node", "status", "tiers", "threads", "thread"],
  "feishu.updated": ["feishu", "feishuStatus", "status", "threads", "profiles"],
  "feishu.status": ["feishu", "feishuStatus", "status", "threads", "profiles"],
  "profile.updated": ["profiles"],
  "group.updated": ["progress", "groups", "status"],
  "feishu.inbound": ["feishu", "feishuStatus", "status", "threads"],
  "reply.seen": ["threads"],
  "thread.pinned": ["threads"],
  "thread.filed": ["threads", "thread", "filing"],
  "topic.updated": ["thread"],
  "topic-notes.updated": ["topic-notes"],
  "thread.updated": ["desk", "topic-notes", "timeline", "threads", "thread", "status", "triggers"],
  "session.started": ["timeline", "threads", "thread", "status", "triggers", "meet"],
  "session.completed": ["timeline", "threads", "thread", "status", "triggers"],
  "session.error": ["timeline", "threads", "thread", "status", "triggers"],
  "session.handoff": ["timeline", "threads", "thread", "status"],
  "session.detached": ["timeline", "threads", "thread", "status"],
  "session.reconciled": ["timeline", "threads", "thread", "status", "triggers"],

  "assistant.message": ["timeline", "threads", "thread", "status"],
  "intake.routed": ["desk", "timeline", "threads", "thread", "status", "classifier", "routeQuestions"],
  "intake.asked": ["timeline", "classifier", "routeQuestions"],
  "message.recalled": ["waits", "mission", "topic-notes", "timeline", "threads", "thread", "status"],
  "approval.requested": ["timeline", "approvals", "thread", "threads", "status"],
  "approval.resolved": ["timeline", "approvals", "thread", "threads", "status"],
  "usage.reported": ["telemetryUsage", "budget"],
  "budget.updated": ["budget"],
  "budget.paused": ["budget"],
  "budget.resumed": ["budget", "triggers"],
  "meet.updated": ["meet", "look", "personalSettings", "thread"],
  "look.updated": ["look"],
  "layout.updated": ["layout"],
  "mission.updated": ["results", "result", "timeline", "missions", "mission", "projects", "threads", "thread", "status", "publishing"],
  "mission.mailbox.dispatched": ["missions","mission","threads"],
  "project.updated": ["projects", "filing"],
  "project.filing": ["filing"],
  "project.deleted": ["projects", "projectPolicies", "filing", "missions", "mission", "threads", "thread"],
  "trigger.updated": ["timeline", "triggers", "status"],
  "trigger.fired": ["triggers", "status"],
  "trigger.coalesced": ["triggers", "status"],
  "tiers.updated": ["timeline", "tiers", "classifier", "config", "status"],
  "availability.updated": ["availability", "tiers"],
  "config.updated": ["desk", "threads", "timeline", "tiers", "classifier", "config", "status"],
  "timeline.updated": ["timeline"],
  "publishing.updated": ["publishing", "progress"],
  "results.updated": ["results", "result", "progress", "mission"],
};

const STREAM_EVENTS = new Set(["ready", "send.waiting", "assistant.delta", "tool.started", "tool.completed", "session.activity", "assistant.message", "session.completed", "session.error", "session.reconciled"]);
const EVENT_NAMES = new Set([...Object.keys(EVENT_QUERY_KEYS), ...STREAM_EVENTS, "ping"]);
type Detail = Awaited<ReturnType<typeof api.threadDetail>>;
type StreamHandler = (type: string, payload: Record<string, unknown>) => void;
const subscribers = new Set<StreamHandler>();

export function subscribeToStream(handler: StreamHandler) {
  subscribers.add(handler);
  return () => { subscribers.delete(handler); };
}

/** Alex 又有回音了，而实时更新还断着：不等下一次重试，现在就接上。 */
export let reconnectIfCut = () => {};

/** 读到的这条对话提到另一条没有：从哪条分出来的、同一件事、分工、交接。还没读到的不知道，当作提到。说过的话和步骤不算。 */
const refersTo = (read: unknown, id: string) =>
  !read || JSON.stringify(read, (key, value) => (key === "messages" || key === "tool_runs" ? undefined : value)).includes(id);
/** 读到的是一条在做的对话。同一条底下还记着别的，没有 thread。 */
const atWork = (read?: Partial<Detail>) => [read?.thread?.Status, read?.session?.Status].some(s => ["starting", "queued", "running", "waiting_approval"].includes(s ?? ""));
const INVALIDATE_DEBOUNCE_MS = 180;
// 设备结束一轮时常紧接着发来数条更新。合并这一小批，当前会话的三处状态一起读。
const TURN_ENDED_MS = 32;
// 左栏那份对话一次就是两百条。几件事一起在做时变个不停，读完一次隔这么久再读下一次。
const THREADS_EVERY_MS = 2000;
// 没有人在看时只读标题上那个数要用的，和开着的那一页：总台的线，或者这条对话。其余的记成过期，回到前台时由 react-query 补读一次。
// 总台的线要在离开时就读到：一回来就会告诉 Alex 看过了，那时才读，「你离开的」已经不在里面。
const READ_UNSEEN = new Set(["status", "progress"]);
const RETRY_MIN_MS = 1000;
const RETRY_MAX_MS = 30_000;
// Hub 每 15 秒发一次 ping。手机切后台、换网络时连接会断得没有任何信号，只能靠太久没动静来发现。
const QUIET_MS = 35_000;

/**
 * Subscribes to Hub SSE `/api/v1/events` and coalesces scoped query invalidations.
 * 断线后自己重连：浏览器收到 502 会永久关掉连接，所以不靠它自带的重连。
 */
export function useHubEvents(): void {
  const owner = useOwnerPage();
  const qc = useQueryClient();
  // 登录过期只停采样。重建订阅会绕过重连前的登录检查，再发一次已过期的请求。
  const timing = useRef<ReturnType<typeof monitorPage> | undefined>(undefined);
  useEffect(() => {
    if (!owner) return;
    const monitor = monitorPage();
    timing.current = monitor;
    return () => {
      timing.current = undefined;
      monitor.stop();
    };
  }, [owner]);

  useEffect(() => {
    let es: EventSource | undefined;
    let timer = 0; // 连着时等太久没动静，断开后等下一次重连
    let round = 0; // 核对登录要等一会儿，期间又重连过的旧一轮作废
    let delay = RETRY_MIN_MS;
    let hiddenAt = 0;
    let missed = false;
    let at: number | undefined; // 到这一刻为止的变化都听到了
    // 两张表都按要读的东西记：一类清单是它的名字，一条对话是 thread/编号，互不顶替。
    const refreshes = new Map<string, { timer: number; due: number }>();
    const reading = new Map<string, "clean" | "changed" | "urgent">();
    let threadsAt = 0;
    let suspended = false;
    let resumeTimer = 0;

    // 第一次还没读完的，invalidateQueries 不会重来，只等那一次；它带回来的可能还是变化之前的样子，读完再读一次。
    const readAgain = async (queryKey?: string[]) => {
      if (suspended) return;
      const early = qc.getQueryCache().findAll({ queryKey, type: "active", fetchStatus: "fetching", predicate: q => q.state.data === undefined });
      await qc.invalidateQueries({ queryKey });
      if (suspended) return;
      await Promise.all(early.map(q => qc.invalidateQueries({ queryKey: q.queryKey, exact: true }, { cancelRefetch: false })));
    };

    // 多件事会一起发状态。慢连接上重复取消同一个请求会使对话一直停在旧状态。
    // 每一类读完再补一次，读取期间发生的所有变化都包含在补读里。
    const readTask = async (key: string) => {
      reading.set(key, "clean");
      try {
        await readAgain(key.split("/"));
      } finally {
        if (key === "threads") threadsAt = Date.now();
        const again = reading.get(key);
        reading.delete(key);
        if (again && again !== "clean" && !suspended) scheduleKey(key, again === "urgent");
      }
    };

    const scheduleKey = (key: string, urgent = false) => {
      const inFlight = reading.get(key);
      if (inFlight) {
        reading.set(key, urgent || inFlight === "urgent" ? "urgent" : "changed");
        return;
      }
      const now = Date.now();
      const due = urgent ? now + TURN_ENDED_MS : Math.max(now + INVALIDATE_DEBOUNCE_MS, key === "threads" ? threadsAt + THREADS_EVERY_MS : 0);
      const waiting = refreshes.get(key);
      if (waiting) {
        if (waiting.due <= due) return;
        window.clearTimeout(waiting.timer);
      }
      const tid = window.setTimeout(() => {
        refreshes.delete(key);
        if (key.startsWith("thread/") || key === "threads" || key === "timeline" || key === "progress" || key === "groups") void readTask(key);
        else void readAgain([key]);
      }, due - now);
      refreshes.set(key, { timer: tid, due });
    };

    /** 一件变化要重读哪几条对话：它说的那条，和提到那条的。正在读的带回来的可能提到，也算。没说是哪条，就是全部。 */
    const talks = (id?: string) => [...new Set(qc.getQueryCache().findAll({ queryKey: ["thread"] })
      .filter(q => q.queryKey[1] && (!id || q.queryKey[1] === id || q.state.fetchStatus === "fetching" || refersTo(q.state.data, id)))
      .map(q => `thread/${q.queryKey[1]}`))];

    const changed = (key: string, urgent = false, open = false) => {
      // 正在读的那一份可能是变化之前的，它读完会被当成最新，所以照常再读一次。
      if (document.visibilityState !== "hidden" || READ_UNSEEN.has(key) || open || (key === "timeline" && window.location.pathname === "/") || qc.isFetching({ queryKey: key.split("/") })) scheduleKey(key, urgent);
      else void qc.invalidateQueries({ queryKey: key.split("/"), refetchType: "none" });
    };

    const tell: StreamHandler = (type, payload) => { for (const fn of subscribers) fn(type, payload); };

    /** 没有漏过变化，正在说的那几个字还是可能漏了：在做的那条补读一次。 */
    const catchPieces = async () => {
      const open = qc.getQueryCache().findAll({ queryKey: ["thread"], type: "active" });
      await Promise.all(open.filter(q => !q.state.data).map(q => qc.refetchQueries({ queryKey: q.queryKey, exact: true }, { cancelRefetch: false })));
      if (!suspended && open.some(q => atWork(q.state.data as Detail | undefined))) tell("ready", {});
    };

    /** 接上了，Hub 变到了 revision。中间没有变化的，读过的就还是对的。 */
    const ready = (revision: number) => {
      const heardAll = at !== undefined && at >= revision;
      const first = !missed && at === undefined;
      missed = false;
      at = revision;
      if (heardAll) {
        // 断着的时候没读成的，和还挂在旧连接上的，再读一次。
        if (document.visibilityState !== "hidden") void qc.refetchQueries({ type: "active", predicate: q => q.state.status === "error" || q.state.fetchStatus !== "idle" || q.state.isInvalidated });
        void catchPieces();
      } else if (first) {
        // 首次读取和订阅之间，另一入口可能已经把一件事从下发做到结束，这时第一份进度里甚至没有它。
        // 与接上后同时来的事件合并补读一次。群列表首读会在后台补齐群名，更新可能早于订阅，也在内。
        ifOlder(revision, () => {
          if (suspended) return;
          for (const key of ["progress", "groups", "publishing", ...EVENT_QUERY_KEYS["session.completed"]!]) {
            if (key === "thread") talks().forEach(one => changed(one));
            else changed(key);
          }
        });
        void catchPieces();
      } else {
        // 断线时漏过变化，或者连着却读得太慢，Hub 那边丢掉过。没有人在看时只记成过期。
        forgetWaits();
        if (document.visibilityState !== "hidden") void readAgain();
        else for (const key of new Set(qc.getQueryCache().getAll().map(({ queryKey: [name, id] }) => (name === "thread" && id ? `thread/${id}` : String(name))))) changed(key);
        tell("ready", {});
      }
    };

    const onEvent = (event: Event) => {
      if (suspended) return;
      const name = event.type;
      if (name !== "ready" && name !== "ping") timing.current?.receive((event as MessageEvent).lastEventId);
      heard();
      let payload: Record<string, unknown> | undefined;
      try { payload = JSON.parse((event as MessageEvent<string>).data); }
      catch { /* Still refresh the usual queries for an older stream. */ }
      if (name === "ready") return ready(Number(payload?.revision));
      // 正在说的那几个字漏了，下一段接不上时会自己补读，不算变化。ping 带的是前一件的编号，可能就是那几个字的。
      if (name !== "ping" && name !== "assistant.delta" && name !== "session.activity") at = Math.max(at ?? 0, Number((event as MessageEvent).lastEventId));
      // 刚接上就断的不算恢复，撑到第一次 ping 才把间隔调回最短，不然会一直每秒重读一遍。
      if (name === "ping") delay = RETRY_MIN_MS;
      if (name === "message.recalled") forgetWaits();
      const keys = EVENT_QUERY_KEYS[name];
      // 一条回答后面还可能接着做。只在 Hub 结束这一轮后提前回读，其他对话仍限频。
      // 同一个 session 可能已接手下一轮，不能用迟到的事件直接把它标成完成。
      const ended = name === "session.completed" || name === "session.error" || name === "session.detached" ||
        (name === "session.reconciled" && payload?.status === "outcome_unknown");
      const talk = payload?.thread_id ? String(payload.thread_id) : undefined;
      const open = !!talk && window.location.pathname === `/c/${talk}`;
      const here = ended && open;
      // 说到事项的，同一件事项的几条对话都算。
      const about = payload?.mission_id ? undefined : talk;
      for (const k of keys ?? []) {
        if (k !== "thread") changed(k, here && k === "threads");
        else for (const one of talks(about)) {
          const own = open && one === `thread/${talk}`;
          changed(one, own && here, own);
        }
      }
      // 改动看不到多半是因为设备不在线，它一进一出就重问一次。
      if (name === "node.updated") void qc.invalidateQueries({ queryKey: ["worktree-diff"], predicate: q => q.state.status === "error" });
      if (name !== "reply.seen" && name !== "thread.pinned" && name !== "thread.filed" && keys?.some(k => ["missions", "threads", "approvals", "triggers"].includes(k))) scheduleKey("progress", here);
      if (STREAM_EVENTS.has(name) && payload && typeof payload === "object") tell(name, payload);
    };

    const heard = () => {
      window.clearTimeout(timer);
      timer = window.setTimeout(lost, QUIET_MS);
    };
    const close = () => {
      round++;
      window.clearTimeout(timer);
      es?.close();
    };
    const lost = () => {
      if (suspended) return;
      close();
      missed = true;
      timer = window.setTimeout(() => void (loginExpired() || connect()), delay);
      delay = Math.min(delay * 2, RETRY_MAX_MS);
    };
    const connect = async () => {
      if (suspended) return;
      close();
      if (missed) {
        const mine = round;
        const login = await checkLogin();
        if (mine !== round || login === "expired") return;
        if (login === "down") {
          // 顶部那条“连不上”看的是它，不等下一个十秒。已经在问的不重来，重来就又从头等起。
          void qc.invalidateQueries({ queryKey: ["status"] }, { cancelRefetch: false });
          return lost();
        }
      }
      es = new EventSource("/api/v1/events");
      for (const name of EVENT_NAMES) es.addEventListener(name, onEvent);
      es.onerror = lost;
      heard();
    };
    const reconnect = () => {
      missed = true;
      delay = RETRY_MIN_MS;
      void connect();
    };
    // 网断了，旧连接可能过半分钟才报错。这时就问一次，连不上早点写出来。
    const offline = () => {
      if (suspended) return;
      void qc.invalidateQueries({ queryKey: ["status"] }, { cancelRefetch: false });
      lost();
    };
    // 按切走多久来判断，不按多久没收到消息：积压的消息醒来那一刻才送到，看着像连接还活着。
    const onVisibility = () => {
      if (document.visibilityState === "hidden") hiddenAt = Date.now();
      else if (es?.readyState !== EventSource.OPEN || Date.now() - hiddenAt > QUIET_MS) reconnect();
    };
    // 整页跳转不会先卸载 React。WebKit 销毁旧文档时，延迟回读可能正好发出请求。
    // 进入往返缓存也先停订阅，返回时重新核验登录并补读错过的变化。
    const suspend = () => {
      window.clearTimeout(resumeTimer);
      suspended = true;
      at = undefined; // 记着要读的都扔了，回来得整份再读
      close();
      for (const { timer } of refreshes.values()) window.clearTimeout(timer);
      refreshes.clear();
    };
    const resume = () => {
      if (!suspended) return;
      window.clearTimeout(resumeTimer);
      suspended = false;
      reconnect();
    };

    // WebKit can stop accepting requests before pagehide. Stop scheduling
    // at the start of a full navigation, without requesting a confirmation.
    // If the reader stays (an unsaved edit or an aborted navigation), the
    // original document must resume. pagehide cancels this fallback.
    const leaving = (event: BeforeUnloadEvent) => {
      suspend();
      resumeTimer = window.setTimeout(() => {
        if (event.defaultPrevented) resume();
        else resumeTimer = window.setTimeout(resume, QUIET_MS);
      }, INVALIDATE_DEBOUNCE_MS);
    };

    void connect();
    window.addEventListener("beforeunload", leaving);
    window.addEventListener("pagehide", suspend);
    window.addEventListener("pageshow", resume);
    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("online", reconnect);
    window.addEventListener("offline", offline);
    reconnectIfCut = () => { if (es?.readyState !== EventSource.OPEN) reconnect(); };
    const forget = onLoggedIn(() => {
      at = undefined;
      reconnect();
    });
    return () => {
      suspend();
      forget();
      window.removeEventListener("beforeunload", leaving);
      window.removeEventListener("pagehide", suspend);
      window.removeEventListener("pageshow", resume);
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("online", reconnect);
      window.removeEventListener("offline", offline);
      reconnectIfCut = () => {};
    };
  }, [qc]);
}
