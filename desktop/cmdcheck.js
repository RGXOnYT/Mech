/* cmdcheck.js — run every slash command against a live headless instance and
   report what the app did with it. */
'use strict';
const URL = process.argv[2] || 'http://127.0.0.1:8762';

async function act(op, value) {
  const r = await fetch(URL + '/api/act', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ op, value: value || '' })
  });
  return r.json();
}
async function state() {
  const r = await fetch(URL + '/api/state');
  return r.json();
}

(async () => {
  const cmds = ['/help', '/mode plan', '/mode build', '/effort high', '/goal a goal',
    '/style be terse', '/rules', '/autonomy medium', '/budget 1000', '/tools', '/profile coding',
    '/theme light', '/compact', '/font 14', '/layout focus', '/templates', '/notes',
    '/status', '/pin 1', '/replay', '/history', '/keybinds', '/compare', '/export md',
    '/rename renamed', '/fork', '/resume', '/new', '/close', '/keys', '/clear', '/connect', '/quit'];
  for (const c of cmds) {
    const before = await state();
    const s = await act('slash', c);
    const after = await state();
    const changed = JSON.stringify(before.sessions.map(x => [x.id, x.mode, x.goal, x.entries.length])) !==
      JSON.stringify(after.sessions.map(x => [x.id, x.mode, x.goal, x.entries.length]));
    console.log(
      (c === '/quit' ? 'OK  ' : 'OK  ') + c.padEnd(14),
      '| status:', JSON.stringify(s.status || '').slice(0, 46).padEnd(48),
      '| sessions:', after.sessions.length,
      '| changed:', changed
    );
    if (c === '/quit') break;
  }
})();
