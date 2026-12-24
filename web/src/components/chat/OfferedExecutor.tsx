import { t } from "@lingui/core/macro";
import { X } from "lucide-react";
import { Button } from "@/components/affect/button-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { harnessDisplayName } from "@/components/models/modelUtils";

/** 话里像是点了另一个执行器的名，但没把握：没有换，换不换由本人点。 */
export function OfferedExecutor({ harness, onTake, onDrop }: { harness: string; onTake: () => void; onDrop: () => void }) {
  const name = harnessDisplayName(harness);
  return (
    <div data-offered-executor className="flex flex-wrap items-center gap-2 rounded-md bg-[var(--fill)] px-2.5 py-1 text-[12px] text-[var(--ink-2)]">
      <span className="min-w-0 flex-1">{t`刚才那句没有换执行器。是想让 ${name} 来做吗？`}</span>
      <Button size="sm" variant="secondary" onClick={onTake}>{t`改用 ${name}`}</Button>
      <IconButton size="sm" label={t`不用换`} onClick={onDrop} icon={<X className="size-3.5" strokeWidth={1.75} />} />
    </div>
  );
}
