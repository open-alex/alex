// Everything on the page that moves.
(() => {
  const still = matchMedia("(prefers-reduced-motion: reduce)").matches, $ = (s, e = document) => e.querySelector(s), read = (id) => JSON.parse($("#" + id).textContent);
  const wait = (ms) => new Promise((done) => setTimeout(done, still ? 0 : ms));
  const once = (el, run, share = 0.35) => new IntersectionObserver((seen, o) => { if (seen.some((e) => e.isIntersecting)) { o.disconnect(); run(); } }, { threshold: share }).observe(el);

  const shots = $("#stage").dataset.shots, lang = $("#stage").dataset.lang, night = matchMedia("(prefers-color-scheme: dark)");
  /** One picture in all its editions. The browser takes the one for its theme and width. */
  const shot = (view, state, { tall, ours, name = "" } = {}) => {
    const file = (v, mode) => `${shots}${v}-${mode}${ours ? "-" + lang : ""}-${state}.avif`, el = document.createElement("picture");
    el.className = name;
    el.innerHTML = (tall ? `<source media="(max-width: 760px) and (prefers-color-scheme: dark), (max-aspect-ratio: 4/5) and (prefers-color-scheme: dark)" srcset="${file(tall, "dark")}"><source media="(max-width: 760px), (max-aspect-ratio: 4/5)" srcset="${file(tall, "light")}">` : "") + `<source media="(prefers-color-scheme: dark)" srcset="${file(view, "dark")}"><img alt="" ${tall ? "" : 'loading="lazy"'} src="${file(view, "light")}">`;
    return el;
  };

  // ---- the first screen: who takes the job lights up
  {
    const stage = $("#stage"), said = $("#said"), { acts } = read("acts");
    const start = () => {
      acts.forEach(([state, job, ...says]) => {
        stage.append(shot("wide", state, { tall: "tall", ours: true }));
        said.insertAdjacentHTML("beforeend", `<span><i>${job}</i>${says[0]}<b>${says[1]}</b>${says[2]}</span>`);
      });
      const pictures = [...stage.querySelectorAll("picture")].slice(1), lines = [...said.children];
      let now = -1, seen = true;
      const next = () => { if (!seen || document.hidden) return; now = (now + 1) % acts.length; [pictures, lines].forEach((all) => all.forEach((el, i) => el.classList.toggle("now", i === now))); };
      if (still) return next();
      new IntersectionObserver(([e]) => { seen = e.isIntersecting; }).observe(stage);
      Promise.all(pictures.map((p) => $("img", p).decode().catch(() => {}))).then(() => { setTimeout(next, 500); setInterval(next, 3800); });
    };
    if (document.readyState === "complete") start(); else addEventListener("load", start);
  }

  // ---- the machines: the rule by which Alex picks one, to play with
  {
    const box = $("#machines"), T = read("pool-words"), list = $("ul", box), tell = $("output", box), all = [];
    // "交给%" with a Latin name takes a space
    const put = (text, ...all) => all.reduce((t, v) => t.replace("%", (m, at) => (/[\u4e00-\u9fff]/.test(t[at - 1] || "") && /^\w/.test(v) ? " " : "") + v), text);
    const count = () => { const on = all.filter((m) => m.on); $("#seats").textContent = on.reduce((n, m) => n + m.size, 0); $("#many").textContent = on.length; };
    const draw = (m, why = "", state = "") => {
      m.el.className = m.on ? "idle " + state : "away";
      $("em", m.el).textContent = m.on ? why || m.spec : T.away;
      m.el.querySelectorAll("i").forEach((d, i) => { d.className = m.on && i < m.used ? "on" : ""; });
      $(".switch", m.el).setAttribute("aria-checked", m.on);
    };
    const add = ([name, spec, size, used, has, view]) => {
      const el = document.createElement("li"), m = { name, spec, size, used, has, el, on: true }, figure = document.createElement("figure"), ours = view === "mac";
      figure.className = ["mac", "old"].includes(view) ? "" : "small";
      figure.append(shot(view, "off", { ours, name: "off" }), shot(view, "none", { ours, name: "none" }), shot(view, view, { ours, name: "work" }));
      el.innerHTML = `<b></b><em></em><span aria-hidden="true">${"<i></i>".repeat(size)}</span><button type="button" class="switch" role="switch"></button>`;
      el.prepend(figure); $("b", el).textContent = name; $("button", el).setAttribute("aria-label", `${name}: ${T.online}`);
      $("button", el).onclick = () => { m.on = !m.on; if (!m.on) m.used = 0; draw(m); count(); };
      all.push(m); list.append(el); draw(m); count();
      return m;
    };
    T.machines.forEach(add);
    { // the one that is not in the pool yet
      const el = document.createElement("li"), figure = document.createElement("figure"), join = Object.assign(document.createElement("button"), { type: "button", className: "join", textContent: T.join });
      figure.append(shot("tower", "off", { name: "off" })); figure.className = "small"; el.className = "away"; el.append(figure, join); list.append(el);
      join.onclick = () => { el.remove(); $(".switch", add(T.extra).el).focus({ preventScroll: true }); };
    }
    let turn = 0;
    const place = async (label, need, needs) => {
      const mine = ++turn, out = (m) => !m.on ? T.away : need && !m.has.includes(need) ? T.lacks.replace("%", needs) : m.used >= m.size ? T.full : "";
      all.forEach((m) => draw(m)); tell.textContent = T.asks.replace("%", label) + (need ? T.needs.replace("%", needs) : T.any);
      for (const m of all) { await wait(110); if (mine !== turn) return; const why = out(m); draw(m, why, why ? "no" : ""); }
      const fit = all.filter((m) => !out(m)).sort((a, b) => a.used / a.size - b.used / b.size || b.size - a.size);
      await wait(260); if (mine !== turn) return;
      fit.forEach((m) => draw(m, T.used.replace("%", m.used).replace("%", m.size)));
      await wait(700); if (mine !== turn) return;
      const to = fit[0];
      if (!to) { const any = all.some((m) => m.on && (!need || m.has.includes(need))); tell.textContent = any ? T.wait : T.none.replace("%", needs); return; }
      const before = to.used; to.used++;
      draw(to, T.goes.replace("%", label), "got");
      tell.textContent = fit.length > 1 ? put(T.chose, to.name, to.size, before) : put(T.only, to.name);
      setTimeout(() => { if (to.on && to.used > 0) { to.used--; if (mine !== turn) draw(to); else draw(to, T.ready.replace("%", label)); } }, 7000);
    };
    const jobs = $(".jobs", box);
    T.jobs.forEach(([label, need, needs]) => { const b = Object.assign(document.createElement("button"), { type: "button", textContent: label }); b.onclick = () => { jobs.querySelectorAll("button").forEach((x) => x.setAttribute("aria-pressed", x === b)); place(label, need, needs); }; jobs.append(b); });
    once(box, () => jobs.firstChild.click());
  }

  // ---- what you carry: handed over one by one, until only the decision is left
  {
    const box = $("#why"), load = [...box.querySelectorAll("li")], mine = load.length - 1;
    const lay = () => {
      const r = box.getBoundingClientRect(), p = still ? 1 : Math.max(0, Math.min(1, -r.top / Math.max(1, r.height - innerHeight)));
      load.forEach((el, i) => { if (i < mine) el.classList.toggle("gone", i === 0 || p > 0.16 + i * 0.085); });
      box.classList.toggle("over", p > 0.2); box.classList.toggle("done", p > 0.76);
    };
    addEventListener("scroll", lay, { passive: true }); addEventListener("resize", lay); lay();
  }

  // ---- one job, line by line
  if (!still) { const log = $(".log"); [...log.children].forEach((el, i) => el.style.setProperty("--i", i)); log.classList.add("wait"); once(log, () => log.classList.remove("wait"), 0.15); }

  // ---- the app, to try
  {
    const at = $("#app"), T = read("app-words"), phone = innerWidth < 761, D = T.demo;
    const W = Win(at, { phone, dark: night.matches, h: phone ? 480 : 540, words: T.ui });
    night.addEventListener("change", (e) => W.w.classList.toggle("dark", e.matches));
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
