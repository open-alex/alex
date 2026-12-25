import { t } from "@lingui/core/macro";
import { Check, ChevronDown, ChevronUp, Stamp, X } from "lucide-react";
import { useState } from "react";
import { Link } from "wouter";
import type { TimelineAway } from "@/api/client";
import { elapsed } from "@/lib/workStatus";

const icons = { owner: [Stamp, "text-[var(--attention-fg)]"], failed: [X, "text-[var(--danger-fg)]"], done: [Check, "text-[var(--success-fg)]"] } as const;

export const awayWords = (away: TimelineAway) => {
  const counts = [away.done && t`做完 ${away.done} 件`, away.failed && t`没做完 ${away.failed} 件`, away.owner && t`等你 ${away.owner} 件`].filter(Boolean).join(t`，`);
  return t`你离开的 ${elapsed(away.from, Date.parse(away.to))}：${counts}`;
};

/** 回来先看到的一行：离开多久，做完、没做完、等你各几件，点开是清单。 */
export function AwayLine({ away }: { away: TimelineAway }) {
  const [open, setOpen] = useState(false);
  const Icon = open ? ChevronUp : ChevronDown;
  return (
    <section data-away aria-label={t`你离开的时候`} className="flex flex-col items-center gap-2.5 py-1">
      <div className="flex w-full items-center justify-center gap-3">
        <span className="h-px flex-1 bg-[var(--hairline)] max-md:hidden" />
        <button type="button" aria-expanded={open} onClick={() => setOpen(!open)}
          className="inline-flex min-h-7 max-w-[86%] items-center gap-1.5 rounded-full border border-[var(--border)] bg-[var(--card)] px-3 py-1 text-[12px] tabular-nums max-md:max-w-full max-md:px-2.5 font-medium text-[var(--ink)] transition-colors hover:bg-[var(--fill)] pointer-coarse:min-h-10">
          {awayWords(away)}
          <Icon className="size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
        </button>
        <span className="h-px flex-1 bg-[var(--hairline)] max-md:hidden" />
      </div>
      {open && (
        <ul className="alex-fade-in m-0 w-full max-w-[600px] list-none divide-y divide-[var(--hairline)] rounded-[12px] border border-[var(--border)] bg-[var(--card)] px-3.5 py-1">
          {away.items.map(({ thread, state, note }, i) => {
            const [Mark, tone] = icons[state];
            return (
              <li key={thread.id + i} data-away-item={state}>
                <Link href={thread.mission_id ? `/missions/${thread.mission_id}` : `/c/${thread.id}`} className="flex min-w-0 items-center gap-2.5 py-2 text-[12.5px] text-[var(--ink)] no-underline hover:underline">
                  <Mark className={"size-3.5 shrink-0 " + tone} strokeWidth={2} aria-hidden />
                  <span className="min-w-0 flex-1 truncate">{thread.title}</span>
                  <span className="max-w-[45%] shrink-0 truncate text-[11.5px] text-[var(--ink-3)]">{note}</span>
                </Link>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
