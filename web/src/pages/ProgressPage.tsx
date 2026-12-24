import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { WorkHeader } from "./WorkHeader";
import { workCode } from "@/lib/workStatus";
import { OwnerNotice } from "@/components/OwnerNotice";
import { isUnread, Unread } from "@/components/Unread";
import { WaitContext } from "@/components/WaitContext";
import {
  waitForMission,
  useWorkStatus as useProgress,
  missionDisplay,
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
} from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import { Link, useSearch } from "wouter";
import { DeliveryChecklist } from "@/components/DeliveryChecklist";
import {
  api,
  type ProgressItem,
  type WaitInfo,
  type ProgressSnapshot,
} from "@/api/client";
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
    empty: t`完成的事项会留在这里`,
  },
] as const;
type Lane = (typeof lanes)[number]["id"];
const linkClass =
  "inline-flex items-center gap-1 text-[12px] font-medium text-[var(--working-fg)] no-underline hover:underline";
const date = (v?: string) =>
  v
    ? new Date(v).toLocaleString(locale, {
        month: "numeric",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
      })
    : "";
export function ProgressStrip() {
  const query = useProgress();
  const data = query.data;
  if (isUnread(query)) return <Unread of={query} />;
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
          className="flex min-w-0 flex-col gap-1 rounded-xl border border-[var(--border)] bg-[var(--card)] px-3 py-2.5 no-underline hover:bg-[var(--fill)]"
        >
          <span className="flex items-center gap-2 text-[13px] font-medium text-[var(--ink-2)]">
            <Icon size={15} style={{ color }} />
            {name}
            <strong className="ml-auto text-base tabular-nums text-[var(--ink)]">
              {data?.[id].length ?? "—"}
            </strong>
          </span>
          <span className={"truncate " + small}>
            {data?.[id][0]?.title ?? (data ? t`暂无` : t`正在读取…`)}
          </span>
        </Link>
      ))}
    </div>
  );
}

export function ProgressPage() {
  const query = useProgress();
  const data = query.data;
  const missions = useQuery({ queryKey: ["missions"], queryFn: api.missions });
  const titles = new Map(
    (missions.data ?? []).map((m) => [m.ID, missionDisplay(m, data).title]),
  );
  const displayItem = (item: ProgressItem) => ({
    ...item,
    title: item.mission_id
      ? (titles.get(item.mission_id) ?? item.title)
      : item.title,
  });
  const [notice, setNotice] = useState("");
  const param = new URLSearchParams(useSearch()).get("show");
  const target = useRef<HTMLElement>(null);
  const loaded = !!data;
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
          {notice && (
            <div
              role="status"
              className="rounded-lg bg-[var(--working-soft)] px-3 py-2 text-[13px] text-[var(--working-fg)]"
            >
              {notice}
            </div>
          )}
          {query.isPending && <p role="status">{t`正在读取进度…`}</p>}
          {query.isError && (
            <div role="alert">{t`进度读取失败。`}<Button onClick={() => void query.refetch()}>{t`重试`}</Button>
            </div>
          )}
          {data && (
            <>
              <div className="min-w-0" data-progress-board>
                {!lanes.some((l) => data[l.id].length > 0) && (
                  <p className="my-6 text-sm text-[var(--ink-2)]">{t`暂时没有进行中或需要处理的任务。`}</p>
                )}
                {[lanes[1], lanes[0], lanes[2], lanes[3]].map(
                  ({ id, name, icon: Icon, color, empty }) => (
                    <section
                      key={id}
                      aria-label={name}
                      data-progress-lane={id}
                      className="ws-lane min-w-0"
                      hidden={!data[id].length && param !== id}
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
                      {!data[id].length && (
                        <p className="px-1 py-5 text-center text-[12.5px] text-[var(--ink-3)]">
                          {empty}
                        </p>
                      )}
                      <div className="min-w-0">
                        {data[id].map((item) => (
                          <ProgressCard
                            key={
                              item.approval_id ??
                              item.mission_id ??
                              item.thread_id
                            }
                            item={displayItem(item)}
                            condition={
                              item.wait_id
                                ? data.conditions?.find(
                                    (w) => w.id === item.wait_id,
                                  )
                                : undefined
                            }
                            lane={id}
                            canAnswer={data.can_answer}
                            onReceipt={(s) => {
                              setNotice(s);
                            }}
                          />
                        ))}
                      </div>
                    </section>
                  ),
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
                  name: t`有结果，等你看`,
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
                                {displayItem(item).title}
                              </b>
                              <time className={small}>{date(item.since)}</time>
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
              <details hidden={!data.recent.length} className="ws-foot">
                <summary className="cursor-pointer text-[13px] font-medium">{t`已结束的未关联对话 · ${data.recent.length}`}
                </summary>
                <div className="mt-2 divide-y divide-[var(--hairline)]">
                  {data.recent.map((item) => (
                    <Recent
                      key={item.thread_id}
                      item={item}
                      progress={data}
                      enabled={data.can_answer}
                    />
                  ))}
                </div>
              </details>
            </>
          )}
        </div>
      </div>
    </div>
  );
}

function Recent({
  item,
  enabled,
  progress,
}: {
  item: ProgressItem;
  enabled: boolean;
  progress: ProgressSnapshot;
}) {
  const [show, setShow] = useState(false);
  const [selected, setSelected] = useState("");
  const list = useQuery({
    queryKey: ["missions"],
    queryFn: api.missions,
    enabled: show,
  });
  const refresh = useRefreshWork();
  const link = useMutation({
    mutationFn: () => api.linkMission(selected, item.thread_id!),
    onSuccess: async () => {
      setShow(false);
      await refresh();
    },
  });
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-2 py-2">
      <Link
        className="min-w-0 flex-1 truncate text-[13px] text-[var(--ink)] no-underline hover:underline"
        href={"/c/" + item.thread_id}
      >
        {item.title}
      </Link>
      <span className={small}>
        {item.detail} · {date(item.since)}
      </span>
      {enabled && (
        <Button variant="ghost" size="sm" onClick={() => setShow(true)}>{t`挂到事项`}</Button>
      )}
      <Dialog
        title={t`挂到事项`}
        description={item.title}
        open={show}
        onOpenChange={setShow}
        footer={
          <Button
            disabled={!selected}
            loading={link.isPending}
            onClick={() => link.mutate()}
          >{t`确认关联`}</Button>
        }
      >
        <Select
          label={t`选择事项`}
          placeholder={t`选择进行中的事项`}
          options={(list.data ?? [])
            .filter((m) => m.Status === "active")
            .map((m) => ({
              value: m.ID,
              label: missionDisplay(m, progress).title,
            }))}
          value={selected}
          onChange={setSelected}
        />
        <Issue error={link.error ?? list.error} />
      </Dialog>
    </div>
  );
}

function ProgressCard({
  item,
  condition,
  lane,
  canAnswer,
  onReceipt,
}: {
  item: ProgressItem;
  condition?: WaitInfo;
  lane: Lane;
  canAnswer: boolean;
  onReceipt: (v: string) => void;
}) {
  const [mode, setMode] = useState<
    "extend" | "instruction" | "cancel-wait" | null
  >(null);
  const [count, setCount] = useState("2");
  const [unit, setUnit] = useState("3600");
  const [instruction, setInstruction] = useState("");
  const refresh = useRefreshWork();
  const mutate = useMutation({
    mutationFn: (command?: string) =>
      api.controlMission(
        item.mission_id!,
        mode === "cancel-wait" ? "cancel-wait" : "answer",
        {
          generation: item.generation,
          ...(command
            ? { instruction: command }
            : mode === "extend"
              ? { wait_seconds: Number(count) * Number(unit) }
              : mode === "instruction"
                ? { instruction }
                : {}),
        },
      ),
    onSuccess: async (res) => {
      setMode(null);
      onReceipt(res.receipt);
      await refresh();
    },
    onError: () => {
      void refresh();
    },
  });
  const allow = canAnswer && item.mission_id && item.generation;
  const activeWait =
    condition?.state === "waiting" && item.phase === "waiting"
      ? condition
      : null;
  return (
    <article data-progress-card className="min-w-0 [overflow-wrap:anywhere]">
      <div className="min-w-0 flex-[1_1_335px]">
        <div className={"flex flex-wrap items-center gap-1.5 mb-1 " + small}>
          <span>
            {item.unassigned
              ? t`对话`
              : item.approval_id
                ? t`审批`
                : item.mission_id
                  ? workCode(item.mission_id)
                  : t`事项`}
          </span>
          <time dateTime={item.since} className="ml-auto">
            {date(item.since)}
          </time>
        </div>
        <h3 className="text-[14px] font-semibold leading-snug [overflow-wrap:anywhere]">
          {item.title}
        </h3>
        {activeWait ? (
          <>
            {lane === "owner" && <b>{t`没有新进展 · 请决定再等多久或直接干预`}</b>}
            <WaitContext wait={activeWait} compact />
          </>
        ) : (
          <p className="leading-relaxed text-[var(--ink-2)] [overflow-wrap:anywhere]">
            {item.detail}
          </p>
        )}
        {item.notice && (
          <p className={small}>
            <OwnerNotice notice={item.notice} />
          </p>
        )}
        <Uncommitted files={item.files} />
        <DeliveryChecklist checks={item.evidence} />
      </div>
      {lane === "doing" && canAnswer && <StopCheck item={item} onReceipt={onReceipt} />}
      {lane === "waiting" && (
        <p className={small}>
          {activeWait?.kind === "time"
            ? t`到点自动继续`
            : item.next_check && Date.parse(item.next_check) > Date.now()
              ? t`下次检查 ${date(item.next_check)}`
              : t`等待下一次检查`}
          {item.ask_at ? t` · ${date(item.ask_at)} 仍无进展就问你` : ""}
        </p>
      )}
      {lane === "owner" && allow && (
        <div className="flex flex-wrap gap-1.5">
          {item.ask_at && (
            <Button
              size="sm"
              variant="secondary"
              onClick={() => setMode("extend")}
            >{t`再等多久`}</Button>
          )}
          {item.recheck && (
            <Button
              size="sm"
              loading={mutate.isPending && !mode}
              onClick={() => mutate.mutate(item.recheck)}
            >
              {item.recheck}
            </Button>
          )}
          <Button
            size="sm"
            variant={item.recheck ? "secondary" : undefined}
            onClick={() => setMode("instruction")}
          >{t`直接干预`}</Button>
          {!mode && <Issue error={mutate.error} />}
        </div>
      )}
      {lane === "waiting" && allow && (
        <button
          className={linkClass + " self-start"}
          onClick={() => setMode("cancel-wait")}
        >{t`取消等待`}</button>
      )}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        {item.mission_id && (
          <Link className={linkClass} href={"/missions/" + item.mission_id}>{t`事项详情`}<ChevronRight size={13} />
          </Link>
        )}
        {item.thread_id && (
          <Link className={linkClass} href={"/c/" + item.thread_id}>
            {item.approval_id ? t`查看审批` : t`打开对话`}
            <MoveUpRight size={12} />
          </Link>
        )}
        {item.approval_id && !item.thread_id && (
          <Link href="/" className={linkClass}>{t`去总台处理`}</Link>
        )}
      </div>
      <Dialog
        open={mode !== null}
        onOpenChange={(v) => {
          if (!v) setMode(null);
        }}
        title={
          mode === "extend"
            ? t`再等多久`
            : mode === "instruction"
              ? t`直接干预`
              : t`取消等待`
        }
        description={item.title}
        footer={
          <div className="flex gap-2">
            <Button variant="secondary" onClick={() => setMode(null)}>{t`返回`}</Button>
            <Button
              loading={mutate.isPending}
              disabled={
                mode === "extend"
                  ? !(Number.isSafeInteger(Number(count)) && Number(count) > 0)
                  : mode === "instruction" && !instruction.trim()
              }
              onClick={() => mutate.mutate(undefined)}
            >
              {mode === "extend"
                ? t`确认延长`
                : mode === "instruction"
                  ? t`交给原事项`
                  : t`确认取消等待`}
            </Button>
          </div>
        }
      >
        <div className={stack}>
          {mode === "extend" ? (
            <>
              <div className="grid grid-cols-2 gap-3">
                <TextField
                  label={t`时长`}
                  type="number"
                  min="1"
                  value={count}
                  onChange={(e) => setCount(e.target.value)}
                />
                <Select
                  label={t`单位`}
                  options={[
                    { value: "60", label: t`分钟` },
                    { value: "3600", label: t`小时` },
                    { value: "86400", label: t`天` },
                  ]}
                  value={unit}
                  onChange={setUnit}
                />
              </div>
              <p className={small}>{t`从现在开始计算。期间如果条件满足，会自动继续。`}</p>
            </>
          ) : mode === "instruction" ? (
            <>
              <TextArea
                label={t`你希望怎么做`}
                value={instruction}
                onChange={(e) => setInstruction(e.target.value)}
                placeholder={t`例如，改用已发布的版本核对，先把差异告诉我。`}
              />
              <p className={small}>{t`将原样交给这个事项，替代未触发的等待。`}</p>
            </>
          ) : (
            <p>{t`取消后不会在条件满足时自动开始，已有工作和记录会保留。`}</p>
          )}
          <Issue error={mutate.error} />
        </div>
      </Dialog>
    </article>
  );
}

function Uncommitted({ files }: { files?: string[] }) {
  if (!files?.length) return null;
  return (
    <details data-uncommitted className={small}>
      <summary className="cursor-pointer">{t`没提交的文件 · ${files.length}`}</summary>
      <ul className="mt-1 max-h-40 overflow-y-auto">
        {files.map((f) => (
          <li key={f} className="[overflow-wrap:anywhere]">
            <code>{f}</code>
          </li>
        ))}
      </ul>
    </details>
  );
}

function StopCheck({
  item,
  onReceipt,
}: {
  item: ProgressItem;
  onReceipt: (v: string) => void;
}) {
  const refresh = useRefreshWork();
  const stop = useMutation({
    mutationFn: () => api.interruptThread(item.thread_id!),
    onSuccess: (res) => onReceipt(res.message ?? ""),
    onSettled: () => refresh(),
  });
  if (!item.checking || !item.thread_id) return null;
  return (
    <div>
      <Button
        size="sm"
        variant="secondary"
        loading={stop.isPending}
        onClick={() => stop.mutate()}
      >{t`停止检查`}</Button>
      <Issue error={stop.error} />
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
        <span className={small}>{t`${date(current.ask_at)} 仍无进展就问你`}</span>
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
  const { data } = useProgress(!!id);
  const [notice, setNotice] = useState("");
  if (!data || !id) return null;
  const pending = data.owner.find(
    (item) => item.mission_id === id && !!item.generation && !item.approval_id,
  );
  const active = [...data.doing, ...data.waiting].find(
    (item) => item.mission_id === id,
  );
  if (pending && (!pending.thread_id || pending.thread_id === thread)) {
    return (
      <div role="region" aria-label={t`这件事等你决定`}>
        <ProgressCard
          item={pending}
          condition={waitForMission(data, id)}
          lane="owner"
          canAnswer={data.can_answer}
          onReceipt={setNotice}
        />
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
        {notice || active.detail}
      </span>
      {data.can_answer && <StopCheck item={active} onReceipt={setNotice} />}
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
