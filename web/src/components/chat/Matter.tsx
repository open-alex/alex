import { t } from "@lingui/core/macro";
import { useMutation } from "@tanstack/react-query";
import { useEffect } from "react";
import { Link } from "wouter";
import { api, type ProgressItem } from "@/api/client";
import { Receipt, WorkRow } from "@/components/home/Side";
import { Spin } from "@/components/look/Fold";
import { useRefreshWork } from "@/components/MissionActions";
import { OwnerAsk } from "@/components/OwnerAsk";
import { Rows } from "@/components/OwnerList";
import { WaitContext } from "@/components/WaitContext";
import { useOwnerRows } from "@/lib/useOwnerRows";
import { useWorkStatus, waitForMission } from "@/lib/workStatus";

/** 这条对话归的那件事：等他决定的就在这里按，还在等的、在检查的写一句。行和右栏是同一种。 */
export function Matter({ id, thread, onReview }: { id?: string; thread: string; onReview?: () => void }) {
  const { data, dataUpdatedAt: now } = useWorkStatus(!!id);
  const owner = useOwnerRows(
    data?.owner.filter((item) => item.mission_id === id && !!item.generation && !item.approval_id && !item.choice && (!item.thread_id || item.thread_id === thread)).slice(0, 1) ?? [],
    now,
  );
  const active = data && [...data.doing, ...data.waiting].find((item) => item.mission_id === id);
  // 安排下去的有了结果，“已安排”那句就过时了。
  const going = !!active, { setReceipt } = owner;
  useEffect(() => {
    if (!going) setReceipt("");
  }, [going, setReceipt]);
  if (!data || !id) return null;
  const asks = owner.rows.length > 0 || !!owner.problem || (!!owner.receipt && !active);
  // 等额度恢复的，停下的那一行已经写了几点接着做。
  const here = active && !active.limit && (!active.thread_id || active.thread_id === thread) ? active : undefined;
  return (
    <>
      {asks ? (
        <div data-line="matter" className="companion-vrow">
          <section role="region" aria-label={t`这件事等你决定`} className="companion-panel-card is-attention hm-card">
            <Rows rows={owner}>{(own) => <WorkRow compactCriteria key={own.row.key} own={own} now={now} data={data} ask={owner.ask} onReview={onReview} />}</Rows>
            <Receipt of={owner} />
          </section>
        </div>
      ) : here && (
        <div data-line="matter" className="companion-vrow">
          <section className="companion-panel-card hm-card is-line">
            {here.phase === "waiting" && waitForMission(data, id)?.state === "waiting" ? <WaitContext wait={waitForMission(data, id)!} compact /> : <span className="hm-sub">{owner.receipt || here.detail}</span>}
            <span className="hm-acts">
              {data.can_answer && here.checking && here.thread_id && <StopChecking item={here} onTold={setReceipt} />}
              <Link className="btn xs ghost" href={"/progress?show=" + (here.phase === "waiting" ? "waiting" : "doing")}>{t`查看进度`}</Link>
            </span>
          </section>
        </div>
      )}
      <OwnerAsk owner={owner} data={data} />
    </>
  );
}

function StopChecking({ item, onTold }: { item: ProgressItem; onTold: (said: string) => void }) {
  const refresh = useRefreshWork();
  const stop = useMutation({
    mutationFn: () => api.interruptThread(item.thread_id!),
    onSuccess: (res) => onTold(res.message ?? ""),
    onSettled: () => refresh(),
  });
  return (
    <>
      {stop.error && <span role="alert" className="hm-sub hm-bad">{stop.error.message}</span>}
      <button type="button" className="btn xs" disabled={stop.isPending} onClick={() => stop.mutate()}>{stop.isPending && <Spin />}{t`停止检查`}</button>
    </>
  );
}
