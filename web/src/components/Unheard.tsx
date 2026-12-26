import { t } from "@lingui/core/macro";
import { isGoing, whyNot, type Sent } from "@/lib/composer";

export function notSent(it: Sent) {
  const why = whyNot(it);
  return t`没送到：${why}`;
}

/** 还没交出去是在等什么，正在交出去的没有。 */
export const held = (it: Sent, behind: boolean) =>
  it.at === "device" ? t`设备没连上，连上就发，这一页先别关`
    : it.at === "queue" && behind ? t`等前一句有了着落就发`
    : it.waits ? it.waits
    : it.at === "unheard" ? t`没等到回音，不知道送到没有`
    : undefined;
/** 前面还有一句排着的同一件事。 */
export const isBehind = (lost: Sent[], i: number) => lost.slice(0, i).some((other) => isGoing(other) && other.apart === lost[i]!.apart);
