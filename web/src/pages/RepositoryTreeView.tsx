import { useState } from "react";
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
import { Dialog } from "@/components/affect/dialog-clean";
import { small } from "@/components/MissionActions";
import type { NodeInfo, Project } from "@/api/client";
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
      {online ? "在线" : "离线"}
    </span>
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
          {repos.length} 个仓库
          {device ? (
            <Online node={device} />
          ) : (
            count > 0 && <span>{count} 台设备</span>
          )}
        </span>
      </button>
      {shown && (
        <>
          {project && (
            <div className="rt-actions">
              <Link href={"/projects/" + project.id}>查看项目</Link>
              <button onClick={() => edit(project)}>管理关联</button>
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
                      aria-label={"选择 " + title}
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
                          <span className="shrink-0 text-xs text-[var(--working-fg)]">
                            主仓
                          </span>
                        )}
                      </span>
                      <span
                        className="block truncate text-xs text-[var(--ink-2)]"
                        title={repo.Remote}
                      >
                        {repo.Remote ||
                          [
                            title === repo.Name ? "本地仓库" : repo.Name,
                            locations[0]?.Name,
                          ]
                            .filter(Boolean)
                            .join(" · ")}
                      </span>
                    </span>
                    <span className="rt-meta">
                      {repo.projects.length > 1 && (
                        <span>{repo.projects.length} 个项目共享</span>
                      )}
                      {locations.length > 0 && (
                        <span>{locations.length} 个目录</span>
                      )}
                      <span
                        className="rt-access"
                        data-granted={authorized > 0 && !link?.metadata_only}
                      >
                        {!locations.length
                          ? "未扫描到"
                          : link?.metadata_only
                            ? "仅资料关联"
                            : !authorized
                              ? "仅发现"
                              : authorized === locations.length
                                ? "已授权"
                                : authorized + " 个已授权"}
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
  return (
    <Dialog
      open
      className="rt-sheet"
      title={repo.Name}
      description={repo.Remote || "本地 Git 仓库"}
      onOpenChange={(v) => {
        if (!v) close();
      }}
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={close}>
            关闭详情
          </Button>
          <Button
            icon={<Plus size={15} />}
            disabled={!locations.length}
            onClick={add}
          >
            加入项目
          </Button>
        </div>
      }
    >
      <div className="rt-detail">
        <p className="text-[var(--ink-2)]">
          {ids.length} 台设备 · {locations.length} 个目录 · {repo.Sessions}{" "}
          个会话
        </p>
        <h3>所在项目</h3>
        {!repo.projects.length && (
          <p className="text-[var(--ink-2)]">未关联项目</p>
        )}
        {repo.projects.map((project) => {
          const r = project.repositories!.find((r) => r.id === repo.ID)!;
          return (
            <div key={project.id} className="py-2">
              <div className="flex items-center gap-3">
                <Link
                  className="min-w-0 truncate flex-1 font-medium hover:underline"
                  href={"/projects/" + project.id}
                >
                  {project.name}
                </Link>
                {r.primary && (
                  <span className="text-[var(--working-fg)]">主仓</span>
                )}
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => edit(project)}
                >
                  编辑关联
                </Button>
              </div>
              {(r.alias !== repo.Name || r.metadata_only) && (
                <p className="text-xs text-[var(--ink-2)]">
                  {[
                    r.alias !== repo.Name ? "别名 · " + r.alias : "",
                    r.metadata_only ? "仅资料关联" : "",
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
        <h3>所在设备</h3>
        {!ids.length && <p>当前清单未扫描到该仓库，已保存的关联仍然保留。</p>}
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
                    <span>{c.Branch || "无分支"}</span>
                    {c.Path !== c.Main && (
                      <span className={small}>附加工作树</span>
                    )}
                  </div>
                  <code className="block break-all text-xs my-1.5 text-[var(--ink-2)]">
                    {c.Path}
                  </code>
                  <p
                    className="rt-access text-xs text-[var(--ink-2)]"
                    data-granted={!c.DiscoveryOnly}
                  >
                    {c.DiscoveryOnly ? "仅发现，未授权执行" : "已授权执行"}
                    {c.Sessions > 0 ? " · " + c.Sessions + " 个会话" : ""}
                  </p>
                </div>
              ))}
            </div>
          );
        })}
        {!!tools.length && (
          <>
            <h3>技术栈</h3>
            <p>{tools.join(" · ")}</p>
          </>
        )}
      </div>
    </Dialog>
  );
}
