import { getLocale, t } from './i18n.js';
import { errorText, isFileServiceDenied } from './backend-messages.js';
import { formatUploadLimit } from './file-location.js';

export function fileTransfers($, call, formatSize, onChange, refresh) {
  const area = $('transfer-area');
  const warning = $('upload-warning');
  const status = $('transfer-message');
  const bar = $('progress');
  const cancel = $('cancel-transfer');
  const retry = $('retry-transfer');
  const reason = $('transfer-error');
  let active;
  let last;

  function transferStatus(upload, running, { fileCount, error, canceled }) {
    if (running && !fileCount) return t('viewer.files.preparing');
    if (running) return upload ? t('viewer.files.uploading') : t('viewer.files.downloading');
    if (error) return upload ? t('viewer.files.uploadFailed') : t('viewer.files.downloadFailed');
    if (canceled) return upload ? t('viewer.files.uploadCanceled') : t('viewer.files.downloadCanceled');
    return upload ? t('viewer.files.uploadFinished') : t('viewer.files.downloadFinished');
  }

  function render(item) {
    const limit = item?.upload && item.result?.error && formatUploadLimit(item.result.maxUploadBytes);
    warning.hidden = !limit;
    area.hidden = !item || !!limit;
    if (!item) return;
    const { upload, result = {} } = item;
    const { count, skipped, fileCount, name, total, done, error } = result;
    const completed = fileCount ? t('viewer.files.completed', { count, fileCount })
      + (skipped ? t('viewer.files.skipped', { skipped }) : '') : '';
    if (limit) {
      $('upload-warning-title').textContent = t('viewer.files.limitExceeded', { size: limit });
      $('upload-warning-name').textContent = name;
      $('upload-warning-count').textContent = count || skipped ? completed
        : result.folder ? t('viewer.files.folderNotUploaded')
        : fileCount > 1 ? t('viewer.files.noneUploaded', { fileCount }) : t('viewer.files.notUploaded');
      return;
    }
    const running = item === active;
    const message = transferStatus(upload, running, result);
    if (status.textContent !== message) status.textContent = message;
    status.classList.toggle('error', !!error);
    $('transfer-count').textContent = completed;
    $('transfer-file').hidden = !name;
    $('transfer-name').textContent = $('transfer-name').title = name || '';
    $('transfer-size').textContent = running && total >= 0 ? formatSize(done) + ' / ' + formatSize(total) : '';
    // Keep the failed file and count visible. The panel already explains a service denial.
    const denied = isFileServiceDenied(error);
    area.classList.toggle('service-denied', denied);
    reason.hidden = !error || denied;
    reason.textContent = reason.hidden ? '' : errorText(error);
    bar.hidden = !running || !fileCount;
    if (!bar.hidden) {
      bar.max = fileCount;
      bar.value = count + skipped + (total > 0 ? Math.min(1, done / total) : 0);
    }
    retry.hidden = !result.retryID;
    cancel.hidden = !item.id || !running;
    cancel.disabled = !!item.canceling;
    cancel.textContent = item.canceling ? t('viewer.files.canceling')
      : upload ? t('viewer.files.cancelUpload') : t('viewer.files.cancelDownload');
  }

  async function start(method, args, target, upload = method !== 'Download') {
    if (active) return;
    const task = { target, upload };
    active = task;
    render(task);
    onChange();
    try {
      const result = await call(method, ...args, getLocale());
      if (active !== task) return;
      // Dismissing the native picker leaves the previous batch available.
      if (result.fileCount || result.canceled || result.error) last = { target, upload, result };
      // A folder can already exist on the server when its first file fails.
      if (upload && (result.count > 0 || result.folder && result.retryID)) refresh(target);
    } catch (error) {
      if (active !== task) return;
      last = { upload, result: { error } };
    } finally {
      if (active === task) {
        active = undefined;
        render(last);
        onChange();
      }
    }
  }

  cancel.addEventListener('click', async () => {
    const task = active;
    if (!task?.id || task.canceling) return;
    task.canceling = true;
    render(task);
    try {
      await call('CancelTransfer', task.id);
    } catch (error) {
      if (active !== task) return;
      task.canceling = false;
      render(task);
      window.alert(errorText(error));
    }
  });
  retry.addEventListener('click', () => {
    if (last?.result.retryID) return start('RetryTransfer', [last.result.retryID], last.target, last.upload);
  });

  return {
    start,
    get busy() { return !!active; },
    get reselectMethod() { return last?.result.folder ? 'UploadFolder' : 'UploadDialog'; },
    progress(p) {
      if (!active || !p.transferID || (active.id && active.id !== p.transferID)) return;
      active.id = p.transferID;
      active.result = p;
      render(active);
    },
    reset() {
      active = last = undefined;
      render();
    },
  };
}
