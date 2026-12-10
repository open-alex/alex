import type { ContextPackDTO } from "../api/client";
import type { ContextChunk } from "../components/beautifui/ContextCards";

/** Maps a Matter's live ContextPack into Beautiful UI ContextCards chunks. */
export function mapContextPackToChunks(pack?: ContextPackDTO): ContextChunk[] {
  if (!pack) return [];
  const chunks: ContextChunk[] = [];
  if (pack.intent) {
    chunks.push({
      title: "Locked Goal",
      chars: `${pack.intent.length} chars`,
      body: pack.intent,
      source: `ContextPack v${pack.version} · Intent`,
      badge: "INT",
      tone: "bg-accent",
    });
  }
  if (pack.background) {
    chunks.push({
      title: "Origin Conversation Snapshot",
      chars: `${pack.background.length} chars`,
      body: pack.background,
      source: "Inherited when forked from Thread",
      badge: "CTX",
      tone: "bg-ink-3",
    });
  }
  for (const d of pack.directives ?? []) {
    chunks.push({
      title: d.text.length > 56 ? `${d.text.slice(0, 56)}…` : d.text,
      chars: "pinned",
      body: d.text,
      source: d.source_ref ? `Directive · ${d.source_ref}` : "Pinned Directive",
      badge: "PIN",
      tone: "bg-green",
    });
  }
  for (const p of pack.pitfalls ?? []) {
    const body = `${p.failed_because}${p.do_not_repeat && p.do_not_repeat !== p.failed_because ? ` — ${p.do_not_repeat}` : ""}`;
    chunks.push({
      title: p.tried,
      chars: "avoid",
      body,
      source: "Pitfall · Do Not Repeat",
      badge: "ERR",
      tone: "bg-orange",
    });
  }
  return chunks;
}
