import type { KeyboardEvent } from "react";

/** 苹果键盘上的编辑键，网页那头不认组合键，要说成做什么。 */
const EDITS: Record<string, string> = { a: "selectAll", z: "undo", Z: "redo", ArrowLeft: "moveToBeginningOfLine", ArrowRight: "moveToEndOfLine", ArrowUp: "moveToBeginningOfDocument", ArrowDown: "moveToEndOfDocument", Backspace: "deleteToBeginningOfLine" };
const SELECTS: Record<string, string> = { ArrowLeft: "moveToBeginningOfLineAndModifySelection", ArrowRight: "moveToEndOfLineAndModifySelection", ArrowUp: "moveToBeginningOfDocumentAndModifySelection", ArrowDown: "moveToEndOfDocumentAndModifySelection" };

export const mods = (e: { altKey: boolean; ctrlKey: boolean; metaKey: boolean; shiftKey: boolean }) => (e.altKey ? 1 : 0) | (e.ctrlKey ? 2 : 0) | (e.metaKey ? 4 : 0) | (e.shiftKey ? 8 : 0);

/** 按下或松开的一个键，照浏览器要的样子写。 */
export function keyOf(e: KeyboardEvent, type: "keyDown" | "keyUp") {
  const held = e.metaKey || e.ctrlKey, one = e.key.length === 1;
  const text = type === "keyUp" || held ? "" : one ? e.key : e.key === "Enter" ? "\r" : "";
  const edit = type === "keyDown" && held ? (e.shiftKey && SELECTS[e.key]) || EDITS[e.key] : undefined;
  return { do: "key", type: type === "keyUp" ? "keyUp" : text ? "keyDown" : "rawKeyDown", key: e.key, code: e.code, vk: e.keyCode, mods: mods(e), repeat: e.repeat, text, edit: edit ? [edit] : undefined };
}
