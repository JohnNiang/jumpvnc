import test from 'node:test';
import assert from 'node:assert/strict';
import { backgroundFiles, bindFileDrop, fileActions, fileLocationPath, fileLocationInfo, formatUploadLimit } from './file-location.js';

test('paste displays the lower active limit without changing regular uploads', () => {
  const location = { maxPasteBytes: 1024, maxUploadBytes: 4096 };
  assert.equal(fileLocationInfo(location, true).limit, '1 KB');
  assert.equal(fileLocationInfo(location).limit, '4 KB');
  location.maxUploadBytes = 512;
  assert.equal(fileLocationInfo(location, true).limit, '512 B');
  assert.equal(fileLocationInfo({ maxPasteBytes: 1024 }, true).limit, '1 KB');
});

test('only a failed or timed out file service can retry, using the same desktop', async () => {
  const calls = [], changes = [];
  const location = { permissions: { upload: false, download: true } };
  const results = [{ state: 'failed' }, { state: 'timeout' }, { state: 'ready', location }];
  const service = backgroundFiles(async (method, id) => {
    assert.equal(method, 'OpenFiles');
    calls.push(id);
    return results.shift();
  }, (state, path) => changes.push([state, path]));
  assert.equal(service.available, false);
  const pending = service.connect('desktop');
  assert.equal(service.available, true);
  assert.equal(service.ready, false);
  service.retry();
  await pending;
  assert.deepEqual(calls, ['desktop']);
  await service.retry();
  assert.equal(service.ready, false);
  await service.retry();
  assert.equal(service.ready, true);
  service.retry();
  assert.deepEqual(calls, ['desktop', 'desktop', 'desktop']);
  assert.deepEqual(changes.map(([state]) => state), ['loading', 'failed', 'loading', 'timeout', 'loading', 'ready']);
  assert.equal(changes.at(-1)[1], location);
});

test('a stale file response cannot enable a disconnected or denied desktop', async () => {
  const old = Promise.withResolvers();
  const calls = [], states = [];
  const service = backgroundFiles((method, id) => {
    calls.push(id);
    return id === 'old' ? old.promise : { state: 'denied' };
  }, state => states.push(state));
  const pending = service.connect('old');
  service.reset();
  assert.equal(service.available, false);
  await service.connect('new');
  old.resolve({ state: 'ready', location: { root: '/old' } });
  await pending;
  service.retry();
  assert.equal(service.ready, false);
  assert.deepEqual(states, ['loading', 'loading', 'denied']);
  assert.deepEqual(calls, ['old', 'new']);
});

test('a late subsystem denial clears advertised permissions for this desktop only', async () => {
  for (const operation of ['List', 'Mkdir', 'UploadDrop']) {
    const changes = [], calls = [];
    const service = backgroundFiles(async method => {
      calls.push(method);
      if (method === 'OpenFiles') return { state: 'ready', location: { permissions: { upload: true, download: true } } };
      if (method === 'UploadDrop') return { error: 'file-service-denied', name: 'report.pdf' };
      throw new Error('file-service-denied');
    }, (state, path) => changes.push([state, path]));
    await service.connect('desktop');
    if (operation === 'UploadDrop') {
      assert.equal((await service.request(operation)).name, 'report.pdf');
    } else {
      await assert.rejects(service.request(operation), /file-service-denied/);
    }
    assert.deepEqual(changes.at(-1), ['denied', undefined]);
    assert.equal(service.available, true);
    assert.equal(service.ready, false);
    await service.retry();
    assert.deepEqual(calls, ['OpenFiles', operation]);
    await service.connect('other');
    assert.equal(service.ready, true);
  }
});

test('directory errors and a previous desktop’s late denial do not disable the current service', async () => {
  const old = Promise.withResolvers();
  const service = backgroundFiles(async (method, path) => {
    if (method === 'OpenFiles') return { state: 'ready' };
    if (path === '/old') return old.promise;
    throw new Error('无权访问此目录');
  }, () => {});
  await service.connect('first');
  const pending = service.request('List', '/old');
  service.reset();
  await service.connect('second');
  old.reject(new Error('file-service-denied'));
  await assert.rejects(pending, /file-service-denied/);
  await assert.rejects(service.request('List', '/private'), /无权访问此目录/);
  assert.equal(service.ready, true);
});

test('file actions enforce permissions for both single and batch downloads', () => {
  for (const upload of [true, false]) {
    for (const download of [true, false]) {
      const location = { permissions: { upload, download } };
      assert.deepEqual(fileActions(location, true, 1), { upload, download });
      assert.deepEqual(fileActions(location, true, 3), { upload, download });
      assert.deepEqual(fileActions(location, true, 0), { upload, download: false });
      assert.deepEqual(fileActions(location, true), { upload, download: false });
      assert.deepEqual(fileActions(location, false, 2), { upload: false, download: false });
    }
  }
});

test('servers without permission metadata keep existing transfer controls', () => {
  for (const location of [undefined, { root: '/exchange' }]) {
    assert.deepEqual(fileActions(location, true, 2), { upload: true, download: true });
  }
});

test('folder access and upload limits reflect only reported capabilities', () => {
  assert.equal(fileLocationInfo().label, '');
  const maxUploadBytes = 8 * 1024 ** 2;
  const info = (upload, download) => fileLocationInfo({ permissions: { upload, download }, maxUploadBytes });
  assert.deepEqual(info(true, true), { access: 'read-write', label: '可读写', note: '', limit: '8 MB' });
  assert.deepEqual(info(false, true), { access: 'read-only', label: '只读', note: '可下载，不能上传或新建文件夹', limit: '' });
  assert.equal(info(false, false).label, '仅浏览');
  assert.equal(info(true, false).note, '');
  const permissions = { upload: true, download: false, list: false };
  assert.deepEqual(fileLocationInfo({ permissions, maxUploadBytes }),
    { access: 'upload-only', label: '仅上传', note: '无法查看此目录的内容', limit: '8 MB' });
  assert.deepEqual(fileActions({ permissions }, true, 2), { upload: true, download: false });
  assert.equal(fileLocationInfo({ maxUploadBytes }).label, '');
  assert.equal(formatUploadLimit(1025 * 1024 ** 2), '1025 MB');
  assert.equal(formatUploadLimit(0), '');
  assert.deepEqual(fileLocationInfo({ maxUploadBytes: -1 }), fileLocationInfo(undefined));
});

test('show real Linux and Windows locations while keeping virtual SFTP paths', () => {
  assert.equal(fileLocationPath({ root: '/home/svnc' }), '/home/svnc');
  assert.equal(fileLocationPath({ root: '/home/svnc' }, '/Documents/中文'), '/home/svnc/Documents/中文');
  assert.equal(fileLocationPath({ root: 'C:\\Users\\Administrator' }, '/Desktop'), 'C:\\Users\\Administrator\\Desktop');
  assert.equal(fileLocationPath({ root: 'C:\\' }, '/Documents'), 'C:\\Documents');
  assert.equal(fileLocationPath({ root: '/' }, '/Documents'), '/Documents');
  assert.equal(fileLocationPath(undefined), '');
});

test('custom and older servers do not claim their directory is HOME', () => {
  assert.match(fileLocationInfo({ root: '/home/svnc', home: true }).note, /HOME/);
  assert.doesNotMatch(fileLocationInfo({ root: '/exchange', home: false }).note, /HOME/);
  assert.doesNotMatch(fileLocationInfo(undefined).note, /HOME/);
});

test('native and web view drops must land in the active upload panel', () => {
  const view = new EventTarget();
  let nativeDrop;
  view.mygo = { on(name, fn) { assert.equal(name, 'viewer-file-drop'); nativeDrop = fn; } };
  const panel = Object.assign(new EventTarget(), {
    ownerDocument: {
      defaultView: view,
      elementFromPoint: (x, y) => x >= 830 && y >= 0 && y < 748 ? panel : null,
    },
    classList: { remove() {} },
    contains: element => element === panel,
  });
  let directory = '/工作';
  const confirmations = [];
  bindFileDrop(panel, () => directory, (...args) => confirmations.push(args));
  const drop = (inside = true, files = [{}]) => {
    const event = new Event('drop', { cancelable: true });
    Object.defineProperty(event, 'target', { value: inside ? panel : view });
    event.dataTransfer = { files };
    view.dispatchEvent(event);
    return event.defaultPrevented;
  };
  const bridge = (x = 950, y = 730) => nativeDrop({ x, y, paths: ['/tmp/验收.txt'] });
  // Finder can drop directly on the native window without a DOM drop.
  bridge(400);
  bridge(950, -10);
  assert.equal(drop(false, []), false);
  bridge();
  assert.deepEqual(confirmations, [[['/tmp/验收.txt'], '/工作']]);
  confirmations.length = 0;
  assert.equal(drop(), true);
  bridge();
  assert.equal(drop(false), false);
  bridge();
  drop();
  directory = '/other';
  bridge();
  directory = undefined;
  bridge();
  assert.equal(drop(), false);
  bridge();
  assert.deepEqual(confirmations, [[['/tmp/验收.txt'], '/工作']]);
});
