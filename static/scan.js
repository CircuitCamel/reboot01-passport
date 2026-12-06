// Event scanner: reads passport QR codes from the camera and awards the badge.
(() => {
  const root = document.getElementById('scanner');
  if (!root) return;
  const eventID = Number(root.dataset.event);
  const video = document.getElementById('video');
  const startBtn = document.getElementById('start');
  const result = document.getElementById('result');
  const log = document.getElementById('log');
  const manual = document.getElementById('manual');
  const manualCode = document.getElementById('manual-code');

  const canvas = document.createElement('canvas');
  const ctx = canvas.getContext('2d', { willReadFrequently: true });
  const recent = new Map(); // code -> timestamp, to ignore repeat reads
  let detector = null;
  let busy = false;
  let audio;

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

  function show(kind, text) {
    result.className = 'result ' + kind;
    result.textContent = text;
    const li = document.createElement('li');
    li.className = kind;
    li.textContent = new Date().toLocaleTimeString() + ' — ' + text;
    log.prepend(li);
    if (navigator.vibrate) navigator.vibrate(kind === 'awarded' ? 80 : [60, 60, 60]);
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
      const kind = data.status === 'awarded' ? 'awarded' : data.status === 'already' ? 'already' : 'error';
      const who = data.name ? data.name + ': ' : '';
      show(kind, who + data.message);
      beep(kind === 'awarded');
    } catch (_) {
      show('error', 'Network error — try again.');
      recent.delete(code);
      beep(false);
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
      await video.play();
      startBtn.hidden = true;
      loop();
    } catch (err) {
      startBtn.disabled = false;
      const insecure = !window.isSecureContext ? ' Camera needs HTTPS (or localhost).' : '';
      show('error', 'Could not start camera.' + insecure);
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
  });
})();
