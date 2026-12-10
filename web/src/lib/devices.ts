import type { NodeDTO, SystemInfoDTO } from "../api/client";

export const FILL_WARN = 0.75;
export const FILL_BAD = 0.9;

export type FoldedNodeTone = "ok" | "warn" | "bad" | "off";

export interface FoldedNodeStatus {
  kind: "revoked" | "offline" | "circuit_open" | "outdated" | "online";
  label: string;
  tone: FoldedNodeTone;
  /** Quiet healthy nodes suppress noisy green status chips on overview cards. */
  quiet: boolean;
}

export function nodeHasCapability(node: Pick<NodeDTO, "capabilities"> | null | undefined, cap: string): boolean {
  return Boolean(node?.capabilities?.includes(cap));
}

export function isLocalNode(node: NodeDTO, sys: SystemInfoDTO | null): boolean {
  if (node.id === "local-workstation") return true;
  if (sys?.hostname && node.hostname && sys.hostname.toLowerCase() === node.hostname.toLowerCase()) {
    return true;
  }
  return false;
}

const REQUIRED_NODE_CAPABILITIES = ["fs_browse", "repo_verify", "dir_mount"] as const;

export function isNodeRevoked(node: Pick<NodeDTO, "state" | "revoked">): boolean {
  return Boolean(node.revoked) || (node.state || "").toLowerCase() === "revoked";
}

/** Returns true only while a harness circuit is actively blocking scheduling (rate_limited / quota_exhausted). */
export function isHarnessTripped(state?: string | null): boolean {
  const s = (state || "").toLowerCase();
  return s === "rate_limited" || s === "quota_exhausted";
}

/** Folds Node online/revoked/circuit/capability state into a single prioritized status label. */
export function foldNodeStatus(node: NodeDTO): FoldedNodeStatus {
  const st = (node.state || "").toLowerCase();
  if (isNodeRevoked(node)) {
    return { kind: "revoked", label: "已吊销", tone: "off", quiet: false };
  }
  if (st !== "online") {
    return { kind: "offline", label: "离线", tone: "off", quiet: false };
  }
  const reported = (node.harness_health ?? []).filter((h) => Boolean(h.state));
  const unhealthy = reported.filter((h) => isHarnessTripped(h.state));
  if (unhealthy.length > 0) {
    const totalCount = Math.max(reported.length, node.harness_instances?.length ?? 0);
    const allUnhealthy = totalCount > 0 && unhealthy.length >= totalCount;
    return {
      kind: "circuit_open",
      label: allUnhealthy ? "执行器熔断" : "部分限流",
      tone: allUnhealthy ? "bad" : "warn",
      quiet: false,
    };
  }
  if (REQUIRED_NODE_CAPABILITIES.some((cap) => !nodeHasCapability(node, cap))) {
    return { kind: "outdated", label: "版本落后", tone: "warn", quiet: false };
  }
  return { kind: "online", label: "在线", tone: "ok", quiet: true };
}

function normalizeOSName(os?: string, osVersion?: string): string {
  const raw = (os || "").trim().toLowerCase();
  const ver = (osVersion || "").trim();
  if (raw === "darwin" || raw === "macos" || raw === "osx") {
    return ver ? `macOS ${ver}` : "macOS";
  }
  if (raw === "windows" || raw === "win32") {
    return ver ? `Windows ${ver}` : "Windows";
  }
  if (raw === "linux") {
    return ver || "Linux";
  }
  return ver || (os || "").trim();
}

function normalizeArch(arch?: string): string {
  const a = (arch || "").trim().toLowerCase();
  if (a === "aarch64") return "arm64";
  if (a === "x86_64") return "amd64";
  return a;
}

export function formatGiB(bytes?: number | null, digits = 1): string {
  if (!bytes || bytes <= 0) return "";
  const gib = bytes / (1024 ** 3);
  if (gib >= 1024) {
    const tib = gib / 1024;
    return `${Number(tib.toFixed(1))} TB`;
  }
  if (gib >= 100) return `${Math.round(gib)} GB`;
  const rounded = Number(gib.toFixed(digits));
  return `${rounded} GB`;
}

/**
 * Formats a normalized single-line hardware fact string strictly from reported OS/Node fields
 * (e.g. `macOS 26.1 · arm64 · 12 核 · 36 GB`). Missing fields are omitted; nothing is guessed from names.
 */
export function formatHostLine(input: {
  os?: string;
  osVersion?: string;
  arch?: string;
  cpuCores?: number;
  memTotalBytes?: number;
}): string {
  const parts: string[] = [];
  const osLabel = normalizeOSName(input.os, input.osVersion);
  if (osLabel) parts.push(osLabel);
  const arch = normalizeArch(input.arch);
  if (arch) parts.push(arch);
  if (input.cpuCores && input.cpuCores > 0) parts.push(`${input.cpuCores} 核`);
  if (input.memTotalBytes && input.memTotalBytes > 0) {
    parts.push(formatGiB(input.memTotalBytes, 0));
  }
  return parts.join(" · ");
}

export function nodeHostLine(node: NodeDTO): string {
  return formatHostLine({
    os: node.labels?.os,
    osVersion: node.os_version,
    arch: node.arch || node.labels?.arch,
    cpuCores: node.cpu_cores,
    memTotalBytes: node.mem_total_bytes,
  });
}

export function classifyEndpointRoute(rawUrl: string): string {
  const s = rawUrl.trim().toLowerCase();
  if (!s) return "";
  const tls = s.startsWith("https://");
  if (s.includes("127.0.0.1") || s.includes("localhost") || s.includes("[::1]")) {
    return tls ? "本机 · TLS" : "本机回环";
  }
  if (s.includes("0.0.0.0") || s.includes("[::]")) {
    return tls ? "本机监听 · TLS" : "本机监听";
  }
  if (/\/\/(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)/.test(s)) {
    return tls ? "局域网 · TLS" : "局域网";
  }
  if (s.includes(".ts.net")) {
    return tls ? "Tailnet · TLS" : "Tailnet";
  }
  return tls ? "公网 · TLS" : "HTTP";
}

export function formatVersionTag(version?: string, commit?: string): string {
  const rawV = (version || "").trim();
  const v = rawV.startsWith("v0.0.0-") ? "" : rawV;
  const c = (commit || "").trim();
  if (v && v !== "dev" && c) return `${v} (${c})`;
  if (c) return c;
  return v || "dev";
}

export function meterFillRatio(usedRatio: number): { pct: number; toneClass: string } {
  const clamped = Math.min(1, Math.max(0, usedRatio));
  const pct = Math.round(clamped * 100);
  if (clamped >= FILL_BAD) return { pct, toneClass: "bg-[var(--red)]" };
  if (clamped >= FILL_WARN) return { pct, toneClass: "bg-[var(--orange)]" };
  return { pct, toneClass: "bg-ink/70" };
}
