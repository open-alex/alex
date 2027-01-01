import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type PatrolError, type RSIProposal } from "@/api/client";
import { useOwnerPage } from "@/api/webAccess";
import { Button, Go, Jump } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Facts, Fold, Mark, Row, Rows } from "@/components/kit/parts";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { toast } from "@/components/shell/Toast";
import { isUnread, Reading, Unread } from "@/components/Unread";
import { missionLane, stateName, useWorkStatus, waitTime } from "@/lib/workStatus";

const counts = (events: number, threads: number) => t`${events} 次 · ${threads} 条对话`;

/** 看一遍缓存、执行器、花费和最近的失败，不调用模型。收起提醒和存成事项只有本人能做。 */
export function Patrol() {
  const owner = useOwnerPage(), qc = useQueryClient(), progress = useWorkStatus(owner).data;
  const [chosen, choose] = useState<PatrolError>();
  const review = useQuery({ queryKey: ["rsiProposals", "review"], queryFn: api.patrolReview, enabled: owner, retry: false });
  const notices = useQuery({ queryKey: ["rsiProposals", "public"], queryFn: api.rsiProposals, enabled: !owner });
  const refresh = () => qc.invalidateQueries({ queryKey: ["rsiProposals"] });
  const patrol = useMutation({ mutationFn: api.runRSIPatrol, onSuccess: refresh, onError: (e: Error) => toast(t`巡检失败：${e.message}`, { bad: true }) });
  const edit = useMutation({
    mutationFn: api.reviewFinding,
    onSuccess: async (_, { action }) => {
      if (action !== "record") return void toast(action === "restore" ? t`已恢复提醒` : t`30 天内不再提醒，可以在「已收起」里恢复`);
      choose(undefined);
      toast(t`已存成事项，还没有开始做`);
      await Promise.all(["missions", "progress"].map((key) => qc.invalidateQueries({ queryKey: [key] })));
    },
    onError: (e: Error, { action }) => { if (action !== "record") toast(e.message, { bad: true }); },
    onSettled: refresh,
  });
  const busy = patrol.isPending || edit.isPending, asked = owner ? review : notices;
  const data = owner && !review.isError ? review.data : undefined, shown = (owner ? data?.proposals : notices.data) ?? [], quiet = data?.acknowledged ?? [];
  const current = !!chosen && !!data?.failures.some((f) => f.id === chosen.id && f.version === chosen.version);

  const notice = (item: RSIProposal) => {
    const muted = !!item.quiet_until;
    return (
      <Row key={item.id} title={item.title} lead={<Mark tone={muted ? "faint" : "warn"} />} hooks={muted ? { "data-quiet-finding": item.kind } : { "data-finding": item.kind }}
        note={<Stack className="gap-0.5 leading-5"><Text size="xs" tone="soft">{item.evidence}</Text>{!muted && item.recommendation && <Text size="xs" tone="soft">{item.recommendation}</Text>}<Text size="xs" tone="faint">{muted ? t`${waitTime(item.quiet_until)} 后恢复` : waitTime(item.created_at)}</Text></Stack>}
        control={[owner && item.id && <Button title={muted ? undefined : t`收起 30 天`} disabled={busy} onClick={() => edit.mutate({ action: muted ? "restore" : "acknowledge", id: item.id, version: item.version })}>{muted ? t`恢复提醒` : t`知道了`}</Button>]} />
    );
  };
  return (
    <>
      <Stack data-patrol>
        <Sec name={t`巡检`} note={t`不调用模型`} acts={<Button variant="ghost" disabled={busy} loading={patrol.isPending} onClick={() => patrol.mutate()}>{t`立即巡检`}</Button>} bare>
          {isUnread(asked) || review.isError ? <Unread of={asked} /> : !asked.data ? <Reading of={asked} /> : <>
            {shown.length > 0 ? <Rows label={t`巡检`}>{shown.map(notice)}</Rows> : !quiet.length && <Text block size="xs" tone="faint" role="status" className="py-2">{patrol.isSuccess ? t`没有发现要处理的。` : t`还没有结果，点「立即巡检」看一遍。`}</Text>}
            {quiet.length > 0 && <Stack data-patrol-quiet><Fold name={t`已收起`} note={quiet.length}><Rows label={t`已收起`}>{quiet.map(notice)}</Rows></Fold></Stack>}
          </>}
        </Sec>
      </Stack>
      {!!data?.failures.length && (
        <Stack data-patrol-failures>
          <Sec name={t`近 14 天失败`} note={t`最多的三类，不算停止和额度`}>
            {data.failures.map((item) => (
              <Row key={item.id} title={item.title} hooks={{ "data-patrol-error": item.id }}
                note={(
                  <Stack className="gap-0.5 leading-5">
                    <Text size="xs" tone="soft">{item.node} · {harnessDisplayName(item.harness)} · {counts(item.events, item.threads)}</Text>
                    {item.baseline && <Text size="xs" tone="faint">{t`保存时`} · {counts(item.baseline.events, item.baseline.threads)}</Text>}
                    <Text size="xs" tone="faint"><Jump to={"/c/" + encodeURIComponent(item.thread_id) + "?reply=" + encodeURIComponent(item.message_id)}>{t`看最近一次`}</Jump> {waitTime(item.latest)}</Text>
                  </Stack>
                )}
                control={[item.baseline ? <Go variant="secondary" to={"/missions/" + encodeURIComponent(item.baseline.mission_id)}>{t`看事项`}</Go>
                  : <Button disabled={busy} onClick={() => { edit.reset(); choose(item); }}>{t`存成事项`}</Button>]} />
            ))}
          </Sec>
        </Stack>
      )}
      {!!data?.tracked?.length && (
        <Stack data-patrol-tracked>
          <Fold name={t`其他已保存的排查`} note={data.tracked.length}>
            <Rows label={t`其他已保存的排查`}>{data.tracked.map((item) => (
              <Row key={item.baseline.mission_id} title={item.title} to={"/missions/" + encodeURIComponent(item.baseline.mission_id)}
                value={missionLane(item.baseline.mission_id, progress) ?? (item.status === "active" ? t`已保存` : stateName(item.status))}
                note={<Stack className="gap-0.5 leading-5"><Text size="xs" tone="soft">{t`近 14 天可见记录`} · {counts(item.events, item.threads)}</Text><Text size="xs" tone="soft">{t`保存时`} · {counts(item.baseline.events, item.baseline.threads)}</Text></Stack>} />
            ))}</Rows>
          </Fold>
        </Stack>
      )}
      {owner && chosen && (
        <Dialog open title={t`存成事项`} note={t`只保存要查什么和做到什么算完，什么时候开始由你在事项里定。`} onOpenChange={() => { if (!edit.isPending) choose(undefined); }}
          foot={<><Button disabled={edit.isPending} onClick={() => choose(undefined)}>{t`取消`}</Button><Button variant="primary" loading={edit.isPending} disabled={patrol.isPending || !current} onClick={() => edit.mutate({ action: "record", id: chosen.id, version: chosen.version })}>{t`存成事项`}</Button></>}>
          <Stack className="gap-1"><Text strong>{chosen.title}</Text><Text tone="soft">{chosen.goal}</Text></Stack>
          <Facts wide of={[[t`当前基线`, counts(chosen.events, chosen.threads)]]} />
          <Stack className="gap-1"><Text strong>{t`验收条件`}</Text><Rows>{chosen.checks.map((step) => <Row key={step} title={step} lead={<Mark tone="faint" dashed />} />)}</Rows></Stack>
          {edit.isError ? <Text block size="xs" tone="bad" role="alert">{edit.error.message}</Text> : !current && <Text block size="xs" tone="warn" role="alert">{t`记录已变化，请关闭后重新查看。`}</Text>}
        </Dialog>
      )}
    </>
  );
}
