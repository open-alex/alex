import { useEffect, useMemo, useRef, useState } from "react";
import { Check, ChevronDown, Cpu } from "lucide-react";
import type { NodeDTO } from "../../api/client";
import { isImeComposing } from "../../lib/keyboard";
import GlideMenu from "../beautifui/GlideMenu";
import {
  EFFORT_LABELS,
  EffortMeterIcon,
  HarnessIcon,
  resolveHarnessCatalog,
} from "./HarnessIcons";

export interface AgentSelection {
  harnessId: string;
  model: string;
  effort: string;
}

interface AgentControlBarProps {
  nodes: NodeDTO[];
  value: AgentSelection;
  onChange: (next: AgentSelection) => void;
  menuDirection?: "up" | "down";
  disabled?: boolean;
}

type OpenMenu = "harness" | "model" | "effort" | null;

export function AgentControlBar({
  nodes,
  value,
  onChange,
  menuDirection = "up",
  disabled = false,
}: AgentControlBarProps) {
  const catalog = useMemo(() => resolveHarnessCatalog(nodes), [nodes]);
  const current = useMemo(
    () => catalog.find((c) => c.id === value.harnessId) ?? catalog[0],
    [catalog, value.harnessId],
  );

  const [openMenu, setOpenMenu] = useState<OpenMenu>(null);
  const [customModel, setCustomModel] = useState("");
  const containerRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!openMenu) return;
    const onDocDown = (e: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setOpenMenu(null);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpenMenu(null);
    };
    document.addEventListener("mousedown", onDocDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDocDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [openMenu]);

  const popoverPos =
    menuDirection === "up"
      ? "bottom-full mb-1.5 left-0 ade-popover-up"
      : "top-full mt-1.5 left-0 ade-popover-down";

  const handleSelectHarness = (id: string) => {
    const entry = catalog.find((c) => c.id === id);
    const keepEffort =
      value.effort && entry?.supportedEfforts.includes(value.effort) ? value.effort : "";
    onChange({
      harnessId: id,
      model: "", // Reset model when switching vendor so incompatible model IDs never leak across harnesses
      effort: keepEffort,
    });
    setOpenMenu(null);
  };

  const handleSelectModel = (model: string) => {
    onChange({
      harnessId: current?.id ?? value.harnessId,
      model: model.trim(),
      effort: value.effort,
    });
    setCustomModel("");
    setOpenMenu(null);
  };

  const handleSelectEffort = (effort: string) => {
    onChange({
      harnessId: current?.id ?? value.harnessId,
      model: value.model,
      effort,
    });
    setOpenMenu(null);
  };

  const efforts = current?.supportedEfforts ?? ["low", "medium", "high"];
  const models = current?.availableModels ?? [];
  const displayedModel = value.model || (current?.defaultModel ? `${current.defaultModel}` : "Auto");
  const displayedEffort = EFFORT_LABELS[value.effort] ?? value.effort ?? "Auto";

  return (
    <div ref={containerRef} className="flex flex-wrap items-center gap-1">
      {/* 1. Harness Picker with Brand Icon */}
      <div className="relative">
        <button
          type="button"
          disabled={disabled}
          aria-label="Select agent harness"
          aria-expanded={openMenu === "harness"}
          onClick={() => setOpenMenu((m) => (m === "harness" ? null : "harness"))}
          className={`ade-press inline-flex h-7 items-center gap-1.5 rounded-full px-2.5 text-[12px] font-medium text-ink shadow-hairline hover:bg-hover disabled:opacity-50 ${
            openMenu === "harness" ? "bg-hover" : "bg-inset"
          }`}
        >
          <HarnessIcon id={current?.id} kind={current?.kind} className="size-4" />
          <span className="max-w-28 truncate">{current?.label ?? value.harnessId}</span>
          <ChevronDown
            className={`size-3 text-ink-3 transition-transform duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] ${
              openMenu === "harness" ? "rotate-180 text-ink" : ""
            }`}
          />
        </button>

        {openMenu === "harness" && (
          <div
            className={`ade-popover-surface absolute z-40 w-56 rounded-card p-1.5 ${popoverPos}`}
          >
            <div className="px-2 py-1 text-[10.5px] font-semibold uppercase tracking-wider text-ink-3">
              Agent Harness
            </div>
            <GlideMenu
              className="flex flex-col gap-0.5"
              highlightClassName="inset-x-0 rounded-[8px] bg-hover/85"
            >
              {catalog.map((item) => {
                const active = item.id === current?.id;
                return (
                  <button
                    key={item.id}
                    type="button"
                    data-menu-row
                    onClick={() => handleSelectHarness(item.id)}
                    className={`relative z-10 flex w-full items-center gap-2 rounded-[8px] px-2 py-1.5 text-left text-[12.5px] transition-colors ${
                      active ? "bg-inset font-medium text-ink" : "text-ink-2 hover:text-ink"
                    }`}
                  >
                    <HarnessIcon id={item.id} kind={item.kind} className="size-5" />
                    <div className="min-w-0 flex-1">
                      <div className="truncate leading-tight text-ink">{item.label}</div>
                      <div className="truncate font-mono text-[10.5px] text-ink-3">
                        {item.id}
                        {item.onlineCount > 0 ? "" : " · offline"}
                      </div>
                    </div>
                    {item.onlineCount > 0 && (
                      <span className="size-1.5 shrink-0 rounded-full bg-green" title="Online" />
                    )}
                    {active && <Check className="ade-check-pop size-3.5 shrink-0 text-accent" />}
                  </button>
                );
              })}
            </GlideMenu>
          </div>
        )}
      </div>

      {/* 2. Model Picker (Dynamic Node-advertised list + custom override) */}
      <div className="relative">
        <button
          type="button"
          disabled={disabled}
          aria-label="Select model"
          aria-expanded={openMenu === "model"}
          onClick={() => setOpenMenu((m) => (m === "model" ? null : "model"))}
          className={`ade-press inline-flex h-7 items-center gap-1.5 rounded-full px-2.5 text-[12px] font-medium hover:bg-hover hover:text-ink disabled:opacity-50 ${
            openMenu === "model" ? "bg-hover text-ink" : "text-ink-2"
          }`}
        >
          <Cpu className="size-3.5 text-ink-3" />
          <span className="max-w-36 truncate font-mono text-[11.5px]">{displayedModel}</span>
          <ChevronDown
            className={`size-3 text-ink-3 transition-transform duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] ${
              openMenu === "model" ? "rotate-180 text-ink" : ""
            }`}
          />
        </button>

        {openMenu === "model" && (
          <div
            className={`ade-popover-surface absolute z-40 w-64 rounded-card p-1.5 ${popoverPos}`}
          >
            <div className="px-2 py-1 text-[10.5px] font-semibold uppercase tracking-wider text-ink-3">
              Model · {current?.label}
            </div>
            <div className="max-h-52 overflow-y-auto">
              <GlideMenu
                className="flex flex-col gap-0.5"
                highlightClassName="inset-x-0 rounded-[8px] bg-hover/85"
              >
                <button
                  type="button"
                  data-menu-row
                  onClick={() => handleSelectModel("")}
                  className={`relative z-10 flex w-full items-center justify-between gap-2 rounded-[8px] px-2 py-1.5 text-left text-[12px] transition-colors ${
                    value.model === ""
                      ? "bg-inset font-medium text-ink"
                      : "text-ink-2 hover:text-ink"
                  }`}
                >
                  <span>Auto (Harness default)</span>
                  {value.model === "" && <Check className="ade-check-pop size-3.5 text-accent" />}
                </button>
                {models.map((m) => {
                  const active = value.model === m;
                  return (
                    <button
                      key={m}
                      type="button"
                      data-menu-row
                      onClick={() => handleSelectModel(m)}
                      className={`relative z-10 flex w-full items-center justify-between gap-2 rounded-[8px] px-2 py-1.5 text-left font-mono text-[11.5px] transition-colors ${
                        active
                          ? "bg-inset font-medium text-ink"
                          : "text-ink-2 hover:text-ink"
                      }`}
                    >
                      <span className="truncate">{m}</span>
                      {active && <Check className="ade-check-pop size-3.5 shrink-0 text-accent" />}
                    </button>
                  );
                })}
              </GlideMenu>
            </div>
            <div className="mt-1.5 border-t border-line pt-1.5">
              <input
                type="text"
                value={customModel}
                onChange={(e) => setCustomModel(e.target.value)}
                onKeyDown={(e) => {
                  if (isImeComposing(e)) return;
                  if (e.key === "Enter" && customModel.trim()) {
                    e.preventDefault();
                    handleSelectModel(customModel);
                  }
                }}
                placeholder="Custom model ID… (↵)"
                className="ade-input h-7 py-1 font-mono text-[11.5px]"
              />
            </div>
          </div>
        )}
      </div>

      {/* 3. Thinking / Reasoning Effort Picker */}
      {efforts.length > 0 && (
        <div className="relative">
          <button
            type="button"
            disabled={disabled}
            aria-label="Select thinking effort"
            aria-expanded={openMenu === "effort"}
            onClick={() => setOpenMenu((m) => (m === "effort" ? null : "effort"))}
            className={`ade-press inline-flex h-7 items-center gap-1.5 rounded-full px-2.5 text-[12px] font-medium hover:bg-hover hover:text-ink disabled:opacity-50 ${
              openMenu === "effort" ? "bg-hover text-ink" : "text-ink-2"
            }`}
          >
            <EffortMeterIcon
              effort={value.effort}
              className={`size-3.5 transition-colors ${value.effort ? "text-accent" : "text-ink-3"}`}
            />
            <span>{displayedEffort}</span>
            <ChevronDown
              className={`size-3 text-ink-3 transition-transform duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] ${
                openMenu === "effort" ? "rotate-180 text-ink" : ""
              }`}
            />
          </button>

          {openMenu === "effort" && (
            <div
              className={`ade-popover-surface absolute z-40 w-44 rounded-card p-1.5 ${popoverPos}`}
            >
              <div className="px-2 py-1 text-[10.5px] font-semibold uppercase tracking-wider text-ink-3">
                Thinking Effort
              </div>
              <GlideMenu
                className="flex flex-col gap-0.5"
                highlightClassName="inset-x-0 rounded-[8px] bg-hover/85"
              >
                {["", ...efforts].map((lvl) => {
                  const active = value.effort === lvl;
                  return (
                    <button
                      key={lvl || "auto"}
                      type="button"
                      data-menu-row
                      onClick={() => handleSelectEffort(lvl)}
                      className={`relative z-10 flex w-full items-center gap-2 rounded-[8px] px-2 py-1.5 text-left text-[12px] transition-colors ${
                        active
                          ? "bg-inset font-medium text-ink"
                          : "text-ink-2 hover:text-ink"
                      }`}
                    >
                      <EffortMeterIcon
                        effort={lvl}
                        className={`size-3.5 ${active ? "text-accent" : "text-ink-3"}`}
                      />
                      <span className="flex-1">{EFFORT_LABELS[lvl] ?? lvl}</span>
                      {active && <Check className="ade-check-pop size-3.5 text-accent" />}
                    </button>
                  );
                })}
              </GlideMenu>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
