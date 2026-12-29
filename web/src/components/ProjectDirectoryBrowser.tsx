import { t } from "@lingui/core/macro";
import { useState, useEffect, useLayoutEffect, useRef } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  ArrowUp,
  ChevronRight,
  Folder,
  House,
  RefreshCw,
  X,
} from "lucide-react";
import { api } from "@/api/client";
import { HubError } from "@/api/webAccess";
import { Button } from "@/components/affect/button-clean";
import { field, small } from "@/components/MissionActions";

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
  onSelect: (path: string, vcs: string) => void;
  onClose: () => void;
};
export function ProjectDirectoryBrowser({
  nodeID,
  name,
  initial,
  online,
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
  const everything = !!data?.roots.includes("/");
  const opening = useMutation({
    mutationFn: (open: boolean) =>
      api.openDirectories(nodeID, open ? path : "", open).catch((e) => {
        // 收回以后一个目录都不剩，也是收回了。
        if (open || !notOpened(e)) throw e;
      }),
    onSuccess: (_, open) => {
      setAsking(false);
      if (!open) go("");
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
  const tool =
    "inline-flex items-center gap-1 rounded-md px-1.5 py-1 text-[12px] text-[var(--ink-2)] hover:bg-[var(--fill-strong)] disabled:opacity-40";
  return (
    <section
      ref={browser}
      aria-label={t`浏览设备目录`}
      className="min-w-0 space-y-2 rounded-xl border border-[var(--border-strong)] bg-[var(--surface-l2)] p-2.5"
    >
      <div className="flex items-center justify-between gap-1">
        <b className="min-w-0 truncate text-[12px]">{name}</b>
        <div className="flex shrink-0 gap-0.5">
          <button type="button" className={tool} onClick={() => go("")}>
            <House size={14} />{t`起点`}</button>
          <button
            type="button"
            className={tool}
            disabled={!data?.parent}
            onClick={() => go(data!.parent!)}
          >
            <ArrowUp size={14} />{t`上一级`}</button>
          <button
            type="button"
            aria-label={t`刷新子目录`}
            className={tool}
            disabled={!online || list.isFetching}
            onClick={() => void list.refetch()}
          >
            <RefreshCw size={14} />
          </button>
          <button
            type="button"
            aria-label={t`关闭目录浏览`}
            className={tool}
            onClick={onClose}
          >
            <X size={15} />
          </button>
        </div>
      </div>
      {!online ? (
        <p role="alert">{t`设备离线，请切换设备或等待重新连接。`}</p>
      ) : list.isError ? (
        <>
          <p role="alert" className="break-words text-[var(--danger-fg)]">
            {list.error.message}
          </p>
          {notOpened(list.error) && !asking && (
            <Button size="sm" variant="secondary" onClick={() => setAsking(true)}>{t`放开全部目录`}</Button>
          )}
        </>
      ) : (
        <>
          {data && (
            <div className="flex flex-wrap items-center gap-1 text-[12px]">
              {data.roots.map((root) => (
                <button
                  key={root}
                  type="button"
                  onClick={() => go(root)}
                  className={tool + " bg-[var(--fill)] break-all"}
                >
                  {root === "/" ? t`根目录 /` : root}
                </button>
              ))}
              <code className="min-w-0 break-all" data-current-path>
                {data.path}
              </code>
            </div>
          )}
          <div className="flex items-center gap-2">
            <input
              type="search"
              aria-label={t`筛选子目录`}
              className={field + " flex-1"}
              placeholder={t`筛选当前层的文件夹`}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
            <label className={small + " flex shrink-0 items-center gap-1"}>
              <input
                type="checkbox"
                checked={hidden}
                onChange={(e) => {
                  setHidden(e.target.checked);
                  setOffset(0);
                }}
              />{t`显示隐藏目录`}</label>
          </div>
          <div
            key={path + ":" + offset}
            className="max-h-[min(24dvh,215px)] min-h-12 overflow-y-auto overscroll-contain rounded-lg bg-[var(--surface)] p-1"
          >
            {list.isFetching || filter !== search ? (
              <p role="status" className={small + " p-2"}>{t`正在读取目录…`}</p>
            ) : data?.entries.length ? (
              data.entries.map((d) => (
                <button
                  key={d.path}
                  type="button"
                  className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left hover:bg-[var(--fill)]"
                  title={d.path}
                  onClick={() => go(d.path)}
                >
                  <Folder
                    size={15}
                    className="shrink-0 text-[var(--working-fg)]"
                  />
                  <span className="min-w-0 flex-1 truncate">{d.name}</span>
                  <ChevronRight
                    size={14}
                    className="shrink-0 text-[var(--ink-3)]"
                  />
                </button>
              ))
            ) : (
              <p className={small + " p-2"}>
                {filter
                  ? t`没有匹配的子目录`
                  : t`没有可见子目录，可选择当前目录。`}
              </p>
            )}
          </div>
          {data && (data.total > 100 || offset > 0) && (
            <div className="flex justify-between">
              <button
                className={tool}
                disabled={!offset}
                onClick={() => setOffset(offset - 100)}
              >{t`上一页`}</button>
              <span className={small}>{t`共 ${data.total} 个`}</span>
              <button
                className={tool}
                disabled={offset + 100 >= data.total}
                onClick={() => setOffset(offset + 100)}
              >{t`下一页`}</button>
            </div>
          )}
          <div className="flex items-center justify-between gap-2">
            <span className={small}>{data && directoryKind(data.vcs)}</span>
            <Button
              size="sm"
              disabled={!data || list.isFetching}
              onClick={() => data && onSelect(data.path, data.vcs)}
            >{t`选择当前目录`}</Button>
          </div>
          {data?.may_open && !asking && (
            <div className="flex items-center justify-between gap-2">
              <span className={small}>
                {everything ? t`这台设备已放开全部目录` : t`只能选这台设备放开的目录`}
              </span>
              <button
                type="button"
                className={tool}
                disabled={opening.isPending}
                onClick={() => (everything ? opening.mutate(false) : setAsking(true))}
              >
                {everything ? t`收回` : t`放开全部目录`}
              </button>
            </div>
          )}
          {everything && data?.limited && (
            <p className={small}>{t`这台设备限定了对话能用的目录。在限定以外的目录里做事，对话的权限要选「完全放开」。`}</p>
          )}
        </>
      )}
      {online && asking && (
        <div role="group" aria-label={t`确认放开全部目录`} className="space-y-2 rounded-lg bg-[var(--surface)] p-2">
          <p className="text-[12px]">{t`放开后，你可以在网页上浏览、选择 ${name} 上的任何目录，随时能收回。对话能改哪里的文件，仍由它自己的权限决定。`}</p>
          <div className="flex justify-end gap-2">
            <Button size="sm" variant="secondary" disabled={opening.isPending} onClick={() => setAsking(false)}>{t`先不放开`}</Button>
            <Button size="sm" disabled={opening.isPending} onClick={() => opening.mutate(true)}>{t`确认放开`}</Button>
          </div>
        </div>
      )}
      {opening.isError && (
        <p role="alert" className="break-words text-[var(--danger-fg)]">{opening.error.message}</p>
      )}
    </section>
  );
}
