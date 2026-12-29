// Home answers two questions: what waits for the human, and what works now. The answers come from
// the modules' own lists; a module that is missing or off is left out, one that fails or is invalid is named.
// Every question to a module is a logged run, so a list is read again only after events of its module.
import { h, pageContext, panel, status, store, t, when } from '/static/lib.js';

const MOST = 5; // cards of one kind
const SLOW = 15000; // ms until a module counts as silent
const SEEN = 200; // failures remembered as opened

const list = async (ctx, ...args) => {
  const r = await ctx.cli('--json', 'list', ...args);
  if (r.status !== 'ok' || r.truncated) throw new Error(r.error || r.stderr || r.status);
  return JSON.parse(r.stdout);
};
// What is asked, by module. The key is also the prefix of the events that make an answer old.
const SOURCES = {
  approvals: async (ctx) => (await ctx.api({ op: 'list', state: 'pending' })).requests,
  assistant: async (ctx) => (await ctx.api({ op: 'talks' })).talks,
  workflows: async (ctx) => (await ctx.api({ op: 'list' })).runs,
  sessions: async (ctx) => (await ctx.api({ op: 'list' })).sessions,
  worker: (ctx) => list(ctx, '--limit', '100'),
  dispatcher: (ctx) => list(ctx, '--status', 'all', '--limit', '100'),
};

const known = new Map(); // module: its last answer, null when it failed; survives leaving the page

const seen = () => {
  try {
    const own = JSON.parse(store.get('seen') ?? '[]');
    return Array.isArray(own) ? own : [];
  } catch { return []; }
};
const see = (key) => store.set('seen', JSON.stringify([...new Set([...seen(), key])].slice(-SEEN)));

const page = (name, id) => `#/m/${name}` + (id ? '/' + id : '');
const newest = (a, b) => String(b.at ?? '').localeCompare(String(a.at ?? ''));

// waiting lists what only the human can move on: {kind, key, title, note, at, href, once}.
export function waiting(got, since, opened = []) {
  const rows = (name) => got[name] ?? [];
  const recent = (at) => Boolean(at) && new Date(at) >= since;
  const old = (key) => opened.includes(key);
  const cards = [
    rows('approvals').map((r) => ({ kind: 'approval', key: `approval:${r.id}`, title: r.title, note: r.requester, at: r.created_at, href: page('approvals') })),
    rows('assistant').filter((c) => c.waiting > 0).map((c) => ({ kind: 'action', key: `talk:${c.conversation}`, title: c.last, note: t('home.actions', { n: c.waiting }), at: c.updated_at, href: page('assistant', encodeURIComponent(c.conversation)) })),
    // A step that waits for a stamp stands among the approvals already.
    rows('workflows').flatMap((r) => (r.waits ?? []).filter((w) => w.what !== 'draft' && !(w.what === 'stamp' && got.approvals))
      .map((w) => ({ kind: 'step', key: `run:${r.id}:${w.step ?? ''}`, title: w.title || r.title, note: w.title ? r.title : '', at: r.changed_at, href: page('workflows') }))),
    rows('sessions').filter((s) => s.status === 'waiting').map((s) => ({ kind: 'session', key: `session:${s.id}`, title: s.title, note: [s.project, s.reason].filter(Boolean).join(' · '), at: s.since, href: page('sessions') })),
  ];
  // Work the dispatcher sent is judged by the dispatch: a failed job may run again with another agent.
  const sent = new Set(rows('dispatcher').flatMap((d) => (d.attempts ?? []).map((a) => a.job)));
  // Jobs of these modules are told by the module itself.
  const told = ['workflows', 'assistant'].filter((n) => got[n]).map((n) => 'module:' + n);
  const failed = [
    ...rows('worker').filter((j) => j.state === 'failed' && !sent.has(j.id) && !told.includes(j.requested_by))
      .map((j) => ({ key: `job:${j.id}`, title: j.title, note: [j.agent, j.error].filter(Boolean).join(' · '), at: j.finished_at, href: page('worker', j.id) })),
    ...rows('dispatcher').filter((d) => d.status === 'failed' && !told.includes(d.requested_by))
      .map((d) => ({ key: `dispatch:${d.id}`, title: d.title, note: d.reason, at: d.finished_at, href: page('worker', d.attempts?.findLast((a) => a.job)?.job) })),
    ...rows('workflows').filter((r) => r.status === 'failed').map((r) => ({ key: `failed-run:${r.id}`, title: r.title, note: r.error, at: r.finished_at, href: page('workflows') })),
  ].filter((c) => recent(c.at) && !old(c.key)).map((c) => ({ ...c, kind: 'failed', once: true }));
  return [...cards, failed].map((group) => group.sort(newest));
}

// working lists what runs or is about to: {key, state, kind, title, note, at, href}.
export function working(got) {
  const rows = (name) => got[name] ?? [];
  const told = ['workflows', 'assistant'].filter((n) => got[n]).map((n) => 'module:' + n);
  return [
    ...rows('workflows').filter((r) => r.status === 'running' && !(r.waits ?? []).length)
      .map((r) => ({ key: `run:${r.id}`, state: 'working', kind: 'step', title: r.title, note: t('home.steps', { done: r.done, total: r.total }), at: r.started_at, href: page('workflows') })),
    ...rows('assistant').filter((c) => c.pending).map((c) => ({ key: `talk:${c.conversation}`, state: 'working', kind: 'assistant', title: c.last, note: '', at: c.updated_at, href: page('assistant', encodeURIComponent(c.conversation)) })),
    ...rows('worker').filter((j) => ['running', 'queued'].includes(j.state) && !told.includes(j.requested_by))
      .map((j) => ({ key: `job:${j.id}`, state: j.state === 'running' ? 'working' : 'idle', kind: j.state === 'running' ? 'job' : 'queued', title: j.title, note: j.agent, at: j.started_at ?? j.created_at, href: page('worker', j.id) })),
    ...rows('dispatcher').filter((d) => d.status === 'waiting').map((d) => ({ key: `dispatch:${d.id}`, state: 'idle', kind: 'noagent', title: d.title, note: d.reason, at: d.created_at, href: page('worker') })),
    // A conversation a program started is the job above.
    ...rows('sessions').filter((s) => s.status === 'working' && !(got.worker && /^sdk/.test(s.entrypoint ?? '')))
      .map((s) => ({ key: `session:${s.id}`, state: 'working', kind: 'session', title: s.title, note: s.project, at: s.since, href: page('sessions') })),
  ].sort((a, b) => (a.state === 'idle') - (b.state === 'idle'));
}

// stale names the sources whose answer the new events made old. Runs are left out: asking is a run.
export function stale(events, names) {
  const acts = events.map((e) => e.action).filter((a) => a !== 'core.module.run');
  return acts.some((a) => a.startsWith('core.module.')) ? names : names.filter((n) => acts.some((a) => a.startsWith(n + '.')));
}

// app: running(), invalid() and title(name) of modules, failedHours, onEvents, keepFocus, and details(), the
// numbers, modules and events below the answers.
export function home(root, app) {
  const waits = h('div', { 'aria-live': 'polite' });
  const works = h('div');
  const note = h('p.small.mute');
  const under = h('div');
  const more = h('details.first.home-more', { open: store.get('home.more') === '1', ontoggle: () => { store.set('home.more', more.open ? '1' : '0'); drawUnder(); } },
    h('summary', {}, t('home.more')), under);
  root.replaceChildren(h('h1', {}, t('nav.home')), waits, works, note, more);
  let gone = false;
  const turns = {};
  const names = () => Object.keys(SOURCES).filter((n) => app.running().includes(n));

  async function read(asked) {
    await Promise.all(asked.map(async (n) => {
      const turn = turns[n] = (turns[n] ?? 0) + 1;
      let timer;
      const late = new Promise((_, no) => { timer = setTimeout(() => no(new Error('timeout')), SLOW); });
      let answer = null;
      try {
        answer = await Promise.race([SOURCES[n](pageContext(n)), late]);
      } catch { /* named below the lists */ }
      clearTimeout(timer);
      if (gone || turn !== turns[n]) return;
      known.set(n, Array.isArray(answer) ? answer : null);
      draw();
    }));
  }

  const clock = (at) => {
    const text = at ? when(at) : '';
    return text.slice(0, 10) === when(Date.now()).slice(0, 10) ? text.slice(11, 16) : text.slice(0, 16);
  };
  const row = (mark, c, button) => h('li', {}, mark, h('div.grow', {}, h('div.home-title', {}, c.title || t('home.untitled')), c.note && h('div.small.mute.home-note', { title: c.note }, c.note)),
    h('time', {}, clock(c.at)), button);

  function draw() {
    const asked = names();
    const got = Object.fromEntries(asked.map((n) => [n, known.get(n)]));
    const open = asked.filter((n) => !known.has(n));
    const groups = waiting(got, new Date(Date.now() - app.failedHours * 3600e3), seen());
    const cards = groups.flatMap((g) => g.slice(0, MOST).map((c) => row(status(c.once ? 'failed' : 'needs', t('home.kind.' + c.kind)), c,
      h('a.btn', { href: c.href, 'aria-label': `${t('home.do.' + c.kind)}: ${c.title}`, onclick: () => { if (c.once) see(c.key); } }, t('home.do.' + c.kind))))
      .concat(g.length > MOST ? h('li', {}, h('a.grow', { href: g[MOST].href.split('/').slice(0, 3).join('/') }, t('home.rest', { n: g.length - MOST, kind: t('home.kind.' + g[0].kind) }))) : []));
    const now = working(got);
    const failed = asked.filter((n) => known.get(n) === null);
    const lost = [...failed, ...Object.keys(SOURCES).filter((n) => app.invalid().includes(n))];
    const none = asked.length + lost.length === 0 ? t('home.unknown') : open.length ? t('home.asking') : null;
    const total = groups.reduce((n, g) => n + g.length, 0);
    app.keepFocus(root, () => {
      waits.replaceChildren(panel(t('home.waits') + (total ? `: ${total}` : ''), cards.length ? h('ul.rows.home-rows', {}, cards)
        : h('p.empty', {}, none ?? t(lost.length ? 'home.nothing.lost' : 'home.nothing'))));
      works.replaceChildren(panel(t('home.works') + (now.length ? `: ${now.length}` : ''), now.length ? h('ul.rows.home-rows', {}, now.map((c) => row(status(c.state, t('home.now.' + c.kind)), c,
        h('a.btn.ghost', { href: c.href, 'aria-label': `${t('home.open')}: ${c.title}` }, t('home.open')))))
        : h('p.empty', {}, none ?? t('home.idle'))));
      note.replaceChildren(lost.length ? t('home.lost', { names: lost.map(app.title).join(', ') }) + ' ' : '',
        failed.length ? h('button.btn.ghost', { type: 'button', onclick: () => read(failed) }, t('retry')) : '');
    });
  }

  function drawUnder() {
    if (more.open) app.keepFocus(under, () => under.replaceChildren(...app.details()));
    else under.replaceChildren();
  }

  draw();
  drawUnder();
  read(names());
  const off = app.onEvents((events) => {
    drawUnder();
    const old = stale(events, names());
    if (old.length) read(old);
    if (events.some((e) => e.action.startsWith('core.module.') && e.action !== 'core.module.run')) draw();
  });
  return () => { gone = true; off(); };
}
