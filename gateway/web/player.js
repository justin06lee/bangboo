// The player page: <phaethon-desk> full bleed, for the desk and embed token in
// the address. It runs under a strict CSP (this file is the only script), so
// the page has nothing inline.
//
// When the page is in an iframe it also talks to the page around it. Only the
// origins the gateway was told to allow can frame it, and it answers only its
// parent.
//
//   out: {source: 'phaethon-desk', type: 'phaethon-state' | 'phaethon-takeover' | 'phaethon-notice', detail}
//   in:  {target: 'phaethon-desk', cmd: 'takeover' | 'handback' | 'focus'}
(() => {
  const q = new URLSearchParams(location.search);
  const desk = document.createElement('phaethon-desk');
  // The gateway is wherever this page is, less /embed/desk: its own origin,
  // or a path an app passes on to it (/phaethon/embed/desk).
  desk.setAttribute('src', location.origin + location.pathname.replace(/\/embed\/desk\/?$/, ''));
  desk.setAttribute('desk', q.get('desk') || '');
  desk.setAttribute('token', q.get('t') || '');
  if (q.get('controls') !== '0') desk.setAttribute('controls', '');
  for (const [param, attr] of [['fps', 'fps'], ['quality', 'quality'], ['max_w', 'max-w']]) {
    if (q.get(param)) desk.setAttribute(attr, q.get(param));
  }
  if (q.get('view_only') === '1') desk.setAttribute('view-only', '');
  document.body.append(desk);

  if (window.parent !== window) {
    for (const type of ['phaethon-state', 'phaethon-takeover', 'phaethon-notice']) {
      desk.addEventListener(type, (e) => {
        window.parent.postMessage({ source: 'phaethon-desk', type, detail: e.detail }, '*');
      });
    }
    window.addEventListener('message', (e) => {
      if (e.source !== window.parent || !e.data || e.data.target !== 'phaethon-desk') return;
      const run = { takeover: () => desk.takeOver(), handback: () => desk.handBack(), focus: () => desk.focus() }[e.data.cmd];
      if (run) Promise.resolve(run()).catch(() => {});
    });
  }
})();
