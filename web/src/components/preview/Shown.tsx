import { t } from "@lingui/core/macro";
import { lazy, useCallback, useEffect, useMemo, useState } from "react";
import { Folder, TurnOf } from "@/components/chat/DeviceFile";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Code } from "./Code";
import { cellsOf, endingOf, type Kind } from "./kind";
import { Notebook } from "./Notebook";
import { cleanPath, lineOf, type Previewed } from "./opened";
import { Document, Grid, Sheets, Slides } from "./Office";

const Pdf = lazy(() => import("./Pdf").then((m) => ({ default: m.Pdf })));

export interface Got { file: Blob; kind: Kind; name: string; type?: string; text?: string; cut?: boolean }

// 网页在一个没有来历的框里跑，碰不到 Alex 的登录和接口，也没有 localStorage。很多页面一开头就去读它，读不到整页就停了，给它一份关掉就没的。
const memory = `<script>for(const n of["localStorage","sessionStorage"])try{window[n]}catch{const m=new Map;Object.defineProperty(window,n,{value:{getItem:k=>m.get(String(k))??null,setItem:(k,v)=>void m.set(String(k),String(v)),removeItem:k=>void m.delete(String(k)),clear:()=>m.clear(),key:i=>[...m.keys()][i]??null,get length(){return m.size}}})}</script>`;
const page = (html: string) => html.replace(/^\s*(?:<!--[^]*?-->\s*)*(?:<!doctype[^>]*>)?/i, (start) => start + memory);

/** 照它的种类画出来。画不出来就说一声，还可以下载。 */
export default function Shown({ it, got, source, wrap }: { it: Previewed; got: Got; source: boolean; wrap: boolean }) {
  const { file, kind, name, type, text = "" } = got;
  const [failed, setFailed] = useState(false);
  const onFail = useCallback((e: unknown) => {
    console.warn("preview", e);
    setFailed(true);
  }, []);
  const src = useBlob(file, type, kind === "picture" || kind === "video" || kind === "audio");
  const rows = useMemo(() => (kind === "table" && !source ? cellsOf(text, endingOf(name) === "tsv" ? "\t" : ",") : []), [kind, source, text, name]);
  if (failed) return <p className="fp-note" role="alert">{t`这个文件画不出来，可能坏了，也可能是浏览器不认识的格式。可以下载下来打开。`}</p>;
  if (source || kind === "text") return <Code text={text} name={name} wrap={wrap} line={lineOf(it.path)} />;
  switch (kind) {
    case "picture": return src && <div className="fp-picture"><img src={src} alt={name} onError={onFail} /></div>;
    case "video": return src && <div className="fp-picture"><video src={src} controls playsInline aria-label={name} onError={onFail} /></div>;
    case "audio": return src && <div className="fp-picture"><audio src={src} controls aria-label={name} onError={onFail} /></div>;
    case "pdf": return <Pdf file={file} onFail={onFail} />;
    case "page": return <iframe className="fp-page" title={name} srcDoc={page(text)} sandbox="allow-scripts allow-forms allow-modals allow-popups" referrerPolicy="no-referrer" />;
    case "diagram": return <div className="fp-prose"><MarkdownMessage content={"````mermaid\n" + text + "\n````"} /></div>;
    case "markdown": {
      // 开头那一段设置照原样看，不当成标题和横线。
      const content = text.replace(/^---\r?\n([^]*?)\r?\n---(?=\r?\n|$)/, "```yaml\n$1\n```\n");
      return <div className="fp-prose"><Folder value={cleanPath(it.path).replace(/[^/]*$/, "")}><TurnOf value={it.turn ?? ""}><MarkdownMessage content={content} answer={!!it.turn} /></TurnOf></Folder></div>;
    }
    case "table": return <Grid rows={rows} />;
    case "sheet": return <Sheets file={file} onFail={onFail} />;
    case "document": return <Document file={file} onFail={onFail} />;
    case "slides": return <Slides file={file} onFail={onFail} />;
    case "notebook": return <Notebook text={text} />;
    default: return <p className="fp-note">{t`这种文件不能在这里看，请下载下来打开。`}</p>;
  }
}

function useBlob(file: Blob, type: string | undefined, wanted: boolean) {
  const [src, setSrc] = useState("");
  useEffect(() => {
    if (!wanted) return;
    const url = URL.createObjectURL(type ? new Blob([file], { type }) : file);
    setSrc(url);
    return () => URL.revokeObjectURL(url);
  }, [file, type, wanted]);
  return src;
}
