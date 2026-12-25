import assert from 'node:assert/strict';
import test from 'node:test';
import { cancelCredentials, promptCredentials } from './auth.js';

function promptFixture(t, platform) {
  const dialog = Object.assign(new EventTarget(), {
    showModal() { this.open = true; },
    close() { this.open = false; },
  });
  const label = { querySelector: () => ({}) };
  const remember = { closest: () => label };
  const button = { focus() {} };
  const message = { dataset: {} };
  const elements = { sshPassword: { focus() {} }, vncPassword: { focus() {} } };
  const rows = Object.keys(elements).map(credential => ({
    dataset: { credential }, querySelector: () => ({ classList: { toggle() {} } }),
  }));
  const form = {
    elements,
    querySelectorAll: selector => selector === '[data-credential]' ? rows
      : [...Object.values(elements), remember, button].filter(field => !field.disabled),
    querySelector: selector => selector.startsWith('button') ? button : Object.values(elements).find(field => !field.disabled),
    reset() { for (const input of Object.values(elements)) input.value = ''; },
  };
  const nodes = { dialog, form, message, remember, title: {}, cancel: {} };
  const originalFormData = globalThis.FormData;
  globalThis.window = { mygo: { platform } };
  globalThis.document = { getElementById: id => nodes[id.slice('credentials-'.length)] };
  globalThis.FormData = class {
    constructor(form) {
      return Object.entries(form.elements).filter(([, field]) => !field.disabled).map(([name, field]) => [name, field.value]);
    }
  };
  t.after(() => {
    cancelCredentials();
    globalThis.FormData = originalFormData;
    delete globalThis.window;
    delete globalThis.document;
  });
  return { dialog, elements, remember, message, submit: () => form.onsubmit(new Event('submit')) };
}

test('one submit saves only opted-in credentials and continues through consecutive prompts', async t => {
  const { dialog, elements, remember, submit } = promptFixture(t, 'win32');
  const profile = {};
  const save = t.mock.fn();
  const ssh = promptCredentials(profile, ['sshPassword'], '', save);
  assert.equal(remember.checked, false);
  elements.sshPassword.value = 'temporary';
  await submit();
  assert.equal(await ssh, true);
  assert.equal(save.mock.callCount(), 0);

  const vnc = promptCredentials(profile, ['vncPassword'], '', save);
  dialog.dispatchEvent(new Event('close')); // Queued by the previous dialog.
  assert.equal(dialog.open, true);
  elements.vncPassword.value = 'replacement';
  remember.checked = true;
  await submit();
  assert.equal(await vnc, true);
  assert.equal(dialog.open, false);
  assert.equal(save.mock.callCount(), 1);
  assert.deepEqual(save.mock.calls[0].arguments[1], { vncPassword: 'replacement' });
  assert.equal(profile.sshPassword, 'temporary');
  assert.equal(profile.vncPassword, 'replacement');
});

test('a failed save keeps the input ready for a one-time connection', async t => {
  const { dialog, elements, remember, message, submit } = promptFixture(t, 'darwin');
  const profile = {};
  const save = t.mock.fn(async () => { throw new Error('unavailable'); });
  const result = promptCredentials(profile, ['sshPassword'], '', save);
  elements.sshPassword.value = 'temporary';
  remember.checked = true;
  await submit();
  assert.equal(dialog.open, true);
  assert.equal(message.dataset.error, 'true');
  assert.equal(remember.checked, false);
  assert.equal(elements.sshPassword.value, 'temporary');
  await submit();
  assert.equal(await result, true);
  assert.equal(save.mock.callCount(), 1);
  assert.equal(profile.sshPassword, 'temporary');
});

test('a pending save cannot be submitted twice or resume a cancelled connection', async t => {
  const { elements, remember, submit } = promptFixture(t, 'win32');
  const profile = {};
  let complete;
  const save = t.mock.fn(() => new Promise(resolve => { complete = resolve; }));
  const result = promptCredentials(profile, ['sshPassword'], '', save);
  elements.sshPassword.value = 'test';
  remember.checked = true;
  const pending = submit();
  await submit();
  assert.equal(save.mock.callCount(), 1);
  cancelCredentials();
  assert.equal(await result, false);
  complete();
  await pending;
  assert.deepEqual(profile, {});
  assert.equal(elements.sshPassword.value, '');
});
