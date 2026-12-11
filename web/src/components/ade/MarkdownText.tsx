import { isValidElement, useState, type ReactNode } from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import { Check, Copy } from "lucide-react";

interface MarkdownTextProps {
  text: string;
  className?: string;
}

function extractPlainText(node: ReactNode): string {
  if (typeof node === "string" || typeof node === "number") return String(node);
  if (Array.isArray(node)) return node.map(extractPlainText).join("");
  if (isValidElement<{ children?: ReactNode }>(node)) {
    return extractPlainText(node.props.children);
  }
  return "";
}

function CodeFence({ lang, code }: { lang: string; code: string }) {
  const [copied, setCopied] = useState(false);
  const onCopy = () => {
    void navigator.clipboard?.writeText(code).catch(() => {});
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1500);
  };
  return (
    <div className="my-2.5 overflow-hidden rounded-[10px] border border-line bg-inset/75">
      <div className="flex items-center justify-between border-b border-line/70 px-3 py-1 text-[11px] text-ink-3">
        <span className="font-mono">{lang || "code"}</span>
        <button
          type="button"
          onClick={onCopy}
          className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
        >
          {copied ? <Check className="size-3 text-green" /> : <Copy className="size-3" />}
          {copied ? "已复制" : "复制"}
        </button>
      </div>
      <pre className="overflow-x-auto p-3 font-mono text-[12px] leading-relaxed text-ink">
        <code>{code}</code>
      </pre>
    </div>
  );
}

const REMARK_PLUGINS = [remarkGfm];

const MARKDOWN_COMPONENTS: Components = {
  h1: ({ children }) => (
    <h1 className="pt-2 text-[16px] font-semibold tracking-tight text-ink">{children}</h1>
  ),
  h2: ({ children }) => (
    <h2 className="pt-1.5 text-[15px] font-semibold tracking-tight text-ink">{children}</h2>
  ),
  h3: ({ children }) => (
    <h3 className="pt-1 text-[14px] font-semibold tracking-tight text-ink">{children}</h3>
  ),
  h4: ({ children }) => (
    <h4 className="pt-0.5 text-[13.5px] font-semibold text-ink">{children}</h4>
  ),
  h5: ({ children }) => <h5 className="text-[13px] font-semibold text-ink-2">{children}</h5>,
  h6: ({ children }) => <h6 className="text-[12.5px] font-semibold text-ink-3">{children}</h6>,
  p: ({ children }) => <p className="break-words text-ink">{children}</p>,
  strong: ({ children }) => <strong className="font-semibold text-ink">{children}</strong>,
  em: ({ children }) => <em className="italic text-ink">{children}</em>,
  del: ({ children }) => <del className="text-ink-3 line-through">{children}</del>,
  hr: () => <hr className="my-3 border-t border-line" />,
  blockquote: ({ children }) => (
    <blockquote className="my-2 space-y-1.5 border-l-2 border-accent/50 bg-inset/45 py-1.5 pr-3 pl-3.5 text-ink-2 rounded-r-[6px]">
      {children}
    </blockquote>
  ),
  ul: ({ className, children }) => {
    const isTask = className?.includes("contains-task-list");
    return (
      <ul
        className={`space-y-1 text-ink ${
          isTask ? "list-none pl-1" : "list-disc pl-5"
        } [&_ul]:mt-1 [&_ol]:mt-1`}
      >
        {children}
      </ul>
    );
  },
  ol: ({ children }) => (
    <ol className="list-decimal space-y-1 pl-5 text-ink [&_ul]:mt-1 [&_ol]:mt-1">{children}</ol>
  ),
  li: ({ children }) => <li className="leading-[1.6] break-words">{children}</li>,
  input: ({ type, checked }) => {
    if (type !== "checkbox") return null;
    return (
      <input
        type="checkbox"
        checked={Boolean(checked)}
        readOnly
        tabIndex={-1}
        className="mr-2 inline-block size-3.5 translate-y-[2px] rounded border-line accent-accent"
      />
    );
  },
  a: ({ href, children }) => {
    const clean = (href ?? "").trim();
    if (
      clean.startsWith("http://") ||
      clean.startsWith("https://") ||
      clean.startsWith("/p/") ||
      clean.startsWith("/?")
    ) {
      const external = clean.startsWith("http://") || clean.startsWith("https://");
      return (
        <a
          href={clean}
          target={external || clean.startsWith("/p/") ? "_blank" : undefined}
          rel={external || clean.startsWith("/p/") ? "noreferrer" : undefined}
          className="font-medium text-accent underline decoration-accent/40 underline-offset-2 transition-colors hover:decoration-accent"
        >
          {children}
        </a>
      );
    }
    return (
      <code className="rounded-[5px] bg-inset px-1.5 py-0.5 font-mono text-[12px] text-ink shadow-hairline">
        {children}
      </code>
    );
  },
  img: ({ src, alt }) => {
    const clean = (src ?? "").trim();
    if (clean.startsWith("attachment:")) {
      return (
        <span className="inline-flex items-center rounded-[5px] border border-line bg-surface px-1.5 py-0.5 text-[11px] text-ink-3">
          [图片{alt ? `：${alt}` : ""}]
        </span>
      );
    }
    if (
      clean.startsWith("http://") ||
      clean.startsWith("https://") ||
      clean.startsWith("/api/v1/artifacts/")
    ) {
      return (
        <img
          src={clean}
          alt={alt ?? ""}
          loading="lazy"
          className="my-1.5 max-h-72 max-w-full rounded-[8px] border border-line object-contain"
        />
      );
    }
    return alt ? <span className="text-[12px] text-ink-3">[{alt}]</span> : null;
  },
  // Handle fenced code blocks at the <pre> boundary so single-line fences without a language stay boxed.
  pre: ({ children }) => {
    const child = Array.isArray(children) ? children[0] : children;
    if (isValidElement<{ className?: string; children?: ReactNode }>(child)) {
      const match = /language-([^\s]+)/.exec(child.props.className ?? "");
      const lang = match ? match[1] : "";
      const raw = extractPlainText(child.props.children).replace(/\n$/, "");
      return <CodeFence lang={lang} code={raw} />;
    }
    return <CodeFence lang="" code={extractPlainText(children).replace(/\n$/, "")} />;
  },
  code: ({ children }) => (
    <code className="rounded-[5px] bg-inset px-1.5 py-0.5 font-mono text-[12px] text-ink shadow-hairline break-words">
      {children}
    </code>
  ),
  table: ({ children }) => (
    <div className="my-2.5 overflow-x-auto rounded-[9px] border border-line bg-surface">
      <table className="w-full min-w-[420px] border-collapse text-left text-[12.5px] leading-[1.55]">
        {children}
      </table>
    </div>
  ),
  thead: ({ children }) => (
    <thead className="border-b border-line bg-inset/80 text-[12px] font-semibold text-ink">
      {children}
    </thead>
  ),
  tbody: ({ children }) => <tbody className="divide-y divide-line/80">{children}</tbody>,
  tr: ({ children }) => <tr className="transition-colors hover:bg-hover/35">{children}</tr>,
  th: ({ children, style }) => (
    <th style={style} className="px-3 py-2 font-semibold text-ink align-top whitespace-nowrap">
      {children}
    </th>
  ),
  td: ({ children, style }) => (
    <td style={style} className="px-3 py-2 text-ink align-top break-words">
      {children}
    </td>
  ),
};

/** CommonMark + GFM Markdown renderer (XSS-safe: raw HTML skipped, safe URL allowlist). */
export function MarkdownText({ text, className = "" }: MarkdownTextProps) {
  if (!text || text.trim() === "") return null;
  return (
    <div className={`space-y-2 text-[13.5px] leading-[1.65] text-ink ${className}`}>
      <ReactMarkdown remarkPlugins={REMARK_PLUGINS} components={MARKDOWN_COMPONENTS} skipHtml>
        {text}
      </ReactMarkdown>
    </div>
  );
}
