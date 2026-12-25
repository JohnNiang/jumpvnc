import test from 'node:test';
import assert from 'node:assert/strict';
import { autoReconnect, reconnectProfile } from './auto-reconnect.js';

test('only established standalone desktops reuse their exact target without a trust override', () => {
  for (const transport of ['vnc', 'forward', 'subsystem']) {
    const target = { transport, host: 'edited.example', vncPassword: 'temporary' };
    const profile = { ...target, trustHostKey: 'old-key', trustHost: 'edited.example' };
    assert.deepEqual(reconnectProfile(profile, { connected: true }), target);
    assert.equal(reconnectProfile(profile, { connected: false }), undefined);
    assert.equal(reconnectProfile(profile, { connected: true, fromJumpServer: true }), undefined);
    assert.equal(reconnectProfile(profile, { connected: true, fromJumpServerFile: true }), undefined);
    assert.equal(profile.trustHostKey, 'old-key');
  }
});

function setup(t, open) {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const events = { progress: [], open: [], attach: [], timeout: [], failed: [] };
  const retry = autoReconnect({
    progress: info => events.progress.push(info),
    open: profile => { events.open.push(profile); return open(profile); },
    attach: (...args) => events.attach.push(args),
    timeout: profile => events.timeout.push(profile),
    failed: (...args) => events.failed.push(args),
  });
  const tick = async milliseconds => {
    // Each countdown callback schedules its next tick relative to "now".
    for (let remaining = milliseconds; remaining > 0; remaining -= 1000) {
      t.mock.timers.tick(Math.min(1000, remaining));
      await Promise.resolve();
    }
  };
  const profile = { host: 'target' };
  retry.schedule(profile);
  return { events, retry, profile, tick };
}

test('a network outage retries every five seconds, ending after 20 failed dials', async t => {
  const { events, retry, tick } = setup(t, async () => ({ retryable: true }));
  for (let attempt = 1; attempt <= 20; attempt++) {
    assert.deepEqual(events.progress.at(-1), { attempt, seconds: 5, total: 20 });
    await tick(4999);
    assert.equal(events.open.length, attempt - 1);
    await tick(1);
    assert.equal(events.open.length, attempt);
  }
  await tick(60_000);
  assert.deepEqual(events.failed, [['exhausted', { total: 20 }]]);
  assert.equal(events.open.length, 20);
  assert.equal(retry.active, false);
});

test('cancelling during countdown or a pending dial prevents a late attachment', async t => {
  const dial = Promise.withResolvers();
  const { events, retry, profile, tick } = setup(t, () => dial.promise);
  retry.stop();
  await tick(5000);
  assert.equal(events.open.length, 0);
  retry.schedule(profile);
  await tick(5000);
  await tick(30_000);
  assert.equal(events.open.length, 1);
  assert.equal(retry.stop(), dial.promise);
  dial.resolve({ id: 'cancelled' });
  await tick(30_000);
  assert.deepEqual(events.attach, []);
  assert.deepEqual(events.failed, []);
});

test('bridge creation does not reset the budget and RFB success cancels the handshake timeout', async t => {
  const { events, retry, profile, tick } = setup(t, async () => ({ id: 'new' }));
  await tick(5000);
  assert.deepEqual(events.attach, [[profile, { id: 'new' }]]);
  await tick(12_000);
  assert.deepEqual(events.timeout, [profile]);
  retry.schedule(profile);
  assert.equal(events.progress.at(-1).attempt, 2);
  await tick(5000);
  retry.stop();
  await tick(30_000);
  assert.equal(events.timeout.length, 1);
  retry.schedule(profile);
  assert.equal(events.progress.at(-1).attempt, 1);
});

for (const [reason, result] of [['auth', { auth: {} }], ['hostKey', { hostKey: {} }], ['error', new Error('denied')]]) {
  test(`a terminal ${reason} result stops without retry or attachment`, async t => {
    const { events, retry, tick } = setup(t, async () => {
      if (result instanceof Error) throw result;
      return result;
    });
    await tick(5000);
    await tick(60_000);
    assert.equal(retry.active, false);
    assert.equal(events.open.length, 1);
    assert.equal(events.failed[0][0], reason);
    assert.deepEqual(events.attach, []);
  });
}
