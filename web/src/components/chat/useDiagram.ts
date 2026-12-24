import { useEffect, useState, useSyncExternalStore, type RefObject } from "react";
import { flushSync } from "react-dom";

type Drawn = { src: string; width: number; height: number };
/** What became of a diagram: drawn, not a diagram the library knows how to draw, or not tried because something broke. */
type Result = Drawn | "invalid" | "failed";

// An answer that ends is drawn anew as a saved message. Its diagrams must be there at once, or the page would jump.
const known = new Map<string, Drawn | "invalid">();

const theme = () => document.documentElement.dataset.theme;
const onTheme = (changed: () => void) => {
  const observer = new MutationObserver(changed);
  observer.observe(document.documentElement, { attributeFilter: ["data-theme"] });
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

/** The backgrounds a sequence diagram picks for itself suit one theme. As a tint, the words on them are read in both. */
function tint(svg: string) {
  const root = new DOMParser().parseFromString(svg, "image/svg+xml").documentElement;
  for (const area of root.querySelectorAll("rect.rect")) {
    area.setAttribute("fill-opacity", ".15");
    if (!area.hasAttribute("stroke")) area.setAttribute("stroke", "#8888");
  }
  return new XMLSerializer().serializeToString(root);
}

async function draw(key: string, code: string): Promise<Result> {
  const config = {
    securityLevel: "strict" as const,
    // What a diagram may not choose for itself: it would no longer be readable in the other theme.
    secure: ["theme", "themeVariables", "darkMode", "fontFamily", "fontSize"],
    theme: theme() === "dark" ? ("dark" as const) : ("default" as const),
    themeVariables: look(),
  };
  try {
    const { default: mermaid } = await import("mermaid");
    const { svg, width, height } = await mermaid.render("diagram", code, { config });
    // As an image it cannot run a script, follow a link or load anything, whatever its text says.
    const src = "data:image/svg+xml;charset=utf-8," + encodeURIComponent(tint(svg).replace(/max-width:[^;"]*;?/, ""));
    const drawn = { src, width, height };
    known.set(key, drawn);
    return drawn;
  } catch (err) {
    // Only what is wrong with the text stays wrong. A part that did not arrive may do so the next time.
    const reason = (err as { code?: string }).code;
    if (!reason || reason === "INTERNAL") return "failed";
    known.set(key, "invalid");
    return "invalid";
  }
}

/** Changes the height of a block where it stands. What is being read stays: the text below it when the block
    begins above the screen or the page is at its end, the text above it otherwise. */
function inPlace(block: HTMLElement, change: () => void) {
  let page = block.parentElement!;
  while (page.parentElement && !/auto|scroll/.test(getComputedStyle(page).overflowY)) page = page.parentElement;
  const { top, bottom } = block.getBoundingClientRect();
  const below = top < page.getBoundingClientRect().top || page.scrollHeight - page.scrollTop - page.clientHeight <= 100;
  flushSync(change);
  if (below) page.scrollTop += block.getBoundingClientRect().bottom - bottom;
}

/** The diagram a piece of Mermaid stands for, in the colours of the page. Nothing while there is only its code to show. */
export function useDiagram(code: string, unfinished: boolean, block: RefObject<HTMLElement | null>): Result | undefined {
  const key = useSyncExternalStore(onTheme, theme) + code;
  const [shown, setShown] = useState<{ code: string; result?: Result }>({ code, result: known.get(key) });
  useEffect(() => {
    if (unfinished) return;
    let gone = false;
    void (async () => {
      const result = await (known.get(key) ?? draw(key, code));
      if (!gone) inPlace(block.current!, () => setShown({ code, result }));
    })();
    return () => {
      gone = true;
    };
  }, [key, code, unfinished, block]);
  return unfinished || shown.code !== code ? undefined : shown.result;
}
