import { t } from "@lingui/core/macro";
import { useRef, useState } from "react";
import { Chart, type Series, type Value } from "@/components/kit/chart";
import { Button, Go } from "@/components/kit/button";
import { Dialog, Drawer } from "@/components/kit/dialog";
import { Pick } from "@/components/kit/form";
import { Flex, Grid, Grow, Stack, Text, Title } from "@/components/kit/layout";
import { Column, Notice, Sec, Tools, useView } from "@/components/kit/page";
import { Facts, Mark, Menu, Row, Rows, Stats, type Tone } from "@/components/kit/parts";
import { checks, deviceChecks, limits, load, missing, ms, names, pct, peak, size, spanNames, spans, stamp, stateText, time, type Check, type Device, type Report } from "./model";
import { Analyze } from "./Analyze";
import { Patrol } from "./Patrol";

/** 正文宽，旁边一栏窄。三个视图同一套。 */
export const SIDES = "grid-cols-[minmax(0,1fr)_336px] items-start gap-12 max-xl:grid-cols-[minmax(0,1fr)] max-xl:gap-8";
export const SPANS = ["60", "15", "360", "1440"] as const;
const toneOf = (level: number): Tone => level === 2 ? "bad" : level === 1 ? "warn" : level === 0 ? "good" : "faint";
const MOST = 4;

/** 按设备比的两张宽，其余一样大：宽屏三排，窄一点两列，手机一列。 */
const CHARTS = "grid-flow-dense grid-cols-[minmax(0,1fr)_minmax(0,1fr)_336px] gap-x-12 gap-y-6 max-xl:grid-cols-2 max-xl:gap-x-8 max-md:grid-cols-1";
const WIDE: Partial<Record<Metric, string>> = { load: "col-span-2 max-md:col-span-1", given: "col-span-2 max-md:col-span-1", mail: "max-xl:col-span-2 max-md:col-span-1" };
const HUES = 5;

type Metric = "ask" | "write" | "load" | "given" | "turns" | "work" | "mail";
type Open = Check | "alerts" | "chart";

export function Board({ report: r, summary, stale, sampled, reading, again }: { report: Report; summary: ReturnType<typeof checks>; stale: boolean; sampled: string; reading: boolean; again: () => void }) {
  const { alerts, services, rate } = summary;
  const [picked, setSpan] = useView("span", SPANS), span = Number(picked);
  const [metric, setMetric] = useState<Metric>("load"), [pin, setPin] = useState<number>(), [open, setOpen] = useState<Open>();
  const trend = useRef<HTMLElement>(null);

  const now = r.History.at(-1)!, start = now.Minute - span + 1, minutes = new Map(r.History.map((p) => [p.Minute, p]));
  const rows = Array.from({ length: span }, (_, i) => minutes.get(start + i)), devices = r.Devices ?? [], m = r.Messages;
  const held = pin !== undefined && pin >= start && pin <= now.Minute ? pin : undefined, at = held === undefined ? undefined : minutes.get(held);

  const latency = (i: number): Series => ({ label: names[i]!, slot: i % 2 ? 2 : 1, values: rows.map((p) => p?.Latency[i]), limit: limits[i] });
  // 颜色跟着设备走，不随名字、状态和排序变。超过五台，再用一遍颜色，画成虚线。
  const ids = devices.map((d) => d.ID).sort();
  const own = (d: Device, values: Value[]): Series => ({ label: d.Name, slot: (ids.indexOf(d.ID) % HUES + 1) as Series["slot"], dash: ids.indexOf(d.ID) >= HUES, values });
  const loads = (d: Device): Series => ({ ...own(d, rows.map((p) => p?.Load?.[d.ID])), limit: 1.25 });
  // 分配记在会话上，没采样的那几分钟也数得出来，所以没有就是 0。
  const given = (d: Device): Series => { const values = rows.map((_, i) => r.Assigned?.[d.ID]?.[start + i] ?? 0); return { ...own(d, values), sum: total(values) ?? 0 }; };
  const plain = (n: number) => String(n);
  const shown: Record<Metric, { name: string; unit: string; series: Series[]; format: (n: number) => string; bar?: boolean }> = {
    load: { name: t`每核负载`, unit: t`倍`, format: load, series: devices.map(loads) },
    ask: { name: t`请求与推送`, unit: t`毫秒`, series: [latency(0), latency(1)], format: ms },
    given: { name: t`新分配会话`, unit: t`条`, format: plain, bar: true, series: r.Assigned ? devices.map(given) : [] },
    turns: { name: t`执行与排队`, unit: t`条`, format: plain, series: devices.map((d) => own(d, rows.map((p) => p?.Turns?.[d.ID]))) },
    write: { name: t`写入与交互`, unit: t`毫秒`, series: [latency(2), latency(3)], format: ms },
    work: { name: t`在线与执行`, unit: t`台、项`, format: plain, series: [{ label: t`在线设备`, slot: 1, values: rows.map((p) => p?.Online) }, { label: t`执行中`, slot: 2, values: rows.map((p) => p?.Active) }] },
    mail: { name: t`消息送达`, unit: t`条`, format: plain, bar: true, series: m ? [{ label: t`已送达`, slot: 1, values: rows.map((_, i) => m.ByMinute[start + i]) }, { label: t`失败`, slot: 2, values: rows.map((_, i) => m.Failures?.[start + i]) }] : [] },
  };
  const metrics = Object.keys(shown) as Metric[];
  const barOf = Math.max(1, Math.ceil(span / 60)); // 柱子太多就并成几分钟一根
  /** 固定的那根柱子里，这台分到几条。和图上同一个数。 */
  const gave = (d: Device) => {
    if (!r.Assigned || held === undefined) return "—";
    const from = Math.floor((held - start) / barOf) * barOf;
    return total(given(d).values.slice(from, from + barOf)) ?? 0;
  };
  const sessions = (d: Device) => {
    const n = gave(d), on = at?.Turns?.[d.ID] ?? "—";
    return barOf > 1 ? t`${barOf} 分钟里新分配 ${n}，执行与排队 ${on}` : t`新分配 ${n}，执行与排队 ${on}`;
  };
  const chart = (which: Metric, { tall, only, lead, acts }: { tall?: boolean; only?: Device; lead?: React.ReactNode; acts?: React.ReactNode } = {}) => {
    const of = shown[which], step = of.bar ? barOf : 1;
    const series = (only ? [loads(only)] : of.series).map((s) => step === 1 ? s : { ...s, values: Array.from({ length: Math.ceil(span / step) }, (_, i) => total(s.values.slice(i * step, (i + 1) * step))) });
    return (
      <Chart label={only ? t`${only.Name} 的每核负载` : of.name} unit={of.unit} bar={of.bar} format={of.format} tall={tall} series={series}
        labels={Array.from({ length: Math.ceil(span / step) }, (_, i) => time((start + i * step) * 60))}
        at={held === undefined ? undefined : Math.floor((held - start) / step)} onPick={(i) => setPin(start + i * step === held ? undefined : start + i * step)}
        lead={lead} acts={acts} />
    );
  };
  const inDay = (c: Check) => c.trace !== undefined && c.trace > now.Minute - 1440;
  /** 回到图上，停在它越线的那一分钟。 */
  const locate = (c: Check) => {
    if (c.trace! < start) setSpan("1440");
    const which: Metric = c.metric === undefined ? "load" : c.metric < 2 ? "ask" : "write";
    setPin(c.trace);
    setOpen(undefined);
    requestAnimationFrame(() => trend.current?.querySelector(`[data-trend=${which}]`)?.scrollIntoView({ block: "center" }));
  };
  const crossed = alerts.filter(inDay).sort((a, b) => b.trace! - a.trace!)[0];
  const highest = (which: Metric) => {
    const tops = rows.map((_, i) => peak(shown[which].series.map((s) => s.values[i])) ?? -1), most = Math.max(...tops);
    return most < 0 ? undefined : start + tops.lastIndexOf(most);
  };

  const off = devices.filter((d) => !d.Online), sum = (of: (d: Device) => number) => devices.reduce((n, d) => n + of(d), 0), worst = peak(latency(0).values);
  const unsure = !devices.length || devices.some((x) => x.Online && deviceChecks(r, x).some((c) => c.level < 0)) || services.some((s) => s.level < 0) || now.Latency.some((x) => x == null);
  const alertRow = (a: Check, i: number) => <Row key={i} title={a.title} note={a.impact} lead={<Mark tone={toneOf(a.level)} />} value={inDay(a) ? t`${time(a.trace! * 60)} 起` : undefined} onOpen={() => setOpen(a)} hooks={{ "data-alert": a.title }} />;
  const nothing = <Row title={unsure ? t`已有读数未越线，部分检查缺少数据` : t`未发现异常`} lead={<Mark tone={unsure ? "faint" : "good"} />} />;
  return (
    <>
      <Tools>
        <Pick label={t`时段`} value={picked} onChange={(v) => setSpan(v as typeof picked)} of={spans.map((n, i) => ({ value: String(n), label: spanNames[i]! }))} />
        <Grow />
        <Text size="xs" tone="soft" className="tabular-nums">{sampled}</Text>
        <Button loading={reading && stale} onClick={again}>{t`刷新`}</Button>
      </Tools>
      <Column wide>
        {stale && <Notice tone="bad" title={t`连接中断或采集停滞`} act={<Button loading={reading} onClick={again}>{t`重试`}</Button>}>{t`下面是 ${stamp(r.At)} 的情况。`}</Notice>}
        <Stack data-stats>
          <Stats side of={[
            { name: t`在线设备`, value: now.Online == null ? "—" : r.Devices ? `${now.Online} / ${devices.length}` : now.Online, note: !r.Devices ? missing : !off.length ? t`全部在线` : off.length > 2 ? t`${off.length} 台离线` : t`${off.map((d) => d.Name).join(t`、`)} 离线` },
            { name: t`执行中`, value: now.Active ?? "—", note: r.Devices ? t`排队 ${sum((d) => d.Queued)}，等批准 ${sum((d) => d.Waiting)}` : missing },
            { name: t`消息送达率`, value: rate == null ? "—" : +rate.toFixed(2) + "%", quiet: rate == null, note: m ? t`已送达 ${m.Sent}，失败 ${m.Failed}` : missing },
            { name: t`链路延迟`, value: now.Latency[0] == null ? "—" : ms(now.Latency[0]), quiet: now.Latency[0] == null, note: worst == null ? t`这段时间没有读数` : t`这段时间最高 ${ms(worst)}` },
          ]} />
        </Stack>
        <Grid className={SIDES}>
          <Stack className="gap-8" data-part>
            <Sec name={stale ? t`上次告警` : t`当前告警`} acts={<>
              {alerts.length > MOST && <Button variant="ghost" onClick={() => setOpen("alerts")}>{t`全部告警 ${alerts.length}`}</Button>}
              <Analyze alerts={alerts} report={r} stale={stale} />
            </>}>
              {alerts.length ? alerts.slice(0, MOST).map(alertRow) : nothing}
            </Sec>
            <Devices r={r} onOpen={setOpen} />
          </Stack>
          <Stack className="gap-8" data-part>
            <Stack data-services><Sec name={t`服务检查`}>{services.map((c) => <Row key={c.title} title={c.title} onOpen={() => setOpen(c)} value={<Text size="xs" tone={c.level === 2 ? "bad" : c.level === 1 ? "warn" : c.level === 0 ? "soft" : "faint"}>{c.level === 0 ? t`正常` : c.value}</Text>} />)}</Sec></Stack>
            <Patrol />
          </Stack>
        </Grid>
        <Stack ref={trend} data-trends>
          <Sec bare name={t`走势`} note={t`点图上一处，这一刻的各项一起看`} acts={
            <Menu label={t`走势，更多操作`} items={[
              { label: t`定位越线时刻`, disabled: !crossed, note: crossed ? t`${time(crossed.trace! * 60)}，${crossed.title}` : t`没有可确认的越线时刻`, onSelect: () => locate(crossed!) },
              ...metrics.map((which, i) => ({ label: t`固定${shown[which].name}最高的时间点`, divider: !i, disabled: highest(which) === undefined, onSelect: () => setPin(highest(which)) })),
              held !== undefined && { label: t`解除固定`, divider: true, onSelect: () => setPin(undefined) },
            ]} />
          }>
            <Stack className="gap-4 pt-1">
              <Grid className={CHARTS}>
                {metrics.map((which) => (
                  <Stack key={which} data-trend={which} className={WIDE[which]}>
                    {chart(which, {
                      lead: <Title level={4}>{shown[which].name}</Title>,
                      acts: <Button size="xs" variant="ghost" aria-label={t`放大${shown[which].name}`} onClick={() => { setMetric(which); setOpen("chart"); }}>{t`放大`}</Button>,
                    })}
                  </Stack>
                ))}
              </Grid>
              {held !== undefined && (
                <Stack className="gap-1" data-held={held}>
                  <Flex className="k-tail"><Text size="xs" strong className="tabular-nums">{t`固定在 ${time(held * 60)}`}</Text><Grow /><Button variant="ghost" size="xs" onClick={() => setPin(undefined)}>{t`解除固定`}</Button></Flex>
                  <Facts of={[...devices.map((d) => [t`${d.Name} 每核负载`, load(at?.Load?.[d.ID])] as [string, string]), ...devices.map((d) => [t`${d.Name} 会话`, sessions(d)] as [string, string]), ...names.map((name, i) => [name, ms(at?.Latency[i])] as [string, string]), [t`在线设备`, at?.Online ?? "—"], [t`执行中`, at?.Active ?? "—"]]} />
                </Stack>
              )}
              <Text block size="xs" tone="faint" data-samples>{r.HistoryGap ? t`历史读取不完整` : t`每分钟采样`} · {t`${span} 分钟里有 ${rows.filter(Boolean).length} 次`} · {t`断开处没有读数`} · {Intl.DateTimeFormat().resolvedOptions().timeZone}</Text>
            </Stack>
          </Sec>
        </Stack>
      </Column>
      {open === "alerts" ? (
        <Dialog open onOpenChange={() => setOpen(undefined)} title={t`全部告警`} note={stale ? t`下面是 ${stamp(r.At)} 的情况。` : undefined}><Rows>{alerts.length ? alerts.map(alertRow) : nothing}</Rows></Dialog>
      ) : open === "chart" ? (
        <Dialog open size="xl" onOpenChange={() => setOpen(undefined)} title={shown[metric].name} note={metric === "given" ? t`新对话和换了设备的对话，包括你指定设备的。同一条对话在原设备上重开的不算。` : metric === "turns" ? t`正在执行和排队的会话，调度按它和负载挑设备。每分钟采样，缺测时曲线断开。` : t`每分钟采样，缺测时曲线断开。`}>
          {chart(metric, { tall: true, lead: <Pick label={t`看什么`} value={metric} onChange={(v) => setMetric(v as Metric)} of={metrics.map((value) => ({ value, label: shown[value].name }))} /> })}
          <Facts wide of={shown[metric].series.map((s) => [s.label, s.sum !== undefined ? t`共 ${s.sum}` : [
            t`末值 ${say(s.values.at(-1), shown[metric].format)}`, t`峰值 ${say(peak(s.values), shown[metric].format)}`, s.limit !== undefined && t`预警线 ${shown[metric].format(s.limit)}`,
          ].filter(Boolean).join(" · ")])} />
        </Dialog>
      ) : open && <Detail c={open} r={r} stale={stale} onClose={() => setOpen(undefined)} locate={locate}
        chart={(c) => c.device ? chart("load", { only: c.device }) : c.metric === undefined ? null : chart(c.metric < 2 ? "ask" : "write")} />}
    </>
  );
}
const say = (n: Value, format: (n: number) => string) => n == null ? "—" : format(n);
const total = (of: Value[]) => of.some((v) => v != null) ? of.reduce<number>((n, v) => n + (v ?? 0), 0) : null;

const SORTS = { level: t`异常优先`, name: t`名字`, active: t`执行中`, load: t`每核负载`, memory: t`内存`, disk: t`磁盘已用`, version: t`版本` };
type Sort = keyof typeof SORTS;
const readOf = (d: Device, by: Sort): Value | string => by === "name" ? d.Name : by === "version" ? d.Version || null : by === "active" ? (d.Online ? d.Active : null) : by === "level" ? null : d.Resources?.[by];

function Devices({ r, onOpen }: { r: Report; onOpen: (c: Check) => void }) {
  const [only, setOnly] = useState(false), [sort, setSort] = useState<Sort>("level"), [up, setUp] = useState(false);
  const list = (r.Devices ?? []).map((d) => {
    const found = deviceChecks(r, d).sort((a, b) => b.level - a.level);
    return { d, level: found[0]?.level ?? -1, off: found.some((c) => c.level >= 0) };
  }).filter((x) => !only || x.off).sort((a, b) => {
    if (sort === "level") return (b.level - a.level || Number(b.d.Hub) - Number(a.d.Hub)) * (up ? -1 : 1);
    const x = readOf(a.d, sort), y = readOf(b.d, sort);
    if (x == null || y == null) return Number(x == null) - Number(y == null);
    return (up ? 1 : -1) * (typeof x === "number" && typeof y === "number" ? x - y : String(x).localeCompare(String(y), undefined, { numeric: true }));
  });
  const pick = (to: Sort) => { setSort(to); setUp(to === "name"); };
  return (
    <Stack data-devices>
      <Sec name={t`设备资源`} acts={<>
        <Button variant={only ? "secondary" : "ghost"} aria-pressed={only} onClick={() => setOnly(!only)}>{t`只看异常`}</Button>
        <Menu label={t`排序`} trigger={<Button variant="ghost">{t`排序`}</Button>} items={[
          ...(Object.keys(SORTS) as Sort[]).map((by) => ({ label: SORTS[by], checked: sort === by, onSelect: () => pick(by) })),
          { label: t`倒过来排`, checked: up !== (sort === "name"), divider: true, onSelect: () => setUp(!up) },
        ]} />
      </>}>
        {list.length ? list.map(({ d, level }) => {
          const v = d.Resources, read = v?.load != null && v.memory != null && v.disk != null;
          return (
            <Row key={d.ID} hooks={{ "data-device": d.Name }} title={<>{d.Name}{d.Hub && <Text size="xs" tone="faint" className="ml-2">{t`Alex 在这台`}</Text>}</>}
              lead={<Mark dashed={!d.Online} tone={level > 0 ? toneOf(level) : !d.Online ? "calm" : d.Active ? "live" : read ? "good" : "faint"} />}
              note={!d.Online ? t`离线，最后联系 ${stamp(d.Seen)}` : [d.Active > 0 && t`执行中 ${d.Active}`, t`每核负载 ${load(v?.load)}`, t`内存 ${whole(v?.memory)}`, t`磁盘 ${whole(v?.disk)}`, t`断开 ${d.Drops} 次`].filter(Boolean).join(" · ")}
              value={d.Version || "—"} opens={t`看 ${d.Name} 的详情`} onOpen={() => onOpen({ title: d.Name, level: -1, value: "", impact: "", device: d, facts: [] })} />
          );
        }) : <Row title={!r.Devices ? missing : only ? t`没有异常的设备` : t`没有设备`} />}
      </Sec>
    </Stack>
  );
}
const whole = (n: Value) => n == null ? "—" : Math.round(n) + "%";

/** 一项告警、一台设备或一个服务：影响、证据、去哪里处理。 */
function Detail({ c: asked, r, stale, locate, chart, onClose }: { c: Check; r: Report; stale: boolean; locate: (c: Check) => void; chart: (c: Check) => React.ReactNode; onClose: () => void }) {
  // 开着的时候读数在更新，写的是最新的那一份。
  const d = asked.device && (r.Devices?.find((x) => x.ID === asked.device!.ID) ?? asked.device), c = d ? { ...asked, device: d } : checks(r).services.find((x) => x.title === asked.title) ?? asked;
  // 从设备那一行打开的，把它现在的每一项问题都列出来。
  const found = d && c.title === d.Name ? deviceChecks(r, d).sort((a, b) => b.level - a.level) : [], crossing = [c, ...found].find((x) => x.trace !== undefined && x.trace > r.History.at(-1)!.Minute - 1440);
  const v = d?.Resources, ink = c.level === 2 ? "bad" : c.level === 1 ? "warn" : "soft", Box = d ? Drawer : Dialog;
  return (
    <Box open onOpenChange={onClose} title={c.title} note={stale ? t`下面是 ${stamp(r.At)} 的情况。` : undefined}
      foot={(c.at || d) && <Go variant="secondary" to={d ? "/nodes/" + encodeURIComponent(d.ID) : c.at!.to}>{d ? t`去设备` : c.at!.name}</Go>}>
      {(c.level > 0 || (!d && c.value)) && <Stack className="gap-1">{!d && c.value && c.metric === undefined && <Text tone={ink}>{c.value}</Text>}{c.impact && <Text size="xs" tone={c.metric === undefined && !d ? "soft" : ink}>{c.impact}</Text>}</Stack>}
      {found.length > 0 && <Rows label={t`现在的问题`}>{found.map((x) => <Row key={x.title} title={x.title.slice(d!.Name.length + 3)} note={x.impact} lead={<Mark tone={toneOf(x.level)} />} />)}</Rows>}
      {crossing ? <Flex><Button onClick={() => locate(crossing)}>{t`定位 ${time(crossing.trace! * 60)} 越线时刻`}</Button></Flex> : [c, ...found].some((x) => x.timed) && <Text size="xs" tone="faint">{t`没有可确认的越线时刻`}</Text>}
      {chart(c)}
      {c.list ? <Rows>{c.facts.map(([name, value], i) => <Row key={i} title={name} note={String(value)} />)}</Rows> : <Facts wide of={c.facts} />}
      {d && (
        <>
          <Sec name={t`进程占用`}>{d.Work?.length
            ? d.Work.map((w) => <Row key={w.Thread} title={w.Title || w.Thread} to={"/c/" + encodeURIComponent(w.Thread)} leaves value={w.Usage ? `CPU ${pct(w.Usage.cpu)} · ${size(w.Usage.rss)}` : missing} />)
            : <Row title={<Text tone="soft">{d.Online && !d.Active ? t`没有执行中的任务` : missing}</Text>} />}</Sec>
          <Facts wide of={[
            [t`最后联系`, stamp(d.Seen)], [t`未完成`, d.Unfinished ?? missing], [t`等待批准`, d.Waiting], [t`排队`, d.Queued],
            [t`断开`, t`近 24 小时 ${d.Drops} 次`],
            [t`版本`, `${d.Version || missing} / Hub ${r.HubVersion}`], [t`版本落后`, d.Behind ? d.Lag == null ? missing : t`${Math.floor(d.Lag / 3600)} 小时` : t`没有落后`],
            [t`每核负载`, `${load(v?.load)} · ${v?.cores ?? "—"} ${t`逻辑核`}`],
            [t`内存`, v?.memory == null ? missing : (v.ram ? `${size((v.ram * v.memory) / 100)} / ${size(v.ram)} · ` : "") + pct(v.memory)],
            [t`工作盘剩余`, v?.free == null ? missing : size(v.free) + (v.capacity ? " / " + size(v.capacity) : "")],
          ]} />
          <Text block size="xs" tone="faint">{t`每核负载是 5 分钟平均负载除以逻辑核数。`}</Text>
          <Sec name={t`执行器`}>{d.Executors?.length ? d.Executors.map((a) => <Row key={a.Name} title={a.Name} lead={<Mark tone={a.State === "healthy" ? "good" : a.State === "offline" ? "calm" : "warn"} />} value={stateText(a.State)} />) : <Row title={<Text tone="soft">{missing}</Text>} />}</Sec>
        </>
      )}
    </Box>
  );
}
