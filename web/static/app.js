// Small behaviours for the sign-in pages and the council dashboard.
// Everything degrades without JavaScript: forms still submit, the event form
// stays open, deletes happen without the confirmation step.
(() => {
  // Password show/hide.
  document.querySelectorAll('.input-eye').forEach((btn) => {
    const input = document.getElementById(btn.getAttribute('aria-controls'));
    if (!input) return;
    btn.addEventListener('click', () => {
      const show = input.type === 'password';
      input.type = show ? 'text' : 'password';
      btn.setAttribute('aria-pressed', String(show));
      btn.setAttribute('aria-label', show ? 'Hide password' : 'Show password');
      input.focus();
    });
  });

  // Dismissible banners; also drop ?msg= so a refresh doesn't repeat it.
  document.querySelectorAll('.banner-x').forEach((btn) => {
    btn.addEventListener('click', () => {
      btn.closest('.banner').remove();
      const url = new URL(location.href);
      ['msg', 't', 'f'].forEach((k) => url.searchParams.delete(k));
      history.replaceState(null, '', url.pathname + url.search + url.hash);
    });
  });

  // Open/close panels (the new-event form).
  document.querySelectorAll('[data-toggle]').forEach((btn) => {
    const panel = document.getElementById(btn.dataset.toggle);
    if (!panel) return;
    btn.addEventListener('click', () => {
      const open = panel.dataset.open !== 'true';
      panel.dataset.open = String(open);
      document.querySelectorAll(`[data-toggle="${panel.id}"][aria-expanded]`)
        .forEach((b) => b.setAttribute('aria-expanded', String(open)));
      if (open) {
        const first = panel.querySelector('input:not([type=hidden]), select, textarea');
        if (first) first.focus();
      }
    });
  });

  // Confirm before deleting (or issuing new passports).
  const dlg = document.getElementById('confirm-dialog');
  if (dlg && typeof dlg.showModal === 'function') {
    const title = dlg.querySelector('.dlg-title');
    const text = dlg.querySelector('.dlg-text');
    const ok = dlg.querySelector('[data-confirm-ok]');
    let pending = null;
    const COPY = {
      event: ['Its stamp will be removed from every passport. This can’t be undone.', 'Delete event'],
      student: ['All their passports and stamps will be deleted. This can’t be undone.', 'Delete student'],
      issue: ['Every student gets a new, empty passport today, valid until the date you chose. The current passports move to their shelf with all their stamps. This can’t be undone.', 'Issue passports', 'Issue new passports?'],
    };
    document.querySelectorAll('form[data-confirm]').forEach((form) => {
      form.addEventListener('submit', (e) => {
        if (form.dataset.confirmed === 'true') return;
        e.preventDefault();
        const [body, label, heading] = COPY[form.dataset.confirm] || COPY.event;
        title.textContent = heading || `Delete ${form.dataset.target}?`;
        // SVG elements have no .hidden property, so set the attribute itself.
        const kind = form.dataset.confirm === 'issue' ? 'issue' : 'delete';
        dlg.querySelectorAll('[data-dlg-icon]').forEach((s) => s.toggleAttribute('hidden', s.dataset.dlgIcon !== kind));
        text.textContent = body;
        ok.textContent = label;
        pending = form;
        dlg.showModal();
      });
    });
    ok.addEventListener('click', () => {
      if (!pending) return;
      pending.dataset.confirmed = 'true';
      dlg.close();
      pending.requestSubmit ? pending.requestSubmit() : pending.submit();
    });
    dlg.querySelector('[data-confirm-cancel]').addEventListener('click', () => { pending = null; dlg.close(); });
    dlg.addEventListener('click', (e) => { if (e.target === dlg) { pending = null; dlg.close(); } });
  }

  // Filter students as you type.
  const search = document.getElementById('st-search');
  if (search) {
    const rows = Array.from(document.querySelectorAll('.st-row[data-search]'));
    const none = document.getElementById('st-none');
    const term = document.getElementById('st-none-q');
    search.addEventListener('input', () => {
      const q = search.value.trim().toLowerCase();
      let shown = 0;
      rows.forEach((r) => {
        const hit = !q || r.dataset.search.includes(q);
        r.hidden = !hit;
        if (hit) shown++;
      });
      if (none) {
        none.hidden = shown > 0;
        term.textContent = search.value.trim();
      }
    });
  }
})();
