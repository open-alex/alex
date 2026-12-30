import { t } from "@lingui/core/macro";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "@/api/client";
import { ProjectDirectoryBrowser } from "@/components/ProjectDirectoryBrowser";
import { Issue, field, small } from "@/components/MissionActions";
import { DeviceSelect, usualDevice } from "./DeviceSelect";

/** 项目叫什么，目录就叫什么，只换掉路径里不能有的字。 */
const asFolder = (name: string) => name.replace(/[/\\:]/g, "-").replace(/^[.\s]+/, "").trim();

/** 要给项目新建的那个目录：在哪台设备、放在哪里、叫什么。 */
export function useNewDirectory(project: string, wanted: boolean) {
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const [picked, pick] = useState<string>();
  const [typed, type] = useState<string>();
  const [parent, setParent] = useState<string>();
  const [git, setGit] = useState(false);
  const node = nodes.data?.find((n) => n.ID === picked) ?? usualDevice(nodes.data);
  const top = useQuery({
    queryKey: ["newProjectsIn", node?.ID],
    queryFn: ({ signal }) => api.browseProject(node!.ID, "", "", false, 0, signal),
    enabled: wanted && node?.Status === "online",
    retry: false,
  });
  const name = typed ?? asFolder(project);
  const at = parent ?? top.data?.new_in ?? "";
  return {
    nodes, node, top, git, setGit, name, type, moved: parent, setParent,
    /** 旧版本的设备不会说新目录该放哪，也建不了。 */
    old: !!top.data && !top.data.new_in,
    pick: (id: string) => {
      pick(id);
      setParent(undefined);
    },
    path: at && name ? at.replace(/\/$/, "") + "/" + name : "",
    ready: node?.Status === "online" && !!at && !!top.data?.new_in && !!name.trim() && !/[/\\]/.test(name) && !/^\.+$/.test(name),
    get make() {
      return { node_id: node?.ID ?? "", path: this.path, git };
    },
  };
}

export function NewDirectory({ dir, touch }: { dir: ReturnType<typeof useNewDirectory>; touch: () => void }) {
  const [moving, setMoving] = useState(false);
  const { node } = dir;
  if (dir.nodes.data && !node) return <p className={small}>{t`没有在线的设备，现在建不了目录。可以先选「先不定」，等设备连上再建。`}</p>;
  // 设备一个目录都没放开时，要先在浏览里放开。
  const browsing = moving || dir.top.isError;
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <div className="grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] gap-2">
        <DeviceSelect label={t`设备`} nodes={dir.nodes.data ?? []} value={node?.ID ?? ""} onChange={(id) => {
          touch();
          setMoving(false);
          dir.pick(id);
        }} />
        <input className={field} aria-label={t`目录名`} placeholder={t`目录名`} value={dir.name} onChange={(e) => {
          touch();
          dir.type(e.target.value);
        }} />
      </div>
      {node?.Status !== "online" ? <p className={small}>{t`这台设备不在线，换一台，或者先选「先不定」。`}</p>
        : dir.old ? <p className={small}>{t`这台设备上的 Alex 版本太旧，还不会建目录。先到设备页更新它，或者换一台。`}</p>
        : (
          <p className="flex min-w-0 flex-wrap items-baseline gap-x-2 text-[12px]">
            <code className="min-w-0 break-all text-[var(--ink-2)]" data-new-directory>{dir.path || (dir.top.isLoading ? t`正在看放在哪里合适…` : t`写上项目名称，目录就跟着它叫`)}</code>
            {!browsing && <button type="button" className="text-[var(--working-fg)] hover:underline" onClick={() => setMoving(true)}>{t`换个位置`}</button>}
          </p>
        )}
      {browsing && node && (
        <ProjectDirectoryBrowser
          key={node.ID}
          nodeID={node.ID}
          name={node.Name}
          online={node.Status === "online"}
          initial={dir.moved ?? ""} // 默认的那个可能还没建出来，从设备的起点翻起
          pick={t`放在这里`}
          onSelect={(path) => {
            touch();
            dir.setParent(path);
            setMoving(false);
            if (dir.top.isError) void dir.top.refetch();
          }}
          onClose={() => setMoving(false)}
        />
      )}
      {dir.ready && (
        <label className="flex items-center gap-2 text-[13px]">
          <input type="checkbox" checked={dir.git} onChange={(e) => dir.setGit(e.target.checked)} />
          {t`同时初始化 Git`}
          <span className={small}>{t`写代码时选`}</span>
        </label>
      )}
      {!dir.top.isError && <Issue error={dir.nodes.error} />}
    </div>
  );
}
