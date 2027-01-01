import { ChevronRight } from "lucide-react";
import type { ReactNode } from "react";
import { Button as Base } from "@/components/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Flex, Grow, Stack, Text, Title } from "./layout";

/* What stands beside a conversation or a list: parts one under the other, each with its name and at most one button.
   Rows in here have a quiet ground of their own when pointed at, so their words stay on the edge of the names. */
const EDGE = "border-b px-4 last:border-b-0";

/** Always open: what is looked at often. */
export const Part = ({ name, act, children }: { name: string; act?: ReactNode; children?: ReactNode }) => (
  <Stack role="group" aria-label={name} className={`gap-1.5 py-3.5 ${EDGE}`}>
    <Flex className="min-h-6"><Title level={3} className="text-xs font-medium text-muted-foreground">{name}</Title><Grow />{act}</Flex>
    {children}
  </Stack>
);
/** Shut until asked for. The end of its line already says how things stand. */
export const Shut = ({ name, sum, children, start, open, onOpenChange }: { name: string; sum?: ReactNode; children: ReactNode; start?: boolean; open?: boolean; onOpenChange?: (open: boolean) => void }) => (
  <Collapsible className={`group/f py-2.5 ${EDGE}`} defaultOpen={start} open={open} onOpenChange={onOpenChange}>
    <CollapsibleTrigger asChild>
      <Base variant="ghost" size="sm" className="-mx-2 w-[calc(100%+16px)] justify-start px-2! text-xs aria-expanded:bg-transparent">
        <Text size="xs" tone="soft" className="font-medium">{name}</Text><Grow /><Text size="xs" tone="faint" clip className="font-normal tabular-nums">{sum}</Text>
        <ChevronRight className="size-3.5 text-faint transition-transform duration-150 group-data-[state=open]/f:rotate-90" />
      </Base>
    </CollapsibleTrigger>
    <CollapsibleContent className="overflow-hidden [--radix-accordion-content-height:var(--radix-collapsible-content-height)] data-open:animate-accordion-down data-closed:animate-accordion-up motion-reduce:animate-none">
      <Stack className="gap-2 pt-2 pb-1.5">{children}</Stack>
    </CollapsibleContent>
  </Collapsible>
);
/** Rows of a part: their ground reaches past the edge, their words stand on it. */
export const Beside = ({ children, label }: { children: ReactNode; label?: string }) => <Stack role="list" aria-label={label} className="-mx-2">{children}</Stack>;
