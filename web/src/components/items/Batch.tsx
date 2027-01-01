import { t } from "@lingui/core/macro";
import { useState } from "react";
import type { ProgressSnapshot } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Checkbox } from "@/components/kit/form";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { toast } from "@/components/shell/Toast";
import type { Item } from "@/lib/items";
import { can, didAct, useItemActs, type ItemAct } from "@/components/items/useItemActs";
import type { Picking } from "./ItemList";

/** What is done with all that is ticked. Each button takes those it can do something to, and says how many when that is not all. */
export function BatchBar({ items, picked, data, pick, onLeave, onLeft }: { items: Item[]; picked: Item[]; data?: ProgressSnapshot; pick: Picking; onLeave: () => void; /** The ones that did not go through stay ticked */ onLeft: (items: Item[]) => void }) {
  const acts = useItemActs(data), [errors, setErrors] = useState<string[]>([]), [doing, setDoing] = useState<ItemAct>();
  const go = async (act: ItemAct) => {
    const fit = picked.filter((it) => can(it, act));
    setDoing(act); setErrors([]);
    const failed = await acts.run(fit, act);
    setDoing(undefined);
    setErrors(failed.map(({ it, why }) => it.title + " · " + why));
    const done = fit.length - failed.length;
    if (done) toast(didAct(act, done, fit.find((it) => !failed.some((f) => f.it === it))!.title));
    onLeft([...failed.map((f) => f.it), ...picked.filter((it) => !fit.includes(it))]);
  };
  const names: [ItemAct, string][] = [["complete", t`完成`], ["continue", t`继续`], ["shelve", t`放下`], ["archive", t`归档`]];
  const all = items.length > 0 && items.every(pick.has);
  return (
    <Stack data-batch className="w-full gap-1.5 px-2 pt-1">
      <Flex>
        <Checkbox label={t`全选这里的`} checked={all} some={picked.length > 0} disabled={acts.busy || !items.length} onChange={(on) => pick.turn(items, on)} />
        <Text size="xs">{t`全选 ${items.length} 件`}</Text><Text size="xs" tone="soft" role="status">{t`已选 ${picked.length} 件`}</Text><Grow /><Button size="xs" variant="ghost" disabled={acts.busy} onClick={onLeave}>{t`退出`}</Button>
      </Flex>
      <Flex className="gap-1">
        {names.map(([act, name]) => {
          const n = picked.filter((it) => can(it, act)).length;
          return <Button key={act} className="flex-1" disabled={!n || acts.busy} loading={doing === act} onClick={() => void go(act)}>{n && n < picked.length ? `${name} ${n}` : name}</Button>;
        })}
      </Flex>
      {errors.map((error, i) => <Text key={i} size="xs" tone="bad" role="alert" block>{error}</Text>)}
    </Stack>
  );
}
