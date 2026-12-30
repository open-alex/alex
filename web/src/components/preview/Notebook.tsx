import { t } from "@lingui/core/macro";
import { WrappableCodeBlock, MarkdownMessage } from "@/components/chat/MarkdownMessage";

type Lines = string | string[] | undefined;
interface Output { text?: Lines; data?: Record<string, Lines>; ename?: string; evalue?: string }
interface Cell { cell_type: string; source: Lines; execution_count?: number | null; outputs?: Output[] }
const joined = (lines: Lines) => (Array.isArray(lines) ? lines.join("") : (lines ?? ""));
// eslint-disable-next-line no-control-regex
const plain = (s: string) => s.replace(/\u001b\[[\d;]*m/g, "");

/** 笔记本：说明、代码，和代码跑出来的文字与图。跑出来的网页不放，它可以带脚本。 */
export function Notebook({ text }: { text: string }) {
  const book = JSON.parse(text) as { cells: Cell[]; metadata?: { language_info?: { name?: string } } };
  const language = book.metadata?.language_info?.name ?? "python";
  return (
    <div className="fp-prose">
      {book.cells.map((cell, i) => cell.cell_type === "markdown" ? <MarkdownMessage key={i} content={joined(cell.source)} evidence /> : (
        <div key={i} className="fp-cell">
          <WrappableCodeBlock code={joined(cell.source)} language={language} filename={cell.execution_count ? `[${cell.execution_count}]` : undefined} maxHeight={480} />
          {cell.outputs?.map((out, j) => {
            const kind = ["image/png", "image/jpeg"].find((k) => out.data?.[k]);
            if (kind) return <img key={j} src={`data:${kind};base64,${joined(out.data![kind]).replace(/\s/g, "")}`} alt={t`第 ${i + 1} 格画出来的图`} />;
            const words = plain(out.ename ? `${out.ename}: ${out.evalue}` : joined(out.text) || joined(out.data?.["text/plain"]));
            return words && <pre key={j} data-bad={!!out.ename || undefined}>{words}</pre>;
          })}
        </div>
      ))}
    </div>
  );
}
