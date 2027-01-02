import { t } from "@lingui/core/macro";
import { useEffect, useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { api, ToolRunSummary } from "@/api/client";
import { subscribeToStream } from "@/api/useEvents";
import { useLive, type LiveNow, type LiveTail } from "@/lib/liveTail";

type Detail = Awaited<ReturnType<typeof api.threadDetail>>;
type Paragraph = { id: string; at?: string; revision: number; text: string; input?: string };
type Stream = {
  session?: string;
  paragraph?: Paragraph;
  tools: Record<string, ToolRunSummary>;
  /** Unknown until something is heard on the stream. What was read says it until then. */
  note?: string;
  /** What kind of note that is, and when something last came. Asking the model again is nothing that came. */
  kind?: string;
  heard?: number;
};
/**
 * `kept` was on the page when its turn ended, or when the connection was lost.
 * It stays until the conversation has been read again, which is where the answer is.
 */
type View = { thread?: string; now: Stream; kept?: { stream: Stream; at: number } };

const empty = (): Stream => ({ tools: {} });
const silent = empty();

/**
 * What the places on this page that show a conversation heard of it last. A turn can change its place on the page
 * while it is written: the new place goes on from here, and not from what was read of it some time ago.
 */
const shown = new Map<string, { view: View; by: object }>();
const goOn = (thread?: string): View => (thread && shown.get(thread)?.view) || { thread, now: silent };

/** Each place that shows a conversation has its own, and keeps it when it turns to another one. */
function streamView(thread?: string) {
  let view = goOn(thread);
  const listeners = new Set<() => void>();
  return {
    get: () => view,
    set: (next: View) => {
      view = next;
      for (const changed of listeners) changed();
    },
    subscribe: (changed: () => void) => (listeners.add(changed), () => void listeners.delete(changed)),
  };
}

function snapshot(detail?: Detail): Paragraph {
  return {
    id: detail?.live_draft_id ?? "",
    at: detail?.live_draft_at,
    revision: detail?.live_draft_revision ?? 0,
    text: detail?.live_draft ?? "",
    input: detail?.live_draft_id ? detail.messages?.filter((m) => m.SenderType === "user" && m.SenderID !== "handoff").at(-1)?.ID : undefined,
  };
}

/** 事件只说这一步新的那部分。开头那次没听到的，读到的里有，照样写着。 */
const over = (live: ToolRunSummary, known?: ToolRunSummary): ToolRunSummary => ({
  ...known,
  ...live,
  input_preview: live.input_preview || known?.input_preview,
  target: live.target || known?.target,
  output_preview: live.output_preview || known?.output_preview,
  more: live.output_preview ? undefined : known?.more,
  pictures: live.pictures ?? known?.pictures,
  started_at: known?.started_at || live.started_at,
  progress_before: live.progress_before || known?.progress_before,
});

const newer = (live: Paragraph | undefined, saved: Paragraph) =>
  !live || (saved.id === live.id && saved.revision > live.revision) ? saved : live;

// HTTP can already contain the answer, a queued question and part of its
// reply while SSE still shows the previous answer. A session can answer both
// questions with the same words. Match only inside the original turn.
function savedReply(live: Stream, detail: Detail | undefined, saved: Paragraph) {
  const part = live.paragraph;
  if (!part?.id || part.id === saved.id) return false;
  const messages = detail?.messages ?? [];
  const number = part.id.replace(/^part_/, "msg_");
  if (messages.some((m) => m.ID === number)) return true; // cut short
  const matches = (m: (typeof messages)[number]) => {
    if (m.SenderType !== "assistant" || (live.session && m.SessionID !== live.session)) return false;
    const text = part.text.trim();
    return !!text && (m.Content.startsWith(text) || text.endsWith(m.Content));
  };
  if (part.input) {
    const at = messages.findIndex((m) => m.ID === part.input);
    if (at < 0) return false; // this stream is ahead of the page
    // A question asked while this answer was being written stands between it and
    // its own question, so go by the record of which question a reply answers.
    let later = false;
    for (const m of messages.slice(at + 1)) {
      const of = detail?.reply_inputs?.[m.ID];
      if ((of ? of === part.input : !later) && matches(m)) return true;
      later ||= m.SenderType === "user";
    }
    return false;
  }
  // A connection restored after the Hub restarted can lack the opening words.
  const last = messages.filter((m) => m.SenderType !== "system").at(-1);
  return !saved.id && !!live.session && !!last && matches(last);
}

// The Shell owns the one EventSource. Stream deltas bypass the normal query
// debounce. A snapshot is only needed on entry, reconnect or a missed chunk.
export function useChatStream(thread: string | undefined, detail: Detail | undefined, readAt: number) {
  const qc = useQueryClient();
  const latest = useRef({ detail, readAt });
  latest.current = { detail, readAt };
  const [view] = useState(() => streamView(thread));
  useEffect(() => {
    const before = goOn(thread), by = {};
    let stream: Stream = { ...before.now };
    let kept = before.kept;
    const put = (next: View) => {
      if (thread) shown.set(thread, { view: next, by });
      view.set(next);
    };
    put({ thread, now: stream, kept });
    if (!thread) return;
    let frame = 0;
    let recovery: { reason: "gap" | "saved"; again: boolean } | undefined;
    let closed = false;
    const show = () => {
      cancelAnimationFrame(frame);
      frame = 0;
      put({ thread, now: { ...stream }, kept });
    };
    const paint = () => {
      frame ||= requestAnimationFrame(show);
    };
    const refreshDetail = async () => {
      const queryKey = ["thread", thread];
      // The first GET can still be computing a worktree diff from a snapshot
      // taken before the reply. Invalidation alone reuses that pending GET
      // when the query has no cached data.
      await qc.cancelQueries({
        queryKey,
        type: "active",
        fetchStatus: "fetching",
        predicate: (q) => q.state.data === undefined,
      });
      if (!closed) return qc.invalidateQueries({ queryKey });
    };
    // More gaps need at most one follow-up. A saved reply can supersede
    // the missing-fragment GET, but its own end event joins the same read.
    const recover = (reason: "gap" | "saved" = "gap") => {
      if (recovery && reason === "gap") {
        recovery.again = true;
        return;
      }
      if (recovery?.reason === "saved") return;
      const pending = { reason, again: false };
      recovery = pending;
      void refreshDetail().finally(() => {
        if (recovery !== pending) return; // the cancelled GET settled late
        recovery = undefined;
        if (pending.again && !closed) recover();
      });
    };
    /** What comes next is another piece. The one on the page stays until it can be read. */
    const letGo = (refresh = true) => {
      const { detail, readAt } = latest.current;
      const paragraph = newer(stream.paragraph, snapshot(detail));
      kept = { stream: kept && kept.at >= readAt ? kept.stream : { ...stream, paragraph }, at: Date.now() };
      stream = empty();
      show();
      if (refresh) void refreshDetail();
    };
    const unsubscribe = subscribeToStream((type, p) => {
      // The first snapshot may have been read before this SSE subscription.
      if (type === "ready") return letGo();
      if (p.thread_id !== thread || (type === "session.reconciled" && p.status === "resuming")) return;
      const session = String(p.session_id ?? "");
      // A saved reply can be followed by more work in the same turn.
      const savedOrEnded =
        type === "assistant.message" ||
        type === "session.completed" ||
        type === "session.error" ||
        type === "session.reconciled";
      if (savedOrEnded) {
        // A new executor can finish before its session appears in the
        // detail query. Match the stream we actually painted first.
        const active = stream.session ?? latest.current.detail?.session?.ID;
        if (session && active && session !== active) return;
        // With cached detail, useHubEvents coalesces the whole burst. Without
        // it, invalidation joins the pre-reply GET instead of replacing it.
        letGo(false);
        if (latest.current.detail === undefined) recover("saved");
        return;
      }
      if (session) {
        if (stream.session && stream.session !== session) letGo();
        stream.session = session;
        let kind = type === "session.activity" ? String(p.activity_kind ?? "") : "";
        // No more tries to tell of: the model is heard, though it may only think for now.
        if (kind === "retry" && !p.text) kind = "thinking";
        if (kind !== "retry") stream.heard = Date.now();
        stream.kind = kind;
      }
      if (type === "assistant.delta") {
        const id = String(p.draft_id ?? "");
        const revision = Number(p.revision);
        if (!id || !revision) {
          recover();
          return;
        }
        const saved = snapshot(latest.current.detail);
        let prior = newer(stream.paragraph, saved);
        if (prior.id !== id) {
          if (stream.paragraph?.text) letGo();
          stream.session = session;
          prior = saved.id === id ? saved : { id, text: "", revision: 0 };
        }
        if (revision <= prior.revision) return;
        if (revision !== prior.revision + 1) {
          recover();
          return;
        }
        stream.paragraph = {
          id,
          revision,
          at: prior.at,
          text: prior.text + String(p.text ?? ""),
          input: String(p.input_message_id ?? "") || prior.input || (saved.id === id ? saved.input : undefined),
        };
        stream.note = "";
      } else if (type === "tool.started" || type === "tool.completed") {
        const run = p.tool_run as ToolRunSummary | undefined;
        if (!run?.id) return;
        const prev =
          stream.tools[run.id] ??
          latest.current.detail?.tool_runs?.find((t) => t.id === run.id);
        const merged: ToolRunSummary = {
          ...over(run, prev),
          display_name:
            typeof p.display_name === "string"
              ? p.display_name
              : prev?.display_name,
          is_internal:
            typeof p.is_internal === "boolean"
              ? p.is_internal
              : prev?.is_internal,
        };
        if (run.progress_before)
          stream.paragraph = { id: "", revision: 0, text: "" };
        stream.tools = { ...stream.tools, [run.id]: merged };
        const thinks = type === "tool.started" && run.kind === "thinking";
        stream.note = thinks ? t`思考中` : "";
        if (thinks) stream.kind = "thinking";
      } else if (type === "session.activity") {
        const kind = String(p.activity_kind ?? "");
        if (kind === "thinking") {
          stream.note = t`思考中`;
        } else if (kind === "command" || kind === "file") {
          const id = String(p.activity_id ?? "");
          const prev =
            stream.tools[id] ??
            latest.current.detail?.tool_runs?.find((t) => t.id === id);
          if (!prev || prev.message_id) return;
          const output = (
            (prev.output_preview ?? "") + String(p.text ?? "")
          ).slice(-8000);
          stream.tools = {
            ...stream.tools,
            [id]: { ...prev, output_preview: output },
          };
        } else {
          stream.note = String(p.text ?? "")
            .replace(/\s+/g, " ")
            .trim()
            .slice(0, 80);
        }
      }
      paint();
    });
    return () => {
      closed = true;
      unsubscribe();
      if (frame) show();
      // Whoever shows it next starts in the same turn of the page. Nobody did: what comes meanwhile is not heard.
      queueMicrotask(() => shown.get(thread)?.by === by && shown.delete(thread));
    };
  }, [thread, qc, view]);

  const tail = useMemo((): LiveTail => {
    let at: View | undefined, now: LiveNow;
    return {
      subscribe: view.subscribe,
      now: () => {
        if (at !== view.get()) now = heard((at = view.get()), thread, detail, readAt);
        return now;
      },
    };
  }, [view, thread, detail, readAt]);
  const tools = useLive(tail, (now) => now.tools), read = detail?.tool_runs;
  const liveTools = useMemo(() => Object.fromEntries(Object.entries(tools).map(([id, live]) => [id, over(live, read?.find((r) => r.id === id))])), [tools, read]);
  return { liveTools, stream: tail };
}

/** What was heard, as far as what was read does not already say it. */
function heard(view: View, thread: string | undefined, detail: Detail | undefined, readAt: number): LiveNow {
  const kept = view.kept && view.kept.at >= readAt ? view.kept.stream : undefined;
  const saved = snapshot(detail);
  const active = view.thread === thread ? (kept && !savedReply(kept, detail, saved) ? kept : view.now) : silent;
  const p = newer(savedReply(active, detail, saved) ? undefined : active.paragraph, saved);
  // Before anything came on this page, what the Hub knows of the turn.
  const known = detail?.where?.last;
  return {
    tools: active.tools,
    draftId: p.id,
    draftAt: p.id === saved.id ? saved.at ?? p.at : p.at,
    liveDraft: p.text,
    activity: {
      kind: (active.session ? active.kind : known?.kind) ?? "",
      note: active.note ?? known?.text ?? detail?.asking_again ?? "",
      heard: Math.max(active.heard ?? 0, known ? Date.parse(known.at) : 0),
    },
  };
}
