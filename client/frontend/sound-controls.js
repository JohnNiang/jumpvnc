import { SystemAudioPlayer } from './system-audio.js';
import { t } from './i18n.js';

export function soundControls(button, dialog) {
  const toggle = dialog.querySelector('input[type=checkbox]');
  const volume = dialog.querySelector('input[type=range]');
  const note = dialog.querySelector('[role=status]');
  let desktop, player;
  let requested = false, pendingStops = 0;

  function refresh(message = '') {
    button.hidden = !desktop?.audioSupported || typeof AudioContext !== 'function';
    toggle.checked = !!player;
    volume.style.setProperty('--volume', volume.value + '%');
    note.textContent = message;
    note.hidden = !message;
  }
  function stop() {
    player?.close();
    player = undefined;
  }
  function mute() {
    if (requested) {
      pendingStops++;
      desktop.requestAudio(false);
      requested = false;
    }
    stop();
    refresh();
  }
  async function start() {
    if (!desktop?.audioSupported || player) return;
    let next;
    try {
      next = new SystemAudioPlayer(new AudioContext(), Number(volume.value) / 100);
      player = next;
      refresh();
      await next.context.resume();
      if (player === next) {
        desktop.requestAudio(true);
        requested = true;
      }
    } catch {
      if (player !== next) return;
      stop();
      refresh(t('viewer.sound.outputFailed'));
    }
  }
  toggle.addEventListener('change', () => {
    if (toggle.checked) {
      if (volume.value === '0') volume.value = '75';
      start();
    } else {
      mute();
    }
  });
  volume.addEventListener('input', () => {
    if (volume.value === '0') {
      mute();
    } else if (player) player.gain.gain.value = Number(volume.value) / 100;
    else start();
    refresh();
  });
  button.addEventListener('click', () => {
    dialog.showModal();
    button.setAttribute('aria-expanded', 'true');
  });
  dialog.addEventListener('close', () => {
    button.setAttribute('aria-expanded', 'false');
  });
  function onStatus(event) {
    if (event.detail) { pendingStops = 0; return; }
    if (pendingStops > 0) { pendingStops--; return; }
    if (!player) return;
    requested = false;
    stop();
    refresh(t('viewer.sound.stopped'));
  }
  const capability = () => refresh();
  return (next) => {
    if (desktop) {
      desktop.removeEventListener('audiocapability', capability);
      desktop.removeEventListener('audiostream', onStatus);
      desktop.onAudioSamples = undefined;
    }
    if (dialog.open) dialog.close();
    stop();
    requested = false;
    pendingStops = 0;
    desktop = next;
    if (desktop) {
      desktop.onAudioSamples = samples => player?.play(samples);
      desktop.addEventListener('audiocapability', capability);
      desktop.addEventListener('audiostream', onStatus);
    }
    refresh();
  };
}
