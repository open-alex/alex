"use strict";
(() => {
  const $ = (id) => document.getElementById(id);
  const still = matchMedia("(prefers-reduced-motion: reduce)").matches;
  const box = $("thoughts"), ask = $("ask"), count = $("count"), dots = count.querySelector("i"), number = count.querySelector("b");
  const labels = box.dataset.list.split("|"), question = ask.querySelector("b"), asked = question.textContent;
  // where each one floats, in radii around the middle
  const WIDE = [[-2.3, -2.55], [0.1, -2.85], [2.15, -2.3], [-2.55, -1.55], [1.05, -1.75], [2.75, -1.2], [-2.5, 1.75], [2.6, 1.45], [-1.75, 2.65], [2.1, 2.35], [0.2, 3.05]];
  const SLIM = [[-1.9, -2.2], [1.7, -2.45], [-2.0, -1.35], [1.75, -1.55], [2.0, 0.95], [-2.1, 1.05], [-1.7, 1.9], [1.75, 1.8], [-1.35, 2.75], [1.6, 2.65], [0.1, 3.5]];
  const TILT = -0.23, FLAT = 0.2;
  let open = labels.length + 1, flying = [], floating = [], running = false;

  for (let i = 0; i < open; i++) dots.append(document.createElement("s"));
  const tell = (n) => {
    open = n; number.textContent = n;
    [...dots.children].forEach((dot, i) => { dot.className = i >= n ? "off" : n === 1 ? "mine" : ""; });
    count.dataset.left = n;
  };
  const chip = (text) => { const el = document.createElement("span"); el.textContent = text; box.append(el); return el; };
  const put = (el, x, y, k = 1, o = 1) => { el.style.transform = `translate(${x}px,${y}px) translate(-50%,-50%) scale(${k})`; el.style.opacity = o; };

  /** Lets one go: round and round in the plane of the disc, faster the closer it gets. */
  const release = (one, done) => {
    const hole = window.hole.at(), dx = one.x - hole.x, dy = one.y - hole.y, c = Math.cos(TILT), s = Math.sin(TILT);
    const u = dx * c + dy * s, v = (-dx * s + dy * c) / FLAT;
    Object.assign(one, { start: 0, r: Math.hypot(u, v), a: Math.atan2(v, u), done });
    one.lift = Math.max(1, one.r / Math.min(hole.r * 3.7, (box.clientWidth - hole.x) * 0.72));
    one.wall = box.clientWidth > 900 && one.el.className !== "own" ? document.querySelector(".words").getBoundingClientRect().right + 14 + one.el.offsetWidth / 2 : -1e4; // not over the words
    flying.push(one); floating = floating.filter((f) => f !== one); run();
  };
  const TIME = 1900;
  const step = (time) => {
    const hole = window.hole.at();
    for (const f of floating) put(f.el, f.x + Math.sin(time / 1700 + f.seed) * 5, f.y + Math.cos(time / 2100 + f.seed * 2) * 6, 1, Math.min(1, (time - f.born) / 500));
    flying = flying.filter((f) => {
      f.start ||= time;
      const t = Math.min(1, (time - f.start) / TIME), r = (f.r * (1 - t ** 1.7)) / (1 + (f.lift - 1) * Math.min(1, t * 2.2)) + hole.r * 1.1 * t, a = f.a + 4.1 * t ** 1.5;
      const u = r * Math.cos(a), v = r * Math.sin(a) * FLAT, c = Math.cos(TILT), s = Math.sin(TILT);
      put(f.el, Math.max(f.wall, hole.x + u * c - v * s), hole.y + u * s + v * c, Math.max(0.08, 1 - 0.92 * t ** 1.25), t > 0.6 ? Math.max(0, (0.86 - t) / 0.26) : 1);
      if (t < 1) return true;
      f.el.remove(); window.hole.pulse(); f.done(); return false;
    });
    if (flying.length || floating.length) requestAnimationFrame(step); else running = false;
  };
  const run = () => { if (!running) { running = true; requestAnimationFrame(step); } };

  const begin = () => {
    const hole = window.hole.at(), w = box.clientWidth, slim = w <= 900, spots = slim ? SLIM : WIDE, now = performance.now();
    floating = labels.map((text, i) => {
      const el = chip(text), half = el.offsetWidth / 2 + 10;
      return { el, x: Math.min(w - half, Math.max(half, hole.x + spots[i][0] * hole.r * (slim ? 1.15 : 1.05))), y: Math.max(88, hole.y + spots[i][1] * hole.r * (slim ? 0.95 : 0.98)), seed: i * 1.7, born: now + 250 + i * 60 };
    });
    tell(labels.length + 1); run();
    [...floating].forEach((one, i) => setTimeout(() => release(one, () => { tell(open - 1); if (open === 1) ask.classList.add("on"); }), 1700 + i * 520));
  };
  if (still) { tell(1); ask.classList.add("on"); } else (document.fonts?.ready ?? Promise.resolve()).then(begin);

  ask.addEventListener("click", (e) => {
    const button = e.target.closest("button");
    if (!button || ask.classList.contains("done")) return;
    button.classList.add("picked"); ask.classList.add("done"); question.textContent = question.dataset.done; tell(0);
    setTimeout(() => ask.classList.remove("on"), 2600);
  });
  $("say").addEventListener("submit", (e) => {
    e.preventDefault();
    const field = $("thought"), text = field.value.trim();
    if (!text) return field.focus();
    field.value = "";
    if (still) return;
    const from = field.getBoundingClientRect(), to = box.getBoundingClientRect(), el = chip(text);
    el.className = "own"; tell(Math.min(dots.children.length, open + 1));
    const one = { el, x: from.left - to.left + el.offsetWidth / 2, y: from.top - to.top + from.height / 2 };
    put(el, one.x, one.y);
    setTimeout(() => release(one, () => tell(Math.max(0, open - 1))), 260);
  });

  // the load moves over as the page is scrolled
  const why = $("why"), shelves = $("shelves"), items = [...shelves.querySelectorAll("li")], loads = items.filter((li) => !li.classList.contains("code") && !li.classList.contains("mine"));
  const settle = () => {
    const slim = innerWidth <= 720, pin = shelves.parentElement, room = why.offsetHeight - pin.offsetHeight, gone = (parseFloat(getComputedStyle(pin).top) || 0) - why.getBoundingClientRect().top;
    const p = still ? 1 : Math.min(1, Math.max(0, gone / Math.max(1, room))), moved = Math.round(Math.min(1, Math.max(0, (p - 0.14) / 0.62)) * loads.length);
    why.classList.toggle("light", moved > 0); // the words change with the first one that leaves
    const row = slim ? 42 : 50, mine = items[items.length - 1], left = [mine], right = [items[0]];
    loads.forEach((li, i) => (i < moved ? right : left).push(li));
    mine.classList.toggle("on", moved === loads.length);
    left.forEach((li, i) => { li.classList.remove("over"); li.style.setProperty("--y", `${-i * row}px`); });
    right.forEach((li, i) => { li.classList.add("over"); li.style.setProperty("--y", `${-i * row}px`); });
  };
  addEventListener("scroll", settle, { passive: true }); addEventListener("resize", settle); settle();

  const rise = new IntersectionObserver((all) => all.forEach((e) => { if (e.isIntersecting) { e.target.classList.add("in"); rise.unobserve(e.target); } }), { rootMargin: "0px 0px -12% 0px" });
  if (!still) document.querySelectorAll(".does article, .app, .arch > picture, .arch dl > div, .channels, .kinds article, .table, .term").forEach((el) => { el.classList.add("rise"); rise.observe(el); });

  const copy = $("copy"), label = copy.textContent;
  copy.addEventListener("click", async () => {
    try { await navigator.clipboard.writeText($("cmd").textContent); copy.textContent = copy.dataset.done; } catch { getSelection().selectAllChildren($("cmd")); }
    setTimeout(() => { copy.textContent = label; }, 1800);
  });
})();
