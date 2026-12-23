import { t } from "@lingui/core/macro";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Check, ChevronRight, MoveUpRight, Stamp } from "lucide-react";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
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
import { useStill, type OwnerRow, type OwnerRows } from "@/lib/useOwnerRows";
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

/** 首页、进度页和对话页共用。没办成的写在上面，办好的由页面放在下面，见 OwnerReceipt。 */
export function OwnerList({ owner, data, now, className }: { owner: OwnerRows; data: ProgressSnapshot; now: number; className?: string }) {
  const { rows, box, note } = owner;
  const { moving, guard } = useStill(box);
  const asked = rows.some(({ item }) => item.approval_id);
  const approvals = useQuery({
    queryKey: ["approvals", "pending"],
    queryFn: () => api.approvals("pending"),
    enabled: asked,
    refetchInterval: 10_000,
  });
  // 批完就从清单里没了，那一行还要留一会儿。
  const seen = useRef(new Map<string, ApprovalInfo>());
  for (const a of approvals.data ?? []) seen.current.set(a.ID, a);
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, enabled: asked }).data;

  // 焦点所在的那一行收走了，就近放到下一行，不掉回页面开头。
  const focused = useRef(-1);
  useLayoutEffect(() => {
    if (focused.current < 0 || document.activeElement !== document.body) return;
    const left = box.current?.querySelectorAll<HTMLElement>("[data-row]") ?? [];
    (left[Math.min(focused.current, left.length - 1)] ?? note.current)?.focus({ preventScroll: true });
  });

  return (
    <>
      {owner.problem && <div role="alert" className="alex-fade-in pb-2 text-[13px] text-[var(--danger-fg)]">{owner.problem}</div>}
      <div
        ref={box}
        className={className}
        onClickCapture={guard}
        onPointerMove={owner.touch}
        onPointerLeave={(e) => e.pointerType === "mouse" && owner.leave()}
        onKeyDown={owner.touch}
        onFocus={(e) => { focused.current = rows.findIndex((r) => r.key === e.target.closest<HTMLElement>("[data-row]")?.dataset.row); }}
        onBlur={(e) => { if (e.target.isConnected) focused.current = -1; }}
      >
        {rows.map((r) => {
          const { item } = r;
          const shared = { item, now, own: { row: r, still: !moving.has(r.key), run: owner.run } };
          return item.approval_id ? (
            <ApprovalRow
              key={r.key}
              {...shared}
              info={seen.current.get(item.approval_id)}
              unread={isUnread(approvals) && <Unread of={approvals} />}
              nodeName={(id) => nodes?.find((n) => n.ID === id)?.Name ?? id}
            />
          ) : (
            <ProgressCard
              key={r.key}
              {...shared}
              condition={data.conditions?.find((w) => w.id === item.wait_id)}
              lane="owner"
              canAnswer={data.can_answer}
            />
          );
        })}
      </div>
    </>
  );
}

/** 刚办好的是哪一件。放在清单下面，出来时不把清单往下推。 */
export function OwnerReceipt({ owner, className = "pt-2" }: { owner: OwnerRows; className?: string }) {
  return owner.receipt && (
    <div ref={owner.note} tabIndex={-1} role="status" className={"alex-fade-in text-[13px] text-[var(--ink)] outline-none " + className}>{owner.receipt}</div>
  );
}

type RowProps = { row: OwnerRow; still: boolean; run: OwnerRows["run"] };

/** 一行的按钮。办好以后按钮还占着地方，只写结果，上下的行都不动。 */
function Choices({ said, children }: { said?: string; children: ReactNode }) {
  const result = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    if (said && result.current?.parentElement?.contains(document.activeElement)) result.current.focus({ preventScroll: true });
  }, [said]);
  return (
    <div data-choices className="relative max-sm:w-full">
      <div className={choices + " flex-wrap" + (said ? " invisible" : "")}>{children}</div>
      {said && (
        <span ref={result} tabIndex={-1} className="alex-fade-in absolute inset-0 flex items-center justify-end gap-1.5 whitespace-nowrap text-[13px] font-medium text-[var(--ink-2)] outline-none max-sm:justify-center">
          <Check size={14} className="text-[var(--ink-3)]" />{said}
        </span>
      )}
    </div>
  );
}

/** 刚动过的那一会儿和正在办的时候都不收点击，焦点留在按钮上。 */
const act = ({ row, still }: RowProps, said?: string) => ({
  size: "lg" as const,
  className: choice + " aria-disabled:opacity-40 aria-disabled:cursor-default",
  loading: !!said && row.doing === said,
  "aria-disabled": !still || !!row.doing || undefined,
});

function ApprovalRow({
  item,
  info,
  unread,
  now,
  nodeName,
  own,
}: {
  own: RowProps;
  item: ProgressItem;
  info?: ApprovalInfo;
  unread: ReactNode;
  now: number;
  nodeName: (id: string) => string;
}) {
  const [whole, setWhole] = useState(false);
  const title = info?.Shown.title ?? item.detail;
  const button = (approved: boolean) => {
    const said = approved ? t`已批准` : t`已拒绝`;
    const receipt = approved ? t`已批准「${item.title}」` : t`已拒绝「${item.title}」`;
    return (
      <Button
        {...act(own, said)}
        variant={approved ? "primary" : "secondary"}
        // 没看全要批准什么，不让按。
        disabled={!info || (approved && !whole)}
        onClick={() => own.run(own.row, said, () => api.resolveApproval(item.approval_id!, approved).then(({ saved }) => saved || receipt))}
      >
        {approved ? t`批准` : t`拒绝`}
      </Button>
    );
  };
  return (
    <article data-progress-card data-approval-row data-row={own.row.key} tabIndex={-1} className={row}>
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
        {info ? <ApprovalContent shown={info.Shown} fold={76} onWhole={() => setWhole(true)} /> : unread}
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
      <Choices said={own.row.said}>
        {button(false)}
        {button(true)}
      </Choices>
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
  own,
}: {
  item: ProgressItem;
  condition?: WaitInfo;
  lane: "doing" | "owner" | "waiting" | "done";
  canAnswer: boolean;
  now: number;
  onSaid?: (text: string) => void;
  /** 只有“等你”里的才有。 */
  own?: RowProps;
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
      own?.run(own.row, mode === "extend" ? t`已延长等待` : t`已交给原事项`, async () => res.receipt);
      onSaid?.(res.receipt);
    },
    onSettled: () => refresh(),
  });
  const criteria = item.criteria ?? [];
  const seen = () => api.seen(item.message_id!).then(() => t`「${item.title}」不再列在这里`);
  const complete = () =>
    api.changeMission(item.mission_id!, item.revision!, { action: "complete", checked: criteria.map((_, i) => i) }).then(() => t`已确认做完「${item.title}」`);
  const allow = canAnswer && item.mission_id && item.generation;
  const activeWait = condition?.state === "waiting" && item.phase === "waiting" ? condition : null;
  const going = lane === "doing" ? pace(item, now) : "";
  const phase = lane === "owner" && ownerPhase(item);
  const chat = item.path?.startsWith("/c/") || (!item.path && item.thread_id);
  const titles: Record<Ask, string> = {
    extend: t`再等多久`,
    instruction: confirm ? t`说下一步` : t`直接干预`,
    "cancel-wait": t`取消等待`,
  };
  return (
    <article data-progress-card data-row={own?.row.key} tabIndex={own && -1} className={row}>
      <div className="min-w-0 flex-[1_1_335px]">
        <div className={"mb-1 flex flex-wrap items-center gap-1.5 " + small}>
          {phase && !item.detail.includes(phase) && <Badge size="sm" tone={failed ? "danger" : "warning"}>{phase}</Badge>}
          <span>{item.trigger_id ? t`定时任务` : item.unassigned || !item.mission_id ? t`对话` : workCode(item.mission_id)}</span>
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
        {own && canAnswer && (allow || item.message_id) && (
          <Choices said={own.row.said}>
            {failed && item.message_id && (
              <Button {...act(own, t`已收起`)} variant="secondary" onClick={() => own.run(own.row, t`已收起`, seen)}>{t`知道了`}</Button>
            )}
            {allow && !confirm && item.ask_at && (
              <Button {...act(own)} variant="secondary" onClick={() => setMode("extend")}>{titles.extend}</Button>
            )}
            {allow && (
              <Button {...act(own)} variant={confirm ? "secondary" : "primary"} onClick={() => setMode("instruction")}>{titles.instruction}</Button>
            )}
            {confirm && item.revision && (
              <Button {...act(own, t`已确认做完`)} onClick={() => own.run(own.row, t`已确认做完`, complete)}>{t`确认做完`}</Button>
            )}
          </Choices>
        )}
        {lane === "waiting" && allow && (
          <button className={linkClass + " self-start"} onClick={() => setMode("cancel-wait")}>{titles["cancel-wait"]}</button>
        )}
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {item.mission_id && (
            <Link className={linkClass} href={"/missions/" + item.mission_id}>{t`事项详情`}<ChevronRight size={13} />
            </Link>
          )}
          {(item.path || item.thread_id) && (
            <Link className={linkClass} href={item.path || "/c/" + item.thread_id}>{chat ? t`打开对话` : t`打开自动化`}<MoveUpRight size={12} />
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

