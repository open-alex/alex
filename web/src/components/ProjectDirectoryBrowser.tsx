import { t } from "@lingui/core/macro";
import { useState, useEffect, useLayoutEffect, useRef } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { ArrowUp, Folder, House, RefreshCw, X } from "lucide-react";
import { api } from "@/api/client";
import { HubError } from "@/api/webAccess";
import { Button, IconButton } from "@/components/kit/button";
import { Checkbox, Find } from "@/components/kit/form";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Glyph, Row } from "@/components/kit/parts";

export function directoryKind(vcs?: string) {
  return vcs === "git"
    ? t`Git 仓库`
    : vcs === "svn"
      ? t`SVN 工作副本`
      : vcs === "none"
        ? t`普通目录`
        : t`未校验`;
}
type Props = {
  nodeID: string;
  name: string;
  initial: string;
  online: boolean;
  /** 选中当前目录的那个按钮怎么说。 */
  pick: string;
  onSelect: (path: string, vcs: string) => void;
  onClose: () => void;
};
export function ProjectDirectoryBrowser({
  nodeID,
  name,
  initial,
  online,
  pick,
  onSelect,
  onClose,
}: Props) {
  const [path, setPath] = useState(initial);
  const [hidden, setHidden] = useState(false);
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState("");
  const [offset, setOffset] = useState(0);
  const browser = useRef<HTMLElement>(null);
  useEffect(() => {
    if (search === filter) return;
    const timer = setTimeout(() => {
      setFilter(search);
      setOffset(0);
    }, 220);
    return () => clearTimeout(timer);
  }, [search, filter]);
  const list = useQuery({
    queryKey: ["projectDirs", nodeID, path, filter, hidden, offset],
    queryFn: ({ signal }) =>
      api.browseProject(nodeID, path, filter, hidden, offset, signal),
    retry: false,
    staleTime: 0,
    gcTime: 0,
    refetchOnWindowFocus: false,
    enabled: !!nodeID && online,
  });
  const data = list.data;
  /** 设备没放开这个目录，而本人可以放开。 */
  const notOpened = (e: unknown) => e instanceof HubError && e.status === 422;
  const [asking, setAsking] = useState(false);
  const opening = useMutation({
    mutationFn: () => api.openDirectories(nodeID, path, true),
    onSuccess: () => {
      setAsking(false);
      void list.refetch();
    },
  });
  // The dialog body scrolls independently of its fixed save bar.
  useLayoutEffect(() => {
    if (data) browser.current?.scrollIntoView({ block: "nearest" });
  }, [data]);
  function go(next: string) {
    setPath(next);
    setOffset(0);
    setSearch("");
    setFilter("");
  }
  const word = "px-2 py-1.5";
  return (
    <Stack as="section" ref={browser} aria-label={t`浏览设备目录`} className="kit gap-2 rounded-lg border p-2">
      <Flex className="gap-1 pl-2">
        <Text strong clip>{name}</Text><Grow />
        <Button variant="ghost" icon={<House />} onClick={() => go("")}>{t`起点`}</Button>
        <Button variant="ghost" icon={<ArrowUp />} disabled={!data?.parent} onClick={() => go(data!.parent!)}>{t`上一级`}</Button>
        <IconButton label={t`刷新子目录`} icon={<RefreshCw />} disabled={!online || list.isFetching} onClick={() => void list.refetch()} />
        <IconButton label={t`关闭目录浏览`} icon={<X />} onClick={onClose} />
      </Flex>
      {!online ? (
        <Text block role="alert" className={word}>{t`设备离线，请切换设备或等待重新连接。`}</Text>
      ) : list.isError ? (
        <>
          <Text block role="alert" tone="bad" className={word + " break-words"}>{list.error.message}</Text>
          {notOpened(list.error) && !asking && <Button className="self-start" onClick={() => setAsking(true)}>{t`放开全部目录`}</Button>}
        </>
      ) : (
        <>
          {data && (
            <Flex wrap className="gap-1 pl-2">
              {data.roots.map((root) => <Button key={root} size="xs" variant="ghost" className="h-auto max-w-full shrink whitespace-normal break-all" onClick={() => go(root)}>{root === "/" ? t`根目录 /` : root}</Button>)}
              <Text mono tone="soft" className="break-all" data-current-path>{data.path}</Text>
            </Flex>
          )}
          <Flex className="gap-3 pr-2">
            <Find grow hint={t`筛选子目录`} placeholder={t`筛选当前层的文件夹`} value={search} onChange={setSearch} />
            <Flex as="label" className="shrink-0 gap-1.5">
              <Checkbox checked={hidden} onChange={(on) => {
                setHidden(on);
                setOffset(0);
              }} />
              <Text size="xs" tone="soft">{t`显示隐藏目录`}</Text>
            </Flex>
          </Flex>
          <Stack key={path + ":" + offset} className="max-h-[min(24dvh,215px)] min-h-12 overflow-y-auto overscroll-contain">
            {list.isFetching || filter !== search
              ? <Text block role="status" size="xs" tone="faint" className={word}>{t`正在读取目录…`}</Text>
              : data?.entries.length
                ? <Stack role="list">{data.entries.map((d) => <Row key={d.path} lead={<Glyph><Folder /></Glyph>} title={d.name} onOpen={() => go(d.path)} />)}</Stack>
                : <Text block size="xs" tone="faint" className={word}>{filter ? t`没有匹配的子目录` : t`没有可见的子目录。`}</Text>}
          </Stack>
          {data && (data.total > 100 || offset > 0) && (
            <Flex className="justify-between">
              <Button variant="ghost" disabled={!offset} onClick={() => setOffset(offset - 100)}>{t`上一页`}</Button>
              <Text size="xs" tone="faint">{t`共 ${data.total} 个`}</Text>
              <Button variant="ghost" disabled={offset + 100 >= data.total} onClick={() => setOffset(offset + 100)}>{t`下一页`}</Button>
            </Flex>
          )}
          <Flex className="justify-between pl-2">
            <Text size="xs" tone="soft">{data && directoryKind(data.vcs)}</Text>
            <Button disabled={!data || list.isFetching} onClick={() => data && onSelect(data.path, data.vcs)}>{pick}</Button>
          </Flex>
          {data?.limited && <Text block size="xs" tone="soft" className={word}>{t`这个目录在设备给对话限定的范围之外。在这里做事，对话的权限要选「完全放开」。`}</Text>}
        </>
      )}
      {online && asking && (
        <Stack role="group" aria-label={t`确认放开全部目录`} className="gap-2 rounded-md bg-fill p-3">
          <Text block size="xs">{t`放开后，你可以在网页上浏览、选择 ${name} 上的任何目录，随时能在设备页收回。对话能改哪里的文件，仍由它自己的权限决定。`}</Text>
          <Flex className="justify-end">
            <Button disabled={opening.isPending} onClick={() => setAsking(false)}>{t`先不放开`}</Button>
            <Button variant="primary" loading={opening.isPending} onClick={() => opening.mutate()}>{t`确认放开`}</Button>
          </Flex>
        </Stack>
      )}
      {opening.isError && <Text block role="alert" size="xs" tone="bad" className="break-words">{opening.error.message}</Text>}
    </Stack>
  );
}
