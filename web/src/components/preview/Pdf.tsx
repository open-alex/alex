import { t } from "@lingui/core/macro";
import { useEffect, useRef, useState } from "react";
import type { PDFDocumentProxy } from "pdfjs-dist";
import worker from "pdfjs-dist/legacy/build/pdf.worker.min.mjs?url";

/** 一页一页画出来，滑到跟前的才画。手机的浏览器自己打不开嵌在页面里的 PDF。 */
export function Pdf({ file, onFail }: { file: Blob; onFail: (e: unknown) => void }) {
  const [pdf, setPdf] = useState<PDFDocumentProxy>();
  const [shape, setShape] = useState(1.414);
  useEffect(() => {
    let gone = false, end: (() => Promise<void>) | undefined;
    void (async () => {
      const lib = await import("pdfjs-dist/legacy/build/pdf.min.mjs");
      lib.GlobalWorkerOptions.workerSrc = worker;
      const data = new Uint8Array(await file.arrayBuffer());
      if (gone) return;
      const parts = `/assets/pdf-${lib.version}/`;
      const task = lib.getDocument({ data, cMapUrl: parts + "cmaps/", cMapPacked: true, standardFontDataUrl: parts + "standard_fonts/", wasmUrl: parts + "wasm/" });
      end = () => task.destroy();
      const doc = await task.promise, first = (await doc.getPage(1)).getViewport({ scale: 1 });
      if (gone) return;
      setShape(first.height / first.width);
      setPdf(doc);
    })().catch((e: unknown) => !gone && onFail(e));
    return () => {
      gone = true;
      void end?.();
    };
  }, [file, onFail]);
  return pdf && <div className="fp-pdf">{Array.from({ length: pdf.numPages }, (_, i) => <Page key={i} pdf={pdf} n={i + 1} shape={shape} />)}</div>;
}

function Page({ pdf, n, shape }: { pdf: PDFDocumentProxy; n: number; shape: number }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const [near, setNear] = useState(false);
  const [width, setWidth] = useState(0);
  useEffect(() => {
    const el = canvas.current!;
    const seen = new IntersectionObserver(([e]) => setNear(e!.isIntersecting), { rootMargin: "800px" });
    // 拖宽的时候不必每一步都重画。
    let later = 0;
    const room = new ResizeObserver(() => {
      window.clearTimeout(later);
      later = window.setTimeout(() => setWidth(el.clientWidth), 120);
    });
    seen.observe(el);
    room.observe(el);
    return () => {
      seen.disconnect();
      room.disconnect();
      window.clearTimeout(later);
    };
  }, []);
  useEffect(() => {
    if (!near || !width) return;
    let gone = false, stop: (() => void) | undefined;
    void pdf.getPage(n).then((page) => {
      const el = canvas.current;
      if (gone || !el) return;
      const plain = page.getViewport({ scale: 1 }), viewport = page.getViewport({ scale: (width / plain.width) * Math.min(devicePixelRatio, 2) });
      [el.width, el.height] = [Math.floor(viewport.width), Math.floor(viewport.height)];
      el.style.aspectRatio = `${plain.width} / ${plain.height}`;
      const task = page.render({ canvas: el, viewport });
      stop = () => task.cancel();
      return task.promise.then(() => { el.dataset.drawn = ""; });
    }).catch(() => { /* 滑过去了，回来再画 */ });
    return () => {
      gone = true;
      stop?.();
    };
  }, [pdf, n, near, width]);
  return <canvas ref={canvas} role="img" aria-label={t`第 ${n} 页，共 ${pdf.numPages} 页`} style={{ aspectRatio: `1 / ${shape}` }} />;
}
