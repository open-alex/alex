import { t } from "@lingui/core/macro";
import { WrapText } from "lucide-react";
import { useLayoutEffect, useRef, useState, type ComponentPropsWithoutRef } from "react";
import ReactMarkdown, { defaultUrlTransform, type Components, type Options } from "react-markdown";
import remarkBreaks from "remark-breaks";
import remarkCjk from "remark-cjk-friendly/parseOnly";
import remarkCjkStrike from "remark-cjk-friendly-gfm-strikethrough/parseOnly";
import remarkGfm from "remark-gfm";
import { CodeBlock } from "@/components/affect/code-block-clean";
import { isJson } from "./chatUtils";

/** affectUI CodeBlock with a switch for wrapping lines (on when one is long). More than fits is folded and says so. */
export function WrappableCodeBlock({
  code,
  language,
  filename,
  defaultWrap,
  maxHeight = 320,
}: {
  code: string;
  language?: string;
  filename?: string;
  defaultWrap?: boolean;
  maxHeight?: number | string;
}) {
  const autoWrap =
    defaultWrap !== undefined
      ? defaultWrap
      : code.split("\n").some((line) => line.length > 84);
  const [wrap, setWrap] = useState(autoWrap);
  const box = useRef<HTMLDivElement>(null);
  const [folded, setFolded] = useState(false);
  const [open, setOpen] = useState(false);
  useLayoutEffect(() => {
    const el = box.current?.querySelector(".ui-codec__scroll");
    if (!el || open) return;
    const check = () => setFolded(el.scrollHeight > el.clientHeight + 1);
    check();
    const observer = new ResizeObserver(check);
    observer.observe(el.firstElementChild!);
    return () => observer.disconnect();
  }, [open]);

  return (
    <div ref={box} className="relative my-2 min-w-0 max-w-full">
      <button
        type="button"
        onClick={() => setWrap((v) => !v)}
        aria-pressed={wrap}
        title={wrap ? t`切换为横向滚动` : t`切换为自动换行`}
        className={`absolute top-[6px] right-[36px] z-[2] inline-flex h-[24px] items-center gap-1 rounded-[5px] px-1.5 text-[11px] transition-colors ${
          wrap
            ? "bg-[var(--fill-strong)] text-[var(--ink)]"
            : "text-[var(--ink-3)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
        }`}
      >
        <WrapText className="size-3" strokeWidth={1.75} />
        <span>{wrap ? t`已换行` : t`换行`}</span>
      </button>
      <CodeBlock
        code={code}
        language={language}
        filename={filename}
        wrap={wrap}
        maxHeight={open ? undefined : maxHeight}
        className={folded && !open ? "[&>div]:overflow-y-hidden [&>div]:[mask-image:linear-gradient(to_bottom,#000_calc(100%-56px),transparent)]" : undefined}
        labels={{ copy: t`复制`, copied: t`已复制` }}
      />
      {folded && (
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen(!open)}
          className="mt-1 rounded px-1 py-0.5 text-[12px] text-[var(--ink-3)] underline-offset-2 hover:text-[var(--ink)] hover:underline pointer-coarse:py-2"
        >
          {open ? t`收起` : t`展开全部 ${code.trimEnd().split("\n").length} 行`}
        </button>
      )}
    </div>
  );
}

// Executors also name a file on the device as file:///path or sandbox:/path.
const LOCAL = /^(?:file|sandbox):(?:\/\/(?:localhost)?(?=\/))?/i;

function decoded(path: string): string {
  try {
    return decodeURIComponent(path);
  } catch {
    return path;
  }
}

// Relative files in model output refer to the checkout. The Hub has no
// generic route for them. Never resolve these paths on the server.
function ResultLink({ href: target, children, title }: ComponentPropsWithoutRef<"a">) {
  const [copy, setCopy] = useState<"ready" | "copied" | "manual">("ready");
  const local = LOCAL.test(target ?? "");
  const href = local ? decoded(target!.replace(LOCAL, "")) : target;
  if (!href || href.startsWith("//") || href.includes("\\"))
    return <span>{children}</span>;
  const absoluteFile = local || /^\/(?:Users|private|home|tmp|var)\//.test(href);
  if (!absoluteFile && /^(?:https?:\/\/|mailto:|\/(?!\/)|#|[?])/i.test(href)) {
    const away = /^https?:/i.test(href) && !(href + "/").startsWith(window.location.origin + "/");
    return (
      <a
        className="text-[var(--working-fg)] underline"
        title={title}
        href={href}
        rel="noopener noreferrer"
        target={away ? "_blank" : undefined}
      >
        {children}
      </a>
    );
  }
  if (!local && /^[a-z][a-z0-9+.-]*:/i.test(href)) return <span>{children}</span>;
  const copyPath = async () => {
    try {
      await navigator.clipboard.writeText(href);
      setCopy("copied");
    } catch {
      setCopy("manual");
    }
  };
  return (
    <span data-checkout-file className="[overflow-wrap:anywhere]">
      {children} <code className="select-all">{href}</code>{" "}
      <button
        type="button"
        className="whitespace-nowrap text-[12px] text-[var(--working-fg)] hover:underline"
        onClick={copyPath}
        aria-live="polite"
      >
        {copy === "copied"
          ? t`已复制路径`
          : copy === "manual"
            ? t`请选择路径复制`
            : t`复制路径`}
      </button>
    </span>
  );
}

// Defined once: a component created while rendering is a new one every time, and code
// blocks would lose their scroll position and line wrap whenever the page updates.
const components: Components = {
  a: ResultLink,
  pre({ children }) {
    return <>{children}</>;
  },
  code({ className, children, ...rest }: ComponentPropsWithoutRef<"code">) {
    const raw = String(children ?? "").replace(/\n$/, "");
    const match = /language-([\w-]+)/.exec(className ?? "");
    const isBlock = Boolean(match) || raw.includes("\n") || raw.length > 100;
    if (!isBlock) {
      return (
        <code className={className} {...rest}>
          {children}
        </code>
      );
    }
    const lang = match?.[1] ?? (isJson(raw) ? "json" : undefined);
    return <WrappableCodeBlock code={raw} language={lang} />;
  },
  table({ children }) {
    return (
      <div className="my-2 w-full overflow-x-auto rounded-lg border border-[var(--border)] bg-[var(--card)]">
        <table>{children}</table>
      </div>
    );
  },
};
// A saved report should never pull in remote tracking pixels.
const evidenceComponents: Components = {
  ...components,
  img: ({ alt }) => <span>{alt || t`图片`}</span>,
};

type Node = { type: string; value?: string; children?: Node[]; position?: { start: { offset: number }; end: { offset: number } } };

/** <br> is the only way to a new line within a table. All other HTML stays text. And in 5*3 and 2*4 the stars are no emphasis. */
function remarkMeant() {
  return (tree: Node, file: { value: unknown }) => {
    const src = String(file.value);
    const meant = (n: Node): Node[] => {
      if (n.type === "html")
        return n.value!.split(/<br\s*\/?>/i).flatMap((value, i) => [...(i ? [{ type: "break" }] : []), ...(value ? [{ type: "html", value }] : [])]);
      n.children = n.children?.flatMap(meant);
      const mark = n.type === "strong" ? 2 : n.type === "emphasis" ? 1 : 0;
      if (!mark || !n.position) return [n];
      const [from, to] = [n.position.start.offset, n.position.end.offset];
      if (!/\S/.test(src.charAt(from - 1)) || !/\d/.test(src.charAt(from + mark)) || !/\d/.test(src.charAt(to))) return [n];
      const stars = { type: "text", value: src.slice(from, from + mark) };
      return [stars, ...n.children!, stars];
    };
    meant(tree);
  };
}

/** What is still being written ends in the middle of things: a ** that is not closed yet already makes the rest bold. */
function remarkUnfinished() {
  return (tree: Node) => {
    let end = tree;
    while (end.children?.at(-1)?.children) end = end.children.at(-1)!;
    const all = end.children ?? [];
    const i = all.map((n) => n.type === "text" && n.value!.includes("**")).lastIndexOf(true);
    if (i < 0) return;
    const at = all[i].value!.lastIndexOf("**");
    const bold = [{ type: "text", value: all[i].value!.slice(at + 2) }, ...all.slice(i + 1)];
    all.splice(i, all.length, { type: "text", value: all[i].value!.slice(0, at) }, { type: "strong", children: bold });
  };
}

// 9:00~11:00 is a span of time in Chinese, so one ~ does not strike anything out.
const plugins: Options["remarkPlugins"] = [
  [remarkGfm, { singleTilde: false }],
  remarkCjk,
  [remarkCjkStrike, { singleTilde: false }],
  remarkBreaks,
  remarkMeant,
];
const livePlugins = [...plugins, remarkUnfinished];

export function MarkdownMessage({
  content,
  evidence = false,
  live = false,
}: {
  content: string;
  evidence?: boolean;
  live?: boolean;
}) {
  return (
    <div className="alex-codex-prose min-w-0 max-w-full">
      <ReactMarkdown
        remarkPlugins={live ? livePlugins : plugins}
        components={evidence ? evidenceComponents : components}
        urlTransform={(url, key) => (key === "href" && LOCAL.test(url) ? url : defaultUrlTransform(url))}
      >
        {/* A last line of nothing but a mark is not one yet: a dash would turn the paragraph above it
            into a heading, and the number of the next item would stand there as text. */}
        {live ? content.replace(/\n[ \t]*(?:[-=]+|[*+]|\d+[.)]?)$/, "") : content}
      </ReactMarkdown>
    </div>
  );
}
