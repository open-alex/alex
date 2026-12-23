import { t } from "@lingui/core/macro";
import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { api, ToolRunSummary } from "@/api/client";
import { subscribeToStream } from "@/api/useEvents";

type Detail = Awaited<ReturnType<typeof api.threadDetail>>;
type Paragraph = { id: string; revision: number; text: string };
type Stream = {
  thread: string;
  session?: string;
  paragraph?: Paragraph;
  tools: Record<string, ToolRunSummary>;
  note: string;
};

function empty(thread = ""): Stream {
  return { thread, tools: {}, note: "" };
}

function snapshot(detail?: Detail): Paragraph {
  return {
    id: detail?.live_draft_id ?? "",
    revision: detail?.live_draft_revision ?? 0,
    text: detail?.live_draft ?? "",
  };
}

// The Shell owns the one EventSource. Stream deltas bypass the normal query
// debounce. A snapshot is only needed on entry, reconnect or a missed chunk.
export function useChatStream(thread: string | undefined, detail?: Detail) {
  const qc = useQueryClient();
  const latest = useRef(detail);
  latest.current = detail;
  const [view, setView] = useState<Stream>(empty);
  useEffect(() => {
    let stream = empty(thread);
    setView(stream);
    if (!thread) return;
    let frame = 0;
    let recovering = false;
    let closed = false;
    const paint = () => {
      if (frame) return;
      frame = requestAnimationFrame(() => {
        frame = 0;
        setView({ ...stream });
      });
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
    function recover() {
      if (recovering) return;
      recovering = true;
      void refreshDetail().finally(() => {
        recovering = false;
        if (closed) return;
        const current = snapshot(latest.current);
        if (
          !stream.paragraph ||
          current.id !== stream.paragraph.id ||
          current.revision >= stream.paragraph.revision
        ) {
          stream.paragraph = undefined;
          paint();
        }
      });
    }
    const unsubscribe = subscribeToStream((type, p) => {
      if (type === "ready") {
        // The first snapshot may have been read before this SSE subscription.
        stream = empty(thread);
        paint();
        recover();
        return;
      }
      if (p.thread_id !== thread) return;
      const session = String(p.session_id ?? "");
      const terminal =
        type === "assistant.message" ||
        type === "session.completed" ||
        type === "session.error";
      if (terminal) {
        // A new executor can finish before its session appears in the
        // detail query. Match the stream we actually painted first.
        const active = stream.session ?? latest.current?.session?.ID;
        if (session && active && session !== active) return;
        stream = empty(thread);
        cancelAnimationFrame(frame);
        frame = 0;
        setView(stream);
        void refreshDetail();
        return;
      }
      if (session) {
        if (stream.session && stream.session !== session)
          stream = empty(thread);
        stream.session = session;
      }
      if (type === "assistant.delta") {
        const id = String(p.draft_id ?? "");
        const revision = Number(p.revision);
        if (!id || !revision) {
          recover();
          return;
        }
        const saved = snapshot(latest.current);
        let prior = stream.paragraph ?? saved;
        if (prior.id !== id)
          prior = saved.id === id ? saved : { id, text: "", revision: 0 };
        if (revision <= prior.revision) return;
        if (revision !== prior.revision + 1) {
          recover();
          return;
        }
        stream.paragraph = {
          id,
          revision,
          text: prior.text + String(p.text ?? ""),
        };
        stream.note = "";
      } else if (type === "tool.started" || type === "tool.completed") {
        const run = p.tool_run as ToolRunSummary | undefined;
        if (!run?.id) return;
        const prev =
          stream.tools[run.id] ??
          latest.current?.tool_runs?.find((t) => t.id === run.id);
        const merged: ToolRunSummary = {
          ...prev,
          ...run,
          input_preview: run.input_preview || prev?.input_preview,
          target: run.target || prev?.target,
          output_preview: run.output_preview || prev?.output_preview,
          started_at: prev?.started_at || run.started_at,
          progress_before: run.progress_before || prev?.progress_before,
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
        stream.note =
          type === "tool.started" && run.kind === "thinking" ? t`思考中` : "";
      } else if (type === "session.activity") {
        const kind = String(p.activity_kind ?? "");
        if (kind === "thinking") {
          stream.note = t`思考中`;
        } else if (kind === "command" || kind === "file") {
          const id = String(p.activity_id ?? "");
          const prev =
            stream.tools[id] ??
            latest.current?.tool_runs?.find((t) => t.id === id);
          if (!prev || prev.message_id) return;
          const output = (
            (prev.output_preview ?? "") + String(p.text ?? "")
          ).slice(-8000);
          stream.tools = {
            ...stream.tools,
            [id]: { ...prev, output_preview: output, output },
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
      cancelAnimationFrame(frame);
    };
  }, [thread, qc]);

  const active = view.thread === thread ? view : empty();
  const saved = snapshot(detail);
  const p = active.paragraph;
  // HTTP and SSE are independent. The durable reply may be on screen before
  // the terminal event arrives, especially when switching executors.
  const last = detail?.messages?.at(-1);
  const committed =
    !saved.id &&
    active.session &&
    last?.SenderType === "assistant" &&
    last.SessionID === active.session &&
    p?.text &&
    last.Content.startsWith(p.text);
  const liveDraft =
    committed || !p || (saved.id === p.id && saved.revision > p.revision)
      ? saved.text
      : p.text;
  return { liveDraft, liveTools: active.tools, activityNote: active.note };
}
