import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { FolderSync } from "lucide-react";
import { api, type SessionInfo, type WorktreeDiffResponse } from "@/api/client";
import { Button } from "@/components/affect/button-clean";

/** 这条对话改在一份副本里。你的目录里现在还没有这些改动，所以一直说着，旁边就能放回去。放回去以后的结果写在对话里。 */
export function CopyNotice({ session, diff, busy, onLook }: {
  session: SessionInfo;
  diff?: WorktreeDiffResponse;
  busy: boolean;
  /** 打开代码改动；要先看清楚再做的，连确认一起打开。 */
  onLook: (confirm: "merge" | "clean" | null) => void;
}) {
  const qc = useQueryClient();
  const putBack = useMutation({
    mutationFn: () => api.worktreeMerge(session.ID, false, diff?.ignored_key),
    onSettled: () => Promise.all([["thread"], ["threads"], ["worktree-diff", session.ID]].map((queryKey) => qc.invalidateQueries({ queryKey }))),
  });
  const inCopy = diff ? !!diff.isolated : !!session.WorktreePath;
  if (!inCopy) return null;

  const files = diff?.files.length ?? 0;
  const clash = diff?.clash ?? [];
  const pending = files > 0 || (diff?.ahead_count ?? 0) > 0;
  const title = diff && !pending
    ? t`这条对话在一份副本里做，现在没有要放回去的改动`
    : t`改在一份副本里，还没放回你的目录`;
  return (
    <div data-copy-notice className="flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-lg border border-[var(--border)] bg-[var(--card)] px-3 py-2 text-[12px] text-[var(--ink-2)]">
      <div className="flex min-w-0 flex-1 basis-[240px] items-start gap-2">
        <FolderSync className="mt-[2px] size-3.5 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
        <div className="min-w-0 [overflow-wrap:anywhere]">
          <div role="status" className="font-medium text-[var(--ink)]">{title}</div>
          <div className="text-[11.5px] text-[var(--ink-3)]">
            {pending && files > 0 && <>{t`${files} 个文件`} · </>}
            {t`你的目录`}{" "}<span className="font-mono">{diff?.repo_root || session.CWD}</span>
          </div>
          {clash.length > 0 && (
            <div className="text-[11.5px] text-[var(--attention-fg)]">{t`你的目录里也改过同一处，这些放不回去：${clash.slice(0, 3).join(t`、`)}${clash.length > 3 ? t` 等 ${clash.length} 个文件` : ""}。可以在这条对话里让它把两边合起来。`}</div>
          )}
          {putBack.isError && <div role="alert" className="text-[11.5px] text-[var(--danger-fg)]">{t`没有放回去：${putBack.error.message}`}</div>}
        </div>
      </div>
      {diff && (
        <div className="ml-auto flex shrink-0 items-center gap-1.5">
          <Button variant="ghost" size="sm" onClick={() => onLook(null)}>{t`看改动`}</Button>
          {pending ? (
            <Button
              variant="primary"
              size="sm"
              disabled={busy || putBack.isPending}
              title={busy ? t`等它做完再放回去` : undefined}
              onClick={() => (clash.length > 0 || diff.ignored?.length ? onLook("merge") : putBack.mutate())}
            >{t`放回去`}</Button>
          ) : (
            <Button variant="secondary" size="sm" disabled={busy} onClick={() => onLook("clean")}>{t`丢掉副本`}</Button>
          )}
        </div>
      )}
    </div>
  );
}
