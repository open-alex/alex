import { useEffect, useRef, useState } from "react";
import { Reader } from "@/components/chat/TableReader";

/** 两个库都会带来自己的样式，也会照文件里写的画出链接。各画在自己的一小块里，只留得住真的网址。 */
function useDrawn(draw: (into: HTMLElement) => Promise<void | (() => void)>, onFail: (e: unknown) => void) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const root = box.current!.shadowRoot ?? box.current!.attachShadow({ mode: "open" });
    const into = document.createElement("div");
    root.replaceChildren(into);
    let gone = false, leave: void | (() => void);
    const tame = () => {
      for (const a of into.querySelectorAll("a")) {
        const to = a.getAttribute("href") ?? "";
        if (/^(?:https?:|mailto:)/i.test(to)) Object.assign(a, { target: "_blank", rel: "noopener noreferrer" });
        else if (!to.startsWith("#")) a.removeAttribute("href");
      }
    };
    // 幻灯片滑到了才画，后来的链接也要管。
    const later = new MutationObserver(tame);
    later.observe(into, { childList: true, subtree: true });
    draw(into).then((end) => {
      tame();
      if (gone) end?.();
      else leave = end;
    }).catch((e: unknown) => !gone && onFail(e));
    return () => {
      gone = true;
      later.disconnect();
      leave?.();
    };
  }, [draw, onFail]);
  return box;
}

export function Document({ file, onFail }: { file: Blob; onFail: (e: unknown) => void }) {
  const [draw] = useState(() => async (into: HTMLElement) => {
    const { renderAsync } = await import("docx-preview");
    // renderAltChunks 会把文件里带的网页不加限制地放进来。
    await renderAsync(file, into, undefined, { renderAltChunks: false, useBase64URL: true });
    into.append(Object.assign(document.createElement("style"), { textContent: ".docx-wrapper { background: #f4f4f5 !important; }" }));
    // 一页纸比这一栏宽，缩到刚好放下。
    const page = into.querySelector<HTMLElement>("section");
    const paper = page ? page.offsetWidth + 60 : 0;
    const fit = () => { into.style.zoom = String(Math.min(1, into.parentNode instanceof ShadowRoot && paper ? (into.parentNode.host as HTMLElement).clientWidth / paper : 1)); };
    const room = new ResizeObserver(fit);
    room.observe((into.getRootNode() as ShadowRoot).host);
    return () => room.disconnect();
  });
  return <div ref={useDrawn(draw, onFail)} className="fp-office" data-office="document" />;
}

export function Slides({ file, onFail }: { file: Blob; onFail: (e: unknown) => void }) {
  const [draw] = useState(() => async (into: HTMLElement) => {
    const { PptxViewer, RECOMMENDED_ZIP_LIMITS } = await import("@aiden0z/pptx-renderer");
    const viewer = await PptxViewer.open(await file.arrayBuffer(), into, { zipLimits: RECOMMENDED_ZIP_LIMITS, externalMedia: "block", pdfjs: false, lazySlides: true, lazyMedia: true, listOptions: { windowed: true, initialSlides: 3 } });
    return () => viewer.destroy();
  });
  return <div ref={useDrawn(draw, onFail)} className="fp-office" data-office="slides" />;
}

const said = (cell: unknown) => (cell instanceof Date ? cell.toISOString().replace(/T00:00:00.000Z$/, "").replace("T", " ").replace(/\.000Z$/, "") : String(cell ?? ""));
export function Sheets({ file, onFail }: { file: Blob; onFail: (e: unknown) => void }) {
  const [sheets, setSheets] = useState<{ sheet: string; rows: string[][] }[]>();
  const [at, setAt] = useState(0);
  useEffect(() => {
    let gone = false;
    void import("read-excel-file/browser").then(({ default: read }) => read(file)).then((all) => {
      if (!gone) setSheets(all.map(({ sheet, data }) => ({ sheet, rows: data.map((row) => row.map(said)) })));
    }).catch((e: unknown) => !gone && onFail(e));
    return () => { gone = true; };
  }, [file, onFail]);
  if (!sheets) return null;
  return (
    <div className="fp-fill" data-office="sheet">
      <Grid key={at} rows={sheets[at]?.rows ?? []} />
      {sheets.length > 1 && (
        <div className="fp-sheets" role="tablist">
          {sheets.map(({ sheet }, i) => <button key={i} type="button" role="tab" aria-selected={i === at} onClick={() => setAt(i)}>{sheet}</button>)}
        </div>
      )}
    </div>
  );
}

/** 第一行当表头，和回答里的表格一样能筛、能排。 */
export function Grid({ rows }: { rows: string[][] }) {
  const wide = rows.reduce((most, row) => Math.max(most, row.length), 0);
  const [headers = [], ...rest] = rows.map((row) => (row.length < wide ? [...row, ...Array<string>(wide - row.length).fill("")] : row));
  return <div className="table-reader fp-grid"><Reader headers={headers} rows={rest} live={false} /></div>;
}
