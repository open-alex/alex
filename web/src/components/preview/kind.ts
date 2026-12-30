export type Kind = "picture" | "video" | "audio" | "pdf" | "page" | "markdown" | "diagram" | "table" | "sheet" | "document" | "slides" | "notebook" | "text" | "unknown";

// 浏览器按类型决定怎么放，设备不一定报得对，自己写清楚。
const media: Record<string, string> = {
  png: "image/png", jpg: "image/jpeg", jpeg: "image/jpeg", gif: "image/gif", webp: "image/webp", avif: "image/avif", bmp: "image/bmp", ico: "image/x-icon", svg: "image/svg+xml",
  heic: "image/heic", heif: "image/heif", tif: "image/tiff", tiff: "image/tiff",
  mp4: "video/mp4", m4v: "video/mp4", mov: "video/quicktime", webm: "video/webm", ogv: "video/ogg", mkv: "video/x-matroska",
  mp3: "audio/mpeg", wav: "audio/wav", m4a: "audio/mp4", aac: "audio/aac", ogg: "audio/ogg", oga: "audio/ogg", opus: "audio/ogg", flac: "audio/flac", weba: "audio/webm",
};
const kinds: Record<string, Kind> = {
  pdf: "pdf", html: "page", htm: "page", md: "markdown", mdx: "markdown", markdown: "markdown", mmd: "diagram", mermaid: "diagram",
  csv: "table", tsv: "table", xlsx: "sheet", xlsm: "sheet", docx: "document", pptx: "slides", ipynb: "notebook",
};
/** 能看出样子、也能看源码的那些。 */
export const hasSource = (kind: Kind, name: string) => ["page", "markdown", "diagram", "table", "notebook"].includes(kind) || endingOf(name) === "svg";

export const endingOf = (name: string) => /\.([^./]+)$/.exec(name)?.[1]?.toLowerCase() ?? "";

/** 先看名字，名字说不清再看内容开头。文字还是别的，以内容为准。 */
export async function kindOf(name: string, file: Blob): Promise<{ kind: Kind; type?: string }> {
  const ending = endingOf(name), head = new Uint8Array(await file.slice(0, 8192).arrayBuffer());
  const starts = (...bytes: number[]) => bytes.every((b, i) => head[i] === b);
  if (starts(0x25, 0x50, 0x44, 0x46)) return { kind: "pdf" };
  const zipped = starts(0x50, 0x4b);
  const kind = kinds[ending];
  if (zipped && (kind === "sheet" || kind === "document" || kind === "slides")) return { kind };
  // .ts 是 TypeScript，不是录像；起了图片的名字、里面是文字的也照文字看。
  const type = media[ending] ?? (/^(?:image|audio|video)\//.test(file.type) ? file.type : undefined);
  const words = isText(head);
  if (type && (!words || type === "image/svg+xml") && file.size) return { kind: type.startsWith("image/") ? "picture" : type.startsWith("video/") ? "video" : "audio", type };
  if (!words) return { kind: "unknown" };
  return { kind: kind && !["pdf", "sheet", "document", "slides"].includes(kind) ? kind : "text" };
}

const marked = (head: Uint8Array) => (head[0] === 0xff && head[1] === 0xfe ? "utf-16le" : head[0] === 0xfe && head[1] === 0xff ? "utf-16be" : undefined);
function isText(head: Uint8Array) {
  if (marked(head)) return true;
  // 控制字符除了换行、制表、终端颜色，文字里不会有。
  const odd = head.filter((b) => b < 32 && ![9, 10, 12, 13, 27].includes(b)).length;
  return !head.includes(0) && odd <= head.length / 100;
}

/** 看得多了页面会卡，长的只取开头。 */
export const MOST_TEXT = 2 << 20;
export async function textOf(file: Blob, most = MOST_TEXT): Promise<{ text: string; cut: boolean }> {
  const data = new Uint8Array(await file.slice(0, most).arrayBuffer()), cut = file.size > most;
  const decode = (as: string, fatal = false) => new TextDecoder(as, { fatal }).decode(data, { stream: cut });
  const as = marked(data);
  if (as) return { text: decode(as), cut };
  try {
    return { text: decode("utf-8", true), cut };
  } catch {
    return { text: decode("gb18030"), cut }; // 国内的表格和旧文件多半是它
  }
}

/** 一格里可以有逗号、换行和写成两个的引号。 */
export function cellsOf(text: string, by: string): string[][] {
  const rows: string[][] = [];
  let row: string[] = [], cell = "", quoted = false;
  const end = () => { row.push(cell); cell = ""; };
  for (let i = 0; i < text.length; i++) {
    const c = text[i]!;
    if (quoted) {
      if (c !== '"') cell += c;
      else if (text[i + 1] === '"') { cell += c; i++; }
      else quoted = false;
    } else if (c === '"' && !cell) quoted = true;
    else if (c === by) end();
    else if (c === "\n" || c === "\r") {
      if (c === "\r" && text[i + 1] === "\n") i++;
      end();
      rows.push(row);
      row = [];
    } else cell += c;
  }
  if (cell || row.length) { end(); rows.push(row); }
  return rows.filter((r) => r.length > 1 || r[0]);
}
