import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, type MissionDetail } from "@/api/client";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";

type Instruction = NonNullable<MissionDetail["mailbox"]>[number];

// MissionReply from the store is a bounded preview. A cut GFM table is still
// valid Markdown. Only the message the receipt belongs to can be exported.
export function MissionReply({ item, text, expanded = false }: {
  item?: Instruction;
  text: string;
  expanded?: boolean;
}) {
  if (!text.endsWith("\n...[clipped]")) return <MarkdownMessage evidence content={text}
    tableSource={item?.result_incomplete ? "incomplete" : undefined} />;
  return <WholeReply key={item?.reply_message_id} item={item} expanded={expanded} />;
}

function WholeReply({ item, expanded }: { item?: Instruction; expanded: boolean }) {
  const [requested, request] = useState(expanded);
  const thread = item?.thread_id, id = item?.reply_message_id;
  const query = useQuery({
    queryKey: ["mission-reply", thread, id, item?.session_id, item?.result_incomplete],
    enabled: !!(requested && thread && id),
    queryFn: async ({ signal }) => {
      const answer = await api.threadDetail(thread!, id!, signal);
      const message = answer.messages?.find(m => m.ID === id && m.ThreadID === thread &&
        m.SessionID === item?.session_id && m.SenderType === "assistant");
      if (!message || message.Truncated || message.Recalled || message.Unfinished) return null;
      return message.Content;
    },
    gcTime: 0,
    retry: false,
  });
  if (!id || !thread || query.data === null) return <p role="status">{t`原回复不完整，无法展示或导出完整表格。`}</p>;
  if (!requested) return <button type="button" className="text-[13px] underline" onClick={() => request(true)}>{t`读取完整回复`}</button>;
  if (query.isError) return <p role="alert">{query.error.message} <button type="button" className="underline" onClick={() => void query.refetch()}>{t`重试`}</button></p>;
  if (query.data === undefined) return <p role="status">{t`加载中…`}</p>;
  return <MarkdownMessage evidence content={query.data} />;
}
