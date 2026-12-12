import { Unzip, UnzipInflate, strFromU8 } from "fflate";
import { artifactDownloadUrl } from "../../api/client";
import type { DocumentRef } from "./session";

export const maxBytes = 5 * 1024 * 1024;
const maxXML = 4 * 1024 * 1024;
const utf8 = new TextDecoder("utf-8", { fatal: true });
export async function attachment(doc: DocumentRef, space: string, signal: AbortSignal) {
  if (doc.size > maxBytes) throw Error("文件超过 5 MB，请下载后查看");
  const r = await fetch(artifactDownloadUrl(doc.id, space), { signal, credentials: "same-origin" });
  if (!r.ok || !r.body) throw Error("无法读取此附件，可能已过期或不属于当前空间");
  const reader = r.body.getReader(),
    chunks: BlobPart[] = [];
  let size = 0;
  while (true) {
    const { value, done } = await reader.read();
    if (done) break;
    size += value.length;
    if (size > maxBytes) {
      await reader.cancel();
      throw Error("文件超过预览上限");
    }
    chunks.push(value.slice());
  }
  return new File(chunks, doc.name, { type: r.headers.get("Content-Type") || "" });
}

// Only inflate the document parts used for the preview, with a shared expansion budget.
function officeParts(data: Uint8Array, word: boolean) {
  const parts = new Map<string, Document>();
  let total = 0;
  const zip = new Unzip((file) => {
    if (
      !(word
        ? file.name === "word/document.xml"
        : ["xl/sharedStrings.xml", "xl/worksheets/sheet1.xml"].includes(file.name))
    )
      return;
    if ((file.originalSize ?? 0) > maxXML) throw Error("文档展开后过大");
    const chunks: Uint8Array[] = [];
    file.ondata = (error, chunk, final) => {
      if (error) throw Error("无法读取 Office 文件");
      total += chunk.length;
      if (total > maxXML) throw Error("文档展开后过大");
      chunks.push(chunk);
      if (final) {
        const bytes = new Uint8Array(chunks.reduce((n, c) => n + c.length, 0));
        let i = 0;
        for (const c of chunks) {
          bytes.set(c, i);
          i += c.length;
        }
        const xml = strFromU8(bytes);
        if (/<!DOCTYPE|<!ENTITY/i.test(xml)) throw Error("不支持含外部实体的文档");
        const doc = new DOMParser().parseFromString(xml, "application/xml");
        if (doc.querySelector("parsererror")) throw Error("Office 文档格式错误");
        parts.set(file.name, doc);
      }
    };
    file.start();
  });
  zip.register(UnzipInflate);
  for (let i = 0; i < data.length; i += 2048) zip.push(data.subarray(i, i + 2048), i + 2048 >= data.length);
  return parts;
}
const elements = (doc: Document | Element | undefined, name: string) =>
  Array.from(doc?.getElementsByTagNameNS("*", name) ?? []);
function sheet(parts: Map<string, Document>) {
  const strings = elements(parts.get("xl/sharedStrings.xml"), "si").map((el) => el.textContent ?? "");
  const rows = elements(parts.get("xl/worksheets/sheet1.xml"), "row").slice(0, 501);
  if (!rows.length) throw Error("未找到可显示的工作表");
  return rows.map((row) => {
    const cells: string[] = [];
    for (const cell of elements(row, "c")) {
      const col = cell.getAttribute("r")?.match(/^[A-Z]+/)?.[0];
      const index = col ? [...col].reduce((n, c) => 26 * n + c.charCodeAt(0) - 64, 0) - 1 : cells.length;
      if (index >= 30) continue;
      while (cells.length < index) cells.push("");
      const v = cell.textContent ?? "";
      cells[index] =
        cell.getAttribute("t") === "s"
          ? (strings[Number(v)] ?? "")
          : (elements(cell, "v")[0]?.textContent ?? v);
    }
    return cells;
  });
}
export type Preview = { text: string; rows?: string[][]; media?: Blob; note?: string };
export async function preview(file: File): Promise<Preview> {
  if (file.size > maxBytes) throw Error("文件超过 5 MB，请在本机查看");
  const bytes = new Uint8Array(await file.arrayBuffer());
  const ext = file.name.split(".").pop()?.toLowerCase();
  if (ext === "xlsx" || ext === "docx") {
    const parts = officeParts(bytes, ext === "docx");
    if (ext === "xlsx")
      return {
        text: "",
        rows: sheet(parts),
        note: "首张工作表 · 仅显示原始值或公式缓存，最多 500 行、30 列",
      };
    const paragraphs = elements(parts.get("word/document.xml"), "p");
    if (!paragraphs.length) throw Error("未找到正文");
    return { text: paragraphs.map((p) => p.textContent).join("\n"), note: "Word 正文 · 不还原分页与批注" };
  }
  if (ext === "pdf" && strFromU8(bytes.slice(0, 5)) === "%PDF-")
    return { text: "", media: file.slice(0, file.size, "application/pdf") };
  if (ext && ["jpg", "jpeg", "png", "gif", "webp"].includes(ext))
    return { text: "", media: file.slice(0, file.size, "image/" + (ext === "jpg" ? "jpeg" : ext)) };
  if (bytes.length > 262144) throw Error("文本超过 256 KB，请下载查看");
  if (bytes.includes(0)) throw Error("暂不支持这种二进制文件");
  const text = utf8.decode(bytes);
  if (text.split("\n").length > 5000) throw Error("文本超过 5000 行");
  return { text };
}
