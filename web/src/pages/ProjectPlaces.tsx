import { t } from "@lingui/core/macro";
import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, Folder, FolderOpen, GitBranch, X } from "lucide-react";
import { api, type Project, type RepoSelection, type RepositoryMapData } from "@/api/client";
import { ProjectDirectoryBrowser } from "@/components/ProjectDirectoryBrowser";
import { Issue, field, small } from "@/components/MissionActions";
import { DeviceSelect, usualDevice } from "./DeviceSelect";

type Repo = NonNullable<RepositoryMapData["Groups"]>[number];
type Dir = Project["folders"][number];
/** 一个项目做事的地方：仓库，和不属于哪个仓库的目录。 */
export type Places = { repos: RepoSelection[]; folders: Dir[] };

const same = (a: Dir, b: Dir) => a.node_id === b.node_id && a.path === b.path;
const short = (path: string) => path.split("/").filter(Boolean).pop() || path;
const link = "shrink-0 text-[12px] text-[var(--working-fg)] hover:underline";

/** 没说在哪做时在第一个：有主仓就是它，没有就是排在最前的目录。去掉了默认的，下一个顶上。 */
export function settled({ repos, folders }: Places): Places {
  if (repos.some((r) => r.primary) || !repos.length || (folders[0] && !folders[0].repository_id)) return { repos, folders };
  const next = folders[0]?.repository_id ?? repos[0]!.id;
  return { folders, repos: repos.map((r) => ({ ...r, primary: r.id === next })) };
}

export function withoutRepository({ repos, folders }: Places, id: string) {
  return settled({
    repos: repos.filter((r) => r.id !== id),
    folders: folders.filter((f) => f.repository_id !== id),
  });
}

/** 选好的那几个。编辑时能改项目里的叫法，也能单独去掉一个目录。 */
export function ChosenPlaces({ places, update, saved }: { places: Places; update: (next: Places) => void; saved?: Project }) {
  const inventory = useQuery({ queryKey: ["repositoryMap"], queryFn: api.repositoryMap, retry: false, gcTime: 0 });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const { repos, folders } = places;
  const loose = folders.filter((f) => !f.repository_id);
  if (!repos.length && !loose.length) return null;
  const device = (id: string) => nodes.data?.find((n) => n.ID === id)?.Name ?? t`设备不可用`;
  const leads = repos.find((r) => r.primary)?.id;
  const several = repos.length + loose.length > 1;
  const patch = (id: string, changes: Partial<RepoSelection>) => update({ folders, repos: repos.map((r) => (r.id === id ? { ...r, ...changes } : r)) });
  const row = (key: string, name: string, icon: React.ReactNode, sub: React.ReactNode, isDefault: boolean, lead: (() => void) | undefined, drop: () => void, more?: React.ReactNode) => (
    <li key={key} data-place={name} className="border-t border-[var(--hairline)] px-3 py-2 text-[13px] first:border-t-0">
      <div className="flex min-w-0 items-start gap-2">
        <span className="mt-0.5 shrink-0 text-[var(--ink-3)]">{icon}</span>
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 flex-wrap items-baseline gap-x-2">
            <strong className="min-w-0 break-all font-medium">{name}</strong>
            {several && (isDefault
              ? <span className="text-[12px] text-[var(--ink-2)]">{t`默认在这里做`}</span>
              : lead && <button type="button" className={link} aria-label={t`默认在 ${name} 里做`} onClick={lead}>{t`设为默认`}</button>)}
          </div>
          <div className={small + " break-all"}>{sub}</div>
          {more}
        </div>
        <button type="button" className="shrink-0 rounded-md p-1 text-[var(--ink-3)] hover:bg-[var(--fill)]" aria-label={t`移除 ${name}`} onClick={drop}><X size={14} /></button>
      </div>
    </li>
  );
  return (
    <ul className="overflow-hidden rounded-xl border border-[var(--border)]" aria-label={t`已选的地方`}>
      {repos.map((r) => {
        const g = inventory.data?.Groups?.find((g) => g.ID === r.id);
        const open = g?.Locations.filter((l) => !l.DiscoveryOnly) ?? [];
        const dirs = folders.filter((f) => f.repository_id === r.id);
        const devices = [...new Set(dirs.length ? dirs.map((f) => device(f.node_id)) : open.map((l) => l.Name))].join(t`、`);
        const onlyRead = r.metadata_only || (!!g && !open.length);
        const name = r.alias || g?.Name || r.name || r.id;
        return row(r.id, name, <GitBranch size={15} />, <>
          {g?.Remote || r.remote || t`本地仓库`}{devices && " · " + devices}
          {onlyRead && " · " + t`仅资料关联，还不能在那里做`}
          {!g && inventory.data && !dirs.length && " · " + t`当前清单里没有`}
        </>, r.id === leads, onlyRead ? undefined : () => update({ folders, repos: repos.map((x) => ({ ...x, primary: x.id === r.id })) }), () => update(withoutRepository(places, r.id)), <>
          {r.reason && <p className={small}>{t`关联依据 · ${r.reason}`}</p>}
          {r.metadata_only && open.length > 0 && <button type="button" className={link} onClick={() => patch(r.id, { metadata_only: false })}>{t`改成能在那里做`}</button>}
          {saved && (
            <details className="mt-1">
              <summary className={small + " cursor-pointer"}>{t`叫法和目录`}</summary>
              <input className={field + " my-1.5"} aria-label={t`仓库别名 ${g?.Name ?? r.name ?? name}`} value={r.alias} onChange={(e) => patch(r.id, { alias: e.target.value })} />
              {dirs.map((f) => (
                <div key={f.node_id + f.path} className="flex items-start gap-2 py-0.5 text-[12px]">
                  <span className="min-w-0 flex-1 break-all text-[var(--ink-2)]">{device(f.node_id)} · {f.path}</span>
                  {dirs.length > 1 && <button type="button" className={link} aria-label={t`移除目录 ${f.path}`} onClick={() => update({ repos, folders: folders.filter((o) => !same(o, f)) })}>{t`移除`}</button>}
                </div>
              ))}
            </details>
          )}
        </>);
      })}
      {loose.map((f) => row(f.node_id + f.path, short(f.path), <Folder size={15} />, <>{device(f.node_id)} · {f.path}</>, !leads && same(folders[0]!, f),
        () => update({ repos: repos.map((r) => ({ ...r, primary: false })), folders: [f, ...folders.filter((o) => !same(o, f))] }),
        () => update(settled({ repos, folders: folders.filter((o) => !same(o, f)) }))))}
    </ul>
  );
}

const FIRST = 5;

/** 从仓库清单里搜，粘贴路径，或者到设备上翻。 */
export function PickPlaces({ name, description, project, places, update }: {
  name: string;
  description: string;
  project?: Project;
  places: Places;
  update: (next: Places) => void;
}) {
  const inventory = useQuery({ queryKey: ["repositoryMap"], queryFn: api.repositoryMap, retry: false, gcTime: 0 });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const [q, setQ] = useState("");
  const [open, setOpen] = useState<string>(); // 从哪个路径翻起
  const [on, setOn] = useState<string>();
  const node = nodes.data?.find((n) => n.ID === on) ?? usualDevice(nodes.data) ?? nodes.data?.[0];
  const groups = inventory.data?.Groups ?? [];
  const { repos, folders } = places;

  // 名称、说明和已选的仓库里看得出相关的，排在前面，写明凭什么。
  const about = JSON.stringify({ Name: name.trim(), Description: description.trim(), Repos: repos.map((r) => r.id) });
  const [settledAbout, settle] = useState(about);
  useEffect(() => {
    const timer = setTimeout(() => settle(about), 350);
    return () => clearTimeout(timer);
  }, [about]);
  const revision = inventory.data?.State.Revision;
  const advice = useQuery({
    queryKey: ["repositoryAdvice", revision, project?.id, settledAbout],
    queryFn: () => api.suggestRepositories({ Action: "suggest", Revision: revision, Project: project?.id, ...JSON.parse(settledAbout) }),
    enabled: groups.length > 0,
    retry: false,
    placeholderData: (before) => before,
  });
  const why = new Map((advice.data?.Candidates ?? []).map((c) => [c.ID, c.Reasons.slice(0, 3).join(" · ").slice(0, 480)]));

  const path = /^[~/]/.test(q.trim()) ? q.trim() : "";
  const words = q.trim().toLowerCase();
  const found = groups
    .filter((g) => !repos.some((r) => r.id === g.ID) && [g.Name, g.Remote, ...g.Locations.map((l) => l.Name)].join(" ").toLowerCase().includes(words))
    .sort((a, b) => Number(why.has(b.ID)) - Number(why.has(a.ID)));
  const add = (g: Repo) => {
    const taken = [...repos.map((r) => r.alias), ...groups.filter((o) => o.ID !== g.ID).map((o) => o.Name)].some((n) => n.toLowerCase() === g.Name.toLowerCase());
    update(settled({ folders, repos: [...repos, { id: g.ID, alias: taken ? g.Name + "-" + g.ID.slice(0, 6) : g.Name, primary: false, reason: why.get(g.ID) }] }));
    setQ("");
  };
  const line = "flex w-full min-w-0 items-center gap-2 border-t border-[var(--hairline)] px-3 py-2 text-left text-[13px] first:border-t-0 hover:bg-[var(--fill)]";
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <input
        type="search"
        aria-label={t`搜仓库或粘贴路径`}
        placeholder={t`搜仓库，或粘贴目录路径`}
        className={field}
        value={q}
        onChange={(e) => setQ(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter" && path) {
            e.preventDefault();
            setOpen(path);
          }
        }}
      />
      {path ? (
        <button type="button" className={line + " rounded-xl border"} onClick={() => setOpen(path)}>
          <FolderOpen size={15} className="shrink-0 text-[var(--ink-3)]" />
          <span className="min-w-0 flex-1 break-all">{t`打开 ${path}`}</span>
          <ChevronRight size={14} className="shrink-0 text-[var(--ink-3)]" />
        </button>
      ) : found.length > 0 ? (
        <div className="overflow-hidden rounded-xl border border-[var(--border)]">
          {found.slice(0, FIRST).map((g) => (
            <button key={g.ID} type="button" className={line} data-repository={g.Name} onClick={() => add(g)}>
              <GitBranch size={15} className="shrink-0 text-[var(--ink-3)]" />
              <span className="min-w-0 flex-1">
                <span className="block truncate font-medium">{g.Name}</span>
                <span className={small + " block break-all"}>{g.Remote || t`本地仓库 · ${g.Locations[0]?.Name}`}</span>
                {why.has(g.ID) && <span className="block break-all text-[12px] text-[var(--working-fg)]">{why.get(g.ID)}</span>}
              </span>
              <span className="shrink-0 text-[12px] text-[var(--working-fg)]">{t`添加`}</span>
            </button>
          ))}
          {found.length > FIRST && <p className={small + " border-t border-[var(--hairline)] px-3 py-1.5"}>{t`还有 ${found.length - FIRST} 个，输入名字找`}</p>}
        </div>
      ) : inventory.data && (
        <p className={small}>
          {groups.length ? t`没有别的仓库了。` : t`还没有仓库清单。`}{" "}
          <a className="text-[var(--working-fg)] hover:underline" href="/repositories" target="_blank" rel="noreferrer">{t`到「仓库」页扫描设备 ↗`}</a>
        </p>
      )}
      {open === undefined ? (
        <button type="button" className={link + " self-start"} onClick={() => setOpen("")}>{t`到设备上找目录`}</button>
      ) : node && (
        <>
          <DeviceSelect label={t`设备`} nodes={nodes.data ?? []} value={node.ID} onChange={(id) => {
            setOn(id);
            setOpen("");
          }} />
          <ProjectDirectoryBrowser
            key={node.ID + open}
            nodeID={node.ID}
            name={node.Name}
            online={node.Status === "online"}
            initial={open}
            pick={t`用这个目录`}
            onSelect={(path, vcs) => {
              const dir = { node_id: node.ID, path, vcs };
              if (!folders.some((f) => same(f, dir))) update(settled({ repos, folders: [...folders, dir] }));
              setOpen(undefined);
              setQ("");
            }}
            onClose={() => setOpen(undefined)}
          />
        </>
      )}
      <Issue error={inventory.error || nodes.error} />
    </div>
  );
}
