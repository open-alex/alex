import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { api, type Availability, type ModelCandidate, type ModelTier, type NodeInfo } from "@/api/client";
import { allDiscoveredHarnesses } from "./modelUtils";

export const program = (id: string) => {
  const key = id.trim().toLowerCase();
  return key === "claude" ? "cc" : key === "antigravity" ? "agy" : key;
};
export const sameModel = (a: string, b: string) => a.trim().toLowerCase() === b.trim().toLowerCase();

export const removed = (list: Availability, h: string, id: string) =>
  list.disabled_models.some((m) => program(m.harness) === program(h) && sameModel(m.model, id));

const empty: Availability = { disabled_harnesses: [], disabled_models: [] };

/** The Hub retains the device reports and the owner's saved order. Only pickers
 * see this view, so restoring an entry does not need a new device probe. */
export function useAvailability(devices: NodeInfo[]) {
  const query = useQuery({ queryKey: ["availability"], queryFn: api.availability });
  const list = query.data ?? empty;
  return { query, ...useMemo(() => choices(devices, list), [devices, list]) };
}

/** Keep saved automation and channel references visible, but unavailable
 * for dispatch if every candidate was removed. */
export function useUnavailableTiers(tiers: ModelTier[]) {
  const { data: nodes } = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const { blocked } = useAvailability(nodes ?? []);
  return useMemo(() => new Set(tiers.filter((tier) =>
    tier.candidates.length && tier.candidates.every(blocked)).map((tier) => tier.id)), [tiers, blocked]);
}

function choices(devices: NodeInfo[], list: Availability) {
  const off = (h: string) => list.disabled_harnesses.some((id) => program(id) === program(h));
  const restricted = (h: string) => list.disabled_models.some((m) => program(m.harness) === program(h));
  const disallowed = (h: string, id: string) => off(h) || removed(list, h, id);
  const harnesses = allDiscoveredHarnesses(devices).filter((h) => !off(h));
  const nodes = !list.disabled_models.length && !list.disabled_harnesses.length ? devices : devices.map((node) => ({
    ...node,
    Harnesses: node.Harnesses?.filter((h) => !off(h.Harness)).map((h) => {
      if (!restricted(h.Harness)) return h;
      const catalog = h.Capabilities?.catalog;
      const id = catalog?.default_model || catalog?.models?.find((m) => m.is_default)?.id;
      const defaultRemoved = !id || removed(list, h.Harness, id);
      const models = catalog?.models?.filter((m) => !removed(list, h.Harness, m.id));
      return { ...h, defaultRemoved, Capabilities: { ...h.Capabilities, catalog: {
        ...catalog, models, default_model: defaultRemoved ? undefined : id,
      } } };
    }) ?? null,
  }));
  // A default can differ by device. An explicit model still works on a
  // device whose own default was removed or is unknown.
  function blocked({ harness, model, allowed_node_ids: scope }: ModelCandidate) {
    if (off(harness)) return true;
    if (!restricted(harness)) return false;
    if (model && model !== "default") return removed(list, harness, model);
    return !nodes.some((n) => (!scope?.length || scope.includes(n.ID) || scope.includes(n.Name)) &&
      n.Harnesses?.some((h) => program(h.Harness) === program(harness) && !h.defaultRemoved));
  }
  const tiers = (all: ModelTier[]) => !list.disabled_models.length && !list.disabled_harnesses.length ? all :
    all.map((tier) => ({ ...tier, candidates: tier.candidates.filter((c) => !blocked(c)) }));
  return { list, nodes, harnesses, off, disallowed, blocked, tiers };
}
