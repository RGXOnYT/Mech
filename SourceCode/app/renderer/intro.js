/* ===== Mech intro — starfall, themed intros, beat pulse, blackout transition =====
   intro1 (blue): flashes fonts/colors and pulses on every detected kick.
   intro2 (gray): static text, the trimmed track starts AT the drop, and a long
   slow breathing pulse swells on a loop. The two tracks can NEVER overlap. */
const body   = document.body;
const intro  = document.getElementById('intro');
const scaler = document.getElementById('introScale');
const txt    = document.getElementById('introText');
const black  = document.getElementById('blackout');
const a1     = document.getElementById('a1');
const a2     = document.getElementById('a2');

/* font pool for intro1 flash rotation (11) */
const FONTS = [
  'Georgia, serif', '"Courier New", monospace', 'Impact, sans-serif',
  '"Times New Roman", serif', 'Verdana, sans-serif', '"Trebuchet MS", sans-serif',
  '"Lucida Console", monospace', '"Palatino Linotype", serif', '"Arial Black", sans-serif',
  '"Bookman Old Style", serif', '"Garamond", serif'
];

let theme = 1;            // 1 = blue, 2 = gray
let transitioned = false;
let activeAudio = null;

/* ============================================================
   AUDIO MANAGER — single source of truth for playback.
   Guarantees ONE song at a time and kills overlap absolutely:
   every play() hard-stops+rewinds every OTHER element first
   (synchronously), then again after the async play() resolves,
   and a token invalidates any stale in-flight playback. Both
   tracks now start at 0 (intro2.mp3 is trimmed to begin at the
   drop) so there is no seek and therefore no click-to-sound delay.
   ============================================================ */
const AudioManager = (() => {
  const els = [a1, a2];
  let current = null;
  let token = 0;
  let lastAt = 0;
  const DEBOUNCE = 80;   // ignore machine-gun repeats of the SAME track

  /* Pause + rewind every element except `keep`. The overlap killer. */
  function hardStop(keep){
    for (const el of els){
      if (el === keep) continue;
      try { el.pause(); } catch(_){}
      try { el.currentTime = 0; } catch(_){}
    }
  }

  /* Buffer both files ahead of time. We deliberately do NOT start any
     playback here (not even muted) — starting audio during prime was a
     source of overlap. preload+load is enough to decode the start. */
  function prime(){
    /* Fix asset paths for packaged builds — in dev, relative paths work.
       When packaged, Assets live in resources/ outside the asar. */
    const assetsDir = (typeof __dirname !== 'undefined' && __dirname.includes('app.asar'))
      ? require('path').join(process.resourcesPath, 'Assets')
      : null;
    if (assetsDir){
      a1.src = assetsDir + '/intro1.mp3';
      a2.src = assetsDir + '/intro2.mp3';
    }
    for (const el of els){
      el.preload = 'auto';
      el.volume = 0.35;
      try { el.load(); } catch(_){}
    }
  }

  /* Switch to `el` and start it from its drop (currentTime 0). */
  function play(el){
    const now = performance.now();
    if (el === current && now - lastAt < DEBOUNCE) return;  // debounce same-track spam
    lastAt = now;

    const my = ++token;     // invalidate any earlier in-flight play()
    hardStop(el);           // kill every OTHER element NOW, before we make a sound
    current = el;
    activeAudio = el;

    el.muted = false;
    el.volume = 0.35;
    try { el.currentTime = 0; } catch(_){}
    const p = el.play();
    if (p && p.then){
      p.then(() => {
        if (my !== token){ try { el.pause(); el.currentTime = 0; } catch(_){} return; }
        hardStop(el);       // re-assert: nothing else may be sounding
        ensureGraph(el);
      }).catch(() => {/* autoplay blocked — the gesture unlock recovers it */});
    } else {
      ensureGraph(el);
    }
  }

  function stop(){ token++; hardStop(null); current = null; }

  return { prime, play, stop, hardStop, get current(){ return current; } };
})();

/* ---------- WebAudio (beat detection for the blue intro only) ----------
   Built lazily on the first gesture. createMediaElementSource may run at most
   once per element, so we cache the source node per element. */
let actx, analyser, freqData, lowpass, masterGain;
let graphFor = null;
const srcNodes = new Map();
/* Chain: source -> lowpass -> analyser -> masterGain -> destination.
   lowpass is transparent (20kHz) during the intro; the DJ "muffle" sweeps its
   cutoff down to ~300Hz while masterGain fades out, on the blackout transition.
   analyser still taps the signal so the blue intro's beat pulse keeps working. */
function ensureGraph(el){
  if (!actx) actx = new (window.AudioContext || window.webkitAudioContext)();
  if (actx.state === 'suspended') actx.resume();
  if (!analyser){
    analyser = actx.createAnalyser();
    analyser.fftSize = 256;
    freqData = new Uint8Array(analyser.frequencyBinCount);

    lowpass = actx.createBiquadFilter();
    lowpass.type = 'lowpass';
    lowpass.frequency.value = 20000;   // wide open = no audible filtering
    lowpass.Q.value = 0.7;

    masterGain = actx.createGain();
    masterGain.gain.value = 1;

    lowpass.connect(analyser);
    analyser.connect(masterGain);
    masterGain.connect(actx.destination);
  }
  if (graphFor === el) return;
  let src = srcNodes.get(el);
  if (!src){ src = actx.createMediaElementSource(el); srcNodes.set(el, src); }
  try { src.disconnect(); } catch(_){}
  src.connect(lowpass);
  graphFor = el;
}

/* ---------- DJ MUFFLE — low-pass sweep + gain fade over the blackout ----------
   Sweeps the cutoff from wide-open down to a muffled ~300Hz (with a touch of
   resonance) while the master gain fades to silence, so the track smears into a
   muffled blur and disappears instead of hard-cutting. */
function muffleSweep(ms){
  if (!actx || !lowpass || !masterGain) return;
  if (actx.state === 'suspended') actx.resume();
  const now = actx.currentTime;
  const dur = Math.max(0.05, ms / 1000);
  try {
    lowpass.frequency.cancelScheduledValues(now);
    lowpass.frequency.setValueAtTime(Math.max(200, lowpass.frequency.value), now);
    lowpass.frequency.exponentialRampToValueAtTime(300, now + dur * 0.85);

    lowpass.Q.cancelScheduledValues(now);
    lowpass.Q.setValueAtTime(lowpass.Q.value, now);
    lowpass.Q.linearRampToValueAtTime(4, now + dur * 0.7);

    masterGain.gain.cancelScheduledValues(now);
    masterGain.gain.setValueAtTime(masterGain.gain.value, now);
    masterGain.gain.linearRampToValueAtTime(0.0001, now + dur);
  } catch(_){}
}

/* ---------- starfall ---------- */
const cv = document.getElementById('stars');
const ctx = cv.getContext('2d');
let W, H, stars = [];
function resize(){ W = cv.width = innerWidth; H = cv.height = innerHeight; seedStars(); }
resize(); addEventListener('resize', resize);
function seedStars(){
  stars = [];
  for (let i = 0; i < 180; i++)
    stars.push({ x:Math.random()*W, y:Math.random()*H, len:6+Math.random()*22, sp:1.2+Math.random()*3.4, a:.3+Math.random()*.7 });
}
seedStars();
function drawStars(){
  ctx.clearRect(0,0,W,H);
  const c = theme === 1 ? [150,195,255] : [180,184,190];
  for (const s of stars){
    ctx.strokeStyle = `rgba(${c[0]},${c[1]},${c[2]},${s.a})`;
    ctx.lineWidth = 1.1;
    ctx.beginPath(); ctx.moveTo(s.x, s.y); ctx.lineTo(s.x, s.y + s.len); ctx.stroke();
    s.y += s.sp; if (s.y > H){ s.y = -s.len; s.x = Math.random()*W; }
  }
  requestAnimationFrame(drawStars);
}
drawStars();

/* ---------- blue intro: flash + pulse on every detected kick ---------- */
let flashOn = false, fi = 0, flashTimer = null, beatRAF = null;
let energyAvg = 0, lastBeat = 0;
function bluePulse(){
  txt.animate(
    [{ transform:'scale(1)', filter:'brightness(1)' },
     { transform:'scale(1.08)', filter:'brightness(1.4)' },
     { transform:'scale(1)', filter:'brightness(1)' }],
    { duration: 260, easing:'ease-out' }
  );
}
function applyBlueFlash(){
  flashOn = !flashOn;
  txt.style.color = flashOn ? '#3f7bff' : '#ffffff';
  txt.style.textShadow = flashOn
    ? '0 0 34px rgba(110,160,255,.85)'
    : '0 0 34px rgba(255,255,255,.6)';
  fi = (fi + 1) % FONTS.length;
  txt.style.fontFamily = FONTS[fi];
}
function beatLoop(){
  if (analyser){
    analyser.getByteFrequencyData(freqData);
    let e = 0; for (let i = 0; i < 8; i++) e += freqData[i];
    e /= 8;
    energyAvg = energyAvg * 0.93 + e * 0.07;
    const now = performance.now();
    if (e > energyAvg * 1.18 && e > 14 && now - lastBeat > 200){
      lastBeat = now; bluePulse();
    }
  }
  beatRAF = requestAnimationFrame(beatLoop);
}
function startIntro1(){
  txt.textContent = 'MECH';
  flashTimer = setInterval(applyBlueFlash, 330);
  bluePulse();
  beatRAF = requestAnimationFrame(beatLoop);
}

/* ---------- gray intro: static text, long slow breathing pulse ---------- */
let grayTimer = null;
function applyGrayStyle(){
  txt.style.color = '#c9ccd1';
  txt.style.fontFamily = 'system-ui, sans-serif';
  txt.style.textShadow = '0 0 28px rgba(170,174,182,.5)';
}
function startGrayBloom(){
  // entrance bloom lives on the SCALER element, never on the text, so it can't
  // fight the pulse. Force reflow so it replays on every (re)launch.
  scaler.classList.remove('t2-scaledown');
  void scaler.offsetWidth;
  scaler.classList.add('t2-scaledown');
}
function grayPulse(){
  // restart the long CSS swell by removing + re-adding the class with a reflow
  txt.classList.remove('gray-pulse');
  void txt.offsetWidth;
  txt.classList.add('gray-pulse');
}
function startGrayPulseLoop(){
  clearInterval(grayTimer);
  grayPulse();                                   // first breath fires on the drop
  grayTimer = setInterval(grayPulse, 5400);      // 5.4s period > 4.8s swell -> full rest
}
function startIntro2(){
  txt.textContent = 'MECH';
  applyGrayStyle();
  startGrayBloom();
  startGrayPulseLoop();
}

function clearIntros(){
  clearInterval(flashTimer); cancelAnimationFrame(beatRAF);
  clearInterval(grayTimer);
  txt.classList.remove('gray-pulse');
  scaler.classList.remove('t2-scaledown');
  txt.style.transform = ''; txt.style.filter = '';
}

/* ---------- launch / theme selection ---------- */
function launch(n){
  theme = n; transitioned = false;
  body.className = n === 1 ? 't1' : 't2';
  intro.style.opacity = 1; intro.style.filter = 'none'; intro.style.pointerEvents = 'auto';
  black.style.opacity = 0;
  localStorage.setItem('mech_theme', String(n));
  // one shared controller: hard-stops every other element before starting this
  // one, so a1 and a2 can never overlap. Both start at 0 (their drop) with no seek.
  AudioManager.play(n === 1 ? a1 : a2);
  n === 1 ? startIntro1() : startIntro2();
}

/* dev hotkeys: switch environments live. Always routed through the manager so a
   rapid 1/2/1/2 burst can never leave two tracks sounding at once. */
addEventListener('keydown', (e) => {
  if (transitioned) return;
  if (e.key === '1' && theme !== 1){ clearIntros(); launch(1); }
  else if (e.key === '2' && theme !== 2){ clearIntros(); launch(2); }
});

/* ---------- audio unlock: first gesture resumes ctx / restarts if blocked ---------- */
let audioUnlocked = false;
function unlockAudio(){
  if (audioUnlocked || !activeAudio) return;
  audioUnlocked = true;
  if (activeAudio.paused){
    AudioManager.play(activeAudio);   // autoplay was blocked — start it now
  } else {
    ensureGraph(activeAudio);         // already sounding — just wire beat detection
  }
}
['pointerdown','keydown','touchstart'].forEach(ev =>
  addEventListener(ev, unlockAudio, { capture: true, once: false }));

/* ---------- transition -> main screen ---------- */
function transition(){
  if (transitioned) return; transitioned = true;
  clearIntros();
  // make sure the active track is wired through the filter graph, then muffle it
  if (activeAudio){ try { ensureGraph(activeAudio); } catch(_){} }
  muffleSweep(1100);            // DJ low-pass sweep + fade while the screen blacks out
  // blur + darken the intro, fade to black, brief pause, then hand off
  intro.style.filter = 'blur(16px) brightness(.35)';
  intro.style.opacity = '0';
  black.style.opacity = '1';
  setTimeout(() => {
    AudioManager.stop();          // hard-stop + rewind everything before leaving
    window.location.href = 'main.html';  // main restarts the chosen track from 0
  }, 1250);
}
intro.addEventListener('click', transition);
addEventListener('keydown', (e) => {
  if (e.code === 'Enter' || e.code === 'Space'){ e.preventDefault(); transition(); }
});

/* ---------- preload + 50/50 pick on load ---------- */
AudioManager.prime();
launch(Math.random() < 0.5 ? 1 : 2);
