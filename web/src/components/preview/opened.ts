import { useSyncExternalStore } from "react";
import { useLocation } from "wouter";

/** 打开来看的一个文件：在哪一轮的设备上，或者是 Alex 自己存着的附件。 */
export interface Previewed {
  name: string;
  /** 回答里怎么写的就是怎样的，可以带行号。附件没有。 */
  path?: string;
  turn?: string;
  /** 附件的编号。 */
  asset?: string;
  /** 什么时候点的。设备上的文件会变，再点一次就再取一次。 */
  asked?: number;
}
interface Open { files: Previewed[]; at: string }

export const keyOf = (f: Previewed) => f.asset ?? `${f.turn}\n${cleanPath(f.path)}`;
const lineIn = /(?::(\d+)(?::\d+)?|#L(\d+)(?:-L?\d+)?)$/;
/** 路径后面的行号不算在文件名里。 */
export const cleanPath = (path = "") => path.replace(lineIn, "");
export const lineOf = (path = "") => {
  const [, colon, hash] = lineIn.exec(path) ?? [];
  return Number(colon ?? hash) || undefined;
};

// 每一页各记各的：换到别的对话先收起来，回来时还开着原来那几个。
const pages = new Map<string, Open>();
const watching = new Set<() => void>();
const watch = (changed: () => void) => {
  watching.add(changed);
  return () => void watching.delete(changed);
};
function put(page: string, next?: Open) {
  if (next?.files.length) pages.set(page, next);
  else pages.delete(page);
  for (const changed of watching) changed();
}

export function openPreview(what: Previewed) {
  const file = { ...what, asked: Date.now() };
  const page = window.location.pathname, at = keyOf(file);
  const files = pages.get(page)?.files ?? [];
  // 同一个文件换了行号再点，跳到新的那一行。
  put(page, { at, files: files.some((f) => keyOf(f) === at) ? files.map((f) => (keyOf(f) === at ? file : f)) : [...files, file] });
}
export function closePreview(page: string, key?: string) {
  const was = pages.get(page);
  if (!was || !key) return put(page);
  const i = was.files.findIndex((f) => keyOf(f) === key), files = was.files.filter((f) => keyOf(f) !== key);
  put(page, { files, at: was.at === key ? keyOf(files[Math.min(i, files.length - 1)] ?? was.files[0]!) : was.at });
}
export const showPreview = (page: string, at: string) => put(page, { files: pages.get(page)!.files, at });

export function usePreviews() {
  const [page] = useLocation();
  return { page, open: useSyncExternalStore(watch, () => pages.get(page)) };
}
