import { ProjectRepositories } from "./ProjectRepositories";
import { RepositoryMap } from "./RepositoryMap";
import { RepositoryImport } from "./RepositoryImport";
import { missionDisplay, useWorkStatus } from "@/lib/workStatus";
import { threadActivity } from "@/components/chat/threadActivity";
import {
  ProjectDirectoryBrowser,
  directoryKind,
} from "@/components/ProjectDirectoryBrowser";
import { useState, useEffect } from "react";
import { useQuery, useMutation } from "@tanstack/react-query";
import { Link, useLocation, useParams, useSearch } from "wouter";
import {
  FolderKanban,
  FolderOpen,
  Plus,
  ArrowUpRight,
  Trash2,
} from "lucide-react";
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

function ProjectForm({
  value,
  proposal,
  onClose,
}: {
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
    if (!proposal) return existing;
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
      title={value ? "编辑项目" : "新建项目"}
      description="可一次关联多个仓库，也可保留独立的文档目录。"
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={onClose}>
            取消
          </Button>
          <Button
            disabled={
              changed ||
              !name.trim() ||
              (added.length > 0 && !inventory.data) ||
              folders.some((f) => !f.path.trim() || !f.node_id)
            }
            loading={save.isPending}
            onClick={() => save.mutate()}
          >
            保存项目
          </Button>
        </div>
      }
    >
      <div className={stack}>
        <TextField
          label="项目名称"
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder="例如，Alex"
        />
        <TextField
          label="项目说明"
          value={description}
          onChange={(e) => setDescription(e.target.value)}
          placeholder="简述项目用途（可选）"
        />
        <ProjectRepositories
          name={name}
          description={description}
          selected={selected}
          update={syncSelection}
          project={value}
          proposal={proposal}
        />
        {changed && <p role="alert">建议对应的仓库清单已变化，请重新识别。</p>}
        <div className="flex flex-wrap items-center justify-between gap-2">
          <b>工作目录</b>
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
          >
            添加目录
          </Button>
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
                  aria-label={"节点 " + (i + 1)}
                  className={field + " flex-1"}
                  value={f.node_id}
                  onChange={(e) => {
                    update({ node_id: e.target.value, path: "" });
                    setBrowse(e.target.value ? i : null);
                  }}
                >
                  <option value="">选择节点</option>
                  {nodes.data?.map((n) => (
                    <option key={n.ID} value={n.ID}>
                      {n.Name}
                      {n.Status === "online" ? "" : "（离线）"}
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
                  {browse === i ? "收起" : "浏览目录"}
                </Button>
                <button
                  className="rounded-md p-1.5 hover:bg-[var(--fill)]"
                  aria-label={"移除目录关联 " + (i + 1)}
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
                aria-label={"目录 " + (i + 1)}
                placeholder="浏览选择，或粘贴绝对路径、~/ 路径"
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
                  name={node?.Name || "未知节点"}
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
        <span className={small}>
          在所选节点上读取文件夹名称。保存前会检查路径，不复制文件或修改权限。
        </span>
        <Issue error={save.error || nodes.error} />
      </div>
    </Dialog>
  );
}

export function ProjectsPage() {
  const [scan, setScan] = useState(false);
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
    "create" | "edit" | "mission" | "link" | null
  >(null);
  const [mid, setMid] = useState("");
  const projects = useQuery({
    queryKey: ["projects"],
    queryFn: api.projects,
    retry: false,
  });
  const missions = useQuery({ queryKey: ["missions"], queryFn: api.missions });
  const threads = useQuery({ queryKey: ["threads"], queryFn: api.threads });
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
  const chats =
    threads.data?.filter((t) => p?.mission_ids.includes(t.MissionID)) || [];
  const independent =
    missions.data?.filter(
      (m) =>
        m.Status !== "archived" &&
        !list.some((x) => x.mission_ids.includes(m.ID)),
    ) || [];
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
  const row =
    "flex min-w-0 items-center justify-between gap-3 border-b border-[var(--hairline)] py-3 text-[var(--ink)] no-underline last:border-0 hover:text-[var(--working-fg)]";
  return (
    <div className="min-w-0 flex-1 overflow-y-auto">
      <header className="flex h-12 items-center justify-between border-b border-[var(--hairline)] px-5">
        <h1 className="font-semibold">项目</h1>
        <div className="flex items-center gap-2">
          <Button size="sm" variant="secondary" onClick={() => setScan(true)}>
            扫描仓库
          </Button>
          <Button
            size="sm"
            icon={<Plus size={15} />}
            onClick={() => setDialog("create")}
          >
            新建项目
          </Button>
        </div>
      </header>
      {scan && (
        <RepositoryImport
          nodes={nodes.data ?? []}
          projects={list}
          onClose={() => setScan(false)}
        />
      )}
      <div className="mx-auto max-w-[1150px] px-5 py-6 max-md:px-3">
        {!projectId && projects.data && (
          <RepositoryMap nodes={nodes.data ?? []} projects={list} />
        )}
        <Issue
          error={
            draft.error || projects.error || missions.error || threads.error
          }
        />
        {draftId && inventory.error && <Issue error={inventory.error} />}
        {proposal?.project_id && projects.data && !p && (
          <p role="alert">建议所对应的项目已不存在。</p>
        )}
        {projects.isLoading ? (
          <p>正在加载项目…</p>
        ) : !list.length && !projects.error ? (
          <div className="mx-auto mt-[10vh] max-w-[470px] rounded-2xl border border-[var(--border)] bg-[var(--surface)] p-8 text-center">
            <FolderKanban
              size={34}
              className="mx-auto mb-4 text-[var(--working-fg)]"
            />
            <h2 className="mb-2 text-[19px] font-semibold">
              把相关工作放进一个项目
            </h2>
            <p className="mb-5 leading-relaxed text-[var(--ink-2)]">
              例如，创建「Alex」，把跨设备测试和版本发布放在一起。每个事项都能找到原对话，也可以为不同设备指定工作目录。
            </p>
            <Button onClick={() => setDialog("create")}>创建第一个项目</Button>
            <p className={small + " mt-4"}>临时对话和独立事项无需选择项目。</p>
          </div>
        ) : (
          <div className="grid items-start gap-5 lg:grid-cols-[240px_minmax(0,1fr)]">
            <Card>
              <CardHeader title="全部项目" />
              <CardContent>
                {list.map((x) => (
                  <Link
                    key={x.id}
                    href={"/projects/" + x.id}
                    className={
                      row +
                      (p?.id === x.id
                        ? " font-semibold text-[var(--working-fg)]"
                        : "")
                    }
                  >
                    <span className="truncate">{x.name}</span>
                    <span className={small}>{x.mission_ids.length}</span>
                  </Link>
                ))}
              </CardContent>
            </Card>
            {p ? (
              <div className={stack}>
                <div className="flex items-center justify-between gap-3">
                  <h2 className="break-all text-[22px] font-semibold">
                    {p.name}
                  </h2>
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={() => setDialog("edit")}
                  >
                    编辑项目
                  </Button>
                </div>
                {!!p.repositories?.length && (
                  <section className="rounded-xl border border-[var(--hairline)] p-4">
                    <h3 className="mb-2 font-semibold">
                      关联仓库 · {p.repositories.length}
                    </h3>
                    {p.repositories.map((r) => (
                      <details
                        key={r.id}
                        className="border-t border-[var(--hairline)] py-2 text-[13px]"
                      >
                        <summary className="cursor-pointer break-all">
                          <strong>{r.alias || r.name}</strong>
                          {r.primary && (
                            <span className="ml-2 text-[var(--working-fg)]">
                              主仓
                            </span>
                          )}{" "}
                          · {r.remote || "本地仓库"}
                          {r.metadata_only && " · 仅资料关联，未授权执行"}
                        </summary>
                        {r.reason && (
                          <p className="py-2">关联依据 · {r.reason}</p>
                        )}
                        {p.folders
                          .filter((f) => f.repository_id === r.id)
                          .map((f) => (
                            <div
                              key={f.node_id + f.path}
                              className={small + " break-all"}
                            >
                              {nodes.data?.find((n) => n.ID === f.node_id)
                                ?.Name ?? "离线设备"}{" "}
                              · {f.path}
                            </div>
                          ))}
                      </details>
                    ))}
                  </section>
                )}
                {p.description && (
                  <p className="break-words text-[var(--ink-2)]">
                    {p.description}
                  </p>
                )}
                <Card>
                  <CardHeader title="项目事项" />
                  <CardContent>
                    <div className="flex flex-wrap gap-2">
                      <Button size="sm" onClick={() => setDialog("mission")}>
                        新建事项
                      </Button>
                      <Button
                        size="sm"
                        variant="secondary"
                        onClick={() => {
                          setMid("");
                          link.reset();
                          setDialog("link");
                        }}
                      >
                        关联已有事项
                      </Button>
                    </div>
                    {mine.map((m) => (
                      <Link
                        href={"/missions/" + m.ID}
                        key={m.ID}
                        className={row}
                      >
                        <span className="truncate">
                          {missionDisplay(m, progress).title}
                        </span>
                        <span className={small + " shrink-0"}>
                          {missionDisplay(m, progress).label}
                        </span>
                      </Link>
                    ))}
                    {!mine.length && (
                      <p className={small + " mt-3"}>
                        还没有事项。可以直接关联已有事项，原对话会一起显示。
                      </p>
                    )}
                  </CardContent>
                </Card>
                <Card>
                  <CardHeader title="最近的项目对话" />
                  <CardContent>
                    {chats.map((t) => (
                      <Link key={t.ID} className={row} href={"/c/" + t.ID}>
                        <span className="truncate">
                          {threadActivity(t, progress).title}
                        </span>
                        <ArrowUpRight size={15} />
                      </Link>
                    ))}
                    {!chats.length && (
                      <p className={small}>
                        事项关联对话后，可以在这里继续讨论。
                      </p>
                    )}
                  </CardContent>
                </Card>
                <Card>
                  <CardHeader
                    title="工作目录"
                    description="在事项中发起新对话时可指定这些目录。"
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
                            "节点不可用"}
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
                      >
                        设置工作目录
                      </Button>
                    )}
                  </CardContent>
                </Card>
              </div>
            ) : (
              <p>找不到此项目，请选择其他项目。</p>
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
      {dialog === "mission" && p && (
        <NewMission projectID={p.id} onClose={() => setDialog(null)} />
      )}
      <Dialog
        open={dialog === "link"}
        title="关联已有事项"
        description="只列出未归类的事项，关联时不会自动执行。"
        onOpenChange={(v) => {
          if (!v) setDialog(null);
        }}
      >
        <div className={stack}>
          <select
            className={field}
            aria-label="选择独立事项"
            value={mid}
            onChange={(e) => setMid(e.target.value)}
          >
            <option value="">
              {independent.length ? "选择独立事项" : "没有可关联的独立事项"}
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
          >
            确认关联
          </Button>
        </div>
      </Dialog>
    </div>
  );
}
