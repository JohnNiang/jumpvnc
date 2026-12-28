import { readPreference, writePreference } from './preferences.js';

const day = 24 * 60 * 60 * 1000;
const startupDelay = 10_000;

// GitHub's generated notes contain a heading, PR attribution and a changelog
// link. Keep a short plain-text preview and leave the full notes on GitHub.
export function releaseSummary(notes) {
  const lines = [];
  for (let line of notes.split(/\r?\n/)) {
    line = line.trim();
    if (/^(?:## New Contributors|\*\*Full Changelog)/i.test(line)) break;
    if (!line || /^## What's Changed$/i.test(line)) continue;
    line = line.replace(/^#{1,6}\s+/, '').replace(/^[-*]\s+/, '• ')
      .replace(/^• (?:feat|fix|perf|refactor)\(viewer(?:\+server)?\):\s+/i, '• ')
      .replace(/ by @\S+ in https:\/\/github\.com\/jumpserver\/jumpvnc\/pull\/\d+$/, '');
    lines.push(line);
    if (lines.length === 5) break;
  }
  return lines.join('\n');
}

export function watchUpdates(info, check, render, download) {
  let enabled = info.automatic && readPreference('manager.autoUpdate') !== 'false';
  let lastCheck = Number(readPreference('manager.lastUpdateCheck'));
  // With automatic checks off, a cached download must not permanently
  // replace the only way to check for a newer release.
  let release = enabled ? info.available : undefined;
  let timer;
  let busy = false;
  let status = release ? 'available' : '';

  function downloadURL() {
    return !busy && status === 'available' ? release?.downloadURL : '';
  }

  function refresh() {
    render({ enabled, busy, status, release, canDownload: !!downloadURL() });
  }

  function schedule() {
    clearTimeout(timer);
    if (!enabled || busy) return;
    const elapsed = Date.now() - lastCheck;
    const remaining = lastCheck > 0 && elapsed >= 0 && elapsed < day ? day - elapsed : 0;
    timer = setTimeout(() => run(true), Math.max(startupDelay, remaining));
  }

  async function run(background) {
    if (busy || (background && !enabled)) return;
    clearTimeout(timer);
    busy = true;
    if (!background || status === 'latest') {
      if (status === 'preview') release = undefined;
      status = '';
    }
    lastCheck = Date.now();
    writePreference('manager.lastUpdateCheck', String(lastCheck));
    refresh();
    let result;
    try {
      result = await check();
    } catch {
      result = { status: 'failed' };
    }
    busy = false;
    if (!background || enabled) {
      if (result.status === 'failed' || result.status === 'network') {
        if (!background) status = result.status;
      } else {
        status = result.status;
        release = result.release;
        if (info.automatic) writePreference('manager.updateRelease', release ? JSON.stringify(release) : '');
      }
    }
    refresh();
    schedule();
  }

  refresh();
  schedule();
  return {
    refresh,
    manual() {
      if (busy) return;
      const url = downloadURL();
      return url ? download(url) : run(false);
    },
    setEnabled(value) {
      enabled = info.automatic && value;
      writePreference('manager.autoUpdate', String(enabled));
      refresh();
      schedule();
    },
  };
}
