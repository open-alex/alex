import { t } from "@lingui/core/macro";
import { ChevronDown, WrapText } from "lucide-react";
import { memo, use, useLayoutEffect, useRef, useState, type ComponentPropsWithoutRef, type ReactNode } from "react";
import ReactMarkdown, { defaultUrlTransform, type Components, type Options } from "react-markdown";
import remarkBreaks from "remark-breaks";
import remarkCjk from "remark-cjk-friendly/parseOnly";
import remarkCjkStrike from "remark-cjk-friendly-gfm-strikethrough/parseOnly";
import remarkGfm from "remark-gfm";
import { Button } from "@/components/affect/button-clean";
import { CodeBlock } from "@/components/affect/code-block-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { isJson } from "./chatUtils";
import { cleanPath, openPreview } from "@/components/preview/opened";
import { DeviceFile, DevicePicture, FileInCode, Folder, readablePath, TurnOf } from "./DeviceFile";
import { useDiagram } from "./useDiagram";
import { ReadableTable } from "./TableReader";
import { FileTypeIcon } from "./FileTypeIcon";
import "./file-reference.css";

const headButton = "inline-flex h-[24px] items-center gap-1 rounded-[5px] px-1.5 text-[11px] transition-colors";
const quiet = "text-[var(--ink-3)] hover:bg-[var(--fill)] hover:text-[var(--ink)]";

/** affectUI CodeBlock with a switch for wrapping lines (on when one is long). More than fits is folded and says so. */
export function WrappableCodeBlock({
  code,
  language,
  filename,
  defaultWrap,
  maxHeight = 320,
  actions,
  children,
}: {
  code: string;
  language?: string;
  filename?: string;
  defaultWrap?: boolean;
  maxHeight?: number | string;
  /** Further buttons for the header. */
  actions?: ReactNode;
  /** What the code draws, shown in its place and always in full. */
  children?: ReactNode;
}) {
  const autoWrap =
    defaultWrap !== undefined
      ? defaultWrap
      : code.split("\n").some((line) => line.length > 84);
  const [wrap, setWrap] = useState(autoWrap);
  const box = useRef<HTMLDivElement>(null);
  const [folded, setFolded] = useState(false);
  const [open, setOpen] = useState(false);
  const drawn = !!children;
  useLayoutEffect(() => {
    const el = box.current?.querySelector(".ui-codec__scroll");
    if (!el || open) return;
    const check = () => setFolded(el.scrollHeight > el.clientHeight + 1);
    check();
    const observer = new ResizeObserver(check);
    observer.observe(el.firstElementChild!);
    return () => observer.disconnect();
  }, [open, drawn]);

  return (
    <div ref={box} className="ax-code relative my-2 min-w-0 max-w-full">
      <div className="ax-code-acts absolute top-[6px] right-[36px] z-[2] flex gap-1">
        {actions}
        {!drawn && (
          <button
            type="button"
            onClick={() => setWrap((v) => !v)}
            aria-pressed={wrap}
            title={wrap ? t`切换为横向滚动` : t`切换为自动换行`}
            className={`${headButton} ${wrap ? "bg-[var(--fill-strong)] text-[var(--ink)]" : quiet}`}
          >
            <WrapText className="size-3" strokeWidth={1.75} />
            <span>{wrap ? t`已换行` : t`换行`}</span>
          </button>
        )}
      </div>
      <CodeBlock
        code={code}
        language={language}
        filename={filename}
        wrap={wrap}
        maxHeight={open || drawn ? undefined : maxHeight}
        className={folded && !open ? "[&>div]:overflow-y-hidden [&>div]:[mask-image:linear-gradient(to_bottom,#000_calc(100%-56px),transparent)]" : undefined}
        labels={{ copy: t`复制`, copied: t`已复制`, code: drawn ? filename : undefined }}
      >
        {children}
      </CodeBlock>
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

const kind = (type: string) =>
  ({
    "flowchart-v2": t`流程图`, sequence: t`时序图`, stateDiagram: t`状态图`, classDiagram: t`类图`, er: t`关系图`, gantt: t`甘特图`,
    pie: t`饼图`, mindmap: t`思维导图`, gitGraph: t`提交图`, journey: t`旅程图`, timeline: t`时间线`,
  })[type] ?? t`图`;

/** A Mermaid block: its code while it is being written and when it cannot be drawn, otherwise what it draws. */
function Diagram({ code, unfinished }: { code: string; unfinished: boolean }) {
  const box = useRef<HTMLDivElement>(null);
  const drawn = useDiagram(code, unfinished, box);
  const [source, setSource] = useState(false);
  const [open, setOpen] = useState(false);
  const [chosen, setLarge] = useState<boolean>();
  const image = typeof drawn === "object" && "src" in drawn ? drawn : undefined;
  const wrong = typeof drawn === "object" && "reason" in drawn ? drawn : undefined;
  const name = image ? (image.title ?? kind(image.type)) : "";
  const shrunk = image && (image.width * 1.5 > innerWidth * 0.9 || image.height * 1.5 > innerHeight * 0.7);
  // All of it at once, unless that is smaller than what is on the page already.
  const large = chosen ?? !!(image && (image.width > innerWidth * 0.9 || image.height > innerHeight * 0.7));
  const picture = image && { src: image.src, alt: image.title ?? t`${name}：${image.words}` };
  return (
    <div ref={box} data-diagram={image ? "drawn" : wrong ? "invalid" : (drawn ?? "code")}>
      <WrappableCodeBlock
        code={code}
        language="mermaid"
        filename={source ? undefined : name}
        actions={
          image && (
            <>
              {!source && (
                <button type="button" onClick={() => setOpen(true)} className={`${headButton} ${quiet}`}>
                  {t`放大`}
                </button>
              )}
              <button type="button" onClick={() => setSource(!source)} className={`${headButton} ${quiet}`}>
                {source ? t`看图` : t`看源码`}
              </button>
            </>
          )
        }
      >
        {image && !source && (
          <img
            {...picture}
            width={image.width}
            height={image.height}
            decoding="sync"
            onClick={() => setOpen(true)}
            // On a phone all of it is there at once, and a tap makes it large. A corner of it tells nothing.
            className="mx-auto my-0 box-content block max-w-none cursor-zoom-in p-3 max-md:h-auto max-md:max-w-[calc(100%-1.5rem)]"
          />
        )}
      </WrappableCodeBlock>
      {wrong && (
        <p className="text-[12px] text-[var(--ink-3)] [overflow-wrap:anywhere]">
          {wrong.line ? t`这张图画不出来，第 ${wrong.line} 行有问题：${wrong.reason}` : t`这张图画不出来：${wrong.reason}`}
        </p>
      )}
      {drawn === "failed" && <p className="text-[12px] text-[var(--ink-3)]">{t`这张图这次没有画出来，刷新页面会再试。`}</p>}
      {image && (
        <Dialog
          open={open}
          onOpenChange={setOpen}
          title={name}
          width="min(1400px, 96vw)"
          closeLabel={t`关闭`}
          footer={
            shrunk && (
              <Button variant="secondary" size="sm" onClick={() => setLarge(!large)}>
                {large ? t`看整张` : t`看细节`}
              </Button>
            )
          }
        >
          <div className="max-h-[70dvh] overflow-auto">
            <img
              {...picture}
              style={{ width: image.width * 1.5 }}
              className={`mx-auto my-0 block ${large ? "max-w-none" : "max-h-[70dvh] max-w-full object-contain"}`}
            />
          </div>
        </Dialog>
      )}
    </div>
  );
}

// Executors also name a file on the device as file:///path or sandbox:/path.
const LOCAL = /^(?:file|sandbox):(?:\/\/(?:localhost)?(?=\/))?/i;

/** Where a link or a picture of an answer leads: to a file on the device of that turn, to a page, or nowhere.
    A link can lead to a page of Alex. The only pictures it has itself are below /api/, all others are on the device. */
function leadsTo(target = "", picture = false, folder = ""): { file?: string; page?: string } {
  const local = LOCAL.test(target);
  const href = target.replace(LOCAL, "");
  if (!href || href.startsWith("//") || href.includes("\\")) return {};
  const absoluteFile = local || (picture ? /^\/(?!api\/)/ : /^\/(?:Users|private|home|tmp|var)\//).test(href);
  if (!absoluteFile && /^(?:https?:\/\/|mailto:|\/(?!\/)|#|[?])/i.test(href)) return { page: href };
  if (!local && /^[a-z][a-z0-9+.-]*:/i.test(href)) return {};
  const file = readablePath(href);
  return { file: /^[/~]/.test(file) ? file : folder + file };
}

// Files in model output are on the device of that turn, which hands them out
// itself. Never resolve these paths on the server.
function ResultLink({ href: target, children, title, file, handed, "data-after-file": after }: ComponentPropsWithoutRef<"a"> & { file?: string; handed?: boolean; "data-after-file"?: string }) {
  const [copy, setCopy] = useState<"ready" | "copied" | "manual">("ready");
  const [revealed, reveal] = useState<string>();
  const folder = use(Folder), turn = use(TurnOf);
  const { file: path, page: href } = file ? { file } : leadsTo(target, false, folder);
  if (href) {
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
  if (!path) return <span>{children}</span>;
  const name = path.split("/").at(-1) || path;
  const canExpand = name !== path && path !== "./" + name;
  const expanded = revealed === path;
  const visiblePath = copy === "manual" || expanded || (!canExpand && !handed) ? path : name;
  const copyPath = async () => {
    try {
      await navigator.clipboard.writeText(path);
      setCopy("copied");
    } catch {
      reveal(path);
      setCopy("manual");
    }
  };
  return (
    <span data-checkout-file className="[overflow-wrap:anywhere]">
      {children !== name && <>{children}{" "}</>}
      <span className="ax-file-ref">
        <span className="ax-file-name">
          {/* 路径摊开了是要选中它，那时只有图标还能点开看。 */}
          {turn ? (
            <button type="button" className="ax-file-open" title={path} aria-label={t`预览 ${name}`} onClick={() => openPreview({ turn, path, name: cleanPath(name) })}>
              <FileTypeIcon path={name} />{visiblePath === name && <code>{name}</code>}
            </button>
          ) : <FileTypeIcon path={name} />}
          {(!turn || visiblePath !== name) && <code className="select-all" title={path}>{visiblePath}</code>}
          {canExpand && copy !== "manual" && (
            <button type="button" className="ax-file-path" aria-expanded={expanded}
              aria-label={expanded ? t`收起文件路径 ${name}` : t`展开文件路径 ${name}`}
              onClick={() => reveal(expanded ? undefined : path)}>
              <ChevronDown size={12} aria-hidden="true" />
            </button>
          )}
        </span>{" "}
        <DeviceFile path={path} />
        <span className="whitespace-nowrap">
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
          </button>{after}
        </span>
      </span>
    </span>
  );
}

// Defined once: a component created while rendering is a new one every time, and code
// blocks would lose their scroll position and line wrap whenever the page updates.
const components: Components = {
  a: ResultLink,
  img: function Picture({ src, alt = "", title }) {
    const { file } = leadsTo(src, true, use(Folder));
    if (!file) return <img src={src} alt={alt} title={title} />;
    return <DevicePicture path={file} alt={alt}>{(there) => <ResultLink file={file} handed={there}>{alt || t`图片`}</ResultLink>}</DevicePicture>;
  },
  pre({ children }) {
    return <>{children}</>;
  },
  code({ className, children, "data-perhaps-file": file, ...rest }: ComponentPropsWithoutRef<"code"> & { "data-perhaps-file"?: unknown }) {
    const raw = String(children ?? "").replace(/\n$/, "");
    const match = /language-([\w-]+)/.exec(className ?? "");
    // The full path of a file is often over 100 characters and belongs in its sentence.
    const fenced = String(children ?? "").endsWith("\n");
    const isBlock = Boolean(match) || raw.includes("\n") || raw.length > (fenced ? 100 : 300);
    if (!isBlock) {
      const code = <code className={className} {...rest}>{children}</code>;
      return file === undefined ? code : <FileInCode key={raw} text={raw}>{code}</FileInCode>;
    }
    const lang = match?.[1] ?? (isJson(raw) ? "json" : undefined);
    if (lang?.toLowerCase() === "mermaid") return <Diagram code={raw} unfinished={"data-unfinished" in rest} />;
    return (
      <>
        <WrappableCodeBlock code={raw} language={lang} />
        {file !== undefined && <FileInCode text={raw} />}
      </>
    );
  },
  table: ReadableTable,
};
// A saved report should never pull in remote tracking pixels. What is still being
// written is drawn anew once it is there, and its pictures come with that.
const evidenceComponents: Components = {
  ...components,
  img: ({ alt }) => <span>{alt || t`图片`}</span>,
};

// Keep readable rows in place. With no full source a preview must not
// expose the dialog that labels, copies and downloads a complete table.
const previewComponents: Components = {
  ...evidenceComponents,
  table: ({ children }) => <ReadableTable>{children}</ReadableTable>,
};
const partialComponents: Components = {
  ...evidenceComponents,
  table: ({ children }) => <>
    <ReadableTable>{children}</ReadableTable>
    <p role="status" data-incomplete-table="">{t`原回复不完整，仅显示已收到的行，无法导出完整表格。`}</p>
  </>,
};

const liveComponents: Components = {
  ...evidenceComponents,
  table: ({ node, children }) => <ReadableTable node={node} live>{children}</ReadableTable>,
};

type Node = {
  type: string;
  url?: string;
  value?: string;
  children?: Node[];
  position?: { start: { offset?: number }; end: { offset?: number } };
  data?: object;
};

/** <br> is the only way to a new line within a table. All other HTML stays text. And in 5*3 and 2*4 the stars are no emphasis. */
function remarkMeant() {
  return (tree: Node, file: { value: unknown }) => {
    const src = String(file.value);
    const meant = (n: Node): Node[] => {
      if (n.type === "html")
        return n.value!.split(/<br\s*\/?>/i).flatMap((value, i) => [...(i ? [{ type: "break" }] : []), ...(value ? [{ type: "html", value }] : [])]);
      n.children = n.children?.flatMap(meant);
      // An inline flex box can break away from Chinese punctuation. Keep the mark
      // with the last action even when a long file name pushes it onto a new line.
      if (n.type === "paragraph") n.children?.forEach((link, i, siblings) => {
        const next = siblings[i + 1];
        if (link.type !== "link" || next?.type !== "text" || !leadsTo(link.url).file) return;
        const after = next.value?.match(/^[，。！？、；：]+/)?.[0];
        if (!after) return;
        link.data = { ...link.data, hProperties: { "data-after-file": after } };
        next.value = next.value!.slice(after.length);
      });
      const mark = n.type === "strong" ? 2 : n.type === "emphasis" ? 1 : 0;
      if (!mark || !n.position) return [n];
      const [from, to] = [n.position.start.offset!, n.position.end.offset!];
      if (!/\S/.test(src.charAt(from - 1)) || !/\d/.test(src.charAt(from + mark)) || !/\d/.test(src.charAt(to))) return [n];
      const stars = { type: "text", value: src.slice(from, from + mark) };
      return [stars, ...n.children!, stars];
    };
    meant(tree);
  };
}

/** What is still being written ends in the middle of things: a ** that is not closed yet already makes the rest bold,
    and code whose last ``` is not there yet still grows. */
function remarkUnfinished() {
  return (tree: Node, file: { value: unknown }) => {
    let end = tree;
    while (end.children?.at(-1)?.children) end = end.children.at(-1)!;
    const all = end.children ?? [];
    const last = all.at(-1);
    if (last?.type === "code" && last.position) {
      const source = String(file.value).slice(last.position.start.offset, last.position.end.offset);
      if (!/^(`{3,}|~{3,})[^]*\n[ \t>]*\1[`~]*[ \t]*$/.test(source)) last.data = { hProperties: { "data-unfinished": true } };
    }
    const i = all.map((n) => n.type === "text" && n.value!.includes("**")).lastIndexOf(true);
    if (i < 0) return;
    const at = all[i].value!.lastIndexOf("**");
    const bold = [{ type: "text", value: all[i].value!.slice(at + 2) }, ...all.slice(i + 1)];
    all.splice(i, all.length, { type: "text", value: all[i].value!.slice(0, at) }, { type: "strong", children: bold });
  };
}

/** Marks what an answer puts in code the first time it does. A path can be among it, the device knows. */
function remarkPerhapsFiles() {
  return (tree: Node) => {
    const seen = new Set<string>();
    const look = (n: Node) => {
      const text = n.value ?? "";
      if ((n.type === "inlineCode" || n.type === "code") && text.length <= 500 && !text.includes("\n") && text.trim() && !seen.has(text)) {
        seen.add(text);
        n.data = { ...n.data, hProperties: { "data-perhaps-file": true } };
      }
      if (n.type !== "link") n.children?.forEach(look);
    };
    look(tree);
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
const answerPlugins = [...plugins, remarkPerhapsFiles];

// 较长的流式回答，在空行后另起正文时把已经写完的部分固定下来。
// 表格、列表连续的行留在一起。围栏、HTML 和跨段引用需要全文解析，就一直按全文来。
function pieces(text: string) {
  const size = 1024;
  if (text.length <= size || /`{3}|~{3}|<|\]\s*:/u.test(text)) return [text];
  const parts = [];
  let start = 0;
  for (const gap of text.matchAll(/\n\n(?=[\p{L}#]|\*\*)/gu)) {
    const end = gap.index + 2;
    if (end - start < size) continue;
    parts.push(text.slice(start, end));
    start = end;
  }
  parts.push(text.slice(start));
  return parts;
}

type TableSource = "incomplete" | "preview";
const MarkdownPart = memo(function MarkdownPart({ text, live, answer, evidence, tableSource }: {
  tableSource?: TableSource;
  text: string;
  live: boolean;
  answer: boolean;
  evidence: boolean;
}) {
  return (
    <ReactMarkdown
      remarkPlugins={live ? livePlugins : answer ? answerPlugins : plugins}
      components={tableSource === "incomplete" ? partialComponents : tableSource === "preview" ? previewComponents :
        live ? liveComponents : evidence ? evidenceComponents : components}
      urlTransform={(url) => (LOCAL.test(url) ? url : defaultUrlTransform(url))}
    >
      {/* A last line of nothing but a mark is not one yet: a dash would turn the paragraph above it
          into a heading, and the number of the next item would stand there as text. */}
      {live ? text.replace(/\n[ \t]*(?:[-=]+|[*+]|\d+[.)]?)$/, "") : text}
    </ReactMarkdown>
  );
});

export const MarkdownMessage = memo(function MarkdownMessage({
  content,
  evidence = false,
  live = false,
  answer = false,
  tableSource,
}: {
  content: string;
  tableSource?: TableSource;
  evidence?: boolean;
  live?: boolean;
  /** All of it is there. Files it names in code can be fetched, too. */
  answer?: boolean;
}) {
  const parts = live ? pieces(content) : [content];
  return (
    <div className="alex-codex-prose min-w-0 max-w-full">
      {parts.map((text, i) => (
        <MarkdownPart key={i} tableSource={tableSource} text={text} live={live && i === parts.length - 1} answer={answer && !live} evidence={evidence || live} />
      ))}
    </div>
  );
});
