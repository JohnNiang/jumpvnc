import { t } from './i18n.js';
import { localizeBackendMessage } from './backend-messages.js';

// A successful Windows logon can move the desktop to the console and restart
// the display service. Only the original login request can arm this recovery.
export function windowsLoginTransition(request, now = Date.now) {
  let expires = Infinity;
  const result = request.then(value => {
    expires = value === 'submitted' || value === 'unconfirmed' ? now() + 20_000 : -Infinity;
    return value;
  }, error => {
    expires = -Infinity;
    throw error;
  });
  return { result, mayRecover: failure => now() <= expires && socketClosed(failure) };
}

export function displayProfile(profile, password) {
  const { host, port, user, jump, identity, knownHosts, hostKeyAlias, vncUsername } = profile;
  return { transport: 'subsystem', host, port, user, jump, identity, knownHosts, hostKeyAlias,
    vncUsername, vncPassword: password || '', sshPassword: profile.sshPassword || '', storedSSHPassword: !!profile.storedSSHPassword };
}

export function waitForSignal(operation, signal) {
  if (signal.aborted) return Promise.reject(signal.reason);
  return new Promise((resolve, reject) => {
    const cancel = () => reject(signal.reason);
    signal.addEventListener('abort', cancel, { once: true });
    Promise.resolve(operation).then(resolve, reject).finally(() => signal.removeEventListener('abort', cancel));
  });
}

async function wait(milliseconds, signal) {
  let timer;
  try {
    await waitForSignal(new Promise(resolve => { timer = setTimeout(resolve, milliseconds); }), signal);
  } finally {
    clearTimeout(timer);
  }
}

export class DisplayTransportClosed extends Error {}

function socketClosed(failure) {
  return !failure || /^(?:Connection closed|Unexpected server disconnect)\b/.test(failure);
}

export function desktopDisconnectMessage(connected, clean, reason) {
  if (connected && clean && !reason) return t('viewer.status.desktopClosed');
  if ((connected || reason) && socketClosed(reason)) return t('viewer.status.interrupted');
  return reason || t('viewer.status.retry');
}

export function desktopDisconnectState({ connected, fromJumpServer, fromJumpServerFile, message }) {
  // Direct launches consume a one-time grant. Downloaded files may be reusable.
  if (connected && fromJumpServer && !fromJumpServerFile) {
    return { title: t('viewer.state.sessionEnded'), hint: t('viewer.state.returnToJumpServer'),
      error: '', reconnect: false, edit: false };
  }
  return { title: t('viewer.status.notConnected'), error: message, reconnect: true, edit: !fromJumpServer };
}

// A new console may show a different user. Keep noVNC input disabled and the
// screen hidden in the caller until the authenticated SSH channel confirms it.
export function authorizeRecoveredDesktop(rfb, signal, verify, remaining = 12000) {
  rfb.viewOnly = true;
  return new Promise((resolve, reject) => {
    let settled = false;
    let verifying = false;
    let retry;
    function finish(error) {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      clearTimeout(retry);
      signal.removeEventListener('abort', cancel);
      for (const [event, handler] of Object.entries(handlers)) rfb.removeEventListener(event, handler);
      if (error) reject(error);
      else {
        rfb.viewOnly = false;
        resolve();
      }
    }
    const cancel = () => finish(signal.reason || new Error(t('recovery.cancelled')));
    async function checkAccount() {
      try {
        const active = await verify();
        if (settled) return;
        if (active === true) finish();
        else if (active === false) retry = setTimeout(checkAccount, 500);
        else finish(new Error(t('recovery.noAccountState')));
      } catch (error) {
        finish(new Error(t('recovery.accountCheckFailed', {
          message: localizeBackendMessage(error?.message || String(error)),
        })));
      }
    }
    const handlers = {
      connect() {
        if (verifying) return;
        verifying = true;
        checkAccount();
      },
      securityfailure: () => finish(new Error(t('recovery.vncAuthFailed'))),
      credentialsrequired: () => finish(new Error(t('recovery.vncReauth'))),
      disconnect() {
        if (socketClosed(rfb.failureReason)) finish(new DisplayTransportClosed());
        else finish(new Error(t('recovery.restoreFailed', { reason: rfb.failureReason })));
      },
    };
    const timer = setTimeout(() => finish(verifying
      ? new Error(t('recovery.unlockTimeout')) : new DisplayTransportClosed()), Math.min(12000, remaining));
    for (const [event, handler] of Object.entries(handlers)) rfb.addEventListener(event, handler);
    signal.addEventListener('abort', cancel, { once: true });
    if (signal.aborted) cancel();
  });
}

function retryableDial(error) {
  // Only retry recognizable transport failures. A trust/authentication error
  // can include arbitrary text supplied by the peer and must stay terminal.
  const text = error?.message || String(error);
  if (/host key|fingerprint|authenticat|known_hosts|密码|指纹|主机密钥|hostkey/i.test(text)) return false;
  return /(?:connection refused|connection reset by peer|broken pipe|i\/o timeout|context deadline exceeded|unexpected EOF|: EOF)\s*$/i.test(text);
}

export async function recoverWindowsDisplay({ profile, open, attach, close, signal, delay = wait, now = () => performance.now() }) {
  // SCM waits 5s, 15s, then 60s on later failures within its 24h reset period.
  // Leave 20s after its longest delay for the service and desktop to start.
  const deadline = now() + 80_000;
  let pause = 0;
  while (now() < deadline) {
    await delay(Math.min(pause, deadline - now()), signal);
    if (signal.aborted) throw signal.reason;
    if (now() >= deadline) break;
    pause = Math.min(pause ? pause * 2 : 1000, 8000);
    let connection;
    try {
      connection = await open(profile);
    } catch (error) {
      if (!signal.aborted && retryableDial(error)) continue;
      throw error;
    }
    if (signal.aborted) throw signal.reason;
    if (connection.hostKey) throw new Error(t('recovery.hostKeyChanged'));
    if (connection.auth) throw new Error(t('recovery.reauth'));
    const remaining = deadline - now();
    if (remaining <= 0) break;
    try {
      await attach(connection, remaining);
      return;
    } catch (error) {
      if (!(error instanceof DisplayTransportClosed) || signal.aborted) throw error;
      await close();
    }
  }
  throw new Error(t('recovery.serviceUnavailable'));
}
