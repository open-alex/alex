import { useQueryClient, useMutation, useQuery } from "@tanstack/react-query";
import { History } from "lucide-react";
import { api, type KnowledgeEntry } from "@/api/client";
import { Switch } from "@/components/affect/switch-clean";
import { Button } from "@/components/affect/button-clean";

const key = ["knowledgePatrol"];
const stamp = (value: string) => new Date(value).toLocaleString();

export function KnowledgePatrol({
  entries,
  onConflict,
}: {
  entries: KnowledgeEntry[];
  onConflict: (title: string) => void;
}) {
  const client = useQueryClient();
  const state = useQuery({
    queryKey: key,
    queryFn: api.knowledgePatrol,
    gcTime: 0,
    retry: false,
  });
  const action = useMutation({
    mutationFn: (enabled: boolean | null) => api.runKnowledgePatrol(enabled),
    onSuccess: (result) => {
      client.setQueryData(key, result);
      void client.invalidateQueries({ queryKey: ["knowledge"] });
    },
  });
  const data = state.data;
  const conflicts = (data?.conflicts ?? []).filter(
    (title) =>
      new Set(
        entries
          .filter(
            (e) =>
              e.status === "active" &&
              e.title.trim().toLowerCase() === title &&
              e.kind === "memory" &&
              e.editable,
          )
          .map((e) => e.content),
      ).size > 1,
  );
  const proposals = entries.filter(
    (d) =>
      data?.suggestions?.includes(d.id) && d.status === "active" && d.editable,
  );

  const reports = data?.reports ?? [];
  const last = reports[0];
  return (
    <details className="mb-4 min-w-0 rounded-xl border border-[var(--hairline)] p-4 text-[13px]">
      <summary className="cursor-pointer">
        <History className="mx-1 inline size-4" />
        <strong>维护记录</strong>
        <span className="ml-2 text-[12px] text-[var(--ink-3)]">
          {state.isError || data?.last_error
            ? "检查未完成"
            : last
              ? conflicts.length
                ? conflicts.length + " 组待核实"
                : "已检查 " + last.checked + " 条"
              : "等待首次检查"}
        </span>
      </summary>
      {state.isError && (
        <Button variant="secondary" onClick={() => void state.refetch()}>
          重新加载
        </Button>
      )}
      {data && (
        <div className="mt-4 grid min-w-0 gap-4 md:grid-cols-2">
          <div className="min-w-0">
            <p>
              每天检查知识变化，每周复核冲突，每月在临时库重建并比较索引。仅使用本机规则，不调用模型。
            </p>
            <Switch
              label="归档新完成事项"
              checked={!data.since.startsWith("0001-")}
              disabled={action.isPending}
              onChange={(e) => action.mutate(e.target.checked)}
              description="仅保存开启后完成的本人事项目标与修订原因，默认私密。关闭后保留已有归档。"
            />
            <div className="mt-4 flex flex-wrap items-center gap-3">
              <Button
                size="sm"
                variant="secondary"
                disabled={action.isPending}
                onClick={() => action.mutate(null)}
              >
                立即巡检
              </Button>
              <span>模型用量 0 token</span>
            </div>
            {data.last_error && <p role="alert">{data.last_error}</p>}
            {action.isError && <p role="alert">{action.error.message}</p>}
            {data.missing_sources > 0 && (
              <p>有 {data.missing_sources} 条记录缺少来源。</p>
            )}
            {proposals.length > 0 && (
              <div>
                <p>画像候选 · 仅供本人核对，不自动改写档案</p>
                {proposals.map((d) => (
                  <Button
                    key={d.id}
                    size="sm"
                    variant="secondary"
                    onClick={() => onConflict(d.title)}
                  >
                    查看「{d.title}」
                  </Button>
                ))}
              </div>
            )}
            {conflicts.length > 0 && (
              <div className="mt-4">
                <p>
                  下列同名记忆内容不同，已暂停自动引用。请核对后纠正或忘记旧记录，再次巡检。
                </p>
                {conflicts.map((name) => (
                  <Button
                    key={name}
                    variant="secondary"
                    size="sm"
                    onClick={() => onConflict(name)}
                  >
                    核对「{name}」
                  </Button>
                ))}
              </div>
            )}
          </div>
          <div className="max-h-64 overflow-auto">
            {reports.length === 0 && <p>暂无巡检记录。</p>}
            {reports.map((r) => (
              <div
                key={r.at}
                className="border-b border-[var(--hairline)] py-2"
              >
                <strong>{stamp(r.at)}</strong> ·{" "}
                {r.monthly
                  ? "重建核对通过"
                  : r.weekly
                    ? "每周复查"
                    : "增量检查"}
                <p className="my-1 text-[12px] text-[var(--ink-3)]">
                  检查 {r.checked} 条 · 变化 {r.changes} 条 · 新归档{" "}
                  {r.archived} 条 · 冲突 {r.conflicts} 组
                </p>
              </div>
            ))}
          </div>
        </div>
      )}
    </details>
  );
}
