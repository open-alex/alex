import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Database, Sparkles } from "lucide-react";
import { api } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { waitTime } from "@/lib/workStatus";

export function OpsCards() {
  const qc = useQueryClient();
  const found = useQuery({ queryKey: ["rsiProposals"], queryFn: api.rsiProposals }).data ?? [];
  const lsQ = useQuery({ queryKey: ["litestreamStatus"], queryFn: api.litestreamStatus, refetchInterval: 30000 });

  const patrol = useMutation({
    mutationFn: api.runRSIPatrol,
    onSuccess: (found) => qc.setQueryData(["rsiProposals"], found),
  });
  const ls = lsQ.data;

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
      <Card>
        <CardHeader
          title={t`自检`}
          description={t`看一遍缓存、执行器、花费和最近的失败，不调用模型。`}
          action={
            <Button
              variant="secondary"
              size="sm"
              icon={<Sparkles className="size-3.5" strokeWidth={1.75} />}
              loading={patrol.isPending}
              onClick={() => patrol.mutate()}
            >{t`立即巡检`}</Button>
          }
        />
        <CardContent>
          {patrol.isError ? (
            <div role="alert" className="text-[12.5px] text-[var(--danger-fg)]">{t`巡检失败：${patrol.error.message}`}</div>
          ) : found.length === 0 ? (
            <div role="status" className="py-3 text-[12.5px] text-[var(--ink-3)]">
              {patrol.isSuccess ? t`没有发现要处理的。` : t`点「立即巡检」看一遍，结果列在这里。`}
            </div>
          ) : (
            <ul className="m-0 list-none divide-y divide-[var(--hairline)] p-0">
              {found.map((x) => (
                <li key={x.kind + x.title} data-finding={x.kind} className="py-2.5 [overflow-wrap:anywhere] first:pt-0 last:pb-0">
                  <div className="flex flex-wrap items-baseline justify-between gap-x-3 text-[12.5px]">
                    <b className="font-medium text-[var(--ink)]">{x.title}</b>
                    <time dateTime={x.created_at} className="text-[11.5px] text-[var(--ink-3)]">{waitTime(x.created_at)}</time>
                  </div>
                  {x.evidence && <div className="mt-1 text-[11.5px] text-[var(--ink-3)]">{x.evidence}</div>}
                  <div className="mt-1 text-[12px] text-[var(--ink-2)]">{x.recommendation}</div>
                </li>
              ))}
            </ul>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader
          title={t`持续备份`}
          description={t`把主数据库一直同步到另一个位置。能重建的检索索引不备份。`}
          action={
            ls ? (
              <Badge
                size="sm"
                tone={ls.status === "configured" ? "success" : ls.binary_available ? "info" : "neutral"}
                dot
              >
                {ls.status === "configured" ? t`已配置` : ls.binary_available ? t`可用` : t`未安装`}
              </Badge>
            ) : undefined
          }
        />
        <CardContent>
          {lsQ.isError && !ls ? (
            <div role="alert">{t`备份状态加载失败。`}<Button size="sm" onClick={() => void lsQ.refetch()}>{t`重试`}</Button></div>
          ) : !ls ? (
            <div className="py-3 text-[12.5px] text-[var(--ink-3)]">{t`正在查看备份状态…`}</div>
          ) : (
            <div className="flex flex-col gap-2 text-[12px] text-[var(--ink-2)]">
              <div className="flex items-start gap-2">
                <Database className="mt-0.5 size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                <span>{ls.message || t`可选：装上 litestream 并填好备份位置就能一直同步。`}</span>
              </div>
              {ls.db_path && (
                <details>
                  <summary className="cursor-pointer">{t`高级：备份哪些文件`}</summary>
                  <div className="mt-1.5 rounded-lg border border-[var(--border)] bg-[var(--surface)] px-2.5 py-2 font-mono text-[11px]">
                    <div className="truncate text-[var(--ink-2)]" title={ls.db_path}>{t`包含：${ls.db_path}`}</div>
                    {(ls.excluded_paths ?? []).map((p) => (
                      <div key={p} className="mt-0.5 truncate text-[var(--ink-3)]" title={p}>{t`排除：${p}`}</div>
                    ))}
                  </div>
                </details>
              )}
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
