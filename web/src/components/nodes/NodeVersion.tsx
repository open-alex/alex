import { t } from "@lingui/core/macro";
import type { HubStatus, NodeInfo, VersionInfo } from "@/api/client";
import { Text } from "@/components/kit/layout";
import type { Tone } from "@/components/kit/parts";
import { HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { healthBadgeMeta } from "@/components/models/modelUtils";
import { language, locale } from "@/i18n";
import { upgrading, waiting } from "./NodeUpgrade";

export const cannotConnect = (node: NodeInfo) => Boolean(node.Refused && !node.Refused.Stranger);
export const busy = (n: NodeInfo) => n.Status === "online" && (n.ActiveSlots ?? 0) > 0;
export const runnerName = (id: string) => HARNESS_DISPLAY[id]?.label ?? id;
export const nodeAt = (id: string) => "/nodes/" + encodeURIComponent(id);

/** 这台设备现在怎样：一个记号，一个词。 */
export function nodeState(n: NodeInfo): { tone: Tone; name: string } {
  if (upgrading(n)) return { tone: "live", name: n.Upgrade?.restart ? t`正在重启` : t`正在升级` };
  if (cannotConnect(n)) return { tone: "warn", name: t`连不上` };
  if (n.Status !== "online") return { tone: "faint", name: t`离线` };
  if (waiting(n)) return { tone: "live", name: n.Upgrade?.restart ? t`等做完重启` : t`等做完升级` };
  if (busy(n)) return { tone: "live", name: t`运行中` };
  if (n.Doing?.length) return { tone: "live", name: t`后台在忙` };
  return { tone: "good", name: n.ActiveSlots === 0 ? t`空闲` : t`在线` };
}

/** 要本人去看一眼的事，一行里说得下的那么一句。没有就是空的。 */
export function nodeConcern(n: NodeInfo): string {
  if (n.Upgrade?.state === "failed") return n.Upgrade.restart ? t`上次没有重启成` : t`上次升级没有成`;
  if (n.Upgrade?.state === "timeout") return t`重启后还没连回来`;
  if (n.Status !== "online") return "";
  const ill = n.Harnesses?.map((h) => ({ h, meta: healthBadgeMeta(h.Health, true, h.Status) })).find(({ meta }) => meta.tone === "warning" || meta.tone === "danger");
  if (ill) return `${runnerName(ill.h.Harness)} · ${ill.meta.label}`;
  return n.Service === "none" ? t`关掉终端就会断开` : "";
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

/** 从这一页就能把它换成 Alex 这一版：连着，不是随总台跑的，也没有比 Alex 新。 */
export const behind = (n: NodeInfo, alex?: VersionInfo) => !!alex && n.Status === "online" && !n.InHub && !upgrading(n) && !waiting(n)
  && (n.Version !== alex.version || n.Commit !== alex.commit) && (n.Version ?? "").localeCompare(alex.version, "en", { numeric: true }) <= 0;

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
export function startedWords(node: NodeInfo): string {
  if (!node.StartedAt && !node.Version && node.Status !== "online") return ""; // it may never have come, see versionHint
  const at = node.StartedAt && startTime(node.StartedAt);
  return !at ? t`没有上报程序启动时间` : node.Status === "online" ? t`程序 ${at} 启动` : t`上次连上时，程序是 ${at} 启动的`;
}

/** Which build runs there and, when it is not this one, how it differs. */
export function NodeVersion({ node, alex }: { node: NodeInfo; alex?: VersionInfo }) {
  const hint = versionHint(node, alex), loud = node.Status === "online" || !!node.Refused;
  return (
    <Text size="xs" data-node-version={node.Name}>
      {node.Version ? buildLabel(node.Version, node.Commit) : t`版本未知`}
      {hint && <Text size="xs" tone={loud ? "warn" : "soft"}>{language === "en" ? ", " : "，"}{hint}</Text>}
    </Text>
  );
}

/** Alex 自己从什么时候起是这一版，这次又是什么时候起的。 */
export const hubStarted = ({ started_at: started, version_since: since }: HubStatus) =>
  !started ? "—" : since ? t`这一版 ${startTime(since)} 换上，这次 ${startTime(started)} 启动。` : t`这次 ${startTime(started)} 启动。`;
