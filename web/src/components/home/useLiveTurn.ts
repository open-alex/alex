import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { api, type ToolRunSummary } from "@/api/client";
import { placeLooseRuns, withDecisions } from "@/components/chat/chatUtils";
import { useChatStream } from "@/components/chat/useChatStream";

/** 正在跑的那一轮，和对话页看到的是同一份：已经写出来的、正在写的、用到哪一步。first 是那一轮开头的那句话。 */
export function useLiveTurn(thread: string, first: string) {
  const query = useQuery({ queryKey: ["thread", thread, ""], enabled: !!thread, queryFn: ({ signal }) => api.threadDetail(thread, "", signal) });
  const detail = query.data;
  const { liveDraft, draftId, draftAt, liveTools, activity } = useChatStream(thread, detail, query.dataUpdatedAt);

  const { wrote, tail } = useMemo(() => {
    const msgs = detail?.messages ?? [];
    const runs = new Map((detail?.tool_runs ?? []).map((r) => [r.id, r]));
    for (const [id, live] of Object.entries(liveTools)) if (!runs.get(id)?.message_id) runs.set(id, live);
    const all = withDecisions([...runs.values()], detail?.approvals ?? []);
    const at = msgs.findIndex((m) => m.ID === first);
    const said = at < 0 ? [] : msgs.slice(at + 1).filter((m) => m.SenderType === "assistant" && (!detail?.reply_inputs?.[m.ID] || detail.reply_inputs[m.ID] === first));
    // 他途中补的话不隔开过程：补话之前用的那几步还是这一轮正在做的。
    const loose = placeLooseRuns(all.filter((r) => !r.message_id), at < 0 ? msgs : [...msgs.slice(0, at + 1), ...said], detail?.older_messages);
    return {
      wrote: said.map((message) => ({ message, steps: all.filter((r) => r.message_id === message.ID).concat(loose.before.get(message.ID) ?? []) })),
      tail: loose.tail as ToolRunSummary[],
    };
  }, [detail, liveTools, first]);

  const status = detail?.session?.Status;
  const where = detail?.where;
  const held = where && where.state !== "running" ? where.text : "";
  const pending = (detail?.approvals ?? []).filter((a) => a.Status === "pending");
  return {
    detail, readAt: query.dataUpdatedAt, wrote, tail, liveDraft, draftId, draftAt, activity, held, pending,
    /** 还没读到的时候，时间线说它在跑，就是在跑。 */
    atWork: !detail || status === "running" || detail.thread.Status === "running" || detail.thread.Status === "starting" || detail.thread.Status === "queued" || !!held || status === "waiting_approval",
    since: detail?.messages?.find((m) => m.ID === first)?.CreatedAt,
  };
}
