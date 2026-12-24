import { t } from "@lingui/core/macro";
import { Download, ExternalLink, FileAudio, FileText, FileVideo, Image as ImageIcon, Paperclip, X } from "lucide-react";
import { useState } from "react";
import { api, type MessageAttachment } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { Spinner } from "@/components/affect/spinner-clean";

const SAFE_INLINE_IMAGE_TYPES = new Set([
  "image/png",
  "image/jpeg",
  "image/webp",
  "image/gif",
]);

export function isSafeInlineImage(mime?: string): boolean {
  return SAFE_INLINE_IMAGE_TYPES.has((mime ?? "").toLowerCase().split(";")[0].trim());
}

export function isAudioMime(mime?: string): boolean {
  return (mime ?? "").toLowerCase().startsWith("audio/");
}

export function isVideoMime(mime?: string): boolean {
  return (mime ?? "").toLowerCase().startsWith("video/");
}

export function isPdfMime(mime?: string): boolean {
  return (mime ?? "").toLowerCase().split(";")[0].trim() === "application/pdf";
}

export function formatBytes(bytes?: number): string {
  if (!bytes || bytes <= 0) return "0 B";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export interface PendingAttachment {
  localId: string;
  file: Pick<File, "name" | "type" | "size">;
  previewUrl?: string;
  assetId?: string;
  uploading: boolean;
  /** 这个文件本身不能传的原因，再传一次也一样。 */
  unfit?: string;
  error?: string;
}

export function PendingAttachmentChips({
  items,
  onRemove,
}: {
  items: PendingAttachment[];
  onRemove: (item: PendingAttachment) => void;
}) {
  if (items.length === 0) return null;
  // 发送按钮在这时按不动，得说出在等什么。
  const holding = items.some((it) => it.error)
    ? t`没传上的附件不会悄悄丢掉，移除它才能发送。`
    : items.some((it) => it.uploading)
      ? t`附件传完就能发送。`
      : "";

  return (
    <div className="flex flex-wrap gap-1.5 px-1 pb-1.5" data-pending-attachments>
      {items.map((it) => {
        const mime = it.file.type;
        // 刷新后只剩编号，用 Hub 上那一份预览。
        const picture = isSafeInlineImage(mime) && (it.previewUrl ?? (it.assetId && api.assetInlineUrl(it.assetId)));
        return (
          <div
            key={it.localId}
            className={`flex max-w-[230px] items-center gap-2 rounded-lg border px-2 py-1 text-[11.5px] ${
              it.error
                ? "border-[var(--danger)]/40 bg-[var(--danger-soft)] text-[var(--danger-fg)]"
                : "border-[var(--border)] bg-[var(--sunken)] text-[var(--ink-2)]"
            }`}
          >
            {it.uploading ? (
              <Spinner size={12} />
            ) : picture ? (
              <img
                src={picture}
                alt={it.file.name}
                className="size-7 shrink-0 rounded object-cover"
              />
            ) : isAudioMime(mime) ? (
              <FileAudio className="size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
            ) : isVideoMime(mime) ? (
              <FileVideo className="size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
            ) : isSafeInlineImage(mime) ? (
              <ImageIcon className="size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
            ) : (
              <Paperclip className="size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
            )}

            <div className="min-w-0 flex-1">
              <div className="truncate font-medium text-[var(--ink)]">{it.file.name}</div>
              {it.error ? (
                <div className="text-[11px] leading-4">{it.error}</div>
              ) : (
                <div className="truncate font-mono text-[10px] text-[var(--ink-3)]">
                  {it.uploading ? t`上传中…` : formatBytes(it.file.size)}
                </div>
              )}
            </div>

            <button
              type="button"
              onClick={() => onRemove(it)}
              aria-label={t`移除 ${it.file.name}`}
              className="rounded p-0.5 text-[var(--ink-3)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
            >
              <X className="size-3" strokeWidth={1.75} />
            </button>
          </div>
        );
      })}
      {holding && <p role="status" className="m-0 w-full text-[11.5px] text-[var(--ink-2)]">{holding}</p>}
    </div>
  );
}

export function MessageAttachments({
  attachments,
  align = "start",
}: {
  attachments?: MessageAttachment[] | null;
  align?: "start" | "end";
}) {
  const [lightbox, setLightbox] = useState<MessageAttachment | null>(null);
  if (!attachments || attachments.length === 0) return null;

  const images = attachments.filter((a) => isSafeInlineImage(a.content_type));
  const others = attachments.filter((a) => !isSafeInlineImage(a.content_type));

  return (
    <div
      className={`flex flex-col gap-2 ${align === "end" ? "items-end" : "items-start"}`}
      data-message-attachments
    >
      {images.length > 0 && (
        <div className={`flex flex-wrap gap-2 ${align === "end" ? "justify-end" : "justify-start"}`}>
          {images.map((img) => {
            const inlineUrl = api.assetInlineUrl(img.id);
            return (
              <button
                key={img.id}
                type="button"
                onClick={() => setLightbox(img)}
                className="group relative overflow-hidden rounded-lg border border-[var(--border)] bg-[var(--sunken)] transition-colors hover:border-[var(--border-strong)]"
                title={t`预览 ${img.name}`}
              >
                <img
                  src={inlineUrl}
                  alt={img.name}
                  loading="lazy"
                  className="block max-h-64 max-w-[280px] object-cover"
                />
              </button>
            );
          })}
        </div>
      )}

      {others.map((att) => {
        const inlineUrl = api.assetInlineUrl(att.id);
        const downloadUrl = api.assetDownloadUrl(att.id);

        if (isAudioMime(att.content_type)) {
          return (
            <div
              key={att.id}
              className="flex w-full max-w-sm flex-col gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--card)] p-2.5"
            >
              <div className="flex items-center justify-between gap-2 text-[11.5px]">
                <span className="flex min-w-0 items-center gap-1.5 text-[var(--ink)]">
                  <FileAudio className="size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                  <span className="truncate font-medium">{att.name}</span>
                </span>
                <span className="shrink-0 font-mono text-[10.5px] text-[var(--ink-3)] tabular-nums">
                  {formatBytes(att.size_bytes)}
                </span>
              </div>
              <audio controls preload="metadata" className="w-full max-w-sm">
                <source src={inlineUrl} type={att.content_type} />
              </audio>
            </div>
          );
        }

        if (isVideoMime(att.content_type)) {
          return (
            <div
              key={att.id}
              className="flex max-w-full flex-col gap-1.5 overflow-hidden rounded-lg border border-[var(--border)] bg-[var(--card)] p-2"
            >
              <video
                controls
                preload="metadata"
                className="max-h-72 max-w-full rounded-md border border-[var(--hairline)]"
              >
                <source src={inlineUrl} type={att.content_type} />
              </video>
              <div className="flex items-center justify-between gap-2 px-0.5 text-[11px] text-[var(--ink-3)]">
                <span className="truncate">{att.name}</span>
                <span className="shrink-0 font-mono tabular-nums">{formatBytes(att.size_bytes)}</span>
              </div>
            </div>
          );
        }

        const isPdf = isPdfMime(att.content_type);
        return (
          <div
            key={att.id}
            className="flex max-w-sm items-center gap-2.5 rounded-lg border border-[var(--border)] bg-[var(--card)] px-3 py-2 text-[12px]"
          >
            <FileText className="size-4 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
            <div className="min-w-0 flex-1">
              <div className="truncate font-medium text-[var(--ink)]">{att.name}</div>
              <div className="font-mono text-[10.5px] text-[var(--ink-3)] tabular-nums">
                {formatBytes(att.size_bytes)}
              </div>
            </div>
            <div className="flex shrink-0 items-center gap-1">
              {isPdf && (
                <a
                  href={inlineUrl}
                  target="_blank"
                  rel="noreferrer"
                  aria-label={t`预览 ${att.name}`}
                  className="inline-flex h-6 items-center gap-1 rounded px-1.5 text-[11px] text-[var(--ink-2)] no-underline hover:bg-[var(--fill)] hover:text-[var(--ink)]"
                >
                  <ExternalLink className="size-3" strokeWidth={1.75} />{t`预览`}</a>
              )}
              <a
                href={downloadUrl}
                download={att.name}
                aria-label={t`下载 ${att.name}`}
                className="inline-flex h-6 items-center gap-1 rounded px-1.5 text-[11px] text-[var(--ink-2)] no-underline hover:bg-[var(--fill)] hover:text-[var(--ink)]"
              >
                <Download className="size-3" strokeWidth={1.75} />{t`下载`}</a>
            </div>
          </div>
        );
      })}

      <Dialog
        open={lightbox !== null}
        onOpenChange={(open) => {
          if (!open) setLightbox(null);
        }}
        title={lightbox?.name ?? t`图片预览`}
        description={lightbox ? formatBytes(lightbox.size_bytes) : undefined}
        size="lg"
        footer={
          lightbox ? (
            <div className="flex items-center gap-2">
              <Button variant="secondary" size="sm" onClick={() => setLightbox(null)}>{t`关闭`}</Button>
              <a
                href={api.assetDownloadUrl(lightbox.id)}
                download={lightbox.name}
                className="inline-flex h-7 items-center gap-1.5 rounded-[7px] bg-[var(--primary)] px-3 text-[12px] font-medium text-[var(--on-primary)] no-underline hover:opacity-90"
              >
                <Download className="size-3.5" strokeWidth={1.75} />{t`下载原图`}</a>
            </div>
          ) : undefined
        }
      >
        {lightbox && (
          <div className="flex items-center justify-center overflow-hidden rounded-lg bg-[var(--sunken)] p-2">
            <img
              src={api.assetInlineUrl(lightbox.id)}
              alt={lightbox.name}
              className="max-h-[70vh] max-w-full rounded object-contain"
            />
          </div>
        )}
      </Dialog>
    </div>
  );
}
