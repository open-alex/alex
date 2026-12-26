import { t } from "@lingui/core/macro";
import type { ReactNode } from "react";
import type { MessageAttachment, ToolRunSummary } from "@/api/client";
import { computeTurnDurationMs, humanizeToolRun } from "@/components/chat/chatUtils";
import { cutOffLabel, isAskingStatus, isBlockedStatus, isDeniedStatus, isFailedStatus, isGivenUp, isInterruptedStatus, isRefusedStatus, isRunningStatus } from "@/components/chat/LiveExecutionTimeline";
import { Files } from "@/components/home/Bubble";
import { lasted, Ran } from "@/components/home/Ran";
import { Reply, useStepsOpen } from "@/components/home/Reply";
import { Blocked, Steps } from "@/components/home/Steps";
import { useWhole } from "@/components/home/useTimeline";
import { hasWords, Words } from "@/components/home/Words";
import { Fold, Spin } from "@/components/look/Fold";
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

/** Alex 在这条对话里写的一段，全文都在，做它用的步骤收在下面。首页那一行的结论也是这段话。 */
export function Answer({ id, turn = id, at, text, steps, active, files, half, last, session, over, onQuote, onOpenDiff }: {
  id: string;
  /** 正在做的时候他把过程摊开了，写完换成这一条还是摊开的。 */
  turn?: string;
  at?: string;
  text: string;
  steps: ToolRunSummary[];
  /** 后面还在做，这几步里有还没做完的。 */
  active: boolean;
  files?: MessageAttachment[] | null;
  /** 停在半截。 */
  half?: boolean;
  /** 这一轮的最后一段。用了哪个模型、多少 token，按一轮记在它上面。 */
  last?: boolean;
  session: string;
  over?: ReactNode;
  onQuote?: () => void;
  onOpenDiff: (path?: string) => void;
}) {
  const [open, setOpen] = useStepsOpen(turn);
  const ran = useWhole(id, !!last && !!open).data;
  const whole = { text, tool_runs: steps, session_id: session };
  const did = steps.filter((s) => s.kind !== "thinking"), said = hasWords(whole);
  const took = computeTurnDurationMs(did), news = noted(did, active);
  return (
    <Reply at={at} over={over} alone={!said} copy={text || undefined} onQuote={onQuote} below={
      <>
        <Files files={files} />
        {(did.length > 0 || half) && (
          <div className="hm-did" data-trace-disclosure={did.length ? "" : undefined}>
            <div className="hm-foot">
              {did.length > 0 && (
                <button type="button" data-f="proc" className="companion-msg-foot-btn hm-bits" aria-expanded={!!open} onClick={() => setOpen(open ? "" : "all")}>
                  {active && <Spin />}{[t`过程 ${did.length} 步`, took >= 1000 && lasted(took), ...news].filter(Boolean).map((bit, i) => <span key={i}>{i > 0 && "· "}{bit}</span>)}<Icon name="chev" className="xs" />
                </button>
              )}
              {half && <span data-unfinished className="hm-sub">{t`停在半截`}</span>}
            </div>
            {!open && did.filter((s) => isBlockedStatus(s.status)).map((s, i) => <Blocked key={s.id ?? i} step={s} />)}
            {did.length > 0 && (
              <Fold open={!!open} part="proc" className="hm-proc">
                <Steps steps={steps} active={active} live={false} notes="again" thoughts onAll={() => setOpen("all")} onOpenDiff={onOpenDiff} />
                {ran && <Ran {...ran} />}
              </Fold>
            )}
          </div>
        )}
      </>
    }>
      <Words whole={whole} />
    </Reply>
  );
}
