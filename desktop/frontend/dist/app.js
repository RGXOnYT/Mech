/* MechGo desktop GUI — front end of the real Go app.
 *
 * The window holds no state of its own. It reads one JSON snapshot from the
 * app, posts one action back, and renders from the snapshot it gets in
 * return. The design in ../MechGoGUIDesign supplies the information design:
 * a role gutter, one conversation column, an approval gate that lines up with
 * the prose, and a quiet round-star sky. Everything else — sessions, tools,
 * policy, questions, prefs — comes straight from the app.
 *
 * Plain script, no modules: the same bundle runs in the Wails window and in
 * a plain browser against the headless server.
 */
(function () {
  'use strict';

  /* ── helpers ───────────────────────────────────────────────────────── */

  var $ = function (s, r) { return (r || document).querySelector(s); };
  var $$ = function (s, r) {
    return Array.prototype.slice.call((r || document).querySelectorAll(s));
  };
  function el(tag, cls, html) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (html != null) n.innerHTML = html;
    return n;
  }
  function esc(s) {
    return String(s == null ? '' : s).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }
  function clamp(n, a, b) { return Math.max(a, Math.min(b, n)); }
  function pad2(n) { return (n < 10 ? '0' : '') + n; }
  function fmtTokens(n) {
    if (n >= 1000000) return (n / 1000000).toFixed(1) + 'M';
    return n >= 1000 ? (n / 1000).toFixed(1) + 'k' : String(n);
  }
  function oneLine(s) { return String(s == null ? '' : s).replace(/\s+/g, ' ').trim(); }
  function icon(name, cls) {
    return '<svg class="ic ' + (cls || '') + '" aria-hidden="true"><use href="#' + name + '"/></svg>';
  }

  function formatBytes(n) {
    if (!n && n !== 0) return '';
    if (n >= 1048576) return (n / 1048576).toFixed(1) + ' MB';
    if (n >= 1024) return Math.round(n / 1024) + ' KB';
    return n + ' B';
  }

  function attachmentChip(a, removable) {
    var image = a.kind === 'image';
    var size = formatBytes(a.size);
    var label = esc(a.name || 'file');
    return '<span class="attach-chip" title="' + label + (size ? ' · ' + esc(size) : '') + '">' +
      icon(image ? 'i-clip' : 'i-file', 'ic--sm') +
      '<span class="attach-chip__name">' + label + '</span>' +
      (size ? '<span class="attach-chip__size">' + esc(size) + '</span>' : '') +
      (removable
        ? '<button type="button" class="attach-x" data-detach="' + esc(a.id) + '"' +
          ' title="Remove ' + label + '" aria-label="Remove ' + label + '">' + icon('i-x', 'ic--sm') + '</button>'
        : '') +
      '</span>';
  }

  function renderAttachmentTray(s) {
    var tray = $('#attachTray');
    if (!tray) return;
    var list = (s && s.attachments) ? s.attachments : [];
    if (!list.length) {
      tray.hidden = true;
      if (attachSig !== '') { tray.innerHTML = ''; attachSig = ''; }
      return;
    }
    var sig = (s ? s.id : '') + '|' + list.map(function (a) {
      return a.id + a.name + a.size;
    }).join('|');
    tray.hidden = false;
    if (sig === attachSig) return;
    attachSig = sig;
    tray.innerHTML = list.map(function (a) { return attachmentChip(a, true); }).join('');
    $$('#attachTray [data-detach]').forEach(function (b) {
      b.addEventListener('click', function (e) {
        e.preventDefault();
        e.stopPropagation();
        act('detach', b.dataset.detach);
      });
    });
  }

  /* Read files into base64 and hand them to the app's own store. The poll
     then renders the chips from the snapshot, so every window agrees. A send
     that arrives while a file is still being read waits for it: pressing
     Enter right after dropping a screenshot must not drop the screenshot. */
  var uploadPending = 0;
  var uploadWaiters = [];
  var sendQueued = false;

  function settleUpload() {
    if (uploadPending > 0) uploadPending--;
    if (uploadPending > 0) return;
    var waiting = uploadWaiters;
    uploadWaiters = [];
    waiting.forEach(function (fn) { fn(); });
  }

  function uploadFiles(files) {
    var list = [];
    for (var i = 0; i < (files ? files.length : 0); i++) list.push(files[i]);
    list.forEach(function (file) {
      if (!file || !file.name) return;
      if (file.size > 12 * 1024 * 1024) {
        notify(file.name + ' is too large');
        return;
      }
      uploadPending++;
      var reader = new FileReader();
      reader.onload = function () {
        var raw = String(reader.result || '');
        var comma = raw.indexOf(',');
        var body = JSON.stringify({
          name: file.name,
          mime: file.type || '',
          data: comma >= 0 ? raw.slice(comma + 1) : raw
        });
        fetch('/api/attach', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: body
        }).then(function (r) {
          if (!r.ok) return r.text().then(function (t) { throw new Error(t || ('attach ' + r.status)); });
          return r.json();
        }).then(function () {
          return api.state();
        }).then(function (snap) {
          S = snap;
          renderAll();
        }).catch(function (e) {
          notify('Could not attach ' + file.name + ': ' + e.message);
        }).then(settleUpload);
      };
      reader.onerror = function () {
        notify('Could not read ' + file.name);
        settleUpload();
      };
      reader.readAsDataURL(file);
    });
  }

  /* Small, local UI preferences (prompt history, favourite models). These are
     per window, not app settings: a failed write must never break the UI. */
  function readStore(key, fallback) {
    try {
      var v = JSON.parse(localStorage.getItem(key) || 'null');
      return Array.isArray(v) ? v : fallback;
    } catch (e) { return fallback; }
  }
  function writeStore(key, value) {
    try { localStorage.setItem(key, JSON.stringify(value)); } catch (e) {}
  }

  /* Clipboard with a fallback for webviews that hide navigator.clipboard. */
  function copyText(text) {
    text = String(text == null ? '' : text);
    if (!text) return;
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () {
        notify('Copied');
      }, function () { fallbackCopy(text); });
      return;
    }
    fallbackCopy(text);
  }
  function fallbackCopy(text) {
    /* Remember the operator's highlight: selecting the temp textarea would
       otherwise replace (and then lose) the text they just selected. */
    var winSel = window.getSelection();
    var savedRange = (winSel && winSel.rangeCount) ? winSel.getRangeAt(0).cloneRange() : null;
    var ta = el('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.top = '-1000px';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    var ok = false;
    try { ok = document.execCommand('copy'); } catch (e) {}
    document.body.removeChild(ta);
    if (savedRange && winSel) {
      winSel.removeAllRanges();
      winSel.addRange(savedRange);
    }
    notify(ok ? 'Copied' : 'Could not copy');
  }

  /* The poll runs every 250ms. Replacing the DOM under the pointer makes a
     row swallow the click: mousedown lands on the old node, mouseup on the
     new one, and no click event fires. Content that has not changed is left
     alone, so the row under the cursor stays the same node. */
  var htmlCache = new WeakMap();
  function setHTML(node, html) {
    if (!node) return false;
    if (htmlCache.get(node) === html) return false;
    htmlCache.set(node, html);
    node.innerHTML = html;
    return true;
  }

  /* ── the API ───────────────────────────────────────────────────────── */

  var api = {
    state: function () {
      return fetch('/api/state', { cache: 'no-store' }).then(function (r) {
        if (!r.ok) throw new Error('state ' + r.status);
        return r.json();
      });
    },
    saved: function () {
      return fetch('/api/saved', { cache: 'no-store' }).then(function (r) {
        if (!r.ok) throw new Error('saved ' + r.status);
        return r.json();
      });
    },
    act: function (op, value, index, text, extra) {
      var body = { op: op, value: value || '', index: index || 0, text: text || '' };
      if (extra) {
        for (var k in extra) if (Object.prototype.hasOwnProperty.call(extra, k)) body[k] = extra[k];
      }
      return fetch('/api/act', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body)
      }).then(function (r) {
        if (!r.ok) throw new Error('act ' + r.status);
        return r.json();
      });
    }
  };

  /* ── vocabulary ────────────────────────────────────────────────────── */

  var STATUS = {
    Idle:         { icon: 'i-dot',  label: 'Idle' },
    Running:      { icon: 'i-spin', label: 'Running' },
    'Needs input':{ icon: 'i-warn', label: 'Needs input' },
    Complete:     { icon: 'i-ok',   label: 'Complete' },
    Failed:       { icon: 'i-x',    label: 'Failed' }
  };
  function statusOf(name) { return STATUS[name] || { icon: 'i-dot', label: name || 'Idle' }; }

  var POLICY_MODES = [
    { id: 'zero',     label: 'Zero',     hint: 'every call asks' },
    { id: 'balanced', label: 'Balanced', hint: 'only the risky calls ask' },
    { id: 'full',     label: 'Full',     hint: 'nothing asks' },
    { id: 'custom',   label: 'Custom',   hint: 'you pick, tool by tool' }
  ];

  var HELP = [
    ['Enter', 'send the prompt'],
    ['Ctrl+J / Shift+Enter', 'newline in the composer'],
    ['/', 'slash commands, with autocomplete in the composer'],
    ['Ctrl+K', 'model, provider and effort'],
    ['Ctrl+F', 'search the transcript'],
    ['Ctrl+L', 'slash commands'],
    ['Ctrl+Shift+P', 'open or saved sessions'],
    ['↑ / ↓', 'recall prompt history'],
    ['Ctrl+Shift+C', 'copy the last answer'],
    ['Ctrl+Shift+A', 'attach files'],
    ['Ctrl+/ or F1', 'this help'],
    ['Ctrl+T', 'new session'],
    ['Ctrl+W', 'close session'],
    ['Ctrl+Y', 'approve the pending call'],
    ['Ctrl+N', 'deny, or the next session'],
    ['Ctrl+P', 'previous session'],
    ['Ctrl+U', 'clear the composer'],
    ['Ctrl+Shift+E', 'expand or shrink the composer'],
    ['Ctrl+C', 'copy highlighted text; stop run when nothing is highlighted'],
    ['Ctrl+M', 'mute the background music'],
    ['F11', 'toggle full screen'],
    ['Esc', 'stop / close a dialog']
  ];

  /* These commands are the window's, not the app's. The Go app's versions
     would open TUI overlays the window has never heard of, or quit a process
     the window does not own. */
  var LOCAL_COMMANDS = {
    help:      function () { openOverlay('help'); },
    model:     function () { openOverlay('picker'); },
    connect:   function () { openOverlay('picker'); },
    workspace: function () { openOverlay('workspace'); },
    speedtest: function () { openOverlay('speed'); },
    quit:      function () { act('quit'); },
    bundles:   function () { openOverlay('bundles'); }
  };

  /* ── state (all of it derived from the snapshot) ───────────────────── */

  var S = null;                    /* the last snapshot from the app */
  var overlay = null;              /* picker|help|search|key|workspace|policy|question|rename|confirm */
  var picker = { section: 0, p: 0, e: 1, filter: '' };
  var slashItems = [];
  var slashIdx = 0;
  var slashDismissedFor = null;
  var modelsByProvider = {};
  var slashCycle = null;          /* {items, idx} Tab cycles through */
  var slashLastCompleted = null;  /* composer text the last completion set */
  var searchQ = '';
  var searchIdx = 0;
  var expanded = {};               /* transcript index -> true */
  var lastSession = null;
  var transcriptSig = null;
  var tabMenu = null;
  var renameTarget = null;
  var keyBack = null;
  var confirm = null;
  var lastQuestion = null;
  var notifyTimer = null;
  var paused = false;              /* harness hook: hold a state */
  var pending = 0;                 /* actions in flight */
  var chain = Promise.resolve();
  var draftTimer = null;
  var searchTimer = null;
  var attachSig = '';
  var composerExpanded = false;
  var queuedSends = {};            /* session id -> text waiting for the run to end */
  var queuedFlushTimer = null;
  var showOldEntries = {};         /* session id -> true shows every transcript row */
  var toolLogAll = false;
  var searchWord = false;
  var searchRegex = false;
  var diffWrap = false;
  var lastRateSig = '';
  var lastRateAt = 0;
  var lastPendingCall = null;

  /* Prompt history and model preferences live in the window, so they survive
     a restart without touching the app's settings file. */
  var promptHistory = readStore('mech.history', []);
  var historyIdx = -1;
  var historyDraft = '';
  var favModels = readStore('mech.favs', []);
  var recentModels = readStore('mech.recent', []);

  /* The session switcher's saved list is fetched when it opens; it is not in
     the 250ms snapshot. */
  var savedList = [];
  var savedLoading = false;
  var sessionsQ = '';
  var sessionsIdx = 0;
  var sessionsSig = '';

  /* New-output chip and finish nudge. */
  var lastTail = '';
  var transcriptSeen = false;
  var seenStatus = {};

  function session() {
    if (!S || !S.sessions) return null;
    for (var i = 0; i < S.sessions.length; i++) {
      if (S.sessions[i].id === S.active) return S.sessions[i];
    }
    return S.sessions[0] || null;
  }
  function sessionIndex() {
    if (!S || !S.sessions) return 0;
    for (var i = 0; i < S.sessions.length; i++) {
      if (S.sessions[i].id === S.active) return i;
    }
    return 0;
  }
  function mode() { var s = session(); return s ? s.mode : 'build'; }
  function modeLabel(id) {
    return String(id || 'build').charAt(0).toUpperCase() + String(id || 'build').slice(1);
  }
  function effortLabel(id) {
    if (!S) return 'Med';
    for (var i = 0; i < S.efforts.length; i++) if (S.efforts[i].id === id) return S.efforts[i].label;
    return 'Med';
  }
  function providerLabel(id) {
    if (!id) return '';
    if (!S) return id;
    for (var i = 0; i < S.providers.length; i++) if (S.providers[i].id === id) return S.providers[i].label;
    return id;
  }
  function providerHasKey(id) {
    for (var i = 0; i < (S.providers || []).length; i++) {
      if (S.providers[i].id === id) return !!S.providers[i].hasKey;
    }
    return true;
  }

  function modelKeyOf(provider, model) { return provider + '/' + model; }
  function isFavModel(provider, model) {
    return favModels.indexOf(modelKeyOf(provider, model)) >= 0;
  }
  function toggleFavModel(provider, model) {
    var key = modelKeyOf(provider, model);
    var at = favModels.indexOf(key);
    if (at >= 0) favModels.splice(at, 1);
    else favModels.push(key);
    writeStore('mech.favs', favModels);
    notify(at >= 0 ? 'Unpinned ' + model : 'Pinned ' + model);
  }
  /* Favourites first, then recently used models, then the provider's order. */
  function orderModels(list, provider) {
    var fav = [], rest = [];
    list.forEach(function (m) {
      if (isFavModel(provider, m)) fav.push(m);
      else rest.push(m);
    });
    var recent = [], tail = [];
    rest.forEach(function (m) {
      if (recentModels.indexOf(modelKeyOf(provider, m)) >= 0) recent.push(m);
      else tail.push(m);
    });
    recent.sort(function (a, b) {
      return recentModels.indexOf(modelKeyOf(provider, a)) -
        recentModels.indexOf(modelKeyOf(provider, b));
    });
    return fav.concat(recent, tail);
  }
  function rememberModelSelection() {
    var provider = S && S.pickerProvider ? S.pickerProvider : '';
    var model = S && S.pickerModel ? S.pickerModel : '';
    if (!provider || !model) return;
    var key = modelKeyOf(provider, model);
    recentModels = [key].concat(recentModels.filter(function (k) { return k !== key; })).slice(0, 8);
    writeStore('mech.recent', recentModels);
  }

  /* Actions are queued, never dropped. A dropped action is a lost command:
     the user presses Enter while the draft sync is still in flight, and the
     send silently disappears. */
  function act(op, value, index, text, extra) {
    pending++;
    chain = chain.then(function () {
      return api.act(op, value, index, text, extra).then(function (snap) {
        S = snap;
        render();
        return snap;
      });
    }).catch(function (e) {
      var right = $('#statusRight');
      if (right) right.textContent = 'error: ' + e.message;
    }).then(function () {
      pending--;
    });
    return chain;
  }

  /* ── text formatting ───────────────────────────────────────────────── */

  /* Escape first, then wrap query hits, then apply inline markup. Doing it in
     this order keeps the <mark> tags intact through the regex passes. */
  function marked(raw, q) {
    var text = String(raw == null ? '' : raw);
    if (!q) return esc(text);
    var lower = text.toLowerCase(), ql = q.toLowerCase(), out = '', i = 0;
    for (;;) {
      var at = lower.indexOf(ql, i);
      if (at < 0) { out += esc(text.slice(i)); break; }
      out += esc(text.slice(i, at)) + '<mark>' + esc(text.slice(at, at + ql.length)) + '</mark>';
      i = at + ql.length;
    }
    return out;
  }
  function fmt(raw, q) {
    var s = marked(raw, q);
    s = s.replace(/`([^`\n]+)`/g, '<code>$1</code>');
    s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
    return s;
  }
  function prose(text, q) {
    return String(text == null ? '' : text).split(/\n{2,}/).map(function (p) {
      return '<p>' + fmt(p, q).replace(/\n/g, '<br>') + '</p>';
    }).join('');
  }

  /* A small Markdown renderer for model answers. Everything is escaped on
     the way in: no raw HTML from the model ever reaches the page. */
  function mdInline(text, q) {
    var out = '', last = 0, m;
    var re = /(`[^`\n]+`)|(\*\*[^*\n]+\*\*)|(__[^_\n]+__)|(\*[^*\n]+\*)|(_[^_\n]+_)|(\[[^\]\n]+\]\([^)\s]+\))/g;
    while ((m = re.exec(text)) !== null) {
      out += marked(text.slice(last, m.index), q);
      var tok = m[0];
      if (tok.charAt(0) === '`') out += '<code>' + esc(tok.slice(1, -1)) + '</code>';
      else if (tok.slice(0, 2) === '**' || tok.slice(0, 2) === '__') out += '<strong>' + esc(tok.slice(2, -2)) + '</strong>';
      else if (tok.charAt(0) === '*' || tok.charAt(0) === '_') out += '<em>' + esc(tok.slice(1, -1)) + '</em>';
      else {
        var link = /^\[([^\]]+)\]\(([^)\s]+)\)$/.exec(tok);
        out += '<a href="' + esc(link[2]) + '" target="_blank" rel="noreferrer noopener">' +
          marked(link[1], q) + '</a>';
      }
      last = m.index + tok.length;
    }
    return out + marked(text.slice(last), q);
  }
  function mdBlocks(text, q) {
    var lines = String(text == null ? '' : text).replace(/\r\n/g, '\n').split('\n');
    var html = '', i = 0;
    function blockStart(s) {
      return /^\s*```/.test(s) || /^#{1,6}\s/.test(s) || /^\s*[-*+]\s+/.test(s) ||
        /^\s*\d+[.)]\s+/.test(s) || /^\s*>/.test(s) || /^\s*([-*_])\s*(\1\s*){2,}$/.test(s);
    }
    while (i < lines.length) {
      var line = lines[i];
      var fence = /^\s*```(\w*)\s*$/.exec(line);
      if (fence) {
        var buf = [];
        i++;
        while (i < lines.length && !/^\s*```\s*$/.test(lines[i])) { buf.push(lines[i]); i++; }
        i++;
        html += '<div class="md-code-wrap">' +
          '<button type="button" class="copy-btn" data-copy="code" title="Copy this code">Copy</button>' +
          '<pre class="md-code"><code>' + esc(buf.join('\n')) + '</code></pre></div>';
        continue;
      }
      var head = /^(#{1,6})\s+(.*)$/.exec(line);
      if (head) {
        var lvl = head[1].length;
        html += '<h' + lvl + ' class="md-h">' + mdInline(head[2], q) + '</h' + lvl + '>';
        i++;
        continue;
      }
      if (/^\s*([-*_])\s*(\1\s*){2,}$/.test(line)) { html += '<hr class="md-hr">'; i++; continue; }
      if (/^\s*>\s?/.test(line)) {
        var quoted = [];
        while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
          quoted.push(lines[i].replace(/^\s*>\s?/, ''));
          i++;
        }
        html += '<blockquote class="md-quote">' + mdBlocks(quoted.join('\n'), q) + '</blockquote>';
        continue;
      }
      var ul = /^\s*[-*+]\s+(.*)$/.exec(line);
      var ol = /^\s*\d+[.)]\s+(.*)$/.exec(line);
      if (ul || ol) {
        var tag = ul ? 'ul' : 'ol', items = [];
        while (i < lines.length) {
          var a = /^\s*[-*+]\s+(.*)$/.exec(lines[i]);
          var b = /^\s*\d+[.)]\s+(.*)$/.exec(lines[i]);
          var m = tag === 'ul' ? a : b;
          if (m) { items.push(m[1]); i++; }
          else if (items.length && /^\s{2,}\S/.test(lines[i])) { items[items.length - 1] += ' ' + lines[i].trim(); i++; }
          else break;
        }
        html += '<' + tag + ' class="md-list">' + items.map(function (it) {
          return '<li>' + mdInline(it, q) + '</li>';
        }).join('') + '</' + tag + '>';
        continue;
      }
      if (line.trim() === '') { i++; continue; }
      var para = [];
      while (i < lines.length && lines[i].trim() !== '' && !blockStart(lines[i])) {
        para.push(lines[i]); i++;
      }
      html += '<p>' + mdInline(para.join('\n'), q).replace(/\n/g, '<br>') + '</p>';
    }
    return html;
  }

  /* ── rendering ─────────────────────────────────────────────────────── */

  /* A run that ends while the window is unfocused used to finish silently.
     The toast is the detail; the dot in the titlebar is what is visible when
     the window is behind another one. */
  var finishAudioCtx = null;

  /* Two soft sine notes when a response lands. Created lazily (autoplay
     policy); a suspended context just stays silent rather than erroring. */
  function playFinishChime() {
    try {
      var AC = window.AudioContext || window.webkitAudioContext;
      if (!AC) return;
      if (!finishAudioCtx) finishAudioCtx = new AC();
      var ctx = finishAudioCtx;
      if (ctx.state === 'suspended') ctx.resume();
      var t0 = ctx.currentTime;
      [[660, 0], [880, 0.13]].forEach(function (pair) {
        var osc = ctx.createOscillator(), g = ctx.createGain();
        osc.type = 'sine';
        osc.frequency.value = pair[0];
        g.gain.setValueAtTime(0.0001, t0 + pair[1]);
        g.gain.exponentialRampToValueAtTime(0.12, t0 + pair[1] + 0.02);
        g.gain.exponentialRampToValueAtTime(0.0001, t0 + pair[1] + 0.22);
        osc.connect(g);
        g.connect(ctx.destination);
        osc.start(t0 + pair[1]);
        osc.stop(t0 + pair[1] + 0.25);
      });
    } catch (e) {}
  }

  function notifyOS(body) {
    try {
      if (window.Notification && Notification.permission === 'granted') {
        var n = new Notification('Mech', { body: body });
        n.onclick = function () {
          try { window.focus(); } catch (e) {}
          try { n.close(); } catch (e) {}
        };
      }
    } catch (e) {}
  }

  function watchRuns() {
    if (!S) return;
    (S.sessions || []).forEach(function (s) {
      var prev = seenStatus[s.id];
      var done = s.status === 'Complete' || s.status === 'Failed';
      var busy = prev === 'Running' || prev === 'Needs input';
      if (busy && done) {
        var label = s.title + (s.status === 'Failed' ? ' failed' : ' finished');
        if (!document.hasFocus()) {
          notify(label);
          notifyOS(label);
          var dot = $('#runDot');
          if (dot) dot.hidden = false;
          document.title = '● MechGo';
        }
        if (settingsOf().finishSound !== false) playFinishChime();
      }
      seenStatus[s.id] = s.status;
    });
  }

  function clearRunNudge() {
    var dot = $('#runDot');
    if (dot) dot.hidden = true;
    if (document.title !== 'MechGo') document.title = 'MechGo';
  }

  function renderAll() {
    /* Catalogs arrive only in the snapshot right after one changed; keep
       the last set for /model completion between polls. */
    if (S && S.modelsByProvider) modelsByProvider = S.modelsByProvider;
    watchRuns();
    renderBar();
    renderMode();
    renderRate();
    renderTabs();
    renderSidebar();
    renderDrawer();
    renderTranscript();
    renderApproval();
    renderComposer();
    renderStatus();
    renderQuestion();
    renderTheme();
    musicSync();
    renderOverlay();
    scheduleQueuedFlush();
  }

  /* The action queue calls render() after every snapshot. It used to call a
     function that did not exist, so a send updated the state and then threw
     before anything was painted. */
  function render() { renderAll(); }

  /* ── settings, theme and the context meter ─────────────────────────── */

  function settingsOf() { return (S && S.settings) || {}; }

  function hexToRgb(hex) {
    var m = /^#?([0-9a-f]{6})$/i.exec(String(hex || ''));
    if (!m) return null;
    var n = parseInt(m[1], 16);
    return { r: (n >> 16) & 255, g: (n >> 8) & 255, b: n & 255 };
  }
  function mix(c, target, amount) {
    return Math.round(c + (target - c) * amount);
  }
  var lastAccentHex = '';
  function applyAccent(hex) {
    if (hex === lastAccentHex) return;
    var rgb = hexToRgb(hex);
    if (!rgb) return;
    lastAccentHex = hex;
    var root = document.documentElement;
    root.style.setProperty('--accent', '#' + [rgb.r, rgb.g, rgb.b].map(function (n) {
      return ('0' + n.toString(16)).slice(-2);
    }).join(''));
    root.style.setProperty('--accent-hi', 'rgb(' + mix(rgb.r, 255, .38) + ',' + mix(rgb.g, 255, .38) + ',' + mix(rgb.b, 255, .38) + ')');
    root.style.setProperty('--accent-dim', 'rgb(' + mix(rgb.r, 0, .32) + ',' + mix(rgb.g, 0, .32) + ',' + mix(rgb.b, 0, .32) + ')');
    root.style.setProperty('--accent-wash', 'rgba(' + rgb.r + ',' + rgb.g + ',' + rgb.b + ',.11)');
    root.style.setProperty('--accent-edge', 'rgba(' + rgb.r + ',' + rgb.g + ',' + rgb.b + ',.34)');
  }

  /* ── seasonal pixel themes ───────────────────────────────────────────
     The date picks a pixel-art scene. The four meteorological seasons
     (winter Dec–Feb, spring Mar–May, summer Jun–Aug, autumn Sep–Nov) are
     the fallback; named holidays and observances override them on their
     days and get their own bespoke scene, palette and pixel backdrop.
     Settings can turn the whole thing off (on by default, persisted in
     Go) or force any scene for a preview. While a theme is active it also
     drives the accent — the operator's own colour is paused, not
     overwritten, and returns the moment seasonal themes go off.
     ?season=spring (or =off) previews a theme for screenshots without
     touching saved settings. */
  var SEASONS = {
    winter:       { label: 'Winter',                       accent: '#7dd3fc' },
    spring:       { label: 'Spring — sakura',              accent: '#ff8fb3' },
    summer:       { label: 'Summer',                       accent: '#fbbf24' },
    autumn:       { label: 'Autumn',                       accent: '#fb923c' },
    newyear:      { label: "New Year's (Dec 31–Jan 1)",    accent: '#fbbf24' },
    orthodoxxmas: { label: 'Orthodox Christmas (Jan 7)',   accent: '#f59e0b' },
    lunarnewyear: { label: 'Lunar New Year',               accent: '#dc2626' },
    valentines:   { label: "Valentine's Day (Feb 14)",     accent: '#ff4d6d' },
    stpatrick:    { label: "St. Patrick's Day (Mar 17)",   accent: '#4ade80' },
    aprilfools:   { label: "April Fools' Day (Apr 1)",     accent: '#22d3ee' },
    easter:       { label: 'Easter Sunday',                accent: '#c084fc' },
    cincodemayo:  { label: 'Cinco de Mayo (May 5)',        accent: '#e83e8c' },
    europeday:    { label: 'Europe Day (May 9)',           accent: '#3b82f6' },
    childrensday: { label: "Children's Day (Jun 1)",       accent: '#fde047' },
    july4:        { label: 'Fourth of July',               accent: '#60a5fa' },
    obon:         { label: 'Obon Festival (Aug 13–16)',    accent: '#ff9f43' },
    memorial911:  { label: '9/11 Memorial (Sep 11)',       accent: '#94a3b8' },
    halloween:    { label: 'Halloween (Oct 31)',           accent: '#a855f7' },
    stnicholas:   { label: 'St. Nicholas (Dec 5–6)',       accent: '#ef4444' },
    christmaseve: { label: 'Christmas Eve (Dec 24)',       accent: '#93c5fd' },
    christmas:    { label: 'Christmas (Dec 25–27)',        accent: '#ff6b6b' }
  };

  /* Lunar New Year moves with the lunisolar calendar. Table covers
     2020–2048; dates are month*100+day. */
  var LUNAR_NEW_YEAR = {
    2020: 125, 2021: 212, 2022: 201, 2023: 122, 2024: 210, 2025: 129,
    2026: 217, 2027: 206, 2028: 126, 2029: 213, 2030: 203, 2031: 123,
    2032: 211, 2033: 131, 2034: 219, 2035: 208, 2036: 128, 2037: 215,
    2038: 204, 2039: 124, 2040: 212, 2041: 201, 2042: 122, 2043: 210,
    2044: 130, 2045: 217, 2046: 206, 2047: 126, 2048: 214
  };
  function lunarNewYearDate(year) { return LUNAR_NEW_YEAR[year] || 0; }

  /* Gregorian Easter (anonymous computus), returned as month*100+day. */
  function easterDate(year) {
    var a = year % 19, b = Math.floor(year / 100), c = year % 100;
    var d = Math.floor(b / 4), e = b % 4, f = Math.floor((b + 8) / 25);
    var g = Math.floor((b - f + 1) / 3), h = (19 * a + b - d - g + 15) % 30;
    var i = Math.floor(c / 4), k = c % 4;
    var l = (32 + 2 * e + 2 * i - h - k) % 7;
    var m = Math.floor((a + 11 * h + 22 * l) / 451);
    var month = Math.floor((h + l - 7 * m + 114) / 31);
    var day = ((h + l - 7 * m + 114) % 31) + 1;
    return month * 100 + day;
  }

  function seasonForDate(d) {
    var y = d.getFullYear(), m = d.getMonth() + 1, day = d.getDate();
    var md = m * 100 + day;
    /* Fixed and movable observances first, in calendar order; where two
       could collide, the larger observance wins (Easter over April Fools). */
    if (m === 12 && day === 24) return 'christmaseve';
    if (m === 12 && day >= 25 && day <= 27) return 'christmas';
    if (m === 12 && day === 31) return 'newyear';
    if (m === 1 && day === 1) return 'newyear';
    if (m === 1 && day === 7) return 'orthodoxxmas';
    if (lunarNewYearDate(y) === md) return 'lunarnewyear';
    if (m === 2 && day === 14) return 'valentines';
    if (m === 3 && day === 17) return 'stpatrick';
    if (md === easterDate(y)) return 'easter';
    if (m === 4 && day === 1) return 'aprilfools';
    if (m === 5 && day === 5) return 'cincodemayo';
    if (m === 5 && day === 9) return 'europeday';
    if (m === 6 && day === 1) return 'childrensday';
    if (m === 7 && day === 4) return 'july4';
    if (m === 8 && day >= 13 && day <= 16) return 'obon';
    if (m === 9 && day === 11) return 'memorial911';
    if (m === 10 && day === 31) return 'halloween';
    if (m === 12 && (day === 5 || day === 6)) return 'stnicholas';
    if (m === 12 || m === 1 || m === 2) return 'winter';
    if (m >= 3 && m <= 5) return 'spring';
    if (m >= 6 && m <= 8) return 'summer';
    return 'autumn';
  }

  function seasonFromURL() {
    try {
      var v = (new URLSearchParams(location.search).get('season') || '').toLowerCase();
      if (v === 'off' || v === 'none') return 'off';
      return SEASONS[v] ? v : '';
    } catch (e) { return ''; }
  }

  function resolveSeason(st) {
    var fromURL = seasonFromURL();
    if (fromURL === 'off') return '';
    if (fromURL) return fromURL;
    if (st && st.seasonalThemes === false) return '';
    var o = (st && st.seasonOverride) || 'auto';
    if (SEASONS[o]) return o;
    return seasonForDate(new Date());
  }

  function darken(hex, amount) {
    var rgb = hexToRgb(hex);
    if (!rgb) return hex;
    return '#' + [rgb.r, rgb.g, rgb.b].map(function (n) {
      return ('0' + mix(n, 0, amount).toString(16)).slice(-2);
    }).join('');
  }

  var appliedSeason = null;
  var skillsBuiltinsOpen = false; /* Settings → Skills: built-ins stay bundled until asked for */

  var lastThemeSig = '';
  function renderTheme() {
    var st = settingsOf();
    var theme = st.theme || 'dark';
    var light = theme === 'light';
    if (theme === 'system' && window.matchMedia) {
      light = window.matchMedia('(prefers-color-scheme: light)').matches;
    }
    var season = resolveSeason(st);
    var accentHex = /^#[0-9a-f]{6}$/i.test(st.accent || '') ? st.accent : '#22d3ee';
    if (season) {
      accentHex = SEASONS[season].accent;
      if (light) accentHex = darken(accentHex, .28); /* bright lamp, white room */
    }
    var sig = [light ? 'light' : 'dark', season || '', accentHex, st.fontSize || 13, !!st.compact].join('|');
    /* Re-writing root CSS variables and data attributes on every 250ms poll
       invalidates every var()-driven :hover rule and makes all buttons flicker
       in WebView2. Only write when the theme actually changed. */
    if (sig === lastThemeSig) return;
    lastThemeSig = sig;
    var root = document.documentElement;
    root.dataset.theme = light ? 'light' : 'dark';
    root.dataset.season = season;
    applyAccent(accentHex);
    if (typeof seasonBg !== 'undefined' && seasonBg && season !== appliedSeason) {
      appliedSeason = season;
      seasonBg.setSeason(season);
    }
    root.style.setProperty('--composer-font', (st.fontSize || 13) + 'px');
    document.body.classList.toggle('compact', !!st.compact);
  }

  function saveSettings(patch) {
    var next = {}, cur = settingsOf(), k;
    for (k in cur) if (Object.prototype.hasOwnProperty.call(cur, k)) next[k] = cur[k];
    for (k in patch) if (Object.prototype.hasOwnProperty.call(patch, k)) next[k] = patch[k];
    act('settings', '', 0, '', { settings: next });
  }

  function setValue(id, value) {
    var n = $(id);
    /* :active covers a slider mid-drag, when focus may not have landed on
       it yet — a poll must never fight the pointer for the thumb. */
    if (n && document.activeElement !== n && !n.matches(':active')) n.value = value;
  }
  function setChecked(id, value) {
    var n = $(id);
    if (n) n.checked = !!value;
  }
  function setText(id, value) {
    var n = $(id);
    var v = String(value == null ? '' : value);
    /* The poll runs every 250ms. Writing textContent with the same value still
       replaces the text node and can restart hover transitions on the button
       containing it, so only touch the DOM when the text really changed. */
    if (n && n.textContent !== v) n.textContent = v;
  }
  function setTitle(node, value) {
    var v = String(value == null ? '' : value);
    if (node && node.title !== v) node.title = v;
  }
  function setAttr(node, name, value) {
    var v = String(value == null ? '' : value);
    if (node && node.getAttribute(name) !== v) node.setAttribute(name, v);
  }

  function renderSettings() {
    if (overlay !== 'settings' || !S) return;
    var st = settingsOf();
    $$('#setTheme button[data-theme]').forEach(function (b) {
      b.setAttribute('aria-checked', String((st.theme || 'dark') === b.dataset.theme));
    });
    setValue('#setAccent', /^#[0-9a-f]{6}$/i.test(st.accent || '') ? st.accent : '#22d3ee');
    setValue('#setAccentHex', /^#[0-9a-f]{6}$/i.test(st.accent || '') ? st.accent : '#22d3ee');
    setValue('#setFont', st.fontSize || 13);
    setText('#setFontOut', (st.fontSize || 13) + 'px');
    setChecked('#setCompact', st.compact);
    setChecked('#setFinishSound', st.finishSound !== false);
    var seasonalOn = st.seasonalThemes !== false;
    setChecked('#setSeasonal', seasonalOn);
    var override = (st.seasonOverride && (st.seasonOverride === 'auto' || SEASONS[st.seasonOverride]))
      ? st.seasonOverride : 'auto';
    setValue('#setSeasonOverride', override);
    var seasonNow = resolveSeason(st);
    var seasonSel = $('#setSeasonOverride');
    if (seasonSel) seasonSel.disabled = !seasonalOn;
    var accentIn = $('#setAccent'), accentHexIn = $('#setAccentHex');
    if (accentIn) accentIn.disabled = !!seasonNow;
    if (accentHexIn) accentHexIn.disabled = !!seasonNow;
    var seasonNote = $('#setSeasonNote');
    if (seasonNote) {
      var fromURL = seasonFromURL();
      if (fromURL === 'off') {
        seasonNote.textContent = 'Seasonal art is off for this window (?season=off in the URL). Saved settings still apply.';
      } else if (fromURL) {
        seasonNote.textContent = 'Previewing ' + SEASONS[seasonNow].label + ' from the URL (?season=' + fromURL + '). Saved settings still apply.';
      } else if (!seasonalOn) {
        seasonNote.textContent = 'Seasonal pixel art is off. Turn it back on for the four seasonal scenes and the holiday calendar (Christmas Eve, Christmas, New Year, Halloween, Easter, Lunar New Year and more).';
      } else if (override !== 'auto') {
        seasonNote.textContent = 'Showing ' + SEASONS[seasonNow].label + ' (preview). Your accent colour is paused while a season is active — pick Auto to follow the date.';
      } else {
        seasonNote.textContent = 'Now showing: ' + SEASONS[seasonNow].label + '. Your accent colour is paused while a season is active; turn seasonal art off to use it.';
      }
    }
    setChecked('#setMusic', st.musicEnabled !== false);
    setValue('#setVolume', typeof st.musicVolume === 'number' ? st.musicVolume : 25);
    setText('#setVolumeOut', (typeof st.musicVolume === 'number' ? st.musicVolume : 25) + '%');
    setChecked('#setMuffle', st.muffle !== false);
    setChecked('#setAutoCompress', st.autoCompress !== false);
    setValue('#setFloor', st.compressFloor || 10000);
    setValue('#setPctSmall', st.compressPctSmall || 5);
    setValue('#setPctMid', st.compressPctMid || 8);
    setValue('#setSandbox', S.workspace || '');
    setText('#setSandboxNote', S.sandboxIsDefault
      ? 'This is the default workspace. ' + (S.defaultSandbox || '')
      : 'Default: ' + (S.defaultSandbox || '—'));
    var proxyNote = $('#setProxyNote');
    if (proxyNote) {
      proxyNote.textContent = S.proxy
        ? 'Outbound proxy: ' + S.proxy + ' (the default port is MECH in A1Z26: 13-5-3-8 → 13538). Set MECH_PROXY to override or MECH_PROXY=off for direct.'
        : 'Outbound proxy: direct. Set MECH_PROXY to http://127.0.0.1:13538 (MECH in A1Z26: 13-5-3-8) or another URL.';
    }

    var skills = S.skills || [];
    var active = S.activeSkill || 'build';
    function skillRow(sk) {
      var custom = !sk.builtin;
      return '<li data-skill-use="' + esc(sk.id) + '" class="' + (sk.id === active ? 'is-active' : '') + '">' +
        '<span><span class="skill-name">' + esc(sk.name) + '</span> ' +
          '<span class="skill-meta">' + esc(sk.mode || 'build') + '</span></span>' +
        '<span class="set-inline">' +
          '<span class="skill-tag">' + (custom ? 'custom' : 'built-in') + '</span>' +
          (custom ? '<button class="btn btn--small btn--danger" type="button" data-skill-remove="' + esc(sk.id) + '">Remove</button>' : '') +
        '</span></li>';
    }
    /* The ten built-ins are bundled behind one dropdown button; the
       operator's own skills stay listed. Open state survives re-renders
       via skillsBuiltinsOpen, not just the DOM. */
    var builtins = skills.filter(function (sk) { return sk.builtin; });
    var customs = skills.filter(function (sk) { return !sk.builtin; });
    setHTML($('#setSkillList'),
      '<div class="skill-group">' +
        '<button type="button" class="skill-group__head" id="skillBuiltinToggle" aria-expanded="' + skillsBuiltinsOpen + '">' +
          '<span>Built-in skills</span><span class="skill-group__count">' + builtins.length + '</span>' +
          '<svg class="ic ic--sm skill-group__chev" aria-hidden="true"><use href="#i-chev"/></svg>' +
        '</button>' +
        '<ul class="skill-list" id="skillBuiltinList"' + (skillsBuiltinsOpen ? '' : ' hidden') + '>' +
          builtins.map(skillRow).join('') +
        '</ul>' +
      '</div>' +
      (customs.length ? '<ul class="skill-list">' + customs.map(skillRow).join('') + '</ul>' : ''));

    var builtinToggle = $('#skillBuiltinToggle');
    /* onclick, not addEventListener: renderSettings runs on every poll, and
       the cached DOM node would accumulate one listener per poll — a click
       then toggled an even number of times and appeared to do nothing. */
    if (builtinToggle) builtinToggle.onclick = function () {
      skillsBuiltinsOpen = !skillsBuiltinsOpen;
      builtinToggle.setAttribute('aria-expanded', String(skillsBuiltinsOpen));
      var list = $('#skillBuiltinList');
      if (list) list.hidden = !skillsBuiltinsOpen;
    };

    /* Row clicks are delegated once in wire() — attaching per render here
       piled a new listener on the cached nodes every 250ms poll. */
  }

  /* The skills picker. It lists every built-in and every skill the operator
     added, and applies the chosen one to the active session. */
  /* Bundles panel: one card per installable set, Install applies it in
     the backend (skills + MCP/plugin configs + hot reload) in one click. */
  function renderBundles() {
    if (overlay !== 'bundles' || !S) return;
    var list = $('#bundlesList');
    if (!list) return;
    var bundles = S.bundles || [];
    if (!bundles.length) {
      list.innerHTML = '<p class="panel__p">No bundles ship with this build.</p>';
      return;
    }
    list.innerHTML = bundles.map(function (b) {
      var contents = [];
      if (b.skills && b.skills.length) contents.push('Skills: ' + b.skills.join(', '));
      if (b.mcpServers && b.mcpServers.length) contents.push('MCP servers: ' + b.mcpServers.join(', '));
      if (b.plugins && b.plugins.length) contents.push('Plugins: ' + b.plugins.join(', '));
      return '<section class="bundle-card">' +
        '<div class="bundle-card__head"><h3>' + esc(b.name) + '</h3>' +
          '<span class="skill-tag">' + (b.installed ? 'installed' : 'bundle') + '</span></div>' +
        '<p class="panel__p">' + esc(b.description) + '</p>' +
        (contents.length ? '<p class="mono-dim bundle-card__contents">' + esc(contents.join(' · ')) + '</p>' : '') +
        (b.note ? '<p class="set-note bundle-card__note">' + esc(b.note) + '</p>' : '') +
        '<div class="bundle-card__actions">' +
          '<button type="button" class="btn btn--approve" data-bundle-install="' + esc(b.id) + '"' + (b.installed ? ' disabled' : '') + '>' +
          (b.installed ? 'Installed' : 'Install bundle') + '</button>' +
        '</div>' +
        '</section>';
    }).join('');
  }

  function renderSkills() {
    if (overlay !== 'skills' || !S) return;
    var skills = S.skills || [];
    var active = S.activeSkill || 'build';
    setHTML($('#skillPicker'), skills.map(function (sk) {
      var custom = !sk.builtin;
      return '<li data-skill-use="' + esc(sk.id) + '" role="button" tabindex="0" class="' +
          (sk.id === active ? 'is-active' : '') + '">' +
        '<span><span class="skill-name">' + esc(sk.name) + '</span>' +
          (sk.hint ? '<span class="skill-hint">' + esc(sk.hint) + '</span>' : '') + '</span>' +
        '<span class="set-inline">' +
          '<span class="skill-meta">' + esc(sk.mode || 'build') + '</span>' +
          '<span class="skill-tag">' + (custom ? 'custom' : 'built-in') + '</span>' +
        '</span></li>';
    }).join(''));
    /* Row clicks/keys are delegated once in wire(), same pile-up fix as
       the settings skill rows. */
  }

  var setupStep = 0;
  function renderSetup() {
    if (overlay !== 'setup' || !S) return;
    setText('#setupStep', (setupStep + 1) + ' of 2');
    $('#setupBack').style.visibility = setupStep === 0 ? 'hidden' : 'visible';
    $('#setupNext').textContent = setupStep === 1 ? 'Finish' : 'Continue';
    var body = $('#setupBody');
    if (setupStep === 0) {
      body.innerHTML = '<div class="setup-step">' +
        '<h3>Welcome to Mech</h3>' +
        '<p>Mech is a coding workbench with a sandboxed workspace, an approval gate before every tool call, and one conversation per session. This takes a moment.</p>' +
        '<p>The tools work inside one folder. The default workspace is:</p>' +
        '<p class="setup-path">' + esc(S.defaultSandbox || '%TEMP%\\mech-sandbox') + '</p>' +
        '<p>' + (S.sandboxIsDefault ? 'The app is already pointed at it.' : 'The app is currently pointed at <b>' + esc(S.workspace || '—') + '</b>.') + '</p>' +
        '<div class="setup-choices">' +
          '<button class="btn btn--small" id="setupUseDefault" type="button">Use the default workspace</button>' +
          '<button class="btn btn--small" id="setupPickFolder" type="button">Choose a folder…</button>' +
        '</div></div>';
      $('#setupUseDefault').addEventListener('click', function () { act('workspace-default'); });
      $('#setupPickFolder').addEventListener('click', function () {
        fetch('/api/browse').then(function (r) { return r.json(); }).then(function (d) {
          if (d.path) act('workspace', d.path);
        }).catch(function () {});
      });
    } else {
      var st = settingsOf();
      body.innerHTML = '<div class="setup-step">' +
        '<h3>Look and sound</h3>' +
        '<p>Pick a theme now; everything here is in Settings later.</p>' +
        '<div class="seg seg--small" id="setupTheme" role="radiogroup" aria-label="Theme">' +
          ['dark', 'light', 'system'].map(function (t) {
            return '<button type="button" data-theme="' + t + '" role="radio" aria-checked="' +
              String((st.theme || 'dark') === t) + '">' + t.toUpperCase() + '</button>';
          }).join('') +
        '</div>' +
        '<p>' + (S.providerReady
          ? 'A provider is connected: <b>' + esc(S.providerLabel || S.provider) + '</b>.'
          : 'No provider key yet. You can add one from the model picker at any time.') + '</p>' +
        '<p>The background music is ' + (st.musicEnabled !== false ? 'on' : 'off') +
          '. Change it in Settings, or right-click the music button for volume.</p>' +
        '</div>';
      $$('#setupTheme button[data-theme]').forEach(function (b) {
        b.addEventListener('click', function () {
          saveSettings({ theme: b.dataset.theme });
          renderSetup();
        });
      });
    }
  }

  function finishSetup() {
    act('setup-done').then(function () {
      setupStep = 0;
      if (overlay === 'setup') closeOverlay();
      if (S && S.needsKey) openOverlay('key');
    });
  }

  /* Only the real window gets the first-run wizard. The headless harness
     drives the same app without a window and must not be blocked by it. */
  function maybeSetup() {
    if (!S || S.setupDone || overlay || !window.runtime) return false;
    setupStep = 0;
    openOverlay('setup');
    return true;
  }

  function renderBar() {
    setText('#pathText', S.workspaceName || S.workspace || '—');
    setTitle($('#pathText'), S.workspace || '');
    var policyBtn = $('#policyBtn');
    if (policyBtn) {
      var pm = (S.approvalMode || 'Zero').toLowerCase();
      setText('#policyBtn', (pm === 'full' ? '✓ ' : pm === 'balanced' ? '⚖ ' : pm === 'custom' ? '⚙ ' : '⛔ ') +
        (S.approvalMode || 'Zero'));
      setTitle(policyBtn, 'Approvals: ' + (S.approvalMode || 'Zero') + ' — how much the app asks before a tool runs');
      policyBtn.classList.toggle('live', pm === 'full' || pm === 'balanced');
    }
    var mv = $('#modelValue');
    var model = S.model || '';
    setText('#modelValue', (model.indexOf('/') >= 0 ? model.slice(model.indexOf('/') + 1) : model) || '—');
    setTitle(mv, model + ' · ' + (S.providerLabel || providerLabel(S.provider)) + ' (Ctrl+K)');
    setText('#effortValue', effortLabel(S.effort));
    $('#livePill').classList.toggle('offline', !S.live);
    setText('#liveText', S.live ? 'LIVE' : 'OFFLINE');
    setTitle($('#livePill'), S.live
      ? 'Runtime: live provider calls'
      : 'Runtime: no provider connected — open the model picker to add a key');
  }

  function renderMode() {
    var m = mode();
    $$('#modeSeg button[data-mode]').forEach(function (b) {
      b.setAttribute('aria-checked', String(b.dataset.mode === m));
    });
    $('#composer').dataset.mode = m;
    var sk = null, skills = S.skills || [];
    for (var i = 0; i < skills.length; i++) if (skills[i].id === S.activeSkill) sk = skills[i];
    var custom = sk && !sk.builtin;
    setText('#composerMode', sk ? sk.name : modeLabel(m));
    setTitle($('#composerMode'), 'Skill: ' + (sk ? sk.name : 'Build') +
      (custom ? ' (' + modeLabel(m) + ')' : '') + ' — click to choose');
  }

  /* One provider quota window, straight from the response headers. A quota
     the provider did not send is shown as unavailable, never invented. */
  function renderRate() {
    var row = $('#rateRow'), bar = $('#rateBar'), num = $('#rateNum'), unit = $('#rateUnit'), reset = $('#rateReset');
    var r = S.rate;
    var box = $('#rateBox');
    if (!r || (!r.limit && !r.remaining)) {
      lastRateSig = '';
      lastRateAt = 0;
      num.textContent = '—';
      unit.textContent = 'no quota';
      bar.style.width = '0%';
      reset.textContent = '';
      row.removeAttribute('data-tone');
      row.setAttribute('data-noquota', '');
      box.setAttribute('data-noquota', '');
      box.removeAttribute('data-stale');
      var none = 'The provider sent no rate-limit headers.';
      box.title = none;
      box.setAttribute('aria-label', none);
      return;
    }
    var sig = JSON.stringify(r) + '|' + S.provider;
    if (sig !== lastRateSig) {
      lastRateSig = sig;
      lastRateAt = Date.now();
    }
    row.removeAttribute('data-noquota');
    box.removeAttribute('data-noquota');
    var left = r.limit > 0 ? clamp(r.remaining / r.limit, 0, 1) : 0;
    var used = 1 - left;
    var tone = used >= 0.9 ? 'red' : used >= 0.7 ? 'amber' : '';
    if (tone) row.dataset.tone = tone; else row.removeAttribute('data-tone');
    bar.style.width = Math.round(left * 100) + '%';
    num.textContent = r.remaining;
    unit.textContent = 'req';
    var age = lastRateAt ? Math.max(0, Math.round((Date.now() - lastRateAt) / 1000)) : 0;
    var stale = age >= 120;
    box.toggleAttribute('data-stale', stale);
    var ageLabel = age < 60 ? age + 's ago' : Math.floor(age / 60) + 'm ago';
    var resetText = r.reset ? 'resets ' + r.reset : (r.limit ? 'of ' + r.limit : '');
    if (stale) resetText = (resetText ? resetText + ' · ' : '') + 'stale ' + ageLabel;
    reset.textContent = resetText;
    var tip = r.remaining + ' of ' + r.limit + ' requests left' +
      (r.reset ? ' · resets ' + r.reset : '') + ' · updated ' + ageLabel;
    box.title = tip;
    box.setAttribute('aria-label', tip);
  }

  /* Ookla, but tok/s: the gauge is fed by S.speed, which the Go side updates
     on every streamed delta of a /speedtest run. */
  function renderSpeed() {
    if (overlay !== 'speed' || !S) return;
    var r = S.speed;
    var v = r ? (r.tokPerSec || 0) : 0;
    var max = Math.max(100, Math.ceil(v / 50) * 50);
    var frac = Math.min(1, v / max);
    var arc = $('#speedArc'), needle = $('#speedNeedle');
    if (arc) arc.style.strokeDashoffset = String(251.3 * (1 - frac));
    if (needle) needle.setAttribute('transform', 'rotate(' + (-90 + 180 * frac) + ' 100 104)');
    setText('#speedBig', r && (r.running || r.tokPerSec) ? String(v) : '—');
    setText('#speedPing', r && r.ttftMs ? r.ttftMs + ' ms' : '—');
    setText('#speedDown', r && r.tokPerSec ? r.tokPerSec + ' tok/s' : '—');
    setText('#speedUp', r && r.uploadTokPerSec ? r.uploadTokPerSec + ' tok/s' : '—');
    if (r && r.label) {
      setText('#speedLabel', r.label +
        (r.outTokens ? ' · ' + r.outTokens + ' tokens out' : ''));
    }
    if (!r && S.status && /speed/i.test(S.status)) setText('#speedLabel', S.status);
    var go = $('#speedGo');
    if (go) {
      go.disabled = !!(r && r.running);
      go.textContent = r && r.running ? 'TESTING…' : (r && r.done ? 'AGAIN' : 'GO');
    }
  }

  function tabButtonHTML(x, i, cls) {
    var st = statusOf(x.status);
    var active = x.id === S.active;
    return '<button type="button" class="' + cls + (active ? ' is-active' : '') + '"' +
      ' role="tab" aria-selected="' + active + '"' +
      ' data-status="' + esc(String(x.status || 'Idle').toLowerCase().replace(/\s+/g, '-')) + '"' +
      ' data-session="' + esc(x.id) + '"' +
      ' title="' + esc(x.title + ' — ' + st.label + (x.pending ? ' · ' + x.pending + ' awaiting approval' : '') +
        ' — right-click for more') + '">' +
      '<span class="' + cls + '__idx">' + (i + 1) + '</span>' +
      '<span class="' + cls + '__name">' + esc(x.title) + '</span>' +
      '<span class="' + cls + '__state">' + icon(x.pending ? 'i-warn' : st.icon,
        x.status === 'Running' ? 'spin' : '') + '</span>' +
      '</button>';
  }

  function wireTabButtons(sel) {
    $$(sel + ' [data-session]').forEach(function (b) {
      if (b.dataset.wired) return;
      b.dataset.wired = '1';
      b.addEventListener('click', function () { switchTo(b.dataset.session); });
      b.addEventListener('contextmenu', function (ev) {
        ev.preventDefault();
        openTabMenu(b.dataset.session, ev.clientX, ev.clientY);
      });
      b.addEventListener('auxclick', function (ev) {
        if (ev.button === 1) { ev.preventDefault(); act('delete', b.dataset.session); }
      });
    });
  }

  function renderTabs() {
    var s = S.sessions || [];
    setHTML($('#tabs'), s.map(function (x, i) { return tabButtonHTML(x, i, 'session'); }).join(''));
    setHTML($('#hTabs'), s.map(function (x, i) { return tabButtonHTML(x, i, 'htab'); }).join(''));
    wireTabButtons('#tabs');
    wireTabButtons('#hTabs');
    /* Keep the active horizontal tab in view without scrolling the page. */
    var strip = $('#hTabs');
    var activeH = strip && strip.querySelector('.htab.is-active');
    if (strip && activeH) {
      var left = activeH.offsetLeft - strip.offsetLeft;
      if (left < strip.scrollLeft || left + activeH.offsetWidth > strip.scrollLeft + strip.clientWidth) {
        strip.scrollLeft = Math.max(0, left - 24);
      }
    }
  }

  function renderSidebar() {
    var s = session() || {};
    var st = statusOf(s.status);
    setText('#runState', st.label);
    setAttr($('#runState'), 'data-status', String(s.status || 'Idle').toLowerCase());
    setText('#iProvider', providerLabel(S.provider).toLowerCase());
    setTitle($('#iProvider'), S.provider);
    setText('#iModel', S.model || '—');
    setTitle($('#iModel'), S.model || '');
    var idx = 0;
    for (var i = 0; i < (S.efforts || []).length; i++) if (S.efforts[i].id === S.effort) idx = i;
    setHTML($('#iEffort'), [0, 1, 2].map(function (n) {
      return '<i class="' + (n <= idx ? 'on' : '') + '"></i>';
    }).join(''));
    setText('#iEffortText', effortLabel(S.effort));
    var skill = null;
    for (var k = 0; k < (S.skills || []).length; k++) if (S.skills[k].id === S.activeSkill) skill = S.skills[k];
    setText('#iSkill', skill ? skill.name : 'Build');
    setTitle($('#iSkill'), skill ? skill.prompt : 'The skill that rides with every prompt');
    var used = Math.max(s.usage || 0, s.spent || 0);
    var budget = s.budget || 0;
    var pct = budget > 0 ? clamp(used / budget * 100, 1.5, 100) : 0;
    $('#iTokenBar').style.width = pct + '%';
    $('#iTokenBar').classList.toggle('hot', pct >= 80);
    setText('#iTokenText', fmtTokens(used) + (budget > 0 ? ' / ' + fmtTokens(budget) : ' tokens'));
    var ctxUsed = s.contextUsed || 0;
    var ctxLimit = s.contextLimit || 0;
    var ctxPct = s.contextPct || (ctxLimit > 0 ? ctxUsed / ctxLimit * 100 : 0);
    var ctxBar = $('#iCtxBar');
    if (ctxBar) {
      ctxBar.style.width = clamp(ctxLimit > 0 ? ctxPct : 0, ctxLimit > 0 ? 1.5 : 0, 100) + '%';
      ctxBar.classList.toggle('hot', ctxPct >= 80 && ctxPct < 95);
      ctxBar.classList.toggle('full', ctxPct >= 95);
    }
    setText('#iCtxText', ctxLimit > 0
      ? fmtTokens(ctxUsed) + ' / ' + fmtTokens(ctxLimit) + ' (' + Math.round(ctxPct) + '%)'
      : fmtTokens(ctxUsed) + ' tokens');
    setTitle($('#iCtxText'), ctxLimit > 0
      ? 'Context: ' + ctxUsed + ' of ' + ctxLimit + ' tokens used'
      : 'Context: ' + ctxUsed + ' tokens');
    setText('#iGoal', s.goal || '—');
    setTitle($('#iGoal'), s.goal || 'no goal set');
    setText('#iTask', s.task || '—');
    setValue('#iSandbox', S.workspace || '');

    var todos = S.todos || [];
    setText('#todoCount', todos.filter(function (t) { return !t.done; }).length);
    setHTML($('#todoList'), todos.length
      ? todos.map(function (t) {
          return '<li data-done="' + (t.done ? '1' : '0') + '">' +
            '<span class="todo-mark">' + (t.done ? '✓' : '·') + '</span>' +
            '<span class="todo-text">' + esc(t.text) + '</span></li>';
        }).join('')
      : '<li class="todo-empty">no tasks yet</li>');

    var allTools = (s.entries || []).filter(function (e) { return e.kind === 'tool' && e.summary; });
    var tools = toolLogAll ? allTools : allTools.slice(-5);
    var html = tools.map(function (t) {
      return '<li data-state="' + (t.success ? 'ok' : 'failed') + '">' +
        '<span class="toollog__dot"></span>' +
        '<span class="toollog__name">' + esc(t.tool) + '</span>' +
        '<span class="toollog__ms">' + esc(oneLine(t.summary).slice(0, 42)) + '</span></li>';
    }).join('');
    if (s.pending) {
      html += '<li data-state="pending"><span class="toollog__dot"></span>' +
        '<span class="toollog__name">' + esc(S.pending ? S.pending.tool : 'tool') + ' · waiting</span>' +
        '<span class="toollog__ms">—</span></li>';
    }
    if (!html) {
      html = '<li data-state="idle"><span class="toollog__dot"></span>' +
        '<span class="toollog__name">no calls yet</span><span class="toollog__ms"></span></li>';
    }
    setHTML($('#toolLog'), html);
    $('#toolCount').textContent = allTools.length + (s.pending ? 1 : 0);
    var allBtn = $('#toolLogAll');
    if (allBtn) {
      allBtn.textContent = toolLogAll ? '⌃' : '⋯';
      allBtn.title = toolLogAll ? 'Show only recent tool calls' : 'Show all ' + allTools.length + ' tool calls';
      allBtn.setAttribute('aria-pressed', String(toolLogAll));
    }
  }

  var GUARANTEES = [
    'Reads and writes resolve under the root only.',
    'Absolute, drive-letter, UNC and <code>..</code> paths are refused before joining.',
    'Windows device names (NUL, CON, COM1) are refused.',
    'A symlinked parent is canonicalised, then re-checked against the root.',
    'Reads and searches refuse files over 2 MiB or holding a NUL byte.',
    'Every call waits for an explicit approval.',
    'A delegated subagent may only read: its own calls are not gated one by one.'
  ];

  function inspectorHTML() {
    var s = session() || {};
    var st = statusOf(s.status);
    var todos = S.todos || [];
    var allTools = (s.entries || []).filter(function (e) { return e.kind === 'tool' && e.summary; });
    var tools = (toolLogAll ? allTools : allTools.slice(-5));
    var toolHTML = tools.length
      ? tools.map(function (t) {
          return '<li data-state="' + (t.success ? 'ok' : 'failed') + '">' +
            '<span class="toollog__dot"></span><span class="toollog__name">' + esc(t.tool) + '</span>' +
            '<span class="toollog__ms">' + esc(oneLine(t.summary).slice(0, 42)) + '</span></li>';
        }).join('')
      : '<li data-state="idle"><span class="toollog__dot"></span><span class="toollog__name">no calls yet</span><span></span></li>';
    return '' +
      '<section class="side__sec">' +
        '<div class="side__h"><span>SESSIONS</span></div>' +
        '<div class="sessions">' + (S.sessions || []).map(function (x, i) {
          var xs = statusOf(x.status);
          return '<button type="button" class="session' + (x.id === S.active ? ' is-active' : '') + '"' +
            ' data-drawer-i="' + i + '"><span class="session__idx">' + (i + 1) + '</span>' +
            '<span class="session__name">' + esc(x.title) + '</span>' +
            '<span class="session__state">' + icon(xs.icon, x.status === 'Running' ? 'spin' : '') + '</span></button>';
        }).join('') + '</div>' +
      '</section>' +
      '<section class="side__sec">' +
        '<div class="side__h"><span>RUN</span><span class="side__count">' + esc(st.label) + '</span></div>' +
        '<dl class="kv">' +
          '<dt>provider</dt><dd>' + esc(providerLabel(S.provider).toLowerCase()) + '</dd>' +
          '<dt>model</dt><dd class="kv__mono">' + esc(S.model || '—') + '</dd>' +
          '<dt>effort</dt><dd>' + esc(effortLabel(S.effort)) + '</dd>' +
          '<dt>runtime</dt><dd>' + (S.live ? 'live provider' : 'offline — connect a provider') + '</dd>' +
          '<dt>goal</dt><dd class="kv__muted">' + esc(s.goal || '—') + '</dd>' +
          '<dt>approvals</dt><dd>' + esc(S.approvalMode || 'Zero') + '</dd>' +
        '</dl>' +
      '</section>' +
      '<section class="side__sec">' +
        '<div class="side__h"><span>TASKS</span><span class="side__count">' +
          todos.filter(function (t) { return !t.done; }).length + '</span></div>' +
        '<ul class="todo-list">' + (todos.length
          ? todos.map(function (t) {
              return '<li data-done="' + (t.done ? '1' : '0') + '">' +
                '<span class="todo-mark">' + (t.done ? '✓' : '·') + '</span>' +
                '<span class="todo-text">' + esc(t.text) + '</span></li>';
            }).join('')
          : '<li class="todo-empty">no tasks yet</li>') + '</ul>' +
      '</section>' +
      '<section class="side__sec">' +
        '<div class="side__h"><span>TOOLS</span><span class="side__count">' + allTools.length + '</span></div>' +
        '<ul class="toollog">' + toolHTML + '</ul>' +
        '<dl class="kv"><dt>allowed</dt><dd class="kv__mono">' + esc((S.tools || []).join(', ')) + '</dd></dl>' +
      '</section>' +
      '<section class="side__sec side__sec--last">' +
        '<div class="side__h"><span>SANDBOX</span></div>' +
        '<p class="sandbox">' + esc(S.workspace || '—') + '</p>' +
        '<p class="side__note">' + GUARANTEES.map(function (g) { return g; }).join(' ') + '</p>' +
      '</section>';
  }

  function renderDrawer() {
    setHTML($('#drawerBody'), inspectorHTML());
    $$('#drawerBody [data-drawer-i]').forEach(function (b) {
      b.addEventListener('click', function () {
        var i = Number(b.dataset.drawerI);
        if (S.sessions[i]) switchTo(S.sessions[i].id);
        closeDrawer();
      });
    });
  }

  var TRANSCRIPT_WINDOW = 160;

  function renderTranscript() {
    var s = session();
    var entries = (s && s.entries) ? s.entries : [];
    var q = overlay === 'search' ? (searchRegex ? '' : searchQ) : (S.search || '');
    var tail = entries.length + '|' +
      (entries.length ? JSON.stringify(entries[entries.length - 1]) : '') + '|' + (s ? s.status : '');
    var start = 0;
    if (s && entries.length > TRANSCRIPT_WINDOW && !showOldEntries[s.id]) {
      start = entries.length - TRANSCRIPT_WINDOW;
    }
    var sig = entries.length + '|' + start + '|' + q + '|' + searchWord + searchRegex + '|' +
      JSON.stringify(expanded) + '|' + tail;
    var transcript = $('#transcript');
    if (sig === transcriptSig) return;
    transcriptSig = sig;

    var wrap = $('#transcriptWrap');
    var stick = atBottom(wrap);
    if (!entries.length) {
      transcript.innerHTML = emptyHTML();
      transcriptSeen = true;
      hideJump();
      return;
    }
    /* Scrolled up while new rows arrived: offer the way back instead of
       dragging the reader away from what they were reading. */
    if (transcriptSeen && !stick && tail !== lastTail) showJump();
    if (stick) hideJump();
    lastTail = tail;
    transcriptSeen = true;
    var html = '';
    if (start > 0) {
      html += '<button type="button" class="older-toggle" data-older="1">Show ' + start +
        ' older message' + (start === 1 ? '' : 's') + '</button>';
    }
    for (var ri = start; ri < entries.length; ri++) html += rowFor(entries[ri], ri, q);
    if (s && s.status === 'Running' && !S.pending) {
      html += '<div class="row row--agent"><div class="gutter"><span class="gutter__role">MACH-1</span></div>' +
        '<div class="body"><span class="thinking"><span class="thinking__bars"><i></i><i></i><i></i></span>working</span></div></div>';
    }
    transcript.innerHTML = html;
    $$('#transcript [data-older]').forEach(function (b) {
      b.addEventListener('click', function () {
        if (s) showOldEntries[s.id] = true;
        transcriptSig = null;
        renderTranscript();
        wrap.scrollTop = 0;
      });
    });
    $$('#transcript [data-act="expand"]').forEach(function (b) {
      b.addEventListener('click', function () {
        var key = b.dataset.i;
        var entry = entries[Number(key)];
        /* Reasoning rows start open (undefined !== false); tool rows start
           closed. Toggle each from its own default. */
        if (entry && entry.kind === 'reasoning') expanded[key] = expanded[key] === false;
        else expanded[key] = !expanded[key];
        renderTranscript();
      });
    });
    $$('#transcript [data-copy]').forEach(function (b) {
      b.addEventListener('click', function (ev) {
        ev.preventDefault();
        ev.stopPropagation();
        if (b.dataset.copy === 'code') {
          var code = b.parentNode && b.parentNode.querySelector('code');
          copyText(code ? code.textContent : '');
          return;
        }
        var e = entries[Number(b.dataset.i)];
        copyText(e ? e.text : '');
      });
    });
    if (stick) wrap.scrollTop = wrap.scrollHeight;
  }

  function atBottom(wrap) {
    return wrap.scrollHeight - wrap.scrollTop - wrap.clientHeight < 40;
  }
  function showJump() {
    var b = $('#jumpLatest');
    if (b) b.hidden = false;
  }
  function hideJump() {
    var b = $('#jumpLatest');
    if (b) b.hidden = true;
  }

  function rowFor(e, i, q) {
    var at = e.at ? ' title="' + esc(e.at) + '"' : '';
    if (e.kind === 'user') {
      var chips = (e.attachments || []).map(function (a) { return attachmentChip(a, false); }).join('');
      return '<div class="row row--user" data-i="' + i + '"' + at + '>' +
        '<div class="gutter"><span class="gutter__role">YOU</span></div>' +
        '<div class="body"><p>' + fmt(e.text, q) + '</p>' +
          (chips ? '<div class="attach-row">' + chips + '</div>' : '') +
          '<button type="button" class="copy-btn copy-btn--block" data-copy="msg" data-i="' + i + '"' +
            ' title="Copy this message">Copy</button>' +
        '</div></div>';
    }
    if (e.kind === 'assistant') {
      return '<div class="row row--agent" data-i="' + i + '"' + at + '>' +
        '<div class="gutter"><span class="gutter__role">MACH-' + (sessionIndex() + 1) + '</span></div>' +
        '<div class="body"><div class="agent-head"><span class="tag live">LIVE</span>' +
          '<button type="button" class="copy-btn" data-copy="msg" data-i="' + i + '"' +
            ' title="Copy this message">Copy</button></div>' +
          '<div class="prose">' + mdBlocks(e.text, q) + '</div></div></div>';
    }
    if (e.kind === 'reasoning') {
      /* Reasoning is open while it streams and can be folded away; the
         answer below it stays the only thing that reads as Mech's reply. */
      var rOpen = expanded[i] !== false;
      var rText = e.text || '';
      return '<div class="row row--reasoning" data-i="' + i + '"' + at + '>' +
        '<div class="gutter"><span class="gutter__role">THINK</span></div>' +
        '<div class="body">' +
          '<div class="reasoning-head">' +
            '<button type="button" class="reasoning-line" data-act="expand" data-i="' + i + '"' +
              ' aria-expanded="' + rOpen + '">' +
              icon('i-chev', 'chev ic--sm') +
              '<span class="name">Reasoning</span>' +
              '<span class="meta">' + rText.length + ' chars</span>' +
            '</button>' +
            '<button type="button" class="copy-btn" data-copy="msg" data-i="' + i + '"' +
              ' title="Copy the reasoning">Copy</button>' +
          '</div>' +
          '<div class="reasoning-out"' + (rOpen ? '' : ' hidden') + '>' + esc(rText) + '</div>' +
        '</div></div>';
    }
    if (e.kind === 'tool') {
      var open = !!expanded[i];
      var state = e.success ? 'ok' : 'failed';
      return '<div class="row row--tool" data-i="' + i + '"' + at + '>' +
        '<div class="gutter">' + icon('i-tool', 'ic--sm') + '</div>' +
        '<div class="body">' +
          '<button type="button" class="tool-line" data-act="expand" data-i="' + i + '"' +
            ' data-state="' + state + '" aria-expanded="' + open + '">' +
            '<span class="state">' + icon(e.success ? 'i-ok' : 'i-x', 'ic--sm') + '</span>' +
            '<span class="name">' + esc(e.tool || 'tool') + '</span>' +
            '<span class="target">' + marked(e.summary || '', q) + '</span>' +
            icon('i-chev', 'chev ic--sm') +
          '</button>' +
          (open ? '<button type="button" class="copy-btn copy-btn--block" data-copy="tool" data-i="' + i + '"' +
            ' title="Copy the tool output">Copy output</button>' : '') +
          '<pre class="tool-out"' + (open ? '' : ' hidden') + '>' + esc(e.text || '') + '</pre>' +
        '</div></div>';
    }
    var role = e.kind === 'goal' ? 'GOAL' : 'SYS';
    return '<div class="row row--system" data-i="' + i + '"' + at + '>' +
      '<div class="gutter"><span class="gutter__role">' + role + '</span></div>' +
      '<div class="body"><span class="sys-text">' + fmt(e.text, q) + '</span>' +
        '<button type="button" class="copy-btn" data-copy="msg" data-i="' + i + '"' +
          ' title="Copy this message">Copy</button></div></div>';
  }

  function emptyHTML() {
    return '<div class="empty">' +
      '<div class="empty__glyph">' + icon('i-terminal') + '</div>' +
      '<h3>Nothing in this session yet</h3>' +
      '<p>Describe the change, or type <code>/</code> for commands. Mech reads and writes only inside the workspace, and every tool call waits for approval.</p>' +
      '<div class="empty__keys">' +
        '<span><kbd>Enter</kbd> send</span>' +
        '<span><kbd>/</kbd> commands</span>' +
        '<span><kbd>Ctrl K</kbd> model</span>' +
      '</div></div>';
  }

  function renderApproval() {
    var band = $('#approval');
    var p = S.pending;
    if (!p) { band.hidden = true; return; }
    band.hidden = false;
    band.classList.toggle('is-wrap', diffWrap);
    var wrapBtn = $('#btnDiffWrap');
    if (wrapBtn) {
      wrapBtn.setAttribute('aria-pressed', String(diffWrap));
      wrapBtn.textContent = diffWrap ? 'No wrap' : 'Wrap';
    }
    var alwaysBtn = $('#btnAlways');
    if (alwaysBtn) {
      alwaysBtn.title = 'Approve this call and always allow ' + (p.tool || 'this tool') + ' without asking again';
      alwaysBtn.hidden = false;
    }
    $('#apTool').textContent = p.tool || 'tool';
    $('#apTarget').textContent = p.path || p.reason || '';
    $('#apTarget').title = p.path || p.reason || '';
    var oldLines = p.old || [], newLines = p.new || [];
    setHTML($('#apMeta'), '<span class="add">+' + newLines.length + '</span> ' +
      '<span class="del">−' + oldLines.length + '</span>');
    var rows = [];
    if (p.path) {
      rows.push({ t: 'meta', text: '--- a/' + p.path });
      rows.push({ t: 'meta', text: '+++ b/' + p.path });
    }
    oldLines.forEach(function (line, n) {
      rows.push({ t: 'del', num: String(n + 1), sign: '−', text: line });
    });
    newLines.forEach(function (line, n) {
      rows.push({ t: 'add', num: String(n + 1), sign: '+', text: line });
    });
    if (!rows.length) rows.push({ t: 'meta', text: p.reason || p.tool || 'This tool has no preview.' });
    setHTML($('#diff'), rows.map(function (r) {
      if (r.t === 'meta' || r.t === 'hunk') {
        return '<div class="dline dline--' + r.t + '"><span class="dline__text">' + esc(r.text) + '</span></div>';
      }
      return '<div class="dline dline--' + r.t + '">' +
        '<span class="dline__num">' + esc(r.num || '') + '</span>' +
        '<span class="dline__sign">' + esc(r.sign || '') + '</span>' +
        '<span class="dline__text">' + esc(String(r.text).replace(/^[+\- ]/, '')) + '</span></div>';
    }).join(''));
    $('#apHint').textContent = p.tool === 'subagent'
      ? 'A subagent reads the workspace on your behalf. It cannot write, and its reads are not gated one by one.'
      : p.path ? 'The removed and added lines are the whole change.'
               : 'This tool has no preview. Approve or deny it.';
  }

  function composerStats(v) {
    var text = String(v == null ? '' : v);
    var chars = text.length;
    var words = text.trim() ? text.trim().split(/\s+/).length : 0;
    var tokens = text.trim() ? Math.max(1, Math.round(chars / 4)) : 0;
    return { chars: chars, words: words, tokens: tokens };
  }

  function updateComposerStats() {
    var inp = $('#input');
    var node = $('#count');
    if (!inp || !node) return;
    var st = composerStats(inp.value);
    node.textContent = String(st.chars);
    node.title = st.chars + ' character' + (st.chars === 1 ? '' : 's') + ' · ' +
      st.words + ' word' + (st.words === 1 ? '' : 's') + ' · about ' + st.tokens + ' token' + (st.tokens === 1 ? '' : 's');
    node.setAttribute('aria-label', node.title);
  }

  function renderQueuedChip(s) {
    var chip = $('#queuedChip');
    if (!chip) return;
    var q = s ? queuedSends[s.id] : '';
    if (!q) { chip.hidden = true; chip.innerHTML = ''; return; }
    chip.hidden = false;
    chip.innerHTML = '<span class="queued-chip__text">Queued after this run: ' + esc(oneLine(q).slice(0, 120)) + '</span>' +
      '<button type="button" class="queued-chip__cancel" data-queue-cancel title="Cancel the queued message">Cancel</button>';
  }

  function renderComposer() {
    var s = session();
    var inp = $('#input');
    if (s && s.id !== lastSession) {
      lastSession = s.id;
      inp.value = s.draft || '';
    }
    updateComposerStats();
    var running = !!s && (s.status === 'Running' || s.status === 'Needs input');
    var send = $('#send');
    send.classList.toggle('is-stop', running);
    $('#sendLabel').textContent = running ? 'Stop' : 'Send';
    send.title = running ? 'Stop the run (Esc) — Enter with text queues the next message' : 'Send (Enter)';
    var use = send.querySelector('use');
    if (use) use.setAttribute('href', running ? '#i-stop' : '#i-send');
    var composer = $('#composer');
    if (composer) composer.classList.toggle('is-expanded', composerExpanded);
    var expand = $('#composerExpand');
    if (expand) {
      expand.setAttribute('aria-pressed', String(composerExpanded));
      expand.title = composerExpanded ? 'Shrink the composer (Ctrl+Shift+E)' : 'Expand the composer (Ctrl+Shift+E)';
      expand.setAttribute('aria-label', composerExpanded ? 'Shrink composer' : 'Expand composer');
    }
    inp.style.height = 'auto';
    var h = inp.scrollHeight + 2;
    var cap = composerExpanded ? 340 : 140;
    inp.style.height = Math.min(cap, h) + 'px';
    inp.style.overflowY = h > cap ? 'auto' : 'hidden';
    renderQueuedChip(s);
    renderAttachmentTray(s);
  }

  function renderStatus() {
    var s = session();
    var st = statusOf(s ? s.status : 'Idle');
    setHTML($('#statusRight'), '<b>' + esc(s ? s.title : '') + '</b>' +
      '<span class="statusbar__sep">·</span>' + (sessionIndex() + 1) + ' / ' + (S.sessions || []).length +
      '<span class="statusbar__sep">·</span>' + esc(st.label) +
      '<span class="statusbar__sep">·</span>' + esc(modeLabel(mode())) +
      '<span class="statusbar__status">' + esc(S.status || '') + '</span>');
    var hints = '<button type="button" class="hint-btn" data-hint="send" title="Send the prompt">Enter send</button>' +
      ' · <button type="button" class="hint-btn" data-hint="slash" title="Slash commands (Ctrl+L)">/ commands</button>' +
      ' · <button type="button" class="hint-btn" data-hint="model" title="Model and effort (Ctrl+K)">Ctrl+K model</button>' +
      ' · <button type="button" class="hint-btn" data-hint="search" title="Search the transcript (Ctrl+F)">Ctrl+F search</button>' +
      ' · <button type="button" class="hint-btn" data-hint="sessions" title="Open and saved sessions (Ctrl+Shift+P)">sessions</button>' +
      ' · <button type="button" class="hint-btn" data-hint="help" title="Keyboard shortcuts (F1)">F1 help</button>';
    if (S.pending) {
      hints = '<button type="button" class="hint-btn" data-hint="approve" title="Approve the pending call (Ctrl+Y)">Ctrl+Y approve</button>' +
        ' · <button type="button" class="hint-btn" data-hint="deny" title="Deny the pending call (Ctrl+N)">Ctrl+N deny</button>  —  ' + hints;
    } else if (s && (s.status === 'Running' || s.status === 'Needs input')) {
      hints = '<button type="button" class="hint-btn" data-hint="stop" title="Stop the run (Esc)">Esc stop</button>  —  ' + hints;
    }
    setHTML($('#hints'), hints);
    var bar = $('#statusBar');
    setAttr(bar, 'data-tone', (s && s.status === 'Failed') || /error/i.test(S.status || '') ? 'error' : '');
  }

  /* ── overlays ──────────────────────────────────────────────────────── */

  var OVERLAYS = {
    picker: '#ovPicker', help: '#ovHelp', search: '#ovSearch',
    key: '#ovKey', workspace: '#ovWorkspace', policy: '#ovPolicy', question: '#ovQuestion', bundles: '#ovBundles',
    rename: '#ovRename', confirm: '#ovConfirm', settings: '#ovSettings', skills: '#ovSkills',
    setup: '#ovSetup', sessions: '#ovSessions', speed: '#ovSpeed'
  };

  function openOverlay(name) {
    if (overlay === name) return;
    overlay = name;
    document.body.dataset.overlay = name;
    document.body.classList.add('has-overlay');
    if (name === 'picker') {
      picker.p = 0;
      for (var i = 0; i < (S.providers || []).length; i++) {
        if (S.providers[i].id === S.provider) picker.p = i;
      }
      picker.e = 1;
      for (var k = 0; k < (S.efforts || []).length; k++) {
        if (S.efforts[k].id === S.effort) picker.e = k;
      }
      picker.filter = '';
      picker.section = 0;
    }
    if (name === 'search') { searchQ = ''; searchIdx = 0; $('#searchInput').value = ''; }
    if (name === 'workspace') $('#wsPath').value = S.workspace || '';
    if (name === 'settings') renderSettings();
    if (name === 'setup') renderSetup();
    if (name === 'key') {
      keyFor = keyFor || (S && S.needsKey) || null;
      $('#keyInput').value = '';
    }
    if (name === 'sessions') {
      sessionsQ = '';
      sessionsIdx = 0;
      sessionsSig = '';
      $('#sessionsInput').value = '';
      loadSaved();
      renderSessions();
    }
    musicDuck();
    renderOverlay();
    renderStatus();
    var node = $(OVERLAYS[name]);
    var input = node && node.querySelector('input, textarea');
    if (input) setTimeout(function () { input.focus(); }, 25);
  }

  function closeOverlay() {
    if (!overlay) return;
    var was = overlay;
    var back = keyBack;
    keyBack = null;
    overlay = null;
    confirm = null;
    renameTarget = null;
    document.body.removeAttribute('data-overlay');
    document.body.classList.remove('has-overlay');
    musicDuck();
    renderTranscript();
    renderStatus();
    if (was === 'key' && back === 'picker') { openOverlay('picker'); return; }
    if ($('#input').offsetParent !== null) $('#input').focus();
  }

  function renderOverlay() {
    Object.keys(OVERLAYS).forEach(function (name) {
      var node = $(OVERLAYS[name]);
      node.setAttribute('aria-hidden', overlay === name ? 'false' : 'true');
    });
    if (overlay === 'picker') renderPicker();
    if (overlay === 'help') renderHelp();
    if (overlay === 'search') renderSearch();
    if (overlay === 'key') renderKey();
    if (overlay === 'policy') renderPolicy();
    if (overlay === 'question') renderQuestionOverlay();
    if (overlay === 'settings') renderSettings();
    if (overlay === 'skills') renderSkills();
    if (overlay === 'bundles') renderBundles();
    if (overlay === 'setup') renderSetup();
    if (overlay === 'sessions') renderSessions();
    if (overlay === 'speed') renderSpeed();
    if (overlay === 'confirm') {
      var kind = confirm && confirm.type;
      var clearing = kind === 'clear';
      var deleting = kind === 'delete-saved';
      var closingOthers = kind === 'close-others';
      var title = clearing ? 'Clear the workspace'
        : deleting ? 'Delete saved conversation'
        : closingOthers ? 'Close other tabs' : 'Close session';
      var text = clearing
        ? 'Remove every file and folder inside the workspace? The workspace itself stays open.'
        : deleting
          ? 'Delete the saved conversation "' + (confirm.title || 'Untitled') + '"?'
          : closingOthers
            ? 'Close every other tab and keep this one? Tabs with unsent drafts ask again.'
            : 'Close this session? Its transcript and unsent draft are discarded.';
      var note = clearing
        ? 'This cannot be undone. Files outside the workspace are untouched.'
        : deleting
          ? 'The saved transcript is removed from disk. Open tabs are untouched.'
          : closingOthers
            ? 'Running tabs that are closed are stopped.'
            : 'This cannot be undone.';
      setText('#confirmTitle', title);
      setText('#confirmText', text);
      setText('#confirmNote', note);
      setText('#confirmYes', deleting ? 'Delete' : closingOthers ? 'Close others' : clearing ? 'Clear workspace' : 'Close session');
    }
    sky.freeze(!!overlay);
  }

  function pickerVisibleModels(prov) {
    var allModels = S.pickerModels || [];
    var q = String(picker.filter || '').toLowerCase();
    var shown = allModels.filter(function (m) {
      return !q || m.toLowerCase().indexOf(q) >= 0;
    });
    return orderModels(shown, prov.id);
  }

  function renderPicker() {
    var provs = S.providers || [];
    if (!provs.length) return;
    picker.p = clamp(picker.p, 0, provs.length - 1);
    var prov = provs[picker.p];
    var allModels = S.pickerModels || [];
    var models = pickerVisibleModels(prov);
    /* The draft, not the top of the filtered view, is what the footer names
       and what Apply commits. Filtering only narrows what is on screen: a
       row's position in the filtered list is not its position in the real
       list, so never send that index back to the app. */
    var modelId = S.pickerModel || allModels[0] || '';
    /* Ollama needs no key, so it is usable and its footer should name the
       model like any other running provider. */
    var usable = providerHasKey(prov.id) || prov.id === 'ollama';

    var provHTML = provs.map(function (p, i) {
      var k = p.hasKey || p.id === 'ollama';
      /* How the catalog last landed matters more than key presence: a
         failed fetch means the model list on screen is the built-in
         fallback, and the row says so (full error in the title). */
      var sub, cls = '', title = '';
      if (p.fetchErr) {
        sub = 'fetch failed'; cls = ' warn'; title = p.fetchErr;
      } else if (!k) {
        sub = 'no key'; cls = ' warn';
      } else {
        sub = (p.id === 'ollama' ? 'local' : 'key') + (p.fetchAt ? ' · ' + p.fetchAt : '');
        if (p.fetchAt) title = 'catalog fetched ' + p.fetchAt;
      }
      return '<li class="pick-item' + (i === picker.p ? ' is-sel' : '') + '" data-p="' + i + '"' +
        ' data-provider="' + esc(p.id) + '"' + (title ? ' title="' + esc(title) + '"' : '') + '>' +
        '<span>' + esc(p.label) + '</span>' +
        '<span class="pick-sub' + cls + '">' + esc(sub) + '</span></li>';
    }).join('');
    var modelHTML = models.length
      ? models.map(function (m) {
          var fav = isFavModel(prov.id, m);
          return '<li class="pick-item' + (m === modelId ? ' is-sel' : '') + '" data-m="' + esc(m) + '"' +
            ' data-model="' + esc(m) + '">' +
            '<button type="button" class="fav-star' + (fav ? ' is-on' : '') + '" data-fav="' + esc(m) + '"' +
              ' title="' + (fav ? 'Unpin' : 'Pin to favourites') + '" aria-label="' +
              (fav ? 'Unpin ' : 'Pin ') + esc(m) + '">' + (fav ? '★' : '☆') + '</button>' +
            '<span class="pick-name">' + esc(m) + '</span>' +
            '<span class="pick-sub">' + (m === S.model ? 'current' : '') + '</span></li>';
        }).join('')
      : '<li class="pick-item is-dim">no models match</li>';
    var effortHTML = (S.efforts || []).map(function (e, i) {
      return '<li class="pick-item pick-item--stack' + (i === picker.e ? ' is-sel' : '') + '" data-e="' + i + '"' +
        ' data-effort="' + i + '">' +
        '<span class="pick-label">' + esc(e.label) + '</span>' +
        '<span class="pick-desc">' + esc(e.hint || '') + '</span></li>';
    }).join('');

    var unchanged = !setHTML($('#pickerBody'),
      '<div class="pick-col">' +
        '<div class="pick-h' + (picker.section === 0 ? ' is-active' : '') + '">PROVIDER</div>' +
        '<ul class="pick-list pick-list--scroll">' + provHTML + '</ul></div>' +
      '<div class="pick-col">' +
        '<div class="pick-h' + (picker.section === 1 ? ' is-active' : '') + '">MODEL</div>' +
        '<input class="pick-filter" placeholder="filter models…" value="' + esc(picker.filter) + '" aria-label="Filter models">' +
        '<ul class="pick-list pick-list--scroll">' + modelHTML + '</ul></div>' +
      '<div class="pick-col">' +
        '<div class="pick-h' + (picker.section === 2 ? ' is-active' : '') + '">EFFORT</div>' +
        '<ul class="pick-list">' + effortHTML + '</ul>' +
        (usable ? '' : '<div class="pick-keyrow"><button type="button" class="btn" data-act="setkey">Set API key</button></div>') +
        '<p class="pick-id">' + esc(prov.id) + ' / ' + esc(modelId) + '</p></div>');

    $('#pickerFoot').textContent = usable
      ? prov.label + ' · ' + modelId + ' · ' + effortLabel((S.efforts || [])[picker.e] ? S.efforts[picker.e].id : S.effort)
      : prov.label + ' has no key — set one to use it';
    /* The poll re-renders from the snapshot, but a row under the pointer must
       keep its node: replacing it makes the click land on a detached element. */
    if (unchanged) return;
    $$('#pickerBody [data-p]').forEach(function (b) {
      b.addEventListener('click', function () {
        var idx = Number(b.dataset.p);
        var p = (S.providers || [])[idx];
        if (!p) return;
        picker.p = idx;
        picker.filter = '';
        picker.section = 1;
        act('provider', p.id);
      });
    });
    $$('#pickerBody [data-m]').forEach(function (b) {
      b.addEventListener('click', function () {
        var name = b.dataset.model || b.dataset.m;
        picker.section = 2;
        act('model', name);
      });
    });
    $$('#pickerBody [data-fav]').forEach(function (b) {
      b.addEventListener('click', function (ev) {
        ev.preventDefault();
        ev.stopPropagation();
        toggleFavModel(prov.id, b.dataset.fav);
        renderPicker();
      });
    });
    $$('#pickerBody [data-e]').forEach(function (b) {
      b.addEventListener('click', function () {
        picker.e = Number(b.dataset.e);
        act('picker-effort', '', picker.e);
      });
    });
    var setKey = $('#pickerBody [data-act="setkey"]');
    if (setKey) setKey.addEventListener('click', function () { openKey(prov.id, 'picker'); });
    var filter = $('#pickerBody .pick-filter');
    if (filter) {
      filter.addEventListener('input', function () {
        var v = filter.value;
        picker.filter = v;
        renderPicker();
        var f = $('#pickerBody .pick-filter');
        if (f) { f.focus(); f.setSelectionRange(v.length, v.length); }
      });
    }
  }

  /* ── the session switcher ──────────────────────────────────────────── */

  function loadSaved() {
    savedLoading = true;
    api.saved().then(function (list) {
      savedLoading = false;
      savedList = Array.isArray(list) ? list : [];
      sessionsSig = '';
      if (overlay === 'sessions') renderSessions();
    }).catch(function () {
      savedLoading = false;
      sessionsSig = '';
      if (overlay === 'sessions') renderSessions();
    });
  }

  function shortWhen(iso) {
    var d = iso ? new Date(iso) : null;
    if (!d || isNaN(d.getTime())) return 'saved';
    var now = new Date();
    if (d.toDateString() === now.toDateString()) {
      return 'today ' + pad2(d.getHours()) + ':' + pad2(d.getMinutes());
    }
    return (d.getMonth() + 1) + '/' + d.getDate() + ' ' + pad2(d.getHours()) + ':' + pad2(d.getMinutes());
  }

  function sessionRows() {
    var q = sessionsQ.toLowerCase();
    var rows = [];
    var open = {};
    (S && S.sessions ? S.sessions : []).forEach(function (s) {
      open[s.id] = true;
      if (q && String(s.title || '').toLowerCase().indexOf(q) < 0) return;
      rows.push({
        kind: 'open',
        id: s.id,
        title: s.title || 'Untitled',
        sub: statusOf(s.status).label + (s.mode ? ' · ' + modeLabel(s.mode) : '') +
          (s.id === S.active ? ' · active' : ''),
        preview: s.goal || ''
      });
    });
    savedList.forEach(function (sv, i) {
      // A tab that is already open is the same conversation, not a second
      // saved row. Auto-reopen makes this common.
      if (open[sv.id]) return;
      if (q && String(sv.title || '').toLowerCase().indexOf(q) < 0 &&
          String(sv.preview || '').toLowerCase().indexOf(q) < 0) return;
      var bits = [shortWhen(sv.updated), (sv.count || 0) + ' messages'];
      if (sv.draft) bits.push('draft kept');
      rows.push({
        kind: 'saved', id: sv.id, index: i + 1, title: sv.title || 'Untitled',
        sub: bits.join(' · '), preview: sv.preview || ''
      });
    });
    return rows;
  }

  function renderSessions() {
    var body = $('#sessionsList');
    if (!body) return;
    var rows = sessionRows();
    sessionsIdx = clamp(sessionsIdx, 0, Math.max(0, rows.length - 1));
    var sig = sessionsQ + '|' + sessionsIdx + '|' + savedLoading + '|' +
      rows.map(function (r) { return r.kind + r.id + r.title + r.sub + (r.preview || ''); }).join('|');
    if (sig === sessionsSig) return;
    sessionsSig = sig;
    if (!rows.length) {
      body.innerHTML = '<p class="panel__note">' +
        (savedLoading ? 'Loading saved conversations…' : 'No session matches.') + '</p>';
      return;
    }
    body.innerHTML = '<ul class="cmdlist">' + rows.map(function (r, i) {
      return '<li class="' + (i === sessionsIdx ? 'is-sel' : '') + '" data-session-row="' + i + '">' +
        '<span class="cmd">' + esc(r.title) + '</span>' +
        '<span class="desc-col">' +
          '<span class="desc">' + esc(r.sub) + '</span>' +
          (r.preview ? '<span class="session-preview">' + esc(r.preview) + '</span>' : '') +
        '</span>' +
        (r.kind === 'saved'
          ? '<button type="button" class="saved-del" data-del-saved="' + esc(r.id) + '"' +
            ' title="Delete this saved conversation">Delete</button>'
          : '') +
        '</li>';
    }).join('') + '</ul>';
  }

  function openSessionRow(row) {
    if (!row) return;
    closeOverlay();
    if (row.kind === 'open') { switchTo(row.id); return; }
    act('resume-saved', row.id || '', row.index);
  }

  /* ── slash autocomplete ──────────────────────────────────────────────
     Typing / in the composer filters an inline listbox anchored to the
     composer — the Minecraft-chat pattern every other harness uses. The
     composer keeps focus; Tab completes, ↑/↓ choose, Enter completes a
     partial command or runs a complete one, Esc dismisses. After the
     command name, fixed-vocabulary arguments complete the same way. */

  var SLASH_TAKES_ARGS = {
    connect: 1, keys: 1, model: 1, effort: 1, mode: 1, goal: 1, style: 1,
    workspace: 1, theme: 1, layout: 1, font: 1, budget: 1, autonomy: 1,
    profile: 1, templates: 1, notes: 1, compare: 1, pin: 1, resume: 1,
    rename: 1, export: 1
  };

  function slashProviderOptions() {
    return (S && S.providers || []).map(function (p) {
      return { value: p.id, hint: p.label + (p.hasKey ? ' · key saved' : ' · no key yet') };
    });
  }
  function slashModelOptions(provider) {
    /* Every fetched catalog rides along (rev-gated snapshot field), so
       /model <any connected provider> <Tab> completes real models, not
       just the current provider's. */
    var list = (modelsByProvider && modelsByProvider[provider]) || [];
    if (!list.length && S && provider === S.provider) list = S.models || [];
    if (!list.length && S && provider === S.pickerProvider) list = S.pickerModels || [];
    return list.map(function (m) { return { value: m, hint: 'model' }; });
  }
  function slashArgOptions(name, argIdx, done) {
    switch (name) {
      case 'mode':
        return ['plan', 'build', 'review', 'research'].map(function (v) { return { value: v, hint: 'mode' }; });
      case 'effort':
        return ['low', 'med', 'high', 'xhigh', 'max'].map(function (v) { return { value: v, hint: 'effort level' }; });
      case 'autonomy':
        return ['low', 'med', 'high'].map(function (v) { return { value: v, hint: 'autonomy level' }; });
      case 'theme':
        return ['dark', 'light', 'system'].map(function (v) { return { value: v, hint: 'theme' }; });
      case 'layout':
        return ['wide', 'focus', 'inspector'].map(function (v) { return { value: v, hint: 'layout' }; });
      case 'export':
        return ['md', 'json', 'txt'].map(function (v) { return { value: v, hint: 'export format' }; });
      case 'profile':
        return ['coding', 'research', 'review', 'ui'].map(function (v) { return { value: v, hint: 'saved way of working' }; });
      case 'templates':
        return ['bug', 'review', 'tests', 'explain', 'ui', 'ship', 'draw'].map(function (v) { return { value: v, hint: 'prompt template' }; });
      case 'font':
        return ['10', '11', '12', '13', '14', '16', '18', '20', '24'].map(function (v) { return { value: v, hint: 'composer px' }; });
      case 'budget':
        return ['none', '10000', '25000', '50000', '100000', '200000'].map(function (v) {
          return { value: v, hint: v === 'none' ? 'no budget' : 'tokens' };
        });
      case 'style':
        return ['concise', 'terse', 'detailed', 'explanatory', 'none'].map(function (v) { return { value: v, hint: 'session style' }; });
      case 'connect':
        return slashProviderOptions();
      case 'keys':
        if (argIdx === 0) return [{ value: 'forget', hint: 'remove a saved key', pad: 1 }];
        if (argIdx === 1) return slashProviderOptions();
        return [];
      case 'model':
        if (argIdx === 0) return slashProviderOptions().map(function (o) { o.pad = 1; return o; });
        if (argIdx === 1) return slashModelOptions(done[0]);
        return [];
      default:
        return [];
    }
  }

  /* The completion for the token currently being typed, or [] when the
     composer does not hold a slash command at the caret. */
  function slashMatches() {
    var input = $('#input');
    var v = input.value || '';
    if (!S || v.charAt(0) !== '/' || input.selectionStart !== v.length) return [];
    if (slashDismissedFor === v) return [];
    var sp = v.indexOf(' ');
    if (sp < 0) {
      var partial = v.slice(1).toLowerCase();
      var cmds = S.commands || [];
      var starts = [], contains = [];
      cmds.forEach(function (c) {
        if (c.name.indexOf(partial) === 0) starts.push(c);
        else if (c.name.indexOf(partial) >= 0) contains.push(c);
      });
      return starts.concat(contains).map(function (c) {
        return {
          kind: 'name', value: c.name, label: '/' + c.name, hint: c.hint,
          exact: partial === c.name,
          text: '/' + c.name + (SLASH_TAKES_ARGS[c.name] ? ' ' : '')
        };
      });
    }
    var name = v.slice(1, sp).toLowerCase();
    var rest = v.slice(sp + 1);
    var endedSpace = v.charAt(v.length - 1) === ' ';
    var words = rest.split(/\s+/).filter(function (w) { return w !== ''; });
    var partialArg = endedSpace ? '' : (words.pop() || '');
    var options = slashArgOptions(name, words.length, words);
    var prefix = '/' + v.slice(1, sp) + ' ' + (words.length ? words.join(' ') + ' ' : '');
    var p = partialArg.toLowerCase();
    var a = [], b = [];
    options.forEach(function (o) {
      var item = {
        kind: 'arg', value: o.value, label: o.value, hint: o.hint || '',
        exact: p !== '' && p === o.value.toLowerCase(),
        text: prefix + o.value + (o.pad ? ' ' : '')
      };
      if (o.value.toLowerCase().indexOf(p) === 0) a.push(item);
      else if (o.value.toLowerCase().indexOf(p) >= 0) b.push(item);
    });
    return a.concat(b);
  }

  function slashMenuOpen() {
    var m = $('#slashMenu');
    return !!m && !m.hidden;
  }
  function closeSlashMenu() {
    var m = $('#slashMenu');
    if (m) m.hidden = true;
    slashItems = [];
    slashCycle = null;
    slashLastCompleted = null;
  }
  function renderSlashMenu() {
    var m = $('#slashMenu');
    if (!m) return;
    if (!slashItems.length) { m.hidden = true; return; }
    slashIdx = clamp(slashIdx, 0, slashItems.length - 1);
    m.innerHTML = slashItems.map(function (it, i) {
      return '<button type="button" class="slash-menu__row' + (i === slashIdx ? ' is-sel' : '') + '"' +
        ' role="option" aria-selected="' + (i === slashIdx) + '" data-slash="' + i + '">' +
        '<span class="cmd">' + esc(it.label) + '</span>' +
        '<span class="desc">' + esc(it.hint) + '</span></button>';
    }).join('') +
      '<div class="slash-menu__foot">↑↓ choose · Tab complete · Enter run · Esc dismiss</div>';
    m.hidden = false;
    var sel = m.querySelector('.is-sel');
    if (sel) sel.scrollIntoView({ block: 'nearest' });
  }
  function updateSlashMenu() {
    slashItems = slashMatches();
    slashIdx = 0;
    renderSlashMenu();
  }
  function completeSlash(item) {
    if (!item) return;
    var input = $('#input');
    input.value = item.text;
    slashLastCompleted = item.text;
    input.selectionStart = input.selectionEnd = item.text.length;
    updateComposerStats();
    historyIdx = -1;
    if (draftTimer) clearTimeout(draftTimer);
    draftTimer = setTimeout(flushDraft, 350);
    if (item.kind === 'name' && !SLASH_TAKES_ARGS[item.value]) {
      /* Stay open on the completed command: Enter runs it, Tab cycles to
         the next suggestion, Esc dismisses. The recomputed list is just
         the exact match; cycling uses the remembered original list. */
      updateSlashMenu();
      return;
    }
    updateSlashMenu();
  }
  /* Focus the composer with a fresh / so the list is one keystroke away —
     what Ctrl+L and a bare / outside the composer used to open a whole
     dialog for. */
  function openSlashAtComposer() {
    closeOverlay();
    var input = $('#input');
    input.focus();
    if (input.value === '') input.value = '/';
    input.selectionStart = input.selectionEnd = input.value.length;
    slashDismissedFor = null;
    updateSlashMenu();
  }

  function renderHelp() {
    var half = Math.ceil(HELP.length / 2);
    $('#helpBody').innerHTML = '<div class="help-grid">' + [HELP.slice(0, half), HELP.slice(half)].map(function (col) {
      return '<dl>' + col.map(function (h) {
        return '<dt><kbd>' + esc(h[0]) + '</kbd></dt><dd>' + esc(h[1]) + '</dd>';
      }).join('') + '</dl>';
    }).join('') + '</div>';
  }

  function entryText(e) {
    if (e.kind === 'tool') return (e.tool || '') + ' ' + (e.summary || '') + '\n' + (e.text || '');
    return e.text || '';
  }
  function escapeRegExp(s) {
    return String(s).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  }

  function searchMatcher(q) {
    if (!q) return null;
    if (searchRegex) {
      try { return new RegExp(q, 'gi'); } catch (e) { return null; }
    }
    var src = escapeRegExp(q);
    if (searchWord) src = '\\b' + src + '\\b';
    try { return new RegExp(src, 'gi'); } catch (e) { return null; }
  }

  function runSearch(q) {
    var s = session(), hits = [];
    if (!q || !s) return hits;
    if (searchRegex) {
      try { new RegExp(q, 'gi'); } catch (e) { return hits; }
    }
    (s.entries || []).forEach(function (e, i) {
      var text = entryText(e);
      var re = searchMatcher(q);
      if (!re) return;
      var m, count = 0;
      while ((m = re.exec(text)) !== null) {
        if (m[0] === '') { re.lastIndex++; continue; }
        var at = m.index;
        var matchText = m[0];
        hits.push({
          i: i,
          kind: e.kind,
          before: oneLine(text.slice(Math.max(0, at - 48), at)),
          match: oneLine(matchText),
          after: oneLine(text.slice(at + matchText.length, at + matchText.length + 72))
        });
        if (++count >= 50 || hits.length >= 400) break;
      }
    });
    return hits;
  }
  function renderSearch() {
    var q = searchQ;
    var invalid = false;
    if (searchRegex && q) {
      try { new RegExp(q, 'gi'); } catch (e) { invalid = true; }
    }
    var hits = invalid ? [] : runSearch(q);
    searchIdx = clamp(searchIdx, 0, Math.max(0, hits.length - 1));
    var countText = invalid ? 'invalid regex' : hits.length + (hits.length === 1 ? ' match' : ' matches');
    $('#searchCount').textContent = countText;
    $('#searchFoot').textContent = q
      ? (invalid
          ? 'That regular expression does not compile — fix it to search'
          : countText + ' in this session · Enter next · Shift+Enter previous · ↑ previous · Esc closes')
      : 'Type to search the transcript' + (searchRegex ? ' (regular expression)' : searchWord ? ' (whole word)' : '');
    setHTML($('#searchBody'), hits.length
      ? '<ul class="hitlist">' + hits.map(function (h, i) {
          return '<li class="' + (i === searchIdx ? 'is-cur' : '') + '" data-hit="' + i + '">' +
            '<span class="where">' + esc(h.kind) + '</span>' +
            esc(h.before) + '<mark>' + esc(h.match) + '</mark>' + esc(h.after) + '</li>';
        }).join('') + '</ul>'
      : '<p class="panel__note">' +
          (invalid ? 'Invalid regular expression.' : q ? 'No matches in this session.' : 'Type to search the transcript.') + '</p>');
  }
  function jumpToHit(i) {
    var hits = runSearch(searchQ);
    if (!hits[i]) return;
    searchIdx = i;
    renderSearch();
    var s = session();
    if (s) {
      var idx = hits[i].i;
      var start = (s.entries || []).length > TRANSCRIPT_WINDOW && !showOldEntries[s.id]
        ? s.entries.length - TRANSCRIPT_WINDOW : 0;
      if (idx < start) {
        showOldEntries[s.id] = true;
        transcriptSig = null;
        renderTranscript();
      }
    }
    var node = $('#transcript [data-i="' + hits[i].i + '"]');
    if (node) {
      node.scrollIntoView({ block: 'center', behavior: 'smooth' });
      node.classList.add('flash');
      setTimeout(function () { node.classList.remove('flash'); }, 1400);
    }
  }

  function renderPolicy() {
    setHTML($('#policyModes'), POLICY_MODES.map(function (m) {
      var on = (S.approvalMode || 'Zero').toLowerCase() === m.id;
      return '<button type="button" class="policy-mode' + (on ? ' sel' : '') + '" data-mode="' + m.id + '">' +
        '<span class="name">' + m.label + '</span>' +
        '<span class="mono-dim">' + m.hint + '</span></button>';
    }).join(''));
    $$('#policyModes [data-mode]').forEach(function (b) {
      b.addEventListener('click', function () {
        act('approval-mode', b.dataset.mode);
        closeOverlay();
      });
    });
    setHTML($('#policyList'), (S.approvalTools || []).map(function (t) {
      return '<label class="policy-row">' +
        '<input type="checkbox" data-tool="' + esc(t.tool) + '"' + (t.allowed ? ' checked' : '') + '>' +
        '<span class="name">' + esc(t.tool) + '</span>' +
        '<span class="mono-dim">' + (t.risky ? 'changes things' : 'only reads') + '</span></label>';
    }).join(''));
    $$('#policyList [data-tool]').forEach(function (c) {
      c.addEventListener('change', function () { act('approval-tool', c.dataset.tool, c.checked ? 1 : 0); });
    });
    var mode = (S.approvalMode || 'Zero').toLowerCase();
    var m = POLICY_MODES.filter(function (x) { return x.id === mode; })[0];
    $('#policyNote').textContent = m ? m.hint : '';
  }

  function pickerKey(e) {
    var provs = S.providers || [];
    if (!provs.length) return false;
    var k = e.key;
    if (k === 'ArrowLeft' || k === 'ArrowRight') {
      e.preventDefault();
      picker.section = (picker.section + (k === 'ArrowRight' ? 1 : 2)) % 3;
      renderPicker();
      return true;
    }
    if (k === 'ArrowUp' || k === 'ArrowDown') {
      var step = k === 'ArrowDown' ? 1 : -1;
      e.preventDefault();
      if (picker.section === 0) {
        picker.p = (picker.p + step + provs.length) % provs.length;
        picker.filter = '';
        act('provider', provs[picker.p].id);
      } else if (picker.section === 1) {
        var prov = provs[clamp(picker.p, 0, provs.length - 1)];
        var models = pickerVisibleModels(prov);
        if (models.length) {
          var mi = models.indexOf(S.pickerModel || models[0]);
          if (mi < 0) mi = 0;
          var next = models[(mi + step + models.length) % models.length];
          act('model', next);
        }
      } else {
        var efforts = S.efforts || [];
        if (efforts.length) {
          picker.e = (clamp(picker.e, 0, efforts.length - 1) + step + efforts.length) % efforts.length;
          act('picker-effort', '', picker.e);
        }
      }
      return true;
    }
    if (k === 'Enter') {
      e.preventDefault();
      rememberModelSelection();
      closeOverlay();
      act('apply');
      return true;
    }
    return false;
  }

  function openKey(providerId, back) {
    keyFor = providerId || S.provider;
    keyBack = back || null;
    openOverlay('key');
  }
  var keyFor = null;
  function renderKey() {
    var label = providerLabel(keyFor || S.needsKey);
    $('#keyTitle').textContent = 'API key · ' + label;
    $('#keyCopy').innerHTML = 'Paste a key for <strong>' + esc(label) +
      '</strong>. It is sealed with Windows DPAPI and never written into the transcript.';
    var p = null;
    for (var i = 0; i < (S.providers || []).length; i++) {
      if (S.providers[i].id === (keyFor || S.needsKey)) p = S.providers[i];
    }
    $('#keyMask').textContent = p && p.hasKey ? '••••••••••••••••••••' : 'no key set';
    /* The value in #keyInput belongs to the person typing. Polls re-render
       this panel every 250ms; clearing it here wiped pasted keys mid-entry,
       so the empty reset now happens only when the overlay opens. */
  }
  function saveKey() {
    var input = $('#keyInput');
    var v = input.value.trim();
    var provider = keyFor || (S && S.needsKey);
    if (!v || !provider) {
      if (input) input.focus();
      notify('Paste a key first');
      return;
    }
    var back = keyBack;
    keyBack = null;
    keyFor = null;
    /* Close the key dialog first; reopen the picker under it if that is
       where the save came from. The save request is awaited so the toast
       reports the outcome, not a hope. */
    closeOverlay();
    if (back === 'picker') openOverlay('picker');
    notify('Saving key for ' + providerLabel(provider) + '...');
    act('key', provider, 0, v).then(function () {
      notify('Key saved for ' + providerLabel(provider));
    });
  }

  function renderQuestion() {
    var q = S.question;
    var band = $('#questionBand');
    if (!q) {
      if (band) band.hidden = true;
      if (lastQuestion) {
        lastQuestion = null;
        if (overlay === 'question') closeOverlay();
      }
      return;
    }
    if (band) {
      band.hidden = false;
      $('#questionBanner').textContent = 'The agent is asking you something';
      $('#questionBody').textContent = (q.header ? q.header + ': ' : '') + (q.questions || '');
    }
    if (q.callID !== lastQuestion) {
      lastQuestion = q.callID;
      notify('The agent is asking a question');
      $('#questionInput').value = '';
      openOverlay('question');
    }
  }
  var questionSelected = [];
  var questionSelectedFor = null;
  function renderQuestionOverlay() {
    var q = S.question;
    $('#questionText').textContent = q ? ((q.header ? q.header + '\n' : '') + (q.questions || '')) : '';
    if (q && q.callID !== questionSelectedFor) {
      questionSelectedFor = q.callID;
      questionSelected = [];
    }
    var box = $('#questionOptions');
    if (!box) return;
    var opts = (q && q.options) || [];
    box.innerHTML = opts.map(function (o) {
      var sel = questionSelected.indexOf(o.label) >= 0;
      return '<button type="button" class="question-opt' + (sel ? ' is-sel' : '') + '" data-question-option="' + esc(o.label) + '">' +
        '<span class="question-opt__label">' + esc(o.label) + '</span>' +
        (o.description ? '<span class="question-opt__desc">' + esc(o.description) + '</span>' : '') +
        '</button>';
    }).join('');
  }
  function sendAnswer() {
    if (!S || !S.question) { closeOverlay(); return; }
    var custom = ($('#questionInput').value || '').trim();
    var parts = questionSelected.slice();
    if (custom) parts.push(custom);
    if (!parts.length) { $('#questionInput').focus(); return; }
    act('answer', S.question.callID, 0, parts.join(', '));
    closeOverlay();
  }

  function notify(text) {
    var toast = $('#toast');
    if (!toast) return;
    toast.textContent = text;
    toast.classList.add('on');
    clearTimeout(notifyTimer);
    notifyTimer = setTimeout(function () { toast.classList.remove('on'); }, 6000);
  }

  /* ── the tab menu ──────────────────────────────────────────────────── */

  function sessionById(id) {
    var list = S && S.sessions ? S.sessions : [];
    for (var i = 0; i < list.length; i++) if (list[i].id === id) return list[i];
    return null;
  }

  function transcriptTextOf(s) {
    if (!s) return '';
    var lines = [];
    lines.push('# ' + (s.title || 'Untitled'));
    if (s.goal) lines.push('Goal: ' + s.goal);
    lines.push('');
    (s.entries || []).forEach(function (e) {
      if (e.kind === 'tool') {
        lines.push('[' + (e.tool || 'tool') + '] ' + (e.summary || '') + (e.success ? '' : ' (failed)'));
        if (e.text) lines.push(e.text);
      } else if (e.kind === 'user') {
        lines.push('You: ' + (e.text || ''));
      } else if (e.kind === 'assistant') {
        lines.push('Mech: ' + (e.text || ''));
      } else if (e.kind === 'reasoning') {
        lines.push('Reasoning: ' + (e.text || ''));
      } else if (e.kind === 'goal') {
        lines.push('Goal: ' + (e.text || ''));
      } else {
        lines.push('System: ' + (e.text || ''));
      }
      lines.push('');
    });
    return lines.join('\n').trim() + '\n';
  }

  function openTabMenu(id, x, y) {
    var s = sessionById(id);
    if (!s) return;
    tabMenu = id;
    var menu = $('#tabMenu');
    menu.innerHTML =
      '<button type="button" class="menu-row" data-act="rename">Rename…</button>' +
      '<button type="button" class="menu-row" data-act="fork">Fork into new tab</button>' +
      '<button type="button" class="menu-row" data-act="duplicate">Duplicate tab (keep draft)</button>' +
      '<button type="button" class="menu-row" data-act="export-md">Export Markdown</button>' +
      '<button type="button" class="menu-row" data-act="export-json">Export JSON</button>' +
      '<button type="button" class="menu-row" data-act="copy">Copy transcript</button>' +
      ((S.sessions || []).length > 1
        ? '<button type="button" class="menu-row" data-act="close-others">Close other tabs</button>' : '') +
      '<button type="button" class="menu-row danger" data-act="delete">Delete</button>' +
      '<div class="menu-note">' + esc(s.title) + '</div>';
    menu.hidden = false;
    menu.style.left = Math.max(8, Math.min(x, window.innerWidth - (menu.offsetWidth || 170) - 8)) + 'px';
    menu.style.top = Math.max(8, Math.min(y, window.innerHeight - (menu.offsetHeight || 80) - 8)) + 'px';
    $$('#tabMenu [data-act]').forEach(function (b) {
      b.addEventListener('click', function (ev) {
        ev.stopPropagation();
        var what = b.dataset.act;
        closeTabMenu();
        if (what === 'rename') openRename(id);
        else if (what === 'fork') act('fork', id);
        else if (what === 'duplicate') act('duplicate', id);
        else if (what === 'export-md') act('export', id, 0, 'md');
        else if (what === 'export-json') act('export', id, 0, 'json');
        else if (what === 'copy') copyText(transcriptTextOf(sessionById(id)));
        else if (what === 'close-others') { confirm = { type: 'close-others', id: id }; openOverlay('confirm'); }
        else act('delete', id);
      });
    });
  }
  function closeTabMenu() {
    tabMenu = null;
    var menu = $('#tabMenu');
    if (menu) { menu.hidden = true; menu.innerHTML = ''; }
  }
  function openRename(id) {
    renameTarget = id;
    var title = '';
    for (var i = 0; i < (S.sessions || []).length; i++) {
      if (S.sessions[i].id === id) { title = S.sessions[i].title || ''; break; }
    }
    $('#renameInput').value = title;
    openOverlay('rename');
    $('#renameInput').focus();
    $('#renameInput').select();
  }
  function saveRename() {
    if (!renameTarget) { closeOverlay(); return; }
    act('rename', renameTarget, 0, $('#renameInput').value);
    closeOverlay();
  }
  function switchTo(id) {
    flushDraft();
    historyIdx = -1;
    historyDraft = '';
    act('session', id);
  }
  function cycleTab(step) {
    if (!S || !S.sessions.length) return;
    var next = (sessionIndex() + step + S.sessions.length) % S.sessions.length;
    switchTo(S.sessions[next].id);
  }

  /* ── composer and commands ─────────────────────────────────────────── */

  /* Ctrl+J inserts a newline at the cursor (the terminal habit the help
     text always promised). Some engines report it as key '\n' instead of
     'j'; both shapes are handled in onKey. */
  function insertNewlineAtCursor(ta) {
    ta.focus();
    if (typeof ta.setRangeText === 'function' && typeof ta.selectionStart === 'number') {
      ta.setRangeText('\n', ta.selectionStart, ta.selectionEnd, 'end');
    } else {
      var s = ta.selectionStart || ta.value.length;
      ta.value = ta.value.slice(0, s) + '\n' + ta.value.slice(ta.selectionEnd || s);
      ta.selectionStart = ta.selectionEnd = s + 1;
    }
    ta.dispatchEvent(new Event('input', { bubbles: true }));
  }

  function flushDraft() {
    if (draftTimer) { clearTimeout(draftTimer); draftTimer = null; }
    var v = $('#input').value;
    if (S && session() && session().draft !== v) act('draft', v);
  }
  function rememberPrompt(text) {
    var t = String(text || '').trim();
    if (!t) return;
    if (promptHistory[promptHistory.length - 1] !== t) promptHistory.push(t);
    if (promptHistory.length > 300) promptHistory = promptHistory.slice(-300);
    historyIdx = -1;
    historyDraft = '';
    writeStore('mech.history', promptHistory);
  }

  function recallHistory(input, index) {
    if (index < 0 || index >= promptHistory.length) {
      input.value = historyDraft;
      historyIdx = -1;
    } else {
      input.value = promptHistory[index];
      historyIdx = index;
    }
    updateComposerStats();
    input.setSelectionRange(input.value.length, input.value.length);
    closeSlashMenu();
    flushDraft();
  }

  function copyLastAnswer() {
    var s = session();
    var entries = (s && s.entries) ? s.entries : [];
    for (var i = entries.length - 1; i >= 0; i--) {
      if (entries[i].kind === 'assistant' && entries[i].text) {
        copyText(entries[i].text);
        return;
      }
    }
    notify('No answer to copy yet');
  }

  function queueSend(id, text) {
    if (!id || !text) return;
    queuedSends[id] = text;
    notify('Queued — it will send when the current run finishes');
  }

  function flushQueuedSend() {
    queuedFlushTimer = null;
    if (!S || pending > 0) return;
    var s = session();
    if (!s || !queuedSends[s.id]) return;
    if (s.status === 'Running' || s.status === 'Needs input') return;
    var text = queuedSends[s.id];
    delete queuedSends[s.id];
    var inp = $('#input');
    if (document.activeElement !== inp && inp.value.trim()) {
      /* The operator started typing something else; keep the queue waiting
         rather than clobbering their new draft. */
      queuedSends[s.id] = text;
      renderQueuedChip(s);
      return;
    }
    inp.value = text;
    updateComposerStats();
    send();
  }

  function scheduleQueuedFlush() {
    if (queuedFlushTimer) return;
    var s = session();
    if (!s || !queuedSends[s.id]) return;
    if (s.status === 'Running' || s.status === 'Needs input') return;
    queuedFlushTimer = setTimeout(flushQueuedSend, 350);
  }

  function send() {
    var inp = $('#input');
    var text = inp.value.trim();
    var s = session();
    var hasAtt = !!(s && s.attachments && s.attachments.length);
    if (uploadPending) {
      // The chip is not in the snapshot yet, but the bytes are on their way.
      // Send once they land, with the text still in the box.
      if (!sendQueued) {
        sendQueued = true;
        uploadWaiters.push(function () {
          sendQueued = false;
          send();
        });
      }
      return;
    }
    if (!text && !hasAtt) return;
    if (s && (s.status === 'Running' || s.status === 'Needs input')) {
      /* Enter while a run is streaming queues the next prompt instead of
         killing the run. Stop stays on Esc, Ctrl+C and the Send/Stop button. */
      if (text) {
        queueSend(s.id, text);
        inp.value = '';
        updateComposerStats();
        flushDraft();
      } else {
        act('stop');
      }
      return;
    }
    rememberPrompt(text);
    clearRunNudge();
    closeSlashMenu();
    inp.value = '';
    updateComposerStats();
    if (text.charAt(0) === '/') {
      var parts = text.slice(1).split(/\s+/);
      var name = (parts[0] || '').toLowerCase();
      if (parts.length === 1 && LOCAL_COMMANDS[name]) {
        flushDraft();
        runCommand(name);
        return;
      }
    }
    flushDraft();
    act('send', text).then(function () {
      var x = session();
      var box = $('#input');
      if (!x || !box) return;
      if (x.draft === text && !box.value) {
        box.value = text;
        updateComposerStats();
      } else if (!box.value && x.draft && x.draft !== text) {
        /* Commands like /templates fill the draft on the Go side; put it in
           the composer so the operator can edit or send it. */
        box.value = x.draft;
        updateComposerStats();
      }
    });
  }
  function runCommand(name) {
    closeOverlay();
    if (LOCAL_COMMANDS[name]) { LOCAL_COMMANDS[name](); return; }
    act('slash', '/' + name);
  }

  /* ── background music ──────────────────────────────────────────────── */

  var music = { node: null, want: true, volume: 0.25, muffle: true, ducked: false,
    ctx: null, fA: null, fB: null, gain: null, graphTried: false,
    pendingVolume: null, pendingAt: 0,
    /* The library: the built-in track always exists, the rest come from
       /api/music. current is the track in the element; bad remembers tracks
       that failed so "next" cannot loop on them. */
    tracks: [], current: '', builtin: 'ZOOMIN_AT_MACH_5.mp3', bad: {} };
  function musicLoad() {
    music.node = $('#bgm');
    music.current = music.builtin;
    var st = settingsOf();
    if (st && typeof st.musicEnabled === 'boolean') music.want = st.musicEnabled;
    else { try { music.want = localStorage.getItem('mech.music') !== 'off'; } catch (e) {} }
    if (st && typeof st.musicVolume === 'number') music.volume = clamp(st.musicVolume, 0, 100) / 100;
    music.muffle = !st || st.muffle !== false;
    musicPaint();
    musicListTracks();
    if (!music.node) return;
    musicApplyVolume();
    music.node.addEventListener('error', function () {
      /* One unplayable library track must not kill the music button: mark it
         bad, say so, and move on. The built-in failing is still fatal. */
      if (music.current && music.current !== music.builtin) {
        music.bad[music.current] = true;
        musicNote('Cannot play ' + music.current + ' - skipping it.', true);
        musicNext();
        return;
      }
      var b = $('#btnMusic');
      if (b) b.style.display = 'none';
    });
    /* The playlist replaces the old single-track loop attribute. */
    music.node.addEventListener('ended', function () { musicNext(); });
    if (music.node.error) {
      var b0 = $('#btnMusic');
      if (b0) b0.style.display = 'none';
    }
    document.addEventListener('pointerdown', musicPlay);
    document.addEventListener('keydown', musicPlay);
    window.addEventListener('blur', musicDuck);
    window.addEventListener('focus', musicDuck);
    if (window.matchMedia) {
      var mq = window.matchMedia('(prefers-color-scheme: light)');
      if (mq.addEventListener) mq.addEventListener('change', renderTheme);
    }
    musicPlay();
  }
  function musicPlay() {
    var a = music.node;
    if (!a || !music.want) return;
    var u = navigator.userActivation;
    if (u && !u.hasBeenActive && !u.isActive) return;
    if (!music.current) musicSetTrack(music.builtin, false);
    musicGraph();
    if (music.ctx) music.ctx.resume();
    var p = a.play();
    if (p && p.catch) p.catch(function () {});
    musicApplyVolume();
  }
  /* Route the <audio> element through WebAudio once, so "muffle" can be a
     real underwater low-pass instead of just quieter. Two biquads in series
     (24dB/oct) at ~380Hz is the classic underwater sound. Built lazily on
     the first user gesture (autoplay rules) and never retried on failure:
     if the graph cannot be built, musicApplyVolume falls back to element
     volume only. Same-origin asset, so no CORS silence. */
  function musicGraph() {
    if (music.ctx || music.graphTried || !music.node) return;
    music.graphTried = true;
    try {
      var AC = window.AudioContext || window.webkitAudioContext;
      if (!AC) return;
      var ctx = new AC();
      var src = ctx.createMediaElementSource(music.node);
      var fa = ctx.createBiquadFilter(), fb = ctx.createBiquadFilter(), g = ctx.createGain();
      fa.type = 'lowpass'; fb.type = 'lowpass';
      fa.frequency.value = 18000; fb.frequency.value = 18000;
      src.connect(fa); fa.connect(fb); fb.connect(g); g.connect(ctx.destination);
      music.ctx = ctx; music.fA = fa; music.fB = fb; music.gain = g;
      music.node.volume = 1; /* the gain node owns loudness from here on */
    } catch (e) { /* volume-only fallback */ }
  }
  function musicApplyVolume() {
    if (!music.node) return;
    var v = music.want ? music.volume : 0;
    var under = music.ducked && music.muffle;
    if (under) v *= 0.55;
    if (music.ctx && music.gain) {
      var t = music.ctx.currentTime;
      var f = under ? 380 : 18000;
      music.gain.gain.setTargetAtTime(clamp(v, 0, 1), t, 0.12);
      music.fA.frequency.setTargetAtTime(f, t, 0.12);
      music.fB.frequency.setTargetAtTime(f, t, 0.12);
      return;
    }
    music.node.volume = clamp(v, 0, 1);
  }
  /* Underwater under an overlay and while the window is not focused, when
     the operator has left muffle on. The music surfaces the moment the
     window does. */
  function musicDuck() {
    var away = document.hidden || (document.hasFocus && !document.hasFocus());
    music.ducked = !!overlay || away;
    musicApplyVolume();
  }
  function musicSync() {
    var st = settingsOf();
    if (!st) return;
    if (typeof st.musicEnabled === 'boolean') music.want = st.musicEnabled;
    if (typeof st.musicVolume === 'number') {
      /* A drag in flight: the snapshot still holds the pre-drag value, and
         adopting it here snapped the slider (and the saved value on
         release) straight back to where it started. Keep the local one
         until the saved value catches up or the drag ages out. */
      var savedVol = Math.round(clamp(st.musicVolume, 0, 100));
      if (music.pendingVolume != null && savedVol !== music.pendingVolume && Date.now() - music.pendingAt < 3000) {
        /* keep pending */
      } else {
        music.volume = savedVol / 100;
        if (savedVol === music.pendingVolume) music.pendingVolume = null;
      }
    }
    music.muffle = st.muffle !== false;
    if (music.want) musicPlay(); else if (music.node) music.node.pause();
    musicApplyVolume();
    musicPaint();
  }
  function musicToggle() {
    music.want = !music.want;
    try { localStorage.setItem('mech.music', music.want ? 'on' : 'off'); } catch (e) {}
    if (music.want) musicPlay(); else if (music.node) music.node.pause();
    saveSettings({ musicEnabled: music.want });
    musicPaint();
  }
  function musicSetVolume(pct, persist) {
    music.volume = clamp(pct, 0, 100) / 100;
    if (!persist) {
      music.pendingVolume = Math.round(clamp(pct, 0, 100));
      music.pendingAt = Date.now();
    } else {
      music.pendingVolume = null;
    }
    if (music.want) musicPlay();
    musicApplyVolume();
    musicPaint();
    if (persist) saveSettings({ musicVolume: Math.round(clamp(pct, 0, 100)) });
  }
  function musicPaint() {
    var b = $('#btnMusic');
    if (b) {
      b.setAttribute('aria-pressed', music.want ? 'true' : 'false');
      b.classList.toggle('off', !music.want);
      b.title = (music.want ? 'Mute' : 'Unmute') + ' the background music — right-click for volume (Ctrl+M)';
      b.setAttribute('aria-label', b.title);
    }
    var pct = Math.round(music.volume * 100);
    setValue('#volRange', pct);
    setText('#volValue', pct + '%');
    setValue('#setVolume', pct);
    setText('#setVolumeOut', pct + '%');
    var vm = $('#volMute');
    if (vm) vm.textContent = music.want ? 'Mute' : 'Unmute';
  }
  function openVolume(x, y) {
    var p = $('#volPop');
    if (!p) return;
    p.hidden = false;
    var w = p.offsetWidth || 220, h = p.offsetHeight || 110;
    p.style.left = Math.max(8, Math.min(x - w, window.innerWidth - w - 8)) + 'px';
    p.style.top = Math.max(8, Math.min(y, window.innerHeight - h - 8)) + 'px';
    musicPaint();
    var r = $('#volRange');
    if (r) r.focus();
  }
  function closeVolume() {
    var p = $('#volPop');
    if (p) p.hidden = true;
  }

  /* The library and the playlist. The built-in track is always row one;
     /api/music adds the operator's own files. Clicking a row plays it, the
     end of a track moves to the next, and the volume path above is shared by
     every track because it is the same audio element. */
  function musicURL(name) {
    return name === music.builtin ? music.builtin : '/api/music/play?name=' + encodeURIComponent(name);
  }
  function musicAll() {
    var all = [{ name: music.builtin, size: null, builtin: true }];
    music.tracks.forEach(function (t) {
      all.push({ name: t.name, size: t.size, builtin: false });
    });
    return all;
  }
  function musicListTracks() {
    return fetch('/api/music', { cache: 'no-store' }).then(function (r) {
      if (!r.ok) throw new Error('music list ' + r.status);
      return r.json();
    }).then(function (list) {
      music.tracks = Array.isArray(list) ? list : [];
      musicRenderLibrary();
    }).catch(function () { musicRenderLibrary(); });
  }
  function musicSize(n) {
    n = Number(n) || 0;
    if (n >= 1048576) return (n / 1048576).toFixed(1) + ' MB';
    if (n >= 1024) return Math.round(n / 1024) + ' KB';
    return n + ' B';
  }
  function musicRenderLibrary() {
    var box = $('#musicLib');
    if (!box) return;
    if (!music.current) music.current = music.builtin;
    box.innerHTML = musicAll().map(function (t) {
      return '<div class="music-row" role="listitem">' +
        '<button class="music-row__play" type="button" data-music-play="' + esc(t.name) + '" aria-pressed="false" title="Play ' + esc(t.name) + '">' +
          '<span class="music-row__name">' + esc(t.name) + '</span>' +
          '<span class="music-row__meta">' + (t.builtin ? 'built-in' : musicSize(t.size)) + '</span>' +
        '</button>' +
        (t.builtin ? '' : '<button class="music-row__del" type="button" data-music-del="' + esc(t.name) + '" aria-label="Delete ' + esc(t.name) + '" title="Delete this track">✕</button>') +
        '</div>';
    }).join('');
    musicPaintLibrary();
  }
  /* The active row is painted in place: a full re-render on every track
     change would throw away the button the keyboard operator is on. */
  function musicPaintLibrary() {
    var box = $('#musicLib');
    if (!box) return;
    $$('.music-row', box).forEach(function (row) {
      var btn = row.querySelector('[data-music-play]');
      if (!btn) return;
      var on = btn.dataset.musicPlay === music.current;
      row.classList.toggle('music-row--on', on);
      btn.setAttribute('aria-pressed', on ? 'true' : 'false');
    });
  }
  function musicSetTrack(name, autoplay) {
    var a = music.node;
    if (!name) return;
    music.current = name;
    if (a) {
      var src = musicURL(name);
      if (a.getAttribute('src') !== src) {
        a.src = src;
        try { a.load(); } catch (e) {}
      } else if (a.ended) {
        try { a.currentTime = 0; } catch (e) {}
      }
    }
    musicPaintLibrary();
    if (autoplay && music.want) musicPlay();
  }
  function musicNext() {
    var names = musicAll().map(function (t) { return t.name; }).filter(function (n) { return !music.bad[n]; });
    if (!names.length) { if (music.node) music.node.pause(); return; }
    var i = names.indexOf(music.current);
    musicSetTrack(names[(i + 1 + names.length) % names.length], true);
  }
  function musicNote(text, isErr) {
    var n = $('#musicImportNote');
    if (!n) return;
    n.textContent = text || '';
    n.classList.toggle('music-note--err', !!isErr);
    n.classList.toggle('music-note--busy', !isErr && !!text);
  }
  function musicPost(path, body) {
    return fetch(path, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body || {})
    }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (d) {
        if (!r.ok) throw new Error(d.error || ('request failed (' + r.status + ')'));
        return d;
      });
    });
  }
  function musicImport() {
    var input = $('#musicImportUrl');
    var btn = $('#musicImportBtn');
    var url = input ? input.value.trim() : '';
    if (!url) { musicNote('Paste a link first.', true); if (input) input.focus(); return; }
    if (btn) { btn.disabled = true; btn.textContent = 'Importing…'; }
    musicNote('Importing ' + url + ' … this can take a minute for video links.');
    musicPost('/api/music/import', { url: url }).then(function (d) {
      if (input) input.value = '';
      musicNote('Added ' + d.name);
      return musicListTracks().then(function () { musicSetTrack(d.name, false); });
    }).catch(function (e) {
      musicNote(e.message, true);
    }).then(function () {
      if (btn) { btn.disabled = false; btn.textContent = 'Import'; }
    });
  }
  function musicDelete(name) {
    musicPost('/api/music/delete', { name: name }).then(function () {
      musicNote('Deleted ' + name);
      if (music.current === name) musicSetTrack(music.builtin, music.want);
      return musicListTracks();
    }).catch(function (e) { musicNote(e.message, true); });
  }
  function musicOpenFolder() {
    musicPost('/api/music/open-folder', {}).then(function (d) {
      musicNote(d.opened ? 'Opened ' + d.path : 'The folder is ' + d.path);
    }).catch(function (e) { musicNote(e.message, true); });
  }

  /* ── the narrow-screen inspector ───────────────────────────────────── */

  function openDrawer() {
    renderDrawer();
    var r = $('#shell').getBoundingClientRect();
    var bar = $('.titlebar').getBoundingClientRect();
    var foot = $('.statusbar').getBoundingClientRect();
    var d = $('#drawer');
    d.style.top = (bar.bottom + 8) + 'px';
    d.style.right = (window.innerWidth - r.right + 8) + 'px';
    d.style.bottom = (window.innerHeight - foot.top + 8) + 'px';
    d.style.width = Math.min(320, Math.round(r.width * 0.86)) + 'px';
    d.setAttribute('aria-hidden', 'false');
    document.body.classList.add('drawer-open');
    sky.freeze(true);
    $('#drawerClose').focus();
  }
  function closeDrawer() {
    $('#drawer').setAttribute('aria-hidden', 'true');
    document.body.classList.remove('drawer-open');
    sky.freeze(!!overlay);
    if ($('#drawerToggle').offsetParent !== null) $('#drawerToggle').focus();
  }

  /* ── animated field inside the glass ───────────────────────────────── */
  /* A small hologram in the same language as the example: a rotating cube
     with a hex lattice on its face, over a drifting dot field and a slow
     scan. Everything is faint enough to stay behind the prose. */
  var field = (function () {
    var cv = $('#field');
    var ctx = cv && cv.getContext('2d');
    var reduce = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    var w = 0, h = 0, dpr = 1, dots = null, last = 0, t = 0;

    function dotPattern() {
      var p = document.createElement('canvas');
      p.width = p.height = 28;
      var x = p.getContext('2d');
      x.fillStyle = 'rgba(34,211,238,.20)';
      x.fillRect(0, 0, 1, 1);
      return ctx.createPattern(p, 'repeat');
    }
    function resize() {
      dpr = Math.min(2, window.devicePixelRatio || 1);
      w = cv.clientWidth || 1;
      h = cv.clientHeight || 1;
      cv.width = Math.max(1, Math.round(w * dpr));
      cv.height = Math.max(1, Math.round(h * dpr));
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      dots = dotPattern();
      draw();
    }
    function rotate(v, ax, ay) {
      var cy = Math.cos(ay), sy = Math.sin(ay);
      var x = v[0] * cy - v[2] * sy;
      var z = v[0] * sy + v[2] * cy;
      var cx = Math.cos(ax), sx = Math.sin(ax);
      return [x, v[1] * cx - z * sx, v[1] * sx + z * cx];
    }
    function project(v, cx, cy, scale) {
      var k = 3.6 / (3.6 + v[2] * 1.25);
      return [cx + v[0] * scale * k, cy + v[1] * scale * k];
    }
    function hex(x, y, r, ax, ay, cx, cy, scale) {
      ctx.beginPath();
      for (var i = 0; i < 6; i++) {
        var a = Math.PI / 3 * i;
        var p = project(rotate([x + Math.cos(a) * r, y + Math.sin(a) * r, 1], ax, ay), cx, cy, scale);
        if (i === 0) ctx.moveTo(p[0], p[1]); else ctx.lineTo(p[0], p[1]);
      }
      ctx.closePath();
      ctx.stroke();
    }
    function draw() {
      ctx.clearRect(0, 0, w, h);

      /* drifting dot field */
      ctx.save();
      ctx.globalAlpha = .55;
      ctx.translate((t * 4) % 28 - 28, (t * 2) % 28 - 28);
      ctx.fillStyle = dots;
      ctx.fillRect(0, 0, w + 56, h + 56);
      ctx.restore();

      var cx = w * 0.75, cy = h * 0.54;
      var scale = Math.min(w, h) * 0.17;
      var ax = -0.42 + Math.sin(t * 0.24) * 0.16;
      var ay = t * 0.16;

      /* hex cells on the front face of the cube */
      ctx.strokeStyle = 'rgba(34,211,238,.17)';
      ctx.lineWidth = 1;
      for (var row = -2; row <= 2; row++) {
        for (var col = -2; col <= 2; col++) {
          var off = (row % 2) * 0.16;
          hex(col * 0.30 + off, row * 0.26, 0.14, ax, ay, cx, cy, scale);
        }
      }

      /* the twelve edges, drawn twice for a soft bloom */
      var base = [];
      for (var sx = -1; sx <= 1; sx += 2)
        for (var sy = -1; sy <= 1; sy += 2)
          for (var sz = -1; sz <= 1; sz += 2)
            base.push([sx, sy, sz]);
      var verts = base.map(function (v) { return rotate(v, ax, ay); });
      function edges(width, color) {
        ctx.strokeStyle = color;
        ctx.lineWidth = width;
        ctx.beginPath();
        for (var i = 0; i < base.length; i++) {
          for (var j = i + 1; j < base.length; j++) {
            /* Adjacency is decided on the unrotated cube, not on the
               rotated points: after rotation no coordinate differs by 2. */
            var d = Math.abs(base[i][0] - base[j][0]) +
                    Math.abs(base[i][1] - base[j][1]) +
                    Math.abs(base[i][2] - base[j][2]);
            if (Math.abs(d - 2) > 1e-6) continue;
            var a = project(verts[i], cx, cy, scale);
            var b = project(verts[j], cx, cy, scale);
            ctx.moveTo(a[0], a[1]);
            ctx.lineTo(b[0], b[1]);
          }
        }
        ctx.stroke();
      }
      edges(6, 'rgba(34,211,238,.05)');
      edges(1.2, 'rgba(103,232,249,.42)');

      /* corner nodes */
      ctx.fillStyle = 'rgba(165,243,252,.85)';
      verts.forEach(function (v) {
        var p = project(v, cx, cy, scale);
        ctx.fillRect(p[0] - 1.5, p[1] - 1.5, 3, 3);
      });

      /* a slow scan travelling down the glass */
      var sy2 = (t * 42) % (h + 160) - 80;
      var g = ctx.createLinearGradient(0, sy2 - 40, 0, sy2 + 40);
      g.addColorStop(0, 'rgba(34,211,238,0)');
      g.addColorStop(.5, 'rgba(34,211,238,.045)');
      g.addColorStop(1, 'rgba(34,211,238,0)');
      ctx.fillStyle = g;
      ctx.fillRect(0, sy2 - 40, w, 80);
    }
    function frame(now) {
      requestAnimationFrame(frame);
      if (document.hidden) return;
      /* A seasonal pixel backdrop owns the glass while one is showing; the
         cube would sit on top of the sakura. Clear once and stop drawing. */
      if (document.documentElement.dataset.season) { last = now; return; }
      if (now - last < 42) return; /* ~24fps, quieter than the sky */
      var dt = Math.min(0.1, (now - last) / 1000 || 0.04);
      last = now;
      t += dt;
      draw();
    }
    return {
      clear: function () { if (ctx) ctx.clearRect(0, 0, w, h); },
      init: function () {
        if (!ctx) return;
        resize();
        var rt = 0;
        window.addEventListener('resize', function () {
          clearTimeout(rt);
          rt = setTimeout(resize, 160);
        });
        if (!reduce) requestAnimationFrame(frame);
      }
    };
  })();

  /* ── seasonal pixel backdrop ─────────────────────────────────────────
     Twenty-one 320×180 scenes drawn rectangle by rectangle and stretched
     over the glass with image-rendering:pixelated: the four seasons plus
     bespoke scenes for the holiday and observance calendar. Static scenery
     is seeded, so it never swims between frames; only weather, light and
     each scene's living details move (snow, petals, lanterns, fireworks,
     flames, mist). The frame clock steps at ~9fps on purpose: real pixel
     art moved like that. */
  var seasonBg = (function () {
    var cv = $('#seasonBg');
    var ctx = cv && cv.getContext('2d');
    var reduce = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    var PW = 320, PH = 180;
    var season = '', fx = null, t = 0, last = 0;

    function seedOf(s) {
      var h = 7;
      for (var i = 0; i < s.length; i++) h = ((h * 31) + s.charCodeAt(i)) >>> 0;
      return h || 7;
    }
    function rng(seed) {
      return function () {
        seed = (seed * 1664525 + 1013904223) >>> 0;
        return seed / 4294967296;
      };
    }
    function rgbOf(hex) {
      var n = parseInt(hex.slice(1), 16);
      return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
    }
    function mixc(a, b, t) {
      var A = rgbOf(a), B = rgbOf(b);
      return 'rgb(' + Math.round(A[0] + (B[0] - A[0]) * t) + ',' +
        Math.round(A[1] + (B[1] - A[1]) * t) + ',' +
        Math.round(A[2] + (B[2] - A[2]) * t) + ')';
    }
    function R(x, y, w, h, c) {
      ctx.fillStyle = c;
      ctx.fillRect(Math.round(x), Math.round(y), Math.max(1, Math.round(w)), Math.max(1, Math.round(h)));
    }
    function skyBand(top, mid, bot, hor) {
      /* 2px bands: 3px steps read as hard stripes across the sky. Fill the
         full pane with the horizon colour past `hor`: hills and snow banks
         are drawn over it, and their silhouettes must never leave clear
         holes onto the dark void behind the canvas. */
      for (var y = 0; y < PH; y += 2) {
        var tt = Math.min(1, y / hor);
        R(0, y, PW, 2, tt < .5 ? mixc(top, mid, tt * 2) : mixc(mid, bot, (tt - .5) * 2));
      }
    }
    function disc(cx, cy, r, c) {
      for (var dy = -r; dy <= r; dy++) {
        var w = Math.floor(Math.sqrt(r * r - dy * dy));
        R(cx - w, cy + dy, w * 2 + 1, 1, c);
      }
    }
    function oval(cx, cy, rx, ry, c) {
      for (var dy = -ry; dy <= ry; dy++) {
        var w = Math.floor(rx * Math.sqrt(Math.max(0, 1 - (dy * dy) / (ry * ry))));
        R(cx - w, cy + dy, w * 2 + 1, 1, c);
      }
    }
    function peak(cx, baseY, hw, hh, c) {
      for (var row = 0; row < hh; row++) {
        var w = Math.round(hw * (row / hh));
        R(cx - w, baseY - hh + row, w * 2 + 1, 1, c);
      }
    }
    function ridge(points, baseY, c) {
      for (var i = 0; i < points.length - 1; i++) {
        var a = points[i], b = points[i + 1];
        for (var x = a[0]; x <= b[0]; x++) {
          var k = (x - a[0]) / Math.max(1, b[0] - a[0]);
          var h = a[1] + (b[1] - a[1]) * k;
          R(x, baseY - h, 1, h + 4, c);
        }
      }
    }
    function pine(x, groundY, h, dark, band, trunk) {
      R(x - 2, groundY - 7, 4, 7, trunk || '#4a3226');
      var tiers = 4;
      for (var i = 0; i < tiers; i++) {
        var tierTop = groundY - 7 - Math.round(h * (tiers - i) / tiers);
        var tierBot = groundY - 7 - Math.round(h * (tiers - i - 1) / tiers);
        var half = Math.round(6 + i * 5 + h * 0.10);
        for (var y = tierTop; y < tierBot; y++) {
          var tt = (y - tierTop) / Math.max(1, tierBot - tierTop);
          var w = Math.round(half * (0.35 + 0.65 * tt));
          R(x - w, y, w * 2 + 1, 1, ((y - tierTop) % 9 === 0) ? band : dark);
        }
      }
    }
    function pineWidth(y, groundY, h) {
      /* half-width of the pine silhouette at row y, so ornaments and fairy
         lights can be clamped onto the tree instead of floating beside it */
      var tiers = 4;
      for (var i = 0; i < tiers; i++) {
        var top = groundY - 7 - Math.round(h * (tiers - i) / tiers);
        var bot = groundY - 7 - Math.round(h * (tiers - i - 1) / tiers);
        if (y >= top && y < bot) {
          var tt = (y - top) / Math.max(1, bot - top);
          return Math.round(Math.round(6 + i * 5 + h * 0.10) * (0.35 + 0.65 * tt));
        }
      }
      return 0;
    }
    function speckles(n, y0, y1, colors, s) {
      for (var i = 0; i < n; i++) {
        R((i * 73 + 31) % PW, y0 + ((i * 37 + 11) % Math.max(1, y1 - y0)), s || 1, s || 1, colors[i % colors.length]);
      }
    }
    function branch(x, y, dx, dy, len, c, w) {
      /* step pixel by pixel along the vector, or the branch reads as
         floating dots instead of a limb */
      for (var i = 0; i <= len * 3; i++) R(x + dx * i, y + dy * i, w || 3, w || 3, c);
    }
    function flame(cx, by, h, w, c, lean) {
      for (var r2 = 0; r2 < h; r2++) {
        var fw = Math.max(1, Math.round(w * (1 - r2 / h * 0.75)));
        R(cx - fw / 2 + Math.round(lean * r2 / h), by - r2, fw, 1, c);
      }
    }
    function glowDisc(cx, cy, r, c, a) {
      ctx.globalAlpha = a;
      disc(cx, cy, r, c);
      ctx.globalAlpha = 1;
    }
    function heart(cx, cy, s, c) {
      var rows = ['11011', '11111', '01110', '00100'];
      for (var y = 0; y < 4; y++) {
        for (var x = 0; x < 5; x++) {
          if (rows[y].charAt(x) === '1') R(cx + (x - 2) * s, cy + (y - 2) * s, s, s, c);
        }
      }
    }
    function star4(cx, cy, len, c) {
      R(cx, cy - Math.floor(len / 2), 1, len, c);
      R(cx - Math.floor(len / 2), cy, len, 1, c);
      R(cx - 1, cy - 1, 3, 3, c);
      R(cx - 2, cy - 2, 1, 1, c);
      R(cx + 2, cy - 2, 1, 1, c);
      R(cx - 2, cy + 2, 1, 1, c);
      R(cx + 2, cy + 2, 1, 1, c);
    }
    function arcBand(cx, cy, r, thick, c) {
      for (var dx = -r; dx <= r; dx++) {
        var y = cy - Math.sqrt(Math.max(0, r * r - dx * dx));
        R(cx + dx, y, 1, thick, c);
      }
    }
    function gift(x, y, w, h, c, rib) {
      R(x, y, w, h, c);
      R(x - 1, y - 2, w + 2, 3, c);
      R(x + w / 2 - 1, y - 2, 2, h + 2, rib);
      R(x + w / 2 - 3, y - 4, 3, 2, rib);
      R(x + w / 2 + 1, y - 4, 3, 2, rib);
    }
    function drawCloud(cx, cy, sc, c, shade) {
      var s = Math.max(1, Math.round(sc));
      disc(cx - 10 * s, cy + 2 * s, 7 * s, c);
      disc(cx, cy - 3 * s, 10 * s, c);
      disc(cx + 12 * s, cy + 2 * s, 8 * s, c);
      R(cx - 18 * s, cy + 5 * s, 39 * s, 5 * s, c);
      if (shade) R(cx - 15 * s, cy + 9 * s, 32 * s, 2 * s, shade);
    }
    function drawStars(tt, x0, x1, y0, y1, dim) {
      if (!fx) return;
      for (var i = 0; i < fx.stars.length; i++) {
        var st = fx.stars[i];
        if (st.x < x0 || st.x > x1 || st.y < y0 || st.y > y1) continue;
        var on = Math.sin(tt * 1.7 + st.ph) > .25;
        R(st.x, st.y, st.s, st.s, on ? '#ffffff' : (dim || '#9db8d6'));
      }
    }
    function bunting(x0, y0, x1, y1, sag, n, colors, size, tt) {
      for (var i = 0; i <= n; i++) {
        var k = i / n;
        var x = x0 + (x1 - x0) * k;
        var y = y0 + (y1 - y0) * k + Math.sin(k * Math.PI) * sag;
        R(x, y, 1, 1, '#e2e8f0');
        if (i < n && i % 1 === 0) {
          var nxt = k + .5 / n;
          var x2 = x0 + (x1 - x0) * ((i + .5) / n);
          var y2 = y0 + (y1 - y0) * ((i + .5) / n) + Math.sin((i + .5) / n * Math.PI) * sag;
          var sway = Math.round(Math.sin(tt * 2.2 + i * .7) * 1.2);
          var c = colors[i % colors.length];
          R(x2 - size / 2, y2 + 1, size, size, c);
          R(x2 - size / 2 + 1 + sway, y2 + 1 + size, Math.max(1, size - 2), Math.max(1, size - 2), c);
        }
      }
    }

    var STAR_COUNTS = {
      winter: 70, spring: 12, summer: 0, autumn: 10,
      newyear: 55, orthodoxxmas: 72, lunarnewyear: 34, valentines: 38,
      stpatrick: 22, aprilfools: 0, easter: 20, cincodemayo: 32,
      europeday: 55, childrensday: 0, july4: 50,
      obon: 50, memorial911: 22, halloween: 45, stnicholas: 60,
      christmaseve: 72, christmas: 80
    };
    var PART_CFG = {
      winter:       ['snow', 92, ['#ffffff', '#dbeafe', '#e0f2fe']],
      christmas:    ['snow', 64, ['#ffffff', '#dbeafe', '#e0f2fe']],
      christmaseve: ['snow', 96, ['#ffffff', '#e2e8f0', '#dbeafe']],
      stnicholas:   ['snow', 82, ['#ffffff', '#e0f2fe', '#dbeafe']],
      orthodoxxmas: ['snow', 86, ['#ffffff', '#dbeafe', '#fef3c7']],
      spring:       ['petal', 54, ['#ff8fb3', '#ffb3c8', '#f77ca8', '#ffd9e4', '#ff6b9d']],
      summer:       ['glint', 38, ['#ffffff', '#fde047', '#bae6fd']],
      autumn:       ['leaf', 48, ['#dc2626', '#ea580c', '#f59e0b', '#f97316', '#b91c1c']],
      newyear:      ['confetti', 64, ['#fbbf24', '#f472b6', '#22d3ee', '#a78bfa', '#f8fafc']],
      valentines:   ['heart', 44, ['#ff8fa3', '#ff4d6d', '#ffc2d1', '#fb7185']],
      lunarnewyear: ['gold', 50, ['#fde047', '#fbbf24', '#f97316', '#fecaca']],
      stpatrick:    ['firefly', 28, ['#86efac', '#fde047', '#bbf7d0']],
      aprilfools:   ['confetti', 76, ['#22d3ee', '#f472b6', '#fde047', '#a3e635', '#fb923c']],
      easter:       ['petal', 42, ['#f9a8d4', '#c4b5fd', '#fde68a', '#a7f3d0', '#ffffff']],
      cincodemayo:  ['confetti', 44, ['#22c55e', '#ffffff', '#ef4444', '#fbbf24']],
      europeday:    ['gold', 36, ['#fde047', '#fbbf24', '#fef9c3']],
      childrensday: ['confetti', 50, ['#fb7185', '#fbbf24', '#34d399', '#60a5fa', '#c084fc']],
      july4:        ['confetti', 42, ['#ef4444', '#ffffff', '#60a5fa', '#fde047']],
      obon:         ['firefly', 44, ['#fde047', '#fdba74', '#fef08a']],
      memorial911:  ['mist', 30, ['#cbd5e1', '#94a3b8', '#e2e8f0']],
      halloween:    ['ember', 26, ['#fb923c', '#f97316', '#a855f7']]
    };
    var CLOUDY = { summer: 5, childrensday: 5, stpatrick: 4, easter: 4, europeday: 3 };

    function buildFX(s) {
      var r = rng(seedOf(s) * 7919 + 13);
      fx = { stars: [], parts: [], clouds: [], ornaments: [], canopy: [], crown: [] };
      var i, c;
      var nStars = STAR_COUNTS[s] || 0;
      for (i = 0; i < nStars; i++) {
        fx.stars.push({
          x: Math.floor(r() * PW), y: Math.floor(r() * 118),
          ph: r() * 6.28, s: r() < .16 ? 2 : 1
        });
      }
      var cfg = PART_CFG[s];
      if (cfg) {
        for (i = 0; i < cfg[1]; i++) {
          var p = {
            kind: cfg[0], x: r() * PW, y: r() * PH, ph: r() * 6.28,
            c: cfg[2][Math.floor(r() * cfg[2].length)]
          };
          if (cfg[0] === 'snow') { p.v = 7 + r() * 11; p.s = r() < .28 ? 2 : 1; }
          else if (cfg[0] === 'petal') { p.v = 8 + r() * 10; p.s = r() < .42 ? 3 : 2; }
          else if (cfg[0] === 'leaf') { p.v = 9 + r() * 11; p.s = 3; }
          else if (cfg[0] === 'const') { /* unused */ }
          else if (cfg[0] === 'heart') { p.v = 7 + r() * 9; p.s = r() < .35 ? 2 : 1; }
          else if (cfg[0] === 'gold') { p.v = 8 + r() * 10; p.s = r() < .3 ? 2 : 1; }
          else if (cfg[0] === 'confetti') { p.v = 14 + r() * 18; p.s = 2; p.h = 1 + Math.floor(r() * 2); }
          else if (cfg[0] === 'glint') { p.y = 104 + r() * 32; p.s = r() < .35 ? 2 : 1; }
          else if (cfg[0] === 'firefly') { p.y = 42 + r() * 108; p.rx = 8 + r() * 12; p.ry = 4 + r() * 8; p.s = r() < .3 ? 2 : 1; }
          else if (cfg[0] === 'ember') { p.y = 60 + r() * 110; p.v = 8 + r() * 12; p.s = r() < .25 ? 2 : 1; }
          else if (cfg[0] === 'mist') { p.y = 96 + r() * 62; p.w = 24 + r() * 54; p.v = 1.4 + r() * 3.2; p.a = .04 + r() * .07; }
          fx.parts.push(p);
        }
      }
      if (CLOUDY[s]) {
        for (i = 0; i < CLOUDY[s]; i++) {
          fx.clouds.push({
            x: r() * (PW + 120), y: 20 + r() * 54, v: 2.2 + r() * 3.4,
            sc: .7 + r() * .7
          });
        }
      }
      if (s === 'christmas') {
        var pairs = [['#ff6b6b', '#7f2d2d'], ['#ffd166', '#8a6d1f'], ['#7bf1a8', '#2f6b45'], ['#8ecbff', '#2c4a6b']];
        for (i = 0; i < 38; i++) {
          var lay = i / 37, pair = pairs[Math.floor(r() * pairs.length)];
          var oy = 69 + lay * 92;
          var lim = Math.max(1, pineWidth(Math.round(oy), 171, 106) - 2);
          var ox = Math.max(-lim, Math.min(lim, (r() * 2 - 1) * (4 + lay * 23)));
          fx.ornaments.push({
            x: 242 + ox, y: oy,
            s: r() < .45 ? 2 : 3, c: pair[0], dim: pair[1], ph: r() * 6.28
          });
        }
      }
      if (s === 'spring') {
        var pinks = ['#ff8fb3', '#ffb3c8', '#f77ca8', '#ffd9e4', '#ff6b9d'];
        [[84, 60, 44, 26, 96], [206, 84, 22, 13, 34], [42, 96, 20, 12, 26]].forEach(function (cl) {
          for (var j = 0; j < cl[4]; j++) {
            var a = r() * 6.283, rad = Math.sqrt(r()) * .92;
            fx.canopy.push({
              x: cl[0] + Math.cos(a) * rad * cl[2], y: cl[1] + Math.sin(a) * rad * cl[3],
              s: 3 + Math.floor(r() * 4), c: pinks[Math.floor(r() * pinks.length)]
            });
          }
        });
      }
      if (s === 'autumn') {
        var crownCols = ['#7c2d12', '#8a3412', '#9a3412', '#7f1d1d', '#a16207'];
        var leafCols = ['#dc2626', '#ea580c', '#f59e0b', '#f97316', '#b91c1c', '#facc15'];
        var shade = { '#dc2626': '#991b1b', '#ea580c': '#9a3412', '#f59e0b': '#b45309', '#f97316': '#c2410c', '#b91c1c': '#7f1d1d', '#facc15': '#a16207' };
        [[52, 74, 28, 20], [154, 58, 38, 25], [262, 76, 30, 21]].forEach(function (cl) {
          for (var j = 0; j < 30; j++) {
            var a3 = r() * 6.283, rad3 = Math.sqrt(r());
            fx.crown.push({
              x: cl[0] + Math.cos(a3) * rad3 * cl[2] * .92,
              y: cl[1] + Math.sin(a3) * rad3 * cl[3] * .92,
              r: 5 + Math.floor(r() * 5), c: crownCols[Math.floor(r() * crownCols.length)]
            });
          }
          for (var k = 0; k < 125; k++) {
            var a2 = r() * 6.283, rad2 = Math.sqrt(r()), cc2 = leafCols[Math.floor(r() * leafCols.length)];
            fx.canopy.push({
              x: cl[0] + Math.cos(a2) * rad2 * cl[2], y: cl[1] + Math.sin(a2) * rad2 * cl[3],
              s: 3 + Math.floor(r() * 4), c: cc2, dark: shade[cc2]
            });
          }
        });
      }
      c = null;
    }

    function drawParts(tt) {
      if (!fx) return;
      for (var i = 0; i < fx.parts.length; i++) {
        var p = fx.parts[i], k = p.kind, x, y, a, sway, rot;
        if (k === 'snow') {
          y = (p.y + tt * p.v) % (PH + 4) - 2;
          x = p.x + Math.sin(tt * 1.2 + p.ph) * 2;
          if (y < 11 || y > 173) continue;
          ctx.globalAlpha = x < 62 ? .35 : 1;
          R(x, y, p.s, p.s, p.c);
          ctx.globalAlpha = 1;
        } else if (k === 'petal') {
          y = (p.y + tt * p.v) % (PH + 4) - 2;
          x = p.x + Math.sin(tt * 1.4 + p.ph) * 5;
          if (y < 11 || y > 173) continue;
          ctx.globalAlpha = x < 62 ? .35 : 1;
          R(x, y, p.s, Math.max(1, p.s - 1), p.c);
          R(x + (Math.sin(tt * 2 + p.ph) > 0 ? p.s - 1 : -1), y + 1, 1, 1, p.c);
          ctx.globalAlpha = 1;
        } else if (k === 'leaf') {
          y = (p.y + tt * p.v) % (PH + 4) - 2;
          x = p.x + Math.sin(tt * 1.3 + p.ph) * 5;
          if (y < 11 || y > 173) continue;
          ctx.globalAlpha = x < 62 ? .35 : 1;
          R(x, y, p.s, p.s, p.c);
          R(x + (Math.sin(tt * 2 + p.ph) > 0 ? p.s : -1), y + 1, 1, 1, p.c);
          R(x + 1, y - 1, 1, 1, p.c);
          ctx.globalAlpha = 1;
        } else if (k === 'heart') {
          y = (p.y + tt * p.v) % (PH + 8) - 4;
          x = p.x + Math.sin(tt * 1.2 + p.ph) * 3;
          if (y < 11 || y > 171) continue;
          ctx.globalAlpha = x < 62 ? .35 : 1;
          heart(x, y, p.s, p.c);
          ctx.globalAlpha = 1;
        } else if (k === 'gold') {
          y = (p.y + tt * p.v) % (PH + 4) - 2;
          x = p.x + Math.sin(tt * 1.1 + p.ph) * 4;
          if (y < 11 || y > 173) continue;
          if (Math.sin(tt * 3.4 + p.ph) < -.35) continue;
          ctx.globalAlpha = x < 62 ? .35 : 1;
          R(x, y, p.s, p.s, p.c);
          ctx.globalAlpha = 1;
        } else if (k === 'confetti') {
          y = (p.y + tt * p.v) % (PH + 4) - 2;
          x = p.x + Math.sin(tt * 2 + p.ph) * 6;
          if (y < 11 || y > 173) continue;
          rot = Math.sin(tt * 6 + p.ph);
          ctx.globalAlpha = x < 62 ? .35 : 1;
          R(x, y, rot > 0 ? p.s : 1, rot > 0 ? 1 : p.s, p.c);
          ctx.globalAlpha = 1;
        } else if (k === 'glint') {
          a = Math.sin(tt * 2.6 + p.ph);
          if (a < .15) continue;
          x = p.x + Math.sin(tt * .7 + p.ph) * 5;
          ctx.globalAlpha = (x < 62 ? .25 : .85) * a;
          R(x, p.y, p.s + (a > .8 ? 2 : 0), 1, p.c);
          if (a > .75) R(x + 1, p.y - 1, 1, 3, p.c);
          ctx.globalAlpha = 1;
        } else if (k === 'firefly') {
          x = p.x + Math.sin(tt * .55 + p.ph) * p.rx;
          y = p.y + Math.cos(tt * .75 + p.ph * 1.3) * p.ry;
          if (y < 12 || y > 168) continue;
          a = Math.sin(tt * 2.2 + p.ph);
          if (a < -.25) continue;
          ctx.globalAlpha = (x < 62 ? .25 : .9) * (.35 + .65 * Math.max(0, a));
          R(x, y, p.s, p.s, p.c);
          ctx.globalAlpha = 1;
        } else if (k === 'ember') {
          y = p.y - ((tt * p.v + p.ph * 11) % 86);
          x = p.x + Math.sin(tt * 1.4 + p.ph) * 7;
          if (y < 12 || y > 172) continue;
          ctx.globalAlpha = (x < 62 ? .25 : .75) * Math.max(.15, (y - 10) / 120);
          R(x, y, p.s, p.s, p.c);
          ctx.globalAlpha = 1;
        } else if (k === 'mist') {
          x = ((p.x + tt * p.v) % (PW + 90)) - 45;
          y = p.y + Math.sin(tt * .25 + p.ph) * 2;
          ctx.globalAlpha = p.a * (x < 62 ? .5 : 1);
          R(x, y, p.w, 1, p.c);
          ctx.globalAlpha = 1;
        }
      }
    }

    function drawSnowInPane(x0, y0, x1, y1, tt) {
      if (!fx) return;
      for (var i = 0; i < fx.parts.length; i++) {
        var p = fx.parts[i];
        var sy = (p.y + tt * p.v) % (PH + 4) - 2;
        var sx = p.x + Math.sin(tt * 1.2 + p.ph) * 2;
        if (sx > x0 && sx < x1 && sy > y0 && sy < y1) R(sx, sy, p.s, p.s, p.c);
      }
    }

    /* Winter: aurora over a frozen lake, snowy cabin and a snowman. The
       four seasons are the year-round fallback scenes; winter keeps the
       cold blue lamp and the quiet blue hour. */
    function winterScene(tt) {
      skyBand('#040817', '#11274b', '#5d8ab5', 98);
      /* aurora curtains drift as layered translucent ribbons */
      var ac = ['#34d399', '#22d3ee', '#a78bfa'];
      for (var ab = 0; ab < 3; ab++) {
        ctx.globalAlpha = .10 + ab * .035;
        for (var ax = 86 + ab * 22; ax < 306; ax += 4) {
          var ay = 15 + ab * 7 + Math.sin(ax * .03 + tt * .28 + ab * 1.7) * 7 +
            Math.sin(ax * .075 - tt * .19) * 3;
          R(ax, ay, 4, 9 + ab * 4, ac[ab]);
          R(ax + 2, ay + 8 + ab * 4, 2, 5, ac[ab]);
        }
      }
      ctx.globalAlpha = 1;
      drawStars(tt, 0, PW, 10, 92, '#93b4d6');
      disc(282, 31, 13, '#eef6ff');
      disc(273, 27, 11, '#1b3559');
      R(286, 24, 3, 3, '#dbeafe');
      [[24, 120, 32, 26, '#234469'], [96, 120, 38, 21, '#294d76'], [176, 120, 46, 30, '#224469'],
       [252, 120, 34, 22, '#2a5079'], [308, 120, 26, 16, '#24466c']].forEach(function (pk) {
        peak(pk[0], pk[1], pk[2], pk[3], pk[4]);
        peak(pk[0], pk[1] - pk[3] + 7, Math.max(2, Math.round(pk[2] * .26)), 7, '#e6f0fa');
      });
      /* frozen lake catching the sky and a little of the aurora */
      R(0, 120, PW, 28, '#1d4167');
      for (var lk = 0; lk < 6; lk++) {
        var ly = 123 + lk * 4;
        R(0, ly, PW, 2, lk % 2 ? '#254f79' : '#1a3a5c');
        var off = (Math.floor(tt * 2) + lk * 5) % 26;
        for (var lx = -20 + off; lx < PW; lx += 46) {
          R(lx + (lk * 7) % 13, ly, 10 + (lk * 3) % 12, 1, lk % 2 ? '#4d7ea8' : '#7dd3fc');
        }
      }
      ctx.globalAlpha = .16;
      R(96, 122, 140, 20, '#34d399');
      R(140, 126, 90, 12, '#a78bfa');
      ctx.globalAlpha = 1;
      /* foreground snow bank, wavy so it never reads as a flat white bar */
      for (var sx = 0; sx < PW; sx += 8) {
        var top = 144 + Math.round(Math.sin(sx * .045) * 3 + Math.cos(sx * .021) * 2);
        R(sx, top, 8, PH - top, '#dbeafe');
        R(sx, top, 8, 2, '#f8fbff');
      }
      ctx.globalAlpha = .55;
      for (var d = 0; d < 16; d++) R((d * 47 + 5) % PW, 152 + (d * 13) % 24, 7 + (d * 5) % 12, 2, '#a9c6e2');
      ctx.globalAlpha = 1;
      for (var sj = 0; sj < 22; sj++) {
        if (Math.sin(tt * 2 + sj * 1.7) > .45) R((sj * 61 + 9) % PW, 150 + (sj * 17) % 26, 2, 1, '#ffffff');
      }
      pine(20, 180, 64, '#0d3b33', '#e0f2fe');
      pine(304, 180, 60, '#0d3b33', '#e0f2fe');
      pine(62, 176, 30, '#0d3b33', '#e0f2fe');
      pine(288, 176, 28, '#0d3b33', '#e0f2fe');
      /* cabin */
      R(88, 149, 46, 27, '#5b3a29');
      for (var pl = 94; pl < 134; pl += 8) R(pl, 150, 1, 26, '#4a2e1f');
      peak(111, 150, 31, 13, '#33241a');
      peak(111, 141, 16, 4, '#eef6ff');
      R(80, 148, 9, 2, '#e2eefb');
      R(133, 148, 9, 2, '#e2eefb');
      R(122, 130, 6, 10, '#6b7280');
      R(121, 128, 8, 2, '#e2e8f0');
      for (var k = 0; k < 4; k++) {
        ctx.globalAlpha = .55 - k * .11;
        R(125 + Math.sin(tt + k * .8) * 2 + k * 2.2, 127 - ((tt * 5 + k * 7) % 22), 2, 2, k ? '#94a3b8' : '#cbd5e1');
      }
      ctx.globalAlpha = 1;
      R(98, 161, 8, 15, '#3a2417');
      R(104, 168, 2, 2, '#fbbf24');
      R(114, 154, 12, 9, Math.sin(tt * .8) > 0 ? '#fde68a' : '#fbbf24');
      glowDisc(120, 159, 11, '#fbbf24', .10);
      R(120, 154, 2, 9, '#3a2417');
      R(114, 158, 12, 2, '#3a2417');
      /* snowman on the right */
      R(228, 175, 31, 3, '#b6d2ea');
      disc(244, 167, 9, '#f8fbff');
      disc(244, 157, 7, '#f8fbff');
      disc(244, 148, 5, '#f8fbff');
      R(251, 162, 2, 6, '#cfe0f2');
      R(250, 152, 2, 4, '#cfe0f2');
      R(242, 147, 1, 1, '#1e293b');
      R(246, 147, 1, 1, '#1e293b');
      R(246, 149, 4, 1, '#f97316');
      R(243, 155, 1, 1, '#1e293b');
      R(243, 161, 1, 1, '#1e293b');
      R(243, 165, 1, 1, '#1e293b');
      branch(237, 158, -1, -1, 3, '#5b3a29', 1);
      branch(250, 158, 1, -1, 3, '#5b3a29', 1);
      R(238, 151, 12, 2, '#dc2626');
      R(248, 153, 3, 8, '#b91c1c');
      R(238, 140, 13, 2, '#1e293b');
      R(241, 134, 7, 6, '#1e293b');
      R(241, 134, 7, 1, '#e2e8f0');
    }

    /* Christmas: not winter with a tree — a warm cabin interior. Plank
       walls, a brick fireplace with flickering flames, stockings, garland,
       a wreath, a log basket, a sleeping cat, and the decorated tree by
       the fire. The only snow is outside the window, clipped to the pane. */
    function christmasScene(tt) {
      function swag(x1, y1, x2, y2, sag) {
        for (var i = 0; i <= 30; i++) {
          var s = i / 30;
          var gx = x1 + (x2 - x1) * s;
          var gy = y1 + (y2 - y1) * s + Math.sin(s * Math.PI) * sag;
          R(gx, gy, 2, 2, Math.sin(tt * 3 + i * 1.3) > 0 ? '#4ade80' : '#166534');
          if (i % 6 === 3) R(gx, gy + 2, 2, 2, Math.sin(tt * 4 + i) > 0 ? '#ff6b6b' : '#ffd166');
        }
      }
      /* plank walls + floor + ceiling beam */
      for (var px0 = 0; px0 < PW; px0 += 16) {
        R(px0, 0, 15, 132, ((px0 / 16) % 2 === 0) ? '#6e4525' : '#7d4f2a');
        R(px0 + 15, 0, 1, 132, '#5f3a1f');
      }
      R(0, 0, PW, 8, '#4a2e18');
      R(0, 8, PW, 2, '#3a2413');
      R(0, 120, PW, 6, '#4a2e18');
      R(0, 126, PW, 6, '#5a391f');
      R(0, 132, PW, 48, '#4a2c17');
      for (var fy = 140; fy < 180; fy += 10) R(0, fy, PW, 2, '#3a2110');
      for (var bxp = 20; bxp < PW; bxp += 42) R(bxp, 132, 1, 48, '#3a2110');

      swag(98, 28, 214, 29, 14);
      swag(214, 29, 308, 35, 10);

      /* window: night outside, snow clipped to the glass */
      R(24, 24, 78, 66, '#3a2413');
      for (var wy = 30; wy < 84; wy += 2) R(30, wy, 66, 2, mixc('#09172b', '#2b5278', (wy - 30) / 54));
      drawStars(tt, 30, 96, 30, 84, '#9db8d6');
      disc(82, 43, 7, '#eef4fb');
      disc(79, 41, 6, '#1d3a5c');
      R(30, 76, 66, 8, '#dbeafe');
      peak(46, 82, 9, 15, '#0e2922');
      peak(59, 84, 7, 11, '#12352b');
      R(30, 79, 66, 2, '#cfe0f2');
      drawSnowInPane(31, 31, 95, 84, tt);
      R(61, 30, 4, 54, '#3a2413');
      R(30, 55, 66, 3, '#3a2413');
      R(30, 30, 8, 2, '#e2edff');
      R(88, 30, 8, 2, '#e2edff');
      R(30, 82, 7, 2, '#e2edff');
      R(89, 82, 7, 2, '#e2edff');
      R(21, 24, 8, 66, '#991b1b');
      R(24, 24, 2, 66, '#7f1d1d');
      R(97, 24, 8, 66, '#991b1b');
      R(100, 24, 2, 66, '#7f1d1d');
      R(18, 89, 90, 5, '#57371d');
      R(18, 89, 90, 1, '#6e4a2e');
      /* candles + holly on the sill */
      [28, 96].forEach(function (cx) {
        R(cx - 2, 88, 5, 2, '#b45309');
        R(cx - 1, 81, 3, 7, '#fef3c7');
        R(cx, 78 + (Math.sin(tt * 11 + cx) > 0 ? 0 : 1), 1, 3, '#f59e0b');
      });
      R(50, 86, 12, 3, '#166534');
      R(53, 84, 2, 3, '#15803d');
      R(58, 85, 2, 2, '#ef4444');
      R(55, 85, 1, 1, '#ef4444');
      R(60, 84, 1, 1, '#ef4444');

      /* wreath between fireplace and tree */
      disc(194, 57, 12, '#166534');
      disc(194, 57, 7, '#754a28');
      [[0, -12], [9, -9], [12, 0], [9, 9], [0, 12], [-9, 9], [-12, 0], [-9, -9]].forEach(function (o) {
        R(194 + o[0] - 1, 57 + o[1] - 1, 2, 2, '#ef4444');
      });
      R(194, 45, 2, 3, '#dc2626');
      R(189, 68, 9, 4, '#dc2626');
      R(191, 70, 5, 3, '#b91c1c');

      /* log basket beside the fireplace */
      R(92, 156, 22, 16, '#8a6a42');
      R(90, 152, 26, 4, '#6e5230');
      for (var lx = 96; lx < 114; lx += 6) R(lx, 156, 1, 16, '#6e5230');
      disc(99, 153, 3, '#c9a06b');
      disc(107, 151, 3, '#d6b183');
      disc(103, 155, 2, '#c9a06b');
      R(99, 153, 1, 1, '#b08954');
      R(107, 151, 1, 1, '#b08954');

      /* fireplace: brick body, mantel, glowing firebox */
      R(118, 104, 62, 64, '#8a3b2e');
      for (var brow = 0; brow < 7; brow++) {
        var byy = 112 + brow * 8;
        R(118, byy, 62, 1, '#6e2f24');
        var off = (brow % 2) ? 8 : 0;
        for (var bx = 126 + off; bx < 180; bx += 16) R(bx, byy, 1, 8, '#6e2f24');
      }
      R(110, 97, 78, 7, '#5b3a24');
      R(110, 95, 78, 2, '#7a5436');
      R(134, 126, 30, 36, '#180b06');
      glowDisc(149, 140, 28, '#f59e0b', .09);
      glowDisc(149, 144, 18, '#fbbf24', .08);
      R(138, 157, 22, 3, '#7c2d12');
      R(138, 151, 22, 3, '#6e4a2e');
      R(140, 155, 18, 3, '#4a2e18');
      disc(140, 152, 2, '#deb887');
      disc(158, 156, 2, '#deb887');
      var f1 = 1 + Math.sin(tt * 9) * .18 + Math.sin(tt * 23) * .1;
      var f2 = 1 + Math.sin(tt * 13 + 1) * .22;
      var f3 = 1 + Math.sin(tt * 17 + 4) * .25;
      flame(149, 159, 27 * f1, 15, '#ea580c', Math.sin(tt * 7) * 2);
      flame(147, 159, 19 * f2, 10, '#f59e0b', Math.sin(tt * 11 + 2) * 1.5);
      flame(149, 159, 11 * f3, 5, '#fef3c7', 0);
      for (var ek = 0; ek < 5; ek++) {
        var ey = 158 - ((tt * 14 + ek * 8) % 26);
        if (ey > 128) R(142 + ((ek * 7) % 16) + Math.sin(tt * 5 + ek) * 2, ey, 1, 1, '#fbbf24');
      }
      /* stockings + mantel garland + candles */
      [124, 145, 166].forEach(function (sx2, idx) {
        var col = ['#dc2626', '#16a34a', '#f59e0b'][idx];
        R(sx2, 104, 8, 3, '#f8fafc');
        R(sx2, 107, 8, 10, col);
        R(sx2 + 5, 114, 7, 3, col);
        R(sx2 + 10, 112, 2, 3, col);
      });
      for (var gx2 = 112; gx2 < 186; gx2 += 4) {
        R(gx2, 101, 2, 2, '#166534');
        if ((gx2 - 112) % 16 === 0) R(gx2, 103, 2, 2, Math.sin(tt * 3 + gx2) > 0 ? '#ef4444' : '#ffd166');
      }
      [118, 172].forEach(function (cx2) {
        R(cx2 - 1, 94, 5, 2, '#b45309');
        R(cx2, 86, 3, 8, '#fef3c7');
        R(cx2 + 1, 83 + (Math.sin(tt * 11 + cx2) > 0 ? 0 : 1), 1, 2, '#f59e0b');
      });

      /* hearth rug, sleeping cat, tree skirt, the tree itself */
      R(104, 168, 90, 4, '#7f1d1d');
      R(100, 172, 96, 4, '#991b1b');
      for (var rx = 108; rx < 188; rx += 8) R(rx, 168, 2, 1, '#f59e0b');
      for (var rx2 = 106; rx2 < 190; rx2 += 12) R(rx2, 173, 3, 1, '#fbbf24');
      /* cat curled on the rug */
      R(196, 170, 15, 5, '#f59e0b');
      R(198, 169, 11, 1, '#fbbf24');
      disc(197, 169, 3, '#f59e0b');
      R(195, 165, 2, 2, '#d97706');
      R(199, 165, 2, 2, '#d97706');
      R(196, 168, 2, 1, '#451a03');
      R(200, 171, 1, 3, '#d97706');
      R(203, 170, 1, 3, '#d97706');
      R(211, 171, 5, 2, '#d97706');
      R(214, 169, 2, 3, '#d97706');
      R(222, 162, 40, 4, '#b91c1c');
      R(218, 166, 48, 4, '#991b1b');
      pine(242, 171, 106, '#14532d', '#1a6b3c');
      /* pointed crown finishing the flat top of the pine into a real tip */
      for (var pk = 0; pk < 14; pk++) {
        var pkw = Math.round(13 * pk / 14);
        R(242 - pkw, 52 + pk, pkw * 2 + 1, 1, ((52 + pk - 52) % 9 === 0) ? '#1a6b3c' : '#14532d');
      }
      fx.ornaments.forEach(function (o) {
        R(o.x, o.y, o.s, o.s, Math.sin(tt * 3 + o.ph) > 0 ? o.c : o.dim);
      });
      /* strings of tiny fairy lights across the branches */
      for (var fl = 0; fl < 3; fl++) {
        var fy2 = 84 + fl * 22;
        for (var fxp = 0; fxp < 9; fxp++) {
          var yy = fy2 + Math.round(Math.sin(fxp * 1.1 + fl) * 2);
          var half = Math.max(2, pineWidth(yy, 171, 106) - 1);
          var xx = 242 - half + Math.round(fxp * (half * 2 / 8));
          if (Math.sin(tt * 4 + fxp * 1.7 + fl) > 0) R(xx, yy, 1, 1, fl === 1 ? '#ffd166' : '#fef3c7');
        }
      }
      var starC = Math.sin(tt * 2.4) > -.2 ? '#ffd166' : '#f59e0b';
      glowDisc(242, 46, 18, '#fde047', .12 + .03 * Math.sin(tt * 2.4));
      star4(242, 46, 13, starC);
      R(236, 42, 1, 1, starC);
      R(248, 42, 1, 1, starC);
      R(235, 46, 1, 1, starC);
      R(249, 46, 1, 1, starC);
      gift(204, 156, 12, 10, '#dc2626', '#ffd166');
      gift(226, 164, 9, 8, '#2563eb', '#fbbf24');
      gift(264, 158, 10, 8, '#16a34a', '#f8fafc');
      gift(250, 166, 8, 6, '#9333ea', '#fde047');
    }

    /* Christmas Eve: a quiet snowy village at violet twilight, the Star of
       Bethlehem overhead, a lantern-lit tree in the square and a sleigh
       crossing the sky. Deliberately different from Christmas Day's warm
       interior. */
    function christmaseveScene(tt) {
      function house(x, base, w, h, wall, roof, litCols) {
        R(x, base - h, w, h, wall);
        R(x, base - h, w, 2, mixc(wall, '#ffffff', .12));
        var hw2 = Math.ceil(w / 2) + 3;
        peak(x + w / 2, base - h, hw2, Math.min(18, Math.ceil(w * .42)), roof);
        peak(x + w / 2, base - h - Math.min(18, Math.ceil(w * .42)) + 5, Math.max(3, Math.round(hw2 * 5 / Math.min(18, Math.ceil(w * .42)))), 5, '#eef6ff');
        R(x - 2, base - h - 1, w + 4, 2, '#e6eefb');
        R(x + 4, base - h + 6, 5, 7, litCols);
        R(x + 6, base - h + 6, 1, 7, wall);
        R(x + 4, base - h + 9, 5, 1, wall);
        R(x + w - 10, base - h + 6, 5, 7, mixc(litCols, '#f59e0b', .35));
        R(x + w - 8, base - h + 6, 1, 7, wall);
        R(x + w - 10, base - h + 9, 5, 1, wall);
      }
      skyBand('#080d2a', '#25235f', '#7360a8', 114);
      drawStars(tt, 0, PW, 10, 106, '#a5b4fc');
      /* the Star of Bethlehem */
      glowDisc(176, 30, 28, '#fef3c7', .10 + (Math.sin(tt * 2) + 1) * .03);
      var sc = Math.sin(tt * 2.2) > -.2 ? '#fff7cc' : '#fde68a';
      star4(176, 30, 20, sc);
      R(164, 15, 1, 1, sc); R(188, 15, 1, 1, sc);
      R(164, 45, 1, 1, sc); R(188, 45, 1, 1, sc);
      R(176, 12, 1, 4, '#fef3c7'); R(176, 44, 1, 4, '#fef3c7');
      disc(286, 38, 10, '#f8fafc');
      disc(281, 35, 9, '#1e2058');
      peak(112, 122, 118, 20, '#2b2b68');
      peak(248, 122, 108, 17, '#302e6f');
      R(0, 122, PW, 58, '#dbe4f5');
      for (var hs = 0; hs < 14; hs++) {
        ctx.globalAlpha = .45;
        R((hs * 47 + 9) % PW, 128 + (hs * 11) % 42, 8 + (hs * 7) % 14, 2, '#b9cce8');
        ctx.globalAlpha = 1;
      }
      house(66, 140, 28, 20, '#7c3f2a', '#3b2e52', '#fde68a');
      house(100, 141, 24, 18, '#6b4a5c', '#352a4d', '#fbbf24');
      /* village church */
      R(130, 116, 44, 26, '#8c7a6b');
      R(130, 116, 44, 2, '#9c8b7c');
      peak(152, 116, 26, 14, '#3b3354');
      peak(152, 106, 9, 5, '#eef6ff');
      R(146, 78, 12, 40, '#9a8674');
      R(146, 78, 2, 40, '#84725f');
      peak(152, 78, 10, 17, '#3b3354');
      peak(152, 65, 4, 4, '#eef6ff');
      R(151, 47, 2, 15, '#fde68a');
      R(147, 51, 10, 2, '#fde68a');
      R(148, 97, 8, 12, '#fde68a');
      disc(151, 99, 4, '#fde68a');
      glowDisc(152, 102, 12, '#fbbf24', .14);
      R(152, 99, 1, 10, '#8c7a6b');
      R(148, 104, 8, 1, '#8c7a6b');
      R(149, 122, 8, 20, '#4a2e18');
      R(156, 130, 2, 2, '#fbbf24');
      house(182, 142, 30, 22, '#7a4a35', '#3a2c4d', '#fde68a');
      house(218, 141, 28, 18, '#6d4051', '#33284a', '#fbbf24');
      /* snowy foreground banks */
      for (var sx = 0; sx < PW; sx += 8) {
        var top = 144 + Math.round(Math.sin(sx * .05) * 3);
        R(sx, top, 8, PH - top, '#e4ecf9');
        R(sx, top, 8, 2, '#f8fbff');
      }
      for (var sh = 0; sh < 12; sh++) {
        ctx.globalAlpha = .5;
        R((sh * 53 + 7) % PW, 154 + (sh * 17) % 22, 8 + (sh * 5) % 12, 2, '#bdd0ea');
        ctx.globalAlpha = 1;
      }
      /* lantern posts along the square */
      [[104, 150], [232, 148]].forEach(function (lp) {
        R(lp[0], lp[1], 2, 24, '#1e293b');
        R(lp[0] - 3, lp[1] - 8, 8, 8, Math.sin(tt * 4 + lp[0]) > -.6 ? '#fde68a' : '#fbbf24');
        R(lp[0] - 4, lp[1] - 9, 10, 2, '#1e293b');
        glowDisc(lp[0] + 1, lp[1] - 4, 12, '#fbbf24', .13);
      });
      /* town Christmas tree set a little further back on the square, with
         its tiny lights and star scaled to match */
      pine(268, 150, 76, '#0f5132', '#166534');
      var lc = ['#ffd166', '#ff6b6b', '#7bf1a8', '#8ecbff', '#f8fafc'];
      for (var li = 0; li < 34; li++) {
        var ly = 72 + (li * 53) % 67;
        var half = Math.max(1, pineWidth(ly, 150, 76) - 1);
        var lx2 = 268 + ((li * 29) % (half * 2 + 1)) - half;
        if (Math.sin(tt * 4 + li * 1.9) > -.25) R(lx2, ly, 2, 2, lc[li % lc.length]);
      }
      glowDisc(268, 61, 13, '#fde047', .10 + .03 * Math.sin(tt * 2.4));
      star4(268, 61, 11, Math.sin(tt * 2.4) > -.3 ? '#fde047' : '#f59e0b');
      gift(246, 150, 10, 8, '#dc2626', '#ffd166');
      gift(278, 151, 10, 8, '#2563eb', '#fbbf24');
      gift(288, 147, 8, 8, '#16a34a', '#f8fafc');
      /* Santa's sleigh crossing the sky, tiny against the night */
      var sx2 = ((tt * 7 + 18) % (PW + 140)) - 70;
      var sy = 55 + Math.sin(tt * .6) * 3;
      var dark = '#0d1030';
      for (var tr = 0; tr < 7; tr++) {
        if (Math.sin(tt * 3 + tr * 1.4) > -.2) R(sx2 - 6 - tr * 5, sy + 3 + (tr % 3) - 1, 1, 1, '#fde68a');
      }
      R(sx2, sy + 8, 22, 1, dark);
      R(sx2 + 21, sy + 6, 2, 3, dark);
      R(sx2 + 2, sy + 2, 16, 6, dark);
      R(sx2 + 1, sy, 3, 8, dark);
      R(sx2 + 4, sy - 3, 8, 5, '#1e1b4b');
      R(sx2 + 12, sy - 2, 5, 5, dark);
      R(sx2 + 12, sy - 4, 5, 2, '#b91c1c');
      R(sx2 + 17, sy - 3, 2, 1, '#f8fafc');
      R(sx2 + 6, sy - 4, 2, 2, '#dc2626');
      [36, 58].forEach(function (ox, ri) {
        var rx = sx2 + ox, ry = sy + 1 - ri * 2;
        R(rx, ry, 12, 4, dark);
        R(rx + 10, ry - 3, 5, 4, dark);
        R(rx + 11, ry - 6, 1, 4, dark);
        R(rx + 13, ry - 7, 1, 5, dark);
        R(rx + 12, ry - 6, 2, 1, dark);
        R(rx + 2, ry + 4, 1, 4, dark);
        R(rx + 8, ry + 4, 1, 4, dark);
        R(rx - 2, ry + 1, 2, 1, dark);
        if (ri === 1) R(rx + 14, ry - 1, 1, 1, '#ff6b6b');
      });
      /* reins tying the sleigh to each reindeer */
      R(sx2 + 17, sy + 2, 19, 1, '#94a3b8');
      R(sx2 + 48, sy + 1, 10, 1, '#94a3b8');
      ctx.globalAlpha = .8;
      R(sx2 + 17, sy + 3, 1, 1, '#e2e8f0');
      R(sx2 + 24, sy + 4, 1, 1, '#e2e8f0');
      R(sx2 + 29, sy + 5, 1, 1, '#e2e8f0');
      ctx.globalAlpha = 1;
    }

    /* St. Nicholas (Dec 5–6): a snowy Dutch canal at night, gabled houses
       with candlelit windows, the bishop with mitre and crozier beside his
       white horse on the quay, and children's clogs stuffed with straw,
       carrots and candy. */
    function stnicholasScene(tt) {
      skyBand('#050d22', '#132b56', '#40628e', 112);
      drawStars(tt, 0, PW, 10, 104, '#9db8d6');
      disc(276, 30, 11, '#f8fafc');
      disc(272, 27, 10, '#1b3561');
      var canalTop = 124, quayTop = 150;
      R(0, 112, PW, 12, '#203a5a');
      /* row of canal houses: stepped and bell gables in warm brick */
      var hs = [
        [16, 34, 42, '#6b3a2a', '#2a2336'], [52, 30, 36, '#7a4b31', '#2d2538'],
        [84, 28, 46, '#5b3340', '#282138'], [114, 32, 40, '#74412c', '#2a2336'],
        [148, 26, 34, '#63392f', '#2c2438'], [176, 34, 48, '#7b4732', '#292237'],
        [212, 28, 38, '#5e3540', '#2b2337'], [242, 30, 44, '#74412c', '#282138'],
        [274, 30, 40, '#77422f', '#2b2236']
      ];
      hs.forEach(function (h, idx) {
        var x = h[0], w = h[1], hh = h[2], base = canalTop, topY = base - hh;
        R(x, topY, w, hh, h[3]);
        R(x, topY, 2, hh, mixc(h[3], '#000000', .18));
        /* gable */
        peak(x + w / 2, topY + 1, Math.ceil(w / 2) + 1, 12, h[4]);
        peak(x + w / 2, topY - 5, Math.max(2, Math.round(w * .12)), 5, '#e7effb');
        R(x - 1, topY, w + 2, 2, '#e7effb');
        if (idx % 2 === 0) R(x + w / 2 - 1, topY, 2, 5, '#e7effb');
        /* tall windows */
        for (var col = 0; col < 2; col++) {
          var wx = x + 5 + col * Math.floor((w - 14) / 1);
          if (col === 1) wx = x + w - 9;
          var wy = topY + 12;
          var lit = Math.sin(tt * 1.8 + idx * 2.1 + col) > -.85;
          R(wx - 1, wy - 1, 6, 10, '#241a1a');
          R(wx, wy, 4, 8, lit ? '#fde68a' : '#3d4f6b');
          R(wx + 2, wy, 1, 8, '#241a1a');
          R(wx, wy + 4, 4, 1, '#241a1a');
          if (lit) {
            ctx.globalAlpha = .10;
            R(wx - 5, wy - 3, 15, 14, '#fbbf24');
            ctx.globalAlpha = 1;
          }
        }
        /* front door at the foot of every house: dark frame, glowing
           fanlight above and a paneled wooden door with a brass knob */
        var dx = x + Math.round(w / 2) - 4;
        R(dx, canalTop - 13, 8, 13, '#241a1a');
        R(dx + 1, canalTop - 12, 6, 3, idx % 2 ? '#fbbf24' : '#fde68a');
        R(dx + 3, canalTop - 12, 1, 3, '#241a1a');
        R(dx + 1, canalTop - 8, 6, 8, '#4b2e1a');
        R(dx + 1, canalTop - 8, 6, 1, '#6b4423');
        R(dx + 2, canalTop - 6, 4, 4, '#5a361e');
        R(dx + 5, canalTop - 4, 1, 1, '#fde047');
        R(dx, canalTop - 1, 8, 1, '#e7effb');
        /* gable attic light */
        R(x + Math.floor(w / 2) - 1, topY + 4, 3, 4, idx % 3 ? '#fbbf24' : '#fde68a');
      });
      /* canal */
      R(0, canalTop, PW, quayTop - canalTop, '#0b223d');
      for (var cw = 0; cw < 5; cw++) R(0, canalTop + cw * 6, PW, 2, cw % 2 ? '#0e2b4a' : '#0a1f38');
      for (var hi = 0; hi < hs.length; hi++) {
        var hx = hs[hi][0] + Math.floor(hs[hi][1] / 2);
        var hh = hs[hi][2];
        var lit2 = Math.sin(tt * 1.8 + hi * 2.1) > -.85;
        if (!lit2) continue;
        ctx.globalAlpha = .35 + .18 * Math.sin(tt * 2 + hi);
        for (var rr = 0; rr < 3; rr++) {
          R(hx - 5 + ((Math.floor(tt * 2) + rr + hi) % 5), canalTop + 3 + rr * 7, 11 - rr * 2, 2, '#fbbf24');
        }
        ctx.globalAlpha = 1;
      }
      for (var mg = 0; mg < 8; mg++) {
        var moff = (Math.floor(tt * 1.5) + mg * 3) % 11;
        R(271 + (mg % 3) - moff * .5, canalTop + 4 + mg * 3, 4 + (mg % 4), 1, '#e0f2fe');
      }
      /* snow-covered quay */
      for (var qx = 0; qx < PW; qx += 8) {
        var qt = Math.min(quayTop, quayTop + Math.round(Math.sin(qx * .04 + 1) * 2));
        R(qx, qt, 8, PH - qt, '#dce7f7');
        R(qx, qt, 8, 2, '#f8fbff');
      }
      for (var cb = 0; cb < 18; cb++) {
        ctx.globalAlpha = .5;
        R((cb * 43 + 5) % PW, 160 + (cb * 13) % 16, 5 + (cb * 3) % 8, 1, '#a9c1de');
        ctx.globalAlpha = 1;
      }
      /* clogs by the door with straw, carrots and candy */
      R(78, 172, 36, 3, '#3f2a16');
      R(80, 163, 30, 9, '#a16207');
      R(76, 166, 8, 6, '#a16207');
      R(84, 160, 22, 5, '#92400e');
      R(92, 158, 14, 5, '#3f2a15');
      R(108, 163, 4, 9, '#854d0e');
      R(93, 156, 11, 4, '#fde68a');
      R(98, 150, 3, 7, '#16a34a');
      R(96, 153, 4, 6, '#f97316');
      R(97, 157, 2, 3, '#f97316');
      R(104, 153, 3, 7, '#f97316');
      R(104, 149, 3, 4, '#22c55e');
      R(112, 145, 2, 14, '#f8fafc');
      R(112, 148, 2, 2, '#dc2626'); R(112, 153, 2, 2, '#dc2626'); R(112, 157, 2, 2, '#dc2626');
      R(114, 145, 4, 2, '#f8fafc');
      R(116, 147, 2, 4, '#f8fafc');
      R(116, 149, 2, 2, '#dc2626');
      R(120, 168, 22, 6, '#8b5a2b');
      R(140, 169, 6, 5, '#8b5a2b');
      R(128, 164, 12, 5, '#3f2a15');
      R(130, 161, 8, 3, '#fde68a');
      disc(132, 159, 3, '#f97316');
      R(132, 156, 1, 2, '#22c55e');
      R(137, 156, 6, 5, '#dc2626');
      R(139, 156, 1, 5, '#fde047');
      /* lantern post on the quay */
      R(154, 152, 2, 23, '#1e293b');
      R(149, 145, 12, 10, Math.sin(tt * 5) > -.5 ? '#fde68a' : '#fbbf24');
      R(149, 145, 12, 1, '#f8fafc');
      R(148, 143, 14, 2, '#1e293b');
      glowDisc(155, 150, 16, '#fbbf24', .14);
      /* St. Nicholas: red robe, white beard, gold-trimmed mitre, crozier */
      R(244, 126, 2, 50, '#fbbf24');
      R(244, 125, 7, 2, '#fbbf24');
      R(250, 126, 2, 7, '#fbbf24');
      R(245, 132, 6, 2, '#fbbf24');
      for (var ry = 0; ry < 30; ry++) {
        var rw = 7 + Math.floor(ry / 5);
        R(224 - rw, 148 + ry, rw * 2 + 1, 1, ry % 10 < 2 ? '#b91c1c' : '#dc2626');
      }
      R(210, 175, 29, 3, '#f8fafc');
      R(210, 174, 29, 1, '#fde047');
      R(222, 150, 4, 25, '#f8fafc');
      R(222, 150, 4, 1, '#fde047');
      disc(224, 139, 6, '#f1c9a5');
      R(218, 141, 13, 8, '#f8fafc');
      peak(224, 153, 5, 5, '#f8fafc');
      R(220, 139, 1, 1, '#1e293b');
      R(227, 139, 1, 1, '#1e293b');
      R(223, 141, 2, 1, '#e0a37a');
      R(222, 145, 3, 1, '#e2e8f0');
      /* mitre */
      peak(224, 133, 8, 12, '#dc2626');
      R(216, 131, 17, 3, '#f8fafc');
      R(216, 133, 17, 2, '#fde047');
      R(223, 124, 2, 8, '#fde047');
      R(220, 126, 8, 2, '#fde047');
      /* arms: his right arm reaches out to grip the crozier, while his
         left arm is raised with two fingers extended in blessing */
      R(231, 148, 8, 6, '#dc2626');
      R(233, 150, 8, 5, '#b91c1c');
      R(238, 150, 6, 6, '#dc2626');
      R(237, 153, 6, 1, '#991b1b');
      R(240, 149, 3, 7, '#f8fafc');
      R(240, 151, 3, 1, '#fde047');
      R(243, 148, 4, 6, '#f1c9a5');
      R(244, 149, 2, 1, '#e0a37a');
      R(245, 152, 2, 1, '#e0a37a');
      R(243, 148, 4, 1, '#f8dcc0');
      R(215, 149, 7, 6, '#dc2626');
      R(212, 151, 6, 5, '#b91c1c');
      R(211, 146, 6, 6, '#dc2626');
      R(213, 148, 1, 4, '#991b1b');
      R(209, 144, 8, 3, '#f8fafc');
      R(209, 146, 8, 1, '#fde047');
      R(210, 139, 5, 5, '#f1c9a5');
      R(209, 135, 2, 5, '#f1c9a5');
      R(213, 136, 2, 4, '#f1c9a5');
      R(211, 142, 1, 2, '#e0a37a');
      R(209, 135, 1, 1, '#f8dcc0');
      R(214, 136, 1, 1, '#f8dcc0');
      /* white horse beside him */
      R(264, 170, 4, 8, '#e2e8f0'); R(272, 171, 4, 7, '#e2e8f0');
      R(286, 171, 4, 7, '#e2e8f0'); R(294, 170, 4, 8, '#e2e8f0');
      R(263, 176, 6, 2, '#334155'); R(285, 176, 6, 2, '#334155');
      oval(281, 160, 24, 11, '#eef2f7');
      oval(283, 166, 21, 4, '#dbe4ef');
      R(298, 153, 4, 15, '#e2e8f0');
      R(300, 150, 3, 8, '#cbd5e1');
      R(254, 148, 10, 18, '#eef2f7');
      R(243, 147, 16, 9, '#eef2f7');
      R(239, 152, 7, 5, '#dbe4ef');
      R(246, 143, 3, 5, '#eef2f7');
      R(249, 143, 2, 4, '#dbe4ef');
      R(246, 150, 1, 1, '#1e293b');
      R(245, 142, 3, 3, '#b91c1c');
      R(266, 149, 23, 8, '#b91c1c');
      R(266, 155, 23, 2, '#fde047');
      R(270, 157, 4, 4, '#fbbf24');
      R(241, 153, 4, 1, '#b91c1c');
      R(240, 156, 2, 1, '#fbbf24');
    }

    /* New Year's (Dec 31–Jan 1): a harbour skyline under midnight
       fireworks, a clock tower lit at twelve, and every colour doubled
       in the water below. */
    function newyearScene(tt) {
      function firework(cx, cy, phase, cols, size) {
        var cyc = (tt * .30 + phase) % 1;
        if (cyc > .80) return;
        var k = cyc / .80;
        var rad = 3 + k * size;
        var fade = Math.max(0, 1 - k * k);
        for (var i = 0; i < 18; i++) {
          var a = i / 18 * 6.283 + phase * 3;
          var x = cx + Math.cos(a) * rad;
          var y = cy + Math.sin(a) * rad * .92 + k * k * 5;
          ctx.globalAlpha = fade;
          R(x, y, 2, 2, cols[i % cols.length]);
          R(cx + Math.cos(a) * (rad + 3), cy + Math.sin(a) * (rad + 3) * .92 + k * k * 5, 1, 1, cols[i % cols.length]);
        }
        ctx.globalAlpha = fade * .8;
        for (var j = 0; j < 8; j++) {
          var a2 = j / 8 * 6.283 + .4;
          R(cx + Math.cos(a2) * rad * .5, cy + Math.sin(a2) * rad * .5 + k * k * 3, 1, 1, cols[(j + 1) % cols.length]);
        }
        ctx.globalAlpha = 1;
      }
      skyBand('#050818', '#191c48', '#3f2c63', 132);
      drawStars(tt, 0, PW, 10, 120, '#93a4d6');
      firework(92, 44, 0, ['#fbbf24', '#f472b6', '#fef3c7'], 27);
      firework(166, 30, .42, ['#22d3ee', '#a78bfa', '#f8fafc'], 25);
      firework(252, 46, .70, ['#fbbf24', '#fb7185', '#fde047'], 28);
      firework(300, 80, .20, ['#34d399', '#fef3c7', '#60a5fa'], 20);
      /* distant skyline */
      var base = 132;
      var roofs = [0, 16, 26, 34, 48, 60, 68, 82, 92, 108, 118, 132, 142, 158, 170, 186, 194, 208, 222, 234, 248, 260, 276, 288, 302, 314, 320];
      for (var i = 0; i < roofs.length - 1; i++) {
        var w = roofs[i + 1] - roofs[i];
        if (w <= 0) continue;
        var bh = 12 + ((i * 17 + 5) % 34);
        if (i === 13) bh = 40;
        R(roofs[i], base - bh, w - 1, bh, i % 2 ? '#121633' : '#171a3a');
        if (i % 3 === 0) R(roofs[i] + w / 2 - 2, base - bh - 5, 3, 5, '#121633');
        if (i % 5 === 2) R(roofs[i] + 3, base - bh - 3, 2, 3, '#0e112c');
        for (var wy = base - bh + 4; wy < base - 3; wy += 6) {
          for (var wx = roofs[i] + 3; wx < roofs[i] + w - 3; wx += 5) {
            if ((wx * 7 + wy * 3 + i) % 5 < 2) R(wx, wy, 2, 2, (wx + wy + i) % 3 ? '#fbbf24' : '#7dd3fc');
          }
        }
      }
      /* clock tower striking twelve */
      R(196, 74, 20, 58, '#0d1029');
      R(196, 74, 2, 58, '#1b2044');
      R(194, 70, 24, 5, '#0b0e24');
      peak(206, 70, 12, 12, '#0b0e24');
      R(205, 52, 2, 8, '#0b0e24');
      R(191, 91, 30, 22, '#111530');
      R(193, 93, 26, 18, '#0b0e24');
      glowDisc(206, 102, 17, '#fde68a', .13 + (Math.sin(tt * 2) + 1) * .03);
      disc(206, 102, 9, '#fde68a');
      disc(206, 102, 7, '#fffbeb');
      R(205, 96, 2, 7, '#1e1b4b');
      R(205, 101, 6, 2, '#1e1b4b');
      R(206, 87, 1, 2, '#fbbf24'); R(206, 115, 1, 2, '#fbbf24');
      R(191, 102, 2, 1, '#fbbf24'); R(219, 102, 2, 1, '#fbbf24');
      /* pendulum in the open belfry, hung from the clock housing */
      var sw = Math.round(Math.sin(tt * 2.2) * 4);
      for (var py = 112; py < 127; py++) R(206 + Math.round(sw * (py - 112) / 16), py, 1, 1, '#475569');
      R(206 + sw - 1, 127, 3, 3, '#fbbf24');
      /* harbour water + reflections */
      R(0, base, PW, 48, '#070c20');
      for (var rw = 0; rw < 7; rw++) {
        var ry = base + 3 + rw * 6;
        var off = (Math.floor(tt * 2) + rw * 7) % 28;
        for (var rx = -20 + off; rx < PW; rx += 42) {
          if ((rx + rw * 13) % 3 === 0) continue;
          R(rx, ry, 10 + (rw * 3) % 12, 1, rw % 2 ? '#1e3a5f' : '#162c4a');
        }
      }
      var fcols = ['#fbbf24', '#f472b6', '#22d3ee', '#a78bfa', '#fde047'];
      for (var fr = 0; fr < 16; fr++) {
        if (Math.sin(tt * 2.4 + fr * 1.3) < -.1) continue;
        var fy = base + 5 + (fr * 11) % 38;
        var fx2 = (fr * 53 + 17) % PW;
        ctx.globalAlpha = .28 + .22 * Math.sin(tt * 3 + fr);
        R(fx2, fy, 8 + (fr * 5) % 14, 1, fcols[fr % fcols.length]);
        R(fx2 + 4, fy + 2, 4 + (fr * 3) % 8, 1, fcols[(fr + 2) % fcols.length]);
        ctx.globalAlpha = 1;
      }
      /* reflection of the clock face */
      for (var cr = 0; cr < 4; cr++) {
        ctx.globalAlpha = .35 - cr * .06;
        R(201 - cr, base + 4 + cr * 5, 11 + cr * 2, 2, '#fde68a');
        ctx.globalAlpha = 1;
      }
    }

    /* Orthodox Christmas (Jan 7): a snowbound church with golden onion
       domes beneath the Star of Bethlehem, pines and candle-lit windows. */
    function orthodoxxmasScene(tt) {
      function onionDome(cx, topY, r, body, hi, shade) {
        peak(cx, topY + r + 2, r, r + 2, body);
        disc(cx, topY + r + 2, r, body);
        R(cx - r + 2, topY + r, Math.max(1, Math.round(r * .35)), Math.max(2, r - 1), hi);
        R(cx + 1, topY + r + 1, Math.max(1, Math.round(r * .3)), Math.max(2, r), shade);
        /* Orthodox cross */
        var cy = topY - 8;
        R(cx, cy, 1, 9, '#fde68a');
        R(cx - 3, cy + 2, 7, 1, '#fde68a');
        R(cx - 2, cy + 6, 5, 1, '#fde68a');
        R(cx - 1, cy + 7, 3, 1, '#fde68a');
      }
      function archWindow(x, y, w, h, tt, ph) {
        R(x - 1, y - 1, w + 2, h + 2, '#4a3b2f');
        disc(x + Math.floor(w / 2), y + Math.floor(w / 2), Math.floor(w / 2), '#4a3b2f');
        var lit = .8 + .2 * Math.sin(tt * 3 + ph);
        R(x, y + 1, w, h - 1, lit > .85 ? '#fde68a' : '#fbbf24');
        disc(x + Math.floor(w / 2), y + 1, Math.floor(w / 2), '#fde68a');
        R(x + Math.floor(w / 2), y, 1, h, '#4a3b2f');
        glowDisc(x + Math.floor(w / 2), y + 4, 8, '#fbbf24', .10);
      }
      skyBand('#04091d', '#0f2348', '#365780', 112);
      drawStars(tt, 0, PW, 10, 104, '#9db8d6');
      glowDisc(166, 26, 30, '#fef3c7', .10 + (Math.sin(tt * 2) + 1) * .03);
      var sc = Math.sin(tt * 2.2) > -.2 ? '#fffbeb' : '#fde68a';
      star4(166, 26, 21, sc);
      R(153, 11, 1, 1, sc); R(179, 11, 1, 1, sc);
      R(153, 41, 1, 1, sc); R(179, 41, 1, 1, sc);
      R(142, 26, 4, 1, sc); R(186, 26, 4, 1, sc);
      /* snow hills */
      peak(66, 120, 92, 26, '#263c63');
      peak(178, 122, 100, 20, '#2d4670');
      peak(292, 122, 78, 24, '#263c63');
      R(0, 120, PW, 60, '#dbe7f7');
      for (var d = 0; d < 14; d++) {
        ctx.globalAlpha = .45;
        R((d * 43 + 7) % PW, 128 + (d * 13) % 40, 8 + (d * 5) % 14, 2, '#b4cae6');
        ctx.globalAlpha = 1;
      }
      /* frozen stream with the star's golden path */
      oval(150, 162, 52, 9, '#173a5e');
      for (var w = 0; w < 7; w++) {
        ctx.globalAlpha = .25 + .12 * Math.sin(tt * 2 + w);
        R(132 + (w % 2) * 3, 154 + w * 2, 36 - w * 3, 1, '#fde68a');
        ctx.globalAlpha = 1;
      }
      R(96, 161, 20, 1, '#4d7ea8');
      R(184, 164, 18, 1, '#4d7ea8');
      /* church body */
      R(192, 118, 68, 34, '#eadfd0');
      R(192, 118, 68, 2, '#f7efe4');
      R(192, 148, 68, 4, '#cbbba6');
      R(220, 100, 18, 18, '#ded2c0');
      R(220, 100, 2, 18, '#c7b9a6');
      /* flanking towers run all the way to the ground so their domes sit
         on real masonry, never floating on the facade */
      R(203, 106, 10, 42, '#d7cab8');
      R(247, 106, 10, 42, '#d7cab8');
      R(203, 106, 2, 42, '#c7b9a6');
      R(247, 106, 2, 42, '#c7b9a6');
      onionDome(229, 75, 11, '#fbbf24', '#fde68a', '#d97706');
      onionDome(208, 89, 7, '#f59e0b', '#fde68a', '#b45309');
      onionDome(252, 89, 7, '#f59e0b', '#fde68a', '#b45309');
      /* roof snow + windows + door */
      R(190, 117, 72, 3, '#f8fbff');
      R(202, 105, 12, 2, '#f8fbff');
      R(246, 105, 12, 2, '#f8fbff');
      archWindow(194, 124, 6, 13, tt, 0);
      archWindow(215, 124, 6, 13, tt, 1.2);
      archWindow(239, 124, 6, 13, tt, 2.1);
      archWindow(206, 123, 4, 9, tt, 3.0);
      archWindow(250, 123, 4, 9, tt, 3.6);
      R(224, 132, 10, 20, '#5b3a24');
      disc(229, 132, 5, '#5b3a24');
      R(226, 134, 6, 18, '#7c4a2d');
      R(230, 142, 1, 2, '#fde047');
      glowDisc(229, 142, 12, '#fbbf24', .12);
      /* candle lanterns along the path */
      [[178, 150], [258, 154], [292, 146]].forEach(function (l, i) {
        R(l[0], l[1], 3, 10, '#e2e8f0');
        R(l[0] - 1, l[1] - 5, 5, 6, '#fbbf24');
        R(l[0] - 1, l[1] - 6, 5, 1, '#f8fafc');
        R(l[0], l[1] - 8 + (Math.sin(tt * 10 + i) > 0 ? 0 : 1), 1, 3, '#fb923c');
        glowDisc(l[0] + 1, l[1] - 2, 10, '#fbbf24', .14);
      });
      /* snow-laden pines */
      pine(96, 176, 64, '#0d332b', '#e6f0fa');
      pine(128, 172, 34, '#0d332b', '#e6f0fa');
      pine(292, 176, 58, '#0d332b', '#e6f0fa');
      pine(310, 172, 36, '#0d332b', '#e6f0fa');
    }

    /* Lunar New Year: red lanterns strung across a crimson dusk above a
       pagoda, gold confetti in the air and a dragon dancing along the
       bottom, chasing its pearl. The date moves each year — see
       LUNAR_NEW_YEAR in the season registry. */
    function lunarnewyearScene(tt) {
      function burst(cx, cy, phase, cols, size) {
        var cyc = (tt * .34 + phase) % 1;
        if (cyc > .74) return;
        var k = cyc / .74, rad = 3 + k * size, fade = Math.max(0, 1 - k * k);
        ctx.globalAlpha = fade;
        for (var i = 0; i < 16; i++) {
          var a = i / 16 * 6.283 + phase * 4;
          R(cx + Math.cos(a) * rad, cy + Math.sin(a) * rad * .9 + k * k * 4, 2, 2, cols[i % cols.length]);
          R(cx + Math.cos(a) * (rad + 3), cy + Math.sin(a) * (rad + 3) * .9 + k * k * 4, 1, 1, cols[i % cols.length]);
        }
        ctx.globalAlpha = 1;
      }
      skyBand('#220818', '#5b1030', '#b23a1a', 112);
      drawStars(tt, 0, PW, 10, 98, '#fecaca');
      glowDisc(282, 30, 24, '#fde68a', .12);
      disc(282, 30, 12, '#fde68a');
      disc(279, 27, 3, '#fcd34d');
      disc(287, 34, 4, '#fcd34d');
      disc(285, 24, 2, '#fcd34d');
      burst(132, 38, .10, ['#fde047', '#fb7185', '#fef3c7'], 20);
      burst(228, 24, .55, ['#fbbf24', '#f97316', '#fde68a'], 18);
      /* pagoda on the right */
      R(200, 138, 76, 5, '#3b0d16');
      R(212, 120, 50, 19, '#991b1b');
      R(212, 120, 50, 2, '#b91c1c');
      for (var pcol = 218; pcol < 260; pcol += 10) R(pcol, 121, 2, 18, '#7f1d1d');
      R(204, 116, 66, 4, '#2b0a14');
      R(200, 113, 6, 4, '#2b0a14'); R(268, 113, 4, 4, '#2b0a14');
      R(206, 116, 62, 1, '#f59e0b');
      R(220, 102, 34, 15, '#991b1b');
      R(212, 98, 50, 4, '#2b0a14');
      R(208, 95, 6, 4, '#2b0a14'); R(260, 95, 4, 4, '#2b0a14');
      R(214, 98, 46, 1, '#f59e0b');
      R(226, 84, 22, 15, '#991b1b');
      R(218, 80, 38, 4, '#2b0a14');
      R(214, 77, 6, 4, '#2b0a14'); R(254, 77, 4, 4, '#2b0a14');
      R(220, 80, 34, 1, '#f59e0b');
      R(236, 68, 2, 12, '#fbbf24');
      disc(237, 72, 2, '#fde047');
      [[220, 123], [234, 123], [248, 123]].forEach(function (w, i) {
        R(w[0], w[1], 6, 9, Math.sin(tt * 3 + i) > -.4 ? '#fde68a' : '#fbbf24');
        disc(w[0] + 3, w[1], 3, '#fde68a');
        glowDisc(w[0] + 3, w[1] + 4, 9, '#fbbf24', .11);
      });
      /* door dead centre of the ground floor, under the middle window */
      R(232, 132, 10, 10, '#4a1418');
      R(234, 132, 6, 10, '#2b0a14');
      disc(237, 132, 3, '#2b0a14');
      [[227, 106, 5], [242, 106, 5]].forEach(function (w) {
        R(w[0], w[1], 5, 8, '#fde68a');
      });
      /* neighbouring houses fill the skyline on the left, each with a tiled
         roof and warm paper windows, plus a little two-tier watchtower */
      function townHouse(x, w, top, wall, upper, ph) {
        var base = 138;
        R(x, top, w, base - top, wall);
        R(x, top, w, 2, mixc(wall, '#ffffff', .10));
        for (var cx2 = x + 4; cx2 < x + w - 3; cx2 += 11) R(cx2, top + 2, 2, base - top - 4, mixc(wall, '#000000', .22));
        R(x - 3, top - 2, w + 6, 3, '#2b0a14');
        R(x - 5, top - 4, 3, 2, '#2b0a14');
        R(x + w + 2, top - 4, 3, 2, '#2b0a14');
        R(x, top, w, 1, '#f59e0b');
        var wy = top + Math.max(5, Math.round((base - top - 10) / 2));
        for (var wx = x + 5; wx + 6 <= x + w - 4; wx += 12) {
          R(wx, wy, 6, 9, Math.sin(tt * 2.6 + ph + wx * .07) > -.55 ? '#fde68a' : '#fbbf24');
          R(wx + 2, wy, 1, 9, '#5b1720');
          R(wx, wy + 4, 6, 1, '#5b1720');
          glowDisc(wx + 3, wy + 4, 8, '#fbbf24', .06);
        }
        if (upper) {
          var uw = Math.round(w * .58), ux = Math.round(x + (w - uw) / 2), ut = top - upper;
          R(ux, ut, uw, upper, wall);
          R(ux, ut, uw, 2, mixc(wall, '#ffffff', .10));
          R(ux - 3, ut - 2, uw + 6, 3, '#2b0a14');
          R(ux - 5, ut - 4, 3, 2, '#2b0a14');
          R(ux + uw + 2, ut - 4, 3, 2, '#2b0a14');
          R(ux, ut, uw, 1, '#f59e0b');
          for (var ux2 = ux + 4; ux2 + 5 <= ux + uw - 3; ux2 += 10) {
            var uwy = ut + Math.max(4, Math.round((upper - 9) / 2));
            R(ux2, uwy, 5, 7, Math.sin(tt * 3.1 + ph + ux2) > -.5 ? '#fde68a' : '#fbbf24');
            R(ux2 + 2, uwy, 1, 7, '#5b1720');
          }
        }
      }
      townHouse(10, 46, 114, '#7f1d1d', 0, .3);
      townHouse(60, 30, 110, '#991b1b', 14, 1.4);
      townHouse(94, 42, 116, '#7f1d1d', 0, 2.2);
      townHouse(140, 28, 112, '#8f1d1d', 12, 3.1);
      townHouse(172, 26, 116, '#991b1b', 0, 4.0);
      R(0, 138, PW, 42, '#3b0f17');
      R(0, 138, PW, 2, '#5a1820');
      for (var gr = 0; gr < 10; gr++) R((gr * 47) % PW, 146 + (gr * 11) % 28, 14 + (gr * 5) % 16, 2, '#2b0a12');
      /* lantern string with swaying lanterns */
      var nc = ['#dc2626', '#ef4444', '#b91c1c'];
      for (var nx = 58; nx <= 318; nx += 2) {
        var kk = (nx - 58) / 260;
        R(nx, 20 + Math.sin(kk * Math.PI) * 13, 2, 1, '#7f1d1d');
      }
      for (var li = 0; li < 8; li++) {
        var k = (li + .7) / 8;
        var lx = 58 + (318 - 58) * k;
        var topY = 20 + Math.sin(k * Math.PI) * 13;
        var sway = Math.round(Math.sin(tt * 2 + li * 1.1) * 2);
        var cy = topY + 15 + Math.round(Math.cos(tt * 2 + li * 1.1));
        R(lx, topY, 1, cy - topY - 7, '#5b1720');
        glowDisc(lx + sway, cy, 13, '#f97316', .08 + .03 * Math.sin(tt * 3 + li));
        R(lx + sway - 3, cy - 8, 7, 2, '#fbbf24');
        oval(lx + sway, cy, 6, 6, nc[li % nc.length]);
        oval(lx + sway, cy, 4, 4, '#ef4444');
        R(lx + sway - 2, cy - 3, 1, 5, '#fca5a5');
        R(lx + sway, cy - 1, 1, 3, '#fde047');
        R(lx + sway - 3, cy + 6, 7, 2, '#fbbf24');
        R(lx + sway + Math.round(sway * .6), cy + 8, 1, 6, '#facc15');
        R(lx + sway + Math.round(sway * .6), cy + 10, 2, 1, '#f87171');
      }
      /* dragon dance weaving along the foreground */
      var wave = function (x) { return 162 + Math.sin(x * .062 - tt * 2.0) * 6; };
      for (var dx = 70; dx <= 286; dx += 7) {
        var dy = wave(dx);
        var thick = dx < 84 ? 6 : (dx > 268 ? 12 : 15);
        var top = dy - Math.floor(thick / 2);
        var main = ((dx - 70) / 7) % 2 ? '#f59e0b' : '#fbbf24';
        R(dx, top, 7, thick, main);
        R(dx, top, 7, 2, '#fde047');
        R(dx, top + thick - 3, 7, 3, '#dc2626');
        R(dx + 2, top + 3, 2, 2, ((dx / 7) % 2) ? '#d97706' : '#f59e0b');
        if (((dx - 70) / 7) % 2 === 0) {
          R(dx + 2, top - 3, 3, 3, '#ef4444');
          R(dx + 2, top - 5, 1, 2, '#fde047');
        }
      }
      var hx = 286, hy = Math.round(wave(286)) + Math.round(Math.sin(tt * 3) * 1);
      branch(hx, hy - 4, -1, -2, 4, '#fde047', 2);
      branch(hx + 5, hy - 5, 1, -2, 4, '#fbbf24', 2);
      R(hx - 4, hy - 8, 15, 12, '#dc2626');
      R(hx + 10, hy - 4, 7, 6, '#dc2626');
      R(hx + 5, hy + 3, 11, 3, '#b91c1c');
      R(hx + 14, hy + 1, 1, 3, '#f8fafc');
      R(hx + 11, hy + 1, 1, 3, '#f8fafc');
      R(hx + 4, hy - 5, 4, 3, '#fef3c7');
      R(hx + 6, hy - 4, 1, 1, '#111827');
      R(hx - 2, hy - 9, 3, 3, '#fde047');
      R(hx + 1, hy - 10, 3, 3, '#fde047');
      R(hx + 16, hy - 1, 7, 1, '#fde047');
      R(hx + 14, hy + 6, 8, 1, '#fbbf24');
      R(hx + 4, hy - 12, 2, 5, '#dc2626');
      R(hx + 9, hy - 11, 2, 4, '#f97316');
      /* glowing pearl ahead of the dragon */
      var px2 = 309, py2 = 150 + Math.round(Math.sin(tt * 2.1) * 4);
      glowDisc(px2, py2, 12, '#fef3c7', .16);
      disc(px2, py2, 4, '#fef3c7');
      R(px2 - 1, py2 - 2, 2, 2, '#ffffff');
      R(px2 - 6, py2 - 8, 1, 1, '#fde047');
      R(px2 + 6, py2 + 5, 1, 1, '#fde047');
    }

    /* Valentine's Day (Feb 14): a twilight rose garden, a heart-shaped hot
       air balloon, two swans on the pond and paper hearts drifting up. */
    function valentinesScene(tt) {
      skyBand('#2b0f3c', '#8a2a62', '#ff8fa3', 112);
      drawStars(tt, 0, PW, 10, 58, '#fbcfe8');
      for (var ci = 0; ci < fx.clouds.length; ci++) {
        var cl = fx.clouds[ci];
        var cx = ((cl.x + tt * cl.v) % (PW + 130)) - 65;
        ctx.globalAlpha = .38;
        drawCloud(cx, cl.y, cl.sc, '#ffd1dc', '#f9a8d4');
        ctx.globalAlpha = 1;
      }
      /* drifting heart balloon: heart() is centred half a cell off its cx,
         so call it at bx - s/2 to centre it over ropes and basket */
      var bx = 238 + Math.sin(tt * .22) * 22, by = 46 + Math.sin(tt * .4) * 3;
      glowDisc(bx, by, 34, '#ff8fa3', .09);
      heart(bx - 4, by, 7, '#ff4d6d');
      R(bx - 11, by - 10, 4, 5, '#ffc2d1');
      R(bx - 8, by - 7, 2, 2, '#ffc2d1');
      R(bx - 8, by + 14, 1, 16, '#fbbf24');
      R(bx + 8, by + 14, 1, 16, '#fbbf24');
      R(bx - 8, by + 14, 17, 1, '#fbbf24');
      R(bx - 10, by + 30, 20, 8, '#92400e');
      R(bx - 12, by + 29, 24, 3, '#b45309');
      R(bx - 10, by + 33, 20, 1, '#78350f');
      R(bx - 14, by + 34, 4, 5, '#a16207');
      R(bx + 10, by + 34, 4, 5, '#a16207');
      R(bx - 1, by + 25, 2, 4, '#fde047');
      glowDisc(bx, by + 25, 6, '#fbbf24', .2);
      /* far garden hills and lawn */
      peak(86, 128, 126, 24, '#5b1b4d');
      peak(248, 128, 126, 22, '#6a2158');
      peak(168, 128, 92, 14, '#542048');
      R(0, 128, PW, 52, '#32143f');
      for (var g = 0; g < 10; g++) R((g * 53 + 11) % PW, 136 + (g * 17) % 36, 12 + (g * 7) % 16, 2, g % 2 ? '#3e1a4d' : '#291034');
      /* heart lanterns rising slowly: confined to the sky lanes so they
         never drift across the pond, swans or rose bushes. Each lane is
         staggered and heart() is called half a cell left to centre it. */
      var lcols = ['#ff8fa3', '#ff4d6d', '#ffc2d1', '#fb7185'];
      var lanes = [[30, 2], [62, 1], [96, 2], [130, 1], [164, 2], [288, 1], [306, 2]];
      for (var i = 0; i < lanes.length; i++) {
        var yy = 110 - ((tt * 4.2 + i * 29) % 94);
        var fade = Math.max(0, Math.min(1, (yy - 12) / 16, (110 - yy) / 10));
        if (fade <= 0) continue;
        var sz = lanes[i][1];
        var xx = lanes[i][0] + Math.sin(tt * 1.1 + i * 1.4) * 6;
        glowDisc(xx, yy, 5 + sz * 2, '#ff8fa3', .10 * fade);
        ctx.globalAlpha = fade;
        heart(xx - (sz > 1 ? 1 : 0), yy, sz, lcols[i % lcols.length]);
        ctx.globalAlpha = 1;
      }
      /* rose arbor on the left */
      var ax = 96, ay = 132, ar = 29;
      for (var dx = -ar; dx <= ar; dx++) {
        var yy2 = ay - Math.round(Math.sqrt(ar * ar - dx * dx));
        R(ax + dx, yy2, 1, 5, '#4a2235');
        if ((dx + 40) % 7 === 0) {
          R(ax + dx, yy2 - 2, 3, 3, '#166534');
          R(ax + dx + 1, yy2 - 1, 2, 2, (dx + 40) % 14 === 0 ? '#ff8fa3' : '#ff4d6d');
        } else if ((dx + 40) % 4 === 0) {
          R(ax + dx, yy2 - 1, 2, 2, '#166534');
        }
      }
      R(ax - ar, ay, 4, 46, '#4a2235');
      R(ax + ar - 3, ay, 4, 46, '#4a2235');
      for (var vx = 0; vx < 16; vx += 3) {
        R(ax - ar, ay + 8 + vx, 3, 2, '#166534');
        R(ax + ar - 2, ay + 4 + vx, 3, 2, '#166534');
        if (vx % 6 === 0) {
          R(ax - ar - 1, ay + 6 + vx, 3, 3, vx % 12 ? '#ff4d6d' : '#ff8fa3');
          R(ax + ar - 1, ay + 9 + vx, 3, 3, vx % 12 ? '#ff8fa3' : '#ff4d6d');
        }
      }
      R(ax - 2, ay + 5, 2, 9, '#fbbf24');
      heart(ax - 1, ay + 18, 2, '#ff8fa3');
      glowDisc(ax - 1, ay + 18, 8, '#ff8fa3', .12);
      /* pond with two swans facing each other */
      oval(246, 160, 44, 12, '#3f1854');
      oval(246, 160, 41, 10, '#4c1d5f');
      for (var rp = 0; rp < 5; rp++) {
        var roff = (Math.floor(tt * 1.5) + rp * 5) % 26;
        R(214 + roff, 154 + rp * 3, 14, 1, rp % 2 ? '#7e3a8f' : '#a855b8');
        R(266 - roff, 156 + rp * 2, 10, 1, '#7e3a8f');
      }
      var bob = Math.round(Math.sin(tt * 1.6));
      oval(232, 154 + bob, 8, 4, '#f8fafc');
      R(238, 148 + bob, 2, 7, '#f8fafc');
      R(237, 146 + bob, 2, 3, '#f8fafc');
      R(237, 145 + bob, 3, 2, '#f8fafc');
      R(240, 146 + bob, 2, 1, '#f97316');
      R(238, 145 + bob, 1, 1, '#1e293b');
      oval(260, 154 - bob, 8, 4, '#f8fafc');
      R(252, 148 - bob, 2, 7, '#f8fafc');
      R(253, 146 - bob, 2, 3, '#f8fafc');
      R(252, 145 - bob, 3, 2, '#f8fafc');
      R(250, 146 - bob, 2, 1, '#f97316');
      R(253, 145 - bob, 1, 1, '#1e293b');
      /* love heart floating above the pair, clear of their beaks */
      var hy = 132 + Math.round(Math.sin(tt * 2));
      glowDisc(246, hy, 7, '#ff8fa3', .14);
      heart(246, hy, 1, '#ffb3c6');
      R(218, 152, 4, 2, '#22c55e');
      R(274, 158, 5, 2, '#22c55e');
      R(226, 166, 3, 1, '#16a34a');
      /* rose bushes in the foreground */
      [[78, 167], [286, 170], [306, 166], [146, 174]].forEach(function (b, bi) {
        disc(b[0], b[1], 8, '#1f5137');
        disc(b[0] - 5, b[1] + 2, 6, '#166534');
        disc(b[0] + 6, b[1] + 1, 6, '#1b5e3f');
        for (var k = 0; k < 5; k++) {
          var rx = b[0] - 7 + k * 4 + (bi % 2), ry = b[1] - 4 + (k % 2) * 5;
          disc(rx, ry, 2, k % 2 ? '#ff4d6d' : '#ff8fa3');
          R(rx - 1, ry - 1, 1, 1, '#ffd1dc');
        }
      });
    }

    /* St. Patrick's Day (Mar 17): emerald hills, a stone keep, a shimmering
       rainbow ending in a pot of gold, shamrocks and wandering fireflies. */
    function stpatrickScene(tt) {
      function shamrock(x, y, s, leaf, stem) {
        disc(x - s, y, s, leaf);
        disc(x + s, y, s, leaf);
        disc(x, y - s, s, leaf);
        R(x, y, 1, s + 3, stem);
        R(x + s, y - s, 1, 1, '#dcfce7');
      }
      skyBand('#185a8a', '#4fa9cf', '#c9f2e2', 116);
      for (var ci = 0; ci < fx.clouds.length; ci++) {
        var cl = fx.clouds[ci];
        var cx = ((cl.x + tt * cl.v) % (PW + 130)) - 65;
        ctx.globalAlpha = cx < 76 ? Math.max(.25, Math.min(.9, (cx + 20) / 100)) : .9;
        drawCloud(cx, cl.y, cl.sc, '#ffffff', '#dbeafe');
        ctx.globalAlpha = 1;
      }
      /* rainbow arcs shimmer gently */
      var rcols = ['#ef4444', '#f97316', '#fde047', '#22c55e', '#3b82f6', '#8b5cf6'];
      for (var ri = 0; ri < rcols.length; ri++) {
        ctx.globalAlpha = .78 + .12 * Math.sin(tt * 2 + ri * .7);
        arcBand(214, 130, 62 - ri * 4, 4, rcols[ri]);
        ctx.globalAlpha = 1;
      }
      /* rolling hills */
      peak(52, 130, 122, 26, '#2f8f5b');
      peak(172, 130, 126, 19, '#2a8554');
      peak(294, 130, 108, 28, '#2f8f5b');
      /* solid horizon under the wavy ground so a high wave top can never
         leave a sky seam at the hill base (row 129) */
      R(0, 129, PW, 8, '#1b6b44');
      for (var wx = 0; wx < PW; wx += 8) {
        var wt = 132 + Math.round(Math.sin(wx * .04 + .8) * 3);
        R(wx, wt, 8, PH - wt, '#1b6b44');
        R(wx, wt, 8, 2, '#27814f');
      }
      R(0, 164, PW, 16, '#145638');
      for (var hp = 0; hp < 10; hp++) R((hp * 43 + 9) % PW, 142 + (hp * 13) % 28, 10 + (hp * 5) % 14, 2, hp % 2 ? '#237a4c' : '#155f3d');
      /* stone keep on the left hill */
      var stone = '#5b6f68', stoneD = '#465952', moss = '#3f8f5a';
      R(90, 108, 40, 22, stone);
      R(88, 92, 14, 38, '#5f746d');
      R(118, 98, 12, 32, '#556961');
      for (var b = 0; b < 14; b += 6) {
        R(88 + b, 88, 4, 4, '#5f746d');
        R(118 + b, 94, 4, 4, '#556961');
      }
      for (var wb = 0; wb < 40; wb += 8) R(90 + wb, 104, 4, 4, stone);
      R(90, 108, 40, 2, '#6b8078');
      R(93, 102, 4, 7, '#1e3a33');
      disc(95, 102, 2, '#1e3a33');
      R(123, 108, 4, 6, '#1e3a33');
      R(104, 118, 6, 12, '#2b3d37');
      disc(107, 118, 3, '#2b3d37');
      R(94, 112, 4, 3, moss); R(112, 106, 5, 2, moss); R(124, 124, 4, 3, moss);
      /* flagpole rising from the keep's left tower, Irish tricolour at the
         masthead so the pole reads clearly beneath it */
      R(96, 68, 2, 26, '#9ca3af');
      R(96, 68, 1, 26, '#d1d5db');
      disc(97, 67, 2, '#fbbf24');
      for (var fx2 = 0; fx2 < 12; fx2++) {
        var fg = fx2 < 4 ? '#16a34a' : (fx2 < 8 ? '#f8fafc' : '#f97316');
        R(98 + fx2, 72 + Math.round(Math.sin(tt * 3.4 + fx2 * .55) * 1.6), 1, 7, fg);
      }
      /* two pots of gold where the rainbow's ends land on the hills */
      [[152, 132], [276, 132]].forEach(function (p, pi) {
        var pgx = p[0], pgy = p[1];
        var gp = Math.sin(tt * 2.6 + pi * 1.7);
        glowDisc(pgx, pgy - 5, 19, '#fde047', .11 + .05 * gp);
        oval(pgx, pgy - 10, 9, 4, '#fde047');
        disc(pgx - 5, pgy - 11, 3, '#fbbf24');
        disc(pgx + 2, pgy - 13, 4, '#fde047');
        disc(pgx + 6, pgy - 10, 3, '#fbbf24');
        R(pgx - 2, pgy - 15, 2, 2, '#fef9c3');
        R(pgx - 10, pgy - 6, 20, 11, '#1f2937');
        oval(pgx, pgy - 6, 11, 2, '#374151');
        R(pgx - 8, pgy - 3, 3, 5, '#4b5563');
        R(pgx - 6, pgy + 2, 3, 2, '#fbbf24');
        R(pgx + 5, pgy + 2, 2, 1, '#fbbf24');
        R(pgx + 10, pgy + 1, 2, 1, '#fbbf24');
        if (Math.sin(tt * 3.2 + pi) > 0) star4(pgx + 15, pgy - 16, 5, '#fef9c3');
        if (Math.sin(tt * 2.4 + 1 + pi) > .2) star4(pgx, pgy - 19, 3, '#fef9c3');
      });
      /* shamrocks scattered through the grass */
      [[84, 166, 3, '#4ade80'], [110, 172, 2, '#86efac'], [142, 160, 3, '#22c55e'],
       [174, 170, 2, '#4ade80'], [214, 162, 3, '#86efac'], [244, 172, 2, '#4ade80'],
       [302, 160, 3, '#22c55e'], [312, 172, 2, '#86efac'], [64, 150, 2, '#4ade80']].forEach(function (s) {
        shamrock(s[0], s[1], s[2], s[3], '#166534');
      });
    }

    /* April Fools' Day (Apr 1): a teal-and-gold vaudeville stage with a
       jack-in-the-box jester boinging on his spring, a rubber duck on
       wheels, streamers and confetti. */
    function aprilfoolsScene(tt) {
      /* polka-dot harlequin backdrop */
      for (var bx = 0; bx < PW; bx += 24) R(bx, 0, 24, 136, (bx / 24) % 2 ? '#0e7490' : '#155e75');
      for (var dy = 16; dy < 132; dy += 24) {
        for (var dx = 0; dx < PW; dx += 24) {
          var ox = (Math.floor(dy / 24) % 2) ? 12 : 0;
          R(dx + ox + 8, dy, 4, 4, '#fde047');
          R(dx + ox + 9, dy - 1, 2, 1, '#fef08a');
        }
      }
      /* stage floor */
      R(0, 134, PW, 46, '#b45309');
      R(0, 134, PW, 4, '#d97706');
      for (var fy = 144; fy < 180; fy += 10) R(0, fy, PW, 2, '#92400e');
      for (var vx = 12; vx < PW; vx += 34) R(vx + ((fy / 10) % 2), 138, 2, 42, '#92400e');
      for (var fp = 0; fp < 10; fp++) R((fp * 37 + 7) % PW, 148 + (fp * 7) % 26, 9, 1, '#c2740f');
      /* footlights */
      [28, 92, 156, 220, 284].forEach(function (lx, i) {
        var glow = .12 + .06 * Math.sin(tt * 5 + i * 1.3);
        glowDisc(lx, 135, 12, '#fde047', glow);
        disc(lx, 134, 4, '#fde047');
        R(lx - 4, 135, 9, 2, '#78350f');
      });
      /* scalloped red valance with gold tassels */
      R(0, 0, PW, 12, '#9f1239');
      for (var cx = 0; cx < PW; cx += 32) {
        disc(cx + 16, 11, 16, '#be123c');
        R(cx + 8, 4, 2, 16, '#9f1239');
        R(cx + 23, 4, 2, 14, '#9f1239');
        R(cx + 15, 27, 2, 5, '#fbbf24');
      }
      R(0, 10, PW, 2, '#fbbf24');
      /* party streamers loop down from the flies */
      var stc = ['#f472b6', '#22d3ee', '#fde047', '#a3e635'];
      for (var s = 0; s < 4; s++) {
        var sx = 40 + s * 62;
        for (var sy = 26; sy < 128; sy += 2) {
          if (s === 1 && sy > 72) break;
          var sx2 = sx + Math.round(Math.sin(sy * .12 + tt * 3 + s) * 8);
          R(sx2, sy, 2, 2, stc[s]);
        }
      }
      /* jack-in-the-box on the left */
      R(78, 132, 52, 34, '#7c3aed');
      R(78, 132, 6, 34, '#6d28d9');
      R(124, 132, 6, 34, '#5b21b6');
      R(78, 160, 52, 6, '#5b21b6');
      R(72, 128, 26, 6, '#a78bfa');
      R(112, 127, 24, 6, '#c4b5fd');
      R(74, 126, 22, 2, '#ddd6fe');
      star4(104, 147, 11, '#fde047');
      R(86, 138, 3, 3, '#f472b6'); R(118, 155, 3, 3, '#22d3ee'); R(90, 156, 2, 2, '#fde047');
      R(130, 147, 6, 3, '#cbd5e1');
      R(136, 141, 2, 12, '#cbd5e1');
      R(138, 139, 5, 5, '#ef4444');
      R(139, 140, 2, 2, '#fca5a5');
      /* spring and bobbing jester head */
      var rise = 16 + Math.round((Math.sin(tt * 2.6) + 1) * 7);
      var hc = 116 - rise;
      for (var sy2 = hc + 11; sy2 < 130; sy2 += 4) {
        R(96, sy2, 17, 2, '#e2e8f0');
        R(111, sy2 + 2, 2, 2, '#94a3b8');
        R(96, sy2 + 2, 2, 2, '#94a3b8');
        R(100, sy2 + 2, 9, 1, '#cbd5e1');
      }
      disc(95, hc + 8, 3, '#fde047');
      disc(113, hc + 8, 3, '#f472b6');
      disc(104, hc + 9, 3, '#22d3ee');
      peak(104, hc - 5, 8, 12, '#db2777');
      peak(97, hc - 4, 6, 8, '#2563eb');
      peak(111, hc - 4, 6, 8, '#16a34a');
      disc(89, hc - 10, 2, '#fde047');
      disc(120, hc - 10, 2, '#fde047');
      disc(104, hc - 15, 2, '#fde047');
      disc(104, hc, 10, '#fef3c7');
      disc(104, hc, 8, '#f8fafc');
      if (Math.sin(tt * 1.8) > .9) {
        R(99, hc - 3, 4, 1, '#1e293b');
        R(106, hc - 3, 4, 1, '#1e293b');
      } else {
        R(100, hc - 4, 2, 3, '#1e293b');
        R(107, hc - 4, 2, 3, '#1e293b');
        R(100, hc - 4, 1, 1, '#f8fafc');
        R(107, hc - 4, 1, 1, '#f8fafc');
      }
      disc(104, hc + 1, 2, '#ef4444');
      R(97, hc + 4, 2, 2, '#dc2626');
      R(100, hc + 6, 7, 1, '#dc2626');
      R(107, hc + 4, 2, 2, '#dc2626');
      R(94, hc + 2, 2, 1, '#fca5a5');
      R(113, hc + 2, 2, 1, '#fca5a5');
      /* more toys scattered across the boards: stacking rings, a drum, a
         beach ball, a humming top and a little tin robot */
      R(32, 171, 17, 3, '#fbbf24');
      R(39, 151, 2, 21, '#94a3b8');
      oval(40, 168, 8, 2, '#ef4444');
      oval(40, 163, 7, 2, '#f472b6');
      oval(40, 158, 5, 2, '#22d3ee');
      disc(40, 152, 3, '#fde047');
      /* toy drum with cross-laced rope and a pair of sticks */
      R(152, 157, 20, 14, '#dc2626');
      R(152, 157, 20, 3, '#f8fafc');
      R(152, 169, 20, 2, '#f8fafc');
      oval(162, 157, 10, 2, '#fef3c7');
      R(150, 155, 24, 2, '#fbbf24');
      R(150, 171, 24, 2, '#fbbf24');
      for (var kin = 0; kin < 10; kin++) {
        var ky = 161 + (kin % 3) * 3;
        R(154 + kin * 2, ky, 2, 1, kin % 2 ? '#fde047' : '#fca5a5');
        R(154 + kin * 2, ky + 2, 2, 1, kin % 2 ? '#fca5a5' : '#fde047');
      }
      branch(148, 156, 1, -1, 4, '#f5f5f4', 2);
      branch(174, 156, -1, -1, 4, '#f5f5f4', 2);
      disc(146, 148, 2, '#e2e8f0'); disc(176, 148, 2, '#e2e8f0');
      /* beach ball
         resting in the corner of the drum */
      disc(190, 168, 7, '#f8fafc');
      R(186, 163, 3, 11, '#ef4444');
      R(190, 162, 3, 13, '#3b82f6');
      R(194, 165, 2, 8, '#fde047');
      disc(188, 165, 1, '#fecaca');
      /* humming top wobbling on its tip */
      var topWob = Math.round(Math.sin(tt * 5.5) * 1.5);
      oval(213 + topWob, 170, 7, 4, '#8b5cf6');
      R(207 + topWob, 168, 13, 1, '#fde047');
      oval(214 + topWob, 167, 4, 2, '#a78bfa');
      R(213 + topWob, 154, 2, 11, '#cbd5e1');
      disc(214 + topWob, 152, 2, '#f472b6');
      R(213, 174, 2, 3, '#475569');
      for (var td = 0; td < 3; td++) {
        var ta = tt * 7 + td * 2.094;
        R(213 + topWob + Math.round(Math.cos(ta) * 5), 170 + Math.round(Math.sin(ta) * 2), 2, 1, '#fef08a');
      }
      /* tin robot with a blinking antenna */
      R(291, 157, 3, 8, '#0ea5e9');
      R(306, 157, 3, 8, '#0ea5e9');
      R(294, 154, 14, 13, '#22d3ee');
      R(297, 158, 8, 5, '#0e7490');
      R(299, 159, 2, 2, '#fde047');
      R(302, 159, 2, 2, Math.sin(tt * 4) > 0 ? '#f87171' : '#fca5a5');
      R(296, 144, 10, 9, '#e2e8f0');
      R(301, 138, 1, 6, '#94a3b8');
      disc(301, 137, 2, Math.sin(tt * 6) > 0 ? '#fde047' : '#fb7185');
      R(298, 147, 2, 2, '#1e293b');
      R(303, 147, 2, 2, '#1e293b');
      R(299, 151, 4, 1, '#1e293b');
      R(296, 167, 4, 6, '#1e40af');
      R(303, 167, 4, 6, '#1e40af');
      R(294, 172, 6, 2, '#475569');
      R(302, 172, 6, 2, '#475569');
      /* rubber duck on a wheeled cart, rolling back and forth across the
         boards with its wheels turning and the whole cart facing its travel */
      var by = Math.round(Math.sin(tt * 3.2) * 1.5);
      var duckX = 257 + Math.round(Math.sin(tt * .85) * 30);
      var face = Math.cos(tt * .85) >= 0 ? 1 : -1;
      ctx.save();
      ctx.translate(duckX, by);
      ctx.scale(face, 1);
      ctx.translate(-257, 0);
      R(242, 159, 40, 4, '#b45309');
      R(240, 158, 44, 2, '#d97706');
      R(251, 158, 2, 5, '#475569'); R(275, 158, 2, 5, '#475569');
      [[252, 166], [276, 166]].forEach(function (wh, wi) {
        disc(wh[0], wh[1], 5, '#1e293b');
        disc(wh[0], wh[1], 2, '#94a3b8');
        for (var ws = 0; ws < 3; ws++) {
          var wa = tt * 5 + wi * .7 + ws * 2.094;
          R(wh[0] + Math.round(Math.cos(wa) * 3), wh[1] + Math.round(Math.sin(wa) * 3), 2, 2, '#cbd5e1');
        }
      });
      R(245, 140, 5, 6, '#fde047');
      oval(262, 148, 18, 11, '#fde047');
      oval(260, 145, 12, 5, '#fef08a');
      oval(264, 151, 9, 4, '#facc15');
      disc(242, 131, 10, '#fde047');
      R(230, 132, 11, 4, '#f97316');
      R(232, 136, 8, 2, '#ea580c');
      R(238, 128, 3, 3, '#1e293b');
      R(239, 128, 1, 1, '#ffffff');
      R(243, 135, 2, 1, '#fbcfe8');
      R(256, 143, 7, 2, '#facc15');
      ctx.restore();
    }

    /* Easter Sunday: a pastel sunrise garden with a blossom tree, a white
       bunny, painted eggs in the grass, tulips, butterflies and a small
       chapel on the hill. The date is computus — see easterDate(). */
    function easterScene(tt) {
      function egg(x, y, c, acc) {
        oval(x, y, 4, 6, c);
        R(x - 1, y - 7, 3, 1, c);
        R(x - 2, y - 2, 5, 1, acc);
        R(x - 3, y + 1, 7, 1, acc);
        R(x - 2, y - 4, 2, 1, acc);
        R(x, y + 3, 1, 1, acc);
        R(x + 2, y - 1, 1, 1, acc);
        R(x - 2, y - 4, 1, 2, '#ffffff');
      }
      function tulip(x, y, c) {
        R(x, y, 1, 9, '#15803d');
        R(x - 2, y + 3, 2, 3, '#16a34a');
        R(x + 2, y + 2, 2, 3, '#16a34a');
        R(x - 2, y - 4, 5, 4, c);
        R(x - 1, y - 6, 1, 2, c);
        R(x + 1, y - 6, 1, 2, c);
        R(x - 1, y - 3, 1, 2, '#ffffff');
      }
      skyBand('#3b2d6e', '#d98cb3', '#ffe1b0', 112);
      drawStars(tt, 0, PW, 10, 54, '#e9d5ff');
      for (var ci = 0; ci < fx.clouds.length; ci++) {
        var cl = fx.clouds[ci];
        var cx = ((cl.x + tt * cl.v) % (PW + 130)) - 65;
        ctx.globalAlpha = .65;
        drawCloud(cx, cl.y + 6, cl.sc, '#fff1f2', '#fbcfe8');
        ctx.globalAlpha = 1;
      }
      /* rising sun with soft rays */
      glowDisc(252, 114, 46, '#fde68a', .13);
      for (var ray = 0; ray < 9; ray++) {
        var ang = Math.PI + ray / 8 * Math.PI;
        ctx.globalAlpha = .22 + .08 * Math.sin(tt * 2 + ray);
        for (var rr = 20; rr <= 38; rr += 4) {
          R(252 + Math.cos(ang) * rr, 114 + Math.sin(ang) * rr, 2, 2, '#fde68a');
        }
      }
      ctx.globalAlpha = 1;
      disc(252, 114, 16, '#fde68a');
      disc(252, 114, 11, '#fef3c7');
      peak(96, 128, 138, 28, '#8fd3b0');
      peak(250, 128, 124, 22, '#7cc8a3');
      peak(304, 132, 54, 34, '#6fbf98');
      /* little white chapel on the right hill */
      R(290, 104, 20, 18, '#f8fafc');
      peak(300, 104, 12, 8, '#b91c1c');
      R(298, 84, 5, 20, '#f8fafc');
      peak(300, 84, 6, 8, '#b91c1c');
      R(300, 72, 1, 8, '#fbbf24');
      R(297, 75, 7, 1, '#fbbf24');
      R(299, 104, 3, 7, '#92400e');
      R(294, 108, 2, 3, '#fde68a');
      R(304, 108, 2, 3, '#fde68a');
      /* meadow */
      R(0, 127, PW, 6, '#6fbf8f');
      for (var gx = 0; gx < PW; gx += 8) {
        var gt = 128 + Math.round(Math.sin(gx * .025 + .4) * 3);
        R(gx, gt, 8, PH - gt, '#6fbf8f');
        R(gx, gt, 8, 2, '#84d1a2');
      }
      R(0, 160, PW, 20, '#4ea878');
      for (var gp = 0; gp < 12; gp++) R((gp * 47 + 7) % PW, 138 + (gp * 13) % 32, 9 + (gp * 5) % 14, 2, gp % 2 ? '#5eb385' : '#45a071');
      speckles(90, 134, 178, ['#ffffff', '#fde68a', '#f9a8d4', '#c4b5fd'], 2);
      /* blossom tree left */
      for (var ty = 0; ty < 26; ty++) {
        var tw = Math.max(3, 8 - Math.floor(ty / 5));
        R(88 - Math.floor(tw / 2), 150 - ty * 3, tw, 3, '#5b3a50');
      }
      branch(88, 104, 1, -2, 6, '#5b3a50', 2);
      branch(88, 100, -1, -2, 6, '#5b3a50', 2);
      [[88, 68, 20, '#f9a8d4'], [70, 80, 14, '#fbcfe8'], [106, 80, 15, '#f472b6'],
       [82, 56, 12, '#fbcfe8'], [102, 63, 10, '#f9a8d4']].forEach(function (d) {
        disc(d[0], d[1], d[2], d[3]);
      });
      for (var sp = 0; sp < 54; sp++) {
        var sx = 88 + ((sp * 17) % 42) - 21;
        var sy = 60 + ((sp * 13) % 32);
        if ((sx - 88) * (sx - 88) / 420 + (sy - 68) * (sy - 68) / 260 < 1) {
          R(sx, sy, 2, 2, ['#ffd9e4', '#ffe4ef', '#ff8fb3', '#ffffff'][sp % 4]);
        }
      }
      /* bunny on the lawn */
      var twitch = Math.sin(tt * 1.4 + 1) > .8 ? 2 : 0;
      var hop = Math.sin(tt * 1.1) > .92 ? 2 : 0;
      oval(214, 168, 15, 3, '#3d8b68');
      ctx.save();
      ctx.translate(0, -hop);
      oval(214, 159, 10, 8, '#f8fafc');
      disc(221, 161, 6, '#f8fafc');
      disc(204, 150, 7, '#f8fafc');
      R(200, 134, 3, 14, '#f8fafc');
      R(201, 137, 1, 8, '#fbcfe8');
      R(206 + twitch, 132, 3, 15, '#f8fafc');
      R(207 + twitch, 136, 1, 8, '#fbcfe8');
      R(201, 149, 2, 2, '#1e293b');
      R(198, 151, 2, 1, '#f472b6');
      R(196, 149, 2, 1, '#cbd5e1'); R(196, 152, 2, 1, '#cbd5e1');
      R(223, 155, 4, 4, '#ffffff');
      /* legs and long hind feet planted on the lawn (the old 2px nubs were
         swallowed by the body, so the bunny read as legless) */
      R(208, 162, 4, 6, '#eef2f7');
      oval(212, 167, 4, 3, '#f8fafc');
      oval(205, 168, 6, 3, '#f8fafc');
      oval(220, 168, 6, 3, '#eef2f7');
      R(200, 168, 2, 2, '#fbcfe8');
      R(199, 169, 1, 1, '#fda4af');
      R(225, 169, 2, 1, '#fda4af');
      R(224, 168, 1, 1, '#fbcfe8');
      ctx.restore();
      /* painted eggs in the grass */
      egg(88, 172, '#f9a8d4', '#ffffff');
      egg(104, 168, '#a7f3d0', '#f472b6');
      egg(146, 173, '#fde68a', '#c084fc');
      egg(168, 169, '#c4b5fd', '#fde047');
      egg(240, 174, '#fbcfe8', '#60a5fa');
      egg(260, 171, '#86efac', '#f97316');
      egg(280, 174, '#fde68a', '#f472b6');
      /* tulips along the bottom */
      [[70, 168, '#f472b6'], [76, 164, '#fbbf24'], [128, 170, '#f472b6'], [136, 167, '#c084fc'],
       [186, 172, '#fb7185'], [252, 166, '#f472b6'], [298, 170, '#fbbf24'], [308, 166, '#f472b6']].forEach(function (t) {
        tulip(t[0], t[1], t[2]);
      });
      /* butterflies */
      for (var bi = 0; bi < 2; bi++) {
        var bx = 66 + ((tt * 11 + bi * 128) % 250);
        var by = 92 + Math.sin(tt * 2.4 + bi * 2) * 11;
        var flap = Math.sin(tt * 13 + bi * 2) > 0;
        if (flap) {
          R(bx - 2, by - 1, 2, 2, bi ? '#fde047' : '#f9a8d4');
          R(bx + 2, by - 1, 2, 2, bi ? '#fde047' : '#f9a8d4');
        } else {
          R(bx - 1, by, 2, 1, bi ? '#fde047' : '#f9a8d4');
          R(bx + 2, by, 2, 1, bi ? '#fde047' : '#f9a8d4');
        }
        R(bx, by - 1, 2, 3, '#4a2c3a');
      }
    }

    /* Cinco de Mayo (May 5): a warm plaza at sunset with papel picado
       banners swaying overhead, a stucco church, nopal cacti, a sombrero
       and a pair of maracas. */
    function cincodemayoScene(tt) {
      skyBand('#2a1a5e', '#b83a5e', '#fbbf24', 118);
      drawStars(tt, 0, PW, 10, 46, '#fde68a');
      peak(74, 126, 82, 22, '#4a2352');
      peak(170, 126, 96, 18, '#532655');
      peak(272, 126, 76, 24, '#4a2352');
      R(0, 126, PW, 54, '#8f4a34');
      /* distant low houses */
      [[64, 102, 28, 26, '#9c5744'], [150, 106, 26, 22, '#8a4638'], [180, 98, 24, 30, '#a05d48']].forEach(function (h) {
        R(h[0], h[1], h[2], h[3], h[4]);
        R(h[0] - 1, h[1] - 2, h[2] + 2, 3, '#6d352c');
        R(h[0] + 5, h[1] + 8, 5, 7, '#fbbf24');
        R(h[0] + 7, h[1] + 8, 1, 7, '#6d352c');
        R(h[0] + 5, h[1] + 11, 5, 1, '#6d352c');
      });
      /* stucco church with bell tower */
      R(212, 72, 16, 58, '#e6ad7e');
      R(212, 72, 3, 58, '#c98a5e');
      R(210, 68, 20, 5, '#b6714f');
      peak(220, 68, 11, 10, '#b91c1c');
      R(220, 51, 2, 8, '#fde047');
      R(216, 54, 10, 2, '#fde047');
      /* belfry arch (round top, not a floating doorway) */
      disc(220, 81, 4, '#3b1a14');
      R(216, 81, 8, 10, '#3b1a14');
      R(218, 84, 4, 5, '#fbbf24');
      R(217, 90, 6, 2, '#c98558');
      R(224, 92, 64, 40, '#e0a070');
      R(224, 92, 64, 3, '#c98558');
      R(222, 88, 68, 5, '#c98558');
      for (var par = 0; par < 5; par++) R(226 + par * 14, 85, 6, 4, '#e0a070');
      /* main portal reaches the plaza: arch base sits on the ground line */
      R(248, 111, 16, 21, '#8a3b2e');
      disc(256, 111, 8, '#8a3b2e');
      R(251, 117, 10, 15, '#3b1a14');
      disc(256, 117, 5, '#3b1a14');
      R(254, 124, 4, 8, '#fbbf24');
      [[236, 114], [276, 114]].forEach(function (w, i) {
        var w0 = w[0], w1 = w[1];
        R(w0, w1 + 2, 7, 12, '#8a3b2e');
        disc(w0 + 3, w1 + 2, 3, '#8a3b2e');
        var lit = Math.sin(tt * 2.2 + i * 2) > -.7;
        R(w0 + 1, w1 + 3, 5, 10, lit ? '#fde68a' : '#6b4a3a');
        disc(w0 + 3, w1 + 3, 2, lit ? '#fde68a' : '#6b4a3a');
        R(w0 + 3, w1 + 3, 1, 10, '#8a3b2e');
        if (lit) glowDisc(w0 + 4, w1 + 10, 10, '#fbbf24', .11);
      });
      R(226, 130, 3, 2, '#c98558'); R(240, 130, 4, 2, '#c98558'); R(280, 130, 4, 2, '#c98558');
      /* plaza tiles */
      R(0, 132, PW, 48, '#9a4f37');
      R(0, 132, PW, 3, '#b46245');
      for (var ty = 142; ty < 180; ty += 11) R(0, ty, PW, 2, '#7c3b2a');
      for (var tx = 10; tx < PW; tx += 26) R(tx, 135, 2, 45, '#7c3b2a');
      for (var tp = 0; tp < 14; tp++) R((tp * 41 + 9) % PW, 146 + (tp * 7) % 28, 10 + (tp * 5) % 12, 2, '#a85a40');
      /* papel picado banners swaying on two strings */
      var bcols = ['#22c55e', '#f8fafc', '#ef4444', '#fbbf24', '#c084fc', '#fb7185', '#34d399', '#f97316'];
      [0, 1].forEach(function (line) {
        var x0 = 56 + line * 24, x1 = 316, y0 = 20 + line * 12, y1 = 26 + line * 10, sag = 13;
        for (var sx = x0; sx <= x1; sx += 2) {
          var k = (sx - x0) / (x1 - x0);
          R(sx, y0 + (y1 - y0) * k + Math.sin(k * Math.PI) * sag, 2, 1, '#fca5a5');
        }
        var count = line ? 8 : 9;
        for (var i = 0; i < count; i++) {
          var kk = (i + .65) / count;
          var fx = x0 + (x1 - x0) * kk;
          var fy = y0 + (y1 - y0) * kk + Math.sin(kk * Math.PI) * sag + 1;
          var col = bcols[(i + line * 3) % bcols.length];
          var sw = Math.round(Math.sin(tt * 2.1 + i * .9 + line) * 1.6);
          R(fx, fy, 12, 13, col);
          R(fx, fy, 12, 1, '#ffffff');
          R(fx + 3, fy + 3, 2, 2, '#3a2458');
          R(fx + 7, fy + 3, 2, 2, '#3a2458');
          R(fx + 5, fy + 6, 2, 2, '#3a2458');
          R(fx + 1, fy + 9, 2, 2, '#3a2458');
          R(fx + 9, fy + 9, 2, 2, '#3a2458');
          R(fx + 1 + sw, fy + 13, 2, 3, col);
          R(fx + 5 + sw, fy + 13, 2, 3, col);
          R(fx + 9 + sw, fy + 13, 2, 3, col);
        }
      });
      /* nopal cactus on the right */
      disc(304, 148, 8, '#15803d'); disc(310, 136, 7, '#16a34a'); disc(300, 134, 6, '#166534');
      disc(305, 124, 6, '#16a34a'); disc(314, 126, 5, '#15803d');
      R(300, 140, 2, 1, '#86efac'); R(308, 130, 2, 1, '#86efac'); R(303, 120, 2, 1, '#86efac');
      R(314, 120, 3, 3, '#f472b6'); R(298, 130, 3, 3, '#fb7185'); R(301, 128, 1, 1, '#fde047');
      /* nopal cactus on the left */
      disc(74, 154, 7, '#15803d'); disc(68, 144, 6, '#16a34a'); disc(80, 142, 5, '#166534');
      R(70, 140, 2, 1, '#86efac'); R(78, 152, 2, 1, '#86efac');
      R(66, 138, 3, 2, '#f472b6');
      /* sombrero and maracas in the foreground */
      oval(106, 166, 24, 6, '#eab308');
      oval(106, 165, 24, 5, '#facc15');
      R(84, 165, 44, 2, '#dc2626');
      oval(106, 160, 11, 6, '#ca8a04');
      oval(106, 160, 8, 4, '#eab308');
      R(100, 160, 12, 2, '#dc2626');
      R(102, 157, 8, 1, '#16a34a');
      oval(140, 166, 5, 7, '#dc2626');
      R(137, 162, 7, 2, '#fde047');
      R(137, 167, 7, 2, '#16a34a');
      R(140, 172, 2, 7, '#b45309');
      oval(154, 164, 5, 7, '#16a34a');
      R(151, 160, 7, 2, '#fde047');
      R(151, 165, 7, 2, '#dc2626');
      R(154, 170, 2, 7, '#b45309');
    }

    /* Europe Day (May 9): the twelve gold stars over a blue-hour river,
       with the Eiffel Tower, Big Ben, the Brandenburg Gate and the
       Colosseum along the embankment and white doves crossing the sky. */
    function europedayScene(tt) {
      function dove(x, y, flap, big) {
        var c = '#f8fafc';
        R(x, y, 6, 2, c);
        R(x + 5, y - 1, 2, 2, c);
        R(x - 2, y - 1, 2, 1, '#e2e8f0');
        if (flap) {
          R(x + 1, y - 3, 2, 3, c);
          R(x + 3, y - 2, 1, 2, '#e2e8f0');
        } else {
          R(x + 1, y + 2, 2, 3, c);
          R(x + 3, y + 2, 1, 2, '#e2e8f0');
        }
        if (big) R(x + 7, y - 1, 1, 1, '#fbbf24');
      }
      skyBand('#061633', '#12356f', '#3f6fb5', 128);
      drawStars(tt, 0, PW, 10, 116, '#93c5fd');
      for (var ci = 0; ci < fx.clouds.length; ci++) {
        var cl = fx.clouds[ci];
        var cx = ((cl.x + tt * cl.v) % (PW + 130)) - 65;
        ctx.globalAlpha = .22;
        drawCloud(cx, cl.y + 12, cl.sc, '#dbeafe', '#93c5fd');
        ctx.globalAlpha = 1;
      }
      /* circle of twelve stars, nudged left of the landmarks so every
         star stays clear of the Eiffel spire and Big Ben's roof */
      var ecx = 146, ecy = 54, er = 31;
      ctx.globalAlpha = .12;
      disc(ecx, ecy, 40, '#1d4ed8');
      ctx.globalAlpha = 1;
      for (var si = 0; si < 12; si++) {
        var ang = si / 12 * 6.283 - 1.5708 + Math.sin(tt * .22) * .04;
        var sx = ecx + Math.cos(ang) * er, sy = ecy + Math.sin(ang) * er * .86;
        var pulse = .72 + .28 * Math.sin(tt * 2.2 + si * 1.4);
        ctx.globalAlpha = pulse;
        glowDisc(sx, sy, 6, '#fde047', .10 * pulse);
        star4(sx, sy, 5, '#fde047');
        ctx.globalAlpha = 1;
      }
      /* embankment and river */
      var dark = '#0a1c40', dark2 = '#0e2550', warm = '#fbbf24';
      peak(72, 132, 74, 18, '#0d234c');
      peak(232, 132, 88, 15, '#0d234c');
      R(0, 130, PW, 5, '#081a3c');
      /* windmill on the left: two warm windows and a door at its foot */
      R(62, 106, 12, 24, dark);
      peak(68, 108, 10, 6, dark);
      R(64, 111, 2, 4, Math.sin(tt * 2.4) > -.3 ? '#fde68a' : '#b45309');
      R(69, 111, 2, 4, Math.sin(tt * 2.4 + 1.6) > -.3 ? '#fde68a' : '#b45309');
      R(68, 117, 2, 1, '#fde68a');
      R(65, 120, 6, 10, '#17346a');
      R(66, 121, 4, 9, '#081a3c');
      disc(68, 121, 2, '#081a3c');
      R(66, 126, 2, 2, '#fbbf24');
      for (var bl = 0; bl < 4; bl++) {
        var ba = bl * 1.5708 + tt * .35;
        for (var br = 3; br < 17; br += 2) {
          R(68 + Math.cos(ba) * br, 100 + Math.sin(ba) * br, 3, 2, '#1e3a6b');
        }
      }
      /* Eiffel Tower */
      for (var ey = 74; ey <= 130; ey++) {
        var et = (ey - 74) / 56;
        var eh = Math.round(2 + et * et * 15);
        R(108 - eh, ey, 2, 1, dark);
        R(108 + eh - 1, ey, 2, 1, dark);
        if (ey % 7 === 0 && et > .1) R(108 - Math.max(1, eh - 3), ey, Math.max(2, eh * 2 - 5), 1, '#17346a');
      }
      R(96, 98, 25, 2, dark);
      R(92, 110, 33, 2, dark);
      R(84, 126, 15, 4, dark);
      R(118, 126, 15, 4, dark);
      R(107, 60, 2, 16, dark);
      for (var el = 0; el < 8; el++) {
        if (Math.sin(tt * 4 + el * 1.9) > -.2) R(98 + (el * 7) % 21, 84 + (el * 9) % 40, 1, 1, warm);
      }
      /* Big Ben, shifted right of centre so its spire no longer swallows
         the bottom of the circle of stars */
      R(168, 86, 10, 44, dark);
      R(166, 84, 14, 3, dark2);
      peak(173, 84, 8, 13, dark);
      R(172, 66, 2, 6, dark);
      R(162, 100, 22, 30, dark2);
      R(164, 98, 18, 2, dark);
      glowDisc(173, 94, 7, '#fde68a', .18);
      disc(173, 94, 4, '#fde68a');
      R(173, 91, 1, 4, '#1e293b');
      R(173, 94, 3, 1, '#1e293b');
      for (var bw = 0; bw < 3; bw++) R(165 + bw * 6, 107, 3, 4, (bw + Math.floor(tt * 2)) % 3 ? '#fde68a' : '#1e3a6b');
      R(165, 115, 3, 4, '#fde68a');
      R(178, 115, 3, 4, Math.sin(tt * 2 + 1) > -.4 ? '#fde68a' : '#1e3a6b');
      /* arched doorway at street level */
      R(169, 119, 8, 11, '#17346a');
      R(170, 121, 6, 9, '#081a3c');
      disc(173, 121, 3, '#081a3c');
      R(172, 126, 2, 3, '#fde68a');
      /* Brandenburg Gate: a lit passage through the middle bay */
      R(186, 104, 48, 5, dark);
      R(184, 100, 52, 4, dark2);
      R(188, 109, 44, 3, dark);
      for (var col = 0; col < 6; col++) R(190 + col * 8, 108, 3, 22, dark);
      for (var q = 0; q < 10; q++) R(204 + q, 94 - ((q % 3) === 0 ? 2 : 0), 2, 6, dark);
      R(208, 91, 3, 3, dark);
      R(208, 115, 7, 15, '#081a3c');
      disc(211, 115, 3, '#081a3c');
      glowDisc(211, 122, 6, '#fbbf24', .10);
      /* Colosseum */
      R(244, 104, 44, 26, '#122a58');
      R(284, 114, 10, 16, '#0e244e');
      R(240, 102, 48, 3, '#17346a');
      for (var trow = 0; trow < 3; trow++) {
        for (var tcol = 0; tcol < 6; tcol++) {
          var ax2 = 248 + tcol * 7;
          if (trow === 0 && tcol > 3) continue;
          var lit3 = ((tcol + trow * 2 + Math.floor(tt * 1.5)) % 4) === 0;
          R(ax2, 108 + trow * 7, 3, 4, lit3 ? '#fbbf24' : '#081a3c');
        }
      }
      /* extra upper windows on the block + street-level arched door */
      R(276, 108, 3, 4, Math.sin(tt * 2.3) > -.5 ? '#fbbf24' : '#081a3c');
      R(283, 108, 3, 4, '#fde68a');
      R(285, 119, 3, 5, '#fbbf24');
      R(290, 119, 2, 5, '#081a3c');
      R(259, 118, 10, 12, '#17346a');
      R(260, 120, 8, 10, '#081a3c');
      disc(264, 120, 4, '#081a3c');
      R(263, 124, 2, 4, '#fbbf24');
      /* street lamps stand in the gaps between landmarks, never in front */
      [24, 144, 305].forEach(function (lx) {
        R(lx, 116, 2, 14, '#1e3a6b');
        glowDisc(lx + 1, 114, 7, '#fbbf24', .2);
        R(lx - 1, 113, 4, 3, '#fde68a');
      });
      /* river + golden reflections */
      R(0, 135, PW, 45, '#07183c');
      for (var rw = 0; rw < 7; rw++) {
        var ry = 138 + rw * 6;
        var off = (Math.floor(tt * 2) + rw * 5) % 26;
        for (var rx = -20 + off; rx < PW; rx += 44) {
          R(rx + (rw * 9) % 11, ry, 12 + (rw * 3) % 10, 1, rw % 2 ? '#12306a' : '#0d2555');
        }
      }
      for (var g = 0; g < 18; g++) {
        if (Math.sin(tt * 2.5 + g * 1.2) < -.1) continue;
        var gy = 139 + (g * 11) % 38;
        var gx2 = (g * 47 + 13) % PW;
        ctx.globalAlpha = .22 + .18 * Math.sin(tt * 3 + g);
        R(gx2, gy, 9 + (g * 5) % 12, 1, g % 3 === 0 ? '#93c5fd' : '#fde047');
        ctx.globalAlpha = 1;
      }
      /* doves crossing the sky */
      for (var di = 0; di < 3; di++) {
        var dxp = ((tt * 10 + di * 126) % (PW + 70)) - 35;
        var dyp = 76 + di * 15 + Math.sin(tt * 1.3 + di * 2) * 4;
        dove(dxp, dyp, Math.sin(tt * 9 + di * 1.7) > 0, di === 1);
      }
    }

    /* International Children's Day (Jun 1): a crayon-bright playground
       with a big rainbow, a child on a swing, another flying a kite,
       balloons, pinwheels and drifting clouds. */
    function childrensdayScene(tt) {
      function pinwheel(x, y, cols) {
        R(x, y, 2, 17, '#a16207');
        for (var i = 0; i < 4; i++) {
          var a = tt * 3.2 + i * 1.5708;
          var px = x + 1 + Math.round(Math.cos(a) * 5) - 1;
          var py = y - 1 + Math.round(Math.sin(a) * 5) - 1;
          R(px, py, 3, 3, cols[i]);
          R(x + 1 + Math.round(Math.cos(a) * 2), y - 1 + Math.round(Math.sin(a) * 2), 2, 2, cols[(i + 1) % 4]);
        }
        disc(x + 1, y - 1, 1, '#fde047');
      }
      skyBand('#1d7fc4', '#63c7ef', '#d9f5ff', 118);
      for (var ci = 0; ci < fx.clouds.length; ci++) {
        var cl = fx.clouds[ci];
        var cx = ((cl.x + tt * cl.v) % (PW + 130)) - 65;
        ctx.globalAlpha = cx < 76 ? Math.max(.3, Math.min(1, (cx + 20) / 100)) : 1;
        drawCloud(cx, cl.y, cl.sc, '#ffffff', '#dbeafe');
        ctx.globalAlpha = 1;
      }
      var rb = ['#ef4444', '#f97316', '#fde047', '#22c55e', '#3b82f6', '#8b5cf6'];
      for (var ri = 0; ri < rb.length; ri++) {
        ctx.globalAlpha = .72;
        arcBand(148, 134, 86 - ri * 5, 5, rb[ri]);
        ctx.globalAlpha = 1;
      }
      peak(86, 130, 130, 24, '#7ed957');
      peak(252, 130, 124, 22, '#6fd350');
      R(0, 129, PW, 4, '#57c84d');
      for (var gx = 0; gx < PW; gx += 8) {
        var gt = 130 + Math.round(Math.sin(gx * .035) * 2);
        R(gx, gt, 8, PH - gt, '#57c84d');
        R(gx, gt, 8, 2, '#6bcf63');
      }
      for (var gp = 0; gp < 12; gp++) R((gp * 51 + 5) % PW, 140 + (gp * 13) % 34, 10 + (gp * 5) % 14, 2, gp % 2 ? '#4cb844' : '#72d463');
      speckles(60, 140, 178, ['#ffffff', '#fde047', '#fb7185', '#ffffff'], 2);
      /* swing set, seat swinging empty */
      R(84, 130, 3, 42, '#b45309');
      R(142, 130, 3, 42, '#b45309');
      R(100, 128, 3, 44, '#92400e');
      R(128, 128, 3, 44, '#92400e');
      R(82, 126, 66, 3, '#92400e');
      R(84, 128, 3, 2, '#d97706');
      R(142, 128, 3, 2, '#d97706');
      var sw = Math.round(Math.sin(tt * 2.2) * 7);
      for (var cy2 = 129; cy2 <= 149; cy2++) {
        var k = (cy2 - 129) / 20;
        var off = Math.round(sw * k);
        R(112 + off, cy2, 1, 1, '#cbd5e1');
        R(131 + off, cy2, 1, 1, '#cbd5e1');
      }
      R(110 + sw, 149, 24, 3, '#dc2626');
      R(112 + sw, 149, 20, 1, '#f87171');
      R(112 + sw, 151, 20, 1, '#991b1b');
      /* kite flying on its own, string tied down to the pinwheel */
      var kx = 232 + Math.round(Math.sin(tt * .7) * 10);
      var ky = 42 + Math.round(Math.sin(tt * 1.3) * 5);
      for (var kd = -8; kd <= 8; kd++) {
        var kw = 8 - Math.abs(kd);
        var col = kd < -2 ? '#f43f5e' : (kd < 2 ? '#fde047' : '#3b82f6');
        R(kx - kw, ky + kd, kw * 2 + 1, 1, col);
      }
      R(kx, ky - 8, 1, 17, '#f8fafc');
      R(kx - 8, ky, 17, 1, '#f8fafc');
      R(kx - 2, ky - 2, 5, 5, '#22d3ee');
      for (var kt = 1; kt <= 16; kt++) {
        var tx2 = kt === 1 ? kx : kx - kt * 2 + Math.round(Math.sin(tt * 4 + kt) * 2);
        var ty2 = ky + 9 + (kt - 1) * 3;
        R(tx2, ty2, 2, 2, kt % 3 === 0 ? '#f43f5e' : (kt % 3 === 1 ? '#fde047' : '#22d3ee'));
      }
      for (var st = 0; st < 44; st++) {
        var ss = st / 44;
        var sag = Math.sin(ss * Math.PI) * 5;
        R(kx + (155 - kx) * ss, ky + 8 + (151 - ky - 8) * ss + sag, 1, 1, ss > .5 ? '#e2e8f0' : '#cbd5e1');
      }
      /* balloon bunch on the far right */
      [[296, 66, '#fb7185'], [286, 78, '#fde047'], [304, 84, '#22d3ee']].forEach(function (b, i) {
        var bob = Math.round(Math.sin(tt * 1.8 + i * 1.4) * 2);
        oval(b[0] + Math.round(Math.sin(tt * 1.1 + i) * 1.5), b[1] + bob, 7, 9, b[2]);
        R(b[0] - 2, b[1] - 4 + bob, 2, 4, '#ffffff');
        R(b[0], b[1] + 9 + bob, 2, 2, b[2]);
        for (var sy = b[1] + 11 + bob; sy < 156; sy += 2) R(b[0] + Math.round(Math.sin(sy * .3 + i) * 2), sy, 1, 2, '#e2e8f0');
      });
      /* pinwheels and a beach ball */
      pinwheel(154, 158, ['#f472b6', '#22d3ee', '#fde047', '#a3e635']);
      pinwheel(282, 156, ['#fb7185', '#fbbf24', '#60a5fa', '#34d399']);
      disc(88, 166, 8, '#f8fafc');
      disc(88, 166, 7, '#ef4444');
      R(81, 163, 15, 2, '#fde047');
      R(84, 160, 2, 14, '#3b82f6');
      R(90, 160, 2, 14, '#22c55e');
      R(82, 166, 13, 2, '#f8fafc');
    }

    /* Fourth of July: fireworks in red, white and blue over a harbour,
       the Statue of Liberty on her island, and pennant bunting overhead. */
    function july4Scene(tt) {
      function firework(cx, cy, phase, cols, size) {
        var cyc = (tt * .32 + phase) % 1;
        if (cyc > .82) return;
        var k = cyc / .82, rad = 3 + k * size, fade = Math.max(0, 1 - k * k);
        ctx.globalAlpha = fade;
        for (var i = 0; i < 20; i++) {
          var a = i / 20 * 6.283 + phase * 2;
          R(cx + Math.cos(a) * rad, cy + Math.sin(a) * rad * .92 + k * k * 4, 2, 2, cols[i % cols.length]);
          R(cx + Math.cos(a) * (rad + 3), cy + Math.sin(a) * (rad + 3) * .92 + k * k * 4, 1, 1, cols[i % cols.length]);
        }
        ctx.globalAlpha = fade * .8;
        for (var j = 0; j < 8; j++) {
          var a2 = j / 8 * 6.283;
          R(cx + Math.cos(a2) * rad * .48, cy + Math.sin(a2) * rad * .48, 1, 1, '#fde047');
        }
        ctx.globalAlpha = 1;
      }
      skyBand('#050b1f', '#0c1f4a', '#243b78', 132);
      drawStars(tt, 0, PW, 10, 118, '#93a4d6');
      firework(90, 46, 0, ['#ef4444', '#ffffff', '#60a5fa', '#fde047'], 26);
      firework(162, 26, .38, ['#60a5fa', '#ffffff', '#ef4444'], 24);
      firework(242, 42, .68, ['#ef4444', '#f8fafc', '#60a5fa', '#fde047'], 27);
      firework(306, 78, .18, ['#fde047', '#60a5fa', '#ffffff'], 18);
      /* harbour */
      R(0, 132, PW, 48, '#06132e');
      for (var rw = 0; rw < 7; rw++) {
        var ry = 136 + rw * 6;
        var off = (Math.floor(tt * 2) + rw * 7) % 28;
        for (var rx = -20 + off; rx < PW; rx += 44) {
          R(rx + (rw * 11) % 13, ry, 11 + (rw * 3) % 12, 1, rw % 2 ? '#14346a' : '#0e2852');
        }
      }
      for (var fr = 0; fr < 18; fr++) {
        if (Math.sin(tt * 2.5 + fr * 1.2) < -.1) continue;
        var fy = 137 + (fr * 11) % 39;
        var fx2 = (fr * 47 + 13) % PW;
        var fc = fr % 3 === 0 ? '#ef4444' : (fr % 3 === 1 ? '#f8fafc' : '#60a5fa');
        ctx.globalAlpha = .25 + .2 * Math.sin(tt * 3 + fr);
        R(fx2, fy, 9 + (fr * 5) % 13, 1, fc);
        R(fx2 + 4, fy + 2, 4 + (fr * 3) % 8, 1, fc);
        ctx.globalAlpha = 1;
      }
      /* Liberty Island and the Statue of Liberty */
      oval(292, 151, 34, 8, '#20382c');
      oval(290, 150, 30, 6, '#274736');
      /* granite pedestal: cornice, arched niches, gilded plaque, steps */
      R(276, 128, 32, 14, '#4b5563');
      R(274, 126, 36, 3, '#64748b');
      R(274, 126, 36, 1, '#94a3b8');
      R(276, 129, 32, 2, '#3f4a57');
      R(278, 132, 28, 1, '#374151');
      R(280, 137, 24, 1, '#374151');
      for (var kn = 0; kn < 3; kn++) {
        R(281 + kn * 8, 132, 4, 4, '#1f2937');
        disc(283 + kn * 8, 132, 2, '#1f2937');
        R(282 + kn * 8, 132, 2, 3, '#334155');
      }
      R(288, 130, 9, 1, '#fbbf24');
      star4(292, 130, 5, '#fbbf24');
      R(272, 141, 40, 6, '#374151');
      R(272, 141, 40, 1, '#64748b');
      R(270, 146, 44, 2, '#1f2937');
      R(284, 148, 16, 2, '#64748b');
      R(282, 150, 20, 2, '#4b5563');
      R(280, 152, 24, 2, '#374151');
      var cop = '#2f8577', copHi = '#4db3a2', copD = '#1b544e', copDk = '#123a36';
      /* flowing robe: narrow shoulders, wind-swept hem, shaded folds */
      var robeHalf = function (t) {
        return Math.round(4 + Math.min(1, t * 4) * 2.5 + t * 8.5 + Math.sin(t * 11 + .5) * 1.1);
      };
      var robeShift = function (t) { return Math.round(Math.sin(t * 4.6 + .3) * 2.2 * t); };
      for (var ry2 = 84; ry2 <= 128; ry2++) {
        var rt = (ry2 - 84) / 44;
        var rhw = robeHalf(rt), rsh = robeShift(rt);
        var rx0 = 292 - rhw + rsh, rwid = rhw * 2 + 1;
        R(rx0, ry2, rwid, 1, cop);
        R(rx0, ry2, Math.max(2, Math.round(rhw * .34)), 1, copHi);
        R(rx0 + rwid - Math.max(2, Math.round(rhw * .42)), ry2, Math.max(2, Math.round(rhw * .42)), 1, copD);
      }
      for (var fd = -2; fd <= 2; fd++) {
        if (fd === 0) continue;
        for (var fy = 96; fy <= 126; fy++) {
          var ft = (fy - 84) / 44;
          var fhw = robeHalf(ft), fsh = robeShift(ft);
          var fx = 292 + fsh + Math.round(fd * fhw * .44);
          if (fd < 0) R(fx, fy, 1, 1, copD);
          else if (fy % 3 !== 0) R(fx, fy, 1, 1, fd === 1 ? copHi : copD);
        }
      }
      /* diagonal sash across the chest */
      for (var sy2 = 85; sy2 <= 105; sy2++) {
        var sx3 = 284 + Math.round((sy2 - 85) * .72);
        R(sx3, sy2, 4, 1, copHi);
        if (sy2 % 4 === 0) R(sx3 + 1, sy2, 2, 1, copD);
      }
      /* raised right arm lifting the torch (viewer's left) */
      R(282, 92, 6, 4, copD);
      R(281, 88, 4, 5, cop);
      R(280, 88, 1, 4, copHi);
      R(278, 82, 4, 7, cop);
      R(278, 82, 1, 6, copHi);
      R(277, 78, 4, 5, copHi);
      R(277, 71, 2, 8, '#92400e');
      R(277, 71, 1, 8, '#fbbf24');
      R(274, 68, 9, 3, copHi);
      R(275, 67, 7, 1, copD);
      R(273, 66, 11, 2, copD);
      R(274, 66, 9, 1, '#fbbf24');
      var fl = .8 + .25 * Math.sin(tt * 11);
      flame(278, 66, 11 * fl, 8, '#f97316', Math.sin(tt * 5));
      flame(278, 66, 7 * fl, 5, '#fbbf24', Math.sin(tt * 4 + 1));
      flame(278, 66, 4 * fl, 3, '#fef9c3', 0);
      glowDisc(278, 58, 14, '#fbbf24', .2 + .05 * Math.sin(tt * 8));
      /* neck, head and seven-rayed crown */
      R(289, 79, 6, 6, copD);
      R(290, 80, 4, 5, cop);
      disc(292, 74, 5, cop);
      oval(292, 74, 4, 4, copHi);
      R(287, 67, 11, 3, copHi);
      R(287, 67, 11, 1, copD);
      R(289, 69, 1, 1, copD); R(292, 69, 1, 1, copD); R(295, 69, 1, 1, copD);
      for (var ray = 0; ray < 7; ray++) {
        var ra = (-150 + ray * 20) * Math.PI / 180;
        for (var rl = 4; rl <= 10; rl++) {
          R(292 + Math.round(Math.cos(ra) * rl), 71 + Math.round(Math.sin(ra) * rl), 2, 2, rl > 8 ? cop : copHi);
        }
      }
      R(288, 73, 2, 1, copD); R(295, 73, 2, 1, copD);
      R(292, 75, 1, 2, copD);
      R(291, 78, 3, 1, copDk);
      /* left arm cradling the tablet (viewer's right) */
      R(297, 92, 4, 12, cop);
      R(298, 92, 1, 10, copHi);
      R(300, 102, 8, 17, copD);
      R(301, 103, 6, 15, copHi);
      R(302, 101, 4, 1, copD);
      R(302, 105, 4, 1, copD); R(302, 108, 4, 1, copD); R(302, 111, 4, 1, copD); R(302, 114, 4, 1, copD);
      R(304, 106, 1, 10, '#a7ddd3');
      R(299, 107, 4, 4, copHi);
      R(299, 107, 4, 1, '#6cc7b8');
      /* bunting across the top */
      var x0 = 54, x1 = 318, y0 = 18, y1 = 23, sag = 13;
      for (var sx = x0; sx <= x1; sx += 2) {
        var k = (sx - x0) / (x1 - x0);
        R(sx, y0 + (y1 - y0) * k + Math.sin(k * Math.PI) * sag, 2, 1, '#cbd5e1');
      }
      var bcols = ['#ef4444', '#f8fafc', '#3b82f6'];
      for (var i = 0; i < 16; i++) {
        var kk = (i + .5) / 16;
        var fx = x0 + (x1 - x0) * kk;
        var fy = y0 + (y1 - y0) * kk + Math.sin(kk * Math.PI) * sag + 1;
        var sw = Math.round(Math.sin(tt * 2.4 + i * .6) * 1.5);
        var col = bcols[i % 3];
        for (var row = 0; row < 10; row++) {
          var half = Math.floor((10 - row) / 2);
          R(fx - half + Math.round(sw * row / 10), fy + row, 10 - row, 1, col);
        }
      }
      /* two tiny sailboats with red and white lights */
      [[118, 150], [194, 156]].forEach(function (b, i) {
        var bx = b[0] + Math.round(Math.sin(tt * .6 + i * 2) * 5);
        var by = b[1] + Math.round(Math.sin(tt * 1.4 + i));
        R(bx, by, 16, 3, '#e2e8f0');
        R(bx + 2, by + 3, 12, 1, '#64748b');
        R(bx + 7, by - 12, 1, 12, '#94a3b8');
        for (var yy = 0; yy < 10; yy++) R(bx + 8, by - 10 + yy, 1 + yy, 1, '#f8fafc');
        R(bx + 6, by - 8, 1, 4, '#ef4444');
      });
    }

    /* Obon (Aug 13–16): lanterns floating down a twilight river beneath a
       wooden bridge, with fireflies, a stone lantern and dark reeds. Quiet
       and warm rather than spooky — a lantern festival for remembering. */
    function obonScene(tt) {
      skyBand('#0b0f2e', '#2e2360', '#b4546a', 104);
      drawStars(tt, 0, PW, 10, 92, '#c7d2fe');
      disc(270, 30, 11, '#f8fafc');
      disc(265, 27, 10, '#25235c');
      glowDisc(270, 30, 20, '#e0e7ff', .08);
      peak(62, 112, 120, 28, '#1b1c48');
      peak(196, 112, 130, 22, '#221f52');
      peak(304, 112, 90, 26, '#1b1c48');
      /* solid far bank between the rooftops and the river */
      R(0, 116, PW, 8, '#181735');
      /* far-bank roofs and warm windows */
      var roofs = [8, 34, 52, 78, 96, 128, 164, 196, 224, 256, 286, 318];
      for (var i = 0; i < roofs.length - 1; i++) {
        var rx = roofs[i], rw = roofs[i + 1] - roofs[i] - 2;
        var rh = 7 + ((i * 7 + 3) % 9);
        R(rx, 116 - rh, rw, rh, '#181735');
        peak(rx + rw / 2, 116 - rh, Math.ceil(rw / 2) + 2, 5, '#12112c');
        if (i % 2 === 0) {
          R(rx + 4, 111 - rh, 2, 2, '#fbbf24');
          R(rx + rw - 7, 109 - rh, 2, 2, '#fdba74');
        }
      }
      /* arched wooden bridge across the river */
      for (var bx = 90; bx <= 250; bx++) {
        var k = (bx - 90) / 160;
        var deck = 118 - Math.round(Math.sin(k * Math.PI) * 8);
        R(bx, deck, 1, 3, '#1c1a3e');
        R(bx, deck - 5, 1, 1, '#1c1a3e');
        if (bx % 12 === 0) {
          R(bx, deck - 5, 2, 5, '#1c1a3e');
          if (bx % 36 === 6) {
            R(bx - 1, deck, 4, 4, '#fbbf24');
            glowDisc(bx + 1, deck + 2, 7, '#fb923c', .15);
          }
        }
      }
      [120, 150, 190, 220].forEach(function (px) {
        var pk = (px - 90) / 160;
        var deck = 118 - Math.round(Math.sin(pk * Math.PI) * 8);
        R(px, deck + 2, 3, 134 - deck, '#161535');
      });
      /* river */
      R(0, 124, PW, 56, '#12183c');
      for (var wr = 0; wr < 8; wr++) {
        var wy = 127 + wr * 7;
        R(0, wy, PW, 2, wr % 2 ? '#182150' : '#0e1330');
        var off = (Math.floor(tt * 1.6) + wr * 11) % 34;
        for (var wx = -20 + off; wx < PW; wx += 52) {
          if ((wr + Math.floor(wx / 52)) % 3 === 0) continue;
          R(wx + (wr * 7) % 13, wy + 1, 12 + (wr * 3) % 14, 1, '#2a3268');
        }
      }
      ctx.globalAlpha = .18;
      R(0, 124, PW, 12, '#b4546a');
      ctx.globalAlpha = 1;
      /* floating paper lanterns drifting downstream */
      for (var li = 0; li < 13; li++) {
        var speed = 2.4 + (li % 4) * .7;
        var lx = ((li * 47 + 9 + tt * speed) % (PW + 36)) - 18;
        var depth = li / 12;
        var ly = 130 + Math.round(depth * 34 + Math.sin(tt * 1.4 + li) * 1);
        var sz = li % 5 === 0 ? 9 : (li % 3 === 0 ? 7 : 6);
        glowDisc(lx + sz / 2, ly - sz / 2, sz + 8, '#fb923c', .12 + .03 * Math.sin(tt * 4 + li));
        R(lx - 1, ly, sz + 3, 2, '#3b1a10');
        R(lx, ly - sz, sz + 1, sz, '#fbbf24');
        R(lx + 1, ly - sz + 1, Math.max(1, sz - 3), Math.max(1, sz - 2), '#fde68a');
        R(lx + Math.floor(sz / 2) - 1, ly - sz + 2, 2, Math.max(1, sz - 4), '#fef3c7');
        R(lx - 1, ly - sz - 1, sz + 3, 2, '#3b1a10');
        /* reflection broken into rippling dashes */
        for (var rr = 0; rr < 4; rr++) {
          var ry2 = ly + 4 + rr * 4;
          if (ry2 > 176) break;
          ctx.globalAlpha = .32 - rr * .06;
          R(lx + 1 + ((Math.floor(tt * 2) + rr + li) % 3) - 1, ry2, sz - rr, 2, '#fb923c');
          ctx.globalAlpha = 1;
        }
      }
      /* sky lanterns released over the river: they rise, drift and shrink
         with height until they fade into the dark above the far bank */
      for (var sl = 0; sl < 8; sl++) {
        var prog = (tt * .055 + sl * .137) % 1;
        var sy = 108 - prog * 92;
        var sx = 26 + ((sl * 71 + 9) % 268) + Math.round(Math.sin(tt * .8 + sl * 1.7) * 6 + prog * 8);
        var sc = 1.05 - .45 * prog;
        var sw2 = Math.round(4 + 3 * sc), sh2 = Math.round(6 + 4 * sc);
        var fade = Math.min(1, .45 + prog * 1.8) * Math.max(0, 1 - Math.max(0, prog - .86) * 7);
        if (fade <= 0) continue;
        glowDisc(sx, sy, 10 + sc * 7, '#fb923c', .16 * fade);
        ctx.globalAlpha = fade;
        R(sx - Math.floor(sw2 / 2), sy - Math.floor(sh2 / 2), sw2, sh2, '#fbbf24');
        R(sx - Math.floor(sw2 / 2) + 1, sy - Math.floor(sh2 / 2) + 1, Math.max(1, sw2 - 2), Math.max(1, sh2 - 2), '#fde68a');
        R(sx - Math.floor(sw2 / 2), sy - Math.floor(sh2 / 2), sw2, 1, '#fef3c7');
        R(sx - 1, sy + Math.floor(sh2 / 2) - 2, 2, 2, '#f97316');
        ctx.globalAlpha = 1;
      }
      /* faint lanterns far upstream */
      for (var fi = 0; fi < 6; fi++) {
        var fx2 = ((fi * 59 + 20 + tt * 1.2) % (PW + 20)) - 10;
        var fy2 = 126 + (fi % 3);
        R(fx2, fy2 - 2, 3, 2, '#fbbf24');
        ctx.globalAlpha = .4;
        R(fx2, fy2 + 1, 2, 3, '#fb923c');
        ctx.globalAlpha = 1;
      }
      /* stone lantern on the near bank */
      R(72, 172, 18, 4, '#262c4a');
      R(78, 158, 7, 14, '#343b5e');
      R(73, 148, 17, 10, '#3d456c');
      glowDisc(81, 153, 15, '#fbbf24', .14 + .03 * Math.sin(tt * 6));
      R(77, 150, 9, 6, Math.sin(tt * 5) > -.7 ? '#fde68a' : '#fbbf24');
      R(81, 150, 1, 6, '#3d456c');
      peak(81, 148, 13, 7, '#262c4a');
      disc(81, 140, 2, '#343b5e');
      R(76, 161, 3, 2, '#2f6b55');
      /* reeds framing the banks */
      [[62, 178], [68, 170], [112, 180], [118, 172], [124, 180], [282, 178], [288, 168], [296, 180], [302, 172]].forEach(function (rd, idx) {
        var sway = Math.round(Math.sin(tt * 1.8 + idx * .8) * 3);
        for (var ry3 = 0; ry3 < 18 + (idx % 3) * 4; ry3 += 2) {
          R(rd[0] + Math.round(sway * ry3 / 24), rd[1] - ry3, 2, 2, idx % 2 ? '#1c2b47' : '#17233c');
        }
        R(rd[0] + sway, rd[1] - 20 - (idx % 3) * 4, 2, 5, '#5b3a29');
      });
    }

    /* 9/11 Memorial (Sep 11): subdued and still — two pale beams of light
       rising from a hushed blue-grey skyline, the beams and a few low
       windows mirrored in the water, and thin mist drifting across. No
       fireworks, no confetti, no gamified motifs. */
    function memorial911Scene(tt) {
      skyBand('#0b1420', '#243447', '#5d7186', 130);
      ctx.globalAlpha = .5;
      drawStars(tt, 0, PW, 10, 62, '#64748b');
      ctx.globalAlpha = 1;
      /* soft high cloud bands */
      ctx.globalAlpha = .16;
      for (var c = 0; c < 4; c++) {
        var cx = ((c * 87 + tt * (1 + c * .4)) % (PW + 140)) - 70;
        R(cx, 54 + c * 11, 76, 3, '#94a3b8');
        R(cx + 14, 58 + c * 11, 44, 2, '#94a3b8');
      }
      ctx.globalAlpha = 1;
      /* distant skyline, hazy */
      R(0, 126, PW, 22, '#1b2a3a');
      var far = [0, 22, 34, 54, 68, 84, 100, 116, 132, 152, 168, 190, 204, 224, 242, 258, 276, 294, 308, 320];
      for (var f = 0; f < far.length - 1; f++) {
        var fw = far[f + 1] - far[f] - 1;
        var fh = 8 + ((f * 13 + 5) % 18);
        R(far[f], 132 - fh, fw, fh, '#213348');
      }
      /* the two light beams: layered translucent columns, slow shimmer */
      [145, 177].forEach(function (bx, bi) {
        var shimmer = 1 + Math.sin(tt * 1.4 + bi * 1.7) * .08;
        for (var y = 8; y < 132; y += 4) {
          var up = (132 - y) / 124;
          var w = Math.round((4 + up * 11) * shimmer);
          var fadeTop = Math.min(1, (y - 6) / 34);
          ctx.globalAlpha = .055 * fadeTop;
          R(bx - w - 7, y, w * 2 + 15, 4, '#93c5fd');
          ctx.globalAlpha = .09 * fadeTop;
          R(bx - w, y, w * 2 + 1, 4, '#cbd5e1');
          ctx.globalAlpha = .13 * fadeTop;
          R(bx - Math.max(1, Math.round(w * .35)), y, Math.max(2, Math.round(w * .7)), 4, '#f1f5f9');
        }
        ctx.globalAlpha = .10;
        R(bx - 20, 124, 41, 8, '#bfdbfe');
        ctx.globalAlpha = 1;
      });
      /* near skyline and tower-site rooftops */
      R(0, 140, PW, 8, '#0d1824');
      for (var b = 0; b < 15; b++) {
        var bx2 = b * 23 - 4 + (b % 3) * 3;
        var bh = 12 + ((b * 17 + 3) % 22);
        R(bx2, 146 - bh, 20, bh, '#111f2f');
        R(bx2, 146 - bh, 20, 1, '#182a3e');
        for (var wy = 146 - bh + 5; wy < 140; wy += 7) {
          for (var wx = bx2 + 4; wx < bx2 + 17; wx += 6) {
            if ((wx * 3 + wy * 5 + b) % 11 === 0) {
              ctx.globalAlpha = .55;
              R(wx, wy, 2, 2, '#e2c58a');
              ctx.globalAlpha = 1;
            }
          }
        }
      }
      /* low memorial rooftops at the beam bases */
      R(128, 132, 30, 14, '#0f1c2b');
      R(162, 132, 30, 14, '#0f1c2b');
      R(132, 136, 22, 1, '#1c2e42');
      R(166, 136, 22, 1, '#1c2e42');
      /* still water */
      R(0, 148, PW, 32, '#09121c');
      for (var w = 0; w < 6; w++) {
        var wy2 = 151 + w * 5;
        var off = (Math.floor(tt * 1.2) + w * 7) % 30;
        for (var rx = -24 + off; rx < PW; rx += 54) {
          R(rx + (w * 9) % 17, wy2, 16 + (w * 3) % 12, 1, w % 2 ? '#132233' : '#0d1826');
        }
      }
      /* reflections of the beams and a few skyline lights */
      [145, 177].forEach(function (bx, bi) {
        for (var r = 0; r < 8; r++) {
          var ry4 = 150 + r * 4;
          var w2 = Math.round(2 + r * .9 + Math.sin(tt * 1.5 + r + bi) * 1.2);
          ctx.globalAlpha = .10 - r * .008;
          R(bx - w2, ry4, w2 * 2 + 1, 2, '#cbd5e1');
          ctx.globalAlpha = 1;
        }
      });
      for (var g = 0; g < 14; g++) {
        if (Math.sin(tt * 1.6 + g * 1.3) < 0) continue;
        ctx.globalAlpha = .22;
        R((g * 43 + 11) % PW, 152 + (g * 11) % 24, 3 + (g * 3) % 6, 1, g % 3 === 0 ? '#cbd5e1' : '#d6b57e');
        ctx.globalAlpha = 1;
      }
      /* thin mist over the water's edge */
      for (var m = 0; m < 5; m++) {
        var mx = ((m * 79 + tt * (1.2 + m * .3)) % (PW + 120)) - 60;
        ctx.globalAlpha = .07 + .02 * Math.sin(tt * .8 + m);
        R(mx, 138 + m * 5, 96, 3, '#cbd5e1');
        R(mx + 22, 142 + m * 5, 52, 2, '#e2e8f0');
        ctx.globalAlpha = 1;
      }
    }

    /* Halloween (Oct 31): a crooked old house on a purple hill under an
       orange moon, bare trees, circling bats, tombstones, fog and
       flickering jack-o'-lanterns. Spooky, never gory. */
    function halloweenScene(tt) {
      function jack(cx, cy, rx, ry, tt2, ph) {
        var fl = .72 + .28 * Math.sin(tt2 * 9 + ph) * Math.sin(tt2 * 4.3 + ph * 2);
        glowDisc(cx, cy - 2, rx + 9, '#fb923c', .10 + .05 * fl);
        oval(cx, cy, rx, ry, '#f97316');
        oval(cx, cy - 1, rx - 2, ry - 2, '#fb923c');
        for (var rr = -rx + 3; rr < rx; rr += 4) R(cx + rr, cy - ry + 3, 1, ry * 2 - 6, '#ea580c');
        R(cx, cy - ry - 4, 2, 4, '#166534');
        R(cx + 1, cy - ry - 5, 3, 1, '#166534');
        R(cx - rx * .5, cy - ry * .2, 3, 3, '#fde047');
        R(cx + rx * .35, cy - ry * .2, 3, 3, '#fde047');
        R(cx - 1, cy + 1, 2, 2, '#fde047');
        for (var t = -rx + 3; t <= rx - 4; t += 3) R(cx + t, cy + 3 + (Math.abs(t) < 3 ? 1 : 0), 2, 2, '#fde047');
        ctx.globalAlpha = .6 + .4 * fl;
        R(cx - rx * .5, cy - ry * .2, 1, 1, '#fffbeb');
        R(cx + rx * .35, cy - ry * .2, 1, 1, '#fffbeb');
        ctx.globalAlpha = 1;
      }
      skyBand('#120825', '#3b155e', '#b8461f', 124);
      drawStars(tt, 0, PW, 10, 102, '#c4b5fd');
      glowDisc(268, 44, 36, '#fdba74', .10);
      disc(268, 44, 20, '#fdba74');
      disc(268, 44, 16, '#fed7aa');
      disc(260, 36, 4, '#fdba74');
      disc(274, 52, 5, '#fdba74');
      disc(272, 34, 2, '#fdba74');
      /* thin clouds sliding past the moon */
      for (var ci = 0; ci < fx.clouds.length; ci++) {
        var cl = fx.clouds[ci];
        var cx = ((cl.x + tt * cl.v * .6) % (PW + 130)) - 65;
        ctx.globalAlpha = .55;
        drawCloud(cx, cl.y + 10, cl.sc, '#2e1650', '#241040');
        ctx.globalAlpha = 1;
      }
      /* ground plane under the hills so no clear gaps show the void */
      R(0, 124, PW, 56, '#1b0f30');
      /* distant hills */
      peak(74, 134, 118, 26, '#231338');
      peak(214, 134, 110, 20, '#2a1742');
      peak(302, 134, 88, 26, '#231338');
      /* hill for the house */
      oval(262, 152, 74, 26, '#1b0f30');
      oval(262, 144, 54, 18, '#21133a');
      /* haunted house */
      R(246, 98, 44, 44, '#150a24');
      peak(268, 98, 30, 26, '#0e0618');
      R(240, 86, 15, 56, '#120a20');
      peak(247, 86, 12, 20, '#0b0514');
      R(288, 114, 17, 28, '#150a24');
      peak(296, 114, 13, 15, '#0e0618');
      R(240, 86, 15, 1, '#2a1845');
      R(246, 98, 44, 1, '#2a1845');
      R(258, 132, 8, 10, '#0a0414');
      R(262, 122, 5, 9, Math.sin(tt * 2.6) > -.5 ? '#fde047' : '#fbbf24');
      R(262, 122, 5, 1, '#0a0414'); R(264, 122, 1, 9, '#0a0414');
      R(274, 108, 5, 8, Math.sin(tt * 3.1 + 1) > -.4 ? '#fdba74' : '#f59e0b');
      R(274, 108, 5, 1, '#0a0414'); R(276, 108, 1, 8, '#0a0414');
      R(243, 96, 4, 7, Math.sin(tt * 2.2 + 2) > -.3 ? '#a3e635' : '#4d7c0f');
      R(293, 122, 4, 5, '#4d7c0f');
      R(266, 70, 2, 10, '#0b0514');
      glowDisc(268, 118, 26, '#fb923c', .07);
      /* bare trees */
      function deadTree(tx, baseY, hgt) {
        var trunkH = Math.round(hgt * .55);
        for (var i = 0; i < trunkH; i += 2) {
          var w = Math.max(3, Math.round(7 - i / trunkH * 3));
          var off = Math.round(Math.sin(i * .13 + tx) * 2);
          R(tx - w / 2 + off, baseY - i, w, 2, '#140a25');
        }
        branch(tx, baseY - trunkH * .55, -1, -1, 7, '#140a25', 2);
        branch(tx + 2, baseY - trunkH * .7, 1, -1, 8, '#140a25', 2);
        branch(tx - 1, baseY - trunkH * .8, -1, -2, 6, '#140a25', 2);
        branch(tx, baseY - trunkH * .9, 1, -2, 6, '#140a25', 2);
        branch(tx - 10, baseY - trunkH * .85, -1, -1, 4, '#140a25', 1);
        branch(tx + 12, baseY - trunkH * .95, 1, -1, 4, '#140a25', 1);
      }
      deadTree(96, 174, 96);
      deadTree(310, 164, 76);
      /* bats */
      for (var bi = 0; bi < 5; bi++) {
        var bx = ((tt * (13 + bi * 3) + bi * 63 + 30) % (PW + 70)) - 35;
        var by = 36 + bi * 10 + Math.round(Math.sin(tt * 2.3 + bi * 1.7) * 6);
        var flap = Math.sin(tt * 11 + bi * 2) > 0;
        R(bx, by, 2, 3, '#0b0514');
        if (flap) {
          R(bx - 4, by - 1, 4, 2, '#0b0514'); R(bx + 2, by - 1, 4, 2, '#0b0514');
          R(bx - 6, by - 2, 2, 1, '#0b0514'); R(bx + 4, by - 2, 2, 1, '#0b0514');
        } else {
          R(bx - 4, by + 1, 4, 2, '#0b0514'); R(bx + 2, by + 1, 4, 2, '#0b0514');
          R(bx - 6, by + 2, 2, 1, '#0b0514'); R(bx + 4, by + 2, 2, 1, '#0b0514');
        }
      }
      /* foreground ground */
      for (var gx2 = 0; gx2 < PW; gx2 += 8) {
        var gt = 164 + Math.round(Math.sin(gx2 * .04) * 3);
        R(gx2, gt, 8, PH - gt, '#140c24');
        R(gx2, gt, 8, 2, '#1e1334');
      }
      for (var gr = 0; gr < 12; gr++) R((gr * 47 + 5) % PW, 170 + (gr * 11) % 10, 8 + (gr * 5) % 12, 1, '#241838');
      /* graveyard on the left slope, in front of the foreground ground */
      [[132, 172, false], [150, 176, true], [178, 172, false], [194, 176, false]].forEach(function (gv, gi) {
        var gx = gv[0], gy = gv[1], tilt = gi % 2;
        R(gx, gy - 14 + tilt, 11, 16 - tilt, '#241a33');
        disc(gx + 5, gy - 14 + tilt, 5, '#241a33');
        R(gx + 2, gy - 12 + tilt, 2, 10, '#352847');
        R(gx + 5, gy - 11 + tilt, 3, 1, '#352847');
        R(gx + 4, gy - 7 + tilt, 8, 1, '#4a3b61');
        R(gx - 1, gy + 1, 13, 2, '#1b1228');
        R(gx - 4, gy + 2, 6, 2, '#1e1530');
      });
      R(152, 154, 2, 10, '#2c2140'); R(148, 158, 10, 2, '#2c2140');
      /* jack-o'-lanterns */
      jack(128, 177, 11, 8, tt, 0);
      jack(302, 176, 10, 7, tt, 1.7);
      jack(68, 175, 8, 6, tt, 3.1);
      /* low drifting fog */
      for (var m = 0; m < 5; m++) {
        var mx = ((m * 83 + tt * (1.6 + m * .5)) % (PW + 130)) - 65;
        ctx.globalAlpha = .07 + .02 * Math.sin(tt * .9 + m * 1.4);
        R(mx, 158 + m * 4, 98, 3, '#c4b5fd');
        R(mx + 24, 162 + m * 4, 50, 2, '#a78bfa');
        ctx.globalAlpha = 1;
      }
    }

    /* Spring: a sakura garden at golden dusk, a pagoda on the far hill,
       koi in the pond, a vermilion torii, stone lantern and drifting
       petals. Revamped from the old five-scene backdrop with a pond and
       koi so the scene has life at the bottom as well as the top. */
    function springScene(tt) {
      skyBand('#24143f', '#a23e72', '#ffc2d1', 112);
      drawStars(tt, 0, PW, 10, 40, '#f9a8d4');
      glowDisc(194, 98, 24, '#ffe4ef', .10);
      disc(194, 98, 12, '#ffe0ec');
      disc(194, 98, 7, '#fff0f5');
      peak(40, 122, 78, 15, '#73395c');
      peak(140, 122, 100, 20, '#7c3f63');
      peak(278, 122, 82, 16, '#8a4a6b');
      ctx.globalAlpha = .25;
      R(0, 115, PW, 2, '#ffd9e4');
      ctx.globalAlpha = 1;
      /* pagoda on the far hill */
      for (var i = 0; i < 3; i++) {
        var bw = 24 - i * 5, by = 118 - i * 12;
        R(146 - bw / 2, by - 11, bw, 11, '#4a2340');
        R(146 - bw / 2 - 6, by - 12, bw + 12, 3, '#2e1229');
        R(146 - bw / 2 - 8, by - 13, 3, 2, '#2e1229');
        R(146 + bw / 2 + 5, by - 13, 3, 2, '#2e1229');
        if (i === 0) {
          R(141, by - 8, 2, 4, Math.sin(tt * 2.4) > -.5 ? '#fbbf24' : '#fde68a');
          R(150, by - 8, 2, 4, '#fbbf24');
          glowDisc(147, by - 5, 10, '#fbbf24', .10);
          /* door centred between the two lit windows */
          R(144, by - 7, 5, 7, '#2e1229');
          R(145, by - 6, 3, 6, '#180a16');
          R(147, by - 3, 1, 1, '#f59e0b');
        }
        if (i === 1) R(145, by - 7, 2, 3, '#fbbf24');
      }
      R(145, 70, 2, 13, '#2e1229');
      R(144, 67, 4, 3, '#2e1229');
      /* grassy garden */
      R(0, 122, PW, 58, '#3e7a4d');
      for (var j = 0; j < 14; j++) R((j * 53 + 9) % PW, 128 + (j * 19) % 44, 10 + (j * 7) % 15, 3, j % 2 ? '#579c66' : '#356b43');
      R(0, 166, PW, 14, '#356b43');
      speckles(90, 128, 176, ['#ffb3c8', '#ff8fb3', '#ffd9e4', '#86efac', '#fde68a'], 2);
      /* koi pond */
      oval(198, 162, 62, 12, '#2c5a49');
      oval(198, 162, 59, 10, '#356680');
      oval(198, 162, 54, 8, '#2b5872');
      for (var rp = 0; rp < 4; rp++) {
        var ryo = 155 + rp * 4;
        var roff = (Math.floor(tt * 2) + rp * 5) % 20;
        R(154 + roff, ryo, 14, 1, rp % 2 ? '#4d86a3' : '#3f7896');
        R(232 - roff, ryo + 1, 10, 1, '#4d86a3');
      }
      for (var fp = 0; fp < 5; fp++) {
        var fpx = ((fp * 31 + tt * (2 + fp * .3)) % 80) + 156;
        var fpy = 156 + (fp * 3) % 10;
        R(fpx, fpy, 2, 1, fp % 2 ? '#ffb3c8' : '#ffd9e4');
      }
      var k1x = 196 + Math.sin(tt * .6) * 15, k1y = 160 + Math.round(Math.cos(tt * .8) * 2);
      R(k1x, k1y, 9, 3, '#f97316');
      R(k1x + 2, k1y, 4, 2, '#fff7ed');
      R(k1x - 3, k1y - 1, 3, 1, '#fb923c');
      R(k1x - 3, k1y + 2, 3, 1, '#fb923c');
      R(k1x + 7, k1y, 1, 1, '#431407');
      var k2x = 214 + Math.sin(tt * .5 + 2) * 12, k2y = 165 + Math.round(Math.cos(tt * .7 + 1) * 2);
      R(k2x, k2y, 8, 3, '#f8fafc');
      R(k2x + 2, k2y, 3, 2, '#fb923c');
      R(k2x - 3, k2y - 1, 3, 1, '#fecdd3');
      R(k2x - 3, k2y + 2, 3, 1, '#fecdd3');
      R(k2x + 6, k2y, 1, 1, '#1e293b');
      disc(244, 164, 3, '#22c55e');
      R(243, 163, 2, 1, '#166534');
      disc(160, 166, 2, '#16a34a');
      /* stone lantern by the pond */
      R(116, 173, 14, 3, '#9aa5ad');
      R(121, 164, 4, 9, '#9aa5ad');
      R(117, 155, 11, 9, '#aeb8bf');
      var lampC = Math.sin(tt * 5.3) > -.5 ? '#fde047' : '#fbbf24';
      R(121, 158, 4, 4, lampC);
      glowDisc(123, 160, 10, '#fbbf24', .12 + .03 * Math.sin(tt * 6));
      R(115, 151, 15, 4, '#8b959d');
      R(122, 147, 2, 4, '#8b959d');
      R(121, 146, 4, 1, '#8b959d');
      /* vermilion torii gate on the right bank */
      R(262, 158, 10, 3, '#9aa5ad');
      R(294, 158, 10, 3, '#9aa5ad');
      R(264, 104, 6, 55, '#9e2b25');
      R(296, 104, 6, 55, '#9e2b25');
      R(268, 104, 2, 55, '#7f1d1d');
      R(300, 104, 2, 55, '#7f1d1d');
      R(256, 100, 54, 5, '#b91c1c');
      R(260, 95, 46, 5, '#b91c1c');
      R(254, 94, 6, 4, '#b91c1c');
      R(306, 94, 6, 4, '#b91c1c');
      R(267, 114, 32, 4, '#9e2b25');
      R(281, 105, 4, 9, '#9e2b25');
      /* stepping stones from the gate across the pond edge */
      for (var s2 = 0; s2 < 6; s2++) {
        var px = 282 - s2 * 13, py = 162 + s2 * 3;
        R(px, py, 11, 3, '#cbb59a');
        R(px + 1, py, 7, 1, '#e2d4c0');
      }
      /* big sakura trunk and branches; every branch ends inside a crown disc */
      for (var b = 0; b < 18; b++) R(72 + Math.floor(b * .4), 156 - b * 4, Math.max(2, 7 - Math.floor(b / 4)), 4, '#4a2c28');
      branch(76, 104, 2, -2, 5, '#4a2c28', 2);
      branch(74, 100, -1, -2, 5, '#4a2c28', 2);
      branch(78, 98, 1, -2, 6, '#4a2c28', 2);
      branch(73, 96, -1, -2, 6, '#4a2c28', 2);
      R(204, 98, 5, 52, '#4a2c28');
      branch(206, 110, 1, -2, 4, '#4a2c28', 2);
      branch(206, 108, -1, -1, 4, '#4a2c28', 2);
      R(38, 102, 4, 28, '#4a2c28');
      branch(40, 104, 1, -2, 3, '#4a2c28', 2);
      /* solid blossom masses under the speckle blobs */
      [[84, 60, 25, '#c75b82'], [62, 58, 18, '#d96b97'], [104, 62, 19, '#c75b82'],
       [50, 72, 15, '#d96b97'], [88, 78, 17, '#c75b82'], [118, 72, 14, '#d96b97'],
       [72, 42, 13, '#d96b97'], [98, 46, 13, '#c75b82'], [42, 82, 10, '#d96b97'],
       [206, 84, 13, '#c75b82'], [196, 88, 9, '#d96b97'], [216, 84, 9, '#d96b97'],
       [42, 96, 15, '#c75b82'], [30, 100, 10, '#d96b97'], [52, 96, 9, '#d96b97']].forEach(function (d) {
        disc(d[0], d[1], d[2], d[3]);
      });
      fx.canopy.forEach(function (bw2) { R(bw2.x, bw2.y, bw2.s, bw2.s, bw2.c); });
      /* birds: shallow pixel gulls, not dashes */
      for (var bd = 0; bd < 2; bd++) {
        var bx = ((tt * 7 + bd * 120) % (PW + 60)) - 30;
        var by = 24 + bd * 13 + Math.sin(tt * 1.4 + bd * 2) * 3;
        [[0, 1], [1, 0], [2, -1], [3, 0], [4, 1]].forEach(function (o) {
          R(bx + o[0], by + o[1], 1, 1, '#33182e');
        });
      }
    }

    /* Summer: a bright beach with rolling waves, a sailboat and island
       lighthouse on the horizon, drifting clouds, gulls, a striped
       umbrella, a palm, sandcastle, bucket and starfish. */
    function summerScene(tt) {
      /* seagulls */
      for (var gi = 0; gi < 3; gi++) {
        var gx = 62 + ((tt * 9 + gi * 96) % 248);
        var gy = 26 + gi * 11 + Math.round(Math.sin(tt * 1.7 + gi * 2) * 3);
        var up = Math.sin(tt * 9 + gi * 1.8) > 0;
        ctx.globalAlpha = gx < 68 ? .4 : .72;
        if (up) {
          R(gx - 3, gy - 1, 3, 1, '#0f172a');
          R(gx, gy, 2, 1, '#0f172a');
          R(gx + 2, gy - 1, 3, 1, '#0f172a');
        } else {
          R(gx - 3, gy + 1, 3, 1, '#0f172a');
          R(gx, gy, 2, 1, '#0f172a');
          R(gx + 2, gy + 1, 3, 1, '#0f172a');
        }
        ctx.globalAlpha = 1;
      }
      skyBand('#0284c7', '#38bdf8', '#dff6ff', 104);
      /* sun top-right with connected short rays */
      glowDisc(288, 27, 24, '#fde047', .14);
      disc(288, 27, 12, '#fde047');
      disc(288, 27, 8, '#fef9c3');
      [[0, -1], [.7, -.7], [1, 0], [.7, .7], [0, 1], [-.7, .7], [-1, 0], [-.7, -.7]].forEach(function (d, i) {
        if ((Math.floor(tt * 1.4) + i) % 3 === 0) return;
        [14, 16, 18].forEach(function (s) {
          R(288 + Math.round(d[0] * s) - 1, 27 + Math.round(d[1] * s) - 1, 2, 2, '#fde047');
        });
      });
      /* clouds */
      for (var ci = 0; ci < fx.clouds.length; ci++) {
        var cl = fx.clouds[ci];
        var cx = ((cl.x + tt * cl.v) % (PW + 140)) - 70;
        ctx.globalAlpha = cx < 74 ? Math.max(.25, Math.min(1, (cx + 20) / 80)) : 1;
        drawCloud(cx, cl.y, cl.sc * .85, '#ffffff', '#bae6fd');
        ctx.globalAlpha = 1;
      }
      /* distant island with its lighthouse standing squarely on the summit */
      peak(140, 104, 32, 12, '#0e7490');
      peak(152, 104, 20, 7, '#0c6880');
      R(135, 97, 13, 3, '#475569');
      R(133, 99, 17, 2, '#64748b');
      for (var lhy = 72; lhy <= 97; lhy++) {
        var lht = (lhy - 72) / 25;
        var lhw = Math.round(4 + lht * 5);
        var lhx = 141 - Math.floor(lhw / 2);
        var lhBand = (lhy >= 82 && lhy <= 86) || (lhy >= 91 && lhy <= 93);
        R(lhx, lhy, lhw, 1, lhBand ? '#dc2626' : '#f8fafc');
        R(lhx + lhw - 1, lhy, 1, 1, lhBand ? '#991b1b' : '#cbd5e1');
      }
      /* gallery, glowing lantern room and red dome */
      R(135, 70, 13, 2, '#334155');
      R(136, 69, 11, 1, '#64748b');
      R(137, 62, 9, 2, '#334155');
      R(138, 64, 7, 5, '#fde047');
      R(140, 64, 3, 5, '#fef9c3');
      R(138, 64, 1, 5, '#334155'); R(144, 64, 1, 5, '#334155');
      R(140, 64, 1, 5, '#334155');
      peak(141, 62, 5, 5, '#b91c1c');
      R(140, 56, 2, 2, '#7f1d1d');
      disc(141, 56, 1, '#fbbf24');
      glowDisc(141, 66, 15, '#fde68a', .18 + .04 * Math.sin(tt * 3));
      /* twin sweeps of light reaching out over the water */
      ctx.globalAlpha = .14 + .04 * Math.sin(tt * 4);
      for (var bm = 0; bm < 11; bm++) {
        var bsw = Math.round(Math.sin(tt * .8) * bm * .25);
        R(146 + bm * 3, 65 + bsw, 3, 2 + Math.floor(bm * .4), '#fef9c3');
        R(132 - bm * 3, 65 - bsw, 3, 2 + Math.floor(bm * .4), '#fef9c3');
      }
      ctx.globalAlpha = 1;
      /* sailboat drifting slowly */
      var bx = 196 + Math.round(Math.sin(tt * .3) * 8);
      var by = 104 + Math.round(Math.sin(tt * 1.6));
      for (var si = 0; si < 11; si++) R(bx + 8, by - 17 + si, 1 + Math.floor(si * .65), 1, si % 4 === 0 ? '#e0f2fe' : '#f8fafc');
      for (var ji = 0; ji < 7; ji++) R(bx + 6 - Math.floor(ji * .7), by - 13 + ji, 2, 1, '#fde68a');
      R(bx + 7, by - 18, 1, 16, '#78350f');
      R(bx + 8, by - 18, 4, 2, '#ef4444');
      R(bx - 1, by - 2, 19, 3, '#7c2d12');
      R(bx + 1, by - 4, 15, 2, '#9a3412');
      R(bx + 2, by + 1, 13, 1, '#5b1f0d');
      /* sea with animated glitter bands */
      R(0, 104, PW, 36, '#0891b2');
      R(0, 104, PW, 2, '#0e7d99');
      R(0, 119, PW, 3, '#0e7d99');
      R(0, 132, PW, 6, '#0b6e86');
      [107, 113, 120, 127, 133].forEach(function (row, ri) {
        var off = (Math.floor(tt * 3) + row) % 10, j = 0;
        for (var x = -10 + off; x < PW; x += 28, j++) {
          if ((j * 7 + ri) % 5 === 0) continue;
          R(x + (j % 3), row + ((j * 5) % 3) - 1, 3 + ((j * 3 + row) % 6), 2, (j % 3 === 0) ? '#38bdf8' : '#67e8f9');
        }
      });
      /* foam where the surf meets the sand */
      R(0, 138, PW, 2, '#e0f7fa');
      for (var fo = 0; fo < 14; fo++) {
        var fxx = ((fo * 29 + Math.floor(tt * 3) * 4) % (PW + 20)) - 10;
        R(fxx, 135 - (fo % 2), 10 + (fo * 3) % 10, 2, fo % 3 === 0 ? '#ffffff' : '#bae6fd');
      }
      /* sandy beach */
      R(0, 140, PW, 40, '#fde68a');
      R(0, 140, PW, 4, '#fcd34d');
      R(0, 164, PW, 16, '#fbbf24');
      ctx.globalAlpha = .35;
      for (var sd = 0; sd < 14; sd++) R((sd * 47 + 9) % PW, 146 + (sd * 13) % 28, 8 + (sd * 5) % 14, 2, '#f59e0b');
      ctx.globalAlpha = 1;
      speckles(50, 146, 178, ['#fef3c7', '#f59e0b', '#ffffff'], 1);
      /* umbrella on the left */
      ctx.globalAlpha = .3;
      oval(80, 178, 26, 4, '#b45309');
      ctx.globalAlpha = 1;
      R(73, 146, 2, 34, '#78716c');
      R(74, 146, 1, 34, '#a8a29e');
      for (var row = 0; row < 9; row++) {
        var ww = 10 + row * 5, y0 = 140 + row * 2, x0 = 76 - ww / 2;
        for (var x2 = x0; x2 < x0 + ww; x2 += 7) {
          R(x2, y0, 7, 2, (Math.floor((x2 - x0) / 7) % 2 === 0) ? '#ef4444' : '#f8fafc');
        }
      }
      R(74, 137, 4, 4, '#f59e0b');
      R(73, 158, 6, 2, '#fbbf24');
      /* bucket and spade */
      R(90, 166, 14, 11, '#ef4444');
      R(89, 164, 16, 3, '#dc2626');
      R(91, 162, 12, 3, '#fde68a');
      R(96, 158, 2, 5, '#9ca3af');
      R(108, 163, 2, 13, '#d97706');
      R(106, 159, 6, 5, '#f59e0b');
      /* sandcastle */
      ctx.globalAlpha = .28;
      oval(236, 172, 20, 3, '#b45309');
      ctx.globalAlpha = 1;
      R(222, 158, 26, 13, '#e0b45c');
      R(220, 150, 8, 21, '#d6a84f');
      R(246, 151, 8, 20, '#d6a84f');
      R(231, 148, 11, 23, '#eac36f');
      R(219, 148, 3, 3, '#d6a84f'); R(225, 148, 3, 3, '#d6a84f'); R(220, 146, 2, 3, '#d6a84f');
      R(245, 149, 3, 3, '#d6a84f'); R(251, 149, 3, 3, '#d6a84f'); R(250, 147, 2, 3, '#d6a84f');
      R(230, 146, 3, 3, '#eac36f'); R(235, 146, 3, 3, '#eac36f'); R(240, 146, 3, 3, '#eac36f');
      R(235, 164, 4, 7, '#92400e');
      disc(237, 164, 2, '#92400e');
      R(225, 162, 3, 4, '#92400e'); R(243, 162, 3, 4, '#92400e');
      R(233, 140, 1, 8, '#78350f'); R(234, 140, 6, 3, '#ef4444');
      R(236, 134, 1, 7, '#eac36f'); R(237, 134, 5, 3, '#22c55e');
      R(222, 152, 6, 2, '#c99a44'); R(246, 153, 8, 2, '#c99a44');
      /* starfish and shell in the sand */
      disc(270, 174, 2, '#fb7185');
      R(270, 169, 1, 4, '#fb7185'); R(270, 176, 1, 4, '#fb7185');
      R(265, 174, 4, 1, '#fb7185'); R(272, 174, 4, 1, '#fb7185');
      R(266, 170, 2, 2, '#fb7185'); R(273, 170, 2, 2, '#fb7185');
      R(269, 173, 2, 2, '#fecdd3');
      disc(182, 176, 3, '#fef3c7');
      R(180, 176, 5, 1, '#f59e0b');
      R(182, 174, 1, 4, '#f59e0b');
      /* palm tree on the right */
      var topX = 276, topY = 104;
      ctx.globalAlpha = .25;
      oval(282, 178, 24, 4, '#78350f');
      ctx.globalAlpha = 1;
      for (var i = 0; i < 25; i++) {
        var tx = topX + Math.round((1 - i / 25) * 12 + Math.sin(i * .3) * 3 * (1 - i / 25));
        R(tx - 2, 176 - i * 3, 5, 4, i % 2 ? '#92400e' : '#b45309');
        if (i % 4 === 0) R(tx - 2, 176 - i * 3, 1, 4, '#78350f');
      }
      [[-1, -.55], [-.8, -.9], [-.35, -1], [.25, -1], [.75, -.85], [1, -.5], [1.05, -.15]].forEach(function (d) {
        var droop = Math.abs(d[0]) > .7 ? .22 : .08;
        for (var s2 = 0; s2 < 17; s2++) {
          R(topX + d[0] * s2 * 2, topY + d[1] * s2 * 2 + Math.floor(s2 * s2 * droop), 3, 2,
            s2 % 3 === 0 ? '#4ade80' : (s2 % 3 === 1 ? '#16a34a' : '#22c55e'));
        }
      });
      R(topX - 4, topY + 2, 4, 4, '#78350f');
      R(topX + 2, topY + 3, 4, 4, '#92400e');
      R(topX - 2, topY - 2, 3, 3, '#a16207');
    }

    /* Autumn: golden-hour maple trees, a round hay bale, pumpkins, a
       fence, geese crossing the sky and leaves tumbling down. */
    function autumnScene(tt) {
      function pumpkin(cx, cy, rx, ry, c, d, hi) {
        oval(cx, cy, rx, ry, c);
        oval(cx - 1, cy - 1, Math.max(1, rx - 3), Math.max(1, ry - 2), hi);
        R(cx - Math.round(rx * .45), cy - ry + 2, 1, ry * 2 - 4, d);
        R(cx + Math.round(rx * .45), cy - ry + 2, 1, ry * 2 - 4, d);
        R(cx - 1, cy - ry - 3, 2, 4, '#166534');
        R(cx, cy - ry - 4, 3, 1, '#166534');
        R(cx - 2, cy - ry + 1, 1, 2, '#fef3c7');
      }
      skyBand('#2a1240', '#93321b', '#fbbf24', 108);
      glowDisc(206, 90, 24, '#fdba74', .12);
      disc(206, 90, 13, '#fdba74');
      disc(206, 90, 9, '#ffedd5');
      /* thin sunset clouds */
      for (var c = 0; c < 3; c++) {
        var ccx = ((c * 107 + tt * (1.4 + c * .5)) % (PW + 120)) - 55;
        ctx.globalAlpha = .38;
        R(ccx, 50 + c * 10, 62, 2, c % 2 ? '#fb7185' : '#fda4af');
        R(ccx + 18, 53 + c * 10, 38, 1, '#fdba74');
        ctx.globalAlpha = 1;
      }
      peak(70, 124, 96, 22, '#6b2410');
      peak(200, 124, 118, 26, '#7c2d12');
      peak(300, 124, 78, 18, '#5f1d0a');
      /* little barn and silo on the far right horizon */
      R(288, 100, 5, 22, '#6b7280');
      disc(290, 100, 3, '#9ca3af');
      R(292, 104, 20, 16, '#7f1d1d');
      peak(302, 104, 12, 8, '#3b1008');
      R(299, 112, 6, 8, '#7c2d12');
      R(295, 108, 3, 4, '#fde68a');
      /* fields */
      R(0, 124, PW, 56, '#7a3f12');
      for (var j = 0; j < 16; j++) R((j * 59 + 7) % PW, 128 + (j * 17) % 46, 8 + (j * 7) % 16, 2, ['#92400e', '#b45309', '#713f12', '#a16207'][j % 4]);
      speckles(76, 128, 178, ['#dc2626', '#ea580c', '#f59e0b', '#facc15'], 2);
      /* fence across the midground */
      for (var fx2 = 8; fx2 < PW; fx2 += 26) {
        R(fx2, 149, 4, 14, '#57300c');
        R(fx2, 149, 1, 14, '#6f4012');
      }
      R(0, 154, PW, 2, '#57300c');
      R(0, 159, PW, 2, '#57300c');
      /* maple trunks and branches */
      [52, 154, 262].forEach(function (tx) {
        for (var i = 0; i < 34; i++) {
          var tw = Math.max(3, 10 - Math.floor(i / 4));
          R(tx - Math.floor(tw / 2), 176 - i * 3, tw, 3, '#451a03');
          R(tx - Math.floor(tw / 2), 176 - i * 3, 1, 3, '#5c2a0a');
        }
        branch(tx, 104, 1, -2, 6, '#451a03', 2);
        branch(tx, 100, -1, -2, 6, '#451a03', 2);
        branch(tx, 96, 2, -1, 4, '#451a03', 2);
      });
      /* leaf piles at the roots */
      [[52, 177], [154, 179], [262, 176]].forEach(function (lp, li) {
        oval(lp[0], lp[1], 17, 4, li % 2 ? '#92400e' : '#b45309');
        for (var k = 0; k < 6; k++) R(lp[0] - 12 + k * 5, lp[1] - 2 + (k % 2), 3, 2, ['#dc2626', '#f59e0b', '#ea580c', '#facc15'][k % 4]);
      });
      /* crowns and leaf speckles */
      fx.crown.forEach(function (d) { disc(d.x, d.y, d.r, d.c); });
      fx.canopy.forEach(function (bw2) {
        R(bw2.x, bw2.y, bw2.s, bw2.s, bw2.c);
        if (bw2.s >= 5) R(bw2.x, bw2.y + bw2.s - 1, bw2.s, 1, bw2.dark);
      });
      /* blocky cube hay bale on the left, twine-bound */
      ctx.globalAlpha = .28;
      oval(120, 175, 21, 3, '#3b1008');
      ctx.globalAlpha = 1;
      /* right face */
      for (var hc = 1; hc <= 7; hc++) {
        R(126 + hc, 154 - hc, 1, 21, hc % 2 ? '#ca8a04' : '#a16207');
        if (hc % 3 === 0) R(126 + hc, 160 - hc, 1, 2, '#fde047');
      }
      /* front face */
      R(102, 155, 25, 20, '#eab308');
      R(102, 155, 25, 1, '#fde047');
      R(102, 173, 25, 2, '#ca8a04');
      for (var hx = 0; hx < 9; hx++) {
        R(104 + (hx * 7) % 21, 158 + (hx * 5) % 13, 2, 1, hx % 2 ? '#fef08a' : '#ca8a04');
      }
      /* top face */
      for (var hr = 0; hr < 8; hr++) {
        R(102 + hr, 154 - hr, 25, 1, hr % 3 === 0 ? '#facc15' : '#fde047');
        R(102 + hr, 154 - hr, 2, 1, '#fef08a');
      }
      /* twine wrapping over front and top */
      R(111, 155, 2, 20, '#b45309');
      R(122, 155, 2, 20, '#b45309');
      R(111, 155, 1, 20, '#fbbf24');
      R(122, 155, 1, 20, '#fbbf24');
      for (var tr2 = 0; tr2 < 7; tr2++) {
        R(111 + tr2, 154 - tr2, 1, 1, '#b45309');
        R(122 + tr2, 154 - tr2, 1, 1, '#b45309');
      }
      /* pumpkins in the foreground corners */
      pumpkin(82, 172, 12, 9, '#f97316', '#c2410c', '#fb923c');
      pumpkin(100, 176, 8, 6, '#ea580c', '#9a3412', '#fdba74');
      pumpkin(70, 178, 6, 4, '#f59e0b', '#b45309', '#fde68a');
      pumpkin(292, 172, 12, 9, '#f97316', '#c2410c', '#fb923c');
      pumpkin(308, 176, 8, 6, '#ea580c', '#9a3412', '#fdba74');
      pumpkin(278, 178, 6, 4, '#f59e0b', '#b45309', '#fde68a');
      /* geese in a loose V, flapping across the sky */
      var gx = ((tt * 9 + 20) % (PW + 160)) - 70;
      var gy = 46 + Math.round(Math.sin(tt * .5) * 4);
      [[0, 0], [-10, 6], [10, 6], [-20, 12], [20, 12], [-30, 18], [30, 18]].forEach(function (o, i) {
        var bx = gx + o[0], by = gy + o[1] + Math.round(Math.sin(tt * 2 + i) * 1.2);
        var up = Math.sin(tt * 8 + i * .9) > 0;
        if (up) {
          R(bx - 2, by - 1, 2, 1, '#451a03');
          R(bx, by, 1, 1, '#451a03');
          R(bx + 1, by - 1, 2, 1, '#451a03');
        } else {
          R(bx - 2, by + 1, 2, 1, '#451a03');
          R(bx, by, 1, 1, '#451a03');
          R(bx + 1, by + 1, 2, 1, '#451a03');
        }
        R(bx, by, 1, 1, '#451a03');
      });
    }

    var SCENES = {
      winter: winterScene, spring: springScene, summer: summerScene, autumn: autumnScene,
      newyear: newyearScene, orthodoxxmas: orthodoxxmasScene, lunarnewyear: lunarnewyearScene,
      valentines: valentinesScene, stpatrick: stpatrickScene, aprilfools: aprilfoolsScene,
      easter: easterScene, cincodemayo: cincodemayoScene, europeday: europedayScene,
      childrensday: childrensdayScene, july4: july4Scene,
      obon: obonScene, memorial911: memorial911Scene, halloween: halloweenScene,
      stnicholas: stnicholasScene, christmaseve: christmaseveScene, christmas: christmasScene
    };

    function draw(tt) {
      ctx.clearRect(0, 0, PW, PH);
      var fn = SCENES[season];
      if (!fn) return;
      fn(tt);
      /* Christmas is indoors: its snow is drawn inside the window pane by
         the scene itself, never across the room. */
      if (season !== 'christmas') drawParts(tt);
    }

    function setSeason(s) {
      season = s || '';
      if (!ctx) return;
      if (!season) {
        t = 0;
        ctx.clearRect(0, 0, PW, PH);
      } else {
        buildFX(season);
        t = reduce ? 2.3 : t;
        draw(t);
      }
      if (typeof field !== 'undefined' && field && field.clear) field.clear();
    }

    function frame(now) {
      requestAnimationFrame(frame);
      if (!season || document.hidden) { last = now; return; }
      if (now - last < 110) return; /* ~9fps: pixel art steps, it does not glide */
      var dt = Math.min(.5, (now - last) / 1000 || 0.11);
      last = now;
      t += dt;
      draw(t);
    }

    return {
      init: function () {
        if (!ctx) return;
        cv.width = PW;
        cv.height = PH;
        ctx.imageSmoothingEnabled = false;
        if (!reduce) requestAnimationFrame(frame);
      },
      setSeason: setSeason,
      season: function () { return season; }
    };
  })();

  /* ── deep field: round stars, not rain ─────────────────────────────── */

  var sky = (function () {
    var cv = $('#sky');
    var ctx = cv && cv.getContext('2d');
    var TAU = Math.PI * 2;
    var reduce = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    var w = 0, h = 0, dpr = 1, stars = [], meteor = null;
    var nextMeteor = 0, prev = 0, focus = false;
    var glow = null;

    function makeGlow() {
      var c = document.createElement('canvas');
      c.width = c.height = 64;
      var g = c.getContext('2d');
      var rg = g.createRadialGradient(32, 32, 0, 32, 32, 32);
      rg.addColorStop(0, 'rgba(206,232,255,0.85)');
      rg.addColorStop(0.35, 'rgba(170,215,255,0.22)');
      rg.addColorStop(1, 'rgba(170,215,255,0)');
      g.fillStyle = rg;
      g.fillRect(0, 0, 64, 64);
      return c;
    }
    function resize() {
      dpr = Math.min(2, window.devicePixelRatio || 1);
      w = window.innerWidth;
      h = window.innerHeight;
      cv.width = Math.round(w * dpr);
      cv.height = Math.round(h * dpr);
      cv.style.width = w + 'px';
      cv.style.height = h + 'px';
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      build();
      paint(0);
      nextMeteor = performance.now() + 5000 + Math.random() * 5000;
    }
    function build() {
      var n = clamp(Math.round(w * h / 10500), 80, 260);
      stars = [];
      for (var i = 0; i < n; i++) {
        var z = Math.random();
        var roll = Math.random();
        var hero = roll < 0.035;
        var bright = !hero && roll < 0.10;
        stars.push({
          x: Math.random() * w,
          y: Math.random() * h,
          r: 0.35 + z * 1.0 + (hero ? 1.5 : bright ? 0.7 : 0),
          a: 0.16 + z * 0.40 + (hero ? 0.34 : bright ? 0.20 : 0),
          ph: Math.random() * TAU,
          tw: 0.35 + Math.random() * 0.9,
          vx: -(0.8 + z * 2.6) * 0.55,
          vy: (0.4 + z * 1.6) * 0.34,
          halo: hero || bright,
          hero: hero
        });
      }
    }
    function paint(t) {
      ctx.clearRect(0, 0, w, h);
      ctx.fillStyle = '#cfe3ff';
      for (var i = 0; i < stars.length; i++) {
        var s = stars[i];
        var a = s.a * (0.74 + 0.26 * Math.sin(t * s.tw + s.ph));
        if (a <= 0.01) continue;
        ctx.globalAlpha = a;
        ctx.beginPath();
        ctx.arc(s.x, s.y, s.r, 0, TAU);
        ctx.fill();
        if (s.halo) {
          var d = s.r * (s.hero ? 16 : 9);
          ctx.globalAlpha = a * (s.hero ? 0.75 : 0.5);
          ctx.drawImage(glow, s.x - d / 2, s.y - d / 2, d, d);
        }
      }
      ctx.globalAlpha = 1;
    }
    function spawnMeteor(now) {
      var ang = 0.42 + Math.random() * 0.32;
      var r = $('#shell').getBoundingClientRect();
      var leftBand = Math.max(0, r.left);
      var rightBand = Math.max(0, w - r.right);
      var x, y, dir;
      if (Math.max(leftBand, rightBand) > 70) {
        var useLeft = leftBand >= rightBand;
        var band = (useLeft ? leftBand : rightBand) - 24;
        x = useLeft ? 14 + Math.random() * band : r.right + 10 + Math.random() * band;
        y = h * (0.04 + Math.random() * 0.44);
        dir = useLeft ? 1 : -1;
      } else if (r.top > 90) {
        x = Math.random() * w;
        y = Math.random() * (r.top - 40);
        dir = 1;
      } else {
        nextMeteor = now + 9000 + Math.random() * 9000;
        return;
      }
      meteor = {
        x: x, y: y,
        dx: dir * Math.cos(ang), dy: Math.sin(ang),
        len: 58 + Math.random() * 54,
        speed: 520 + Math.random() * 240,
        life: 0, ttl: 0.7 + Math.random() * 0.3
      };
      nextMeteor = now + 7000 + Math.random() * 9000;
    }
    function drawMeteor(dt) {
      if (!meteor) return;
      meteor.life += dt;
      if (meteor.life >= meteor.ttl) { meteor = null; return; }
      var m = meteor;
      m.x += m.dx * m.speed * dt;
      m.y += m.dy * m.speed * dt;
      var k = 1 - m.life / m.ttl;
      var tx = m.x - m.dx * m.len, ty = m.y - m.dy * m.len;
      var g = ctx.createLinearGradient(m.x, m.y, tx, ty);
      g.addColorStop(0, 'rgba(232,248,255,' + (0.90 * k).toFixed(3) + ')');
      g.addColorStop(0.22, 'rgba(150,220,255,' + (0.30 * k).toFixed(3) + ')');
      g.addColorStop(1, 'rgba(150,220,255,0)');
      ctx.strokeStyle = g;
      ctx.lineWidth = 1.3;
      ctx.lineCap = 'round';
      ctx.beginPath();
      ctx.moveTo(m.x, m.y);
      ctx.lineTo(tx, ty);
      ctx.stroke();
      ctx.globalAlpha = k;
      ctx.drawImage(glow, m.x - 7, m.y - 7, 14, 14);
      ctx.globalAlpha = 1;
    }
    function frame(now) {
      requestAnimationFrame(frame);
      if (document.hidden || focus) return;
      if (now - prev < 33) return;
      var dt = Math.min(0.1, (now - prev) / 1000 || 0.033);
      prev = now;
      var t = now / 1000;
      for (var i = 0; i < stars.length; i++) {
        var s = stars[i];
        s.x += s.vx * dt;
        s.y += s.vy * dt;
        if (s.x < -8) { s.x = w + 8; s.y = Math.random() * h; }
        if (s.y > h + 8) { s.y = -8; s.x = Math.random() * w; }
      }
      paint(t);
      if (!meteor && now >= nextMeteor) spawnMeteor(now);
      drawMeteor(dt);
    }
    return {
      init: function () {
        if (!ctx) return;
        glow = makeGlow();
        var rt = 0;
        window.addEventListener('resize', function () {
          clearTimeout(rt);
          rt = setTimeout(function () {
            resize();
            if (document.body.classList.contains('drawer-open')) openDrawer();
          }, 160);
        });
        resize();
        if (!reduce) requestAnimationFrame(frame);
      },
      freeze: function (on) { focus = !!on; }
    };
  })();

  /* ── wiring ────────────────────────────────────────────────────────── */

  function wire() {
    /* The macOS titlebar's three lights are the window controls. In the Wails
       window they are real; in a plain browser (headless mode, the verify
       harness) there is no window, so they stay inert. */
    function windowCtl(op) {
      if (!window.runtime) return;
      if (op === 'quit') {
        /* The window closes before the snapshot comes back, so there is
           nothing to render and no reply worth waiting for. */
        fetch('/api/act', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ op: 'quit' })
        }).catch(function () {});
        return;
      }
      act(op);
    }
    $('#winClose').addEventListener('click', function () { flushDraft(); windowCtl('quit'); });
    $('#winMin').addEventListener('click', function () { windowCtl('minimise'); });
    $('#winMax').addEventListener('click', function () { windowCtl('maximise'); });
    /* Wails does not forward a second caption click, so double-clicking bare
       titlebar space zooms the window from here. */
    $('#titlebar').addEventListener('dblclick', function (e) {
      if (e.target.closest('button, .seg')) return;
      windowCtl('maximise');
    });

    $('#modeSeg').addEventListener('click', function (e) {
      var b = e.target.closest('button[data-mode]');
      if (b) act('mode', b.dataset.mode);
    });
    $('#effortValue').addEventListener('click', function () {
      var order = ['low', 'med', 'high', 'xhigh', 'max'];
      var allowed = (S.modelEfforts && S.modelEfforts.length)
        ? order.filter(function (id) { return S.modelEfforts.indexOf(id) >= 0; })
        : order;
      if (!allowed.length) allowed = order;
      var next = allowed[(allowed.indexOf(S.effort) + 1) % allowed.length];
      act('effort', next);
    });
    $('#modelValue').addEventListener('click', function () { openOverlay('picker'); });
    $('#livePill').addEventListener('click', function () { openOverlay('picker'); });
    $('#pathBtn').addEventListener('click', function () {
      if (document.body.classList.contains('drawer-open')) closeDrawer(); else openDrawer();
    });
    $('#drawerToggle').addEventListener('click', function () {
      if (document.body.classList.contains('drawer-open')) closeDrawer(); else openDrawer();
    });
    $('#drawerClose').addEventListener('click', closeDrawer);

    $('#policyBtn').addEventListener('click', function () { openOverlay('policy'); });
    $('#pickerApply').addEventListener('click', function () {
      rememberModelSelection();
      closeOverlay();
      act('apply');
    });
    $('#btnSearch').addEventListener('click', function () { openOverlay('search'); });
    $('#btnHelp').addEventListener('click', function () { openOverlay('help'); });
    $('#btnSpeed').addEventListener('click', function () { openOverlay('speed'); });
    /* GO goes straight to the Go slash handler (act, not runCommand) so the
       gauge stays open and watches S.speed fill in. */
    $('#speedGo').addEventListener('click', function () { act('slash', '/speedtest'); });
    $('#btnWorkspace').addEventListener('click', function () { openOverlay('workspace'); });
    $('#btnSettings').addEventListener('click', function () { openOverlay('settings'); });
    /* Skill rows in Settings and in the skills picker: one delegated
       listener each, attached here once. The renders run every poll and
       their DOM is cached, so per-render addEventListener calls stacked
       up until one click fired act() dozens of times. */
    $('#setSkillList').addEventListener('click', function (ev) {
      var rm = ev.target.closest('[data-skill-remove]');
      if (rm) { act('skill-remove', rm.dataset.skillRemove); return; }
      var li = ev.target.closest('[data-skill-use]');
      if (li) act('skill', li.dataset.skillUse);
    });
    $('#skillPicker').addEventListener('click', function (ev) {
      var li = ev.target.closest('[data-skill-use]');
      if (li) { act('skill', li.dataset.skillUse); closeOverlay(); }
    });
    $('#skillPicker').addEventListener('keydown', function (ev) {
      var li = ev.target.closest('[data-skill-use]');
      if (li && (ev.key === 'Enter' || ev.key === ' ')) {
        ev.preventDefault();
        act('skill', li.dataset.skillUse);
        closeOverlay();
      }
    });
    /* Bundle installs: delegated once, like the skill rows above. */
    $('#bundlesList').addEventListener('click', function (ev) {
      var b = ev.target.closest('[data-bundle-install]');
      if (b && !b.disabled) act('bundle-install', b.dataset.bundleInstall);
    });
    $('#composerMode').addEventListener('click', function () { openOverlay('skills'); });
    $('#skillsManage').addEventListener('click', function () { openOverlay('settings'); });
    $('#btnMusic').addEventListener('click', musicToggle);
    $('#btnMusic').addEventListener('contextmenu', function (e) {
      e.preventDefault();
      openVolume(e.clientX, e.clientY);
    });
    $('#volClose').addEventListener('click', closeVolume);
    $('#volMute').addEventListener('click', musicToggle);
    $('#volRange').addEventListener('input', function () { musicSetVolume(Number(this.value), false); });
    $('#volRange').addEventListener('change', function () { musicSetVolume(Number(this.value), true); });
    $('#musicOpenFolder').addEventListener('click', musicOpenFolder);
    $('#musicImportBtn').addEventListener('click', musicImport);
    $('#musicImportUrl').addEventListener('keydown', function (e) {
      if (e.key === 'Enter') { e.preventDefault(); musicImport(); }
    });
    $('#musicLib').addEventListener('click', function (ev) {
      var del = ev.target.closest('[data-music-del]');
      if (del) { ev.stopPropagation(); musicDelete(del.dataset.musicDel); return; }
      var row = ev.target.closest('[data-music-play]');
      if (row) musicSetTrack(row.dataset.musicPlay, true);
    });
    document.addEventListener('click', function (e) {
      if (!e.target.closest('#volPop') && !e.target.closest('#btnMusic')) closeVolume();
    });

    /* Settings is saved as a whole object: the screen shows every setting,
       so a change cannot silently drop one it does not display. */
    $('#setTheme').addEventListener('click', function (e) {
      var b = e.target.closest('button[data-theme]');
      if (b) { saveSettings({ theme: b.dataset.theme }); renderSettings(); }
    });
    $('#setAccent').addEventListener('input', function () {
      applyAccent(this.value);
      setValue('#setAccentHex', this.value);
    });
    $('#setAccent').addEventListener('change', function () { saveSettings({ accent: this.value }); });
    $('#setAccentHex').addEventListener('change', function () {
      var v = this.value.trim();
      if (/^#[0-9a-f]{6}$/i.test(v)) { applyAccent(v); saveSettings({ accent: v }); }
      else { this.value = settingsOf().accent || '#22d3ee'; }
    });
    $('#setFont').addEventListener('input', function () {
      document.documentElement.style.setProperty('--composer-font', this.value + 'px');
      setText('#setFontOut', this.value + 'px');
    });
    $('#setFont').addEventListener('change', function () { saveSettings({ fontSize: Number(this.value) }); });
    $('#setCompact').addEventListener('change', function () { saveSettings({ compact: this.checked }); });
    $('#setFinishSound').addEventListener('change', function () {
      saveSettings({ finishSound: this.checked });
      /* OS notifications need permission; ask while this click is the
         user activation that allows the prompt. */
      if (this.checked && window.Notification && Notification.permission === 'default') {
        try { Notification.requestPermission(); } catch (e) {}
      }
    });
    $('#setSeasonal').addEventListener('change', function () { saveSettings({ seasonalThemes: this.checked }); });
    $('#setSeasonOverride').addEventListener('change', function () { saveSettings({ seasonOverride: this.value }); });
    $('#setMusic').addEventListener('change', function () {
      music.want = this.checked;
      if (music.want) musicPlay(); else if (music.node) music.node.pause();
      saveSettings({ musicEnabled: this.checked });
      musicPaint();
    });
    $('#setVolume').addEventListener('input', function () { musicSetVolume(Number(this.value), false); });
    $('#setVolume').addEventListener('change', function () { musicSetVolume(Number(this.value), true); });
    $('#setMuffle').addEventListener('change', function () {
      music.muffle = this.checked;
      musicApplyVolume();
      saveSettings({ muffle: this.checked });
    });
    $('#setAutoCompress').addEventListener('change', function () { saveSettings({ autoCompress: this.checked }); });
    $('#setFloor').addEventListener('change', function () { saveSettings({ compressFloor: Number(this.value) }); });
    $('#setPctSmall').addEventListener('change', function () { saveSettings({ compressPctSmall: Number(this.value) }); });
    $('#setPctMid').addEventListener('change', function () { saveSettings({ compressPctMid: Number(this.value) }); });
    $('#settingsDone').addEventListener('click', closeOverlay);
    $('#settingsReset').addEventListener('click', function () {
      act('reset-settings').then(function () {
        var st = settingsOf();
        music.want = st.musicEnabled !== false;
        music.volume = clamp(typeof st.musicVolume === 'number' ? st.musicVolume : 25, 0, 100) / 100;
        music.muffle = st.muffle !== false;
        if (music.want) musicPlay(); else if (music.node) music.node.pause();
        musicPaint();
        musicApplyVolume();
        musicSync();
        notify('Settings reset to defaults');
        renderSettings();
      });
    });
    $('#settingsHelp').addEventListener('click', function () { openOverlay('help'); });
    $('#skillsManage').addEventListener('click', function () { openOverlay('settings'); });
    $('#setSandboxDefault').addEventListener('click', function () { act('workspace-default'); });
    $('#setSandboxBrowse').addEventListener('click', function () {
      fetch('/api/browse').then(function (r) { return r.json(); }).then(function (d) {
        if (d.path) act('workspace', d.path);
      }).catch(function () {});
    });
    $('#setSandbox').addEventListener('keydown', function (e) {
      if (e.key === 'Enter') { e.preventDefault(); act('workspace', this.value.trim()); }
    });
    $('#setSandboxClear').addEventListener('click', function () {
      confirm = { type: 'clear' };
      openOverlay('confirm');
    });
    $('#skillAdd').addEventListener('click', function () {
      var name = $('#skillName').value.trim();
      var prompt = $('#skillPrompt').value.trim();
      if (!name || !prompt) { notify('A skill needs a name and instructions'); return; }
      act('skill-add', '', 0, '', { skill: { name: name, prompt: prompt, mode: $('#skillMode').value } });
      $('#skillName').value = '';
      $('#skillPrompt').value = '';
    });
    $('#setupNext').addEventListener('click', function () {
      if (setupStep === 0) { setupStep = 1; renderSetup(); }
      else finishSetup();
    });
    $('#setupBack').addEventListener('click', function () {
      if (setupStep > 0) { setupStep--; renderSetup(); }
    });
    $('#setupSkip').addEventListener('click', finishSetup);

    $('#wsOpen').addEventListener('click', function () {
      var v = $('#wsPath').value.trim();
      if (!v) return;
      closeOverlay();
      act('workspace', v);
    });
    $('#wsBrowse').addEventListener('click', function () {
      $('#wsNote').textContent = 'choosing…';
      fetch('/api/browse').then(function (r) {
        if (!r.ok) return r.text().then(function (t) { throw new Error(t); });
        return r.json();
      }).then(function (d) {
        if (d.path) $('#wsPath').value = d.path;
        $('#wsNote').textContent = 'Esc closes';
      }).catch(function (e) {
        $('#wsNote').textContent = 'picker unavailable: ' + e.message;
      });
    });
    $('#wsPath').addEventListener('keydown', function (e) {
      if (e.key === 'Enter') { e.preventDefault(); $('#wsOpen').click(); }
    });
    /* Inline workspace path in the sidebar: type a folder and press Enter to
       switch without opening Settings or the folder browser. Esc restores the
       current root; a rejected path is reverted by the next snapshot. */
    $('#iSandbox').addEventListener('keydown', function (e) {
      if (e.key === 'Enter') {
        e.preventDefault();
        var v = e.currentTarget.value.trim();
        if (v && v !== S.workspace) act('workspace', v);
        e.currentTarget.blur();
      } else if (e.key === 'Escape') {
        e.preventDefault();
        e.currentTarget.value = S.workspace || '';
        e.currentTarget.blur();
      }
    });

    $('#tabAdd').addEventListener('click', function () { act('new'); });
    $('#hTabAdd').addEventListener('click', function () { act('new'); });
    $('#btnApprove').addEventListener('click', function () {
      if (S.pending) act('approve', S.pending.callID);
    });
    $('#btnDeny').addEventListener('click', function () {
      if (S.pending) act('deny', S.pending.callID);
    });
    $('#btnAlways').addEventListener('click', function () {
      if (S.pending) act('always-allow');
    });
    $('#btnDiffWrap').addEventListener('click', function () {
      diffWrap = !diffWrap;
      renderApproval();
    });
    $('#composerExpand').addEventListener('click', function () {
      composerExpanded = !composerExpanded;
      renderComposer();
    });
    $('#queuedChip').addEventListener('click', function (e) {
      var b = e.target.closest('[data-queue-cancel]');
      if (!b) return;
      var s = session();
      if (s) delete queuedSends[s.id];
      renderComposer();
    });
    $('#copyThread').addEventListener('click', function () {
      copyText(transcriptTextOf(session()));
    });
    $('#exportThread').addEventListener('click', function () {
      if (S && S.active) act('export', S.active, 0, 'md');
    });
    $('#toolLogCopy').addEventListener('click', function () {
      var s = session() || {};
      var tools = (s.entries || []).filter(function (e) { return e.kind === 'tool'; });
      if (!tools.length) { notify('No tool calls to copy'); return; }
      copyText(tools.map(function (t) {
        return '[' + (t.success ? 'ok' : 'failed') + '] ' + (t.tool || 'tool') + ' — ' + (t.summary || '') +
          (t.text ? '\n' + t.text : '');
      }).join('\n\n'));
    });
    $('#toolLogAll').addEventListener('click', function () {
      toolLogAll = !toolLogAll;
      renderSidebar();
      renderDrawer();
    });
    $('#hints').addEventListener('click', function (e) {
      var b = e.target.closest('[data-hint]');
      if (!b) return;
      var what = b.dataset.hint;
      if (what === 'send') send();
      else if (what === 'slash') openSlashAtComposer();
      else if (what === 'model') openOverlay('picker');
      else if (what === 'search') openOverlay('search');
      else if (what === 'sessions') openOverlay('sessions');
      else if (what === 'help') openOverlay('help');
      else if (what === 'approve' && S && S.pending) act('approve', S.pending.callID);
      else if (what === 'deny' && S && S.pending) act('deny', S.pending.callID);
      else if (what === 'stop') act('stop');
    });
    $('#questionOpen').addEventListener('click', function () { openOverlay('question'); });
    $('#questionSend').addEventListener('click', sendAnswer);
    /* Structured-question options: one delegated listener (attached here
       once, like the skill rows), radio behaviour unless multiple. */
    $('#questionOptions').addEventListener('click', function (e) {
      var b = e.target.closest('[data-question-option]');
      if (!b || !S || !S.question) return;
      var lab = b.dataset.questionOption;
      var i = questionSelected.indexOf(lab);
      if (S.question.multiple) {
        if (i >= 0) questionSelected.splice(i, 1); else questionSelected.push(lab);
      } else {
        questionSelected = (i >= 0) ? [] : [lab];
      }
      $$('#questionOptions .question-opt').forEach(function (el) {
        el.classList.toggle('is-sel', questionSelected.indexOf(el.dataset.questionOption) >= 0);
      });
    });
    $('#questionInput').addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); sendAnswer(); }
    });
    $('#renameSave').addEventListener('click', saveRename);
    $('#renameInput').addEventListener('keydown', function (e) {
      if (e.key === 'Enter') { e.preventDefault(); saveRename(); }
    });
    $('#keyCancel').addEventListener('click', closeOverlay);
    $('#keyInput').addEventListener('keydown', function (e) {
      if (e.key === 'Enter') { e.preventDefault(); saveKey(); }
    });
    $('#confirmYes').addEventListener('click', function () {
      var c = confirm || { type: 'close' };
      closeOverlay();
      if (c.type === 'clear') {
        act('clear-sandbox');
      } else if (c.type === 'delete-saved') {
        act('delete-saved', c.id).then(function () { loadSaved(); });
      } else if (c.type === 'close-others') {
        (S.sessions || []).forEach(function (s) {
          if (s.id !== c.id) act('close-force', s.id);
        });
      } else if (c.type === 'close') {
        if (c.id) act('close-force', c.id);
        else act('close');
      }
    });
    $('#scrim').addEventListener('click', function () {
      if (overlay) closeOverlay();
      else if (document.body.classList.contains('drawer-open')) closeDrawer();
    });
    $$('[data-close]').forEach(function (b) {
      b.addEventListener('click', closeOverlay);
    });

    $('#send').addEventListener('click', send);
    $('#composer').addEventListener('submit', function (e) { e.preventDefault(); send(); });
    $('#attachBtn').addEventListener('click', function () { $('#attachInput').click(); });
    $('#attachInput').addEventListener('change', function () {
      uploadFiles(this.files);
      this.value = '';
    });
    var input = $('#input');
    input.addEventListener('paste', function (e) {
      var files = e.clipboardData && e.clipboardData.files;
      if (files && files.length) {
        e.preventDefault();
        uploadFiles(files);
        /* A paste can carry a screenshot AND text. Keep the text too instead
           of silently dropping it. */
        var pasted = '';
        try { pasted = e.clipboardData.getData('text/plain') || ''; } catch (err) {}
        if (pasted) {
          if (typeof input.setRangeText === 'function' && typeof input.selectionStart === 'number') {
            input.setRangeText(pasted, input.selectionStart, input.selectionEnd, 'end');
          } else {
            input.value += pasted;
          }
          input.dispatchEvent(new Event('input', { bubbles: true }));
        }
      }
    });
    ['dragenter', 'dragover'].forEach(function (type) {
      $('#composer').addEventListener(type, function (e) {
        if (!e.dataTransfer || Array.prototype.indexOf.call(e.dataTransfer.types || [], 'Files') < 0) return;
        e.preventDefault();
        this.classList.add('is-drop');
      });
    });
    ['dragleave', 'drop'].forEach(function (type) {
      $('#composer').addEventListener(type, function (e) {
        if (type === 'drop' && e.dataTransfer && e.dataTransfer.files.length) {
          e.preventDefault();
          uploadFiles(e.dataTransfer.files);
        }
        this.classList.remove('is-drop');
      });
    });
    input.addEventListener('input', function () {
      updateComposerStats();
      historyIdx = -1;
      historyDraft = '';
      slashCycle = null;
      slashLastCompleted = null;
      if (draftTimer) clearTimeout(draftTimer);
      draftTimer = setTimeout(flushDraft, 350);
      updateSlashMenu();
    });
    /* Clicking a suggestion completes it; mousedown (not click) so the
       composer never loses focus or the caret flickers. */
    $('#slashMenu').addEventListener('mousedown', function (e) {
      var row = e.target.closest('[data-slash]');
      if (!row) return;
      e.preventDefault();
      completeSlash(slashItems[Number(row.dataset.slash)]);
    });
    input.addEventListener('keydown', function (e) {
      if (slashMenuOpen() && slashItems.length) {
        var item = slashItems[slashIdx];
        if (e.key === 'ArrowDown') {
          e.preventDefault(); slashIdx = (slashIdx + 1) % slashItems.length; renderSlashMenu(); return;
        }
        if (e.key === 'ArrowUp') {
          e.preventDefault(); slashIdx = (slashIdx - 1 + slashItems.length) % slashItems.length; renderSlashMenu(); return;
        }
        if (e.key === 'Tab') {
          e.preventDefault();
          /* Minecraft-style cycling: Tab completes the selection; pressing
             Tab again without typing cycles to the next suggestion from
             the list that was on screen when cycling started. */
          if (slashLastCompleted !== null && input.value === slashLastCompleted &&
              slashCycle && slashCycle.items.length > 1) {
            slashCycle.idx = (slashCycle.idx + 1) % slashCycle.items.length;
            completeSlash(slashCycle.items[slashCycle.idx]);
          } else {
            slashCycle = { items: slashItems.slice(), idx: slashIdx };
            completeSlash(item);
          }
          return;
        }
        if (e.key === 'Escape') {
          /* Dismiss only: stopPropagation keeps the document handler from
             also treating this Esc as "stop the run". */
          e.preventDefault(); e.stopPropagation();
          slashDismissedFor = input.value; closeSlashMenu(); return;
        }
        if (e.key === 'Enter' && !e.shiftKey && !e.ctrlKey) {
          e.preventDefault();
          /* A complete command runs; a partial one completes first, the
             way Tab would — so /mod + Enter becomes /model, not an error. */
          if (item.exact) send(); else completeSlash(item);
          return;
        }
      }
      if (e.key === 'Enter' && !e.shiftKey && !e.ctrlKey) { e.preventDefault(); send(); }
      else if (e.key === 'Escape') { e.preventDefault(); act('stop'); }
      else if (e.key === 'ArrowUp' && !e.shiftKey && !e.ctrlKey && !e.altKey) {
        var before = input.value.slice(0, input.selectionStart || 0);
        if (historyIdx >= 0 || input.value === '' || before.indexOf('\n') === -1) {
          if (!promptHistory.length) return;
          e.preventDefault();
          if (historyIdx === -1) {
            historyDraft = input.value;
            recallHistory(input, promptHistory.length - 1);
          } else if (historyIdx > 0) {
            recallHistory(input, historyIdx - 1);
          }
        }
      } else if (e.key === 'ArrowDown' && historyIdx >= 0 && !e.shiftKey && !e.ctrlKey && !e.altKey) {
        if (input.selectionStart === input.value.length) {
          e.preventDefault();
          recallHistory(input, historyIdx + 1);
        }
      }
    });

    $('#jumpLatest').addEventListener('click', function () {
      var wrap = $('#transcriptWrap');
      wrap.scrollTop = wrap.scrollHeight;
      hideJump();
    });
    $('#transcriptWrap').addEventListener('scroll', function () {
      if (atBottom(this)) hideJump();
    });
    window.addEventListener('focus', clearRunNudge);

    $('#sessionsInput').addEventListener('input', function () {
      sessionsQ = this.value.trim();
      sessionsIdx = 0;
      renderSessions();
    });
    $('#sessionsInput').addEventListener('keydown', function (e) {
      var rows = sessionRows();
      if (e.key === 'Enter') {
        e.preventDefault();
        openSessionRow(rows[sessionsIdx]);
      } else if (e.key === 'ArrowDown') {
        e.preventDefault();
        sessionsIdx = Math.min(rows.length - 1, sessionsIdx + 1);
        renderSessions();
      } else if (e.key === 'ArrowUp') {
        e.preventDefault();
        sessionsIdx = Math.max(0, sessionsIdx - 1);
        renderSessions();
      } else if (e.key === 'Delete' && rows[sessionsIdx] && rows[sessionsIdx].kind === 'saved') {
        e.preventDefault();
        confirm = { type: 'delete-saved', id: rows[sessionsIdx].id, title: rows[sessionsIdx].title };
        openOverlay('confirm');
      }
    });
    $('#sessionsList').addEventListener('click', function (e) {
      var del = e.target.closest('[data-del-saved]');
      if (del) {
        e.stopPropagation();
        var row = null;
        sessionRows().forEach(function (r) { if (r.id === del.dataset.delSaved) row = r; });
        confirm = { type: 'delete-saved', id: del.dataset.delSaved, title: row ? row.title : 'Untitled' };
        openOverlay('confirm');
        return;
      }
      var li = e.target.closest('[data-session-row]');
      if (li) openSessionRow(sessionRows()[Number(li.dataset.sessionRow)]);
    });

    $('#searchInput').addEventListener('input', function () {
      searchQ = $('#searchInput').value.trim();
      searchIdx = 0;
      renderSearch();
      renderTranscript();
      if (searchTimer) clearTimeout(searchTimer);
      searchTimer = setTimeout(function () { act('search', searchQ); }, 200);
    });
    $('#searchInput').addEventListener('keydown', function (e) {
      var hits = runSearch(searchQ);
      if (!hits.length) return;
      if (e.key === 'Enter' && e.shiftKey) {
        e.preventDefault(); jumpToHit((searchIdx - 1 + hits.length) % hits.length);
      } else if (e.key === 'Enter' || e.key === 'ArrowDown') {
        e.preventDefault(); jumpToHit((searchIdx + 1) % hits.length);
      } else if (e.key === 'ArrowUp') {
        e.preventDefault(); jumpToHit((searchIdx - 1 + hits.length) % hits.length);
      }
    });
    $('#searchWord').addEventListener('change', function () {
      searchWord = this.checked;
      searchIdx = 0;
      renderSearch();
      transcriptSig = null;
      renderTranscript();
    });
    $('#searchRegex').addEventListener('change', function () {
      searchRegex = this.checked;
      searchIdx = 0;
      renderSearch();
      transcriptSig = null;
      renderTranscript();
    });
    $('#searchBody').addEventListener('click', function (e) {
      var li = e.target.closest('[data-hit]');
      if (li) jumpToHit(Number(li.dataset.hit));
    });

    document.addEventListener('click', function () { if (tabMenu) closeTabMenu(); });
    document.addEventListener('contextmenu', function (e) {
      if (!e.target.closest('#tabs, #hTabs')) closeTabMenu();
      /* Right-click with text highlighted in the transcript copies it,
         same as Ctrl+C — the webview's own menu does not surface here. */
      var sel = window.getSelection();
      if (e.target.closest('#transcriptWrap') && sel && !sel.isCollapsed && String(sel).length) {
        e.preventDefault();
        copyText(String(sel));
      }
    });
    document.addEventListener('keydown', onKey);
  }

  function onKey(e) {
    /* An input that consumed the key (e.g. Enter saving an API key) has
       already preventDefault'd. Without this the same Enter bubbled on to
       the picker underneath and applied a stale selection. */
    if (e.defaultPrevented) return;
    var tag = (e.target.tagName || '').toLowerCase();
    var typing = tag === 'input' || tag === 'textarea';
    var mod = e.ctrlKey || e.metaKey;
    var k = (e.key || '').toLowerCase();

    if (e.key === 'Escape') {
      if (tabMenu) { e.preventDefault(); closeTabMenu(); return; }
      if (overlay) { e.preventDefault(); closeOverlay(); return; }
      if (document.body.classList.contains('drawer-open')) { e.preventDefault(); closeDrawer(); return; }
      if (S && S.question) return; /* a question stays until it is answered */
      var s = session();
      if (s && (s.status === 'Running' || s.status === 'Needs input')) {
        e.preventDefault(); act('stop');
      }
      return;
    }
    if (e.key === 'F1') { e.preventDefault(); openOverlay('help'); return; }
    if (overlay === 'confirm' && e.key === 'Enter') {
      e.preventDefault(); $('#confirmYes').click(); return;
    }
    if (overlay === 'picker' && S && pickerKey(e)) return;
    if (mod && k === 'k') { e.preventDefault(); openOverlay('picker'); return; }
    if (mod && k === 'f') { e.preventDefault(); openOverlay('search'); return; }
    if (mod && k === 'l') { e.preventDefault(); openSlashAtComposer(); return; }
    if (mod && k === '/') { e.preventDefault(); openOverlay('help'); return; }
    if (e.key === 'F11') {
      if (window.runtime) { e.preventDefault(); act('fullscreen'); }
      return;
    }
    if (mod && k === 't') { e.preventDefault(); act('new'); return; }
    if (mod && k === 'w') { e.preventDefault(); askClose(); return; }
    if (mod && k === 'y') {
      e.preventDefault();
      if (S && S.pending) act('approve', S.pending.callID);
      return;
    }
    if (mod && k === 'n') {
      e.preventDefault();
      if (S && S.pending) act('deny', S.pending.callID);
      else cycleTab(1);
      return;
    }
    if (mod && e.shiftKey && k === 'p') { e.preventDefault(); openOverlay('sessions'); return; }
    if (mod && e.shiftKey && k === 'a') { e.preventDefault(); $('#attachInput').click(); return; }
    if (mod && k === 'p') { e.preventDefault(); cycleTab(-1); return; }
    if (mod && k === 'u') {
      e.preventDefault();
      var box = $('#input');
      box.value = '';
      updateComposerStats();
      closeSlashMenu();
      flushDraft();
      return;
    }
    if (mod && e.shiftKey && k === 'e') {
      e.preventDefault();
      composerExpanded = !composerExpanded;
      renderComposer();
      return;
    }
    if (((mod && k === 'j') || e.key === '\n') && e.target && e.target.id === 'input') {
      e.preventDefault();
      insertNewlineAtCursor(e.target);
      return;
    }
    if (mod && e.shiftKey && k === 'c') { e.preventDefault(); copyLastAnswer(); return; }
    if (mod && k === 'c') {
      /* A highlight copies — in the transcript via the clipboard helper, in
         an input via the native copy. Ctrl+C only means Stop when there is
         nothing to copy: hijacking it unconditionally turned every attempt
         to copy text mid-run into a stopped run (and a failed tool call). */
      var sel = window.getSelection();
      var highlighted = !!(sel && !sel.isCollapsed && String(sel).length);
      var ae = document.activeElement;
      var inputHighlighted = typing && ae && typeof ae.selectionStart === 'number' &&
        ae.selectionEnd > ae.selectionStart;
      if (highlighted || inputHighlighted) {
        if (highlighted && !typing) { e.preventDefault(); copyText(String(sel)); }
        return;
      }
      e.preventDefault(); act('stop');
      return;
    }
    if (mod && k === 'm') { e.preventDefault(); musicToggle(); return; }

    if (typing) return;
    if (e.key === '?') { e.preventDefault(); openOverlay('help'); return; }
    if (e.key === '/') { e.preventDefault(); openSlashAtComposer(); }
  }

  function askClose() {
    confirm = { type: 'close' };
    openOverlay('confirm');
  }

  /* ── boot ──────────────────────────────────────────────────────────── */

  function boot() {
    sky.init();
    field.init();
    seasonBg.init();
    wire();
    musicLoad();
    api.state().then(function (snap) {
      S = snap;
      renderAll();
      musicSync();
      if (!maybeSetup() && S.needsKey) openOverlay('key');
    }).catch(function (e) {
      $('#statusRight').textContent = 'cannot reach the app: ' + e.message;
    });
    /* The app changes on its own while a run streams. 250ms is under the
       threshold where a running tool feels stuck. */
    setInterval(function () {
      if (pending || document.hidden || paused) return;
      api.state().then(function (snap) {
        if (paused) return;
        S = snap;
        if (!overlay) {
          if (!maybeSetup() && S.needsKey) openOverlay('key');
        }
        renderAll();
      }).catch(function () {});
    }, 250);
  }

  /* Debug hooks. The harness uses setState to render states a live run
     cannot reach on demand, and pause/resume to hold one for inspection. */
  window.__mech = {
    state: function () { return S; },
    sky: sky,
    seasonBg: seasonBg,
    seasonForDate: seasonForDate,
    resolveSeason: function () { return resolveSeason(settingsOf()); },
    act: act,
    setState: function (snap) { S = snap; renderAll(); },
    pause: function () { paused = true; },
    resume: function () { paused = false; }
  };

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', boot);
  } else {
    boot();
  }
})();
