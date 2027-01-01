// What stands where, on any page made from components/kit. Runs in the page; returns what is off, in words.
// A column is in the middle of its pane, a pane has one left and one right edge, and what shares a line shares its middle.
// The rules are in docs/design/ui-kit.md.
export const measure = () => {
  const out = [], R = (e) => e.getBoundingClientRect(), near = (a, b, by) => Math.abs(a - b) <= by;
  const all = (root, of) => [...root.querySelectorAll(of)].filter(shown), say = (e) => (e.textContent || "").trim().slice(0, 18);
  function shown(e) {
    const r = R(e), s = getComputedStyle(e);
    return (s.display === "contents" || (r.width > 0 && r.height > 0)) && s.visibility !== "hidden" && +s.opacity > 0;
  }
  const clear = (color) => color === "transparent" || /,\s*0\)$|\/ 0\)$/.test(color);
  const boxed = (e) => {
    const s = getComputedStyle(e);
    return !clear(s.backgroundColor) || (parseFloat(s.borderLeftWidth) > 0 && s.borderLeftStyle !== "none" && !clear(s.borderLeftColor));
  };
  // From the first to the last thing that can be seen: words, drawings, and boxes that have a ground or an edge.
  const ink = (root) => {
    let left = Infinity, right = -Infinity;
    const put = (x) => { if (x.right - x.left > .5) { left = Math.min(left, x.left); right = Math.max(right, x.right); } };
    const walk = (e, top) => {
      if (!shown(e) || e.closest(".sr-only")) return;
      if (e.tagName === "IMG") return put(R(e));
      if (e.tagName === "svg") return e.querySelectorAll("path,circle,rect,line,polyline").forEach((part) => put(R(part)));
      if (e.tagName === "IMG") return put(R(e));
      if (!top && boxed(e)) return put(R(e));
      for (const child of e.childNodes) {
        if (child.nodeType === 1) walk(child);
        if (child.nodeType !== 3 || !child.textContent.trim()) continue;
        const range = document.createRange(), cut = e.closest(".truncate"), frame = cut && R(cut);
        range.selectNodeContents(child);
        for (const x of range.getClientRects()) put(frame ? { left: Math.max(x.left, frame.left), right: Math.min(x.right, frame.right) } : x);
      }
    };
    walk(root, true);
    return { left, right };
  };
  // right is null where nothing has to reach the right edge. A row without "…" among rows that have one keeps their 24px free.
  const edges = (what, e, left, right) => {
    const at = ink(e);
    if (at.left === Infinity) return;
    const icon = e.querySelector(":scope svg:not(.k-mark), :scope img");
    if (!near(at.left, left, icon ? 3.4 : 1.6)) out.push(`${what}左边差 ${(at.left - left).toFixed(1)}：${say(e)}`);
    if (right === null || at.right < left + (right - left) * .7 || near(at.right, right, 3.4)) return;
    if (what === "行" && near(at.right - right, -24, 1) && e.parentElement.querySelector(".k-rowmenu, .k-go")) return;
    out.push(`${what}右边差 ${(at.right - right).toFixed(1)}：${say(e)}`);
  };
  // On a phone the buttons of a row go under its words, and words end where they end.
  const beside = (e) => [...e.querySelectorAll(".k-val, .k-acts button, .k-go, [data-slot=switch], :scope > .w-80")].some((x) => shown(x) && R(x).top < R(e).top + 32);
  const phone = innerWidth < 768, main = document.querySelector("main"), columns = all(document, ".k-column"), panes = new Map();

  for (const c of columns) {
    let pane = c.parentElement;
    while (pane !== main && !/auto|scroll|hidden/.test(getComputedStyle(pane).overflowY)) pane = pane.parentElement;
    const o = R(pane), r = R(c), s = getComputedStyle(c);
    if (!near(r.left - o.left, o.right - r.right, 1.1)) out.push(`没居中，左 ${(r.left - o.left).toFixed(0)} 右 ${(o.right - r.right).toFixed(0)}：${say(c)}`);
    const key = `${o.left.toFixed(0)}-${o.right.toFixed(0)}`;
    panes.set(key, [...panes.get(key) ?? [], [r.left + parseFloat(s.paddingLeft), r.right - parseFloat(s.paddingRight)]]);
  }
  for (const list of panes.values()) for (const side of [0, 1]) {
    const at = list.map((x) => x[side]);
    if (Math.max(...at) - Math.min(...at) > 1) out.push(`同一栏里${side ? "右" : "左"}线不一：${at.map((x) => x.toFixed(0)).join("，")}`);
  }

  for (const c of columns) {
    const s = getComputedStyle(c), left = R(c).left + parseFloat(s.paddingLeft), right = R(c).right - parseFloat(s.paddingRight);
    const own = (of) => all(c, of).filter((e) => e.closest(".k-column") === c && !e.closest(".k-next, .ui-ap, table, [role=dialog], [data-free]"));
    if (c.matches(".k-tail") && !(phone && c.matches(".no-scrollbar"))) edges("页头", c, left, right);
    // Side by side within a column, each part has two edges of its own.
    const two = (e) => { const part = e.closest("[data-part]"); return part ? [R(part).left, R(part).right] : [left, right]; };
    for (const part of own("[data-part]")) if (R(part).left < left - 1 || R(part).right > right + 1) out.push(`并排的一栏超出正文：${say(part)}`);
    for (const e of own(".k-sec > :first-child, .k-facts > *")) { const [left, right] = two(e); edges("标题", e, left, e.matches(".k-sec > *") && e.querySelector("button, a") ? right : null); } // only what has an action after its words reaches the right edge
    for (const e of own(".k-rows > .k-row, .k-rows > [data-slot=field]")) { const [left, right] = two(e); edges("行", e, left, beside(e) || (!phone && e.querySelector(".k-val, .k-acts, .k-go, [data-slot=switch], :scope > .w-80")) ? right : null); }
    for (const e of own(".k-head")) edges("按钮组", e, two(e)[0], null);
  }
  for (const p of all(document, ".bg-pane")) {
    const left = R(p).left, right = R(p).right;
    for (const e of all(p, ".k-row")) edges("清单行", e, left + 16, e.querySelector(".k-val, .k-acts, [data-slot=item-title] > .ml-auto") ? right - 16 : null);
    for (const e of all(p, ".k-group > button")) edges("分组名", e, left + 16, null);
    for (const e of all(p, ".k-tail")) edges("栏头", e, left + 16, right - 16);
  }

  const middle = (e) => (R(e).top + R(e).bottom) / 2;
  for (const e of all(document, ".k-page .k-tail, .k-page .k-head")) {
    const kids = [...e.children].filter((x) => shown(x) && R(x).height > 3 && !/absolute|fixed/.test(getComputedStyle(x).position));
    for (const k of kids) if (near(R(k).top, R(kids[0]).top, 14) && !near(middle(k), middle(kids[0]), 1.1)) out.push(`没上下居中，差 ${(middle(k) - middle(kids[0])).toFixed(1)}：${say(kids[0])} / ${say(k)}`);
  }
  if (!phone) for (const e of all(document, ".k-row")) for (const c of all(e, ":scope > .k-acts [data-slot=button], :scope > .k-acts [data-slot=switch], .k-go, .k-val")) {
    if (!near(middle(c), middle(e), 1.1)) out.push(`行里没上下居中，差 ${(middle(c) - middle(e)).toFixed(1)}：${say(e)}`);
  }
  if (document.documentElement.scrollWidth > innerWidth + 1 || main.scrollWidth > main.clientWidth + 1) out.push("整页能横着滚");
  return [...new Set(out)];
};
