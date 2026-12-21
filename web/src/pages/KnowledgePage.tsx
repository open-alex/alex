import { KnowledgePatrol } from "./KnowledgePatrol";
import { useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import {
  BookOpen,
  ChevronLeft,
  ChevronRight,
  FileText,
  Plus,
  Search,
} from "lucide-react";
import { api, type KnowledgeEntry } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";

const muted = "text-[12px] text-[var(--ink-3)]";
const box =
  "min-w-0 rounded-xl border border-[var(--hairline)] bg-[var(--surface)] p-4";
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
  add: "添加记忆",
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
  const [edit, setEdit] = useState<Edit>("add");
  const [open, setOpen] = useState(false);
  const [until, setUntil] = useState("");
  const [confirmation, setConfirmation] = useState("");
  const [body, setBody] = useState("");
  const [title, setTitle] = useState("");
  const [target, setTarget] = useState<KnowledgeEntry>();
  const [notice, setNotice] = useState("");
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
  const mobileDetail = !!chosen && !!row;
  function reset(category = "全部") {
    choose("");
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
      if (target) {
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
      <header className="flex h-12 shrink-0 items-center gap-2 border-b border-[var(--hairline)] px-4">
        <BookOpen className="size-4" />
        <h1 className="m-0 text-sm font-semibold">知识库</h1>
        {query.data && (
          <div className="ml-auto">
            <Button
              size="sm"
              icon={<Plus className="size-4" />}
              onClick={() => start("add")}
            >
              添加记忆
            </Button>
          </div>
        )}
      </header>
      <div className="flex-1 overflow-auto px-4 py-5">
        <div className="mx-auto max-w-[1080px]">
          <p className={muted + " mb-4"}>
            主助理 · 本人管理。知识按来源和可见范围引用，历史版本仅供追溯。
          </p>
          {query.data && (
            <KnowledgePatrol
              onRewrite={(d)=>start("correct",d)}
              entries={data}
              onConflict={(title) => {
                reset("记忆");
                setText(title);
              }}
            />
          )}
          {notice && (
            <p role="status" className="mb-3 text-[13px]">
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
            <div className="grid min-w-0 items-start gap-4 md:grid-cols-[minmax(0,1.15fr)_minmax(0,1fr)]">
              <section
                className={box + (mobileDetail ? " hidden md:block" : "")}
              >
                <label className="flex items-center gap-2 rounded-lg border border-[var(--border)] px-3 py-2">
                  <Search className="size-4 shrink-0" />
                  <input
                    aria-label="搜索知识"
                    placeholder="搜索标题、内容或来源"
                    value={text}
                    onChange={(e) => {
                      setText(e.target.value);
                      choose("");
                    }}
                    className="min-w-0 flex-1 bg-transparent text-sm"
                  />
                </label>
                <div className="my-3 flex flex-wrap gap-1">
                  {filters.map((f) => (
                    <Button
                      key={f}
                      size="sm"
                      variant={filter === f ? "primary" : "ghost"}
                      onClick={() => reset(f)}
                    >
                      {f}
                    </Button>
                  ))}
                </div>
                {list.length === 0 && (
                  <div className={muted + " p-5 text-center"}>
                    {text
                      ? "没有匹配的记录"
                      : filter === "回收区"
                        ? "暂无可恢复的记录"
                        : "这里还没有记录"}
                  </div>
                )}
                {list.map((d) => (
                  <button
                    type="button"
                    key={d.id}
                    onClick={() => choose(d.id)}
                    className={
                      "flex w-full cursor-pointer items-center gap-3 rounded-lg border-0 px-3 py-4 text-left text-[var(--ink)] hover:bg-[var(--fill)] " +
                      (row === d ? "bg-[var(--fill)]" : "bg-transparent")
                    }
                  >
                    <FileText className="size-4 shrink-0" />
                    <div className="min-w-0 flex-1">
                      <strong className="block truncate text-[14px]">
                        {d.title}
                      </strong>
                      <span className={muted + " block truncate"}>
                        {d.status === "expired"
                          ? "有效期已过 · 待核实"
                          : category(d)}{" "}
                        ·{" "}
                        {d.expires
                          ? "可恢复至 " + new Date(d.expires).toLocaleString()
                          : source(d)}
                      </span>
                    </div>
                    <ChevronRight className="size-4 shrink-0" />
                  </button>
                ))}
              </section>
              {row && (
                <section
                  className={
                    box + " break-words " + (!chosen ? "hidden md:block" : "")
                  }
                >
                  <div className="mb-2 md:hidden">
                    <Button
                      size="sm"
                      variant="ghost"
                      icon={<ChevronLeft className="size-4" />}
                      onClick={() => choose("")}
                    >
                      返回列表
                    </Button>
                  </div>
                  <span className={muted}>
                    {category(row)} ·{" "}
                    {row.expires
                      ? "已停止引用"
                      : (["可对外", "内部", "私密"][row.visibility] ?? "私密")}
                  </span>
                  <h2 className="mt-2 text-lg font-semibold">{row.title}</h2>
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
                      <p className="my-4 whitespace-pre-wrap text-[14px] leading-7">
                        {row.content}
                      </p>
                      {row.editable && (
                        <div className="flex gap-2">
                          <Button size="sm" onClick={() => start("correct")}>
                            纠正
                          </Button>
                          <Button
                            size="sm"
                            variant="secondary"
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
