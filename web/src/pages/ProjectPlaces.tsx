import { t } from "@lingui/core/macro";
import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Folder, FolderOpen, GitBranch, X } from "lucide-react";
import { api, type Project, type RepoSelection, type RepositoryMapData } from "@/api/client";
import { Button, IconButton, Jump } from "@/components/kit/button";
import { Find } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Glyph, Row, Rows } from "@/components/kit/parts";
import { ProjectDirectoryBrowser } from "@/components/ProjectDirectoryBrowser";
import { PickDevice, usualDevice } from "./NewDirectory";

type Repo = NonNullable<RepositoryMapData["Groups"]>[number];
type Dir = Project["folders"][number];
/** 一个项目做事的地方：仓库，和不属于哪个仓库的目录。 */
export type Places = { repos: RepoSelection[]; folders: Dir[] };

export const same = (a: Dir, b: Dir) => a.node_id === b.node_id && a.path === b.path;
export const short = (path: string) => path.split("/").filter(Boolean).pop() || path;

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

export const withoutFolder = ({ repos, folders }: Places, f: Dir) => settled({ repos, folders: folders.filter((o) => !same(o, f)) });
/** 没说在哪做时就在这里：一个仓库，或者一个目录。同一个仓库有几个目录时，它排在前面。 */
export const leading = ({ repos, folders }: Places, to: string | Dir): Places => typeof to === "string"
  ? { folders, repos: repos.map((r) => ({ ...r, primary: r.id === to })) }
  : { repos: repos.map((r) => ({ ...r, primary: !!to.repository_id && r.id === to.repository_id })), folders: [to, ...folders.filter((o) => !same(o, to))] };

/** 选好的那几个。fresh 是只列这次新加的。 */
export function ChosenPlaces({ places, update, fresh }: { places: Places; update: (next: Places) => void; fresh?: Project }) {
  const inventory = useQuery({ queryKey: ["repositoryMap"], queryFn: api.repositoryMap, retry: false, gcTime: 0 });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const { repos, folders } = places;
  const loose = folders.filter((f) => !f.repository_id);
  const shown = { repos: repos.filter((r) => !fresh?.repositories?.some((o) => o.id === r.id)), loose: loose.filter((f) => !fresh?.folders.some((o) => same(o, f))) };
  if (!shown.repos.length && !shown.loose.length) return null;
  const device = (id: string) => nodes.data?.find((n) => n.ID === id)?.Name ?? t`设备不可用`;
  const leads = repos.find((r) => r.primary)?.id;
  const several = repos.length + loose.length > 1;
  const row = (key: string, name: string, icon: React.ReactNode, note: React.ReactNode, isDefault: boolean, lead: (() => void) | undefined, drop: () => void) => (
    <Row key={key} hooks={{ "data-place": name }} lead={<Glyph>{icon}</Glyph>} title={name} note={note} control={[
      several && (isDefault
        ? <Text key="is" size="xs" tone="faint" className="px-2">{t`默认`}</Text>
        : lead && <Button key="lead" variant="ghost" aria-label={t`默认在 ${name} 里做`} onClick={lead}>{t`设为默认`}</Button>),
      <IconButton key="drop" label={t`移除 ${name}`} icon={<X />} onClick={drop} />,
    ]} />
  );
  return (
    <Rows label={t`已选的地方`}>
      {shown.repos.map((r) => {
        const g = inventory.data?.Groups?.find((g) => g.ID === r.id);
        const open = g?.Locations.filter((l) => !l.DiscoveryOnly) ?? [];
        const dirs = folders.filter((f) => f.repository_id === r.id);
        const devices = [...new Set(dirs.length ? dirs.map((f) => device(f.node_id)) : open.map((l) => l.Name))].join(t`、`);
        const onlyRead = r.metadata_only || (!!g && !open.length);
        const words = [g?.Remote || r.remote || t`本地仓库`, devices, onlyRead && t`仅资料关联，还不能在那里做`, !g && inventory.data && !dirs.length && t`当前清单里没有`].filter(Boolean).join(" · ");
        return row(r.id, r.alias || g?.Name || r.name || r.id, <GitBranch />, <Stack className="break-all">{words}{r.reason && <Text size="xs" tone="soft">{t`关联依据 · ${r.reason}`}</Text>}</Stack>,
          r.id === leads, onlyRead ? undefined : () => update(leading(places, r.id)), () => update(withoutRepository(places, r.id)));
      })}
      {shown.loose.map((f) => row(f.node_id + f.path, short(f.path), <Folder />, <Stack className="break-all">{device(f.node_id)} · {f.path}</Stack>, !leads && same(folders[0]!, f),
        () => update(leading(places, f)), () => update(withoutFolder(places, f))))}
    </Rows>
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
  return (
    <Stack className="gap-3">
      <Flex><Find grow hint={t`搜仓库或粘贴路径`} value={q} onChange={setQ} onKeyDown={(e) => {
        if (e.key === "Enter" && path) {
          e.preventDefault();
          setOpen(path);
        }
      }} /></Flex>
      {path ? (
        <Rows><Row lead={<Glyph><FolderOpen /></Glyph>} title={t`打开 ${path}`} onOpen={() => setOpen(path)} /></Rows>
      ) : found.length > 0 ? (
        <Stack className="gap-1">
          <Rows label={t`可以添加的仓库`}>
            {found.slice(0, FIRST).map((g) => (
              <Row key={g.ID} hooks={{ "data-repository": g.Name }} lead={<Glyph><GitBranch /></Glyph>} title={g.Name}
                note={<Stack className="break-all">{g.Remote || t`本地仓库 · ${g.Locations[0]?.Name}`}{why.has(g.ID) && <Text size="xs">{why.get(g.ID)}</Text>}</Stack>}
                control={[<Button key="add" aria-label={t`添加 ${g.Name}`} onClick={() => add(g)}>{t`添加`}</Button>]} />
            ))}
          </Rows>
          {found.length > FIRST && <Text size="xs" tone="faint">{t`还有 ${found.length - FIRST} 个，输入名字找`}</Text>}
        </Stack>
      ) : inventory.data && (
        <Text block size="xs" tone="soft">{groups.length ? t`没有别的仓库了。` : t`还没有仓库清单。`}{" "}<Jump to="/nodes?view=repo">{t`到「仓库」页扫描设备`}</Jump></Text>
      )}
      {open === undefined ? (
        <Flex className="k-head"><Button variant="ghost" icon={<FolderOpen />} onClick={() => setOpen("")}>{t`到设备上找目录`}</Button></Flex>
      ) : node && (
        <>
          <PickDevice nodes={nodes.data ?? []} value={node.ID} onChange={(id) => {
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
      {(inventory.error || nodes.error) && <Text block role="alert" size="xs" tone="bad">{(inventory.error || nodes.error)!.message}</Text>}
    </Stack>
  );
}
