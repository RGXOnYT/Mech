/* ===== Mech — preload: safe IPC bridge exposed to the renderer ===== */
const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('mech', {
  chat:     (messages, options) => ipcRenderer.invoke('mech:chat', messages, options),
  abortChat:() => ipcRenderer.invoke('mech:abortChat'),
  health:   ()         => ipcRenderer.invoke('mech:health'),
  models:   ()         => ipcRenderer.invoke('mech:models'),
  setModel: (model, provider) => ipcRenderer.invoke('mech:setModel', model, provider),
  getSettings:  ()      => ipcRenderer.invoke('mech:getSettings'),
  saveSettings: (patch)  => ipcRenderer.invoke('mech:saveSettings', patch),
  balance:  ()         => ipcRenderer.invoke('mech:balance'),
  validateModel: (model, provider) => ipcRenderer.invoke('mech:validateModel', model, provider),
  status: () => ipcRenderer.invoke('mech:status'),
  assetsPath: () => ipcRenderer.invoke('mech:assetsPath'),
  projectRoot:    () => ipcRenderer.invoke('mech:projectRoot'),
  setProjectRoot: (p) => ipcRenderer.invoke('mech:setProjectRoot', p),
  pickProjectRoot:() => ipcRenderer.invoke('mech:pickProjectRoot'),
});