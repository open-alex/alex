import { useCallback, useEffect, useState } from "react";
import {
  BookOpen,
  KeyRound,
  Pencil,
  Plug,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Trash2,
} from "lucide-react";
import {
  api,
  type BrainDocDTO,
  type ExternalMCPServerDTO,
  type SAG2SearchResultDTO,
  type SAG2StatusDTO,
  type SecretMetadataDTO,
  type SpaceDTO,
} from "../api/client";
import { formatRelativeTime } from "../lib/format";
import { resolveDefaultSpaceId } from "../lib/spaces";
import { SlidingTabs } from "../components/ade/SlidingTabs";
import { Button } from "../components/beautifui/Button";
import GlideMenu from "../components/beautifui/GlideMenu";
import { ValuePill } from "../components/beautifui/ValuePill";

interface BrainVaultViewProps {
  spaces?: SpaceDTO[];
  defaultSpaceId?: string;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

type SectionTab = "brain" | "vault" | "mcp";

export default function BrainVaultView({
  spaces = [],
  defaultSpaceId = "",
  onNotify,
}: BrainVaultViewProps) {
  const fallbackSpace = defaultSpaceId || resolveDefaultSpaceId(spaces);
  const [tab, setTab] = useState<SectionTab>("brain");

  // Brain & SAG2 state
  const [docs, setDocs] = useState<BrainDocDTO[]>([]);
  const [searchInput, setSearchInput] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");
  const [sag2Status, setSag2Status] = useState<SAG2StatusDTO | null>(null);
  const [sag2Result, setSag2Result] = useState<SAG2SearchResultDTO | null>(null);
  const [rebuildingSAG2, setRebuildingSAG2] = useState(false);
  const [selectedDoc, setSelectedDoc] = useState<BrainDocDTO | null>(null);
  const [docEditorOpen, setDocEditorOpen] = useState(false);
  const [docTitle, setDocTitle] = useState("");
  const [docSpace, setDocSpace] = useState(fallbackSpace);
  const [docCategory, setDocCategory] = useState("knowledge");
  const [docSlug, setDocSlug] = useState("");
  const [docVisibility, setDocVisibility] = useState("space");
  const [docBody, setDocBody] = useState("");
  const [savingDoc, setSavingDoc] = useState(false);

  // Vault state
  const [secrets, setSecrets] = useState<SecretMetadataDTO[]>([]);
  const [secSpace, setSecSpace] = useState(fallbackSpace);
  const [secName, setSecName] = useState("");
  const [secDesc, setSecDesc] = useState("");
  const [secValue, setSecValue] = useState("");
  const [savingSec, setSavingSec] = useState(false);

  // MCP state
  const [mcpServers, setMcpServers] = useState<ExternalMCPServerDTO[]>([]);
  const [mcpName, setMcpName] = useState("");
  const [mcpMode, setMcpMode] = useState<"http" | "stdio">("http");
  const [mcpURL, setMcpURL] = useState("");
  const [mcpBearer, setMcpBearer] = useState("");
  const [mcpCommand, setMcpCommand] = useState("");
  const [mcpArgs, setMcpArgs] = useState("");
  const [mcpExtSafe, setMcpExtSafe] = useState(false);
  const [savingMCP, setSavingMCP] = useState(false);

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

  const loadBrain = useCallback(async () => {
    try {
      if (debouncedQuery) {
        const sr = await api.searchBrainSAG2(debouncedQuery);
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
        const list = await api.listBrainDocs("");
        setDocs(list);
      }
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "Failed to load Brain docs");
    }
  }, [debouncedQuery, onNotify]);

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

  const loadSecrets = useCallback(async () => {
    try {
      setSecrets(await api.listVaultSecrets());
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "Failed to load Vault secrets");
    }
  }, [onNotify]);

  const loadMCP = useCallback(async () => {
    try {
      setMcpServers(await api.listExternalMCP());
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "Failed to load MCP servers");
    }
  }, [onNotify]);

  useEffect(() => {
    void loadBrain();
    void loadSAG2Status();
  }, [loadBrain, loadSAG2Status]);

  useEffect(() => {
    if (tab === "vault") void loadSecrets();
    if (tab === "mcp") void loadMCP();
  }, [tab, loadSecrets, loadMCP]);

  const openDoc = async (path: string) => {
    try {
      const full = await api.readBrainDoc(path);
      setSelectedDoc(full);
      setDocEditorOpen(false);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "Failed to read document");
    }
  };

  const startNewDoc = () => {
    setSelectedDoc(null);
    setDocTitle("");
    setDocSpace(fallbackSpace);
    setDocCategory("knowledge");
    setDocSlug("");
    setDocVisibility("space");
    setDocBody("");
    setDocEditorOpen(true);
  };

  const startEditDoc = (doc: BrainDocDTO) => {
    setDocTitle(doc.title);
    setDocSpace(doc.space_id || fallbackSpace);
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
        title: docTitle.trim(),
        space_id: docSpace.trim() || fallbackSpace || undefined,
        category: docCategory,
        slug: docSlug.trim() || undefined,
        visibility: docVisibility,
        body: docBody,
      });
      setSelectedDoc(saved);
      setDocEditorOpen(false);
      onNotify("success", `Saved & committed ${saved.path}`);
      await loadBrain();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "Failed to write Brain doc");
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
      onNotify("success", "Secret encrypted with XChaCha20-Poly1305");
      await loadSecrets();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "Failed to save secret");
    } finally {
      setSavingSec(false);
    }
  };

  const handleDeleteSecret = async (space: string, name: string) => {
    if (!window.confirm(`Delete secret ${space}/${name}?`)) return;
    try {
      await api.deleteVaultSecret(space, name);
      onNotify("info", `Deleted secret ${space}/${name}`);
      await loadSecrets();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "Failed to delete secret");
    }
  };

  const handleRegisterMCP = async () => {
    if (!mcpName.trim() || savingMCP) return;
    setSavingMCP(true);
    try {
      await api.registerExternalMCP({
        name: mcpName.trim(),
        url: mcpMode === "http" ? mcpURL.trim() || undefined : undefined,
        bearer_token: mcpMode === "http" && mcpBearer.trim() ? mcpBearer.trim() : undefined,
        command: mcpMode === "stdio" ? mcpCommand.trim() || undefined : undefined,
        args:
          mcpMode === "stdio" && mcpArgs.trim()
            ? mcpArgs
                .trim()
                .split(/\s+/)
                .filter(Boolean)
            : undefined,
        external_safe: mcpExtSafe,
      });
      setMcpName("");
      setMcpURL("");
      setMcpBearer("");
      setMcpCommand("");
      setMcpArgs("");
      onNotify("success", "External MCP server mounted on /mcp");
      await loadMCP();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "Failed to connect MCP server");
    } finally {
      setSavingMCP(false);
    }
  };

  return (
    <div className="flex h-full flex-col bg-surface dark:bg-canvas">
      <header className="flex h-12 shrink-0 items-center justify-between gap-3 border-b border-line px-6">
        <h1 className="text-[13.5px] font-semibold text-ink">Brain & Vault</h1>

        <SlidingTabs
          ariaLabel="Brain and Vault sections"
          variant="pill"
          value={tab}
          onChange={setTab}
          items={[
            { id: "brain", label: "Brain", icon: <BookOpen className="size-3.5" /> },
            { id: "vault", label: "Vault", icon: <KeyRound className="size-3.5" /> },
            { id: "mcp", label: "MCP Tools", icon: <Plug className="size-3.5" /> },
          ]}
        />
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5">
        <div className="ade-view-enter mx-auto w-full max-w-5xl space-y-5">
          <p className="text-[12.5px] text-ink-3">
            Git-backed Markdown memory, encrypted Space secrets, and upstream MCP integrations shared with your agents.
          </p>

      {/* TAB 1: BRAIN */}
      {tab === "brain" && (
        <div key="tab-brain" className="ade-tab-enter space-y-3">
          {sag2Status && (
            <div className="ade-card flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 text-[12px]">
              <div className="flex flex-wrap items-center gap-2 text-ink-2">
                <Sparkles className="size-3.5 text-accent" />
                <span className="font-medium text-ink">SAG2 衍生检索引擎</span>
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
                  placeholder="Search docs…"
                  className="ade-input pl-8 text-[12.5px]"
                />
              </div>
              <Button variant="primary" size="xs" onClick={startNewDoc}>
                <Plus className="size-3.5" />
                New
              </Button>
            </div>
            <div className="max-h-[520px] flex-1 overflow-y-auto p-1.5">
              {docs.length === 0 ? (
                <p className="px-3 py-8 text-center text-[12.5px] text-ink-3">
                  No Brain documents found.
                </p>
              ) : (
                <GlideMenu
                  className="flex flex-col gap-0.5"
                  highlightClassName="inset-x-0 rounded-[8px] bg-hover"
                >
                  {docs.map((d) => {
                    const active = selectedDoc?.path === d.path && !docEditorOpen;
                    return (
                      <button
                        key={d.path}
                        type="button"
                        data-menu-row
                        onClick={() => void openDoc(d.path)}
                        className={`relative z-10 flex w-full flex-col gap-0.5 rounded-[8px] px-2.5 py-2 text-left transition-colors ${
                          active ? "bg-inset shadow-hairline" : ""
                        }`}
                      >
                        <div className="flex items-center justify-between gap-2">
                          <span className="truncate text-[13px] font-medium text-ink">{d.title}</span>
                          <ValuePill tone={d.visibility === "external_safe" ? "green" : "neutral"}>
                            {d.visibility === "external_safe" ? "public" : d.visibility}
                          </ValuePill>
                        </div>
                        <span className="truncate font-mono text-[11px] text-ink-3">
                          {d.space_id} / {d.category}
                        </span>
                      </button>
                    );
                  })}
                </GlideMenu>
              )}
            </div>
          </div>

          {/* Document reader / editor */}
          <div className="ade-card flex min-h-[420px] flex-col overflow-hidden">
            {docEditorOpen ? (
              <div className="flex flex-1 flex-col gap-3 p-5">
                <div className="flex items-center justify-between">
                  <h2 className="text-[14px] font-semibold text-ink">
                    {docSlug ? `Edit ${docSlug}.md` : "New Brain Document"}
                  </h2>
                  <div className="flex items-center gap-2">
                    <Button variant="ghost" size="xs" onClick={() => setDocEditorOpen(false)}>
                      Cancel
                    </Button>
                    <Button
                      variant="primary"
                      size="xs"
                      disabled={!docTitle.trim() || !docBody.trim() || savingDoc}
                      onClick={() => void handleSaveDoc()}
                    >
                      {savingDoc ? "Committing…" : "Save & Git Commit"}
                    </Button>
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                  <input
                    type="text"
                    value={docTitle}
                    onChange={(e) => setDocTitle(e.target.value)}
                    placeholder="Document title"
                    className="ade-input"
                  />
                  <input
                    type="text"
                    value={docSlug}
                    onChange={(e) => setDocSlug(e.target.value)}
                    placeholder="Slug (auto from title)"
                    className="ade-input font-mono text-[12px]"
                  />
                </div>
                <div className="grid grid-cols-3 gap-2.5">
                  {spaces.length > 0 ? (
                    <select
                      value={docSpace || fallbackSpace}
                      onChange={(e) => setDocSpace(e.target.value)}
                      className="ade-input text-[12px]"
                    >
                      {docSpace && !spaces.some((s) => s.id === docSpace) && (
                        <option value={docSpace}>{docSpace}</option>
                      )}
                      {spaces.map((s) => (
                        <option key={s.id} value={s.id}>
                          {s.name} ({s.id})
                        </option>
                      ))}
                      <option value="shared">shared（跨空间公共）</option>
                    </select>
                  ) : (
                    <input
                      type="text"
                      value={docSpace}
                      onChange={(e) => setDocSpace(e.target.value)}
                      placeholder="Space ID（如 default）"
                      className="ade-input text-[12px]"
                    />
                  )}
                  <select
                    value={docCategory}
                    onChange={(e) => setDocCategory(e.target.value)}
                    className="ade-input text-[12px]"
                  >
                    <option value="knowledge">knowledge</option>
                    <option value="adrs">adrs</option>
                    <option value="postmortems">postmortems</option>
                    <option value="projects">projects</option>
                    <option value="skills">skills</option>
                  </select>
                  <select
                    value={docVisibility}
                    onChange={(e) => setDocVisibility(e.target.value)}
                    className="ade-input text-[12px]"
                  >
                    <option value="space">space</option>
                    <option value="private">private</option>
                    <option value="external_safe">external_safe</option>
                  </select>
                </div>
                <textarea
                  rows={12}
                  value={docBody}
                  onChange={(e) => setDocBody(e.target.value)}
                  placeholder="Write Markdown knowledge, ADRs, conventions, or agent skills…"
                  className="ade-input flex-1 resize-none font-mono text-[12.5px]"
                />
              </div>
            ) : selectedDoc ? (
              <div key={selectedDoc.path} className="ade-tab-enter flex flex-1 flex-col">
                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-5 py-3.5">
                  <div className="min-w-0">
                    <h2 className="truncate text-[15px] font-semibold text-ink">
                      {selectedDoc.title}
                    </h2>
                    <p className="mt-0.5 font-mono text-[11.5px] text-ink-3">
                      {selectedDoc.path} · {selectedDoc.visibility} · updated{" "}
                      {formatRelativeTime(selectedDoc.updated_at)}
                    </p>
                  </div>
                  <Button variant="secondary" size="xs" onClick={() => startEditDoc(selectedDoc)}>
                    <Pencil className="size-3" />
                    Edit
                  </Button>
                </div>
                <pre className="flex-1 overflow-auto whitespace-pre-wrap p-5 font-mono text-[12.5px] leading-relaxed text-ink">
                  {selectedDoc.body}
                </pre>
              </div>
            ) : (
              <div className="flex flex-1 flex-col items-center justify-center gap-2 p-8 text-center">
                <BookOpen className="size-7 text-ink-3" />
                <p className="text-[13.5px] font-medium text-ink">Select a document or create one</p>
                <p className="max-w-sm text-[12.5px] text-ink-3">
                  Every document is stored as transparent Markdown with Git history and exposed over /mcp with visibility isolation.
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
            <h2 className="text-[14px] font-semibold text-ink">Store Encrypted Secret</h2>
            <p className="text-[12px] text-ink-3">
              Sealed with XChaCha20-Poly1305 bound to (tenant, space, name). Plaintext is never returned via UI or MCP listings.
            </p>
            {spaces.length > 0 ? (
              <select
                value={secSpace || fallbackSpace}
                onChange={(e) => setSecSpace(e.target.value)}
                className="ade-input"
              >
                {secSpace && !spaces.some((s) => s.id === secSpace) && (
                  <option value={secSpace}>{secSpace}</option>
                )}
                {spaces.map((s) => (
                  <option key={s.id} value={s.id}>
                    {s.name} ({s.id})
                  </option>
                ))}
              </select>
            ) : (
              <input
                type="text"
                value={secSpace}
                onChange={(e) => setSecSpace(e.target.value)}
                placeholder="Space ID（如 default）"
                className="ade-input"
              />
            )}
            <input
              type="text"
              value={secName}
              onChange={(e) => setSecName(e.target.value)}
              placeholder="Secret name (e.g. GITHUB_TOKEN)"
              className="ade-input font-mono text-[12.5px]"
            />
            <input
              type="text"
              value={secDesc}
              onChange={(e) => setSecDesc(e.target.value)}
              placeholder="Short description"
              className="ade-input"
            />
            <input
              type="password"
              value={secValue}
              onChange={(e) => setSecValue(e.target.value)}
              placeholder="Secret value (write-only)"
              className="ade-input font-mono text-[12.5px]"
            />
            <Button
              variant="primary"
              size="sm"
              className="w-full"
              disabled={!secName.trim() || !secValue || savingSec}
              onClick={() => void handlePutSecret()}
            >
              {savingSec ? "Encrypting…" : "Save Secret"}
            </Button>
          </div>

          <div className="ade-card overflow-hidden">
            <div className="flex items-center justify-between border-b border-line px-4 py-3">
              <span className="text-[13px] font-semibold text-ink">Vault Inventory</span>
              <ValuePill tone="neutral">{secrets.length}</ValuePill>
            </div>
            {secrets.length === 0 ? (
              <p className="p-8 text-center text-[13px] text-ink-3">No secrets stored yet.</p>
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
                      onClick={() => void handleDeleteSecret(s.space_id, s.name)}
                    >
                      <Trash2 className="size-3.5" />
                      Delete
                    </Button>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}

      {/* TAB 3: EXTERNAL MCP */}
      {tab === "mcp" && (
        <div key="tab-mcp" className="ade-tab-enter grid grid-cols-1 gap-4 lg:grid-cols-[380px_minmax(0,1fr)]">
          <div className="ade-card space-y-3 p-5">
            <div className="flex items-center justify-between">
              <h2 className="text-[14px] font-semibold text-ink">Connect Upstream MCP</h2>
              <SlidingTabs
                ariaLabel="MCP transport"
                variant="segmented"
                value={mcpMode}
                onChange={setMcpMode}
                items={[
                  { id: "http", label: "HTTP" },
                  { id: "stdio", label: "STDIO" },
                ]}
              />
            </div>

            <input
              type="text"
              value={mcpName}
              onChange={(e) => setMcpName(e.target.value)}
              placeholder="Server namespace (e.g. linear, github)"
              className="ade-input font-mono text-[12.5px]"
            />

            {mcpMode === "http" ? (
              <>
                <input
                  type="url"
                  value={mcpURL}
                  onChange={(e) => setMcpURL(e.target.value)}
                  placeholder="https://mcp.example.com/mcp"
                  className="ade-input font-mono text-[12.5px]"
                />
                <input
                  type="password"
                  value={mcpBearer}
                  onChange={(e) => setMcpBearer(e.target.value)}
                  placeholder="Optional Bearer token"
                  className="ade-input font-mono text-[12.5px]"
                />
              </>
            ) : (
              <>
                <input
                  type="text"
                  value={mcpCommand}
                  onChange={(e) => setMcpCommand(e.target.value)}
                  placeholder="Command (e.g. npx)"
                  className="ade-input font-mono text-[12.5px]"
                />
                <input
                  type="text"
                  value={mcpArgs}
                  onChange={(e) => setMcpArgs(e.target.value)}
                  placeholder="Arguments (e.g. -y @modelcontextprotocol/server-github)"
                  className="ade-input font-mono text-[12.5px]"
                />
                <p className="text-[11.5px] text-ink-3">
                  Requires Hub flag <code className="font-mono">--allow-stdio-mcp</code> (disabled by default for Hub isolation).
                </p>
              </>
            )}

            <label className="inline-flex items-center gap-2 text-[12px] text-ink-2">
              <input
                type="checkbox"
                checked={mcpExtSafe}
                onChange={(e) => setMcpExtSafe(e.target.checked)}
                className="accent-[var(--accent)]"
              />
              Expose under <code className="font-mono">external_safe</code> visibility
            </label>

            <Button
              variant="primary"
              size="sm"
              className="w-full"
              disabled={!mcpName.trim() || savingMCP}
              onClick={() => void handleRegisterMCP()}
            >
              {savingMCP ? "Connecting…" : "Mount MCP Server"}
            </Button>
          </div>

          <div className="ade-card overflow-hidden">
            <div className="flex items-center justify-between border-b border-line px-4 py-3">
              <span className="text-[13px] font-semibold text-ink">Mounted Proxy Servers</span>
              <ValuePill tone="neutral">{mcpServers.length}</ValuePill>
            </div>
            {mcpServers.length === 0 ? (
              <p className="p-8 text-center text-[13px] text-ink-3">
                No external MCP servers mounted yet. Built-in Alex Brain, Context, HTML Publish & Vault tools are always active at <code className="font-mono">/mcp</code>.
              </p>
            ) : (
              <div className="divide-y divide-line">
                {mcpServers.map((s) => (
                  <div key={s.name} className="space-y-1.5 px-4 py-3">
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-mono text-[13px] font-semibold text-ink">{s.name}</span>
                      <ValuePill tone={s.external_safe ? "green" : "neutral"}>
                        {s.external_safe ? "external_safe" : "private"}
                      </ValuePill>
                    </div>
                    <p className="truncate font-mono text-[11.5px] text-ink-3">
                      {s.url || s.command}
                    </p>
                    <div className="flex flex-wrap gap-1 pt-0.5">
                      {s.tools.map((tool) => (
                        <span
                          key={tool}
                          className="rounded-control bg-inset px-2 py-0.5 font-mono text-[11px] text-ink-2 shadow-hairline"
                        >
                          {tool}
                        </span>
                      ))}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}
        </div>
      </div>
    </div>
  );
}
