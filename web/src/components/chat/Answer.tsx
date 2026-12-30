import { t } from "@lingui/core/macro";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import type { MessageAttachment, ToolRunSummary } from "@/api/client";
import { turnParts } from "@/components/chat/LiveExecutionTimeline";
import { hasProcess, Process } from "@/components/chat/Process";
import { useWorkOpen } from "@/components/chat/useWorkOpen";
import { Files } from "@/components/home/Bubble";
import { Ran } from "@/components/home/Ran";
import { Reply } from "@/components/home/Reply";
import { useWhole } from "@/components/home/useTimeline";
import { hasWords, Words } from "@/components/home/Words";

/** 谁做的。只在第一段和换了执行器时写。 */
export interface Executor {
  harness: string;
  label: string;
}
export const Who = ({ harness, label }: Executor) => (
  <div className="companion-msg-overline hm-over">
    <span className="hm-trig"><ExecutorLogo executor={harness} size="xs" variant="glyph" /><span data-turn-executor>{label}</span></span>
  </div>
);

/** Alex 在这条对话里写的一段，正文占满阅读栏，过程在结论前面。首页那一行的结论也是这段话。 */
export function Answer({ id, turn = id, at, ended, text, report, steps, active, going = false, fresh, reading, files, half, truncated, last, session, executor, onQuote, onBranch, onOpenDiff }: {
  id: string;
  /** 正在做的时候他把过程收起或者摊开了，写完换成这一条还是那样。 */
  turn?: string;
  at?: string;
  /** 这段话是什么时候写完的，算用时。 */
  ended?: string;
  text: string;
  report?: { summary: string; evidence: string };
  steps: ToolRunSummary[];
  /** 后面还在做，这几步里有还没做完的。 */
  active: boolean;
  /** 这一轮还没做完，这是中途先写好的一段。 */
  going?: boolean;
  /** 刚才一直看着它做，这时才写完。 */
  fresh?: boolean;
  /** 他正往上翻着看。 */
  reading?: () => boolean;
  files?: MessageAttachment[] | null;
  /** 停在半截。 */
  half?: boolean;
  truncated?: boolean;
  /** 这一轮的最后一段。用了哪个模型、多少 token，按一轮记在它上面。 */
  last?: boolean;
  session: string;
  executor?: Executor;
  onQuote?: () => void;
  onBranch?: () => void;
  onOpenDiff: (path?: string) => void;
}) {
  const worked = hasProcess(steps), incomplete = half || truncated;
  const { groups, final } = turnParts(steps, text, false);
  const whole = worked ? { text: final, session_id: session, incomplete } : { text, tool_runs: steps, session_id: session, incomplete };
  const alone = !report && !hasWords(whole);
  const { open, picked, pick } = useWorkOpen(turn, { going, fresh, bare: alone && groups.some((g) => g.text), reading });
  // The history can arrive well after the fold opens. Keep it in the
  // heading only when it describes this same executor, not a handoff.
  const ran = useWhole(id, !!last && open && !!picked).data;
  const same = !!executor?.harness && ran?.ran?.harness === executor.harness;
  const who = executor && <Who {...executor} />;
  const unfinished = half && <span data-unfinished className="hm-sub">{t`停在半截`}</span>;
  return (
    <Reply at={at} tools={!worked && who} alone={alone} copy={text || undefined} onQuote={onQuote} onBranch={onBranch}
      activity={worked && (
        <Process steps={steps} active={active} open={open} itself={picked === undefined} ended={ended} session={session} incomplete={incomplete} mark={unfinished} onOpen={pick} onOpenDiff={onOpenDiff}
          source={who && <div className="ax-trace-source">{who}{same && open && <Ran {...ran} inline />}</div>} after={ran && !same && <Ran {...ran} />} />
      )}
      below={<><Files files={files} />{!worked && unfinished && <div className="hm-foot">{unfinished}</div>}</>}>
      {report ? <div data-turn-answer className="ax-run-report">
        <p dir="auto">{report.summary}</p>
        <p dir="auto"><span>{t`依据`}</span>{report.evidence}</p>
      </div> : <Words whole={whole} />}
    </Reply>
  );
}
