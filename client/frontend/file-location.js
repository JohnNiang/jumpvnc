import { t } from './i18n.js';
import { isFileServiceDenied } from './backend-messages.js';

export function backgroundFiles(call, changed) {
  let session;

  async function load(current) {
    current.state = 'loading';
    changed(current.state);
    let result;
    try {
      result = await call('OpenFiles', current.id);
    } catch {
      result = { state: 'failed' };
    }
    if (session !== current) return;
    current.state = result.state;
    changed(result.state, result.location);
  }

  // A proxy may not open the target subsystem until the first file operation.
  // Transfers return a batch result, whereas List and Mkdir reject the call.
  function checkDenial(current, error) {
    if (current !== session || current?.state !== 'ready' || !isFileServiceDenied(error)) return;
    current.state = 'denied';
    changed(current.state);
  }

  return {
    get available() { return !!session; },
    get ready() { return session?.state === 'ready'; },
    connect(id) {
      session = { id };
      return load(session);
    },
    retry() {
      if (session?.state === 'failed' || session?.state === 'timeout') return load(session);
    },
    async request(method, ...args) {
      const current = session;
      try {
        const result = await call(method, ...args);
        checkDenial(current, result?.error);
        return result;
      } catch (error) {
        checkDenial(current, error);
        throw error;
      }
    },
    reset() { session = undefined; },
  };
}

export function fileActions(location, ready, selectedCount = 0) {
  // Older servers only advertise the location and enforce access on each request.
  return {
    upload: ready && location?.permissions?.upload !== false,
    download: ready && location?.permissions?.list !== false && location?.permissions?.download !== false && selectedCount > 0,
  };
}

export function fileLocationPath(location, directory = '/') {
  if (!location?.root) return '';
  const root = location.root;
  const separator = /^[A-Za-z]:\\/.test(root) || root.startsWith('\\\\') ? '\\' : '/';
  if (directory === '/') return root;
  const relative = directory.split('/').filter(Boolean).join(separator);
  return root.replace(/[\\/]$/, '') + separator + relative;
}

export function formatUploadLimit(bytes) {
  if (!Number.isSafeInteger(bytes) || bytes <= 0) return '';
  // Keep non-round limits exact, e.g. 1025 MB must not appear as 1.0 GB.
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (bytes % 1024 === 0 && i < units.length - 1) {
    bytes /= 1024;
    i++;
  }
  return bytes + ' ' + units[i];
}

export function fileLocationInfo(location, pasting = false) {
  const p = location?.permissions;
  if (p?.upload === false) {
    return p.download
      ? { access: 'read-only', label: t('viewer.files.readOnly'), note: t('viewer.files.note.readOnly'), limit: '' }
      : { access: 'browse-only', label: t('viewer.files.browseOnly'), note: t('viewer.files.note.browseOnly'), limit: '' };
  }
  const upload = location?.maxUploadBytes;
  const paste = pasting && location?.maxPasteBytes;
  const limit = formatUploadLimit(paste && (!upload || paste < upload) ? paste : upload);
  let note = '';
  if (p?.list === false) note = t('viewer.files.noListing');
  else if (!limit && !location?.root) note = t('viewer.files.note.noRoot');
  else if (!limit) note = location.home ? t('viewer.files.note.home') : t('viewer.files.note.default');
  if (!p) return { access: '', label: '', note, limit };
  return p.download && p.list !== false
    ? { access: 'read-write', label: t('viewer.files.readWrite'), note, limit }
    : { access: 'upload-only', label: t('viewer.files.uploadOnly'), note, limit };
}

export function bindFileDrop(panel, getTarget, confirm) {
  const view = panel.ownerDocument.defaultView;
  let pageDrop;
  let timer;
  panel.addEventListener('dragover', event => {
    if (!getTarget() || !event.dataTransfer?.types.includes('Files')) return;
    event.preventDefault();
    event.dataTransfer.dropEffect = 'copy';
    panel.classList.add('dropping');
    clearTimeout(timer);
    timer = setTimeout(() => panel.classList.remove('dropping'), 160);
  });
  view.addEventListener('drop', event => {
    panel.classList.remove('dropping');
    const directory = getTarget();
    // Text drops and drops on a closed panel have no matching file event.
    if (!directory || !event.dataTransfer?.files.length) {
      pageDrop = undefined;
      return;
    }
    pageDrop = { directory: panel.contains(event.target) ? directory : undefined };
    if (pageDrop.directory) event.preventDefault();
  }, true);
  // Native drops may never reach the DOM. When they do, keep the directory
  // captured at drop time and reject a change before the paths arrive.
  view.mygo.on('viewer-file-drop', ({ paths, x, y }) => {
    const drop = pageDrop;
    pageDrop = undefined;
    const directory = getTarget();
    if (!directory || !paths.length || (drop && drop.directory !== directory)) return;
    if (panel.contains(panel.ownerDocument.elementFromPoint(x, y))) confirm(paths, directory);
  });
}
