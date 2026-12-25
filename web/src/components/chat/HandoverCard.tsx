import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ChevronRight, Square } from "lucide-react";
import { Link } from "wouter";
import { api, type Handover, type HandoverRow } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card } from "@/components/affect/card-clean";
import { Tooltip } from "@/components/affect/tooltip-clean";

const color: Record<string, string> = {
  doing: "var(--working)",
  confirm: "var(--attention)",
  answered: "var(--attention)",
  owner: "var(--attention)",
  ask: "var(--attention)",
  failed: "var(--danger)",
  unknown: "var(--danger)",
};

/** Everything the owner handed over, how it stands by now, and the way to stop it. Once it is
 *  over the receipt says it all, and only what he is still asked about stays. */
export function HandoverCard({ id, list, repeated, stopping, onStop, onError }: {
  id: string;
  list: Handover;
  /** The last answer has just listed the same. */
  repeated: boolean;
  stopping: boolean;
  onStop: () => void;
  onError: (e: Error) => void;
}) {
  const qc = useQueryClient();
  const change = useMutation({
    mutationFn: (body: Parameters<typeof api.changeHandover>[1]) => api.changeHandover(id, body),
    onError,
    onSettled: () => qc.invalidateQueries({ queryKey: ["thread", id] }),
  });
  const going = list.state === "going";
  const over = list.state === "ended";
  const items = over ? list.items.filter((row) => row.state === "ask") : list.items;
  if (over && items.length === 0) return null;
  const groups: HandoverRow[][] = [];
  for (const row of items) {
    if (groups.at(-1)?.[0].state === row.state) groups.at(-1)!.push(row);
    else groups.push([row]);
  }
  const title = {
    going: t`正在接着做没完成的`,
    ending: t`正在收尾`,
    ended: t`放了很久的这些，还做不做`,
    moved: t`换到另一条对话接着做`,
    list: t`交接清单 · 最新进度`,
  }[list.state];
  return (
    <Card className="min-w-0 p-3" data-handover={list.state}>
      <div className="flex items-start gap-3">
        <div className="min-w-0 flex-1">
          <h3 className="text-[13px] font-semibold text-[var(--ink)]">{title}</h3>
          {list.moved_to ? (
            <Link href={"/c/" + list.moved_to.id} className="text-[12px] text-[var(--working-fg)] underline underline-offset-2">
              {list.moved_to.title}
            </Link>
          ) : list.note && !over && (
            <p role="status" className="mt-0.5 text-[12px] tabular-nums text-[var(--ink-2)]">{list.note}</p>
          )}
        </div>
        {going && (
          <Button size="sm" variant="secondary" disabled={stopping} onClick={onStop}
            icon={<Square className="size-3" strokeWidth={1.75} fill="currentColor" />}>{t`停止`}</Button>
        )}
      </div>
      {groups.length > 0 && (
        <details className="group/list mt-2" open={over || !repeated}>
          <summary className="flex cursor-pointer list-none flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-[var(--ink-2)] [&::-webkit-details-marker]:hidden">
            <ChevronRight className="size-3.5 shrink-0 text-[var(--ink-3)] transition-transform group-open/list:rotate-90" strokeWidth={1.75} />
            {groups.map(([first, ...more]) => (
              <span key={first.state} className="inline-flex items-center gap-1.5 whitespace-nowrap">
                <i className="size-1.5 rounded-full" style={{ background: color[first.state] ?? "var(--ink-3)" }} />
                {first.label || t`共`}
                <b className="font-medium tabular-nums text-[var(--ink)]">{more.length + 1}</b>
              </span>
            ))}
          </summary>
          <div className="mt-2 flex flex-col gap-3 border-t border-[var(--hairline)] pt-2.5">
            {groups.map((rows) => (
              <section key={rows[0].state} aria-label={rows[0].label} data-handover-group={rows[0].state}>
                {groups.length > 1 && <h4 className="mb-1 text-[11.5px] font-medium text-[var(--ink-3)]">{rows[0].label}</h4>}
                <ul className="flex flex-col gap-1.5">
                  {rows.map((row) => (
                    <li key={row.mission_id || row.thread_id} className="flex min-w-0 items-start gap-2 text-[12.5px] leading-snug">
                      <div className="min-w-0 flex-1">
                        <Link href={row.to} className="text-[var(--ink)] underline decoration-[var(--border-strong)] underline-offset-2 [overflow-wrap:anywhere] hover:decoration-current">{row.title}</Link>
                        {row.note && <span className="line-clamp-2 text-[12px] text-[var(--ink-2)] [overflow-wrap:anywhere]">{row.note}</span>}
                      </div>
                      {going && ["doing", "queued"].includes(row.state) && (
                        <Tooltip content={row.state === "doing" ? t`停下这一件，其余照旧` : t`这一件不做了，其余照旧`} side="left">
                          <Button size="sm" variant="ghost" disabled={change.isPending} aria-label={t`不做「${row.title}」`}
                            onClick={() => change.mutate({ action: "drop", mission_id: row.mission_id, thread_id: row.thread_id })}>{t`不做`}</Button>
                        </Tooltip>
                      )}
                    </li>
                  ))}
                </ul>
                {rows[0].state === "ask" && ["going", "ended"].includes(list.state) && (
                  <div className="mt-2 flex flex-wrap items-center gap-1.5 text-[12px] text-[var(--ink-2)]">
                    <span>{t`多久以内的还算？`}</span>
                    {([[31, t`一个月内`], [92, t`三个月内`], [3650, t`全都算`]] as const).map(([days, label]) => (
                      <Button key={days} size="sm" variant="secondary" disabled={change.isPending}
                        onClick={() => change.mutate({ action: "take", days })}>{label}</Button>
                    ))}
                  </div>
                )}
              </section>
            ))}
          </div>
        </details>
      )}
    </Card>
  );
}
