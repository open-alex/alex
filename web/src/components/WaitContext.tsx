import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { Link } from "wouter";
import { useInfiniteQuery } from "@tanstack/react-query";
import { useState } from "react";
import type { ProgressSnapshot, WaitInfo } from "@/api/client";
import { endedWaits, joinWaits } from "@/api/waits";
import { RELEASES } from "@/components/home/Publishing";
import { useStage } from "@/lib/stage";
import { useWorkStatus, useWorkStatusOf, waitTime } from "@/lib/workStatus";

const names = {
  waiting: t`等待中`,
  met: t`已满足`,
  paused: t`已暂停`,
  cancelled: t`已取消`,
  intervened: t`已人工接管`,
  inactive: t`已停止`,
};
const linkClass = "text-[var(--working-fg)] underline underline-offset-2";

// The progress snapshot contains a reference to the receipt. Always read the
// original as plain text from that snapshot, including after a recall.
function Original({ wait, collapsed = false }: { wait: WaitInfo; collapsed?: boolean }) {
  const source = wait.origin;
  if (!source) return null;
  if (source.recalled) return <div data-wait-original className="text-[var(--ink-2)]">{t`原话已撤回`}</div>;
  if (!source.text) return null;
  const words = <span className="whitespace-pre-wrap [overflow-wrap:anywhere]">{source.text}</span>;
  return (
    <div data-wait-original className="text-[13px] leading-relaxed text-[var(--ink-2)]">
      {collapsed || source.text.length > 140 || source.text.split("\n").length > 4 ? (
        <details>
          <summary className="cursor-pointer text-[var(--working-fg)]">{t`查看本人原话`}</summary>
          {words}
        </details>
      ) : <>{t`你说的`}　{words}</>}
    </div>
  );
}

export function WaitReceipt({ id, thread }: { id: string; thread: string }) {
  const mine = (data?: ProgressSnapshot) => data?.conditions?.find((w) => w.origin?.receipt_id === id);
  const recent = mine(useWorkStatus(false).data), earlier = useWorkStatusOf({ thread }, !recent);
  const wait = recent ?? mine(earlier);
  return wait ? <Original wait={wait} /> : null;
}

export function WaitContext({
  wait: w,
  compact = false,
  links = false,
  full = false,
  originalShown = false,
}: {
  wait: WaitInfo;
  compact?: boolean;
  links?: boolean;
  /** 摊开的详情里，提交和分支也写上 */
  full?: boolean;
  originalShown?: boolean;
}) {
  const stage = useStage(w);
  const active = w.state === "waiting",
    met = w.state === "met";
  const work = w.kind === "thread" || w.kind === "mission";
  const first = w.after_thread_id ? "/c/" + w.after_thread_id : w.depends_on ? "/missions/" + w.depends_on : "";
  const target = first ? (
    <Link className={linkClass} href={first}>
      {w.target}
    </Link>
  ) : (
    w.target
  );
  return (
    <div
      data-wait-context={w.state}
      className={
        "min-w-0 space-y-1 text-[13px] leading-relaxed [overflow-wrap:anywhere] " +
        (compact ? "" : "rounded-lg border border-[var(--border)] p-3")
      }
    >
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <b
          className={
            active
              ? "text-[var(--working-fg)]"
              : met
                ? "text-[var(--success-fg)]"
                : "text-[var(--ink-2)]"
          }
        >
          {names[w.state]}
        </b>
        {w.project && <span className="text-[var(--ink-3)]">{w.project}</span>}
        {met && (
          <span className="text-[12px] text-[var(--ink-2)]">
            {t`${waitTime(w.last_at)} · 已唤醒 ${w.count} 次`}</span>
        )}
      </div>
      {w.state === "intervened" && (
        <div className="text-[12px] text-[var(--ink-2)]">
          {t`${waitTime(w.last_at)} · 已按新指令接手，原条件没有触发`}</div>
      )}
      {!originalShown && <Original wait={w} collapsed={compact && !!w.origin?.receipt_id} />}
      <div>
        {active && w.plain ? stage?.line ?? w.plain : active && work ? <Trans>在等{target}</Trans> : <>{active ? t`正在等` : met ? t`已等到` : t`原条件`}　{target}</>}
      </div>
      {stage?.reason && <p data-stage-why className="line-clamp-4 whitespace-pre-wrap text-[var(--ink-2)]">{stage.reason}</p>}
      {stage?.there && <Link className={linkClass} href={RELEASES}>{t`看发布过程`}</Link>}
      {w.action && (
        <div className="text-[var(--ink-2)]">
          {active ? t`满足后` : met ? t`后续工作` : t`原计划`}　{w.action}
        </div>
      )}
      {w.origin && w.origin.action !== w.action && (
        <details>
          <summary className="cursor-pointer text-[var(--working-fg)]">{t`查看登记的完整动作`}</summary>
          <div className="whitespace-pre-wrap">{w.origin.action}</div>
        </details>
      )}
      {active && w.origin && !compact && (
        <Link className={linkClass} href="/progress?show=waiting">{t`不符合原意？去事项页取消等待`}</Link>
      )}
      {active && w.note && (!w.plain || full) && (
        <div className="text-[var(--ink-2)]">{w.early ? w.note : t`上次检查　${w.note}`}</div>
      )}
      {active && w.way && <div className="text-[var(--ink-2)]">{w.way}</div>}
      {active && w.next_at && !compact && (
        <div className="text-[12px] text-[var(--ink-3)]">
          {w.kind === "time"
            ? t`到点自动继续`
            : new Date(w.next_at).getTime() <= Date.now()
              ? t`等待下一次检查`
              : t`下次检查 ${waitTime(w.next_at)}`}
        </div>
      )}
      {links && (
        <div className="flex flex-wrap gap-3 pt-1">
          <Link className={linkClass} href={"/missions/" + w.mission_id}>
            {active ? t`查看等待` : met ? t`查看结果` : t`查看事项`}
          </Link>
          {w.thread_id && (
            <Link className={linkClass} href={"/c/" + w.thread_id}>{t`原对话`}</Link>
          )}
        </div>
      )}
      {w.commit && (!compact || full) && (
        <details>
          <summary className="cursor-pointer text-[12px] text-[var(--ink-3)]">{t`技术信息`}</summary>
          <code>{t`提交 ${w.commit} ·`}{" "}{w.branch}
          </code>
        </details>
      )}
    </div>
  );
}

/** 结束了的收着，展开才往前读。 */
export function WaitHistory({ data }: { data?: ProgressSnapshot }) {
  const [open, setOpen] = useState(false);
  const earlier = useInfiniteQuery({
    queryKey: ["waits", "all"],
    queryFn: ({ pageParam }) => endedWaits(pageParam ? { before: pageParam } : {}),
    enabled: open && !!data?.older_waits,
    initialPageParam: "",
    getNextPageParam: (page) => page.next || undefined,
  });
  const conditions = joinWaits(data?.conditions, earlier.data?.pages.flatMap((page) => page.waits));
  const pending = conditions.filter(
    (c) => c.state === "waiting" || c.state === "paused",
  );
  const ended = conditions.filter(
    (c) => c.state !== "waiting" && c.state !== "paused",
  );
  const group = (list: WaitInfo[]) =>
    list.map((w) => (
      <div
        key={w.id}
        className="min-w-0 border-t border-[var(--hairline)] py-3 [&>[data-wait-context]]:border-0 [&>[data-wait-context]]:p-0"
      >
        <h3 className="mb-1 text-[14px] font-medium [overflow-wrap:anywhere]">
          {w.title}
        </h3>
        <WaitContext wait={w} links />
      </div>
    ));
  const rest = Math.max(0, (data?.ended_waits ?? 0) - ended.length);
  if (!conditions.length) return null;
  return (
    <section
      data-mission-waits
      className="min-w-0 rounded-xl border border-[var(--border)] bg-[var(--card)] p-4"
    >
      <h2 className="font-semibold">{t`事项等待`}</h2>
      <p className="my-2 text-[12.5px] text-[var(--ink-2)]">{t`条件满足后只唤醒一次。需要调整时，请打开对应事项。`}</p>
      {group(pending)}
      {!!ended.length && (
        <details onToggle={(e) => setOpen(e.currentTarget.open)}>
          <summary className="cursor-pointer py-1 text-[13px] font-medium">{t`已结束的等待 · ${ended.length + rest}`}
          </summary>
          {group(ended)}
          {earlier.hasNextPage && (
            <button type="button" className={"min-h-11 cursor-pointer text-[13px] " + linkClass} disabled={earlier.isFetchingNextPage} onClick={() => void earlier.fetchNextPage()}>
              {t`更早的 ${rest} 条`}
            </button>
          )}
        </details>
      )}
    </section>
  );
}
