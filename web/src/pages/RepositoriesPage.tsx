import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useLocation, useSearch } from "wouter";
import {
  BookMarked,
  ChevronRight,
  Plus,
  ScanLine,
  Search,
  Settings2,
} from "lucide-react";
import { api, type Project, type RepoSelection } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { Issue, small } from "@/components/MissionActions";
import { ProjectForm } from "./ProjectsPage";
import { RepositoryImport } from "./RepositoryImport";
import { RepositoryScanDialog } from "./RepositoryScanDialog";
import { RepositoryDetail, RepositoryGroup } from "./RepositoryTreeView";
import {
  repositories,
  repositoryTree,
  selections,
  type View,
} from "./repositoryTree";
import "./repositories.css";

export function RepositoriesPage() {
  const projects = useQuery({
    queryKey: ["projects"],
    queryFn: api.projects,
    retry: false,
  });
  const fleet = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const inventory = useQuery({
    queryKey: ["repositoryMap"],
    queryFn: api.repositoryMap,
    retry: false,
    gcTime: 0,
  });
  const [, navigate] = useLocation();
  const repoId = new URLSearchParams(useSearch()).get("repo");
  const [view, setView] = useState<View>("project");
  const [filter, setFilter] = useState("");
  const [panel, show] = useState<"scan" | "import" | "link" | null>(null);
  const [editor, edit] = useState<{
    project?: Project;
    initial?: RepoSelection[];
  }>();
  const [notice, notify] = useState("");
  const [batch, select] = useState<Set<string>>();
  const state = inventory.data?.State;
  const nodes = fleet.data ?? [];
  const list = projects.data ?? [];
  const repos = repositories(inventory.data?.Groups ?? [], list);
  const groups = repositoryTree(repos, list, nodes, view, filter);
  const focused = repos.find((g) => g.ID === repoId);
  const selected = repos.filter((r) => batch?.has(r.ID) && r.Locations.length);
  const targets = focused ? [focused] : selected;
  const total = repos.reduce((n, g) => n + g.Locations.length, 0);
  const issues =
    state?.Nodes?.filter((n) => n.Data.Limited || n.Data.Problem) ?? [];
  const error = inventory.error || projects.error || fleet.error;
  const ready = !!state && !!projects.data && !!fleet.data;
  const close = () => {
    if (repoId) navigate("/repositories", { replace: true });
  };
  const form = (project?: Project, initial?: RepoSelection[]) => {
    close();
    show(null);
    edit({ project, initial });
  };
  const toggle = (id: string) => {
    const next = new Set(batch);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    select(next);
  };
  return (
    <div className="min-w-0 flex-1 overflow-y-auto">
      <header className="flex h-12 items-center justify-between border-b border-[var(--hairline)] px-5 max-md:px-3">
        <h1 className="font-semibold">仓库</h1>
        <div className="flex gap-2">
          <Button
            variant="secondary"
            size="sm"
            icon={<Plus size={15} />}
            disabled={!ready}
            onClick={() => form()}
          >
            新建项目
          </Button>
          <Button
            size="sm"
            icon={<ScanLine size={15} />}
            disabled={!state || !fleet.data}
            onClick={() => show("scan")}
          >
            扫描设备
          </Button>
        </div>
      </header>
      <div className="mx-auto max-w-[960px] px-5 py-7 max-md:px-3 max-md:py-4">
        <Issue error={error} />
        {error && (
          <Button
            onClick={() => {
              void projects.refetch();
              void fleet.refetch();
              void inventory.refetch();
            }}
          >
            重试
          </Button>
        )}
        {!ready && !error && <p>正在读取仓库…</p>}
        {ready && (
          <>
            <div className="mb-3 flex flex-wrap gap-2 items-center justify-between">
              <div className="text-sm font-medium">
                {repos.length} 个仓库 · {total} 个工作目录
              </div>
              <Button
                variant="ghost"
                size="sm"
                onClick={() => select(batch ? undefined : new Set())}
                disabled={!total}
              >
                {batch ? "取消选择" : "批量关联"}
              </Button>
            </div>
            {notice && (
              <p
                className="text-[13px] mb-3 text-[var(--working-fg)]"
                role="status"
              >
                {notice}
              </p>
            )}
            {!!issues.length && (
              <button
                className="mb-3 text-[13px] underline"
                onClick={() => show("scan")}
              >
                {issues.map((n) => n.Name).join("、")} 扫描不完整，查看详情
              </button>
            )}
            <div className="rounded-xl border border-[var(--border)] bg-[var(--surface)] overflow-hidden">
              <div className="flex flex-wrap items-center gap-3 border-b border-[var(--hairline)] p-3">
                <label className="flex flex-1 min-w-0 basis-60 items-center gap-2 rounded-lg px-2.5 bg-[var(--fill)] focus-within:ring-1 focus-within:ring-[var(--working-fg)]">
                  <Search size={16} className="shrink-0 text-[var(--ink-3)]" />
                  <input
                    type="search"
                    aria-label="搜索仓库"
                    placeholder="搜索仓库、项目、远端或设备"
                    className="flex-1 min-w-0 h-9 text-[13px] outline-none"
                    value={filter}
                    onChange={(e) => setFilter(e.target.value)}
                  />
                </label>
                <div
                  className="flex gap-0.5 p-0.5 bg-[var(--fill)] rounded-lg max-sm:w-full"
                  role="group"
                  aria-label="仓库分组"
                >
                  {(["project", "device"] as const).map((v) => (
                    <button
                      key={v}
                      aria-pressed={v === view}
                      onClick={() => setView(v)}
                      className={
                        "flex-1 whitespace-nowrap rounded-md px-4 py-1.5 text-[13px] " +
                        (view === v
                          ? "bg-[var(--surface)] shadow-sm font-medium"
                          : "text-[var(--ink-2)]")
                      }
                    >
                      {v === "project" ? "按项目" : "按设备"}
                    </button>
                  ))}
                </div>
              </div>
              {batch && (
                <div className="flex items-center justify-between gap-2 bg-[var(--working-soft)] px-4 py-2 text-[13px]">
                  <span>已选 {selected.length} 个仓库</span>
                  <Button
                    size="sm"
                    disabled={!selected.length}
                    onClick={() => show("link")}
                  >
                    加入项目
                  </Button>
                </div>
              )}
              <div className="divide-y divide-[var(--hairline)]">
                {groups.map((group) => (
                  <RepositoryGroup
                    key={
                      view +
                      ":" +
                      group.id +
                      ":" +
                      !!filter.trim() +
                      ":" +
                      !!batch
                    }
                    group={group}
                    expanded={
                      !!filter.trim() ||
                      (!group.project && !group.device) ||
                      !!batch
                    }
                    selected={batch ?? new Set()}
                    select={batch ? toggle : undefined}
                    edit={form}
                    open={(id) =>
                      navigate("/repositories?repo=" + encodeURIComponent(id))
                    }
                  />
                ))}
                {!groups.length && filter.trim() && (
                  <p className="text-center text-[var(--ink-2)] text-sm py-9">
                    没有匹配的仓库
                  </p>
                )}
                {!repos.length && !filter.trim() && (
                  <div className="py-10 text-center">
                    <BookMarked
                      className="mx-auto mb-3 text-[var(--ink-3)]"
                      size={28}
                    />
                    <h2 className="font-medium text-[15px]">还没有发现仓库</h2>
                    <p className={small + " my-2 px-4"}>
                      扫描设备上的 Git 仓库，同一远端的副本会合并显示。
                    </p>
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => show("scan")}
                    >
                      选择扫描设备
                    </Button>
                  </div>
                )}
              </div>
            </div>
            <div className="mt-3 flex flex-wrap items-center justify-between gap-2">
              <button
                className="flex items-center gap-1 text-[13px] text-[var(--ink-2)] hover:underline text-left"
                onClick={() => show("scan")}
              >
                <Settings2 size={14} />
                {state.Nodes?.length
                  ? (state.Automatic ? "每小时更新" : "手动更新") +
                    " · 上次扫描 " +
                    new Date(state.At).toLocaleString("zh-CN", {
                      month: "numeric",
                      day: "numeric",
                      hour: "2-digit",
                      minute: "2-digit",
                      hour12: false,
                    })
                  : "扫描设置"}
              </button>
              <button
                className="flex items-center gap-1 text-[13px] text-[var(--ink-2)] hover:underline"
                onClick={() => show("import")}
              >
                按目录导入项目
                <ChevronRight size={14} />
              </button>
            </div>
            {repoId && !focused && (
              <p role="alert">
                当前清单中没有此仓库。<button onClick={close}>返回清单</button>
              </p>
            )}
            {focused && !panel && !editor && (
              <RepositoryDetail
                repo={focused}
                nodes={nodes}
                close={close}
                add={() => show("link")}
                edit={form}
              />
            )}
            {panel === "link" && (
              <Dialog
                open
                title="加入项目"
                description={targets.map((g) => g.Name).join("、")}
                onOpenChange={(v) => {
                  if (!v) show(null);
                }}
              >
                <div className="divide-y divide-[var(--hairline)]">
                  <button
                    className="rt-row text-[var(--working-fg)]"
                    onClick={() => form(undefined, selections(targets))}
                  >
                    <Plus size={16} />
                    新建项目
                  </button>
                  {list.map((p) => {
                    const initial = selections(targets, p);
                    return (
                      <button
                        className="rt-row disabled:opacity-50"
                        key={p.id}
                        disabled={!initial.length}
                        onClick={() => form(p, initial)}
                      >
                        <span className="flex-1 text-left truncate">
                          {p.name}
                        </span>
                        {initial.length ? <ChevronRight size={16} /> : "已关联"}
                      </button>
                    );
                  })}
                </div>
              </Dialog>
            )}
            {editor && (
              <ProjectForm
                value={editor.project}
                initial={editor.initial}
                onClose={() => edit(undefined)}
              />
            )}
            {panel === "import" && (
              <RepositoryImport
                nodes={nodes}
                projects={list}
                onClose={() => show(null)}
              />
            )}
          </>
        )}
        {panel === "scan" && state && (
          <RepositoryScanDialog
            nodes={nodes}
            state={state}
            close={(message) => {
              show(null);
              if (message) {
                notify(message);
                select(undefined);
                setFilter("");
              }
            }}
          />
        )}
      </div>
    </div>
  );
}
