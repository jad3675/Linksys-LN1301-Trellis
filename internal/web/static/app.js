// Trellis admin UI. No framework, no build step, no inline script (CSP).
// All dynamic text goes through textContent; nothing user-supplied is ever
// parsed as HTML.
'use strict';

const $ = (sel) => document.querySelector(sel);

function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'class') el.className = v;
    else if (k === 'value') el.value = v;
    else if (k === 'checked') el.checked = !!v;
    else if (k === 'style') el.style.cssText = v; // CSSOM is allowed by the CSP; style="" attributes are not
    else el.setAttribute(k, v === true ? '' : v);
  }
  for (const kid of kids.flat()) {
    if (kid === null || kid === undefined || kid === false) continue;
    el.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  }
  return el;
}

function toast(msg) {
  const t = $('#toast');
  t.textContent = msg;
  t.classList.add('show');
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => t.classList.remove('show'), 3500);
}

async function api(method, path, body) {
  const opts = { method, headers: { 'X-Trellis': '1' }, credentials: 'same-origin' };
  if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(body);
  }
  const res = await fetch(path, opts);
  let data = null;
  try { data = await res.json(); } catch (_) { /* empty */ }
  if (!res.ok) {
    const err = new Error((data && data.error) || res.statusText);
    err.status = res.status;
    throw err;
  }
  return data;
}

const state = { info: null, view: null, tab: 'nodes', timer: null, dirty: false };

function setMain(...kids) {
  $('#main').replaceChildren(...kids.flat().filter((k) => k !== null && k !== undefined && k !== false));
}

function fmtUptime(s) {
  if (!s) return '';
  const d = Math.floor(s / 86400), hr = Math.floor((s % 86400) / 3600), mi = Math.floor((s % 3600) / 60);
  return d ? `${d}d ${hr}h` : hr ? `${hr}h ${mi}m` : `${mi}m`;
}

function fmtAgo(iso) {
  if (!iso) return 'never';
  const s = Math.round((Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 5) return 'just now';
  if (s < 90) return `${s}s ago`;
  if (s < 5400) return `${Math.round(s / 60)}m ago`;
  return `${Math.round(s / 3600)}h ago`;
}

function short(id) { return (id || '').slice(0, 8); }

// ------------------------------------------------------------------ boot

async function boot() {
  clearInterval(state.timer);
  try {
    state.info = await api('GET', '/api/info');
  } catch (e) {
    setMain(h('p', { class: 'error' }, 'Cannot reach this node: ' + e.message));
    return;
  }
  const info = state.info;
  $('#title').textContent = info.network ? `Trellis · ${info.network}` : 'Trellis';
  if (info.role === 'seeking') return showSetup();
  if (info.role === 'primary') return showPrimary();
  return showMember();
}

function loginForm(onDone, hint) {
  const pw = h('input', { type: 'password', autocomplete: 'current-password', required: true });
  const err = h('p', { class: 'error' });
  const form = h('form', {
    onsubmit: async (ev) => {
      ev.preventDefault();
      err.textContent = '';
      try {
        await api('POST', '/api/login', { password: pw.value });
        onDone();
      } catch (e) { err.textContent = e.message; }
    },
  },
  h('h3', {}, 'Sign in'),
  hint ? h('p', { class: 'muted small' }, hint) : null,
  h('label', {}, 'Admin password'), pw, err,
  h('div', { class: 'btns' }, h('button', { class: 'primary', type: 'submit' }, 'Sign in')));
  setMain(h('div', { class: 'panel narrow' }, form));
  pw.focus();
}

function logoutButton() {
  return h('button', {
    onclick: async () => { await api('POST', '/api/logout'); boot(); },
  }, 'Sign out');
}

// ------------------------------------------------------------------ setup

function showSetup() {
  $('#nav').hidden = true;
  $('#actions').replaceChildren();
  const f = {
    network: h('input', { type: 'text', value: 'Home', maxlength: 32 }),
    node: h('input', { type: 'text', value: state.info.name, maxlength: 32 }),
    country: h('input', { type: 'text', value: 'US', maxlength: 2 }),
    ssid: h('input', { type: 'text', maxlength: 32, required: true }),
    security: h('select', {},
      h('option', { value: 'wpa2-wpa3' }, 'WPA2/WPA3 (compatible)'),
      h('option', { value: 'wpa3' }, 'WPA3 only'),
      h('option', { value: 'wpa2' }, 'WPA2 only')),
    key: h('input', { type: 'password', minlength: 8, maxlength: 63, required: true, autocomplete: 'new-password' }),
    pw: h('input', { type: 'password', minlength: 10, required: true, autocomplete: 'new-password' }),
    pw2: h('input', { type: 'password', minlength: 10, required: true, autocomplete: 'new-password' }),
  };
  const err = h('p', { class: 'error' });
  const form = h('form', {
    onsubmit: async (ev) => {
      ev.preventDefault();
      err.textContent = '';
      if (f.pw.value !== f.pw2.value) { err.textContent = 'Passwords do not match.'; return; }
      try {
        await api('POST', '/api/setup', {
          password: f.pw.value, network_name: f.network.value.trim(), node_name: f.node.value.trim(),
          country: f.country.value.trim().toUpperCase(), ssid: f.ssid.value, security: f.security.value, key: f.key.value,
        });
        toast('Network created. Wi-Fi is coming up.');
        boot();
      } catch (e) { err.textContent = e.message; }
    },
  },
  h('h3', {}, 'This node is not part of a network'),
  h('p', { class: 'muted small' },
    'To add it to an existing Trellis network, press the button on the primary node (or click "Add node" in its dashboard). ',
    'This node is listening and will join on its own, over Ethernet or over the air.'),
  h('p', { class: 'muted small' }, 'Or make this node the primary of a new network:'),
  h('div', { class: 'row' }, h('div', {}, h('label', {}, 'Network name'), f.network), h('div', {}, h('label', {}, 'This node\'s name'), f.node)),
  h('label', {}, 'Country code'), f.country,
  h('p', { class: 'muted small' }, 'Sets the legal radio channels and power. Must be correct.'),
  h('div', { class: 'row' }, h('div', {}, h('label', {}, 'Wi-Fi name (SSID)'), f.ssid), h('div', {}, h('label', {}, 'Security'), f.security)),
  h('label', {}, 'Wi-Fi password'), f.key,
  h('div', { class: 'row' }, h('div', {}, h('label', {}, 'Admin password'), f.pw), h('div', {}, h('label', {}, 'Repeat'), f.pw2)),
  err,
  h('div', { class: 'btns' }, h('button', { class: 'primary', type: 'submit' }, 'Create network')));
  setMain(h('div', { class: 'panel narrow' }, form));
  state.timer = setInterval(async () => {
    try {
      const info = await api('GET', '/api/info');
      if (info.role !== 'seeking') { toast('Joined ' + (info.network || 'network')); boot(); }
    } catch (_) { /* keep waiting */ }
  }, 4000);
}

// ------------------------------------------------------------------ member

async function showMember() {
  $('#nav').hidden = true;
  let local;
  try {
    local = await api('GET', '/api/local');
  } catch (e) {
    if (e.status === 401) return loginForm(boot, 'Members accept the network admin password.');
    setMain(h('p', { class: 'error' }, e.message));
    return;
  }
  $('#actions').replaceChildren(logoutButton());
  const i = local;
  const rep = i.report || {};
  const st = rep.status || {};
  const primaryLink = i.primary_url
    ? h('a', { href: i.primary_url }, i.primary_name || short(i.primary))
    : (i.primary_name || short(i.primary));
  const promote = h('button', {
    onclick: async () => {
      if (!confirm('Make this node the primary? Use this if the current primary is gone for good. The old primary will step down if it returns.')) return;
      try { await api('POST', '/api/promote'); toast('Promoted'); boot(); } catch (e) { toast(e.message); }
    },
  }, 'Promote to primary');
  const leave = h('button', {
    class: 'danger',
    onclick: async () => {
      if (!confirm('Remove this node from the network? It goes back to waiting for adoption. Remove it from the roster on the primary as well.')) return;
      try { await api('POST', '/api/leave'); boot(); } catch (e) { toast(e.message); }
    },
  }, 'Leave network');
  setMain(
    h('div', { class: 'panel' },
      h('h3', {}, i.name, h('span', { class: 'badge' }, 'member')),
      h('p', {}, 'The network is managed on the primary: ', primaryLink, '.'),
      h('dl', { class: 'kv' },
        h('dt', {}, 'Network'), h('dd', {}, i.network),
        h('dt', {}, 'Config version'), h('dd', {}, String(rep.applied_version || '-'), rep.failed_version ? h('span', { class: 'badge bad' }, `v${rep.failed_version} failed`) : null),
        h('dt', {}, 'Last contact'), h('dd', {}, fmtAgo(i.last_contact)),
        h('dt', {}, 'Uptime'), h('dd', {}, fmtUptime(st.uptime)),
        h('dt', {}, 'Wired'), h('dd', {}, (st.wired || []).join(', ') || 'no'),
        h('dt', {}, 'Mesh neighbours'), h('dd', {}, String((st.neighbors || []).length)),
        h('dt', {}, 'Clients'), h('dd', {}, String((st.clients || []).length)),
        h('dt', {}, 'Node ID'), h('dd', { class: 'small' }, i.node)),
      rep.apply_error ? h('p', { class: 'error' }, 'Apply error: ' + rep.apply_error) : null,
      (rep.warnings || []).map((w) => h('p', { class: 'notice small' }, w)),
      h('div', { class: 'btns' }, promote, leave)),
    h('div', { class: 'panel' }, h('h3', {}, 'Heard on the network'),
      h('pre', { class: 'small' }, (i.heard || []).join('\n') || 'nothing yet')));
  state.timer = setTimeout(boot, 10000);
}

// ------------------------------------------------------------------ primary

async function showPrimary() {
  try {
    state.view = await api('GET', '/api/view');
  } catch (e) {
    if (e.status === 401) return loginForm(boot);
    setMain(h('p', { class: 'error' }, e.message));
    return;
  }
  $('#nav').hidden = false;
  for (const b of document.querySelectorAll('#nav .tab')) {
    b.classList.toggle('active', b.dataset.tab === state.tab);
    b.onclick = () => { state.tab = b.dataset.tab; state.dirty = false; renderPrimary(); };
  }
  renderPrimary();
  clearInterval(state.timer);
  state.timer = setInterval(refresh, 5000);
}

async function refresh() {
  // Never clobber a form the admin is editing.
  if (state.dirty || state.tab !== 'nodes') return;
  try {
    state.view = await api('GET', '/api/view');
    renderPrimary();
  } catch (e) {
    if (e.status === 401 || e.status === 409) boot();
  }
}

function adoptControls() {
  const v = state.view;
  if (v.adopt_left > 0) {
    return [
      h('span', { class: 'badge accent' }, `Adding nodes · ${Math.floor(v.adopt_left / 60)}:${String(v.adopt_left % 60).padStart(2, '0')}`),
      h('button', { onclick: async () => { await api('POST', '/api/adopt', { seconds: 0 }); refreshNow(); } }, 'Stop'),
    ];
  }
  return [h('button', {
    class: 'primary',
    onclick: async () => { await api('POST', '/api/adopt', { seconds: 300 }); toast('Power on new nodes now. They join automatically for 5 minutes.'); refreshNow(); },
  }, 'Add node')];
}

async function refreshNow() {
  state.view = await api('GET', '/api/view');
  renderPrimary();
}

function renderPrimary() {
  for (const b of document.querySelectorAll('#nav .tab')) b.classList.toggle('active', b.dataset.tab === state.tab);
  $('#actions').replaceChildren(...adoptControls(), logoutButton());
  const v = state.view;
  $('#title').textContent = `Trellis · ${v.cluster.name}`;
  const banner = v.staging ? h('p', { class: 'notice' }, 'Backhaul change in progress: members switch first, then this node.') : null;
  const tabs = { nodes: nodesTab, wifi: wifiTab, settings: settingsTab, account: accountTab };
  setMain(banner, tabs[state.tab]());
}

function nodeCard(n) {
  const v = state.view;
  const rep = n.report || {};
  const st = rep.status || {};
  const badges = [];
  if (n.primary) badges.push(h('span', { class: 'badge accent' }, 'primary'));
  badges.push(n.online ? h('span', { class: 'badge ok' }, 'online') : h('span', { class: 'badge bad' }, 'offline'));
  if (rep.applied_version && rep.applied_version < v.cluster.version && n.online) badges.push(h('span', { class: 'badge warn' }, `v${rep.applied_version}`));
  if (rep.failed_version) badges.push(h('span', { class: 'badge bad' }, `v${rep.failed_version} failed`));
  if (rep.verifying) badges.push(h('span', { class: 'badge warn' }, 'verifying'));

  const nb = (n.neighbors || []).map((x) =>
    h('div', { class: 'small' },
      h('span', { class: 'bar', style: `width:${Math.max(4, Math.round((x.tq || 0) / 255 * 60))}px` }), ' ',
      x.name || x.mac, x.tq ? ` · ${Math.round(x.tq / 255 * 100)}%` : ''));
  const ifaces = (st.ifaces || []).filter((i) => i.channel).map((i) => `${i.ifname}: ch ${i.channel}/${i.width}`);
  const clients = st.clients || [];
  const uplink = (st.wired || []).length ? `wired (${st.wired.join(', ')})` : 'mesh only';

  const actions = [
    h('button', { onclick: () => editNode(n) }, 'Edit'),
    h('button', {
      onclick: async () => {
        if (!confirm(`Reboot ${n.name}?`)) return;
        try { await api('POST', `/api/nodes/${n.id}/reboot`); toast('Reboot requested'); } catch (e) { toast(e.message); }
      },
    }, 'Reboot'),
  ];
  if (!n.self) {
    actions.push(h('button', {
      class: 'danger',
      onclick: async () => {
        if (!confirm(`Remove ${n.name} from the network? It will reset itself and wait to be adopted again.`)) return;
        try { await api('DELETE', `/api/nodes/${n.id}`); toast('Removed'); refreshNow(); } catch (e) { toast(e.message); }
      },
    }, 'Remove'));
  }
  return h('div', { class: 'panel' },
    h('h3', {}, n.name, ...badges),
    h('dl', { class: 'kv' },
      h('dt', {}, 'Address'), h('dd', {}, (st.ipv4 || []).join(', ') || '-'),
      h('dt', {}, 'Uplink'), h('dd', {}, uplink),
      h('dt', {}, 'Uptime'), h('dd', {}, fmtUptime(st.uptime) || '-'),
      h('dt', {}, 'Load'), h('dd', {}, st.load ? st.load.map((x) => x.toFixed(2)).join(' ') : '-'),
      h('dt', {}, 'Clients'), h('dd', {}, String(clients.length)),
      h('dt', {}, 'Backhaul'), h('dd', {}, rep.backhaul_radio ? `${rep.backhaul_radio}${rep.shared_radio ? ' (shared with clients)' : ''}` : '-'),
      h('dt', {}, 'Radios'), h('dd', { class: 'small' }, ifaces.join(' · ') || '-'),
      h('dt', {}, 'Mesh links'), h('dd', {}, nb.length ? nb : h('span', { class: 'muted' }, 'none')),
      h('dt', {}, 'Last report'), h('dd', {}, n.self ? 'this node' : fmtAgo(n.last_seen)),
      h('dt', {}, 'Release'), h('dd', { class: 'small' }, st.release || '-'),
      h('dt', {}, 'Node ID'), h('dd', { class: 'small' }, (n.id.match(/.{1,4}/g) || []).join(' '))),
    rep.apply_error ? h('p', { class: 'error small' }, rep.apply_error) : null,
    (rep.warnings || []).map((w) => h('p', { class: 'notice small' }, w)),
    h('div', { class: 'btns' }, actions));
}

function nodesTab() {
  const v = state.view;
  const pending = (v.pending || []).map((p) => h('div', { class: 'panel' },
    h('h3', {}, p.name, h('span', { class: 'badge warn' }, 'wants to join')),
    h('p', { class: 'small muted' }, `Node ${short(p.id)} from ${p.addr}, ${fmtAgo(p.at)}`),
    h('div', { class: 'btns' },
      h('button', { class: 'primary', onclick: async () => { try { await api('POST', `/api/pending/${p.id}/approve`); toast('Approved'); refreshNow(); } catch (e) { toast(e.message); } } }, 'Approve'),
      h('button', { onclick: async () => { await api('DELETE', `/api/pending/${p.id}`); refreshNow(); } }, 'Dismiss'))));
  return h('div', {},
    pending.length ? h('h2', {}, 'Waiting for approval') : null, pending,
    h('h2', {}, `Nodes (${v.nodes.length})`, h('span', { class: 'muted small' }, ` · config v${v.cluster.version}`)),
    h('div', { class: 'grid' }, v.nodes.map(nodeCard)));
}

function editNode(n) {
  state.dirty = true;
  const name = h('input', { type: 'text', value: n.name, maxlength: 32 });
  const c2 = h('input', { type: 'text', value: n.channel_2g || '', placeholder: 'network default' });
  const c5 = h('input', { type: 'text', value: n.channel_5g || '', placeholder: 'network default' });
  const bh = h('input', { type: 'text', value: n.backhaul_radio || '', placeholder: 'automatic' });
  const err = h('p', { class: 'error' });
  setMain(h('div', { class: 'panel narrow' },
    h('h3', {}, `Edit ${n.name}`),
    h('label', {}, 'Name (also the hostname)'), name,
    h('div', { class: 'row' }, h('div', {}, h('label', {}, '2.4 GHz channel'), c2), h('div', {}, h('label', {}, '5 GHz channel'), c5)),
    h('p', { class: 'muted small' }, 'A number or "auto". Blank uses the network default. Give neighbouring nodes different channels.'),
    h('label', {}, 'Backhaul radio override'), bh,
    h('p', { class: 'muted small' }, 'Leave blank. Only set this (e.g. radio2) if automatic selection picked the wrong radio.'),
    err,
    h('div', { class: 'btns' },
      h('button', {
        class: 'primary',
        onclick: async () => {
          try {
            await api('PUT', `/api/nodes/${n.id}`, { name: name.value.trim(), channel_2g: c2.value.trim(), channel_5g: c5.value.trim(), backhaul_radio: bh.value.trim() });
            state.dirty = false; toast('Saved'); refreshNow();
          } catch (e) { err.textContent = e.message; }
        },
      }, 'Save'),
      h('button', { onclick: () => { state.dirty = false; renderPrimary(); } }, 'Cancel'))));
}

// ------------------------------------------------------------------ wifi

function wifiTab() {
  const v = state.view;
  const list = v.cluster.ssids.map((s) => ({ ...s, bands: [...s.bands] }));
  const box = h('div', {});
  const err = h('p', { class: 'error' });

  function row(s, idx) {
    const mark = () => { state.dirty = true; };
    const name = h('input', { type: 'text', value: s.name, maxlength: 32, oninput: (e) => { s.name = e.target.value; mark(); } });
    const sec = h('select', { onchange: (e) => { s.security = e.target.value; mark(); draw(); } },
      ...[['wpa2-wpa3', 'WPA2/WPA3'], ['wpa3', 'WPA3 only'], ['wpa2', 'WPA2 only'], ['open', 'Open (no password)']]
        .map(([val, label]) => h('option', { value: val, selected: s.security === val }, label)));
    const key = h('input', { type: 'password', value: s.key || '', maxlength: 64, disabled: s.security === 'open', oninput: (e) => { s.key = e.target.value; mark(); } });
    const show = h('button', { type: 'button', onclick: () => { key.type = key.type === 'password' ? 'text' : 'password'; } }, 'Show');
    const band = (b, label) => h('label', { class: 'inline' }, h('input', {
      type: 'checkbox', checked: s.bands.includes(b),
      onchange: (e) => { s.bands = e.target.checked ? [...new Set([...s.bands, b])] : s.bands.filter((x) => x !== b); mark(); },
    }), label);
    const flag = (k, label) => h('label', { class: 'inline' }, h('input', {
      type: 'checkbox', checked: !!s[k], onchange: (e) => { s[k] = e.target.checked; mark(); },
    }), label);
    const vlan = h('input', { type: 'number', min: 0, max: 4094, value: s.vlan || 0, oninput: (e) => { s.vlan = parseInt(e.target.value || '0', 10); mark(); } });
    return h('div', { class: 'ssid' },
      h('div', { class: 'row' }, h('div', {}, h('label', {}, 'Name'), name), h('div', {}, h('label', {}, 'Security'), sec)),
      h('label', {}, 'Password'), h('div', { class: 'row' }, key, h('div', { style: 'flex:0 0 auto' }, show)),
      h('div', { class: 'row' },
        h('div', {}, h('label', {}, 'Bands'), band('2g', '2.4 GHz'), band('5g', '5 GHz')),
        h('div', {}, h('label', {}, 'VLAN (0 = untagged LAN)'), vlan)),
      h('div', {}, flag('hidden', 'Hidden'), flag('isolate', 'Isolate clients'), flag('disabled', 'Disabled')),
      h('div', { class: 'btns' }, h('button', { class: 'danger', onclick: () => { list.splice(idx, 1); mark(); draw(); } }, 'Delete')));
  }
  function draw() { box.replaceChildren(...list.map(row)); }
  draw();
  return h('div', {},
    h('h2', {}, 'Wi-Fi networks'),
    h('p', { class: 'muted small' }, 'Every node broadcasts these. Tagged VLANs are carried over the mesh and on every Ethernet port.'),
    box, err,
    h('div', { class: 'btns' },
      h('button', {
        disabled: list.length >= 4,
        onclick: () => { list.push({ id: '', name: '', security: 'wpa2-wpa3', key: '', bands: ['2g', '5g'], vlan: 0 }); state.dirty = true; draw(); },
      }, 'Add network'),
      h('button', {
        class: 'primary',
        onclick: async () => {
          err.textContent = '';
          try { await api('PUT', '/api/ssids', list); state.dirty = false; toast('Saved; nodes are applying it'); refreshNow(); } catch (e) { err.textContent = e.message; }
        },
      }, 'Save'),
      h('button', { onclick: () => { state.dirty = false; renderPrimary(); } }, 'Discard changes')));
}

// ------------------------------------------------------------------ settings

function settingsTab() {
  const c = state.view.cluster;
  const mark = () => { state.dirty = true; };
  const inp = (val, attrs) => h('input', { type: 'text', value: val, oninput: mark, ...attrs });
  const sel = (val, opts) => h('select', { onchange: mark }, ...opts.map((o) => h('option', { value: o, selected: String(val) === String(o) }, o)));
  const f = {
    name: inp(c.name, { maxlength: 32 }),
    country: inp(c.country, { maxlength: 2 }),
    roaming: h('input', { type: 'checkbox', checked: c.roaming, onchange: mark }),
    ch2: inp(c.radios.channel_2g), w2: sel(c.radios.width_2g, [20, 40]),
    ch5: inp(c.radios.channel_5g), w5: sel(c.radios.width_5g, [20, 40, 80, 160]),
    bch: inp(String(c.backhaul.channel)), bw: sel(c.backhaul.width, [20, 40, 80, 160]),
    rotate: h('input', { type: 'checkbox', onchange: mark }),
    keys: h('textarea', { oninput: mark }, (c.ssh_keys || []).join('\n')),
  };
  const err = h('p', { class: 'error' });
  return h('div', {},
    h('div', { class: 'panel' },
      h('h3', {}, 'Network'),
      h('div', { class: 'row' }, h('div', {}, h('label', {}, 'Name'), f.name), h('div', {}, h('label', {}, 'Country code'), f.country)),
      h('label', { class: 'inline' }, f.roaming, 'Fast roaming (802.11r/k/v)'),
      h('p', { class: 'muted small' }, 'Turn off only if an old client refuses to connect.')),
    h('div', { class: 'panel' },
      h('h3', {}, 'Client radios (defaults; nodes can override)'),
      h('div', { class: 'row' },
        h('div', {}, h('label', {}, '2.4 GHz channel'), f.ch2), h('div', {}, h('label', {}, '2.4 GHz width'), f.w2),
        h('div', {}, h('label', {}, '5 GHz channel'), f.ch5), h('div', {}, h('label', {}, '5 GHz width'), f.w5))),
    h('div', { class: 'panel' },
      h('h3', {}, 'Mesh backhaul'),
      h('p', { class: 'muted small' }, 'All nodes must share this channel. Changing it is staged (members first, primary last) but still causes a short outage for mesh-only nodes. Prefer channels 149 to 165 in the US: no radar detection, full power.'),
      h('div', { class: 'row' }, h('div', {}, h('label', {}, 'Channel'), f.bch), h('div', {}, h('label', {}, 'Width'), f.bw)),
      h('label', { class: 'inline' }, f.rotate, 'Generate a new mesh key'),
      h('p', { class: 'muted small' }, `Mesh ID ${c.backhaul.mesh_id}`)),
    h('div', { class: 'panel' },
      h('h3', {}, 'SSH access'),
      h('p', { class: 'muted small' }, 'Password login is disabled on all nodes. Paste OpenSSH public keys, one per line, to allow root login.'),
      f.keys),
    err,
    h('div', { class: 'btns' },
      h('button', {
        class: 'primary',
        onclick: async () => {
          err.textContent = '';
          const body = {
            name: f.name.value, country: f.country.value, roaming: f.roaming.checked,
            radios: { channel_2g: f.ch2.value.trim(), channel_5g: f.ch5.value.trim(), width_2g: +f.w2.value, width_5g: +f.w5.value },
            backhaul: { channel: parseInt(f.bch.value, 10), width: +f.bw.value, rotate_key: f.rotate.checked },
            ssh_keys: f.keys.value.split('\n'),
          };
          try { await api('PUT', '/api/settings', body); state.dirty = false; toast('Saved'); refreshNow(); } catch (e) { err.textContent = e.message; }
        },
      }, 'Save'),
      h('button', { onclick: () => { state.dirty = false; renderPrimary(); } }, 'Discard changes')));
}

// ------------------------------------------------------------------ account

function accountTab() {
  const cur = h('input', { type: 'password', autocomplete: 'current-password' });
  const n1 = h('input', { type: 'password', autocomplete: 'new-password', minlength: 10 });
  const n2 = h('input', { type: 'password', autocomplete: 'new-password', minlength: 10 });
  const err = h('p', { class: 'error' });
  return h('div', { class: 'panel narrow' },
    h('h3', {}, 'Change admin password'),
    h('p', { class: 'muted small' }, 'The password is replicated to every node so any of them can be promoted.'),
    h('label', {}, 'Current password'), cur,
    h('label', {}, 'New password'), n1,
    h('label', {}, 'Repeat'), n2, err,
    h('div', { class: 'btns' }, h('button', {
      class: 'primary',
      onclick: async () => {
        err.textContent = '';
        if (n1.value !== n2.value) { err.textContent = 'Passwords do not match.'; return; }
        try { await api('POST', '/api/password', { current: cur.value, new: n1.value }); toast('Password changed'); cur.value = n1.value = n2.value = ''; } catch (e) { err.textContent = e.message; }
      },
    }, 'Change password')));
}

boot();
