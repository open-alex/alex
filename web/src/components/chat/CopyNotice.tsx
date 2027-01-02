import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { api, type CopyInfo } from "@/api/client";
import { awaitsReturn, copyStatus, onlyCommits } from "./chatUtils";
import { Button } from "@/components/kit/button";
import { Stack, Text } from "@/components/kit/layout";
import { Panel } from "@/components/kit/parts";

/** 没读到的自己隔一阵再读，多半是设备那会儿忙。 */
const AGAIN = 30_000;
/** 运行中由目录入口标明副本。需要处理的改动和之前目录的副本保留操作入口。 */
export function CopyNotice({ copy, now, busy, onLook }: {
  copy: CopyInfo;
  /** 对话现在就在这一份里做。 */
  now: boolean;
  busy: boolean;
  /** 打开代码改动；要先看清楚再做的，连确认一起打开。 */
  onLook: (confirm: "merge" | "clean" | null) => void;
}) {
  const queryKey = ["worktree-diff", copy.session_id];
  const { data: diff, error, isFetching, refetch } = useQuery({ queryKey, queryFn: () => api.worktreeDiff(copy.session_id), retry: false, refetchInterval: (q) => q.state.status === "error" && AGAIN });
  const clash = diff?.clash ?? [];
  const files = diff?.clipped ? diff.goes! + clash.length : diff?.files.length ?? 0; // 太多时只列得出一部分
  const pending = awaitsReturn(diff);
  const nothing = diff && !pending;
  const saved = nothing && diff.saved_branch;
  if (diff && !diff.isolated) return null;
  if (diff?.read_only && !pending && !saved) return null;

  const unseen = !!error;
  // 只有服务端确认已排队，才说会自动放回。冲突和错误仍然需要在原处说明。
  const attention = diff?.read_only || clash.length > 0 || unseen;
  const waiting = copy.waits && !attention && !saved ? t`另一条对话结束后自动应用到原目录` : "";
  if (!diff && !unseen && !waiting) return null;
  if (now && waiting) return <Text data-copy-notice="now" role="status" size="xs" tone="soft" block>{waiting}</Text>;
  // 正做到一半，还没到提交的时候，放不回去也不用他管：原目录随时会被别的改动推着走，做完再看。
  if (now && busy && !saved && !diff?.read_only) return null;
  if (now && !attention && !saved && !pending) return null;

  const commits = onlyCommits(diff) && diff!.ahead_count;
  const title = unseen ? t`暂时无法核对副本`
    : saved ? t`改动已提交到分支 ${saved}`
    : waiting ? waiting
    : commits ? t`文件都在你的目录里了，副本里还有 ${commits} 个提交`
    : nothing ? t`之前用的副本没有文件差异` : copyStatus(diff);
  const some = clash.slice(0, 2);
  return (
    <Stack className="kit pb-2">
      <Panel tone={attention ? "warn" : "calm"} hooks={{ "data-copy-notice": now ? "now" : "before" }} title={<span role="status">{title}</span>}
        note={<>{pending && files > 0 && <>{t`${files} 个文件`} · </>}{!now && <>{t`设备 ${copy.node_name}`} · </>}{t`原目录`} <span className="font-mono text-[.92em]">{diff?.repo_root || copy.cwd}</span></>}
        foot={(diff || unseen) && <>
          {unseen && <Button loading={isFetching} onClick={() => void refetch()}>{t`再读一次`}</Button>}
          {diff && <Button variant={unseen ? "secondary" : "primary"} onClick={() => onLook(null)}>{t`查看差异`}</Button>}
          {diff && !diff.read_only && !waiting && !unseen && (pending && !commits
            ? <Button disabled={busy || isFetching} onClick={() => onLook("merge")}>{t`应用到原目录`}</Button>
            : <Button disabled={busy || isFetching} onClick={() => onLook("clean")}>{t`丢掉副本`}</Button>)}
        </>}>
        {attention && <Stack className="gap-1 wrap-anywhere">
          {some.map((name) => <Text key={name} size="xs" tone="warn" block>{diff?.why?.[name] ? t`${name} 无法应用 · ${diff.why[name]}` : t`${name} 无法应用`}</Text>)}
          {clash.length > some.length && <Text size="xs" tone="warn" block>{t`一共有 ${clash.length} 个文件无法应用`}</Text>}
          {diff?.read_only && <Text size="xs" tone="warn" block>{diff.undo_note}</Text>}
          {unseen && <Text size="xs" tone="warn" block>{error.message}</Text>}
        </Stack>}
      </Panel>
    </Stack>
  );
}
