import hljs from "highlight.js/lib/common";
import dockerfile from "highlight.js/lib/languages/dockerfile";
import protobuf from "highlight.js/lib/languages/protobuf";
import { useEffect, useMemo, useRef } from "react";
import { endingOf } from "./kind";

hljs.registerLanguage("dockerfile", dockerfile);
hljs.registerLanguage("protobuf", protobuf);
const named: Record<string, string> = { makefile: "makefile", dockerfile: "dockerfile", "go.mod": "go", gemfile: "ruby" };
const endings: Record<string, string> = { proto: "protobuf", vue: "xml", svelte: "xml", mdx: "markdown", ipynb: "json", jsonl: "json", mts: "typescript", cts: "typescript", conf: "ini", env: "ini", zshrc: "bash", patch: "diff" };
const MOST_COLOURED = 400_000, BLOCK = 200;

const escaped = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;");
/** 着了色再按行分开。跨行的注释和字符串在每一行里各包一次。 */
function linesOf(code: string, language?: string) {
  const html = language && code.length <= MOST_COLOURED ? hljs.highlight(code, { language, ignoreIllegals: true }).value : escaped(code);
  const open: string[] = [];
  return html.split("\n").map((line) => {
    const before = open.join("");
    for (const [tag] of line.matchAll(/<span[^>]*>|<\/span>/g)) tag[1] === "/" ? open.pop() : open.push(tag);
    return before + line + "</span>".repeat(open.length);
  });
}

/** 一份源码，带行号。行号不会被选中，复制出来就是原文。 */
export function Code({ text, name, language, wrap, line }: { text: string; name: string; language?: string; wrap: boolean; line?: number }) {
  const box = useRef<HTMLDivElement>(null);
  const base = name.toLowerCase(), ending = endingOf(name);
  const known = [language, named[base], endings[ending], ending].find((l) => l && hljs.getLanguage(l));
  const blocks = useMemo(() => {
    const lines = linesOf(text.replace(/\r\n?/g, "\n").replace(/\n$/, ""), known);
    return Array.from({ length: Math.ceil(lines.length / BLOCK) }, (_, i) => ({
      size: Math.min(BLOCK, lines.length - i * BLOCK),
      html: lines.slice(i * BLOCK, (i + 1) * BLOCK).map((l, j) => `<div class="fp-line" data-n="${i * BLOCK + j + 1}">${l || "\n"}</div>`).join(""),
    }));
  }, [text, known]);
  useEffect(() => {
    const at = line && box.current!.querySelector(`[data-n="${line}"]`);
    if (!at) return;
    at.setAttribute("data-at", "");
    at.scrollIntoView({ block: "center" });
    return () => at.removeAttribute("data-at");
  }, [line, blocks]);
  return (
    <div ref={box} className="fp-code ui-codec" data-wrap={wrap || undefined} data-language={known} translate="no">
      {/* 只有我们自己加的标签，原文里的尖括号都转过了。 */}
      {blocks.map((b, i) => <div key={i} className="fp-block" style={{ containIntrinsicBlockSize: `auto ${b.size * 20}px` }} dangerouslySetInnerHTML={{ __html: b.html }} />)}
    </div>
  );
}
