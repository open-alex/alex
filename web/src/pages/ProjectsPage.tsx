import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { FolderKanban, Plus } from "lucide-react";
import { useState } from "react";
import { useLocation, useParams, useSearch } from "wouter";
import { api, type Project } from "@/api/client";
import { Button, Go, Spinner } from "@/components/kit/button";
import { Find } from "@/components/kit/form";
import { Stack, Text } from "@/components/kit/layout";
import { Column, Detail, Notice, Page, Split, Tabs, Tools, useView } from "@/components/kit/page";
import { Empty, Menu, Row, Tag } from "@/components/kit/parts";
import { usePhone } from "@/components/look/Look";
import { MergeProject } from "@/components/MergeProject";
import { useFilingNow } from "@/components/shell/filed";
import { useProjectTalk } from "@/components/shell/useProjectTalk";
import { isUnread, Reading, Unread } from "@/components/Unread";
import { matches } from "@/lib/matches";
import { forOwner, useWorkStatus } from "@/lib/workStatus";
import { EditProject, ProjectForm } from "./ProjectForm";
import { useProjectKnowledge } from "./knowledge/records";
import { Know } from "./projects/Know";
import { Place } from "./projects/Place";
import { Remove } from "./projects/Remove";
import { Setup } from "./projects/Setup";
import { Ship, useShipping } from "./projects/Ship";
import { Suggested } from "./projects/Suggest";
import { Work } from "./projects/Work";

export function ProjectsPage() {
  const [, navigate] = useLocation(), phone = usePhone(), { projectId } = useParams<{ projectId?: string }>();
  const [word, setWord] = useState(""), [making, setMaking] = useState(false);
  // 助理给的关联建议，从那条对话或飞书卡片里点过来核对。
  const draftId = new URLSearchParams(useSearch()).get("draft") ?? "";
  const draft = useQuery({ queryKey: ["project-draft", draftId], queryFn: () => api.projectDraft(draftId), enabled: !!draftId, retry: false, gcTime: 0 });
  const inventory = useQuery({ queryKey: ["repositoryMap"], queryFn: api.repositoryMap, enabled: !!draftId, retry: false, gcTime: 0 });
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects, retry: false }), progress = useWorkStatus().data, filing = useFilingNow();
  const list = projects.data ?? [], proposal = draftId ? draft.data : undefined, asked = proposal?.project_id || projectId;
  const p = asked ? list.find((it) => it.id === asked) : list[0], shown = list.filter((it) => matches(word, [it.name, it.description]));
  const make = () => setMaking(true), failed = draft.error || (draftId ? inventory.error : null);
  if (!projects.data) return <Page name={t`项目`}><Column>{isUnread(projects) ? <Unread of={projects} /> : <Reading of={projects} />}</Column></Page>;
  const waits = (it: Project) => forOwner(progress).filter((one) => (one.mission_id && it.mission_ids.includes(one.mission_id)) || (!one.mission_id && one.project === it.name)).length;
  const first = (
    <Empty icon={<FolderKanban />} title={t`把相关工作放进一个项目`} note={t`对话和事项归到一起，也能说好在哪台设备的哪个目录里做。临时对话不用选项目。`}
      action={<Button variant="primary" icon={<Plus />} onClick={make}>{t`创建第一个项目`}</Button>} />
  );
  return (
    <Page pane name={t`项目`} act={<Button variant="ghost" icon={<Plus />} onClick={make}>{t`新建项目`}</Button>} menu={[{ label: t`从目录批量建项目`, note: t`在「仓库」里扫一个目录，每个仓库建一个`, onSelect: () => navigate("/nodes?view=repo") }]}>
      <Split open={!!asked} back={t`项目`} onBack={() => navigate("/projects")}
        tools={list.length > 0 && <Tools pane><Find grow hint={t`搜项目`} value={word} onChange={setWord} /></Tools>}
        list={<>
          {failed && <Stack className="pt-1.5 pb-3"><Notice tone="bad" title={t`没读到关联建议`}>{failed.message}</Notice></Stack>}
          {proposal?.project_id && !p && <Stack className="pt-1.5 pb-3"><Notice tone="bad" title={t`建议所对应的项目已不存在`} /></Stack>}
          {list.length > 0 && <Stack role="list" aria-label={t`全部项目`} className="mb-4">
            {shown.map((it) => {
              const n = waits(it), some = it.mission_ids.length, many = some > 0 && t`${some} 件事`;
              const mark = filing?.running && filing.for.includes(it.id) ? <Spinner label={t`正在归最近的对话`} /> : n > 0 && <Tag tone="warn">{t`${n} 件要处理`}</Tag>, below = it.description || mark;
              return <Row key={it.id} hooks={{ "data-project": it.id }} title={it.name} note={it.description} current={it.id === p?.id} onOpen={() => navigate("/projects/" + it.id)} time={mark || (!below && many) || ""} end={!!below && many} />;
            })}
            {!shown.length && <Text size="xs" tone="faint" className="px-2 py-1.5">{t`没有找到，换个词试试`}</Text>}
          </Stack>}
          <Suggested />
          {!list.length && phone && first}
        </>}
        detail={p ? <One key={p.id} project={p} projects={list} />
          : asked ? <Empty title={t`找不到这个项目`} note={t`可能已经删掉，或者并进了别的项目。`} action={<Go to="/projects" variant="secondary">{t`看全部项目`}</Go>} />
          : !phone && first} />
      {making && <ProjectForm onClose={() => setMaking(false)} />}
      {proposal && inventory.data && (!proposal.project_id || p) && <ProjectForm key={draftId} value={proposal.project_id ? p : undefined} proposal={proposal} onClose={() => navigate(p && proposal.project_id ? "/projects/" + p.id : "/projects", { replace: true })} />}
    </Page>
  );
}

const TABS = ["work", "place", "know", "ship", "set"] as const;

function One({ project: p, projects }: { project: Project; projects: Project[] }) {
  const begin = useProjectTalk(), [tab, turn] = useView("tab", TABS), [dialog, setDialog] = useState<"edit" | "merge" | "delete">();
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }), know = useProjectKnowledge(p.id).items.length, { mine: ships } = useShipping(p.id), shut = () => setDialog(undefined);
  const away = nodes.data && p.folders.length > 0 && !p.folders.some((f) => nodes.data.some((n) => n.ID === f.node_id && n.Status === "online"));
  const places = (p.repositories?.length ?? 0) + p.folders.filter((f) => !f.repository_id).length, others = projects.length > 1;
  return (
    <Detail title={p.name} facts={p.description && <Text tone="soft">{p.description}</Text>}
      acts={<><Button variant="primary" onClick={() => begin(p.id)}>{t`在项目里开对话`}</Button><Menu label={t`这个项目的更多操作`} items={[
        { label: t`编辑名称和说明`, onSelect: () => setDialog("edit") },
        others && { label: t`合并到别的项目`, onSelect: () => setDialog("merge") },
        { label: t`删除项目`, danger: true, divider: true, onSelect: () => setDialog("delete") },
      ]} /></>}>
      {isUnread(nodes) ? <Unread of={nodes} /> : away && <Notice title={t`项目的目录现在都用不了`} act={<Go to="/nodes">{t`查看设备`}</Go>}>{t`目录所在的设备都不在线。新开的对话先不带目录。`}</Notice>}
      <Tabs name={t`项目内容`} value={tab} onChange={(to) => turn(to as typeof tab)} of={[
        { id: "work", name: t`事项和对话`, n: p.mission_ids.length }, { id: "place", name: t`仓库与目录`, n: places }, { id: "know", name: t`知识`, n: know },
        // 多数项目没有接发版工具，没有就不占一页。
        ...(ships.length || tab === "ship" ? [{ id: "ship", name: t`发布` }] : []), { id: "set", name: t`项目设置` },
      ]}>
        {tab === "work" ? <Work project={p} projects={projects} /> : tab === "place" ? <Place project={p} /> : tab === "know" ? <Know project={p.id} /> : tab === "ship" ? <Ship project={p.id} />
          : <Setup project={p} onEdit={() => setDialog("edit")} onMerge={others ? () => setDialog("merge") : undefined} onDelete={() => setDialog("delete")} />}
      </Tabs>
      {dialog === "edit" && <EditProject project={p} onClose={shut} />}
      {others && <MergeProject project={p} open={dialog === "merge"} onOpenChange={(open) => setDialog(open ? "merge" : undefined)} />}
      {dialog === "delete" && <Remove project={p} onClose={shut} />}
    </Detail>
  );
}
