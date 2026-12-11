import { useEffect, useMemo, useRef, useState } from "react";
import type { FrontDeskStreamItemDTO } from "../../api/client";
import { isImeComposing } from "../../lib/keyboard";

interface CmdKSwitcherProps {
  open: boolean;
  streams: FrontDeskStreamItemDTO[];
  onClose: () => void;
  onSelectFrontDesk: () => void;
  onSelectStream: (streamId: string) => void;
  onSelectSection: (section: "spaces" | "board" | "nodes" | "brain" | "usage" | "settings") => void;
}

interface CmdKEntry {
  key: string;
  title: string;
  subtitle: string;
  onPick: () => void;
}

export function CmdKSwitcher({
  open,
  streams,
  onClose,
  onSelectFrontDesk,
  onSelectStream,
  onSelectSection,
}: CmdKSwitcherProps) {
  const [query, setQuery] = useState("");
  const [activeIdx, setActiveIdx] = useState(0);
  const inputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    if (open) {
      setQuery("");
      setActiveIdx(0);
      window.setTimeout(() => inputRef.current?.focus(), 15);
    }
  }, [open]);

  const entries = useMemo<CmdKEntry[]>(() => {
    const q = query.trim().toLowerCase();
    const list: CmdKEntry[] = [
      {
        key: "frontdesk",
        title: "✦ 总台",
        subtitle: "永不阻塞 · 自动分诊与全局回执",
        onPick: onSelectFrontDesk,
      },
      ...streams.map((s) => ({
        key: s.id,
        title: s.title,
        subtitle: s.status_line || (s.group === "working" ? "进行中" : s.group === "needs_you" ? "待拍板" : "活跃"),
        onPick: () => onSelectStream(s.id),
      })),
      { key: "nav-spaces", title: "Spaces · 空间管理", subtitle: "切换、关注/静音/隐藏空间与配置节点绑定策略", onPick: () => onSelectSection("spaces") },
      { key: "nav-board", title: "全局总览（看板）", subtitle: "按状态俯瞰全部话题与事项", onPick: () => onSelectSection("board") },
      { key: "nav-nodes", title: "Hub 与节点", subtitle: "查看 Hub 基础信息、执行主机与 Harness 运行态", onPick: () => onSelectSection("nodes") },
      { key: "nav-brain", title: "知识库与密钥", subtitle: "Brain Markdown 知识库、图谱与加密密钥", onPick: () => onSelectSection("brain") },
      { key: "nav-usage", title: "用量与订阅额度", subtitle: "订阅配额窗口、Harness 熔断冷却与 Token 费用趋势", onPick: () => onSelectSection("usage") },
      { key: "nav-settings", title: "Settings · 设置", subtitle: "总台分诊 (Jev/本地模型)、Agents、渠道与 Token", onPick: () => onSelectSection("settings") },
    ];
    if (!q) return list;
    return list.filter(
      (it) => it.title.toLowerCase().includes(q) || it.subtitle.toLowerCase().includes(q),
    );
  }, [query, streams, onSelectFrontDesk, onSelectStream, onSelectSection]);

  useEffect(() => {
    setActiveIdx(0);
  }, [query]);

  if (!open) return null;

  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center bg-black/45 px-4 pt-[14vh]"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-[460px] overflow-hidden rounded-[13px] border border-line-strong bg-surface shadow-overlay">
        <input
          ref={inputRef}
          type="text"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (isImeComposing(e)) return;
            if (e.key === "Escape") {
              e.preventDefault();
              onClose();
            } else if (e.key === "ArrowDown") {
              e.preventDefault();
              setActiveIdx((i) => (entries.length ? (i + 1) % entries.length : 0));
            } else if (e.key === "ArrowUp") {
              e.preventDefault();
              setActiveIdx((i) => (entries.length ? (i - 1 + entries.length) % entries.length : 0));
            } else if (e.key === "Enter" && entries[activeIdx]) {
              e.preventDefault();
              entries[activeIdx].onPick();
              onClose();
            }
          }}
          placeholder="切到总台、任意话题或页面…"
          className="w-full border-b border-line bg-transparent px-4 py-3 text-[14px] text-ink outline-none placeholder:text-ink-3"
        />
        <div className="max-h-[320px] overflow-y-auto p-1.5">
          {entries.length === 0 ? (
            <div className="py-6 text-center text-[12.5px] text-ink-3">无匹配结果</div>
          ) : (
            entries.map((it, idx) => (
              <button
                key={it.key}
                type="button"
                onMouseEnter={() => setActiveIdx(idx)}
                onClick={() => {
                  it.onPick();
                  onClose();
                }}
                className={`flex w-full items-center justify-between gap-3 rounded-[8px] px-3 py-2 text-left text-[13px] transition-colors ${
                  idx === activeIdx ? "bg-hover text-ink" : "text-ink-2 hover:bg-hover/60"
                }`}
              >
                <span className="truncate font-medium text-ink">{it.title}</span>
                <span className="max-w-[200px] truncate text-[11.5px] text-ink-3">{it.subtitle}</span>
              </button>
            ))
          )}
        </div>
      </div>
    </div>
  );
}
