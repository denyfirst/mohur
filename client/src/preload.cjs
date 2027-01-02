// The window's only way to the engine: a handful of calls with plain values.
// No keys, files, paths or network access pass through here.
const { contextBridge, ipcRenderer } = require('electron');

const call = (name, arg) => ipcRenderer.invoke(name, arg).catch((e) => {
  throw new Error(String(e && e.message || e).replace(/^Error invoking remote method '[^']+': (Error: )?/, ''));
});

contextBridge.exposeInMainWorld('mohur', {
  state: (view) => call('state', { open: typeof view?.open === 'string' ? view.open : null, count: Number(view?.count) || 0 }),
  reopenedSeen: () => call('reopened-seen'),
  previewInvite: (text) => call('preview-invite', String(text)),
  join: (text) => call('join', String(text)),
  askToAdd: (text) => call('ask-to-add', String(text)),
  addedYet: () => call('added-yet'),
  forgetLink: () => call('forget-link'),
  joinAgain: () => call('join-again'),
  backToKept: () => call('back-to-kept'),
  devices: () => call('devices'),
  showCode: () => call('show-code'),
  codeAnswered: () => call('code-answered'),
  approveCode: () => call('approve-code'),
  cancelCode: () => call('cancel-code'),
  removeDevice: (id) => call('remove-device', Number(id)),
  dismissNotice: (id) => call('dismiss-notice', String(id)),
  send: (to, text) => call('send', { to: String(to), text: String(text) }),
  pickFile: (to) => call('pick-file', { to: String(to) }),
  sendPicked: (to, token) => call('send-picked', { to: String(to), token: String(token) }),
  cancelPicked: (token) => call('cancel-picked', { token: String(token) }),
  saveFile: (address, id) => call('save-file', { address: String(address), id: String(id) }),
  deleteForMe: (address, id, mine) => call('delete-for-me', { address: String(address), id: String(id), mine: mine === true }),
  refresh: () => call('refresh'),
  read: (address) => call('read', String(address)),
  block: (address) => call('block', String(address)),
  unblock: (address) => call('unblock', String(address)),
  report: (address, reason, note) => call('report', { address: String(address), reason: String(reason), note: String(note || '') }),
  policy: (name) => call('policy', String(name)),
  onUpdate: (cb) => { ipcRenderer.on('update', () => cb()); },
  onLink: (cb) => { ipcRenderer.on('link', () => cb()); },
});
