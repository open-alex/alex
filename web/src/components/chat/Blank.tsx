import type { ReactNode } from "react";
import { Stack, Text, Title } from "@/components/kit/layout";
import { Row } from "@/components/kit/parts";

export interface Start { title: string; note?: string; icon?: ReactNode; to?: string; onOpen?: () => void }
/** 还没有话的地方：能做什么，和几种开头。字和输入框里的字从同一条线起。 */
export const Blank = ({ title, note, starts = [] }: { title: string; note: string; starts?: Start[] }) => (
  <Stack className="kit companion-empty-chat w-full gap-4" data-blank>
    <Stack className="gap-1">
      <Title className="text-[22px]/8 tracking-tight">{title}</Title>
      <Text block tone="soft" className="leading-6">{note}</Text>
    </Stack>
    {!!starts.length && <Stack role="list" className="-mx-2">
      {starts.map(({ title, note, icon, to, onOpen }) => <Row key={to ?? title} title={title} note={note} lead={<Text tone="faint" className="[&_svg]:size-4">{icon}</Text>} to={to} onOpen={onOpen} />)}
    </Stack>}
  </Stack>
);
