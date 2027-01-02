import { t } from "@lingui/core/macro";
import { ArrowUpRight, LoaderCircle } from "lucide-react";
import type { ComponentProps, ReactNode } from "react";
import { Link } from "wouter";
import { cn } from "cn";
import { Button as Base } from "@/components/ui/button";

/** Turning while something is on its way. With a label it is announced; next to words that say so already it stays silent. */
export const Spinner = ({ label, className }: { label?: string; className?: string }) =>
  <LoaderCircle className={cn("size-3.5 animate-spin text-current opacity-70 motion-reduce:animate-none", className)} {...(label ? { role: "status", "aria-label": label } : { "aria-hidden": true })} />;

export type ButtonProps = Omit<ComponentProps<typeof Base>, "variant" | "size"> & {
  /** primary: filled, at most one to a block · secondary: a fine edge · ghost: words only · destructive: deletes something */
  variant?: "primary" | "secondary" | "ghost" | "destructive";
  /** xs 24 · sm 28 · md 32 high */
  size?: "xs" | "sm" | "md";
  /** On its way: shows it, and takes no more clicks. */
  loading?: boolean;
  icon?: ReactNode;
};
const VARIANT = { primary: "default", secondary: "outline", ghost: "ghost", destructive: "destructive" } as const;
const SIZE = { xs: "xs", sm: "sm", md: "default" } as const;
export function Button({ variant = "secondary", size = "sm", loading, icon, children, onClick, type = "button", ...rest }: ButtonProps) {
  return (
    <Base type={type} variant={VARIANT[variant]} size={SIZE[size]} aria-busy={loading || undefined} aria-disabled={loading || undefined}
      onClick={(e) => loading ? e.preventDefault() : onClick?.(e)} {...rest}>
      {loading ? <Spinner /> : icon}{children}
    </Base>
  );
}

/** Only an icon. What it does is its label, read out and shown on hover. */
export function IconButton({ label, icon, size = "sm", variant = "ghost", pressed, loading, title = label, hooks, ...rest }: Omit<ButtonProps, "children"> & { label: string; pressed?: boolean; hooks?: { [data: `data-${string}`]: string | undefined } }) {
  return (
    <Base type="button" variant={VARIANT[variant]} size={size === "xs" ? "icon-xs" : size === "sm" ? "icon-sm" : "icon"} aria-label={label} title={title} aria-pressed={pressed} aria-busy={loading || undefined} {...hooks} {...rest}>
      {loading ? <Spinner /> : icon}
    </Base>
  );
}

/** What could not be read, and the way to try again. */
export const Retry = ({ onClick, loading }: { onClick: () => void; loading?: boolean }) => <Button onClick={onClick} loading={loading}>{t`重试`}</Button>;

/** Words within words that lead somewhere. In a row it stands above the press of the whole row. */
export const Jump = ({ to, children, className, ...rest }: { to: string; children: ReactNode; className?: string; title?: string; onClick?: () => void; [data: `data-${string}`]: string | undefined }) => (
  <Link href={to} className={cn("relative z-10 text-inherit underline decoration-foreground/25 underline-offset-[3px] outline-none hover:text-foreground hover:decoration-foreground/60 focus-visible:rounded-sm focus-visible:ring-2 focus-visible:ring-ring", className)} {...rest}>{children}</Link>
);
/** A button that only goes to another page: a link, so it can be opened in a new tab. */
export const Go = ({ to, children, variant = "ghost", size = "sm", icon, className, onClick }: { to: string; onClick?: () => void; children: ReactNode; variant?: ButtonProps["variant"]; size?: ButtonProps["size"]; icon?: ReactNode; className?: string }) =>
  <Base asChild variant={VARIANT[variant]} size={SIZE[size]} className={cn("no-underline", className)}><Link href={to} onClick={onClick}>{icon}{children}</Link></Base>;
/** Only an arrow, at the end of a row that itself unfolds: the row stays, and this goes there. */
export const GoThere = ({ to, label }: { to: string; label: string }) =>
  <Base asChild variant="ghost" size="icon-sm" className="-my-1 text-muted-foreground no-underline max-md:-my-2 max-md:size-10"><Link href={to} aria-label={label} title={label}><ArrowUpRight /></Link></Base>;
/** The same for an address outside Alex. It opens beside it. */
export const Away = ({ href, children, variant = "secondary", size = "sm" }: { href: string; children: ReactNode; variant?: ButtonProps["variant"]; size?: ButtonProps["size"] }) =>
  <Base asChild variant={VARIANT[variant]} size={SIZE[size]} className="no-underline"><a href={href} target="_blank" rel="noopener noreferrer">{children}<ArrowUpRight /></a></Base>;
