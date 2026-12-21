import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import "./library.css";
import { KnowledgePatrol } from "./KnowledgePatrol";
import { useState, useEffect } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { BookOpen, ChevronRight, FileText, Plus, Search } from "lucide-react";
import { api, type KnowledgeEntry } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";

const muted = "text-[12px] text-[var(--ink-3)]";
const filters = ["全部", "待核实", "记忆", "文档", "共享", "归档", "回收区"];
const category = (d: KnowledgeEntry) =>
  d.status === "forgotten"
    ? "回收区"
    : d.shared
      ? "共享"
      : d.kind === "memory"
        ? "记忆"
        : d.kind === "archive"
          ? "归档"
          : "文档";
const source = (d: KnowledgeEntry) =>
  d.source === "local-settings"
    ? "本人录入"
    : d.source === "owner-confirmed"
      ? "本人确认"
      : d.source || "未记录来源";
const titles = {
  add: "新建页面",
  correct: "纠正知识",
  forget: "忘记这条记录？",
  restore: "撤销忘记？",
  purge: "彻底清理回收区记录？",
};
const actions = {
  add: "保存记忆",
  correct: "保存纠正",
  forget: "确认忘记",
  restore: "确认恢复",
  purge: "确认彻底清理",
};
type Edit = keyof typeof titles;
function historyOf(row: KnowledgeEntry, list: KnowledgeEntry[]) {
  const out: KnowledgeEntry[] = [];
  const seen = new Set([row.id]);
  let current = row;
  for (;;) {
    const prev = list.find(
      (d) => d.replaced_by === current.id && d.status === "superseded",
    );
    if (!prev || seen.has(prev.id)) return out;
    seen.add(prev.id);
    out.push(prev);
    current = prev;
  }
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
  const [filter, setFilter] = useState("全部");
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
  const list = data.filter(
    (d) =>
      d.status !== "superseded" &&
      (filter === "全部"
        ? d.status !== "forgotten"
        : filter === "待核实"
          ? d.status === "expired"
          : category(d) === filter) &&
      [d.title, d.content, source(d)]
        .join(" ")
        .toLowerCase()
        .includes(text.trim().toLowerCase()),
  );
  const row = list.find((d) => d.id === chosen) ?? list[0];
  const mobileDetail = !!row && !directory;
  function reset(category = "全部") {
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
      if (!target) throw new Error("未选择记录");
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
      reset(edit === "forget" ? "回收区" : "全部");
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
          add: "记忆已保存",
          forget: "已停止引用，24 小时内可撤销",
          restore: "已恢复原记录",
          purge: "已清理回收区正文和索引。原始对话、其他版本和已有备份未改动。",
          correct: "已纠正，旧版仅供追溯",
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
    <div className="flex min-h-0 min-w-0 flex-1 flex-col">
      <div className="flex-1 overflow-auto">
        <div className="workspace wiki-view">
          <div className="ws-title">
            <h1>知识库</h1>
            {query.data && (
              <div className="flex flex-wrap gap-2">
                {!!row && (
                  <span className="md:hidden">
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => setDirectory(!directory)}
                    >
                      {directory ? "返回正文" : "目录"}
                    </Button>
                  </span>
                )}
                <Button
                  size="sm"
                  icon={<Plus size={15} />}
                  onClick={() => start("add")}
                >
                  新建页面
                </Button>
              </div>
            )}
          </div>
          {query.data && (
            <KnowledgePatrol
              onRewrite={(d) => start("correct", d)}
              entries={data}
              onConflict={(title) => {
                reset("记忆");
                setDirectory(true);
                setText(title);
              }}
            />
          )}
          {notice && (
            <p role="status" className="wiki-toast">
              {notice}
            </p>
          )}
          {query.isError ? (
            <div role="alert">
              {query.error.message}{" "}
              <Button variant="secondary" onClick={() => void query.refetch()}>
                重试
              </Button>
            </div>
          ) : !query.data ? (
            <p>正在加载知识库…</p>
          ) : (
            <div className="wiki-grid">
              <section
                className={
                  "wiki-tree " + (mobileDetail ? "hidden md:block" : "")
                }
                aria-label="知识目录"
              >
                <div className="flex gap-2 items-center rounded-lg border border-[var(--border)] py-2 px-3">
                  <Search size={16} />
                  <input
                    aria-label="搜索知识"
                    className="min-w-0 w-full text-[13px] bg-transparent"
                    type="search"
                    value={text}
                    placeholder="搜索知识库"
                    onChange={(e) => {
                      setText(e.target.value);
                      choose("");
                    }}
                  />
                </div>
                <div className="flex gap-2 py-3 flex-wrap">
                  {["全部", "待核实", "回收区"].map((k) => (
                    <button
                      key={k}
                      className="px-2 py-1.5 text-[13px] rounded-lg cursor-pointer aria-pressed:bg-[var(--fill-strong)]"
                      aria-pressed={filter === k}
                      onClick={() => {
                        reset(k);
                        setDirectory(true);
                      }}
                    >
                      {k}
                    </button>
                  ))}
                </div>
                {filters
                  .filter((k) => !["全部", "待核实"].includes(k))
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
                              {d.status === "expired" && (
                                <span className="block text-[var(--attention-fg)]">
                                  已过期
                                </span>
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
                      ? "未找到匹配内容"
                      : filter === "回收区"
                        ? "暂无可恢复的记录"
                        : filter === "待核实"
                          ? "没有待核实的记录"
                          : "目录中暂无页面"}
                  </p>
                )}
              </section>
              {!row && !text && filter === "全部" && (
                <div className="text-center py-14 px-3">
                  <BookOpen
                    size={42}
                    className="mx-auto mb-5 text-[var(--working-fg)]"
                  />
                  <h2 className="text-xl font-semibold">创建第一篇知识页面</h2>
                  <p className="text-[var(--ink-2)] my-4">
                    保存项目约定、日常流程或参考资料。你的称呼和偏好在个人档案中单独管理。
                  </p>
                  <Button
                    onClick={() => {
                      start("add");
                      setTitle("发布检查清单");
                      setBody(
                        "## 发布前\n\n- 完成回归测试\n- 核对版本\n\n## 发布后\n\n验证服务状态并记录入口。",
                      );
                    }}
                    variant="secondary"
                  >
                    用检查清单模板开始
                  </Button>
                </div>
              )}
              {row && (
                <section
                  className={
                    "wiki-paper " + (directory ? "hidden md:block" : "")
                  }
                  data-wiki-article
                >
                  <div className="flex flex-wrap gap-2 items-center text-[13px] text-[var(--ink-2)]">
                    知识库 <ChevronRight size={14} />
                    {category(row)}
                  </div>
                  <h2>{row.title}</h2>
                  <div className="flex flex-wrap items-center gap-3 pb-4 border-b border-[var(--hairline)]">
                    <span
                      className="ws-state"
                      data-status={
                        row.status === "active" ? "已完成" : "待核对"
                      }
                    >
                      {row.expires
                        ? "已停止引用"
                        : row.status === "expired"
                          ? "待核实"
                          : "正在使用"}
                    </span>
                    <span className={muted}>
                      {source(row)} ·{" "}
                      {new Date(row.updated).toLocaleDateString()}
                    </span>
                    <span className={muted}>
                      版本 {historyOf(row, data).length + 1}
                    </span>
                    <span className={muted}>
                      {row.expires
                        ? "已停止引用"
                        : (["可对外", "内部", "私密"][row.visibility] ??
                          "私密")}
                    </span>
                  </div>
                  {row.valid_until && (
                    <p className={muted}>
                      {row.status === "expired"
                        ? "有效期已过，停止召回。请核实后更新"
                        : "有效至"}{" "}
                      · {new Date(row.valid_until).toLocaleString()}
                    </p>
                  )}
                  {row.expires ? (
                    <>
                      <p className={muted}>
                        可恢复至 {new Date(row.expires).toLocaleString()}
                      </p>
                      <Button size="sm" onClick={() => start("restore")}>
                        撤销忘记
                      </Button>
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => start("purge")}
                      >
                        彻底清理
                      </Button>
                    </>
                  ) : (
                    <>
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
                      {row.editable && (
                        <div className="flex gap-2">
                          <Button
                            size="sm"
                            variant="secondary"
                            onClick={() => start("correct")}
                          >
                            纠正
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            className="text-[var(--danger-fg)]"
                            onClick={() => start("forget")}
                          >
                            忘记
                          </Button>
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
                            >
                              关联 · {match.title}
                            </Button>
                          )
                        );
                      })}
                      <details
                        className="mt-5 border-t border-[var(--hairline)] pt-3 text-[13px]"
                        key={row.id}
                      >
                        <summary className="cursor-pointer">
                          查看来源与变更历史
                        </summary>
                        <p>
                          当前版本 · {source(row)} ·{" "}
                          {new Date(row.updated).toLocaleString()}
                        </p>
                        {historyOf(row, data).map((d) => (
                          <div
                            className="mt-3 rounded-lg bg-[var(--fill)] p-3"
                            key={d.id}
                          >
                            <small className={muted}>
                              已替代 · {source(d)} ·{" "}
                              {new Date(d.updated).toLocaleString()}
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
        closeLabel="关闭"
        description={
          edit === "purge"
            ? "不可撤销。仅清理此版本在回收区的正文和索引。原对话、其他版本及已有备份可能仍有内容。"
            : edit === "forget"
              ? "立即停止检索。原对话记录保留，下一轮切换新的执行器上下文。24 小时内可以撤销。"
              : edit === "correct"
                ? "保留旧版本供追溯。原有可见范围不变。"
                : edit === "restore"
                  ? "按原可见范围恢复到知识库。"
                  : "默认仅本人可见，请勿填写凭据。"
        }
        footer={
          <div className="flex gap-2 justify-end">
            <Button
              disabled={change.isPending}
              variant="secondary"
              onClick={() => setOpen(false)}
            >
              取消
            </Button>
            <Button
              disabled={
                change.isPending ||
                (editing && !body.trim()) ||
                (edit === "add" && !title.trim()) ||
                (edit === "purge" && confirmation !== "彻底清理")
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
            label="标题"
            maxLength={100}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
          />
        ) : (
          <p>{target?.title}</p>
        )}
        {editing && (
          <TextArea
            label="知识内容"
            value={body}
            minRows={5}
            maxRows={14}
            maxLength={edit === "add" ? 2000 : 12000}
            onChange={(e) => setBody(e.target.value)}
          />
        )}
        {edit === "purge" && (
          <TextField
            label="输入「彻底清理」确认"
            value={confirmation}
            onChange={(e) => setConfirmation(e.target.value)}
          />
        )}
        {edit === "correct" && (
          <label className="mt-3 block text-sm">
            有效至（留空为长期有效）
            <input
              aria-label="有效至"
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
