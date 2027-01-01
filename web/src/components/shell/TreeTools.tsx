import { t } from "@lingui/core/macro";
import { ListFilter, Search } from "lucide-react";
import { useRef, type ReactNode } from "react";
import { Button, IconButton } from "@/components/kit/button";
import { Pick, type Option } from "@/components/kit/form";
import { Flex } from "@/components/kit/layout";
import { Labeled } from "@/components/kit/page";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";

export interface Choice { name: string; of: Option[]; value: string; onPick: (value: string) => void }

/** How the tree is put together and what it is narrowed to. What is chosen now and then stands in this pane; the four states stay above the list. */
export function TreeTools({ open, onOpenChange, on, only, ways, onFind, fold }: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Something other than usual is chosen */
  on: boolean;
  only: Choice;
  ways: Choice[];
  onFind: () => void;
  fold?: { shut: boolean; onTurn: () => void };
}) {
  const choice = (it: Choice): ReactNode => <Labeled key={it.name} name={it.name}><Pick label={it.name} of={it.of} value={it.value} onChange={it.onPick} /></Labeled>;
  const toFind = useRef(false);
  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverTrigger asChild><IconButton label={t`筛选和分组`} icon={<ListFilter />} hooks={{ "data-on": on ? "" : undefined }} /></PopoverTrigger>
      <PopoverContent align="start" aria-label={t`筛选和分组`} onCloseAutoFocus={(e) => { if (toFind.current) e.preventDefault(); toFind.current = false; }} className="kit flex w-72 max-w-[calc(100vw-24px)] flex-col gap-3 p-3">
        {choice(only)}
        {ways.map(choice)}
        <Flex className="justify-between border-t pt-2.5">
          <Button variant="ghost" className="-ml-2" icon={<Search />} onClick={() => { toFind.current = true; onFind(); }}>{t`在对话里找`}</Button>
          {fold && <Button variant="ghost" className="-mr-2" onClick={fold.onTurn}>{fold.shut ? t`全部展开` : t`全部收起`}</Button>}
        </Flex>
      </PopoverContent>
    </Popover>
  );
}
