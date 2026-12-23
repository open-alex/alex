import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { AlertTriangle } from "lucide-react";
import { useEffect, useState } from "react";
import { Button } from "@/components/affect/button-clean";
import { PAIRING_COUNTDOWN_MS, PAIRING_URGENT_MS, formatCountdown } from "./pairing";
import type { PairingState } from "./usePairing";

interface Props {
  pairing: PairingState;
  onOpen: () => void;
}

export function PendingPairLine({ pairing, onOpen }: Props) {
  const { pending, progress } = pairing;
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    if (!pending || (progress !== "waiting" && progress !== "paired")) return undefined;
    setNow(Date.now());
    const id = window.setInterval(() => setNow(Date.now()), PAIRING_COUNTDOWN_MS);
    return () => window.clearInterval(id);
  }, [pending, progress]);

  if (!pending || !progress || progress === "connected") return null;

  if (progress === "expired") {
    return (
      <div
        data-pending-pair-line="expired"
        className="flex flex-wrap items-center gap-2 rounded-xl border border-[var(--attention)]/35 bg-[var(--attention-soft)] px-4 py-2.5 text-[12.5px]"
      >
        <AlertTriangle className="size-4 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
        <span className="min-w-0 truncate"><Trans>
          配对命令已失效 · <strong>{pending.name}</strong>
        </Trans></span>
        <Button variant="ghost" size="sm" className="ml-auto shrink-0 whitespace-nowrap" onClick={onOpen}>{t`重新生成`}</Button>
      </div>
    );
  }

  const remainingMs = Math.max(0, pending.expiresAt - now);
  const left = formatCountdown(remainingMs);
  const urgent = progress === "waiting" && remainingMs > 0 && remainingMs <= PAIRING_URGENT_MS;

  return (
    <div
      role="status"
      data-pending-pair-line={progress}
      className={`flex flex-wrap items-center gap-2 rounded-xl border px-4 py-2.5 text-[12.5px] ${
        urgent
          ? "border-[var(--attention)]/35 bg-[var(--attention-soft)]"
          : "border-[var(--border)] bg-[var(--card)]"
      }`}
    >
      <span
        className="size-2 shrink-0 animate-pulse rounded-full"
        style={{ background: progress === "paired" ? "var(--working)" : urgent ? "var(--attention)" : "var(--success)" }}
      />
      <span className="min-w-0 truncate font-medium">{t`等待 ${pending.name} 连接`}</span>
      <span className={`tabular-nums ${urgent ? "font-semibold text-[var(--attention-fg)]" : "text-[var(--ink-3)]"}`}>
        {progress === "paired" ? t`已配对 · 连接中` : left ? t`${left}后失效` : t`即将失效`}
      </span>
      <Button variant="ghost" size="sm" className="ml-auto shrink-0 whitespace-nowrap" onClick={onOpen}>{t`查看命令`}</Button>
    </div>
  );
}
