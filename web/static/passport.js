// Event passport: show one spread at a time. Cover → inside cover + ID page →
// two stamp pages per spread. Prev/next, dots, the stamp list, ← → keys and
// swipes all move between spreads.
(() => {
  const spreads = Array.from(document.querySelectorAll('.pp-spread'));
  if (!spreads.length) return;
  const last = spreads.length - 1;
  const prev = document.getElementById('pp-prev');
  const next = document.getElementById('pp-next');
  const label = document.getElementById('pp-nav-label');
  const stage = document.getElementById('pp-stage');
  const dots = Array.from(document.querySelectorAll('.pp-dot'));
  const stampButtons = Array.from(document.querySelectorAll('.pp-ev'));
  let current = 0;

  function show(i, animate) {
    i = Math.max(0, Math.min(last, i));
    current = i;
    spreads.forEach((s, k) => {
      s.classList.toggle('is-current', k === i);
      s.classList.remove('pp-anim');
    });
    if (animate) {
      void spreads[i].offsetWidth; // restart the open animation
      spreads[i].classList.add('pp-anim');
    }
    label.textContent = spreads[i].dataset.label;
    prev.disabled = i === 0;
    next.disabled = i === last;
    prev.querySelector('.pp-btn-label').textContent = i === 1 ? 'Close' : 'Previous';
    next.querySelector('.pp-btn-label').textContent = i === 0 ? 'Open' : 'Next';
    dots.forEach(d => d.setAttribute('aria-current', String(Number(d.dataset.go) === i)));
    stampButtons.forEach(b => b.setAttribute('aria-pressed', String(Number(b.dataset.go) === i)));
    history.replaceState(null, '', i ? '#' + i : location.pathname + location.search);
  }

  prev.addEventListener('click', () => show(current - 1, true));
  next.addEventListener('click', () => show(current + 1, true));
  document.querySelectorAll('[data-next]').forEach(b => b.addEventListener('click', () => show(current + 1, true)));
  dots.forEach(d => d.addEventListener('click', () => show(Number(d.dataset.go), true)));
  stampButtons.forEach(b => b.addEventListener('click', () => {
    show(Number(b.dataset.go), true);
    stage.scrollIntoView({ behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth', block: 'start' });
  }));

  // Arrow keys, unless typing or a dialog is open.
  document.addEventListener('keydown', (e) => {
    if (e.altKey || e.ctrlKey || e.metaKey || document.querySelector('dialog[open]')) return;
    if (e.target.closest && e.target.closest('input, textarea, select')) return;
    if (e.key === 'ArrowRight') show(current + 1, true);
    else if (e.key === 'ArrowLeft') show(current - 1, true);
  });

  // Swipe between spreads on touch screens.
  let startX = null, startY = null;
  stage.addEventListener('touchstart', (e) => { startX = e.touches[0].clientX; startY = e.touches[0].clientY; }, { passive: true });
  stage.addEventListener('touchend', (e) => {
    if (startX === null) return;
    const dx = e.changedTouches[0].clientX - startX;
    const dy = e.changedTouches[0].clientY - startY;
    if (Math.abs(dx) > 50 && Math.abs(dx) > Math.abs(dy) * 1.5) show(current + (dx < 0 ? 1 : -1), true);
    startX = null;
  });

  // Tapping the QR on the ID page opens it large (the link works without JavaScript).
  const dialog = document.getElementById('pp-qr-dialog');
  if (dialog && typeof dialog.showModal === 'function') {
    document.querySelectorAll('[data-qr-open]').forEach(a => a.addEventListener('click', (e) => {
      e.preventDefault();
      dialog.showModal();
    }));
    dialog.addEventListener('click', (e) => { if (e.target === dialog) dialog.close(); });
  }

  const fromHash = parseInt(location.hash.slice(1), 10);
  show(Number.isFinite(fromHash) ? fromHash : 0, false);
})();
