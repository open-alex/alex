import { t } from "@lingui/core/macro";
import { Bell } from "lucide-react";
import { useEffect } from "react";
import { api, type MessageInfo } from "@/api/client";
import { Card } from "@/components/affect/card-clean";
import { formatDayTime } from "@/components/models/modelUtils";
import { MarkdownMessage } from "./MarkdownMessage";

/** 到点的提醒和定时的结果。没有人在这一刻问，是 Alex 自己来说的。 */
export function AlexNews({ message }: { message: MessageInfo }) {
  const behind = new Date(message.CreatedAt).getTimezoneOffset() * 6e4; // 按本人这里的钟点写
  const at = formatDayTime(new Date(Date.parse(message.CreatedAt) - behind).toISOString(), Date.now() - behind);
  return (
    <Card className="p-3" data-alex-news>
      <div className="flex items-start gap-2.5">
        <Bell className="mt-[3px] size-4 shrink-0 text-[var(--ink-2)]" strokeWidth={1.75} aria-hidden />
        <div className="min-w-0 flex-1">
          <div className="mb-0.5 text-[11.5px] tabular-nums text-[var(--ink-3)]">{t`定时 · ${at}`}</div>
          <MarkdownMessage content={message.Content} />
        </div>
      </div>
    </Card>
  );
}

/** 本人看着这条对话，就不再算未读。at 是读到它的时刻，看着的时候又来一条也要再说一次。 */
export function useSeen(id: string | undefined, unread: boolean, at: number) {
  useEffect(() => {
    if (!id || !unread) return;
    const tell = () => {
      if (document.visibilityState === "visible") void api.seenThread(id).catch(() => {});
    };
    tell();
    document.addEventListener("visibilitychange", tell);
    return () => document.removeEventListener("visibilitychange", tell);
  }, [id, unread, at]);
}
