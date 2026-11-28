/* TerrariaSync web UI */
const $ = (s) => document.querySelector(s);
const $$ = (s) => [...document.querySelectorAll(s)];

let S = null;
let activeTab = 'play';
let lastSeq = 0;
let logStarted = false;
let versionsData = null;

const NPT = new Intl.DateTimeFormat('en-US', {
  timeZone: 'Asia/Kathmandu',
  month: 'short', day: 'numeric', year: 'numeric',
  hour: 'numeric', minute: '2-digit',
});

function when(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '—';
  return NPT.format(d) + ' NPT';
}

function rel(iso) {
  if (!iso) return '';
  const d = new Date(iso).getTime();
  if (isNaN(d)) return '';
  const s = Math.round((Date.now() - d) / 1000);
  if (s < 60) return 'just now';
  if (s < 3600) return Math.floor(s / 60) + ' min ago';
  if (s < 86400) return Math.floor(s / 3600) + ' h ago';
  return Math.floor(s / 86400) + ' d ago';
}

function bytes(n) {
  if (!n || n < 0) return '—';
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0, v = n;
  while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
  return (i === 0 ? v : v.toFixed(1)) + ' ' + u[i];
}

function esc(s) {
  return String(s == null ? '' : s)
    .replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;').replaceAll("'", '&#39;');
}

async function api(path, opts = {}) {
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json' },
    cache: 'no-store',
    ...opts,
  });
  let data = null;
  try { data = await res.json(); } catch (_) {}
  if (!res.ok) throw new Error((data && data.error) || ('HTTP ' + res.status));
  return data || {};
}

let toastTimer = null;
function toast(msg, kind = '') {
  const t = $('#toast');
  t.textContent = msg;
  t.className = 'toast ' + kind;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.classList.add('hidden'), kind === 'error' ? 7000 : 3500);
}

/* ------------------------------------------------------------- rendering */

const PHASES = {
  idle: 'Ready',
  syncing: 'Syncing with the cloud…',
  starting: 'Starting the server…',
  running: 'Server running',
  stopping: 'Saving the world…',
  uploading: 'Uploading…',
  restoring: 'Restoring a backup…',
  error: 'Something went wrong',
};

function render() {
  if (!S) return;
  const s = S;
  const cfg = s.config || {};

  document.title = s.running ? '● TerrariaSync — running' : 'TerrariaSync';
  $('#worldName').textContent = cfg.worldName
    ? `${cfg.worldName} · port ${s.join.port}`
    : 'not configured yet';

  /* status */
  const dot = $('#dot');
  dot.className = 'dot';
  if (s.phase === 'error') dot.classList.add('err');
  else if (s.busy) dot.classList.add('busy');
  else if (s.running) dot.classList.add('on');

  $('#phaseText').textContent = PHASES[s.phase] || s.phase;
  $('#uptime').textContent = s.running ? 'up ' + fmtDuration(s.uptimeSec) : '';
  $('#phaseHint').textContent = s.message || (s.lastError ? s.lastError : '');

  /* transfer progress (upload / download) */
  const x = s.transfer || {};
  const xEl = $('#xfer');
  if (x.active && x.total > 0) {
    xEl.classList.remove('hidden');
    $('#xferLabel').textContent = x.direction === 'download' ? 'Downloading the world' : 'Uploading the world';
    $('#xferPct').textContent = (x.percent || 0) + '%';
    $('#xferFill').style.width = Math.max(1, Math.min(100, x.percent || 0)) + '%';
    $('#xferBytes').textContent = (x.bytes > 0 ? bytes(x.bytes) : '0 B') + ' of ' + bytes(x.total);
    $('#xferSpeed').textContent = x.speed > 0 ? bytes(x.speed) + '/s' : 'measuring…';
    $('#xferEta').textContent = x.eta >= 0 ? fmtDuration(x.eta) + ' left' : '';
  } else {
    xEl.classList.add('hidden');
  }

  /* main button */
  const btn = $('#startStop');
  btn.classList.toggle('stop', !!s.running);
  btn.disabled = !!s.busy;
  if (s.running) btn.textContent = s.busy ? 'Saving…' : 'Stop server';
  else if (s.busy) btn.textContent = PHASES[s.phase] || 'Working…';
  else btn.textContent = 'Start server';

  $('#offlineStart').classList.toggle(
    'hidden',
    !(!s.running && !s.busy && (s.cloud.error || !s.cloud.configured))
  );

  /* local / cloud chips */
  const local = s.local || {};
  const lv = local.version > 0 ? 'v' + local.version : 'v—';
  $('#localVer').textContent = lv;
  const flag = $('#localFlag');
  if (local.dirty) {
    flag.textContent = 'unsynced';
    flag.className = 'flag dirty';
  } else {
    flag.textContent = 'in sync';
    flag.className = 'flag clean';
  }
  $('#localMeta').textContent = local.exists
    ? `${bytes(local.size)} · changed ${rel(local.modTimeUtc)}`
    : 'world file not found';

  const cloud = s.cloud || {};
  $('#cloudVer').textContent = cloud.version > 0 ? 'v' + cloud.version : '—';
  $('#cloudMeta').textContent = cloud.error
    ? cloud.error
    : cloud.version > 0
      ? `${cloud.by || '?'} · ${when(cloud.atUtc)}`
      : 'no world uploaded yet';

  /* cloud badge */
  const badge = $('#cloudBadge');
  badge.className = 'badge';
  if (s.busy) { badge.classList.add('busy'); badge.textContent = PHASES[s.phase] || 'working…'; }
  else if (cloud.error) { badge.classList.add('err'); badge.textContent = 'cloud error'; }
  else if (!cloud.configured) { badge.classList.add('err'); badge.textContent = 'cloud not set up'; }
  else if (cloud.version > 0) { badge.classList.add('ok'); badge.textContent = 'cloud v' + cloud.version; }
  else { badge.textContent = 'cloud empty'; }

  /* players */
  const players = $('#players');
  if (!s.running) {
    players.innerHTML = '<span class="hint">Server isn\'t running.</span>';
  } else if (!s.players || s.players.length === 0) {
    players.innerHTML = '<span class="hint">No players yet — share the join address.</span>';
  } else {
    players.innerHTML = s.players.map(p => `<span class="player">${esc(p)}</span>`).join('');
  }

  /* join */
  const join = s.join || {};
  $('#joinAddr').textContent = join.address || '—';
  const jh = $('#joinHint');
  if (join.zeroTier && join.zeroTier.length) {
    jh.textContent = 'ZeroTier address detected. In Terraria: Multiplayer → Join via IP, then paste this.';
  } else if (join.ips && join.ips.length) {
    jh.textContent = 'ZeroTier adapter not detected. Other addresses: ' + join.ips.join(', ');
  } else {
    jh.textContent = 'No network address found. Is ZeroTier connected?';
  }

  /* world card */
  $('#worldFile').textContent = s.paths.worldFile || '—';
  $('#worldFile').title = s.paths.worldFile || '';
  $('#worldSize').textContent = bytes(local.size);
  $('#worldHash').textContent = local.shortHash || '—';

  /* quick actions */
  $('#syncBtn').disabled = !!s.busy || !!s.running;
  $('#backupBtn').disabled = !!s.busy || !cloud.configured || !cloud.version;
  const st = s.state || {};
  const bits = [];
  if (st.lastUploadUtc) bits.push('last upload ' + rel(st.lastUploadUtc));
  if (st.lastDownloadUtc) bits.push('last download ' + rel(st.lastDownloadUtc));
  $('#lastSync').textContent = bits.length ? bits.join(' · ') : 'Not synced yet.';

  /* banners */
  const setupNeeded = !cfg.serverExe || !local.exists;
  $('#setupBar').classList.toggle('hidden', !setupNeeded);
  const cloudBroken = !!(cloud.error || !cloud.configured);
  $('#cloudBar').classList.toggle('hidden', !cloudBroken);
  if (cloudBroken) {
    $('#cloudBarText').textContent = cloud.error || 'Cloud storage is not connected yet.';
  }

  const lock = s.lock;
  const lockBar = $('#lockBar');
  if (lock && !lock.mine && !lock.stale) {
    lockBar.classList.remove('hidden');
    $('#lockText').textContent = `${lock.owner} appears to be hosting right now (last heartbeat ${rel(lock.heartbeatUtc)}). If they're still playing, stop their server first — otherwise this PC's world becomes the newest version.`;
  } else {
    lockBar.classList.add('hidden');
  }
}

function fmtDuration(sec) {
  if (!sec || sec < 0) return '0m';
  const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60);
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m`;
  return `${sec}s`;
}

/* ---------------------------------------------------------------- polling */

let wasOffline = false;
async function poll() {
  try {
    S = await api('/api/status');
    if (wasOffline) { wasOffline = false; toast('Reconnected to TerrariaSync.', 'ok'); }
    $('#offlineBar').classList.add('hidden');
    render();
    if (activeTab === 'settings' && !settingsFilled) fillSettings();
  } catch (e) {
    if (!wasOffline) { wasOffline = true; $('#offlineBar').classList.remove('hidden'); }
  }
}

async function pollLog() {
  try {
    const first = !logStarted;
    const r = await api('/api/log?since=' + (first ? 0 : lastSeq));
    logStarted = true;
    if (!r.lines || !r.lines.length) return;
    const pre = $('#log');
    const stick = $('#autoScroll').checked || atBottom(pre);
    let lines = r.lines;
    if (first && lines.length > 400) lines = lines.slice(lines.length - 400);
    for (const ln of lines) {
      if (ln.seq > lastSeq) lastSeq = ln.seq;
      appendLog(pre, ln);
    }
    while (pre.childElementCount > 2500) pre.removeChild(pre.firstElementChild);
    if (stick) pre.scrollTop = pre.scrollHeight;
  } catch (_) {}
}

function atBottom(el) {
  return el.scrollHeight - el.scrollTop - el.clientHeight < 60;
}

function appendLog(pre, ln) {
  const text = ln.text || '';
  const last = pre.lastElementChild;
  if (ln.level === 'progress') {
    const phase = progressPhase(text);
    if (last && last.dataset.phase === phase) {
      last.textContent = text;
      return;
    }
  }
  const div = document.createElement('div');
  div.className = 'l-' + (ln.level || 'info');
  div.textContent = text;
  if (ln.level === 'progress') div.dataset.phase = progressPhase(text);
  pre.appendChild(div);
}

function progressPhase(text) {
  return text.replace(/[:\s]+\d{1,3}%$/, '');
}

/* ------------------------------------------------------------- versions */

async function loadVersions() {
  try {
    const v = await api('/api/versions');
    versionsData = v;
    renderVersions(v);
    renderBackups(v);
  } catch (e) {
    $('#versionsBody').innerHTML = `<div class="hint">${esc(e.message)}</div>`;
  }
}

function renderVersions(v) {
  const body = $('#versionsBody');
  const initBtn = $('#initCloudBtn');
  initBtn.classList.toggle('hidden', !!v.initialized || !S);

  if (!v.initialized) {
    body.innerHTML = `<div class="hint">The cloud doesn't hold a world yet. Start the server once (or press <b>Initialize cloud from this PC</b>) to upload v1.</div>`;
    return;
  }

  const map = new Map();
  (v.history || []).forEach(h => map.set(h.version, h));
  if (v.current) {
    map.set(v.current.version, {
      version: v.current.version,
      atUtc: v.current.atUtc,
      by: v.current.by,
      size: v.current.size,
      sha256: v.current.hash,
      note: 'current cloud copy',
      current: true,
    });
  }
  const rows = [...map.values()].sort((a, b) => b.version - a.version);
  const nick = (S && S.config && S.config.nickname) || '';

  body.innerHTML = rows.map(r => `
    <div class="vrow ${r.current ? 'current' : ''}">
      <div class="vver">v${r.version}</div>
      <div class="vmain">
        <div>${esc(r.by || 'unknown')}${r.by === nick ? ' <span class="tag you">you</span>' : ''}</div>
        <div class="vmeta">${when(r.atUtc)} · ${rel(r.atUtc)} · ${bytes(r.size)}${r.note ? ' · ' + esc(r.note) : ''} · ${esc((r.sha256 || '').slice(0, 10))}</div>
      </div>
      <div class="vside">${r.current ? '<span class="tag you">current</span>' : ''}</div>
    </div>
  `).join('') || '<div class="hint">No versions recorded yet.</div>';
}

function renderBackups(v) {
  const body = $('#backupsBody');
  const backups = (v && v.backups) || [];
  if (!backups.length) {
    body.innerHTML = '<div class="hint">No backups yet. Automatic backups appear here every few versions, and you can make one any time.</div>';
  } else {
    body.innerHTML = backups.slice()
      .sort((a, b) => new Date(b.atUtc) - new Date(a.atUtc))
      .map(b => {
      const auto = b.kind === 'auto';
      const title = auto ? `v${b.version} automatic backup` : `Manual backup${b.label ? ' — ' + esc(b.label) : ''}`;
      return `
      <div class="vrow">
        <div class="vver">${auto ? 'v' + b.version : '📦'}</div>
        <div class="vmain">
          <div>${title}</div>
          <div class="vmeta">${when(b.atUtc)} · ${rel(b.atUtc)} · ${esc(b.by || '')} · ${bytes(b.size)} · <span class="mono">${esc(b.name)}</span></div>
        </div>
        <div class="vside">
          <span class="tag ${auto ? 'auto' : 'manual'}">${auto ? 'auto' : 'manual'}</span>
          <button class="small" data-restore="${esc(b.name)}">Restore</button>
        </div>
      </div>`;
    }).join('');
  }

  const used = (S && S.cloud && S.cloud.used) || 0;
  const total = (S && S.cloud && S.cloud.total) || 0;
  const wrap = $('#usageWrap');
  if (total > 0) {
    wrap.classList.remove('hidden');
    $('#usageFill').style.width = Math.min(100, (used / total) * 100).toFixed(1) + '%';
    $('#usageText').textContent = `Google Drive: ${bytes(used)} used of ${bytes(total)} (${bytes(total - used)} free)`;
  } else {
    wrap.classList.add('hidden');
  }
}

/* ------------------------------------------------------------- settings */

let settingsFilled = false;

function fillSettings() {
  if (!S) return;
  const c = S.config || {};
  $('#s_nickname').value = c.nickname || '';
  $('#s_serverExe').value = c.serverExe || '';
  $('#s_worldDir').value = c.worldDir || '';
  $('#s_worldName').value = c.worldName || '';
  $('#s_port').value = c.port || 7777;
  $('#s_maxPlayers').value = c.maxPlayers || 8;
  $('#s_password').value = c.password || '';
  $('#s_motd').value = c.motd || '';
  $('#s_autosave').value = c.autosaveMin || 3;
  $('#s_extraArgs').value = (c.extraArgs || []).join(' ');
  $('#s_cloudBackend').value = c.cloudBackend || 'rclone';
  $('#s_rcloneExe').value = c.rcloneExe || '';
  $('#s_rcloneRemote').value = c.rcloneRemote || '';
  $('#s_localCloudDir').value = c.localCloudDir || '';
  $('#s_backupEvery').value = c.backupEvery || 5;
  $('#s_listenAddr').value = c.listenAddr || '127.0.0.1:8720';
  $('#s_openBrowser').checked = !!c.openBrowser;
  $('#p_config').textContent = (S.paths && S.paths.config) || '';
  $('#p_logs').textContent = (S.paths && S.paths.logs) || '';
  settingsFilled = true;
}

function val(id) { return $(id).value.trim(); }

async function saveSettings() {
  const cfg = {
    nickname: val('#s_nickname'),
    serverExe: val('#s_serverExe'),
    worldDir: val('#s_worldDir'),
    worldName: val('#s_worldName'),
    port: Number(val('#s_port')) || 7777,
    maxPlayers: Number(val('#s_maxPlayers')) || 8,
    password: $('#s_password').value,
    motd: $('#s_motd').value,
    autosaveMin: Number(val('#s_autosave')) || 3,
    extraArgs: val('#s_extraArgs').split(/\s+/).filter(Boolean),
    cloudBackend: $('#s_cloudBackend').value,
    rcloneExe: val('#s_rcloneExe'),
    rcloneRemote: val('#s_rcloneRemote'),
    localCloudDir: val('#s_localCloudDir'),
    backupEvery: Number(val('#s_backupEvery')) || 5,
    listenAddr: val('#s_listenAddr') || '127.0.0.1:8720',
    openBrowser: $('#s_openBrowser').checked,
  };
  try {
    await api('/api/config', { method: 'POST', body: JSON.stringify(cfg) });
    toast('Settings saved.', 'ok');
    await poll();
    fillSettings();
    await loadVersions();
  } catch (e) {
    toast(e.message, 'error');
  }
}

/* -------------------------------------------------------------- actions */

async function act(path, body) {
  try {
    await api(path, { method: 'POST', body: body ? JSON.stringify(body) : undefined });
  } catch (e) {
    toast(e.message, 'error');
  }
  await poll();
}

function switchTab(name) {
  activeTab = name;
  if (location.hash !== '#' + name) history.replaceState(null, '', '#' + name);
  $$('.tab').forEach(t => t.classList.toggle('active', t.dataset.tab === name));
  $$('.tabpane').forEach(p => p.classList.toggle('active', p.id === 'tab-' + name));
  if (name === 'versions' || name === 'backups') loadVersions();
  if (name === 'settings') { settingsFilled = false; if (S) fillSettings(); }
}

/* ------------------------------------------------------------------ wire */

document.addEventListener('DOMContentLoaded', () => {
  $$('.tab').forEach(t => t.addEventListener('click', () => switchTab(t.dataset.tab)));
  $$('[data-goto]').forEach(b => b.addEventListener('click', () => switchTab(b.dataset.goto)));

  $('#startStop').addEventListener('click', () => {
    if (!S) return;
    act(S.running ? '/api/stop' : '/api/start');
  });

  $('#offlineStart').addEventListener('click', () => {
    if (!confirm('Start without syncing with the cloud?\n\nThe world on this PC will be used as-is. It will be uploaded the next time you sync or stop the server while the cloud is reachable.')) return;
    act('/api/start?offline=1');
  });

  $('#syncBtn').addEventListener('click', () => act('/api/sync'));
  $('#backupBtn').addEventListener('click', () => {
    switchTab('backups');
    setTimeout(() => $('#backupLabel').focus(), 120);
  });

  $('#backupNowBtn').addEventListener('click', async () => {
    const label = $('#backupLabel').value.trim();
    $('#backupNowBtn').disabled = true;
    await act('/api/backup', { label });
    $('#backupNowBtn').disabled = false;
    $('#backupLabel').value = '';
    loadVersions();
  });

  $('#copyJoin').addEventListener('click', async () => {
    const text = $('#joinAddr').textContent;
    if (!text || text === '—') return;
    try {
      await navigator.clipboard.writeText(text);
      toast('Join address copied.', 'ok');
    } catch (_) {
      const r = document.createRange();
      r.selectNodeContents($('#joinAddr'));
      const sel = getSelection();
      sel.removeAllRanges();
      sel.addRange(r);
      document.execCommand('copy');
      toast('Join address copied.', 'ok');
    }
  });

  $('#openWorlds').addEventListener('click', () => {
    if (S && S.paths.worldDir) act('/api/open', { path: S.paths.worldDir });
  });
  $('#openSaves').addEventListener('click', () => {
    if (S && S.paths.localBackups) act('/api/open', { path: S.paths.localBackups });
  });
  $('#openData').addEventListener('click', () => {
    if (S && S.paths.dataDir) act('/api/open', { path: S.paths.dataDir });
  });

  $('#saveBtn').addEventListener('click', saveSettings);
  $('#reloadCfg').addEventListener('click', () => { fillSettings(); toast('Changes discarded.'); });

  $('#testCloudBtn').addEventListener('click', async () => {
    const out = $('#cloudTestResult');
    out.textContent = 'Testing…';
    try {
      const r = await api('/api/cloud/test', { method: 'POST' });
      if (r.ok) {
        out.textContent = `Connected to ${r.remote}.` + (r.version ? ` Cloud version: v${r.version}.` : ' No world uploaded yet.');
        out.style.color = 'var(--green)';
      } else {
        out.textContent = r.error || 'Connection failed.';
        out.style.color = 'var(--red)';
      }
    } catch (e) {
      out.textContent = e.message;
      out.style.color = 'var(--red)';
    }
  });

  $('#rcloneSetupBtn').addEventListener('click', async () => {
    try {
      await api('/api/rclone-config', { method: 'POST' });
      toast('A terminal window opened. Follow the steps under the button.', 'ok');
    } catch (e) {
      toast(e.message, 'error');
    }
  });

  const initCloud = async () => {
    if (!confirm('Upload this PC\'s world as the first cloud version?')) return;
    await act('/api/cloud/init');
    setTimeout(loadVersions, 800);
  };
  $('#initCloudBtn').addEventListener('click', initCloud);
  $('#initCloudBtn2').addEventListener('click', initCloud);

  $('#backupsBody').addEventListener('click', async (ev) => {
    const btn = ev.target.closest('[data-restore]');
    if (!btn) return;
    const name = btn.dataset.restore;
    if (!confirm(`Restore backup ${name}?\n\nYour current world is saved to local-backups first. The restored world becomes a new version the next time you start the server.`)) return;
    await act('/api/restore', { name });
    loadVersions();
  });

  $$('[data-pick]').forEach(btn => btn.addEventListener('click', async () => {
    const kind = btn.dataset.pick;
    const target = document.getElementById(btn.dataset.target);
    try {
      const r = await api('/api/pick', { method: 'POST', body: JSON.stringify({ kind, title: 'Select ' + kind }) });
      if (r.path) target.value = r.path;
    } catch (e) {
      if (!/nothing was selected/i.test(e.message)) toast(e.message, 'error');
    }
  }));

  $('#clearLog').addEventListener('click', () => { $('#log').innerHTML = ''; });

  $('#quitBtn').addEventListener('click', async () => {
    if (S && S.running) { toast('Stop the server before closing TerrariaSync.', 'error'); return; }
    if (!confirm('Close TerrariaSync? The web page will stop working.')) return;
    await act('/api/quit');
    document.body.innerHTML = '<div style="padding:40px;font:16px system-ui;color:#93a08d">TerrariaSync closed. You can close this tab.</div>';
  });

  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') $('#toast').classList.add('hidden');
  });

  poll();
  pollLog();
  setInterval(poll, 2000);
  setInterval(pollLog, 1800);
  setInterval(() => { if (activeTab === 'versions' || activeTab === 'backups') loadVersions(); }, 15000);

  const h = (location.hash || '').replace('#', '');
  if (['play', 'versions', 'backups', 'log', 'settings'].includes(h)) switchTab(h);
});
