import { t } from './i18n.js';

export function fileActions(location, ready, selection) {
  // Older servers only advertise the location and enforce access on each request.
  return {
    upload: ready && location?.permissions?.upload !== false,
    download: ready && location?.permissions?.download !== false && !!selection?.regular,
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
