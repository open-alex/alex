import { t } from "@lingui/core/macro";
import { Children, useState, type ReactNode } from "react";
import { useLocation } from "wouter";
import { Button } from "@/components/kit/button";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Code, Panel } from "@/components/kit/parts";
import { openHere } from "@/lib/openHere";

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
  const more = Children.toArray(children).length > 0;
  const why = raw && <Button variant="ghost" aria-expanded={open} onClick={() => setOpen(!open)}>{open ? t`收起` : t`看原因`}</Button>, told = raw && open && <Code label={t`执行器报的原话`}>{raw}</Code>;
  // Nothing is left to do about it: one line, out of the way of what came after.
  if (muted && !acts && !next && !more)
    return (
      <Stack as="section" aria-label={title} className="kit w-full gap-1" data-tone="muted" {...hooks}>
        <Flex><Text size="xs" tone="soft" className="min-w-0">{title}</Text>{why}</Flex>{told}
      </Stack>
    );
  return (
    <Stack className="kit w-full">
      <Panel title={title} note={next} label={title} tone={muted ? undefined : "bad"} hooks={{ "data-tone": muted ? "muted" : undefined, ...hooks }}
        act={why} foot={acts}>
        {(more || (raw && open)) && <Stack className="gap-2">{children}{told}</Stack>}
      </Panel>
    </Stack>
  );
}
/** 登录失效了：到那台设备的命令行里登录，不用走过去。 */
export function SignInThere({ thread }: { thread: string }) {
  const [pathname, navigate] = useLocation();
  return <Button variant="primary" title={t`打开那台设备的命令行`} onClick={() => {
    if (pathname !== "/c/" + thread) navigate("/c/" + thread);
    openHere(thread, "shell");
  }}>{t`去登录`}</Button>;
}
/** 卡片里的一句小字。 */
export const Small = ({ bad, children }: { bad?: boolean; children: ReactNode }) => <Text block size="xs" tone={bad ? "bad" : "soft"} role={bad ? "alert" : undefined} className="leading-5 break-words">{children}</Text>;
