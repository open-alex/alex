import { useEffect, useState, useSyncExternalStore, type RefObject } from "react";
import { flushSync } from "react-dom";

type Drawn = { src: string; width: number; height: number; type: string; title?: string; words: string };
/** Not a diagram the library knows how to draw, and what it says about that. */
type Wrong = { line?: number; reason: string };
type Result = Drawn | Wrong | "failed";

// An answer that ends is drawn anew as a saved message. Its diagrams must be there at once, or the page would jump.
const known = new Map<string, Drawn | Wrong>();

const theme = () => document.documentElement.dataset.theme;
const drawingTheme = () => document.documentElement.dataset.diagramTheme ?? theme();
const onTheme = (changed: () => void) => {
  const observer = new MutationObserver(changed);
  observer.observe(document.documentElement, { attributeFilter: ["data-theme", "data-diagram-theme"] });
  return () => observer.disconnect();
};

/** The library's own colours tell the parts apart, everything else takes the colours of the page. */
function look() {
  const css = getComputedStyle(document.documentElement);
  const token = (name: string) => css.getPropertyValue(`--${name}`).trim();
  const [card, ink, line, edge] = [token("card"), token("ink"), token("ink-3"), token("border-strong")];
  return {
    fontFamily: token("aui-font"), fontSize: "13px", strokeWidth: 1, clusterStrokeWidth: 1, dropShadow: "none",
    background: card, mainBkg: card, primaryColor: card, secondaryColor: card, tertiaryColor: card,
    noteBkgColor: card, edgeLabelBackground: card, altSectionBkgColor: card, bkgColorArray: Array(12).fill(card),
    primaryTextColor: ink, textColor: ink, titleColor: ink, noteTextColor: ink, signalTextColor: ink,
    lineColor: line, nodeBorder: line, primaryBorderColor: line, signalColor: line, sequenceNumberColor: card,
    noteBorderColor: token("attention"), gridColor: edge,
  };
}

async function draw(key: string, code: string): Promise<Result> {
  try {
    const config = {
      securityLevel: "strict" as const,
      // What a diagram may not choose for itself: it would no longer be readable in the other theme.
      secure: ["theme", "themeVariables", "darkMode", "fontFamily", "fontSize"],
      theme: theme() === "dark" ? ("dark" as const) : ("default" as const),
      themeVariables: look(),
    };
    const { default: mermaid } = await import("mermaid");
    const { svg, width, height, diagramType: type } = await mermaid.render("diagram", code, { config });
    const root = new DOMParser().parseFromString(svg, "image/svg+xml").documentElement;
    // The backgrounds a sequence diagram picks for itself suit one theme. As a tint, the words on them are read in both.
    for (const area of root.querySelectorAll("rect.rect")) {
      area.setAttribute("fill-opacity", ".15");
      if (!area.hasAttribute("stroke")) area.setAttribute("stroke", "#8888");
    }
    const words = [...root.querySelectorAll("text, foreignObject")].filter((e) => !e.closest(".edgeLabels, .tick")).map((e) => e.textContent.trim());
    // As an image it cannot run a script, follow a link or load anything, whatever its text says.
    const src = "data:image/svg+xml;charset=utf-8," + encodeURIComponent(new XMLSerializer().serializeToString(root));
    const drawn = { src, width, height, type, title: root.querySelector(":scope > title")?.textContent, words: [...new Set(words)].filter(Boolean).join(" ").slice(0, 200) };
    known.set(key, drawn);
    return drawn;
  } catch (err) {
    // Only what is wrong with the text stays wrong. A part that did not arrive may do so the next time.
    const { code: kind, line, shortMessage: reason } = err as { code?: string; line?: number; shortMessage?: string };
    if (!kind || kind === "INTERNAL" || !reason) return "failed";
    known.set(key, { line, reason });
    return { line, reason };
  }
}

// One after another, with a moment in between: many at once would keep the page from answering.
let last: Promise<unknown> = Promise.resolve();
function inTurn<T>(work: () => T) {
  const mine = last.then(() => new Promise((next) => setTimeout(next))).then(work);
  last = mine;
  return mine;
}

/** What a block is read in. What only moves sideways, like a wide table, can be told from it by having nothing below. */
export function pageOf(block: HTMLElement) {
  let page = block.parentElement!;
  for (; page.parentElement; page = page.parentElement) {
    const { overflowX, overflowY } = getComputedStyle(page);
    if (/auto|scroll/.test(overflowY) && (page.scrollHeight > page.clientHeight || !/auto|scroll/.test(overflowX))) break;
  }
  return page;
}

/** Changes the height of a block where it stands. What is being read stays: the text below it when the block
    begins above the line that is read, the text above it otherwise. That line is the edge of the screen, or as
    far down as line says, in screens. At its end the page stays there, since the words that were about to show
    come along with the change. */
export function inPlace(block: HTMLElement, change: () => void, line = 0) {
  const page = pageOf(block);
  const above = block.getBoundingClientRect().top < page.getBoundingClientRect().top + line * page.clientHeight;
  const { scrollTop, scrollHeight, clientHeight } = page;
  flushSync(change);
  // By the page and not by the block: the space around that may change as well.
  if (above || scrollHeight - scrollTop - clientHeight <= 100) page.scrollTop = scrollTop + page.scrollHeight - scrollHeight;
}

/** The diagram a piece of Mermaid stands for, in the colours of the page. Nothing while there is only its code to show. */
export function useDiagram(code: string, unfinished: boolean, block: RefObject<HTMLElement | null>): Result | undefined {
  const key = useSyncExternalStore(onTheme, drawingTheme) + code;
  const [shown, setShown] = useState<{ code: string; result?: Result }>({ code, result: known.get(key) });
  useEffect(() => {
    if (unfinished) return;
    let gone = false;
    void (async () => {
      const result = known.get(key) ?? (await inTurn(() => (gone ? undefined : (known.get(key) ?? draw(key, code)))));
      if (!gone) inPlace(block.current!, () => setShown({ code, result }));
    })();
    return () => {
      gone = true;
    };
  }, [key, code, unfinished, block]);
  return unfinished || shown.code !== code ? undefined : shown.result;
}
