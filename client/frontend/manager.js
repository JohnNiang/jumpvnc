import { bindSelection } from './connection-selection.js';
import { selectServers } from './catalog.js';
import { bindConnectionForm, syncTransport, setProfile, profileFromForm, desktopEndpoint } from './transport.js';
import { getLocale, initializeI18n, setLocale, t } from './i18n.js';
import { errorText, localizeImportError } from './backend-messages.js';
import { releaseSummary, watchUpdates } from './updates.js';

import { automaticClipboard, cursorPreference, displayPreference, readPreference, writePreference } from './preferences.js';

initializeI18n();

const $ = id => document.getElementById(id);
const call = (method, ...args) => window.mygo.call('Manager.' + method, ...args);
const serverForm = $('server-form');
bindConnectionForm(serverForm, message => { $('server-error').textContent = message; $('server-error').hidden = false; });
const folderForm = $('folder-form');
let library = { folders: [], servers: [] };
let defaults;
let view = readPreference('manager.startPage') === 'favorites' ? 'favorites' : 'all';
let folderID = '';
let editingServer;
let editingFolder;
let deletion;
let listView = true;
let ready = false;
let reading = false;
let mutating = false;
let toastTimer;
let pendingImports = true; // Drain files delivered before this page subscribed.
const opening = new Set();
const selection = bindSelection(document.querySelector('.content'), {
  changed(selected) {
    $('selection-count').hidden = !selected.size;
    $('open-hint').hidden = !!selected.size;
    $('selection-count').textContent = selected.size ? t('manager.selection.count', { n: selected.size }) : '';
  },
  open(id) {
    const server = library.servers.find(item => item.id === id);
    if (server) openServer(server);
  },
  remove: confirmSelected,
  contextMenu(ids, x, y) {
    showDeleteMenu(x, y, () => confirmSelected(ids));
  },
});

function icon(name) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.classList.add('icon');
  svg.setAttribute('aria-hidden', 'true');
  const use = document.createElementNS(svg.namespaceURI, 'use');
  use.setAttribute('href', '#i-' + name);
  svg.append(use);
  return svg;
}

function element(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

function errorAt(id, message = '') {
  $(id).textContent = message;
  $(id).hidden = !message;
}
function toast(message) {
  clearTimeout(toastTimer);
  $('toast').querySelector('span').textContent = message;
  $('toast').hidden = false;
  toastTimer = setTimeout(() => { $('toast').hidden = true; }, 2600);
}

function accept(next) {
  library = next;
  if (view === 'folder' && folderID && !library.folders.some(f => f.id === folderID)) {
    view = 'all';
    folderID = '';
  }
  render();
}

function navigate(next, id = '') {
  selection.clear();
  view = next;
  folderID = id;
  render();
  $('servers').scrollTop = 0;
  document.querySelector('.content').scrollTop = 0;
}

function renderNavigation() {
  $('all-count').textContent = library.servers.length;
  $('favorite-count').textContent = library.servers.filter(s => s.favorite).length;
  for (const button of document.querySelectorAll('[data-view]')) {
    const selected = button.dataset.view === view;
    button.classList.toggle('selected', selected);
    if (selected) button.setAttribute('aria-current', 'page');
    else button.removeAttribute('aria-current');
  }
  $('folders').replaceChildren();
  const uncategorized = { id: '', name: t('common.uncategorized') };
  for (const folder of [...library.folders, uncategorized]) {
    const button = element('button', 'nav-item');
    button.type = 'button';
    button.title = folder.name;
    const selected = view === 'folder' && folderID === folder.id;
    button.classList.toggle('selected', selected);
    if (selected) button.setAttribute('aria-current', 'page');
    button.append(icon(folder.id ? 'folder' : 'box'), element('span', '', folder.name),
      element('span', 'nav-count', String(library.servers.filter(s => s.folderId === folder.id).length)));
    button.addEventListener('click', () => navigate('folder', folder.id));
    button.addEventListener('contextmenu', event => {
      event.preventDefault();
      if (folder.id) {
        showDeleteMenu(event.clientX, event.clientY,
          () => confirmDelete('folder', folder.id, folder.name));
      }
    });
    $('folders').append(button);
  }
}

function folderName(id) { return library.folders.find(f => f.id === id)?.name || t('common.uncategorized'); }

function closeMenus(except) {
  for (const menu of document.querySelectorAll('.card-menu[open]')) {
    if (menu !== except) menu.open = false;
  }
}

async function showDeleteMenu(x, y, confirm) {
  if (!ready || mutating || reading) return;
  closeMenus();
  try {
    if (await call('ShowSelectionMenu', Math.round(x), Math.round(y), t('common.delete'))) confirm();
  } catch (error) { errorAt('error', errorText(error)); }
}

function serverEntry(server) {
  const profile = server.profile;
  const entry = listView ? element('tr') : element('article', 'server-card');
  entry.dataset.serverId = server.id;
  entry.dataset.tone = String([...server.name].reduce((n, c) => n + c.codePointAt(0), 0) % 4);
  const open = element('button', 'server-open');
  open.type = 'button';
  const tile = element('span', 'server-icon');
  tile.append(icon('monitor'));
  const info = element('span', 'server-info');
  const endpoint = desktopEndpoint(profile);
  info.append(element('strong', '', server.name), element('span', '', endpoint));
  open.append(tile, info);
  const folder = element('span', 'folder-tag');
  folder.title = folderName(server.folderId);
  folder.append(icon('folder'), element('span', '', folder.title));
  const protocol = element('span', 'server-protocol', profile.transport === 'subsystem' ? 'SVNC' : profile.transport === 'vnc' ? 'VNC' : t('manager.card.protocolTunnel'));
  open.setAttribute('aria-label', t('manager.selection.select', { name: server.name }));
  open.title = t('manager.card.open', { name: server.name }) + '\n' + endpoint + (profile.jump ? '\n' + t('manager.card.jump', { jump: profile.jump }) : '');
  if (listView) {
    const cell = (node, className) => {
      const td = element('td', className);
      td.append(node);
      entry.append(td);
    };
    cell(open);
    cell(protocol, 'protocol-cell');
    cell(folder, 'folder-cell');
    const date = server.lastOpened ? new Date(server.lastOpened) : null;
    const recent = element('span', '', date ? date.toLocaleDateString(getLocale()) : '—');
    if (date) recent.title = date.toLocaleString(getLocale());
    cell(recent, 'recent-cell');
    cell(serverActions(server), 'actions-cell');
  } else {
    const footer = element('div', 'server-footer');
    footer.append(folder, protocol, serverActions(server));
    entry.append(open, footer);
  }
  return entry;
}

function serverActions(server) {
  const actions = element('div', 'card-actions');
  const favorite = element('button', 'icon-button favorite');
  favorite.type = 'button';
  favorite.title = server.favorite ? t('manager.card.favoriteRemove') : t('manager.card.favoriteAdd');
  favorite.setAttribute('aria-label', `${favorite.title}: ${server.name}`);
  favorite.setAttribute('aria-pressed', String(server.favorite));
  favorite.disabled = mutating;
  favorite.append(icon('star'));
  favorite.addEventListener('click', async () => {
    await mutate(() => call('Favorite', server.id, !server.favorite));
  });
  const menu = element('details', 'card-menu');
  const summary = element('summary', 'icon-button');
  summary.title = t('manager.card.more');
  summary.setAttribute('aria-label', t('manager.card.moreFor', { name: server.name }));
  summary.append(icon('more'));
  const items = element('div', 'menu-items');
  const edit = element('button', '', t('manager.card.edit'));
  edit.type = 'button';
  edit.addEventListener('click', () => { menu.open = false; showServer(server); });
  const exportFile = element('button', '', t('manager.card.export'));
  exportFile.type = 'button';
  exportFile.addEventListener('click', async () => {
    menu.open = false;
    try {
      if (await call('ExportServer', server.id, t('manager.card.export'), t('manager.dialog.connectionFile'))) toast(t('manager.toast.exported'));
    } catch (error) { errorAt('error', errorText(error)); }
  });
  const remove = element('button', 'delete-action', t('manager.card.delete'));
  remove.type = 'button';
  remove.addEventListener('click', () => {
    menu.open = false;
    confirmDelete('server', server.id, server.name);
  });
  items.append(edit, exportFile, remove);
  menu.append(summary, items);
  summary.addEventListener('click', () => closeMenus(menu));
  const connect = element('button', 'connect-button', opening.has(server.id) ? t('manager.card.opening') : t('manager.card.connect'));
  connect.type = 'button';
  connect.disabled = opening.has(server.id);
  connect.setAttribute('aria-label', t('manager.card.connectTo', { name: server.name }));
  connect.append(icon('arrow'));
  actions.append(favorite, menu, connect);
  connect.addEventListener('click', () => openServer(server));
  return actions;
}

function render() {
  renderNavigation();
  const name = view === 'all' ? t('manager.nav.all') : view === 'favorites' ? t('manager.nav.favorites') : folderName(folderID);
  $('page-title').textContent = name;
  $('page-description').hidden = listView || view === 'favorites';
  $('page-description').textContent = view === 'all' ? t('manager.page.allDescription') : t('manager.page.folderDescription');
  $('folder-actions').hidden = view !== 'folder' || !folderID;
  const query = $('search').value;
  const servers = selectServers(library, view, folderID, query, $('sort').value);
  $('servers').hidden = listView;
  $('server-table').hidden = !listView || !servers.length;
  $(listView ? 'servers' : 'server-rows').replaceChildren();
  $(listView ? 'server-rows' : 'servers').replaceChildren(...servers.map(serverEntry));
  selection.refresh();
  $('result-count').textContent = servers.length;
  $('status-count').textContent = query.trim()
    ? t('manager.status.countOf', { shown: servers.length, total: library.servers.length })
    : t('common.connectionCount', { n: servers.length }) + (view !== 'all'
      ? ' · ' + t('manager.status.total', { total: library.servers.length }) : '');
  $('empty').hidden = servers.length > 0 || !ready;
  $('empty-add').hidden = !!query.trim() || view === 'favorites';
  if (query.trim()) {
    $('empty-title').textContent = t('manager.empty.searchTitle');
    $('empty-description').textContent = t('manager.empty.searchDescription');
  } else if (view === 'favorites') {
    $('empty-title').textContent = t('manager.empty.favoritesTitle');
    $('empty-description').textContent = t('manager.empty.favoritesDescription');
  } else {
    $('empty-title').textContent = view === 'folder' ? t('manager.empty.folderTitle') : t('manager.empty.addTitle');
    $('empty-description').textContent = t('manager.empty.addDescription');
  }
  syncControls();
}

function syncControls() {
  const blocked = !ready || mutating;
  for (const id of ['add-server', 'import-connections', 'add-folder', 'empty-add', 'rename-folder', 'delete-folder']) $(id).disabled = blocked;
  for (const id of ['save-server', 'save-folder']) $(id).disabled = mutating;
  $('confirm-delete').disabled = mutating || reading;
  for (const button of document.querySelectorAll('.dialog-close')) button.disabled = mutating;
  for (const button of document.querySelectorAll('.favorite, .menu-items button')) button.disabled = blocked;
}

async function refresh() {
  if (reading || mutating) return;
  reading = true;
  syncControls();
  try {
    const [next, profile] = await Promise.all([call('Library'), call('Defaults')]);
    defaults = profile;
    ready = true;
    errorAt('error');
    accept(next);
  } catch (error) {
    if (!ready) $('status-count').textContent = t('manager.status.loadFailed');
    errorAt('error', errorText(error));
  } finally {
    reading = false;
    syncControls();
    drainImports();
  }
}

async function mutate(operation, errorID = 'error') {
  if (mutating || !ready) return false;
  mutating = true;
  syncControls();
  errorAt(errorID);
  try {
    accept(await operation());
    errorAt('error');
    return true;
  } catch (error) {
    errorAt(errorID, errorText(error));
    return false;
  } finally {
    mutating = false;
    syncControls();
    drainImports();
  }
}

function acceptImport(result) {
  if (!result.files) return;
  accept(result.library);
  if (result.added || result.skipped) {
    $('search').value = '';
    navigate('all');
    const message = t('manager.import.imported', { added: result.added }) +
      (result.skipped ? t('manager.import.skipped', { skipped: result.skipped }) : '');
    toast(message);
    $('status-count').textContent = `${t('common.connectionCount', { n: library.servers.length })} · ${message}`;
  }
  errorAt('error', result.errors.map(localizeImportError).join('\n'));
}

async function importConnections(method, ...args) {
  mutating = true;
  syncControls();
  try {
    acceptImport(await call(method, ...args));
  } catch (error) {
    errorAt('error', errorText(error));
  } finally {
    mutating = false;
    syncControls();
    drainImports();
  }
}

function drainImports() {
  if (!pendingImports || !ready || reading || mutating) return;
  pendingImports = false;
  importConnections('ImportPending');
}

window.mygo.on('svnc-import-requested', () => {
  pendingImports = true;
  drainImports();
});

async function openServer(server) {
  if (opening.has(server.id)) return;
  closeMenus();
  opening.add(server.id);
  render();
  try {
    await call('OpenServer', server.id);
    const saved = library.servers.find(s => s.id === server.id);
    if (saved) saved.lastOpened = Date.now();
    errorAt('error');
  } catch (error) {
    errorAt('error', errorText(error));
  } finally {
    opening.delete(server.id);
    render();
  }
}

function fillFolders(selected) {
  const options = [{ id: '', name: t('common.uncategorized') }, ...library.folders].map(folder => {
    const option = element('option', '', folder.name);
    option.value = folder.id;
    return option;
  });
  serverForm.elements.folderId.replaceChildren(...options);
  serverForm.elements.folderId.value = selected;
}

function syncStoredPassword() {
  syncTransport(serverForm);
  const keys = ['host', 'port', 'user', 'jump', 'identity', 'knownHosts', 'hostKeyAlias', 'vncPort', 'vncUsername', 'transport'];
  const saved = editingServer?.profile || defaults;
  const current = profileFromForm(serverForm);
  const matches = saved && current.vncHost === (saved.vncHost || (saved.transport === 'forward' ? '127.0.0.1' : '')) && keys.every(key =>
    String(current[key] ?? '').trim() === String(saved[key] ?? ''));
  serverForm.elements.vncPassword.placeholder = matches && saved.storedPassword && current.storedPassword
    ? t('manager.password.saved') : t('manager.dialog.vncPasswordPlaceholder');
  serverForm.elements.sshPassword.placeholder = matches && saved.storedSSHPassword && current.storedSSHPassword
    ? t('manager.password.saved') : t('manager.dialog.sshPasswordPlaceholder');
}

function showServer(server) {
  if (!ready || mutating) return;
  closeMenus();
  editingServer = server;
  serverForm.reset();
  errorAt('server-error');
  const profile = server?.profile || defaults;
  setProfile(serverForm, profile);
  if (!server) {
    // The first key selected for a new connection has no saved credentials to invalidate.
    delete serverForm.dataset.identity;
    serverForm.elements.storedPassword.checked = platform === 'darwin';
    serverForm.elements.storedSSHPassword.checked = platform === 'darwin';
  }
  serverForm.elements.name.value = server?.name || '';
  fillFolders(server ? server.folderId : view === 'folder' ? folderID : '');
  $('server-dialog-title').textContent = server ? t('manager.dialog.editTitle') : t('manager.dialog.addTitle');
  syncStoredPassword();
  $('server-dialog').showModal();
  serverForm.elements.name.focus();
}

function showFolder(folder) {
  if (!ready || mutating) return;
  editingFolder = folder;
  folderForm.reset();
  errorAt('folder-error');
  $('folder-dialog-title').textContent = folder ? t('manager.dialog.renameFolderTitle') : t('manager.dialog.newFolderTitle');
  $('save-folder').textContent = folder ? t('manager.dialog.saveFolderName') : t('manager.dialog.createFolder');
  folderForm.elements.name.value = folder?.name || '';
  $('folder-dialog').showModal();
  folderForm.elements.name.focus();
}

function confirmDelete(kind, id, name) {
  if (mutating) return;
  deletion = { kind, id, name };
  errorAt('confirm-error');
  describeDeletion();
  $('confirm-dialog').showModal();
  $('confirm-dialog').querySelector('.dialog-close').focus();
}

function confirmSelected(ids) {
  if (!ids.length || mutating || reading) return;
  if (ids.length === 1) {
    const server = library.servers.find(item => item.id === ids[0]);
    if (server) confirmDelete('server', server.id, server.name);
  } else {
    confirmDelete('servers', ids);
  }
}

function describeDeletion() {
  const { kind, id, name } = deletion;
  if (kind === 'servers') {
    $('confirm-title').textContent = t('manager.confirm.deleteSelectedTitle', { n: id.length });
    $('confirm-description').textContent = t('manager.confirm.deleteSelected');
  } else {
    $('confirm-title').textContent = kind === 'server' ? t('manager.confirm.deleteConnectionTitle') : t('manager.confirm.deleteFolderTitle');
    $('confirm-description').textContent = kind === 'server' ? t('manager.confirm.deleteConnection', { name }) : t('manager.confirm.deleteFolder', { name });
  }
}

serverForm.addEventListener('submit', async event => {
  event.preventDefault();
  const name = serverForm.elements.name.value;
  const folderId = serverForm.elements.folderId.value;
  const profile = profileFromForm(serverForm);
  const server = { id: editingServer?.id || '', name, folderId, profile, favorite: editingServer?.favorite || false };
  if (await mutate(() => call('SaveServer', server), 'server-error')) {
    $('server-dialog').close();
    toast(editingServer ? t('manager.toast.updated') : t('manager.toast.added'));
  }
});
serverForm.addEventListener('input', syncStoredPassword);
$('server-dialog').addEventListener('close', () => {
  serverForm.elements.vncPassword.value = '';
  serverForm.elements.sshPassword.value = '';
});

folderForm.addEventListener('submit', async event => {
  event.preventDefault();
  if (await mutate(() => call('SaveFolder', { id: editingFolder?.id || '', name: folderForm.elements.name.value }), 'folder-error')) {
    $('folder-dialog').close();
    toast(editingFolder ? t('manager.toast.folderRenamed') : t('manager.toast.folderAdded'));
  }
});

$('confirm-form').addEventListener('submit', async event => {
  event.preventDefault();
  const target = deletion;
  if (!target || reading) return;
  const method = { server: 'DeleteServer', servers: 'DeleteServers', folder: 'DeleteFolder' }[target.kind];
  if (await mutate(() => call(method, target.id), 'confirm-error')) {
    $('confirm-dialog').close();
    toast(target.kind === 'servers' ? t('manager.toast.selectionDeleted', { n: target.id.length })
      : target.kind === 'server' ? t('manager.toast.connectionDeleted') : t('manager.toast.folderDeleted'));
  }
});

for (const button of document.querySelectorAll('.dialog-close')) {
  button.addEventListener('click', () => { if (!mutating) button.closest('dialog').close(); });
}
for (const dialog of document.querySelectorAll('dialog')) {
  dialog.addEventListener('cancel', event => { if (mutating) event.preventDefault(); });
}
for (const button of document.querySelectorAll('[data-view]')) button.addEventListener('click', () => navigate(button.dataset.view));
$('add-server').addEventListener('click', () => showServer());
$('import-connections').addEventListener('click', () => {
  if (ready && !reading && !mutating) {
    importConnections('ImportDialog', t('manager.toolbar.import'), t('manager.dialog.connectionFile'));
  }
});
$('empty-add').addEventListener('click', () => showServer());
$('add-folder').addEventListener('click', () => showFolder());
$('rename-folder').addEventListener('click', () => showFolder(library.folders.find(f => f.id === folderID)));
$('delete-folder').addEventListener('click', () => confirmDelete('folder', folderID, folderName(folderID)));
const settings = $('manager-settings');
const sectionButtons = $('settings-sidebar').querySelectorAll('[aria-controls]');
const aboutButton = $('settings-sidebar').querySelector('[aria-controls="prefs-about"]');
let updates;
function markSection(id) {
  for (const button of sectionButtons) {
    const selected = button.getAttribute('aria-controls') === id;
    button.classList.toggle('selected', selected);
    if (selected) button.setAttribute('aria-current', id === 'prefs-about' ? 'page' : 'location');
    else button.removeAttribute('aria-current');
  }
}
function showSection(id) {
  const about = id === 'prefs-about';
  $('prefs-general').hidden = about;
  $('prefs-desktop').hidden = about;
  $('prefs-about').hidden = !about;
  if (about) updates?.refresh();
  const section = $(id);
  section.querySelector('h2').focus({ preventScroll: true });
  section.scrollIntoView({ block: 'nearest' });
}
for (const button of sectionButtons) {
  button.addEventListener('click', () => showSection(button.getAttribute('aria-controls')));
}
$('preferences').addEventListener('focusin', event => {
  const section = event.target.closest('section');
  if (section) markSection(section.id);
});

function showSettings(open) {
  closeMenus();
  document.body.classList.toggle('in-settings', open);
  for (const id of ['settings-title', 'settings-sidebar', 'preferences', 'settings-back']) $(id).hidden = !open;
  if (open) {
    const quality = displayPreference();
    $('default-quality').value = quality.name;
    $('default-fps').value = String(quality.fps);
    $('default-cursor').value = cursorPreference();
    $('auto-clipboard').checked = automaticClipboard();
    showSection('prefs-general');
  } else {
    settings.focus();
  }
}
settings.addEventListener('click', () => showSettings(true));
$('settings-back').addEventListener('click', () => showSettings(false));
$('start-page').value = view;
$('confirm-exit').checked = readPreference('manager.confirmExit') !== 'false';
$('start-page').addEventListener('change', event => savePreference('startPage', event.target.value));
$('confirm-exit').addEventListener('change', event => {
  savePreference('confirmExit', String(event.target.checked));
  syncExitPreference();
});
function syncExitPreference() {
  call('SetExitPreference', $('confirm-exit').checked, getLocale()).catch(console.error);
}
for (const [id, key] of [['default-quality', 'quality'], ['default-fps', 'frameRate'], ['default-cursor', 'cursorMode']]) {
  $(id).addEventListener('change', event => writePreference(key, event.target.value));
}
$('auto-clipboard').addEventListener('change', event => writePreference('autoClipboard', String(event.target.checked)));
window.addEventListener('storage', event => {
  if (event.key === 'sshvnc.cursorMode') $('default-cursor').value = cursorPreference();
});
$('search').addEventListener('input', () => { selection.clear(); render(); });
$('sort').addEventListener('change', () => { render(); savePreference('sort', $('sort').value); });

function syncLayoutButton() {
  const list = listView;
  $('layout').setAttribute('aria-pressed', String(list));
  $('layout').title = list ? t('manager.toolbar.cardView') : t('manager.toolbar.listView');
  $('layout').setAttribute('aria-label', $('layout').title);
  $('layout').querySelector('use').setAttribute('href', '#i-' + (list ? 'grid' : 'list'));
}
function savePreference(key, value) {
  writePreference('manager.' + key, value);
}

function setSidebarCollapsed(collapsed) {
  document.body.classList.toggle('sidebar-collapsed', collapsed);
  $('connection-sidebar').inert = collapsed;
  $('connection-sidebar').setAttribute('aria-hidden', String(collapsed));
  $('sidebar-toggle').setAttribute('aria-expanded', String(!collapsed));
  const label = collapsed ? t('manager.sidebar.expand') : t('manager.sidebar.collapse');
  $('sidebar-toggle').title = label;
  $('sidebar-toggle').setAttribute('aria-label', label);
}
$('sidebar-toggle').addEventListener('click', () => {
  closeMenus();
  const collapsed = !document.body.classList.contains('sidebar-collapsed');
  setSidebarCollapsed(collapsed);
  savePreference('sidebarCollapsed', String(collapsed));
});
$('layout').addEventListener('click', () => {
  const list = !listView;
  listView = list;
  syncLayoutButton();
  render();
  savePreference('layout', list ? 'list' : 'grid');
});

document.addEventListener('click', event => { if (!event.target.closest('.card-menu')) closeMenus(); });
document.addEventListener('keydown', event => {
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k' && !document.querySelector('dialog[open]')) {
    event.preventDefault();
    closeMenus();
    if (!$('preferences').hidden) showSettings(false);
    $('search').focus();
    $('search').select();
  }
  if (event.key === 'Escape') {
    if (!$('preferences').hidden && !document.querySelector('dialog[open]')) showSettings(false);
    closeMenus();
  }
});

try {
  const sort = localStorage.getItem('sshvnc.manager.sort');
  if (['name', 'recent', 'created'].includes(sort)) $('sort').value = sort;
  listView = localStorage.getItem('sshvnc.manager.layout') !== 'grid';
  setSidebarCollapsed(localStorage.getItem('sshvnc.manager.sidebarCollapsed') === 'true');
} catch { /* Defaults work without localStorage. */ }
syncLayoutButton();
$('language').value = getLocale();
$('language').addEventListener('change', event => setLocale(event.target.value));
function syncTabLabels() {
  call('SetTabLabels', t('manager.tabs.library'), t('common.close'), t('viewer.diagnostics.title'), t('viewer.files.title')).catch(console.error);
}
function desktopTab(id) {
  const tab = element('div', 'desktop-tab');
  tab.dataset.id = id;
  const monitor = element('button', 'icon-button tab-monitor');
  const name = element('button', 'tab-name');
  const close = element('button', 'icon-button tab-close');
  monitor.append(icon('monitor'));
  close.append(icon('close'));
  tab.append(monitor, name, close);
  tab.addEventListener('click', event => {
    const button = event.target.closest('button');
    const action = button === close ? 'close' : button === monitor ? 'network' : 'select';
    const rect = monitor.getBoundingClientRect();
    call('LibraryTabAction', id, action, rect.left + rect.width / 2).catch(console.error);
  });
  return tab;
}

function syncDesktopTabs(tabs) {
  const list = $('desktop-tabs');
  $('workspace-tabs').hidden = !tabs.length;
  // Keep focus and horizontal scroll as signal strength changes.
  const existing = new Map([...list.children].map(node => [node.dataset.id, node]));
  for (const { ID, Title, Online, Color } of tabs) {
    const tab = existing.get(ID) || desktopTab(ID);
    existing.delete(ID);
    const [monitor, name, close] = tab.children;
    name.textContent = name.title = Title;
    monitor.style.color = Color;
    monitor.disabled = !Online;
    monitor.title = t('viewer.diagnostics.title');
    monitor.setAttribute('aria-label', monitor.title + ' · ' + Title);
    close.title = t('common.close') + ' ' + Title;
    close.setAttribute('aria-label', close.title);
    if (!tab.parentNode) list.append(tab);
  }
  for (const node of existing.values()) node.remove();
}

$('library-tab').addEventListener('click', () => {
  if (!$('preferences').hidden) showSettings(false);
});
$('workspace-tabs').addEventListener('keydown', event => {
  if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
  const tabs = [...$('workspace-tabs').querySelectorAll('#library-tab, .tab-name')];
  const index = tabs.indexOf(event.target);
  if (index < 0) return;
  event.preventDefault();
  const next = index + (event.key === 'ArrowRight' ? 1 : -1);
  tabs[(next + tabs.length) % tabs.length].focus();
});
$('desktop-tabs').addEventListener('wheel', event => {
  if (event.deltaX || event.ctrlKey || event.metaKey) return;
  event.currentTarget.scrollLeft += event.deltaY;
});
$('library-exit-full').addEventListener('click', () => call('ToggleFullScreen').catch(console.error));
window.mygo.on('library-titlebar', ({ Insets, FullScreen, Tabs }) => {
  const style = document.documentElement.style;
  style.setProperty('--library-bar-left', Insets.Left + 'px');
  style.setProperty('--library-bar-right', Insets.Right + 'px');
  $('library-exit-full').hidden = !FullScreen;
  syncDesktopTabs(Tabs || []);
});
function downloadUpdate(url) {
  const link = document.createElement('a');
  link.href = url;
  link.target = '_blank';
  link.rel = 'noopener noreferrer';
  link.click();
}

function renderVersion(link, version, url) {
  link.textContent = version;
  if (url) {
    link.href = url;
    link.title = t('prefs.releases', { version });
    link.setAttribute('aria-label', link.title);
  } else {
    link.removeAttribute('href');
    link.removeAttribute('title');
    link.removeAttribute('aria-label');
  }
}

function renderUpdates({ enabled, busy, status, release, canDownload }) {
  const failed = status === 'network' || status === 'failed';
  $('auto-update').checked = enabled;
  const button = $('check-update');
  // Keep keyboard focus on the same action while the request is pending.
  button.setAttribute('aria-disabled', String(busy));
  button.classList.toggle('download', canDownload);
  if (busy) button.textContent = t('prefs.checkingUpdate');
  else if (canDownload) button.textContent = t('prefs.downloadUpdate');
  else if (failed || status === 'available') button.textContent = t('prefs.retryUpdate');
  else button.textContent = t('prefs.checkUpdate');
  const message = $('update-status');
  message.hidden = busy || (!failed && status !== 'latest');
  message.classList.toggle('error', failed);
  message.textContent = status === 'network' ? t('prefs.networkError') : failed ? t('prefs.checkFailed') :
    status === 'latest' ? t('prefs.latest') : '';

  $('prefs-about').querySelector('.product-intro').hidden = !!release;
  $('update-available').hidden = !release;
  renderVersion($('update-release'), release?.version || '', release?.url);
  if (release) {
    const version = release.version;
    $('release-label').textContent = status === 'preview' ? t('prefs.stableVersion') : t('prefs.updateAvailable');
    $('update-notes').textContent = releaseSummary(release.notes) || t('prefs.noNotes');
    $('update-no-package').hidden = !!release.downloadURL || status === 'preview';
    if (!$('preferences').hidden && !$('prefs-about').hidden) savePreference('seenUpdate', version);
  }
  const unread = enabled && !!release && release.version !== readPreference('manager.seenUpdate');
  for (const [button, label] of [[settings, t('manager.toolbar.settings')], [aboutButton, t('prefs.about')]]) {
    button.classList.toggle('has-update', unread);
    button.title = unread ? t('prefs.updateNotice', { label }) : label;
    button.setAttribute('aria-label', button.title);
  }
}

call('ViewerInfo', readPreference('manager.updateRelease') || '').then(info => {
  const number = info.version?.replace(/^v/, '');
  for (const footer of document.querySelectorAll('.sidebar-footer')) footer.textContent = number ? 'JumpVNC v' + number : 'JumpVNC';
  const showVersion = () => renderVersion($('about-version'), number ? 'v' + number : '—', info.releaseURL);
  showVersion();
  window.addEventListener('jumpvnc:localechange', showVersion);
  $('auto-update-row').hidden = !info.automatic;
  updates = watchUpdates(info, () => call('CheckForUpdates'), renderUpdates, downloadUpdate);
  $('auto-update').addEventListener('change', event => updates.setEnabled(event.target.checked));
  $('check-update').addEventListener('click', updates.manual);
  $('check-update').disabled = false;
}).catch(console.error);
syncExitPreference();
syncTabLabels();
window.addEventListener('jumpvnc:localechange', () => {
  updates?.refresh();
  syncExitPreference();
  syncTabLabels();
  if (!ready) $('status-count').textContent = t('manager.status.reading');
  render();
  syncLayoutButton();
  setSidebarCollapsed(document.body.classList.contains('sidebar-collapsed'));
  if ($('server-dialog').open) {
    $('server-dialog-title').textContent = editingServer ? t('manager.dialog.editTitle') : t('manager.dialog.addTitle');
    syncStoredPassword();
  }
  if ($('folder-dialog').open) {
    $('folder-dialog-title').textContent = editingFolder ? t('manager.dialog.renameFolderTitle') : t('manager.dialog.newFolderTitle');
    $('save-folder').textContent = editingFolder ? t('manager.dialog.saveFolderName') : t('manager.dialog.createFolder');
  }
  if ($('confirm-dialog').open) describeDeletion();
});
const platform = window.mygo.platform;
document.documentElement.dataset.platform = platform;
if (platform !== 'darwin') document.querySelector('.search kbd').textContent = platform === 'win32' ? 'Ctrl+K' : 'Ctrl K';
if (!ready) $('status-count').textContent = t('manager.status.reading');
syncControls();
refresh();
// A focus event can land between pointer-down and click on a connection.
// Refresh when the library tab is shown, before the user interacts with it.
window.mygo.on('library-shown', refresh);
