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

// MyGo includes the native tab bar in drop coordinates. Use the DOM event
// to decide where the drop landed, and the bridge only for local paths.
export function bindFileDrop(panel, getTarget, confirm) {
  const view = panel.ownerDocument.defaultView;
  let target;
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
    target = panel.contains(event.target) && event.dataTransfer?.files.length ? getTarget() : undefined;
    if (target) event.preventDefault();
  }, true);
  view.mygo.on('mygo:file-drop', ({ paths }) => {
    const directory = target;
    target = undefined;
    if (directory && directory === getTarget() && paths.length) confirm(paths, directory);
  });
}
