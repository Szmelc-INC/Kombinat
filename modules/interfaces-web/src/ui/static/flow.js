// The work as nodes on wires: map() draws every work from who sent it to what came out, path() the way of one
// work and its time. Both keep their nodes by key and move them, so a new answer never rebuilds the page.
// A solid is always drawn by forms.js; this file draws wires, plates and strips.
import { h, s } from '/static/lib.js';
import { icon } from '/static/icons.js';
import { mini } from '/static/forms.js';

const RANK = { needs: 0, failed: 1, working: 2, limit: 3, queued: 4, stopped: 5, done: 6 };
const ENDED = ['done', 'failed', 'stopped'];
const HEIGHT = { full: 126, mid: 72, mini: 40 };
const GAP = { full: 22, mid: 11, mini: 7 };
const GROUP = 16; // between the works of two senders
const HEAD = 52; // the row of column names
const UNITS = 1290; // the width the columns are designed for
const TIGHT = 980; // px under which consent and result share one column
const MINUTE = 60000;
// What gets smaller first when the works do not fit in the window; what needs the human goes last.
const SHRINK = [['done', 'mid'], ['stopped', 'mid'], ['queued', 'mid'], ['limit', 'mid'], ['done', 'mini'], ['stopped', 'mini'], ['queued', 'mini'],
  ['working', 'mid'], ['failed', 'mid'], ['needs', 'mid'], ['limit', 'mini'], ['working', 'mini'], ['failed', 'mini']];

// The mark of a state is a shape; the word always stands next to it.
const MARKS = {
  working: 'M8 2a6 6 0 1 0 .01 0z', needs: 'M8 .5 15.500 8 8 15.500.5 8z', stopped: 'M3 3h10v10H3z',
  queued: 'M8 2.500a5.500 5.500 0 1 0 .01 0z', done: 'M2 8.500 6 12.500 14 3.500', failed: 'M3 3l10 10M13 3 3 13', limit: 'M3 2h10L3 14h10z',
};
const mark = (state) => s('svg', { class: 'st-flow-mark', viewBox: '0 0 16 16', 'aria-hidden': 'true', 'data-full': ['working', 'needs', 'stopped'].includes(state) },
  s('path', { d: MARKS[state] ?? MARKS.queued }));
const arrow = () => s('svg', { class: 'st-flow-arrow', viewBox: '0 0 24 24', 'aria-hidden': 'true' }, s('path', { d: 'M4 12h15M13 6l6 6-6 6' }));

// --- Time.

const two = (n) => String(n).padStart(2, '0');
const hour = (d) => `${two(d.getHours())}:${two(d.getMinutes())}`;
const day = (d) => `${d.getDate()}.${two(d.getMonth() + 1)}`;
// clock is the hour, with the day only when that is not today.
function clock(at) {
  if (!at) return '';
  const d = new Date(at);
  return d.toDateString() === new Date().toDateString() ? hour(d) : `${day(d)} ${hour(d)}`;
}
function span(from, to, t) {
  if (!from || !to) return '';
  const n = Math.max(0, Math.floor((to - from) / MINUTE));
  if (n < 1) return t('studio.flow.moment');
  if (n < 60) return t('studio.flow.min', { n });
  if (n < 1440) return t('studio.flow.hours', { h: Math.floor(n / 60), m: n % 60 });
  return t('studio.flow.days', { d: Math.floor(n / 1440), h: Math.floor((n % 1440) / 60) });
}

// --- Words of a work.

const asksConsent = (w) => w.state === 'needs' && w.ask?.kind === 'approval';
// A work or an attempt that got its stamp: before it the state is needs, and a refusal ends as stopped.
const agreed = (w) => Boolean(w.approval) && !['needs', 'stopped'].includes(w.state);
const stateWord = (w, t) => (w.state === 'limit' && w.until ? t('studio.flow.until', { at: clock(w.until) }) : t(w.paused ? 'studio.flow.paused' : 'studio.state.' + w.state));
const titleWord = (w, t) => w.title || t('studio.flow.untitled');
function whoWord(w, t) {
  if (w.shape === 'talk') return [t('studio.flow.talk'), w.who].filter(Boolean).join(' · ');
  if (w.shape === 'flow') return w.who;
  return w.who || t(w.shape === 'assistant' ? 'studio.from.assistant' : 'studio.flow.noagent');
}
const timeWord = (w, t) => {
  if (w.end) return [w.start ?? w.created, w.end].filter(Boolean).map(clock).join('–');
  if (w.start) return t('studio.flow.since', { at: clock(w.start) });
  return w.created ? t('studio.flow.sent', { at: clock(w.created) }) : '';
};
// A failure the human has opened already stands with the ended works, not with the news.
const weight = (w) => (w.state === 'failed' && w.seen ? 'stopped' : w.state);
const sender = (o, t, name) => (o.kind === 'module' && o.name ? name(o.name) : t('studio.from.' + o.kind));
const senderKey = (o) => (o.kind === 'module' ? 'module:' + o.name : o.kind);
const ICONS = { assistant: 'assistant', dispatcher: 'tasks', schedule: 'schedule', workflow: 'workflows' };

// --- Drawing.

// sign makes the canvas of a solid; ink fills it once it stands in the page and has a size.
function sign(item, px) {
  const c = h('canvas.st-flow-sign', { 'aria-hidden': 'true' });
  const dots = Math.round(px * (devicePixelRatio || 1));
  c.width = dots;
  c.height = dots;
  c.style.width = c.style.height = px + 'px';
  c.ink = () => mini(c, { key: item.key, shape: item.shape, state: item.state, steps: item.steps ?? null, size: 'small', box: { x: 0, y: 0, w: px, h: px } });
  return c;
}
const ink = (root) => { for (const c of root.querySelectorAll('canvas.st-flow-sign')) { c.ink?.(); c.ink = null; } };
// The human is the one solid of the scene that could be built.
const senderSign = (o, px) => (o.kind === 'human' ? sign({ key: 'human', shape: 'human', state: 'working' }, px) : icon(ICONS[o.kind] ?? o.name));

// At rest a node lies on whole pixels: between them its edges blur and leave crumbs after a repaint.
const even = (n) => 2 * Math.round(n / 2);

const bend = (x1, y1, x2, y2) => `M${x1} ${y1}C${x1 + (x2 - x1) * 0.55} ${y1} ${x2 - (x2 - x1) * 0.55} ${y2} ${x2} ${y2}`;
const wire = (x1, x2, y) => `M${x1} ${y}H${x2}`;
// A failure is a wire that broke, with a cross in the gap: red is only for what waits for the human.
const broken = (x1, x2, y) => {
  const m = (x1 + x2) / 2;
  return `M${x1} ${y}H${m - 11}M${m + 11} ${y}H${x2}M${m - 5} ${y - 5}l10 10m0-10l-10 10`;
};
const layer = (over) => s('svg', { class: 'st-flow-wires' + (over ? ' st-flow-over' : ''), 'aria-hidden': 'true' });
const put = (el, x, y, o = 1, scale = 1) => {
  el.style.transform = `translate(${x.toFixed(2)}px,${y.toFixed(2)}px)` + (scale === 1 ? '' : ` scale(${scale.toFixed(3)})`);
  el.style.opacity = o;
};
const pin = (dot, x, y, o = 1) => {
  dot.setAttribute('cx', x);
  dot.setAttribute('cy', y);
  dot.style.opacity = o;
};
const set = (el, name, value) => { if (el.getAttribute(name) !== value) el.setAttribute(name, value); };
const same = (a, b) => a && b && Object.keys(b).every((k) => Math.abs((a[k] ?? 0) - b[k]) < 0.3);

// --- Motion.

const wish = matchMedia('(prefers-reduced-motion: reduce)');

// motion is one clock for a whole view: nodes and wires are drawn from the same positions, so a wire never
// leaves its node. draw() paints the positions, rest() runs when everything has arrived.
function motion(root, draw, rest) {
  let raf = 0;
  let last = 0;
  let paused = false;
  const moving = new Set();
  const still = () => paused || wish.matches;
  const ask = () => { if (!raf) raf = requestAnimationFrame(frame); };
  function step(now) {
    for (const o of moving) {
      const p = o.ms ? Math.max(0, Math.min(1, (now - o.at) / o.ms)) : 1;
      const e = 1 - (1 - p) ** 4;
      for (const k in o.to) o.cur[k] = o.from[k] + (o.to[k] - o.from[k]) * e;
      if (p === 1) {
        moving.delete(o);
        if (o.leaving) o.kill();
      }
    }
    draw();
    if (!moving.size) rest();
  }
  function frame(now) {
    raf = 0;
    // A fast monitor asks four times more often than the eye needs.
    if (now - last < 14) return ask();
    last = now;
    step(performance.now());
    if (moving.size) ask();
  }
  const quiet = () => {
    root.classList.toggle('st-flow-still', still());
    if (still()) for (const o of moving) o.ms = 0;
    rest(true);
  };
  const hide = () => {
    root.classList.toggle('st-flow-hidden', document.hidden);
    for (const a of root.getAnimations({ subtree: true })) if (a.effect?.getTiming().iterations === Infinity) document.hidden ? a.pause() : a.play();
  };
  wish.addEventListener('change', quiet);
  document.addEventListener('visibilitychange', hide);
  root.classList.toggle('st-flow-still', still());
  return {
    still,
    // go sends o to new positions from where it is now, also in the middle of another move.
    go(o, to, { delay = 0, time = 640 } = {}) {
      if (same(o.to, to)) return;
      Object.assign(o, { from: { ...o.cur }, to, at: performance.now() + delay, ms: still() ? 0 : time });
      moving.add(o);
    },
    // jump puts everything in its place at once: the page was resized or is about to be photographed.
    jump() { for (const o of moving) o.ms = 0; step(performance.now()); },
    start() { draw(); if (moving.size) ask(); else rest(); },
    busy: () => moving.size > 0,
    play(el, frames, time, more = {}) {
      return !el || still() ? null : el.animate(frames, { duration: time, easing: 'cubic-bezier(.2,.8,.2,1)', fill: 'backwards', ...more });
    },
    pause(on) { paused = Boolean(on); quiet(); },
    stop() {
      cancelAnimationFrame(raf);
      moving.clear();
      wish.removeEventListener('change', quiet);
      document.removeEventListener('visibilitychange', hide);
    },
  };
}

// stream lets light run along the paths of o to an agent that really works. The way is measured once, then
// the browser's compositor moves the light and the page has nothing to count.
function stream(o, paths, on, host, before) {
  const sig = on ? paths.map((p) => p.getAttribute('d')).join() : '';
  if ((o.stream ?? '') === sig) return;
  for (const b of o.beads ?? []) b.remove();
  o.beads = [];
  o.stream = sig;
  if (!on) return;
  const lens = paths.map((p) => p.getTotalLength());
  const all = lens.reduce((a, b) => a + b, 0);
  if (all < 12) return;
  const at = (l) => {
    let i = 0;
    while (i < paths.length - 1 && l > lens[i]) l -= lens[i++];
    return paths[i].getPointAtLength(l);
  };
  const frames = [...Array(33)].map((_, i) => {
    const l = (all * i) / 32;
    const p = at(l);
    const q = at(Math.max(0, l - 3));
    return { transform: `translate(${p.x.toFixed(1)}px,${p.y.toFixed(1)}px) rotate(${(l > 3 ? Math.atan2(p.y - q.y, p.x - q.x) : 0).toFixed(3)}rad)`, opacity: i % 32 ? 1 : 0 };
  });
  const many = Math.max(1, Math.round(all / 230));
  const time = Math.max(900, (all / 105) * 1000);
  o.beads = [...Array(many)].map((_, i) => {
    const b = h('i.st-flow-bead', { 'aria-hidden': 'true' });
    host.insertBefore(b, before);
    const a = b.animate(frames, { duration: time, iterations: Infinity, delay: (-time * i) / many });
    if (document.hidden) a.pause();
    return b;
  });
}

// askPlate is the only red surface of the view: it leads to the decision itself.
function askPlate(w, t, size) {
  const many = w.asks.reduce((n, a) => n + a.n, 0);
  const note = many > 1 ? t('studio.flow.many', { n: many }) : w.since ? t('studio.flow.waits', { at: clock(w.since) }) : t('studio.state.needs');
  const verb = t('studio.ask.' + w.ask.verb);
  const cut = verb.lastIndexOf(' ') + 1; // the arrow stays with the last word
  return h('a.st-flow-node.st-flow-ask', { href: w.ask.href, 'data-size': size, 'aria-label': `${verb}: ${titleWord(w, t)}. ${note}` }, h('small', {}, note), h('b', {}, verb.slice(0, cut), h('span', {}, verb.slice(cut), arrow())));
}
const opening = (motionOf, plate, delay) => motionOf.play(plate,
  [{ clipPath: 'inset(48% 100% 48% 0)' }, { clipPath: 'inset(48% 0 48% 0)', offset: 0.42 }, { clipPath: 'inset(0 0 0 0)' }], 780, { delay, easing: 'cubic-bezier(.6,0,.15,1)' });
function drawMark(motionOf, el, delay) {
  const p = el.querySelector('.st-flow-mark path');
  if (!p || motionOf.still()) return;
  const n = p.getTotalLength();
  motionOf.play(p, [{ strokeDasharray: n, strokeDashoffset: n }, { strokeDasharray: n, strokeDashoffset: 0 }], 420, { delay });
}

// --- The map.

// Every work has its own row and a sender owns a block of rows. The wires leave in the order of the rows, so they never cross.
function layout(works, W, room) {
  const by = new Map();
  for (const w of works) {
    const key = senderKey(w.origin);
    if (!by.has(key)) by.set(key, { key, origin: w.origin, list: [] });
    by.get(key).list.push({ w });
  }
  const groups = [...by.values()];
  const rank = (r) => RANK[weight(r.w)];
  for (const g of groups) g.list.sort((a, b) => rank(a) - rank(b) || (b.w.since ?? 0) - (a.w.since ?? 0));
  groups.sort((a, b) => rank(a.list[0]) - rank(b.list[0]));

  const size = Object.fromEntries(Object.keys(RANK).map((k) => [k, 'full']));
  const total = () => groups.reduce((n, g) => n + g.list.reduce((m, r) => m + HEIGHT[size[weight(r.w)]] + GAP[size[weight(r.w)]], 0), GROUP * (groups.length - 1));
  let k = Math.max(0.92, Math.min(1.42, W / UNITS));
  for (const [state, to] of SHRINK) {
    if (total() * k <= room) break;
    size[state] = to;
  }
  // Give back the enlargement before the page has to scroll.
  if (total() * k > room) k = Math.max(Math.min(k, 0.92), Math.min(k, room / total()));

  const tight = W < TIGHT;
  const X = {};
  if (tight) {
    X.src = { x: 14, w: 116 };
    X.agent = { x: 166, w: Math.max(200, W - 166 - 14 - 30 - 142) };
    X.gate = { x: X.agent.x, w: 0 };
    X.res = { x: X.agent.x + X.agent.w + 30, w: 142 };
  } else {
    const pad = W < 1150 ? 20 : 32;
    const u = Math.min(W - 2 * pad, 2270) / UNITS;
    let x = pad;
    for (const [name, w, gap] of [['src', 198, 84], ['gate', 206, 44], ['agent', 476, 54], ['res', 228, 0]]) {
      X[name] = { x: Math.round(x), w: Math.round(w * u) };
      x += (w + gap) * u;
    }
  }
  const air = Math.min(Math.max(0, room - total() * k) / (works.length + groups.length), 30 * k);
  let y = HEAD;
  for (const g of groups) {
    for (const r of g.list) {
      r.size = size[weight(r.w)];
      r.h = even(HEIGHT[r.size] * k);
      r.y = Math.round(y + r.h / 2);
      y += r.h + GAP[r.size] * k + air;
    }
    const [a, b] = [g.list[0], g.list.at(-1)];
    g.y = Math.round((a.y + b.y) / 2);
    g.h = even(Math.max(56 * k, Math.min(64 * k, b.y + b.h / 2 - a.y + a.h / 2)));
    y += GROUP * k + air;
  }
  return { groups, X, k, tight, height: y - GROUP * k - air + 6 };
}

// map draws all works in root. open(work, node) is called for a plain click on a work, node being the element it
// can grow from; without it, and for a click with a modifier, the link of the work is followed.
// name turns the id of a module into its title.
export function map(root, works, { open, t, name = (id) => id }) {
  const senders = new Map();
  const rows = new Map();
  const net = layer(false);
  const over = layer(true);
  const list = h('ol', { 'aria-label': t('studio.flow.list') });
  const box = h('div.st-flow-map', {});
  const names = ['src', 'gate', 'agent', 'res'].map((n) => [n, h('div.st-flow-lane', { 'aria-hidden': 'true' })]);
  const empty = h('p.st-flow-empty', {}, t('studio.flow.empty'));
  box.append(...names.map(([, el]) => el), net, list, over, empty);
  root.replaceChildren(box);
  let L = null;
  let now = works;
  let first = true;
  let deaf = false; // focus moved by the program lights nothing
  let spotting = 0;
  let late = 0;

  const M = motion(box, place, (again) => {
    box.classList.remove('st-flow-moving');
    if (again || !M.busy()) for (const r of rows.values()) stream(r, [r.p1, r.p2], r.w.state === 'working' && !r.leaving && !M.still(), box, list);
  });

  function place() {
    if (!L) return;
    const { X, k } = L;
    const from = X.src.x + X.src.w;
    for (const g of senders.values()) {
      const c = g.cur;
      put(g.el, X.src.x + c.dx, c.y - c.h / 2, c.o);
      g.el.style.height = c.h + 'px';
      pin(g.dot, from + c.dx, c.y, c.o);
    }
    for (const r of rows.values()) {
      const c = r.cur;
      const { y } = c;
      const ax = X.agent.x + c.dx;
      const ae = ax + X.agent.w * c.s;
      const gx = Math.min(X.gate.x, ax);
      const ge = r.gate ? Math.min(X.gate.x + X.gate.w, ax) : gx;
      r.node.style.height = c.h + 'px';
      put(r.node, ax, y - c.h / 2, c.o, c.s);
      r.p1.setAttribute('d', bend(from, senders.get(r.sender)?.cur.y ?? y, gx, y));
      r.p2.setAttribute('d', wire(ge, ax, y));
      r.p3.setAttribute('d', (r.w.state === 'failed' ? broken : wire)(ae, X.res.x, y));
      if (r.gate) {
        r.gate.style.height = c.h + 'px';
        put(r.gate, X.gate.x, y - c.h / 2, c.o);
      }
      if (r.res) {
        const rh = r.w.state === 'needs' || r.size === 'mini' ? c.h : Math.min(c.h, even(78 * k));
        r.res.style.height = rh + 'px';
        put(r.res, X.res.x, y - rh / 2, c.o);
      }
      if (r.note) put(r.note, X.res.x + (r.w.state === 'working' ? 16 : 0), y - 9 * k, c.o);
      if (r.pass) put(r.pass, Math.round(X.gate.x + X.gate.w / 2 - 58 * k), y - Math.round(11 * k), c.o);
      if (r.beat) put(r.beat, ae, y, c.o);
      [X.gate.x, ax, ae, X.res.x].forEach((x, i) => pin(r.dots[i], x, y, c.o));
      for (const p of [r.p1, r.p2, r.p3]) p.style.strokeOpacity = c.o;
    }
  }

  // light shows the whole way of one work; only the wires of the others go quiet, never a text.
  function light(r, on) {
    box.classList.toggle('st-flow-lit', on);
    for (const e of [r.p1, r.p2, r.p3, r.node, ...(r.beads ?? [])]) e.classList.toggle('st-flow-on', on);
  }
  function dark() {
    clearTimeout(spotting);
    for (const r of rows.values()) light(r, false);
  }
  function spot(r, delay) {
    clearTimeout(spotting);
    spotting = setTimeout(() => {
      dark();
      light(r, true);
      spotting = setTimeout(dark, 1900);
    }, delay);
  }

  function dressNode(r) {
    const { w, size } = r;
    const { k } = L;
    const live = w.state === 'working';
    const word = stateWord(w, t);
    const who = whoWord(w, t);
    set(r.node, 'data-st', asksConsent(w) ? 'queued' : w.state);
    set(r.node, 'data-size', size);
    set(r.node, 'aria-label', [titleWord(w, t), who, word, timeWord(w, t)].filter(Boolean).join('. '));
    r.node.href = w.href;
    if (size === 'mini') {
      r.node.replaceChildren(h('span.st-flow-flag', {}, mark(w.state)), sign(w, 32 * k), h('span.st-flow-title', {}, titleWord(w, t)), h('span.st-flow-meta', {}, who));
      return;
    }
    const steps = w.steps?.total ? w.steps : null;
    r.node.replaceChildren(
      h('span.st-flow-head', {}, live && h('i.st-flow-fill'), h('span.st-flow-who', {}, size === 'full' && w.model ? `${who} · ${w.model}` : who), h('span.st-flow-word', {}, mark(w.state), word)),
      h('span.st-flow-body', {}, sign(w, (size === 'full' ? 84 : 44) * k), h('span.st-flow-text', {}, h('span.st-flow-title', {}, titleWord(w, t)),
        h('span.st-flow-meta', {},
          steps && steps.total <= 12 && h('span.st-flow-pips', { 'aria-hidden': 'true' }, [...Array(steps.total)].map((_, i) => h('i', { 'data-on': i < steps.done }))),
          steps ? t('studio.flow.steps', { done: steps.done, total: steps.total }) : timeWord(w, t)))));
  }

  const noteText = (w) => {
    if (w.state === 'working') return w.start ? t('studio.flow.runs', { time: span(w.start, Date.now(), t) }) : '';
    return w.state === 'limit' && !w.resumes ? t('studio.flow.alone') : stateWord(w, t);
  };

  // dress gives a row the look of its new state and plays the moment of the change.
  function dress(r, was) {
    const { w } = r;
    const { X, k, tight } = L;
    const consent = asksConsent(w);
    const answer = w.state === 'needs' && (!consent || tight);
    const live = w.state === 'working';
    const end = ENDED.includes(w.state);
    const changed = Boolean(was) && was.state !== w.state;
    const held = document.activeElement;
    const lost = held && (held === r.gate || held === r.res);
    const hadGate = r.gate;

    dressNode(r);
    r.node.style.width = X.agent.w + 'px';
    const into = live || (answer && !consent) ? 'live' : end ? 'done' : 'rest';
    set(r.p1, 'data-w', consent && !tight ? 'need' : into);
    set(r.p2, 'data-w', consent && !tight ? 'idle' : into);
    set(r.p3, 'data-w', answer ? 'need' : live ? 'idle' : w.state === 'failed' ? 'fail' : 'done');
    const out = answer || live || end;
    r.p3.style.display = out ? '' : 'none';
    const dots = [consent && !tight ? 'need' : null, live ? 'live' : 'rest', !out ? null : answer ? 'need' : live ? 'live' : 'rest', !out ? null : answer ? 'need' : 'rest'];
    dots.forEach((d, i) => {
      r.dots[i].style.display = d ? '' : 'none';
      if (d) set(r.dots[i], 'data-w', d);
    });

    for (const e of [r.beat, r.note, r.pass, r.res]) e?.remove();
    r.beat = live ? h('i.st-flow-beat', { 'aria-hidden': 'true' }) : null;
    if (r.beat) box.append(r.beat);
    r.note = out && !live ? null : consent ? null : h('span.st-flow-note', { 'aria-hidden': 'true' }, noteText(w));
    r.pass = agreed(w) && !tight && r.size !== 'mini' ? h('span.st-flow-pass', {}, mark('done'), t('studio.flow.agreed')) : null;

    r.gate = consent && !tight ? askPlate(w, t, r.size) : null;
    if (r.gate) {
      r.gate.style.width = X.gate.w + 'px';
      r.li.prepend(r.gate);
    }
    if (hadGate) {
      // Consent given: the plate folds towards the agent and hands the wire over.
      const a = r.gate ? null : M.play(hadGate, [{ clipPath: 'inset(0 0 0 0)' }, { clipPath: 'inset(46% 0 46% 0)', offset: 0.55 }, { clipPath: 'inset(46% 0 46% 100%)' }], 520, { fill: 'forwards', easing: 'ease-in-out' });
      hadGate.inert = true;
      if (a) a.onfinish = () => hadGate.remove();
      else hadGate.remove();
    }
    r.res = answer ? askPlate(w, t, r.size) : null;
    if (end) {
      const word = stateWord(w, t);
      const time = [clock(w.end), r.size !== 'mini' && span(w.start, w.end, t)].filter(Boolean).join(' · ');
      r.res = h('a.st-flow-node.st-flow-res', { href: w.href, 'data-st': w.state, 'data-seen': w.seen, 'data-size': r.size, 'data-open': '', 'aria-label': `${word}: ${titleWord(w, t)}` },
        h('span.st-flow-word', {}, mark(w.state), word), h('span.st-flow-meta', {}, time));
    }
    if (r.res) r.res.style.width = X.res.w + 'px';
    for (const e of [r.note, r.pass, r.res]) if (e) r.li.append(e);
    // Who held the plate keeps the place: the focus goes on to the work.
    if (lost) {
      deaf = true;
      (r.gate ?? r.res ?? r.node).focus({ preventScroll: true });
      deaf = false;
    }

    const plate = r.gate ?? (answer ? r.res : null);
    if (plate && (!was || changed)) {
      const delay = was ? 0 : 560;
      opening(M, plate, delay);
      if (!first && !M.still()) spot(r, delay);
    }
    if (live && changed) {
      M.play(r.node.querySelector('.st-flow-fill'), [{ transform: 'scaleX(0)' }, { transform: 'scaleX(1)' }], 560, { delay: 200, easing: 'cubic-bezier(.6,0,.15,1)' });
      for (const e of r.node.querySelectorAll('.st-flow-head>span')) M.play(e, [{ color: 'var(--fg)' }, { color: 'var(--bg)' }], 260, { delay: 280, easing: 'linear' });
    }
    if (end && changed) {
      M.play(r.res, [{ clipPath: 'inset(0 100% 0 0)' }, { clipPath: 'inset(0 0 0 0)' }], 560, { delay: 300, easing: 'cubic-bezier(.5,0,.1,1)' });
      drawMark(M, r.res, 760);
      M.play(r.p3, [{ strokeWidth: '8px' }, { strokeWidth: '2px' }], 900);
    }
  }

  function newSender(g) {
    const o = { el: h('div.st-flow-node.st-flow-src', {}), ol: h('ol', {}), dot: s('circle', { r: 6 * L.k }), cur: { y: g.y, h: g.h, dx: -26, o: 0 } };
    o.li = h('li', {}, o.el, o.ol);
    o.kill = () => {
      o.li.remove();
      o.dot.remove();
      if (senders.get(g.key) === o) senders.delete(g.key);
    };
    over.append(o.dot);
    senders.set(g.key, o);
    return o;
  }
  // A new work comes out of the socket of whoever sent it and pulls its wire along.
  function newRow(w, g, height) {
    const { X } = L;
    const path = () => s('path', {});
    const r = { node: h('a.st-flow-node.st-flow-job', { 'data-open': '' }), li: h('li', {}), p1: path(), p2: path(), p3: path(), dots: [0, 1, 2, 3].map(() => s('circle', { r: 5.5 })), cur: { y: g.y, h: height, dx: X.src.x + X.src.w - X.agent.x, o: 0, s: 0.35 } };
    r.li.append(r.node);
    r.kill = () => {
      for (const e of [r.li, r.p1, r.p2, r.p3, r.beat, ...r.dots, ...(r.beads ?? [])]) e?.remove();
      if (rows.get(w.key) === r) rows.delete(w.key);
    };
    net.append(r.p1, r.p2, r.p3);
    over.append(...r.dots);
    rows.set(w.key, r);
    return r;
  }

  function sync() {
    const W = root.clientWidth;
    if (!W) return; // hidden: drawn when it gets a width
    const room = Math.max(360, innerHeight - box.getBoundingClientRect().top - scrollY - HEAD - 26);
    const old = L;
    L = layout(now, W, room);
    const { X, k, tight, groups } = L;
    const resized = old && (old.k !== k || old.X.agent.x !== X.agent.x || old.X.agent.w !== X.agent.w);
    box.classList.toggle('st-flow-tight', tight);
    box.style.setProperty('--k', k);
    const height = now.length ? L.height : 160;
    box.style.height = height + 'px';
    for (const n of [net, over]) {
      n.setAttribute('width', W);
      n.setAttribute('height', height);
    }
    const heads = { src: t('studio.flow.from'), gate: tight ? '' : t('studio.flow.consent'), agent: t('studio.flow.who'), res: t('studio.flow.result') };
    for (const [n, el] of names) {
      el.style.left = X[n].x + 'px';
      el.textContent = now.length ? heads[n] : '';
    }
    empty.hidden = now.length > 0;

    const held = document.activeElement;
    const seen = new Set();
    let i = 0;
    groups.forEach((g, gi) => {
      let o = senders.get(g.key);
      seen.add(o);
      if (!o || o.leaving) {
        o?.kill();
        o = newSender(g);
        seen.add(o);
      }
      o.el.style.width = X.src.w + 'px';
      if (o.k !== k) {
        o.k = k;
        o.el.replaceChildren(senderSign(g.origin, Math.round(tight ? 22 : 30 * k)), h('span', {}, sender(g.origin, t, name)), h('span.st-flow-count', {}));
      }
      o.el.lastChild.textContent = g.list.length > 1 ? g.list.length : '';
      set(o.dot, 'data-w', g.list.some((r) => r.w.state === 'working') ? 'live' : !tight && g.list.some((r) => asksConsent(r.w)) ? 'need' : 'rest');
      if (list.children[gi] !== o.li) list.insertBefore(o.li, list.children[gi] ?? null);
      M.go(o, { y: g.y, h: g.h, dx: 0, o: 1 });
      g.list.forEach(({ w, size, h: high, y }, wi) => {
        let r = rows.get(w.key);
        if (r?.leaving) {
          r.kill();
          r = null;
        }
        const was = r?.w;
        r ??= newRow(w, g, high);
        seen.add(r);
        Object.assign(r, { w, size, sender: g.key });
        if (o.ol.children[wi] !== r.li) o.ol.insertBefore(r.li, o.ol.children[wi] ?? null);
        const sig = JSON.stringify([size, k, X.agent.w, tight, w]);
        if (r.sig !== sig) {
          r.sig = sig;
          dress(r, was);
        }
        M.go(r, { y, h: high, dx: 0, o: 1, s: 1 }, was ? {} : { delay: first ? Math.min(i, 14) * 38 : 0, time: 820 });
        i++;
      });
    });
    for (const r of rows.values()) {
      if (seen.has(r) || r.leaving) continue;
      r.leaving = true;
      r.li.inert = true;
      r.li.classList.add('st-flow-bye');
      stream(r, [], false);
      M.go(r, { ...r.cur, dx: 60, o: 0 }, { time: 240 });
    }
    for (const o of senders.values()) {
      if (seen.has(o) || o.leaving) continue;
      o.leaving = true;
      M.go(o, { ...o.cur, dx: -30, o: 0 }, { time: 420 });
    }
    // What works and what waits lies on top of the other wires.
    for (const state of ['working', 'needs']) for (const r of rows.values()) if (r.w.state === state && !r.leaving) net.append(r.p1, r.p2, r.p3);
    if (held?.isConnected && box.contains(held) && held !== document.activeElement) {
      deaf = true;
      held.focus({ preventScroll: true });
      deaf = false;
    }
    ink(box);
    if (resized) M.jump();
    box.classList.toggle('st-flow-moving', M.busy());
    M.start();
    first = false;
  }

  const rowOf = (el) => { for (const r of rows.values()) if (r.li.contains(el)) return r; return null; };
  const lit = (on) => (e) => {
    const r = deaf ? null : rowOf(e.target);
    if (!r || r.leaving || (!on && r.li.contains(e.relatedTarget))) return;
    dark();
    if (on) light(r, true);
  };
  for (const [name, on] of [['focusin', true], ['focusout', false], ['mouseover', true], ['mouseout', false]]) box.addEventListener(name, lit(on));
  box.addEventListener('click', (e) => {
    const r = e.target.closest('[data-open]') && rowOf(e.target);
    if (!r || !open || e.button || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    open(r.w, r.node);
  });
  // Tab goes through all links in order; the arrows walk the map as a grid.
  box.addEventListener('keydown', (e) => {
    const way = { ArrowDown: [0, 1], ArrowUp: [0, -1], ArrowRight: [1, 0], ArrowLeft: [-1, 0] }[e.key];
    const r = way && rowOf(e.target);
    if (!r || e.ctrlKey || e.metaKey || e.altKey) return;
    e.preventDefault();
    const left = (el) => el.getBoundingClientRect().left;
    const links = (li) => [...(li?.querySelectorAll('a') ?? [])].filter((a) => !a.inert).sort((a, b) => left(a) - left(b));
    if (way[0]) {
      const own = links(r.li);
      own[own.indexOf(e.target) + way[0]]?.focus();
      return;
    }
    const all = [...list.querySelectorAll('li li')].filter((li) => !li.inert);
    const x = left(e.target);
    links(all[all.indexOf(r.li) + way[1]]).sort((a, b) => Math.abs(left(a) - x) - Math.abs(left(b) - x))[0]?.focus();
  });

  const resize = () => {
    clearTimeout(late);
    late = setTimeout(sync, 120);
  };
  let width = root.clientWidth;
  const watch = new ResizeObserver(() => {
    if (root.clientWidth === width) return;
    width = root.clientWidth;
    if (L) resize();
    else sync();
  });
  watch.observe(root);
  addEventListener('resize', resize);
  // Only the words of the time grow by themselves; the works come with update().
  const beat = setInterval(() => {
    if (document.hidden) return;
    for (const r of rows.values()) if (r.note && r.note.textContent !== noteText(r.w)) r.note.textContent = noteText(r.w);
  }, 15000);
  sync();

  return {
    update(next) {
      now = next;
      sync();
    },
    // jump ends every move at once, for a photograph of the page before a view transition.
    jump: M.jump,
    // node is the element of one work, from which its own page can grow and to which it returns.
    node: (key) => rows.get(key)?.node ?? null,
    pause: M.pause,
    destroy() {
      clearInterval(beat);
      clearTimeout(late);
      clearTimeout(spotting);
      watch.disconnect();
      removeEventListener('resize', resize);
      M.stop();
      box.remove();
    },
  };
}

// --- One work: its chain, and below it the time as strips on lanes.

const HUMAN = ['cli', 'web', 'tui']; // who stamped

// story turns a work into the nodes of the chain, the lanes and strips of the axis and the lines of the record.
// It says only what the data say: a time nobody noted is left out.
function story(w, detail, t, name) {
  const over = ENDED.includes(w.state) && !w.paused;
  // The jobs of a staged work are its steps, not attempts at one thing, so the run itself is the one attempt.
  const whole = w.shape === 'flow' || !w.attempts.length;
  const tries = (whole ? (w.start ? [{ ...w, agent: whoWord(w, t), job: 'whole', at: w.created, approval: null, error: w.why }] : []) : w.attempts)
    .map((a, i) => ({ ...a, id: 'try:' + (a.job ?? i), n: i + 1, agent: a.agent || t('studio.flow.noagent') }));
  const last = tries.at(-1);
  const consent = asksConsent(w);
  // The attempt ended and the work did not: it waits for the next one.
  const waiting = !over && !w.paused && (!last || (!whole && ENDED.includes(last.state)) || (last.state === 'limit' && w.state !== 'limit'));
  const stamp = detail?.approval;
  const stamped = stamp?.stamps.at(-1);
  const verdict = (a) => (a.approval && stamp?.id === a.approval && ['approved', 'claimed'].includes(stamp.state)) || agreed(a);

  const chain = [{ id: 'src', type: 'src', min: 104, wide: 150, high: 76 }];
  const ask = { id: 'ask', type: 'ask', min: 150, wide: 206, high: 82 };
  tries.forEach((a, i) => {
    const now = i === tries.length - 1 && !waiting;
    if (now && consent) chain.push(ask);
    else if (verdict(a)) chain.push({ id: 'ok:' + a.id, type: 'ok', min: 100, wide: 128, high: 66 });
    chain.push({ id: a.id, type: 'try', a, now, min: 176, wide: 290, high: 118 });
  });
  if (waiting && consent) chain.push(ask);
  if (waiting) chain.push({ id: 'next', type: 'next', now: true, min: 176, wide: 290, high: 118 });
  chain.push({ id: 'end', type: 'end', min: over || w.paused || (w.state === 'needs' && !consent) ? 138 : 96, wide: over || w.paused || w.state === 'needs' ? 220 : 130, high: 78 });

  const lanes = [];
  const strips = [];
  const lane = (id, title, item) => {
    if (!lanes.some((l) => l.id === id)) lanes.push({ id, title, item });
    return id;
  };
  const you = () => lane('you', t('studio.from.human'), { shape: 'human', state: 'working' });
  const queue = () => lane('queue', t('studio.flow.queue'), null);
  // add leaves out a wait too short to be seen as one.
  const add = (p) => { if (p.from && (p.to === null || p.to - p.from >= MINUTE / 2 || !/^(queue|gap)/.test(p.id))) strips.push({ ...p, lane: p.lane() }); };
  const steps = detail?.steps?.filter((p) => p.start) ?? [];
  const begun = tries.find((a) => a.start)?.start ?? null;
  const asking = consent || (w.state === 'needs' && !begun);
  const byHuman = Boolean(stamped?.at) && HUMAN.includes(stamped.by);
  let from = w.created ?? w.since;
  if (byHuman) {
    if (stamp.at) add({ id: 'stamp', lane: you, from: stamp.at, to: stamped.at, st: verdict({ approval: stamp.id, state: 'stopped' }) ? 'done' : 'stopped', text: t('studio.flow.consent') });
  }
  if (!begun && !over) add(asking ? { id: 'ask', lane: you, from: w.since ?? from, to: null, st: 'needs', text: t('studio.state.needs') } : { id: 'queue', lane: queue, from, to: null, st: w.state, text: stateWord(w, t) });
  else if (!(byHuman && stamp.at < begun)) add({ id: 'queue', lane: queue, from, to: begun ?? w.end, st: 'queued', text: t('studio.state.queued') });
  if (steps.length && steps.length <= 14) {
    // A work of many steps has a lane for each step that started.
    for (const p of steps) add({ id: 'step:' + p.path, lane: () => lane('step:' + p.path, p.title, null), from: p.start, to: p.end, st: p.state, text: t('studio.state.' + p.state), why: p.why });
  } else {
    tries.forEach((a, i) => {
      if (!a.start && !ENDED.includes(a.state)) return;
      // An attempt nobody saw begin is a mark at the moment it was made.
      from = a.start ?? a.at;
      const to = a.end ?? (a.start && ['working', 'needs'].includes(a.state) ? null : from);
      const row = () => (whole ? lane('whole', a.agent, { shape: w.shape, state: w.state, steps: w.steps }) : lane('agent:' + a.agent, a.agent, { shape: w.shape, state: a.state }));
      add({ id: a.id, lane: row, from, to, st: a.state, text: t('studio.state.' + a.state), why: a.error, model: a.model });
      const next = tries[i + 1]?.start;
      if (to && next) add({ id: 'gap:' + a.id, lane: queue, from: to, to: next, st: 'queued', text: t('studio.flow.break') });
    });
    const done = tries.findLast((a) => a.end)?.end;
    if (begun && done && !over && w.state !== 'working') add({ id: 'next', lane: consent ? you : queue, from: done, to: null, st: w.state, text: stateWord(w, t) });
  }
  // The question came up in the middle of the work: the wait began with the state.
  if (begun && w.state === 'needs' && !strips.some((p) => p.id === 'next')) add({ id: 'ask', lane: you, from: w.since, to: null, st: 'needs', text: t('studio.state.needs') });

  const log = [];
  if (w.created) log.push({ at: w.created, st: 'queued', text: t('studio.flow.logsent', { name: sender(w.origin, t, name) }) });
  if (stamped?.at) log.push({ at: stamped.at, st: ['approved', 'claimed'].includes(stamp.state) ? 'done' : 'stopped', text: t(['approved', 'claimed'].includes(stamp.state) ? 'studio.flow.agreed' : 'studio.flow.refused'), why: stamped.reason });
  for (const p of strips) {
    if (!/^(try|step):/.test(p.id)) continue;
    const { title } = lanes.find((l) => l.id === p.lane);
    if (p.to !== p.from) log.push({ at: p.from, st: 'working', text: t('studio.flow.logstart', { name: title }), why: p.model });
    if (p.to) log.push({ at: p.to, st: p.st, text: `${title}: ${p.text}`, why: p.why });
  }
  log.sort((a, b) => a.at - b.at);
  if (!over && w.state !== 'working') log.push({ at: w.since ?? Date.now(), st: w.state, text: stateWord(w, t) });
  return { over: over || w.paused, chain, lanes, strips, log };
}

const TICKS = [1, 2, 5, 10, 15, 30, 60, 120, 240, 480, 720, 1440, 2880, 10080, 43200]; // minutes

// path draws one work in root: who sent it, the consent, the attempts, the result, and when each happened.
// detail is the answer of work.js detail(), or null until it is there: it adds the steps and the time of the consent.
export function path(root, work, detail, { t, name = (id) => id }) {
  const nodes = new Map(); // by id, in the order of the chain
  const strips = new Map();
  const lanes = new Map();
  const net = layer(false);
  const over = layer(true);
  const chain = h('ol', { 'aria-label': t('studio.flow.way') });
  const road = h('div.st-flow-road', {}, net, chain, over);
  const axis = h('div.st-flow-axis', { role: 'group', 'aria-label': t('studio.flow.time') });
  const ticks = h('div', { 'aria-hidden': 'true' });
  const head = h('div.st-flow-now', { 'aria-hidden': 'true' }, h('span', {}));
  axis.append(ticks, head);
  const log = h('ol.st-flow-log', {});
  const box = h('div.st-flow-path', {}, road, h('h2', {}, t('studio.flow.time')), axis, h('h2', {}, t('studio.flow.log')), log);
  root.replaceChildren(box);
  let first = true;
  let mid = 0;
  let late = 0;
  let k = 1;

  const M = motion(box, place, () => {
    box.classList.remove('st-flow-moving');
    for (const o of nodes.values()) stream(o, [o.wire], Boolean(o.live) && !o.leaving && !M.still(), road, chain);
  });

  function place() {
    let before = null;
    for (const o of nodes.values()) {
      if (o.leaving) {
        put(o.el, o.cur.x, mid - o.high / 2, o.cur.o);
        o.wire.style.strokeOpacity = o.cur.o;
        continue;
      }
      const { x, w, o: seen } = o.cur;
      o.el.style.width = w + 'px';
      put(o.el, x, mid - o.high / 2, seen);
      if (before) {
        const from = before.cur.x + before.cur.w;
        o.wire.setAttribute('d', (o.breaks ? broken : wire)(from, Math.max(from, x), mid));
        o.wire.style.strokeOpacity = seen;
        pin(o.dots[0], from, mid, seen);
        pin(o.dots[1], x, mid, seen);
        if (o.beat) put(o.beat, from, mid, seen);
      }
      before = o;
    }
  }

  // agentNode is an attempt, or the place where the next one will stand.
  function agentNode(c) {
    const a = c.a ?? { agent: work.who, model: work.model, state: work.state, until: work.until };
    const live = a.state === 'working';
    const steps = c.now && work.steps?.total ? work.steps : null;
    const word = stateWord({ ...a, paused: c.now && work.paused }, t);
    // A second job after a good one is the next part of the talk, not another attempt.
    const parts = work.attempts.slice(0, -1).some((x) => x.state === 'done');
    let title = t('studio.flow.next');
    if (steps) title = t('studio.flow.steps', { done: steps.done, total: steps.total });
    else if (c.a) title = work.shape !== 'flow' && work.attempts.length > 1 ? t(parts ? 'studio.flow.part' : 'studio.flow.attempt', { n: a.n }) : titleWord(work, t);
    const time = a.end ? timeWord(a, t) : a.start ? `${timeWord(a, t)} · ${span(a.start, Date.now(), t)}` : a.at ? t('studio.flow.sent', { at: clock(a.at) }) : '';
    return h('div.st-flow-node', { 'data-st': c.now && asksConsent(work) ? 'queued' : a.state, 'data-size': 'full' },
      h('span.st-flow-head', {}, live && h('i.st-flow-fill'), h('span.st-flow-who', {}, a.agent || whoWord(work, t)), h('span.st-flow-word', {}, mark(a.state), word)),
      h('span.st-flow-body', {}, sign({ ...work, state: a.state }, (root.clientWidth < TIGHT ? 46 : 68) * k), h('span.st-flow-text', {}, h('span.st-flow-title', {}, title), h('span.st-flow-meta', {}, time))));
  }
  function chainNode(c) {
    if (c.type === 'src') return h('div.st-flow-node.st-flow-src', {}, senderSign(work.origin, Math.round(28 * k)), h('span', {}, sender(work.origin, t, name)));
    if (c.type === 'ok') return h('div.st-flow-node.st-flow-res', { 'data-st': 'done' }, h('span.st-flow-word', {}, mark('done'), t('studio.flow.agreed')));
    if (c.type === 'more') return h('div.st-flow-node.st-flow-res', { 'data-st': 'stopped' }, h('span.st-flow-word', {}, t('studio.flow.earlier', { n: c.n })));
    if (c.type === 'ask') return askPlate(work, t, 'mid');
    if (c.type !== 'end') return agentNode(c);
    if (work.state === 'needs' && !asksConsent(work)) return askPlate(work, t, 'mid');
    if (!ENDED.includes(work.state)) return h('span.st-flow-note.st-flow-wait', {}, t('studio.flow.nothing'));
    const time = [clock(work.end), span(work.start, work.end, t)].filter(Boolean).join(' · ');
    return h('div.st-flow-node.st-flow-res', { 'data-st': work.state, 'data-seen': work.seen }, h('span.st-flow-word', {}, mark(work.state), stateWord(work, t)), h('span.st-flow-meta', {}, time));
  }

  function drawChain(items, W) {
    const pad = W < 1150 ? 14 : 32;
    const room = W - 2 * pad;
    const least = () => items.reduce((n, c) => n + c.min, 26 * (items.length - 1));
    // Too long for the window: the oldest attempts become one node, the record below still names them.
    const old = [];
    while (least() > room) {
      const i = items.findIndex((c) => (c.type === 'try' || c.type === 'ok') && !c.now);
      if (i < 0) break;
      const [gone] = items.splice(i, 1);
      if (gone.type === 'try') old.push(gone);
      if (old.length && !items.some((c) => c.type === 'more')) items.splice(1, 0, { id: 'more', type: 'more', min: 126, wide: 132, high: 66 });
      const more = items.find((c) => c.type === 'more');
      if (more) more.n = old.length;
    }
    const wide = (c) => c.wide * k;
    const full = items.reduce((n, c) => n + wide(c), 0);
    const mins = items.reduce((n, c) => n + c.min, 0);
    const gaps = items.length - 1;
    const share = Math.max(0, Math.min(1, (room - mins - 26 * gaps) / Math.max(1, full - mins + (44 * k - 26) * gaps)));
    const gap = share < 1 ? 26 + (44 * k - 26) * share : Math.min(120 * k, (room - full) / gaps);
    mid = Math.round(26 + 59 * k);
    const high = mid + 59 * k + 18;
    road.style.height = high + 'px';
    for (const n of [net, over]) {
      n.setAttribute('width', W);
      n.setAttribute('height', high);
    }

    let x = pad;
    const keep = new Set();
    const order = new Map();
    items.forEach((c, i) => {
      let o = nodes.get(c.id);
      if (o?.leaving) {
        o.kill();
        o = null;
      }
      const fresh = !o;
      const w = Math.round(c.min + (wide(c) - c.min) * share);
      if (fresh) {
        o = { li: h('li', {}), wire: s('path', {}), dots: [0, 1].map(() => s('circle', { r: 5.5 })), cur: { x: x - 24, w, o: 0 } };
        const own = o;
        o.kill = () => {
          for (const e of [own.li, own.wire, own.beat, ...own.dots, ...(own.beads ?? [])]) e?.remove();
          if (nodes.get(c.id) === own) nodes.delete(c.id);
        };
        net.append(o.wire);
        over.append(...o.dots);
      }
      const sig = JSON.stringify([k, c, c.a ? [c.a, work.steps] : work, c.type === 'try' && !c.a.end && Math.floor(Date.now() / MINUTE)]);
      if (o.sig !== sig) {
        const was = o.st;
        const held = o.el && o.el === document.activeElement;
        const el = chainNode(c);
        if (o.el) o.el.replaceWith(el);
        else o.li.append(el);
        Object.assign(o, { sig, el, high: even(c.high * k), st: c.a?.state ?? work.state });
        el.style.height = o.high + 'px';
        if (held && el.matches('a')) el.focus({ preventScroll: true });
        const plate = el.classList.contains('st-flow-ask');
        if (plate && was !== o.st) opening(M, el, first ? 500 : 0);
        if (!first && was !== o.st && c.type === 'end' && ENDED.includes(work.state)) {
          M.play(el, [{ clipPath: 'inset(0 100% 0 0)' }, { clipPath: 'inset(0 0 0 0)' }], 560, { easing: 'cubic-bezier(.5,0,.1,1)' });
          drawMark(M, el, 460);
        }
      }
      const prev = items[i - 1];
      const running = c.a?.state === 'working';
      const after = prev?.a?.state;
      const need = c.type === 'ask' || (c.type === 'end' && work.state === 'needs' && !asksConsent(work));
      Object.assign(o, { live: running, breaks: after === 'failed', now: Boolean(c.now) });
      o.wire.style.display = i ? '' : 'none';
      for (const d of o.dots) d.style.display = i ? '' : 'none';
      set(o.wire, 'data-w', need ? 'need' : running ? 'live' : o.breaks ? 'fail' : prev?.type === 'ask' || ['queued', 'limit'].includes(c.a?.state) || (c.type === 'end' && !ENDED.includes(work.state)) || c.type === 'next' ? 'idle' : 'done');
      set(o.dots[0], 'data-w', need ? 'need' : after === 'working' ? 'live' : 'rest');
      set(o.dots[1], 'data-w', need ? 'need' : running ? 'live' : 'rest');
      const beats = c.type === 'end' && after === 'working';
      if (beats && !o.beat) road.append(o.beat = h('i.st-flow-beat', { 'aria-hidden': 'true' }));
      if (!beats) {
        o.beat?.remove();
        o.beat = null;
      }
      if (chain.children[i] !== o.li) chain.insertBefore(o.li, chain.children[i] ?? null);
      M.go(o, { x, w, o: 1 }, fresh && first ? { delay: 80 + i * 70, time: 520 } : {});
      keep.add(o);
      order.set(c.id, o);
      x = Math.round(x + w + gap);
    });
    for (const [id, o] of nodes) {
      if (keep.has(o)) continue;
      if (!o.leaving) {
        o.leaving = true;
        o.li.inert = true;
        for (const e of [o.beat, ...o.dots]) e?.remove();
        stream(o, [], false);
        M.go(o, { ...o.cur, o: 0 }, { time: 200 });
      }
      order.set(id, o);
    }
    nodes.clear();
    for (const [id, o] of order) nodes.set(id, o);
  }

  // One straight scale from the first strip to now, so the length of a strip is its time.
  function drawAxis(S, W) {
    const side = W < TIGHT ? 142 : S.lanes.some((l) => l.title.length > 13) ? 260 : 178;
    const pad = W < 1150 ? 14 : 32;
    const wide = W - 2 * pad;
    const top = 38;
    const high = Math.max(44, Math.min(64, 340 / Math.max(1, S.lanes.length)));
    const now = Date.now();
    axis.hidden = !S.strips.length;
    axis.previousElementSibling.hidden = axis.hidden;
    if (axis.hidden) return;
    const a = Math.min(...S.strips.map((p) => p.from));
    const b = Math.max(S.over ? Math.max(...S.strips.map((p) => p.to ?? p.from)) : now, a + MINUTE);
    const room = wide - side - 24;
    const px = (at) => side + 12 + ((at - a) / (b - a)) * room;
    axis.style.margin = `0 ${pad}px`;
    axis.style.height = top + high * S.lanes.length + 'px';

    const mins = (b - a) / MINUTE;
    const step = TICKS.find((n) => mins / n <= (W < TIGHT ? 5 : 9)) ?? Math.ceil(mins / 9);
    const zero = +new Date(new Date(a).setHours(0, 0, 0, 0));
    const marks = [];
    for (let at = zero + Math.ceil((a - zero) / (step * MINUTE)) * step * MINUTE; at < b; at += step * MINUTE) {
      const d = new Date(at);
      const line = h('div.st-flow-tick', {}, h('span', {}, step >= 1440 || (hour(d) === '00:00' && mins > 720) ? day(d) : hour(d)));
      line.style.left = px(at) + 'px';
      // The name of the playhead covers the last stretch.
      line.firstChild.hidden = px(at) > px(b) - 150;
      marks.push(line);
    }
    ticks.replaceChildren(...marks);

    const lively = first && !M.still();
    const RUN = 1000;
    const START = 380;
    const keepLanes = new Set(S.lanes.map((l) => l.id));
    for (const [id, l] of lanes) if (!keepLanes.has(id)) { l.remove(); lanes.delete(id); }
    S.lanes.forEach((l, i) => {
      let el = lanes.get(l.id);
      const sig = JSON.stringify([l, high]);
      if (!el || el.sig !== sig) {
        const next = h('div.st-flow-row', {}, h('span.st-flow-name', {}, l.item ? sign({ key: l.id, ...l.item }, 32) : h('i', {}), h('span', {}, l.title)));
        next.sig = sig;
        el?.remove();
        axis.insertBefore(next, head);
        lanes.set(l.id, el = next);
      }
      el.style.top = top + i * high + 'px';
      el.style.height = high + 'px';
      el.firstChild.style.width = side + 'px';
    });
    const keep = new Set(S.strips.map((p) => p.id));
    for (const [id, el] of strips) if (!keep.has(id)) { el.remove(); strips.delete(id); }
    for (const p of [...S.strips].sort((x, y) => x.from - y.from)) {
      const x0 = px(p.from);
      const w = Math.max(8, px(p.to ?? b) - x0);
      const { title } = S.lanes.find((l) => l.id === p.lane);
      const fresh = !strips.has(p.id);
      const el = strips.get(p.id) ?? h('div.st-flow-strip', { role: 'img' });
      const sig = `${p.st}|${p.text}|${w > 30}|${w > 90}`;
      if (el.sig !== sig) {
        el.sig = sig;
        set(el, 'data-st', p.st);
        el.replaceChildren(...[w > 30 && mark(p.st), w > 90 && h('span', {}, p.text)].filter(Boolean));
      }
      const words = `${title}: ${p.text}, ${clock(p.from)}–${p.to ? clock(p.to) : t('studio.flow.now')}`;
      set(el, 'aria-label', words);
      el.title = words;
      el.style.left = x0 + 'px';
      el.style.width = w + 'px';
      el.style.top = top + S.lanes.findIndex((l) => l.id === p.lane) * high + 7 + 'px';
      el.style.height = high - 14 + 'px';
      if (!fresh) continue;
      strips.set(p.id, el);
      axis.insertBefore(el, head);
      // The playhead uncovers the strips in the order in which they really happened.
      if (lively) M.play(el, [{ clipPath: 'inset(0 100% 0 0)' }, { clipPath: 'inset(0 0 0 0)' }], Math.max(60, (RUN * w) / room), { delay: START + (RUN * (x0 - px(a))) / room, easing: 'linear' });
      else M.play(el, [{ clipPath: 'inset(0 100% 0 0)' }, { clipPath: 'inset(0 0 0 0)' }], 420);
    }
    head.style.left = px(b) + 'px';
    head.firstChild.textContent = `${t(S.over ? 'studio.flow.end' : 'studio.flow.now')} ${clock(b)}`;
    if (lively) {
      M.play(head, [{ transform: `translateX(${px(a) - px(b)}px)` }, { transform: 'none' }], RUN, { delay: START, easing: 'linear' });
      M.play(head.firstChild, [{ opacity: 0 }, { opacity: 1 }], 200, { delay: START + RUN, easing: 'linear' });
    }
  }

  function drawLog(S) {
    const sig = JSON.stringify(S.log.map((l) => [clock(l.at), l.st, l.text, l.why]));
    if (log.sig === sig) return;
    log.sig = sig;
    log.replaceChildren(...S.log.map((l) => h('li', {}, h('time', {}, clock(l.at)), mark(l.st), h('span', {}, l.text, l.why && h('small', {}, l.why)))));
  }

  function sync() {
    const W = root.clientWidth;
    if (!W) return;
    const was = k;
    k = Math.max(0.92, Math.min(1.3, W / UNITS));
    const resized = !first && was !== k;
    box.style.setProperty('--k', k);
    box.style.setProperty('--pad', (W < 1150 ? 14 : 32) + 'px');
    box.classList.toggle('st-flow-tight', W < TIGHT);
    const S = story(work, detail, t, name);
    drawChain(S.chain, W);
    drawAxis(S, W);
    drawLog(S);
    ink(box);
    if (resized) M.jump();
    box.classList.toggle('st-flow-moving', M.busy());
    M.start();
    first = false;
  }

  let width = root.clientWidth;
  const watch = new ResizeObserver(() => {
    if (root.clientWidth === width) return;
    width = root.clientWidth;
    clearTimeout(late);
    late = setTimeout(sync, first ? 0 : 120);
  });
  watch.observe(root);
  const beat = setInterval(() => { if (!document.hidden && !ENDED.includes(work.state)) sync(); }, 15000);
  sync();

  return {
    update(next, more = detail) {
      work = next;
      detail = more;
      sync();
    },
    jump: M.jump,
    // node is the element of the work as it stands now, to which a node of the map can grow.
    node: () => [...nodes.values()].findLast((o) => o.now && !o.leaving)?.el ?? null,
    pause: M.pause,
    destroy() {
      clearInterval(beat);
      clearTimeout(late);
      watch.disconnect();
      M.stop();
      box.remove();
    },
  };
}
