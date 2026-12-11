const SEMANTIC_TAG_RE = /<(h[1-6]|strong|b|em|i|del|s|code|pre|blockquote|ul|ol|table|a)\b/i;

function escapeInline(text: string): string {
  return text.replace(/\u00a0/g, " ");
}

function safeHref(raw: string | null): string {
  const clean = (raw ?? "").trim();
  if (clean.startsWith("http://") || clean.startsWith("https://")) {
    return clean;
  }
  return "";
}

function detectCodeLanguage(el: Element): string {
  const cls = el.getAttribute("class") ?? "";
  const match = /(?:language|lang)-([a-z0-9_+#.-]+)/i.exec(cls);
  return match ? match[1] : "";
}

function renderChildren(node: Node, listDepth: number): string {
  let out = "";
  node.childNodes.forEach((child) => {
    out += renderNode(child, listDepth);
  });
  return out;
}

function renderTable(table: Element): string {
  const rows = Array.from(table.querySelectorAll("tr")).map((tr) =>
    Array.from(tr.children)
      .filter((c) => c.tagName === "TH" || c.tagName === "TD")
      .map((cell) =>
        renderChildren(cell, 0)
          .replace(/\s*\n+\s*/g, " ")
          .replace(/\|/g, "\\|")
          .trim(),
      ),
  );
  const nonEmpty = rows.filter((r) => r.length > 0);
  if (nonEmpty.length === 0) return "";
  const colCount = Math.max(...nonEmpty.map((r) => r.length));
  const pad = (r: string[]) => Array.from({ length: colCount }, (_, i) => r[i] ?? "");
  const header = pad(nonEmpty[0]);
  const sep = header.map(() => "---");
  const body = nonEmpty.slice(1).map(pad);
  const lines = [
    `| ${header.join(" | ")} |`,
    `| ${sep.join(" | ")} |`,
    ...body.map((r) => `| ${r.join(" | ")} |`),
  ];
  return `\n\n${lines.join("\n")}\n\n`;
}

function renderList(list: Element, ordered: boolean, depth: number): string {
  const indent = "  ".repeat(depth);
  let idx = 1;
  const lines: string[] = [];
  for (const child of Array.from(list.children)) {
    if (child.tagName !== "LI") continue;
    const prefix = ordered ? `${idx++}. ` : "- ";
    const raw = renderChildren(child, depth + 1)
      .replace(/^\n+|\n+$/g, "")
      .replace(/\n{2,}/g, "\n");
    if (!raw.trim()) continue;
    const parts = raw.split("\n");
    const formatted = parts
      .map((line, i) => (i === 0 ? `${indent}${prefix}${line.trimStart()}` : line.startsWith("  ") ? line : `${indent}  ${line}`))
      .join("\n");
    lines.push(formatted);
  }
  if (lines.length === 0) return "";
  return depth === 0 ? `\n\n${lines.join("\n")}\n\n` : `\n${lines.join("\n")}`;
}

function renderNode(node: Node, listDepth: number): string {
  if (node.nodeType === Node.TEXT_NODE) {
    return escapeInline(node.textContent ?? "");
  }
  if (node.nodeType !== Node.ELEMENT_NODE) {
    return "";
  }
  const el = node as Element;
  const tag = el.tagName.toLowerCase();
  if (tag === "script" || tag === "style" || tag === "meta" || tag === "link" || tag === "head") {
    return "";
  }
  switch (tag) {
    case "br":
      return "\n";
    case "hr":
      return "\n\n---\n\n";
    case "h1":
    case "h2":
    case "h3":
    case "h4":
    case "h5":
    case "h6": {
      const level = Number(tag[1]);
      const inner = renderChildren(el, listDepth).replace(/\s*\n+\s*/g, " ").trim();
      return inner ? `\n\n${"#".repeat(level)} ${inner}\n\n` : "";
    }
    case "strong":
    case "b": {
      const inner = renderChildren(el, listDepth).trim();
      return inner ? `**${inner}**` : "";
    }
    case "em":
    case "i": {
      const inner = renderChildren(el, listDepth).trim();
      return inner ? `*${inner}*` : "";
    }
    case "del":
    case "s":
    case "strike": {
      const inner = renderChildren(el, listDepth).trim();
      return inner ? `~~${inner}~~` : "";
    }
    case "code": {
      if (el.parentElement?.tagName.toLowerCase() === "pre") {
        return el.textContent ?? "";
      }
      const raw = (el.textContent ?? "").replace(/\r?\n/g, " ").trim();
      if (!raw) return "";
      const fence = raw.includes("`") ? "``" : "`";
      return `${fence}${raw}${fence}`;
    }
    case "pre": {
      const codeEl = el.querySelector("code");
      const lang = detectCodeLanguage(codeEl ?? el);
      const raw = (codeEl?.textContent ?? el.textContent ?? "").replace(/\r\n/g, "\n").replace(/\n+$/, "");
      if (!raw.trim()) return "";
      return `\n\n\`\`\`${lang}\n${raw}\n\`\`\`\n\n`;
    }
    case "blockquote": {
      const inner = renderChildren(el, listDepth).trim();
      if (!inner) return "";
      const quoted = inner
        .split("\n")
        .map((line) => (line.trim() ? `> ${line}` : ">"))
        .join("\n");
      return `\n\n${quoted}\n\n`;
    }
    case "ul":
      return renderList(el, false, listDepth);
    case "ol":
      return renderList(el, true, listDepth);
    case "table":
      return renderTable(el);
    case "a": {
      const label = renderChildren(el, listDepth).replace(/\s*\n+\s*/g, " ").trim();
      const href = safeHref(el.getAttribute("href"));
      if (!href) return label;
      if (!label || label === href) return href;
      return `[${label}](${href})`;
    }
    case "p":
    case "div":
    case "section":
    case "article": {
      const inner = renderChildren(el, listDepth).trim();
      return inner ? `\n\n${inner}\n\n` : "";
    }
    default:
      return renderChildren(el, listDepth);
  }
}

/**
 * Converts pasted semantic HTML (e.g. from Feishu docs, Notion, or web pages) into clean GFM Markdown.
 * Returns null when the HTML carries no semantic formatting, represents only a single code editor <pre>,
 * or matches plainText verbatim so normal pastes remain untouched.
 */
export function convertRichHTMLToMarkdown(html: string, plainText: string): string | null {
  if (!html || !SEMANTIC_TAG_RE.test(html) || typeof DOMParser === "undefined") {
    return null;
  }
  const doc = new DOMParser().parseFromString(html, "text/html");
  const body = doc.body;
  if (!body) return null;

  // Keep single-block editor/terminal code copies untouched as plain text.
  const meaningfulChildren = Array.from(body.children).filter(
    (el) => !["META", "STYLE", "LINK", "SCRIPT"].includes(el.tagName),
  );
  if (
    meaningfulChildren.length === 1 &&
    (meaningfulChildren[0].tagName === "PRE" ||
      (meaningfulChildren[0].children.length === 1 &&
        meaningfulChildren[0].children[0].tagName === "PRE"))
  ) {
    return null;
  }

  const md = renderChildren(body, 0)
    .replace(/\r\n/g, "\n")
    .replace(/[ \t]+\n/g, "\n")
    .replace(/\n{3,}/g, "\n\n")
    .trim();

  if (!md) return null;
  const normPlain = plainText.replace(/\r\n/g, "\n").trim();
  if (md === normPlain) return null;
  return md;
}
