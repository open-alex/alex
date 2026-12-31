import { useMemo } from "react";
import type { ModelTier, NodeInfo } from "@/api/client";
import { computeTierAvailability, effortsForSelection, inScope, resolveCatalog, resolveHarness } from "@/components/models/modelUtils";
import { goOn, hasComposerOverride, type ComposerOverride, type Running } from "@/lib/choice";

/** Which program, device and model the next sentence goes to, with what the owner picked and what the tier picks for the rest. */
export function useRunner({ tiers, nodes, harnesses, selectedTierId, override, now }: { harnesses: string[]; tiers: ModelTier[]; nodes: NodeInfo[]; selectedTierId: string; override: ComposerOverride; /** 点开的那条对话正用着的。 */ now?: Running }) {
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
    const choices = candidates.length || !override.harness ? candidates
      : [{ harness: override.harness, effort: activeTier.candidates[0]?.effort, model: tiers.find(t => t.id === "workhorse")?.executor_models?.[override.harness] }];
    return computeTierAvailability({
      ...activeTier,
      candidates: choices.map(c => ({ ...c, model: override.model || c.model, effort: override.effort || c.effort })),
    }, eligible);
  }, [activeTier, tiers, nodes, override]);

  const isOverridden = hasComposerOverride(override);
  const onlineNodes = useMemo(() => nodes.filter((n) => n.Status === "online"), [nodes]);

  const next = now ? goOn(now, override, nodes, activeTier) : {
    node: override.node || tierAvail?.activeNode?.Name,
    harness: override.harness || tierAvail?.activeCandidate?.harness || harnesses[0] || "",
    model: override.model || tierAvail?.activeCandidate?.model || "",
    effort: override.effort || tierAvail?.activeCandidate?.effort || "",
  };
  const { node: effectiveNode = "auto", harness: effectiveHarness, model: effectiveModel } = next;

  const runner = useMemo(
    () => resolveHarness(nodes, effectiveNode === "auto" ? "" : effectiveNode, effectiveHarness),
    [nodes, effectiveNode, effectiveHarness],
  );
  const pool = !now && tierAvail?.activeCandidate ? inScope(nodes, tierAvail.activeCandidate) : nodes;
  const catalog = resolveCatalog(pool, override.node || now?.node || "", effectiveHarness);
  const defaultModel = catalog?.default_model || "CLI";
  const efforts = effortsForSelection(catalog, effectiveModel);
  const effectiveEffort = efforts.includes(next.effort) ? next.effort : "";
  return { activeTier, isOverridden, onlineNodes, harnesses, effectiveNode, effectiveHarness, effectiveModel, runner, catalog, defaultModel, efforts, effectiveEffort };
}
