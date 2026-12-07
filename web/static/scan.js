// Event scanner: reads passport QR codes from the camera (or a typed passport
// number / username) and awards the event's stamp. UI from the Scanner design:
// a result card (awarded / already stamped / error) and a session log.
(() => {
  const root = document.getElementById('scanner');
  if (!root) return;
  const eventID = Number(root.dataset.event);
  const video = document.getElementById('video');
  const startBtn = document.getElementById('start');
  const live = document.getElementById('cam-live');
  const line = document.getElementById('cam-line');
  const result = document.getElementById('result');
  const resultTitle = document.getElementById('result-title');
  const resultSub = document.getElementById('result-sub');
  const resultSr = document.getElementById('result-sr');
  const log = document.getElementById('log');
  const logEmpty = document.getElementById('log-empty');
  const manual = document.getElementById('manual');
  const manualCode = document.getElementById('manual-code');

  const canvas = document.createElement('canvas');
  const ctx = canvas.getContext('2d', { willReadFrequently: true });
  const recent = new Map(); // code -> timestamp, to ignore repeat reads
  let detector = null;
  let busy = false;
  let audio;

  const ICONS = {
    ok: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"></circle><path d="M8 12.5l2.7 2.7L16 9.8"></path></svg>',
    warn: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"></circle><path d="M12 7.5V13M12 16.2v.3"></path></svg>',
    err: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"></circle><path d="M15 9l-6 6M9 9l6 6"></path></svg>',
  };
  const SR = { ok: 'Awarded:', warn: 'Already stamped:', err: 'Error:' };

  function beep(ok) {
    try {
      audio = audio || new (window.AudioContext || window.webkitAudioContext)();
      const o = audio.createOscillator(), g = audio.createGain();
      o.type = 'square';
      o.frequency.value = ok ? 880 : 220;
      g.gain.value = 0.08;
      o.connect(g).connect(audio.destination);
      o.start();
      o.stop(audio.currentTime + (ok ? 0.12 : 0.3));
    } catch (_) {}
  }

  // tone: ok | warn | err
  function show(tone, title, sub) {
    result.className = 'res res-' + tone;
    // SVG elements have no .hidden property, so set the attribute itself.
    result.querySelectorAll('.res-icon svg').forEach((s) => s.toggleAttribute('hidden', s.dataset.tone !== tone));
    resultSr.textContent = SR[tone] + ' ';
    resultTitle.textContent = title;
    resultSub.textContent = sub || '';
    resultSub.hidden = !sub;
    result.hidden = false;

    const li = document.createElement('li');
    li.className = 'log-' + tone;
    const time = document.createElement('span');
    time.className = 'log-time';
    time.textContent = new Date().toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
    const msg = document.createElement('span');
    msg.textContent = title;
    li.append(time);
    li.insertAdjacentHTML('beforeend', ICONS[tone]);
    li.append(msg);
    log.prepend(li);
    logEmpty.hidden = true;

    if (navigator.vibrate) navigator.vibrate(tone === 'ok' ? 80 : [60, 60, 60]);
    beep(tone === 'ok');
  }

  async function submit(code) {
    const now = Date.now();
    if (busy || (recent.has(code) && now - recent.get(code) < 4000)) return;
    recent.set(code, now);
    busy = true;
    try {
      const res = await fetch('/admin/api/scan', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ event_id: eventID, code }),
      });
      const data = await res.json().catch(() => ({ status: 'error', message: 'Server error.' }));
      if (data.status === 'unauthorized') {
        location.href = '/admin/login?next=' + encodeURIComponent(location.pathname + location.search);
        return;
      }
      const who = data.name ? data.name + ': ' : '';
      if (data.status === 'awarded') {
        show('ok', who + data.message, data.badges + (data.badges === 1 ? ' stamp' : ' stamps') + ' in total');
      } else if (data.status === 'already') {
        show('warn', who + data.message);
      } else {
        show('err', who + data.message);
      }
    } catch (_) {
      show('err', 'Network error — try again.');
      recent.delete(code);
    } finally {
      busy = false;
    }
  }

  function loadJsQR() {
    return new Promise((resolve, reject) => {
      if (window.jsQR) return resolve();
      const s = document.createElement('script');
      s.src = '/static/vendor/jsQR.js';
      s.onload = resolve;
      s.onerror = reject;
      document.head.appendChild(s);
    });
  }

  async function decodeFrame() {
    if (detector) {
      const codes = await detector.detect(video);
      return codes.length ? codes[0].rawValue : null;
    }
    const w = video.videoWidth, h = video.videoHeight;
    if (!w || !h) return null;
    const scale = Math.min(1, 640 / Math.max(w, h));
    canvas.width = Math.round(w * scale);
    canvas.height = Math.round(h * scale);
    ctx.drawImage(video, 0, 0, canvas.width, canvas.height);
    const img = ctx.getImageData(0, 0, canvas.width, canvas.height);
    const code = window.jsQR(img.data, img.width, img.height, { inversionAttempts: 'dontInvert' });
    return code ? code.data : null;
  }

  async function loop() {
    try {
      if (video.readyState >= 2) {
        const code = await decodeFrame();
        if (code) await submit(code);
      }
    } catch (_) {}
    setTimeout(loop, 150);
  }

  async function start() {
    startBtn.disabled = true;
    try {
      if ('BarcodeDetector' in window) {
        try {
          const formats = await window.BarcodeDetector.getSupportedFormats();
          if (formats.includes('qr_code')) detector = new window.BarcodeDetector({ formats: ['qr_code'] });
        } catch (_) {}
      }
      if (!detector) await loadJsQR();
      const stream = await navigator.mediaDevices.getUserMedia({
        video: { facingMode: { ideal: 'environment' } },
        audio: false,
      });
      video.srcObject = stream;
      video.hidden = false;
      await video.play();
      startBtn.hidden = true;
      live.hidden = false;
      line.hidden = false;
      loop();
    } catch (err) {
      startBtn.disabled = false;
      video.hidden = true;
      const insecure = !window.isSecureContext ? ' Camera needs HTTPS (or localhost).' : '';
      show('err', 'Could not start camera.' + insecure);
    }
  }

  startBtn.addEventListener('click', start);
  manual.addEventListener('submit', (e) => {
    e.preventDefault();
    const code = manualCode.value.trim();
    if (!code) return;
    recent.delete(code);
    submit(code);
    manualCode.value = '';
    manualCode.focus();
  });
})();
