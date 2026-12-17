import { t } from './i18n.js';

export function fileActions(location, ready, selectedCount = 0) {
  // Older servers only advertise the location and enforce access on each request.
  return {
    upload: ready && location?.permissions?.upload !== false,
    download: ready && location?.permissions?.download !== false && selectedCount > 0,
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

export function fileLocationNote(location) {
  if (!location?.root) return t('viewer.files.note.noRoot');
  return location.home ? t('viewer.files.note.home') : t('viewer.files.note.default');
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
