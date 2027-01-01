import { t } from "@lingui/core/macro";
import { Go } from "@/components/kit/button";
import { Flex, Text } from "@/components/kit/layout";
import { Detail, Pager } from "@/components/kit/page";
import { Facts, Panel } from "@/components/kit/parts";
import type { Item } from "@/lib/items";
import { itemLine } from "@/lib/itemWords";
import type { Items } from "@/lib/useItems";
import { clockTime } from "@/lib/workStatus";
import { StateTag } from "./ItemList";

export function One({ item: it, all, project, at, of, onPrev, onNext }: { item: Item; all: Items; project?: string; projectID?: string; at: number; of: number; onPrev?: () => void; onNext?: () => void }) {
  return (
    <Detail title={it.title} nav={<Pager at={at} of={of} onPrev={onPrev} onNext={onNext} />}
      facts={<Flex wrap className="gap-x-3 text-xs"><StateTag state={it.state} /><Facts of={[[t`项目`, project], [t`更新`, it.at && clockTime(it.at)]]} /></Flex>}>
      <Panel title={itemLine(it, all.data) || it.title} foot={<>{it.results[0] && <Go variant="secondary" to={"/results/" + it.results[0].id}>{t`看成果`}</Go>}{it.thread && <Go to={"/c/" + it.thread}>{t`看对话`}</Go>}</>} />
      {it.unsaid && <Text size="xs" tone="faint">{t`没有单独确认`}</Text>}
    </Detail>
  );
}
