// Cena do login: bancos, containers e volumes enviam dados, que contornam o cartão e
// pousam no logo. Só enfeite: sem JavaScript, a página funciona igual.
(() => {
  const canvas = document.getElementById("login-scene");
  const card = document.querySelector(".login .card"), title = document.querySelector(".login h1");
  const ctx = canvas && canvas.getContext("2d");
  if (!ctx || !card || !title) return;
  const still = matchMedia("(prefers-reduced-motion: reduce)");
  const layer = title.querySelector(".logo-a");
  const TAU = Math.PI * 2, GAP = 26, SPEED = 340, TAIL = 120, RIPPLE = 520;
  let W, H, ink, glow, paper, light, dots = [], nodes = [], pulses = [], ripples = [];
  let start = 0, last = 0, next = 0, turn = 0, raf = 0;
  const mouse = { x: -999, y: -999 };

  // Uma linha com cantos arredondados, em pontos com a distância percorrida.
  function route(corners) {
    const p = corners.filter((c, i) => !i || Math.hypot(c[0] - corners[i - 1][0], c[1] - corners[i - 1][1]) > 1);
    const out = [[p[0][0], p[0][1]]];
    for (let i = 1; i < p.length - 1; i++) {
      const [x, y, r = 14] = p[i], a = p[i - 1], b = p[i + 1];
      const la = Math.hypot(a[0] - x, a[1] - y), lb = Math.hypot(b[0] - x, b[1] - y), k = Math.min(r, la / 2, lb / 2);
      const u = [(a[0] - x) / la, (a[1] - y) / la], v = [(b[0] - x) / lb, (b[1] - y) / lb];
      if (Math.abs(u[0] * v[0] + u[1] * v[1]) > .9) continue; // segue reto
      for (let s = 0; s <= 8; s++) {
        const t = s / 8 * Math.PI / 2, m = k * (1 - Math.sin(t)), n = k * (1 - Math.cos(t));
        out.push([x + u[0] * m + v[0] * n, y + u[1] * m + v[1] * n]);
      }
    }
    out.push(p[p.length - 1]);
    let d = 0;
    return out.map((q, i) => [q[0], q[1], i ? d += Math.hypot(q[0] - out[i - 1][0], q[1] - out[i - 1][1]) : 0]);
  }

  function trace(path, from, to) {
    ctx.beginPath();
    let open = false;
    for (let i = 1; i < path.length; i++) {
      const a = path[i - 1], b = path[i], len = b[2] - a[2];
      if (b[2] < from || a[2] > to || !len) continue;
      const s = Math.max(0, (from - a[2]) / len), e = Math.min(1, (to - a[2]) / len);
      if (!open) ctx.moveTo(a[0] + (b[0] - a[0]) * s, a[1] + (b[1] - a[1]) * s);
      open = true;
      ctx.lineTo(a[0] + (b[0] - a[0]) * e, a[1] + (b[1] - a[1]) * e);
    }
  }

  function colors() {
    const c = getComputedStyle(canvas);
    glow = c.color; ink = c.caretColor; paper = c.outlineColor;
    light = (paper.match(/[\d.]+/g) || [0])[0] > 128;
  }

  function layout() {
    const ratio = Math.min(devicePixelRatio || 1, 2);
    W = innerWidth; H = innerHeight;
    canvas.width = W * ratio; canvas.height = H * ratio;
    ctx.setTransform(ratio, 0, 0, ratio, 0, 0);
    ctx.lineCap = "round"; ctx.lineJoin = "round";
    dots = [];
    for (let j = 0, y = GAP / 2; y < H; j++, y += GAP / 2) for (let x = j % 2 ? GAP : 0; x < W; x += GAP * 2) dots.push([x, y]);

    const c = card.getBoundingClientRect(), t = title.getBoundingClientRect();
    const L = c.left - .5, R = c.right + .5, T = c.top - .5, B = c.bottom + .5, mid = (L + R) / 2, r = 18;
    const up = [[mid, T, 12], [mid, t.bottom + 4]];
    const kinds = ["db", "box", "disk"];
    nodes = [];
    if (L > 250) {
      for (const side of [-1, 1]) for (let i = 0; i < 3; i++) {
        const edge = side < 0 ? L : R, reach = Math.min(L - 70, 430);
        const middle = c.top + c.height / 2, enter = middle + (i - 1) * c.height * .17;
        const x = edge + side * reach * (i === 1 ? 1 : .8), y = middle + (i - 1) * Math.min(H * .29, 235), lane = edge + side * reach * (i === 1 ? .5 : .36);
        nodes.push({ x, y, kind: kinds[(i + (side > 0 ? 2 : 0)) % 3], path: route([[x - side * 34, y], [lane, y], [lane, enter], [edge, enter], [edge, T, r], ...up]) });
      }
    } else if (H - B > 130) { // celular: tudo sobe por baixo do cartão
      for (let i = 0; i < 3; i++) {
        const side = i < 1 ? L : R, x = mid + (i - 1) * Math.min(W * .3, 130), y = B + Math.min((H - B) * .6, 150);
        nodes.push({ x, y, kind: kinds[i], path: route([[x, y - 30], [x, B], [side, B, r], [side, T, r], ...up]) });
      }
    }
    for (const n of nodes) n.length = n.path[n.path.length - 1][2];
    pulses = pulses.filter(p => p.i < nodes.length);
    ripples = [];
    canvas.dataset.nodes = nodes.length;
  }

  // Desenhos em perspectiva, da família do logo. Raio de cerca de 20.
  const tile = (y, w = 20, h = 10) => { ctx.moveTo(0, y - h); ctx.lineTo(w, y); ctx.lineTo(0, y + h); ctx.lineTo(-w, y); ctx.closePath(); };
  const icons = {
    db() {
      ctx.beginPath(); ctx.moveTo(-17, -13); ctx.lineTo(-17, 13); ctx.ellipse(0, 13, 17, 7, 0, Math.PI, 0, true); ctx.lineTo(17, -13); ctx.ellipse(0, -13, 17, 7, 0, 0, TAU);
      paint();
      ctx.beginPath(); ctx.ellipse(0, -13, 17, 7, 0, 0, Math.PI); ctx.moveTo(17, 0); ctx.ellipse(0, 0, 17, 7, 0, 0, Math.PI); ctx.stroke();
    },
    box() {
      ctx.beginPath(); ctx.moveTo(0, -21); ctx.lineTo(19, -11); ctx.lineTo(19, 11); ctx.lineTo(0, 21); ctx.lineTo(-19, 11); ctx.lineTo(-19, -11); ctx.closePath();
      paint();
      ctx.beginPath(); ctx.moveTo(-19, -11); ctx.lineTo(0, -1); ctx.lineTo(19, -11); ctx.moveTo(0, -1); ctx.lineTo(0, 21); ctx.stroke();
    },
    disk() { for (const y of [11, 0, -11]) { ctx.beginPath(); tile(y); paint(); } },
  };
  function paint() {
    const a = ctx.globalAlpha;
    ctx.globalAlpha = 1; ctx.fillStyle = paper; ctx.fill();
    ctx.globalAlpha = a; ctx.stroke();
  }

  const ease = t => 1 - Math.pow(1 - Math.min(1, Math.max(0, t)), 4);

  function draw(now) {
    const age = still.matches ? 9 : (now - start) / 1000;
    ctx.clearRect(0, 0, W, H);

    const c = card.getBoundingClientRect(), cx = c.left + c.width / 2, cy = title.getBoundingClientRect().top + 24;
    const reach = Math.max(W, H) * .62;
    for (const [x, y] of dots) {
      const d = Math.hypot(x - cx, y - cy), m = Math.hypot(x - mouse.x, y - mouse.y);
      let hot = m < 130 ? (1 - m / 130) * .55 : 0;
      for (const r of ripples) {
        const off = Math.abs(d - r.r);
        if (off < 46) hot += (1 - off / 46) * (1 - r.r / RIPPLE) * .8;
      }
      const base = (light ? .2 : .15) * Math.max(.25, 1 - d / reach);
      ctx.globalAlpha = Math.min(.85, base + hot);
      ctx.fillStyle = hot > .04 ? glow : ink;
      const s = 1.5 + Math.min(1, hot) * 1.3;
      ctx.fillRect(x - s / 2, y - s / 2, s, s);
    }

    nodes.forEach((n, i) => {
      const t = ease((age - .15 - i * .07) / 1.1);
      ctx.strokeStyle = ink; ctx.lineWidth = 1; ctx.globalAlpha = light ? .22 : .17;
      trace(n.path, 0, n.length * t); ctx.stroke();
    });
    for (const p of pulses) {
      const n = nodes[p.i];
      ctx.strokeStyle = glow; ctx.lineCap = "butt"; // pontas redondas se somariam entre os trechos
      for (let s = 0; s < 24; s++) { // a cauda some aos poucos
        const a = p.at - TAIL * (1 - s / 24), b = p.at - TAIL * (1 - (s + 1) / 24);
        if (b <= 0 || a >= n.length) continue;
        ctx.globalAlpha = Math.pow((s + 1) / 24, 2); ctx.lineWidth = 1 + s / 18;
        trace(n.path, Math.max(0, a), Math.min(n.length, b)); ctx.stroke();
      }
      ctx.lineCap = "round";
    }
    for (const n of nodes) {
      n.hot = Math.max(0, (n.hot || 0) - .02);
      ctx.save();
      ctx.translate(n.x, n.y - Math.sin(n.hot * Math.PI) * 4);
      ctx.lineWidth = 1.4; ctx.strokeStyle = n.hot > .05 ? glow : ink;
      ctx.globalAlpha = ease(age / .7) * (light ? .5 : .42) + n.hot * .5;
      icons[n.kind]();
      ctx.restore();
    }
    ctx.globalAlpha = 1;
  }

  function land() {
    ripples.push({ r: 0 });
    if (layer) layer.animate([{ transform: "translateY(0)" }, { transform: "translateY(-3px)", offset: .3 }, { transform: "translateY(.6px)", offset: .7 }, { transform: "translateY(0)" }], { duration: 620, easing: "cubic-bezier(.22,1,.36,1)" });
  }

  function frame(now) {
    const dt = Math.min(.05, (now - last) / 1000);
    last = now;
    if (nodes.length && now > next && now - start > 1300) {
      turn = (turn + (nodes.length > 3 ? [3, 4, 1, 3, 2, 5][turn % 6] : 1)) % nodes.length;
      pulses.push({ i: turn, at: 0 });
      nodes[turn].hot = 1;
      next = now + 1150;
    }
    for (const p of pulses) {
      const end = nodes[p.i].length, before = p.at;
      p.at += SPEED * dt;
      if (before < end && p.at >= end) land();
    }
    pulses = pulses.filter(p => p.at < nodes[p.i].length + TAIL);
    for (const r of ripples) r.r += 300 * dt;
    ripples = ripples.filter(r => r.r < RIPPLE);
    draw(now);
    raf = requestAnimationFrame(frame);
  }

  function run() {
    cancelAnimationFrame(raf);
    colors(); layout();
    if (still.matches) { pulses = []; return draw(0); }
    last = performance.now();
    raf = requestAnimationFrame(frame);
  }

  start = performance.now();
  run();
  new ResizeObserver(run).observe(document.body);
  addEventListener("resize", run);
  addEventListener("scroll", run, { passive: true });
  addEventListener("pointermove", e => { if (e.pointerType === "mouse") { mouse.x = e.clientX; mouse.y = e.clientY; } });
  document.documentElement.addEventListener("pointerleave", () => { mouse.x = mouse.y = -999; });
  still.addEventListener("change", run);
  matchMedia("(prefers-color-scheme: dark)").addEventListener("change", run);
  document.fonts.ready.then(run); // a fonte muda a altura do título
})();
