import { AlertCircle, FileText, Film, Loader2, Mic, RotateCcw, X } from "lucide-react";
import {
  formatByteSize,
  formatDurationClock,
  type DraftAttachmentItem,
} from "./useComposerAttachments";

function fileExtensionLabel(name: string): string {
  const dot = name.lastIndexOf(".");
  if (dot <= 0 || dot >= name.length - 1) return "FILE";
  return name.slice(dot + 1, dot + 6).toUpperCase();
}

export function AttachmentTray({
  items,
  onRemove,
  onRetry,
  onRetryTranscribe,
}: {
  items: DraftAttachmentItem[];
  onRemove: (localId: string) => void;
  onRetry: (localId: string) => void;
  onRetryTranscribe?: (item: DraftAttachmentItem) => void;
}) {
  if (items.length === 0) return null;

  return (
    <div
      className="mb-2 flex gap-2 overflow-x-auto pb-1 sm:flex-wrap sm:overflow-visible sm:pb-0"
      aria-label="待发送附件"
    >
      {items.map((item) => {
        const isImageTile = item.kindHint === "image" && item.previewUrl;
        const isError = item.status === "error";
        const isUploading = item.status === "uploading";
        const isTranscribing = item.status === "transcribing";
        const trStatus = item.attachment?.transcript?.status;
        const showTranscribeRetry =
          item.status === "ready" &&
          item.kindHint === "audio" &&
          (trStatus === "failed" || trStatus === "unavailable") &&
          Boolean(onRetryTranscribe);

        if (isImageTile) {
          return (
            <div
              key={item.localId}
              className={`group relative size-[62px] shrink-0 overflow-hidden rounded-[10px] border bg-inset ${
                isError ? "border-red/60" : "border-line"
              }`}
              title={isError ? `${item.name}：${item.error}` : `${item.name} · ${formatByteSize(item.sizeBytes)}`}
            >
              <img
                src={item.previewUrl}
                alt={item.name}
                className={`size-full object-cover ${isUploading || isError ? "opacity-55" : ""}`}
              />
              {isUploading && (
                <div className="absolute inset-x-1 bottom-1 h-1 overflow-hidden rounded-full bg-black/35">
                  <div
                    className="h-full bg-white transition-all duration-150"
                    style={{ width: `${Math.max(10, item.progress)}%` }}
                  />
                </div>
              )}
              {isError && (
                <button
                  type="button"
                  onClick={() => onRetry(item.localId)}
                  aria-label={`重试上传 ${item.name}`}
                  className="absolute inset-0 flex items-center justify-center bg-black/45 text-white"
                >
                  <RotateCcw className="size-3.5" />
                </button>
              )}
              <button
                type="button"
                onClick={() => onRemove(item.localId)}
                aria-label={`移除 ${item.name}`}
                className="absolute top-1 right-1 inline-flex size-4.5 items-center justify-center rounded-full bg-black/60 text-white transition-opacity hover:bg-black/80"
              >
                <X className="size-2.5" />
              </button>
            </div>
          );
        }

        const Icon =
          item.kindHint === "audio" ? Mic : item.kindHint === "video" ? Film : FileText;
        let subtitle = formatByteSize(item.sizeBytes);
        if (item.kindHint === "audio" && item.durationMs) {
          subtitle = `${formatDurationClock(item.durationMs)} · ${formatByteSize(item.sizeBytes)}`;
        }
        if (isUploading) subtitle = `上传中 ${item.progress}%`;
        else if (isTranscribing) subtitle = "正在转写语音…";
        else if (isError) subtitle = item.error || "上传失败";
        else if (trStatus === "ready") subtitle = `${formatDurationClock(item.durationMs)} · 已转写`;
        else if (trStatus === "failed") subtitle = "转写失败（已保留音频）";
        else if (trStatus === "unavailable") subtitle = "未配置语音识别（已保留音频）";

        return (
          <div
            key={item.localId}
            className={`relative flex max-w-[240px] shrink-0 items-center gap-2 rounded-[10px] border px-2.5 py-1.5 text-[12px] ${
              isError
                ? "border-red/50 bg-red-tint/40 text-ink"
                : "border-line bg-inset/75 text-ink"
            }`}
          >
            <span className="inline-flex size-8 shrink-0 flex-col items-center justify-center rounded-[7px] border border-line bg-surface text-ink-2">
              {isUploading || isTranscribing ? (
                <Loader2 className="size-3.5 animate-spin text-accent" />
              ) : isError ? (
                <AlertCircle className="size-3.5 text-red" />
              ) : item.kindHint === "file" ? (
                <span className="font-mono text-[8.5px] font-semibold tracking-tight">
                  {fileExtensionLabel(item.name)}
                </span>
              ) : (
                <Icon className="size-3.5" />
              )}
            </span>
            <div className="min-w-0 flex-1">
              <div className="truncate text-[12px] font-medium text-ink" title={item.name}>
                {item.name}
              </div>
              <div
                className={`truncate text-[10.5px] ${isError ? "text-red" : "text-ink-3"}`}
                title={subtitle}
              >
                {subtitle}
              </div>
            </div>
            {isError && !item.error?.includes("超过上限") && (
              <button
                type="button"
                onClick={() => onRetry(item.localId)}
                className="shrink-0 text-[11px] font-medium text-accent hover:underline"
              >
                重试
              </button>
            )}
            {showTranscribeRetry && (
              <button
                type="button"
                onClick={() => onRetryTranscribe?.(item)}
                className="shrink-0 text-[11px] font-medium text-accent hover:underline"
              >
                重试转写
              </button>
            )}
            <button
              type="button"
              onClick={() => onRemove(item.localId)}
              aria-label={`移除 ${item.name}`}
              className="shrink-0 rounded-full p-0.5 text-ink-3 transition-colors hover:bg-hover hover:text-ink"
            >
              <X className="size-3.5" />
            </button>
          </div>
        );
      })}
    </div>
  );
}
