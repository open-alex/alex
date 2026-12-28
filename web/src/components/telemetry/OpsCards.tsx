import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { Database } from "lucide-react";
import { api } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Patrol } from "./Patrol";

export function OpsCards() {
  const lsQ = useQuery({ queryKey: ["litestreamStatus"], queryFn: api.litestreamStatus, refetchInterval: 30000 });

  const ls = lsQ.data;

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
      <Patrol />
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
