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
  for (const kid of kids.flat(Infinity)) {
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

// Download a diagnostic bundle. Collecting from every node takes a while,
// so the button says so; the page re-renders during that time and reads
// state.diag to keep showing it.
async function downloadDiag(target, rerender) {
  if (state.diag) return;
  state.diag = target;
  rerender();
  try {
    const q = target === 'self' ? '' : `?node=${encodeURIComponent(target)}`;
    const res = await fetch('/api/diag' + q, { credentials: 'same-origin', cache: 'no-store' });
    if (!res.ok) {
      let msg = res.statusText;
      try { msg = (await res.json()).error || msg; } catch (_) { /* not JSON */ }
      throw new Error(msg);
    }
    const blob = await res.blob();
    const m = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') || '');
    const a = h('a', { href: URL.createObjectURL(blob), download: m ? m[1] : 'trellis-diag.tar.gz' });
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 60000);
    toast(`Saved ${a.download}`);
  } catch (e) {
    toast('Diagnostics: ' + e.message);
  } finally {
    state.diag = null;
    rerender();
  }
}

function diagButton(target, label, rerender) {
  const busy = state.diag === target;
  return h('button', {
    disabled: !!state.diag,
    title: 'A .tar.gz of logs, system and network state and configuration, with passwords and keys removed',
    onclick: () => downloadDiag(target, rerender),
  }, busy ? 'Collecting…' : label);
}

const state = {
  info: null, view: null, tab: 'overview', timer: null, dirty: false, tick: 0,
  clients: null, events: null, selNode: null,
  clientSort: { key: 'node', dir: 1 }, clientFilter: '',
  graph: { node: '', range: '1h' }, metrics: {},
  clientKind: 'all', firmware: null, upload: null,
  diag: null, // node ID, 'all' or 'self' while a bundle is being collected
  fwPlan: null, // { when: 'now'|'later', at: 'YYYY-MM-DDTHH:MM' } on the firmware tab
  wifi: null, radioOpen: {}, radioFocus: '', // radios tab
  routing: null, // radios tab: mesh routing view
  history: null, histOpen: {}, // settings: configuration history
  alerts: null, alertEdit: null, // alerts tab
  clientMac: '', clientDetail: null, // client detail panel
};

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

const memberHistory = h('div', {});
async function loadMemberHistory(peers) {
  const names = {};
  for (const p of peers || []) names[p.mac] = p.name;
  try {
    const m = await api('GET', '/api/metrics?range=1h');
    memberHistory.replaceChildren(chartsFor(m, names));
  } catch (e) { memberHistory.replaceChildren(h('p', { class: 'muted' }, e.message)); }
}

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
      h('div', { class: 'btns' }, promote, leave, diagButton('self', 'Download logs', showMember))),
    h('div', { class: 'panel' }, h('h3', {}, 'Heard on the network'),
      h('pre', { class: 'small' }, (i.heard || []).join('\n') || 'nothing yet')),
    h('h2', {}, 'History'), memberHistory);
  loadMemberHistory(i.mesh_peers);
  state.timer = setTimeout(boot, 30000);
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
    b.onclick = () => openTab(b.dataset.tab);
  }
  openTab(state.tab);
  clearInterval(state.timer);
  state.timer = setInterval(refresh, 5000);
}

async function refresh() {
  // Never clobber a form the admin is editing.
  if (state.dirty) return;
  state.tick++;
  const t = state.tab;
  if (!['overview', 'nodes', 'clients', 'radio', 'graphs', 'events', 'firmware'].includes(t)) return;
  if (t === 'firmware' && state.upload) return; // keep the upload form steady
  if (t === 'graphs' && state.tick % 6) return; // history moves slowly: every 30 s
  try {
    state.view = await api('GET', '/api/view');
    if (t === 'clients') { state.clients = await api('GET', '/api/clients'); await Promise.all([loadClientDetail(), loadDevices()]); }
    if (t === 'events' || t === 'overview') state.events = (await api('GET', '/api/events')).events;
    if (t === 'radio' || (t === 'overview' && state.tick % 3 === 0)) await loadWifi();
    if (t === 'graphs') await loadMetrics();
    if (t === 'firmware') state.firmware = await api('GET', '/api/firmware');
    if (!state.dirty && state.tab === t) renderPrimary();
  } catch (e) {
    if (e.status === 401 || e.status === 409) boot();
    else if (t === 'firmware' && selfUpgrading()) awaitReturn();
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
  const tabs = {
    overview: overviewTab, nodes: nodesTab, clients: clientsTab, radio: radioTab, graphs: graphsTab, events: eventsTab, alerts: alertsTab,
    wifi: wifiTab, settings: settingsTab, snmp: snmpTab, firmware: firmwareTab, account: accountTab, tools: toolsTab,
  };
  setMain(banner, (tabs[state.tab] || overviewTab)());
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
      h('span', { class: 'bar', style: `width:${Math.max(4, Math.round(linkScore(x) * 60))}px;background:${linkColor(x)}` }), ' ',
      x.name || x.mac, linkQualText(x) ? ` · ${linkQualText(x)}` : '',
      x.unused ? h('span', { class: 'muted', title: 'None of this node\'s routes go through this neighbour' }, ' · no route') : null,
      h('div', { class: 'muted' }, [x.signal ? `${x.signal} dBm` : '', linkRateText(x)].filter(Boolean).join(' · '))));
  const ifaces = (st.ifaces || []).filter((i) => i.channel).map((i) => `${i.ifname}: ch ${i.channel}/${i.width}`);
  const clients = liveClients(st.clients);
  const uplink = (st.wired || []).length ? `wired (${st.wired.join(', ')})` : 'mesh only';

  const actions = [
    h('button', { onclick: () => editNode(n) }, 'Edit'),
    h('button', { onclick: () => { state.graph.node = n.id; openTab('graphs'); } }, 'Graphs'),
    diagButton(n.id, 'Download logs', renderPrimary),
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
      h('dt', {}, 'CPU'), h('dd', {}, st.cpu_pct !== undefined ? `${Math.round(st.cpu_pct)}%` : '-',
        st.load ? h('span', { class: 'muted small' }, ` · load ${st.load.map((x) => x.toFixed(2)).join(' ')}`) : null),
      h('dt', {}, 'Memory'), h('dd', {}, st.mem_total ? `${Math.round((st.mem_total - st.mem_avail) / st.mem_total * 100)}% of ${fmtBytes(st.mem_total)}` : '-'),
      h('dt', {}, 'Clients'), h('dd', {}, String(clients.length), clients.length ? h('span', { class: 'muted small' }, ' · ' + bandSplit(clients)) : null),
      h('dt', {}, 'Backhaul'), h('dd', {}, rep.backhaul_radio ? `${rep.backhaul_radio}${rep.shared_radio ? ' (shared with clients)' : ''}` : '-'),
      h('dt', {}, 'Radios'), h('dd', { class: 'small' }, ifaces.join(' · ') || '-'),
      h('dt', {}, 'Mesh links'), h('dd', {}, nb.length ? nb : h('span', { class: 'muted' }, 'none')),
      h('dt', {}, 'Last report'), h('dd', {}, n.self ? 'this node' : fmtAgo(n.last_seen)),
      h('dt', {}, 'Firmware'), h('dd', { class: 'small' }, rep.firmware || '-', st.release ? h('span', { class: 'muted' }, ` · ${st.release}`) : null),
      rep.slots ? [h('dt', {}, 'Slots'), h('dd', {}, slotsView(n, rep.slots))] : null,
      h('dt', {}, 'Node ID'), h('dd', { class: 'small' }, (n.id.match(/.{1,4}/g) || []).join(' '))),
    rep.apply_error ? h('p', { class: 'error small' }, rep.apply_error) : null,
    (rep.warnings || []).map((w) => h('p', { class: 'notice small' }, w)),
    h('div', { class: 'btns' }, actions));
}

// Dual-boot firmware slots: what each holds, which runs, which boots next,
// and a way to boot the other one.
function slotsView(n, si) {
  const rows = (si.slots || []).map((s) => {
    const tags = [];
    if (s.active) tags.push(h('span', { class: 'badge ok' }, 'running'));
    if (s.next && !s.active) tags.push(h('span', { class: 'badge warn' }, 'boots next'));
    if (s.trial) tags.push(h('span', { class: 'badge warn' }, s.active ? 'on trial' : 'trial'));
    if (s.failed) tags.push(h('span', { class: 'badge bad' }, 'did not come up'));
    let btn = null;
    if (!s.active && n.online) {
      btn = h('button', {
        class: 'small',
        onclick: async () => {
          const known = !!s.version;
          const what = known ? `Trellis ${s.version}` : 'firmware Trellis does not recognise (possibly the original Linksys firmware, which takes the node out of the mesh)';
          if (!confirm(`Reboot ${n.name} into slot ${s.n} (${what})? It is offline for about two minutes.` +
            (known ? ' If that firmware cannot rejoin, the node comes back to this slot by itself.' : ''))) return;
          try {
            await api('POST', `/api/nodes/${n.id}/slot`, { slot: s.n, force: !known });
            toast(`${n.name} is rebooting into slot ${s.n}`);
          } catch (e) { toast(e.message); }
        },
      }, `Boot slot ${s.n}`);
    }
    return h('div', { class: 'small' }, `Slot ${s.n}: `, s.version || h('span', { class: 'muted' }, 'unknown'), ' ', ...tags, btn ? ' ' : null, btn);
  });
  const notes = [];
  if (si.trial && (si.slots || []).some((s) => s.active && s.trial)) {
    notes.push(h('div', { class: 'small muted' }, 'New firmware on probation: it stays once the node rejoins, otherwise the node goes back to the other slot.'));
  }
  if (!si.recovery) notes.push(h('div', { class: 'small notice' }, 'Automatic recovery is off in the bootloader: a firmware that cannot boot will not fall back by itself.'));
  return [...rows, ...notes];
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
    h('div', { class: 'heading' },
      h('h2', {}, `Nodes (${v.nodes.length})`, h('span', { class: 'muted small' }, ` · config v${v.cluster.version}`)),
      diagButton('all', 'Download logs from all nodes', renderPrimary)),
    h('div', { class: 'grid' }, v.nodes.map(nodeCard)),
    meshSpeedPanel());
}

// ------------------------------------------------------------------ speed tests

async function loadSpeed() {
  try { state.speed = (await api('GET', '/api/speedtest')).results; } catch (e) { state.speed = null; }
}

const mbps = (v) => (v >= 100 ? Math.round(v) : v.toFixed(1));

// Node-to-node throughput and latency over the mesh, one pair at a time.
function meshSpeedPanel() {
  const v = state.view;
  const sp = state.speedRun || {};
  const primary = v.nodes.find((n) => n.primary) || v.nodes[0];
  const sel = (key, def) => h('select', { onchange: (e) => { state.speedPick = { ...(state.speedPick || {}), [key]: e.target.value }; } },
    v.nodes.map((n) => h('option', { value: n.id, selected: ((state.speedPick || {})[key] || def) === n.id }, n.name)));
  const others = v.nodes.filter((n) => n.id !== primary.id && n.online);
  const from = sel('from', (others[0] || primary).id), to = sel('to', primary.id);
  const run = async (pairs) => {
    state.speedRun = { busy: true, left: pairs.length };
    renderPrimary();
    for (const [f, t] of pairs) {
      try { await api('POST', '/api/speedtest', { from: f, to: t }); } catch (e) { toast(e.message); }
      state.speedRun.left--;
      await loadSpeed();
      renderPrimary();
    }
    state.speedRun = {};
    renderPrimary();
  };
  const rows = (state.speed || []).map((r) => h('tr', {},
    h('td', { class: 'small muted nowrap' }, new Date(r.at).toLocaleString([], { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' })),
    h('td', {}, `${r.from_name} → ${r.to_name}`, r.path ? h('div', { class: 'small muted' }, r.path) : null),
    r.error ? h('td', { class: 'error small', colspan: 3 }, r.error) : [
      h('td', { class: 'nowrap' }, `${mbps(r.down_mbps)} / ${mbps(r.up_mbps)}`),
      h('td', { class: 'nowrap' }, `${r.idle_ms.toFixed(1)} ms`),
      h('td', { class: 'nowrap' }, `${r.down_ms.toFixed(1)} / ${r.up_ms.toFixed(1)} ms`)]));
  return h('div', { class: 'panel' },
    h('h3', {}, 'Mesh speed'),
    h('p', { class: 'muted small' }, 'Measures the path between two nodes: the first pulls from and pushes to the second for 8 seconds each way while timing small requests. ' +
      'Wi-Fi clients on a node share what its path to the wired node can carry. One test at a time; it briefly loads the mesh.'),
    h('div', { class: 'toolbar' }, from, h('span', {}, '→'), to,
      h('button', {
        class: 'primary', disabled: sp.busy,
        onclick: () => {
          const p = state.speedPick || {};
          run([[p.from || from.value, p.to || to.value]]);
        },
      }, 'Test'),
      h('button', { disabled: sp.busy || !others.length, onclick: () => run(others.map((n) => [n.id, primary.id])) }, `Test every node to ${primary.name}`),
      sp.busy ? h('span', { class: 'muted small' }, `Testing… ${sp.left} left, about 20 s each`) : null),
    rows.length ? h('div', { class: 'scroll' }, h('table', { class: 'data' },
      h('thead', {}, h('tr', {}, h('th', {}, 'When'), h('th', {}, 'Path'), h('th', {}, 'Mbit/s down / up'), h('th', {}, 'Idle'), h('th', {}, 'Busy down / up'))),
      h('tbody', {}, rows)))
      : h('p', { class: 'muted small' }, 'No tests yet.'));
}

// Test this device's Wi-Fi: the primary works out which node it is on and
// hands out a pass; the test runs in a new tab against that node directly.
async function testThisDevice() {
  let d;
  try { d = await api('POST', '/api/speedtest/device'); } catch (e) { toast(e.message); return; }
  state.deviceSpeed = d;
  renderPrimary();
}

function deviceSpeedPanel() {
  const d = state.deviceSpeed;
  if (!d) return null;
  const link = (n) => `http://${n.ip}${d.port && d.port !== 80 ? `:${d.port}` : ''}/speedtest?k=${encodeURIComponent(n.token)}&n=${encodeURIComponent(n.name)}`;
  const on = d.nodes.find((n) => n.id === d.node);
  let where;
  if (on && !d.wired) where = `This device is on ${on.name}${d.band ? ` (${bandName(d.band)}${d.signal ? `, ${d.signal} dBm` : ''})` : ''}.`;
  else if (d.wired) where = 'This device is wired, so there is no Wi-Fi link to test. You can still test against a node.';
  else where = 'Could not tell which node this device is on (it may not have sent any traffic Trellis has seen yet). Pick the nearest one.';
  return h('div', { class: 'panel' },
    h('h3', {}, 'Test this device'),
    h('p', {}, where),
    d.mesh ? h('p', { class: 'small muted' }, `For comparison, the last mesh test from that node: ${mbps(d.mesh.down_mbps)} / ${mbps(d.mesh.up_mbps)} Mbit/s (${d.mesh.from_name} → ${d.mesh.to_name}).`) : null,
    h('div', { class: 'btns' }, d.nodes.map((n) => h('a', { class: 'button' + (n.id === d.node ? ' primary' : ''), href: link(n), target: '_blank', rel: 'noopener' }, `Test with ${n.name}`))),
    h('p', { class: 'muted small' }, 'Opens in a new tab, served over plain HTTP by the node itself so nothing but the Wi-Fi link is measured. The pass in the link lasts 15 minutes.'),
    h('div', { class: 'btns' }, h('button', { onclick: () => { state.deviceSpeed = null; renderPrimary(); } }, 'Close')));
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
    // 802.11r needs a password and the network-wide roaming switch.
    const ftOff = s.security === 'open' || !v.cluster.roaming;
    const fast = h('label', {
      class: 'inline',
      title: ftOff ? (s.security === 'open' ? 'Fast roaming needs a password.' : 'Turn on roaming in Settings first.')
        : 'Phones and laptops move between nodes in tens of milliseconds instead of hundreds. Some older devices mishandle it; turn it off here if one keeps dropping.',
    }, h('input', {
      type: 'checkbox', disabled: ftOff, checked: !ftOff && !s.no_fast_roaming,
      onchange: (e) => { s.no_fast_roaming = !e.target.checked; mark(); },
    }), 'Fast roaming (802.11r)');
    return h('div', { class: 'ssid' },
      h('div', { class: 'row' }, h('div', {}, h('label', {}, 'Name'), name), h('div', {}, h('label', {}, 'Security'), sec)),
      h('label', {}, 'Password'), h('div', { class: 'row' }, key, h('div', { style: 'flex:0 0 auto' }, show)),
      h('div', { class: 'row' },
        h('div', {}, h('label', {}, 'Bands'), band('2g', '2.4 GHz'), band('5g', '5 GHz')),
        h('div', {}, h('label', {}, 'VLAN (0 = untagged LAN)'), vlan)),
      h('div', {}, flag('hidden', 'Hidden'), flag('isolate', 'Isolate clients'), flag('disabled', 'Disabled'), fast),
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

// 802.11b compatibility choices for the 2.4 GHz radios ('' is the default).
const LEGACY_2G = [['', 'On: 5.5 and 11 Mbps (default)'], ['full', 'On: all rates, beacons at 1 Mbps'], ['off', 'Off: OFDM only']];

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
    b11: h('select', { onchange: mark }, ...LEGACY_2G.map(([v, label]) => h('option', { value: v, selected: (c.radios.legacy_2g || '') === v }, label))),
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
        h('div', {}, h('label', {}, '5 GHz channel'), f.ch5), h('div', {}, h('label', {}, '5 GHz width'), f.w5)),
      h('div', { class: 'row' }, h('div', {}, h('label', {}, '802.11b compatibility (2.4 GHz)'), f.b11)),
      h('p', { class: 'muted small' }, 'Some devices only listen for 802.11b beacons and cannot see the network without them: pet trackers that detect home by Wi-Fi (Tractive, for one) and some older IoT gadgets. ' +
        '5.5 and 11 Mbps makes the network visible to them at little cost. 1 Mbps reaches a little farther, but every beacon then takes about six times the airtime. Off is OpenWrt\'s default: OFDM rates only.')),
    h('div', { class: 'panel' },
      h('h3', {}, 'Mesh backhaul'),
      h('p', { class: 'muted small' }, 'All nodes must share this channel. Changing it is staged (members first, primary last) but still causes a short outage for mesh-only nodes. Prefer channels 149 to 165 in the US: no radar detection, full power.'),
      h('div', { class: 'row' }, h('div', {}, h('label', {}, 'Channel'), f.bch), h('div', {}, h('label', {}, 'Width'), f.bw)),
      h('label', { class: 'inline' }, f.rotate, 'Generate a new mesh key'),
      h('p', { class: 'muted small' }, `Mesh ID ${c.backhaul.mesh_id} · routing ${c.backhaul.routing === 'batman_v' ? 'BATMAN_V' : 'BATMAN_IV'} (change it on the Radios tab)`)),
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
            radios: { channel_2g: f.ch2.value.trim(), channel_5g: f.ch5.value.trim(), width_2g: +f.w2.value, width_5g: +f.w5.value, legacy_2g: f.b11.value },
            backhaul: { channel: parseInt(f.bch.value, 10), width: +f.bw.value, rotate_key: f.rotate.checked },
            ssh_keys: f.keys.value.split('\n'),
          };
          try { await api('PUT', '/api/settings', body); state.dirty = false; toast('Saved'); refreshNow(); } catch (e) { err.textContent = e.message; }
        },
      }, 'Save'),
      h('button', { onclick: () => { state.dirty = false; renderPrimary(); } }, 'Discard changes')),
    historyPanel());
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


// ------------------------------------------------------------------ tools

// Troubleshooting tools, run on any node. The form keeps its values in
// state.toolForm; while a run is going only the output area is redrawn, so
// typing in the form is never interrupted.
const TOOLS = [
  ['ping', 'Ping'], ['trace', 'Trace'], ['dns', 'DNS lookup'], ['port', 'Port check'],
  ['mesh_ping', 'Mesh ping'], ['mesh_trace', 'Mesh trace'], ['locate', 'Find device'],
];
const TOOL_HELP = {
  ping: 'ICMP echo from the chosen node. Loss, round-trip times and jitter (the average change between consecutive replies). "Don\'t fragment" with a large size finds the path MTU.',
  trace: 'Each hop to the target with its loss and latency, mtr-style: every round probes all hops again and the table fills in. Hops that show loss but pass traffic further on are usually routers that answer probes slowly, not a problem.',
  dns: 'Asks a DNS server directly, so you see exactly what it answers and how long it takes. Leave the server empty to use the one the node itself uses (normally your router).',
  port: 'Opens a TCP connection to the target and closes it again: shows whether something listens there and how long the handshake takes.',
  mesh_ping: 'Pings another node over the mesh itself (batman-adv), beneath IP: shows whether the mesh path works even when addresses or routing do not.',
  mesh_trace: 'The nodes a mesh packet passes through to reach another node, with the time to each.',
  locate: 'Which node a device is on now, and how (radio and signal, or Ethernet port), by IP address, MAC address or name. Devices not connected now show where they were last seen.',
};

async function loadTools() {
  try { state.tools = await api('GET', '/api/tools'); } catch (e) { toast(e.message); return; }
  const running = (state.tools.runs || []).find((r) => !r.done);
  if (running && !state.toolJob) { state.toolJob = running; pollTool(running.id); }
  if (state.tab === 'tools') renderPrimary();
}

function stopToolPoll() { clearTimeout(state.toolTimer); state.toolTimer = null; }

async function pollTool(id) {
  stopToolPoll();
  let j;
  try { j = await api('GET', `/api/tools/${id}`); } catch (e) { toast(e.message); return; }
  if (!state.toolJob || state.toolJob.id !== id) return; // another run was picked meanwhile
  state.toolJob = j;
  if (state.tab !== 'tools') return;
  drawToolOutput();
  if (!j.done) state.toolTimer = setTimeout(() => pollTool(id), 700);
  else { await loadToolsQuiet(); drawToolOutput(); }
}

async function loadToolsQuiet() {
  try { state.tools = await api('GET', '/api/tools'); } catch (_) { /* keep the old list */ }
}

function toolForm() {
  if (!state.toolForm) state.toolForm = { tool: 'ping', node: '', target: '', count: 10, interval: 1, size: 56, df: false, rounds: 5, type: 'A', server: '', port: 443 };
  return state.toolForm;
}

function toolsTab() {
  const v = state.view;
  const tv = state.tools;
  const f = toolForm();
  const primary = v.nodes.find((n) => n.primary) || v.nodes[0];
  if (!f.node) f.node = primary.id;
  const lim = (tv && tv.limits) || { max_count: 100, min_interval: 0.2, max_interval: 5, max_size: 1472, max_rounds: 20 };
  const set = (k, num) => (e) => { f[k] = num ? Number(e.target.value) : e.target.value; };
  const num = (k, label, min, max, step) => h('div', {}, h('label', {}, label),
    h('input', { type: 'number', min, max, step: step || 1, value: f[k], oninput: set(k, true) }));
  const mesh = f.tool === 'mesh_ping' || f.tool === 'mesh_trace';
  const others = v.nodes.filter((n) => n.id !== f.node);
  if (mesh && !others.some((n) => n.id === f.target)) f.target = (others[0] || {}).id || '';

  const nodeSel = h('select', { disabled: f.tool === 'locate', onchange: (e) => { f.node = e.target.value; renderPrimary(); } },
    v.nodes.map((n) => h('option', { value: n.id, selected: n.id === f.node, disabled: !n.online }, n.name + (n.online ? '' : ' (offline)'))));
  let target;
  if (mesh) {
    target = h('select', { onchange: set('target') }, others.map((n) => h('option', { value: n.id, selected: n.id === f.target }, n.name)));
  } else {
    const ph = { ping: 'host name or IP address', trace: 'host name or IP address', dns: 'name, or an IP address for PTR', port: 'host name or IP address', locate: 'IP address, MAC address or name' }[f.tool];
    target = h('input', { type: 'text', value: f.target, placeholder: ph, autocapitalize: 'off', spellcheck: 'false',
      oninput: set('target'), onkeydown: (e) => { if (e.key === 'Enter') runTool(); } });
  }
  let opts = [];
  if (f.tool === 'ping') {
    opts = [num('count', 'Count', 1, lim.max_count), num('interval', 'Interval (s)', lim.min_interval, lim.max_interval, 0.1),
      num('size', 'Payload (bytes)', 0, lim.max_size),
      h('div', {}, h('label', {}, '\u00a0'), h('label', { class: 'inline' }, h('input', { type: 'checkbox', checked: f.df, onchange: (e) => { f.df = e.target.checked; } }), 'Don\'t fragment'))];
  } else if (f.tool === 'trace') {
    opts = [num('rounds', 'Rounds', 1, lim.max_rounds)];
  } else if (f.tool === 'dns') {
    opts = [h('div', {}, h('label', {}, 'Type'), h('select', { onchange: set('type') },
      ((tv && tv.dns_types) || ['A', 'AAAA']).map((t) => h('option', { value: t, selected: t === f.type }, t)))),
    h('div', {}, h('label', {}, 'Server'), h('input', { type: 'text', value: f.server, placeholder: (tv && tv.dns_server) ? `the node's own (${tv.dns_server} on this one)` : 'the node\'s own', oninput: set('server') }))];
  } else if (f.tool === 'port') {
    opts = [num('port', 'Port', 1, 65535)];
  } else if (f.tool === 'mesh_ping') {
    opts = [num('count', 'Count', 1, lim.max_count)];
  }
  const busy = state.toolJob && !state.toolJob.done;
  return h('div', {},
    h('div', { class: 'panel' },
      h('div', { class: 'seg tools' }, TOOLS.map(([k, label]) => h('button', { class: f.tool === k ? 'on' : '', onclick: () => { if (f.tool !== k) { if (mesh || k.startsWith('mesh')) f.target = ''; f.tool = k; renderPrimary(); } } }, label))),
      h('p', { class: 'muted small' }, TOOL_HELP[f.tool]),
      h('div', { class: 'row' },
        h('div', {}, h('label', {}, f.tool === 'locate' ? 'Searches every node' : 'Run on'), nodeSel),
        h('div', { class: 'grow' }, h('label', {}, mesh ? 'To node' : 'Target'), target)),
      opts.length ? h('div', { class: 'row' }, opts) : null,
      h('div', { class: 'btns' },
        h('button', { class: 'primary', disabled: busy, onclick: runTool }, 'Run'),
        busy ? h('button', { onclick: stopTool }, 'Stop') : null)),
    h('div', { id: 'tool-out' }, toolOutput()),
    h('div', { id: 'tool-runs' }, toolRuns()));
}

async function runTool() {
  const f = toolForm();
  const req = { node: f.tool === 'locate' ? '' : f.node, tool: f.tool, target: String(f.target || '').trim() };
  if (!req.target) { toast(f.tool === 'locate' ? 'Enter an IP address, MAC address or name' : 'Enter a target'); return; }
  if (f.tool === 'ping') Object.assign(req, { count: f.count, interval: f.interval, size: f.size, df: f.df });
  if (f.tool === 'trace') req.rounds = f.rounds;
  if (f.tool === 'dns') Object.assign(req, { type: f.type, server: f.server.trim() });
  if (f.tool === 'port') req.port = f.port;
  if (f.tool === 'mesh_ping') req.count = f.count;
  let j;
  try { j = await api('POST', '/api/tools', req); } catch (e) { toast(e.message); return; }
  state.toolJob = j;
  renderPrimary();
  if (!j.done) pollTool(j.id);
  else { await loadToolsQuiet(); drawToolOutput(); }
}

async function stopTool() {
  const j = state.toolJob;
  if (!j) return;
  try { await api('POST', `/api/tools/${j.id}/stop`); } catch (e) { toast(e.message); }
}

function drawToolOutput() {
  const out = $('#tool-out'), runs = $('#tool-runs');
  if (!out) return;
  out.replaceChildren(...[toolOutput()].filter(Boolean));
  runs.replaceChildren(...[toolRuns()].filter(Boolean));
  // The Run and Stop buttons follow the run.
  const busy = state.toolJob && !state.toolJob.done;
  const btns = document.querySelector('#main .panel .btns');
  if (btns) {
    btns.replaceChildren(...[h('button', { class: 'primary', disabled: busy, onclick: runTool }, 'Run'), busy ? h('button', { onclick: stopTool }, 'Stop') : null].filter(Boolean));
  }
}

const TOOL_NAMES = Object.fromEntries(TOOLS);

function toolTitle(j) {
  const r = j.request;
  let what = r.target;
  if (r.tool === 'mesh_ping' || r.tool === 'mesh_trace') {
    const n = state.view.nodes.find((x) => x.id === r.target);
    what = n ? n.name : r.target;
  }
  return r.tool === 'locate' ? `${TOOL_NAMES.locate}: ${what}` : `${TOOL_NAMES[r.tool] || r.tool} ${what} from ${j.node_name || j.node}`;
}

function toolOutput() {
  const j = state.toolJob;
  if (!j) return null;
  const sum = [];
  const ms = (v) => { v = v || 0; return v >= 100 ? v.toFixed(0) : v >= 10 ? v.toFixed(1) : v.toFixed(2); };
  if (j.ping && j.ping.sent) {
    const p = j.ping;
    sum.push(h('div', { class: 'tiles' },
      tile('Loss', `${p.loss.toFixed(p.loss % 1 ? 1 : 0)}%`, `${p.recv} of ${p.sent} back`),
      p.recv ? tile('Average', `${ms(p.avg)} ms`, `${ms(p.min)} to ${ms(p.max)} ms`) : null,
      p.recv > 1 ? tile('Jitter', `${ms(p.jitter)} ms`, 'between replies') : null));
  }
  if (j.hops && j.hops.length) {
    sum.push(h('div', { class: 'scroll' }, h('table', { class: 'data' },
      h('thead', {}, h('tr', {}, ['#', 'Host', 'Loss', 'Sent', 'Last', 'Avg', 'Best', 'Worst'].map((t) => h('th', {}, t)))),
      h('tbody', {}, j.hops.map((x) => h('tr', {},
        h('td', {}, String(x.ttl)),
        h('td', { class: 'wrap' }, x.addr ? [x.name ? `${x.name} ` : '', h('span', { class: x.name ? 'muted small' : '' }, x.name ? `(${x.addr})` : x.addr)] : h('span', { class: 'muted' }, 'no answer'), x.note ? h('span', { class: 'muted small' }, ` · ${x.note}`) : null),
        h('td', { class: x.loss >= 50 ? 'error' : '' }, `${x.loss.toFixed(0)}%`),
        h('td', {}, String(x.sent)),
        x.recv ? [h('td', {}, ms(x.last)), h('td', {}, ms(x.avg)), h('td', {}, ms(x.best)), h('td', {}, ms(x.worst))] : h('td', { colspan: 4, class: 'muted' }, '—')))))));
  }
  if (j.dns) {
    const d = j.dns;
    const rows = [...(d.answers || []).map((a) => ['answer', a]), ...(d.authority || []).map((a) => ['authority', a])];
    sum.push(h('div', { class: 'tiles' },
      tile('Result', d.rcode || '—', `${(d.answers || []).length} answer${(d.answers || []).length === 1 ? '' : 's'}${d.authoritative ? ' · authoritative' : ''}`),
      tile('Time', `${ms(d.ms)} ms`, `from ${d.server}${d.tcp ? ' over TCP' : ''}`)));
    if (rows.length) {
      sum.push(h('div', { class: 'scroll' }, h('table', { class: 'data' },
        h('thead', {}, h('tr', {}, ['Name', 'Type', 'TTL', 'Data', ''].map((t) => h('th', {}, t)))),
        h('tbody', {}, rows.map(([sec, a]) => h('tr', {}, h('td', {}, a.name), h('td', {}, a.type), h('td', {}, String(a.ttl)), h('td', { class: 'wrap mono' }, a.data), h('td', { class: 'muted small' }, sec === 'authority' ? 'authority' : '')))))));
    }
  }
  if (j.port) {
    const p = j.port;
    sum.push(h('div', { class: 'tiles' },
      tile('Port', p.open ? 'Open' : 'Closed', p.open ? p.addr : `${p.addr}: ${p.error || 'no answer'}`),
      p.open ? tile('Connect', `${ms(p.ms)} ms`, 'TCP handshake') : null));
  }
  if (j.locate && j.locate.length) {
    sum.push(h('div', { class: 'scroll' }, h('table', { class: 'data' },
      h('thead', {}, h('tr', {}, ['Device', 'IP', 'Node', 'How', ''].map((t) => h('th', {}, t)))),
      h('tbody', {}, j.locate.map((x) => h('tr', {},
        h('td', {}, x.hostname || '', h('div', { class: 'small muted mono' }, x.mac)),
        h('td', {}, x.ip || ''),
        h('td', {}, x.node_name || '—'),
        h('td', {}, x.connected ? [x.via || '', x.signal ? h('span', { class: 'muted small' }, ` · ${x.signal} dBm`) : null] : h('span', { class: 'muted' }, 'not connected')),
        h('td', { class: 'small muted' }, x.connected ? 'now' : `last seen ${new Date(x.last_seen).toLocaleString([], { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' })}`)))))));
  }
  const status = j.done ? (j.error ? h('span', { class: 'badge bad' }, 'failed') : h('span', { class: 'badge ok' }, 'done')) : h('span', { class: 'badge accent' }, 'running');
  const lines = j.lines || [];
  return h('div', { class: 'panel' },
    h('div', { class: 'heading' }, h('h3', {}, toolTitle(j), status)),
    j.error ? h('p', { class: 'error' }, j.error) : null,
    sum,
    j.request.tool === 'locate' ? (j.locate && j.locate.length ? null : h('p', { class: 'muted' }, lines.join(' '))) : h('pre', { class: 'copy tool-out' }, lines.join('\n') || (j.done ? '' : 'Starting…')));
}

function tile(label, big, sub) {
  return h('div', { class: 'tile' }, h('div', { class: 'lbl' }, label), h('div', { class: 'big' }, big), sub ? h('div', { class: 'small muted' }, sub) : null);
}

function toolRuns() {
  const runs = ((state.tools && state.tools.runs) || []).filter((r) => !state.toolJob || r.id !== state.toolJob.id);
  if (!runs.length) return null;
  const pick = async (r) => {
    stopToolPoll();
    state.toolJob = r;
    try { state.toolJob = await api('GET', `/api/tools/${r.id}`); } catch (e) { toast(e.message); return; }
    // Its settings go back into the form, so running it again is one click.
    const q = state.toolJob.request, f = toolForm();
    Object.assign(f, { tool: q.tool, target: q.target, node: q.node || f.node });
    for (const k of ['count', 'interval', 'size', 'rounds', 'port']) if (q[k]) f[k] = q[k];
    if (q.tool === 'ping') f.df = !!q.df;
    if (q.tool === 'dns') { f.type = q.type || 'A'; f.server = q.server || ''; }
    renderPrimary();
    if (!state.toolJob.done) pollTool(r.id);
  };
  return h('div', { class: 'panel' },
    h('h3', {}, 'Recent runs'),
    h('p', { class: 'muted small' }, 'The last 20 runs, kept by the primary until it restarts. Click one to see its output.'),
    h('div', { class: 'scroll' }, h('table', { class: 'data' },
      h('tbody', {}, runs.map((r) => h('tr', { class: 'click', onclick: () => pick(r) },
        h('td', { class: 'small muted nowrap' }, new Date(r.started).toLocaleString([], { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit', second: '2-digit' })),
        h('td', { class: 'wrap' }, toolTitle(r)),
        h('td', { class: 'small' }, runSummary(r))))))));
}

function runSummary(r) {
  if (!r.done) return 'running';
  if (r.error) return h('span', { class: 'error' }, r.error);
  if (r.ping && r.ping.sent) return `${r.ping.loss.toFixed(0)}% loss${r.ping.recv ? `, ${(r.ping.avg || 0).toFixed(1)} ms avg` : ''}`;
  if (r.dns) return `${r.dns.rcode}, ${(r.dns.answers || []).length} answers, ${(r.dns.ms || 0).toFixed(1)} ms`;
  if (r.port) return r.port.open ? `open, ${(r.port.ms || 0).toFixed(1)} ms` : 'closed';
  if (r.request.tool === 'locate') return (r.lines || [])[0] || '';
  return '';
}

// ------------------------------------------------------------------ helpers

function openTab(t) {
  state.tab = t;
  state.dirty = false;
  if (t !== 'tools') stopToolPoll();
  renderPrimary();
  if (t === 'tools') loadTools();
  // Load the tab's data now rather than at the next tick.
  if (t === 'clients' || t === 'graphs' || t === 'events' || t === 'overview' || t === 'firmware' || t === 'radio' || t === 'alerts' || t === 'settings' || t === 'nodes') {
    (async () => {
      try {
        if (t === 'nodes') await loadSpeed();
        if (t === 'alerts') { state.alertEdit = null; await loadAlerts(); }
        if (t === 'settings') await loadHistory();
        if (t === 'clients') { state.clients = await api('GET', '/api/clients'); await Promise.all([loadClientDetail(), loadDevices()]); }
        if (t === 'radio' || t === 'overview') await loadWifi();
        if (t === 'events' || t === 'overview') state.events = (await api('GET', '/api/events')).events;
        if (t === 'graphs') await loadMetrics();
        if (t === 'firmware') state.firmware = await api('GET', '/api/firmware');
        if (state.tab === t && !state.dirty) renderPrimary();
      } catch (e) { toast(e.message); }
    })();
  }
}

function fmtBytes(b) {
  if (!b) return '0 B';
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (b >= 1024 && i < u.length - 1) { b /= 1024; i++; }
  return `${b < 10 && i ? b.toFixed(1) : Math.round(b)} ${u[i]}`;
}

function fmtBps(v) {
  if (v === null || v === undefined || Number.isNaN(v)) return '-';
  const u = ['b/s', 'kb/s', 'Mb/s', 'Gb/s'];
  let i = 0;
  while (Math.abs(v) >= 1000 && i < u.length - 1) { v /= 1000; i++; }
  return `${Math.abs(v) < 10 && i ? v.toFixed(1) : Math.round(v)} ${u[i]}`;
}

function fmtDur(s) {
  if (!s && s !== 0) return '-';
  if (s < 60) return `${s}s`;
  return fmtUptime(s);
}

// A link's quality: TQ (delivery) under BATMAN_IV, estimated throughput
// under BATMAN_V, which has no TQ. linkScore is 0..1 for bars and colours.
function linkScore(x) {
  if (x.tq) return x.tq / 255;
  if (x.throughput) return Math.min(1, x.throughput / 600);
  return 0;
}
function linkQualText(x) {
  if (x.tq) return `${Math.round(x.tq / 255 * 100)}%`;
  if (x.throughput) return `≈${mbps(x.throughput)} Mb/s`;
  return '';
}
function linkColor(x) {
  if (x.tq) return tqColor(x.tq);
  if (!x.throughput) return 'var(--muted)';
  if (x.throughput >= 300) return 'var(--ok)';
  if (x.throughput >= 80) return 'var(--warn)';
  return 'var(--bad)';
}

function tqColor(tq) {
  if (!tq) return 'var(--muted)';
  if (tq >= 200) return 'var(--ok)';
  if (tq >= 150) return 'var(--warn)';
  return 'var(--bad)';
}

function sigColor(dbm) {
  if (!dbm) return 'var(--muted)';
  if (dbm >= -60) return 'var(--ok)';
  if (dbm >= -72) return 'var(--warn)';
  return 'var(--bad)';
}

function sigBar(dbm) {
  const pct = dbm ? Math.max(5, Math.min(100, (dbm + 95) / 55 * 100)) : 0;
  return h('span', { class: 'sig' }, h('span', { style: `width:${pct}%;background:${sigColor(dbm)}` }));
}

function bandName(b) { return b === '2g' ? '2.4 GHz' : b === '5g' ? '5 GHz' : (b || ''); }

function bandSplit(clients) {
  const c = {};
  let wired = 0;
  for (const x of clients) {
    if (x.wired) { if (!x.idle) wired++; continue; }
    c[x.band || '?'] = (c[x.band || '?'] || 0) + 1;
  }
  const parts = Object.keys(c).sort().map((b) => `${c[b]} on ${bandName(b)}`);
  if (wired) parts.push(`${wired} wired`);
  return parts.join(', ');
}

function liveClients(list) { return (list || []).filter((c) => !c.idle); }

function fmtSpeed(mbit) {
  if (!mbit) return '';
  return mbit >= 1000 ? `${mbit / 1000} Gb/s` : `${mbit} Mb/s`;
}

function connCell(c) {
  if (c.wired) {
    return [`Wired · ${c.ifname}`, h('div', { class: 'small muted' },
      [fmtSpeed(c.speed), c.vlan ? `VLAN ${c.vlan}` : ''].filter(Boolean).join(' · ') || 'Ethernet')];
  }
  return [c.ssid || '', h('div', { class: 'small muted' }, bandName(c.band))];
}

function nodeName(id) {
  const n = (state.view && state.view.nodes || []).find((x) => x.id === id);
  return n ? n.name : short(id);
}

// ------------------------------------------------------------------ svg

const SVGNS = 'http://www.w3.org/2000/svg';
function s(tag, attrs, ...kids) {
  const el = document.createElementNS(SVGNS, tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else el.setAttribute(k, v);
  }
  for (const kid of kids.flat(Infinity)) {
    if (kid === null || kid === undefined || kid === false) continue;
    el.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  }
  return el;
}

const palette = ['#2f6fde', '#1f9d55', '#c27c0e', '#d1343e', '#7b4fd6', '#0e9aa7', '#b84d8f', '#6b7a35'];

function niceStep(range) {
  const raw = range / 4;
  const mag = Math.pow(10, Math.floor(Math.log10(raw || 1)));
  for (const m of [1, 2, 2.5, 5, 10]) if (m * mag >= raw) return m * mag;
  return 10 * mag;
}

// lineChart draws series sharing one time axis. Gaps (null) break lines.
function lineChart({ title, start, step, series, fmt, min, max, clamp, marks }) {
  const W = 600, H = 190, L = 58, R = 10, T = 10, B = 22;
  const n = series.length ? series[0].pts.length : 0;
  let lo = Infinity, hi = -Infinity, any = false;
  for (const sr of series) for (const v of sr.pts) if (v !== null) { lo = Math.min(lo, v); hi = Math.max(hi, v); any = true; }
  if (!any) { lo = 0; hi = 1; }
  if (min !== undefined) lo = Math.min(min, lo);
  if (max !== undefined) hi = Math.max(max, hi);
  if (hi === lo) hi = lo + 1;
  const st = niceStep(hi - lo);
  lo = Math.floor(lo / st) * st;
  hi = Math.ceil(hi / st) * st;
  if (clamp) { lo = Math.max(lo, min); hi = Math.min(hi, max); }
  const x = (i) => L + (W - L - R) * (n > 1 ? i / (n - 1) : 0);
  const y = (v) => T + (H - T - B) * (1 - (v - lo) / (hi - lo));

  const g = s('svg', { viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': title });
  for (let v = lo; v <= hi + st / 2; v += st) {
    g.append(s('line', { class: 'grid', x1: L, x2: W - R, y1: y(v), y2: y(v) }));
    g.append(s('text', { class: 'axis', x: L - 6, y: y(v) + 3, 'text-anchor': 'end' }, fmt(v)));
  }
  const span = n * step;
  const tickEvery = span <= 3600 ? 900 : 4 * 3600;
  for (let t = Math.ceil(start / tickEvery) * tickEvery; t < start + span; t += tickEvery) {
    const i = (t - start) / step;
    const d = new Date(t * 1000);
    g.append(s('text', { class: 'axis', x: x(i), y: H - 6, 'text-anchor': 'middle' },
      `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`));
  }
  // Marks: moments worth seeing against the lines (a routing switch).
  for (const mk of marks || []) {
    const i = (mk.t - start) / step;
    if (!Number.isFinite(i) || i < 0 || i > n - 1) continue;
    const ln = s('line', { class: 'mark', x1: x(i), x2: x(i), y1: T, y2: H - B });
    ln.append(s('title', {}, mk.label));
    g.append(ln, s('text', { class: 'mark', x: x(i) + 3, y: T + 9 }, mk.short || mk.label));
  }
  series.forEach((sr, k) => {
    let d = '', pen = false;
    sr.pts.forEach((v, i) => {
      if (v === null) { pen = false; return; }
      d += `${pen ? 'L' : 'M'}${x(i).toFixed(1)},${y(v).toFixed(1)}`;
      pen = true;
    });
    if (d) g.append(s('path', { d, fill: 'none', stroke: sr.color || palette[k % palette.length], 'stroke-width': 1.8, 'stroke-linejoin': 'round' }));
  });
  const cursor = s('line', { class: 'cursor', y1: T, y2: H - B, visibility: 'hidden' });
  g.append(cursor);
  const tip = h('div', { class: 'tip', hidden: true });
  const hit = s('rect', { x: L, y: T, width: W - L - R, height: H - T - B, fill: 'transparent' });
  hit.addEventListener('mousemove', (ev) => {
    const r = g.getBoundingClientRect();
    const px = (ev.clientX - r.left) / r.width * W;
    const i = Math.max(0, Math.min(n - 1, Math.round((px - L) / (W - L - R) * (n - 1))));
    cursor.setAttribute('x1', x(i)); cursor.setAttribute('x2', x(i));
    cursor.setAttribute('visibility', 'visible');
    const d = new Date((start + i * step) * 1000);
    tip.replaceChildren(h('div', { class: 'muted' }, d.toLocaleTimeString()),
      ...series.map((sr, k) => h('div', {}, h('span', { class: 'swatch', style: `background:${sr.color || palette[k % palette.length]}` }),
        `${sr.name}: ${sr.pts[i] === null ? 'n/a' : fmt(sr.pts[i])}`)));
    tip.hidden = false;
    const left = (x(i) / W) * r.width;
    tip.style.left = left > r.width / 2 ? '' : `${left + 12}px`;
    tip.style.right = left > r.width / 2 ? `${r.width - left + 12}px` : '';
  });
  hit.addEventListener('mouseleave', () => { cursor.setAttribute('visibility', 'hidden'); tip.hidden = true; });
  g.append(hit);
  return h('div', { class: 'panel chart' },
    h('h3', {}, title), g, tip,
    h('div', { class: 'legend' }, series.map((sr, k) => h('span', {},
      h('span', { class: 'swatch', style: `background:${sr.color || palette[k % palette.length]}` }), sr.name))));
}

// sumSeries adds series pointwise; a point is null only if all are null.
function sumSeries(list) {
  if (!list.length) return null;
  return list[0].map((_, i) => {
    let t = null;
    for (const l of list) if (l[i] !== null) t = (t || 0) + l[i];
    return t;
  });
}

// chartsFor turns a /api/metrics answer into the standard set of charts.
function chartsFor(m, macNames, marks) {
  const S = m.series || {};
  // Only charts with something to draw: a window with no TQ (BATMAN_V
  // throughout) gets no TQ chart rather than an empty box.
  const some = (list) => list.some((sr) => sr.pts && sr.pts.some((v) => v !== null));
  const push = (opts) => { if (some(opts.series)) out.push(lineChart(opts)); };
  const pick = (re) => Object.keys(S).filter((k) => re.test(k)).sort();
  const base = { start: m.start, step: m.step };
  const out = [];

  const bands = [...new Set(pick(/^clients\./).map((k) => k.split('.')[1]))].sort();
  if (S.clients) {
    out.push(lineChart({ ...base, title: 'Clients', fmt: (v) => String(Math.round(v)), min: 0,
      series: [{ name: 'Wi-Fi', pts: S.clients }, ...bands.filter((b) => b !== 'wired').map((b) => ({ name: bandName(b), pts: S['clients.' + b] })),
        ...(S['clients.wired'] ? [{ name: 'Wired', pts: S['clients.wired'] }] : [])] }));
  }
  const down = pick(/^ap\..*\.tx$/), up = pick(/^ap\..*\.rx$/);
  if (down.length) {
    out.push(lineChart({ ...base, title: 'Client traffic', fmt: fmtBps, min: 0,
      series: [{ name: 'Download', pts: sumSeries(down.map((k) => S[k])) }, { name: 'Upload', pts: sumSeries(up.map((k) => S[k])) }] }));
  }
  const bh = [];
  if (S['mesh.tx']) bh.push({ name: 'Mesh out', pts: S['mesh.tx'] }, { name: 'Mesh in', pts: S['mesh.rx'] });
  if (S['wired.tx']) bh.push({ name: 'Wired out', pts: S['wired.tx'] }, { name: 'Wired in', pts: S['wired.rx'] });
  if (bh.length) out.push(lineChart({ ...base, marks, title: 'Backhaul and wired', fmt: fmtBps, min: 0, series: bh }));
  const air = pick(/^air\..*\.busy$/);
  if (air.length) {
    const label = (k) => (k.split('.')[1] === 'mesh' ? 'Backhaul' : bandName(k.split('.')[1]));
    out.push(lineChart({ ...base, title: 'Airtime busy', fmt: (v) => `${Math.round(v)}%`, min: 0, max: 100, clamp: true,
      series: air.map((k) => ({ name: label(k), pts: S[k] })) }));
    out.push(lineChart({ ...base, title: 'Airtime used by other traffic and interference', fmt: (v) => `${Math.round(v)}%`, min: 0, max: 100, clamp: true,
      series: air.map((k) => k.replace(/busy$/, 'other')).filter((k) => S[k]).map((k) => ({ name: label(k), pts: S[k] })) }));
  }
  if (S.cpu || S.mem) {
    out.push(lineChart({ ...base, title: 'CPU and memory', fmt: (v) => `${Math.round(v)}%`, min: 0, max: 100,
      series: [S.cpu && { name: 'CPU', pts: S.cpu }, S.mem && { name: 'Memory', pts: S.mem }].filter(Boolean) }));
  }
  const links = [...new Set(pick(/^link\./).map((k) => k.split('.')[1]))].sort();
  const lname = (mac) => macNames[mac] || mac;
  if (links.length) {
    // Link quality is what the routing algorithm measures: estimated
    // throughput under BATMAN_V, TQ (delivery rate) under BATMAN_IV. A
    // window that spans a switch shows both, each where it has data, with
    // the switch marked; the current algorithm's chart comes first.
    const pct = (pts) => pts.map((v) => (v === null ? null : v / 255 * 100));
    const mk = { ...base, marks };
    const tq = { ...mk, title: 'Mesh link quality: TQ (BATMAN_IV)', fmt: (v) => `${Math.round(v)}%`, min: 0, max: 100, clamp: true,
      series: links.filter((l) => S[`link.${l}.tq`]).map((l) => ({ name: lname(l), pts: pct(S[`link.${l}.tq`]) })) };
    const tput = { ...mk, title: 'Mesh link quality: estimated throughput (BATMAN_V)', fmt: (v) => `${Math.round(v)} Mb/s`, min: 0,
      series: links.filter((l) => S[`link.${l}.tput`]).map((l) => ({ name: lname(l), pts: S[`link.${l}.tput`] })) };
    const v = state.view && state.view.cluster && state.view.cluster.backhaul && state.view.cluster.backhaul.routing === 'batman_v';
    for (const c of v ? [tput, tq] : [tq, tput]) push(c);
    push({ ...mk, title: 'Mesh link signal', fmt: (v) => `${Math.round(v)} dBm`,
      series: links.filter((l) => S[`link.${l}.signal`]).map((l) => ({ name: lname(l), pts: S[`link.${l}.signal`] })) });
    push({ ...mk, title: 'Mesh link PHY rate (while carrying traffic)', fmt: (v) => `${Math.round(v)} Mb/s`, min: 0,
      series: links.filter((l) => S[`link.${l}.rate`]).map((l) => ({ name: lname(l), pts: S[`link.${l}.rate`] })) });
  }
  if (!out.length) return h('p', { class: 'muted' }, 'No history yet. Samples are taken every 10 seconds.');
  return h('div', { class: 'charts' }, out);
}

function macNamesFromView() {
  const m = {};
  for (const n of (state.view && state.view.nodes) || []) {
    for (const x of n.neighbors || []) if (x.name) m[x.mac.toLowerCase()] = x.name;
  }
  return m;
}

async function loadMetrics() {
  const g = state.graph;
  if (!g.node && state.view) g.node = state.view.self;
  const key = `${g.node}|${g.range}`;
  // Events too, for the routing switches marked on the mesh charts.
  const [m, ev] = await Promise.allSettled([
    api('GET', `/api/metrics?node=${encodeURIComponent(g.node)}&range=${g.range}`),
    api('GET', '/api/events'),
  ]);
  state.metrics[key] = m.status === 'fulfilled' ? m.value : { error: m.reason.message };
  if (ev.status === 'fulfilled') state.events = ev.value.events;
}

// routingMarks: the routing switches in the event list, for the charts.
function routingMarks() {
  const names = { batman_v: 'BATMAN_V', batman_iv: 'BATMAN_IV' };
  return (state.events || []).filter((e) => e.kind === 'routing_changed' || e.kind === 'routing_rolled_back').map((e) => {
    const to = Object.keys(names).find((k) => (e.detail || '').toLowerCase().includes(k)) ;
    const short = e.kind === 'routing_rolled_back' ? 'rolled back' : (to ? `to ${names[to]}` : 'routing');
    return { t: new Date(e.at).getTime() / 1000, short, label: `${e.kind === 'routing_rolled_back' ? 'Routing switched back' : 'Routing switched'}: ${e.detail || ''}`.trim() };
  });
}

// ------------------------------------------------------------------ overview

// A mesh link's rate is the one it last ran at while carrying data; an idle
// link says so, and how long ago the rate was measured.
function linkRateText(x) {
  const r = x.tx_rate ? `${Math.round(x.tx_rate)} Mb/s` : '';
  if (!x.idle) return r;
  if (!r) return 'idle';
  return x.rate_age > 120 ? `idle · ${r}, ${fmtDur(x.rate_age)} ago` : `idle · ${r}`;
}

function linkPairs(v) {
  const pairs = {};
  for (const n of v.nodes) {
    for (const x of n.neighbors || []) {
      if (!x.node || x.node === n.id) continue;
      const [a, b] = [n.id, x.node].sort();
      const p = pairs[a + b] || (pairs[a + b] = { a, b, dirs: [] });
      p.dirs.push(x);
    }
  }
  return Object.values(pairs).map((p) => ({
    ...p,
    // The worse direction. Under BATMAN_V there is no TQ, only throughput.
    tq: p.dirs.some((d) => d.tq) ? Math.min(...p.dirs.filter((d) => d.tq).map((d) => d.tq)) : 0,
    throughput: p.dirs.some((d) => d.throughput) ? Math.min(...p.dirs.filter((d) => d.throughput).map((d) => d.throughput)) : 0,
    score: Math.min(...p.dirs.map(linkScore)),
    signal: Math.min(...p.dirs.map((d) => d.signal || 0)),
    rate: Math.min(...p.dirs.map((d) => d.tx_rate || Infinity)),
    idle: p.dirs.every((d) => d.idle),
    // No route goes over it in either direction: the mesh routes around it.
    unused: p.dirs.every((d) => d.unused),
  }));
}

function topology(v) {
  const nodes = v.nodes;
  const pairs = linkPairs(v);
  const adj = {};
  for (const p of pairs) { (adj[p.a] = adj[p.a] || []).push(p.b); (adj[p.b] = adj[p.b] || []).push(p.a); }
  const st = (n) => (n.report && n.report.status) || {};
  const wired = nodes.filter((n) => n.online && (st(n).wired || []).length);
  const roots = wired.length ? wired : nodes.filter((n) => n.primary);
  const depth = {};
  let q = roots.map((n) => n.id);
  q.forEach((id) => { depth[id] = 0; });
  while (q.length) {
    const next = [];
    for (const id of q) for (const o of adj[id] || []) if (depth[o] === undefined) { depth[o] = depth[id] + 1; next.push(o); }
    q = next;
  }
  const maxD = Math.max(0, ...Object.values(depth));
  for (const n of nodes) if (depth[n.id] === undefined) depth[n.id] = maxD + 1;
  const layers = {};
  for (const n of nodes) (layers[depth[n.id]] = layers[depth[n.id]] || []).push(n);
  const W = 720, top = wired.length ? 110 : 50, gap = 120;
  const nLayers = Math.max(...Object.keys(layers).map(Number)) + 1;
  const H = top + (nLayers - 1) * gap + 70;
  const pos = {};
  for (const [d, list] of Object.entries(layers)) {
    list.sort((a, b) => a.name.localeCompare(b.name));
    list.forEach((n, i) => { pos[n.id] = { x: W * (i + 1) / (list.length + 1), y: top + Number(d) * gap }; });
  }
  const g = s('svg', { viewBox: `0 0 ${W} ${H}` });
  if (wired.length) {
    const ux = W / 2;
    g.append(s('rect', { class: 'up', x: ux - 70, y: 8, width: 140, height: 30, rx: 6 }));
    g.append(s('text', { class: 'up', x: ux, y: 28 }, 'Upstream LAN'));
    for (const n of wired) {
      g.append(s('line', { x1: ux, y1: 38, x2: pos[n.id].x, y2: pos[n.id].y - 26, stroke: 'currentColor', 'stroke-opacity': 0.35, 'stroke-width': 2, 'stroke-dasharray': '6 4' }));
    }
  }
  // Lines first, labels on top, so no line is drawn across a label.
  for (const p of pairs) {
    const A = pos[p.a], Bp = pos[p.b];
    if (!A || !Bp) continue;
    const width = p.rate === Infinity ? 2 : Math.max(2, Math.min(7, p.rate / 200));
    if (p.unused) {
      g.append(s('line', { x1: A.x, y1: A.y, x2: Bp.x, y2: Bp.y, stroke: pairHex(p), 'stroke-width': 1.5, 'stroke-dasharray': '3 5', 'stroke-opacity': 0.5 }));
      continue;
    }
    g.append(s('line', { x1: A.x, y1: A.y, x2: Bp.x, y2: Bp.y, stroke: pairHex(p), 'stroke-width': width, 'stroke-linecap': 'round', 'stroke-opacity': p.idle ? 0.55 : 1 }));
  }
  // Labels slide along their link to the first spot that covers no node,
  // node name or other label; where nothing fits, only the quality is
  // shown (the Nodes tab has the rest). Same rule as the Android map.
  const taken = [];
  const hit = (r) => taken.some((o) => r.x < o.x + o.w && o.x < r.x + r.w && r.y < o.y + o.h && o.y < r.y + r.h);
  for (const n of nodes) {
    const P = pos[n.id];
    taken.push({ x: P.x - 30, y: P.y - 30, w: 60, h: 60 });
    const nw = n.name.length * 7.2 + 6;
    taken.push({ x: P.x - nw / 2, y: P.y + 30, w: nw, h: 18 });
  }
  const box = (U, D, t, lines) => {
    const w = Math.max(...lines.map((l) => l.length)) * 6.1 + 8, hgt = lines.length * 12 + 4;
    const mx = U.x + (D.x - U.x) * t, my = U.y + (D.y - U.y) * t;
    return { x: mx - w / 2, y: my - hgt / 2, w, h: hgt, mx, my };
  };
  for (const p of pairs) {
    const A = pos[p.a], Bp = pos[p.b];
    if (!A || !Bp) continue;
    if (p.unused) continue; // no label: it carries nothing
    const [U, D] = A.y <= Bp.y ? [A, Bp] : [Bp, A];
    const q = linkQualText(p) || '?';
    const full = [q + (p.signal ? ` · ${p.signal} dBm` : '')];
    if (p.rate !== Infinity) full.push(`${p.idle ? 'idle · ' : ''}${Math.round(p.rate)} Mb/s`);
    else if (p.idle) full.push('idle');
    let pick = null;
    for (const lines of [full, [q]]) {
      for (const t of [0.5, 0.38, 0.62, 0.28, 0.72, 0.2, 0.8]) {
        const r = box(U, D, t, lines);
        if (!hit(r)) { pick = { r, lines }; break; }
      }
      if (pick) break;
    }
    if (!pick) pick = { r: box(U, D, 0.5, [q]), lines: [q] };
    const { r, lines } = pick;
    taken.push(r);
    g.append(s('rect', { class: 'lblbg', x: r.x, y: r.y, width: r.w, height: r.h, rx: 4 }));
    lines.forEach((l, i) => g.append(s('text', { class: 'lbl', x: r.mx, y: r.y + 12 + i * 12 }, l)));
  }
  for (const n of nodes) {
    const P = pos[n.id];
    const cl = liveClients(st(n).clients).length;
    const grp = s('g', { class: 'node' + (state.selNode === n.id ? ' sel' : ''), transform: `translate(${P.x},${P.y})`,
      onclick: () => { state.selNode = state.selNode === n.id ? null : n.id; renderPrimary(); } });
    if (n.primary) grp.append(s('circle', { r: 30, fill: 'none', stroke: '#2f6fde', 'stroke-width': 1.5, 'stroke-dasharray': '3 3' }));
    grp.append(s('circle', { class: 'body', r: 24, stroke: n.online ? '#1f9d55' : '#d1343e' }));
    grp.append(s('text', { class: 'count', y: 5 }, String(cl)));
    grp.append(s('text', { y: 44 }, n.name));
    grp.append(s('title', {}, `${n.name}: ${cl} client${cl === 1 ? '' : 's'}${n.primary ? ', primary' : ''}${n.online ? '' : ', offline'}`));
    g.append(grp);
  }
  return h('div', { class: 'panel topo' }, h('h3', {}, 'Topology'), g,
    h('p', { class: 'muted small' }, 'Circles show clients per node (Wi-Fi and wired). Lines are mesh links (colour by quality: delivery under BATMAN_IV, estimated throughput under BATMAN_V; thickness by the PHY rate while carrying traffic, faded when idle; dotted when no route uses them); dashed lines are wired uplinks. Click a node for details.'));
}

function tqHex(tq) {
  if (tq >= 200) return '#1f9d55';
  if (tq >= 150) return '#c27c0e';
  return '#d1343e';
}

function pairHex(p) {
  if (p.tq) return tqHex(p.tq);
  if (!p.throughput) return '#8a8f98';
  if (p.throughput >= 300) return '#1f9d55';
  if (p.throughput >= 80) return '#c27c0e';
  return '#d1343e';
}

function eventBadge(kind) {
  const m = {
    node_down: ['Node down', 'bad'], node_up: ['Node up', 'ok'],
    backhaul_degraded: ['Backhaul degraded', 'warn'], backhaul_recovered: ['Backhaul recovered', 'ok'],
    node_joined: ['Node joined', 'accent'], node_removed: ['Node removed', ''], primary_changed: ['Primary changed', 'accent'],
    upgrade_started: ['Upgrade started', 'accent'], node_upgraded: ['Node upgraded', 'ok'], upgrade_failed: ['Upgrade failed', 'bad'],
    upgrade_scheduled: ['Upgrade scheduled', 'accent'], upgrade_unscheduled: ['Schedule cancelled', 'warn'],
    survey_done: ['Survey done', 'accent'], channel_plan_applied: ['Channels changed', 'accent'], radar_detected: ['Radar', 'warn'],
    backhaul_channel_changed: ['Backhaul channel', 'accent'], config_restored: ['Config restored', 'warn'],
    firmware_fallback: ['Firmware fell back', 'bad'],
    routing_changed: ['Routing switched', 'ok'], routing_rolled_back: ['Routing switched back', 'bad'],
  }[kind] || [kind, ''];
  return h('span', { class: 'badge ' + m[1] }, m[0]);
}

function eventRows(list) {
  return h('table', {},
    h('tbody', {}, list.map((e) => h('tr', {},
      h('td', { class: 'small muted' }, new Date(e.at).toLocaleString()),
      h('td', {}, eventBadge(e.kind)),
      h('td', {}, e.node_name || '', e.peer_name ? ` / ${e.peer_name}` : ''),
      h('td', { class: 'small' }, e.detail || '')))));
}

function overviewTab() {
  const v = state.view;
  const st = (n) => (n.report && n.report.status) || {};
  const online = v.nodes.filter((n) => n.online).length;
  const allClients = v.nodes.flatMap((n) => (n.online ? liveClients(st(n).clients) : []));
  const pairs = linkPairs(v);
  // The weakest link traffic actually uses; links no route uses don't count.
  const used = pairs.filter((p) => !p.unused);
  const worst = (used.length ? used : pairs).slice().sort((a, b) => a.score - b.score)[0];
  const day = (state.events || []).filter((e) => Date.now() - new Date(e.at) < 86400000);
  const tile = (lbl, big, sub) => h('div', { class: 'tile' }, h('div', { class: 'lbl' }, lbl), h('div', { class: 'big' }, big), sub ? h('div', { class: 'small muted' }, sub) : null);
  const sel = v.nodes.find((n) => n.id === state.selNode);
  return h('div', {},
    h('div', { class: 'tiles' },
      tile('Nodes online', `${online} / ${v.nodes.length}`, online < v.nodes.length ? 'some nodes are offline' : 'all reporting'),
      tile('Clients', String(allClients.length), bandSplit(allClients) || 'none'),
      tile('Weakest mesh link', worst ? (linkQualText(worst) || '-') : '-', worst ? `${nodeName(worst.a)} / ${nodeName(worst.b)}${worst.signal ? `, ${worst.signal} dBm` : ''}` : 'no mesh links'),
      tile('Events (24 h)', String(day.length), day.length ? `latest: ${day[0].kind.replace('_', ' ')}` : 'quiet'),
      tile('Config', `v${v.cluster.version}`, v.staging ? 'rolling out' : 'applied')),
    state.wifi && !state.wifi.error ? insightsPanel(state.wifi.insights.filter((i) => i.level === 'warn'), 3) : null,
    topology(v),
    sel ? nodeDetail(sel) : null,
    h('div', { class: 'panel' }, h('h3', {}, 'Recent events'),
      (state.events || []).length ? eventRows(state.events.slice(0, 8)) : h('p', { class: 'muted small' }, 'Nothing has happened yet.'),
      h('div', { class: 'btns' }, h('button', { onclick: () => openTab('events') }, 'All events'))));
}

function nodeDetail(n) {
  const st = (n.report && n.report.status) || {};
  const cl = st.clients || [];
  const idle = (c) => (c.idle ? h('span', { class: 'badge' }, 'idle') : null);
  return h('div', { class: 'panel' },
    h('h3', {}, n.name, n.online ? h('span', { class: 'badge ok' }, 'online') : h('span', { class: 'badge bad' }, 'offline')),
    h('div', { class: 'scroll' }, cl.length ? h('table', {},
      h('thead', {}, h('tr', {}, ['Client', 'IP', 'Wi-Fi', 'Signal', 'Rate', 'Connected'].map((x) => h('th', {}, x)))),
      h('tbody', {}, cl.map((c) => h('tr', {},
        h('td', {}, c.hostname || c.mac, idle(c)), h('td', {}, c.ip || '-'),
        h('td', {}, c.wired ? `Wired · ${c.ifname}${c.speed ? ' · ' + fmtSpeed(c.speed) : ''}` : `${c.ssid || ''} · ${bandName(c.band)}`),
        h('td', {}, c.wired ? '-' : [sigBar(c.signal), `${c.signal || '-'} dBm`]), h('td', {}, c.tx_rate ? `${Math.round(c.tx_rate)} Mb/s` : '-'),
        h('td', {}, fmtDur(c.connected)))))) : h('p', { class: 'muted small' }, 'No clients on this node.')),
    h('div', { class: 'btns' },
      h('button', { onclick: () => { state.graph.node = n.id; openTab('graphs'); } }, 'Graphs'),
      h('button', { onclick: () => openTab('nodes') }, 'Node details')));
}

// ------------------------------------------------------------------ clients

function clientsTab() {
  const data = state.clients;
  if (!data) return h('p', { class: 'muted' }, 'Loading clients…');
  const sort = state.clientSort;
  const cols = [
    ['name', 'Client', (c) => (c.hostname || c.mac).toLowerCase()],
    ['ip', 'IP', (c) => (c.ip || '').split('.').map((x) => x.padStart(3, '0')).join('.')],
    ['node', 'Node', (c) => c.node_name],
    ['ssid', 'Connection', (c) => (c.wired ? `~wired ${c.ifname}` : `${c.ssid} ${c.band}`)],
    ['signal', 'Signal', (c) => c.signal || -999],
    ['rate', 'PHY rate', (c) => c.tx_rate || 0],
    ['traffic', 'Traffic now', (c) => (c.tx_bps || 0) + (c.rx_bps || 0)],
    ['connected', 'Connected', (c) => c.connected || 0],
    ['roams', 'Roams (24 h)', (c) => c.roams || 0],
    ['air', 'Airtime / MB', (c) => c.air_cost || 0],
  ];
  const f = state.clientFilter.toLowerCase();
  const kind = state.clientKind;
  let rows = data.clients.filter((c) => (kind === 'all' || (kind === 'wired') === !!c.wired)
    && (!f || [c.mac, c.ip, c.hostname, c.node_name, c.ssid, c.ifname].some((x) => (x || '').toLowerCase().includes(f))));
  const col = cols.find((c) => c[0] === sort.key) || cols[2];
  rows = rows.slice().sort((a, b) => {
    const x = col[2](a), y = col[2](b);
    return (x < y ? -1 : x > y ? 1 : 0) * sort.dir;
  });
  const filter = h('input', { type: 'text', placeholder: 'Filter by name, MAC, IP, node or SSID', value: state.clientFilter,
    oninput: (e) => { state.clientFilter = e.target.value; const pos = e.target.selectionStart; renderPrimary(); const el = $('#cfilter'); if (el) { el.focus(); el.setSelectionRange(pos, pos); } } });
  filter.id = 'cfilter';
  const head = h('tr', {}, cols.map(([k, label]) => h('th', {
    class: sort.key === k ? 'sorted' : '',
    onclick: () => { state.clientSort = { key: k, dir: sort.key === k ? -sort.dir : (k === 'signal' || k === 'rate' || k === 'traffic' || k === 'roams' || k === 'air' ? -1 : 1) }; renderPrimary(); },
  }, label, sort.key === k ? (sort.dir > 0 ? ' ▲' : ' ▼') : '')));
  const open = async (c) => { state.clientMac = c.mac; state.clientDetail = null; renderPrimary(); await loadClientDetail(); if (state.tab === 'clients') renderPrimary(); window.scrollTo({ top: 0, behavior: 'smooth' }); };
  const stickyBadge = (c) => (c.steer && c.steer.sticky ? h('span', { class: 'badge warn', title: c.steer.target ? `${nodeName(c.steer.target.node)} hears it at about ${c.steer.target.signal} dBm` : 'weak signal for a while' }, 'sticky') : null);
  const body = rows.map((c) => h('tr', { class: 'click' + (state.clientMac === c.mac ? ' sel' : ''), onclick: () => open(c) },
    h('td', {}, c.hostname ? [c.hostname, h('div', { class: 'small muted mono' }, c.mac)] : h('span', { class: 'mono' }, c.mac)),
    h('td', {}, c.ip || h('span', { class: 'muted' }, '-')),
    h('td', {}, c.node_name),
    h('td', {}, connCell(c)),
    h('td', {}, c.wired ? h('span', { class: 'muted' }, '-') : [sigBar(c.signal), `${c.signal || '-'} dBm`, stickyBadge(c)]),
    h('td', {}, c.tx_rate ? `${Math.round(c.tx_rate)} / ${Math.round(c.rx_rate || 0)} Mb/s` : h('span', { class: 'muted' }, '-')),
    h('td', {}, c.wired ? h('span', { class: 'muted' }, 'n/a') : [`↓ ${fmtBps(c.tx_bps)}`, h('div', { class: 'small muted' }, `↑ ${fmtBps(c.rx_bps)}`)]),
    h('td', {}, c.idle ? h('span', { class: 'badge' }, `idle ${fmtAgoMs(c.inactive)}`) : fmtDur(c.connected)),
    h('td', {}, String(c.roams || 0)),
    h('td', {}, c.air_cost ? `${Math.round(c.air_cost)} ms` : h('span', { class: 'muted' }, '-'))));
  const roams = (data.roams || []).slice(0, 30);
  const who = (mac) => { const c = data.clients.find((x) => x.mac === mac); return c && c.hostname ? `${c.hostname} (${mac})` : mac; };
  return h('div', {},
    deviceSpeedPanel(),
    clientDetailPanel(),
    h('div', { class: 'toolbar' }, filter,
      h('span', { class: 'seg' }, [['all', 'All'], ['wifi', 'Wi-Fi'], ['wired', 'Wired']].map(([k, label]) =>
        h('button', { class: kind === k ? 'on' : '', onclick: () => { state.clientKind = k; renderPrimary(); } }, label))),
      h('span', { class: 'muted small' }, `${rows.length} of ${data.clients.length} clients`),
      h('button', { onclick: testThisDevice }, 'Test this device')),
    h('div', { class: 'panel scroll' }, h('table', { class: 'data' }, h('thead', {}, head), h('tbody', {}, body)),
      rows.length ? null : h('p', { class: 'muted small' }, 'No clients.')),
    h('p', { class: 'muted small' }, 'IP addresses and names are learned from each client\'s own ARP and DHCP traffic, so a client may show no IP until it renews or talks to the network. PHY rate is towards / from the client. Airtime per MB is how long the radio spent on the client for each megabyte moved since it connected: slow, distant clients cost everyone else airtime. Click a client for its history. Wired devices are those on a node\'s edge ports (ports leading to neither your router nor another node); a device behind a switch shared with another node is not listed. Wired traffic is not counted per device; see the node\'s graphs for port totals.'),
    recentDevicesPanel(data, open),
    h('div', { class: 'panel' }, h('h3', {}, 'Recent roams'),
      roams.length ? h('table', {}, h('tbody', {}, roams.map((r) => h('tr', {},
        h('td', { class: 'small muted' }, new Date(r.at).toLocaleString()), h('td', {}, who(r.mac)),
        h('td', {}, `${r.from_name || short(r.from)} → ${r.to_name || short(r.to)}`)))))
        : h('p', { class: 'muted small' }, 'No roams recorded yet.')));
}

// Devices seen in the last two weeks that are not connected now, and how
// much room the history takes.
function recentDevicesPanel(data, open) {
  const dv = state.devices;
  if (!dv) return null;
  const now = new Set((data.clients || []).map((c) => c.mac));
  const away = dv.devices.filter((d) => !d.connected && !now.has(d.mac));
  const u = dv.usage || {};
  return h('div', { class: 'panel' }, h('h3', {}, 'Recently seen'),
    away.length ? h('table', { class: 'data' }, h('tbody', {}, away.slice(0, 50).map((d) => h('tr', { class: 'click' + (state.clientMac === d.mac ? ' sel' : ''), onclick: () => open(d) },
      h('td', {}, d.name || h('span', { class: 'mono' }, d.mac)),
      h('td', { class: 'small muted' }, fmtAgo(d.last)),
      h('td', { class: 'small' }, d.node_name || ''),
      h('td', { class: 'small' }, d.drops_24h ? h('span', { class: 'badge warn' }, `${d.drops_24h} drops`) : null)))))
      : h('p', { class: 'muted small' }, 'Every device seen recently is connected now.'),
    h('p', { class: 'muted small' }, `History covers ${u.devices || 0} device${u.devices === 1 ? '' : 's'} over the last ${u.days || 14} days and takes ${fmtBytes(u.bytes || 0)} of the primary's storage (limit ${fmtBytes(u.limit || 0)}). ` +
      'It records events and hourly summaries, not every reading, and the oldest days go first. It is kept on the primary: if another node takes over, its history starts from there.'));
}

// ------------------------------------------------------------------ graphs

function graphsTab() {
  const v = state.view;
  const g = state.graph;
  if (!g.node) g.node = v.self;
  const nodeSel = h('select', { onchange: async (e) => { g.node = e.target.value; renderPrimary(); await loadMetrics(); renderPrimary(); } },
    v.nodes.map((n) => h('option', { value: n.id, selected: n.id === g.node }, `${n.name}${n.online ? '' : ' (offline)'}`)));
  const rng = h('span', { class: 'seg' }, ['1h', '24h'].map((r) => h('button', {
    class: g.range === r ? 'on' : '',
    onclick: async () => { g.range = r; renderPrimary(); await loadMetrics(); renderPrimary(); },
  }, r === '1h' ? 'Last hour' : 'Last 24 hours')));
  const m = state.metrics[`${g.node}|${g.range}`];
  let body;
  if (!m) body = h('p', { class: 'muted' }, 'Loading…');
  else if (m.error) body = h('p', { class: 'error' }, m.error);
  else body = chartsFor(m, macNamesFromView(), routingMarks());
  return h('div', {},
    h('div', { class: 'toolbar' }, nodeSel, rng,
      h('span', { class: 'muted small' }, g.range === '1h' ? '10-second samples' : '1-minute averages')),
    body,
    h('p', { class: 'muted small' }, 'Each node keeps its own history in memory; it starts over when the node restarts.'));
}

// ------------------------------------------------------------------ events

function eventsTab() {
  const ev = state.events;
  if (!ev) return h('p', { class: 'muted' }, 'Loading…');
  return h('div', {},
    h('h2', {}, 'Events'),
    h('p', { class: 'muted small' }, 'Kept on the primary (last 200). With SNMP traps configured, each one is also sent as a notification.'),
    h('div', { class: 'panel scroll' }, ev.length ? eventRows(ev) : h('p', { class: 'muted small' }, 'Nothing has happened yet.')),
    h('div', { class: 'panel' },
      h('h3', {}, 'Troubleshooting'),
      h('p', { class: 'small' }, 'Download a bundle of every node\'s logs, system, network, Wi-Fi and mesh state and configuration, plus this network\'s events and clients, to read offline or send to someone. ',
        'Wi-Fi and mesh keys, passwords, SNMP passphrases and communities and private keys are replaced with <redacted> on each node before anything is sent. ',
        'Logs live in memory and start over when a node reboots.'),
      h('div', { class: 'btns' }, diagButton('all', 'Download logs from all nodes', renderPrimary))));
}

// ------------------------------------------------------------------ snmp

function snmpTab() {
  const c = state.view.cluster.snmp || {};
  const mark = () => { state.dirty = true; };
  const inp = (val, attrs) => h('input', { type: 'text', value: val || '', oninput: mark, ...attrs });
  const secret = (hasValue) => h('input', { type: 'password', autocomplete: 'new-password', oninput: mark,
    placeholder: hasValue ? 'unchanged (leave blank to keep)' : '8 to 64 characters' });
  const configured = !!c.user;
  const f = {
    enabled: h('input', { type: 'checkbox', checked: !!c.enabled, onchange: mark }),
    location: inp(c.location, { maxlength: 64 }), contact: inp(c.contact, { maxlength: 64 }),
    user: inp(c.user || 'trellis', { maxlength: 32 }),
    auth: secret(configured), priv: secret(configured),
    v2c: h('input', { type: 'checkbox', checked: !!c.v2c, onchange: mark }),
    community: h('input', { type: 'password', autocomplete: 'off', oninput: mark, placeholder: configured ? 'unchanged (leave blank to keep)' : 'not "public"' }),
    sources: h('textarea', { oninput: mark, placeholder: '192.168.1.10\n10.0.0.0/24' }, (c.sources || []).join('\n')),
    minTQ: h('input', { type: 'number', min: 0, max: 255, value: c.min_tq || '', placeholder: '150', oninput: mark }),
    minSig: h('input', { type: 'number', min: -100, max: -30, value: c.min_signal || '', placeholder: '-80', oninput: mark }),
  };
  const traps = (c.traps || []).map((t) => ({ ...t }));
  const trapBox = h('div', {});
  function drawTraps() {
    trapBox.replaceChildren(...traps.map((t, i) => h('div', { class: 'row' },
      h('div', {}, h('label', {}, 'Receiver'), h('input', { type: 'text', value: t.host, placeholder: 'zabbix.lan or 192.168.1.10', oninput: (e) => { t.host = e.target.value; mark(); } })),
      h('div', { style: 'flex:0 0 7rem' }, h('label', {}, 'Port'), h('input', { type: 'number', min: 1, max: 65535, value: t.port || 162, oninput: (e) => { t.port = parseInt(e.target.value || '162', 10); mark(); } })),
      h('div', { style: 'flex:0 0 8rem' }, h('label', {}, 'Version'), h('select', { onchange: (e) => { t.version = e.target.value; mark(); } },
        h('option', { value: 'v3', selected: t.version === 'v3' }, 'SNMPv3'), h('option', { value: 'v2c', selected: t.version === 'v2c' }, 'v2c'))),
      h('div', { style: 'flex:0 0 auto;align-self:flex-end' }, h('button', { class: 'danger', onclick: () => { traps.splice(i, 1); mark(); drawTraps(); } }, 'Remove')))));
    addTrap.disabled = traps.length >= 4;
  }
  const addTrap = h('button', { onclick: () => { traps.push({ host: '', port: 162, version: 'v3' }); mark(); drawTraps(); } }, 'Add receiver');
  drawTraps();
  const err = h('p', { class: 'error' });
  const testOut = h('p', { class: 'small' });
  const eid = c.engine_id ? '0x' + c.engine_id : '(generated when you save)';
  return h('div', {},
    h('div', { class: 'panel' },
      h('h3', {}, 'SNMP agent'),
      h('p', { class: 'muted small' }, 'Every node runs an SNMP agent with the standard MIBs (interfaces, CPU, memory, storage) plus TRELLIS-MIB: radios, mesh links, clients and, on the primary, every node. Poll each node at its own address.'),
      h('label', { class: 'inline' }, f.enabled, 'Enable SNMP on all nodes'),
      h('div', { class: 'row' }, h('div', {}, h('label', {}, 'Location'), f.location), h('div', {}, h('label', {}, 'Contact'), f.contact))),
    h('div', { class: 'panel' },
      h('h3', {}, 'SNMPv3 (authPriv, SHA-256 / AES-128)'),
      h('div', { class: 'row' },
        h('div', {}, h('label', {}, 'User'), f.user),
        h('div', {}, h('label', {}, 'Authentication passphrase'), f.auth),
        h('div', {}, h('label', {}, 'Privacy passphrase'), f.priv))),
    h('div', { class: 'panel' },
      h('h3', {}, 'SNMP v2c (optional, read-only)'),
      h('label', { class: 'inline' }, f.v2c, 'Allow v2c polling'),
      h('p', { class: 'muted small' }, 'Communities travel in clear text. Only the addresses or prefixes below may use it. The community is also used for v2c traps.'),
      h('div', { class: 'row' },
        h('div', {}, h('label', {}, 'Community'), f.community),
        h('div', {}, h('label', {}, 'Allowed sources (one per line)'), f.sources))),
    h('div', { class: 'panel' },
      h('h3', {}, 'Traps'),
      h('p', { class: 'muted small' }, 'Sent by the primary for node down/up, backhaul degraded/recovered, node joined/removed and primary changes.'),
      trapBox, h('div', { class: 'btns' }, addTrap),
      h('div', { class: 'row' },
        h('div', {}, h('label', {}, 'Backhaul degraded below TQ (0-255)'), f.minTQ),
        h('div', {}, h('label', {}, 'or below signal (dBm)'), f.minSig)),
      h('p', { class: 'muted small' }, 'A link has to stay below a threshold for 90 seconds before it counts.'),
      h('label', {}, 'v3 trap engine ID'), h('pre', { class: 'copy' }, eid),
      h('p', { class: 'muted small' }, 'For net-snmp snmptrapd (Zabbix), add to snmptrapd.conf:'),
      h('pre', { class: 'copy' }, `createUser -e ${c.engine_id ? '0x' + c.engine_id : '<engine id>'} ${c.user || '<user>'} SHA-256 <auth passphrase> AES <privacy passphrase>\nauthUser log,execute ${c.user || '<user>'} priv`)),
    err,
    h('div', { class: 'btns' },
      h('button', {
        class: 'primary',
        onclick: async () => {
          err.textContent = '';
          const body = {
            enabled: f.enabled.checked, location: f.location.value, contact: f.contact.value,
            user: f.user.value, auth_pass: f.auth.value, priv_pass: f.priv.value,
            v2c: f.v2c.checked, community: f.community.value, sources: f.sources.value.split('\n'),
            traps: traps.filter((t) => t.host.trim()),
            min_tq: parseInt(f.minTQ.value || '0', 10), min_signal: parseInt(f.minSig.value || '0', 10),
          };
          try { await api('PUT', '/api/snmp', body); state.dirty = false; toast('Saved; nodes are applying it'); refreshNow(); } catch (e) { err.textContent = e.message; }
        },
      }, 'Save'),
      h('button', {
        disabled: !c.enabled || !(c.traps || []).length,
        onclick: async () => {
          testOut.textContent = 'Sending…';
          try {
            const r = await api('POST', '/api/snmp/test');
            testOut.textContent = `Sent to ${r.sent} receiver(s).` + (r.errors.length ? ' Errors: ' + r.errors.join('; ') : '');
          } catch (e) { testOut.textContent = e.message; }
        },
      }, 'Send test trap'),
      h('a', { class: 'button', href: '/TRELLIS-MIB.txt' }, 'Download TRELLIS-MIB'),
      h('button', { onclick: () => { state.dirty = false; renderPrimary(); } }, 'Discard changes')),
    testOut);
}


function fmtAgoMs(ms) {
  const s = Math.round((ms || 0) / 1000);
  if (s < 5400) return `${Math.max(1, Math.round(s / 60))}m`;
  return `${Math.round(s / 3600)}h`;
}

// ------------------------------------------------------------------ firmware

function selfUpgrading() {
  const f = state.firmware;
  if (!f) return false;
  const me = (f.nodes || []).find((n) => n.node === f.self);
  return !!me && (me.state === 'installing' || me.state === 'rebooting');
}

// awaitReturn polls until the primary answers again after flashing itself.
function awaitReturn() {
  if (state.awaiting) return;
  state.awaiting = true;
  clearInterval(state.timer);
  setMain(h('div', { class: 'panel narrow' },
    h('h3', {}, 'This node is installing the new firmware'),
    h('p', {}, 'It reboots on its own. This page reloads when it is back, usually within three to five minutes.'),
    h('div', { class: 'progress' }, h('span', { style: 'width:100%' }))));
  let seenDown = false;
  const tick = setInterval(async () => {
    try {
      await fetch('/api/info', { cache: 'no-store' }).then((r) => { if (!r.ok) throw new Error(); });
      if (seenDown) { clearInterval(tick); location.reload(); }
    } catch (_) { seenDown = true; }
  }, 5000);
}

function upgradeBadge(st) {
  const cls = { done: 'ok', failed: 'bad', cancelled: '', skipped: 'warn', queued: '' }[st] ?? 'accent';
  return h('span', { class: 'badge ' + cls }, st);
}

function uploadFirmware(file) {
  state.upload = { name: file.name, loaded: 0, total: file.size, error: '' };
  renderPrimary();
  const xhr = new XMLHttpRequest();
  xhr.open('PUT', '/api/firmware?name=' + encodeURIComponent(file.name));
  xhr.setRequestHeader('X-Trellis', '1');
  xhr.setRequestHeader('Content-Type', 'application/octet-stream');
  xhr.upload.onprogress = (e) => {
    if (!e.lengthComputable || !state.upload) return;
    state.upload.loaded = e.loaded;
    const bar = $('#upbar');
    if (bar) bar.style.width = `${Math.round(e.loaded / e.total * 100)}%`;
  };
  xhr.onload = async () => {
    let msg = '';
    try { msg = JSON.parse(xhr.responseText).error || ''; } catch (_) { /* not JSON */ }
    state.upload = xhr.status === 200 ? null : { ...state.upload, error: msg || xhr.statusText };
    state.firmware = await api('GET', '/api/firmware');
    renderPrimary();
  };
  xhr.onerror = () => { state.upload = { ...state.upload, error: 'upload failed (connection lost)' }; renderPrimary(); };
  xhr.send(file);
}

function firmwareTab() {
  const v = state.view;
  const f = state.firmware;
  if (!f) return h('p', { class: 'muted' }, 'Loading…');
  if (selfUpgrading()) { setTimeout(awaitReturn, 0); }

  const versions = h('div', { class: 'panel scroll' },
    h('h3', {}, 'Installed'),
    h('table', {},
      h('thead', {}, h('tr', {}, ['Node', 'Trellis', 'OpenWrt', 'Status'].map((x) => h('th', {}, x)))),
      h('tbody', {}, v.nodes.map((n) => {
        const rep = n.report || {};
        const st = rep.status || {};
        return h('tr', {}, h('td', {}, n.name, n.primary ? h('span', { class: 'badge accent' }, 'primary') : null),
          h('td', { class: 'mono' }, rep.firmware || h('span', { class: 'muted' }, 'unknown')),
          h('td', { class: 'small' }, st.release || '-'),
          h('td', {}, n.online ? h('span', { class: 'badge ok' }, 'online') : h('span', { class: 'badge bad' }, 'offline')));
      }))),
    h('p', { class: 'muted small' }, 'Nodes on 0.2.0 or older show "unknown" and cannot be upgraded from here: upgrade those once by hand.'));

  const up = state.upload;
  const picker = h('input', { type: 'file', accept: '.bin', onchange: (e) => { if (e.target.files[0]) uploadFirmware(e.target.files[0]); } });
  const uploadPanel = h('div', { class: 'panel' },
    h('h3', {}, 'Upload firmware'),
    h('p', { class: 'muted small' }, 'Use the *-squashfs-sysupgrade.bin file from a Trellis release. The image must carry the Trellis build mark, and is checked by this node\'s own sysupgrade, before anything is installed.'),
    up ? [h('p', {}, `Uploading ${up.name}`),
      h('div', { class: 'progress' }, h('span', { id: 'upbar', style: `width:${up.total ? Math.round(up.loaded / up.total * 100) : 0}%` })),
      up.error ? [h('p', { class: 'error' }, up.error), h('button', { onclick: () => { state.upload = null; renderPrimary(); } }, 'OK')] : null]
      : (f.running ? h('p', { class: 'muted' }, 'An upgrade is running.')
        : f.scheduled_at ? h('p', { class: 'muted' }, 'An upgrade is scheduled. Cancel it to upload a different image.') : picker));

  const img = f.image;
  let imagePanel = null;
  if (img) {
    const i = img.info || {};
    const self = h('input', { type: 'checkbox', checked: true });
    imagePanel = h('div', { class: 'panel' },
      h('h3', {}, img.name, i.valid ? h('span', { class: 'badge ok' }, 'accepted for this board') : h('span', { class: 'badge bad' }, 'refused')),
      h('dl', { class: 'kv' },
        h('dt', {}, 'Size'), h('dd', {}, fmtBytes(img.size)),
        h('dt', {}, 'SHA-256'), h('dd', { class: 'mono wrap small' }, img.sha256),
        h('dt', {}, 'Trellis'), h('dd', { class: i.trellis ? '' : 'bad' }, i.trellis || 'none: not a Trellis build'),
        h('dt', {}, 'Build'), h('dd', {}, [i.dist, i.version, i.revision].filter(Boolean).join(' ') || '-'),
        h('dt', {}, 'Boards'), h('dd', {}, (i.devices || []).join(', ') || '-')),
      i.problem ? h('p', { class: 'error small' }, i.problem) : null,
      img.warning ? h('p', { class: 'notice small' }, img.warning) : null,
      (f.running || f.scheduled_at) ? null : [
        h('label', { class: 'inline' }, self, 'Upgrade this node (the primary) last'),
        h('p', { class: 'muted small' }, 'Members go one at a time, furthest from the wired network first, each keeping its settings. The next starts only when the previous one is back on the new firmware; a failure stops the rollout. Each node is offline for a few minutes, and nodes that reach the network through it lose connection meanwhile.'),
        whenPicker(f),
        h('div', { class: 'btns' },
          h('button', {
            class: 'primary', disabled: !i.valid,
            onclick: async () => {
              const plan = state.fwPlan || { when: 'now' };
              const body = { include_self: self.checked };
              if (plan.when === 'later') {
                const at = new Date(plan.at);
                if (isNaN(at) || at <= new Date()) { toast('Pick a time in the future'); return; }
                if (!confirm(`Upgrade the network at ${fmtWhen(at)}? Wi-Fi drops on each node while it installs.`)) return;
                body.at = at.toISOString();
              } else if (!confirm('Upgrade the network now? Wi-Fi drops on each node while it installs.')) return;
              try {
                state.firmware = await api('POST', '/api/firmware/upgrade', body);
                state.fwPlan = null; state.dirty = false;
                renderPrimary();
              } catch (e) { toast(e.message); }
            },
          }, (state.fwPlan && state.fwPlan.when === 'later') ? 'Schedule upgrade' : 'Start upgrade'),
          h('button', { onclick: async () => { await api('DELETE', '/api/firmware'); state.firmware = await api('GET', '/api/firmware'); renderPrimary(); } }, 'Discard image'))]);
  }

  let rollout = null;
  if ((f.nodes || []).length) {
    rollout = h('div', { class: 'panel scroll' },
      h('h3', {}, 'Rollout', f.running ? h('span', { class: 'badge accent' }, 'running') : null, f.cancelled ? h('span', { class: 'badge warn' }, 'cancel requested') : null),
      h('table', {},
        h('thead', {}, h('tr', {}, ['Node', 'State', 'Version', 'Detail'].map((x) => h('th', {}, x)))),
        h('tbody', {}, f.nodes.map((n) => h('tr', {},
          h('td', {}, n.name), h('td', {}, upgradeBadge(n.state)),
          h('td', { class: 'mono small' }, n.to ? `${n.from || '?'} → ${n.to}` : (n.from || '')),
          h('td', { class: 'small wrap' }, n.detail || ''))))),
      f.running ? h('div', { class: 'btns' }, h('button', {
        onclick: async () => { state.firmware = await api('POST', '/api/firmware/cancel'); renderPrimary(); },
      }, 'Stop after the current node')) : null);
  }
  let sched = null;
  if (f.scheduled_at) {
    const at = new Date(f.scheduled_at);
    sched = h('div', { class: 'panel' },
      h('h3', {}, 'Scheduled', h('span', { class: 'badge accent' }, fmtWhen(at))),
      h('p', {}, `The rollout starts in ${fmtDur(Math.max(0, Math.round((at - new Date(f.now)) / 1000)))}`,
        f.scheduled_self ? ', with this node (the primary) last.' : '. This node (the primary) is not included.'),
      clockNote(f),
      h('p', { class: 'muted small' }, 'The schedule is kept in memory with the image: if the primary reboots before then, nothing happens and you upload again. If the clock is off by more than an hour at that time, the rollout is skipped rather than run at the wrong time of day.'),
      h('div', { class: 'btns' }, h('button', {
        onclick: async () => { state.firmware = await api('POST', '/api/firmware/cancel'); renderPrimary(); },
      }, 'Cancel schedule')));
  }
  return h('div', {}, h('h2', {}, 'Firmware'), versions, sched, rollout, imagePanel, uploadPanel);
}

function fmtWhen(d) {
  return d.toLocaleString([], { weekday: 'short', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
}

// The primary's clock, next to anything scheduled against it.
function clockNote(f) {
  const node = new Date(f.now);
  const skew = Math.abs(node - new Date()) / 1000;
  const parts = [`This node's clock: ${node.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}`];
  if (skew > 120) parts.push(`, ${fmtDur(Math.round(skew))} off from this device's clock`);
  if (f.clock_synced) {
    parts.push(`, confirmed by NTP ${fmtDur(Math.max(0, Math.round((node - new Date(f.clock_checked_at)) / 1000)))} ago`);
  } else if (f.clock_checked_at) {
    parts.push(`; NTP has not confirmed it since ${new Date(f.clock_checked_at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}, so scheduled surveys wait`);
  } else {
    parts.push('; not yet confirmed by NTP, so scheduled surveys wait');
  }
  return h('p', { class: (skew > 120 || !f.clock_synced) ? 'notice small' : 'muted small' }, parts.join(''), '.');
}

// Next occurrence of hh:mm local time, as a datetime-local value.
function nextLocal(hh, mm) {
  const d = new Date();
  d.setHours(hh, mm, 0, 0);
  if (d <= new Date()) d.setDate(d.getDate() + 1);
  const p = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(hh)}:${p(mm)}`;
}

function whenPicker(f) {
  if (!state.fwPlan) state.fwPlan = { when: 'now', at: nextLocal(3, 0) };
  const plan = state.fwPlan;
  // The choice lives in state, so a refresh redraws it as it was; only
  // typing in the time field holds refreshes off, so focus is not lost.
  const radio = (val, label) => h('label', { class: 'inline' },
    h('input', { type: 'radio', name: 'fwwhen', checked: plan.when === val, onchange: () => { plan.when = val; renderPrimary(); } }), label);
  return h('div', { class: 'when' },
    radio('now', 'Now'), radio('later', 'Later'),
    plan.when === 'later' ? [
      h('input', { type: 'datetime-local', value: plan.at,
        oninput: (e) => { plan.at = e.target.value; state.dirty = true; }, onblur: () => { state.dirty = false; } }),
      h('button', { onclick: () => { plan.at = nextLocal(3, 0); state.dirty = false; renderPrimary(); } }, 'Tonight, 3:00'),
      clockNote(f)] : null);
}

boot();

// ------------------------------------------------------------------ radios

async function loadWifi() {
  try { state.wifi = await api('GET', '/api/wifi'); } catch (e) { state.wifi = { error: e.message }; }
  if (state.tab === 'radio') {
    try { state.routing = await api('GET', '/api/mesh/routing'); } catch (e) { state.routing = { error: e.message }; }
  }
}

function insightAction(a) {
  if (!a) return null;
  const go = (label, fn) => h('button', { onclick: fn }, label);
  if (a === 'survey') return go('Survey', () => openTab('radio'));
  if (a === 'plan' || a === 'backhaul') return go('Review', () => openTab('radio'));
  if (a === 'routing') return go('Routing', () => { state.radioFocus = 'routing'; openTab('radio'); });
  if (a === 'settings') return go('Settings', () => { state.radioFocus = 'settings'; openTab('radio'); });
  if (a === 'clients') return go('Clients', () => { state.clientKind = 'wifi'; state.clientSort = { key: 'signal', dir: 1 }; openTab('clients'); });
  if (a.startsWith('client:')) return go('Client', () => { state.clientMac = a.slice(7); openTab('clients'); });
  if (a.startsWith('node:')) return go('Node', () => { state.selNode = a.slice(5); openTab('overview'); });
  return null;
}

function insightsPanel(list, limit) {
  if (!list || !list.length) return null;
  const shown = limit ? list.slice(0, limit) : list;
  return h('div', { class: 'panel' }, h('h3', {}, 'Insights'),
    h('div', { class: 'insights' }, shown.map((i) => h('div', { class: 'insight ' + i.level },
      h('div', { class: 'body' }, h('div', { class: 'heading' }, i.title), i.detail ? h('div', { class: 'small muted' }, i.detail) : null),
      insightAction(i.action)))),
    limit && list.length > limit ? h('div', { class: 'btns' }, h('button', { onclick: () => openTab('radio') }, `All ${list.length} insights`)) : null);
}

// airBar shows a radio's busy share split into its own traffic and the rest.
// mesh is the estimated share of "other" that is the mesh's own nodes
// (backhaul radios only).
function airBar(u, mesh) {
  if (!u) return h('span', { class: 'muted small' }, 'measuring…');
  const self = Math.max(0, Math.min(100, u.self)), other = Math.max(0, Math.min(100 - self, u.other));
  const m = mesh === undefined || mesh === null ? null : Math.min(other, mesh);
  const title = m === null ? `${u.busy}% busy: ${u.self}% this radio, ${u.other}% other traffic and interference`
    : `${u.busy}% busy: ${u.self}% this radio, about ${Math.round(m)}% your other nodes on the shared backhaul channel, ${Math.round(other - m)}% outside the mesh`;
  return h('span', { class: 'air', title },
    h('span', { class: 'airbar' }, h('span', { class: 'own', style: `width:${self}%` }),
      m === null ? h('span', { class: 'oth', style: `width:${other}%` }) : [h('span', { class: 'mesh', style: `width:${m}%` }), h('span', { class: 'oth', style: `width:${other - m}%` })]),
    h('span', { class: 'small' }, `${Math.round(u.busy)}%`),
    h('span', { class: 'small muted' }, m === null ? ` (${Math.round(u.other)}% other)` : ` (${Math.round(other - m)}% outside the mesh)`));
}

// busyChart draws the busy share of each channel measured in the survey.
function busyChart(busy, current) {
  if (!busy || !busy.length) return null;
  const top = Math.min(100, Math.max(20, Math.ceil(Math.max(...busy.map((b) => b.busy)) / 10) * 10));
  const L = 30, W = L + Math.max(160, busy.length * 26), H = 60, bw = (W - L) / busy.length;
  return s('svg', { viewBox: `0 0 ${W} ${H + 14}`, width: W, height: H + 14, class: 'busy', role: 'img', 'aria-label': 'Busy share per channel' },
    s('text', { x: 0, y: 9, class: 'axis' }, `${top}%`), s('text', { x: 0, y: H, class: 'axis' }, '0%'),
    s('line', { x1: L, x2: W, y1: 1, y2: 1, class: 'grid' }),
    busy.flatMap((b, i) => {
      const x0 = L + i * bw;
      const bh = Math.max(1, Math.min(top, b.busy) / top * H);
      return [
        s('rect', { x: x0 + 2, y: H - bh, width: bw - 4, height: bh, rx: 2, fill: b.channel === current ? 'var(--accent)' : b.busy >= 40 ? 'var(--warn)' : 'var(--muted)' },
          s('title', {}, `channel ${b.channel}: ${b.busy}% busy`)),
        s('text', { x: x0 + bw / 2, y: H + 11, 'text-anchor': 'middle', class: 'axis' }, String(b.channel)),
      ];
    }));
}

function radioLabel(r) {
  return r.role === 'mesh' ? 'Backhaul' : bandName(r.band);
}

function nodeRadiosPanel(n) {
  const open = state.radioOpen[n.node];
  const rows = n.radios.map((r) => h('tr', {},
    h('td', {}, radioLabel(r)),
    h('td', {}, r.channel ? String(r.channel) : '-', r.width ? h('span', { class: 'small muted' }, ` · ${r.width} MHz`) : null, r.dfs ? h('span', { class: 'badge' }, 'DFS') : null,
      r.tx_power ? h('div', { class: 'small muted' }, `${Math.round(r.tx_power)} dBm${r.power_cap ? ` (capped at ${r.power_cap}${r.power_max ? `, full power ${r.power_max}` : ''})` : ''}`) : null,
      r.power_ignored ? h('span', { class: 'badge warn', title: 'The driver reports more than the configured cap; the planner leaves this radio alone' }, 'power not honoured') : null),
    h('td', {}, r.role === 'mesh' ? h('span', { class: 'muted' }, '-') : String(r.clients)),
    h('td', {}, airBar(r.util, r.mesh_other)),
    h('td', {}, r.error ? h('span', { class: 'error small', title: r.error }, 'scan failed')
      : r.busy || r.nets_all ? `${r.nets_all} network${r.nets_all === 1 ? '' : 's'}` : h('span', { class: 'muted small' }, 'not surveyed'))));
  const detail = open ? n.radios.filter((r) => r.busy || (r.nets && r.nets.length)).map((r) => h('div', { class: 'survey' },
    h('div', { class: 'heading' }, `${radioLabel(r)} survey`),
    busyChart(r.busy, r.channel),
    r.nets && r.nets.length ? h('table', { class: 'data' },
      h('thead', {}, h('tr', {}, ['Network', 'Channel', 'Width', 'Signal'].map((x) => h('th', {}, x)))),
      h('tbody', {}, r.nets.map((x) => h('tr', {},
        h('td', {}, x.ssid || h('span', { class: 'muted' }, 'hidden'), h('div', { class: 'small muted mono' }, x.bssid)),
        h('td', {}, String(x.channel)), h('td', {}, `${x.width} MHz`),
        h('td', {}, sigBar(x.signal), `${x.signal} dBm`)))))
      : h('p', { class: 'muted small' }, 'No other networks heard.'),
    r.nets_all > (r.nets || []).length ? h('p', { class: 'muted small' }, `Showing the ${r.nets.length} strongest of ${r.nets_all}.`) : null)) : null;
  return h('div', { class: 'panel' },
    h('h3', {}, n.name, n.online ? null : h('span', { class: 'badge bad' }, 'offline'),
      ...(n.radar || []).map((ch) => h('span', { class: 'badge warn', title: 'Radar was detected here; the planner avoids this channel for a week' }, `radar ch ${ch}`))),
    n.radios.length ? h('div', { class: 'scroll' }, h('table', { class: 'data' },
      h('thead', {}, h('tr', {}, ['Radio', 'Channel', 'Clients', 'Airtime busy', 'Last survey'].map((x) => h('th', {}, x)))),
      h('tbody', {}, rows))) : h('p', { class: 'muted small' }, 'No radio data.'),
    n.radios.some((r) => r.busy || (r.nets && r.nets.length))
      ? h('div', { class: 'btns' }, h('button', { onclick: () => { state.radioOpen[n.node] = !open; renderPrimary(); } }, open ? 'Hide survey' : 'Show survey'))
      : null,
    detail);
}

function surveyPanel(w) {
  const sv = w.survey;
  let status;
  if (sv.running) {
    status = h('p', {}, h('span', { class: 'badge accent' }, 'surveying'),
      ` ${sv.current ? `Scanning ${sv.current}` : 'Starting'} · ${sv.done} of ${sv.total} done`,
      sv.failed && sv.failed.length ? h('span', { class: 'small muted' }, ` · skipped: ${sv.failed.join(', ')}`) : null);
  } else {
    status = h('p', { class: 'small muted' }, sv.last && !sv.last.startsWith('0001') ? `Last survey ${new Date(sv.last).toLocaleString()}.` : 'No survey yet.');
  }
  return h('div', { class: 'panel' }, h('h3', {}, 'Channel survey'),
    h('p', { class: 'small muted' }, 'Each node in turn scans its client radios for a few seconds to see the networks around it and how busy each channel is. Clients may notice a short pause.',
      w.settings.scan_backhaul ? ' The backhaul radio is included, which interrupts that node\'s mesh links briefly.' : ''),
    status,
    h('div', { class: 'btns' }, h('button', {
      class: 'primary', disabled: sv.running,
      onclick: async () => { try { state.wifi = await api('POST', '/api/wifi/survey'); renderPrimary(); } catch (e) { toast(e.message); } },
    }, 'Survey now')));
}

function qualText(q) {
  if (!q) return '-';
  const parts = [`${q.networks} network${q.networks === 1 ? '' : 's'}${q.strong ? ` (${q.strong} strong)` : ''}`];
  if (q.busy) parts.push(`${q.busy}% busy`);
  if (q.shared) parts.push(`${q.shared} node${q.shared === 1 ? '' : 's'} sharing`);
  return parts.join(' · ');
}

function powerText(p) { return p ? `${p} dBm` : 'max'; }

function planPanel(w) {
  const p = w.plan;
  if (!p) return null;
  const all = p.moves || [];
  const moves = all.filter((m) => m.kind !== 'power');
  const power = all.filter((m) => m.kind === 'power');
  const dfs = moves.some((m) => m.dfs);
  return h('div', { class: 'panel' }, h('h3', {}, 'Channel plan', p.worth ? h('span', { class: 'badge warn' }, 'improvement found') : null),
    h('p', {}, p.summary),
    moves.length && power.length ? h('div', { class: 'heading' }, 'Channels') : null,
    moves.length ? h('div', { class: 'scroll' }, h('table', { class: 'data' },
      h('thead', {}, h('tr', {}, ['Node', 'Radio', 'Channel', 'Now', 'After'].map((x) => h('th', {}, x)))),
      h('tbody', {}, moves.map((m) => h('tr', {},
        h('td', {}, m.node_name), h('td', {}, bandName(m.band)),
        h('td', {}, `${m.from || 'auto'} → ${m.to}`, m.dfs ? h('span', { class: 'badge', title: 'Radar-shared channel: the radio listens for a minute before transmitting' }, 'DFS') : null),
        h('td', { class: 'small' }, qualText(m.before)), h('td', { class: 'small' }, qualText(m.after))))))) : null,
    power.length ? h('div', { class: 'heading' }, 'Transmit power') : null,
    power.length ? h('div', { class: 'scroll' }, h('table', { class: 'data' },
      h('thead', {}, h('tr', {}, ['Node', 'Radio', 'Power', 'Why'].map((x) => h('th', {}, x)))),
      h('tbody', {}, power.map((m) => h('tr', {},
        h('td', {}, m.node_name), h('td', {}, bandName(m.band)),
        h('td', {}, `${powerText(m.from_power)} → ${powerText(m.to_power)}`, m.max_power ? h('span', { class: 'small muted' }, ` (max ${m.max_power})`) : null),
        h('td', { class: 'small wrap' }, m.reason)))))) : null,
    power.length ? h('p', { class: 'small muted' }, 'Lower power shrinks the overlap between nodes that are close together, so clients let go of a far node sooner. It is never cut where a client with no closer node would drop below a usable signal. Power changes are made live.') : null,
    dfs ? h('p', { class: 'small muted' }, 'DFS channels are shared with radar. A radio moving onto one listens for about a minute before it transmits, and moves away by itself if radar appears. Automatic nightly changes never pick them.') : null,
    all.length && moves.length ? h('p', { class: 'small muted' }, 'Moves to a non-DFS channel are announced to connected clients, which follow without dropping. Other moves restart that radio for a few seconds.') : null,
    all.length ? h('div', { class: 'btns' },
      h('button', {
        class: 'primary',
        onclick: async () => {
          if (!confirm(`Apply ${all.length} radio change${all.length === 1 ? '' : 's'} now?`)) return;
          try { state.wifi = await api('POST', '/api/wifi/plan/apply'); toast('Applied; nodes are moving'); refreshNow(); } catch (e) { toast(e.message); }
        },
      }, 'Apply plan'),
      h('button', { onclick: async () => { try { state.wifi = await api('DELETE', '/api/wifi/plan'); renderPrimary(); } catch (e) { toast(e.message); } } }, 'Dismiss')) : null);
}

function backhaulPanel(w) {
  const b = w.backhaul;
  if (!b) return null;
  return h('div', { class: 'panel' }, h('h3', {}, 'Backhaul channel', b.worth ? h('span', { class: 'badge accent' }, 'suggestion') : null),
    h('p', {}, b.summary),
    b.worth ? h('div', { class: 'btns' }, h('button', {
      onclick: async () => {
        if (!confirm(`Move the backhaul from channel ${b.current} to ${b.best}? This is a staged change: members move first, then this node. The mesh is briefly interrupted.`)) return;
        try { state.wifi = await api('POST', '/api/wifi/backhaul/apply'); toast('Backhaul change started'); refreshNow(); } catch (e) { toast(e.message); }
      },
    }, `Move to channel ${b.best}`)) : null);
}

function outcomeBadge(o) {
  const m = { moved: ['moved', 'ok'], elsewhere: ['moved elsewhere', 'ok'], stayed: ['ignored', 'warn'], pending: ['asked', 'accent'], observed: ['would ask', ''], left: ['disconnected', ''] }[o] || [o, ''];
  return h('span', { class: 'badge ' + m[1] }, m[0]);
}

function steerRows(list, withClient) {
  return h('table', { class: 'data' }, h('tbody', {}, list.map((a) => h('tr', {},
    h('td', { class: 'small muted' }, new Date(a.at).toLocaleString()),
    withClient ? h('td', {}, h('a', { href: '#', onclick: (e) => { e.preventDefault(); state.clientMac = a.mac; openTab('clients'); } }, a.name || a.mac)) : null,
    h('td', {}, a.kind === 'band' ? `${bandName(a.from_band)} → ${bandName(a.to_band)} on ${a.from_name || nodeName(a.from_node)}`
      : `${a.from_name || nodeName(a.from_node)} → ${a.to_name || nodeName(a.to_node)}`),
    h('td', { class: 'small' }, `${a.signal} dBm → ≈ ${a.expected} dBm`),
    h('td', {}, outcomeBadge(a.outcome))))));
}

function steeringPanel(w) {
  const st = w.steering;
  const mode = { off: 'Off', observe: 'Observe only', on: 'On' }[w.mode];
  return h('div', { class: 'panel' }, h('h3', {}, 'Client steering', h('span', { class: 'badge ' + (w.mode === 'on' ? 'ok' : '') }, mode)),
    h('p', { class: 'small muted' }, w.mode === 'observe'
      ? 'Observe mode works out which clients it would ask to move, and records it, without asking them. It does ask sticky clients which nodes they can hear (an 802.11k measurement, which does not disturb them).'
      : w.mode === 'on' ? 'Sticky clients that support 802.11v are asked, politely, to move to a node they hear better. Nobody is disconnected; a client that ignores requests is left alone for a day.'
        : 'Steering is off.' + (w.roaming ? '' : ' Fast roaming (802.11k/v/r) is off too, and steering needs it.')),
    h('div', { class: 'tiles' },
      h('div', { class: 'tile' }, h('div', { class: 'lbl' }, 'Sticky now'), h('div', { class: 'big' }, String(st.sticky))),
      h('div', { class: 'tile' }, h('div', { class: 'lbl' }, w.mode === 'observe' ? 'Would ask (24 h)' : 'Asked (24 h)'), h('div', { class: 'big' }, String(w.mode === 'observe' ? st.observed : st.asked))),
      h('div', { class: 'tile' }, h('div', { class: 'lbl' }, 'Moved'), h('div', { class: 'big' }, String(st.moved))),
      h('div', { class: 'tile' }, h('div', { class: 'lbl' }, 'Ignored'), h('div', { class: 'big' }, String(st.stayed)), st.wont_steer ? h('div', { class: 'small muted' }, `${st.wont_steer} left alone for now`) : null)),
    w.recent.length ? h('div', { class: 'scroll' }, steerRows(w.recent, true)) : h('p', { class: 'muted small' }, 'No decisions yet.'));
}

function radioSettings(w) {
  const f = { ...w.settings, roaming: w.roaming };
  f.steer = f.steer || 'observe';
  const err = h('p', { class: 'error' });
  const mark = () => { state.dirty = true; };
  const tz = Intl.DateTimeFormat().resolvedOptions().timeZone || '';
  const chk = (k, label, help) => h('label', { class: 'inline block' }, h('input', { type: 'checkbox', checked: !!f[k], onchange: (e) => { f[k] = e.target.checked; mark(); } }), label,
    help ? h('div', { class: 'small muted' }, help) : null);
  const seg = h('span', { class: 'seg' }, [['off', 'Off'], ['observe', 'Observe'], ['on', 'On']].map(([k, label]) =>
    h('button', { type: 'button', class: f.steer === k ? 'on' : '', onclick: (e) => { f.steer = k; mark(); for (const b of e.target.parentNode.children) b.classList.toggle('on', b === e.target); } }, label)));
  const sticky = h('input', { type: 'number', min: -90, max: -60, value: f.sticky_dbm || -75, oninput: (e) => { f.sticky_dbm = parseInt(e.target.value || '0', 10); mark(); } });
  const nightlyOn = h('input', { type: 'checkbox', checked: !!f.survey_at, onchange: (e) => { f.survey_at = e.target.checked ? (time.value || '03:30') : ''; time.disabled = !e.target.checked; mark(); } });
  const time = h('input', { type: 'time', value: f.survey_at || '03:30', disabled: !f.survey_at, onchange: (e) => { if (nightlyOn.checked) f.survey_at = e.target.value; mark(); } });
  const panel = h('div', { class: 'panel', id: 'radio-settings' }, h('h3', {}, 'Settings'),
    chk('roaming', 'Fast roaming (802.11k/v/r)', 'Clients learn the other nodes and move between them without re-authenticating. Steering and neighbour lists need it.'),
    h('label', {}, 'Client steering'), seg,
    h('div', { class: 'row' },
      h('div', {}, h('label', {}, 'Sticky below (dBm)'), sticky),
      h('div', {}, h('label', {}, ' '), chk('band_steer', 'Band steering', 'Also nudge strong 2.4 GHz clients that can use 5 GHz.'))),
    h('label', {}, 'Nightly survey'),
    h('div', { class: 'row' }, h('div', {}, h('label', { class: 'inline' }, nightlyOn, 'Survey every night at')), h('div', {}, time)),
    h('p', { class: 'small muted' }, `Times are in ${tz || 'UTC'}. Needs the nodes' clocks set by NTP.`),
    chk('auto_apply', 'Apply clear improvements automatically', 'Only after a nightly survey, and never onto a DFS channel. Anything else waits for you.'),
    h('label', { class: 'inline block' }, h('input', { type: 'checkbox', checked: f.power !== 'off', onchange: (e) => { f.power = e.target.checked ? '' : 'off'; mark(); } }), 'Plan transmit power',
      h('div', { class: 'small muted' }, 'Surveys also propose lower power where nodes are close together. Off keeps whatever power is set now.')),
    chk('scan_backhaul', 'Include the backhaul radio in surveys', 'Needed for a backhaul channel suggestion. Interrupts each node\'s mesh links for a few seconds while it scans.'),
    err,
    h('div', { class: 'btns' },
      h('button', {
        class: 'primary',
        onclick: async () => {
          err.textContent = '';
          const body = { steer: f.steer, band_steer: !!f.band_steer, sticky_dbm: f.sticky_dbm === -75 ? 0 : f.sticky_dbm, survey_at: f.survey_at || '', tz: f.survey_at ? tz : '',
            auto_apply: !!f.auto_apply, scan_backhaul: !!f.scan_backhaul, roaming: !!f.roaming, power: f.power === 'off' ? 'off' : '' };
          try { state.wifi = await api('PUT', '/api/wifi', body); state.dirty = false; toast('Saved'); refreshNow(); } catch (e) { err.textContent = e.message; }
        },
      }, 'Save'),
      h('button', { onclick: () => { state.dirty = false; renderPrimary(); } }, 'Discard changes'),
      h('button', {
        onclick: async () => {
          if (!confirm('Return every client radio to full transmit power?')) return;
          try { state.wifi = await api('POST', '/api/wifi/power/reset'); toast('Power reset; nodes are applying it'); refreshNow(); } catch (e) { toast(e.message); }
        },
      }, 'Reset power to maximum')));
  return panel;
}

// One switch for every automatic radio and client action.
function handsOffPanel(w) {
  const on = !!(w.settings || {}).hands_off;
  return h('div', { class: 'panel' + (on ? ' notice' : '') },
    h('label', { class: 'inline block' },
      h('input', {
        type: 'checkbox', checked: on,
        onchange: async (e) => {
          try { state.wifi = await api('POST', '/api/wifi/handsoff', { on: e.target.checked }); toast(e.target.checked ? 'Hands off: Trellis changes nothing on its own' : 'Automation back on'); renderPrimary(); } catch (err) { toast(err.message); }
        },
      }),
      h('strong', {}, 'Hands off')),
    h('p', { class: 'small muted' }, 'Stops everything Trellis does to the radios and clients on its own: steering requests, client measurements, the nightly survey and its plan. ' +
      'Steering still shows what it would have done, and surveys or plans you start yourself still work. Turn it on to rule the automation in or out when something misbehaves.'));
}

// ------------------------------------------------------------------ mesh routing

const algo = (r) => (r === 'batman_v' ? 'BATMAN_V' : 'BATMAN_IV');

// routingPanel: the mesh's routing algorithm, what each node runs, a switch
// in progress, and a preview of each node's path to the uplink under each.
function routingPanel(rv) {
  if (!rv) return null;
  if (rv.error) return h('div', { class: 'panel', id: 'mesh-routing' }, h('h3', {}, 'Mesh routing'), h('p', { class: 'error' }, rv.error));
  const other = rv.routing === 'batman_v' ? 'batman_iv' : 'batman_v';
  const t = rv.trial;
  const left = t ? Math.max(0, Math.round((new Date(t.deadline) - Date.now()) / 1000)) : 0;
  const nodes = h('div', { class: 'small' }, rv.nodes.map((n) => {
    const ok = n.running === algo(rv.routing);
    return h('span', { class: 'badge ' + (!n.online ? '' : ok ? 'ok' : 'warn'), title: n.online ? '' : 'offline' },
      `${n.name}: ${n.running || (n.online ? 'unknown' : 'offline')}`);
  }));
  const pv = rv.preview;
  let preview = null;
  if (pv && pv.note) preview = h('p', { class: 'muted small' }, pv.note);
  else if (pv && pv.paths.length) {
    const fmtPath = (p, m) => (p && p.length ? `${p.join(' → ')} (≈${m ? mbps(m) : '?'} Mb/s)` : '-');
    const est = Object.entries(pv.basis || {}).map(([k, n]) => `${n} from ${k === 'batman_v' ? 'BATMAN_V' : k === 'rate' ? 'the last rate under traffic' : 'signal alone'}`).join(', ');
    preview = h('div', {},
      h('p', { class: 'small' }, rv.routing === 'batman_v'
        ? 'Paths to the wired uplink now, and what BATMAN_V picks from its own measurements.'
        : `Under BATMAN_V, ${pv.changes} of ${pv.paths.length} node${pv.paths.length === 1 ? '' : 's'} would reach the uplink (${pv.uplinks.join(', ')}) another way.`),
      h('table', {},
        h('thead', {}, h('tr', {}, h('th', {}, 'Node'), h('th', {}, 'Now'), h('th', {}, 'BATMAN_V'))),
        h('tbody', {}, pv.paths.map((p) => h('tr', { class: p.changed ? 'hl' : '' },
          h('td', {}, p.node), h('td', { class: 'small' }, fmtPath(p.now, p.now_mbps)),
          h('td', { class: 'small' }, fmtPath(p.v, p.v_mbps), p.changed ? h('span', { class: 'badge accent' }, 'changes') : null))))),
      h('p', { class: 'muted small' }, `Estimates: the weakest link of each path, halved at every node that forwards. Link figures: ${est || 'none'}. The real numbers come after the switch.`));
  }
  const last = rv.last ? h('p', { class: rv.last.ok ? 'notice small' : 'error small' },
    `${new Date(rv.last.at).toLocaleTimeString()}: ${rv.last.detail}`) : null;
  return h('div', { class: 'panel', id: 'mesh-routing' },
    h('h3', {}, 'Mesh routing', h('span', { class: 'badge accent' }, algo(rv.routing)), t ? h('span', { class: 'badge warn' }, 'switching') : null),
    h('p', { class: 'muted small' }, 'BATMAN_IV picks paths by packet delivery, so a weak direct link that rarely loses packets can win over a much faster two-hop path. BATMAN_V picks by estimated throughput. Switching is staged like a backhaul change: members first, then this node. Every node that is online must come back on the new algorithm within a few minutes, or the whole network switches back on its own.'),
    nodes,
    t ? h('p', { class: 'notice small' }, `Switching to ${algo(t.to)}: waiting for ${t.expect.length} member${t.expect.length === 1 ? '' : 's'}. Automatic switch back to ${algo(t.from)} in ${fmtDur(left)} if they do not all report.`) : null,
    last,
    preview,
    t ? null : h('div', { class: 'btns' }, h('button', {
      class: other === 'batman_v' ? 'primary' : '',
      onclick: async () => {
        const msg = other === 'batman_v'
          ? 'Switch the mesh to BATMAN_V (experimental)? Mesh-only nodes lose contact for a minute or two while the nodes switch. If any node that is online now does not come back on BATMAN_V within a few minutes, the network switches back to BATMAN_IV by itself.'
          : 'Switch the mesh back to BATMAN_IV? Mesh-only nodes lose contact for a minute or two while the nodes switch.';
        if (!confirm(msg)) return;
        try { state.routing = await api('PUT', '/api/mesh/routing', { routing: other }); toast('Routing switch started'); renderPrimary(); } catch (e) { toast(e.message); }
      },
    }, other === 'batman_v' ? 'Switch to BATMAN_V (experimental)' : 'Switch back to BATMAN_IV')));
}

function radioTab() {
  const w = state.wifi;
  if (!w) return h('p', { class: 'muted' }, 'Loading…');
  if (w.error) return h('p', { class: 'error' }, w.error);
  const out = h('div', {},
    handsOffPanel(w),
    insightsPanel(w.insights),
    planPanel(w),
    h('div', { class: 'grid2' }, surveyPanel(w), backhaulPanel(w)),
    routingPanel(state.routing),
    h('h2', {}, 'Radios'),
    h('div', { class: 'grid2' }, w.nodes.map(nodeRadiosPanel)),
    h('p', { class: 'small muted' }, 'Airtime busy is the share of time the channel was in use over the last 10 seconds: by this radio (blue), by everything else (amber): other networks and interference. On the backhaul every node hears the others talking on the shared channel; that part is estimated from what each node it hears sends, and shown in grey.'),
    steeringPanel(w),
    radioSettings(w));
  if (state.radioFocus === 'settings' || state.radioFocus === 'routing') {
    const id = state.radioFocus === 'routing' ? '#mesh-routing' : '#radio-settings';
    state.radioFocus = '';
    setTimeout(() => { const el = $(id); if (el) el.scrollIntoView({ behavior: 'smooth' }); }, 0);
  }
  return out;
}

// ------------------------------------------------------------------ client detail

async function loadClientDetail() {
  if (!state.clientMac) { state.clientDetail = null; state.deviceHist = null; return; }
  const mac = encodeURIComponent(state.clientMac);
  const [live, hist] = await Promise.allSettled([api('GET', `/api/clients/${mac}`), api('GET', `/api/devices/${mac}`)]);
  state.deviceHist = hist.status === 'fulfilled' ? hist.value : null;
  if (live.status === 'fulfilled') state.clientDetail = live.value;
  else if (state.deviceHist) state.clientDetail = { mac: state.clientMac, hostname: state.deviceHist.name, offline: true };
  else state.clientDetail = { error: live.reason.message, mac: state.clientMac };
}

async function loadDevices() {
  try { state.devices = await api('GET', '/api/devices'); } catch (e) { state.devices = null; }
}

// What happened to a device, in words.
function devEventText(e, nodes) {
  const nn = (id) => nodes[id] || nodeName(id) || short(id || '');
  const ft = e.ft ? ' · fast roaming' : '';
  const sig = e.signal ? `, ${e.signal} dBm` : '';
  switch (e.kind) {
    case 'connect': return `Connected to ${nn(e.node)} (${bandName(e.band)}${sig})${ft}`;
    case 'disconnect': return `Left ${nn(e.node)}${e.signal ? ` (last at ${e.signal} dBm)` : ''}`;
    case 'reconnect': return e.gap ? `Dropped off ${nn(e.node)} and was back after ${e.gap} s` : `Reconnected to ${nn(e.node)} (${bandName(e.band)})`;
    case 'roam': return `Roamed ${nn(e.from)} → ${nn(e.node)} (${bandName(e.band)}${sig})${ft}`;
    case 'band': return `Moved from ${bandName(e.from_band)} to ${bandName(e.band)} on ${nn(e.node)}`;
    case 'steer': return `Steering: ${e.detail}`;
  }
  return e.kind;
}

// Two weeks of hourly signal: the bar spans the hour's weakest and strongest
// reading, the dot is the mean, the colour is the node it was on.
function deviceHistChart(hd) {
  const hours = hd.hours || [];
  if (!hours.length) return h('p', { class: 'muted small' }, 'No hourly history yet: it builds up while the device is connected.');
  const now = Date.now() / 1000;
  const t0 = Math.min(hours[0].t, now - 24 * 3600);
  const span = Math.max(3600, now - t0);
  const W = 640, H = 140, pad = 30;
  const x = (t) => pad + (t - t0) / span * (W - pad - 6);
  const y = (v) => 6 + (-30 - Math.max(-95, Math.min(-30, v))) / 65 * (H - 24);
  const order = [];
  hours.forEach((hr) => { if (hr.node && !order.includes(hr.node)) order.push(hr.node); });
  const col = (id) => palette[Math.max(0, order.indexOf(id)) % palette.length];
  const bw = Math.max(1.5, (W - pad) / (span / 3600) - 0.5);
  const marks = hours.filter((hr) => hr.n > 0).map((hr) => {
    const cx = x(hr.t + 1800);
    return s('g', {},
      s('line', { x1: cx, x2: cx, y1: y(hr.sig_max), y2: y(hr.sig_min), stroke: col(hr.node), 'stroke-width': bw, 'stroke-opacity': 0.35 }),
      s('circle', { cx, cy: y(hr.avg), r: Math.min(2.5, bw), fill: col(hr.node) }),
      s('title', {}, `${new Date(hr.t * 1000).toLocaleString([], { weekday: 'short', hour: 'numeric' })}: ${hd.nodes[hr.node] || ''} ${bandName(hr.band)}, ` +
        `${hr.avg} dBm (${hr.sig_min} to ${hr.sig_max})` + (hr.roams ? `, ${hr.roams} roam${hr.roams > 1 ? 's' : ''}` : '') + (hr.drops ? `, ${hr.drops} drop${hr.drops > 1 ? 's' : ''}` : '')));
  });
  const days = [];
  for (let d = new Date(t0 * 1000); d.getTime() / 1000 < now; d.setDate(d.getDate() + 1)) {
    const mid = new Date(d); mid.setHours(0, 0, 0, 0);
    if (mid.getTime() / 1000 > t0) days.push(mid.getTime() / 1000);
  }
  const step = Math.ceil(days.length / 7);
  return h('div', {},
    s('svg', { viewBox: `0 0 ${W} ${H}`, width: W, height: H, class: 'chart sigchart', role: 'img', 'aria-label': 'Signal by hour, last two weeks' },
      [-40, -60, -75, -90].map((v) => [s('line', { x1: pad, x2: W, y1: y(v), y2: y(v), class: 'grid' }), s('text', { x: 2, y: y(v) + 3, class: 'axis' }, String(v))]).flat(),
      days.map((t, i) => [s('line', { x1: x(t), x2: x(t), y1: 6, y2: H - 18, class: 'grid' }),
        i % step === 0 ? s('text', { x: x(t) + 2, y: H - 4, class: 'axis' }, new Date(t * 1000).toLocaleDateString([], { month: 'short', day: 'numeric' })) : null]).flat(),
      marks),
    h('div', { class: 'legend small' }, order.map((id) => h('span', {}, h('span', { class: 'swatch', style: `background:${col(id)}` }), hd.nodes[id] || short(id)))));
}

function deviceHistPanel(hd) {
  if (!hd) return null;
  const all = state.histAll === hd.mac;
  const evs = all ? hd.events : hd.events.slice(0, 40);
  const facts = [];
  if (hd.drops_1h) facts.push(`${hd.drops_1h} drop${hd.drops_1h > 1 ? 's' : ''} in the last hour`);
  if (hd.drops_24h) facts.push(`${hd.drops_24h} in the last day`);
  if (hd.roams_24h) facts.push(`${hd.roams_24h} roam${hd.roams_24h > 1 ? 's' : ''} in the last day`);
  return [
    h('div', { class: 'heading' }, 'Last two weeks', h('span', { class: 'muted small' }, ` · first seen ${new Date(hd.first).toLocaleDateString()}`)),
    facts.length ? h('p', { class: 'small' }, facts.join(' · ')) : null,
    deviceHistChart(hd),
    h('table', { class: 'data' }, h('tbody', {}, evs.map((e) => h('tr', {},
      h('td', { class: 'small muted nowrap' }, new Date(e.at).toLocaleString([], { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' })),
      h('td', { class: 'small wrap' }, devEventText(e, hd.nodes)))))),
    hd.events.length > 40 ? h('button', { class: 'small', onclick: () => { state.histAll = all ? '' : hd.mac; renderPrimary(); } }, all ? 'Show fewer' : `Show all ${hd.events.length}`) : null,
  ];
}

function capBadges(c) {
  const k = c.caps;
  if (!k) return null;
  const b = [];
  if (k.he) b.push('Wi-Fi 6'); else if (k.vht) b.push('Wi-Fi 5'); else if (k.ht) b.push('Wi-Fi 4');
  if (k.streams) b.push(`${k.streams}×${k.streams}`);
  if (k.nr || k.beacon) b.push('11k');
  if (k.btm) b.push('11v');
  if (k.ft) b.push('11r');
  return b.map((x) => h('span', { class: 'badge' }, x));
}

function signalChart(samples) {
  if (!samples || samples.length < 2) return h('p', { class: 'muted small' }, 'Signal history builds up while the client is connected (one point a minute).');
  const t0 = new Date(samples[0].at).getTime(), t1 = new Date(samples[samples.length - 1].at).getTime();
  const W = 600, H = 120, pad = 30;
  const x = (t) => pad + (t - t0) / Math.max(1, t1 - t0) * (W - pad - 5);
  const y = (v) => 5 + (-30 - v) / 65 * (H - 20);
  const pts = samples.map((p) => `${x(new Date(p.at).getTime()).toFixed(1)},${y(Math.max(-95, Math.min(-30, p.signal))).toFixed(1)}`).join(' ');
  const changes = samples.filter((p, i) => i > 0 && (p.node !== samples[i - 1].node || p.band !== samples[i - 1].band));
  return s('svg', { viewBox: `0 0 ${W} ${H}`, width: W, height: H, class: 'chart sigchart', role: 'img', 'aria-label': 'Signal over time' },
    [-40, -60, -75, -90].map((v) => [s('line', { x1: pad, x2: W, y1: y(v), y2: y(v), class: 'grid' }), s('text', { x: 2, y: y(v) + 3, class: 'axis' }, String(v))]).flat(),
    changes.map((p) => s('line', { x1: x(new Date(p.at).getTime()), x2: x(new Date(p.at).getTime()), y1: 5, y2: H - 15, stroke: 'var(--accent)', 'stroke-dasharray': '3 3' },
      s('title', {}, `${new Date(p.at).toLocaleTimeString()}: now on ${nodeName(p.node)} ${bandName(p.band)}`))),
    s('polyline', { points: pts, fill: 'none', stroke: 'var(--ok)', 'stroke-width': 2 }),
    s('text', { x: pad, y: H - 2, class: 'axis' }, new Date(t0).toLocaleTimeString()),
    s('text', { x: W - 5, y: H - 2, class: 'axis', 'text-anchor': 'end' }, new Date(t1).toLocaleTimeString()));
}

function clientDetailPanel() {
  const d = state.clientDetail;
  if (!state.clientMac) return null;
  const close = h('button', { onclick: () => { state.clientMac = ''; state.clientDetail = null; renderPrimary(); } }, 'Close');
  if (!d) return h('div', { class: 'panel' }, h('p', { class: 'muted' }, 'Loading…'), close);
  if (d.error) return h('div', { class: 'panel' }, h('p', { class: 'error' }, d.error), close);
  const hd = state.deviceHist;
  if (d.offline) {
    return h('div', { class: 'panel' },
      h('h3', {}, hd.name || hd.mac, h('span', { class: 'badge' }, 'not connected'), hd.ft ? h('span', { class: 'badge' }, '11r') : null),
      h('dl', { class: 'kv' },
        h('dt', {}, 'MAC'), h('dd', { class: 'mono' }, hd.mac),
        h('dt', {}, 'Last seen'), h('dd', {}, `${fmtAgo(hd.last)}${hd.node_name ? ` on ${hd.node_name}` : ''}`)),
      deviceHistPanel(hd),
      h('div', { class: 'btns' }, close));
  }
  const st = d.steer || {};
  const title = d.hostname || d.mac;
  return h('div', { class: 'panel' },
    h('h3', {}, title, st.sticky ? h('span', { class: 'badge warn' }, 'sticky') : null, st.wont_steer ? h('span', { class: 'badge' }, 'ignores steering') : null, capBadges(d)),
    h('dl', { class: 'kv' },
      h('dt', {}, 'MAC'), h('dd', { class: 'mono' }, d.mac),
      d.ip ? [h('dt', {}, 'IP'), h('dd', {}, d.ip)] : null,
      d.node_name ? [h('dt', {}, 'Connected to'), h('dd', {}, d.wired ? `${d.node_name} · wired ${d.ifname}` : `${d.node_name} · ${d.ssid || ''} · ${bandName(d.band)}`)] : null,
      !d.wired && d.signal ? [h('dt', {}, 'Signal'), h('dd', {}, sigBar(d.signal), ` ${d.signal} dBm`)] : null,
      d.tx_rate ? [h('dt', {}, 'PHY rate'), h('dd', {}, `${Math.round(d.tx_rate)} / ${Math.round(d.rx_rate || 0)} Mb/s`)] : null,
      d.air_cost ? [h('dt', {}, 'Airtime cost'), h('dd', {}, `${Math.round(d.air_cost)} ms per MB`)] : null,
      st.target ? [h('dt', {}, 'Better node'), h('dd', {}, `${nodeName(st.target.node)} ${bandName(st.target.band)} at about ${st.target.signal} dBm`,
        h('span', { class: 'small muted' }, st.target.source === 'report' ? ' (as the client reports it)' : ' (as that node hears it)'))] : null,
      !d.wired ? [h('dt', {}, 'Steering'), h('dd', {}, st.steerable ? `supports 802.11v · asked ${st.asked || 0}, moved ${st.moved || 0}` : 'does not support 802.11v transition requests')] : null),
    !d.wired ? [h('div', { class: 'heading' }, 'Signal'), signalChart(st.signals)] : null,
    (st.attempts || []).length ? [h('div', { class: 'heading' }, 'Steering'), steerRows(st.attempts.map((a) => ({ ...a, from_name: nodeName(a.from_node), to_name: nodeName(a.to_node) })), false)] : null,
    hd ? deviceHistPanel(hd) : ((d.roams_log || []).length ? [h('div', { class: 'heading' }, 'Roams'), h('table', {}, h('tbody', {}, d.roams_log.slice(0, 20).map((r) => h('tr', {},
      h('td', { class: 'small muted' }, new Date(r.at).toLocaleString()), h('td', {}, `${r.from_name || short(r.from)} → ${r.to_name || short(r.to)}`)))))] : null),
    h('div', { class: 'btns' }, close));
}

// ------------------------------------------------------------------ history

async function loadHistory() {
  try { state.history = (await api('GET', '/api/history')).versions; } catch (e) { state.history = { error: e.message }; }
}

async function downloadExport() {
  try {
    const res = await fetch('/api/config/export', { credentials: 'same-origin', cache: 'no-store' });
    if (!res.ok) throw new Error((await res.json().catch(() => ({}))).error || res.statusText);
    const blob = await res.blob();
    const m = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') || '');
    const a = h('a', { href: URL.createObjectURL(blob), download: m ? m[1] : 'trellis-config.json' });
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 60000);
    toast(`Saved ${a.download}. It holds your Wi-Fi keys: keep it somewhere safe.`);
  } catch (e) { toast(e.message); }
}

// confirmChanges shows a preview of what a restore or import would change
// and applies it on confirmation.
function confirmChanges(title, preview, apply) {
  const ch = preview.changes || [];
  if (!ch.length) { toast('That would change nothing.'); return; }
  const shown = ch.slice(0, 25).join('\n') + (ch.length > 25 ? `\n… and ${ch.length - 25} more` : '');
  if (!confirm(`${title}\n\nThis changes:\n${shown}\n\nNodes keep their names and roster, and the admin password stays as it is. Apply?`)) return;
  apply();
}

function historyPanel() {
  const hs = state.history;
  const open = state.histOpen || {};
  const file = h('input', {
    type: 'file', accept: '.json,application/json', style: 'display:none',
    onchange: async (e) => {
      const f = e.target.files[0];
      e.target.value = '';
      if (!f) return;
      try {
        const text = await f.text();
        const p = await api('POST', '/api/config/import?dry=1', text);
        confirmChanges(`Import ${f.name}`, p, async () => {
          try { await api('POST', '/api/config/import', text); toast('Imported'); await loadHistory(); refreshNow(); } catch (err) { toast(err.message); }
        });
      } catch (err) { toast(err.message); }
    },
  });
  let body;
  if (!hs) body = h('p', { class: 'muted' }, 'Loading…');
  else if (hs.error) body = h('p', { class: 'error' }, hs.error);
  else {
    body = h('div', { class: 'scroll' }, h('table', { class: 'data' },
      h('thead', {}, h('tr', {}, ['Version', 'When', 'By', 'Changes', ''].map((x) => h('th', {}, x)))),
      h('tbody', {}, hs.map((e, i) => {
        const ch = e.changes || [];
        const many = ch.length > 3 && !open[e.version];
        return h('tr', {},
          h('td', {}, `v${e.version}`, i === 0 ? h('span', { class: 'badge ok' }, 'current') : null),
          h('td', { class: 'small' }, e.at && !e.at.startsWith('0001') ? new Date(e.at).toLocaleString() : h('span', { class: 'muted' }, 'before history')),
          h('td', { class: 'small' }, e.source),
          h('td', { class: 'small' },
            ch.length ? (many ? ch.slice(0, 3) : ch).map((c) => h('div', {}, c)) : h('span', { class: 'muted' }, i === hs.length - 1 ? 'starting point' : 'no visible change'),
            many ? h('a', { href: '#', onclick: (ev) => { ev.preventDefault(); state.histOpen = { ...open, [e.version]: true }; renderPrimary(); } }, `${ch.length - 3} more`) : null),
          h('td', {}, i === 0 ? null : h('button', {
            onclick: async () => {
              try {
                const p = await api('POST', `/api/history/${e.version}/restore?dry=1`);
                confirmChanges(`Restore v${e.version}`, p, async () => {
                  try { const r = await api('POST', `/api/history/${e.version}/restore`); toast(`Restored as v${r.applied}`); await loadHistory(); refreshNow(); } catch (err) { toast(err.message); }
                });
              } catch (err) { toast(err.message); }
            },
          }, 'Restore…')));
      }))));
  }
  return h('div', { class: 'panel' }, h('h3', {}, 'Configuration history'),
    h('p', { class: 'muted small' }, 'Every change to the network configuration, who or what made it, and what it changed. Restoring makes a new version with the old settings; nodes added since keep their place, and the admin password is not touched. Secrets are never shown, only that they changed.'),
    body,
    h('div', { class: 'btns' },
      h('button', { onclick: downloadExport }, 'Export configuration'),
      h('button', { onclick: () => file.click() }, 'Import…'), file),
    h('p', { class: 'muted small' }, 'An export is a full backup, including Wi-Fi and mesh keys and SNMP credentials. Import shows what would change before anything is applied.'));
}

// ------------------------------------------------------------------ alerts

async function loadAlerts() {
  try { state.alerts = await api('GET', '/api/alerts'); } catch (e) { state.alerts = { error: e.message }; }
}

const alertKinds = [
  ['ntfy', 'ntfy (phone push)', 'https://ntfy.sh/your-secret-topic'],
  ['discord', 'Discord webhook', 'https://discord.com/api/webhooks/…'],
  ['slack', 'Slack-style webhook', 'https://hooks.slack.com/services/…'],
  ['webhook', 'JSON webhook', 'https://example.com/trellis'],
];

function newAlertID() {
  return Math.random().toString(36).slice(2, 10);
}

async function saveAlertTargets(list) {
  const clean = list.map(({ status, ...t }) => t);
  state.alerts = await api('PUT', '/api/alerts', { targets: clean });
}

function alertForm(av, t) {
  const f = { ...t, events: t.events && t.events.length ? [...t.events] : [...av.defaults] };
  const err = h('p', { class: 'error' });
  const kind = h('select', { onchange: (e) => { f.kind = e.target.value; url.placeholder = alertKinds.find((k) => k[0] === f.kind)[2]; } },
    alertKinds.map(([k, label]) => h('option', { value: k, selected: f.kind === k }, label)));
  const url = h('input', { type: 'url', value: f.url || '', placeholder: alertKinds.find((k) => k[0] === (f.kind || 'ntfy'))[2], oninput: (e) => { f.url = e.target.value.trim(); } });
  const name = h('input', { value: f.name || '', maxlength: 40, oninput: (e) => { f.name = e.target.value; } });
  const token = h('input', { type: 'password', value: f.token || '', autocomplete: 'off', oninput: (e) => { f.token = e.target.value; } });
  const evs = h('div', { class: 'evgrid' }, av.events.map((k) => h('label', { class: 'inline' },
    h('input', { type: 'checkbox', checked: f.events.includes(k), onchange: (e) => { f.events = e.target.checked ? [...f.events, k] : f.events.filter((x) => x !== k); } }),
    av.titles[k] || k)));
  const body = () => {
    const out = { id: f.id, name: f.name.trim(), kind: f.kind, url: f.url, events: f.events, disabled: !!f.disabled };
    if (f.kind === 'ntfy' && f.token) out.token = f.token;
    return out;
  };
  return h('div', { class: 'panel' }, h('h3', {}, t.url ? `Edit ${t.name || t.kind}` : 'New alert target'),
    h('div', { class: 'row' }, h('div', {}, h('label', {}, 'Name'), name), h('div', {}, h('label', {}, 'Service'), kind)),
    h('label', {}, 'URL'), url,
    h('p', { class: 'muted small' }, 'ntfy: install the ntfy app, subscribe to a hard-to-guess topic, and paste its URL here (ntfy.sh or your own server). Discord: channel settings → Integrations → Webhooks. The URL is a secret: anyone with it can post to you.'),
    h('label', {}, 'ntfy access token (optional, for protected topics)'), token,
    h('label', {}, 'Send'), evs,
    err,
    h('div', { class: 'btns' },
      h('button', {
        class: 'primary',
        onclick: async () => {
          err.textContent = '';
          const list = (av.targets || []).filter((x) => x.id !== f.id).concat([body()]);
          try { await saveAlertTargets(list); state.alertEdit = null; state.dirty = false; toast('Saved'); renderPrimary(); } catch (e) { err.textContent = e.message; }
        },
      }, 'Save'),
      h('button', {
        onclick: async () => {
          err.textContent = '';
          try { await api('POST', '/api/alerts/test', body()); toast('Test sent'); } catch (e) { err.textContent = `Test failed: ${e.message}`; }
        },
      }, 'Send test'),
      h('button', { onclick: () => { state.alertEdit = null; state.dirty = false; renderPrimary(); } }, 'Cancel')));
}

function alertsTab() {
  const av = state.alerts;
  if (!av) return h('p', { class: 'muted' }, 'Loading…');
  if (av.error) return h('p', { class: 'error' }, av.error);
  if (state.alertEdit) { state.dirty = true; return alertForm(av, state.alertEdit); }
  const rows = av.targets.map((t) => {
    const st = t.status || {};
    let health;
    if (t.disabled) health = h('span', { class: 'badge' }, 'paused');
    else if (st.last_error && (!st.last_ok || st.last_fail > st.last_ok)) health = h('span', { class: 'badge bad', title: st.last_error }, 'failing');
    else if (st.last_ok) health = h('span', { class: 'badge ok' }, `ok ${fmtAgo(st.last_ok)}`);
    else health = h('span', { class: 'badge' }, 'nothing sent yet');
    const evs = t.events && t.events.length ? t.events : av.defaults;
    return h('div', { class: 'panel' },
      h('h3', {}, t.name || t.kind, health),
      h('p', { class: 'small muted' }, `${alertKinds.find((k) => k[0] === t.kind)[1]} · ${evs.map((k) => av.titles[k] || k).join(', ')}`),
      st.last_error ? h('p', { class: 'small error' }, `Last error: ${st.last_error}`) : null,
      h('p', { class: 'small muted' }, `Sent ${st.sent || 0}${st.failed ? ` · gave up on ${st.failed}` : ''}${st.queued ? ` · ${st.queued} waiting` : ''}${st.dropped ? ` · ${st.dropped} dropped` : ''}`),
      h('div', { class: 'btns' },
        h('button', { onclick: () => { state.alertEdit = { ...t }; renderPrimary(); } }, 'Edit'),
        h('button', { onclick: async () => { try { await api('POST', '/api/alerts/test', { id: t.id }); toast('Test sent'); await loadAlerts(); renderPrimary(); } catch (e) { toast(`Test failed: ${e.message}`); } } }, 'Send test'),
        h('button', { onclick: async () => { try { await saveAlertTargets(av.targets.map((x) => (x.id === t.id ? { ...x, disabled: !x.disabled } : x))); renderPrimary(); } catch (e) { toast(e.message); } } }, t.disabled ? 'Resume' : 'Pause'),
        h('button', { class: 'danger', onclick: async () => { if (!confirm(`Remove ${t.name || t.kind}?`)) return; try { await saveAlertTargets(av.targets.filter((x) => x.id !== t.id)); renderPrimary(); } catch (e) { toast(e.message); } } }, 'Remove')));
  });
  return h('div', {},
    h('div', { class: 'panel' }, h('h3', {}, 'Alerts'),
      h('p', { class: 'muted small' }, 'Send events to your phone (ntfy), a Discord or Slack channel, or any web service. The primary sends them; if it fails over, the new primary takes over. Failed sends are retried for about 45 minutes, and each target gets at most 30 alerts an hour so a flapping node can\'t flood you.'),
      av.targets.length < 8 ? h('div', { class: 'btns' }, h('button', { class: 'primary', onclick: () => { state.alertEdit = { id: newAlertID(), kind: 'ntfy', name: '' }; renderPrimary(); } }, 'Add alert target')) : null),
    av.targets.length ? rows : h('p', { class: 'muted' }, 'No alert targets yet.'),
    h('p', { class: 'muted small' }, 'SNMP traps are separate and set up under SNMP.'));
}
