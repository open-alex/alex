import { t } from "@lingui/core/macro";
import type { NodeInfo, VersionInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";

export function NodeState({ node, className }: { node: NodeInfo; className?: string }) {
  const online = node.Status === "online";
  return (
    <Badge size="sm" tone={online ? "success" : node.Refused ? "warning" : "neutral"} dot className={className}>
      {online ? t`在线` : node.Refused ? t`连不上` : t`离线`}
    </Badge>
  );
}

export function buildLabel(version: string, commit?: string): string {
  if (!commit || commit === "dev") return version;
  return `${version} · ${commit.replace(/^([0-9a-f]{8})[0-9a-f]+/, "$1").replace("-dirty", t`（有改动）`)}`;
}

function versionHint(node: NodeInfo, alex?: VersionInfo): string {
  if (node.Refused) return node.Refused;
  if (!node.Version) return node.Status === "online" ? t`这台设备要更新` : t`连上后才知道`;
  if (!alex) return "";
  if (node.Commit === "dev" || alex.commit === "dev") return t`没有提交号，看不出和 Alex 是不是同一版`;
  // Two builds of the same version can only be told apart, not put in order.
  const order = node.Version.localeCompare(alex.version, "en", { numeric: true });
  if (order < 0) return t`比 Alex 旧，要更新`;
  if (order > 0) return t`比 Alex 新`;
  return node.Commit === alex.commit ? "" : t`和 Alex 不是同一版`;
}

export function NodeVersion({ node, alex, className = "" }: { node: NodeInfo; alex?: VersionInfo; className?: string }) {
  const hint = versionHint(node, alex);
  return (
    <div className={`text-[11px] text-[var(--ink-3)] ${className}`} data-node-version={node.Name}>
      {node.Version ? buildLabel(node.Version, node.Commit) : t`版本未知`}
      {hint && (
        <span className={node.Status === "online" || node.Refused ? "text-[var(--attention-fg)]" : ""}>，{hint}</span>
      )}
    </div>
  );
}
