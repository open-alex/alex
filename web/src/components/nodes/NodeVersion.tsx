import { t } from "@lingui/core/macro";
import { language, locale } from "@/i18n";
import type { NodeInfo, VersionInfo } from "@/api/client";
import { NodeRestart } from "./NodeRestart";
import { NodeUpgrade } from "./NodeUpgrade";
import { Badge } from "@/components/affect/badge-clean";

export const cannotConnect = (node: NodeInfo) => Boolean(node.Refused && !node.Refused.Stranger);

export function NodeState({ node, className }: { node: NodeInfo; className?: string }) {
  const online = node.Status === "online";
  const barred = cannotConnect(node);
  return (
    <Badge size="sm" tone={online ? "success" : barred ? "warning" : "neutral"} dot className={className}>
      {online ? t`在线` : barred ? t`连不上` : t`离线`}
    </Badge>
  );
}

export function buildLabel(version: string, commit?: string): string {
  if (!commit || commit === "dev") return version;
  const short = commit.replace(/^([0-9a-f]{8})[0-9a-f]+/, "$1").replace("-dirty", t`（有改动）`);
  return version ? `${version} · ${short}` : short;
}

/** How a build differs from the Alex this page belongs to. Empty means it is the same one. */
export function buildHint(version: string, commit: string | undefined, alex: { version: string; commit: string }): string {
  if (commit === "dev" || alex.commit === "dev" || !(version || commit)) return t`没有提交号，看不出和 Alex 是不是同一版`;
  // Two builds of the same version can only be told apart, not put in order.
  const order = version ? version.localeCompare(alex.version, "en", { numeric: true }) : 0;
  if (order < 0) return t`比 Alex 旧，要更新`;
  if (order > 0) return t`比 Alex 新`;
  return commit === alex.commit ? "" : t`和 Alex 不是同一版`;
}

function versionHint(node: NodeInfo, alex?: VersionInfo): string {
  if (node.Refused) return node.Refused.Why;
  if (!node.Version) return node.Status === "online" ? t`这台设备要更新` : t`连上后才知道`;
  return alex ? buildHint(node.Version, node.Commit, alex) : "";
}

export function startTime(at: string): string {
  const then = new Date(at);
  return then.toLocaleString(locale, {
    year: then.getFullYear() === new Date().getFullYear() ? undefined : "numeric",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

/** Since when the program on a device is up. One that is away may have been started again since it said so. */
function NodeStarted({ node, className }: { node: NodeInfo; className: string }) {
  if (!node.StartedAt && !node.Version && node.Status !== "online") return null; // it may never have come, see versionHint
  const at = node.StartedAt && startTime(node.StartedAt);
  return (
    <div className={`text-[11px] text-[var(--ink-3)] ${className}`} data-node-started={node.Name}>
      {!at ? t`没有上报程序启动时间` : node.Status === "online" ? t`程序 ${at} 启动` : t`上次连上时，程序是 ${at} 启动的`}
    </div>
  );
}

export function NodeVersion({ node, alex, className = "" }: { node: NodeInfo; alex?: VersionInfo; className?: string }) {
  const hint = versionHint(node, alex);
  return (
    <>
      <div className={`text-[11px] text-[var(--ink-3)] ${className}`} data-node-version={node.Name}>
        {node.Version ? buildLabel(node.Version, node.Commit) : t`版本未知`}
        {hint && (
          <span className={node.Status === "online" || node.Refused ? "text-[var(--attention-fg)]" : ""}>{language === "en" ? ", " : "，"}{hint}</span>
        )}
      </div>
      <NodeStarted node={node} className={className} />
      <NodeUpgrade node={node} current={!!alex && node.Version === alex.version && node.Commit === alex.commit && node.Status === "online"} />
      <NodeRestart node={node} />
    </>
  );
}
