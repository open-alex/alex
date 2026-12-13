import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import {
  api,
  type RunDTO,
  type ThreadDetailResponse,
  type ReviewQuery,
  type WorkspaceReview,
} from "../../api/client";

export type Source = { runId: string; checkpoint: string; branch?: string; revision?: string; base?: string };
export type DocumentRef = { name: string; id: string; size: number };
export type Page =
  | { kind: "changes" | "branches" | "tree" | "history"; source: Source; path?: string }
  | { kind: "file"; source: Source; path: string }
  | { kind: "attachment"; doc: DocumentRef }
  | { kind: "local"; file: File; version: string }
  | { kind: "home" };
export type Note = { path: string; line: string; text: string };
type Review = { notes: Note[]; seen: string[]; path?: string; layout?: "single" | "split" | "content" };
type State = {
  dispatch?: import("./DispatchControl").DispatchChoice;
  tabs: Page[];
  active: string;
  open: boolean;
  wide: boolean;
  width: number;
  reviews: Record<string, Review>;
  offsets: Record<string, number>;
  raw: Record<string, boolean>;
};
const initial: State = {
  tabs: [],
  active: "",
  open: false,
  wide: false,
  width: 55,
  reviews: {},
  offsets: {},
  raw: {},
};
const SessionContext = createContext<{
  get: (id: string) => State;
  change: (id: string, fn: (old: State) => State) => void;
} | null>(null);

// Private to a signed-in workspace. File objects never enter browser storage.
export function SessionProvider({ children }: { children: ReactNode }) {
  const [sessions, setSessions] = useState<Record<string, State>>({});
  return (
    <SessionContext.Provider
      value={{
        get: (id) => sessions[id] ?? initial,
        change: (id, fn) => setSessions((prev) => ({ ...prev, [id]: fn(prev[id] ?? initial) })),
      }}
    >
      {children}
    </SessionContext.Provider>
  );
}
export function tabKey(tab: Page) {
  if (tab.kind === "attachment") return "artifact:" + tab.doc.id;
  if (!("source" in tab)) return tab.kind;
  const s = tab.source;
  return JSON.stringify([tab.kind, s.runId, s.checkpoint, s.branch, s.base, s.revision, tab.path]);
}
export function runSource(run: RunDTO): Source {
  return { runId: run.id, checkpoint: run.last_checkpoint_ref || "" };
}
export function useWorkspace(
  detail: ThreadDetailResponse | null,
  showChat: () => void,
  quote: (text: string) => void,
  locked: boolean,
) {
  const store = useContext(SessionContext)!;
  const id = detail?.thread.id || "";
  const state = store.get(id);
  const [narrow, setNarrow] = useState(() => matchMedia("(max-width:940px)").matches);
  useEffect(() => {
    const query = matchMedia("(max-width:940px)");
    const update = () => setNarrow(query.matches);
    query.addEventListener("change", update);
    return () => query.removeEventListener("change", update);
  }, []);
  const patch = (delta: Partial<State>) => store.change(id, (s) => ({ ...s, ...delta }));
  const active = state.tabs.find((p) => tabKey(p) === state.active);
  const runs = (detail?.runs ?? [])
    .filter((x) => x.worktree_path && x.last_checkpoint_ref)
    .slice()
    .sort((a, b) => (b.created_at || "").localeCompare(a.created_at || ""));
  function open(tab: Page) {
    if (!id) return;
    showChat();
    const key = tabKey(tab);
    store.change(id, (s) => {
      const existing = s.tabs.findIndex((p) => tabKey(p) === key);
      const tabs = s.tabs.slice();
      if (existing < 0) tabs.push(tab);
      else if (tab.kind === "local") tabs[existing] = tab;
      return { ...s, open: true, active: key, tabs };
    });
  }
  function close(tab: Page) {
    const key = tabKey(tab);
    store.change(id, (s) => {
      const tabs = s.tabs.filter((p) => tabKey(p) !== key);
      return {
        ...s,
        tabs,
        active: key === s.active ? (tabs.length ? tabKey(tabs[tabs.length - 1]) : "") : s.active,
      };
    });
  }
  function review(key: string, delta: Partial<Review>) {
    store.change(id, (s) => ({
      ...s,
      reviews: { ...s.reviews, [key]: { ...(s.reviews[key] ?? { notes: [], seen: [] }), ...delta } },
    }));
  }
  function cite(text: string, fromPanel = true) {
    if (locked) return;
    quote(text);
    if (fromPanel) patch({ wide: false, open: !narrow });
  }
  const docs = (detail?.turns ?? []).flatMap((t) =>
    (t.attachments ?? []).map((a) => ({ name: a.name, id: a.artifact_id, size: a.size_bytes })),
  );
  const [artifacts, setArtifacts] = useState<{ id: string; docs: DocumentRef[]; error?: string }>();
  const matter = detail?.matter?.id;
  const space = detail?.thread.space_id || "";
  useEffect(() => {
    if (!matter) return;
    let live = true;
    api
      .listMatterArtifacts(matter)
      .then((rows) => {
        if (live)
          setArtifacts({
            id,
            docs: rows
              .filter((r) => r.space_id === space && r.matter_id === matter)
              .map((r) => ({ name: r.name, id: r.id, size: r.size_bytes })),
          });
      })
      .catch(() => {
        if (live) setArtifacts({ id, docs: [], error: "交付物暂时无法读取" });
      });
    return () => {
      live = false;
    };
  }, [matter, id, space, detail?.runs?.length, detail?.runs?.at(-1)?.state]);
  const available = new Map([...docs, ...(artifacts?.id === id ? artifacts.docs : [])].map((d) => [d.id, d]));
  return {
    narrow,
    state,
    patch,
    review,
    open,
    close,
    active,
    runs,
    docs: [...available.values()],
    error: artifacts?.id === id ? artifacts.error : "",
    space,
    id,
    locked,
    cite,
    reveal: () => {
      showChat();
      if (active) patch({ open: true });
      else open(runs.length ? { kind: "changes", source: runSource(runs[0]) } : { kind: "home" });
    },
    hide: () => patch({ open: false, wide: false }),
    read: (src: Source, view: ReviewQuery["view"], signal: AbortSignal, path?: string, before?: boolean) => {
      const run = runs.find((r) => r.id === src.runId);
      if (!run || (!src.branch && src.checkpoint !== run.last_checkpoint_ref))
        return Promise.reject(new Error("运行快照已更新，请从对应回复重新打开"));
      return api.reviewWorkspace(
        src.runId,
        {
          thread_id: id,
          space_id: space,
          view,
          branch: src.branch,
          base: src.base,
          revision: src.revision,
          path,
          before,
        },
        signal,
      );
    },
  };
}
export type Desk = ReturnType<typeof useWorkspace>;

// A key change invalidates visible data immediately, including while the next request is pending.
export function useRead<T>(key: string, load: (signal: AbortSignal) => Promise<T>) {
  const [result, set] = useState<{ key: string; data?: T; error?: string }>();
  const [retry, again] = useState(0);
  useEffect(() => {
    const owner = new AbortController();
    const { signal } = owner;
    set(undefined);
    load(signal)
      .then((data) => {
        if (!signal.aborted) set({ key, data });
      })
      .catch((e) => {
        if (!signal.aborted) set({ key, error: e instanceof Error ? e.message : "读取失败" });
      });
    return () => owner.abort();
  }, [key, retry]);
  return {
    data: result?.key === key ? result.data : undefined,
    error: result?.key === key ? result.error : undefined,
    retry: () => again((n) => n + 1),
  };
}
export function Pending({ error, retry }: { error?: string; retry: () => void }) {
  return (
    <div className="ws-empty" role="status">
      {error || "正在读取…"}
      {error && <button onClick={retry}>重新读取</button>}
    </div>
  );
}
export function totals(snapshot: WorkspaceReview) {
  return snapshot.entries.reduce(
    (acc, r) => ({ added: acc.added + r.added, removed: acc.removed + r.removed }),
    { added: 0, removed: 0 },
  );
}
export function Delta({ added, removed }: { added: number; removed: number }) {
  return (
    <span className="ws-delta">
      <span>+{added}</span> <span>−{removed}</span>
    </span>
  );
}
