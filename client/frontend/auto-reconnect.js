const attempts = 20;
const delay = 5;
const handshakeTimeout = 12_000;

// Reuse the connected target, including unsaved edits. A host-key approval
// belongs to the original handshake only.
export function reconnectProfile(profile, { connected, fromJumpServer, fromJumpServerFile }) {
  if (!connected || fromJumpServer || fromJumpServerFile) return;
  const { trustHost, trustHostKey, ...target } = profile;
  return target;
}

// A successful dial only creates a local bridge. Keep the same retry budget
// until the remote desktop has actually completed its RFB handshake.
export function autoReconnect({ progress, open, attach, timeout, failed }) {
  let attempt = 0;
  let timer;
  let pending;

  function stop() {
    clearTimeout(timer);
    attempt = 0;
    const dial = pending;
    pending = undefined;
    return dial;
  }

  function schedule(profile) {
    clearTimeout(timer);
    if (attempt === attempts) {
      stop();
      failed('exhausted', { total: attempts });
      return;
    }
    attempt++;
    let seconds = delay;
    function tick() {
      progress({ attempt, total: attempts, seconds });
      if (seconds === 0) {
        dial(profile);
        return;
      }
      seconds--;
      timer = setTimeout(tick, 1000);
    }
    tick();
  }

  async function dial(profile) {
    let request;
    try {
      request = pending = open(profile);
      const connection = await request;
      if (pending !== request) return;
      if (connection.retryable) return schedule(profile);
      if (connection.hostKey || connection.auth) {
        stop();
        failed(connection.hostKey ? 'hostKey' : 'auth');
        return;
      }
      timer = setTimeout(() => timeout(profile), handshakeTimeout);
      attach(profile, connection);
    } catch (error) {
      if (pending !== request) return;
      stop();
      failed('error', error);
    } finally {
      if (pending === request) pending = undefined;
    }
  }

  return { get active() { return attempt > 0; }, schedule, stop };
}
