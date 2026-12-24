/** Where one of the words first shows. A word may run across several nodes, as in colored code. */
function findWords(el: Element, words: string[]): Range | undefined {
  const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  const nodes: Text[] = [];
  while (walk.nextNode()) nodes.push(walk.currentNode as Text);
  const text = nodes.map((n) => n.data).join("").toLowerCase();
  let at = Math.min(...words.map((w) => text.indexOf(w.toLowerCase())).filter((i) => i >= 0));
  for (const node of nodes) {
    if (at < node.length) {
      const range = document.createRange();
      range.setStart(node, at);
      range.setEnd(node, at + 1);
      return range;
    }
    at -= node.length;
  }
}

/** Brings the words searched for to the middle of the screen, or the message itself when they are not in its text. */
export function scrollToMessage(scroller: HTMLElement, message: HTMLElement, words: string[]) {
  const parts = message.querySelectorAll("[data-user-message],[data-turn-progress],[data-turn-answer],[data-system-notice],[data-stopped]");
  for (const part of parts) {
    const found = findWords(part, words);
    if (!found) continue;
    // First the block, which also scrolls inside long code, then the line: one block can be taller than the screen.
    found.startContainer.parentElement!.scrollIntoView({ block: "center" });
    const line = found.getBoundingClientRect();
    const view = scroller.getBoundingClientRect();
    scroller.scrollTop += (line.top + line.bottom - view.top - view.bottom) / 2;
    return;
  }
  message.scrollIntoView({ block: message.offsetHeight > scroller.clientHeight ? "start" : "center" });
}
