import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { SquareTerminal } from "lucide-react";
import { Fragment, useState } from "react";
import type { ToolRunSummary } from "@/api/client";
import { cleanFileBasename, computeWaitedMs, extractCommandText, extractOutputText, formatDurationMs, formatTurnDuration, humanizeToolRun, parseDiffStats, sanitizeDisplayText, type ToolCategory } from "@/components/chat/chatUtils";
import { isLikelyFilePath } from "@/components/chat/FileTypeIcon";
import { cutOffLabel, isAskingStatus, isBlockedStatus, isDeniedStatus, isFailedStatus, isGivenUp, isInterruptedStatus, isRefusedStatus, isRunningStatus } from "@/components/chat/LiveExecutionTimeline";
import { StepPictures } from "@/components/chat/StepPictures";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Copy } from "@/components/home/Bubble";
import { Clock } from "@/components/home/Clock";
import { Fold, Spin, useStays } from "@/components/look/Fold";
import { Icon, type IconName } from "@/components/look/Icon";
import { left } from "./left";

export const icons: Partial<Record<ToolCategory, IconName>> = {
  command: "term", file_edit: "edit", file: "read", search: "search", knowledge: "list", history: "clock", comms: "chat", security: "shield", mission: "target", thinking: "sparkles",
};
/** 正在做的时候只列最近这几步，免得把正写着的字顶出屏幕。 */
const LAST = 4;

/** 一步写成什么：做了什么、对什么、结果怎样。 */
function told(step: ToolRunSummary, active: boolean, unsure = false) {
  const info = humanizeToolRun(step), { status } = step;
  const running = active && !unsure && isRunningStatus(status);
  const cut = isInterruptedStatus(status) || (!active && isRunningStatus(status));
  const said = isBlockedStatus(status) ? t`被拦下` : isGivenUp(status) ? t`你改了主意` : isDeniedStatus(status) ? t`你没批准` : isAskingStatus(status) ? t`等你批准`
    : isRefusedStatus(status) ? t`不允许` : cut ? cutOffLabel(status) : isFailedStatus(status) ? (info.isCommand ? t`退出码非 0` : t`未通过`) : "";
  const undone = isBlockedStatus(status) || isDeniedStatus(status) || isAskingStatus(status) || isRefusedStatus(status);
  const target = info.isCommand ? extractCommandText(step) || info.target : info.target || (step.summary ? sanitizeDisplayText(step.summary) : "");
  const file = !info.isCommand && (info.category === "file" || info.category === "file_edit" || isLikelyFilePath(target));
  return {
    info, running, said, target,
    verb: !info.isCommand ? info.displayName : undone || cut || (unsure && isRunningStatus(status)) ? t`命令` : running ? t`正在运行` : t`已运行`,
    object: file ? info.shortTarget || cleanFileBasename(target) || target : target,
    stats: info.isFileEdit ? parseDiffStats(step.summary || step.output_preview) : undefined,
    state: isBlockedStatus(status) ? "blocked" : isDeniedStatus(status) ? "denied" : isAskingStatus(status) ? "asking" : isFailedStatus(status) ? "failed" : cut ? "interrupted" : running ? "running" : "ok",
  };
}

/** 现在这一步，一行写完。 */
export function stepNow(steps: ToolRunSummary[]) {
  const step = steps.filter((s) => s.kind !== "thinking" && isRunningStatus(s.status)).at(-1);
  const now = step && told(step, true);
  return now && [now.verb, now.object].filter(Boolean).join(" ");
}

export const thought = (step: ToolRunSummary) => sanitizeDisplayText(extractOutputText(step) || step.summary || step.input_preview || "");

/** 过程，一步一行，点开看它的命令、输出或者改了哪几行。 */
export function Steps({ steps, active, unsure, live, notes, thoughts, onAll, onOpenDiff }: {
  steps: ToolRunSummary[];
  active: boolean;
  /** 设备联系不上，没完的那步还在不在跑不知道，不写正在运行。 */
  unsure?: boolean;
  /** 只列最近几步。 */
  live: boolean;
  /** 边做边写的那几句，写在它的步骤前面。again 是气泡里已经有了，这里再写一遍，看得出哪几步是接着哪句做的。 */
  notes?: boolean | "again";
  /** 想了什么也列出来。没写出来的那种只是个记号，不列。 */
  thoughts?: boolean;
  onAll: () => void;
  onOpenDiff: (path?: string) => void;
}) {
  const all = steps.filter((s) => s.kind !== "thinking" || (thoughts && thought(s)));
  const before = live ? Math.max(0, all.length - LAST) : 0;
  const waited = computeWaitedMs(all);
  return (
    <div className="activity-stack" data-live={live} data-steps>
      {before > 0 && (
        <div className="m tight">
          <button type="button" className="act-line" aria-expanded={false} data-earlier-steps onClick={onAll}>
            <span className="act-ico"><Icon name="up" className="" /></span><span className="act-title">{t`前面还有 ${before} 步`}</span>
          </button>
        </div>
      )}
      {all.slice(before).map((step, i) => (
        <Fragment key={step.id ?? before + i}>
          {notes && step.progress_before?.trim() && <div className="md hm-between" data-turn-progress={notes === "again" ? undefined : ""}><MarkdownMessage content={step.progress_before.trim()} /></div>}
          {step.kind === "thinking" ? <div className="hm-between hm-sub" data-trace-thinking aria-label={t`思考摘要`}><Icon name="sparkles" className="xs" /><span>{thought(step)}</span></div> : <Step step={step} active={active} unsure={unsure} onOpenDiff={onOpenDiff} />}
        </Fragment>
      ))}
      {!live && waited >= 1000 && <div className="hm-env"><Icon name="hourglass" className="xs" /><span>{t`另等你批准 ${formatTurnDuration(waited)}`}</span></div>}
    </div>
  );
}

/** 自动模式拦下的一步，写明拦了什么、为什么。 */
export function Blocked({ step }: { step: ToolRunSummary }) {
  const { info, target, verb, object } = told(step, false);
  const why = extractOutputText(step).trim();
  const named = info.isCommand ? target : `${verb} ${object}`.trim(), what = named.length > 160 ? named.slice(0, 160) + "…" : named;
  return (
    <div className="act-body hm-why" data-blocked-step>
      {why ? <Trans>自动模式拦下了 <code className="font-mono text-[12px]">{what}</code>：{why}</Trans> : <Trans>自动模式拦下了 <code className="font-mono text-[12px]">{what}</code></Trans>}
    </div>
  );
}

/** tidy 是对话页里的样子，照 Codex：用时写进「已在 15s 内运行」，不到一秒的不写；摊开过的换了地方还摊着，命令和输出在一张卡里。 */
export function Step({ step, active, unsure, tidy, hush, onOpenDiff }: { step: ToolRunSummary; active: boolean; unsure?: boolean; tidy?: boolean; /** 被拦下的原因写在别处了。 */ hush?: boolean; onOpenDiff: (path?: string) => void }) {
  const [open, setOpened] = useState(!!tidy && !!step.id && left.unfolded.has(step.id));
  const setOpen = (to: boolean) => {
    if (tidy && step.id) left.unfolded[to ? "add" : "delete"](step.id);
    setOpened(to);
  };
  const { info, running, said, target, verb: did, object, stats, state } = told(step, active, unsure);
  const out = extractOutputText(step).trim();
  const blocked = state === "blocked";
  const diff = !blocked && info.isFileEdit && !!info.target;
  const undone = isGivenUp(step.status) ? t`你改了主意，没有执行` : isDeniedStatus(step.status) ? t`你没批准，没有执行` : "";
  const input = (step.input_preview ?? "").trim();
  const body = info.isCommand ? [target && `$ ${target}`, out || undone].filter(Boolean).join("\n")
    : blocked ? [target || input, out].filter(Boolean).join("\n") : out || input;
  // An expanded command is already shown in full in the copyable output.
  // Keep the button's accessible name and all status/approval details.
  const expandedCommand = useStays(info.isCommand && open, 320);
  const ran = tidy && info.isCommand && (state === "ok" || state === "failed"), took = ran && (step.duration_ms ?? 0) >= 1000 ? formatTurnDuration(step.duration_ms) : "";
  const verb = !ran ? did : expandedCommand ? (took ? t`命令已在 ${took} 内运行完成` : t`已运行命令`) : took ? t`已在 ${took} 内运行` : did;
  const result = [said, !running && !ran && (!tidy || (step.duration_ms ?? 0) >= 1000) && formatDurationMs(step.duration_ms)].filter(Boolean).join(" · ");
  const line = (
    <>
      <span className="act-ico">{tidy && info.isCommand ? <SquareTerminal size={16} strokeWidth={1.6} aria-hidden="true" /> : running ? <Spin /> : <Icon name={icons[info.category] ?? "suites"} className="" />}</span>
      <span className="act-title" title={target || undefined}>{verb} <span className="hm-obj" hidden={expandedCommand}>{object}</span></span>
      <span className="hm-res">
        {stats && <span className="diffn"><span className="p">+{stats.added}</span><span className="m">−{stats.removed}</span></span>}
        {result}
        {tidy && running && step.started_at && <Clock since={step.started_at} brief />}
      </span>
      {(diff || body) && <Icon name="chev" className="xs chv" />}
    </>
  );
  const cls = "act-line" + (running ? " is-live" : "");
  return (
    <div className="m tight" data-fresh={active || undefined}>
      {diff ? <button type="button" className={cls} data-trace-edit data-state={state} title={t`${info.target}（点击查看 Diff）`} onClick={() => onOpenDiff(info.target)}>{line}</button>
        : body ? <button type="button" className={cls} aria-expanded={open} aria-label={expandedCommand ? [verb, object, result].filter(Boolean).join(" ") : undefined} data-trace-cmd={info.isCommand ? "" : undefined} data-trace-tool={info.isCommand ? undefined : ""} data-trace-status={state} onClick={() => setOpen(!open)}>{line}</button>
        : <div className={cls} data-trace-status={state}>{line}</div>}
      {/* 拦下的不用点开就写明原因。 */}
      {blocked && !open && !hush && <Blocked step={step} />}
      <StepPictures steps={[step]} />
      {body && !diff && (
        <Fold open={open} part="step"><div className="act-body hm-out" data-shell-card={info.isCommand ? "" : undefined}>{tidy && info.isCommand && <p className="ax-shell">Shell</p>}<pre className="tool-in" style={blocked ? { paddingInlineEnd: 36 } : undefined}>{body}</pre><Copy text={body} label={t`复制命令与输出`} />
          {ran && <p className="ax-end">{state === "ok" ? <><Icon name="check" className="xs" />{t`成功`}</> : said}</p>}
        </div></Fold>
      )}
    </div>
  );
}
