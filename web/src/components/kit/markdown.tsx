import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";

const OWN = /^(https?:\/\/|#|\/(?!\/))/;
/* What is shown was written by someone else: pictures are not fetched, and a link leads to the web or to a page of Alex.
   The record has its name above, so headings start one level lower. */
const parts: Components = {
  img: ({ alt }) => <span>{alt}</span>,
  a: ({ href, children }) => href && OWN.test(href) ? <a href={href} target="_blank" rel="noreferrer" className="underline decoration-foreground/25 underline-offset-[3px] hover:decoration-foreground/60">{children}</a> : <span>{children}</span>,
  h1: ({ children }) => <h3>{children}</h3>,
  h2: ({ children }) => <h3>{children}</h3>,
  h3: ({ children }) => <h4>{children}</h4>,
  table: ({ children }) => <div className="overflow-x-auto"><table>{children}</table></div>,
};
/** A written record, to be read. */
export const Markdown = ({ children, ...hooks }: { children: string; [data: `data-${string}`]: string | boolean | undefined }) => (
  <div {...hooks} className={"flex min-w-0 max-w-[68ch] flex-col gap-3 text-sm leading-6 text-foreground/90 [overflow-wrap:anywhere] "
    + "[&_:is(h3,h4,h5,h6)]:mt-2 [&_:is(h3,h4,h5,h6)]:font-semibold [&_:is(h3,h4,h5,h6)]:text-foreground [&>:first-child]:mt-0 [&_p]:whitespace-pre-wrap [&_ul]:list-disc [&_ol]:list-decimal [&_:is(ul,ol)]:flex [&_:is(ul,ol)]:flex-col [&_:is(ul,ol)]:gap-1 [&_:is(ul,ol)]:pl-5 "
    + "[&_code]:rounded [&_code]:bg-fill [&_code]:px-1 [&_code]:py-0.5 [&_code]:font-mono [&_code]:text-[13px] [&_pre]:overflow-x-auto [&_pre]:rounded-md [&_pre]:bg-fill [&_pre]:p-3 [&_pre_code]:bg-transparent [&_pre_code]:p-0 "
    + "[&_blockquote]:text-muted-foreground [&_hr]:border-border [&_:is(th,td)]:border-b [&_:is(th,td)]:py-1.5 [&_:is(th,td)]:pr-4 [&_:is(th,td)]:text-left [&_th]:font-medium"}>
    <ReactMarkdown remarkPlugins={[remarkGfm]} components={parts}>{children}</ReactMarkdown>
  </div>
);
