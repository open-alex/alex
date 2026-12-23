import { t } from "@lingui/core/macro";
import type { DeliveryCheck } from "@/api/client";

export function DeliveryChecklist({ checks }: { checks?: DeliveryCheck[] }) {
  if (!checks?.length) return null;
  const passed = checks.filter((e) => e.passed && !e.missing).length;
  return (
    <details>
      <summary className="cursor-pointer text-[12px] text-[var(--ink-2)]">{t`完成清单 · ${passed}/${checks.length}`}
      </summary>
      <ul className="mt-2 flex flex-col gap-1.5 text-[12px]">
        {checks.map((e, i) => (
          <li key={i} className="[overflow-wrap:anywhere]">
            <b>
              {e.step} · {e.missing ? t`待核验` : e.passed ? t`已满足` : t`未满足`}
            </b>
            <p className="text-[var(--ink-3)]">{e.detail}</p>
          </li>
        ))}
      </ul>
    </details>
  );
}
