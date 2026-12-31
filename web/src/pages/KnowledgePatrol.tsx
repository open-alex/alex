import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useQueryClient, useMutation, useQuery } from "@tanstack/react-query";
import { History } from "lucide-react";
import { api, type KnowledgeEntry, type PreferenceAction } from "@/api/client";
import { Switch } from "@/components/affect/switch-clean";
import { Button } from "@/components/affect/button-clean";

const key = ["knowledgePatrol"];
const stamp = (value: string) => new Date(value).toLocaleString(locale);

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
        <strong>{t`维护记录`}</strong>
        <span className="ml-2 text-[12px] text-[var(--ink-3)]">
          {state.isError || data?.last_error
            ? t`检查未完成`
            : last
              ? conflicts.length
                ? t`${conflicts.length} 组待核实`
                : t`已检查 ${last.checked} 条`
              : t`等待首次检查`}
        </span>
      </summary>
      {state.isError && (
        <Button variant="secondary" onClick={() => void state.refetch()}>{t`重新加载`}</Button>
      )}
      {data && (
        <div className="mt-4 grid min-w-0 gap-4 md:grid-cols-2">
          <div className="min-w-0">
            <p>{t`每天检查有没有变化，每周核对同名不同内容的记忆，每月全部重新核对一次。这些都不用模型。`}</p>
            <Switch
              label={t`归档新完成事项`}
              checked={!data.since.startsWith("0001-")}
              disabled={busy}
              onChange={(e) => action.mutate(e.target.checked)}
              description={t`开启后办完的事，由给对话起名的模型写成一条能单独看懂的知识，私密保存。没有以后用得上的就不写。关闭后保留已有的。`}
            />
            <div className="mt-4 flex flex-wrap items-center gap-3">
              <Button
                size="sm"
                variant="secondary"
                disabled={busy}
                onClick={() => action.mutate(null)}
              >{t`立即检查`}</Button>
              {data.waiting > 0 && <span>{t`${data.waiting} 件办完的事等着写`}</span>}
              <span>{t`模型用量 ${data.meter.input + data.meter.output} token`}</span>
            </div>
            <details className="mt-3 min-w-0 space-y-2">
              <summary className="cursor-pointer">{t`偏好识别 · ${data.meter.limit
                  ? t`每天最多 ${data.meter.limit} 次`
                  : t`已关闭`}`}
              </summary>
              <p>{t`开启后，由本机模型逐条看你录入的短记忆，像是长期偏好的列为候选，放不放进画像由你定。预算暂停、次数用完或模型没答上来时，剩下的下次再看。不开也行：打开一条记忆，自己点「放进我的画像」。`}</p>
              {data.classifier ? (
                <p className="break-all">{t`本机模型 · ${data.classifier.model} · ${data.classifier.endpoint}`}
                </p>
              ) : (
                <p>{t`请先在「模型」页的分类器里加一个本机地址并开启，它要能返回用量。`}</p>
              )}
              <p>
                {t`${data.meter.day || t`还没检查过`} · 已用 ${data.meter.used} 次 · 待处理 ${data.meter.pending} 条`}</p>
              <p>{t`读了 ${data.meter.input} token，写了 ${data.meter.output} token，都在本机，不花钱。`}</p>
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
                    >{t`每天最多 ${n} 次`}</Button>
                  ))}
                {!!data.meter.limit && (
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={busy}
                    onClick={() => budget.mutate({ daily_calls: 0, pin: "" })}
                  >{t`停止识别`}</Button>
                )}
              </div>
              {budget.error && <p role="alert">{budget.error.message}</p>}
            </details>
            {data.meter.issue && <p role="alert">{data.meter.issue}</p>}
            {data.last_error && <p role="alert">{data.last_error}</p>}
            {action.isError && <p role="alert">{action.error.message}</p>}
            {data.missing_sources > 0 && (
              <p>{t`有 ${data.missing_sources} 条记录缺少来源。`}</p>
            )}
            {review.isError && <p role="alert">{review.error.message}</p>}
            {proposals.length > 0 && (
              <section aria-label={t`画像候选`} className="mt-4 space-y-3">
                <strong>{t`画像候选`}</strong>
                <p className="text-[var(--ink-3)]">{t`确认后，你自己的对话都会带上它。手填的档案优先。改写以后要重新确认。驳回只是不放进画像，记忆本身还在。`}</p>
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
                        {t`${d.title} · 查看来源`}</button>
                      <p className="max-h-32 overflow-auto whitespace-pre-wrap break-all">
                        {d.content}
                      </p>
                      <p className="text-[12px] text-[var(--ink-3)]">
                        {accepted && next
                          ? due
                            ? t`已到复核日期，请核对当前偏好`
                            : t`已确认，下次复核 ${stamp(next)}`
                          : later && next && !due
                            ? t`已延后至 ${stamp(next)}`
                            : rejected
                              ? t`已驳回，原记忆保留`
                              : decision?.action === "revoke"
                                ? t`已撤销引用，原记忆保留`
                                : t`待本人确认`}
                      </p>
                      <div className="flex flex-wrap gap-2">
                        {(!accepted || due) && (
                          <Button
                            size="sm"
                            disabled={busy}
                            onClick={() => update("accept")}
                          >
                            {accepted ? t`再次确认` : t`确认加入画像`}
                          </Button>
                        )}
                        <Button
                          variant="secondary"
                          size="sm"
                          disabled={busy}
                          onClick={() => onRewrite(d)}
                        >{t`改写原记忆`}</Button>
                        {accepted ? (
                          <Button
                            variant="secondary"
                            size="sm"
                            disabled={busy}
                            onClick={() => update("revoke")}
                          >{t`撤销画像引用`}</Button>
                        ) : (
                          <>
                            {(!later || due) && !rejected && (
                              <Button
                                variant="secondary"
                                size="sm"
                                disabled={busy}
                                onClick={() => update("later")}
                              >{t`延后七天`}</Button>
                            )}
                            {!rejected && (
                              <Button
                                variant="secondary"
                                size="sm"
                                disabled={busy}
                                onClick={() => update("dismiss")}
                              >{t`驳回候选`}</Button>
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
                <p>{t`下列同名记忆内容不同，现在以最新的一条为准。请核对后纠正或忘记旧记录，再检查一次。`}</p>
                {conflicts.map((name) => (
                  <Button
                    key={name}
                    variant="secondary"
                    size="sm"
                    onClick={() => onConflict(name)}
                  >{t`核对「${name}」`}</Button>
                ))}
              </div>
            )}
          </div>
          <div className="max-h-64 overflow-auto">
            {reports.length === 0 && <p>{t`还没有检查记录。`}</p>}
            {reports.map((r) => (
              <div
                key={r.at}
                className="border-b border-[var(--hairline)] py-2"
              >
                <strong>{stamp(r.at)}</strong> ·{" "}
                {r.monthly
                  ? t`重建核对通过`
                  : r.weekly
                    ? t`每周复查`
                    : t`增量检查`}
                <p className="my-1 text-[12px] text-[var(--ink-3)]">{t`检查 ${r.checked} 条 · 变化 ${r.changes} 条 · 新归档 ${r.archived} 条 · 冲突 ${r.conflicts} 组`}</p>
              </div>
            ))}
          </div>
        </div>
      )}
    </details>
  );
}
