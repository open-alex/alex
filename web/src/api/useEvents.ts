import { useEffect } from "react";
import { useQueryClient } from "@tanstack/react-query";

const EVENT_QUERY_KEYS: Record<string, string[]> = {
  "node.updated": ["nodes", "node", "status", "tiers"],
  "feishu.updated": ["feishu", "feishuStatus", "status", "threads"],
  "feishu.status": ["feishu", "feishuStatus", "status", "threads"],
  "feishu.inbound": ["feishu", "feishuStatus", "status", "threads"],
  "thread.updated": ["threads", "thread", "status"],
  "session.started": ["threads", "thread", "status"],
  "session.completed": ["threads", "thread", "status"],
  "session.error": ["threads", "thread", "status"],
  "session.handoff": ["threads", "thread", "status"],
  "session.detached": ["threads", "thread", "status"],
  "session.reconciled": ["threads", "thread", "status"],

  "assistant.message": ["threads", "thread", "status"],
  "intake.routed": ["threads", "thread", "status"],
  "message.recalled": ["threads", "thread", "status"],
  "approval.requested": ["approvals", "thread", "threads", "status"],
  "approval.resolved": ["approvals", "thread", "threads", "status"],
  "usage.reported": ["telemetry", "telemetryUsage", "budget", "status"],
  "mission.updated": ["missions", "mission", "projects", "threads", "thread", "status"],
  "mission.mailbox.dispatched": ["missions","mission","threads"],
  "project.updated": ["projects"],
  "trigger.updated": ["triggers", "status"],
  "trigger.fired": ["triggers", "status"],
  "trigger.coalesced": ["triggers", "status"],
  "tiers.updated": ["tiers", "router", "config", "status"],
  "router.updated": ["tiers", "router", "config", "status"],
  "config.updated": ["tiers", "router", "config", "status"],
};

const STREAM_EVENTS = new Set(["ready", "assistant.delta", "tool.started", "tool.completed", "session.activity", "assistant.message", "session.completed", "session.error"]);
const EVENT_NAMES = new Set([...Object.keys(EVENT_QUERY_KEYS), ...STREAM_EVENTS]);
type StreamHandler = (type: string, payload: Record<string, unknown>) => void;
const subscribers = new Set<StreamHandler>();

export function subscribeToStream(handler: StreamHandler) {
  subscribers.add(handler);
  return () => { subscribers.delete(handler); };
}
const INVALIDATE_DEBOUNCE_MS = 180;

/** Subscribes to Hub SSE `/api/v1/events` and coalesces scoped query invalidations. */
export function useHubEvents(): void {
  const qc = useQueryClient();
  useEffect(() => {
    const es = new EventSource("/api/v1/events");
    const timers = new Map<string, number>();

    const scheduleKey = (key: string) => {
      if (timers.has(key)) return;
      const tid = window.setTimeout(() => {
        timers.delete(key);
        void qc.invalidateQueries({ queryKey: [key] });
      }, INVALIDATE_DEBOUNCE_MS);
      timers.set(key, tid);
    };

    const listeners: Array<[string, (event: Event) => void]> = [];
    for (const name of EVENT_NAMES) {
      const keys = EVENT_QUERY_KEYS[name];
      const handler = (event: Event) => {
        for (const k of keys ?? []) scheduleKey(k);
        if (keys?.some(k => ["missions", "threads", "approvals", "triggers"].includes(k))) scheduleKey("progress");
        if (!STREAM_EVENTS.has(name) || !subscribers.size) return;
        let payload;
        try { payload = JSON.parse((event as MessageEvent<string>).data); }
        catch { return; }
        if (payload && typeof payload === "object") {
          for (const fn of subscribers) fn(name, payload);
        }
      };
      es.addEventListener(name, handler);
      listeners.push([name, handler]);
    }
    return () => {
      for (const [name, handler] of listeners) {
        es.removeEventListener(name, handler);
      }
      for (const tid of timers.values()) {
        window.clearTimeout(tid);
      }
      timers.clear();
      es.close();
    };
  }, [qc]);
}
