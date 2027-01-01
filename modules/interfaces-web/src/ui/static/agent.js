// The pane of one step's agent on the page of a work (deep.js): its conversation, and a box under it. The conversation is
// drawn by the reader of the module sessions; no second one is kept here. Where a message goes depends on the state of
// the step and is said before it is sent: to the job that works or waits, to the order of a job to come, back to work as
// remarks, or into the notes of the project. The modules decide, as the panel's own actor; this file grants nothing.
import { h, lang, pageContext, status, t, toast } from '/static/lib.js';

const LOOK_MS = 2000;
const ACTIVE = ['pending_approval', 'queued', 'running'];
const PLAIN = ['now', 'start', 'wait', 'note']; // sent by Ctrl+Enter; the others change the step and want a click
const NO = ['actor', 'off', 'full', 'stopping', 'starting', 'settings', 'agent'];

// plan says what a message to a step would do now: acts, the first is the usual one; or why there is none.
// run is {id, status, project} or null for a job without a workflow; doc is the worker's word on the step's last job.
export function plan(run, step, doc) {
  const goes = ['running', 'paused'].includes(run?.status);
  if (doc && ACTIVE.includes(doc.state)) return doc.takes?.ok ? { acts: [doc.takes.when === 'now' ? 'now' : 'start'], most: doc.takes.max_bytes } : { why: NO.includes(doc.takes?.why) ? doc.takes.why : 'starting' };
  if (!run) return { why: 'over' };
  switch (step.status) {
    case 'review': return goes ? { acts: ['reject'] } : { why: 'over' };
    case 'failed': return goes || run.status === 'failed' ? { acts: ['retry'] } : { why: 'over' };
    case 'done': {
      const acts = [goes && run.project && 'note', step.reopens && 'reopen'].filter(Boolean);
      return acts.length ? { acts } : { why: 'over' };
    }
    case 'pending': case 'ready': case 'start': return goes ? { acts: ['wait'] } : { why: 'over' };
    case 'sending': case 'running': return { why: 'starting' };
    default: return { why: 'over' };
  }
}

// turns lists the jobs of a step, oldest first: what the workflow noted, its job of now, and for a run that began before
// it took notes the worker's own list, where the title names the step. A block's turns are those of the steps in it.
export function turns(step, all, attempts = [], title = '') {
  const parts = step.kind === 'agent' ? [step] : all.filter((s) => s.kind === 'agent' && s.path.startsWith(step.path + '/'));
  const out = [];
  for (const s of parts) {
    const jobs = new Map();
    for (const a of attempts) if (a.job && a.title === `${title}: ${s.title}` && parts.filter((x) => x.title === s.title).length === 1) jobs.set(a.job, { job: a.job, state: a.state, at: a.start ?? a.at });
    for (const x of s.tries ?? []) jobs.set(x.job, { ...jobs.get(x.job), job: x.job, state: x.state, end: x.at });
    if (s.job && !jobs.has(s.job)) jobs.set(s.job, { job: s.job, state: s.state, at: s.start });
    const mine = [...jobs.values()].sort((a, b) => a.job - b.job);
    mine.forEach((x, i) => out.push({ ...x, step: s, n: i + 1 }));
    if (!mine.length && !['', 'pending', 'skipped'].includes(s.status)) out.push({ job: null, step: s, n: 1, state: s.state });
  }
  // A step to come has no job, and a message to it waits for it.
  return out.length || !parts.length ? out : [{ job: null, step: parts[0], n: 1, state: parts[0].state }];
}

// letters joins what the human wrote to a step: messages its order held, and those to the job itself.
export const letters = (step, doc) => [...(step.said ?? []).map((m) => ({ text: m.text, state: m.token ? 'read' : 'wait' })),
  ...(doc?.messages ?? []).map((m) => ({ text: m.text, state: m.state === 'unread' && step.status === 'review' ? 'remark' : m.state }))];

const clock = (at) => { const d = new Date(at); return Number.isNaN(+d) ? '' : (d.toDateString() === new Date().toDateString() ? '' : d.toLocaleDateString(lang, { day: 'numeric', month: 'short' }) + ', ') + d.toLocaleTimeString(lang, { hour: '2-digit', minute: '2-digit' }); };

// The worker's word on a job. Code 3: it keeps the job no more.
async function ask(job) {
  const r = await pageContext('worker').cli('--json', 'messages', String(job));
  if (r.exit_code === 3) return { gone: true };
  if (r.status !== 'ok' || r.exit_code !== 0) throw new Error((r.stderr || r.error || r.status || '').trim().split('\n').at(-1));
  return JSON.parse(r.stdout);
}

// agentPane: tools are {borrow(module), fill, close(), title(module)}.
export function agentPane(tools) {
  const drafts = new Map(); // step: what was typed and not sent
  const head = h('header.ag-head');
  const body = h('div.ag-body.ses-body', { tabIndex: 0 });
  const note = h('div.ag-note');
  const mail = h('div.ag-mail', { 'aria-live': 'polite' });
  const foot = h('div.ag-foot');
  const el = h('section.sp-pane.ag-pane', { tabIndex: -1, 'aria-label': t('studio.agent') }, head, body, note, mail, foot);
  let now = null; // what deep.js told last: {work, run, step, all}
  let list = [];
  let chosen = null; // an earlier job the human picked; null = the last one
  let doc = null;
  let docJob = null; // the job doc is about
  let book = null;
  let shown = ''; // the conversation in the book
  let why = ''; // why there is none
  let gen = 0;
  let looking = false;
  let again = false;
  let round = 0;
  let sending = false;

  const turn = () => list.find((x) => x.job && x.job === chosen) ?? list.at(-1);
  const last = () => turn() === list.at(-1);

  function show(next) {
    if (now?.step.path !== next.step.path) {
      gen++;
      [chosen, doc, docJob, shown, why, round] = [null, null, null, '', '', 0];
      book?.close();
      body.replaceChildren(h('p.ag-empty', {}, t('studio.asking')));
      foot.replaceChildren();
    }
    now = next;
    list = turns(next.step, next.all, next.work.attempts, next.work.title);
    draw();
    look();
  }

  // What is said of the step: with the worker's word, which is newer than the run's.
  function word(x) {
    const s = x.step;
    if (x.job && docJob === x.job && doc && !doc.gone) {
      if (doc.state === 'running') return ['working', t('studio.agent.works', { at: clock(doc.started_at) })];
      if (doc.state === 'queued' && doc.not_before && Date.parse(doc.not_before) > Date.now()) return ['limit', t('studio.agent.limit', { at: clock(doc.not_before) })];
      if (doc.state === 'queued') return ['queued', t('studio.state.queued')];
      if (doc.state === 'pending_approval') return ['needs', t('studio.agent.stamp')];
    }
    if (!last()) return [{ done: 'done', limit: 'limit', cancelled: 'stopped', stopped: 'stopped' }[x.state] ?? 'failed', t('studio.agent.earlier')];
    if (s.state === 'limit') return ['limit', s.until ? t('studio.agent.limit', { at: clock(s.until) }) : t('studio.state.limit')];
    if (s.status === 'review') return ['needs', t('studio.agent.review')];
    return [s.state, t('studio.state.' + s.state)];
  }

  function draw() {
    const x = turn();
    if (!x) return;
    const [state, said] = word(x);
    const s = x.step;
    tools.fill(head, [s.path, s.title, s.agent, state, said, x.job, s.why, list.map((y) => [y.job, y.state, y.step.path])], () => [
      h('div.ag-title', {}, h('h2', {}, now.step.title), h('button.btn.ag-close', { type: 'button', title: 'Esc', 'aria-label': t('studio.agent.close'), onclick: tools.close }, '×')),
      h('p.sp-lead', {}, h('span.st.' + state, {}, said), s.agent && h('span', {}, t('studio.who.agent', { name: s.agent }))),
      s.why && last() && h('p.ag-why', {}, s.why),
      list.length > 1 && h('label.ag-turns', {}, t('studio.agent.turns'), h('select', { onchange: (e) => { chosen = e.target.value === String(list.at(-1).job) ? null : Number(e.target.value); gen++; [doc, docJob, shown, why] = [null, null, '', '']; draw(); look(); } },
        list.map((y, i) => h('option', { value: String(y.job), selected: y === x }, [now.step.kind === 'agent' ? '' : `${y.step.title} ·`, t('studio.agent.turn', { n: now.step.kind === 'agent' ? y.n : i + 1 }), i === list.length - 1 ? t('studio.agent.turn.last') : t('studio.agent.ended.' + ({ done: 'done', limit: 'limit', cancelled: 'stopped', stopped: 'stopped' }[y.state] ?? 'failed')), clock(y.end ?? y.at)].filter(Boolean).join(' '))).reverse())),
    ]);
    const post = last() ? letters(s, docJob === x.job ? doc : null) : (doc?.messages ?? []);
    tools.fill(mail, [s.path, post], () => post.length ? [h('h3', {}, t('studio.agent.mail')), h('ul', {}, post.map((m) => h('li', { 'data-state': m.state }, h('p', {}, m.text), status({ read: 'done', unread: 'failed', remark: 'failed' }[m.state] ?? 'idle', t('studio.agent.mail.' + m.state)))))] : []);
    mail.hidden = !post.length;
    tools.fill(note, [why, shown], () => why ? [h('p', {}, why)] : []);
    note.hidden = !why;
    drawBox(x);
  }

  // ---- the box ----------------------------------------------------------------------------

  function drawBox(x) {
    if (sending) return;
    const s = x.step;
    const was = foot.querySelector('textarea');
    if (was) drafts.set(foot.dataset.step, was.value);
    const waits = last() && x.job && docJob !== x.job; // the worker has not said yet whether it takes one
    const p = !last() ? { why: 'earlier' } : waits && !why ? { why: 'asking' } : plan(now.run, s, x.job ? doc : null);
    const sign = JSON.stringify([s.path, s.round, s.state, x.job, p]);
    if (foot.dataset.sign === sign && foot.firstChild) return;
    const typing = was && document.activeElement === was ? [was.selectionStart, was.selectionEnd] : null;
    foot.dataset.sign = sign;
    foot.dataset.step = s.path;
    const draft = drafts.get(s.path) ?? '';
    if (!p.acts) {
      foot.replaceChildren(...[h('p.ag-lock', { role: 'note' }, t('studio.agent.no.' + p.why, { name: tools.title('sessions') })),
        draft.trim() && h('textarea', { rows: 2, value: draft, 'aria-label': t('studio.agent.write') })].filter(Boolean));
      return;
    }
    const text = h('textarea', { rows: 3, value: draft, placeholder: t('studio.agent.write'), 'aria-label': t('studio.agent.write') });
    const buttons = p.acts.map((act, i) => h(i ? 'button.btn' : 'button.btn.primary', { type: 'button', onclick: () => send(act, p, x, text) }, t('studio.agent.do.' + act)));
    text.addEventListener('keydown', (e) => {
      if (e.key !== 'Enter' || !(e.ctrlKey || e.metaKey)) return;
      e.preventDefault();
      if (PLAIN.includes(p.acts[0])) buttons[0].click();
      else buttons[0].focus();
    });
    foot.replaceChildren(h('p.ag-how', {}, p.acts.map((act) => t('studio.agent.how.' + (act === 'wait' && s.state === 'limit' ? 'limit' : act))).join(' ')), h('div.ag-write', {}, text, h('div.ag-acts', {}, buttons)));
    if (typing) { text.focus(); text.setSelectionRange(...typing); }
  }

  async function send(act, p, x, text) {
    const said = text.value.trim();
    if (sending || (!said && act !== 'retry')) return text.focus();
    if (p.most && new TextEncoder().encode(said).length > p.most) return toast(t('studio.agent.long', { max: p.most }), true);
    const s = x.step;
    const flow = (q) => pageContext('workflows').api({ id: now.run.id, step: s.path, note: said, ...q });
    sending = true;
    for (const b of foot.querySelectorAll('button')) b.disabled = true;
    try {
      if (act === 'now' || act === 'start') {
        const r = await pageContext('worker').call('worker', '--json', 'tell', String(x.job), '--stdin', { stdin: said });
        if (r.exit_code !== 0) throw new Error((r.stderr || r.error || r.status).trim().split('\n').at(-1).replace(/^worker:\s*/, ''));
      } else if (act === 'wait') await flow({ op: 'tell' });
      else if (act === 'note') await flow({ op: 'note', step: undefined, note: `${s.title}: ${said}` });
      else if (act === 'reopen') await flow({ op: 'reopen' });
      else await flow({ op: act, round: s.round || undefined }); // refused when the step has moved on since
      text.value = '';
      drafts.delete(s.path);
      toast(t('studio.agent.sent.' + act));
    } catch (err) {
      // The text stays typed. When the work ended meanwhile, the box that opens next says what it can do now.
      const ended = ['now', 'start'].includes(act) && await ask(x.job).then((d) => !ACTIVE.includes(d.state), () => false);
      toast(ended ? t('studio.agent.late') : t('studio.agent.failed', { why: err.message }), true);
      if (ended) docJob = null;
    } finally {
      sending = false;
      foot.dataset.sign = '';
      if (now) draw();
    }
    round = 0;
    look();
  }

  // ---- the conversation -------------------------------------------------------------------

  // look asks the worker about the job and reads on. While the job is active it is called every two seconds.
  async function look() {
    if (!now) return;
    if (looking) { again = true; return; }
    looking = true;
    const mine = gen;
    const x = turn();
    try {
      if (!x?.job) {
        why = t(x?.step.status === 'pending' || !x ? 'studio.agent.none' : x.step.state === 'limit' || x.step.status === 'ready' ? 'studio.agent.none.waits' : 'studio.agent.none.job');
        if (!shown) body.replaceChildren();
        return;
      }
      if (docJob !== x.job || ACTIVE.includes(doc?.state) && round++ % 2 === 0) {
        const got = await ask(x.job);
        if (mine !== gen) return;
        [doc, docJob] = [got, x.job];
      }
      await read(mine);
    } catch (err) {
      if (mine === gen) { why = t('studio.agent.unread', { why: err.message }); if (!shown) body.replaceChildren(); }
    } finally {
      looking = false;
      if (now && mine === gen) draw();
      if (again) { again = false; look(); }
    }
  }

  async function read(mine) {
    const active = ACTIVE.includes(doc.state);
    const none = (key, vars) => { why = t(key, vars); shown = ''; body.replaceChildren(); };
    if (doc.gone) return none('studio.agent.gone');
    if (!doc.session) return none('studio.agent.unsaved');
    if (!book) {
      const page = await tools.borrow('sessions');
      if (mine !== gen) return;
      if (!page?.reader) return none('studio.agent.noreader', { name: tools.title('sessions') });
      book = page.reader(pageContext('sessions'), body, { orders: true });
    }
    if (shown !== doc.session) {
      await book.open(doc.session, active);
      if (mine !== gen) return;
      shown = doc.session;
    } else await book.follow(active);
    if (mine === gen) why = book.end() === 0 && active ? t(doc.state === 'running' ? 'studio.agent.silent' : 'studio.agent.none.waits') : '';
  }

  // Who reads the end goes on reading it when what stands below grows.
  let atEnd = true;
  body.addEventListener('scroll', () => { atEnd = body.scrollHeight - body.scrollTop - body.clientHeight < 80; }, { passive: true });
  const sized = new ResizeObserver(() => { if (atEnd) body.scrollTop = body.scrollHeight; });
  sized.observe(body);

  // One look more after the work ended: what it wrote last.
  let was = false;
  const timer = setInterval(() => {
    if (!now || document.hidden || !el.isConnected) return;
    const active = ACTIVE.includes(doc?.state);
    if (active || was) look();
    was = active;
  }, LOOK_MS);

  return { el, show, focus: () => el.focus({ preventScroll: true }),
    hide: () => { const box = foot.querySelector('textarea'); if (box) drafts.set(foot.dataset.step, box.value); gen++; now = null; shown = ''; doc = docJob = null; foot.replaceChildren(); book?.close(); el.remove(); },
    stop: () => { gen++; now = null; clearInterval(timer); sized.disconnect(); book?.stop(); } };
}
