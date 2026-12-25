import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { api, type ToolRunSummary } from "@/api/client";
import { placeLooseRuns, withDecisions } from "@/components/chat/chatUtils";
import { useChatStream } from "@/components/chat/useChatStream";

/** 正在跑的那一轮，和对话页看到的是同一份：已经写出来的、正在写的、用到哪一步。first 是那一轮开头的那句话。 */
export function useLiveTurn(thread: string, first: string) {
  const qc = useQueryClient();
  const query = useQuery({ queryKey: ["thread", thread, ""], queryFn: ({ signal }) => api.threadDetail(thread, "", signal) });
  const detail = query.data;
  const { liveDraft, liveTools, activity } = useChatStream(thread, detail, query.dataUpdatedAt);

  const { wrote, tail } = useMemo(() => {
    const msgs = detail?.messages ?? [];
    const runs = new Map((detail?.tool_runs ?? []).map((r) => [r.id, r]));
    for (const [id, live] of Object.entries(liveTools)) if (!runs.get(id)?.message_id) runs.set(id, live);
    const all = withDecisions([...runs.values()], detail?.approvals ?? []);
    const at = msgs.findIndex((m) => m.ID === first);
    return {
      wrote: at < 0 ? [] : msgs.slice(at + 1).filter((m) => m.SenderType === "assistant").map((message) => ({ message, steps: all.filter((r) => r.message_id === message.ID) })),
      tail: placeLooseRuns(all.filter((r) => !r.message_id), msgs, detail?.older_messages).tail as ToolRunSummary[],
    };
  }, [detail, liveTools, first]);

  // 答完以后换成时间线上的一行，全文和过程这里都有了，不用再等一次。
  useEffect(() => {
    const last = wrote.at(-1);
    if (last) qc.setQueryData(["timelineRow", last.message.ID], { id: last.message.ID, text: last.message.Content, session_id: last.message.SessionID, tool_runs: wrote.flatMap((w) => w.steps) }, { updatedAt: 1 });
  }, [wrote, qc]);

  const status = detail?.session?.Status;
  const where = detail?.where;
  const held = where && where.state !== "running" ? where.text : "";
  const asked = (detail?.approvals ?? []).filter((a) => a.Status === "pending").length;
  return {
    detail, wrote, tail, liveDraft, activity, held, asked,
    /** 还没读到的时候，时间线说它在跑，就是在跑。 */
    atWork: !detail || status === "running" || detail.thread.Status === "running" || detail.thread.Status === "starting" || detail.thread.Status === "queued" || !!held || status === "waiting_approval",
    since: detail?.messages?.filter((m) => m.SenderType === "user").at(-1)?.CreatedAt,
  };
}
