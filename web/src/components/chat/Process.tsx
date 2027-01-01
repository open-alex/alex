import { t } from "@lingui/core/macro";
import { SquareTerminal } from "lucide-react";
import { memo, useState, type ReactNode } from "react";
import type { ToolRunSummary } from "@/api/client";
import { computeTurnDurationMs, computeWaitedMs, formatTurnDuration, humanizeToolRun } from "@/components/chat/chatUtils";
import { TurnOf } from "@/components/chat/DeviceFile";
import { cutOffLabel, isAskingStatus, isBlockedStatus, isDeniedStatus, isFailedStatus, isGivenUp, isInterruptedStatus, isRefusedStatus, isRunningStatus } from "@/components/chat/LiveExecutionTimeline";
import { picturesOf, StepPictures } from "@/components/chat/StepPictures";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { left } from "@/components/home/left";
import { lasted } from "@/components/home/Ran";
import { stepTree, type Branch } from "@/components/home/stepTree";
import { AgentGroup, Background, Blocked, icons, Step, thought } from "@/components/home/Steps";
import { Fold } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import "./process.css";

type Sort = "picture" | "command" | "file_edit" | "look" | "tool";
type Item = { id: string } & ({ branch: Branch } | { note: string } | { thinks: string } | { sort: Sort; alone: boolean; steps: ToolRunSummary[] });

function sortOf(step: ToolRunSummary): Sort {
  if (step.kind === "file" && (step.tool === "view_image" || step.pictures?.length)) return "picture";
  const { category } = humanizeToolRun(step);
  if (category === "command" || category === "file_edit") return category;
  return category === "file" || category === "search" || category === "knowledge" || category === "history" ? "look" : "tool";
}

/** 命令退出码不是 0 多半只是没找到东西，别的没做成才算失败。 */
const failed = (step: ToolRunSummary) => isFailedStatus(step.status) && !humanizeToolRun(step).isCommand;
/** 要本人知道的一步自己占一行，不并进「已运行几条命令」里。 */
const matters = (step: ToolRunSummary) =>
  [isRunningStatus, isAskingStatus, isBlockedStatus, isDeniedStatus, isRefusedStatus, isInterruptedStatus].some((is) => is(step.status)) || failed(step);

/** 说明和操作按先后交替排，挨着的同一类操作并成一行。newest 是正做到的那一步，下一步来了才并进去，行数不来回跳。 */
function laidOut(steps: ToolRunSummary[], newest?: ToolRunSummary): Item[] {
  const items: Item[] = [];
  const { roots, groups } = stepTree(steps);
  roots.forEach((step, i) => {
    const id = step.id ?? String(i);
    if (step.kind === "thinking") {
      const thinks = thought(step).trim();
      if (thinks) items.push({ id, thinks });
      return;
    }
    const note = step.progress_before?.trim();
    if (note) items.push({ id: "note " + id, note });
    const branch = groups.get(step);
    if (branch) { items.push({ id, branch }); return; }
    const sort = sortOf(step), alone = step === newest || matters(step), last = items.at(-1);
    if (!alone && last && "steps" in last && !last.alone && last.sort === sort) last.steps.push(step);
    else items.push({ id, sort, alone, steps: [step] });
  });
  return items;
}

function groupName(sort: Sort, steps: ToolRunSummary[]) {
  const n = steps.length;
  if (sort === "picture") return t`已查看 ${picturesOf(steps).length || n} 张图片`;
  if (sort === "command") return t`已运行 ${n} 条命令`;
  if (sort === "look") return t`已查阅 ${n} 项`;
  if (sort === "tool") return t`已调用 ${n} 次工具`;
  const files = new Set(steps.map((step) => humanizeToolRun(step).target || step.id)).size;
  return t`已编辑 ${files} 个文件`;
}

/** 本人开合过的几步，换成回答以后照旧。 */
const groups = new Map<string, boolean>();

function Group({ id, sort, steps, onOpenDiff }: { id: string; sort: Sort; steps: ToolRunSummary[]; onOpenDiff: (path?: string) => void }) {
  const [open, setOpen] = useState(groups.get(id) ?? (sort === "picture" || undefined));
  // 正看着输出的一步并进来，这一行就摊开着。
  if (open === undefined && steps.some((step) => step.id && left.unfolded.has(step.id))) setOpen(true);
  const nonzero = steps.filter((step) => isFailedStatus(step.status)).length;
  return (
    <div className="m tight">
      <button type="button" className="act-line" data-trace-group={sort} aria-expanded={!!open} onClick={() => {
        groups.set(id, !open);
        setOpen(!open);
      }}>
        <span className="act-ico">{sort === "command" ? <SquareTerminal size={16} strokeWidth={1.6} aria-hidden="true" /> : <Icon name={sort === "picture" ? "image" : sort === "look" ? "search" : icons[sort] ?? "suites"} className="" />}</span>
        <span className="act-title">{groupName(sort, steps)} </span>
        {nonzero > 0 && <span className="hm-res">{t`${nonzero} 条退出码非 0`}</span>}
        <Icon name="chev" className="xs chv" />
      </button>
      <Fold open={!!open} part="group">
        <div className="ax-kids">{sort === "picture" && steps.every((step) => step.pictures?.length) ? <StepPictures steps={steps} /> : steps.map((step, i) => <Step key={step.id ?? i} step={step} active={false} tidy onOpenDiff={onOpenDiff} />)}</div>
      </Fold>
      {!open && sort !== "picture" && <StepPictures steps={steps} />}
    </div>
  );
}

/** 想的内容常常很长，只露两行，点了看全。 */
function Thought({ text }: { text: string }) {
  const [open, setOpen] = useState(false), long = text.length > 120 || text.includes("\n");
  const body = <><Icon name="sparkles" className="xs" /><span>{text}</span></>;
  return long ? <button type="button" className="ax-thought" data-trace-thinking aria-expanded={open} title={t`思考摘要`} onClick={() => setOpen(!open)}>{body}</button>
    : <div className="ax-thought" data-trace-thinking title={t`思考摘要`}>{body}</div>;
}

/** 不点开也该知道的。退出码不是 0 的命令不在里面。 */
function noted(steps: ToolRunSummary[], active: boolean) {
  const n = (is: (status?: string) => boolean) => steps.filter((s) => is(s.status)).length;
  const bad = steps.filter(failed).length, blocked = n(isBlockedStatus), changed = n(isGivenUp), denied = n(isDeniedStatus) - changed, refused = n(isRefusedStatus);
  const cut = steps.find((s) => isInterruptedStatus(s.status) || (!active && isRunningStatus(s.status)));
  return [
    n(isAskingStatus) > 0 && { text: t`等你批准`, tone: "wait" },
    bad > 0 && { text: t`${bad} 次失败`, tone: "bad" },
    blocked > 0 && { text: t`${blocked} 次被拦下`, tone: "wait" },
    denied > 0 && { text: t`${denied} 次你没批准` },
    changed > 0 && { text: t`${changed} 次你改了主意` },
    refused > 0 && { text: t`${refused} 次不允许` },
    cut && { text: cutOffLabel(cut.status) },
  ].filter((bit) => !!bit);
}

/** 从第一步起到这段话写完，本人批准用掉的不算。 */
export function workedMs(steps: ToolRunSummary[], ended?: string) {
  const began = Math.min(...steps.map((step) => Date.parse(step.started_at ?? "")).filter(Number.isFinite));
  const until = Date.parse(ended ?? "");
  return Math.max(computeTurnDurationMs(steps), Number.isFinite(began) && until > began ? until - began - computeWaitedMs(steps) : 0);
}

/** 有没有能列出来的过程。只有个记号的思考不算。 */
export const hasProcess = (steps: ToolRunSummary[]) => steps.some((step) => step.kind !== "thinking" || !!thought(step).trim());

/** 这一轮怎么做的。做完是一行「已工作多久」，点开是说明和操作；正在做的时候摊开着，下面每多写几个字，这几步不重画。 */
export const Process = memo(function Process({ steps, active, atWork = false, unsure, writing, ended, open, itself, session, incomplete, source, mark, after, onOpen, onOpenDiff }: {
  steps: ToolRunSummary[];
  /** 这几步里有还没做完的。 */
  active: boolean;
  /** 这一轮还在做。 */
  atWork?: boolean;
  /** 设备联系不上，没完的那步还在不在跑不知道。 */
  unsure?: boolean;
  /** 已经接着写字了，刚做完的那步可以并进去。 */
  writing?: boolean;
  ended?: string;
  open: boolean;
  /** 他没点过，开合是自己来的。 */
  itself?: boolean;
  session: string;
  /** 写到一半停下的，里面的表格不能当成全的。 */
  incomplete?: boolean;
  /** 那一行最右边：谁做的。 */
  source?: ReactNode;
  /** 那一行里，别的记号。 */
  mark?: ReactNode;
  /** 摊开后最下面。 */
  after?: ReactNode;
  onOpen: (open: boolean) => void;
  onOpenDiff: (path?: string) => void;
}) {
  const did = steps.filter((step) => step.kind !== "thinking"), took = workedMs(steps, ended), waited = computeWaitedMs(did);
  const blocked = did.filter((step) => isBlockedStatus(step.status));
  // 一步都没有真的做，就不写用时。
  const undone = did.every((step) => isBlockedStatus(step.status) || isDeniedStatus(step.status) || isRefusedStatus(step.status));
  const name = atWork ? t`正在工作` : !did.length ? t`思考摘要` : took > 0 && !undone ? t`已工作 ${lasted(took)}` : t`过程 ${did.length} 步`;
  return (
    <div className="hm-did ax-process" data-trace-disclosure data-open={open}>
      <div className="hm-foot ax-worked">
        <button type="button" data-f="proc" className="companion-msg-foot-btn hm-bits" aria-expanded={open} onClick={() => onOpen(!open)}>
          <span>{name}</span>{noted(did, active).map(({ text, tone }) => <span key={text}>· <span data-tone={tone}>{text}</span></span>)}<Icon name="chev" className="xs" />
        </button>
        {mark}
        {source}
      </div>
      {/* 收起时原因从里面挪到这一行下面，同一时刻只写一处。 */}
      {!open && blocked.map((step, i) => <Blocked key={step.id ?? i} step={step} />)}
      <Fold open={open} part="proc" itself={itself} className="hm-proc">
        <TurnOf value={session}>
          <div className="ax-flow companion-msg-body prose-a" data-steps>
            {active && !unsure && <Background steps={steps} />}
            {laidOut(steps, atWork && !writing ? did.at(-1) : undefined).map((it) =>
              "note" in it ? <div key={it.id} className="md" data-turn-progress><MarkdownMessage content={it.note} tableSource={incomplete ? "incomplete" : undefined} /></div>
                : "branch" in it ? <AgentGroup key={it.id} branch={it.branch} active={active} unsure={unsure} tidy onOpenDiff={onOpenDiff} />
                : "thinks" in it ? <Thought key={it.id} text={it.thinks} />
                : it.steps.length > 1 || (it.sort === "picture" && !matters(it.steps[0]!) && it.steps[0]!.pictures?.length) ? <Group key={it.id} id={it.id} sort={it.sort} steps={it.steps} onOpenDiff={onOpenDiff} />
                : <Step key={it.id} step={it.steps[0]!} active={active} unsure={unsure} tidy hush={!open} onOpenDiff={onOpenDiff} />)}
            {!atWork && waited >= 1000 && <div className="hm-env"><Icon name="hourglass" className="xs" /><span>{t`另等你批准 ${formatTurnDuration(waited)}`}</span></div>}
            {after}
          </div>
        </TurnOf>
      </Fold>
    </div>
  );
});
