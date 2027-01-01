import { t } from "@lingui/core/macro";
import { useState } from "react";
import { useLocation } from "wouter";
import type { ProgressSnapshot } from "@/api/client";
import { Go } from "@/components/kit/button";
import { Flex, Stack } from "@/components/kit/layout";
import type { Item } from "@/lib/items";
import { Run, Say, Wait } from "./Dialogs";
import { NextBlock } from "./Next";
import { Reviewed, sayTo, useOne, type Dialogs } from "./One";
import { useSettle } from "./useItemActs";
import type { Waiting } from "./useWaiting";

/** An item opened where it is listed: what comes next, and the way to the rest of it. */
export function ItemHere({ item, data, now, filed, waiting, onLeave }: { item: Item; data?: ProgressSnapshot; now: number; filed: { project?: string; projectID?: string }; waiting: Waiting; onLeave?: () => void }) {
  const { acts, goOn, owner, approve, of, whose } = waiting, it = useOne(item, data, filed, acts.renew), settle = useSettle(item, acts), { mission } = it;
  const [dialog, open] = useState<Dialogs>(), [receipt, registered] = useState(""), [, navigate] = useLocation(), shut = () => open(undefined);
  const page = (tab?: string) => "/missions/" + encodeURIComponent(item.id) + (tab ? "?tab=" + tab : ""), say = sayTo(item, goOn, acts.renew), going = item.state === "doing";
  return (
    <Stack className="gap-1">
      <Reviewed of={mission} disabled={!!it.uncertain || it.busy}>{(review) => (
        <NextBlock item={item} it={it} now={now} owner={owner} approve={approve} whose={whose} mineOf={(row) => of(row) === item.id} settle={settle} goOn={goOn} review={review} open={open} receipt={receipt} go={(tab) => { onLeave?.(); navigate(page(tab)); }} />
      )}</Reviewed>
      <Flex><Go to={page()} className="-ml-2">{t`看这件事的全部`}</Go></Flex>
      {dialog === "say" && item.thread && <Say id={item.id} title={going ? t`补一句话` : t`退回修改`} name={going ? t`要补的话` : t`哪里要改`} note={going ? t`会送到正在做它的那条对话，它接着照新的做。` : t`会送到做它的那条对话，接着改。`} send={(words) => say(words)} onClose={shut} />}
      {mission && dialog === "run" && <Run data={mission} disabled={it.busy || !!it.uncertain} onClose={shut} />}
      {mission && dialog === "wait" && <Wait id={mission.mission.ID} thread={mission.threads[0]?.ID} onClose={shut} onDone={registered} />}
    </Stack>
  );
}
