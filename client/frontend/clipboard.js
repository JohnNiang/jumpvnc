import { t } from './i18n.js';

const normalize = text => text.replace(/\r\n|\r/g, '\n');

// Serialize native reads/writes so a delayed read cannot echo a remote update.
export function clipboardSync({ read, prepare, send, automatic = () => true, changed = () => {}, report = () => {} }) {
  let stopped = false;
  let paused = false;
  let lastText;
  let queue = Promise.resolve();
  const enqueue = (action, onStop) => {
    const next = queue.then(() => stopped ? onStop : action());
    queue = next.catch(() => {});
    return next;
  };
  function syncText(value, force) {
    if (stopped || paused || !automatic() || !value.focused || !value.hasText) return;
    const text = normalize(value.text);
    if (!force && text === lastText) return;
    send(text);
    lastText = text;
    changed(text);
    report(t('viewer.clipboard.syncedToRemote'));
  }
  return {
    // The native clipboard guard also protects the next tab after this edit.
    pause(value) { paused = value; },
    sync(force = false) {
      return enqueue(async () => {
        if (paused || !automatic()) return;
        syncText(await read(), force);
      });
    },
    // Only a user paste may request native files. The text preference does
    // not disable an explicit, separately confirmed SFTP transfer.
    paste(readPaste, current, preview, discard) {
      return enqueue(async () => {
        if (paused || !current()) return true;
        const value = await readPaste(automatic());
        if (stopped || paused || !current() || !value.focused) {
          if (value.files) discard?.(value.files.id);
          return true;
        }
        if (value.files) {
          preview(value.files);
          return true;
        }
        syncText(value, true);
        return false;
      }, true);
    },
    receive(value, manual = false) {
      return enqueue(async () => {
        if (paused) return;
        const text = normalize(value);
        changed(text);
        if (!manual && !automatic()) return;
        if (await prepare(text, true) && !stopped) {
          lastText = text;
          report(t('viewer.clipboard.syncedToLocal'));
        }
      });
    },
    send(value) {
      return enqueue(async () => {
        const text = normalize(value);
        if (!await prepare(text, automatic()) || stopped) return;
        send(text);
        lastText = text;
        report(t('viewer.clipboard.sent'));
      });
    },
    stop() { stopped = true; },
  };
}
