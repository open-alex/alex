import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type NodeInfo, type Project } from "@/api/client";
import { Button, Spinner } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { CheckField, PickField, SwitchField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { useRefreshWork } from "@/components/MissionActions";
import { ProjectDirectoryBrowser } from "@/components/ProjectDirectoryBrowser";
import { locale } from "@/i18n";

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
        setNotice(t`已导入 ${result.added} 个项目。已关联的仓库已跳过。`);
      } else
        setNotice(
          input.action === "watch"
            ? t`已开启自动导入，只添加此后新发现的仓库。`
            : t`已停止自动导入，已有项目保留。`,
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
  const online = node?.Status === "online", error = action.error || status.error;
  return (
    <Dialog open hold onOpenChange={(to) => { if (!to) onClose(); }} title={t`从目录批量建项目`}
      note={t`往授权目录里找五层，找到的每个仓库建一个项目。不下载代码。`}
      foot={<>
        <Button variant="ghost" onClick={onClose}>{t`关闭`}</Button>
        {scan && possible.length > 0
          ? <Button variant="primary" disabled={!selected.length || busy} loading={busy} onClick={() => run("import")}>{t`导入所选 ${selected.length} 个仓库`}</Button>
          : <Button variant="primary" disabled={!online} loading={busy} onClick={() => run("scan")}>{t`开始扫描`}</Button>}
      </>}>
      <Stack className="gap-4">
        <PickField name={t`设备`} value={node?.ID} disabled={busy} onChange={(next) => { setID(next); clear(""); }}
          of={nodes.map((n) => ({ value: n.ID, label: n.Name, note: n.Status === "online" ? undefined : t`离线` }))} />
        <Flex className="items-end">
          <Stack className="flex-1"><TextField name={t`扫描目录`} placeholder={t`留空使用设备首个授权目录`} value={root} disabled={busy} onChange={clear} /></Stack>
          <Button size="md" disabled={busy || !online} onClick={() => setBrowse(!browse)}>{t`选择范围`}</Button>
        </Flex>
        {browse && node && <ProjectDirectoryBrowser nodeID={node.ID} name={node.Name} initial={root} online={online} pick={t`选择当前目录`} onSelect={(path) => clear(path)} onClose={() => setBrowse(false)} />}
        {busy && <Spinner label={t`正在核对设备目录…`} />}
        {error && <Text block role="alert" tone="bad">{error.message}</Text>}
        {notice && <Text block role="status">{notice}</Text>}
        {scan && <Stack className="gap-3">
          <Text block tone="soft">{t`发现 ${paths.length} 个仓库 · 可导入 ${possible.length} 个。跳过隐藏目录、依赖、符号链接和已有项目。`}</Text>
          {(scan.limited || scan.skipped > 0) && <Text block role="alert" tone="warn">{t`扫描未覆盖全部目录。请缩小范围，检查权限或独立工作树。`}</Text>}
          {possible.length > 0 && <CheckField name={t`全选可导入仓库`} checked={selected.length === possible.length} some={selected.length > 0} disabled={busy} onChange={(on) => setSelected(on ? possible : [])} />}
          {paths.map((path) => <CheckField key={path} name={<>{path.split("/").pop()}{linked(path) && <Text size="xs" tone="soft">{" "}{t`已关联`}</Text>}</>} note={<Text size="xs" tone="soft" className="wrap-anywhere">{path}</Text>}
            checked={selected.includes(path)} disabled={busy || linked(path)} onChange={(on) => setSelected(on ? [...selected, path] : selected.filter((p) => p !== path))} />)}
        </Stack>}
        {(scan || watch) && <SwitchField name={t`自动导入新仓库`} checked={!!watch} disabled={busy || (!watch && (!scan || scan.limited || !!scan.skipped))} onChange={(on) => run(on ? "watch" : "stop")}
          note={t`每小时检查一次。仅导入开启后新增的仓库，现有仓库请手动勾选。同名项目会加编号。`} />}
        {watch && <Text block size="xs" tone="soft" className="wrap-anywhere">{t`自动扫描范围 · ${watch.root}`}{" · "}{t`上次检查 ${new Date(watch.last).toLocaleString(locale)} · 新增 ${watch.added} 个`}{watch.problem && <Text size="xs" tone="warn"> · {watch.problem}</Text>}</Text>}
      </Stack>
    </Dialog>
  );
}
