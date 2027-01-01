import type { SyntaxNodeRef } from "@lezer/common";
import { Autolink, parser, Strikethrough, Table, type DelimiterType, type MarkdownConfig } from "@lezer/markdown";
import { Decoration, ViewPlugin, WidgetType, type DecorationSet, type EditorView, type ViewUpdate } from "@codemirror/view";
import type { Range } from "@codemirror/state";

/** 比这还长就照原样放着：每改一个字都要整篇认一遍。 */
const MOST = 20_000;

const strong: DelimiterType = { resolve: "StrongEmphasis", mark: "EmphasisMark" };
const emphasis: DelimiterType = { resolve: "Emphasis", mark: "EmphasisMark" };
const blank = /^\s?$/, word = /[A-Za-z0-9]/, sign = /[\p{P}\p{S}]/u, cjk = /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}\u3000-\u303f\uff00-\uffef]/u;

/** 星号挨着中文也算数：「**重点：**后面」照标准认不出来，回答里是认的（remark-cjk-friendly），这里一样。 */
const stars: MarkdownConfig = {
  parseInline: [{
    name: "Stars",
    before: "Emphasis",
    parse(cx, next, start) {
      if (next !== 42) return -1;
      let end = start;
      while (cx.char(end) === 42) end++;
      if (end - start > 2) return -1;
      const was = cx.slice(Math.max(cx.offset, start - 1), start), then = cx.slice(end, Math.min(cx.end, end + 1));
      if (word.test(was) && word.test(then)) return end; // 2*3*4 是在算数
      const opens = !blank.test(then) && (!sign.test(then) || blank.test(was) || sign.test(was) || cjk.test(was));
      const closes = !blank.test(was) && (!sign.test(was) || blank.test(then) || sign.test(then) || cjk.test(then));
      return cx.addDelimiter(end - start === 2 ? strong : emphasis, start, end, opens, closes);
    },
  }],
};

// 写着写着容易碰上、又多半不是那个意思的不认：缩进的几行、字下面的一排横线、尖括号。
const markdown = parser.configure([Table, Strikethrough, Autolink, stars, { remove: ["IndentedCode", "SetextHeading", "HTMLBlock", "HTMLTag", "LinkReference"] }]);

class Dot extends WidgetType {
  eq() { return true; }
  toDOM() {
    const dot = document.createElement("span");
    dot.className = "md-dot";
    dot.textContent = "•";
    return dot;
  }
}
const dot = Decoration.replace({ widget: new Dot() });
const gone = Decoration.replace({});
const cls = (name: string) => Decoration.mark({ class: name });
const mark = cls("md-mark");
const spans: Record<string, Decoration> = { StrongEmphasis: cls("md-strong"), Emphasis: cls("md-em"), Strikethrough: cls("md-del"), InlineCode: cls("md-code") };
const MARKS = new Set(["EmphasisMark", "StrikethroughMark", "CodeMark", "LinkMark", "TableDelimiter"]);

/** 哪一段画成什么样。记号平时收着，光标碰到那一处才露出来，可以照常改。字本身一个不动。 */
function looksOf(view: EditorView): DecorationSet {
  const { doc, selection } = view.state;
  if (doc.length > MOST) return Decoration.none;
  const out: Range<Decoration>[] = [];
  const near = (from: number, to: number) => view.hasFocus && selection.ranges.some((r) => r.from <= to && r.to >= from);
  const nearLine = (at: number) => { const line = doc.lineAt(at); return near(line.from, line.to); };
  const put = (look: Decoration, from: number, to = from) => void out.push(look.range(from, to));
  const hide = (from: number, to: number) => { if (to > from && to <= doc.lineAt(from).to) put(gone, from, to); };
  const line = (at: number, name: string, style?: string) => put(Decoration.line({ class: name, attributes: style ? { style } : undefined }), doc.lineAt(at).from);
  const lines = (from: number, to: number, each: (at: number, first: boolean, last: boolean) => void) => {
    const end = doc.lineAt(to).number;
    for (let first = doc.lineAt(from).number, n = first; n <= end; n++) each(doc.line(n).from, n === first, n === end);
  };
  /** 记号连同它后面的一个空格。 */
  const past = (to: number) => (doc.sliceString(to, to + 1) === " " ? to + 1 : to);

  const enter = (n: SyntaxNodeRef): boolean | void => {
    const { name, from, to } = n;
    const level = /^ATXHeading(\d)$/.exec(name)?.[1];
    if (level) {
      line(from, `md-h md-h${level}`);
      return;
    }
    if (spans[name]) {
      put(spans[name], from, to);
      return;
    }
    switch (name) {
      case "HeaderMark": {
        const { parent } = n.node;
        if (from === parent?.from && !nearLine(from) && past(to) < parent.to) hide(from, past(to));
        else put(mark, from, to);
        return;
      }
      case "FencedCode": {
        const marks = n.node.getChildren("CodeMark"), closed = marks.length > 1;
        lines(from, to, (at, first, last) => line(at, "md-block" + (first ? " md-fence md-first" : "") + (last ? " md-last" : "") + (last && closed ? " md-fence" : "")));
        for (const m of marks) if (near(from, to)) put(mark, m.from, m.to); else hide(m.from, m.to);
        const info = n.node.getChild("CodeInfo");
        if (info) put(mark, info.from, info.to);
        return false;
      }
      case "Blockquote":
        lines(from, to, (at) => line(at, "md-quote"));
        return;
      case "QuoteMark":
        if (nearLine(from)) put(mark, from, to); else hide(from, past(to));
        return;
      case "ListMark": {
        const start = doc.lineAt(from).from, lead = from - start, dotted = n.node.parent?.parent?.name === "BulletList" && past(to) > to;
        // 引用里的列表，前面不是空格，不再缩进。
        if (!doc.sliceString(start, from).trim()) {
          if (lead) put(cls("md-lead"), start, from);
          line(from, "md-item", `--md-in:${(lead * 0.63 + (dotted ? 1.2 : (to - from + 1) * 0.5)).toFixed(2)}em`);
        }
        if (!dotted) put(cls("md-num"), from, to);
        // 光标紧挨着就不换成圆点：接着用输入法打字，会动到它旁边，选字就断了。
        else if (near(from, past(to))) put(mark, from, to);
        else put(dot, from, past(to));
        return;
      }
      case "HorizontalRule":
        if (nearLine(from)) put(mark, from, to);
        else { line(from, "md-hr"); hide(from, to); }
        return;
      case "Link":
      case "Image": {
        const url = n.node.getChild("URL");
        if (!url) return false; // 只是一对方括号
        const open = near(from, to);
        put(Decoration.mark({ class: "md-link", attributes: { title: doc.sliceString(url.from, url.to) } }), from, to);
        for (let c = n.node.firstChild; c; c = c.nextSibling)
          if (["LinkMark", "URL", "LinkTitle"].includes(c.name)) { if (open) put(mark, c.from, c.to); else hide(c.from, c.to); }
        return;
      }
      case "URL": {
        if (["Link", "Image"].includes(n.node.parent?.name ?? "")) return;
        // 网址后面紧跟着中文标点，后面的就是话了。
        const end = doc.sliceString(from, to).search(/[，。；：、！？（）《》「」【】]/);
        put(cls("md-link"), from, end > 0 ? from + end : to);
        return;
      }
      case "Table":
        lines(from, to, (at) => line(at, "md-table"));
        return;
    }
    if (MARKS.has(name)) {
      const { parent } = n.node;
      if (["Link", "Image"].includes(parent?.name ?? "")) return;
      if (name === "TableDelimiter" || (parent && near(parent.from, parent.to))) put(mark, from, to);
      else hide(from, to);
    }
  };
  markdown.parse(doc.toString()).iterate({ enter });
  return Decoration.set(out, true);
}

/** 正在选字时不重画：动了它正写着的那一截，输入法会断掉。选完再补上。 */
export const markdownLook = ViewPlugin.fromClass(class {
  looks: DecorationSet;
  late = false;
  over = false;
  constructor(view: EditorView) { this.looks = looksOf(view); }
  update(u: ViewUpdate) {
    if (u.view.compositionStarted) {
      this.looks = this.looks.map(u.changes);
      this.late = true;
    } else if (u.docChanged || u.selectionSet || u.focusChanged || this.late) {
      this.looks = looksOf(u.view);
      this.late = false;
    }
  }
  destroy() { this.over = true; }
}, {
  decorations: (it) => it.looks,
  eventHandlers: {
    compositionend(_, view) { window.setTimeout(() => { if (!this.over) view.dispatch({}); }); },
  },
});
