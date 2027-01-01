import { useEffect, useState, type RefObject } from "react";
import { fetchFile, whyNot } from "@/api/deviceFile";
import { onOwnerPage, unreached, watchPage } from "@/api/webAccess";
import { inPlace } from "./useDiagram";

/** 设备上的一张图。at 是它最后一次改的时间，tag 是它的 ETag，shown 是页面上正摆着几处。 */
type Picture = { key: string; src: string; width: number; height: number; at: string; tag: string; bytes: number; shown: number };

// 取来过的图，最近用过的在后面。只在这一页的内存里，刷新就没了，换了人也清掉。
const MOST = 64 << 20;
const kept = new Map<string, Picture>();
const keyOf = (turn: string, path: string) => turn + " " + path;

/** 还摆在页面上的，等撤下来再释放。 */
function drop(picture: Picture) {
  if (kept.get(picture.key) === picture) kept.delete(picture.key);
  if (!picture.shown) URL.revokeObjectURL(picture.src);
}
watchPage(() => {
  if (!onOwnerPage()) for (const picture of kept.values()) drop(picture);
});

function show(picture: Picture) {
  picture.shown++;
  return () => {
    picture.shown--;
    if (kept.get(picture.key) !== picture) drop(picture);
  };
}

function keep(picture: Picture) {
  kept.delete(picture.key);
  let bytes = picture.bytes;
  for (const it of kept.values()) bytes += it.bytes;
  for (const it of kept.values()) {
    if (bytes <= MOST) break;
    if (it.shown) continue;
    drop(it);
    bytes -= it.bytes;
  }
  if (onOwnerPage()) kept.set(picture.key, picture);
  return picture;
}

/** 手上有的也问一句变没变，没变就不再下载。不是图、浏览器画不出来的，什么都不给。 */
async function ask(turn: string, path: string): Promise<Picture | undefined> {
  const key = keyOf(turn, path), had = kept.get(key);
  let res: Response;
  try {
    res = await fetchFile(turn, path, { have: had?.tag });
  } catch (e) {
    if (had && unreached(e)) return had; // 只是没问到，设备没说不给
    if (had) drop(had);
    throw e;
  }
  if (had && res.status === 304) return keep(had);
  if (had) drop(had);
  if (!res.headers.get("Content-Type")?.startsWith("image/")) {
    void res.body?.cancel(); // 可能很大，他点了下载再取
    return;
  }
  const file = await res.blob(), image = new Image(), src = (image.src = URL.createObjectURL(file));
  if (!(await image.decode().then(() => true, () => false))) {
    URL.revokeObjectURL(src);
    return;
  }
  return keep({ key, src, width: image.naturalWidth, height: image.naturalHeight, at: res.headers.get("Last-Modified") ?? "", tag: res.headers.get("ETag") ?? "", bytes: file.size, shown: 0 });
}

/** 同一张正在取的时候又要，等同一份。 */
const asking = new Map<string, ReturnType<typeof ask>>();
function take(turn: string, path: string) {
  const key = keyOf(turn, path), already = asking.get(key);
  if (already) return already;
  const it = ask(turn, path).finally(() => asking.delete(key));
  asking.set(key, it);
  return it;
}

// 页面里面还有会滚的一块，只写 rootMargin 管不到它的边。
const NEAR = { rootMargin: "200px", scrollMargin: "200px" };

/** 那一轮的设备上的一张图。取来过的马上就有，没取过的等 box 快滚到眼前再取。取不到时 why 是原因；取得到、不是图，why 是空的。 */
export function useDevicePicture(turn: string, path: string, box: RefObject<HTMLElement | null>) {
  const [{ picture, why }, setGot] = useState<{ picture?: Picture; why?: string }>(() => ({ picture: kept.get(keyOf(turn, path)) }));
  useEffect(() => picture && show(picture), [picture]);
  useEffect(() => {
    if (!turn) return;
    let gone = false;
    const seen = new IntersectionObserver((entries) => {
      if (!entries.some((entry) => entry.isIntersecting)) return;
      seen.disconnect();
      void take(turn, path)
        .then((picture) => ({ picture, why: picture ? undefined : "" }), (e: unknown) => ({ picture: undefined, why: whyNot(e) }))
        .then((got) => gone || inPlace(box.current!, () => setGot(got)));
    }, NEAR);
    seen.observe(box.current!);
    return () => {
      gone = true;
      seen.disconnect();
    };
  }, [turn, path, box]);
  return { picture, why };
}
