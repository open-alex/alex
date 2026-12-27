import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "wouter";
import { api, type MissionDetail, type RoundReceipt } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Issue, small } from "@/components/MissionActions";
import { locale } from "@/i18n";

function decision(value: string) {
  switch (value) {
    case "done": return t`已给出结果`;
    case "go_on": return t`还有内容要核对，继续下一轮`;
    case "ask_owner": return t`需要你答复`;
    case "stuck": return t`暂时无法继续`;
    default: return t`未能确认进展`;
  }
}

function roundFacts(r: RoundReceipt) {
  return [
    r.failed_turn && t`本轮未成功`,
    r.files_changed > 0 && t`改动 ${r.files_changed} 个文件`,
    r.commands_ok > 0 && t`命令成功 ${r.commands_ok} 次`,
    r.commands_failed > 0 && t`命令未成功 ${r.commands_failed} 次`,
    r.check === "passed" && t`独立检查通过`,
    r.check === "failed" && t`独立检查未通过`,
    !r.progress && t`没有新增执行证据`,
  ].filter(Boolean).join(" · ");
}

/** 只读回执。哪个条件已经验收，始终以本人勾选并保存的结果为准。 */
export function Continuation({ data }: { data: MissionDetail }) {
  const qc = useQueryClient();
  const { mission, continuation: record } = data;
  const stop = useMutation({
    mutationFn: ({ thread_id, id }: NonNullable<MissionDetail["continuation"]>) => api.stopContinuation(thread_id, id),
    onSettled: () => Promise.all([["mission", mission.ID], ["progress"]].map((queryKey) => qc.invalidateQueries({ queryKey }))),
  });
  if (!record) return null;
  const { round, limit, until, evidence, thread_id: thread, reason, state } = record;
  const historical = record.historical || record.revision !== mission.CurrentRevisionNo || mission.Status !== "active";
  const active = state === "working" || state === "ready";
  const waiting = !historical && !active && state === "done";
  const pending = data.revisions?.find((r) => r.RevisionNo === record.revision)?.Milestones?.filter((_, i) => !data.workspace.checked?.includes(i)) ?? [];
  const status = historical ? t`历史记录` : waiting ? t`待你验收` : state === "ready" ? t`等待下一轮` : active ? t`正在推进` : state === "stopped" ? t`已停止续轮` : decision(state);
  const latest = evidence.at(-1);
  const outstanding = latest?.round !== round;
  const context = historical ? t`这是第 ${record.revision} 版目标的记录，不代表当前进展。` :
    reason || (state === "ready" ? t`上轮还有内容要核对，正在等执行位置。` : t`本轮结束后会核对结果，再决定是否继续。`);
  return (
    <section aria-label={t`自动推进`} className="min-w-0 space-y-3 rounded-xl border border-[var(--hairline)] bg-[var(--surface)] p-3 text-[13px] [overflow-wrap:anywhere] sm:p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="m-0 text-[14px] font-semibold">{t`自动推进`}</h3>
          <Badge tone={active && !historical ? "info" : waiting ? "warning" : "neutral"}>{status}</Badge>
          <span className={small}>{t`第 ${round} 轮，最多 ${limit} 轮`}</span>
        </div>
        {record.can_stop && active && !historical && (
          <Button variant="secondary" size="sm" disabled={stop.isPending} loading={stop.isPending} onClick={() => stop.mutate(record)}>{t`停止自动推进`}</Button>
        )}
      </div>
      <div className="space-y-1">
        <p role="status" className="m-0 text-[var(--ink-2)]">{context}</p>
        {active && !historical && <p className={small}>{t`只在 ${new Date(until).toLocaleString(locale)} 前安排下一轮。停止后，已写入的文件会保留。`}</p>}
        <Issue error={stop.error} />
      </div>
      <ol className="m-0 list-none divide-y divide-[var(--hairline)] p-0">
        {evidence.map((r) => {
          const facts = roundFacts(r);
          return (
            <li key={r.round} data-round={r.round} className="grid min-w-0 gap-1 py-2">
              <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
                <b>{t`第 ${r.round} 轮`}</b>
                <span>{r.decision === "go_on" && r.round === round && !active ? t`仍有内容待核对` : decision(r.decision)}</span>
                {r.reply_id && <Link className="text-[var(--working-fg)] underline-offset-2 hover:underline sm:ml-auto" href={`/c/${thread}?reply=${encodeURIComponent(r.reply_id)}`}>{t`查看本轮答复`}</Link>}
              </div>
              {r.summary && <p className="m-0 whitespace-pre-wrap text-[var(--ink-2)]">{r.summary}</p>}
              {facts && <p className={small}>{facts}</p>}
            </li>
          );
        })}
        {outstanding && <li className="flex flex-wrap items-baseline gap-2 py-2" data-round={round}>
          <b>{t`第 ${round} 轮`}</b>
          <span className={small}>{active && !historical ? t`等本轮执行结果` : t`本轮没有核验记录`}</span>
        </li>}
      </ol>
      {!historical && pending.length > 0 && (
        <div className="border-t border-[var(--hairline)] pt-2">
          <strong>{t`待本人核对的验收条件`}</strong>
          <ul className="my-1 list-disc pl-5 text-[var(--ink-2)]">{pending.map((text, i) => <li key={i}>{text}</li>)}</ul>
        </div>
      )}
      <Link href={`/c/${thread}`} className="inline-block text-[var(--working-fg)] underline-offset-2 hover:underline">{state === "ask_owner" && !historical ? t`到原对话答复` : t`打开原对话`}</Link>
    </section>
  );
}
