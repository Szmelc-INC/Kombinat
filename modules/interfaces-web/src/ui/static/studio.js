// Home and one work in the theme "studio": a space with the human in the middle and each work an island around, panels of
// what waits and what passed between the agents, a map, and the tape of the day. work.js says what is true, space.js draws
// the space, flow.js the map and the way of one work; this file lays them out. The space stays while the human goes into
// a work and back, so that is a flight and not another page.
import { mini } from '/static/forms.js';
import { map, path } from '/static/flow.js';
import { space } from '/static/space.js';
import { h, pageContext, store, t } from '/static/lib.js';
import { detail } from '/static/work.js';

const ACTIVE = ['working', 'limit', 'queued'];
const ISLES = 8; // works the space has room for; more go to the map
const LINGER = 60000; // ms a finished work keeps its island, so that its end is seen
const NEXT = 4; // rows under the question
const HOUR = 3600e3;

const pad = (n) => String(n).padStart(2, '0');
const clock = (at) => { const d = new Date(at); return `${pad(d.getHours())}:${pad(d.getMinutes())}`; };
// at says a moment as people do: the hour today, else the day too.
const at = (ms) => (!ms ? '' : new Date(ms).toDateString() === new Date().toDateString() ? clock(ms) : `${new Date(ms).getDate()}.${pad(new Date(ms).getMonth() + 1)} ${clock(ms)}`);
const link = (w) => '#/work/' + encodeURIComponent(w.key);
const night = () => { const n = new Date().getHours(); return n >= 21 || n < 6; };

// parts splits a length of time into numbers with their units.
function parts(ms) {
  const s = Math.max(0, Math.floor(ms / 1000));
  const m = Math.floor(s / 60);
  if (m < 1) return [[s, 'sec']];
  if (m < 60) return [[m, 'min']];
  if (m < 48 * 60) return [[Math.floor(m / 60), 'hour'], [m % 60, 'min']];
  return [[Math.floor(m / 1440), 'day'], [Math.floor(m / 60) % 24, 'hour']];
}
const span = (ms) => parts(ms).map(([n, u]) => `${n} ${t('studio.unit.' + u)}`).join(' ');

// keyed keeps the element of each item, so a pulse neither restarts an animation nor takes the focus away.
function keyed(parent, items, make) {
  const old = new Map([...parent.children].map((el) => [el.dataset.key, el]));
  let last = null;
  for (const item of items) {
    let el = old.get(item.key);
    if (el) old.delete(item.key);
    else {
      el = make(item);
      el.dataset.key = item.key;
    }
    const place = last ? last.nextElementSibling : parent.firstElementChild;
    if (place !== el) parent.insertBefore(el, place);
    last = el;
  }
  for (const el of old.values()) el.remove();
}

// fill redraws the inside of an element only when what it says has changed.
const said = new WeakMap();
function fill(el, sign, draw) {
  const now = JSON.stringify(sign);
  if (said.get(el) === now) return;
  const had = el.contains(document.activeElement) && el !== document.activeElement;
  said.set(el, now);
  el.replaceChildren(...draw().flat(Infinity).filter(Boolean));
  if (had) el.querySelector('a, button')?.focus({ preventScroll: true });
}

// app: reader, title(module), confirm(text), refresh(), details(), onEvents.
export function studio(root, app) {
  const reader = app.reader;
  const view = h('div.st-view');
  root.replaceChildren(view);
  const wish = matchMedia('(prefers-reduced-motion: reduce)');
  const scene = space(view, { reduced: wish.matches, over: (key) => { for (const el of view.querySelectorAll('[data-work]')) el.classList.toggle('sp-hot', el.dataset.work === key); },
    open: (key) => { location.hash = key.startsWith('pick:') ? '#/m/' + Object.fromEntries(picks())[key.slice(5)] : '#/work/' + encodeURIComponent(key); } });
  const times = new Map(); // element: the moment it counts from, or to
  const before = new Map(); // work: its last state here
  const lately = new Map(); // work: when it ended before our eyes
  let place = null; // what is shown: {key, el, draw, stop}
  let gone = false;
  let quiet = false;

  const works = () => reader.works();
  const sign = (w) => {
    const c = h('canvas', { 'aria-hidden': 'true' });
    requestAnimationFrame(() => { if (c.isConnected) mini(c, w); });
    return c;
  };
  const counter = (from, down = false) => {
    const el = h('span.st-time');
    times.set(el, { from, down });
    count(el);
    return el;
  };
  function count(el) {
    const { from, down, plain } = times.get(el);
    const ms = down ? from - Date.now() : Date.now() - from;
    if (plain) { el.textContent = plain(span(ms)); return; }
    fill(el, parts(ms), () => parts(ms).map(([n, u]) => [String(n), h('small', {}, t('studio.unit.' + u))]));
  }
  // ago is a sentence with a running time in it.
  const ago = (tag, from, say) => {
    const el = h(tag);
    if (!from) { el.textContent = say(''); return el; }
    times.set(el, { from, plain: say });
    count(el);
    return el;
  };
  const timeOf = (w) => (w.state === 'limit' && w.until > Date.now() ? counter(w.until, true) : w.end && w.start && !ACTIVE.includes(w.state) ? h('span.st-time', {}, parts(w.end - w.start).map(([n, u]) => [String(n), h('small', {}, t('studio.unit.' + u))]))
    : (w.start ?? w.created) ? counter(w.state === 'working' ? w.start ?? w.since : w.created ?? w.since) : null);

  // --- What is written about a work.

  const kind = (w) => t('studio.kind.' + w.shape);
  const name = (w) => w.title || t('studio.untitled.' + w.shape);
  const ask = (w) => (w.ask.verb === 'open' ? t('studio.ask.open') : t('studio.ask.' + w.ask.verb));
  // The question itself, as far as it is known; else the work it is about.
  const question = (w) => (w.shape === 'flow' && w.ask.title ? w.ask.title : name(w));
  const who = (w) => (w.shape === 'talk' ? t('studio.who.talk', { name: w.who || t('studio.who.none') }) : w.shape === 'flow' && w.ask?.title ? t('studio.who.flow', { name: name(w) }) : w.who ? t('studio.who.agent', { name: w.who }) : kind(w));
  const cells = (w) => w.steps && w.steps.total > 0 && w.steps.total <= 12 && h('span.st-cells', { 'aria-hidden': 'true' },
    Array.from({ length: w.steps.total }, (_, i) => { const el = h('i'); if (i < w.steps.done) el.dataset.state = 'done'; else if (i === w.steps.done && w.state === 'working') el.dataset.state = 'working'; return el; }));
  function note(w) {
    if (w.state === 'limit') return w.until ? t(w.resumes ? 'studio.note.limit' : 'studio.note.limit.stays', { at: at(w.until) }) : t('studio.note.limit.unknown');
    if (w.state === 'queued') return t('studio.note.queued');
    if (w.state === 'done') return t('studio.note.done');
    if (w.state === 'failed') return t('studio.note.failed');
    if (w.state === 'stopped') return t(w.paused ? 'studio.note.paused' : 'studio.note.stopped');
    if (w.steps?.total) return [cells(w), t('studio.note.steps', { n: Math.min(w.steps.done + 1, w.steps.total), total: w.steps.total })];
    return who(w);
  }
  const model = (w) => ({ shape: w.shape, state: w.state, steps: w.steps });

  // --- The space: who is in it, and where on the canvas the look goes.

  const plain = (w) => (['limit', 'queued', 'done', 'failed', 'stopped'].includes(w.state) || !w.steps?.total ? note(w) : t('studio.note.steps', { n: Math.min(w.steps.done + 1, w.steps.total), total: w.steps.total }));
  const crewOf = (w) => w.attempts.map((a) => a.agent).filter((n, i, all) => n && n !== all[i - 1]).slice(-5);
  const sender = (w) => (w.origin.kind === 'human' ? '' : w.origin.kind === 'module' ? w.origin.name || 'other' : w.origin.kind);
  const senderName = (w) => (!sender(w) ? t('studio.kind.human') : w.origin.kind !== 'module' ? t('studio.from.' + w.origin.kind) : w.origin.name ? app.title(w.origin.name) : t('studio.from.module'));
  const doer = (w) => (w.shape === 'talk' ? t('studio.kind.talk') : w.who || kind(w));
  const picks = () => [['talk', 'sessions'], ['job', 'worker'], ['flow', 'workflows'], ['assistant', 'assistant']].filter(([, m]) => app.runs(m));
  // cast says who gets an island: what waits and works first, then what ended here or in the last hour.
  function cast(all, key) {
    const live = all.filter((w) => w.state === 'needs' || ACTIVE.includes(w.state) || (w.state === 'failed' && w.once) || lately.has(w.key) || w.key === key);
    const rest = live.length ? all.filter((w) => !live.includes(w) && w.state === 'done' && w.end > Date.now() - HOUR) : [];
    const front = [...live.filter((w) => w.key === key), ...live.filter((w) => w.key !== key), ...rest];
    return { shown: front.slice(0, ISLES), more: live.length - Math.min(live.length, ISLES) };
  }
  function people(all, key) {
    const { shown } = cast(all, key);
    if (!shown.length) {
      scene.set(picks().map(([shape], i) => ({ key: 'pick:' + shape, shape, state: 'queued', steps: shape === 'flow' ? { done: 0, total: 8 } : null, title: t('studio.pick.' + shape), sub: t('studio.pick.' + shape + '.help'), from: '', crew: [], plain: true, order: i })), {}, { you: t('studio.kind.human'), quiet: true });
      return;
    }
    scene.set(shown.map((w) => ({ key: w.key, ...model(w), title: name(w), sub: w.state === 'needs' ? t('studio.state.needs') : plain(w), from: sender(w), crew: crewOf(w), order: w.created ?? w.since ?? 0 })),
      Object.fromEntries(shown.filter(sender).map((w) => [sender(w), senderName(w)])), { you: t('studio.kind.human') });
  }
  // passed lists what went from one to another, newest first; only what the modules' lists say.
  function passed(all) {
    const out = [];
    for (const w of all) {
      const say = (when, what, from, to) => { if (when) out.push({ at: when, what, from, to, w }); };
      if (w.created && w.shape !== 'talk') say(w.created, 'order', senderName(w), w.attempts[0]?.agent || doer(w));
      w.attempts.forEach((a, i) => { const b = w.attempts[i + 1]; if (b && a.agent && b.agent && a.agent !== b.agent) say(b.start ?? b.at, 'next', a.agent, b.agent); });
      if (w.state === 'needs') say(w.since, 'question', doer(w), t('studio.kind.human'));
      if (w.state === 'done' || w.state === 'failed') say(w.end, w.state === 'done' ? 'result' : 'failure', doer(w), senderName(w));
    }
    return out.sort((a, b) => b.at - a.at);
  }

  // room measures where the look goes and how tall the canvas is; the canvas covers the first part of the page only.
  let measured = 0;
  function measure() {
    cancelAnimationFrame(measured);
    measured = requestAnimationFrame(() => {
      if (gone || !place) return;
      const box = place.box();
      if (!box) return;
      view.style.setProperty('--room', box.h + 'px');
      scene.avoid(place.panes?.() ?? []);
      scene.aim({ x: box.x / Math.max(1, view.clientWidth), y: box.y / Math.max(1, box.h), fit: box.fit });
    });
  }
  const sized = new ResizeObserver(measure);
  sized.observe(view);
  const slot = (w) => h('span.st-slot', { 'aria-hidden': 'true' }, w && sign(model(w)));

  // --- Home.

  function homePlace() {
    const el = h('div.st-start');
    const decision = h('section.st-decision', { 'aria-live': 'polite' });
    const next = h('ul.st-next');
    const bar = h('header.st-bar');
    const heading = h('div');
    const views = h('div.st-switch', { role: 'group', 'aria-label': t('studio.view') });
    const left = h('div.sp-side.sp-left');
    const right = h('div.sp-side.sp-right');
    const down = h('button.sp-down', { type: 'button', onclick: () => dayBox.scrollIntoView({ behavior: wish.matches || quiet ? 'auto' : 'smooth', block: 'end' }) }, t('studio.day.hours'));
    const top = h('header.st-bar');
    const room = h('section.sp-room', {}, top, left, right, down);
    const card = h('section.sp-pane.sp-red', { 'aria-live': 'polite' });
    const others = h('section.sp-pane');
    const calm = h('section.sp-pane.sp-calm');
    const passing = h('section.sp-pane');
    const team = h('section.sp-pane');
    sized.observe(room);
    const paper = h('div');
    const mapBox = h('div.st-map', {}, paper);
    const dayBox = h('section.st-day');
    const lost = h('section.st-more');
    let flow = null;
    let hours = store.get('studio.hours') === '24' ? 24 : 4;

    // order puts the parts that are wanted into the page and leaves those that stay where they are.
    function order(wanted) {
      for (const child of [...el.children]) if (!wanted.includes(child)) child.remove();
      wanted.forEach((part, i) => { if (el.children[i] !== part) el.insertBefore(part, el.children[i] ?? null); });
    }

    function draw() {
      const all = works();
      const now = Date.now();
      for (const w of all) {
        if (ACTIVE.includes(before.get(w.key)) && ['done', 'failed', 'stopped'].includes(w.state)) {
          lately.set(w.key, now);
          setTimeout(() => { lately.delete(w.key); if (!gone) redraw(); }, LINGER);
        }
        before.set(w.key, w.state);
      }
      const needs = all.filter((w) => w.state === 'needs');
      const broken = all.filter((w) => w.state === 'failed' && w.once);
      const active = all.filter((w) => ACTIVE.includes(w.state));
      const ended = all.filter((w) => lately.has(w.key) && !ACTIVE.includes(w.state) && w.state !== 'needs' && !broken.includes(w));
      const running = active.filter((w) => w.state === 'working').length;
      const asking = reader.asking().length > 0 && !all.length;
      const chosen = store.get('studio.view');
      const asMap = chosen === 'map';
      const rows = [...needs.slice(1), ...broken];
      const idle = !needs.length && !broken.length && !active.length && !ended.length;
      view.dataset.light = night() ? 'night' : 'day';

      const first = needs[0];
      if (first && asMap) {
        const q = question(first);
        fill(decision, [first.key, first.since, q, who(first), first.ask, model(first)], () => [
          h('div.st-words', {}, ago('p.st-lead', first.since, (time) => (time ? t('studio.waits', { time }) : t('studio.waits.now'))),
            h(q.length > 60 ? 'h1.long' : 'h1', { title: q }, q),
            h('a.st-act', { href: first.ask.href }, ask(first)), h('p.st-who', {}, who(first))),
          slot(first)]);
      } else said.delete(decision);

      // The small solids can be drawn only in a part that is about to be on the page.
      if (asMap) keyed(next, rows.slice(0, NEXT), () => h('li'));
      if (asMap) rows.slice(0, NEXT).forEach((w, i) => {
        const li = next.children[i];
        li.dataset.state = w.state;
        fill(li, [w.state, w.since, w.ask, name(w), w.why], () => [sign(model(w)),
          h('div', {}, h('b', {}, w.state === 'needs' ? question(w) : name(w)), h('span', { title: w.why }, w.state === 'needs' ? who(w) : [t('studio.note.failed'), w.why].filter(Boolean).join(': '))),
          w.since ? ago('time', w.since, (time) => time) : h('time'),
          h('a.btn', { href: w.state === 'needs' ? w.ask.href : link(w), 'aria-label': `${w.state === 'needs' ? ask(w) : t('studio.look')}: ${name(w)}` }, w.state === 'needs' ? ask(w) : t('studio.look'))]);
      });

      const line = asking ? t('studio.asking') : active.length ? t(running ? 'studio.works' : 'studio.works.none', { n: running || active.length }) : t('studio.works.nobody');
      fill(heading, [line, Boolean(first), asMap, idle], () => [idle && !asMap ? null : h(first && asMap ? 'h2' : 'h1', {}, line)]);
      fill(views, [asMap], () => ['space', 'map'].map((v) => h('button', { type: 'button', 'aria-pressed': String((v === 'map') === asMap), onclick: () => { store.set('studio.view', v); redraw(); } }, t('studio.view.' + v))));

      scene.show(!asMap);
      if (!asMap) drawRoom({ all, first, rows, idle, asking });
      // The heading and the switch stand over the space or over the map.
      const over = asMap ? bar : top;
      if (heading.parentNode !== over) over.append(heading, views);
      const onMap = all.filter((w) => !w.seen);
      if (asMap && !flow) (flow = map(paper, onMap, { t, name: app.title, open: (w) => { location.hash = link(w); } })).pause(quiet);
      else if (asMap) flow.update(onMap);
      else if (flow) { flow.destroy(); flow = null; paper.replaceChildren(); }

      drawDay();
      const missing = reader.lost();
      fill(lost, [missing], () => [missing.length > 0 && h('p.small.mute', {}, t('home.lost', { names: missing.map(app.title).join(', ') }), ' ', h('button.btn.ghost', { type: 'button', onclick: () => reader.retry() }, t('retry'))), more]);
      const dayOn = dayBox.childElementCount > 0;
      order(asMap ? [first && decision, rows.length > 0 && next, bar, mapBox, dayOn && dayBox, lost].filter(Boolean) : [room, dayOn && dayBox, lost].filter(Boolean));
      down.hidden = !dayOn;
      measure();
    }

    const line = (w, title, sub, more) => {
      const a = h('a.sp-row', { href: link(w), onmouseenter: () => scene.hover(w.key), onmouseleave: () => scene.hover(null), onfocus: () => scene.hover(w.key), onblur: () => scene.hover(null) }, h('b', {}, title), h('span', {}, sub), more);
      a.dataset.work = w.key;
      a.dataset.state = w.state;
      return h('li', {}, a);
    };
    function drawRoom({ all, first, rows, idle, asking }) {
      const { shown, more: hidden } = cast(all, '');
      people(all, '');
      if (first) {
        const q = question(first);
        fill(card, [first.key, first.since, q, who(first), first.ask], () => [ago('p.sp-lead', first.since, (time) => (time ? t('studio.waits', { time }) : t('studio.waits.now'))),
          h('h2', { title: q }, q), h('p.sp-lead', {}, who(first)), h('a.st-act', { href: first.ask.href }, ask(first))]);
      }
      fill(others, [rows.slice(0, NEXT).map((w) => [w.key, w.state, w.since, w.ask, name(w), w.why])], () => [h('h2', {}, t('studio.rows')), h('ul', {}, rows.slice(0, NEXT).map((w) => line(w, w.state === 'needs' ? question(w) : name(w),
        w.state === 'needs' ? who(w) : [t('studio.note.failed'), w.why].filter(Boolean).join(': '), w.since && ago('time', w.since, (time) => time))))]);
      const done = all.filter((w) => w.state === 'done').length;
      fill(calm, [done, asking], () => [h('h1.sp-big', {}, asking ? t('studio.asking') : t('studio.calm')), h('p', {}, asking ? '' : done ? t('studio.calm.done', { n: done }) : t('studio.calm.help'))]);
      const news = passed(all).slice(0, 5);
      fill(passing, [news.map((p) => [p.w.key, p.at, p.what, p.from, p.to])], () => [h('h2', {}, t('studio.passed')), h('ol', {}, news.map((p) => line(p.w, name(p.w), [h('i', {}, t('studio.passed.' + p.what)), ` ${p.from} → ${p.to}`], h('time', {}, at(p.at)))))]);
      if (idle) fill(team, ['idle', picks().length], () => [h('h2', {}, t('studio.begin')), h('ul', {}, picks().map(([shape, m]) => h('li', {}, h('a.sp-row', { href: '#/m/' + m, onmouseenter: () => scene.hover('pick:' + shape), onmouseleave: () => scene.hover(null), onfocus: () => scene.hover('pick:' + shape), onblur: () => scene.hover(null) }, h('b', {}, t('studio.pick.' + shape)), h('span', {}, t('studio.pick.' + shape + '.help'))))))]);
      else {
        const busy = shown.filter((w) => ACTIVE.includes(w.state));
        fill(team, [busy.map((w) => [w.key, w.state, w.start, w.until, name(w), plain(w)]), hidden], () => [h('h2', {}, t('studio.team')), h('ul', {}, busy.map((w) => line(w, name(w), plain(w), w.state === 'working' && (w.start ?? w.since) ? ago('time', w.start ?? w.since, (time) => time) : null))),
          hidden > 0 && h('button.btn', { type: 'button', onclick: () => { store.set('studio.view', 'map'); redraw(); } }, t('studio.hidden', { n: hidden }))]);
        team.hidden = !busy.length;
      }
      if (idle) team.hidden = false;
      const lay = (box, parts) => { for (const c of [...box.children]) if (!parts.includes(c)) c.remove(); parts.forEach((p, i) => { if (box.children[i] !== p) box.insertBefore(p, box.children[i] ?? null); }); };
      lay(left, [first && card, idle && calm, rows.length > 0 && others].filter(Boolean));
      lay(right, idle ? [team, news.length > 0 && passing].filter(Boolean) : [news.length > 0 && passing, team].filter(Boolean));
    }
    const panes = () => [...left.children, ...right.children].map((p) => { const b = p.parentNode; return [b.offsetLeft + p.offsetLeft, b.offsetTop + p.offsetTop, b.offsetLeft + p.offsetLeft + p.offsetWidth, b.offsetTop + p.offsetTop + p.offsetHeight]; });
    // The look goes to the middle of what the panels leave free.
    function box() {
      if (!room.isConnected) return null;
      const [w, tall] = [room.clientWidth, room.clientHeight];
      const beside = left.offsetTop < tall * 0.5 && right.offsetWidth < w * 0.45;
      return { x: beside ? ((left.childElementCount ? left.offsetWidth : 0) + w - right.offsetWidth) / 2 : w / 2, y: beside ? tall * 0.49 : Math.max(150, left.offsetTop * 0.55), h: tall, fit: beside ? w - right.offsetWidth - (left.childElementCount ? left.offsetWidth : 0) - 60 : w };
    }

    // The rest of the old Home: numbers, modules, events.
    const under = h('div');
    const more = h('details.home-more', { ontoggle: () => { if (more.open) under.replaceChildren(...app.details()); else under.replaceChildren(); } }, h('summary', {}, t('home.more')), under);

    function drawDay() {
      const d = reader.day(hours);
      if (!d) return;
      const now = Date.now();
      const from = now - hours * HOUR;
      const to = Math.max(now + hours * HOUR * 0.08, Math.min(now + hours * HOUR * 0.35, ...works().filter((w) => w.state === 'limit' && w.until > now).map((w) => w.until + 6e4)));
      const x = (ms) => Math.min(1, Math.max(0, (ms - from) / (to - from)));
      const put = (el, a, b) => { el.style.setProperty('--a', x(a).toFixed(4)); if (b !== undefined) el.style.setProperty('--b', x(b).toFixed(4)); return el; };
      const lanes = d.lanes.map((l) => ({ ...l, last: Math.max(...l.bars.map((b) => b.to), ...l.marks.map((m) => m.at)) })).sort((a, b) => b.last - a.last).slice(0, 6);
      if (!lanes.length) { dayBox.replaceChildren(); said.delete(dayBox); return; }
      // A minute is as fine as the tape can be seen, so it is laid anew once a minute or on news.
      fill(dayBox, [Math.floor(now / 6e4), hours, lanes.map((l) => [l.key, l.name, l.bars.map((b) => [b.from, b.state, b.live]), l.marks.length])], () => {
        const step = hours > 6 ? 4 : 1;
        const marks = [];
        const first = new Date(from);
        first.setMinutes(0, 0, 0);
        for (let m = +first; m < to; m += HOUR) if (m >= from && new Date(m).getHours() % step === 0 && Math.abs(x(m) - x(now)) > 0.045) marks.push(put(h('span', {}, clock(m)), m));
        return [h('header', {}, h('h2', {}, t(hours > 6 ? 'studio.day' : 'studio.day.hours')), h('div.st-switch', { role: 'group', 'aria-label': t('studio.day.span') },
          [4, 24].map((n) => h('button', { type: 'button', 'aria-pressed': String(n === hours), onclick: () => { hours = n; store.set('studio.hours', String(n)); redraw(); } }, t('studio.day.' + n))))),
        h('div.st-tape', {}, h('div.st-hours', { 'aria-hidden': 'true' }, marks, put(h('span.st-now', {}, h('b', {}, clock(now))), now)), lanes.map((l) => {
          const bar = l.bars.findLast((b) => b.key) ?? {};
          const known = works().find((w) => w.key === bar.key);
          const shape = bar.shape ?? { talk: 'talk', flow: 'flow' }[l.kind] ?? 'job';
          const limit = known?.state === 'limit' && known.until > now;
          return h('a.st-lane', { href: known ? link(known) : l.kind === 'talk' ? '#/m/sessions' : '#/m/worker' }, h('span.st-name', {}, sign({ shape, state: l.bars.at(-1)?.state === 'open' ? 'stopped' : l.bars.at(-1)?.state ?? 'done', steps: known?.steps ?? null }), h('span', { title: l.name }, l.name || t('studio.who.none'))),
            h('span.st-track', {}, l.bars.map((b) => { const i = h('i.st-band', { title: [b.title, `${at(b.from)}–${b.live ? t('studio.now') : at(b.to)}`].filter(Boolean).join(', ') }); i.dataset.state = b.state; return put(i, b.from, b.to); }),
              limit && (() => { const i = h('i.st-band', { title: t('studio.note.limit', { at: at(known.until) }) }); i.dataset.state = 'limit'; return put(i, now, known.until); })(),
              l.marks.filter((m) => m.at >= from).map((m) => { const i = h('i.st-band.st-mark', { title: `${t('studio.state.' + m.state)}, ${at(m.at)}` }); i.dataset.state = m.state; return put(i, m.at, m.at); })));
        }))];
      });
    }
    return { key: '', el, draw, box, panes, still: () => flow?.pause(quiet), stop: () => flow?.destroy() };
  }

  // --- One work.

  function workPlace(key) {
    const el = h('article.st-start');
    const top = h('section.st-work');
    const steps = h('ol.st-steps');
    const paper = h('div');
    const way = h('div.st-path', {}, paper);
    const more = h('section.st-more');
    let info = null;
    let asked = '';
    let flow = null;

    async function read(w) {
      const sign = [w.key, w.state, w.since, w.steps?.done, w.attempts.length].join(' ');
      if (asked === sign) return;
      asked = sign;
      const got = await detail(w);
      if (gone || place?.el !== el || asked !== sign) return;
      info = got;
      draw();
    }

    async function stop(w) {
      const job = w.attempts.findLast((a) => a.job && ['queued', 'working', 'needs', 'limit'].includes(a.state))?.job;
      if (!job || !(await app.confirm(t('studio.stop.sure', { name: name(w) })))) return;
      const r = await pageContext('worker').cli('cancel', String(job));
      if (r.status !== 'ok') throw new Error((r.stderr || r.error || r.status).trim());
      await app.refresh();
    }

    function draw() {
      const w = works().find((x) => x.key === key);
      document.title = w ? `${name(w)} · Kombinat` : 'Kombinat';
      if (!w) {
        fill(top, ['none', reader.asking().length], () => [h('div.st-words', {}, h('a.st-back', { href: '#/' }, t('studio.back')), h('h1', {}, reader.asking().length ? t('studio.asking') : t('studio.gone')), h('p.st-note', {}, reader.asking().length ? '' : t('studio.gone.help'))), slot(null)]);
        for (const x of [steps, way, more]) x.remove();
        if (!top.isConnected) el.append(top);
        return measure();
      }
      if (w.once) reader.see(w);
      read(w);
      const running = w.attempts.some((a) => a.job && ['queued', 'working', 'needs', 'limit'].includes(a.state));
      const from = w.origin.kind === 'module' ? (w.origin.name ? app.title(w.origin.name) : t('studio.from.module')) : t('studio.from.' + w.origin.kind);
      const module = w.href.split('/')[2];
      fill(top, [w.state, w.title, w.who, w.since, w.start, w.until, w.ask, running, from], () => [
        h('div.st-words', {}, h('a.st-back', { href: '#/' }, t('studio.back')), h('h1', { tabIndex: -1 }, name(w)),
          h('p.st-note', {}, [t('studio.sent', { who: from, at: at(w.created) }), w.shape === 'talk' ? t('studio.who.talk', { name: w.who || t('studio.who.none') }) : w.who && t('studio.who.agent', { name: w.who }), w.model].filter(Boolean).join(' · ')),
          h('p.st-note', {}, h('span.st.' + w.state, {}, t('studio.state.' + w.state)), ['limit', 'failed'].includes(w.state) ? ` ${w.state === 'failed' ? w.why : note(w)}` : ''),
          timeOf(w),
          h('div.st-acts', {}, w.ask && h('a.st-act', { href: w.ask.href }, ask(w)),
            running && w.shape === 'job' && h('button.btn', { type: 'button', onclick: app.guarded(() => stop(w)) }, t('studio.stop')),
            h('a.btn', { href: w.href }, t('studio.open', { name: app.title(module) })))),
        slot(null)]);
      people(works(), key);

      const list = info?.steps?.filter((s) => !s.depth) ?? [];
      if (list.length) {
        keyed(steps, list.map((s) => ({ ...s, key: s.path })), () => h('li'));
        list.forEach((s, i) => {
          const li = steps.children[i];
          li.dataset.state = s.state;
          fill(li, [s.state, s.title, s.agent, s.start, s.end], () => [h('b', {}, s.title), h('span.st-note', {}, s.agent || (['start', 'review', 'gate'].includes(s.kind) || s.state === 'needs' ? t('studio.from.human') : '')),
            s.state === 'working' && s.start ? ago('span.st.working', s.start, (time) => time) : h('span.st.' + s.state, {}, s.start && s.end ? span(s.end - s.start) : t('studio.state.' + s.state))]);
        });
      }
      if (!list.length && w.shape !== 'flow') {
        // A conversation was open before it began to work; it never stood in a queue.
        const shown = w.shape === 'talk' ? { ...w, created: w.start ?? w.since } : w;
        if (flow) flow.update(shown, info);
        else (flow = path(paper, shown, info, { t, name: app.title })).pause(quiet);
      }
      fill(more, [info && [info.answer, info.asked, info.missing, info.cut, info.approval?.detail]], () => (info ? [
        info.answer && h('details', { open: true }, h('summary', {}, t('studio.answer')), h('pre.out', {}, info.answer), info.cut && h('p.small.mute', {}, t('studio.cut'))),
        info.asked && h('details', {}, h('summary', {}, t('studio.asked')), h('pre.out', {}, info.asked)),
        info.approval?.detail && h('details', {}, h('summary', {}, t('studio.approval')), h('pre.out', {}, info.approval.detail)),
        info.missing.length > 0 && h('p.small.mute', {}, t('home.lost', { names: info.missing.map(app.title).join(', ') }))] : []));
      const wanted = [top, list.length ? steps : w.shape !== 'flow' ? way : null, more.childElementCount ? more : null].filter(Boolean);
      for (const child of [...el.children]) if (!wanted.includes(child)) child.remove();
      wanted.forEach((part, i) => { if (el.children[i] !== part) el.insertBefore(part, el.children[i] ?? null); });
      measure();
    }
    // The place left free beside the words, or under them in a narrow window.
    function box() {
      const free = top.querySelector('.st-slot');
      if (!free) return null;
      let [x, y] = [0, 0];
      for (let e = free; e && e !== view; e = e.offsetParent) { x += e.offsetLeft; y += e.offsetTop; }
      return { x: x + free.offsetWidth / 2, y: y + free.offsetHeight * 0.41, h: top.offsetHeight, fit: Math.min(free.offsetWidth, free.offsetHeight) };
    }
    sized.observe(top);
    return { key, el, draw, box, still: () => flow?.pause(quiet), stop: () => flow?.destroy() };
  }

  // --- Going from one to the other: the words change, the space stays and the camera flies.

  function redraw() {
    if (!gone) place?.draw();
  }

  function go(key = '') {
    if (place && place.key === key) return redraw();
    const old = place;
    place = key ? workPlace(key) : homePlace();
    document.title = 'Kombinat';
    if (old) { old.stop(); old.el.replaceWith(place.el); } else view.append(place.el);
    scene.show(Boolean(key) || store.get('studio.view') !== 'map');
    place.draw();
    const spot = place.box();
    scene.focus(key, spot ? { x: spot.x / Math.max(1, view.clientWidth), y: spot.y / Math.max(1, spot.h), fit: spot.fit } : undefined);
    if (!old) scene.jump();
    if (old) {
      document.getElementById('main').scrollTo?.(0, 0);
      scrollTo(0, 0);
      // Back on Home the focus returns to the work one came from.
      const near = key ? place.el.querySelector('h1') : [...place.el.querySelectorAll('a[href]')].find((a) => a.getAttribute('href') === '#/work/' + encodeURIComponent(old.key));
      near?.focus({ preventScroll: true });
    }
  }

  const timer = setInterval(() => {
    if (document.hidden) return;
    for (const el of times.keys()) if (el.isConnected) count(el); else times.delete(el);
  }, 1000);
  // The tape and the hours move also when nothing happens.
  const slow = setInterval(() => { if (!document.hidden) redraw(); }, 60000);

  return {
    root, go, update: redraw,
    still: (on) => { quiet = on; scene.pause(on); place?.still(); },
    stop: () => { gone = true; clearInterval(timer); clearInterval(slow); sized.disconnect(); place?.stop(); scene.destroy(); },
  };
}
