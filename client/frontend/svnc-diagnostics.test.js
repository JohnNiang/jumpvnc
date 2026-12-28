import test from 'node:test';
import assert from 'node:assert/strict';
import { setLocale } from './i18n.js';
import { diagnose } from './svnc-diagnostics.js';

test('VNC, SSH tunnels and unknown transports never interpret SVNC error codes', () => {
  for (const transport of ['vnc', 'forward', undefined, '']) {
    for (const code of ['SVNC-1001', 'SVNC-2001', 'SVNC-4001', 'SVNC-5001']) {
      assert.equal(diagnose(transport, code), undefined);
    }
  }
});

test('connection errors have a specific heading and a separate next step in both languages', () => {
  for (const lang of ['zh-CN', 'en']) {
    setLocale(lang, { persist: false });
    for (const code of ['0000', '1001', '1002', '1003', '1004', '2001', '2002', '2003', '3001', '3002', '3003', '5001', '5002', '5003', '5004']) {
      const { title, hint, text } = diagnose('subsystem', 'SVNC-' + code);
      assert.ok(title && hint && title !== hint);
      assert.ok(text.includes(title) && text.includes(hint) && !text.includes('svnc.'));
    }
    assert.ok(diagnose('subsystem', 'SVNC-1001').hint.includes('JumpVNC'));
    const files = diagnose('subsystem', 'SVNC-4001');
    assert.equal(files.message, files.title);
  }
});

test('diagnostics accept exact public identifiers only', () => {
  for (const value of [null, 'constructor', '__proto__', 'SVNC-2001 IP secret', 'SVNC-9999', ['SVNC-3001']]) {
    assert.equal(diagnose('subsystem', value), undefined);
  }
  for (const lang of ['zh-CN', 'en']) {
    setLocale(lang);
    const { text, rows } = diagnose('subsystem', 'SVNC-2001', new Date(0));
    assert.ok(text.includes('SVNC-2001'));
    assert.ok(text.includes('1970-01-01 00:00:00 UTC'));
    assert.equal(rows[1][1], lang === 'en' ? 'Authentication' : '身份验证');
    assert.ok(!text.includes('svnc.'));
  }
});
