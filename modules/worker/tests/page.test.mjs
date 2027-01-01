// The worker's page in a made-up document: where trying again would go on with a conversation that the
// reader may not continue, there is no button, and the page says what to do instead.
import assert from 'node:assert/strict';
import { context, settle, toasts, h } from './dom.mjs';

const { default: mount, blocked, refusal } = await import(process.argv[2]);
const states = { pending_approval: 0, queued: 0, running: 0, done: 1, failed: 0, cancelled: 0 };
let retried = '';
async function page(job) { // the page with this one job open; its actions, as text and as elements
  const doc = { id: 9, state: 'done', agent: 'a', tier: 'exec', title: 'T', requested_by: 'web', prompt_bytes: 1, prompt: 'p', created_at: 'x', started_at: 'x', ...job };
  const root = h('div');
  location.hash = '#/m/worker/9';
  const run = async ({ args }) => {
    if (args[1] === 'retry' && retried) return { status: 'error', exit_code: 4, stdout: '', stderr: retried };
    const out = { status: { workers: ['w'], jobs: states, talks: { ...states, done: 0 }, running: [], waiting: [] }, list: [doc], show: doc,
      registry: { agents: [], workdir: { roots: [], dirs: [] } }, retry: { id: 10, state: 'pending_approval' } }[args[1]];
    return { status: 'ok', exit_code: 0, stdout: JSON.stringify(out), stderr: '' };
  };
  await mount(root, context({ run }));
  await settle();
  return root.querySelector('.wk-actions');
}
const no = (why) => ({ ok: false, why });
const turn = { continues: 8 };

let box = await page({ ...turn, reply: { ok: true, gated: true } });
assert.ok(box.querySelector('button'), 'a turn the reader may go on with can be tried again');
box = await page({ ...turn, requested_by: 'module:workflows', reply: no('requester') });
assert.equal(box.querySelector('button'), null, 'a stage that went on has no button');
assert.match(box.textContent, /ui\.reply\.workflows/);
assert.equal(box.querySelector('a').href, '#/m/workflows');
for (const [by, why, text] of [['module:assistant', 'requester', /ui\.reply\.module\{"who":"assistant"\}/], ['cli', 'requester', /ui\.reply\.place\{"who":"cli"\}/],
  ['api', 'requester', /ui\.reply\.other\{"who":"api"\}/], ['web', 'later', /ui\.reply\.later/], ['web', 'active', /ui\.reply\.active/], ['web', 'settings', /ui\.reply\.settings/]]) {
  box = await page({ ...turn, requested_by: by, reply: no(why) });
  assert.equal(box.querySelector('button'), null, `${by} ${why}: no button`);
  assert.match(box.textContent, text);
}
// a first turn starts a conversation of its own when it is tried again, so it stays open to everybody
box = await page({ requested_by: 'module:workflows', reply: no('requester') });
assert.ok(box.querySelector('button'));
assert.match(box.textContent, /ui\.retry\.foreign/);
// a turn that never ran goes on from the one before it, whose requester only the worker's words name
retried = 'worker: --continue: job 8 was queued by cli, and only its requester may continue it (you are web)';
box = await page({ ...turn, state: 'cancelled', started_at: undefined, reply: no('unstarted') });
for (let i = 0; i < 2; i++) await box.querySelector('button').fire('click');
assert.match(toasts.at(-1), /^ui\.reply\.place\{"who":"cli"\}$/);

assert.equal(blocked({ continues: 0, resumes: '', reply: no('requester') }), null);
assert.deepEqual(blocked({ resumes: 'x', started_at: 'x', requested_by: 'web', reply: no('later') }), { why: 'later', by: 'web' });
const cont = (s) => refusal('--continue: ' + s, 'web')?.why;
assert.equal(cont('job 2 went on with this conversation after job 1: continue job 2'), 'later');
assert.equal(cont('job 1 is not finished (running)'), 'active');
assert.equal(cont('job 2 continues job 1 already (queued)'), 'active');
assert.equal(cont('job 1 cannot be continued: claude.sh: the saved conversation 0-1 is gone (or was never saved)'), 'gone');
assert.equal(cont('the directory of job 1 changed: /a now resolves to /b'), 'gone');
assert.equal(refusal('--dir: actor web may not choose a directory (workdir.actors)', 'web').why, 'settings');
// reasons that a new job would not cure are shown as they are
assert.equal(cont('job 1 cannot be continued: claude.sh: the saved conversation 0-1 is gone (or was never saved) (this job runs without CLAUDE_CONFIG_DIR)'), undefined);
assert.equal(cont('job 1 cannot be continued: signal: killed'), undefined);
