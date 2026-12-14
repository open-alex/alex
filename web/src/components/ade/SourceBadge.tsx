import { useState, useSyncExternalStore } from "react";
import { BellRing, Clock, Monitor, Plug, Radio, Zap } from "lucide-react";

export interface SourceVisual {
  id: string;
  label: string;
  badgeClass: string;
  iconUrl?: string;
  Icon: typeof Monitor;
}

export interface ChannelSourceMeta {
  label?: string;
  iconUrl?: string;
}

/** Hub-native non-plugin event sources; channel plugins self-register icons via /api/v1/channels/plugins. */
const SYSTEM_SOURCES: Record<string, SourceVisual> = {
  alert: {
    id: "alert",
    label: "告警",
    badgeClass: "bg-rose-500/15 text-rose-600 dark:text-rose-400",
    Icon: BellRing,
  },
  cron: {
    id: "cron",
    label: "定时",
    badgeClass: "bg-purple-500/15 text-purple-600 dark:text-purple-400",
    Icon: Clock,
  },
  webhook: {
    id: "webhook",
    label: "Webhook",
    badgeClass: "bg-amber-500/15 text-amber-600 dark:text-amber-400",
    Icon: Zap,
  },
  mcp: {
    id: "mcp",
    label: "MCP",
    badgeClass: "bg-teal-500/15 text-teal-600 dark:text-teal-400",
    Icon: Plug,
  },
  web: {
    id: "web",
    label: "Web",
    badgeClass: "bg-inset text-ink-3 shadow-hairline",
    Icon: Monitor,
  },
};

export function normalizeSourceChannel(channel?: string | null): string {
  const clean = (channel ?? "").trim().toLowerCase();
  return clean || "web";
}

const channelMetaRegistry = new Map<string, ChannelSourceMeta>();
const registryListeners = new Set<() => void>();
let registryVersion = 0;

function subscribeChannelMeta(listener: () => void): () => void {
  registryListeners.add(listener);
  return () => {
    registryListeners.delete(listener);
  };
}

function getChannelMetaVersion(): number {
  return registryVersion;
}

/** Subscribes a React component to updates in plugin-registered channel labels and icons. */
export function useChannelMetaVersion(): number {
  return useSyncExternalStore(subscribeChannelMeta, getChannelMetaVersion, getChannelMetaVersion);
}

/** Replaces the dynamic channel label/icon catalog using descriptors returned by Alex Hub. */
export function setChannelMetaRegistry(
  plugins: ReadonlyArray<{ id: string; icon_url?: string }>,
  instances: ReadonlyArray<{ source_channel: string; display_name: string; icon_url?: string }>,
): void {
  channelMetaRegistry.clear();
  for (const p of plugins) {
    const key = normalizeSourceChannel(p.id);
    const iconUrl = (p.icon_url ?? "").trim() || undefined;
    if (key && iconUrl) {
      channelMetaRegistry.set(key, { iconUrl });
    }
  }
  for (const inst of instances) {
    const key = normalizeSourceChannel(inst.source_channel);
    const label = inst.display_name.trim() || undefined;
    const iconUrl = (inst.icon_url ?? "").trim() || undefined;
    if (key && (label || iconUrl)) {
      const prev = channelMetaRegistry.get(key);
      channelMetaRegistry.set(key, {
        label: label ?? prev?.label,
        iconUrl: iconUrl ?? prev?.iconUrl,
      });
    }
  }
  registryVersion += 1;
  for (const listener of registryListeners) {
    listener();
  }
}

export function getSourceVisual(channel?: string | null): SourceVisual {
  const id = normalizeSourceChannel(channel);
  const direct = channelMetaRegistry.get(id);
  const system = SYSTEM_SOURCES[id];
  if (system) {
    return {
      ...system,
      label: direct?.label || system.label,
      iconUrl: direct?.iconUrl,
    };
  }
  const colonIdx = id.indexOf(":");
  const base = colonIdx > 0 ? id.slice(0, colonIdx) : id;
  const instanceKey = colonIdx > 0 ? id.slice(colonIdx + 1) : "";
  const baseMeta = colonIdx > 0 ? channelMetaRegistry.get(base) : undefined;
  const iconUrl = direct?.iconUrl || baseMeta?.iconUrl;
  const label = direct?.label || (instanceKey ? `${base} · ${instanceKey}` : id);
  return {
    id,
    label,
    iconUrl,
    badgeClass: iconUrl
      ? "bg-surface text-ink shadow-hairline dark:bg-white/[0.08]"
      : "bg-inset text-ink-2 shadow-hairline",
    Icon: Radio,
  };
}

const OPAQUE_PREFIXED_ID = /^(ou|on|oc|cli|om)_[a-z0-9_-]{8,}$/i;
const OPAQUE_SLACK_ID = /^[UWCGD][A-Z0-9]{8,}$/;
const OPAQUE_NUMERIC_ID = /^\d{8,}$/;
const OPAQUE_TOKEN_ID = /^[a-z0-9_-]{16,}$/i;

/** Reports whether a raw provenance actor token looks like an opaque platform/machine identifier. */
export function isOpaqueActorId(value?: string | null): boolean {
  const s = (value ?? "").trim();
  if (!s || /\s/.test(s)) return false;
  if (OPAQUE_PREFIXED_ID.test(s) || OPAQUE_SLACK_ID.test(s) || OPAQUE_NUMERIC_ID.test(s)) {
    return true;
  }
  return OPAQUE_TOKEN_ID.test(s) && /\d/.test(s);
}

/** Strips opaque platform IDs (including individual parts of "sender · group" labels) for display surfaces. */
export function sanitizeActorLabel(actor?: string | null): string {
  const clean = (actor ?? "").trim();
  if (!clean) return "";
  return clean
    .split(" · ")
    .map((part) => part.trim())
    .filter((part) => part.length > 0 && !isOpaqueActorId(part))
    .join(" · ");
}

export function displaySourceActor(channel?: string | null, actor?: string | null): string {
  const readable = sanitizeActorLabel(actor);
  if (readable) return readable;
  if (normalizeSourceChannel(channel) === "web") return "本人";
  return "";
}

interface SourceGlyphProps {
  channel?: string | null;
  iconUrl?: string;
  className?: string;
}

/** Renders a channel plugin's registered icon strictly via <img>, falling back to a Lucide glyph on error. */
export function SourceGlyph({ channel, iconUrl, className = "size-3" }: SourceGlyphProps) {
  useChannelMetaVersion();
  const vis = getSourceVisual(channel);
  const resolvedUrl = (iconUrl ?? "").trim() || vis.iconUrl;
  const [failedUrl, setFailedUrl] = useState<string | null>(null);

  if (resolvedUrl && failedUrl !== resolvedUrl) {
    return (
      <img
        src={resolvedUrl}
        alt=""
        aria-hidden="true"
        loading="lazy"
        decoding="async"
        onError={() => setFailedUrl(resolvedUrl)}
        className={`shrink-0 rounded-[2px] object-contain ${className}`}
      />
    );
  }
  const Icon = vis.Icon;
  return <Icon className={`shrink-0 ${className}`} aria-hidden="true" />;
}

interface SourceBadgeProps {
  channel?: string | null;
  actor?: string | null;
  showActorInline?: boolean;
  className?: string;
}

export function SourceBadge({
  channel,
  actor,
  showActorInline = false,
  className = "",
}: SourceBadgeProps) {
  useChannelMetaVersion();
  const vis = getSourceVisual(channel);
  const actorLabel = showActorInline ? sanitizeActorLabel(actor) : "";

  return (
    <span
      className={`inline-flex max-w-full shrink-0 items-center gap-1 rounded-[5px] px-1.5 py-0.5 text-[10.5px] font-medium leading-none ${vis.badgeClass} ${className}`}
    >
      <SourceGlyph channel={channel} className={vis.iconUrl ? "size-3" : "size-2.5"} />
      <span className="shrink-0">{vis.label}</span>
      {actorLabel && (
        <>
          <span className="opacity-45">·</span>
          <span className="max-w-32 truncate font-normal">{actorLabel}</span>
        </>
      )}
    </span>
  );
}

export function inboxChannel(name: string) {
  return (
    (
      {
        lark: "飞书",
        feishu: "飞书",
        mail: "邮件",
        github: "GitHub",
        engine: "事项通知",
        timer: "定时提醒",
        frontdesk: "总台",
        web: "网页",
        api: "接口",
      } as Record<string, string>
    )[name] ||
    getSourceVisual(name).label ||
    name
  );
}
