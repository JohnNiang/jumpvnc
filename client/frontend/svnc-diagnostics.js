import { t } from './i18n.js';

const stages = {
  'SVNC-5001': 'Confirmation',
  'SVNC-5002': 'Confirmation',
  'SVNC-5003': 'Confirmation',
  'SVNC-5004': 'Confirmation',
  'SVNC-0000': 'Connection',
  'SVNC-1001': 'Network',
  'SVNC-1002': 'Connection',
  'SVNC-1003': 'Gateway',
  'SVNC-1004': 'Handshake',
  'SVNC-2001': 'Auth',
  'SVNC-2002': 'Auth',
  'SVNC-2003': 'Auth',
  'SVNC-3001': 'Desktop',
  'SVNC-3002': 'Desktop',
  'SVNC-3003': 'Desktop',
  'SVNC-4001': 'Files',
  'SVNC-4002': 'Files'
};

// Never interpolate the SSH error, endpoint, username or launch ticket.
export function diagnose(transport, code, at = new Date()) {
  if (transport !== 'subsystem' || typeof code !== 'string' || !Object.hasOwn(stages, code)) return;
  const title = t('svnc.' + code);
  const hint = stages[code] === 'Files' ? '' : t('svnc.Hint.' + code);
  const message = [title, hint].filter(Boolean).join('\n');
  const rows = [
    [t('svnc.Code'), code],
    [t('svnc.Stage'), t('svnc.' + stages[code])],
    [t('svnc.Time'), at.toISOString().slice(0, 19).replace('T', ' ') + ' UTC'],
  ];
  return { title, hint, message, rows, text: ['JumpVNC Viewer', message, ...rows.map(row => row.join(': '))].join('\n') };
}

export function renderRows(list, diagnosis) {
  list.replaceChildren();
  for (const [name, value] of diagnosis?.rows || []) {
    const key = document.createElement('dt');
    const data = document.createElement('dd');
    key.textContent = name;
    data.textContent = value;
    list.append(key, data);
  }
}

export function renderDiagnosis(container, diagnosis, copy) {
  container.replaceChildren();
  container.hidden = !diagnosis;
  container.open = false;
  if (!diagnosis) return;
  const summary = document.createElement('summary');
  summary.textContent = t('svnc.Title');
  const list = document.createElement('dl');
  renderRows(list, diagnosis);
  const button = document.createElement('button');
  button.type = 'button';
  button.textContent = t('svnc.Copy');
  button.addEventListener('click', async () => {
    try {
      await copy(diagnosis.text);
      button.textContent = t('svnc.Copied');
    } catch {
      button.textContent = t('svnc.Manual');
    }
  });
  container.append(summary, list, button);
}
