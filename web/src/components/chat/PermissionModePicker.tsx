import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { AlertTriangle, Check, ChevronDown, Shield, ShieldAlert, X } from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { useMemo, useRef, useState } from "react";
import { api, type HarnessCapabilityMatrix, type PermissionMode } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Popover } from "@/components/affect/popover-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";

const PERM_OPTIONS: Array<{
  id: PermissionMode;
  title: string;
  desc: string;
  danger?: boolean;
}> = [
  {
    id: "default",
    title: t`默认询问`,
    desc: t`写入、删除与命令执行前需人工确认`,
  },
  {
    id: "accept_edits",
    title: t`自动编辑`,
    desc: t`自动接受工作区文件修改，运行命令仍需确认`,
  },
  {
    id: "plan",
    title: t`只读规划`,
    desc: t`仅允许读取文件与检索，禁止写入或执行变更命令`,
  },
  {
    id: "bypass",
    title: t`完全放行`,
    desc: t`跳过所有确认直接执行，仅建议在隔离工作树内使用`,
    danger: true,
  },
];

function matchHarnessMatrix(
  capabilities: HarnessCapabilityMatrix[] | undefined,
  harness?: string,
): HarnessCapabilityMatrix | undefined {
  if (!capabilities || capabilities.length === 0 || !harness) return undefined;
  const low = harness.toLowerCase();
  return capabilities.find((c) => {
    const k = c.harness.toLowerCase();
    if (k === low) return true;
    if ((low === "claude" || low === "cc") && (k === "claude" || k === "cc")) return true;
    if ((low === "antigravity" || low === "agy") && (k === "antigravity" || k === "agy")) return true;
    return false;
  });
}

function shortHarnessName(harness: string): string {
  const low = harness.toLowerCase();
  if (low === "cc" || low === "claude") return "claude";
  if (low === "agy" || low === "antigravity") return "agy";
  return low;
}

interface PickerProps {
  value: PermissionMode;
  onChange: (next: PermissionMode) => void;
  /** See whoRuns. */
  runs: { harness?: string; limits: string[] };
  disabled?: boolean;
  popoverSide?: "top" | "bottom";
  onOpenChange?: (open: boolean) => void;
}

export function PermissionModePicker({
  value,
  onChange,
  runs: { harness: activeHarness, limits },
  disabled = false,
  popoverSide = "top",
  onOpenChange,
}: PickerProps) {
  const { data: capabilities } = useQuery({ queryKey: ["capabilities"], queryFn: api.capabilities, staleTime: 60_000 });
  const [open, setOpen] = useState(false);
  const triggerRef = useRef<HTMLButtonElement | null>(null);

  const setPopOpen = (next: boolean) => {
    setOpen(next);
    onOpenChange?.(next);
  };

  const activeMatrix = useMemo(
    () => matchHarnessMatrix(capabilities, activeHarness),
    [capabilities, activeHarness],
  );

  const selectedOption = PERM_OPTIONS.find((o) => o.id === value) ?? PERM_OPTIONS[0];
  const activeTranslation = useMemo(
    () => activeMatrix?.permissions.find((p) => p.canonical === value),
    [activeMatrix, value],
  );

  const isBypass = value === "bypass";
  const isPlan = value === "plan";
  const isDegraded = Boolean(activeTranslation?.degraded);

  return (
    <div className="relative min-w-0" data-perm-picker>
      <button
        ref={triggerRef}
        type="button"
        disabled={disabled}
        onClick={() => setPopOpen(!open)}
        data-perm-trigger="true"
        aria-haspopup="dialog"
        aria-expanded={open}
        title={
          isDegraded && activeTranslation?.note
            ? t`${selectedOption.title}（${activeMatrix?.label ?? activeHarness ?? ""} 降级：${activeTranslation.note}）`
            : t`权限模式：${selectedOption.title}`
        }
        className={`flex h-7 items-center gap-1.5 rounded-[7px] px-2 text-[12px] transition-colors disabled:opacity-45 ${
          isBypass
            ? "bg-[var(--danger-soft)] font-medium text-[var(--danger-fg)]"
            : isPlan
              ? "bg-[var(--attention-soft)] text-[var(--attention-fg)]"
              : open
                ? "bg-[var(--fill-strong)] text-[var(--ink)]"
                : "text-[var(--ink-2)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
        }`}
      >
        {isBypass ? (
          <ShieldAlert className="size-3.5 shrink-0" strokeWidth={1.75} />
        ) : (
          <Shield className="size-3.5 shrink-0" strokeWidth={1.75} />
        )}
        <span className="truncate whitespace-nowrap text-[12px]">{selectedOption.title}</span>
        {isDegraded && (
          <span
            aria-label={t`当前执行器存在降级`}
            className="size-1.5 shrink-0 rounded-full bg-[var(--attention)]"
          />
        )}
        <ChevronDown className="size-3 shrink-0 opacity-60" strokeWidth={1.75} />
      </button>

      <Popover
        open={open}
        onClose={() => setPopOpen(false)}
        anchor={triggerRef}
        side={popoverSide}
        align="start"
        width={336}
      >
        <div className="flex flex-col gap-2 p-3" data-perm-popover>
          <div className="flex items-center justify-between gap-2 border-b border-[var(--hairline)] pb-2">
            <div>
              <div className="text-[12.5px] font-semibold text-[var(--ink)]">{t`权限模式`}</div>
              <div className="mt-0.5 text-[11px] text-[var(--ink-3)]">{t`仅对当前会话后续发送生效`}</div>
            </div>
            {activeHarness && (
              <div className="inline-flex shrink-0 items-center gap-1.5 rounded-md bg-[var(--fill)] px-2 py-1 text-[11px] text-[var(--ink-2)]">
                <ExecutorLogo executor={activeHarness} size="xs" variant="glyph" />
                <span>{activeMatrix?.label || HARNESS_DISPLAY[activeHarness]?.label || activeHarness}</span>
              </div>
            )}
          </div>

          {/* Antigravity's notes are with the modes they are about. */}
          {activeHarness !== "agy" && limits.map((text) => (
            <div key={text} className="flex items-start gap-1 text-[11px] leading-snug text-[var(--attention-fg)] [overflow-wrap:anywhere]">
              <AlertTriangle className="mt-[2px] size-3 shrink-0" strokeWidth={1.75} />
              <span>{text}</span>
            </div>
          ))}

          <div className="flex flex-col gap-1">
            {PERM_OPTIONS.map((opt) => {
              const selected = opt.id === value;
              const currentTrans = activeMatrix?.permissions.find((p) => p.canonical === opt.id);
              const crossSummary =
                !activeMatrix && capabilities && capabilities.length > 0
                  ? capabilities
                      .slice(0, 3)
                      .map((c) => {
                        const t = c.permissions.find((p) => p.canonical === opt.id);
                        return t ? `${shortHarnessName(c.harness)}: ${t.native_mode || "—"}` : null;
                      })
                      .filter(Boolean)
                      .join(" · ")
                  : "";

              return (
                <button
                  key={opt.id}
                  type="button"
                  data-perm-option={opt.id}
                  onClick={() => {
                    onChange(opt.id);
                    setPopOpen(false);
                  }}
                  className={`flex w-full items-start justify-between gap-2 rounded-lg px-2.5 py-2 text-left transition-colors ${
                    selected ? "bg-[var(--fill-strong)]" : "hover:bg-[var(--fill)]"
                  }`}
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span
                        className={`text-[12.5px] font-medium ${
                          opt.danger ? "text-[var(--danger-fg)]" : "text-[var(--ink)]"
                        }`}
                      >
                        {opt.title}
                      </span>
                      {currentTrans?.native_mode && (
                        <span className="rounded bg-[var(--fill)] px-1.5 py-[1px] font-mono text-[10.5px] text-[var(--ink-2)]">
                          {currentTrans.native_mode}
                        </span>
                      )}
                      {currentTrans?.degraded && (
                        <span className="rounded bg-[var(--attention-soft)] px-1.5 py-[1px] text-[10.5px] font-medium text-[var(--attention-fg)]">{t({ message: "降级", context: "权限" })}</span>
                      )}
                    </div>
                    <div className="mt-0.5 text-[11px] leading-snug text-[var(--ink-3)]">{opt.desc}</div>
                    {currentTrans?.degraded && currentTrans.note && (
                      <div className="mt-1 flex items-start gap-1 text-[10.5px] leading-snug text-[var(--attention-fg)]">
                        <AlertTriangle className="mt-[2px] size-3 shrink-0" strokeWidth={1.75} />
                        <span>{currentTrans.note}</span>
                      </div>
                    )}
                    {!currentTrans?.degraded && !activeMatrix && crossSummary && (
                      <div className="mt-1 font-mono text-[10.5px] text-[var(--ink-3)]">
                        {crossSummary}
                      </div>
                    )}
                  </div>
                  {selected && (
                    <Check className="mt-0.5 size-3.5 shrink-0 text-[var(--ink)]" strokeWidth={1.75} />
                  )}
                </button>
              );
            })}
          </div>
        </div>
      </Popover>
    </div>
  );
}

export function BypassRiskBanner({
  onReset,
  onDismiss,
}: {
  onReset: () => void;
  onDismiss?: () => void;
}) {
  return (
    <div
      role="alert"
      data-bypass-banner
      className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-1.5 text-[12px] text-[var(--danger-fg)]"
    >
      <div className="flex min-w-0 flex-1 items-center gap-2">
        <AlertTriangle className="size-3.5 shrink-0" strokeWidth={1.75} />
        <span className="min-w-0 leading-snug"><Trans>
          <strong>完全放行已启用：</strong>本会话将跳过审批直接执行命令与文件写入，建议仅在隔离工作树内使用。
        </Trans></span>
      </div>
      <div className="flex shrink-0 flex-wrap items-center gap-1.5">
        <Button variant="secondary" size="sm" onClick={onReset}>{t`切回默认`}</Button>
        {onDismiss && (
          <>
            <Button variant="ghost" size="sm" onClick={onDismiss}>{t`知道了`}</Button>
            <button
              type="button"
              onClick={onDismiss}
              aria-label={t`关闭风险提示`}
              className="inline-flex size-6 items-center justify-center rounded-md text-[var(--danger-fg)]/80 transition-colors hover:bg-[var(--danger)]/10 hover:text-[var(--danger-fg)]"
            >
              <X className="size-3.5" strokeWidth={1.75} />
            </button>
          </>
        )}
      </div>
    </div>
  );
}
