import {
  activeStates,
  executionSummary,
  idleReason,
  needsDecision,
  systemMatter,
  unfinished,
  running,
} from "./workStatus";
import { useRef, useEffect } from "react";
import { api } from "../api/client";
import { toast } from "sonner";
import {
  decisionTitle,
  decisionKind,
  streamStatus,
  nextWakeupText,
  outcomeText,
  matterStatus,
} from "./decisions";
import type { GateDTO, MatterDTO, FrontDeskStreamItemDTO as Stream } from "../api/client";
export type Destination = {
  thread: string;
  heading: string;
  description: string;
  archived: boolean;
  label: string;
};
export function gateDestination(
  g: GateDTO,
  main: string,
  streams: Stream[],
  matters: MatterDTO[],
): Destination | null {
  const matter = g.matter_id ? matters.find((m) => m.id === g.matter_id) : undefined;
  const id = matter?.thread_id || g.thread_id;
  const s = streams.find((s) => s.id === id || (g.matter_id && s.matter_id === g.matter_id));
  if (!s && !matter && id !== main) return null;
  const thread = s?.id || id;
  if (!thread) return null;
  return {
    thread,
    heading: matter?.title || s?.title || "总台",
    description: decisionTitle(g),
    archived: s?.state === "archived" || s?.group === "archived",
    label: decisionKind(g),
  };
}

function isDeferredGate(g: GateDTO, now: number): boolean {
  return Boolean(g.deferred_until && Date.parse(g.deferred_until) > now);
}

// Keep one destination per conversation, but account for every distinct decision.
export function decisionGroups(gates: GateDTO[], main: string, streams: Stream[], matters: MatterDTO[]) {
  const groups = new Map<string, { dest: Destination; labels: Set<string>; count: number }>();
  const seen = new Set<string>();
  const now = Date.now();
  for (const gate of gates) {
    if (
      gate.state !== "open" ||
      seen.has(gate.id) ||
      (gate.expires_at && Date.parse(gate.expires_at) <= now) ||
      isDeferredGate(gate, now)
    )
      continue;
    const dest = gateDestination(gate, main, streams, matters);
    if (!dest) continue;
    seen.add(gate.id);
    const group = groups.get(dest.thread) ?? { dest, count: 0, labels: new Set<string>() };
    group.count++;
    group.labels.add(dest.label);
    groups.set(dest.thread, group);
  }
  for (const { dest, count, labels } of groups.values()) {
    if (count < 2) continue;
    dest.description = Array.from(labels).join(" · ");
    dest.label = count + " 项待决定";
  }
  return groups;
}

// Only announce newly observed requests after the active space has loaded.
// Re-fetches and reconnects can deliver the same event repeatedly.
export function useDecisionNotices(
  space: string,
  main: string,
  streams: Stream[],
  matters: MatterDTO[],
  gates: GateDTO[],
  open: (id: string) => void,
) {
  const previous = useRef<
    | {
        space: string;
        ids: Set<string>;
        review: Set<string>;
        blocked: Set<string>;
      }
    | undefined
  >(undefined);
  useEffect(() => {
    if (!main || !space) {
      previous.current = undefined;
      return;
    }
    const now = Date.now();
    const ids = new Set(gates.filter((g) => !isDeferredGate(g, now)).map((g) => g.id));
    const last = previous.current;
    const review = new Set(streams.filter((s) => streamStatus(s) === "待验收").map((s) => s.id));
    const blocked = new Set(streams.filter((s) => streamStatus(s) === "未派发").map((s) => s.id));
    previous.current = { space, ids, review, blocked };
    if (last?.space !== space) return;
    for (const id of last.blocked) if (!blocked.has(id)) toast.dismiss("queued-" + id);
    for (const s of streams) {
      if (!blocked.has(s.id) || last.blocked.has(s.id)) continue;
      toast.warning("补充消息未派发 · " + s.title, {
        id: "queued-" + s.id,
        description: "消息仍在队列中，请核对执行条件。",
        action: { label: "查看会话", onClick: () => open(s.id) },
      });
    }
    for (const id of last.ids) if (!ids.has(id)) toast.dismiss("gate-" + id);
    for (const id of last.review) if (!review.has(id)) toast.dismiss("review-" + id);
    const deliveries = streams.filter((s) => review.has(s.id) && !last.review.has(s.id));
    if (deliveries.length === 1) {
      const target = deliveries[0];
      toast.info("等待验收 · " + target.title, {
        id: "review-" + target.id,
        description: "请核对最后一轮结论和交付物。",
        action: { label: "核对交付", onClick: () => open(target.id) },
      });
    } else if (deliveries.length > 1)
      toast.info("有 " + deliveries.length + " 件交付待验收", {
        id: "reviews-" + space,
        action: { label: "查看总台", onClick: () => open(main) },
      });
    const fresh = gates
      .filter((g) => !last.ids.has(g.id))
      .flatMap((g) => {
        const dest = gateDestination(
          g,
          main,
          streams,
          matters.filter((m) => m.space_id === space),
        );
        return dest && !dest.archived ? [{ dest, g }] : [];
      });
    if (!fresh.length) return;
    if (fresh.length > 1) {
      toast.info("有 " + fresh.length + " 项新决定待处理", {
        id: "pending-" + space,
        action: { label: "查看总台", onClick: () => open(main) },
      });
      return;
    }
    const { g, dest } = fresh[0];
    toast.info(dest.label + " · " + dest.heading, {
      id: "gate-" + g.id,
      description: dest.description,
      action: { label: "查看", onClick: () => open(dest.thread) },
    });
  }, [space, main, streams, matters, gates, open]);
}

export function useMatterPresence(visibleMatter?: string) {
  useEffect(() => {
    if (!visibleMatter) return;
    const heartbeat = () => {
      if (document.visibilityState === "visible" && document.hasFocus()) {
        void api.sendPresenceHeartbeat(visibleMatter).catch(() => {
          /* let the presence lease expire when unable to report */
        });
      }
    };
    heartbeat();
    const timer = window.setInterval(heartbeat, 45000);
    window.addEventListener("focus", heartbeat);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", heartbeat);
    };
  }, [visibleMatter]);
}

// All counters describe conversations except 未结束, which counts individual matters.
// A running conversation can also need a decision. Never add the counters together.
export function deskWork(streams: Stream[], matters: MatterDTO[], gates: GateDTO[], main: string) {
  const groups = decisionGroups(gates, main, streams, matters);
  const archived: Destination[] = [];
  let archivedDecisions = 0;
  const pending = new Map<string, Destination>();
  const executing = new Map<string, Destination>();
  const waiting = new Map<string, Destination>();
  const open = new Map<string, Destination>();
  for (const { dest, count } of groups.values()) {
    if (dest.archived) {
      archived.push(dest);
      archivedDecisions += count;
    } else pending.set(dest.thread, dest);
  }
  const linked = new Map(streams.map((s) => [s.id, s]));
  const tasks = new Map(matters.map((m) => [m.id, m]));
  for (const m of tasks.values()) {
    if (!m.thread_id || systemMatter(m)) continue;
    const s = linked.get(m.thread_id);
    const states = activeStates(m);
    const label = executionSummary(states) || (m.state === "active" ? "无执行" : matterStatus(m));
    const description =
      idleReason(m) ||
      (label === "待验收"
        ? outcomeText(m) || "查看最新结果后决定是否验收"
        : (s && nextWakeupText(s)) || "");
    const dest = { thread: m.thread_id, heading: m.title, description, label, archived: false };
    if (unfinished(m)) open.set(m.id, dest);
    if (states.includes("running")) executing.set(dest.thread, dest);
    if (needsDecision(m) && !groups.has(dest.thread)) pending.set(dest.thread, dest);
    if (m.state === "waiting_external") waiting.set(dest.thread, dest);
  }
  for (const s of linked.values()) {
    const m = tasks.get(s.matter_id || "");
    if (m && systemMatter(m) && !s.open_gate_count && !activeStates(s).includes("awaiting_approval"))
      continue;
    const label = streamStatus(s);
    const dest = {
      thread: s.id,
      heading: s.title,
      description: (m && idleReason(m)) || nextWakeupText(s) || s.status_line || label,
      label,
      archived: false,
    };
    if (running(s) && !executing.has(s.id)) executing.set(s.id, dest);
    if (!m && s.matter_state === "waiting_external") waiting.set(s.id, dest);
    if (
      !groups.has(s.id) &&
      !pending.has(s.id) &&
      (s.open_gate_count ||
        s.group === "needs_you" ||
        ["待验收", "待决定", "待核对", "无新进展"].includes(label))
    )
      pending.set(s.id, dest);
  }
  const buckets = {
    等我处理: [...pending.values()],
    执行中: [...executing.values()],
    未结束: [...open.values()],
    等待外部: [...waiting.values()],
  };
  return { buckets, archived, archivedDecisions, needs: pending.size + archived.length };
}
