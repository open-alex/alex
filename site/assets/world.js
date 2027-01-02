// The first screen: work falls on the mark, rolls down its left leg and drops into the
// machine that fits and has most room. The one thing to decide rolls down the right and
// comes to rest as the point of the mark. Everything here is made up, nothing is sent.
(() => {
  const hero = document.getElementById("hero"), canvas = document.getElementById("world"), c = canvas.getContext("2d");
  const pool = document.getElementById("pool-bar"), ask = document.getElementById("ask"), form = document.getElementById("drop"), words = document.getElementById("words");
  const say = JSON.parse(document.getElementById("say").textContent);
  const still = matchMedia("(prefers-reduced-motion: reduce)").matches;
  const INK = "#10151e", BLUE = "#339cff", LEG = 7.6, MARK = [[25.9, 9], [37.3, 9], [49.1, 35.2], [37, 35.2], [31.4, 22.8], [17.1, 55.5], [5.2, 55.5]];
  const rnd = (a, b) => a + Math.random() * (b - a);
  let W, H, S, X, Y, floor, R, phone, top, goal, sides, balls = [], runs = [], blue = null, asked = 0, next = 0;
  const at = (x, y) => [X + x * S, Y + y * S];

  const machines = say.machines.map(([name, spec, size, has], i) => {
    const el = document.createElement("li");
    el.innerHTML = `<b></b><small></small><span>${"<i></i>".repeat(size)}</span><em></em>`;
    el.children[0].textContent = name; el.children[1].textContent = spec;
    pool.append(el);
    return { el, size, has, seats: Array(size).fill(0), due: 0, x: 0, half: 0, open: 0 };
  });

  function measure() {
    W = hero.clientWidth; H = hero.clientHeight; phone = W < 761;
    const k = Math.max(2, Math.min(devicePixelRatio || 1, 3));
    canvas.width = W * k; canvas.height = H * k; c.setTransform(k, 0, 0, k, 0, 0);
    floor = H - document.getElementById("ground").offsetHeight;
    top = phone ? words.offsetTop + words.offsetHeight + 6 : 0;
    S = phone ? Math.min(4.7, (floor - top - 128) / 47, W / 82) : Math.min((floor - 130) / 49.5, W * 0.0082);
    R = LEG * S;
    X = (phone ? W * 0.25 : W * 0.462) - 5 * S; Y = floor - 56.3 * S;
    goal = at(52, 48.7);
    const p = MARK.map((q) => at(...q));
    sides = p.map((a, i) => [a, p[(i + 1) % p.length]]);
    const box = hero.getBoundingClientRect();
    for (const m of machines) {
      const r = m.el.getBoundingClientRect();
      m.x = r.left - box.left + r.width / 2; m.half = Math.min(40, r.width * 0.36);
    }
    if (phone) { ask.style.left = W - 196 + "px"; ask.style.top = top + 4 + "px"; ask.style.width = "178px"; }
    else if (W < 1100) { ask.style.left = W - 232 + "px"; ask.style.top = at(0, 9)[1] - 176 + "px"; ask.style.width = "204px"; }
    else { const left = at(50.6, 0)[0] + 20; ask.style.left = left + "px"; ask.style.top = at(0, 12)[1] + "px"; ask.style.width = Math.min(214, W - left - 20) + "px"; }
  }

  // The rule of Alex: what does not fit is out, then the one that is used least.
  function pick(need) {
    const fit = machines.filter((m) => !need || m.has.includes(need));
    const used = (m) => (m.seats.filter(Boolean).length + m.due) / m.size;
    return fit.sort((a, b) => used(a) - used(b) || b.size - a.size)[0];
  }
  function ball(label, need, done) {
    const r = (phone ? 0.58 : 1) * (label ? rnd(31, 36) : rnd(8, 15)), q = Math.random();
    const to = label ? pick(need) : machines[Math.floor(rnd(0, machines.length))];
    if (label) to.due++;
    balls.push({ x: at(rnd(18, 27), 0)[0], y: top - r - rnd(0, 50), vx: rnd(-90, -30), vy: 0, r, label, done, to, a: rnd(-0.3, 0.3), fill: label ? (q < 0.3 ? INK : q < 0.62 ? "#c9d1da" : "#fff") : q < 0.25 ? INK : "#b4bfcb" });
  }
  const dropBlue = () => { blue = { x: at(33.6, 0)[0], y: top - R * 1.2, vx: 0, vy: 0, r: R, mode: "fall", wait: 0 }; };

  // It has reached its machine: it takes a seat, and says what came of it.
  function seat(m, b) {
    if (!b.label) return;
    m.due--;
    const i = Math.max(0, m.seats.indexOf(0)), dot = m.el.querySelectorAll("i")[i], note = m.el.querySelector("em");
    m.seats[i] = 1; dot.className = "on";
    setTimeout(() => { m.seats[i] = 0; dot.className = ""; note.textContent = ""; note.append(Object.assign(document.createElement("u"), { textContent: "✓" }), ` ${b.label} ${b.done}`); }, rnd(2600, 6200));
  }

  function hit(b, bounce) {
    for (const [[x1, y1], [x2, y2]] of sides) {
      const dx = x2 - x1, dy = y2 - y1, k = Math.max(0, Math.min(1, ((b.x - x1) * dx + (b.y - y1) * dy) / (dx * dx + dy * dy)));
      const nx = b.x - x1 - dx * k, ny = b.y - y1 - dy * k, d = Math.hypot(nx, ny), reach = b.r + 0.8 * S;
      if (d >= reach || !d) continue;
      const ux = nx / d, uy = ny / d, v = b.vx * ux + b.vy * uy;
      b.x = x1 + dx * k + ux * reach; b.y = y1 + dy * k + uy * reach;
      if (v < 0) { b.vx -= (1 + bounce) * v * ux; b.vy -= (1 + bounce) * v * uy; }
      b.top = uy < -0.9;
    }
  }
  function step(dt) {
    const G = phone ? 1500 : 2300;
    for (const b of balls) {
      if (b.y > floor - b.r - 90) b.vx = Math.max(b.vx, phone ? -220 : -430); // off the leg it is quick, and would jump over its door
      b.vy += G * dt; b.x += b.vx * dt; b.y += b.vy * dt; b.top = false;
      if (!b.in) hit(b, 0.28);
      if (b.top && b.vx > -200) b.vx -= 1900 * dt;
      const door = phone ? { x: W * 0.115, half: 26 } : b.to, room = Math.max(0, door.half - b.r);
      if (b.in) { b.x = Math.max(door.x - room, Math.min(door.x + room, b.x)); b.vx *= 0.96; }
      else if (b.y > floor - b.r - 6 && Math.abs(b.x - door.x) < door.half - b.r * 0.55) { b.in = true; b.vx *= 0.25; }
      else if (b.y > floor - b.r) { b.y = floor - b.r; b.down = (b.down || 0) + dt; b.back = b.x < door.x - door.half * 0.6 || b.down > 1.8; /* whoever is stuck goes past the others */ if (b.vy > 0) b.vy *= -0.3; b.vx += ((b.x > at(44, 0)[0] ? 420 : b.x < door.x - 8 ? 200 : phone ? -170 : -340) - b.vx) * Math.min(1, 2.6 * dt); }
      b.a += (b.vx / b.r) * dt;
    }
    for (let i = 0; i < balls.length; i++) for (let j = i + 1; j < balls.length; j++) {
      const p = balls[i], q = balls[j];
      if (p.in || q.in || p.back || q.back) continue;
      const dx = q.x - p.x, dy = q.y - p.y, r = p.r + q.r, d2 = dx * dx + dy * dy;
      if (d2 >= r * r || !d2) continue;
      const d = Math.sqrt(d2), ux = dx / d, uy = dy / d, o = r - d, mp = p.r * p.r, mq = q.r * q.r, s = mp + mq;
      p.x -= (ux * o * mq) / s; p.y -= (uy * o * mq) / s; q.x += (ux * o * mp) / s; q.y += (uy * o * mp) / s;
      const v = (q.vx - p.vx) * ux + (q.vy - p.vy) * uy;
      if (v < 0) { const k = (1.25 * v) / s; p.vx += k * mq * ux; p.vy += k * mq * uy; q.vx -= k * mp * ux; q.vy -= k * mp * uy; }
    }
    if (blue) rollBlue(blue, G, dt);
    balls = balls.filter((b) => {
      if (b.in && b.y > floor + b.r + 8) { if (phone) runs.push({ x: b.x, b }); else seat(b.to, b); return false; }
      if (b.x > W + 80) { if (b.label) b.to.due--; return false; }
      return true;
    });
    runs = runs.filter((r) => { const d = r.b.to.x - r.x; r.x += Math.sign(d) * Math.min(Math.abs(d), 420 * dt); if (Math.abs(d) < 1) { seat(r.b.to, r.b); return false; } return true; });
    for (const m of phone ? [door] : machines) {
      const near = balls.some((b) => (phone || b.to === m) && (b.in || (Math.abs(b.x - m.x) < m.half + 60 && b.y > floor - b.r - 30)));
      m.open += ((near ? 1 : 0) - m.open) * Math.min(1, (near ? 16 : 7) * dt);
    }
  }
  const door = { x: 0, half: 26, open: 0 };
  function rollBlue(b, G, dt) {
    if (b.mode !== "rest") {
      b.vy += G * dt; b.x += b.vx * dt; b.y += b.vy * dt; b.top = false;
      if (b.mode !== "go") hit(b, 0.3);
      if (b.top && (b.wait += dt) > 0.35 && b.vx < 150) b.vx += 700 * dt;
      if (b.y > floor - b.r) { b.y = floor - b.r; if (b.vy > 0) b.vy *= b.vy > 120 ? -0.34 : 0; if (b.mode === "go") b.vx += (620 - b.vx) * 3 * dt; else b.mode = "roll"; }
      if (b.mode === "roll") {
        b.vx += (-(b.x - goal[0]) * 34 - b.vx * 10.5) * dt;
        if (Math.abs(b.x - goal[0]) < 0.6 && Math.abs(b.vx) < 5 && Math.abs(b.vy) < 30) { [b.x, b.y] = goal; b.vx = b.vy = 0; b.mode = "rest"; question(); }
      }
    }
    for (const p of balls) { const dx = p.x - b.x, dy = p.y - b.y, d = Math.hypot(dx, dy), r = b.r + p.r; if (d < r && d) { p.x = b.x + (dx / d) * r; p.y = b.y + (dy / d) * r; const v = (p.vx * dx + p.vy * dy) / d; if (v < 0) { p.vx -= (1.4 * v * dx) / d + 30; p.vy -= (1.4 * v * dy) / d; } } }
    if (b.x > W + R * 1.2) blue = null;
  }
  function question() {
    const [where, what, why, yes, no] = say.asks[asked++ % say.asks.length], [a, b] = ask.querySelectorAll("button");
    ask.querySelector("small").textContent = where; ask.querySelector("b").textContent = what; ask.querySelector("p").textContent = why; a.textContent = yes; b.textContent = no;
    ask.inert = false; ask.classList.add("on");
  }
  ask.addEventListener("click", (e) => {
    if (!e.target.closest("button") || still) return;
    ask.classList.remove("on"); ask.inert = true;
    setTimeout(() => { if (blue) { blue.mode = "go"; blue.vx = 60; blue.vy = -420; } }, 220);
    setTimeout(dropBlue, 3800);
  });
  form.addEventListener("submit", (e) => { e.preventDefault(); const i = form.querySelector("input"), v = i.value.trim(); if (v) { const all = [...v], short = all.slice(0, /[\u2e80-\u9fff]/.test(v) ? 5 : 9).join(""); ball(all.length > short.length + 1 ? short.trim() + "…" : v, "", say.taken); i.value = ""; } });

  function paint() {
    c.clearRect(0, 0, W, H);
    c.fillStyle = c.strokeStyle = INK; c.lineWidth = 1.6 * S; c.lineJoin = "round";
    c.beginPath(); MARK.forEach((p, i) => c[i ? "lineTo" : "moveTo"](...at(...p))); c.closePath(); c.fill(); c.stroke();
    c.save(); c.beginPath(); c.rect(0, top, W, floor - top); c.clip();
    for (const b of balls) {
      c.fillStyle = b.fill; c.beginPath(); c.arc(b.x, b.y, b.r, 0, 7); c.fill();
      if (b.fill === "#fff") { c.lineWidth = 1.5; c.strokeStyle = "#c3ccd6"; c.stroke(); }
      if (!b.label) continue;
      const wide = [...b.label].reduce((n, ch) => n + (ch > "\u2e7f" ? 1 : 0.56), 0);
      c.save(); c.translate(b.x, b.y); c.rotate(b.a); c.fillStyle = b.fill === INK ? "#fff" : INK;
      c.font = `700 ${Math.min(b.r * 0.58, (b.r * 1.7) / Math.max(2, wide))}px Geist, "PingFang SC", sans-serif`;
      c.textAlign = "center"; c.textBaseline = "middle"; c.fillText(b.label, 0, 1); c.restore();
    }
    if (blue) { c.fillStyle = BLUE; c.beginPath(); c.arc(blue.x, blue.y, blue.r, 0, 7); c.fill(); }
    c.restore();
    // the ground, with a door over each machine
    c.fillStyle = INK; c.fillRect(0, floor, W, H - floor);
    door.x = W * 0.115;
    for (const m of phone ? [door] : machines) {
      const a = m.open * 1.25, w = m.half, lid = w * 0.97;
      c.fillStyle = "#f3f5f7"; c.beginPath(); c.moveTo(m.x - w, floor - 1); c.lineTo(m.x - w + lid * Math.cos(a), floor + lid * Math.sin(a) * 0.42);
      c.lineTo(m.x + w - lid * Math.cos(a), floor + lid * Math.sin(a) * 0.42); c.lineTo(m.x + w, floor - 1); c.fill();
      c.save(); c.clip(); for (const b of balls) if (b.in) { c.fillStyle = b.fill; c.beginPath(); c.arc(b.x, b.y, b.r, 0, 7); c.fill(); } c.restore();
    }
    c.fillStyle = "#fff"; for (const r of runs) { c.beginPath(); c.arc(r.x, floor + 13, 4, 0, 7); c.fill(); }
  }

  let clock = 0, due = 0.1, first = true, last = 0, seen = true;
  function tick(dt) {
    clock += dt;
    const free = machines.reduce((n, m) => n + m.size - m.due - m.seats.filter(Boolean).length, 0);
    if (clock > due && balls.length < (phone ? 18 : 60)) {
      due = clock + (clock < 1.6 ? 0.1 : phone ? rnd(0.3, 0.55) : rnd(0.12, 0.28));
      if (free > 1 && Math.random() < 0.26) ball(...say.work[next++ % say.work.length]); else ball("");
    }
    if (first && clock > 1.7) { first = false; dropBlue(); }
    for (let i = 0; i < 4; i++) step(dt / 4);
  }
  addEventListener("resize", () => { measure(); if (blue?.mode === "rest") [blue.x, blue.y] = goal; if (still) paint(); });
  new IntersectionObserver(([e]) => { seen = e.isIntersecting; }).observe(hero);
  document.fonts.ready.then(() => {
    measure();
    document.getElementById("ground").style.background = "none"; // from here on the canvas paints it, with doors
    if (still) { // one complete picture: a few on their way, the question on the table
      for (const [x, y, i] of [[14, 20, 0], [3, 44, 1], [-9, 50.5, 2]]) { const [label] = say.work[i], p = at(x - 4, y); balls.push({ x: p[0], y: p[1], r: phone ? 18 : 33, a: 0, label, fill: i % 2 ? "#c9d1da" : "#fff" }); }
      blue = { x: goal[0], y: goal[1], r: R, mode: "rest" };
      machines.forEach((m, i) => m.el.querySelectorAll("i").forEach((d, k) => { if (k < [2, 1, 1, 0, 0][i]) d.className = "on"; }));
      question(); paint(); return;
    }
    requestAnimationFrame(function frame(t) { const dt = Math.min(0.033, (t - last) / 1e3 || 0.016); last = t; if (seen && !document.hidden) { tick(dt); paint(); } requestAnimationFrame(frame); });
  });
})();
