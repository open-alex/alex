import { t } from "@lingui/core/macro";
import { ArrowDown, ArrowUp, ArrowUpDown, Check, ChevronLeft, ChevronRight, Copy, Download, Maximize2, Search, Table2, X } from "lucide-react";
import { useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import type { ExtraProps } from "react-markdown";
import { locale } from "@/i18n";
import "./table-reader.css";

type Tag = NonNullable<ExtraProps["node"]>;
const tags = (node: Tag) => node.children.filter((child): child is Tag => child.type === "element");

// Read Markdown's rendered tree only when asked. Reading the DOM would also copy
// the buttons Alex adds for downloading files and would lose the line breaks.
function words(child: Tag["children"][number]): string {
  if (child.type !== "element") return child.type === "text" ? child.value : "";
  // remark emits both <br> and its newline text node.
  if (child.tagName === "img") return String(child.properties.alt ?? "");
  return child.children.map(words).join("");
}

function openReader(node: Tag, live: boolean, opener: HTMLButtonElement) {
  const [headers, ...rows] = tags(node).flatMap((section) => tags(section).map((tr) => tags(tr).map(words)));
  if (!headers) return;
  // A live answer is replaced by its saved message when the turn ends. Keep
  // the reader and its immutable selection alive across that unmount.
  const dialog = document.createElement("dialog");
  dialog.className = "table-reader";
  dialog.setAttribute("aria-label", t`完整表格`);
  document.body.append(dialog);
  const root = createRoot(dialog);
  const close = () => dialog.close();
  dialog.addEventListener("close", () => {
    window.removeEventListener("popstate", close);
    root.unmount();
    dialog.remove();
    if (opener.isConnected) opener.focus({ preventScroll: true });
  }, { once: true });
  window.addEventListener("popstate", close);
  dialog.addEventListener("keydown", (event) => {
    event.stopPropagation();
    if (event.key === "Escape" && !event.isComposing) {
      event.preventDefault(); // Chromium otherwise clears the search input before it dismisses the dialog.
      close();
    }
  });
  dialog.addEventListener("click", (event) => { if (event.target === dialog) close(); });
  root.render(<Reader headers={headers} rows={rows} live={live} close={close} />);
  dialog.showModal();
}

export function ReadableTable({ node, children, live = false }: ExtraProps & { children?: ReactNode; live?: boolean }) {
  const preview = useRef<HTMLDivElement>(null);
  const [wide, setWide] = useState(false);
  useLayoutEffect(() => {
    const box = preview.current!;
    const measure = () => setWide(box.scrollWidth > box.clientWidth + 1);
    const observer = new ResizeObserver(measure);
    observer.observe(box);
    observer.observe(box.querySelector("table")!);
    measure();
    return () => observer.disconnect();
  }, []);
  return (
    <div className="table-preview">
      <div ref={preview} data-table className="my-2 w-full overflow-x-auto rounded-lg border border-[var(--border)] bg-[var(--card)]">
        <table>{children}</table>
      </div>
      <div className="table-preview-actions">
        {wide && <span>{t`左右滑动查看更多`}</span>}
        {node && <button type="button" aria-haspopup="dialog" className="table-preview-open" onClick={(e) => openReader(node, live, e.currentTarget)}>
          <Maximize2 size={13} />{t`查看完整表格`}
        </button>}
      </div>
    </div>
  );
}

// Quote even the header. A leading formula marker, possibly hidden by whitespace
// or a control character, must be treated as text by a spreadsheet.
const safe = (cell: string) => /^[\s\p{Cc}\p{Cf}]*[=+@\-＝＋＠－]/u.test(cell) ? "'" + cell : cell;
const csvCell = (cell: string) => '"' + safe(cell).replace(/"/g, '""').replace(/\r\n?|\n/g, "\r\n") + '"';
const clipCell = (cell: string) => safe(cell.replace(/[\t\r\n]+/g, " "));

function download(rows: string[][]) {
  const text = rows.map((row) => row.map(csvCell).join(",")).join("\r\n");
  const link = document.createElement("a");
  link.download = "alex-table.csv";
  link.href = URL.createObjectURL(new Blob(["\uFEFF", text], { type: "text/csv;charset=utf-8" }));
  link.click();
  window.setTimeout(() => URL.revokeObjectURL(link.href), 60_000);
}

const perPage = 50;
const collator = new Intl.Collator(locale, { numeric: true, sensitivity: "base" });
const decimal = /^[+-]?(?:\d+|\d{1,3}(?:,\d{3})+)(?:\.\d+)?$/;
function compare(a: string, b: string) {
  if (decimal.test(a) && decimal.test(b)) return Number(a.replaceAll(",", "")) - Number(b.replaceAll(",", ""));
  return collator.compare(a, b);
}

/** 没有 close 的是嵌在别处的，标题由那里写。 */
export function Reader({ headers, rows, live, close }: { headers: string[]; rows: string[][]; live: boolean; close?: () => void }) {
  const [filter, setFilter] = useState("");
  const [sort, setSort] = useState<{ column: number; descending: boolean }>();
  const [page, setPage] = useState(0);
  const [notice, setNotice] = useState("");
  const grid = useRef<HTMLDivElement>(null);
  const matching = useMemo(() => {
    const term = filter.trim().toLowerCase();
    const result = term ? rows.filter((row) => row.some((cell) => cell.toLowerCase().includes(term))) : rows;
    if (!sort) return result;
    const { column, descending } = sort;
    return [...result].sort((a, b) => compare(a[column] ?? "", b[column] ?? "") * (descending ? -1 : 1));
  }, [rows, filter, sort]);
  const count = matching.length, total = rows.length;
  const first = page * perPage;
  const go = (index: number) => {
    if (grid.current) grid.current.scrollTop = 0;
    setPage(index);
    setNotice("");
  };
  const copy = async () => {
    try {
      await navigator.clipboard.writeText([headers, ...matching].map((row) => row.map(clipCell).join("\t")).join("\n"));
      setNotice(t`已复制`);
    } catch {
      setNotice(t`无法访问剪贴板，请导出 CSV`);
    }
  };
  return (
    <div className="table-reader-panel">
      {close && <header>
        <Table2 size={18} />
        <h2>{t`完整表格`}</h2>
        <span className="tr-total" aria-live="polite">{t`${count} / ${total} 行`}</span>
        <button type="button" aria-label={t`关闭`} onClick={close}><X size={18} /></button>
      </header>}
      {live && <p className="tr-note">{t`显示打开时的内容。回答还在更新，重新打开可查看最新内容。`}</p>}
      <div className="tr-tools">
        <label>
          <Search size={15} />
          <input type="search" placeholder={t`筛选所有列`} aria-label={t`筛选所有列`} value={filter}
            onChange={(e) => { setFilter(e.target.value); go(0); }} />
        </label>
        <button type="button" disabled={!count} aria-label={t`复制表格`} onClick={copy}>
          {notice === t`已复制` ? <Check size={15} /> : <Copy size={15} />}{t`复制表格`}
        </button>
        <button type="button" disabled={!count} onClick={() => download([headers, ...matching])}>
          <Download size={15} />{t`导出 CSV`}
        </button>
      </div>
      <div className="tr-scroll" ref={grid} tabIndex={0} role="region" aria-label={t`表格内容`}>
        <table>
          <thead><tr>{headers.map((value, column) => {
            const selected = sort?.column === column;
            const Icon = !selected ? ArrowUpDown : sort.descending ? ArrowDown : ArrowUp;
            return (
              <th key={column} scope="col" aria-sort={!selected ? "none" : sort.descending ? "descending" : "ascending"}>
                <button type="button" onClick={() => {
                  setSort(selected && sort.descending ? undefined : { column, descending: selected });
                  go(0);
                }}>
                  {value || t`第 ${column + 1} 列`}<Icon size={14} aria-hidden />
                </button>
              </th>
            );
          })}</tr></thead>
          <tbody>{matching.slice(first, first + perPage).map((row, i) => (
            <tr key={i}>{row.map((value, j) => <td key={j}>{value}</td>)}</tr>
          ))}</tbody>
        </table>
        {!count && <p role="status">{t`没有匹配的行`}</p>}
      </div>
      <footer>
        <span role="status">{notice || (close ? t`复制和导出包含筛选后的所有行` : t`${count} / ${total} 行`)}</span>
        {count > perPage && (
          <div>
            <button type="button" aria-label={t`上一页`} disabled={!page} onClick={() => go(page - 1)}><ChevronLeft size={16} /></button>
            <span>{page + 1} / {Math.ceil(count / perPage)}</span>
            <button type="button" aria-label={t`下一页`} disabled={first + perPage >= count} onClick={() => go(page + 1)}><ChevronRight size={16} /></button>
          </div>
        )}
      </footer>
    </div>
  );
}
