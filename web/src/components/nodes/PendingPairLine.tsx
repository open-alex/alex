import { t } from "@lingui/core/macro";
import { useEffect, useState } from "react";
import { Button } from "@/components/kit/button";
import { Notice } from "@/components/kit/page";
import { PAIRING_COUNTDOWN_MS, PAIRING_URGENT_MS, formatCountdown } from "./pairing";
import type { PairingState } from "./usePairing";

/** 窗口关掉以后，还没连上的那台写在清单上面，命令随时能再看。 */
export function PendingPairLine({ pairing, onOpen }: { pairing: PairingState; onOpen: () => void }) {
  const { pending, progress } = pairing, [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!pending || (progress !== "waiting" && progress !== "paired")) return undefined;
    setNow(Date.now());
    const id = window.setInterval(() => setNow(Date.now()), PAIRING_COUNTDOWN_MS);
    return () => window.clearInterval(id);
  }, [pending, progress]);
  if (!pending || !progress || progress === "connected") return null;
  if (progress === "expired") return (
    <Notice data-pending-pair-line="expired" title={t`「${pending.name}」的配对命令失效了`} act={<Button onClick={onOpen}>{t`重新生成`}</Button>} />
  );
  const left = Math.max(0, pending.expiresAt - now), time = formatCountdown(left);
  return (
    <Notice data-pending-pair-line={progress} tone={progress === "waiting" && left > 0 && left <= PAIRING_URGENT_MS ? "warn" : "calm"}
      title={t`等待 ${pending.name} 连接`} act={<Button onClick={onOpen}>{t`查看命令`}</Button>}>
      {progress === "paired" ? t`已配对 · 连接中` : time ? t`${time}后失效` : t`即将失效`}
    </Notice>
  );
}
