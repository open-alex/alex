import { t } from "@lingui/core/macro";
import { useState, type ReactNode } from "react";
import { Button } from "@/components/kit/button";
import { Stack, Text } from "@/components/kit/layout";
import { Code, Panel } from "@/components/kit/parts";

/** 没做完：为什么、接下来怎么办、能按哪几样。原话收着，点开才看。他说过怎么办了，标题前的红点就没有了。 */
export function Failed({ title, next, raw, muted, acts, children, ...hooks }: {
  title: string;
  next?: ReactNode;
  /** 执行器报的原话。 */
  raw?: string;
  muted?: boolean;
  acts?: ReactNode;
  children?: ReactNode;
  [data: `data-${string}`]: string | undefined;
}) {
  const [open, setOpen] = useState(false);
  return (
    <Stack className="kit w-full">
      <Panel title={title} note={next} label={title} tone={muted ? undefined : "bad"} hooks={{ "data-tone": muted ? "muted" : undefined, ...hooks }}
        foot={(acts || raw) && <>{acts}{raw && <Button variant="ghost" aria-expanded={open} onClick={() => setOpen(!open)}>{open ? t`收起` : t`看原因`}</Button>}</>}>
        {(children || (raw && open)) && <Stack className="gap-2">{children}{raw && open && <Code label={t`执行器报的原话`}>{raw}</Code>}</Stack>}
      </Panel>
    </Stack>
  );
}
/** 卡片里的一句小字。 */
export const Small = ({ bad, children }: { bad?: boolean; children: ReactNode }) => <Text block size="xs" tone={bad ? "bad" : "soft"} role={bad ? "alert" : undefined} className="leading-5 break-words">{children}</Text>;
