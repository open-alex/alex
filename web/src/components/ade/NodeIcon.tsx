import { Cpu, Laptop, Monitor, Server } from "lucide-react";
import type { NodeDTO } from "../../api/client";
import { cn } from "../../lib/utils";

export type NodeIconStatus = "online" | "offline" | "warn" | "err" | "none";

interface NodeIconProps {
  node?: Pick<NodeDTO, "id" | "name" | "state" | "labels"> | null;
  nodeId?: string;
  size?: number;
  className?: string;
  /** Optional tiny corner indicator pinned to the icon's bottom-right edge (never replaces the icon). */
  status?: NodeIconStatus;
  /** Tailwind ring color matching the surface behind the icon so the status badge knocks out cleanly. */
  ringClassName?: string;
  /** Optional monochrome recessed tile container (`xs`=22px, `sm`=32px, `md`=36px). */
  tile?: "none" | "xs" | "sm" | "md";
  tileClassName?: string;
}

function resolveNodeKind(
  node?: Pick<NodeDTO, "id" | "name" | "labels"> | null,
  nodeId?: string,
): "darwin" | "windows" | "gpu" | "laptop" | "desktop" | "linux" | "generic" {
  const labels = node?.labels ?? {};
  const device = (labels.device || labels.form_factor || "").trim().toLowerCase();
  const os = (labels.os || "").trim().toLowerCase();
  const idAndName = `${node?.id ?? nodeId ?? ""} ${node?.name ?? ""}`.toLowerCase();

  if (device === "gpu" || (labels.gpu && labels.gpu !== "false" && labels.gpu !== "0")) {
    return "gpu";
  }
  if (device === "laptop" || device === "macbook") return "laptop";
  if (device === "desktop" || device === "workstation") {
    return os === "darwin" ? "darwin" : "desktop";
  }
  if (device === "server") return "linux";

  if (os === "darwin" || os === "macos" || os === "osx") return "darwin";
  if (os === "windows" || os === "win32") return "windows";
  if (os === "linux") {
    if (idAndName.includes("gpu") || idAndName.includes("cuda")) return "gpu";
    return "linux";
  }

  if (idAndName.includes("mac") || idAndName.includes("darwin") || idAndName.includes("apple")) {
    return "darwin";
  }
  if (idAndName.includes("win")) return "windows";
  if (idAndName.includes("gpu")) return "gpu";
  if (idAndName.includes("linux") || idAndName.includes("devbox") || idAndName.includes("srv")) {
    return "linux";
  }
  return "generic";
}

function AppleGlyph({ size, className }: { size: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="currentColor"
      aria-hidden="true"
      className={cn("shrink-0", className)}
    >
      <path d="M16.365 12.63c-.02-2.09 1.71-3.1 1.79-3.15-.98-1.43-2.5-1.62-3.04-1.65-1.28-.13-2.52.76-3.17.76-.66 0-1.66-.74-2.74-.72-1.4.02-2.7.82-3.42 2.08-1.47 2.55-.38 6.32 1.04 8.38.7 1.01 1.53 2.14 2.62 2.1 1.06-.04 1.46-.68 2.74-.68 1.28 0 1.64.68 2.75.66 1.14-.02 1.86-1.02 2.55-2.04.81-1.17 1.14-2.31 1.16-2.37-.03-.01-2.22-.85-2.24-3.37zM14.28 6.46c.58-.71.97-1.68.86-2.66-.83.03-1.85.56-2.44 1.26-.53.61-.99 1.6-.87 2.56.93.07 1.87-.47 2.45-1.16z" />
    </svg>
  );
}

function WindowsGlyph({ size, className }: { size: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="currentColor"
      aria-hidden="true"
      className={cn("shrink-0", className)}
    >
      <path d="M3 5.55 10.35 4.5v7.05H3V5.55zm8.2-1.18L21 3v8.55h-9.8V4.37zM3 12.45h7.35v7.05L3 18.45v-6zm8.2 0H21V21l-9.8-1.38v-7.17z" />
    </svg>
  );
}

function statusDotColor(status: NodeIconStatus): string {
  switch (status) {
    case "online":
      return "bg-[var(--green)]";
    case "warn":
      return "bg-[var(--orange)]";
    case "err":
      return "bg-[var(--red)]";
    case "offline":
      return "bg-ink-3";
    case "none":
      return "";
  }
}

/**
 * Renders a crisp monochrome operating-system or device glyph for an execution Node
 * instead of an ambiguous plain dot, with an optional micro corner status indicator.
 */
export function NodeIcon({
  node,
  nodeId,
  size = 14,
  className,
  status = "none",
  ringClassName = "ring-surface",
  tile = "none",
  tileClassName,
}: NodeIconProps) {
  const kind = resolveNodeKind(node, nodeId);
  const strokeWidth = 1.75;
  const label = node?.labels?.os ? `${node.name || node.id} (${node.labels.os})` : node?.name || nodeId || "node";

  let glyph: React.ReactNode;
  switch (kind) {
    case "darwin":
      glyph = <AppleGlyph size={size} />;
      break;
    case "windows":
      glyph = <WindowsGlyph size={Math.max(11, size - 1)} />;
      break;
    case "gpu":
      glyph = <Cpu size={size} strokeWidth={strokeWidth} aria-hidden="true" />;
      break;
    case "laptop":
      glyph = <Laptop size={size} strokeWidth={strokeWidth} aria-hidden="true" />;
      break;
    case "desktop":
      glyph = <Monitor size={size} strokeWidth={strokeWidth} aria-hidden="true" />;
      break;
    case "linux":
    case "generic":
      glyph = <Server size={size} strokeWidth={strokeWidth} aria-hidden="true" />;
      break;
  }

  if (tile !== "none") {
    const boxClass =
      tile === "md"
        ? "size-9 rounded-[8px]"
        : tile === "sm"
          ? "size-8 rounded-[8px]"
          : "size-[22px] rounded-[6px]";
    const dotPos = tile === "xs" ? "right-0.5 bottom-0.5" : "right-1 bottom-1";
    return (
      <span
        className={cn(
          "relative inline-flex shrink-0 items-center justify-center bg-inset text-ink-2",
          boxClass,
          className,
          tileClassName,
        )}
        title={label}
      >
        {glyph}
        {status !== "none" && (
          <span
            aria-hidden="true"
            className={cn(
              "absolute h-[6px] w-[6px] rounded-full ring-[1.5px]",
              dotPos,
              statusDotColor(status),
              ringClassName === "ring-surface" ? "ring-[var(--inset)]" : ringClassName,
            )}
          />
        )}
      </span>
    );
  }

  return (
    <span
      className={cn("relative inline-flex shrink-0 items-center justify-center", className)}
      title={label}
      style={{ width: size + 2, height: size + 2 }}
    >
      {glyph}
      {status !== "none" && (
        <span
          aria-hidden="true"
          className={cn(
            "absolute -right-0.5 -bottom-0.5 h-[6px] w-[6px] rounded-full ring-[1.5px]",
            statusDotColor(status),
            ringClassName,
          )}
        />
      )}
    </span>
  );
}
