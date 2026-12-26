import { t } from "@lingui/core/macro";
import type { MessageInfo } from "@/api/client";
import { Failed } from "@/components/home/Failed";
import { clockTime } from "@/lib/workStatus";

/** Stands where a turn broke off: what is known of it, and how to go on. */
export function BrokenOff({ told, wrote, onGoOn, onNew }: { told?: MessageInfo; wrote: boolean; onGoOn?: () => void; onNew: () => void }) {
  return (
    <Failed data-orphan-banner="" title={t`这一轮没做完就断了`} next={wrote ? t`写出来的都在上面，按「继续」就接着做。` : t`按「继续」就接着做。`}
      acts={
        <>
          <button type="button" className="btn sm primary" disabled={!onGoOn} onClick={onGoOn}>{t`继续`}</button>
          <button type="button" className="btn sm" onClick={onNew}>{t`新建对话`}</button>
        </>
      }>
      {told && <p>{clockTime(told.CreatedAt)} {told.Content}</p>}
    </Failed>
  );
}
