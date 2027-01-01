import { t } from "@lingui/core/macro";
import { ChevronDown } from "lucide-react";
import { useState } from "react";
import type { TimelineAway } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Stack, Text } from "@/components/kit/layout";
import { Mark, Row } from "@/components/kit/parts";
import { Fold } from "@/components/look/Fold";
import { brokeOff, elapsed, forOwner, useWorkStatus } from "@/lib/workStatus";

const TONE = { owner: "warn", failed: "bad", done: "good" } as const;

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
    <Stack className="kit w-full items-center gap-1">
      {items.length ? <Button variant="ghost" size="xs" className="text-muted-foreground" aria-expanded={open} onClick={() => setOpen(!open)}>{words}<ChevronDown className={"transition-transform" + (open ? " rotate-180" : "")} /></Button>
        : <Text size="xs" tone="soft">{words}</Text>}
      <Fold open={open && items.length > 0} part="list" className="w-full">
        <Stack role="list" className="k-next w-full p-1">
          {items.map(({ thread, state, note }, i) => <Row key={thread.id + i} title={thread.title} lead={<Mark tone={TONE[state]} value={state === "done" ? 1 : undefined} />} note={note} time="" to={thread.mission_id ? `/missions/${thread.mission_id}` : `/c/${thread.id}`} hooks={{ "data-away-item": state }} />)}
        </Stack>
      </Fold>
    </Stack>
  );
}
