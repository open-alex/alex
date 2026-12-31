import "@/styles/graphite.css";
import "@/pages/preferences.css";
import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { Link } from "wouter";
import { HubError } from "@/api/webAccess";
import {
  Monitor,
  Layers,
  Send,
  Timer,
  Filter,
  ArrowUpDown,
  TriangleAlert,
  ChevronRight,
  CheckCircle2,
  CircleHelp,
  Server,
  MessagesSquare,
  Clock,
  Database,
  Cpu,
  X,
  RefreshCw,
  ArrowRight,
  AlertCircle,
} from "lucide-react";
import { reqJSON, webHeaders } from "@/api/client";
import { IconButton } from "@/components/affect/icon-button-clean";
import { PageHead } from "@/components/shell/PageHead";
import {
  checks,
  deviceChecks,
  load,
  ms,
  pct,
  peak,
  size,
  stamp,
  missing,
  time,
  stateText,
  spans,
  spanNames,
  limits,
  names,
  type Device,
  type Fact,
  type Value,
  type Report,
  type Check,
} from "./model";
import { Chart, Spark, blue, purple, teal, type Series } from "./Chart";
import "./health.css";

const serviceIcons = [Server, MessagesSquare, Send, Clock, Cpu, Database];
const levels = (n: number) => (n === 2 ? "bad" : n === 1 ? "warn" : n === 0 ? "ok" : "unknown");
const rangeLabel = t`时段`;
function Facts({ rows }: { rows: Fact[] }) {
  return (
    <>
      {rows.map(([name, value], i) => (
        <div className="hv-fact" key={i}>
          <span>{name}</span>
          <b>{value}</b>
        </div>
      ))}
    </>
  );
}

function Sheet({ title, close, children }: { title: string; close: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const d = ref.current!;
    d.showModal();
    return () => d.close();
  }, []);
  return (
    <dialog
      className="hv-sheet"
      aria-label={title}
      ref={ref}
      onCancel={close}
      onClick={(e) => {
        if (e.target === ref.current) close();
      }}
    >
      <article>
        <header>
          <h2>{title}</h2>
          <button aria-label={t`关闭`} onClick={close}>
            <X size={18} />
          </button>
        </header>
        {children}
      </article>
    </dialog>
  );
}
function Meter({ value }: { value: Value }) {
  return value == null ? (
    <>—</>
  ) : (
    <div className="hv-meter">
      <span>
        <i style={{ width: value + "%", background: value > 90 ? "var(--attention)" : "var(--working)" }} />
      </span>
      {Math.round(value)}%
    </div>
  );
}
function Matrix({ r, show, series }: { r: Report; show: (c: Check) => void; series: (d: Device) => Series }) {
  const [only, setOnly] = useState(false),
    [sort, setSort] = useState(-1),
    [asc, setAsc] = useState(false);
  const columns = [t`设备`, t`执行中`, t`每核负载`, t`内存`, t`磁盘已用`, t`版本`];
  const devices = (r.Devices ?? [])
    .map((d) => {
      const alarms = deviceChecks(r, d);
      const level = Math.max(...alarms.map((a) => a.level), -1);
      return {
        d,
        level,
        abnormal: alarms.some((a) => a.level >= 0),
        alarm: alarms.sort((a, b) => b.level - a.level)[0],
        v: [
          d.Name,
          d.Online ? d.Active : null,
          d.Resources?.load,
          d.Resources?.memory,
          d.Resources?.disk,
          d.Version || null,
        ],
      };
    })
    .filter((row) => !only || row.abnormal)
    .sort((a, b) => {
      if (sort < 0) return b.level - a.level || Number(b.d.Hub) - Number(a.d.Hub);
      const x = a.v[sort],
        y = b.v[sort];
      if (x == null || y == null) return Number(x == null) - Number(y == null);
      return (
        (asc ? 1 : -1) *
        (typeof x === "number" && typeof y === "number"
          ? x - y
          : String(x).localeCompare(String(y), undefined, { numeric: true }))
      );
    });
  const toggle = (i: number) => {
    setSort(i);
    setAsc(sort === i ? !asc : i === 0);
  };
  return (
    <section className="hv-card hv-matrix">
      <header>
        <h2>
          {t`设备资源`} <em>{r.Devices ? devices.length : "—"}</em>
        </h2>
        <select className="hv-mobile-sort" aria-label={t`排序`} value={sort} onChange={(e) => toggle(+e.target.value)}>
          <option value={-1}>{t`异常优先`}</option>
          {columns.map((c, i) => (
            <option key={i} value={i}>
              {c}
            </option>
          ))}
        </select>
        {sort >= 0 && (
          <button className="hv-mobile-sort" aria-label={t`排序`} onClick={() => toggle(sort)}>
            {asc ? "↑" : "↓"}
          </button>
        )}
        <button aria-pressed={only} onClick={() => setOnly(!only)}>
          <Filter size={14} />
          {t`仅异常`}
        </button>
      </header>
      <div className="hv-columns">
        {columns.map((c, i) => (
          <button key={c} onClick={() => toggle(i)} aria-pressed={i === sort}>
            {c}
            {i === sort ? asc ? "↑" : "↓" : <ArrowUpDown size={11} />}
          </button>
        ))}
      </div>
      {devices.map(({ d, level, alarm }) => (
        <button
          key={d.ID}
          className="hv-row"
          onClick={() => show(alarm ?? { title: d.Name, level: -1, value: "", impact: "", device: d, facts: [] })}
        >
          <span>
            <Monitor size={17} />
            <i
              className={
                "hv-status " +
                (!d.Online
                  ? "off"
                  : level > 0
                    ? levels(level)
                    : d.Resources?.load != null && d.Resources?.memory != null && d.Resources?.disk != null
                      ? "ok"
                      : "unknown")
              }
            />
            <b>{d.Name}</b>
            {d.Hub && <em>Hub</em>}
          </span>
          <span data-label={columns[1]}>{d.Online ? d.Active : t`离线`}</span>
          <span data-label={columns[2]}>
            <Spark {...series(d)} />
            {load(d.Resources?.load)}
          </span>
          <span data-label={columns[3]}>
            <Meter value={d.Resources?.memory} />
          </span>
          <span data-label={columns[4]}>
            <Meter value={d.Resources?.disk} />
          </span>
          <span>
            {d.Version || "—"}
            <ChevronRight size={14} />
          </span>
        </button>
      ))}
      {!devices.length && <p>{!r.Devices ? missing : only ? t`无匹配设备` : t`没有设备`}</p>}
    </section>
  );
}
function Details({ c, r, locate, graph }: { c: Check; r: Report; locate: () => void; graph: ReactNode }) {
  const d = c.device,
    v = d?.Resources;
  return (
    <>
      {!d && c.value && c.metric == null && <p className={c.level > 0 ? levels(c.level) : ""}>{c.value}</p>}
      {(d || c.level > 0 || c.metric != null || !c.value) && c.impact && (
        <p className={c.level > 0 ? levels(c.level) : ""}>{c.impact}</p>
      )}
      {c.trace != null && c.trace > Math.floor(r.At / 60) - 1440 ? (
        <button className="hv-trace" onClick={locate}>
          {t`定位`} {time(c.trace * 60)} {t`越线时刻`}
          <ArrowRight size={15} />
        </button>
      ) : (
        c.level > 0 && (d || c.metric != null) && <p>{t`没有可确认的越线时刻`}</p>
      )}
      {graph}
      <Facts rows={c.facts} />
      {d && (
        <>
          <Facts
            rows={[
              [t`最后联系`, stamp(d.Seen)],
              [t`未完成`, d.Unfinished ?? missing],
              [t`等待批准`, d.Waiting],
              [t`排队`, d.Queued],
              [t`近 24 小时断开`, d.Drops + " · " + t`每分钟采样` + " " + r.History.length + "/1440"],
              [t`版本`, (d.Version || missing) + " / Hub " + r.HubVersion],
              [t`版本落后`, d.Behind ? (d.Lag == null ? missing : Math.floor(d.Lag / 3600) + " h") : "—"],
              [t`每核负载`, load(v?.load) + " · " + (v?.cores ?? "—") + " " + t`逻辑核`],
              [
                t`内存`,
                v?.memory == null
                  ? missing
                  : (v.ram ? size((v.ram * v.memory) / 100) + " / " + size(v.ram) + " · " : "") + pct(v.memory),
              ],
              [t`工作盘剩余`, v?.free == null ? missing : size(v.free) + (v.capacity ? " / " + size(v.capacity) : "")],
            ]}
          />
          <p>{t`每核负载为 5 分钟平均负载除以逻辑核数。缺测时曲线断开。`}</p>
          <h3>{t`执行器`}</h3>
          <Facts rows={(d.Executors ?? []).map((a) => [a.Name, stateText(a.State)])} />
          {!d.Executors?.length && <p>{missing}</p>}
          <h3>{t`对话进程占用`}</h3>
          {d.Work?.map((w) => (
            <Link className="hv-fact" href={"/c/" + encodeURIComponent(w.Thread)} key={w.Thread}>
              <span>{w.Title || w.Thread}</span>
              <b>{w.Usage ? "CPU " + pct(w.Usage.cpu) + " · " + size(w.Usage.rss) : missing}</b>
            </Link>
          ))}
          {!d.Work?.length && <p>{d.Online && !d.Active ? t`没有执行中的任务` : missing}</p>}
        </>
      )}
    </>
  );
}

export function HealthPage() {
  const result = useQuery({
    queryKey: ["health"],
    queryFn: () =>
      reqJSON<Report>("/api/v1/health", { headers: webHeaders, cache: "no-store", signal: AbortSignal.timeout(8000) }),
    networkMode: "always",
    refetchInterval: 10000,
    retry: false,
  });
  const [span, setSpan] = useState(60),
    [clock, setClock] = useState(Date.now);
  useEffect(() => {
    const id = setInterval(() => setClock(Date.now()), 5000);
    return () => clearInterval(id);
  }, []);
  const r = result.error instanceof HubError && [401, 403].includes(result.error.status) ? undefined : result.data;
  const [changed, setChanged] = useState(Date.now);
  useEffect(() => {
    setChanged(Date.now());
  }, [r?.At]);
  const stale = result.isError || (!!r && (clock - result.dataUpdatedAt > 30000 || clock - changed > 45000));
  const summary = r ? checks(r) : null;
  const [modal, setModal] = useState<Modal>();
  const range = (
    <div role="group" aria-label={rangeLabel} className="hv-range">
      {spans.map((n, i) => (
        <button key={n} aria-pressed={n === span} onClick={() => setSpan(n)}>
          {spanNames[i]}
        </button>
      ))}
    </div>
  );
  return (
    <div className="graphite-page preferences-page hv flex min-h-0 min-w-0 flex-1 flex-col">
      <PageHead
        path="/health"
        note={
          r && (
            <>
              <small>{time(r.At)}</small>
              {!!summary?.alerts.length && (
                <button className={summary.alerts[0].level === 2 ? "bad" : "warn"} onClick={() => setModal("alerts")}>
                  <TriangleAlert size={14} />
                  {summary.alerts.length}
                </button>
              )}
            </>
          )
        }
      >
        <IconButton label={t`刷新`} icon={<RefreshCw size={15} />} onClick={() => void result.refetch()} />
        <div className="hv-desktop">{range}</div>
      </PageHead>
      <div className="page-body">
        <div className="hv-content">
          <div className="hv-phone">{range}</div>
          {stale && (
            <div role="alert" className="hv-stale">
              {r ? t`连接中断或采集停滞，显示上次快照` + " · " + stamp(r.At) : t`暂时无法读取运行状况`}
              <button onClick={() => void result.refetch()}>{t`重试`}</button>
            </div>
          )}
          {!r && result.isPending && <p>{t`正在读取运行状况`}</p>}
          {r && summary && (
            <Board
              r={r}
              span={span}
              expand={setSpan}
              stale={stale}
              summary={summary}
              modal={modal}
              setModal={setModal}
            />
          )}
        </div>
      </div>
    </div>
  );
}

type Modal = Check | "load" | "latency" | "alerts";
function Board({
  r,
  span,
  expand,
  stale,
  summary,
  modal,
  setModal,
}: {
  summary: ReturnType<typeof checks>;
  modal?: Modal;
  setModal: (modal?: Modal) => void;
  r: Report;
  span: number;
  expand: (n: number) => void;
  stale: boolean;
}) {
  const [host, setHost] = useState(""),
    [pair, setPair] = useState(0),
    [pin, setPin] = useState<number>(),
    [hover, setHover] = useState<number>();

  const grid = useRef<HTMLDivElement>(null);
  const { alerts, services, exec, rate } = summary;

  const now = r.History.at(-1)!,
    start = now.Minute - span + 1;
  const indexed = new Map(r.History.map((p) => [p.Minute, p]));
  const rows = Array.from({ length: span }, (_, i) => indexed.get(start + i));
  const devices = r.Devices ?? [],
    d = devices.find((x) => x.ID === host) ?? devices.find((x) => x.Hub) ?? devices.find((x) => x.Online) ?? devices[0];
  const series = (dev: Device): Series => ({
    label: dev.Name,
    values: rows.map((p) => p?.Load?.[dev.ID]),
    limit: 1.25,
    color: blue,
  });
  const loadSeries = d
    ? [
        series(d),
        {
          label: t`其他设备最高`,
          color: "#8ba1c5",
          values: rows.map((p) => peak(devices.filter((x) => x.ID !== d.ID).map((x) => p?.Load?.[x.ID]))),
        },
      ]
    : [];
  const latency = (i: number): Series => ({
    label: names[i],
    color: i % 2 ? teal : purple,
    values: rows.map((p) => p?.Latency[i]),
    limit: limits[i],
  });
  const fixed = pin != null && pin >= start && pin <= now.Minute ? pin : undefined;
  const probe = {
    start,
    minute: fixed ?? (hover != null && hover >= start && hover <= now.Minute ? hover : undefined),
    hover: setHover,
    pin: (m: number) => {
      setHover(undefined);
      setPin(m === fixed ? undefined : m);
    },
  };
  const close = () => {
    setModal(undefined);
    setHover(undefined);
  };
  const choose = (id: string) => {
    setHost(id);
    setPin(undefined);
  };
  const head = t`设备负载`,
    chain = t`链路延迟`;
  const locate = (c: Check) => {
    if (c.trace == null || c.trace <= now.Minute - 1440) return;
    if (c.trace < start) expand(1440);
    if (c.device) setHost(c.device.ID);
    if (c.metric != null) setPair(c.metric < 2 ? 0 : 2);
    setPin(c.trace);
    close();
    grid.current?.closest(".page-body")?.scrollTo({ top: 0 });
  };
  const graph = (kind: "load" | "latency", big = false, device?: Device, which = pair) => {
    const left = kind === "load";
    const controls = left ? (
      <select aria-label={t`选择设备`} value={d?.ID ?? ""} onChange={(e) => choose(e.target.value)}>
        {devices.map((x) => (
          <option key={x.ID} value={x.ID}>
            {x.Name}
          </option>
        ))}
      </select>
    ) : (
      <select aria-label={t`延迟指标`} value={pair} onChange={(e) => setPair(Number(e.target.value))}>
        <option value={0}>{t`请求与推送`}</option>
        <option value={2}>{t`写入与交互`}</option>
      </select>
    );
    if (left && !d) return <p>{missing}</p>;
    return (
      <Chart
        title={left ? head + " · " + t`每核` : chain + " · ms"}
        series={left ? (device ? [series(device)] : loadSeries) : [latency(which), latency(which + 1)]}
        format={left ? load : ms}
        probe={probe}
        controls={big ? null : controls}
        zoom={big ? undefined : () => setModal(kind)}
        big={big}
      />
    );
  };
  const m = r.Messages;
  const active = devices.filter((d) => d.Active);
  const kpis = [
    {
      icon: Monitor,
      name: t`在线设备`,
      value: now.Online,
      unit: r.Devices ? "/ " + devices.length : "",
      sub: t`执行器` + " " + exec,
      values: rows.map((p) => p?.Online),
      bars: true,
      color: "#20ba86",
      open: () => setModal(services[4]),
    },
    {
      icon: Layers,
      name: t`执行中`,
      value: now.Active,
      unit: t`项`,
      sub: r.Devices ? t`分布设备` + " · " + active.length : missing,
      values: rows.map((p) => p?.Active),
      color: blue,
      open: () =>
        setModal({
          title: t`执行中`,
          value: "",
          impact: now.Active === 0 ? t`没有执行中的任务` : now.Active == null ? missing : "",
          facts: active.map((a) => [a.Name, a.Active]),
          level: 0,
        }),
    },
    {
      icon: Send,
      name: t`消息送达率`,
      value: rate == null ? null : +rate.toFixed(2),
      unit: "%",
      sub: m ? t`已送达` + " " + m.Sent + " · " + t`失败` + " " + m.Failed : missing,
      values: rows.map((_, i) => m?.ByMinute[start + i]),
      failures: rows.map((_, i) => m?.Failures?.[start + i]),
      bars: true,
      color: teal,
      open: () => setModal(services[2]),
    },
    {
      icon: Timer,
      name: names[0],
      value: now.Latency[0] == null ? null : +now.Latency[0].toFixed(1),
      unit: "ms",
      sub: t`窗口峰值` + " " + ms(peak(latency(0).values)),
      values: latency(0).values,
      color: purple,
      open: () => {
        setPair(0);
        setModal("latency");
      },
    },
  ];
  const alertList = alerts.map((a, i) => (
    <button className="hv-alert" key={i} onClick={() => setModal(a)}>
      <span className={levels(a.level)}>
        <TriangleAlert size={16} />
      </span>
      <div>
        <b>{a.title}</b>
        <p>{a.impact}</p>
      </div>
      <ChevronRight size={14} />
    </button>
  ));
  const detail =
    typeof modal !== "object"
      ? null
      : modal.device
        ? {
            ...modal,
            device: devices.find((x) => x.ID === modal.device?.ID) ?? modal.device,
          }
        : (services.find((c) => c.title === modal.title) ?? modal);
  const noData =
    !r.Devices ||
    !devices.length ||
    devices.some((x) => x.Online && deviceChecks(r, x).some((c) => c.level < 0)) ||
    services.some((s) => s.level < 0) ||
    now.Latency.some((x) => x == null);
  return (
    <>
      <section className="hv-card hv-kpis">
        {kpis.map((k) => (
          <button key={k.name} onClick={k.open}>
            <span>
              <k.icon size={15} />
              {k.name}
            </span>
            <div>
              <strong>{k.value ?? "—"}</strong> {k.unit}
            </div>
            <small>{k.sub}</small>
            <aside>
              <Spark {...k} />
            </aside>
          </button>
        ))}
      </section>
      {fixed != null && (
        <div className="hv-pin">
          <button
            className="hv-trace"
            onClick={() => {
              setPin(undefined);
              setHover(undefined);
            }}
          >
            {t`已固定`} {time(fixed * 60)} · {t`解除固定`}
            <X size={14} />
          </button>
        </div>
      )}
      <div className="hv-grid" ref={grid}>
        <section className="hv-card hv-alarms">
          <header>
            <h2>
              {stale ? t`上次告警` : t`当前告警`} <em>{alerts.length}</em>
            </h2>
            <button aria-label={t`全部告警`} onClick={() => setModal("alerts")}>
              <ArrowRight size={16} />
            </button>
          </header>
          <div>{alerts.length ? alertList : <p>{noData ? t`已有读数未越线，部分检查缺少数据` : t`未发现异常`}</p>}</div>
        </section>
        <div className="hv-card hv-load">{graph("load")}</div>
        <div className="hv-card hv-delay">{graph("latency")}</div>
        <Matrix r={r} series={series} show={setModal} />
        <section className="hv-card hv-services">
          <header>
            <h2>{t`服务检查`}</h2>
            <small>
              {services.filter((c) => c.level === 0).length} / 6 {t`正常`}
            </small>
          </header>
          {services.map((c, i) => {
            const Icon = serviceIcons[i],
              State = c.level === 0 ? CheckCircle2 : c.level < 0 ? CircleHelp : AlertCircle;
            return (
              <button key={c.title} onClick={() => setModal(c)}>
                <Icon size={16} />
                {c.title}
                <span>{c.value}</span>
                <State size={15} className={levels(c.level)} />
              </button>
            );
          })}
        </section>
      </div>
      <footer>
        <span>
          {r.HistoryGap ? t`历史读取不完整` : t`每分钟采样`} · {rows.filter(Boolean).length} / {span} ·{" "}
          {t`空白表示没有读数`}
        </span>
        <span>{Intl.DateTimeFormat().resolvedOptions().timeZone}</span>
      </footer>
      {modal && (
        <Sheet
          title={detail ? detail.title : modal === "alerts" ? t`全部告警` : modal === "load" ? head : chain}
          close={close}
        >
          {stale && (
            <p className="warn">
              {t`上次告警`} · {stamp(r.At)}
            </p>
          )}
          {detail ? (
            <Details
              r={r}
              c={detail}
              locate={() => locate(detail)}
              graph={
                detail.device
                  ? graph("load", true, detail.device)
                  : detail.metric != null
                    ? graph("latency", true, undefined, detail.metric < 2 ? 0 : 2)
                    : null
              }
            />
          ) : modal === "alerts" ? (
            alerts.length ? (
              alertList
            ) : (
              <p>{noData ? t`已有读数未越线，部分检查缺少数据` : t`未发现异常`}</p>
            )
          ) : modal === "load" || modal === "latency" ? (
            graph(modal, true)
          ) : null}
        </Sheet>
      )}
    </>
  );
}
