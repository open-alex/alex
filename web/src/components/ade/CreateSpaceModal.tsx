import { useEffect, useMemo, useState } from "react";
import { X } from "lucide-react";
import {
  api,
  type NodeDTO,
  type SpaceDTO,
  type SpaceNodePolicyMode,
  type SpaceTone,
} from "../../api/client";
import { SPACE_TONES, validateNewSpaceId } from "../../lib/spaces";
import { Button } from "../beautifui/Button";
import { NodeIcon } from "./NodeIcon";

interface CreateSpaceModalProps {
  open: boolean;
  spaces: SpaceDTO[];
  nodes: NodeDTO[];
  onClose: () => void;
  onCreated: (space: SpaceDTO) => void;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

export function CreateSpaceModal({
  open,
  spaces,
  nodes,
  onClose,
  onCreated,
  onNotify,
}: CreateSpaceModalProps) {
  const [name, setName] = useState("");
  const [id, setId] = useState("");
  const [description, setDescription] = useState("");
  const [tone, setTone] = useState<SpaceTone>("accent");
  const [mode, setMode] = useState<SpaceNodePolicyMode>("all");
  const [explicitNodes, setExplicitNodes] = useState<string[]>([]);
  const [pinned, setPinned] = useState(false);
  const [isDefault, setIsDefault] = useState(false);
  const [submitting, setSubmitting] = useState(false);

  const existingIds = useMemo(() => spaces.map((s) => s.id), [spaces]);
  const idError = useMemo(() => (id ? validateNewSpaceId(id, existingIds) : ""), [id, existingIds]);
  const canSubmit = !validateNewSpaceId(id, existingIds) && name.trim().length > 0 && !submitting;

  useEffect(() => {
    if (!open) return;
    setName("");
    setId("");
    setDescription("");
    setTone("accent");
    setMode("all");
    const firstOnline = nodes.find((n) => n.state === "online")?.id ?? nodes[0]?.id;
    setExplicitNodes(firstOnline ? [firstOnline] : []);
    setPinned(false);
    setIsDefault(false);
    setSubmitting(false);
  }, [open, nodes]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !submitting) onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, submitting, onClose]);

  if (!open) return null;

  const toggleNode = (nodeId: string) => {
    setExplicitNodes((prev) =>
      prev.includes(nodeId) ? prev.filter((x) => x !== nodeId) : [...prev, nodeId],
    );
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!canSubmit) return;
    setSubmitting(true);
    try {
      const created = await api.createSpace({
        id: id.trim(),
        name: name.trim(),
        description: description.trim() || undefined,
        tone,
        node_policy_mode: mode,
        explicit_node_ids: mode === "explicit" ? explicitNodes : undefined,
        pinned,
        is_default: isDefault,
      });
      onNotify("success", `已创建并关注空间「${created.name}」(${created.id})`);
      onCreated(created);
      onClose();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "创建空间失败");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/45 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !submitting) onClose();
      }}
    >
      <form
        role="dialog"
        aria-modal="true"
        aria-label="新建隔离空间"
        onSubmit={(e) => void handleSubmit(e)}
        className="max-h-[90dvh] w-full max-w-[490px] overflow-y-auto rounded-[16px] border border-line-strong bg-surface p-5 shadow-overlay"
      >
        <div className="mb-4 flex items-center justify-between gap-2">
          <h2 className="text-[15.5px] font-semibold text-ink">新建隔离空间</h2>
          <button
            type="button"
            aria-label="关闭"
            onClick={onClose}
            disabled={submitting}
            className="inline-flex size-7 items-center justify-center rounded-[7px] text-ink-3 hover:bg-hover hover:text-ink"
          >
            <X className="size-4" />
          </button>
        </div>

        <div className="space-y-3.5">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="flex flex-col gap-1">
              <span className="text-[12px] font-medium text-ink-2">显示名称 *</span>
              <input
                type="text"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="例如：HomeLab / 客户端研发"
                maxLength={80}
                autoFocus
                className="ade-input text-[13px]"
              />
            </label>
            <label className="flex flex-col gap-1">
              <span className="text-[12px] font-medium text-ink-2">不可变 ID *</span>
              <input
                type="text"
                value={id}
                onChange={(e) => setId(e.target.value)}
                placeholder="例如：homelab / mobile"
                maxLength={64}
                className="ade-input font-mono text-[13px]"
              />
              {idError ? (
                <span className="text-[11.5px] leading-snug text-red">{idError}</span>
              ) : (
                <span className="text-[11px] leading-snug text-ink-3">
                  禁用：shared / default / me / agents / system / _*
                </span>
              )}
            </label>
          </div>

          <label className="flex flex-col gap-1">
            <span className="text-[12px] font-medium text-ink-2">用途说明（可选）</span>
            <textarea
              rows={2}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="简述该空间的隔离范围或协作边界…"
              maxLength={500}
              className="ade-input resize-none text-[13px]"
            />
          </label>

          <div className="space-y-1.5">
            <span className="block text-[12px] font-medium text-ink-2">标识色板</span>
            <div className="flex flex-wrap gap-1.5">
              {SPACE_TONES.map((t) => {
                const active = tone === t.id;
                return (
                  <button
                    key={t.id}
                    type="button"
                    onClick={() => setTone(t.id)}
                    className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[12px] transition-colors ${
                      active
                        ? "border-ink bg-hover font-semibold text-ink"
                        : "border-line bg-surface text-ink-2 hover:border-line-strong hover:text-ink"
                    }`}
                  >
                    <span className={`size-2 rounded-full ${t.dotClass}`} />
                    <span>{t.label}</span>
                  </button>
                );
              })}
            </div>
          </div>

          <div className="space-y-2">
            <span className="block text-[12px] font-medium text-ink-2">初始执行节点策略</span>
            <div className="inline-flex rounded-[8px] border border-line bg-inset/70 p-0.5">
              <button
                type="button"
                onClick={() => setMode("all")}
                className={`rounded-[6px] px-2.5 py-1 text-[12px] transition-colors ${
                  mode === "all"
                    ? "bg-surface font-semibold text-ink shadow-hairline"
                    : "text-ink-2 hover:text-ink"
                }`}
              >
                全部节点（默认）
              </button>
              <button
                type="button"
                onClick={() => setMode("explicit")}
                className={`rounded-[6px] px-2.5 py-1 text-[12px] transition-colors ${
                  mode === "explicit"
                    ? "bg-surface font-semibold text-ink shadow-hairline"
                    : "text-ink-2 hover:text-ink"
                }`}
              >
                仅指定节点
              </button>
            </div>
            {mode === "explicit" && (
              <div className="flex flex-wrap gap-1.5 pt-0.5">
                {nodes.length === 0 ? (
                  <span className="text-[12px] text-ink-3">暂无已注册节点，可稍后在空间设置中绑定。</span>
                ) : (
                  nodes.map((n) => {
                    const selected = explicitNodes.includes(n.id);
                    return (
                      <button
                        key={n.id}
                        type="button"
                        onClick={() => toggleNode(n.id)}
                        className={`inline-flex items-center gap-1.5 rounded-[9px] border px-2.5 py-1.5 text-[12px] transition-colors ${
                          selected
                            ? "border-accent bg-accent-tint font-semibold text-ink"
                            : "border-line bg-surface text-ink-2 hover:border-line-strong"
                        }`}
                      >
                        <NodeIcon
                          node={n}
                          size={14}
                          status={n.state === "online" ? "online" : "offline"}
                          ringClassName={selected ? "ring-accent-tint" : "ring-surface"}
                        />
                        <span>{n.name || n.id}</span>
                      </button>
                    );
                  })
                )}
              </div>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-4 pt-1 text-[12.5px] text-ink-2">
            <label className="inline-flex cursor-pointer items-center gap-1.5">
              <input
                type="checkbox"
                checked={pinned}
                onChange={(e) => setPinned(e.target.checked)}
              />
              <span>置顶显示</span>
            </label>
            <label className="inline-flex cursor-pointer items-center gap-1.5">
              <input
                type="checkbox"
                checked={isDefault}
                onChange={(e) => setIsDefault(e.target.checked)}
              />
              <span>设为默认空间</span>
            </label>
          </div>
        </div>

        <div className="mt-5 flex items-center justify-end gap-2 border-t border-line pt-3.5">
          <Button type="button" variant="secondary" size="sm" disabled={submitting} onClick={onClose}>
            取消
          </Button>
          <Button type="submit" variant="primary" size="sm" disabled={!canSubmit}>
            {submitting ? "创建中…" : "创建并进入"}
          </Button>
        </div>
      </form>
    </div>
  );
}
