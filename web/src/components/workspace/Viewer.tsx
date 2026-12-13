import { useEffect, useMemo, useRef, useState } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import Papa from "papaparse";
import hljs from "highlight.js/lib/core";
import typescript from "highlight.js/lib/languages/typescript";
import json from "highlight.js/lib/languages/json";
import go from "highlight.js/lib/languages/go";
import python from "highlight.js/lib/languages/python";
import { Download, History, Quote, Search, WrapText } from "lucide-react";
import { artifactDownloadUrl } from "../../api/client";
import { type Desk, type Page, tabKey, Pending, useRead } from "./session";
import { attachment, preview, type Preview } from "./documents";
import { HtmlDocument } from "./HtmlDocument";
for (const [name, lang] of Object.entries({
  ts: typescript,
  js: typescript,
  tsx: typescript,
  json,
  go,
  py: python,
}))
  hljs.registerLanguage(name, lang);

function Grid({ rows, select }: { rows: string[][]; select?: (n: number) => void }) {
  const [sort, setSort] = useState(0);
  const list = useMemo(() => {
    const items = rows.slice(1, 501).map((row, i) => ({ row, n: i + 2 }));
    const j = Math.abs(sort) - 1;
    if (sort)
      items.sort(
        (a, b) =>
          Math.sign(sort) * (a.row[j] || "").localeCompare(b.row[j] || "", undefined, { numeric: true }),
      );
    return items;
  }, [rows, sort]);
  return (
    <table>
      <thead>
        <tr>
          <th>#</th>
          {rows[0]?.slice(0, 30).map((v, i) => (
            <th key={i}>
              <button onClick={() => setSort(sort === i + 1 ? -sort : i + 1)}>
                {v} {Math.abs(sort) === i + 1 ? (sort > 0 ? "↑" : "↓") : "↕"}
              </button>
            </th>
          ))}
        </tr>
      </thead>
      <tbody>
        {list.map(({ row, n }) => (
          <tr key={n} onClick={() => select?.(n)}>
            <td>
              <button onClick={() => select?.(n)}>{n}</button>
            </td>
            {row.slice(0, 30).map((v, j) => (
              <td key={j}>{v}</td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  );
}
export function Readable({
  name,
  text,
  rows,
  local,
  select,
}: {
  name: string;
  text: string;
  rows?: string[][];
  local?: boolean;
  select?: (n: number) => void;
}) {
  const csv = useMemo(
    () =>
      rows ??
      (/\.csv$/i.test(name)
        ? Papa.parse<string[]>(text, { preview: 501, skipEmptyLines: false }).data
        : null),
    [name, text, rows],
  );
  if (csv) return <Grid rows={csv} select={select} />;
  if (/\.html?$/i.test(name)) return <HtmlDocument text={text} local={local} />;
  if (/\.md(x|own)?$|\.markdown$/i.test(name))
    return (
      <article className="ws-prose">
        <ReactMarkdown
          remarkPlugins={[remarkGfm]}
          skipHtml
          components={{ img: ({ alt }) => <span>{alt}</span>, a: ({ children }) => <span>{children}</span> }}
        >
          {text}
        </ReactMarkdown>
      </article>
    );
  return <pre className="ws-prose">{text}</pre>;
}
function Media({ blob }: { blob: Blob }) {
  const [url, setURL] = useState("");
  useEffect(() => {
    const u = URL.createObjectURL(blob);
    setURL(u);
    return () => URL.revokeObjectURL(u);
  }, [blob]);
  if (!url) return null;
  return blob.type === "application/pdf" ? (
    <iframe className="h-full w-full" title="PDF 预览" src={url} />
  ) : (
    <img className="max-w-full" alt="文件预览" src={url} />
  );
}
type FilePage = Extract<Page, { kind: "attachment" | "local" | "file" }>;
export function Viewer({ tab, desk }: { tab: FilePage; desk: Desk }) {
  const name = tab.kind === "local" ? tab.file.name : tab.kind === "attachment" ? tab.doc.name : tab.path;
  const key = tabKey(tab);
  const result = useRead<Preview & { revision?: string }>(key, async (signal) => {
    if (tab.kind === "local") return preview(tab.file);
    if (tab.kind === "attachment") return preview(await attachment(tab.doc, desk.space, signal));
    const data = await desk.read(tab.source, "file", signal, tab.path);
    if (data.content.split("\n").length > 5000) throw Error("超过 5000 行，请在节点本地查看");
    if (data.missing) throw Error("此版本中没有该文件，可能已删除");
    return { text: data.content, revision: data.head };
  });
  const [query, setQuery] = useState("");
  const [line, select] = useState(0);
  const [wrap, setWrap] = useState(true);
  const [excerpt, setExcerpt] = useState("");
  const scroller = useRef<HTMLDivElement>(null);
  const text = result.data?.text ?? "";
  const lines = useMemo(() => text.split("\n"), [text]);
  const lang = name.split(".").at(-1)?.toLowerCase() || "";
  const html = /\.html?$/i.test(name);
  const raw =
    !result.data?.rows && (desk.state.raw[key] ?? (!html && !["md", "markdown", "csv", "docx", "xlsx"].includes(lang)));
  const hits = useMemo(
    () =>
      query ? lines.flatMap((t, i) => (t.toLowerCase().includes(query.toLowerCase()) ? [i + 1] : [])) : [],
    [query, lines],
  );
  const painted = useMemo(
    () =>
      raw && hljs.getLanguage(lang) && text.length < 65000
        ? lines.map((t) => hljs.highlight(t, { language: lang, ignoreIllegals: true }).value)
        : null,
    [raw, lang, text, lines],
  );
  const setRaw = (v: boolean) => desk.patch({ raw: { ...desk.state.raw, [key]: v } });
  function jump(n: number) {
    if (n < 1 || n > lines.length) return;
    setRaw(true);
    select(n);
    setExcerpt("");
    requestAnimationFrame(() =>
      scroller.current?.querySelector('[data-line="' + n + '"]')?.scrollIntoView({ block: "center" }),
    );
  }
  const href = tab.kind === "attachment" ? artifactDownloadUrl(tab.doc.id, desk.space) : undefined;
  if (!result.data)
    return (
      <>
        <Pending {...result} />
        {href && (
          <a className="ws-bar" href={href} download={name}>
            下载原文件
          </a>
        )}
      </>
    );
  const { rows, media, note, revision } = result.data;
  const ref = revision?.slice(0, 8) ?? (tab.kind === "attachment" ? tab.doc.id.slice(0, 8) : "本地");
  const citation = excerpt || (line ? lines[line - 1] : "");
  return (
    <>
      <div className="ws-bar">
        <span className="truncate" title={name}>
          {name}
        </span>
        {!media && !rows && <button onClick={() => setRaw(!raw)}>{raw ? "预览" : "源文件"}</button>}
        {tab.kind === "file" && (
          <button title="文件历史" onClick={() => desk.open({ ...tab, kind: "history" })}>
            <History />
          </button>
        )}
        {href ? (
          <a href={href} download={name} title="下载">
            <Download />{html && "下载原文件"}
          </a>
        ) : (
          tab.kind === "file" && (
            <button
              title="下载"
              onClick={() => {
                const a = document.createElement("a");
                a.href = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
                a.download = name.split("/").at(-1)!;
                a.click();
                setTimeout(() => URL.revokeObjectURL(a.href), 1500);
              }}
            >
              <Download />{html && "下载原文件"}
            </button>
          )
        )}
        {tab.kind !== "local" && !media && (
          <button
            disabled={desk.locked}
            title={desk.locked ? "当前会话无法接收引用" : "加入当前草稿"}
            onClick={() =>
              desk.cite(
                `[${name}${line && !excerpt ? "#L" + line : ""} @ ${ref}]${citation ? "\n> " + citation.slice(0, 1200).replaceAll("\n", "\n> ") : ""}`,
              )
            }
          >
            <Quote />
            引用
          </button>
        )}
      </div>
      {note && <small>{note}</small>}
      {!media && !rows && (
        <div className="ws-bar">
          <Search />
          <input
            type="search"
            placeholder="查找 · 回车定位源码"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && hits.length)
                jump(
                  e.shiftKey
                    ? (hits.filter((n) => n < line).at(-1) ?? hits.at(-1)!)
                    : (hits.find((n) => n > line) ?? hits[0]),
                );
            }}
          />
          {query && <small>{hits.length} 行</small>}
          <input
            aria-label="跳转行"
            type="number"
            min={1}
            max={lines.length}
            placeholder="行号"
            className="ws-jump"
            onKeyDown={(e) => {
              if (e.key === "Enter") jump(Number(e.currentTarget.value));
            }}
          />
          <button aria-label="自动换行" aria-pressed={wrap} onClick={() => setWrap(!wrap)}>
            <WrapText />
          </button>
        </div>
      )}
      <div
        ref={scroller}
        className="ws-scroll"
        onMouseUp={() => {
          const s = window.getSelection();
          setExcerpt(
            s && scroller.current?.contains(s.anchorNode) && scroller.current?.contains(s.focusNode)
              ? s.toString().trim().slice(0, 1200)
              : "",
          );
        }}
      >
        {media ? (
          <Media blob={media} />
        ) : raw ? (
          <div className={"ws-source " + (wrap ? "wrap" : "")}>
            {lines.slice(0, 5000).map((t, i) => (
              <div data-line={i + 1} className={line === i + 1 ? "marked" : ""} key={i}>
                <button onClick={() => select(i + 1)}>{i + 1}</button>
                {painted ? <code dangerouslySetInnerHTML={{ __html: painted[i] }} /> : <code>{t}</code>}
              </div>
            ))}
            {lines.length > 5000 && <p>仅展示前 5000 行</p>}
          </div>
        ) : (
          <Readable name={name} local={tab.kind === "local"} rows={rows} text={text} select={select} />
        )}
      </div>
      <div className="ws-bar">
        <small>
          {ref} ·{" "}
          {tab.kind === "local"
            ? "仅本地预览，未上传"
            : excerpt
              ? "已选段落"
              : line
                ? "已选第 " + line + " 行"
                : "只读"}
        </small>
        {tab.kind === "file" && (!tab.source.branch || tab.source.base) && (
          <button
            onClick={() => desk.open({ kind: "changes", source: { ...tab.source, revision: undefined } })}
          >
            查看变更
          </button>
        )}
      </div>
    </>
  );
}
