import { t } from "@lingui/core/macro";
import type { BootstrapTarget, NodeInfo } from "@/api/client";

export const PAIRING_TTL_SECONDS = 10 * 60;
export const PAIRING_WATCH_INTERVAL_MS = 3_000;
export const PAIRING_COUNTDOWN_MS = 1_000;
export const PAIRING_URGENT_MS = 90 * 1_000;
const NODE_ID_MAX_LENGTH = 32;
const NODE_ID_FALLBACK = "device";

export const BOOTSTRAP_PLATFORMS = [
  "darwin/arm64",
  "darwin/amd64",
  "linux/amd64",
  "linux/arm64",
] as const;

export type BootstrapPlatformKey = (typeof BOOTSTRAP_PLATFORMS)[number];

export const PLATFORM_LABELS: Record<BootstrapPlatformKey, string> = {
  "darwin/arm64": "macOS · Apple Silicon",
  "darwin/amd64": "macOS · Intel",
  "linux/amd64": "Linux · x86_64",
  "linux/arm64": "Linux · ARM64",
};

export function targetPlatformKey(t: Pick<BootstrapTarget, "goos" | "goarch">): BootstrapPlatformKey {
  return `${t.goos}/${t.goarch}`;
}

export function slugify(name: string): string {
  return name
    .normalize("NFKD")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, NODE_ID_MAX_LENGTH)
    .replace(/-+$/, "");
}

function uniqueNodeId(name: string, taken: Iterable<string>): string {
  const used = new Set(taken);
  const stem = slugify(name) || NODE_ID_FALLBACK;
  if (!used.has(stem)) return stem;
  for (let n = 2; ; n += 1) {
    const candidate = `${stem.slice(0, NODE_ID_MAX_LENGTH - String(n).length - 1)}-${n}`;
    if (!used.has(candidate)) return candidate;
  }
}

/** Where a pairing under this name lands. A known device stays itself: same row, same folder on that computer. */
export function pairTarget(name: string, nodes: readonly NodeInfo[]): { nodeId: string; folder: string; known?: NodeInfo } {
  const known = nodes.find((n) => n.Name === name);
  if (known) return { nodeId: known.ID, folder: known.ID.startsWith("nod_") ? name : known.ID, known };
  const nodeId = uniqueNodeId(name, nodes.flatMap((n) => [n.ID, n.Name]));
  return { nodeId, folder: nodeId };
}

export function shellQuote(value: string): string {
  return `'${value.replaceAll("'", `'\\''`)}'`;
}

export function pairCommand(input: {
  folder: string;
  name: string;
  hubUrl: string;
  token: string;
  binary?: "alex" | "~/.local/bin/alex";
  /** 前台跑，关掉终端就停。默认装成后台服务。 */
  foreground?: boolean;
  /** 允许总台远程换程序。前台配对的那一次带不了它。 */
  allowUpdate?: boolean;
}): string {
  // 令牌放在环境变量里：写成参数的话，那台机器上别的用户用 ps 看得到。
  return [
    `ALEX_PAIR_TOKEN=${shellQuote(input.token)} \\`,
    `  ${input.binary ?? "alex"} node ${input.foreground ? "up" : "install"} \\`,
    `  --node-id ${shellQuote(input.folder)} \\`,
    `  --name ${shellQuote(input.name)} \\`,
    `  --hub-url ${shellQuote(input.hubUrl)}${input.allowUpdate && !input.foreground ? " \\" : ""}`,
    ...(input.allowUpdate && !input.foreground ? ["  --allow-update"] : []),
  ].join("\n");
}

/** 已经接入过的设备：用它自己的凭据装成服务，在跑的前台进程会被接管，不用令牌。 */
export function serviceCommand(nodeId: string, allowUpdate = false): string {
  return `alex node install --node-id ${shellQuote(nodeId)}${allowUpdate ? " --allow-update" : ""}`;
}

/** 脚本装完按这几个变量打印下一步的命令。里面没有令牌。 */
type InstallStep = { bootstrapToken: string; hubUrl: string; folder: string; name: string; allowUpdate: boolean };

function nextStep(input: InstallStep): string[] {
  return [
    `ALEX_NODE_ID=${shellQuote(input.folder)}`,
    `ALEX_NODE_NAME=${shellQuote(input.name)}`,
    ...(input.allowUpdate ? ["ALEX_NODE_ALLOW_UPDATE=1"] : []),
  ];
}

export function bootstrapInstallCommand(input: InstallStep): string {
  return [
    "(",
    `  export ALEX_BOOTSTRAP_TOKEN=${shellQuote(input.bootstrapToken)}`,
    `  export ALEX_HUB_URL=${shellQuote(input.hubUrl)}`,
    ...nextStep(input).map((line) => `  export ${line}`),
    '  curl -fsSL -H "Authorization: Bearer $ALEX_BOOTSTRAP_TOKEN" \\',
    '    "$ALEX_HUB_URL/api/v1/nodes/pair/install.sh" | sh',
    ")",
  ].join("\n");
}

/** 配过对的设备换一次新版：脚本下载校验后接着把它装成后台服务，原来的配对保留。 */
export function updateCommand(input: { bootstrapToken: string; hubUrl: string; nodeId: string }): string {
  return [
    "(",
    `  export ALEX_BOOTSTRAP_TOKEN=${shellQuote(input.bootstrapToken)}`,
    `  export ALEX_HUB_URL=${shellQuote(input.hubUrl)}`,
    `  export ALEX_UPDATE_NODE=${shellQuote(input.nodeId)}`,
    ...(isPlainHttpUrl(input.hubUrl) ? [] : ["  export ALEX_NODE_ALLOW_UPDATE=1"]),
    '  curl -fsSL -H "Authorization: Bearer $ALEX_BOOTSTRAP_TOKEN" \\',
    '    "$ALEX_HUB_URL/api/v1/nodes/pair/install.sh" | sh',
    ")",
  ].join("\n");
}

export function bootstrapAuditCommand(input: InstallStep): string {
  const cleanHub = input.hubUrl.replace(/\/+$/, "");
  return [
    t`# 1. 先下载脚本到本地审查（脚本本身不含任何密钥）`,
    `curl -fsSL -H ${shellQuote(`Authorization: Bearer ${input.bootstrapToken}`)} \\`,
    `  ${shellQuote(`${cleanHub}/api/v1/nodes/pair/install.sh`)} -o /tmp/alex-install.sh`,
    "less /tmp/alex-install.sh",
    "",
    t`# 2. 确认无误后再执行（仅透传只读引导令牌）`,
    `ALEX_BOOTSTRAP_TOKEN=${shellQuote(input.bootstrapToken)} \\`,
    `ALEX_HUB_URL=${shellQuote(cleanHub)} \\`,
    ...nextStep(input).map((line) => `${line} \\`),
    "  sh /tmp/alex-install.sh && rm -f /tmp/alex-install.sh",
  ].join("\n");
}

export function sourceInstallCommand(): string {
  return [
    "mkdir -p ~/.local/bin && \\",
    "git clone --filter=blob:none https://github.com/open-alex/alex.git /tmp/alex-src && \\",
    "(cd /tmp/alex-src && go build -ldflags \"$(sh scripts/ldflags.sh)\" -o ~/.local/bin/alex ./cmd/alex) && \\",
    "rm -rf /tmp/alex-src && \\",
    'export PATH="$HOME/.local/bin:$PATH"',
  ].join("\n");
}

export function copyHostInstallCommand(platformHint?: string): string {
  const label = platformHint ? `（${platformHint}）` : "";
  return [
    t`# 在已有同系统同架构${label}的 Alex 主机上执行：`,
    "ssh user@target-host 'mkdir -p ~/.local/bin' && \\",
    'scp "$(command -v alex)" user@target-host:~/.local/bin/alex && \\',
    "ssh user@target-host 'chmod +x ~/.local/bin/alex'",
  ].join("\n");
}

export function cleanupNodeCommand(nodeId: string): string {
  return `rm -rf ~/.alex/nodes/${shellQuote(nodeId)}`;
}

export function detectBrowserPlatform(): BootstrapPlatformKey {
  if (typeof navigator === "undefined") return "darwin/arm64";
  const combined = `${navigator.platform ?? ""} ${navigator.userAgent ?? ""}`.toLowerCase();
  if (combined.includes("linux")) {
    return combined.includes("arm64") || combined.includes("aarch64") ? "linux/arm64" : "linux/amd64";
  }
  return "darwin/arm64";
}

export function chooseInitialPlatform(
  availableTargets: readonly BootstrapTarget[],
  detected: BootstrapPlatformKey,
): BootstrapPlatformKey {
  if (availableTargets.some((t) => targetPlatformKey(t) === detected)) return detected;
  const first = availableTargets[0];
  return first ? targetPlatformKey(first) : detected;
}

export function hubUrlFor(publicHubUrl: string | undefined, origin: string): string {
  const configured = publicHubUrl?.trim().replace(/\/+$/, "");
  return configured || origin.replace(/\/+$/, "");
}

export function isLoopbackUrl(raw: string): boolean {
  try {
    const h = new URL(raw).hostname.toLowerCase();
    return h === "127.0.0.1" || h === "localhost" || h === "::1" || h === "[::1]" || h === "0.0.0.0";
  } catch {
    return false;
  }
}

export function isPlainHttpUrl(raw: string): boolean {
  try {
    const p = new URL(raw);
    return p.protocol === "http:" && !isLoopbackUrl(raw);
  } catch {
    return false;
  }
}

export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return "0 B";
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${bytes} B`;
}

export function formatCountdown(remainingMs: number): string {
  const totalSec = Math.max(0, Math.ceil(remainingMs / 1000));
  if (totalSec <= 0) return "";
  const min = Math.floor(totalSec / 60);
  const sec = totalSec % 60;
  if (min <= 0) return t`${sec} 秒`;
  if (sec === 0) return t`${min} 分钟`;
  return t`${min} 分 ${sec} 秒`;
}

export type PairProgress = "waiting" | "paired" | "connected" | "expired";

export function pairProgress(pair: { nodeId: string; again: boolean }, nodes: readonly NodeInfo[] | undefined, expired: boolean): PairProgress {
  const node = nodes?.find((n) => n.ID === pair.nodeId);
  if (node?.Status === "online") return "connected";
  if (node && !pair.again) return "paired";
  return expired ? "expired" : "waiting";
}
