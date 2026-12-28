import test from 'node:test';
import assert from 'node:assert/strict';
import { menuPosition, railPosition, syncSecureAttention } from './floating-toolbar.js';

test('Ctrl+Alt+Del follows the remote Windows desktop across renames and reconnects', () => {
  const button = {};
  for (const name of [
    'JumpVNC Server / LibVNCServer / Windows',
    'JumpVNC Server / LibVNCServer / Windows DXGI',
    'SuperVNC Server / LibVNCServer / Windows DXGI',
  ]) {
    syncSecureAttention(button, name);
    assert.deepEqual(button, { hidden: false, disabled: false });
    syncSecureAttention(button, name, true);
    assert.deepEqual(button, { hidden: false, disabled: true });
  }
  for (const name of ['Linux X11', 'Linux Wayland', 'Linux Wayland Portal', 'Windows test']) {
    syncSecureAttention(button, 'JumpVNC Server / LibVNCServer / ' + name);
    assert.deepEqual(button, { hidden: true, disabled: true });
  }
  syncSecureAttention(button, 'JumpVNC Server / LibVNCServer / Windows');
  syncSecureAttention(button);
  assert.deepEqual(button, { hidden: true, disabled: true });
});

const view = { width: 1180, height: 748 };
const menu = { width: 210, height: 258 };
const options = { width: 232 };

test('opening shortcuts keeps a dragged handle at the same point near either edge', () => {
  for (const y of [0, 1]) {
    const point = { x: .98, y };
    const small = railPosition(view, { width: 40, height: 40 }, 40, point, false);
    const long = railPosition(view, { width: 40, height: 196 }, 40, point, false);
    assert.equal(long.x, small.x);
    assert.equal(long.up, y === 1);
    assert.equal(long.y + (long.up ? 156 : 0), small.y);
    assert.ok(long.y >= 8 && long.y + 196 <= view.height - 8);
  }
});

test('pinning centres the toolbar without overwriting the floating position', () => {
  const point = { x: 0, y: 1 };
  const pinned = railPosition(view, { width: 440, height: 40 }, 40, point, true);
  assert.deepEqual(pinned, { x: 370, y: 8, up: false });
  const moved = railPosition({ width: 450, height: 310 }, { width: 40, height: 40 }, 40, point, false);
  assert.deepEqual(moved, { x: 8, y: 262, up: false });
});

test('two menu levels open away from the handle and stay within the viewport', () => {
  const right = menuPosition(view, { left: 1110, right: 1150, top: 658 }, menu, options, false);
  assert.deepEqual(right, { x: 892, y: 482, subX: 652, stacked: false });
  const left = menuPosition(view, { left: 8, right: 48, top: 16 }, menu, options, false);
  assert.deepEqual(left, { x: 56, y: 16, subX: 274, stacked: false });
  const below = menuPosition(view, { left: 320, right: 860, bottom: 48 }, menu, options, true);
  assert.deepEqual(below, { x: 320, y: 56, subX: 80, stacked: false });
});

test('small windows replace the first menu with a single level, without clipping', () => {
  for (const width of [320, 380, 480]) {
    const box = { width, height: 300 };
    for (const left of [8, width - 48, width / 2]) {
      const pos = menuPosition(box, { left, right: left + 40, top: 280 }, menu, options, false);
      assert.ok(pos.stacked);
      assert.ok(pos.x >= 8 && pos.x + menu.width <= width - 8);
      assert.ok(pos.subX >= 8 && pos.subX + options.width <= width - 8);
      assert.ok(pos.y + menu.height <= box.height - 8);
    }
  }
});
