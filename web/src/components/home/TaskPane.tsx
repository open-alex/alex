import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState } from "react";
import { Link } from "wouter";
import { api, type ProgressItem, type ProgressSnapshot } from "@/api/client";
import { TaskOutcome } from "./TaskOutcome";
import { DeliveryChecklist } from "@/components/DeliveryChecklist";
import { Icon } from "@/components/look/Icon";
import { MissionReview } from "@/components/MissionReview";
import { WaitContext } from "@/components/WaitContext";
import { forOwner, missionDisplay, stateName, useWorkTitle, waitForMission, waitTime } from "@/lib/workStatus";
import "./task-pane.css";

export type TaskView = "list" | { id: string; thread?: string; fromList?: boolean };
type PickTask = (value: TaskView | null) => void;

function lanes(data: ProgressSnapshot) {
  return [
    { label: t`等你`, key: "owner", rows: forOwner(data) },
    { label: t`正在做`, key: "doing", rows: data.doing },
    { label: t`等条件`, key: "waiting", rows: data.waiting },
    { label: t`待开始`, key: "idle", rows: data.idle ?? [] },
    { label: t`有回复`, key: "replied", rows: data.replied ?? [] },
    { label: t`刚完成`, key: "done", rows: data.done },
  ].filter(lane => lane.rows?.length);
}

// The same progress snapshot drives the side pane and the full progress page.
// Only a selected mission needs its history, result, and acceptance criteria.
export function TaskPane({ view, pick, data }: { view: TaskView; pick: PickTask; data: ProgressSnapshot }) {
  const fromList = view !== "list" && view.fromList;
  const back = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    const el = back.current;
    if (!el) return;
    el.focus({preventScroll: true});
    el.scrollIntoView({ block: "nearest" });
  }, [view]);
  return (
    <div className="ax-tasks" data-task-view={view === "list" ? "list" : "detail"}>
      <div className="ax-tasks-top">
        <button type="button" className="btn xs ghost" ref={back} onClick={() => pick(fromList ? "list" : null)}>
          <Icon name="back" className="xs" />{fromList ? t`返回清单` : t`返回现在`}
        </button>
        <span>{view === "list" ? t`任务清单` : t`任务详情`}</span>
      </div>
      {view === "list" ? <List data={data} pick={pick} /> : <Task key={view.id} selected={view} data={data} />}
    </div>
  );
}

function List({ data, pick }: { data: ProgressSnapshot; pick: PickTask }) {
  const titleOf = useWorkTitle();
  const groups = lanes(data);
  const conditions = new Map(data.conditions?.map(wait => [wait.id,wait]));
  return <>
    {groups.map(({ label, key, rows }) => (
      <section key={key} data-task-group={key} aria-label={label}>
        <div className="ax-task-label"><i aria-hidden="true" />{label}<span className="num">{rows.length}</span></div>
        {rows.map((it, i) => {
          const title = titleOf(it);
          const wait = it.wait_id && conditions.get(it.wait_id);
          const target = wait && wait.state === "waiting" && !wait.broke && wait.target;
          const about = target ? t`在等${target}` : it.step || it.detail;
          const inner = <><span>{title}</span><small>{about}</small><Icon name="chev" className="xs" /></>;
          const id = it.mission_id;
          const rowKey = [id, it.thread_id, it.message_id, it.approval_id, it.wait_id, i].join("-");
          if (id && !it.approval_id && !it.choice && !it.group_ask)
            return <button type="button" key={rowKey} className="ax-task-link" aria-label={t`查看任务：${title}`} onClick={() => pick({ id, thread: it.thread_id, fromList: true })}>{inner}</button>;
          const to = it.path || (it.thread_id ? "/c/" + it.thread_id : "/progress?show=" + key);
          return <Link key={rowKey} className="ax-task-link" href={to}>{inner}</Link>;
        })}
      </section>
    ))}
    {!groups.length && <p className="hm-sub">{t`目前没有任务`}</p>}
    <Link className="hm-to" href="/progress">{t`打开事项页`}</Link>
  </>;
}

function Task({ selected: { id, thread }, data }: { selected: Exclude<TaskView, string>; data: ProgressSnapshot }) {
  const [receipt, received] = useState("");
  const query = useQuery({ queryKey: ["mission", id], queryFn: () => api.missionDetail(id) });
  if (query.isError) return <div role="alert">{query.error.message} <button type="button" className="btn xs" onClick={() => void query.refetch()}>{t`重试`}</button></div>;
  if (!query.data) return <p role="status">{t`加载中…`}</p>;
  const { mission, revisions, latest_result, tasks, delivery, threads } = query.data;
  const goal = revisions?.find(r => r.RevisionNo === mission.CurrentRevisionNo);
  const related = lanes(data).flatMap(lane => lane.rows ?? []).filter(it => it.mission_id === id);
  const item = related.find(it => it.phase === "confirm") ?? related[0];
  const info = missionDisplay(mission, data);
  const wait = waitForMission(data, id);
  const linked = threads?.find(row => row.ID === (thread || item?.thread_id));
  return (
    <section className="ax-task-detail" data-task-id={id}>
      <div>
        <div className="ax-task-label"><i aria-hidden="true" />{info.label}<span>{waitTime(mission.UpdatedAt)}</span></div>
        <h3>{info.title}</h3>
        {goal?.Goal && goal.Goal !== info.title && <p>{goal.Goal}</p>}
        {item && !(item.phase === "confirm" && latest_result) && !(item.phase === "waiting" && wait?.state === "waiting") && <p className="hm-sub">{item.step || item.detail}</p>}
      </div>
      {receipt && <p className="hm-note" role="status">{receipt}</p>}
      {latest_result && <TaskOutcome key={query.data.mailbox?.at(-1)?.id} data={query.data} />}
      {wait && <WaitContext wait={wait} compact />}
      {!!tasks?.length && <div>
        <b>{t`子任务`}</b>
        {tasks.map(step => <p key={step.ID}>{step.Title} · {stateName(step.Status)}{step.ReportSummary && <small>{step.ReportSummary}</small>}</p>)}
      </div>}
      <DeliveryChecklist checks={delivery?.checklist} />
      {data.can_answer && (!!query.data.review || item?.phase === "confirm" || (!!goal?.Milestones?.length && (mission.Status === "completed" || !!latest_result))) &&
        <MissionReview missionID={id} threadID={thread} onDone={received} />}
      {item?.holds?.length ? <p className="hm-sub">{t`后续在等这件事`} · {item.holds.join(t`、`)}</p> : null}
      <div className="ax-task-links">
        <Link className="hm-to" href={"/missions/" + id}>{t`事项详情`}</Link>
        {linked && <Link className="hm-to" href={"/c/" + linked.ID}>{t`打开对话`}</Link>}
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
