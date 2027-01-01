import { history, historyKeymap, insertNewline, standardKeymap } from "@codemirror/commands";
import { Compartment, EditorState } from "@codemirror/state";
import { EditorView, keymap } from "@codemirror/view";
import { useLayoutEffect, useRef, type HTMLAttributes, type RefObject } from "react";
import { markdownLook } from "./markdownLook";
import "./markdown-box.css";

/** 写字的那一块，用起来和 textarea 一样：value 一直是原样的 Markdown，位置也按它数。 */
export interface Editor extends HTMLElement {
  readonly value: string;
  readonly selectionStart: number;
  readonly selectionEnd: number;
  setSelectionRange: (from: number, to: number) => void;
  /** 像他自己打的一样换掉一段，能撤销。 */
  type: (from: number, to: number, words: string) => void;
}

export interface Edit {
  value: string;
  /** 一个字一个字打的、删的。粘贴和撤销不算。 */
  typed: boolean;
  /** 输入法还没选成字。 */
  composing: boolean;
}

interface Props extends Omit<HTMLAttributes<HTMLDivElement>, "onChange" | "placeholder"> {
  editor: RefObject<Editor | null>;
  /** 哪个输入框的。换了就从头记，撤销不会退到别的对话里写的字。 */
  box: string;
  value: string;
  onEdit: (edit: Edit) => void;
  /** 光标挪了，字没变。 */
  onMove: () => void;
  hint: string;
  disabled?: boolean;
  /** 写在能打字的那一块上的属性。 */
  field: Record<string, string>;
}

/** 键盘。Safari 选完字才发出的那个回车，只剩键码 229 能认出来，不是要换行。 */
function keys() {
  let picking = false;
  const newline = (view: EditorView) => !picking && insertNewline(view);
  return [
    EditorView.domEventHandlers({ keydown: (e) => { picking = e.keyCode === 229; } }),
    // Mac 上 Ctrl 加字母的那几个，浏览器自己就有，其中 Ctrl+K 归页面用。
    keymap.of([
      ...["Enter", "Shift-Enter", "Alt-Enter"].map((key) => ({ key, run: newline })),
      ...historyKeymap.filter((k) => k.key !== "Mod-u"),
      ...standardKeymap.filter((k) => k.key !== "Enter" && !/^Ctrl-[a-z]$/.test(k.mac ?? "")),
    ]),
  ];
}

/** 边写边看到排版的输入框：标题、列表、代码、引用当场画出来，存的和发的还是原来的字。 */
export function MarkdownBox({ editor, box, value, onEdit, onMove, hint, disabled = false, field, ...rest }: Props) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView>(undefined);
  const live = useRef({ onEdit, onMove, field });
  live.current = { onEdit, onMove, field };
  const lock = useRef(new Compartment()).current;
  const state = (doc: string) => EditorState.create({
    doc,
    selection: { anchor: doc.replace(/\r\n?/g, "\n").length },
    extensions: [
      history(), keys(), EditorView.lineWrapping, markdownLook,
      lock.of(EditorView.editable.of(!disabled)),
      EditorView.editorAttributes.of({ class: "composer-editor" }),
      EditorView.contentAttributes.of(() => live.current.field),
      EditorView.domEventHandlers({
        // 文件由整页去接，不把里面的字倒进来。
        drop: (e) => !!e.dataTransfer?.files.length,
        // 没聚焦时清空过，光标会落在行的外面。等打出第一个拼音字母再挪回去，选字就断了。
        focus: (_, view) => { if (getSelection()?.focusNode === view.contentDOM) view.focus(); },
      }),
      EditorView.updateListener.of((u) => {
        if (u.docChanged) live.current.onEdit({
          value: u.state.doc.toString(),
          typed: u.transactions.some((tr) => tr.isUserEvent("input.type") || tr.isUserEvent("delete")),
          composing: u.view.composing,
        });
        else if (u.selectionSet) live.current.onMove();
      }),
    ],
  });

  const shown = useRef({ box, value });
  useLayoutEffect(() => {
    const made = new EditorView({ state: state(value), parent: host.current! });
    const main = () => made.state.selection.main;
    view.current = made;
    shown.current = { box, value };
    editor.current = Object.defineProperties(made.contentDOM, {
      value: { get: () => made.state.doc.toString() },
      selectionStart: { get: () => main().from },
      selectionEnd: { get: () => main().to },
      setSelectionRange: { value: (anchor: number, head: number) => made.dispatch({ selection: { anchor, head } }) },
      type: { value: (from: number, to: number, insert: string) => {
        made.focus();
        made.dispatch({ changes: { from, to, insert }, selection: { anchor: from + insert.length }, userEvent: insert ? "input.type" : "delete", scrollIntoView: true });
      } },
    }) as unknown as Editor;
    return () => {
      editor.current = null;
      made.destroy();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  // 从别处写进来的字：发完清空、换了对话、按了「改了重发」。光标放到最后。
  useLayoutEffect(() => {
    const now = view.current!, was = shown.current;
    shown.current = { box, value };
    if (was.box === box && (was.value === value || now.state.doc.eq(now.state.toText(value)))) return;
    now.setState(state(value));
  });
  useLayoutEffect(() => view.current!.dispatch({ effects: lock.reconfigure(EditorView.editable.of(!disabled)) }), [disabled, lock]);
  const written = JSON.stringify(field);
  useLayoutEffect(() => view.current!.dispatch({}), [written]);

  // 提示不能放进编辑器里：输入法打出第一个字母时要把它拿走，浏览器会就此断掉选字，那个字母就留下了。
  return (
    <div ref={host} className="composer-box" {...rest}>
      {!value && <span className="composer-hint" aria-hidden="true">{hint}</span>}
    </div>
  );
}
