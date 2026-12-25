import test from 'node:test';
import assert from 'node:assert/strict';
import { setImmediate as flush } from 'node:timers/promises';
import { unlockControls } from './windows-unlock.js';

function fixture(t, override) {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const nodes = {}, calls = [], paused = [];
  const $ = id => nodes[id] ??= Object.assign(new EventTarget(), { focus() {}, value: '' });
  const fire = (id, type = 'click') => $(id).dispatchEvent(new Event(type));
  const dialog = $('unlock-dialog');
  const prompt = $('unlock-prompt');
  for (const id of ['unlock-dialog', 'unlock-prompt', 'unlock-timeout']) {
    $(id).showModal = () => { $(id).open = true; };
    $(id).close = () => { $(id).open = false; queueMicrotask(() => fire(id, 'close')); };
  }
  const state = { supported: true, locked: true, saved: true, account: 'local', auto: false, lock: false };
  const call = async (method, id, ...args) => {
    calls.push([method, id, ...args]);
    const special = override?.(method, id, ...args);
    if (special) return special;
    if (method === 'SaveUnlock') {
      const [password, auto, lock, forget] = args;
      Object.assign(state, { saved: !forget && (state.saved || !!password), auto, lock });
    }
    if (method === 'UnlockWindows') state.locked = false;
    if (method === 'UnlockAndSave') Object.assign(state, { locked: false, saved: true });
    return { ...state };
  };
  const ui = unlockControls($, call, () => {}, value => paused.push(value));
  ui.setForeground(true);
  const connect = options => ui.connect('desk', { transport: 'subsystem', ...options });
  const tick = () => { t.mock.timers.tick(2000); return flush(); };
  return { $, calls, fire, paused, dialog, prompt, state, ui, connect, tick };
}

test('only a foreground standalone SVNC session probes Windows support', async t => {
  const { $, calls, ui, connect, tick, state } = fixture(t);
  for (const options of [{ fromJumpServer: true }, { fromJumpServerFile: true }, { transport: 'vnc' }, { transport: 'forward' }]) {
    await connect(options);
    await ui.beforeDisconnect();
  }
  ui.setForeground(false);
  await connect();
  await tick();
  assert.deepEqual(calls, []);
  state.supported = false;
  await ui.setForeground(true);
  await tick();
  assert.deepEqual(calls, [['UnlockStatus', 'desk']]);
  assert.equal($('unlock-toggle').hidden, true);
  assert.equal($('unlock-shortcut').hidden, true);
});

test('a temporary status rejection restores both controls without a late automatic unlock', async t => {
  let busy = true;
  const { $, calls, connect, state, tick } = fixture(t, () => busy && { supported: false, retryable: true });
  state.auto = true;
  await connect();
  assert.ok($('unlock-toggle').hidden && $('unlock-shortcut').hidden);
  busy = false;
  await tick();
  assert.equal($('unlock-toggle').hidden, false);
  assert.equal($('unlock-shortcut').hidden, false);
  await tick();
  assert.deepEqual(calls.map(([name]) => name), ['UnlockStatus', 'UnlockStatus', 'UnlockStatus']);
});

test('status retries back off, pause in the background and stop on disconnect', async t => {
  const { calls, connect, tick, ui } = fixture(t, () => ({ supported: false, retryable: true }));
  await connect();
  await tick();
  await tick();
  assert.equal(calls.length, 2);
  await tick();
  assert.equal(calls.length, 3);
  ui.setForeground(false);
  t.mock.timers.tick(60000);
  await flush();
  assert.equal(calls.length, 3);
  await ui.setForeground(true);
  assert.equal(calls.length, 4);
  ui.reset();
  t.mock.timers.tick(60000);
  await flush();
  assert.equal(calls.length, 4);
});

test('a failed status RPC hides stale lock controls until the next successful check', async t => {
  let offline = false;
  const { $, calls, connect, tick } = fixture(t, () => offline && Promise.reject(new Error('offline')));
  await connect();
  offline = true;
  await tick();
  assert.ok($('unlock-toggle').hidden && $('unlock-shortcut').hidden);
  offline = false;
  await tick();
  assert.equal($('unlock-shortcut').hidden, false);
  assert.equal(calls.length, 3);
});

test('only an initially locked manual connection tries automatic unlock, once even on failure', async t => {
  const { $, calls, ui, connect, tick, state } = fixture(t, method =>
    method === 'UnlockWindows' && { ...state, problem: 'manual' });
  state.auto = true;
  await connect();
  assert.equal($('unlock-message').hidden, false);
  await tick();
  state.locked = false;
  await tick();
  assert.equal($('unlock-shortcut').hidden, true);
  assert.equal($('unlock-toggle').hidden, false);
  await connect();
  state.locked = true;
  await tick();
  assert.equal($('unlock-shortcut').hidden, false);
  await connect({ reconnecting: true });
  ui.setForeground(false);
  await ui.setForeground(true);
  assert.deepEqual(calls.filter(([name]) => name === 'UnlockWindows'), [['UnlockWindows', 'desk', true]]);
});

test('a stale probe cannot initiate an unlock after disconnect or after switching tabs', async t => {
  const result = Promise.withResolvers();
  const { $, calls, ui, connect, state } = fixture(t, () => result.promise);
  const old = connect();
  ui.reset();
  const background = connect();
  ui.setForeground(false);
  result.resolve({ ...state, auto: true });
  await Promise.all([old, background]);
  assert.equal(calls.length, 2);
  assert.equal($('unlock-shortcut').hidden, true);
});

test('first quick unlock asks only for a password and clears it before the request completes', async t => {
  const { $, calls, state, connect, fire, prompt, dialog, paused } = fixture(t);
  Object.assign(state, { saved: false, lock: true });
  await connect();
  assert.equal($('unlock-label').textContent, '解锁电脑');
  fire('unlock-quick');
  assert.ok(prompt.open);
  assert.ok(!dialog.open);
  assert.equal($('unlock-name').textContent, 'local');
  assert.match($('unlock-note').textContent, /解锁成功后/);
  assert.equal($('unlock-save').textContent, '解锁并保存');
  assert.equal($('unlock-password').type, 'password');
  $('unlock-password').value = ' sample ';
  fire('unlock-reveal');
  assert.equal($('unlock-password').type, 'text');
  assert.equal($('unlock-reveal').ariaLabel, '隐藏密码');
  fire('unlock-form', 'submit');
  assert.equal($('unlock-password').value, '');
  assert.equal($('unlock-password').type, 'password');
  assert.equal($('unlock-reveal').ariaLabel, '显示密码');
  await flush();
  assert.deepEqual(calls.slice(1, 2), [['UnlockAndSave', 'desk', ' sample ']]);
  assert.ok(state.saved && state.lock && !state.auto);
  assert.equal($('unlock-shortcut').hidden, true);
  assert.equal(prompt.open, false);
  assert.deepEqual(paused, [true, false]);
});

test('the shortcut and the Tools menu show the same settings for the active desktop', async t => {
  const { $, calls, connect, fire, dialog, state, ui } = fixture(t);
  await connect();
  fire('unlock-gear');
  assert.ok(dialog.open);
  assert.equal($('unlock-owner').textContent, state.account);
  assert.equal($('unlock-gear').ariaExpanded, 'true');
  fire('unlock-close');
  await flush();
  assert.equal($('unlock-owner').textContent, '');
  assert.equal($('unlock-gear').ariaExpanded, 'false');
  fire('unlock-toggle');
  assert.ok(dialog.open);
  ui.setForeground(false);
  await flush();
  fire('unlock-gear');
  assert.ok(!dialog.open);
  assert.equal($('unlock-owner').textContent, '');
  assert.ok(calls.every(([name]) => name === 'UnlockStatus'));
});

test('switching from the first password to settings discards the draft without saving', async t => {
  const { $, calls, connect, fire, dialog, state, prompt, paused } = fixture(t);
  state.saved = false;
  await connect();
  fire('unlock-quick');
  assert.equal($('unlock-prompt-settings').hidden, false);
  $('unlock-password').value = 'draft';
  fire('unlock-reveal');
  fire('unlock-prompt-settings');
  assert.equal($('unlock-password').value, '');
  assert.equal($('unlock-password').type, 'password');
  await flush();
  assert.ok(!prompt.open && dialog.open);
  assert.deepEqual(paused, [true, false]);
  $('unlock-auto').checked = true;
  fire('unlock-auto', 'change');
  assert.ok(prompt.open && $('unlock-prompt-settings').hidden);
  assert.equal($('unlock-password').value, '');
  fire('unlock-cancel');
  await flush();
  assert.ok(dialog.open && !$('unlock-auto').checked);
  assert.deepEqual(paused, [true, false, true, false]);
  assert.deepEqual(calls, [['UnlockStatus', 'desk']]);
});

test('without a password the lock option works on its own, and cancelling auto restores its switch', async t => {
  const { $, state, connect, fire, calls, dialog, prompt, paused } = fixture(t);
  state.saved = false;
  await connect();
  fire('unlock-toggle');
  assert.ok(dialog.open);
  assert.equal($('unlock-toggle').ariaExpanded, 'true');
  assert.ok(!prompt.open);
  assert.equal($('unlock-forget').hidden, true);
  assert.equal($('unlock-auto').checked, false);
  assert.equal($('unlock-lock').checked, false);
  $('unlock-lock').checked = true;
  fire('unlock-lock', 'change');
  await flush();
  assert.deepEqual(calls.at(-1), ['SaveUnlock', 'desk', '', false, true, false]);
  assert.ok(!prompt.open);
  assert.deepEqual(paused, []);
  $('unlock-auto').checked = true;
  fire('unlock-auto', 'change');
  assert.ok(prompt.open);
  assert.equal($('unlock-save').textContent, '保存并开启');
  assert.equal($('unlock-name').textContent, 'local');
  assert.match($('unlock-note').textContent, /下次连接/);
  $('unlock-password').value = 'draft';
  fire('unlock-reveal');
  fire('unlock-cancel');
  await flush();
  assert.ok(dialog.open);
  assert.ok(!prompt.open);
  assert.equal($('unlock-password').value, '');
  assert.equal($('unlock-password').type, 'password');
  assert.equal($('unlock-auto').checked, false);
  assert.equal($('unlock-lock').checked, true);
  assert.equal(calls.length, 2);
  assert.deepEqual(paused, [true, false]);
});

test('saving a first password from auto only affects a new connection', async t => {
  const { $, calls, connect, fire, state, dialog, prompt, tick } = fixture(t);
  state.saved = false;
  await connect();
  fire('unlock-toggle');
  $('unlock-auto').checked = true;
  fire('unlock-auto', 'change');
  $('unlock-password').value = 'sample';
  fire('unlock-form', 'submit');
  await flush();
  assert.deepEqual(calls.slice(1), [['SaveUnlock', 'desk', 'sample', true, false, false]]);
  assert.ok(dialog.open);
  assert.ok(!prompt.open);
  assert.equal($('unlock-auto').checked, true);
  assert.equal($('unlock-forget').hidden, false);
  fire('unlock-close');
  await tick();
  assert.equal(calls.some(([name]) => name === 'UnlockWindows'), false);
  await connect();
  assert.deepEqual(calls.at(-1), ['UnlockWindows', 'desk', true]);
});

test('changing options or forgetting a password never triggers an unlock', async t => {
  const { $, calls, connect, fire, state, ui, prompt } = fixture(t);
  await connect();
  fire('unlock-toggle');
  $('unlock-auto').checked = true;
  fire('unlock-auto', 'change');
  await flush();
  assert.deepEqual(calls.at(-1), ['SaveUnlock', 'desk', '', true, false, false]);
  assert.ok(!prompt.open);
  fire('unlock-forget');
  await flush();
  assert.deepEqual(calls.at(-1), ['SaveUnlock', 'desk', '', false, false, true]);
  assert.equal(state.saved, false);
  assert.equal($('unlock-auto').checked, false);
  assert.equal($('unlock-forget').hidden, true);
  assert.equal(calls.some(([name]) => name === 'UnlockWindows'), false);
  ui.reset();
  assert.equal(calls.some(([name]) => name === 'LockBeforeDisconnect'), false);
});

test('an unknown account never prompts for a password', async t => {
  const { $, calls, state, connect, fire, prompt, paused } = fixture(t);
  Object.assign(state, { saved: false, account: '' });
  await connect();
  fire('unlock-quick');
  assert.equal($('unlock-message').hidden, false);
  fire('unlock-toggle');
  $('unlock-auto').checked = true;
  fire('unlock-auto', 'change');
  assert.equal($('unlock-auto').checked, false);
  assert.equal($('unlock-error').hidden, false);
  assert.ok(!prompt.open);
  assert.deepEqual(paused, []);
  assert.equal(calls.length, 1);
});

test('a late first unlock response cannot open the timeout dialog on another tab', async t => {
  const result = Promise.withResolvers();
  const { $, calls, connect, state, fire, ui } = fixture(t, method => method === 'UnlockAndSave' && result.promise);
  state.saved = false;
  await connect();
  fire('unlock-quick');
  $('unlock-password').value = 'sample';
  fire('unlock-form', 'submit');
  assert.ok($('unlock-cancel').disabled && $('unlock-save').disabled);
  assert.ok($('unlock-prompt-settings').disabled && $('unlock-gear').disabled);
  fire('unlock-prompt-settings');
  assert.ok($('unlock-prompt').open && !$('unlock-dialog').open);
  assert.equal($('unlock-password').value, '');
  fire('unlock-form', 'submit');
  ui.setForeground(false);
  await ui.setForeground(true);
  result.resolve({ ...state, problem: 'timeout' });
  await flush();
  assert.ok(!$('unlock-timeout').open && !$('unlock-prompt').open);
  assert.deepEqual(calls.map(([name]) => name), ['UnlockStatus', 'UnlockAndSave']);
});

test('a failed first unlock never echoes the secret or tries to store it again', async t => {
  const { $, calls, state, connect, prompt, fire } = fixture(t, method => method === 'UnlockAndSave' && Promise.reject(new Error('sample')));
  state.saved = false;
  await connect();
  fire('unlock-quick');
  $('unlock-password').value = 'sample';
  fire('unlock-form', 'submit');
  await flush();
  assert.equal($('unlock-password').value, '');
  assert.equal(prompt.open, true);
  assert.equal($('unlock-prompt-error').hidden, false);
  assert.doesNotMatch($('unlock-prompt-error').textContent, /sample/);
  assert.deepEqual(calls.map(([name]) => name), ['UnlockStatus', 'UnlockAndSave']);
  assert.ok(!$('unlock-timeout').open);
});

test('a timeout waits for a deliberate retry and checks the same locked account first', async t => {
  let attempts = 0;
  const { $, calls, connect, state, fire, tick } = fixture(t, method =>
    method === 'UnlockWindows' && ++attempts === 1 && { ...state, problem: 'timeout' });
  state.auto = true;
  await connect();
  assert.ok($('unlock-timeout').open);
  await tick();
  assert.deepEqual(calls, [['UnlockStatus', 'desk'], ['UnlockWindows', 'desk', true]]);
  fire('unlock-retry');
  fire('unlock-retry');
  await flush();
  assert.ok(!$('unlock-timeout').open && $('unlock-shortcut').hidden);
  assert.deepEqual(calls.slice(2), [['UnlockStatus', 'desk'], ['UnlockWindows', 'desk', false]]);
});

test('cancellation, switching away, an unlocked desktop or a changed account prevents a retry', async t => {
  const { $, calls, connect, state, fire, tick, ui } = fixture(t, method =>
    method === 'UnlockWindows' && { ...state, problem: 'timeout' });
  await connect();
  for (const action of ['cancel', 'background', 'changed', 'unlocked']) {
    fire('unlock-quick');
    await flush();
    assert.ok($('unlock-timeout').open);
    if (action === 'cancel') fire('unlock-timeout-cancel');
    if (action === 'background') {
      ui.setForeground(false);
      await ui.setForeground(true);
    }
    if (action === 'changed') state.account = 'other';
    if (action === 'unlocked') state.locked = false;
    fire('unlock-retry');
    await tick();
    assert.ok(!$('unlock-timeout').open);
  }
  assert.equal(calls.filter(([name]) => name === 'UnlockWindows').length, 4);
  assert.ok($('unlock-shortcut').hidden);
});

test('a first password is discarded on timeout and retry requires explicit re-entry', async t => {
  const { $, calls, connect, state, fire, prompt, paused } = fixture(t, method =>
    method === 'UnlockAndSave' && { ...state, problem: 'timeout' });
  state.saved = false;
  await connect();
  fire('unlock-quick');
  $('unlock-password').value = 'sample';
  fire('unlock-form', 'submit');
  await flush();
  assert.ok($('unlock-timeout').open && !prompt.open);
  assert.deepEqual(paused, [true, false]);
  fire('unlock-retry');
  await flush();
  assert.ok(prompt.open && !$('unlock-timeout').open);
  assert.equal($('unlock-password').value, '');
  assert.deepEqual(calls.map(([method]) => method), ['UnlockStatus', 'UnlockAndSave', 'UnlockStatus']);
  assert.deepEqual(paused, [true, false, true]);
});

test('a manual-only response is shown inline without offering to retry', async t => {
  const { $, connect, state, fire, prompt } = fixture(t, method =>
    method === 'UnlockAndSave' && { ...state, problem: 'manual' });
  state.saved = false;
  await connect();
  fire('unlock-quick');
  $('unlock-password').value = 'sample';
  fire('unlock-form', 'submit');
  await flush();
  assert.ok(prompt.open && !$('unlock-timeout').open);
  assert.equal($('unlock-password').value, '');
  assert.match($('unlock-prompt-error').textContent, /手动解锁/);
  assert.ok(!state.saved);
});

test('a background tab closes both dialogs and clears the password', async t => {
  const { $, calls, state, connect, dialog, prompt, fire, ui, paused } = fixture(t);
  state.saved = false;
  await connect();
  fire('unlock-toggle');
  $('unlock-auto').checked = true;
  fire('unlock-auto', 'change');
  $('unlock-password').value = 'draft';
  ui.setForeground(false);
  assert.equal($('unlock-password').value, '');
  await flush();
  assert.ok(!prompt.open && !dialog.open);
  assert.deepEqual(paused, [true, false]);
  assert.equal(calls.length, 1);
});

test('losing support during a save closes the prompt and stops probing', async t => {
  const { $, calls, state, connect, prompt, fire, tick } = fixture(t, method =>
    method === 'UnlockAndSave' && { supported: false });
  state.saved = false;
  await connect();
  fire('unlock-quick');
  $('unlock-password').value = 'sample';
  fire('unlock-form', 'submit');
  await flush();
  await tick();
  assert.equal($('unlock-shortcut').hidden, true);
  assert.equal($('unlock-toggle').hidden, true);
  assert.ok(!prompt.open);
  assert.equal(calls.length, 2);
});

test('a late status timeout still reports an unconfirmed lock on manual disconnect', async t => {
  const { $, calls, connect, ui, state, tick } = fixture(t, method =>
    method === 'LockBeforeDisconnect' && Promise.resolve(false));
  state.lock = state.auto = true;
  await connect();
  state.supported = false;
  await tick();
  assert.equal($('unlock-toggle').hidden, true);
  assert.equal(await ui.beforeDisconnect(), false);
  assert.deepEqual(calls.at(-1), ['LockBeforeDisconnect', 'desk']);
});

test('a manual unlock never repeats on double click, and only deliberate close requests a lock', async t => {
  const { calls, connect, ui, fire } = fixture(t);
  await connect();
  fire('unlock-quick');
  fire('unlock-quick');
  await flush();
  await ui.beforeDisconnect();
  assert.deepEqual(calls, [['UnlockStatus', 'desk'], ['UnlockWindows', 'desk', false], ['LockBeforeDisconnect', 'desk']]);
});
