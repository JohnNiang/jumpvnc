import test from 'node:test';
import assert from 'node:assert/strict';
import { nativeRFB } from './native-rfb.js';

function cursorFixture(image, scale = 0.5) {
  const rendered = [];
  class Base {
    _shouldShowDotCursor() { return this.dot || false; }
    _refreshCursor() { rendered.push(this.dot ? 'dot' : this._cursorImage); }
    _updateScale() { this._display.scale = this.nextScale; }
  }
  const client = new (nativeRFB(Base))();
  Object.assign(client, { _cursorImage: image, _display: { scale } });
  return { client, rendered };
}

test('remote cursor pixels, transparency and hotspot follow desktop scale', () => {
  const rgbaPixels = new Uint8Array(4 * 4 * 4);
  for (let i = 0; i < 16; i++) rgbaPixels.set([i, 10, 20, i === 5 ? 0 : 255], i * 4);
  const image = { rgbaPixels, w: 4, h: 4, hotx: 3, hoty: 2 };
  const { client, rendered } = cursorFixture(image);
  client._refreshCursor();
  assert.deepEqual(rendered[0], { w: 2, h: 2, hotx: 1, hoty: 1,
    rgbaPixels: new Uint8Array([2, 10, 20, 191, 5, 10, 20, 255,
      11, 10, 20, 255, 13, 10, 20, 255]) });
  assert.equal(client._cursorImage, image);
  client._refreshCursor();
  assert.equal(rendered[1], rendered[0]);
  client.nextScale = 1;
  client._updateScale();
  assert.equal(rendered.at(-1), image);
  client.nextScale = 0.25;
  client._updateScale();
  assert.equal(rendered.at(-1).w, 1);
  assert.equal(rendered.at(-1).hotx, 0);
  // Always resize the original; shrinking the already scaled cursor loses detail.
  client.nextScale = 0.5;
  client._updateScale();
  assert.deepEqual(rendered.at(-1), rendered[0]);
});

test('cursor changes, hidden shapes and the local dot retain base behavior', () => {
  const image = { rgbaPixels: new Uint8Array([1, 2, 3, 0]), w: 1, h: 1, hotx: 0, hoty: 0 };
  const { client, rendered } = cursorFixture(image);
  client._refreshCursor();
  assert.deepEqual([...rendered.at(-1).rgbaPixels], [0, 0, 0, 0]);
  client._cursorImage = { rgbaPixels: new Uint8Array(0), w: 0, h: 0, hotx: 0, hoty: 0 };
  client._refreshCursor();
  assert.equal(rendered.at(-1), client._cursorImage);
  client.dot = true;
  client._refreshCursor();
  assert.equal(rendered.at(-1), 'dot');
  assert.equal(client._cursorImage.w, 0);
});

test('smart cursor follows remote visibility and restores the cached local shape', () => {
  const image = { rgbaPixels: Uint8Array.of(0, 0, 0, 255), w: 1, h: 1, hotx: 0, hoty: 0 };
  const { client, rendered } = cursorFixture(image, 1);
  client._cursor = { _target: { style: {} }, clear() { rendered.push('hidden'); } };
  client.cursorMode = 'auto';
  for (const state of [undefined, 'embedded', 'hidden', 'separate']) {
    client.cursorPresentation = state;
    client._refreshCursor();
  }
  assert.deepEqual(rendered, [image, 'hidden', 'hidden', image]);
  client.cursorMode = 'remote';
  client._refreshCursor();
  assert.equal(rendered.at(-1), 'hidden');
  assert.equal(client._cursorImage, image);
});

function fixture({ notify = false, provide = true, text = true, viewOnly = false, connected = true } = {}) {
  const sent = [];
  class Base {
    static messages = { extendedClipboardProvide: (...args) => sent.push(['utf8', ...args]) };
    clipboardPasteFrom(value) { sent.push(['base', value]); }
  }
  const client = new (nativeRFB(Base))();
  Object.assign(client, {
    _sock: 'socket', _rfbConnectionState: connected ? 'connected' : 'disconnected', _viewOnly: viewOnly,
    _clipboardServerCapabilitiesFormats: { 1: text },
    _clipboardServerCapabilitiesActions: { [1 << 27]: notify, [1 << 28]: provide },
  });
  return { client, sent };
}

test('LibVNCServer Provide-only clipboard keeps Chinese text', () => {
  const { client, sent } = fixture();
  client.clipboardPasteFrom('中文剪贴板');
  assert.deepEqual(sent, [['utf8', 'socket', [1], ['中文剪贴板']]]);
});

test('Mac Option remains Alt for Windows shortcuts instead of becoming a text keysym', () => {
  const events = [];
  class Base { _handleKeyEvent(...args) { events.push(args); } }
  const client = new (nativeRFB(Base))();
  client.commandAsControl = true;
  client._handleKeyEvent(0xff7e, 'AltLeft', true);
  client._handleKeyEvent(0xfe03, 'AltRight', true);
  client._handleKeyEvent(0xfe03, 'AltRight', false);
  client._handleKeyEvent(0xff7e, 'AltLeft', false);
  assert.deepEqual(events, [[0xffe9, 'AltLeft', true], [0xffea, 'AltRight', true],
    [0xffea, 'AltRight', false], [0xffe9, 'AltLeft', false]]);
});

test('normal negotiation, old servers and input policy keep base behavior', () => {
  for (const options of [{ notify: true }, { provide: false }, { text: false }, { viewOnly: true }, { connected: false }]) {
    const { client, sent } = fixture(options);
    client.clipboardPasteFrom('text');
    assert.deepEqual(sent, [['base', 'text']]);
  }
});

test('native mouse press with an empty buttons mask preserves the changed button', () => {
  class Base { _handleMouse(event) { return event.buttons; } }
  const client = new (nativeRFB(Base))();
  for (const [button, mask] of [[0, 1], [1, 4], [2, 2], [3, 8], [4, 16]]) {
    assert.equal(client._handleMouse({ type: 'mousedown', button, buttons: 0 }), mask);
  }
  assert.equal(client._handleMouse({ type: 'mousedown', button: 0, buttons: 3 }), 3);
  assert.equal(client._handleMouse({ type: 'mouseup', button: 0, buttons: 0 }), 0);
  assert.equal(client._handleMouse({ type: 'mousemove', button: 0, buttons: 0 }), 0);
});

test('Mac Command maps to Control and paste waits for clipboard sync before key events', async () => {
  const events = [];
  class Base { _handleKeyEvent(...args) { events.push(args); } }
  const client = new (nativeRFB(Base))();
  client.commandAsControl = true;
  let ready;
  client.beforePaste = () => new Promise(resolve => { ready = resolve; });
  client._handleKeyEvent(0xffeb, 'MetaLeft', true);
  client._handleKeyEvent(0x76, 'KeyV', true);
  client._handleKeyEvent(0x76, 'KeyV', false);
  client._handleKeyEvent(0xffeb, 'MetaLeft', false);
  assert.deepEqual(events, [[0xffe3, 'ControlLeft', true]]);
  await Promise.resolve();
  ready();
  await client._nativeKeyQueue;
  assert.deepEqual(events, [[0xffe3, 'ControlLeft', true], [0x76, 'KeyV', true],
    [0x76, 'KeyV', false], [0xffe3, 'ControlLeft', false]]);
});

test('held Ctrl+V consumes one file selection and repeated V keys, then permits text paste', async () => {
  const events = [], requests = [];
  class Base { _handleKeyEvent(...args) { events.push(args); } }
  const client = new (nativeRFB(Base))();
  client.beforePaste = async plain => requests.push(plain) === 1;
  client._handleKeyEvent(0xffe3, 'ControlLeft', true);
  client._handleKeyEvent(0x76, 'KeyV', true);
  client._handleKeyEvent(0x76, 'KeyV', true);
  await client._nativeKeyQueue;
  client._handleKeyEvent(0x76, 'KeyV', false);
  client._handleKeyEvent(0x76, 'KeyV', true);
  client._handleKeyEvent(0x76, 'KeyV', false);
  client._handleKeyEvent(0xffe3, 'ControlLeft', false);
  await client._nativeKeyQueue;
  assert.deepEqual(requests, [true, true]);
  assert.deepEqual(events, [[0xffe3, 'ControlLeft', true], [0x76, 'KeyV', true],
    [0x76, 'KeyV', false], [0xffe3, 'ControlLeft', false]]);
});

test('failed clipboard sync releases modifiers and permits the next paste', async () => {
  const events = [], errors = [];
  class Base { _handleKeyEvent(...args) { events.push(args); } }
  const client = new (nativeRFB(Base))();
  client.beforePaste = async () => { throw new Error('clipboard unavailable'); };
  client.onClipboardError = error => errors.push(error.message);
  client._handleKeyEvent(0xffe3, 'ControlLeft', true);
  client._handleKeyEvent(0x76, 'KeyV', true);
  client._handleKeyEvent(0x76, 'KeyV', false);
  client._handleKeyEvent(0xffe3, 'ControlLeft', false);
  await client._nativeKeyQueue;
  assert.deepEqual(errors, ['clipboard unavailable']);
  assert.equal(events.at(-1)[2], false);
  assert.equal(events.filter(([key, , down]) => key === 0x76 && down).length, 0);
});

test('native modifier flags without individual keydown events reach the remote desktop', () => {
  const listeners = {}, events = [];
  class Base {
    constructor() {
      this._canvas = { addEventListener: (name, fn) => { listeners[name] = fn; } };
      this._keyboard = { _keyDownList: {}, _sendKeyEvent: (sym, code, down) => {
        if (down) this._keyboard._keyDownList[code] = sym;
        else delete this._keyboard._keyDownList[code];
        this._handleKeyEvent(sym, code, down);
      } };
    }
    _handleKeyEvent(...args) { events.push(args); }
  }
  const client = new (nativeRFB(Base))();
  client.commandAsControl = true;
  listeners.keydown({ code: 'KeyV', metaKey: true, shiftKey: true, ctrlKey: false });
  assert.deepEqual(events, [[0xffe1, 'ShiftLeft', true], [0xffe3, 'ControlLeft', true]]);
  listeners.keyup({ code: 'KeyV', metaKey: false, shiftKey: false, ctrlKey: false });
  assert.deepEqual(events.slice(2), [[0xffe1, 'ShiftLeft', false], [0xffe3, 'ControlLeft', false]]);
  assert.deepEqual(client._keyboard._keyDownList, {});
});

test('switching Command paste to Control shortcut releases the old modifier first', () => {
  const listeners = {}, events = [];
  class Base {
    constructor() {
      this._canvas = { addEventListener: (name, fn) => { listeners[name] = fn; } };
      this._keyboard = { _keyDownList: {}, _sendKeyEvent: (sym, code, down) => {
        if (down) this._keyboard._keyDownList[code] = sym;
        else delete this._keyboard._keyDownList[code];
        this._handleKeyEvent(sym, code, down);
      } };
    }
    _handleKeyEvent(...args) { events.push(args); }
  }
  const client = new (nativeRFB(Base))();
  client.commandAsControl = true;
  listeners.keydown({ code: 'KeyV', metaKey: true, shiftKey: true, ctrlKey: false });
  listeners.keydown({ code: 'KeyU', metaKey: false, shiftKey: false, ctrlKey: true });
  assert.deepEqual(events.slice(2), [[0xffe1, 'ShiftLeft', false],
    [0xffe3, 'ControlLeft', false], [0xffe3, 'ControlLeft', true]]);
});

// Use noVNC's actual canvas scaling and coordinate conversions without a WebView.
globalThis.window = { console };
const { default: Display } = await import('./node_modules/@novnc/novnc/core/display.js');
const { clientToElement } = await import('./node_modules/@novnc/novnc/core/util/element.js');

function desktopFixture(t) {
  const canvas = () => ({ width: 0, height: 0, style: {}, getContext: () => ({ drawImage() {}, getImageData() {} }) });
  globalThis.document = { createElement: canvas };
  t.after(() => { delete globalThis.document; });
  const target = canvas();
  const display = new Display(target);
  display.resize(1600, 900);
  const screen = {
    clientWidth: 800, clientHeight: 600, scrollLeft: 0, scrollTop: 0,
    get scrollWidth() { return Math.max(this.clientWidth, parseFloat(target.style.width)); },
    get scrollHeight() { return Math.max(this.clientHeight, parseFloat(target.style.height)); },
    scrollTo(x, y) {
      this.scrollLeft = Math.max(0, Math.min(this.scrollWidth - this.clientWidth, x));
      this.scrollTop = Math.max(0, Math.min(this.scrollHeight - this.clientHeight, y));
    },
    scrollBy(dx, dy) { this.scrollTo(this.scrollLeft + dx, this.scrollTop + dy); },
  };
  target.getBoundingClientRect = () => {
    const width = parseFloat(target.style.width), height = parseFloat(target.style.height);
    const left = Math.max(0, (screen.clientWidth - width) / 2) - screen.scrollLeft;
    const top = Math.max(0, (screen.clientHeight - height) / 2) - screen.scrollTop;
    return { left, top, width, height, right: left + width, bottom: top + height };
  };
  class Base {
    set scaleViewport(fit) { this._scaleViewport = fit; this._updateScale(); }
    _updateScale() {
      if (this._scaleViewport) display.autoscale(screen.clientWidth, screen.clientHeight);
      else display.scale = 1;
      this._fixScrollbars();
    }
    _fixScrollbars() { screen.scrollTo(screen.scrollLeft, screen.scrollTop); }
    _shouldShowDotCursor() { return false; }
    _refreshCursor() { this.rendered = this._cursorImage; }
  }
  const client = new (nativeRFB(Base))();
  Object.assign(client, { _display: display, _screen: screen });
  client.setDesktopScale(null);
  const point = (x, y) => {
    const pos = clientToElement(x, y, target);
    return [display.absX(pos.x), display.absY(pos.y)];
  };
  return { client, screen, display, point };
}

test('original size and custom zoom preserve the remote centre after panning', t => {
  const { client, point } = desktopFixture(t);
  assert.equal(client.desktopScale, 0.5);
  assert.equal(client.canPan, false);
  assert.deepEqual(point(400, 300), [800, 450]);
  client.setDesktopScale(1);
  assert.equal(client.canPan, true);
  assert.deepEqual(point(400, 300), [800, 450]);
  assert.deepEqual(point(120, 30), [520, 180]);
  client.panBy(-80, 60);
  assert.deepEqual(point(400, 300), [720, 510]);
  client.setDesktopScale(1.5);
  assert.deepEqual(point(400, 300), [720, 510]);
  assert.deepEqual(point(40, 15), [480, 320]);
  client.panBy(30, -15);
  assert.deepEqual(point(40, 15), [500, 310]);
  client.setDesktopScale(null);
  assert.equal(client.canPan, false);
  assert.deepEqual(point(400, 300), [800, 450]);
});

test('fixed zoom survives window and framebuffer changes until fit is selected', t => {
  const { client, screen, display } = desktopFixture(t);
  const changes = [];
  client.onViewportChange = () => changes.push([client.desktopScale, client.canPan]);
  client.setDesktopScale(1.25);
  screen.clientWidth = 2000;
  client._updateScale(); // Only vertical scrolling remains.
  display.resize(800, 400);
  client._updateScale();
  client.setDesktopScale(null);
  screen.clientWidth = 600;
  client._updateScale();
  assert.deepEqual(changes, [[1.25, true], [1.25, true], [1.25, false], [1.5, false], [0.75, false]]);
});

test('desktop zoom scales cursor hotspots in CSS pixels even on a Retina screen', t => {
  const { client } = desktopFixture(t);
  globalThis.devicePixelRatio = 2;
  t.after(() => { delete globalThis.devicePixelRatio; });
  const image = { w: 8, h: 8, hotx: 4, hoty: 2, rgbaPixels: new Uint8Array(256) };
  client._cursorImage = image;
  client.setDesktopScale(1.5);
  assert.deepEqual([client.rendered.w, client.rendered.hotx, client.rendered.hoty], [12, 6, 3]);
  client.setDesktopScale(1);
  assert.equal(client.rendered, image);
  client.setDesktopScale(null);
  assert.deepEqual([client.rendered.w, client.rendered.hotx, client.rendered.hoty], [4, 2, 1]);
});
