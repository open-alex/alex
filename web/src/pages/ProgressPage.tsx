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
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import {
  small,
  stack,
  Issue,
  useRefreshWork,
} from "@/components/MissionActions";

const lanes = [
  {
    id: "doing",
    name: "正在做",
    icon: CircleDot,
    color: "var(--working-fg)",
    empty: "当前没有正在执行的任务",
  },
  {
    id: "owner",
    name: "等你",
    icon: MessageSquareText,
    color: "var(--attention-fg)",
    empty: "没有需要你决定的事",
  },
  {
    id: "waiting",
    name: "等条件",
    icon: Clock3,
    color: "var(--ink-2)",
    empty: "没有登记中的等待",
  },
  {
    id: "done",
    name: "刚完成",
    icon: CheckCircle2,
    color: "var(--success-fg)",
    empty: "完成的事项会留在这里",
  },
] as const;
type Lane = (typeof lanes)[number]["id"];
const linkClass =
  "inline-flex items-center gap-1 text-[12px] font-medium text-[var(--working-fg)] no-underline hover:underline";
const date = (v?: string) =>
  v
    ? new Date(v).toLocaleString("zh-CN", {
        month: "numeric",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
      })
    : "";
export function ProgressStrip() {
  const { data, error } = useProgress();
  return (
    <div
      data-progress-strip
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
            {error
              ? "读取失败，可重试"
              : (data?.[id][0]?.title ?? (data ? "暂无" : "正在读取…"))}
          </span>
        </Link>
      ))}
    </div>
  );
}

export function ProgressPage() {
  const query = useProgress();
  const data = query.data;
  const [focus, setFocus] = useState<Lane | undefined>();
  const [digest, setDigest] = useState(false);
  const [notice, setNotice] = useState("");
  const param = new URLSearchParams(useSearch()).get("show");
  const target = useRef<HTMLDetailsElement>(null);
  const loaded = !!data;
  useLayoutEffect(() => {
    target.current?.scrollIntoView({ block: "start" });
  }, [param, loaded]);
  const selected =
    focus ??
    lanes.find((l) => l.id === param)?.id ??
    (data?.owner.length
      ? "owner"
      : data?.doing.length
        ? "doing"
        : data?.waiting.length
          ? "waiting"
          : "done");
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="flex h-12 shrink-0 items-center gap-3 border-b border-[var(--hairline)] px-4">
        <b className="text-[13.5px]">进度</b>
        <span className={small}>实时汇总 · 不调用模型</span>
        <Button
          className="ml-auto"
          size="sm"
          variant="secondary"
          disabled={!data}
          onClick={() => setDigest(true)}
        >
          飞书摘要
        </Button>
        <button
          aria-label="刷新进度"
          className="p-1 text-[var(--ink-3)]"
          onClick={() => void query.refetch()}
        >
          <RefreshCw
            size={15}
            className={query.isFetching ? "animate-spin" : ""}
          />
        </button>
      </header>
      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-5 md:px-6">
        <div className="mx-auto flex max-w-[1480px] flex-col gap-5">
          <div>
            <h1 className="text-[22px] font-semibold tracking-tight">
              现在的进度
            </h1>
            <p className="mt-1 text-[13px] text-[var(--ink-2)]">
              自动返修中的任务仍在「正在做」。满一小时没有新进展时，会在「等你」里询问。
            </p>
          </div>
          {notice && (
            <div
              role="status"
              className="rounded-lg bg-[var(--working-soft)] px-3 py-2 text-[13px] text-[var(--working-fg)]"
            >
              {notice}
            </div>
          )}
          {query.isPending && <p role="status">正在读取进度…</p>}
          {query.isError && (
            <div role="alert">
              进度读取失败。
              <Button onClick={() => void query.refetch()}>重试</Button>
            </div>
          )}
          {data && (
            <>
              <div
                role="tablist"
                aria-label="任务状态"
                className="grid grid-cols-4 gap-1 rounded-xl bg-[var(--fill)] p-1 md:hidden"
              >
                {lanes.map((l) => (
                  <button
                    role="tab"
                    key={l.id}
                    aria-selected={selected === l.id}
                    onClick={() => setFocus(l.id)}
                    className="rounded-lg px-0.5 py-2 text-[12px] text-[var(--ink-2)] aria-selected:bg-[var(--card)] aria-selected:font-semibold aria-selected:text-[var(--ink)] aria-selected:shadow-sm"
                  >
                    {l.name}{" "}
                    <span className="tabular-nums">{data[l.id].length}</span>
                  </button>
                ))}
              </div>
              <div
                className="grid min-w-0 grid-cols-1 items-start gap-3 md:grid-cols-2 min-[1380px]:grid-cols-4"
                data-progress-board
              >
                {lanes.map(({ id, name, icon: Icon, color, empty }) => (
                  <section
                    key={id}
                    aria-label={name}
                    data-progress-lane={id}
                    className={`min-w-0 rounded-xl border border-[var(--hairline)] bg-[var(--surface-l2)] p-2.5 ${selected === id ? "" : "max-md:hidden"}`}
                  >
                    <h2 className="mb-2 flex items-center gap-2 px-1 py-1 text-[13px] font-semibold">
                      <Icon size={15} style={{ color }} />
                      {name}
                      <span className="font-normal tabular-nums text-[var(--ink-3)]">
                        {data[id].length}
                      </span>
                    </h2>
                    {!data[id].length && (
                      <p className="px-1 py-5 text-center text-[12.5px] text-[var(--ink-3)]">
                        {empty}
                      </p>
                    )}
                    <div className="flex min-w-0 flex-col gap-2">
                      {data[id].map((item) => (
                        <ProgressCard
                          key={
                            item.approval_id ??
                            item.mission_id ??
                            item.thread_id
                          }
                          item={item}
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
                            setFocus(undefined);
                          }}
                        />
                      ))}
                    </div>
                  </section>
                ))}
              </div>
              {[
                {
                  key: "outcome_unknown",
                  name: "已中断 · 结果待核对",
                  items: data.interrupted,
                },
                {
                  key: "replied",
                  name: "已回复 · 未核实交付",
                  items: data.replied,
                },
                { key: "idle", name: "待开始", items: data.idle },
              ].map(({ key, name, items }) =>
                items?.length ? (
                  <details
                    key={key}
                    ref={param === key ? target : undefined}
                    data-progress-state={key}
                    open={key === "outcome_unknown" || param === key}
                    className="rounded-xl border border-[var(--border)] bg-[var(--card)] p-3"
                  >
                    <summary className="cursor-pointer text-[13px] font-medium">
                      {name} · {items.length}
                    </summary>
                    <div className="mt-2 grid min-w-0 gap-2 md:grid-cols-2">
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
                              <b>{item.title}</b>
                              <time className={small}>{date(item.since)}</time>
                            </div>
                            {wait && <WaitContext compact wait={wait} />}
                            <p className={small}>
                              {key === "replied" && wait?.state === "met"
                                ? "已收到回复，未核实独立交付。"
                                : item.detail}
                            </p>
                            <div className="flex gap-4">
                              {item.mission_id && (
                                <Link
                                  className={linkClass}
                                  href={"/missions/" + item.mission_id}
                                >
                                  {key === "replied" ? "查看结果" : "事项详情"}
                                </Link>
                              )}
                              {item.thread_id && (
                                <Link
                                  className={linkClass}
                                  href={"/c/" + item.thread_id}
                                >
                                  打开对话
                                </Link>
                              )}
                            </div>
                          </article>
                        );
                      })}
                    </div>
                  </details>
                ) : null,
              )}
              <details className="rounded-xl border border-[var(--border)] bg-[var(--card)] p-3">
                <summary className="cursor-pointer text-[13px] font-medium">
                  已结束的未关联对话 · {data.recent.length}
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
      <Dialog
        title="飞书摘要"
        description="和本人私聊使用同一份进度数据。这里只预览，不发送消息。"
        open={digest}
        onOpenChange={setDigest}
      >
        <MarkdownMessage content={data?.summary ?? ""} />
      </Dialog>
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
        <Button variant="ghost" size="sm" onClick={() => setShow(true)}>
          挂到事项
        </Button>
      )}
      <Dialog
        title="挂到事项"
        description={item.title}
        open={show}
        onOpenChange={setShow}
        footer={
          <Button
            disabled={!selected}
            loading={link.isPending}
            onClick={() => link.mutate()}
          >
            确认关联
          </Button>
        }
      >
        <Select
          label="选择事项"
          placeholder="选择进行中的事项"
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
    mutationFn: () =>
      api.controlMission(
        item.mission_id!,
        mode === "cancel-wait" ? "cancel-wait" : "answer",
        {
          generation: item.generation,
          ...(mode === "extend"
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
    <article
      data-progress-card
      className="flex min-w-0 flex-col gap-2 rounded-[10px] border border-[var(--border)] bg-[var(--card)] p-3 text-[13px] shadow-[0_1px_2px_rgba(0,0,0,0.02)]"
    >
      <div className={"flex flex-wrap items-center gap-1.5 " + small}>
        <span>
          {item.unassigned ? "对话" : item.approval_id ? "审批" : "事项"}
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
          {lane === "owner" && <b>没有新进展 · 请决定再等多久或直接干预</b>}
          <WaitContext wait={activeWait} compact />
        </>
      ) : (
        <p className="leading-relaxed text-[var(--ink-2)] [overflow-wrap:anywhere]">
          {item.detail}
        </p>
      )}
      <DeliveryChecklist checks={item.evidence} />
      {lane === "waiting" && (
        <p className={small}>
          {activeWait?.kind === "time"
            ? "到点自动继续"
            : item.next_check && Date.parse(item.next_check) > Date.now()
              ? "下次检查 " + date(item.next_check)
              : "等待下一次检查"}
          {item.ask_at ? " · " + date(item.ask_at) + " 仍无进展就问你" : ""}
        </p>
      )}
      {lane === "owner" && allow && (
        <div className="flex flex-wrap gap-1.5">
          {item.ask_at && (
            <Button
              size="sm"
              variant="secondary"
              onClick={() => setMode("extend")}
            >
              再等多久
            </Button>
          )}
          <Button size="sm" onClick={() => setMode("instruction")}>
            直接干预
          </Button>
        </div>
      )}
      {lane === "waiting" && allow && (
        <button
          className={linkClass + " self-start"}
          onClick={() => setMode("cancel-wait")}
        >
          取消等待
        </button>
      )}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        {item.mission_id && (
          <Link className={linkClass} href={"/missions/" + item.mission_id}>
            事项详情
            <ChevronRight size={13} />
          </Link>
        )}
        {item.thread_id && (
          <Link className={linkClass} href={"/c/" + item.thread_id}>
            {item.approval_id ? "查看审批" : "打开对话"}
            <MoveUpRight size={12} />
          </Link>
        )}
        {item.approval_id && !item.thread_id && (
          <Link href="/" className={linkClass}>
            去总台处理
          </Link>
        )}
      </div>
      <Dialog
        open={mode !== null}
        onOpenChange={(v) => {
          if (!v) setMode(null);
        }}
        title={
          mode === "extend"
            ? "再等多久"
            : mode === "instruction"
              ? "直接干预"
              : "取消等待"
        }
        description={item.title}
        footer={
          <div className="flex gap-2">
            <Button variant="secondary" onClick={() => setMode(null)}>
              返回
            </Button>
            <Button
              loading={mutate.isPending}
              disabled={
                mode === "extend"
                  ? !(Number.isSafeInteger(Number(count)) && Number(count) > 0)
                  : mode === "instruction" && !instruction.trim()
              }
              onClick={() => mutate.mutate()}
            >
              {mode === "extend"
                ? "确认延长"
                : mode === "instruction"
                  ? "交给原事项"
                  : "确认取消等待"}
            </Button>
          </div>
        }
      >
        <div className={stack}>
          {mode === "extend" ? (
            <>
              <div className="grid grid-cols-2 gap-3">
                <TextField
                  label="时长"
                  type="number"
                  min="1"
                  value={count}
                  onChange={(e) => setCount(e.target.value)}
                />
                <Select
                  label="单位"
                  options={[
                    { value: "60", label: "分钟" },
                    { value: "3600", label: "小时" },
                    { value: "86400", label: "天" },
                  ]}
                  value={unit}
                  onChange={setUnit}
                />
              </div>
              <p className={small}>
                从现在开始计算。期间如果条件满足，会自动继续。
              </p>
            </>
          ) : mode === "instruction" ? (
            <>
              <TextArea
                label="你希望怎么做"
                value={instruction}
                onChange={(e) => setInstruction(e.target.value)}
                placeholder="例如，改用已发布的版本核对，先把差异告诉我。"
              />
              <p className={small}>将原样交给这个事项，替代未触发的等待。</p>
            </>
          ) : (
            <p>取消后不会在条件满足时自动开始，已有工作和记录会保留。</p>
          )}
          <Issue error={mutate.error} />
        </div>
      </Dialog>
    </article>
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
      >
        查看进度
        <MoveUpRight size={13} />
      </Link>
      {current ? (
        <span className={small}>{date(current.ask_at)} 仍无进展就问你</span>
      ) : question ? (
        <Link className={linkClass} href="/progress?show=owner">
          有一项需要你决定
        </Link>
      ) : (
        !busy &&
        q.data.can_answer && (
          <Button size="sm" variant="secondary" onClick={() => setOpen(true)}>
            <PauseCircle size={14} />
            等条件再开始
          </Button>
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
        title="等条件再开始"
        description="等待时不调用模型。到点或条件满足后，继续推进原事项。"
        footer={
          <div className="flex gap-2">
            <Button variant="secondary" onClick={() => setOpen(false)}>
              取消
            </Button>
            <Button
              disabled={!valid || !instruction.trim()}
              loading={wait.isPending}
              onClick={() => wait.mutate()}
            >
              登记等待
            </Button>
          </div>
        }
      >
        <div className={stack}>
          <Select
            label="等什么"
            value={kind}
            onChange={setKind}
            options={[
              { value: "time", label: "到指定时间" },
              { value: "mission", label: "另一个事项完成" },
              { value: "git", label: "提交进入指定分支" },
              { value: "check", label: "项目检查通过" },
            ]}
          />
          {kind === "time" && (
            <TextField
              label="本地时间"
              type="datetime-local"
              value={at}
              onChange={(e) => setAt(e.target.value)}
            />
          )}
          {kind === "mission" && (
            <Select
              label="前置事项"
              options={(list.data ?? [])
                .filter((m) => m.ID !== id && m.Status !== "archived")
                .map((m) => ({
                  value: m.ID,
                  label: missionDisplay(m, q.data).title,
                }))}
              value={target}
              onChange={setTarget}
              placeholder="选择另一事项"
            />
          )}
          {kind === "git" && (
            <>
              <TextField
                label="改动名称（可选）"
                value={subject}
                onChange={(e) => setSubject(e.target.value)}
                placeholder="留空时从仓库读取提交说明"
              />
              <TextField
                label="提交编号"
                value={commit}
                onChange={(e) => setCommit(e.target.value)}
              />
              <TextField
                label="目标分支"
                placeholder="例如 main 或 origin/main"
                value={branch}
                onChange={(e) => setBranch(e.target.value)}
              />
            </>
          )}
          {kind === "check" && (
            <TextField
              label="节点已登记的检查名"
              value={check}
              onChange={(e) => setCheck(e.target.value)}
            />
          )}
          {kind !== "time" && (
            <p className={small}>
              每 60 秒检查一次。一小时仍未满足时询问你，条件先满足则自动继续。
            </p>
          )}
          <TextArea
            label="满足后做什么"
            value={instruction}
            onChange={(e) => setInstruction(e.target.value)}
            placeholder="例如，验证新版本的手机界面并回报结果。"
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
      <div role="region" aria-label="这件事等你决定">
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
        <Link className={linkClass} href="/progress?show=waiting">
          查看进度 <ChevronRight size={13} />
        </Link>
      </div>
    );
  }
  return (
    <div className="flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-xl border border-[var(--border)] px-3 py-2">
      <span className="min-w-0 flex-1 text-[12.5px] text-[var(--ink-2)] [overflow-wrap:anywhere]">
        {notice || active.detail}
      </span>
      <Link
        className={linkClass}
        href={
          active.phase === "waiting"
            ? "/progress?show=waiting"
            : "/progress?show=doing"
        }
      >
        查看进度
        <ChevronRight size={13} />
      </Link>
    </div>
  );
}
