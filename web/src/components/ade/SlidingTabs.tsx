import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { cn } from "../../lib/utils";

export interface SlidingTabItem<T extends string> {
  id: T;
  label: ReactNode;
  icon?: ReactNode;
  badge?: ReactNode;
}

interface SlidingTabsProps<T extends string> {
  items: readonly SlidingTabItem<T>[];
  value: T;
  onChange: (next: T) => void;
  variant?: "pill" | "underline" | "segmented";
  className?: string;
  ariaLabel?: string;
}

/**
 * Shared-element sliding indicator tabs using ResizeObserver + GPU transform.
 * Zero flash on first mount; smooth spring glide on every subsequent switch.
 */
export function SlidingTabs<T extends string>({
  items,
  value,
  onChange,
  variant = "pill",
  className,
  ariaLabel,
}: SlidingTabsProps<T>) {
  const containerRef = useRef<HTMLDivElement>(null);
  const buttonRefs = useRef<Map<string, HTMLButtonElement>>(new Map());
  const [indicator, setIndicator] = useState<{ left: number; width: number } | null>(null);
  const [ready, setReady] = useState(false);

  useLayoutEffect(() => {
    const container = containerRef.current;
    const activeBtn = buttonRefs.current.get(value);
    if (!container || !activeBtn) return;

    const measure = () => {
      setIndicator({
        left: activeBtn.offsetLeft,
        width: activeBtn.offsetWidth,
      });
    };

    measure();
    const raf = window.requestAnimationFrame(() => setReady(true));

    const ro = new ResizeObserver(measure);
    ro.observe(container);
    ro.observe(activeBtn);
    return () => {
      window.cancelAnimationFrame(raf);
      ro.disconnect();
    };
  }, [value, items]);

  const indicatorTransition = ready
    ? "transform 240ms cubic-bezier(0.23, 1, 0.32, 1), width 240ms cubic-bezier(0.23, 1, 0.32, 1), opacity 160ms ease"
    : "none";

  return (
    <div
      ref={containerRef}
      role="tablist"
      aria-label={ariaLabel}
      className={cn(
        "relative inline-flex items-center",
        variant === "pill" && "gap-0.5",
        variant === "segmented" && "gap-0.5 rounded-full bg-inset p-0.5 shadow-hairline",
        variant === "underline" && "gap-5",
        className,
      )}
    >
      {indicator && (
        <span
          aria-hidden
          className={cn(
            "pointer-events-none absolute",
            variant === "pill" &&
              "top-0 bottom-0 rounded-[7px] bg-hover shadow-[inset_0_1px_0_rgba(255,255,255,0.06)]",
            variant === "segmented" &&
              "top-0.5 bottom-0.5 rounded-full bg-surface shadow-btn dark:bg-hover-2",
            variant === "underline" && "-bottom-px h-[2px] rounded-full bg-ink",
          )}
          style={{
            left: 0,
            width: indicator.width,
            transform: `translateX(${indicator.left}px)`,
            transition: indicatorTransition,
          }}
        />
      )}

      {items.map((item) => {
        const active = item.id === value;
        return (
          <button
            key={item.id}
            ref={(el) => {
              if (el) buttonRefs.current.set(item.id, el);
              else buttonRefs.current.delete(item.id);
            }}
            type="button"
            role="tab"
            aria-selected={active}
            onClick={() => onChange(item.id)}
            className={cn(
              "relative z-10 inline-flex items-center justify-center whitespace-nowrap transition-colors duration-150 select-none",
              variant === "pill" &&
                "h-7 gap-1.5 rounded-[7px] px-2 text-[12px]",
              variant === "pill" &&
                (active ? "font-medium text-ink" : "text-ink-3 hover:text-ink"),
              variant === "segmented" &&
                "h-5.5 gap-1 rounded-full px-2.5 text-[11px] font-medium",
              variant === "segmented" &&
                (active ? "text-ink" : "text-ink-3 hover:text-ink"),
              variant === "underline" &&
                "h-9 gap-1.5 text-[12.5px] font-medium",
              variant === "underline" &&
                (active ? "text-ink" : "text-ink-3 hover:text-ink"),
            )}
          >
            {item.icon}
            <span>{item.label}</span>
            {item.badge}
          </button>
        );
      })}
    </div>
  );
}
