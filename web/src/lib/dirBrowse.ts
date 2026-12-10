import type { ListNodeDirResponse } from "../api/client";

export interface DirCrumb {
  name: string;
  path: string;
}

export interface DirLookupOutcome {
  at: ListNodeDirResponse;
  /** Partial final path segment currently typed by the user when filtering the parent directory. */
  typed: string;
  /** Non-null when `rawPath` resolves cleanly to an existing directory (not filtering parent). */
  git: boolean | null;
}

/** Shortens `/Users/<name>` and `/home/<name>` prefixes to `~` (or exact matching `homeDir`). */
export function homeTilde(raw?: string | null, homeDir?: string | null): string {
  const s = (raw ?? "").trim();
  if (!s) return "";
  const cleanHome = (homeDir ?? "").trim().replace(/\/+$/, "");
  if (cleanHome && (s === cleanHome || s.startsWith(`${cleanHome}/`))) {
    return s === cleanHome ? "~" : `~${s.slice(cleanHome.length)}`;
  }
  return s.replace(/^\/(?:Users|home)\/[^/]+(?=\/|$)/, "~");
}

/** Splits an absolute POSIX path into clickable breadcrumb segments (collapsing homeDir to `~`). */
export function buildDirCrumbs(absPath: string, homeDir?: string): DirCrumb[] {
  const clean = absPath.trim().replace(/\/+$/, "") || "/";
  const cleanHome = (homeDir ?? "").trim().replace(/\/+$/, "");
  if (cleanHome && (clean === cleanHome || clean.startsWith(`${cleanHome}/`))) {
    const rest = clean.slice(cleanHome.length).replace(/^\/+/, "");
    const out: DirCrumb[] = [{ name: "~", path: cleanHome }];
    if (!rest) return out;
    let acc = cleanHome;
    for (const seg of rest.split("/").filter(Boolean)) {
      acc = `${acc}/${seg}`;
      out.push({ name: seg, path: acc });
    }
    return out;
  }
  if (clean === "/") return [{ name: "/", path: "/" }];
  const out: DirCrumb[] = [{ name: "/", path: "/" }];
  let acc = "";
  for (const seg of clean.split("/").filter(Boolean)) {
    acc = `${acc}/${seg}`;
    out.push({ name: seg, path: acc });
  }
  return out;
}

/**
 * Prefix-filtering directory lookup protocol: query `rawPath` directly; when it does not exist yet
 * and has a parent segment, step up to the parent directory and treat the tail as a prefix filter.
 */
export async function lookupNodeDir(
  fetchDir: (p: string) => Promise<ListNodeDirResponse>,
  rawPath: string,
): Promise<DirLookupOutcome> {
  const trimmed = rawPath.trim();
  const res = await fetchDir(trimmed);
  if (res.ok) {
    return { at: res, typed: "", git: trimmed === "" ? null : res.is_git };
  }
  if (res.error_code === "path_not_found" && trimmed && !trimmed.endsWith("/")) {
    const slash = trimmed.lastIndexOf("/");
    if (slash >= 0) {
      const parentQuery = slash === 0 ? "/" : trimmed.slice(0, slash);
      const tail = trimmed.slice(slash + 1);
      if (tail && tail !== "." && tail !== "..") {
        const parentRes = await fetchDir(parentQuery);
        if (parentRes.ok) {
          return { at: parentRes, typed: tail, git: null };
        }
      }
    }
  }
  return { at: res, typed: "", git: null };
}

/** Case-insensitive prefix match (falling back to substring match if typed length >= 2). */
export function filterDirEntries(
  at: ListNodeDirResponse,
  typed: string,
): ListNodeDirResponse["entries"] {
  const q = typed.trim().toLowerCase();
  const list = at.entries ?? [];
  if (!q) return list;
  const prefix = list.filter((e) => e.name.toLowerCase().startsWith(q));
  if (prefix.length > 0 || q.length < 2) return prefix;
  return list.filter((e) => e.name.toLowerCase().includes(q));
}

/** Maps browse result state into one of four precise Chinese empty notices. */
export function dirBrowseEmptyNote(
  at: ListNodeDirResponse,
  typed: string,
  shownCount: number,
): string | null {
  if (!at.ok) {
    switch (at.error_code) {
      case "permission_denied":
        return "没有该目录的读取权限。";
      case "sensitive_path_denied":
        return "出于节点安全策略，禁止浏览系统敏感目录或 Alex 内部数据目录。";
      case "not_a_directory":
        return "输入的路径不是目录。";
      case "path_not_found":
      default:
        return "该目录不存在，可返回上级或修改路径。";
    }
  }
  if (shownCount === 0) {
    return typed.trim()
      ? `未找到匹配「${typed.trim()}」的子目录。`
      : "该目录下没有可展开的子目录，可直接选用当前目录。";
  }
  return null;
}

/** Derives a safe display name from the trailing path segment (skipping `/` and `~`). */
export function nameFromPath(raw: string): string {
  const clean = raw.trim().replace(/\/+$/, "");
  if (!clean || clean === "/" || clean === "~") return "";
  const idx = clean.lastIndexOf("/");
  const base = idx >= 0 ? clean.slice(idx + 1) : clean;
  return base.replace(/\.git$/i, "").slice(0, 40);
}
