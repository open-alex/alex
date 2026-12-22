import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type NodeInfo, type Project } from "@/api/client";
import { Dialog } from "@/components/affect/dialog-clean";
import { Button } from "@/components/affect/button-clean";
import { Switch } from "@/components/affect/switch-clean";
import { ProjectDirectoryBrowser } from "@/components/ProjectDirectoryBrowser";
import { field, Issue, useRefreshWork } from "@/components/MissionActions";

export function RepositoryImport({
  nodes,
  projects,
  onClose,
}: {
  nodes: NodeInfo[];
  projects: Project[];
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const refresh = useRefreshWork();
  const [id, setID] = useState("");
  const node =
    nodes.find((n) => n.ID === id) ||
    nodes.find((n) => n.Status === "online") ||
    nodes[0];
  const [root, setRoot] = useState("");
  const [browse, setBrowse] = useState(false);
  const [selected, setSelected] = useState<string[]>([]);
  const [notice, setNotice] = useState("");
  const [scan, setScan] =
    useState<Awaited<ReturnType<typeof api.repositories>>["scan"]>();
  const key = ["repoWatches"];
  const status = useQuery({
    queryKey: key,
    queryFn: api.repositories,
    gcTime: 0,
    retry: false,
  });
  const watch = status.data?.watches[node?.ID];
  const linked = (path: string) =>
    projects.some((p) =>
      p.folders?.some(
        (f) =>
          f.node_id === node?.ID && (f.path === path || f.git_root === path),
      ),
    );
  const action = useMutation({
    mutationFn: api.scanRepositories,
    onSuccess: async (result, input) => {
      qc.setQueryData(key, result);
      if (input.action === "scan") {
        setScan(result.scan);
        setRoot(result.scan.root);
        setSelected((result.scan.paths || []).filter((p) => !linked(p)));
        setNotice("");
      } else if (input.action === "import") {
        await refresh();
        setSelected([]);
        setNotice("已导入 " + result.added + " 个项目。已关联的仓库已跳过。");
      } else
        setNotice(
          input.action === "watch"
            ? "已开启自动导入，只添加此后新发现的仓库。"
            : "已停止自动导入，已有项目保留。",
        );
    },
  });
  const clear = (path: string) => {
    setRoot(path);
    setScan(undefined);
    setSelected([]);
    setNotice("");
    setBrowse(false);
    action.reset();
  };
  const busy = action.isPending;
  const run = (name: string) =>
    action.mutate({
      action: name,
      node: node.ID,
      root: root.trim(),
      paths: name === "import" ? selected : undefined,
    });
  const paths = scan?.paths || [];
  const possible = paths.filter((p) => !linked(p));
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title="按目录导入项目"
      description="扫描已授权目录下五层以内的 Git 工作目录。每个仓库创建一个项目，不下载代码或开启托管。"
      footer={
        <div className="flex gap-2">
          <Button variant="secondary" onClick={onClose}>
            关闭
          </Button>
          <Button
            disabled={!selected.length || busy}
            onClick={() => run("import")}
          >
            导入所选 {selected.length} 个仓库
          </Button>
        </div>
      }
    >
      <div className="flex min-w-0 flex-col gap-3 text-[13px]">
        <label>
          执行节点
          <select
            aria-label="扫描节点"
            className={field}
            value={node?.ID || ""}
            disabled={busy}
            onChange={(e) => {
              setID(e.target.value);
              clear("");
            }}
          >
            {nodes.map((n) => (
              <option key={n.ID} value={n.ID}>
                {n.Name}
                {n.Status !== "online" ? " · 离线" : ""}
              </option>
            ))}
          </select>
        </label>
        <label>
          扫描目录
          <input
            aria-label="扫描目录"
            className={field}
            placeholder="留空使用节点首个授权目录"
            value={root}
            disabled={busy}
            onChange={(e) => clear(e.target.value)}
          />
        </label>
        <div className="flex gap-2">
          <Button
            size="sm"
            variant="secondary"
            disabled={busy || node?.Status !== "online"}
            onClick={() => setBrowse(!browse)}
          >
            选择范围
          </Button>
          <Button
            size="sm"
            disabled={busy || node?.Status !== "online"}
            onClick={() => run("scan")}
          >
            开始扫描
          </Button>
        </div>
        {browse && node && (
          <ProjectDirectoryBrowser
            nodeID={node.ID}
            name={node.Name}
            initial={root}
            online={node.Status === "online"}
            onSelect={(path) => clear(path)}
            onClose={() => setBrowse(false)}
          />
        )}
        {busy && <p>正在核对节点目录…</p>}
        <Issue error={action.error || status.error} />
        {notice && <p role="status">{notice}</p>}
        {scan && (
          <>
            <p>
              发现 {paths.length} 个仓库 · 可导入 {possible.length}{" "}
              个。跳过隐藏目录、依赖、符号链接和已有项目。
            </p>
            {(scan.limited || scan.skipped > 0) && (
              <p role="alert">
                扫描未覆盖全部目录。请缩小范围，检查权限或独立工作树。
              </p>
            )}
            {possible.length > 0 && (
              <label>
                <input
                  type="checkbox"
                  checked={selected.length === possible.length}
                  disabled={busy}
                  onChange={(e) =>
                    setSelected(e.target.checked ? possible : [])
                  }
                />{" "}
                全选可导入仓库
              </label>
            )}
            <div className="max-h-56 overflow-y-auto">
              {paths.map((path) => (
                <label
                  key={path}
                  className="flex items-start gap-2 border-t border-[var(--hairline)] py-2"
                >
                  <input
                    type="checkbox"
                    checked={selected.includes(path)}
                    disabled={busy || linked(path)}
                    onChange={(e) =>
                      setSelected(
                        e.target.checked
                          ? [...selected, path]
                          : selected.filter((p) => p !== path),
                      )
                    }
                  />
                  <span className="min-w-0 flex-1 break-all">
                    <strong>{path.split("/").pop()}</strong>
                    <span className="block text-[12px] text-[var(--ink-3)]">
                      {path}
                    </span>
                  </span>
                  {linked(path) && <span>已关联</span>}
                </label>
              ))}
            </div>
          </>
        )}
        {(scan || watch) && (
          <Switch
            label="自动导入新仓库"
            checked={!!watch}
            disabled={
              busy || (!watch && (!scan || scan.limited || !!scan.skipped))
            }
            description="每小时检查一次。仅导入开启后新增的仓库，现有仓库请手动勾选。同名项目会加编号。"
            onChange={(e) => run(e.target.checked ? "watch" : "stop")}
          />
        )}
        {watch && (
          <p className="break-all">
            自动扫描范围 · {watch.root}
            <br />
            上次检查 {new Date(watch.last).toLocaleString()} · 新增{" "}
            {watch.added} 个 {watch.problem}
          </p>
        )}
      </div>
    </Dialog>
  );
}
