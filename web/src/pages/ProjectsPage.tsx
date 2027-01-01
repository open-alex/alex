import "@/styles/graphite.css";
import "./preferences.css";
import "./workspace.css";
import { t } from "@lingui/core/macro";
import { MergeProject } from "@/components/MergeProject";
import { DeleteProject } from "./DeleteProject";
import { ProjectCheck } from "./ProjectCheck";
import { FilingDot, ProjectFiling, ProjectSuggestion } from "./ProjectFiling";
import { ProjectReleases } from "./ProjectReleases";
import { ProjectSessions } from "./ProjectSessions";
import { EditProject, ProjectForm } from "./ProjectForm";
import { ProjectSpares } from "./ProjectSpares";
import { ProjectWhere } from "./ProjectWhere";
import { clockTime, missionDisplay, useWorkStatus, waitTime } from "@/lib/workStatus";
import { useProjectTalk } from "@/components/shell/useProjectTalk";
import "./project-nav.css";
import { PageHead } from "@/components/shell/PageHead";
import { when } from "@/components/shell/twigs";
import { useTalks } from "@/components/shell/useTalks";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { Live } from "@/components/OwnerList";
import { useEffect, useRef, useState } from "react";
import { useQuery, useMutation } from "@tanstack/react-query";
import { Link, useLocation, useParams, useSearch } from "wouter";
import {
  FolderKanban,
  Plus,
} from "lucide-react";
import { isUnread, Unread } from "@/components/Unread";
import {
  api,
} from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardHeader, CardContent } from "@/components/affect/card-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import {
  NewMission,
  Issue,
  stack,
  small,
  field,
  useRefreshWork,
} from "@/components/MissionActions";

/** 一个项目里先各列这么多条，其余的点了再列。 */
const FIRST = 8;

export function ProjectsPage() {
  const [, navigate] = useLocation();
  const draftId = new URLSearchParams(useSearch()).get("draft") ?? "";
  const draft = useQuery({
    queryKey: ["project-draft", draftId],
    queryFn: () => api.projectDraft(draftId),
    enabled: !!draftId,
    retry: false,
    gcTime: 0,
  });
  const inventory = useQuery({
    queryKey: ["repositoryMap"],
    queryFn: api.repositoryMap,
    enabled: !!draftId,
    retry: false,
    gcTime: 0,
  });

  const { projectId } = useParams<{ projectId?: string }>();
  const [dialog, setDialog] = useState<
    "create" | "edit" | "places" | "directory" | "merge" | "mission" | "link" | null
  >(null);
  const [mid, setMid] = useState("");
  const [filter, setFilter] = useState("all");
  const [whole, setWhole] = useState<("missions" | "talks")[]>([]);
  const some = <T,>(key: "missions" | "talks", rows: T[]) => (whole.includes(key) ? rows : rows.slice(0, FIRST));
  const rest = (key: "missions" | "talks", n: number) => !whole.includes(key) && n > FIRST && (
    <Button variant="ghost" size="sm" className="mt-2" onClick={() => setWhole([...whole, key])}>{t`查看全部 · ${n}`}</Button>
  );
  const begin = useProjectTalk();
  const projects = useQuery({
    queryKey: ["projects"],
    queryFn: api.projects,
    retry: false,
  });
  const missions = useQuery({ queryKey: ["missions"], queryFn: api.missions });
  const talks = useTalks();
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const list = projects.data || [];
  const proposal = draftId ? draft.data : undefined;
  const chosen = proposal?.project_id || projectId;
  const p = chosen ? list.find((x) => x.id === chosen) : list[0];
  useEffect(() => {
    if (
      proposal &&
      inventory.data &&
      projects.data &&
      (!proposal.project_id || p)
    )
      setDialog(proposal.project_id ? "places" : "create");
  }, [proposal, inventory.data, projects.data, p]);

  const progress = useWorkStatus().data;
  const mine =
    missions.data?.filter((m) => p?.mission_ids.includes(m.ID)) || [];
  // 对话自己归了哪个项目就按那个；还没带上的（刚转成事项，列表还是旧的）看事项归属。
  const chats = talks.talks.filter((talk) => p && (talk.project ? talk.project.id === p.id : p.mission_ids.includes(talk.mission)));
  const items = new Map([progress?.replied, progress?.done, progress?.owner].flatMap((list) => list ?? []).map((it) => [it.mission_id, it]));
  const over = (m: { Status: string }) => Number(["completed", "archived"].includes(m.Status));
  // 没了结的排前面，做完的跟在后面。
  const filtered = [...mine].sort((a, b) => over(a) - over(b)).filter((m) => {
    if (filter === "all") return true;
    if (filter === "done") return m.Status === "completed";
    if (filter === "waiting") return progress?.waiting.some((it) => it.mission_id === m.ID);
    if (filter === "doing") return progress?.doing.some((it) => it.mission_id === m.ID);
    return progress?.owner.some((it) => it.mission_id === m.ID) || progress?.interrupted?.some((it) => it.mission_id === m.ID);
  });
  // A filter or draft applied in one project cannot follow a history move to another.
  useEffect(() => {
    setFilter("all");
    setWhole([]);
    setMid("");
    if (!draftId) setDialog(null);
  }, [p?.id, draftId]);
  const independent =
    missions.data?.filter(
      (m) =>
        m.Status !== "archived" &&
        !list.some((x) => x.mission_ids.includes(m.ID)),
    ) || [];
  // 手机上项目排成一条横着滑的，正看着的那个要在眼前。
  const index = useRef<HTMLDivElement>(null);
  const shownId = p?.id;
  useEffect(() => {
    const at = index.current?.querySelector<HTMLElement>("[aria-current]"), box = at?.parentElement;
    if (at && box && box.scrollWidth > box.clientWidth) box.scrollLeft = at.offsetLeft - box.offsetLeft - 16;
  }, [shownId, list.length]);
  const refresh = useRefreshWork();
  const link = useMutation({
    mutationFn: () =>
      api.changeMission(
        mid,
        independent.find((m) => m.ID === mid)!.CurrentRevisionNo,
        { project_id: p!.id },
      ),
    onSuccess: async () => {
      await refresh();
      setDialog(null);
      setMid("");
    },
  });
  return (
    <div className="graphite-page preferences-page projects-page min-w-0 flex-1 overflow-y-auto">
      <PageHead path="/projects">
        <Button
          size="sm"
          icon={<Plus size={15} />}
          onClick={() => setDialog("create")}
        >{t`新建项目`}</Button>
      </PageHead>
      <div className="ax-projects preferences-body mx-auto max-w-[1120px] px-6 py-5 max-md:px-4">
        <ProjectSuggestion />
        <Issue error={draft.error || (projects.data ? projects.error : null)} />
        {draftId && inventory.error && <Issue error={inventory.error} />}
        {proposal?.project_id && projects.data && !p && (
          <p role="alert">{t`建议所对应的项目已不存在。`}</p>
        )}
        {isUnread(projects) ? (
          <Unread of={projects} />
        ) : projects.isLoading ? (
          <p>{t`正在加载项目…`}</p>
        ) : !list.length ? (
          <div className="mx-auto mt-[10vh] max-w-[470px] px-4 py-8 text-center">
            <FolderKanban
              size={34}
              className="mx-auto mb-4 text-[var(--working-fg)]"
            />
            <h2 className="mb-2 text-[19px] font-semibold">{t`把相关工作放进一个项目`}</h2>
            <p className="mb-5 leading-relaxed text-[var(--ink-2)]">{t`例如，创建「Alex」，把跨设备测试和版本发布放在一起。每个事项都能找到原对话，也可以为不同设备指定工作目录。`}</p>
            <Button onClick={() => setDialog("create")}>{t`创建第一个项目`}</Button>
            <p className={small + " mt-4"}>{t`临时对话和独立事项无需选择项目。`}</p>
          </div>
        ) : (
          <div className="ax-project-grid grid items-start gap-5 lg:grid-cols-[220px_minmax(0,1fr)]">
            <div ref={index} className="ax-project-index">
              <div className="ax-project-index-head"><b>{t`全部项目`}</b><span>{t`事项`}</span></div>
              <nav aria-label={t`全部项目`}>
                {list.map((x) => (
                  <Link
                    key={x.id}
                    href={"/projects/" + x.id}
                    title={x.name}
                    aria-current={p?.id === x.id ? "page" : undefined}
                  >
                    <span className="truncate">{x.name}</span>
                    <FilingDot project={x.id} />
                    <span>{x.mission_ids.length || ""}</span>
                  </Link>
                ))}
              </nav>
            </div>
            {p ? (
              <div className={stack + " ax-project-detail"}>
                <div className="ax-project-head">
                  <h2>{p.name}</h2>
                  <div>
                    <Button size="sm" icon={<Plus size={14} />} onClick={() => begin(p.id)}>
                      {t`在项目中对话`}
                    </Button>
                    <Button size="sm" variant="secondary" onClick={() => setDialog("edit")}>{t`编辑项目`}</Button>
                    {list.length > 1 && <Button size="sm" variant="ghost" onClick={() => setDialog("merge")}>{t`合并到…`}</Button>}
                    <DeleteProject key={p.id} project={p} />
                  </div>
                  {p.description && <p>{p.description}</p>}
                </div>
                <ProjectFiling project={p} projects={list} />
                {isUnread(nodes) ? <Unread of={nodes} /> : nodes.data && p.folders.length > 0 && !p.folders.some((f) => nodes.data.some((n) => n.ID === f.node_id && n.Status === "online")) && (
                  <p className={small}>{t`当前没有可用的项目目录。`} <Link className="text-[var(--working-fg)] hover:underline" href="/nodes">{t`查看设备`}</Link></p>
                )}
                <Card>
                  <CardHeader title={t`项目事项`} action={<div className="ax-project-acts">
                    {mine.length > 0 && <select className="ax-project-filter" aria-label={t`筛选项目事项`} value={filter} onChange={(e) => setFilter(e.target.value)}>
                      <option value="all">{t`全部`} · {mine.length}</option>
                      <option value="owner">{t`等你`}</option>
                      <option value="doing">{t`正在做`}</option>
                      <option value="waiting">{t`等条件`}</option>
                      <option value="done">{t`已完成`}</option>
                    </select>}
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => {
                        setMid("");
                        link.reset();
                        setDialog("link");
                      }}
                    >{t`关联已有事项`}</Button>
                    <Button size="sm" variant={p.folders.length ? "secondary" : "primary"} onClick={() => setDialog("mission")}>{t`新建事项`}</Button>
                  </div>} />
                  <CardContent>
                    {some("missions", filtered).map((m) => {
                      const { title, label, state } = missionDisplay(m, progress), item = items.get(m.ID);
                      return (
                        <Link href={"/missions/" + m.ID} key={m.ID} className="ws-row">
                          <div className="ws-row-main"><strong title={title}>{title}</strong>{item?.outcome && <p>{item.outcome}</p>}</div>
                          <div className="ws-row-meta">
                            {item && <Live item={item} />}
                            <span className="ws-state" data-status={state}>{label}</span>
                            <time title={waitTime(m.UpdatedAt)}>{clockTime(m.UpdatedAt)}</time>
                          </div>
                        </Link>
                      );
                    })}
                    {rest("missions", filtered.length)}
                    {!!mine.length && !filtered.length && (
                      <p className={small + " mt-3"}>{t`没有匹配的事项。`} <button type="button" className="text-[var(--working-fg)] hover:underline" onClick={() => setFilter("all")}>{t`清空筛选`}</button></p>
                    )}
                    {!mine.length && (isUnread(missions) ? <Unread of={missions} /> : (
                      <p className={small + " mt-3"}>{t`还没有事项。可以直接关联已有事项，原对话会一起显示。`}</p>
                    ))}
                  </CardContent>
                </Card>
                <Card>
                  <CardHeader title={t`最近的项目对话`} />
                  <CardContent>
                    {some("talks", chats).map((talk) => (
                      <Link key={talk.id} className="ws-row" href={"/c/" + talk.id}>
                        <ExecutorLogo executor={talk.harness ?? ""} size="xs" variant="glyph" />
                        <div className="ws-row-main"><strong title={talk.title}>{talk.title}</strong></div>
                        <div className="ws-row-meta">
                          <span className="ax-talk-state" data-status={talk.mark} title={talk.note}>{talk.status}</span>
                          <time title={waitTime(new Date(talk.at).toISOString())}>{when(talk.at)}</time>
                        </div>
                      </Link>
                    ))}
                    {rest("talks", chats.length)}
                    {!chats.length && (talks.failed ? <p role="alert" className={small}>{t`没读到`} <button type="button" className="text-[var(--working-fg)] hover:underline" onClick={talks.onRetry}>{t`再读一次`}</button></p> : (
                      <p className={small}>{talks.ready ? t`还没有对话。没有目录也能直接开始。` : t`加载中…`}</p>
                    ))}
                  </CardContent>
                </Card>
                <ProjectReleases key={"releases " + p.id} project={p.id} />
                <ProjectSessions key={"sessions " + p.id} project={p.id} />
                <ProjectWhere key={p.id} project={p} edit={() => setDialog("places")} make={() => setDialog("directory")} />
                <ProjectSpares project={p} />
                <ProjectCheck project={p} />
              </div>
            ) : (
              <p>{t`找不到此项目，请选择其他项目。`}</p>
            )}
          </div>
        )}
      </div>
      {dialog === "edit" && p && <EditProject key={p.id} project={p} onClose={() => setDialog(null)} />}
      {(dialog === "create" || (p && (dialog === "places" || dialog === "directory"))) && (
        <ProjectForm
          key={draftId || p?.id}
          value={dialog === "create" ? undefined : p}
          where={dialog === "directory" ? "new" : undefined}
          proposal={proposal}
          onClose={() => {
            setDialog(null);
            if (draftId) navigate("/projects", { replace: true });
          }}
        />
      )}
      {p && <MergeProject key={"merge " + p.id} project={p} open={dialog === "merge"} onOpenChange={(open) => setDialog(open ? "merge" : null)} />}
      {dialog === "mission" && p && (
        <NewMission projectID={p.id} onClose={() => setDialog(null)} />
      )}
      <Dialog
        open={dialog === "link"}
        title={t`关联已有事项`}
        description={t`只列出未归类的事项，关联时不会自动执行。`}
        onOpenChange={(v) => {
          if (!v) setDialog(null);
        }}
      >
        <div className={stack}>
          <select
            className={field}
            aria-label={t`选择独立事项`}
            value={mid}
            onChange={(e) => setMid(e.target.value)}
          >
            <option value="">
              {independent.length ? t`选择独立事项` : t`没有可关联的独立事项`}
            </option>
            {independent.map((m) => (
              <option key={m.ID} value={m.ID}>
                {missionDisplay(m, progress).title}
              </option>
            ))}
          </select>
          <Issue error={link.error} />
          <Button
            disabled={!independent.some((m) => m.ID === mid)}
            loading={link.isPending}
            onClick={() => link.mutate()}
          >{t`确认关联`}</Button>
        </div>
      </Dialog>
    </div>
  );
}
