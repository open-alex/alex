import { t } from "@lingui/core/macro";
import { ChevronRight, Download, Eye } from "lucide-react";
import { createContext, use, useEffect, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { fetchFile, whyNot } from "@/api/deviceFile";
import { hubRequest } from "@/api/webAccess";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/kit/dialog";
import { cleanPath, openPreview } from "@/components/preview/opened";
import { useDevicePicture } from "./devicePictures";

/** 正在画的是哪一轮的回答。文件在那一轮的设备上，只有知道是哪一轮才取得到。 */
export const TurnOf = createContext("");
/** 那份回答是什么时候写的。 */
export const WrittenAt = createContext("");

/** 正在看的那份文档在哪个目录里，它写的相对路径从那里算起。回答里的从那一轮的目录算起，这里是空的。 */
export const Folder = createContext("");

/** 链接里的中文名是编过码的，还原成人看得懂的路径。 */
export function readablePath(href: string): string {
  try {
    return decodeURIComponent(href);
  } catch {
    return href;
  }
}

/** 设备给的真名。英文名和中文名在这个头里写法不同。 */
export function fileName(disposition: string | null): string | undefined {
  const [, coded, quoted, plain] = /filename(?:\*=utf-8''([^;]+)|="((?:[^"\\]|\\.)*)"|=([^;\s]+))/i.exec(disposition ?? "") ?? [];
  return coded ? readablePath(coded) : (quoted?.replace(/\\(.)/g, "$1") ?? plain);
}

// 每一轮的回答里写成代码的那些，设备说取得到的。没有的不记：后来做出来了，再提到时要再问。
const there = new Map<string, Set<string>>();
const watching = new Set<() => void>();
const watch = (changed: () => void) => {
  watching.add(changed);
  return () => void watching.delete(changed);
};
const toAsk = new Map<string, Set<string>>();

/** 同一轮的攒在一起问。没问成就当没有，下次画到再问。 */
async function askDevice(turn: string) {
  const paths = [...(toAsk.get(turn) ?? [])];
  toAsk.delete(turn);
  for (let i = 0; i < paths.length; i += 200) {
    const res = await hubRequest(`/api/v1/sessions/${turn}/files`, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Alex-Web": "1" },
      body: JSON.stringify({ paths: paths.slice(i, i + 200) }),
    }).catch(() => undefined);
    if (!res?.ok) return;
    const found = ((await res.json()) as { there: string[] | null }).there ?? [];
    there.set(turn, new Set([...(there.get(turn) ?? []), ...found]));
    for (const changed of watching) changed();
  }
}

/** 写成代码的一段如果是设备上取得到的文件，后面给一个下载。是不是由设备说，不看它长什么样。 */
export function FileInCode({ text, children }: { text: string; children?: ReactNode }) {
  const [expanded, setExpanded] = useState(false);
  const turn = use(TurnOf);
  const had = useSyncExternalStore(watch, () => !!there.get(turn)?.has(text));
  useEffect(() => {
    if (!turn || there.get(turn)?.has(text)) return;
    const waiting = toAsk.get(turn);
    if (waiting) return void waiting.add(text);
    toAsk.set(turn, new Set([text]));
    window.setTimeout(() => void askDevice(turn), 50);
  }, [turn, text]);
  if (!had) return children ?? null;
  const name = text.split("/").at(-1);
  // A code sample or an unconfirmed path must never be rewritten. For a
  // known long file reference, leave its exact text selectable on demand.
  if (children && name && name !== text && text.length > 44) {
    return (
      <span className="ax-file-ref ax-code-file">
        <button type="button" aria-expanded={expanded} title={text}
          aria-label={expanded ? t`收起文件路径 ${name}` : t`展开文件路径 ${name}`}
          onClick={() => setExpanded(!expanded)}>
          <ChevronRight size={13} aria-hidden="true" />
        </button>
        {expanded ? children : <code title={text}>{name}</code>}
        <Look path={text} />
        <DeviceFile path={text} small />
      </span>
    );
  }
  return <>{children}<Look path={text} /><DeviceFile path={text} small /></>;
}

/** 写成代码的文件，在旁边点一下就能看。 */
function Look({ path }: { path: string }) {
  const turn = use(TurnOf), name = path.split("/").at(-1) || path;
  return (
    <button type="button" aria-label={t`预览 ${name}`} title={t`预览`} onClick={() => openPreview({ turn, path, name: cleanPath(name) })}
      className="alex-fade-in whitespace-nowrap pl-1 align-middle text-[12px] text-[var(--ink-3)] hover:text-[var(--ink)] pointer-coarse:px-2 pointer-coarse:py-2">
      <Eye className="size-3" strokeWidth={1.75} />
    </button>
  );
}

/** 回答里给他看的一张图，从那一轮的设备上取来。不是图、浏览器画不出来，就照文件的样子写（children，参数是取不取得到）。取不到也这样写，再说原因。 */
export function DevicePicture({ path, alt, children }: { path: string; alt: string; children: (there: boolean) => ReactNode }) {
  const turn = use(TurnOf), written = use(WrittenAt);
  const box = useRef<HTMLSpanElement>(null);
  const { picture, why } = useDevicePicture(turn, path, box);
  const [open, setOpen] = useState(false);
  if (!turn || why !== undefined)
    return (
      <span ref={box}>
        {children(why === "")}
        {why && <span role="alert" className="text-[12px] text-[var(--danger-fg)]"> {why}</span>}
      </span>
    );
  if (!picture) return <span ref={box} className="text-[var(--ink-3)]">{alt} {t`正在取…`}</span>;
  const name = alt || path.split("/").at(-1)!, { src, width, height, at } = picture, image = { src, width, height };
  return (
    <span ref={box} data-device-picture className="alex-fade-in my-1.5 block">
      <button type="button" onClick={() => setOpen(true)} aria-label={t`放大 ${name}`} className="inline-block max-w-full cursor-zoom-in overflow-hidden rounded-lg border border-[var(--border)] align-top transition-colors hover:border-[var(--border-strong)]">
        <img {...image} alt={name} decoding="sync" className="m-0 block h-auto max-h-[420px] w-auto max-w-full" />
      </button>
      {Date.parse(at) > Date.parse(written) && <span className="mt-1 block text-[12px] text-[var(--ink-3)]">{t`这张图后来改过，这是现在的样子。`}</span>}
      <Dialog open={open} onOpenChange={setOpen} title={name} size="view" foot={<TurnOf value={turn}><DeviceFile foot path={path} /></TurnOf>}>
          <img {...image} alt={name} className="mx-auto my-0 block h-auto max-h-[75dvh] w-auto max-w-full" />
      </Dialog>
    </span>
  );
}

/** 把回答里提到的文件从那台设备取回来。能不能给由设备决定，不给时原样说原因。 */
export function DeviceFile({ path, small, foot }: { path: string; small?: boolean; /** In the foot of a dialog it is a button like the others there */ foot?: boolean }) {
  const turn = use(TurnOf);
  const [state, setState] = useState<{ busy?: boolean; why?: string }>({});
  if (!turn) return null;
  const take = async () => {
    setState({ busy: true });
    try {
      const res = await fetchFile(turn, path);
      const link = document.createElement("a");
      link.href = URL.createObjectURL(await res.blob());
      link.download = fileName(res.headers.get("Content-Disposition")) ?? path.split("/").at(-1)!;
      link.click();
      window.setTimeout(() => URL.revokeObjectURL(link.href), 60_000);
      setState({});
    } catch (e) {
      setState({ why: whyNot(e) });
    }
  };
  const why = state.why && <span role="alert" className="text-[12px] text-[var(--danger-fg)]">{state.why} </span>;
  if (foot) return <>{why}<Button size="sm" disabled={state.busy} onClick={() => void take()}><Download />{state.busy ? t`正在取…` : t`下载`}</Button></>;
  return (
    <>
      <button
        type="button"
        disabled={state.busy}
        onClick={() => void take()}
        data-file-in-code={small || undefined}
        aria-label={small ? t`下载` : undefined}
        title={small ? t`下载` : undefined}
        className={`whitespace-nowrap text-[12px] disabled:opacity-60 pointer-coarse:py-2 ${small ? "alex-fade-in px-1 align-middle text-[var(--ink-3)] hover:text-[var(--ink)] pointer-coarse:px-2" : "text-[var(--working-fg)] hover:underline"}`}
      >
        {state.busy ? t`正在取…` : small ? <Download className="size-3" strokeWidth={1.75} /> : t`下载`}
      </button>
      {!small && " "}
      {why}
    </>
  );
}
