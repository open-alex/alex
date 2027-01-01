import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "wouter";
import { api, type Handover, type HandoverRow } from "@/api/client";
import { Icon } from "@/components/look/Icon";
import { Button } from "@/components/kit/button";

// Keep a date together even when it falls at the end of a line.
function withDates(text: string) {
  return text.split(/(\d{4}[-/]\d{1,2}[-/]\d{1,2})/).map((part, i) =>
    i % 2 ? <span className="whitespace-nowrap" key={i}>{part}</span> : part);
}

const dots: Record<string, string> = { doing: "run", confirm: "wait", answered: "wait", owner: "wait", ask: "wait", failed: "bad", unknown: "bad" };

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
    <section className="companion-panel-card hm-card" aria-label={title} data-handover={list.state}>
      <div className="companion-panel-card-head">
        <div className="companion-orow-copy">
          <h3 className="companion-panel-card-title">{title}</h3>
          {list.moved_to ? <Link href={"/c/" + list.moved_to.id} className="hm-to">{list.moved_to.title}</Link>
            : list.note && !over && <p role="status" className="hm-sub num">{list.note}</p>}
        </div>
        {going && <Button variant="ghost" size="xs" className="hm-stop" disabled={stopping} onClick={onStop}><Icon name="stop" className="xs" /><span>{t`停止`}</span></Button>}
      </div>
      {groups.length > 0 && (
        <details className="hm-hand" open={over || !repeated}>
          <summary>
            <Icon name="chev" className="xs chv" />
            {groups.map(([first, ...more]) => (
              <span key={first.state}><i className="companion-panel-dot" data-s={dots[first.state] ?? ""} />{first.label || t`共`} <b className="num">{more.length + 1}</b></span>
            ))}
          </summary>
          {groups.map((rows) => (
            <section key={rows[0].state} aria-label={rows[0].label} data-handover-group={rows[0].state}>
              {groups.length > 1 && <h4 className="hm-sub">{rows[0].label}</h4>}
              <ul>
                {rows.map((row) => (
                  <li key={row.mission_id || row.thread_id}>
                    <span className="companion-orow-copy">
                      <Link href={row.to} className="hm-to hm-soft">{withDates(row.title)}</Link>
                      {row.note && <span className="hm-sub">{withDates(row.note)}</span>}
                    </span>
                    {going && ["doing", "queued"].includes(row.state) && (
                      <Button variant="ghost" size="xs" disabled={change.isPending} aria-label={t`不做「${row.title}」`} title={row.state === "doing" ? t`停下这一件，其余照旧` : t`这一件不做了，其余照旧`}
                        onClick={() => change.mutate({ action: "drop", mission_id: row.mission_id, thread_id: row.thread_id })}>{t`不做`}</Button>
                    )}
                  </li>
                ))}
              </ul>
              {rows[0].state === "ask" && ["going", "ended"].includes(list.state) && (
                <p className="hm-acts">
                  <span className="hm-sub">{t`多久以内的还算？`}</span>
                  {([[31, t`一个月内`], [92, t`三个月内`], [3650, t`全都算`]] as const).map(([days, label]) => (
                    <Button key={days} size="xs" disabled={change.isPending} onClick={() => change.mutate({ action: "take", days })}>{label}</Button>
                  ))}
                </p>
              )}
            </section>
          ))}
        </details>
      )}
    </section>
  );
}
