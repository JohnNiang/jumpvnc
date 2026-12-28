import { t } from './i18n.js';

export function syncSecureAttention(button, desktopName, viewOnly = false) {
  // Older Windows servers included the capture backend in the RFB desktop name.
  button.hidden = ![
    'JumpVNC Server / LibVNCServer / Windows',
    'JumpVNC Server / LibVNCServer / Windows DXGI',
    'SuperVNC Server / LibVNCServer / Windows DXGI',
  ].includes(desktopName);
  button.disabled = button.hidden || viewOnly;
}

const gap = 8;
const clamp = (n, max) => Math.max(gap, Math.min(n, max - gap));
function place(element, x, y) {
  element.style.left = Math.round(x) + 'px';
  element.style.top = Math.round(y) + 'px';
}

// Keep the handle under the pointer, even when shortcuts open upwards.
export function railPosition({ width, height }, rail, handle, point, pinned) {
  const x = pinned ? (width - rail.width) / 2 : gap + point.x * (width - 2 * gap - rail.width);
  const top = gap + point.y * (height - 2 * gap - handle);
  const up = !pinned && top + rail.height > height - gap;
  const y = pinned ? gap : up ? top + handle - rail.height : top;
  return { x: clamp(x, width - rail.width), y: clamp(y, height - rail.height), up };
}

export function menuPosition({ width, height }, trigger, menu, options, pinned) {
  const left = !pinned && trigger.left > width / 2;
  const x = clamp(pinned ? trigger.left : left ? trigger.left - gap - menu.width : trigger.right + gap, width - menu.width);
  const y = clamp(pinned ? trigger.bottom + gap : trigger.top, height - menu.height);
  const before = x - gap - options.width;
  const after = x + menu.width + gap;
  const side = left || (pinned && before >= gap) ? before : after;
  const stacked = side < gap || side + options.width > width - gap;
  const subX = stacked ? clamp(left ? x + menu.width - options.width : x, width - options.width) : side;
  return { x, y, subX, stacked };
}

export function floatingToolbar($, unlock, focusDesktop) {
  const rail = $('floating-toolbar');
  const trigger = $('tools-trigger');
  const shortcuts = $('tool-shortcuts');
  const pin = $('toolbar-pin');
  const dialog = $('control-center');
  const menu = $('tool-menu');
  const options = $('tool-options');
  const back = $('tool-back');
  const desktop = $('vnc-screen');
  const point = { x: .98, y: .18 };
  const rows = [...menu.querySelectorAll('[data-pane]')];
  const sections = [...options.querySelectorAll('[data-section]')];
  let pinned = false, clickOnly = false, drag, collapseTimer, hoverTimer, current;

  function layout() {
    if (rail.hidden) return;
    const width = desktop.clientWidth;
    const height = innerHeight;
    rail.classList.toggle('compact', width < 580);
    // Don't cover the file pane's refresh and close buttons. Keep the pin
    // and drag position for when there is room beside the pane again.
    const crowded = width < rail.offsetWidth + 2 * gap;
    rail.style.visibility = crowded ? 'hidden' : '';
    if (crowded) {
      if (dialog.open) dialog.close();
      return;
    }
    const handle = trigger.offsetHeight + gap;
    const pos = railPosition({ width, height }, rail.getBoundingClientRect(), handle, point, pinned);
    rail.classList.toggle('up', pos.up);
    place(rail, pos.x, pos.y);
    if (!dialog.open) return;
    const rect = trigger.getBoundingClientRect();
    const anchor = { left: pos.x, right: pos.x + rail.offsetWidth, top: rect.top - 4, bottom: pos.y + rail.offsetHeight };
    const view = { width: innerWidth, height };
    // Measure even when the submenu is closed. When it replaces its parent,
    // returning to the same pointer position must not reopen it on hover.
    const optionWidth = options.offsetWidth || parseFloat(getComputedStyle(options).width);
    const { x, y, subX, stacked } = menuPosition(view, anchor, menu.getBoundingClientRect(), { width: optionWidth }, pinned);
    clickOnly = stacked;
    place(menu, x, y);
    menu.classList.toggle('stacked', !!current && stacked);
    if (current) {
      back.hidden = !stacked;
      const top = stacked ? y : y + current.offsetTop - menu.scrollTop - gap;
      place(options, subX, clamp(top, height - options.offsetHeight));
    }
  }

  function peek(active) {
    clearTimeout(collapseTimer);
    shortcuts.hidden = !active && !pinned && !dialog.open;
    layout();
  }
  function leave() {
    clearTimeout(collapseTimer);
    collapseTimer = setTimeout(() => {
      if (!drag && !rail.matches(':hover, :focus-within')) peek(false);
    }, 380);
  }
  rail.addEventListener('pointerenter', () => peek(true));
  rail.addEventListener('pointerleave', leave);
  rail.addEventListener('focusin', () => peek(true));
  rail.addEventListener('focusout', leave);
  trigger.addEventListener('pointerdown', event => {
    if (pinned || !event.isPrimary || event.button !== 0) return;
    const bounds = trigger.getBoundingClientRect();
    drag = { id: event.pointerId, x: event.clientX, y: event.clientY, left: bounds.left - 4, top: bounds.top - 4 };
    trigger.setPointerCapture(event.pointerId);
  });
  trigger.addEventListener('pointermove', event => {
    if (drag?.id !== event.pointerId) return;
    const dx = event.clientX - drag.x, dy = event.clientY - drag.y;
    if (!drag.moved && Math.hypot(dx, dy) < 5) return;
    drag.moved = true;
    const maxX = Math.max(1, desktop.clientWidth - rail.offsetWidth - 2 * gap);
    const maxY = Math.max(1, innerHeight - trigger.offsetHeight - 3 * gap);
    point.x = Math.max(0, Math.min(1, (drag.left + dx - gap) / maxX));
    point.y = Math.max(0, Math.min(1, (drag.top + dy - gap) / maxY));
    layout();
  });
  trigger.addEventListener('lostpointercapture', () => {
    if (drag?.moved) {
      // A completed pointer drag also generates a click on the capture target.
      const suppress = event => event.stopImmediatePropagation();
      trigger.addEventListener('click', suppress, { capture: true, once: true });
      setTimeout(() => trigger.removeEventListener('click', suppress, true), 0);
      if (!dialog.open) focusDesktop();
    }
    drag = undefined;
    leave();
  });

  function choices(select, container, row) {
    const buttons = Array.from(select.options, option => {
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'choice';
      button.textContent = option.text;
      button.addEventListener('click', () => {
        select.value = option.value;
        select.dispatchEvent(new Event('change'));
      });
      container.append(button);
      return button;
    });
    return () => {
      buttons.forEach((button, index) => button.setAttribute('aria-pressed', String(index === select.selectedIndex)));
      row.querySelector('.tool-value').textContent = select.selectedOptions[0]?.text.split(' · ')[0] ?? '';
    };
  }
  const syncQuality = choices($('quality-profile'), $('quality-choices'), menu.querySelector('[data-pane="quality"]'));
  const syncMouse = choices($('cursor-mode'), $('mouse-choices'), menu.querySelector('[data-pane="mouse"]'));
  function refresh() {
    if (!dialog.open) return;
    syncQuality();
    syncMouse();
    const windowValue = menu.querySelector('[data-pane="window"] .tool-value');
    const selected = $('display-controls').querySelector('.choice[aria-pressed="true"]');
    windowValue.textContent = selected?.textContent || $('zoom-percent').value + '%';
    if (current?.hidden) select();
    else layout();
  }

  function focusable(group) {
    return [...group.querySelectorAll('button:enabled, input:enabled, select:enabled')].filter(el => el.offsetWidth);
  }

  function select(row) {
    clearTimeout(hoverTimer);
    if (current !== row) {
      if (current === $('unlock-toggle')) $('unlock-dialog').close();
      current?.setAttribute('aria-expanded', 'false');
      current = row;
      current?.setAttribute('aria-expanded', 'true');
      options.scrollTop = 0;
    }
    const key = current?.dataset.pane;
    options.hidden = !current;
    for (const section of sections) section.hidden = section.dataset.section !== key;
    if (current) back.querySelector('span').textContent = current.querySelector('span').textContent;
    if (key === 'security') unlock.open();
    layout();
  }
  function backToMenu() {
    const previous = current;
    select();
    previous?.focus({ preventScroll: true });
  }
  function close() {
    if (dialog.open) dialog.close();
    peek(false);
  }
  dialog.addEventListener('close', () => {
    if (dialog.open) return;
    select();
    dialog.before(rail);
    trigger.setAttribute('aria-expanded', 'false');
    peek(false);
    focusDesktop();
  });
  dialog.addEventListener('click', event => {
    if (event.target === dialog) close();
  });
  dialog.addEventListener('cancel', event => {
    if (!current) return;
    event.preventDefault();
    backToMenu();
  });
  trigger.addEventListener('click', () => {
    if (dialog.open) return close();
    // Use the native modal boundary to keep clicks and keys off the remote
    // canvas. The shortcuts remain usable while a menu is open.
    dialog.prepend(rail);
    trigger.setAttribute('aria-expanded', 'true');
    dialog.showModal();
    peek(true);
    refresh();
  });
  pin.addEventListener('click', () => {
    pinned = !pinned;
    rail.classList.toggle('pinned', pinned);
    pin.setAttribute('aria-pressed', String(pinned));
    pin.title = pinned ? t('viewer.toolbar.unpin') : t('viewer.toolbar.pin');
    pin.setAttribute('aria-label', pin.title);
    trigger.title = pinned ? t('viewer.toolbar.controls') : t('viewer.toolbar.drag');
    close();
    focusDesktop();
  });
  for (const button of shortcuts.querySelectorAll('button:not(#toolbar-pin)')) button.addEventListener('click', close);
  for (const row of rows) {
    row.addEventListener('pointerenter', event => {
      if (clickOnly || event.pointerType !== 'mouse' || row.disabled) return;
      clearTimeout(hoverTimer);
      hoverTimer = setTimeout(() => {
        if (dialog.open && !clickOnly && !row.hidden && !row.disabled) select(row);
      }, 145);
    });
    row.addEventListener('pointerleave', () => clearTimeout(hoverTimer));
    row.addEventListener('click', event => {
      select(row);
      if (event.detail === 0) focusable(options).find(el => el !== back)?.focus();
    });
  }
  back.addEventListener('click', backToMenu);
  menu.addEventListener('scroll', layout);
  dialog.addEventListener('keydown', event => {
    // WebKit does not always deliver cancel to the outer modal after
    // interacting with the inline Windows settings dialog.
    if (event.key === 'Escape' && !event.isComposing) {
      event.preventDefault();
      if (current) backToMenu();
      else close();
      return;
    }
    if (event.target.matches('input, select')) return;
    if (event.key === 'ArrowLeft' && current) {
      event.preventDefault();
      backToMenu();
    } else if (event.key === 'ArrowRight' && event.target.dataset.pane) {
      event.preventDefault();
      event.target.click();
    } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault();
      const group = options.contains(event.target) ? options : menu;
      const buttons = focusable(group);
      const index = buttons.indexOf(event.target);
      const next = event.key === 'ArrowDown' ? index + 1 : (index < 0 ? 0 : index) - 1;
      buttons[(next + buttons.length) % buttons.length]?.focus();
    }
  });
  const resize = new ResizeObserver(layout);
  for (const node of [rail, desktop, menu, options]) resize.observe(node);
  const changes = new MutationObserver(refresh);
  for (const node of [$('fit-window'), $('actual-size'), $('zoom-slider'), $('sound-toggle'), $('unlock-toggle')]) {
    changes.observe(node, { attributes: true, attributeFilter: ['aria-pressed', 'aria-valuetext', 'hidden'] });
  }
  window.addEventListener('resize', layout);
  function setConnected(connected) {
    rail.hidden = !connected;
    if (!connected) close();
    else layout();
  }
  return { close, refresh, setConnected };
}
