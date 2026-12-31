import type { PointerEvent as Press } from "react";

/** 离上下边多近，清单自己往那边滚 */
const NEAR = 36;
/** 挪了这么远才算拖，不然是点 */
const SLOP = 6;

/**
 * 按住左栏里的一行拖走：名字跟着光标，靠近上下边清单自己滚。松手是 onEnd(true)，Esc、切走窗口是 onEnd(false)，没挪动就什么都不叫。
 * 手指按着是滚动，按钮上按住是点，这两种都不拖。返回的那个用来中途收走，没拖就没有。
 */
export function carry(e: Press, row: HTMLElement, name: string, { onStart, onStep, onEnd }: { onStart: () => void; onStep: (x: number, y: number) => void; onEnd: (keep: boolean) => void }) {
  if (e.button || e.ctrlKey || e.pointerType === "touch" || (e.target as Element).closest("button")) return;
  const look = row.closest<HTMLElement>(".look")!, pane = row.closest<HTMLElement>(".hm-tree-list")!, start = { x: e.clientX, y: e.clientY };
  const source = row.getBoundingClientRect();
  let x = start.x, y = start.y, frame = 0, ghost: HTMLElement | undefined;

  const step = () => {
    const seen = pane.getBoundingClientRect(), inside = x >= seen.left && x <= seen.right;
    // 从靠边的一行起拖，刚拿起来时不要把另一头的落点滚出屏幕。
    // 指针还在起始行内时，只在贴近边缘的一小段滚动。
    const near = y >= source.top && y <= source.bottom ? NEAR / 2 : NEAR;
    if (inside && y < seen.top + near) pane.scrollTop -= 8;
    else if (inside && y > seen.bottom - near) pane.scrollTop += 8;
    ghost!.style.transform = `translate(${x + 12}px, ${y + 8}px)`;
    onStep(x, y);
    frame = requestAnimationFrame(step);
  };
  const move = (e: PointerEvent) => {
    ({ clientX: x, clientY: y } = e);
    if (ghost || Math.hypot(x - start.x, y - start.y) < SLOP) return;
    ghost = document.createElement("div");
    ghost.className = "hm-lifted";
    ghost.textContent = name;
    ghost.setAttribute("aria-hidden", "true");
    look.append(ghost);
    look.dataset.sorting = "";
    window.getSelection()?.removeAllRanges();
    onStart();
    step();
  };
  const quit = () => {
    window.removeEventListener("pointermove", move);
    window.removeEventListener("pointerup", up);
    window.removeEventListener("pointercancel", no);
    window.removeEventListener("blur", no);
    window.removeEventListener("keydown", esc, true);
    cancelAnimationFrame(frame);
    ghost?.remove();
    delete look.dataset.sorting;
  };
  const end = (keep: boolean) => {
    quit();
    if (!ghost) return;
    onEnd(keep);
    // 松手会跟着一下点击，那不是要点开这一行。
    const eat = (e: Event) => {
      e.stopPropagation();
      e.preventDefault();
    };
    window.addEventListener("click", eat, { capture: true, once: true });
    window.setTimeout(() => window.removeEventListener("click", eat, true));
  };
  const up = (e: PointerEvent) => {
    // 最后一次移动和松手可能在同一帧，按松手的位置落下。
    if (ghost) onStep(e.clientX, e.clientY);
    end(true);
  };
  const no = () => end(false);
  const esc = (e: KeyboardEvent) => {
    if (e.key !== "Escape" || !ghost) return;
    e.preventDefault();
    e.stopPropagation();
    end(false);
  };
  window.addEventListener("pointermove", move);
  window.addEventListener("pointerup", up);
  window.addEventListener("pointercancel", no);
  window.addEventListener("blur", no);
  window.addEventListener("keydown", esc, true);
  return quit;
}
