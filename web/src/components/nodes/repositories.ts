import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type NodeInfo, type Project, type RepositoryMapData, type RepositoryRemoval } from "@/api/client";

/** 某个仓库的地址。 */
export const repoAt = (id: string) => "/nodes?view=repo&repo=" + encodeURIComponent(id);

export const removing = (r: RepositoryRemoval) => r.State === "waits" || r.State === "runs";
/** 后台还有没做完的。 */
const working = (map?: RepositoryMapData) => !!map && (!!map.Scanning || !!map.Removals?.some(removing));

/** 交给后台，马上就回来。做到哪由清单带回来，离开这一页也照做。 */
export function useBackground() {
  const qc = useQueryClient();
  // 先停下正在读的那次：它是交出去之前的样子，晚到了会盖掉这一份。
  const put = async (next: (was?: RepositoryMapData) => RepositoryMapData | undefined) => {
    await qc.cancelQueries({ queryKey: ["repositoryMap"] });
    qc.setQueryData<RepositoryMapData>(["repositoryMap"], next);
  };
  const remove = async (input: Parameters<typeof api.removeRepositories>[0]) => {
    const { Removals } = await api.removeRepositories(input);
    await put((was) => was && { ...was, Removals });
  };
  return {
    scan: async (input: Record<string, unknown>) => { const map = await api.changeRepositoryMap({ ...input, Action: "scan", Later: true }); await put(() => map); },
    remove: (Items: { Node: string; Path: string; Seen: string }[]) => remove({ Items }),
    seenFailed: () => remove({ SeenFailed: true }),
  };
}

/** 扫到的和项目里登记过的仓库，合成一份清单。 */
export function useRepositories() {
  const inventory = useQuery({ queryKey: ["repositoryMap"], queryFn: api.repositoryMap, retry: false, gcTime: 0, refetchInterval: (q) => (working(q.state.data) ? 1000 : false) });
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects, retry: false });
  return { inventory, projects, repos: repositories(inventory.data?.Groups ?? [], projects.data ?? []) };
}

type Repo = NonNullable<RepositoryMapData["Groups"]>[number];
export type Repository = Repo & { projects: Project[] };
export type View = "all" | "project" | "device";
export type Group = {
  id: string;
  label: string;
  project?: Project;
  device?: NodeInfo;
  repos: Repository[];
};

// A saved association outlives a scan. Keep it visible without claiming a usable checkout.
export function repositories(groups: Repo[], projects: Project[]) {
  const all = new Map<string, Repository>();
  for (const g of groups) all.set(g.ID, { ...g, projects: [] });
  for (const project of projects) {
    for (const link of project.repositories ?? []) {
      if (!all.has(link.id))
        all.set(link.id, {
          ID: link.id,
          Name: link.name || link.alias,
          Remote: link.remote || "",
          Sessions: 0,
          Locations: [],
          projects: [],
        });
      all.get(link.id)!.projects.push(project);
    }
  }
  return Array.from(all.values());
}

export function repositoryTree(
  repos: Repository[],
  projects: Project[],
  nodes: NodeInfo[],
  view: View,
  filter: string,
) {
  const q = filter.trim().toLowerCase();
  const groups: Group[] = [];
  const byId = new Map<string, Group>();
  const loose: Group = {
    id: "loose",
    label: view === "all" ? "" : view === "project" ? t`未关联项目` : t`暂无可用设备`,
    repos: [],
  };
  if (view === "project") {
    for (const project of projects)
      byId.set(project.id, {
        id: project.id,
        label: project.name,
        project,
        repos: [],
      });
  } else if (view === "device") {
    for (const device of nodes)
      byId.set(device.ID, {
        id: device.ID,
        label: device.Name,
        device,
        repos: [],
      });
  }
  for (const repo of repos) {
    const ids =
      view === "all" ? [] : view === "project"
        ? repo.projects.map((p) => p.id)
        : new Set(repo.Locations.map((l) => l.Node));
    const parents = Array.from(ids)
      .map((id) => byId.get(id))
      .filter((g): g is Group => !!g);
    for (const group of parents.length ? parents : [loose]) {
      const matches = (parts: (string | undefined)[]) =>
        parts.some((part) => part?.toLowerCase().includes(q));
      if (
        !q ||
        matches([group.label, repo.Name, repo.Remote]) ||
        repo.projects.some(
          (p) =>
            (!group.project || group.project.id === p.id) &&
            matches([
              p.name,
              p.repositories?.find((r) => r.id === repo.ID)?.alias,
            ]),
        ) ||
        repo.Locations.some(
          (l) =>
            (!group.device || group.device.ID === l.Node) &&
            matches([l.Path, l.Name, l.Branch]),
        )
      )
        group.repos.push(repo);
    }
  }
  for (const g of byId.values())
    if (
      g.repos.length ||
      (g.project && (!q || g.label.toLowerCase().includes(q)))
    )
      groups.push(g);
  if (loose.repos.length) groups.push(loose);
  return groups;
}

export function selections(repos: Repository[], project?: Project) {
  const aliases = new Set(
    project?.repositories?.map((r) => r.alias.toLowerCase()),
  );
  return repos
    .filter(
      (r) => r.Locations.length && (!project || !r.projects.includes(project)),
    )
    .map((repo, index) => {
      let alias = repo.Name;
      for (let n = 2; aliases.has(alias.toLowerCase()); n++)
        alias = repo.Name + "-" + n;
      aliases.add(alias.toLowerCase());
      return {
        id: repo.ID,
        alias,
        primary: !project?.repositories?.length && index === 0,
      };
    });
}
