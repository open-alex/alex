// The look of the new pages, cut out of the prototype that sets it.
//
//   node scripts/look.mjs <path to the prototype's index.html>
//
// The prototype is one page with every style sheet inside, taken from Ramulus (Apache-2.0, see NOTICE). This keeps the
// rules whose classes the prototype uses and holds them inside `.look`. The two layouts order the sheets differently.
// Only share rules that can stay in order in both. Do not edit the output. What the prototype lacks goes in ours.css.
import { responsive } from "./look-media.mjs";
import { createHash } from "node:crypto";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import postcss from "postcss";

const source = readFileSync(process.argv[2], "utf8");
const out = new URL("../src/styles/look/", import.meta.url);
const data = JSON.parse(source.match(/<script type="application\/json" id="hm-data">([\s\S]*?)<\/script>/)[1].replaceAll("<\\/", "</"));
const sheets = new Map([...source.matchAll(/<style data-css="(\d+)">([\s\S]*?)<\/style>/g)].map((m) => [Number(m[1]), m[2]]));
const own = source.match(/<style id="hm-css">([\s\S]*?)<\/style>/)[1];
const script = source.match(/<script>([\s\S]*?)<\/script>/)[1];

/** Every class the prototype can put on something: any word inside a string of its script, and all of its markup. */
function classes(text) {
  const found = new Set();
  const take = (t) => { for (const w of t.match(/[A-Za-z_][\w-]*/g) ?? []) found.add(w); };
  for (const m of text.matchAll(/'((?:[^'\\\n]|\\.)*)'/g)) take(m[1]);
  for (const m of text.matchAll(/\bclass=\\?"/g)) {
    let i = m.index + m[0].length, depth = 0;
    const from = i;
    for (; i < text.length; i++) {
      if (text.startsWith("${", i)) depth++;
      else if (depth && text[i] === "}") depth--;
      else if (!depth && (text[i] === '"' || text.startsWith('\\"', i))) break;
    }
    take(text.slice(from, i));
  }
  return found;
}
const words = classes(script + JSON.stringify(data));
// The panel that drives the prototype, and the phone it can show in a frame, are not part of the look.
const never = /^(hm-t-|px-framed)/;

/** What is outside brackets: classes in :not() and the like do not have to be on the page. */
function outside(selector) {
  let kept = "", depth = 0;
  for (const c of selector) {
    if (c === "(" || c === "[") depth++;
    if (!depth) kept += c;
    if (c === ")" || c === "]") depth--;
  }
  return kept;
}
/** Splits at a character, but not inside brackets. */
function split(text, at) {
  const parts = [""];
  let depth = 0;
  for (const c of text) {
    if (c === "(" || c === "[") depth++;
    if (c === ")" || c === "]") depth--;
    if (!depth && at.test(c)) parts.push("");
    else parts[parts.length - 1] += c;
  }
  return parts;
}

const named = (selector) => (outside(selector).match(/\.(?:\\.|[\w-])+/g) ?? []).map((c) => c.slice(1).replaceAll("\\", ""));
const gone = (selector) => named(selector).some((c) => !words.has(c) || never.test(c));
/** How much a selector weighs, near enough to compare the arms of one list. */
function weight(selector) {
  const inside = [...selector.matchAll(/:(?:is|not|has)\(((?:[^()]|\([^()]*\))*)\)/g)].reduce((n, m) => n + Math.max(...split(m[1], /,/).map(weight)), 0);
  const flat = outside(selector.replace(/\[[^\]]*\]/g, ".a"));
  return inside + (flat.match(/#/g) ?? []).length * 1e4 + (flat.match(/\.|(?<!:):(?!:|is\b|not\b|has\b|where\b)/g) ?? []).length * 100 + (flat.match(/(?:^|[ >+~])[a-z]|::/g) ?? []).length;
}
/** Shortens the lists inside :is(), :where() and :not() to what is on the page. Nothing comes back when none is left. */
function shorten(selector) {
  let text = "";
  for (let i = 0; i < selector.length; ) {
    const m = /^:(is|where|not)\(/.exec(selector.slice(i));
    if (!m) { text += selector[i++]; continue; }
    let end = i + m[0].length;
    for (let depth = 1; depth; end++) depth += selector[end] === "(" ? 1 : selector[end] === ")" ? -1 : 0;
    const arms = split(selector.slice(i + m[0].length, end - 1), /,/).map((a) => a.trim());
    const kept = arms.filter((a) => !gone(a)).map(shorten).filter(Boolean);
    if (!kept.length && m[1] !== "not") return;
    // :is() and :not() weigh as much as their heaviest arm, so an arm that made it heavier has to stay.
    const most = (list) => Math.max(0, ...list.map(weight));
    if (m[1] !== "where" && most(kept) < most(arms)) kept.push(arms.find((a) => weight(a) === most(arms)));
    if (kept.length) text += `:${m[1]}(${kept.join(",")})`;
    i = end;
  }
  return text;
}

// What the root of the page carries. Some of it never changes for one kind of window; the rest is set as the page runs.
const moving = new Set(["data-appearance", "data-look", "data-order", "data-kb-open", "data-kb-state", "data-overlay-open", "data-sorting", "data-vt", "data-theme-transition", "data-text-scale"]);
// These say what kind of window it is wherever they appear.
const kind = ["data-form-factor", "data-runtime", "data-os", "data-pointer", "data-hover", "data-kbd-mode", "data-platform", "data-backdrop"];
const shells = new Set(["mobile", "wide", "compact", "tablet", "regular", "narrow"]);

/** true, false, or undefined when it depends on what is happening. */
function holds(compound, root, atRoot) {
  let all = true;
  const see = (v) => { if (v === false) all = false; else if (v === undefined && all) all = undefined; };
  const rest = compound.replace(/:(not|is|where)\(((?:[^()]|\([^()]*\))*)\)/g, (_, how, inside) => {
    const each = split(inside, /,/).map((s) => (/[ >+~]/.test(outside(s).trim()) ? undefined : holds(s.trim(), root, atRoot)));
    const any = each.includes(true) ? true : each.every((v) => v === false) ? false : undefined;
    see(how === "not" ? (any === undefined ? undefined : !any) : any);
    return "";
  });
  for (const [, name, , value] of rest.matchAll(/\[([\w-]+)(?:([~|^$*]?=)"?([^"\]]*)"?)?\]/g)) {
    if (moving.has(name)) see(undefined);
    else if (atRoot || kind.includes(name)) see(root.has(name) ? value === undefined || root.get(name) === value : atRoot ? false : undefined);
    else if (name === "data-tier" && shells.has(value)) see(root.get(name) === value);
    else see(undefined);
  }
  if (/[.#:]/.test(rest.replace(/\[[^\]]*\]/g, "").replace(/^:root/, ""))) see(undefined);
  return all;
}

/** The selector as it stands inside `.look`, or nothing when it can never apply there. */
function within(selector, root) {
  let s = selector.replace(/\s+/g, " ").trim();
  // Two conversations side by side on a phone are not in Alex. A rule for them ended in `> :not(:focus-within)` behind a
  // `:has()`, so every paragraph that came while an answer was written had the whole page's styles worked out again.
  if (/data-mobile-pair/.test(s)) return;
  if (/view-transition|::highlight\(|ͼ|#hm-tool|#hm-phone|#root|data-(settings|onboarding|computer-immersive)/.test(s)) return;
  if (gone(s)) return;
  s = shorten(s);
  if (!s) return;
  const parts = split(s, /[ >+~]/).filter(Boolean);
  const first = parts[0];
  const top = /^(?::(?:where|is)\()?(:root|html|body)(?![\w-])/.exec(first);
  for (const p of parts) if (holds(p, root, p === first && !!top) === false) return;
  // The page also sets marks on its root, so a selector that opens with a mark alone may mean the root itself.
  if (!top) return /^[[*]/.test(first) ? s.replace(/^(?:\*|\[[^\]]*\])+/, "$&:where(.look, .look *)") : ":where(.look) " + s;
  // `html` and `body` count for one element, `:root` for a class. Keep that, so that who wins stays the same.
  s = first.startsWith(":") && top[0] !== top[1] ? first.replaceAll(top[1], ".look") + s.slice(first.length) : (top[1] === ":root" ? ".look" : ":where(.look)") + s.slice(top[1].length);
  return s.replace(/^(\S+) body(?![\w-])/, "$1");
}

function cut(which) {
  const root = new Map(data.root[which].filter(([k]) => k !== "style"));
  const all = postcss.root();
  for (const i of data.order[which]) all.append(postcss.parse(sheets.get(i) ?? "").nodes);
  all.append(postcss.parse(own).nodes);
  all.walkComments((c) => c.remove());
  all.walkAtRules("font-face", (f) => f.remove());
  all.walkRules((rule) => {
    if (rule.parent.type === "atrule" && /keyframes$/.test(rule.parent.name)) return;
    const kept = rule.selectors.map((s) => within(s, root)).filter(Boolean);
    if (kept.length) rule.selectors = [...new Set(kept)];
    else rule.remove();
  });
  // The page's own variables, which the prototype keeps on its root as inline style.
  const inline = data.root[which].find(([k]) => k === "style")[1].split(/;\s*/).filter((d) => d.startsWith("--")).map((d) => "  " + d + ";").join("\n");
  all.append(postcss.parse(`.look.look {\n${inline}\n}`).nodes);
  // One rem is 16px there and 13.5px here.
  all.walkDecls((d) => { if (/\drem\b/.test(d.value)) d.value = d.value.replace(/([\d.]+)rem\b/g, (_, n) => Number(n) * 16 + "px"); });

  // The bundler folds `translate`, `rotate` and `scale` into the `transform` of the same rule, and the next `transform`
  // then takes them away. In rules of their own at the end they stay what they are.
  const moved = [];
  all.walkRules((rule) => {
    if (!rule.nodes.some((n) => n.prop === "transform") || rule.parent.type !== "root") return;
    const own = rule.nodes.filter((n) => /^(translate|rotate|scale)$/.test(n.prop));
    if (own.length) moved.push(rule.clone({ nodes: own.map((d) => d.remove()) }));
  });
  all.append(moved);

  // Take away variables, animations and empty blocks that nothing uses any more, until there are none.
  for (let left = 1; left; ) {
    left = 0;
    const read = new Set(), moves = new Set();
    all.walkDecls((d) => {
      for (const [, name] of d.value.matchAll(/var\(\s*(--[\w-]+)/g)) if (name !== d.prop) read.add(name);
      if (/^(animation|--)/.test(d.prop)) for (const w of d.value.match(/[\w-]+/g) ?? []) moves.add(w);
    });
    for (const [name] of script.matchAll(/--[\w-]+/g)) read.add(name);
    all.walkDecls(/^--/, (d) => { if (!read.has(d.prop)) { d.remove(); left++; } });
    all.walkAtRules(/keyframes$/, (k) => { if (!moves.has(k.params)) { k.remove(); left++; } });
    all.walkAtRules("property", (p) => { if (!read.has(p.params)) { p.remove(); left++; } });
    all.walk((n) => { if (n.nodes && !n.nodes.length && n.name !== "property") { n.remove(); left++; } });
  }
  // Names of animations belong to the whole page, so ours get a name of their own.
  const names = new Set();
  all.walkAtRules(/keyframes$/, (k) => { names.add(k.params); k.params = "look-" + k.params; });
  all.walkDecls((d) => { if (/^(animation|--)/.test(d.prop)) d.value = d.value.replace(/(?<![\w-])[A-Za-z][\w-]*/g, (w) => (names.has(w) ? "look-" + w : w)); });
  return all;
}

// The app starts from Tailwind's plain page and the prototype from the browser's own. These are the parts that show.
const plain = `:where(.look, .look *)::before,:where(.look, .look *)::after{box-sizing:content-box}
:where(.look) :where(svg,img){vertical-align:baseline}
:where(.look) :where(ul){list-style-type:disc}
:where(.look) :where(ol){list-style-type:decimal}`;
const stamp = createHash("sha256").update(source).digest("hex").slice(0, 12);
mkdirSync(out, { recursive: true });
const props = [];
function layout(which) {
  const css = cut(which);
  css.walkAtRules("property", (p) => { props.push(p.toString()); p.remove(); });
  const rules = css.nodes.map((n) => n.toString().replace(/\s*\n\s*/g, " "));
  return [...plain.split("\n"), ...rules];
}
const body = responsive(layout("d"), layout("m"));
// @property is global. For duplicate registrations the last one wins.
const registrations = [...new Set(props.reverse())].reverse();
writeFileSync(new URL("responsive.css", out), `/* Written by scripts/look.mjs from prototype ${stamp}. Do not edit.
 * Styles from Ramulus (formerly wide.css and phone.css), Copyright Ramulus contributors, Apache License 2.0, modified. See NOTICE and LICENSES/Apache-2.0.txt. */
${registrations.join("\n")}
@layer look {
${body}
}
`);

console.log("responsive.css", Math.round(body.length / 1024) + " KB");

const shapes = Object.entries(data.icons).sort(([a], [b]) => (a < b ? -1 : 1)).map(([name, drawn]) => `  ${name}: ${JSON.stringify(drawn)},`);
writeFileSync(new URL("../src/components/look/shapes.ts", import.meta.url), `/* Written by scripts/look.mjs from prototype ${stamp}. Do not edit.
 * Icons from Ramulus, Copyright Ramulus contributors, Apache License 2.0. See NOTICE and LICENSES/Apache-2.0.txt. */
export const shapes = {
${shapes.join("\n")}
} as const;
`);
