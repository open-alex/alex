import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Folder, GitBranch } from "lucide-react";
import { useState } from "react";
import { useLocation } from "wouter";
import { api, type Project, type RepositorySpares as Spares } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Confirm, Dialog } from "@/components/kit/dialog";
import { CheckField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Empty, Fold, Glyph, Row, Rows, Tag, type Tone } from "@/components/kit/parts";
import { useRefreshWork } from "@/components/MissionActions";
import { directoryKind } from "@/components/ProjectDirectoryBrowser";
import { Reading } from "@/components/Unread";
import { useDoing } from "@/components/kit/useDoing";
import { leading, same, short, withoutFolder, withoutRepository, type Places } from "../ProjectPlaces";
import { ProjectForm } from "../ProjectForm";
import { Recognize } from "./Recognize";

type Dir = Project["folders"][number];
type Repo = NonNullable<Project["repositories"]>[number];
/** 一行是一个目录。只登记了资料的仓库还没有目录，也占一行。 */
interface Spot { key: string; repo?: Repo; dir?: Dir }
type Ask = { what: "add" | "make" | "find" } | { what: "alias"; repo: Repo } | { what: "drop"; spot: Spot };

export function Place({ project: p }: { project: Project }) {
  const [, navigate] = useLocation(), [ask, setAsk] = useState<Ask>(), { busy, doing, run } = useDoing(), refresh = useRefreshWork();
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data;
  const map = useQuery({ queryKey: ["repositoryMap"], queryFn: api.repositoryMap, retry: false, gcTime: 0, enabled: !!p.repositories?.length }).data;
  const now: Places = { repos: p.repositories ?? [], folders: p.folders };
  const save = (next: Places, added: string[] = []) => api.saveProject({
    id: p.id, name: p.name, description: p.description, revision: p.revision, repositories: next.repos, folders: next.folders, map_revision: map?.State.Revision, repository_ids: added,
  }).then(refresh);
  const spots: Spot[] = [
    ...now.repos.flatMap((repo): Spot[] => {
      const dirs = now.folders.filter((f) => f.repository_id === repo.id);
      return dirs.length ? dirs.map((dir) => ({ key: dir.node_id + dir.path, repo, dir })) : [{ key: repo.id, repo }];
    }),
    ...now.folders.filter((f) => !now.repos.some((r) => r.id === f.repository_id)).map((dir) => ({ key: dir.node_id + dir.path, dir })),
  ];
  const lead = now.repos.find((r) => r.primary), first = lead ? spots.find((s) => s.repo?.id === lead.id) : spots.find((s) => s.dir && same(s.dir, now.folders[0]!)), able = spots.filter((s) => s.dir && !s.repo?.metadata_only).length;
  const shut = () => setAsk(undefined);
  const row = (s: Spot) => {
    const { repo: r, dir } = s, node = dir && nodes?.find((n) => n.ID === dir.node_id), g = r && map?.Groups?.find((g) => g.ID === r.id);
    const name = r ? r.alias || r.name || g?.Name || r.id : short(dir!.path), at = g?.Locations.find((l) => l.Node === dir?.node_id && l.Path === dir?.path);
    const ready = g?.Locations.some((l) => !l.DiscoveryOnly), only = !!r?.metadata_only, sole = s === first && able > 1;
    return (
      <Row key={s.key} hooks={{ "data-place": dir?.path ?? name }} lead={<Glyph>{r ? <GitBranch /> : <Folder />}</Glyph>}
        title={dir ? `${name} · ${node?.Name ?? t`设备不可用`}` : name}
        note={<Stack className="gap-0.5 break-all">
          <Text size="xs" tone="soft">{dir ? [dir.path, at?.Branch, !at?.Branch && dir.vcs !== "none" && directoryKind(dir.vcs)].filter(Boolean).join(" · ") : [r!.remote || g?.Remote || t`本地仓库`, t`只登记了资料，还不能在那里做`].join(" · ")}</Text>
          {r?.reason && <Text size="xs" tone="faint">{t`关联依据 · ${r.reason}`}</Text>}
        </Stack>}
        time={[node && node.Status !== "online" && t`不在线`, sole && t`默认`].filter(Boolean).join(" · ")}
        control={[only ? ready && <Button key="use" loading={doing === s.key} disabled={busy} onClick={() => run(() => save({ ...now, repos: now.repos.map((o) => o.id === r.id ? { ...o, metadata_only: false } : o) }, [r.id]), t`现在能在「${name}」里做了`, s.key)}>{t`改成能在那里做`}</Button>
          : dir && able > 1 && s !== first && <Button key="lead" variant="ghost" loading={doing === s.key} disabled={busy} onClick={() => run(() => save(leading(now, dir)), t`以后默认在「${name}」里做`, s.key)}>{t`设为默认`}</Button>]}
        menu={[
          r && { label: t`打开仓库`, onSelect: () => navigate("/nodes?view=repo&repo=" + encodeURIComponent(r.id)) },
          r && { label: t`改叫法`, onSelect: () => setAsk({ what: "alias", repo: r }) },
          { label: t`移除`, danger: true, divider: !!r, onSelect: () => setAsk({ what: "drop", spot: s }) },
        ]} />
    );
  };
  return (
    <>
      {spots.length ? (
        <Sec name={t`在哪里做`}
          acts={<><Button onClick={() => setAsk({ what: "add" })}>{t`添加仓库或目录`}</Button><Button variant="ghost" onClick={() => setAsk({ what: "find" })}>{t`让 Agent 找相关仓库`}</Button></>}>
          {spots.map(row)}
          {able > 1 && <Text block size="xs" tone="faint" className="px-3 py-2">{t`没说在哪做时，用标着默认的那个。`}</Text>}
        </Sec>
      ) : (
        <Empty icon={<Folder />} title={t`还没有做事的地方`} note={t`每条对话的文件各放各的，互相看不到。建一个目录，或者选一个已有的，就能放在一起。`}
          action={<><Button variant="primary" onClick={() => setAsk({ what: "make" })}>{t`建目录`}</Button><Button onClick={() => setAsk({ what: "add" })}>{t`选已有的`}</Button><Button variant="ghost" onClick={() => setAsk({ what: "find" })}>{t`让 Agent 找相关仓库`}</Button></>} />
      )}
      <Takers project={p} />
      {(ask?.what === "add" || ask?.what === "make") && <ProjectForm add value={p} where={ask.what === "make" ? "new" : undefined} onClose={shut} />}
      {ask?.what === "find" && <Recognize project={p} onClose={shut} />}
      {ask?.what === "alias" && <Alias repo={ask.repo} save={(alias) => save({ ...now, repos: now.repos.map((r) => r.id === ask.repo.id ? { ...r, alias } : r) })} onClose={shut} />}
      {ask?.what === "drop" && <Drop spot={ask.spot} now={now} leads={ask.spot === first || (!!ask.spot.repo && ask.spot.repo.id === lead?.id)} project={p.name} save={save} onClose={shut} />}
    </>
  );
}

function Alias({ repo, save, onClose }: { repo: Repo; save: (alias: string) => Promise<unknown>; onClose: () => void }) {
  const [alias, setAlias] = useState(repo.alias), { busy, run } = useDoing();
  return (
    <Dialog open size="sm" onOpenChange={(open) => { if (!open) onClose(); }} title={t`改叫法`} note={t`只在这个项目里用。说这个名字，Alex 就知道是 ${repo.name || repo.alias}。`}
      foot={<><Button onClick={onClose}>{t`取消`}</Button><Button variant="primary" loading={busy} disabled={!alias.trim() || alias.trim() === repo.alias} onClick={() => run(async () => { await save(alias.trim()); onClose(); })}>{t`保存`}</Button></>}>
      <TextField name={t`叫法`} value={alias} onChange={setAlias} />
    </Dialog>
  );
}

/** 移除的只是关联。同一个仓库有几个目录时，问清是一个还是全部。 */
function Drop({ spot: { repo, dir }, now, leads, project, save, onClose }: { spot: Spot; now: Places; leads: boolean; project: string; save: (next: Places) => Promise<unknown>; onClose: () => void }) {
  const many = !!repo && now.folders.filter((f) => f.repository_id === repo.id).length > 1, [one, setOne] = useState(many);
  const name = repo ? repo.alias || repo.name || repo.id : short(dir!.path), next = repo && !(one && dir) ? withoutRepository(now, repo.id) : withoutFolder(now, dir!);
  return (
    <Confirm open danger onOpenChange={(open) => { if (!open) onClose(); }} title={t`移除「${name}」？`} yes={t`移除`} onYes={() => save(next)}
      note={many && !one ? t`「${project}」不再关联这个仓库，在各台设备上的目录一起移除。` : t`「${project}」不再在这里做事。`}>
      {many && <CheckField name={t`只移除这一个目录`} note={dir!.path} checked={one} onChange={setOne} />}
      <Text block size="xs" tone="soft">{t`文件不动，别的项目里的关联也不变。`}{leads && next.repos.length + next.folders.length > 0 && t`剩下的第一个会变成默认。`}</Text>
    </Confirm>
  );
}

/** 代码只在一台设备上时，让别的设备也能接。每个仓库各选各的设备和分支。 */
function Takers({ project: p }: { project: Project }) {
  const git = p.folders.some((f) => f.vcs === "git"), [open, setOpen] = useState<string>();
  const spares = useQuery({
    queryKey: ["projectSpares", p.id],
    queryFn: () => api.projectSpares(p.id),
    enabled: git,
    // 第一次要把整个仓库取过去，做好了这里自己变。
    refetchInterval: (q) => (q.state.data?.repositories.some((r) => r.devices.some((d) => d.on && d.online && !d.ready && !d.problem)) ? 3000 : false),
  });
  const list = spares.data?.repositories, asked = list?.find((r) => r.id === open);
  if (!git || list?.length === 0) return null;
  const set = (r: Spares) => r.devices.some((d) => d.on), shown = list?.filter((r) => r.main || set(r)) ?? [], rest = list?.filter((r) => !shown.includes(r)) ?? [];
  const row = (r: Spares) => (
    <Row key={r.id} hooks={{ "data-spares": r.name }} lead={<Glyph><GitBranch /></Glyph>} title={r.name}
      note={<Stack className="gap-1">
        <Text size="xs" tone="soft">{[t`代码在 ${[r.home, ...r.devices.filter((d) => d.has).map((d) => d.name)].join(t`、`)}`, set(r) && (r.branch ? t`别的设备从 ${r.branch} 开始` : t`别的设备从默认分支开始`)].filter(Boolean).join(" · ")}</Text>
        {set(r) && <Flex wrap className="gap-x-3 gap-y-1">{r.devices.filter((d) => d.on).map((d) => {
          const [tone, word] = takes(d);
          return <Tag key={d.id} tone={tone} dashed={tone === "faint"}>{d.name} {word}</Tag>;
        })}</Flex>}
      </Stack>}
      control={[<Button key="set" onClick={() => setOpen(r.id)}>{t`调整`}</Button>]} />
  );
  return (
    <>
      <Sec name={t`哪些设备能接`} note={t`每个仓库单独设`}>
        {list ? shown.map(row) : <Reading of={spares} />}
      </Sec>
      {rest.length > 0 && <Stack className={shown.length ? "-mt-4" : ""}><Fold name={t`还没让别的设备接的仓库`} note={String(rest.length)} start={!shown.length}><Stack className="px-3"><Rows label={t`还没让别的设备接的仓库`}>{rest.map(row)}</Rows></Stack></Fold></Stack>}
      {asked && <Adjust key={asked.id} project={p} saved={asked} onClose={() => setOpen(undefined)} />}
    </>
  );
}
type Device = Spares["devices"][number];
const takes = (d: Device): [Tone, string] => !d.online ? ["faint", t`不在线`] : d.ready ? ["good", t`能接`] : d.problem ? ["bad", t`不能接`] : ["live", t`准备中`];
function spareLine(d: Device) {
  if (!d.on) return d.online ? "" : t`不在线`;
  if (d.problem) return d.ready ? t`能接活，但代码没更新成：${d.problem}` : t`还不能接：${d.problem}`;
  if (!d.online) return t`不在线`;
  return d.ready ? t`代码备好了` : t`正在准备代码…`;
}

function Adjust({ project, saved, onClose }: { project: Project; saved: Spares; onClose: () => void }) {
  // 打开后只看当时的选择：背后的状态还在变，不能盖掉正在改的。
  const [before] = useState(() => saved.devices.filter((d) => d.on).map((d) => d.id)), qc = useQueryClient(), { busy, run } = useDoing();
  const [on, setOn] = useState(before), [branch, setBranch] = useState(saved.branch);
  const changed = branch.trim() !== saved.branch || on.length !== before.length || on.some((id) => !before.includes(id));
  const offer = saved.devices.filter((d) => !d.has || d.on);
  return (
    <Dialog open onOpenChange={(open) => { if (!open) onClose(); }} title={t`哪些设备能接「${saved.name}」`} note={t`只管这一个仓库。选中的设备会留一份代码。是私有仓库又有写权限时，Alex 会自动同步任务分支，其他情况在对话里说明提交留在哪。`}
      foot={<><Button onClick={onClose}>{t`取消`}</Button><Button variant="primary" disabled={!changed} loading={busy} onClick={() => run(async () => {
        qc.setQueryData(["projectSpares", project.id], await api.saveProjectSpares(project.id, saved.id, on, branch.trim()));
        onClose();
      })}>{t`保存`}</Button></>}>
      {offer.length ? offer.map((d) => <CheckField key={d.id} name={d.name} note={spareLine(d)} checked={on.includes(d.id)} onChange={(yes) => setOn(yes ? [...on, d.id] : on.filter((id) => id !== d.id))} />) : <Text size="xs" tone="soft">{t`没有别的设备。到「设备」里接一台，就能选它。`}</Text>}
      <TextField name={t`从哪个分支开始`} value={branch} onChange={setBranch} placeholder={t`这个仓库的默认分支`} />
    </Dialog>
  );
}
