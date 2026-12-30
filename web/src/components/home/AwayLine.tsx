import { t } from "@lingui/core/macro";
import { useState } from "react";
import { Link } from "wouter";
import type { TimelineAway } from "@/api/client";
import { Fold } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { brokeOff, elapsed, forOwner, useWorkStatus } from "@/lib/workStatus";

const icons = { owner: ["shield", "attention"], failed: ["x", "error"], done: ["check", "ok"] } as const;

/**
 * 离开的那一段里做完几件、等他几件。等他的只数现在还等着的，和右边「等你」是同一份，办完一件这里也少一件。
 * 进度还没读到时，照他回来那一刻记下的写。
 */
export function useAwayWords(away?: TimelineAway) {
  const { data } = useWorkStatus();
  if (!away) return { words: "", items: [] };
  const came = (at: string) => Date.parse(at) > Date.parse(away.from) && Date.parse(at) <= Date.parse(away.to);
  const open = data && forOwner(data).filter((item) => came(item.since));
  if (data?.desk) {
    const recent = data.desk.filter((item) => came(item.since));
    const waits = recent.filter((item) => item.state === "owner").length;
    const failed = recent.filter((item) => item.state === "failed");
    const counts = [away.done > 0 && t`做完 ${away.done} 件`, waits > 0 && t`等你 ${waits} 件`, failed.length > 0 && t`失败 ${failed.length}`].filter(Boolean).join(t`，`) || t`等你的都处理了`;
    return {
      words: t`你离开的 ${elapsed(away.from, Date.parse(away.to))}：${counts}`,
      items: away.items.filter(({ thread, state }) => state === "done" || recent.some((item) => item.state === state && (thread.mission_id ? item.mission_id === thread.mission_id : item.thread_id === thread.id))),
    };
  }
  const began = away.owner + away.failed, waits = open?.length ?? began, broken = open?.filter(brokeOff).length ?? away.failed;
  const waiting = !waits ? began > 0 && t`等你的都处理了` : !broken ? t`等你 ${waits} 件` : waits === 1 ? t`等你 1 件，没做完` : t`等你 ${waits} 件，其中 ${broken} 件没做完`;
  const counts = [away.done > 0 && t`做完 ${away.done} 件`, waiting].filter(Boolean).join(t`，`);
  return {
    words: t`你离开的 ${elapsed(away.from, Date.parse(away.to))}：${counts}`,
    items: away.items.filter(({ thread, state }) => state === "done" || !open || open.some((item) => (thread.mission_id ? item.mission_id === thread.mission_id : item.thread_id === thread.id))),
  };
}

/** 回来先看到的一行：离开多久，做完几件、等你几件，点开是清单。 */
export function AwayLine({ away }: { away: TimelineAway }) {
  const [open, setOpen] = useState(false);
  const { words, items } = useAwayWords(away);
  return (
    <>
      <div className="companion-stream-pager">
        <div className="companion-stream-pager-rail">
          {items.length ? <button type="button" className="companion-stream-pager-pill" aria-expanded={open} onClick={() => setOpen(!open)}><span>{words}</span><Icon name="down" className="xs" /></button>
            : <span className="companion-stream-pager-pill">{words}</span>}
        </div>
      </div>
      <Fold open={open && items.length > 0} part="list">
        <div className="hm-awaylist companion-panel-card">
          {items.map(({ thread, state, note }, i) => (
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
