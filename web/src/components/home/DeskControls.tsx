import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { createContext, useContext, useState } from "react";
import { api } from "@/api/client";
import { ChevronLeft } from "lucide-react";
import { ChangesView, type Ask } from "@/components/chat/ChangesView";
import { TalkInfo } from "@/components/chat/TalkInfo";
import { Button } from "@/components/kit/button";
import { Drawer } from "@/components/kit/dialog";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { tierName } from "@/lib/permission";
import { useWhole } from "./useTimeline";
import { useLiveTurn } from "./useLiveTurn";

export const DeskTrace = createContext<{ id: string; show: (reply: string) => void } | null>(null);

export function useDeskTrace(thread: string) {
  const trace = useContext(DeskTrace);
  return trace?.id === thread ? trace.show : undefined;
}

export function useDeskDetail(id?: string) {
  return useQuery({ queryKey: ["thread", id, ""], queryFn: ({ signal }) => api.threadDetail(id!, "", signal), enabled: !!id }).data;
}

export function DeskControls({ id, selected, select }: { id: string; selected: boolean; select: (on: boolean) => void }) {
  const qc = useQueryClient();
  const detail = useDeskDetail(id);
  const [confirm, setConfirm] = useState(false);
  const fresh = useMutation({
    mutationFn: () => api.changeThread(id, { archived: true }),
    onSuccess: async () => {
      if (selected) select(false);
      await Promise.all(["desk", "threads", "timeline"].map((key) => qc.invalidateQueries({ queryKey: [key] })));
    },
  });
  const sess = detail?.session;
  const summary = sess && [harnessDisplayName(sess.Harness), sess.Model, tierName(detail.permission_mode)].filter(Boolean).join(" · ");
  return (
    <div data-desk-controls>
      <div className="flex min-w-0 items-center gap-2">
        {confirm ? <>
          <span className="hm-note">{t`归档当前主会话？收件箱会保留。`}</span>
          <button type="button" className="btn xs" disabled={fresh.isPending} onClick={() => fresh.mutate()}>{t`归档并新开`}</button>
          <button type="button" className="btn xs ghost" disabled={fresh.isPending} onClick={() => { setConfirm(false); fresh.reset(); }}>{t`取消`}</button>
        </> : <>
          <button type="button" className="btn xs ghost" aria-pressed={selected} title={t`指定主会话，再为它选执行器、模型和权限`} onClick={() => select(!selected)}>{selected ? t`恢复自动分配` : t`主会话`}</button>
          <span className="hm-note ell min-w-0 flex-1" title={summary || undefined}>{selected ? t`下一句只发给主会话，可在下方换执行器、模型和权限` : summary}</span>
          <button type="button" className="btn xs ghost shrink-0" onClick={() => setConfirm(true)}>{t`新开主会话`}</button>
        </>}
      </div>
      {fresh.isError && <p role="alert" className="hm-note hm-bad">{fresh.error.message}</p>}
    </div>
  );
}

/** 完成后只看这一轮。正在写的过程用和任务卡相同的实时数据。 */
export function DeskProcess({ id, reply, first, close }: { id: string; reply: string; first: string; close: () => void }) {
  const whole = useWhole(reply, !!reply);
  const [start] = useState(first);
  const [looking, setLooking] = useState<{ path?: string; ask?: Ask }>();
  const { detail, wrote, tail, atWork } = useLiveTurn(id, start);
  const steps = reply ? whole.data?.tool_runs : [...wrote.flatMap((w) => w.steps), ...tail];
  const session = detail?.session ?? null;
  return (
    <Drawer open onOpenChange={(open) => !open && close()} title={t`这一轮的过程`} note={t`主会话在哪做、查了什么、跑了什么`}>
      {reply && !whole.data ? <Flex role="status"><Text tone="soft">{whole.error?.message ?? t`正在读取过程…`}</Text></Flex>
        : looking ? <><Flex><Button variant="ghost" className="-ml-2" icon={<ChevronLeft />} onClick={() => setLooking(undefined)}>{t`回到过程`}</Button></Flex><ChangesView session={session} threadId={id} busy={atWork} {...looking} /></>
        : <Stack className="-mx-4"><TalkInfo title={t`总台`} session={session} busy={atWork} permissionActual={detail?.permission_actual} workDir={detail?.work_dir} toolRuns={steps ?? []} messages={detail?.messages ?? []} products={detail?.products} usage={detail?.session_usage} shown onChanges={(path, ask) => setLooking({ path, ask })} /></Stack>}
    </Drawer>
  );
}
