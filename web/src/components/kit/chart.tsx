import { t } from "@lingui/core/macro";
import { lazy, Suspense, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { cn } from "cn";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Button } from "./button";

/* One way to draw numbers over time. The colors are in styles/kit.css, checked for both grounds with the validator of the
   dataviz skill. What draws is loaded when the first chart is shown, so no other page waits for it. */
const Plot = lazy(() => import("./plot"));

export type Value = number | null | undefined;
export interface Series {
  label: string;
  /** null where there is no reading. The line breaks there, it never falls to zero. */
  values: Value[];
  /** Which color. It stays with what it stands for, whatever else is shown. 6 is the grey for the rest. */
  slot?: 1 | 2 | 3 | 4 | 5 | 6;
  /** Drawn broken: a second one in a color that is taken */
  dash?: boolean;
  /** What it comes to over the whole time, after its name in the legend */
  sum?: number;
  /** Above this it needs a look: a dashed line with its number */
  limit?: number;
}
export interface ChartProps {
  /** What it shows, read out */
  label: string;
  /** Under each place: a time, a day */
  labels: string[];
  series: Series[];
  unit: string;
  /** Amounts stacked on each other, instead of lines */
  bar?: boolean;
  format?: (n: number) => string;
  tall?: boolean;
  /** The place that is held, and what a press on another one does */
  at?: number;
  onPick?: (at: number) => void;
}
const plain = (n: number) => n.toLocaleString(undefined, { maximumFractionDigits: 2 });
/** A chart: what is chosen above it, its unit, and the same numbers as a table. */
export function Chart({ lead, acts, ...of }: ChartProps & { /** Its name or choices for it alone, before its unit */ lead?: ReactNode; /** What can be done with it, before the table */ acts?: ReactNode }) {
  const { label, labels, series, unit, format = plain, tall, at, onPick } = of;
  const [table, setTable] = useState(false), height = tall ? "h-96 max-md:h-64" : "h-52";
  const some = series.some((s) => s.values.some((v) => v != null)), held = at ?? labels.length - 1;
  const move = (e: KeyboardEvent) => {
    const by = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
    if (!by || !onPick) return;
    e.preventDefault();
    onPick(Math.max(0, Math.min(labels.length - 1, held + by)));
  };
  const plot = <Suspense fallback={null}><Plot {...of} format={format} /></Suspense>;
  return (
    <div className="k-chart flex flex-col gap-2">
      <div className="k-tail flex min-h-7 flex-wrap items-center gap-2">{lead}<span className="text-xs text-muted-foreground">{t`单位：${unit}`}</span><span className="flex-1" />{acts}<Button size="xs" variant="ghost" aria-pressed={table} onClick={() => setTable(!table)}>{table ? t`看图` : t`看表格`}</Button></div>
      {table ? (
        <div className={cn("overflow-auto", height)} tabIndex={0} role="region" aria-label={label}>
          <Table>
            <TableHeader><TableRow><TableHead className="px-0">{t`时间`}</TableHead>{series.map((s) => <TableHead key={s.label} className="pr-0 text-right">{s.label}</TableHead>)}</TableRow></TableHeader>
            <TableBody>{labels.map((x, i) => <TableRow key={i}><TableCell className="px-0 tabular-nums">{x}</TableCell>{series.map((s) => <TableCell key={s.label} className="pr-0 text-right tabular-nums">{s.values[i] == null ? "—" : format(s.values[i]!)}</TableCell>)}</TableRow>)}</TableBody>
          </Table>
        </div>
      ) : !some ? <div className={cn("flex items-center justify-center text-xs text-faint", height)}>{t`这段时间没有读数`}</div>
        : onPick ? <div role="slider" tabIndex={0} aria-label={label} aria-valuemin={0} aria-valuemax={labels.length - 1} aria-valuenow={held} aria-valuetext={labels[held]} onKeyDown={move} className={cn("rounded-md outline-none focus-visible:ring-2 focus-visible:ring-ring", height)}>{plot}</div>
        : <div className={height}>{plot}</div>}
    </div>
  );
}

/** A share of the whole, beside its number. */
export const Meter = ({ value, tone }: { /** 0 to 1 */ value: number; tone?: "warn" | "bad" }) => (
  <span aria-hidden="true" className="block h-1 w-20 overflow-hidden rounded-full bg-fill-2 max-md:w-12"><span className={cn("block h-full rounded-full", tone === "bad" ? "bg-dot-bad" : tone === "warn" ? "bg-dot-warn" : "bg-chart-1")} style={{ width: Math.min(100, Math.max(0, value * 100)) + "%" }} /></span>
);

export interface HeatDay { key: string; /** 0 none to 4 most */ level: 0 | 1 | 2 | 3 | 4; /** The day and its numbers: read out, and shown below while it is pointed at */ words: string }
const HEAT = ["bg-(--skin-heat-0)", "bg-(--skin-heat-1)", "bg-(--skin-heat-2)", "bg-(--skin-heat-3)", "bg-(--skin-heat-4)"];
/** Days as a calendar: a week to a column. One stop for the keyboard, and the arrows go from day to day. */
export function Heat({ label, of, from, week, idle, children }: {
  label: string; of: HeatDay[]; /** The place of the first day in its week, from 0 */ from: number; /** The names of the seven days */ week: string[]; /** Below, while no day is pointed at */ idle: ReactNode; /** Beside it */ children?: ReactNode;
}) {
  const [at, setAt] = useState<number>(), [stop, setStop] = useState(of.length - 1), said = useRef<HTMLParagraphElement>(null);
  const go = (e: KeyboardEvent<HTMLElement>, i: number) => {
    const by = { ArrowUp: -1, ArrowDown: 1, ArrowLeft: -7, ArrowRight: 7 }[e.key];
    if (!by || !of[i + by]) return;
    e.preventDefault();
    (e.currentTarget.parentElement!.children[from + i + by] as HTMLElement).focus();
  };
  return (
    <div className="k-heat flex flex-col gap-3 pt-2">
      <div className="flex items-start justify-between gap-4">
        <div className="flex gap-2">
          <div aria-hidden="true" className="grid grid-rows-7 gap-1 text-[11px] leading-3.5 text-faint">{week.map((w, i) => <span key={w} className="h-3.5">{i % 2 ? "" : w}</span>)}</div>
          <div role="group" aria-label={label} className="grid grid-flow-col grid-rows-7 gap-1">
            {Array.from({ length: from }, (_, i) => <i key={i} className="size-3.5" />)}
            {of.map((day, i) => (
              <button key={day.key} type="button" aria-label={day.words} tabIndex={i === stop ? 0 : -1} onKeyDown={(e) => go(e, i)}
                onMouseEnter={() => setAt(i)} onMouseLeave={() => setAt(undefined)} onFocus={(e) => { setAt(i); setStop(i); if (e.currentTarget.matches(":focus-visible")) said.current?.scrollIntoView({ block: "nearest" }); }} onBlur={() => setAt(undefined)}
                className={cn("size-3.5 rounded-[3px] outline-none hover:ring-1 hover:ring-foreground/60 focus-visible:ring-2 focus-visible:ring-ring", HEAT[day.level])} />
            ))}
          </div>
        </div>
        {children}
      </div>
      <div aria-hidden="true" className="flex items-center gap-1.5 text-xs text-muted-foreground">{t`少`}{HEAT.map((ground) => <i key={ground} className={cn("size-3 rounded-[3px]", ground)} />)}{t`多`}</div>
      {/* Two lines are kept free, so nothing below moves under the pointer. */}
      <p ref={said} aria-live="polite" className="scroll-mb-24 min-h-10 text-xs leading-5 text-muted-foreground tabular-nums">{at === undefined ? idle : of[at]?.words}</p>
    </div>
  );
}
