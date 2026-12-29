import { t } from "@lingui/core/macro";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import type { MessageAttachment, ToolRunSummary } from "@/api/client";
import { computeTurnDurationMs, humanizeToolRun } from "@/components/chat/chatUtils";
import { turnParts, cutOffLabel, isAskingStatus, isBlockedStatus, isDeniedStatus, isFailedStatus, isGivenUp, isInterruptedStatus, isRefusedStatus, isRunningStatus } from "@/components/chat/LiveExecutionTimeline";
import { Files } from "@/components/home/Bubble";
import { lasted, Ran } from "@/components/home/Ran";
import { Reply, useStepsOpen } from "@/components/home/Reply";
import { Blocked, Steps, thought } from "@/components/home/Steps";
import { useWhole } from "@/components/home/useTimeline";
import { hasWords, Words } from "@/components/home/Words";
import { Fold, Spin, useStays } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";

/** 不点开也该知道的：拦下的、你没批准的、没做成的。命令退出码不是 0 多半只是没找到东西，点开再看。 */
function noted(steps: ToolRunSummary[], active: boolean) {
  const n = (is: (status?: string) => boolean) => steps.filter((s) => is(s.status)).length;
  const failed = steps.filter((s) => isFailedStatus(s.status) && !humanizeToolRun(s).isCommand).length;
  const blocked = n(isBlockedStatus), changed = n(isGivenUp), denied = n(isDeniedStatus) - changed, refused = n(isRefusedStatus);
  const cut = steps.find((s) => isInterruptedStatus(s.status) || (!active && isRunningStatus(s.status)));
  return [
    failed > 0 && t`${failed} 次失败`, blocked > 0 && t`${blocked} 次被拦下`, denied > 0 && t`${denied} 次你没批准`, changed > 0 && t`${changed} 次你改了主意`,
    refused > 0 && t`${refused} 次不允许`, n(isAskingStatus) > 0 && t`等你批准`, cut && cutOffLabel(cut.status),
  ].filter(Boolean);
}

/** Alex 在这条对话里写的一段，正文占满阅读栏，过程在结果前面。首页那一行的结论也是这段话。 */
export function Answer({ id, turn = id, at, text, report, steps, active, files, half, truncated, last, session, executor, onQuote, onOpenDiff }: {
  id: string;
  /** 正在做的时候他把过程摊开了，写完换成这一条还是摊开的。 */
  turn?: string;
  at?: string;
  text: string;
  report?: { summary: string; evidence: string };
  steps: ToolRunSummary[];
  /** 后面还在做，这几步里有还没做完的。 */
  active: boolean;
  files?: MessageAttachment[] | null;
  /** 停在半截。 */
  half?: boolean;
  truncated?: boolean;
  /** 这一轮的最后一段。用了哪个模型、多少 token，按一轮记在它上面。 */
  last?: boolean;
  session: string;
  /** Only name the executor on the first reply and when it changes. */
  executor?: { harness: string; label: string };
  onQuote?: () => void;
  onOpenDiff: (path?: string) => void;
}) {
  const [open, setOpen] = useStepsOpen(turn);
  const ran = useWhole(id, !!last && !!open).data;
  const whole = { text, tool_runs: steps, session_id: session, incomplete: half || truncated };
  const did = steps.filter(s => s.kind !== "thinking");
  const hasTrace = did.length > 0 || steps.some(s => s.kind === "thinking" && thought(s));
  const { groups, final } = turnParts(steps, text, false);
  const lead = !!(hasTrace && !active && !half && final.trim());
  const took = computeTurnDurationMs(did), news = noted(did, active);
  const plain = !active && !half && !hasTrace && hasWords(whole);
  // Keep the compact preview and the expanded transcript mutually exclusive
  // throughout the closing transition. A truncated turn retains its last words.
  const showing = useStays(!!open, 320);
  // The history can arrive well after the fold opens. Keep it in the
  // heading only when it describes this same executor, not a handoff.
  const over = executor && (
    <div className="companion-msg-overline hm-over">
      <span className="hm-trig"><ExecutorLogo executor={executor.harness} size="xs" variant="glyph" /><span data-turn-executor>{executor.label}</span></span>
    </div>
  );
  const same = lead && executor?.harness && ran?.ran?.harness === executor.harness;
  const trace = (hasTrace || half) && (
    <div className="hm-did" data-complete-trace={lead || undefined} data-trace-disclosure={hasTrace ? "" : undefined}>
      <div className="hm-foot">
        {hasTrace && (
          <button type="button" data-f="proc" className="companion-msg-foot-btn hm-bits" aria-expanded={!!open} onClick={() => setOpen(open ? "" : "all")}>
            {active && <Spin />}{[did.length ? t`过程 ${did.length} 步` : t`思考摘要`, took >= 1000 && lasted(took), ...news].filter(Boolean).map((bit, i) => <span key={i}>{i > 0 && "· "}{bit}</span>)}<Icon name="chev" className="xs" />
          </button>
        )}
        {lead && !showing && groups.some(g => g.text) && (
          <span className="ax-log-preview">{groups.map(g => g.text && <span key={g.id} data-turn-progress>{g.text}</span>)}</span>
        )}
        {lead && over && <div className="ax-trace-source">
          {over}
          {same && open && <Ran {...ran} inline />}
        </div>}
        {half && <span data-unfinished className="hm-sub">{t`停在半截`}</span>}
      </div>
      {!open && did.filter(s => isBlockedStatus(s.status)).map((s, i) => <Blocked key={s.id ?? i} step={s} />)}
      {hasTrace && (
        <Fold open={!!open} part="proc" className="hm-proc">
          <Steps steps={steps} active={active} live={false} notes={lead} thoughts onAll={() => setOpen("all")} onOpenDiff={onOpenDiff} />
          {ran && !same && <Ran {...ran} />}
        </Fold>
      )}
    </div>
  );
  return (
    <Reply at={at} over={!lead && !plain && over} tools={plain && over} activity={lead && trace} alone={!hasWords(whole)} copy={text || undefined} onQuote={onQuote}
      below={<><Files files={files} />{!lead && trace}</>}>
      {report ? <div data-turn-answer className="ax-run-report">
        <p dir="auto">{report.summary}</p>
        <p dir="auto"><span>{t`依据`}</span>{report.evidence}</p>
      </div> : <Words whole={lead ? { text: final, session_id: session, incomplete: whole.incomplete } : whole} />}
    </Reply>
  );
}
