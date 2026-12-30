import { MessageSquare, Terminal, type LucideIcon } from "lucide-react";
import antigravityUrl from "./assets/antigravity.svg";
import claudeUrl from "./assets/claude.svg";
import codexUrl from "./assets/codex.svg";
import cursorUrl from "./assets/cursor.svg";
import feishuUrl from "./assets/feishu.svg";
import geminiUrl from "./assets/gemini.svg";
import opencodeUrl from "./assets/opencode.svg";

export type ExecutorBrandId = "claude" | "codex" | "antigravity" | "gemini" | "cursor" | "opencode";
export type ChannelBrandId = "feishu";
export type LogoSize = "xs" | "sm" | "md" | "lg";

const EXECUTOR_LOGO_URL: Record<ExecutorBrandId, string> = {
  claude: claudeUrl,
  codex: codexUrl,
  antigravity: antigravityUrl,
  gemini: geminiUrl,
  cursor: cursorUrl,
  opencode: opencodeUrl,
};

const CHANNEL_LOGO_URL: Record<ChannelBrandId, string> = {
  feishu: feishuUrl,
};

export const HARNESS_DISPLAY: Record<string, { label: string; colorVar: string; hex: string }> = {
  cc: { label: "Claude Code", colorVar: "var(--brand-claude)", hex: "#d97757" },
  claude: { label: "Claude Code", colorVar: "var(--brand-claude)", hex: "#d97757" },
  codex: { label: "Codex", colorVar: "var(--brand-codex)", hex: "#6d5efc" },
  agy: { label: "Antigravity", colorVar: "var(--brand-agy)", hex: "#0e9f8e" },
  antigravity: { label: "Antigravity", colorVar: "var(--brand-agy)", hex: "#0e9f8e" },
  cursor: { label: "Cursor", colorVar: "var(--ink-2)", hex: "#26251e" },
  opencode: { label: "OpenCode", colorVar: "var(--ink-2)", hex: "#211e1e" },
  pi: { label: "Pi", colorVar: "var(--ink-3)", hex: "#6b7280" },
};

export function resolveExecutorBrand(harness?: string): ExecutorBrandId | undefined {
  const key = (harness ?? "").trim().toLowerCase();
  if (key === "cc" || key === "claude" || key === "claude-code") return "claude";
  if (key === "codex" || key === "openai") return "codex";
  if (key === "agy" || key === "antigravity") return "antigravity";
  if (key === "gemini" || key === "cursor" || key === "opencode") return key;
  return undefined;
}

/** 只要图，大小和位置由放它的地方定。没有图的执行器是空的。 */
export const executorArt = (harness?: string) => {
  const brand = resolveExecutorBrand(harness);
  return brand && EXECUTOR_LOGO_URL[brand];
};

export function resolveChannelBrand(channel?: string): ChannelBrandId | undefined {
  const key = (channel ?? "").trim().toLowerCase();
  if (key === "feishu" || key === "lark" || key === "lark_cli") return "feishu";
  return undefined;
}

export function stripAlexDelta(raw?: string): string {
  if (!raw) return "";
  return raw
    .replace(/<alex_delta>[\s\S]*?(?:<\/alex_delta>|$)/gi, "")
    .replace(/<external_data\b[^>]*>[\s\S]*?(?:<\/external_data>|$)/gi, "")
    .replace(/<external_data\b[\s\S]*$/gi, "")
    .replace(/\s+/g, " ")
    .trim();
}

const GLYPH_PX: Record<LogoSize, number> = {
  xs: 14,
  sm: 16,
  md: 20,
  lg: 28,
};

const TILE_PX: Record<LogoSize, number> = {
  xs: 18,
  sm: 22,
  md: 28,
  lg: 36,
};

const TILE_RADIUS: Record<LogoSize, number> = {
  xs: 5,
  sm: 6,
  md: 7,
  lg: 9,
};

interface LogoProps {
  size?: LogoSize;
  variant?: "tile" | "glyph";
  muted?: boolean;
  className?: string;
}

interface ProductLogoBaseProps extends LogoProps {
  src?: string;
  alt?: string;
  fallback: LucideIcon;
}

function ProductLogoBase({
  src,
  alt = "",
  fallback: Fallback,
  size = "sm",
  variant = "glyph",
  muted = false,
  className = "",
}: ProductLogoBaseProps) {
  const bare = variant === "glyph";
  const artPx = bare ? GLYPH_PX[size] : Math.max(12, Math.round(TILE_PX[size] * 0.64));
  const boxPx = TILE_PX[size];

  return (
    <span
      aria-hidden={alt ? undefined : true}
      className={`inline-flex shrink-0 items-center justify-center align-middle select-none ${className}`}
      style={{
        width: bare ? artPx : boxPx,
        height: bare ? artPx : boxPx,
        borderRadius: bare ? 0 : TILE_RADIUS[size],
        background: bare ? "transparent" : "var(--sunken)",
        border: bare ? "none" : "1px solid var(--border)",
        opacity: muted ? 0.45 : 1,
      }}
    >
      {src ? (
        <img
          src={src}
          alt={alt}
          width={artPx}
          height={artPx}
          decoding="async"
          draggable={false}
          style={{ width: artPx, height: artPx, objectFit: "contain", display: "block" }}
        />
      ) : (
        <Fallback
          size={artPx}
          strokeWidth={1.75}
          style={{ color: "var(--ink-2)", display: "block" }}
        />
      )}
    </span>
  );
}

export interface ExecutorLogoProps extends LogoProps {
  executor?: string;
}

export function ExecutorLogo({ executor, ...props }: ExecutorLogoProps) {
  const brand = resolveExecutorBrand(executor);
  return (
    <ProductLogoBase
      {...props}
      src={brand ? EXECUTOR_LOGO_URL[brand] : undefined}
      fallback={Terminal}
    />
  );
}

export interface ChannelLogoProps extends LogoProps {
  channel?: string;
}

export function ChannelLogo({ channel, ...props }: ChannelLogoProps) {
  const brand = resolveChannelBrand(channel);
  return (
    <ProductLogoBase
      {...props}
      src={brand ? CHANNEL_LOGO_URL[brand] : undefined}
      fallback={MessageSquare}
    />
  );
}
