import { hubRequest } from "@/api/webAccess";
import { useDeferredValue, useLayoutEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, History, Files, Search } from "lucide-react";
import { Link, useSearch } from "wouter";
import { api, type ArchiveRecord, type ArchiveFile } from "@/api/client";
import { MarkdownMessage } from "./MarkdownMessage";

const base = "/c/history_";
const action =
  "inline-flex min-w-0 items-center gap-1.5 text-[13px] text-[var(--working-fg)] no-underline hover:underline";
const muted = "text-[12px] text-[var(--ink-3)]";
const date = (raw: string) =>
  new Date(raw).toLocaleString("zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
const label = (value: string) =>
  (
    ({
      web: "网页",
      feishu: "飞书",
      timer: "定时任务",
      engine: "系统",
      permission_gate: "审批",
      merge_queue: "集成",
      open: "未关闭",
      archived: "已归档",
      running: "停用时尚无结束记录",
      verifying: "待核验",
      waiting_human: "曾等你处理",
      waiting_external: "曾等外部条件",
      done: "已完成",
      succeeded: "已完成",
      canceled: "已取消",
      failed: "执行失败",
      failed_quota: "额度不足",
      failed_fatal: "未完成",
      failed_transient: "执行中断",
      resolved: "已处理",
      matter: "事项",
      decision: "决策",
      run: "执行",
    }) as Record<string, string>
  )[value] ||
  value ||
  "记录";
const useArchive = (q: string) =>
  useQuery({
    queryKey: ["archive", q],
    queryFn: ({ signal }) => api.archive(q, signal),
    staleTime: 60000,
    retry: false,
  });

export function ArchiveLink({ onOpen }: { onOpen?: () => void }) {
  const { data } = useArchive("");
  if (!data?.stats?.threads) return null;
  return (
    <Link
      href={base + "all"}
      onClick={onOpen}
      data-archive-link
      className="mx-2 mt-2 flex items-center gap-2 rounded-md border border-[var(--border)] px-2 py-2 text-[12px] text-[var(--ink-2)] no-underline hover:bg-[var(--fill)]"
    >
      <History size={14} />
      旧版对话
      <span className="ml-auto text-[var(--ink-3)]">
        只读 · {data.stats.threads}
      </span>
    </Link>
  );
}

function FilesList({ files }: { files: ArchiveFile[] }) {
  const [error, setError] = useState("");
  const download = async (f: ArchiveFile) => {
    setError("");
    try {
      const response = await hubRequest(
        "/api/v1/history/files/" + encodeURIComponent(f.id),
        { headers: { "X-Alex-Web": "1" }, cache: "no-store" },
      );
      if (!response.ok) throw new Error("unavailable");
      const body = await response.blob();
      const anchor = document.createElement("a");
      anchor.download = f.name;
      const url = URL.createObjectURL(body);
      anchor.href = url;
      anchor.click();
      window.setTimeout(() => URL.revokeObjectURL(url), 15000);
    } catch {
      setError("附件暂时无法读取，请稍后重试。");
    }
  };
  if (!files.length) return null;
  return (
    <div className="flex flex-wrap gap-2">
      {files.map((f) => (
        <button
          type="button"
          key={f.id}
          className={
            action +
            " break-all rounded-lg border border-[var(--border)] px-2 py-1.5"
          }
          onClick={() => void download(f)}
        >
          <Files size={14} className="shrink-0" />
          {f.name}
        </button>
      ))}
      {error && <p role="alert">{error}</p>}
    </div>
  );
}
function Records({ items, open }: { items: ArchiveRecord[]; open: boolean }) {
  if (!items.length) return null;
  return (
    <details
      open={open}
      data-archived-turn="records"
      className="min-w-0 rounded-xl border border-[var(--border)] px-4 py-3"
    >
      <summary className="cursor-pointer text-[13px] font-medium">
        事项、执行与决策 · {items.length}
      </summary>
      <div className="mt-3 divide-y divide-[var(--hairline)]">
        {items.map((rec, i) => (
          <article className="space-y-1 py-2" key={i}>
            <p className={muted}>
              {date(rec.at)} · {label(rec.kind)} · {label(rec.state)}
            </p>
            {rec.title && (
              <h3 className="text-[14px] font-medium break-words">
                {rec.title}
              </h3>
            )}
            {rec.text && (
              <div className="text-[13px] whitespace-pre-wrap text-[var(--ink-2)] [overflow-wrap:anywhere]">
                {rec.text}
              </div>
            )}
          </article>
        ))}
      </div>
    </details>
  );
}

// Use a separate read model. Archived IDs never enter live chat, draft,
// attachment upload, session continuation or executor controls.
export function ArchivedConversation({ id }: { id: string }) {
  const [query, setQuery] = useState("");
  const text = useDeferredValue(query.trim());
  const index = useArchive(text);
  const all = id === "all",
    filesView = id === "files";
  const queryParams = new URLSearchParams(useSearch());
  const selected = queryParams.get("reply") || "";
  const detail = useQuery({
    queryKey: ["archive-thread", id],
    queryFn: ({ signal }) => api.archivedThread(id, signal),
    enabled: !all && !filesView,
    retry: false,
    staleTime: 60000,
  });
  const other = useQuery({
    queryKey: ["archive-files"],
    queryFn: api.archiveFiles,
    enabled: filesView,
    retry: false,
    staleTime: 60000,
  });
  const t = detail.data?.thread,
    files = detail.data?.files || [];
  const used = new Set(t?.turns.flatMap((x) => x.files ?? []) || []);
  const scroll = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const host = scroll.current;
    if (!host) return;
    host.scrollTop = 0;
    if (selected)
      Array.from(host.querySelectorAll<HTMLElement>("[data-archived-turn]"))
        .find((x) => x.dataset.archivedTurn === selected)
        ?.scrollIntoView({ block: "start" });
  }, [id, selected, t]);
  const rows = index.data?.threads || [];
  const stats = index.data?.stats;
  return (
    <div className="flex min-h-0 min-w-0 flex-1" data-archive-readonly>
      <aside
        className={
          "min-h-0 w-full shrink-0 flex-col border-r border-[var(--border)] bg-[var(--surface-l2)] lg:flex lg:w-[280px] " +
          (all ? "flex" : "hidden")
        }
      >
        <div className="flex h-11 shrink-0 items-center gap-2 border-b border-[var(--border)] px-3">
          <Link className={action} href="/c" aria-label="返回当前对话">
            <ArrowLeft size={16} />
            当前对话
          </Link>
          <span className={muted + " ml-auto"}>
            旧版只读 · {stats?.threads ?? "…"}
          </span>
        </div>
        <div className="mx-3 my-2 flex items-center gap-2 rounded-lg border border-[var(--border)] bg-[var(--card)] px-2.5 py-2">
          <Search size={14} className="shrink-0 text-[var(--ink-3)]" />
          <input
            className="min-w-0 flex-1 bg-transparent text-[13px] outline-none"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            aria-label="搜索旧版对话"
            placeholder="搜索标题、正文或执行摘要"
            maxLength={120}
          />
        </div>
        <div className="mb-1 flex items-center justify-between gap-2 px-3">
          <span className={muted}>
            {index.isFetching ? "查找中…" : rows.length + " 条对话"}
          </span>
          <Link href={base + "files"} className={action}>
            附件与其他记录
          </Link>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto p-2" data-archive-list>
          {index.isError ? (
            <p role="alert">暂时无法读取历史记录</p>
          ) : !index.isFetching && !rows.length ? (
            <p className={muted + " p-2"}>没有匹配的旧版对话</p>
          ) : null}
          {rows.map((row) => (
            <Link
              key={row.id}
              className={
                "block min-w-0 rounded-lg px-2 py-2 text-[var(--ink)] no-underline hover:bg-[var(--fill)] " +
                (id === row.id ? "bg-[var(--fill-strong)]" : "")
              }
              href={
                base +
                row.id +
                (row.match ? "?reply=" + encodeURIComponent(row.match) : "")
              }
            >
              <div className="line-clamp-2 text-[13px] leading-snug [overflow-wrap:anywhere]">
                {row.title || "未命名对话"}
              </div>
              <p className={muted + " mt-1 truncate"}>
                {label(row.source)} · {date(row.updated_at)} ·{" "}
                {row.count ? row.count + " 轮" : "事项记录"}
              </p>
            </Link>
          ))}
        </div>
      </aside>
      <div
        className={
          "min-h-0 min-w-0 flex-1 flex-col bg-[var(--surface)] lg:flex " +
          (all ? "hidden" : "flex")
        }
      >
        <header className="flex h-11 shrink-0 items-center gap-3 border-b border-[var(--border)] px-3">
          <Link
            href={base + "all"}
            aria-label="返回旧版列表"
            className={action + " shrink-0 lg:hidden"}
          >
            <ArrowLeft size={15} />
            列表
          </Link>
          <h1 className="min-w-0 flex-1 truncate text-[14px] font-semibold">
            {t?.title || (filesView ? "附件与其他记录" : "旧版对话")}
          </h1>
          <span className={muted}>只读</span>
        </header>
        <div
          ref={scroll}
          className="min-h-0 flex-1 overflow-y-auto px-4 py-5 md:px-7"
        >
          <div className="mx-auto flex max-w-[820px] min-w-0 flex-col gap-5 [overflow-wrap:anywhere]">
            {all ? (
              <section className="mx-auto mt-[18vh] max-w-[380px] text-center">
                <History
                  size={24}
                  className="mx-auto mb-4 text-[var(--ink-3)]"
                />
                <h2 className="text-xl font-semibold">Alex 旧版对话</h2>
                <p className="mt-3 text-sm text-[var(--ink-2)]">
                  {stats?.threads ?? 0} 个会话 · {stats?.turns ?? 0} 轮 ·{" "}
                  {stats?.files ?? 0} 个附件
                </p>
                <p className="mt-2 text-sm text-[var(--ink-3)]">
                  从左侧选择或搜索。旧任务、审批与定时操作均不会重启。
                </p>
              </section>
            ) : filesView ? (
              other.data ? (
                <>
                  <FilesList files={other.data.files} />
                  <Records items={other.data.records ?? []} open />
                </>
              ) : (
                <p>{other.isError ? "读取失败" : "正在加载…"}</p>
              )
            ) : !t ? (
              <p>{detail.isError ? "找不到这条旧版对话" : "正在加载…"}</p>
            ) : (
              <>
                <p className={muted}>
                  {label(t.source)} · {date(t.created_at)} · {t.turns.length} 轮
                  · 仅保留历史，不会继续执行
                </p>
                {t.turns.map((turn) => (
                  <article
                    key={turn.id}
                    data-archived-turn={turn.id}
                    className={
                      "flex min-w-0 scroll-mt-4 flex-col gap-2.5 " +
                      (selected === turn.id
                        ? "rounded-xl bg-[var(--working-soft)] p-3"
                        : "")
                    }
                  >
                    <p className={muted}>
                      {date(turn.at)} · 第 {turn.seq} 轮 · {label(turn.status)}
                    </p>
                    {turn.user && (
                      <p className="max-w-[90%] self-end rounded-xl bg-[var(--fill)] px-4 py-2 text-[14px] whitespace-pre-wrap">
                        {turn.user}
                      </p>
                    )}
                    <FilesList
                      files={files.filter((f) => turn.files?.includes(f.id))}
                    />
                    {turn.assistant && (
                      <div data-history-answer>
                        <MarkdownMessage evidence content={turn.assistant} />
                      </div>
                    )}
                  </article>
                ))}
                <FilesList files={files.filter((f) => !used.has(f.id))} />
                <Records
                  items={t.records ?? []}
                  open={!t.turns.length || selected === "records"}
                />
                {!t.turns.length && !t.records?.length && !files.length && (
                  <p className={muted}>原会话没有正文或执行记录。</p>
                )}
              </>
            )}
            {!all && (
              <Link className={action + " mb-4 self-start"} href="/c">
                返回当前对话 <ArrowLeft size={14} className="rotate-180" />
              </Link>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
