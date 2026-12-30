import type { ToolRunSummary } from "@/api/client";

export type Branch = {
  head: ToolRunSummary;
  children: (Branch | ToolRunSummary)[];
  count: number;
};

// Insert each branch where it was first seen, even when sibling events
// interleave or a short history window no longer contains its launch.
export function stepTree(steps: ToolRunSummary[]) {
  const byID = new Map<string, Branch>();
  const groups = new Map<ToolRunSummary, Branch>();
  const roots: ToolRunSummary[] = [];
  for (const step of steps) {
    const id = step.scope?.agent;
    if (!id) continue;
    let branch = byID.get(id);
    if (!branch) {
      branch = { head: { id, scope: step.scope, started_at: step.started_at }, children: [], count: 0 };
      byID.set(id, branch);
    }
    if (step.id === id) branch.head = step;
  }
  for (const step of steps) {
    const id = step.scope?.agent;
    if (!id) {
      roots.push(step);
      continue;
    }
    const branch = byID.get(id)!;
    if (!groups.has(branch.head)) {
      groups.set(branch.head, branch);
      const parent = byID.get(branch.head.scope?.parent ?? "");
      // A malformed parent cycle must never hide the whole branch.
      const seen = new Set([branch]);
      let ancestor = parent;
      while (ancestor && !seen.has(ancestor)) {
        seen.add(ancestor);
        ancestor = byID.get(ancestor.head.scope?.parent ?? "");
      }
      if (parent && !ancestor) parent.children.push(branch);
      else roots.push(branch.head);
    }
    if (step.id !== id) branch.children.push(step);
  }
  function count(branch: Branch): number {
    const n = branch.children.reduce((sum, item) => sum + ("head" in item ? count(item) + 1 : 1), 0);
    branch.count = Math.max(n, branch.head.scope?.calls ?? 0);
    return branch.count;
  }
  for (const step of roots) {
    const branch = groups.get(step);
    if (branch) count(branch);
  }
  return { roots, groups };
}
