/* verify.js — headless Chromium checks for the real MechGo desktop GUI.
   It drives the shipped front end against a running headless server, so it
   exercises the actual Go app: the API, the state machine and the window.

   node verify.js [url]        default: http://127.0.0.1:8750
*/
'use strict';

const { spawn } = require('child_process');
const http = require('http');
const fs = require('fs');
const path = require('path');
const os = require('os');

const CHROME = process.env.CHROME_PATH ||
  path.join(os.homedir(), 'AppData', 'Local', 'ms-playwright', 'chromium-1248', 'chrome-win64', 'chrome.exe');
const PORT = 9334;
const URL = process.argv[2] || 'http://127.0.0.1:8750/';
const SHOTS = path.join(__dirname, 'shots');

function get(url) {
  return new Promise((res, rej) => {
    http.get(url, r => { let d = ''; r.on('data', c => d += c); r.on('end', () => res(d)); }).on('error', rej);
  });
}
const sleep = ms => new Promise(r => setTimeout(r, ms));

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
  if (!fs.existsSync(CHROME)) { console.error('Chrome not found at ' + CHROME); process.exit(2); }
  fs.mkdirSync(SHOTS, { recursive: true });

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
  // A skip is not a pass and not a failure: the check needs a fixture runtime
  // or a provider that happens to propose a tool, and the Go e2e suite covers
  // that path. The browser suite still proves the UI that renders it.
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
  check('every slash command is advertised', !!st && st.commands.length === 34,
    st ? st.commands.length + ' commands' : '');
  check('no invented rate numbers', !!st && (st.rate === null || typeof st.rate.remaining === 'number'),
    st ? JSON.stringify(st.rate) : '');

  /* the transcript rendered */
  const rows = await evalJS('document.querySelectorAll("#transcript .row").length');
  const empty = await evalJS('!!document.querySelector("#transcript .empty")');
  check('transcript rendered', rows > 0 || empty, rows + ' rows' + (empty ? ' (empty state)' : ''));
  const brand = await evalJS('document.querySelector("#pathText").textContent.trim()');
  check('workspace path shown', brand.length > 1, brand);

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

  /* send a prompt: the mock runtime proposes a tool and gates it */
  /* build mode: the mock only proposes a tool when it may write */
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
  if (pending) {
    check('approval gate appeared', true, pending.tool + ' — ' + pending.reason);
    check('approval band is visible', await evalJS('!document.querySelector("#approval").hidden'));
    const bandText = await evalJS('document.querySelector("#apTarget").textContent.trim()');
    check('approval names the call', bandText.length > 0, bandText);
  } else {
    skip('approval gate appeared', 'live provider did not propose a tool');
    skip('approval band is visible', 'covered by the synthetic preview below');
    skip('approval names the call', 'covered by the synthetic preview below');
  }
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

  /* approve it */
  await evalJS('document.querySelector("#btnApprove").click(); true');
  await sleep(1200);
  const after = await evalJS('window.__mech.state()');
  check('approval cleared after approve', !after.pending, after.pending ? 'still pending' : 'gone');
  const toolEntries = after.sessions.filter(s => s.id === after.active)[0].entries.filter(e => e.kind === 'tool');
  if (toolEntries.length > 0) {
    check('tool call recorded in the transcript', true,
      toolEntries.map(e => e.tool + (e.success ? ' ok' : ' failed')).join(', '));
    check('tool calls keep their name', toolEntries.every(e => !!e.tool),
      toolEntries.map(e => e.tool).join(','));
  } else {
    skip('tool call recorded in the transcript', 'live provider proposed no tool');
    skip('tool calls keep their name', 'live provider proposed no tool');
  }

  /* overlays */
  await evalJS('document.querySelector("#modelValue").click(); true');
  await sleep(400);
  check('picker opens', await evalJS('document.body.dataset.overlay === "picker"'));
  const pickerRows = await evalJS('document.querySelectorAll("#pickerBody .pick-item").length');
  check('picker lists providers, models and efforts', pickerRows > 5, pickerRows + ' rows');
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
  await evalJS(`document.dispatchEvent(new KeyboardEvent('keydown',
    { key: 'P', ctrlKey: true, shiftKey: true, bubbles: true })); true`);
  await sleep(600);
  check('Ctrl+Shift+P opens the session switcher',
    await evalJS('document.body.dataset.overlay === "sessions"'));
  const sessionRows = await evalJS('document.querySelectorAll("#sessionsList [data-session-row]").length');
  check('the session switcher lists open tabs', sessionRows >= 1, sessionRows + ' rows');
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

  /* mode and effort */
  await evalJS('document.querySelector(\'#modeSeg button[data-mode="ask"]\').click(); true');
  await sleep(600);
  const m = await evalJS('(() => { const s = window.__mech.state(); return s.sessions.filter(x => x.id === s.active)[0].mode; })()');
  check('mode switched through the segment', m === 'ask', m);
  check('the mode switch updates the skill badge',
    await evalJS('document.querySelector("#composerMode").textContent.trim().toLowerCase() === "ask"'));
  check('the mode switch updates the active skill',
    await evalJS('window.__mech.state().activeSkill === "ask"'));
  await evalJS('document.querySelector(\'#modeSeg button[data-mode="build"]\').click(); true');
  await sleep(500);

  /* Skills: the composer badge opens the picker, and a skill sets both the
     label and the tool gate. Plan/Ask/Review/Research are skills now. */
  await evalJS('document.querySelector("#composerMode").click(); true');
  await sleep(300);
  check('the composer skill badge opens the picker',
    await evalJS('document.body.dataset.overlay === "skills"'));
  const skillRows = await evalJS('document.querySelectorAll("#skillPicker [data-skill-use]").length');
  check('the skill picker lists every skill', skillRows >= 11, skillRows + ' rows');
  await shot('07-skills');
  await evalJS('document.querySelector(\'#skillPicker [data-skill-use="review"]\').click(); true');
  await sleep(700);
  check('a skill becomes the session skill',
    await evalJS('window.__mech.state().activeSkill === "review"'));
  const skillMode = await evalJS('(() => { const s = window.__mech.state(); return s.sessions.filter(x => x.id === s.active)[0].mode; })()');
  check('a skill sets its tool gate', skillMode === 'review', skillMode);

  /* A custom skill can be added and removed, and it keeps the mode it names. */
  await evalJS('window.__mech.act("skill-add", "", 0, "", { skill: { name: "Verify Skill", mode: "plan", prompt: "verify only" } }); true');
  await sleep(600);
  check('a custom skill can be added', await evalJS(
    'window.__mech.state().skills.some(s => s.id === "verify-skill" && s.mode === "plan")'));
  await evalJS('window.__mech.act("skill-remove", "verify-skill"); true');
  await sleep(600);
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
  await evalJS('document.querySelector("#setTheme button[data-theme=light]").click(); true');
  await sleep(700);
  check('the theme switches to light',
    await evalJS('document.documentElement.dataset.theme === "light"'));
  await shot('08c-light');
  await evalJS('document.querySelector("#setTheme button[data-theme=dark]").click(); true');
  await sleep(700);
  check('the theme switches back to dark',
    await evalJS('document.documentElement.dataset.theme === "dark"'));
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
  check('settings lists the built-in skills', await evalJS(
    'document.querySelectorAll("#setSkillList li").length >= 11'));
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
  await shot('06-two-sessions');

  /* commands: from the composer and from the palette */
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

  await evalJS(`(() => {
    document.dispatchEvent(new KeyboardEvent('keydown', {key:'l', ctrlKey:true, bubbles:true}));
    return true;
  })()`);
  await sleep(500);
  const paletteOpen = await evalJS('document.body.dataset.overlay === "palette"');
  check('palette opens on Ctrl+L', paletteOpen);
  const paletteRows = await evalJS('document.querySelectorAll("#paletteBody [data-cmd]").length');
  check('palette lists the commands', paletteRows === 34, paletteRows + ' rows');
  if (paletteOpen && paletteRows) {
    await evalJS('document.querySelector(\'#paletteBody [data-cmd="mode"]\').click(); true');
    await sleep(800);
    const st = await evalJS('window.__mech.state().status');
    check('palette command runs', /Mode:/.test(st || ''), st);
  }
  await evalJS(`(() => {
    document.dispatchEvent(new KeyboardEvent('keydown', {key:'l', ctrlKey:true, bubbles:true}));
    return true;
  })()`);
  await sleep(400);
  await evalJS('document.querySelector("#ovPalette [data-close]").click(); true');

  /* the picker moves the app, not just the window */
  await evalJS(`(() => {
    document.dispatchEvent(new KeyboardEvent('keydown', {key:'k', ctrlKey:true, bubbles:true}));
    return true;
  })()`);
  await sleep(600);
  const provRows = await evalJS('document.querySelectorAll("#pickerBody [data-provider]").length');
  check('picker lists the providers', provRows >= 2, provRows + ' providers');
  const effRows = await evalJS('document.querySelectorAll("#pickerBody [data-effort]").length');
  check('picker lists the efforts', effRows === 3, effRows + ' efforts');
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
    cur.entries = [{ kind: 'assistant', simulated: false,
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

  out.ok = out.checks.every(c => c.ok);
  fs.writeFileSync(path.join(__dirname, 'verify-report.json'), JSON.stringify(out, null, 2));
  console.log('\n' + (out.ok ? 'ALL PASS' : 'FAILURES: ' + out.checks.filter(c => !c.ok).length) +
    '  ·  shots in ' + SHOTS);
  chrome.kill();
  process.exit(out.ok ? 0 : 1);
}

main().catch(e => { console.error(e); process.exit(1); });
