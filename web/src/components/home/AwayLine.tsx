import { t } from "@lingui/core/macro";
import { useState } from "react";
import { Link } from "wouter";
import type { TimelineAway } from "@/api/client";
import { Fold } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { elapsed } from "@/lib/workStatus";

const icons = { owner: ["shield", "attention"], failed: ["x", "error"], done: ["check", "ok"] } as const;

export const awayWords = (away: TimelineAway) => {
  const counts = [away.done && t`做完 ${away.done} 件`, away.failed && t`没做完 ${away.failed} 件`, away.owner && t`等你 ${away.owner} 件`].filter(Boolean).join(t`，`);
  return t`你离开的 ${elapsed(away.from, Date.parse(away.to))}：${counts}`;
};

/** 回来先看到的一行：离开多久，做完、没做完、等你各几件，点开是清单。 */
export function AwayLine({ away }: { away: TimelineAway }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <div className="companion-stream-pager">
        <div className="companion-stream-pager-rail">
          <button type="button" className="companion-stream-pager-pill" aria-expanded={open} onClick={() => setOpen(!open)}><span>{awayWords(away)}</span><Icon name="down" className="xs" /></button>
        </div>
      </div>
      <Fold open={open} part="list">
        <div className="hm-awaylist companion-panel-card">
          {away.items.map(({ thread, state, note }, i) => (
            <div key={thread.id + i} className="companion-orow" data-away-item={state}>
              <Link className="companion-orow-main" href={thread.mission_id ? `/missions/${thread.mission_id}` : `/c/${thread.id}`}>
                <span className="companion-orow-ic" data-tone={icons[state][1]}><Icon name={icons[state][0]} /></span>
                <span className="companion-orow-copy"><span className="companion-orow-title ell">{thread.title}</span></span>
                <span className="companion-orow-meta">{note}</span>
              </Link>
            </div>
          ))}
        </div>
      </Fold>
    </>
  );
}
