import { useState } from "react";
import { useQuery, useQueryClient, useMutation } from "@tanstack/react-query";
import { Link } from "wouter";
import { api, type NodeInfo, type Project } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Switch } from "@/components/affect/switch-clean";
import { field, useRefreshWork } from "@/components/MissionActions";
import { Network } from "lucide-react";

const key = ["repositoryMap"];
const hint = "text-[12px] leading-relaxed text-[var(--ink-3)]";
export function RepositoryMap({
  nodes,
  projects,
}: {
  nodes: NodeInfo[];
  projects: Project[];
}) {
  const qc = useQueryClient();
  const reload = useRefreshWork();
  const query = useQuery({
    queryKey: key,
    queryFn: api.repositoryMap,
    retry: false,
    gcTime: 0,
  });
  const state = query.data?.State;
  const groups = query.data?.Groups || [];
  const [selected, setSelected] = useState<string[]>();
  const [repos, setRepos] = useState<string[]>([]);
  const [project, setProject] = useState("");
  const [name, setName] = useState("");
  const [automatic, setAuto] = useState<boolean>();
  const [sessions, setSessions] = useState<boolean>();
  const [once, setOnce] = useState(false);
  const [notice, setNotice] = useState("");
  const [filter, setFilter] = useState("");
  const [open, setOpen] = useState(false);
  const chosen =
    selected ??
    (state?.Nodes?.length
      ? state.Nodes.map((n) => n.Node)
      : nodes.filter((n) => n.Status === "online").map((n) => n.ID));
  const auto = automatic ?? state?.Automatic ?? false;
  const usage = sessions ?? state?.UseSessions ?? false;
  const mutation = useMutation({
    mutationFn: api.changeRepositoryMap,
    onSuccess: async (result, args) => {
      qc.setQueryData(key, result);
      setOnce(false);
      setRepos([]);
      setFilter("");
      setProject("");
      setName("");
      if (args.Action === "link") {
        await reload();
        setNotice("已关联到项目，未开启托管。");
      } else if (args.Action === "clear") {
        setSelected(undefined);
        setAuto(false);
        setSessions(false);
        setNotice("已清除清单，现有项目保持不变。");
      } else {
        setNotice("清单已更新，尚未更改项目。");
      }
    },
  });
  const busy = mutation.isPending;
  const run = (Action: string) => {
    setNotice("");
    mutation.mutate({
      Action,
      Revision: state?.Revision ?? 0,
      Nodes: chosen,
      UseSessions: usage,
      DiscoveryOnce: Action === "scan" && usage && once && !auto,
      Automatic: auto,
      Repos: repos,
      Name: name.trim(),
      Project: project,
    });
  };
  const total = groups.reduce((n, g) => n + g.Locations.length, 0);
  const shown = groups.filter((g) =>
    [g.Name, g.Remote, ...g.Locations.map((x) => x.Name + " " + x.Path)]
      .join(" ")
      .toLowerCase()
      .includes(filter.trim().toLowerCase()),
  );
  return (
    <section className="mb-4 min-w-0 rounded-xl border border-[var(--hairline)] bg-[var(--surface)] p-4 text-[13px]">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="font-semibold flex gap-2 items-center">
            <Network size={16} />
            跨节点仓库
          </h2>
          <p className={hint}>
            {state?.Nodes?.length
              ? groups.length +
                " 个仓库 · " +
                total +
                " 个工作目录 · " +
                new Date(state.At).toLocaleString()
              : "先归并同一远端的副本，再把相关仓库关联到项目。"}
          </p>
        </div>
        <Button size="sm" variant="secondary" onClick={() => setOpen(!open)}>
          {open ? "收起仓库清单" : "查看仓库清单"}
        </Button>
      </div>
      {open && (
        <div className="mt-3 space-y-3">
          <fieldset disabled={busy} className="flex flex-wrap gap-3">
            {nodes.map((n) => (
              <label key={n.ID} className="flex items-center gap-1">
                <input
                  type="checkbox"
                  checked={chosen.includes(n.ID)}
                  onChange={(e) =>
                    setSelected(
                      e.target.checked
                        ? [...chosen, n.ID]
                        : chosen.filter((k) => k !== n.ID),
                    )
                  }
                />
                {n.Name}
                {n.Status === "online" ? "" : " · 离线"}
              </label>
            ))}
          </fieldset>
          <div className="grid gap-3 md:grid-cols-2">
            <Switch
              label="参考原生会话工作目录"
              checked={usage}
              disabled={busy}
              onChange={(e) => {
                setSessions(e.target.checked);
                setOnce(false);
              }}
              description="统计已选会话工作目录。默认仅检查已获项目授权的范围。"
            />
            <Switch
              label="每小时更新清单"
              checked={auto}
              disabled={busy}
              onChange={(e) => {
                setAuto(e.target.checked);
                setOnce(false);
              }}
              description="点击汇总后生效。只更新仓库信息，不自动创建或修改项目。"
            />
          </div>
          {usage && (
            <Switch
              label="本次只读识别其他会话仓库"
              checked={once}
              disabled={busy || auto}
              onChange={(e) => setOnce(e.target.checked)}
              description="仅限已选会话在本人主目录内使用过的路径。仅查看仓库和分支等元数据，不读取文件正文、不开放目录执行。开启定时更新时不可用。"
            />
          )}
          <div className="flex flex-wrap gap-2">
            <Button
              size="sm"
              disabled={busy || !chosen.length || !state}
              onClick={() => run("scan")}
            >
              {busy ? "正在核对…" : "汇总所选节点"}
            </Button>
            {!!state?.Nodes?.length && (
              <Button
                size="sm"
                variant="ghost"
                disabled={busy}
                onClick={() => {
                  if (
                    confirm(
                      "清除仓库清单并停止定时更新？现有项目和本地仓库不受影响。",
                    )
                  )
                    run("clear");
                }}
              >
                清除清单
              </Button>
            )}
          </div>
          {state?.Nodes?.map((n) => (
            <p key={n.Node} className={hint}>
              {n.Name || n.Node} ·{" "}
              {n.Data.Problem ||
                n.Data.Roots +
                  " 个授权根目录 · 跳过 " +
                  n.Data.Skipped +
                  " 项 · 范围外会话 " +
                  n.Data.Outside +
                  (n.Data.Limited ? " · 扫描未覆盖全部目录" : "")}
            </p>
          ))}
          {(query.error || mutation.error) && (
            <p role="alert">{(query.error || mutation.error)?.message}</p>
          )}
          {notice && <p role="status">{notice}</p>}
          {!!groups.length && (
            <>
              <input
                aria-label="筛选仓库清单"
                className={field}
                placeholder="按名称、远端或设备筛选"
                value={filter}
                onChange={(e) => setFilter(e.target.value)}
              />
              <div className="max-h-96 overflow-y-auto">
                {shown.map((g) => (
                  <article
                    key={g.ID}
                    className="border-t border-[var(--hairline)] py-3"
                  >
                    <label className="flex items-center gap-2">
                      <input
                        type="checkbox"
                        checked={repos.includes(g.ID)}
                        disabled={
                          busy || g.Locations.every((c) => c.DiscoveryOnly)
                        }
                        onChange={(e) =>
                          setRepos(
                            e.target.checked
                              ? [...repos, g.ID]
                              : repos.filter((id) => id !== g.ID),
                          )
                        }
                      />
                      <strong className="break-all">{g.Name}</strong>
                      <span className={hint}>
                        {g.Locations.length} 个目录 · {g.Sessions} 个会话
                      </span>
                    </label>
                    <p className={hint + " break-all"}>
                      {g.Remote || "无可合并远端，仅按设备和主工作树识别"}
                    </p>
                    {g.Locations.map((c) => (
                      <div
                        key={c.Node + c.Path}
                        className="ml-5 mt-2 break-all"
                      >
                        <p>
                          {c.Name} · {c.Branch}
                          {c.DiscoveryOnly ? " · 仅发现，未授权执行" : ""}
                          {c.Path !== c.Main ? " · 附加工作树" : ""} ·{" "}
                          {c.Tools?.join(" / ") || "Git"}
                        </p>
                        <p className={hint}>{c.Path}</p>
                        {projects
                          .filter((p) =>
                            p.repositories?.some(r=>r.id===g.ID)||p.folders?.some(
                              (f) => f.node_id === c.Node && f.path === c.Path,
                            ),
                          )
                          .map((p) => (
                            <Link
                              key={p.id}
                              className="mr-2 underline"
                              href={"/projects/" + p.id}
                            >
                              {p.name}
                            </Link>
                          ))}
                      </div>
                    ))}
                  </article>
                ))}
              </div>
              <div className="flex flex-wrap gap-2 items-center">
                <label className="min-w-0 flex-1 basis-40">
                  目标项目
                  <select
                    className={field}
                    value={project}
                    onChange={(e) => setProject(e.target.value)}
                  >
                    <option value="">新建一个项目</option>
                    {projects.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name}
                      </option>
                    ))}
                  </select>
                </label>
                {!project && (
                  <label className="min-w-0 flex-1 basis-40">
                    新项目名称
                    <input
                      className={field}
                      maxLength={70}
                      value={name}
                      onChange={(e) => setName(e.target.value)}
                    />
                  </label>
                )}
              </div>
              <p className={hint}>
                仅关联具备项目授权的目录。标为「仅发现」的目录需先在对应节点授权。已有关联保留，关联前会重新核验节点和远端。
              </p>
              <Button
                size="sm"
                disabled={busy || !repos.length || (!project && !name.trim())}
                onClick={() => run("link")}
              >
                关联 {repos.length} 个仓库
              </Button>
            </>
          )}
        </div>
      )}
    </section>
  );
}
