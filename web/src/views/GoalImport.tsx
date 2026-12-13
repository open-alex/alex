import { useEffect, useState } from "react";
import {
  api,
  type Goal,
  type GoalChange,
  type InputAttachmentDTO,
  type SendThreadTurnRequest,
} from "../api/client";
import { candidates, duplicate, extractPrompt } from "./goalCandidates";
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
  const [resume, restore] = useState<string[]>([]),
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
              .map((t) => t.id),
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
        const current = await api.goals(space);
        if (!live) return;
        list(current);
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
  const blocked = (c: GoalChange, i: number) =>
    !!duplicate(c, goals) ||
    rows.slice(0, i).some((r) => r.name === c.name && r.cycle === c.cycle);
  const selected = rows.filter((c, i) => checked.includes(i) && !blocked(c, i));
  function apply() {
    const match = fix.match(
      /^(?:把|将)?(?:第(\d+)[个项目标条的]*)?(负责人|截止日期|周期|完成标准|下一步)(?:改为|改成|是|为|：)\s*(.+)$/,
    );
    if (!match || (!match[1] && rows.length > 1))
      return fail("请指明一项，例如“第1项负责人改成研发组”");
    const index = Number(match[1] || 1) - 1;
    if (!rows[index]) return fail("找不到该项");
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
    correct("");
    fail("");
  }
  async function confirm() {
    lock(true);
    fail("");
    try {
      await api.changeGoals(space, {
        key: "import:" + selected[0].turn,
        changes: selected,
      });
      saved();
    } catch (e) {
      fail(String(e));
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
      onCancel={close}
      onDragOver={(ev) => {
        ev.stopPropagation();
        ev.preventDefault();
      }}
      onDrop={(ev) => {
        ev.stopPropagation();
        ev.preventDefault();
        if (!job && !rows.length) image(ev.dataTransfer.files[0]);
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
                <p key={t}>
                  <button
                    onClick={() => {
                      fail("");
                      track(t);
                    }}
                  >
                    读取 {t}
                  </button>
                </p>
              ))}
            </details>
          )}
        </>
      ) : (
        <>
          <p>核对来源与疑点。同名同周期保留本地，疑点项默认不选。</p>
          {rows.map((x, i) => (
            <article key={i}>
              <div className="gw-bar">
                <input
                  aria-label={"选择第" + (i + 1) + "项"}
                  type="checkbox"
                  disabled={blocked(x, i)}
                  checked={!blocked(x, i) && checked.includes(i)}
                  onChange={(ev) =>
                    check(
                      ev.target.checked
                        ? [...checked, i]
                        : checked.filter((n) => n !== i),
                    )
                  }
                />
                <b>
                  {i + 1}. {x.name} ·{" "}
                  {blocked(x, i)
                    ? "重复或冲突，保留本地"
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
              {duplicate(x, goals) && (
                <small>
                  本地　{duplicate(x, goals)?.standard} ·{" "}
                  {duplicate(x, goals)?.next}
                </small>
              )}
            </article>
          ))}
          <label>
            集中纠正
            <input
              placeholder="第1项负责人改成研发组"
              value={fix}
              onChange={(ev) => correct(ev.target.value)}
            />
          </label>
          <button onClick={apply}>更新预览</button>
        </>
      )}
      {error && (
        <p role="alert" className="gw-error">
          {error}
        </p>
      )}
      <footer className="gw-bar">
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
                selected.some((x) => !x.due || !x.standard || !x.next)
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
