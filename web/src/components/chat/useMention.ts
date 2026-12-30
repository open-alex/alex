import { useQuery } from "@tanstack/react-query";
import { useEffect, useRef, useState, type ChangeEvent, type KeyboardEvent, type RefObject } from "react";
import { api, type NodeInfo, type Project, type ThreadInfo } from "@/api/client";
import type { Choice } from "@/lib/choice";
import { endingAt, nameIn, named, seeking, without, type Mention, type Seeking } from "@/lib/mention";

export type Found = { kind: "thread"; id: string; label: string; of: ThreadInfo } | { kind: "project"; id: string; label: string; of: Project } | { kind: "device"; id: string; label: string; of: NodeInfo };

const inIt = (label: string, words: string) => label.toLowerCase().includes(words.toLowerCase());

/** 输入框里打 @ 找会话、项目和设备，打 # 只找会话。选中的写进字里，编号另外记着。 */
export function useMention({ editor, text, setText, choice, choose, nodes, here }: {
  editor: RefObject<HTMLTextAreaElement | null>;
  text: string;
  setText: (text: string) => void;
  choice: Choice;
  choose: (next: Choice) => void;
  nodes: NodeInfo[];
  /** 正开着的这条，不用点它自己。 */
  here?: string;
}) {
  const all = choice.mentions ?? [];
  const there = named(text, all);
  const [at, setAt] = useState<Seeking>();
  const [on, setOn] = useState(0);
  /** 按 Esc 关掉的那一个，接着打也不再弹。 */
  const shut = useRef<number>(undefined);
  const words = at?.words ?? "";
  const [asked, setAsked] = useState("");
  useEffect(() => {
    const id = window.setTimeout(() => setAsked(words), 120);
    return () => window.clearTimeout(id);
  }, [words]);

  const open = !!at;
  const recent = useQuery({ queryKey: ["threads"], queryFn: api.threads, enabled: open }).data ?? [];
  const search = useQuery({
    queryKey: ["mention", asked],
    queryFn: ({ signal }) => api.threadPage({ q: asked }, 8, "", signal).then((page) => page.threads ?? []),
    enabled: open && !!asked,
  });
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects, enabled: open && at.sign === "@", retry: false }).data ?? [];

  const both = at?.sign === "@";
  const local = recent.filter((th) => inIt(th.Title, words));
  const threads = [...local, ...(words && words === asked ? search.data ?? [] : []).filter((th) => !local.some((l) => l.ID === th.ID))]
    .filter((th) => th.ID !== here && !th.group && th.Title);
  const found: Found[] = !at ? [] : [
    ...threads.slice(0, both ? 5 : 10).map((of) => ({ kind: "thread" as const, id: of.ID, label: of.Title, of })),
    ...(both ? projects.filter((p) => inIt(p.name, words)).slice(0, 5).map((of) => ({ kind: "project" as const, id: of.id, label: of.name, of })) : []),
    ...(both ? nodes.filter((n) => inIt(n.Name, words)).slice(0, 6).map((of) => ({ kind: "device" as const, id: of.ID, label: of.Name, of })) : []),
  ];
  const looking = !!words && (words !== asked || search.isFetching);
  const now = Math.min(on, Math.max(0, found.length - 1));

  const look = () => {
    const el = editor.current;
    const next = el && el.selectionStart === el.selectionEnd ? seeking(el.value, el.selectionStart, all) : undefined;
    if (next?.from !== shut.current) shut.current = undefined;
    const to = next && shut.current === undefined ? next : undefined;
    if (to?.words !== at?.words || to?.from !== at?.from) setOn(0);
    setAt(to);
  };
  const close = () => setAt(undefined);

  /** 像他自己打的一样写进去，撤销也照常。 */
  const type = (from: number, to: number, words: string) => {
    const el = editor.current;
    if (!el) return;
    el.focus({ preventScroll: true });
    el.setSelectionRange(from, to);
    if (document.execCommand(words ? "insertText" : "delete", false, words)) return;
    el.setRangeText(words, from, to, "end");
    setText(el.value);
  };

  const pick = (it: Found) => {
    const el = editor.current;
    if (!at || !el) return;
    const name = nameIn(at.sign, it.label, it.id, there);
    choose({ mentions: [...there.filter((m) => m.name !== name), { kind: it.kind, id: it.id, name }] });
    const { from } = at, to = Math.max(from, el.selectionStart);
    close();
    type(from, to, name + " ");
  };

  return {
    at, found, now, looking, there, pick, close, setOn,
    remove: (m: Mention) => {
      setText(without(text, m, there));
      choose({ mentions: there.filter((o) => o !== m) });
    },
    /** 从按钮点进来，替他打上那个符号。 */
    begin: () => {
      const el = editor.current;
      if (!el) return;
      const { value } = el;
      // 刷新以后还没点过输入框，光标停在最前面，要接在写着的后面。
      const [from, to] = el.selectionEnd ? [el.selectionStart, el.selectionEnd] : [value.length, value.length];
      type(from, to, (/[\w.+\-/#＃@＠&=:$%]$/.test(value.slice(0, from)) ? " " : "") + "@");
      look();
    },
    onChange: (e: ChangeEvent<HTMLTextAreaElement>) => {
      const how = e.nativeEvent as InputEvent;
      // 都删光了，下一句是新的。
      if (!e.target.value && all.length) choose({ mentions: undefined });
      if (how.isComposing) return; // 拼音还没选成字，等选好
      if (!how.inputType || /^(insertText|insertCompositionText|insertFromComposition|deleteContent)/.test(how.inputType)) look();
      else close(); // 贴进来的不算
    },
    onCompositionEnd: () => look(),
    /** 光标挪开了就关上，挪回来不自己弹。 */
    onSelect: () => { if (at) look(); },
    /** 用掉了这个键就回 true。 */
    onKeyDown: (e: KeyboardEvent<HTMLTextAreaElement>) => {
      if (e.nativeEvent.isComposing || e.keyCode === 229) return false;
      const plain = !e.metaKey && !e.ctrlKey && !e.altKey;
      if (at && plain && !e.shiftKey) {
        if (e.key === "Escape") {
          shut.current = at.from;
          close();
        } else if (found.length && (e.key === "ArrowDown" || e.key === "ArrowUp")) setOn((now + (e.key === "ArrowDown" ? 1 : found.length - 1)) % found.length);
        else if (found.length && (e.key === "Enter" || e.key === "Tab")) pick(found[now]!);
        else if (!(looking && e.key === "Enter")) return false; // 还在找，这一下多半是要选，不是要发
        e.preventDefault();
        e.stopPropagation();
        return true;
      }
      const el = e.currentTarget, { selectionStart: caret } = el;
      if (e.key === "Backspace" && plain && caret === el.selectionEnd) {
        const m = endingAt(el.value, caret, there);
        if (m) {
          e.preventDefault();
          type(caret - m.name.length, caret, "");
          close();
          return true;
        }
      }
      return false;
    },
  };
}
