import { t } from "@lingui/core/macro";
import type { UsageWork } from "@/api/client";

export type Value = number | null | undefined;
export type Point = { Minute: number; Online: Value; Active: Value; Load?: Record<string, number>; Turns?: Record<string, number>; Drops?: Record<string, number>; Latency: Value[]; Slow?: string };
export type Device = {
  ID: string;
  Name: string;
  Version: string;
  Hub: boolean;
  Online: boolean;
  Seen: number;
  Active: number;
  Queued: number;
  Waiting: number;
  Unfinished: Value;
  Drops: number;
  Behind: boolean;
  Incompatible: boolean;
  Lag: Value;
  Resources: {
    load?: number;
    memory?: number;
    disk?: number;
    free?: number;
    cores?: number;
    ram?: number;
    capacity?: number;
  } | null;
  Work: { Thread: string; Title: string; Usage: { cpu: number; rss: number } | null }[] | null;
  Executors: { Name: string; State: string }[] | null;
};
export type Report = {
  At: number;
  Started: number;
  History: Point[];
  HistoryGap: boolean;
  Devices: Device[] | null;
  /** 每台设备每分钟新分到几条会话。同一条对话在原设备上重开的不算 */
  Assigned: Record<string, Record<number, number>> | null;
  HubVersion: string;
  DB: boolean;
  RSS: Value;
  Size: Value;
  Backup: Value;
  Feishu: {
    Enabled: boolean;
    Connected: boolean | null;
    Checked: boolean;
    Mode: string;
    Since: number;
    Missing: string[] | null;
  } | null;
  Messages: {
    Sent: number;
    Failed: number;
    Pending: number;
    Review: number;
    Canceled: number;
    Failures: Record<number, number>;
    FailedAt: number[] | null;
    Oldest: number;
    ByMinute: Record<number, number>;
  } | null;
  Schedules: { Name: string; State: string; Failures: number; Skipped: number; Last: number }[] | null;
};
export const missing = t`未采集`;
export const time = (sec: number) => new Date(sec * 1000).toTimeString().slice(0, 5);
export const stamp = (sec: Value) =>
  sec
    ? new Date(sec * 1000).toLocaleString(undefined, {
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
        hour12: false,
      })
    : missing;
export const pct = (n: Value) => (n == null ? "—" : n.toFixed(1) + "%");
export const load = (n: Value) => (n == null ? "—" : n.toFixed(2) + "×");
export const ms = (n: Value) => (n == null ? "—" : (n < 1 ? n.toFixed(3) : +n.toFixed(1)) + " ms");
export const size = (b: Value) =>
  b == null ? missing : b > 1e9 ? (b / 1e9).toFixed(1) + " GB" : (b / 1e6).toFixed(1) + " MB";
export const peak = (a: Value[]) => {
  const v = a.filter((x): x is number => x != null);
  return v.length ? Math.max(...v) : null;
};
export const limits = [500, 500, 100, 200];
/** 要连着超线几分钟才算。推送和负载一会儿高一会儿低是常事，不用惊动人。 */
const LASTING = [1, 5, 1, 1], LOAD_LASTING = 10;
export const names = [t`请求 p95`, t`推送 p95`, t`写入等待 p95`, t`点按 p75`];
export const spans = [15, 60, 360, 1440];
export const spanNames = [t`近 15 分钟`, t`近 1 小时`, t`近 6 小时`, t`近 24 小时`];
export type Fact = [string, string | number];
export type Check = {
  title: string;
  value: string;
  level: number;
  impact: string;
  facts: Fact[];
  device?: Device;
  metric?: number;
  trace?: number;
  /** 量的是一条曲线，越线有个时刻 */
  timed?: boolean;
  /** 各项是一份名单，名字长短不一 */
  list?: boolean;
  /** 名单里出了问题的那几项。没写就是全部都算 */
  bad?: Fact[];
  /** 在哪里处理 */
  at?: { to: string; name: string };
};

// How long the latest readings in a row have been over the limit, when that is long enough to
// tell. This minute may have no reading yet. A transition needs two consecutive observations:
// an already-high first reading, or a return from offline, cannot establish the crossing time.
function over(history: Point[], read: (p: Point) => Value, limit: number, lasting = 1) {
  let last = history.length - 1;
  if (lasting > 1 && last > 0 && read(history[last]!) == null) last--;
  let i = last;
  const joined = () => i === last || history[i]!.Minute + 1 === history[i + 1]!.Minute;
  for (; i >= 0 && joined(); i--) {
    const x = read(history[i]!);
    if (x == null || x <= limit) break;
  }
  const run = history.slice(i + 1, last + 1);
  if (!run.length || run.length < lasting) return;
  return { run, trace: i >= 0 && joined() && read(history[i]!) != null ? run[0]!.Minute : undefined };
}
export function deviceChecks(r: Report, d: Device) {
  const list: Check[] = [];
  function add(title: string, impact: string, level = 1, curve: Pick<Check, "trace" | "timed"> = {}) {
    list.push({ title: d.Name + " · " + title, level, impact, ...curve, device: d, value: "", facts: [] });
  }
  const v = d.Resources;
  if (d.Incompatible) add(t`协议不兼容`, t`更新到兼容版本后才能连接`, 2);
  else if (!d.Online)
    add(
      t`设备离线`,
      d.Unfinished
        ? t`还有未完成的任务` + " · " + d.Unfinished
        : d.Unfinished == null
          ? t`任务状态未知`
          : t`最后联系` + " " + stamp(d.Seen),
      d.Unfinished ? 2 : r.At - d.Seen >= 900 ? 1 : 0,
    );
  if (d.Drops > 3) add(t`频繁断线`, t`近 24 小时断开 ${d.Drops} 次`);
  if (d.Lag != null && d.Lag > 86400) add(t`版本落后`, t`与 Hub 版本相差超过一天`);
  const busy = v?.load != null && v.load > 1.25 && over(r.History, (p) => p.Load?.[d.ID], 1.25, LOAD_LASTING);
  if (busy)
    add(
      t`负载过高`,
      load(v!.load) + " > 1.25× · " + t`已连续 ${busy.run.length} 分钟` + " · " + t`任务可能变慢`,
      1,
      { timed: true, trace: busy.trace },
    );
  if (v?.memory != null && v.memory > 90) add(t`内存紧张`, pct(v.memory) + " > 90% · " + t`任务可能变慢`);
  // 看还剩多少，不看用掉几成：大盘用掉九成也还剩很多。
  if (v?.free != null && v.free < 20e9) add(t`磁盘空间不足`, t`剩余 ${size(v.free)}` + " · " + t`可能无法写入工作目录`, v.free < 5e9 ? 2 : 1);
  if (d.Online && [v?.load, v?.memory, v?.disk, v?.free].some((x) => x == null))
    add(t`缺少资源读数`, t`等待设备上报`, -1);
  if (d.Online && d.Executors?.some((a) => a.State !== "healthy")) add(t`执行器受限`, t`请查看执行器状态`, 0);
  return list;
}
/** 一条告警凭的是什么，交给 Alex 去查时带上。断线写明每一次的时刻，才对得上换版和重启。 */
export function evidence(r: Report, c: Check) {
  const d = c.device, lines = [c.impact, ...(c.bad ?? c.facts).map(([name, value]) => name + "：" + value)];
  if (d) {
    const drops = r.History.filter((p) => p.Drops?.[d.ID]).map((p) => stamp(p.Minute * 60).slice(0, -3));
    lines.push(t`版本` + " " + (d.Version || missing) + " · " + (d.Online ? t`在线` : t`离线`) + " · " + t`最后联系` + " " + stamp(d.Seen));
    if (drops.length) lines.push(t`断开的时刻` + "：" + drops.join(t`、`));
  }
  if (c.trace !== undefined) lines.push(t`越线时刻` + " " + stamp(c.trace * 60));
  return lines.filter(Boolean);
}
const states: Record<string, string> = {
  healthy: t`可用`,
  offline: t`离线`,
  needs_auth: t`未登录`,
  unavailable: t`不可用`,
  degraded: t`探测异常`,
  rate_limited: t`冷却中`,
  quota: t`额度用完`,
  half_open: t`等待重试`,
  done: t`成功`,
  failed: t`失败`,
  overdue: t`已逾期`,
  missed: t`已错过`,
  stopped: t`已停止`,
  refused: t`未执行`,
  in_flight: t`执行中`,
  interrupted: t`中断`,
  needs_review: t`待核对`,
  silent: t`没动静`,
};
export const stateText = (key: string) => states[key] ?? missing;
export function checks(r: Report) {
  const { Feishu: f, Messages: m, Schedules: jobs, Devices: devices } = r;
  const alerts: Check[] = [],
    services: Check[] = [];
  function service(title: string, value: string, level: number, impact: string, facts: Fact[], { notify = true, ...also }: { notify?: boolean; list?: boolean; bad?: Fact[]; at?: Check["at"] } = {}) {
    const c: Check = { title, value, level, impact, facts, ...also };
    services.push(c);
    if (level > 0 && notify) alerts.push(c);
  }
  const db = r.DB ? t`读写通过` : t`读写失败`;
  service(
    t`Hub 和数据库`,
    r.DB ? size(r.RSS) : db,
    !r.DB ? 2 : (r.RSS ?? 0) > 2e9 ? 1 : r.RSS == null || r.Size == null ? -1 : 0,
    !r.DB ? t`状态可能无法保存` : t`进程内存超过 2 GB 时预警`,
    [
      [t`版本`, r.HubVersion],
      [t`最近启动`, stamp(r.Started)],
      [t`进程内存`, size(r.RSS)],
      [t`数据库大小`, size(r.Size)],
      [t`数据库探测`, db],
    ],
  );
  const lacks = f?.Missing ?? [];
  service(
    t`飞书连接`,
    !f || (f.Enabled && f.Connected == null)
      ? missing
      : !f.Enabled
        ? t`未启用`
        : !f.Connected
          ? t`未连接`
          : lacks.length
            ? t`缺少配置` + " · " + lacks.length
            : !f.Checked
              ? t`权限未知`
              : t`已连接`,
    !f?.Enabled || f.Connected == null ? -1 : !f.Connected ? (r.At - f.Since > 300 ? 2 : 1) : lacks.length ? 1 : f.Checked ? 0 : -1,
    !f?.Connected ? t`消息可能无法收发` : t`缺少权限或事件订阅时，部分消息可能收不到`,
    [
      [t`连接方式`, f?.Mode ?? missing],
      [t`连接`, f?.Connected == null ? missing : f.Connected ? t`已连接` : t`未连接`],
      [t`缺少权限或事件`, !f?.Checked ? missing : lacks.join(" · ") || t`无`],
    ],
    { at: { to: "/settings?section=feishu", name: t`去飞书设置` } },
  );
  const rate = m && m.Sent + m.Failed ? (m.Sent * 100) / (m.Sent + m.Failed) : null;
  service(
    t`消息投递`,
    !m
      ? missing
      : m.Failed
        ? t`失败` + " " + m.Failed
        : m.Review
          ? t`待核对` + " " + m.Review
          : m.Pending
            ? t`待发送` + " " + m.Pending
            : rate == null
              ? t`无记录`
              : t`无积压`,
    !m ? -1 : m.Failed ? 2 : m.Review || (m.Pending && r.At - m.Oldest > 300) ? 1 : rate == null ? -1 : 0,
    m?.Failed ? t`重试已耗尽，消息未送达` : t`待发送超过五分钟或恢复后需核对`,
    [
      [t`已送达`, m?.Sent ?? missing],
      [t`失败`, m?.Failed ?? missing],
      [t`待发送`, m?.Pending ?? missing],
      [t`待核对`, m?.Review ?? missing],
      [t`已取消`, m?.Canceled ?? missing],
      ...(m?.FailedAt ?? []).map((at): Fact => [t`未送达`, stamp(at)]),
      [t`送达率仅计最终成功与失败`, pct(rate)],
    ],
  );
  const failed =
    jobs?.filter(
      (j) =>
        j.Failures ||
        j.Skipped ||
        ["failed", "refused", "missed", "overdue", "interrupted", "needs_review", "stopped", "silent"].includes(j.State),
    ) ?? [];
  const job = (j: NonNullable<typeof jobs>[number]): Fact => [
    j.Name,
    [
      stateText(j.State),
      j.Failures ? t`连续失败` + " " + j.Failures : "",
      j.Skipped ? t`跳过` + " " + j.Skipped : "",
      j.Last ? stamp(j.Last) : "",
    ]
      .filter(Boolean)
      .join(" · "),
  ];
  service(
    t`定时任务`,
    !jobs
      ? missing
      : !jobs.length
        ? t`无任务`
        : failed.length
          ? t`异常` + " " + failed.length
          : jobs.filter((j) => j.State === "done").length + "/" + jobs.length + " " + t`成功`,
    failed.some((j) => j.Failures >= 3)
      ? 2
      : failed.length
        ? 1
        : jobs?.length && jobs.every((j) => j.State === "done")
          ? 0
          : -1,
    t`检查失败、错过、逾期或没动静的任务`,
    (jobs ?? []).map(job),
    { list: true, bad: failed.map(job), at: { to: "/automations", name: t`去自动化` } },
  );
  const all = devices?.flatMap((d) => d.Executors ?? []) ?? [],
    good = all.filter((x) => x.State === "healthy").length;
  const complete =
    devices?.every((d) => d.Executors != null && (!d.Online || d.Executors.length > 0)) &&
    !all.some((x) => x.State === "unknown");
  const exec = all.length && complete ? good + " / " + all.length : missing;
  service(
    t`执行器`,
    exec,
    !complete || !all.length ? -1 : good === 0 ? 2 : good < all.length ? 1 : 0,
    t`可接任务的执行器减少`,
    (devices ?? []).map((d) => [
      d.Name,
      d.Executors?.map((a) => a.Name + " · " + stateText(a.State)).join(" / ") || missing,
    ]),
    { notify: all.some((a) => a.State !== "healthy" && a.State !== "offline"), list: true, at: { to: "/settings?section=executors", name: t`去模型与执行器` } },
  );
  service(
    t`数据备份`,
    r.Backup ? new Date(r.Backup * 1000).toLocaleDateString() : missing,
    !r.Backup ? -1 : r.At - r.Backup > 604800 ? 2 : r.At - r.Backup > 86400 ? 1 : 0,
    t`同盘快照无法防止整盘损坏`,
    [[t`最近上线前快照`, stamp(r.Backup)]],
    { at: { to: "/settings?section=backup", name: t`去备份` } },
  );
  for (const d of devices ?? []) alerts.push(...deviceChecks(r, d).filter((x) => x.level > 0));
  limits.forEach((bound, i) => {
    const found = over(r.History, (p) => p.Latency[i], bound, LASTING[i]);
    if (!found) return;
    const v = found.run.at(-1)!.Latency[i], from = i === 1 ? [...new Set(found.run.flatMap((p) => p.Slow || []))] : [];
    alerts.push({
      title: names[i]!,
      value: ms(v),
      impact: [
        ms(v) + " > " + ms(bound),
        LASTING[i]! > 1 && t`已连续 ${found.run.length} 分钟`,
        from.length > 0 && t`页面开在 ${from.join(t`、`)}`,
        t`响应变慢`,
      ].filter(Boolean).join(" · "),
      level: 1,
      metric: i,
      timed: true,
      trace: found.trace,
      facts: [],
    });
  });
  return { alerts: alerts.sort((a, b) => b.level - a.level), services, rate };
}

export function workName(row: UsageWork): string {
  switch (row.kind) {
    case "mission": return row.label || t`未命名事项`;
    case "thread": return row.label || t`未命名对话`;
    case "internal": return row.key === "classifier" ? t`Alex 判断与归类` : t`Alex 生成标题`;
    default: return t`无法确定归属的记录`;
  }
}
