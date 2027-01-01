import { t } from "@lingui/core/macro";
import { useCallback, useEffect, useRef, useState } from "react";
import { reqJSON, webHeaders } from "@/api/client";
import { Button, Jump, Spinner } from "@/components/kit/button";
import { SwitchField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Column, Notice, Sec } from "@/components/kit/page";
import { Row, Rows } from "@/components/kit/parts";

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
const sourceLink = (r: Source) => "/c/" + encodeURIComponent(r.thread) + "?reply=" + encodeURIComponent(r.message);
function duration({ millis, timed }: Topic) {
  if (!timed) return t`用时未记录`;
  if (millis < 1000) return t`不到 1 秒`;
  const seconds = Math.floor(millis / 1000), minutes = Math.floor(seconds / 60);
  return minutes ? t`${minutes} 分钟` : t`${seconds} 秒`;
}

/** 一个话题。点开列出每一次，点时间回到原话。 */
function TopicRow({ of: topic, timed }: { of: Topic; timed?: boolean }) {
  const [open, setOpen] = useState(false), title = topic.title || t`未命名对话`, count = topic.records.length;
  return (
    <Row hooks={{ "data-daily-topic": "" }} title={title} control={[<Button aria-expanded={open} aria-label={open ? t`收起 ${title}` : t`展开 ${title}`} onClick={() => setOpen(!open)}>{open ? t`收起` : t`展开`}</Button>]}
      note={<Stack className="gap-1">
        <Text size="xs" tone="soft" className="tabular-nums">{t`${count} 次`}{timed && " · " + duration(topic)}</Text>
        {open && <Flex wrap className="gap-x-5 gap-y-1 pt-1">{topic.records.map((record, i) => <Jump key={record.message} to={sourceLink(record)} className="tabular-nums">{t`第 ${count - i} 次`} {record.at}</Jump>)}</Flex>}
      </Stack>} />
  );
}
const FIRST = 6;
/** 先列次数最多的几个，别把后面几段推得太远。 */
function Topics({ of: list, timed, name, note, acts, none }: { of: Topic[]; timed?: boolean; name: string; note: string; acts?: React.ReactNode; none?: string }) {
  const [all, setAll] = useState(false);
  return (
    <Stack className="gap-1">
      <Sec name={name} note={note} acts={acts}>{list.length ? list.slice(0, all ? undefined : FIRST).map((topic) => <TopicRow key={topic.records[0]!.message} of={topic} timed={timed} />) : <None>{none ?? ""}</None>}</Sec>
      {!all && list.length > FIRST && <Flex className="k-head"><Button variant="ghost" onClick={() => setAll(true)}>{t`再看 ${list.length - FIRST} 个`}</Button></Flex>}
    </Stack>
  );
}
const None = ({ children }: { children: string }) => <Row title={<Text tone="soft">{children}</Text>} />;

function Report({ of: { from, through, recent, repeated, failures, inactive, premises }, acts }: { of: NonNullable<Feedback["report"]>; acts: React.ReactNode }) {
  return (
    <Stack className="gap-8" data-daily-report>
      <Stack className="gap-1" data-daily-recent>
        <Topics of={recent} timed name={t`昨天到现在`} note={t`${from} 00:00 至 ${through}，按 Hub 当地时间`} acts={acts} none={t`这段时间没有可统计的本人请求。`} />
        {recent.length > 0 && <Text block size="xs" tone="faint">{t`用时从派发算到结束，含等待。缺少起止时间的只计次数。`}</Text>}
      </Stack>
      {!!premises?.length && (
        <Stack data-daily-premise>
          <Sec name={t`前提可能变了`} note={t`今天有新的话涉及先前的决定，原决定仍在生效`}>{premises.map((row) => (
            <Row key={row.before.message} title={row.title || t`未命名对话`} note={<Flex wrap className="gap-x-5"><Jump to={sourceLink(row.before)}>{t`原决定`}</Jump><Jump to={sourceLink(row.after)}>{t`新原话`}</Jump></Flex>} />
          ))}</Sec>
        </Stack>
      )}
      <Stack data-daily-repeat><Topics of={repeated} name={t`近 7 天多次提及`} note={t`同一话题至少 3 次`} none={t`没有达到 3 次的话题。`} /></Stack>
      {failures.length > 0 && <Stack data-daily-failures><Topics of={failures} name={t`近 7 天多次未完成`} note={t`同一话题至少 2 次以失败结束`} /></Stack>}
      <Stack data-daily-inactive>
        <Sec name={t`长期没动的事`} note={t`14 天没有新记录，含你让 Alex 先记下的`}>{inactive.length
          ? inactive.map((goal) => <Row key={goal.id} title={goal.title || t`未命名事项`} value={goal.last} to={"/missions/" + encodeURIComponent(goal.id)} />) : <None>{t`没有符合条件的事项。`}</None>}</Sec>
      </Stack>
    </Stack>
  );
}

// No background refresh, history or query cache. A switch-off in another
// tab also clears the current view, including a read still in flight.
export function Daily() {
  const [data, setData] = useState<Feedback>(), [busy, setBusy] = useState(true), [error, setError] = useState(false);
  const request = useRef<AbortController | undefined>(undefined), tabs = useRef<BroadcastChannel | undefined>(undefined);
  const read = useCallback(async (enabled?: boolean) => {
    request.current?.abort();
    const controller = new AbortController(), { signal } = controller;
    request.current = controller;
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
      const next = enabled === false ? { enabled } : await reqJSON<Feedback>(endpoint, { headers: webHeaders, cache: "no-store", signal });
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
  return (
    <Column wide>
      {error && <Notice tone="bad" title={t`无法确认每日反馈的状态。`} act={<Button onClick={() => void read()}>{t`重试`}</Button>} />}
      {busy && !data ? <Flex role="status"><Spinner /><Text size="xs" tone="soft">{t`正在读取…`}</Text></Flex> : (
        <Rows label={t`每日反馈`}>
          <SwitchField name={t`每日反馈`} checked={!!data?.enabled} disabled={busy || error} onChange={(on) => void read(on)}
            note={data?.enabled ? t`仅本人可见。打开时现算，不调用模型，不保存也不推送。` : t`打开后列出昨天到现在做了什么、近一周反复提到的话题和长期没动的事。仅本人可见，不调用模型，不保存也不推送。`} />
        </Rows>
      )}
      {data?.report && <Report of={data.report} acts={<Button variant="ghost" loading={busy} onClick={() => void read()}>{t`刷新`}</Button>} />}
    </Column>
  );
}
