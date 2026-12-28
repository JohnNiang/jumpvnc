import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { catalogs, getLocale, interpolate, normalizeLocale, resolveLocale, setLocale, t } from './i18n.js';
import { localizeBackendMessage, localizeImportError } from './backend-messages.js';

const frontend = fileURLToPath(new URL('.', import.meta.url));
const localizedFiles = [
  'index.html',
  'viewer.html',
  'app.js',
  'floating-toolbar.js',
  'manager.js',
  'auth.js',
  'catalog.js',
  'clipboard.js',
  'file-location.js',
  'file-list.js',
  'file-transfer.js',
  'sound-controls.js',
  'transport.js',
  'ultravnc.js',
  'windows-recovery.js',
  'windows-unlock.js',
];

test('both catalogs expose the same complete keys', () => {
  const zh = Object.keys(catalogs['zh-CN']).sort();
  const en = Object.keys(catalogs.en).sort();
  assert.deepEqual(en, zh);
  for (const locale of ['zh-CN', 'en']) {
    for (const [key, value] of Object.entries(catalogs[locale])) {
      assert.equal(typeof value, 'string', key);
      assert.ok(value.trim(), key);
    }
  }
});

test('source files only reference keys that exist in both catalogs', () => {
  const used = new Set();
  for (const file of localizedFiles) {
    const source = readFileSync(frontend + file, 'utf8');
    for (const match of source.matchAll(/\bt\('([^']+)'/g)) used.add(match[1]);
    for (const match of source.matchAll(/data-i18n(?:-[a-z-]+)?="([^"]+)"/g)) used.add(match[1]);
  }
  const missing = [...used].filter(key => !(key in catalogs['zh-CN']) || !(key in catalogs.en)).sort();
  assert.deepEqual(missing, []);
});

test('interpolation supports values and simple English plurals', () => {
  assert.equal(interpolate('{n} 个连接', { n: 3 }), '3 个连接');
  assert.equal(interpolate('{n:# connection|# connections}', { n: 1 }), '1 connection');
  assert.equal(interpolate('{n:# connection|# connections}', { n: 2 }), '2 connections');
  assert.equal(interpolate('{shown} of {total:# connection|# connections}', { shown: 2, total: 1 }), '2 of 1 connection');
});

test('locale resolution prefers stored locale then browser languages', () => {
  assert.equal(normalizeLocale('zh'), 'zh-CN');
  assert.equal(normalizeLocale('zh-TW'), 'zh-CN');
  assert.equal(normalizeLocale('en-GB'), 'en');
  assert.equal(normalizeLocale('fr-FR'), '');
  assert.equal(resolveLocale(['fr-FR', 'en-US']), 'en');
  assert.equal(resolveLocale(['zh-Hant']), 'zh-CN');
  assert.equal(resolveLocale([]), 'zh-CN');
});

test('switching locale changes t() and restores the default', () => {
  assert.equal(getLocale(), 'zh-CN');
  assert.equal(t('common.connect'), '连接');
  setLocale('en', { persist: false });
  assert.equal(getLocale(), 'en');
  assert.equal(t('common.connect'), 'Connect');
  assert.equal(t('common.connectionCount', { n: 1 }), '1 connection');
  setLocale('zh-CN', { persist: false });
});

test('backend messages translate exact sources and wrapped errors', () => {
  setLocale('en', { persist: false });
  assert.equal(localizeBackendMessage('已有连接，请先断开'), 'A connection already exists. Disconnect first.');
  assert.equal(localizeBackendMessage('无权上传文件'), 'You do not have permission to upload files.');
  assert.equal(localizeBackendMessage('file-service-denied'), 'File transfer is unavailable');
  assert.equal(localizeBackendMessage('单个文件不能超过 8 MB，请重新选择文件'), 'Each file must be 8 MB or smaller. Choose files again.');
  assert.equal(localizeBackendMessage('连接密码至少需要 8 个字符，最多 1024 字节，且不能包含控制字符'),
    'The connection password must contain at least 8 characters, at most 1024 bytes, and no control characters.');
  assert.equal(localizeBackendMessage('连接已被删除'), 'This connection was deleted.');
  assert.equal(localizeBackendMessage('连接 Agent: dial tcp 127.0.0.1:5922: connection refused'),
    'Connect to Agent: dial tcp 127.0.0.1:5922: connection refused');
  assert.equal(localizeBackendMessage('第 2 个连接: .svnc 文件应包含 1–1000 个连接'),
    'Connection 2: The .svnc file must contain 1–1000 connections.');
  assert.equal(localizeBackendMessage('第 2 个连接: 无效的 .svnc 配置: json: cannot unmarshal string'),
    'Connection 2: Invalid .svnc configuration: json: cannot unmarshal string');
  assert.equal(localizeImportError('研发: lab.SVNC: 第 2 个连接: 请填写有效的服务器地址'),
    '研发: lab.SVNC: Connection 2: Enter a valid server address.');
  assert.equal(localizeImportError('lab.svnc: 无效的 .svnc 配置: json: unknown field "serverr"'),
    'lab.svnc: Invalid .svnc configuration: json: unknown field "serverr"');
  assert.equal(localizeBackendMessage('无权访问此目录'), 'You do not have permission to access this folder.');
  assert.equal(localizeBackendMessage('读取私钥: open private.svnc: permission denied'),
    'Read private key: open private.svnc: permission denied');
  assert.equal(localizeBackendMessage('连接跳板机 bastion: 读取私钥: open id: no such file'),
    'Connect to jump host bastion: Read private key: open id: no such file');
  assert.equal(localizeBackendMessage('已上传 1 项，a.txt: 远程目录已有同名文件'),
    'Uploaded 1 item, a.txt: A file with the same name already exists in the remote folder.');
  assert.equal(localizeBackendMessage('已上传 0 项，a.txt: 清理未完成的上传文件失败: permission denied'),
    'Uploaded 0 items, a.txt: Failed to remove the incomplete upload: permission denied');
  assert.equal(localizeBackendMessage('unknown backend message'), 'unknown backend message');
  setLocale('zh-CN', { persist: false });
  assert.equal(localizeImportError('lab.svnc: 第 2 个连接: 请填写有效的服务器地址'),
    'lab.svnc: 第 2 个连接: 请填写有效的服务器地址');
  assert.equal(localizeBackendMessage('已有连接，请先断开'), '已有连接，请先断开');
  assert.equal(localizeBackendMessage('无权访问此目录'), '无权访问此目录');
  assert.equal(localizeBackendMessage('file-service-denied'), '文件传输不可用');
});
