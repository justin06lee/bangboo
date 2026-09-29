/*
 * <phaethon-desk>: a desk from a bangboo gateway, live, as one element.
 *
 *   <script src="http://127.0.0.1:7077/embed/phaethon-desk.js"></script>
 *   <phaethon-desk src="http://127.0.0.1:7077" desk="tenet/ab12cd" token="bbe_..." controls
 *                  style="width:100%;height:480px"></phaethon-desk>
 *
 * It draws the desk's screen on a canvas and sends the pointer and keyboard
 * back, in the desk's own pixels. No dependencies, no build step; styles live
 * in a shadow root, so the page's CSS never reaches in and this never leaks out.
 *
 * Attributes
 *   src        the gateway's base URL. Default: this page's own origin.
 *   desk       the desk's handle: host/id from GET /v1/desks, or local/desktop.
 *   token      an embed token (bbe_...) minted by your backend with POST /v1/embed.
 *              A master token also works, for trusted pages on the same machine:
 *              the element trades it for an embed token itself, so it never
 *              goes into a URL. Embed tokens are the norm.
 *   view-only  watch, do not touch.
 *   fps, quality, max-w   stream settings (fps 1-30, JPEG quality 10-95, max frame width).
 *   controls   show a bar with the connection state and a Take over / Hand back button.
 *
 * Methods   takeOver(), handBack() (both return a promise), focus(), screenshot()
 * Events    phaethon-state    {state: connecting|live|error|closed, error?, retrying?}
 *           phaethon-frame    {width, height, count}      a frame was drawn
 *           phaethon-takeover {held}                       you took the desk, or gave it back
 *           phaethon-notice   {message, level}             something worth telling a person
 * Parts     root, bar, stage, canvas, overlay, button  (style them with ::part())
 *
 * The stream is hollow's: JSON hello and StreamInput messages, binary JPEG frames.
 */
(function () {
  'use strict';
  if (typeof customElements === 'undefined' || customElements.get('phaethon-desk')) return;

  const CSS = `
    :host{display:block;position:relative;box-sizing:border-box;background:#0b0b0d;color:#e6e6ea;
      font:13px/1.35 ui-sans-serif,system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;overflow:hidden}
    :host([hidden]){display:none}
    [hidden]{display:none!important}
    *{box-sizing:border-box}
    .root{display:flex;flex-direction:column;width:100%;height:100%}
    .bar{flex:none;display:flex;align-items:center;gap:10px;padding:6px 10px;min-height:38px;
      background:#15151a;border-bottom:1px solid #26262e}
    .pill{display:inline-flex;align-items:center;gap:6px;padding:2px 10px 2px 8px;border-radius:999px;
      background:#1f1f27;font-size:12px;white-space:nowrap}
    .pill b{font-weight:500}
    .pill i{width:8px;height:8px;border-radius:50%;background:#77777f}
    .pill[data-state=live] i{background:#3ecf6e}
    .pill[data-state=connecting] i{background:#e5a93a}
    .pill[data-state=error] i{background:#ef5b5b}
    .meta,.hint{color:#9a9aa5;font-size:12px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;min-width:0}
    .hint.held{color:#e5a93a}
    .sp{flex:1}
    button{font:inherit;color:inherit;background:#22222b;border:1px solid #33333d;border-radius:6px;
      padding:4px 12px;cursor:pointer;white-space:nowrap}
    button:hover{background:#2b2b36}
    button.primary{background:#2f6fed;border-color:#2f6fed;color:#fff}
    button.primary:hover{background:#4a82f0}
    button.handback{background:#c98a1b;border-color:#c98a1b;color:#111}
    button:focus-visible{outline:2px solid #7fb0ff;outline-offset:1px}
    .stage{flex:1 1 auto;min-height:0;position:relative;display:flex;align-items:center;justify-content:center;overflow:hidden}
    canvas{display:block;width:100%;height:auto;max-height:100%;object-fit:contain;background:#000;outline:none;
      touch-action:none;-webkit-user-select:none;user-select:none}
    canvas:focus-visible{outline:2px solid #7fb0ff;outline-offset:-2px}
    .overlay{position:absolute;inset:0;display:flex;align-items:center;justify-content:center;padding:16px;
      text-align:center;background:rgba(11,11,13,.72);color:#d8d8de;pointer-events:none}
    .toast{position:absolute;left:50%;bottom:12px;transform:translateX(-50%);max-width:90%;padding:6px 12px;
      border-radius:8px;background:rgba(20,20,26,.94);border:1px solid #33333d;pointer-events:none}
  `;

  // Keys. Printable characters are typed as characters, so the desk's own keyboard
  // layout never matters; everything else goes as an xdotool chord.
  const NAMED = {
    Enter: 'Return', Backspace: 'BackSpace', Tab: 'Tab', Escape: 'Escape', Delete: 'Delete',
    Insert: 'Insert', Home: 'Home', End: 'End', PageUp: 'Page_Up', PageDown: 'Page_Down',
    ArrowUp: 'Up', ArrowDown: 'Down', ArrowLeft: 'Left', ArrowRight: 'Right', ' ': 'space',
    ContextMenu: 'Menu', PrintScreen: 'Print',
  };
  for (let i = 1; i <= 12; i++) NAMED['F' + i] = 'F' + i;
  const BY_CODE = {
    Minus: 'minus', Equal: 'equal', BracketLeft: 'bracketleft', BracketRight: 'bracketright',
    Backslash: 'backslash', Semicolon: 'semicolon', Quote: 'apostrophe', Comma: 'comma',
    Period: 'period', Slash: 'slash', Backquote: 'grave', Space: 'space',
  };
  const MODIFIER_KEYS = new Set(['Shift', 'Control', 'Alt', 'Meta', 'CapsLock', 'OS', 'AltGraph', 'Fn', 'Dead', 'Unidentified']);
  const IS_MAC = /mac|iphone|ipad/i.test((navigator.userAgentData && navigator.userAgentData.platform) || navigator.platform || navigator.userAgent);

  function adoptStyles(root, css) {
    try {
      const sheet = new CSSStyleSheet();
      sheet.replaceSync(css);
      root.adoptedStyleSheets = [sheet];
      return;
    } catch (e) { /* no constructable stylesheets: a <style> does the same */ }
    const st = document.createElement('style');
    st.textContent = css;
    root.appendChild(st);
  }

  function el(tag, props, ...kids) {
    const n = document.createElement(tag);
    for (const [k, v] of Object.entries(props || {})) {
      if (k === 'class') n.className = v;
      else if (k === 'text') n.textContent = v;
      else n.setAttribute(k, v);
    }
    for (const kid of kids) n.append(kid);
    return n;
  }

  // A failure with a word on whether trying again could help.
  function failure(message, fatal) {
    const e = new Error(message);
    e.fatal = !!fatal;
    return e;
  }

  async function reasonOf(res) {
    let msg = res.status + ' ' + (res.statusText || '');
    try { const j = await res.json(); if (j && j.error) msg = j.error; } catch (e) { /* not JSON */ }
    return msg;
  }

  class PhaethonDesk extends HTMLElement {
    static get observedAttributes() {
      return ['src', 'desk', 'token', 'view-only', 'fps', 'quality', 'max-w', 'controls'];
    }

    constructor() {
      super();
      const root = this.attachShadow({ mode: 'open' });
      adoptStyles(root, CSS);

      this._pill = el('span', { class: 'pill', 'data-state': 'closed' }, el('i'), el('b', { text: 'idle' }));
      this._meta = el('span', { class: 'meta' });
      this._hint = el('span', { class: 'hint' });
      this._btn = el('button', { type: 'button', part: 'button', text: 'Take over' });
      this._bar = el('div', { class: 'bar', part: 'bar', hidden: '' }, this._pill, this._meta, this._hint, el('span', { class: 'sp' }), this._btn);
      this._canvas = el('canvas', { tabindex: '0', width: '1280', height: '800', part: 'canvas', role: 'img', 'aria-label': 'Desk screen' });
      this._overlay = el('div', { class: 'overlay', part: 'overlay' });
      this._toastEl = el('div', { class: 'toast', hidden: '' });
      const stage = el('div', { class: 'stage', part: 'stage' }, this._canvas, this._overlay, this._toastEl);
      root.append(el('div', { class: 'root', part: 'root' }, this._bar, stage));
      this._g = this._canvas.getContext('2d');

      this._state = 'closed';
      this._gen = 0;
      this._sock = null;
      this._opened = false;
      this._retry = 0;
      this._retryTimer = 0;
      this._restartTimer = 0;
      this._held = false;
      this._pending = false; // asked for the desk by using it; not yet told it is ours
      this._waiters = [];
      this._input = true;
      this._os = '';
      this._screenW = 1280;
      this._screenH = 800;
      this._count = 0;
      this._fpsCount = 0;
      this._everFrame = false;
      this._next = null;
      this._drawing = false;
      this._minted = null;
      this._down = 0;
      this._wheelX = 0;
      this._wheelY = 0;
      this._pendingMove = null;

      this._btn.addEventListener('click', () => {
        (this._held ? this.handBack() : this.takeOver()).then(() => this.focus(), (e) => this._toast(e.message));
      });
      this._wire();
      this._overlayText('');
      this._paintBar();
    }

    // ---- attributes and properties -----------------------------------------

    get src() { return this.getAttribute('src') || ''; }
    set src(v) { this.setAttribute('src', v); }
    get desk() { return this.getAttribute('desk') || ''; }
    set desk(v) { this.setAttribute('desk', v); }
    get token() { return this.getAttribute('token') || ''; }
    set token(v) { this.setAttribute('token', v); }
    get viewOnly() { return this.hasAttribute('view-only'); }
    set viewOnly(v) { this.toggleAttribute('view-only', !!v); }
    get controls() { return this.hasAttribute('controls'); }
    set controls(v) { this.toggleAttribute('controls', !!v); }
    get state() { return this._state; }
    get held() { return this._held; }
    get os() { return this._os; }

    attributeChangedCallback(name, old, val) {
      if (old === val) return;
      if (name === 'controls') { this._paintBar(); return; }
      if (!this.isConnected) return;
      // Several attributes are often set together: reconnect once.
      clearTimeout(this._restartTimer);
      this._restartTimer = setTimeout(() => this._restart(), 0);
    }

    connectedCallback() {
      this._paintBar();
      this._meter = setInterval(() => this._tick(), 1000);
      this._restart();
    }

    disconnectedCallback() {
      clearInterval(this._meter);
      clearTimeout(this._restartTimer);
      this._teardown();
      this._setState('closed');
    }

    // ---- methods -------------------------------------------------------------

    focus() { this._canvas.focus({ preventScroll: true }); }

    // takeOver resolves once the desk is yours: agents on it wait until you hand it back.
    takeOver() {
      if (this.viewOnly || !this._input) return Promise.reject(new Error('this view is view-only'));
      if (this._held) return Promise.resolve(true);
      return this._ask({ t: 'takeover' }, true);
    }

    handBack() {
      if (!this._held) return Promise.resolve(false);
      return this._ask({ t: 'handback' }, false);
    }

    // screenshot is the picture as it is on the canvas now, as a Blob.
    screenshot(type = 'image/png', quality) {
      return new Promise((resolve, reject) => {
        if (!this._everFrame) return reject(new Error('no frame yet'));
        this._canvas.toBlob((b) => (b ? resolve(b) : reject(new Error('could not encode the frame'))), type, quality);
      });
    }

    // ---- connection ----------------------------------------------------------

    _base() {
      const raw = this.src || location.origin;
      const u = new URL(raw, location.href);
      if (u.origin === 'null') throw failure('src is needed: this page has no origin to reach the gateway at', true);
      return u.origin + u.pathname.replace(/\/+$/, '');
    }

    _restart() {
      this._teardown();
      this._retry = 0;
      this._connect();
    }

    _teardown() {
      this._gen++;
      clearTimeout(this._retryTimer);
      const s = this._sock;
      this._sock = null;
      if (s) { try { s.close(1000); } catch (e) { /* already closed */ } }
      this._setHeld(false);
      this._pending = false;
      this._failWaiters(new Error('disconnected'));
    }

    async _connect() {
      const gen = ++this._gen;
      if (!this.desk || !this.token) {
        this._setState('closed', { reason: 'desk and token are needed' });
        this._overlayText('Set the desk and token attributes.');
        return;
      }
      this._setState('connecting', { attempt: this._retry });
      this._overlayText(this._retry ? 'Reconnecting…' : 'Connecting…');
      let url;
      try {
        const base = this._base();
        const tok = await this._embedToken(base);
        if (gen !== this._gen) return;
        const q = new URLSearchParams({ t: tok });
        for (const [attr, key] of [['fps', 'fps'], ['quality', 'quality'], ['max-w', 'max_w']]) {
          if (this.getAttribute(attr)) q.set(key, this.getAttribute(attr));
        }
        if (this.viewOnly) q.set('input', '0');
        const path = '/v1/desks/' + this.desk.split('/').map(encodeURIComponent).join('/') + '/stream?' + q;
        url = base + path;
      } catch (e) {
        if (gen === this._gen) this._failed(e, gen);
        return;
      }
      let sock;
      try {
        sock = new WebSocket(url.replace(/^http/, 'ws'));
      } catch (e) {
        this._failed(e, gen);
        return;
      }
      sock.binaryType = 'blob';
      this._sock = sock;
      this._opened = false;
      sock.onopen = () => { if (this._sock === sock) { this._opened = true; this._retry = 0; } };
      sock.onmessage = (ev) => this._onMessage(sock, ev);
      sock.onclose = (ev) => this._onClose(sock, ev, gen, url);
      sock.onerror = () => { /* onclose follows, with the code */ };
    }

    // A master token is traded for an embed token for this desk, so it goes in
    // one Authorization header and never in a URL.
    async _embedToken(base) {
      const t = this.token;
      if (t.startsWith('bbe_')) return t;
      const key = [t, this.desk, this.viewOnly].join('|');
      if (this._minted && this._minted.key === key && this._minted.exp - Date.now() > 60000) return this._minted.token;
      let res;
      try {
        res = await fetch(base + '/v1/embed', {
          method: 'POST',
          headers: { Authorization: 'Bearer ' + t, 'Content-Type': 'application/json' },
          body: JSON.stringify({ desk: this.desk, ttl_s: 3600, view_only: this.viewOnly }),
        });
      } catch (e) {
        throw failure('could not reach the gateway at ' + base, false);
      }
      if (!res.ok) throw failure(await reasonOf(res), res.status >= 400 && res.status < 500 && res.status !== 429);
      const j = await res.json();
      this._minted = { key, token: j.token, exp: Date.parse(j.expires) };
      return j.token;
    }

    // A refused socket says nothing about why to a page. The same address asked
    // plainly runs the same checks and answers 426 when all is well.
    async _diagnose(url) {
      try {
        const res = await fetch(url, { cache: 'no-store' });
        if (res.status === 426) return { fatal: false, error: '' };
        const msg = await reasonOf(res);
        return { fatal: [400, 401, 403, 404].includes(res.status), status: res.status, error: msg };
      } catch (e) {
        // Either it is not running, or it is and refuses this page's origin: a page
        // cannot tell which, and the second is the one worth naming.
        return { fatal: false, error: 'Could not reach the gateway. If it is running, start it with --allow-origin ' + location.origin + '.' };
      }
    }

    _failed(e, gen) {
      if (e.fatal) { this._fatal(e.message); return; }
      this._later(e.message, true, gen);
    }

    _fatal(message) {
      this._gen++;
      clearTimeout(this._retryTimer);
      this._setState('error', { error: message, retrying: false });
      this._overlayText(message);
    }

    _later(why, isError, gen) {
      const delay = Math.min(8000, 400 * 2 ** this._retry++);
      if (isError) this._setState('error', { error: why, retrying: true, retryIn: delay });
      else this._setState('connecting', { reconnecting: true });
      this._overlayText(why ? why.replace(/[.!]*$/, '.') + ' Trying again\u2026' : 'Reconnecting\u2026');
      clearTimeout(this._retryTimer);
      this._retryTimer = setTimeout(() => { if (gen === this._gen) this._connect(); }, delay);
    }

    async _onClose(sock, ev, gen, url) {
      if (this._sock !== sock) return; // replaced or torn down: not ours to mourn
      this._sock = null;
      this._setHeld(false);
      this._pending = false;
      this._failWaiters(new Error('disconnected'));
      if (ev.code === 4001) {
        // An embed token this element minted from a master token is replaced; one it was given is not its to replace.
        if (this._minted) { this._minted = null; this._retry = 0; this._later('', false, gen); return; }
        this._fatal('The embed token expired.');
        return;
      }
      if (!this._opened) {
        const d = await this._diagnose(url);
        if (gen !== this._gen) return;
        if (d.status === 401 && this._minted) {
          // The gateway restarted, or the embed token it made for us ran out:
          // the master token is still good for another, and if it is not, minting says so.
          this._minted = null;
          this._retry = 0;
          this._later('', false, gen);
          return;
        }
        if (d.fatal) { this._fatal(d.error); return; }
        this._later(d.error || 'Could not connect.', true, gen);
        return;
      }
      this._later(ev.reason || '', false, gen);
    }

    _onMessage(sock, ev) {
      if (this._sock !== sock) return;
      if (typeof ev.data === 'string') {
        let m;
        try { m = JSON.parse(ev.data); } catch (e) { return; }
        if (m.type === 'hello') {
          this._screenW = m.screen_w;
          this._screenH = m.screen_h;
          this._canvas.width = m.frame_w;
          this._canvas.height = m.frame_h;
          // Absent from a stream that is not the gateway's: work it out from the handle.
          this._os = m.os || (this.desk.startsWith('local/') ? '' : 'linux');
          this._input = m.input !== false;
          this._setHeld(!!m.held);
          this._paintBar();
          if (this._state !== 'live') this._setState('live', { os: this._os, width: m.screen_w, height: m.screen_h });
        } else if (m.type === 'takeover') {
          this._onTakeover(m);
        } else if (m.type === 'error') {
          this._toast(m.error);
          this._notice(m.error, 'error');
        } else if (m.type === 'notice') {
          this._toast(m.message);
          this._notice(m.message, 'info');
        }
        return;
      }
      this._next = ev.data;
      if (!this._drawing) this._draw();
    }

    // Frames are decoded one at a time, and one that arrives while another is
    // being decoded replaces any still waiting: the newest picture wins.
    async _draw() {
      this._drawing = true;
      while (this._next) {
        const blob = this._next;
        this._next = null;
        try {
          const bm = await createImageBitmap(blob);
          this._g.drawImage(bm, 0, 0, this._canvas.width, this._canvas.height);
          bm.close();
          this._count++;
          this._fpsCount++;
          if (!this._everFrame) this._everFrame = true;
          this._overlayText('');
          this._emit('phaethon-frame', { width: this._canvas.width, height: this._canvas.height, count: this._count });
        } catch (e) { /* a torn frame; the next one fixes it */ }
      }
      this._drawing = false;
    }

    // ---- taking over ---------------------------------------------------------

    _ask(msg, want) {
      return new Promise((resolve, reject) => {
        if (!this._sock || this._sock.readyState !== 1) { reject(new Error('not connected')); return; }
        const w = { want, resolve, reject, timer: 0 };
        w.timer = setTimeout(() => {
          this._waiters = this._waiters.filter((x) => x !== w);
          reject(new Error('the gateway did not answer'));
        }, 8000);
        this._waiters.push(w);
        this._send(msg);
      });
    }

    _failWaiters(err) {
      const ws = this._waiters;
      this._waiters = [];
      for (const w of ws) { clearTimeout(w.timer); w.reject(err); }
    }

    _onTakeover(m) {
      this._pending = false;
      if (m.error) {
        this._toast(m.error);
        this._notice(m.error, 'error');
        const ws = this._waiters.filter((w) => w.want);
        this._waiters = this._waiters.filter((w) => !w.want);
        for (const w of ws) { clearTimeout(w.timer); w.reject(new Error(m.error)); }
        this._setHeld(false);
        return;
      }
      this._setHeld(!!m.held);
      const done = this._waiters.filter((w) => w.want === !!m.held);
      this._waiters = this._waiters.filter((w) => w.want !== !!m.held);
      for (const w of done) { clearTimeout(w.timer); w.resolve(!!m.held); }
    }

    _setHeld(held) {
      if (this._held === held) return;
      this._held = held;
      this._paintBar();
      this._emit('phaethon-takeover', { held });
    }

    // ---- what is drawn around the screen -------------------------------------

    _setState(state, detail) {
      const changed = this._state !== state;
      this._state = state;
      this._pill.dataset.state = state;
      this._pill.lastChild.textContent = state === 'live' ? 'live' : state === 'connecting' ? 'connecting' : state === 'error' ? 'error' : 'closed';
      if (changed || detail) this._emit('phaethon-state', Object.assign({ state }, detail));
      this._paintBar();
    }

    _tick() {
      if (this._state === 'live' && this.controls) {
        this._pill.lastChild.textContent = this._fpsCount ? 'live · ' + this._fpsCount + ' fps' : 'live · still';
      }
      this._fpsCount = 0;
    }

    _paintBar() {
      this._bar.hidden = !this.controls;
      if (!this.controls) return;
      const canTake = !this.viewOnly && this._input;
      this._btn.hidden = !canTake || this._state !== 'live';
      this._btn.textContent = this._held ? 'Hand back' : 'Take over';
      this._btn.className = this._held ? 'handback' : 'primary';
      this._meta.textContent = this._state === 'live'
        ? [this._os, this._screenW + '×' + this._screenH].filter(Boolean).join(' · ') : '';
      this._hint.className = 'hint' + (this._held ? ' held' : '');
      this._hint.textContent = this._held ? 'You have this desk. Agents wait until you hand it back.'
        : !canTake && this._state === 'live' ? 'View only.' : this._state === 'live' ? 'Click the screen to take over.' : '';
    }

    _overlayText(text) {
      this._overlay.textContent = text;
      this._overlay.hidden = !text;
    }

    _toast(text, ms = 4000) {
      if (!text) return;
      this._toastEl.textContent = text;
      this._toastEl.hidden = false;
      clearTimeout(this._toastTimer);
      this._toastTimer = setTimeout(() => { this._toastEl.hidden = true; }, ms);
    }

    _emit(name, detail) {
      this.dispatchEvent(new CustomEvent(name, { detail, bubbles: true, composed: true }));
    }

    _notice(message, level) { this._emit('phaethon-notice', { message, level }); }

    // ---- input ---------------------------------------------------------------

    _send(m) {
      if (this._sock && this._sock.readyState === 1) this._sock.send(JSON.stringify(m));
    }

    _canSend() { return !this.viewOnly && this._input && this._sock && this._sock.readyState === 1; }

    // Using the desk is what takes it: the gateway takes it on the first thing
    // that is not a hover. Moves are held back until then, so hovering over the
    // picture never moves a pointer that somebody else may be using.
    _use(m) {
      if (!this._canSend()) return;
      if (!this._held) this._pending = true;
      this._send(m);
    }

    // Where an event landed, in the desk's own pixels, whatever size the canvas
    // is drawn at, letterboxing included.
    _at(e) {
      const c = this._canvas;
      const r = c.getBoundingClientRect();
      const ar = c.width / c.height;
      let left = r.left, top = r.top, w = r.width, h = r.height;
      if (w / h > ar) { const nw = h * ar; left += (w - nw) / 2; w = nw; }
      else { const nh = w / ar; top += (h - nh) / 2; h = nh; }
      const x = Math.round(((e.clientX - left) / w) * this._screenW);
      const y = Math.round(((e.clientY - top) / h) * this._screenH);
      return { x: Math.max(0, Math.min(this._screenW - 1, x)), y: Math.max(0, Math.min(this._screenH - 1, y)) };
    }

    // On a Linux desk the Command key does what Control does there. Anywhere else
    // (the Mac in front of you, Windows) it stays the desk's own Command or
    // Windows key, sent as super.
    _cmdIsCtrl() { return this._os === 'linux'; }

    _wire() {
      const c = this._canvas;
      const buttonOf = (e) => ({ 0: 1, 1: 2, 2: 3 })[e.button] || 1;

      // Moves are sent at most once a frame; the last position is what matters.
      c.addEventListener('pointermove', (e) => {
        if (!this._held && !this._pending && !this._down) return;
        const first = !this._pendingMove;
        this._pendingMove = this._at(e);
        if (first) {
          requestAnimationFrame(() => {
            if (this._pendingMove && this._canSend()) this._send(Object.assign({ t: 'move' }, this._pendingMove));
            this._pendingMove = null;
          });
        }
      });
      c.addEventListener('pointerdown', (e) => {
        if (!this._canSend()) return;
        e.preventDefault();
        this.focus();
        try { c.setPointerCapture(e.pointerId); } catch (err) { /* not capturable */ }
        this._down++;
        this._pendingMove = null;
        this._use(Object.assign({ t: 'down', b: buttonOf(e) }, this._at(e)));
      });
      const up = (e) => {
        if (!this._down) return;
        this._down = Math.max(0, this._down - 1);
        this._pendingMove = null;
        if (this._canSend()) this._send(Object.assign({ t: 'up', b: buttonOf(e) }, this._at(e)));
      };
      c.addEventListener('pointerup', up);
      c.addEventListener('pointercancel', up);
      c.addEventListener('contextmenu', (e) => e.preventDefault());

      // A notch is a notch on the desk; trackpads send many small deltas, so they
      // are added up until they make one.
      c.addEventListener('wheel', (e) => {
        if (!this._canSend()) return;
        e.preventDefault();
        const k = e.deltaMode === 1 ? 40 : e.deltaMode === 2 ? 800 : 1;
        this._wheelY += e.deltaY * k;
        this._wheelX += e.deltaX * k;
        const dy = Math.trunc(this._wheelY / 60);
        const dx = Math.trunc(this._wheelX / 60);
        if (dy || dx) {
          this._wheelY -= dy * 60;
          this._wheelX -= dx * 60;
          this._use(Object.assign({ t: 'wheel', dx, dy }, this._at(e)));
        }
      }, { passive: false });

      c.addEventListener('keydown', (e) => {
        if (!this._canSend() || e.isComposing || MODIFIER_KEYS.has(e.key)) return;
        const cmdCtrl = this._cmdIsCtrl();
        const ctrl = e.ctrlKey || (cmdCtrl && e.metaKey);
        const sup = e.metaKey && !cmdCtrl;
        // The browser's own paste chord, Command+V on a Mac and Control+V
        // elsewhere: let the paste event through, it carries the clipboard.
        if ((IS_MAC ? e.metaKey : e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'v') return;
        e.preventDefault();
        const altGr = e.getModifierState && e.getModifierState('AltGraph');
        if (e.key.length === 1 && (altGr || (!ctrl && !e.altKey && !sup))) {
          this._use({ t: 'type', text: e.key });
          return;
        }
        let key = NAMED[e.key];
        if (!key) {
          if (/^Key[A-Z]$/.test(e.code)) key = e.code.slice(3).toLowerCase();
          else if (/^Digit[0-9]$/.test(e.code)) key = e.code.slice(5);
          else if (BY_CODE[e.code]) key = BY_CODE[e.code];
          else return;
        }
        const mods = [];
        if (ctrl) mods.push('ctrl');
        if (e.altKey) mods.push('alt');
        if (e.shiftKey) mods.push('shift');
        if (sup) mods.push('super');
        this._use({ t: 'key', keys: [...mods, key].join('+') });
      });

      c.addEventListener('paste', (e) => {
        if (!this._canSend()) return;
        const text = e.clipboardData && e.clipboardData.getData('text');
        if (!text) return;
        e.preventDefault();
        this._use({ t: 'paste', text });
      });
    }
  }

  customElements.define('phaethon-desk', PhaethonDesk);
  try { window.PhaethonDesk = PhaethonDesk; } catch (e) { /* no window to hold it */ }
})();
