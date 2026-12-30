/** 打 @ 或 # 从列表里选中的一个。name 是字里写着的那几个字，连同前面的符号。 */
export interface Mention {
  kind: "thread" | "project" | "device";
  id: string;
  name: string;
}

/** 光标前面正在打的那一个：从 from 开始，sign 是哪个符号，words 是符号后面的字。 */
export interface Seeking {
  from: number;
  sign: "@" | "#";
  words: string;
}

const LONGEST = 30;

/** 中文输入法打出来的可能是全角的。 */
const signOf = (c: string) => (c === "@" || c === "＠" ? "@" : c === "#" || c === "＃" ? "#" : undefined);

/**
 * 光标前面是不是正在点名。前面紧挨着英文、数字或路径的不算：邮箱、C#、网址里的 #。
 * 标题的井号后面是空格，#123 是编号，也不算。
 */
export function seeking(text: string, caret: number, taken: Mention[] = []): Seeking | undefined {
  for (let from = caret - 1; from >= 0 && caret - from <= LONGEST + 1; from--) {
    const c = text[from]!, sign = signOf(c);
    if (/\s/.test(c)) return;
    if (!sign) continue;
    if (/[\w.+\-/#＃@＠&=:$%]/.test(text[from - 1] ?? "")) return;
    const words = text.slice(from + 1, caret);
    if (sign === "#" && /^\d/.test(words)) return;
    if (taken.some((m) => text.startsWith(m.name, from) && caret - from <= m.name.length)) return;
    return { from, sign, words };
  }
}

/** 名字还在字里的那些。长的先认：「@Devbox GPU」里的不是「@Devbox」。 */
export function named(text: string, all: Mention[] = []): Mention[] {
  let rest = text;
  const there = new Set<Mention>();
  for (const m of [...all].sort((a, b) => b.name.length - a.name.length)) {
    if (!rest.includes(m.name) || [...there].some((o) => o.name === m.name)) continue;
    rest = rest.split(m.name).join("\n");
    there.add(m);
  }
  return all.filter((m) => there.has(m));
}

export const toSend = (text: string, all?: Mention[]) => {
  const there = named(text, all);
  return there.length ? there : undefined;
};

/** 字里怎么写它。名字太长就截短，和别的重名就加个数，免得两个认成一个。 */
export function nameIn(sign: string, label: string, id: string, all: Mention[]): string {
  const flat = [...label.replace(/\s+/g, " ").trim()], short = sign + (flat.length > 24 ? flat.slice(0, 23).join("") + "…" : flat.join(""));
  for (let n = 1; ; n++) {
    const name = n === 1 ? short : `${short}(${n})`;
    if (!all.some((m) => m.name === name && m.id !== id)) return name;
  }
}

/** 光标紧跟在哪个名字后面。退格时整个去掉，不留半个。 */
export const endingAt = (text: string, caret: number, all: Mention[]) =>
  [...all].sort((a, b) => b.name.length - a.name.length).find((m) => text.slice(0, caret).endsWith(m.name));

/** 把它的名字从字里去掉，后面补的那个空格一起。 */
export const without = (text: string, { name }: Mention, all: Mention[]) => {
  // 名字里含着它的长名字先放一边，不能被拦腰截断。
  const longer = all.filter((m) => m.name !== name && m.name.includes(name)).map((m) => m.name);
  let out = "", at = 0;
  while (at < text.length) {
    const kept = longer.find((l) => text.startsWith(l, at));
    if (kept) { out += kept; at += kept.length; }
    else if (text.startsWith(name, at)) at += name.length + (text[at + name.length] === " " ? 1 : 0);
    else out += text[at++];
  }
  return out;
};
