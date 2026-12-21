import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Database, Sparkles } from "lucide-react";
import { useState } from "react";
import { api } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";

export function OpsCards() {
  const qc = useQueryClient();
  const [patrolMsg, setPatrolMsg] = useState<string | null>(null);

  const rsiQ = useQuery({ queryKey: ["rsiProposals"], queryFn: api.rsiProposals, refetchInterval: 30000 });
  const lsQ = useQuery({ queryKey: ["litestreamStatus"], queryFn: api.litestreamStatus, refetchInterval: 30000 });

  const patrolMut = useMutation({
    mutationFn: api.runRSIPatrol,
    onSuccess: (res) => {
      const n = res.created?.length ?? 0;
      setPatrolMsg(n > 0 ? `新生成 ${n} 条待审批提案` : "巡检完成，无新增异常");
      void qc.invalidateQueries({ queryKey: ["rsiProposals"] });
      window.setTimeout(() => setPatrolMsg(null), 2600);
    },
    onError: (e: Error) => setPatrolMsg(`巡检失败：${e.message}`),
  });

  const resolveMut = useMutation({
    mutationFn: ({ id, approved }: { id: string; approved: boolean }) =>
      api.resolveRSIProposal(id, approved),
    onError: (e: Error) => setPatrolMsg("审批失败，" + e.message),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["rsiProposals"] });
      void qc.invalidateQueries({ queryKey: ["approvals"] });
    },
  });

  const proposals = rsiQ.data ?? [];
  const pendingCount = proposals.filter((p) => p.status === "pending").length;
  const ls = lsQ.data;

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
      <Card>
        <CardHeader
          title="RSI 巡检提案"
          description="每 24 小时自动巡检，不调用模型。提案需人工审批。"
          action={
            <div className="flex items-center gap-2">
              <Badge size="sm" tone={pendingCount > 0 ? "warning" : "neutral"}>待审 {pendingCount}</Badge>
              <Button
                variant="secondary"
                size="sm"
                icon={<Sparkles className="size-3.5" strokeWidth={1.75} />}
                loading={patrolMut.isPending}
                onClick={() => patrolMut.mutate()}
              >
                立即巡检
              </Button>
            </div>
          }
        />
        <CardContent>
          {patrolMsg && (
            <div className="mb-2.5 rounded-lg bg-[var(--sunken)] px-2.5 py-1.5 text-[12px] text-[var(--ink-2)]">
              {patrolMsg}
            </div>
          )}
          {proposals.length === 0 ? (
            <div className="py-3 text-[12.5px] text-[var(--ink-3)]">
              当前无巡检提案。点击「立即巡检」扫描前缀复用、熔断与预算状态。
            </div>
          ) : (
            <div className="divide-y divide-[var(--hairline)]">
              {proposals.map((p) => (
                <div key={p.id} className="flex flex-wrap items-start justify-between gap-2 py-2.5 first:pt-0 last:pb-0">
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5 text-[12.5px]">
                      <span className="font-medium text-[var(--ink)]">{p.title}</span>
                      <Badge
                        size="sm"
                        tone={p.status === "pending" ? "warning" : p.status === "approved" ? "success" : "neutral"}
                      >
                        {p.status === "pending" ? "待审批" : p.status === "approved" ? "已批准" : p.status === "expired" ? "已过期" : "已拒绝"}
                      </Badge>
                    </div>
                    {p.evidence && <div className="mt-1 break-words text-[11.5px] text-[var(--ink-3)]">{p.evidence}</div>}
                    {p.recommendation && (
                      <div className="mt-1 break-words text-[12px] text-[var(--ink-2)]">{p.recommendation}</div>
                    )}
                  </div>
                  {p.status === "pending" && (
                    <div className="flex shrink-0 items-center gap-1.5">
                      <Button
                        variant="secondary"
                        size="sm"
                        disabled={resolveMut.isPending}
                        onClick={() => resolveMut.mutate({ id: p.id, approved: false })}
                      >
                        拒绝
                      </Button>
                      <Button
                        variant="primary"
                        size="sm"
                        disabled={resolveMut.isPending}
                        onClick={() => resolveMut.mutate({ id: p.id, approved: true })}
                      >
                        批准
                      </Button>
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader
          title="Litestream 增量备份"
          description="仅复制主数据库 alex.db，已排除可重建索引 cache/sag2.db"
          action={
            ls ? (
              <Badge
                size="sm"
                tone={ls.status === "configured" ? "success" : ls.binary_available ? "info" : "neutral"}
                dot
              >
                {ls.status === "configured" ? "已配置" : ls.binary_available ? "可用" : "未安装"}
              </Badge>
            ) : undefined
          }
        />
        <CardContent>
          {lsQ.isError && !ls ? (
            <div role="alert">备份状态加载失败。<Button size="sm" onClick={() => void lsQ.refetch()}>重试</Button></div>
          ) : !ls ? (
            <div className="py-3 text-[12.5px] text-[var(--ink-3)]">正在探测备份组件状态…</div>
          ) : (
            <div className="flex flex-col gap-2 text-[12px] text-[var(--ink-2)]">
              <div className="flex items-start gap-2">
                <Database className="mt-0.5 size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                <span>{ls.message || "可选组件：安装 litestream 并配置复制目标即可启用连续 WAL 备份。"}</span>
              </div>
              {ls.db_path && (
                <div className="rounded-lg border border-[var(--border)] bg-[var(--surface)] px-2.5 py-2 font-mono text-[11px]">
                  <div className="truncate text-[var(--ink-2)]" title={ls.db_path}>包含：{ls.db_path}</div>
                  {(ls.excluded_paths ?? []).map((p) => (
                    <div key={p} className="mt-0.5 truncate text-[var(--ink-3)]" title={p}>排除：{p}</div>
                  ))}
                </div>
              )}
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
