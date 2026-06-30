/* ===== Mech — Electron main process ===== */
const { app, BrowserWindow, ipcMain, dialog } = require('electron');
const { spawn } = require('child_process');
const path = require('path');
const fs = require('fs');
const http = require('http');

/* In dev: __dirname = Mech/app, ROOT = Mech/
   When packaged: extraResources are copied to resources/, so ROOT = resources/ */
const isPackaged = app.isPackaged;
const ROOT = isPackaged
  ? path.join(process.resourcesPath)
  : path.join(__dirname, '..');
const BACKEND_DIR = path.join(ROOT, 'backend');
const ASSETS_DIR = path.join(ROOT, 'Assets');

/* ---- persisted project root --------------------------------------------
   Store project_root in its OWN file (.project_root) so nothing in the
   Python backend can ever overwrite it. In dev, stores in Mech root.
   When packaged, stores in userData (always writable). */
const DATA_DIR = isPackaged ? app.getPath('userData') : ROOT;
const PROJECT_ROOT_FILE = path.join(DATA_DIR, '.project_root');
const APP_CFG = path.join(DATA_DIR, 'config.json');

/* On first packaged run, copy default config.json from resources to userData */
if (isPackaged && !fs.existsSync(APP_CFG)) {
  try {
    const defaultCfg = path.join(ROOT, 'config.json');
    if (fs.existsSync(defaultCfg)) fs.copyFileSync(defaultCfg, APP_CFG);
  } catch(_){}
}

function readSavedRoot(){
  try {
    // Primary: read from dedicated .project_root file
    if (fs.existsSync(PROJECT_ROOT_FILE)) {
      const saved = fs.readFileSync(PROJECT_ROOT_FILE, 'utf8').trim();
      if (saved && fs.existsSync(saved) && fs.statSync(saved).isDirectory()) return saved;
    }
    // Fallback: try config.json
    if (fs.existsSync(APP_CFG)) {
      const cfg = JSON.parse(fs.readFileSync(APP_CFG, 'utf8'));
      const saved = cfg && typeof cfg.project_root === 'string' ? cfg.project_root : '';
      if (saved && fs.existsSync(saved) && fs.statSync(saved).isDirectory()) return saved;
    }
  } catch(_){}
  return '';
}

function saveRoot(abs){
  try {
    // Write to dedicated file — nothing else touches this file
    fs.writeFileSync(PROJECT_ROOT_FILE, abs, 'utf8');
    process.env.MECH_ROOT = abs;
    return true;
  } catch(_){ return false; }
}

/* The effective startup root: a valid saved choice, else Mech's own folder. */
const STARTUP_ROOT = readSavedRoot() || ROOT;

/* allow intro music to autoplay without a user gesture (set before app is ready) */
app.commandLine.appendSwitch('autoplay-policy', 'no-user-gesture-required');
const BACKEND_PORT = 8771;
let py = null;
let win = null;

/* ---- spawn the python agent backend ---- */
function startBackend(){
  const script = path.join(BACKEND_DIR, 'server.py');
  const pyCmd = process.platform === 'win32' ? 'python' : 'python3';
  py = spawn(pyCmd, [script, '--port', String(BACKEND_PORT)], {
    cwd: BACKEND_DIR,
    env: { ...process.env, MECH_ROOT: STARTUP_ROOT },
    stdio: ['ignore', 'pipe', 'pipe']
  });
  py.stdout.on('data', d => console.log('[backend]', d.toString().trim()));
  py.stderr.on('data', d => console.error('[backend]', d.toString().trim()));
  py.on('exit', code => console.log('[backend] exited', code));
}

/* ---- kill the backend (and any children) so nothing orphans on quit ---- */
let killed = false;
function killBackend(){
  if (killed || !py) return;
  killed = true;
  const pid = py.pid;
  try { py.kill(); } catch(_){}
  if (process.platform === 'win32' && pid){
    // tree-kill: terminate the python process AND any child processes it spawned
    try { spawn('taskkill', ['/pid', String(pid), '/T', '/F'], { stdio:'ignore' }); } catch(_){}
  }
}

/* ---- tiny helper: POST/GET json to the local backend ---- */
/* in-flight chat request, if any — used so the renderer can interrupt it */
let inFlightReq = null;
function backend(method, route, payload){
  return new Promise((resolve, reject) => {
    const body = payload ? JSON.stringify(payload) : null;
    const req = http.request(
      { host:'127.0.0.1', port:BACKEND_PORT, path:route, method,
        headers:{ 'Content-Type':'application/json', ...(body?{'Content-Length':Buffer.byteLength(body)}:{}) } },
      res => { let data=''; res.on('data',c=>data+=c); res.on('end',()=>{
        if (inFlightReq === req) inFlightReq = null;
        try { resolve(JSON.parse(data || '{}')); } catch(e){ reject(e); } }); }
    );
    req.on('error', err => {
      if (inFlightReq === req) inFlightReq = null;
      reject(err);
    });
    req.setTimeout(600000, () => req.destroy(new Error('backend timeout')));
    if (body) req.write(body);
    req.end();
    // only /chat is cancellable from the renderer
    if (route === '/chat') inFlightReq = req;
  });
}

function abortInFlight(){
  if (inFlightReq){
    try { inFlightReq.destroy(new Error('aborted')); } catch(_){}
    inFlightReq = null;
    return true;
  }
  return false;
}

/* ---- ipc bridge used by the renderer (via preload) ---- */
ipcMain.handle('mech:chat', async (_e, messages, options) => backend('POST', '/chat', { messages, options: options || {} }));
ipcMain.handle('mech:abortChat', async () => abortInFlight());
ipcMain.handle('mech:assetsPath', async () => ASSETS_DIR);
ipcMain.handle('mech:projectRoot', async () => process.env.MECH_ROOT || '');
/* Change the project root at runtime. Validates the path exists and is a
   directory, writes it to process.env + config.json, and returns the new
   value so the renderer can refresh the chip without another round-trip. */
ipcMain.handle('mech:setProjectRoot', async (_e, newRoot) => {
  try {
    if (typeof newRoot !== 'string' || !newRoot.trim()){
      return { ok:false, error:'Empty path.' };
    }
    const abs = path.resolve(newRoot.trim());
    let stat;
    try { stat = fs.statSync(abs); }
    catch (e){ return { ok:false, error:`Path not found: ${abs}` }; }
    if (!stat.isDirectory()){
      return { ok:false, error:`Not a directory: ${abs}` };
    }
    process.env.MECH_ROOT = abs;
    /* Persist to Mech's OWN config.json (always present at ROOT) so the choice
       survives a restart. The previous code wrote into a config.json inside the
       chosen project folder and only if one already existed there, so the value
       was almost never saved and never restored — that's why the workspace dir
       didn't persist. saveRoot() fixes it; readSavedRoot() restores at launch. */
    saveRoot(abs);
    return { ok:true, projectRoot:abs };
  } catch (e){
    return { ok:false, error:(e && e.message) ? e.message : String(e) };
  }
});
/* Native folder picker (used by the change-project modal's "Browse" button). */
ipcMain.handle('mech:pickProjectRoot', async () => {
  if (!win) return { ok:false, error:'no window' };
  const r = await dialog.showOpenDialog(win, {
    title: 'Pick the project folder',
    properties: ['openDirectory', 'createDirectory'],
  });
  if (r.canceled || !r.filePaths || !r.filePaths.length){
    return { ok:false, canceled:true };
  }
  return { ok:true, path:r.filePaths[0] };
});
ipcMain.handle('mech:health', async () => {
  try { const r = await backend('GET', '/health'); return !!(r && r.ok); } catch { return false; }
});
ipcMain.handle('mech:models', async () => {
  // Always resolves with a structured result; the fallback chain lives in the backend.
  try {
    const r = await backend('GET', '/models');
    if (r && typeof r === 'object') return r;
    return { ok: false, models: [], endpoint: null, error: 'Models could not be retrieved (empty response).' };
  } catch (e) {
    return { ok: false, models: [], endpoint: null,
      error: 'Models could not be retrieved: ' + (e && e.message ? e.message : String(e)) };
  }
});
ipcMain.handle('mech:setModel', async (_e, model, provider) => {
  try {
    const body = { model };
    if (provider) body.provider = provider;  // route fallback (e.g. proxy) models correctly
    return await backend('POST', '/set-model', body);
  }
  catch (e) { return { ok:false, error:(e && e.message) ? e.message : String(e) }; }
});
ipcMain.handle('mech:getSettings', async () => {
  try { return await backend('GET', '/settings'); }
  catch (e) { return { ok:false, error:(e && e.message) ? e.message : String(e) }; }
});
ipcMain.handle('mech:saveSettings', async (_e, patch) => {
  try { return await backend('POST', '/settings', patch || {}); }
  catch (e) { return { ok:false, error:(e && e.message) ? e.message : String(e) }; }
});
ipcMain.handle('mech:balance', async () => {
  try { return await backend('GET', '/balance'); }
  catch (e) { return { ok:false, balance:null, free_only:false }; }
});
ipcMain.handle('mech:validateModel', async (_e, model, provider) => {
  try {
    const qs = `model=${encodeURIComponent(model)}${provider ? '&provider=' + encodeURIComponent(provider) : ''}`;
    return await backend('GET', `/validate-model?${qs}`);
  }
  catch (e) { return { ok:false, error:(e && e.message) ? e.message : String(e) }; }
});
ipcMain.handle('mech:status', async () => {
  try { return await backend('GET', '/status'); }
  catch (e) { return { ok:false, message:'', tool:'', file:'' }; }
});

function createWindow(){
  win = new BrowserWindow({
    width: 1100, height: 720, minWidth: 760, minHeight: 520,
    backgroundColor: '#000000', autoHideMenuBar: true, show: false,
    icon: path.join(ROOT, 'Assets', 'mech.png'),
    webPreferences: {
      preload: path.join(__dirname, 'preload.js'),
      contextIsolation: true, nodeIntegration: false,
      autoplayPolicy: 'no-user-gesture-required'
    }
  });
  win.loadFile(path.join(__dirname, 'renderer', 'intro.html'));
  win.once('ready-to-show', () => win.show());
}

app.whenReady().then(() => {
  startBackend();
  // give the backend a moment to bind the port, then open the window
  setTimeout(createWindow, 700);
  app.on('activate', () => { if (BrowserWindow.getAllWindows().length === 0) createWindow(); });
});

/* wire the orphan-proof tree-kill into EVERY exit path so the python backend
   (and the console it runs in) always dies with the app, never orphans */
app.on('window-all-closed', () => { killBackend(); if (process.platform !== 'darwin') app.quit(); });
app.on('before-quit', killBackend);
app.on('will-quit',  killBackend);
process.on('exit',   killBackend);
process.on('SIGINT', () => { killBackend(); process.exit(0); });
process.on('SIGTERM',() => { killBackend(); process.exit(0); });
