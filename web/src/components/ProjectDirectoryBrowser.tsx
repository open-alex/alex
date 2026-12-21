import { useState, useEffect, useLayoutEffect, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ArrowUp,
  ChevronRight,
  Folder,
  House,
  RefreshCw,
  X,
} from "lucide-react";
import { api } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { field, small } from "@/components/MissionActions";

export function directoryKind(vcs?: string) {
  return vcs === "git"
    ? "Git 仓库"
    : vcs === "svn"
      ? "SVN 工作副本"
      : vcs === "none"
        ? "普通目录"
        : "未校验";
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
      aria-label="浏览节点目录"
      className="min-w-0 space-y-2 rounded-xl border border-[var(--border-strong)] bg-[var(--surface-l2)] p-2.5"
    >
      <div className="flex items-center justify-between gap-1">
        <b className="min-w-0 truncate text-[12px]">{name}</b>
        <div className="flex shrink-0 gap-0.5">
          <button type="button" className={tool} onClick={() => go("")}>
            <House size={14} />
            起点
          </button>
          <button
            type="button"
            className={tool}
            disabled={!data?.parent}
            onClick={() => go(data!.parent!)}
          >
            <ArrowUp size={14} />
            上一级
          </button>
          <button
            type="button"
            aria-label="刷新子目录"
            className={tool}
            disabled={!online || list.isFetching}
            onClick={() => void list.refetch()}
          >
            <RefreshCw size={14} />
          </button>
          <button
            type="button"
            aria-label="关闭目录浏览"
            className={tool}
            onClick={onClose}
          >
            <X size={15} />
          </button>
        </div>
      </div>
      {!online ? (
        <p role="alert">节点离线，请切换节点或等待重新连接。</p>
      ) : list.isError ? (
        <p role="alert" className="break-words text-[var(--danger-fg)]">
          {list.error.message}
        </p>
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
                  {root === "/" ? "根目录 /" : root}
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
              aria-label="筛选子目录"
              className={field + " flex-1"}
              placeholder="筛选当前层的文件夹"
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
              />
              显示隐藏目录
            </label>
          </div>
          <div
            key={path + ":" + offset}
            className="max-h-[min(24dvh,215px)] min-h-12 overflow-y-auto overscroll-contain rounded-lg bg-[var(--surface)] p-1"
          >
            {list.isFetching || filter !== search ? (
              <p role="status" className={small + " p-2"}>
                正在读取目录…
              </p>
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
                  ? "没有匹配的子目录"
                  : "没有可见子目录，可选择当前目录。"}
              </p>
            )}
          </div>
          {data && (data.total > 100 || offset > 0) && (
            <div className="flex justify-between">
              <button
                className={tool}
                disabled={!offset}
                onClick={() => setOffset(offset - 100)}
              >
                上一页
              </button>
              <span className={small}>共 {data.total} 个</span>
              <button
                className={tool}
                disabled={offset + 100 >= data.total}
                onClick={() => setOffset(offset + 100)}
              >
                下一页
              </button>
            </div>
          )}
          <div className="flex items-center justify-between gap-2">
            <span className={small}>{data && directoryKind(data.vcs)}</span>
            <Button
              size="sm"
              disabled={!data || list.isFetching}
              onClick={() => data && onSelect(data.path, data.vcs)}
            >
              选择当前目录
            </Button>
          </div>
        </>
      )}
    </section>
  );
}
