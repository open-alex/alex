import { useEffect, useMemo, useState } from "react";
import {
  ChevronLeft,
  ChevronRight,
  Download,
  FileText,
  Film,
  Loader2,
  MessagesSquare,
  Mic,
  Play,
  RotateCcw,
  X,
} from "lucide-react";
import {
  api,
  artifactDownloadUrl,
  artifactInlineUrl,
  type InputAttachmentDTO,
} from "../../api/client";
import { MarkdownText } from "./MarkdownText";
import { formatByteSize, formatDurationClock } from "./useComposerAttachments";

const INLINE_IMAGE_TYPES = new Set([
  "image/png",
  "image/jpeg",
  "image/webp",
  "image/gif",
]);

function isInlineImage(att: InputAttachmentDTO): boolean {
  const base = (att.media_type || "").split(";", 1)[0].trim().toLowerCase();
  return att.kind === "image" && INLINE_IMAGE_TYPES.has(base);
}

function extLabel(name: string): string {
  const dot = name.lastIndexOf(".");
  if (dot <= 0 || dot >= name.length - 1) return "FILE";
  return name.slice(dot + 1, dot + 6).toUpperCase();
}

export function TurnAttachments({
  attachments,
  spaceId,
  onPreview,
  retryingArtifactId,
  onRetryTranscribe,
}: {
  attachments?: InputAttachmentDTO[];
  spaceId?: string;
  onPreview?: (file: InputAttachmentDTO) => void;
  retryingArtifactId?: string | null;
  onRetryTranscribe?: (artifactId: string) => void;
}) {
  const [lightboxIdx, setLightboxIdx] = useState<number | null>(null);
  const [activeVideo, setActiveVideo] = useState<InputAttachmentDTO | null>(null);
  const [activeForward, setActiveForward] = useState<InputAttachmentDTO | null>(null);
  const [forwardBody, setForwardBody] = useState<string>("");
  const [forwardLoading, setForwardLoading] = useState(false);
  const [forwardErr, setForwardErr] = useState<string | null>(null);

  const grouped = useMemo(() => {
    const list = attachments ?? [];
    const images: InputAttachmentDTO[] = [];
    const audios: InputAttachmentDTO[] = [];
    const videos: InputAttachmentDTO[] = [];
    const forwards: InputAttachmentDTO[] = [];
    const files: InputAttachmentDTO[] = [];
    for (const att of list) {
      if (isInlineImage(att)) images.push(att);
      else if (att.kind === "audio") audios.push(att);
      else if (att.kind === "video") videos.push(att);
      else if (att.kind === "forward") forwards.push(att);
      else files.push(att);
    }
    return { images, audios, videos, forwards, files };
  }, [attachments]);

  useEffect(() => {
    if (lightboxIdx === null && !activeVideo && !activeForward) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setLightboxIdx(null);
        setActiveVideo(null);
        setActiveForward(null);
      } else if (lightboxIdx !== null && grouped.images.length > 1) {
        if (e.key === "ArrowLeft") {
          setLightboxIdx((i) => (i === null ? null : (i - 1 + grouped.images.length) % grouped.images.length));
        } else if (e.key === "ArrowRight") {
          setLightboxIdx((i) => (i === null ? null : (i + 1) % grouped.images.length));
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [activeForward, activeVideo, grouped.images.length, lightboxIdx]);

  const openForwardModal = (att: InputAttachmentDTO) => {
    setActiveForward(att);
    setForwardBody("");
    setForwardErr(null);
    setForwardLoading(true);
    api
      .getArtifactText(att.artifact_id, spaceId)
      .then((txt) => setForwardBody(txt))
      .catch((err: unknown) =>
        setForwardErr(err instanceof Error ? err.message : "加载合并转发记录失败"),
      )
      .finally(() => setForwardLoading(false));
  };

  if (!attachments || attachments.length === 0) return null;

  const visibleImages = grouped.images.slice(0, 6);
  const overflowCount = Math.max(0, grouped.images.length - visibleImages.length);
  const gridCls =
    visibleImages.length === 1
      ? "grid-cols-1 max-w-[320px]"
      : visibleImages.length === 2 || visibleImages.length === 4
        ? "grid-cols-2 max-w-[360px]"
        : "grid-cols-3 max-w-[400px]";

  const currentImage = lightboxIdx !== null ? grouped.images[lightboxIdx] : null;

  return (
    <div className="space-y-2">
      {visibleImages.length > 0 && (
        <div className={`grid gap-1.5 ${gridCls}`}>
          {visibleImages.map((img, idx) => {
            const isOverflowTile = overflowCount > 0 && idx === visibleImages.length - 1;
            const url = artifactInlineUrl(img.artifact_id, spaceId);
            return (
              <button
                key={`${img.artifact_id}-${idx}`}
                type="button"
                onClick={() => (onPreview ? onPreview(img) : setLightboxIdx(idx))}
                className={`group relative overflow-hidden rounded-[10px] border border-line bg-surface text-left ${
                  visibleImages.length === 1 ? "max-h-[260px]" : "aspect-square"
                }`}
              >
                <img
                  src={url}
                  alt={img.name}
                  loading="lazy"
                  className={`size-full object-cover transition-transform duration-150 group-hover:scale-[1.02] ${
                    visibleImages.length === 1 ? "max-h-[260px]" : ""
                  }`}
                />
                {isOverflowTile && (
                  <span className="absolute inset-0 flex items-center justify-center bg-black/55 text-[16px] font-semibold text-white">
                    +{overflowCount + 1}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      )}

      {grouped.audios.length > 0 && (
        <div className="space-y-1.5">
          {grouped.audios.map((aud, idx) => {
            const url = artifactInlineUrl(aud.artifact_id, spaceId);
            const tr = aud.transcript;
            const retrying = retryingArtifactId === aud.artifact_id;
            return (
              <div
                key={`${aud.artifact_id}-${idx}`}
                className="w-full min-w-[230px] max-w-[380px] space-y-1.5 rounded-[10px] border border-line bg-surface px-3 py-2 text-[12px]"
              >
                <div className="flex items-center justify-between gap-2 text-[11px] text-ink-3">
                  <span className="inline-flex min-w-0 items-center gap-1.5 font-medium text-ink-2">
                    <Mic className="size-3 shrink-0" />
                    <span className="truncate">{aud.name}</span>
                  </span>
                  <span className="shrink-0 tabular-nums">
                    {aud.duration_ms ? formatDurationClock(aud.duration_ms) : formatByteSize(aud.size_bytes)}
                  </span>
                </div>
                <audio controls preload="metadata" src={url} className="h-8 w-full" />
                {tr?.status === "ready" && tr.text && (
                  <p className="border-t border-line-soft pt-1.5 text-[12.5px] leading-relaxed text-ink">
                    {tr.text}
                  </p>
                )}
                {(tr?.status === "failed" || tr?.status === "unavailable") && (
                  <div className="flex items-center justify-between gap-2 border-t border-line-soft pt-1.5 text-[11px] text-ink-3">
                    <span className="truncate" title={tr.error}>
                      {tr.error || (tr.status === "unavailable" ? "未配置语音识别服务" : "语音转写失败")}
                    </span>
                    {onRetryTranscribe && (
                      <button
                        type="button"
                        disabled={retrying}
                        onClick={() => onRetryTranscribe(aud.artifact_id)}
                        className="inline-flex shrink-0 items-center gap-1 font-medium text-accent hover:underline disabled:opacity-50"
                      >
                        {retrying ? (
                          <Loader2 className="size-3 animate-spin" />
                        ) : (
                          <RotateCcw className="size-3" />
                        )}
                        重试转写
                      </button>
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}

      {grouped.videos.length > 0 && (
        <div className="flex flex-wrap gap-2">
          {grouped.videos.map((vid, idx) => (
            <button
              key={`${vid.artifact_id}-${idx}`}
              type="button"
              onClick={() => setActiveVideo(vid)}
              className="group relative flex h-[132px] w-[220px] flex-col justify-end overflow-hidden rounded-[10px] border border-line bg-black/85 text-left"
            >
              {vid.poster_artifact_id ? (
                <img
                  src={artifactInlineUrl(vid.poster_artifact_id, spaceId)}
                  alt={vid.name}
                  loading="lazy"
                  className="absolute inset-0 size-full object-cover opacity-80 transition-opacity group-hover:opacity-95"
                />
              ) : (
                <Film className="absolute top-1/2 left-1/2 size-8 -translate-x-1/2 -translate-y-1/2 text-white/35" />
              )}
              <span className="absolute top-1/2 left-1/2 inline-flex size-9 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full bg-black/65 text-white shadow-sm">
                <Play className="ml-0.5 size-4 fill-current" />
              </span>
              <span className="relative z-10 flex items-center justify-between gap-2 bg-gradient-to-t from-black/80 to-transparent px-2.5 py-1.5 text-[11px] text-white">
                <span className="truncate">{vid.name}</span>
                <span className="shrink-0 tabular-nums opacity-85">
                  {vid.duration_ms ? formatDurationClock(vid.duration_ms) : formatByteSize(vid.size_bytes)}
                </span>
              </span>
            </button>
          ))}
        </div>
      )}

      {grouped.forwards.length > 0 && (
        <div className="space-y-1.5">
          {grouped.forwards.map((fwd, idx) => (
            <button
              key={`${fwd.artifact_id}-${idx}`}
              type="button"
              onClick={() => openForwardModal(fwd)}
              className="block w-full min-w-[220px] max-w-[380px] rounded-[10px] border border-line bg-surface px-3 py-2 text-left transition-colors hover:bg-hover"
            >
              <div className="flex items-center justify-between gap-2 text-[12px] font-medium text-ink">
                <span className="inline-flex items-center gap-1.5">
                  <MessagesSquare className="size-3.5 text-ink-3" />
                  <span>合并转发的聊天记录</span>
                </span>
                {typeof fwd.forward_count === "number" && fwd.forward_count > 0 && (
                  <span className="text-[11px] font-normal text-ink-3">
                    {fwd.forward_count} 条
                  </span>
                )}
              </div>
              {fwd.forward_preview && fwd.forward_preview.length > 0 && (
                <div className="mt-1 space-y-0.5 border-l-2 border-line pl-2 text-[11.5px] text-ink-3">
                  {fwd.forward_preview.slice(0, 2).map((line, i) => (
                    <div key={i} className="truncate">
                      {line}
                    </div>
                  ))}
                </div>
              )}
              <div className="mt-1 text-[11px] text-accent">查看记录 →</div>
            </button>
          ))}
        </div>
      )}

      {grouped.files.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {grouped.files.map((file, idx) => (
            <a
              key={`${file.artifact_id}-${idx}`}
              href={artifactDownloadUrl(file.artifact_id, spaceId)}
              download={file.name}
              onClick={
                onPreview
                  ? (e) => {
                      e.preventDefault();
                      onPreview(file);
                    }
                  : undefined
              }
              className="inline-flex max-w-[260px] items-center gap-2 rounded-[9px] border border-line bg-surface px-2.5 py-1.5 text-[12px] text-ink transition-colors hover:bg-hover"
            >
              <span className="inline-flex h-6 min-w-[34px] shrink-0 items-center justify-center rounded-[5px] bg-inset px-1 font-mono text-[9px] font-semibold text-ink-2">
                {file.name.includes(".") ? extLabel(file.name) : <FileText className="size-3" />}
              </span>
              <span className="min-w-0 flex-1">
                <span className="block truncate font-medium leading-tight">{file.name}</span>
                <span className="block text-[10.5px] text-ink-3">
                  {formatByteSize(file.size_bytes)}
                </span>
              </span>
              {onPreview ? (
                <FileText className="size-3.5 shrink-0 text-ink-3" />
              ) : (
                <Download className="size-3.5 shrink-0 text-ink-3" />
              )}
            </a>
          ))}
        </div>
      )}

      {/* Image Lightbox */}
      {currentImage && lightboxIdx !== null && (
        <div
          className="fixed inset-0 z-50 flex flex-col items-center justify-center bg-black/85 p-4"
          role="dialog"
          aria-modal="true"
          aria-label={currentImage.name}
          onClick={() => setLightboxIdx(null)}
        >
          <div
            className="absolute top-3 right-3 left-3 flex items-center justify-between gap-3 text-[12.5px] text-white/90"
            onClick={(e) => e.stopPropagation()}
          >
            <span className="truncate">
              {currentImage.name}
              {grouped.images.length > 1 ? ` (${lightboxIdx + 1}/${grouped.images.length})` : ""}
            </span>
            <div className="flex shrink-0 items-center gap-2">
              <a
                href={artifactDownloadUrl(currentImage.artifact_id, spaceId)}
                download={currentImage.name}
                className="inline-flex items-center gap-1 rounded-full bg-white/15 px-3 py-1 text-[12px] hover:bg-white/25"
              >
                <Download className="size-3.5" />
                下载
              </a>
              <button
                type="button"
                onClick={() => setLightboxIdx(null)}
                aria-label="关闭预览"
                className="inline-flex size-8 items-center justify-center rounded-full bg-white/15 hover:bg-white/25"
              >
                <X className="size-4" />
              </button>
            </div>
          </div>
          {grouped.images.length > 1 && (
            <>
              <button
                type="button"
                aria-label="上一张"
                onClick={(e) => {
                  e.stopPropagation();
                  setLightboxIdx((lightboxIdx - 1 + grouped.images.length) % grouped.images.length);
                }}
                className="absolute left-3 inline-flex size-9 items-center justify-center rounded-full bg-white/15 text-white hover:bg-white/25"
              >
                <ChevronLeft className="size-5" />
              </button>
              <button
                type="button"
                aria-label="下一张"
                onClick={(e) => {
                  e.stopPropagation();
                  setLightboxIdx((lightboxIdx + 1) % grouped.images.length);
                }}
                className="absolute right-3 inline-flex size-9 items-center justify-center rounded-full bg-white/15 text-white hover:bg-white/25"
              >
                <ChevronRight className="size-5" />
              </button>
            </>
          )}
          <img
            src={artifactInlineUrl(currentImage.artifact_id, spaceId)}
            alt={currentImage.name}
            onClick={(e) => e.stopPropagation()}
            className="max-h-[84vh] max-w-[92vw] rounded-[8px] object-contain"
          />
        </div>
      )}

      {/* Video Player Modal */}
      {activeVideo && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/85 p-4"
          role="dialog"
          aria-modal="true"
          aria-label={activeVideo.name}
          onClick={() => setActiveVideo(null)}
        >
          <div
            className="w-full max-w-[820px] space-y-2 rounded-[12px] bg-surface p-3 shadow-overlay"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between gap-2 text-[13px] font-medium text-ink">
              <span className="truncate">{activeVideo.name}</span>
              <div className="flex shrink-0 items-center gap-2">
                <a
                  href={artifactDownloadUrl(activeVideo.artifact_id, spaceId)}
                  download={activeVideo.name}
                  className="inline-flex items-center gap-1 text-[12px] font-normal text-ink-2 hover:text-ink"
                >
                  <Download className="size-3.5" />
                  下载
                </a>
                <button
                  type="button"
                  onClick={() => setActiveVideo(null)}
                  aria-label="关闭视频"
                  className="inline-flex size-7 items-center justify-center rounded-full text-ink-3 hover:bg-hover hover:text-ink"
                >
                  <X className="size-4" />
                </button>
              </div>
            </div>
            <video
              controls
              autoPlay
              poster={
                activeVideo.poster_artifact_id
                  ? artifactInlineUrl(activeVideo.poster_artifact_id, spaceId)
                  : undefined
              }
              src={artifactInlineUrl(activeVideo.artifact_id, spaceId)}
              className="max-h-[72vh] w-full rounded-[8px] bg-black"
            />
            {activeVideo.transcript?.status === "ready" && activeVideo.transcript.text && (
              <div className="max-h-28 overflow-y-auto rounded-[8px] bg-inset px-3 py-2 text-[12px] leading-relaxed text-ink-2">
                {activeVideo.transcript.text}
              </div>
            )}
          </div>
        </div>
      )}

      {/* Merge-Forward Reader Modal */}
      {activeForward && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4"
          role="dialog"
          aria-modal="true"
          aria-label="合并转发聊天记录"
          onClick={() => setActiveForward(null)}
        >
          <div
            className="flex max-h-[82vh] w-full max-w-[680px] flex-col overflow-hidden rounded-[14px] border border-line bg-surface shadow-overlay"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between gap-2 border-b border-line px-4 py-3">
              <div className="flex min-w-0 items-center gap-2 text-[13.5px] font-semibold text-ink">
                <MessagesSquare className="size-4 shrink-0 text-ink-3" />
                <span className="truncate">合并转发的聊天记录</span>
                {typeof activeForward.forward_count === "number" && activeForward.forward_count > 0 && (
                  <span className="text-[12px] font-normal text-ink-3">
                    · {activeForward.forward_count} 条
                  </span>
                )}
              </div>
              <button
                type="button"
                onClick={() => setActiveForward(null)}
                aria-label="关闭聊天记录"
                className="inline-flex size-7 items-center justify-center rounded-full text-ink-3 hover:bg-hover hover:text-ink"
              >
                <X className="size-4" />
              </button>
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3 text-[13px] leading-relaxed text-ink">
              {forwardLoading ? (
                <div className="flex items-center justify-center gap-2 py-10 text-ink-3">
                  <Loader2 className="size-4 animate-spin" />
                  <span>正在加载记录…</span>
                </div>
              ) : forwardErr ? (
                <div className="py-8 text-center text-red">{forwardErr}</div>
              ) : (
                <MarkdownText text={forwardBody || "（无正文内容）"} />
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
