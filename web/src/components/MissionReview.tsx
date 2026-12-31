import { MilestoneEvidence, ReportLine } from "@/components/MilestoneEvidence";
import { t } from "@lingui/core/macro";
import { useIsMutating, useMutation, useQuery } from "@tanstack/react-query";
import { CheckCircle2, Undo2 } from "lucide-react";
import { useRef, useState } from "react";
import { Link } from "wouter";
import { api, type MissionDetail } from "@/api/client";
import { unreached } from "@/api/webAccess";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { Issue, small, stack, useRefreshWork } from "@/components/MissionActions";
import { Reading } from "@/components/Unread";

type Props = {
  missionID: string;
  threadID?: string;
  disabled?: boolean;
  onDone?: (text: string) => void;
};

export function MissionReview({ missionID, ...props }: Props) {
  const detail = useQuery({
    queryKey: ["mission", missionID],
    queryFn: () => api.missionDetail(missionID),
  });
  const data = detail.data;
  if (!data) return <Reading of={detail} />;
  if (data.mission.ID !== missionID || (props.threadID && (
    !data.threads.some((thread) => thread.ID === props.threadID && thread.MissionID === missionID) ||
    (data.review && data.review.thread_id !== props.threadID)
  ))) {
    return <Link href={"/missions/" + missionID} className="text-[13px] underline">{t`请到事项页核对当前结果`}</Link>;
  }
  return <Checklist key={missionID + ":" + (props.threadID ?? "")} data={data} {...props} />;
}

// A selection refers to one result. A later reply must never inherit it.
type Selection = { result: string; retry?: string; failed: number[]; note: string };
type Repair = { request_id: string; retry_of?: string; result_id: string; thread_id: string; revision: number; failed: number[]; instruction: string };

function Checklist({ data, disabled, onDone }: Omit<Props, "missionID"> & { data: MissionDetail }) {
  const { mission, workspace, delivery, review } = data;
  const id = mission.ID, revision = mission.CurrentRevisionNo;
  const criteria = data.revisions?.at(-1)?.Milestones ?? [];
  const closed = ["completed", "archived"].includes(mission.Status);
  const busy = data.mailbox?.some((it) => !it.others && ["pending", "in_flight", "needs_review"].includes(it.status));
  const refresh = useRefreshWork();
  const mutationKey = ["mission-review", id];
  const saving = useIsMutating({ mutationKey }) > 0;
  const [selection, setSelection] = useState<Selection>();
  const [receipt, setReceipt] = useState("");
  const [optimistic, setOptimistic] = useState<{ revision: number; checked: number[] } | null>(null);
  const [leave, setLeave] = useState<string>();
  const leaving = !!leave && leave === delivery?.generation;
  const change = useMutation({
    mutationKey,
    mutationFn: ({ revision, ...patch }: Parameters<typeof api.changeMission>[2] & { revision: number }) =>
      api.changeMission(id, revision, patch),
    onSuccess: (_, patch) => {
      if (patch.action === "complete") onDone?.(t`已验收并完成`);
      const passed = patch.checked;
      if (passed) setSelection((s) => s && { ...s, failed: s.failed.filter((i) => !passed.includes(i)) });
    },
    onSettled: () => refresh().finally(() => setOptimistic(null)),
  });
  const checked = optimistic?.revision === revision ? optimistic.checked : workspace.checked;
  // The old array (even an empty one) is part of the write precondition.
  // Another page can change the checks without changing the reply or revision.
  const version = { revision, result_id: review?.result_id, expected_checked: workspace.checked ?? [] };
  const canReturn = !!review && mission.Status === "active" &&
    data.threads.some((th) => th.ID === review.thread_id && th.MissionID === id);
  // Only the Hub can establish that an earlier request never left. Recover
  // its exact criteria and note. A new dispatch still needs an explicit click.
  const retry = review?.retry;
  const retryError = retry && data.mailbox?.find((it) => it.request_id === retry.request_id)?.error;
  const draft = selection && selection.result === review?.result_id && selection.retry === retry?.request_id
    ? selection
    : review && retry ? { result: review.result_id, retry: retry.request_id, failed: retry.failed, note: retry.instruction ?? "" } : undefined;
  const failed = draft?.failed.filter((i) => !checked.includes(i)) ?? [];
  const intent = useRef<{ key: string; id: string } | null>(null);
  const repair = useMutation({
    mutationKey,
    mutationFn: async (request: Repair) => {
      const { item } = await api.instructMission(id, request).catch(async (error: unknown) => {
        // A dropped response does not imply that the instruction was lost.
        // navigator.onLine can be false while a local Hub is reachable.
        // Read back this exact request without sending a second instruction.
        if (unreached(error)) {
          const fresh = await api.missionDetail(id);
          const saved = fresh.mailbox?.find((it) => it.request_id === request.request_id);
          if (saved) return { item: saved };
        }
        throw error;
      });
      if (item.error || !["pending", "in_flight", "done"].includes(item.status))
        throw new Error(item.error || t`没有确认送达，请先查看执行记录。`);
      return item.status === "pending" ? t`已退回原对话，等待执行。` : t`已退回原对话修改。`;
    },
    onSuccess: (text) => {
      if (!onDone) setReceipt(text);
      setSelection(undefined);
      onDone?.(text);
    },
    onSettled: () => refresh(),
  });
  const locked = disabled || saving || optimistic !== null || change.isPending || repair.isPending;
  const blocked = locked || busy || !!delivery?.unfinished;
  function select(i: number) {
    if (!canReturn || !review || blocked) return;
    setReceipt("");
    repair.reset();
    setSelection({
      result: review.result_id,
      retry: retry?.request_id,
      failed: failed.includes(i) ? failed.filter((n) => n !== i) : [...failed, i].sort((a, b) => a - b),
      note: draft?.note ?? "",
    });
  }
  function send() {
    if (!canReturn || !review || blocked || !failed.length) return;
    const payload = {
      revision, result_id: review.result_id, thread_id: review.thread_id, retry_of: retry?.request_id,
      failed, instruction: draft?.note.trim() ?? "",
    };
    const key = JSON.stringify(payload);
    if (intent.current?.key !== key) intent.current = { key, id: crypto.randomUUID() };
    repair.mutate({ ...payload, request_id: intent.current.id });
  }

  return (
    <Card data-mission-review={id} className="min-w-0">
      <CardHeader title={t`验收条件`} action={criteria.length ? <Badge>{checked.length} / {criteria.length}</Badge> : undefined} />
      <CardContent>
        <div className={stack}>
          {criteria.length ? (
            <>
              <MilestoneEvidence view={data.standards} checklist />
              <progress
                className="h-1 w-full overflow-hidden rounded-full accent-[var(--success)] [&::-webkit-progress-bar]:bg-[var(--fill)] [&::-webkit-progress-value]:bg-[var(--success)]"
                max={criteria.length}
                value={checked.length}
              />
              <div className="divide-y divide-[var(--hairline)]">
                {criteria.map((label, i) => (
                  <div key={i} className="flex min-w-0 items-start gap-2 py-1.5">
                    <label className="flex min-w-0 flex-1 cursor-pointer items-start gap-2 py-1 text-[13px] leading-5 [overflow-wrap:anywhere]">
                      <input
                        type="checkbox"
                        aria-label={label}
                        className="mt-0.5 size-4 shrink-0 accent-[var(--success)]"
                        checked={checked.includes(i)}
                        disabled={closed || locked}
                        onChange={(e) => {
                          setReceipt("");
                          setLeave(undefined);
                          const next = e.target.checked ? [...checked, i] : checked.filter((n) => n !== i);
                          setOptimistic({ revision, checked: next });
                          repair.reset();
                          change.mutate({ ...version, checked: next });
                        }}
                      />
                      <span>{label}<ReportLine item={data.standards?.items?.[i]} /></span>
                    </label>
                    {canReturn && !checked.includes(i) && (
                      <button
                        type="button"
                        aria-label={failed.includes(i) ? t`取消标记：${label}` : t`标为需修改：${label}`}
                        aria-pressed={failed.includes(i)}
                        className="shrink-0 rounded-md border border-[var(--hairline)] px-2 py-1 text-xs text-[var(--ink-2)] hover:bg-[var(--fill)] disabled:opacity-50 aria-pressed:border-[var(--danger-fg)] aria-pressed:bg-[var(--danger-soft)] aria-pressed:text-[var(--danger-fg)]"
                        disabled={blocked}
                        onClick={() => select(i)}
                      >{failed.includes(i) ? t`取消标记` : t`标为需修改`}</button>
                    )}
                  </div>
                ))}
              </div>
            </>
          ) : (
            <p className={small}>{t`未单列验收条件，请根据目标核对结果。可在「调整目标」中补充。`}</p>
          )}
          {canReturn && draft && failed.length > 0 && (
            <div className={stack}>
              <TextArea
                label={t`补充说明`}
                placeholder={t`说明哪里不符合要求（可选）`}
                value={draft.note}
                disabled={locked}
                minRows={2}
                maxRows={5}
                onChange={(event) => setSelection({ ...draft, note: event.target.value })}
              />
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className={small}>{t`退回 ${failed.length} 项，保留已通过项`}</span>
                <Button icon={<Undo2 size={14} />} size="sm" disabled={blocked} loading={repair.isPending} onClick={send}>
                  {retry ? t`重试` : t`退回修改`}
                </Button>
              </div>
            </div>
          )}
          {receipt && !retry && <p role="status" className={small}>{receipt}</p>}
          <Issue error={repair.error ?? change.error ?? (retryError && !repair.isPending ? new Error(retryError) : null)} />
          {mission.Status === "active" && (
            <div className="flex flex-wrap items-center justify-end gap-2">
              {(delivery?.unfinished || leaving) && (
                <p className={small + " min-w-0 flex-1"}>
                  {leaving
                    ? t`${delivery?.leftover ?? ""}。算做完以后它们留在设备上不动，不会检查也不会提交。`
                    : t`${delivery?.unfinished ?? ""}。等有了结果再确认做完。`}
                </p>
              )}
              <Button
                size="sm"
                variant="secondary"
                icon={<CheckCircle2 size={15} />}
                disabled={blocked || checked.length !== criteria.length}
                onClick={() => {
                  if (delivery?.leftover && !leaving) setLeave(delivery.generation);
                  else change.mutate({ ...version, action: "complete", checked, leave: leaving ? leave : undefined });
                }}
              >
                {leaving ? t`留下这些文件，算做完` : t`验收并完成`}
              </Button>
            </div>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
