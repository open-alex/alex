import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type CopyInfo } from "@/api/client";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { agreesTo, awaitsReturn, looksFirst, onlyCommits } from "./chatUtils";

/** 运行中由目录入口标明副本。需要处理的改动和之前目录的副本保留操作入口。 */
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
  const { data: diff, error, isFetching } = useQuery({ queryKey, queryFn: () => api.worktreeDiff(copy.session_id), retry: false });
  const putBack = useMutation({
    mutationFn: () => api.worktreeMerge(copy.session_id, false, agreesTo(diff)),
    onSettled: () => Promise.all([["thread"], ["threads"], queryKey].map((queryKey) => qc.invalidateQueries({ queryKey }))),
  });
  const clash = diff?.clash ?? [];
  const files = diff?.clipped ? diff.goes! + clash.length : diff?.files.length ?? 0; // 太多时只列得出一部分
  const pending = awaitsReturn(diff);
  const nothing = diff && !pending;
  const saved = nothing && diff.saved_branch;
  if (diff && !diff.isolated) return null;
  if (diff?.read_only && !pending && !saved) return null;

  const unseen = !!error && !diff;
  // 只有服务端确认已排队，才说会自动放回。冲突和错误仍然需要在原处说明。
  const attention = diff?.read_only || clash.length > 0 || unseen || putBack.isError;
  const waiting = copy.waits && !attention && !saved ? t`另一条对话结束后自动放回` : "";
  if (now && waiting) return <p data-copy-notice="now" role="status" className="hm-note">{waiting}</p>;
  if (now && !attention && !saved && (busy || !pending)) return null;

  const commits = onlyCommits(diff) && diff!.ahead_count;
  const title = saved ? t`改动已提交到分支 ${saved}`
    : waiting ? waiting
    : commits ? t`文件都在你的目录里了，副本里还有 ${commits} 个提交`
    : now ? t`改在一份副本里，还没放回你的目录`
    : nothing ? t`之前用的那份副本还在，没有要放回去的改动` : t`之前改在另一份副本里，还没放回你的目录`;
  const some = clash.slice(0, 2);
  return (
    <div data-copy-notice={now ? "now" : "before"} className="companion-panel-card hm-card is-line">
      <Icon name="branch" className="hm-warn" />
      <div className="companion-orow-copy">
        <b role="status">{title}</b>
        <span className="hm-sub">
          {!(now && busy) && pending && files > 0 && <>{t`${files} 个文件`} · </>}
          {!now && <>{t`设备 ${copy.node_name}`} · </>}
          {t`你的目录`}{" "}<span className="hm-path">{diff?.repo_root || copy.cwd}</span>
        </span>
        {some.map((name) => <span key={name} className="hm-sub hm-warn">{diff?.why?.[name] ? t`${name} 放不回去：${diff.why[name]}` : t`${name} 放不回去`}</span>)}
        {clash.length > some.length && <span className="hm-sub hm-warn">{t`一共有 ${clash.length} 个文件放不回去`}</span>}
        {diff?.read_only && <span className="hm-sub hm-warn">{diff.undo_note}</span>}
        {unseen && <span className="hm-sub hm-warn">{t`现在看不到改动：${error.message}`}</span>}
        {putBack.isError && <span role="alert" className="hm-sub hm-bad">{t`没有放回去：${putBack.error.message}`}</span>}
      </div>
      {diff && (
        <span className="hm-acts">
          <button type="button" className="btn sm ghost" onClick={() => onLook(null)}>{t`看改动`}</button>
          {!diff.read_only && (pending
            ? <button type="button" className="btn sm primary" disabled={busy || putBack.isPending} title={busy ? t`等它做完再放回去` : undefined} onClick={() => (looksFirst(diff) ? onLook("merge") : putBack.mutate())}>{putBack.isPending && <Spin />}{t`放回去`}</button>
            : <button type="button" className="btn sm" disabled={busy || isFetching} onClick={() => onLook("clean")}>{t`丢掉副本`}</button>)}
        </span>
      )}
    </div>
  );
}
