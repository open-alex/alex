import { t } from "@lingui/core/macro";
import { AlertCircle } from "lucide-react";
import type { ReactNode } from "react";
import type { Stopping } from "@/api/client";
import { Card } from "@/components/affect/card-clean";
import { WordsButton } from "@/components/chat/WaitingMessage";

/** Why a turn was not finished, what to do now, and what the executor itself said. */
export function StoppedNotice({ stop, onPutBack, actions }: { stop: Stopping; onPutBack?: () => void; actions?: ReactNode }) {
  return (
    <Card className="p-3" data-stopped>
      <div className={"flex items-start gap-2.5 text-[12.5px] text-[var(--ink-2)] " + (actions ? "max-sm:flex-wrap" : "")}>
        <AlertCircle className="mt-0.5 size-4 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
        <div className="min-w-0 flex-1 [overflow-wrap:anywhere]">
          <div>{stop.next ? t`没做完：${stop.why}。${stop.next}。` : t`没做完：${stop.why}。`}</div>
          <div className="mt-1 flex flex-wrap items-start justify-between gap-x-3 text-[11.5px] text-[var(--ink-3)]">
            {stop.open ? <div>{stop.detail}</div> : stop.detail && (
              <details className="min-w-0">
                <summary className="cursor-pointer select-none rounded py-0.5 hover:text-[var(--ink-2)] pointer-coarse:py-2">{t`原始报错`}</summary>
                <div className="font-mono text-[11px]">{stop.detail}</div>
              </details>
            )}
            {stop.next && onPutBack && <WordsButton onClick={onPutBack}>{t`放回输入框`}</WordsButton>}
          </div>
        </div>
        {actions && <div className="flex shrink-0 items-center gap-1.5 max-sm:w-full max-sm:justify-end">{actions}</div>}
      </div>
    </Card>
  );
}
