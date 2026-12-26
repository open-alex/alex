import type { ReactNode } from "react";
import { Icon, type IconName } from "@/components/look/Icon";

/** 对话中间的一行小字：停下了、断过、撤回了。没有人在说话。long 是要他读的一段，靠左排。 */
export function Line({ icon, long, children, ...rest }: { icon: IconName; long?: boolean; children: ReactNode; [data: `data-${string}`]: string | undefined }) {
  return (
    <article className="companion-msg is-system" {...rest}>
      <div className={"companion-msg-system-line" + (long ? " hm-told" : "")}><Icon name={icon} className="xs" />{children}</div>
    </article>
  );
}
