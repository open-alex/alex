import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ChevronDown, ChevronUp, Clock3, Square, Stamp } from "lucide-react";
import { useEffect, useState } from "react";
import { useLocation } from "wouter";
import { api, type TimelineRow } from "@/api/client";
import { TurnOf } from "@/components/chat/DeviceFile";
import { TurnTimeline } from "@/components/chat/LiveExecutionTimeline";
import { StillAtWork } from "@/components/chat/StillAtWork";
import { useLiveTurn } from "./useLiveTurn";

const button = "inline-flex shrink-0 items-center gap-1 rounded-[6px] px-1.5 py-0.5 text-[11.5px] text-[var(--ink-2)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink)] disabled:opacity-50 pointer-coarse:py-2";

/** 他说的那句还在做：写到哪儿了，用到哪一步，能停下。做完就换成回答，还在原来的位置。 */
export function DoingRow({ row, first, latest, onOpen, onOwner }: {
  row: TimelineRow;
  /** 这一轮开头的那句话。 */
  first: string;
  /** 他最后说的一句，过程直接摊开。 */
  latest: boolean;
  /** 这一轮的过程现在是不是摊开的，收起来以后回答也照样收着。 */
  onOpen: (turn: string, open: boolean) => void;
  /** 在等他批准。 */
  onOwner: () => void;
}) {
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const thread = row.thread.id;
  const turn = row.turn ?? row.id;
  const [open, setOpen] = useState(latest);
  const [groups, setGroups] = useState<Record<string, boolean>>({});
  const { detail, wrote, tail, liveDraft, activity, held, asked, atWork, since } = useLiveTurn(thread, first);
  useEffect(() => onOpen(turn, open), [turn, open, onOpen]);
  const stop = useMutation({
    mutationFn: () => api.interruptThread(thread),
    onSettled: () => ["thread", "timeline", "progress"].forEach((key) => void qc.invalidateQueries({ queryKey: [key] })),
  });
  const stopNote = stop.isPending ? t`正在停止。` : detail?.stop_note;
  const toggle = (key: string) => setGroups((was) => ({ ...was, [key]: !was[key] }));
  const openDiff = () => navigate(`/c/${thread}`);
  const Icon = open ? ChevronUp : ChevronDown;
  const waits = asked > 0 || row.state === "owner";
  return (
    <div data-doing={turn} data-doing-thread={thread} className="alex-fade-in flex min-w-0 flex-col gap-2.5">
      {open && (
        <TurnOf value={detail?.session?.ID ?? ""}>
          {wrote.map(({ message, steps }) => <TurnTimeline key={message.ID} earlier active={atWork && steps.some((s) => s.status === "running")} steps={steps} answer={message.Content} expanded={groups} onToggle={toggle} onOpenDiff={openDiff} />)}
          {(tail.length > 0 || liveDraft) && <TurnTimeline active={atWork} asking={waits} steps={tail} answer={liveDraft} expanded={groups} onToggle={toggle} onOpenDiff={openDiff} />}
        </TurnOf>
      )}
      {atWork && (
        <div className="flex min-h-6 min-w-0 items-center gap-2">
          <div className="min-w-0 flex-1">
            {stopNote ? <span role="status" className="text-[12.5px] text-[var(--ink-2)]">{stopNote}</span>
              : waits ? (
                <button type="button" data-asks onClick={onOwner} className={button + " -ml-1.5 text-[12.5px] font-medium"}>
                  <Stamp className="size-3.5 text-[var(--attention-fg)]" strokeWidth={1.75} />{t`等你批准，点开看`}
                </button>
              ) : held ? <span role="status" className="inline-flex items-center gap-1.5 text-[12.5px] text-[var(--ink-2)]"><Clock3 className="size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />{held}</span>
              : <StillAtWork since={since ?? row.at} steps={tail} answer={liveDraft} activity={activity} />}
          </div>
          <button type="button" data-below aria-expanded={open} onClick={() => setOpen(!open)} className={button}>
            {open ? t`收起过程` : t`过程`}<Icon className="size-3" strokeWidth={1.75} />
          </button>
          <button type="button" disabled={!!stopNote} onClick={() => stop.mutate()} className={button}>
            <Square className="size-2.5" strokeWidth={1.75} fill="currentColor" />{t`停下`}
          </button>
        </div>
      )}
      {stop.isError && <p role="alert" className="m-0 text-[12px] text-[var(--danger-fg)]">{stop.error.message}</p>}
    </div>
  );
}
