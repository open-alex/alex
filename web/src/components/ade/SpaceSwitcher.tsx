import { useEffect, useMemo, useRef, useState } from "react";
import { ChevronDown, Layers, Plus } from "lucide-react";
import type { SpaceDTO } from "../../api/client";
import { formatSpaceNodeSummary, getSpaceToneStyle } from "../../lib/spaces";

interface SpaceSwitcherProps {
  spaces: SpaceDTO[];
  activeSpace: SpaceDTO | undefined;
  totalNodes?: number;
  variant?: "rail" | "pill";
  onSelectSpace: (spaceId: string) => void;
  onOpenCreate: () => void;
  onOpenManage: () => void;
}

export function SpaceSwitcher({
  spaces,
  activeSpace,
  totalNodes,
  variant = "rail",
  onSelectSpace,
  onOpenCreate,
  onOpenManage,
}: SpaceSwitcherProps) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement | null>(null);

  const visibleSpaces = useMemo(
    () => spaces.filter((s) => s.subscription.state !== "hidden"),
    [spaces],
  );
  const hiddenCount = useMemo(
    () => spaces.length - visibleSpaces.length,
    [spaces.length, visibleSpaces.length],
  );

  useEffect(() => {
    if (!open) return;
    const onMouseDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    window.addEventListener("mousedown", onMouseDown);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("mousedown", onMouseDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  const current = activeSpace ?? visibleSpaces[0] ?? spaces[0];
  const tone = getSpaceToneStyle(current?.tone);
  const summary = current ? formatSpaceNodeSummary(current, totalNodes) : "加载中…";

  return (
    <div ref={rootRef} className="relative min-w-0">
      {variant === "pill" ? (
        <button
          type="button"
          aria-expanded={open}
          aria-haspopup="listbox"
          onClick={() => setOpen((v) => !v)}
          className="inline-flex h-7 max-w-[144px] items-center gap-1.5 rounded-full border border-line bg-surface px-2.5 text-[12px] font-semibold text-ink shadow-hairline transition-colors hover:border-line-strong hover:bg-hover"
        >
          <span className={`size-2 shrink-0 rounded-full ${tone.dotClass}`} />
          <span className="truncate">{current?.name || "默认空间"}</span>
          <ChevronDown className="size-3 shrink-0 text-ink-3" />
        </button>
      ) : (
        <button
          type="button"
          aria-expanded={open}
          aria-haspopup="listbox"
          onClick={() => setOpen((v) => !v)}
          className="flex w-full items-center justify-between gap-2 rounded-[9px] border border-line bg-surface px-2.5 py-2 text-left shadow-hairline transition-colors hover:border-line-strong hover:bg-hover/60"
        >
          <span className="flex min-w-0 items-center gap-2">
            <span className={`size-2.5 shrink-0 rounded-full ${tone.dotClass}`} />
            <span className="min-w-0">
              <span className="block truncate text-[13px] font-semibold leading-tight text-ink">
                {current?.name || "默认空间"}
              </span>
              <span className="mt-0.5 block truncate text-[11px] leading-tight text-ink-3">
                {summary}
              </span>
            </span>
          </span>
          <ChevronDown
            className={`size-3.5 shrink-0 text-ink-3 transition-transform ${open ? "rotate-180" : ""}`}
          />
        </button>
      )}

      {open && (
        <div
          role="listbox"
          aria-label="切换隔离空间"
          className={`absolute top-[calc(100%+6px)] left-0 z-50 rounded-[12px] border border-line-strong bg-surface p-1.5 shadow-overlay ${
            variant === "pill" ? "w-[260px]" : "right-0 min-w-[224px]"
          }`}
          style={{ animation: "ade-popover-down 140ms var(--ease-glide) both" }}
        >
          <div className="px-2 py-1 text-[11px] font-medium text-ink-3">
            已关注空间 ({visibleSpaces.length})
          </div>
          <div className="max-h-[240px] space-y-0.5 overflow-y-auto">
            {visibleSpaces.map((sp) => {
              const spTone = getSpaceToneStyle(sp.tone);
              const selected = sp.id === current?.id;
              return (
                <button
                  key={sp.id}
                  type="button"
                  role="option"
                  aria-selected={selected}
                  onClick={() => {
                    setOpen(false);
                    onSelectSpace(sp.id);
                  }}
                  className={`flex w-full items-center justify-between gap-2 rounded-[8px] px-2 py-1.5 text-left text-[13px] transition-colors ${
                    selected
                      ? "bg-hover font-semibold text-ink"
                      : "text-ink-2 hover:bg-hover/70 hover:text-ink"
                  }`}
                >
                  <span className="flex min-w-0 items-center gap-2">
                    <span className={`size-2 shrink-0 rounded-full ${spTone.dotClass}`} />
                    <span className="truncate">{sp.name}</span>
                  </span>
                  <span className="flex shrink-0 items-center gap-1">
                    {sp.subscription.state === "muted" && (
                      <span className="rounded-full border border-line bg-inset px-1.5 py-0.5 text-[10px] font-medium text-ink-3">
                        静音
                      </span>
                    )}
                    {sp.is_default && (
                      <span
                        className={`rounded-full px-1.5 py-0.5 text-[10px] font-semibold ${spTone.pillClass}`}
                      >
                        默认
                      </span>
                    )}
                  </span>
                </button>
              );
            })}
            {visibleSpaces.length === 0 && (
              <div className="px-2 py-3 text-center text-[12px] text-ink-3">暂无关注中的空间</div>
            )}
          </div>
          <div className="my-1.5 h-px bg-line" />
          <button
            type="button"
            onClick={() => {
              setOpen(false);
              onOpenCreate();
            }}
            className="flex w-full items-center gap-2 rounded-[8px] px-2 py-1.5 text-left text-[12.5px] text-ink-2 transition-colors hover:bg-hover hover:text-ink"
          >
            <Plus className="size-3.5 text-ink-3" />
            <span>新建空间…</span>
          </button>
          <button
            type="button"
            onClick={() => {
              setOpen(false);
              onOpenManage();
            }}
            className="flex w-full items-center gap-2 rounded-[8px] px-2 py-1.5 text-left text-[12.5px] text-ink-2 transition-colors hover:bg-hover hover:text-ink"
          >
            <Layers className="size-3.5 text-ink-3" />
            <span className="truncate">
              管理全部空间{hiddenCount > 0 ? `（含 ${hiddenCount} 个隐藏）` : ""}
            </span>
          </button>
        </div>
      )}
    </div>
  );
}
