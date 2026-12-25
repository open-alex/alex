import { t } from "@lingui/core/macro";
import { Check, ChevronDown, Folder, FolderSync, X } from "lucide-react";
import { useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "@/api/client";
import { Popover } from "@/components/affect/popover-clean";
import { TextField } from "@/components/affect/text-field-clean";

interface Props {
  cwd: string;
  /** 没绑目录的对话，设备把它的文件放在哪。 */
  workDir?: string;
  /** device is where the directory is, if it was picked from the list. */
  onCwdChange: (next: string, device?: string) => void;
  writeIntent: boolean;
  onWriteIntentChange: (next: boolean) => void;
  /** Where it is done. A conversation stays there, a new one can still be started elsewhere. */
  nodeName?: string;
  settled?: boolean;
  /** 这条对话改在它的副本里，不在这个目录里。 */
  inCopy?: boolean;
  disabled?: boolean;
  popoverSide?: "top" | "bottom";
  compact?: boolean;
  onOpenChange?: (open: boolean) => void;
}

/** 地方窄，路径的末尾比开头有用。完整的在提示和弹层里。 */
const brief = (dir: string) => (dir.length > 28 ? "…/" + dir.split("/").filter(Boolean).slice(-2).join("/") : dir);

function Choice({ dir, device, selected, onPick }: { dir: string; device?: string; selected: boolean; onPick: () => void }) {
  return (
    <button
      type="button"
      title={dir}
      onClick={onPick}
      className={`flex w-full items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-[12px] transition-colors pointer-coarse:py-2.5 ${
        selected ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]" : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
      }`}
    >
      <Folder className="size-3 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
      <span className="shrink-0">{dir.split("/").at(-1) || dir}</span>
      <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-[var(--ink-3)] [direction:rtl]">
        <bdi>{dir}</bdi>
      </span>
      {device && <span className="shrink-0 text-[11px] text-[var(--ink-3)]">{device}</span>}
      {selected && <Check className="size-3.5 shrink-0" strokeWidth={1.75} />}
    </button>
  );
}

/** 能选的目录：最近用过的和已知的仓库，按写着的字筛。 */
export function useDirs({ open, cwd, path, settled, nodeName, typed: input }: { open: boolean; cwd: string; path: string; settled: boolean; nodeName?: string; typed: string }) {
  const threads = useQuery({ queryKey: ["threads"], queryFn: api.threads, enabled: open }).data ?? [];
  const map = useQuery({ queryKey: ["repositoryMap"], queryFn: api.repositoryMap, enabled: open, retry: false }).data;
  const dirs = [
    ...threads.map(({ latest_session: s }) => ({ from: "used", dir: s?.cwd ?? "", device: s?.node_name ?? "" })),
    ...(map?.Groups ?? []).flatMap((g) => (g.Locations ?? []).map((l) => ({ from: "known", dir: l.Path, device: l.Name }))),
  ].filter((d, i, all) => d.dir && d.dir !== "." && (!settled || d.device === nodeName) && all.findIndex((o) => o.dir === d.dir && o.device === d.device) === i);
  const devices = new Set(dirs.map((d) => d.device)).size;
  // What is typed narrows the list down, too.
  const typed = input === path ? "" : input.trim().toLowerCase();
  const found = dirs.filter((d) => d.dir.toLowerCase().includes(typed));
  const isPicked = (d: { dir: string; device: string }) => d.dir === cwd && (devices === 1 || d.device === nodeName);
  return { dirs, found, isPicked, several: devices > 1 };
}

export function WorkdirPicker({
  cwd,
  workDir,
  onCwdChange,
  writeIntent,
  onWriteIntentChange,
  nodeName,
  settled = false,
  inCopy = false,
  disabled = false,
  popoverSide = "top",
  compact = false,
  onOpenChange,
}: Props) {
  const [open, setOpen] = useState(false);
  // "." is what a conversation without a directory of its own is stored with.
  const path = cwd === "." ? "" : cwd;
  const [customInput, setCustomInput] = useState(path);
  const triggerRef = useRef<HTMLButtonElement | null>(null);

  const setPopOpen = (next: boolean) => {
    setOpen(next);
    onOpenChange?.(next);
  };

  const { dirs, found, isPicked, several } = useDirs({ open, cwd, path, settled, nodeName, typed: customInput });
  const labelOf = (show: (dir: string) => string) =>
    !path ? t`未绑定目录` : inCopy ? t`${path.split("/").filter(Boolean).pop() ?? path} 的副本` : show(path);
  const label = labelOf((dir) => dir);
  const displayLabel = path && nodeName && nodeName !== "local" ? `${nodeName}:${label}` : label;

  const applyCustom = () => {
    const next = customInput.trim();
    if (next !== path) onCwdChange(next);
    setPopOpen(false);
  };

  return (
    <div className="relative min-w-0" data-workdir-picker>
      <button
        ref={triggerRef}
        type="button"
        disabled={disabled}
        onClick={() => {
          setCustomInput(path);
          setPopOpen(!open);
        }}
        data-workdir-trigger="true"
        aria-haspopup="dialog"
        aria-expanded={open}
        title={inCopy ? t`改在 ${cwd} 的副本里，还没放回去` : path || workDir ? t`当前工作目录: ${workDir || displayLabel}` : t`选它在哪个目录里做`}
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
          {compact ? labelOf(brief) : displayLabel}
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
            {workDir ? (
              <div data-work-dir className="mt-0.5 text-[11px] text-[var(--ink-3)]">
                {t`这条对话的文件放在：`}
                <span className="font-mono text-[var(--ink-2)] select-all [overflow-wrap:anywhere]">{workDir}</span>
              </div>
            ) : (
              <div className="mt-0.5 text-[11px] text-[var(--ink-3)]">{t`不绑定也可直接对话、查状态或做摘要。`}</div>
            )}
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

          <div className="flex max-h-[260px] flex-col gap-0.5 overflow-y-auto">
            <button
              type="button"
              onClick={() => {
                if (path) onCwdChange("");
                setPopOpen(false);
              }}
              className={`flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-[12px] transition-colors ${
                !path
                  ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                  : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
              }`}
            >
              <span className="flex min-w-0 items-center gap-1.5">
                <X className="size-3 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                <span className="truncate">{t`不绑定目录`}</span>
              </span>
              {!path && <Check className="size-3.5 shrink-0" strokeWidth={1.75} />}
            </button>

            {path && !dirs.some(isPicked) && <Choice dir={path} selected onPick={() => setPopOpen(false)} />}
            {([["used", t`最近用过`], ["known", t`已知仓库`]] as const).map(([from, title]) => {
              const list = found.filter((d) => d.from === from).slice(0, from === "used" ? 5 : 40);
              return list.length > 0 && (
                <div key={from} role="group" aria-label={title}>
                  <div className="px-2 pt-2 pb-1 text-[11px] text-[var(--ink-3)]">{title}</div>
                  {list.map((d) => (
                    <Choice key={d.device + d.dir} {...d} device={several ? d.device : ""} selected={isPicked(d)}
                      onPick={() => {
                        onCwdChange(d.dir, d.device);
                        setPopOpen(false);
                      }}
                    />
                  ))}
                </div>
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
