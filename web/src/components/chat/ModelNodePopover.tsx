import { t } from "@lingui/core/macro";
import { ChevronDown, RotateCcw } from "lucide-react";
import { useMemo, useRef, useState } from "react";
import type { ModelTier, NodeInfo } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Popover } from "@/components/affect/popover-clean";
import { Select } from "@/components/affect/select-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import {
  allDiscoveredHarnesses,
  computeTierAvailability,
  effortLabel,
  effortShort,
  effortsForSelection,
  harnessDisplayName,
  resolveCatalog,
} from "@/components/models/modelUtils";
import { EMPTY_OVERRIDE, hasComposerOverride, type ComposerOverride } from "@/components/TierComposerBar";

interface Props {
  tiers: ModelTier[];
  nodes: NodeInfo[];
  selectedTierId: string;
  onTierChange: (tierId: string) => void;
  override: ComposerOverride;
  onOverrideChange: (next: ComposerOverride) => void;
  sessionHint?: { node?: string; harness: string; model?: string; effort?: string };
  disabled?: boolean;
  onOpenChange?: (open: boolean) => void;
}

function EffortSignalBars({ effort }: { effort?: string }) {
  const e = (effort ?? "").trim().toLowerCase();
  const isDefault = !e || e === "default";
  const level =
    e === "low" || e === "minimal" || e === "none"
      ? 1
      : e === "high" || e === "xhigh" || e === "max" || e === "ultra" || e === "persistent"
        ? 3
        : 2;

  const activeColor = isDefault ? "var(--ink-3)" : "var(--ink)";
  const mutedColor = "var(--border-strong)";

  return (
    <svg
      width="12"
      height="12"
      viewBox="0 0 12 12"
      aria-hidden="true"
      className="block shrink-0"
    >
      <rect x="1" y="7" width="2.4" height="4" rx="0.8" fill={level >= 1 ? activeColor : mutedColor} />
      <rect x="4.8" y="4" width="2.4" height="7" rx="0.8" fill={level >= 2 ? activeColor : mutedColor} />
      <rect
        x="8.6"
        y="1"
        width="2.4"
        height="10"
        rx="0.8"
        fill={level >= 3 ? (e === "xhigh" || e === "max" ? "var(--working)" : activeColor) : mutedColor}
      />
    </svg>
  );
}

/** Unified quiet ghost trigger for node, tier, harness, model, and effort (Codex composer style). */
export function ModelNodePopover({
  tiers,
  nodes,
  selectedTierId,
  onTierChange,
  override,
  onOverrideChange,
  sessionHint,
  disabled = false,
  onOpenChange,
}: Props) {
  const [open, setOpen] = useState(false);
  const triggerRef = useRef<HTMLButtonElement | null>(null);

  const setPopOpen = (next: boolean) => {
    setOpen(next);
    onOpenChange?.(next);
  };

  const defaultTier = tiers.find((tier) => tier.is_default) ?? tiers[0];
  const activeTier = tiers.find((tier) => tier.id === selectedTierId) ?? defaultTier;
  // Mirror the Hub's override policy. Another harness's first-choice
  // candidate can have a different model and reasoning effort.
  const tierAvail = useMemo(() => {
    if (!activeTier) return undefined;
    const eligible = override.node ? nodes.filter(n => n.Name === override.node || n.ID === override.node) : nodes;
    const candidates = override.harness
      ? activeTier.candidates.filter(c => c.harness === override.harness)
      : activeTier.candidates;
    return computeTierAvailability({
      ...activeTier,
      candidates: candidates.length || !override.harness ? candidates
        : [{ harness: override.harness, effort: activeTier.candidates[0]?.effort }],
    }, eligible);
  }, [activeTier, nodes, override.node, override.harness]);

  const isOverridden = hasComposerOverride(override);
  const onlineNodes = useMemo(() => nodes.filter((n) => n.Status === "online"), [nodes]);
  const harnesses = useMemo(() => allDiscoveredHarnesses(nodes), [nodes]);

  const effectiveNode =
    override.node ||
    (!isOverridden && sessionHint?.node ? sessionHint.node : tierAvail?.activeNode?.Name || "auto");
  const effectiveHarness =
    override.harness ||
    (!isOverridden && sessionHint?.harness
      ? sessionHint.harness
      : tierAvail?.activeCandidate?.harness || harnesses[0] || "codex");
  const effectiveModel =
    override.model ||
    (!isOverridden && sessionHint
      ? sessionHint.model || ""
      : tierAvail?.activeCandidate?.model || "");
  const effectiveEffort =
    override.effort ||
    (!isOverridden && sessionHint
      ? sessionHint.effort || ""
      : tierAvail?.activeCandidate?.effort || "");

  const shortModelLabel = effectiveModel && effectiveModel !== "default"
    ? effectiveModel
    : HARNESS_DISPLAY[effectiveHarness]?.label || harnessDisplayName(effectiveHarness);
  const triggerEffortText = effectiveEffort && effectiveEffort !== "default" ? effortShort(effectiveEffort) : "";

  const activeCatalog = useMemo(
    () => resolveCatalog(nodes, effectiveNode === "auto" ? "" : effectiveNode, effectiveHarness),
    [nodes, effectiveNode, effectiveHarness],
  );
  const modelOptions = useMemo(() => {
    const base = [{ value: "default", label: t`默认 (${activeCatalog?.default_model || "CLI"})` }];
    for (const m of (activeCatalog?.models ?? []).slice(0, 60)) {
      base.push({ value: m.id, label: m.id });
    }
    return base;
  }, [activeCatalog]);

  const efforts = effortsForSelection(activeCatalog, override.model || effectiveModel);

  return (
    <div className="relative min-w-0">
      <button
        ref={triggerRef}
        type="button"
        disabled={disabled}
        data-model-node-trigger
        onClick={() => setPopOpen(!open)}
        aria-haspopup="dialog"
        aria-expanded={open}
        title={t`设备：${effectiveNode} · 执行器：${HARNESS_DISPLAY[effectiveHarness]?.label || effectiveHarness}${effectiveModel ? t` · 模型：${effectiveModel}` : ""}`}
        className={`flex h-7 max-w-[230px] items-center gap-1.5 rounded-[7px] px-2 text-[12px] transition-colors disabled:opacity-45 ${
          open || isOverridden
            ? "bg-[var(--fill-strong)] text-[var(--ink)]"
            : "text-[var(--ink-2)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
        }`}
      >
        <ExecutorLogo executor={effectiveHarness} size="xs" variant="glyph" />
        <EffortSignalBars effort={effectiveEffort} />
        <span className="truncate text-[12px]">
          {shortModelLabel}
        </span>
        {triggerEffortText && (
          <span className="hidden shrink-0 text-[11.5px] text-[var(--ink-3)] sm:inline">
            · {triggerEffortText}
          </span>
        )}
        <ChevronDown className="size-3 shrink-0 opacity-60" strokeWidth={1.75} />
      </button>

      <Popover
        open={open}
        onClose={() => setPopOpen(false)}
        anchor={triggerRef}
        side="top"
        align="start"
        width={308}
      >
        <div className="flex flex-col gap-2.5 p-3">
          <div className="flex items-center justify-between border-b border-[var(--hairline)] pb-2">
            <div>
              <div className="text-[12.5px] font-semibold text-[var(--ink)]">{t`设备与模型`}</div>
              <div className="text-[11px] text-[var(--ink-3)]">{t`切换后可能开启新会话，仅交接部分上下文`}</div>
            </div>
            {isOverridden && (
              <Button
                variant="ghost"
                size="sm"
                icon={<RotateCcw className="size-3" strokeWidth={1.75} />}
                onClick={() => onOverrideChange(EMPTY_OVERRIDE)}
              >{t`重置`}</Button>
            )}
          </div>

          <div className="flex flex-col gap-1">
            <label className="text-[11px] font-medium text-[var(--ink-3)]">{t`档位`}</label>
            <Select
              size="sm"
              value={activeTier?.id ?? "workhorse"}
              options={tiers.map((tier) => ({
                value: tier.id,
                label: tier.is_default ? t`${tier.name} · 默认` : tier.name,
              }))}
              aria-label={t`选择档位`}
              onChange={(val) => {
                onTierChange(val);
                if (isOverridden) onOverrideChange(EMPTY_OVERRIDE);
              }}
            />
          </div>

          <div className="grid grid-cols-2 gap-2">
            <div className="flex flex-col gap-1">
              <label className="text-[11px] font-medium text-[var(--ink-3)]">{t`设备`}</label>
              <Select
                size="sm"
                value={override.node || "auto"}
                options={[
                  { value: "auto", label: t`自动` },
                  ...onlineNodes.map((n) => ({ value: n.Name, label: n.Name })),
                ]}
                aria-label={t`覆盖设备`}
                onChange={(val) =>
                  onOverrideChange({ ...override, node: val === "auto" ? "" : val })
                }
              />
            </div>
            <div className="flex flex-col gap-1">
              <label className="text-[11px] font-medium text-[var(--ink-3)]">{t`执行器`}</label>
              <Select
                size="sm"
                value={override.harness || "auto"}
                options={[
                  { value: "auto", label: t`跟随档位` },
                  ...harnesses.map((h) => ({ value: h, label: harnessDisplayName(h) })),
                ]}
                aria-label={t`覆盖执行器`}
                onChange={(val) =>
                  onOverrideChange({
                    ...override,
                    harness: val === "auto" ? "" : val,
                    model: "",
                    effort: "",
                  })
                }
              />
            </div>
          </div>

          <div className="grid grid-cols-2 gap-2">
            <div className="flex flex-col gap-1">
              <label className="text-[11px] font-medium text-[var(--ink-3)]">{t`模型`}</label>
              <Select
                size="sm"
                value={override.model || "default"}
                options={modelOptions}
                aria-label={t`覆盖模型`}
                listMinWidth={240}
                onChange={(val) =>
                  onOverrideChange({ ...override, model: val === "default" ? "" : val })
                }
              />
            </div>
            <div className="flex flex-col gap-1">
              <label className="text-[11px] font-medium text-[var(--ink-3)]">{t`推理强度`}</label>
              <Select
                size="sm"
                value={override.effort || "default"}
                options={[
                  { value: "default", label: t`默认` },
                  ...efforts.map((eff) => ({ value: eff, label: effortLabel(eff) })),
                ]}
                aria-label={t`覆盖推理强度`}
                onChange={(val) =>
                  onOverrideChange({ ...override, effort: val === "default" ? "" : val })
                }
              />
            </div>
          </div>
        </div>
      </Popover>
    </div>
  );
}
