import { ReviewLines } from "@/components/MilestoneEvidence";
import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState } from "react";
import { Link } from "wouter";
import { api, type ProgressItem, type ProgressSnapshot, type TimelinePage, type WaitInfo } from "@/api/client";
import { Subtasks } from "@/components/Subtasks";
import { TaskOutcome } from "./TaskOutcome";
import { DeliveryChecklist } from "@/components/DeliveryChecklist";
import { Icon } from "@/components/look/Icon";
import { MissionReview } from "@/components/MissionReview";
import { WaitContext } from "@/components/WaitContext";
import { clockTime, elapsed, forOwner, liveWord, missionDisplay, stateLine, useWorkStatusOf, useWorkTitle, waitForMission, waitTime, workGroups, type WorkRow } from "@/lib/workStatus";
import { useStage } from "@/lib/stage";
import "./task-pane.css";

type ListView = "list" | "all";
export type TaskView = ListView | { id: string; thread?: string; fromList?: ListView };
export type TaskTopic = { title: string; members?: TimelinePage["task_scope"]; loading: boolean };
type PickTask = (value: TaskView | null) => void;

// The same progress snapshot drives the side pane and the full progress page.
// Only a selected mission needs its history, result, and acceptance criteria.
export function TaskPane({ view, pick, data, now, topic, onFollow }: {
  view: TaskView; pick: PickTask; data: ProgressSnapshot; now: number; topic?: TaskTopic; onFollow?: () => void;
}) {
  const list = typeof view === "string";
  const fromList = list ? undefined : view.fromList;
  const waiting = forOwner(data).length;
  // Kept while a task is open, so that going back finds the list as it was left.
  const [other, setOther] = useState(false);
  const back = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    const el = back.current;
    if (!el) return;
    el.focus({preventScroll: true});
    el.scrollIntoView({ block: "nearest" });
  }, [list ? null : view]);
  return (
    <div className="ax-tasks" data-task-view={list ? "list" : "detail"}>
      <div className="ax-tasks-top">
        <button type="button" className="btn xs ghost" ref={back} onClick={() => pick(fromList ?? null)}>
          <Icon name="back" className="xs" />{fromList ? t`返回清单` : t`返回现在`}
        </button>
        <span>{list ? t`任务清单` : t`任务详情`}</span>
      </div>
      {topic && waiting > 0 && (
        <button type="button" className="ax-task-waiting" onClick={() => pick(null)}>
          <Icon name="clock" className="xs" />{t`全部任务中有 ${waiting} 件等你`}<Icon name="chev" className="xs" />
        </button>
      )}
      {list ? <List data={data} now={now} pick={pick} topic={topic} view={view} other={other} onOther={setOther} /> : <Task key={view.id} selected={view} data={data} onFollow={onFollow} />}
    </div>
  );
}

const SHORT = 5;

function List({ data, now, pick, topic, view, other, onOther }: { data: ProgressSnapshot; now: number; pick: PickTask; topic?: TaskTopic; view: ListView; other: boolean; onOther: (open: boolean) => void }) {
  const titleOf = useWorkTitle();
  const [whole, setWhole] = useState<string[]>([]);
  const only = !!topic && view === "list";
  const threads = new Set(topic?.members?.threads);
  const missions = new Set(topic?.members?.missions);
  // A concrete thread is authoritative. Mission-only rows (e.g. before
  // dispatch) may instead match any of the topic's linked missions.
  const matches = (it: ProgressItem) => it.thread_id ? threads.has(it.thread_id) : !!it.mission_id && missions.has(it.mission_id);
  const pickOf = (items?: ProgressItem[]) => only ? items?.filter(matches) ?? [] : items ?? [];
  // Narrow down first: a row must not go missing because one of the same name
  // outside the topic stands for it.
  // Split before merging titles, so a failed release cannot hide behind a running namesake.
  const failed = new Set((data.home ?? data.desk)?.filter(it => it.state === "failed").map(it => it.id));
  const waiting = pickOf(data.waiting);
  const blocked = (it: ProgressItem) => !!it.matter && failed.has(it.matter);
  const groups = {
    ...workGroups({ ...data, owner: pickOf(data.owner), interrupted: pickOf(data.interrupted), doing: pickOf(data.doing), waiting: waiting.filter(it => !blocked(it)), idle: pickOf(data.idle), replied: pickOf(data.replied), done: pickOf(data.done) }, now, titleOf),
    failed: waiting.filter(blocked).map((it): WorkRow => ({ lane: "waiting", item: { ...it, title: titleOf(it) }, same: [] })),
  };
  const conditions = new Map(data.conditions?.map(wait => [wait.id,wait]));
  const line = (row: WorkRow, i: number) => <TaskLine key={[row.lane, row.item.mission_id, row.item.thread_id, row.item.approval_id, i].join("-")} row={row} now={now} conditions={conditions}
    onPick={(it) => pick({ id: it.mission_id!, thread: it.thread_id, fromList: view })} />;
  const group = (key: "owner" | "doing" | "failed" | "done", label: string) => {
    const rows = groups[key], shown = key === "owner" || whole.includes(key) ? rows : rows.slice(0, SHORT);
    return rows.length > 0 && (
      <section data-task-group={key} aria-label={label}>
        <div className="ax-task-label"><i aria-hidden="true" />{label}<span className="num">{rows.length}</span></div>
        {shown.map(line)}
        {shown.length < rows.length && <button type="button" className="hm-to ax-task-rest" onClick={() => setWhole([...whole, key])}>{t`查看全部 · ${rows.length}`}</button>}
      </section>
    );
  };
  const none = Object.values(groups).every(rows => !rows.length);
  return <>
    {topic && (
      <div className="ax-task-scope">
        <div role="group" aria-label={t`任务范围`}>
          <button type="button" aria-pressed={only} onClick={() => pick("list")}>{t`当前话题`}</button>
          <button type="button" aria-pressed={!only} onClick={() => pick("all")}>{t`全部任务`}</button>
        </div>
        {only && topic.title && <span title={topic.title}>{topic.title}</span>}
      </div>
    )}
    {!groups.owner.length && !(only && none) && <p className="hm-sub ax-task-none" data-owner-none>{only ? t`这个话题没有等你的事` : groups.doing.length ? t`没有等你的事` : t`没有等你的事，也没有在做的`}</p>}
    {group("owner", t`等你`)}
    {group("doing", t`进行中`)}
    {group("failed", t`没做完`)}
    {group("done", t`刚完成`)}
    {groups.other.length > 0 && (
      <details data-task-group="other" className="ax-task-other" open={other} onToggle={(e) => onOther(e.currentTarget.open)}>
        <summary className="ax-task-label"><Icon name="chev" className="xs" />{t`其他`}<span className="num">{groups.other.length}</span></summary>
        {groups.other.map(line)}
      </details>
    )}
    {only && none && <p className="hm-sub" role="status">
      {topic.loading ? t`加载中…` : topic.members ? t`当前话题暂无任务` : t`无法读取话题，请切换到全部任务`}
    </p>}
    <Link className="hm-to" href="/progress">{t`打开事项页`}</Link>
  </>;
}

/** 清单里的一件：标题一行，现在怎么样一行。归了事项的点开看详情，没归的直接去那条对话。 */
function TaskLine({ row: { item: it, lane, same, project }, now, conditions, onPick }: {
  row: WorkRow; now: number; conditions: Map<string, WaitInfo>; onPick: (it: ProgressItem) => void;
}) {
  const [open, setOpen] = useState(false);
  const wait = conditions.get(it.wait_id ?? "");
  const stage = useStage(it.phase === "waiting" && !wait?.broke ? wait : null);
  const about = [project, liveWord(it), stage?.line ?? stateLine(it, wait)].filter(Boolean).join(" · ");
  const going = lane === "doing" && !["queued", "offline"].includes(it.phase);
  const inner = <>
    <span title={it.title}>{it.title}</span>
    <time dateTime={it.since} title={waitTime(it.since)}>{going ? elapsed(it.since, now) : it.since && clockTime(it.since)}</time>
    <small title={about}>{about}</small>
    <ReviewLines note={it} />
    <Icon name="chev" className="xs" />
  </>;
  const n = same.length + 1;
  return (
    <div className="ax-task-row">
      {it.mission_id && !it.approval_id && !it.choice && !it.group_ask
        ? <button type="button" className="ax-task-link" aria-label={t`查看任务：${it.title}`} onClick={() => onPick(it)}>{inner}</button>
        : <Link className="ax-task-link" href={it.path || (it.thread_id ? "/c/" + it.thread_id : "/progress?show=" + lane)}>{inner}</Link>}
      {n > 1 && <button type="button" className="hm-to ax-task-same" aria-expanded={open} onClick={() => setOpen(!open)}>{t`同名 ${n} 条`}</button>}
      {open && same.map((row, i) => <TaskLine key={i} row={row} now={now} conditions={conditions} onPick={onPick} />)}
    </div>
  );
}

function Task({ selected: { id, thread }, data: now, onFollow }: {
  selected: Exclude<TaskView, string>; data: ProgressSnapshot; onFollow?: () => void;
}) {
  const data = useWorkStatusOf({ mission: id }) ?? now;
  const [receipt, received] = useState("");
  const query = useQuery({ queryKey: ["mission", id], queryFn: () => api.missionDetail(id) });
  if (query.isError) return <div role="alert">{query.error.message} <button type="button" className="btn xs" onClick={() => void query.refetch()}>{t`重试`}</button></div>;
  if (!query.data) return <p role="status">{t`加载中…`}</p>;
  const { mission, revisions, latest_result, tasks, delivery, threads } = query.data;
  const goal = revisions?.find(r => r.RevisionNo === mission.CurrentRevisionNo);
  const related = [forOwner(data), data.doing, data.waiting, data.idle ?? [], data.replied ?? [], data.done].flat().filter(it => it.mission_id === id);
  const item = related.find(it => it.phase === "confirm") ?? related[0];
  const info = missionDisplay(mission, data);
  const step = item && stateLine(item);
  const last = query.data.mailbox?.at(-1);
  const duplicate = !!latest_result && last?.result === latest_result && last.advance?.state === "ready" &&
    last.advance.phase === "review" && last.advance.summary === step;
  const wait = waitForMission(data, id);
  const linked = threads?.find(row => row.ID === (thread || item?.thread_id));
  return (
    <section className="ax-task-detail" data-task-id={id}>
      <div>
        <div className="ax-task-label"><i aria-hidden="true" />{info.label}<span>{waitTime(mission.UpdatedAt)}</span></div>
        <h3>{info.title}</h3>
        {goal?.Goal && goal.Goal !== info.title && <p>{goal.Goal}</p>}
        {item && !duplicate && !(item.outcome && latest_result) && !(item.phase === "confirm" && latest_result) && !(item.phase === "waiting" && wait?.state === "waiting") && <p className="hm-sub">{step}</p>}
      </div>
      {receipt && <p className="hm-note" role="status">{receipt}</p>}
      {latest_result && <TaskOutcome key={query.data.mailbox?.at(-1)?.id} data={query.data} onFollow={onFollow} />}
      {wait && <WaitContext wait={wait} compact />}
      {!!tasks?.length && <div>
        <b>{t`子任务`}</b>
        <Subtasks data={query.data} onFollow={onFollow} />
      </div>}
      <DeliveryChecklist checks={delivery?.checklist} />
      {data.can_answer && (!!query.data.review || item?.phase === "confirm" || (!!goal?.Milestones?.length && (mission.Status === "completed" || !!latest_result))) &&
        <MissionReview missionID={id} threadID={thread} onDone={received} />}
      {item?.holds?.length ? <p className="hm-sub">{t`后续在等这件事`} · {item.holds.join(t`、`)}</p> : null}
      <div className="ax-task-links">
        <Link className="hm-to" href={"/missions/" + id}>{t`事项详情`}</Link>
        {linked && <Link className="hm-to" href={"/c/" + linked.ID} onClick={onFollow}>{t`打开对话`}</Link>}
      </div>
    </section>
  );
}

export function CriteriaStatus({ item, onReview, canAnswer, compact }: { compact?: boolean; item: ProgressItem; canAnswer: boolean; onReview?: () => void }) {
  const [open, setOpen] = useState(false);
  if (item.phase !== "confirm" || !item.criteria?.length || !item.mission_id) return null;
  const id = item.mission_id, n = item.checked?.length ?? 0, total = item.criteria.length;
  const status = t`已核对 ${n} / ${total}`;
  const list = <ul>{item.criteria.map((text,i) => <li key={i}>{item.checked?.includes(i) && "✓ "}{text}</li>)}</ul>;
  return (
    <div className="ax-criteria" data-compact-criteria={compact || undefined}>
      <ReviewLines note={item} />
      {compact ? (
        <details>
          <summary>{status}<Icon name="chev" className="xs" /></summary>
          {list}
        </details>
      ) : <><b>{t`你写的完成标准`}</b>{list}</>}
      <div className="ax-task-links">
        {canAnswer && <button type="button" className="hm-to ax-review-open" aria-expanded={onReview ? undefined : open} onClick={onReview ?? (() => setOpen(!open))}>
          {open ? t`收起验收` : t`逐项验收`}
        </button>}
        {!compact && <span>{status}</span>}
      </div>
      {canAnswer && !n && <span>{t`点「确认做完」会通过全部条件`}</span>}
      {canAnswer && open && <MissionReview missionID={id} threadID={item.thread_id} />}
    </div>
  );
}
