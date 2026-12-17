import test from 'node:test';
import assert from 'node:assert/strict';
import { bindFileDrop, fileActions, fileLocationPath, fileLocationNote } from './file-location.js';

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

test('show real Linux and Windows locations while keeping virtual SFTP paths', () => {
  assert.equal(fileLocationPath({ root: '/home/svnc' }), '/home/svnc');
  assert.equal(fileLocationPath({ root: '/home/svnc' }, '/Documents/中文'), '/home/svnc/Documents/中文');
  assert.equal(fileLocationPath({ root: 'C:\\Users\\Administrator' }, '/Desktop'), 'C:\\Users\\Administrator\\Desktop');
  assert.equal(fileLocationPath({ root: 'C:\\' }, '/Documents'), 'C:\\Documents');
  assert.equal(fileLocationPath({ root: '/' }, '/Documents'), '/Documents');
  assert.equal(fileLocationPath(undefined), '');
});

test('custom and older servers do not claim their directory is HOME', () => {
  assert.match(fileLocationNote({ root: '/home/svnc', home: true }), /HOME/);
  assert.doesNotMatch(fileLocationNote({ root: '/exchange', home: false }), /HOME/);
  assert.doesNotMatch(fileLocationNote(undefined), /HOME/);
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
