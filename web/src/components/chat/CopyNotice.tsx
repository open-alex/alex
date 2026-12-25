import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { FolderSync } from "lucide-react";
import { useEffect, useRef } from "react";
import { api, type CopyInfo } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { agreesTo, awaitsReturn, onlyCommits } from "./chatUtils";

/** 这条对话改在一份副本里。你的目录里现在还没有这些改动，所以一直说着，旁边就能放回去。放回去以后的结果写在对话里。没有改动就不写。换过目录或设备，之前那份没放回的也一直列着。 */
export function CopyNotice({ copy, now, busy, onLook }: {
  copy: CopyInfo;
  /** 对话现在就在这一份里做。 */
  now: boolean;
  busy: boolean;
  /** 打开代码改动；要先看清楚再做的，连确认一起打开。 */
  onLook: (confirm: "merge" | "clean" | null) => void;
}) {
  const qc = useQueryClient();
  const queryKey = ["worktree-diff", copy.session_id];
  const { data: diff, dataUpdatedAt, error, isFetching } = useQuery({ queryKey, queryFn: () => api.worktreeDiff(copy.session_id), retry: false });
  const putBack = useMutation({
    mutationFn: () => api.worktreeMerge(copy.session_id, false, agreesTo(diff)),
    onSettled: () => Promise.all([["thread"], ["threads"], queryKey].map((queryKey) => qc.invalidateQueries({ queryKey }))),
  });
  const clash = diff?.clash ?? [];
  const files = diff?.clipped ? diff.goes! + clash.length : diff?.files.length ?? 0; // 太多时只列得出一部分
  const pending = awaitsReturn(diff);
  const nothing = diff && !pending;
  const working = now && busy; // 做到一半，之前看到的改动已经不准了
  const worked = useRef(0);
  useEffect(() => {
    if (working) worked.current = Date.now();
  });
  if (diff && !diff.isolated) return null;
  // 只问了问题的，副本里没有什么要放的，不占一条。刚做完还没数出来的先留着，免得没了又回来。
  const unseen = !!error && !diff;
  const counting = worked.current > 0 && dataUpdatedAt <= worked.current;
  if (now && !working && !copy.waits && !pending && !unseen && !counting) return null;

  const commits = onlyCommits(diff) && diff!.ahead_count;
  const title = working ? t`正在一份副本里做，做完再放回你的目录` : copy.waits ? t`等你目录里的另一条对话做完，就自动放回去` : commits ? t`文件都在你的目录里了，副本里还有 ${commits} 个提交` : now
    ? pending || unseen ? t`改在一份副本里，还没放回你的目录` : t`这条对话在一份副本里做`
    : nothing ? t`之前用的那份副本还在，没有要放回去的改动` : t`之前改在另一份副本里，还没放回你的目录`;
  // 会少掉文件、换成这条对话处理好的版本、有放不了的、副本留不留得下、只剩提交，都先看过再放。
  const look = !!commits || clash.length > 0 || !!diff?.less?.length || !!diff?.merged?.length || !!diff?.ignored?.length;
  const some = clash.slice(0, 2);
  return (
    <div data-copy-notice={now ? "now" : "before"} className="flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-lg border border-[var(--border)] bg-[var(--card)] px-3 py-2 text-[12px] text-[var(--ink-2)]">
      <div className="flex min-w-0 flex-1 basis-[240px] items-start gap-2">
        <FolderSync className="mt-[2px] size-3.5 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
        <div className="min-w-0 [overflow-wrap:anywhere]">
          <div role="status" className="font-medium text-[var(--ink)]">{title}</div>
          <div className="text-[11.5px] text-[var(--ink-3)]">
            {!working && pending && files > 0 && <>{t`${files} 个文件`} · </>}
            {!now && <>{t`设备 ${copy.node_name}`} · </>}
            {t`你的目录`}{" "}<span className="font-mono">{diff?.repo_root || copy.cwd}</span>
          </div>
          {some.map((name) => (
            <div key={name} className="text-[11.5px] text-[var(--attention-fg)]">{diff?.why?.[name] ? t`${name} 放不回去：${diff.why[name]}` : t`${name} 放不回去`}</div>
          ))}
          {clash.length > some.length && <div className="text-[11.5px] text-[var(--attention-fg)]">{t`一共有 ${clash.length} 个文件放不回去`}</div>}
          {unseen && <div className="text-[11.5px] text-[var(--attention-fg)]">{t`现在看不到改动：${error.message}`}</div>}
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
              onClick={() => (look ? onLook("merge") : putBack.mutate())}
            >{t`放回去`}</Button>
          ) : (
            <Button variant="secondary" size="sm" disabled={busy || isFetching} onClick={() => onLook("clean")}>{t`丢掉副本`}</Button>
          )}
        </div>
      )}
    </div>
  );
}
