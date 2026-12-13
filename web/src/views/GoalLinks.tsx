import { useState } from "react";
import type { Goal, ProjectDTO, ThreadDTO } from "../api/client";

function date(value: number | undefined) {
  return value === undefined
    ? "未记录"
    : new Date(value).toLocaleString("zh-CN", {
        year: "numeric",
        month: "numeric",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
      });
}
export function goalDates(rows: Goal[]) {
  const starts = rows.map((x) => Date.parse(x.started || "")).filter(Number.isFinite);
  const updates = rows.map((x) => Date.parse(x.recorded)).filter(Number.isFinite);
  return (
    "开始 " +
    date(starts.length ? Math.min(...starts) : undefined) +
    " · 最近更新 " +
    date(updates.length ? Math.max(...updates) : undefined)
  );
}
export function GoalLinks({ rows, topic }: { rows: Goal[]; topic: (name: string) => void }) {
  const topics = [...new Set(rows.flatMap((x) => x.topics || []))];
  return (
    <div className="gw-links">
      <span>{goalDates(rows)}</span>
      {!topics.length ? (
        <span>0 个话题</span>
      ) : topics.length === 1 ? (
        <button title={topics[0]} type="button" onClick={() => topic(topics[0])}>
          1 个话题 · {topics[0]}
        </button>
      ) : (
        <details>
          <summary>{topics.length} 个话题</summary>
          {topics.map((t) => (
            <button key={t} type="button" onClick={() => topic(t)}>
              {t}
            </button>
          ))}
        </details>
      )}
    </div>
  );
}
function Choices({
  title,
  field,
  values,
  options,
}: {
  title: string;
  field: string;
  values: string[];
  options: { id: string; name: string }[];
}) {
  const [q, search] = useState("");
  const [ids, choose] = useState(new Set(values));
  const missing = values.filter((id) => !options.some((o) => o.id === id));
  const filtered = [
    ...missing.map((id,i)=>({id,name:"未在当前列表中找到的关联 "+(i+1)+" · 取消勾选可移除"})),
    ...options.filter((o) => o.name.toLowerCase().includes(q.toLowerCase().trim()))
  ];
  return (
    <details className="gw-choices">
      <summary>
        {title} · 已选 {ids.size}
      </summary>
      <input type="hidden" name={field + "-defined"} value="1" />
      {[...ids].map((id) => (
        <input type="hidden" key={id} name={field} value={id} />
      ))}
      <input
        type="search"
        aria-label={"搜索" + title}
        placeholder={"搜索" + title}
        value={q}
        onChange={(e) => search(e.target.value)}
      />
      <div>
        {missing.length > 0 && <small>有 {missing.length} 条关联不在当前列表。如已失效，请取消勾选。</small>}
        {filtered.map((o) => (
          <label key={o.id}>
            <input
              type="checkbox"
              checked={ids.has(o.id)}
              disabled={ids.size >= 64 && !ids.has(o.id)}
              onChange={(e) => {
                const next = new Set(ids);
                if (e.target.checked) next.add(o.id);
                else next.delete(o.id);
                choose(next);
              }}
            />
            {o.name}
          </label>
        ))}
        {!filtered.length && <small>没有可选记录</small>}
      </div>
    </details>
  );
}
export function GoalLinkEditor({
  goal,
  projects,
  threads,
}: {
  goal?: Goal;
  projects: ProjectDTO[] | undefined;
  threads: ThreadDTO[];
}) {
  return (
    <fieldset>
      <legend>关联范围（可选）</legend>
      <small>可跨项目跟进。关联只用于回顾，不会自动派工或授予仓库权限。</small>
      {projects ? (
        <Choices
          title="项目"
          field="project_ids"
          values={goal?.project_ids || []}
          options={projects.map((p) => ({ id: p.id, name: p.title || p.slug }))}
        />
      ) : (
        <small>项目清单不可用，已有项目关联不变。</small>
      )}
      <Choices
        title="相关讨论"
        field="related_threads"
        values={goal?.related_threads || []}
        options={threads
          .filter(
            (t) =>
              t.kind !== "main" &&
              !t.source_channel.startsWith("system:") &&
              t.source_channel !== "goal-import" &&
              !t.origin_mask_id,
          )
          .map((t) => ({ id: t.id, name: [t.topic, t.title].filter(Boolean).join(" · ") || "未命名讨论" }))}
      />
    </fieldset>
  );
}
