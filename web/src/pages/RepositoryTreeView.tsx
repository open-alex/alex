import { t } from "@lingui/core/macro";
import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "wouter";
import {
  BookMarked,
  ChevronDown,
  ChevronRight,
  Folder,
  GitBranch,
  Layers,
  Monitor,
  Plus,
} from "lucide-react";
import { Button } from "@/components/affect/button-clean";
import { AlertDialog, Dialog } from "@/components/affect/dialog-clean";
import { Issue, small, useRefreshWork } from "@/components/MissionActions";
import { api, type NodeInfo, type Project } from "@/api/client";
import { withoutRepository } from "./ProjectPlaces";
import type { Group, Repository } from "./repositoryTree";

function Online({ node }: { node?: NodeInfo }) {
  const online = node?.Status === "online";
  return (
    <span className="inline-flex items-center gap-1.5">
      <span
        className={
          "size-1.5 rounded-full " +
          (online ? "bg-emerald-500" : "bg-[var(--ink-3)]")
        }
      />
      {online ? t`在线` : t`离线`}
    </span>
  );
}

function RepositoryRow({ repo, selected, select, open }: {
  repo: Repository;
  selected: boolean;
  select?: () => void;
  open: () => void;
}) {
  const locations = repo.Locations;
  const devices = [...new Set(locations.map((l) => l.Name))];
  return (
    <article className="flex items-start gap-3 px-4 py-3 text-[13px]">
      {select && <input type="checkbox" className="mt-1" aria-label={t`选择 ${repo.Name}`}
        disabled={!locations.length} checked={selected} onChange={select} />}
      <div className="grid min-w-0 flex-1 gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(150px,30%)]">
        <details className="min-w-0">
          <summary className="cursor-pointer [overflow-wrap:anywhere]">
            <strong>{repo.Name}</strong>
            <span className="ml-2 text-[var(--ink-2)]">{devices.join("、") || t`未扫描到`}</span>
            {locations.length > 0 && locations.every((l) => l.DiscoveryOnly) && <span className="ml-2">{t`仅发现`}</span>}
          </summary>
          <div className={small + " mt-2 space-y-1 break-all"}>
            <p>{repo.Remote || t`没有远端`}{locations.some((l) => l.Main && l.Path !== l.Main) && t` · 多个工作树`}</p>
            {locations.map((l) => <p key={l.Node + l.Path}>{l.Name} <code>{l.Path}</code> {l.DiscoveryOnly && <span className="inline-block">{t`仅发现，未授权执行`}</span>}</p>)}
          </div>
        </details>
        <div className={small + " [overflow-wrap:anywhere]"}>
          {repo.projects.length ? t`用在 ` : t`没有项目在用`}
          {repo.projects.map((p, i) => (
            <span key={p.id}>{i > 0 && "、"}<Link className="text-[var(--working-fg)] hover:underline" href={"/projects/" + p.id}>{p.name}</Link></span>
          ))}
        </div>
      </div>
      <button className="shrink-0 text-[var(--working-fg)] hover:underline" onClick={open}>{t`详情`}</button>
    </article>
  );
}

export function RepositoryGroup({
  group,
  expanded,
  select,
  selected,
  edit,
  open,
}: {
  group: Group;
  expanded: boolean;
  select?: (id: string) => void;
  selected: Set<string>;
  edit: (p: Project) => void;
  open: (id: string) => void;
}) {
  const { project, device, repos } = group;
  const [shown, toggle] = useState(expanded);
  if (group.flat) return (
    <section className="min-w-0 divide-y divide-[var(--hairline)]">
      {repos.map((repo) => (
        <RepositoryRow key={repo.ID} repo={repo} selected={selected.has(repo.ID)}
          select={select && (() => select(repo.ID))} open={() => open(repo.ID)} />
      ))}
    </section>
  );
  const Icon = project ? Layers : device ? Monitor : Folder;
  const count = new Set(repos.flatMap((r) => r.Locations.map((l) => l.Node)))
    .size;
  return (
    <section className="min-w-0">
      <button
        type="button"
        aria-expanded={shown}
        onClick={() => toggle(!shown)}
        className="rt-row rt-head"
      >
        {shown ? <ChevronDown size={15} /> : <ChevronRight size={15} />}
        <Icon
          className={
            project
              ? "text-[var(--working-fg)]"
              : device?.Status === "online"
                ? "text-teal-500"
                : "text-[var(--ink-3)]"
          }
          size={18}
        />
        <span className="flex-1 truncate text-left font-medium">
          {group.label}
        </span>
        <span className="rt-meta">
          {t`${repos.length} 个仓库`}{device ? (
            <Online node={device} />
          ) : (
            count > 0 && <span>{t`${count} 台设备`}</span>
          )}
        </span>
      </button>
      {shown && (
        <>
          {project && (
            <div className="rt-actions">
              <Link href={"/projects/" + project.id}>{t`查看项目`}</Link>
              <button onClick={() => edit(project)}>{t`管理关联`}</button>
            </div>
          )}
          <div className="rt-children">
            {repos.map((repo) => {
              const locations = device
                ? repo.Locations.filter((l) => l.Node === device.ID)
                : repo.Locations;
              const authorized = locations.filter(
                (l) => !l.DiscoveryOnly,
              ).length;
              const link = project?.repositories?.find((r) => r.id === repo.ID);
              const title = link?.alias || repo.Name;
              return (
                <article key={repo.ID} className="flex items-center gap-2">
                  {select && (
                    <input
                      type="checkbox"
                      aria-label={t`选择 ${title}`}
                      disabled={!repo.Locations.length}
                      checked={selected.has(repo.ID)}
                      onChange={() => select(repo.ID)}
                    />
                  )}
                  <button
                    type="button"
                    className="rt-row"
                    onClick={() => open(repo.ID)}
                  >
                    <BookMarked size={16} className="text-[var(--ink-3)]" />
                    <span className="flex-1 min-w-0 text-left">
                      <span className="flex items-center gap-2">
                        <span className="truncate font-medium">{title}</span>
                        {link?.primary && (
                          <span className="shrink-0 text-xs text-[var(--working-fg)]">{t`主仓`}</span>
                        )}
                      </span>
                      <span
                        className="block truncate text-xs text-[var(--ink-2)]"
                        title={repo.Remote}
                      >
                        {repo.Remote ||
                          [
                            title === repo.Name ? t`本地仓库` : repo.Name,
                            locations[0]?.Name,
                          ]
                            .filter(Boolean)
                            .join(" · ")}
                      </span>
                    </span>
                    <span className="rt-meta">
                      {repo.projects.length > 1 && (
                        <span>{t`${repo.projects.length} 个项目共享`}</span>
                      )}
                      {locations.length > 0 && (
                        <span>{t`${locations.length} 个目录`}</span>
                      )}
                      <span
                        className="rt-access"
                        data-granted={authorized > 0 && !link?.metadata_only}
                      >
                        {!locations.length
                          ? t`未扫描到`
                          : link?.metadata_only
                            ? t`仅资料关联`
                            : !authorized
                              ? t`仅发现`
                              : authorized === locations.length
                                ? t`已授权`
                                : t`${authorized} 个已授权`}
                      </span>
                    </span>
                    <ChevronRight size={15} />
                  </button>
                </article>
              );
            })}
          </div>
        </>
      )}
    </section>
  );
}

export function RepositoryDetail({
  repo,
  nodes,
  close,
  edit,
  add,
}: {
  repo: Repository;
  nodes: NodeInfo[];
  close: () => void;
  edit: (p: Project) => void;
  add: () => void;
}) {
  const locations = repo.Locations;
  const ids = Array.from(new Set(locations.map((l) => l.Node)));
  const tools = Array.from(new Set(locations.flatMap((l) => l.Tools ?? [])));
  const [target, setTarget] = useState<Project>();
  const refresh = useRefreshWork();
  const client = useQueryClient();
  const unlink = useMutation({
    mutationFn: (project: Project) => {
      const { repos, folders } = withoutRepository(
        { repos: project.repositories ?? [], folders: project.folders },
        repo.ID,
      );
      return api.saveProject({
        id: project.id,
        name: project.name,
        description: project.description,
        revision: project.revision,
        repositories: repos,
        folders,
      });
    },
    onSuccess: async () => {
      if (!locations.length && repo.projects.length === 1) close();
      await Promise.all([
        refresh(),
        client.invalidateQueries({ queryKey: ["projectPolicies"] }),
      ]);
    },
  });
  return (
    <Dialog
      open
      className="rt-sheet"
      title={repo.Name}
      description={repo.Remote || t`本地 Git 仓库`}
      onOpenChange={(v) => {
        if (!v) close();
      }}
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={close}>{t`关闭详情`}</Button>
          <Button
            icon={<Plus size={15} />}
            disabled={!locations.length}
            onClick={add}
          >{t`加入项目`}</Button>
        </div>
      }
    >
      <div className="rt-detail">
        <p className="text-[var(--ink-2)]">
          {t`${ids.length} 台设备 · ${locations.length} 个目录 · ${repo.Sessions} 个会话`}</p>
        <h3>{t`所在项目`}</h3>
        {!repo.projects.length && (
          <p className="text-[var(--ink-2)]">{t`未关联项目`}</p>
        )}
        {repo.projects.map((project) => {
          const r = project.repositories!.find((r) => r.id === repo.ID)!;
          return (
            <div key={project.id} className="py-2" role="group" aria-label={project.name}>
              <div className="flex flex-wrap items-center gap-2">
                <Link
                  className="min-w-0 truncate flex-1 basis-28 font-medium hover:underline"
                  href={"/projects/" + project.id}
                >
                  {project.name}
                </Link>
                {r.primary && (
                  <span className="text-[var(--working-fg)]">{t`主仓`}</span>
                )}
                <div className="ml-auto flex flex-wrap gap-1">
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={() => edit(project)}
                  >{t`编辑关联`}</Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => {
                      unlink.reset();
                      setTarget(project);
                    }}
                  >{t`解除关联`}</Button>
                </div>
              </div>
              {(r.alias !== repo.Name || r.metadata_only) && (
                <p className="text-xs text-[var(--ink-2)]">
                  {[
                    r.alias !== repo.Name ? t`别名 · ${r.alias}` : "",
                    r.metadata_only ? t`仅资料关联` : "",
                  ]
                    .filter(Boolean)
                    .join(" · ")}
                </p>
              )}
              {r.reason && (
                <p className="mt-1 text-[var(--ink-2)]">{r.reason}</p>
              )}
            </div>
          );
        })}
        {target && (
          <AlertDialog
            open
            title={t`从「${target.name}」解除「${repo.Name}」的关联？`}
            description={t`将从该项目移除这个仓库在所有设备上的副本关联。保留本地文件和其他项目的关联。`}
            cancelLabel={t`取消`}
            confirmLabel={t`确认解除`}
            onConfirm={() => unlink.mutateAsync(target)}
            onOpenChange={(open) => {
              if (!open) setTarget(undefined);
            }}
          >
            <Issue error={unlink.error} />
          </AlertDialog>
        )}
        <h3>{t`所在设备`}</h3>
        {!ids.length && <p>{t`当前清单未扫描到该仓库，已保存的关联仍然保留。`}</p>}
        {ids.map((id) => {
          const node = nodes.find((n) => n.ID === id);
          const copies = locations.filter((l) => l.Node === id);
          return (
            <div key={id} className="mb-4">
              <div className="flex items-center gap-2">
                <Monitor size={15} />
                <b className="flex-1 truncate">
                  {node?.Name || copies[0].Name}
                </b>
                <Online node={node} />
              </div>
              {copies.map((c) => (
                <div
                  key={c.Path}
                  className="mt-2 rounded-lg bg-[var(--fill)] px-3 py-2.5"
                >
                  <div className="flex items-center gap-2 flex-wrap">
                    <GitBranch size={14} />
                    <span>{c.Branch || t`无分支`}</span>
                    {c.Path !== c.Main && (
                      <span className={small}>{t`附加工作树`}</span>
                    )}
                  </div>
                  <code className="block break-all text-xs my-1.5 text-[var(--ink-2)]">
                    {c.Path}
                  </code>
                  <p
                    className="rt-access text-xs text-[var(--ink-2)]"
                    data-granted={!c.DiscoveryOnly}
                  >
                    {c.DiscoveryOnly ? t`仅发现，未授权执行` : t`已授权执行`}
                    {c.Sessions > 0 ? t` · ${c.Sessions} 个会话` : ""}
                  </p>
                </div>
              ))}
            </div>
          );
        })}
        {!!tools.length && (
          <>
            <h3>{t`技术栈`}</h3>
            <p>{tools.join(" · ")}</p>
          </>
        )}
      </div>
    </Dialog>
  );
}
