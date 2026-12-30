import { t } from "@lingui/core/macro";
import { useId, type PointerEvent, type ReactNode } from "react";
import { Expand } from "lucide-react";
import { time, peak, missing, type Value } from "./model";

export type Series = { label: string; color: string; values: Value[]; limit?: number };
export const blue = "#367bfa",
  teal = "#0dab99",
  purple = "#895af5";
const pos = (i: number, length: number) => (i / (length - 1)) * 100;
function Lines({
  values,
  color,
  max,
  limit,
  fill,
}: {
  values: Value[];
  color: string;
  max: number;
  limit?: number;
  fill: boolean;
}) {
  const id = useId();
  const paths: string[] = [],
    areas: string[] = [],
    dots: ReactNode[] = [];
  let segment = "",
    start = 0;
  values.forEach((v, i) => {
    if (v == null) return;
    const x = pos(i, values.length),
      y = 100 - (100 * v) / max;
    if (!segment) start = x;
    segment += (segment ? " L" : "M") + x + "," + y;
    if (values[i + 1] == null) {
      paths.push(segment);
      areas.push(segment + " V100 H" + start + " Z");
      segment = "";
    }
    if (values[i + 1] == null)
      dots.push(
        <span
          className="hv-dot"
          key={i}
          style={{ left: x + "%", top: y + "%", background: limit != null && v > limit ? "#eb9413" : color }}
        />,
      );
  });
  return (
    <>
      <svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden>
        <defs>
          <linearGradient id={id} x2="0" y2="1">
            <stop stopColor={color} stopOpacity=".18" />
            <stop offset="1" stopColor={color} stopOpacity=".01" />
          </linearGradient>
          <clipPath id={id + "clip"}>
            <rect width="100" height={limit == null ? 0 : Math.max(0, 100 - (100 * limit) / max)} />
          </clipPath>
        </defs>
        {fill && <path fill={"url(#" + id + ")"} d={areas.join(" ")} />}
        <path
          fill="none"
          stroke={color}
          vectorEffect="non-scaling-stroke"
          strokeWidth={fill ? 1.8 : 1.4}
          d={paths.join(" ")}
        />
        {limit != null && (
          <path
            clipPath={"url(#" + id + "clip)"}
            fill="none"
            stroke="#ed9412"
            vectorEffect="non-scaling-stroke"
            strokeWidth="2"
            d={paths.join(" ")}
          />
        )}
      </svg>
      {dots}
    </>
  );
}
export function Spark({
  values,
  color,
  bars = false,
  failures,
}: {
  values: Value[];
  color: string;
  bars?: boolean;
  failures?: Value[];
}) {
  const max = peak(values);
  if (max == null) return <small>{t`无历史`}</small>;
  const group = Math.ceil(values.length / 24);
  return (
    <div className="hv-spark" aria-hidden>
      {bars ? (
        Array.from({ length: Math.ceil(values.length / group) }, (_, i) => {
          const value = peak(values.slice(i * group, (i + 1) * group));
          const failed = peak(failures?.slice(i * group, (i + 1) * group) ?? []);
          return (
            <i
              key={i}
              style={{
                background: failed ? "var(--danger)" : color,
                height: value == null ? 0 : Math.max(2, (value * 100) / (max || 1)) + "%",
              }}
            />
          );
        })
      ) : (
        <Lines color={color} values={values} fill max={max || 1} />
      )}
    </div>
  );
}
export type Probe = { start: number; minute?: number; hover: (minute?: number) => void; pin: (minute: number) => void };
export function Chart({
  title,
  series,
  format,
  probe,
  controls,
  zoom,
  big = false,
}: {
  title: string;
  series: Series[];
  format: (v: Value) => string;
  probe: Probe;
  controls?: ReactNode;
  zoom?: () => void;
  big?: boolean;
}) {
  const { start, minute, hover, pin } = probe;
  const length = series[0].values.length;
  const top = peak(series.map((s) => peak(s.values)));
  const scale = Math.max(
    (top ?? 0) * 1.08,
    ...series.map((s) =>
      big || s.limit == null || s.limit <= 2 * (top ?? 0) || s.limit < 2 ? (s.limit ?? 0) * 1.12 : 0,
    ),
    1,
  );
  const unit = 10 ** Math.floor(Math.log10(scale));
  const max = (Math.ceil((scale / unit) * 2) * unit) / 2;
  const idx = minute == null ? length - 1 : minute - start;
  const at = (ev: PointerEvent<HTMLDivElement>) => {
    const box = ev.currentTarget.getBoundingClientRect();
    return start + Math.round(Math.min(1, Math.max(0, (ev.clientX - box.left) / box.width)) * (length - 1));
  };
  const bounds = [...new Set(series.map((s) => s.limit).filter((x): x is number => x != null))];
  return (
    <section className={"hv-chart" + (big ? " hv-big" : "")} aria-label={title}>
      <header>
        <h2>{title}</h2>
        {controls}
        {zoom && (
          <button aria-label={t`放大` + title} onClick={zoom}>
            <Expand size={15} />
          </button>
        )}
      </header>
      <div
        className="hv-plot"
        tabIndex={0}
        role="slider"
        aria-label={title}
        aria-valuemin={start}
        aria-valuemax={start + length - 1}
        aria-valuenow={idx + start}
        aria-valuetext={time((idx + start) * 60)}
        onPointerMove={(e) => {
          if (e.pointerType === "mouse") hover(at(e));
        }}
        onPointerLeave={() => hover()}
        onPointerUp={(e) => pin(at(e))}
        onKeyDown={(e) => {
          if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
            e.preventDefault();
            pin(start + Math.max(0, Math.min(length - 1, idx + (e.key === "ArrowLeft" ? -1 : 1))));
          }
        }}
      >
        {[0, 1, 2, 3, 4].map((i) => (
          <div key={i} className="hv-axis" style={{ top: i * 25 + "%" }}>
            <span>{+(max * (1 - i / 4)).toFixed(2)}</span>
          </div>
        ))}
        {top != null &&
          bounds
            .filter((v) => v <= max)
            .map((v) => (
              <div className="hv-limit" key={v} style={{ top: 100 - (100 * v) / max + "%" }}>
                <span>{format(v)}</span>
              </div>
            ))}
        {series.map((s, i) => (
          <Lines key={s.label} {...s} fill={i === 0} max={max} />
        ))}
        {top == null && <small className="hv-empty">{t`暂无历史数据`}</small>}
        {minute != null && (
          <div className="hv-rule" style={{ left: pos(idx, length) + "%" }}>
            <b style={{ transform: "translateX(" + -pos(idx, length) + "%)" }}>{time(minute * 60)}</b>
          </div>
        )}
        <div className="hv-ticks">
          {[0, 1, 2, 3, 4].map((i) => (
            <span key={i}>{time((start + Math.round((i * (length - 1)) / 4)) * 60)}</span>
          ))}
        </div>
      </div>
      <div className="hv-legend">
        {series.map((s) => (
          <span key={s.label}>
            <i style={{ background: s.color }} />
            {s.label} <b>{format(s.values[idx])}</b>
          </span>
        ))}
      </div>
      {big &&
        series.map((s) => (
          <div className="hv-fact" key={s.label}>
            <b>{s.label}</b>
            <span>
              {t`末值`} {format(s.values.at(-1))} · {t`峰值`} {format(peak(s.values))} · {t`预警线`}{" "}
              {s.limit == null ? missing : format(s.limit)}
            </span>
          </div>
        ))}
    </section>
  );
}
