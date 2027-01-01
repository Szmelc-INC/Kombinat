// What Home shows, as data: one piece of work is one entry, whichever modules know a part of it. No DOM here.
// The rules are pure (works, day, counts); reader() asks the modules and detail() reads one work's words.
// Every question to a module is a logged run, so a list is read again only after events of its module.
// All times are epoch milliseconds or null: modules answer in text, and a damaged date must not break a page.
import { call, pageContext, store } from '/static/lib.js';

const HOUR = 3600e3;
const SLOW = 15000; // ms until a module counts as silent
const SEEN = 200; // failures remembered as opened
const TALKS_MS = 45000; // a conversation that begins to work sends no event, so its list is asked again this often
const DAY_PAGES = 10; // of 1000 events each
const DETAILS = 40; // works whose words are kept

const list = async (ctx, ...args) => {
  const r = await ctx.cli('--json', 'list', ...args);
  if (r.status !== 'ok' || r.truncated) throw new Error(r.error || r.stderr || r.status);
  return JSON.parse(r.stdout);
};
// What is asked, by module. The key is also the prefix of the events that make an answer old.
export const SOURCES = {
  approvals: async (ctx) => (await ctx.api({ op: 'list', state: 'pending' })).requests,
  assistant: async (ctx) => (await ctx.api({ op: 'talks' })).talks,
  workflows: async (ctx) => (await ctx.api({ op: 'list' })).runs,
  sessions: async (ctx) => (await ctx.api({ op: 'list' })).sessions,
  worker: (ctx) => list(ctx, '--limit', '100'),
  dispatcher: (ctx) => list(ctx, '--status', 'all', '--limit', '100'),
};

// --- Small parts.

const TOKEN = /^wf(\d+)-[0-9a-f]{10}\s+/; // how workflows finds its job again; never shown
const TURN = 'assistant turn '; // a turn of a conversation with the assistant, not work it sent
const ASKED = /^Run agent (\S+)(?: with tools \S+)?: /; // how the worker words its requests
const RANK = ['needs', 'working', 'limit', 'queued', 'failed', 'done', 'stopped'];
const ENDED = ['done', 'failed', 'stopped'];

const ms = (at) => {
  const n = typeof at === 'number' ? at : Date.parse(at ?? '');
  return Number.isFinite(n) && n > 0 ? n : null;
};
const bare = (title) => String(title ?? '').replace(TOKEN, '');
const page = (name, id) => `#/m/${name}` + (id ? '/' + encodeURIComponent(id) : '');
const folder = (dir) => String(dir ?? '').split(/[\\/]/).filter(Boolean).at(-1) ?? '';
const number = (v) => (/^#?\d+$/.test(String(v ?? '')) ? Number(String(v).replace('#', '')) || null : null);

const KINDS = { assistant: 'assistant', dispatcher: 'dispatcher', schedule: 'schedule', workflows: 'workflow' };
function origin(actor) {
  const name = String(actor ?? '').replace(/^(module|core):/, '');
  if (['', 'cli', 'web', 'tui'].includes(actor ?? '')) return { kind: 'human', name };
  return { kind: KINDS[name] ?? 'module', name };
}

// jobState reads a state of the worker, or the dispatcher's word for it. A limit is no state of its own there.
function jobState(j, now) {
  switch (j.state) {
    case 'pending_approval': return 'needs';
    case 'running': return 'working';
    case 'queued': return ms(j.not_before) > now ? 'limit' : 'queued';
    case 'failed': return j.limit && ms(j.limit_until) > now ? 'limit' : 'failed';
    case 'done': return 'done';
    case 'limited': return 'limit';
    case 'refused': case 'gone': return 'failed';
    case 'cancelled': return 'stopped';
    default: return 'queued';
  }
}

const jobTry = (j, now) => ({ job: j.id, agent: j.agent ?? '', model: j.model ?? '', state: jobState(j, now), at: ms(j.created_at), start: ms(j.started_at), end: ms(j.finished_at),
  until: ms(j.not_before) ?? ms(j.limit_until), approval: j.approval || null, error: j.error ?? '' });

// since is when the work came into the state it is in now.
const since = (w) => (w.state === 'working' ? w.start : ENDED.includes(w.state) ? w.end : null) ?? w.start ?? w.created;

function jobUnit(j, now) {
  const a = jobTry(j, now);
  return { id: `job:${j.id}`, state: a.state, title: bare(j.title), actor: j.requested_by, created: a.at, start: a.start, end: a.end, until: a.state === 'limit' ? a.until : null,
    resumes: a.state === 'limit' && j.state === 'queued', attempts: [a], why: j.error ?? '', task: number(j.task), session: j.session || null };
}

// The state is the job's: the dispatcher looks at its jobs only every few minutes. Its own word counts for what the
// worker cannot know: that nobody took the work yet, and that a failed job will be tried by another agent.
function dispatchUnit(d, jobs, now) {
  const attempts = (d.attempts ?? []).map((a) => (jobs.has(a.job) ? jobTry(jobs.get(a.job), now)
    : { job: a.job || null, agent: a.agent ?? '', model: a.params?.model ?? '', state: jobState({ state: a.job_state }, now), at: ms(a.at), start: null, end: null, until: ms(a.limit_until), approval: null, error: a.error ?? '' }));
  const last = attempts.at(-1);
  const mine = jobs.get(last?.job);
  let state = { done: 'done', failed: 'failed', cancelled: 'stopped' }[d.status];
  let until = null;
  if (d.status === 'waiting') {
    state = last?.state === 'limit' || mine?.limit ? 'limit' : 'queued';
    until = ms(d.next_try);
  } else if (d.status === 'sent') {
    state = last?.state ?? 'queued';
    if (mine?.state === 'failed' && mine.limit) state = 'limit';
    else if (state === 'failed' && !d.forced && !d.continues) state = 'queued';
    if (state === 'limit') until = last.until;
  }
  return { id: `dispatch:${d.id}`, state: state ?? 'queued', title: bare(d.title), actor: d.requested_by, created: ms(d.created_at), start: last?.start ?? null, end: ms(d.finished_at) ?? last?.end ?? null, until,
    resumes: state === 'limit', attempts, why: d.reason || last?.error || '', task: number(d.task), session: mine?.session || null };
}

// glue joins units that are tries of one thing: the same task, or turns of one kept conversation.
function glue(units) {
  const up = new Map(units.map((u) => [u, u]));
  const top = (u) => { while (up.get(u) !== u) u = up.get(u); return u; };
  const by = new Map();
  for (const u of units) {
    for (const tag of [u.task && 'task:' + u.task, u.session && 'chat:' + u.session]) {
      if (!tag) continue;
      if (by.has(tag)) up.set(top(u), top(by.get(tag)));
      else by.set(tag, u);
    }
  }
  const groups = new Map();
  for (const u of units) groups.set(top(u), [...(groups.get(top(u)) ?? []), u]);
  return [...groups.values()];
}

const stamp = (id, job, title, got) => ({ kind: 'approval', verb: 'stamp', id: id || null, title, n: 1, href: Array.isArray(got.approvals) ? page('approvals') : page('worker', job) });

// --- The rules.

// works answers what is going on, most urgent first: everything unfinished, and what ended within `hours`.
// got holds a module's list, or null or nothing when it gave none; opened are the `see` keys the human opened.
export function works(got, now = Date.now(), opened = [], hours = 24) {
  got = got ?? {};
  now = +new Date(now);
  const rows = (name) => (Array.isArray(got[name]) ? got[name].filter((x) => x && typeof x === 'object') : []);
  const has = (name) => Array.isArray(got[name]);
  const jobs = new Map(rows('worker').map((j) => [j.id, j]));
  const runs = new Map(rows('workflows').map((r) => [r.id, r]));
  const out = [];
  const make = (w) => {
    const asks = w.asks ?? [];
    const state = asks.length ? 'needs' : w.state;
    const full = { model: '', steps: null, approval: null, attempts: [], start: null, end: null, until: null, resumes: false, why: '', task: null, run: null, see: w.key, ...w, state, asks, ask: asks[0] ?? null };
    if (!ENDED.includes(state)) full.end = null;
    full.since = w.since ?? since(full);
    full.seen = state === 'failed' && (opened.includes(full.see) || opened.includes(full.key));
    full.once = state === 'failed' && !full.seen;
    out.push(full);
    return full;
  };

  // Units of the worker and the dispatcher; those of a known run are its attempts.
  const parts = new Map();
  const units = [];
  const sent = new Set();
  const place = (u, raw) => {
    const run = Number(TOKEN.exec(raw.title ?? '')?.[1]);
    if (runs.has(run) && ['module:workflows', 'module:dispatcher'].includes(raw.requested_by)) parts.set(run, [...(parts.get(run) ?? []), u]);
    else units.push(u);
  };
  for (const d of rows('dispatcher')) {
    for (const a of d.attempts ?? []) sent.add(a.job);
    place(dispatchUnit(d, jobs, now), d);
  }
  for (const j of jobs.values()) {
    if (sent.has(j.id)) continue;
    // The assistant tells its own turns; what it sent to an agent it never mentions again.
    if (j.requested_by === 'module:assistant' && String(j.title).startsWith(TURN)) {
      if (has('assistant') || ENDED.includes(jobState(j, now))) continue;
      units.push({ ...jobUnit(j, now), title: '', shape: 'assistant' });
    } else place(jobUnit(j, now), j);
  }

  const old = (a, b) => (a.created ?? 0) - (b.created ?? 0);
  for (const group of glue(units)) {
    group.sort(old);
    const u = group.filter((x) => !ENDED.includes(x.state)).at(-1) ?? group.at(-1);
    const last = u.attempts.at(-1);
    const job = u.attempts.findLast((a) => a.job)?.job;
    make({ key: u.task ? `task:${u.task}` : group[0].id, see: u.id, shape: u.shape ?? 'job', state: u.state, title: u.title, who: last?.agent ?? '', model: last?.model ?? '', origin: origin(u.actor),
      created: u.created, start: u.start, end: u.end, until: u.until, resumes: u.resumes, why: u.why, task: u.task, approval: last?.approval ?? null, attempts: group.flatMap((x) => x.attempts),
      asks: u.state === 'needs' ? [stamp(last?.approval, last?.job, u.title, got)] : [], href: page('worker', job) });
  }

  for (const r of runs.values()) {
    if (r.status === 'draft') continue;
    const mine = (parts.get(r.id) ?? []).sort(old);
    const active = r.status === 'running' ? mine.filter((u) => !ENDED.includes(u.state)) : [];
    const attempts = mine.flatMap((u) => u.attempts.map((a) => ({ ...a, title: u.title })));
    const current = (active.find((u) => u.state === 'working') ?? active[0] ?? mine.at(-1))?.attempts.at(-1);
    const asks = ['running', 'paused'].includes(r.status) ? (r.waits ?? []).filter((w) => w && w.what !== 'draft').map((w) => (w.what === 'stamp'
      ? { ...stamp(w.approval, null, w.title ?? '', got), href: has('approvals') ? page('approvals') : page('workflows') }
      : { kind: 'step', verb: w.what === 'failed' ? 'retry' : w.what, id: w.step ?? null, title: w.title ?? '', n: 1, href: page('workflows') })) : [];
    // The run's own list may be older than the worker's.
    for (const a of active.map((u) => u.attempts.at(-1)).filter((x) => x?.state === 'needs')) {
      const same = asks.find((x) => x.kind === 'approval' && (x.id === a.approval || !x.id));
      if (same) same.id ??= a.approval;
      else asks.push(stamp(a.approval, a.job, '', got));
    }
    const all = (state) => active.length > 0 && active.every((u) => u.state === state);
    const limit = all('limit');
    make({ key: `run:${r.id}`, see: `failed-run:${r.id}`, shape: 'flow', run: r.id, title: r.title || r.workflow || '', who: current?.agent || folder(r.dir), model: current?.model ?? '', origin: origin(r.created_by),
      state: { running: limit ? 'limit' : all('queued') ? 'queued' : 'working', done: 'done', failed: 'failed' }[r.status] ?? 'stopped', paused: r.status === 'paused',
      created: ms(r.created_at), start: ms(r.started_at), end: ms(r.finished_at), since: asks.length || r.status === 'paused' ? ms(r.changed_at) : undefined,
      until: limit ? Math.min(...active.map((u) => u.until ?? Infinity)) : null, resumes: limit, steps: { done: r.done ?? 0, total: r.total ?? 0 },
      approval: asks.find((x) => x.kind === 'approval')?.id ?? null, attempts, why: r.error ?? '', asks, changed: r.changed_at ?? '', href: page('workflows') });
    if (out.at(-1).until === Infinity) out.at(-1).until = null;
  }

  for (const c of rows('assistant')) {
    if (!c.pending && !(c.waiting > 0)) continue;
    const at = ms(c.updated_at);
    const href = page('assistant', c.conversation);
    make({ key: `talk:${c.conversation}`, shape: 'assistant', state: 'working', title: c.last ?? '', who: '', origin: origin('cli'), created: at, start: at, since: at,
      asks: c.waiting > 0 ? [{ kind: 'action', verb: 'confirm', id: null, title: '', n: c.waiting, href }] : [], href });
  }

  const busy = new Set([...jobs.values()].filter((j) => j.session && !ENDED.includes(jobState(j, now))).map((j) => j.session));
  for (const s of rows('sessions')) {
    const state = { waiting: 'needs', working: 'working', failed: 'failed', done: 'done' }[s.status];
    const program = /^sdk/.test(s.entrypoint ?? '');
    // A conversation a program runs is the job above; one that waits is never left out.
    if (!state || busy.has(s.id) || (program && has('worker') && state !== 'needs')) continue;
    const at = ms(s.since);
    make({ key: `session:${s.id}`, shape: 'talk', state, title: s.title ?? '', who: s.project ?? '', origin: program ? { kind: 'module', name: '' } : origin('cli'), created: ms(s.started_at) ?? at,
      start: ENDED.includes(state) ? ms(s.started_at) : at, end: at, since: at, why: s.reason ?? '', asks: state === 'needs' ? [{ kind: 'session', verb: 'open', id: s.id, title: s.reason ?? '', n: 1, href: page('sessions') }] : [], href: page('sessions') });
  }

  // Requests of anyone else, and the worker's when its list is missing or too short to hold the job.
  const told = new Set(out.flatMap((w) => w.asks).filter((a) => a.kind === 'approval').map((a) => a.id));
  for (const p of rows('approvals')) {
    const job = Number(/^job\/(\d+)$/.exec(p.subject ?? '')?.[1]);
    if (told.has(p.id) || (p.state ?? 'pending') !== 'pending' || jobs.has(job)) continue;
    const agent = ASKED.exec(p.title ?? '')?.[1] ?? '';
    const title = bare(String(p.title ?? '').replace(ASKED, ''));
    const at = ms(p.created_at);
    make({ key: `approval:${p.id}`, shape: 'job', state: 'needs', title, who: agent, origin: agent ? { kind: 'module', name: '' } : { kind: 'module', name: p.requester ?? '' }, created: at, since: at, approval: p.id,
      asks: [stamp(p.id, null, title, got)], href: page('approvals') });
  }

  const from = now - hours * HOUR;
  return out.filter((w) => !ENDED.includes(w.state) || w.paused || w.end >= from)
    .sort((a, b) => RANK.indexOf(a.state) - RANK.indexOf(b.state) || (b.since ?? 0) - (a.since ?? 0) || (a.key < b.key ? -1 : 1));
}

// counts answers what waits for the human by module, for the numbers beside the places; a module with nothing is left out.
export function counts(all) {
  const out = {};
  for (const a of all.flatMap((w) => w.asks)) {
    const name = a.href.split('/')[2];
    out[name] = (out[name] ?? 0) + a.n;
  }
  return out;
}

const RESULT = { 'worker.done': 'done', 'worker.failed': 'failed', 'worker.limited': 'limit', 'worker.cancelled': 'stopped' };

// day answers the lanes of the last hours: {from, to, lanes: [{key, kind, name, rows, bars, marks}]}.
// Agents' bars come from the log, which also keeps the runs a usage limit broke off. A conversation says when it opened,
// waited, finished and closed but never when it began to work, so its past is a thin bar ('open') with marks, and only
// what it does now is a full one.
export function day(events, all, hours = 24, now = Date.now()) {
  now = +new Date(now);
  const from = now - hours * HOUR;
  const mine = new Map(); // job: the work it belongs to and its attempt
  for (const w of all ?? []) for (const a of w.attempts) if (a.job) mine.set(a.job, { w, a });
  const known = new Map();
  const job = (id) => { if (!known.has(id)) known.set(id, { agent: '', title: '', bars: [] }); return known.get(id); };
  const talks = new Map();
  const log = (events ?? []).filter((e) => e && ms(e.ts) && ms(e.ts) <= now + HOUR).sort((a, b) => (a.id ?? 0) - (b.id ?? 0));

  for (const e of log) {
    const at = ms(e.ts);
    const p = e.payload ?? {};
    if (e.action?.startsWith('worker.') && p.job) {
      const j = job(p.job);
      j.agent = p.agent ?? j.agent;
      if (e.action === 'worker.enqueued') j.title = String(e.summary ?? '').replace(/^.*? queued: /, '');
      const open = j.bars.findLast((b) => b.to === null);
      if (e.action === 'worker.started') j.bars.push({ from: at, to: null, state: 'working' });
      else if (RESULT[e.action] && open) Object.assign(open, { to: at, state: RESULT[e.action] });
      else if (RESULT[e.action] && p.wall_ms > 0) j.bars.push({ from: at - p.wall_ms, to: at, state: RESULT[e.action] });
    } else if (e.action?.startsWith('sessions.') && e.subject && e.action !== 'sessions.lost' && !p.program) {
      const what = e.action.slice(9);
      if (!talks.has(e.subject)) talks.set(e.subject, { name: '', bars: [], marks: [] });
      const x = talks.get(e.subject);
      x.name = String(e.summary ?? '').replace(/^Session .*?: /, '') || x.name;
      const open = x.bars.findLast((b) => b.to === null);
      if (what === 'started') { if (!open) x.bars.push({ from: at, to: null, state: 'open' }); continue; }
      const bar = open ?? x.bars[x.bars.push({ from: Math.min(from, at), to: null, state: 'open' }) - 1];
      bar.last = at;
      if (what === 'ended') bar.to = at;
      else if (at >= from) x.marks.push({ at, state: { waiting: 'needs', failed: 'failed' }[what] ?? 'done' });
    }
  }
  // What the lists know and the log does not, such as a job that began before its first page.
  for (const [id, { a }] of mine) {
    if (!a.start) continue;
    const j = job(id);
    j.agent = a.agent || j.agent;
    const bar = j.bars.find((b) => Math.abs(b.from - a.start) < 5000);
    if (bar) bar.to ??= a.end;
    else if (a.end || a.state === 'working') j.bars.push({ from: a.start, to: a.end, state: a.state });
    if (bar?.state === 'working' && a.end) bar.state = a.state;
  }

  const trim = (b) => ({ ...b, live: b.to === null, to: Math.min(b.to ?? now, now), from: Math.max(b.from, from), cut: b.from < from });
  const lane = (key, kind, name, bars, marks = []) => {
    const ends = [];
    const inside = bars.filter((b) => (b.to ?? now) >= from && b.from <= now).map(trim).sort((a, b) => a.from - b.from);
    for (const b of inside) {
      const free = ends.findIndex((end) => end <= b.from);
      b.row = free < 0 ? ends.length : free;
      ends[b.row] = b.to;
    }
    return { key, kind, name, rows: Math.max(1, ends.length), bars: inside, marks };
  };

  const agents = new Map();
  for (const [id, j] of known) {
    const w = mine.get(id)?.w;
    const turn = j.title.startsWith(TURN);
    const title = w?.title || (turn ? '' : bare(j.title));
    for (const b of j.bars) agents.set(j.agent, [...(agents.get(j.agent) ?? []), { ...b, key: w?.key ?? null, job: id, title, shape: w?.shape ?? (turn ? 'assistant' : 'job') }]);
  }
  const flows = (all ?? []).filter((w) => w.shape === 'flow' && w.start)
    .map((w) => lane(w.key, 'flow', w.title, [{ from: w.start, to: w.end, state: w.state, key: w.key, job: null, title: w.title, shape: 'flow' }]));
  for (const w of (all ?? []).filter((x) => x.shape === 'talk' && !ENDED.includes(x.state))) if (!talks.has(w.key.slice(8))) talks.set(w.key.slice(8), { name: w.title, bars: [], marks: [] });
  const chats = [...talks].map(([id, x]) => {
    const w = (all ?? []).find((y) => y.key === `session:${id}`);
    const active = w && !ENDED.includes(w.state);
    const name = w?.title || x.name;
    const more = { key: w?.key ?? null, job: null, title: name, shape: 'talk' };
    // Without an end it is open for sure only when the list says that it does something; else up to its last sign.
    const bars = x.bars.map((b) => ({ ...b, ...more, ...(b.to === null && !active ? { to: b.last ?? b.from, unsure: true } : {}) }));
    const made = lane(`session:${id}`, 'talk', name, bars, x.marks);
    if (active && w.since) made.bars.push({ ...trim({ from: w.since, to: null, state: w.state }), ...more, row: 0 });
    return made;
  });
  return { from, to: now, lanes: [...flows, ...[...agents].sort(([a], [b]) => (a < b ? -1 : 1)).map(([name, bars]) => lane(`agent:${name}`, 'agent', name, bars)), ...chats].filter((l) => l.bars.length || l.marks.length) };
}

// stale names the sources whose answer the new events made old. Runs are left out: asking is a run.
export function stale(events, names) {
  const acts = events.map((e) => e.action).filter((a) => a !== 'core.module.run');
  return acts.some((a) => a.startsWith('core.module.')) ? names : names.filter((n) => acts.some((a) => a.startsWith(n + '.')));
}

// --- Asking the modules.

const seen = () => {
  try {
    const own = JSON.parse(store.get('seen') ?? '[]');
    return Array.isArray(own) ? own : [];
  } catch { return []; }
};

// reader keeps the answers for the whole panel; one is enough, since the numbers in the column need it on every page.
// app is what Home gets: running(), invalid(), onEvents(fn), failedHours. onChange is called after every answer.
export function reader(app, onChange = () => {}) {
  const known = new Map(); // module: its last answer, null when it failed
  const asked = new Map(); // module: when it was asked last
  const busy = new Set();
  const again = new Set();
  let log = null; // events of the day by id; null until the day is wanted
  let dayState = 'none'; // none, asking, ready or failed
  let gone = false;
  const names = () => Object.keys(SOURCES).filter((n) => app.running().includes(n));
  const tell = () => { if (!gone) onChange(); };

  async function ask(n) {
    // News during an answer is one more question after it, not one for each event.
    if (busy.has(n)) { again.add(n); return; }
    busy.add(n);
    asked.set(n, Date.now());
    let timer;
    const late = new Promise((_, no) => { timer = setTimeout(() => no(new Error('timeout')), SLOW); });
    let answer = null;
    try {
      answer = await Promise.race([SOURCES[n](pageContext(n)), late]);
    } catch { /* lost() names it */ }
    clearTimeout(timer);
    busy.delete(n);
    if (gone) return;
    known.set(n, Array.isArray(answer) ? answer : null);
    tell();
    if (again.delete(n) && names().includes(n)) await ask(n);
  }
  const read = (which = names()) => Promise.all(which.map(ask));

  // Reading the log is no run, so the day costs nothing there.
  async function pages(action, from) {
    let before = '';
    for (let i = 0; i < DAY_PAGES; i++) {
      const part = await call('GET', `/api/events?action=${action}&limit=1000` + (before && '&before=' + before));
      for (const e of part) log.set(e.id, e);
      if (part.length < 1000 || ms(part[0].ts) < from) return;
      before = part[0].id;
    }
  }
  async function readDay() {
    if (dayState === 'asking') return;
    dayState = 'asking';
    log ??= new Map();
    try {
      await Promise.all(['worker', 'sessions'].map((a) => pages(a, Date.now() - 24 * HOUR)));
      dayState = 'ready';
    } catch { dayState = 'failed'; }
    tell();
  }

  const off = app.onEvents((events) => {
    if (log) {
      for (const e of events) if (/^(worker|sessions)\./.test(e.action)) log.set(e.id, e);
      // A day is all the lanes show; two are kept, so that a bar from yesterday keeps its beginning.
      for (const [id, e] of log) if (ms(e.ts) < Date.now() - 48 * HOUR) log.delete(id);
    }
    const old = stale(events, names());
    if (old.length) read(old);
    else if (events.some((e) => e.action !== 'core.module.run')) tell();
  });
  const timer = setInterval(() => {
    if (!globalThis.document?.hidden && names().includes('sessions') && Date.now() - (asked.get('sessions') ?? 0) >= TALKS_MS) ask('sessions');
  }, 5000);

  const got = () => Object.fromEntries(names().map((n) => [n, known.get(n)]));
  const failed = () => names().filter((n) => known.get(n) === null);
  const now = () => works(got(), Date.now(), seen(), app.failedHours ?? 24);
  read();
  return {
    works: now,
    counts: () => counts(now()),
    // day answers null until the log was read; the first call reads it.
    day: (hours = 24) => { if (dayState === 'none') readDay(); return dayState === 'ready' ? day([...log.values()], now(), hours) : null; },
    dayFailed: () => dayState === 'failed',
    // Nothing may be claimed about these: they failed or are silent, or their module is invalid.
    lost: () => [...failed(), ...Object.keys(SOURCES).filter((n) => app.invalid().includes(n))],
    asking: () => names().filter((n) => !known.has(n)),
    sources: names,
    read,
    retry: () => { if (dayState === 'failed') readDay(); return read(failed()); },
    // see remembers a failure as opened; it is told no more in this browser.
    see: (w) => { if (w.once) { store.set('seen', JSON.stringify([...new Set([...seen(), w.see])].slice(-SEEN))); tell(); } },
    stop: () => { gone = true; clearInterval(timer); off(); },
  };
}

// --- One work's words, asked only when the human goes in: at most three runs, and none for what is known already.

const STEPS = { ready: 'queued', sending: 'queued', pending: 'queued', checking: 'working', start: 'needs', review: 'needs', gate: 'needs', done: 'done', skipped: 'stopped', cancelled: 'stopped' };
export const stepState = (s, runs = true) => (s.status === 'running' ? ({ pending_approval: 'needs', queued: 'queued' }[s.job?.state] ?? 'working') : s.status === 'failed' ? (runs ? 'needs' : 'failed') : s.status === 'ready' && s.limit_until ? 'limit' : STEPS[s.status] ?? 'queued');

const details = new Map();

// detail answers {steps, run, asked, answer, cut, approval, missing}. missing names what did not answer, so nothing is claimed.
export async function detail(work) {
  const last = work.attempts.findLast((a) => a.job);
  const id = [work.key, work.state, work.since, work.steps?.done, last?.job, last?.state, work.approval, work.changed].join(' ');
  if (details.has(id)) return details.get(id);
  const out = { steps: [], run: null, asked: '', answer: '', cut: false, approval: null, missing: [] };
  const part = async (name, fn) => { try { await fn(pageContext(name)); } catch { if (!out.missing.includes(name)) out.missing.push(name); } };
  const json = async (ctx, ...args) => {
    const r = await ctx.cli('--json', ...args.map(String));
    if (r.status !== 'ok' || r.truncated) throw new Error(r.error || r.status);
    return JSON.parse(r.stdout);
  };
  const stampOf = last?.approval ?? work.approval;
  await Promise.all([
    work.run && part('workflows', async (ctx) => {
      const r = await ctx.api({ op: 'get', id: work.run });
      out.answer = r.output ?? '';
      out.run = { id: r.id, status: r.status, project: Boolean(r.project) };
      out.steps = (r.steps ?? []).map((s) => ({ path: s.path, title: s.title, kind: s.kind, section: s.section ?? '', depth: s.depth ?? 0, state: stepState(s, ['running', 'paused'].includes(r.status)), status: s.status, round: s.round ?? 0,
        agent: s.agent || s.job?.agent || '', job: s.job?.worker_job || (s.job?.module === 'worker' ? s.job.id : null) || null, start: ms(s.started_at), end: ms(s.finished_at),
        waitsFor: s.waits_for ?? [], why: s.error ?? '', asked: s.prompt ?? '', answer: s.report ?? '', cut: Boolean(s.cut),
        until: ms(s.limit_until), reopens: Boolean(s.reopens), said: s.said ?? [], tries: s.tries ?? [] }));
    }),
    !work.run && last && part('worker', async (ctx) => { out.asked = (await json(ctx, 'show', last.job)).prompt ?? ''; }),
    !work.run && last?.state === 'done' && part('worker', async (ctx) => {
      const r = await json(ctx, 'output', last.job);
      out.answer = r.output ?? '';
      out.cut = Boolean(r.truncated);
    }),
    stampOf && part('approvals', async (ctx) => {
      const { request, stamps } = await ctx.api({ op: 'show', id: stampOf });
      out.approval = { id: request.id, state: request.state, tier: request.tier, detail: request.detail ?? '', at: ms(request.created_at),
        stamps: (stamps ?? []).map((s) => ({ verdict: s.verdict, by: s.by, reason: s.reason ?? '', at: ms(s.created_at) })) };
    }),
  ].filter(Boolean));
  if (!out.missing.length) {
    details.set(id, out);
    if (details.size > DETAILS) details.delete(details.keys().next().value);
  }
  return out;
}
