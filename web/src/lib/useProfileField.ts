import { useLayoutEffect, useRef } from "react";

/** Reflow on edits and width changes, including a hidden field becoming visible.
 * Writing the height while its parent is being measured creates an observer loop. */
export function useProfileField(value: string, border = 0, hidden = false) {
  const field = useRef<HTMLTextAreaElement>(null);
  useLayoutEffect(() => {
    const input = field.current;
    if (!input || hidden) return;
    let width = input.clientWidth, frame = 0;
    const fit = () => {
      if (!input.clientWidth) return;
      input.style.height = "auto";
      input.style.height = input.scrollHeight + border + "px";
    };
    fit();
    const observer = new ResizeObserver(() => {
      if (width === input.clientWidth) return;
      width = input.clientWidth;
      cancelAnimationFrame(frame);
      if (width) frame = requestAnimationFrame(fit);
    });
    observer.observe(input);
    return () => {
      observer.disconnect();
      cancelAnimationFrame(frame);
    };
  }, [value, border, hidden]);
  return field;
}
