import { useQuery } from "@tanstack/react-query";
import { api } from "@/api/client";

/** 能选的目录：最近用过的和已知的仓库，按写着的字筛。 */
export function useDirs({ open, cwd, path, settled, nodeName, typed: input }: { open: boolean; cwd: string; path: string; settled: boolean; nodeName?: string; typed: string }) {
  const threads = useQuery({ queryKey: ["threads"], queryFn: api.threads, enabled: open }).data ?? [];
  const map = useQuery({ queryKey: ["repositoryMap"], queryFn: api.repositoryMap, enabled: open, retry: false }).data;
  const dirs = [
    ...threads.map(({ latest_session: s }) => ({ from: "used", dir: s?.cwd ?? "", device: s?.node_name ?? "" })),
    ...(map?.Groups ?? []).flatMap((g) => (g.Locations ?? []).map((l) => ({ from: "known", dir: l.Path, device: l.Name }))),
  ].filter((d, i, all) => d.dir && d.dir !== "." && (!settled || d.device === nodeName) && all.findIndex((o) => o.dir === d.dir && o.device === d.device) === i);
  const devices = new Set(dirs.map((d) => d.device)).size;
  // What is typed narrows the list down, too.
  const typed = input === path ? "" : input.trim().toLowerCase();
  const found = dirs.filter((d) => d.dir.toLowerCase().includes(typed));
  const isPicked = (d: { dir: string; device: string }) => d.dir === cwd && (devices === 1 || d.device === nodeName);
  return { dirs, found, isPicked, several: devices > 1 };
}
