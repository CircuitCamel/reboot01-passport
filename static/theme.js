// Theme switcher. Loaded in <head> so the theme is set before the page paints.
// Themes: intra-dark, intra-light (from the reboot01 intra) and pixel.
// Until someone picks one, the intra theme follows the device's dark-mode setting.
(function () {
  var KEY = 'jawaz-theme';
  var THEMES = ['intra-dark', 'intra-light', 'pixel'];
  var LABELS = { 'intra-dark': 'Dark', 'intra-light': 'Light', 'pixel': 'Pixel' };
  var root = document.documentElement;
  root.classList.add('js'); // lets CSS hide things that only work with JavaScript
  var mq = window.matchMedia ? window.matchMedia('(prefers-color-scheme: light)') : null;

  function saved() {
    try {
      var t = localStorage.getItem(KEY);
      return THEMES.indexOf(t) >= 0 ? t : null;
    } catch (e) { return null; }
  }
  function save(t) {
    try { localStorage.setItem(KEY, t); } catch (e) { /* private mode etc. */ }
  }
  function fromDevice() { return mq && mq.matches ? 'intra-light' : 'intra-dark'; }
  function current() { return root.getAttribute('data-theme'); }
  function next(t) { return THEMES[(THEMES.indexOf(t) + 1) % THEMES.length]; }

  function apply(t) {
    root.setAttribute('data-theme', t);
    var meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.setAttribute('content', t === 'intra-light' ? '#F7F7F7' : t === 'pixel' ? '#2B2620' : '#1A191C');
    var btn = document.getElementById('theme-toggle');
    if (btn) {
      var label = 'Theme: ' + LABELS[t] + ' (switch to ' + LABELS[next(t)] + ')';
      btn.setAttribute('aria-label', label);
      btn.title = label;
      btn.querySelector('.theme-name').textContent = LABELS[t];
    }
  }

  apply(saved() || fromDevice());

  // Follow device changes until the visitor has chosen a theme themselves.
  if (mq) {
    var onChange = function () { if (!saved()) apply(fromDevice()); };
    if (mq.addEventListener) mq.addEventListener('change', onChange);
    else if (mq.addListener) mq.addListener(onChange);
  }

  document.addEventListener('DOMContentLoaded', function () {
    var btn = document.getElementById('theme-toggle');
    if (!btn) return;
    btn.hidden = false;
    apply(current());
    btn.addEventListener('click', function () {
      var t = next(current());
      save(t);
      apply(t);
    });
  });
})();
