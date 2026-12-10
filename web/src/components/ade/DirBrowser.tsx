import { Fragment, useEffect, useRef, useState } from "react";
import { ChevronRight, CornerLeftUp, Loader2 } from "lucide-react";
import { ApiError, api, type ListNodeDirResponse } from "../../api/client";
import {
  buildDirCrumbs,
  dirBrowseEmptyNote,
  filterDirEntries,
  lookupNodeDir,
} from "../../lib/dirBrowse";
import { RepoKindIcon } from "./RepoKindIcon";

interface DirBrowserProps {
  nodeId: string;
  /** Controlled path bound to the input box directly above this browser. */
  path: string;
  includeHidden?: boolean;
  onPick: (nextPath: string) => void;
  onUnsupported?: (reason: string) => void;
  onHomeResolved?: (homeDir: string) => void;
}

/**
 * Inline directory browser bound to a remote execution Node's `GET /api/v1/nodes/{id}/fs`.
 * - 0ms delay on direct clicks (breadcrumb, parent, row) so the list under the pointer never feels stale
 * - 150ms debounce while typing manually, automatically stepping up to parent for prefix filtering
 * - Fails gracefully when connected to an older Node lacking `fs_browse`
 */
export function DirBrowser({
  nodeId,
  path,
  includeHidden = false,
  onPick,
  onUnsupported,
  onHomeResolved,
}: DirBrowserProps) {
  const [at, setAt] = useState<ListNodeDirResponse | null>(null);
  const [typed, setTyped] = useState("");
  const [err, setErr] = useState<string | null>(null);
  const [unsupportedMsg, setUnsupportedMsg] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);

  const clickedRef = useRef(false);
  const loadedOnceRef = useRef(false);
  const onUnsupportedRef = useRef(onUnsupported);
  const onHomeRef = useRef(onHomeResolved);
  onUnsupportedRef.current = onUnsupported;
  onHomeRef.current = onHomeResolved;

  useEffect(() => {
    setAt(null);
    setTyped("");
    setErr(null);
    setUnsupportedMsg(null);
    loadedOnceRef.current = false;
  }, [nodeId]);

  useEffect(() => {
    if (!nodeId) return;
    const ctrl = new AbortController();
    const delay = loadedOnceRef.current && !clickedRef.current ? 150 : 0;
    clickedRef.current = false;

    const timer = window.setTimeout(async () => {
      setLoading(true);
      try {
        const res = await lookupNodeDir(
          (p) => api.listNodeDir(nodeId, p, { includeHidden, signal: ctrl.signal }),
          path,
        );
        if (ctrl.signal.aborted) return;
        loadedOnceRef.current = true;
        setAt(res.at);
        setTyped(res.typed);
        setErr(null);
        setUnsupportedMsg(null);
        if (res.at.home_dir) onHomeRef.current?.(res.at.home_dir);
      } catch (e) {
        if (ctrl.signal.aborted) return;
        if (e instanceof ApiError && (e.status === 501 || e.code === "node_capability_unsupported")) {
          const msg = "该节点运行旧版程序，暂不支持远程目录浏览；请直接手动输入绝对路径。";
          setUnsupportedMsg(msg);
          setAt(null);
          setErr(null);
          onUnsupportedRef.current?.(msg);
        } else if (e instanceof ApiError && e.status === 503) {
          setErr("该节点当前离线，无法浏览目录。");
          setAt(null);
        } else {
          setErr(e instanceof Error ? e.message : "读取目录失败");
        }
      } finally {
        if (!ctrl.signal.aborted) setLoading(false);
      }
    }, delay);

    return () => {
      window.clearTimeout(timer);
      ctrl.abort();
    };
  }, [nodeId, path, includeHidden]);

  const navigate = (targetPath: string) => {
    clickedRef.current = true;
    onPick(targetPath);
  };

  if (unsupportedMsg) {
    return (
      <div className="rounded-[10px] bg-[var(--orange-tint)] px-3 py-2.5 text-[12px] leading-relaxed text-ink">
        {unsupportedMsg}
      </div>
    );
  }

  if (err && !at) {
    return (
      <div className="rounded-[10px] bg-inset px-3 py-3 text-[12px] text-ink-3">
        {err}
      </div>
    );
  }

  if (!at) {
    return (
      <div className="flex h-28 items-center justify-center rounded-[10px] border border-line bg-canvas text-ink-3">
        <Loader2 className="size-4 animate-spin" />
      </div>
    );
  }

  const crumbs = buildDirCrumbs(at.path || "/", at.home_dir);
  const shown = at.ok ? filterDirEntries(at, typed) : [];
  const emptyNote = dirBrowseEmptyNote(at, typed, shown.length);
  const canGoUp = Boolean(at.parent && at.parent !== at.path);

  return (
    <div className="overflow-hidden rounded-[10px] border border-line bg-canvas">
      <div className="flex items-center gap-1 border-b border-line bg-inset py-1 pr-2.5 pl-1">
        <button
          type="button"
          disabled={!canGoUp}
          onClick={() => at.parent && navigate(at.parent)}
          title="返回上级目录"
          aria-label="返回上级目录"
          className="inline-flex size-6 shrink-0 items-center justify-center rounded-[6px] text-ink-2 transition-colors hover:bg-hover hover:text-ink disabled:cursor-not-allowed disabled:opacity-35"
        >
          <CornerLeftUp className="size-3.5" />
        </button>
        <div className="flex min-w-0 flex-1 items-center overflow-x-auto whitespace-nowrap font-mono text-[11.5px] text-ink-2">
          {crumbs.map((c, idx) => {
            const isLast = idx === crumbs.length - 1 && !typed;
            return (
              <Fragment key={c.path}>
                {idx > (crumbs[0]?.name === "/" ? 1 : 0) && (
                  <span className="px-0.5 text-ink-3">/</span>
                )}
                <button
                  type="button"
                  onClick={() => navigate(c.path)}
                  className={`rounded-[5px] px-1 py-0.5 transition-colors hover:bg-hover hover:text-ink ${
                    isLast ? "font-medium text-ink" : ""
                  }`}
                >
                  {c.name}
                </button>
              </Fragment>
            );
          })}
        </div>
        {loading ? (
          <Loader2 className="size-3 shrink-0 animate-spin text-ink-3" />
        ) : at.ok && path.trim() !== "" && !typed ? (
          <span className="shrink-0 rounded-[5px] bg-surface px-1.5 py-0.5 text-[11px] font-medium text-ink-2 shadow-hairline">
            {at.is_git ? "git" : "目录"}
          </span>
        ) : null}
      </div>

      <div className="h-44 overflow-y-auto p-1">
        {emptyNote ? (
          <div className="flex h-full items-center justify-center px-4 text-center text-[12px] text-ink-3">
            {emptyNote}
          </div>
        ) : (
          <div className="flex flex-col gap-px">
            {shown.map((entry) => {
              const isSelected = path.trim().replace(/\/+$/, "") === entry.path;
              return (
                <button
                  key={entry.path}
                  type="button"
                  onClick={() => navigate(entry.path)}
                  className={`flex w-full items-center gap-2 rounded-[6px] px-2 py-1.5 text-left text-[12.5px] transition-colors ${
                    isSelected
                      ? "bg-inset font-medium text-ink"
                      : "text-ink hover:bg-hover"
                  }`}
                >
                  <RepoKindIcon
                    vcsType={entry.is_git ? "git" : "directory"}
                    size={15}
                    className="text-ink-2"
                  />
                  <span className="min-w-0 flex-1 truncate">{entry.name}</span>
                  {entry.is_git && (
                    <span className="shrink-0 text-[11px] text-ink-3">git</span>
                  )}
                  <ChevronRight className="size-3.5 shrink-0 text-ink-3" />
                </button>
              );
            })}
            {at.more && (
              <div className="px-2 py-1.5 text-[11px] text-ink-3">
                仅显示前 {shown.length} 个子目录，可继续输入路径前缀筛选。
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
