import { t } from "@lingui/core/macro";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, type NodeInfo } from "@/api/client";
import { Button } from "@/components/kit/button";
import { CheckField, PickField, TextField } from "@/components/kit/form";
import { Flex, Grid, Stack, Text } from "@/components/kit/layout";
import { ProjectDirectoryBrowser } from "@/components/ProjectDirectoryBrowser";

/** 没挑过设备时先用哪台：Alex 自己在的那台，它不在线就用别的在线的。 */
export const usualDevice = (nodes: NodeInfo[] = []) => {
  const online = nodes.filter((n) => n.Status === "online");
  return online.find((n) => n.Labels?.local === "true" || n.Name === "local") ?? online[0];
};
export const PickDevice = ({ nodes, value, onChange }: { nodes: NodeInfo[]; value: string; onChange: (id: string) => void }) => (
  <PickField name={t`设备`} value={value} onChange={onChange} of={nodes.map((n) => ({ value: n.ID, label: n.Name + (n.Status === "online" ? "" : t`（离线）`) }))} />
);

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

const Word = ({ children }: { children: string }) => <Text block size="xs" tone="soft">{children}</Text>;

export function NewDirectory({ dir, touch }: { dir: ReturnType<typeof useNewDirectory>; touch: () => void }) {
  const [moving, setMoving] = useState(false);
  const { node } = dir;
  if (dir.nodes.data && !node) return <Word>{t`没有在线的设备，现在建不了目录。可以先选「先不定」，等设备连上再建。`}</Word>;
  // 设备一个目录都没放开时，要先在浏览里放开。
  const browsing = moving || dir.top.isError;
  return (
    <Stack className="gap-3">
      <Grid className="grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
        <PickDevice nodes={dir.nodes.data ?? []} value={node?.ID ?? ""} onChange={(id) => {
          touch();
          setMoving(false);
          dir.pick(id);
        }} />
        <TextField name={t`目录名`} value={dir.name} onChange={(name) => {
          touch();
          dir.type(name);
        }} />
      </Grid>
      {node?.Status !== "online" ? <Word>{t`这台设备不在线，换一台，或者先选「先不定」。`}</Word>
        : dir.old ? <Word>{t`这台设备上的 Alex 版本太旧，还不会建目录。先到设备页更新它，或者换一台。`}</Word>
        : (
          <Flex className="k-tail justify-between">
            <Text mono tone="soft" className="break-all" data-new-directory>{dir.path || (dir.top.isLoading ? t`正在看放在哪里合适…` : t`写上项目名称，目录就跟着它叫`)}</Text>
            {!browsing && <Button variant="ghost" onClick={() => setMoving(true)}>{t`换个位置`}</Button>}
          </Flex>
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
      {dir.ready && <CheckField name={t`同时初始化 Git`} note={t`写代码时选`} checked={dir.git} onChange={dir.setGit} />}
      {!dir.top.isError && dir.nodes.error && <Text block role="alert" size="xs" tone="bad">{dir.nodes.error.message}</Text>}
    </Stack>
  );
}
