import antigravityColorUrl from "@lobehub/icons-static-svg/icons/antigravity-color.svg";
import claudeColorUrl from "@lobehub/icons-static-svg/icons/claude-color.svg";
import codexMonoUrl from "@lobehub/icons-static-svg/icons/codex.svg";
import { FlaskConical, Waypoints } from "lucide-react";
import type { HarnessDescriptorDTO, NodeDTO } from "../../api/client";

export type HarnessKind = "claude-code" | "codex" | "agy" | "acp" | "mock";

export interface HarnessCatalogEntry {
  id: string;
  kind: HarnessKind;
  label: string;
  defaultModel: string;
  availableModels: string[];
  supportedEfforts: string[];
  defaultEffort: string;
  onlineCount: number;
}

export const EFFORT_LABELS: Record<string, string> = {
  "": "Auto",
  low: "Low",
  medium: "Medium",
  high: "High",
  xhigh: "XHigh",
  max: "Max",
};

export function inferHarnessKind(id: string, explicitKind?: string): HarnessKind {
  const k = (explicitKind || id || "").toLowerCase();
  if (k.includes("claude")) return "claude-code";
  if (k.includes("codex") || k.includes("openai")) return "codex";
  if (k.includes("agy") || k.includes("antigravity") || k.includes("gemini")) return "agy";
  if (k.includes("mock")) return "mock";
  return "acp";
}

export function harnessDisplayName(id: string, kind?: string): string {
  if (id === "claude-code") return "Claude Code";
  if (id === "codex") return "Codex";
  if (id === "agy") return "Antigravity";
  if (id === "mock") return "Mock Sandbox";
  if (kind === "claude-code") return `${id} (Claude)`;
  if (kind === "codex") return `${id} (Codex)`;
  return id;
}

function defaultCatalogFor(id: string, kind: HarnessKind): Omit<HarnessCatalogEntry, "onlineCount"> {
  switch (kind) {
    case "claude-code":
      return {
        id,
        kind,
        label: harnessDisplayName(id, kind),
        defaultModel: "",
        availableModels: ["sonnet", "opus", "haiku", "claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5"],
        supportedEfforts: ["low", "medium", "high", "xhigh", "max"],
        defaultEffort: "medium",
      };
    case "codex":
      return {
        id,
        kind,
        label: harnessDisplayName(id, kind),
        defaultModel: "",
        availableModels: ["gpt-5.4", "gpt-5.3-codex", "gpt-5.2-codex", "o3"],
        supportedEfforts: ["low", "medium", "high", "xhigh"],
        defaultEffort: "medium",
      };
    case "agy":
      return {
        id,
        kind,
        label: harnessDisplayName(id, kind),
        defaultModel: "",
        availableModels: ["gemini-2.5-pro", "gemini-2.5-flash"],
        supportedEfforts: ["low", "medium", "high", "xhigh", "max"],
        defaultEffort: "medium",
      };
    case "mock":
      return {
        id,
        kind,
        label: harnessDisplayName(id, kind),
        defaultModel: "mock-sim",
        availableModels: ["mock-sim", "mock-fast"],
        supportedEfforts: ["low", "medium", "high"],
        defaultEffort: "medium",
      };
    default:
      return {
        id,
        kind,
        label: harnessDisplayName(id, kind),
        defaultModel: "",
        availableModels: [],
        supportedEfforts: ["low", "medium", "high"],
        defaultEffort: "medium",
      };
  }
}

/**
 * Merges live HarnessDescriptors advertised by all online Nodes into a deduplicated catalog.
 * Gracefully fills vendor defaults for older Nodes that only report harness_instances.
 */
export function resolveHarnessCatalog(nodes: NodeDTO[]): HarnessCatalogEntry[] {
  const map = new Map<string, HarnessCatalogEntry>();

  const upsert = (id: string, desc: HarnessDescriptorDTO | undefined, isOnline: boolean) => {
    const kind = inferHarnessKind(id, desc?.kind);
    const fallback = defaultCatalogFor(id, kind);
    const existing = map.get(id);
    if (!existing) {
      map.set(id, {
        id,
        kind,
        label: harnessDisplayName(id, kind),
        defaultModel: desc?.default_model ?? fallback.defaultModel,
        availableModels:
          desc?.available_models && desc.available_models.length > 0
            ? [...desc.available_models]
            : [...fallback.availableModels],
        supportedEfforts:
          desc?.supported_efforts && desc.supported_efforts.length > 0
            ? [...desc.supported_efforts]
            : [...fallback.supportedEfforts],
        defaultEffort: desc?.default_effort ?? fallback.defaultEffort,
        onlineCount: isOnline ? 1 : 0,
      });
      return;
    }
    if (isOnline) existing.onlineCount += 1;
    if (desc?.available_models && desc.available_models.length > 0) {
      const merged = new Set([...existing.availableModels, ...desc.available_models]);
      existing.availableModels = Array.from(merged);
    }
    if (desc?.supported_efforts && desc.supported_efforts.length > 0) {
      const merged = new Set([...existing.supportedEfforts, ...desc.supported_efforts]);
      existing.supportedEfforts = Array.from(merged);
    }
  };

  for (const n of nodes) {
    const isOnline = n.state === "online";
    const descById = new Map<string, HarnessDescriptorDTO>();
    for (const d of n.harness_descriptors ?? []) {
      descById.set(d.id, d);
    }
    const ids = new Set<string>([
      ...(n.harness_instances ?? []),
      ...(n.harness_descriptors ?? []).map((d) => d.id),
    ]);
    for (const id of ids) {
      upsert(id, descById.get(id), isOnline);
    }
  }

  const list = Array.from(map.values());
  const order: Record<HarnessKind, number> = {
    "claude-code": 0,
    codex: 1,
    agy: 2,
    acp: 3,
    mock: 4,
  };
  list.sort((a, b) => {
    if (a.onlineCount > 0 !== b.onlineCount > 0) return a.onlineCount > 0 ? -1 : 1;
    if (order[a.kind] !== order[b.kind]) return order[a.kind] - order[b.kind];
    return a.id.localeCompare(b.id);
  });

  if (list.length === 0) {
    return [
      { ...defaultCatalogFor("claude-code", "claude-code"), onlineCount: 0 },
      { ...defaultCatalogFor("codex", "codex"), onlineCount: 0 },
      { ...defaultCatalogFor("agy", "agy"), onlineCount: 0 },
      { ...defaultCatalogFor("mock", "mock"), onlineCount: 0 },
    ];
  }
  return list;
}

/** Official brand marks (sourced from @lobehub/icons-static-svg, MIT) for each Harness kind. */
export function HarnessIcon({
  id,
  kind,
  className = "size-4",
}: {
  id?: string;
  kind?: string;
  className?: string;
}) {
  const resolved = inferHarnessKind(id ?? "", kind);

  switch (resolved) {
    case "claude-code":
      return (
        <span
          className={`inline-flex shrink-0 items-center justify-center rounded-[5px] bg-[#D97757]/12 ${className}`}
          aria-hidden="true"
        >
          <img
            src={claudeColorUrl}
            alt=""
            decoding="async"
            className="size-[76%] object-contain"
          />
        </span>
      );

    case "codex":
      // Mask the monochrome Codex glyph with its brand gradient so dark mode avoids a white tile box.
      return (
        <span
          className={`inline-flex shrink-0 items-center justify-center rounded-[5px] bg-[#637BFF]/14 ${className}`}
          aria-hidden="true"
        >
          <span
            className="size-[76%] bg-gradient-to-b from-[#B1A7FF] via-[#7A9DFF] to-[#3941FF]"
            style={{
              WebkitMaskImage: `url("${codexMonoUrl}")`,
              maskImage: `url("${codexMonoUrl}")`,
              WebkitMaskRepeat: "no-repeat",
              maskRepeat: "no-repeat",
              WebkitMaskPosition: "center",
              maskPosition: "center",
              WebkitMaskSize: "contain",
              maskSize: "contain",
            }}
          />
        </span>
      );

    case "agy":
      return (
        <span
          className={`inline-flex shrink-0 items-center justify-center rounded-[5px] bg-surface shadow-hairline dark:bg-white/[0.1] ${className}`}
          aria-hidden="true"
        >
          <img
            src={antigravityColorUrl}
            alt=""
            decoding="async"
            className="size-[76%] object-contain"
          />
        </span>
      );

    case "mock":
      return (
        <span
          className={`inline-flex shrink-0 items-center justify-center rounded-[5px] bg-zinc-500/15 text-zinc-600 dark:text-zinc-400 ${className}`}
          aria-hidden="true"
        >
          <FlaskConical className="size-[68%]" />
        </span>
      );

    default:
      return (
        <span
          className={`inline-flex shrink-0 items-center justify-center rounded-[5px] bg-violet-500/15 text-violet-600 dark:text-violet-400 ${className}`}
          aria-hidden="true"
        >
          <Waypoints className="size-[68%]" />
        </span>
      );
  }
}

/** 4-bar visual intensity meter for thinking/reasoning effort. */
export function EffortMeterIcon({
  effort,
  className = "size-3.5",
}: {
  effort?: string;
  className?: string;
}) {
  const level =
    effort === "low"
      ? 1
      : effort === "medium"
        ? 2
        : effort === "high"
          ? 3
          : effort === "xhigh" || effort === "max"
            ? 4
            : 2;

  return (
    <svg viewBox="0 0 16 16" className={`shrink-0 ${className}`} aria-hidden="true">
      {[
        { x: 1.5, h: 4, idx: 1 },
        { x: 5.2, h: 7, idx: 2 },
        { x: 8.9, h: 10, idx: 3 },
        { x: 12.6, h: 13, idx: 4 },
      ].map((b) => (
        <rect
          key={b.idx}
          x={b.x}
          y={14.5 - b.h}
          width="2.1"
          height={b.h}
          rx="0.9"
          fill="currentColor"
          opacity={b.idx <= level ? (effort ? 1 : 0.55) : 0.22}
        />
      ))}
    </svg>
  );
}

/** Compact inline badge pairing vendor icon + harness/model/effort metadata. */
export function HarnessBadge({
  id,
  kind,
  model,
  effort,
  compact = false,
}: {
  id: string;
  kind?: string;
  model?: string;
  effort?: string;
  compact?: boolean;
}) {
  return (
    <span className="inline-flex items-center gap-1.5 rounded-full bg-inset px-2 py-0.5 text-[11.5px] font-medium text-ink shadow-hairline">
      <HarnessIcon id={id} kind={kind} className="size-4" />
      <span>{compact ? id : harnessDisplayName(id, kind)}</span>
      {model && <span className="font-mono text-[10.5px] text-ink-3">· {model}</span>}
      {effort && (
        <span className="inline-flex items-center gap-0.5 text-[10.5px] text-ink-3">
          <EffortMeterIcon effort={effort} className="size-3" />
          {EFFORT_LABELS[effort] ?? effort}
        </span>
      )}
    </span>
  );
}
