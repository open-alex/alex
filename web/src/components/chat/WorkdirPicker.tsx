import { t } from "@lingui/core/macro";
import { Check, ChevronDown, Folder, FolderSync, X } from "lucide-react";
import { useRef, useState } from "react";
import { Popover } from "@/components/affect/popover-clean";
import { TextField } from "@/components/affect/text-field-clean";

interface Props {
  cwd: string;
  onCwdChange: (next: string) => void;
  writeIntent: boolean;
  onWriteIntentChange: (next: boolean) => void;
  recentDirs?: string[];
  nodeName?: string;
  /** 这条对话改在它的副本里，不在这个目录里。 */
  inCopy?: boolean;
  /** 没选目录时，它实际从哪里开始。 */
  startedIn?: string;
  disabled?: boolean;
  popoverSide?: "top" | "bottom";
  compact?: boolean;
  onOpenChange?: (open: boolean) => void;
}

/** 地方窄，路径的末尾比开头有用。完整的在提示和弹层里。 */
const brief = (dir: string) => (dir.length > 28 ? "…/" + dir.split("/").filter(Boolean).slice(-2).join("/") : dir);

export function WorkdirPicker({
  cwd,
  onCwdChange,
  writeIntent,
  onWriteIntentChange,
  recentDirs = [],
  nodeName,
  inCopy = false,
  startedIn,
  disabled = false,
  popoverSide = "top",
  compact = false,
  onOpenChange,
}: Props) {
  const [open, setOpen] = useState(false);
  const [customInput, setCustomInput] = useState(cwd);
  const triggerRef = useRef<HTMLButtonElement | null>(null);

  const setPopOpen = (next: boolean) => {
    setOpen(next);
    onOpenChange?.(next);
  };

  const uniqueDirs = Array.from(
    new Set([...(cwd ? [cwd] : []), ...recentDirs].map((d) => d.trim()).filter(Boolean)),
  );
  const labelOf = (path: (dir: string) => string) => inCopy
    ? t`${cwd.split("/").filter(Boolean).pop() ?? cwd} 的副本`
    : cwd === "." ? (startedIn ? t`默认目录 ${path(startedIn)}` : t`默认目录`) : path(cwd);
  const friendlyCwd = labelOf((dir) => dir);
  const displayLabel = friendlyCwd
    ? nodeName && nodeName !== "local"
      ? `${nodeName}:${friendlyCwd}`
      : friendlyCwd
    : t`未绑定目录`;

  const applyCustom = () => {
    const next = customInput.trim();
    onCwdChange(next);
    setPopOpen(false);
  };

  return (
    <div className="relative min-w-0" data-workdir-picker>
      <button
        ref={triggerRef}
        type="button"
        disabled={disabled}
        onClick={() => {
          setCustomInput(cwd);
          setPopOpen(!open);
        }}
        data-workdir-trigger="true"
        aria-haspopup="dialog"
        aria-expanded={open}
        title={inCopy ? t`改在 ${cwd} 的副本里，还没放回去` : cwd ? t`当前工作目录: ${displayLabel}` : t`可以选一个工作目录`}
        className={
          compact
            ? `inline-flex h-5 max-w-[200px] items-center gap-1 md:max-w-[340px] rounded px-1 text-[11px] transition-colors disabled:opacity-45 ${
                open
                  ? "bg-[var(--fill)] text-[var(--ink)]"
                  : cwd
                    ? "text-[var(--ink-3)] hover:bg-[var(--fill)] hover:text-[var(--ink-2)]"
                    : "text-[var(--ink-3)] hover:bg-[var(--fill)] hover:text-[var(--ink-2)]"
              }`
            : `flex h-7 max-w-[180px] items-center gap-1.5 rounded-[7px] px-2 text-[12px] transition-colors disabled:opacity-45 ${
                open
                  ? "bg-[var(--fill-strong)] text-[var(--ink)]"
                  : cwd
                    ? "text-[var(--ink-2)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
                    : "text-[var(--ink-3)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
              }`
        }
      >
        {inCopy ? (
          <FolderSync className="size-3 shrink-0" strokeWidth={1.75} />
        ) : (
          <Folder className="size-3 shrink-0" strokeWidth={1.75} />
        )}
        <span className={`truncate font-mono ${compact ? "text-[11px]" : "text-[11.5px]"}`}>
          {compact ? (labelOf(brief) || t`未绑定目录`) : displayLabel}
        </span>
        {!compact && <ChevronDown className="size-3 shrink-0 opacity-60" strokeWidth={1.75} />}
      </button>

      <Popover
        open={open}
        onClose={() => setPopOpen(false)}
        anchor={triggerRef}
        side={popoverSide}
        align="start"
        width={316}
      >
        <div className="flex flex-col gap-2.5 p-3" data-workdir-popover>
          <div className="border-b border-[var(--hairline)] pb-2">
            <div className="text-[12.5px] font-semibold text-[var(--ink)]">{t`工作目录（可选）`}</div>
            <div className="mt-0.5 text-[11px] text-[var(--ink-3)]">{t`不绑定也可直接对话、查状态或做摘要。`}</div>
          </div>

          <TextField
            value={customInput}
            onChange={(e) => setCustomInput(e.target.value)}
            placeholder={t`输入绝对或 ~/ 路径，回车确认…`}
            aria-label={t`自定义 Workdir 路径`}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                applyCustom();
              }
            }}
          />

          <div className="flex max-h-[190px] flex-col gap-0.5 overflow-y-auto">
            <button
              type="button"
              onClick={() => {
                onCwdChange("");
                setPopOpen(false);
              }}
              className={`flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-[12px] transition-colors ${
                !cwd
                  ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                  : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
              }`}
            >
              <span className="flex min-w-0 items-center gap-1.5">
                <X className="size-3 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                <span className="truncate">{t`未绑定目录（通用对话 / 运维 / 飞书）`}</span>
              </span>
              {!cwd && <Check className="size-3.5 shrink-0" strokeWidth={1.75} />}
            </button>

            {uniqueDirs.map((dir) => {
              const selected = dir === cwd;
              return (
                <button
                  key={dir}
                  type="button"
                  onClick={() => {
                    onCwdChange(dir);
                    setPopOpen(false);
                  }}
                  className={`flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-[12px] transition-colors ${
                    selected
                      ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                      : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                  }`}
                >
                  <span className="flex min-w-0 items-center gap-1.5">
                    <Folder className="size-3 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                    <span className="font-mono text-[11.5px] [overflow-wrap:anywhere]">{dir === "." ? friendlyCwd : dir}</span>
                  </span>
                  {selected && <Check className="size-3.5 shrink-0" strokeWidth={1.75} />}
                </button>
              );
            })}
          </div>

          <label className="flex cursor-pointer items-center gap-2 border-t border-[var(--hairline)] pt-2 text-[11.5px] text-[var(--ink-2)]">
            <input
              type="checkbox"
              checked={writeIntent || inCopy}
              disabled={inCopy}
              onChange={(e) => onWriteIntentChange(e.target.checked)}
              className="size-3.5 shrink-0 accent-[var(--primary)]"
            />
            <span>{inCopy ? t`这条对话已经在副本里改，放回去或丢掉以后才回到这个目录` : t`在副本里改，看过再放回这个目录`}</span>
          </label>
        </div>
      </Popover>
    </div>
  );
}
