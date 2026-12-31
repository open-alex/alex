import "@/styles/graphite.css";
import "./preferences.css";
import { t } from "@lingui/core/macro";
import { ResultRow } from "@/components/results/ResultRow";
import { DeskProgress } from "./DeskProgress";
import { useResults } from "./ResultsPage";
import { PhoneViews, WorkHeader } from "./WorkHeader";
import { OwnerAsk } from "@/components/OwnerAsk";
import { linkClass, OwnerList, OwnerReceipt, ProgressCard, Rows } from "@/components/OwnerList";
import { isUnread, Unread } from "@/components/Unread";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { DeskNotes } from "@/components/home/DeskNote";
import { deskGroups } from "@/lib/desk";
import { useGoOn } from "@/lib/useGoOn";
import { useOwnerRows } from "@/lib/useOwnerRows";
import {
  decisions,
  ownerNotes,
  missionDisplay,
  goesOn,
  useWorkStatus as useProgress,
  useWorkTitle,
  waitTime,
  workGroups,
  type WorkRow,
} from "@/lib/workStatus";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  CheckCircle2,
  CircleDot,
  MessageSquareText,
  MoveUpRight,
  PackageCheck,
  PauseCircle,
  RefreshCw,
} from "lucide-react";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Link, useSearch } from "wouter";
import { api, type ProgressItem } from "@/api/client";
import { Checkbox } from "@/components/affect/checkbox-clean";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { Select } from "@/components/affect/select-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";
import {
  small,
  stack,
  Issue,
  useRefreshWork,
} from "@/components/MissionActions";

const SHORT = 5;

export function ProgressPage() {
  const query = useProgress();
  const data = query.data, now = query.dataUpdatedAt;
  const titleOf = useWorkTitle();
  const [opened, setOpened] = useState<string[]>([]);
  const param = new URLSearchParams(useSearch()).get("show");
  const target = useRef<HTMLElement>(null);
  const loaded = !!data;
  const results = useResults().data ?? [];
  const notes = data?.home?.filter(it => it.remainder || it.classified) ?? [];
  const classified = new Set(notes.filter(it => it.classified && !it.remainder).map(it => it.id));
  const groups = data && !data.desk ? workGroups({
    ...data, done: data.done.filter(it => !it.recorded && !classified.has(it.matter ?? "")),
  }, now, titleOf) : undefined;
  const made = groups ? results.filter((r) => (r.state === "done" || r.state === "failed") && r.products.length > 0) : [];
  if (groups) { // 做出了东西的，看东西那一行就够了
    const shown = new Set(made.flatMap((r) => r.threads.map((x) => x.id)));
    groups.done = groups.done.filter((row) => !shown.has(row.item.thread_id ?? ""));
    groups.other = groups.other.filter((row) => row.lane === "idle" || !shown.has(row.item.thread_id ?? ""));
  }
  /** 每组先列几条，点了再全列。从别处点进来看哪一组的，那一组直接全列。 */
  const some = <T,>(rows: T[], key: string, ...from: string[]) => (from.includes(param ?? "") || opened.includes(key) ? rows : rows.slice(0, SHORT));
  const rest = (key: string, shown: number, all: number) => shown < all && (
    <button type="button" className={linkClass + " mt-2 px-1"} onClick={() => setOpened([...opened, key])}>{t`查看全部 · ${all}`}</button>
  );
  const asked = groups?.owner.filter((row) => row.lane === "owner").map((row) => row.item) ?? [];
  const broken = groups?.owner.filter((row) => row.lane === "interrupted") ?? [];
  const mine = some(asked, "owner", "owner");
  const owner = useOwnerRows(mine, now);
  const { rows } = owner;
  // 做到一半断了的另放一处，能按的和上面几件一样。
  const cut = useOwnerRows(broken.map((row) => row.item), now);
  const goOnIn = useGoOn(), goOn = (item: ProgressItem) => goOnIn(item.thread_id!);
  useLayoutEffect(() => {
    target.current?.scrollIntoView({ block: "start" });
  }, [param, loaded]);
  /** 从别处点进来要看的是这里。 */
  const at = (...keys: string[]) => (keys.includes(param ?? "") ? (el: HTMLElement | null) => { target.current = el; } : undefined);
  const card = (row: WorkRow): ReactNode => (
    <ProgressCard
      key={[row.lane, row.item.limit || row.item.mission_id || row.item.thread_id || row.item.title].join(" ")}
      item={row.item}
      condition={data!.conditions?.find((w) => w.id === row.item.wait_id)}
      lane={row.lane}
      canAnswer={data!.can_answer}
      now={now}
      ask={owner.ask}
      onReceipt={owner.setReceipt}
      same={row.same.map(card)}
      project={row.project}
    />
  );
  const of = (list: WorkRow[], ...lanes: WorkRow["lane"][]) => list.filter((row) => lanes.includes(row.lane));
  const doing = some(groups?.doing ?? [], "doing", "doing", "waiting"), done = some(groups?.done ?? [], "done", "done", "replied");
  const waits = of(doing, "waiting"), other = groups?.other ?? [];
  const later = other.some((row) => row.lane === "replied");
  return (
    <div className="graphite-page preferences-page missions-page flex min-h-0 min-w-0 flex-1 flex-col">
      <WorkHeader view="overview">
        <button
          aria-label={t`刷新进度`}
          className="p-1 text-[var(--ink-3)]"
          onClick={() => void query.refetch()}
        >
          <RefreshCw
            size={15}
            className={query.isFetching ? "animate-spin" : ""}
          />
        </button>
      </WorkHeader>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="workspace">
          <PhoneViews view="overview" />
          {query.isLoading && <p role="status">{t`正在读取进度…`}</p>}
          {isUnread(query) && <Unread of={query} />}
          {query.isError && data && (
            <div role="alert">{t`进度读取失败。`}<Button onClick={() => void query.refetch()}>{t`重试`}</Button>
            </div>
          )}
          {data?.desk && <DeskProgress data={data} items={data.desk} results={results} now={now} show={param} />}
          {data && groups && (
            <>
              <OwnerAsk owner={owner} data={data} />
              <div className="min-w-0" data-progress-board>
                <section aria-label={t`等你`} data-progress-group="owner" className="ws-lane min-w-0" ref={at("owner")}>
                  <div data-progress-lane="owner">
                    {rows.length > 0 || cut.rows.length > 0 || ownerNotes(data).length > 0
                      ? <GroupHead name={t`等你`} icon={MessageSquareText} color="var(--attention-fg)" count={decisions(data).length} />
                      : <p data-owner-none className="ws-none"><CheckCircle2 size={15} />{groups.doing.length ? t`没有等你的事` : t`没有等你的事，也没有在做的`}</p>}
                    <DeskNotes data={data} items={ownerNotes(data)} />
                    <OwnerList owner={owner} data={data} now={now} onGoOn={goOn} />
                    {rest("owner", mine.length, asked.length)}
                  </div>
                  <OwnerReceipt owner={owner} className="px-1 pt-1" />
                  {cut.rows.length > 0 && (
                    <div data-progress-state="outcome_unknown" ref={at("outcome_unknown")}>
                      <Rows rows={cut}>
                        {(own) => <ProgressCard key={own.row.key} own={own} item={own.row.item} condition={data.conditions?.find((w) => w.id === own.row.item.wait_id)} lane="interrupted" canAnswer={data.can_answer} now={now} ask={owner.ask} onGoOn={goesOn(own.row.item) ? goOn : undefined} />}
                      </Rows>
                    </div>
                  )}
                  <OwnerReceipt owner={cut} className="px-1 pt-1" />
                </section>
                {deskGroups(notes).map(({ state, name, items }) => state === "owner" || !items.length ? null :
                  state === "answer_only" ? <details className="ws-foot ws-lane" key={state} data-progress-group={state}>
                    <summary>{name} · {items.length}</summary><DeskNotes data={data} items={items} />
                  </details> : <section key={state} data-progress-group={state} className="ws-lane min-w-0">
                    <h2>{state === "failed" ? t`没做完` : t`待你看`} · {items.length}</h2>
                    <DeskNotes data={data} items={items} />
                  </section>)}
                {doing.length > 0 && (
                  <section aria-label={t`进行中`} data-progress-group="doing" className="ws-lane min-w-0" ref={at("doing", "waiting")}>
                    <GroupHead name={t`进行中`} icon={CircleDot} color="var(--working-fg)" count={groups.doing.length} />
                    <div data-progress-lane="doing">{of(doing, "doing").map(card)}</div>
                    {waits.length > 0 && <div data-progress-lane="waiting">{waits.map(card)}</div>}
                    {rest("doing", doing.length, groups.doing.length)}
                  </section>
                )}
                {made.length > 0 && (
                  <section aria-label={t`做出来的`} data-progress-group="made" className="ws-lane min-w-0">
                    <GroupHead name={t`做出来的`} icon={PackageCheck} color="var(--success-fg)" count={made.length} />
                    {made.slice(0, 6).map((r) => <ResultRow key={r.id} result={r} />)}
                    {made.length > 6 && <Link className={linkClass + " mt-2 px-1"} href="/results">{t`查看全部 · ${made.length}`}</Link>}
                  </section>
                )}
                {done.length > 0 && (
                  <section aria-label={t`刚完成`} data-progress-group="done" className="ws-lane min-w-0" ref={at("done", ...(later ? [] : ["replied"]))}>
                    <GroupHead name={t`刚完成`} icon={CheckCircle2} color="var(--success-fg)" count={groups.done.length} />
                    <div data-progress-lane="done">{done.map(card)}</div>
                    {rest("done", done.length, groups.done.length)}
                  </section>
                )}
              </div>
              {other.length > 0 && (
                <details data-progress-group="other" className="ws-foot ws-lane" open={param === "idle" || (later && param === "replied")} ref={at("idle", ...(later ? ["replied"] : []))}>
                  <summary>{t`其他`} · {other.length}</summary>
                  <div data-progress-state="idle">{of(other, "idle").map(card)}</div>
                  <div data-progress-state="replied">{of(other, "replied").map(card)}</div>
                </details>
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
}

const GroupHead = ({ name, icon: Icon, color, count }: { name: string; icon: typeof CircleDot; color: string; count: number }) => (
  <h2 className="mb-2 flex items-center gap-2 px-1 py-1 text-[13px] font-semibold">
    <Icon size={15} style={{ color }} />
    {name}
    <span className="font-normal tabular-nums text-[var(--ink-3)]">{count}</span>
  </h2>
);

function branchRef(value: string) {
  const branch = value.trim();
  if (branch.startsWith("refs/")) return branch;
  return (
    (branch.startsWith("origin/") ? "refs/remotes/" : "refs/heads/") + branch
  );
}

export function MissionWait({
  id,
  thread,
  busy,
}: {
  id: string;
  thread?: string;
  busy: boolean;
}) {
  const q = useProgress();
  const [open, setOpen] = useState(false);
  const [kind, setKind] = useState("time");
  const [target, setTarget] = useState("");
  const [at, setAt] = useState("");
  const [commit, setCommit] = useState("");
  const [subject, setSubject] = useState("");
  const [branch, setBranch] = useState("main");
  const [check, setCheck] = useState("ci");
  const [instruction, setInstruction] = useState("");
  const [answerOnly, setAnswerOnly] = useState(false);
  const [receipt, setReceipt] = useState("");
  const refresh = useRefreshWork();
  const first = kind === "mission" || kind === "confirmed"; // another mission is done, or he has said so
  const list = useQuery({
    queryKey: ["missions"],
    queryFn: api.missions,
    enabled: open && first,
  });
  const wait = useMutation({
    mutationFn: () =>
      api.controlMission(id, "wait", {
        kind: first ? "mission" : kind,
        instruction: instruction.trim(),
        answer_only: answerOnly,
        thread_id: thread,
        ...(kind === "time"
          ? {
              at: new Date(at).toISOString(),
              deadline: new Date(at).toISOString(),
            }
          : first
            ? { mission_id: target, early: kind === "mission" }
            : kind === "git"
              ? {
                  commit: commit.trim(),
                  branch: branchRef(branch),
                  subject: subject.trim(),
                }
              : { check }),
      }),
    onSuccess: async (result) => {
      setReceipt(result.receipt);
      setOpen(false);
      setInstruction("");
      setAnswerOnly(false);
      await refresh();
    },
  });
  const valid =
    kind === "time"
      ? new Date(at).getTime() > Date.now()
      : first
        ? !!target
        : kind === "check"
          ? !!check.trim()
          : commit.trim().length >= 7 && !!branch.trim();
  const current = q.data?.waiting.find((x) => x.mission_id === id);
  const passive = q.data?.replied?.some((x) => x.mission_id === id)
    ? "replied"
    : q.data?.idle?.some((x) => x.mission_id === id)
      ? "idle"
      : "doing";
  const question = q.data?.owner.find(
    (x) => x.mission_id === id && (x.generation || x.approval_id || x.choice),
  );
  if (!q.data) return null;
  return (
    <div className="mb-4 flex min-w-0 flex-wrap items-center gap-2">
      <Link
        href={
          "/progress?show=" +
          (current ? "waiting" : question ? "owner" : passive)
        }
        className={linkClass}
      >{t`查看进度`}<MoveUpRight size={13} />
      </Link>
      {current ? (
        current.ask_at && <span className={small}>{t`${waitTime(current.ask_at)} 仍无进展就问你`}</span>
      ) : question ? (
        <Link className={linkClass} href="/progress?show=owner">{t`有一项需要你决定`}</Link>
      ) : (
        !busy &&
        q.data.can_answer && (
          <Button
            size="sm"
            icon={<PauseCircle size={14} />}
            variant="secondary"
            onClick={() => setOpen(true)}
          >{t`等条件再开始`}</Button>
        )
      )}
      {receipt && current && (
        <div
          className="w-full rounded-lg bg-[var(--working-soft)] p-2.5 text-[13px]"
          role="status"
        >
          <MarkdownMessage evidence content={receipt} />
        </div>
      )}
      <Dialog
        open={open}
        onOpenChange={setOpen}
        title={t`等条件再开始`}
        description={t`等待时不调用模型。到点或条件满足后，继续推进原事项。`}
        footer={
          <div className="flex gap-2">
            <Button variant="secondary" onClick={() => setOpen(false)}>{t`取消`}</Button>
            <Button
              disabled={!valid || !instruction.trim()}
              loading={wait.isPending}
              onClick={() => wait.mutate()}
            >{t`登记等待`}</Button>
          </div>
        }
      >
        <div className={stack}>
          <Select
            label={t`等什么`}
            value={kind}
            onChange={setKind}
            options={[
              { value: "time", label: t`到指定时间` },
              { value: "mission", label: t`另一个事项做完` },
              { value: "confirmed", label: t`我确认另一个事项做完` },
              { value: "git", label: t`提交进入指定分支` },
              { value: "check", label: t`项目检查通过` },
            ]}
          />
          {kind === "time" && (
            <TextField
              label={t`本地时间`}
              type="datetime-local"
              value={at}
              onChange={(e) => setAt(e.target.value)}
            />
          )}
          {first && (
            <Select
              label={t`前置事项`}
              options={(list.data ?? [])
                .filter((m) => m.ID !== id && m.Status !== "archived")
                .map((m) => ({
                  value: m.ID,
                  label: missionDisplay(m, q.data).title,
                }))}
              value={target}
              onChange={setTarget}
              placeholder={t`选择另一事项`}
            />
          )}
          {kind === "git" && (
            <>
              <TextField
                label={t`改动名称（可选）`}
                value={subject}
                onChange={(e) => setSubject(e.target.value)}
                placeholder={t`留空时从仓库读取提交说明`}
              />
              <TextField
                label={t`提交编号`}
                value={commit}
                onChange={(e) => setCommit(e.target.value)}
              />
              <TextField
                label={t`目标分支`}
                placeholder={t`例如 main 或 origin/main`}
                value={branch}
                onChange={(e) => setBranch(e.target.value)}
              />
            </>
          )}
          {kind === "check" && (
            <TextField
              label={t`设备已登记的检查名`}
              value={check}
              onChange={(e) => setCheck(e.target.value)}
            />
          )}
          {kind !== "time" && (
            <p className={small}>{t`每 60 秒检查一次。一小时仍未满足时询问你，条件先满足则自动继续。`}</p>
          )}
          <TextArea
            label={t`满足后做什么`}
            value={instruction}
            onChange={(e) => setInstruction(e.target.value)}
            placeholder={t`例如，验证新版本的手机界面并回报结果。`}
          />
          <Checkbox
            label={t`到时只查看和回答，不改文件`}
            checked={answerOnly}
            onChange={(e) => setAnswerOnly(e.target.checked)}
          />
          <Issue error={wait.error ?? list.error} />
        </div>
      </Dialog>
    </div>
  );
}
