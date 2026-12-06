// Ask before destructive actions.
document.querySelectorAll('form.confirm').forEach(f => {
  f.addEventListener('submit', e => {
    if (!confirm(f.dataset.confirm || 'Are you sure?')) e.preventDefault();
  });
});
