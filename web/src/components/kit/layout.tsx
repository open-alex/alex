import type { ComponentPropsWithRef, ElementType, ReactNode } from "react";
import { cn } from "cn";

/* Boxes and words. Pages put components together from here, from the other files of the kit and from components/ui. */
type Box = Omit<ComponentPropsWithRef<"div">, "ref"> & { as?: ElementType; wrap?: boolean; ref?: React.Ref<HTMLElement>; [data: `data-${string}`]: unknown };
const box = (base: string) => function LayoutBox({ as: Tag = "div", className, wrap, ...rest }: Box) {
  return <Tag className={cn(base, wrap && "flex-wrap", className)} {...rest} />;
};
export const Stack = box("flex min-w-0 flex-col");
export const Flex = box("flex min-w-0 items-center gap-2");
export const Grid = box("grid min-w-0 gap-3");
/** Pushes what follows to the far edge. */
export const Grow = () => <span className="flex-1" />;

const TONE = { ink: "text-foreground", soft: "text-muted-foreground", faint: "text-faint", warn: "text-warn", ok: "text-ok", bad: "text-bad", live: "text-live" } as const;
const SIZE = { xs: "text-xs", sm: "text-sm", base: "text-[15px] leading-[26px]" } as const;
type Words = Omit<ComponentPropsWithRef<"span">, "ref"> & {
  tone?: keyof typeof TONE; size?: keyof typeof SIZE; strong?: boolean; clip?: boolean; mono?: boolean; block?: boolean; [data: `data-${string}`]: unknown;
};
export function Text({ tone = "ink", size = "sm", strong, clip, mono, block, className, ...rest }: Words) {
  const Tag = block ? "p" : "span";
  return <Tag className={cn("min-w-0", TONE[tone], SIZE[size], strong && "font-medium", clip && "truncate", mono && "font-mono text-xs", className)} {...rest} />;
}
export function Title({ level = 2, className, children, id }: { level?: 1 | 2 | 3 | 4; className?: string; id?: string; children: ReactNode }) {
  const Tag = `h${level}` as ElementType;
  return <Tag id={id} className={cn("text-sm font-semibold text-balance", className)}>{children}</Tag>;
}
/** A paragraph that is meant to be read. */
export const Prose = ({ children }: { children: ReactNode }) => <p className="max-w-[68ch] text-sm leading-6 text-foreground/90">{children}</p>;
