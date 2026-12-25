import { t } from "@lingui/core/macro";
import { Upload } from "lucide-react";
import { useRef, useState, type DragEvent, type ReactNode } from "react";

/** 文件拖进来：over 是正拖在上面，handlers 挂在能松手的那一块上。 */
export function useDrop(onFiles: (files: FileList) => void) {
  const [over, setOver] = useState(false);
  const depth = useRef(0);
  const withFiles = (then: () => void) => (e: DragEvent<HTMLElement>) => {
    if (!Array.from(e.dataTransfer.types).includes("Files")) return;
    e.preventDefault();
    then();
  };
  const handlers = {
    onDragEnter: withFiles(() => {
      depth.current += 1;
      setOver(true);
    }),
    onDragOver: withFiles(() => {}),
    onDragLeave: withFiles(() => {
      depth.current = Math.max(0, depth.current - 1);
      if (depth.current === 0) setOver(false);
    }),
    onDrop: (e: DragEvent<HTMLElement>) => {
      e.preventDefault();
      depth.current = 0;
      setOver(false);
      if (e.dataTransfer.files?.length > 0) onFiles(e.dataTransfer.files);
    },
  };
  return { over, handlers };
}

/** 文件拖到这一页的哪里都行，松开就进输入框。 */
export function DropFiles({ onFiles, className, children }: { onFiles: (files: FileList) => void; className: string; children: ReactNode }) {
  const { over, handlers } = useDrop(onFiles);
  return (
    <div className={className} {...handlers}>
      {over && (
        <div className="pointer-events-none fixed inset-0 z-50 flex items-center justify-center bg-[var(--surface)]/80 backdrop-blur-[2px]">
          <div className="flex flex-col items-center gap-2 rounded-2xl border border-dashed border-[var(--border-strong)] bg-[var(--card)] px-8 py-6 text-[var(--ink)]">
            <Upload className="size-6 text-[var(--ink-2)]" strokeWidth={1.75} />
            <div className="text-[14px] font-medium">{t`松开就加进来`}</div>
            <div className="text-[12px] text-[var(--ink-3)]">{t`什么文件都行，单个不超过 32 MB`}</div>
          </div>
        </div>
      )}
      {children}
    </div>
  );
}
