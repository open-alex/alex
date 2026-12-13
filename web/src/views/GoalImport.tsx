import { useEffect, useState } from "react";
import {
  api,
  ApiError,
  type Goal,
  type GoalChange,
  type InputAttachmentDTO,
  type SendThreadTurnRequest,
} from "../api/client";
import {
  candidates,
  duplicate,
  extractPrompt,
  compareImport,
  adoptFields,
  type ImportDifference,
} from "./goalCandidates";
import "./goals.css";

type Props = {
  space: string;
  initial?: string;
  attachments?: InputAttachmentDTO[];
  dispatch?: Pick<
    SendThreadTurnRequest,
    "harness_instance_id" | "model" | "preferred_node_id" | "reasoning_effort"
  >;
  close: () => void;
  saved: () => void;
};
export default function GoalImport({
  space,
  initial = "",
  attachments = [],
  dispatch,
  close,
  saved,
}: Props) {
  const [body, edit] = useState(initial),
    [file, choose] = useState<File>(),
    [url, preview] = useState("");
  const [job, track] = useState(""),
    [error, fail] = useState(""),
    [busy, lock] = useState(false);
  const [rows, show] = useState<GoalChange[]>([]),
    [goals, list] = useState<Goal[]>([]);
  const [existing, setExisting] = useState(attachments),
    [checked, check] = useState<number[]>([]);
  const [adoptions, chooseFields] = useState<
    Record<number, ImportDifference["field"][]>
  >({});
  const [batch, setBatch] = useState(() => crypto.randomUUID());
  const [resume, restore] = useState<{ id: string; title: string }[]>([]),
    [fix, correct] = useState("");
  useEffect(() => {
    if (!file) {
      preview("");
      return;
    }
    const src = URL.createObjectURL(file);
    preview(src);
    return () => URL.revokeObjectURL(src);
  }, [file]);
  useEffect(() => {
    let live = true;
    api
      .threadCatalog(space)
      .then((ts) => {
        if (live)
          restore(
            ts
              .filter(
                (t) =>
                  t.source_channel === "goal-import" && t.space_id === space,
              )
              .map((t) => ({ id: t.id, title: t.title || "未命名导入" })),
          );
      })
      .catch((e) => {
        if (live) fail(String(e));
      });
    return () => {
      live = false;
    };
  }, [space]);
  function image(f?: File) {
    if (!f) return;
    if (!/^image\/(png|jpeg|webp)$/.test(f.type) || f.size > 8 * 1024 * 1024) {
      fail("请选择不超过 8 MB 的 PNG、JPEG 或 WebP");
      return;
    }
    fail("");
    choose(f);
  }
  async function extract() {
    lock(true);
    fail("");
    try {
      let material = body;
      const links = body.match(/https?:\/\/[^\s，。]+/gi) || [];
      if (links[0]) {
        const link = new URL(links[0]);
        const thread = link.searchParams.get("t");
        if (
          links.length !== 1 ||
          link.origin !== window.location.origin ||
          link.username ||
          link.password ||
          link.pathname !== window.location.pathname ||
          !thread ||
          !/^[-A-Za-z0-9_]+$/.test(thread)
        )
          throw Error(
            "当前只支持本空间 Alex 话题链接，不会访问外部地址。请粘贴获准查看的原文或截图。",
          );
        const catalog = await api.threadCatalog(space);
        if (
          !catalog.some(
            (t) => t.id === thread && t.space_id === space && t.topic,
          )
        )
          throw Error("当前空间未找到可访问的话题，请改用共享原文。");
        const shared = await api.topicEntries(thread);
        if (!shared.length) throw Error("没有可读取的共享记录。");
        material = JSON.stringify({
          source: thread,
          entries: shared.map((e) => ({
            id: e.id,
            thread: e.thread_id,
            body: e.body,
            kind: e.kind,
          })),
        });
      }
      if (existing.some((a) => a.kind !== "image"))
        throw Error("仅支持图片或文字");
      const atts = [...existing];
      if (file) atts.push(await api.uploadAttachment(space, file));
      const t = await api.createThread({
        space_id: space,
        title: "目标导入 · " + new Date().toLocaleString(),
        source_channel: "goal-import",
      });
      const result = await api.sendThreadTurn(t.id, {
        ...dispatch,
        readonly: true,
        prompt: extractPrompt + JSON.stringify(material),
        attachments: atts,
      });
      if (result.run?.harness_instance_id === "mock")
        throw Error("没有可用的授权 Agent，未生成候选");
      track(t.id);
    } catch (e) {
      fail(String(e));
    } finally {
      lock(false);
    }
  }
  useEffect(() => {
    if (!job) return;
    let live = true,
      timer: number | undefined;
    const read = async () => {
      try {
        const result = await api.getThreadDetail(job);
        if (!live) return;
        if (
          result.thread.space_id !== space ||
          result.thread.source_channel !== "goal-import"
        )
          throw Error("来源不属于当前空间");
        const turn = result.turns.at(-1);
        if (
          !turn ||
          turn.status === "failed" ||
          turn.status === "canceled" ||
          result.runs.some((r) => r.harness_instance_id === "mock")
        )
          throw Error("读取失败，请检查授权 Agent 和视觉能力，或改用文字");
        if (turn.status === "running") {
          timer = window.setTimeout(read, 2500);
          return;
        }
        const items = candidates(turn.assistant_text, job, turn.id);
        const current = await api.goals(space, "", undefined, turn.id);
        if (!live) return;
        list(current);
        chooseFields({});
        setBatch(crypto.randomUUID());
        show(items);
        track("");
        check(
          items.flatMap((x, i) =>
            !x.reason && !duplicate(x, current) ? [i] : [],
          ),
        );
      } catch (e) {
        if (live) {
          track("");
          fail(
            e instanceof SyntaxError
              ? "Agent 未返回有效结构，请检查原会话并补充材料"
              : String(e),
          );
        }
      }
    };
    void read();
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
  }, [job, space]);
  const applied = new Map(
    goals.flatMap((g) =>
      (g.imported_rows ?? []).map((n) => [n - 1, g] as const),
    ),
  );
  const repeated = (c: GoalChange, i: number) =>
    rows
      .slice(0, i)
      .some(
        (r) =>
          r.name?.toLowerCase() === c.name?.toLowerCase() &&
          r.cycle === c.cycle,
      );
  const selected: GoalChange[] = [];
  for (const [index, c] of rows.entries()) {
    if (applied.has(index) || repeated(c, index)) continue;
    const local = duplicate(c, goals);
    if (!local) {
      if (checked.includes(index))
        selected.push({ ...c, import_row: index + 1 });
      continue;
    }
    const update = adoptFields(c, local, adoptions[index] ?? []);
    if (update) selected.push({ ...update, import_row: index + 1 });
  }
  function apply() {
    const match = fix.match(
      /^(?:把|将)?(?:第(\d+)[个项目标条的]*)?(负责人|截止日期|周期|完成标准|下一步)(?:改为|改成|是|为|：)\s*(.+)$/,
    );
    if (!match || (!match[1] && rows.length > 1))
      return fail("请指明一项，例如“第1项负责人改成研发组”");
    const index = Number(match[1] || 1) - 1;
    if (!rows[index]) return fail("找不到该项");
    if (applied.has(index)) return fail("该项已经录入，请在目标页直接调整。");
    const field = (
      {
        负责人: "owner",
        截止日期: "due",
        周期: "cycle",
        完成标准: "standard",
        下一步: "next",
      } as Record<string, string>
    )[match[2]];
    show(
      rows.map((x, i) =>
        i === index
          ? {
              ...x,
              [field]: match[3].trim(),
              note: x.note + "\n人工更正 · " + fix,
            }
          : x,
      ),
    );
    // A correction can turn a new row into a conflict or change its identity.
    chooseFields({ ...adoptions, [index]: [] });
    check(checked.filter((n) => n !== index));
    correct("");
    fail("");
  }
  async function confirm() {
    lock(true);
    fail("");
    try {
      await api.changeGoals(space, {
        key: "import:" + batch,
        changes: selected,
      });
      saved();
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        fail("本地记录已变化，本次没有写入。请重新对比后选择。");
      } else fail(e instanceof Error ? e.message : "导入失败，请重试。");
    } finally {
      lock(false);
    }
  }
  return (
    <dialog
      className="gw-import"
      ref={(el) => {
        if (el && !el.open) el.showModal();
      }}
      onCancel={(ev) => {
        if (busy) ev.preventDefault();
        else close();
      }}
      onDragOver={(ev) => {
        ev.stopPropagation();
        ev.preventDefault();
      }}
      onDrop={(ev) => {
        ev.stopPropagation();
        ev.preventDefault();
        if (!busy && !job && !rows.length) image(ev.dataTransfer.files[0]);
      }}
    >
      <h2>对话导入</h2>
      <small>
        仅一次录入，不创建同步。提取会将材料交给已授权的只读
        Agent，原始会话留存。取消不会写入目标。
      </small>
      {job ? (
        <p>正在读取，可关闭后从导入会话恢复。</p>
      ) : !rows.length ? (
        <>
          <label>
            文字或本空间 Alex 话题链接（仅共享记录）
            <textarea
              rows={5}
              value={body}
              onChange={(ev) => edit(ev.target.value)}
              onPaste={(ev) => {
                if (ev.clipboardData.files.length) {
                  ev.preventDefault();
                  image(ev.clipboardData.files[0]);
                }
              }}
              placeholder="粘贴文字、链接或截图，也可拖入图片"
            />
          </label>
          <input
            type="file"
            accept="image/png,image/jpeg,image/webp"
            onChange={(ev) => {
              image(ev.target.files?.[0]);
              ev.target.value = "";
            }}
          />
          {url && (
            <>
              <img className="max-h-60 max-w-full" src={url} alt="待提取图片" />
              <button onClick={() => choose(undefined)}>移除图片</button>
            </>
          )}
          {existing.map((a) => (
            <button
              key={a.artifact_id}
              onClick={() => setExisting(existing.filter((x) => x !== a))}
            >
              {a.name} ×
            </button>
          ))}
          {resume.length > 0 && (
            <details>
              <summary>恢复导入会话</summary>
              {resume.map((t) => (
                <p key={t.id}>
                  <button
                    onClick={() => {
                      fail("");
                      track(t.id);
                    }}
                  >
                    恢复 · {t.title}
                  </button>
                </p>
              ))}
            </details>
          )}
        </>
      ) : (
        <>
          <p>
            同名同周期默认保留本地。仅勾选你核对过的变更，确认后才会写入。疑点项默认不选。
          </p>
          {rows.map((x, i) => {
            const prior = applied.get(i);
            if (prior)
              return (
                <article key={i}>
                  <b>
                    {i + 1}. {prior.name} · 已录入，无需重复操作
                  </b>
                  <small>本地版本 {prior.version} · 已保留本地后续修改</small>
                </article>
              );
            const local = duplicate(x, goals);
            const sameBatch = repeated(x, i);
            const comparison =
              local && !sameBatch ? compareImport(x, local) : undefined;
            const fields = adoptions[i] ?? [];
            return (
              <article key={i}>
                <div className="gw-bar">
                  {!local && !sameBatch && (
                    <input
                      aria-label={"选择第" + (i + 1) + "项"}
                      type="checkbox"
                      disabled={busy}
                      checked={checked.includes(i)}
                      onChange={(ev) =>
                        check(
                          ev.target.checked
                            ? [...checked, i]
                            : checked.filter((n) => n !== i),
                        )
                      }
                    />
                  )}
                  <b>
                    {i + 1}. {x.name} ·{" "}
                    {sameBatch
                      ? "本批重复，已跳过"
                      : local
                        ? fields.length
                          ? "更新 " + fields.length + " 项内容"
                          : comparison?.differences.length ||
                              comparison?.warning
                            ? "保留本地"
                            : "没有变更"
                        : x.reason
                          ? "待核对"
                          : "新增"}
                  </b>
                </div>
                <p>
                  {x.kind} {x.owner} · {x.cycle} · {x.due || "缺截止日期"}
                  <br />
                  {x.standard || "缺完成标准"} · {x.next || "缺下一步"}
                </p>
                {x.metrics?.map((m, j) => (
                  <p key={j}>
                    {m.name}　{m.baseline} → {m.current}　目标{" "}
                    {m.direction === "down" ? "≤" : "≥"} {m.target} {m.unit}
                  </p>
                ))}
                <small>出处　{x.note}</small>
                {x.reason && <p>疑点　{x.reason}</p>}
                {comparison?.warning && (
                  <p className="warn">{comparison.warning}</p>
                )}
                {!!comparison?.differences.length && (
                  <fieldset
                    disabled={busy}
                    className="mt-2 space-y-2 border-t border-line pt-2"
                  >
                    <legend>与本地版本 {local?.version} 对比</legend>
                    {comparison.differences.map((d) => (
                      <label key={d.field} className="gw-difference">
                        <input
                          type="checkbox"
                          checked={fields.includes(d.field)}
                          onChange={(ev) =>
                            chooseFields({
                              ...adoptions,
                              [i]: ev.target.checked
                                ? [...fields, d.field]
                                : fields.filter((f) => f !== d.field),
                            })
                          }
                        />
                        <span>
                          采用来源 · {d.label}
                          <small className="whitespace-pre-wrap">
                            本地　{d.before}
                          </small>
                          <small className="whitespace-pre-wrap">
                            来源　{d.after}
                          </small>
                        </span>
                      </label>
                    ))}
                    {fields.some(
                      (f) => typeof f === "number" || f === "standard",
                    ) && (
                      <p className="warn">
                        变更指标值或完成标准后，需要重新核对证据。原记录保留在工作日志。
                      </p>
                    )}
                  </fieldset>
                )}
              </article>
            );
          })}
          <label>
            集中纠正
            <input
              placeholder="第1项负责人改成研发组"
              disabled={busy}
              value={fix}
              onChange={(ev) => correct(ev.target.value)}
            />
          </label>
          <button disabled={busy} onClick={apply}>
            更新预览
          </button>
        </>
      )}
      {error && (
        <p role="alert" className="gw-error">
          {error}
        </p>
      )}
      <footer className="gw-bar">
        {error && rows[0]?.thread && !job && (
          <button
            disabled={busy}
            onClick={() => {
              fail("");
              correct("");
              check([]);
              show([]);
              track(rows[0].thread!);
            }}
          >
            重新对比
          </button>
        )}
        <button disabled={busy} onClick={close}>
          取消
        </button>
        {!job &&
          (rows.length ? (
            <button
              className="main"
              disabled={
                busy ||
                !!fix ||
                !selected.length ||
                selected.some(
                  (x) =>
                    x.action === "create" && (!x.due || !x.standard || !x.next),
                )
              }
              onClick={confirm}
            >
              确认录入 {selected.length} 项
            </button>
          ) : (
            <button
              className="main"
              disabled={busy || (!body.trim() && !file && !existing.length)}
              onClick={extract}
            >
              交给 Agent 提取
            </button>
          ))}
      </footer>
    </dialog>
  );
}
