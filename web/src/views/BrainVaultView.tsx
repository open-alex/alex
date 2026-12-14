import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  BookOpen,
  ChevronDown,
  ChevronRight,
  Code2,
  Eye,
  Folder,
  KeyRound,
  Link2,
  PanelLeft,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Trash2,
  UserRound,
} from "lucide-react";
import {
  api,
  type BrainDocDTO,
  type SAG2SearchResultDTO,
  type SAG2StatusDTO,
  type SecretMetadataDTO,
  type SpaceDTO,
} from "../api/client";
import { formatRelativeTime } from "../lib/format";
import { resolveDefaultSpaceId } from "../lib/spaces";
import { MarkdownText } from "../components/ade/MarkdownText";
import { SlidingTabs } from "../components/ade/SlidingTabs";
import { Button } from "../components/beautifui/Button";
import { ValuePill } from "../components/beautifui/ValuePill";

interface BrainVaultViewProps {
  spaces?: SpaceDTO[];
  defaultSpaceId?: string;
  initialDocPath?: string | null;
  showSidebarToggle?: boolean;
  onExpandSidebar?: () => void;
  onOpenProfile?: () => void;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

function isProtectedBrainDoc(docPath: string): boolean {
  const clean = docPath.replace(/^\/+/, "");
  return clean === "me/profile.md" || clean === "me/suggestions.json" || clean.startsWith("masks/");
}

type SectionTab = "brain" | "vault";
type ReaderMode = "preview" | "source" | "graph";

interface ParsedRelation {
  type: string;
  target: string;
  evidence?: string;
}

function docFolderGroup(doc: BrainDocDTO): string {
  const parts = doc.path.split("/").filter(Boolean);
  // spaces/<space>/repos/<slug>/<file>.md -> repos/<slug>
  if (parts.length >= 5 && parts[0] === "spaces" && parts[2] === "repos") {
    return `repos/${parts[3]}`;
  }
  if (parts.length >= 4 && parts[0] === "spaces") {
    return parts[2];
  }
  return doc.category || "knowledge";
}

function docLeafName(doc: BrainDocDTO): string {
  const leaf = doc.path.split("/").pop() || doc.slug || doc.title;
  return leaf;
}

function parseDocMetadata(body: string): {
  markdown: string;
  entityId: string;
  relations: ParsedRelation[];
  wikilinks: string[];
} {
  const raw = body || "";
  let markdown = raw;
  let entityId = "";
  const relations: ParsedRelation[] = [];

  if (raw.startsWith("---\n") || raw.startsWith("---\r\n")) {
    const endIdx = raw.indexOf("\n---", 3);
    if (endIdx > 0) {
      const fm = raw.slice(4, endIdx);
      const after = raw.slice(endIdx + 4).replace(/^\r?\n+/, "");
      markdown = after;
      const lines = fm.split(/\r?\n/);
      let inRelations = false;
      let curRel: ParsedRelation | null = null;
      for (const line of lines) {
        const trimmed = line.trim();
        if (!trimmed) continue;
        if (!line.startsWith(" ") && !line.startsWith("\t")) {
          if (curRel && curRel.target) {
            relations.push(curRel);
            curRel = null;
          }
          inRelations = false;
          if (trimmed.startsWith("entity_id:")) {
            entityId = trimmed.slice("entity_id:".length).trim().replace(/^["']|["']$/g, "");
          } else if (trimmed === "relations:") {
            inRelations = true;
          }
          continue;
        }
        if (inRelations) {
          if (trimmed.startsWith("- ")) {
            if (curRel && curRel.target) relations.push(curRel);
            curRel = { type: "references", target: "" };
            const rest = trimmed.slice(2).trim();
            if (rest.startsWith("type:")) {
              curRel.type = rest.slice("type:".length).trim().replace(/^["']|["']$/g, "");
            } else if (rest.startsWith("target:")) {
              curRel.target = rest.slice("target:".length).trim().replace(/^["']|["']$/g, "");
            }
          } else if (curRel) {
            if (trimmed.startsWith("type:")) {
              curRel.type = trimmed.slice("type:".length).trim().replace(/^["']|["']$/g, "");
            } else if (trimmed.startsWith("target:")) {
              curRel.target = trimmed.slice("target:".length).trim().replace(/^["']|["']$/g, "");
            } else if (trimmed.startsWith("evidence:")) {
              curRel.evidence = trimmed.slice("evidence:".length).trim().replace(/^["']|["']$/g, "");
            }
          }
        }
      }
      if (curRel && curRel.target) {
        relations.push(curRel);
      }
    }
  }

  const wikiSet = new Set<string>();
  const re = /\[\[([^\[\]\n]+)\]\]/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(markdown)) !== null) {
    const val = m[1].trim();
    if (val) wikiSet.add(val);
  }
  return {
    markdown,
    entityId,
    relations,
    wikilinks: Array.from(wikiSet),
  };
}

function resolveTargetDocPath(
  target: string,
  evidence: string | undefined,
  docs: BrainDocDTO[],
  currentSpace: string,
): string | null {
  if (evidence && docs.some((d) => d.path === evidence)) return evidence;
  const clean = target.trim();
  if (!clean) return null;
  if (docs.some((d) => d.path === clean)) return clean;

  // Match repo:<slug>/<doc> or repo:<slug>
  if (clean.startsWith("repo:")) {
    const rest = clean.slice("repo:".length);
    const [slug, sub] = rest.split("/");
    const wanted = sub
      ? `spaces/${currentSpace}/repos/${slug}/${sub}.md`
      : `spaces/${currentSpace}/repos/${slug}/index.md`;
    const exact = docs.find((d) => d.path === wanted) ?? docs.find((d) => d.path.endsWith(`/repos/${slug}/${sub || "index"}.md`));
    if (exact) return exact.path;
  }
  // Match project:<slug>
  if (clean.startsWith("project:")) {
    const slug = clean.slice("project:".length);
    const exact = docs.find((d) => d.path.endsWith(`/projects/${slug}.md`));
    if (exact) return exact.path;
  }
  const bySlug = docs.find((d) => d.slug === clean || d.title === clean);
  return bySlug ? bySlug.path : null;
}

export default function BrainVaultView({
  spaces = [],
  defaultSpaceId = "",
  initialDocPath = null,
  showSidebarToggle = false,
  onExpandSidebar,
  onOpenProfile,
  onNotify,
}: BrainVaultViewProps) {
  const fallbackSpace = defaultSpaceId || resolveDefaultSpaceId(spaces);
  const [tab, setTab] = useState<SectionTab>("brain");
  const [readerMode, setReaderMode] = useState<ReaderMode>("preview");
  const [collapsedFolders, setCollapsedFolders] = useState<Record<string, boolean>>({});

  // Brain & SAG2 state
  const [docs, setDocs] = useState<BrainDocDTO[]>([]);
  const [searchInput, setSearchInput] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");
  const [sag2Status, setSag2Status] = useState<SAG2StatusDTO | null>(null);
  const [sag2Result, setSag2Result] = useState<SAG2SearchResultDTO | null>(null);
  const [rebuildingSAG2, setRebuildingSAG2] = useState(false);
  const [selectedDoc, setSelectedDoc] = useState<BrainDocDTO | null>(null);
  const [docEditorOpen, setDocEditorOpen] = useState(false);
  const [docEditPath, setDocEditPath] = useState<string>("");
  const [docTitle, setDocTitle] = useState("");
  const [docSpace, setDocSpace] = useState(fallbackSpace);
  const [docCategory, setDocCategory] = useState("knowledge");
  const [docSlug, setDocSlug] = useState("");
  const [docVisibility, setDocVisibility] = useState("space");
  const [docBody, setDocBody] = useState("");
  const [savingDoc, setSavingDoc] = useState(false);
  const [pendingForgetDoc, setPendingForgetDoc] = useState<BrainDocDTO | null>(null);
  const [forgettingDoc, setForgettingDoc] = useState(false);
  const [pendingDeleteSecret, setPendingDeleteSecret] = useState<{ space: string; name: string } | null>(null);
  const [deletingSecret, setDeletingSecret] = useState(false);

  // Vault state
  const [secrets, setSecrets] = useState<SecretMetadataDTO[]>([]);
  const secSpace = fallbackSpace;
  const [secName, setSecName] = useState("");
  const [secDesc, setSecDesc] = useState("");
  const [secValue, setSecValue] = useState("");
  const [savingSec, setSavingSec] = useState(false);

  // Debounce Brain search by 300ms
  useEffect(() => {
    const id = window.setTimeout(() => setDebouncedQuery(searchInput.trim()), 300);
    return () => window.clearTimeout(id);
  }, [searchInput]);

  const loadSAG2Status = useCallback(async () => {
    try {
      setSag2Status(await api.getSAG2Status());
    } catch {
      setSag2Status(null);
    }
  }, []);

  const brainRequest = useRef(0);
  const readRequest = useRef(0);
  const loadBrain = useCallback(async () => {
    const request = ++brainRequest.current;
    if (!fallbackSpace) return;
    try {
      if (debouncedQuery) {
        const sr = await api.searchBrainSAG2(debouncedQuery, fallbackSpace);
        if (request !== brainRequest.current) return;
        setSag2Result(sr);
        const unique = new Map<string, BrainDocDTO>();
        for (const h of sr.hits) {
          if (!unique.has(h.path)) {
            unique.set(h.path, {
              path: h.path,
              space_id: h.space_id,
              category: h.category,
              slug: h.path.split("/").pop()?.replace(/\.md$/, "") || h.path,
              title: h.title,
              visibility: h.visibility,
              updated_at: h.updated_at,
            });
          }
        }
        setDocs(Array.from(unique.values()));
      } else {
        setSag2Result(null);
        const list = await api.listBrainDocs("", fallbackSpace);
        if (request !== brainRequest.current) return;
        setDocs(list);
      }
    } catch (err) {
      if (request !== brainRequest.current) return;
      setDocs([]);
      setSag2Result(null);
      onNotify("error", err instanceof Error ? err.message : "无法读取知识库");
    }
  }, [debouncedQuery, fallbackSpace, onNotify]);

  const handleRebuildSAG2 = async () => {
    setRebuildingSAG2(true);
    try {
      const st = await api.rebuildSAG2();
      setSag2Status(st);
      onNotify("success", `SAG2 衍生索引已重建（${st.indexed_docs} 篇文档 · ${st.indexed_chunks} 个分块）`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "重建 SAG2 索引失败");
    } finally {
      setRebuildingSAG2(false);
    }
  };

  const secretRequest = useRef(0);
  const loadSecrets = useCallback(async () => {
    const request = ++secretRequest.current;
    setSecrets([]);
    if (!secSpace) return;
    try {
      const records = await api.listVaultSecrets(secSpace);
      if (request === secretRequest.current) setSecrets(records);
    } catch (err) {
      if (request === secretRequest.current) onNotify("error", err instanceof Error ? err.message : "无法读取密钥列表");
    }
  }, [onNotify, secSpace]);

  useEffect(() => {
    if (tab !== "brain") return;
    void loadBrain();
  }, [loadBrain, tab]);

  useEffect(() => { if (tab === "brain") void loadSAG2Status(); }, [loadSAG2Status, tab]);

  useEffect(() => {
    if (tab === "vault") void loadSecrets();
  }, [tab, loadSecrets]);

  const openDoc = useCallback(
    async (path: string) => {
      const request = ++readRequest.current;
      try {
        const full = await api.readBrainDoc(path);
        if (request !== readRequest.current) return;
        if (full.space_id !== fallbackSpace && full.space_id !== "shared" && !(!full.space_id && full.path.startsWith("shared/"))) {
          onNotify("info", "文档属于其他空间，请先切换空间。");
          return;
        }
        setSelectedDoc(full);
        setDocEditorOpen(false);
      } catch (err) {
        if (request === readRequest.current) onNotify("error", err instanceof Error ? err.message : "读取文档失败");
      }
    },
    [onNotify, fallbackSpace],
  );

  useEffect(() => {
    if (initialDocPath) {
      setTab("brain");
      void openDoc(initialDocPath);
    }
  }, [initialDocPath, openDoc]);

  const groupedDocs = useMemo(() => {
    const groups = new Map<string, BrainDocDTO[]>();
    for (const d of docs) {
      const key = docFolderGroup(d);
      const arr = groups.get(key) ?? [];
      arr.push(d);
      groups.set(key, arr);
    }
    return Array.from(groups.entries()).sort((a, b) => {
      const rank = (k: string) =>
        k.startsWith("repos/") ? 0 : k === "projects" ? 1 : k === "knowledge" ? 2 : k === "archive" ? 9 : 4;
      const ra = rank(a[0]);
      const rb = rank(b[0]);
      if (ra !== rb) return ra - rb;
      return a[0].localeCompare(b[0]);
    });
  }, [docs]);

  const parsedSelected = useMemo(
    () => (selectedDoc ? parseDocMetadata(selectedDoc.body || "") : null),
    [selectedDoc],
  );

  const startNewDoc = () => {
    readRequest.current++;
    setSelectedDoc(null);
    setDocEditPath("");
    setDocTitle("");
    setDocSpace(fallbackSpace);
    setDocCategory("knowledge");
    setDocSlug("");
    setDocVisibility("space");
    setDocBody("");
    setDocEditorOpen(true);
  };

  const startEditDoc = (doc: BrainDocDTO) => {
    readRequest.current++;
    setDocEditPath(doc.path || "");
    setDocTitle(doc.title);
    setDocSpace(doc.space_id || (doc.path.startsWith("shared/") ? "shared" : fallbackSpace));
    setDocCategory(doc.category || "knowledge");
    setDocSlug(doc.slug || "");
    setDocVisibility(doc.visibility || "space");
    setDocBody(doc.body || "");
    setDocEditorOpen(true);
  };

  const handleSaveDoc = async () => {
    if (!docTitle.trim() || !docBody.trim() || savingDoc) return;
    setSavingDoc(true);
    try {
      const saved = await api.writeBrainDoc({
        path: docEditPath.trim() || undefined,
        title: docTitle.trim(),
        space_id: docSpace.trim() || fallbackSpace || undefined,
        category: docCategory,
        slug: docSlug.trim() || undefined,
        visibility: docVisibility,
        body: docBody,
      });
      setSelectedDoc(saved);
      setDocEditorOpen(false);
      onNotify("success", `已保存并提交至 Git：${saved.path}`);
      await loadBrain();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "文档保存失败");
    } finally {
      setSavingDoc(false);
    }
  };

  const handlePutSecret = async () => {
    if (!secName.trim() || !secValue || savingSec) return;
    setSavingSec(true);
    try {
      await api.putVaultSecret({
        space_id: secSpace.trim() || fallbackSpace,
        name: secName.trim(),
        description: secDesc.trim() || undefined,
        value: secValue,
      });
      setSecName("");
      setSecDesc("");
      setSecValue("");
      onNotify("success", "已加密保存到当前空间");
      await loadSecrets();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "密钥保存失败");
    } finally {
      setSavingSec(false);
    }
  };

  const handleConfirmForgetDoc = async () => {
    if (!pendingForgetDoc || forgettingDoc) return;
    setForgettingDoc(true);
    try {
      await api.deleteBrainDoc(pendingForgetDoc.path);
      onNotify("info", `已忘记文档：${pendingForgetDoc.title}`);
      if (selectedDoc?.path === pendingForgetDoc.path) {
        setSelectedDoc(null);
      }
      setPendingForgetDoc(null);
      await loadBrain();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "删除文档失败");
    } finally {
      setForgettingDoc(false);
    }
  };

  const handleConfirmDeleteSecret = async () => {
    if (!pendingDeleteSecret || deletingSecret) return;
    setDeletingSecret(true);
    try {
      await api.deleteVaultSecret(pendingDeleteSecret.space, pendingDeleteSecret.name);
      onNotify("info", `已删除密钥 ${pendingDeleteSecret.space}/${pendingDeleteSecret.name}`);
      setPendingDeleteSecret(null);
      await loadSecrets();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "删除密钥失败");
    } finally {
      setDeletingSecret(false);
    }
  };

  return (
    <div className="flex h-full flex-col bg-surface dark:bg-canvas">
      <header className="flex h-[52px] shrink-0 items-center justify-between gap-3 border-b border-line px-4 sm:px-5">
        <div className="flex min-w-0 items-center gap-2.5">
          {showSidebarToggle && onExpandSidebar && (
            <button
              type="button"
              title="展开侧栏 (⌘B)"
              aria-label="展开侧栏"
              onClick={onExpandSidebar}
              className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
            >
              <PanelLeft className="size-4" />
            </button>
          )}
          <h1 className="truncate text-[14px] font-semibold text-ink">知识库与密钥</h1>
        </div>

        <div className="flex items-center gap-2">
          {onOpenProfile && (
            <Button variant="secondary" size="xs" onClick={onOpenProfile} title="查看或编辑关于我的基础档案">
              <UserRound className="size-3.5" />
              <span>关于我</span>
            </Button>
          )}
          <SlidingTabs
            ariaLabel="知识库与密钥"
            variant="pill"
            value={tab}
            onChange={setTab}
            items={[
              { id: "brain", label: "知识库", icon: <BookOpen className="size-3.5" /> },
              { id: "vault", label: "加密密钥", icon: <KeyRound className="size-3.5" /> },
            ]}
          />
        </div>
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5">
        <div className="ade-view-enter mx-auto w-full max-w-5xl space-y-5">
          <p className="text-[12.5px] text-ink-3">
            这里显示当前空间的文档和共享资料。密钥按空间隔离，外部工具请在「能力」中接入。
          </p>

      {/* TAB 1: BRAIN */}
      {tab === "brain" && (
        <div key="tab-brain" className="ade-tab-enter space-y-3">
          {sag2Status && (
            <div className="ade-card flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 text-[12px]">
              <div className="flex flex-wrap items-center gap-2 text-ink-2">
                <Sparkles className="size-3.5 text-accent" />
                <span className="font-medium text-ink">Hub 全局检索索引</span>
                <ValuePill tone={sag2Status.available ? "green" : "orange"}>
                  {sag2Status.indexed_docs} 文档 · {sag2Status.indexed_chunks} 块
                </ValuePill>
                <span className="text-ink-3">{sag2Status.degradation_hint}</span>
              </div>
              <Button
                variant="secondary"
                size="xs"
                disabled={rebuildingSAG2}
                onClick={() => void handleRebuildSAG2()}
              >
                <RefreshCw className={`size-3.5 ${rebuildingSAG2 ? "animate-spin" : ""}`} />
                重建索引
              </Button>
            </div>
          )}
          {sag2Result && (
            <div className="flex flex-wrap items-center gap-2 px-1 text-[11.5px] text-ink-3">
              <ValuePill tone={sag2Result.level <= 1 ? "green" : "neutral"}>
                Level {sag2Result.level} · {sag2Result.backend}
              </ValuePill>
              <span>{sag2Result.hops} 跳召回 · 命中 {sag2Result.hits.length} 个分块</span>
              {sag2Result.degraded_reason && (
                <span className="text-orange">降级原因：{sag2Result.degraded_reason}</span>
              )}
            </div>
          )}
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-[300px_minmax(0,1fr)]">
          {/* Document list */}
          <div className="ade-card flex flex-col overflow-hidden">
            <div className="flex items-center gap-2 border-b border-line p-3">
              <div className="relative flex-1">
                <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-ink-3" />
                <input
                  type="text"
                  value={searchInput}
                  onChange={(e) => setSearchInput(e.target.value)}
                  placeholder="搜索知识文档…"
                  className="ade-input pl-8 text-[12.5px]"
                />
              </div>
              <Button variant="primary" size="xs" onClick={startNewDoc}>
                <Plus className="size-3.5" />
                新建
              </Button>
            </div>
            <div className="max-h-[600px] flex-1 overflow-y-auto p-2 space-y-2">
              {docs.length === 0 ? (
                <p className="px-3 py-8 text-center text-[12.5px] text-ink-3">
                  {debouncedQuery ? "没有匹配的文档，试试其他关键词。" : "这个空间还没有文档。"}
                </p>
              ) : (
                groupedDocs.map(([folder, items]) => {
                  const collapsed = Boolean(collapsedFolders[folder]);
                  return (
                    <div key={folder} className="space-y-0.5">
                      <button
                        type="button"
                        onClick={() =>
                          setCollapsedFolders((cur) => ({ ...cur, [folder]: !cur[folder] }))
                        }
                        className="flex w-full items-center justify-between gap-1.5 rounded-[7px] px-2 py-1 text-left text-[11.5px] font-medium text-ink-3 transition-colors hover:bg-hover/65 hover:text-ink"
                      >
                        <span className="flex min-w-0 items-center gap-1.5">
                          {collapsed ? (
                            <ChevronRight className="size-3 shrink-0" />
                          ) : (
                            <ChevronDown className="size-3 shrink-0" />
                          )}
                          <Folder className="size-3.5 shrink-0 opacity-75" />
                          <span className="truncate font-mono">{folder}/</span>
                        </span>
                        <span className="font-mono text-[10.5px]">{items.length}</span>
                      </button>
                      {!collapsed && (
                        <div className="ml-2.5 space-y-0.5 border-l border-line pl-1.5">
                          {items.map((d) => {
                            const active = selectedDoc?.path === d.path && !docEditorOpen;
                            return (
                              <button
                                key={d.path}
                                type="button"
                                onClick={() => void openDoc(d.path)}
                                className={`flex w-full flex-col gap-0.5 rounded-[7px] px-2.5 py-1.5 text-left transition-colors ${
                                  active
                                    ? "bg-hover font-medium text-ink shadow-hairline"
                                    : "text-ink-2 hover:bg-hover/65 hover:text-ink"
                                }`}
                              >
                                <div className="flex items-center justify-between gap-2">
                                  <span className="truncate text-[12.5px] font-medium text-ink">
                                    {d.title}
                                  </span>
                                  {d.visibility === "external_safe" && (
                                    <ValuePill tone="green">共享</ValuePill>
                                  )}
                                </div>
                                <span className="truncate font-mono text-[10.5px] text-ink-3">
                                  {docLeafName(d)}
                                </span>
                              </button>
                            );
                          })}
                        </div>
                      )}
                    </div>
                  );
                })
              )}
            </div>
          </div>

          {/* Document reader / editor */}
          <div className="ade-card flex min-h-[420px] flex-col overflow-hidden">
            {docEditorOpen ? (
              <div className="flex flex-1 flex-col gap-3 p-5">
                <div className="flex items-center justify-between">
                  <h2 className="text-[14px] font-semibold text-ink">
                    {docSlug ? `编辑 ${docSlug}.md` : "新建文档"}
                  </h2>
                  <div className="flex items-center gap-2">
                    <Button variant="ghost" size="xs" onClick={() => setDocEditorOpen(false)}>
                      取消
                    </Button>
                    <Button
                      variant="primary"
                      size="xs"
                      disabled={!docTitle.trim() || !docBody.trim() || savingDoc}
                      onClick={() => void handleSaveDoc()}
                    >
                      {savingDoc ? "保存中…" : "保存到 Git"}
                    </Button>
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                  <input
                    type="text"
                    value={docTitle}
                    onChange={(e) => setDocTitle(e.target.value)}
                    placeholder="文档标题"
                    className="ade-input"
                  />
                  <input
                    type="text"
                    value={docSlug}
                    onChange={(e) => setDocSlug(e.target.value)}
                    placeholder="文件名（默认根据标题生成）"
                    className="ade-input font-mono text-[12px]"
                  />
                </div>
                <div className="grid grid-cols-3 gap-2.5">
                  <select value={docSpace || fallbackSpace} aria-label="文档空间" disabled={!!docEditPath}
                    onChange={(e) => setDocSpace(e.target.value)} className="ade-input text-[12px]">
                    <option value={fallbackSpace}>{spaces.find((x) => x.id === fallbackSpace)?.name || fallbackSpace}</option>
                    <option value="shared">跨空间共享</option>
                  </select>
                  <select
                    value={docCategory}
                    onChange={(e) => setDocCategory(e.target.value)}
                    className="ade-input text-[12px]"
                  >
                    <option value="knowledge">知识</option>
                    <option value="adrs">决策记录</option>
                    <option value="postmortems">复盘</option>
                    <option value="projects">项目</option>
                    <option value="skills">技能</option>
                  </select>
                  <select
                    value={docVisibility}
                    onChange={(e) => setDocVisibility(e.target.value)}
                    className="ade-input text-[12px]"
                  >
                    <option value="space">空间内可见</option>
                    <option value="private">私有</option>
                    <option value="external_safe">可用于外部接待</option>
                  </select>
                </div>
                <textarea
                  rows={12}
                  value={docBody}
                  onChange={(e) => setDocBody(e.target.value)}
                  placeholder="用 Markdown 记录知识、决策、规范或技能…"
                  className="ade-input flex-1 resize-none font-mono text-[12.5px]"
                />
              </div>
            ) : selectedDoc ? (
              <div key={selectedDoc.path} className="ade-tab-enter flex flex-1 flex-col min-h-0">
                <div className="space-y-2.5 border-b border-line px-5 py-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="min-w-0">
                      <h2 className="truncate text-[15px] font-semibold text-ink">
                        {selectedDoc.title}
                      </h2>
                      <p className="mt-0.5 font-mono text-[11.5px] text-ink-3">
                        {selectedDoc.path} · {selectedDoc.visibility} · 更新于{" "}
                        {formatRelativeTime(selectedDoc.updated_at)}
                      </p>
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      <SlidingTabs
                        ariaLabel="文档阅读模式"
                        variant="segmented"
                        value={readerMode}
                        onChange={(v) => setReaderMode(v as ReaderMode)}
                        items={[
                          { id: "preview", label: "预览", icon: <Eye className="size-3" /> },
                          { id:"graph", label:"图谱",icon:<Link2 className="size-3"/>},
                          { id: "source", label: "源码", icon: <Code2 className="size-3" /> },
                        ]}
                      />
                      <Button variant="secondary" size="xs" onClick={() => startEditDoc(selectedDoc)}>
                        <Pencil className="size-3" />
                        编辑
                      </Button>
                      {!isProtectedBrainDoc(selectedDoc.path) && (
                        <Button
                          variant="quiet"
                          size="xs"
                          className="text-red"
                          onClick={() => setPendingForgetDoc(selectedDoc)}
                        >
                          <Trash2 className="size-3" />
                          忘记
                        </Button>
                      )}
                    </div>
                  </div>

                  {parsedSelected &&
                    (parsedSelected.relations.length > 0 || parsedSelected.wikilinks.length > 0) && (
                      <div className="flex flex-wrap items-center gap-1.5 text-[11.5px]">
                        <span className="inline-flex items-center gap-1 text-ink-3">
                          <Link2 className="size-3" />
                          <span>图谱关联：</span>
                        </span>
                        {parsedSelected.relations.map((rel, idx) => {
                          const targetPath = resolveTargetDocPath(
                            rel.target,
                            rel.evidence,
                            docs,
                            selectedDoc.space_id || fallbackSpace,
                          );
                          return targetPath ? (
                            <button
                              key={`${rel.type}:${rel.target}:${idx}`}
                              type="button"
                              onClick={() => void openDoc(targetPath)}
                              className="inline-flex items-center gap-1 rounded-full border border-line bg-inset px-2 py-0.5 font-mono text-[11px] text-accent transition-colors hover:border-accent"
                            >
                              <span className="text-ink-3">{rel.type}</span>
                              <span>{rel.target}</span>
                            </button>
                          ) : (
                            <span
                              key={`${rel.type}:${rel.target}:${idx}`}
                              className="inline-flex items-center gap-1 rounded-full border border-line bg-inset px-2 py-0.5 font-mono text-[11px] text-ink-3"
                            >
                              <span>{rel.type}</span>
                              <span>{rel.target}</span>
                            </span>
                          );
                        })}
                        {parsedSelected.wikilinks
                          .filter((w) => !parsedSelected.relations.some((r) => r.target === w))
                          .map((w) => {
                            const targetPath = resolveTargetDocPath(
                              w,
                              undefined,
                              docs,
                              selectedDoc.space_id || fallbackSpace,
                            );
                            return targetPath ? (
                              <button
                                key={`wiki:${w}`}
                                type="button"
                                onClick={() => void openDoc(targetPath)}
                                className="inline-flex items-center gap-1 rounded-full border border-line bg-inset px-2 py-0.5 font-mono text-[11px] text-accent transition-colors hover:border-accent"
                              >
                                [[{w}]]
                              </button>
                            ) : null;
                          })}
                      </div>
                    )}
                </div>

                {readerMode==="graph"? <DocumentGraph key={selectedDoc.path} document={selectedDoc} open={openDoc}/>:readerMode === "preview" ? (
                  <div className="flex-1 overflow-y-auto px-6 py-5">
                    <div className="mx-auto max-w-3xl">
                      <MarkdownText
                        text={parsedSelected?.markdown || selectedDoc.body || ""}
                        className="text-[13.5px] leading-relaxed"
                      />
                    </div>
                  </div>
                ) : (
                  <pre className="flex-1 overflow-auto whitespace-pre-wrap p-5 font-mono text-[12px] leading-relaxed text-ink">
                    {selectedDoc.body}
                  </pre>
                )}
              </div>
            ) : (
              <div className="flex flex-1 flex-col items-center justify-center gap-2 p-8 text-center">
                <BookOpen className="size-7 text-ink-3" />
                <p className="text-[13.5px] font-medium text-ink">打开或新建一份文档</p>
                <p className="max-w-sm text-[12.5px] text-ink-3">
                  文档以 Markdown 保存，保留 Git 历史，并按可见范围向工具开放。
                </p>
              </div>
            )}
          </div>
        </div>
        </div>
      )}

      {/* TAB 2: VAULT SECRETS */}
      {tab === "vault" && (
        <div key="tab-vault" className="ade-tab-enter grid grid-cols-1 gap-4 lg:grid-cols-[360px_minmax(0,1fr)]">
          <div className="ade-card space-y-3 p-5">
            <h2 className="text-[14px] font-semibold text-ink">添加或更新密钥</h2>
            <p className="text-[12px] text-ink-3">
              使用同名密钥会覆盖旧值。保存后只能查看名称和说明，不能在列表中读回原文。
            </p>
            <p className="text-sm">当前空间 · {spaces.find((x) => x.id === secSpace)?.name || secSpace}</p>
            <input
              type="text"
              value={secName}
              onChange={(e) => setSecName(e.target.value)}
              placeholder="密钥名称，例如 GITHUB_TOKEN"
              className="ade-input font-mono text-[12.5px]"
            />
            <input
              type="text"
              value={secDesc}
              onChange={(e) => setSecDesc(e.target.value)}
              placeholder="用途说明（选填）"
              className="ade-input"
            />
            <input
              type="password"
              value={secValue}
              onChange={(e) => setSecValue(e.target.value)}
              placeholder="密钥内容（仅写入）"
              className="ade-input font-mono text-[12.5px]"
            />
            <Button
              variant="primary"
              size="sm"
              className="w-full"
              disabled={!secSpace || !secName.trim() || !secValue || savingSec}
              onClick={() => void handlePutSecret()}
            >
              {savingSec ? "加密中…" : "加密保存"}
            </Button>
          </div>

          <div className="ade-card overflow-hidden">
            <div className="flex items-center justify-between border-b border-line px-4 py-3">
              <span className="text-[13px] font-semibold text-ink">当前空间的密钥</span>
              <ValuePill tone="neutral">{secrets.length}</ValuePill>
            </div>
            {secrets.length === 0 ? (
              <p className="p-8 text-center text-[13px] text-ink-3">这个空间还没有密钥。</p>
            ) : (
              <div className="divide-y divide-line">
                {secrets.map((s) => (
                  <div
                    key={`${s.space_id}:${s.name}`}
                    className="flex items-center justify-between gap-3 px-4 py-3"
                  >
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <span className="font-mono text-[13px] font-semibold text-ink">
                          {s.name}
                        </span>
                        <ValuePill tone="neutral">{s.space_id}</ValuePill>
                      </div>
                      {s.description && (
                        <p className="mt-0.5 text-[12px] text-ink-3">{s.description}</p>
                      )}
                    </div>
                    <Button
                      variant="quiet"
                      size="xs"
                      className="text-red"
                      onClick={() => setPendingDeleteSecret({ space: s.space_id, name: s.name })}
                    >
                      <Trash2 className="size-3.5" />
                      删除
                    </Button>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}


        </div>
      </div>

      {pendingForgetDoc && (
        <dialog
          className="lw-modal"
          ref={(el) => {
            if (el && !el.open) el.showModal();
          }}
          onCancel={(e) => {
            if (forgettingDoc) e.preventDefault();
            else setPendingForgetDoc(null);
          }}
        >
          <h2>忘记「{pendingForgetDoc.title}」？</h2>
          <p>
            清除范围：从工作区删除 <code className="font-mono">{pendingForgetDoc.path}</code>，立即移出 SAG2
            全局检索与知识图谱索引，并记录一条 <code className="font-mono">brain.forgotten</code> 审计事件。
            <br />
            保留范围：<code className="font-mono">brain/.git</code> 的历史提交记录仍会保留历史版本，以便追溯与误删恢复。
          </p>
          <div className="lw-row lw-modal-actions">
            <button
              type="button"
              className="lw-sub"
              disabled={forgettingDoc}
              onClick={() => setPendingForgetDoc(null)}
            >
              取消
            </button>
            <button
              type="button"
              className="lw-cta"
              disabled={forgettingDoc}
              onClick={() => void handleConfirmForgetDoc()}
            >
              {forgettingDoc ? "删除中…" : "确认忘记"}
            </button>
          </div>
        </dialog>
      )}

      {pendingDeleteSecret && (
        <dialog
          className="lw-modal"
          ref={(el) => {
            if (el && !el.open) el.showModal();
          }}
          onCancel={(e) => {
            if (deletingSecret) e.preventDefault();
            else setPendingDeleteSecret(null);
          }}
        >
          <h2>删除密钥 {pendingDeleteSecret.space}/{pendingDeleteSecret.name}？</h2>
          <p>删除后无法恢复原文，依赖该密钥的执行将无法再注入此凭据。</p>
          <div className="lw-row lw-modal-actions">
            <button
              type="button"
              className="lw-sub"
              disabled={deletingSecret}
              onClick={() => setPendingDeleteSecret(null)}
            >
              取消
            </button>
            <button
              type="button"
              className="lw-cta"
              disabled={deletingSecret}
              onClick={() => void handleConfirmDeleteSecret()}
            >
              {deletingSecret ? "删除中…" : "确认删除"}
            </button>
          </div>
        </dialog>
      )}
    </div>
  );
}

function DocumentGraph({ document, open }: { document: BrainDocDTO; open: (path: string) => void }) {
  const [all, setAll] = useState<BrainDocDTO[]>([]);
  const [error, setError] = useState("");
  const [page, setPage] = useState(0);
  useEffect(() => {
    let live = true;
    api
      .listBrainDocs("", document.space_id)
      .then((docs) => {
        if (live) setAll(docs.filter((d) => d.space_id === document.space_id));
      })
      .catch(() => {
        if (live) setError("读取关联文档失败");
      });
    return () => {
      live = false;
    };
  }, [document.space_id]);
  const edges = useMemo(() => {
    const parsed = parseDocMetadata(document.body || "");
    const links = [
      ...parsed.relations,
      ...parsed.wikilinks.map((target) => ({ target, type: "引用", evidence: "" })),
    ];
    return links.map((link) => {
      const path = resolveTargetDocPath(link.target, link.evidence, all, document.space_id);
      const target = all.find((d) => d.path === path);
      return { label: target?.title || link.target, relation: link.type, path };
    });
  }, [all, document]);
  const visible = edges.slice(page * 6, page * 6 + 6);
  const dots = visible.map((edge, i) => {
    const angle = (i * 2 * Math.PI) / visible.length - Math.PI / 2;
    return { ...edge, x: 50 + 32 * Math.cos(angle), y: 50 + 35 * Math.sin(angle) };
  });
  return (
    <div className="p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <strong>知识图谱 · {edges.length} 条直接关联</strong>
        {edges.length > 6 && (
          <div className="flex gap-3">
            <button disabled={!page} onClick={() => setPage(page - 1)}>
              上一页
            </button>
            <button disabled={(page + 1) * 6 >= edges.length} onClick={() => setPage(page + 1)}>
              下一页
            </button>
          </div>
        )}
      </div>
      {error && <p role="alert">{error}</p>}
      {visible.length ? (
        <div className="ws-graph">
          <svg width="100%" height="100%" aria-hidden="true">
            {dots.map((d, i) => (
              <line
                key={i}
                x1="50%"
                y1="50%"
                x2={d.x + "%"}
                y2={d.y + "%"}
                stroke="var(--line-strong)"
                strokeWidth="2"
              />
            ))}
          </svg>
          <b>{document.title}</b>
          {dots.map((d, i) => (
            <button
              key={i}
              disabled={!d.path}
              title={d.label}
              style={{ left: d.x + "%", top: d.y + "%" }}
              onClick={() => d.path && open(d.path)}
            >
              <small>{d.relation}</small>
              <span className="line-clamp-2">{d.label}</span>
            </button>
          ))}
        </div>
      ) : (
        <div className="ws-empty">此文档尚未声明关联或引用其他文档。</div>
      )}
      <p className="text-xs text-ink-3">连线来自文档关系和双链。仅可打开同一空间中可访问的文档。</p>
    </div>
  );
}
