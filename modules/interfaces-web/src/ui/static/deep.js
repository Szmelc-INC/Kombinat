// The page of a work that has several steps or passed through several agents: a space with the human as the core in the
// middle, each step an island around it and light along what passes from one to the next. space.js draws; this file says
// what is there and writes the same beside it. A click on a step opens what its agent says, with a box to write to it: agent.js.
// A work of one step has the plain page in studio.js.
import { agentPane, turns } from '/static/agent.js';
import { h, t } from '/static/lib.js';
import { space } from '/static/space.js';

const ISLES = 8; // steps the space has room for; the list beside it has all
const HUMAN = ['start', 'review', 'gate'];

export const deep = (w) => (w.shape === 'flow' ? (w.steps?.total ?? 2) > 1 : new Set(w.attempts.map((a) => a.agent).filter(Boolean)).size > 1);

// stepsOf gives the steps of a workflow, or the attempts of a job that went from agent to agent, each with those before it.
export function stepsOf(w, info) {
  const list = w.shape === 'flow' ? (info?.steps ?? []).filter((s) => !s.depth)
    : w.attempts.map((a, i) => ({ path: 'try' + i, title: a.agent, agent: a.model ?? '', kind: 'agent', state: a.state, start: a.start, end: a.end, waitsFor: [], why: a.error ?? '', answer: '', job: a.job, status: '' }));
  return list.map((s, i) => {
    const earlier = list.slice(0, i);
    // What still waits names its steps. For what has begun the hours tell: the last one before it that had ended, so
    // steps side by side come from the same one.
    let after = s.waitsFor.length ? earlier.filter((e) => s.waitsFor.includes(e.title)) : [];
    if (!after.length && s.start) after = earlier.filter((e) => e.end && e.end <= s.start).slice(-1);
    else if (!after.length) after = earlier.slice(-1);
    return { ...s, after: after.map((e) => e.path), human: HUMAN.includes(s.kind) };
  });
}

// deepPlace: tools are the writers of studio.js {fill, name, ask, sent, timeOf, ago, span, title, stop, more, read, borrow}.
export function deepPlace(key, tools) {
  const { fill } = tools;
  const el = h('article.st-start.sp-on');
  const top = h('header.sp-head');
  const left = h('div.sp-side.sp-left');
  const right = h('div.sp-side.sp-right');
  const room = h('section.sp-room', {}, top, left, right);
  const card = h('section.sp-pane', { 'aria-live': 'polite' });
  const one = h('section.sp-pane.sp-step');
  const list = h('section.sp-pane');
  const more = h('section.st-more');
  right.append(list);
  left.append(card);
  el.append(room);
  let info = null;
  let steps = [];
  let picked = null;
  let measured = 0;
  let scene = null;

  const agent = agentPane({ fill, borrow: tools.borrow, title: tools.title, close: () => pick(null) });

  const rows = () => [...list.querySelectorAll('[data-work]')];
  function pick(path) {
    const left = picked;
    picked = path && path !== picked ? path : null;
    draw();
    scene.focus(picked, box());
    if (agent.el.isConnected) agent.focus();
    else if (!picked) rows().find((r) => r.dataset.work === left)?.focus({ preventScroll: true });
  }

  // box is the middle of what the panels leave free, as parts of the canvas.
  function box() {
    const [w, tall] = [Math.max(1, room.clientWidth), Math.max(1, room.clientHeight)];
    const beside = left.offsetTop < tall * 0.5 && right.offsetWidth < w * 0.45;
    return beside ? { x: (left.offsetLeft + left.offsetWidth + right.offsetLeft) / 2 / w, y: 0.52, fit: right.offsetLeft - left.offsetLeft - left.offsetWidth - 60 }
      : { x: 0.5, y: Math.max(150, left.offsetTop * 0.58) / tall, fit: w };
  }
  function measure() {
    cancelAnimationFrame(measured);
    measured = requestAnimationFrame(() => {
      if (!room.isConnected || !scene) return;
      scene.avoid([left, right].flatMap((side) => [...side.children].map((p) => [side.offsetLeft + p.offsetLeft, side.offsetTop + p.offsetTop, side.offsetLeft + p.offsetLeft + p.offsetWidth, side.offsetTop + p.offsetTop + p.offsetHeight])));
      scene.aim(box());
    });
  }
  const sized = new ResizeObserver(measure);

  const word = (s) => t('studio.state.' + s.state);
  const who = (s) => (s.human ? t('studio.kind.human') : s.agent);
  const length = (s) => (s.state === 'working' && s.start ? tools.ago('time', s.start, (time) => time) : h('time', {}, s.start && s.end ? tools.span(s.end - s.start) : ''));

  function draw() {
    const w = tools.work(key);
    if (!w) return;
    document.title = `${tools.name(w)} · Kombinat`;
    tools.read(w, (got) => { info = got; draw(); });
    steps = stepsOf(w, info);
    if (!steps.some((s) => s.path === picked) && picked) { picked = null; scene.focus(null, box()); }

    fill(top, [w.title], () => [h('a.st-back', { href: '#/' }, t('studio.back')), h('h1', { tabIndex: -1 }, tools.name(w))]);
    const stops = w.shape === 'job' && tools.stops(w); // a workflow is stopped on its own page
    card.classList.toggle('sp-red', w.state === 'needs');
    fill(card, [w.state, w.who, w.start, w.until, w.ask, w.why, stops, tools.sent(w)], () => [h('p.sp-lead', {}, h('span.st.' + w.state, {}, t('studio.state.' + w.state)), w.why && w.state === 'failed' ? ` ${w.why}` : ''),
      tools.timeOf(w), h('p', {}, tools.sent(w)),
      w.ask && h('a.st-act', { href: w.ask.href }, tools.ask(w)),
      h('div.st-acts', {}, stops && h('button.btn', { type: 'button', onclick: tools.stop(w) }, t('studio.stop')), h('a.btn', { href: w.href }, t('studio.open', { name: tools.title(w.href.split('/')[2]) })))]);

    fill(list, [picked, steps.map((s) => [s.path, s.state, s.title, s.agent, s.start, s.end])], () => [h('h2', {}, t(w.shape === 'flow' ? 'studio.deep.steps' : 'studio.deep.agents')), !steps.length && h('p', {}, t('studio.asking')), h('ol', {}, steps.map((s) => {
      const b = h('button.sp-row', { type: 'button', 'aria-pressed': String(s.path === picked), onclick: () => pick(s.path), onmouseenter: () => scene.hover(s.path), onmouseleave: () => scene.hover(null), onfocus: () => scene.hover(s.path), onblur: () => scene.hover(null) },
        h('b', {}, s.title), h('span', {}, h('i', {}, word(s)), who(s) ? ` · ${who(s)}` : ''), length(s));
      b.dataset.work = s.path;
      b.dataset.state = s.state;
      return h('li', {}, b);
    }))]);

    const s = steps.find((x) => x.path === picked);
    const all = w.shape === 'flow' ? info?.steps ?? [] : steps;
    const talks = Boolean(s) && turns(s, all, w.attempts, w.title).length > 0;
    left.classList.toggle('ag-on', talks);
    if (talks) {
      if (!agent.el.isConnected) left.append(agent.el);
      agent.show({ work: w, run: w.shape === 'flow' ? info?.run : null, step: s, all });
    } else if (agent.el.isConnected) agent.hide();
    if (s && !talks) {
      fill(one, [s.path, s.state, s.why, s.answer, s.start, s.end], () => [h('h2', {}, s.title), h('p.sp-lead', {}, h('span.st.' + s.state, {}, word(s)), who(s) ? ` · ${who(s)}` : ''),
        s.after.length > 0 && h('p', {}, t('studio.deep.after', { names: steps.filter((x) => s.after.includes(x.path)).map((x) => x.title).join(', ') })),
        s.why && h('p', {}, s.why), s.answer && h('pre.out', { tabIndex: 0 }, s.answer), h('button.btn', { type: 'button', onclick: () => pick(null) }, t('studio.deep.all'))]);
      if (!one.isConnected) left.append(one);
    } else one.remove();
    fill(more, tools.moreSign(info), () => tools.more(info));
    if (more.childElementCount && !more.isConnected) el.append(more);

    // The part of a long work around what goes on now.
    const now = Math.max(0, steps.findLastIndex((x) => !['queued', 'done'].includes(x.state)), steps.findLastIndex((x) => x.state === 'done'), steps.findIndex((x) => x.path === picked));
    const from = Math.max(0, Math.min(now - ISLES + 3, steps.length - ISLES));
    const shown = steps.slice(from, from + ISLES);
    const last = steps.at(-1);
    const sender = w.origin.kind === 'human' ? '' : w.origin.name || w.origin.kind;
    scene.set(shown.map((x, i) => ({ key: x.path, shape: x.kind === 'agent' || w.shape !== 'flow' ? 'job' : x.human ? 'talk' : 'flow', state: x.state, steps: null, title: x.title, sub: x.state === 'needs' ? word(x) : [who(x), word(x)].filter(Boolean).join(' · '),
      from: x.after.length ? '' : sender, after: x.after, human: x.human, out: x === last && w.state === 'done', order: i })), sender ? { [sender]: tools.from(w) } : {}, { you: t('studio.kind.human') });
    measure();
  }

  scene = space(room, { reduced: tools.reduced, far: true, open: (path) => pick(path), over: (path) => { for (const r of rows()) r.classList.toggle('sp-hot', r.dataset.work === path); } });
  sized.observe(room);
  sized.observe(left);
  // Esc closes the step from anywhere on the page, but not from a panel of the whole window or a picture over it.
  const escape = (e) => { if (e.key === 'Escape' && picked && !e.defaultPrevented && el.isConnected && (e.target === document.body || el.contains(e.target))) pick(null); };
  document.addEventListener('keydown', escape);
  return { key, el, deep: true, draw, still: () => scene.pause(tools.quiet()), stop: () => { cancelAnimationFrame(measured); document.removeEventListener('keydown', escape); sized.disconnect(); agent.stop(); scene.destroy(); } };
}
