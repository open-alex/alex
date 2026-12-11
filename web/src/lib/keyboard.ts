import type { KeyboardEvent as ReactKeyboardEvent } from "react";

/**
 * Returns true when a keydown event is part of an active IME composition.
 * Checks both `isComposing` (Chrome/Firefox/Edge) and `keyCode === 229`
 * (Safari/WebKit fires `compositionend` before `keydown` for the confirming Enter).
 */
export function isImeComposing(e: ReactKeyboardEvent | KeyboardEvent): boolean {
  const native = "nativeEvent" in e ? e.nativeEvent : e;
  return native.isComposing || native.keyCode === 229 || e.key === "Process";
}
