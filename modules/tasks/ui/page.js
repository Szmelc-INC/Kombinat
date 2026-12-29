// Tasks page of the web interface: list and filter on the left, one task on the right.
const STATUSES = ['idea', 'planned', 'queued', 'running', 'done', 'failed', 'dropped'];
const IDLE = ['idea', 'planned', 'failed']; // states in which an agent may be given the task
const MARKS = { running: 'working', done: 'done', failed: 'failed' };

// order is the text an agent gets for a task: body.prompt as it is, else the title and the
// description in the frame the worker uses for a task (modules/worker, TaskPrompt).
export function order(task) {
  const { prompt, summary } = task.body ?? {};
  if (typeof prompt === 'string' && prompt.trim()) return prompt;
  return 'You are an agent in the Kombinat system. Do the task below and answer concisely, in the language of the task.\n\n# Task\n' + task.title + '\n'
    + (typeof summary === 'string' && summary.trim() ? `\n# Description\n${summary}\n` : '');
}

// plain writes any value of a body as text, without JSON's marks.
export function plain(v) {
  if (v === null || v === undefined) return '';
  if (Array.isArray(v)) return v.map(plain).join(v.some((x) => x && typeof x === 'object') ? '\n' : ', ');
  if (typeof v === 'object') return Object.entries(v).map(([k, x]) => `${k}: ${plain(x)}`).join('\n');
  return String(v);
}

// clip shortens a line to a number of bytes, whole characters only.
function clip(text, max) {
  const enc = new TextEncoder();
  let out = '';
  let n = 0;
  for (const c of text) {
    if ((n += enc.encode(c).length) > max) break;
    out += c;
  }
  return out;
}

export default async function mount(root, ctx) {
  const { h, t, api, status, panel, guarded, when, toast, onEvents } = ctx;
  let tasks = [];
  // A link may name the task: #/m/tasks/12.
  let open = Number(/^#\/m\/[^/]+\/(\d+)$/.exec(location.hash)?.[1]) || null;
  let seq = 0;
  let dirty = false; // unsaved typing in the details
  let shownID = null;
  const mark = (s) => status(MARKS[s] ?? 'idle', t('status.' + s));
  const options = (selected, first) => [first && h('option', { value: '' }, first),
    ...STATUSES.map((s) => h('option', { value: s, selected: s === selected }, t('status.' + s)))];

  const title = h('input.grow', { type: 'text', required: true, maxLength: 200, placeholder: t('field.title'), 'aria-label': t('field.title'), autocomplete: 'off' });
  const filter = h('select', { 'aria-label': t('field.status'), onchange: () => draw() }, options('', t('filter.all')));
  const list = h('div');
  const details = h('div', { oninput: () => { dirty = true; } });
  root.replaceChildren(
    h('form.inline', { onsubmit: guarded(async () => {
      const made = await api({ op: 'add', title: title.value.trim() });
      title.value = '';
      open = made.task?.id ?? open;
      await load();
    }) }, title, h('button.btn.primary', { type: 'submit' }, t('add')), filter),
    h('div.grid2', {}, list, details));

  async function load() {
    const mine = ++seq;
    const got = (await api({ op: 'list' })).tasks;
    const shown = open === null ? null : await api({ op: 'show', id: open }).catch(() => null);
    if (mine !== seq) return;
    tasks = got;
    // A reload never throws away what the human is typing.
    if (dirty && shownID === open && shown) return draw();
    if (!shown) open = null;
    draw();
    show(shown);
  }

  function draw() {
    const rows = tasks.filter((x) => !filter.value || x.status === filter.value);
    list.replaceChildren(panel(`${t('title')}: ${rows.length}`, rows.length === 0 ? h('p.empty', {}, t('empty')) : h('ul.rows', {}, rows.map((x) =>
      h('li', {}, mark(x.status),
        h('button.btn.ghost.grow', { type: 'button', 'aria-current': x.id === open ? 'true' : null, onclick: guarded(async () => { open = x.id; await load(); }) }, x.title),
        x.owner && h('span.act', {}, x.owner), x.comments > 0 && h('span.act', {}, `${t('comments')}: ${x.comments}`), h('span.act', {}, '#' + x.id))))));
  }

  function show(doc) {
    dirty = false;
    shownID = doc?.task.id ?? null;
    if (!doc) return details.replaceChildren();
    const { task, children, comments } = doc;
    const f = {
      title: h('input', { type: 'text', value: task.title, required: true, maxLength: 200 }),
      status: h('select', {}, options(task.status)),
      priority: h('input', { type: 'number', step: 1, value: String(task.priority) }),
      owner: h('input', { type: 'text', value: task.owner ?? '', autocomplete: 'off' }),
    };
    const save = guarded(async () => {
      const change = { op: 'update', id: task.id };
      if (f.title.value !== task.title) change.title = f.title.value;
      if (f.status.value !== task.status) change.status = f.status.value;
      if (Number(f.priority.value) !== task.priority) change.priority = Number(f.priority.value);
      if (f.owner.value !== (task.owner ?? '')) change.owner = f.owner.value;
      if (Object.keys(change).length > 2) await api(change);
      dirty = false;
      await load();
    });
    // Deleting asks once: the first click arms the button.
    let armed = false;
    const del = h('button.btn.danger', { type: 'button', onclick: guarded(async (e) => {
      if (!armed) {
        armed = true;
        del.textContent = t('delete.sure');
        return;
      }
      await api({ op: 'delete', id: task.id });
      open = null;
      await load();
    }) }, t('delete'));
    const slot = h('div');
    const give = h('button.btn', { type: 'button', hidden: !IDLE.includes(task.status), onclick: guarded(async () => { await offer(task, slot, give); }) }, t('give'));
    details.replaceChildren(
      panel(`#${task.id}`, h('div.body', {}, h('form.form', { onsubmit: save },
        ...Object.entries(f).map(([k, el]) => h('label', {}, t('field.' + k), el)),
        h('div.inline', {}, h('button.btn', { type: 'submit' }, t('save')), give, del)), slot, notes(task.body),
      h('p.small.mute', {}, when(task.updated_at)))),
      children.length ? panel(t('children'), h('ul.rows', {}, children.map((c) => h('li', {}, mark(c.status),
        h('button.btn.ghost.grow', { type: 'button', onclick: guarded(async () => { open = c.id; await load(); }) }, c.title))))) : '',
      panel(`${t('comments')}: ${count(comments)}`, h('div.body', {}, comments.map((c) => thread(task.id, c)), form(task.id, null))));
  }

  // notes shows the body: the description as text, the rest by name.
  function notes(body) {
    const { summary, ...rest } = body ?? {};
    const more = Object.entries(rest).filter(([, v]) => plain(v) !== '');
    return [typeof summary === 'string' ? summary.trim() && h('div.prose.tk-note', {}, summary) : summary !== undefined && h('div.prose.tk-note', {}, plain(summary)),
      more.length > 0 && h('dl.facts.tk-note', {}, more.map(([k, v]) => [h('dt', {}, k === 'prompt' ? t('body.prompt') : k), h('dd.prose', {}, plain(v))]))];
  }

  // --- Give the task to an agent: the dispatcher picks one, the worker runs the job by its own rules and stamps.

  async function dispatcher(...args) {
    let r;
    try {
      r = await ctx.call('dispatcher', '--json', ...args);
    } catch (err) {
      throw err.status === 404 ? new Error(t('give.off')) : err;
    }
    if (r.status !== 'ok') throw new Error((r.stderr ?? '').trim().split('\n').at(-1).replace(/^dispatcher: /, '') || r.error || r.status);
    return JSON.parse(r.stdout);
  }

  const job = (id) => h('a.btn', { href: '#/m/worker/' + id }, t('give.job', { id }));

  // offer shows the exact text before anything is sent; nothing leaves without the second button.
  async function offer(task, slot, give) {
    const going = (await dispatcher('list', '--limit', '200')).find((d) => d.task === String(task.id));
    if (going) {
      slot.replaceChildren(h('div.well', {}, h('p', {}, t('give.going')), going.job ? job(going.job) : h('p.small.mute', {}, going.reason ?? '')));
      return;
    }
    const was = dirty;
    const text = h('textarea', { required: true, rows: 10, value: order(task), 'aria-label': t('give.text') });
    const web = h('input', { type: 'checkbox' });
    const close = () => { slot.replaceChildren(); give.hidden = false; dirty = was; };
    dirty = true; // a live reload must not take the text away
    give.hidden = true;
    slot.replaceChildren(h('form.form.well', { onsubmit: guarded(async () => {
      const made = await dispatcher('enqueue', 'auto', '--stdin', '--title', clip(task.title, 200), '--task', String(task.id), '--hint', web.checked ? 'research' : 'write', { stdin: text.value });
      dirty = false;
      if (made.status === 'failed') throw new Error(made.reason || t('status.failed'));
      if (made.job) {
        location.hash = '#/m/worker/' + made.job;
        return;
      }
      await load();
      toast(t('give.waits', { why: made.reason ?? '' }));
    }) }, h('label', {}, t('give.text'), text), h('div.inline', {}, h('label.inline', {}, web, t('give.web'))), h('p.small.mute', {}, t('give.help')),
    h('div.inline', {}, h('button.btn.primary', { type: 'submit' }, t('give.send')), h('button.btn', { type: 'button', onclick: close }, t('give.cancel')))));
    text.focus();
    text.setSelectionRange(0, 0);
  }

  const count = (cs) => cs.reduce((n, c) => n + 1 + count(c.replies), 0);

  function thread(task, c) {
    const slot = h('div');
    return h('div.well', {}, h('div.inline.small.mute', {}, h('b', {}, c.author), when(c.created_at),
      h('button.btn.ghost', { type: 'button', onclick: () => slot.replaceChildren(form(task, c.id)) }, t('reply'))),
    h('div.prose', {}, c.text), slot, c.replies.map((r) => thread(task, r)));
  }

  function form(task, replyTo) {
    const text = h('textarea', { required: true, 'aria-label': t('comment') });
    return h('form.form', { onsubmit: guarded(async () => {
      const req = { op: 'comment.add', task, text: text.value };
      if (replyTo !== null) req.reply_to = replyTo;
      await api(req);
      dirty = false;
      await load();
    }) }, text, h('div', {}, h('button.btn', { type: 'submit' }, t('comment'))));
  }

  onEvents(() => load().catch(() => {}));
  await load();
  return () => { seq++; };
}
