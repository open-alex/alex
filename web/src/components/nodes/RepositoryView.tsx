import { t } from "@lingui/core/macro";
import { useQueryClient } from "@tanstack/react-query";
import { BookMarked, FolderGit2, Plus } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useLocation, useSearch } from "wouter";
import { api, type NodeInfo, type Project, type RepositoryRemoval, type RepoSelection } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Confirm, Dialog } from "@/components/kit/dialog";
import { Checkbox, Chips, Find } from "@/components/kit/form";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Detail, Sec, Split, Tools, useView } from "@/components/kit/page";
import { Empty, Facts, Fold, Glyph, Group, Mark, Row, Rows } from "@/components/kit/parts";
import { useRefreshWork } from "@/components/MissionActions";
import { toast } from "@/components/shell/Toast";
import { isUnread, Reading, Unread } from "@/components/Unread";
import { locale } from "@/i18n";
import { ProjectForm } from "@/pages/ProjectForm";
import { withoutRepository } from "@/pages/ProjectPlaces";
import { nodeAt } from "./NodeVersion";
import { RepositoryTasks, type RepositoryTask } from "./RepositoryChange";
import { RepositoryImport } from "./RepositoryImport";
import { RepositoryScanDialog } from "./RepositoryScanDialog";
import { RepositoryWork, useWorkDone } from "./RepositoryWork";
import { removing, repoAt, repositoryTree, selections, useRepositories, type Repository } from "./repositories";

const LIST = "/nodes?view=repo";
export type RepoPanel = "scan" | "import" | "clear" | "link" | undefined;
type Link = NonNullable<Project["repositories"]>[number];

/** 能不能在那里做事。都能的不用说。 */
function access(locations: Repository["Locations"], link?: Link) {
  const granted = locations.filter((l) => !l.DiscoveryOnly).length;
  return !locations.length ? t`未扫描到` : link?.metadata_only ? t`仅资料关联` : !granted ? t`仅发现` : granted < locations.length ? t`${granted} 个已授权` : "";
}

/** 仓库：几台设备上的代码合成一份清单，写明各在哪、哪些项目在用。 */
export function RepositoryView({ nodes, panel, show }: { nodes: NodeInfo[]; panel: RepoPanel; show: (panel: RepoPanel) => void }) {
  const qc = useQueryClient(), refresh = useRefreshWork(), [, navigate] = useLocation(), asked = new URLSearchParams(useSearch()).get("repo");
  const { inventory, projects, repos } = useRepositories();
  const [by, setBy] = useView("by", ["all", "device", "project"] as const), [filter, setFilter] = useState("");
  const [batch, setBatch] = useState<Set<string>>();
  const [editor, edit] = useState<{ project?: Project; initial?: RepoSelection[] }>();
  const state = inventory.data?.State, list = projects.data ?? [], reads = [inventory, projects];
  const groups = repositoryTree(repos, list, nodes, by, filter), found = repos.find((r) => r.ID === asked);
  const shown = asked ? found : groups.find((g) => g.repos.length)?.repos[0];
  const picked = repos.filter((r) => batch?.has(r.ID) && r.Locations.length), targets = batch ? picked : shown ? [shown] : [];
  const total = repos.reduce((n, r) => n + r.Locations.length, 0), partial = state?.Nodes?.filter((n) => n.Data.Limited || n.Data.Problem) ?? [];
  const toggle = (id: string) => { const next = new Set(batch); if (!next.delete(id)) next.add(id); setBatch(next); };
  const back = () => navigate(LIST + (by === "all" ? "" : "&by=" + by), { replace: true });
  // 打开着的那个删光了，就回到清单。
  const had = useRef<string>(undefined);
  useWorkDone(inventory.data, () => { void refresh(); if (asked && had.current === asked && !found) back(); });
  useEffect(() => { had.current = found?.ID ?? (asked ? had.current : undefined); }, [asked, found]);
  const form = (project?: Project, initial?: RepoSelection[]) => { show(undefined); edit({ project, initial }); };

  const row = (r: Repository, device?: NodeInfo, project?: Project) => {
    const places = device ? r.Locations.filter((l) => l.Node === device.ID) : r.Locations, link = project?.repositories?.find((x) => x.id === r.ID), name = link?.alias || r.Name;
    const twin = repos.some((x) => x.ID !== r.ID && x.Name === r.Name) && r.Remote;
    const where = device ? places[0]?.Branch : [...new Set(places.map((l) => l.Name))].join(t`、`);
    return (
      <Row key={r.ID} current={r.ID === shown?.ID} hooks={{ "data-repository-row": r.ID }} title={name} onOpen={() => navigate(repoAt(r.ID) + (by === "all" ? "" : "&by=" + by))}
        lead={batch ? <Flex><Checkbox label={t`选择 ${name}`} disabled={!r.Locations.length} checked={batch.has(r.ID)} onChange={() => toggle(r.ID)} /></Flex> : <Glyph><FolderGit2 /></Glyph>}
        time={places.length ? t`${places.length} 个目录` : t`未扫描到`}
        note={[twin, link?.primary && t`主仓`, places.length > 0 && access(places, link), where].filter(Boolean).join(" · ") || r.Remote || t`没有远端`}
        end={project && r.projects.length < 2 ? undefined : r.projects.length > 1 ? t`${r.projects.length} 个项目共享` : r.projects[0]?.name ?? t`没有项目在用`} />
    );
  };
  const body = () => {
    if (reads.some(isUnread)) return <Stack className="px-2"><Unread of={reads} /></Stack>;
    if (!state || !projects.data) return <Stack className="px-2"><Reading of={inventory.data ? projects : inventory} /></Stack>;
    if (!repos.length) return <Empty icon={<BookMarked />} title={t`还没有发现仓库`} note={t`扫描设备上的 Git 仓库，同一远端的副本会合并显示。`} action={!inventory.data?.Scanning && <Button onClick={() => show("scan")}>{t`选择扫描设备`}</Button>} />;
    if (!groups.length) return <Text block tone="soft" className="px-2 py-6 text-center">{t`没有匹配的仓库`}</Text>;
    const none = groups.filter((g) => !g.repos.length);
    return <>{groups.filter((g) => g.repos.length).map((g) => by === "all" ? <Stack key="all">{g.repos.map((r) => row(r))}</Stack> : (
      <Group key={by + g.id + !!batch + !!filter.trim()} name={g.device && g.device.Status !== "online" ? <>{g.label}<Text size="xs" tone="faint">{t`离线`}</Text></> : g.label} count={g.repos.length} lead={g.device && <Mark tone={g.device.Status === "online" ? "good" : "faint"} />}>{g.repos.map((r) => row(r, g.device, g.project))}</Group>
    ))}
    {!!none.length && <Group key={"none" + !!filter.trim()} name={t`还没有仓库的项目`} count={none.length} shut={!filter.trim()}>
      {none.map((g) => <Row key={g.id} time="" title={g.label} onOpen={() => navigate("/projects/" + g.id)} />)}
    </Group>}</>;
  };
  const scanned = state?.Nodes?.length ? new Date(state.At).toLocaleString(locale, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false }) : "";
  return (
    <>
      <Split open={!!asked} back={t`仓库`} onBack={back}
        tools={<Tools pane>
          <Find grow hint={t`搜索仓库`} placeholder={t`搜仓库、项目、远端或设备`} value={filter} onChange={setFilter} />
          <Flex className="w-full gap-1">
            <Chips label={t`仓库分组`} value={by} onChange={(v) => setBy(v)} of={[{ value: "all", label: t`全部` }, { value: "device", label: t`按设备` }, { value: "project", label: t`按项目` }]} />
            <Grow />
            <Button variant="ghost" disabled={!total} onClick={() => setBatch(batch ? undefined : new Set())}>{batch ? t`取消选择` : t`批量关联`}</Button>
          </Flex>
          {batch && <Flex className="w-full min-h-7 pl-2"><Text size="xs" tone="soft">{t`已选 ${picked.length} 个仓库`}</Text><Grow /><Button variant="primary" disabled={!picked.length} onClick={() => show("link")}>{t`加入项目`}</Button></Flex>}
        </Tools>}
        list={<>
          <RepositoryWork map={inventory.data} name={(r) => nodes.find((n) => n.ID === r.Node)?.Name ?? r.Node} />
          {body()}
          {!!repos.length && state && <Stack className="mt-3 gap-0.5 px-2">
            <Text size="xs" tone="soft">{t`${repos.length} 个仓库 · ${total} 个工作目录`}</Text>
            {scanned && <Text size="xs" tone="soft">{state.Automatic ? t`每小时更新 · 上次扫描 ${scanned}` : t`上次扫描 ${scanned}`}</Text>}
            {!!partial.length && <Flex className="k-head"><Button variant="ghost" onClick={() => show("scan")}><Mark tone="warn" />{t`${partial.map((n) => n.Name).join(t`、`)} 扫描不完整`}</Button></Flex>}
          </Stack>}
        </>}
        detail={shown ? <RepositoryDetail key={shown.ID} repo={shown} nodes={nodes} removals={inventory.data?.Removals ?? []} gone={back} edit={form} add={batch ? undefined : () => show("link")} />
          : asked && state && projects.data ? <Empty icon={<BookMarked />} title={t`当前清单中没有此仓库。`} action={<Button onClick={back}>{t`返回清单`}</Button>} /> : null} />

      {panel === "link" && (
        <Dialog open onOpenChange={(to) => { if (!to) show(undefined); }} title={t`加入项目`} note={targets.map((r) => r.Name).join(t`、`)}>
          <Rows label={t`项目`}>
            <Row lead={<Glyph><Plus /></Glyph>} title={t`新建项目`} onOpen={() => form(undefined, selections(targets))} />
            {list.map((p) => {
              const initial = selections(targets, p);
              return <Row key={p.id} lead={<Glyph>{null}</Glyph>} title={initial.length ? p.name : <Text tone="soft">{p.name}</Text>} value={!initial.length && t`已关联`} onOpen={initial.length ? () => form(p, initial) : undefined} />;
            })}
          </Rows>
        </Dialog>
      )}
      {panel === "import" && projects.data && <RepositoryImport nodes={nodes} projects={list} onClose={() => show(undefined)} />}
      {panel === "scan" && state && (
        <RepositoryScanDialog nodes={nodes} state={state} close={(begun) => {
          show(undefined);
          if (begun) { toast(t`正在后台扫描，可以先做别的`); setBatch(undefined); setFilter(""); }
        }} />
      )}
      <Confirm open={panel === "clear"} onOpenChange={(to) => show(to ? "clear" : undefined)} danger title={t`清除仓库清单？`} yes={t`清除清单`} note={t`同时停止定时更新。现有项目和设备上的仓库都不受影响。`}
        onYes={async () => {
          qc.setQueryData(["repositoryMap"], await api.changeRepositoryMap({ Action: "clear", Revision: state!.Revision, Nodes: state!.Nodes?.map((n) => n.Node), UseSessions: state!.UseSessions, DiscoveryOnce: false, Automatic: state!.Automatic }));
          await refresh();
          toast(t`已清除清单，现有项目保持不变。`);
        }} />
      {editor && <ProjectForm value={editor.project} initial={editor.initial} onClose={() => edit(undefined)} />}
    </>
  );
}

function RepositoryDetail({ repo, nodes, removals, gone, edit, add }: { repo: Repository; nodes: NodeInfo[]; removals: RepositoryRemoval[]; gone: () => void; edit: (p: Project) => void; add?: () => void }) {
  const qc = useQueryClient(), refresh = useRefreshWork(), [, navigate] = useLocation(), [target, setTarget] = useState<Project>(), [task, start] = useState<RepositoryTask>(), [pulling, setPulling] = useState("");
  const places = repo.Locations, tools = [...new Set(places.flatMap((l) => l.Tools ?? []))];
  const unlink = async (project: Project) => {
    const left = withoutRepository({ repos: project.repositories ?? [], folders: project.folders }, repo.ID);
    await api.saveProject({ id: project.id, name: project.name, description: project.description, revision: project.revision, repositories: left.repos, folders: left.folders });
    if (!places.length && repo.projects.length === 1) gone();
    await Promise.all([refresh(), qc.invalidateQueries({ queryKey: ["projectPolicies"] })]);
  };
  const here = useRef(true);
  useEffect(() => { here.current = true; return () => { here.current = false; }; }, []);
  const removal = (l: Repository["Locations"][number]) => removals.find((r) => r.Node === l.Node && r.Path === l.Path && r.State !== "done");
  const again = () => qc.invalidateQueries({ queryKey: ["repositoryMap"] });
  const pull = async (l: Repository["Locations"][number]) => {
    setPulling(l.Node + l.Path);
    try {
      const { Standing } = await api.changeRepository({ Node: l.Node, Do: "pull", Path: l.Path });
      toast(Standing.Ahead ? t`已拉到最新，本地还有 ${Standing.Ahead} 个提交没推` : t`已拉到最新`);
      await again();
    } catch (err) { toast(err instanceof Error ? err.message : String(err)); } finally { setPulling(""); }
  };
  const online = (l: Repository["Locations"][number]) => nodes.find((n) => n.ID === l.Node)?.Status === "online";
  const copy = (l: Repository["Locations"][number]) => {
    const device = nodes.find((n) => n.ID === l.Node)?.Name || l.Name, tree = !!l.Main && l.Path !== l.Main, why = l.DiscoveryOnly ? t`设备没有放开这个目录` : online(l) ? "" : t`设备离线`, going = removal(l), leaves = !!going && removing(going), off = { disabled: !!why || leaves };
    return (
      <Row key={l.Node + l.Path} hooks={{ "data-copy": l.Path }} title={tree ? l.Path.split("/").pop()! : device} opens={tree ? t`打开设备 ${device}` : undefined} onOpen={() => navigate(nodeAt(l.Node))}
        note={<Text size="xs" tone="soft" className="wrap-anywhere">{[tree && device, l.Path, l.Branch || t`无分支`, l.Sessions > 0 && t`${l.Sessions} 个会话`].filter(Boolean).join(" · ")}{going?.State === "failed" && <Text size="xs" tone="warn"> · {t`没删成：${going.Why}`}</Text>}</Text>}
        value={going?.State === "runs" ? t`正在删除…` : leaves ? t`等着删除` : pulling === l.Node + l.Path ? t`正在拉取…` : l.DiscoveryOnly ? t`仅发现，未授权执行` : t`已授权执行`}
        menu={[
          { label: t`切换分支`, ...off, note: why || undefined, onSelect: () => start({ do: "branch", place: l }) },
          { label: t`拉取最新`, disabled: !!why || leaves || !!pulling, onSelect: () => void pull(l) },
          { label: t`改名或移动`, ...off, onSelect: () => start({ do: "move", place: l }) },
          { label: t`删除`, danger: true, divider: true, ...off, onSelect: () => start({ do: "delete", place: l }) },
        ]} />
    );
  };
  const own = places.filter((l) => l.Path === l.Main || !l.Main), extra = places.filter((l) => l.Main && l.Path !== l.Main);
  const waiting = extra.filter((l) => { const r = removal(l); return !!r && removing(r); }), tidy = extra.filter((l) => !l.DiscoveryOnly && online(l) && !waiting.includes(l));
  return (
    <>
      <Detail title={repo.Name}
        facts={<Facts of={[[t`远端`, repo.Remote || t`没有远端`], [t`技术栈`, tools.join(t`、`)], [t`会话`, repo.Sessions > 0 && repo.Sessions]]} />}
        acts={add && <Button variant="primary" disabled={!places.length} onClick={add}>{t`加入项目`}</Button>}>
        <Stack className="gap-8" data-repository={repo.ID}>
          <Sec name={t`哪些项目在用`} note={repo.projects.length > 1 ? t`${repo.projects.length} 个项目共享` : undefined}>
            {repo.projects.length ? repo.projects.map((p) => {
              const link = p.repositories!.find((r) => r.id === repo.ID)!;
              return <Row key={p.id} hooks={{ "data-used-by": p.name }} title={p.name} onOpen={() => navigate("/projects/" + p.id)}
                note={[link.alias !== repo.Name && t`别名 · ${link.alias}`, link.metadata_only && t`仅资料关联`, link.reason].filter(Boolean).join(" · ") || undefined} value={link.primary && t`主仓`}
                menu={[{ label: t`管理关联`, onSelect: () => edit(p) }, { label: t`解除关联`, danger: true, divider: true, onSelect: () => setTarget(p) }]} />;
            }) : <Row title={<Text tone="soft">{t`没有项目在用`}</Text>} note={t`加入项目后，项目里的对话才能在这份代码上工作`} />}
          </Sec>
          <Sec bare name={t`在哪些设备上`} note={places.length ? t`${new Set(places.map((l) => l.Node)).size} 台设备 · ${places.length} 个目录` : undefined}>
            {!places.length && <Text block tone="soft">{t`当前清单未扫描到该仓库，已保存的关联仍然保留。`}</Text>}
            {!!own.length && <Rows label={t`在哪些设备上`}>{own.map(copy)}</Rows>}
            {!!extra.length && <Fold name={t`附加工作树`} note={extra.length} start={!own.length || extra.length < 3}>{extra.length > 1 && <Flex className="py-1"><Button disabled={!tidy.length} onClick={() => start({ do: "tidy", places: tidy })}>{t`清理工作树`}</Button>{!!waiting.length && <Text size="xs" tone="soft" role="status">{t`正在后台删除，还剩 ${waiting.length} 个`}</Text>}</Flex>}<Rows label={t`附加工作树`}>{extra.map(copy)}</Rows></Fold>}
          </Sec>
        </Stack>
      </Detail>
      <Confirm open={!!target} onOpenChange={(to) => { if (!to) setTarget(undefined); }} danger title={t`从「${target?.name ?? ""}」解除「${repo.Name}」的关联？`} yes={t`确认解除`}
        note={t`将从该项目移除这个仓库在所有设备上的副本关联。保留本地文件和其他项目的关联。`} onYes={() => unlink(target!)} />
      {task && <RepositoryTasks task={task} close={() => start(undefined)} changed={async (away) => {
        // 没有远端的仓库按所在目录认，搬走就是另一行了。
        const left = task.do === "move" && repo.Remote ? 1 : places.filter((l) => !away.includes(l)).length;
        await again();
        if (!left && !repo.projects.length && here.current) gone();
      }} />}
    </>
  );
}
