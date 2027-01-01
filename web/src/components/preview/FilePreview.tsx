import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { Check, Copy, Download, Maximize2, Minimize2, RotateCw, WrapText, X } from "lucide-react";
import { Component, lazy, Suspense, useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from "react";
import { api } from "@/api/client";
import { fetchFile, whyNot } from "@/api/deviceFile";
import { hubRequest } from "@/api/webAccess";
import { fileName } from "@/components/chat/DeviceFile";
import { FileTypeIcon } from "@/components/chat/FileTypeIcon";
import { formatBytes } from "@/components/chat/MediaAttachments";
import { Spinner } from "@/components/affect/spinner-clean";
import { hasSource, kindOf, textOf } from "./kind";
import { cleanPath, closePreview, keyOf, lineOf, showPreview, type Previewed, usePreviews } from "./opened";
import type { Got } from "./Shown";
import "./preview.css";

const Shown = lazy(() => import("./Shown"));

async function get(it: Previewed, signal: AbortSignal, onPart: (part: string) => void): Promise<Got> {
  const res = it.asset ? await hubRequest(api.assetDownloadUrl(it.asset), { signal }) : await fetchFile(it.turn!, it.path!, { signal });
  if (!res.ok) throw new Error((await res.text()).trim());
  const all = Number(res.headers.get("Content-Length")), parts: Uint8Array<ArrayBuffer>[] = [];
  let have = 0;
  // 几十 MB 的录像要取一会儿，写出取到哪儿了。
  for (const reader = res.body!.getReader(); ;) {
    const { done, value } = await reader.read();
    if (done) break;
    parts.push(value);
    have += value.length;
    if (all > 1 << 20) onPart(`${formatBytes(have)} / ${formatBytes(all)}`);
  }
  const file = new Blob(parts, { type: res.headers.get("Content-Type") ?? "" });
  const name = (it.asset ? undefined : fileName(res.headers.get("Content-Disposition"))) ?? it.name;
  const { kind, type } = await kindOf(name, file);
  return { file, name, kind, type, ...((kind === "text" || hasSource(kind, name)) && (await textOf(file))) };
}

function save(file: Blob, name: string) {
  const link = document.createElement("a");
  link.href = URL.createObjectURL(file);
  link.download = name;
  link.click();
  window.setTimeout(() => URL.revokeObjectURL(link.href), 60_000);
}

const KEY = "alex-preview-width", LEAST = 360;
/** 占右边多宽，按整块地方的百分比记在这个浏览器里。 */
const usual = () => Number(localStorage.getItem(KEY)) || 50;

/** 点开的文件排成标签，挨在页面右边，和 Codex 一样。窄的窗口和手机上盖住整页。 */
export function FilePreview() {
  const { page, open } = usePreviews();
  const [share, setShare] = useState(usual);
  const [whole, setWhole] = useState(false);
  const box = useRef<HTMLElement>(null);
  const it = open?.files.find((f) => keyOf(f) === open.at);
  const there = !!it;
  useEffect(() => {
    if (!there) return;
    const from = document.activeElement;
    box.current?.focus({ preventScroll: true });
    return () => { if (from instanceof HTMLElement && from.isConnected) from.focus({ preventScroll: true }); };
  }, [there, page]);
  // 开得多了排不下，点的那个要看得见。
  const at = open?.at;
  useEffect(() => { box.current?.querySelector(".fp-tab[data-on]")?.scrollIntoView({ block: "nearest", inline: "nearest" }); }, [at]);
  if (!open || !it) return null;
  const resize = (to: number) => {
    const room = box.current!.parentElement!.clientWidth, next = Math.min(Math.max(to, LEAST), room - LEAST) / room * 100;
    setShare(next);
    localStorage.setItem(KEY, String(Math.round(next)));
  };
  const drag = (e: PointerEvent<HTMLDivElement>) => {
    if (e.currentTarget.hasPointerCapture(e.pointerId)) resize(box.current!.getBoundingClientRect().right - e.clientX);
  };
  const nudge = (e: KeyboardEvent) => {
    const by = e.key === "ArrowLeft" ? 32 : e.key === "ArrowRight" ? -32 : 0;
    if (by) resize(box.current!.offsetWidth + by);
  };
  return (
    <aside ref={box} className="fp" role="region" aria-label={t`文件预览`} tabIndex={-1} data-file-preview data-whole={whole || undefined} style={{ "--fp-w": `${share}%` } as React.CSSProperties}
      onKeyDown={(e) => { if (e.key === "Escape" && !e.defaultPrevented) { e.stopPropagation(); closePreview(page); } }}>
      <div className="fp-edge" role="separator" aria-orientation="vertical" aria-label={t`调整预览宽度`} aria-valuenow={Math.round(share)} tabIndex={0} onKeyDown={nudge}
        onPointerDown={(e) => e.currentTarget.setPointerCapture(e.pointerId)} onPointerMove={drag} />
      <div className="fp-tabs">
        <div role="tablist" aria-label={t`打开的文件`}>
          {open.files.map((f) => {
            const key = keyOf(f), on = key === open.at;
            return (
              <span key={key} className="fp-tab" data-on={on || undefined}>
                <button type="button" role="tab" aria-selected={on} title={cleanPath(f.path) || f.name} onClick={() => showPreview(page, key)}><FileTypeIcon path={f.name} /><span>{f.name}</span></button>
                <button type="button" aria-label={t`关闭 ${f.name}`} onClick={() => closePreview(page, key)}><X size={13} /></button>
              </span>
            );
          })}
        </div>
        <button type="button" className="fp-act fp-wide" aria-pressed={whole} aria-label={whole ? t`还原` : t`铺满`} title={whole ? t`还原` : t`铺满`} onClick={() => setWhole(!whole)}>{whole ? <Minimize2 size={15} /> : <Maximize2 size={15} />}</button>
        <button type="button" className="fp-act" aria-label={t`关闭预览`} title={t`关闭预览`} onClick={() => closePreview(page)}><X size={16} /></button>
      </div>
      <One key={open.at} it={it} />
    </aside>
  );
}

function One({ it }: { it: Previewed }) {
  const [part, setPart] = useState("");
  const q = useQuery({ queryKey: ["file-preview", keyOf(it), it.asset ? 0 : it.asked], queryFn: ({ signal }) => get(it, signal, setPart), staleTime: Infinity, gcTime: 60_000, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false });
  const got = q.data, path = cleanPath(it.path), cut = path.lastIndexOf("/") + 1;
  // 点的是某一行，就直接看源码里的那一行。
  const line = lineOf(it.path);
  const [source, setSource] = useState(!!line);
  useEffect(() => { if (line) setSource(true); }, [line]);
  const [wrap, setWrap] = useState(() => window.innerWidth < 768);
  const [copied, setCopied] = useState(false);
  const both = !!got && hasSource(got.kind, got.name), asText = got?.kind === "text" || (both && source);
  const copy = async () => {
    await navigator.clipboard.writeText(asText ? got!.text! : path);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1400);
  };
  return (
    <>
      <div className="fp-bar">
        <p title={path || it.name}><bdi>{path.slice(0, cut)}<b>{path.slice(cut) || it.name}</b></bdi></p>
        {both && (
          <div className="fp-seg" role="group" aria-label={t`怎么看`}>
            <button type="button" aria-pressed={!source} onClick={() => setSource(false)}>{t`预览`}</button>
            <button type="button" aria-pressed={source} onClick={() => setSource(true)}>{t`源码`}</button>
          </div>
        )}
        {asText && <button type="button" className="fp-act" aria-pressed={wrap} aria-label={t`自动换行`} title={t`自动换行`} onClick={() => setWrap(!wrap)}><WrapText size={15} /></button>}
        {(asText || path) && <button type="button" className="fp-act" aria-label={asText ? t`复制内容` : t`复制路径`} title={asText ? t`复制内容` : t`复制路径`} onClick={() => void copy().catch(() => {})}>{copied ? <Check size={15} /> : <Copy size={15} />}</button>}
        {!it.asset && <button type="button" className="fp-act" disabled={q.isFetching} aria-label={t`重新取`} title={t`重新取`} onClick={() => void q.refetch()}><RotateCw size={15} /></button>}
        <button type="button" className="fp-act" disabled={!got} aria-label={t`下载`} title={t`下载`} onClick={() => save(got!.file, got!.name)}><Download size={15} /></button>
      </div>
      {got?.cut && asText && <p className="fp-cut">{t`文件有 ${formatBytes(got.file.size)}，这里只显示开头 2 MB。完整的请下载。`}</p>}
      <div className="fp-body" data-kind={got?.kind} aria-busy={q.isFetching}>
        {q.isError && !q.isFetching ? <p className="fp-note" role="alert">{whyNot(q.error)}</p>
          : !got ? <Waiting part={part} />
          : <Broken key={`${q.dataUpdatedAt}${source}`}><Suspense fallback={<Waiting />}><Shown it={it} got={got} source={asText} wrap={wrap} /></Suspense></Broken>}
      </div>
    </>
  );
}

const Waiting = ({ part = "" }) => <p className="fp-note" role="status"><Spinner size={14} /> {t`正在取…`} {part}</p>;

/** 内容和名字对不上的，比如坏掉的笔记本，只影响这一栏。 */
class Broken extends Component<{ children: ReactNode }, { bad: boolean }> {
  state = { bad: false };
  static getDerivedStateFromError = () => ({ bad: true });
  render() {
    return this.state.bad ? <p className="fp-note" role="alert">{t`这个文件画不出来，可能坏了，也可能是浏览器不认识的格式。可以下载下来打开。`}</p> : this.props.children;
  }
}
