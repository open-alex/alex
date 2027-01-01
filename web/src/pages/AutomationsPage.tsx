import { t } from "@lingui/core/macro";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CalendarClock, Plus } from "lucide-react";
import { useCallback, useState } from "react";
import { useLocation } from "wouter";
import { api, type TriggerInfo, type WaitInfo } from "@/api/client";
import { endedWaits, joinWaits } from "@/api/waits";
import { BudgetNotice } from "@/components/BudgetNotice";
import { Button, Go, Jump } from "@/components/kit/button";
import { Confirm } from "@/components/kit/dialog";
import { Chips, Switch } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Column, Notice, Page, Sec, useView } from "@/components/kit/page";
import { Empty, Mark, Row, Rows, type Tone } from "@/components/kit/parts";
import { useUnavailableTiers } from "@/components/models/availability";
import { formatDayTime, formatRunTime } from "@/components/models/modelUtils";
import { toast } from "@/components/shell/Toast";
import { TriggerDrawer, type TriggerEdit } from "@/components/TriggerDrawer";
import { isUnread, Reading, Unread } from "@/components/Unread";
import { WaitContext } from "@/components/WaitContext";
import { language } from "@/i18n";
import { useWorkStatus } from "@/lib/workStatus";

// 早先能建“事件”类型，但从来没有东西会触发它，只留下手动运行和删除。
const byHand = (tr: TriggerInfo) => !["cron", "once", "interval"].includes(tr.kind);
// 到点只说一句话，不起执行器。
const reminds = (tr: TriggerInfo) => tr.action === "remind";
const UNDER_WAY = ["running", "queued", "offline"];
const broke = (tr: TriggerInfo) => !!tr.last_error || tr.last_run?.status === "failed" || tr.last_run?.status === "unknown";
// 只一次的已经过去了，排到最后，免得挡住还会来的。
const over = (tr: TriggerInfo) => tr.kind === "once" && !tr.enabled && !!tr.last_run && !UNDER_WAY.includes(tr.last_run.status) && !tr.last_error;
const partOf = (tr: TriggerInfo) => over(tr) ? "over" : broke(tr) ? "broke" : tr.enabled && !tr.paused_by_restore && !byHand(tr) ? "on" : "off";

export function AutomationsPage() {
  const [view, setView] = useView("view", ["tasks", "waits"] as const);
  const [edit, setEdit] = useState<TriggerEdit | null>(null);
  const triggersQ = useTriggers(), triggers = triggersQ.data;
  const progress = useWorkStatus();
  const qc = useQueryClient();
  // 总开关和每个任务自己的开关分开存，恢复后各回各的。
  const allPaused = useQuery({ queryKey: ["triggers", "paused"], queryFn: api.triggersPaused }).data;
  const pauseAll = useMutation({
    mutationFn: api.pauseTriggers,
    onSuccess: () => qc.invalidateQueries({ queryKey: ["triggers"] }),
    onError: (e: Error, pause) => toast(pause ? t`没能全部暂停：${e.message}` : t`没能全部恢复：${e.message}`, { bad: true }),
  });
  const tiers = useTierOptions();
  const close = useCallback(() => setEdit(null), []);
  const pending = progress.data?.conditions?.filter((w) => w.state === "waiting" || w.state === "paused").length;
  return (
    <Page name={t`自动化`} view={view} onView={(v) => setView(v as typeof view)}
      views={[{ id: "tasks", name: t`定时任务`, n: triggers?.length }, { id: "waits", name: t`等待条件`, n: pending }]}
      act={view === "tasks" && <Button variant="ghost" icon={<Plus />} onClick={() => setEdit({})}>{t`新建定时任务`}</Button>}
      menu={[view === "tasks" && allPaused === false && !!triggers?.length && { label: t`全部暂停`, disabled: pauseAll.isPending, onSelect: () => pauseAll.mutate(true) }]}>
      <Column>
        {view === "tasks" ? (
          <>
            <BudgetNotice reminds />
            {allPaused && (
              <Notice data-triggers-paused title={t`定时任务全部暂停着`} act={<Button variant="primary" loading={pauseAll.isPending} onClick={() => pauseAll.mutate(false)}>{t`全部恢复`}</Button>}>
                {t`一个都不会开始。恢复后各自回到原来的开关，这期间过了的点不补；已经开始的那一轮照常做完。`}
              </Notice>
            )}
            <Tasks of={triggersQ} paused={!!allPaused} onEdit={setEdit} />
          </>
        ) : <Waits data={progress} />}
      </Column>
      {edit && <TriggerDrawer {...edit} tiers={tiers} onClose={close} onSaved={(words) => toast(words)} />}
    </Page>
  );
}

// Refetching also moves "today" and "tomorrow" on while the page stays open.
const useTriggers = () => useQuery({
  queryKey: ["triggers"], queryFn: api.triggers, refetchInterval: 60_000,
  select: useCallback((all: TriggerInfo[]) => all.filter((tr) => tr.kind !== "condition"), []),
});

function useTierOptions() {
  const tiers = useQuery({ queryKey: ["tiers"], queryFn: api.tiers }).data?.tiers ?? [], gone = useUnavailableTiers(tiers);
  const note = (id: string) => language === "en" ? id : undefined;
  return tiers.length
    ? tiers.map((tier) => ({ value: tier.id, label: tier.is_default ? t`${tier.name} · 默认` : tier.name, note: note(tier.id), disabled: gone.has(tier.id) }))
    : [["fast", t`便宜快速`], ["workhorse", t`日常主力`], ["review", t`独立把关`], ["frontier", t`最强推理`]].map(([value, label]) => ({ value, label, note: note(value) }));
}

function Tasks({ of: q, paused, onEdit }: { of: ReturnType<typeof useTriggers>; paused: boolean; onEdit: (edit: TriggerEdit) => void }) {
  const qc = useQueryClient();
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects }).data;
  const tierNames = useQuery({ queryKey: ["tiers"], queryFn: api.tiers }).data?.tiers;
  const [deleting, setDeleting] = useState<TriggerInfo>(), [asked, setAsked] = useState(false);
  const again = () => void qc.invalidateQueries({ queryKey: ["triggers"] });
  const fire = useMutation({
    mutationFn: (id: string) => api.fireTrigger(id),
    onSuccess: (res) => {
      again();
      toast(reminds(res.trigger) ? t`已提醒「${res.trigger.name}」` : !res.coalesced ? t`开始运行「${res.trigger.name}」` : res.again ? t`上一轮还没跑完，等它做完再跑一次` : t`上一轮还没跑完，没有再开一轮`);
    },
    onError: (e: Error) => toast(t`没跑成：${e.message}`, { bad: true }),
  });
  const turn = useMutation({
    mutationFn: (tr: TriggerInfo) => api.updateTrigger(tr.id, { enabled: !tr.enabled }),
    onSuccess: again,
    onError: (e: Error, tr) => tr.enabled ? toast(e.message, { bad: true }) : onEdit({ trigger: tr, then: "enable", problem: e.message }),
  });
  const resume = useMutation({
    mutationFn: (tr: TriggerInfo) => api.resumeTrigger(tr.id),
    onSuccess: () => { again(); toast(t`已恢复`); },
    onError: (e: Error, tr) => onEdit({ trigger: tr, then: "resume", problem: e.message }),
  });
  if (isUnread(q)) return <Unread of={q} />;
  if (!q.data) return <Reading of={q} />;
  if (!q.data.length) {
    return (
      <>
        <Empty icon={<CalendarClock />} title={t`还没有定时任务`} note={t`在对话里说一声就行，比如「提醒我明天早上 9 点交周报」，也可以在这里新建。`}
          action={<Button icon={<Plus />} onClick={() => onEdit({})}>{t`新建定时任务`}</Button>} />
        <Flex className="justify-center"><FeishuState /></Flex>
      </>
    );
  }
  const now = q.dataUpdatedAt, restored = q.data.filter((tr) => tr.paused_by_restore && !byHand(tr)).length;
  const row = (tr: TriggerInfo) => {
    const held = tr.paused_by_restore && !byHand(tr), next = tr.enabled && !paused && !held && tr.next_run_at && Date.parse(tr.next_run_at) > Date.now();
    const tone: Tone = broke(tr) ? "bad" : partOf(tr) === "on" ? tr.last_run && UNDER_WAY.includes(tr.last_run.status) ? "live" : "good" : "calm";
    return (
      <Row key={tr.id} title={tr.name} hooks={{ "data-trigger-row": tr.name }} note={<About tr={tr} now={now} next={next ? formatRunTime(tr.next_run_at, now) : ""} project={projects?.find((p) => p.id === tr.project_id)?.name} tier={tierNames?.find((x) => x.id === (tr.tier || "fast"))?.name} />}
        lead={<Mark tone={tone} dashed={partOf(tr) === "off"} value={partOf(tr) === "over" ? 1 : undefined} />}
        value={byHand(tr) ? t`不会自动运行` : held ? t`先停着` : over(tr) ? reminds(tr) ? t`已提醒` : t`已跑完` : undefined}
        control={[held
          ? <Button loading={resume.isPending && resume.variables.id === tr.id} onClick={() => resume.mutate(tr)}>{t`恢复`}</Button>
          : <Button disabled={fire.isPending || paused} onClick={() => fire.mutate(tr.id)}>{reminds(tr) ? t`现在提醒一次` : t`现在跑一次`}</Button>,
          !held && !byHand(tr) && <Switch label={t`启用 ${tr.name}`} checked={tr.enabled} disabled={turn.isPending} onChange={() => turn.mutate(tr)} />]}
        onOpen={byHand(tr) ? undefined : () => onEdit({ trigger: tr })} opens={t`编辑 ${tr.name}`}
        menu={[!byHand(tr) && { label: t`编辑`, onSelect: () => onEdit({ trigger: tr }) }, { label: t`删掉`, danger: true, divider: !byHand(tr), onSelect: () => { setDeleting(tr); setAsked(true); } }]} />
    );
  };
  const part = (id: ReturnType<typeof partOf>, name: string, note?: string) => {
    const list = q.data.filter((tr) => partOf(tr) === id);
    return !!list.length && <Sec name={name} note={note}>{list.map(row)}</Sec>;
  };
  return (
    <>
      {restored > 0 && <Notice title={t`${restored} 个定时任务是从备份恢复的，先停着`}>{t`确认原来那台电脑不再运行它们，再逐个点「恢复」，免得同一件事做两遍。`}</Notice>}
      {part("broke", t`没跑成`)}
      {part("on", paused ? t`恢复后会运行` : t`运行中`)}
      {part("off", t`先停着`)}
      {part("over", t`已经跑完`, t`只跑一次的，改个时间就会再来`)}
      <Flex className="k-head"><FeishuState /></Flex>
      <Confirm open={asked} onOpenChange={setAsked} danger title={t`删掉「${deleting?.name ?? ""}」？`} note={t`以后不再运行。它跑过的对话都还在。`} yes={t`删掉`}
        onYes={async () => {
          try { await api.deleteTrigger(deleting!.id); } catch (e) { throw new Error(t`没删掉：${(e as Error).message}`); }
          again();
          toast(t`已删掉「${deleting!.name}」`);
        }} />
    </>
  );
}

/** 什么时候跑、做什么、谁交代的、上次怎样。 */
function About({ tr, now, next, project, tier }: { tr: TriggerInfo; now: number; next: string; project?: string; tier?: string }) {
  const last = tr.last_run, facts = [
    byHand(tr) ? tr.event_topic : tr.when,
    next && t`下次 ${next}`,
    !reminds(tr) && tr.project_id && (project ?? t`项目`),
    !reminds(tr) && (tier ?? tr.tier),
    reminds(tr) ? t`已提醒 ${tr.run_count} 次` : t`已运行 ${tr.run_count} 次`,
    tr.report === "feishu" && t`做完发到飞书私聊`,
    tr.report === "back" && !reminds(tr) && (tr.news_only ? t`有新情况才告诉你` : t`做完告诉你`),
    tr.coalesced_count > 0 && t`上一轮没跑完，跳过 ${tr.coalesced_count} 次`,
  ].filter(Boolean);
  return (
    <Stack className="gap-0.5 leading-5 tabular-nums">
      <Text size="xs" tone="soft">{facts.join(" · ")}</Text>
      {tr.prompt && <Text size="xs" tone="soft" clip title={tr.prompt}>{reminds(tr) ? t`到点提醒你：${tr.prompt}` : t`到点去做：${tr.prompt}`}</Text>}
      {tr.said && <Text size="xs" tone="faint" clip data-said title={tr.said}><Jump to={`/c/${tr.thread_id}`}>{t`你说的：「${tr.said}」`}</Jump></Text>}
      {last && (
        <Text size="xs" tone="faint" data-last-run={last.status}>
          {t`上次 ${formatDayTime(last.at, now)}`}{" · "}
          <Text size="xs" tone={last.status === "failed" || last.status === "unknown" ? "bad" : UNDER_WAY.includes(last.status) ? "live" : "faint"}>{last.status === "failed" ? t`没做成：${last.words}` : last.words}</Text>{" · "}
          <Jump to={`/c/${last.thread_id}`}>{last.status === "done" && !reminds(tr) ? t`看结果` : t`看对话`}</Jump>
        </Text>
      )}
      {tr.waiting && <Text size="xs" tone="warn">{tr.waiting}</Text>}
      {tr.last_error && <Text size="xs" tone="bad">{tr.last_error}</Text>}
    </Stack>
  );
}

/** 结果能不能到手机上，就看飞书连着没有。连接本身在飞书那一页管。 */
function FeishuState() {
  const q = useQuery({ queryKey: ["feishuStatus"], queryFn: api.feishuStatus }), at = q.data;
  const words = at ? at.running ? t`飞书监听中，结果能发到私聊` : at.last_error ? t`飞书异常：${at.last_error}` : at.configured ? t`飞书已停止` : t`飞书未接入，结果只在网页看得到` : isUnread(q) ? t`没读到飞书状态` : "";
  return !!words && <><Text size="xs" tone={at && !at.running && at.configured ? "warn" : "soft"}>{words}</Text><Go to="/settings?section=feishu" size="xs">{t`飞书设置`}</Go></>;
}

const PENDING = ["waiting", "paused"];
/** 事项在等的条件，和事项里写的是同一份记录。结束了的展开才往前读。 */
function Waits({ data: progress }: { data: ReturnType<typeof useWorkStatus> }) {
  const [, navigate] = useLocation(), data = progress.data;
  const [show, setShow] = useView("state", ["waiting", "paused", "ended"] as const);
  const earlier = useInfiniteQuery({
    queryKey: ["waits", "all"],
    queryFn: ({ pageParam }) => endedWaits(pageParam ? { before: pageParam } : {}),
    enabled: show === "ended" && !!data?.older_waits,
    initialPageParam: "",
    getNextPageParam: (page) => page.next || undefined,
  });
  if (isUnread(progress)) return <Unread of={progress} />;
  if (!data) return <Reading of={progress} />;
  const all = joinWaits(data.conditions, earlier.data?.pages.flatMap((page) => page.waits));
  const ended = all.filter((w) => !PENDING.includes(w.state)), total = Math.max(ended.length, data.ended_waits ?? 0);
  const list = show === "ended" ? ended : all.filter((w) => w.state === show);
  const count = (state: string) => all.filter((w) => w.state === state).length;
  const row = (w: WaitInfo) => <Row key={w.id} title={w.title} opens={t`打开事项 ${w.title}`} onOpen={() => navigate("/missions/" + w.mission_id)} note={<WaitContext wait={w} compact links />} />;
  return (
    <Stack className="gap-4" data-mission-waits>
      <Flex wrap className="justify-between">
        <Chips label={t`等待状态`} value={show} onChange={setShow} of={[{ value: "waiting", label: t`等待中 ${count("waiting")}` }, { value: "paused", label: t`已暂停 ${count("paused")}` }, { value: "ended", label: t`已结束 ${total}` }]} />
        <Text size="xs" tone="faint">{t`条件满足后只唤醒一次`}</Text>
      </Flex>
      {list.length ? <Rows label={t`等待条件`}>{list.map(row)}</Rows>
        : earlier.isFetching ? <Reading of={earlier} />
        : <Empty title={show === "waiting" ? t`现在没有在等的条件` : show === "paused" ? t`没有暂停着的等待` : t`还没有结束的等待`} note={show === "waiting" ? t`在对话里说「等某件事做完再继续」，或在事项里登记，就会出现在这里。` : undefined} />}
      {show === "ended" && earlier.hasNextPage && <Flex className="k-head"><Button variant="ghost" loading={earlier.isFetchingNextPage} onClick={() => void earlier.fetchNextPage()}>{t`更早的 ${Math.max(0, total - ended.length)} 条`}</Button></Flex>}
    </Stack>
  );
}
