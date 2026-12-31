import "@/styles/graphite.css";
import "@/pages/preferences.css";
import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import "./library.css";
import { PersonalKnowledge } from "./PersonalFeishu";
import { ConversationKnowledge } from "./ConversationKnowledge";
import { KnowledgePatrol } from "./KnowledgePatrol";
import { useState, useEffect } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "wouter";
import { BookOpen, ChevronRight, FileText, Plus, Search } from "lucide-react";
import { PageHead } from "@/components/shell/PageHead";
import { matches } from "@/lib/matches";
import { isUnread, Unread } from "@/components/Unread";
import { api, type KnowledgeEntry } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";

const muted = "text-[12px] text-[var(--ink-3)]";
const filters = [t`全部`, t`待核实`, t`记忆`, t`文档`, t`共享`, t`归档`, t`回收区`];
const category = (d: KnowledgeEntry) =>
  d.status === "forgotten"
    ? t`回收区`
    : d.shared
      ? t`共享`
      : d.kind === "memory"
        ? t`记忆`
        : d.kind === "archive"
          ? t`归档`
          : t`文档`;
const source = (d: KnowledgeEntry) =>
  d.kind === "archive" ? t`事项归档` : d.source === "local-settings"
    ? t`本人录入`
    : d.source === "owner-confirmed"
      ? t`本人确认`
      : d.source || t`未记录来源`;
function ArchiveLinks({ entry }: { entry: KnowledgeEntry }) {
  if (entry.kind !== "archive" || entry.status !== "active") return null;
  // Only link to known local routes. Never interpret the answer as a URL.
  const match = /^mission:([\w-]+)#[\w-]+(?:\/([\w-]+)\/([\w-]+))?$/.exec(entry.source);
  if (!match) return null;
  const [, id, thread, reply] = match;
  return (
    <div className="flex flex-wrap gap-x-5 gap-y-2 pt-3 text-sm">
      <Link className="underline underline-offset-4" href={"/missions/" + id}>{t`查看原事项`}</Link>
      {thread && reply && <Link className="underline underline-offset-4" href={"/c/" + thread + "?reply=" + reply}>{t`查看原回复`}</Link>}
    </div>
  );
}

const titles = {
  add: t`新建页面`,
  correct: t`纠正知识`,
  forget: t`忘记这条记录？`,
  restore: t`撤销忘记？`,
  purge: t`彻底清理回收区记录？`,
};
const actions = {
  add: t`保存记忆`,
  correct: t`保存纠正`,
  forget: t`确认忘记`,
  restore: t`确认恢复`,
  purge: t`确认彻底清理`,
};
type Edit = keyof typeof titles;
// 改写时编号不变，旧文各有自己的编号，所以一条记录可以直接替代好几个旧版本。
function historyOf(row: KnowledgeEntry, list: KnowledgeEntry[]) {
  const found = new Map([[row.id, row]]);
  for (const id of found.keys())
    for (const d of list)
      if (d.replaced_by === id && d.status === "superseded" && !found.has(d.id)) found.set(d.id, d);
  return [...found.values()].slice(1).sort((a, b) => Date.parse(b.updated) - Date.parse(a.updated));
}

export function KnowledgePage() {
  const qc = useQueryClient();
  const query = useQuery({
    queryKey: ["knowledge"],
    queryFn: api.knowledge,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  });
  const [filter, setFilter] = useState(t`全部`);
  const [text, setText] = useState("");
  const [chosen, choose] = useState("");
  const [directory, setDirectory] = useState(false);
  const [edit, setEdit] = useState<Edit>("add");
  const [open, setOpen] = useState(false);
  const [until, setUntil] = useState("");
  const [confirmation, setConfirmation] = useState("");
  const [body, setBody] = useState("");
  const [title, setTitle] = useState("");
  const [target, setTarget] = useState<KnowledgeEntry>();
  const [notice, setNotice] = useState("");
  useEffect(() => {
    if (!notice) return;
    const t = window.setTimeout(() => setNotice(""), 4500);
    return () => clearTimeout(t);
  }, [notice]);
  const data = query.data ?? [];
  const patrol = useQuery({
    queryKey: ["knowledgePatrol"],
    queryFn: api.knowledgePatrol,
    gcTime: 0,
    retry: false,
  });
  const inProfile = (d: KnowledgeEntry) => {
    const last = patrol.data?.reviews?.[d.id];
    return last?.action === "accept" && last.revision === d.revision;
  };
  const list = data.filter(
    (d) =>
      d.status !== "superseded" &&
      (filter === t`全部`
        ? d.status !== "forgotten"
        : filter === t`待核实`
          ? d.status === "expired" || !!d.asks_public
          : category(d) === filter) &&
      matches(text, [d.title, d.content, source(d), ...(d.words ?? [])]),
  ).sort((a, b) => Number(a.kind === "archive") - Number(b.kind === "archive"));
  const row = list.find((d) => d.id === chosen) ?? list[0];
  const mobileDetail = !!row && !directory;
  const used = !!row && inProfile(row);
  const asking = data.filter((d) => d.asks_public);
  const settings = useQuery({
    queryKey: ["personalSettings"],
    queryFn: api.settings,
    retry: false,
    gcTime: 0,
    enabled: used,
  });
  const profile = useMutation({
    mutationFn: (d: KnowledgeEntry) =>
      api.reviewPreference({
        id: d.id,
        revision: d.revision,
        expected: patrol.data?.review_version ?? 0,
        action: inProfile(d) ? "revoke" : "accept",
      }),
    onSuccess: (state) => qc.setQueryData(["knowledgePatrol"], state),
    onError: () => void patrol.refetch(),
  });
  const publish = useMutation({
    mutationFn: ({ entry, action }: { entry: KnowledgeEntry; action: "publish" | "keep" }) =>
      api.changeKnowledge({ id: entry.id, revision: entry.revision, content: "", action }),
    onSuccess: (rows, { entry, action }) => {
      qc.setQueryData(["knowledge"], rows);
      choose(entry.id);
      setNotice(action === "publish" ? t`已设为可对外，群里问到时 Alex 可以用它` : entry.asks_public ? t`仍是私密，只有你查得到` : t`已改回私密，只有你查得到`);
    },
    onError: () => void query.refetch(),
  });
  function reset(category = t`全部`) {
    choose("");
    setDirectory(false);
    setFilter(category);
    setText("");
    setNotice("");
  }
  const change = useMutation({
    mutationFn: async () => {
      if (edit === "add") {
        await api.addMemory(title.trim(), body.trim());
        return api.knowledge();
      }
      if (!target) throw new Error(t`未选择记录`);
      return api.changeKnowledge({
        id: target.id,
        revision: target.revision,
        content: edit === "correct" ? body.trim() : "",
        action: edit,
        confirm: edit === "purge" ? confirmation : undefined,
        valid_until:
          edit === "correct"
            ? until
              ? new Date(until + "T23:59:59").toISOString()
              : ""
            : undefined,
      });
    },
    onSuccess: (rows) => {
      qc.setQueryData(["knowledge"], rows);
      void qc.invalidateQueries({ queryKey: ["ownerMemories"] });
      setOpen(false);
      reset(edit === "forget" ? t`回收区` : t`全部`);
      if (edit === "add") {
        const added = rows.find(
          (x) => !data.some((d) => d.id === x.id) && x.title === title.trim(),
        );
        if (added) choose(added.id);
      } else if (target) {
        const id =
          edit === "correct"
            ? rows.find((v) => v.id === target.id)?.replaced_by
            : target.id;
        if (id) choose(id);
      }
      setNotice(
        {
          add: t`记忆已保存`,
          forget: t`已停止引用，24 小时内可撤销`,
          restore: t`已恢复原记录`,
          purge: t`已清理回收区里的这一条和它的旧版本，也搜不到了。原对话和已有备份没有动。`,
          correct: t`已纠正，旧版仅供追溯`,
        }[edit],
      );
    },
  });
  function start(action: Edit, selected = row) {
    setEdit(action);
    setConfirmation("");
    const stamp = selected?.valid_until ? new Date(selected.valid_until) : null;
    setUntil(
      stamp
        ? new Date(stamp.getTime() - stamp.getTimezoneOffset() * 60000)
            .toISOString()
            .slice(0, 10)
        : "",
    );
    setTarget(action === "add" ? undefined : selected);
    setBody(action === "correct" ? selected.content : "");
    setTitle("");
    change.reset();
    setOpen(true);
  }
  const editing = edit === "add" || edit === "correct";
  return (
    <div className="graphite-page preferences-page knowledge-page flex min-h-0 min-w-0 flex-1 flex-col">
      <PageHead path="/knowledge">
        {query.data && (
          <>
            {!!row && (
              <span className="md:hidden">
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => setDirectory(!directory)}
                >
                  {directory ? t`返回正文` : t({ message: "目录", context: "文章" })}
                </Button>
              </span>
            )}
            <Button
              size="sm"
              icon={<Plus size={15} />}
              onClick={() => start("add")}
            >{t`新建页面`}</Button>
          </>
        )}
      </PageHead>
      <div className="min-h-0 flex-1 overflow-auto">
        <div className="workspace wiki-view">
          {query.data && <ConversationKnowledge />}
          {query.data && <PersonalKnowledge />}
          {query.data && (
            <KnowledgePatrol
              onRewrite={(d) => start("correct", d)}
              entries={data}
              onConflict={(title) => {
                reset(t`记忆`);
                setDirectory(true);
                setText(title);
              }}
            />
          )}
          {asking.length > 0 && !row?.asks_public && (
            <div className="mb-4 flex flex-wrap items-center gap-2 rounded-xl border border-[var(--hairline)] p-4 text-[13px]">
              <span className="min-w-0 flex-1">{t`有 ${asking.length} 条 Alex 想设为可对外，等你确认。`}</span>
              <Button
                size="sm"
                variant="secondary"
                onClick={() => {
                  reset();
                  choose(asking[0].id);
                }}
              >{t`去看看`}</Button>
            </div>
          )}
          {notice && (
            <p role="status" className="wiki-toast">
              {notice}
            </p>
          )}
          {isUnread(query) ? (
            <Unread of={query} />
          ) : !query.data ? (
            <p>{t`正在加载知识库…`}</p>
          ) : (
            <div className="wiki-grid">
              <section
                className={
                  "wiki-tree " + (mobileDetail ? "hidden md:block" : "")
                }
                aria-label={t`知识目录`}
              >
                <TextField
                  className="work-search"
                  prefix={<Search size={16} aria-hidden />}
                  aria-label={t`搜索知识`}
                  type="search"
                  clearable
                  labels={{ clear: t`清除搜索` }}
                  value={text}
                  placeholder={t`写它的名字或症状，可以写几个词`}
                  onChange={(e) => {
                    setText(e.target.value);
                    choose("");
                  }}
                />
                <div className="work-filters flex-wrap py-3">
                  {[t`全部`, t`待核实`, t`回收区`].map((k) => (
                    <Button
                      key={k}
                      size="sm"
                      variant="ghost"
                      aria-pressed={filter === k}
                      onClick={() => {
                        reset(k);
                        setDirectory(true);
                      }}
                    >
                      {k}
                    </Button>
                  ))}
                </div>
                {filters
                  .filter((k) => ![t`全部`, t`待核实`].includes(k))
                  .map((k) => {
                    const rows = list.filter((r) => category(r) === k);
                    if (!rows.length) return null;
                    return (
                      <details open key={k} className="tree-group">
                        <summary>
                          {k}　{rows.length}
                        </summary>
                        {rows.map((d) => (
                          <button
                            key={d.id}
                            className="tree-entry"
                            aria-current={d.id === row?.id ? "page" : undefined}
                            onClick={() => {
                              choose(d.id);
                              setDirectory(false);
                            }}
                          >
                            <FileText size={14} />
                            <span>
                              {d.title}
                              {d.kind === "archive" && d.status === "active" && <small className="ml-2 text-[var(--ink-3)]">{t`已完结`}</small>}
                              {d.status === "expired" && (
                                <span className="block text-[var(--attention-fg)]">{t`已过期`}</span>
                              )}
                              {d.asks_public && (
                                <span className="block text-[var(--attention-fg)]">{t`等你确认能不能对外`}</span>
                              )}
                            </span>
                          </button>
                        ))}
                      </details>
                    );
                  })}
                {!list.length && (
                  <p className="py-5 text-[13px] text-[var(--ink-2)]">
                    {text
                      ? t`未找到匹配内容`
                      : filter === t`回收区`
                        ? t`暂无可恢复的记录`
                        : filter === t`待核实`
                          ? t`没有待核实的记录`
                          : t`目录中暂无页面`}
                  </p>
                )}
              </section>
              {!row && !text && filter === t`全部` && (
                <div className="text-center py-14 px-3">
                  <BookOpen
                    size={42}
                    className="mx-auto mb-5 text-[var(--working-fg)]"
                  />
                  <h2 className="text-xl font-semibold">{t`创建第一篇知识页面`}</h2>
                  <p className="text-[var(--ink-2)] my-4">{t`保存项目约定、日常流程或参考资料。你的称呼和偏好在个人档案中单独管理。`}</p>
                  <Button
                    onClick={() => {
                      start("add");
                      setTitle(t`发布检查清单`);
                      setBody(
                        t`## 发布前\n\n- 完成回归测试\n- 核对版本\n\n## 发布后\n\n验证服务状态并记录入口。`,
                      );
                    }}
                    variant="secondary"
                  >{t`用检查清单模板开始`}</Button>
                </div>
              )}
              {row && (
                <section
                  className={
                    "wiki-paper " + (directory ? "hidden md:block" : "")
                  }
                  data-wiki-article
                >
                  <div className="flex flex-wrap gap-2 items-center text-[13px] text-[var(--ink-2)]">{t`知识库`}{" "}<ChevronRight size={14} />
                    {category(row)}
                  </div>
                  <h2>{row.title}</h2>
                  <div className="flex flex-wrap items-center gap-3 pb-4 border-b border-[var(--hairline)]">
                    <span
                      className="ws-state"
                      data-status={
                        row.status === "active" ? "completed" : "needs_review"
                      }
                    >
                      {row.expires
                        ? t`已停止引用`
                        : row.status === "expired"
                          ? t`待核实`
                          : row.kind === "archive" ? t`已完结` : t`正在使用`}
                    </span>
                    <span className={muted}>
                      {source(row)} ·{" "}
                      {new Date(row.updated).toLocaleDateString(locale)}
                    </span>
                    <span className={muted}>{t`版本 ${historyOf(row, data).length + 1}`}
                    </span>
                    <span className={muted}>
                      {row.expires
                        ? t`已停止引用`
                        : ([t`可对外`, t`内部`, t`私密`][row.visibility] ??
                          t`私密`)}
                    </span>
                  </div>
                  {!!row.words?.length && !row.expires && (
                    <p className={muted + " pt-3 [overflow-wrap:anywhere]"} data-knowledge-words>
                      {t`搜索词 · ${row.words.join("、")}`}
                    </p>
                  )}
                  <ArchiveLinks entry={row} />
                  {row.valid_until && (
                    <p className={muted}>
                      {row.status === "expired"
                        ? t`有效期已过，不再使用。请核实后更新`
                        : t`有效至`}{" "}
                      · {new Date(row.valid_until).toLocaleString(locale)}
                    </p>
                  )}
                  {row.expires ? (
                    <>
                      <p className={muted}>{t`可恢复至 ${new Date(row.expires).toLocaleString(locale)}`}
                      </p>
                      <Button size="sm" onClick={() => start("restore")}>{t`撤销忘记`}</Button>
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => start("purge")}
                      >{t`彻底清理`}</Button>
                    </>
                  ) : (
                    <>
                      {row.asks_public && (
                        <div
                          role="group"
                          aria-label={t`能不能对外`}
                          className="my-4 rounded-xl border border-[var(--hairline)] p-4 text-[13px]"
                        >
                          <p>{t`Alex 想把这一条设为可对外。同意以后，群里的同事问到时，它可以拿这段内容回答。现在只有你查得到。`}</p>
                          {publish.isError && publish.variables.entry.id === row.id && (
                            <p role="alert" className="mt-2 text-[var(--danger-fg)]">
                              {publish.error.message}
                            </p>
                          )}
                          <div className="mt-3 flex flex-wrap gap-2">
                            <Button
                              size="sm"
                              disabled={publish.isPending}
                              onClick={() => publish.mutate({ entry: row, action: "publish" })}
                            >{t`同意对外`}</Button>
                            <Button
                              size="sm"
                              variant="secondary"
                              disabled={publish.isPending}
                              onClick={() => publish.mutate({ entry: row, action: "keep" })}
                            >{t`保持私密`}</Button>
                          </div>
                        </div>
                      )}
                      {row.status === "active" && row.visibility === 0 && (
                        <div
                          className="my-4 flex flex-wrap items-center gap-x-3 gap-y-2 text-[13px] text-[var(--ink-2)]"
                        >
                          <span>{t`群里的同事问到时，Alex 可以拿这一条回答。`}</span>
                          <Button
                            size="sm"
                            variant="secondary"
                            disabled={publish.isPending}
                            onClick={() => publish.mutate({ entry: row, action: "keep" })}
                          >{t`改回私密`}</Button>
                          {publish.isError && publish.variables.entry.id === row.id && (
                            <p role="alert" className="m-0 w-full text-[var(--danger-fg)]">{publish.error.message}</p>
                          )}
                        </div>
                      )}
                      <div className="wiki-body">
                        <ReactMarkdown
                          remarkPlugins={[remarkGfm]}
                          components={{
                            img: ({ alt }) => <span>{alt}</span>,
                            a: ({ href, children }) =>
                              href && /^(https?:\/\/|#|\/(?!\/))/.test(href) ? (
                                <a href={href} target="_blank" rel="noreferrer">
                                  {children}
                                </a>
                              ) : (
                                <span>{children}</span>
                              ),
                            h1: ({ children }) => <h3>{children}</h3>,
                            h2: ({ children }) => <h3>{children}</h3>,
                          }}
                        >
                          {row.content}
                        </ReactMarkdown>
                      </div>
                      {used && settings.data && (
                        <p className={muted + " mb-3"}>
                          {settings.data.on ? (
                            t`已放进我的画像，本人对话会带上它。`
                          ) : (
                            <>
                              {t`已放进我的画像。个人档案关着，打开「对我生效」才用得上。`}{" "}
                              <Link
                                className="underline underline-offset-4"
                                href="/settings?section=scope"
                              >{t`去打开`}</Link>
                            </>
                          )}
                        </p>
                      )}
                      {profile.isError && profile.variables.id === row.id && (
                        <p role="alert" className="text-[13px] text-[var(--danger-fg)]">
                          {profile.error.message}
                        </p>
                      )}
                      {row.editable && (
                        <div className="flex flex-wrap gap-2">
                          <Button
                            size="sm"
                            variant="secondary"
                            onClick={() => start("correct")}
                          >{t`纠正`}</Button>
                          {row.source === "local-settings" &&
                            row.kind === "memory" &&
                            row.status === "active" &&
                            row.visibility === 2 &&
                            patrol.data && (
                              <Button
                                size="sm"
                                variant="secondary"
                                disabled={profile.isPending}
                                onClick={() => profile.mutate(row)}
                              >
                                {used ? t`移出我的画像` : t`放进我的画像`}
                              </Button>
                            )}
                          <Button
                            size="sm"
                            variant="ghost"
                            className="text-[var(--danger-fg)]"
                            onClick={() => start("forget")}
                          >{t`忘记`}</Button>
                        </div>
                      )}
                      {row.links?.map((l) => {
                        const match = data.find(
                          (d) => d.status === "active" && d.id === l.target,
                        );
                        return (
                          match && (
                            <Button
                              key={l.rel + ":" + l.target}
                              size="sm"
                              variant="ghost"
                              onClick={() => {
                                reset();
                                choose(match.id);
                              }}
                            >{t`关联 · ${match.title}`}
                            </Button>
                          )
                        );
                      })}
                      <details
                        className="mt-5 border-t border-[var(--hairline)] pt-3 text-[13px]"
                        key={row.id}
                      >
                        <summary className="cursor-pointer">{t`查看来源与变更历史`}</summary>
                        <p>{t`当前版本 · ${source(row)} · ${new Date(row.updated).toLocaleString(locale)}`}
                        </p>
                        {historyOf(row, data).map((d) => (
                          <div
                            className="mt-3 rounded-lg bg-[var(--fill)] p-3"
                            key={d.id}
                          >
                            <small className={muted}>{t`已替代 · ${source(d)} · ${new Date(d.updated).toLocaleString(locale)}`}
                            </small>
                            <p className="whitespace-pre-wrap">{d.content}</p>
                          </div>
                        ))}
                      </details>
                    </>
                  )}
                </section>
              )}
            </div>
          )}
        </div>
      </div>
      <Dialog
        open={open}
        onOpenChange={(o) => {
          if (!change.isPending) setOpen(o);
        }}
        title={titles[edit]}
        closeLabel={t`关闭`}
        description={
          edit === "purge"
            ? t`不可撤销。这一条和它的旧版本都会清掉，之后也搜不到。原对话和已有备份里可能还有。`
            : edit === "forget"
              ? t`Alex 马上不再用它，下一轮也不带着旧内容。旧版本一起忘记。原对话记录保留，24 小时内可以撤销，之后自动清掉。`
              : edit === "correct"
                ? t`保留旧版本供追溯。原有可见范围不变。`
                : edit === "restore"
                  ? t`按原可见范围恢复到知识库。`
                  : t`默认仅本人可见，请勿填写凭据。`
        }
        footer={
          <div className="flex gap-2 justify-end">
            <Button
              disabled={change.isPending}
              variant="secondary"
              onClick={() => setOpen(false)}
            >{t`取消`}</Button>
            <Button
              disabled={
                change.isPending ||
                (editing && !body.trim()) ||
                (edit === "add" && !title.trim()) ||
                (edit === "purge" && confirmation !== t`彻底清理`)
              }
              variant={
                edit === "forget" || edit === "purge"
                  ? "destructive"
                  : "primary"
              }
              onClick={() => change.mutate()}
            >
              {actions[edit]}
            </Button>
          </div>
        }
      >
        {edit === "add" ? (
          <TextField
            label={t`标题`}
            maxLength={100}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
          />
        ) : (
          <p>{target?.title}</p>
        )}
        {editing && (
          <TextArea
            label={t`知识内容`}
            value={body}
            minRows={5}
            maxRows={14}
            maxLength={edit === "add" ? 2000 : 12000}
            onChange={(e) => setBody(e.target.value)}
          />
        )}
        {edit === "purge" && (
          <TextField
            label={t`输入「彻底清理」确认`}
            value={confirmation}
            onChange={(e) => setConfirmation(e.target.value)}
          />
        )}
        {edit === "correct" && (
          <label className="mt-3 block text-sm">{t`有效至（留空为长期有效）`}<input
              aria-label={t`有效至`}
              type="date"
              value={until}
              className="mt-1 block rounded border border-[var(--border)] bg-transparent p-2"
              onChange={(e) => setUntil(e.target.value)}
            />
          </label>
        )}
        {change.isError && (
          <p role="alert" className="text-[var(--danger-fg)]">
            {change.error.message}
          </p>
        )}
      </Dialog>
    </div>
  );
}
