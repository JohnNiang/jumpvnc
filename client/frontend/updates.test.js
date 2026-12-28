import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { releaseSummary, watchUpdates } from './updates.js';

const day = 86_400_000;
const available = { status: 'available', release: { version: 'v0.1.12' } };
const installer = 'https://github.com/jumpserver/jumpvnc/releases/download/v0.1.12/jumpvnc-viewer-macos-arm64.dmg';
const ready = { ...available, release: { ...available.release, downloadURL: installer } };

test('update headings and settings controls have unambiguous DOM IDs', () => {
  const html = readFileSync(new URL('./index.html', import.meta.url), 'utf8');
  const ids = [...html.matchAll(/\bid="([^"]+)"/g)].map(match => match[1]);
  assert.deepEqual(ids, [...new Set(ids)]);
});

function setup(t, { automatic = true, previous, saved, cached, response = () => available } = {}) {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 3 * day });
  const data = new Map([
    ['sshvnc.manager.lastUpdateCheck', previous],
    ['sshvnc.manager.autoUpdate', saved],
  ]);
  const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: { getItem: key => data.get(key), setItem: (key, value) => data.set(key, value) },
  });
  t.after(() => {
    if (original) Object.defineProperty(globalThis, 'localStorage', original);
    else delete globalThis.localStorage;
  });
  const calls = [];
  const downloads = [];
  let state;
  const checker = watchUpdates({ automatic, available: cached }, () => {
    calls.push(Date.now());
    return response(calls.length);
  }, next => { state = next; }, url => downloads.push(url));
  return {
    ...checker, calls, downloads, data,
    get state() { return state; },
    async tick(ms) { t.mock.timers.tick(ms); await Promise.resolve(); },
  };
}

test('the same action checks once and downloads only on the next click', async t => {
  const c = setup(t, { response: () => ready });
  assert.equal(c.state.canDownload, false);
  const pending = c.manual();
  assert.equal(c.state.busy, true);
  assert.equal(c.state.canDownload, false);
  c.manual();
  await pending;
  assert.equal(c.state.canDownload, true);
  assert.deepEqual(c.downloads, []);
  await c.manual();
  assert.deepEqual(c.downloads, [installer]);
  assert.equal(c.calls.length, 1);
});

test('a cached update stays downloadable while a daily check can replace it', async t => {
  const c = setup(t, { cached: ready.release, response: () => ({ status: 'latest' }) });
  assert.equal(c.state.canDownload, true);
  await c.manual();
  assert.equal(c.calls.length, 0);
  assert.deepEqual(c.downloads, [installer]);
  await c.tick(10_000);
  assert.equal(c.state.canDownload, false);
  assert.equal(c.state.status, 'latest');
});

test('manual mode, missing installers and older stable releases keep a check action', async t => {
  const c = setup(t, { saved: 'false', cached: ready.release, response: n => [
    available, { ...ready, status: 'preview' }, ready,
  ][n - 1] });
  for (let i = 0; i < 3; i++) {
    assert.equal(c.state.canDownload, false);
    await c.manual();
  }
  assert.deepEqual(c.downloads, []);
  assert.equal(c.state.canDownload, true);
});

test('automatic checks start after ten seconds and repeat at most daily', async t => {
  const c = setup(t);
  assert.equal(c.state.enabled, true);
  await c.tick(9999);
  assert.equal(c.calls.length, 0);
  await c.tick(1);
  assert.equal(c.calls.length, 1);
  assert.deepEqual(c.state.release, available.release);
  assert.deepEqual(JSON.parse(c.data.get('sshvnc.manager.updateRelease')), available.release);
  await c.tick(day - 1);
  assert.equal(c.calls.length, 1);
  await c.tick(1);
  assert.equal(c.calls.length, 2);
});

test('a restart uses the previous timestamp and manual checks reset the daily timer', async t => {
  const c = setup(t, { previous: String(3 * day - 1000) });
  await c.tick(day - 1001);
  assert.equal(c.calls.length, 0);
  await c.manual();
  assert.equal(c.data.get('sshvnc.manager.lastUpdateCheck'), String(Date.now()));
  await c.tick(day - 1);
  assert.equal(c.calls.length, 1);
  await c.tick(1);
  assert.equal(c.calls.length, 2);
});

test('turning off automatic checks cancels the timer and leaves manual checks available', async t => {
  const c = setup(t);
  c.setEnabled(false);
  assert.equal(c.data.get('sshvnc.manager.autoUpdate'), 'false');
  await c.tick(day);
  assert.equal(c.calls.length, 0);
  await c.manual();
  assert.equal(c.calls.length, 1);
  assert.deepEqual(c.state.release, available.release);
  await c.tick(day);
  assert.equal(c.calls.length, 1);
  c.setEnabled(true);
  await c.tick(10_000);
  assert.equal(c.calls.length, 2);
});

for (const options of [{ automatic: false }, { saved: 'false' }]) {
  test('no background request for ' + JSON.stringify(options), async t => {
    const c = setup(t, options);
    await c.tick(day);
    assert.equal(c.calls.length, 0);
    await c.manual();
    assert.equal(c.calls.length, 1);
  });
}

test('ignore duplicate clicks and late background results after opt-out', async t => {
  const request = Promise.withResolvers();
  const c = setup(t, { response: () => request.promise });
  await c.tick(10_000);
  assert.equal(c.state.busy, true);
  await c.manual();
  assert.equal(c.calls.length, 1);
  c.setEnabled(false);
  request.resolve(available);
  await c.tick(1);
  assert.equal(c.state.busy, false);
  assert.equal(c.state.release, undefined);
});

test('background errors are silent, manual errors can be retried and stale results cleared', async t => {
  const c = setup(t, { response: n => {
    if (n === 1) throw new Error('unavailable');
    if (n === 2) return { status: 'network' };
    return n === 3 ? available : { status: 'latest' };
  } });
  await c.tick(10_000);
  assert.equal(c.state.status, '');
  await c.manual();
  assert.equal(c.state.status, 'network');
  await c.manual();
  assert.deepEqual(c.state.release, available.release);
  await c.manual();
  assert.equal(c.state.status, 'latest');
  assert.equal(c.state.release, undefined);
  assert.equal(c.data.get('sshvnc.manager.updateRelease'), '');
});

test('release preview omits generated attribution, keeps plain text and limits the number of changes', () => {
  const notes = "## What's Changed\r\n* fix(viewer): Fix zoom by @bot in https://github.com/jumpserver/jumpvnc/pull/42\r\n- <img src=x>\n\n**Full Changelog**: ...";
  assert.equal(releaseSummary(notes), '• Fix zoom\n• <img src=x>');
  assert.equal(releaseSummary('one\ntwo\nthree\nfour\nfive\nsix'), 'one\ntwo\nthree\nfour\nfive');
});
