import { t } from "@lingui/core/macro";
import { useMutation } from "@tanstack/react-query";
import { useEffect } from "react";
import { api, type ProgressItem } from "@/api/client";
import { Decision } from "@/components/items/Asks";
import { Button, Go } from "@/components/kit/button";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { useRefreshWork } from "@/components/MissionActions";
import { OwnerAsk } from "@/components/OwnerAsk";
import { OwnerReceipt, Rows } from "@/components/OwnerList";
import { WaitContext } from "@/components/WaitContext";
import { useGoOn } from "@/lib/useGoOn";
import { useOwnerRows } from "@/lib/useOwnerRows";
import { useWorkStatus, waitForMission } from "@/lib/workStatus";

/** 这条对话归的那件事：等他决定的就在这里按，还在等的、在检查的写一句。行和右栏是同一种。 */
export function Matter({ id, thread, onReview }: { id?: string; thread: string; onReview?: () => void }) {
  const { data, dataUpdatedAt: now } = useWorkStatus(!!id), goOn = useGoOn();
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
  // 目标推到哪了，输入框上面那条已经写着。
  const here = active && !active.limit && !(active.goal && active.phase === "working" && !active.checking) && (!active.thread_id || active.thread_id === thread) ? active : undefined;
  return (
    <>
      {asks ? (
        <Stack data-line="matter" role="region" aria-label={t`这件事等你决定`} className="companion-vrow">
          <Rows rows={owner}>{(own) => <Decision key={own.row.key} own={own} now={now} data={data} ask={owner.ask} onGoOn={(row) => goOn(row.thread_id!)} toReview={onReview} />}</Rows>
          <OwnerReceipt owner={owner} className="pt-2 text-xs" />
        </Stack>
      ) : here && (
        <Flex data-line="matter" wrap className="companion-vrow">
          <Stack className="flex-1 text-xs">{here.phase === "waiting" && waitForMission(data, id)?.state === "waiting" ? <WaitContext wait={waitForMission(data, id)!} compact /> : <Text size="xs" tone="soft">{owner.receipt || here.detail}</Text>}</Stack>
          {data.can_answer && here.checking && here.thread_id && <StopChecking item={here} onTold={setReceipt} />}
          <Go to={"/missions/" + id}>{t`查看进度`}</Go>
        </Flex>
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
      {stop.error && <Text size="xs" tone="bad" role="alert">{stop.error.message}</Text>}
      <Button loading={stop.isPending} onClick={() => stop.mutate()}>{t`停止检查`}</Button>
    </>
  );
}
