// The space of the theme "studio": the human is the core in the middle, every work an island around it, and light runs
// along what passes between them. One canvas and one camera serve Home and the page of one work, so going in is a flight.
// Everything drawn comes from set(); nothing here knows a module. The solids are those of forms.js, drawn by its stage
// into a sheet out of sight and set into the space as pictures that always face the eye.
import { stage } from '/static/forms.js';
import { h } from '/static/lib.js';

const { abs, cos, exp, hypot, max, min, sin, sqrt, PI } = Math;
const TAU = PI * 2;
const FLOOR = -0.9; // the height of the ground
const TOP = 2.35; // of the ring over the core
const CELL = 260; // px of the sheet for one solid, with room for its mark
const CELLS = 12;
const NEAR = 620; // px of the one gone into, on a sheet of its own so that it stays sharp
const PIXELS = 4.2e6; // most pixels drawn, however large the screen
const HOME = { yaw: 0.5, pitch: 0.56, dist: 9.4, at: [0, -0.1, 0] };
const FAR = 11;
const clamp = (v, lo, hi) => min(hi, max(lo, v));
const COLORS = ['glow', 'glow2', 'need', 'need-t', 'done', 'wire', 'broke', 'faint', 'head', 'fg', 'scene'];
const BY_STATE = { needs: 'need', done: 'done', limit: 'wire', queued: 'wire', failed: 'broke', stopped: 'faint' };

const curve = (a, b, m) => (t) => [0, 1, 2].map((i) => (1 - t) ** 2 * a[i] + 2 * t * (1 - t) * m[i] + t * t * b[i]);
// seed gives a work its own rhythm, the same after a reload.
const seed = (key) => { let n = 7; for (const c of key) n = (n * 31 + c.charCodeAt(0)) % 9973; return n / 9973; };

// space draws into the parent. open(key) is called for a click on an island, over(key) when the pointer comes to one.
export function space(parent, { reduced = false, open = () => {}, over = () => {} } = {}) {
  const canvas = h('canvas.sp-canvas', { 'aria-hidden': 'true' });
  const sheet = h('canvas.sp-sheet', { 'aria-hidden': 'true' });
  parent.prepend(canvas, sheet);
  const g = canvas.getContext('2d');
  const solids = stage(sheet, { reduced });
  const isles = new Map(); // key: {item, at, to, grow, leaving, crew}
  const gates = new Map(); // sender's key: the same for the modules that send work
  const cam = { ...HOME, at: [...HOME.at] };
  const want = { ...HOME, at: [...HOME.at] };
  const eye = { x: 0.5, y: 0.5 }; // where in the canvas the middle of the look is
  const eyeTo = { ...eye, fit: 300 };
  const pulses = []; // light that runs once, when something really happened
  let C = {};
  let [vw, vh, dpr, raf, last, time, due] = [1, 1, 1, 0, 0, 0, 0];
  let [focused, hot, mouse, drag, moved, paused, dead, calm, warm] = [null, null, [0, 0], null, 0, false, false, true, 0];
  let [cy, sy, cp, sp, lens] = [1, 0, 1, 0, 1];
  const still = () => paused || reduced;

  function colors() {
    const css = getComputedStyle(canvas);
    C = Object.fromEntries(COLORS.map((n) => [n, css.getPropertyValue('--' + n).trim() || '#88ccee']));
    C.font = css.fontFamily;
    C.rem = parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
    lights.clear();
  }
  const tint = (state) => C[BY_STATE[state] ?? 'glow'];

  // --- Eye and light.

  function see(p) {
    const [x, y, z] = [p[0] - cam.at[0], p[1] - cam.at[1], p[2] - cam.at[2]];
    const [a, b] = [x * cy - z * sy, x * sy + z * cy];
    const d = b * cp - y * sp + cam.dist;
    const k = lens / max(0.3, d);
    return { x: vw * eye.x + a * k, y: vh * eye.y - (y * cp + b * sp) * k, k, d };
  }
  const fog = (d) => clamp(1.75 - d / (cam.dist * 1.12), 0.12, 1);
  const lights = new Map();
  function light(color, soft = false) {
    const id = color + soft;
    if (!lights.has(id)) {
      const c = document.createElement('canvas');
      c.width = c.height = 128;
      const x = c.getContext('2d');
      const r = x.createRadialGradient(64, 64, 0, 64, 64, 64);
      if (soft) r.addColorStop(0, color + '44');
      else { r.addColorStop(0, '#ffffff'); r.addColorStop(0.12, color); r.addColorStop(0.4, color + '55'); }
      r.addColorStop(1, color + '00');
      x.fillStyle = r;
      x.fillRect(0, 0, 128, 128);
      lights.set(id, c);
    }
    return lights.get(id);
  }
  let list = [];
  const put = (d, draw, add = true) => list.push([d, draw, add]);
  function line(pts, color, alpha, width = 1) {
    g.strokeStyle = color;
    for (let i = 1; i < pts.length; i++) {
      const [p, q] = [pts[i - 1], pts[i]];
      if (p.d < 0.4 || q.d < 0.4) continue;
      g.globalAlpha = alpha * fog((p.d + q.d) / 2);
      g.lineWidth = max(0.6, width * (p.k + q.k) / 220);
      g.beginPath(); g.moveTo(p.x, p.y); g.lineTo(q.x, q.y); g.stroke();
    }
  }
  function ring(o, r, color, alpha, width, turn = 0, parts = 1, gap = 0) {
    const n = Math.ceil(72 / parts);
    for (let s = 0; s < parts; s++) line(Array.from({ length: n + 1 }, (_, i) => { const t = turn + TAU * (s + (i / n) * (1 - gap)) / parts; return see([o[0] + r * cos(t), o[1], o[2] + r * sin(t)]); }), color, alpha, width);
  }
  function ticks(o, r0, r1, n, color, alpha, turn = 0) {
    for (let i = 0; i < n; i++) { const t = turn + TAU * i / n; line([see([o[0] + r0 * cos(t), o[1], o[2] + r0 * sin(t)]), see([o[0] + r1 * cos(t), o[1], o[2] + r1 * sin(t)])], color, alpha); }
  }
  function dot(p, color, size, alpha) {
    if (p.d < 0.4) return;
    const r = size * p.k;
    g.globalAlpha = alpha * fog(p.d);
    g.drawImage(light(color), p.x - r, p.y - r, 2 * r, 2 * r);
  }
  function haze(p, color, wide, tall, alpha) {
    g.globalAlpha = alpha;
    g.drawImage(light(color, true), p.x - p.k * wide, p.y - p.k * tall, 2 * p.k * wide, 2 * p.k * tall);
  }
  function word(text, x, y, size, color, alpha, weight = 650, align = 'center') {
    g.globalAlpha = alpha;
    g.font = `${weight} ${size}px ${C.font}`;
    g.textAlign = align;
    g.lineJoin = 'round'; g.lineWidth = 4; g.strokeStyle = C.scene;
    g.strokeText(text, x, y);
    g.fillStyle = color;
    g.fillText(text, x, y);
  }
  const short = (text, n) => (text.length > n ? text.slice(0, n - 1).trimEnd() + '…' : text);

  // wire is a line light runs along: alive for what works, broken for what stands.
  function wire(way, color, { on = true, alive = true, n = 2, speed = 0.16, from = 0, thin = 1 }) {
    const pts = Array.from({ length: 23 }, (_, i) => see(way(i / 22)));
    put(pts[11].d + 0.05, () => {
      if (!alive) g.setLineDash([6, 7]);
      line(pts, color, on ? (alive ? 0.5 : 0.3) : 0.08, 1.6 * thin);
      g.setLineDash([]);
      if (!alive || !on) return;
      for (let j = 0; j < n; j++) {
        const t = (time * speed + j / n + from) % 1;
        for (let e = 4; e > 0; e--) dot(see(way(max(0, t - e * 0.02))), color, 0.05 * thin, 0.3 * (1 - e / 5));
        dot(see(way(t)), color, 0.12 * thin, 0.9);
      }
    });
  }

  // --- What is there.

  const put3 = (a, r, y = 0) => [r * cos(a), y, r * sin(a)];
  // place gives each island its angle in the order the works were made, so a new one does not move the others about.
  function place() {
    const here = [...isles.values()].filter((o) => !o.leaving);
    const n = here.length;
    const r = n <= 2 ? 2.5 : n <= 5 ? 2.9 : 3.25;
    ringed = r;
    here.forEach((o, i) => {
      // One of the two of a pair must not hide behind the core.
      o.to = put3((n === 1 ? -0.15 : n === 2 ? i * PI - 0.5 : i * TAU / n + 0.3), r, -0.12);
      o.size = n <= 3 ? 0.68 : n <= 6 ? 0.56 : 0.48;
    });
    const rows = [...gates.values()];
    for (const o of rows) {
      const mine = here.filter((i) => i.item.from === o.key);
      const mid = mine.reduce((s, i) => [s[0] + i.to[0], s[1] + i.to[2]], [0, 0]);
      const a = Math.atan2(mid[1], mid[0]) + (mine.length === 1 ? 0.42 : 0.2);
      o.to = put3(a, 1.62, FLOOR + 0.02);
    }
  }

  // set takes the works: {key, shape, state, steps, title, sub, from, crew, order} and the senders {id: name}.
  // from is '' for the human. crew are the agents that had the work, in order.
  function set(items, senders, { you = '', quiet = false } = {}) {
    const first = !isles.size;
    calm = quiet;
    names.you = you;
    const keys = new Set(items.map((i) => i.key));
    for (const item of items) {
      const o = isles.get(item.key);
      if (!o || o.leaving) {
        isles.set(item.key, { key: item.key, item, at: null, to: null, grow: first || still() ? 1 : 0, leaving: false, seed: seed(item.key) });
        if (!first && !still() && !quiet) pulses.push({ key: item.key, back: false, t: 0, color: item.state });
        continue;
      }
      const was = o.item;
      o.item = item;
      if (still()) continue;
      if (was.state !== item.state) pulses.push({ key: item.key, back: item.state !== 'working', t: 0, color: item.state });
      else if ((was.steps?.done ?? 0) < (item.steps?.done ?? 0) || was.crew.length < item.crew.length) pulses.push({ key: item.key, back: true, t: 0, color: 'done' });
    }
    for (const o of isles.values()) if (!keys.has(o.key)) o.leaving = true;
    const used = new Set(items.map((i) => i.from).filter(Boolean));
    for (const id of used) { if (!gates.has(id)) gates.set(id, { key: id, at: null, to: null, grow: still() ? 1 : 0 }); gates.get(id).name = senders[id] ?? id; }
    for (const id of gates.keys()) if (!used.has(id)) gates.delete(id);
    if (still()) for (const o of [...isles.values()]) if (o.leaving) isles.delete(o.key);
    // In the order they were made; Map keeps the order of the first set, so it is rebuilt.
    const order = new Map(items.map((i, n) => [i.key, i.order ?? n]));
    const sorted = [...isles.values()].sort((a, b) => (order.get(a.key) ?? 0) - (order.get(b.key) ?? 0));
    isles.clear();
    for (const o of sorted) isles.set(o.key, o);
    place();
    draws();
    if (still()) for (const o of [...isles.values(), ...gates.values()]) o.at = [...o.to];
    wake(1500);
  }
  const names = { you: '' };
  let near = null;
  function approach(key) {
    near?.stop();
    near = null;
    if (!key) return;
    const c = h('canvas.sp-sheet.sp-near', { 'aria-hidden': 'true' });
    parent.append(c);
    const one = stage(c, { reduced });
    const at = performance.now();
    near = { key, canvas: c, ready: () => still() || performance.now() - at > 750, stop: () => { one.destroy(); c.remove(); }, pause: one.pause,
      draw: () => { const o = isles.get(key); if (o) one.set([{ key, shape: o.item.shape, state: o.item.state, steps: o.item.steps ?? null, size: 'big', box: { x: NEAR * 0.115, y: NEAR * 0.138, w: NEAR * 0.77, h: NEAR * 0.77 } }]); } };
    if (paused) one.pause(true);
    near.draw();
  }
  function draws() {
    const all = [...isles.values()].filter((o) => !o.leaving || o.cell !== undefined);
    // A solid keeps its cell, else it would be seen flying over the others' cells.
    const free = Array.from({ length: CELLS }, (_, i) => i).filter((i) => !all.some((o) => o.cell === i));
    for (const o of all) o.cell ??= free.shift() ?? 0;
    near?.draw();
    solids.set(all.map((o) => ({ key: o.key, shape: o.item.shape, state: o.item.state, steps: o.item.steps ?? null, size: 'big', box: { x: o.cell * CELL + 30, y: 36, w: 200, h: 200 } })));
  }

  // --- One picture.

  const linked = (o) => (focused ? focused === o.key || hot === o.key : !hot || hot === o.key);
  // Beside the one gone into the others are a far background, and where its words stand they are nearly gone.
  const dim = (o, x) => (linked(o) ? 1 : !focused ? 0.35 : x < vw * (eye.x - 0.2) ? 0.07 : 0.3);
  function ground() {
    for (let i = -10; i <= 10; i++) {
      const a = 0.2 * (1 - abs(i) / 12);
      line(Array.from({ length: 15 }, (_, j) => see([i * 0.7, FLOOR, (j - 7) * 1])), C.glow2, a);
      line(Array.from({ length: 15 }, (_, j) => see([(j - 7) * 1, FLOOR, i * 0.7])), C.glow2, a);
    }
  }
  const dust = Array.from({ length: 90 }, (_, i) => ({ a: i * 2.399, r: ((i * 37) % 100) / 100, y: ((i * 61) % 100) / 100, v: 0.05 + ((i * 17) % 10) / 90, s: ((i * 29) % 10) / 10 }));
  function core() {
    const busy = [...isles.values()].filter((o) => o.item.state === 'working').length;
    const force = calm ? 0.35 : clamp(0.55 + busy * 0.12, 0.55, 1);
    const [low, high] = [[0, FLOOR, 0], [0, TOP, 0]];
    const [a, b] = [see(low), see(high)];
    put(a.d + 1.4, () => {
      haze(a, C.glow, 1.9, 1.1, 0.7 * force);
      ring(low, 0.36, C.glow, 1, 5); ring(low, 0.5, C.glow, 0.7, 2, time * 0.5, 5, 0.25); ring(low, 0.72, C.glow2, 0.95, 8, -time * 0.22, 3, 0.3);
      ring(low, 0.92, C.glow, 0.6, 1.5); ticks(low, 0.96, 1.04, 48, C.glow, 0.45, time * 0.08); ring(low, 1.24, C.glow, 0.35, 2, time * 0.13, 4, 0.18);
    });
    put(b.d - 0.3, () => {
      haze(b, C.glow, 1.5, 0.8, 0.5 * force);
      ring(high, 0.3, C.glow, 0.95, 4); ring(high, 0.46, C.glow2, 0.9, 6, time * 0.24, 3, 0.35); ring(high, 0.66, C.glow, 0.5, 1.5); ticks(high, 0.69, 0.76, 36, C.glow, 0.4, -time * 0.1); ring(high, 0.95, C.glow2, 0.4, 1.5, -time * 0.12, 5, 0.3);
    });
    put(see([0, 0, 0]).d, () => {
      const dx = (b.x - a.x) / (b.y - a.y || 1);
      for (const [w, al] of [[0.34, 0.12], [0.2, 0.2], [0.075, 0.5], [0.024, 0.9]]) {
        const [wa, wb] = [w * a.k, w * b.k];
        const mid = (a.y + b.y) / 2;
        const x = a.x + dx * (mid - a.y);
        const s = g.createLinearGradient(x - max(wa, wb), 0, x + max(wa, wb), 0);
        s.addColorStop(0, C.glow + '00'); s.addColorStop(0.5, C.glow); s.addColorStop(1, C.glow + '00');
        g.fillStyle = s;
        g.globalAlpha = al * force * (1 + sin(time * 3 + w * 20) * 0.08);
        g.beginPath(); g.moveTo(a.x - wa, a.y); g.lineTo(a.x + wa, a.y); g.lineTo(b.x + wb, b.y); g.lineTo(b.x - wb, b.y); g.fill();
      }
    });
    for (const d of dust.slice(0, calm ? 30 : 90)) {
      const t = d.a + time * 0.25;
      const q = see([(0.1 + d.r * 0.55) * cos(t), FLOOR + ((d.y + time * d.v) % 1) * (TOP - FLOOR), (0.1 + d.r * 0.55) * sin(t)]);
      put(q.d, () => dot(q, C.glow, 0.02 + d.s * 0.04, 0.7));
    }
    if (names.you && !focused) notes.push({ d: -1, x: a.x, y: a.y, r: a.k * 0.62, size: clamp(a.k * 0.2, C.rem * 1.15, C.rem * 1.9), title: names.you, sub: '', alpha: 1, fixed: true });
  }
  function disc(o, r, color, alpha, part = 0) {
    const p = [o[0], FLOOR + 0.02, o[2]];
    const q = see(p);
    put(q.d + 0.6, () => {
      g.globalCompositeOperation = 'source-over';
      g.globalAlpha = 0.55 * alpha; g.fillStyle = C.scene;
      g.beginPath();
      for (let i = 0; i <= 36; i++) { const z = see([p[0] + r * cos(TAU * i / 36), p[1], p[2] + r * sin(TAU * i / 36)]); if (i) g.lineTo(z.x, z.y); else g.moveTo(z.x, z.y); }
      g.fill();
      g.globalCompositeOperation = 'lighter';
      haze(q, color, r * 1.5, r * 0.95, 0.75 * alpha);
      ring(p, r, color, 0.9 * alpha, 3);
      if (r > 0.4) { ring(p, r * 0.78, color, 0.45 * alpha, 1.5, time * 0.3, 4, 0.3); ticks(p, r * 1.06, r * 1.13, 30, color, 0.4 * alpha); }
      if (part > 0) ring(p, r * 1.24, C.done, alpha, 8, -PI / 2, 1, 1 - min(1, part));
    });
  }
  let notes = [];
  let taken = []; // where panels stand over the canvas; no name goes there when it has another place
  function isle(o) {
    const { item } = o;
    const [grow, on] = [o.grow, linked(o)];
    const p = [o.at[0], o.at[1] + (still() ? 0 : sin(time * 0.8 + o.seed * 9) * 0.05) - (1 - grow) * 0.5, o.at[2]];
    o.now = p;
    const color = tint(item.state);
    const q = see(p);
    const alpha = grow * dim(o, q.x);
    disc(p, o.size * 1.28 * (0.6 + 0.4 * grow), color, alpha, item.steps?.total ? item.steps.done / item.steps.total : 0);
    const [foot, head] = [see([p[0], FLOOR, p[2]]), see([p[0], item.state === 'needs' ? 2.4 : 0.55, p[2]])];
    put(foot.d + 0.2, () => {
      const s = g.createLinearGradient(0, foot.y, 0, head.y);
      s.addColorStop(0, color); s.addColorStop(1, color + '00');
      g.fillStyle = s;
      g.globalAlpha = alpha * (item.state === 'needs' ? 0.46 + 0.12 * sin(time * 2.5) : 0.15);
      const [w, v] = [foot.k * o.size * 0.95, head.k * o.size * 0.95];
      g.beginPath(); g.ellipse(foot.x, foot.y, w, w * abs(sp), 0, 0, PI); g.lineTo(head.x - v, head.y); g.lineTo(head.x + v, head.y); g.fill();
    });
    const r = o.size * q.k * (0.7 + 0.3 * grow);
    o.hit = [q.x, q.y, r, q.d, foot.x, foot.y];
    put(q.d, () => {
      dot(q, color, o.size * 1.7, (on ? 0.3 : 0.08 * alpha) + (hot === o.key ? 0.2 : 0));
      g.globalCompositeOperation = 'source-over';
      g.globalAlpha = alpha * min(1, fog(q.d) + 0.35);
      const [s, u] = [sheet.width / max(1, sheet.clientWidth), r / 100];
      if (near?.key === o.key && near.ready() && near.canvas.width) g.drawImage(near.canvas, q.x - 130 * u, q.y - 136 * u, CELL * u, CELL * u);
      else if (sheet.width && q.d > 0.4) g.drawImage(sheet, o.cell * CELL * s, 0, CELL * s, CELL * s, q.x - 130 * u, q.y - 136 * u, CELL * u, CELL * u);
      g.globalCompositeOperation = 'lighter';
    });
    if (!focused || (hot === o.key && focused !== o.key)) notes.push({ d: q.d, x: q.x, y: q.y, r, size: clamp(q.k * 0.155, C.rem * 0.98, C.rem * 1.35), title: short(item.title, 34), sub: short(item.sub ?? '', 40), state: item.state, alpha: grow * (on ? 1 : 0.25) * min(1, fog(q.d) + 0.5) });
    crew(o, alpha, on);
  }
  // crew are small plates around an island: the agents that had this work, with light running from one to the next.
  function crew(o, alpha, on) {
    const team = o.item.crew;
    if (team.length < 2) return;
    const out = Math.atan2(o.at[2], o.at[0]);
    const spots = team.map((_, i) => { const a = out + (i - (team.length - 1) / 2) * min(0.85, 2.6 / team.length); const r = o.size * 2.05; return [o.at[0] + r * cos(a), FLOOR + 0.02, o.at[2] + r * sin(a)]; });
    team.forEach((who, i) => {
      const p = spots[i];
      const live = i === team.length - 1 && o.item.state === 'working';
      const color = live ? C.glow : i === team.length - 1 ? tint(o.item.state) : C.done;
      disc(p, 0.2, color, alpha);
      const q = see([p[0], FLOOR + 0.1, p[2]]);
      put(q.d, () => dot(q, color, live ? 0.2 : 0.13, 0.85 * alpha));
      notes.push({ d: q.d + 20, x: q.x, y: q.y, r: q.k * 0.16, size: clamp(q.k * 0.11, C.rem * 0.88, C.rem * 1.1), title: short(who, 18), sub: '', alpha: alpha * 0.9, small: true });
      if (i) { const from = spots[i - 1]; wire(curve([from[0], from[1] + 0.1, from[2]], [p[0], p[1] + 0.1, p[2]], [(from[0] + p[0]) / 2, 0.15, (from[2] + p[2]) / 2]), color, { on, alive: live, n: 2, speed: 0.4, from: i * 0.2, thin: 0.8 }); }
    });
  }
  const source = (o) => { const s = gates.get(o.item.from); return s?.at ? [s.at[0], FLOOR + 0.12, s.at[2]] : [o.now[0] * 0.3, -0.6, o.now[2] * 0.3]; };
  const arch = (a, b) => [(a[0] + b[0]) * 0.52, 0.55 + hypot(a[0] - b[0], a[2] - b[2]) * 0.22, (a[2] + b[2]) * 0.52];
  function links() {
    for (const o of isles.values()) {
      if (o.item.plain) continue;
      const [a, b, state] = [source(o), o.now, o.item.state];
      const back = ['needs', 'done', 'failed', 'stopped'].includes(state);
      const way = curve(a, b, arch(a, b));
      wire(back ? (t) => way(1 - t) : way, tint(state), { on: linked(o) && (!focused || o.key === focused), alive: ['working', 'needs'].includes(state), n: state === 'needs' ? 1 : 2, from: o.seed });
    }
    for (const s of gates.values()) {
      const q = see([s.at[0], FLOOR + 0.1, s.at[2]]);
      const alpha = focused && isles.get(focused)?.item.from !== s.key ? 0.12 : 0.9;
      disc(s.at, 0.26 * s.grow, C.glow2, alpha);
      put(q.d, () => dot(q, C.glow, 0.2, alpha));
      if (!focused) notes.push({ d: q.d + 10, x: q.x, y: q.y, r: q.k * 0.2, size: clamp(q.k * 0.12, C.rem * 0.92, C.rem * 1.15), title: s.name, sub: '', alpha: 0.95, small: true });
    }
    for (const p of pulses) {
      const o = isles.get(p.key);
      if (!o?.now) continue;
      const a = source(o);
      const way = curve(a, o.now, arch(a, o.now));
      const t = p.back ? 1 - p.t : p.t;
      const color = tint(p.color);
      const q = see(way(clamp(t, 0, 1)));
      put(q.d - 0.2, () => {
        for (let e = 9; e > 0; e--) { const u = p.back ? min(1, t + e * 0.03) : max(0, t - e * 0.03); dot(see(way(u)), color, 0.14 * (1 - e / 11), 0.5 * (1 - e / 10)); }
        dot(q, color, 0.42, 1);
        if (p.t > 0.75) { const end = p.back ? [0, FLOOR, 0] : [o.now[0], FLOOR, o.now[2]]; const u = (p.t - 0.75) / 0.25; ring(end, 0.4 + u * 1.3, color, (1 - u) * 0.9, 4); }
      });
    }
  }
  // Words come last, the nearest first. A name looks for a free place around its solid, then says less, and in the end
  // stays out: the panels list every work anyway, and names on top of each other say nothing.
  function words() {
    const used = [...taken];
    notes.sort((a, b) => a.d - b.d);
    for (const n of notes) {
      const { x, y, r, size: s } = n;
      for (const [title, sub] of n.small || n.fixed ? [[n.title, '']] : [[n.title, n.sub], [n.title, ''], [short(n.title, 17), '']]) {
        g.font = `750 ${s}px ${C.font}`;
        const w = max(g.measureText(title).width, sub ? g.measureText(sub).width * 0.8 : 0) + 14;
        const tall = s * (sub ? 2.4 : 1.3);
        // Pushed aside by a panel or the edge, but only as far as the name still stands at its own solid.
        const stand = (v) => {
          let u = clamp(x, 4 + w / 2, vw - 4 - w / 2);
          for (const q of taken) if (v < q[3] && v + tall > q[1] && u - w / 2 < q[2] && u + w / 2 > q[0]) u = x < (q[0] + q[2]) / 2 ? q[0] - 2 - w / 2 : q[2] + 2 + w / 2;
          return [u, v];
        };
        const spots = [stand(y + r * 1.04), stand(y + r * 1.04 + s * 1.3), stand(y - r * 1.12 - tall)].filter(([u]) => abs(u - x) < w / 2 + r * 0.5);
        const free = spots.find(([u, v]) => u - w / 2 > 4 && u + w / 2 < vw - 4 && !used.some((q) => u - w / 2 < q[2] && u + w / 2 > q[0] && v < q[3] && v + tall > q[1]));
        if (!free) continue;
        const [u, v] = free;
        used.push([u - w / 2, v, u + w / 2, v + tall]);
        word(title, u, v + s * 0.95, s, C.head, n.alpha, n.small ? 620 : 750);
        if (sub) word(sub, u, v + s * 2.05, max(C.rem * 0.9, s * 0.82), n.state === 'needs' ? C['need-t'] : n.state === 'failed' ? C.broke : C.fg, n.alpha * 0.95, 550);
        break;
      }
    }
  }

  function paint() {
    [cy, sy, cp, sp] = [cos(cam.yaw), sin(cam.yaw), cos(cam.pitch), sin(cam.pitch)];
    lens = min(vh * 1.08, vw * 0.74);
    g.setTransform(dpr, 0, 0, dpr, 0, 0);
    g.globalCompositeOperation = 'source-over'; g.globalAlpha = 1;
    g.fillStyle = C.scene; g.fillRect(0, 0, vw, vh);
    const back = g.createRadialGradient(vw * eye.x, vh * eye.y, 0, vw * eye.x, vh * eye.y, max(vw, vh) * 0.62);
    back.addColorStop(0, C.glow2 + '38'); back.addColorStop(1, C.glow2 + '00');
    g.fillStyle = back; g.fillRect(0, 0, vw, vh);
    list = []; notes = [];
    put(98, ground);
    core();
    for (const o of isles.values()) isle(o);
    links();
    list.sort((a, b) => b[0] - a[0]);
    g.globalCompositeOperation = 'lighter';
    for (const [, draw] of list) draw();
    g.globalCompositeOperation = 'source-over';
    words();
    g.globalAlpha = 1;
  }

  // --- Time.

  // On Home the look stands as far as it takes to have all islands between the panels.
  const room = () => clamp((ringed + 0.8) * lens / max(120, min(eyeTo.fit / 2, vh * 0.41)) / HOME.dist, 0.8, 2.2);
  let ringed = 2.9;
  function step(dt) {
    const e = still() ? 1 : 1 - exp(-dt * 3.4);
    let far = 0;
    const go = (from, to, k = e) => { far = max(far, abs(to - from)); return from + (to - from) * k; };
    const o = focused && isles.get(focused);
    const aim = o?.at ? [o.at[0], o.at[1] + 0.02, o.at[2]] : want.at;
    cam.yaw = go(cam.yaw, want.yaw + (still() || drag ? 0 : mouse[0] * 0.14));
    cam.pitch = go(cam.pitch, want.pitch + (still() || drag ? 0 : mouse[1] * 0.07));
    cam.dist = go(cam.dist, o ? clamp(o.size * lens / max(60, eyeTo.fit * 0.36), 1.9, 6) : want.dist * room());
    cam.at = cam.at.map((v, i) => go(v, aim[i]));
    for (const k of ['x', 'y']) eye[k] = go(eye[k], eyeTo[k]);
    for (const i of [...isles.values(), ...gates.values()]) {
      i.at = i.at && i.to ? i.at.map((v, n) => go(v, i.to[n])) : [...(i.to ?? [0, 0, 0])];
      i.grow = go(i.grow, i.leaving ? 0 : 1);
      if (i.leaving && i.grow < 0.03) { isles.delete(i.key); place(); draws(); }
    }
    for (let i = pulses.length; i--;) { pulses[i].t += dt / 1.5; if (pulses[i].t >= 1) pulses.splice(i, 1); }
    return far > 0.002 || pulses.length > 0;
  }
  function frame() {
    raf = 0;
    if (dead) return;
    const now = performance.now();
    const lively = now < warm || Boolean(drag);
    // Beside a program one works in, 15 pictures a second are enough; at rest 30.
    const gap = !document.hasFocus() ? 1000 / 15 : lively ? 1000 / 60 : 1000 / 30;
    if (!still() && now < due - 1.5) { raf = requestAnimationFrame(frame); return; }
    due = max(due + gap, now);
    const dt = min(0.07, (now - last) / 1000 || 0.016);
    last = now;
    if (!still()) time += dt;
    if (step(dt)) warm = max(warm, now + 200);
    paint();
    if (!still() && !document.hidden) raf = requestAnimationFrame(frame);
  }
  function wake(ms = 400) {
    if (dead || canvas.hidden) return;
    warm = max(warm, performance.now() + ms);
    if (still()) { step(1); paint(); } else if (!raf && !document.hidden) { due = 0; last = performance.now(); raf = requestAnimationFrame(frame); }
  }

  function fit() {
    vw = canvas.clientWidth; vh = canvas.clientHeight;
    if (!vw || !vh) return;
    dpr = min(2, globalThis.devicePixelRatio || 1, sqrt(PIXELS / (vw * vh)));
    const [w, t] = [Math.round(vw * dpr), Math.round(vh * dpr)];
    if (canvas.width !== w || canvas.height !== t) { canvas.width = w; canvas.height = t; }
    wake();
  }
  const sized = new ResizeObserver(() => requestAnimationFrame(() => { if (!dead) fit(); }));

  // --- The hand.

  const find = (e) => {
    const b = canvas.getBoundingClientRect();
    const [x, y] = [e.clientX - b.left, e.clientY - b.top];
    return [...isles.values()].filter((o) => o.hit && !o.leaving && (hypot(x - o.hit[0], y - o.hit[1]) < max(26, o.hit[2] * 1.05) || hypot(x - o.hit[4], (y - o.hit[5]) * 1.7) < o.hit[2] * 1.3)).sort((a, b2) => a.hit[3] - b2.hit[3])[0]?.key ?? null;
  };
  const point = (key) => { if (hot !== key) { hot = key; canvas.classList.toggle('sp-over', Boolean(key) && key !== focused); over(key); wake(); } };
  canvas.addEventListener('pointerdown', (e) => { if (e.button) return; drag = [e.clientX, e.clientY]; moved = 0; canvas.setPointerCapture(e.pointerId); });
  canvas.addEventListener('pointermove', (e) => {
    if (drag) {
      const [dx, dy] = [e.clientX - drag[0], e.clientY - drag[1]];
      moved += abs(dx) + abs(dy);
      if (moved > 5) { want.yaw -= dx * 0.006; want.pitch = clamp(want.pitch + dy * 0.004, 0.08, 1.2); }
      drag = [e.clientX, e.clientY];
      wake();
    } else point(find(e));
  });
  const drop = (e) => { if (drag && moved < 6 && e.type === 'pointerup') { const key = find(e); if (key && key !== focused) open(key); } drag = null; };
  canvas.addEventListener('pointerup', drop);
  canvas.addEventListener('pointercancel', drop);
  canvas.addEventListener('pointerleave', () => point(null));
  // The wheel comes nearer and goes away; when it cannot any more, the page scrolls as usual.
  canvas.addEventListener('wheel', (e) => {
    if (focused || e.ctrlKey || scrollable(canvas) > 2) return;
    const to = clamp(want.dist * (1 + e.deltaY * 0.0009), 5, FAR);
    if (abs(to - want.dist) < 0.01) return;
    e.preventDefault();
    want.dist = to;
    wake(700);
  }, { passive: false });
  const scrollable = (el) => { for (let p = el.parentElement; p; p = p.parentElement) if (p.scrollTop > 0) return p.scrollTop; return 0; };
  const move = (e) => { mouse = [e.clientX / innerWidth * 2 - 1, e.clientY / innerHeight * 2 - 1]; if (!still()) warm = max(warm, performance.now() + 300); };
  const shown = () => wake();
  document.addEventListener('pointermove', move, { passive: true });
  document.addEventListener('visibilitychange', shown);
  addEventListener('focus', shown);

  colors();
  sized.observe(canvas);
  requestAnimationFrame(() => { if (!dead) { colors(); fit(); } });

  return {
    set,
    avoid(boxes) { taken = boxes; },
    hover: (key) => { hot = isles.has(key) ? key : null; wake(); },
    has: (key) => isles.has(key),
    // focus flies to one island, or back above all; box is the place on the canvas, as parts of it, the look aims at.
    focus(key, box = { x: 0.5, y: 0.5, fit: 300 }) {
      const back = focused && !key;
      focused = key || null;
      hot = null;
      Object.assign(eyeTo, box);
      if (!key) want.dist = HOME.dist;
      approach(key);
      want.pitch = key ? 0.36 : HOME.pitch;
      const o = key && isles.get(key);
      // One looks at an island from outside, with the core behind it.
      if (o?.to) { const a = Math.atan2(o.to[2], o.to[0]); const to = -(a + PI / 2) + 0.5; want.yaw = to + Math.round((cam.yaw - to) / TAU) * TAU; } else if (back) want.yaw = HOME.yaw + Math.round((cam.yaw - HOME.yaw) / TAU) * TAU;
      wake(1800);
    },
    aim(box) { if (['x', 'y', 'fit'].some((k) => abs(eyeTo[k] - box[k]) > 0.004)) { Object.assign(eyeTo, box); wake(900); } },
    jump() { cam.at = [...(isles.get(focused)?.to ?? want.at)]; for (const k of ['yaw', 'pitch', 'dist']) cam[k] = want[k]; Object.assign(eye, { x: eyeTo.x, y: eyeTo.y }); wake(); },
    pause(on) { paused = Boolean(on); solids.pause(on); near?.pause(on); if (paused) { pulses.length = 0; for (const o of [...isles.values()]) if (o.leaving) isles.delete(o.key); place(); draws(); } wake(); },
    show(on) { canvas.hidden = !on; if (on) { colors(); fit(); } else if (raf) { cancelAnimationFrame(raf); raf = 0; } },
    destroy() {
      dead = true;
      if (raf) cancelAnimationFrame(raf);
      sized.disconnect();
      document.removeEventListener('pointermove', move);
      document.removeEventListener('visibilitychange', shown);
      removeEventListener('focus', shown);
      solids.destroy();
      near?.stop();
      canvas.remove(); sheet.remove();
    },
  };
}
