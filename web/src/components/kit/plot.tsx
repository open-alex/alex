import { t } from "@lingui/core/macro";
import { useId, type MouseEvent, type ReactElement } from "react";
import { Area, AreaChart, Bar, BarChart, CartesianGrid, Rectangle, ReferenceLine, XAxis, YAxis, type BarShapeProps } from "recharts";
import { ChartContainer, ChartLegend, ChartLegendContent, ChartTooltip, ChartTooltipContent } from "@/components/ui/chart";
import type { ChartProps } from "./chart";

/* What kit/chart draws with. Only it imports this, and only when a chart is shown. */
type Point = { x?: number | string; y?: number | string; payload?: { value: number } };
const short = (n: number) => n.toLocaleString(undefined, { maximumFractionDigits: 2 });
/** The numbers stand on the left edge, under the title and the unit. */
const Left = ({ y, payload }: Point) => <text x={0} y={y} dy="0.355em" textAnchor="start" className="recharts-cartesian-axis-tick-value">{payload && short(payload.value)}</text>;

/** Round numbers from zero to just above the highest, three or four of them. */
function ticks(top: number) {
  const rough = (top || 1) / 3, ten = 10 ** Math.floor(Math.log10(rough)), step = [1, 2, 2.5, 5, 10].find((n) => n * ten >= rough)! * ten;
  return Array.from({ length: Math.ceil((top || 1) / step) + 1 }, (_, i) => Number((i * step).toPrecision(6)));
}
/** One amount in a stack: two pixels of ground between it and what it stands on, and never too small to be seen. */
const Part = ({ x = 0, y = 0, width = 0, height = 0, fill, background, thin }: Partial<BarShapeProps> & { thin?: boolean }) => {
  if (!(Number(height) > 0)) return <g />;
  const low = Number(y) + Number(height), base = background ? Number(background.y) + Number(background.height) : low, on = base - low > 1;
  const tall = Math.max(1.5, Number(height) - (on ? thin ? 1 : 2 : 0)), edge = thin ? 1 : 3;
  return <Rectangle x={Number(x)} y={on ? Number(y) : low - tall} width={Number(width)} height={tall} fill={fill} radius={tall > 4 ? [edge, edge, on ? edge : 0, on ? edge : 0] : 0} />;
};

export default function Plot({ label, labels, series, unit, bar, format, tall, at, onPick }: ChartProps & { format: (n: number) => string }) {
  const rows = labels.map((_, i) => ({ i, ...Object.fromEntries(series.map((s, n) => [`s${n}`, s.values[i] ?? null])) }));
  const color = (n: number) => `var(--sc-chart-${series[n]!.slot ?? n + 1})`;
  const config = Object.fromEntries(series.map((s, n) => [`s${n}`, { label: s.sum === undefined ? s.label : `${s.label} ${format(s.sum)}`, color: color(n), ...(s.dash && { icon: () => <svg aria-hidden="true" viewBox="0 0 12 12"><path d="M0 6h12" stroke={color(n)} strokeWidth={3} strokeDasharray="5 2" /></svg> }) }]));
  // A bar cannot be broken like a line: it gets stripes.
  const id = useId(), fill = (n: number) => series[n]!.dash ? `url(#${id}-${n})` : color(n);
  const tops = labels.map((_, i) => bar ? series.reduce((sum, s) => sum + (s.values[i] ?? 0), 0) : Math.max(0, ...series.map((s) => s.values[i] ?? 0))), top = Math.max(...tops);
  // A limit far above what was read would press the lines flat: it is drawn when they come near it, and always on a tall one.
  const limits = [...new Set(series.flatMap((s) => s.limit !== undefined && (tall || top > s.limit / 2) ? [s.limit] : []))];
  const marks = ticks(Math.max(top, ...limits.map((n) => n * 1.1))), room = Math.max(30, 7 * Math.max(...marks.map((n) => short(n).length)) + 8), many = labels.length > 45;
  // The plot begins after the numbers and ends at the right edge: a line has its places on the edges, a bar in the middle of its own.
  const pick = (e: MouseEvent<HTMLElement>) => {
    const box = e.currentTarget.getBoundingClientRect(), part = Math.min(1, Math.max(0, (e.clientX - box.left - room) / (box.width - room)));
    onPick?.(bar ? Math.min(labels.length - 1, Math.floor(part * labels.length)) : Math.round(part * (labels.length - 1)));
  };
  // The axis measures each place it is offered, and every time lays out the whole page: a day of minutes held the phone for
  // seconds. It gets a few, counted back from the last, and leaves out what has no room.
  const apart = Math.ceil(labels.length / 24), places = labels.map((_, i) => i).filter((i) => (labels.length - 1 - i) % apart === 0);
  const shared = (
    <>
      <CartesianGrid vertical={false} stroke="var(--sc-border)" />
      <XAxis dataKey="i" ticks={places} tickFormatter={(i: number) => labels[i] ?? ""} tickLine={false} axisLine={false} tickMargin={8} minTickGap={32} />
      <YAxis width={room} tick={Left} tickLine={false} axisLine={false} ticks={marks} interval={0} domain={[0, marks.at(-1)!]} />
      <ChartTooltip isAnimationActive={false} content={<ChartTooltipContent
        labelFormatter={(_, payload) => { const i = (payload[0]?.payload as { i: number }).i; return bar && series.length > 1 ? t`${labels[i]} · 合计 ${format(tops[i]!)}` : labels[i]; }}
        formatter={(value, _, item) => { const n = Number(String(item.dataKey).slice(1)); return <><span className="size-2.5 shrink-0 rounded-[2px]" style={{ background: series[n]?.dash ? `repeating-linear-gradient(90deg, ${color(n)} 0 4px, transparent 4px 6px)` : color(n) }} /><span className="flex-1 text-muted-foreground">{series[n]?.label}</span><span className="font-medium text-foreground tabular-nums">{value == null ? t`没有读数` : format(Number(value))}</span></>; }} />} />
      {series.length > 1 && <ChartLegend content={<ChartLegendContent className="flex-wrap gap-y-1" />} />}
      {limits.map((n) => <ReferenceLine key={n} y={n} stroke="var(--sc-muted-foreground)" strokeWidth={1.5} strokeDasharray="6 4" label={{ value: t`预警线 ${format(n)}`, position: "insideBottomRight", fontSize: 12, fill: "var(--sc-muted-foreground)" }} />)}
      {at !== undefined && <ReferenceLine x={at} stroke="var(--sc-foreground)" strokeWidth={1} className="k-held" />}
    </>
  );
  const margin = { top: 6, right: 0, bottom: 0, left: 0 };
  /** A single reading between two gaps has no line to be seen by. */
  const alone = (n: number) => ({ cx, cy, index }: { cx?: number; cy?: number; index?: number }): ReactElement | null => {
    const of = series[n]!.values, i = index!;
    return of[i] != null && of[i - 1] == null && of[i + 1] == null ? <circle key={i} cx={cx} cy={cy} r={2} fill={color(n)} /> : null;
  };
  // Most lines have none, and then no place on them needs a mark of its own.
  const gaps = series.map(({ values: v }) => v.some((x, i) => x != null && v[i - 1] == null && v[i + 1] == null));
  return (
    <ChartContainer config={config} className={"aspect-auto h-full w-full" + (onPick ? " cursor-pointer" : "")} onClick={onPick && pick} aria-label={onPick ? undefined : `${label}, ${unit}`}>
      {bar
        ? <BarChart margin={margin} accessibilityLayer={!onPick} data={rows} barCategoryGap={many ? "8%" : "30%"}><defs>{series.map((s, n) => s.dash && <pattern key={n} id={`${id}-${n}`} width="6" height="6" patternUnits="userSpaceOnUse"><path d="M0 2h6" stroke={color(n)} strokeWidth={4} /></pattern>)}</defs>{shared}{series.map((_, n) => <Bar key={n} dataKey={`s${n}`} stackId="a" maxBarSize={18} fill={fill(n)} shape={(part: BarShapeProps) => <Part {...part} thin={many} />} isAnimationActive={false} />)}</BarChart>
        : <AreaChart margin={margin} accessibilityLayer={!onPick} data={rows}>{shared}{series.map((s, n) => <Area key={n} dataKey={`s${n}`} type="monotone" stroke={color(n)} strokeWidth={2} strokeDasharray={s.dash ? "5 3" : undefined} fill={color(n)} fillOpacity={series.length > 2 ? 0 : .1} dot={gaps[n] && alone(n)} activeDot={{ r: 4, stroke: "var(--sc-background)", strokeWidth: 2 }} isAnimationActive={false} />)}</AreaChart>}
    </ChartContainer>
  );
}
