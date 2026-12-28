import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUpRight, ChevronRight, Sparkles } from "lucide-react";
import { useState } from "react";
import { Link } from "wouter";
import { api, type PatrolError, type RSIProposal } from "@/api/client";
import { useOwnerPage } from "@/api/webAccess";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { missionLane, stateName, useWorkStatus, waitTime } from "@/lib/workStatus";
import "./patrol.css";

const reviewKey = ["rsiProposals", "review"];

function counts(events: number, threads: number) {
  return t`${events} 次 · ${threads} 条对话`;
}

export function Patrol() {
  const owner = useOwnerPage();
  const qc = useQueryClient();
  const progress = useWorkStatus(owner).data;
  const [chosen, choose] = useState<PatrolError>();
  const review = useQuery({ queryKey: reviewKey, queryFn: api.patrolReview, enabled: owner, retry: false });
  const notices = useQuery({ queryKey: ["rsiProposals", "public"], queryFn: api.rsiProposals, enabled: !owner });
  const refresh = () => qc.invalidateQueries({ queryKey: ["rsiProposals"] });
  const patrol = useMutation({ mutationFn: api.runRSIPatrol, onSuccess: refresh });
  const edit = useMutation({
    mutationFn: api.reviewFinding,
    onSuccess: async (_, change) => {
      if (change.action === "record") {
        choose(undefined);
        await Promise.all(["missions", "progress"].map(key => qc.invalidateQueries({ queryKey: [key] })));
      }
    },
    onSettled: refresh,
  });
  const busy = patrol.isPending || edit.isPending;
  const data = owner && !review.isError ? review.data : undefined;
  const shown = (owner ? data?.proposals : notices.data) ?? [];
  const quiet = data?.acknowledged ?? [];
  const request = owner ? review : notices;
  const dismiss = () => {
    if (edit.isPending) return;
    choose(undefined);
    edit.reset();
  };

  function notice(item: RSIProposal) {
    const muted = !!item.quiet_until;
    return (
      <li key={item.id} data-finding={muted ? undefined : item.kind} data-quiet-finding={muted ? item.kind : undefined}>
        <div className="patrol-line">
          <strong>{item.title}</strong>
          <time dateTime={item.created_at}>{waitTime(item.created_at)}</time>
        </div>
        <div>{item.evidence}</div>
        {!muted && <div>{item.recommendation}</div>}
        {owner && item.id && <div className="patrol-line">
          <span className="patrol-sub">{item.quiet_until ? t`${waitTime(item.quiet_until)} 后恢复` : t`收起 30 天`}</span>
          <Button variant="ghost" size="sm" disabled={busy}
            onClick={() => edit.mutate({ action: muted ? "restore" : "acknowledge", id: item.id, version: item.version })}>
            {muted ? t`恢复提醒` : t`知道了`}
          </Button>
        </div>}
      </li>
    );
  }

  return (
    <Card>
      <CardHeader title={t`自检`} description={t`看一遍缓存、执行器、花费和最近的失败，不调用模型。`}
        action={<Button variant="secondary" size="sm" icon={<Sparkles size={14} />} disabled={busy}
          loading={patrol.isPending} onClick={() => { edit.reset(); patrol.mutate(); }}>{t`立即巡检`}</Button>} />
      <CardContent className="patrol">
        {patrol.isError && <div role="alert">{t`巡检失败：${patrol.error.message}`}</div>}
        {request.isError ? <div className="patrol-line" role="alert">
          <span>{t`无法读取巡检记录`}</span>
          <Button size="sm" variant="secondary" onClick={() => void request.refetch()}>{t`重试`}</Button>
        </div> : request.isPending ? <div role="status">{t`正在读取…`}</div> : <>
          {shown.length > 0 ? <ul>{shown.map(notice)}</ul> : !quiet.length &&
            <div className="patrol-sub" role="status">{patrol.isSuccess ? t`没有发现要处理的。` : t`点「立即巡检」看一遍，结果列在这里。`}</div>}
          {quiet.length > 0 && <details data-patrol-quiet="">
            <summary><ChevronRight size={14} aria-hidden />{t`已收起`} · {quiet.length}</summary>
            <ul>{quiet.map(notice)}</ul>
          </details>}
        </>}
        {edit.isError && !chosen && <div role="alert">{edit.error.message}</div>}

        {!!data?.failures.length && <section data-patrol-failures="">
          <h4>{t`近 14 天的失败`}</h4>
          <div className="patrol-sub">{t`按设备和执行器列出最多的三类，排除主动停止、限流和额度问题。`}</div>
          <ul>
            {data.failures.map(item => (
              <li data-patrol-error={item.id} key={item.id}>
                <div className="patrol-line">
                  <strong>{item.title}</strong>
                  <span className="patrol-count">{counts(item.events, item.threads)}</span>
                </div>
                <div className="patrol-line patrol-sub">
                  <span dir="auto">{item.node} · {harnessDisplayName(item.harness)}</span>
                  <time dateTime={item.latest}>{waitTime(item.latest)}</time>
                </div>
                {item.baseline && <div className="patrol-sub">{t`保存时`} · {counts(item.baseline.events, item.baseline.threads)}</div>}
                <div className="patrol-line patrol-actions">
                  <Link href={"/c/" + encodeURIComponent(item.thread_id) + "?reply=" + encodeURIComponent(item.message_id)}>
                    {t`查看最近一次`}<ArrowUpRight aria-hidden size={14} />
                  </Link>
                  {item.baseline ?
                    <Link href={"/missions/" + encodeURIComponent(item.baseline.mission_id)}>{t`查看事项`}<ChevronRight aria-hidden size={14} /></Link> :
                    <Button variant="secondary" size="sm" disabled={busy}
                      onClick={() => { edit.reset(); choose(item); }}>{t`整理为事项`}</Button>}
                </div>
              </li>
            ))}
          </ul>
        </section>}
        {!!data?.tracked?.length && <details data-patrol-tracked="">
          <summary><ChevronRight size={14} aria-hidden />{t`其他已保存的排查`} · {data.tracked.length}</summary>
          <ul>{data.tracked.map(item => (
            <li className="patrol-actions" key={item.baseline.mission_id}>
              <div className="patrol-line">
                <Link href={"/missions/" + encodeURIComponent(item.baseline.mission_id)}>{item.title}<ChevronRight aria-hidden size={14} /></Link>
                <span className="patrol-sub">{missionLane(item.baseline.mission_id, progress) ?? (item.status === "active" ? t`已保存` : stateName(item.status))}</span>
              </div>
              <div>{t`近 14 天可见记录`} · {counts(item.events, item.threads)}</div>
              <div className="patrol-sub">{t`保存时`} · {counts(item.baseline.events, item.baseline.threads)}</div>
            </li>
          ))}</ul>
        </details>}
      </CardContent>
      {owner && chosen && <Dialog open title={t`保存为事项`} description={t`只保存排查目标和验收条件。由你在事项中选择何时下发。`}
        onOpenChange={open => { if (!open) dismiss(); }}
        footer={<div className="flex justify-end gap-2">
          <Button variant="secondary" disabled={busy} onClick={dismiss}>{t`取消`}</Button>
          <Button disabled={busy || review.isError || !data?.failures.some(f => f.id === chosen.id && f.version === chosen.version)}
            loading={edit.isPending} onClick={() => edit.mutate({ action: "record", id: chosen.id, version: chosen.version })}>
            {t`保存事项`}
          </Button>
        </div>}>
        <div className="patrol patrol-plan">
          <strong>{chosen.title}</strong>
          <p>{chosen.goal}</p>
          <div className="patrol-baseline">{t`当前基线`} · {counts(chosen.events, chosen.threads)}</div>
          <strong>{t`验收条件`}</strong>
          <ol>{chosen.checks.map(step => <li key={step}>{step}</li>)}</ol>
          {edit.isError ? <div role="alert">{edit.error.message}</div> :
            !data?.failures.some(f => f.id === chosen.id && f.version === chosen.version) &&
            <div role="alert">{t`记录已变化，请关闭后重新查看。`}</div>}
        </div>
      </Dialog>}
    </Card>
  );
}
