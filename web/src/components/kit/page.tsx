import { t } from "@lingui/core/macro";
import { ChevronDown, ChevronLeft, ChevronUp, ListFilter } from "lucide-react";
import { createContext, useContext, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { useLocation, useSearch } from "wouter";
import { cn } from "cn";
import { usePhone } from "@/components/look/Look";
import { Button as Base } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@/components/ui/resizable";
import { Separator } from "@/components/ui/separator";
import { Tabs as Radix, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Flex, Grow, Stack, Text, Title } from "./layout";
import { Menu, Rows, type MenuEntry } from "./parts";

/* One frame for every page. A page with a list has its name, its views and its search at the head of the list, and the whole
   pane beside it belongs to what is open. A page without one has a head and a column. Each pane has one left and one right
   edge, and everything in it stands on them. */

/** The column of a page: 720px of content in the middle of its pane. */
const COLUMN = "k-column mx-auto w-full max-w-[784px] px-8 max-md:px-4", WIDE = "max-w-[1280px]";

/** What is open is in the address, so it can be linked to and the back button works. One of `of`, or the first of them. */
export function useView<T extends string>(key: string, of: readonly T[]) {
  const search = useSearch(), [path, navigate] = useLocation(), asked = new URLSearchParams(search).get(key) as T;
  const turn = (to: T, also: Record<string, string | null> = {}) => {
    const next = new URLSearchParams(search);
    for (const [k, v] of Object.entries({ ...also, [key]: to === of[0] ? null : to })) if (v === null) next.delete(k); else next.set(k, v);
    navigate(path + (next.size ? "?" + next : ""), { replace: true });
  };
  return [of.includes(asked) ? asked : of[0]!, turn] as const;
}

export interface View { id: string; name: string; /** How many, or how many of how many */ n?: number | string }
const Count = ({ n }: { n?: number | string }) => n ? <Text size="xs" tone="faint" className="font-normal tabular-nums">{n}</Text> : null;
const Head = createContext<ReactNode>(null), Slot = createContext<HTMLElement | null>(null);

export function Page({ name, views, view, onView, act, menu, pane, wide, children }: {
  name: string;
  views?: View[]; view?: string; onView?: (id: string) => void;
  /** What is done most often here. One button. */
  act?: ReactNode;
  menu?: (MenuEntry | false | undefined)[];
  /** It has a list: the head stands on it */
  pane?: boolean;
  /** Tables and charts need more than the column */
  wide?: boolean;
  children: ReactNode;
}) {
  const more = menu && <Menu items={menu} label={t`${name}，更多操作`} />;
  const tabs = views && (
    <TabsList variant="line" aria-label={t`${name}的视图`} className={cn("h-9! shrink-0 gap-0 p-0 no-scrollbar max-md:justify-start max-md:overflow-x-auto", pane ? "k-tabline mb-1 w-full! justify-start! px-4" : "h-12! md:ml-4 max-md:order-last max-md:mb-1.5 max-md:h-9! max-md:w-full")}>
      {views.map((v) => <TabsTrigger key={v.id} value={v.id} className="h-full flex-none">{v.name}<Count n={v.n} /></TabsTrigger>)}
    </TabsList>
  );
  const head = pane
    ? <Stack as="header" className="k-head-bar shrink-0"><Flex className="k-tail h-12 gap-1 px-4"><Title level={1} className="text-[15px]">{name}</Title><Grow />{act}{more}</Flex>{tabs}</Stack>
    : (
      <Stack as="header" className={cn("k-head-bar k-over-scroll shrink-0", views && "k-tabline max-md:pt-1.5")}>
        <Flex className={cn(COLUMN, wide && WIDE, "k-tail min-h-12 gap-1 max-md:flex-wrap")}>
          <Title level={1} className="text-[15px] max-md:leading-9">{name}</Title>{tabs && <Separator orientation="vertical" className="ml-4 h-3.5! self-center! max-md:hidden" />}{tabs}<Grow />{act}{more}
        </Flex>
      </Stack>
    );
  const box = "k-page kit flex h-full min-h-0 flex-1 flex-col gap-0! bg-background text-sm text-foreground";
  const body = <Head value={pane ? head : null}>{!pane && head}{children}</Head>;
  return views
    ? <Radix asChild value={view} onValueChange={onView}><Stack as="section" className={box} aria-label={name}><TabsContent value={view!} className="flex min-h-0 flex-1 flex-col">{body}</TabsContent></Stack></Radix>
    : <Stack as="section" className={box} aria-label={name}>{body}</Stack>;
}
/** The body of a page without a list. */
export const Column = ({ children, wide }: { children: ReactNode; wide?: boolean }) => (
  <Stack className="k-scroll-pane flex-1 overflow-auto"><Stack className={cn(COLUMN, wide && WIDE, "gap-8 pt-6 pb-16 max-md:pb-28")}>{children}</Stack></Stack>
);
/** Search and filters. In a pane they stand above its list, else under the head of the page. */
export const Tools = ({ children, pane }: { children: ReactNode; pane?: boolean }) => (
  pane
    ? <Flex className="shrink-0 no-scrollbar flex-wrap gap-1.5 px-2 pt-1.5 pb-2 max-md:px-4">{children}</Flex>
    : <Stack className="k-over-scroll shrink-0"><Flex className={cn(COLUMN, WIDE, "k-tail no-scrollbar pt-3 pb-2 *:shrink-0 max-md:overflow-x-auto md:flex-wrap")}>{children}</Flex></Stack>
);
/** One button for all filters. When some are on it says how many. */
export const Filter = ({ n, children, onClear }: { n?: number; children: ReactNode; onClear?: () => void }) => (
  <Popover>
    <PopoverTrigger asChild><Base size="sm" variant={n ? "outline" : "ghost"}><ListFilter />{t`筛选`}<Count n={n} /></Base></PopoverTrigger>
    <PopoverContent align="end" className="kit flex w-64 flex-col gap-3 p-3">{children}{!!n && onClear && <Base size="sm" variant="ghost" className="self-start -ml-2" onClick={onClear}>{t`清除筛选`}</Base>}</PopoverContent>
  </Popover>
);
export const Labeled = ({ name, children }: { name: string; children: ReactNode }) => <Flex className="justify-between"><Text size="xs" tone="soft" className="shrink-0">{name}</Text>{children}</Flex>;

/** A list on the left and what is open on the right, with a line between them that can be dragged. On the phone first one, then the other. */
export function Split({ list, tools, detail, open, onBack, back, slim }: { list: ReactNode; tools?: ReactNode; detail: ReactNode; /** One is open, and not just shown because nothing else is */ open: boolean; onBack: () => void; /** The way back on the phone */ back: string; slim?: boolean }) {
  const phone = usePhone(), [slot, setSlot] = useState<HTMLElement | null>(null), head = useContext(Head);
  if (phone) {
    return open
      ? (
        <Stack className="k-detail k-fade flex-1 overflow-auto">
          <Flex className="sticky top-0 z-20 h-11 shrink-0 bg-background px-2"><Base variant="ghost" size="sm" onClick={onBack}><ChevronLeft />{back}</Base><Grow /><Flex ref={setSlot} className="k-tail gap-1 pr-2" /></Flex>
          <Slot value={slot}>{detail}</Slot>
        </Stack>
      )
      : <><Stack className="shrink-0">{head}{tools}</Stack><Stack className="k-list k-fade flex-1 overflow-auto px-2 pb-24">{list}</Stack></>;
  }
  return (
    <ResizablePanelGroup className="min-h-0 flex-1" orientation="horizontal">
      <ResizablePanel defaultSize={slim ? "240px" : "372px"} minSize="220px" maxSize="50%" groupResizeBehavior="preserve-pixel-size">
        <Stack className="h-full bg-pane">{head}{tools}<Stack className="k-list min-h-0 flex-1 overflow-auto px-2 pb-4">{list}</Stack></Stack>
      </ResizablePanel>
      <ResizableHandle className="bg-transparent" aria-label={t`调整清单的宽度`} />
      <ResizablePanel><Stack className="k-detail k-scroll-pane h-full overflow-auto">{detail}</Stack></ResizablePanel>
    </ResizablePanelGroup>
  );
}
/** What is open: its name and its actions stay at the top while the rest scrolls. */
export function Detail({ title, facts, acts, nav, children }: { title: ReactNode; facts?: ReactNode; acts?: ReactNode; /** Which of how many, and the one before and after */ nav?: ReactNode; children: ReactNode }) {
  const phone = usePhone(), slot = useContext(Slot), name = (className?: string) => <Title className={cn("text-xl/7 font-semibold tracking-tight text-pretty", className)}>{title}</Title>;
  return (
    <>
      {!phone && <Stack className="sticky top-0 z-20 min-h-12 shrink-0 justify-center bg-background"><Flex className={cn(COLUMN, "gap-4 py-2")}>{name("min-w-0 flex-1")}{(acts || nav) && <Flex className="k-tail shrink-0 gap-1">{acts}{nav}</Flex>}</Flex></Stack>}
      <Stack as="article" className={cn(COLUMN, "shrink-0 gap-5 pb-16 duration-150 animate-in fade-in-0 motion-reduce:animate-none max-md:pt-1 max-md:pb-28")}>
        {(phone || facts) && <Stack className="k-facts gap-1.5">{phone && name()}{facts}</Stack>}
        {phone && slot && createPortal(<>{nav}{acts}</>, slot)}
        {children}
      </Stack>
    </>
  );
}
export const Pager = ({ at, of, onPrev, onNext }: { at: number; of: number; onPrev?: () => void; onNext?: () => void }) => (
  <>
    {at > 0 && <Text size="xs" tone="soft" className="mr-1 tabular-nums">{at} / {of}</Text>}
    <Base size="icon-sm" variant="ghost" aria-label={t`上一件`} disabled={!onPrev} onClick={onPrev}><ChevronUp /></Base>
    <Base size="icon-sm" variant="ghost" aria-label={t`下一件`} disabled={!onNext} onClick={onNext}><ChevronDown /></Base>
  </>
);
/** The parts of what is open. */
export const Tabs = ({ name, value, onChange, of, end, children }: { name: string; value: string; onChange: (value: string) => void; of: View[]; end?: ReactNode; children: ReactNode }) => (
  <Radix value={value} onValueChange={onChange} className="gap-0">
    <Flex className="k-tabline k-tail">
      <Stack className="k-slide flex-1 overflow-x-auto no-scrollbar"><TabsList variant="line" aria-label={name} className="h-9! gap-0 p-0">{of.map((v) => <TabsTrigger key={v.id} value={v.id} className="h-full flex-none">{v.name}<Count n={v.n} /></TabsTrigger>)}</TabsList></Stack>{end}
    </Flex>
    <TabsContent value={value}><Stack className="gap-8 pt-5 duration-150 animate-in fade-in-0 motion-reduce:animate-none">{children}</Stack></TabsContent>
  </Radix>
);
/** A subject within the page: its name, a word about it, what can be done with all of it, and its rows (bare: anything else). */
export const Sec = ({ name, note, acts, children, bare, id }: { name: ReactNode; note?: ReactNode; acts?: ReactNode; children?: ReactNode; bare?: boolean; id?: string }) => (
  <Stack as="section" className="k-sec shrink-0 gap-1" {...(id ? { id } : {})} {...(typeof name === "string" ? { "aria-label": name } : {})}>
    <Flex wrap className="k-tail min-h-7 gap-x-2.5"><Title level={3}>{name}</Title>{note && <Text size="xs" tone="faint">{note}</Text>}{acts && <Flex className="k-tail ml-auto">{acts}</Flex>}</Flex>
    {children && (bare ? children : <Rows label={typeof name === "string" ? name : undefined}>{children}</Rows>)}
  </Stack>
);
/** Something about the whole page that the owner has to know: paused, lost, limited. */
export const Notice = ({ tone = "warn", title, children, act, ...hooks }: { tone?: "warn" | "bad" | "calm"; title?: ReactNode; children?: ReactNode; act?: ReactNode; [data: `data-${string}`]: string | boolean | undefined }) => (
  <Flex role={tone === "bad" ? "alert" : tone === "warn" ? "status" : undefined} {...hooks} className="items-start gap-3 max-md:flex-wrap rounded-[10px] bg-raise px-4 py-3">
    <span className={cn("mt-[7px] size-2 shrink-0 rounded-full", tone === "warn" ? "bg-dot-warn" : tone === "bad" ? "bg-dot-bad" : "bg-muted-foreground/60")} />
    <Stack className="flex-1 gap-0.5">{title && <Text strong>{title}</Text>}{children && <Text size="xs" tone="soft" className="leading-5">{children}</Text>}</Stack>{act}
  </Flex>
);
/** What was typed is not kept yet. It stays in view at the foot of the pane until it is, or is thrown away. */
export const SaveBar = ({ children, note, tone }: { children?: ReactNode; note: ReactNode; tone?: "bad" }) => (
  <Flex wrap className="k-save sticky bottom-4 z-20 rounded-[10px] bg-raise py-2 pr-2 pl-4 shadow-[0_0_0_1px_var(--sc-border),0_8px_24px_rgb(0_0_0/18%)] duration-150 animate-in fade-in-0 slide-in-from-bottom-2 motion-reduce:animate-none max-md:bottom-24">
    <Text size="xs" tone={tone ?? "soft"} role={tone ? "alert" : "status"} className="min-w-0 flex-1 basis-52 leading-5">{note}</Text><Flex className="ml-auto">{children}</Flex>
  </Flex>
);
