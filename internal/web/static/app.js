// Thicket web app: a call with Patch. No framework, no build step: it
// ships inside the Go binary. Patch sits in the middle of the screen in a
// dithered tile, as on a video call; the transcript, the lab, routines and
// memory open beside it. State lives in S; render functions rebuild small
// regions.
'use strict';

const $app = document.getElementById('app');
const MOBILE = window.matchMedia('(max-width: 900px)');
const REDUCED = window.matchMedia('(prefers-reduced-motion: reduce)');
const TYPING_MS = 90_000;
const LAB_EVERY = 60_000;

const S = {
  me: null,
  bot: null,          // Patch: the one sprig
  chat: '',           // its chat id
  sprigs: new Map(),  // id -> sprig (the roster; Patch first)
  chats: new Map(),   // chat -> {messages, more, loaded, loading}
  audio: new Map(),   // chat -> message id -> parts of a spoken reply that arrived
  typing: new Map(),  // chat -> timestamp
  routines: new Map(), // sprig id -> routines
  proactive: new Map(), // sprig id -> {daily_messages, sent_today, held}
  detailsAt: new Map(),
  status: {},
  drafts: new Map(),
  latest: new Map(),  // chat -> last message
  lastRead: load('thicket.read', {}),
  online: true,
  session: 0,         // bumped on sign-out; stale responses are dropped
  panel: load('thicket.panel', 'chat'), // 'chat' | 'lab' | 'routines' | 'memory' | ''
  mode: load('thicket.mode', 'bayer4'), // the tile's look: bayer4 | bayer8 | ascii
  lab: null,          // the last /api/lab answer
  labAt: 0,
  labBusy: false,
  speakUntil: 0,      // the mouth moves until then
  caption: null,      // the message shown as captions
  deleted: new Set(), // ids of messages deleted here: a late update can't bring one back
};

// ---------- small helpers ----------

function load(key, def) {
  try { const v = JSON.parse(localStorage.getItem(key)); return v ?? def; } catch { return def; }
}

function save(key, v) {
  try { localStorage.setItem(key, JSON.stringify(v)); } catch { /* private mode */ }
}

// h builds elements. Children may be strings (always text, never HTML),
// nodes, arrays, or falsy (skipped).
function h(tag, attrs, ...kids) {
  const [name, ...classes] = tag.split('.');
  const el = document.createElement(name || 'div');
  if (classes.length) el.className = classes.join(' ');
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k === 'class') el.className += (el.className ? ' ' : '') + v;
    else if (k === 'style' && typeof v === 'object') Object.entries(v).forEach(([p, val]) => el.style.setProperty(p, val));
    else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'html') el.innerHTML = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  const add = (c) => {
    if (c == null || c === false) return;
    if (Array.isArray(c)) c.forEach(add);
    else el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  };
  kids.forEach(add);
  return el;
}

const ICONS = {
  chat: '<path d="M4 5h16v11H9l-5 4z"/>',
  server: '<rect x="3" y="4" width="18" height="7"/><rect x="3" y="13" width="18" height="7"/><path d="M7 7.5h.01M7 16.5h.01"/>',
  leaf: '<path d="M5 19c6 0 13-4 14-15-8 0-14 4-14 11v4z"/><path d="M5 19c3-4 6-6 10-8"/>',
  search: '<circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/>',
  send: '<path d="M5 12h14"/><path d="m13 6 6 6-6 6"/>',
  split: '<rect x="3" y="4" width="18" height="16" rx="3"/><path d="M12 4v16"/>',
  close: '<path d="M6 6l12 12M18 6 6 18"/>',
  info: '<rect x="3" y="4" width="18" height="16" rx="3"/><path d="M15 4v16"/>',
  back: '<path d="m15 18-6-6 6-6"/>',
  sun: '<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/>',
  moon: '<path d="M20 14.5A8 8 0 1 1 9.5 4 6.5 6.5 0 0 0 20 14.5z"/>',
  auto: '<circle cx="12" cy="12" r="9"/><path d="M12 3v18" /><path d="M12 3a9 9 0 0 1 0 18z" fill="currentColor"/>',
  bell: '<path d="M6 8a6 6 0 1 1 12 0c0 7 3 9 3 9H3s3-2 3-9"/><path d="M10.3 21a1.9 1.9 0 0 0 3.4 0"/>',
  out: '<path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"/><path d="m16 17 5-5-5-5"/><path d="M21 12H9"/>',
  home: '<path d="M3 11.5 12 4l9 7.5"/><path d="M5 10v10h14V10"/>',
  check: '<path d="m5 12 5 5 9-10"/>',
  x: '<path d="M7 7l10 10M17 7 7 17"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
  sliders: '<path d="M4 7h9M17 7h3M4 17h3M11 17h9"/><circle cx="15" cy="7" r="2"/><circle cx="9" cy="17" r="2"/>',
  key: '<circle cx="8" cy="15" r="4"/><path d="m10.8 12.2 8.7-8.7M17 6l2 2M15 8l2 2"/>',
  pin: '<path d="M9 4h6l-1 6 4 3v2H6v-2l4-3z"/><path d="M12 15v6"/>',
  brain: '<path d="M9.5 4a3 3 0 0 0-3 3 3 3 0 0 0-2 5 3 3 0 0 0 2 5 3 3 0 0 0 5.5 1.5V5.5A2.5 2.5 0 0 0 9.5 4z"/><path d="M14.5 4a3 3 0 0 1 3 3 3 3 0 0 1 2 5 3 3 0 0 1-2 5 3 3 0 0 1-5.5 1.5"/>',
  trash: '<path d="M4 7h16"/><path d="M10 11v6M14 11v6"/><path d="M6 7l1 13h10l1-13"/><path d="M9 7V4h6v3"/>',
  clip: '<path d="m20 11.5-8.2 8.2a5 5 0 0 1-7.1-7.1l8.6-8.6a3.4 3.4 0 0 1 4.8 4.8l-8.5 8.5a1.7 1.7 0 0 1-2.4-2.4l7.8-7.8"/>',
  mic: '<rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5 11a7 7 0 0 0 14 0"/><path d="M12 18v3"/>',
  stop: '<rect x="7" y="7" width="10" height="10" rx="2" fill="currentColor"/>',
  shield: '<path d="M12 3 5 6v5c0 4.5 3 8 7 10 4-2 7-5.5 7-10V6z"/>',
  link: '<path d="M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1"/><path d="M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1"/>',
  memory: '<path d="M12 21s-7-4.4-7-10a4 4 0 0 1 7-2.6A4 4 0 0 1 19 11c0 5.6-7 10-7 10z"/>',
  coin: '<circle cx="12" cy="12" r="9"/><path d="M14.5 9.2c-.5-.8-1.4-1.2-2.5-1.2-1.5 0-2.6.8-2.6 2s1 1.7 2.6 2 2.7.8 2.7 2-1.1 2-2.7 2c-1.2 0-2.2-.5-2.7-1.3M12 6v2M12 16v2"/>',
  users: '<circle cx="9" cy="8" r="3.5"/><path d="M2.5 20a6.5 6.5 0 0 1 13 0"/><path d="M16 4.5a3.5 3.5 0 0 1 0 7M18 14a6.5 6.5 0 0 1 3.5 6"/>',
};

function icon(name, cls) {
  const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  s.setAttribute('viewBox', '0 0 24 24');
  s.setAttribute('class', 'i' + (cls ? ' ' + cls : ''));
  s.setAttribute('aria-hidden', 'true');
  s.innerHTML = ICONS[name];
  return s;
}


async function api(path, opts = {}) {
  const init = { method: opts.method || 'GET', credentials: 'same-origin', headers: { 'X-Thicket': '1' } };
  if (opts.body instanceof FormData) {
    init.body = opts.body; // the browser sets the multipart boundary
  } else if (opts.body !== undefined) {
    init.headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(opts.body);
  }
  const res = await fetch(path, init);
  let data = {};
  try { data = await res.json(); } catch { /* empty body */ }
  if (!res.ok) {
    const err = new Error(data.error || res.statusText);
    err.status = res.status;
    // The session expired or was revoked: clean up as on sign-out.
    if (res.status === 401 && path !== '/api/login' && S.me) endSession();
    throw err;
  }
  return data;
}

function relTime(at) {
  const s = (Date.now() - new Date(at)) / 1000;
  if (s < 90) return 'just now';
  if (s < 3600) return `${Math.round(s / 60)} min ago`;
  if (s < 86400) return `${Math.round(s / 3600)} h ago`;
  return `${Math.round(s / 86400)} d ago`;
}

function clock(iso) { return new Date(iso).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }); }

function dayLabel(d) {
  const today = new Date(); const y = new Date(Date.now() - 86400000);
  if (d.toDateString() === today.toDateString()) return 'Today';
  if (d.toDateString() === y.toDateString()) return 'Yesterday';
  return d.toLocaleDateString([], { weekday: 'long', month: 'short', day: 'numeric' });
}

function plain(md) {
  return md.replace(/```[\s\S]*?```/g, '[code]').replace(/[*_`#>]/g, '').replace(/\s+/g, ' ').trim();
}

let toastTimer;

function toast(text) {
  document.querySelector('.toast')?.remove();
  const t = h('div.toast', { role: 'status' }, text);
  document.body.append(t);
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.remove(), 3500);
}

const ESC = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };

const esc = (s) => s.replace(/[&<>"']/g, (c) => ESC[c]);

// emphasis applies the markup that never makes attributes.
const emphasis = (s) => s
  .replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>')
  .replace(/(^|[^*\w])\*([^*\n]+)\*(?!\w)/g, '$1<em>$2</em>')
  .replace(/(^|[^_\w])_([^_\n]+)_(?!\w)/g, '$1<em>$2</em>')
  .replace(/~~([^~\n]+)~~/g, '<del>$1</del>');

// inline renders one line. Code spans and links are set aside as
// placeholders as soon as they're made, so no later rule can match inside
// a tag it already wrote (a URL inside an href becoming a second link
// would end the attribute early and let message text add its own).
function inline(src) {
  const kept = [];
  const keep = (html) => { kept.push(html); return `\u0000${kept.length - 1}\u0000`; };
  const link = (url, label) => keep(`<a href="${url}" target="_blank" rel="noopener noreferrer">${label}</a>`);
  let s = esc(src.replace(/\u0000/g, '')).replace(/`([^`\n]+)`/g, (_, c) => keep(`<code>${c}</code>`));
  s = s
    .replace(/\[([^\]\n]+)\]\((https?:\/\/[^\s)\u0000]+)\)/g, (_, label, url) => link(url, emphasis(label)))
    .replace(/(^|[\s(])(https?:\/\/[^\s<)\u0000]+[^\s<).,!?:;'"\u0000])/g, (_, pre, url) => pre + link(url, url));
  s = emphasis(s);
  // Placeholders can nest (a code span in a link's label): undo until none are left.
  for (let i = 0; i < 4 && s.includes('\u0000'); i++) s = s.replace(/\u0000(\d+)\u0000/g, (_, n) => kept[+n]);
  return s;
}

function blocks(src) {
  const out = [];
  let para = [], list = null;
  const flushPara = () => { if (para.length) out.push('<p>' + para.map(inline).join('<br>') + '</p>'); para = []; };
  const flushList = () => { if (list) out.push(`<${list.tag}>` + list.items.map((i) => `<li>${inline(i)}</li>`).join('') + `</${list.tag}>`); list = null; };
  for (const line of src.split('\n')) {
    let m;
    if (!line.trim()) { flushPara(); flushList(); continue; }
    if ((m = line.match(/^\s*[-*•]\s+(.*)$/))) { flushPara(); if (list?.tag !== 'ul') { flushList(); list = { tag: 'ul', items: [] }; } list.items.push(m[1]); continue; }
    if ((m = line.match(/^\s*\d+[.)]\s+(.*)$/))) { flushPara(); if (list?.tag !== 'ol') { flushList(); list = { tag: 'ol', items: [] }; } list.items.push(m[1]); continue; }
    flushList();
    if ((m = line.match(/^#{1,4}\s+(.*)$/))) { flushPara(); out.push(`<h4>${inline(m[1])}</h4>`); continue; }
    if ((m = line.match(/^>\s?(.*)$/))) { flushPara(); out.push(`<blockquote>${inline(m[1])}</blockquote>`); continue; }
    para.push(line);
  }
  flushPara(); flushList();
  return out.join('');
}

function md(src) {
  return src.split('```').map((part, i) => {
    if (i % 2 === 0) return blocks(part);
    const nl = part.indexOf('\n');
    const body = nl >= 0 && /^[\w+#.-]*$/.test(part.slice(0, nl).trim()) ? part.slice(nl + 1) : part;
    return `<pre><code>${esc(body.replace(/\n$/, ''))}</code></pre>`;
  }).join('');
}

// ---------- boot & sign-in ----------

function showGate(title, text, ...rest) {
  $app.className = '';
  $app.replaceChildren(h('div.gate', {}, tileCanvas(),
    h('div.gate-card', {}, h('div.gate-mark', {}, 'thicket'), h('h1', {}, title), text && h('p', {}, text), ...rest)));
  sizeTile(); wakeTile();
}

function showLogin() {
  const token = location.hash.slice(1);
  const problem = new URLSearchParams(location.search).get('error');
  history.replaceState(null, '', '/login'); // keep the token out of history
  if (!token) return showSignedOut(problem);
  const err = h('p.err', { role: 'alert' });
  const btn = h('button.btn', {
    onclick: async () => {
      btn.disabled = true; btn.textContent = 'Signing in…'; err.textContent = '';
      try {
        await api('/api/login', { method: 'POST', body: { token } });
        location.replace('/');
      } catch (e) {
        err.textContent = e.message; btn.disabled = false; btn.textContent = 'Continue';
      }
    },
  }, 'Continue');
  // A button press (not the page load) redeems the link, so link
  // previews in chat apps can't use it up.
  showGate('Welcome to Thicket', 'Your homelab bot is ready when you are.', btn, err);
  btn.focus();
}

function field(label, attrs) {
  const input = h('input.field', attrs);
  return [h('label.field-label', {}, h('span', {}, label), input), input];
}

// oidcButton starts single sign-on (with an invite, if there is one).
function oidcButton(name, invite) {
  const err = h('p.err', { role: 'alert' });
  const btn = h('button.btn.secondary', {
    type: 'button',
    onclick: async () => {
      btn.disabled = true; err.textContent = '';
      try {
        const r = await api('/api/oidc/start', { method: 'POST', body: { invite: invite || '' } });
        location.assign(r.url);
      } catch (e) { err.textContent = e.message; btn.disabled = false; }
    },
  }, 'Continue with ' + name);
  return [btn, err];
}

async function showSignedOut(problem) {
  let opts = { password: true };
  try { opts = await api('/api/auth'); } catch { /* offer the basics */ }
  const [userLabel, user] = field('Username', { name: 'username', autocomplete: 'username', autocapitalize: 'none', spellcheck: 'false', required: true });
  const [pwLabel, pw] = field('Password', { name: 'password', type: 'password', autocomplete: 'current-password', required: true });
  const err = h('p.err', { role: 'alert' }, problem || '');
  const btn = h('button.btn', { type: 'submit' }, 'Sign in');
  const form = h('form.signin', {
    onsubmit: async (ev) => {
      ev.preventDefault();
      btn.disabled = true; btn.textContent = 'Signing in…'; err.textContent = '';
      try {
        await api('/api/login', { method: 'POST', body: { username: user.value.trim(), password: pw.value } });
        location.replace('/');
      } catch (e) {
        err.textContent = e.message; btn.disabled = false; btn.textContent = 'Sign in'; pw.select();
      }
    },
  }, userLabel, pwLabel, btn);
  showGate('Sign in to Thicket', null,
    opts.oidc && oidcButton(opts.oidc.name),
    opts.oidc && h('div.or', {}, 'or'),
    form, err,
    h('details.link-help', {}, h('summary', {}, 'No password? Use a one-time link'),
      h('div.steps', {},
        h('div', {}, h('b', {}, '1'), h('span', {}, 'In a Discord or Telegram DM, ask Patch for a “web app link”.')),
        h('div', {}, h('b', {}, '2'), h('span', {}, 'Or on the server run ', h('code', {}, 'thicket web link'), '.')))));
  (opts.oidc ? null : user)?.focus();
}

async function showInvite() {
  const token = location.hash.slice(1);
  history.replaceState(null, '', '/invite'); // keep the token out of history
  if (!token) return showSignedOut('That invite link is incomplete. Copy the whole link and try again.');
  let inv;
  try {
    inv = await api('/api/invite/check', { method: 'POST', body: { token } });
  } catch (e) { return showSignedOut(e.message); }
  const [userLabel, user] = field('Choose a username', { name: 'username', autocomplete: 'username', autocapitalize: 'none', spellcheck: 'false', required: true, minlength: 2, maxlength: 32 });
  const [pwLabel, pw] = field('Choose a password', { name: 'password', type: 'password', autocomplete: 'new-password', required: true, minlength: 10 });
  const [againLabel, again] = field('Type it again', { name: 'again', type: 'password', autocomplete: 'new-password', required: true });
  const err = h('p.err', { role: 'alert' });
  const btn = h('button.btn', { type: 'submit' }, 'Create my account');
  const form = h('form.signin', {
    onsubmit: async (ev) => {
      ev.preventDefault();
      err.textContent = '';
      if (pw.value !== again.value) { err.textContent = 'The two passwords don’t match.'; return; }
      btn.disabled = true; btn.textContent = 'Setting up…';
      try {
        await api('/api/invite', { method: 'POST', body: { token, username: user.value.trim(), password: pw.value } });
        location.replace('/');
      } catch (e) { err.textContent = e.message; btn.disabled = false; btn.textContent = 'Create my account'; }
    },
  }, userLabel, pwLabel, h('small.hint', {}, 'At least 10 characters. A few words make a good one.'), againLabel, btn);
  showGate(inv.name ? `Welcome, ${inv.name}` : 'You’re invited', 'You’ve been invited to this Thicket' + (inv.role === 'admin' ? ' as an admin' : '') + '.',
    inv.oidc && oidcButton(inv.oidc.name, token), inv.oidc && h('div.or', {}, 'or'), form, err);
  user.focus();
}

// ---------- account ----------

// accountSection is "Your account" in the settings dialog: name and
// timezone, the weekly digest, signing in, and sessions.
function accountSection() {
  const box = h('div.acct', {}, h('p.d-empty', {}, 'Loading…'));
  fillAccount(box).catch((e) => box.replaceChildren(h('p.d-empty', {}, 'Couldn’t load your account: ' + e.message)));
  return box;
}

async function fillAccount(box) {
  const acct = await api('/api/account');
  const err = h('p.err', { role: 'alert' });
  const fields = [];
  let user;
  if (!acct.username) {
    const [l, i] = field('Username', { autocomplete: 'username', autocapitalize: 'none', spellcheck: 'false', required: true });
    fields.push(l); user = i;
  }
  let cur;
  if (acct.has_password) {
    const [l, i] = field('Current password', { type: 'password', autocomplete: 'current-password', required: true });
    fields.push(l); cur = i;
  }
  const [nl, next] = field(acct.has_password ? 'New password' : 'Password', { type: 'password', autocomplete: 'new-password', required: true, minlength: 10 });
  fields.push(nl);
  const btn = h('button.btn', { type: 'submit' }, acct.has_password ? 'Change password' : 'Set password');
  const form = h('form.signin', {
    onsubmit: async (ev) => {
      ev.preventDefault();
      btn.disabled = true; err.textContent = '';
      try {
        const r = await api('/api/account/password', { method: 'POST', body: { username: user?.value.trim() || '', current: cur?.value || '', new: next.value } });
        toast(r.signed_out ? `Password saved. Signed out ${r.signed_out} other session${r.signed_out === 1 ? '' : 's'}.` : 'Password saved.');
        // The form depends on what's now set (a username, a password).
        await fillAccount(box);
      } catch (e) { err.textContent = e.message; btn.disabled = false; }
    },
  }, fields, btn);
  const me = S.me.user;
  const [nameL, nameI] = field('Name (what Patch calls you)', { autocomplete: 'name', maxlength: 60, value: me.name || '' });
  const [tzL, tzI] = field('Timezone', { placeholder: 'America/New_York', autocapitalize: 'none', spellcheck: 'false', value: me.timezone || '', list: 'tz-list' });
  let zones = [];
  try { zones = Intl.supportedValuesOf('timeZone'); } catch { /* an older browser: type it */ }
  const here = Intl.DateTimeFormat().resolvedOptions().timeZone;
  const pErr = h('p.err', { role: 'alert' });
  const pBtn = h('button.btn', { type: 'submit' }, 'Save');
  const profile = h('form.signin', {
    onsubmit: async (ev) => {
      ev.preventDefault();
      pBtn.disabled = true; pErr.textContent = '';
      try {
        await api('/api/account/profile', { method: 'POST', body: { name: nameI.value.trim(), timezone: tzI.value.trim() } });
        await refreshMe(); renderChrome();
        toast('Saved.');
      } catch (e) { pErr.textContent = e.message; }
      pBtn.disabled = false;
    },
  }, nameL, tzL, h('datalist', { id: 'tz-list' }, zones.map((z) => h('option', { value: z }))),
  !me.timezone && here && h('small.hint', {}, 'This device is on ', h('button.linkish', { type: 'button', onclick: () => { tzI.value = here; } }, here), '.'),
  pErr, pBtn);
  // The weekly digest (adults): how they want it. The day and time are
  // household settings.
  let digest = null;
  {
    try {
      const d = await api('/api/digest');
      const labels = { always: 'Every week (one line in a quiet week)', skip_empty: 'Only weeks with something in it', off: 'Off' };
      const sel = h('select.field', {
        'aria-label': 'Weekly digest',
        onchange: async () => {
          try { await api('/api/digest', { method: 'PUT', body: { mode: sel.value } }); d.mode = sel.value; toast('Saved.'); }
          catch (e) { toast('Couldn’t save it: ' + e.message); sel.value = d.mode; }
        },
      }, d.modes.map((m) => h('option', { value: m, selected: m === d.mode }, labels[m] || m)));
      const when = !d.day || d.day === 'off' ? 'The weekly digest is switched off.'
        : `It comes ${d.day[0].toUpperCase() + d.day.slice(1)}s at ${d.time}, your time: what Patch did, what needs you, what it cost.`;
      digest = [h('h3', {}, 'Weekly digest'), h('label.field-label', {}, h('span', {}, 'Send it'), sel), h('p.muted', {}, when)];
    } catch { /* not available: leave it out */ }
  }
  const rows = acct.sessions.map((s) => h('li.session', {},
    h('div', {}, h('b', {}, s.device), s.current && h('span.tag', {}, 'this one'),
      h('small', {}, `${{ link: 'sign-in link', password: 'password', oidc: 'single sign-on', invite: 'invite' }[s.method] || s.method} · active ${relTime(s.last_seen)}`)),
    !s.current && h('button.chip', {
      onclick: async (ev) => {
        try { await api('/api/account/sessions/' + encodeURIComponent(s.id), { method: 'DELETE' }); ev.target.closest('li').remove(); toast('Signed out'); }
        catch (e) { toast('Couldn’t sign it out: ' + e.message); }
      },
    }, 'Sign out')));
  box.replaceChildren(...[
    h('h3', {}, 'About you'),
    profile,
    ...(digest || []),
    h('h3', {}, 'Signing in'),
    acct.username ? h('p.muted', {}, 'Username: ', h('b', {}, acct.username)) : h('p.muted', {}, 'Set a username and password to sign in without a link.'),
    acct.oidc && h('p.muted', {}, 'You can also sign in with single sign-on.'),
    form, err,
    h('h3', {}, 'Where you’re signed in'),
    h('ul.sessions', {}, rows)].filter(Boolean));
}

// ---------- the tile: Patch, dithered ----------
// One canvas, drawn as a field of values from 0 (ground) to 1 (ink):
// smoke drifting around a lit sphere with two eyes, which is Patch. The
// field is ordered-dithered through a Bayer matrix at a 4 px pixel (or
// 3 px for 8x8), or set as ASCII type. Smoke thickens and speeds up
// while Patch works, the mouth moves while it speaks, and the eyes
// narrow when the lab has a critical issue. It holds still for people
// who ask for reduced motion.

const BAYER4 = [0, 8, 2, 10, 12, 4, 14, 6, 3, 11, 1, 9, 15, 7, 13, 5].map((v) => (v + 0.5) / 16);
const BAYER8 = (() => {
  const m = [];
  for (let y = 0; y < 8; y++) for (let x = 0; x < 8; x++) {
    let v = 0, xc = x ^ y, yc = y;
    for (let bit = 0; bit < 3; bit++) v = (v << 2) | (((xc >> (2 - bit)) & 1) << 1) | ((yc >> (2 - bit)) & 1);
    m.push((v + 0.5) / 64);
  }
  return m;
})();
const MODES = {
  bayer4: { label: 'bayer 4x4', px: 4, matrix: BAYER4, n: 4 },
  bayer8: { label: 'bayer 8x8', px: 3, matrix: BAYER8, n: 8 },
  ascii: { label: 'ascii', cw: 7, ch: 12 },
};
const RAMP = ' .:-=+*#%@';

function hash2(x, y) {
  let n = (x * 374761393 + y * 668265263) | 0;
  n = Math.imul(n ^ (n >>> 13), 1274126177);
  return ((n ^ (n >>> 16)) >>> 0) / 4294967295;
}
function vnoise(x, y) {
  const xi = Math.floor(x), yi = Math.floor(y);
  const xf = x - xi, yf = y - yi;
  const u = xf * xf * (3 - 2 * xf), v = yf * yf * (3 - 2 * yf);
  const a = hash2(xi, yi), b = hash2(xi + 1, yi), c = hash2(xi, yi + 1), d = hash2(xi + 1, yi + 1);
  return a + (b - a) * u + (c - a) * v + (a - b - c + d) * u * v;
}
function fbm(x, y) {
  return vnoise(x, y) * 0.55 + vnoise(x * 2.1 + 17, y * 2.1 + 9) * 0.3 + vnoise(x * 4.3 + 41, y * 4.3 + 3) * 0.15;
}

const tile = { canvas: null, ctx: null, img: null, cols: 0, rows: 0, coarse: null, cw: 0, chh: 0, w: 0, h: 0, frame: 0, last: 0, blinkAt: 0, ro: null };

function tileCanvas() {
  if (tile.canvas) return tile.canvas;
  tile.canvas = h('canvas.tile-canvas', { 'aria-hidden': 'true' });
  tile.ctx = tile.canvas.getContext('2d');
  tile.ro = new ResizeObserver(() => { sizeTile(); drawTile(performance.now(), true); });
  tile.ro.observe(tile.canvas);
  return tile.canvas;
}

function sizeTile() {
  const r = tile.canvas.getBoundingClientRect();
  tile.w = Math.max(1, Math.round(r.width));
  tile.h = Math.max(1, Math.round(r.height));
  const m = MODES[S.mode] || MODES.bayer4;
  if (m.cw) {
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    tile.canvas.width = Math.round(tile.w * dpr);
    tile.canvas.height = Math.round(tile.h * dpr);
    tile.ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    tile.cols = Math.ceil(tile.w / m.cw);
    tile.rows = Math.ceil(tile.h / m.ch);
    tile.canvas.classList.remove('pixelated');
  } else {
    tile.cols = Math.ceil(tile.w / m.px);
    tile.rows = Math.ceil(tile.h / m.px);
    tile.canvas.width = tile.cols;
    tile.canvas.height = tile.rows;
    tile.ctx.setTransform(1, 0, 0, 1, 0, 0);
    tile.img = tile.ctx.createImageData(tile.cols, tile.rows);
    tile.canvas.classList.add('pixelated');
  }
  // The smoke is computed on a coarser grid and interpolated.
  tile.cw = Math.ceil(tile.cols / 2) + 2;
  tile.chh = Math.ceil(tile.rows / 2) + 2;
  tile.coarse = new Float32Array(tile.cw * tile.chh);
}

// botState says what Patch is doing: speaking, thinking or watching.
function botState() {
  if (!S.chat) return 'watching';
  if (Date.now() < S.speakUntil) return 'speaking';
  if (isTyping(S.chat)) return 'thinking';
  return 'watching';
}
function labCritical() {
  return (S.lab?.overview?.issues || []).some((i) => i.severity === 'critical');
}

function inkColors() {
  const cs = getComputedStyle(document.documentElement);
  const parse = (v) => {
    const m = v.trim().match(/^#([0-9a-f]{6})$/i);
    if (!m) return [255, 255, 255];
    const n = parseInt(m[1], 16);
    return [n >> 16, (n >> 8) & 255, n & 255];
  };
  return { ink: parse(cs.getPropertyValue('--tile-ink') || '#ffffff'), ground: parse(cs.getPropertyValue('--tile-ground') || '#000000') };
}
let colors = null;

function drawTile(now, force) {
  if (!tile.canvas || !tile.canvas.isConnected || !tile.w) return;
  const still = REDUCED.matches;
  const t = still ? 12 : now / 1000;
  const state = botState();
  const busy = state === 'thinking';
  colors ||= inkColors();
  const { cols, rows, cw, chh, coarse } = tile;
  const aspect = tile.w / tile.h;

  // Smoke on the coarse grid: a domain-warped plume rising from the
  // right, thicker while Patch works.
  const speed = busy ? 0.22 : 0.07;
  const gain = busy ? 1.18 : 1;
  for (let y = 0; y < chh; y++) {
    const ny = (y * 2) / rows;
    for (let x = 0; x < cw; x++) {
      const nx = (x * 2) / cols;
      const u = nx * aspect * 2.2, v = ny * 2.2;
      const wx = fbm(u * 0.8 + t * speed, v * 0.8 - t * speed * 0.6);
      const wy = fbm(u * 0.8 - 5.2, v * 0.8 + t * speed * 0.4 + 1.3);
      const s = fbm(u + wx * 2.4 - t * speed * 0.5, v + wy * 2.4 + t * speed);
      // Wisps: thin warped contour lines of the noise, where it crosses
      // its middle, thinned out by a slower density field and brightest in
      // a band that leans across the tile. Most of the ground stays empty.
      const edge = Math.max(0, 1 - Math.abs(s - 0.5) * 5.5);
      const dens = Math.min(1, Math.max(0, (fbm(u * 0.45 + 3.1 - t * speed * 0.3, v * 0.45 + 7.7) - 0.38) * 3.2));
      const band = Math.exp(-(((nx - 0.45) - (1 - ny) * 0.5) ** 2) / 0.07);
      const fade = Math.min(1, Math.max(0, nx - 0.1) * 2.6); // keep the left edge (the name) clear
      const sm = edge * edge * dens * (0.3 + band * 0.8) + dens * band * 0.2;
      coarse[y * cw + x] = Math.min(1, sm * fade * gain);
    }
  }

  // Patch: a sphere lit from the upper left, two eyes, a mouth.
  const minDim = Math.min(cols, rows * (MODES[S.mode]?.cw ? MODES.ascii.ch / MODES.ascii.cw : 1));
  const cx = cols * (MOBILE.matches ? 0.6 : 0.54);
  const cy = rows * (rows > cols * 1.2 ? 0.42 : 0.47) + Math.sin(t * 0.9) * rows * (still ? 0 : 0.008);
  const yScale = MODES[S.mode]?.cw ? MODES.ascii.ch / MODES.ascii.cw : 1; // ASCII cells are tall
  const R = minDim * (MOBILE.matches ? 0.3 : 0.26);
  const L = [-0.52, -0.62, 0.59];
  // Blink every few seconds; look around a little.
  if (!tile.blinkAt || now > tile.blinkAt + 180) tile.blinkAt = now + 2600 + hash2(Math.floor(now), 7) * 3800;
  const blinking = !still && now > tile.blinkAt && now < tile.blinkAt + 160;
  const lookX = still ? 0 : Math.sin(t * 0.37) * 0.06, lookY = still ? 0 : Math.sin(t * 0.23) * 0.03;
  const crit = labCritical();
  const eyeH = blinking ? 0.012 : crit ? 0.045 : busy ? 0.07 : 0.085;
  const speaking = state === 'speaking';
  const mouth = speaking && !still ? 0.02 + Math.abs(Math.sin(t * 11)) * 0.05 * (0.6 + 0.4 * Math.sin(t * 3.1)) : 0.014;

  const value = (x, y) => {
    // Bilinear smoke.
    const fx = x / 2, fy = y / 2;
    const x0 = fx | 0, y0 = fy | 0, ax = fx - x0, ay = fy - y0;
    const i = y0 * cw + x0;
    const sm = (coarse[i] * (1 - ax) + coarse[i + 1] * ax) * (1 - ay) + (coarse[i + cw] * (1 - ax) + coarse[i + cw + 1] * ax) * ay;
    const dx = (x - cx) / R, dy = ((y - cy) * yScale) / R;
    const d2 = dx * dx + dy * dy;
    if (d2 >= 1) {
      // A soft glow just outside the sphere, under the smoke.
      const glow = d2 < 1.35 ? (1.35 - d2) * 0.12 : 0;
      return Math.max(sm, glow);
    }
    const nz = Math.sqrt(1 - d2);
    let lit = Math.max(0, dx * L[0] + dy * L[1] + nz * L[2]);
    lit = 0.2 + Math.pow(lit, 1.4) * 0.72 + Math.pow(lit, 30) * 0.45 + Math.pow(1 - nz, 3) * 0.3; // ambient, falloff, highlight, rim
    // Eyes: dark ellipses, slightly toward the light.
    for (const ex of [-0.34, 0.34]) {
      const ux = (dx - ex - lookX) / 0.12, uy = (dy + 0.12 - lookY) / eyeH;
      if (ux * ux + uy * uy < 1) return 0.02;
    }
    // The mouth.
    const mx = (dx - lookX * 0.6) / 0.24, my = (dy - 0.32 - lookY * 0.5) / mouth;
    if (mx * mx + my * my < 1) return 0.02;
    // Smoke drifts in front of the sphere's shadowed side.
    return Math.min(1, lit + sm * 0.25 * (1 - lit));
  };

  const m = MODES[S.mode] || MODES.bayer4;
  if (m.cw) {
    const ctx = tile.ctx;
    ctx.fillStyle = `rgb(${colors.ground.join(',')})`;
    ctx.fillRect(0, 0, tile.w, tile.h);
    ctx.fillStyle = `rgb(${colors.ink.join(',')})`;
    ctx.font = '500 11px "Azeret Mono", ui-monospace, monospace';
    ctx.textBaseline = 'top';
    const top = RAMP.length - 1;
    for (let y = 0; y < rows; y++) {
      for (let x = 0; x < cols; x++) {
        const v = value(x, y);
        // Dither between neighbouring glyphs so gradients don't band.
        const k = Math.min(top, Math.floor(v * top + BAYER4[(y & 3) * 4 + (x & 3)]));
        if (k > 0) ctx.fillText(RAMP[k], x * m.cw, y * m.ch);
      }
    }
  } else {
    const data = tile.img.data;
    const [ir, ig, ib] = colors.ink, [gr, gg, gb] = colors.ground;
    const mat = m.matrix, n = m.n, mask = n - 1;
    for (let y = 0; y < rows; y++) {
      const rowOff = (y & mask) * n;
      for (let x = 0; x < cols; x++) {
        const on = value(x, y) > mat[rowOff + (x & mask)];
        const p = (y * cols + x) * 4;
        data[p] = on ? ir : gr; data[p + 1] = on ? ig : gg; data[p + 2] = on ? ib : gb; data[p + 3] = 255;
      }
    }
    tile.ctx.putImageData(tile.img, 0, 0);
  }
  tile.frame = now;
}

// The loop runs while the tile is on screen, at about 15 frames a second
// (faster while Patch speaks), and not at all for reduced motion.
let tileTimer = 0;
function tileLoop(now) {
  tileTimer = 0;
  if (!tile.canvas?.isConnected || document.hidden) return;
  const fps = botState() === 'speaking' ? 24 : 15;
  if (now - tile.last >= 1000 / fps) { tile.last = now; drawTile(now); }
  if (!REDUCED.matches) tileTimer = requestAnimationFrame(tileLoop);
}
function wakeTile() {
  if (REDUCED.matches) { drawTile(performance.now(), true); return; }
  if (!tileTimer) tileTimer = requestAnimationFrame(tileLoop);
}
document.addEventListener('visibilitychange', () => { if (!document.hidden) wakeTile(); });
REDUCED.addEventListener?.('change', wakeTile);

function setMode(mode) {
  S.mode = mode;
  save('thicket.mode', mode);
  if (tile.canvas) { sizeTile(); drawTile(performance.now(), true); }
  renderStageChrome();
}
function cycleMode() {
  const order = Object.keys(MODES);
  setMode(order[(order.indexOf(S.mode) + 1) % order.length]);
}

// ---------- the call ----------

let $stage, $panel, $bar;

function renderShell() {
  if (!$stage || !$app.contains($stage)) {
    $app.className = '';
    $stage = h('section.stage', { 'aria-label': `${S.bot?.name || 'Patch'}` });
    $panel = h('aside.panel', { 'aria-label': 'Side panel' });
    $bar = h('nav.bar', { 'aria-label': 'Call controls' });
    $app.replaceChildren(h('div.call', {}, h('div.call-main', {}, $stage, $bar), $panel));
    $stage.append(tileCanvas(), h('div.stage-chrome'));
    sizeTile();
  }
  $app.firstChild.classList.toggle('with-panel', !!S.panel);
  renderStageChrome();
  renderBar();
  renderPanel();
  wakeTile();
}

function pad2(n) { return String(n).padStart(2, '0'); }

// renderStageChrome draws what sits on the tile: counters, the name set
// vertically, the state pill, captions and the metadata table.
function renderStageChrome() {
  const chrome = $stage?.querySelector('.stage-chrome');
  if (!chrome) return;
  const bot = S.bot;
  const name = bot?.name || 'Patch';
  const state = botState();
  const ov = S.lab?.overview;
  const issues = ov?.issues || [];
  const crit = issues.filter((i) => i.severity === 'critical').length;
  const watched = labCount(ov);
  const cap = captionText();
  const row = (k, v, cls) => h('div.meta-row', {}, h('dt', {}, k), h('dd' + (cls ? '.' + cls : ''), {}, v));
  chrome.replaceChildren(
    h('div.stage-top', {},
      h('button.counter', { type: 'button', title: 'Open the lab', onclick: () => setPanel('lab') },
        h('span.num', {}, pad2(issues.length)), h('span.of', {}, '/' + pad2(watched)),
        h('span.sr', {}, ` ${issues.length} issues across ${watched} watched things`)),
      h('button.pill', { type: 'button', title: 'Change how Patch is drawn', 'aria-label': `Rendering: ${MODES[S.mode].label}. Change it`, onclick: cycleMode }, MODES[S.mode].label)),
    h('h1.vname', {}, name),
    h('div.stage-state', {},
      h('span.state' + '.' + state, { role: 'status' }, h('i', { 'aria-hidden': 'true' }), state === 'thinking' ? 'working' : state),
      !S.online && h('span.state.down', {}, 'reconnecting')),
    h('div.stage-bottom', {},
      cap && h('div.caption', { 'aria-live': 'polite' },
        h('span.cap-who', {}, cap.who), h('p', {}, cap.text),
        cap.more && h('button.linkish', { type: 'button', onclick: () => setPanel('chat') }, 'Read it all')),
      approvalCard(),
      h('dl.meta', {},
        h('div.meta-head', {}, '--bot-' + name.toLowerCase().replace(/\W+/g, '-')),
        row('state', state === 'thinking' ? 'working' : state),
        row('lab', !S.lab ? '…' : !S.lab.connected ? 'not connected' : S.lab.error ? 'unreachable' : issues.length ? `${issues.length} issue${issues.length === 1 ? '' : 's'}${crit ? `, ${crit} critical` : ''}` : 'all clear', crit ? 'crit' : ''),
        row('autofix', S.status.autofix ? 'on' : 'asks first'),
        row('memory', `${bot?.memories || 0} items`))));
}

// labCount is how many things the lab overview covers: containers,
// guests, pools and apps.
function labCount(ov) {
  if (!ov) return 0;
  let n = 0;
  for (const d of ov.docker || []) n += d.containers || 0;
  const g = ov.proxmox?.guests;
  if (g) n += Object.values(g).reduce((a, b) => a + b, 0);
  n += (ov.truenas?.pools || []).length;
  if (ov.truenas?.apps) n += Object.values(ov.truenas.apps).reduce((a, b) => a + b, 0);
  return n;
}

function captionText() {
  if (!S.chat) return null;
  if (isTyping(S.chat)) return { who: (S.bot?.name || 'Patch').toLowerCase(), text: 'looking into it…' };
  const c = S.chats.get(S.chat);
  const last = c?.messages.slice().reverse().find((m) => m.role === 'assistant');
  if (!last) return { who: (S.bot?.name || 'Patch').toLowerCase(), text: `I’m watching the lab. Ask me anything, or tell me what to keep an eye on.` };
  const text = plain(last.content).replace(/Reply approve or deny\.?/i, '').trim();
  const max = MOBILE.matches ? 140 : 260;
  return { who: (S.bot?.name || 'Patch').toLowerCase() + ' · ' + clock(last.at), text: text.length > max ? text.slice(0, max).replace(/\s+\S*$/, '') + '…' : text, more: text.length > max };
}

// Approvals: Thicket asks with "Reply **approve** or **deny**"; offer the
// two answers as buttons on the stage.
function pendingApproval() {
  const c = S.chats.get(S.chat);
  const last = c?.messages[c.messages.length - 1];
  return last && last.role === 'assistant' && /Reply \*\*approve\*\* or \*\*deny\*\*/.test(last.content) ? last : null;
}
function approvalCard() {
  if (!pendingApproval()) return null;
  return h('div.approve', { role: 'group', 'aria-label': 'Approval' },
    h('span.cap-who', {}, 'needs your ok'),
    h('div.approve-btns', {},
      h('button.btn', { type: 'button', onclick: () => send(S.chat, 'approve') }, icon('check'), 'Approve'),
      h('button.btn.secondary', { type: 'button', onclick: () => send(S.chat, 'deny') }, icon('x'), 'Deny')));
}

// When Patch's message arrives, its mouth moves for about as long as it
// would take to say a sentence or two of it.
function speak(m) {
  const n = plain(m.content).length;
  S.speakUntil = Date.now() + Math.min(9000, 1400 + n * 30);
  wakeTile();
  setTimeout(renderStageChrome, Math.min(9000, 1400 + n * 30) + 50);
}

// ---------- the control bar ----------

function ctl(ic, label, on, onclick, extra = {}) {
  return h('button.ctl' + (on ? '.on' : ''), { type: 'button', 'aria-pressed': on == null ? null : on ? 'true' : 'false', title: label, onclick, ...extra },
    icon(ic), h('span', {}, label));
}

function renderBar() {
  if (!$bar) return;
  // The composer is built once, so typing, a recording or picked files
  // survive messages arriving.
  if (!$bar.querySelector('.composer')) $bar.replaceChildren(composer(S.chat), h('div.ctl-group'));
  const issues = S.lab?.overview?.issues?.length || 0;
  $bar.querySelector('.ctl-group').replaceChildren(
    ctl('chat', 'Chat', S.panel === 'chat', () => setPanel('chat'), { 'data-count': unread(S.chat) && S.panel !== 'chat' ? '•' : null }),
    ctl('server', 'Lab', S.panel === 'lab', () => setPanel('lab'), { 'data-count': issues ? String(issues) : null }),
    ctl('clock', 'Routines', S.panel === 'routines', () => setPanel('routines')),
    ctl('memory', 'Memory', S.panel === 'memory', () => setPanel('memory')),
    ctl('sliders', 'Settings', null, () => openSettings()));
}

function setPanel(p) {
  S.panel = S.panel === p ? '' : p;
  save('thicket.panel', S.panel);
  if (S.panel === 'chat') markRead(S.chat);
  if (S.panel === 'lab' && Date.now() - S.labAt > 15_000) loadLab();
  renderShell();
  // The tile changed size; it redraws from its resize observer.
}

// ---------- the side panel ----------

function renderPanel() {
  if (!$panel) return;
  if (!S.panel) { $panel.replaceChildren(); $panel.hidden = true; return; }
  $panel.hidden = false;
  const titles = { chat: 'Transcript', lab: 'Lab', routines: 'Routines', memory: 'Memory' };
  const head = h('header.panel-head', {},
    h('h2', {}, titles[S.panel]),
    S.panel === 'lab' && h('button.linkish.quiet', { type: 'button', onclick: () => loadLab(true) }, S.labBusy ? 'Checking…' : 'Check now'),
    h('button.icon-btn', { type: 'button', 'aria-label': 'Close panel', onclick: () => setPanel(S.panel) }, icon('x')));
  let body;
  if (S.panel === 'chat') body = h('div.feed', {}, h('div.feed-inner'));
  else if (S.panel === 'lab') body = h('div.panel-scroll', {}, labView());
  else if (S.panel === 'routines') body = h('div.panel-scroll', {}, routinesView());
  else body = h('div.panel-scroll', {}, memoryPanel({ sprig: S.bot?.id }));
  $panel.replaceChildren(head, body);
  if (S.panel === 'chat') renderFeed(S.chat, null, true);
}

// ---------- transcript ----------

function renderFeed(chat, animateId, forceBottom) {
  renderStageChrome();
  renderBar();
  if (S.panel !== 'chat' || chat !== S.chat) return;
  const feed = $panel?.querySelector('.feed');
  if (!feed) return;
  const inner = feed.querySelector('.feed-inner');
  const c = S.chats.get(chat);
  const nearBottom = feed.scrollHeight - feed.scrollTop - feed.clientHeight < 120;
  const kids = [];
  if (c?.error && !c.loaded) {
    // No automatic retry: a persistent failure must not loop.
    inner.replaceChildren(h('div.hello', { role: 'alert' },
      h('h3', {}, 'Couldn’t load the chat'), h('p', {}, c.error),
      h('button.chip', { onclick: () => { c.error = ''; renderFeed(chat); } }, 'Try again')));
    return;
  }
  if (!c || !c.loaded) {
    if (!c?.loading) loadChat(chat).then(() => renderFeed(chat, null, true));
    inner.replaceChildren(h('p.d-empty', {}, 'Loading…'));
    return;
  }
  if (c.more) {
    kids.push(h('button.load-more', {
      onclick: async () => {
        const before = feed.scrollHeight;
        await loadChat(chat, { older: true });
        renderFeed(chat);
        feed.scrollTop = feed.scrollHeight - before;
      },
    }, 'Load earlier messages'));
  }
  if (c.messages.length === 0) {
    kids.push(h('div.hello', {},
      h('p', {}, `Nothing said yet. ${S.bot?.name || 'Patch'} is listening.`),
      h('div.chips', {}, suggestions().map((t) => h('button.chip', { onclick: () => send(chat, t) }, t)))));
  }
  let lastDay = '';
  for (const m of c.messages) {
    const d = new Date(m.at);
    if (d.toDateString() !== lastDay) { kids.push(h('div.day', {}, dayLabel(d))); lastDay = d.toDateString(); }
    kids.push(messageEl(m, m.id === animateId));
  }
  if (isTyping(chat)) kids.push(h('div.typing-row', { 'aria-label': 'working' }, h('span.who', {}, (S.bot?.name || 'patch').toLowerCase()), h('div.dots', {}, h('i'), h('i'), h('i'))));
  inner.replaceChildren(...kids);
  if (nearBottom || forceBottom) feed.scrollTop = feed.scrollHeight;
}

function suggestions() {
  return ['How’s the lab looking?', 'What would you improve first?', 'Watch for problems and fix what you can', 'What do you remember about my setup?'];
}

function messageEl(m, animate) {
  const actions = !m.pending && !m.failed && m.id > 0 && h('span.msg-actions', {},
    h('button.msg-act' + (m.pinned ? '.on' : ''), {
      title: m.pinned ? 'Unpin' : 'Pin: keep it in view for the rest of this conversation',
      'aria-label': m.pinned ? 'Unpin message' : 'Pin message', 'aria-pressed': m.pinned ? 'true' : 'false',
      onclick: () => togglePin(m),
    }, icon('pin')),
    h('button.msg-act', { title: 'Remember: keep it as a memory, for good', 'aria-label': 'Remember this message', onclick: () => rememberMessage(m) }, icon('brain')),
    h('button.msg-act', { title: 'Delete: remove it here and from what Patch remembers of this conversation', 'aria-label': 'Delete message', onclick: () => deleteMessage(m) }, icon('trash')));
  const mine = m.role === 'user';
  const who = mine ? 'you' : (S.sprigs.get(m.character)?.name || m.name || 'thicket').toLowerCase();
  const retry = m.failed && h('button.linkish.err', { type: 'button', onclick: () => { const c = S.chats.get(m.chat); c.messages = c.messages.filter((x) => x !== m); send(m.chat, m.text ?? m.content, m.files || []); } }, `Not sent (${m.failed}). Retry`);
  return h('article.msg' + (mine ? '.mine' : '') + (m.pending ? '.pending' : '') + (m.pinned ? '.pinned' : '') + (animate ? '.new' : ''), {},
    h('header', {}, h('span.who', {}, who), h('span.when', {}, m.pending ? 'sending…' : clock(m.at)), m.spoken && h('span.tag', { title: 'Said out loud and transcribed' }, 'spoken'), m.pinned && h('span.tag', {}, 'pinned'), actions),
    h('div.body', { html: md(m.content) }),
    m.audio && voicePlayer(m, mine ? { name: 'Your recording' } : S.sprigs.get(m.character) || { name: who }),
    retry);
}

// ---------- the lab ----------

async function loadLab(manual) {
  if (S.labBusy) return;
  S.labBusy = true;
  if (manual) renderPanel();
  const session = S.session;
  try {
    const past = api('/api/lab/history').catch(() => null).then((p) => { if (session === S.session) S.labPast = p; });
    const [r] = await Promise.allSettled([api('/api/lab'), past]);
    if (r.status === 'rejected') throw r.reason;
    if (session !== S.session) return;
    S.lab = r.value;
  } catch (e) {
    if (session !== S.session) return;
    S.lab = { connected: true, error: e.message };
  } finally {
    S.labBusy = false;
    S.labAt = Date.now();
  }
  renderStageChrome(); renderBar();
  if (S.panel === 'lab') renderPanel();
}

// ask puts a request in the composer for the person to finish or send.
function ask(text) {
  const ta = $bar?.querySelector('textarea');
  if (!ta) return;
  ta.value = text;
  S.drafts.set(S.chat, text);
  ta.dispatchEvent(new Event('input'));
  ta.focus();
  ta.setSelectionRange(ta.value.length, ta.value.length);
}

function labView() {
  const lab = S.lab;
  const name = S.bot?.name || 'Patch';
  if (!lab) { if (!S.labBusy) loadLab(); return h('p.d-empty', {}, 'Checking the lab…'); }
  const bar = (pctUsed) => h('span.meter', { style: { '--p': Math.min(100, pctUsed || 0) + '%' }, 'aria-hidden': 'true' }, h('i'));
  // What's stored helps most while the lab itself can't be read.
  if (!lab.connected) {
    return [h('div.lab-empty', {},
      h('p', {}, 'The homelab plugin isn’t connected, so I can’t see the lab.'),
      h('p.d-empty', {}, 'In docker-compose.yml, give the homelab service what to watch: HOMELAB_DOCKER_HOSTS, HOMELAB_PORTAINER_URL, HOMELAB_PROXMOX_URL, HOMELAB_TRUENAS_URL and their keys. Then docker compose up -d. docs/homelab.md walks through it.')), ...labPast(bar)];
  }
  if (lab.error) return [h('div.lab-empty', {}, h('p.err', {}, 'Couldn’t read the lab: ' + lab.error)), ...labPast(bar)];
  const ov = lab.overview || {};
  if (ov.note) return [h('div.lab-empty', {}, h('p', {}, ov.note)), ...labPast(bar)];
  const issues = ov.issues || [];
  const out = [];
  out.push(h('section.lab-sec', {},
    h('h3', {}, 'Issues', h('span.n', {}, String(issues.length))),
    issues.length ? h('ul.issues', {}, issues.map((i) => h('li.issue.' + i.severity, {},
      h('div.issue-top', {}, h('span.sev', {}, i.severity === 'critical' ? 'crit' : 'warn'), h('span.src', {}, i.source)),
      h('p', {}, i.summary),
      i.affects?.length > 0 && h('small', {}, 'Took down: ' + i.affects.join(', ')),
      i.hint && h('small', {}, i.hint),
      h('div.issue-act', {},
        h('button.chip', { type: 'button', onclick: () => ask(`${name}, look into this: ${i.summary}`) }, 'Look into it'),
        h('button.chip', { type: 'button', onclick: () => send(S.chat, `${name}, fix this if you can, then tell me what you did: ${i.summary}`) }, 'Fix it')))))
      : h('p.d-empty', {}, 'All clear.')));
  if (ov.docker) {
    out.push(h('section.lab-sec', {}, h('h3', {}, 'Docker'),
      h('dl.lab-rows', {}, ov.docker.map((d) => h('div', {},
        h('dt', {}, d.host + (d.via ? ' · ' + d.via : '')),
        h('dd', {}, d.error ? h('span.err', {}, d.error) : `${d.running}/${d.containers} running${d.unhealthy ? `, ${d.unhealthy} unhealthy` : ''}`))))));
  }
  if (ov.proxmox) {
    const p = ov.proxmox;
    out.push(h('section.lab-sec', {}, h('h3', {}, 'Proxmox'),
      p.error ? h('p.err', {}, p.error) : h('dl.lab-rows', {},
        (p.nodes || []).map((n) => h('div', {}, h('dt', {}, n.node), h('dd', {}, `${n.status}${n.cpu_percent != null ? ` · cpu ${n.cpu_percent}%` : ''}${n.memory_percent != null ? ` · mem ${n.memory_percent}%` : ''}`))),
        p.guests && h('div', {}, h('dt', {}, 'guests'), h('dd', {}, Object.entries(p.guests).map(([k, v]) => `${v} ${k.replace('_', ' ')}`).join(', '))),
        (p.storage || []).map((s) => h('div', {}, h('dt', {}, s.storage + (s.node ? ' · ' + s.node : '')), h('dd', {}, bar(s.used_percent), `${s.used_percent ?? '?'}%`))))));
  }
  if (ov.truenas) {
    const tn = ov.truenas;
    out.push(h('section.lab-sec', {}, h('h3', {}, 'TrueNAS'),
      tn.error ? h('p.err', {}, tn.error) : h('dl.lab-rows', {},
        tn.system && h('div', {}, h('dt', {}, tn.system.hostname || 'system'), h('dd', {}, `${tn.system.version || ''} · up ${tn.system.uptime || '?'}`)),
        (tn.pools || []).map((p) => h('div', {}, h('dt', {}, p.pool), h('dd', {}, bar(p.used_percent), `${p.status?.toLowerCase()} · ${p.used_percent ?? '?'}%`))),
        tn.apps && h('div', {}, h('dt', {}, 'apps'), h('dd', {}, Object.entries(tn.apps).map(([k, v]) => `${v} ${k}`).join(', '))))));
  }
  out.push(...labPast(bar));
  if (ov.config_problems) out.push(h('p.err', {}, 'Setup problems: ' + ov.config_problems));
  out.push(h('p.d-empty', {}, `Checked ${relTime(new Date(S.labAt).toISOString())}. ${name} watches this on its own and messages you (on Discord or wherever you talk) when something breaks.`));
  return out;
}

// labPast shows what the lab's history knows: disks that are filling up,
// problems of the last week, and what changed.
function labPast(bar) {
  const past = S.labPast || {};
  const out = [];
  const filling = (past.trends || []).filter((t) => t.days_to_full && t.days_to_full <= 180);
  if (filling.length) {
    out.push(h('section.lab-sec', {}, h('h3', {}, 'Filling up'),
      h('dl.lab-rows', {}, filling.slice(0, 6).map((t) => h('div', { title: `${t.used} used, ${t.per_day} a day over the last ${t.over_days} days` },
        h('dt', {}, t.label), h('dd', {}, bar(t.used_percent), `~${t.days_to_full} days left`))))));
  }
  const over = (past.incidents || []).filter((i) => i.cleared_at && !i.caused_by);
  if (over.length) {
    out.push(h('section.lab-sec', {}, h('h3', {}, 'Over this week', h('span.n', {}, String(over.length))),
      h('ul.lab-past', {}, over.slice(0, 8).map((i) => h('li', {},
        h('span', {}, i.summary),
        h('small', {}, `${relTime(i.opened_at)} · lasted ${lasted(i.opened_at, i.cleared_at)}${i.flaps ? ` · came back ${i.flaps}×` : ''}${(i.notes || []).some((n) => n.kind === 'action') ? ` · ${S.bot?.name || 'Patch'} stepped in` : ''}`))))));
  }
  if (past.changes?.length) {
    out.push(h('section.lab-sec', {}, h('h3', {}, 'What changed'),
      h('ul.lab-past', {}, past.changes.slice(0, 8).map((c) => h('li', {},
        c.detail ? h('details', {}, h('summary', {}, c.summary), h('pre', {}, c.detail)) : h('span', {}, c.summary),
        h('small', {}, relTime(c.at)))))));
  }
  return out;
}

function lasted(from, to) {
  const m = Math.max(1, Math.round((new Date(to) - new Date(from)) / 60000));
  return m < 90 ? `${m} min` : m < 2880 ? `${Math.round(m / 60)} h` : `${Math.round(m / 1440)} days`;
}

// ---------- routines ----------

function routinesView() {
  const bot = S.bot;
  if (!bot) return h('p.d-empty', {}, 'No bot.');
  if (!S.routines.has(bot.id)) { S.routines.set(bot.id, undefined); loadRoutines(bot.id); }
  else if (Date.now() - (S.detailsAt.get(bot.id) || 0) > 60000) loadRoutines(bot.id);
  const routines = S.routines.get(bot.id);
  const name = bot.name;
  const list = routines === undefined ? h('p.d-empty', {}, 'Loading…')
    : routines === null ? h('p.d-empty', {}, 'Couldn’t load routines.')
      : routines.length === 0 ? h('p.d-empty', {}, 'No routines yet.')
        : h('ul.routines', {}, routines.map((r) => {
          const st = !r.enabled ? 'idle' : r.last_status === 'error' || r.last_status === 'missed' ? 'err' : r.last_status ? 'ok' : 'idle';
          const label = !r.enabled ? 'Paused' : r.last_status ? `${{ ok: 'Ran', empty: 'Nothing to report', error: 'Failed', missed: 'Missed', running: 'Running' }[r.last_status] || r.last_status}${r.last_run_at ? ' ' + relTime(r.last_run_at) : ''}` : 'Not run yet';
          return h('li.routine.' + st, {}, h('b', {}, r.name), h('small', { title: r.schedule }, `${cronText(r.schedule)} · ${label}`));
        }));
  const pro = S.proactive.get(bot.id);
  return [
    list,
    h('div.chips.left', {},
      h('button.chip', { type: 'button', onclick: () => send(S.chat, `${name}, set up the issue watch: check the lab every 5 minutes, fix what you safely can, and message me about anything new.`) }, 'Issue watch'),
      h('button.chip', { type: 'button', onclick: () => send(S.chat, `${name}, set up a weekly lab review on Sunday mornings.`) }, 'Weekly review'),
      h('button.chip', { type: 'button', onclick: () => ask(`${name}, every `) }, 'Something else')),
    pro && h('p.d-empty', {}, `Unprompted messages today: ${pro.sent_today} of ${pro.daily_messages}.`),
    bot.speaks && bot.speaks !== 'never' && h('section.lab-sec', {}, h('h3', {}, 'Voice'),
      h('div.chips.left', { role: 'group', 'aria-label': 'How it speaks to you' }, [['full', 'Read it all'], ['brief', 'Short version'], ['off', 'Text only']].map(([k, label]) =>
        h('button.chip' + (bot.voice_mode === k ? '.primary' : ''), { 'aria-pressed': bot.voice_mode === k ? 'true' : 'false', onclick: () => setVoiceMode(bot, k) }, label)))),
  ];
}

function renderDetails() { if (S.panel === 'routines') renderPanel(); }

// ---------- composer ----------

function composer(chat) {
  const name = S.bot?.name || 'Patch';
  const ta = h('textarea', { rows: 1, placeholder: `Talk to ${name}`, 'aria-label': `Message ${name}`, enterkeyhint: 'send' });
  ta.value = S.drafts.get(chat) || '';
  let files = [];
  const btn = h('button.send', { type: 'submit', 'aria-label': 'Send', disabled: !ta.value.trim() }, icon('send'));
  const tray = h('div.tray');
  const showFiles = () => {
    tray.replaceChildren(...files.map((f) => h('span.chip.file', {}, fileLine(f),
      h('button', { type: 'button', 'aria-label': 'Remove ' + f.name, onclick: () => { files = files.filter((x) => x !== f); showFiles(); grow(); } }, icon('x')))));
  };
  const grow = () => { ta.style.height = 'auto'; ta.style.height = Math.min(ta.scrollHeight, 160) + 'px'; btn.disabled = !ta.value.trim() && !files.length; };
  ta.addEventListener('input', () => { S.drafts.set(chat, ta.value); grow(); });
  const submit = () => {
    const text = ta.value;
    const sending = files;
    if (!text.trim() && !sending.length) return;
    ta.value = ''; S.drafts.delete(chat); files = []; showFiles(); grow();
    send(chat, text, sending);
  };
  const addFiles = (list) => {
    const room = MAX_FILES - files.length;
    const add = [...list].slice(0, Math.max(room, 0));
    if (list.length > add.length) toast(`Up to ${MAX_FILES} files per message`);
    files = files.concat(add); showFiles(); grow(); ta.focus();
  };
  const picker = h('input', { type: 'file', multiple: true, hidden: true, accept: 'image/*,audio/*,.pdf,.txt,.md,.csv,.json,.log,.yml,.yaml,.conf', onchange: () => { addFiles(picker.files); picker.value = ''; } });
  const attach = h('button.ctl.round', { type: 'button', 'aria-label': 'Attach files', title: 'Attach a log, screenshot or compose file', onclick: () => picker.click() }, icon('clip'));
  const mic = canRecord() && micButton(() => ta, (f) => { files = files.concat(f); submit(); });
  ta.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && !MOBILE.matches) { e.preventDefault(); submit(); }
  });
  queueMicrotask(grow);
  return h('form.composer', { onsubmit: (e) => { e.preventDefault(); submit(); } },
    tray,
    h('div.box', { ondragover: (e) => e.preventDefault(), ondrop: (e) => { e.preventDefault(); if (e.dataTransfer?.files?.length) addFiles(e.dataTransfer.files); } },
      mic, attach, picker, ta, btn));
}

// ---------- data ----------

// A spoken reply arrived for a message: add its player. It's remembered,
// so a history load that started before it (or a message not loaded yet)
// still gets the player (withAudio).
function onAudio(chat, id, part = 0) {
  if (!S.audio.has(chat)) S.audio.set(chat, new Map());
  const parts = S.audio.get(chat);
  parts.set(id, Math.max(parts.get(id) || 0, part + 1));
  queueReplyPart(chat, id, part);
  const m = S.chats.get(chat)?.messages.find((x) => x.id === id);
  if (!m) return;
  m.audio = true;
  m.audio_parts = Math.max(m.audio_parts || 1, part + 1);
  const el = players.get(id);
  if (el) el.parts = Math.max(el.parts || 1, m.audio_parts);
  if (part === 0) renderFeed(chat);
}

// withAudio marks the messages of a history response that a spoken reply
// arrived for over the event stream.
function withAudio(chat, msgs) {
  const parts = S.audio.get(chat);
  if (parts) for (const m of msgs) if (parts.has(m.id)) { m.audio = true; m.audio_parts = Math.max(m.audio_parts || 1, parts.get(m.id)); }
  return msgs;
}

const isTyping = (chat) => Date.now() - (S.typing.get(chat) || 0) < TYPING_MS;

function markRead(chat) {
  const last = S.latest.get(chat);
  if (last && (S.lastRead[chat] || 0) < last.id) { S.lastRead[chat] = last.id; save('thicket.read', S.lastRead); }
}

const unread = (chat) => { const l = S.latest.get(chat); return !!l && l.role === 'assistant' && l.id > (S.lastRead[chat] || 0); };

async function loadChat(chat, opts = {}) {
  let c = S.chats.get(chat);
  if (!c) { c = { messages: [], more: false, loaded: false, loading: false, error: '' }; S.chats.set(chat, c); }
  if (c.loading || (c.loaded && !opts.fresh && !opts.older)) return;
  c.loading = true;
  const session = S.session;
  try {
    const before = opts.older && c.messages.length ? c.messages[0].id : 0;
    const res = await api(`/api/chats/${encodeURIComponent(chat)}/messages${before ? '?before=' + before : ''}`);
    if (session !== S.session) return; // signed out meanwhile
    withAudio(chat, res.messages);
    if (opts.older) {
      c.messages = res.messages.concat(c.messages);
    } else {
      // Keep what arrived over the event stream while this request was in
      // flight (newer than the snapshot), plus unsent messages.
      const ids = new Set(res.messages.map((m) => m.id));
      const top = res.messages.length ? res.messages[res.messages.length - 1].id : 0;
      const live = c.messages.filter((m) => m.pending || m.failed || (m.id > top && !ids.has(m.id)));
      c.messages = res.messages.concat(live);
    }
    c.more = res.more;
    c.loaded = true;
    c.error = '';
  } catch (e) {
    if (session !== S.session) return;
    if (!c.loaded) c.error = e.message || 'network error';
    else toast('Couldn’t refresh messages: ' + e.message);
  } finally {
    c.loading = false;
  }
}

async function loadRoutines(id) {
  const session = S.session;
  S.detailsAt.set(id, Date.now()); // also stops renderDetails asking again meanwhile
  let routines = null, proactive = null, failed = false;
  try { ({ routines, proactive } = await api('/api/sprigs/' + encodeURIComponent(id))); } catch { failed = true; }
  if (session !== S.session) return; // signed out meanwhile
  if (failed && S.routines.get(id)) return; // a refresh failed: keep what's shown
  S.routines.set(id, routines);
  S.proactive.set(id, proactive || null);
  renderDetails();
}

let tempId = -1;

// fileLine is how a sent file shows in the chat (the server stores the same).
const fileLine = (f) => (f.type.startsWith('audio/') ? '🎤 ' : '📎 ') + f.name;

async function send(chat, text, files = []) {
  text = text.trim();
  if (!text && !files.length) return;
  const c = S.chats.get(chat);
  const content = [text, ...files.map(fileLine)].filter(Boolean).join('\n');
  const m = { id: tempId--, chat, role: 'user', content, text, files, at: new Date().toISOString(), pending: true };
  c.messages.push(m);
  renderFeed(chat, m.id, true);
  const session = S.session;
  try {
    const res = await api(`/api/chats/${encodeURIComponent(chat)}/messages`, { method: 'POST', body: files.length ? formOf(text, files) : { text } });
    if (session !== S.session) return; // signed out meanwhile
    const i = c.messages.indexOf(m);
    const dup = c.messages.some((x) => x.id === res.message.id);
    if (i >= 0) { if (dup) c.messages.splice(i, 1); else c.messages.splice(i, 1, res.message); }
    if ((S.latest.get(chat)?.id || 0) < res.message.id) S.latest.set(chat, res.message);
    renderChrome();
  } catch (e) {
    if (session !== S.session) return;
    m.pending = false; m.failed = e.message || 'Not sent';
  }
  renderFeed(chat);
}

function formOf(text, files) {
  const fd = new FormData();
  fd.append('text', text);
  for (const f of files) fd.append('file', f, f.name);
  return fd;
}

function setTheme(next) {
  if (next === 'auto') delete document.documentElement.dataset.theme; else document.documentElement.dataset.theme = next;
  try { if (next === 'auto') localStorage.removeItem('thicket.theme'); else localStorage.setItem('thicket.theme', next); } catch { /* ignore */ }
  colors = null; wakeTile();
  renderChrome();
  toast({ auto: 'Theme follows your system', dark: 'Dark theme', light: 'Light theme' }[next]);
}

async function toggleNotify() {
  if (!('Notification' in window)) return toast('This browser can’t show notifications.');
  if (load('thicket.notify', false)) { save('thicket.notify', false); renderChrome(); return toast('Notifications off'); }
  const p = await Notification.requestPermission();
  if (p !== 'granted') return toast('Notifications are blocked for this site in your browser settings.');
  save('thicket.notify', true);
  renderChrome();
  toast('You’ll get a notification when Patch messages you in the background.');
}

async function signOut() {
  try { await api('/api/logout', { method: 'POST' }); } catch { /* signed out anyway */ }
  endSession();
}

// ---------- settings ----------

// The settings each section holds. Anything not named here is
// under Advanced.
const SETTING_SECTIONS = {
  ai: ['model', 'fallback_model', 'cheap_model'],
  spending: ['budget.daily_usd', 'budget.monthly_usd', 'budget.ask_above_usd', 'model_usd_per_mtok_in', 'model_usd_per_mtok_out'],
  homelab: ['homelab.autofix', 'homelab.critical_anytime', 'homelab.heartbeat_url'],
  behaviour: ['consistency_check', 'checkin_days', 'history_tokens'],
  web: ['web_search', 'search_url', 'pdf_engine', 'document_chars'],
  voice: ['local_voice', 'voice.keep_audio', 'transcribe_model', 'transcribe_url', 'speech_url', 'speech_model', 'speech_voice', 'speech_usd_per_1k_chars'],
};

const SETTING_LABELS = {
  model: 'Main model', fallback_model: 'Fallback model', cheap_model: 'Small model', model_url: 'Model server',
  'budget.daily_usd': 'Daily cap (USD)', 'budget.monthly_usd': 'Monthly cap (USD)', 'budget.ask_above_usd': 'Ask before spending more than (USD)',
  model_usd_per_mtok_in: 'Price per million prompt tokens (USD)', model_usd_per_mtok_out: 'Price per million reply tokens (USD)',
  'homelab.autofix': 'Fix problems on its own', 'homelab.critical_anytime': 'Critical alerts at any hour', 'homelab.heartbeat_url': 'Heartbeat address', consistency_check: 'Personality check', checkin_days: 'Check in after quiet days', history_tokens: 'Conversation history (tokens)',
  web_search: 'Web search', search_url: 'SearXNG address', pdf_engine: 'PDF reader', document_chars: 'PDF text kept (characters)',
  local_voice: 'Use the voice plugin', 'voice.keep_audio': 'Keep recordings you send', transcribe_model: 'Transcription model', transcribe_url: 'Transcription server', speech_url: 'Speech server',
  speech_model: 'Speech model', speech_voice: 'Voice', speech_usd_per_1k_chars: 'Speech price per 1,000 characters (USD)',
  timezone: 'Default timezone', backup_dir: 'Backup folder', backup_schedule: 'Backup schedule', backup_keep: 'Backups kept',
  'digest.day': 'Weekly digest day', 'digest.time': 'Weekly digest time',
  'limits.tool_calls_per_minute': 'Tool calls per minute', 'limits.actions_per_hour': 'Actions per hour without asking', 'limits.integration_calls_per_minute': 'Calls per minute, per connector',
};

const upFirst = (s) => s.charAt(0).toUpperCase() + s.slice(1);

function settingRow(s) {
  const cached = s; // the dialog's copy, shown again when the section is reopened
  const id = 'set-' + s.name.replace(/\W/g, '-');
  let input;
  if (s.kind === 'bool') {
    input = h('select.field', { id }, h('option', { value: 'true' }, 'On'), h('option', { value: 'false' }, 'Off'));
  } else if (s.kind === 'choice') {
    input = h('select.field', { id }, (s.choices || []).map((c) => h('option', { value: c }, c)));
  } else {
    const num = s.kind === 'int' || s.kind === 'float';
    input = h('input.field', { id, type: num ? 'number' : s.kind === 'url' ? 'url' : 'text', min: num ? 0 : null, step: s.kind === 'float' ? 'any' : null,
      inputmode: s.kind === 'int' ? 'numeric' : s.kind === 'float' ? 'decimal' : null, placeholder: s.default || 'Not set', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false',
      list: MODEL_PICKS.includes(s.name) ? 'model-ids' : null });
  }
  input.value = s.value;
  const save = h('button.chip', { type: 'submit', hidden: true }, 'Save');
  const reset = h('button.chip', { type: 'button', hidden: !s.changed, title: s.default ? 'Back to ' + s.default : 'Clear it' }, 'Reset');
  const err = h('small.err', { role: 'alert' });
  const dirty = () => { save.hidden = input.value.trim() === s.value; };
  input.addEventListener('input', dirty);
  input.addEventListener('change', dirty);
  const put = async (value) => {
    err.textContent = ''; save.disabled = reset.disabled = true;
    try {
      s = await api('/api/settings', { method: 'POST', body: { name: s.name, value } });
      Object.assign(cached, s);
      input.value = s.value; reset.hidden = !s.changed; dirty();
      toast(`${SETTING_LABELS[s.name] || s.name} saved.`);
      if (s.name.startsWith('budget.')) refreshMe().then(renderChrome).catch(() => {});
    } catch (e) { err.textContent = e.message; }
    save.disabled = reset.disabled = false;
  };
  reset.onclick = () => put('');
  return h('form.set-row', { onsubmit: (e) => { e.preventDefault(); put(input.value.trim()); } },
    h('div.set-text', {}, h('label', { for: id }, SETTING_LABELS[s.name] || s.name), h('small', {}, upFirst(s.help) + '.'), err),
    h('div.set-input', {}, input, save, reset));
}

// Shown before "More providers", along with any that have a key.
const PROVIDERS_FIRST = ['openrouter', 'anthropic', 'openai', 'gemini', 'xai', 'mistral', 'local'];

// Settings whose value is a model id on the provider in use.
const MODEL_PICKS = ['model', 'fallback_model', 'cheap_model'];

function providerRow(p, st, change) {
  const inUse = p.status === 'in_use', ready = p.status === 'ready', local = p.kind === 'local';
  const sub = inUse ? h('small.prov-on', {}, h('i'), 'In use' + (p.model ? ' · ' + p.model : ''))
    : ready ? h('small.prov-on', {}, h('i'), 'Ready')
    : h('small', {}, local ? 'Not set up · Ollama, LM Studio, llama.cpp' : p.subscription ? 'Not set up · Use your plan’s key' : 'Not set up · Paste a key');
  const open = st.open === p.id;
  const row = h('div.prov-row', {},
    h('span.prov-ico', { 'aria-hidden': 'true' }, local ? icon('home') : p.name.charAt(0).toUpperCase()),
    h('div.prov-text', {}, h('b', {}, p.name), sub),
    h('button.chip', { 'aria-expanded': open ? 'true' : 'false', onclick: () => { st.open = open ? '' : p.id; st.draw(); } }, open ? 'Close' : inUse || ready ? 'Manage' : 'Set up'));
  if (!open) return row;

  const err = h('p.err', { role: 'alert' });
  // run sends one change and redraws the list from the answer.
  const run = async (btn, busy, call, done) => {
    err.textContent = ''; const label = btn.textContent; btn.disabled = true; btn.textContent = busy;
    try { const r = await call(); st.open = ''; toast(done); change(r.providers); }
    catch (e) { err.textContent = upFirst(e.message); btn.disabled = false; btn.textContent = label; }
  };
  const connect = (body) => api('/api/providers', { method: 'POST', body: { id: p.id, ...body } });
  const kids = [p.note && h('p.d-empty', {}, p.note)];
  if (ready) {
    kids.push(h('button.chip.primary', { type: 'button', onclick: (e) => run(e.currentTarget, 'Switching…', () => connect({}), `Models now run on ${p.name}.`) }, 'Use ' + p.name));
  }
  if (local) {
    const [addrL, addr] = field('Server address', { type: 'text', value: p.address || '', placeholder: 'http://192.168.1.20:11434', required: true, autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false' });
    const btn = h('button.chip.primary', { type: 'submit' }, inUse ? 'Change server' : 'Connect');
    kids.push(h('form.prov-form', { onsubmit: (e) => { e.preventDefault(); run(btn, 'Connecting…', () => connect({ address: addr.value.trim() }), 'Models now run on your own server.'); } }, addrL, btn));
  } else {
    const [keyL, key] = field(inUse || ready ? 'Replace the key' : 'API key', { type: 'password', required: true, autocomplete: 'new-password', spellcheck: 'false' });
    const btn = h('button.chip' + (ready || inUse ? '' : '.primary'), { type: 'submit' }, inUse || ready ? 'Save key' : 'Connect');
    kids.push(h('form.prov-form', { onsubmit: (e) => { e.preventDefault(); run(btn, 'Checking…', () => connect({ key: key.value.trim() }), inUse ? 'Key replaced.' : `Models now run on ${p.name}.`); } },
      keyL, btn, p.keys_url && h('a.linkish', { href: p.keys_url, target: '_blank', rel: 'noopener noreferrer' }, 'Get a key')));
    kids.push(h('p.d-empty', {}, 'The key is checked with ' + p.name + ', stored encrypted, and never shown to a model.'));
    if (inUse || ready) {
      kids.push(h('button.chip.danger', { type: 'button', onclick: (e) => {
        if (!confirm(inUse ? `Remove the ${p.name} key? Sprigs can’t reply until you set up another provider.` : `Remove the ${p.name} key?`)) return;
        run(e.currentTarget, 'Removing…', () => api('/api/providers/' + encodeURIComponent(p.id), { method: 'DELETE' }), 'Key removed.');
      } }, 'Remove key'));
    }
  }
  return h('div.prov-open', {}, row, h('div.prov-panel', {}, kids, err));
}

function providerList(onChange) {
  const st = { open: '', more: false, items: null, draw: () => {} };
  const card = h('div.prov-card', {}, h('p.d-empty', {}, 'Loading…'));
  const change = (items) => {
    st.items = items; st.draw();
    onChange();
    refreshMe().then(renderChrome).catch(() => {});
  };
  st.draw = () => {
    const rank = (p) => (p.status === 'in_use' ? 0 : p.status === 'ready' ? 1 : 2);
    const shown = (p) => p.status !== 'none' || PROVIDERS_FIRST.includes(p.id);
    const first = st.items.filter(shown).sort((a, b) => rank(a) - rank(b));
    const rest = st.items.filter((p) => !shown(p));
    card.replaceChildren(...first.map((p) => providerRow(p, st, change)),
      rest.length && h('button.prov-more', { 'aria-expanded': st.more ? 'true' : 'false', onclick: () => { st.more = !st.more; st.draw(); } },
        h('span', {}, 'More providers'), h('small', {}, String(rest.length)), icon('back')),
      ...(st.more ? rest.map((p) => providerRow(p, st, change)) : []));
  };
  const load = async () => {
    try { st.items = (await api('/api/providers')).providers; st.draw(); }
    catch (e) { card.replaceChildren(h('p.d-empty', {}, 'Couldn’t load the providers: ' + e.message)); }
  };
  load();
  return h('section.set-group', {},
    h('div.section-title', {}, h('h2', {}, 'Providers'), h('button.linkish.quiet', { type: 'button', onclick: load }, 'Check again')),
    h('p.d-empty', {}, 'Where Patch’s models run. One is in use at a time; keys you add for the others are kept, so you can switch back.'),
    card);
}

// settingRows shows the settings pick chooses from all of them. all is
// a function giving the list (loaded once for the dialog).
function settingRows(all, pick) {
  const body = h('div.set-group', {}, h('p.d-empty', {}, 'Loading…'));
  const load = async () => {
    try {
      const rows = pick(await all());
      body.replaceChildren(...(rows.length ? rows.map(settingRow) : [h('p.d-empty', {}, 'Nothing here.')]));
    } catch (e) { body.replaceChildren(h('p.d-empty', {}, 'Couldn’t load the settings: ' + e.message)); }
  };
  load();
  body.reload = load;
  return body;
}

const named = (names) => (all) => names.map((n) => all.find((s) => s.name === n)).filter(Boolean);

// aiSection: where models run, and which of them do what.
function aiSection(st) {
  // The provider's model ids, offered as suggestions in the model fields.
  const ids = h('datalist', { id: 'model-ids' });
  let asked = 0;
  const loadIds = async () => {
    // Only the latest answer counts: an earlier provider's list may arrive late.
    const mine = ++asked;
    let models = [];
    try { models = (await api('/api/models')).models; } catch { /* ids can still be typed */ }
    if (mine === asked) ids.replaceChildren(...models.map((m) => h('option', { value: m })));
  };
  loadIds();
  const rows = settingRows(st.all, named(SETTING_SECTIONS.ai));
  // A provider switch changes the models and their list.
  return [providerList(() => { st.reload(); rows.reload(); loadIds(); }),
    h('section.set-group', {}, h('div.section-title', {}, h('h2', {}, 'Models')),
      h('p.d-empty', {}, 'Which of the provider’s models Patch thinks with. Pick from its list or type an id.'), rows), ids];
}

// browserSection: what's kept in this browser only.
function browserSection() {
  const themes = [['auto', 'System', 'auto'], ['light', 'Light', 'sun'], ['dark', 'Dark', 'moon']];
  const seg = h('div.seg', { role: 'group', 'aria-label': 'Theme' });
  const drawSeg = () => {
    const cur = document.documentElement.dataset.theme || 'auto';
    seg.replaceChildren(...themes.map(([id, label, ic]) => h('button', { type: 'button', 'aria-pressed': cur === id ? 'true' : 'false', onclick: () => { setTheme(id); drawSeg(); } }, icon(ic), label)));
  };
  drawSeg();
  const note = h('button.switch', { type: 'button', role: 'switch', 'aria-label': 'Notifications', onclick: async () => { await toggleNotify(); drawNote(); } }, h('i'));
  const drawNote = () => note.setAttribute('aria-checked', load('thicket.notify', false) ? 'true' : 'false');
  drawNote();
  return h('div.set-group', {},
    h('div.set-row', {}, h('div.set-text', {}, h('b', {}, 'Theme'), h('small', {}, 'Light, dark, or whatever your system uses.')), seg),
    h('div.set-row', {}, h('div.set-text', {}, h('b', {}, 'Notifications'), h('small', {}, 'Tell me when Patch messages me while Thicket is in the background.')), note),
    h('div.set-row', {}, h('div.set-text', {}, h('b', {}, 'Sign out'), h('small', {}, 'End this session in this browser.')), h('button.chip', { type: 'button', onclick: signOut }, 'Sign out')),
    h('p.d-empty', {}, 'Theme and notifications are saved in this browser, not in your account.'));
}

// settingsSections lists what the signed-in person may see, in order.
function settingsSections(st) {
  const admin = S.me.settings;
  const placed = new Set(Object.values(SETTING_SECTIONS).flat());
  const rows = (id) => () => settingRows(st.all, named(SETTING_SECTIONS[id]));
  return [
    admin && { id: 'homelab', group: 'Patch', icon: 'server', name: 'Homelab', sub: 'What Patch may do on its own', body: () => [rows('homelab')(), h('p.d-empty.pad', {}, 'Recoveries are capped at 3 per container, guest or app an hour; after that Patch stops and tells you. Anything that isn’t a start, restart or redeploy always asks first. Patch reaches you on Discord (or wherever you last talked) when it acts or something needs you.')] },
    admin && { id: 'ai', group: 'Patch', icon: 'brain', name: 'AI', sub: 'Where models run, and which ones', body: () => aiSection(st) },
    admin && { id: 'spending', group: 'Patch', icon: 'coin', name: 'Spending', sub: 'Caps on what models may cost. 0 means no cap.', body: rows('spending') },
    admin && { id: 'behaviour', group: 'Patch', icon: 'leaf', name: 'Behaviour', sub: 'How Patch answers and keeps in touch', body: rows('behaviour') },
    admin && { id: 'web', group: 'Patch', icon: 'search', name: 'Web and documents', sub: 'Searching the web and reading PDFs', body: rows('web') },
    admin && { id: 'voice', group: 'Patch', icon: 'mic', name: 'Voice', sub: 'Hearing voice messages and reading replies aloud', body: rows('voice') },
    admin && { id: 'connectors', group: 'Patch', icon: 'link', name: 'Connectors', sub: 'Tools from MCP servers you run or point at', body: connectorList },
    admin && st.advanced && { id: 'advanced', group: 'Patch', icon: 'sliders', name: 'Advanced', sub: 'Backups, limits and everything else', body: () => settingRows(st.all, (all) => all.filter((s) => !placed.has(s.name))) },
    { id: 'account', group: 'You', icon: 'users', name: 'Your account', sub: 'Name, timezone, password and sessions', body: accountSection },
    { id: 'browser', group: 'This browser', icon: 'sun', name: 'Appearance', sub: 'Theme, notifications and sign-out', body: browserSection },
  ].filter(Boolean);
}

// openSettings shows the settings dialog on a section (the first one the
// person has, if none is named).
function openSettings(want) {
  document.querySelector('.sheet.settings')?.remove();
  const back = document.activeElement;
  let cache;
  const st = {
    advanced: load('thicket.advanced', false),
    all: () => (cache ||= api('/api/settings').then((r) => r.settings).catch((e) => { cache = null; throw e; })),
    reload: () => { cache = null; },
  };
  let cur = want;
  const nav = h('nav.set-nav', { 'aria-label': 'Settings sections' });
  const title = h('h2'), sub = h('small');
  const body = h('div.set-body');
  const close = () => { sheet.remove(); back?.focus?.(); };
  const draw = (focus) => {
    const secs = settingsSections(st);
    const sec = secs.find((x) => x.id === cur) || secs[0];
    cur = sec.id;
    let group = '';
    nav.replaceChildren(...secs.flatMap((x) => {
      const item = h('button.set-tab', { type: 'button', 'aria-current': x.id === cur ? 'page' : null, onclick: () => { cur = x.id; draw(true); } }, icon(x.icon), h('span', {}, x.name));
      const out = x.group === group ? [item] : [h('div.set-nav-label', {}, x.group), item];
      group = x.group;
      return out;
    }), S.me.settings && h('label.set-adv', {}, h('span', {}, 'Advanced mode'),
      h('button.switch', { type: 'button', role: 'switch', 'aria-checked': st.advanced ? 'true' : 'false', onclick: () => { st.advanced = !st.advanced; save('thicket.advanced', st.advanced); draw(); } }, h('i'))));
    title.textContent = sec.name; sub.textContent = sec.sub;
    body.replaceChildren(...[sec.body()].flat());
    body.scrollTop = 0;
    if (focus) nav.querySelector('[aria-current]')?.focus();
  };
  const sheet = h('div.sheet.settings', { role: 'dialog', 'aria-modal': 'true', 'aria-label': 'Settings', onclick: (ev) => { if (ev.target === sheet) close(); } },
    h('div.set-modal', {}, nav,
      h('div.set-pane', {},
        h('header.set-head', {}, h('div', {}, title, sub), h('button.icon-btn', { 'aria-label': 'Close settings', onclick: close }, icon('x'))),
        body)));
  sheet.addEventListener('keydown', (ev) => {
    if (ev.key === 'Escape') { ev.stopPropagation(); close(); return; }
    if (ev.key !== 'Tab') return;
    // Tab stays inside the dialog: past either end it wraps to the other.
    const stops = [...sheet.querySelectorAll('button, a[href], input, select, textarea, summary, [tabindex]:not([tabindex="-1"])')]
      .filter((el) => !el.disabled && !el.hidden && el.getClientRects().length);
    if (!stops.length) return;
    const first = stops[0], last = stops[stops.length - 1];
    if (!sheet.contains(document.activeElement)) { ev.preventDefault(); first.focus(); }
    else if (ev.shiftKey && document.activeElement === first) { ev.preventDefault(); last.focus(); }
    else if (!ev.shiftKey && document.activeElement === last) { ev.preventDefault(); first.focus(); }
  });
  // Focus that lands outside the dialog some other way comes back.
  const keepIn = (ev) => {
    if (!sheet.isConnected) return document.removeEventListener('focusin', keepIn);
    if (!sheet.contains(ev.target)) nav.querySelector('[aria-current]')?.focus();
  };
  document.addEventListener('focusin', keepIn);
  document.body.append(sheet);
  draw(true);
}

function connectorList() {
  const hostName = S.bot?.name || 'Patch';
  const askHost = (text) => { document.querySelector('.sheet.settings')?.remove(); ask(text); };
  const list = h('div.cal-list', {}, h('p.d-empty', {}, 'Loading…'));
  const load = async () => {
    try {
      const items = (await api('/api/integrations')).integrations;
      list.replaceChildren(...(items.length ? items.map((c) => {
        const ok = c.status.startsWith('connected');
        return h('div.cal-src', {},
          h('div', {}, h('b', {}, c.name), h('small', {}, c.target),
            h('small' + (ok ? '' : '.err'), {}, upFirst(c.status)),
            h('small', {}, c.used_by.length ? 'Patch can use it' : `Patch can’t use it yet. Ask ${hostName} to turn it on.`)),
          !c.used_by.length && h('button.chip', { onclick: () => askHost(`${hostName}, give yourself access to the ${c.name} connector`) }, 'Turn on'),
          h('button.chip', { onclick: async () => {
            if (!confirm(`Remove ${c.name}? Patch loses its tools.`)) return;
            try { await api('/api/integrations/' + encodeURIComponent(c.name), { method: 'DELETE' }); toast('Removed'); load(); } catch (e) { toast(e.message); }
          } }, 'Remove'));
      }) : [h('p.d-empty', {}, 'No connectors yet.')]));
    } catch (e) { list.replaceChildren(h('p.d-empty', {}, 'Couldn’t load the connectors: ' + e.message)); }
  };
  load();
  const [nameL, name] = field('Name', { placeholder: 'home_assistant', required: true, pattern: '[a-z0-9]+(_[a-z0-9]+)*', minlength: 2, maxlength: 42, autocapitalize: 'none', spellcheck: 'false', autocomplete: 'off' });
  const [urlL, url] = field('Address of its MCP server', { type: 'url', placeholder: 'https://…/mcp', required: true, autocomplete: 'off', spellcheck: 'false' });
  const [tokL, tok] = field('Access token (if it needs one)', { type: 'password', autocomplete: 'new-password' });
  const err = h('p.err', { role: 'alert' });
  const btn = h('button.btn', { type: 'submit' }, 'Connect');
  const form = h('form.cal-form', { onsubmit: async (e) => {
    e.preventDefault(); err.textContent = ''; btn.disabled = true; btn.textContent = 'Connecting…';
    try {
      const c = await api('/api/integrations', { method: 'POST', body: { name: name.value.trim(), url: url.value.trim(), token: tok.value } });
      form.reset(); toast(`Connected ${c.name}: ${c.tools.length} tool${c.tools.length === 1 ? '' : 's'}.`); load();
    } catch (ex) { err.textContent = upFirst(ex.message); }
    btn.disabled = false; btn.textContent = 'Connect';
  } }, nameL, h('small.hint', {}, 'Lowercase letters, digits and underscores.'), urlL, tokL, err, btn,
  h('p.d-empty', {}, 'The token is stored encrypted and never shown to a model. A new connector’s tools stay off until you turn them on.'));
  const signIn = h('div.cal-src', {},
    h('div', {}, h('b', {}, 'A service you sign in to'), h('small', {}, `Notion, Linear, Sentry and the like have no token to paste. ${hostName} sends you a sign-in link in chat.`)),
    h('button.chip.primary', { onclick: () => askHost(`${hostName}, can you connect `) }, `Ask ${hostName}`));
  return h('section.cal-sources', {}, list,
    h('details.cal-add', {}, h('summary', {}, 'Add a connector by address'), form), signIn);
}

// ---------- memory ----------

// Relationship kinds first: they're the point of this screen.
const REL_KINDS = ['tone', 'likes', 'dislikes', 'inside_joke', 'shared_history'];

const FACT_KINDS = ['fact', 'preference', 'person', 'project', 'context'];

const KIND_LABELS = { tone: 'How to talk to me', likes: 'Likes', dislikes: 'Dislikes', inside_joke: 'In-joke', shared_history: 'Shared moment',
  fact: 'Fact', preference: 'Preference', person: 'Person', project: 'Project', context: 'For now', followup: 'Follow-up' };

// memoryPanel lists memories, relationship apart from facts, each one
// editable, lockable, undoable and deletable.
function memoryPanel(opts) {
  const box = h('div.mem-panel', {}, h('p.d-empty', {}, 'Loading…'));
  const q = opts.sprig ? '?sprig=' + encodeURIComponent(opts.sprig) : '';
  const load = async () => {
    const session = S.session;
    let res;
    try { res = await api('/api/memories' + q); }
    catch (e) { if (session === S.session) box.replaceChildren(h('p.d-empty', {}, 'Couldn’t load memories: ' + e.message)); return; }
    if (session !== S.session || !box.isConnected) return;
    const groupBy = (list, key) => {
      const m = new Map();
      for (const x of list) { const k = key(x); if (!m.has(k)) m.set(k, []); m.get(k).push(x); }
      return [...m.entries()].sort((a, b) => (a[0] === '' ? -1 : b[0] === '' ? 1 : a[0].localeCompare(b[0])));
    };
    const section = (title, sub, list, label) => h('section.mem-section', {},
      h('div.section-title', {}, h('h2', {}, title), h('small', {}, sub)),
      list.length ? groupBy(list, (m) => m.sprig_name || '').map(([who, items]) => h('div.mem-group', {},
        h('h3', {}, label(who)), items.map((m) => memoryItem(m, load))))
        : h('p.d-empty', {}, 'Nothing yet.'));
    box.replaceChildren(
      section('Relationship', 'How to be with you: tone, what lands, what annoys', res.relationship,
        (who) => (who ? 'With ' + who : 'General')),
      section('Facts', 'What Patch knows about your lab and you', res.facts, (who) => (who ? 'With ' + who : 'The lab and you')),
      memoryAdd(opts, load));
  };
  load();
  return box;
}

function memoryItem(m, reload) {
  const when = new Date(m.created_at);
  const changed = m.updated_at !== m.created_at ? ' · changed ' + relTime(m.updated_at) : '';
  const err = h('p.err', { role: 'alert' });
  const act = async (fn, msg) => {
    err.textContent = '';
    try { await fn(); if (msg) toast(msg); reload(); } catch (e) { err.textContent = e.message; }
  };
  const view = h('div.mem-text', {}, m.content);
  const item = h('div.mem-item' + (m.locked ? '.locked' : ''), {},
    view,
    h('div.mem-meta', {},
      h('span.badge', {}, KIND_LABELS[m.kind] || m.kind),
      m.person_name && h('span.badge', {}, m.person_name),
      m.locked && h('span.badge', { title: 'The automatic memory review never changes it' }, 'Kept as you said'),
      h('span', {}, `From ${m.from} · ${when.toLocaleDateString([], { day: 'numeric', month: 'short', year: 'numeric' })}${changed}`)),
    h('div.mem-actions', {},
      h('button.chip', { onclick: () => edit() }, 'Edit'),
      h('button.chip', { onclick: () => act(() => api(`/api/memories/${m.id}/lock`, { method: 'PUT', body: { locked: !m.locked } }), m.locked ? 'Unlocked: the review may update it' : 'Locked') },
        m.locked ? 'Unlock' : 'Lock'),
      m.undoable && h('button.chip', { onclick: () => act(() => api(`/api/memories/${m.id}/undo`, { method: 'POST' }), 'Undone') }, 'Undo'),
      h('button.chip', { onclick: () => { if (confirm('Forget this for good? It can’t be undone.')) act(() => api(`/api/memories/${m.id}`, { method: 'DELETE' }), 'Forgotten'); } }, 'Delete')),
    err);
  const edit = () => {
    const input = h('textarea.field.mem-input', { rows: 2, maxlength: 300, 'aria-label': 'Memory' });
    input.value = m.content;
    const kinds = REL_KINDS.includes(m.kind) || m.sprig ? [...REL_KINDS, ...FACT_KINDS] : FACT_KINDS;
    const kind = h('select.field.mem-kind', { 'aria-label': 'Kind' }, kinds.concat(kinds.includes(m.kind) ? [] : [m.kind]).map((k) => h('option', { value: k, selected: k === m.kind }, KIND_LABELS[k] || k)));
    const form = h('form.mem-edit', { onsubmit: (e) => {
      e.preventDefault();
      act(() => api(`/api/memories/${m.id}`, { method: 'PATCH', body: { content: input.value.trim(), kind: kind.value } }), 'Saved. Sprigs use it from their next reply.');
    } }, input, h('div.mem-actions', {}, kind, h('button.chip.primary', { type: 'submit' }, 'Save'), h('button.chip', { type: 'button', onclick: reload }, 'Cancel')));
    view.replaceWith(form);
    input.focus();
  };
  return item;
}

// Players are kept by message id, so a new message re-rendering the feed
// doesn't cut off one that's playing.
const players = new Map();

// A reply's audio can come in parts: the player plays them in order.
function voicePlayer(m, s) {
  let el = players.get(m.id);
  if (!el) {
    const url = (part) => `/api/chats/${encodeURIComponent(m.chat)}/messages/${m.id}/audio?part=${part}`;
    let part = 0;
    el = h('audio.voice', { controls: true, preload: 'none', 'aria-label': s.name === 'Your recording' ? s.name : `${s.name}, spoken`, src: url(0) });
    // Played by hand: the reply that was playing on its own stops, and
    // so do its parts still to come.
    el.addEventListener('play', () => {
      T.from = Infinity; T.queue = [];
      if (T.playing) { T.playing = false; T.audio.pause(); }
    });
    el.addEventListener('ended', () => {
      const parts = Math.max(el.parts || 1, el.message?.audio_parts || 1);
      if (part + 1 < parts) { part++; el.src = url(part); el.play().catch(() => {}); } else if (part) { part = 0; el.src = url(0); }
    });
    players.set(m.id, el);
  }
  // A history reload replaces the message object: read the current one.
  el.message = m;
  el.parts = Math.max(el.parts || 1, m.audio_parts || 1);
  return el;
}

async function setVoiceMode(s, mode) {
  try {
    const r = await api(`/api/sprigs/${encodeURIComponent(s.id)}/voice`, { method: 'PUT', body: { mode } });
    s.voice_mode = r.voice_mode;
    renderDetails();
    toast({ full: `${s.name} will read replies out in full`, brief: `${s.name} will say a short version; the full text comes too`, off: `${s.name} will only write` }[mode]);
  } catch (e) { toast('Couldn’t change that: ' + e.message); }
}

async function togglePin(m) {
  try {
    const r = await api(`/api/chats/${encodeURIComponent(m.chat)}/messages/${m.id}/pin`, { method: 'POST', body: { pinned: !m.pinned } });
    const changed = r.pinned !== !!m.pinned;
    m.pinned = r.pinned;
    renderFeed(m.chat);
    if (!changed && r.note) toast(r.note);
    else toast(m.pinned ? 'Pinned for the rest of this conversation' : 'Unpinned');
  } catch (e) { toast('Couldn’t change the pin: ' + e.message); }
}

async function rememberMessage(m) {
  try {
    const r = await api(`/api/chats/${encodeURIComponent(m.chat)}/messages/${m.id}/remember`, { method: 'POST' });
    toast(r.note || 'Remembered');
  } catch (e) { toast('Couldn’t remember it: ' + e.message); }
}

async function deleteMessage(m) {
  if (!confirm(m.role === 'user' ? 'Delete your message? Sprigs won’t see it anymore.' : 'Delete this message? Sprigs won’t see it anymore.')) return;
  try {
    await api(`/api/chats/${encodeURIComponent(m.chat)}/messages/${m.id}`, { method: 'DELETE' });
    onDeleted(m.chat, m.id);
  } catch (e) { toast('Couldn’t delete it: ' + e.message); }
}

const MAX_FILES = 8;

const MAX_RECORDING_MS = 5 * 60 * 1000;

function canRecord() {
  return !!(navigator.mediaDevices?.getUserMedia && window.MediaRecorder);
}

// ---------- push-to-talk ----------
//
// The mic button: hold it (or Space, on a computer) to talk and let go to
// send; tap it to record a voice message and tap again to send. Either
// way the recording goes up as a file, the server puts its transcript in
// its place, and Patch's spoken reply plays as it arrives, a sentence or
// so at a time. Talking again stops it.

const HOLD_MS = 350;       // pressed longer than this: push-to-talk
const MIN_RECORDING_MS = 500;
// A moment of silence, played while the button is pressed so the browser
// lets the reply's audio play later without another tap (iOS).
const SILENCE = 'data:audio/wav;base64,UklGRjQAAABXQVZFZm10IBAAAAABAAEAQB8AAIA+AAACABAAZGF0YRAAAAAAAAAAAAAAAAAAAAAAAAAA';

const R = {
  rec: null, stream: null, chunks: [], type: '', started: 0,
  starting: false,  // waiting for the microphone
  pressed: 0,       // when the button (or Space) went down; 0 = up
  holding: false,   // this recording is push-to-talk: it ends on release
  cancel: false,    // drop the recording once the microphone is on
  timer: 0,
  ta: () => null,   // the composer's text box, for the recording clock
  done: null,       // what to do with a tap-to-record recording
};

// What Patch says back to a recording: the parts of its spoken reply,
// played in order.
const T = { audio: null, from: Infinity, queue: [], playing: false };

let $said;
function announce(text) {
  if (!$said) { $said = h('div.sr-only', { role: 'status', 'aria-live': 'polite' }); document.body.append($said); }
  $said.textContent = text;
}

function paintMics() {
  // Waiting for the microphone (R.starting) isn't recording yet: nothing
  // is captured until rec.start().
  const on = !!R.rec;
  const label = R.starting ? 'Waiting for the microphone…' : R.holding && on ? 'Talking: let go to send' : on ? 'Stop and send the voice message' : 'Talk to Patch: hold to talk, or tap to record a voice message';
  for (const b of document.querySelectorAll('button.mic')) {
    b.classList.toggle('recording', on);
    b.classList.toggle('waiting', R.starting);
    b.setAttribute('aria-pressed', on ? 'true' : 'false');
    b.setAttribute('aria-label', label);
    b.title = label;
    b.replaceChildren(icon(on && !R.holding ? 'stop' : 'mic'));
  }
  const ta = R.ta();
  if (!ta) return;
  if (R.starting) { ta.dataset.placeholder ||= ta.placeholder; ta.placeholder = 'Waiting for the microphone…'; return; }
  if (!on) { ta.placeholder = ta.dataset.placeholder || ta.placeholder; return; }
  ta.dataset.placeholder ||= ta.placeholder;
  const sec = Math.floor((Date.now() - (R.started || Date.now())) / 1000);
  const t = `${Math.floor(sec / 60)}:${String(sec % 60).padStart(2, '0')}`;
  ta.placeholder = R.holding ? `Listening… ${t}. Let go to send` : `Recording… ${t}. Tap stop to send`;
}

async function startRecording() {
  R.starting = true; R.cancel = false; paintMics();
  let stream;
  try { stream = await navigator.mediaDevices.getUserMedia({ audio: true }); }
  catch { R.starting = false; R.holding = false; paintMics(); return toast('Microphone not available. Check the browser’s permission for this site.'); }
  const type = ['audio/webm;codecs=opus', 'audio/ogg;codecs=opus', 'audio/mp4', 'audio/webm'].find((t) => MediaRecorder.isTypeSupported?.(t)) || '';
  let rec;
  try { rec = new MediaRecorder(stream, type ? { mimeType: type } : {}); }
  catch { stream.getTracks().forEach((t) => t.stop()); R.starting = false; R.holding = false; paintMics(); return toast('This browser can’t record audio.'); }
  R.starting = false;
  if (R.cancel) {
    // Let go while the browser asked for the microphone: nothing was said.
    stream.getTracks().forEach((t) => t.stop());
    R.holding = false; paintMics();
    return announce('Microphone ready. Hold the button to talk.');
  }
  R.rec = rec; R.stream = stream; R.type = type; R.chunks = [];
  rec.ondataavailable = (e) => { if (e.data.size) R.chunks.push(e.data); };
  rec.onstop = () => finishRecording(rec);
  rec.start();
  R.started = Date.now();
  announce(R.holding ? 'Listening. Let go to send.' : R.pressed ? 'Listening.' : 'Recording. Press the mic again to send.');
  clearInterval(R.timer);
  R.timer = setInterval(() => { paintMics(); if (Date.now() - R.started > MAX_RECORDING_MS) R.rec?.stop(); }, 500);
  paintMics();
}

function finishRecording(rec) {
  R.stream?.getTracks().forEach((t) => t.stop());
  clearInterval(R.timer);
  const mime = (rec.mimeType || R.type || 'audio/webm').split(';')[0];
  const ext = mime.includes('mp4') ? 'm4a' : mime.includes('ogg') ? 'ogg' : 'webm';
  const long = Date.now() - R.started > MIN_RECORDING_MS;
  const chunks = R.chunks, held = R.holding, cancelled = R.cancel;
  Object.assign(R, { rec: null, stream: null, chunks: [], started: 0, holding: false, cancel: false });
  paintMics();
  if (cancelled) return announce('Recording discarded.');
  if (!long || !chunks.length) return announce(held ? 'Too short to send. Hold the button while you talk.' : 'Too short to send.');
  const file = new File(chunks, `voice message.${ext}`, { type: mime });
  listenForReply();
  announce('Sent. Waiting for Patch.');
  if (held || !R.done) send(S.chat, '', [file]); else R.done(file);
}

// pressTalk: the mic button, or Space, went down.
function pressTalk() {
  if (R.pressed) return;
  if (R.rec || R.starting) { // tap-to-record: this press ends it
    if (R.rec && !R.holding) R.rec.stop();
    return;
  }
  stopReplyAudio();
  primeAudio();
  R.pressed = Date.now();
  R.holding = false;
  startRecording();
}

// releaseTalk: it came up. Held long enough, it was push-to-talk: send.
// A tap leaves the recording running until the next tap.
function releaseTalk() {
  if (!R.pressed) return;
  primeAudio(); // on phones the release, not the press, lets audio play
  const held = Date.now() - R.pressed >= HOLD_MS;
  R.pressed = 0;
  if (!held) { if (R.rec) announce('Recording. Press the mic again to send.'); paintMics(); return; }
  if (R.starting) { R.cancel = true; return; }
  if (R.rec) { R.holding = true; R.rec.stop(); }
}

// While held past HOLD_MS, the button shows it's push-to-talk.
setInterval(() => {
  if (!R.pressed || R.holding || !(R.rec || R.starting) || Date.now() - R.pressed < HOLD_MS) return;
  R.holding = true; paintMics();
  if (R.rec) announce('Listening. Let go to send.'); // else startRecording says so once it is
}, 100);

// micButton is the mic in the composer. Its state lives in R, so a
// re-render mid-recording keeps the recording.
function micButton(textarea, done) {
  R.ta = textarea; R.done = done;
  const btn = h('button.tool.mic', { type: 'button' }, icon('mic'));
  btn.addEventListener('pointerdown', (e) => {
    if (e.button !== 0) return;
    e.preventDefault(); // no focus change, text selection or long-press menu
    try { btn.setPointerCapture(e.pointerId); } catch { /* gone */ }
    pressTalk();
  });
  btn.addEventListener('pointerup', releaseTalk);
  btn.addEventListener('pointercancel', releaseTalk);
  btn.addEventListener('contextmenu', (e) => e.preventDefault());
  btn.addEventListener('keydown', (e) => {
    if (e.key !== ' ' && e.key !== 'Enter') return;
    e.preventDefault(); e.stopPropagation();
    if (!e.repeat) pressTalk();
  });
  btn.addEventListener('keyup', (e) => {
    if (e.key !== ' ' && e.key !== 'Enter') return;
    e.preventDefault(); e.stopPropagation();
    releaseTalk();
  });
  queueMicrotask(paintMics);
  return btn;
}

// The button may be re-rendered while held: let go anywhere still counts.
window.addEventListener('pointerup', releaseTalk);
window.addEventListener('blur', releaseTalk);

// primeAudio plays a moment of silence on the reply player from inside
// the press, so its audio can start on its own later.
function primeAudio() {
  if (!T.audio) {
    T.audio = new Audio();
    T.audio.addEventListener('ended', playNextPart);
    T.audio.addEventListener('error', playNextPart);
    T.audio.addEventListener('timeupdate', () => { if (T.playing) { S.speakUntil = Date.now() + 600; wakeTile(); } });
  }
  if (!T.playing) { T.audio.src = SILENCE; T.audio.play().catch(() => { /* not allowed yet */ }); }
}

// listenForReply: replies after now are played as their audio arrives.
function listenForReply() {
  T.from = S.latest.get(S.chat)?.id || 0;
}

// stopTalk ends everything voice: a recording (dropped, not sent), the
// reply playing and any player. For sign-out.
function stopTalk() {
  if (R.rec) { R.cancel = true; R.rec.stop(); } else if (R.starting) R.cancel = true;
  R.pressed = 0;
  stopReplyAudio();
  if (T.audio) T.audio.removeAttribute('src');
  for (const el of players.values()) { el.pause(); el.removeAttribute('src'); }
  players.clear();
}

function stopReplyAudio() {
  const was = T.playing;
  T.queue = []; T.playing = false; T.from = Infinity;
  if (T.audio && !T.audio.paused) T.audio.pause();
  for (const el of players.values()) if (!el.paused) el.pause();
  S.speakUntil = 0;
  if (was) announce('Stopped.');
}

function queueReplyPart(chat, id, part) {
  if (chat !== S.chat || id <= T.from || !T.audio) return;
  T.queue.push(`/api/chats/${encodeURIComponent(chat)}/messages/${id}/audio?part=${part}`);
  if (!T.playing) playNextPart();
}

function playNextPart() {
  if (!T.playing && !T.queue.length) return;
  const next = T.queue.shift();
  if (!next) { T.playing = false; announce('Patch finished speaking.'); renderStageChrome(); return; }
  if (!T.playing) announce('Patch is speaking. Press the mic to interrupt.');
  T.playing = true;
  T.audio.src = next;
  T.audio.play().catch(() => { T.playing = false; T.queue = []; });
}

// cronText reads the common cron shapes aloud; anything else stays as is.
function cronText(spec) {
  const named = { '@hourly': 'Every hour', '@daily': 'Every day at midnight', '@midnight': 'Every day at midnight', '@weekly': 'Sundays at midnight', '@monthly': 'Monthly' };
  if (named[spec]) return named[spec];
  const f = spec.trim().split(/\s+/);
  if (f.length !== 5 || !/^\d+$/.test(f[0]) || !/^\d+$/.test(f[1]) || f[3] !== '*') return spec;
  const at = new Date(2000, 0, 1, +f[1], +f[0]).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
  const days = ['Sundays', 'Mondays', 'Tuesdays', 'Wednesdays', 'Thursdays', 'Fridays', 'Saturdays', 'Sundays'];
  let when;
  if (f[2] !== '*') when = /^\d+$/.test(f[2]) && f[4] === '*' ? `Monthly on day ${f[2]}` : null;
  else if (f[4] === '*') when = 'Every day';
  else if (f[4] === '1-5') when = 'Weekdays';
  else if (f[4] === '0,6' || f[4] === '6,0') when = 'Weekends';
  else if (/^[0-7]$/.test(f[4])) when = days[+f[4]];
  else if (/^[0-7](,[0-7])+$/.test(f[4])) when = f[4].split(',').map((d) => days[+d].slice(0, 3)).join(', ');
  return when ? `${when} at ${at}` : spec;
}

// memoryAdd adds a memory, as said: a fact about the lab or the person,
// or how Patch should talk to them.
function memoryAdd(opts, reload) {
  const kinds = [...FACT_KINDS, ...REL_KINDS];
  const kind = h('select.field.mem-kind', { 'aria-label': 'Kind' }, kinds.map((k) => h('option', { value: k }, KIND_LABELS[k] || k)));
  const input = h('textarea.field.mem-input', { rows: 2, maxlength: 300, required: true, placeholder: 'The NAS is a TrueNAS box with 4x8 TB in RAIDZ1. Jellyfin matters most.', 'aria-label': 'Memory' });
  const err = h('p.err', { role: 'alert' });
  const form = h('form.mem-edit', { onsubmit: async (e) => {
    e.preventDefault(); err.textContent = '';
    try {
      await api('/api/memories', { method: 'POST', body: { sprig: REL_KINDS.includes(kind.value) ? opts.sprig : '', kind: kind.value, content: input.value.trim(), person: 0 } });
      toast(`Added. ${S.bot?.name || 'Patch'} uses it from the next reply.`); reload();
    } catch (ex) { err.textContent = ex.message; }
  } }, input, h('div.mem-actions', {}, kind, h('button.chip.primary', { type: 'submit' }, 'Add')), err,
  h('p.d-empty', {}, 'What you write here is kept as you said it: the automatic memory review never changes it.'));
  return h('details.cal-add', {}, h('summary', {}, 'Add a memory'), form);
}

// ---------- boot ----------

async function boot() {
  if (location.pathname === '/login') return showLogin();
  if (location.pathname === '/invite') return showInvite();
  try {
    await refreshMe();
  } catch (e) {
    if (e.status === 401) return showSignedOut();
    return showGate('Thicket isn’t answering', 'Couldn’t reach the server (' + e.message + '). It may be restarting.', h('button.btn', { onclick: () => location.reload() }, 'Try again'));
  }
  if (location.pathname !== '/') history.replaceState(null, '', '/');
  if (MOBILE.matches && S.panel === 'chat' && !load('thicket.panel.set', false)) S.panel = '';
  renderShell();
  connect();
  loadLab();
  loadChat(S.chat).then(() => renderFeed(S.chat, null, true));
  if ('serviceWorker' in navigator) navigator.serviceWorker.register('/sw.js').catch(() => {});
}

async function refreshMe() {
  const session = S.session;
  const me = await api('/api/me');
  if (session !== S.session) throw new Error('signed out');
  S.me = me;
  S.status = me.status || {};
  S.sprigs = new Map(me.sprigs.map((s) => [s.id, s]));
  S.bot = me.sprigs.find((s) => s.host) || me.sprigs[0] || null;
  S.chat = S.bot ? `${me.user.id}.${S.bot.id}` : '';
  S.latest = new Map((me.latest || []).map((m) => [m.chat, m]));
}

// renderChrome refreshes what shows the account's state: the stage and
// the control bar.
function renderChrome() {
  renderStageChrome();
  renderBar();
}

// ---------- live events ----------

let es, wasDown = false, downTimer;
function connect() {
  es?.close();
  es = new EventSource('/api/events');
  es.onopen = () => {
    clearTimeout(downTimer);
    if (wasDown) { wasDown = false; S.online = true; resync(); }
  };
  es.onerror = () => {
    wasDown = true;
    clearTimeout(downTimer);
    downTimer = setTimeout(async () => {
      S.online = false; renderChrome();
      try { await api('/api/me'); } catch (e) { if (e.status === 401) endSession(); }
    }, 4000);
  };
  es.onmessage = (e) => {
    let ev; try { ev = JSON.parse(e.data); } catch { return; }
    if (ev.chat && ev.chat !== S.chat) return; // only Patch's chat lives here
    if (ev.type === 'message') onMessage(ev.chat, ev.message);
    else if (ev.type === 'typing') onTyping(ev.chat);
    else if (ev.type === 'deleted') onDeleted(ev.chat, ev.id);
    else if (ev.type === 'sprigs') onRoster();
    else if (ev.type === 'audio') onAudio(ev.chat, ev.id, ev.part || 0);
  };
}

let rosterTimer;
function onRoster() {
  clearTimeout(rosterTimer);
  rosterTimer = setTimeout(async () => {
    try { await refreshMe(); } catch { return; }
    renderShell();
  }, 300);
}

async function resync() {
  try { await refreshMe(); } catch { return; }
  await loadChat(S.chat, { fresh: true });
  if (S.me) { renderShell(); loadLab(); }
}

function onMessage(chat, m) {
  if (S.deleted.has(m.id)) return; // e.g. a transcript that raced its deletion
  const c = S.chats.get(chat);
  // Keep it even while the chat's first load (or a retry) is in flight:
  // loadChat merges what arrived here with its snapshot by id.
  const had = c?.messages.find((x) => x.id === m.id);
  if (had) {
    // Already here: an update, such as the words of a recording.
    Object.assign(had, m);
    renderFeed(chat);
    return;
  }
  if (c) {
    // Replace the optimistic copy of our own message if it's still there.
    const i = m.role === 'user' ? c.messages.findIndex((x) => x.pending && x.content === m.content) : -1;
    if (i >= 0) c.messages.splice(i, 1, m); else c.messages.push(m);
  }
  if (m.role === 'assistant') {
    S.typing.delete(chat);
    notify(chat, m);
    speak(m);
    S.detailsAt.delete(S.bot?.id);
    // What Patch says often follows a change in the lab: look again soon.
    if (Date.now() - S.labAt > 10_000) setTimeout(loadLab, 1500);
  }
  S.latest.set(chat, m);
  if (S.panel === 'chat' && document.visibilityState === 'visible') markRead(chat);
  renderFeed(chat, m.id);
}

function onTyping(chat) {
  S.typing.set(chat, Date.now());
  renderFeed(chat);
  wakeTile();
  setTimeout(() => { if (Date.now() - (S.typing.get(chat) || 0) >= TYPING_MS) { S.typing.delete(chat); renderFeed(chat); } }, TYPING_MS + 50);
}

function onDeleted(chat, id) {
  S.deleted.add(id);
  const c = S.chats.get(chat);
  if (c) c.messages = c.messages.filter((m) => m.id !== id);
  S.audio.get(chat)?.delete(id);
  renderFeed(chat);
}

function notify(chat, m) {
  if (document.visibilityState === 'visible') return;
  if (!('Notification' in window) || Notification.permission !== 'granted' || !load('thicket.notify', false)) return;
  try {
    const n = new Notification(S.bot?.name || 'Thicket', { body: plain(m.content).slice(0, 180), tag: chat, icon: '/app/icon-192.png' });
    // In the desktop app, thicketDesktop brings a hidden window back.
    n.onclick = () => { window.thicketDesktop?.show(); window.focus(); if (S.panel !== 'chat') setPanel('chat'); n.close(); };
  } catch { /* some platforms only allow notifications from the service worker */ }
}

document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'visible' && S.me) {
    if (S.panel === 'chat') markRead(S.chat);
    if (Date.now() - S.labAt > LAB_EVERY) loadLab();
    renderChrome();
  }
});

// endSession drops everything the signed-in account loaded and shows the
// signed-out screen. Used for sign-out and for a session that expired or
// was revoked. Requests still in flight compare S.session before writing
// anything, so a late response can't bring the account's data back.
function endSession() {
  document.querySelector('.sheet.settings')?.remove(); // it shows the account that just ended
  es?.close();
  clearTimeout(downTimer);
  S.session++;
  S.me = null; S.bot = null; S.chat = ''; S.lab = null;
  stopTalk();
  [S.sprigs, S.chats, S.audio, S.typing, S.routines, S.proactive, S.detailsAt, S.drafts, S.latest, S.deleted].forEach((m) => m.clear());
  $stage = $panel = $bar = null;
  if (tile.canvas) { tile.ro?.disconnect(); tile.canvas = null; }
  showSignedOut();
}

// ---------- keyboard ----------

document.addEventListener('keydown', (e) => {
  // The shortcuts act on what's behind an open dialog, so they wait.
  if (!S.me || document.querySelector('.sheet')) return;
  const typing = /^(TEXTAREA|INPUT|SELECT)$/.test(document.activeElement?.tagName);
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
    e.preventDefault();
    $bar?.querySelector('textarea')?.focus();
  } else if (e.key === 'Escape' && S.panel) {
    setPanel(S.panel);
  } else if (e.code === 'Space' && !typing && !e.metaKey && !e.ctrlKey && !e.altKey && !MOBILE.matches && canRecord() && S.chat
    && !/^(BUTTON|A|SUMMARY|AUDIO)$/.test(document.activeElement?.tagName)) {
    // Hold Space to talk, as with the mic button.
    e.preventDefault();
    if (!e.repeat) pressTalk();
  } else if (!typing && !e.metaKey && !e.ctrlKey && !e.altKey) {
    const p = { c: 'chat', l: 'lab', r: 'routines', m: 'memory' }[e.key];
    if (p) { e.preventDefault(); setPanel(p); }
  }
});

document.addEventListener('keyup', (e) => { if (e.code === 'Space') releaseTalk(); });

MOBILE.addEventListener('change', () => { if (S.me) renderShell(); });

// Once a minute: the stage's counters, the lab, and open routines.
setInterval(() => {
  if (!S.me || document.visibilityState !== 'visible') return;
  if (Date.now() - S.labAt >= LAB_EVERY) loadLab();
  renderChrome();
  if (S.panel === 'routines') renderPanel();
}, 30_000);

boot();
