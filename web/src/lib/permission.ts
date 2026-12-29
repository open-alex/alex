import { t } from "@lingui/core/macro";
import type { HarnessCapabilityMatrix, PermissionMode, TierInEffect } from "@/api/client";

export type Tier = Exclude<PermissionMode, "plan">;

// Shown only when the Hub has no saved choice. Send only explicit overrides.
export const initialPermission: Tier = "bypass";

/** What the owner chooses from, everywhere the same. Alex itself also reads without changing anything. */
export const permissionTiers: { id: Tier; name: string; text: string }[] = [
  { id: "default", name: t`询问`, text: t`动手之前先问你` },
  { id: "auto", name: t`自动`, text: t`直接动手，有风险的一步会先检查` },
  { id: "bypass", name: t`完全放开`, text: t`什么都不问，也不检查` },
];

export function tierName(mode: PermissionMode): string {
  return permissionTiers.find((tier) => tier.id === mode)?.name ?? t`只读`;
}

/** The tier a program really works in. A device limited to certain directories goes by none of them. */
export function nameInEffect(mode: PermissionMode, actual?: TierInEffect | null): string {
  if (!actual) return tierName(mode);
  if (actual.unconfirmed) return t`未确认`;
  return actual.mode ? tierName(actual.mode) : t`按设备规则`;
}

/** What a program does in a tier, tried out with the program itself. */
export function tierNote(matrix: HarnessCapabilityMatrix | undefined, mode: PermissionMode) {
  return matrix?.permissions.find((p) => p.canonical === mode);
}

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
