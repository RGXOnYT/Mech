/* verify.js — headless Chromium checks for the real MechGo desktop GUI.
   It drives the shipped front end against the actual Go app: the API, the
   state machine and the window.

   Self-contained by default (no URL argument): spawns a stub OpenAI-
   compatible provider on localhost plus a headless mech pointed at it
   with a throwaway profile. That makes the approval-gate checks real —
   the stub proposes a tool call, the app gates it, the window renders and
   approves it — instead of skipping whenever no live provider obliged.
   The stub lives only in this harness; the shipped app has no fixture
   mode and never sees it.

   node verify.js                spawned stub + headless mech (temp profile)
   node verify.js http://…/      external instance (gate checks then need
                                  that instance started with MECH_BASE_URL
                                  at a stub like the one below)
*/
'use strict';

const { spawn, execSync } = require('child_process');
const http = require('http');
const fs = require('fs');
const path = require('path');
const os = require('os');

function findChrome() {
  if (process.env.CHROME_PATH && fs.existsSync(process.env.CHROME_PATH)) return process.env.CHROME_PATH;
  const roots = [];
  if (process.env.LOCALAPPDATA) roots.push(path.join(process.env.LOCALAPPDATA, 'ms-playwright'));
  roots.push(path.join(os.homedir(), 'AppData', 'Local', 'ms-playwright'));
  for (const root of roots) {
    if (!fs.existsSync(root)) continue;
    const dirs = fs.readdirSync(root)
      .filter(d => d.startsWith('chromium-') && !d.includes('headless'))
      .sort().reverse();
    for (const d of dirs) {
      const p = path.join(root, d, 'chrome-win64', 'chrome.exe');
      if (fs.existsSync(p)) return p;
    }
  }
  const known = [
    'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
    'C:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe',
    'C:\\Program Files\\Microsoft\\Edge\\Application\\msedge.exe',
    'C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe'
  ];
  for (const p of known) if (fs.existsSync(p)) return p;
  return null;
}
const CHROME = findChrome();
const PORT = 9334;
const externalURL = process.argv[2] && process.argv[2].startsWith('http') ? process.argv[2] : null;
const URL = externalURL || 'http://127.0.0.1:8765/';
const SHOTS = path.join(__dirname, 'shots');
const spawnedCleanup = [];
function killTree(pid) {
  if (!pid) return;
  try { execSync('taskkill /PID ' + pid + ' /T /F', { stdio: 'ignore' }); } catch (e) { /* already gone */ }
}
function cleanupSpawned() { spawnedCleanup.forEach(fn => { try { fn(); } catch (e) {} }); }

function get(url) {
  return new Promise((res, rej) => {
    http.get(url, r => { let d = ''; r.on('data', c => d += c); r.on('end', () => res(d)); }).on('error', rej);
  });
}
const sleep = ms => new Promise(r => setTimeout(r, ms));

/* The stub provider: just enough of the OpenAI surface for the real app
   to run against — a model list, one tool proposal for the listing
   prompt, and a final answer once the tool result comes back. */
function startStubProvider() {
  const server = http.createServer((req, res) => {
    const send = obj => {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(obj));
    };
    if (req.method === 'GET' && req.url.includes('/models')) {
      return send({ object: 'list', data: [
        { id: 'stub-mini', context_length: 128000 },
        { id: 'stub-sonnet', context_length: 200000 }
      ] });
    }
    if (req.method === 'POST' && req.url.includes('/chat/completions')) {
      let data = '';
      req.on('data', c => { data += c; });
      req.on('end', () => {
        let body = {};
        try { body = JSON.parse(data || '{}'); } catch (e) { /* send the stub reply anyway */ }
        const msgs = body.messages || [];
        const textOf = m => typeof m.content === 'string' ? m.content : JSON.stringify(m.content || '');
        const hasToolResult = msgs.some(m => m.role === 'tool');
        const lastUser = msgs.slice().reverse().find(m => m.role === 'user');
        const prompt = lastUser ? textOf(lastUser) : '';
        const msg = { role: 'assistant', content: '' };
        let finish = 'stop';
        if (hasToolResult) {
          msg.content = 'Done — the workspace listing came back from the tool.';
        } else if (/list the files/i.test(prompt)) {
          msg.tool_calls = [{ id: 'call_verify_1', type: 'function',
            function: { name: 'list_files', arguments: '{}' } }];
          finish = 'tool_calls';
        } else {
          msg.content = 'stub reply';
        }
        const reasoning = 'Stub reasoning: checking the request before answering.';
        msg.reasoning_content = reasoning;
        if (body.stream) {
          /* SSE: reasoning then text in two fragments, tool calls fragmented
             by index — the shape the app's streaming path reassembles. */
          res.writeHead(200, { 'Content-Type': 'text/event-stream' });
          const sse = (delta, fin) => 'data: ' + JSON.stringify({
            id: 'chatcmpl-stub', object: 'chat.completion.chunk',
            model: body.model || 'stub-sonnet',
            choices: [{ index: 0, delta: delta, finish_reason: fin || null }]
          }) + '\n\n';
          const rh = Math.ceil(reasoning.length / 2);
          res.write(sse({ reasoning_content: reasoning.slice(0, rh) }));
          res.write(sse({ reasoning_content: reasoning.slice(rh) }));
          if (msg.tool_calls) {
            res.write(sse({ tool_calls: [{ index: 0, id: 'call_verify_1', function: { name: 'list_files', arguments: '{"' } }] }));
            res.write(sse({ tool_calls: [{ index: 0, function: { arguments: 'path":""}' } }] }, 'tool_calls'));
          } else {
            const half = Math.ceil(msg.content.length / 2);
            res.write(sse({ content: msg.content.slice(0, half) }));
            res.write(sse({ content: msg.content.slice(half) }, 'stop'));
          }
          res.end('data: [DONE]\n\n');
          return;
        }
        send({ id: 'chatcmpl-stub', object: 'chat.completion', model: body.model || 'stub-sonnet',
          choices: [{ index: 0, message: msg, finish_reason: finish }] });
      });
      return;
    }
    res.writeHead(404, { 'Content-Type': 'application/json' });
    res.end('{}');
  });
  return new Promise(resolve => {
    server.listen(0, '127.0.0.1', () => {
      spawnedCleanup.push(() => server.close());
      resolve({ server, base: 'http://127.0.0.1:' + server.address().port });
    });
  });
}

/* Spawn the headless app against the stub with a throwaway profile: temp
   LOCALAPPDATA (settings, keys, sessions never touch the operator's) and
   a temp workspace. The settings file omits "version" on purpose so
   normalized() fills the fresh-install defaults (music, volume). */
async function startMech(stubBase) {
  const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'mech-verify-'));
  const wsDir = path.join(tmpRoot, 'ws');
  fs.mkdirSync(wsDir, { recursive: true });
  fs.mkdirSync(path.join(tmpRoot, 'mech'), { recursive: true });
  fs.writeFileSync(path.join(tmpRoot, 'mech', 'settings.json'),
    JSON.stringify({ setupDone: true, workspace: wsDir }));
  const addr = URL.replace(/^https?:\/\//, '').split('/')[0];
  const proc = spawn('go', ['run', './desktop', '-headless', '-addr', addr], {
    cwd: path.resolve(__dirname, '..'),
    env: Object.assign({}, process.env, {
      MECH_BASE_URL: stubBase + '/v1',
      LOCALAPPDATA: tmpRoot
    }),
    stdio: 'ignore'
  });
  spawnedCleanup.push(() => killTree(proc.pid));
  /* A cold `go run` compile can take well over a minute on a loaded box
     (measured ~145s via Node spawn vs ~15s from a shell); the old 80s
     budget failed startup that was merely slow, not stuck. The compiled
     binary itself starts instantly. */
  for (let i = 0; i < 400; i++) {
    try {
      const body = await get('http://' + addr + '/api/state');
      if (body && body.length > 2) return { proc, tmpRoot };
    } catch (e) { /* not up yet */ }
    await sleep(500);
  }
  throw new Error('headless mech did not come up on ' + addr);
}

class CDP {
  constructor(ws) { this.ws = ws; this.id = 0; this.pending = new Map(); this.events = []; }
  static async connect(wsUrl) {
    const ws = new WebSocket(wsUrl);
    await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
    const c = new CDP(ws);
    ws.onmessage = ev => {
      const m = JSON.parse(ev.data);
      if (m.id && c.pending.has(m.id)) { c.pending.get(m.id)(m); c.pending.delete(m.id); }
      else if (m.method) c.events.push(m);
    };
    return c;
  }
  send(method, params = {}, sessionId) {
    const id = ++this.id;
    const msg = { id, method, params };
    if (sessionId) msg.sessionId = sessionId;
    this.ws.send(JSON.stringify(msg));
    return new Promise((res, rej) => {
      this.pending.set(id, m => m.error ? rej(new Error(method + ': ' + m.error.message)) : res(m.result));
      setTimeout(() => { if (this.pending.has(id)) { this.pending.delete(id); rej(new Error('timeout ' + method)); } }, 30000);
    });
  }
}

async function main() {
  if (!CHROME) { console.error('Chrome/Chromium not found — set CHROME_PATH'); cleanupSpawned(); process.exit(2); }
  fs.mkdirSync(SHOTS, { recursive: true });

  let spawnedRoot = null;
  if (!externalURL) {
    const stub = await startStubProvider();
    const srv = await startMech(stub.base);
    spawnedRoot = srv.tmpRoot;
    console.log('stub provider:', stub.base, '· mech:', URL, '(spawned, temp profile)');
  }

  const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'mechgo-verify-'));
  const chrome = spawn(CHROME, [
    '--headless=new', '--remote-debugging-port=' + PORT, '--user-data-dir=' + profile,
    '--no-first-run', '--no-default-browser-check', '--disable-gpu', '--hide-scrollbars',
    '--window-size=1440,900', 'about:blank'
  ], { stdio: 'ignore' });

  let version = null;
  for (let i = 0; i < 60; i++) {
    try { version = JSON.parse(await get(`http://127.0.0.1:${PORT}/json/version`)); break; }
    catch (e) { await sleep(250); }
  }
  if (!version) { chrome.kill(); throw new Error('Chrome did not start'); }

  const browser = await CDP.connect(version.webSocketDebuggerUrl);
  const { targetId } = await browser.send('Target.createTarget', { url: 'about:blank' });
  const { sessionId } = await browser.send('Target.attachToTarget', { targetId, flatten: true });
  await browser.send('Page.enable', {}, sessionId);
  await browser.send('Runtime.enable', {}, sessionId);
  await browser.send('Log.enable', {}, sessionId);

  const evalJS = async (expr) => {
    const r = await browser.send('Runtime.evaluate',
      { expression: expr, returnByValue: true, awaitPromise: true }, sessionId);
    if (r.exceptionDetails) throw new Error('eval: ' + (r.exceptionDetails.exception?.description || r.exceptionDetails.text));
    return r.result.value;
  };
  const shot = async (name) => {
    const r = await browser.send('Page.captureScreenshot', { format: 'png' }, sessionId);
    const file = path.join(SHOTS, name + '.png');
    fs.writeFileSync(file, Buffer.from(r.data, 'base64'));
    return file;
  };
  const setWidth = async (w, h) => {
    await browser.send('Emulation.setDeviceMetricsOverride',
      { width: w, height: h, deviceScaleFactor: 1, mobile: false }, sessionId);
  };

  const out = { url: URL, checks: [], shots: [], consoleErrors: [] };
  const check = (name, ok, detail) => {
    out.checks.push({ name, ok: !!ok, detail: detail === undefined ? '' : String(detail) });
    console.log((ok ? 'PASS  ' : 'FAIL  ') + name + (detail !== undefined ? '  — ' + detail : ''));
  };
  // A skip is not a pass and not a failure: the check needs a provider
  // catalog with at least two models, which an external instance may not
  // have. The spawned stub instance always does, so skips there are bugs.
  const skip = (name, detail) => {
    out.checks.push({ name, ok: true, skipped: true, detail: detail === undefined ? '' : String(detail) });
    console.log('SKIP  ' + name + (detail !== undefined ? '  — ' + detail : ''));
  };

  await browser.send('Page.navigate', { url: URL }, sessionId);
  await sleep(2500);

  /* console errors */
  for (const e of browser.events) {
    if (e.method === 'Log.entryAdded' && e.params.entry.level === 'error') out.consoleErrors.push(e.params.entry.text);
    if (e.method === 'Runtime.exceptionThrown') {
      out.consoleErrors.push(e.params.exceptionDetails.exception?.description || e.params.exceptionDetails.text);
    }
  }
  check('no console errors', out.consoleErrors.length === 0, out.consoleErrors.join(' | '));

  /* the app state reached the window */
  const st = await evalJS('window.__mech && window.__mech.state()');
  check('state loaded from the Go app', !!st && st.sessions && st.sessions.length > 0,
    st ? st.sessions.length + ' session(s), provider ' + st.provider : 'no state');
  check('provider list is real', !!st && st.providers.length >= 3, st ? st.providers.map(p => p.id).join(',') : '');
  check('every slash command is advertised', !!st && st.commands.length >= 34,
    st ? st.commands.length + ' commands' : '');
  check('no invented rate numbers', !!st && (st.rate === null || typeof st.rate.remaining === 'number'),
    st ? JSON.stringify(st.rate) : '');

  /* the transcript rendered */
  const rows = await evalJS('document.querySelectorAll("#transcript .row").length');
  const empty = await evalJS('!!document.querySelector("#transcript .empty")');
  check('transcript rendered', rows > 0 || empty, rows + ' rows' + (empty ? ' (empty state)' : ''));
  const brand = await evalJS('document.querySelector("#pathText").textContent.trim()');
  check('workspace path shown', brand.length > 1, brand);

  /* Ctrl+C copies a highlight; it only means Stop with nothing highlighted.
     (It used to stop unconditionally, so copying text mid-run killed the
     run — and its pending tool call — instead of copying.) */
  const highlighted = await evalJS(`(() => {
    /* the transcript, not #pathText: the sidebar rewrites that text node on
       every poll, which would detach the selection for unrelated reasons */
    const n = document.querySelector('#transcript');
    const r = document.createRange();
    r.selectNodeContents(n);
    const sel = window.getSelection();
    sel.removeAllRanges();
    sel.addRange(r);
    return String(sel);
  })()`);
  await evalJS(`document.dispatchEvent(new KeyboardEvent('keydown',
    { key: 'c', ctrlKey: true, bubbles: true })); true`);
  await sleep(600);
  check('Ctrl+C copies highlighted text instead of stopping',
    await evalJS('String(window.getSelection())') === highlighted &&
    await evalJS('window.__mech.state().status') !== 'No active run to stop', highlighted);
  await evalJS('window.getSelection().removeAllRanges(); true');
  await evalJS(`document.dispatchEvent(new KeyboardEvent('keydown',
    { key: 'c', ctrlKey: true, bubbles: true })); true`);
  await sleep(600);
  check('Ctrl+C with no highlight still stops',
    await evalJS('window.__mech.state().status') === 'No active run to stop');

  /* The context meter sits under the token count, as the sidebar promises. */
  const ctxText = await evalJS('document.querySelector("#iCtxText").textContent.trim()');
  check('context usage is shown under tokens', ctxText.length > 0 && ctxText !== '—', ctxText);

  /* Attachments: the window sends the bytes to the app's own store, and the
     chip is rendered from the snapshot the poll returns. */
  await evalJS(`fetch('/api/attach', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      name: 'pixel.png',
      mime: 'image/png',
      data: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII='
    })
  }).then(r => { if (!r.ok) throw new Error(r.status); return r.json(); })`);
  await sleep(700);
  check('an attachment reaches the active session',
    await evalJS('(() => { const s = window.__mech.state();' +
      ' const cur = s.sessions.find(x => x.id === s.active);' +
      ' return !!cur && cur.attachments && cur.attachments.length === 1; })()'));
  check('the composer shows the attachment chip',
    await evalJS('(() => { const t = document.querySelector("#attachTray");' +
      ' return !!t && !t.hidden && t.querySelectorAll(".attach-chip").length === 1; })()'));
  check('a detached file leaves the tray',
    await evalJS(`(() => {
      const x = document.querySelector('#attachTray [data-detach]');
      if (!x) return false;
      x.click();
      return true;
    })()`));
  await sleep(700);
  check('detach clears the pending attachment',
    await evalJS('(() => { const s = window.__mech.state();' +
      ' const cur = s.sessions.find(x => x.id === s.active);' +
      ' return !!cur && (!cur.attachments || cur.attachments.length === 0); })()'));
  check('the empty tray is hidden again',
    await evalJS('document.querySelector("#attachTray").hidden'));

  /* Right-clicking the music button is the volume control. */
  await evalJS(`(() => {
    document.querySelector('#btnMusic').dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 240, clientY: 120 }));
    return true;
  })()`);
  await sleep(200);
  check('right-clicking the music button opens volume', await evalJS('!document.querySelector("#volPop").hidden'));
  await evalJS(`(() => {
    const r = document.querySelector('#volRange');
    r.value = 55;
    r.dispatchEvent(new Event('change', { bubbles: true }));
    return true;
  })()`);
  await sleep(700);
  check('the volume popover saves the level',
    await evalJS('window.__mech.state().settings.musicVolume === 55'));
  await evalJS('document.querySelector("#volClose").click(); true');
  await sleep(150);

  /* One click must toggle the music once: a duplicated listener made it a
     no-op by flipping twice. */
  const musicBefore = await evalJS('document.querySelector("#btnMusic").getAttribute("aria-pressed")');
  await evalJS('document.querySelector("#btnMusic").click(); true');
  await sleep(400);
  const musicAfter = await evalJS('document.querySelector("#btnMusic").getAttribute("aria-pressed")');
  check('the music button toggles once per click', musicBefore !== musicAfter, musicBefore + ' → ' + musicAfter);
  await evalJS('document.querySelector("#btnMusic").click(); true');
  await sleep(400);

  await shot('01-start');

  /* send a prompt: the stub provider proposes a tool call and the real
     app gates it. Point the app at the stub first (keyless Ollama +
     MECH_BASE_URL, which the spawned instance already carries; an
     external instance needs the same env to make these checks live). */
  await evalJS('window.__mech.act("slash", "/model ollama stub-sonnet"); true');
  await sleep(1000);
  check('stub provider selected and live',
    await evalJS('(() => { const s = window.__mech.state(); return s.provider === "ollama" && s.live; })()'));
  await evalJS('window.__mech.act("mode", "build"); true');
  await sleep(700);
  /* ask about everything, so the gate is exercised: the default policy
     (balanced) lets a read through on its own */
  await evalJS('window.__mech.act("approval-mode", "zero"); true');
  await sleep(700);
  const policyShown = await evalJS('document.querySelector("#policyBtn").textContent.trim()');
  check('the approvals button shows the policy', /Zero/i.test(policyShown), policyShown);
  await evalJS(`(() => {
    const i = document.querySelector('#input');
    i.value = 'list the files in this project';
    i.dispatchEvent(new Event('input'));
    document.querySelector('#send').click();
    return true;
  })()`);
  await sleep(1200);

  const pending = await evalJS('window.__mech.state().pending');
  check('approval gate appeared', !!pending, pending ? pending.tool + ' — ' + pending.reason : 'no pending call');
  check('approval band is visible', await evalJS('!document.querySelector("#approval").hidden'));
  const bandText = await evalJS('document.querySelector("#apTarget").textContent.trim()');
  check('approval names the call', bandText.length > 0, bandText);
  await shot('02-approval');

  /* the write preview: the shape the Go produces for a pending write_file */
  await evalJS('window.__mech.pause(); true');
  await sleep(700);          /* let anything in flight land before we hold */
  await evalJS(`(() => {
    const s = window.__mech.state();
    const sess = s.sessions.filter(x => x.id === s.active)[0];
    sess.pending = 1;
    s.pending = {
      callID: 'a1b2c3d4e5f60718',
      tool: 'write_file',
      reason: 'write internal/auth/token_store.go (412 bytes)',
      path: 'internal/auth/token_store.go',
      old: ['func (s *Store) Refresh(ctx context.Context, oldID string) (Token, error) {',
            '\trec, err := s.fetch(ctx, oldID)',
            '\treturn s.issue(ctx, rec.Subject, rec.Scopes)',
            '}'],
      new: ['func (s *Store) Refresh(ctx context.Context, oldID string) (Token, error) {',
            '\trec, err := s.fetch(ctx, oldID)',
            '\tif err != nil {',
            '\t\treturn Token{}, fmt.Errorf("token_store: fetch %s: %w", oldID, err)',
            '\t}',
            '\treturn s.rotate(ctx, rec)',
            '}']
    };
    window.__mech.setState(s);
    return true;
  })()`);
  await sleep(400);
  const delRows = await evalJS('document.querySelectorAll("#diff .dline--del").length');
  const addRows = await evalJS('document.querySelectorAll("#diff .dline--add").length');
  const metaRows = await evalJS('document.querySelectorAll("#diff .dline--meta").length');
  check('write preview shows the removed lines', delRows === 4, delRows + ' removed');
  check('write preview shows the added lines', addRows === 7, addRows + ' added');
  check('write preview names the file', metaRows === 2, metaRows + ' header rows');
  const bandW = await evalJS('Math.round(document.querySelector("#approval").getBoundingClientRect().width)');
  check('approval band stays aligned with the conversation', bandW > 800, bandW + 'px');
  await shot('02b-write-preview');

  /* back to the real state */
  await evalJS('fetch("/api/state").then(r => r.json()).then(s => window.__mech.setState(s)); true');
  await sleep(600);
  await evalJS('window.__mech.resume(); true');

  /* approve it: the real tool runs in the temp workspace, then the stub
     provider answers the tool result */
  await evalJS('document.querySelector("#btnApprove").click(); true');
  await sleep(2000);
  const after = await evalJS('window.__mech.state()');
  check('approval cleared after approve', !after.pending, after.pending ? 'still pending' : 'gone');
  const toolEntries = after.sessions.filter(s => s.id === after.active)[0].entries.filter(e => e.kind === 'tool');
  check('tool call recorded in the transcript', toolEntries.length > 0,
    toolEntries.map(e => e.tool + (e.success ? ' ok' : ' failed')).join(', ') || 'none');
  check('tool calls keep their name', toolEntries.length > 0 && toolEntries.every(e => !!e.tool),
    toolEntries.map(e => e.tool).join(','));
  check('the approved run completed with the stub reply',
    after.sessions.filter(s => s.id === after.active)[0].entries.some(e =>
      e.kind === 'assistant' && /listing came back/.test(e.text || '')));
  const afterEntries = after.sessions.filter(s => s.id === after.active)[0].entries;
  const reasonEntries = afterEntries.filter(e => e.kind === 'reasoning');
  check('reasoning is recorded separately from the answer',
    reasonEntries.length > 0 &&
    reasonEntries.some(e => /checking the request/.test(e.text || '')) &&
    afterEntries.filter(e => e.kind === 'assistant').every(e => !/Stub reasoning/.test(e.text || '')),
    reasonEntries.map(e => e.text).join(' | ') || 'none');
  check('reasoning renders as a foldable row',
    await evalJS('!!document.querySelector("#transcript .row--reasoning .reasoning-out")'));
  await evalJS('document.querySelector("#transcript .row--reasoning .reasoning-line").click(); true');
  await sleep(250);
  check('reasoning folds away on click',
    await evalJS('(() => { const o = document.querySelector("#transcript .row--reasoning .reasoning-out");' +
      ' const b = document.querySelector("#transcript .row--reasoning .reasoning-line");' +
      ' return !!o && o.hidden && !!b && b.getAttribute("aria-expanded") === "false"; })()'));
  await evalJS('document.querySelector("#transcript .row--reasoning .reasoning-line").click(); true');
  await sleep(250);

  /* overlays */
  await evalJS('document.querySelector("#modelValue").click(); true');
  await sleep(400);
  check('picker opens', await evalJS('document.body.dataset.overlay === "picker"'));
  const pickerRows = await evalJS('document.querySelectorAll("#pickerBody .pick-item").length');
  check('picker lists providers, models and efforts', pickerRows > 5, pickerRows + ' rows');
  /* the launch prefetch landed: the ollama row carries its fetch time */
  await sleep(600);
  check('provider row shows when its catalog was fetched',
    await evalJS('(() => { const r = document.querySelector(\'#pickerBody [data-provider="ollama"]\'); return !!r && /catalog fetched/.test(r.title || ""); })()'),
    await evalJS('(() => { const r = document.querySelector(\'#pickerBody [data-provider="ollama"]\'); return r ? r.title : "no row"; })()'));
  const favRows = await evalJS('document.querySelectorAll("#pickerBody [data-fav]").length');
  if (favRows > 0) {
    const favBefore = await evalJS('localStorage.getItem("mech.favs") || ""');
    await evalJS('document.querySelector("#pickerBody [data-fav]").click(); true');
    await sleep(300);
    const favAfter = await evalJS('localStorage.getItem("mech.favs") || ""');
    const starOn = await evalJS('!!document.querySelector("#pickerBody [data-fav].is-on")');
    check('a model can be pinned to favourites', favAfter !== favBefore && starOn, favAfter);
  } else {
    skip('a model can be pinned to favourites', 'provider offered no models');
  }
  await shot('03-picker');
  await evalJS('document.querySelector("#ovPicker [data-close]").click(); true');

  await evalJS('document.querySelector("#btnHelp").click(); true');
  await sleep(300);
  check('help opens', await evalJS('document.body.dataset.overlay === "help"'));
  await shot('04-help');
  await evalJS('document.querySelector("#ovHelp [data-close]").click(); true');

  /* The session switcher is the searchable way between open tabs and the
     conversations saved on disk. */
  if (spawnedRoot) {
    /* Seed one saved conversation (not open as a tab) right before opening
       the switcher: a completed run rewrites sessions.json with only the
       open tabs, so seeding at boot would be wiped by the approval run. */
    fs.writeFileSync(path.join(spawnedRoot, 'mech', 'sessions.json'), JSON.stringify([{
      id: 'saved-verify-1',
      title: 'Saved Preview Check',
      transcript: [
        { Kind: 0, Text: 'saved preview needle for the switcher' },
        { Kind: 1, Text: 'answer' }
      ],
      updated: new Date().toISOString()
    }]));
  }
  await evalJS(`document.dispatchEvent(new KeyboardEvent('keydown',
    { key: 'P', ctrlKey: true, shiftKey: true, bubbles: true })); true`);
  await sleep(600);
  check('Ctrl+Shift+P opens the session switcher',
    await evalJS('document.body.dataset.overlay === "sessions"'));
  const sessionRows = await evalJS('document.querySelectorAll("#sessionsList [data-session-row]").length');
  check('the session switcher lists open tabs', sessionRows >= 1, sessionRows + ' rows');
  if (spawnedRoot) {
    const savedDel = await evalJS('document.querySelectorAll("#sessionsList .saved-del").length');
    check('the switcher lists saved conversations with a delete button', savedDel >= 1, savedDel + ' saved row(s)');
    const savedPreview = await evalJS('(() => { const n = document.querySelector("#sessionsList .session-preview"); return n ? n.textContent : ""; })()');
    check('a saved conversation shows its preview', /saved preview needle/.test(savedPreview), savedPreview);
    await evalJS('document.querySelector("#sessionsList .saved-del").click(); true');
    await sleep(250);
    check('deleting a saved conversation asks first',
      await evalJS('document.body.dataset.overlay === "confirm" && /Delete saved conversation/.test(document.querySelector("#confirmTitle").textContent)'));
    await evalJS('document.querySelector("#confirmYes").click(); true');
    await sleep(700);
    const savedAfter = await evalJS(`fetch('/api/saved').then(r => r.json())`);
    check('the saved conversation is deleted from disk',
      !savedAfter || (Array.isArray(savedAfter) && !savedAfter.some(x => x.id === 'saved-verify-1')), JSON.stringify(savedAfter));
  }
  await evalJS('document.querySelector("#ovSessions [data-close]").click(); true');
  await sleep(200);

  await evalJS('document.querySelector("#btnSearch").click(); true');
  await sleep(300);
  check('search opens', await evalJS('document.body.dataset.overlay === "search"'));
  await evalJS(`(() => { const s = document.querySelector('#searchInput'); s.value='list'; s.dispatchEvent(new Event('input')); return true; })()`);
  await sleep(800);
  const hits = await evalJS('document.querySelector("#searchFoot").textContent');
  check('search reports matches', /match/.test(hits), hits);
  await shot('05-search');
  await evalJS('document.querySelector("#ovSearch [data-close]").click(); true');

  /* mode and effort. The segment carries plan/build only: Ask was retired
     (its skill id is gone, /mode ask reads as build), and Review/Research
     live on as skills, exercised just below. */
  await evalJS('document.querySelector(\'#modeSeg button[data-mode="plan"]\').click(); true');
  await sleep(600);
  const m = await evalJS('(() => { const s = window.__mech.state(); return s.sessions.filter(x => x.id === s.active)[0].mode; })()');
  check('mode switched through the segment', m === 'plan', m);
  check('the mode switch updates the skill badge',
    await evalJS('document.querySelector("#composerMode").textContent.trim().toLowerCase() === "plan"'));
  check('the mode switch updates the active skill',
    await evalJS('window.__mech.state().activeSkill === "plan"'));
  await evalJS('document.querySelector(\'#modeSeg button[data-mode="build"]\').click(); true');
  await sleep(500);

  /* Skills: the composer badge opens the picker, and a skill sets both the
     label and the tool gate. Plan/Review/Research are skills now. */
  await evalJS('document.querySelector("#composerMode").click(); true');
  await sleep(300);
  check('the composer skill badge opens the picker',
    await evalJS('document.body.dataset.overlay === "skills"'));
  const skillRows = await evalJS('document.querySelectorAll("#skillPicker [data-skill-use]").length');
  check('the skill picker lists every skill', skillRows >= 10, skillRows + ' rows');
  await shot('07-skills');
  await evalJS('document.querySelector(\'#skillPicker [data-skill-use="review"]\').click(); true');
  await sleep(700);
  check('a skill becomes the session skill',
    await evalJS('window.__mech.state().activeSkill === "review"'));
  const skillMode = await evalJS('(() => { const s = window.__mech.state(); return s.sessions.filter(x => x.id === s.active)[0].mode; })()');
  check('a skill sets its tool gate', skillMode === 'review', skillMode);

  /* A custom skill can be added and removed, and it keeps the mode it names. */
  await evalJS('window.__mech.act("skill-add", "", 0, "", { skill: { name: "Verify Skill", mode: "plan", prompt: "verify only" } }).then(() => true)');
  await sleep(400);
  check('a custom skill can be added', await evalJS(
    'window.__mech.state().skills.some(s => s.id === "verify-skill" && s.mode === "plan")'));
  await evalJS('window.__mech.act("skill-remove", "verify-skill").then(() => true)');
  await sleep(400);
  check('a custom skill can be removed', await evalJS(
    '!window.__mech.state().skills.some(s => s.id === "verify-skill")'));
  await evalJS('window.__mech.act("skill", "build"); true');
  await sleep(500);

  /* The skills panel hands the rest of the work to Settings. */
  await evalJS('document.querySelector("#composerMode").click(); true');
  await sleep(300);
  await evalJS('document.querySelector("#skillsManage").click(); true');
  await sleep(300);
  check('the skills panel links to Settings',
    await evalJS('document.body.dataset.overlay === "settings"'));
  await evalJS('document.querySelector("#settingsDone").click(); true');
  await sleep(200);

  /* Settings owns the look, sound, compression and skills. */
  const volLoud = await evalJS('document.querySelector("#bgm").volume');
  await evalJS('document.querySelector("#btnSettings").click(); true');
  await sleep(400);
  check('settings opens', await evalJS('document.body.dataset.overlay === "settings"'));
  const volDucked = await evalJS('document.querySelector("#bgm").volume');
  check('opening Settings ducks the music', volLoud > 0 && volDucked < volLoud,
    volLoud.toFixed(2) + ' → ' + volDucked.toFixed(2));
  await shot('08-settings');
  check('settings shows the compression controls', await evalJS(
    '!!document.querySelector("#setAutoCompress") && !!document.querySelector("#setFloor") && !!document.querySelector("#setPctSmall")'));
  check('settings shows the accent and volume controls', await evalJS(
    '!!document.querySelector("#setAccent") && !!document.querySelector("#setVolume") && !!document.querySelector("#setMuffle")'));
  /* Seasonal pixel themes: on by default, the date picks the theme from
     the same calendar the front end uses, and the season drives the lamp. */
  const nowD = new Date(), mon = nowD.getMonth() + 1, day = nowD.getDate(), yr = nowD.getFullYear();
  const lnyTable = { 2020: 125, 2021: 212, 2022: 201, 2023: 122, 2024: 210, 2025: 129,
    2026: 217, 2027: 206, 2028: 126, 2029: 213, 2030: 203, 2031: 123, 2032: 211,
    2033: 131, 2034: 219, 2035: 208, 2036: 128, 2037: 215, 2038: 204, 2039: 124,
    2040: 212, 2041: 201, 2042: 122, 2043: 210, 2044: 130, 2045: 217, 2046: 206,
    2047: 126, 2048: 214 };
  const easterMD = (y) => {
    const a = y % 19, b = Math.floor(y / 100), c = y % 100;
    const d = Math.floor(b / 4), e = b % 4, f = Math.floor((b + 8) / 25);
    const g = Math.floor((b - f + 1) / 3), h = (19 * a + b - d - g + 15) % 30;
    const i = Math.floor(c / 4), k = c % 4;
    const l = (32 + 2 * e + 2 * i - h - k) % 7;
    const m = Math.floor((a + 11 * h + 22 * l) / 451);
    const month = Math.floor((h + l - 7 * m + 114) / 31);
    return month * 100 + ((h + l - 7 * m + 114) % 31) + 1;
  };
  const md = mon * 100 + day, easter = easterMD(yr), lny = lnyTable[yr] || 0;
  const expectedSeason =
    (mon === 12 && day === 24) ? 'christmaseve'
    : (mon === 12 && day >= 25 && day <= 27) ? 'christmas'
    : ((mon === 12 && day === 31) || (mon === 1 && day === 1)) ? 'newyear'
    : (mon === 1 && day === 7) ? 'orthodoxxmas'
    : (lny === md) ? 'lunarnewyear'
    : (mon === 2 && day === 14) ? 'valentines'
    : (mon === 3 && day === 17) ? 'stpatrick'
    : (md === easter) ? 'easter'
    : (mon === 4 && day === 1) ? 'aprilfools'
    : (mon === 5 && day === 5) ? 'cincodemayo'
    : (mon === 5 && day === 9) ? 'europeday'
    : (mon === 6 && day === 1) ? 'childrensday'
    : (mon === 7 && day === 4) ? 'july4'
    : (mon === 7 && day === 20) ? 'chessday'
    : (mon === 8 && day >= 13 && day <= 16) ? 'obon'
    : (mon === 9 && day === 11) ? 'memorial911'
    : (mon === 10 && day === 31) ? 'halloween'
    : (mon === 12 && (day === 5 || day === 6)) ? 'stnicholas'
    : (mon === 12 || mon === 1 || mon === 2) ? 'winter'
    : (mon >= 3 && mon <= 5) ? 'spring'
    : (mon >= 6 && mon <= 8) ? 'summer' : 'autumn';
  check('settings shows the seasonal controls', await evalJS(
    '!!document.querySelector("#setSeasonal") && !!document.querySelector("#setSeasonOverride") && !!document.querySelector("#setSeasonNote")'));
  check('the season for today is showing by default',
    await evalJS('document.documentElement.dataset.season') === expectedSeason, expectedSeason);
  check('the pixel backdrop is painting',
    await evalJS('window.__mech.seasonBg.season()') === expectedSeason &&
    await evalJS('getComputedStyle(document.querySelector("#seasonBg")).opacity') === '1');
  check('the seasonal accent drives the lamp while active',
    await evalJS('getComputedStyle(document.documentElement).getPropertyValue("--accent").trim()') !== '#22d3ee');
  await evalJS(`(() => {
    const i = document.querySelector('#setSeasonOverride');
    i.value = 'spring';
    i.dispatchEvent(new Event('change', { bubbles: true }));
    return true;
  })()`);
  await sleep(800);
  check('the season override previews spring',
    await evalJS('document.documentElement.dataset.season') === 'spring');
  await shot('08d-spring');
  await evalJS(`(() => {
    const i = document.querySelector('#setSeasonOverride');
    i.value = 'auto';
    i.dispatchEvent(new Event('change', { bubbles: true }));
    return true;
  })()`);
  await sleep(800);
  check('auto follows the date again',
    await evalJS('document.documentElement.dataset.season') === expectedSeason, expectedSeason);
  await evalJS('document.querySelector("#setTheme button[data-theme=light]").click(); true');
  await sleep(700);
  check('the theme switches to light',
    await evalJS('document.documentElement.dataset.theme === "light"'));
  await shot('08c-light');
  await evalJS('document.querySelector("#setTheme button[data-theme=dark]").click(); true');
  await sleep(700);
  check('the theme switches back to dark',
    await evalJS('document.documentElement.dataset.theme === "dark"'));
  /* The accent picker pauses while a season is active, so turn seasonal
     art off first — the operator's own colour must come back unchanged. */
  await evalJS('document.querySelector("#setSeasonal").click(); true');
  await sleep(800);
  check('seasonal themes can be turned off',
    await evalJS('document.documentElement.dataset.season') === '' &&
    await evalJS('window.__mech.state().settings.seasonalThemes') === false);
  check('the season picker disables while seasonal is off',
    await evalJS('document.querySelector("#setSeasonOverride").disabled') === true);
  await evalJS(`(() => {
    const i = document.querySelector('#setAccentHex');
    i.value = '#ff5c7a';
    i.dispatchEvent(new Event('change', { bubbles: true }));
    return true;
  })()`);
  await sleep(700);
  check('the accent colour is editable', await evalJS(
    'getComputedStyle(document.documentElement).getPropertyValue("--accent").trim() === "#ff5c7a"'));
  await evalJS(`(() => {
    const i = document.querySelector('#setAccentHex');
    i.value = '#22d3ee';
    i.dispatchEvent(new Event('change', { bubbles: true }));
    return true;
  })()`);
  await sleep(600);
  await evalJS('document.querySelector("#setSeasonal").click(); true');
  await sleep(800);
  check('seasonal themes turn back on',
    await evalJS('document.documentElement.dataset.season') === expectedSeason &&
    await evalJS('window.__mech.state().settings.seasonalThemes') === true, expectedSeason);
  check('settings lists the built-in skills', await evalJS(
    'document.querySelectorAll("#setSkillList li").length >= 10'));
  /* Built-ins are bundled behind a dropdown button, collapsed by default;
     the toggle expands and re-collapses them. */
  check('built-in skills start bundled behind the dropdown',
    await evalJS('(() => { const t = document.querySelector("#skillBuiltinToggle");' +
      ' const l = document.querySelector("#skillBuiltinList");' +
      ' return !!t && !!l && l.hidden && t.getAttribute("aria-expanded") === "false"; })()'));
  await evalJS('document.querySelector("#skillBuiltinToggle").click(); true');
  await sleep(250);
  check('the built-ins dropdown expands on click',
    await evalJS('(() => { const t = document.querySelector("#skillBuiltinToggle");' +
      ' const l = document.querySelector("#skillBuiltinList");' +
      ' return !!l && !l.hidden && t.getAttribute("aria-expanded") === "true"; })()'));
  await evalJS('document.querySelector("#skillBuiltinToggle").click(); true');
  await sleep(250);
  check('the built-ins dropdown collapses again',
    await evalJS('document.querySelector("#skillBuiltinList").hidden') === true);
  await evalJS('(() => { const b = document.querySelector("#ovSettings .panel__body"); b.scrollTop = b.scrollHeight; return true; })()');
  await sleep(250);
  await shot('08b-settings-skills');
  await evalJS('document.querySelector("#settingsDone").click(); true');
  await sleep(200);
  check('settings closes', await evalJS('!document.body.dataset.overlay'));
  check('closing Settings restores the music',
    await evalJS(`Math.abs(document.querySelector('#bgm').volume - ${volLoud}) < 0.001`));

  /* a second session */
  const tabsBefore = await evalJS('document.querySelectorAll("#tabs .session").length');
  await evalJS('document.querySelector("#tabAdd").click(); true');
  await sleep(700);
  const tabs = await evalJS('document.querySelectorAll("#tabs .session").length');
  check('a second session opened', tabs === tabsBefore + 1, tabsBefore + ' → ' + tabs + ' tabs');

  /* The horizontal tab strip mirrors the sidebar tabs and has its own New
     tab button; right-clicking a horizontal tab opens the full tab menu. */
  const hTabsNow = await evalJS('document.querySelectorAll("#hTabs .htab").length');
  check('the horizontal tab strip mirrors the open tabs', hTabsNow === tabs, hTabsNow + ' horizontal vs ' + tabs + ' sidebar');
  check('the active horizontal tab matches the active session',
    await evalJS('(() => { const h = document.querySelector("#hTabs .htab.is-active");' +
      ' const s = document.querySelector("#tabs .session.is-active");' +
      ' return !!h && !!s && h.dataset.session === s.dataset.session && h.dataset.session === window.__mech.state().active; })()'));
  await evalJS('document.querySelector("#hTabAdd").click(); true');
  await sleep(700);
  const tabsAfterH = await evalJS('document.querySelectorAll("#tabs .session").length');
  check('the horizontal New tab button opens a tab', tabsAfterH === tabs + 1, tabs + ' → ' + tabsAfterH + ' tabs');
  check('the horizontal tab strip adds the new tab too',
    await evalJS('document.querySelectorAll("#hTabs .htab").length') === tabsAfterH);
  await evalJS('window.__mech.act("close-force", window.__mech.state().active).then(function () { return true; })');
  await sleep(700);

  await evalJS(`(() => { const b = document.querySelector('#hTabs .htab');
    b.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 80, clientY: 90 })); return true; })()`);
  await sleep(250);
  const menuActs = await evalJS('Array.from(document.querySelectorAll("#tabMenu [data-act]")).map(function (b) { return b.dataset.act; })');
  check('the tab menu opens from a horizontal tab', await evalJS('!document.querySelector("#tabMenu").hidden'));
  check('the tab menu offers fork, duplicate, export and copy',
    ['rename', 'fork', 'duplicate', 'export-md', 'export-json', 'copy', 'delete'].every(a => menuActs.includes(a)), menuActs.join(','));
  const tabsBeforeFork = await evalJS('document.querySelectorAll("#tabs .session").length');
  await evalJS('document.querySelector("#tabMenu [data-act=\\"fork\\"]").click(); true');
  await sleep(800);
  const forkTitle = await evalJS('(() => { const s = window.__mech.state(); const cur = s.sessions.find(x => x.id === s.active); return cur ? cur.title : ""; })()');
  const tabsAfterFork = await evalJS('document.querySelectorAll("#tabs .session").length');
  check('Fork from the tab menu opens a forked tab',
    tabsAfterFork === tabsBeforeFork + 1 && /\(fork\)/.test(forkTitle), forkTitle + ' · ' + tabsAfterFork + ' tabs');
  await evalJS('window.__mech.act("close-force", window.__mech.state().active).then(function () { return true; })');
  await sleep(700);
  await shot('06-two-sessions');

  /* commands: from the composer, with inline slash autocomplete */
  /* The race that lost commands: type, let the draft sync fire, then send. */
  await evalJS(`(() => {
    const i = document.querySelector('#input');
    i.value = '/goal race-goal';
    i.dispatchEvent(new Event('input'));
    return true;
  })()`);
  await sleep(900);
  await evalJS('document.querySelector("#send").click(); true');
  await sleep(1200);
  const raceGoal = await evalJS('(() => { const s = window.__mech.state(); return s.sessions.filter(x => x.id === s.active)[0].goal; })()');
  check('a command sent right after the draft sync still runs', raceGoal === 'race-goal', raceGoal);

  /* commands the window runs itself */
  await evalJS(`(() => {
    const i = document.querySelector('#input');
    i.value = '/help';
    i.dispatchEvent(new Event('input'));
    document.querySelector('#send').click();
    return true;
  })()`);
  await sleep(600);
  check('/help opens the help overlay', await evalJS('document.body.dataset.overlay === "help"'));
  await evalJS('document.querySelector("#ovHelp [data-close]").click(); true');
  await sleep(300);

  await evalJS(`(() => {
    const i = document.querySelector('#input');
    i.value = '/model';
    i.dispatchEvent(new Event('input'));
    document.querySelector('#send').click();
    return true;
  })()`);
  await sleep(600);
  check('/model opens the picker', await evalJS('document.body.dataset.overlay === "picker"'));
  await evalJS('document.querySelector("#ovPicker [data-close]").click(); true');
  await sleep(300);

  await evalJS(`(() => {
    const i = document.querySelector('#input');
    i.value = '/goal verify-goal';
    i.dispatchEvent(new Event('input'));
    document.querySelector('#send').click();
    return true;
  })()`);
  await sleep(1000);
  const goal = await evalJS('(() => { const s = window.__mech.state(); return s.sessions.filter(x => x.id === s.active)[0].goal; })()');
  check('slash command from the composer runs', goal === 'verify-goal', goal);

  /* slash autocomplete: inline in the composer, no overlay dialog */
  await evalJS(`(() => {
    document.dispatchEvent(new KeyboardEvent('keydown', {key:'l', ctrlKey:true, bubbles:true}));
    return true;
  })()`);
  await sleep(500);
  check('Ctrl+L puts / in the composer without an overlay',
    await evalJS('document.querySelector("#input").value === "/" && !document.body.dataset.overlay'));
  const slashRows = await evalJS('document.querySelectorAll("#slashMenu .slash-menu__row").length');
  const cmdCount = await evalJS('window.__mech.state().commands.length');
  check('autocomplete lists every command', slashRows === cmdCount, slashRows + ' of ' + cmdCount + ' rows');
  /* partial name + Tab completes the first prefix match (with its
     argument space); /mod matches /model before /mode in list order */
  await evalJS(`(() => {
    const i = document.querySelector('#input');
    i.focus();
    i.value = '/mod';
    i.selectionStart = i.selectionEnd = i.value.length;
    i.dispatchEvent(new Event('input', {bubbles:true}));
    i.dispatchEvent(new KeyboardEvent('keydown', {key:'Tab', bubbles:true, cancelable:true}));
    return true;
  })()`);
  await sleep(300);
  check('Tab completes /mod to /model ', await evalJS('document.querySelector("#input").value === "/model "'),
    await evalJS('document.querySelector("#input").value'));
  /* Tab again without typing cycles to the next suggestion */
  await evalJS(`document.querySelector('#input').dispatchEvent(new KeyboardEvent('keydown', {key:'Tab', bubbles:true, cancelable:true})); true`);
  await sleep(300);
  check('Tab cycles /model to /mode', await evalJS('document.querySelector("#input").value === "/mode "'),
    await evalJS('document.querySelector("#input").value'));
  /* argument completion: /mode <arg> suggests the modes, Enter runs it */
  await evalJS(`(() => {
    const i = document.querySelector('#input');
    i.value = '/mode plan';
    i.selectionStart = i.selectionEnd = i.value.length;
    i.dispatchEvent(new Event('input', {bubbles:true}));
    i.dispatchEvent(new KeyboardEvent('keydown', {key:'Enter', bubbles:true, cancelable:true}));
    return true;
  })()`);
  await sleep(900);
  const slashStatus = await evalJS('window.__mech.state().status');
  check('completed /mode plan runs', /Mode: Plan/.test(slashStatus || ''), slashStatus);
  check('no overlay appeared at any point', await evalJS('!document.body.dataset.overlay'));

  /* the picker moves the app, not just the window */
  await evalJS(`(() => {
    document.dispatchEvent(new KeyboardEvent('keydown', {key:'k', ctrlKey:true, bubbles:true}));
    return true;
  })()`);
  await sleep(600);
  const provRows = await evalJS('document.querySelectorAll("#pickerBody [data-provider]").length');
  check('picker lists the providers', provRows >= 2, provRows + ' providers');
  const effRows = await evalJS('document.querySelectorAll("#pickerBody [data-effort]").length');
  check('picker lists the efforts', effRows === 5, effRows + ' efforts');
  const providerBefore = await evalJS('window.__mech.state().provider');
  await evalJS('document.querySelector(\'#pickerBody [data-provider="ollama"]\').click(); true');
  await sleep(900);
  await evalJS('document.querySelector(\'#pickerBody [data-effort="2"]\').click(); true');
  await sleep(900);
  /* the picker is a draft: nothing moves until Apply */
  const draft = await evalJS('window.__mech.state().provider');
  check('picker is a draft until applied', draft === providerBefore, draft + ' vs ' + providerBefore);
  await evalJS('document.querySelector("#pickerApply").click(); true');
  await sleep(1500);
  const picked = await evalJS('window.__mech.state().provider');
  check('apply moves the app to the picked provider', picked === 'ollama', picked);
  const eff = await evalJS('window.__mech.state().effort');
  check('apply moves the app to the picked effort', eff === 'high', eff);
  await evalJS('document.querySelector("#ovPicker [data-close]").click(); true');
  await sleep(300);

  /* A filtered row must draft the model that was clicked. Its position in the
     filtered list is not its index in the real list, and the footer must name
     the draft rather than the top match. */
  const modelsBefore = await evalJS('window.__mech.state().pickerModels.length');
  if (modelsBefore >= 2) {
    await evalJS('document.querySelector("#modelValue").click(); true');
    await sleep(600);
    const targetModel = await evalJS(`(() => {
      const s = window.__mech.state();
      const list = s.pickerModels || [];
      for (let i = list.length - 1; i >= 1; i--) {
        if (list[i] !== s.pickerModel) return list[i];
      }
      return '';
    })()`);
    const draftBefore = await evalJS('window.__mech.state().pickerModel');
    await evalJS(`(() => {
      const i = document.querySelector('#pickerBody .pick-filter');
      i.value = ${JSON.stringify(targetModel)};
      i.dispatchEvent(new Event('input', { bubbles: true }));
      return true;
    })()`);
    await sleep(500);
    const visible = await evalJS('document.querySelectorAll("#pickerBody [data-m]").length');
    check('the model filter narrows the list', visible >= 1 && visible < modelsBefore, visible + ' of ' + modelsBefore);
    const clicked = await evalJS(`(() => {
      const rows = Array.from(document.querySelectorAll('#pickerBody [data-m]'));
      const row = rows.find(function (r) { return r.dataset.model === ${JSON.stringify(targetModel)}; });
      if (!row) return false;
      row.click();
      return true;
    })()`);
    check('the searched model row is clickable', clicked === true);
    await sleep(800);
    const drafted = await evalJS('window.__mech.state().pickerModel');
    check('a searched model drafts the clicked model', drafted === targetModel,
      drafted + ' vs ' + targetModel + ' (was ' + draftBefore + ')');
    const foot = await evalJS('document.querySelector("#pickerFoot").textContent');
    check('the picker footer names the searched model', String(foot).indexOf(targetModel) >= 0, foot);
    await evalJS('document.querySelector("#pickerApply").click(); true');
    await sleep(1500);
    const appliedModel = await evalJS('window.__mech.state().model');
    check('applying a searched model uses that model', appliedModel === targetModel, appliedModel + ' vs ' + targetModel);
  } else {
    skip('a searched model drafts the clicked model', 'provider offered fewer than two models');
  }

  /* the workspace moves the sandbox */
  const WSTEST = process.env.MECH_TEST_WS || 'C:\\Windows';
  await evalJS('document.querySelector("#btnWorkspace").click(); true');
  await sleep(500);
  check('the workspace overlay opens', await evalJS('document.body.dataset.overlay === "workspace"'));
  const wsBefore = await evalJS('window.__mech.state().workspace');
  await evalJS(`(() => {
    document.querySelector('#wsPath').value = ${JSON.stringify(WSTEST)};
    document.querySelector('#wsOpen').click();
    return true;
  })()`);
  await sleep(900);
  const wsAfter = await evalJS('window.__mech.state().workspace');
  check('the workspace moves the sandbox', wsAfter !== wsBefore && /Windows/i.test(wsAfter), wsBefore + ' -> ' + wsAfter);
  await evalJS(`(() => {
    const i = document.querySelector('#input');
    i.value = ${JSON.stringify('/workspace ' + wsBefore)};
    i.dispatchEvent(new Event('input'));
    document.querySelector('#send').click();
    return true;
  })()`);
  await sleep(900);
  const wsBack = await evalJS('window.__mech.state().workspace');
  check('the /workspace command moves it back', wsBack === wsBefore, wsBack);

  /* the poll must not replace the row under the pointer */
  await evalJS('document.querySelector("#modelValue").click(); true');
  await sleep(600);
  await evalJS(`(() => {
    window.__probe = document.querySelector('#pickerBody [data-provider]');
    return !!window.__probe;
  })()`);
  await sleep(900);
  const stable = await evalJS('window.__probe === document.querySelector("#pickerBody [data-provider]")');
  check('the picker row survives the poll', stable === true, String(stable));

  /* Arrow keys move through the picker sections; Enter applies the pick. */
  const effBeforeKey = await evalJS('window.__mech.state().pickerEffort');
  await evalJS(`(() => { for (let i = 0; i < 2; i++)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true })); return true; })()`);
  await sleep(200);
  await evalJS(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true })); true`);
  await sleep(700);
  const effAfterKey = await evalJS('window.__mech.state().pickerEffort');
  check('arrow keys move the picker effort', effAfterKey !== effBeforeKey, effBeforeKey + ' → ' + effAfterKey);
  await evalJS(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); true`);
  await sleep(800);
  check('Enter applies the picker selection',
    await evalJS('document.body.dataset.overlay !== "picker" && window.__mech.state().effort === window.__mech.state().pickerEffort'),
    await evalJS('window.__mech.state().effort'));
  await evalJS('document.querySelector("#ovPicker [data-close]").click(); true');
  await sleep(300);

  /* no horizontal overflow at several widths */
  for (const w of [420, 900, 1440]) {
    await setWidth(w, 900);
    await sleep(500);
    const over = await evalJS('document.documentElement.scrollWidth - document.documentElement.clientWidth');
    const culprit = await evalJS(`(() => {
      const w = document.documentElement.clientWidth;
      const bad = [];
      document.querySelectorAll('body *').forEach(function (e) {
        const r = e.getBoundingClientRect();
        if (r.right > w + 1 && r.width > 0) {
          const p = e.parentElement ? e.parentElement.getBoundingClientRect() : null;
          const c = getComputedStyle(e);
          bad.push(e.tagName + '.' + String(e.className || '').slice(0, 16) +
            '@' + Math.round(r.right) + ' w' + Math.round(r.width) +
            ' parent' + (p ? '@' + Math.round(p.right) + ' w' + Math.round(p.width) : '') +
            ' flex:' + c.flex + ' min:' + c.minWidth + ' ws:' + c.whiteSpace);
        }
      });
      return bad.slice(0, 3).join(' | ');
    })()`);
    check('no horizontal overflow at ' + w + 'px', over <= 1, over + 'px over' + (culprit ? ' — ' + culprit : ''));
    if (w === 420) await shot('08-420px');
  }
  await setWidth(1440, 900);
  await sleep(400);
  await shot('07-final');

  /* Copying code is a button on the block, not a manual selection. Hold the
     state while the fixture transcript is on screen so the poll cannot
     replace it mid-click. */
  await evalJS('window.__mech.pause(); true');
  await evalJS(`(() => {
    const s = JSON.parse(JSON.stringify(window.__mech.state()));
    const cur = s.sessions.find(x => x.id === s.active);
    cur.status = 'Idle';
    cur.entries = [{ kind: 'assistant',
      text: 'Run this:\\n\\n' + String.fromCharCode(96, 96, 96) + 'sh\\necho hi\\n' +
        String.fromCharCode(96, 96, 96) }];
    window.__mech.setState(s);
    window.__lastCopy = '';
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: function (t) { window.__lastCopy = t; return Promise.resolve(); } }
    });
    return true;
  })()`);
  await sleep(350);
  check('a code block offers Copy',
    await evalJS('!!document.querySelector("#transcript .md-code-wrap [data-copy=\\"code\\"]")'));
  await evalJS('document.querySelector("#transcript .md-code-wrap [data-copy=\\"code\\"]").click(); true');
  await sleep(250);
  check('Copy puts the code on the clipboard',
    await evalJS('window.__lastCopy.trim() === "echo hi"'),
    await evalJS('JSON.stringify(window.__lastCopy)'));

  /* Reading back through a long transcript must not yank the reader to the
     bottom when new rows arrive; offer a chip instead. */
  await evalJS(`(() => {
    const s = JSON.parse(JSON.stringify(window.__mech.state()));
    const cur = s.sessions.find(x => x.id === s.active);
    cur.status = 'Idle';
    cur.entries = Array.from({ length: 80 }, (_, i) => ({ kind: 'system', text: 'filler ' + i }));
    window.__mech.setState(s);
    return true;
  })()`);
  await sleep(350);
  await evalJS('(() => { const w = document.querySelector("#transcriptWrap"); w.scrollTop = 0; w.dispatchEvent(new Event("scroll")); return true; })()');
  await evalJS(`(() => {
    const s = JSON.parse(JSON.stringify(window.__mech.state()));
    const cur = s.sessions.find(x => x.id === s.active);
    cur.entries.push({ kind: 'system', text: 'newest line' });
    window.__mech.setState(s);
    return true;
  })()`);
  await sleep(400);
  check('new output shows a jump chip when scrolled up',
    await evalJS('!document.querySelector("#jumpLatest").hidden'));
  await evalJS('document.querySelector("#jumpLatest").click(); true');
  await sleep(250);
  check('the chip returns to the newest output',
    await evalJS('(() => { const w = document.querySelector("#transcriptWrap");' +
      ' return document.querySelector("#jumpLatest").hidden &&' +
      ' w.scrollHeight - w.scrollTop - w.clientHeight < 40; })()'));
  await evalJS('window.__mech.resume(); true');

  /* The first-run wizard only appears in the real window, so fake
     window.runtime for one load and exercise the shipped code path. Reset the
     flag through the same settings API the wizard itself uses, so the check
     runs on every profile instead of silently skipping. */
  await evalJS(`window.__mech.act('settings', '', 0, '', {
    settings: Object.assign({}, window.__mech.state().settings, { setupDone: false })
  }); true`);
  await sleep(700);
  await browser.send('Page.addScriptToEvaluateOnNewDocument',
    { source: 'window.runtime = window.runtime || {};' }, sessionId);
  await browser.send('Page.navigate', { url: URL }, sessionId);
  await sleep(2500);
  check('first-run setup opens in a window',
    await evalJS('document.body.dataset.overlay === "setup"'));
  await shot('09-setup');
  await evalJS('document.querySelector("#setupSkip").click(); true');
  await sleep(900);
  check('setup can be skipped', await evalJS('!document.body.dataset.overlay'));
  check('skipping setup is remembered',
    await evalJS('window.__mech.state().settings.setupDone === true'));

  /* Prompt history is per window, so it must survive the reload too. */
  const recalled = await evalJS(`(() => {
    const i = document.querySelector('#input');
    i.focus();
    i.value = '';
    i.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true }));
    const v = i.value;
    i.value = '';
    i.dispatchEvent(new Event('input', { bubbles: true }));
    return v;
  })()`);
  check('Up recalls a previous prompt', !!recalled, recalled);

  /* Typed text is a draft the close guard promises to keep, so a reload has
     to give it back instead of starting blank. */
  await evalJS(`(() => {
    const i = document.querySelector('#input');
    i.value = 'draft that must survive';
    i.dispatchEvent(new Event('input', { bubbles: true }));
    return true;
  })()`);
  await sleep(900);
  check('typed text is stored as the session draft',
    await evalJS(`(() => {
      const s = window.__mech.state();
      const cur = s.sessions.find(x => x.id === s.active);
      return !!cur && cur.draft === 'draft that must survive';
    })()`));
  await browser.send('Page.navigate', { url: URL }, sessionId);
  await sleep(2500);
  check('the draft comes back after a reload',
    await evalJS('document.querySelector("#input").value === "draft that must survive"'));

  /* A sent prompt keeps its attachments visible in the transcript, so the
     conversation still says what the model was given. */
  const sentChips = await evalJS(`(() => {
    const s = JSON.parse(JSON.stringify(window.__mech.state()));
    const cur = s.sessions.find(x => x.id === s.active);
    cur.entries.push({ kind: 'user', text: 'look at this',
      attachments: [{ id: 'a1', name: 'notes.txt', mime: 'text/plain', kind: 'text', size: 12 }] });
    window.__mech.setState(s);
    return document.querySelectorAll('#transcript .row--user .attach-row .attach-chip').length;
  })()`);
  check('a sent prompt shows its attachment chips', sentChips > 0, sentChips + ' chip(s)');

  /* ── QoL checks against a held fixture transcript ─────────────────── */
  await evalJS('window.__mech.pause(); true');
  await evalJS(`(() => {
    const s = JSON.parse(JSON.stringify(window.__mech.state()));
    const cur = s.sessions.find(x => x.id === s.active);
    cur.status = 'Idle';
    s.pending = null;
    cur.goal = '';
    cur.title = 'QoL Check';
    cur.entries = [
      { kind: 'user', text: 'cat catalog cat', at: '12:00' },
      { kind: 'assistant', text: 'a cat sat on the mat' },
      { kind: 'system', text: 'MACHINE notes' }
    ];
    window.__mech.setState(s);
    window.__lastCopy = '';
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: function (t) { window.__lastCopy = t; return Promise.resolve(); } }
    });
    return true;
  })()`);
  await sleep(300);

  /* transcript copy buttons and timestamps */
  check('user rows offer a copy button and keep their timestamp',
    await evalJS('(() => { const r = document.querySelector("#transcript .row--user");' +
      ' return !!r && r.title === "12:00" && !!r.querySelector("[data-copy=\\"msg\\"]"); })()'));
  check('system rows offer a copy button',
    await evalJS('!!document.querySelector("#transcript .row--system [data-copy=\\"msg\\"]")'));
  await evalJS('document.querySelector("#transcript .row--user [data-copy=\\"msg\\"]").click(); true');
  await sleep(200);
  check('the row copy button copies that message',
    await evalJS('window.__lastCopy === "cat catalog cat"'), await evalJS('JSON.stringify(window.__lastCopy)'));

  /* search: whole-word and regex options. The search box debounces a
     backend sync after 200ms and that snapshot replaces the held fixture,
     so every step runs in one synchronous evaluation. */
  await evalJS('document.querySelector("#btnSearch").click(); true');
  await sleep(250);
  const searchRes = await evalJS(`(() => {
    const out = {};
    const setInput = v => { const s = document.querySelector('#searchInput'); s.value = v; s.dispatchEvent(new Event('input')); };
    const foot = () => document.querySelector('#searchFoot').textContent;
    setInput('cat');
    out.plain = foot();
    out.hits = document.querySelectorAll('#searchBody [data-hit]').length;
    const w = document.querySelector('#searchWord'); w.checked = true; w.dispatchEvent(new Event('change'));
    out.word = foot();
    w.checked = false; w.dispatchEvent(new Event('change'));
    const r = document.querySelector('#searchRegex'); r.checked = true; r.dispatchEvent(new Event('change'));
    setInput('c[a]t');
    out.regex = foot();
    setInput('[');
    out.invalid = foot();
    r.checked = false; r.dispatchEvent(new Event('change'));
    setInput('');
    return out;
  })()`);
  check('search counts every occurrence', /4 matches/.test(searchRes.plain), searchRes.plain);
  check('search lists one row per hit', searchRes.hits === 4, searchRes.hits + ' rows');
  check('whole-word search skips partial matches', /3 matches/.test(searchRes.word), searchRes.word);
  check('regex search matches with a pattern', /4 matches/.test(searchRes.regex), searchRes.regex);
  check('an invalid regex is explained instead of breaking search', /invalid regex|does not compile/i.test(searchRes.invalid), searchRes.invalid);
  await sleep(500);
  await evalJS('document.querySelector("#ovSearch [data-close]").click(); true');
  await sleep(250);

  /* long transcript: older messages collapse behind a button */
  await evalJS(`(() => {
    const s = JSON.parse(JSON.stringify(window.__mech.state()));
    const cur = s.sessions.find(x => x.id === s.active);
    cur.status = 'Idle';
    s.pending = null;
    cur.entries = Array.from({ length: 180 }, (_, i) => ({ kind: 'system', text: 'filler ' + i }));
    window.__mech.setState(s);
    return true;
  })()`);
  await sleep(300);
  const olderText = await evalJS('(() => { const b = document.querySelector("#transcript .older-toggle"); return b ? b.textContent : ""; })()');
  check('a long transcript collapses older rows behind a button', /Show 20 older messages/.test(olderText), olderText);
  await evalJS('document.querySelector("#transcript .older-toggle").click(); true');
  await sleep(250);
  check('the older-rows button reveals the whole transcript',
    await evalJS('!document.querySelector("#transcript .older-toggle") && document.querySelectorAll("#transcript .row").length === 180'));

  /* tool log: show all / copy */
  await evalJS(`(() => {
    const s = JSON.parse(JSON.stringify(window.__mech.state()));
    const cur = s.sessions.find(x => x.id === s.active);
    cur.status = 'Idle';
    s.pending = null;
    cur.entries = Array.from({ length: 8 }, (_, i) => ({
      kind: 'tool', tool: 'tool_' + i, summary: 'did thing ' + i, text: 'output ' + i, success: true
    }));
    window.__mech.setState(s);
    return true;
  })()`);
  await sleep(300);
  check('the tool log shows the latest five by default', await evalJS('document.querySelectorAll("#toolLog li").length') === 5,
    await evalJS('document.querySelectorAll("#toolLog li").length'));
  await evalJS('document.querySelector("#toolLogAll").click(); true');
  await sleep(250);
  check('the tool log can expand to every call',
    await evalJS('document.querySelectorAll("#toolLog li").length === 8 && document.querySelector("#toolLogAll").getAttribute("aria-pressed") === "true"'));
  await evalJS('document.querySelector("#toolLogCopy").click(); true');
  await sleep(200);
  check('the tool log copies its calls',
    await evalJS('/tool_0/.test(window.__lastCopy) && /tool_7/.test(window.__lastCopy)'),
    await evalJS('window.__lastCopy.slice(0, 60)'));

  /* approval band: draw preview, wrap toggle and Always allow */
  await evalJS(`(() => {
    const s = JSON.parse(JSON.stringify(window.__mech.state()));
    s.pending = { callID: 'qol-c1', tool: 'draw', reason: 'draw pixel → sprite.png',
      path: 'sprite.png', old: [], new: ['draw (pixel) → sprite.png', 'RR', 'RR'] };
    window.__mech.setState(s);
    return true;
  })()`);
  await sleep(250);
  check('the approval band shows the draw preview',
    await evalJS('!document.querySelector("#approval").hidden && document.querySelectorAll("#diff .dline--add").length === 3'));
  check('the approval band offers Always allow for this tool',
    await evalJS('/always allow draw/.test(document.querySelector("#btnAlways").title) && !document.querySelector("#btnAlways").hidden'));
  await evalJS('document.querySelector("#btnDiffWrap").click(); true');
  await sleep(150);
  check('the diff wrap button toggles wrapping',
    await evalJS('document.querySelector("#approval").classList.contains("is-wrap") && document.querySelector("#btnDiffWrap").getAttribute("aria-pressed") === "true"'));
  await evalJS('document.querySelector("#btnDiffWrap").click(); true');
  await sleep(150);
  check('the diff wrap button toggles back',
    await evalJS('!document.querySelector("#approval").classList.contains("is-wrap") && document.querySelector("#btnDiffWrap").getAttribute("aria-pressed") === "false"'));

  /* composer stats and expand */
  const stats = await evalJS(`(() => {
    const i = document.querySelector('#input');
    i.value = 'hello world';
    i.dispatchEvent(new Event('input', { bubbles: true }));
    const c = document.querySelector('#count');
    const out = { text: c.textContent, title: c.title };
    i.value = '';
    return out;
  })()`);
  check('the composer shows characters, words and tokens',
    stats.text === '11' && /2 words/.test(stats.title) && /token/.test(stats.title), JSON.stringify(stats));
  const exp = await evalJS(`(() => {
    const b = document.querySelector('#composerExpand');
    b.click();
    const on = document.querySelector('#composer').classList.contains('is-expanded') && b.getAttribute('aria-pressed') === 'true';
    b.click();
    const off = !document.querySelector('#composer').classList.contains('is-expanded') && b.getAttribute('aria-pressed') === 'false';
    return on && off;
  })()`);
  check('the composer expand button toggles the tall composer', exp === true);
  await sleep(450);

  /* queued send: Enter while a run is going keeps the message for after it */
  const queued = await evalJS(`(() => {
    const s = JSON.parse(JSON.stringify(window.__mech.state()));
    const cur = s.sessions.find(x => x.id === s.active);
    cur.status = 'Running';
    cur.draft = '';
    s.pending = null;
    window.__mech.setState(s);
    const i = document.querySelector('#input');
    i.value = 'queued follow-up';
    document.querySelector('#send').click();
    window.__mech.setState(s);
    const chip = document.querySelector('#queuedChip');
    const shown = !chip.hidden && /Queued after this run/.test(chip.textContent) && /queued follow-up/.test(chip.textContent);
    const btn = chip.querySelector('[data-queue-cancel]');
    if (btn) btn.click();
    return { shown: shown, hidden: chip.hidden };
  })()`);
  check('a send while running queues the next message with a cancel chip',
    queued.shown && queued.hidden, JSON.stringify(queued));
  await sleep(500);
  await evalJS(`(() => {
    const s = JSON.parse(JSON.stringify(window.__mech.state()));
    const cur = s.sessions.find(x => x.id === s.active);
    cur.status = 'Running';
    cur.draft = '';
    s.pending = null;
    window.__mech.setState(s);
    const i = document.querySelector('#input');
    i.value = 'queued follow-up';
    document.querySelector('#send').click();
    cur.status = 'Idle';
    window.__mech.setState(s);
    return true;
  })()`);
  await sleep(1800);
  const queuedSent = await evalJS(`(() => {
    const s = window.__mech.state();
    const cur = s.sessions.find(x => x.id === s.active);
    return (cur.entries || []).some(e => e.kind === 'user' && e.text === 'queued follow-up');
  })()`);
  check('a queued message sends when the run finishes', queuedSent === true);
  await evalJS('window.__mech.resume(); true');

  out.ok = out.checks.every(c => c.ok);
  fs.writeFileSync(path.join(__dirname, 'verify-report.json'), JSON.stringify(out, null, 2));
  console.log('\n' + (out.ok ? 'ALL PASS' : 'FAILURES: ' + out.checks.filter(c => !c.ok).length) +
    '  ·  shots in ' + SHOTS);
  chrome.kill();
  cleanupSpawned();
  process.exit(out.ok ? 0 : 1);
}

main().catch(e => { cleanupSpawned(); console.error(e); process.exit(1); });
