import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { WorkHeader } from "./WorkHeader";
import { OwnerAsk } from "@/components/OwnerAsk";
import { linkClass, OwnerList, OwnerReceipt, ProgressCard, StopCheck } from "@/components/OwnerList";
import { isUnread, Unread } from "@/components/Unread";
import { WaitContext } from "@/components/WaitContext";
import { useOwnerRows, type OwnerRows } from "@/lib/useOwnerRows";
import {
  missionDisplay,
  useWorkStatus as useProgress,
  useWorkTitle,
  waitForMission,
  waitTime,
  workCode,
} from "@/lib/workStatus";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  CheckCircle2,
  ChevronRight,
  Clock3,
  CircleDot,
  MessageSquareText,
  MoveUpRight,
  PauseCircle,
  RefreshCw,
  Unplug,
} from "lucide-react";
import { Fragment, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Link, useSearch } from "wouter";
import { api, type ProgressItem, type ProgressSnapshot } from "@/api/client";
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

const lanes = [
  {
    id: "doing",
    name: t`正在做`,
    icon: CircleDot,
    color: "var(--working-fg)",
    empty: t`当前没有正在执行的任务`,
  },
  {
    id: "owner",
    name: t`等你`,
    icon: MessageSquareText,
    color: "var(--attention-fg)",
    empty: t`没有需要你决定的事`,
  },
  {
    id: "waiting",
    name: t`等条件`,
    icon: Clock3,
    color: "var(--ink-2)",
    empty: t`没有登记中的等待`,
  },
  {
    id: "done",
    name: t`刚完成`,
    icon: CheckCircle2,
    color: "var(--success-fg)",
    empty: t`最近 24 小时还没有事情完成`,
  },
] as const;
const SHORT = 5;
const cell = "flex min-w-0 flex-col gap-1 rounded-xl border border-[var(--border)] bg-[var(--card)] px-3 py-2.5 no-underline hover:bg-[var(--fill)]";

export function ProgressStrip() {
  const query = useProgress();
  const data = query.data;
  const titleOf = useWorkTitle();
  const broken = data?.interrupted ?? [];
  return (
    <div
      data-progress-strip
      data-now
      className="grid min-w-0 grid-cols-2 gap-2 sm:grid-cols-4"
    >
      {lanes.map(({ id, name, icon: Icon, color }) => (
        <Link
          key={id}
          href={"/progress?show=" + id}
          className={cell}
        >
          <span className="flex items-center gap-2 text-[13px] font-medium text-[var(--ink-2)]">
            <Icon size={15} style={{ color }} />
            {name}
            <strong className="ml-auto text-base tabular-nums text-[var(--ink)]">
              {data?.[id].length ?? "—"}
            </strong>
          </span>
          <span className={"truncate " + small}>
            {data
              ? data[id].length ? titleOf(data[id][0]) : t`暂无`
              : isUnread(query) ? t`没读到` : t`正在读取…`}
          </span>
        </Link>
      ))}
      {/* 断掉的不在上面四栏里，有才写，免得四栏全是 0 像什么都没发生。 */}
      {broken.length > 0 && (
        <Link href="/progress?show=outcome_unknown" className={"alex-fade-in col-span-full " + cell}>
          <span className="flex items-center gap-2 text-[13px] font-medium text-[var(--ink-2)]">
            <Unplug size={15} style={{ color: "var(--danger-fg)" }} />
            {t`已中断`}
            <span className={small}>{t`没做完就断了，可以接着说`}</span>
            <strong className="ml-auto text-base tabular-nums text-[var(--ink)]">{broken.length}</strong>
          </span>
          <span className={"truncate " + small}>{titleOf(broken[0])}</span>
        </Link>
      )}
    </div>
  );
}

export function ProgressPage() {
  const query = useProgress();
  const data = query.data;
  const titleOf = useWorkTitle();
  const [opened, setOpened] = useState<string[]>([]);
  const param = new URLSearchParams(useSearch()).get("show");
  const target = useRef<HTMLElement>(null);
  const loaded = !!data;
  const inLane = (id: (typeof lanes)[number]["id"]) => {
    const all = (data?.[id] ?? []).map((item) => ({ ...item, title: titleOf(item) }));
    return param === id || opened.includes(id) ? all : all.slice(0, SHORT);
  };
  const owner = useOwnerRows(inLane("owner"), query.dataUpdatedAt);
  const { rows } = owner;
  useLayoutEffect(() => {
    target.current?.scrollIntoView({ block: "start" });
  }, [param, loaded]);
  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col">
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="workspace">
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
          {query.isLoading && <p role="status">{t`正在读取进度…`}</p>}
          {isUnread(query) && <Unread of={query} />}
          {query.isError && data && (
            <div role="alert">{t`进度读取失败。`}<Button onClick={() => void query.refetch()}>{t`重试`}</Button>
            </div>
          )}
          {data && (
            <>
              <OwnerAsk owner={owner} data={data} />
              <div className="min-w-0" data-progress-board>
                {!rows.length && !data.interrupted?.length && !lanes.some((l) => data[l.id].length > 0) && (
                  <p className="my-6 text-sm text-[var(--ink-2)]">{t`暂时没有进行中或需要处理的任务。`}</p>
                )}
                {[lanes[1], lanes[0], lanes[2], lanes[3]].map(
                  ({ id, name, icon: Icon, color, empty }) => {
                    const items = inLane(id);
                    return (
                    <Fragment key={id}>
                    <section
                      aria-label={name}
                      data-progress-lane={id}
                      className="ws-lane min-w-0"
                      hidden={!(id === "owner" ? rows : data[id]).length && param !== id}
                      ref={
                        param === id
                          ? (el) => {
                              target.current = el;
                            }
                          : undefined
                      }
                    >
                      <h2 className="mb-2 flex items-center gap-2 px-1 py-1 text-[13px] font-semibold">
                        <Icon size={15} style={{ color }} />
                        {name}
                        {id === "doing" &&
                          data.doing.some((t) => t.mission_id) && (
                            <Link
                              href="/missions?status=active"
                              className={linkClass + " ml-auto"}
                            >{t`在列表中查看`}</Link>
                          )}
                        <span className="font-normal tabular-nums text-[var(--ink-3)]">
                          {data[id].length}
                        </span>
                      </h2>
                      {!(id === "owner" ? rows : data[id]).length && (
                        <p className="px-1 py-5 text-center text-[12.5px] text-[var(--ink-3)]">
                          {empty}
                        </p>
                      )}
                      <div className="min-w-0">
                        {id === "owner" ? (
                          <OwnerList owner={owner} data={data} now={query.dataUpdatedAt} />
                        ) : (
                          items.map((item) => (
                            <ProgressCard
                              key={item.mission_id ?? item.thread_id}
                              item={item}
                              condition={data.conditions?.find((w) => w.id === item.wait_id)}
                              lane={id}
                              canAnswer={data.can_answer}
                              now={query.dataUpdatedAt}
                              ask={owner.ask}
                              onReceipt={owner.setReceipt}
                            />
                          ))
                        )}
                      </div>
                      {items.length < data[id].length && (
                        <button type="button" className={linkClass + " mt-2 px-1"} onClick={() => setOpened([...opened, id])}>{t`查看全部 · ${data[id].length}`}</button>
                      )}
                    </section>
                    {id === "owner" && <OwnerReceipt owner={owner} className={"mb-[22px] px-1" + (rows.length ? " -mt-[14px]" : "")} />}
                    </Fragment>
                    );
                  },
                )}
              </div>
              {[
                {
                  key: "outcome_unknown",
                  name: t`已中断 · 结果待核对`,
                  items: data.interrupted,
                },
                {
                  key: "replied",
                  name: t`有结果，可以看了`,
                  items: data.replied,
                },
                { key: "idle", name: t`待开始`, items: data.idle },
              ].map(({ key, name, items }) =>
                items?.length ? (
                  <details
                    key={key}
                    ref={
                      param === key
                        ? (el) => {
                            target.current = el;
                          }
                        : undefined
                    }
                    data-progress-state={key}
                    open={key === "outcome_unknown" || param === key}
                    className="ws-foot"
                  >
                    <summary className="cursor-pointer text-[13px] font-medium">
                      {name} · {items.length}
                    </summary>
                    <div className="mt-2 grid min-w-0 gap-2">
                      {items.map((item) => {
                        const wait = item.wait_id
                          ? data.conditions?.find((w) => w.id === item.wait_id)
                          : undefined;
                        return (
                          <article
                            key={item.mission_id || item.thread_id}
                            className="min-w-0 space-y-2 rounded-lg border border-[var(--hairline)] p-3 text-[13px] [overflow-wrap:anywhere]"
                          >
                            <div className="flex flex-wrap justify-between gap-2">
                              <b>
                                {item.mission_id && (
                                  <code className="ws-code mr-2">
                                    {workCode(item.mission_id)}
                                  </code>
                                )}
                                {titleOf(item)}
                              </b>
                              <time className={small}>{waitTime(item.since)}</time>
                            </div>
                            {wait && <WaitContext compact wait={wait} />}
                            <p className={small}>
                              {key === "replied" && wait?.state === "met"
                                ? t`已收到回复，未核实独立交付。`
                                : item.detail}
                            </p>
                            <div className="flex gap-4">
                              {item.mission_id && (
                                <Link
                                  className={linkClass}
                                  href={"/missions/" + item.mission_id}
                                >
                                  {key === "replied" ? t`查看结果` : t`事项详情`}
                                </Link>
                              )}
                              {item.thread_id && (
                                <Link
                                  className={linkClass}
                                  href={"/c/" + item.thread_id}
                                >{t`打开对话`}</Link>
                              )}
                            </div>
                          </article>
                        );
                      })}
                    </div>
                  </details>
                ) : null,
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
}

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
  const [receipt, setReceipt] = useState("");
  const refresh = useRefreshWork();
  const list = useQuery({
    queryKey: ["missions"],
    queryFn: api.missions,
    enabled: open && kind === "mission",
  });
  const wait = useMutation({
    mutationFn: () =>
      api.controlMission(id, "wait", {
        kind,
        instruction: instruction.trim(),
        thread_id: thread,
        ...(kind === "time"
          ? {
              at: new Date(at).toISOString(),
              deadline: new Date(at).toISOString(),
            }
          : kind === "mission"
            ? { mission_id: target }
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
      await refresh();
    },
  });
  const valid =
    kind === "time"
      ? new Date(at).getTime() > Date.now()
      : kind === "mission"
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
    (x) => x.mission_id === id && (x.generation || x.approval_id),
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
        <span className={small}>{t`${waitTime(current.ask_at)} 仍无进展就问你`}</span>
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
        <p
          className="w-full rounded-lg bg-[var(--working-soft)] p-2.5 text-[13px]"
          role="status"
        >
          {receipt}
        </p>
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
              { value: "mission", label: t`另一个事项完成` },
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
          {kind === "mission" && (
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
          <Issue error={wait.error ?? list.error} />
        </div>
      </Dialog>
    </div>
  );
}

// Keep the pending decision next to the conversation it will affect.
export function ThreadProgress({
  id,
  thread,
}: {
  id?: string;
  thread?: string;
}) {
  const { data, dataUpdatedAt } = useProgress(!!id);
  const owner = useOwnerRows(
    data?.owner.filter((item) => item.mission_id === id && !!item.generation && !item.approval_id && (!item.thread_id || item.thread_id === thread)).slice(0, 1) ?? [],
    dataUpdatedAt,
  );
  const active = data && [...data.doing, ...data.waiting].find((item) => item.mission_id === id);
  // 安排下去的有了结果，“已安排”那句就过时了。
  const going = !!active, { setReceipt } = owner;
  useEffect(() => {
    if (!going) setReceipt("");
  }, [going, setReceipt]);
  if (!data || !id) return null;
  return (
    <>
      <ThreadState id={id} thread={thread} active={active} owner={owner} data={data} now={dataUpdatedAt} />
      <OwnerAsk owner={owner} data={data} />
    </>
  );
}

function ThreadState({ id, thread, active, owner, data, now }: { id: string; thread?: string; active?: ProgressItem; owner: OwnerRows; data: ProgressSnapshot; now: number }) {
  if (owner.rows.length || (owner.receipt && !active)) {
    return (
      <div role="region" aria-label={t`这件事等你决定`}>
        <OwnerList owner={owner} data={data} now={now} />
        <OwnerReceipt owner={owner} />
      </div>
    );
  }
  if (!active || (active.thread_id && active.thread_id !== thread)) return null;
  const wait = waitForMission(data, id);
  if (active.phase === "waiting" && wait?.state === "waiting") {
    return (
      <div className="min-w-0 rounded-xl border border-[var(--border)] px-3 py-2">
        <WaitContext wait={wait} compact />
        <Link className={linkClass} href="/progress?show=waiting">{t`查看进度`}{" "}<ChevronRight size={13} />
        </Link>
      </div>
    );
  }
  return (
    <div className="flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-xl border border-[var(--border)] px-3 py-2">
      <span className="min-w-0 flex-1 text-[12.5px] text-[var(--ink-2)] [overflow-wrap:anywhere]">
        {owner.receipt || active.detail}
      </span>
      {data.can_answer && <StopCheck item={active} onReceipt={owner.setReceipt} />}
      <Link
        className={linkClass}
        href={
          active.phase === "waiting"
            ? "/progress?show=waiting"
            : "/progress?show=doing"
        }
      >{t`查看进度`}<ChevronRight size={13} />
      </Link>
    </div>
  );
}
