import test from 'node:test';
import assert from 'node:assert/strict';
import { fileActions, fileLocationPath, fileLocationNote } from './file-location.js';

test('file actions follow each permission even when a regular file is selected', () => {
  for (const upload of [true, false]) {
    for (const download of [true, false]) {
      const location = { permissions: { upload, download } };
      assert.deepEqual(fileActions(location, true, { regular: true }), { upload, download });
      assert.deepEqual(fileActions(location, true, { dir: true }), { upload, download: false });
      assert.deepEqual(fileActions(location, true), { upload, download: false });
      assert.deepEqual(fileActions(location, false, { regular: true }), { upload: false, download: false });
    }
  }
});

test('servers without permission metadata keep existing transfer controls', () => {
  for (const location of [undefined, { root: '/exchange' }]) {
    assert.deepEqual(fileActions(location, true, { regular: true }), { upload: true, download: true });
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
