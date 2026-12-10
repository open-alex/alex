import { Folder, FolderGit2 } from "lucide-react";
import { cn } from "../../lib/utils";

interface RepoKindIconProps {
  vcsType?: string | null;
  size?: number;
  className?: string;
  /** Optional monochrome recessed tile container (`sm` = 32px, `md` = 36px). */
  tile?: "none" | "sm" | "md";
  tileClassName?: string;
}

/**
 * Single source of truth distinguishing Git repositories (`FolderGit2`) from plain
 * node-pinned host directories (`Folder`) in restrained monochrome styling across Alex.
 */
export function RepoKindIcon({
  vcsType,
  size,
  className,
  tile = "none",
  tileClassName,
}: RepoKindIconProps) {
  const isDir = (vcsType || "").trim().toLowerCase() === "directory";
  const Icon = isDir ? Folder : FolderGit2;
  const resolvedSize = size ?? (tile === "md" ? 18 : tile === "sm" ? 16 : 14);
  const strokeWidth = tile === "none" ? 1.65 : 1.55;
  const glyph = (
    <Icon
      width={resolvedSize}
      height={resolvedSize}
      strokeWidth={strokeWidth}
      aria-hidden="true"
      className={cn("shrink-0", className)}
    />
  );
  if (tile === "none") return glyph;
  return (
    <span
      title={isDir ? "普通目录（单主机）" : "Git 仓库"}
      className={cn(
        "inline-flex shrink-0 items-center justify-center rounded-[8px] bg-inset text-ink-2",
        tile === "md" ? "size-9" : "size-8",
        tileClassName,
      )}
    >
      {glyph}
    </span>
  );
}
