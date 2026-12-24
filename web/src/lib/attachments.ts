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

type Kept = { name: string; type: string; size: number; assetId?: string; unfit?: string };

// 文件本身留不过刷新，传好的在 Hub 上有编号，照旧能发。
function read(id: string): PendingAttachment[] {
  let items = drafts.get(id);
  if (items) return items;
  const kept = JSON.parse(sessionStorage.getItem(PREFIX + id) ?? "[]") as Kept[];
  items = kept.map(({ name, type, size, assetId, unfit }, i) => ({
    localId: `kept-${i}-${assetId ?? name}`,
    file: { name, type, size },
    assetId,
    uploading: false,
    unfit,
    error: assetId ? undefined : (unfit ?? t`页面刷新时还没传完，请重新添加`),
  }));
  drafts.set(id, items);
  return items;
}

function write(id: string, items: PendingAttachment[]) {
  drafts.set(id, items);
  try {
    // 刷新会先打断上传，留下一句没有连上，那不是真的原因。
    const kept: Kept[] = items.map(({ file: { name, type, size }, assetId, unfit }) => ({ name, type, size, assetId, unfit }));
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

/** 每个输入框还没发出去的附件，和文字草稿（composer.tsx）一样留在当前标签页，离开和刷新都在。 */
export function useAttachments(id: string) {
  const items = useSyncExternalStore(subscribe, () => read(id));
  const setItems = useCallback(
    (next: SetStateAction<PendingAttachment[]>) => write(id, typeof next === "function" ? next(read(id)) : next),
    [id],
  );
  const add = useCallback(
    (files: Iterable<File>) => {
      for (const file of files) {
        const localId = crypto.getRandomValues(new Uint32Array(3)).join("-");
        const settle = (how: Partial<PendingAttachment>) =>
          setItems((prev) => prev.map((it) => (it.localId === localId ? { ...it, ...how, uploading: false } : it)));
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
      for (const it of gone) if (it.previewUrl?.startsWith("blob:")) URL.revokeObjectURL(it.previewUrl);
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
    ready: items.every((it) => it.assetId && !it.uploading && !it.error),
  };
}

/** 刷新后不再带回来：话多半已经送到，或者本人退出了登录。 */
export function forgetAttachments(id: string) {
  sessionStorage.removeItem(PREFIX + id);
}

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
