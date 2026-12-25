export function displayControls($) {
  const controls = $('display-controls');
  const screen = $('vnc-screen');
  const fit = $('fit-window');
  const actual = $('actual-size');
  const zoom = $('zoom-percent');
  const slider = $('zoom-slider');
  slider.min = zoom.min;
  slider.max = zoom.max;
  const minZoom = Number(zoom.min);
  const maxZoom = Number(zoom.max);
  const smaller = $('zoom-out');
  const larger = $('zoom-in');
  const pan = $('pan-desktop');
  const done = $('end-pan');
  let desktop;
  let drag;

  function focus() {
    if (!desktop || document.querySelector('dialog[open]')) return;
    if (done.hidden) desktop.focus({ preventScroll: true });
    else done.focus({ preventScroll: true });
  }

  function stopPan() {
    if (done.hidden) return;
    done.hidden = true;
    pan.setAttribute('aria-pressed', 'false');
    screen.classList.remove('panning');
    if (drag && screen.hasPointerCapture(drag.id)) screen.releasePointerCapture(drag.id);
    drag = undefined;
    focus();
  }

  function sync() {
    if (!desktop) return;
    const percent = Math.round(desktop.desktopScale * 100);
    fit.setAttribute('aria-pressed', String(desktop.scaleViewport));
    actual.setAttribute('aria-pressed', String(!desktop.scaleViewport && percent === 100));
    zoom.value = percent;
    slider.value = percent;
    const fill = (slider.valueAsNumber - minZoom) / (maxZoom - minZoom);
    slider.style.setProperty('--zoom-fill', fill * 100 + '%');
    slider.setAttribute('aria-valuetext', percent + '%');
    smaller.disabled = percent <= minZoom;
    larger.disabled = percent >= maxZoom;
    pan.disabled = !desktop.canPan;
    if (pan.disabled) stopPan();

    // noVNC centres a fitted canvas inside its scrollable viewport.
    // Keep the shortcut and modal dialogs above the letterbox and scrollbar.
    const canvas = screen.querySelector('canvas');
    if (!canvas) return;
    const viewport = canvas.parentElement;
    const visibleHeight = Math.min(canvas.clientHeight, viewport.clientHeight);
    const inset = screen.clientHeight - viewport.clientHeight + (viewport.clientHeight - visibleHeight) / 2;
    const gap = Math.max(24, Math.min(76, visibleHeight / 10));
    document.body.style.setProperty('--unlock-bottom', (inset + gap) + 'px');
    document.body.style.setProperty('--unlock-right', (screen.clientWidth - viewport.clientWidth) + 'px');
  }

  function setZoom(percent) {
    if (!Number.isFinite(percent)) return sync();
    desktop?.setDesktopScale(Math.max(minZoom, Math.min(maxZoom, Math.round(percent))) / 100);
  }

  fit.addEventListener('click', () => desktop?.setDesktopScale(null));
  actual.addEventListener('click', () => setZoom(100));
  smaller.addEventListener('click', () => setZoom(zoom.valueAsNumber - 10));
  larger.addEventListener('click', () => setZoom(zoom.valueAsNumber + 10));
  slider.addEventListener('input', () => setZoom(slider.valueAsNumber));
  zoom.addEventListener('change', () => setZoom(zoom.valueAsNumber));
  zoom.addEventListener('keydown', event => {
    if (event.key === 'Enter') zoom.blur();
  });

  // Only the local scroll container receives pointer and wheel input in pan
  // mode. Outside this mode noVNC keeps its normal drag and scroll handling.
  pan.addEventListener('click', () => {
    $('control-center').close();
    if (!done.hidden) return stopPan();
    screen.classList.add('panning');
    done.hidden = false;
    pan.setAttribute('aria-pressed', 'true');
    focus();
  });
  done.addEventListener('click', stopPan);
  screen.addEventListener('pointerdown', event => {
    if (done.hidden || !event.isPrimary || event.button !== 0) return;
    event.preventDefault();
    screen.setPointerCapture(event.pointerId);
    drag = { id: event.pointerId, x: event.clientX, y: event.clientY };
  });
  screen.addEventListener('pointermove', event => {
    if (drag?.id !== event.pointerId) return;
    desktop.panBy(drag.x - event.clientX, drag.y - event.clientY);
    drag.x = event.clientX;
    drag.y = event.clientY;
  });
  screen.addEventListener('lostpointercapture', event => {
    if (drag?.id === event.pointerId) drag = undefined;
  });

  return {
    get panning() { return !done.hidden; },
    focus,
    stopPan,
    attach(rfb) {
      if (desktop) desktop.onViewportChange = undefined;
      desktop = rfb;
      stopPan();
      controls.hidden = !desktop;
      if (desktop) {
        desktop.onViewportChange = sync;
        sync();
      }
    },
  };
}
