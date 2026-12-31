import { t } from "@lingui/core/macro";
import { ChevronDown, Expand, List, X } from "lucide-react";
import { createElement, memo, type ReactNode, useEffect, useRef, useState, type RefObject } from "react";
import Markdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import remarkBreaks from "remark-breaks";
import remarkCjk from "remark-cjk-friendly/parseOnly";
import hljs from "highlight.js/lib/common";
import "highlight.js/styles/github.css";
import { useDiagram } from "@/components/chat/useDiagram";
import type { Note, PlanElement } from "./api";

function Diagram({ code }: { code: string }) {
  const box = useRef<HTMLDivElement>(null);
  const result = useDiagram(code, false, box);
  const zoom = useRef<HTMLDialogElement>(null);
  const image = result && typeof result === "object" && "src" in result ? result : null;
  return <div ref={box} className="diagram">{image ? <>
    <button className="figure" aria-label={t`放大图表`} onClick={() => zoom.current?.showModal()}>
      <img src={image.src} alt={image.words} /><Expand/>
    </button>
    <dialog ref={zoom} className="zoom" aria-label={t`放大图表`}>
      <button className="icon" aria-label={t`关闭`} onClick={() => zoom.current?.close()}><X/></button>
      <div><img src={image.src} alt={image.words} /></div>
    </dialog>
  </> : <pre>{code}</pre>}</div>;
}

// Never resolve device paths, inline HTML, or fetch images on a visitor's behalf.
const components: Components = {
  a: ({ href, children }) => href && /^https?:\/\//i.test(href)
    ? <a href={href} target="_blank" rel="noreferrer noopener">{children}</a> : <span>{children}</span>,
  img: ({ alt }) => <span>{alt}</span>,
  table: ({ children }) => <div className="table-wrap"><table>{children}</table></div>,
  pre: ({ children }) => <>{children}</>,
  code: ({ className, children }) => {
    const lang = /language-([\w-]+)/.exec(className || "")?.[1];
    const raw = String(children);
    if (lang === "mermaid") return <Diagram code={raw} />;
    if (lang && hljs.getLanguage(lang)) return <pre><code dangerouslySetInnerHTML={{ __html: hljs.highlight(raw, { language: lang }).value }} /></pre>;
    return raw.includes("\n") ? <pre><code>{raw}</code></pre> : <code>{raw}</code>;
  },
};

function Outline({ article }: { article: RefObject<HTMLElement | null> }) {
  const [headings, setHeadings] = useState<HTMLElement[]>([]);
  const [current, setCurrent] = useState(0);
  const pickedAtEnd = useRef<number | null>(null);
  const [expanded, setExpanded] = useState(false);
  useEffect(() => {
    const root = article.current!;
    const items = Array.from(root.querySelectorAll<HTMLElement>("h1,h2,h3"));
    setHeadings(items);
    if (!items.length) return;
    const update = () => {
      const bottom = document.documentElement.scrollHeight - innerHeight;
      // Several headings can share the same scroll position near the end.
      if (bottom > 0 && scrollY >= bottom - 1) {
        setCurrent(pickedAtEnd.current ?? items.length - 1);
        return;
      }
      pickedAtEnd.current = null;
      const next = items.findIndex(h => h.getBoundingClientRect().top > 115);
      setCurrent(next < 0 ? items.length - 1 : Math.max(0, next - 1));
    };
    const observer = new ResizeObserver(update);
    observer.observe(root);
    window.addEventListener("scroll", update, { passive: true });
    return () => { observer.disconnect(); window.removeEventListener("scroll", update); };
  }, [article]);
  if (!headings.length) return null;
  const label = t({ message: "目录", context: "文章" });
  const top = Math.min(...headings.map(h => +h.tagName[1]));
  let count = 0;
  return <nav aria-label={label}>
    <div className="outline-title"><List/>{label}</div>
    <button className="outline-toggle" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      <List/>{label}<ChevronDown/>
    </button>
    <div className="outline" data-expanded={expanded}>
      {headings.map((h, i) => {
        const nested = +h.tagName[1] > top;
        return <button key={i} data-nested={nested} aria-current={current === i ? "location" : undefined}
          onClick={() => {
            setExpanded(false);
            requestAnimationFrame(() => {
              let node = h.parentElement;
              while (node && node !== article.current) {
                if (node instanceof HTMLDetailsElement) node.open = true;
                node = node.parentElement;
              }
              h.scrollIntoView({ block: "start" });
              pickedAtEnd.current = scrollY + innerHeight >= document.documentElement.scrollHeight - 1 ? i : null;
              setCurrent(i);
            });
          }}>
          <span aria-hidden>{nested ? "·" : String(++count).padStart(2, "0")}</span>{h.textContent}
        </button>;
      })}
    </div>
  </nav>;
}

// Render only the validated tree. Never pass through HTML or arbitrary
// attributes, and keep the same text nodes for selection and annotation.
function renderElement(node: PlanElement, key: number): ReactNode {
  if (!node.tag) return node.text;
  const children = node.children?.map(renderElement);
  const className = node.class?.split(" ").map(name => "plan-" + name).join(" ");
  const props = { key, className };
  if (node.tag === "a") return <a key={key} className={className} href={node.href} target="_blank" rel="noopener noreferrer">{children}</a>;
  if (node.tag === "table") return <div className="table-wrap" key={key}><table className={className}>{children}</table></div>;
  if (node.tag === "details") return <details key={key} className={className} open={node.open}>{children}</details>;
  return createElement(node.tag, props, children);
}

type DocumentProps = { content: string; article: RefObject<HTMLElement | null>; layout?: PlanElement[] };
export const Document = memo(function Document({ content, article, layout }: DocumentProps) {
  return <>
    <Outline article={article}/>
    <article ref={article} tabIndex={-1}>
      {layout ? layout.map(renderElement) :
        <Markdown skipHtml components={components} remarkPlugins={[remarkCjk, remarkGfm, remarkBreaks]}>{content}</Markdown>}
    </article>
  </>;
});

// Offsets count DOM text, independent of line wrapping or nested emphasis.
// Never attach a stale quote to similar words elsewhere.
export function locate(root: HTMLElement, note: Note) {
  const quote = note.quote;
  if (!quote || root.textContent.slice(note.anchor, note.anchor + quote.length) !== quote) return;
  const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  const range = document.createRange();
  let pos = 0;
  for (let n = walk.nextNode(); n; n = walk.nextNode()) {
    const end = pos + n.textContent!.length;
    if (pos <= note.anchor && note.anchor < end) range.setStart(n, note.anchor - pos);
    if (end >= note.anchor + quote.length) {
      range.setEnd(n, note.anchor + quote.length - pos);
      return range;
    }
    pos = end;
  }
}

export function useMarks(article: RefObject<HTMLElement | null>, notes: Note[], active: string, open: (note: Note) => void) {
  useEffect(() => {
    const el = article.current;
    if (!el || !CSS.highlights || typeof Highlight === "undefined") return;
    const anchors = new Map<Note, Range>();
    const click = (e: MouseEvent) => {
      if (!window.getSelection()?.isCollapsed || (e.target as Element).closest("a,button")) return;
      for (const [note, range] of anchors) {
        if (Array.from(range.getClientRects()).some(r => e.clientX >= r.left && e.clientX <= r.right && e.clientY >= r.top && e.clientY <= r.bottom)) {
          open(note);
          return;
        }
      }
    };
    el.addEventListener("click", click);
    const refresh = () => {
      anchors.clear();
      const marks = new Highlight(), focus = new Highlight();
      for (const n of notes) {
        const r = !n.resolved && locate(el, n);
        if (r) {
          anchors.set(n, r);
          (n.id === active ? focus : marks).add(r);
        }
      }
      CSS.highlights.set("notes", marks);
      CSS.highlights.set("current", focus);
    };
    refresh();
    const changes = new MutationObserver(refresh);
    changes.observe(el, { childList: true, subtree: true });
    return () => {
      changes.disconnect();
      el.removeEventListener("click", click);
      CSS.highlights.delete("notes");
      CSS.highlights.delete("current");
    };
  }, [article, notes, active, open]);
}

export function selection(el: HTMLElement) {
  const selected = window.getSelection();
  if (!selected?.rangeCount || selected.isCollapsed) return;
  const range = selected.getRangeAt(0);
  if (!el.contains(range.commonAncestorContainer)) return;
  const prefix = document.createRange();
  prefix.selectNodeContents(el);
  prefix.setEnd(range.startContainer, range.startOffset);
  const quote = range.toString().slice(0, 500);
  if (quote.trim()) return { anchor: prefix.toString().length, quote };
}
