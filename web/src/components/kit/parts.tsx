import { t } from "@lingui/core/macro";
import { ArrowUpRight, ChevronDown, ChevronRight, CircleCheck, CircleDashed, CircleDot, Ellipsis } from "lucide-react";
import { createContext, Fragment, useContext, type ReactNode } from "react";
import { Link } from "wouter";
import { cn } from "cn";
import { Badge } from "@/components/ui/badge";
import { Button as Base } from "@/components/ui/button";
import { Card, CardContent, CardAction, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { CodeBlock, CodeBlockActions, CodeBlockContent, CodeBlockCopyButton } from "@/components/ui/code-block";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { DropdownMenu, DropdownMenuCheckboxItem, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Empty as EmptyBox, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemMedia, ItemTitle } from "@/components/ui/item";

/* One way to write each thing: a row is an Item, a group is a Collapsible, a fact is a term and its value. */

export type Tone = "warn" | "bad" | "info" | "live" | "calm" | "good" | "faint";
const INK: Record<Tone, string> = { warn: "text-dot-warn", bad: "text-dot-bad", info: "text-dot-live", live: "text-dot-live", calm: "text-muted-foreground", good: "text-dot-ok", faint: "text-muted-foreground opacity-60" };
/** A state in three shapes: a full dot is for the owner to look at (info: when he has the time), a turning ring is at work (filled as far as the standards are met),
 *  a dashed ring has not begun. Done is a check; online and ready are a green dot. */
export function Mark({ tone, value, dashed }: { tone: Tone; value?: number; dashed?: boolean }) {
  const round = 2 * Math.PI * 4, part = !!value && value < 1, ring = (tone === "live" || (tone === "good" && part)) && !dashed;
  return (
    <svg className={cn("k-mark size-3.5 shrink-0", INK[tone], tone === "live" && !dashed && "animate-spin motion-reduce:animate-none")} viewBox="0 0 14 14" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth={ring ? 1.75 : 1.5} strokeLinecap="round" strokeLinejoin="round">
      {dashed ? <circle cx="7" cy="7" r="4" strokeDasharray="1.5 2.69" />
        : tone === "good" && value === 1 ? <path d="M3.5 7.4 6 9.8l4.6-5.2" />
        : ring ? <><circle cx="7" cy="7" r="4" opacity=".28" /><circle cx="7" cy="7" r="4" strokeDasharray={`${round * (value || .25)} ${round}`} transform="rotate(-90 7 7)" /></>
        : <circle cx="7" cy="7" r="3" fill="currentColor" stroke="none" />}
    </svg>
  );
}
/** The mark and its word, without a box around them. */
export const Tag = ({ tone, children, value, dashed }: { tone?: Tone; children: ReactNode; value?: number; dashed?: boolean }) => (
  <Badge variant="outline" className="gap-1 border-0 bg-transparent px-0 font-normal text-inherit">{tone && <Mark tone={tone} value={value} dashed={dashed} />}{children}</Badge>
);
/** An icon at the head of a row. big stands it in a soft square, for two lines of words. */
export const Glyph = ({ children, big }: { children: ReactNode; big?: boolean }) => (
  <span className={cn("k-glyph flex shrink-0 items-center justify-center text-muted-foreground [&_svg]:size-4", big ? "size-9 rounded-md bg-fill" : "size-4")}>{children}</span>
);

export interface MenuEntry {
  label: string;
  onSelect: () => void;
  danger?: boolean;
  disabled?: boolean;
  /** Shown as picked or not, for a choice within the menu. */
  checked?: boolean;
  /** A line above it. */
  divider?: boolean;
  /** Why it cannot be used, or what it does. */
  note?: string;
}
/** Everything that is not worth a button of its own. What deletes something is always in here. */
export function Menu({ items, label, trigger, open, onOpenChange }: { items: (MenuEntry | false | undefined)[]; label?: string; trigger?: ReactNode; open?: boolean; onOpenChange?: (open: boolean) => void }) {
  const name = label ?? t`更多操作`, shown = items.filter((it) => !!it);
  if (!shown.length) return null;
  const words = (it: MenuEntry) => it.note ? <span className="flex flex-col"><span>{it.label}</span><span className="text-xs text-muted-foreground">{it.note}</span></span> : it.label;
  return (
    <DropdownMenu modal={false} open={open} onOpenChange={onOpenChange}>
      <DropdownMenuTrigger asChild>{trigger ?? <Base variant="ghost" size="icon-sm" aria-label={name} title={name}><Ellipsis /></Base>}</DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-auto max-w-80 min-w-40" aria-label={name}>
        {shown.map((it) => (
          <Fragment key={it.label}>
            {it.divider && <DropdownMenuSeparator />}
            {it.checked === undefined
              ? <DropdownMenuItem className="max-md:min-h-10" variant={it.danger ? "destructive" : "default"} disabled={it.disabled} onSelect={it.onSelect}>{words(it)}</DropdownMenuItem>
              : <DropdownMenuCheckboxItem className="max-md:min-h-10" checked={it.checked} disabled={it.disabled} onSelect={it.onSelect}>{words(it)}</DropdownMenuCheckboxItem>}
          </Fragment>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

const UNFOLD = "overflow-hidden [--radix-accordion-content-height:var(--radix-collapsible-content-height)] data-open:animate-accordion-down data-closed:animate-accordion-up motion-reduce:animate-none";
/** A part of a list, with its name and how many are in it. */
export function Group({ name, count, hint, lead, children, shut, open, onOpenChange }: {
  name: ReactNode; count?: number; hint?: string; lead?: ReactNode; children: ReactNode; shut?: boolean; open?: boolean; onOpenChange?: (open: boolean) => void;
}) {
  return (
    <Collapsible defaultOpen={!shut} open={open} onOpenChange={onOpenChange} className="k-group group/g mb-4">
      <CollapsibleTrigger asChild>
        <Base variant="ghost" size="xs" title={hint} className="h-7 w-full justify-start gap-1.5 px-2! aria-expanded:bg-transparent">
          {lead}{name}{count !== undefined && <span className="font-normal tabular-nums text-faint" data-count>{count}</span>}
          <ChevronDown className="ml-auto -rotate-90 opacity-0 transition group-hover/g:opacity-100 group-focus-within/g:opacity-100 group-data-[state=closed]/g:opacity-100 group-data-[state=open]/g:rotate-0" />
        </Base>
      </CollapsibleTrigger>
      <CollapsibleContent className={UNFOLD}>{children}</CollapsibleContent>
    </Collapsible>
  );
}
/** More of the same subject, out of the way until it is asked for. */
export function Fold({ name, note, children, open, onOpenChange, start }: { name: ReactNode; note?: ReactNode; children: ReactNode; open?: boolean; onOpenChange?: (open: boolean) => void; start?: boolean }) {
  return (
    <Collapsible className="group/p" defaultOpen={start} open={open} onOpenChange={onOpenChange}>
      <CollapsibleTrigger asChild>
        <Base variant="ghost" size="sm" className="-ml-2 gap-1.5 aria-expanded:bg-transparent">{name}{note && <span className="text-xs text-faint tabular-nums">{note}</span>}<ChevronRight className="text-faint transition-transform group-data-[state=open]/p:rotate-90" /></Base>
      </CollapsibleTrigger>
      {/* Rows stand 12px out on both sides, and what moves is cut at its edge. */}
      <CollapsibleContent className={cn(UNFOLD, "-mx-3 px-3")}>{children}</CollapsibleContent>
    </Collapsible>
  );
}

const InRows = createContext(false);
/** Rows that share their columns: icon, words, value, action, action, more. So each column has one left and one right edge. */
export const Rows = ({ children, label }: { children: ReactNode; label?: string }) => (
  <InRows value={true}>
    <ItemGroup aria-label={label} className="k-rows grid! grid-cols-[auto_minmax(0,1fr)_repeat(4,auto)] gap-0! -mx-3 w-auto! max-md:grid-cols-[auto_minmax(0,1fr)_auto] *:col-span-full">{children}</ItemGroup>
  </InRows>
);

export interface RowProps {
  title: ReactNode;
  note?: ReactNode;
  lead?: ReactNode;
  /** In a list beside a detail: when, at the end of the first line */
  time?: ReactNode;
  /** In a list beside a detail: at the end of the second line */
  end?: ReactNode;
  value?: ReactNode;
  /** Actions in columns of their own, two at most. The rest goes into the menu. */
  control?: ReactNode[];
  menu?: (MenuEntry | false | undefined)[];
  /** The whole row opens something. */
  onOpen?: () => void;
  /** The whole row is a link to this address, so it can be opened in a new tab. */
  to?: string;
  /** What the row opens, when its title does not say it */
  opens?: string;
  /** It leads to another page. */
  leaves?: boolean;
  current?: boolean;
  /** What it opens stands right under it, and is open or shut. */
  expanded?: boolean;
  /** It stands in something that is the list item already. */
  bare?: boolean;
  /** data-* and id for the row itself */
  hooks?: { id?: string; [data: `data-${string}`]: string | boolean | number | undefined };
}
/** One row. When it opens something the whole of it can be pressed, and its buttons stand above that. */
export function Row({ title, note, lead, time, end, value, control = [], menu, onOpen, to, opens, leaves, current, expanded, bare, hooks }: RowProps) {
  const inRows = useContext(InRows), list = time !== undefined, Go = leaves ? ArrowUpRight : ChevronRight;
  const acts = control.filter(Boolean), more = menu?.some(Boolean), open = !!onOpen || !!to, last = more || (open && inRows && !list), plain = typeof note === "string";
  const hit = cn("k-row-hit min-w-0 cursor-pointer text-left outline-none after:absolute after:inset-0 after:rounded-[inherit] focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset", list && !expanded && "truncate");
  const glyph = (plain || !note) && !!lead && typeof lead === "object" && "type" in lead && lead.type === Glyph;
  return (
    <Item {...hooks} role={bare ? undefined : "listitem"} size="xs" data-current={current || undefined} className={cn("k-row relative",
      inRows ? "grid! grid-cols-subgrid items-center gap-0 rounded-md border-0 px-3 py-2.5" : "mb-px flex-nowrap rounded-md border-0 px-2 py-2",
      open && "hover:bg-fill", current && "bg-fill-2 hover:bg-fill-2", current && !inRows && "max-md:bg-transparent")}>
      {/* An icon stands in the middle of two lines; a small mark beside the first. */}
      {lead && <ItemMedia className={cn("translate-y-0!", (note || end) && !glyph ? "mt-0.5 self-start!" : "self-center!", inRows && "col-start-1 mr-3")}>{lead}</ItemMedia>}
      <ItemContent className={cn("min-w-0 gap-0.5!", inRows && (lead ? "col-start-2" : "col-start-1"), inRows && (!value && !acts.length && !last ? "col-end-[-1]" : "col-end-3"))}>
        <ItemTitle className={cn("line-clamp-none flex w-full max-w-full", inRows ? "font-normal" : "font-medium")}>
          {to ? <Link href={to} aria-label={opens} aria-current={current || undefined} className={cn(hit, "text-inherit no-underline")}>{title}</Link>
            : onOpen ? <button type="button" aria-label={opens} aria-expanded={expanded} aria-current={current || undefined} onClick={onOpen} className={hit}>{title}</button>
            : <span className={cn("min-w-0", list && !expanded && "truncate")}>{title}</span>}
          {time && <span className="ml-auto shrink-0 text-xs font-normal text-faint tabular-nums">{time}</span>}
        </ItemTitle>
        {(note || end) && (plain || !note
          ? <ItemDescription className="line-clamp-none flex w-full items-center gap-5 text-xs"><span className={cn("min-w-0", list ? "truncate" : "line-clamp-3")}>{note}</span>{end && <span className="ml-auto shrink-0 text-faint">{end}</span>}</ItemDescription>
          : <div className="text-xs text-muted-foreground">{note}</div>)}
      </ItemContent>
      {value && <div className={cn("k-val flex shrink-0 items-center gap-2 text-xs text-muted-foreground tabular-nums", inRows && "col-start-3 ml-4 justify-self-end", inRows && !acts.length && !last && "col-end-[-1]")}>{value}</div>}
      {(!!acts.length || last) && (
        <div className={cn("k-acts", inRows ? "contents max-md:flex max-md:items-center max-md:gap-1.5 max-md:[&>:first-child>[data-variant=ghost]]:-ml-2" : "relative z-10 flex items-center gap-1",
          acts.length === 1 && !value ? "max-md:col-start-3 max-md:row-start-1 max-md:ml-3 max-md:justify-self-end" : acts.length ? "max-md:col-span-2 max-md:col-start-2 max-md:mt-2" : "max-md:col-start-3 max-md:row-start-1 max-md:justify-self-end",
          value && !acts.length && !more && "max-md:hidden")}>
          {acts.slice(0, 2).map((act, n) => (
            <div key={n} className={cn("relative z-10 flex items-center justify-end md:*:data-[slot=button]:w-full", inRows && (n ? "md:ml-2" : "md:ml-4"), inRows && (acts.length === 1 || n === 1 ? "md:col-start-5" : "md:col-start-4"))}>{act}</div>
          ))}
          {last && (
            <div className={cn("relative -mr-2 flex w-7 items-center justify-center", inRows && "md:col-start-6 md:ml-1")}>
              {more ? <div className="k-rowmenu relative z-10"><Menu items={menu!} label={typeof title === "string" ? t`${title}，更多操作` : undefined} /></div> : <Go className="k-go size-4 translate-x-1 text-muted-foreground/60" aria-hidden="true" />}
            </div>
          )}
        </div>
      )}
    </Item>
  );
}

/** The one block that waits for the owner: what it is, why, and what they can do about it. */
export function Panel({ title, note, act, children, foot, tone, label, hooks }: { title?: ReactNode; note?: ReactNode; /** One small button across from the title */ act?: ReactNode; children?: ReactNode; foot?: ReactNode; tone?: Tone; /** What it is called when it is read out */ label?: string; hooks?: { [data: `data-${string}`]: string | undefined } }) {
  return (
    <Card size="sm" className="k-next" {...(label && { role: "region", "aria-label": label })} {...hooks}>
      {title && <CardHeader><CardTitle className="flex items-start gap-2">{tone && <span className="flex h-[1lh] items-center"><Mark tone={tone} /></span>}<span className="min-w-0 wrap-anywhere">{title}</span></CardTitle>{note && <CardDescription className={cn("leading-5 wrap-anywhere", tone && "ml-5.5")}>{note}</CardDescription>}{act && <CardAction className="-mt-1 -mr-2 flex">{act}</CardAction>}</CardHeader>}
      {children && <CardContent className={tone && "ml-5.5"}>{children}</CardContent>}
      {foot && <CardFooter className={cn("flex-wrap gap-2 [&>[data-variant=ghost]:first-child]:-ml-2", tone && "ml-5.5")}>{foot}</CardFooter>}
    </Card>
  );
}
/** A command or a piece of raw text, with a button to copy it. */
export const Code = ({ children, label }: { children: string; label?: string }) => (
  <CodeBlock size="sm"><CodeBlockContent wrap aria-label={label} className="data-wrap:wrap-anywhere">{children}</CodeBlockContent><CodeBlockActions><CodeBlockCopyButton value={children} aria-label={t`复制`} /></CodeBlockActions></CodeBlock>
);
/** Terms and their values: in a line, in two columns (wide), or in a narrow pane (col). */
export function Facts({ of, wide, col }: { of: ([string, ReactNode] | false | undefined)[]; wide?: boolean; col?: boolean }) {
  const shown = of.filter((it) => !!it && it[1] !== undefined && it[1] !== null && it[1] !== false && it[1] !== "") as [string, ReactNode][];
  if (!shown.length) return null;
  return wide || col
    ? <dl className={cn("grid", col ? "grid-cols-[72px_1fr] gap-x-3 gap-y-1.5 text-xs leading-5" : "grid-cols-[104px_1fr] gap-x-4 gap-y-2 text-sm")}>{shown.map(([k, v]) => <Fragment key={k}><dt className={col ? "text-faint" : "text-muted-foreground"}>{k}</dt><dd className="min-w-0 break-words">{v}</dd></Fragment>)}</dl>
    : <dl className="flex flex-wrap gap-x-4 gap-y-1 text-xs">{shown.map(([k, v]) => <div key={k} className="flex gap-1.5"><dt className="text-faint">{k}</dt><dd className="text-foreground/80 tabular-nums">{v}</dd></div>)}</dl>;
}
/** Numbers side by side, without boxes. */
export const Stats = ({ of, side }: { /** The last of four stands over a side column of 336px */ side?: boolean; of: { name: string; value: ReactNode; note?: ReactNode; quiet?: boolean }[] }) => (
  <dl className={cn("grid grid-cols-[repeat(auto-fit,minmax(150px,1fr))] gap-x-12 gap-y-5 border-b pb-6 max-md:grid-cols-2", side && "xl:grid-cols-[repeat(3,minmax(0,1fr))_336px]")}>
    {of.map(({ name, value, note, quiet }) => (
      <div key={name} className="flex flex-col gap-1">
        <dt className="text-xs text-muted-foreground">{name}</dt>
        <dd className={cn("flex h-8 items-center tracking-tight tabular-nums", quiet ? "text-xl font-normal text-faint" : "text-2xl font-semibold")}>{value}</dd>
        {note && <dd className="text-xs text-muted-foreground">{note}</dd>}
      </div>
    ))}
  </dl>
);
/** Nothing here yet: what will be, and the first step. */
export const Empty = ({ title, note, icon, action }: { title: ReactNode; note?: ReactNode; icon?: ReactNode; action?: ReactNode }) => (
  <EmptyBox className="border-0 py-16">
    <EmptyHeader>{icon && <EmptyMedia variant="icon">{icon}</EmptyMedia>}<EmptyTitle>{title}</EmptyTitle>{note && <EmptyDescription>{note}</EmptyDescription>}</EmptyHeader>
    {action && <EmptyContent className="flex-row justify-center gap-2">{action}</EmptyContent>}
  </EmptyBox>
);

export type Step = { label: string; state: "done" | "now" | "later"; note?: string };
/** What was planned, and how far it is. */
export function Plan({ title, of }: { title: string; of: Step[] }) {
  const done = of.filter((s) => s.state === "done").length;
  return (
    <Fold name={title} note={`${done} / ${of.length}`} start>
      <ol className="flex flex-col pt-1">
        {of.map((s, n) => (
          <li key={s.label + n} className={cn("relative flex min-h-7 items-center gap-2.5 text-sm", n < of.length - 1 && "before:absolute before:top-[24px] before:left-[6.5px] before:h-2 before:w-px before:bg-input")}>
            <span className="flex size-3.5 shrink-0 items-center justify-center [&_svg]:size-4 [&_svg]:shrink-0">{s.state === "done" ? <CircleCheck className="text-ok" /> : s.state === "now" ? <CircleDot className="text-live" /> : <CircleDashed className="text-faint" />}</span>
            <span className={cn("min-w-0", s.state === "later" && "text-muted-foreground")}>{s.label}</span>{s.note && <span className="text-xs text-faint">{s.note}</span>}
          </li>
        ))}
      </ol>
    </Fold>
  );
}
