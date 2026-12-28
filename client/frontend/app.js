import { bindConnectionForm, syncTransport, setProfile, profileFromForm, connectionAttempt, desktopEndpoint } from './transport.js';
import { missingCredentials, promptCredentials, cancelCredentials, profileToSave } from './auth.js';
import RFB from '@novnc/novnc';
import { encodings } from './node_modules/@novnc/novnc/core/encodings.js';
import { supportsWebCodecsH264Decode } from './node_modules/@novnc/novnc/core/util/browser.js';
import { H264Parser } from './node_modules/@novnc/novnc/core/decoders/h264.js';
import { installH264AccessUnits } from './h264-access-units.js';
import { AdaptiveQuality, applyQuality, formatReceiveRate, NetworkWindow, qualityPreference } from './performance.js';
import { measureRFB } from './rfb-performance.js';
import { nativeRFB } from './native-rfb.js';
import { audioRFB } from './system-audio.js';
import { soundControls } from './sound-controls.js';
import { floatingToolbar, syncSecureAttention } from './floating-toolbar.js';
import { displayControls } from './display-controls.js';
import { unlockControls } from './windows-unlock.js';
import { videoRFB } from './video-rfb.js';
import { backgroundFiles, fileLocationPath, fileLocationInfo, fileActions, bindFileDrop } from './file-location.js';
import { automaticClipboard, cursorPreference, displayPreference, writePreference } from './preferences.js';
import { clipboardSync } from './clipboard.js';
import { desktopDisconnectMessage, desktopDisconnectState } from './windows-recovery.js';
import { fileList } from './file-list.js';
import { fileTransfers } from './file-transfer.js';
import { initializeI18n, t } from './i18n.js';
import { diagnose, renderDiagnosis, renderRows } from './svnc-diagnostics.js';
import { errorText as errorMessage } from './backend-messages.js';
import { autoReconnect, reconnectProfile } from './auto-reconnect.js';

initializeI18n();
installH264AccessUnits(H264Parser);
const MeasuredRFB = measureRFB(nativeRFB(videoRFB(audioRFB(RFB), encodings, supportsWebCodecsH264Decode)));

const $ = (id) => document.getElementById(id);
const call = (method, ...args) => window.mygo.call('Viewer.' + method, ...args);
const form = $('connect-form');
bindConnectionForm(form, showConnectionError);
const filesPanel = $('files-panel');
const list = $('file-list');
const uploadOptions = $('upload-options');
const uploadMenu = $('upload-menu');
const diagnostics = $('session-diagnostics');
const display = displayControls($);
const unlock = unlockControls($, call, () => {
  display.stopPan();
  showPanel(null);
}, (paused, id) => {
  clipboard?.pause(paused);
  if (paused) call('ProtectUnlockClipboard', id).catch(() => {});
});
const toolbar = floatingToolbar($, unlock, display.focus);
const setSoundDesktop = soundControls($('sound-toggle'), $('sound-controls'));
const confirmDisconnect = $('disconnect-confirm');

let client;
let foreground = false;
let foregroundRevision = 0;
window.mygo.on('desktop-foreground', active => {
  if (foreground === active) return;
  foreground = active;
  if (!active) {
    toolbar.close();
    cancelPaste();
  }
  foregroundRevision++;
  client?.setForeground(active);
  unlock.setForeground(active);
});

let connected = false;
const fileService = backgroundFiles(call, showFileService);
let connecting = false;
let disconnecting = false;
let savedProfile;
let connectionTransport;
let fromJumpServer = false;
// A downloaded file supplies its own endpoint and host key. Keep clipboard sharing explicit.
let fromJumpServerFile = false;
const canSyncClipboard = () => !fromJumpServerFile && automaticClipboard();
let rejectedVNCRevision;
let profileReady = false;
let savingConnection = false;
let editingSnapshot;
let directory = '/';
let fileLocation;
let listRequest = 0;
let connectionRevision = 0;
let pendingDrop;
let pendingPaste;
let stopPerformance;
let activePanel = null;
let serverName = '';
let clipboard;
let clipboardTimer;

const reconnect = autoReconnect({
  progress: info => status(info.seconds ? t('viewer.status.reconnectIn', info) : t('viewer.status.reconnecting', info)),
  open: profile => call('Reconnect', profile),
  attach: attachDesktop,
  timeout: profile => disconnect('', '', { profile, timedOut: true }),
  failed(reason, detail) {
    if (reason === 'exhausted') return disconnect(t('viewer.status.reconnectFailed', detail));
    if (reason === 'hostKey') return disconnect(t('viewer.status.hostChanged'));
    if (reason === 'auth') return disconnect(t('viewer.status.reauth'));
    return disconnect(errorMessage(detail));
  },
});

function clipboardStatus(message, failed = false) {
  $('clipboard-status').textContent = message;
  $('clipboard-status').dataset.error = String(failed);
  $('clipboard-toggle').title = t('viewer.clipboard.tooltip', { message });
}

function clipboardError(error) { clipboardStatus(errorMessage(error), true); }

function stopClipboard() {
  clearTimeout(clipboardTimer);
  clipboard?.stop();
  clipboard = undefined;
}

function startClipboard(rfb, id) {
  stopClipboard();
  const sync = clipboard = clipboardSync({
    automatic: canSyncClipboard,
    read: () => call('ReadClipboard', id),
    prepare: (text, copyToLocal) => call('PrepareClipboardText', id, text, copyToLocal),
    send: text => rfb.clipboardPasteFrom(text),
    changed: text => { $('clipboard-text').value = text; },
    report: clipboardStatus,
  });
  rfb.commandAsControl = /Mac|iPhone|iPad/.test(navigator.platform);
  rfb.beforePaste = async plain => {
    const revision = foregroundRevision;
    const current = () => clipboard === sync && foreground && foregroundRevision === revision &&
      connected && !rfb.viewOnly && !document.querySelector('dialog[open]');
    if (!current()) return true;
    if (!plain && !canSyncClipboard()) return false;
    const discard = token => call('CancelClipboardFiles', id, token).catch(() => {});
    try {
      return await sync.paste(includeText => call('PasteClipboard', id, includeText, plain), current, selection => {
        if (transfers.busy || !fileService.ready) {
          discard(selection.id);
          throw new Error(t('viewer.files.pasteBusy'));
        }
        previewPaste(id, selection);
      }, discard);
    } catch (error) {
      if (current()) {
        if (fileService.available && !fileService.ready) showPanel('files');
        else window.alert(errorMessage(error));
      }
      return true;
    }
  };
  rfb.onClipboardError = clipboardError;
  async function tick() {
    if (clipboard !== sync) return;
    try { await sync.sync(); } catch (error) { if (clipboard === sync) clipboardError(error); }
    if (clipboard === sync) clipboardTimer = setTimeout(tick, 250);
  }
  syncClipboardMode();
  tick();
}

function syncClipboardMode() {
  const enabled = canSyncClipboard();
  const description = $('clipboard-description');
  description.dataset.i18n = enabled ? 'viewer.clipboard.description' : 'viewer.clipboard.manualDescription';
  description.textContent = t(description.dataset.i18n);
  if (clipboard) clipboardStatus(enabled ? t('viewer.clipboard.autoSync') : t('viewer.clipboard.manual'));
}

function showPanel(name) {
  if (name !== 'files') cancelPaste();
  if (!name && filesPanel.contains(document.activeElement)) display.focus();
  activePanel = name;
  showUploadMenu(null);
  filesPanel.hidden = name !== 'files';
  syncTabFiles();
  if (name === 'files' && !list.hasAttribute('aria-busy')) readDirectory(directory);
}

let qualityKey = '';
let adaptiveQuality = new AdaptiveQuality();

function showVideoTarget(sample) {
  const target = sample?.videoTarget;
  const textMode = $('quality-profile').value === 'sharp';
  $('frame-rate-row').hidden = textMode;
  $('frame-rate').options[3].disabled = Boolean(target && target.maxFps < 60);
  let note = '';
  if (textMode) note = t('viewer.settings.qualitySharpNote');
  else if (!supportsWebCodecsH264Decode) note = t('viewer.settings.qualityVideoFallback');
  else if (target) note = t('viewer.settings.videoTarget', target);
  else if (sample?.lastEncoding) note = t('viewer.settings.targetUnavailable');
  $('quality-settings').textContent = note;
  $('quality-settings').hidden = !note;
  $('diag-video-target').parentElement.hidden = !target;
  $('info-target').parentElement.hidden = !target;
  $('info-target').textContent = $('diag-video-target').textContent = target ? target.mbps + ' Mbps · ' + target.fps + ' fps' : '—';
}

function selectQuality(save = false) {
  const select = $('quality-profile');
  const pref = qualityPreference(select.value, $('frame-rate').value);
  adaptiveQuality = new AdaptiveQuality();
  if (client) applyQuality(client, pref.name, pref.fps);
  showVideoTarget(null);
  toolbar.refresh();
  if (save && qualityKey) {
    try { localStorage.setItem(qualityKey, JSON.stringify(pref)); } catch { /* Session preference still applies. */ }
  }
}

function loadQuality(id) {
  if (!id || qualityKey === 'sshvnc.quality.' + id) return;
  qualityKey = 'sshvnc.quality.' + id;
  const pref = displayPreference(id);
  $('quality-profile').value = pref.name;
  $('frame-rate').value = String(pref.fps);
  selectQuality();
}

function publishTabSignal(online, signal) {
  window.mygo.call('Manager.SetTabSignal', online, signal).catch(console.error);
}

function resetPerformance() {
  if (diagnostics.open) diagnostics.close();
  publishTabSignal(false, 0);
  stopPerformance?.();
  stopPerformance = undefined;
  showVideoTarget(null);
  for (const element of document.querySelectorAll('[data-metric]')) element.textContent = '—';
  $('connection-overlay').hidden = true;
  $('overlay-rate-unit').textContent = '';
}

function signalLevel(millis) {
  return millis === null ? 0 : millis <= 30 ? 4 : millis <= 80 ? 3 : millis <= 150 ? 2 : 1;
}

function diagnosticValue(value) {
  const labels = {
    'Not reported': 'viewer.diagnostics.unknown', Unavailable: 'viewer.diagnostics.unavailable',
    Inactive: 'viewer.diagnostics.inactive', Hardware: 'viewer.diagnostics.hardware', Software: 'viewer.diagnostics.software',
  };
  return labels[value] ? t(labels[value]) : value;
}

function startPerformance(rfb, id, transport) {
  stopPerformance?.();
  const network = new NetworkWindow();
  const overlay = $('connection-overlay');
  $('diag-rtt').parentElement.hidden = transport === 'vnc';
  $('diag-transport').textContent = { subsystem: 'SVNC · SSH over TCP', forward: 'VNC · SSH tunnel', vnc: 'VNC · TCP' }[transport];
  let stopped = false;
  let lastSignal = 0;
  publishTabSignal(true, lastSignal);
  let timer;
  stopPerformance = () => { stopped = true; clearTimeout(timer); };
  const active = () => !stopped && client === rfb && connected;
  let lastRevision = foregroundRevision;
  const millis = (value) => value === null ? '—' : value.toFixed(2) + ' ms';
  async function tick() {
    if (!active()) return;
    // Only feed complete foreground sampling windows into adaptive quality.
    const canAdapt = foreground && lastRevision === foregroundRevision;
    lastRevision = foregroundRevision;
    const sample = rfb.performanceSnapshot();
    if (sample) {
      $('diag-encoding').textContent = sample.encodings.length
        ? sample.encodings.map(([name, count]) => name + ' · ' + t('viewer.diagnostics.rects', { count })).join(' · ')
        : sample.lastEncoding ? sample.lastEncoding + ' · ' + t('viewer.diagnostics.idle') : '—';
      $('diag-decode').textContent = millis(sample.decodeMillis);
      $('diag-capture').textContent = diagnosticValue(sample.captureMethod);
      $('diag-encoder').textContent = diagnosticValue(sample.encoderMode);
      showVideoTarget(sample);
      $('diag-paint').textContent = millis(sample.paintMillis);
      $('diag-wait').textContent = millis(sample.waitMillis);
      $('diag-queue').textContent = sample.queue + ' · ' + t('viewer.diagnostics.peak', { count: sample.peakQueue });
      $('diag-backlog').textContent = formatSize(sample.receiveBacklog);
      $('diag-cursor').textContent = rfb.cursorPresentation === 'hidden' ? t('viewer.diagnostics.hidden')
        : rfb.cursorMode === 'remote' || (rfb.cursorMode === 'auto' && rfb.cursorPresentation === 'embedded') ? t('viewer.diagnostics.remote')
        : !sample.cursorShapeUpdates ? t('viewer.diagnostics.unknown')
        : sample.cursorWidth && sample.cursorHeight
          ? t('viewer.diagnostics.local') + ` · ${sample.cursorWidth} × ${sample.cursorHeight}` : t('viewer.diagnostics.hidden');
    }
    let duration = '—';
    let receiveMbps = null;
    let rtt = '—';
    let rttMillis = null;
    try {
      const snapshot = await call('Performance', id);
      if (!active() || snapshot.id !== id) return;
      const elapsed = Math.floor(snapshot.elapsedSeconds);
      duration = [Math.floor(elapsed / 3600), Math.floor(elapsed / 60) % 60, elapsed % 60]
        .map(value => String(value).padStart(2, '0')).join(':');
      const rate = network.sample(snapshot);
      receiveMbps = rate?.receiveMbps ?? null;
      if (snapshot.rttMillis !== null) rtt = snapshot.rttMillis.toFixed(1);
      rttMillis = snapshot.rttMillis;
      $('diag-received').textContent = formatSize(snapshot.receivedBytes);
    } catch {
      if (active()) {
        $('diag-received').textContent = '—';
      }
    } finally {
      if (active()) {
        const name = $('quality-profile').value, fps = Number($('frame-rate').value);
        if (canAdapt && lastRevision === foregroundRevision && sample && name !== 'sharp' && (name === 'auto' || !fps) &&
            adaptiveQuality.update(sample, rttMillis, receiveMbps, rfb.videoMbps, rfb.videoFps)) {
          applyQuality(rfb, name, fps, adaptiveQuality.tier);
        }
        const { value, unit } = formatReceiveRate(receiveMbps);
        const throughput = unit ? `${value} ${unit}` : value;
        $('diag-receive').textContent = throughput;
        $('diag-rtt').textContent = rttMillis === null ? '—' : rtt + ' ms';
        $('diag-duration').textContent = $('overlay-duration').textContent = duration;
        const signal = signalLevel(rttMillis);
        if (signal !== lastSignal) {
          lastSignal = signal;
          publishTabSignal(true, signal);
        }
        const updates = sample ? sample.updatesPerSecond.toFixed(1) : '—';
        $('overlay-updates').textContent = updates;
        $('diag-updates').textContent = sample ? t('viewer.diagnostics.updateUnit', { count: updates }) : '—';
        $('overlay-receive').textContent = value;
        $('overlay-rate-unit').textContent = unit ? unit + ' ' : '';
        $('overlay-rtt').textContent = rtt;
        $('info-resolution').textContent = $('diag-resolution').textContent = $('overlay-resolution').textContent = sample?.width && sample.height ? sample.width + '×' + sample.height : '—';
        overlay.hidden = !$('overlay-enabled').checked;
        timer = setTimeout(tick, 1000);
      }
    }
  }
  tick();
}

function status(message) {
  $('connection-status').textContent = message;
  $('state-title').textContent = message;
}

function diagnosticMessage(id, value) {
  const diagnosis = diagnose(connectionTransport, value);
  renderDiagnosis($(id + '-details'), diagnosis, text => call('CopyDiagnostics', text));
  return diagnosis?.message || value;
}

const diagnosisToggle = $('state-diagnosis-toggle');
const diagnosisDetails = $('state-error-details');
const diagnosisCopy = $('state-diagnosis-copy');
let connectionDiagnosis;

function expandDiagnosis(expanded) {
  diagnosisToggle.setAttribute('aria-expanded', String(expanded));
  diagnosisDetails.hidden = !expanded;
}

diagnosisToggle.addEventListener('click', () => expandDiagnosis(diagnosisDetails.hidden));
diagnosisCopy.addEventListener('click', async () => {
  const current = connectionDiagnosis;
  if (!current) return;
  try {
    await call('CopyDiagnostics', current.text);
    if (current !== connectionDiagnosis) return;
    diagnosisCopy.querySelector('span').textContent = t('svnc.Copied');
    diagnosisDetails.querySelector('p').hidden = true;
  } catch {
    if (current === connectionDiagnosis) diagnosisDetails.querySelector('p').hidden = false;
  }
});

let confirmationTimer;
let screenOnly = false;

function stopConfirmation() {
  clearInterval(confirmationTimer);
  confirmationTimer = undefined;
  $('confirmation-countdown').hidden = $('cancel-confirmation').hidden = true;
}

window.mygo.on('svnc-confirmation', value => {
  if (!connecting || disconnecting || connectionTransport !== 'subsystem') return;
  stopConfirmation();
  if (value === 'control' || value === 'view') {
    screenOnly = value === 'view';
    status(t('viewer.status.connectingDesktop'));
    return;
  }
  if (!['15', '30', '60'].includes(value)) return;
  const until = Date.now() + Number(value) * 1000;
  const update = () => {
    const seconds = Math.max(0, Math.ceil((until - Date.now()) / 1000));
    $('confirmation-countdown').textContent = t('svnc.Countdown', { seconds });
  };
  status(t('svnc.Waiting'));
  update();
  confirmationTimer = setInterval(update, 500);
  $('confirmation-countdown').hidden = $('cancel-confirmation').hidden = false;
  $('cancel-reconnect').hidden = true;
});
$('cancel-confirmation').addEventListener('click', () => disconnect());

function showConnectionError(message, detail = '') {
  connectionDiagnosis = diagnose(connectionTransport, message);
  $('connection-view').classList.toggle('svnc-error', !!connectionDiagnosis);
  diagnosisToggle.hidden = !connectionDiagnosis;
  expandDiagnosis(false);
  renderRows(diagnosisDetails.querySelector('dl'), connectionDiagnosis);
  diagnosisCopy.querySelector('span').textContent = t('svnc.CopyShort');
  diagnosisDetails.querySelector('p').hidden = true;
  if (connectionDiagnosis) status(connectionDiagnosis.title);
  $('connect-error').title = $('state-error').title = detail;
  $('connect-error').textContent = connectionDiagnosis?.message || message;
  $('connect-error').hidden = !message;
  $('state-error').textContent = connectionDiagnosis?.hint ?? message;
  $('state-error').hidden = !$('state-error').textContent;
}

function syncTabFiles() {
  const button = $('files-toggle');
  button.hidden = !connected || !fileService.available;
  button.setAttribute('aria-expanded', String(activePanel === 'files'));
  button.classList.toggle('transferring', transfers.busy);
  window.mygo.call('Manager.SetTabFiles', connected && fileService.available, activePanel === 'files', transfers.busy).catch(console.error);
}

function syncControls() {
  $('connect').disabled = !profileReady || savingConnection || connecting || connected || disconnecting;
  $('connect').textContent = connecting ? t('common.connecting') : t('common.connect');
  $('state-actions').hidden = !profileReady || savingConnection || connecting || connected || disconnecting;
  $('cancel-reconnect').hidden = !reconnect.active || !!confirmationTimer;
  $('cancel-reconnect').disabled = disconnecting;
  $('disconnect').hidden = !connected && !connecting;
  $('disconnect').disabled = disconnecting;
  $('refresh').disabled = !connected || !fileService.ready;
  syncFileActions();
  syncTabFiles();
  $('clipboard-toggle').disabled = !connected || screenOnly;
  toolbar.setConnected(connected);
}

function syncFileActions() {
  const count = files.selected.length;
  const ready = files.ready || fileLocation?.permissions?.list === false;
  // The proxy advertises permissions before it knows whether the asset accepts SFTP.
  $('file-access').hidden = !ready || !fileLocation?.permissions;
  const actions = fileActions(fileLocation, connected && fileService.ready && ready && !transfers.busy, count);
  $('paste-confirm').disabled = !pendingPaste || !actions.upload;
  $('upload').disabled = !!pendingPaste || !actions.upload;
  uploadOptions.disabled = $('upload').disabled;
  if ($('upload').disabled) showUploadMenu(null);
  $('download').disabled = !!pendingPaste || !actions.download;
  $('download-label').textContent = count ? t('viewer.files.downloadCount', { count }) : t('viewer.files.download');
  $('mkdir').disabled = !actions.upload;
  $('drop-target').hidden = !!pendingPaste || !actions.upload;
}

function showFileService(state, location) {
  if (state === 'denied') {
    listRequest++;
    list.removeAttribute('aria-busy');
    files.reset('');
    cancelPaste();
  }
  const service = $('file-service');
  const noList = location?.permissions?.list === false;
  const blocked = noList && !location.permissions.upload;
  service.hidden = fileService.ready && !blocked;
  service.classList.toggle('loading', state === 'loading');
  $('file-service-advice').hidden = state !== 'denied' && !blocked;
  $('refresh').hidden = !fileService.ready || noList;
  $('download').hidden = noList;
  $('mkdir').hidden = noList;
  filesPanel.querySelector('.list-head').hidden = noList;
  $('file-search-bar').hidden = noList;
  list.hidden = noList;
  $('retry-files').hidden = state !== 'failed' && state !== 'timeout';
  if (!fileService.ready || blocked) {
    const messages = {
      loading: t('viewer.files.loadingService'),
      denied: t('viewer.files.serviceDenied'),
      timeout: t('viewer.files.serviceTimeout'),
      failed: t('viewer.files.serviceFailed'),
    };
    const code = blocked || state === 'denied' ? 'SVNC-4001' : 'SVNC-4002';
    const value = connectionTransport === 'subsystem' && state !== 'loading'
      ? code : blocked ? messages.denied : messages[state];
    $('file-service-message').textContent = diagnosticMessage('file-service-message', value);
  }
  fileLocation = location;
  updateFileLocation();
  syncControls();
  if (fileService.ready && activePanel === 'files') readDirectory(directory);
}

$('retry-files').addEventListener('click', fileService.retry);

function showFilesOffline() {
  directory = '/';
  listRequest++;
  $('breadcrumbs').textContent = '/';
  fileLocation = undefined;
  $('file-location').hidden = true;
  list.removeAttribute('aria-busy');
  files.reset(t('viewer.files.offline'));
  syncControls();
}

function applySavedServer(server) {
  fromJumpServer = !!server.fromJumpServer;
  fromJumpServerFile = !!server.fromJumpServerFile;
  loadQuality(server.id);
  savedProfile = server.profile;
  serverName = server.name;
  document.title = serverName + ' · JumpVNC';
  setProfile(form, server.profile);
  $('state-endpoint').textContent = fromJumpServer ? serverName : desktopEndpoint(server.profile);
}

async function saveProfile(profile, values) {
  const server = await call('SaveProfile', values ? profileToSave(profile, values, savedProfile) : profile);
  applySavedServer(server);
}

function showConnectionForm() {
  $('connect-error').hidden = true;
  editingSnapshot = profileFromForm(form);
  syncControls();
  $('connection-dialog').showModal();
}

function cancelConnectionForm() {
  if (editingSnapshot) setProfile(form, editingSnapshot);
  editingSnapshot = undefined;
  $('connection-dialog').close();
}

function promptDesktopCredentials(profile, fields, message = '') {
  const rejected = savedProfile.storedPassword && rejectedVNCRevision === (savedProfile.passwordRef || '');
  if (!message && fields.includes('vncPassword') && rejected) message = t('viewer.status.previousAuthFailed');
  return promptCredentials(profile, fields, diagnosticMessage('credentials-message', message), fromJumpServer || fromJumpServerFile ? null : saveProfile);
}

async function connect({ reloadSaved = false } = {}) {
  if ((!profileReady && !reloadSaved) || savingConnection || connecting || connected || disconnecting) return;
  const revision = connectionRevision;
  connecting = true;
  syncControls();
  showConnectionError('');
  let profile;
  try {
    if (reloadSaved) {
      status(t('viewer.status.readingConnection'));
      const server = await call('Defaults');
      if (revision !== connectionRevision || !connecting) return;
      applySavedServer(server);
      profileReady = true;
    }
    if (!form.checkValidity()) {
      connecting = false;
      syncControls();
      status(t('viewer.status.needsInfo'));
      if (!$('connection-dialog').open) showConnectionForm();
      form.reportValidity();
      return;
    }
    if ($('connection-dialog').open) {
      editingSnapshot = undefined;
      $('connection-dialog').close();
    }
    profile = connectionAttempt(form, savedProfile, rejectedVNCRevision);
    // A one-time connection can use a different protocol than the saved profile.
    connectionTransport = profile.transport;
    $('state-endpoint').textContent = fromJumpServer ? serverName : desktopEndpoint(profile);
    showPanel(null);
    status(profile.transport === 'subsystem' ? t('viewer.status.connectingSvnc') : t('viewer.status.connectingVnc'));
    const missing = fromJumpServer ? [] : missingCredentials(profile);
    if (missing.length) {
      if (!await promptDesktopCredentials(profile, missing)) { await disconnect(); return; }
    }
    let connection;
    const confirmedHosts = new Set();
    while (connecting && !disconnecting) {
      connection = await call('Connect', profile);
      if (disconnecting || !connecting || revision !== connectionRevision) return;
      if (connection.auth) {
        if (!await promptDesktopCredentials(profile, connection.auth.fields, connection.auth.message)) { await disconnect(); return; }
        continue;
      }
      if (!connection.hostKey) break;
      const identity = connection.hostKey;
      if (confirmedHosts.has(identity.host)) throw new Error(t('viewer.status.hostChanged'));
      $('host-key-host').textContent = identity.host;
      $('host-key-fingerprint').textContent = `${identity.algorithm} · ${identity.fingerprint}`;
      const dialog = $('host-key-dialog');
      dialog.returnValue = '';
      const accepted = new Promise(resolve => dialog.addEventListener('close', () => resolve(dialog.returnValue === 'trust'), { once: true }));
      dialog.showModal();
      if (!await accepted || disconnecting || !connecting) {
        if (connecting) await disconnect();
        return;
      }
      profile.trustHostKey = identity.fingerprint;
      profile.trustHost = identity.host;
      confirmedHosts.add(identity.host);
    }
    if (disconnecting || !connecting || revision !== connectionRevision) return;
    attachDesktop(profile, connection);
  } catch (err) {
    if (revision === connectionRevision && !disconnecting && connecting) await disconnect(errorMessage(err));
  }
}

function attachDesktop(profile, connection) {
  const screen = $('vnc-screen');
  screen.hidden = false;
  if (!reconnect.active) status(t('viewer.status.connectingDesktop'));
  const rfb = new MeasuredRFB(screen, connection.url, {
    shared: true,
    credentials: connection.password ? { username: profile.vncUsername, password: connection.password } : {},
  });
  client = rfb;
  rfb.setForeground(foreground);
  const current = () => client === rfb;
  let desktopName = '';
  const updateEndpoint = () => {
    if (client !== rfb) return;
    const endpoint = fromJumpServer ? serverName : desktopEndpoint(profile);
    const host = profile.transport === 'forward' ? profile.vncHost || '127.0.0.1' : profile.host;
    const port = profile.transport === 'forward' ? profile.vncPort : profile.port;
    $('diag-endpoint').textContent = `${host.includes(':') && !host.startsWith('[') ? '[' + host + ']' : host}:${port}`;
    $('connection-endpoint').textContent = `${profile.jump ? profile.jump + ' → ' : ''}${endpoint}`;
    $('connection-backend').textContent = desktopName || t('viewer.status.awaitingDesktopName');
    if (connected) syncSecureAttention($('send-secure-attention'), desktopName, screenOnly);
  };
  rfb.addEventListener('desktopname', ({ detail }) => {
    desktopName = detail.name;
    updateEndpoint();
  });
  rfb.cursorMode = $('cursor-mode').value;
  adaptiveQuality = new AdaptiveQuality();
  applyQuality(rfb, $('quality-profile').value, $('frame-rate').value);
  rfb.scaleViewport = true;
  rfb.addEventListener('clipboard', ({ detail }) => {
    if (!current() || !connected || screenOnly) return;
    if (clipboard) clipboard.receive(detail.text).catch(clipboardError);
    else $('clipboard-text').value = detail.text;
  });
  rfb.addEventListener('clipboardcapabilities', () => {
    if (current() && connected) clipboard?.sync(true).catch(clipboardError);
  });
  const showDesktop = () => {
    if (!current()) return;
    const reconnecting = reconnect.active;
    reconnect.stop();
    stopConfirmation();
    screenOnly = screenOnly || !!connection.viewOnly;
    rfb.viewOnly = screenOnly;
    $('view-only-indicator').hidden = !screenOnly;
    screen.hidden = false;
    connecting = false;
    connected = true;
    updateEndpoint();
    $('connection-view').hidden = true;
    display.attach(rfb);
    status(t(screenOnly ? 'svnc.ViewOnly' : 'viewer.status.connected'));
    display.focus();
    if (connection.files && !screenOnly) fileService.connect(connection.id);
    else syncControls();
    const previous = savedProfile;
    if (profile.identity && profile.identity !== previous.identity) {
      const { host, port, user, transport, jump, identity, knownHosts, hostKeyAlias, vncHost, vncPort, vncUsername } = profile;
      call('RememberIdentity', { host, port, user, transport, jump, identity, knownHosts, hostKeyAlias, vncHost, vncPort, vncUsername,
        passwordRef: previous.passwordRef }, previous.identity || '')
        .then(updated => {
          if (updated && savedProfile === previous && current()) applySavedServer({ name: serverName, profile: updated });
        })
        .catch(err => window.alert(t('viewer.status.identitySaveFailed', { message: errorMessage(err) })));
    }
    startPerformance(rfb, connection.id, profile.transport);
    if (screenOnly) {
      $('connection-endpoint').textContent += ' · ' + t('svnc.ViewOnly');
      return;
    }
    startClipboard(rfb, connection.id);
    setSoundDesktop(rfb);
    unlock.connect(connection.id, { transport: profile.transport, fromJumpServer, fromJumpServerFile, reconnecting });
  };
  rfb.addEventListener('securityfailure', () => {
    if (!current()) return;
    if (savedProfile.storedPassword) rejectedVNCRevision = savedProfile.passwordRef || '';
    disconnect(profile.transport === 'subsystem' ? 'SVNC-3003' : t('viewer.status.vncAuthFailed'));
  });
  rfb.addEventListener('credentialsrequired', async ({ detail }) => {
    if (!current()) return;
    if (profile.transport === 'subsystem' && connection.password && detail.types.every(type => type === 'password')) {
      rfb.sendCredentials({ password: connection.password });
      return;
    }
    if (reconnect.active) return disconnect(t('viewer.status.reauth'));
    const fields = detail.types.map(type => ({ username: 'vncUsername', password: 'vncPassword' })[type]).filter(Boolean);
    if (!fields.length) { await disconnect(t('viewer.status.unsupportedAuth')); return; }
    const accepted = await promptDesktopCredentials(profile, fields);
    if (client !== rfb) return;
    if (!accepted) { await disconnect(); return; }
    const credentials = {};
    if (fields.includes('vncUsername')) credentials.username = profile.vncUsername;
    if (fields.includes('vncPassword')) credentials.password = profile.vncPassword;
    rfb.sendCredentials(credentials);
  });
  rfb.addEventListener('disconnect', (event) => {
    if (!current()) return;
    const target = reconnect.active ? profile : reconnectProfile(profile, { connected, fromJumpServer, fromJumpServerFile });
    if (!connected && profile.transport === 'subsystem') {
      disconnect('SVNC-0000', '', { profile: target });
      return;
    }
    disconnect(desktopDisconnectMessage(connected, event.detail.clean, rfb.failureReason), rfb.failureReason, { profile: target });
  });
  rfb.addEventListener('connect', showDesktop, { once: true });
}

function resetDesktop(message = '', detail = '') {
  stopConfirmation();
  screenOnly = false;
  $('view-only-indicator').hidden = true;
  toolbar.setConnected(false);
  syncSecureAttention($('send-secure-attention'));
  if (confirmDisconnect.open) confirmDisconnect.close('cancel');
  unlock.reset();
  display.attach(null);
  const state = desktopDisconnectState({ connected, fromJumpServer, fromJumpServerFile, message });
  setSoundDesktop(undefined);
  connecting = false;
  connected = false;
  fileService.reset();
  transfers.reset();
  showPanel(null);
  resetPerformance();
  stopClipboard();
  pendingDrop = undefined;
  cancelCredentials();
  if ($('host-key-dialog').open) $('host-key-dialog').close();
  if ($('drop-dialog').open) $('drop-dialog').close();
  if ($('clipboard-dialog').open) $('clipboard-dialog').close();
  $('clipboard-text').value = '';
  const rfb = client;
  client = undefined;
  rfb?.disconnect();
  $('vnc-screen').hidden = true;
  $('vnc-screen').replaceChildren();
  $('connection-view').hidden = false;
  $('connection-endpoint').textContent = t('viewer.settings.notConnected');
  $('connection-backend').textContent = '';
  status(state.title);
  if (state.hint) $('state-endpoint').textContent = state.hint;
  $('reconnect').hidden = !state.reconnect;
  $('edit-connection').hidden = !state.edit;
  $('close-tab').hidden = state.reconnect;
  showFilesOffline();
  showConnectionError(state.error, detail);
}

async function disconnect(message = '', detail = '', { profile, timedOut, manual } = {}) {
  if (disconnecting) return;
  disconnecting = true;
  connectionRevision++;
  const pending = profile ? undefined : reconnect.stop();
  if (manual && connected) {
    $('disconnect').disabled = true;
    if (!await unlock.beforeDisconnect()) message = t('viewer.unlock.lockUnconfirmed');
  }
  resetDesktop(message, detail);
  let retry = false;
  try {
    // A cancelled dial can still finish in Go. Close its bridge before
    // enabling manual connections, even if it has not attached to noVNC.
    const close = call('Disconnect');
    if (pending) await Promise.allSettled([pending, close]);
    const networkLost = await close;
    retry = profile && (networkLost || timedOut);
  } catch (err) {
    showConnectionError(errorMessage(err));
  } finally {
    disconnecting = false;
    if (retry) {
      connecting = true;
      showConnectionError('');
      reconnect.schedule(profile);
    } else {
      connectionTransport = undefined;
      reconnect.stop();
    }
    syncControls();
  }
}

function formatSize(bytes) {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 ** 2) return (bytes / 1024).toFixed(1) + ' KB';
  if (bytes < 1024 ** 3) return (bytes / 1024 ** 2).toFixed(1) + ' MB';
  return (bytes / 1024 ** 3).toFixed(1) + ' GB';
}

function join(directory, name) {
  return (directory === '/' ? '' : directory) + '/' + name;
}

function updateFileLocation() {
  $('file-location').hidden = !fileService.ready;
  const noList = fileLocation?.permissions?.list === false;
  $('breadcrumbs').hidden = directory === '/' || noList;
  const { access, label, note, limit } = fileLocationInfo(fileLocation, !!pendingPaste);
  $('file-location').dataset.access = access;
  $('file-access-label').textContent = label;
  $('file-location').title = noList ? '' : note;
  $('file-location-path').textContent = fileLocationPath(fileLocation, directory) ||
    (pendingPaste ? directory : t('viewer.files.serverPath'));
  $('paste-limit').textContent = limit ? t('viewer.files.uploadLimit') + ' ' + limit : '';
  $('file-upload-limit').hidden = !limit;
  $('file-upload-size').textContent = limit;
  $('file-location-note').hidden = !noList;
  $('file-location-note').textContent = noList ? note : '';
}

function renderBreadcrumbs() {
  const crumbs = $('breadcrumbs');
  crumbs.replaceChildren();
  let prefix = '';
  const names = directory.split('/').filter(Boolean);
  for (const [index, name] of [fileLocation?.home ? t('viewer.files.home') : t('viewer.files.folderLabel'), ...names].entries()) {
    if (index > 0) {
      prefix += '/' + name;
      crumbs.append(' / ');
    }
    const target = prefix || '/';
    const crumb = document.createElement('button');
    crumb.type = 'button';
    crumb.textContent = name;
    crumb.title = target;
    if (index === names.length) crumb.setAttribute('aria-current', 'location');
    crumb.addEventListener('click', () => readDirectory(target));
    crumbs.append(crumb);
  }
  crumbs.scrollLeft = crumbs.scrollWidth;
}

// WebKit can activate a file checkbox on right-click when the native menu is suppressed.
filesPanel.addEventListener('auxclick', event => event.preventDefault());

const files = fileList($, {
  open: name => readDirectory(join(directory, name)),
  download, formatSize, changed: syncFileActions,
});

async function readDirectory(target) {
  if (!connected || !fileService.ready || fileLocation?.permissions?.list === false) return;
  const request = ++listRequest;
  const changedDirectory = directory !== target;
  directory = target;
  updateFileLocation();
  renderBreadcrumbs();
  list.setAttribute('aria-busy', 'true');
  files.reset(t('viewer.files.reading'), changedDirectory);
  syncFileActions();
  try {
    const entries = await fileService.request('List', target);
    if (request === listRequest) files.show(entries, !pendingPaste && fileLocation?.permissions?.download !== false);
  } catch (err) {
    if (request === listRequest) files.reset(errorMessage(err), false);
  } finally {
    if (request === listRequest) list.removeAttribute('aria-busy');
  }
}

const transfers = fileTransfers($, fileService.request, formatSize, syncControls, target => {
  if (connected && directory === target) readDirectory(target);
});
window.mygo.on('transfer-progress', transfers.progress);

function download(names) {
  if (pendingPaste || !connected || !fileService.ready || !names.length || fileLocation?.permissions?.download === false) return;
  transfers.start('Download', [names.map(name => join(directory, name))], directory);
}

function previewPaste(id, selection) {
  pendingPaste = { id, token: selection.id };
  $('paste-count').textContent = t('viewer.files.pasteCount', { count: selection.names.length });
  const names = document.createDocumentFragment();
  for (const name of selection.names) {
    const item = document.createElement('li');
    item.textContent = name;
    names.append(item);
  }
  $('paste-files').replaceChildren(names);
  $('paste-preview').hidden = false;
  filesPanel.classList.add('pasting');
  showPanel('files');
  updateFileLocation();
  syncFileActions();
  $('paste-cancel').focus();
}

function closePaste() {
  pendingPaste = undefined;
  $('paste-preview').hidden = true;
  $('paste-files').replaceChildren();
  filesPanel.classList.remove('pasting');
  files.allowDownload(fileLocation?.permissions?.download !== false);
  updateFileLocation();
  syncFileActions();
}

function cancelPaste() {
  if (!pendingPaste) return;
  call('CancelClipboardFiles', pendingPaste.id, pendingPaste.token).catch(() => {});
  closePaste();
}

$('paste-cancel').addEventListener('click', () => {
  cancelPaste();
  display.focus();
});
$('paste-confirm').addEventListener('click', () => {
  if (!pendingPaste || !foreground || $('paste-confirm').disabled) return;
  const { id, token } = pendingPaste;
  closePaste();
  transfers.start('UploadClipboard', [id, token, directory], directory);
  display.focus();
});
// On the desktop, noVNC owns key events. When browsing remote folders, a
// local input (notably Search) must still handle its own text paste.
filesPanel.addEventListener('keydown', event => {
  if (event.isComposing || event.repeat || event.code !== 'KeyV' || event.altKey || event.shiftKey ||
      !(event.ctrlKey || (client?.commandAsControl && event.metaKey)) ||
      event.target.matches('input, textarea, [contenteditable]')) return;
  event.preventDefault();
  client?.beforePaste?.(true);
});

bindFileDrop(filesPanel, () => {
  if (!filesPanel.hidden && !$('upload').disabled && !$('drop-dialog').open) return directory;
}, (paths, target) => {
  pendingDrop = { paths, target };
  $('drop-destination').textContent = t('viewer.files.dropDestination', {
    path: fileLocationPath(fileLocation, directory) || directory,
  });
  $('drop-files').replaceChildren(...paths.map((file) => {
    const item = document.createElement('li');
    item.textContent = file.split(/[\\/]/).filter(Boolean).pop() || file;
    return item;
  }));
  $('drop-dialog').returnValue = '';
  $('drop-dialog').showModal();
});

$('drop-dialog').addEventListener('close', () => {
  const drop = pendingDrop;
  pendingDrop = undefined;
  if (!drop || $('upload').disabled || $('drop-dialog').returnValue !== 'upload') return;
  transfers.start('UploadDrop', [drop.paths, drop.target], drop.target);
});

form.addEventListener('submit', event => {
  event.preventDefault();
  connect();
});
$('clipboard-toggle').addEventListener('click', () => {
  clipboard?.sync().catch(clipboardError);
  $('clipboard-dialog').showModal();
});
$('clipboard-send').addEventListener('click', () => {
  if (connected) clipboard?.send($('clipboard-text').value).catch(clipboardError);
});
$('clipboard-copy').addEventListener('click', () => {
  if (connected) clipboard?.receive($('clipboard-text').value, true).catch(clipboardError);
});
window.addEventListener('focus', () => clipboard?.sync().catch(clipboardError));
$('clipboard-dialog').addEventListener('close', display.focus);
$('overlay-enabled').addEventListener('change', event => {
  const enabled = event.target.checked;
  $('connection-overlay').hidden = !connected || !enabled;
  try { localStorage.setItem('sshvnc.overlay', String(enabled)); } catch { /* Session preference still applies. */ }
});
for (const field of ['quality-profile', 'frame-rate']) $(field).addEventListener('change', () => selectQuality(true));
$('cursor-mode').addEventListener('change', event => {
  const mode = event.target.value;
  if (client) client.cursorMode = mode;
  writePreference('cursorMode', mode);
  toolbar.refresh();
});
window.addEventListener('storage', event => {
  if (event.key === 'sshvnc.autoClipboard') syncClipboardMode();
  if (event.key === 'sshvnc.cursorMode') {
    $('cursor-mode').value = cursorPreference();
    if (client) client.cursorMode = $('cursor-mode').value;
    toolbar.refresh();
  }
});
function toggleFilePanel() {
  if (!connected || !fileService.available) return;
  showPanel(activePanel === 'files' ? null : 'files');
  display.focus();
}
$('files-toggle').addEventListener('click', toggleFilePanel);
window.mygo.on('toggle-file-transfer', () => {
  if (!foreground) return;
  toolbar.close();
  if (diagnostics.open) diagnostics.close();
  // The inline security pane closes asynchronously with the toolbar.
  if (!document.querySelector('dialog[open]:not(#control-center dialog)')) toggleFilePanel();
});
$('send-secure-attention').addEventListener('click', () => {
  if (!connected || !client) return;
  client.sendCtrlAltDel();
  showPanel(null);
  display.focus();
});
$('files-close').addEventListener('click', () => showPanel(null));
window.mygo.on('desktop-fullscreen', active => {
  $('exit-fullscreen').hidden = !active;
  const toggle = $('toggle-fullscreen');
  toggle.classList.toggle('fullscreen', active);
  toggle.querySelector('span').textContent = active ? t('viewer.toolbar.exitFull') : t('viewer.toolbar.enterFull');
});
for (const id of ['toggle-fullscreen', 'exit-fullscreen']) {
  $(id).addEventListener('click', () => {
    toolbar.close();
    window.mygo.call('Manager.ToggleFullScreen').catch(console.error);
  });
}
function showDiagnostics(x) {
  if (diagnostics.open) { diagnostics.close(); return; }
  if (x < 0 || !connected) return;
  unlock.close();
  toolbar.close();
  if (document.querySelector('dialog[open]')) return;
  diagnostics.style.setProperty('--monitor-x', x + 'px');
  diagnostics.showModal();
}
window.mygo.on('tab-network-status', showDiagnostics);
$('show-diagnostics').addEventListener('click', () => showDiagnostics(innerWidth));
$('diagnostics-close').addEventListener('click', () => diagnostics.close());
for (const dialog of [diagnostics, $('unlock-dialog'), $('unlock-prompt'), $('unlock-timeout')]) {
  dialog.addEventListener('click', event => {
    if (event.target !== dialog || dialog.ariaBusy === 'true') return;
    const rect = dialog.getBoundingClientRect();
    if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) dialog.close();
  }, true);
  dialog.addEventListener('close', () => {
    if (!activePanel && !document.querySelector('dialog[open]')) display.focus();
  });
}
document.addEventListener('keydown', (event) => {
  if (!event.isComposing && event.key === 'Escape' && (display.panning || activePanel) && !document.querySelector('dialog[open]')) {
    event.preventDefault();
    event.stopPropagation();
    if (!uploadMenu.hidden) {
      showUploadMenu(null);
      uploadOptions.focus();
    } else if (files.clearSearch()) return;
    else if (display.panning) display.stopPan();
    else showPanel(null);
  }
}, true);
$('disconnect').addEventListener('click', () => {
  toolbar.close();
  confirmDisconnect.returnValue = 'cancel';
  confirmDisconnect.showModal();
});
confirmDisconnect.addEventListener('close', () => {
  if (confirmDisconnect.returnValue === 'disconnect' && connected) disconnect('', '', { manual: true });
  else display.focus();
});
$('cancel-reconnect').addEventListener('click', () => disconnect());
$('refresh').addEventListener('click', () => readDirectory(directory));

function showUploadMenu(item) {
  uploadMenu.hidden = !item;
  uploadOptions.setAttribute('aria-expanded', String(!!item));
  item?.focus();
}

uploadOptions.addEventListener('click', () => showUploadMenu(uploadMenu.hidden ? $('upload-files') : null));
$('upload-actions').addEventListener('keydown', event => {
  if (event.target === $('upload')) return;
  if (event.key === 'Tab' && !uploadMenu.hidden) {
    showUploadMenu(null);
    uploadOptions.focus();
    return;
  }
  const first = $('upload-files');
  const last = $('upload-folder');
  switch (event.key) {
    case 'Home': showUploadMenu(first); break;
    case 'End': showUploadMenu(last); break;
    case 'ArrowDown': showUploadMenu(event.target === first ? last : first); break;
    case 'ArrowUp': showUploadMenu(event.target === last ? first : last); break;
    default: return;
  }
  event.preventDefault();
});

function dismissUploadMenu(event) {
  if (!uploadMenu.hidden && !uploadMenu.contains(event.target) && !uploadOptions.contains(event.target)) showUploadMenu(null);
}
document.addEventListener('pointerdown', dismissUploadMenu, true);
document.addEventListener('focusin', dismissUploadMenu);

function pickUpload(method) {
  showUploadMenu(null);
  if (!$('upload').disabled) transfers.start(method, [directory], directory);
}

$('upload').addEventListener('click', () => pickUpload('UploadDialog'));
$('upload-files').addEventListener('click', () => $('upload').click());
$('upload-folder').addEventListener('click', () => pickUpload('UploadFolder'));
$('drop-target').addEventListener('click', () => $('upload').click());
$('reselect-upload').addEventListener('click', () => pickUpload(transfers.reselectMethod));
$('download').addEventListener('click', () => download(files.selected));
$('mkdir').addEventListener('click', () => {
  $('folder-name').value = '';
  $('folder-dialog').returnValue = '';
  $('folder-dialog').showModal();
  $('folder-name').focus();
});
$('folder-dialog').addEventListener('close', async () => {
  if ($('folder-dialog').returnValue !== 'create' || $('mkdir').disabled) return;
  const target = directory;
  const desktop = client;
  try {
    await fileService.request('Mkdir', target, $('folder-name').value);
    if (client === desktop && directory === target) readDirectory(target);
  } catch (err) {
    if (client === desktop && fileService.ready) window.alert(errorMessage(err));
  }
});

async function init() {
  showFilesOffline();
  resetPerformance();
  $('connection-endpoint').textContent = t('viewer.settings.notConnected');
  $('connection-status').textContent = t('viewer.status.notConnected');
  try {
    $('overlay-enabled').checked = localStorage.getItem('sshvnc.overlay') === 'true';
  } catch { /* Use video if preference storage is unavailable. */ }
  $('cursor-mode').value = cursorPreference();
  selectQuality();
  await connect({ reloadSaved: true });
}

function changeProtocol() {
  syncTransport(form);
  form.elements.storedPassword.checked = false;
  form.elements.storedSSHPassword.checked = false;
}
form.elements.protocol.addEventListener('change', changeProtocol);
form.elements.sshTunnel.addEventListener('change', changeProtocol);

$('reconnect').addEventListener('click', () => connect({ reloadSaved: true }));
$('close-tab').addEventListener('click', () => window.mygo.call('Manager.CloseCurrentTab').catch(console.error));
$('edit-connection').addEventListener('click', showConnectionForm);
$('connection-cancel').addEventListener('click', cancelConnectionForm);
$('connection-dialog').addEventListener('cancel', event => { event.preventDefault(); cancelConnectionForm(); });
$('save-connection').addEventListener('click', async () => {
  const button = $('save-connection');
  savingConnection = true;
  syncControls();
  button.disabled = true;
  $('connect').disabled = true;
  try {
    await saveProfile(profileFromForm(form));
    editingSnapshot = undefined;
    $('connection-dialog').close();
    status(t('viewer.status.saved'));
    showConnectionError('');
  } catch (err) {
    showConnectionError(errorMessage(err));
  } finally {
    button.disabled = false;
    savingConnection = false;
    syncControls();
  }
});

init();
