import { t } from "@lingui/core/macro";
import { ChevronDown, ArrowUpRight, LockKeyhole, RefreshCw } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "wouter";
import { reqJSON, webHeaders } from "@/api/client";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Switch } from "@/components/affect/switch-clean";
import { Button } from "@/components/affect/button-clean";
import { PageHead } from "@/components/shell/PageHead";
import { dailyPage } from "@/components/shell/pages";

type Source = { thread: string; message: string; at: string };
type Topic = { title: string; records: Source[]; timed: number; millis: number };
type Feedback = {
  enabled: boolean;
  report?: {
    from: string; through: string;
    recent: Topic[]; repeated: Topic[]; failures: Topic[];
    premises?: { title: string; before: Source; after: Source }[];
    inactive: { id: string; title: string; last: string }[];
  };
};

const endpoint = "/api/v1/settings/daily";
const hint = "text-[12.5px] leading-relaxed text-[var(--ink-3)]";
const records = "divide-y divide-[var(--hairline)]";
const link = "inline-flex min-h-11 items-center gap-1 text-[13px] font-medium text-[var(--ink)] hover:underline";
const sourceLink = (r: Source) => "/c/" + encodeURIComponent(r.thread) + "?reply=" + encodeURIComponent(r.message);

function duration({ millis, timed }: Topic) {
  if (!timed) return t`用时未记录`;
  if (millis < 1000) return t`不到 1 秒`;
  const seconds = Math.floor(millis / 1000);
  const minutes = Math.floor(seconds / 60);
  return minutes ? t`${minutes} 分钟` : t`${seconds} 秒`;
}

function Topics({ items, timed = false, empty }: { items: Topic[]; timed?: boolean; empty: string }) {
  if (!items.length) return <p className={hint}>{empty}</p>;
  return <div className={records}>
    {items.map((topic) => {
      const title = topic.title || t`未命名对话`;
      const count = topic.records.length;
      return (
        <details key={topic.records[0].message} data-daily-topic className="group text-[13px]">
          <summary className="flex min-h-12 cursor-pointer list-none items-center gap-2 py-2">
            <span className="min-w-0 flex-1 break-words font-medium text-[var(--ink)]">{title}</span>
            <span className="flex shrink-0 flex-wrap items-center gap-x-3 text-[var(--ink-2)] tabular-nums">
              {t`${count} 次`}
              {timed && <span>{duration(topic)}</span>}
            </span>
            <ChevronDown className="size-4 shrink-0 text-[var(--ink-3)] group-open:rotate-180" aria-hidden />
          </summary>
          <div className="mb-2 flex flex-wrap gap-x-4 rounded-lg bg-[var(--fill)] px-3">
            {topic.records.map((record, index) => {
              const number = count - index;
              return <Link key={record.message} href={sourceLink(record)} className={link}>
                <span className={hint}>{t`第 ${number} 次`}</span>{record.at}<ArrowUpRight className="size-3.5" aria-hidden />
              </Link>;
            })}
          </div>
        </details>
      );
    })}
  </div>;
}

function Report({ report }: { report: NonNullable<Feedback["report"]> }) {
  const { from, through, recent, repeated, failures, inactive } = report;
  return <div className="preferences-body flex flex-col gap-4" data-daily-report>
    <Card as="section" data-daily-recent>
      <CardHeader title={t`昨天到现在`} description={t`${from} 00:00 至 ${through}，按 Hub 当地时间`} />
      <CardContent>
        <Topics items={recent} timed empty={t`这段时间没有可统计的本人请求。`} />
        <p className={hint + " mt-3"}>{t`按话题汇总每条请求最后一次派发到结束的用时，含等待。缺少起止时间的请求只计次数。`}</p>
      </CardContent>
    </Card>
    <div className="grid min-w-0 gap-4 md:grid-cols-2">
      <Card as="section" data-daily-repeat>
        <CardHeader title={t`近 7 天多次提及`} description={t`同一话题下至少 3 次请求，重复回执只计一次。`} />
        <CardContent><Topics items={repeated} empty={t`没有达到 3 次的话题。`} /></CardContent>
      </Card>
      <Card as="section" data-daily-inactive>
        <CardHeader title={t`14 天没有新记录`} description={t`只列未结事项，包括你让 Alex 先记下的事。`} />
        <CardContent><div className={records}>
          {!inactive.length && <p className={hint}>{t`没有符合条件的事项。`}</p>}
          {inactive.map((goal) => (
            <div key={goal.id} className="flex min-h-12 items-center justify-between gap-3">
              <Link href={"/missions/" + encodeURIComponent(goal.id)} className={link + " min-w-0 break-words"}>
                {goal.title || t`未命名事项`}<ArrowUpRight className="size-3.5 shrink-0" aria-hidden />
              </Link>
              <time className={hint + " shrink-0 tabular-nums"}>{goal.last}</time>
            </div>
          ))}
        </div></CardContent>
      </Card>
    </div>
    {!!report.premises?.length && <Card as="section" data-daily-premise>
      <CardHeader title={t`前提可能变了`} description={t`今天有新记录涉及先前的决定。请对照两条原话，原决定仍在生效。`} />
      <CardContent><div className={records}>
        {report.premises.map(row => <div key={row.before.message} className="flex min-h-12 flex-wrap items-center justify-between gap-x-3 text-[13px]">
          <span className="min-w-0 break-words font-medium">{row.title || t`未命名对话`}</span>
          <div className="flex items-center gap-4">
            <Link className={link} href={sourceLink(row.before)}>{t`原决定`}<ArrowUpRight size={14} aria-hidden /></Link>
            <Link className={link} href={sourceLink(row.after)}>{t`新原话`}<ArrowUpRight size={14} aria-hidden /></Link>
          </div>
        </div>)}
      </div></CardContent>
    </Card>}
    {failures.length > 0 && <Card as="section">
      <CardHeader title={t`近 7 天多次未完成`} description={t`同一话题下至少 2 条请求以失败结束。`} />
      <CardContent><Topics items={failures} empty="" /></CardContent>
    </Card>}
  </div>;
}

// No background refresh, history or query cache. A switch-off in another
// tab also clears the current view, including a read still in flight.
export function DailyFeedback() {
  const [data, setData] = useState<Feedback>();
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState(false);
  const request = useRef<AbortController | undefined>(undefined);
  const tabs = useRef<BroadcastChannel | undefined>(undefined);
  const read = useCallback(async (enabled?: boolean) => {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    const signal = controller.signal;
    const options = { headers: webHeaders, cache: "no-store", signal } as const;
    setBusy(true);
    setError(false);
    // Hide the contents immediately, but only show "off" when it has been saved.
    if (enabled === false) setData({ enabled: true });
    try {
      if (enabled !== undefined) {
        await reqJSON<Feedback>(endpoint, { headers: webHeaders, method: "PUT", keepalive: true, body: JSON.stringify({ enabled }) });
        if (signal.aborted) return;
        if (!enabled) tabs.current?.postMessage("off");
      }
      const next = enabled === false ? { enabled } : await reqJSON<Feedback>(endpoint, options);
      if (!signal.aborted) setData(next);
    } catch {
      if (!signal.aborted) { setError(true); setData(undefined); }
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  }, []);
  useEffect(() => {
    const channel = new BroadcastChannel("alex.daily");
    tabs.current = channel;
    channel.onmessage = () => {
      request.current?.abort();
      setData({ enabled: false });
      setBusy(false);
      setError(false);
    };
    void read();
    return () => { request.current?.abort(); channel.close(); };
  }, [read]);
  return <div className="graphite-page preferences-page daily-page flex min-h-0 min-w-0 flex-1 flex-col">
    <PageHead path="/telemetry" name={dailyPage.name}>
      <Link href="/telemetry" className={link}>{t`返回用量`}</Link>
    </PageHead>
    <div className="page-body">
      <div className="preferences-body mx-auto flex max-w-[900px] flex-col gap-4">
        <Card>
          <CardContent>
            {busy && !data ? <div role="status" className={hint}>{t`正在读取…`}</div> : <Switch label={t`每日反馈`} placement="end" checked={!!data?.enabled} disabled={busy || error}
              description={t`仅本人查看。打开这页时汇总私有对话和事项，不调用模型，不保存报告，也不推送。`}
              onChange={(e) => void read(e.target.checked)} />}
            {error && <div role="alert" className="mt-3 flex items-center gap-3 text-[13px] text-[var(--danger-fg)]">
              {t`无法确认每日反馈的状态。`}<Button size="sm" variant="secondary" onClick={() => void read()}>{t`重试`}</Button>
            </div>}
          </CardContent>
        </Card>
        {data?.report && <>
          <div className="flex items-center justify-between gap-2">
            <span className={hint}>{t`展开话题，点时间查看原记录。`}</span>
            <Button size="sm" variant="secondary" icon={<RefreshCw className="size-3.5" />} loading={busy} onClick={() => void read()}>{t`刷新`}</Button>
          </div>
          <Report report={data.report} />
        </>}
        {!busy && !error && !data?.enabled && <div className={"flex items-center gap-2 " + hint}>
          <LockKeyhole className="size-4 shrink-0" aria-hidden />{t`已关闭。开启后可以查看昨天到现在的记录、近一周反复提及的话题和长期没动的事项。`}
        </div>}
      </div>
    </div>
  </div>;
}
