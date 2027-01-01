import { t } from "@lingui/core/macro";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Download } from "lucide-react";
import { useState } from "react";
import { api, type BudgetStatus, type CacheSample, type QuotaTold, type TelemetryUsageReport, type UsageDailyPoint, type UsageTotals } from "@/api/client";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { Chart, Heat, Meter, type Series } from "@/components/kit/chart";
import { Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { Chips, Pick, TextField } from "@/components/kit/form";
import { Flex, Grid, Grow, Stack, Text } from "@/components/kit/layout";
import { Column, Notice, Sec, Tools, useView } from "@/components/kit/page";
import { Facts, Fold, Glyph, Mark, Row, Stats } from "@/components/kit/parts";
import { toast } from "@/components/shell/Toast";
import { isUnread, Reading, Unread } from "@/components/Unread";
import { locale } from "@/i18n";
import { many, unitFor } from "@/lib/amount";
import { dayName, WEEK } from "@/lib/schedule";
import { costSuffix, coverage, price, reportedUSD } from "@/lib/usageCost";
import { clockTime } from "@/lib/workStatus";
import { SIDES } from "./Board";
import { exportUsage } from "./csv";
import { workName } from "./model";

export const RANGES = ["7d", "24h", "30d", "90d"] as const;
export const FROM = ["all", "owner", "alex", "schedule", "other", "unknown"] as const;
const called = (harness: string) => harness && harness !== "unknown" ? HARNESS_DISPLAY[harness]?.label ?? harness : t`来源未知`;
const percent = (n: number, digits = 1) => (n * 100).toFixed(digits) + "%";

export function Use() {
  const [range, setRange] = useView("range", RANGES), [from, setFrom] = useView("from", FROM), origin = from === "all" ? "" : from;
  const report = useQuery({ queryKey: ["telemetryUsage", range, origin], queryFn: () => api.telemetryUsage(range, origin), refetchInterval: 15_000, placeholderData: keepPreviousData });
  const heat = useQuery({ queryKey: ["telemetryUsage", "90d", origin], queryFn: () => api.telemetryUsage("90d", origin), refetchInterval: 60_000, placeholderData: keepPreviousData });
  const budget = useQuery({ queryKey: ["budget"], queryFn: api.budget, refetchInterval: 15_000 });
  const r = report.data, old = report.isPlaceholderData;
  return (
    <>
      <Tools>
        <Pick label={t`时段`} value={range} onChange={(v) => setRange(v as typeof range)} of={[{ value: "24h", label: t`近 24 小时` }, { value: "7d", label: t`近 7 天` }, { value: "30d", label: t`近 30 天` }, { value: "90d", label: t`近 90 天` }]} />
        <Pick label={t`谁发起的`} value={from} onChange={(v) => setFrom(v as typeof from)} of={[
          { value: "all", label: t`谁发起的都算` }, { value: "owner", label: t`你` }, { value: "alex", label: t`Alex 自己` }, { value: "schedule", label: t`定时任务` }, { value: "other", label: t`别人` }, { value: "unknown", label: t`早期记录，发起人未知` },
        ]} />
        <Grow />
        <Button icon={<Download />} disabled={!r || old} onClick={() => exportUsage(r!)}>{t`导出 CSV`}</Button>
      </Tools>
      <Column wide>
        <Paused b={budget.data} />
        {isUnread(report) ? <Unread of={report} /> : !r ? <Reading of={report} /> : <Totals of={r.totals} />}
        <Grid className={SIDES}>
          <Stack className={"gap-8" + (old ? " opacity-60" : "")} aria-busy={old || undefined} data-part>
            {r && <><Daily of={r.daily} /><Work key={range + from} of={r} /><Shares of={r} /></>}
          </Stack>
          <Stack className="gap-8" data-part>
            {(heat.data ?? r) && <Days of={(heat.data ?? r)!.daily} />}
            <Quotas />
            <Budget of={budget} />
          </Stack>
        </Grid>
      </Column>
    </>
  );
}

const sample = (s: CacheSample) => s?.input ? t`${percent(s.read / s.input)}，${s.records} 条` : t`暂无记录`;
function Totals({ of: u }: { of: UsageTotals }) {
  const cost = reportedUSD(u) !== undefined;
  const rest = [u.interrupted_runs > 0 && t`中断 ${u.interrupted_runs}`, u.quota_runs > 0 && t`额度暂停 ${u.quota_runs}`, u.unknown_runs > 0 && t`结果不明 ${u.unknown_runs}`].filter(Boolean);
  return (
    <Stack className="gap-3" data-totals>
      <Stats side of={[
        { name: t`输入`, value: many(u.input_tokens), note: u.input_tokens ? t`缓存命中 ${percent(u.cache_hit_rate)}` : t`还没有用量` },
        { name: t`输出`, value: many(u.output_tokens), note: t`${u.runs.toLocaleString(locale)} 条用量记录` },
        { name: t`费用`, value: cost ? price(u) : t`未上报`, quiet: !cost, note: cost ? coverage(u) || t`执行器上报的合计` : t`用的是订阅额度，不等于免费` },
        { name: t`结果`, value: t`${u.succeeded_runs} 成 · ${u.failed_runs} 败`, note: rest.length ? rest.join("，") : t`没有中断的` },
      ]} />
      <Flex className="k-head">
        <Fold name={t`缓存和结果的明细`}>
          <Stack className="gap-3 pt-2 pb-1">
            <Facts of={[
              [t`合计`, many(u.input_tokens + u.output_tokens)], [t`缓存读`, many(u.cached_input_tokens)], [t`缓存写`, many(u.cache_write_tokens)],
              [t`会话首条命中`, sample(u.first)], [t`后续命中`, sample(u.subsequent)], [t`有缓存读取的记录`, u.runs ? percent(u.prefix_reuse_rate) : "—"],
            ]} />
            <Facts of={[
              [t`有结果的会话`, u.sessions], [t`做完`, u.succeeded_runs], [t`失败`, u.failed_runs], [t`中断`, u.interrupted_runs], [t`额度暂停`, u.quota_runs], [t`结果不明`, u.unknown_runs],
            ]} />
            <Text block size="xs" tone="faint">{t`每个会话只统计最后一次状态。命中率是缓存读取量除以总输入量，一轮可能上报多次。`}</Text>
          </Stack>
        </Fold>
      </Flex>
    </Stack>
  );
}

// 一个执行器一直是同一种颜色，不看它排第几。
const SLOTS: Record<string, 1 | 2 | 3 | 4 | 5> = { codex: 1, cc: 2, claude: 2, agy: 3, antigravity: 3, cursor: 4, opencode: 5 };
const amount = (d: UsageDailyPoint) => d.input_tokens + d.output_tokens;
function Daily({ of: days }: { of: UsageDailyPoint[] }) {
  const kinds = [...new Set(days.flatMap((d) => Object.keys(d.by_harness ?? {}).filter((k) => d.by_harness[k]! > 0)))], own = kinds.filter((k) => SLOTS[k]).sort((a, b) => SLOTS[a]! - SLOTS[b]!), other = kinds.filter((k) => !SLOTS[k]);
  const unit = unitFor(Math.max(0, ...days.map(amount)));
  const scaled = (n: number) => Number((n / unit.by).toPrecision(4));
  // 没写是哪个执行器报的，归到其他，一天的总数才对得上。
  const rest = days.map((d) => Math.max(0, amount(d) - own.reduce((n, k) => n + (d.by_harness?.[k] ?? 0), 0)));
  const series: Series[] = [
    ...own.map((k) => ({ label: called(k), slot: SLOTS[k], values: days.map((d) => scaled(d.by_harness?.[k] ?? 0)) })),
    ...(rest.some(Boolean) ? [{ label: other.length === 1 ? called(other[0]!) : t`其他`, slot: 6 as const, values: rest.map(scaled) }] : []),
  ];
  return (
    <Stack data-usage-daily>
      <Sec bare name={t`每天用了多少`} note={t`输入含缓存读取`}>
        {series.length ? <Chart bar label={t`每天用了多少`} unit={unit.word ? t`${unit.word} token` : "token"} labels={days.map((d) => d.day.slice(5, 10))} series={series} /> : <Text block size="xs" tone="faint" className="py-2">{t`这段时间还没有用量。`}</Text>}
      </Sec>
    </Stack>
  );
}

const FIRST = 6;
function Work({ of: r }: { of: TelemetryUsageReport }) {
  const [most, setMost] = useState(FIRST), rows = r.by_work ?? [];
  return (
    <Stack className="gap-1">
      <Sec name={t`花在哪些事上`} note={t`同一事项的对话算在一起`}>
        {rows.length ? rows.slice(0, most).map((w) => (
          <Row key={w.kind + w.key} title={workName(w)} hooks={{ "data-usage-work": w.key }} to={w.kind === "mission" ? "/missions/" + w.key : w.kind === "thread" ? "/c/" + w.key : undefined}
            value={t`${many(w.total_tokens)} token`}
            note={[w.kind === "mission" ? t`事项` : w.kind === "thread" ? t`对话` : t`其他来源`, w.unknown_turns ? t`未记录轮数` : t`${w.turns} 轮`, t`${w.runs} 条记录`, reportedUSD(w) !== undefined && price(w), coverage(w)].filter(Boolean).join(" · ")} />
        )) : <Row title={<Text tone="soft">{t`这段时间还没有用量。`}</Text>} />}
      </Sec>
      {rows.length > most && <Flex className="k-head"><Button variant="ghost" onClick={() => setMost(most + 20)}>{t`再看 ${Math.min(20, rows.length - most)} 件`}</Button></Flex>}
    </Stack>
  );
}

const KINDS = ["harness", "model", "node"] as const;
function Shares({ of: r }: { of: TelemetryUsageReport }) {
  const [by, setBy] = useView("by", KINDS), rows = r[`by_${by}`], all = r.totals.input_tokens + r.totals.output_tokens;
  return (
    <Stack className="gap-1" data-usage-shares={by}>
      <Sec name={t`分别用了多少`} acts={<Chips label={t`按什么分`} value={by} onChange={setBy} of={[{ value: "harness", label: t`执行器` }, { value: "model", label: t`模型` }, { value: "node", label: t`设备` }]} />}>
        {rows.length ? rows.map((row) => {
          const logo = by === "harness" ? row.key : row.harness, share = all ? row.total_tokens / all : 0;
          return (
            <Row key={by + row.key} lead={logo ? <Glyph><ExecutorLogo executor={logo} size="xs" variant="glyph" /></Glyph> : undefined} title={by === "harness" ? called(row.key) : row.label}
              value={<><Meter value={share} /><Text size="xs" tone="soft" className="w-9 text-right">{share > 0 && share < .01 ? "<1" : Math.round(share * 100)}%</Text><Text size="xs" className="w-16 text-right">{many(row.total_tokens)}</Text></>}
              note={[t`${row.runs} 条记录`, t`缓存命中 ${row.input_tokens ? percent(row.cached_tokens / row.input_tokens) : "—"}`, t`缓存读 ${many(row.cached_tokens)}`, reportedUSD(row) !== undefined && price(row), coverage(row)].filter(Boolean).join(" · ")} />
          );
        }) : <Row title={<Text tone="soft">{t`这段时间还没有用量。`}</Text>} />}
      </Sec>
      {r.by_harness.map((row) => !!row.restarts && <Text key={row.key} block size="xs" tone="warn">{t`${called(row.key)} 报的累计用量变小过 ${row.restarts} 次，已从能对上的那次接着算。经常出现时，这里的数可能不准。`}</Text>)}
    </Stack>
  );
}

const DAYS = 72;
const iso = (d: Date) => [d.getFullYear(), d.getMonth() + 1, d.getDate()].map((n) => String(n).padStart(2, "0")).join("-");
function Days({ of: daily }: { of: UsageDailyPoint[] }) {
  const byDay = new Map(daily.map((d) => [d.day.slice(0, 10), d])), today = new Date();
  const list = Array.from({ length: DAYS }, (_, i) => {
    const at = new Date(today.getFullYear(), today.getMonth(), today.getDate() - (DAYS - 1 - i)), key = iso(at), d = byDay.get(key);
    return { key, at, d, tokens: d ? amount(d) : 0, runs: d?.runs ?? 0 };
  });
  const top = list.reduce((a, b) => b.tokens > a.tokens ? b : a), used = list.filter((x) => x.runs || x.tokens), sum = used.reduce((n, x) => n + x.tokens, 0);
  const level = (x: (typeof list)[number]) => x.tokens > 0 ? x.tokens / top.tokens > .75 ? 4 : x.tokens / top.tokens > .45 ? 3 : x.tokens / top.tokens > .2 ? 2 : 1 : x.runs ? 1 : 0;
  const fact = (name: string, value: string, note: string) => <Stack className="items-end gap-0 text-right"><Text size="xs" tone="soft">{name}</Text><Text strong className="tabular-nums">{value}</Text><Text size="xs" tone="soft" className="tabular-nums">{note}</Text></Stack>;
  return (
    <Stack data-heat>
      <Sec bare name={t`72 天热力图`}>
        <Heat label={t`近 72 天用量热力图`} from={(list[0]!.at.getDay() + 6) % 7} week={WEEK.map((day) => dayName(day)!)}
          idle={used.length ? t`近 ${DAYS} 天里有 ${used.length} 天用过` : t`近 ${DAYS} 天还没有用量`}
          of={list.map((x) => ({ key: x.key, level: level(x), words: t`${x.key} · ${many(x.tokens)} token（缓存 ${many(x.d?.cached_tokens ?? 0)}）· ${x.runs} 条记录${costSuffix(x.d)}` }))}>
          {used.length > 0 && <Stack className="gap-3">{fact(t`最多的一天`, many(top.tokens), top.key.slice(5))}{fact(t`平均每天`, many(Math.round(sum / used.length)), t`用过的 ${used.length} 天`)}</Stack>}
        </Heat>
      </Sec>
    </Stack>
  );
}

function windowOf({ minutes = 0, for: only }: QuotaTold) {
  const hours = Math.round(minutes / 60), name = hours === 168 ? t`每周额度` : hours >= 24 ? t`${Math.round(hours / 24)} 天额度` : hours ? t`${hours} 小时额度` : t`额度`;
  return only ? t`${name}（${only}）` : name;
}
/** 只写它报过的。过了恢复时刻还没再报，就说没再报，不当它已经满了。 */
const backAt = (q: QuotaTold, now: number) => !q.resets_at ? t`没报几点恢复` : Date.parse(q.resets_at) > now ? t`${clockTime(q.resets_at)} 恢复` : t`报的是 ${clockTime(q.resets_at)} 恢复，之后没再报`;
function Quotas() {
  const q = useQuery({ queryKey: ["quotas"], queryFn: api.quotas, refetchInterval: 15_000 });
  const row = (h: string, told?: QuotaTold) => {
    const left = told?.used === undefined ? undefined : Math.max(0, Math.floor(100 - told.used * 100 + 1e-6));
    return (
      <Row key={h + told?.name + told?.for} hooks={{ "data-quota": h }} title={told ? `${called(h)} ${windowOf(told)}` : called(h)}
        lead={<Mark dashed={left === undefined} tone={left === undefined ? "calm" : left === 0 ? "bad" : left < 20 ? "warn" : "good"} value={left === undefined ? undefined : Math.min(.99, left / 100)} />}
        value={!told ? t`没报过` : left === undefined ? t`没报剩多少` : t`剩 ${left}%`}
        note={told ? t`${backAt(told, q.dataUpdatedAt)}，${clockTime(told.at)} 报的` : h === "cc" || h === "claude" ? t`多在快用完时才报` : undefined} />
    );
  };
  return (
    <Stack data-quotas>
      <Sec name={t`账号额度`} note={t`执行器最近一次报的`} bare={!q.data}>
        {!q.data ? <Reading of={q} /> : q.data.length ? q.data.flatMap(({ harness, told }) => told.length ? told.map((one) => row(harness, one)) : [row(harness)]) : <Row title={<Text tone="soft">{t`没有能用的执行器。`}</Text>} />}
      </Sec>
    </Stack>
  );
}

function usePatch<T>(go: (body: T) => Promise<BudgetStatus>, done: () => void) {
  const qc = useQueryClient();
  return useMutation({ mutationFn: go, onSuccess: () => { done(); void qc.invalidateQueries({ queryKey: ["budget"] }); } });
}
/** 停着的时候这是第一件要知道的，放在最上面，按钮也只在这里。 */
function Paused({ b }: { b?: BudgetStatus }) {
  const resume = usePatch<void>(() => api.resumeBudget(), () => toast(t`自动任务已恢复`));
  if (!b?.paused) return null;
  return (
    <Notice data-budget-stopped tone="bad" title={t`已自动暂停：${b.pause_reason || t`到了每日预算`}`} act={<Button variant="primary" loading={resume.isPending} onClick={() => resume.mutate()}>{t`恢复自动派发`}</Button>}>
      {t`定时任务和事项的自动推进都在等，你自己发的照常处理。恢复后再花满一个上限会再停。`}{resume.isError && <Text block size="xs" tone="bad">{resume.error.message}</Text>}
    </Notice>
  );
}
function Budget({ of: q }: { of: ReturnType<typeof useQuery<BudgetStatus>> }) {
  const b = q.data, [edit, setEdit] = useState(false), part = b && b.daily_cost_limit_usd > 0 ? b.daily_spend_usd / b.daily_cost_limit_usd : undefined;
  return (
    <Stack data-budget>
      <Sec name={t`每日预算`} bare={!b} acts={b && <Button variant="ghost" onClick={() => setEdit(true)}>{t`改上限`}</Button>}>
        {!b ? <Reading of={q} /> : (
          <Row hooks={{ "data-budget-spent": "" }} title={part === undefined ? t`今天 ${price(b)}，不限额` : t`今天 ${price(b)} / $${b.daily_cost_limit_usd.toFixed(2)}`} lead={<Mark tone={b.paused ? "bad" : part !== undefined && part >= .8 ? "warn" : "good"} />}
            value={b.paused ? <Text size="xs" tone="bad">{t`已暂停`}</Text> : part === undefined ? undefined : <><Meter value={part} tone={part >= .8 ? "warn" : undefined} />{Math.round(part * 100)}%</>}
            note={<Stack className="gap-0.5 leading-5"><Text size="xs" tone="soft">{coverage(b) || t`只算报了费用的`}</Text><Text size="xs" tone={b.consecutive_usage_unknown >= b.max_consecutive_usage_unknown ? "warn" : "soft"}>{t`连续 ${b.consecutive_usage_unknown} 轮没报用量，满 ${b.max_consecutive_usage_unknown} 轮提醒`}</Text></Stack>} />
        )}
      </Sec>
      {edit && b && <Limit b={b} onClose={() => setEdit(false)} />}
    </Stack>
  );
}
function Limit({ b, onClose }: { b: BudgetStatus; onClose: () => void }) {
  const [limit, setLimit] = useState(String(b.daily_cost_limit_usd ?? 0)), [miss, setMiss] = useState(String(b.max_consecutive_usage_unknown ?? 3));
  const fine = limit.trim() !== "" && Number.isFinite(Number(limit)) && Number(limit) >= 0, whole = Number.isSafeInteger(Number(miss)) && Number(miss) >= 1;
  const save = usePatch(api.updateBudget, () => { onClose(); toast(t`已保存`); });
  return (
    <Dialog open hold onOpenChange={onClose} title={t`每日预算`} note={t`花到上限就暂停自动任务，你自己发的照常处理。Codex 和 Antigravity 不报价格时，它们的花费算不进上限。`}
      foot={<><Button onClick={onClose}>{t`取消`}</Button><Button variant="primary" loading={save.isPending} disabled={!fine || !whole} onClick={() => save.mutate({ daily_cost_limit_usd: Number(limit), max_consecutive_usage_unknown: Number(miss) })}>{t`保存`}</Button></>}>
      <TextField type="number" min="0" step="any" name={t`每日费用上限（美元）`} value={limit} onChange={setLimit} note={t`0 表示不限额`} error={!fine && t`请输入非负金额，明确填 0 表示不限额`} />
      <TextField type="number" min="1" name={t`连续几轮拿不到用量时提醒`} value={miss} onChange={setMiss} note={t`只提醒，不暂停`} error={!whole && t`请输入正整数`} />
      {save.isError && <Text block size="xs" tone="bad" role="alert">{save.error.message}</Text>}
    </Dialog>
  );
}
