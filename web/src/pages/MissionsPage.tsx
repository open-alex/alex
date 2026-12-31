import "@/styles/graphite.css";
import "./preferences.css";
import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { Subtasks } from "@/components/Subtasks";
import { MissionReview } from "@/components/MissionReview";
import { ResultDetail } from "@/components/results/ResultDetail";
import { ResultRow } from "@/components/results/ResultRow";
import { useResults } from "./ResultsPage";
import { PhoneViews, WorkHeader } from "./WorkHeader";
import { instructionSummary, isRepair, workCode } from "@/lib/workStatus";
import { Search } from "lucide-react";
import { WaitContext } from "@/components/WaitContext";
import {
  useWorkStatus,
  useWorkStatusOf,
  waitLine,
  waitTime,
  clockTime,
  missionDisplay,
  liveWord,
  isWakePrompt,
  originalInstruction,
} from "@/lib/workStatus";
import { datedReply, deskNames } from "@/lib/desk";
import { MissionReply } from "@/components/MissionReply";
import { MissionWait } from "./ProgressPage";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  ArrowUpRight,
  ChevronLeft,
  Target,
  Play,
  MessagesSquare,
  History,
  FolderKanban,
} from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { Link, useLocation, useParams, useSearch } from "wouter";
import { isUnread, Reading, Unread } from "@/components/Unread";
import { latestFirst, useMissionPages } from "@/lib/useMissionPages";
import { Spinner } from "@/components/affect/spinner-clean";
import { Continuation } from "@/components/Continuation";
import { api, type MissionDetail } from "@/api/client";
import { DeleteMission } from "@/components/DeleteMission";
import { DeliveryChecklist } from "@/components/DeliveryChecklist";
import { useDraftById } from "@/lib/useDraftById";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { CodeBlock } from "@/components/affect/code-block-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { Select } from "@/components/affect/select-clean";
import { TextField } from "@/components/affect/text-field-clean";
import {
  Issue,
  stack,
  small,
  field,
  stateName,
  useRefreshWork,
  lines,
} from "@/components/MissionActions";

const row =
  "flex min-w-0 items-center justify-between gap-2 rounded-lg px-2 py-2.5 text-[var(--ink)] no-underline hover:bg-[var(--fill)]";
const action =
  "flex items-center gap-1 text-[12px] text-[var(--working-fg)] hover:underline";
const line = "flex flex-wrap items-center justify-between gap-2";
/** 接连翻了几页都没有要找的，就停下来问。 */
const DRY = 3;

export function MissionsPage() {
  const [, navigate] = useLocation();
  const { missionId } = useParams<{ missionId?: string }>();
  const params = new URLSearchParams(useSearch());
  const [search, setSearch] = useState(params.get("q") ?? "");
  const [filter, setFilter] = useState(params.get("status") ?? "");
  const q = search.trim().toLowerCase();
  const back = new URLSearchParams();
  if (q) back.set("q", search);
  if (filter) back.set("status", filter);
  const listUrl = "/missions" + (back.size ? "?" + back.toString() : "");
  const words = q.replace(/^#/, "");
  const list = useMissionPages();
  const found = useMissionPages(words, !!words && !missionId);
  const missions = latestFirst([...list.rows, ...found.rows]);
  const status = useWorkStatus().data;
  const byMission = new Map(
    [
      ...(status?.idle ?? []),
      ...(status?.interrupted ?? []),
      ...(status?.done ?? []),
      ...(status?.replied ?? []),
      ...(status?.waiting ?? []),
      ...(status?.doing ?? []),
      ...(status?.owner ?? []),
    ].map((item) => [item.mission_id, item]),
  );
  const desk = new Map(status?.desk?.map((item) => [item.id, item]));
  const names = deskNames();
  const deliveryStates = ["failed", "undelivered", "delivered", "unverified"] as const;
  const entries = missions.map((m) => {
    const display = missionDisplay(m, status);
    const r = byMission.get(m.ID);
    const matter = r?.matter ? desk.get(r.matter) : undefined;
    const delivery = matter && deliveryStates.some((state) => state === matter.state) ? matter : undefined;
    const live = matter ? (matter.state === "delivered" ? matter.live_at : undefined)
      : r?.live === "live" ? r.live_at : undefined;
    const receipt = !status?.desk && r?.live && r.live !== "none" ? liveWord(r) : undefined;
    return {
      m,
      ...display,
      active: display.state === "doing" || display.state === "waiting",
      state: delivery?.state ?? display.state,
      label: delivery ? names[delivery.state] : receipt ?? display.label,
      summary:
        display.wait?.state === "waiting"
          ? waitLine(display.wait)
          : r?.outcome ? datedReply(r.outcome, r.outcome_at, live)
          : r?.step || r?.detail || originalInstruction(m.Ledger?.objective || ""),
    };
  });
  const visible = entries.filter(
    ({ m, title, label, summary, active }) =>
      // 删掉的不在清单里，要找回时筛「已归档」。
      (filter ? true : m.Status !== "archived") &&
      (!filter ||
        label === filter ||
        (filter === "active" && active)) &&
      [title, summary, workCode(m.ID), m.ID, m.Title, m.Ledger?.objective]
        .join(" ")
        .toLowerCase()
        .includes(q),
  );
  const pages = words ? found : list;
  // Completed missions may now carry a delivery label as well.
  const older = pages.more && (!filter || [stateName("completed"), stateName("archived"), ...deliveryStates.map((state) => names[state]), t`已上线`, t`排队上线`].includes(filter));
  const tail = useRef<HTMLDivElement>(null);
  const view = words + "\n" + filter;
  const [dry, setDry] = useState({ view, rows: 0, times: 0 });
  const rare = dry.view === view && dry.rows === visible.length && dry.times >= DRY;
  const turn = () => {
    setDry({ view, rows: visible.length, times: dry.view === view && dry.rows === visible.length ? (dry.times % DRY) + 1 : 1 });
    pages.turn();
  };
  useEffect(() => {
    const end = tail.current;
    if (!end || pages.turning || pages.stuck || rare) return;
    const io = new IntersectionObserver(([seen]) => seen?.isIntersecting && turn(), { root: end.closest(".overflow-y-auto"), rootMargin: "600px 0px" });
    io.observe(end);
    return () => io.disconnect();
  });
  const missionList = (
    <div>
      <h2 className="res-note">{t`推进记录`} · <span data-mission-total>{list.total}</span></h2>
      <div className="ws-form">
        <TextField
          className="work-search min-w-0 flex-1"
          prefix={<Search size={16} aria-hidden />}
          size="lg"
          type="search"
          clearable
          labels={{ clear: t`清除搜索` }}
          aria-label={t`搜索事项`}
          placeholder={t`搜索事项或编号`}
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
        <Select
          className="mission-status"
          aria-label={t`筛选事项状态`}
          size="lg"
          align="end"
          value={filter}
          onChange={setFilter}
          options={[
            { value: "", label: t`全部状态` },
            { value: "active", label: t`进行与等待` },
            ...Array.from(new Set([
              ...entries.map((r) => r.label),
              stateName("archived"),
              ...(filter && filter !== "active" ? [filter] : []),
            ]), label => ({ value: label, label })),
          ]}
        />
      </div>
      {visible.map(({ m, title, label, state, summary }) => (
        <Link
          key={m.ID}
          data-mission-row
          href={"/missions/" + m.ID + (back.size ? "?" + back.toString() : "")}
          className="ws-row"
        >
          <div className="ws-row-main">
            <strong title={title}>{title}</strong>
            {summary && summary !== title && <p title={summary}>{summary}</p>}
          </div>
          <div className="ws-row-meta">
            <span className="ws-state" data-status={state}>
              {label}
            </span>
            <time title={waitTime(m.UpdatedAt)}>{clockTime(m.UpdatedAt)}</time>
            <code className="ws-code">{workCode(m.ID)}</code>
          </div>
        </Link>
      ))}
      {older && (
        <div ref={tail} data-mission-more className="flex h-12 items-center justify-center text-[12.5px] text-[var(--ink-2)]">
          {pages.stuck ? (
            <>{t`更早的没读到`}<Button size="sm" variant="secondary" className="ml-2" onClick={turn}>{t`重试`}</Button></>
          ) : rare && !pages.turning ? (
            <>{t`已看过最近 ${pages.rows.length} 件`}<Button size="sm" variant="secondary" className="ml-2" onClick={turn}>{t`继续往前找`}</Button></>
          ) : (
            <Spinner size={14} />
          )}
        </div>
      )}
      {words && !found.data && (isUnread(found) || !visible.length) ? <Reading of={found} /> : !visible.length && !older && (
        <div className="py-12 text-center text-[var(--ink-2)]">{t`没有匹配的事项。`}{" "}
          <button
            className={action + " mx-auto mt-3"}
            onClick={() => {
              setSearch("");
              setFilter("");
            }}
          >{t`清空筛选`}</button>
        </div>
      )}
    </div>
  );
  const id = missionId;
  const initialWait = useWorkStatusOf({ mission: missionId })?.conditions
    ?.filter((w) => w.mission_id === id)
    .at(-1);
  const detail = useQuery({
    queryKey: ["mission", id],
    queryFn: () => api.missionDetail(id!),
    enabled: !!id,
    refetchInterval: (q) =>
      // A continuation publishes mission.updated at each transition. Do not
      // keep downloading the entire execution history between rounds.
      q.state.data?.mailbox?.some((it) =>
        !it.bounded_round && ["in_flight", "pending", "needs_review"].includes(it.status),
      )
        ? 2000
        : false,
  });
  const [goal, setGoal] = useDraftById(id, "");
  const [reason, setReason] = useDraftById(id, "");
  const [checks, setChecks] = useDraftById<string | undefined>(id, undefined);
  const [draft, setDraft] = useDraftById(id, "");
  const [editing, setEditing] = useDraftById(id, false);
  const revs = [...(detail.data?.revisions || [])].reverse();
  const refresh = useRefreshWork();
  const revise = useMutation({
    mutationFn: () =>
      api.reviseMission(
        id!,
        goal.trim(),
        reason.trim() || t`调整目标`,
        checks === undefined ? revs[0]?.Milestones || [] : lines(checks),
        revs[0]?.Constraints || [],
      ),
    onMutate: () => ({ setGoal, setReason, setChecks, setEditing }),
    onSuccess: async (_, __, sent) => {
      sent.setGoal("");
      sent.setReason("");
      sent.setChecks(undefined);
      sent.setEditing(false);
      await refresh();
    },
  });
  return (
    <div className="graphite-page preferences-page missions-page flex min-h-0 min-w-0 flex-1 flex-col">
      <WorkHeader view="detail" />
      <div className="min-h-0 flex-1 overflow-y-auto">
      <div className="workspace">
        <PhoneViews view="detail" />
        {isUnread(list) ? (
          <Unread of={list} />
        ) : list.isLoading ? (
          <p>{t`正在加载…`}</p>
        ) : !list.rows.length && !id ? (
          <div className="mx-auto mt-[10vh] max-w-[445px] rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-8 text-center">
            <Target
              className="mx-auto mb-4 text-[var(--working-fg)]"
              size={34}
            />
            <h2 className="mb-2 text-[19px] font-semibold">{t`把一次讨论变成可跟进的事项`}</h2>
            <p className="mb-5 text-[var(--ink-2)]">{t`写下目标，关联已有对话或发起新对话。每次执行的结果都能回到这里，最后由你验收。`}</p>

            <Link className={action + " mx-auto mt-4 w-fit"} href="/c">{t`从对话中关联`}{" "}<ArrowUpRight size={14} />
            </Link>
          </div>
        ) : !id ? (
          missionList
        ) : (
          <div className="ws-detail">
            <nav className="res-bar" aria-label={t`事项`}><Link href={listUrl}><ChevronLeft size={16} aria-hidden />{t`推进记录`}</Link><code className="ws-code">{workCode(id)}</code></nav>
            {isUnread(detail) ? (
              <div role="alert">{t`事项加载失败，请检查链接或选择其他事项。`}{missionList}
                <Button size="sm" onClick={() => void detail.refetch()}>{t`重试`}</Button>
              </div>
            ) : !detail.data ? (
              <p>{t`正在加载…`}</p>
            ) : (
              <div className={stack}>
                {editing && (
                  <Card>
                    <CardHeader
                      title={t`调整目标`}
                      description={t`保留原目标和约束。保存新版本后需要重新确认验收条件。`}
                    />
                    <CardContent>
                      <div className={stack}>
                        <TextArea
                          aria-label={t`修订后的目标描述`}
                          label={t`新目标`}
                          placeholder={revs[0]?.Goal}
                          value={goal}
                          onChange={(e) => setGoal(e.target.value)}
                        />
                        <TextArea
                          label={t`验收条件（每行一条）`}
                          value={
                            checks ?? revs[0]?.Milestones?.join("\n") ?? ""
                          }
                          onChange={(e) => setChecks(e.target.value)}
                        />
                        <TextField
                          value={reason}
                          onChange={(e) => setReason(e.target.value)}
                          placeholder={t`修订原因`}
                        />
                        <Issue error={revise.error} />
                        <div className="flex justify-end gap-2">
                          <Button
                            variant="secondary"
                            onClick={() => setEditing(false)}
                          >{t`收起`}</Button>
                          <Button
                            disabled={!goal.trim()}
                            loading={revise.isPending}
                            onClick={() => revise.mutate()}
                          >{t`保存新版本`}</Button>
                        </div>
                      </div>
                    </CardContent>
                  </Card>
                )}
                <Made threads={detail.data.threads} open={editing || attention(detail.data)}>
                <Work
                  key={id}
                  data={detail.data}
                  draft={draft}
                  setDraft={setDraft}
                  edit={() => setEditing(!editing)}
                  left={() => navigate(listUrl)}
                />
                <Card>
                  <CardHeader
                    title={t`修订历史 (${revs.length})`}
                    icon={<History size={16} />}
                  />
                  <CardContent>
                    {revs.map((r) => (
                      <div
                        key={r.ID}
                        className="border-b border-[var(--hairline)] py-3 first:pt-0 last:border-0"
                      >
                        <div className={line}>
                          <span className={small}>{t`第 ${r.RevisionNo} 版 · ${new Date(r.CreatedAt).toLocaleDateString(locale)} · ${r.AuthorID.startsWith("owner") ? t`本人` : r.AuthorID}`}
                          </span>
                          <span className={small}>
                            {r.Reason === "initial mission creation"
                              ? t`创建事项`
                              : r.Reason}
                          </span>
                        </div>
                        <p className="mt-1 whitespace-pre-wrap break-words">
                          {r.RevisionNo === 1 &&
                          initialWait?.commit &&
                          r.Goal.includes(initialWait.commit)
                            ? initialWait.title
                            : originalInstruction(r.Goal)}
                        </p>
                        {!!r.Constraints?.length && (
                          <p className={small}>{t`约束　${r.Constraints.join(" · ")}`}
                          </p>
                        )}
                        {!!r.Milestones?.length && (
                          <p className={small}>{t`验收　${r.Milestones.join(" · ")}`}
                          </p>
                        )}
                      </div>
                    ))}
                    <RawState data={detail.data} />
                  </CardContent>
                </Card>
                </Made>
              </div>
            )}
          </div>
        )}
      </div>
      </div>
    </div>
  );
}

/** 有要核对的、没过检查的、停在半路的，或者他列了验收条件的，推进的那一块就摊开。 */
const attention = ({ mailbox, mission, revisions }: MissionDetail) => mission.Status === "active" && (!!revisions?.at(-1)?.Milestones?.length || !!mission.Ledger.last_error || !!mailbox?.some((it) => it.status === "needs_review") || isRepair(mailbox?.at(-1)));

/** 这里的对话做出了东西，就先看东西；目标、等待和验收收在下面。 */
function Made({ threads, open, children }: { threads: MissionDetail["threads"]; open: boolean; children: ReactNode }) {
  const made = useResults().data?.filter((r) => r.products.length > 0 && r.threads.some((x) => threads.some((th) => th.ID === x.id))) ?? [];
  if (!made.length) return <>{children}</>;
  return (
    <>
      {made.length === 1 ? <ResultDetail id={made[0]!.id} /> : <section aria-label={t`做出来的事项`}>{made.map((r) => <ResultRow key={r.id} result={r} />)}</section>}
      <details className="ws-foot" open={open || undefined}><summary>{t`怎么推进的：目标、等待和验收`}</summary><div className={stack + " pt-3"}>{children}</div></details>
    </>
  );
}

function RawState({ data }: { data: MissionDetail }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="min-w-0 pt-3">
      <button className={small} onClick={() => setOpen(!open)}>
        {open ? t`收起原始状态 JSON` : t`查看原始状态 JSON（高级）`}
      </button>
      {open && (
        <div className="mt-2 overflow-hidden [&_pre]:whitespace-pre-wrap [&_code]:break-all">
          <CodeBlock
            code={JSON.stringify(data.mission.Ledger, null, 2)}
            language="json"
          />
        </div>
      )}
    </div>
  );
}

function DeliveryStatus({ data }: { data: MissionDetail }) {
  const { delivery, mission } = data;
  const completed = mission.Status === "completed";
  if (!completed && !delivery?.steps && !data.mailbox?.length) return null;
  const verified = completed && delivery?.verified;
  const ended = completed && delivery?.ended;
  const last = data.mailbox?.at(-1);
  const answered = last?.status === "done" && !!last.reply_message_id;
  return (
    <section
      aria-label={t`交付核验`}
      className="min-w-0 space-y-1.5 rounded-lg border border-[var(--border)] p-3 text-[13px]"
    >
      <div className="flex flex-wrap items-center gap-2">
        <b>{t`完成情况`}</b>
        <Badge tone={verified ? "success" : completed && !ended ? "warning" : "neutral"}>
          {verified
            ? t`检查通过`
            : ended
              ? t`已完成`
              : completed
                ? t`已标记完成，未核实独立交付`
                : answered ? t`有结果，可以看了` : t`还没做完`}
        </Badge>
      </div>
      {!delivery ? (
        <p className={small}>{t`Hub 未返回交付记录。`}</p>
      ) : !delivery.steps ? (
        (completed || answered) && (
          <p className={small}>
            {ended ? ended : completed ? t`没有独立检查记录，是你看过以后点的完成。` : t`它给了结果，没有另外检查过。你看过没问题，就点「验收并完成」。`}
          </p>
        )
      ) : delivery.checklist?.length ? (
        <DeliveryChecklist checks={delivery.checklist} />
      ) : (
        <p className={small}>{t`完成清单 · ${delivery.passed}/${delivery.steps}`}
        </p>
      )}
      {!!delivery?.open_tasks && <p>{t`${delivery.open_tasks} 个子任务未完成`}</p>}
      {!!delivery?.unchecked && <p>{t`${delivery.unchecked} 条验收条件未勾选`}</p>}
      {delivery?.leftover && <p>{delivery.leftover}</p>}
    </section>
  );
}

function Work({
  data,
  draft,
  setDraft,
  edit,
  left,
}: {
  data: MissionDetail;
  draft: string;
  setDraft: (s: string) => void;
  edit: () => void;
  /** 删掉以后回到清单。 */
  left: () => void;
}) {
  const { mission: m, workspace: w, threads } = data;
  const refresh = useRefreshWork();
  const [dialog, setDialog] = useState<"link" | "project" | null>(null);
  const [choice, setChoice] = useState("");
  const [target, setTarget] = useState<string>();
  const [folder, setFolder] = useState("");
  const projects = useQuery({
    queryKey: ["projects"],
    queryFn: api.projects,
    retry: false,
  });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const chats = useQuery({ queryKey: ["threads"], queryFn: api.threads });
  const project = projects.data?.find((p) => p.id === w.project_id);
  const history = [...(data.mailbox || [])].reverse();
  const progress = useWorkStatusOf({ mission: m.ID });
  const { title, label, state, wait } = missionDisplay(m, progress);
  const goal = originalInstruction(
    data.revisions?.at(-1)?.Goal || m.Ledger.objective || "",
  );
  const displayTitle = (t: { ID: string; Title: string }) =>
    wait?.thread_id === t.ID && wait.commit && t.Title.includes(wait.commit)
      ? wait.title
      : t.Title;
  const last = history[0];

  const [section, setSection] = useState(0);
  const [full, setFull] = useState(false);
  const long = (data.latest_result?.length ?? 0) > 1500;
  const repair = isRepair(last);
  // What others asked neither holds up the owner nor waits for his word.
  const his = history.filter((it) => !it.others);
  const uncertain = his.find((it) => it.status === "needs_review");
  const review = useMutation({
    mutationFn: (item: string) => api.reviewMissionRun(m.ID, item),
    onSuccess: async () => {
      await refresh();
    },
  });
  const busy = his.some((i) => ["pending", "in_flight"].includes(i.status));
  const closed = ["completed", "archived"].includes(m.Status);
  const change = useMutation({
    mutationFn: (patch: Parameters<typeof api.changeMission>[2]) =>
      api.changeMission(m.ID, m.CurrentRevisionNo, patch),
    onSuccess: async () => {
      setDialog(null);
      await refresh();
    },
    onError: () => {
      void refresh();
    },
  });
  const link = useMutation({
    mutationFn: () => api.linkMission(m.ID, choice),
    onSuccess: async (r) => {
      setTarget(r.thread_id);
      setDialog(null);
      await refresh();
    },
  });
  const selected = target ?? threads[0]?.ID ?? "";
  const directory = project?.folders.find((f) => JSON.stringify(f) === folder);
  const node = nodes.data?.find((n) => n.ID === directory?.node_id);
  // A transport failure can occur after the server already enqueued the
  // instruction. Retry the same intent with its original idempotency key.
  const intent = useRef<{ key: string; id: string } | null>(null);
  const instruct = useMutation({
    mutationFn: () => {
      const payload = {
        instruction: draft.trim(),
        thread_id: selected || undefined,
        tier: selected ? undefined : "default",
        node: !selected ? node?.Name : undefined,
        cwd: !selected ? directory?.path : undefined,
        resume: m.Status === "paused",
      };
      const key = JSON.stringify(payload);
      if (intent.current?.key !== key)
        intent.current = {
          key,
          id: Array.from(crypto.getRandomValues(new Uint32Array(4))).join("-"),
        };
      return api.instructMission(m.ID, {
        ...payload,
        request_id: intent.current.id,
      });
    },
    onError: () => {
      void refresh();
    },
    onSuccess: async (res) => {
      intent.current = null;
      if (!res.item.error) setDraft("");
      if (res.send_result) setTarget(res.send_result.thread_id);
      await refresh();
    },
  });
  const available =
    chats.data?.filter(
      (t) => !t.MissionID && ["released", "idle"].includes(t.SlotState),
    ) || [];
  const current = threads.find((t) => t.ID === selected);
  const disabled = !!uncertain || busy || instruct.isPending;
  return (
    <>
      <div className={line}>
        <div className="flex min-w-0 items-center gap-2">
          {project ? (
            <Link className={action} href={"/projects/" + project.id}>
              <FolderKanban size={15} />
              {project.name}
            </Link>
          ) : (
            <span className={small}>{t`独立事项`}</span>
          )}
          <span className={small}>{t`/　第 ${m.CurrentRevisionNo} 版`}</span>
          <span className="ws-state" data-status={uncertain ? "needs_review" : state}>
            {uncertain ? t`待核对` : label}
          </span>
        </div>
        <span className="flex items-center gap-1">
          {m.Status !== "archived" && progress?.can_answer && <DeleteMission id={m.ID} title={title} onDone={left} />}
          {!closed && (
            <Button variant="secondary" size="sm" onClick={edit}>{t`调整目标`}</Button>
          )}
        </span>
      </div>
      <div className="mb-2">
        <h2 className="mb-2 break-words text-[21px] font-semibold tracking-tight">
          {title}
        </h2>
        {goal &&
          goal !== title &&
          !(
            wait &&
            ((wait.commit && goal.includes(wait.commit)) ||
              (wait.state === "waiting" && goal === wait.action))
          ) && (
            <p className="whitespace-pre-wrap break-words text-[14px] leading-relaxed text-[var(--ink-2)]">
              {goal}
            </p>
          )}
        {wait &&
          (wait.state === "waiting" ? (
            <WaitContext wait={wait} />
          ) : (
            <details className="mt-3 text-[13px] text-[var(--ink-2)]">
              <summary className="cursor-pointer">{t`前置条件记录`}</summary>
              <WaitContext wait={wait} />
            </details>
          ))}
        {m.Ledger.active_task && <p>{t`当前任务　${m.Ledger.active_task}`}</p>}
        {m.Ledger.next_action && <p>{t`下一步　${m.Ledger.next_action}`}</p>}
        {m.Ledger.blockers?.map((b, i) => (
          <p key={i} className="text-[var(--danger-fg)]">
            {b}
          </p>
        ))}
        {m.Ledger.last_error && <p role="alert">{m.Ledger.last_error}</p>}
        {m.Ledger.milestones_done?.map((x) => (
          <p key={x}>{t`已完成　${x}`}</p>
        ))}
        {m.Ledger.key_files?.map((x) => (
          <code className="block break-all" key={x}>
            {x}
          </code>
        ))}
      </div>
      {repair && !closed && (
        <div className="rounded-xl bg-[var(--attention-soft)] px-4 py-3 text-[14px] leading-relaxed">
          {instructionSummary(last)}
          {!busy && !uncertain && (
            <button
              className={action + " mt-2"}
              onClick={() => {
                setSection(0);
                setDraft(
                  draft ||
                    t`请在当前事项的原工作区复验上一次未通过的检查，回报结果和证据。不要提交或部署。`,
                );
                requestAnimationFrame(() =>
                  document
                    .querySelector<HTMLTextAreaElement>(
                      `[aria-label="${t`下一步指令`}"]`,
                    )
                    ?.focus(),
                );
              }}
            >
              {draft ? t`查看当前指令` : t`填写复验指令`}
            </button>
          )}
        </div>
      )}
      {data.continuation && <Continuation key={data.continuation.id} data={data} />}
      <DeliveryStatus data={data} />
      {!closed && (
        <MissionWait
          id={m.ID}
          thread={threads[0]?.ID}
          busy={busy || !!uncertain}
        />
      )}
      <nav className="ws-subnav" aria-label={t`事项内容`}>
        {[t`概览`, t`执行记录`, t`相关对话`].map((label, i) => (
          <button
            key={label}
            aria-pressed={section === i}
            onClick={() => setSection(i)}
          >
            {label}
          </button>
        ))}
      </nav>
      <div className="grid min-w-0 items-start gap-4">
        {section === 0 && (
          <div className={stack}>
            <Card>
              <CardHeader
                title={closed ? t`事项已结束` : t`推进事项`}
                description={
                  closed
                    ? t`历史对话与执行记录会保留。`
                    : t`选择对话，写下这次要做的事。执行后在这里查看结果。`
                }
              />
              <CardContent>
                <div className={stack}>
                  {uncertain && (
                    <div
                      role="alert"
                      className="space-y-2 rounded-lg bg-[var(--attention-soft)] p-3"
                    >
                      <b>{t`执行结果待核对`}</b>
                      <p className="break-words">{uncertain.instruction}</p>
                      <p>{t`连接中断或由备份恢复，请先检查原对话及实际产出。核对后不重发此指令，后续排队任务可继续执行。`}</p>
                      <div className={line}>
                        {uncertain.thread_id && (
                          <Link
                            href={"/c/" + uncertain.thread_id}
                            className={action}
                          >{t`检查原对话 ↗`}</Link>
                        )}
                        <Button
                          variant="secondary"
                          size="sm"
                          loading={review.isPending}
                          onClick={() => review.mutate(uncertain.id)}
                        >{t`已核对，不重发`}</Button>
                      </div>
                      <Issue error={review.error} />
                    </div>
                  )}
                  {last && (
                    <div className="rounded-lg bg-[var(--sunken)] p-3">
                      <div className={line}>
                        <b>{t`最近执行 · ${last.reply_message_id && last.status === "done"
                            ? t`有结果`
                            : stateName(last.status)}`}
                        </b>
                        {last.thread_id && (
                          <Link
                            className={action}
                            href={"/c/" + last.thread_id}
                          >{t`查看原对话 ↗`}</Link>
                        )}
                      </div>
                      <small className={small}>
                        {new Date(last.enqueued_at).toLocaleString(locale)}
                      </small>
                      {!repair &&
                        last.author_id !== "condition" &&
                        !isWakePrompt(last.instruction) && (
                          <p className={small + " my-1 break-words"}>
                            {last.instruction}
                          </p>
                        )}
                      {last.error ? (
                        <p className="whitespace-pre-wrap break-words">
                          {last.error}
                        </p>
                      ) : data.latest_result ? (
                        <div
                          data-execution-result
                          className="mt-2 min-w-0 [overflow-wrap:anywhere]"
                          style={{ maxHeight: full || !long ? "none" : "26rem" }}
                        >
                          <MissionReply item={last} text={data.latest_result} />
                        </div>
                      ) : last.reply_message_id &&
                        last.thread_id &&
                        progress?.can_answer === false ? (
                        <div data-reply-source className={small + " mt-2"}><Trans>
                          本人可在此预览。旁观时请到原对话查看这条回复。
                          <Link
                            className={action + " mt-1"}
                            href={
                              "/c/" +
                              last.thread_id +
                              "?reply=" +
                              encodeURIComponent(last.reply_message_id)
                            }
                          >
                            定位回复 ↗
                          </Link>
                        </Trans></div>
                      ) : busy ? (
                        <p>{t`等待执行结果，可进入对话查看进度和审批。`}</p>
                      ) : null}
                      {long && (
                          <button
                            className={action + " mt-2"}
                            onClick={() => setFull(!full)}
                          >
                            {full ? t`收起结果` : t`展开完整结果`}
                          </button>
                        )}
                      <details className="mt-2">
                        <summary className={small + " cursor-pointer"}>{t`执行详情`}</summary>
                        <div className={small + " break-all"}><Trans>
                          执行编号 {last.id}
                          <br />
                          {originalInstruction(last.instruction)}
                        </Trans></div>
                      </details>
                    </div>
                  )}
                  {m.Status === "archived" && (
                    <Button
                      variant="secondary"
                      onClick={() => change.mutate({ action: "restore" })}
                      loading={change.isPending}
                    >{t`恢复事项`}</Button>
                  )}
                  {m.Status === "completed" && (
                    <Button
                      variant="secondary"
                      onClick={() => change.mutate({ action: "reopen" })}
                      loading={change.isPending}
                    >{t`重新打开事项`}</Button>
                  )}
                  {!closed && (
                    <>
                      <select
                        className={field}
                        aria-label={t`执行对话`}
                        value={selected}
                        onChange={(e) => setTarget(e.target.value)}
                        disabled={disabled}
                      >
                        <option value="">{t`新对话 · 默认档位`}</option>
                        {threads.map((t) => (
                          <option key={t.ID} value={t.ID}>
                            {displayTitle(t)}
                          </option>
                        ))}
                      </select>
                      {!selected && !!project?.folders.length && (
                        <select
                          className={field}
                          aria-label={t`执行目录`}
                          value={folder}
                          onChange={(e) => setFolder(e.target.value)}
                        >
                          <option value="">{t`自动选择设备 · 项目的目录`}</option>
                          {project.folders.map((f) => (
                            <option
                              key={JSON.stringify(f)}
                              value={JSON.stringify(f)}
                            >
                              {project.repositories?.find(
                                (r) => r.id === f.repository_id,
                              )?.alias &&
                                project.repositories.find(
                                  (r) => r.id === f.repository_id,
                                )?.alias + " · "}
                              {nodes.data?.find((n) => n.ID === f.node_id)
                                ?.Name || t`设备不可用`}{" "}
                              · {f.path}
                            </option>
                          ))}
                        </select>
                      )}
                      <TextArea
                        aria-label={t`下一步指令`}
                        minRows={3}
                        maxRows={7}
                        placeholder={t`例如，复测上次失败的一步，给出结果和证据。`}
                        value={draft}
                        disabled={instruct.isPending}
                        onChange={(e) => setDraft(e.target.value)}
                      />
                      <div className={line}>
                        <span className={small}>
                          {m.Status === "paused"
                            ? t`已暂停，继续时将恢复派发`
                            : selected
                              ? t`在原对话中执行`
                              : t`执行时创建并关联对话`}
                        </span>
                        <Button
                          icon={<Play size={14} />}
                          loading={instruct.isPending}
                          disabled={
                            !draft.trim() ||
                            disabled ||
                            (selected
                              ? !current ||
                                !["released", "idle"].includes(
                                  current.SlotState,
                                )
                              : !!folder &&
                                (!directory || node?.Status !== "online"))
                          }
                          onClick={() => instruct.mutate()}
                        >
                          {m.Status === "paused"
                            ? t`恢复并执行`
                            : busy
                              ? t`正在推进`
                              : t`开始执行`}
                        </Button>
                      </div>
                      <Issue error={instruct.error} />
                    </>
                  )}
                </div>
              </CardContent>
            </Card>
            <MissionReview missionID={m.ID} disabled={disabled || change.isPending} />
          </div>
        )}
        {section === 1 && (
          <div>
            {history.length > 0 ? (
              <Card>
                <CardHeader title={t`执行记录`} />
                <CardContent>
                  {history.map((it) => (
                    <div
                      className="border-t border-[var(--hairline)] py-2"
                      key={it.id}
                    >
                      <div className={line}>
                        <small>
                          {it.reply_message_id && it.status === "done"
                            ? t`有结果`
                            : stateName(it.status)}{" "}
                          · {new Date(it.enqueued_at).toLocaleString(locale)}
                        </small>
                        {it.thread_id && (
                          <Link
                            className={action}
                            href={
                              "/c/" +
                              it.thread_id +
                              (it.reply_message_id
                                ? "?reply=" +
                                  encodeURIComponent(it.reply_message_id)
                                : "")
                            }
                          >
                            {it.reply_message_id ? t`定位回复` : t`回到对话`}
                          </Link>
                        )}
                      </div>
                      <p className="break-words">
                        {instructionSummary(it)}
                      </p>
                      {it.result && (
                        <div
                          data-execution-result
                          className="mt-1 min-w-0 [overflow-wrap:anywhere]"
                        >
                          <MissionReply item={it} text={it.result} />
                        </div>
                      )}
                      {it.error && <small>{it.error}</small>}
                      <details className="mt-1">
                        <summary className={small + " cursor-pointer"}>{t`执行详情`}</summary>
                        <small className="break-all">{t`执行编号 ${it.id}${it.node_id
                            ? " · " +
                              (nodes.data?.find((n) => n.ID === it.node_id)
                                ?.Name || t`原设备`)
                            : ""}`}
                        </small>
                      </details>
                    </div>
                  ))}
                </CardContent>
              </Card>
            ) : (
              <p className={small}>{t`尚无执行记录。`}</p>
            )}
          </div>
        )}
        {section === 2 && (
          <div className={stack}>
            <Card>
              <CardHeader
                title={t`关联对话 · ${threads.length}`}
                icon={<MessagesSquare size={16} />}
                action={
                  !closed && (
                    <button
                      className={action}
                      onClick={() => {
                        setChoice("");
                        link.reset();
                        setDialog("link");
                      }}
                    >{t`＋ 关联对话`}</button>
                  )
                }
              />
              <CardContent>
                {threads.map((t) => (
                  <Link key={t.ID} className={row} href={"/c/" + t.ID}>
                    <div className="min-w-0">
                      <p className="line-clamp-2 break-words">
                        {displayTitle(t)}
                      </p>
                      <span className={small}>
                        {stateName(t.Status)} ·{" "}
                        {new Date(t.UpdatedAt).toLocaleDateString(locale)}
                      </span>
                    </div>
                    <ArrowUpRight size={15} className="shrink-0" />
                  </Link>
                ))}
                {!threads.length && (
                  <p className={small}>{t`还没有关联对话。可关联本人已有讨论，也可在推进时新建。`}</p>
                )}
              </CardContent>
            </Card>
            <Card>
              <CardHeader
                title={t`所属项目`}
                action={
                  <button
                    className={action}
                    onClick={() => {
                      setChoice(w.project_id);
                      setDialog("project");
                    }}
                  >
                    {project ? t`更改项目` : t`关联项目`}
                  </button>
                }
              />
              <CardContent>
                {project ? (
                  <Link className={row} href={"/projects/" + project.id}>
                    {project.name}
                    <ArrowUpRight size={15} />
                  </Link>
                ) : (
                  <Link href="/projects" className={action}>{t`管理项目与目录 ↗`}</Link>
                )}
              </CardContent>
            </Card>
            {!!data.tasks?.length && (
              <Card>
                <CardHeader title={t`任务`} />
                <CardContent>
                  <Subtasks data={data} />
                </CardContent>
              </Card>
            )}
          </div>
        )}
      </div>
      {!dialog && <Issue error={change.error} />}
      <Dialog
        open={!!dialog}
        onOpenChange={(v) => {
          if (!v) setDialog(null);
        }}
        title={dialog === "link" ? t`关联已有对话` : t`选择所属项目`}
        description={t`只调整归属，不会启动任务或发送消息。`}
      >
        <div className={stack}>
          {dialog === "link" ? (
            <>
              <select
                aria-label={t`可关联对话`}
                className={field}
                value={choice}
                onChange={(e) => setChoice(e.target.value)}
              >
                <option value="">
                  {available.length ? t`选择空闲对话` : t`暂无空闲且未关联的对话`}
                </option>
                {available.map((t) => (
                  <option key={t.ID} value={t.ID}>
                    {t.Title}
                  </option>
                ))}
              </select>
              <Issue error={link.error || chats.error} />
              <Button
                disabled={!choice}
                loading={link.isPending}
                onClick={() => link.mutate()}
              >{t`确认关联`}</Button>
            </>
          ) : (
            <>
              <select
                aria-label={t`所属项目`}
                className={field}
                value={choice}
                onChange={(e) => setChoice(e.target.value)}
              >
                <option value="">{t`独立事项`}</option>
                {projects.data?.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))}
              </select>
              <Link href="/projects" className={action}>{t`管理项目 ↗`}</Link>
              <Issue error={change.error || projects.error} />
              <Button
                disabled={choice === w.project_id}
                loading={change.isPending}
                onClick={() => {
                  setFolder("");
                  change.mutate({ project_id: choice });
                }}
              >{t`保存归属`}</Button>
            </>
          )}
        </div>
      </Dialog>
    </>
  );
}
