import { t } from "@lingui/core/macro";
import { MergeProject } from "@/components/MergeProject";
import { DeleteProject } from "./DeleteProject";
import { ProjectCheck } from "./ProjectCheck";
import { FilingDot, ProjectFiling } from "./ProjectFiling";
import { ProjectRepositories } from "./ProjectRepositories";
import { clockTime, missionDisplay, useWorkStatus, waitTime } from "@/lib/workStatus";
import { useProjectTalk } from "@/components/shell/useProjectTalk";
import "./project-nav.css";
import { PageHead } from "@/components/shell/PageHead";
import { when } from "@/components/shell/twigs";
import { useTalks } from "@/components/shell/useTalks";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { Live } from "@/components/OwnerList";
import {
  ProjectDirectoryBrowser,
  directoryKind,
} from "@/components/ProjectDirectoryBrowser";
import { useEffect, useRef, useState } from "react";
import { useQuery, useMutation } from "@tanstack/react-query";
import { Link, useLocation, useParams, useSearch } from "wouter";
import {
  FolderKanban,
  FolderOpen,
  Plus,
  Trash2,
} from "lucide-react";
import { isUnread, Unread } from "@/components/Unread";
import {
  api,
  type Project,
  type ProjectDraft,
  type RepoSelection,
} from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardHeader, CardContent } from "@/components/affect/card-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { TextField } from "@/components/affect/text-field-clean";
import {
  NewMission,
  Issue,
  stack,
  small,
  field,
  useRefreshWork,
} from "@/components/MissionActions";

export function ProjectForm({
  initial,
  value,
  proposal,
  onClose,
}: {
  initial?: RepoSelection[];
  value?: Project;
  proposal?: ProjectDraft;
  onClose: () => void;
}) {
  const [, navigate] = useLocation();
  const [name, setName] = useState(value?.name || proposal?.name || "");
  const [description, setDescription] = useState(
    value?.description || proposal?.description || "",
  );
  const [browse, setBrowse] = useState<number | null>(null);
  const [folders, setFolders] = useState(value?.folders ?? []);
  const inventory = useQuery({
    queryKey: ["repositoryMap"],
    queryFn: api.repositoryMap,
    retry: false,
    gcTime: 0,
  });
  const [selected, setSelected] = useState<RepoSelection[]>(() => {
    const existing = value?.repositories ?? [];
    if (!proposal) return initial ? [...existing, ...initial] : existing;
    const out = existing.slice();
    for (const id of proposal.repository_ids) {
      if (out.some((r) => r.id === id)) continue;
      const g = inventory.data?.Groups?.find((g) => g.ID === id);
      out.push({
        id,
        alias: g?.Name ?? "",
        primary: false,
        reason: proposal.reasons[id],
      });
    }
    return out.map((r) => ({
      ...r,
      primary: proposal.primary_id ? r.id === proposal.primary_id : r.primary,
    }));
  });
  const existing = value?.repositories ?? [];
  const syncSelection = (next: RepoSelection[]) => {
    setSelected(next);
    setFolders((old) =>
      old.filter(
        (f) => !f.repository_id || next.some((r) => r.id === f.repository_id),
      ),
    );
    setBrowse(null);
  };
  const changeFolder = (
    i: number,
    replacement?: Project["folders"][number],
  ) => {
    const id = folders[i].repository_id;
    const next = replacement
      ? folders.map((f, j) => (i === j ? replacement : f))
      : folders.filter((_, j) => j !== i);
    if (id && !next.some((f) => f.repository_id === id))
      setSelected((old) => old.filter((r) => r.id !== id));
    setFolders(next);
  };
  const added = selected.filter(
    (r) =>
      !existing.some(
        (v) => v.id === r.id && (!v.metadata_only || r.metadata_only),
      ),
  );
  const changed =
    !!proposal && inventory.data?.State.Revision !== proposal.revision;

  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const refresh = useRefreshWork();
  const save = useMutation({
    mutationFn: () =>
      api.saveProject({
        id: value?.id || "",
        name: name.trim(),
        description: description.trim(),
        revision: value?.revision,
        repositories: selected,
        map_revision: inventory.data?.State.Revision,
        repository_ids: added.map((r) => r.id),
        folders,
      }),
    onSuccess: async (res) => {
      await refresh();
      onClose();
      navigate("/projects/" + res.id);
    },
  });
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v) onClose();
      }}
      title={value ? t`编辑项目` : t`新建项目`}
      description={t`可一次关联多个仓库，也可保留独立的文档目录。`}
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={onClose}>{t`取消`}</Button>
          <Button
            disabled={
              changed ||
              !name.trim() ||
              (added.length > 0 && !inventory.data) ||
              folders.some((f) => !f.path.trim() || !f.node_id)
            }
            loading={save.isPending}
            onClick={() => save.mutate()}
          >{t`保存项目`}</Button>
        </div>
      }
    >
      <div className={stack}>
        <TextField
          label={t`项目名称`}
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder={t`例如，Alex`}
        />
        <TextField
          label={t`项目说明`}
          value={description}
          onChange={(e) => setDescription(e.target.value)}
          placeholder={t`简述项目用途（可选）`}
        />
        <ProjectRepositories
          name={name}
          description={description}
          selected={selected}
          update={syncSelection}
          project={value}
          proposal={proposal}
        />
        {changed && <p role="alert">{t`建议对应的仓库清单已变化，请重新识别。`}</p>}
        <div className="flex flex-wrap items-center justify-between gap-2">
          <b>{t`工作目录`}</b>
          <Button
            variant="secondary"
            size="sm"
            icon={<Plus size={14} />}
            disabled={!nodes.data?.length}
            onClick={() => {
              save.reset();
              setBrowse(folders.length);
              const node =
                nodes.data?.find((n) => n.Status === "online") ??
                nodes.data?.[0];
              setFolders([...folders, { node_id: node?.ID || "", path: "" }]);
            }}
          >{t`添加目录`}</Button>
        </div>
        {folders.map((f, i) => {
          const node = nodes.data?.find((n) => n.ID === f.node_id);
          const update = (value: Project["folders"][number]) => {
            save.reset();
            changeFolder(i, value);
          };
          return (
            <div
              key={i}
              className="min-w-0 space-y-2 border-t border-[var(--hairline)] pt-2"
            >
              <div className="flex min-w-0 items-center gap-2">
                <select
                  aria-label={t`设备 ${i + 1}`}
                  className={field + " flex-1"}
                  value={f.node_id}
                  onChange={(e) => {
                    update({ node_id: e.target.value, path: "" });
                    setBrowse(e.target.value ? i : null);
                  }}
                >
                  <option value="">{t`选择设备`}</option>
                  {nodes.data?.map((n) => (
                    <option key={n.ID} value={n.ID}>
                      {n.Name}
                      {n.Status === "online" ? "" : t`（离线）`}
                    </option>
                  ))}
                </select>
                <Button
                  variant="secondary"
                  size="sm"
                  icon={<FolderOpen size={14} />}
                  disabled={!f.node_id}
                  onClick={() => setBrowse(browse === i ? null : i)}
                >
                  {browse === i ? t`收起` : t`浏览目录`}
                </Button>
                <button
                  className="rounded-md p-1.5 hover:bg-[var(--fill)]"
                  aria-label={t`移除目录关联 ${i + 1}`}
                  onClick={() => {
                    save.reset();
                    setBrowse(null);
                    changeFolder(i);
                  }}
                >
                  <Trash2 size={16} />
                </button>
              </div>
              <input
                className={field}
                aria-label={t`目录 ${i + 1}`}
                placeholder={t`浏览选择，或粘贴绝对路径、~/ 路径`}
                title={f.path}
                value={f.path}
                onChange={(e) => {
                  setBrowse(null);
                  update({ node_id: f.node_id, path: e.target.value });
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && f.node_id) {
                    e.preventDefault();
                    setBrowse(i);
                  }
                }}
              />
              {f.vcs && <span className={small}>{directoryKind(f.vcs)}</span>}
              {browse === i && f.node_id && (
                <ProjectDirectoryBrowser
                  key={f.node_id}
                  nodeID={f.node_id}
                  name={node?.Name || t`未知设备`}
                  online={node?.Status === "online"}
                  initial={f.path.trim()}
                  onSelect={(path, vcs) => {
                    update({ node_id: f.node_id, path, vcs });
                    setBrowse(null);
                  }}
                  onClose={() => setBrowse(null)}
                />
              )}
            </div>
          );
        })}
        <span className={small}>{t`在所选设备上读取文件夹名称。保存前会检查路径，不复制文件或修改权限。`}</span>
        <Issue error={save.error || nodes.error} />
      </div>
    </Dialog>
  );
}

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
    "create" | "edit" | "merge" | "mission" | "link" | null
  >(null);
  const [mid, setMid] = useState("");
  const [filter, setFilter] = useState("all");
  const [whole, setWhole] = useState<("missions" | "talks")[]>([]);
  const some = <T,>(key: "missions" | "talks", rows: T[]) => (whole.includes(key) ? rows : rows.slice(0, FIRST));
  const rest = (key: "missions" | "talks", n: number) => !whole.includes(key) && n > FIRST && (
    <button type="button" className="mt-2 text-[12.5px] text-[var(--working-fg)] hover:underline" onClick={() => setWhole([...whole, key])}>{t`查看全部 · ${n}`}</button>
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
      setDialog(proposal.project_id ? "edit" : "create");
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
    <div className="min-w-0 flex-1 overflow-y-auto">
      <PageHead path="/projects">
        <Link href="/repositories" className="rounded-lg px-2.5 py-1 text-[13px] text-[var(--ink-2)] hover:bg-[var(--fill)]">{t`管理仓库`}</Link>
        <Button
          size="sm"
          icon={<Plus size={15} />}
          onClick={() => setDialog("create")}
        >{t`新建项目`}</Button>
      </PageHead>
      <div className="ax-projects mx-auto max-w-[1150px] px-5 py-6 max-md:px-3">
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
          <div className="mx-auto mt-[10vh] max-w-[470px] rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-8 text-center">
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
          <div className="grid items-start gap-5 lg:grid-cols-[240px_minmax(0,1fr)]">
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
                    {p.folders.length > 0 && (
                      <Button size="sm" icon={<Plus size={14} />} disabled={!begin.can(p.id)} onClick={() => begin.go(p.id)}>
                        {t`在项目中对话`}
                      </Button>
                    )}
                    <Button size="sm" variant="secondary" onClick={() => setDialog("edit")}>{t`编辑项目`}</Button>
                    {list.length > 1 && <Button size="sm" variant="ghost" onClick={() => setDialog("merge")}>{t`合并到…`}</Button>}
                    <DeleteProject key={p.id} project={p} />
                  </div>
                  {p.description && <p>{p.description}</p>}
                </div>
                <ProjectFiling project={p} projects={list} />
                {isUnread(nodes) ? <Unread of={nodes} /> : nodes.data && p.folders.length > 0 && !begin.can(p.id) && (
                  <p className={small}>{t`当前没有可用的项目目录。`} <Link className="text-[var(--working-fg)] hover:underline" href="/nodes">{t`查看设备`}</Link></p>
                )}
                {!!p.repositories?.length && (
                  <section className="rounded-xl border border-[var(--hairline)] p-4">
                    <h3 className="mb-2 font-semibold">{t`关联仓库 · ${p.repositories.length}`}
                    </h3>
                    {p.repositories.map((r) => (
                      <details
                        key={r.id}
                        className="border-t border-[var(--hairline)] py-2 text-[13px]"
                      >
                        <summary className="cursor-pointer break-all">
                          <strong>{r.alias || r.name}</strong>
                          {r.primary && (
                            <span className="ml-2 text-[var(--working-fg)]">{t`主仓`}</span>
                          )}{" "}
                          · {r.remote || t`本地仓库`}
                          {r.metadata_only && t` · 仅资料关联，未授权执行`}
                        </summary>
                        <Link href={"/repositories?repo=" + encodeURIComponent(r.id)} className="inline-block py-2 text-[var(--working-fg)]">{t`查看仓库详情`}</Link>
                        {r.reason && (
                          <p className="py-2">{t`关联依据 · ${r.reason}`}</p>
                        )}
                        {p.folders
                          .filter((f) => f.repository_id === r.id)
                          .map((f) => (
                            <div
                              key={f.node_id + f.path}
                              className={small + " break-all"}
                            >
                              {nodes.data?.find((n) => n.ID === f.node_id)
                                ?.Name ?? t`离线设备`}{" "}
                              · {f.path}
                            </div>
                          ))}
                      </details>
                    ))}
                  </section>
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
                      <p className={small}>{talks.ready ? t`在项目目录里开始的对话会列在这里。` : t`加载中…`}</p>
                    ))}
                  </CardContent>
                </Card>
                <Card>
                  <CardHeader
                    title={t`工作目录`}
                    description={t`在事项中发起新对话时可指定这些目录。`}
                  />
                  <CardContent>
                    {p.folders.map((f) => (
                      <div
                        className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-2 py-2"
                        key={f.node_id + f.path}
                      >
                        <FolderOpen className="shrink-0" size={16} />
                        <span>
                          {nodes.data?.find((n) => n.ID === f.node_id)?.Name ||
                            t`设备不可用`}
                        </span>
                        <code className="col-span-2 col-start-2 row-start-2 min-w-0 break-all">
                          {f.path}
                        </code>
                        <span className={small + " shrink-0"}>
                          {directoryKind(f.vcs)}
                        </span>
                      </div>
                    ))}
                    {!p.folders.length && (
                      <Button
                        variant="secondary"
                        onClick={() => setDialog("edit")}
                      >{t`设置工作目录`}</Button>
                    )}
                  </CardContent>
                </Card>
                <ProjectCheck project={p} />
              </div>
            ) : (
              <p>{t`找不到此项目，请选择其他项目。`}</p>
            )}
          </div>
        )}
      </div>
      {(dialog === "create" || dialog === "edit") && (
        <ProjectForm
          value={dialog === "edit" ? p : undefined}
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
