import { t } from './i18n.js';

// Only the native viewer handles stored credentials. Poll for lock state on
// the foreground, authenticated desktop, never for a JumpServer launch.
export function unlockControls($, call, prepareDialog, pauseClipboard) {
  const dialog = $('unlock-dialog');
  const prompt = $('unlock-prompt');
  const timeout = $('unlock-timeout');
  const tool = $('unlock-toggle');
  const quick = $('unlock-quick');
  const gear = $('unlock-gear');
  const promptSettings = $('unlock-prompt-settings');
  const password = $('unlock-password');
  const reveal = $('unlock-reveal');
  const auto = $('unlock-auto');
  const lock = $('unlock-lock');
  let foreground = false;
  let session, timer, pending, promptAction;

  function render() {
    const state = session?.state;
    tool.hidden = !foreground || !state?.supported;
    $('unlock-shortcut').hidden = tool.hidden || !state?.locked;
    const busy = !!session?.busy;
    tool.disabled = gear.disabled = quick.disabled = $('unlock-fields').disabled = busy;
    promptSettings.disabled = busy;
    prompt.ariaBusy = String(busy);
    password.disabled = reveal.disabled = $('unlock-save').disabled = $('unlock-cancel').disabled = busy;
    if (prompt.open) {
      const action = promptAction === 'auto' ? t('viewer.unlock.saveAndEnable') : t('viewer.unlock.unlockAndSave');
      $('unlock-save').textContent = session?.unlocking ? t('viewer.unlock.pending') : action;
    }
    $('unlock-label').textContent = session?.unlocking ? t('viewer.unlock.pending') : t('viewer.unlock.quick');
    $('unlock-forget').hidden = !state?.saved;
    if (!busy) {
      auto.checked = !!state?.auto;
      lock.checked = !!state?.lock;
    }
  }

  function message(id, problem) {
    const node = $(id);
    node.hidden = !problem;
    const key = 'viewer.unlock.problem.' + problem;
    const text = problem ? t(key) : '';
    node.textContent = text === key ? t('viewer.unlock.problem.unavailable') : text;
  }

  function stopPolling() {
    clearTimeout(timer);
    pending = undefined;
  }

  function showPassword(visible) {
    password.type = visible ? 'text' : 'password';
    reveal.ariaLabel = visible ? t('viewer.unlock.hide') : t('viewer.unlock.show');
  }

  function clearPassword() {
    password.value = '';
    showPassword(false);
  }

  function close() {
    if (session) session.unlocking = false;
    clearPassword();
    if (prompt.open) prompt.close();
    if (timeout.open) timeout.close();
    if (dialog.open) dialog.close();
  }

  function reset() {
    stopPolling();
    session = undefined;
    close();
    message('unlock-message');
    render();
  }

  function unavailable() {
    if (!session.state) return reset();
    // A later probe can time out after an unlock. Keep the session ID
    // available for explicit disconnect, but hide unavailable controls.
    session.state = { supported: false, lock: session.state.lock };
    close();
    render();
  }

  function canPoll() {
    return session && session.state?.supported !== false && foreground && !dialog.open && !prompt.open &&
      !timeout.open && !session.busy && !pending;
  }

  function schedule(delay = 2000) {
    clearTimeout(timer);
    if (canPoll()) timer = setTimeout(poll, delay);
  }

  async function poll(retry = false) {
    if (!canPoll()) return;
    clearTimeout(timer);
    const request = pending = call('UnlockStatus', session.id);
    const state = await request.catch(() => null);
    if (request !== pending) return;
    pending = undefined;
    const first = session.first;
    const previous = session.state;
    session.first = false;
    if (!state || state.retryable) {
      // Keep the session, but never reuse a stale account or replay a login.
      // Older agents can reject discovery indefinitely, so back off.
      session.state = { lock: previous?.lock };
      render();
      session.retryDelay = Math.min((session.retryDelay || 1000) * 2, 30000);
      schedule(session.retryDelay);
      return;
    }
    if (!state.supported) return unavailable();
    session.retryDelay = 0;
    session.state = state;
    if (!state.locked) message('unlock-message');
    // Never auto-unlock on a later lock, retry, tab activation or reconnect.
    if (first && state.locked && state.saved && state.auto && !state.problem) return unlock('automatic');
    render();
    if (retry && state.locked && !state.problem && state.account === previous.account && state.saved === previous.saved) {
      return startUnlock();
    }
    schedule();
  }

  function startUnlock() {
    if (session?.state?.saved) return unlock('manual');
    askPassword('quick');
  }

  async function unlock(mode) {
    const current = session;
    const entering = mode === 'first';
    if (!foreground || !current?.state?.locked || current.busy || dialog.open || timeout.open) return;
    if (entering ? !prompt.open || current.state.saved : prompt.open || !current.state.saved) return;
    stopPolling();
    current.busy = current.unlocking = true;
    const error = entering ? 'unlock-prompt-error' : 'unlock-message';
    message(error);
    render();
    const request = entering ? call('UnlockAndSave', current.id, password.value) : call('UnlockWindows', current.id, mode === 'automatic');
    clearPassword();
    const state = await request.catch(() => null);
    if (current !== session) return;
    const active = foreground && current.unlocking;
    current.busy = current.unlocking = false;
    if (state && !state.supported) return unavailable();
    if (state) current.state = state;
    render();
    if (active && state?.locked && state.problem === 'timeout') {
      if (prompt.open) prompt.close();
      timeout.showModal();
    } else if (active && state && !state.locked) {
      if (prompt.open) prompt.close();
      if (state.problem === 'saveFailed') globalThis.alert(t('viewer.unlock.problem.saveFailed'));
    } else if (active) {
      message(error, state?.problem || 'failed');
      if (entering) password.focus();
    }
    schedule();
  }

  function open() {
    if (!foreground || !session?.state?.supported || session.busy || dialog.open || prompt.open || timeout.open) return;
    stopPolling();
    message('unlock-error');
    $('unlock-owner').textContent = session.state.account;
    // Share the settings and validation with the lock-screen shortcut.
    const controls = $('control-center');
    if (controls.open) {
      controls.querySelector('[data-section="security"]').append(dialog);
      dialog.show();
    } else {
      prepareDialog();
      dialog.showModal();
    }
    tool.ariaExpanded = gear.ariaExpanded = 'true';
  }

  function askPassword(action) {
    if (!foreground || !session?.state?.supported || session.busy || prompt.open || timeout.open) return;
    const state = session.state;
    if (state.saved || (action === 'quick' && (!state.locked || dialog.open))) return;
    const feedback = dialog.open ? 'unlock-error' : 'unlock-message';
    if (!state.account) return message(feedback, 'account');
    stopPolling();
    if (!dialog.open) prepareDialog();
    message(feedback);
    message('unlock-prompt-error');
    pauseClipboard(true, session.id);
    promptAction = action;
    promptSettings.hidden = action !== 'quick';
    $('unlock-prompt-title').textContent = action === 'quick' ? t('viewer.unlock.promptTitle') : t('viewer.unlock.autoTitle');
    $('unlock-name').textContent = state.account;
    $('unlock-note').textContent = action === 'quick' ? t('viewer.unlock.promptQuick') : t('viewer.unlock.promptAuto');
    clearPassword();
    prompt.showModal();
    render();
  }

  async function save(action) {
    const current = session;
    if (!foreground || !current?.state?.supported || current.busy) return;
    const entering = action === 'quick' || action === 'auto';
    if (entering ? !prompt.open : !dialog.open || prompt.open) return;
    const error = entering ? 'unlock-prompt-error' : 'unlock-error';
    if (entering && !password.value) return message(error, 'invalid');
    if (action === 'quick') return unlock('first');
    current.busy = true;
    message(error);
    render();
    const forget = action === 'forget';
    const request = call('SaveUnlock', current.id, entering ? password.value : '',
      !forget && (action === 'auto' || auto.checked), !forget && lock.checked, forget);
    clearPassword();
    const state = await request.catch(() => null);
    if (current !== session) return;
    current.busy = false;
    if (state && !state.supported) return unavailable();
    if (state && !state.problem) {
      current.state = state;
      message('unlock-message');
      if (entering && prompt.open) prompt.close();
    } else {
      message(error, state?.problem || 'storage');
    }
    render();
    schedule();
  }

  quick.addEventListener('click', startUnlock);
  tool.addEventListener('click', open);
  gear.addEventListener('click', open);
  promptSettings.addEventListener('click', () => {
    if (!prompt.open || promptAction !== 'quick' || session?.busy) return;
    clearPassword();
    prompt.close();
    open();
  });
  reveal.addEventListener('click', () => {
    if (!prompt.open || session?.busy) return;
    showPassword(password.type === 'password');
    password.focus();
  });
  $('unlock-forget').addEventListener('click', () => save('forget'));
  $('unlock-form').addEventListener('submit', event => { event.preventDefault(); save(promptAction); });
  auto.addEventListener('change', () => {
    if (auto.checked && !session?.state?.saved) {
      auto.checked = false;
      askPassword('auto');
    } else save('options');
  });
  lock.addEventListener('change', () => save('options'));
  $('unlock-close').addEventListener('click', close);
  $('unlock-cancel').addEventListener('click', () => prompt.close());
  $('unlock-timeout-cancel').addEventListener('click', () => timeout.close());
  $('unlock-retry').addEventListener('click', () => {
    if (!timeout.open || !foreground || session?.busy) return;
    timeout.close();
    poll(true);
  });
  timeout.addEventListener('close', () => poll());
  prompt.addEventListener('cancel', event => {
    if (session?.busy) event.preventDefault();
  });
  prompt.addEventListener('close', () => {
    if (prompt.open) return;
    clearPassword();
    $('unlock-name').textContent = '';
    pauseClipboard(false);
    poll();
  });
  dialog.addEventListener('close', () => {
    if (dialog.open) return;
    if (dialog.parentElement !== prompt.parentElement) prompt.before(dialog);
    $('unlock-owner').textContent = '';
    tool.ariaExpanded = gear.ariaExpanded = 'false';
    poll();
  });

  return {
    connect(id, { transport, fromJumpServer, fromJumpServerFile, reconnecting }) {
      reset();
      if (transport !== 'subsystem' || fromJumpServer || fromJumpServerFile) return;
      session = { id, first: foreground && !reconnecting };
      return poll();
    },
    setForeground(active) {
      foreground = active;
      if (active) return poll();
      if (session) session.first = false;
      stopPolling();
      close();
      render();
    },
    async beforeDisconnect() {
      const id = session?.id;
      const lock = session?.state?.lock;
      reset();
      if (!id) return true;
      return call('LockBeforeDisconnect', id).catch(() => !lock);
    },
    open,
    close,
    reset,
  };
}
