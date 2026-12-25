import { t } from './i18n.js';
import { localizeBackendMessage } from './backend-messages.js';

export function missingCredentials(profile) {
  // A direct VNC server declares whether it needs credentials during the RFB handshake.
  if (profile.transport === 'vnc') return [];
  const missing = [];
  if (!profile.user.trim()) missing.push('user');
  if (profile.transport === 'subsystem') {
    if (!profile.storedSSHPassword && !profile.sshPassword) missing.push('sshPassword');
  } else if (!profile.storedPassword && !profile.vncPassword) missing.push('vncPassword');
  return missing;
}

export function applyCredentials(profile, values) {
  Object.assign(profile, values);
  if (Object.hasOwn(values, 'user')) profile.user = profile.user.trim();
  if (Object.hasOwn(values, 'vncPassword')) profile.storedPassword = false;
  if (Object.hasOwn(values, 'sshPassword')) profile.storedSSHPassword = false;
  return profile;
}

export function canSavePasswords() {
  const platform = globalThis.window?.mygo?.platform;
  return platform === 'darwin' || platform === 'win32';
}

// VNC and SSH may prompt separately. Save only this prompt's input, retaining
// the other credential by reference, never by copying a one-time password.
export function profileToSave(profile, values, saved = profile) {
  const next = applyCredentials({ ...profile, vncPassword: '', sshPassword: '' }, values);
  next.storedPassword = !!next.vncPassword || !!saved.storedPassword;
  next.storedSSHPassword = !!next.sshPassword || !!saved.storedSSHPassword;
  return next;
}

let activeCancel;

export function cancelCredentials() { activeCancel?.(); }

export function credentialsTitle(fields) {
  if (fields.length === 1) {
    if (fields[0] === 'vncPassword') return t('viewer.credentials.enterVncPassword');
    if (fields[0] === 'sshPassword') return t('viewer.credentials.enterSshPassword');
  }
  return t('viewer.credentials.title');
}

export async function promptCredentials(profile, fields, message, onSave) {
  const dialog = document.getElementById('credentials-dialog');
  const form = document.getElementById('credentials-form');
  const remember = document.getElementById('credentials-remember');
  const label = remember.closest('label');
  const feedback = document.getElementById('credentials-message');
  const savingPassword = fields.some(name => name.endsWith('Password'));
  label.hidden = !onSave || (savingPassword && !canSavePasswords());
  label.querySelector('span').textContent = savingPassword
    ? t('viewer.credentials.rememberPassword') : t('viewer.credentials.rememberUsername');
  remember.checked = false;
  remember.disabled = label.hidden;
  document.getElementById('credentials-title').textContent = credentialsTitle(fields);
  feedback.dataset.error = 'false';
  feedback.textContent = message ? localizeBackendMessage(message) : '';
  for (const row of form.querySelectorAll('[data-credential]')) {
    const name = row.dataset.credential;
    const input = form.elements[name];
    const show = fields.includes(name);
    row.hidden = !show;
    row.querySelector('span').classList.toggle('sr-only', savingPassword && fields.length === 1);
    input.disabled = !show;
    input.required = show;
    input.value = name === 'user' || name === 'vncUsername' ? profile[name] || '' : '';
  }
  const controls = form.querySelectorAll('input:enabled, button:enabled');
  const submit = form.querySelector('button[type="submit"]');
  const setSaving = saving => {
    controls.forEach(control => { control.disabled = saving; });
  };
  let finished = false;
  const onCancel = event => {
    event.preventDefault();
    if (!submit.disabled) cancelCredentials();
  };
  const onClose = () => {
    // A queued close from the SSH prompt can arrive after VNC has reopened it.
    if (!dialog.open) cancelCredentials();
  };
  const closed = new Promise(resolve => {
    const finish = values => {
      if (finished) return;
      finished = true;
      if (dialog.open) dialog.close();
      resolve(values);
    };
    activeCancel = () => finish(null);
    form.onsubmit = async event => {
      event.preventDefault();
      if (finished || submit.disabled) return;
      const values = Object.fromEntries(new FormData(form));
      if (!remember.disabled && remember.checked) {
        setSaving(true);
        try {
          await onSave(profile, values);
        } catch (err) {
          if (finished) return;
          setSaving(false);
          remember.checked = false;
          feedback.dataset.error = 'true';
          feedback.textContent = localizeBackendMessage(err?.message || String(err));
          submit.focus();
          return;
        }
      }
      finish(values);
    };
    dialog.addEventListener('cancel', onCancel);
    dialog.addEventListener('close', onClose);
    document.getElementById('credentials-cancel').onclick = activeCancel;
  });
  try {
    dialog.showModal();
    form.querySelector('input:not([disabled])')?.focus();
    const values = await closed;
    if (!values) return false;
    applyCredentials(profile, values);
    return true;
  } finally {
    dialog.removeEventListener('close', onClose);
    dialog.removeEventListener('cancel', onCancel);
    activeCancel = undefined;
    form.onsubmit = null;
    document.getElementById('credentials-cancel').onclick = null;
    setSaving(false);
    form.reset();
  }
}
