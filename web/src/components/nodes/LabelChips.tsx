import { Flex, Text } from "@/components/kit/layout";
import { Badge } from "@/components/ui/badge";
import type { Label } from "./labels";

/** 设备的标签，一个一块，放不下就换行。他自己写的字深一些，其中名称退后、值在前。 */
export function LabelChips({ of, ...hooks }: { of: Label[]; [data: `data-${string}`]: unknown }) {
  return <Flex wrap className="gap-1 pt-[3px]" {...hooks}>{of.map(({ id, key, word, own }) => {
    const named = word.startsWith(key + "=");
    return <Badge key={id} variant="secondary" data-label={id} title={word} className="h-[18px] max-w-full rounded-[4px] bg-fill-2 px-1.5 py-0 font-normal">
      <Text size="xs" tone={own ? "ink" : "soft"} clip className="text-[11px]">{named && <Text size="xs" tone="soft" className="text-[11px]">{key}=</Text>}{named ? word.slice(key.length + 1) : word}</Text>
    </Badge>;
  })}</Flex>;
}
