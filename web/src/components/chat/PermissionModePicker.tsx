import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useQuery } from "@tanstack/react-query";
import { AlertTriangle, Check, ChevronDown, Shield, ShieldAlert, X } from "lucide-react";
import { useRef, useState } from "react";
import { api, type HarnessCapabilityMatrix, type PermissionMode, type TierInEffect } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Popover } from "@/components/affect/popover-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { nameInEffect, permissionTiers, tierNote, type Tier } from "@/lib/permission";

export function matchHarnessMatrix(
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

interface PickerProps {
  /** Not known until the page has loaded. */
  value?: PermissionMode;
  /** What the last turn really worked in. */
  actual?: TierInEffect | null;
  onChange: (next: Tier) => void;
  /** See whoRuns. */
  runs: { harness?: string; limits: string[] };
  /** What the choice is for. */
  scope: string;
  disabled?: boolean;
  popoverSide?: "top" | "bottom";
  onOpenChange?: (open: boolean) => void;
}

export function PermissionModePicker({
  value,
  actual,
  onChange,
  runs: { harness: activeHarness, limits },
  scope,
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

  const activeMatrix = matchHarnessMatrix(capabilities, activeHarness);
  const name = value ? nameInEffect(value, actual) : t`权限`;
  const isBypass = value === "bypass" && !actual;
  const differs = !!actual || !!(value && tierNote(activeMatrix, value)?.degraded);

  return (
    <div className="relative min-w-0" data-perm-picker>
      <button
        ref={triggerRef}
        type="button"
        disabled={disabled || !value}
        onClick={() => setPopOpen(!open)}
        data-perm-trigger="true"
        aria-haspopup="dialog"
        aria-expanded={open}
        title={t`权限：${name}`}
        className={`flex h-7 items-center gap-1.5 rounded-[7px] px-2 text-[12px] transition-colors disabled:opacity-45 ${
          isBypass
            ? "bg-[var(--danger-soft)] font-medium text-[var(--danger-fg)]"
            : value === "plan"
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
        <span className="truncate whitespace-nowrap text-[12px]">{name}</span>
        {differs && (
          <span
            role="img"
            aria-label={t`和选的不完全一样`}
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
              <div className="text-[12.5px] font-semibold text-[var(--ink)]">{t`权限`}</div>
              <div className="mt-0.5 text-[11px] text-[var(--ink-3)]">{scope}</div>
            </div>
            {activeHarness && (
              <div className="inline-flex shrink-0 items-center gap-1.5 rounded-md bg-[var(--fill)] px-2 py-1 text-[11px] text-[var(--ink-2)]">
                <ExecutorLogo executor={activeHarness} size="xs" variant="glyph" />
                <span>{activeMatrix?.label || HARNESS_DISPLAY[activeHarness]?.label || activeHarness}</span>
              </div>
            )}
          </div>

          {value === "plan" && (
            <p className="m-0 text-[11.5px] leading-snug text-[var(--ink-2)]" data-perm-plan>{t`这条对话现在只读，不改文件。选一档之后才会动手。`}</p>
          )}
          {/* Antigravity's notes are with the modes they are about. */}
          {activeHarness !== "agy" && limits.map((text) => (
            <div key={text} className="flex items-start gap-1 text-[11px] leading-snug text-[var(--attention-fg)] [overflow-wrap:anywhere]">
              <AlertTriangle className="mt-[2px] size-3 shrink-0" strokeWidth={1.75} />
              <span>{text}</span>
            </div>
          ))}

          <div className="flex flex-col gap-1">
            {permissionTiers.map((tier) => {
              const selected = tier.id === value;
              const does = tierNote(activeMatrix, tier.id);
              return (
                <button
                  key={tier.id}
                  type="button"
                  data-perm-option={tier.id}
                  aria-pressed={selected}
                  onClick={() => {
                    onChange(tier.id);
                    setPopOpen(false);
                  }}
                  className={`flex w-full items-start justify-between gap-2 rounded-lg px-2.5 py-2 text-left transition-colors ${
                    selected ? "bg-[var(--fill-strong)]" : "hover:bg-[var(--fill)]"
                  }`}
                >
                  <div className="min-w-0 flex-1">
                    <div
                      className={`text-[12.5px] font-medium ${
                        tier.id === "bypass" ? "text-[var(--danger-fg)]" : "text-[var(--ink)]"
                      }`}
                    >
                      {tier.name}
                    </div>
                    {/* What the program does counts. The general words may not fit it. */}
                    <div
                      className={`mt-0.5 text-[11px] leading-snug ${
                        does?.degraded ? "text-[var(--attention-fg)]" : "text-[var(--ink-3)]"
                      }`}
                    >
                      {does?.note || tier.text}
                    </div>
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
  once,
}: {
  onReset: () => void;
  onDismiss?: () => void;
  /** Only for the next sentence, as on the home page and where a conversation begins. */
  once?: boolean;
}) {
  return (
    <div
      role="alert"
      data-bypass-banner
      className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-1.5 text-[12px] text-[var(--danger-fg)]"
    >
      {/* On a phone the buttons go below, or the words would be left a narrow strip. */}
      <div className="flex min-w-[min(100%,260px)] flex-1 items-center gap-2">
        <AlertTriangle className="size-3.5 shrink-0" strokeWidth={1.75} />
        <span className="min-w-0 leading-snug">{once ? <Trans>
          <strong>完全放开：</strong>只管接下来这一句。做的时候改文件、跑命令、联网都不再问你，也不再检查。它能动整台设备，不只是当前目录。托管项目不会自动检查和交付，可以在对话里让它检查并提交。
        </Trans> : <Trans>
          <strong>完全放开：</strong>这条对话改文件、跑命令、联网都不再问你，也不再检查。它能动整台设备，不只是当前目录。托管项目不会自动检查和交付，可以在对话里让它检查并提交。
        </Trans>}</span>
      </div>
      <div className="ml-auto flex shrink-0 items-center gap-1.5">
        <Button variant="secondary" size="sm" onClick={onReset}>{t`换回来`}</Button>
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
