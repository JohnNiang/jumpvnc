import test from 'node:test';
import assert from 'node:assert/strict';
import { displayControls } from './display-controls.js';

function fixture(t) {
  const elements = {}, focus = [], moves = [];
  const $ = id => elements[id] ??= Object.assign(new EventTarget(), { setAttribute() {} });
  const click = id => $(id).dispatchEvent(new Event('click'));
  const dialog = $('control-center');
  dialog.close = () => { dialog.open = false; };
  const original = globalThis.document;
  globalThis.document = {
    querySelector: () => dialog.open ? dialog : null,
    body: { style: { setProperty(name, value) { this[name] = value; } } },
  };
  t.after(() => {
    if (original === undefined) delete globalThis.document;
    else globalThis.document = original;
  });
  Object.assign($('end-pan'), { hidden: true, focus: () => focus.push('local') });
  const zoom = $('zoom-percent');
  const slider = $('zoom-slider');
  slider.style = { setProperty() {} };
  for (const input of [zoom, slider]) {
    Object.assign(input, { min: '10', max: '400', step: '1' });
    Object.defineProperty(input, 'valueAsNumber', {
      get() { return this.value === '' ? NaN : Number(this.value); },
    });
  }
  const screen = Object.assign($('vnc-screen'), {
    querySelector: () => screen.canvas,
    classList: { add(name) { this[name] = true; }, remove(name) { delete this[name]; } },
    setPointerCapture(id) { this.capture = id; },
    hasPointerCapture(id) { return this.capture === id; },
    releasePointerCapture() { delete this.capture; },
  });
  const pointer = (type, clientX = 0, clientY = 0, pointerId = 1) =>
    screen.dispatchEvent(Object.assign(new Event(type, { cancelable: true }),
      { isPrimary: true, button: 0, pointerId, clientX, clientY }));
  const desktop = {
    desktopScale: 1, canPan: true,
    panBy: (x, y) => moves.push([x, y]),
    focus: options => focus.push(options),
    setDesktopScale(scale) {
      this.desktopScale = scale ?? 0.5;
      this.canPan = scale !== null;
      this.onViewportChange();
    },
  };
  const display = displayControls($);
  display.attach(desktop);
  return { $, click, pointer, screen, display, desktop, moves, focus, zoom, slider };
}

test('unlock controls follow the visible desktop across fit, zoom and resize', t => {
  const { screen, desktop } = fixture(t);
  function bottom(height, canvasHeight, scrollbar = 0) {
    screen.clientHeight = height;
    screen.clientWidth = 1180;
    screen.canvas = {
      clientHeight: canvasHeight,
      parentElement: { clientHeight: height - scrollbar, clientWidth: screen.clientWidth - scrollbar },
    };
    desktop.onViewportChange();
    return document.body.style['--unlock-bottom'];
  }
  assert.equal(bottom(748, 664), '108.4px');
  assert.equal(bottom(600, 900, 15), '73.5px');
  assert.equal(document.body.style['--unlock-right'], '15px');
  assert.equal(bottom(600, 200), '224px');
  assert.equal(document.body.style['--unlock-right'], '0px');
  assert.equal(bottom(1080, 1080), '76px');
});

test('only local pan captures drags and keeps focus off the remote desktop', t => {
  const { $, click, pointer, screen, display, moves, focus } = fixture(t);
  assert.equal(pointer('pointerdown'), true);
  pointer('pointermove', 1, 2);
  $('control-center').open = true;
  display.focus();
  assert.deepEqual(focus, []);
  click('pan-desktop');
  assert.equal(screen.classList.panning, true);
  assert.equal(pointer('pointerdown', 10, 20), false);
  assert.equal(screen.capture, 1);
  pointer('pointermove', 20, 30, 2);
  pointer('pointermove', 7, 25);
  pointer('pointermove', 8, 21);
  pointer('lostpointercapture');
  pointer('pointermove', 12, 15);
  assert.deepEqual(moves, [[3, -5], [-1, 4]]);
  display.focus();
  assert.deepEqual(focus, ['local', 'local']);
  click('end-pan');
  assert.equal(pointer('pointerdown'), true);
  assert.deepEqual(focus.at(-1), { preventScroll: true });
});

test('the pan tool closes the menu on both entry and exit', t => {
  const { $, click, display, focus } = fixture(t);
  const dialog = $('control-center');
  for (const panning of [true, false]) {
    dialog.open = true;
    click('pan-desktop');
    assert.equal(dialog.open, false);
    assert.equal(display.panning, panning);
  }
  assert.deepEqual(focus, ['local', { preventScroll: true }]);
});

test('fit and disconnect release an active drag without focusing a detached desktop', t => {
  const { $, click, pointer, screen, display, desktop, focus } = fixture(t);
  for (const disconnect of [false, true]) {
    click('actual-size');
    click('pan-desktop');
    pointer('pointerdown');
    if (disconnect) display.attach(null);
    else click('fit-window');
    assert.equal(display.panning, false);
    assert.equal(screen.capture, undefined);
    assert.equal(screen.classList.panning, undefined);
    assert.equal($('display-controls').hidden, disconnect);
  }
  assert.equal(desktop.onViewportChange, undefined);
  assert.deepEqual(focus, ['local', { preventScroll: true }, 'local']);
  display.attach(desktop);
  assert.equal($('display-controls').hidden, false);
  assert.equal(pointer('pointerdown'), true);
});

test('slider input applies immediately and zoom buttons keep both values in sync', t => {
  const { click, zoom, slider, desktop } = fixture(t);
  slider.value = '137';
  slider.dispatchEvent(new Event('input'));
  assert.equal(desktop.desktopScale, 1.37);
  assert.equal(zoom.valueAsNumber, 137);
  for (const [button, expected] of [['zoom-in', 147], ['zoom-out', 137], ['actual-size', 100], ['fit-window', 50]]) {
    click(button);
    assert.equal(slider.valueAsNumber, expected);
    assert.equal(zoom.valueAsNumber, expected);
  }
});

test('zoom rounds percentages, clamps both limits and restores invalid input', t => {
  const { $, zoom, slider, desktop } = fixture(t);
  for (const [input, expected] of [[0, 10], [500, 400], [137.8, 138], [NaN, 138]]) {
    zoom.value = input;
    zoom.dispatchEvent(new Event('change'));
    assert.equal(zoom.value, expected);
    assert.equal(slider.valueAsNumber, expected);
    assert.equal(desktop.desktopScale, expected / 100);
    assert.equal($('zoom-out').disabled, expected === 10);
    assert.equal($('zoom-in').disabled, expected === 400);
  }
});
