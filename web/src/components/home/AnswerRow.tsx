import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Bell, Check, ChevronDown, ChevronRight, ChevronUp, CornerDownRight } from "lucide-react";
import { memo, useEffect, useLayoutEffect, useState, type ReactNode } from "react";
import { Link, useLocation } from "wouter";
import { api, type TimelineRow } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { CopyButton } from "@/components/chat/CopyButton";
import { TurnOf } from "@/components/chat/DeviceFile";
import { TurnTimeline } from "@/components/chat/LiveExecutionTimeline";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { MessageAttachments } from "@/components/chat/MediaAttachments";
import { StoppedNotice } from "@/components/chat/StoppedNotice";
import { linkClass } from "@/components/OwnerList";
import { left, useGroups } from "./left";
import { Dot, hourOf, threadLink } from "./SaidRow";
import { useWhole } from "./useTimeline";

const quiet = "inline-flex shrink-0 items-center gap-0.5 rounded-[6px] px-1.5 py-0.5 transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink)] pointer-coarse:py-2";
const under = "flex min-w-0 flex-wrap items-center gap-x-1.5 text-[11.5px] text-[var(--ink-3)]";

interface Props {
  row: TimelineRow;
  /** 上面紧挨着的就是它答的那一句，不用再说一遍答的是哪句。 */
  follows: boolean;
  /** 刚才一直看着它写出来，写完不收起。 */
  watched: boolean;
  onAsked: (id: string) => boolean;
  onGoOn: (thread: string) => void;
}

/** 一轮的结果、回执，和 Alex 自己来说的。都是正文，不用气泡。 */
export const AnswerRow = memo(function AnswerRow(props: Props) {
  const { row, follows, onAsked } = props;
  if (row.kind === "news" || row.kind === "receipt") return <Told row={row} />;
  return (
    <div data-answer={row.id} data-kind={row.kind} className="group flex min-w-0 flex-col gap-1.5">
      {!follows && <Asked row={row} onAsked={onAsked} />}
      {row.kind === "failed" ? <Failed {...props} /> : <Answered {...props} />}
    </div>
  );
});

/** 几件事同时在做，回答会错开，写清是哪件、答的哪句。 */
function Asked({ row, onAsked }: { row: TimelineRow; onAsked: (id: string) => boolean }) {
  const [, navigate] = useLocation();
  const to = row.to ?? [];
  const words = to.map(({ text }) => t`「${text}」`).join("");
  return (
    <div className={under}>
      <Link href={`/c/${row.thread.id}`} className={threadLink + " max-w-[45%] shrink-0"}>{row.thread.title}</Link>
      {words && (
        <button type="button" data-answers title={t`回到这句话`} onClick={() => onAsked(to[0]!.id) || navigate(`/c/${row.thread.id}?reply=${encodeURIComponent(to[0]!.id)}`)}
          className="inline-flex min-w-0 flex-1 items-center gap-1 rounded text-left hover:text-[var(--ink)] pointer-coarse:py-2">
          <CornerDownRight className="size-3 shrink-0" strokeWidth={1.75} />
          <span className="min-w-0 truncate">{to.length > 1 ? t`答这 ${to.length} 句：${words}` : t`答：${words}`}</span>
        </button>
      )}
    </div>
  );
}

function Toggle({ open, busy, onToggle, more, less }: { open: boolean; busy: boolean; onToggle: () => void; more: string; less: string }) {
  const Icon = open ? ChevronUp : ChevronDown;
  return (
    <button type="button" aria-expanded={open} onClick={onToggle} className={quiet + " -ml-1.5"}>
      {open ? less : more}
      {busy ? <Spinner size={11} /> : <Icon className="size-3" strokeWidth={1.75} />}
    </button>
  );
}

/** 点开的全文和过程。 */
function Whole({ id, turn, row, fades, children }: {
  id: string;
  turn: string;
  row: TimelineRow;
  /** 他自己点开的才淡进来，接着正在写的那几行显示的不能闪。 */
  fades: boolean;
  children: ReactNode;
}) {
  const [, navigate] = useLocation();
  const thread = row.thread.id;
  const [groups, toggle] = useGroups(turn);
  const whole = useWhole(id, true);
  useLayoutEffect(() => void (whole.data && left.shown.set(turn, whole.data)), [turn, whole.data]);
  const shown = whole.data ?? left.shown.get(turn);
  const failed = whole.isError && !whole.data && <p role="alert" className="m-0 flex items-center gap-2 text-[12px] text-[var(--ink-2)]">{t`没读到`}<Button size="sm" variant="secondary" onClick={() => void whole.refetch()}>{t`重试`}</Button></p>;
  if (!shown) return <>{children}{failed}</>;
  const { text, truncated, before = [], tool_runs, session_id } = shown;
  // 他补话之前写的和之后写的是几条，过程挂在各自那条上。
  const runs = tool_runs ?? [];
  const parts = [
    ...before.map((part) => ({ ...part, steps: runs.filter((r) => r.message_id === part.id) })),
    { id, text, steps: runs.filter((r) => !before.some((part) => part.id === r.message_id)) },
  ];
  return (
    <TurnOf value={session_id ?? row.session_id ?? ""}>
      <div data-whole className={"flex min-w-0 flex-col gap-2.5 " + (fades ? "alex-fade-in" : "")}>
        {parts.map((part) => (
          <TurnTimeline key={part.id} earlier active={false} steps={part.steps} answer={part.text} expanded={groups} onToggle={toggle} onOpenDiff={() => navigate(`/c/${thread}`)} />
        ))}
        {truncated && <Link href={`/c/${thread}?reply=${encodeURIComponent(id)}`} className="self-start text-[12px] text-[var(--working-fg)] no-underline hover:underline">{t`后面还有，打开对话看完`}</Link>}
        {failed}
      </div>
    </TurnOf>
  );
}

/** 摊开没有，记着，点进对话再回来还是这样。 */
function useOpened(turn: string, watched = false) {
  const [open, setOpen] = useState(watched);
  const [pressed, setPressed] = useState(false);
  useEffect(() => {
    if (open || left.opened.has(turn)) left.opened.set(turn, open);
  }, [turn, open]);
  const toggle = () => {
    setPressed(true);
    setOpen(!open);
  };
  return { open, pressed, toggle };
}

const Short = ({ row }: { row: TimelineRow }) => row.text ? (
  <TurnOf value={row.session_id ?? ""}><div data-turn-answer className="min-w-0"><MarkdownMessage content={row.text} answer={!row.more} /></div></TurnOf>
) : null;

function Answered({ row, watched }: Props) {
  const turn = row.turn ?? row.id;
  const { open, pressed, toggle } = useOpened(turn, watched);
  const whole = useWhole(row.id, open);
  return (
    <>
      {open ? <Whole id={row.id} turn={turn} row={row} fades={pressed}><Short row={row} /></Whole> : <Short row={row} />}
      <MessageAttachments attachments={row.attachments} align="start" />
      <div className={under}>
        {(row.more || !!row.steps) && (
          <Toggle open={open} busy={open && whole.isLoading} onToggle={toggle}
            more={row.more ? t`看全文` : t`过程`} less={row.more ? t`收起` : t`收起过程`} />
        )}
        {row.half && <span data-unfinished>{t`停在半截`}</span>}
        <time dateTime={row.at} className="tabular-nums">{hourOf(row.at)}</time>
        <span className="inline-flex items-center opacity-0 transition-opacity group-hover:opacity-100 focus-within:opacity-100 max-md:opacity-100">
          {(!row.more || whole.data) && <CopyButton text={whole.data?.text ?? row.text} />}
        </span>
      </div>
    </>
  );
}

function Failed({ row, watched, onGoOn }: Props) {
  const qc = useQueryClient();
  const turn = row.turn ?? row.id;
  const { open, pressed, toggle } = useOpened(turn, watched);
  const id = row.wrote ?? row.id;
  const whole = useWhole(id, open);
  const away = useMutation({
    mutationFn: () => api.seen(row.open!),
    onSettled: () => {
      for (const key of ["timeline", "progress"]) void qc.invalidateQueries({ queryKey: [key] });
    },
  });
  return (
    <>
      {open ? <Whole id={id} turn={turn} row={row} fades={pressed}><Short row={row} /></Whole> : <Short row={row} />}
      <StoppedNotice stop={row.stop ?? { why: t`没有写明原因`, next: "", detail: "" }} actions={row.open && (
        <>
          <Button size="sm" variant="ghost" loading={away.isPending} onClick={() => away.mutate()}>{t`知道了`}</Button>
          <Button size="sm" variant="secondary" onClick={() => onGoOn(row.thread.id)}>{t`接着做`}</Button>
        </>
      ) || row.thread.mission_id && (
        <Link href={`/missions/${row.thread.mission_id}`} data-to-mission className={linkClass}>{t`事项详情`}<ChevronRight size={13} /></Link>
      )} />
      {away.isError && <p role="alert" className="m-0 text-[12px] text-[var(--danger-fg)]">{away.error.message}</p>}
      <div className={under}>
        {(row.wrote || !!row.steps) && <Toggle open={open} busy={open && whole.isLoading} onToggle={toggle} more={row.wrote ? t`看断之前写的` : t`过程`} less={row.wrote ? t`收起` : t`收起过程`} />}
        <time dateTime={row.at} className="tabular-nums">{hourOf(row.at)}</time>
      </div>
    </>
  );
}

/** 没有人在这一刻问，是 Alex 自己来说的；或者照他说的办好了一件事。 */
function Told({ row }: { row: TimelineRow }) {
  const news = row.kind === "news";
  const { open, pressed, toggle } = useOpened(row.id, left.opened.get(row.id));
  const whole = useWhole(row.id, open);
  const Icon = news ? Bell : Check;
  return (
    <div data-kind={row.kind} data-alex-news={news ? "" : undefined} data-owner-receipt={news ? undefined : ""} className="group flex min-w-0 flex-col gap-1">
      <div className={under}>
        <Icon className="size-3 shrink-0" strokeWidth={1.75} aria-hidden />
        {news && <><span className="shrink-0">{t`定时`}</span><Dot /></>}
        <Link href={`/c/${row.thread.id}?reply=${encodeURIComponent(row.id)}`} className={threadLink}>{row.thread.title}</Link>
        <time dateTime={row.at} className="shrink-0 tabular-nums">{hourOf(row.at)}</time>
      </div>
      {open ? <Whole id={row.id} turn={row.id} row={row} fades={pressed}><MarkdownMessage evidence={!news} content={row.text} /></Whole> : <MarkdownMessage evidence={!news} content={row.text} />}
      {row.more && <div className={under}><Toggle open={open} busy={open && whole.isLoading} onToggle={toggle} more={t`看全文`} less={t`收起`} /></div>}
    </div>
  );
}
