// The pane of a step's agent: what a message would do in each state of the step, which jobs a step had, and what the
// human sees of a message. The rules are pure, so no document is needed.
import assert from 'node:assert/strict';

const { plan, turns, letters } = await import(process.argv[2]);
const run = { id: 1, status: 'running', project: true };
const over = { ...run, status: 'stopped' };
const takes = (when) => ({ state: when === 'now' ? 'running' : 'queued', takes: { ok: true, when, max_bytes: 9 } });
const no = (why, state = 'running') => ({ state, takes: { ok: false, why } });

// ---- one state after the other
assert.deepEqual(plan(run, { status: 'running' }, takes('now')), { acts: ['now'], most: 9 }, 'it works: the message goes into the work');
assert.deepEqual(plan(run, { status: 'running' }, takes('start')), { acts: ['start'], most: 9 }, 'its job waits: with the prompt');
assert.deepEqual(plan(run, { status: 'ready', state: 'limit' }, { state: 'failed' }), { acts: ['wait'] }, 'stopped by a limit: with the next order');
for (const status of ['pending', 'ready', 'start']) assert.deepEqual(plan(run, { status }, null), { acts: ['wait'] }, status);
assert.deepEqual(plan(run, { status: 'review' }, { state: 'done' }), { acts: ['reject'] }, 'a review: remarks');
assert.deepEqual(plan(run, { status: 'failed' }, { state: 'failed' }), { acts: ['retry'] });
assert.deepEqual(plan({ ...run, status: 'failed' }, { status: 'failed' }, null), { acts: ['retry'] });
assert.deepEqual(plan(run, { status: 'done', reopens: true }, { state: 'done' }), { acts: ['note', 'reopen'] }, 'done: a note first, reopening only besides');
assert.deepEqual(plan({ ...run, status: 'done' }, { status: 'done', reopens: true }, null), { acts: ['reopen'] });
assert.deepEqual(plan({ ...run, project: false }, { status: 'done' }, null), { why: 'over' });

// ---- and where nothing is sent, the reason
for (const why of ['actor', 'off', 'full', 'stopping', 'starting', 'settings', 'agent']) assert.deepEqual(plan(run, { status: 'running' }, no(why)), { why });
assert.deepEqual(plan(run, { status: 'running' }, { state: 'running' }), { why: 'starting' }, 'no word of the worker opens no box');
assert.deepEqual(plan(run, { status: 'sending' }, null), { why: 'starting' });
for (const status of ['review', 'pending', 'done', 'skipped', 'cancelled']) assert.deepEqual(plan(over, { status }, null), { why: 'over' }, `a run that ended, ${status}`);
assert.deepEqual(plan(null, { status: '' }, { state: 'done' }), { why: 'over' }, 'a job without a workflow');
assert.deepEqual(plan(null, { status: '' }, takes('now')), { acts: ['now'], most: 9 });

// ---- the jobs of a step
const step = (path, more = {}) => ({ path, title: path, kind: 'agent', status: 'running', state: 'working', tries: [], said: [], ...more });
const jobs = (...a) => turns(...a).map((x) => `${x.step.path}:${x.job}:${x.n}:${x.state}`);
const a = step('a', { job: 9, tries: [{ job: 4, state: 'limit', at: 'x' }, { job: 7, state: 'failed', at: 'x' }] });
assert.deepEqual(jobs(a, [a]), ['a:4:1:limit', 'a:7:2:failed', 'a:9:3:working'], 'every try, the last one last');
const old = step('a', { job: 9 });
const seen = [{ job: 3, title: 'Run: a', state: 'failed' }, { job: 5, title: 'Run: b', state: 'done' }, { job: 9, title: 'Run: a', state: 'working' }];
assert.deepEqual(jobs(old, [old], seen, 'Run'), ['a:3:1:failed', 'a:9:2:working'], 'a run from before the notes: by the title of its jobs');
const inner = [step('l', { kind: 'loop' }), step('l/1/fix', { job: 2, state: 'done', status: 'done' }), step('l/1/test', { kind: 'check' }), step('l/2/fix', { job: 6 }), step('lx', { job: 8 })];
assert.deepEqual(jobs(inner[0], inner), ['l/1/fix:2:1:done', 'l/2/fix:6:1:working'], 'a loop: the agents in it, nobody else');
assert.deepEqual(jobs(step('b', { status: 'pending', state: 'queued' }), []), ['b:null:1:queued'], 'a step to come');
assert.deepEqual(jobs(step('g', { kind: 'gate' }), []), [], 'a step of the human has no agent');

// ---- what the human sees of a message
const mail = (s, ...ms) => letters(s, { messages: ms.map(([text, state]) => ({ text, state })) }).map((m) => `${m.text}:${m.state}`);
assert.deepEqual(mail(step('a', { said: [{ text: 'one', token: 'x' }, { text: 'two' }] }), ['three', 'sent'], ['four', 'read'], ['five', 'unread']),
  ['one:read', 'two:wait', 'three:sent', 'four:read', 'five:unread']);
assert.deepEqual(mail(step('a', { status: 'review' }), ['late', 'unread']), ['late:remark'], 'not received, kept for the review');
