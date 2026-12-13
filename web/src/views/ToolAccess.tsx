import { useRef, useState, useEffect } from "react";
import { api, type NodeDTO, type ToolDirectory, type ToolPolicy } from "../api/client";

type Props = {
  space: string;
  access?: ToolDirectory;
  identity: string;
  title: string;
  nodes: NodeDTO[];
  refresh: () => Promise<void>;
  select: (id: string) => void;
};
export function ToolAccess({ space, access, identity, title, nodes, refresh, select }: Props) {
  const [editing, edit] = useState<ToolPolicy>();
  const [all, allowAll] = useState(false);
  const [busy, save] = useState(false);
  const [error, fail] = useState("");
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    if (editing && !dialog.current?.open) dialog.current?.showModal();
  }, [editing]);
  if (!access) return <small>使用范围暂不可用</small>;
  const policy = access.policies.find((p) => p.key === identity) || {
    key: identity,
    enabled: identity.startsWith("skill:"),
    nodes: [],
    version: 0,
  };
  const skill = identity.startsWith("skill:");
  const historyKey = skill ? identity : "mcp:" + title;
  const records = access.receipts.filter((r) => r.key === historyKey);
  const available = nodes.filter((n) => !n.revoked);
  const label = (id: string) => available.find((n) => n.id === id)?.name || "设备已不可用";
  async function apply() {
    if (!editing || busy) return;
    save(true);
    fail("");
    try {
      await api.setToolPolicy(space, { ...editing, nodes: all ? [] : editing.nodes });
      edit(undefined);
      await refresh();
    } catch (e) {
      fail(e instanceof Error ? e.message : "无法保存");
    } finally {
      save(false);
    }
  }
  return (
    <>
      <small>
        {policy.enabled
          ? policy.nodes.length
            ? "指定设备 · " + policy.nodes.map(label).join("、")
            : "沿用空间和任务的设备权限"
          : policy.version
            ? "当前空间已停用"
            : "已连接 · 当前空间尚未启用"}
      </small>
      <button
        className="library-sub"
        onClick={() => {
          fail("");
          edit(policy);
          allowAll(!policy.nodes.length);
        }}
      >
        {policy.enabled ? "调整范围" : "设置启用范围"}
      </button>
      <details>
        <summary>调用记录 · {records.length || "暂无"}</summary>
        {records.map((r) => (
          <div className="mt-2 text-xs" key={r.run + r.at}>
            <p>
              {new Date(r.at).toLocaleString()} · {label(r.node)} · {r.action} · {r.ok ? "成功" : "失败"}
            </p>
            {r.thread && (
              <button className="ws-link" onClick={() => select(r.thread)}>
                回到原会话
              </button>
            )}
          </div>
        ))}
        <small>
          仅统计本空间最近 100 条 Hub 调用回执。
          {skill ? "读取技能文档不代表已遵循其中的建议。" : "按服务名称汇总，包含同名旧连接。"}
        </small>
      </details>
      {editing && (
        <dialog
          ref={dialog}
          className="inbox-modal"
          onCancel={(e) => {
            if (busy) e.preventDefault();
            else edit(undefined);
          }}
        >
          <h2>调整范围 · {title}</h2>
          <p>
            仅限制当前空间的 Alex 执行经 Hub {skill ? "读取此技能原文" : "调用此 MCP 服务"}
            。不改变已有的设备权限、原生工具和已发生的调用。{skill ? "知识搜索中的摘录仍可能可见。" : ""}
          </p>
          <label>
            <input
              type="checkbox"
              checked={editing.enabled}
              onChange={(e) => edit({ ...editing, enabled: e.target.checked })}
            />{" "}
            允许此能力
          </label>
          <fieldset disabled={!editing.enabled} className="my-3 space-y-2">
            <label className="block">
              <input type="radio" name="scope" checked={all} onChange={() => allowAll(true)} /> 沿用已有范围
            </label>
            <label className="block">
              <input type="radio" name="scope" checked={!all} onChange={() => allowAll(false)} />{" "}
              仅允许指定设备
            </label>
            {!all &&
              [...new Set([...available.map((n) => n.id), ...editing.nodes])].map((id) => (
                <label className="block pl-3" key={id}>
                  <input
                    type="checkbox"
                    checked={editing.nodes.includes(id)}
                    onChange={(e) =>
                      edit({
                        ...editing,
                        nodes: e.target.checked
                          ? [...editing.nodes, id]
                          : editing.nodes.filter((x) => x !== id),
                      })
                    }
                  />{" "}
                  {label(id)}
                </label>
              ))}
          </fieldset>
          <p>
            {!editing.enabled
              ? "本空间的新调用会被拒绝。"
              : all
                ? "仅在原有权限允许时可用。"
                : editing.nodes.length
                  ? "限定在 " + editing.nodes.map(label).join("、")
                  : "请至少选择一台设备。"}
          </p>
          {error && <p role="alert">{error}</p>}
          <div className="inbox-actions">
            <button disabled={busy} onClick={() => edit(undefined)}>
              取消
            </button>
            <button
              disabled={busy || (editing.enabled && !all && !editing.nodes.length)}
              onClick={() => void apply()}
            >
              确认保存
            </button>
          </div>
        </dialog>
      )}
    </>
  );
}

export function NewSkill({ space, open }: { space: string; open: (path: string) => void }) {
  const [adding, toggle] = useState(false);
  const [busy, save] = useState(false);
  const [error, fail] = useState("");
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    if (adding && !ref.current?.open) ref.current?.showModal();
  }, [adding]);
  return (
    <>
      <button
        className="library-sub"
        onClick={() => {
          fail("");
          toggle(true);
        }}
      >
        新增技能
      </button>
      {adding && (
        <dialog
          className="inbox-modal"
          ref={ref}
          onCancel={(e) => {
            if (busy) e.preventDefault();
            else toggle(false);
          }}
        >
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              if (busy) return;
              const f = new FormData(e.currentTarget);
              const title = String(f.get("title") || "").trim(),
                body = String(f.get("body") || "").trim();
              if (!title || !body) {
                fail("请填写名称和说明");
                return;
              }
              save(true);
              try {
                const result = await api.writeBrainDoc({
                  title,
                  body,
                  space_id: space,
                  category: "skills",
                  slug: "skill-" + crypto.randomUUID(),
                  visibility: "private",
                });
                toggle(false);
                open(result.path);
              } catch (e) {
                fail(e instanceof Error ? e.message : "保存失败");
              } finally {
                save(false);
              }
            }}
          >
            <h2>新增技能</h2>
            <p>保存为当前空间的私有 Markdown 文档。不会安装程序、修改节点配置或自动执行。</p>
            <label>
              技能名称
              <input
                required
                className="my-2 block w-full rounded-lg bg-inset p-2"
                name="title"
                maxLength={100}
              />
            </label>
            <label>
              何时使用、如何完成
              <textarea required rows={7} className="my-2 block w-full rounded-lg bg-inset p-2" name="body" />
            </label>
            {error && <p role="alert">{error}</p>}
            <div className="inbox-actions">
              <button disabled={busy} type="button" onClick={() => toggle(false)}>
                取消
              </button>
              <button disabled={busy}>保存技能</button>
            </div>
          </form>
        </dialog>
      )}
    </>
  );
}
