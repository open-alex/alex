import { t } from "@lingui/core/macro";
import type { Say } from "./link";

const MAC = /mac|iphone|ipad/i.test(navigator.platform);
/** 不是苹果键盘的时候，Ctrl 当 ⌘ 用，Win 当 ⌃ 用。 */
const SWAPS: Record<string, string> = { ControlLeft: "MetaLeft", ControlRight: "MetaRight", MetaLeft: "ControlLeft", MetaRight: "ControlRight" };
const OURS = (code: string) => (MAC ? code : SWAPS[code] ?? code);
const HOLDS = /^(Meta|Control|Alt|Shift)(Left|Right)$/;

const tap = (say: Say, code: string) => {
  say({ do: "key", code, down: true });
  say({ do: "key", code, down: false });
};
/** 手机键盘只说写了什么字，要知道是哪个键。 */
const codeOf = (c: string) => (/^[a-z]$/i.test(c) ? "Key" + c.toUpperCase() : /^\d$/.test(c) ? "Digit" + c : ({ " ": "Space", ",": "Comma", ".": "Period", "/": "Slash", "-": "Minus", "=": "Equal", "[": "BracketLeft", "]": "BracketRight", "`": "Backquote" } as Record<string, string>)[c]);

/**
 * 键盘：按哪个键就送哪个键，用这边的输入法写的字整句送过去。
 * sticky 是手机上先点好的 ⌘ ⌥ ⌃ ⇧，跟着下一个键一起送。
 */
export function typing(box: HTMLTextAreaElement, { say, may, sticky, theirs }: {
  say: Say;
  may: () => boolean;
  /** 用掉现在按着的那几个 */
  sticky: () => string[];
  /** 那边刚复制过来的，不用再送回去 */
  theirs: () => string;
}) {
  const held = new Set<string>();
  const lift = () => {
    if (held.size) say({ do: "lift" });
    held.clear();
  };
  const down = (e: KeyboardEvent) => {
    if (!may() || e.isComposing || e.keyCode === 229 || e.key === "Dead" || !e.code) return;
    const code = OURS(e.code), command = held.has("MetaLeft") || held.has("MetaRight");
    // 粘贴先让这一页把文字交出来，见 paste。
    if (code === "KeyV" && command && !e.altKey && (e.metaKey || e.ctrlKey)) return;
    e.preventDefault();
    e.stopPropagation();
    if (code === "CapsLock") return;
    if (/^[a-z]$/i.test(e.key) && e.getModifierState("CapsLock") && !command && !e.ctrlKey && !e.altKey) return say({ do: "text", text: e.key });
    if (HOLDS.test(code)) {
      held.add(code);
      return say({ do: "key", code, down: true });
    }
    const also = sticky();
    if (also.length) return say({ do: "chord", codes: [...also, code] });
    // 苹果上按着 ⌘ 的时候，别的键松开是不告诉网页的。
    if (e.metaKey) return tap(say, code);
    held.add(code);
    say({ do: "key", code, down: true });
  };
  const up = (e: KeyboardEvent) => {
    const code = OURS(e.code);
    if (!held.delete(code)) return;
    e.preventDefault();
    e.stopPropagation();
    say({ do: "key", code, down: false });
  };
  const paste = (e: ClipboardEvent) => {
    e.preventDefault();
    if (!may()) return;
    const text = e.clipboardData?.getData("text/plain") ?? "";
    if (text && text !== theirs()) say({ do: "clip", text });
    if (held.has("MetaLeft") || held.has("MetaRight")) tap(say, "KeyV");
    else say({ do: "chord", codes: ["MetaLeft", "KeyV"] });
  };
  /** 留一个空格在里面，光标在它后面，手机上的删除键才有东西可删。 */
  const empty = () => {
    box.value = " ";
    box.setSelectionRange(1, 1);
  };
  const write = (kind: string) => {
    const text = box.value.startsWith(" ") ? box.value.slice(1) : box.value.replace(/ $/, "");
    if (may()) {
      if (kind.startsWith("deleteContent")) tap(say, "Backspace");
      else if (kind === "insertLineBreak" || kind === "insertParagraph") tap(say, "Enter");
      else if (text) {
        const code = text.length === 1 ? codeOf(text) : undefined, also = code ? sticky() : [];
        say(also.length ? { do: "chord", codes: [...also, code] } : { do: "text", text });
      }
    }
    empty();
  };
  const input = (e: Event) => { if (!(e as InputEvent).isComposing) write((e as InputEvent).inputType); };
  const composed = () => write("insertText");
  empty();
  box.addEventListener("focus", empty);
  box.addEventListener("keydown", down);
  box.addEventListener("keyup", up);
  box.addEventListener("paste", paste);
  box.addEventListener("input", input);
  box.addEventListener("compositionend", composed);
  box.addEventListener("blur", lift);
  window.addEventListener("blur", lift);
  return () => {
    lift();
    box.removeEventListener("focus", empty);
    box.removeEventListener("keydown", down);
    box.removeEventListener("keyup", up);
    box.removeEventListener("paste", paste);
    box.removeEventListener("input", input);
    box.removeEventListener("compositionend", composed);
    box.removeEventListener("blur", lift);
    window.removeEventListener("blur", lift);
  };
}

/** 浏览器或者这边的系统自己要用、送不过去的组合键，从菜单里按。 */
export const chords = (): { name: string; keys: string; codes: string[] }[] => [
  { name: t`切换应用`, keys: "⌘ Tab", codes: ["MetaLeft", "Tab"] },
  { name: t`聚焦搜索`, keys: t`⌘ 空格`, codes: ["MetaLeft", "Space"] },
  { name: t`切换输入法`, keys: t`⌃ 空格`, codes: ["ControlLeft", "Space"] },
  { name: t`调度中心`, keys: "⌃ ↑", codes: ["ControlLeft", "ArrowUp"] },
  { name: t`关闭窗口`, keys: "⌘ W", codes: ["MetaLeft", "KeyW"] },
  { name: t`退出应用`, keys: "⌘ Q", codes: ["MetaLeft", "KeyQ"] },
  { name: t`强制退出`, keys: "⌥ ⌘ esc", codes: ["AltLeft", "MetaLeft", "Escape"] },
  { name: t`锁定屏幕`, keys: "⌃ ⌘ Q", codes: ["ControlLeft", "MetaLeft", "KeyQ"] },
];

/** 手机键盘上没有的键。 */
export const STICKY = [["MetaLeft", "⌘"], ["AltLeft", "⌥"], ["ControlLeft", "⌃"], ["ShiftLeft", "⇧"]] as const;
export const EXTRA = [["Escape", "esc"], ["Tab", "tab"], ["ArrowLeft", "←"], ["ArrowUp", "↑"], ["ArrowDown", "↓"], ["ArrowRight", "→"]] as const;
