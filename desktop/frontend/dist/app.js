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
        new Notification('Mech', { body: body });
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
  function applyAccent(hex) {
    var rgb = hexToRgb(hex);
    if (!rgb) return;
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
     The date picks the season (northern meteorological seasons), with
     Christmas owning Dec 24–27 outright: winter is December outside those
     days plus January and February; spring is Mar–May, summer Jun–Aug,
     autumn Sep–Nov. Settings can turn the whole thing off (on by default,
     persisted in Go) or force one season for a preview. While a season is
     active it also drives the accent — the operator's own colour is paused,
     not overwritten, and returns the moment seasonal themes go off.
     ?season=spring (or =off) previews a season for screenshots without
     touching saved settings. */
  var SEASONS = {
    winter:    { label: 'Winter',          accent: '#7dd3fc' },
    christmas: { label: 'Christmas',       accent: '#ff6b6b' },
    spring:    { label: 'Spring — sakura', accent: '#ff8fb3' },
    summer:    { label: 'Summer',          accent: '#fbbf24' },
    autumn:    { label: 'Autumn',          accent: '#fb923c' }
  };

  function seasonForDate(d) {
    var m = d.getMonth() + 1, day = d.getDate();
    if (m === 12 && day >= 24 && day <= 27) return 'christmas';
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

  function renderTheme() {
    var st = settingsOf();
    var theme = st.theme || 'dark';
    var light = theme === 'light';
    if (theme === 'system' && window.matchMedia) {
      light = window.matchMedia('(prefers-color-scheme: light)').matches;
    }
    document.documentElement.dataset.theme = light ? 'light' : 'dark';
    var season = resolveSeason(st);
    document.documentElement.dataset.season = season;
    var accentHex = /^#[0-9a-f]{6}$/i.test(st.accent || '') ? st.accent : '#22d3ee';
    if (season) {
      accentHex = SEASONS[season].accent;
      if (light) accentHex = darken(accentHex, .28); /* bright lamp, white room */
    }
    applyAccent(accentHex);
    if (typeof seasonBg !== 'undefined' && seasonBg && season !== appliedSeason) {
      appliedSeason = season;
      seasonBg.setSeason(season);
    }
    document.documentElement.style.setProperty('--composer-font', (st.fontSize || 13) + 'px');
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
    if (n) n.textContent = value;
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
        seasonNote.textContent = 'Seasonal pixel art is off. Turn it back on for winter snow, Christmas (Dec 24–27), sakura spring, summer and autumn leaves.';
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
    var path = $('#pathText');
    if (path) {
      path.textContent = S.workspaceName || S.workspace || '—';
      path.title = S.workspace || '';
    }
    var policyBtn = $('#policyBtn');
    if (policyBtn) {
      var pm = (S.approvalMode || 'Zero').toLowerCase();
      policyBtn.textContent = (pm === 'full' ? '✓ ' : pm === 'balanced' ? '⚖ ' : pm === 'custom' ? '⚙ ' : '⛔ ') +
        (S.approvalMode || 'Zero');
      policyBtn.title = 'Approvals: ' + (S.approvalMode || 'Zero') + ' — how much the app asks before a tool runs';
      policyBtn.classList.toggle('live', pm === 'full' || pm === 'balanced');
    }
    var mv = $('#modelValue');
    var model = S.model || '';
    mv.textContent = (model.indexOf('/') >= 0 ? model.slice(model.indexOf('/') + 1) : model) || '—';
    mv.title = model + ' · ' + (S.providerLabel || providerLabel(S.provider)) + ' (Ctrl+K)';
    $('#effortValue').textContent = effortLabel(S.effort);
    var offline = S.provider === 'offline';
    $('#livePill').classList.toggle('offline', !S.live);
    $('#liveText').textContent = S.live ? 'LIVE' : 'OFFLINE';
    $('#livePill').title = S.live
      ? 'Runtime: live provider calls'
      : 'Runtime: no provider connected — open the model picker to add a key';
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
    $('#composerMode').textContent = sk ? sk.name : modeLabel(m);
    $('#composerMode').title = 'Skill: ' + (sk ? sk.name : 'Build') +
      (custom ? ' (' + modeLabel(m) + ')' : '') + ' — click to choose';
  }

  /* One provider quota window, straight from the response headers. A quota
     the provider did not send is shown as unavailable, never invented. */
  function renderRate() {
    var row = $('#rateRow'), bar = $('#rateBar'), num = $('#rateNum'), unit = $('#rateUnit'), reset = $('#rateReset');
    var r = S.rate;
    if (!r || (!r.limit && !r.remaining)) {
      num.textContent = '—';
      unit.textContent = 'no quota';
      bar.style.width = '0%';
      reset.textContent = '';
      row.removeAttribute('data-tone');
      row.setAttribute('data-noquota', '');
      $('#rateBox').setAttribute('data-noquota', '');
      var none = 'The provider sent no rate-limit headers.';
      $('#rateBox').title = none;
      $('#rateBox').setAttribute('aria-label', none);
      return;
    }
    row.removeAttribute('data-noquota');
    $('#rateBox').removeAttribute('data-noquota');
    var left = r.limit > 0 ? clamp(r.remaining / r.limit, 0, 1) : 0;
    var used = 1 - left;
    var tone = used >= 0.9 ? 'red' : used >= 0.7 ? 'amber' : '';
    if (tone) row.dataset.tone = tone; else row.removeAttribute('data-tone');
    bar.style.width = Math.round(left * 100) + '%';
    num.textContent = r.remaining;
    unit.textContent = 'req';
    reset.textContent = r.reset ? 'resets ' + r.reset : (r.limit ? 'of ' + r.limit : '');
    var tip = r.remaining + ' of ' + r.limit + ' requests left' + (r.reset ? ' · resets ' + r.reset : '');
    $('#rateBox').title = tip;
    $('#rateBox').setAttribute('aria-label', tip);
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

  function renderTabs() {
    var s = S.sessions || [];
    setHTML($('#tabs'), s.map(function (x, i) {
      var st = statusOf(x.status);
      var active = x.id === S.active;
      return '<button type="button" class="session' + (active ? ' is-active' : '') + '"' +
        ' role="tab" aria-selected="' + active + '"' +
        ' data-status="' + esc(String(x.status || 'Idle').toLowerCase().replace(/\s+/g, '-')) + '"' +
        ' data-session="' + esc(x.id) + '"' +
        ' title="' + esc(x.title + ' — ' + st.label + (x.pending ? ' · ' + x.pending + ' awaiting approval' : '') +
          ' — right-click to rename or delete') + '">' +
        '<span class="session__idx">' + (i + 1) + '</span>' +
        '<span class="session__name">' + esc(x.title) + '</span>' +
        '<span class="session__state">' + icon(x.pending ? 'i-warn' : st.icon,
          x.status === 'Running' ? 'spin' : '') + '</span>' +
        '</button>';
    }).join(''));
    $$('#tabs [data-session]').forEach(function (b) {
      b.addEventListener('click', function () { switchTo(b.dataset.session); });
      b.addEventListener('contextmenu', function (ev) {
        ev.preventDefault();
        openTabMenu(b.dataset.session, ev.clientX, ev.clientY);
      });
    });
  }

  function renderSidebar() {
    var s = session() || {};
    var st = statusOf(s.status);
    $('#runState').textContent = st.label;
    $('#runState').dataset.status = String(s.status || 'Idle').toLowerCase();
    $('#iProvider').textContent = providerLabel(S.provider).toLowerCase();
    $('#iProvider').title = S.provider;
    $('#iModel').textContent = S.model || '—';
    $('#iModel').title = S.model || '';
    var idx = 0;
    for (var i = 0; i < (S.efforts || []).length; i++) if (S.efforts[i].id === S.effort) idx = i;
    $('#iEffort').innerHTML = [0, 1, 2].map(function (n) {
      return '<i class="' + (n <= idx ? 'on' : '') + '"></i>';
    }).join('');
    $('#iEffortText').textContent = effortLabel(S.effort);
    var skill = null;
    for (var k = 0; k < (S.skills || []).length; k++) if (S.skills[k].id === S.activeSkill) skill = S.skills[k];
    $('#iSkill').textContent = skill ? skill.name : 'Build';
    $('#iSkill').title = skill ? skill.prompt : 'The skill that rides with every prompt';
    var used = Math.max(s.usage || 0, s.spent || 0);
    var budget = s.budget || 0;
    var pct = budget > 0 ? clamp(used / budget * 100, 1.5, 100) : 0;
    $('#iTokenBar').style.width = pct + '%';
    $('#iTokenBar').classList.toggle('hot', pct >= 80);
    $('#iTokenText').textContent = fmtTokens(used) + (budget > 0 ? ' / ' + fmtTokens(budget) : ' tokens');
    var ctxUsed = s.contextUsed || 0;
    var ctxLimit = s.contextLimit || 0;
    var ctxPct = s.contextPct || (ctxLimit > 0 ? ctxUsed / ctxLimit * 100 : 0);
    var ctxBar = $('#iCtxBar');
    if (ctxBar) {
      ctxBar.style.width = clamp(ctxLimit > 0 ? ctxPct : 0, ctxLimit > 0 ? 1.5 : 0, 100) + '%';
      ctxBar.classList.toggle('hot', ctxPct >= 80 && ctxPct < 95);
      ctxBar.classList.toggle('full', ctxPct >= 95);
    }
    $('#iCtxText').textContent = ctxLimit > 0
      ? fmtTokens(ctxUsed) + ' / ' + fmtTokens(ctxLimit) + ' (' + Math.round(ctxPct) + '%)'
      : fmtTokens(ctxUsed) + ' tokens';
    $('#iCtxText').title = ctxLimit > 0
      ? 'Context: ' + ctxUsed + ' of ' + ctxLimit + ' tokens used'
      : 'Context: ' + ctxUsed + ' tokens';
    $('#iGoal').textContent = s.goal || '—';
    $('#iGoal').title = s.goal || 'no goal set';
    $('#iTask').textContent = s.task || '—';
    $('#iSandbox').textContent = S.workspace || '—';

    var todos = S.todos || [];
    $('#todoCount').textContent = todos.filter(function (t) { return !t.done; }).length;
    setHTML($('#todoList'), todos.length
      ? todos.map(function (t) {
          return '<li data-done="' + (t.done ? '1' : '0') + '">' +
            '<span class="todo-mark">' + (t.done ? '✓' : '·') + '</span>' +
            '<span class="todo-text">' + esc(t.text) + '</span></li>';
        }).join('')
      : '<li class="todo-empty">no tasks yet</li>');

    var tools = (s.entries || []).filter(function (e) { return e.kind === 'tool' && e.summary; }).slice(-5);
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
    $('#toolCount').textContent = tools.length + (s.pending ? 1 : 0);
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
    var tools = (s.entries || []).filter(function (e) { return e.kind === 'tool' && e.summary; }).slice(-5);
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
        '<div class="side__h"><span>TOOLS</span><span class="side__count">' + tools.length + '</span></div>' +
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

  function renderTranscript() {
    var s = session();
    var entries = (s && s.entries) ? s.entries : [];
    var q = overlay === 'search' ? searchQ : (S.search || '');
    var tail = entries.length + '|' +
      (entries.length ? JSON.stringify(entries[entries.length - 1]) : '') + '|' + (s ? s.status : '');
    var sig = entries.length + '|' + q + '|' + Object.keys(expanded).join(',') + '|' + tail;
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
    var html = entries.map(function (e, i) { return rowFor(e, i, q); }).join('');
    if (s && s.status === 'Running' && !S.pending) {
      html += '<div class="row row--agent"><div class="gutter"><span class="gutter__role">MACH-1</span></div>' +
        '<div class="body"><span class="thinking"><span class="thinking__bars"><i></i><i></i><i></i></span>working</span></div></div>';
    }
    transcript.innerHTML = html;
    $$('#transcript [data-act="expand"]').forEach(function (b) {
      b.addEventListener('click', function () {
        var key = b.dataset.i;
        expanded[key] = !expanded[key];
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
      '<div class="body">' + fmt(e.text, q) + '</div></div>';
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
    $('#apTool').textContent = p.tool || 'tool';
    $('#apTarget').textContent = p.path || p.reason || '';
    $('#apTarget').title = p.path || p.reason || '';
    var oldLines = p.old || [], newLines = p.new || [];
    $('#apMeta').innerHTML = '<span class="add">+' + newLines.length + '</span> ' +
      '<span class="del">−' + oldLines.length + '</span>';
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

  function renderComposer() {
    var s = session();
    var inp = $('#input');
    if (s && s.id !== lastSession) {
      lastSession = s.id;
      inp.value = s.draft || '';
    }
    $('#count').textContent = inp.value.length;
    var running = !!s && (s.status === 'Running' || s.status === 'Needs input');
    var send = $('#send');
    send.classList.toggle('is-stop', running);
    $('#sendLabel').textContent = running ? 'Stop' : 'Send';
    send.title = running ? 'Stop the run (Esc)' : 'Send (Enter)';
    var use = send.querySelector('use');
    if (use) use.setAttribute('href', running ? '#i-stop' : '#i-send');
    inp.style.height = 'auto';
    var h = inp.scrollHeight + 2;
    inp.style.height = Math.min(140, h) + 'px';
    inp.style.overflowY = h > 140 ? 'auto' : 'hidden';
    renderAttachmentTray(s);
  }

  function renderStatus() {
    var s = session();
    var st = statusOf(s ? s.status : 'Idle');
    $('#statusRight').innerHTML = '<b>' + esc(s ? s.title : '') + '</b>' +
      '<span class="statusbar__sep">·</span>' + (sessionIndex() + 1) + ' / ' + (S.sessions || []).length +
      '<span class="statusbar__sep">·</span>' + esc(st.label) +
      '<span class="statusbar__sep">·</span>' + esc(modeLabel(mode())) +
      '<span class="statusbar__status">' + esc(S.status || '') + '</span>';
    var hints = 'Enter send · / commands · Ctrl+K model · Ctrl+F search · F1 help';
    if (S.pending) hints = 'Ctrl+Y approve · Ctrl+N deny  —  ' + hints;
    $('#hints').textContent = hints;
    var bar = $('#statusBar');
    bar.dataset.tone = (s && s.status === 'Failed') || /error/i.test(S.status || '') ? 'error' : '';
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
      var clearing = confirm && confirm.type === 'clear';
      setText('#confirmTitle', clearing ? 'Clear the workspace' : 'Close session');
      setText('#confirmText', clearing
        ? 'Remove every file and folder inside the workspace? The workspace itself stays open.'
        : 'Close this session? Its transcript and unsent draft are discarded.');
      setText('#confirmNote', clearing
        ? 'This cannot be undone. Files outside the workspace are untouched.'
        : 'This cannot be undone.');
      setText('#confirmYes', clearing ? 'Clear workspace' : 'Close session');
    }
    sky.freeze(!!overlay);
  }

  function renderPicker() {
    var provs = S.providers || [];
    if (!provs.length) return;
    picker.p = clamp(picker.p, 0, provs.length - 1);
    var prov = provs[picker.p];
    var allModels = S.pickerModels || [];
    var shown = allModels.filter(function (m) {
      return !picker.filter || m.toLowerCase().indexOf(picker.filter.toLowerCase()) >= 0;
    });
    var models = orderModels(shown, prov.id);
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
          (s.id === S.active ? ' · active' : '')
      });
    });
    savedList.forEach(function (sv, i) {
      // A tab that is already open is the same conversation, not a second
      // saved row. Auto-reopen makes this common.
      if (open[sv.id]) return;
      if (q && String(sv.title || '').toLowerCase().indexOf(q) < 0) return;
      var bits = [shortWhen(sv.updated), (sv.count || 0) + ' messages'];
      if (sv.draft) bits.push('draft kept');
      rows.push({ kind: 'saved', id: sv.id, index: i + 1, title: sv.title || 'Untitled', sub: bits.join(' · ') });
    });
    return rows;
  }

  function renderSessions() {
    var body = $('#sessionsList');
    if (!body) return;
    var rows = sessionRows();
    sessionsIdx = clamp(sessionsIdx, 0, Math.max(0, rows.length - 1));
    var sig = sessionsQ + '|' + sessionsIdx + '|' + savedLoading + '|' +
      rows.map(function (r) { return r.kind + r.title + r.sub; }).join('|');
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
        '<span class="desc">' + esc(r.sub) + '</span></li>';
    }).join('') + '</ul>';
    $$('#sessionsList [data-session-row]').forEach(function (li) {
      li.addEventListener('click', function () { openSessionRow(rows[Number(li.dataset.sessionRow)]); });
    });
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
    $('#count').textContent = input.value.length;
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
  function runSearch(q) {
    var s = session(), ql = q.toLowerCase(), hits = [];
    if (!ql || !s) return hits;
    (s.entries || []).forEach(function (e, i) {
      var text = entryText(e);
      var at = text.toLowerCase().indexOf(ql);
      if (at < 0) return;
      hits.push({
        i: i,
        kind: e.kind,
        before: oneLine(text.slice(Math.max(0, at - 48), at)),
        match: oneLine(text.slice(at, at + q.length)),
        after: oneLine(text.slice(at + q.length, at + q.length + 72))
      });
    });
    return hits;
  }
  function renderSearch() {
    var q = searchQ;
    var hits = runSearch(q);
    searchIdx = clamp(searchIdx, 0, Math.max(0, hits.length - 1));
    $('#searchCount').textContent = hits.length + (hits.length === 1 ? ' match' : ' matches');
    $('#searchFoot').textContent = q
      ? hits.length + (hits.length === 1 ? ' match' : ' matches') + ' in this session · Enter next · ↑ previous · Esc closes'
      : 'Type to search the transcript';
    setHTML($('#searchBody'), hits.length
      ? '<ul class="hitlist">' + hits.map(function (h, i) {
          return '<li class="' + (i === searchIdx ? 'is-cur' : '') + '" data-hit="' + i + '">' +
            '<span class="where">' + esc(h.kind) + '</span>' +
            esc(h.before) + '<mark>' + esc(h.match) + '</mark>' + esc(h.after) + '</li>';
        }).join('') + '</ul>'
      : '<p class="panel__note">' + (q ? 'No matches in this session.' : 'Type to search the transcript.') + '</p>');
  }
  function jumpToHit(i) {
    var hits = runSearch(searchQ);
    if (!hits[i]) return;
    searchIdx = i;
    renderSearch();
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
    $('#keyInput').value = '';
  }
  function saveKey() {
    var v = $('#keyInput').value.trim();
    var provider = keyFor || S.needsKey;
    var back = keyBack;
    keyBack = null;
    if (v && provider) {
      act('key', provider, 0, v);
      notify('key saved for ' + providerLabel(provider));
    }
    closeOverlay();
    if (back === 'picker') openOverlay('picker');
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

  function openTabMenu(id, x, y) {
    var s = null;
    for (var i = 0; i < (S.sessions || []).length; i++) {
      if (S.sessions[i].id === id) { s = S.sessions[i]; break; }
    }
    if (!s) return;
    tabMenu = id;
    var menu = $('#tabMenu');
    menu.innerHTML =
      '<button type="button" class="menu-row" data-act="rename">Rename…</button>' +
      '<button type="button" class="menu-row danger" data-act="delete">Delete</button>' +
      '<div class="menu-note">' + esc(s.title) + '</div>';
    menu.hidden = false;
    menu.style.left = Math.max(8, Math.min(x, window.innerWidth - (menu.offsetWidth || 170) - 8)) + 'px';
    menu.style.top = Math.max(8, Math.min(y, window.innerHeight - (menu.offsetHeight || 80) - 8)) + 'px';
    $$('#tabMenu [data-act]').forEach(function (b) {
      b.addEventListener('click', function () {
        var what = b.dataset.act;
        closeTabMenu();
        if (what === 'rename') openRename(id);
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
    if (promptHistory.length > 100) promptHistory = promptHistory.slice(-100);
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
    $('#count').textContent = input.value.length;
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
    if (s && (s.status === 'Running' || s.status === 'Needs input')) { act('stop'); return; }
    rememberPrompt(text);
    clearRunNudge();
    closeSlashMenu();
    inp.value = '';
    $('#count').textContent = '0';
    if (text.charAt(0) === '/') {
      var parts = text.slice(1).split(/\s+/);
      var name = (parts[0] || '').toLowerCase();
      if (parts.length === 1 && LOCAL_COMMANDS[name]) { runCommand(name); return; }
    }
    flushDraft();
    act('send', text).then(function () {
      var x = session();
      if (x && x.draft === text && !$('#input').value) {
        $('#input').value = text;
        $('#count').textContent = text.length;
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
    pendingVolume: null, pendingAt: 0 };
  function musicLoad() {
    music.node = $('#bgm');
    var st = settingsOf();
    if (st && typeof st.musicEnabled === 'boolean') music.want = st.musicEnabled;
    else { try { music.want = localStorage.getItem('mech.music') !== 'off'; } catch (e) {} }
    if (st && typeof st.musicVolume === 'number') music.volume = clamp(st.musicVolume, 0, 100) / 100;
    music.muffle = !st || st.muffle !== false;
    musicPaint();
    if (!music.node) return;
    musicApplyVolume();
    music.node.addEventListener('error', function () {
      var b = $('#btnMusic');
      if (b) b.style.display = 'none';
    });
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
     Five 320×180 scenes drawn rectangle by rectangle and stretched over
     the glass with image-rendering:pixelated. Static scenery is seeded, so
     it never swims between frames; only the weather moves (snow, petals,
     leaves, sea sparkle) plus each scene's one living detail — cabin
     smoke, blinking tree lights, drifting clouds, birds. The frame clock
     steps at ~9fps on purpose: real pixel art moved like that. */
  var seasonBg = (function () {
    var cv = $('#seasonBg');
    var ctx = cv && cv.getContext('2d');
    var reduce = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    var PW = 320, PH = 180;
    var season = '', fx = null, t = 0, last = 0;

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
      /* 2px bands: 3px steps read as hard stripes across the sky */
      for (var y = 0; y < hor; y += 2) {
        var tt = y / hor;
        R(0, y, PW, 2, tt < .5 ? mixc(top, mid, tt * 2) : mixc(mid, bot, (tt - .5) * 2));
      }
    }
    function disc(cx, cy, r, c) {
      for (var dy = -r; dy <= r; dy++) {
        var w = Math.floor(Math.sqrt(r * r - dy * dy));
        R(cx - w, cy + dy, w * 2 + 1, 1, c);
      }
    }
    function peak(cx, baseY, hw, hh, c) {
      for (var row = 0; row < hh; row++) {
        var w = Math.round(hw * (row / hh));
        R(cx - w, baseY - hh + row, w * 2 + 1, 1, c);
      }
    }
    function pine(x, groundY, h, dark, band) {
      R(x - 2, groundY - 7, 4, 7, '#4a3226');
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

    function buildFX(s) {
      var seeds = { winter: 11, christmas: 11, spring: 23, summer: 37, autumn: 53 };
      var r = rng((seeds[s] || 7) * 7919);
      fx = { stars: [], parts: [], canopy: [], clouds: [], ornaments: [], crown: [] };
      var i, c;
      if (s === 'winter' || s === 'christmas') {
        for (i = 0; i < 70; i++) fx.stars.push({ x: r() * PW, y: r() * 102, ph: r() * 6.28, s: r() < .15 ? 2 : 1 });
        for (i = 0; i < 90; i++) fx.parts.push({ x: r() * PW, y: r() * PH, v: 7 + r() * 11, ph: r() * 6.28, s: r() < .3 ? 2 : 1, c: r() < .8 ? '#ffffff' : '#dbeafe' });
      }
      if (s === 'christmas') {
        var pairs = [['#ff6b6b', '#7f2d2d'], ['#ffd166', '#8a6d1f'], ['#7bf1a8', '#2f6b45'], ['#8ecbff', '#2c4a6b']];
        for (i = 0; i < 30; i++) {
          var lay = i / 29, pair = pairs[Math.floor(r() * pairs.length)];
          fx.ornaments.push({
            x: 242 + (r() * 2 - 1) * (3 + lay * 17), y: 68 + lay * 80,
            s: r() < .5 ? 2 : 3, c: pair[0], dim: pair[1], ph: r() * 6.28
          });
        }
      }
      if (s === 'spring') {
        var pinks = ['#ff8fb3', '#ffb3c8', '#f77ca8', '#ffd9e4', '#ff6b9d'];
        var clusters = [[84, 62, 44, 26, 95], [206, 86, 22, 13, 34]];
        clusters.forEach(function (cl) {
          for (var j = 0; j < cl[4]; j++) {
            var a = r() * 6.283, rad = Math.sqrt(r()) * .92;
            fx.canopy.push({
              x: cl[0] + Math.cos(a) * rad * cl[2], y: cl[1] + Math.sin(a) * rad * cl[3],
              s: 3 + Math.floor(r() * 4), c: pinks[Math.floor(r() * pinks.length)]
            });
          }
        });
        for (i = 0; i < 46; i++) fx.parts.push({ x: r() * PW, y: r() * PH, v: 9 + r() * 12, ph: r() * 6.28, s: r() < .4 ? 3 : 2, c: pinks[Math.floor(r() * pinks.length)] });
      }
      if (s === 'summer') {
        for (i = 0; i < 4; i++) {
          var bumps = [];
          for (var j = 0; j < 4; j++) bumps.push({ dx: j * 15 + r() * 6, r: 6 + Math.floor(r() * 7) });
          fx.clouds.push({ x: r() * (PW + 80), y: 42 + r() * 34, v: 3 + r() * 5, bumps: bumps, w: 52 });
        }
        for (i = 0; i < 42; i++) fx.parts.push({ x: r() * PW, y: 104 + r() * 30, ph: r() * 6.28, s: r() < .3 ? 2 : 1, c: r() < .7 ? '#ffffff' : '#fde047' });
      }
      if (s === 'autumn') {
        var leafCols = ['#dc2626', '#ea580c', '#f59e0b', '#f97316', '#b91c1c'];
        var shade = { '#dc2626': '#991b1b', '#ea580c': '#9a3412', '#f59e0b': '#b45309', '#f97316': '#c2410c', '#b91c1c': '#7f1d1d' };
        var crownCols = ['#7c2d12', '#8a3412', '#9a3412', '#7f1d1d'];
        [[54, 72, 27, 19], [152, 56, 38, 25], [258, 76, 29, 20]].forEach(function (cl) {
          for (var j = 0; j < 115; j++) {
            var a2 = r() * 6.283, rad2 = Math.sqrt(r()), cc = leafCols[Math.floor(r() * leafCols.length)];
            fx.canopy.push({
              x: cl[0] + Math.cos(a2) * rad2 * cl[2], y: cl[1] + Math.sin(a2) * rad2 * cl[3],
              s: 3 + Math.floor(r() * 4), c: cc, dark: shade[cc]
            });
          }
          /* scalloped crown mass: many small discs, so the tree edge is
             foliage, not three perfect circles */
          for (var k2 = 0; k2 < 26; k2++) {
            var a3 = r() * 6.283, rad3 = Math.sqrt(r());
            fx.crown.push({
              x: cl[0] + Math.cos(a3) * rad3 * cl[2] * .92,
              y: cl[1] + Math.sin(a3) * rad3 * cl[3] * .92,
              r: 5 + Math.floor(r() * 5), c: crownCols[Math.floor(r() * crownCols.length)]
            });
          }
        });
        for (i = 0; i < 42; i++) {
          c = leafCols[Math.floor(r() * leafCols.length)];
          fx.parts.push({ x: r() * PW, y: r() * PH, v: 10 + r() * 12, ph: r() * 6.28, s: 3, c: c });
        }
      }
    }

    function drawParts(tt) {
      if (!fx) return;
      for (var i = 0; i < fx.parts.length; i++) {
        var p = fx.parts[i];
        if (season === 'summer') {
          if (Math.sin(tt * 3 + p.ph) > -.3) {
            ctx.globalAlpha = p.x < 62 ? .35 : 1;
            R(p.x, p.y, p.s, p.s, p.c);
            ctx.globalAlpha = 1;
          }
          continue;
        }
        var swayAmp = season === 'winter' || season === 'christmas' ? 2 : (season === 'spring' ? 4 : 5);
        var y = (p.y + tt * p.v) % (PH + 4) - 2;
        var x = p.x + Math.sin(tt * 1.3 + p.ph) * swayAmp;
        /* keep weather out of the titlebar/status strips (scene y<11 and
           y>173 sit under that chrome) and faint behind the sidebar, or
           flakes/petals/leaves read as artifacts on the text */
        if (y < 11 || y > 173) continue;
        ctx.globalAlpha = x < 62 ? .35 : 1;
        R(x, y, p.s, p.s, p.c);
        if (season === 'autumn') R(x + (Math.sin(tt * 2 + p.ph) > 0 ? 2 : -1), y + 1, 1, 1, p.c);
        ctx.globalAlpha = 1;
      }
    }

    function winterScene(tt, xmas) {
      skyBand('#040b1a', '#1b3a5c', '#6f9fc4', 126);
      fx.stars.forEach(function (st) {
        R(st.x, st.y, st.s, st.s, Math.sin(tt * 1.7 + st.ph) > .3 ? '#ffffff' : '#9db8d6');
      });
      disc(274, 32, 12, '#eef4fb');
      disc(268, 28, 10, '#152c49');
      [[26, 34, 30], [92, 46, 40], [164, 40, 28], [238, 50, 36], [304, 38, 26]].forEach(function (pk) {
        peak(pk[0], 126, pk[1], pk[2], '#2b4c70');
        peak(pk[0], 126 - pk[2] + 7, Math.round(pk[1] * .22), 7, '#e6f0fa');
      });
      R(0, 126, PW, 54, '#cfe0f2');
      /* broken soft shadow dabs — long solid rects read as censor bars */
      ctx.globalAlpha = .5;
      for (var i = 0; i < 15; i++) R((i * 47) % PW, 134 + (i * 13) % 38, 6 + (i * 7) % 12, 2, '#a9c6e2');
      ctx.globalAlpha = 1;
      for (var j = 0; j < 24; j++) {
        if (Math.sin(tt * 2 + j * 1.7) > .4) R((j * 61) % PW, 132 + (j * 17) % 42, 2, 1, '#ffffff');
      }
      pine(24, 178, 52, '#0d332b', '#dbeafe');
      pine(302, 176, 44, '#0d332b', '#dbeafe');
      pine(78, 176, 26, '#0d332b', '#dbeafe');
      /* cabin, left of the tree but clear of the sidebar (which covers
         roughly x<59 in scene space) */
      R(86, 150, 46, 26, '#5b3a29');
      peak(109, 150, 30, 12, '#33241a');
      peak(109, 141, 14, 3, '#eef4fb');
      R(98, 162, 8, 14, '#3a2417');
      R(103, 168, 2, 2, '#fbbf24');
      var winC = Math.sin(tt * .8) > 0 ? '#fbbf24' : '#f59e0b';
      R(116, 156, 10, 8, winC);
      R(120, 156, 2, 8, '#3a2417');
      R(116, 159, 10, 2, '#3a2417');
      R(122, 137, 6, 7, '#6b7280');
      for (var k = 0; k < 3; k++) {
        ctx.globalAlpha = .55 - k * .15;
        R(125 + Math.sin(tt + k) * 2 + k * 2, 128 - ((tt * 6 + k * 7) % 18), 2, 2, k ? '#94a3b8' : '#cbd5e1');
      }
      ctx.globalAlpha = 1;
      if (xmas) {
        pine(216, 178, 88, '#0f4630', '#1a6b3c');
        fx.ornaments.forEach(function (o) {
          R(o.x, o.y, o.s, o.s, Math.sin(tt * 3 + o.ph) > 0 ? o.c : o.dim);
        });
        /* thin 4-point sparkle — the old thick plus read as a cross */
        var starC = Math.sin(tt * 2.4) > -.2 ? '#ffd166' : '#f59e0b';
        R(216, 71, 1, 13, starC);
        R(210, 77, 13, 1, starC);
        R(215, 76, 3, 3, starC);
        R(213, 74, 1, 1, starC);
        R(219, 74, 1, 1, starC);
        R(213, 80, 1, 1, starC);
        R(219, 80, 1, 1, starC);
        gift(188, 164, 12, 10, '#dc2626', '#ffd166');
        gift(204, 168, 9, 8, '#2563eb', '#fbbf24');
        gift(236, 166, 10, 8, '#16a34a', '#f8fafc');
      } else {
        pine(250, 174, 30, '#0d332b', '#dbeafe');
      }
    }

    function gift(x, y, w, h, c, rib) {
      R(x, y, w, h, c);
      R(x - 1, y - 2, w + 2, 3, c);
      R(x + w / 2 - 1, y - 2, 2, h + 2, rib);
      R(x + w / 2 - 3, y - 4, 3, 2, rib);
      R(x + w / 2 + 1, y - 4, 3, 2, rib);
    }

    /* Christmas: not winter with a tree — a warm cabin interior. Plank
       walls, a brick fireplace with flickering flames, stockings, garland,
       a wreath, a log basket, and the decorated tree by the fire. The only
       snow is outside the window, clipped to the pane. */
    function christmasScene(tt) {
      function swag(x1, y1, x2, y2, sag) {
        for (var i = 0; i <= 28; i++) {
          var s = i / 28;
          var gx = x1 + (x2 - x1) * s;
          var gy = y1 + (y2 - y1) * s + Math.sin(s * Math.PI) * sag;
          R(gx, gy, 2, 2, Math.sin(tt * 3 + i * 1.3) > 0 ? '#4ade80' : '#166534');
          if (i % 7 === 3) R(gx, gy + 2, 2, 2, '#ef4444');
        }
      }
      function flame(cx, by, h, w, c, lean) {
        for (var r2 = 0; r2 < h; r2++) {
          var fw = Math.max(1, Math.round(w * (1 - r2 / h * 0.75)));
          R(cx - fw / 2 + Math.round(lean * r2 / h), by - r2, fw, 1, c);
        }
      }

      /* plank walls + floor + ceiling beam */
      for (var px0 = 0; px0 < PW; px0 += 16) R(px0, 0, 15, 132, ((px0 / 16) % 2 === 0) ? '#6e4525' : '#7d4f2a');
      R(0, 0, PW, 8, '#4a2e18');
      R(0, 8, PW, 2, '#3a2413');
      R(0, 126, PW, 6, '#4a2e18');
      R(0, 132, PW, 48, '#4a2c17');
      for (var fy = 140; fy < 180; fy += 10) R(0, fy, PW, 2, '#3a2110');

      swag(96, 30, 214, 30, 14);
      swag(214, 30, 306, 36, 10);

      /* window: night outside, snow stays on the far side of the glass */
      R(26, 26, 70, 62, '#3a2413');
      for (var wy = 32; wy < 82; wy += 2) R(32, wy, 58, 2, mixc('#0b1a2e', '#2b5278', (wy - 32) / 50));
      disc(76, 44, 6, '#eef4fb');
      disc(73, 42, 5, '#1d3a5c');
      peak(45, 76, 7, 12, '#0e2420');
      R(32, 74, 58, 8, '#dbeafe');
      fx.stars.forEach(function (st) {
        if (st.x > 34 && st.x < 88 && st.y > 34 && st.y < 80)
          R(st.x, st.y + 30, st.s, st.s, Math.sin(tt * 1.7 + st.ph) > .3 ? '#ffffff' : '#9db8d6');
      });
      fx.parts.forEach(function (p) {
        var sy = (p.y + tt * p.v) % (PH + 4) - 2;
        var sx = p.x + Math.sin(tt * 1.3 + p.ph) * 2;
        if (sx > 34 && sx < 88 && sy > 34 && sy < 80) R(sx, sy - 2, p.s, p.s, p.c);
      });
      R(59, 32, 3, 50, '#3a2413');
      R(32, 55, 58, 3, '#3a2413');
      R(32, 32, 7, 2, '#e2edff');
      R(83, 32, 7, 2, '#e2edff');
      R(32, 80, 6, 2, '#e2edff');
      R(84, 80, 6, 2, '#e2edff');
      R(26, 26, 7, 62, '#991b1b');
      R(29, 26, 1, 62, '#7f1d1d');
      R(89, 26, 7, 62, '#991b1b');
      R(92, 26, 1, 62, '#7f1d1d');
      R(22, 88, 78, 4, '#57371d');

      /* wreath between fireplace and tree */
      disc(192, 58, 11, '#166534');
      disc(192, 58, 6, '#754a28');
      [[0, -11], [8, -8], [11, 0], [8, 8], [0, 11], [-8, 8], [-11, 0], [-8, -8]].forEach(function (o) {
        R(192 + o[0] - 1, 58 + o[1] - 1, 2, 2, '#ef4444');
      });
      R(188, 68, 8, 3, '#dc2626');

      /* log basket beside the fireplace */
      R(94, 158, 22, 14, '#8a6a42');
      R(92, 154, 26, 4, '#6e5230');
      for (var lx = 98; lx < 116; lx += 6) R(lx, 158, 1, 14, '#6e5230');
      disc(100, 155, 3, '#c9a06b');
      disc(108, 153, 3, '#d6b183');
      disc(104, 157, 2, '#c9a06b');
      R(100, 155, 1, 1, '#b08954');
      R(108, 153, 1, 1, '#b08954');

      /* fireplace: brick body, mantel, glowing firebox */
      R(118, 104, 60, 64, '#8a3b2e');
      for (var brow = 0; brow < 7; brow++) {
        var byy = 112 + brow * 8;
        R(118, byy, 60, 1, '#6e2f24');
        var off = (brow % 2) ? 8 : 0;
        for (var bx = 126 + off; bx < 178; bx += 16) R(bx, byy, 1, 8, '#6e2f24');
      }
      R(112, 98, 72, 7, '#5b3a24');
      R(112, 96, 72, 2, '#6e4a2e');
      R(134, 126, 28, 36, '#180b06');
      ctx.globalAlpha = .08;
      disc(148, 140, 26, '#f59e0b');
      ctx.globalAlpha = .07;
      disc(148, 142, 17, '#fbbf24');
      ctx.globalAlpha = 1;
      R(138, 156, 20, 3, '#7c2d12');
      R(138, 150, 20, 3, '#6e4a2e');
      R(140, 154, 18, 3, '#4a2e18');
      disc(140, 151, 2, '#deb887');
      disc(156, 155, 2, '#deb887');
      var f1 = 1 + Math.sin(tt * 9) * .18 + Math.sin(tt * 23) * .1;
      var f2 = 1 + Math.sin(tt * 13 + 1) * .22;
      var f3 = 1 + Math.sin(tt * 17 + 4) * .25;
      flame(148, 158, 26 * f1, 14, '#ea580c', Math.sin(tt * 7) * 2);
      flame(146, 158, 18 * f2, 9, '#f59e0b', Math.sin(tt * 11 + 2) * 1.5);
      flame(148, 158, 10 * f3, 5, '#fef3c7', 0);
      for (var ek = 0; ek < 4; ek++) {
        var ey = 158 - ((tt * 14 + ek * 9) % 24);
        if (ey > 130) R(142 + ((ek * 7) % 14) + Math.sin(tt * 5 + ek) * 2, ey, 1, 1, '#fbbf24');
      }
      /* stockings + mantel garland + candles */
      [126, 146, 166].forEach(function (sx2, idx) {
        var col = ['#dc2626', '#16a34a', '#f59e0b'][idx];
        R(sx2, 105, 7, 3, '#f8fafc');
        R(sx2, 108, 7, 9, col);
        R(sx2 + 4, 114, 6, 3, col);
      });
      for (var gx2 = 114; gx2 < 182; gx2 += 4) {
        R(gx2, 102, 2, 2, '#166534');
        if ((gx2 - 114) % 16 === 0) R(gx2, 104, 2, 2, '#ef4444');
      }
      [120, 170].forEach(function (cx2) {
        R(cx2 - 1, 96, 5, 2, '#b45309');
        R(cx2, 88, 3, 8, '#fef3c7');
        R(cx2 + 1, 85 + (Math.sin(tt * 11 + cx2) > 0 ? 0 : 1), 1, 2, '#f59e0b');
      });

      /* hearth rug, tree skirt, the tree itself */
      R(108, 168, 84, 4, '#7f1d1d');
      R(104, 172, 92, 4, '#991b1b');
      for (var rx = 112; rx < 192; rx += 8) R(rx, 168, 2, 1, '#f59e0b');
      R(222, 162, 40, 4, '#b91c1c');
      R(218, 166, 48, 4, '#991b1b');
      pine(242, 170, 104, '#14532d', '#1a6b3c');
      fx.ornaments.forEach(function (o) {
        R(o.x, o.y, o.s, o.s, Math.sin(tt * 3 + o.ph) > 0 ? o.c : o.dim);
      });
      var starC = Math.sin(tt * 2.4) > -.2 ? '#ffd166' : '#f59e0b';
      R(242, 46, 1, 13, starC);
      R(236, 52, 13, 1, starC);
      R(241, 51, 3, 3, starC);
      R(239, 49, 1, 1, starC);
      R(245, 49, 1, 1, starC);
      R(239, 55, 1, 1, starC);
      R(245, 55, 1, 1, starC);
      gift(204, 156, 12, 10, '#dc2626', '#ffd166');
      gift(228, 164, 9, 8, '#2563eb', '#fbbf24');
      gift(264, 158, 10, 8, '#16a34a', '#f8fafc');
    }

    function springScene(tt) {
      skyBand('#2c1540', '#a83e70', '#ffb3c8', 120);
      disc(182, 110, 10, '#ffe0ec');
      disc(182, 110, 6, '#fff0f5');
      peak(150, 122, 95, 18, '#7c3f63');
      peak(285, 122, 75, 14, '#8a4a6b');
      /* pagoda on the far hill — tiers overlap the roof below by 2px;
         a 15px step with 9px bodies left a sky gap under every tier */
      for (var i = 0; i < 3; i++) {
        var bw = 24 - i * 5, by = 118 - i * 12;
        R(150 - bw / 2, by - 11, bw, 11, '#4a2340');
        R(150 - bw / 2 - 6, by - 12, bw + 12, 3, '#2e1229');
        R(150 - bw / 2 - 8, by - 13, 3, 2, '#2e1229');
        R(150 + bw / 2 + 5, by - 13, 3, 2, '#2e1229');
      }
      R(149, 70, 2, 13, '#2e1229');
      R(148, 67, 4, 3, '#2e1229');
      R(0, 122, PW, 58, '#3e7a4d');
      for (var j = 0; j < 12; j++) R((j * 53 + 9) % PW, 128 + (j * 19) % 44, 10 + (j * 7) % 14, 3, j % 2 ? '#579c66' : '#356b43');
      speckles(80, 126, 176, ['#ffb3c8', '#ff8fb3', '#ffd9e4'], 2);
      /* stepping-stone path from the torii */
      for (var s2 = 0; s2 < 6; s2++) {
        var px = 258 - s2 * 19, py = 156 + s2 * 4;
        R(px, py, 11, 3, '#cbb59a');
      }
      /* torii gate, right */
      R(252, 104, 6, 52, '#9e2b25');
      R(284, 104, 6, 52, '#9e2b25');
      R(256, 104, 2, 52, '#7f1d1d');
      R(288, 104, 2, 52, '#7f1d1d');
      R(244, 100, 54, 5, '#b91c1c');
      R(248, 95, 46, 5, '#b91c1c');
      R(242, 94, 6, 4, '#b91c1c');
      R(294, 94, 6, 4, '#b91c1c');
      R(255, 114, 32, 4, '#9e2b25');
      R(269, 105, 4, 9, '#9e2b25');
      /* stone lantern by the path, right of the composer where it stays visible */
      R(228, 166, 12, 3, '#9aa5ad');
      R(232, 156, 4, 10, '#9aa5ad');
      R(229, 148, 10, 8, '#aeb8bf');
      R(232, 150, 4, 4, '#fbbf24');
      R(227, 144, 14, 4, '#8b959d');
      /* sakura trunk and branches — every branch runs UP INTO a crown disc
         (tips end inside the mass, which is drawn over them), so the crown
         is held by the branches instead of floating above their tips */
      for (var b = 0; b < 16; b++) R(72 + Math.floor(b * .4), 156 - b * 4, Math.max(2, 7 - Math.floor(b / 4)), 4, '#4a2c28');
      branch(76, 104, 2, -2, 5, '#4a2c28', 2);   /* -> (106,74) inside disc (102,70) */
      branch(74, 100, -1, -2, 5, '#4a2c28', 2);  /* -> (59,70) inside disc (68,72) */
      branch(78, 98, 1, -2, 6, '#4a2c28', 2);    /* -> (96,62) inside disc (84,62) */
      branch(73, 96, -1, -2, 6, '#4a2c28', 2);   /* -> (55,60) inside disc (60,56) */
      /* small tree behind the torii */
      R(205, 98, 5, 50, '#4a2c28');
      branch(206, 110, 1, -2, 4, '#4a2c28', 2);  /* -> (218,86) inside disc (206,86) */
      branch(206, 108, -1, -1, 4, '#4a2c28', 2); /* -> (194,96) inside disc (196,92) */
      /* solid blossom mass under the speckle blobs (same trick as autumn) */
      [[84, 62, 25, '#c75b82'], [68, 72, 17, '#d96b97'], [102, 70, 16, '#c75b82'],
       [60, 56, 16, '#d96b97'], [108, 58, 15, '#d96b97'],
       [206, 86, 14, '#c75b82'], [196, 92, 10, '#d96b97']].forEach(function (d) {
        disc(d[0], d[1], d[2], d[3]);
      });
      fx.canopy.forEach(function (bw2) { R(bw2.x, bw2.y, bw2.s, bw2.s, bw2.c); });
      /* birds: a shallow pixel gull, not a dash */
      for (var bd = 0; bd < 2; bd++) {
        var bx = ((tt * 7 + bd * 120) % (PW + 60)) - 30;
        var by = 26 + bd * 15 + Math.sin(tt * 1.4 + bd * 2) * 3;
        [[0, 1], [1, 0], [2, -1], [3, 0], [4, 1]].forEach(function (o) {
          R(bx + o[0], by + o[1], 1, 1, '#33182e');
        });
      }
    }

    function summerScene(tt) {
      skyBand('#0284c7', '#38bdf8', '#bae6fd', 102);
      /* sun in the top-right, clear of the sidebar's text */
      disc(288, 28, 12, '#fde047');
      disc(288, 28, 8, '#fef9c3');
      /* rays as short connected ticks from the disc edge — detached squares
         floating around the sun read as artifacts */
      [[0, -1], [.7, -.7], [1, 0], [.7, .7], [0, 1], [-.7, .7], [-1, 0], [-.7, -.7]].forEach(function (d, i) {
        if ((Math.floor(tt * 1.4) + i) % 3 === 0) return;
        [13, 15, 17].forEach(function (s) {
          R(288 + Math.round(d[0] * s) - 1, 28 + Math.round(d[1] * s) - 1, 2, 2, '#fde047');
        });
      });
      fx.clouds.forEach(function (cl) {
        var cx = ((cl.x + tt * cl.v) % (PW + 140)) - 70;
        /* fade out behind the sidebar (x<59 in scene space): a white cloud
           drifting over the RUN readouts washes their labels away */
        ctx.globalAlpha = cx < 70 ? Math.max(.25, Math.min(1, (cx + 20) / 80)) : 1;
        cl.bumps.forEach(function (b) { disc(cx + b.dx, cl.y, b.r, '#ffffff'); });
        R(cx - 4, cl.y, cl.w, 6, '#ffffff');
        ctx.globalAlpha = 1;
      });
      R(0, 102, PW, 36, '#0891b2');
      R(0, 118, PW, 3, '#0e7d99');
      R(0, 132, PW, 6, '#0b6e86');
      [107, 115, 123, 131].forEach(function (row) {
        var off = (Math.floor(tt * 3) + row) % 8, j = 0;
        for (var x = -10 + off; x < PW; x += 30, j++) {
          if ((j * 7 + row) % 5 === 0) continue; /* gaps, or it reads as a grid */
          R(x + (j % 3), row + ((j * 5) % 3) - 1, 3 + ((j * 3 + row) % 5), 2, (j % 3 === 0) ? '#38bdf8' : '#67e8f9');
        }
      });
      R(0, 138, PW, 42, '#fde68a');
      R(0, 138, PW, 5, '#fcd34d');
      speckles(60, 146, 178, ['#f59e0b', '#fbbf24'], 1);
      /* palm, right */
      var topX = 278, topY = 104;
      for (var i = 0; i < 25; i++) {
        var tx = 282 + Math.round(Math.sin(i * .22) * 9) - Math.round(i * .12);
        R(tx - 2, 176 - i * 3, 5, 4, i % 2 ? '#92400e' : '#b45309');
      }
      [[-1, -.55], [-.8, -.9], [-.35, -1], [.25, -1], [.75, -.85], [1, -.5], [1.05, -.15]].forEach(function (d) {
        var droop = Math.abs(d[0]) > .7 ? .22 : .08; /* side fronds arc, top fronds reach */
        for (var s2 = 0; s2 < 16; s2++) {
          R(topX + d[0] * s2 * 2, topY + d[1] * s2 * 2 + Math.floor(s2 * s2 * droop), 3, 2, s2 % 3 ? '#16a34a' : '#22c55e');
        }
      });
      R(topX - 3, topY + 2, 3, 3, '#92400e');
      R(topX + 2, topY + 3, 3, 3, '#78350f');
      /* beach umbrella, left */
      for (var p = 0; p < 12; p++) R(72 - p, 142 + p * 3, 2, 3, '#78716c');
      for (var row = 0; row < 9; row++) {
        var ww = 8 + row * 5, y0 = 140 + row * 2, x0 = 74 - ww / 2;
        for (var x = x0; x < x0 + ww; x += 7) {
          R(x, y0, 7, 2, (Math.floor((x - x0) / 7) % 2 === 0) ? '#ef4444' : '#f8fafc');
        }
      }
      R(73, 137, 3, 4, '#f59e0b');
      /* bucket under the umbrella, clear of the composer */
      R(88, 164, 13, 10, '#ef4444');
      R(87, 162, 15, 3, '#dc2626');
      R(90, 160, 9, 3, '#fde68a');
      R(92, 156, 2, 5, '#9ca3af');
    }

    function autumnScene(tt) {
      skyBand('#24103d', '#8a2d12', '#f59e0b', 112);
      R(0, 110, PW, 4, '#fde68a');
      disc(206, 92, 12, '#fb923c');
      disc(206, 92, 8, '#fed7aa');
      peak(70, 124, 95, 22, '#6b2410');
      peak(200, 124, 115, 26, '#7c2d12');
      peak(300, 124, 75, 18, '#5f1d0a');
      R(0, 124, PW, 56, '#78350f');
      ctx.globalAlpha = .5;
      for (var j = 0; j < 14; j++) R((j * 59 + 7) % PW, 130 + (j * 17) % 44, 6 + (j * 7) % 12, 2, ['#92400e', '#b45309', '#713f12'][j % 3]);
      ctx.globalAlpha = 1;
      speckles(70, 128, 178, ['#dc2626', '#ea580c', '#f59e0b'], 2);
      /* fence */
      for (var fx2 = 8; fx2 < PW; fx2 += 26) R(fx2, 152, 4, 12, '#57300c');
      R(0, 156, PW, 2, '#57300c');
      R(0, 161, PW, 2, '#57300c');
      /* maple trunks run up INTO the crowns (drawn over them later), and
         every branch ends inside its crown ellipse — short branches that
         stop below the crown left the canopy floating disconnected */
      [54, 152, 258].forEach(function (tx) {
        for (var i = 0; i < 34; i++) {
          var tw = Math.max(3, 10 - Math.floor(i / 4));
          R(tx - Math.floor(tw / 2), 176 - i * 3, tw, 3, '#451a03');
        }
        branch(tx, 104, 1, -2, 6, '#451a03', 2);  /* -> (tx+18,68) inside crown */
        branch(tx, 100, -1, -2, 6, '#451a03', 2); /* -> (tx-18,64) inside crown */
        branch(tx, 96, 2, -1, 4, '#451a03', 2);   /* -> (tx+24,84) inside crown */
      });
      /* scalloped crown mass under the leaf speckles (fx.crown), or the
         trees read as confetti floating in three perfect circles */
      fx.crown.forEach(function (d) { disc(d.x, d.y, d.r, d.c); });
      fx.canopy.forEach(function (bw2) {
        R(bw2.x, bw2.y, bw2.s, bw2.s, bw2.c);
        if (bw2.s >= 5) R(bw2.x, bw2.y + bw2.s - 1, bw2.s, 1, bw2.dark);
      });
      /* mushrooms left of the composer, where they stay visible */
      R(68, 172, 4, 6, '#fef3c7');
      peak(70, 172, 8, 5, '#dc2626');
      R(67, 169, 2, 1, '#ffffff');
      R(72, 170, 2, 1, '#ffffff');
      R(80, 174, 3, 4, '#fef3c7');
      peak(81, 174, 6, 4, '#ea580c');
    }

    function draw(tt) {
      ctx.clearRect(0, 0, PW, PH);
      if (season === 'winter') winterScene(tt, false);
      else if (season === 'christmas') christmasScene(tt);
      else if (season === 'spring') springScene(tt);
      else if (season === 'summer') summerScene(tt);
      else if (season === 'autumn') autumnScene(tt);
      else return;
      /* christmas is indoors: its snow is drawn inside the window pane by
         the scene itself, never across the room */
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
      var next = order[(order.indexOf(S.effort) + 1) % order.length];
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

    $('#tabAdd').addEventListener('click', function () { act('new'); });
    $('#btnApprove').addEventListener('click', function () {
      if (S.pending) act('approve', S.pending.callID);
    });
    $('#btnDeny').addEventListener('click', function () {
      if (S.pending) act('deny', S.pending.callID);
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
      $('#count').textContent = input.value.length;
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
      }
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
      if (e.key === 'Enter' || e.key === 'ArrowDown') {
        e.preventDefault(); jumpToHit((searchIdx + 1) % hits.length);
      } else if (e.key === 'ArrowUp') {
        e.preventDefault(); jumpToHit((searchIdx - 1 + hits.length) % hits.length);
      }
    });
    $('#searchBody').addEventListener('click', function (e) {
      var li = e.target.closest('[data-hit]');
      if (li) jumpToHit(Number(li.dataset.hit));
    });

    document.addEventListener('click', function () { if (tabMenu) closeTabMenu(); });
    document.addEventListener('contextmenu', function (e) {
      if (!e.target.closest('#tabs')) closeTabMenu();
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
      input.value = '';
      $('#count').textContent = '0';
      flushDraft();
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
