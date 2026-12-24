import { t } from "@lingui/core/macro";
import { Info } from "lucide-react";
import type { MessageInfo } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card } from "@/components/affect/card-clean";
import { clockTime } from "@/lib/workStatus";

/** Stands where a turn broke off: what is known of it, and how to go on. */
export function BrokenOff({ told, wrote, onGoOn, onNew }: { told?: MessageInfo; wrote: boolean; onGoOn?: () => void; onNew: () => void }) {
  return (
    <Card className="p-3.5" data-orphan-banner>
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex min-w-0 flex-1 items-start gap-2.5 max-md:basis-full">
          <Info className="mt-0.5 size-4 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
          <div className="min-w-0">
            <div className="text-[13px] font-semibold text-[var(--ink)]">{t`这一轮没做完就断了`}</div>
            <div className="mt-0.5 text-[12.5px] text-[var(--ink-2)]">
              {told && <div>{clockTime(told.CreatedAt)} {told.Content}</div>}
              <div>{wrote ? t`写出来的都在上面，按「继续」就接着做。` : t`按「继续」就接着做。`}</div>
            </div>
          </div>
        </div>
        <div className="ml-auto flex gap-2">
          <Button variant="ghost" size="sm" onClick={onNew}>{t`新建对话`}</Button>
          <Button variant="secondary" size="sm" disabled={!onGoOn} onClick={onGoOn}>{t`继续`}</Button>
        </div>
      </div>
    </Card>
  );
}
