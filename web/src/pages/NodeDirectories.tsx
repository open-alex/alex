import { t } from "@lingui/core/macro";
import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { api, type NodeInfo } from "@/api/client";
import { HubError } from "@/api/webAccess";
import { Button } from "@/components/affect/button-clean";
import { Issue } from "@/components/MissionActions";

/** 设备没放开任何目录，而本人可以放开。 */
const closed = (e: unknown) => e instanceof HubError && e.status === 422;

/** 设备页上：网页能浏览、选择这台设备的哪些目录。 */
export function NodeDirectories({ node }: { node: NodeInfo }) {
  const online = node.Status === "online";
  const [asking, ask] = useState(false);
  const now = useQuery({
    queryKey: ["openDirectories", node.ID],
    queryFn: ({ signal }) => api.browseProject(node.ID, "", "", false, 0, signal).catch((e) => {
      if (closed(e)) return { roots: [] as string[], may_open: true };
      throw e;
    }),
    enabled: online,
    retry: false,
  });
  const change = useMutation({
    mutationFn: (open: boolean) => api.openDirectories(node.ID, "", open).catch((e) => {
      // 收回以后一个目录都不剩，也是收回了。
      if (open || !closed(e)) throw e;
    }),
    onSuccess: () => {
      ask(false);
      return now.refetch();
    },
  });
  const all = !!now.data?.roots.includes("/");
  return (
    <section aria-label={t`可选目录`} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 py-2.5 text-[12.5px]">
      <div className="min-w-0 flex-1">
        <div className="font-medium">{t`网页上可以选哪些目录`}</div>
        <div className="mt-0.5 break-all text-[11.5px] text-[var(--ink-3)]">
          {!online ? t`设备离线，连上后再看` : now.isLoading ? t`正在读取…` : all ? t`全部目录` : now.data?.roots.join(t`、`) || t`还没有放开目录`}
        </div>
        {asking && <p className="mt-1.5">{t`放开后，你可以在网页上浏览、选择 ${node.Name} 上的任何目录，随时能收回。对话能改哪里的文件，仍由它自己的权限决定。`}</p>}
        <Issue error={now.error || change.error} />
      </div>
      {online && now.data?.may_open && (asking ? (
        <div className="flex gap-2">
          <Button size="sm" variant="secondary" disabled={change.isPending} onClick={() => ask(false)}>{t`先不放开`}</Button>
          <Button size="sm" loading={change.isPending} onClick={() => change.mutate(true)}>{t`确认放开`}</Button>
        </div>
      ) : (
        <Button size="sm" variant="secondary" loading={change.isPending} onClick={() => (all ? change.mutate(false) : ask(true))}>{all ? t`收回` : t`放开全部目录`}</Button>
      ))}
    </section>
  );
}
