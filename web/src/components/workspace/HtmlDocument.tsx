import { createElement, useMemo, type ReactNode } from "react";

// File previews share the Hub's origin. Build fresh, passive React nodes:
// never attach the source DOM, copy attributes, or fetch linked resources.
const readingTags = new Set([
  "article", "section", "div", "p", "span", "br", "hr",
  "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "pre", "code",
  "strong", "b", "em", "i", "u", "s", "small", "sup", "sub",
  "ul", "ol", "li", "dl", "dt", "dd", "table", "caption", "thead", "tbody",
  "tfoot", "tr", "th", "td",
]);
const nonContent = "script, style, title, template, iframe, object, noscript, svg, math, [hidden]";

function readNodes(parent: Node, depth = 0): ReactNode[] {
  if (depth > 64) return [parent.textContent ?? ""];
  const body: ReactNode[] = [];
  for (const node of Array.from(parent.childNodes)) {
    if (node.nodeType === Node.TEXT_NODE) {
      if (node.textContent?.trim()) body.push(node.textContent);
      else if (node.textContent && !/^(TABLE|THEAD|TBODY|TFOOT|TR)$/.test(parent.nodeName)) body.push(" ");
      continue;
    }
    if (node.nodeType !== Node.ELEMENT_NODE) continue;
    const el = node as Element;
    const tag = el.localName;
    if (tag === "img") {
      if (el.hasAttribute("alt")) body.push(el.getAttribute("alt"));
      continue;
    }
    const children = readNodes(el, depth + 1);
    if (readingTags.has(tag)) {
      body.push(createElement(tag, { key: body.length }, children.length ? children : undefined));
    } else {
      for (const child of children) body.push(child);
    }
  }
  return body;
}

export function HtmlDocument({ text, local = false }: { text: string; local?: boolean }) {
  const page = useMemo(() => {
    if (typeof document === "undefined") return null;
    const template = document.createElement("template");
    template.innerHTML = text;
    const title = template.content.querySelector("title")?.textContent?.trim();
    const scripted = !!template.content.querySelector("script");
    for (const tag of template.content.querySelectorAll(nonContent)) tag.remove();
    const hasBody = !!template.content.textContent?.trim() || !!template.content.querySelector("img[alt]");
    return { title, scripted, content: hasBody ? readNodes(template.content) : null };
  }, [text]);
  if (!page) return <span>正在读取网页内容…</span>;
  return (
    <article className="ws-prose">
      {!page.content && <h2>{page.title || "网页文件"}</h2>}
      {!page.content && <p>{page.scripted ? "这份网页需要运行脚本才能显示。" : "没有可预览的文字内容。"}</p>}
      <small>
        这里只显示静态内容，不运行脚本。
        {local ? "信任来源时，可在浏览器中打开本地原件。" : "信任来源时，可下载原文件，用浏览器查看完整网页。"}
      </small>
      {page.content}
    </article>
  );
}
