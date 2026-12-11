import { useEffect } from "react";
import {
  ArrowUp,
  Bold,
  Code,
  FileCode2,
  Link2,
  List,
  Maximize2,
  Type,
  X,
} from "lucide-react";
import { MarkdownText } from "./MarkdownText";

export type MarkdownFormatAction = "bold" | "code" | "fence" | "list" | "link";

export function applyMarkdownFormat(
  el: HTMLTextAreaElement | null,
  value: string,
  action: MarkdownFormatAction,
  onChange: (next: string) => void,
) {
  const start = el ? el.selectionStart : value.length;
  const end = el ? el.selectionEnd : value.length;
  const selected = value.slice(start, end);
  let inserted = "";
  let selStart = start;
  let selEnd = start;

  switch (action) {
    case "bold": {
      const inner = selected || "加粗文本";
      inserted = `**${inner}**`;
      selStart = start + 2;
      selEnd = selStart + inner.length;
      break;
    }
    case "code": {
      const inner = selected || "code";
      inserted = `\`${inner}\``;
      selStart = start + 1;
      selEnd = selStart + inner.length;
      break;
    }
    case "fence": {
      const inner = selected || "";
      const lead = start > 0 && value[start - 1] !== "\n" ? "\n" : "";
      const trail = end < value.length && value[end] !== "\n" ? "\n" : "";
      inserted = `${lead}\`\`\`\n${inner}\n\`\`\`${trail}`;
      selStart = start + lead.length + 4;
      selEnd = selStart + inner.length;
      break;
    }
    case "list": {
      const body = selected || "列表项";
      const lines = body.split("\n").map((l) => (l.startsWith("- ") ? l : `- ${l}`));
      const lead = start > 0 && value[start - 1] !== "\n" ? "\n" : "";
      inserted = lead + lines.join("\n");
      selStart = start + lead.length + 2;
      selEnd = start + inserted.length;
      break;
    }
    case "link": {
      const label = selected || "链接标题";
      inserted = `[${label}](https://)`;
      selStart = start + label.length + 3;
      selEnd = selStart + 8;
      break;
    }
  }

  const next = value.slice(0, start) + inserted + value.slice(end);
  onChange(next);
  if (el) {
    window.requestAnimationFrame(() => {
      el.focus();
      el.setSelectionRange(selStart, selEnd);
    });
  }
}

export function MarkdownToolbarToggle({
  open,
  disabled,
  size = "md",
  onToggle,
}: {
  open: boolean;
  disabled?: boolean;
  size?: "sm" | "md";
  onToggle: () => void;
}) {
  const dim = size === "sm" ? "size-7" : "size-8";
  const iconCls = size === "sm" ? "size-3.5" : "size-4";
  return (
    <button
      type="button"
      disabled={disabled}
      onClick={onToggle}
      title={open ? "收起 Markdown 工具栏" : "展开 Markdown 格式与预览"}
      aria-label={open ? "收起 Markdown 工具栏" : "展开 Markdown 工具栏"}
      aria-pressed={open}
      className={`inline-flex ${dim} shrink-0 items-center justify-center rounded-full transition-colors disabled:opacity-35 ${
        open ? "bg-inset text-ink" : "text-ink-3 hover:bg-hover hover:text-ink"
      }`}
    >
      <Type className={iconCls} />
    </button>
  );
}

export function MarkdownComposerBar({
  mode,
  onModeChange,
  onFormat,
  onExpand,
}: {
  mode: "edit" | "preview";
  onModeChange: (next: "edit" | "preview") => void;
  onFormat: (action: MarkdownFormatAction) => void;
  onExpand?: () => void;
}) {
  const btnCls =
    "inline-flex size-6 items-center justify-center rounded-[5px] text-ink-3 transition-colors hover:bg-hover hover:text-ink disabled:opacity-35";
  const disabledFmt = mode === "preview";
  return (
    <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2 border-b border-line-soft pb-1.5">
      <div className="flex items-center gap-0.5">
        <button type="button" disabled={disabledFmt} onClick={() => onFormat("bold")} title="加粗" className={btnCls}>
          <Bold className="size-3.5" />
        </button>
        <button type="button" disabled={disabledFmt} onClick={() => onFormat("code")} title="行内代码" className={btnCls}>
          <Code className="size-3.5" />
        </button>
        <button type="button" disabled={disabledFmt} onClick={() => onFormat("fence")} title="代码块" className={btnCls}>
          <FileCode2 className="size-3.5" />
        </button>
        <button type="button" disabled={disabledFmt} onClick={() => onFormat("list")} title="无序列表" className={btnCls}>
          <List className="size-3.5" />
        </button>
        <button type="button" disabled={disabledFmt} onClick={() => onFormat("link")} title="插入链接" className={btnCls}>
          <Link2 className="size-3.5" />
        </button>
      </div>
      <div className="flex items-center gap-1.5">
        <div className="inline-flex rounded-full bg-inset p-0.5 text-[11px]">
          <button
            type="button"
            onClick={() => onModeChange("edit")}
            className={`rounded-full px-2 py-0.5 transition-colors ${
              mode === "edit" ? "bg-surface font-medium text-ink shadow-hairline" : "text-ink-3 hover:text-ink"
            }`}
          >
            编辑
          </button>
          <button
            type="button"
            onClick={() => onModeChange("preview")}
            className={`rounded-full px-2 py-0.5 transition-colors ${
              mode === "preview" ? "bg-surface font-medium text-ink shadow-hairline" : "text-ink-3 hover:text-ink"
            }`}
          >
            预览
          </button>
        </div>
        {onExpand && (
          <button
            type="button"
            onClick={onExpand}
            title="全屏编辑"
            aria-label="全屏编辑"
            className={btnCls}
          >
            <Maximize2 className="size-3" />
          </button>
        )}
      </div>
    </div>
  );
}

export function RichPasteBanner({
  onUndo,
  onDismiss,
}: {
  onUndo: () => void;
  onDismiss: () => void;
}) {
  return (
    <div className="mb-1.5 flex items-center justify-between gap-2 rounded-[8px] border border-line bg-inset/70 px-2.5 py-1 text-[11.5px] text-ink-2">
      <div className="flex min-w-0 items-center gap-2">
        <span className="truncate">已将粘贴的富文本转为 Markdown</span>
        <button
          type="button"
          onClick={onUndo}
          className="shrink-0 font-medium text-accent hover:underline"
        >
          撤销为纯文本
        </button>
      </div>
      <button
        type="button"
        onClick={onDismiss}
        aria-label="关闭提示"
        className="shrink-0 text-ink-3 hover:text-ink"
      >
        <X className="size-3" />
      </button>
    </div>
  );
}

export function ExpandedMarkdownModal({
  open,
  value,
  mode,
  placeholder,
  attachmentCount,
  canSend,
  onModeChange,
  onChange,
  onClose,
  onSend,
}: {
  open: boolean;
  value: string;
  mode: "edit" | "preview";
  placeholder: string;
  attachmentCount: number;
  canSend: boolean;
  onModeChange: (next: "edit" | "preview") => void;
  onChange: (next: string) => void;
  onClose: () => void;
  onSend: () => void;
}) {
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose, open]);

  if (!open) return null;

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/55 p-4"
      role="dialog"
      aria-modal="true"
      aria-label="Markdown 全屏编辑"
      onClick={onClose}
    >
      <div
        className="flex h-[78vh] w-full max-w-[780px] flex-col overflow-hidden rounded-[14px] border border-line bg-surface p-4 shadow-overlay"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="mb-2 flex items-center justify-between gap-2">
          <span className="text-[13.5px] font-semibold text-ink">
            编写长消息
            {attachmentCount > 0 && (
              <span className="ml-2 text-[12px] font-normal text-ink-3">
                已附带 {attachmentCount} 个附件
              </span>
            )}
          </span>
          <button
            type="button"
            onClick={onClose}
            aria-label="关闭全屏编辑"
            className="inline-flex size-7 items-center justify-center rounded-full text-ink-3 hover:bg-hover hover:text-ink"
          >
            <X className="size-4" />
          </button>
        </div>
        <MarkdownComposerBar
          mode={mode}
          onModeChange={onModeChange}
          onFormat={(action) => {
            const ta = document.getElementById("alex-expanded-md-textarea") as HTMLTextAreaElement | null;
            applyMarkdownFormat(ta, value, action, onChange);
          }}
        />
        <div className="min-h-0 flex-1 overflow-y-auto py-1">
          {mode === "preview" ? (
            <div className="min-h-full px-1 text-[14px]">
              {value.trim() ? (
                <MarkdownText text={value} />
              ) : (
                <span className="text-[13px] text-ink-3">暂无可预览内容</span>
              )}
            </div>
          ) : (
            <textarea
              id="alex-expanded-md-textarea"
              autoFocus
              value={value}
              onChange={(e) => onChange(e.target.value)}
              onKeyDown={(e) => {
                if ((e.metaKey || e.ctrlKey) && e.key === "Enter" && canSend) {
                  e.preventDefault();
                  onSend();
                }
              }}
              placeholder={placeholder}
              className="h-full w-full resize-none border-none bg-transparent font-mono text-[13.5px] leading-relaxed text-ink outline-none placeholder:text-ink-3"
            />
          )}
        </div>
        <div className="mt-2 flex items-center justify-between border-t border-line pt-2.5 text-[11.5px] text-ink-3">
          <span>支持 CommonMark + GFM · ⌘↵ 发送</span>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onClose}
              className="h-8 rounded-full border border-line px-3.5 text-[12px] text-ink-2 hover:bg-hover hover:text-ink"
            >
              返回小窗
            </button>
            <button
              type="button"
              disabled={!canSend}
              onClick={onSend}
              className="inline-flex h-8 items-center gap-1 rounded-full bg-ink px-4 text-[12px] font-medium text-canvas hover:opacity-90 disabled:opacity-35"
            >
              <ArrowUp className="size-3.5" />
              <span>发送</span>
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
