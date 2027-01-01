import { t } from "@lingui/core/macro";
import { useIsMutating, useMutation } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { api, type MissionDetail } from "@/api/client";
import { unreached } from "@/api/webAccess";
import { useRefreshWork } from "@/components/MissionActions";

// A selection refers to one result. A later reply must never inherit it.
type Selection = { result: string; retry?: string; failed: number[]; note: string };
type Repair = { request_id: string; retry_of?: string; result_id: string; thread_id: string; revision: number; failed: number[]; instruction: string };

/** What he has looked at and found done, and what goes back. It is the same wherever it is shown: on the page of an item, in
 *  the conversation and beside the desk. */
export function useReview(data: MissionDetail, { disabled, onDone }: { disabled?: boolean; onDone?: (text: string) => void } = {}) {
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
  function pass(i: number, on: boolean) {
    setReceipt("");
    setLeave(undefined);
    const next = on ? [...checked, i] : checked.filter((n) => n !== i);
    setOptimistic({ revision, checked: next });
    repair.reset();
    change.mutate({ ...version, checked: next });
  }
  function complete() {
    if (delivery?.leftover && !leaving) setLeave(delivery.generation);
    else change.mutate({ ...version, action: "complete", checked, leave: leaving ? leave : undefined });
  }
  return {
    criteria, checked, failed, closed, locked, blocked, canReturn, receipt: retry ? "" : receipt, draft, retry: !!retry, leaving,
    sending: repair.isPending, completing: change.isPending,
    error: repair.error ?? change.error ?? (retryError && !repair.isPending ? new Error(retryError) : null),
    /** Why it cannot be called done, or what stays behind if it is. */
    holds: leaving
      ? t`${delivery?.leftover ?? ""}。算做完以后它们留在设备上不动，不会检查也不会提交。`
      : delivery?.unfinished ? t`${delivery.unfinished}。等有了结果再确认做完。` : "",
    ready: !blocked && checked.length === criteria.length,
    pass, select, send, complete,
    setNote: (note: string) => draft && setSelection({ ...draft, note }),
  };
}
export type Review = ReturnType<typeof useReview>;
