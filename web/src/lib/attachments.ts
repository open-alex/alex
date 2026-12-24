import { t } from "@lingui/core/macro";
import { useCallback, useSyncExternalStore, type ClipboardEvent, type SetStateAction } from "react";
import { api } from "@/api/client";
import { isSafeInlineImage, type PendingAttachment } from "@/components/chat/MediaAttachments";

/** 和 Hub 收附件的上限一样（internal/hub/assets.go）。先在这里拦下，免得传完几十兆才知道不行。 */
const MAX_BYTES = 32 << 20;

/** 粘贴比这还长的文字就放进附件：几十万字留在输入框里，每改一个字都要重排一遍，页面会卡住。 */
const LONG_PASTE = 30_000;

const PREFIX = "alex.draft-files.";
const drafts = new Map<string, PendingAttachment[]>();
const listeners = new Set<() => void>();

export type Kept = { name: string; type: string; size: number; assetId?: string; unfit?: string };

// 文件本身留不过刷新，传好的在 Hub 上有编号，照旧能发。
export const revive = (kept: Kept[]): PendingAttachment[] =>
  kept.map(({ name, type, size, assetId, unfit }, i) => ({
    localId: `kept-${i}-${assetId ?? name}`,
    file: { name, type, size },
    assetId,
    uploading: false,
    unfit,
    error: assetId ? undefined : (unfit ?? t`页面刷新时还没传完，请重新添加`),
  }));

// 刷新会先打断上传，留下一句没有连上，那不是真的原因。
export const keep = (items: PendingAttachment[]): Kept[] =>
  items.map(({ file: { name, type, size }, assetId, unfit }) => ({ name, type, size, assetId, unfit }));

export function readFiles(id: string): PendingAttachment[] {
  let items = drafts.get(id);
  if (!items) drafts.set(id, (items = revive(JSON.parse(sessionStorage.getItem(PREFIX + id) ?? "[]") as Kept[])));
  return items;
}

export function writeFiles(id: string, items: PendingAttachment[]) {
  if (items === readFiles(id)) return;
  drafts.set(id, items);
  try {
    const kept = keep(items);
    if (kept.length) sessionStorage.setItem(PREFIX + id, JSON.stringify(kept));
    else sessionStorage.removeItem(PREFIX + id);
  } catch {
    // 存储写满时附件仍在内存里，只是刷新后不在。
  }
  for (const notify of listeners) notify();
}

function subscribe(notify: () => void) {
  listeners.add(notify);
  return () => {
    listeners.delete(notify);
  };
}

/** 传好了的才能发。 */
export const isReady = (it: PendingAttachment) => !!it.assetId && !it.uploading && !it.error;

/** 不再要用的附件，把占着的预览图放掉。 */
export function release(gone: PendingAttachment[]) {
  for (const it of gone) if (it.previewUrl?.startsWith("blob:")) URL.revokeObjectURL(it.previewUrl);
}

/** 每个输入框还没发出去的附件，和文字草稿（composer.tsx）一样留在当前标签页，离开和刷新都在。 */
export function useAttachments(id: string) {
  const items = useSyncExternalStore(subscribe, () => readFiles(id));
  const setItems = useCallback(
    (next: SetStateAction<PendingAttachment[]>) => writeFiles(id, typeof next === "function" ? next(readFiles(id)) : next),
    [id],
  );
  const add = useCallback(
    (files: Iterable<File>) => {
      for (const file of files) {
        const localId = crypto.getRandomValues(new Uint32Array(3)).join("-");
        // 传到一半，可能已经跟着写的字去了刚开的那条对话。
        const settle = (how: Partial<PendingAttachment>) => {
          for (const [box, all] of drafts)
            if (all.some((it) => it.localId === localId)) writeFiles(box, all.map((it) => (it.localId === localId ? { ...it, ...how, uploading: false } : it)));
        };
        const previewUrl = isSafeInlineImage(file.type) ? URL.createObjectURL(file) : undefined;
        setItems((prev) => [...prev, { localId, file, previewUrl, uploading: true }]);
        whyNot(file)
          .then(async (unfit) => settle(unfit ? { unfit, error: unfit } : { assetId: (await api.uploadAsset(file)).id }))
          .catch((e: unknown) => settle({ error: e instanceof Error ? e.message : t`上传失败` }));
      }
    },
    [setItems],
  );
  const remove = useCallback(
    (gone: PendingAttachment[]) => {
      release(gone);
      setItems((prev) => prev.filter((it) => !gone.some((g) => g.localId === it.localId)));
    },
    [setItems],
  );
  const onPaste = (e: ClipboardEvent) => {
    const files = pasted(e.clipboardData, items);
    if (!files.length) return;
    e.preventDefault();
    add(files);
  };
  return {
    items,
    setItems,
    add,
    remove,
    onPaste,
    assetIds: items.flatMap((it) => it.assetId ?? []),
    ready: items.every(isReady),
  };
}

/** 退出登录时用。 */
export function forgetAllAttachments() {
  drafts.clear();
  for (const key of Object.keys(sessionStorage)) if (key.startsWith(PREFIX)) sessionStorage.removeItem(key);
}

/** 不用传就知道不行的，说出原因。拖进来的文件夹也是一个 File，只是读不出内容。 */
async function whyNot(file: File): Promise<string | undefined> {
  if (file.size > MAX_BYTES) return t`超过 ${MAX_BYTES >> 20} MB，传不了`;
  try {
    await file.slice(0, 1).arrayBuffer();
  } catch {
    return t`读不到内容。文件夹请先压缩成一个文件`;
  }
}

/** 粘贴的东西里要当附件带上的：每一个文件，或者太长的一段文字。没有就照常粘贴。 */
function pasted(data: DataTransfer, taken: PendingAttachment[]): File[] {
  const text = data.getData("text/plain");
  const files = Array.from(data.files);
  // 从表格里复制一片，剪贴板上还有一张它的截图，要的是字。从访达复制文件也带着字，那是文件名，没有排版。
  const drawn = text.trim() && data.types.includes("text/html") && files.every((f) => f.type.startsWith("image/"));
  if (files.length && !drawn) return files;
  if (text.length <= LONG_PASTE) return [];
  const names = new Set(taken.map((it) => it.file.name));
  let name = t`粘贴的长文字` + ".txt";
  for (let n = 2; names.has(name); n++) name = t`粘贴的长文字` + ` ${n}.txt`;
  return [new File([text], name, { type: "text/plain" })];
}
