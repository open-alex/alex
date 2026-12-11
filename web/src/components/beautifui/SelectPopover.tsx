import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Check, ChevronDown, Search } from "lucide-react";
import GlideMenu from "./GlideMenu";

export type SelectDotTone = "ok" | "warn" | "off" | "bad";

export interface SelectOption {
  value: string;
  label: string;
  triggerLabel?: string;
  subtitle?: string;
  keywords?: string;
  mono?: boolean;
  dot?: SelectDotTone;
  right?: ReactNode;
  disabled?: boolean;
}

export interface SelectPopoverProps {
  value: string;
  options: SelectOption[];
  onChange: (value: string) => void;
  placeholder?: string;
  searchable?: boolean;
  searchPlaceholder?: string;
  footer?: ReactNode;
  disabled?: boolean;
  align?: "left" | "right";
  className?: string;
  menuClassName?: string;
  ariaLabel?: string;
}

const DOT_CLASS: Record<SelectDotTone, string> = {
  ok: "bg-green",
  warn: "bg-orange",
  off: "bg-ink-3/60",
  bad: "bg-red",
};

/** Custom accessible popover dropdown replacing native HTML <select>. */
export function SelectPopover({
  value,
  options,
  onChange,
  placeholder = "请选择…",
  searchable = false,
  searchPlaceholder = "搜索…",
  footer,
  disabled = false,
  align = "left",
  className = "",
  menuClassName = "",
  ariaLabel,
}: SelectPopoverProps) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const containerRef = useRef<HTMLDivElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);

  const selected = useMemo(
    () => options.find((o) => o.value === value) ?? null,
    [options, value],
  );

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return options;
    return options.filter((o) =>
      `${o.label} ${o.subtitle ?? ""} ${o.keywords ?? ""}`.toLowerCase().includes(q),
    );
  }, [options, query]);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (e: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setOpen(false);
        setQuery("");
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.stopPropagation();
        setOpen(false);
        setQuery("");
      }
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  useEffect(() => {
    if (open && searchable) {
      window.setTimeout(() => searchRef.current?.focus(), 15);
    }
  }, [open, searchable]);

  return (
    <div ref={containerRef} className={`relative w-full ${className}`}>
      <button
        type="button"
        disabled={disabled}
        aria-label={ariaLabel}
        aria-haspopup="listbox"
        aria-expanded={open}
        onClick={() => {
          if (disabled) return;
          setOpen((v) => {
            if (v) setQuery("");
            return !v;
          });
        }}
        className={`flex min-h-[36px] w-full items-center justify-between gap-2 rounded-[9px] border px-2.5 py-1.5 text-left text-[12.5px] transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${
          open
            ? "border-accent bg-inset text-ink"
            : "border-line-strong bg-inset text-ink hover:bg-hover"
        }`}
      >
        <span className="flex min-w-0 flex-1 items-center gap-2">
          {selected?.dot && (
            <span className={`size-1.5 shrink-0 rounded-full ${DOT_CLASS[selected.dot]}`} />
          )}
          <span
            className={`truncate ${selected?.mono ? "font-mono text-[12px]" : ""} ${
              selected ? "text-ink" : "text-ink-3"
            }`}
          >
            {selected ? selected.triggerLabel || selected.label : placeholder}
          </span>
        </span>
        <ChevronDown
          className={`size-3.5 shrink-0 text-ink-3 transition-transform duration-150 ${
            open ? "rotate-180" : ""
          }`}
        />
      </button>

      {open && (
        <div
          role="listbox"
          className={`absolute top-[calc(100%+5px)] z-50 flex max-h-[310px] min-w-[230px] flex-col overflow-hidden rounded-[11px] border border-line-strong bg-surface shadow-overlay ${
            align === "right" ? "right-0" : "left-0 right-0"
          } ${menuClassName}`}
        >
          {searchable && (
            <div className="border-b border-line bg-page p-2">
              <div className="relative flex items-center">
                <Search className="pointer-events-none absolute left-2.5 size-3.5 text-ink-3" />
                <input
                  ref={searchRef}
                  type="text"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  placeholder={searchPlaceholder}
                  className="h-[30px] w-full rounded-[7px] border border-line-strong bg-surface pr-2.5 pl-8 text-[12px] text-ink outline-none placeholder:text-ink-3 focus:border-accent"
                />
              </div>
            </div>
          )}

          <div className="overflow-y-auto p-1">
            {filtered.length === 0 ? (
              <div className="px-3 py-4 text-center text-[12px] text-ink-3">无匹配项</div>
            ) : (
              <GlideMenu>
                <div className="flex flex-col gap-0.5">
                  {filtered.map((opt) => {
                    const isSelected = opt.value === value;
                    return (
                      <button
                        key={opt.value}
                        type="button"
                        role="option"
                        aria-selected={isSelected}
                        disabled={opt.disabled}
                        data-menu-row
                        onClick={() => {
                          if (opt.disabled) return;
                          setOpen(false);
                          setQuery("");
                          onChange(opt.value);
                        }}
                        className={`relative z-10 flex w-full flex-col gap-0.5 rounded-[7px] px-2.5 py-2 text-left transition-colors disabled:opacity-45 ${
                          isSelected ? "bg-accent-tint/70 text-ink" : "text-ink"
                        }`}
                      >
                        <span className="flex items-center justify-between gap-2">
                          <span className="flex min-w-0 items-center gap-1.5">
                            {opt.dot && (
                              <span className={`size-1.5 shrink-0 rounded-full ${DOT_CLASS[opt.dot]}`} />
                            )}
                            <span
                              className={`truncate text-[12.5px] ${
                                opt.mono ? "font-mono text-[12px]" : ""
                              } ${isSelected ? "font-semibold" : "font-medium"}`}
                            >
                              {opt.label}
                            </span>
                          </span>
                          <span className="flex shrink-0 items-center gap-1.5">
                            {opt.right}
                            {isSelected && <Check className="size-3.5 text-accent" />}
                          </span>
                        </span>
                        {opt.subtitle && (
                          <span className="line-clamp-2 text-[11px] leading-snug text-ink-3">
                            {opt.subtitle}
                          </span>
                        )}
                      </button>
                    );
                  })}
                </div>
              </GlideMenu>
            )}
          </div>

          {footer && (
            <div className="border-t border-line bg-page px-2.5 py-1.5 text-[11px] text-ink-3">
              {footer}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
