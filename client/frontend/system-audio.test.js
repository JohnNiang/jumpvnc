import test from 'node:test';
import assert from 'node:assert/strict';
import { audioRFB, qemuAudioEncoding, SystemAudioPlayer } from './system-audio.js';
import { soundControls } from './sound-controls.js';

function fixture() {
  class Base extends EventTarget { _normalMsg() { return 'video'; } _fail(reason) { throw Error(reason); } }
  const rfb = new (audioRFB(Base))();
  let queue = Buffer.alloc(0);
  const sent = [];
  rfb._sock = {
    rQpeek8: () => queue[0], rQwait: (_, n) => queue.length < n,
    rQpeekBytes: n => queue.subarray(0, n), rQskipBytes: n => { queue = queue.subarray(n); },
    rQshiftBytes(n) { const chunk = queue.subarray(0, n); this.rQskipBytes(n); return chunk; },
    sQpush8(n) {sent.push(n);}, sQpush16(n) {sent.push(n >> 8, n & 255);},
    sQpush32(n) {this.sQpush16(n >>> 16); this.sQpush16(n & 65535);}, flush() {},
  };
  rfb._rfbConnectionState = 'connected';
  rfb._FBU = {rects: 0, encoding: qemuAudioEncoding};
  return {rfb, sent, add: data => { queue = Buffer.concat([queue, Buffer.from(data)]); }};
}

test('only negotiates PCM after the authenticated server acknowledges QEMU Audio', () => {
  const {rfb, sent} = fixture();
  rfb.requestAudio(true);
  assert.equal(sent.length, 0);
  assert.equal(rfb._handleRect(), true);
  rfb.requestAudio(true);
  rfb.requestAudio(false);
  assert.deepEqual(sent, [255,1,0,2,3,2,0,0,172,68,255,1,0,0,255,1,0,1]);
});

test('the sound tool requires audio support from both the current desktop and the viewer', t => {
  const original = globalThis.AudioContext;
  t.after(() => {
    if (original === undefined) delete globalThis.AudioContext;
    else globalThis.AudioContext = original;
  });
  const button = new EventTarget();
  const dialog = new EventTarget();
  button.querySelector = dialog.querySelector = () => Object.assign(new EventTarget(), { style: { setProperty() {} } });
  const setDesktop = soundControls(button, dialog);
  const { rfb } = fixture();
  globalThis.AudioContext = class {};
  setDesktop(rfb);
  assert.equal(button.hidden, true);
  rfb._handleRect();
  assert.equal(button.hidden, false);
  setDesktop(undefined);
  assert.equal(button.hidden, true);
  setDesktop(fixture().rfb);
  assert.equal(button.hidden, true);
  delete globalThis.AudioContext;
  setDesktop(rfb);
  assert.equal(button.hidden, true);
});

test('fragmented audio preserves the next framebuffer message and rejects oversized or unaligned packets', () => {
  const {rfb, add} = fixture();
  rfb._handleRect();
  let output;
  rfb.onAudioSamples = bytes => { output = [...bytes]; };
  for (const byte of [255,1,0,2,0,0,0,4,0,128,255]) { add([byte]); assert.equal(rfb._normalMsg(), false); }
  add([127,0]);
  assert.equal(rfb._normalMsg(), true);
  assert.deepEqual(output, [0,128,255,127]);
  assert.equal(rfb._normalMsg(), 'video');
  for (const len of [[0,0,0,3],[255,255,255,255]]) {
    const f = fixture(); f.rfb._handleRect(); f.add([255,1,0,2,...len]);
    assert.throws(() => f.rfb._normalMsg(), /length/);
  }
});

test('renders signed stereo samples to separate channels and bounds playback latency', () => {
  const channels = [new Float32Array(1), new Float32Array(1)];
  const starts = [];
  const gain = {gain: {}, connect() {}, disconnect() {}};
  const ctx = {state:'running',currentTime:1,createGain:() => gain,
    createBuffer:(ch,n,hz) => { assert.deepEqual([ch,n,hz],[2,1,44100]); return {duration:1/44100,getChannelData:i=>channels[i]}; },
    createBufferSource:() => ({connect(){},start:t=>starts.push(t)})};
  const p = new SystemAudioPlayer(ctx, 0.75);
  p.play(Uint8Array.of(0,128,255,127));
  assert.equal(gain.gain.value, 0.75);
  assert.equal(channels[0][0], -1);
  assert.equal(channels[1][0], 32767/32768);
  assert.deepEqual(starts,[1.045]);
  p.next = 2; p.play(Uint8Array.of(0,0,0,0)); assert.equal(starts.length,1);
});
