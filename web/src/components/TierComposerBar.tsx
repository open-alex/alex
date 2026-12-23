import { t } from "@lingui/core/macro";
import { ChevronDown, RotateCcw, Search, SlidersHorizontal } from "lucide-react";
import { useMemo, useRef, useState } from "react";
import type { ModelTier, NodeInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Popover } from "@/components/affect/popover-clean";
import { Select, type SelectOption } from "@/components/affect/select-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import {
  allDiscoveredHarnesses,
  computeTierAvailability,
  effortLabel,
  effortsForSelection,
  effortShort,
  harnessDisplayName,
  resolveCatalog,
} from "./models/modelUtils";

export interface ComposerOverride {
  node: string;
  harness: string;
  model: string;
  effort: string;
}

export const EMPTY_OVERRIDE: ComposerOverride = { node: "", harness: "", model: "", effort: "" };

export function hasComposerOverride(o: ComposerOverride): boolean {
  return Boolean(o.node || o.harness || o.model || o.effort);
}

interface SessionHint {
  node?: string;
  harness: string;
  model?: string;
  effort?: string;
}

interface Props {
  tiers: ModelTier[];
  nodes: NodeInfo[];
  selectedTierId: string;
  onTierChange: (tierId: string) => void;
  override: ComposerOverride;
  onOverrideChange: (next: ComposerOverride) => void;
  sessionHint?: SessionHint;
  disabled?: boolean;
  popoverSide?: "top" | "bottom";
}

export function TierComposerBar({
  tiers,
  nodes,
  selectedTierId,
  onTierChange,
  override,
  onOverrideChange,
  sessionHint,
  disabled = false,
  popoverSide = "top",
}: Props) {
  const [popOpen, setPopOpen] = useState(false);
  const [modelSearch, setModelSearch] = useState("");
  const triggerRef = useRef<HTMLButtonElement | null>(null);

  const defaultTier = tiers.find((tier) => tier.is_default) ?? tiers[0];
  const activeTier = tiers.find((tier) => tier.id === selectedTierId) ?? defaultTier;
  const effectiveTierId = activeTier?.id ?? "workhorse";

  const tierOptions: SelectOption[] = useMemo(
    () =>
      tiers.map((tier) => {
        const av = computeTierAvailability(tier, nodes);
        return {
          value: tier.id,
          label: tier.is_default ? t`${tier.name} · 默认` : tier.name,
          description: av.activeCandidate
            ? `${av.activeCandidate.harness} · ${av.activeCandidate.model || t`CLI 默认`} · ${effortShort(av.activeCandidate.effort)}`
            : av.label,
        };
      }),
    [tiers, nodes],
  );

  const tierAvail = useMemo(
    () => (activeTier ? computeTierAvailability(activeTier, nodes) : undefined),
    [activeTier, nodes],
  );

  const isOverridden = hasComposerOverride(override);
  const onlineNodes = useMemo(() => nodes.filter((n) => n.Status === "online"), [nodes]);
  const harnesses = useMemo(() => allDiscoveredHarnesses(nodes), [nodes]);

  const effectiveNode =
    override.node ||
    (!isOverridden && sessionHint?.node ? sessionHint.node : tierAvail?.activeNode?.Name || "");
  const effectiveHarness =
    override.harness ||
    (!isOverridden && sessionHint?.harness ? sessionHint.harness : tierAvail?.activeCandidate?.harness || harnesses[0] || "codex");
  const effectiveModel =
    override.model ||
    (!isOverridden && sessionHint ? sessionHint.model || "" : tierAvail?.activeCandidate?.model || "");
  const effectiveEffort =
    override.effort ||
    (!isOverridden && sessionHint ? sessionHint.effort || "" : tierAvail?.activeCandidate?.effort || "");

  const activeCatalog = useMemo(
    () => resolveCatalog(nodes, override.node, effectiveHarness),
    [nodes, override.node, effectiveHarness],
  );

  const capsuleModel = effectiveModel || activeCatalog?.default_model || t`默认`;
  const models = activeCatalog?.models ?? [];
  const q = modelSearch.trim().toLowerCase();
  const filteredModels = q
    ? models.filter((m) => m.id.toLowerCase().includes(q) || m.label.toLowerCase().includes(q))
    : models;
  const efforts = effortsForSelection(activeCatalog, override.model || effectiveModel);

  return (
    <div className="flex min-w-0 flex-wrap items-center gap-1.5" data-tier-composer-bar>
      {/* 1. Primary Tier Selector */}
      <div className="min-w-0 max-w-[180px]">
        <Select
          size="sm"
          value={effectiveTierId}
          options={tierOptions}
          disabled={disabled || tierOptions.length === 0}
          onChange={(val) => {
            onTierChange(val);
            if (isOverridden) {
              onOverrideChange(EMPTY_OVERRIDE);
            }
          }}
          aria-label={t`选择模型档位`}
          listMinWidth={240}
          data-tier-select="true"
        />
      </div>

      {/* 2. Effective summary capsule + single-turn override popover */}
      <div className="relative min-w-0">
        <button
          ref={triggerRef}
          type="button"
          disabled={disabled}
          onClick={() => setPopOpen((v) => !v)}
          data-override-trigger="true"
          className={`flex h-7 max-w-[280px] items-center gap-1.5 rounded-md border px-2 text-[12px] transition-colors disabled:opacity-50 ${
            isOverridden
              ? "border-[var(--working)]/45 bg-[var(--working-soft)] text-[var(--working-fg)]"
              : "border-[var(--border)] bg-[var(--sunken)] text-[var(--ink-2)] hover:border-[var(--border-strong)] hover:text-[var(--ink)]"
          }`}
          title={t`点击为当前消息做单次覆盖（不改动全局档位）`}
        >
          <ExecutorLogo executor={effectiveHarness} size="xs" variant="glyph" />
          <span className="truncate font-mono text-[11.5px]">
            {harnessDisplayName(effectiveHarness)} · {capsuleModel} · {effortShort(effectiveEffort)}
          </span>
          {isOverridden && <span className="shrink-0 text-[10.5px] font-semibold">{t`覆盖`}</span>}
          <ChevronDown className="size-3 shrink-0 opacity-70" strokeWidth={1.75} />
        </button>

        <Popover
          open={popOpen}
          onClose={() => {
            setPopOpen(false);
            setModelSearch("");
          }}
          anchor={triggerRef}
          side={popoverSide}
          align="start"
          width={330}
        >
          <div className="flex flex-col gap-3 p-3" data-override-popover>
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 text-[12.5px] font-semibold text-[var(--ink)]">
                <SlidersHorizontal className="size-3.5 text-[var(--ink-3)]" strokeWidth={1.75} />
                <span>{t`单次覆盖`}</span>
              </div>
              {isOverridden ? (
                <Button
                  variant="ghost"
                  size="sm"
                  icon={<RotateCcw className="size-3" strokeWidth={1.75} />}
                  onClick={() => onOverrideChange(EMPTY_OVERRIDE)}
                >{t`重置为档位默认`}</Button>
              ) : (
                <span className="text-[11px] text-[var(--ink-3)]">{t`仅影响本条/本会话`}</span>
              )}
            </div>

            <div className="grid grid-cols-2 gap-2">
              <div className="flex flex-col gap-1">
                <label className="text-[11px] font-medium text-[var(--ink-3)]">{t`设备`}</label>
                <Select
                  size="sm"
                  value={override.node || "auto"}
                  options={[
                    { value: "auto", label: t`自动`, description: effectiveNode ? t`当前: ${effectiveNode}` : undefined },
                    ...onlineNodes.map((n) => ({ value: n.Name, label: n.Name })),
                  ]}
                  aria-label={t`覆盖设备`}
                  onChange={(val) => onOverrideChange({ ...override, node: val === "auto" ? "" : val })}
                />
              </div>
              <div className="flex flex-col gap-1">
                <label className="text-[11px] font-medium text-[var(--ink-3)]">{t`执行器`}</label>
                <Select
                  size="sm"
                  value={override.harness || "auto"}
                  options={[
                    { value: "auto", label: t`跟随档位`, description: tierAvail?.activeCandidate?.harness },
                    ...harnesses.map((h) => ({ value: h, label: harnessDisplayName(h), description: h })),
                  ]}
                  aria-label={t`覆盖执行器`}
                  onChange={(val) => {
                    const nextH = val === "auto" ? "" : val;
                    onOverrideChange({ ...override, harness: nextH, model: "", effort: "" });
                  }}
                />
              </div>
            </div>

            <div className="flex flex-col gap-1">
              <div className="flex items-center justify-between">
                <label className="text-[11px] font-medium text-[var(--ink-3)]">{t`模型`}</label>
                <span className="truncate font-mono text-[10.5px] text-[var(--ink-3)]">
                  {override.model || t`默认 (${activeCatalog?.default_model || "CLI"})`}
                </span>
              </div>
              <TextField
                value={modelSearch}
                onChange={(e) => setModelSearch(e.target.value)}
                placeholder={t`搜索模型或输入自定义 ID…`}
                prefix={<Search className="size-3.5 text-[var(--ink-3)]" strokeWidth={1.75} />}
                aria-label={t`覆盖模型搜索`}
              />
              <div className="max-h-[140px] overflow-y-auto rounded-md border border-[var(--border)] bg-[var(--surface)] p-1">
                <button
                  type="button"
                  onClick={() => onOverrideChange({ ...override, model: "" })}
                  className={`flex w-full items-center justify-between rounded px-2 py-1 text-left text-[11.5px] ${
                    !override.model ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]" : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                  }`}
                >
                  <span>{t`跟随档位/CLI 默认`}</span>
                </button>
                {modelSearch.trim() && !models.some((m) => m.id === modelSearch.trim()) && (
                  <button
                    type="button"
                    onClick={() => {
                      onOverrideChange({ ...override, model: modelSearch.trim() });
                      setModelSearch("");
                    }}
                    className="flex w-full items-center justify-between rounded px-2 py-1 text-left font-mono text-[11.5px] text-[var(--working-fg)] hover:bg-[var(--working-soft)]"
                  >{t`使用自定义: ${modelSearch.trim()}`}
                  </button>
                )}
                {filteredModels.slice(0, 50).map((m) => (
                  <button
                    key={m.id}
                    type="button"
                    onClick={() => onOverrideChange({ ...override, model: m.id })}
                    className={`flex w-full items-center justify-between gap-2 rounded px-2 py-1 text-left text-[11.5px] ${
                      override.model === m.id ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]" : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                    }`}
                  >
                    <span className="truncate font-mono">{m.id}</span>
                    {m.is_default && <Badge size="sm" tone="info">{t`默认`}</Badge>}
                  </button>
                ))}
              </div>
            </div>

            <div className="flex flex-col gap-1">
              <label className="text-[11px] font-medium text-[var(--ink-3)]">{t`推理强度 (Effort)`}</label>
              <Select
                size="sm"
                value={override.effort || "default"}
                options={[
                  { value: "default", label: t`跟随档位默认` },
                  ...efforts.map((eff) => ({ value: eff, label: effortLabel(eff) })),
                ]}
                aria-label={t`覆盖推理强度`}
                onChange={(val) => onOverrideChange({ ...override, effort: val === "default" ? "" : val })}
              />
            </div>
          </div>
        </Popover>
      </div>
    </div>
  );
}
