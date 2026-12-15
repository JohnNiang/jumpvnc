import { bindConnectionForm, syncTransport, setProfile, profileFromForm, desktopEndpoint } from './transport.js';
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
import { videoRFB } from './video-rfb.js';
import { fileLocationPath, fileLocationNote, fileActions, bindFileDrop } from './file-location.js';
import { automaticClipboard, cursorPreference, displayPreference, writePreference } from './preferences.js';
import { clipboardSync } from './clipboard.js';
import { desktopDisconnectMessage, desktopDisconnectState } from './windows-recovery.js';
import { getLocale, initializeI18n, t } from './i18n.js';
import { errorText as errorMessage } from './backend-messages.js';

initializeI18n();
installH264AccessUnits(H264Parser);
const MeasuredRFB = measureRFB(nativeRFB(videoRFB(audioRFB(RFB), encodings, supportsWebCodecsH264Decode)));

const $ = (id) => document.getElementById(id);
const call = (method, ...args) => window.mygo.call('Viewer.' + method, ...args);
const form = $('connect-form');
bindConnectionForm(form, showConnectionError);
const filesPanel = $('files-panel');
const list = $('file-list');
const selectAllFiles = $('select-all-files');
const diagnostics = $('session-diagnostics');
const controls = $('control-center');
const soundDialog = $('sound-dialog');
const setSoundDesktop = soundControls($('sound-toggle'), soundDialog);

let client;
let connected = false;
let filesAvailable = false;
let connecting = false;
let disconnecting = false;
let savedProfile;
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
let entries = [];
let listRequest = 0;
let connectionRevision = 0;
let transferring = false;
let uploadID;
let pendingDrop;
let stopPerformance;
let activePanel = null;
let serverName = '';
let clipboard;
let clipboardTimer;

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
  rfb.beforePaste = () => sync.sync(true);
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
  activePanel = name;
  filesPanel.hidden = name !== 'files';
  $('settings-panel').hidden = name !== 'settings';
  syncTabFiles();
  $('settings-toggle').setAttribute('aria-expanded', String(name === 'settings'));
  if (name === 'files' && connected && filesAvailable) readDirectory(directory);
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
  $('diag-video-target').textContent = target ? target.mbps + ' Mbps · ' + target.fps + ' fps' : '—';
}

function selectQuality(save = false) {
  const select = $('quality-profile');
  const pref = qualityPreference(select.value, $('frame-rate').value);
  adaptiveQuality = new AdaptiveQuality();
  if (client) applyQuality(client, pref.name, pref.fps);
  showVideoTarget(null);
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
  const millis = (value) => value === null ? '—' : value.toFixed(2) + ' ms';
  async function tick() {
    if (!active()) return;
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
        if (sample && name !== 'sharp' && (name === 'auto' || !fps) &&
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
        $('diag-resolution').textContent = $('overlay-resolution').textContent = sample?.width && sample.height ? sample.width + '×' + sample.height : '—';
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

function showConnectionError(message, detail = '') {
  $('connect-error').title = $('state-error').title = detail;
  $('connect-error').textContent = message;
  $('connect-error').hidden = !message;
  $('state-error').textContent = message;
  $('state-error').hidden = !message;
}

function syncTabFiles() {
  window.mygo.call('Manager.SetTabFiles', connected && filesAvailable, activePanel === 'files', transferring).catch(console.error);
}

function syncControls() {
  $('connect').disabled = !profileReady || savingConnection || connecting || connected || disconnecting;
  $('connect').textContent = connecting ? t('common.connecting') : t('common.connect');
  $('state-actions').hidden = !profileReady || savingConnection || connecting || connected || disconnecting;
  $('disconnect').hidden = !connected && !connecting;
  $('disconnect').disabled = disconnecting;
  $('refresh').disabled = !connected || !filesAvailable;
  const count = list.querySelectorAll('input:checked').length;
  const total = list.querySelectorAll('input').length;
  const actions = fileActions(fileLocation, connected && filesAvailable && !transferring, count);
  selectAllFiles.checked = count > 0 && count === total;
  selectAllFiles.indeterminate = count > 0 && count < total;
  selectAllFiles.disabled = total === 0;
  selectAllFiles.hidden = fileLocation?.permissions?.download === false;
  $('upload').disabled = !actions.upload;
  $('download').disabled = !actions.download;
  $('download').textContent = count > 1 ? t('viewer.files.downloadCount', { count }) : t('viewer.files.download');
  $('mkdir').disabled = !actions.upload;
  syncTabFiles();
  $('clipboard-toggle').disabled = !connected;
  $('send-secure-attention').disabled = !connected;
  $('settings-offline').hidden = connected || connecting;
  $('drop-label').textContent = connected && !filesAvailable ? t('viewer.files.unavailable')
    : transferring ? t('viewer.files.transferring') : t('viewer.files.dropHere');
}

function listMessage(message) {
  const text = document.createElement('p');
  text.className = 'list-message';
  text.textContent = message;
  list.replaceChildren(text);
}

function showFilesOffline() {
  directory = '/';
  entries = [];
  listRequest++;
  $('breadcrumbs').textContent = '/';
  fileLocation = undefined;
  $('file-location').hidden = true;
  listMessage(t('viewer.files.offline'));
  $('transfer-area').hidden = true;
  syncControls();
}

function connectOptions() {
  return profileFromForm(form);
}

function applySavedServer(server) {
  fromJumpServer = !!server.fromJumpServer;
  fromJumpServerFile = !!server.fromJumpServerFile;
  loadQuality(server.id);
  savedProfile = server.profile;
  serverName = server.name;
  document.title = serverName + ' · JumpVNC';
  setProfile(form, server.profile, rejectedVNCRevision);
  $('stored-row').hidden = server.profile.transport === 'subsystem' || !server.profile.storedPassword;
  $('state-endpoint').textContent = desktopEndpoint(server.profile);
}

async function saveProfile(profile) {
  const server = await call('SaveProfile', profileToSave(profile));
  applySavedServer(server);
  return server;
}

function showConnectionForm() {
  showConnectionError('');
  editingSnapshot = connectOptions();
  syncControls();
  $('connection-dialog').showModal();
}

function cancelConnectionForm() {
  if (editingSnapshot) setProfile(form, editingSnapshot);
  editingSnapshot = undefined;
  $('connection-dialog').close();
}

function updateCredentialFields(profile) {
  const user = profile.transport === 'forward' ? form.elements.sshUser : form.elements.user;
  user.value = profile.user;
  form.elements.vncPassword.value = profile.vncPassword || '';
  form.elements.sshPassword.value = profile.sshPassword || '';
  form.elements.vncUsername.value = profile.vncUsername || '';
  form.elements.storedPassword.checked = profile.storedPassword;
  form.elements.storedSSHPassword.checked = profile.storedSSHPassword;
}

function promptDesktopCredentials(profile, fields) {
  const rejected = savedProfile.storedPassword && rejectedVNCRevision === (savedProfile.passwordRef || '');
  const message = fields.includes('vncPassword') && rejected ? t('viewer.status.previousAuthFailed') : '';
  return promptCredentials(profile, fields, message, saveProfile);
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
    profile = connectOptions();
    $('state-endpoint').textContent = desktopEndpoint(profile);
    showPanel(null);
    status(profile.transport === 'subsystem' ? t('viewer.status.connectingSvnc') : t('viewer.status.connectingVnc'));
    const missing = fromJumpServer ? [] : missingCredentials(profile);
    if (missing.length) {
      if (!await promptDesktopCredentials(profile, missing)) { await disconnect(); return; }
      updateCredentialFields(profile);
    }
    let connection;
    const confirmedHosts = new Set();
    while (connecting && !disconnecting) {
      connection = await call('Connect', profile);
      if (disconnecting || !connecting || revision !== connectionRevision) return;
      if (connection.auth) {
        if (!await promptCredentials(profile, connection.auth.fields, connection.auth.message, saveProfile)) { await disconnect(); return; }
        updateCredentialFields(profile);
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
  status(t('viewer.status.connectingDesktop'));
  const rfb = new MeasuredRFB(screen, connection.url, {
    shared: true,
    credentials: connection.password ? { username: profile.vncUsername, password: connection.password } : {},
  });
  client = rfb;
  const current = () => client === rfb;
  let desktopName = '';
  const updateEndpoint = () => {
    if (client !== rfb) return;
    const endpoint = desktopEndpoint(profile);
    const host = profile.transport === 'forward' ? profile.vncHost || '127.0.0.1' : profile.host;
    const port = profile.transport === 'forward' ? profile.vncPort : profile.port;
    $('diag-endpoint').textContent = `${host.includes(':') && !host.startsWith('[') ? '[' + host + ']' : host}:${port}`;
    $('connection-endpoint').textContent = `${profile.jump ? profile.jump + ' → ' : ''}${endpoint}`;
    $('connection-backend').textContent = desktopName || t('viewer.status.awaitingDesktopName');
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
    if (!current() || !connected) return;
    if (clipboard) clipboard.receive(detail.text).catch(clipboardError);
    else $('clipboard-text').value = detail.text;
  });
  rfb.addEventListener('clipboardcapabilities', () => {
    if (current() && connected) clipboard?.sync(true).catch(clipboardError);
  });
  const showDesktop = () => {
    if (!current()) return;
    rfb.viewOnly = false;
    filesAvailable = connection.files;
    fileLocation = connection.fileLocation;
    updateFileLocation();
    screen.hidden = false;
    connecting = false;
    connected = true;
    updateEndpoint();
    $('connection-view').hidden = true;
    form.elements.vncPassword.value = '';
    form.elements.sshPassword.value = '';
    status(t('viewer.status.connected'));
    rfb.focus();
    syncControls();
    listMessage(filesAvailable ? t('viewer.files.offlineAfterConnect') : t('viewer.files.unavailableDesktop'));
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
    startClipboard(rfb, connection.id);
    setSoundDesktop(rfb);
  };
  rfb.addEventListener('securityfailure', () => {
    if (!current()) return;
    if (savedProfile.storedPassword) rejectedVNCRevision = savedProfile.passwordRef || '';
    form.elements.vncPassword.value = '';
    form.elements.storedPassword.checked = false;
    disconnect(t('viewer.status.vncAuthFailed'));
  });
  rfb.addEventListener('credentialsrequired', async ({ detail }) => {
    if (!current()) return;
    if (profile.transport === 'subsystem' && connection.password && detail.types.every(type => type === 'password')) {
      rfb.sendCredentials({ password: connection.password });
      return;
    }
    const fields = detail.types.map(type => ({ username: 'vncUsername', password: 'vncPassword' })[type]).filter(Boolean);
    if (!fields.length) { await disconnect(t('viewer.status.unsupportedAuth')); return; }
    const accepted = await promptDesktopCredentials(profile, fields);
    if (client !== rfb) return;
    if (!accepted) { await disconnect(); return; }
    updateCredentialFields(profile);
    const credentials = {};
    if (fields.includes('vncUsername')) credentials.username = profile.vncUsername;
    if (fields.includes('vncPassword')) credentials.password = profile.vncPassword;
    rfb.sendCredentials(credentials);
  });
  rfb.addEventListener('disconnect', (event) => {
    if (!current()) return;
    disconnect(desktopDisconnectMessage(connected, event.detail.clean, rfb.failureReason), rfb.failureReason);
  });
  rfb.addEventListener('connect', showDesktop, { once: true });
}

function resetDesktop(message = '', detail = '') {
  const state = desktopDisconnectState({ connected, fromJumpServer, fromJumpServerFile, message });
  setSoundDesktop(undefined);
  connecting = false;
  connected = false;
  filesAvailable = false;
  transferring = false;
  uploadID = undefined;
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

async function disconnect(message = '', detail = '') {
  if (disconnecting) return;
  disconnecting = true;
  connectionRevision++;
  resetDesktop(message, detail);
  try {
    await call('Disconnect');
  } catch (err) {
    showConnectionError(errorMessage(err));
  } finally {
    disconnecting = false;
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
  const showUpload = filesAvailable && fileLocation?.permissions?.upload !== false;
  $('file-location').hidden = !showUpload;
  filesPanel.querySelector('.drop-target').hidden = !showUpload;
  $('file-location-path').textContent = fileLocationPath(fileLocation, directory) || t('viewer.files.serverPath');
  $('file-location-note').textContent = fileLocationNote(fileLocation);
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
selectAllFiles.addEventListener('change', () => {
  for (const box of list.querySelectorAll('input')) box.checked = selectAllFiles.checked;
  syncControls();
});
list.addEventListener('change', syncControls);

function renderFiles() {
  list.replaceChildren();
  if (!entries.length) {
    listMessage(t('viewer.files.empty'));
    return;
  }
  for (const entry of entries) {
    const selectable = entry.regular && fileLocation?.permissions?.download !== false;
    const row = document.createElement(entry.dir ? 'button' : selectable ? 'label' : 'div');
    row.className = 'file-row';
    row.title = entry.name;
    const main = document.createElement('span');
    main.className = 'file-main';
    if (selectable) {
      const box = document.createElement('input');
      box.type = 'checkbox';
      box.value = entry.name;
      main.append(box);
      row.addEventListener('dblclick', () => download([entry.name]));
    } else {
      const icon = document.createElement('span');
      icon.className = 'file-icon' + (entry.dir ? ' folder' : '');
      icon.setAttribute('aria-hidden', 'true');
      main.append(icon);
    }
    const name = document.createElement('span');
    name.className = 'file-name';
    name.textContent = entry.name;
    main.append(name);
    const size = document.createElement('span');
    size.className = 'file-size';
    size.textContent = entry.dir ? '—' : formatSize(entry.size);
    row.append(main, size);
    if (entry.dir) {
      row.type = 'button';
      row.addEventListener('click', () => readDirectory(join(directory, entry.name)));
    }
    list.append(row);
  }
}

async function readDirectory(target) {
  if (!connected) return;
  const request = ++listRequest;
  listMessage(t('viewer.files.reading'));
  syncControls();
  try {
    const next = await call('List', target);
    if (request !== listRequest) return;
    directory = target;
    updateFileLocation();
    entries = next;
    renderBreadcrumbs();
    renderFiles();
    syncControls();
  } catch (err) {
    if (request === listRequest) {
      listMessage(errorMessage(err));
    }
  }
}

function transferMessage(text, error = false) {
  uploadID = undefined;
  $('cancel-upload').hidden = true;
  $('cancel-upload').disabled = false;
  $('cancel-upload').textContent = t('viewer.files.cancelUpload');
  $('transfer-area').hidden = !text;
  $('transfer-area').classList.toggle('error', error);
  $('progress').hidden = true;
  $('transfer-message').textContent = text;
}

async function transfer(operation, target, refreshAfter) {
  if (!connected || !filesAvailable || transferring) return;
  const revision = connectionRevision;
  transferring = true;
  syncControls();
  transferMessage(t('viewer.files.preparing'));
  try {
    const message = await operation();
    if (connectionRevision === revision) transferMessage(message);
  } catch (err) {
    if (connectionRevision === revision) transferMessage(errorMessage(err), true);
  } finally {
    if (connectionRevision === revision) {
      transferring = false;
      syncControls();
      if (refreshAfter && connected && directory === target) readDirectory(target);
    }
  }
}

function download(names) {
  if (!names.length || fileLocation?.permissions?.download === false) return;
  const target = directory;
  transfer(async () => {
    const count = await call('Download', names.map(name => join(target, name)), getLocale());
    if (!count) return '';
    return count === 1 ? t('viewer.files.downloaded', { name: names[0] }) : t('viewer.files.downloadedCount', { count });
  }, target, false);
}

async function upload(method, ...args) {
  const { count, canceled, skipped } = await call(method, ...args, getLocale());
  if (canceled) return count ? t('viewer.files.uploadStopped', { count }) : t('viewer.files.uploadCanceled');
  if (skipped) return t('viewer.files.uploadSummary', { uploaded: count, skipped });
  return count ? t('viewer.files.uploaded', { count }) : '';
}

$('cancel-upload').addEventListener('click', async () => {
  if (!uploadID) return;
  const id = uploadID;
  const button = $('cancel-upload');
  button.disabled = true;
  button.textContent = t('viewer.files.canceling');
  try {
    await call('CancelUpload', id);
  } catch (err) {
    if (uploadID !== id) return;
    button.disabled = false;
    button.textContent = t('viewer.files.cancelUpload');
    window.alert(errorMessage(err));
  }
});

window.mygo.on('transfer-progress', ({ name, done, total, uploadID: id }) => {
  if (!transferring || !connected) return;
  uploadID = id;
  $('cancel-upload').hidden = !id;
  const progress = $('progress');
  progress.hidden = false;
  progress.max = Math.max(1, total);
  progress.value = done;
  $('transfer-message').textContent = name + ' · ' + formatSize(done) + ' / ' + formatSize(total);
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
    item.textContent = file.split(/[\\/]/).pop();
    return item;
  }));
  $('drop-dialog').returnValue = '';
  $('drop-dialog').showModal();
});

$('drop-dialog').addEventListener('close', () => {
  const drop = pendingDrop;
  pendingDrop = undefined;
  if (!drop || $('upload').disabled || $('drop-dialog').returnValue !== 'upload') return;
  transfer(() => upload('UploadDrop', drop.paths, drop.target), drop.target, true);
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
$('clipboard-dialog').addEventListener('close', () => { if (connected) client?.focus(); });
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
});
window.addEventListener('storage', event => {
  if (event.key === 'sshvnc.autoClipboard') syncClipboardMode();
  if (event.key === 'sshvnc.cursorMode') {
    $('cursor-mode').value = cursorPreference();
    if (client) client.cursorMode = $('cursor-mode').value;
  }
});
window.mygo.on('toggle-file-transfer', () => {
  if (!connected || !filesAvailable) return;
  if (soundDialog.open) soundDialog.close();
  if (diagnostics.open) diagnostics.close();
  if (controls.open) controls.close();
  if (!document.querySelector('dialog[open]')) showPanel(activePanel === 'files' ? null : 'files');
});
$('settings-toggle').addEventListener('click', () => showPanel(activePanel === 'settings' ? null : 'settings'));
$('send-secure-attention').addEventListener('click', () => {
  if (!connected || !client) return;
  client.sendCtrlAltDel();
  showPanel(null);
  client.focus();
});
$('files-close').addEventListener('click', () => showPanel(null));
$('settings-close').addEventListener('click', () => showPanel(null));
window.mygo.on('toggle-desktop-controls', () => {
  if (soundDialog.open) soundDialog.close();
  if (diagnostics.open) diagnostics.close();
  if (controls.open) controls.close();
  else if (!document.querySelector('dialog[open]')) {
    if (activePanel) showPanel(null);
    controls.showModal();
  }
});
window.mygo.on('tab-network-status', x => {
  if (diagnostics.open) { diagnostics.close(); return; }
  if (x < 0 || !connected) return;
  if (soundDialog.open) soundDialog.close();
  if (controls.open) controls.close();
  if (document.querySelector('dialog[open]')) return;
  diagnostics.style.setProperty('--monitor-x', x + 'px');
  diagnostics.showModal();
});
$('diagnostics-close').addEventListener('click', () => diagnostics.close());
for (const dialog of [controls, diagnostics, soundDialog]) {
  dialog.addEventListener('click', event => {
    if (dialog === controls && event.target.closest('button')) { controls.close(); return; }
    if (event.target !== dialog) return;
    const rect = dialog.getBoundingClientRect();
    if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) dialog.close();
  }, true);
  dialog.addEventListener('close', () => {
    if (!activePanel && !document.querySelector('dialog[open]')) client?.focus();
  });
}
document.addEventListener('keydown', (event) => {
  if (event.key === 'Escape' && activePanel && !document.querySelector('dialog[open]')) {
    event.preventDefault();
    event.stopPropagation();
    showPanel(null);
  }
}, true);
$('disconnect').addEventListener('click', () => disconnect());
$('refresh').addEventListener('click', () => readDirectory(directory));
$('upload').addEventListener('click', () => {
  const target = directory;
  transfer(() => upload('UploadDialog', target), target, true);
});
$('download').addEventListener('click', () => {
  download(Array.from(list.querySelectorAll('input:checked'), box => box.value));
});
$('mkdir').addEventListener('click', () => {
  $('folder-name').value = '';
  $('folder-dialog').returnValue = '';
  $('folder-dialog').showModal();
  $('folder-name').focus();
});
$('folder-dialog').addEventListener('close', async () => {
  if ($('folder-dialog').returnValue !== 'create' || $('mkdir').disabled) return;
  const target = directory;
  try {
    await call('Mkdir', target, $('folder-name').value);
    if (directory === target) readDirectory(target);
  } catch (err) {
    transferMessage(errorMessage(err), true);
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
  $('stored-row').hidden = true;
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
    await saveProfile(connectOptions());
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
