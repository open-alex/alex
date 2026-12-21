import type { ComponentType, SVGProps } from "react";
import {
  Audio,
  BracketsSky,
  BracketsYellow,
  CLang,
  CodeOrange,
  Cplus,
  Csv,
  Database,
  Docker,
  Document,
  Gear,
  Gif,
  Git,
  Go,
  GoMod,
  H,
  Ignore,
  Image as ImageIcon,
  Java,
  Js,
  Lock,
  MDX,
  Markdown,
  Node,
  PDF,
  Proto,
  Python,
  Reactjs,
  Reactts,
  Readme,
  Rust,
  SVG,
  Sass,
  Shell,
  Swift,
  Text,
  Tsconfig,
  TypeScript,
  Video,
  XML,
  Yaml,
} from "@react-symbols/icons/files";

type FileIconComponent = ComponentType<SVGProps<SVGSVGElement>>;

const EXACT_NAME_ICONS: Record<string, FileIconComponent> = {
  "go.mod": GoMod,
  "go.sum": GoMod,
  dockerfile: Docker,
  makefile: Shell,
  "package.json": Node,
  "package-lock.json": Lock,
  "pnpm-lock.yaml": Lock,
  "yarn.lock": Lock,
  "cargo.lock": Lock,
  "tsconfig.json": Tsconfig,
  ".gitignore": Ignore,
  ".gitattributes": Git,
  "cargo.toml": Rust,
  "readme.md": Readme,
};

const EXT_ICONS: Record<string, FileIconComponent> = {
  go: Go,
  tsx: Reactts,
  jsx: Reactjs,
  ts: TypeScript,
  mts: TypeScript,
  cts: TypeScript,
  js: Js,
  mjs: Js,
  cjs: Js,
  py: Python,
  rs: Rust,
  json: BracketsYellow,
  jsonc: BracketsYellow,
  yaml: Yaml,
  yml: Yaml,
  toml: Gear,
  md: Markdown,
  mdx: MDX,
  css: BracketsSky,
  scss: Sass,
  sass: Sass,
  html: CodeOrange,
  htm: CodeOrange,
  sh: Shell,
  bash: Shell,
  zsh: Shell,
  sql: Database,
  svg: SVG,
  png: ImageIcon,
  jpg: ImageIcon,
  jpeg: ImageIcon,
  webp: ImageIcon,
  gif: Gif,
  mp4: Video,
  webm: Video,
  mov: Video,
  mp3: Audio,
  wav: Audio,
  m4a: Audio,
  pdf: PDF,
  xml: XML,
  proto: Proto,
  c: CLang,
  h: H,
  cpp: Cplus,
  cc: Cplus,
  cxx: Cplus,
  hpp: Cplus,
  java: Java,
  swift: Swift,
  csv: Csv,
  txt: Text,
  log: Text,
  env: Gear,
};

function cleanBasename(raw?: string): string {
  if (!raw) return "";
  const clean = raw.replace(/\\/g, "/").trim().split(/[?#]/)[0];
  const strippedLine = clean.replace(/:\d+(?::\d+)?$/, "").replace(/#L\d+(?:-L?\d+)?$/i, "");
  const idx = strippedLine.lastIndexOf("/");
  return idx >= 0 && idx < strippedLine.length - 1 ? strippedLine.slice(idx + 1) : strippedLine;
}

function resolveFileIcon(raw?: string): FileIconComponent | null {
  const base = cleanBasename(raw).toLowerCase();
  if (!base) return null;
  if (EXACT_NAME_ICONS[base]) return EXACT_NAME_ICONS[base];
  if (base.startsWith(".env")) return Gear;
  if (base.startsWith("dockerfile.")) return Docker;
  const dot = base.lastIndexOf(".");
  if (dot > 0 && dot < base.length - 1) {
    const ext = base.slice(dot + 1);
    if (EXT_ICONS[ext]) return EXT_ICONS[ext];
  }
  return null;
}

/** Returns true when a tool target looks like a concrete file path or recognized filename. */
export function isLikelyFilePath(raw?: string): boolean {
  if (!raw) return false;
  const s = raw.trim();
  if (!s || s.includes("\n")) return false;
  if (resolveFileIcon(s)) return true;
  if (s.includes("/") && !s.startsWith("http://") && !s.startsWith("https://")) {
    const base = cleanBasename(s);
    return base.includes(".") && !base.endsWith(".");
  }
  return false;
}

export function FileTypeIcon({
  path,
  size = 14,
  className = "",
}: {
  path?: string;
  size?: number;
  className?: string;
}) {
  const Comp = resolveFileIcon(path) ?? Document;
  return (
    <Comp
      width={size}
      height={size}
      aria-hidden="true"
      className={`inline-block shrink-0 ${className}`}
      style={{ width: size, height: size }}
    />
  );
}
