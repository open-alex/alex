import { useQueryClient, useMutation, useQuery } from "@tanstack/react-query";
import { History } from "lucide-react";
import { api, type KnowledgeEntry, type PreferenceAction } from "@/api/client";
import { Switch } from "@/components/affect/switch-clean";
import { Button } from "@/components/affect/button-clean";

const key = ["knowledgePatrol"];
const stamp = (value: string) => new Date(value).toLocaleString();

export function KnowledgePatrol({
  entries,
  onRewrite,
  onConflict,
}: {
  entries: KnowledgeEntry[];
  onRewrite: (entry: KnowledgeEntry) => void;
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
  const review = useMutation({
    mutationFn: api.reviewPreference,
    onSuccess: (result) => {
      client.setQueryData(key, result);
    },
  });
  const budget = useMutation({
    mutationFn: api.setPreferenceBudget,
    onSuccess: (result) => {
      client.setQueryData(key, result);
    },
  });
  const busy = action.isPending || review.isPending || budget.isPending;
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
              每天检查知识变化，每周复核冲突，每月在临时库重建并比较索引。默认仅使用本机规则。
            </p>
            <Switch
              label="归档新完成事项"
              checked={!data.since.startsWith("0001-")}
              disabled={busy}
              onChange={(e) => action.mutate(e.target.checked)}
              description="仅保存开启后完成的本人事项目标与修订原因，默认私密。关闭后保留已有归档。"
            />
            <div className="mt-4 flex flex-wrap items-center gap-3">
              <Button
                size="sm"
                variant="secondary"
                disabled={busy}
                onClick={() => action.mutate(null)}
              >
                立即巡检
              </Button>
              <span>模型用量 {data.meter.input + data.meter.output} token</span>
            </div>
            <details className="mt-3 min-w-0 space-y-2">
              <summary className="cursor-pointer">
                偏好识别预算 ·{" "}
                {data.meter.limit
                  ? "每日 " + data.meter.limit + " 次"
                  : "已关闭"}
              </summary>
              <p>
                开启后，将本人录入、未分类的短记忆（含历史记录）逐条交给本机小模型判断是否为长期偏好。仅生成候选，不写入档案。全局预算暂停、达到次数上限或调用失败时，继续执行本地规则。
              </p>
              {data.classifier ? (
                <p className="break-all">
                  本机模型 · {data.classifier.model} ·{" "}
                  {data.classifier.endpoint}
                </p>
              ) : (
                <p>
                  请先在路由设置中指定本机回环地址的 OpenAI
                  兼容模型，需支持免密调用并返回用量。
                </p>
              )}
              <p>
                {data.meter.day || "尚未巡检"} · 按 UTC 日结算 · 已用{" "}
                {data.meter.used} 次 · 待处理 {data.meter.pending} 条
              </p>
              <p>
                输入 {data.meter.input}，其中未缓存{" "}
                {data.meter.input - data.meter.cached}，输出 {data.meter.output}{" "}
                token。费用由模型提供方计量。
              </p>
              <div className="flex flex-wrap gap-2">
                {data.classifier &&
                  [1, 3, 5].map((n) => (
                    <Button
                      key={n}
                      size="sm"
                      variant="secondary"
                      disabled={
                        busy ||
                        (data.meter.limit === n &&
                          data.meter.pin === data.classifier?.pin)
                      }
                      onClick={() =>
                        budget.mutate({
                          daily_calls: n,
                          pin: data.classifier!.pin,
                        })
                      }
                    >
                      授权每天 {n} 次
                    </Button>
                  ))}
                {!!data.meter.limit && (
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={busy}
                    onClick={() => budget.mutate({ daily_calls: 0, pin: "" })}
                  >
                    停止模型维护
                  </Button>
                )}
              </div>
              {budget.error && <p role="alert">{budget.error.message}</p>}
            </details>
            {data.meter.issue && <p role="alert">{data.meter.issue}</p>}
            {data.last_error && <p role="alert">{data.last_error}</p>}
            {action.isError && <p role="alert">{action.error.message}</p>}
            {data.missing_sources > 0 && (
              <p>有 {data.missing_sources} 条记录缺少来源。</p>
            )}
            {review.isError && <p role="alert">{review.error.message}</p>}
            {proposals.length > 0 && (
              <section aria-label="画像候选" className="mt-4 space-y-3">
                <strong>画像候选</strong>
                <p className="text-[var(--ink-3)]">
                  确认后按个人档案的共用范围引用。手填档案优先，改写后请重新巡检并确认。驳回只取消候选，原文仍可检索。
                </p>
                {proposals.map((d) => {
                  const saved = data.reviews?.[d.id];
                  const decision =
                    saved?.revision === d.revision ? saved : undefined;
                  const accepted = decision?.action === "accept";
                  const later = decision?.action === "later";
                  const rejected = decision?.action === "dismiss";
                  const next = decision?.next;
                  const due = !!next && Date.parse(next) <= Date.now();
                  const update = (action: PreferenceAction) =>
                    review.mutate({
                      id: d.id,
                      revision: d.revision,
                      expected: data.review_version,
                      action,
                    });
                  return (
                    <article
                      key={d.id}
                      className="min-w-0 space-y-2 border-t border-[var(--hairline)] pt-2"
                    >
                      <button
                        className="cursor-pointer break-all font-medium underline underline-offset-4"
                        onClick={() => onConflict(d.title)}
                      >
                        {d.title} · 查看来源
                      </button>
                      <p className="max-h-32 overflow-auto whitespace-pre-wrap break-all">
                        {d.content}
                      </p>
                      <p className="text-[12px] text-[var(--ink-3)]">
                        {accepted && next
                          ? due
                            ? "已到复核日期，请核对当前偏好"
                            : "已确认，下次复核 " + stamp(next)
                          : later && next && !due
                            ? "已延后至 " + stamp(next)
                            : rejected
                              ? "已驳回，原记忆保留"
                              : decision?.action === "revoke"
                                ? "已撤销引用，原记忆保留"
                                : "待本人确认"}
                      </p>
                      <div className="flex flex-wrap gap-2">
                        {(!accepted || due) && (
                          <Button
                            size="sm"
                            disabled={busy}
                            onClick={() => update("accept")}
                          >
                            {accepted ? "再次确认" : "确认加入画像"}
                          </Button>
                        )}
                        <Button
                          variant="secondary"
                          size="sm"
                          disabled={busy}
                          onClick={() => onRewrite(d)}
                        >
                          改写原记忆
                        </Button>
                        {accepted ? (
                          <Button
                            variant="secondary"
                            size="sm"
                            disabled={busy}
                            onClick={() => update("revoke")}
                          >
                            撤销画像引用
                          </Button>
                        ) : (
                          <>
                            {(!later || due) && !rejected && (
                              <Button
                                variant="secondary"
                                size="sm"
                                disabled={busy}
                                onClick={() => update("later")}
                              >
                                延后七天
                              </Button>
                            )}
                            {!rejected && (
                              <Button
                                variant="secondary"
                                size="sm"
                                disabled={busy}
                                onClick={() => update("dismiss")}
                              >
                                驳回候选
                              </Button>
                            )}
                          </>
                        )}
                      </div>
                    </article>
                  );
                })}
              </section>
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
