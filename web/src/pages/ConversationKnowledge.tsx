import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { t } from "@lingui/core/macro";
import { Link } from "wouter";
import { BookMarked } from "lucide-react";
import { reqJSON, webHeaders } from "@/api/client";
import { matches } from "@/lib/matches";
import { Switch } from "@/components/affect/switch-clean";
import { Button } from "@/components/affect/button-clean";
import { locale } from "@/i18n";

type Point = {
  ID: string;
  Revision: string;
  State: string;
  Kind: string;
  Text: string;
  Quote: string;
  Words: string[] | null;
  Original: string;
  Local: boolean;
  Project: string;
  Title: string;
  Subject: string;
  At: string;
  Used: string;
  Previous: string;
  Message: string;
  Thread: string;
  Product: string;
};
type Config = { Paused: boolean; Hide: boolean; Limit: number };
type Preview = {
  Project: string;
  Count: number;
  Characters: number;
  Samples?: string[];
  Receipt: string;
};
type View = Config & {
  Shared: boolean;
  Model: string;
  Calls: number;
  Tokens: number;
  Pending: number;
  Failed: number;
  Done: number;
  Excluded: number;
  Points: Point[];
  Projects?: { ID: string; Name: string }[];
  Preview?: Preview;
};
const path = "/api/v1/settings/knowledge/learning";
const key = ["conversationKnowledge"];
const date = (at: string) => new Date(at).toLocaleString(locale);
const get = (body?: object) =>
  reqJSON<View>(path, {
    headers: webHeaders,
    cache: "no-store",
    method: body ? "POST" : "GET",
    body: body ? JSON.stringify(body) : undefined,
  });
const pending = (p: Point) => p.State === "review" || p.State === "conflict";
const field =
  "min-w-0 rounded-lg border border-[var(--hairline)] bg-transparent px-2 py-1.5";
const muted = "text-xs text-[var(--ink-3)]";

export function ConversationKnowledge() {
  const cache = useQueryClient();
  const [open, setOpen] = useState(false);
  const [term, setTerm] = useState("");
  const [filter, setFilter] = useState("current");
  const [project, setProject] = useState("");
  const [days, setDays] = useState(7);
  const [preview, setPreview] = useState<Preview>();
  const [edit, setEdit] = useState<Point>();
  const [forget, setForget] = useState("");
  const state = useQuery({
    queryKey: key,
    queryFn: () => get(),
    gcTime: 0,
    retry: false,
    refetchInterval: open ? 15000 : false,
  });
  const save = useMutation({
    mutationFn: (change: object) => get(change),
    onSuccess: (data) => {
      setPreview(data.Preview);
      setForget("");
      setEdit(undefined);
      cache.setQueryData(key, data);
    },
  });
  const v = state.data;
  const busy = save.isPending;
  const kind: Record<string, string> = {
    requirement: t`项目要求`,
    decision: t`决策`,
    concept: t`概念`,
    practice: t`做法`,
    pitfall: t`经验`,
    fact: t`事实`,
    question: t`未决问题`,
    preference: t`全局偏好`,
  };
  const status: Record<string, string> = {
    active: t`已采用`,
    review: t`待确认`,
    conflict: t`有冲突`,
    replaced: t`已替代`,
    merged: t`已合并`,
    dismissed: t`已忽略`,
  };
  const all = v?.Points ?? [];
  const review = all.filter(pending).length;
  const points = all.filter(
    (p) =>
      (filter === "all" ||
        (filter === "current" ? p.State === "active" : pending(p))) &&
      matches(term, [p.Text, p.Quote, p.Subject, p.Title, p.Project, kind[p.Kind], ...(p.Words ?? [])]),
  );
  const config = (partial: Partial<Config>) =>
    v &&
    save.mutate({
      Action: "settings",
      Config: { Paused: v.Paused, Hide: v.Hide, Limit: v.Limit, ...partial },
    });
  const change = (p: Point, Action: string) =>
    save.mutate({ Action, ID: p.ID, Revision: p.Revision });
  const archive = (Receipt = "") =>
    save.mutate({ Action: "history", Project: project, Days: days, Receipt });
  return (
    <details
      className="mb-3 min-w-0 rounded-xl border border-[var(--hairline)] p-4 text-[13px]"
      onToggle={(e) => setOpen(e.currentTarget.open)}
    >
      <summary className="cursor-pointer">
        <BookMarked size={16} className="mx-1 inline" />
        <strong>{t`从对话提取`}</strong>{" "}
        <span className={muted}>
          {!v
            ? state.isError
              ? t`暂时无法读取`
              : t`加载中…`
            : !v.Shared
              ? t`个人档案已关闭`
              : v.Paused
                ? t`已暂停`
                : !v.Model
                  ? t`等待可用模型`
                  : v.Calls >= v.Limit
                    ? t`已达今日上限`
                    : t`已采用 ${all.filter((p) => p.State === "active").length} 条 · 待处理 ${v.Pending} 条`}
        </span>
        {review > 0 && (
          <button
            className="ml-3 text-[var(--attention-fg)]"
            onClick={(e) => {
              e.preventDefault();
              setFilter("review");
              e.currentTarget.closest("details")!.open = true;
            }}
          >{t`${review} 条待确认`}</button>
        )}
      </summary>
      {(state.isError || save.isError) && (
        <p role="alert">{t`操作未完成，请刷新后再试。`}</p>
      )}
      {v && (
        <div className="mt-4 grid min-w-0 gap-3">
          <p>{t`读完你的新消息和成果登记，把以后还用得上的写成能单独看懂的条目，没有就不写。明确的要求在同项目的相关讨论里沿用，归属不明时只留在原话题。成果里的和全局偏好等你确认。`}</p>
          {!v.Model && (
            <p>{t`没有能写条目的模型。请在模型页给「便宜快速」配一个可用的。`}</p>
          )}
          <div className="flex flex-wrap items-center gap-2">
            <input
              className={field + " flex-1"}
              type="search"
              placeholder={t`写名字或症状，可以写几个词`}
              aria-label={t`搜索提取记录`}
              value={term}
              onChange={(e) => setTerm(e.target.value)}
            />
            <select
              className={field}
              aria-label={t`筛选提取记录`}
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
            >
              <option value="current">{t`已采用`}</option>
              <option value="review">{t`待确认`}</option>
              <option value="all">{t`全部记录`}</option>
            </select>
          </div>
          <div className="max-h-96 min-w-0 divide-y divide-[var(--hairline)] overflow-y-auto">
            {!points.length && (
              <p className={muted}>{t`当前没有匹配的提取记录`}</p>
            )}
            {points.map((p) => {
              const prev = all.find((o) => o.ID === p.Previous);
              return (
                <article className="py-3 [overflow-wrap:anywhere]" key={p.ID}>
                  <div className={muted}>
                    {kind[p.Kind]} ·{" "}
                    {p.Kind === "preference"
                      ? t`本人对话`
                      : p.Local
                        ? t`仅本话题`
                        : p.Project || t`仅本话题`}{" "}
                    · {status[p.State]} · {date(p.At)}
                  </div>
                  {p.Subject && (
                    <p className="mt-2 font-medium" data-learning-subject="">
                      {p.Subject}
                    </p>
                  )}
                  <p className="my-2 whitespace-pre-wrap">{p.Text}</p>
                  {p.Quote && (
                    <details className={muted}>
                      <summary className="cursor-pointer">{t`依据的原话`}</summary>
                      <p className="whitespace-pre-wrap">{p.Quote}</p>
                    </details>
                  )}
                  {p.Original && (
                    <p className={muted}>
                      {t`纠正前`} {p.Original}
                    </p>
                  )}
                  {edit?.ID === p.ID && (
                    <div className="mb-2 grid gap-2">
                      <textarea
                        className={field}
                        aria-label={t`纠正内容`}
                        maxLength={1200}
                        value={edit.Text}
                        onChange={(e) =>
                          setEdit({ ...edit, Text: e.target.value })
                        }
                      />
                      {p.Project && p.Kind !== "preference" && (
                        <label>
                          <input
                            type="checkbox"
                            checked={edit.Local}
                            onChange={(e) =>
                              setEdit({ ...edit, Local: e.target.checked })
                            }
                          />{" "}
                          {t`仅本话题`}
                        </label>
                      )}
                      <div className="flex gap-3">
                        <Button
                          size="sm"
                          disabled={busy || !edit.Text.trim()}
                          onClick={() =>
                            save.mutate({
                              Action: "correct",
                              ID: p.ID,
                              Revision: edit.Revision,
                              Text: edit.Text,
                              Local: edit.Local,
                            })
                          }
                        >{t`保存纠正`}</Button>
                        <button
                          onClick={() => setEdit(undefined)}
                        >{t`取消`}</button>
                      </div>
                    </div>
                  )}
                  {prev && (
                    <p className={muted}>
                      {t`关联条目`} {prev.Text}
                    </p>
                  )}
                  <div className="flex flex-wrap items-center gap-3">
                    <Link
                      className="text-[var(--working-fg)]"
                      href={
                        "/c/" +
                        encodeURIComponent(p.Thread) +
                        "?reply=" +
                        encodeURIComponent(p.Message)
                      }
                    >
                      {p.Product ? t`来源对话` : t`查看原话`}
                    </Link>
                    {p.Used && (
                      <span className={muted}>
                        {t`上次引用`} {date(p.Used)}
                      </span>
                    )}
                    {pending(p) && (
                      <>
                        <Button
                          size="sm"
                          disabled={busy}
                          onClick={() => change(p, "accept")}
                        >
                          {p.Kind === "preference"
                            ? t`确认为全局偏好`
                            : t`采用这条`}
                        </Button>
                        <Button
                          size="sm"
                          disabled={busy}
                          variant="secondary"
                          onClick={() => change(p, "dismiss")}
                        >{t`忽略这条`}</Button>
                      </>
                    )}
                    {p.State === "active" && edit?.ID !== p.ID && (
                      <button onClick={() => setEdit(p)}>{t`纠正`}</button>
                    )}
                    {forget === p.ID ? (
                      <>
                        <span>{t`一并忘记关联版本，原对话保留。`}</span>
                        <Button
                          size="sm"
                          disabled={busy}
                          onClick={() => change(p, "forget")}
                        >{t`确认忘记关联版本`}</Button>
                        <button onClick={() => setForget("")}>{t`取消`}</button>
                      </>
                    ) : (
                      <button onClick={() => setForget(p.ID)}>{t`忘记`}</button>
                    )}
                  </div>
                </article>
              );
            })}
          </div>
          <details>
            <summary className="cursor-pointer">{t`提取设置与用量`}</summary>
            <div className="mt-3 grid gap-3">
              <Switch
                label={t`自动提取新对话`}
                checked={!v.Paused}
                disabled={busy}
                onChange={(e) => config({ Paused: !e.target.checked })}
                description={t`暂停期间保留待处理记录，恢复后继续。`}
              />
              <Switch
                label={t`在相关对话中引用`}
                checked={!v.Hide}
                disabled={busy}
                onChange={(e) => config({ Hide: !e.target.checked })}
              />
              <label>
                {t`每日调用上限`}{" "}
                <select
                  className={field}
                  value={v.Limit}
                  disabled={busy}
                  onChange={(e) => config({ Limit: Number(e.target.value) })}
                >
                  {[30, 100, 300, 600, 1000, 2000].map((n) => (
                    <option key={n}>{n}</option>
                  ))}
                </select>
              </label>
              <p className={muted}>
                {t`由 ${v.Model} 书写，和给对话起名的是同一个。`}{" "}
                {t`今日调用 ${v.Calls} 次，累计 ${v.Tokens} token。已处理 ${v.Done} 条，已排除 ${v.Excluded} 条，待处理 ${v.Pending} 条，其中 ${v.Failed} 条将重试。`}
              </p>
            </div>
          </details>
          <details>
            <summary className="cursor-pointer">{t`预览历史对话`}</summary>
            <p className="my-2">{t`只预览指定项目中尚未处理的本人消息，每批最多 200 条。确认导入后才会调用模型，提取结果需审核。`}</p>
            <div className="flex flex-wrap items-center gap-2">
              <select
                aria-label={t`选择历史项目`}
                className={field}
                value={project}
                disabled={busy}
                onChange={(e) => {
                  setPreview(undefined);
                  setProject(e.target.value);
                }}
              >
                <option value="">{t`选择项目`}</option>
                {v.Projects?.map((p) => (
                  <option key={p.ID} value={p.ID}>
                    {p.Name}
                  </option>
                ))}
              </select>
              <select
                aria-label={t`历史天数`}
                className={field}
                value={days}
                disabled={busy}
                onChange={(e) => {
                  setPreview(undefined);
                  setDays(Number(e.target.value));
                }}
              >
                {[7, 30, 90].map((n) => (
                  <option key={n} value={n}>{t`近 ${n} 天`}</option>
                ))}
              </select>
              <Button
                size="sm"
                variant="secondary"
                disabled={!project || busy || !v.Shared}
                onClick={() => archive()}
              >{t`预览范围`}</Button>
            </div>
            {preview && (
              <div className="mt-3 grid gap-2 [overflow-wrap:anywhere]">
                <p>
                  {preview.Project} ·{" "}
                  {t`${preview.Count} 条消息，共 ${preview.Characters} 字`}
                </p>
                {preview.Samples?.map((s, i) => (
                  <p className={muted} key={i}>
                    {s}
                  </p>
                ))}
                {preview.Count > 0 && (
                  <Button
                    size="sm"
                    disabled={busy}
                    onClick={() => archive(preview.Receipt)}
                  >{t`确认导入本批`}</Button>
                )}
              </div>
            )}
          </details>
        </div>
      )}
    </details>
  );
}
