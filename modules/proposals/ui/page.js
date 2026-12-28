// Proposals page of the web interface: filters and runs on the left, one proposal on the right.
// Everything goes through this module's cli with --json; titles, comments and answers are text only.
const STATUSES = ['new', 'approved', 'rejected', 'taken', 'done'];
const MARKS = { new: 'needs', approved: 'idle', rejected: 'failed', taken: 'working', done: 'done' };
const RUN_MARKS = { collecting: 'working', thinking: 'working', done: 'done', failed: 'failed' };
const HORIZONS = ['continue', 'new'];
const EFFORTS = ['S', 'M', 'L', 'XL'];
const HINTS = ['code', 'research', 'write', 'ops', 'art', 'human'];
// The categories of config.default.toml; the human may list others, which are shown by name.
const CATEGORIES = ['upkeep', 'improve', 'build', 'automate', 'research', 'learn', 'security', 'art', 'concept', 'wild'];
const CHIPS = ['later', 'big', 'exists', 'useless', 'vague', 'risky'];
const FIELDS = ['title', 'summary', 'why', 'first_step', 'category', 'horizon', 'effort', 'impact', 'agent_hint', 'tags', 'sources', 'project'];
const PAGE = 100;

export default async function mount(root, ctx) {
  const { h, t, run, status, panel, guarded, when, toast, onEvents } = ctx;

  async function cli(args, stdin = '') {
    const r = await run({ entrypoint: 'cli', args: ['--json', ...args.map(String)], stdin });
    if (r.exit_code !== 0 || r.status !== 'ok') {
      throw new Error((r.stderr ?? '').trim().split('\n').at(-1).replace(/^proposals: /, '') || r.error || r.status);
    }
    if (r.truncated) throw new Error(t('ui.truncated'));
    return JSON.parse(r.stdout);
  }

  let alive = true;
  let seq = 0;
  let open = null; // the proposal on the right
  let shown = null; // the one its panel was drawn for
  let dirty = false; // unsaved typing on the right
  let filter = 'new';
  let limit = PAGE;
  let timer = 0;
  let viewed = null; // the run in the dialog
  const cfg = await cli(['config']);
  const isHuman = (actor) => actor === 'local' || cfg.gates.human_actors.includes(actor);

  const categoryName = (c) => (CATEGORIES.includes(c) ? t('category.' + c) : c);
  const option = (value, text, selected) => h('option', { value, selected: value === selected }, text);
  const tabs = h('div.inline', { role: 'group', 'aria-label': t('ui.filter') });
  const category = h('select', { 'aria-label': t('ui.field.category'), onchange: guarded(() => refilter()) },
    option('', t('ui.category.all'), ''), cfg.categories.map((c) => h('option', { value: c.name, title: c.description }, categoryName(c.name))));
  const grep = h('input.grow', { type: 'search', id: 'filter', maxLength: 200, placeholder: t('ui.search'), 'aria-label': t('ui.search') });
  const list = h('div');
  const runs = h('div');
  const details = h('div', { oninput: () => { dirty = true; } });
  const dialog = h('dialog.pr-dialog');
  root.replaceChildren(
    h('div.head', {}, tabs, h('div.push', {},
      h('button.btn', { type: 'button', onclick: () => formDialog(null) }, t('ui.add')),
      h('button.btn.primary', { type: 'button', onclick: guarded(runDialog) }, t('ui.run.new')))),
    h('form.inline', { onsubmit: guarded(() => refilter()) }, grep, category, h('button.btn', { type: 'submit' }, t('ui.find'))),
    h('div.grid2', {}, h('div', {}, list, runs), details), dialog);

  // --- Loading.

  function refilter() {
    limit = PAGE;
    return load();
  }

  async function load() {
    const mine = ++seq;
    const args = ['list', '--status', filter, '--limit', limit];
    if (category.value) args.push('--category', category.value);
    if (grep.value.trim()) args.push('--grep', grep.value.trim());
    // The list reads finished answers first, so the counts and runs come after it.
    const items = await cli(args);
    const [st, last, doc] = await Promise.all([cli(['status']), cli(['runs', '--limit', 5]),
      open === null ? null : cli(['show', open]).catch(() => null)]);
    if (!alive || mine !== seq) return;
    drawTabs(st.counts);
    drawList(items);
    drawRuns(last);
    // A reload never throws away what the human is typing.
    if (!(dirty && doc && shown === doc.id)) drawDetails(doc);
    clearTimeout(timer);
    // Nothing reports a finished answer until somebody asks the worker for it.
    if (st.active_run) poll();
    // An open run dialog follows its run.
    const run = dialog.open && last.find((x) => x.id === viewed?.id);
    if (run && run.status !== viewed.status) await runView(run.id);
  }

  function poll() {
    clearTimeout(timer);
    timer = setTimeout(() => (document.hidden ? poll() : load().catch(() => { if (alive) poll(); })), 15000);
  }

  const pick = (id) => guarded(async () => {
    open = id;
    dirty = false;
    await load();
    // On a narrow screen the details lie below the list.
    if (details.getBoundingClientRect().top > window.innerHeight - 80) details.scrollIntoView();
  });

  // act runs one change and shows the proposal it changed.
  async function act(args, stdin) {
    const res = await cli(args, stdin);
    dirty = false;
    await load();
    return res;
  }

  // sure makes a button that asks once: the first click arms it.
  function sure(label, question, fn) {
    let armed = false;
    const btn = h('button.btn.danger', { type: 'button',
      onblur: () => { armed = false; btn.textContent = label; },
      onclick: guarded(async () => {
        if (armed) return fn();
        armed = true;
        btn.textContent = question;
      }) }, label);
    return btn;
  }

  // An end nobody checked never reads as plainly done.
  const unchecked = (p) => p.status === 'done' && !p.work?.checked_by;
  const mark = (p) => (unchecked(p) ? status('needs', t('ui.unchecked')) : status(MARKS[p.status] ?? 'idle', t('ui.status.' + p.status)));

  // --- Left: tabs, list, runs.

  function drawTabs(counts) {
    const all = STATUSES.reduce((n, s) => n + counts[s], 0);
    tabs.replaceChildren(...[...STATUSES, 'all'].map((s) => h('button.btn.pr-tab', { type: 'button', 'aria-pressed': String(s === filter),
      onclick: guarded(async () => { filter = s; await refilter(); }) }, t('ui.status.' + s), h('span.mute', {}, String(s === 'all' ? all : counts[s])))));
  }

  function drawList(items) {
    const more = items.length >= limit;
    list.replaceChildren(panel(`${t('ui.status.' + filter)}: ${items.length}${more ? '+' : ''}`, items.length === 0
      ? h('p.empty', {}, t(filter === 'new' && !category.value && !grep.value.trim() ? 'ui.empty.new' : 'ui.empty'))
      : h('ul.rows', {}, items.map((p) => h('li', {},
        h('button.btn.ghost.pr-row', { type: 'button', 'aria-current': p.id === open ? 'true' : null, onclick: pick(p.id) }, p.title),
        h('div.inline.pr-meta', {}, (filter === 'all' || unchecked(p)) && mark(p), p.status === 'new' && p.work?.state === 'back' && status('failed', t('ui.work.back')), h('span.badge', {}, categoryName(p.category)),
          p.effort && h('span.act', {}, p.effort), p.impact > 0 && h('span.act', {}, t('ui.impact', { n: p.impact })),
          h('span.act', {}, p.proposed_by), p.comments?.length > 0 && h('span.act', {}, t('ui.comments', { n: p.comments.length })), h('span.act', {}, '#' + p.id)))),
      more && h('li', {}, h('button.btn', { type: 'button', onclick: guarded(() => { limit += PAGE; return load(); }) }, t('ui.more'))))));
  }

  function drawRuns(rs) {
    runs.replaceChildren(panel(t('ui.runs'), rs.length === 0 ? h('p.empty', {}, t('ui.runs.empty')) : h('ul.rows', {}, rs.map((r) => h('li', {},
      status(RUN_MARKS[r.status] ?? 'idle', t('ui.run.' + r.status)),
      h('button.btn.ghost', { type: 'button', onclick: guarded(() => runView(r.id)) }, t('ui.run.n', { id: r.id })),
      h('span.grow.small', {}, runNote(r)), h('time', {}, when(r.created_at).slice(0, 16)))))));
  }

  function runNote(r) {
    if (r.status === 'done') return t('ui.run.result', { kept: r.kept?.length ?? 0, skipped: r.skipped?.length ?? 0 });
    return r.error || t('ui.run.asked', { n: r.count, agent: r.agent });
  }

  // --- Right: one proposal.

  const value = (v) => (Array.isArray(v) ? v.join(', ') : v ? String(v) : '–');
  const same = (a, b) => value(a) === value(b);
  const row = (k, v) => [h('dt', {}, k), h('dd', {}, v)];
  // facts builds a list of pairs; a missing one is left out.
  const facts = (...pairs) => h('dl.facts', {}, pairs.filter(Boolean).flat());
  const plain = (k, v) => (k === 'category' ? value(categoryName(v)) : value(v));
  const changed = (k, before, after) => row(t('ui.field.' + k), [h('del', {}, plain(k, before)), ' → ', plain(k, after)]);

  function drawDetails(p) {
    dirty = false;
    shown = p?.id ?? null;
    if (!p) {
      open = null;
      return details.replaceChildren(panel(t('ui.details'), h('p.empty', {}, t('ui.pick'))));
    }
    const long = (k) => p[k] && [h('h3', {}, t('ui.field.' + k)), h('p.pr-text', {}, p[k])];
    details.replaceChildren(
      panel(`#${p.id}`, h('div.body', {},
        h('h2.pr-title', {}, p.title), verdict(p),
        long('summary'), long('why'), long('first_step'),
        facts(...['category', 'horizon', 'effort', 'impact', 'agent_hint', 'tags', 'sources', 'project']
          .filter((k) => value(p[k]) !== '–').map((k) => row(t('ui.field.' + k), word(k, p[k]))),
        row(t('ui.by'), p.proposed_by + (p.run ? ` (${t('ui.run.n', { id: p.run })})` : '')),
        row(t('ui.created'), when(p.created_at)),
        p.decided_by && row(t('ui.decided'), `${p.decided_by}, ${when(p.decided_at)}`),
        p.reason && row(t('ui.reason'), p.reason),
        p.work && row(t('ui.work'), work(p.work)))), mark(p)),
      p.original ? panel(t('ui.original'), h('div.body', {}, original(p))) : '',
      panel(t('ui.comments', { n: p.comments?.length ?? 0 }), h('div.body', {},
        (p.comments ?? []).map((c) => h('div.well', {}, h('div.inline.small.mute', {}, h('b', {}, c.actor), when(c.at)), h('div.pr-text', {}, c.text))),
        commentForm(p))),
      panel(t('ui.history'), h('ul.rows', {}, p.history.slice().reverse().map(entry))));
  }

  // work says what became of the last work sent for this proposal.
  function work(w) {
    const how = w.state !== 'done' ? t('ui.work.' + w.state) : w.checked_by ? `${t('ui.work.done')} (${w.checked_by})` : t('ui.unchecked');
    return `${how}${w.note ? `: ${w.note}` : ''} – ${t('ui.work.where', { slot: w.slot, job: w.job ?? '–' })}, ${when(w.at)}`;
  }

  // word shows a closed value in the reader's language and anything else as it is.
  function word(k, v) {
    if (k === 'horizon' || k === 'agent_hint') return t(`ui.${k}.${v}`);
    if (k === 'impact') return `${v}/5`;
    return plain(k, v);
  }

  function original(p) {
    const diff = FIELDS.filter((k) => !same(p.original[k], p[k]));
    return diff.length === 0 ? h('p.mute', {}, t('ui.original.same')) : facts(...diff.map((k) => changed(k, p.original[k], p[k])));
  }

  function entry(e) {
    const key = 'ui.action.' + e.action;
    const label = t(key);
    const d = e.data ?? {};
    const changes = Object.entries(d.changes ?? {});
    return h('li', {}, h('time', {}, when(e.at).slice(0, 16)), h('span.act', {}, e.actor), h('span.grow', {}, label.startsWith('module.') ? e.action : label,
      d.reason && h('span.mute', {}, ` – ${d.reason}`), d.project_dropped && h('span.mute', {}, ` – ${t('ui.field.project')}: ${d.project_dropped}`)),
    changes.length > 0 && h('dl.facts.pr-wide', {}, changes.flatMap(([k, c]) => changed(k, c.before, c.after))));
  }

  function verdict(p) {
    const slot = h('div');
    const btn = (label, fn, cls = '.btn') => h('button' + cls, { type: 'button', onclick: fn }, label);
    const box = h('div.inline', {},
      p.status === 'new' && btn(t('ui.approve'), guarded(async () => { await act(['approve', p.id]); toast(t('ui.approved', { id: p.id })); }), '.btn.primary'),
      (p.status === 'new' || p.status === 'approved') && btn(t('ui.reject'), () => {
        if (slot.firstChild) return slot.replaceChildren();
        slot.replaceChildren(rejectForm(p));
        slot.querySelector('textarea').focus();
      }, '.btn.danger'),
      p.status === 'taken' && sure(t('ui.reopen'), t('ui.reopen.sure'), () => act(['reopen', p.id])),
      ['approved', 'rejected', 'done'].includes(p.status) && btn(t('ui.reopen'), guarded(() => act(['reopen', p.id]))),
      !['taken', 'done'].includes(p.status) && btn(t('ui.edit'), () => formDialog(p)),
      p.status === 'rejected' && sure(t('ui.purge'), t('ui.purge.sure'), async () => { await act(['purge', p.id]); toast(t('ui.purged', { id: p.id })); }));
    return h('div', {}, box, slot);
  }

  function rejectForm(p) {
    const required = !isHuman(p.proposed_by);
    const reason = h('textarea', { required, minLength: 3, maxLength: 500 });
    return h('form.form.well', { onsubmit: guarded(async () => {
      const text = reason.value.trim();
      if (required && text.length < 3) throw new Error(t('ui.reject.need'));
      await act(['reject', p.id, '--reason', text]);
      toast(t('ui.rejected', { id: p.id }));
    }) },
    h('label', {}, t(required ? 'ui.reject.why' : 'ui.reject.optional'), reason),
    h('div.inline', { role: 'group', 'aria-label': t('ui.chips') }, CHIPS.map((c) => h('button.btn', { type: 'button', onclick: () => {
      const said = t('ui.chip.' + c);
      if (!reason.value.includes(said)) reason.value = [reason.value.trim(), said].filter(Boolean).join(' ');
      dirty = true;
      reason.focus();
    } }, t('ui.chip.' + c)))),
    h('div', {}, h('button.btn.danger', { type: 'submit' }, t('ui.reject.do'))));
  }

  function commentForm(p) {
    const text = h('textarea', { required: true, maxLength: 2000, 'aria-label': t('ui.comment') });
    return h('form.form', { onsubmit: guarded(() => act(['comment', p.id, '-'], text.value)) }, text,
      h('div', {}, h('button.btn', { type: 'submit' }, t('ui.comment'))));
  }

  // --- Dialogs: a proposal's fields, a run to start, a run to read.

  function show(heading, ...kids) {
    viewed = null;
    dialog.replaceChildren(h('div', {}, h('div.head', {}, h('h2', {}, heading), h('div.push', {}, h('button.btn', { type: 'button', onclick: () => dialog.close() }, t('ui.close')))), ...kids.flat(2)));
    if (!dialog.open) dialog.showModal();
    dialog.scrollTop = 0;
  }

  function formDialog(p) {
    const select = (k, values, words) => h('select', {}, option('', '–', p?.[k] ?? ''), values.map((v) => option(v, words ? t(`ui.${k}.${v}`) : v, p?.[k])));
    const area = (k, maxLength) => h('textarea', { maxLength, value: p?.[k] ?? '' });
    const cats = cfg.categories.map((c) => c.name);
    if (p && !cats.includes(p.category)) cats.unshift(p.category);
    const f = {
      title: h('input', { type: 'text', required: true, minLength: 3, maxLength: 120, value: p?.title ?? '', autocomplete: 'off' }),
      category: h('select', { required: true }, !p && option('', '–', ''), cats.map((c) => option(c, categoryName(c), p?.category))),
      summary: area('summary', 2000), why: area('why', 1000), first_step: area('first_step', 500),
      horizon: select('horizon', HORIZONS, true), effort: select('effort', EFFORTS), impact: h('select', {}, option('', '–', ''), [1, 2, 3, 4, 5].map((n) => option(String(n), String(n), String(p?.impact || '')))),
      agent_hint: select('agent_hint', HINTS, true),
      tags: h('input', { type: 'text', value: (p?.tags ?? []).join(', '), autocomplete: 'off' }),
      sources: h('textarea', { value: (p?.sources ?? []).join('\n') }),
      project: h('input', { type: 'text', value: p?.project ?? '', placeholder: '~/…', autocomplete: 'off', spellcheck: false }),
    };
    // A value that was set cannot be emptied for these: the cli takes only a listed one.
    if (p?.impact) f.impact.options[0].remove();
    const flag = { first_step: '--first-step', agent_hint: '--hint' };
    const lists = { tags: ['--tag', ','], sources: ['--source', '\n'] };
    const save = guarded(async () => {
      const args = [];
      for (const [k, el] of Object.entries(f)) {
        if (lists[k]) {
          const [one, sep] = lists[k];
          const items = el.value.split(sep).map((x) => x.trim()).filter(Boolean);
          if (items.length > 8) throw new Error(t('ui.eight', { field: t('ui.field.' + k) }));
          if (items.join('\n') === (p?.[k] ?? []).join('\n')) continue;
          if (items.length === 0) args.push(one + 's', '');
          else for (const x of items) args.push(one, x);
        } else if (el.value.trim() !== String(p?.[k] || '')) args.push(flag[k] ?? '--' + k, el.value.trim());
      }
      if (args.length === 0) return dialog.close();
      const res = await cli(p ? ['edit', p.id, ...args] : ['add', ...args]);
      dialog.close();
      open = p ? p.id : res.id;
      dirty = false;
      await load();
      toast(t(p ? 'ui.saved' : 'ui.added', { id: open }));
    });
    show(p ? `${t('ui.edit')} #${p.id}` : t('ui.add'), h('form.form', { onsubmit: save },
      p && !p.original && !isHuman(p.proposed_by) && h('p.small.mute', {}, t('ui.edit.keeps')),
      ['title', 'summary', 'why', 'first_step'].map((k) => h('label', {}, t('ui.field.' + k), f[k])),
      h('div.pr-cols', {}, ['category', 'horizon', 'effort', 'impact', 'agent_hint'].map((k) => h('label', {}, t('ui.field.' + k), f[k]))),
      h('label', {}, `${t('ui.field.tags')} – ${t('ui.tags.help')}`, f.tags),
      h('label', {}, `${t('ui.field.sources')} – ${t('ui.sources.help')}`, f.sources),
      h('label', {}, `${t('ui.field.project')} – ${t('ui.project.help')}`, f.project),
      h('div', {}, h('button.btn.primary', { type: 'submit' }, t(p ? 'ui.save' : 'ui.add')))));
    f.title.focus();
  }

  const manifest = (m) => h('div.table-wrap', {}, h('table', {},
    h('thead', {}, h('tr', {}, ['source', 'bytes', 'items', 'note'].map((k) => h('th', { scope: 'col', className: k === 'bytes' || k === 'items' ? 'num' : '' }, t('ui.pack.' + k))))),
    h('tbody', {}, (m ?? []).map((s) => h('tr', {}, h('td.pr-path', {}, s.name), h('td.num', {}, String(s.bytes)), h('td.num', {}, String(s.items)), h('td', {}, s.note ?? ''))))));
  const lenses = (ls) => (ls?.length ? [h('h3', {}, t('ui.lenses')), h('ul', {}, ls.map((l) => h('li', {}, l)))] : null);

  async function runDialog() {
    const st = await cli(['status']);
    if (st.active_run) return runView(st.active_run.id);
    const count = h('input', { type: 'number', min: 1, max: 20, required: true, value: String(cfg.proposer.count) });
    const focus = h('input', { type: 'text', maxLength: 300, autocomplete: 'off' });
    const agent = h('input', { type: 'text', value: st.agent, required: true, pattern: '[a-z0-9]+(-[a-z0-9]+)*', maxLength: 64, autocomplete: 'off', spellcheck: false });
    const out = h('div');
    const opts = () => ['--count', count.value, ...(focus.value.trim() ? ['--focus', focus.value.trim()] : [])];
    show(t('ui.run.new'),
      h('p.small.mute', {}, t('ui.run.help')),
      h('form.form', { onsubmit: guarded(async () => {
        const r = await cli(['propose', ...opts(), '--agent', agent.value.trim()]);
        toast(t('ui.run.started', { id: r.id }));
        await runView(r.id);
        await load();
      }) },
      h('div.pr-cols', {}, h('label', {}, t('ui.run.count'), count), h('label', {}, t('ui.run.agent'), agent)),
      h('label', {}, t('ui.run.focus'), focus),
      h('div.inline', {}, h('button.btn.primary', { type: 'submit' }, t('ui.run.start')),
        h('button.btn', { type: 'button', onclick: guarded(async () => {
          if (!count.reportValidity()) return;
          const p = await cli(['pack', ...opts()]);
          out.replaceChildren(h('h3', {}, t('ui.pack')), h('p.small.mute', {}, t('ui.pack.help')),
            h('p', {}, t('ui.pack.size', { bytes: p.bytes, limit: p.limit })), manifest(p.manifest), ...(lenses(p.lenses) ?? []),
            h('details', {}, h('summary', {}, t('ui.pack.text')), h('pre.out', {}, p.prompt)));
        }) }, t('ui.pack.show')))), out);
  }

  async function runView(id) {
    const r = await cli(['run', id]);
    show(t('ui.run.n', { id: r.id }),
      h('p', {}, status(RUN_MARKS[r.status] ?? 'idle', t('ui.run.' + r.status)), r.status === 'failed' ? '' : ` · ${runNote(r)}`),
      r.error && h('p.pr-bad', {}, r.error),
      facts(row(t('ui.run.agent'), r.agent), row(t('ui.run.count'), String(r.count)), r.focus && row(t('ui.run.focus'), r.focus),
        row(t('ui.by'), r.requested_by), row(t('ui.created'), when(r.created_at)), r.finished_at && row(t('ui.run.finished'), when(r.finished_at)),
        r.job && row(t('ui.run.job'), `${r.job} (${r.job_state ?? '–'})`), r.pack_bytes && row(t('ui.pack'), t('ui.bytes', { n: r.pack_bytes }))),
      r.kept?.length > 0 && [h('h3', {}, t('ui.run.kept')), h('div.inline', {}, r.kept.map((k) => h('button.btn', { type: 'button',
        onclick: guarded(async () => { dialog.close(); await pick(k)(); }) }, '#' + k)))],
      r.skipped?.length > 0 && [h('h3', {}, t('ui.run.skipped')), h('ul', {}, r.skipped.map((s) => h('li', {}, h('b', {}, s.title || '–'), ' – ', s.reason)))],
      h('h3', {}, t('ui.manifest')), manifest(r.manifest), lenses(r.lenses));
    viewed = { id: r.id, status: r.status };
  }

  onEvents(() => load().catch(() => {}));
  await load();
  return () => {
    alive = false;
    clearTimeout(timer);
    if (dialog.open) dialog.close();
  };
}
