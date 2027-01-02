// Everything on the page below the first screen that moves.
(() => {
  const still = matchMedia("(prefers-reduced-motion: reduce)").matches, $ = (s, e = document) => e.querySelector(s), read = (id) => JSON.parse($("#" + id).textContent);
  const wait = (ms) => new Promise((done) => setTimeout(done, still ? 0 : ms));
  const once = (el, run, share = 0.35) => new IntersectionObserver((seen, o) => { if (seen.some((e) => e.isIntersecting)) { o.disconnect(); run(); } }, { threshold: share }).observe(el);

  // ---- the machines: the rule by which Alex picks one, to play with
  {
    const box = $("#machines"), T = read("pool-words"), list = $("ul", box), tell = $("output", box), all = [];
    // "交给%" with a Latin name takes a space
    const put = (text, ...all) => all.reduce((t, v) => t.replace("%", (m, at) => (/[\u4e00-\u9fff]/.test(t[at - 1] || "") && /^\w/.test(v) ? " " : "") + v), text);
    const count = () => { const on = all.filter((m) => m.on); $("#seats").textContent = on.reduce((n, m) => n + m.size, 0); $("#many").textContent = on.length; };
    const draw = (m, why = "", state = "") => {
      m.el.className = [m.on ? "" : "off", state].join(" ").trim();
      $("em", m.el).textContent = m.on ? why || m.spec : T.away;
      m.el.querySelectorAll("i").forEach((d, i) => { d.className = m.on && i < m.used ? "on" : ""; });
      $("button", m.el).setAttribute("aria-pressed", m.on);
    };
    const add = ([name, spec, size, used, has]) => {
      const el = document.createElement("li"), m = { name, spec, size, used, has, el, on: true };
      el.innerHTML = `<b></b><em></em><span aria-hidden="true">${"<i></i>".repeat(size)}</span><button type="button"></button>`;
      $("b", el).textContent = name; $("button", el).setAttribute("aria-label", `${name}: ${T.online}`);
      $("button", el).onclick = () => { m.on = !m.on; if (!m.on) m.used = 0; draw(m); count(); };
      all.push(m); list.append(el); draw(m); count();
      return m;
    };
    T.machines.forEach(add);
    let turn = 0;
    const place = async (label, need, needs) => {
      const mine = ++turn, out = (m) => !m.on ? T.away : need && !m.has.includes(need) ? T.lacks.replace("%", needs) : m.used >= m.size ? T.full : "";
      all.forEach((m) => draw(m)); tell.textContent = T.asks.replace("%", label) + (need ? T.needs.replace("%", needs) : T.any);
      for (const m of all) { await wait(130); if (mine !== turn) return; const why = out(m); draw(m, why, why ? "no" : "fit"); }
      const fit = all.filter((m) => !out(m)).sort((a, b) => a.used / a.size - b.used / b.size || b.size - a.size);
      await wait(260); if (mine !== turn) return;
      fit.forEach((m) => draw(m, T.used.replace("%", m.used).replace("%", m.size), "fit"));
      await wait(620); if (mine !== turn) return;
      const to = fit[0];
      if (!to) { const any = all.some((m) => m.on && (!need || m.has.includes(need))); tell.textContent = any ? T.wait : T.none.replace("%", needs); return; }
      const before = to.used; to.used++;
      fit.forEach((m) => draw(m, m === to ? T.goes.replace("%", label) : T.used.replace("%", m.used).replace("%", m.size), m === to ? "got" : "fit"));
      tell.textContent = fit.length > 1 ? put(T.chose, to.name, to.size, before) : put(T.only, to.name);
      setTimeout(() => { if (to.on && to.used > 0) { to.used--; if (mine !== turn) draw(to); else draw(to, T.ready.replace("%", label), "got"); } }, 7000);
    };
    const jobs = $(".jobs", box);
    T.jobs.forEach(([label, need, needs]) => { const b = Object.assign(document.createElement("button"), { type: "button", textContent: label }); b.onclick = () => { jobs.querySelectorAll("button").forEach((x) => x.setAttribute("aria-pressed", x === b)); place(label, need, needs); }; jobs.append(b); });
    $("#more").onclick = (e) => { e.target.hidden = true; const m = add(T.extra); m.el.classList.add("new"); $("button", m.el).focus({ preventScroll: true }); };
    once(box, () => jobs.firstChild.click());
  }

  // ---- the plank: the same load, first on your side, then on the other
  {
    const box = $("#plank"), plank = $(".beam", box), load = [...box.querySelectorAll(".beam li")], names = [...box.querySelectorAll(".names li")];
    const ease = (x) => x * x * (3 - 2 * x), part = (x, a, b) => ease(Math.max(0, Math.min(1, (x - a) / (b - a))));
    const lay = () => {
      const r = box.getBoundingClientRect(), run = r.height - innerHeight, p = still ? 1 : Math.max(0, Math.min(1, -r.top / Math.max(1, run)));
      const w = plank.clientWidth, d = load[0].offsetWidth, n = load.length, mine = n - 1;
      const t = part(p, 0.18, 0.72); plank.style.transform = `rotate(${-5 + 10 * t}deg)`;
      box.classList.toggle("over", p > 0.45);
      load.forEach((el, i) => {
        // 0 is the code, which is with the agents from the start, the last one stays with you
        const you = (n - 1 - i) * (d + 2), it = w - d - i * (d + 2), k = i === 0 ? 1 : i === mine ? 0 : part(p, 0.2 + i * 0.045, 0.5 + i * 0.045), x = you + (it - you) * k;
        el.style.transform = `translateX(${x}px) rotate(${i === 0 || i === mine ? 0 : Math.round((it - you) / (d / 2) / 6.283) * 360 * k}deg)`;
        names[i].classList.toggle("there", k > 0.5);
      });
    };
    addEventListener("scroll", lay, { passive: true }); addEventListener("resize", lay); document.fonts.ready.then(lay); lay();
  }

  // ---- the app, to try
  {
    const at = $("#app"), T = read("app-words"), phone = innerWidth < 761, D = T.demo;
    const W = Win(at, { phone, h: phone ? 560 : 640, words: T.ui });
    const S = { side: D.side, feed: [{ k: "u0", u: D.first.text, to: D.first.name, at: "09:12", via: T.ui.phone }, { k: "j0", t: D.first.name, p: D.first.doing, s: "run", e: T.steps.replace("%", 4), w: D.first.where }], ask: null };
    const show = () => W.set(S), job = (k) => S.feed.find((x) => x.k === k), now = () => new Date().toTimeString().slice(0, 5), safe = (s) => s.replace(/[<&>]/g, (ch) => `&#${ch.charCodeAt(0)};`);
    const first = S.side[1].list[0];
    let n = 1, own = false;
    const run = async (text, name, group, where, steps, done) => {
      const k = "j" + n++, t = { name: safe(name), s: "run", at: T.now }, g = S.side[group], e = (i) => T.steps.replace("%", i);
      S.feed.push({ k: "u" + k, u: safe(text), to: t.name, at: now() }); g.list.unshift(t); if (g.list.length > 3) g.list.pop(); show(); await wait(700);
      S.feed.push({ k, t: t.name, p: where + T.picked, s: "run", e: "", w: where.split(" · ")[0] }); show();
      let i = 0;
      for (const [words, state] of steps) { await wait(1500); Object.assign(job(k), { p: words, s: state || "run", e: e(++i) }); show(); }
      await wait(1400); Object.assign(job(k), { p: done, s: "ok", e: e(++i) }); t.s = "ok"; show();
    };
    const type = async (s) => {
      for (let i = 1; i <= s.length; i++) { if (own) return false; W.input.value = s.slice(0, i); W.snd.classList.add("on"); await wait(70); }
      await wait(450); if (own) return false;
      W.input.value = ""; W.snd.classList.remove("on"); return true;
    };
    W.form.addEventListener("focusin", () => { if (!own) { own = true; W.input.value = ""; W.snd.classList.remove("on"); } });
    W.form.addEventListener("submit", (e) => { e.preventDefault(); const v = W.input.value.trim(); if (!v) return; W.input.value = ""; W.snd.classList.remove("on"); const i = n % 3; run(v, v.length > 16 ? v.slice(0, 16) + "…" : v, i, D.where[i], D.steps, D.passed.replace("%", Math.random().toString(16).slice(2, 9))); });
    W.onpick = (i) => {
      const a = S.ask.o[i][0]; S.ask = null; S.feed.push({ k: "a" + n, a: D.taken.replace("%", a) }); show();
      setTimeout(() => { Object.assign(job("j0"), { s: "ok", p: D.ended.replace("%", a), e: T.steps.replace("%", 11) }); first.s = "ok"; show(); }, still ? 0 : 2200);
    };
    show();
    once(at, async () => {
      await wait(600); if (!(await type(D.next.text))) return;
      const going = run(D.next.text, D.next.name, 0, D.next.where, D.next.steps, D.next.done);
      await wait(3600); S.ask = D.ask; first.s = "ask"; show(); await going;
    });
  }

  $("#copy").onclick = async (e) => { const b = e.currentTarget, was = b.textContent; try { await navigator.clipboard.writeText($("#cmd").textContent); b.textContent = b.dataset.done; } catch { getSelection().selectAllChildren($("#cmd")); } setTimeout(() => { b.textContent = was; }, 1600); };
})();
