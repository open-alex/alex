import { t } from "@lingui/core/macro";
import { Upload } from "lucide-react";
import { useRef, useState, type DragEvent, type ReactNode } from "react";

/** 文件拖到这一页的哪里都行，松开就进输入框。 */
export function DropFiles({ onFiles, className, children }: { onFiles: (files: FileList) => void; className: string; children: ReactNode }) {
  const [over, setOver] = useState(false);
  const depth = useRef(0);
  const withFiles = (then: () => void) => (e: DragEvent<HTMLDivElement>) => {
    if (!Array.from(e.dataTransfer.types).includes("Files")) return;
    e.preventDefault();
    then();
  };
  return (
    <div
      className={className}
      onDragEnter={withFiles(() => {
        depth.current += 1;
        setOver(true);
      })}
      onDragOver={withFiles(() => {})}
      onDragLeave={withFiles(() => {
        depth.current = Math.max(0, depth.current - 1);
        if (depth.current === 0) setOver(false);
      })}
      onDrop={(e) => {
        e.preventDefault();
        depth.current = 0;
        setOver(false);
        if (e.dataTransfer.files?.length > 0) onFiles(e.dataTransfer.files);
      }}
    >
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
