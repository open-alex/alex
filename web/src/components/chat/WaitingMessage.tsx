import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { api, type WaitingWords } from "@/api/client";
import { MessageAttachments } from "@/components/chat/MediaAttachments";

/** 一句话旁边能做的事，比如重发、删除、放回输入框。 */
export function WordsButton({ children, disabled, onClick }: { children: ReactNode; disabled?: boolean; onClick: () => void }) {
  return (
    <button type="button" disabled={disabled} onClick={onClick}
      className="rounded px-1 py-0.5 underline-offset-2 hover:text-[var(--ink)] hover:underline disabled:opacity-60 pointer-coarse:py-2">{children}</button>
  );
}

/** 还没交给执行器的一句话：正在等，或者没有送到。交出去以后就是一条普通消息。 */
export function WaitingMessage({ words, onDropped, children }: { words: WaitingWords; onDropped: () => void; children: ReactNode }) {
  const qc = useQueryClient();
  const change = useMutation({
    mutationFn: (act: (id: string) => Promise<unknown>) => act(words.id),
    onSettled: () => Promise.all(["thread", "timeline"].map((key) => qc.invalidateQueries({ queryKey: [key] }))), // 被拒就是页面上的已经过时
  });
  return (
    <div data-waiting={words.status} className="flex w-full flex-col items-end gap-2">
      <MessageAttachments attachments={words.attachments} align="end" />
      {children}
      <div className="flex max-w-[82%] flex-wrap items-center justify-end gap-x-1.5 text-right text-[11.5px] text-[var(--ink-3)] max-md:max-w-[92%]">
        <span role="status" className={words.status === "unsent" ? "text-[var(--danger-fg)]" : undefined}>{words.note}</span>
        {words.status === "unsent" && (
          <WordsButton disabled={change.isPending} onClick={() => change.mutate(api.resendWords)}>{t`重发`}</WordsButton>
        )}
        {words.status !== "sending" && (
          <WordsButton disabled={change.isPending} onClick={() => change.mutate((id) => api.dropWords(id).then(onDropped))}>{t`删除`}</WordsButton>
        )}
      </div>
      {change.isError && <p role="alert" className="m-0 text-[12px] text-[var(--danger-fg)]">{change.error.message}</p>}
    </div>
  );
}
