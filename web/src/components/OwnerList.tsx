import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronRight, MoveUpRight, Stamp } from "lucide-react";
import { useState, type ReactNode } from "react";
import { Link } from "wouter";
import { api, type ApprovalInfo, type ProgressItem, type ProgressSnapshot, type WaitInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { Select } from "@/components/affect/select-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { ApprovalContent, ApprovalFlags, approvalDeadline } from "@/components/approvals/ApprovalContent";
import { DeliveryChecklist } from "@/components/DeliveryChecklist";
import { Issue, small, stack, useRefreshWork } from "@/components/MissionActions";
import { OwnerNotice } from "@/components/OwnerNotice";
import { isUnread, Unread } from "@/components/Unread";
import { WaitContext } from "@/components/WaitContext";
import { elapsed, waitTime, workCode } from "@/lib/workStatus";

export const linkClass =
  "inline-flex items-center gap-1 text-[12px] font-medium text-[var(--working-fg)] no-underline hover:underline";
// 一按就生效的两个按钮：隔开，手机上各占一半，免得按错。
const choices = "flex shrink-0 items-center gap-[16px] max-sm:w-full";
const choice = "max-sm:h-[40px] max-sm:flex-1";
// 进度页的卡片外观由 workspace.css 定，这里只管首页。
const row = "flex min-w-0 flex-wrap items-center gap-x-4 gap-y-2.5 py-3 [overflow-wrap:anywhere] first:pt-0 last:pb-0";
/** 排队的和设备不在的没有在做，不写做了多久。 */
const held = (item: ProgressItem) => ["queued", "offline"].includes(item.phase);

/** 正在做的做了多久、到哪一步。 */
export const pace = (item: ProgressItem, now: number) =>
  held(item) ? "" : [elapsed(item.since, now), item.step].filter(Boolean).join(" · ");

const waited = (item: ProgressItem, now: number) =>
  now - Date.parse(item.since) < 60_000 ? t`刚刚` : t`等了 ${elapsed(item.since, now)}`;

/** 等你的每一件都要能看出要你做什么，失败和等确认的先说清是哪种。 */
export const ownerPhase = (item: ProgressItem) =>
  item.phase === "failed" ? t`没做完` : item.phase === "confirm" ? t`等你确认` : undefined;

/** 首页和进度页共用。说了什么由 onSaid 交给页面显示：最后一条处理完，这一栏可能就收起来了。 */
export function OwnerList({
  items,
  data,
  now,
  onSaid,
}: {
  items: ProgressItem[];
  data: ProgressSnapshot;
  now: number;
  onSaid: (text: string) => void;
}) {
  const qc = useQueryClient();
  const refresh = useRefreshWork();
  const asked = items.some((item) => item.approval_id);
  const approvals = useQuery({
    queryKey: ["approvals", "pending"],
    queryFn: () => api.approvals("pending"),
    enabled: asked,
    refetchInterval: 10_000,
  });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, enabled: asked }).data;
  const resolve = useMutation({
    mutationFn: ({ id, approved }: { id: string; approved: boolean; title: string }) => api.resolveApproval(id, approved),
    onSuccess: ({ saved }, { approved, title }) => onSaid(saved || (approved ? t`已批准「${title}」` : t`已拒绝「${title}」`)),
    onError: (e) => onSaid(e.message),
    // 被拒绝说明这份清单已经旧了，一样要重读。
    onSettled: () => {
      for (const key of ["approvals", "status"]) void qc.invalidateQueries({ queryKey: [key] });
      void refresh();
    },
  });
  return items.map((item) =>
    item.approval_id ? (
      <ApprovalRow
        key={item.approval_id}
        item={item}
        now={now}
        info={approvals.data?.find((a) => a.ID === item.approval_id)}
        unread={isUnread(approvals) && <Unread of={approvals} />}
        nodeName={(id) => nodes?.find((n) => n.ID === id)?.Name ?? id}
        busy={resolve.isPending}
        onAnswer={(approved) => resolve.mutate({ id: item.approval_id!, approved, title: item.title })}
      />
    ) : (
      <ProgressCard
        key={item.mission_id ?? item.thread_id}
        item={item}
        now={now}
        condition={data.conditions?.find((w) => w.id === item.wait_id)}
        lane="owner"
        canAnswer={data.can_answer}
        onSaid={onSaid}
      />
    ),
  );
}

function ApprovalRow({
  item,
  info,
  unread,
  now,
  nodeName,
  busy,
  onAnswer,
}: {
  item: ProgressItem;
  info?: ApprovalInfo;
  unread: ReactNode;
  now: number;
  nodeName: (id: string) => string;
  busy: boolean;
  onAnswer: (approved: boolean) => void;
}) {
  const title = info?.Shown.title ?? item.detail;
  const button = (approved: boolean) => (
    // 看不到要批准什么的时候不让按。
    <Button variant={approved ? "primary" : "secondary"} size="lg" className={choice} disabled={busy || !info} onClick={() => onAnswer(approved)}>
      {approved ? t`批准` : t`拒绝`}
    </Button>
  );
  return (
    <article data-progress-card data-approval-row className={row}>
      <div className="flex min-w-0 flex-[1_1_335px] flex-col gap-1.5">
        <div className="flex flex-wrap items-center gap-2">
          <Badge size="sm" tone="warning" icon={<Stamp strokeWidth={1.75} />}>
            {info?.Shown.kind ?? t`审批`}
          </Badge>
          {info && <ApprovalFlags shown={info.Shown} />}
          {item.thread_id ? (
            <Link href={`/c/${item.thread_id}`} className="min-w-0 text-[13px] font-medium text-[var(--ink)] no-underline [overflow-wrap:anywhere] hover:underline">
              {title}
            </Link>
          ) : (
            <span className="min-w-0 text-[13px] font-medium text-[var(--ink)] [overflow-wrap:anywhere]">{title}</span>
          )}
          {info?.NodeID && <Badge size="sm">{nodeName(info.NodeID)}</Badge>}
        </div>
        {info ? <ApprovalContent shown={info.Shown} fold={76} /> : unread}
        <div className="flex flex-wrap gap-x-3 text-[11.5px] text-[var(--ink-3)]">
          <span data-waited title={waitTime(item.since)}>{waited(item, now)}</span>
          {info && <span data-approval-deadline>{approvalDeadline(info)}</span>}
          {item.notice && <OwnerNotice notice={item.notice} />}
        </div>
        <Holds item={item} />
        {item.thread_id && (
          <div className="truncate text-[11.5px] text-[var(--ink-3)]" title={item.title}>
            {t`所属对话：${item.title}`}
          </div>
        )}
      </div>
      <div className={choices}>
        {button(false)}
        {button(true)}
      </div>
    </article>
  );
}

type Ask = "extend" | "instruction" | "cancel-wait";

export function ProgressCard({
  item,
  condition,
  lane,
  canAnswer,
  now,
  onSaid,
}: {
  item: ProgressItem;
  condition?: WaitInfo;
  lane: "doing" | "owner" | "waiting" | "done";
  canAnswer: boolean;
  now: number;
  onSaid: (text: string) => void;
}) {
  const [mode, setMode] = useState<Ask | null>(null);
  const [count, setCount] = useState("2");
  const [unit, setUnit] = useState("3600");
  const [instruction, setInstruction] = useState("");
  const refresh = useRefreshWork();
  const failed = item.phase === "failed";
  const confirm = item.phase === "confirm";
  const mutate = useMutation({
    mutationFn: () =>
      api.controlMission(item.mission_id!, mode === "cancel-wait" ? "cancel-wait" : "answer", {
        generation: item.generation,
        ...(mode === "extend"
          ? { wait_seconds: Number(count) * Number(unit) }
          : mode === "instruction"
            ? { instruction }
            : {}),
      }),
    onSuccess: (res) => {
      setMode(null);
      onSaid(res.receipt);
    },
    onSettled: () => refresh(),
  });
  const criteria = item.criteria ?? [];
  const close = useMutation({
    mutationFn: async () => {
      if (failed) await api.seen(item.message_id!);
      else await api.changeMission(item.mission_id!, item.revision!, { action: "complete", checked: criteria.map((_, i) => i) });
    },
    onSuccess: () => onSaid(failed ? t`「${item.title}」不再列在这里` : t`已确认做完「${item.title}」`),
    onError: (e) => onSaid(e.message),
    onSettled: () => refresh(),
  });
  const allow = canAnswer && item.mission_id && item.generation;
  const activeWait = condition?.state === "waiting" && item.phase === "waiting" ? condition : null;
  const going = lane === "doing" ? pace(item, now) : "";
  const phase = lane === "owner" && ownerPhase(item);
  const titles: Record<Ask, string> = {
    extend: t`再等多久`,
    instruction: confirm ? t`说下一步` : t`直接干预`,
    "cancel-wait": t`取消等待`,
  };
  return (
    <article data-progress-card className={row}>
      <div className="min-w-0 flex-[1_1_335px]">
        <div className={"mb-1 flex flex-wrap items-center gap-1.5 " + small}>
          {phase && <Badge size="sm" tone={failed ? "danger" : "warning"}>{phase}</Badge>}
          <span>{item.unassigned || !item.mission_id ? t`对话` : workCode(item.mission_id)}</span>
          {lane === "owner" ? (
            <span data-waited className="max-sm:ml-auto" title={waitTime(item.since)}>{waited(item, now)}</span>
          ) : (
            <time dateTime={item.since} className="ml-auto">
              {waitTime(item.since)}
            </time>
          )}
        </div>
        <h3 className="text-[14px] font-semibold leading-snug [overflow-wrap:anywhere]">{item.title}</h3>
        {going && <p data-pace className="text-[12.5px] tabular-nums text-[var(--working-fg)]">{t`正在做 · ${going}`}</p>}
        {activeWait ? (
          <>
            {lane === "owner" && <b>{t`没有新进展 · 请决定再等多久或直接干预`}</b>}
            <WaitContext wait={activeWait} compact />
          </>
        ) : (
          // “正在执行”已经由上面那一行说得更清楚。
          !(going && item.phase === "running") && (
            <p className="leading-relaxed text-[var(--ink-2)] [overflow-wrap:anywhere]">{item.detail}</p>
          )
        )}
        <Holds item={item} />
        {item.notice && (
          <p className={small}>
            <OwnerNotice notice={item.notice} />
          </p>
        )}
        <DeliveryChecklist checks={item.evidence} />
        {confirm && criteria.length > 0 && (
          <div className="mt-1.5 text-[12.5px] text-[var(--ink-2)]">
            {t`你写的完成标准`}
            <ul className="m-0 list-disc pl-5">{criteria.map((text, i) => <li key={i}>{text}</li>)}</ul>
          </div>
        )}
      </div>
      {lane === "waiting" && (
        <p className={small}>
          {activeWait?.kind === "time"
            ? t`到点自动继续`
            : item.next_check && Date.parse(item.next_check) > now
              ? t`下次检查 ${waitTime(item.next_check)}`
              : t`等待下一次检查`}
          {item.ask_at ? t` · ${waitTime(item.ask_at)} 仍无进展就问你` : ""}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2.5 max-sm:w-full">
        {lane === "owner" && canAnswer && (allow || item.message_id) && (
          <div className={choices + " flex-wrap"}>
            {failed && item.message_id && (
              <Button size="lg" variant="secondary" className={choice} loading={close.isPending} onClick={() => close.mutate()}>{t`知道了`}</Button>
            )}
            {allow && !confirm && item.ask_at && (
              <Button size="lg" variant="secondary" className={choice} onClick={() => setMode("extend")}>{titles.extend}</Button>
            )}
            {allow && (
              <Button size="lg" variant={confirm ? "secondary" : "primary"} className={choice} onClick={() => setMode("instruction")}>{titles.instruction}</Button>
            )}
            {confirm && item.revision && (
              <Button size="lg" className={choice} loading={close.isPending} onClick={() => close.mutate()}>{t`确认做完`}</Button>
            )}
          </div>
        )}
        {lane === "waiting" && allow && (
          <button className={linkClass + " self-start"} onClick={() => setMode("cancel-wait")}>{titles["cancel-wait"]}</button>
        )}
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {item.mission_id && (
            <Link className={linkClass} href={"/missions/" + item.mission_id}>{t`事项详情`}<ChevronRight size={13} />
            </Link>
          )}
          {item.thread_id && (
            <Link className={linkClass} href={"/c/" + item.thread_id}>{t`打开对话`}<MoveUpRight size={12} />
            </Link>
          )}
        </div>
      </div>
      <Dialog
        open={mode !== null}
        onOpenChange={(v) => {
          if (!v) setMode(null);
        }}
        title={mode ? titles[mode] : ""}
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
              onClick={() => mutate.mutate()}
            >
              {mode === "extend" ? t`确认延长` : mode === "instruction" ? t`交给原事项` : t`确认取消等待`}
            </Button>
          </div>
        }
      >
        <div className={stack}>
          {mode === "extend" ? (
            <>
              <div className="grid grid-cols-2 gap-3">
                <TextField label={t`时长`} type="number" min="1" value={count} onChange={(e) => setCount(e.target.value)} />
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
              {activeWait && <p className={small}>{t`将原样交给这个事项，替代未触发的等待。`}</p>}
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

function Holds({ item }: { item: ProgressItem }) {
  if (!item.holds?.length) return null;
  const names = item.holds.map((name) => `「${name}」`).join("");
  return <p data-holds className={small}>{t`后面的${names}在等它`}</p>;
}

