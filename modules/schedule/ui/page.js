// Schedule page of the web interface: why it sends or not, the slots on day lines, one slot.
// Everything goes through this module's cli with --json; titles, notes and reasons are text only.
const STATES = ['planned', 'held', 'sending', 'sent', 'done', 'failed', 'cancelled'];
const MARKS = { planned: 'idle', held: 'needs', sending: 'working', sent: 'working', done: 'done', failed: 'failed', cancelled: 'done' };
const DAYS = 7; // the most day lines
const STEP = 5; // minutes a dragged slot snaps to
const LANE = 60; // minutes two markers in one lane keep apart, so they never overlap
const LIMIT = 300;
const MIN = 60000;

export default async function mount(root, ctx) {
  const { h, t, run, status, panel, guarded, when, toast, onEvents } = ctx;

  async function cli(...args) {
    const r = await run({ entrypoint: 'cli', args: ['--json', ...args.map(String)] });
    if (r.exit_code !== 0 || r.status !== 'ok') {
      throw new Error((r.stderr ?? '').trim().split('\n').at(-1).replace(/^schedule: /, '') || r.error || r.status);
    }
    if (r.truncated) throw new Error(t('ui.truncated'));
    return JSON.parse(r.stdout);
  }

  let alive = true;
  let seq = 0;
  let open = null; // the slot on the right
  let shown = null;
  let dirty = false; // unsaved typing on the right
  let filter = 'open';
  let move = null; // a marker on its way: {slot, at, el, ghost}
  let late = false; // a reload that waits for the marker to land
  let rows = []; // the day lines: {day, track}
  let st = null;
  let across = null; // how far the day lines are scrolled on a narrow screen

  const top = h('div');
  const line = h('div');
  const list = h('div');
  const details = h('div', { oninput: () => { dirty = true; } });
  const pace = h('div');
  const state = h('select', { 'aria-label': t('ui.state'), onchange: guarded(() => { filter = state.value; return load(); }) },
    ['open', ...STATES, 'all'].map((s) => h('option', { value: s }, t('ui.state.' + s))));
  root.replaceChildren(top, line, h('div.grid2', {}, h('div', {}, list, pace), details));

  // --- Time.

  const pad = (n) => String(n).padStart(2, '0');
  const hm = (d) => `${pad(d.getHours())}:${pad(d.getMinutes())}`;
  const short = (ts) => when(ts).slice(0, 16);
  const midnight = (d, add = 0) => new Date(d.getFullYear(), d.getMonth(), d.getDate() + add);
  const minutes = (d) => d.getHours() * 60 + d.getMinutes();
  // The first full step from now: a pin in the past would leave at once in auto mode.
  const soonest = () => new Date(Math.ceil(Date.now() / (STEP * MIN)) * STEP * MIN);
  const place = (el, d) => { el.style.left = `${(minutes(d) / 1440) * 100}%`; };

  // --- Loading.

  async function load() {
    if (move) {
      late = true;
      return;
    }
    const mine = ++seq;
    const [now, live, listed, doc] = await Promise.all([cli('status'), cli('list', '--status', 'open', '--limit', LIMIT),
      filter === 'open' ? null : cli('list', '--status', filter, '--limit', 100), open === null ? null : cli('show', open).catch(() => null)]);
    if (!alive || mine !== seq) return;
    if (move) {
      late = true;
      return;
    }
    st = now;
    drawTop();
    drawLine(live);
    drawList(listed ?? live);
    drawPace();
    // A reload never throws away what the human is typing.
    if (!(dirty && doc && shown === doc.id)) drawDetails(doc);
  }

  const pick = (id) => guarded(async () => {
    open = id;
    dirty = false;
    await load();
    // On a narrow screen the details lie below the list.
    if (details.getBoundingClientRect().top > window.innerHeight - 80) details.scrollIntoView();
  });

  async function act(...args) {
    const res = await cli(...args);
    dirty = false;
    await load();
    return res;
  }

  // sure makes a button that asks once: the first click arms it.
  function sure(cls, label, question, fn) {
    let armed = false;
    const btn = h('button.btn' + cls, { type: 'button',
      onblur: () => { armed = false; btn.textContent = label; },
      onclick: guarded(async () => {
        if (armed) return fn();
        armed = true;
        btn.textContent = question;
      }) }, label);
    return btn;
  }

  // --- The mode and why it sends or not.

  // why says in the reader's language what the module's gate checks, in the gate's order.
  function why() {
    const { mode, pace: p, sends: s, hours } = st;
    if (mode === 'off' || mode === 'plan') return t('ui.why.' + mode);
    if (st.can_send) return t('ui.why.open');
    if (!st.in_hours) return t('ui.why.hours', hours);
    if (s.in_flight >= p.max_in_flight) return t('ui.why.flight', { n: s.in_flight, max: p.max_in_flight });
    if (s.waiting_stamp >= p.max_waiting_stamp) return t('ui.why.stamp', { n: s.waiting_stamp, max: p.max_waiting_stamp });
    if (s.last_hour >= p.per_hour) return t('ui.why.hour', { n: s.last_hour, max: p.per_hour });
    if (s.today >= p.per_day) return t('ui.why.day', { n: s.today, max: p.per_day });
    if (s.last_sent) return t('ui.why.gap', { n: p.min_gap_minutes, at: short(s.last_sent) });
    return st.gate;
  }

  // note says in the reader's language what status could not find out; the reason itself stays as it came.
  function note(n) {
    if (n === 'no module bus: approved proposals not counted') return t('ui.note.bus');
    return n.startsWith('proposals: ') ? t('ui.note.proposals', { why: n.slice(11) }) : n;
  }

  function drawTop() {
    const kpi = (n, label) => h('div.kpi', {}, h('b', {}, String(n)), h('span', {}, label));
    top.replaceChildren(
      panel(t('ui.mode'), h('div.body', {},
        h('div.inline', {}, status(st.can_send ? 'working' : 'idle', t('ui.mode.' + st.mode)), h('span.grow', {}, why()),
          h('button.btn', { type: 'button', disabled: st.mode === 'off', title: t('ui.plan.help'), onclick: guarded(async () => {
            const r = await act('plan');
            toast(t('ui.plan.did', { planned: r.planned?.length ?? 0, held: r.held?.length ?? 0, cancelled: r.cancelled?.length ?? 0 }));
          }) }, t('ui.plan')),
          sure('', t('ui.replan'), t('ui.replan.sure'), async () => {
            const r = await act('replan');
            toast(t('ui.replan.did', { n: Object.keys(r.moved ?? {}).length }));
          })),
        st.waiting > 0 && h('p.small', {}, t('ui.waiting', { n: st.waiting })),
        st.for_human?.length > 0 && h('p.small.mute', {}, t('ui.forhuman', { ids: st.for_human.map((n) => '#' + n).join(', ') })),
        (st.notes ?? []).map((n) => h('p.small.sc-bad', {}, note(n))))),
      h('div.kpis', {}, kpi(st.counts.planned, t('ui.state.planned')), kpi(st.counts.held, t('ui.state.held')),
        kpi(st.sends.in_flight + st.sends.waiting_stamp, t('ui.running')), kpi(`${st.sends.today}/${st.pace.per_day}`, t('ui.today')),
        kpi(st.next_due ? short(st.next_due).slice(5) : '–', t('ui.next'))));
  }

  // --- Day lines.

  // off gives the parts of a day outside the hours, in this browser's minutes; the hours are the server's.
  function off() {
    const mins = (s) => Number(s.slice(0, 2)) * 60 + Number(s.slice(3));
    const shift = -new Date().getTimezoneOffset() - st.utc_offset_minutes;
    const [from, to] = [st.hours.from, st.hours.to].map((s) => (((mins(s) + shift) % 1440) + 1440) % 1440);
    if (from === to) return [];
    return (from < to ? [[0, from], [to, 1440]] : [[to, from]]).filter(([a, b]) => b > a);
  }

  function drawLine(slots) {
    const today = midnight(new Date());
    const timed = slots.map((s) => ({ s, at: new Date((s.status === 'sent' && s.sent_at) || s.scheduled_at) }));
    const lies = timed.filter((x) => !Number.isNaN(+x.at));
    const last = lies.reduce((n, x) => Math.max(n, Math.round((midnight(x.at) - today) / 864e5)), 0);
    const days = Math.min(Math.max(last + 1, 2), DAYS);
    const end = midnight(today, days);
    rows = Array.from({ length: days }, (_, i) => ({ day: midnight(today, i), track: h('div.sc-track') }));
    const shade = off();
    const nowLine = h('div.sc-now', { title: t('ui.now') });
    place(nowLine, new Date());
    rows.forEach(({ day, track }, i) => {
      const next = midnight(day, 1);
      track.append(...shade.map(([a, b]) => {
        const el = h('div.sc-off');
        el.style.left = `${(a / 1440) * 100}%`;
        el.style.width = `${((b - a) / 1440) * 100}%`;
        return el;
      }), ...(i === 0 ? [nowLine] : []));
      const lanes = [];
      for (const { s, at } of lies.filter((x) => x.at >= day && x.at < next).sort((a, b) => a.at - b.at)) {
        let lane = lanes.findIndex((m) => minutes(at) - m >= LANE);
        if (lane < 0) lane = lanes.length;
        lanes[lane] = minutes(at);
        const el = marker(s, at);
        el.style.top = `${lane * 28 + 4}px`;
        track.append(el);
      }
      track.style.height = `${Math.max(lanes.length, 1) * 28 + 6}px`;
    });
    const scale = h('div.sc-scale', {}, [0, 3, 6, 9, 12, 15, 18, 21].map((n) => {
      const el = h('span', {}, pad(n));
      el.style.left = `${(n / 24) * 100}%`;
      return el;
    }));
    const chips = (label, xs) => xs.length > 0 && h('div.inline.sc-chips', {}, h('span.small.mute', {}, label), xs.map(({ s }) =>
      h('button.btn', { type: 'button', title: s.title, 'aria-current': s.id === open ? 'true' : null, onclick: pick(s.id) }, h('span.sc-chip', {}, `#${s.id} ${s.title}`))));
    const old = lies.filter((x) => x.at < today && (x.s.status === 'planned' || x.s.status === 'held'));
    const loose = timed.filter((x) => Number.isNaN(+x.at));
    const far = lies.filter((x) => x.at >= end);
    const lang = document.documentElement.lang || 'en';
    const scroll = h('div.sc-scroll', { tabIndex: 0, role: 'group', 'aria-label': t('ui.line'), onscroll: () => { across = scroll.scrollLeft; } }, h('div.sc-days', {}, h('span'), scale,
      rows.flatMap(({ day, track }) => [h('span.sc-day', {}, day.toLocaleDateString(lang, { weekday: 'short', day: 'numeric', month: 'short' })), track])));
    line.replaceChildren(panel(t('ui.line'), h('div.body', {},
      h('p.small.mute', {}, t('ui.line.help')),
      chips(t('ui.line.old'), old), chips(t('ui.line.loose'), loose),
      scroll,
      chips(t('ui.line.far'), far),
      slots.length >= LIMIT && h('p.small.mute', {}, t('ui.line.cut', { n: LIMIT })),
      shade.length > 0 && h('p.small.mute', {}, t('ui.line.hours', st.hours)))));
    scroll.scrollLeft = across ?? Math.max(nowLine.offsetLeft - 60, 0);
  }

  function marker(s, at) {
    const movable = s.status === 'planned' || s.status === 'held';
    const label = [`#${s.id} ${s.title}`, short(at), t('ui.state.' + s.status), s.pinned && t('ui.pinned')].filter(Boolean).join(', ');
    const el = h('button.sc-slot.' + s.status, { type: 'button', title: label, 'aria-label': label, 'aria-current': s.id === open ? 'true' : null },
      s.pinned ? '⚲' : '', String(s.id));
    place(el, at);
    let from = null; // where the pointer went down
    let moved = false;
    el.addEventListener('click', (e) => {
      if (moved) {
        moved = false;
        return;
      }
      pick(s.id)(e);
    });
    if (!movable) return el;
    el.classList.add('movable');
    el.addEventListener('pointerdown', (e) => {
      if (e.button !== 0) return;
      moved = false;
      from = { x: e.clientX, y: e.clientY };
      el.setPointerCapture(e.pointerId);
    });
    el.addEventListener('pointermove', (e) => {
      if (!from) return;
      if (!move && Math.hypot(e.clientX - from.x, e.clientY - from.y) < 5) return;
      moved = true;
      const dist = (r) => { const b = r.track.getBoundingClientRect(); return Math.max(b.top - e.clientY, e.clientY - b.bottom, 0); };
      const row = rows.reduce((a, b) => (dist(b) < dist(a) ? b : a));
      const box = row.track.getBoundingClientRect();
      const n = Math.round(((e.clientX - box.left) / box.width) * (1440 / STEP)) * STEP;
      aim(s, el, new Date(row.day.getFullYear(), row.day.getMonth(), row.day.getDate(), 0, Math.min(Math.max(n, 0), 1440 - STEP)));
    });
    el.addEventListener('pointerup', () => {
      from = null;
      if (move) land();
    });
    el.addEventListener('pointercancel', () => {
      from = null;
      moved = false;
      drop();
    });
    el.addEventListener('keydown', (e) => {
      if (from) return; // the pointer has it
      const want = new Date(move?.at ?? at);
      const by = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
      const days = { ArrowUp: -1, ArrowDown: 1 }[e.key];
      if (by) want.setMinutes(want.getMinutes() + by * (e.shiftKey ? 60 : STEP));
      else if (days) want.setDate(want.getDate() + days);
      else if (move && e.key === 'Enter') {
        e.preventDefault();
        return land();
      } else if (move && e.key === 'Escape') return drop();
      else return;
      e.preventDefault();
      aim(s, el, want);
    });
    el.addEventListener('blur', () => { if (!from && !move?.landing) drop(); });
    return el;
  }

  // aim shows where a marker would land; nothing changes until it lands.
  function aim(s, el, want) {
    if (move?.landing) return;
    const first = soonest();
    const end = new Date(+midnight(rows.at(-1).day, 1) - STEP * MIN);
    const at = want < first ? first : want > end ? end : want;
    const row = rows.find((r) => at >= r.day && at < midnight(r.day, 1)) ?? rows[0];
    if (!move) move = { slot: s, el, ghost: h('div.sc-ghost', { role: 'status' }) };
    move.at = at;
    move.ghost.textContent = hm(at);
    place(move.ghost, at);
    if (move.ghost.parentNode !== row.track) row.track.append(move.ghost);
    el.classList.add('moving');
  }

  function drop() {
    if (!move) return;
    move.ghost.remove();
    move.el.classList.remove('moving');
    move = null;
    if (late) {
      late = false;
      load().catch((e) => toast(e.message, true));
    }
  }

  const land = guarded(async () => {
    if (!move || move.landing) return;
    move.landing = true;
    const { slot, at } = move;
    try {
      await cli('edit', slot.id, '--at', at.toISOString());
      toast(t('ui.pin.did', { id: slot.id, at: short(at) }));
    } finally {
      late = false; // the load below is that reload
      drop();
      if (!dirty) open = slot.id;
      await load();
    }
  });

  // --- List, one slot, the pace.

  function drawList(slots) {
    state.value = filter;
    const at = (s) => (s.status === 'planned' || s.status === 'held' ? s.scheduled_at : s.sent_at || s.scheduled_at) || '';
    const sorted = filter === 'open' ? slots.slice().sort((a, b) => (at(a) || '9').localeCompare(at(b) || '9')) : slots;
    list.replaceChildren(panel(`${t('ui.slots')}: ${slots.length}`,
      slots.length === 0 ? h('p.empty', {}, t(filter === 'open' ? 'ui.empty.open' : 'ui.empty')) : h('ul.rows', {}, sorted.map((s) => h('li', {},
        h('button.btn.ghost.sc-row', { type: 'button', 'aria-current': s.id === open ? 'true' : null, onclick: pick(s.id) }, s.title),
        h('div.inline.sc-meta', {}, status(MARKS[s.status] ?? 'idle', t('ui.state.' + s.status)), at(s) && h('time', {}, short(at(s))),
          s.pinned && h('span.badge', {}, t('ui.pinned')), s.job > 0 && h('span.act', {}, t('ui.job.n', { id: s.job })), h('span.act', {}, '#' + s.id))))), state));
  }

  const row = (k, v) => [h('dt', {}, k), h('dd', {}, v)];
  // facts builds a list of pairs; a missing one is left out.
  const facts = (...pairs) => h('dl.facts', {}, pairs.filter(Boolean).flat());

  function drawPace() {
    const { pace: p, sends: s, hours } = st;
    const of = (n, max) => t('ui.of', { n, max });
    pace.replaceChildren(panel(t('ui.pace'), h('div.body', {}, facts(
      row(t('ui.pace.hour'), of(s.last_hour, p.per_hour)), row(t('ui.pace.day'), of(s.today, p.per_day)),
      row(t('ui.pace.flight'), of(s.in_flight, p.max_in_flight)), row(t('ui.pace.stamp'), of(s.waiting_stamp, p.max_waiting_stamp)),
      row(t('ui.pace.gap'), t('ui.minutes', { n: p.min_gap_minutes })), row(t('ui.pace.hours'), hours.from === hours.to ? t('ui.always') : `${hours.from}–${hours.to}`),
      row(t('ui.agent'), st.agent), row(t('ui.pace.free'), short(st.next_free))),
    h('p.small.mute', {}, t('ui.pace.help')))));
  }

  function drawDetails(s) {
    dirty = false;
    shown = s?.id ?? null;
    if (!s) {
      open = null;
      return details.replaceChildren(panel(t('ui.details'), h('p.empty', {}, t('ui.pick'))));
    }
    const movable = s.status === 'planned' || s.status === 'held';
    details.replaceChildren(
      panel(`#${s.id}`, h('div.body', {}, h('h2.sc-title', {}, s.title), movable && controls(s),
        facts(
          s.scheduled_at && row(t('ui.at'), short(s.scheduled_at) + (s.pinned ? ` (${t('ui.pinned')})` : '')),
          s.reason && row(t('ui.reason'), s.reason), s.waits && row(t('ui.waits'), t('ui.waits.verdict', { job: s.work_job })),
          row(t('ui.proposal'), '#' + s.proposal), row(t('ui.category'), s.category), s.effort && row(t('ui.effort'), s.effort), s.impact > 0 && row(t('ui.impact'), `${s.impact}/5`),
          s.agent_hint && row(t('ui.hint'), s.agent_hint), s.dir && row(t('ui.dir'), s.dir),
          s.job > 0 && row(t('ui.job'), `${s.job}, ${s.sent_agent ?? ''} (${s.job_state ?? '–'})`),
          s.sent_at && row(t('ui.sent'), `${short(s.sent_at)}, ${s.sent_by ?? ''}`), s.finished_at && row(t('ui.finished'), short(s.finished_at)),
          !movable && s.note && row(t('ui.note'), s.note))), status(MARKS[s.status] ?? 'idle', t('ui.state.' + s.status))),
      movable ? panel(t('ui.change'), h('div.body', {}, pinForm(s), noteForm(s))) : '',
      panel(t('ui.history'), h('ul.rows', {}, (s.history ?? []).slice().reverse().map((e) => {
        const label = t('ui.action.' + e.action);
        return h('li', {}, h('time', {}, short(e.at)), h('span.act', {}, e.actor), h('span.grow', {}, label.startsWith('module.') ? e.action : label, e.note && h('span.mute', {}, ` – ${e.note}`)));
      }))));
  }

  function controls(s) {
    const reason = h('input.grow', { type: 'text', maxLength: 250, placeholder: t('ui.reason.optional'), 'aria-label': t('ui.reason.optional') });
    const because = () => (reason.value.trim() ? ['--reason', reason.value.trim()] : []);
    return h('div.sc-controls', {},
      h('div.inline', {},
        s.status === 'planned' && h('button.btn', { type: 'button', onclick: guarded(() => act('hold', s.id, ...because())) }, t('ui.hold')),
        s.status === 'held' && h('button.btn', { type: 'button', onclick: guarded(() => act('resume', s.id)) }, t('ui.resume')),
        st.mode !== 'off' && sure('.primary', t('ui.send'), t('ui.send.sure', { agent: s.agent || st.agent }), async () => {
          const r = await act('send', s.id);
          toast(t('ui.send.did', { id: s.id, job: r.job ?? '–' }));
        }),
        sure('.danger', t('ui.cancel'), t('ui.cancel.sure'), () => act('cancel', s.id, ...because()))),
      reason);
  }

  function pinForm(s) {
    const local = (d) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${hm(d)}`;
    const planned = new Date(s.scheduled_at);
    const at = h('input', { type: 'datetime-local', required: true, value: local(planned > new Date() ? planned : soonest()) });
    return h('form.form', { onsubmit: guarded(async () => {
      const d = new Date(at.value);
      if (!(+d >= Date.now() - MIN)) throw new Error(t('ui.past'));
      await act('edit', s.id, '--at', d.toISOString());
      toast(t('ui.pin.did', { id: s.id, at: short(d) }));
    }) }, h('label', {}, t('ui.pin.at'), at),
    h('div.inline', {}, h('button.btn', { type: 'submit' }, t('ui.pin')),
      s.pinned && h('button.btn', { type: 'button', onclick: guarded(() => act('edit', s.id, '--unpin')) }, t('ui.unpin'))));
  }

  function noteForm(s) {
    const note = h('textarea', { maxLength: 1000, value: s.note ?? '' });
    const agent = h('input', { type: 'text', value: s.agent ?? '', placeholder: st.agent, pattern: '[a-z0-9]+(-[a-z0-9]+)*', autocomplete: 'off', spellcheck: false });
    return h('form.form', { onsubmit: guarded(async () => {
      const args = [];
      if (note.value.trim() !== (s.note ?? '')) args.push('--note', note.value);
      if (agent.value.trim() !== (s.agent ?? '')) args.push('--agent', agent.value.trim() || 'auto');
      if (args.length === 0) return;
      await act('edit', s.id, ...args);
      toast(t('ui.saved'));
    }) }, h('label', {}, t('ui.agent.own'), agent), h('label', {}, t('ui.note.help'), note), h('div', {}, h('button.btn', { type: 'submit' }, t('ui.save'))));
  }

  onEvents(() => load().catch(() => {}));
  // The gate depends on the clock, which no event reports.
  const clock = setInterval(() => { if (!document.hidden) load().catch(() => {}); }, 5 * MIN);
  await load();
  return () => {
    alive = false;
    clearInterval(clock);
  };
}
