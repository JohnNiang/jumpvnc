import { localizeBackendMessage } from './backend-messages.js';
import { canSavePasswords } from './auth.js';

const defaultPorts = { svnc: 5922, vnc: 5900 };

export function syncTransport(form) {
  const fields = form.elements;
  const protocol = fields.protocol.value;
  if (form.dataset.protocol && form.dataset.protocol !== protocol) {
    fields.port.value = defaultPorts[protocol];
    form.querySelector('.connection-advanced').open = protocol === 'vnc';
  }
  form.dataset.protocol = protocol;
  fields.port.placeholder = String(defaultPorts[protocol]);
  const vnc = protocol === 'vnc';
  const tunnel = vnc && fields.sshTunnel.checked;
  fields.transport.value = vnc ? tunnel ? 'forward' : 'vnc' : 'subsystem';
  for (const row of form.querySelectorAll('[data-vnc]')) row.hidden = !vnc;
  for (const row of form.querySelectorAll('[data-ssh-tunnel]')) row.hidden = !tunnel;
  for (const row of form.querySelectorAll('[data-ssh]')) row.hidden = !tunnel;
  for (const row of form.querySelectorAll('[data-user]')) row.hidden = vnc;
  const canRemember = canSavePasswords();
  for (const field of [fields.storedPassword, fields.storedSSHPassword]) {
    field.disabled = !canRemember;
    if (!canRemember) field.checked = false;
  }
  for (const row of form.querySelectorAll('[data-access-password]')) {
    row.hidden = vnc && !tunnel;
  }
  fields.sshHost.disabled = !tunnel;
  fields.sshHost.required = tunnel;
  fields.sshPort.disabled = !tunnel;
  fields.sshPort.required = tunnel;
  fields.sshUser.disabled = !tunnel;
  fields.sshUser.required = false;
}

export function setProfile(form, profile) {
  const fields = form.elements;
  // A saved profile omits empty credentials. Replace the previous form values
  // so an open Viewer cannot carry another account's credentials into a retry.
  const values = { vncUsername: '', vncPassword: '', storedPassword: false, sshPassword: '', storedSSHPassword: false, ...profile };
  form.dataset.identity = profile.identity || '';
  for (const [key, value] of Object.entries(values)) {
    const field = fields[key];
    if (!field) continue;
    if (field.type === 'checkbox') field.checked = value;
    else field.value = value;
  }
  const forward = !profile.transport || profile.transport === 'forward';
  fields.protocol.value = forward || profile.transport === 'vnc' ? 'vnc' : 'svnc';
  fields.sshTunnel.checked = forward;
  fields.host.value = forward ? profile.vncHost || '127.0.0.1' : profile.host;
  fields.port.value = forward ? profile.vncPort || 5900 : profile.port || defaultPorts[fields.protocol.value];
  fields.sshHost.value = forward ? profile.host : '';
  fields.sshPort.value = forward ? profile.port : 22;
  fields.sshUser.value = profile.user || '';
  form.dataset.protocol = fields.protocol.value;
  form.querySelector('.connection-advanced').open = fields.protocol.value === 'vnc';
  syncTransport(form);
}

export function profileFromForm(form) {
  const f = form.elements;
  const protocol = f.protocol.value;
  const tunnel = protocol === 'vnc' && f.sshTunnel.checked;
  const plain = protocol === 'vnc' && !tunnel;
  return {
    transport: tunnel ? 'forward' : plain ? 'vnc' : 'subsystem',
    host: (tunnel ? f.sshHost.value : f.host.value).trim(),
    port: Number(tunnel ? f.sshPort.value : f.port.value) || (tunnel ? 22 : defaultPorts[protocol]),
    user: plain ? '' : (tunnel ? f.sshUser.value : f.user.value).trim(),
    vncHost: tunnel ? f.host.value.trim() : '',
    vncPort: tunnel ? Number(f.port.value) || 5900 : 0,
    jump: plain ? '' : f.jump.value.trim(),
    identity: plain ? '' : f.identity.value.trim(),
    knownHosts: plain ? '' : f.knownHosts.value.trim(),
    hostKeyAlias: plain ? '' : f.hostKeyAlias.value.trim(),
    storedPassword: protocol === 'vnc' && !f.storedPassword.disabled && f.storedPassword.checked,
    vncPassword: protocol === 'vnc' ? f.vncPassword?.value || '' : '',
    vncUsername: f.vncUsername?.value || '',
    sshPassword: !plain ? f.sshPassword?.value || '' : '',
    storedSSHPassword: !plain && !f.storedSSHPassword.disabled && !!f.storedSSHPassword.checked,
  };
}

// Keep one-time input and rejected credentials local to a connection attempt.
// A later edit must reflect the saved choices even if authentication failed.
export function connectionAttempt(form, saved, rejectedVNCRevision) {
  const profile = profileFromForm(form);
  form.elements.vncPassword.value = '';
  form.elements.sshPassword.value = '';
  if (rejectedVNCRevision === (saved.passwordRef || '')) profile.storedPassword = false;
  return profile;
}

export function desktopEndpoint(profile) {
  if (profile.transport === 'vnc') return `${profile.host} · VNC ${profile.port}`;
  const address = `${profile.user}@${profile.host}`;
  return profile.transport === 'subsystem'
    ? `${address} · SVNC ${profile.port}`
    : `${address} · SSH ${profile.port} → VNC ${profile.vncHost || '127.0.0.1'}:${profile.vncPort}`;
}

export function bindConnectionForm(form, showError) {
  const fields = form.elements;
  form.addEventListener('input', ({ target }) => {
    if (target === fields.identity && form.dataset.identity !== undefined && fields.identity.value.trim() !== form.dataset.identity) {
      fields.storedPassword.checked = false;
      fields.storedSSHPassword.checked = false;
      syncTransport(form);
    }
  });
  form.elements.chooseIdentity.addEventListener('click', async () => {
    try {
      const path = await window.mygo.call('Manager.ChooseIdentity');
      if (path) {
        fields.identity.value = path;
        fields.identity.dispatchEvent(new Event('input', { bubbles: true }));
      }
    } catch (err) {
      showError(localizeBackendMessage(err.message || String(err)));
    }
  });
}
