// Passport book: show one page at a time and flip with arrows, keys or swipes.
(() => {
  const pages = Array.from(document.querySelectorAll('.book .page'));
  const prev = document.getElementById('prev');
  const next = document.getElementById('next');
  if (!pages.length) return;

  let current = 0;
  let audio;

  // Tiny synthesized paper rustle (no audio files needed).
  function rustle() {
    try {
      audio = audio || new (window.AudioContext || window.webkitAudioContext)();
      const len = audio.sampleRate * 0.12;
      const buf = audio.createBuffer(1, len, audio.sampleRate);
      const data = buf.getChannelData(0);
      for (let i = 0; i < len; i++) data[i] = (Math.random() * 2 - 1) * Math.pow(1 - i / len, 2);
      const src = audio.createBufferSource();
      const filter = audio.createBiquadFilter();
      const gain = audio.createGain();
      filter.type = 'bandpass'; filter.frequency.value = 2500; filter.Q.value = 0.7;
      gain.gain.value = 0.25;
      src.buffer = buf;
      src.connect(filter).connect(gain).connect(audio.destination);
      src.start();
    } catch (_) { /* sound is optional */ }
  }

  function show(n, dir, sound) {
    n = Math.max(0, Math.min(pages.length - 1, n));
    if (n === current && dir) return;
    current = n;
    pages.forEach((p, i) => {
      p.hidden = i !== n;
      p.classList.remove('turn-next', 'turn-prev');
    });
    if (dir) {
      void pages[n].offsetWidth; // restart animation
      pages[n].classList.add(dir > 0 ? 'turn-next' : 'turn-prev');
      if (sound) rustle();
    }
    prev.hidden = n === 0;
    next.hidden = n === pages.length - 1;
    history.replaceState(null, '', '#' + (n + 1));
  }

  const go = (d) => show(current + d, d, true);
  prev.addEventListener('click', () => go(-1));
  next.addEventListener('click', () => go(1));

  document.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowRight' || e.key === 'PageDown') go(1);
    else if (e.key === 'ArrowLeft' || e.key === 'PageUp') go(-1);
    else if (e.key === 'Home') show(0, -1, true);
    else if (e.key === 'End') show(pages.length - 1, 1, true);
  });

  let startX = null, startY = null;
  const book = document.getElementById('book');
  book.addEventListener('touchstart', (e) => {
    startX = e.touches[0].clientX; startY = e.touches[0].clientY;
  }, { passive: true });
  book.addEventListener('touchend', (e) => {
    if (startX === null) return;
    const dx = e.changedTouches[0].clientX - startX;
    const dy = e.changedTouches[0].clientY - startY;
    if (Math.abs(dx) > 40 && Math.abs(dx) > Math.abs(dy)) go(dx < 0 ? 1 : -1);
    startX = null;
  });

  const fromHash = parseInt(location.hash.slice(1), 10);
  show(Number.isFinite(fromHash) ? fromHash - 1 : 0, 0, false);
})();
