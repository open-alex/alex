import { t } from "@lingui/core/macro";
import { WrapText } from "lucide-react";
import { useState, type ComponentPropsWithoutRef } from "react";
import ReactMarkdown, { defaultUrlTransform, type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import { CodeBlock } from "@/components/affect/code-block-clean";
import { DeviceFile, readablePath } from "./DeviceFile";

/** Wraps affectUI CodeBlock with an interactive line-wrap toggle (default ON for long single lines). */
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

  return (
    <div className="relative my-2 min-w-0 max-w-full">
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
        maxHeight={maxHeight}
        labels={{ copy: t`复制`, copied: t`已复制` }}
      />
    </div>
  );
}

// Executors also name a file on the device as file:///path or sandbox:/path.
const LOCAL = /^(?:file|sandbox):(?:\/\/(?:localhost)?(?=\/))?/i;

// Files in model output are on the device of that turn, which hands them out
// itself. Never resolve these paths on the server.
function ResultLink({ href: target, children, title }: ComponentPropsWithoutRef<"a">) {
  const [copy, setCopy] = useState<"ready" | "copied" | "manual">("ready");
  const local = LOCAL.test(target ?? "");
  const href = target?.replace(LOCAL, "");
  if (!href || href.startsWith("//") || href.includes("\\"))
    return <span>{children}</span>;
  const absoluteFile = local || /^\/(?:Users|private|home|tmp|var)\//.test(href);
  if (!absoluteFile && /^(?:https?:\/\/|mailto:|\/(?!\/)|#|[?])/i.test(href)) {
    return (
      <a
        className="text-[var(--working-fg)] underline"
        title={title}
        href={href}
        rel="noreferrer"
      >
        {children}
      </a>
    );
  }
  if (/^[a-z][a-z0-9+.-]*:/i.test(href)) return <span>{children}</span>;
  const path = readablePath(href);
  const copyPath = async () => {
    try {
      await navigator.clipboard.writeText(path);
      setCopy("copied");
    } catch {
      setCopy("manual");
    }
  };
  return (
    <span data-checkout-file className="[overflow-wrap:anywhere]">
      {children} <code className="select-all">{path}</code>{" "}
      <DeviceFile path={path} />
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
    const lang =
      match?.[1] ??
      (raw.trim().startsWith("{") || raw.trim().startsWith("[")
        ? "json"
        : undefined);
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

export function MarkdownMessage({
  content,
  evidence = false,
}: {
  content: string;
  evidence?: boolean;
}) {
  return (
    <div className="alex-codex-prose min-w-0 max-w-full">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        components={evidence ? evidenceComponents : components}
        urlTransform={(url, key) => (key === "href" && LOCAL.test(url) ? url : defaultUrlTransform(url))}
      >
        {content}
      </ReactMarkdown>
    </div>
  );
}
