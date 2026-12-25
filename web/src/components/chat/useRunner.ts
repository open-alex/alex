import { useMemo } from "react";
import type { ModelTier, NodeInfo } from "@/api/client";
import { allDiscoveredHarnesses, computeTierAvailability, effortsForSelection, harnessDisplayName, resolveHarness } from "@/components/models/modelUtils";
import { HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { goOn, hasComposerOverride, type ComposerOverride, type Running } from "@/lib/choice";

/** Which program, device and model the next sentence goes to, with what the owner picked and what the tier picks for the rest. */
export function useRunner({ tiers, nodes, selectedTierId, override, now }: { tiers: ModelTier[]; nodes: NodeInfo[]; selectedTierId: string; override: ComposerOverride; /** 点开的那条对话正用着的。 */ now?: Running }) {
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

  const next = now ? goOn(now, override, nodes, activeTier) : {
    node: override.node || tierAvail?.activeNode?.Name,
    harness: override.harness || tierAvail?.activeCandidate?.harness || harnesses[0] || "codex",
    model: override.model || tierAvail?.activeCandidate?.model || "",
    effort: override.effort || tierAvail?.activeCandidate?.effort || "",
  };
  const { node: effectiveNode = "auto", harness: effectiveHarness, model: effectiveModel } = next;
  const shortModelLabel = effectiveModel && effectiveModel !== "default"
    ? effectiveModel
    : HARNESS_DISPLAY[effectiveHarness]?.label || harnessDisplayName(effectiveHarness);

  const runner = useMemo(
    () => resolveHarness(nodes, effectiveNode === "auto" ? "" : effectiveNode, effectiveHarness),
    [nodes, effectiveNode, effectiveHarness],
  );
  const catalog = runner?.Capabilities?.catalog;
  const defaultModel = catalog?.default_model || "CLI";
  const efforts = effortsForSelection(catalog, effectiveModel);
  const effectiveEffort = efforts.includes(next.effort) ? next.effort : "";
  return { activeTier, isOverridden, onlineNodes, harnesses, effectiveNode, effectiveHarness, effectiveModel, shortModelLabel, runner, catalog, defaultModel, efforts, effectiveEffort };
}
