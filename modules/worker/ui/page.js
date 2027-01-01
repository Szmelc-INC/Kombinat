// Agents and jobs page of the web interface: jobs and agents on the left, one job with its answer
// on the right, and a form for a new job. Everything goes through this module's cli with --json;
// titles, answers, errors and agent descriptions are text only.
const STATES = ['pending_approval', 'queued', 'running', 'done', 'failed', 'cancelled'];
const MARKS = { pending_approval: 'needs', queued: 'idle', running: 'working', done: 'done', failed: 'failed', cancelled: 'idle' };
const FINISHED = ['done', 'failed', 'cancelled'];
const PAGE = 50;
const MOST = 200; // jobs in one list: a run's output is capped at 1 MiB
// What the worker writes into a job's error, and the text that says it plainly.
const ERRORS = [
  [/^time limit exceeded/, 'time'], [/^the agent returned no answer/, 'empty'], [/^the adapter exited/, 'exit'],
  [/^(abandoned:|the worker stopped)/, 'gone'], [/^approval \d+ is rejected/, 'rejected'], [/^approval \d+ is expired/, 'expired'],
  [/^(?:cancelled|stopped) by/, 'stopped'], [/^directory .* changed since/, 'dir'], [/^the approval of run /, 'uncovered'],
];
// Why the worker refuses to go on with a conversation: the words of its cli, and its own word for them (reply.why).
const REFUSALS = [
  [/^--continue: job \d+ was queued by ([^ ,]+)/, 'requester'], [/^--continue: .* went on with this conversation/, 'later'],
  [/^--continue: .*(?:is not finished|continues job \d+ already)/, 'active'], [/^--(?:dir|tools): actor .* may not choose/, 'settings'],
  [/^--continue: .*(?:is gone \(or was never saved\)$|the directory (?:of job \d+ changed|job \d+ ran in is gone))/, 'gone'],
];
const PLACES = ['cli', 'web', 'tui']; // where the human works from; only these are worth a hint at the setting

// blocked tells why a finished job cannot be tried again by this reader, or null: a turn of a conversation is
// tried again by going on with it, which not everybody may.
export function blocked(j) {
  const goesOn = j.continues > 0 || (j.resumes && j.started_at);
  return goesOn && ['requester', 'later', 'active', 'settings'].includes(j.reply?.why) ? { why: j.reply.why, by: j.requested_by } : null;
}

// refusal reads the same out of the words of a refused retry; null = other words, to be shown as they are.
export function refusal(message, by) {
  for (const [re, why] of REFUSALS) {
    const m = re.exec(message);
    if (m) return { why, by: m[1] ?? by };
  }
  return null;
}

export default async function mount(root, ctx) {
  const { h, t, run, status, panel, guarded, when, toast, onEvents } = ctx;

  async function cli(args, stdin = '') {
    const r = await run({ entrypoint: 'cli', args: ['--json', ...args.map(String)], stdin });
    if (r.exit_code !== 0 || r.status !== 'ok') {
      throw new Error((r.stderr ?? '').trim().split('\n').at(-1).replace(/^worker: /, '') || r.error || r.status);
    }
    if (r.truncated) throw new Error(t('ui.truncated'));
    return JSON.parse(r.stdout);
  }

  let alive = true;
  let seq = 0;
  let filter = 'all';
  let limit = PAGE;
  let talks = false; // whether the turns of conversations are listed too
  let reg = null; // the agents and directories a job may name
  let answer = { of: '', text: null }; // the last answer read, by job and hash
  let draft = { agent: '', prompt: '', title: '' }; // survives a closed dialog
  // A link may name the job: #/m/worker/12.
  let open = Number(/^#\/m\/[^/]+\/(\d+)$/.exec(location.hash)?.[1]) || null;

  const tabs = h('div.inline', { role: 'group', 'aria-label': t('ui.filter') });
  const notes = h('div');
  const list = h('div');
  const agents = h('div');
  const details = h('div');
  const dialog = h('dialog.wk-dialog', { 'aria-label': t('ui.new') });
  root.replaceChildren(
    h('div.head', {}, tabs, h('div.push', {}, h('button.btn.primary', { type: 'button', onclick: guarded(() => jobDialog()) }, t('ui.new')))),
    notes, h('div.grid2', {}, h('div', {}, list, agents), details), dialog);

  // put draws a part only when its data changed, and keeps the keyboard where it was: a live
  // reload must not close what is unfolded, scroll an answer back or take the focus away.
  const drawn = new Map();
  function put(box, data, build) {
    const key = JSON.stringify(data);
    if (drawn.get(box) === key) return;
    drawn.set(box, key);
    const at = box.contains(document.activeElement) ? document.activeElement.dataset.k : null;
    box.replaceChildren(...[build()].flat().filter(Boolean));
    if (at) box.querySelector(`[data-k="${CSS.escape(at)}"]`)?.focus({ preventScroll: true });
  }

  // --- Loading.

  async function load() {
    const mine = ++seq;
    const args = ['list', '--limit', limit];
    if (filter !== 'all') args.push('--state', filter);
    if (!talks) args.push('--no-talks');
    const [st, jobs, doc] = await Promise.all([cli(['status']), cli(args), open === null ? null : cli(['show', open]).catch(() => null)]);
    const text = doc ? await read(doc) : null;
    if (!alive || mine !== seq) return;
    if (!doc) open = null;
    const wait = st.waiting.find((x) => x.id === open)?.code;
    put(tabs, [st.jobs, st.talks, filter, talks], () => drawTabs(st));
    put(notes, [st.jobs.pending_approval, st.jobs.queued > 0 && st.workers.length === 0], () => drawNotes(st));
    put(list, [jobs, filter, limit, open, talks], () => drawList(jobs));
    put(agents, [reg, st.running, st.waiting], () => drawAgents(st));
    put(details, [doc, text, wait], () => drawJob(doc, text, wait));
    tick();
  }

  // read gives a job's stored answer, once per answer: every look is a logged run.
  async function read(j) {
    if (!j.output_sha256) return null;
    const of = `${j.id}:${j.output_sha256}`;
    if (answer.of !== of) {
      const text = await cli(['output', j.id]).then((r) => r.output, () => null);
      if (text === null) return null;
      answer = { of, text };
    }
    return answer.text;
  }

  // A picked row stays enabled, so the keyboard stays on it.
  const pick = (id) => async () => {
    try {
      open = id;
      await load();
      // On a narrow screen the details lie below the list.
      if (details.getBoundingClientRect().top > window.innerHeight - 80) details.scrollIntoView();
    } catch (err) {
      toast(err.message, true);
    }
  };

  async function reveal(id, state) {
    open = id;
    if (filter !== 'all' && filter !== state) filter = 'all';
    await load();
    details.querySelector('.wk-title')?.focus();
    details.scrollIntoView({ block: 'nearest' });
  }

  // sure makes a button that asks once: the first click arms it.
  function sure(cls, label, question, fn) {
    let armed = false;
    const btn = h('button.btn' + cls, { type: 'button',
      onblur: () => { armed = false; btn.textContent = label; },
      onclick: (e) => {
        if (armed) return guarded(fn)(e);
        armed = true;
        btn.textContent = question;
      } }, label);
    return btn;
  }

  // --- Times.

  const short = (ts) => when(ts).slice(0, 16);
  function span(ms) {
    const s = Math.max(0, Math.round(ms / 1000));
    if (ms < 950) return t('ui.ms', { n: Math.max(0, Math.round(ms)) });
    if (s < 60) return t('ui.s', { s });
    if (s < 3600 && s % 60 === 0) return t('ui.min', { m: s / 60 });
    if (s < 3600) return t('ui.m', { m: Math.floor(s / 60), s: s % 60 });
    return t('ui.h', { h: Math.floor(s / 3600), m: Math.floor(s / 60) % 60 });
  }
  const clock = (since) => h('span.wk-clock', { 'data-since': since });
  function tick() {
    for (const el of root.querySelectorAll('.wk-clock')) el.textContent = span(Math.max(1000, Date.now() - new Date(el.dataset.since)));
  }
  const size = (n) => (n < 1024 ? t('ui.bytes', { n }) : t('ui.kb', { n: Math.round(n / 1024) }));

  // --- Top and left: filters, what needs the human, jobs, agents.

  function drawTabs(st) {
    const sum = (counts) => STATES.reduce((n, s) => n + counts[s], 0);
    const counts = Object.fromEntries(STATES.map((s) => [s, st.jobs[s] - (talks ? 0 : st.talks[s])]));
    const all = sum(counts);
    const also = (talks || sum(st.talks) > 0) && h('button.btn.wk-tab', { type: 'button', 'data-k': 'talks', 'aria-pressed': String(talks),
      onclick: () => {
        talks = !talks;
        limit = PAGE;
        load().catch((err) => toast(err.message, true));
      } }, t('ui.talks'), h('span.mute', {}, String(sum(st.talks))));
    return [...['all', ...STATES].map((s) => h('button.btn.wk-tab', { type: 'button', 'data-k': s, 'aria-pressed': String(s === filter),
      onclick: () => {
        filter = s;
        limit = PAGE;
        load().catch((err) => toast(err.message, true));
      } }, t('ui.state.' + s), h('span.mute', {}, String(s === 'all' ? all : counts[s])))), also];
  }

  const toApprovals = () => h('a.btn', { href: '#/m/approvals', 'data-k': 'approvals' }, t('ui.approvals'));

  function drawNotes(st) {
    const n = st.jobs.pending_approval;
    return [
      n > 0 && h('div.well.wk-note', {}, h('div.inline', {}, h('span.grow', {}, t('ui.waiting', { n })), toApprovals())),
      st.jobs.queued > 0 && st.workers.length === 0 && h('div.well.wk-note', { role: 'status' }, t('ui.nobody')),
    ];
  }

  function drawList(jobs) {
    const more = jobs.length >= limit;
    return panel(`${t('ui.jobs')}: ${jobs.length}${more ? '+' : ''}`, jobs.length === 0
      ? h('p.empty', {}, t(filter === 'all' && talks ? 'ui.empty.all' : 'ui.empty'))
      : h('ul.rows', {}, jobs.map((j) => h('li', {},
        h('button.btn.ghost.wk-row', { type: 'button', 'data-k': 'job' + j.id, 'aria-current': j.id === open ? 'true' : null, onclick: pick(j.id) }, j.title || `#${j.id}`),
        h('div.inline.wk-meta', {}, status(MARKS[j.state] ?? 'idle', t('ui.state.' + j.state)), h('span.act', {}, j.agent),
          h('time', {}, short(j.finished_at || j.started_at || j.created_at)),
          j.state === 'running' ? h('span.act', {}, clock(j.started_at)) : j.wall_ms > 0 && h('span.act', {}, span(j.wall_ms)),
          h('span.act', {}, '#' + j.id)))),
      more && limit < MOST && h('li', {}, h('button.btn', { type: 'button', 'data-k': 'more', onclick: guarded(() => { limit = Math.min(limit + PAGE, MOST); return load(); }) }, t('ui.more'))),
      more && limit >= MOST && h('li', {}, h('span.small.mute', {}, t('ui.cut', { n: MOST })))));
  }

  function drawAgents(st) {
    const count = (xs, a) => xs.filter((x) => x.agent === a.name).length;
    const here = reg.agents.filter((a) => a.found);
    const off = reg.agents.filter((a) => !a.found);
    return panel(`${t('ui.agents')}: ${here.length}`, h('div', {},
      reg.source === 'worker' && h('p.empty', {}, t('ui.agents.own')),
      here.length === 0 ? h('p.empty', {}, t('ui.agents.none')) : h('ul.rows', {}, here.map((a) => {
        const busy = count(st.running, a);
        const line = count(st.waiting, a);
        return h('li', {}, h('b', {}, a.name), status(busy ? 'working' : 'idle', t(busy ? 'ui.agent.busy' : 'ui.agent.free')),
          line > 0 && h('span.act', {}, t('ui.agent.line', { n: line })),
          h('span.grow.small.mute', {}, power(a)),
          h('button.btn', { type: 'button', 'data-k': 'give-' + a.name, 'aria-label': t('ui.give.to', { agent: a.name }), onclick: guarded(() => jobDialog(a.name)) }, t('ui.give')));
      })),
      off.length > 0 && h('details.wk-more.wk-off', {}, h('summary', { 'data-k': 'off' }, t('ui.agents.off', { n: off.length })),
        h('ul.rows', {}, off.map((a) => h('li', {}, h('b', {}, a.name), h('span.grow.small.mute', {}, a.missing)))))));
  }

  // power says what an agent can do: its tier, full access, and whether each job waits.
  const ACCESS = { full: 'ui.access.full', look: 'ui.access.look' };
  const power = (a) => [t(ACCESS[a.access] ?? 'ui.tier.' + a.tier), a.gated && t('ui.gated')].filter(Boolean).join(', ');

  // --- Right: one job.

  const row = (k, v) => [h('dt', {}, k), h('dd', {}, v)];
  // facts builds a list of pairs; a missing one is left out.
  const facts = (...pairs) => h('dl.facts', {}, pairs.filter(Boolean).flat());
  const fold = (label, ...kids) => h('details.wk-more', {}, h('summary', {}, label), ...kids);

  function drawJob(j, text, wait) {
    if (!j) return panel(t('ui.details'), h('p.empty', {}, t('ui.pick')));
    const words = [t('ui.tier.' + j.tier), j.dir ? j.dir : null].filter(Boolean).join(', ');
    return [
      panel(`#${j.id}`, h('div.body', {}, h('h2.wk-title', { tabIndex: -1, 'data-k': 'title' }, j.title || `#${j.id}`), explain(j, wait), actions(j)), status(MARKS[j.state] ?? 'idle', t('ui.state.' + j.state))),
      j.output_sha256 ? panel(t('ui.answer'), h('div.body', {},
        text === null ? h('p.mute', {}, t('ui.answer.gone')) : h('pre.out', { tabIndex: 0, 'aria-label': t('ui.answer') }, text),
        j.output_truncated && h('p.small.mute', {}, t('ui.answer.cut'))),
      text !== null && h('button.btn', { type: 'button', onclick: guarded(async () => { await navigator.clipboard.writeText(text); toast(t('ui.copied')); }) }, t('ui.copy'))) : null,
      panel(t('ui.asked'), h('div.body', {}, h('pre.out', { tabIndex: 0, 'aria-label': t('ui.asked') }, j.prompt))),
      panel(t('ui.about'), h('div.body', {}, facts(
        row(t('ui.agent'), j.agent), row(t('ui.may'), words),
        j.model && row(t('ui.model'), j.model), j.effort && row(t('ui.effort'), j.effort), j.tools && row(t('ui.tools'), j.tools),
        row(t('ui.by'), j.requested_by), j.task > 0 && row(t('ui.task'), '#' + j.task), j.continues > 0 && row(t('ui.continues'), '#' + j.continues),
        row(t('ui.created'), short(j.created_at)), j.started_at && row(t('ui.started'), short(j.started_at)), j.finished_at && row(t('ui.finished'), short(j.finished_at)),
        j.wall_ms > 0 && row(t('ui.took'), span(j.wall_ms)),
        row(t('ui.sizes'), t('ui.sizes.of', { asked: size(j.prompt_bytes), got: size(j.output_bytes ?? 0) }))),
        fold(t('ui.technical'), facts(
          j.approval > 0 && row(t('ui.approval'), '#' + j.approval),
          j.covered_by > 0 && row(t('ui.covered'), t(j.run ? 'ui.covered.run' : 'ui.covered.talk', { n: j.covered_by, run: j.run ?? '' })),
          j.worker && row(t('ui.worker'), j.worker),
          j.exit_code !== undefined && row(t('ui.exit'), String(j.exit_code)),
          j.command?.length > 0 && row(t('ui.command'), j.command.join(' ')),
          (j.notes ?? []).length > 0 && row(t('ui.notes'), j.notes.map((n) => h('div', {}, n)))),
        j.stderr_tail && h('pre.out', {}, j.stderr_tail)))),
    ];
  }

  // explain says in the reader's language where the job stands and what comes next.
  function explain(j, wait) {
    const p = (...kids) => h('p', {}, ...kids);
    if (j.state === 'pending_approval') return h('div.well.wk-note', {}, p(t('ui.now.approval', { n: j.approval ?? '–' })), toApprovals());
    if (j.state === 'queued' && wait === 'usage') return p(t('ui.now.usage', { time: short(j.not_before) }));
    if (j.state === 'queued') return p(t('ui.now.' + (wait ?? 'next')));
    if (j.state === 'running') {
      if (j.cancel_requested_by) return p(t('ui.now.stopping'));
      return p(t('ui.now.running'), ' ', clock(j.started_at), j.timeout_seconds > 0 && `. ${t('ui.now.limit', { time: span(j.timeout_seconds * 1000) })}`);
    }
    if (!j.error) return null;
    if (j.limit) {
      return h('div.well.wk-note', {}, p(t('ui.error.limit')), j.limit_until && p(t('ui.limit.until', { time: short(j.limit_until) })),
        p(t(j.requested_by === 'module:dispatcher' ? 'ui.limit.dispatcher' : 'ui.limit.retry')), h('p.small.mute.wk-text', {}, j.error));
    }
    const plain = ERRORS.find(([re]) => re.test(j.error))?.[1];
    return h('div.well.wk-note', {}, plain && p(t('ui.error.' + plain)), h('p.small.mute.wk-text', {}, j.error));
  }

  // whyNot says in the reader's words why a conversation cannot go on from here, and what to do instead.
  function whyNot({ why, by }) {
    if (why === 'later') return t('ui.reply.later');
    if (why === 'active') return t('ui.reply.active');
    if (why === 'gone') return t('ui.reply.gone');
    if (why === 'settings') return t('ui.reply.settings');
    if (by === 'module:workflows') return t('ui.reply.workflows');
    if (by.startsWith('module:')) return t('ui.reply.module', { who: by.slice(7) });
    return t(PLACES.includes(by) ? 'ui.reply.place' : 'ui.reply.other', { who: by });
  }

  function actions(j) {
    if (FINISHED.includes(j.state)) {
      const foreign = j.requested_by.startsWith('module:');
      const no = blocked(j);
      if (no) {
        return h('div.wk-actions', {}, h('p.small.mute', {}, whyNot(no)),
          no.why === 'requester' && no.by === 'module:workflows' && h('a.btn', { href: '#/m/workflows', 'data-k': 'workflows' }, t('ui.reply.open')));
      }
      return h('div.wk-actions', {},
        sure('', t(j.state === 'done' ? 'ui.again' : 'ui.retry'), t('ui.retry.sure', { agent: j.agent }), async () => {
          const r = await cli(['retry', j.id]).catch((err) => {
            const why = refusal(err.message, j.requested_by);
            throw why ? new Error(whyNot(why)) : err;
          });
          toast(t(r.state === 'pending_approval' ? 'ui.did.approval' : 'ui.did', { id: r.id }));
          await reveal(r.id, r.state);
        }),
        foreign && h('p.small.mute', {}, t('ui.retry.foreign', { who: j.requested_by.slice(7) })));
    }
    if (j.cancel_requested_by) return null;
    return h('div.wk-actions', {}, sure('.danger', t('ui.stop'), t('ui.stop.sure'), async () => {
      const r = await cli(['cancel', j.id]);
      toast(t(r.state === 'cancelled' ? 'ui.stopped' : 'ui.stopping', { id: j.id }));
      await reveal(j.id, r.state);
    }));
  }

  // --- A new job.

  async function jobDialog(name) {
    reg = await cli(['registry']);
    const here = reg.agents.filter((a) => a.found);
    const wanted = [name, draft.agent].find((n) => here.some((a) => a.name === n)) ?? here[0]?.name;
    const close = h('button.btn', { type: 'button', onclick: () => dialog.close() }, t('ui.close'));
    const head = h('div.head', {}, h('h2', {}, t('ui.new')), h('div.push', {}, close));
    if (here.length === 0) {
      dialog.replaceChildren(head, h('p', {}, t('ui.agents.none')));
      return dialog.showModal();
    }
    const agent = h('select', { onchange: () => { draft.agent = agent.value; choose(); } }, here.map((a) => h('option', { value: a.name, selected: a.name === wanted }, `${a.name} – ${power(a)}`)));
    const prompt = h('textarea', { required: true, value: draft.prompt, oninput: () => { draft.prompt = prompt.value; } });
    const title = h('input', { type: 'text', maxLength: 150, value: draft.title, autocomplete: 'off', oninput: () => { draft.title = title.value; } });
    const about = h('div', { 'aria-live': 'polite' });
    const extra = h('div.form');
    let picked = {}; // the selects of this agent: model, effort, dir

    const choice = (first, values) => h('select', {}, h('option', { value: '' }, first), values.map((v) => h('option', { value: v }, v)));

    function choose() {
      const a = here.find((x) => x.name === agent.value);
      picked = {};
      if (a.models.length > 0) picked.model = choice(t('ui.default'), a.models);
      if (a.efforts.length > 0) picked.effort = choice(t('ui.default'), a.efforts);
      const place = where(a);
      about.replaceChildren(...[
        a.description && h('p.small', {}, a.description),
        a.shares_prompts !== false && h('p.small', {}, h('b', {}, t('ui.shares'))),
        h('p.small.mute', {}, t(a.gated ? 'ui.form.gated' : 'ui.form.free'))].filter(Boolean));
      extra.replaceChildren(...[
        (picked.model || picked.effort) && h('div.wk-cols', {}, picked.model && h('label', {}, t('ui.model'), picked.model), picked.effort && h('label', {}, t('ui.effort'), picked.effort)),
        ...place].filter(Boolean));
    }

    // where offers the directories the worker named, or says why there are none.
    function where(a) {
      const note = (key) => h('p.small.mute', {}, t(key));
      if (a.access === 'look') return [note('ui.dir.look')];
      if (a.access !== 'full') return [note('ui.dir.read')];
      const w = reg.workdir;
      if (w.roots.length === 0) return [note('ui.dir.none')];
      if (!w.allowed) return [note('ui.dir.actor')];
      if (w.dirs.length === 0) return [note('ui.dir.gone')];
      picked.dir = choice(t('ui.dir.empty'), w.dirs);
      return [h('label', {}, t('ui.dir'), picked.dir), note('ui.dir.help'), w.cut && note('ui.dir.cut')];
    }

    const send = guarded(async () => {
      const bytes = new TextEncoder().encode(prompt.value.trim()).length;
      if (bytes === 0) throw new Error(t('ui.prompt.empty'));
      if (bytes > reg.prompt_max_bytes) throw new Error(t('ui.prompt.long', { n: bytes, max: reg.prompt_max_bytes }));
      const args = ['enqueue', agent.value, '--stdin'];
      if (title.value.trim()) args.push('--title', title.value.trim());
      for (const [k, el] of Object.entries(picked)) if (el.value) args.push('--' + k, el.value);
      // The prompt goes over stdin: an argument is capped at 4096 bytes.
      const j = await cli(args, prompt.value);
      draft = { agent: agent.value, prompt: '', title: '' };
      dialog.close();
      toast(t(j.state === 'pending_approval' ? 'ui.did.approval' : 'ui.did', { id: j.id }));
      await reveal(j.id, j.state);
    });

    choose();
    dialog.replaceChildren(head, h('form.form', { onsubmit: send },
      h('label', {}, t('ui.agent'), agent), about,
      h('label', {}, t('ui.prompt'), prompt), extra,
      h('label', {}, t('ui.title.optional'), title),
      h('div', {}, h('button.btn.primary', { type: 'submit' }, t('ui.send')))));
    dialog.showModal();
    prompt.focus();
  }

  onEvents(() => load().catch(() => {}));
  const second = setInterval(() => { if (!document.hidden) tick(); }, 1000);
  reg = await cli(['registry']);
  await load();
  return () => {
    alive = false;
    clearInterval(second);
    if (dialog.open) dialog.close();
  };
}
