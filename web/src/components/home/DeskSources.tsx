import { t } from "@lingui/core/macro";
import { Jump } from "@/components/kit/button";
import { Stack, Text } from "@/components/kit/layout";
import type { DeskMatter } from "@/api/client";

/** Where a note was left, at the reply it is from. */
export const deskPlace = (it: DeskMatter) => "/c/" + it.thread_id + (it.reply ? "?reply=" + encodeURIComponent(it.reply) : "");

/** Every conversation that waits for the same thing, in its own words: to settle the row settles all of these. */
export function DeskSources({ item }: { item: DeskMatter }) {
  if (!item.same) return null;
  return (
    <Stack data-desk-sources className="gap-2 text-xs">
      {[item, ...item.same].map((one) => (
        <Stack key={one.id} data-source={one.thread_id} className="gap-0.5">
          <span><Jump to={deskPlace(one)}>{one.source || t`打开对话`}</Jump></span>
          {one !== item && <Text size="xs" tone="soft" block className="[overflow-wrap:anywhere]">{one.title}</Text>}
        </Stack>
      ))}
      <Text size="xs" tone="faint" block>{t`完成或放下，这几条对话里的一起了结`}</Text>
    </Stack>
  );
}
