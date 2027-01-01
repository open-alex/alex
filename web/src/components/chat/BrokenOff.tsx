import { t } from "@lingui/core/macro";
import type { MessageInfo } from "@/api/client";
import { Failed, Small } from "@/components/home/Failed";
import { Button } from "@/components/kit/button";
import { clockTime } from "@/lib/workStatus";

/** Stands where a turn broke off: what is known of it, and how to go on. */
export function BrokenOff({ told, wrote, onGoOn, onNew }: { told?: MessageInfo; wrote: boolean; onGoOn?: () => void; onNew: () => void }) {
  return (
    <Failed data-orphan-banner="" title={t`这一轮没做完就断了`} next={wrote ? t`写出来的都在上面，按「继续」就接着做。` : t`按「继续」就接着做。`}
      acts={
        <>
          <Button variant="primary" disabled={!onGoOn} onClick={onGoOn}>{t`继续`}</Button>
          <Button onClick={onNew}>{t`新建对话`}</Button>
        </>
      }>
      {told && <Small>{clockTime(told.CreatedAt)} {told.Content}</Small>}
    </Failed>
  );
}
