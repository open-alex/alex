import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { api, type InputAttachmentDTO } from "../../api/client";

export const MAX_ATTACHMENTS_PER_MESSAGE = 10;
export const MAX_FILE_ATTACHMENT_BYTES = 16 * 1024 * 1024;
export const MAX_VIDEO_ATTACHMENT_BYTES = 50 * 1024 * 1024;
const MAX_CONCURRENT_UPLOADS = 3;

export type DraftAttachmentStatus = "uploading" | "transcribing" | "ready" | "error";

export interface DraftAttachmentItem {
  localId: string;
  file: Blob;
  name: string;
  mediaType: string;
  sizeBytes: number;
  kindHint: "image" | "audio" | "video" | "file";
  origin: "web" | "web_mic";
  durationMs?: number;
  previewUrl?: string;
  progress: number;
  status: DraftAttachmentStatus;
  error?: string;
  attachment?: InputAttachmentDTO;
}

function guessKind(file: Blob, name: string): "image" | "audio" | "video" | "file" {
  const mt = (file.type || "").toLowerCase();
  const lower = name.toLowerCase();
  if (
    mt === "image/png" ||
    mt === "image/jpeg" ||
    mt === "image/webp" ||
    mt === "image/gif" ||
    /\.(png|jpe?g|webp|gif)$/.test(lower)
  ) {
    return "image";
  }
  if (mt.startsWith("audio/") || /\.(mp3|wav|m4a|ogg|opus|webm|aac|flac)$/.test(lower)) {
    return "audio";
  }
  if (mt.startsWith("video/") || /\.(mp4|mov|mkv|avi|m4v)$/.test(lower)) {
    return "video";
  }
  return "file";
}

function makeLocalId(): string {
  return `att-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
}

export function formatByteSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function formatDurationClock(ms?: number): string {
  if (!ms || ms <= 0) return "0:00";
  const totalSec = Math.max(1, Math.round(ms / 1000));
  const mins = Math.floor(totalSec / 60);
  const secs = totalSec % 60;
  return `${mins}:${secs.toString().padStart(2, "0")}`;
}

export function useComposerAttachments(
  draftKey: string,
  spaceId: string,
  onNotify?: (kind: "info" | "success" | "error", msg: string) => void,
) {
  const [byKey, setByKey] = useState<Record<string, DraftAttachmentItem[]>>({});
  const controllersRef = useRef<Map<string, AbortController>>(new Map());
  const previewUrlsRef = useRef<Set<string>>(new Set());
  const inFlightRef = useRef(0);
  const queueRef = useRef<Array<() => void>>([]);
  const byKeyRef = useRef(byKey);
  byKeyRef.current = byKey;

  useEffect(() => {
    const controllers = controllersRef.current;
    const urls = previewUrlsRef.current;
    return () => {
      for (const ctrl of controllers.values()) ctrl.abort();
      controllers.clear();
      for (const u of urls) URL.revokeObjectURL(u);
      urls.clear();
    };
  }, []);

  const pumpQueue = useCallback(() => {
    while (inFlightRef.current < MAX_CONCURRENT_UPLOADS && queueRef.current.length > 0) {
      const task = queueRef.current.shift();
      if (!task) break;
      inFlightRef.current += 1;
      task();
    }
  }, []);

  const updateItem = useCallback(
    (key: string, localId: string, patch: Partial<DraftAttachmentItem>) => {
      setByKey((prev) => {
        const list = prev[key];
        if (!list) return prev;
        let changed = false;
        const next = list.map((it) => {
          if (it.localId !== localId) return it;
          changed = true;
          return { ...it, ...patch };
        });
        return changed ? { ...prev, [key]: next } : prev;
      });
    },
    [],
  );

  const enqueueUpload = useCallback(
    (
      key: string,
      targetSpaceId: string,
      item: DraftAttachmentItem,
      opts?: {
        transcribe?: boolean;
        onUploaded?: (att: InputAttachmentDTO) => void | Promise<void>;
      },
    ) => {
      const run = () => {
        const ctrl = new AbortController();
        controllersRef.current.set(item.localId, ctrl);
        const isVideo = item.kindHint === "video";
        api
          .uploadAttachment(targetSpaceId, item.file, {
            filename: item.name,
            origin: item.origin,
            durationMs: item.durationMs,
            transcribe: opts?.transcribe,
            processVideo: isVideo,
            signal: ctrl.signal,
            onProgress: (pct) => {
              updateItem(key, item.localId, {
                progress: pct,
                status: pct >= 99 && opts?.transcribe ? "transcribing" : "uploading",
              });
            },
          })
          .then(async (att) => {
            updateItem(key, item.localId, {
              status: "ready",
              progress: 100,
              error: undefined,
              attachment: att,
              durationMs: att.duration_ms ?? item.durationMs,
            });
            await opts?.onUploaded?.(att);
          })
          .catch((err: unknown) => {
            if (err instanceof DOMException && err.name === "AbortError") {
              return;
            }
            const msg = err instanceof Error ? err.message : "上传失败";
            updateItem(key, item.localId, {
              status: "error",
              error: msg,
            });
          })
          .finally(() => {
            controllersRef.current.delete(item.localId);
            inFlightRef.current = Math.max(0, inFlightRef.current - 1);
            pumpQueue();
          });
      };
      queueRef.current.push(run);
      pumpQueue();
    },
    [pumpQueue, updateItem],
  );

  const addFiles = useCallback(
    (
      files: FileList | File[],
      opts?: {
        origin?: "web" | "web_mic";
        durationMs?: number;
        transcribe?: boolean;
        onUploaded?: (att: InputAttachmentDTO) => void | Promise<void>;
      },
    ): DraftAttachmentItem[] => {
      const incoming = Array.from(files);
      if (incoming.length === 0) return [];
      const current = byKeyRef.current[draftKey] ?? [];
      const available = MAX_ATTACHMENTS_PER_MESSAGE - current.length;
      if (available <= 0) {
        onNotify?.("error", `单条消息最多添加 ${MAX_ATTACHMENTS_PER_MESSAGE} 个附件`);
        return [];
      }
      const accepted = incoming.slice(0, available);
      if (incoming.length > available) {
        onNotify?.("info", `单条消息最多 ${MAX_ATTACHMENTS_PER_MESSAGE} 个附件，已忽略多余文件`);
      }

      const created: DraftAttachmentItem[] = [];
      for (const file of accepted) {
        const name = file.name?.trim() || "attachment.bin";
        const kindHint = opts?.origin === "web_mic" ? "audio" : guessKind(file, name);
        const cap =
          kindHint === "video" ? MAX_VIDEO_ATTACHMENT_BYTES : MAX_FILE_ATTACHMENT_BYTES;
        if (file.size === 0) {
          onNotify?.("error", `${name} 是空文件，已跳过`);
          continue;
        }
        let previewUrl: string | undefined;
        if (kindHint === "image" || kindHint === "audio" || kindHint === "video") {
          previewUrl = URL.createObjectURL(file);
          previewUrlsRef.current.add(previewUrl);
        }
        const overCap = file.size > cap;
        const item: DraftAttachmentItem = {
          localId: makeLocalId(),
          file,
          name,
          mediaType: file.type || "application/octet-stream",
          sizeBytes: file.size,
          kindHint,
          origin: opts?.origin ?? "web",
          durationMs: opts?.durationMs,
          previewUrl,
          progress: 0,
          status: overCap ? "error" : "uploading",
          error: overCap
            ? `超过上限（最大 ${Math.round(cap / (1024 * 1024))} MB）`
            : undefined,
        };
        created.push(item);
      }

      if (created.length === 0) return [];
      setByKey((prev) => ({
        ...prev,
        [draftKey]: [...(prev[draftKey] ?? []), ...created],
      }));
      for (const item of created) {
        if (item.status === "uploading") {
          enqueueUpload(draftKey, spaceId, item, {
            transcribe: opts?.transcribe,
            onUploaded: opts?.onUploaded,
          });
        }
      }
      return created;
    },
    [draftKey, enqueueUpload, onNotify, spaceId],
  );

  const removeItem = useCallback(
    (localId: string) => {
      const ctrl = controllersRef.current.get(localId);
      if (ctrl) {
        ctrl.abort();
        controllersRef.current.delete(localId);
      }
      setByKey((prev) => {
        const list = prev[draftKey];
        if (!list) return prev;
        const target = list.find((it) => it.localId === localId);
        if (target?.previewUrl) {
          URL.revokeObjectURL(target.previewUrl);
          previewUrlsRef.current.delete(target.previewUrl);
        }
        return {
          ...prev,
          [draftKey]: list.filter((it) => it.localId !== localId),
        };
      });
    },
    [draftKey],
  );

  const retryItem = useCallback(
    (
      localId: string,
      opts?: {
        transcribe?: boolean;
        onUploaded?: (att: InputAttachmentDTO) => void | Promise<void>;
      },
    ) => {
      const list = byKeyRef.current[draftKey] ?? [];
      const target = list.find((it) => it.localId === localId);
      if (!target) return;
      const cap =
        target.kindHint === "video" ? MAX_VIDEO_ATTACHMENT_BYTES : MAX_FILE_ATTACHMENT_BYTES;
      if (target.sizeBytes > cap) return;
      updateItem(draftKey, localId, { status: "uploading", progress: 0, error: undefined });
      enqueueUpload(draftKey, spaceId, target, opts);
    },
    [draftKey, enqueueUpload, spaceId, updateItem],
  );

  const replaceAttachmentMeta = useCallback(
    (localId: string, patch: Partial<DraftAttachmentItem>) => {
      updateItem(draftKey, localId, patch);
    },
    [draftKey, updateItem],
  );

  const clearDraft = useCallback(
    (targetKey = draftKey, revokePreviews = true) => {
      const list = byKeyRef.current[targetKey] ?? [];
      for (const it of list) {
        const ctrl = controllersRef.current.get(it.localId);
        if (ctrl) {
          ctrl.abort();
          controllersRef.current.delete(it.localId);
        }
        if (revokePreviews && it.previewUrl) {
          URL.revokeObjectURL(it.previewUrl);
          previewUrlsRef.current.delete(it.previewUrl);
        }
      }
      setByKey((prev) => {
        if (!(targetKey in prev)) return prev;
        const copy = { ...prev };
        delete copy[targetKey];
        return copy;
      });
    },
    [draftKey],
  );

  const restoreItems = useCallback((targetKey: string, items: DraftAttachmentItem[]) => {
    if (items.length === 0) return;
    setByKey((prev) => ({
      ...prev,
      [targetKey]: [...items, ...(prev[targetKey] ?? [])].slice(0, MAX_ATTACHMENTS_PER_MESSAGE),
    }));
  }, []);

  const items = useMemo(() => byKey[draftKey] ?? [], [byKey, draftKey]);
  const readyAttachments = useMemo(
    () =>
      items
        .filter((it): it is DraftAttachmentItem & { attachment: InputAttachmentDTO } =>
          it.status === "ready" && Boolean(it.attachment),
        )
        .map((it) => it.attachment),
    [items],
  );
  const hasPending = useMemo(
    () => items.some((it) => it.status === "uploading" || it.status === "transcribing"),
    [items],
  );
  const hasErrors = useMemo(() => items.some((it) => it.status === "error"), [items]);

  return {
    items,
    readyAttachments,
    hasPending,
    hasErrors,
    addFiles,
    removeItem,
    retryItem,
    replaceAttachmentMeta,
    clearDraft,
    restoreItems,
  };
}

export function summarizeAttachmentBadge(attachments?: InputAttachmentDTO[]): string {
  if (!attachments || attachments.length === 0) return "";
  const allImages = attachments.every((a) => a.kind === "image");
  const allAudio = attachments.every((a) => a.kind === "audio");
  if (allImages) return `${attachments.length} 图`;
  if (allAudio) return `${attachments.length} 段语音`;
  return `${attachments.length} 个附件`;
}
