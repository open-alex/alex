import { t } from "@lingui/core/macro";
import { Download, Eye, FileAudio, FileText } from "lucide-react";
import { useState } from "react";
import { api, type MessageAttachment } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { openPreview } from "@/components/preview/opened";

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

/** 点开看一张图的原样。 */
export function PictureDialog({ picture, onClose }: { picture: { name: string; size?: number; src: string; download?: string } | null; onClose: () => void }) {
  return (
    <Dialog
      open={picture !== null}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={picture?.name ?? t`图片预览`}
      description={picture ? formatBytes(picture.size) : undefined}
      size="lg"
      footer={
        picture ? (
          <div className="flex items-center gap-2">
            <Button variant="secondary" size="sm" onClick={onClose}>{t`关闭`}</Button>
            {picture.download && (
              <a
                href={picture.download}
                download={picture.name}
                className="inline-flex h-7 items-center gap-1.5 rounded-[7px] bg-[var(--primary)] px-3 text-[12px] font-medium text-[var(--on-primary)] no-underline hover:opacity-90"
              >
                <Download className="size-3.5" strokeWidth={1.75} />{t`下载原图`}</a>
            )}
          </div>
        ) : undefined
      }
    >
      {picture && (
        <div className="flex items-center justify-center overflow-hidden rounded-lg bg-[var(--sunken)] p-2">
          <img src={picture.src} alt={picture.name} className="max-h-[70vh] max-w-full rounded object-contain" />
        </div>
      )}
    </Dialog>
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
              <button
                type="button"
                onClick={() => openPreview({ asset: att.id, name: att.name })}
                aria-label={t`预览 ${att.name}`}
                className="inline-flex h-6 items-center gap-1 rounded px-1.5 text-[11px] text-[var(--ink-2)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
              >
                <Eye className="size-3" strokeWidth={1.75} />{t`预览`}</button>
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

      <PictureDialog onClose={() => setLightbox(null)}
        picture={lightbox && { name: lightbox.name, size: lightbox.size_bytes, src: api.assetInlineUrl(lightbox.id), download: api.assetDownloadUrl(lightbox.id) }} />
    </div>
  );
}
