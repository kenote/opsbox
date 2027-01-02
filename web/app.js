'use strict';

/* ============ 基础状态与工具 ============ */
const S = {
  token: '',
  version: '',
  hosts: [],
  keys: [],
  packages: [],
  settings: {},
  deployments: [],
  tasks: [],
  info: null,
  infoHost: '',
  infoCache: {},
  es: null,
  regionTried: {},
  regionBusy: false,
};

const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

// 站点地址 → 可直接访问的 URL（带端口的 IP 走 http，其余走 https）。
function siteURL(addr) {
  const a = String(addr || '').trim();
  if (!a) return '#';
  if (/^https?:\/\//i.test(a)) return a;
  const m = a.match(/:(\d+)$/);
  return m ? 'http://' + a : 'https://' + a;
}

function esc(s) {
  return String(s == null ? '' : s)
    .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
}
// pt: 英文环境下翻译后端/包内自带文案（如应用标题、参数标签、帮助）
const pt = (x) => { const v = x == null ? '' : String(x); return window.opsboxT ? window.opsboxT(v) : v; };
function fmtBytes(n) {
  n = Number(n || 0);
  if (n < 1024) return n + ' B';
  const u = ['KB', 'MB', 'GB', 'TB', 'PB'];
  let i = -1;
  do { n /= 1024; i++; } while (n >= 1024 && i < u.length - 1);
  return (n >= 100 ? n.toFixed(0) : n.toFixed(1)) + ' ' + u[i];
}
function ago(ts) {
  if (!ts) return '—';
  const d = Math.max(0, Date.now() / 1000 - ts);
  if (d < 60) return '刚刚';
  if (d < 3600) return Math.floor(d / 60) + ' 分钟前';
  if (d < 86400) return Math.floor(d / 3600) + ' 小时前';
  return Math.floor(d / 86400) + ' 天前';
}
function pct(n) { return Math.max(0, Math.min(100, Number(n || 0))); }

// 只有“用私钥认证、且私钥本身带密码”时才需要问 passphrase；密码登录永远不问。
function needsPassphraseFor(host) {
  if (!host || host.authType !== 'key') return false;
  const k = (S.keys || []).find((x) => x.id === host.keyId);
  return !!(k && k.hasPassphrase);
}
function osParts(h) {
  if (!h || !h.osJson) return { name: '—', ver: '' };
  try {
    const o = JSON.parse(h.osJson) || {};
    const os = o.os || {};
    const name = os.name || os.pretty || o.pretty || '—';
    const ver = os.version || '';
    return { name, ver };
  } catch (e) { return { name: '—', ver: '' }; }
}

const OS_COLORS = {
  ubuntu: '#E95420', debian: '#A80030', alpine: '#0D597F', centos: '#932279',
  rocky: '#10B981', alma: '#0F4266', fedora: '#294172', arch: '#1793D1',
  opensuse: '#73BA25', rhel: '#EE0000', amzn: '#FF9900', ol: '#C74634',
};

function osIcon(h) {
  if (!h || !h.osJson) return '';
  let o = {};
  try { o = JSON.parse(h.osJson) || {}; } catch (e) { return ''; }
  const os = o.os || {};
  const name = os.name || o.pretty || '';
  if (!name) return '';
  const letter = name.trim().charAt(0).toUpperCase();
  const color = OS_COLORS[(os.id || '').toLowerCase()] || '#6B7280';
  return `<span class="os-ico" style="background:${color}" title="${esc(name)}">${esc(letter)}</span>`;
}

function flagEmoji(code) {
  if (!code || code.length !== 2) return '';
  const A = 0x1F1E6;
  return String.fromCodePoint(A + code.toUpperCase().charCodeAt(0) - 65, A + code.toUpperCase().charCodeAt(1) - 65);
}

function hostSpec(h) {
  if (!h || !h.osJson) return '—';
  try {
    const o = JSON.parse(h.osJson);
    const cpu = (o.cpu && o.cpu.logical) || 0;
    const mem = (o.memory && o.memory.total) || 0;
    let disk = 0;
    (o.disks || []).forEach((d) => { if (Number(d.total) > disk) disk = Number(d.total); });
    return [cpu ? cpu + ' 核' : '—', mem ? fmtBytes(mem) : '—', disk ? fmtBytes(disk) : '—'].join(' / ');
  } catch (e) { return '—'; }
}

function barClass(n) { return n >= 90 ? 'bad' : n >= 70 ? 'warn' : ''; }
function statusBadge(st) {
  const map = {
    ok: ['ok', '正常'], running: ['blue', '运行中'], deploying: ['blue', '部署中'],
    installing: ['blue', '安装中'], failed: ['bad', '失败'], stopped: ['warn', '已停止'],
    done: ['ok', '完成'], missing: ['warn', '文件缺失'], upgraded: ['ok', '已升级'],
    offline: ['', '离线'], unknown: ['', '未知'], imported: ['warn', '已导入'],
  };
  const [cls, text] = map[st] || ['', st || '未知'];
  return `<span class="badge ${cls}"><i class="dot"></i>${esc(text)}</span>`;
}
function toast(msg, kind) {
  const el = document.createElement('div');
  el.className = 'toast ' + (kind || '');
  el.textContent = msg;
  $('#toasts').appendChild(el);
  setTimeout(() => el.remove(), 4200);
}
let progEl = null;
function setProgress(msg) {
  if (!progEl) {
    progEl = document.createElement('div');
    progEl.className = 'toast';
    $('#toasts').appendChild(progEl);
  }
  progEl.textContent = msg;
}
function clearProgress() {
  if (!progEl) return;
  const el = progEl;
  progEl = null;
  setTimeout(() => el.remove(), 600);
}

function copyText(t) {
  navigator.clipboard ? navigator.clipboard.writeText(t).then(() => toast('已复制', 'ok')) : toast(t);
}

/* ============ API ============ */
async function api(path, opts = {}) {
  const headers = Object.assign({}, opts.headers || {});
  headers['X-OpsBox-Token'] = S.token;
  let body = opts.body;
  if (body && body instanceof FormData) {
    // 浏览器自行设置 multipart boundary
  } else if (body && typeof body !== 'string') {
    headers['Content-Type'] = 'application/json';
    body = JSON.stringify(body);
  }
  const res = await fetch('/api' + path, Object.assign({}, opts, { headers, body }));
  const text = await res.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch (e) { data = null; }
  if (res.status === 401) { showGate(); throw new Error('token 无效'); }
  if (!res.ok) {
    let msg = (data && data.error) || text || ('HTTP ' + res.status);
    if (data && data.output) {
      const lines = String(data.output).split('\n').map((x) => x.trim()).filter(Boolean).filter((x) => !x.startsWith('{"level"'));
      if (lines.length) msg += '：' + lines[lines.length - 1].slice(0, 240);
    }
    const err = new Error(msg);
    err.payload = data;
    throw err;
  }
  return data;
}

/* 安全盾图标（系统保护标记） */
const ARCHIVE_RE = /\.(zip|tar|tgz|tar\.gz|tar\.bz2|tbz2?|tar\.xz|txz|gz|bz2|xz|7z|rar)$/i;

// 可在线编辑的文本类文件（按扩展名/常见无扩展名文件判断）
const TEXT_EXT = new Set(['txt','md','markdown','json','yaml','yml','toml','ini','conf','cfg','env','sh','bash','zsh','fish','py','js','mjs','cjs','ts','tsx','jsx','go','rs','java','kt','c','h','cc','cpp','hpp','cs','rb','php','lua','pl','sql','html','htm','css','scss','less','xml','svg','log','csv','tsv','service','rules','properties','tmpl','tpl','j2','nginx','caddy','vhost','pem','crt','key']);
const TEXT_NAMES = new Set(['dockerfile','makefile','caddyfile','readme','license','procfile','gemfile','rakefile','vagrantfile','authorized_keys','authorized_keys2','known_hosts','sshd_config','config','.gitignore','.dockerignore','.editorconfig']);
function isTextFile(name) {
  const base = String(name || '').split('/').pop().toLowerCase();
  if (base.startsWith('.')) return true;
  if (TEXT_NAMES.has(base)) return true;
  const i = base.lastIndexOf('.');
  return i > 0 && TEXT_EXT.has(base.slice(i + 1));
}
const SHIELD_ICON = `<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3l7 3v5.2c0 4.5-3 7.4-7 8.8-4-1.4-7-4.3-7-8.8V6l7-3z"/><path d="M9.4 12.1l1.9 1.9 3.4-3.9"/></svg>`;

/* ============ 模态框 ============ */
let modalResolver = null;
function openModal({ title, body, footer, wide }) {
  closeModal();
  const mask = document.createElement('div');
  mask.className = 'modal-mask';
  mask.innerHTML = `<div class="modal ${wide ? 'wide' : ''}">
      <div class="modal-head"><h3>${title}</h3><button class="btn ghost sm" data-close>✕</button></div>
      <div class="modal-body">${body || ''}</div>
      ${footer ? `<div class="modal-foot">${footer}</div>` : ''}
    </div>`;
  mask.addEventListener('click', (e) => { if (e.target === mask) closeModal(); });
  $$('[data-close]', mask).forEach((b) => b.addEventListener('click', closeModal));
  $('#modalRoot').appendChild(mask);
  return mask;
}
function closeModal() {
  const r = modalResolver;
  modalResolver = null;
  $('#modalRoot').innerHTML = '';
  if (r) r(null);
}
function confirmModal(title, body, okText, danger) {
  if (title && typeof title === 'object') {
    const o = title;
    title = o.title || '确认';
    body = o.message || '';
    okText = o.okText || '';
    danger = !!o.danger;
  }
  return new Promise((resolve) => {
    const mask = openModal({
      title,
      body,
      footer: `<button class="btn" data-no>取消</button><button class="btn ${danger ? 'danger' : 'pri'}" data-yes>${okText || '确认'}</button>`,
    });
    modalResolver = resolve;
    mask.querySelector('[data-yes]').onclick = () => { resolve(true); closeModal(); };
    mask.querySelector('[data-no]').onclick = () => { resolve(false); closeModal(); };
  });
}

// askModal 文本输入弹窗：返回输入值（取消/关闭返回 null）。
function askModal({ title, label, value = '', placeholder = '', okText = '确定', hint = '', multiline = false }) {
  return new Promise((resolve) => {
    const field = multiline
      ? `<textarea id="askInput" rows="6" style="width:100%;font-family:ui-monospace,Menlo,monospace;resize:vertical" placeholder="${esc(placeholder)}">${esc(value)}</textarea>`
      : `<input id="askInput" value="${esc(value)}" placeholder="${esc(placeholder)}" autocomplete="off">`;
    const mask = openModal({
      title,
      body: `${label ? `<label>${esc(label)}</label>` : ''}${field}${hint ? `<div class="small muted" style="margin-top:6px">${esc(hint)}</div>` : ''}`,
      footer: `<button class="btn" data-no>取消</button><button class="btn pri" data-yes>${esc(okText)}</button>`,
    });
    modalResolver = resolve;
    const input = mask.querySelector('#askInput');
    const done = () => { const v = input.value.trim(); resolve(v); closeModal(); };
    mask.querySelector('[data-yes]').onclick = done;
    mask.querySelector('[data-no]').onclick = () => { resolve(null); closeModal(); };
    if (!multiline) input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); done(); } });
    setTimeout(() => { input.focus(); if (!multiline) input.select(); }, 40);
  });
}
function askPassphrase(reason) {
  return new Promise((resolve) => {
    const mask = openModal({
      title: '需要私钥密码',
      body: `<p class="muted small" style="margin-top:0">${esc(reason || '该私钥带密码短语，请输入后继续；只在本次内存中使用。')}</p>
        <label>Passphrase</label><input type="password" id="pp" autocomplete="off" placeholder="留空表示私钥未加密">`,
      footer: `<button class="btn" data-no>取消</button><button class="btn pri" data-yes>继续</button>`,
    });
    modalResolver = resolve;
    const input = mask.querySelector('#pp');
    setTimeout(() => input.focus(), 50);
    mask.querySelector('[data-yes]').onclick = () => {
      const v = input.value;
      resolve(v); closeModal();
    };
    mask.querySelector('[data-no]').onclick = () => { resolve(null); closeModal(); };
    input.addEventListener('keydown', (e) => { if (e.key === 'Enter') mask.querySelector('[data-yes]').click(); });
  });
}

/* ============ 事件流 ============ */
function openTaskTerminal(taskId, title, onDone) {
  const mask = openModal({
    title: title || '执行日志',
    wide: true,
    body: `<div class="small muted" id="tState" style="margin-bottom:8px">连接中…</div><div class="term" id="tOut"></div>`,
    footer: `<button class="btn" data-close>关闭</button>`,
  });
  const out = mask.querySelector('#tOut');
  const stateEl = mask.querySelector('#tState');
  const es = new EventSource(`/api/tasks/${taskId}/stream?token=${encodeURIComponent(S.token)}`);
  es.addEventListener('snapshot', (e) => {
    const d = JSON.parse(e.data);
    out.textContent = d.output || '';
    out.scrollTop = out.scrollHeight;
  });
  es.addEventListener('line', (e) => {
    const d = JSON.parse(e.data);
    out.textContent += d.line;
    out.scrollTop = out.scrollHeight;
  });
  es.addEventListener('done', (e) => {
    es.close();
    const d = JSON.parse(e.data || '{}');
    stateEl.innerHTML = `任务${d.status === 'done' ? '完成' : '结束'} · ${statusBadge(d.status)} ${d.error ? '· ' + esc(d.error) : ''}`;
    if (d.status === 'done') toast('任务完成', 'ok'); else toast('任务失败' + (d.error ? '：' + d.error : ''), 'bad');
    if (onDone) onDone(d);
  });
  es.onerror = () => {
    es.close();
    stateEl.textContent = '日志流已断开，可到「任务记录」查看完整输出。';
  };
  mask.addEventListener('remove', () => es.close());
  const closeBtn = mask.querySelector('[data-close]');
  if (closeBtn) closeBtn.addEventListener('click', () => es.close());
}

/* ============ 路由 ============ */
const NAV_MAP = { hosts: 'hosts', host: 'hosts', apps: 'apps', deploy: 'apps', tasks: 'tasks', terminals: 'terminals', keys: 'keys', settings: 'settings' };

function go(hash) { location.hash = hash; }

async function route() {
  if (!S.token) return;
  let raw = location.hash.replace(/^#\/?/, '') || 'hosts';
  const [pathPart, queryPart] = raw.split('?');
  const parts = pathPart.split('/').filter(Boolean);
  const query = new URLSearchParams(queryPart || '');
  const top = parts[0] || 'hosts';
  $$('#nav a').forEach((a) => a.classList.toggle('on', a.dataset.nav === (NAV_MAP[top] || 'hosts')));
  switch (top) {
    case 'hosts': return parts[1] ? viewHost(parts[1], parts[2] || '') : viewHosts();
    case 'apps': return parts[1] ? viewAppDetail(parts[1]) : viewApps();
    case 'deploy': return viewDeploy(parts[1] || 'gitea', query.get('host') || '');
    case 'tasks': return parts[1] ? viewTask(parts[1]) : viewTasks();
    case 'terminals': return viewTerminals();
    case 'keys': return viewKeys();
    case 'settings': return viewSettings();
    default: return viewHosts();
  }
}

function setCrumb(html) { $('#crumb').innerHTML = html; }
function setTopActions(html) { $('#topActions').innerHTML = html || ''; }
function noHostsHint(extra) {
  if (S.hosts.length) return '';
  return `<div class="card" style="margin-bottom:16px"><div class="card-body muted small">还没有主机。先在「主机」页添加一台 VPS（需要该机器的 SSH 账号），然后回来${extra || '继续'}。</div></div>`;
}

/* ============ 视图：主机列表 ============ */
let hostGroupFilter = '';
async function viewHosts() {
  S.hosts = await api('/hosts');
  const groups = [...new Set(S.hosts.map((h) => h.group).filter(Boolean))].sort((a, b) => a.localeCompare(b, 'zh'));
  const shown = S.hosts.filter((h) => !hostGroupFilter || (hostGroupFilter === '__none__' ? !h.group : h.group === hostGroupFilter));
  const ok = S.hosts.filter((h) => h.status === 'ok').length;
  const bad = S.hosts.filter((h) => h.status === 'failed' || h.status === 'offline').length;
  const deps = S.deployments.length;
  setCrumb('<b>主机</b>');
  setTopActions(`<button class="btn" data-act="refreshHosts">刷新</button><button class="btn ghost" data-act="importHosts">导入</button><button class="btn ghost" data-act="exportHosts">导出</button><button class="btn pri" data-act="addHost">＋ 添加主机</button>`);
  const rows = shown.map((h) => {
    const osp = osParts(h);
    const isFtp = h.protocol === 'ftp' || h.protocol === 'ftps';
    return `<tr class="click" data-act="openHost" data-id="${h.id}">
      <td><div style="font-weight:500">${esc(h.alias)}${h.group ? ` <span class="tag-mini no-i18n">${esc(h.group)}</span>` : ''}</div><div class="small muted">${h.port === 22 ? '' : '端口 ' + h.port}</div></td>
      <td class="mono small"><span class="copy" data-copy="${esc(h.ip)}" title="点击复制">${esc(h.ip)}</span></td>
      <td class="small">${esc(hostSpec(h))}</td>
      <td class="small">${isFtp
        ? `<div class="cell-ico"><span class="proto-badge">${h.protocol === 'ftps' ? 'FTPS' : 'FTP'}</span></div>`
        : `<div class="cell-ico">${osIcon(h)}<div><div>${esc(osp.name)}</div>${osp.ver ? `<div class="muted" style="font-size:12px">${esc(osp.ver)}</div>` : ''}</div></div>`}</td>
      <td class="small"><div class="cell-ico">${h.countryCode ? `<span class="flag">${flagEmoji(h.countryCode)}</span>` : ''}<span>${esc(h.region || '—')}</span></div></td>
      <td>${statusBadge(h.status)}</td>
      <td class="small muted">${ago(h.lastSeenAt)}</td>
      <td class="r"><div class="actions">
        <button class="btn sm" data-act="testHost" data-id="${h.id}">测试</button>
        <button class="btn sm" data-act="editHost" data-id="${h.id}">编辑</button>
        <button class="btn sm danger" data-act="delHost" data-id="${h.id}">删除</button>
      </div></td>
    </tr>`;
  }).join('');
  $('#view').innerHTML = `
    <div class="page-head">
      <div><h1 class="page-title">主机</h1><div class="page-sub">管理 VPS 的连接信息，采集系统信息，部署基础环境</div></div>
    </div>
    <div class="grid4" style="margin-bottom:18px">
      <div class="stat"><div class="k">主机总数</div><div class="v">${S.hosts.length}</div></div>
      <div class="stat"><div class="k">连接正常</div><div class="v" style="color:var(--ok)">${ok}</div></div>
      <div class="stat"><div class="k">连接失败</div><div class="v" style="color:var(--bad)">${bad}</div></div>
      <div class="stat"><div class="k">已部署应用</div><div class="v">${deps}</div></div>
    </div>
    <div class="group-chips"><a class="chip${!hostGroupFilter ? ' on' : ''}" data-group=""><span class="lbl">全部</span><span class="n">${S.hosts.length}</span></a>${S.hosts.some((h) => !h.group) ? `<a class="chip${hostGroupFilter === '__none__' ? ' on' : ''}" data-group="__none__"><span class="lbl">未分组</span><span class="n">${S.hosts.filter((h) => !h.group).length}</span></a>` : ''}${groups.map((g) => `<a class="chip${hostGroupFilter === g ? ' on' : ''}" data-group="${esc(g)}"><span class="lbl no-i18n">${esc(g)}</span><span class="n">${S.hosts.filter((h) => h.group === g).length}</span></a>`).join('')}</div>
    <div class="card">
      <div class="card-head"><h3>服务器</h3><span class="hint">${shown.length} 台${hostGroupFilter ? '（已筛选）' : ''}</span></div>
      ${shown.length ? `<table><thead><tr><th>主机</th><th>IP</th><th>配置</th><th>系统</th><th>地区</th><th>状态</th><th>最近在线</th><th class="r">操作</th></tr></thead><tbody>${rows}</tbody></table>`
        : `<div class="empty"><div class="big">◌</div>${S.hosts.length ? '该分组下没有主机' : '还没有主机，点右上角「添加主机」开始'}</div>`}
    </div>`;
  updateSideStats();
  $$('.group-chips .chip').forEach((c) => (c.onclick = (ev) => { ev.preventDefault(); hostGroupFilter = c.dataset.group || ''; viewHosts(); }));

  // 老主机没有地区时，后台补一次；失败只记一次，避免反复请求。
  const missing = S.hosts.filter((h) => (!h.region || (!h.countryCode && h.region !== '内网')) && !S.regionTried[h.id]);
  if (missing.length && !S.regionBusy) {
    S.regionBusy = true;
    missing.forEach((h) => { S.regionTried[h.id] = true; });
    Promise.all(missing.map((h) => api('/hosts/' + h.id + '/region', { method: 'POST' }).catch(() => null)))
      .then((res) => {
        S.regionBusy = false;
        if (res.some((x) => x && x.region)) viewHosts();
      });
  }
}

/* ============ 视图：主机详情 ============ */
const HOST_TABS = [
  ['', '概览', '▤'],
  ['disks', '磁盘管理', '▥'],
  ['files', '文件管理', '▢'],
  ['ftpusers', 'FTP 用户', '◫'],
  ['containers', '容器管理', '▣'],
  ['sites', '站点管理', '◈'],
  ['firewall', '防火墙', '⛨'],
  ['shell', '命令行', '&gt;_'],
  ['cron', '计划任务', '◷'],
  ['backup', '备份与恢复', '⛁'],
  ['doctor', '系统体检', '✚'],
];


// 根据已采集的系统信息，决定依赖 Docker/Caddy 的页签是否可用。
function hostCaps(id, host) {
  let info = S.infoCache && S.infoCache[id];
  if (!info && host && host.osJson) {
    try { info = JSON.parse(host.osJson); } catch (e) { info = null; }
  }
  if (!info) return { known: false, docker: true, caddy: true, firewall: true };
  const fw = info.firewall || {};
  return {
    known: true,
    docker: !!(info.docker && info.docker.version),
    caddy: !!(info.caddy && (info.caddy.version || info.caddy.running)),
    firewall: !!(fw.kind && fw.status && fw.status !== 'absent'),
  };
}

function updateHostTabGating(id, host) {
  const h = host || (S.hosts || []).find((x) => x.id === id);
  const caps = hostCaps(id, h);
  $$('.host-nav a[data-tab]').forEach((a) => {
    const t = a.dataset.tab;
    let off = false, why = '';
    if (t === 'containers' && caps.known && !caps.docker) { off = true; why = '主机未安装容器引擎，请先「部署基础环境」'; }
    if (t === 'sites' && caps.known && !caps.caddy) { off = true; why = '主机未安装 Caddy，请先「部署基础环境」'; }
    if (t === 'firewall' && caps.known && !caps.firewall) { off = true; why = '主机未安装 UFW，请先「部署基础环境」并勾选防火墙'; }
    a.classList.toggle('off', off);
    a.title = off ? why : '';
  });
}
async function viewHost(id, tab) {
  const [host, deps] = await Promise.all([api('/hosts/' + id), api('/deployments?hostId=' + encodeURIComponent(id)).catch(() => [])]);
  const isFTP = host.protocol === 'ftp' || host.protocol === 'ftps';
  const hasFTP = (deps || []).some((d) => d.pkg === 'ftp');
  const tabs = isFTP ? HOST_TABS.filter(([k]) => k === 'files') : HOST_TABS.filter(([k]) => k !== 'ftpusers' || hasFTP);
  tab = tab || '';
  if (isFTP) tab = 'files';
  else if (!tabs.some(([k]) => k === tab)) tab = '';
  const tabName = (tabs.find(([k]) => k === tab) || tabs[0])[1];
  S.hosts = await api('/hosts');
  setCrumb(`<a href="#/hosts">主机</a> / <a href="#/hosts/${id}">${esc(host.alias)}</a>${!isFTP && tab ? ' / <b>' + tabName + '</b>' : ''}`);
  let topActs;
  if (isFTP) {
    topActs = `<button class="btn" data-act="testHost" data-id="${id}">测试连接</button><button class="btn" data-act="editHost" data-id="${id}">编辑</button><button class="btn danger" data-act="delHost" data-id="${id}">删除</button>`;
  } else topActs = tab
    ? `<button class="btn" data-act="testHost" data-id="${id}">测试连接</button><button class="btn" data-act="editHost" data-id="${id}">编辑</button><button class="btn" data-act="rebootHost" data-id="${id}">重启</button><button class="btn" data-act="bootstrap" data-id="${id}">部署基础环境</button><button class="btn danger" data-act="delHost" data-id="${id}">删除</button>`
    : `<button class="btn" data-act="refreshHost" data-id="${id}">刷新</button><button class="btn" data-act="hostInfo" data-id="${id}">采集系统信息</button><button class="btn" data-act="testHost" data-id="${id}">测试连接</button><button class="btn" data-act="editHost" data-id="${id}">编辑</button><button class="btn" data-act="rebootHost" data-id="${id}">重启</button><button class="btn" data-act="bootstrap" data-id="${id}">部署基础环境</button><button class="btn" data-act="syncHostProjects" data-id="${id}">同步项目配置</button><button class="btn danger" data-act="delHost" data-id="${id}">删除</button>`;
  setTopActions(topActs);
  const nav = tabs.map(([k, name, ico]) => `<a href="#/hosts/${id}${k ? '/' + k : ''}" data-tab="${k}" class="${k === tab ? 'on' : ''}"><span class="ico">${ico}</span>${name}</a>`).join('');
  const solo = tabs.length === 1;
  const navHtml = solo ? '' : `<aside class="host-nav"><div class="host-nav-head"><span class="dot"></span>${esc(host.alias)}</div>${nav}</aside>`;
  $('#view').innerHTML = `
    <div class="page-head">
      <div><h1 class="page-title">${esc(host.alias)}</h1>
        <div class="page-sub"><span class="mono copy" data-copy="${esc(host.ip)}" title="点击复制">${esc(host.ip)}</span>${host.region ? ' · ' + (host.countryCode ? flagEmoji(host.countryCode) + ' ' : '') + esc(host.region) : ''}<span class="auth-sub"> · ${isFTP ? (host.protocol === 'ftps' ? 'FTPS' : 'FTP') : '认证 ' + (host.authType === 'key' ? 'SSH 私钥' : '密码')} · </span><span class="mono">${esc(host.username)}</span>${host.port === 22 ? '' : ' · 端口 ' + host.port}</div></div>
    </div>
    <div class="host-layout${solo ? ' solo' : ''}">
      ${navHtml}
      <div class="host-main" id="hostMain"></div>
    </div>`;
  updateSideStats();
  if (!isFTP) {
    updateHostTabGating(id, host);
    if (!S.infoCache[id]) { loadHostInfo(id, false, true).catch(() => {}); }
  }
  const main = $('#hostMain');
  if (!tab) {
    const depRows = (deps || []).map((d) => `<div class="list-row">
      <div class="grow"><a href="#/apps/${d.id}">${esc(pt(d.pkgTitle))}</a> ${d.domain ? `<span class="small muted">${esc(d.domain)}</span>` : ''}</div>
      ${statusBadge(d.status)}</div>`).join('');
    main.innerHTML = `
      <div id="infoArea" data-host="${id}"></div>
      <div class="grid2 stack" style="margin-top:16px">
        <div class="card"><div class="card-head"><h3>已部署应用</h3><a class="hint" href="#/apps">去应用市场 →</a></div>
          <div class="card-body">${depRows || '<span class="muted small">还没有部署应用</span>'}</div></div>
        <div class="card"><div class="card-head"><h3>连接信息</h3></div>
          <div class="card-body"><dl class="kv">
            <dt>地区</dt><dd>${host.region ? `${host.countryCode ? flagEmoji(host.countryCode) + ' ' : ''}${esc(host.region)}` : '—'} <button class="btn sm" data-act="refreshRegion" data-id="${id}">刷新地区</button></dd>
            <dt>主机密钥</dt><dd class="mono small">${esc(host.hostKeyFp || '尚未记录（首次连接自动记录）')}${isFTP ? '' : `<div style="margin-top:6px"><button class="btn sm" data-act="retrust" data-id="${id}">重新识别指纹</button></div>`}</dd>
            <dt>最近在线</dt><dd>${ago(host.lastSeenAt)}</dd>
            <dt>状态</dt><dd>${statusBadge(host.status)}</dd>
          </dl></div></div>
      </div>`;
    if (S.infoCache[id]) renderInfo(S.infoCache[id], id);
    loadHostInfo(id, false, true);
  } else if (tab === 'shell') {
    viewHostShell(host, main);
  } else if (tab === 'cron') {
    viewHostCron(host, main);
  } else if (tab === 'backup') {
    viewHostBackup(host, main);
  } else if (tab === 'doctor') {
    viewHostDoctor(host, main);
  } else if (tab === 'disks') {
    await openDisks(id, main);
  } else if (tab === 'files') {
    if (host.protocol === 'ftp' || host.protocol === 'ftps') await openFTPFiles(id, main);
    else await openFiles(id, main);
  } else if (tab === 'ftpusers') {
    viewHostFTPUsers(host, main, (deps || []).find((d) => d.pkg === 'ftp'));
  } else if (tab === 'containers') {
    await openDocker(id, main);
  } else if (tab === 'sites') {
    await openSites(id, main);
  } else if (tab === 'firewall') {
    await openFirewall(id, main);
  }
}

async function loadHostInfo(id, askPP, silent, passphrase) {
  const area = $('#infoArea');
  if (!area) return;
  // 已有数据时不清空：刷新期间继续显示上一次采集结果，等新数据回来再整体替换。
  const hasOld = !!(S.infoCache[id] && area.innerHTML.trim());
  if (!hasOld) {
    area.innerHTML = '<div class="card"><div class="card-body muted small">正在采集系统信息…</div></div>';
  } else if (!silent) {
    toast('正在刷新系统信息…');
  }
  try {
    const body = { passphrase: typeof passphrase === 'string' ? passphrase : '' };
    if (askPP && !passphrase) body.passphrase = await askPassphrase();
    if (body.passphrase === null) { area.innerHTML = ''; return; }
    const info = await api(`/hosts/${id}/info`, { method: 'POST', body });
    renderInfo(info, id);
    if (hasOld && !silent) toast('系统信息已刷新', 'ok');
  } catch (e) {
    // 页面已切换（#infoArea 被移除）时不再提示，避免把导航导致的 DOM 错误当成刷新失败。
    if (!document.contains(area)) return;
    const pp = /passphrase|密码短语/i.test(e.message);
    if (pp && !askPP) {
      const host = S.hosts.find((h) => h.id === id) || await api('/hosts/' + id).catch(() => null);
      if (!S.keys.length) S.keys = await api('/keys').catch(() => []);
      if (needsPassphraseFor(host)) return loadHostInfo(id, true);
    }
    // 刷新失败时保留旧数据，只提示，不清空页面。
    if (hasOld) {
      toast('刷新失败：' + e.message, 'bad');
    } else {
      area.innerHTML = `<div class="card"><div class="card-body"><span class="badge bad">采集失败</span> <span class="small muted">${esc(e.message)}</span> <button class="btn sm" data-act="hostInfo" data-id="${id}" style="margin-left:8px">重试</button></div></div>`;
    }
  }
}

function renderInfo(info, id) {
  S.infoCache[id] = info;
  if (document.querySelector('.host-nav a[data-tab]')) updateHostTabGating(id);
  const cpu = info.cpu || {}, mem = info.memory || {}, os = info.os || {};
  const memPct = mem.total ? (mem.used / mem.total) * 100 : 0;
  const cpuPct = pct(cpu.usagePct);
  const disks = (info.disks || []).map((d) => `<tr>
      <td class="mono small mount" title="${esc(d.mount)}">${esc(d.mount)}</td>
      <td class="small muted nowrap">${esc(d.fstype || '—')}</td>
      <td class="small num">${fmtBytes(d.used)}<span class="muted"> / ${fmtBytes(d.total)}</span></td>
      <td style="width:130px;min-width:110px"><div class="bar ${barClass(d.usedPct)}"><i style="width:${pct(d.usedPct)}%"></i></div></td>
      <td class="small muted r num" style="width:56px">${(d.usedPct || 0).toFixed(0)}%</td></tr>`).join('');
  const nets = (info.network || []).map((n) => {
    const ips = n.ipv4 || [];
    const ipHtml = ips.length
      ? ips.map((ip) => `<span class="copy mono" data-copy="${esc(ip)}" title="点击复制 IP">${esc(ip)}</span>`).join('<span class="muted">, </span>')
      : '<span class="muted small">无 IPv4</span>';
    return `<div class="list-row"><div class="grow"><b class="small">${esc(n.name)}</b><span class="small" style="margin-left:8px">${ipHtml}</span></div>
      <span class="badge ${n.state === 'UP' ? 'ok' : ''}">${esc(n.state || '')}</span></div>`;
  }).join('');
  const docker = info.docker ? `<span class="badge blue">Docker ${esc(info.docker.version)}</span>
      <span class="small muted">${info.docker.containers} 容器 / ${info.docker.images} 镜像</span>`
    : '<span class="badge warn">未安装 Docker</span>';
  const caddy = info.caddy
    ? `<span class="badge blue">Caddy ${esc(info.caddy.version)}</span>${info.caddy.running ? '' : ' <span class="small muted">容器未运行</span>'}`
    : '<span class="badge warn">未安装</span>';
  const t = info.time || {};
  const drift = t.epoch ? Math.round(t.epoch - Date.now() / 1000) : null;
  const driftHtml = drift === null ? '<span class="small muted">—</span>'
    : `<span class="badge ${Math.abs(drift) <= 5 ? 'ok' : 'warn'}">${drift > 0 ? '+' : ''}${drift} 秒</span>`;
  const ntpHtml = t.ntp === 'yes' ? '<span class="badge ok">已同步</span>'
    : t.ntp === 'no' ? '<span class="badge warn">未同步</span>'
    : '<span class="badge">未知</span>';
  const tools = info.tools || [];
  const missingTools = tools.filter((x) => !x.installed).length;
  const toolRows = tools.map((tl) => `<div class="tool-row"><span class="tname">${esc(tl.name)}</span><span class="tver small muted" title="${esc(tl.version || '未安装')}">${esc(tl.version || '未安装')}</span><span class="badge ${tl.installed ? 'ok' : 'warn'}">${tl.installed ? '已安装' : '缺失'}</span></div>`).join('');
  const fw = info.firewall || { kind: 'none', status: 'absent' };
  const fwHtml = fw.status === 'active' ? '<span class="badge ok">已启用</span>'
    : fw.status === 'inactive' ? '<span class="badge warn">未启用</span>'
    : '<span class="badge">未检测到 UFW</span>';
  const area = $('#infoArea');
  if (!area || (area.dataset.host && area.dataset.host !== id)) return;
  area.innerHTML = `
    <div class="grid4">
      <div class="stat"><div class="k">CPU</div><div class="v">${cpuPct.toFixed(0)}%</div>
        <div class="bar ${barClass(cpuPct)}" style="margin:7px 0 6px"><i style="width:${cpuPct}%"></i></div>
        <div class="d small ellipsis">${esc(cpu.model || '—')} · ${cpu.logical || '?'} 核</div></div>
      <div class="stat"><div class="k">内存</div><div class="v">${fmtBytes(mem.used)}<span class="small muted"> / ${fmtBytes(mem.total)}</span></div>
        <div class="bar ${barClass(memPct)}" style="margin:7px 0 6px"><i style="width:${memPct}%"></i></div>
        <div class="d small">可用 ${fmtBytes(mem.available)}</div></div>
      <div class="stat"><div class="k">负载</div><div class="v">${(cpu.load1 || 0).toFixed(2)}</div><div class="d small">1 分钟 · 5 分钟 ${(cpu.load5 || 0).toFixed(2)}</div></div>
      <div class="stat"><div class="k">系统</div><div class="v" style="font-size:15px;line-height:1.9">${esc(os.pretty || os.name || info.hostname)}</div>
        <div class="d small">${esc(info.kernel || '')} · ${esc(info.arch || '')}</div></div>
    </div>
    <div class="grid2" style="margin-top:16px">
      <div class="card"><div class="card-head"><h3>磁盘</h3><span class="hint">${(info.disks || []).length} 个挂载点</span></div>
        ${disks ? `<div class="table-wrap"><table><thead><tr><th>挂载点</th><th>类型</th><th class="num">已用</th><th>使用率</th><th class="r num"></th></tr></thead><tbody>${disks}</tbody></table></div>` : '<div class="card-body muted small">没有采集到磁盘信息</div>'}</div>
      <div class="card"><div class="card-head"><h3>网络与运行时</h3></div><div class="card-body">
        ${nets || '<div class="muted small">没有采集到网卡信息</div>'}
        <div class="hr"></div>
        <div class="list-row"><div class="grow">Docker</div>${docker}</div>
        <div class="list-row"><div class="grow">Caddy</div>${caddy}</div>
        <div class="list-row"><div class="grow">防火墙（UFW）</div>${fwHtml}</div>
        <div class="list-row"><div class="grow">主机名</div><span class="small mono">${esc(info.hostname || '—')}</span></div>
        <div class="list-row"><div class="grow">运行时长</div><span class="small">${info.uptimeSec ? Math.floor(info.uptimeSec / 86400) + ' 天 ' + Math.floor((info.uptimeSec % 86400) / 3600) + ' 小时' : '—'}</span></div>
      </div></div>
    </div>
    <div class="card" style="margin-top:16px"><div class="card-head"><h3>时间与主机名</h3><span class="hint">采集时刻 ${esc(t.local || '')}</span></div>
      <div class="card-body">
        <div class="list-row"><div class="grow">服务器时间</div><span class="small mono">${esc(t.local || '—')} ${esc(t.zoneAbbr || '')}</span><span class="small muted" style="margin-left:10px">与本机 ${driftHtml}</span></div>
        <div class="list-row"><div class="grow">时区</div><span class="small mono">${esc(t.timezone || '—')}</span><button class="btn sm" data-act="editTz" data-id="${id}" style="margin-left:10px">修改</button></div>
        <div class="list-row"><div class="grow">时间同步（NTP）</div>${ntpHtml}</div>
        <div class="list-row"><div class="grow">主机名</div><span class="small mono">${esc(info.hostname || '—')}</span><button class="btn sm" data-act="editHostname" data-id="${id}" style="margin-left:10px">修改</button></div>
      </div></div>
    <div class="card" style="margin-top:16px"><div class="card-head"><h3>基础工具</h3>
      <span class="hint">${tools.length ? (missingTools ? missingTools + ' 个缺失' : '全部已安装') : '重新采集系统信息后显示'}</span>
      ${missingTools ? `<button class="btn sm" data-act="installTools" data-id="${id}" style="margin-left:auto">安装缺失工具</button>` : ''}</div>
      <div class="card-body"><div class="tool-grid">${toolRows || '<div class="muted small">暂无工具信息</div>'}</div></div></div>`;
}

/* ============ 视图：站点（聚合） ============ */
async function viewSites() {
  setCrumb('<b>站点</b>');
  setTopActions('<button class="btn" data-act="refreshSites">刷新</button>');
  const el = $('#view');
  el.innerHTML = '<div class="muted small">正在读取各主机站点…</div>';
  let data;
  try { data = await api('/sites'); } catch (e) {
    el.innerHTML = `<div class="card"><div class="card-body"><span class="badge bad">读取失败</span> <span class="small muted">${esc(e.message)}</span></div></div>`;
    return;
  }
  S.siteHosts = data.hosts || [];
  const hosts = S.siteHosts;
  const total = hosts.reduce((n, h) => n + ((h.sites || []).length), 0);
  const cards = hosts.map((h) => {
    const kind = h.caddy === 'container' ? '容器 Caddy' : h.caddy === 'host' ? '宿主机 Caddy' : '未安装 Caddy';
    const rows = (h.sites || []).map((st) => `<tr>
      <td class="mono small">${esc(st.domain)}<div class="site-open-wrap"><a class="site-open" href="${esc(siteURL(st.domain))}" target="_blank" rel="noopener">新窗口打开 ↗</a></div></td>
      <td class="mono small">${esc(st.upstream || '—')}</td>
      <td class="r"><button class="btn sm" data-act="siteCheck" data-id="${h.hostId}" data-domain="${esc(st.domain)}">检查访问</button></td></tr>`).join('');
    return `<div class="card" style="margin-bottom:14px"><div class="card-head"><h3>${esc(h.alias)}</h3>
      <span class="hint">${esc(h.ip)} · ${esc(kind)} · ${(h.sites || []).length} 个站点</span></div>
      ${h.error ? `<div class="card-body"><span class="badge warn">无法读取</span> <span class="small muted">${esc(h.error)}</span></div>`
        : `<div class="card-body">${rows
          ? `<div class="table-wrap"><table><thead><tr><th>域名</th><th>上游</th><th class="r"></th></tr></thead><tbody>${rows}</tbody></table></div>`
          : '<div class="muted small">还没有站点</div>'}
        <div style="margin-top:10px"><button class="btn sm" data-act="siteOpen" data-id="${h.hostId}">管理 / 添加站点</button></div></div>`}
    </div>`;
  }).join('');
  el.innerHTML = `<div class="page-head" style="margin-bottom:16px"><div><h1 class="page-title">站点</h1>
    <div class="page-sub">来自 ${hosts.length} 台主机的 Caddy 站点，共 ${total} 个</div></div></div>
    ${cards || '<div class="card"><div class="card-body muted small">还没有主机</div></div>'}`;
}


/* ============ 视图：浏览器命令行 ============ */
function shellQuickGroups() {
  const cmds = S.shellCommands || [];
  const order = [];
  const groups = {};
  cmds.forEach((c) => {
    const g = (c.group || '').trim() || '自定义';
    if (!groups[g]) { groups[g] = []; order.push(g); }
    groups[g].push(c);
  });
  return { order, groups };
}

function shellQuickHTML() {
  const { order, groups } = shellQuickGroups();
  if (!order.length) return '<span class="qgroup muted">还没有快捷命令，可在「设置」里添加</span>';
  const cur = order.indexOf(S.shellGroup) >= 0 ? S.shellGroup : order[0];
  S.shellGroup = cur;
  const tabs = order.map((g) => `<button class="qgroup-btn ${g === cur ? 'on' : ''}" data-qgroup="${esc(g)}">${esc(g)}<span class="qcount">${groups[g].length}</span></button>`).join('');
  const chips = groups[cur].map((c) =>
    `<button class="qbtn" data-cmd="${esc(c.cmd)}" title="${esc(c.cmd.replace(/\n/g, ' ⏎ '))}">${esc(c.name)}</button>`).join('');
  return `<div class="shell-qwrap"><div class="shell-qgroups">${tabs}</div><div class="shell-qcmds">${chips}</div></div>`;
}

function shellHostNow() { return (S.hosts || []).find((h) => h.id === S.shellHost) || null; }

function renderShellMeta() {
  const h = shellHostNow();
  const el = $('#shellMeta');
  if (!el) return;
  el.textContent = h ? `当前主机：${h.alias}（${h.username}@${h.ip}:${h.port}）` : '';
}

function renderShellLines() {
  const box = $('#shellOut');
  if (!box) return;
  if (!S.shellLines.length) {
    box.innerHTML = '<div class="shell-empty">输入命令后回车执行，例如 <code>df -h</code>、<code>docker ps</code>、<code>systemctl status caddy</code></div>';
    return;
  }
  box.innerHTML = S.shellLines.map((l) => (l.kind === 'cmd'
    ? `<div class="sl sl-cmd"><span class="sl-prompt">$</span><div class="sl-text">${esc(l.text)}</div></div>`
    : `<div class="sl sl-${l.kind}"><div class="sl-text">${esc(l.text)}</div></div>`)).join('');
  box.scrollTop = box.scrollHeight;
}

function shellAppend(kind, text) {
  S.shellLines = S.shellLines || [];
  S.shellLines.push({ kind, text: String(text == null ? '' : text) });
  if (S.shellLines.length > 800) S.shellLines.shift();
  S.shellLinesByHost = S.shellLinesByHost || {};
  if (S.shellHost) S.shellLinesByHost[S.shellHost] = S.shellLines;
  renderShellLines();
}

function shellHistMove(dir) {
  const hist = S.shellHist || [];
  const inp = $('#shellCmd');
  if (!inp || !hist.length) return;
  S.shellHistIdx = Math.max(0, Math.min(hist.length, (S.shellHistIdx == null ? hist.length : S.shellHistIdx) + dir));
  inp.value = S.shellHistIdx >= hist.length ? '' : hist[S.shellHistIdx];
  inp.dispatchEvent(new Event('input'));
}

async function runShell() {
  const inp = $('#shellCmd');
  if (!inp) return;
  const cmd = inp.value.trim();
  if (!cmd) return;
  const host = shellHostNow();
  if (!host) { toast('请先选择主机', 'err'); return; }
  inp.value = '';
  if (inp.style) inp.style.height = 'auto';
  S.shellHist = S.shellHist || [];
  S.shellHist.push(cmd);
  if (S.shellHist.length > 200) S.shellHist.shift();
  S.shellHistIdx = S.shellHist.length;
  shellAppend('cmd', cmd);
  let pp = '';
  if (needsPassphraseFor(host)) {
    pp = (S.shellPP && S.shellPP[host.id]) || '';
    if (!pp) {
      pp = await askPassphrase(`${host.alias} 的私钥密码`);
      if (pp === null) { shellAppend('err', '已取消执行'); return; }
      S.shellPP = S.shellPP || {};
      S.shellPP[host.id] = pp;
    }
  }
  shellAppend('note', '执行中…');
  const pending = $('#shellOut').lastElementChild;
  try {
    const r = await api(`/hosts/${host.id}/exec`, { method: 'POST', body: { command: cmd, passphrase: pp } });
    if (pending) pending.remove();
    shellAppend('out', (r && r.output) || '(无输出)');
  } catch (e) {
    if (pending) pending.remove();
    shellAppend('err', (e && e.message) || String(e));
  }
}


/* ============ 主机内页：命令行 ============ */


// ---------- 系统体检 / 自动修复 ----------
async function viewHostDoctor(host, main) {
  main.innerHTML = `<div class="card">
      <div class="card-head"><h3>系统体检</h3>
        <div class="row gap8"><button class="btn sm primary" data-doc-run>重新体检</button></div>
      </div>
      <div class="card-body">
        <div class="small muted">检查磁盘 / inode、负载、内存、Docker、Caddy、时间同步与启动失败的服务。可自动修复的项目会显示修复按钮，修复动作只做重启与清理，不删除数据。</div>
        <div id="docIssues" style="margin-top:14px"><div class="muted small">体检中…</div></div>
      </div>
    </div>`;
  const box = main.querySelector('#docIssues');
  const pp = async () => (needsPassphraseFor(host) ? await askPassphrase() : '');
  const sevBadge = (s) => s === 'critical' ? '<span class="badge err">严重</span>' : s === 'warning' ? '<span class="badge warn">警告</span>' : '<span class="badge">提示</span>';

  const render = (issues, checkedAt) => {
    const list = issues || [];
    if (!list.length) {
      box.innerHTML = `<div class="empty">未发现问题${checkedAt ? '（' + new Date(checkedAt * 1000).toLocaleString() + ' 检查）' : ''}</div>`;
      return;
    }
    box.innerHTML = `<div class="row gap8" style="margin-bottom:8px">
        <span class="small muted">${checkedAt ? '检查于 ' + new Date(checkedAt * 1000).toLocaleString() : ''}</span>
        ${list.some((i) => i.fixable) ? '<button class="btn sm" data-doc-fixall style="margin-left:auto">全部修复</button>' : ''}
      </div>` + list.map((i) => `<div class="card" style="padding:12px 14px;margin-bottom:10px">
        <div class="row gap8"><b>${esc(i.title)}</b>${sevBadge(i.severity)}
          ${i.fixable ? `<button class="btn sm ghost" data-doc-fix="${esc(i.id)}" style="margin-left:auto">修复</button>` : ''}</div>
        <div class="small muted" style="margin-top:6px">${esc(i.detail)}</div>
        ${i.fixable && i.fixLabel ? `<div class="small" style="margin-top:6px">修复方式：${esc(i.fixLabel)}</div>` : ''}
      </div>`).join('');
  };

  const run = async () => {
    box.innerHTML = '<div class="muted small">体检中…</div>';
    try {
      const pass = await pp();
      if (pass === null) return;
      const r = await api(`/hosts/${host.id}/doctor`, { method: 'POST', body: { passphrase: pass } });
      render(r.issues, r.checkedAt);
    } catch (e) {
      box.innerHTML = `<div class="muted">体检失败：${esc(e.message)}</div>`;
    }
  };

  const fix = async (ids) => {
    if (!ids.length) return;
    const pass = await pp();
    if (pass === null) return;
    box.innerHTML = '<div class="muted small">修复中…</div>';
    try {
      const r = await api(`/hosts/${host.id}/doctor/fix`, { method: 'POST', body: { passphrase: pass, ids } });
      if (r.fixed && r.fixed.length) toast(`已修复 ${r.fixed.length} 项`);
      if (r.failed && r.failed.length) toast('部分修复失败：' + r.failed.join('；'), 'err');
      render(r.issues, r.checkedAt);
    } catch (e) {
      toast('修复失败：' + e.message, 'err');
      run();
    }
  };

  main.querySelector('[data-doc-run]').onclick = run;
  box.addEventListener('click', (e) => {
    const one = e.target.closest('[data-doc-fix]');
    const all = e.target.closest('[data-doc-fixall]');
    if (one) fix([one.dataset.docFix]);
    else if (all) {
      const ids = [...box.querySelectorAll('[data-doc-fix]')].map((b) => b.dataset.docFix);
      fix(ids);
    }
  });
  run();
}

// ---------- 备份 / 恢复 ----------
async function viewHostBackup(host, main) {
  main.innerHTML = `<div class="card">
      <div class="card-head"><h3>备份与恢复</h3>
        <div class="row gap8">
          <button class="btn sm primary" data-bk-new>创建备份</button>
          <button class="btn sm" data-bk-upload>上传备份</button>
          <button class="btn sm" data-bk-refresh>刷新</button>
        </div>
      </div>
      <div class="card-body">
      <div class="small muted">备份内容：应用 compose 与参数、站点文件、Caddy 配置、crontab / UFW / 容器清单，可选数据卷。文件保存在服务器 <code>/opt/opsbox/backups</code>，可下载到本地。</div>
      <div class="table-wrap" style="margin-top:12px"><table>
        <thead><tr><th>备份文件</th><th class="num">大小</th><th>时间</th><th class="th-actions">操作</th></tr></thead>
        <tbody id="bkRows"><tr><td colspan="4" class="muted">加载中…</td></tr></tbody>
      </table></div>
      </div>
    </div>`;
  const rows = main.querySelector('#bkRows');
  const pp = async () => (needsPassphraseFor(host) ? await askPassphrase() : '');

  const load = async () => {
    try {
      const pass = await pp();
      if (pass === null) return;
      const r = await api(`/hosts/${host.id}/backup/list`, { method: 'POST', body: { passphrase: pass } });
      const items = (r && r.backups) || [];
      if (!items.length) {
        rows.innerHTML = '<tr><td colspan="4" class="muted">还没有备份。点击右上角「创建备份」生成第一份。</td></tr>';
        return;
      }
      rows.innerHTML = items.map((b) => `<tr>
        <td><span class="mono">${esc(b.name)}</span></td>
        <td class="num">${fmtBytes(b.size)}</td>
        <td class="small muted">${new Date(typeof b.createdAt === 'number' ? b.createdAt * 1000 : b.createdAt).toLocaleString()}</td>
        <td class="td-actions"><div class="row gap6">
          <button class="btn sm ghost" data-bk-dl="${esc(b.name)}">下载</button>
          <button class="btn sm ghost" data-bk-restore="${esc(b.name)}">恢复</button>
          <button class="btn sm ghost danger" data-bk-del="${esc(b.name)}">删除</button>
        </div></td></tr>`).join('');
    } catch (e) {
      rows.innerHTML = `<tr><td colspan="4" class="muted">读取失败：${esc(e.message)}</td></tr>`;
    }
  };

  main.querySelector('[data-bk-refresh]').onclick = load;
  main.querySelector('[data-bk-new]').onclick = () => openBackupNew(host, load);
  main.querySelector('[data-bk-upload]').onclick = async () => {
    const inp = document.createElement('input');
    inp.type = 'file';
    inp.accept = '.tar,application/x-tar';
    inp.onchange = async () => {
      const f = inp.files && inp.files[0];
      if (!f) return;
      if (!/^opsbox-backup-\d{8}-\d{6}\.tar$/.test(f.name)) {
        toast('文件名需符合 opsbox-backup-YYYYMMDD-HHMMSS.tar', 'err');
        return;
      }
      const pass = await pp();
      if (pass === null) return;
      const fd = new FormData();
      fd.append('name', f.name);
      fd.append('passphrase', pass);
      fd.append('file', f, f.name);
      toast('上传中…', 'info');
      try {
        const r = await api(`/hosts/${host.id}/backup/upload`, { method: 'POST', body: fd });
        toast(`已上传 ${r.name}（${fmtBytes(r.size)}）`, 'ok');
        load();
      } catch (err) { toast('上传失败：' + err.message, 'err'); }
    };
    inp.click();
  };

  rows.addEventListener('click', async (e) => {
    const dl = e.target.closest('[data-bk-dl]');
    const rs = e.target.closest('[data-bk-restore]');
    const del = e.target.closest('[data-bk-del]');
    if (dl) {
      const pass = await pp();
      if (pass === null) return;
      const q = new URLSearchParams({ name: dl.dataset.bkDl, token: S.token, passphrase: pass });
      window.open(`/api/hosts/${host.id}/backup/download?${q}`, '_blank');
    } else if (rs) {
      const pass = await pp();
      if (pass === null) return;
      const ok = await confirmModal('恢复备份', `将把 ${esc(rs.dataset.bkRestore)} 的文件解包到 /opt/opsbox，并恢复数据卷与重启应用容器。<br><br>这会覆盖当前应用配置与站点文件，建议先创建一份新备份。`, '确认恢复', true);
      if (!ok) return;
      try {
        const r = await api(`/hosts/${host.id}/backup/restore`, { method: 'POST', body: { name: rs.dataset.bkRestore, passphrase: pass, volumes: true, restart: true } });
        toast(`恢复任务已启动 · ${r.taskId.slice(0, 8)}，可在任务记录查看进度`, 'ok');
      } catch (err) { toast('恢复失败：' + err.message, 'err'); }
    } else if (del) {
      const pass = await pp();
      if (pass === null) return;
      const ok = await confirmModal('删除备份', `确定删除 ${esc(del.dataset.bkDel)}？此操作不可恢复。`, '删除', true);
      if (!ok) return;
      try {
        await api(`/hosts/${host.id}/backup/delete`, { method: 'POST', body: { name: del.dataset.bkDel, passphrase: pass } });
        toast('已删除备份');
        load();
      } catch (err) { toast('删除失败：' + err.message, 'err'); }
    }
  });
  load();
}

function openBackupNew(host, onDone) {
  const mask = openModal({
    title: '创建备份',
    body: `<div class="small muted" style="margin-bottom:8px">备份会打包应用配置、站点文件与清单；勾选数据卷会额外备份容器数据。</div>
      <label class="row gap8" style="margin:10px 0;cursor:pointer"><input type="checkbox" id="bkStop" checked> 备份前暂停 OpsBox 应用容器（完成后自动恢复，避免数据不一致）</label>
      <label class="row gap8" style="margin:10px 0;cursor:pointer"><input type="checkbox" id="bkVol" checked> 包含数据卷（数据量大时耗时更久）</label>`,
    footer: `<button class="btn ghost" data-close>取消</button><button class="btn primary" id="bkGo">开始备份</button>`,
  });
  mask.querySelector('#bkGo').onclick = async () => {
    const stopApps = mask.querySelector('#bkStop').checked;
    const volumes = mask.querySelector('#bkVol').checked;
    const pass = needsPassphraseFor(host) ? await askPassphrase() : '';
    if (pass === null) return;
    closeModal();
    try {
      const r = await api(`/hosts/${host.id}/backup/run`, { method: 'POST', body: { passphrase: pass, stopApps, volumes } });
      toast(`备份任务已启动 · ${r.taskId.slice(0, 8)}，可稍后刷新列表查看`, 'ok');
      setTimeout(onDone, 2500);
    } catch (err) { toast('创建备份失败：' + err.message, 'err'); }
  };
}

function closeTerm(id) {
  const st = id ? S.shells[id] : S.curShell;
  if (!st) return;
  try { if (st.ws) st.ws.close(); } catch (_) {}
  try { if (st.term) st.term.dispose(); } catch (_) {}
  delete S.shells[st.hostId];
  if (S.curShell === st) S.curShell = null;
}

function shellPrune() {
  const ids = Object.keys(S.shells);
  while (ids.length > 4) {
    const id = ids.shift();
    closeTerm(id);
  }
}

function termSend(text) {
  const st = S.curShell;
  if (st && st.ws && st.ws.readyState === 1) st.ws.send(text);
}

function updateShellMaxBtn() {
  const btn = document.querySelector('[data-act="shellMax"]');
  if (btn && S.curShell) btn.textContent = S.curShell.full ? '还原' : '最大化';
}

function termFontPx() {
  const v = parseInt(localStorage.getItem('opsbox.termFont') || '13', 10);
  return v >= 10 && v <= 24 ? v : 13;
}

function applyTermFont(delta) {
  const next = Math.min(24, Math.max(10, termFontPx() + delta));
  localStorage.setItem('opsbox.termFont', String(next));
  if (S.curShell && S.curShell.term) { S.curShell.term.options.fontSize = next; }
  const lbl = $('#termFontLbl');
  if (lbl) lbl.textContent = next + 'px';
  setTimeout(() => { if (S.curShell) { try { S.curShell.fit.fit(); } catch (_) {} } }, 30);
}

function createShell(host, box) {
  const term = new Terminal({
    cursorBlink: true,
    fontSize: termFontPx(),
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
    scrollback: 3000,
    theme: {
      background: '#0b1220', foreground: '#d7e1f3', cursor: '#7aa2ff',
      selectionBackground: '#26406b', black: '#1b2333', red: '#ff6b6b',
      green: '#51cf66', yellow: '#fcc419', blue: '#5c9dff', magenta: '#c77dff',
      cyan: '#4dd4ac', white: '#e6edf7', brightBlack: '#5b6a85',
    },
  });
  const fit = new FitAddon.FitAddon();
  term.loadAddon(fit);
  term.open(box);
  return { hostId: host.id, host, term, fit, ws: null, box, closed: false, full: false, openedAt: Date.now() };
}

function connectShell(host, st) {
  (async () => {
    let pp = '';
    if (needsPassphraseFor(host)) {
      pp = await askPassphrase(host.alias + ' 的私钥密码');
      if (pp === null) { st.term.writeln('已取消：需要私钥密码才能建立终端。'); st.closed = true; return; }
    }
    const proto = location.protocol === 'https:' ? 'wss' : 'ws';
    const qs = new URLSearchParams({
      token: S.token,
      passphrase: pp || '',
      cols: String(st.term.cols || 120),
      rows: String(st.term.rows || 32),
    });
    const ws = new WebSocket(`${proto}://${location.host}/api/hosts/${host.id}/pty?${qs.toString()}`);
    ws.binaryType = 'arraybuffer';
    st.ws = ws;
    ws.onopen = () => { try { st.fit.fit(); } catch (_) {} };
    ws.onmessage = (ev) => {
      if (ev.data instanceof ArrayBuffer) st.term.write(new Uint8Array(ev.data));
      else st.term.write(String(ev.data));
    };
    ws.onclose = () => { st.closed = true; try { st.term.writeln('\r\n[连接已关闭]'); } catch (_) {} };
    ws.onerror = () => { try { st.term.writeln('\r\n[连接出错，请检查主机连通性或私钥密码]'); } catch (_) {} };
    st.term.onData((d) => { if (st.ws && st.ws.readyState === 1) st.ws.send(d); });
    st.term.onResize((e) => {
      if (st.ws && st.ws.readyState === 1) st.ws.send(JSON.stringify({ type: 'resize', cols: e.cols, rows: e.rows }));
    });
    if (needsPassphraseFor(host)) S.passCache = Object.assign({}, S.passCache, { [host.id]: pp });
    st.term.focus();
  })();
}

function viewHostShell(host, main) {
  S.shells = S.shells || {};
  const head = host.authType === 'key' ? 'SSH 私钥' : '密码';
  main.innerHTML = `
    <div class="card shell-card">
      <div class="shell-head">
        <div>
          <div class="page-title" style="font-size:17px;margin:0">终端</div>
          <div class="page-sub" style="margin:4px 0 0">${esc(host.username)}@${esc(host.ip)}:${host.port} · ${head}认证 · 交互式 SSH 终端</div>
        </div>
        <div class="inline-acts">
          <button class="btn" data-act="termFont" data-delta="-1" title="缩小字号">A−</button>
          <span class="muted small" id="termFontLbl">${termFontPx()}px</span>
          <button class="btn" data-act="termFont" data-delta="1" title="放大字号">A+</button>
          <button class="btn" data-act="shellMax">最大化</button>
          <button class="btn" data-act="shellClear">清屏</button>
          <button class="btn" data-act="shellCopy">复制选中</button>
          <button class="btn" data-act="shellClose" title="关闭该主机的 SSH 会话">断开</button>
        </div>
      </div>
      <div class="shell-term" id="term"></div>
      <div class="shell-quick">${shellQuickHTML()}</div>
    </div>`;

  const card = main.querySelector('.shell-card');
  if (typeof Terminal === 'undefined') {
    main.querySelector('#term').innerHTML = '<div class="muted small" style="padding:14px">终端组件加载失败：请确认 /vendor/xterm.min.js 可访问。</div>';
    return;
  }
  let st = S.shells[host.id];
  if (!st) {
    st = createShell(host, main.querySelector('#term'));
    S.shells[host.id] = st;
    connectShell(host, st);
    shellPrune();
  } else {
    st.host = host;
    main.querySelector('#term').replaceWith(st.box);
  }
  S.curShell = st;
  card.classList.toggle('shell-full', !!st.full);
  updateShellMaxBtn();

  const bindChips = () => {
    main.querySelectorAll('.shell-quick [data-qgroup]').forEach((b) => {
      b.addEventListener('click', () => {
        S.shellGroup = b.dataset.qgroup;
        const q = main.querySelector('.shell-quick');
        if (q) { q.innerHTML = shellQuickHTML(); bindChips(); }
      });
    });
    main.querySelectorAll('.shell-quick [data-cmd]').forEach((b) => {
      b.addEventListener('click', () => {
        if (!st.ws || st.ws.readyState !== 1) { toast('终端还没连上', 'bad'); return; }
        termSend(b.dataset.cmd + '\n');
        st.term.focus();
      });
    });
  };
  bindChips();
  if (!S.shellCommands || !S.shellCommands.length) {
    api('/shell/commands').then((r) => {
      S.shellCommands = (r && r.commands) || [];
      const q = main.querySelector('.shell-quick');
      if (q) { q.innerHTML = shellQuickHTML(); bindChips(); }
    }).catch(() => { S.shellCommands = []; });
  }

  setTimeout(() => { try { st.fit.fit(); } catch (_) {} if (!st.closed) st.term.focus(); }, 60);
}

function toggleShellMax(force) {
  const st = S.curShell;
  const card = document.querySelector('.shell-card');
  if (!st || !card) return;
  st.full = typeof force === 'boolean' ? force : !st.full;
  card.classList.toggle('shell-full', st.full);
  updateShellMaxBtn();
  setTimeout(() => { try { st.fit.fit(); } catch (_) {} st.term.focus(); }, 60);
}

window.addEventListener('resize', () => { if (S.curShell && document.contains(S.curShell.box)) { try { S.curShell.fit.fit(); } catch (_) {} } });

/* ============ 主机内页：计划任务 ============ */
async function ensurePass(host) {
  if (!needsPassphraseFor(host)) return '';
  S.passCache = S.passCache || {};
  if (S.passCache[host.id]) return S.passCache[host.id];
  const v = await askPassphrase(`${host.alias} 的私钥密码`);
  if (v === null) throw new Error('已取消');
  S.passCache[host.id] = v;
  return v;
}

function cronMeta(line, idx) {
  const off = line.startsWith('#opsbox-off ');
  const body = off ? line.slice('#opsbox-off '.length) : line;
  if (!off && (body.trim().startsWith('#') || /^[A-Za-z_][A-Za-z0-9_]*=/.test(body.trim()))) {
    return { idx, off: false, kind: 'other', raw: line };
  }
  let schedule = '', command = '';
  if (body.trim().startsWith('@')) {
    const m = body.trim().match(/^(\S+)\s+(.*)$/);
    schedule = m ? m[1] : body.trim();
    command = m ? m[2] : '';
  } else {
    const p = body.trim().split(/\s+/);
    schedule = p.slice(0, 5).join(' ');
    command = p.slice(5).join(' ');
  }
  return { idx, off, kind: 'job', schedule, command, raw: line };
}

function renderCron(lines) {
  if (!lines.length) return '<div class="muted small">还没有计划任务，点右上角「＋ 添加任务」创建。</div>';
  const jobs = lines.map((l, i) => cronMeta(l, i));
  const active = jobs.filter((j) => j.kind === 'job' && !j.off).length;
  const rows = jobs.map((j) => {
    if (j.kind === 'other') return `<tr><td class="mono small" colspan="4" style="color:var(--muted)">${esc(j.raw)}</td></tr>`;
    return `<tr>
      <td class="mono small">${esc(j.schedule)}</td>
      <td class="mono small" style="max-width:520px;word-break:break-all">${esc(j.command)}</td>
      <td>${j.off ? '<span class="badge warn">已停用</span>' : '<span class="badge ok">启用中</span>'}</td>
      <td style="text-align:right"><div class="inline-acts" style="justify-content:flex-end">
        <button class="btn sm" data-act="cronToggle" data-id="${j.idx}">${j.off ? '启用' : '停用'}</button>
        <button class="btn sm danger" data-act="cronDel" data-id="${j.idx}">删除</button>
      </div></td></tr>`;
  }).join('');
  return `<div class="small muted" style="margin-bottom:8px">共 ${jobs.length} 行，其中启用中 ${active} 个</div>
    <div class="table-wrap"><table><thead><tr><th>执行时间</th><th>命令</th><th>状态</th><th></th></tr></thead><tbody>${rows}</tbody></table></div>`;
}

async function viewHostCron(host, main) {
  S.cronHost = host.id;
  main.innerHTML = `
    <div class="card">
      <div class="card-head"><h3>计划任务</h3><div class="inline-acts"><button class="btn" data-act="cronRefresh">刷新</button><button class="btn pri" data-act="cronAdd">＋ 添加任务</button></div></div>
      <div class="card-body" id="cronBody"><div class="muted small">加载中…</div></div>
    </div>
    <div class="hint small muted" style="margin-top:8px">维护当前登录用户（root 即系统级）的 crontab；停用的任务以 <span class="mono">#opsbox-off</span> 开头。</div>`;
  await loadCron(host.id);
}

async function loadCron(hostId) {
  const body = $('#cronBody');
  if (!body) return;
  const host = (S.hosts || []).find((h) => h.id === hostId);
  if (!host) return;
  try {
    const pass = await ensurePass(host);
    const r = await api(`/hosts/${hostId}/cron`, { method: 'POST', body: { passphrase: pass } });
    S.cronLines = r.lines || [];
    body.innerHTML = renderCron(S.cronLines);
  } catch (e) {
    body.innerHTML = `<div class="muted small" style="color:#b42318">读取失败：${esc(e.message)}</div>`;
  }
}

async function openCronAdd() {
  const host = (S.hosts || []).find((h) => h.id === S.cronHost);
  if (!host) return;
  const presets = [
    ['每天 03:00', '0 3 * * *'],
    ['每小时整点', '0 * * * *'],
    ['每 10 分钟', '*/10 * * * *'],
    ['每周一 03:00', '0 3 * * 1'],
    ['开机启动', '@reboot'],
    ['每天 00:00', '@daily'],
    ['自定义', ''],
  ];
  const opts = presets.map(([n, v], i) => `<option value="${esc(v)}" ${i === 0 ? 'selected' : ''}>${esc(n)}</option>`).join('');
  const mask = openModal({
    title: `添加计划任务 · ${host.alias}`,
    body: `<label>执行时间</label><select id="cronPreset" class="input">${opts}</select>
      <div id="cronExprWrap" style="margin-top:10px;display:none"><label>时间表达式</label>
        <input id="cronExpr" class="input mono" placeholder="例如 0 3 * * * 或 @reboot"><div class="hint small muted">5 段 cron：分 时 日 月 周，也支持 @reboot/@daily/@hourly 等</div></div>
      <label style="margin-top:12px">命令</label>
      <input id="cronCmd" class="input mono" placeholder="例如 /opt/backup.sh >> /var/log/backup.log 2>&1">`,
    footer: '<button class="btn" data-no>取消</button><button class="btn pri" data-yes>添加</button>',
  });
  const sel = mask.querySelector('#cronPreset');
  const exprWrap = mask.querySelector('#cronExprWrap');
  sel.onchange = () => { exprWrap.style.display = sel.value === '' ? '' : 'none'; };
  mask.querySelector('[data-yes]').onclick = async () => {
    const schedule = sel.value === '' ? mask.querySelector('#cronExpr').value.trim() : sel.value;
    const command = mask.querySelector('#cronCmd').value.trim();
    if (!schedule) { toast('请填写时间表达式', 'err'); return; }
    if (!command) { toast('请填写命令', 'err'); return; }
    try {
      const pass = await ensurePass(host);
      const r = await api(`/hosts/${host.id}/cron/add`, { method: 'POST', body: { schedule, command, passphrase: pass } });
      S.cronLines = r.lines || [];
      closeModal();
      $('#cronBody').innerHTML = renderCron(S.cronLines);
      toast('已添加计划任务', 'ok');
    } catch (e) { toast('添加失败：' + e.message, 'err'); }
  };
}

async function cronAction(kind, idx) {
  const host = (S.hosts || []).find((h) => h.id === S.cronHost);
  if (!host) return;
  try {
    const pass = await ensurePass(host);
    const r = await api(`/hosts/${host.id}/cron/${kind}`, { method: 'POST', body: { index: Number(idx), passphrase: pass } });
    S.cronLines = r.lines || [];
    $('#cronBody').innerHTML = renderCron(S.cronLines);
    toast(kind === 'delete' ? '已删除任务' : '状态已更新', 'ok');
  } catch (e) { toast('操作失败：' + e.message, 'err'); }
}


/* ============ 代码编辑器（CodeMirror 5，本地 vendored） ============ */
function cmMode(path) {
  const b = String(path || '').split('/').pop().toLowerCase();
  if (b === 'dockerfile' || b.startsWith('dockerfile.')) return 'dockerfile';
  const ext = b.includes('.') ? b.split('.').pop() : '';
  const map = {
    js: 'javascript', mjs: 'javascript', cjs: 'javascript', json: 'application/json',
    yaml: 'yaml', yml: 'yaml', xml: 'xml', html: 'htmlmixed', htm: 'htmlmixed', vue: 'htmlmixed',
    css: 'css', scss: 'css', less: 'css', md: 'markdown', markdown: 'markdown',
    sh: 'shell', bash: 'shell', zsh: 'shell', toml: 'toml', py: 'python', sql: 'sql', go: 'go',
    conf: 'properties', ini: 'properties', env: 'properties', cfg: 'properties', properties: 'properties', nginx: 'nginx',
  };
  return map[ext] || 'properties';
}

function cmEditor(ta, opts = {}) {
  if (!window.CodeMirror || !ta) return null;
  const cm = CodeMirror.fromTextArea(ta, {
    mode: opts.mode || 'properties',
    lineNumbers: true,
    lineWrapping: opts.wrap !== false,
    indentUnit: 2,
    tabSize: 2,
    smartIndent: true,
    matchBrackets: true,
    autoCloseBrackets: !opts.readOnly,
    styleActiveLine: true,
    readOnly: opts.readOnly ? true : false,
    extraKeys: opts.onSave ? { 'Ctrl-S': opts.onSave, 'Cmd-S': opts.onSave } : {},
  });
  cm.on('focus', () => setTimeout(() => cm.refresh(), 0));
  setTimeout(() => cm.refresh(), 30);
  return cm;
}

/* ============ 视图：应用市场 ============ */

async function adoptProjectPrompt(btn) {
  const project = btn.dataset.project;
  const configFile = btn.dataset.config;
  const hostSel = document.querySelector('#adoptHost');
  const hostId = hostSel ? hostSel.value : '';
  const ppEl = document.querySelector('#adoptPP');
  const ok = await confirmModal('接管 compose 项目', `把 ${project} 纳入管理？不会重建或重启容器，只登记配置以便后续重启/查看。`, '接管', false);
  if (!ok) return;
  try {
    await api('/hosts/' + hostId + '/adopt/project', { method: 'POST', body: { project, configFile, passphrase: ppEl ? ppEl.value : '' } });
    closeModal();
    toast('已接管项目 ' + project);
    go('#/apps');
  } catch (e) { toast('接管项目失败：' + e.message, 'bad'); }
}

async function adoptDialog() {
  const hosts = (S.hosts || []).filter((h) => (h.protocol || 'ssh') === 'ssh');
  if (!hosts.length) { toast('先添加一台 SSH 主机', 'warn'); return; }
  const m = openModal({
    title: '接管已有服务',
    wide: true,
    body: `<div class="adopt-bar">
        <label class="small muted" for="adoptHost">主机</label>
        <select class="input" id="adoptHost">${hosts.map((h) => `<option value="${h.id}">${esc(h.alias)} · ${esc(h.ip)}</option>`).join('')}</select>
        <label class="small muted" for="adoptPP">私钥密码</label>
        <input class="input" id="adoptPP" type="password" placeholder="如需要" autocomplete="off">
        <button class="btn" id="adoptScan">获取配置</button>
        <span class="small muted" id="adoptScanInfo"></span>
      </div>
      <p class="small muted" style="margin:2px 0 0">读取 /opt/opsbox/apps/project.json，选择项目纳入管理（不重建容器、不扫描容器）。</p>
      <div id="adoptResult" style="margin-top:4px"></div>`,
    footer: '<button class="btn" data-close>关闭</button>',
  });
  const $ = (sel) => m.querySelector(sel);
  let picked = null;

  $('#adoptScan').onclick = async () => {
    const hostId = $('#adoptHost').value;
    const pp = $('#adoptPP').value || '';
    $('#adoptScanInfo').textContent = '读取中…';
    try {
      const r = await api(`/hosts/${hostId}/adopt/scan?passphrase=` + encodeURIComponent(pp));
      $('#adoptScanInfo').textContent = '';
      const list = r.projects || [];
      $('#adoptResult').innerHTML = `
        <div class="small muted" style="margin:8px 0">读取 /opt/opsbox/apps/project.json · 共 ${list.length} 个项目</div>
        <div class="table-wrap"><table class="table"><thead><tr><th>项目</th><th>状态</th><th>配置</th><th style="width:110px"></th></tr></thead><tbody>
        ${list.map((p) => `<tr><td>${esc(p.name)}</td><td class="small">${esc(p.status)}</td><td class="small muted">${esc(p.configFile)}</td>
          <td><button class="btn sm" data-act="adoptProjectPick" data-project="${esc(p.name)}" data-config="${esc(p.configFile)}" ${p.status === '已纳入管理' ? 'disabled' : ''}>纳入管理</button></td></tr>`).join('') || '<tr><td colspan="4" class="small muted">project.json 里还没有项目</td></tr>'}
        </tbody></table></div>
        <div id="adoptForm" style="display:none;margin-top:14px"></div>`;
    } catch (e) {
      $('#adoptScanInfo').textContent = '';
      toast('获取配置失败：' + e.message, 'bad');
    }
  };

  const showAdoptForm = () => {
    const f = $('#adoptForm');
    if (!picked) { f.style.display = 'none'; return; }
    const guess = picked.name.replace(/[^a-zA-Z0-9_.-]/g, '-').replace(/^[-_.]+/, '');
    f.style.display = 'block';
    f.innerHTML = `<div class="card"><div class="card-body">
        <div class="row gap8" style="flex-wrap:wrap">
          <label class="small muted">应用名<input class="input" id="adoptName" value="${esc(guess)}" style="max-width:200px"></label>
          <label class="small muted">域名（可选）<input class="input" id="adoptDomain" placeholder="app.example.com" style="max-width:220px"></label>
          <label class="small muted">端口<input class="input" id="adoptPort" type="number" style="max-width:110px"></label>
        </div>
        <div class="row gap8" style="margin-top:10px">
          <button class="btn" id="adoptPreviewBtn">预览</button>
          <button class="btn pri" id="adoptGo" disabled>确认接管</button>
        </div>
        <div id="adoptPreview" class="small" style="margin-top:10px"></div>
      </div></div>`;
    $('#adoptPreviewBtn').onclick = previewAdopt;
    $('#adoptGo').onclick = runAdopt;
  };

  const previewAdopt = async () => {
    const hostId = $('#adoptHost').value;
    const pp = $('#adoptPP').value || '';
    $('#adoptPreview').innerHTML = '<span class="muted">生成预览…</span>';
    try {
      const p = await api(`/hosts/${hostId}/adopt/preview?container=` + encodeURIComponent(picked.name) + '&passphrase=' + encodeURIComponent(pp));
      $('#adoptPort').value = $('#adoptPort').value || p.suggestPort || '';
      const warns = (p.warnings || []).map((w) => `<div>• ${esc(w)}</div>`).join('');
      $('#adoptPreview').innerHTML = `<div class="small muted" style="margin-bottom:6px">镜像 ${esc(p.image)} · 环境变量 ${p.envKeys} 个 · 挂载 ${(p.volumes || []).length} 个</div>
        ${warns ? `<div class="small" style="margin-bottom:8px">${warns}</div>` : ''}
        <pre class="code" style="max-height:220px;overflow:auto">${esc(p.compose)}</pre>`;
      $('#adoptGo').disabled = false;
    } catch (e) {
      $('#adoptPreview').innerHTML = '';
      toast('预览失败：' + e.message, 'bad');
    }
  };

  const runAdopt = async () => {
    const hostId = $('#adoptHost').value;
    const name = $('#adoptName').value.trim();
    const domain = $('#adoptDomain').value.trim();
    const port = parseInt($('#adoptPort').value, 10) || 0;
    if (!name) { toast('请填写应用名', 'warn'); return; }
    const ok = await confirmModal('接管容器', `接管 ${picked.name} 会停止并删除原容器，再用 compose 重建（数据卷保留）。继续？`, '确认接管', true);
    if (!ok) return;
    $('#adoptGo').disabled = true;
    try {
      const r = await api(`/hosts/${hostId}/adopt`, { method: 'POST', body: { container: picked.name, name, domain, port, passphrase: $('#adoptPP').value || '' } });
      closeModal();
      toast('已接管 ' + (r.deployment ? r.deployment.pkgTitle : name));
      if (r.siteWarning) toast(r.siteWarning, 'warn');
      go('#/apps');
    } catch (e) {
      $('#adoptGo').disabled = false;
      toast('接管失败：' + e.message, 'bad');
    }
  };
}

async function viewApps() {
  if (S.pkgView !== 'list' && S.pkgView !== 'grid') {
    try { S.pkgView = localStorage.getItem('opsbox.pkgView') || 'grid'; } catch (e) { S.pkgView = 'grid'; }
  }
  const [pkgs, deps, hosts] = await Promise.all([api('/packages'), api('/deployments'), api('/hosts')]);
  S.packages = pkgs; S.deployments = deps; S.hosts = hosts;
  if (S.appsHost && !hosts.some((h) => h.id === S.appsHost)) S.appsHost = '';
  const hostFilter = S.appsHost || '';
  const filteredDeps = hostFilter ? deps.filter((d) => d.hostId === hostFilter) : deps;
  const tab = S.appsTab === 'deployed' ? 'deployed' : 'packages';
  setCrumb('<b>应用市场</b>');
  setTopActions(`${tab === 'deployed' ? '<button class="btn ghost" data-act="importDeployments">导入</button><button class="btn ghost" data-act="exportDeployments">导出</button>' : ''}<button class="btn" data-act="adoptService">＋ 接管已有服务</button>`);
  const colors = { gitea: '#3a7d5c', wireguard: '#88171a', 'hermes-agent': '#c96442', shiqu: '#8b5e34' };
  const pkgView = S.pkgView === 'list' ? 'list' : 'grid';
  const pkgIcon = (p) => `<div class="pkg-icon" style="background:${colors[p.name] || '#5b6b85'}">${esc(p.title.slice(0, 1))}</div>`;
  const pkgVer = (v) => /^\d/.test(String(v || '')) ? 'v' + v : String(v || '');
  const pkgActions = (p, sm) => `<button class="btn ${sm ? 'sm ' : ''}pri" data-act="deployPkg" data-pkg="${p.name}" ${hosts.length ? '' : 'disabled'}>部署到 VPS</button>
        <button class="btn sm ghost" data-act="editPkg" data-pkg="${p.name}">编辑</button>
        <button class="btn sm ghost" data-act="exportPkg" data-pkg="${p.name}">导出</button>
        ${p.source === 'custom' ? `<button class="btn sm ghost danger" data-act="delPkg" data-pkg="${p.name}">删除</button>` : ''}`;
  const cards = pkgs.map((p) => `<div class="card pkg">
      <div class="pkg-top">${pkgIcon(p)}
        <div><h4>${esc(p.title)}</h4><div class="cat">${esc(p.category || '应用')}</div></div></div>
      <div class="desc">${esc(p.description || '')}</div>
      <div class="meta"><span class="badge">${p.needsDomain ? '需要域名' : '纯后端'}</span>
        ${p.memoryMb ? `<span class="badge">约 ${p.memoryMb} MB 内存</span>` : ''}
        <span class="badge">端口 ${p.port}</span></div>
      <div class="foot"><button class="btn pri" data-act="deployPkg" data-pkg="${p.name}" ${hosts.length ? '' : 'disabled'}>部署到 VPS</button>
        <span class="ver">${esc(pkgVer(p.version))}</span></div>
      <div class="row gap6 pkg-tools" style="margin-top:10px">
        <button class="btn sm ghost" data-act="editPkg" data-pkg="${p.name}">编辑</button>
        <button class="btn sm ghost" data-act="exportPkg" data-pkg="${p.name}">导出</button>
        ${p.source === 'custom' ? `<button class="btn sm ghost danger" data-act="delPkg" data-pkg="${p.name}">删除</button>` : ''}
      </div>
    </div>`).join('');
  const pkgRows = pkgs.map((p) => `<tr>
      <td class="pkg-name-cell"><div class="pkg-top">${pkgIcon(p)}<div><b>${esc(p.title)}</b><div class="cat">${esc(p.category || '应用')} · ${esc(pkgVer(p.version))}</div></div></div></td>
      <td class="small muted pkg-desc">${esc(p.description || '')}</td>
      <td class="small" style="white-space:nowrap">${p.needsDomain ? '需要域名' : '纯后端'}${p.memoryMb ? ` · 约 ${p.memoryMb} MB` : ''} · 端口 ${p.port}</td>
      <td class="td-actions"><button class="btn sm pri" data-act="deployPkg" data-pkg="${p.name}" ${hosts.length ? '' : 'disabled'}>部署到 VPS</button>
        <button class="btn sm ghost" data-act="editPkg" data-pkg="${p.name}">编辑</button>
        <button class="btn sm ghost" data-act="exportPkg" data-pkg="${p.name}">导出</button>
        ${p.source === 'custom' ? `<button class="btn sm ghost danger" data-act="delPkg" data-pkg="${p.name}">删除</button>` : ''}</td>
    </tr>`).join('');
  const depRows = filteredDeps.map((d) => {
    const host = hosts.find((h) => h.id === d.hostId);
    return `<tr class="click" data-act="openApp" data-id="${d.id}">
      <td><b>${esc(pt(d.pkgTitle))}</b><div class="small muted">${esc(d.domain || '无域名')}</div></td>
      <td>${statusBadge(d.status)}</td>
      <td class="small">${esc(host ? host.alias : '—')}</td>
      <td class="small mono">${esc(d.domain || '')}</td>
      <td class="small muted">${ago(d.createdAt)}</td>
      <td class="td-actions"><button class="btn sm ghost" data-act="rmDep" data-id="${d.id}">移除记录</button></td>
    </tr>`;
  }).join('');
  const pkgPane = `${noHostsHint('部署应用')}${pkgView === 'list'
    ? `<div class="card"><table class="pkg-list-table"><thead><tr><th>应用</th><th>描述</th><th>规格</th><th class="th-actions">操作</th></tr></thead><tbody>${pkgRows}</tbody></table></div>`
    : `<div class="pkg-grid">${cards}</div>`}`;
  const hostOpts = hosts.map((h) => `<option value="${h.id}" ${hostFilter === h.id ? 'selected' : ''}>${esc(h.alias)}</option>`).join('');
  const depPane = `<div class="card">
      <div class="card-head"><h3>已部署</h3><span class="hint">${filteredDeps.length}${hostFilter ? ` / ${deps.length}` : ''} 个</span>
        ${hosts.length ? `<select id="depHostFilter" class="input" style="margin-left:auto;width:auto;min-width:120px" onchange="S.appsHost=this.value;viewApps()"><option value="">全部主机</option>${hostOpts}</select>` : ''}
        ${deps.length ? '<button class="btn ghost sm" data-act="clearDeps" title="只删除本地记录，不会停止或删除服务器上的容器">清除全部记录</button>' : ''}</div>
      ${filteredDeps.length ? `<table><thead><tr><th>应用</th><th>状态</th><th>主机</th><th>域名</th><th>部署时间</th><th class="th-actions">操作</th></tr></thead><tbody>${depRows}</tbody></table>`
        : `<div class="empty">${deps.length ? '该主机下还没有部署记录' : '还没有部署记录'}</div>`}
    </div>`;
  $('#view').innerHTML = `
    <div class="page-head"><div><h1 class="page-title">应用市场</h1><div class="page-sub">选一个应用包，一键装到任意 VPS：自动建目录、起容器、绑域名、签 HTTPS 证书</div></div>
      ${tab === 'packages' ? `<div class="row gap8 pkg-view">
        <div class="seg" role="group">
          <button class="seg-btn ${pkgView === 'grid' ? 'on' : ''}" data-act="pkgViewMode" data-mode="grid" title="网格视图">▦ 网格</button>
          <button class="seg-btn ${pkgView === 'list' ? 'on' : ''}" data-act="pkgViewMode" data-mode="list" title="列表视图">☰ 列表</button>
        </div>
        <button class="btn" data-act="importPkg">导入应用包</button>
      </div>` : ''}</div>
    <div class="tabs" role="tablist">
      <button class="tab ${tab === 'packages' ? 'on' : ''}" role="tab" data-act="appsTab" data-tab="packages">应用包<span class="cnt">${pkgs.length}</span></button>
      <button class="tab ${tab === 'deployed' ? 'on' : ''}" role="tab" data-act="appsTab" data-tab="deployed">已部署<span class="cnt">${deps.length}</span></button>
    </div>
    ${tab === 'packages' ? pkgPane : depPane}`;
  updateSideStats();
}

async function openPkgEditor(name) {
  let raw;
  try { raw = await api('/packages/' + name + '/raw'); } catch (e) { toast('读取失败：' + e.message, 'err'); return; }
  const mask = openModal({
    title: '编辑应用包 · ' + name,
    wide: true,
    body: `<div class="small muted" style="margin-bottom:6px">manifest.yaml</div>
      <textarea id="pkgMan" class="mono" spellcheck="false" style="width:100%;height:250px;font-size:12px">${esc(raw.manifest)}</textarea>
      <div class="small muted" style="margin:12px 0 6px">compose.yaml.tmpl（模板变量：{{ .P "参数key" }}、{{ .Domain }}、{{ .Port }}）</div>
      <textarea id="pkgCompose" class="mono" spellcheck="false" style="width:100%;height:250px;font-size:12px">${esc(raw.compose)}</textarea>`,
    footer: `<button class="btn ghost" data-close>取消</button><button class="btn primary" id="pkgSave">保存</button>`,
  });
  mask.querySelector('#pkgSave').onclick = async () => {
    const body = { manifest: mask.querySelector('#pkgMan').value, compose: mask.querySelector('#pkgCompose').value };
    try {
      await api('/packages/' + name, { method: 'PUT', body });
      closeModal();
      toast('已保存');
      viewApps();
    } catch (e) { toast('保存失败：' + e.message, 'err'); }
  };
}

function exportPackage(name) {
  window.open('/api/packages/' + name + '/export?token=' + encodeURIComponent(S.token), '_blank');
}

async function deletePackage(name) {
  const ok = await confirmModal('删除应用包', `确定删除自定义应用包 <b>${esc(name)}</b>？已部署到服务器的应用不受影响。`, '删除', true);
  if (!ok) return;
  try {
    await api('/packages/' + name, { method: 'DELETE' });
    toast('已删除');
    viewApps();
  } catch (e) { toast('删除失败：' + e.message, 'err'); }
}

function importPackage() {
  const inp = document.createElement('input');
  inp.type = 'file';
  inp.accept = '.zip,application/zip';
  inp.onchange = async () => {
    const f = inp.files && inp.files[0];
    if (!f) return;
    const fd = new FormData();
    fd.append('file', f, f.name);
    toast('导入中…', 'info');
    try {
      const r = await api('/packages/import', { method: 'POST', body: fd });
      toast('已导入应用包：' + r.name, 'ok');
      viewApps();
    } catch (e) { toast('导入失败：' + e.message, 'err'); }
  };
  inp.click();
}

async function deleteDeploymentRecord(id) {
  const dep = (S.deployments || []).find((x) => x.id === id);
  const adopted = !!dep && dep.kind === 'adopted';
  const project = !!dep && dep.kind === 'project';
  const ok = project
    ? await confirmModal('移除项目管理', '只删除本地记录，不会停止或删除容器。', '移除', true)
    : adopted
    ? await confirmModal('停止并移除接管容器', '会停止并删除接管的容器（数据卷保留），同时删除本地记录。', '停止并移除', true)
    : await confirmModal('卸载应用', '会停止并删除容器、删除 VPS 上的应用目录（数据卷保留），并清除本地记录。', '停止并卸载', true);
  if (!ok) return;
  try {
    await api('/deployments/' + id + (project ? '' : '?purge=1'), { method: 'DELETE' });
    toast(project ? '已移除项目记录' : '已卸载');
    viewApps();
  } catch (e) { toast('清除失败：' + e.message, 'err'); }
}

async function refreshHostRegion(id) {
  try {
    const h = await api('/hosts/' + id + '/region', { method: 'POST' });
    const i = (S.hosts || []).findIndex((x) => x.id === id);
    if (i >= 0) S.hosts[i] = h;
    toast('地区已更新：' + (h.region || '—'));
    await viewHost(id);
  } catch (e) { toast('刷新地区失败：' + e.message, 'bad'); }
}

async function removeDeploymentRecord(id) {
  const ok = await confirmModal('移除记录', '只删除本地记录，不会停止或删除服务器上的容器（在应用详情页可执行卸载）。', '移除记录', true);
  if (!ok) return;
  try {
    await api('/deployments/' + id, { method: 'DELETE' });
    toast('已移除记录');
    viewApps();
  } catch (e) { toast('移除失败：' + e.message, 'err'); }
}

async function clearDeploymentRecords() {
  const list = (S.deployments || []).slice();
  if (!list.length) return;
  const ok = await confirmModal('清除全部部署记录', `将删除全部 ${list.length} 条本地部署记录，不会卸载服务器上的应用或数据。`, '全部清除', true);
  if (!ok) return;
  for (const d of list) {
    try { await api('/deployments/' + d.id, { method: 'DELETE' }); } catch (e) {}
  }
  toast('已清除全部部署记录');
  viewApps();
}

/* ============ 视图：部署向导 ============ */
async function viewDeploy(pkgName, hostId) {
  const [pkgs, hosts, keys, settings] = await Promise.all([
    api('/packages'), api('/hosts'), api('/keys'), api('/settings').catch(() => ({})),
  ]);
  S.packages = pkgs; S.hosts = hosts; S.keys = keys; S.settings = settings || {};
  if (!S.keys.length) S.keys = await api('/keys').catch(() => []);
  const pkg = pkgs.find((p) => p.name === pkgName);
  if (!pkg) { setCrumb('<b>应用市场</b>'); $('#view').innerHTML = '<div class="empty">应用包不存在</div>'; return; }
  const memKey = 'opsbox.deployForm.' + pkg.name;
  let mem = {};
  try { mem = JSON.parse(localStorage.getItem(memKey) || '{}') || {}; } catch (e) { mem = {}; }
  setCrumb(`<a href="#/apps">应用市场</a> / <b>部署 ${esc(pt(pkg.title))}</b>`);
  setTopActions('');
  const sshHosts = hosts.filter((h) => (h.protocol || 'ssh') === 'ssh');
  const selHost = hostId || mem.hostId || '';
  const hostOpts = sshHosts.map((h) => `<option value="${h.id}" ${h.id === selHost ? 'selected' : ''}>${esc(h.alias)} · ${esc(h.ip)}</option>`).join('');
  const pparams = (pkg.params || []).filter((p) => !p.hidden).map((p) => {
    const help = p.help ? `<div class="small muted" style="margin-top:3px">${esc(pt(p.help))}</div>` : '';
    const def0 = p.secret ? '' : (p.default || '');
    const def = (mem.params && typeof mem.params[p.key] === 'string') ? mem.params[p.key] : def0;
    if (p.options && p.options.length) {
      const cur = def || p.options[0].value;
      const opts = p.options.map((o) => `<option value="${esc(o.value)}" ${o.value === cur ? 'selected' : ''}>${esc(pt(o.label || o.value))}</option>`).join('');
      return `<div class="full"><label>${esc(pt(p.label || p.key))}</label>
        <select data-param="${esc(p.key)}">${opts}</select>${help}</div>`;
    }
    const ph = p.secret ? (p.generate ? '留空自动生成' : '请输入') : (p.default || '');
    const mustFill = p.required && !p.generate;
    return `<div class="full"><label>${esc(pt(p.label || p.key))}${p.required ? ' <span style="color:var(--bad)">*</span>' : ''}</label>
      <input data-param="${esc(p.key)}" type="${p.secret ? 'password' : 'text'}" value="${esc(def)}" placeholder="${esc(ph)}" ${mustFill ? 'required' : ''}>${help}</div>`;
  }).join('');
  $('#view').innerHTML = `
    <div class="page-head"><div><h1 class="page-title">部署 ${esc(pt(pkg.title))}</h1>
      <div class="page-sub">${esc(pt(pkg.description || ''))}</div></div></div>
    <div class="steps"><div class="step on"><span class="n">1</span>选择目标</div><div class="step-line"></div>
      <div class="step"><span class="n">2</span>填写参数</div><div class="step-line"></div><div class="step"><span class="n">3</span>执行部署</div></div>
    ${sshHosts.length ? '' : `<div class="card" style="margin-bottom:16px"><div class="card-body small muted">没有可用的 SSH 主机（FTP 主机仅做文件管理），<a href="#/hosts">先添加主机</a>。</div></div>`}
    <div class="${(pkg.params || []).length ? 'grid2 stack' : 'stack'}">
      <div class="card"><div class="card-head"><h3>目标与访问</h3></div><div class="card-body">
        <label>目标 VPS</label>
        <select id="fHost">${hostOpts || '<option value="">无可用主机</option>'}</select>
        <div style="height:12px"></div>
        ${(pkg.needsDomain || pkg.optionalDomain) ? `<label>域名${pkg.needsDomain ? '（完整域名，DNS 已解析到这台 VPS）' : '（可选，不填则走 IP:端口）'}</label>
          <input id="fDomain" value="${esc(mem.domain || '')}" placeholder="如 git.example.com">
          <div class="small muted" style="margin-top:4px">${pkg.needsDomain ? "Caddy 会自动申请 Let's Encrypt 证书；80/443 需保持可用。" : "不填：直接 http://IP:端口；填了：Caddy 自动申请证书并走 HTTPS。"}</div>` : (pkg.publicPort ? `<div class="small muted">该应用不需要域名，直接通过 http://服务器IP:端口 访问（明文 HTTP）。</div>` : `<div class="small muted">该应用不需要域名，只在本机 127.0.0.1 上提供端口。</div>`)}
        <div style="height:12px"></div>
        <label>容器端口</label>
        <input id="fPort" type="number" value="${esc(String(mem.port || pkg.port))}" min="1" max="65535">
        <div style="height:12px"></div>
        <label>部署目录（可选）</label>
        <input id="fDir" value="${esc(mem.dir || '')}" placeholder="${esc('/opt/opsbox/apps/' + (pkg.dir || pkg.name))}">
        <div class="small muted" style="margin-top:4px">留空使用默认路径；自定义需绝对路径，不能是系统目录。</div>
        ${(pkg.needsDomain || pkg.optionalDomain) ? `<div style="margin-top:12px"><label><input type="checkbox" id="fSkip" ${mem.skip ? 'checked' : ''}> 跳过 Caddy（自己已有反向代理）</label></div>` : ''}
        <div id="fPassWrap" hidden style="margin-top:14px"><label>SSH Passphrase（该私钥带密码）</label>
          <input id="fPass" type="password" placeholder="输入私钥密码短语"></div>
      </div></div>
      ${(pkg.params || []).length ? `<div class="card"><div class="card-head"><h3>应用参数</h3><span class="hint">密钥类参数会加密保存</span></div>
        <div class="card-body"><div class="form-grid">${pparams}</div></div></div>` : ''}
    </div>
    <div style="display:flex;justify-content:flex-end;align-items:center;gap:8px;margin-top:16px">
      <span class="small muted" style="margin-right:auto">本机浏览器会自动记住已填写内容（含密码）· <a href="javascript:void(0)" id="memClear">清除</a></span>
      <a class="btn" href="#/apps">取消</a>
      <button class="btn pri" id="btnDeploy" ${hosts.length ? '' : 'disabled'}>开始部署</button>
    </div>`;
  const syncPass = () => {
    const wrap = $('#fPassWrap');
    if (!wrap) return;
    const h = hosts.find((x) => x.id === ($('#fHost') ? $('#fHost').value : ''));
    wrap.hidden = !needsPassphraseFor(h);
  };
  const collectMem = () => {
    const params = {};
    $$('#view [data-param]').forEach((el) => { params[el.dataset.param] = el.value; });
    const portEl = $('#fPort');
    return {
      hostId: $('#fHost') ? $('#fHost').value : '',
      domain: $('#fDomain') ? $('#fDomain').value.trim() : '',
      port: portEl && portEl.value ? Number(portEl.value) : pkg.port,
      dir: $('#fDir') ? $('#fDir').value.trim() : '',
      skip: $('#fSkip') ? $('#fSkip').checked : false,
      params,
    };
  };
  const saveMem = () => { try { localStorage.setItem(memKey, JSON.stringify(collectMem())); } catch (e) {} };
  $$('#view [data-param], #fDomain, #fPort, #fDir').forEach((el) => {
    el.addEventListener('input', saveMem);
    el.addEventListener('change', saveMem);
  });
  if ($('#fSkip')) $('#fSkip').addEventListener('change', saveMem);
  if ($('#fHost')) $('#fHost').addEventListener('change', () => { saveMem(); syncPass(); });
  if ($('#memClear')) $('#memClear').onclick = () => { try { localStorage.removeItem(memKey); } catch (e) {} toast('已清除记住的填写内容'); route(); };
  if ($('#fHost')) $('#fHost').onchange = syncPass;
  syncPass();
  $('#btnDeploy').onclick = async () => {
    const hostId2 = $('#fHost') ? $('#fHost').value : '';
    const domain = $('#fDomain') ? $('#fDomain').value.trim() : '';
    const port = Number($('#fPort').value || pkg.port);
    const skip = $('#fSkip') ? $('#fSkip').checked : false;
    const params = {};
    $$('[data-param]').forEach((el) => { params[el.dataset.param] = el.value; });
    for (const p of pkg.params || []) {
      if (p.required && !p.generate && !String(params[p.key] || '').trim()) { toast('请填写：' + pt(p.label || p.key), 'bad'); return; }
    }
    if (!hostId2) { toast('先选择主机', 'bad'); return; }
    if (pkg.needsDomain && !domain && !skip) { toast('请填写域名，或勾选跳过 Caddy', 'bad'); return; }
    saveMem();
    const btn = $('#btnDeploy');
    btn.disabled = true; btn.textContent = '创建中…';
    try {
      const res = await api('/deployments', { method: 'POST', body: {
        hostId: hostId2, pkg: pkg.name, domain, port, params,
        dir: ($('#fDir') ? $('#fDir').value.trim() : ''),
        passphrase: ($('#fPassWrap') && !$('#fPassWrap').hidden && $('#fPass')) ? $('#fPass').value : '',
        skipCaddy: skip,
      } });
      openTaskTerminal(res.taskId, `部署 ${pt(pkg.title)}`, (d) => {
        setTimeout(() => { if (d.status === 'done') go('#/apps/' + res.deployment.id); else route(); }, 900);
      });
    } catch (e) {
      toast(e.message, 'bad');
      btn.disabled = false; btn.textContent = '开始部署';
    }
  };
}

/* ============ 视图：应用详情 ============ */
async function viewAppDetail(id) {
  const data = await api('/deployments/' + id);
  const d = data.deployment, host = d.hostId ? await api('/hosts/' + d.hostId).catch(() => null) : null;
  setCrumb(`<a href="#/apps">应用市场</a> / <b>${esc(pt(d.pkgTitle))}</b>${d.hostId && host ? ` · <a href="#/hosts/${esc(d.hostId)}">${esc(host.alias)}</a>` : ''}`);
  setTopActions('');
  const adopted = d.kind === 'adopted';
  const project = d.kind === 'project';
  // 从 project.json 同步来的同名内置应用（project:<name>）按内置应用包展示同样的入口，
  // 避免与原生部署（pkg=<name>）出现「少用户管理/查看参数、多 SSH 隧道」等不一致。
  const basePkg = String(d.pkg || '').replace(/^project:/, '');
  const canOpen = !data.package || data.package.openApp !== false;
  const publicPort = !!(data.package && data.package.publicPort);
  const directBtn = canOpen && publicPort && !d.domain && host && d.port > 0
    ? `<a class="btn" href="http://${esc(host.ip)}:${d.port}/" target="_blank" rel="noopener">打开应用 ↗</a>`
    : '';
  const tunnelBtn = canOpen && d.port > 0 && !(publicPort && !d.domain)
    ? `<button class="btn${d.domain ? ' ghost' : ''}" data-act="openTunnel" data-id="${d.id}">${d.domain ? 'SSH 隧道' : '打开应用（SSH 隧道）'}</button>`
    : '';
  const openBtn = !canOpen ? '' : d.domain
    ? `<a class="btn" href="https://${esc(d.domain)}/" target="_blank" rel="noopener">打开应用 ↗</a>${tunnelBtn}`
    : (directBtn || tunnelBtn);
  $('#view').innerHTML = `
    <div class="page-head"><div><h1 class="page-title">${esc(pt(d.pkgTitle))}</h1>
      <div class="page-sub">${project ? 'Compose 项目' : adopted ? '接管容器' : esc(d.pkg)}${d.version ? ' · ' + (d.version === 'latest' ? 'latest' : 'v' + esc(d.version)) : ''} · ${host ? esc(host.alias) : '主机已删除'}</div></div>
      <div style="display:flex;gap:8px;flex-wrap:wrap">
        ${openBtn}
        ${d.hostId && host ? `<button class="btn ghost" data-act="openHost" data-id="${esc(d.hostId)}">返回主机</button>` : ''}
        ${data.package && data.package.clientUrl ? `<a class="btn ghost" href="${esc(data.package.clientUrl)}" target="_blank" rel="noopener">下载客户端 ↗</a>` : ''}
        ${basePkg === 'rustdesk' ? `<button class="btn" data-act="rsInfo" data-id="${d.id}">中继信息</button>` : ''}
        ${basePkg === 'l2tp' ? `<button class="btn" data-act="vpnConfig" data-id="${d.id}">连接配置</button>
        <button class="btn" data-act="vpnUsers" data-id="${d.id}">VPN 用户</button>` : ''}
        ${basePkg === 'svn' ? `<button class="btn" data-act="svnUsers" data-id="${d.id}">SVN 用户</button>` : ''}
        <button class="btn" data-act="upgradeDep" data-id="${d.id}">升级</button>
        <button class="btn ghost" data-act="depVersions" data-id="${d.id}">版本历史</button>
        ${!project || data.package ? `<button class="btn ghost" data-act="depParams" data-id="${d.id}">查看参数</button>` : ''}
        <button class="btn" data-act="restartDep" data-id="${d.id}">重启</button>
        <button class="btn ghost" data-act="delDep" data-id="${d.id}">移除记录</button>
      </div></div>
    <div class="grid4" style="margin-bottom:16px">
      <div class="stat"><div class="k">状态</div><div style="margin-top:6px">${statusBadge(d.status)}</div>${d.lastError ? `<div class="small" style="color:var(--bad);margin-top:6px">${esc(d.lastError)}</div>` : ''}</div>
      <div class="stat"><div class="k">域名</div><div class="v" style="font-size:16px;line-height:1.8">${esc(d.domain || '未绑定')}</div><div class="d small">${d.domain ? 'HTTPS 由 Caddy 自动管理' : '端口直连'}</div></div>
      <div class="stat"><div class="k">容器端口</div><div class="v">${d.port > 0 ? d.port : '—'}</div><div class="d small">${d.port > 0 ? '绑定 127.0.0.1' : '无发布端口'}</div></div>
      <div class="stat"><div class="k">部署时间</div><div class="v" style="font-size:16px;line-height:1.8">${ago(d.createdAt)}</div><div class="d small mono">${esc((d.dir || '').split('/').pop() || '')}</div></div>
    </div>
    <div class="grid2 stack">
      <div class="card"><div class="card-head"><h3>运行信息</h3></div><div class="card-body"><dl class="kv">
        <dt>部署 ID</dt><dd class="mono small">${esc(d.id)}</dd>
        <dt>主机</dt><dd>${host ? `<a href="#/hosts/${host.id}">${esc(host.alias)}</a> <span class="small muted mono">${esc(host.ip)}</span>` : '—'}</dd>
        <dt>应用目录</dt><dd class="mono small">${esc(d.dir || '/opt/opsbox/apps/' + d.pkg)}</dd>
        <dt>最近更新</dt><dd>${ago(d.updatedAt)}</dd>
      </dl><div class="hr"></div>
      <div class="small muted">升级会保存当前 compose 快照（最多 10 份），升级失败自动恢复旧版本；回滚只恢复镜像与 compose，不回滚数据，数据库已迁移的应用通常无法退回旧版本。</div>
      </div></div>
      <div class="card"><div class="card-head"><h3>运维入口</h3></div><div class="card-body">
        <div class="list-row"><div class="grow"><b class="small">部署日志</b><div class="small muted">查看这次部署的完整输出</div></div>
          <button class="btn sm" data-act="depTasks" data-id="${d.id}">任务记录</button></div>
        ${adopted || project ? '' : `<div class="list-row"><div class="grow"><b class="small">容器日志</b><div class="small muted">最近 100 行 stdout/stderr</div></div>
          <button class="btn sm" data-act="containerLogs" data-id="${d.id}" data-pkg="${esc(d.pkg)}">查看</button></div>`}
        <div class="list-row"><div class="grow"><b class="small">重新部署</b><div class="small muted">按同一参数重跑 compose up</div></div>
          <button class="btn sm" data-act="restartDep" data-id="${d.id}">重启</button></div>
      </div></div>
    </div>`;
}

/* ============ 视图：终端会话 ============ */
function renderShellOffline(hostId) {
  const main = $('#hostMain');
  if (!main) return;
  main.innerHTML = `<div class="card shell-card" style="padding:34px;text-align:center">
    <div style="font-size:15px;font-weight:600">终端已断开</div>
    <div class="muted" style="margin:6px 0 16px">该主机的 SSH 会话已关闭</div>
    <button class="btn primary" data-act="shellReconnect" data-id="${esc(hostId)}">重新连接</button>
  </div>`;
}

function disconnectShell(hostId) {
  const hash = location.hash || '';
  closeTerm(hostId);
  if (hash.indexOf('#/hosts/' + hostId + '/shell') === 0) renderShellOffline(hostId);
}

async function viewTerminals() {
  setCrumb('终端');
  S.shells = S.shells || {};
  const list = Object.values(S.shells);
  setTopActions(list.length
    ? '<button class="btn danger" data-act="termKillAll">断开全部</button>'
    : '');
  const body = list.length ? `<div class="card"><div class="table-wrap"><table>
      <thead><tr><th>主机</th><th>状态</th><th>认证</th><th>打开时间</th><th></th></tr></thead>
      <tbody>${list.map((st) => {
        const h = st.host || {};
        const connected = st.ws && st.ws.readyState === 1 && !st.closed;
        const cur = S.curShell === st;
        return `<tr>
          <td><div style="font-weight:600">${esc(h.alias || h.ip || st.hostId)}${cur ? ' <span class="badge ok">当前</span>' : ''}</div>
              <div class="muted small mono">${esc(h.ip || '')}${h.port ? ':' + h.port : ''}</div></td>
          <td>${connected ? '<span class="badge ok">保持中</span>' : '<span class="badge warn">已断开</span>'}</td>
          <td>${h.authType === 'key' ? 'SSH 私钥' : '密码'}</td>
          <td class="muted small">${st.openedAt ? new Date(st.openedAt).toLocaleTimeString() : '—'}</td>
          <td style="text-align:right;white-space:nowrap">
            <button class="btn sm" data-act="termOpen" data-id="${esc(st.hostId)}">打开</button>
            <button class="btn sm danger" data-act="termKill" data-id="${esc(st.hostId)}">断开</button>
          </td></tr>`;
      }).join('')}</tbody></table></div></div>`
    : '<div class="card"><div class="empty"><div style="font-size:15px;font-weight:600;margin-bottom:6px">当前没有打开的终端</div>'
      + '<div class="muted small" style="margin-bottom:14px">进入主机 → 命令行即可打开一个 SSH 终端；切换主机后会话会保持在这里。</div>'
      + '<a class="btn" href="#/hosts">去主机列表</a></div></div>';
  $('#view').innerHTML = body;
}

/* ============ 视图：任务 ============ */
async function viewTasks() {
  S.tasks = await api('/tasks');
  setCrumb('<b>任务记录</b>');
  setTopActions('');
  const rows = (S.tasks || []).map((t) => `<tr class="click" data-act="openTask" data-id="${t.id}">
      <td><b>${esc(t.title || t.kind)}</b><div class="small muted mono">${esc(t.id)}</div></td>
      <td>${statusBadge(t.status)}</td>
      <td class="small muted">${ago(Math.floor(new Date(t.createdAt).getTime() / 1000))}</td>
      <td class="r"><button class="btn sm" data-act="openTask" data-id="${t.id}">日志</button></td>
    </tr>`).join('');
  $('#view').innerHTML = `
    <div class="page-head"><div><h1 class="page-title">任务记录</h1><div class="page-sub">部署、采集、安装的输出都在这里，保留最近 50 条</div></div></div>
    <div class="card">${rows ? `<table><thead><tr><th>任务</th><th>状态</th><th>开始时间</th><th class="r"></th></tr></thead><tbody>${rows}</tbody></table>` : '<div class="empty">还没有任务</div>'}</div>`;
}

async function viewTask(id) {
  const t = await api('/tasks/' + id);
  setCrumb(`<a href="#/tasks">任务记录</a> / <b>${esc(t.title || t.kind)}</b>`);
  setTopActions('');
  $('#view').innerHTML = `
    <div class="page-head"><div><h1 class="page-title">${esc(t.title || t.kind)}</h1>
      <div class="page-sub mono">${esc(t.id)} · ${esc(t.kind)}</div></div>
      <div>${statusBadge(t.status)}</div></div>
    <div class="card"><div class="card-body">
      ${t.error ? `<div class="badge bad" style="margin-bottom:10px">${esc(t.error)}</div>` : ''}
      <div class="term" id="taskOut">${esc(t.output || '（暂无输出）')}</div>
      ${t.status === 'running' ? '<div class="small muted" style="margin-top:8px">任务仍在运行，日志自动刷新…</div>' : ''}
    </div></div>`;
  if (t.status === 'running') {
    const out = $('#taskOut');
    const es = new EventSource(`/api/tasks/${id}/stream?token=${encodeURIComponent(S.token)}`);
    es.addEventListener('snapshot', (e) => { out.textContent = JSON.parse(e.data).output || ''; });
    es.addEventListener('line', (e) => { out.textContent += JSON.parse(e.data).line; out.scrollTop = out.scrollHeight; });
    es.addEventListener('done', () => { es.close(); route(); });
  }
}

/* ============ 视图：私钥 ============ */
async function viewKeys() {
  S.keys = await api('/keys');
  const [settings] = await Promise.all([api('/settings').catch(() => ({}))]);
  S.settings = settings || {};
  setCrumb('<b>SSH 私钥</b>');
  setTopActions(`<button class="btn" data-act="clearKeys">清除记录</button><button class="btn pri" data-act="scanKeys">扫描私钥</button>`);
  const rows = S.keys.map((k) => `<tr>
      <td><b class="mono small">${esc(k.name)}</b><div class="small muted ellipsis" title="${esc(k.path)}">${esc(k.path)}</div></td>
      <td class="small">${esc(k.keyType)} ${k.bits || ''} ${k.hasPassphrase ? '<span class="badge">有密码</span>' : ''} ${k.missing ? '<span class="badge warn">文件缺失</span>' : ''}</td>
      <td class="small mono">${esc((k.fingerprint || '').replace('SHA256:', '').slice(0, 22))}…</td>
      <td class="small">${esc(k.remark || '—')}</td>
      <td class="r"><button class="btn sm" data-act="editKey" data-id="${k.id}">备注</button></td>
    </tr>`).join('');
  $('#view').innerHTML = `
    <div class="page-head"><div><h1 class="page-title">SSH 私钥</h1>
      <div class="page-sub">只读引用本地目录里的私钥文件，不复制、不上传、明文不入库</div></div></div>
    <div class="card" style="margin-bottom:16px"><div class="card-body">
      <div class="form-row">
        <div class="grow"><label>扫描目录</label><input id="scanDirs" value="${esc(S.settings.scan_dirs || '')}" placeholder="留空默认 ~/.ssh；多个目录用英文逗号分隔"></div>
        <button class="btn pri" data-act="scanKeys">开始扫描</button>
      </div>
      <div class="small muted" style="margin-top:8px">权限过宽的私钥只会提示，不会自动改权限。</div>
    </div></div>
    <div class="card">${rows ? `<table><thead><tr><th>私钥</th><th>类型</th><th>指纹</th><th>备注</th><th class="r"></th></tr></thead><tbody>${rows}</tbody></table>` : '<div class="empty">还没有扫描到私钥，点右上角「扫描私钥」</div>'}</div>`;
}

/* ============ 视图：设置 ============ */
function openQuickCmdForm(cmd) {
  const list = S.shellCommands || [];
  const idx = cmd ? list.indexOf(cmd) : -1;
  const mask = openModal({
    title: idx >= 0 ? '编辑快捷命令' : '添加快捷命令',
    body: `<div class="form-grid">
      <div><label>名称</label><input id="qcName" value="${esc(cmd ? cmd.name : '')}" placeholder="查看磁盘"></div>
      <div><label>分组</label><input id="qcGroup" value="${esc(cmd ? (cmd.group || '') : '')}" placeholder="系统 / Docker / 自定义"></div>
      <div class="full"><label>命令（支持多行）</label><textarea id="qcCmd" class="mono" rows="4" placeholder="docker ps -a&#10;df -h">${esc(cmd ? cmd.cmd : '')}</textarea></div>
      <div class="full small muted">命令会在目标主机上通过 SSH 执行，支持多行脚本；请只填写你确认安全的命令。</div>
    </div>`,
    footer: '<button class="btn" data-close>取消</button><button class="btn pri" id="qcSave">保存</button>',
  });
  const save = async () => {
    const name = $('#qcName').value.trim();
    const group = ($('#qcGroup') ? $('#qcGroup').value.trim() : '');
    const c = $('#qcCmd').value.trim();
    if (!name || !c) { toast('名称和命令都不能为空', 'bad'); return; }
    const next = list.slice();
    if (idx >= 0) next[idx] = { name, group, cmd: c }; else next.push({ name, group, cmd: c });
    try {
      const r = await api('/shell/commands', { method: 'PUT', body: { commands: next } });
      S.shellCommands = (r && r.commands) || next;
      closeModal(); toast('已保存', 'ok'); viewSettings();
    } catch (e) { toast(e.message, 'bad'); }
  };
  $('#qcSave').onclick = save;
  $('#qcName').addEventListener('keydown', (e) => { if (e.key === 'Enter') save(); });
}

async function deleteQuickCmd(i) {
  const list = (S.shellCommands || []).slice();
  if (!list[i]) return;
  const ok = await confirmModal('删除快捷命令', `确定删除「${esc(list[i].name)}」？删除后命令行里不再显示。`, '删除', true);
  if (!ok) return;
  list.splice(i, 1);
  try {
    const r = await api('/shell/commands', { method: 'PUT', body: { commands: list } });
    S.shellCommands = (r && r.commands) || list;
    toast('已删除', 'ok'); viewSettings();
  } catch (e) { toast(e.message, 'bad'); }
}

async function viewSettings() {
  S.settings = (await api('/settings')) || {};
  const qc = await api('/shell/commands').catch(() => null);
  S.shellCommands = (qc && qc.commands) || [];
  setCrumb('<b>设置</b>');
  setTopActions('');
  $('#view').innerHTML = `
    <div class="page-head"><div><h1 class="page-title">设置</h1><div class="page-sub">全局参数，存本地 SQLite</div></div></div>

    <div class="card" style="max-width:720px;margin-bottom:14px"><div class="card-body">
      <label style="display:block;font-size:12px;color:var(--muted);margin-bottom:6px">语言 / Language</label>
      <select id="langSel" style="max-width:240px" onchange="localStorage.setItem('opsbox.lang',this.value);location.reload()">
        <option value="zh"${(window.opsboxLang?opsboxLang():'zh')==='zh'?' selected':''}>简体中文</option>
        <option value="en"${(window.opsboxLang?opsboxLang():'zh')==='en'?' selected':''}>English</option>
      </select>
      <div class="small muted" style="margin-top:4px">切换后页面会重新加载。</div>
    </div></div>
    <div class="card" style="max-width:720px"><div class="card-body">
      <div class="form-grid">
        <div class="full"><label>Caddy 证书邮箱</label>
          <input id="sEmail" value="${esc(S.settings.caddy_email || '')}" placeholder="admin@example.com">
          <div class="small muted" style="margin-top:4px">申请 Let's Encrypt 证书时使用，需为可用邮箱。</div></div>
        <div class="full"><label>默认私钥扫描目录</label>
          <input id="sDirs" value="${esc(S.settings.scan_dirs || '')}" placeholder="留空默认 ~/.ssh；多个目录逗号分隔"></div>
        <div class="full"><label>SSH 连接代理</label>
          <input id="sProxy" value="${esc(S.settings.ssh_proxy || '')}" placeholder="留空直连；env 读环境变量；system 读系统代理；或 socks5://127.0.0.1:1080 / http://127.0.0.1:7890">
          <div class="small muted" style="margin-top:4px">作用于所有 SSH 连接（测试、采集、部署、文件、隧道等）。无 scheme 时按 socks5 处理。</div></div>
        <div class="full"><label>Caddy 镜像</label>
          <input id="sCaddyImage" value="${esc(S.settings.caddy_image || '')}" placeholder="留空默认 caddy:2.8；Docker Hub 不可达时可填镜像地址，如 docker.1ms.run/library/caddy:2.8">
          <div class="small muted" style="margin-top:4px">新建/重建边缘 Caddy 容器时使用；拉取失败会自动依次尝试备用镜像源。</div></div>
      </div>
      <div style="display:flex;justify-content:flex-end;margin-top:18px"><button class="btn pri" data-act="saveSettings">保存</button></div>
    </div></div>
    <div class="card" style="max-width:720px;margin-top:16px"><div class="card-body">
      <div style="display:flex;align-items:flex-start;justify-content:space-between;gap:14px">
        <div><b class="small">访问令牌</b><div class="small muted" style="margin-top:3px">持有该令牌即可访问本机面板。轮换后旧链接与旧令牌立即失效。</div></div>
        <button class="btn sm" data-act="rotateToken">轮换</button>
      </div>
      <div style="display:flex;gap:8px;margin-top:12px;align-items:center">
        <code id="tokVal" class="mono grow" style="background:#f5f7fb;border:1px solid var(--line);padding:8px 10px;border-radius:6px;word-break:break-all">${esc(S.token || '')}</code>
        <button class="btn sm" data-act="copyToken">复制</button>
      </div>
    </div></div>
    <div class="card" style="max-width:720px;margin-top:16px"><div class="card-body">
      <div style="display:flex;align-items:flex-start;justify-content:space-between;gap:14px">
        <div><b class="small">命令行快捷命令</b><div class="small muted" style="margin-top:3px">显示在主机内页「命令行」的常用命令区，点击即可填入命令框。</div></div>
        <button class="btn sm pri" data-act="qcAdd">＋ 添加</button>
      </div>
      <div class="table-wrap" style="margin-top:12px"><table><thead><tr><th>名称</th><th>分组</th><th>命令</th><th class="r">操作</th></tr></thead><tbody>
      ${(S.shellCommands || []).map((c, i) => `<tr><td>${esc(c.name)}</td><td class="small">${esc(c.group || '自定义')}</td><td class="mono small">${esc(c.cmd)}</td>
        <td class="r"><button class="btn sm" data-act="qcEdit" data-i="${i}">编辑</button>
        <button class="btn sm danger" data-act="qcDel" data-i="${i}">删除</button></td></tr>`).join('')
        || '<tr><td colspan="4" class="muted small">还没有快捷命令</td></tr>'}
      </tbody></table></div>
    </div></div>
    <div class="card" style="max-width:720px;margin-top:16px"><div class="card-body small muted">
      版本 ${esc(S.version || '')} · 数据目录与密钥文件在本机，所有操作走 SSH 直连，VPS 不安装任何 agent。<br>
      提交前请确认：目标机器已放行 SSH 端口；部署需要 root 或免密 sudo；80/443 未被其他反向代理占用。
    </div></div>`;
}

/* ============ 交互动作 ============ */
async function addHostDialog(host) {
  const keys = await api('/keys');
  S.keys = keys;
  const keyOpts = keys.map((k) => `<option value="${k.id}" ${host && host.keyId === k.id ? 'selected' : ''}>${esc(k.name)} ${k.hasPassphrase ? '(带密码)' : ''}</option>`).join('');
  const isEdit = !!host;
  const groups = [...new Set((S.hosts || []).map((x) => x.group).filter(Boolean))].sort((a, b) => a.localeCompare(b, 'zh'));
  const groupOpts = groups.map((g) => `<option value="${esc(g)}"></option>`).join('');
  const h = host || { port: 22, protocol: 'ssh', username: 'root', authType: 'key', alias: '', ip: '' };
  const proto0 = h.protocol || 'ssh';
  const ftp0 = proto0 === 'ftp' || proto0 === 'ftps';
  const mask = openModal({
    title: isEdit ? '编辑主机' : '添加主机',
    wide: true,
    body: `<div class="form-grid">
      <div><label>别名</label><input id="hAlias" value="${esc(h.alias)}" placeholder="香港-01"></div>
      <div><label>分组（可选）</label><input id="hGroup" list="groupList" value="${esc(h.group || '')}" placeholder="例如 生产/测试"><datalist id="groupList">${groupOpts}</datalist></div>
      <div><label>IP / 域名</label><input id="hIp" value="${esc(h.ip)}" placeholder="1.2.3.4"></div>
      <div><label>协议</label><select id="hProto">
        <option value="ssh" ${proto0 === 'ssh' ? 'selected' : ''}>SSH（运维 / 文件）</option>
        <option value="ftp" ${proto0 === 'ftp' ? 'selected' : ''}>FTP（仅文件管理）</option>
        <option value="ftps" ${proto0 === 'ftps' ? 'selected' : ''}>FTPS（显式 TLS）</option>
      </select></div>
      <div><label id="portLabel">${ftp0 ? 'FTP 端口' : 'SSH 端口'}</label><input id="hPort" type="number" value="${h.port || (ftp0 ? 21 : 22)}"></div>
      <div><label>用户名</label><input id="hUser" value="${esc(h.username || (ftp0 ? 'anonymous' : 'root'))}" placeholder="${ftp0 ? 'anonymous' : 'root'}"></div>
      <div><label>地区（可选）</label><input id="hRegion" value="${esc(h.region || '')}" placeholder="留空自动解析，如 香港"></div>
      <div><label>国家代码</label><input id="hCC" maxlength="2" value="${esc(h.countryCode || '')}" placeholder="HK（国旗用，可留空）"></div>
      <div class="full" id="authWrap"><label>认证方式</label>
        <select id="hAuth">
          <option value="key" ${h.authType === 'key' ? 'selected' : ''}>密钥认证</option>
          <option value="password" ${h.authType === 'password' ? 'selected' : ''}>密码认证</option>
        </select></div>
      <div class="full" id="keyRow"><label>选择私钥</label><select id="hKey">${keyOpts || '<option value="">（尚未扫描到私钥）</option>'}</select>
        <div class="small muted" style="margin-top:4px">没有合适的私钥？去「SSH 私钥」页扫描目录。</div></div>
      <div class="full" id="pwdRow" hidden><label>登录密码</label><input id="hPwd" type="password" placeholder="${isEdit ? '留空表示不修改' : 'SSH 登录密码'}">
        <div class="small muted" style="margin-top:4px">${isEdit ? '密码落库前用本机 secret.key 做 AES-GCM 加密。' : '密码会用本机 secret.key 加密后存 SQLite。'}</div></div>
    </div>`,
    footer: `<button class="btn" data-close>取消</button><button class="btn pri" id="saveHost">${isEdit ? '保存' : '添加'}</button>`,
  });
  const syncAuth = () => {
    const proto = $('#hProto').value;
    const ftp = proto !== 'ssh';
    $('#portLabel').textContent = ftp ? 'FTP 端口' : 'SSH 端口';
    $('#hPort').placeholder = ftp ? '21' : '22';
    $('#authWrap').hidden = ftp;
    if (ftp) {
      $('#keyRow').hidden = true;
      $('#pwdRow').hidden = false;
      $('#hUser').placeholder = 'anonymous';
      $('#hPwd').placeholder = isEdit ? '留空表示不修改' : 'FTP 登录密码';
      if ($('#hPort').value === '22') $('#hPort').value = '21';
      if ($('#hUser').value === 'root') $('#hUser').value = '';
    } else {
      const v = $('#hAuth').value;
      $('#keyRow').hidden = v !== 'key';
      $('#pwdRow').hidden = v !== 'password';
      $('#hUser').placeholder = 'root';
      $('#hPwd').placeholder = isEdit ? '留空表示不修改' : 'SSH 登录密码';
    }
  };
  $('#hProto').onchange = syncAuth;
  $('#hAuth').onchange = syncAuth; syncAuth();
  $('#saveHost').onclick = async () => {
    const body = {
      alias: $('#hAlias').value.trim(),
      ip: $('#hIp').value.trim(),
      protocol: $('#hProto').value,
      port: Number($('#hPort').value || ($('#hProto').value === 'ssh' ? 22 : 21)),
      username: $('#hUser').value.trim(),
      authType: $('#hProto').value === 'ssh' ? $('#hAuth').value : 'password',
      keyId: $('#hKey') ? $('#hKey').value : '',
      password: $('#hPwd') ? $('#hPwd').value : '',
      region: $('#hRegion') ? $('#hRegion').value.trim() : '',
      countryCode: $('#hCC') ? $('#hCC').value.trim() : '',
      group: $('#hGroup') ? $('#hGroup').value.trim() : '',
    };
    if (!body.alias || !body.ip || !body.username) { toast('别名、IP、用户名必填', 'bad'); return; }
    try {
      if (isEdit) await api('/hosts/' + h.id, { method: 'PATCH', body });
      else await api('/hosts', { method: 'POST', body });
      closeModal(); toast('已保存', 'ok');
      route();
    } catch (e) { toast(e.message, 'bad'); }
  };
}

async function retrustHost(id) {
  const host = (S.hosts || []).find((x) => x.id === id) || await api('/hosts/' + id);
  const ok = await confirmModal('重新识别主机指纹',
    `仅用于 VPS 重装系统后更新指纹。<br><br>请确认 <b>${esc(host.ip)}</b> 仍是你自己的服务器，否则可能连到冒名主机。<br>当前记录：<span class="mono small">${esc(host.hostKeyFp || '未记录')}</span>`, '重新识别', true);
  if (!ok) return;
  let pp = '';
  if (needsPassphraseFor(host)) {
    pp = await askPassphrase();
    if (pp === null) return;
  }
  try {
    const r = await api(`/hosts/${id}/retrust`, { method: 'POST', body: { passphrase: pp } });
    toast('指纹已更新：' + (r.hostKeyFp || ''), 'ok');
    if (Array.isArray(S.hosts)) {
      const h = S.hosts.find((x) => x.id === id);
      if (h && r.hostKeyFp) h.hostKeyFp = r.hostKeyFp;
    }
    await viewHost(id);
  } catch (e) {
    toast('重新识别失败：' + e.message, 'bad');
  }
}

async function rebootHost(id) {
  const host = (S.hosts || []).find((x) => x.id === id) || await api('/hosts/' + id);
  const ok = await confirmModal('重启主机', `确定重启 <b>${esc(host.alias)}</b>（${esc(host.ip)}）？<br><br>主机会在约 2 秒后重启，SSH 连接中断，通常 30–60 秒恢复；正在运行的应用会短暂不可用。`, '确认重启', true);
  if (!ok) return;
  let pp = '';
  if (needsPassphraseFor(host)) {
    pp = await askPassphrase(`${host.alias} 的私钥密码`);
    if (pp === null) return;
  }
  try {
    const res = await api(`/hosts/${id}/reboot`, { method: 'POST', body: { passphrase: pp } });
    host.status = 'offline';
    toast(res.message || '已发送重启指令', 'ok');
    setTimeout(() => { if (location.hash.startsWith('#/hosts')) route(); }, 1000);
  } catch (e) { toast(e.message, 'bad'); }
}

async function testHostDialog(id) {
  const host = S.hosts.find((x) => x.id === id) || await api('/hosts/' + id);
  let pp = '';
  const run = async (passphrase) => {
    const mask = openModal({ title: `测试连接 · ${host.alias}`, wide: true, body: '<div class="muted small">正在连接…</div>', footer: '<button class="btn" data-close>关闭</button>' });
    try {
      const res = await api(`/hosts/${id}/test`, { method: 'POST', body: { passphrase } });
      const totalMs = (res.stages || []).reduce((n, s) => n + (Number(s.ms) || 0), 0);
      mask.querySelector('.modal-body').innerHTML = `
        <div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap">
          ${res.ok ? '<span class="badge ok">连接成功</span>' : '<span class="badge bad">连接失败</span>'}
          ${res.ok && totalMs ? `<span class="small muted">耗时 ${totalMs} ms</span>` : ''}
          ${res.hostKeyFp ? `<span class="small muted mono">${esc(res.hostKeyFp)}</span>` : ''}
        </div>
        ${res.error ? `<div class="badge bad" style="margin-top:12px;white-space:normal">${esc(res.error)}</div>` : ''}`;
      route();
    } catch (e) {
      mask.querySelector('.modal-body').innerHTML = `<div class="badge bad">${esc(e.message)}</div>`;
    }
  };
  await run('');
}

function specTouchesSSH(spec, sshPort) {
  const n = String(spec || '').trim().replace(/ \(v6\)$/, '');
  const base = n.split('/')[0];
  if (base === String(sshPort)) return true;
  const parts = base.split(':');
  if (parts.length === 2) {
    const lo = parseInt(parts[0], 10), hi = parseInt(parts[1], 10);
    if (!isNaN(lo) && !isNaN(hi)) return sshPort >= lo && sshPort <= hi;
  }
  return false;
}

async function openFirewall(hostId, mount) {
  const host = S.hosts.find((h) => h.id === hostId) || await api('/hosts/' + hostId);
  if (!S.keys.length) S.keys = await api('/keys').catch(() => []);
  let pp = '';
  if (needsPassphraseFor(host)) { pp = await askPassphrase(); if (pp === null) return; }
  let mask;
  if (mount) {
    mount.innerHTML = '<div id="fwBody" class="muted small">正在读取 UFW 状态…</div>';
    mask = mount;
  } else {
    mask = openModal({
      title: '防火墙 · ' + host.alias,
      wide: true,
      body: '<div id="fwBody" class="muted small">正在读取 UFW 状态…</div>',
      footer: '<button class="btn" data-close>关闭</button>',
    });
  }
  const body = mask.querySelector('#fwBody');
  const selected = new Set();

  const refresh = async () => {
    body.innerHTML = '<div class="muted small">读取中…</div>';
    try {
      const st = await api(`/hosts/${host.id}/firewall`, { method: 'POST', body: { passphrase: pp } });
      if (!st.installed) {
        body.innerHTML = '<div class="badge warn">未安装 UFW</div> <span class="small muted">在「部署基础环境」里勾选 UFW 防火墙可安装。</span>';
        return;
      }
      const rules = st.rules || [];
      for (const n of [...selected]) if (!rules.some((x) => x.num === n)) selected.delete(n);
      body.innerHTML = `
        <div style="display:flex;align-items:center;gap:10px;margin-bottom:14px">
          <span class="badge ${st.active ? 'ok' : 'warn'}">${st.active ? '已启用' : '未启用'}</span>
          <span class="small muted">${st.active ? rules.length + ' 条规则' : '规则已保存，启用后生效'}</span>
          <span class="grow"></span>
          <button class="btn sm" data-fw="reload" ${st.active ? '' : 'disabled title="UFW 未启用，重载不可用"'}>重载</button>
          <button class="btn sm" data-fw="restart" ${st.active ? '' : 'disabled title="UFW 未启用，重启不可用"'}>重启</button>
          ${st.active
            ? '<button class="btn sm" data-fw="disable">停用</button>'
            : '<button class="btn sm pri" data-fw="enable">启用</button>'}
        </div>
        <div style="display:flex;gap:8px;align-items:flex-end;margin-bottom:14px">
          <div style="flex:2 1 0;min-width:0"><label>端口 / 服务（支持范围）</label><input id="fwSpec" placeholder="例如 8080/tcp、6000:6007/tcp、443、OpenSSH"></div>
          <div style="flex:1 1 0;min-width:0"><label>来源（可选）</label><input id="fwFrom" placeholder="留空为任意来源，或 1.2.3.4"></div>
          <button class="btn pri" data-fw="allow">允许</button>
        </div>
        <div id="fwBatch" class="small" style="display:none;align-items:center;gap:8px;margin-bottom:10px">已选 <b id="fwSelCount">0</b> 条
          <button class="btn sm danger" data-fw="delMany">批量删除</button>
          <button class="btn sm ghost" data-fw="clearSel">清空选择</button></div>
        <div class="table-wrap"><table><thead><tr><th style="width:30px"><input type="checkbox" id="fwAll" title="全选（SSH 规则除外）"></th><th>#</th><th>目标</th><th>动作</th><th>来源</th><th class="r"></th></tr></thead><tbody>
          ${rules.map((r) => {
            const port = String(r.to || '').replace(/ \(v6\)$/, '').split('/')[0];
            const locked = port === String(host.port);
            return `<tr>
            <td><input type="checkbox" class="fw-check" data-num="${r.num}" ${locked ? 'disabled' : (selected.has(r.num) ? 'checked' : '')}></td>
            <td class="small mono">${r.num}</td>
            <td class="small mono">${esc(r.to)} ${locked ? '<span class="badge">SSH 受保护</span>' : ''}</td>
            <td class="small">${esc(r.action)}</td>
            <td class="small mono">${esc(r.from)}</td>
            <td class="r">${locked ? '' : `<button class="btn sm" data-fw="del" data-num="${r.num}">删除</button>`}</td></tr>`;
          }).join('')}
        </tbody></table></div>
        <div class="small muted" style="margin-top:10px">SSH 端口 ${host.port} 的规则受保护，不能修改或删除；启用前也会自动放行该端口。端口范围用 6000:6007 或 6000:6007/tcp 表示。重载会按当前规则重新加载防火墙。勾选后可批量删除，v4 与 v6 规则各占一行。</div>`;
      updateBatch();
    } catch (e) {
      body.innerHTML = `<span class="badge bad">读取失败</span> <span class="small muted">${esc(e.message)}</span>`;
    }
  };

  const updateBatch = () => {
    const bar = body.querySelector('#fwBatch');
    if (!bar) return;
    bar.style.display = selected.size ? 'flex' : 'none';
    const c = body.querySelector('#fwSelCount');
    if (c) c.textContent = String(selected.size);
    const all = body.querySelector('#fwAll');
    if (all) {
      const boxes = [...body.querySelectorAll('.fw-check:not(:disabled)')];
      all.checked = boxes.length > 0 && boxes.every((b) => b.checked);
    }
  };

  mask.addEventListener('change', (e) => {
    const t = e.target;
    if (t.id === 'fwAll') {
      mask.querySelectorAll('.fw-check:not(:disabled)').forEach((c) => {
        c.checked = t.checked;
        const n = Number(c.dataset.num);
        if (t.checked) selected.add(n); else selected.delete(n);
      });
    } else if (t.classList && t.classList.contains('fw-check')) {
      const n = Number(t.dataset.num);
      if (t.checked) selected.add(n); else selected.delete(n);
    }
    updateBatch();
  });

  mask.addEventListener('click', async (e) => {
    const el = e.target.closest('[data-fw]');
    if (!el) return;
    const op = el.dataset.fw;
    try {
      if (op === 'allow') {
        const spec = mask.querySelector('#fwSpec').value.trim();
        const from = mask.querySelector('#fwFrom').value.trim();
        if (!spec) { toast('请填写端口或服务', 'bad'); return; }
        if (specTouchesSSH(spec, host.port)) { toast(`SSH 端口 ${host.port} 受保护，禁止修改`, 'bad'); return; }
        await api(`/hosts/${host.id}/firewall/apply`, { method: 'POST', body: { passphrase: pp, action: 'allow', spec, from } });
        toast('规则已添加', 'ok');
      } else if (op === 'del') {
        const num = Number(el.dataset.num);
        if (!await confirmModal('删除规则', `删除第 ${num} 条规则？只删这一条，v4/v6 需要分别删除。`, '删除', true)) return;
        await api(`/hosts/${host.id}/firewall/apply`, { method: 'POST', body: { passphrase: pp, action: 'delete', num } });
        selected.delete(num);
        toast('规则已删除', 'ok');
      } else if (op === 'delMany') {
        const nums = [...selected];
        if (!nums.length) { toast('先勾选要删除的规则', 'bad'); return; }
        if (!await confirmModal('批量删除', `删除选中的 ${nums.length} 条规则？SSH 端口规则不在可删范围内。`, '删除', true)) return;
        await api(`/hosts/${host.id}/firewall/apply`, { method: 'POST', body: { passphrase: pp, action: 'delete-many', nums } });
        selected.clear();
        toast('已删除 ' + nums.length + ' 条规则', 'ok');
      } else if (op === 'clearSel') {
        selected.clear();
      } else if (op === 'restart') {
        if (!await confirmModal('重启防火墙', '重启 UFW 服务并重新应用现有规则，期间新连接可能被短暂拒绝。继续？', '重启', false)) return;
        await api(`/hosts/${host.id}/firewall/apply`, { method: 'POST', body: { passphrase: pp, action: 'restart' } });
        toast('UFW 已重启', 'ok');
      } else if (op === 'reload') {
        await api(`/hosts/${host.id}/firewall/apply`, { method: 'POST', body: { passphrase: pp, action: 'reload' } });
        toast('UFW 已重载', 'ok');
      } else if (op === 'enable') {
        if (!await confirmModal('启用 UFW', '启用前会先放行当前 SSH 端口，其余未放行端口会被阻断。确定启用？', '启用', true)) return;
        await api(`/hosts/${host.id}/firewall/apply`, { method: 'POST', body: { passphrase: pp, action: 'enable' } });
        toast('UFW 已启用', 'ok');
        loadHostInfo(host.id, false, true, pp);
      } else if (op === 'disable') {
        if (!await confirmModal('停用 UFW', '停用后防火墙不再拦截任何端口。确定停用？', '停用', true)) return;
        await api(`/hosts/${host.id}/firewall/apply`, { method: 'POST', body: { passphrase: pp, action: 'disable' } });
        toast('UFW 已停用', 'ok');
        loadHostInfo(host.id, false, true, pp);
      }
      await refresh();
    } catch (err) { toast(err.message, 'bad'); }
  });

  await refresh();
}

async function openDocker(hostId, mount) {
  const host = S.hosts.find((h) => h.id === hostId) || await api('/hosts/' + hostId);
  if (!S.keys.length) S.keys = await api('/keys').catch(() => []);
  let pp = '';
  if (needsPassphraseFor(host)) { pp = await askPassphrase(); if (pp === null) return; }
  let mask;
  if (mount) {
    mount.innerHTML = '<div id="dkBody" class="muted small">正在读取…</div>';
    mask = mount;
  } else {
    mask = openModal({
      title: '容器 · ' + host.alias,
      wide: true,
      body: '<div id="dkBody" class="muted small">正在读取…</div>',
      footer: '<button class="btn" data-close>关闭</button>',
    });
  }
  const body = mask.querySelector('#dkBody');
  let mirrors = [];
  let containers = [];

  const refresh = async () => {
    closeDkMenu();
    body.innerHTML = '<div class="muted small">读取中…</div>';
    try {
      const st = await api(`/hosts/${host.id}/docker`, { method: 'POST', body: { passphrase: pp } });
      if (!st.installed) {
        body.innerHTML = '<div class="badge warn">未安装容器引擎</div> <span class="small muted">先在主机上执行「部署基础环境」。</span>';
        return;
      }
      mirrors = st.mirrors || [];
      const cs = st.containers || [];
      containers = cs;
      const imgs = st.images || [];
      const vols = st.volumes || [];
      const nets = st.networks || [];
      const rows = cs.map((c) => {
        const running = c.state === 'running';
        return `<tr>
          <td class="mono small">${esc((c.names || '').replace(/^\//, ''))}</td>
          <td class="small mono">${esc(c.image)}</td>
          <td>${running ? '<span class="badge ok">running</span>' : `<span class="badge warn">${esc(c.state)}</span>`}</td>
          <td class="small mono">${esc(c.ports || '') || '—'}</td>
          <td class="r small nowrap">
            ${running ? `<button class="btn sm" data-dk="stop" data-id="${c.id}">停止</button>` : `<button class="btn sm" data-dk="start" data-id="${c.id}">启动</button>`}
            <button class="btn sm" data-cmenu="1" data-id="${c.id}">更多 ▾</button>
          </td></tr>`;
      }).join('');
      body.innerHTML = `
        <div class="dk-head">
          <div class="dk-info">
            <span class="badge ok">运行中 ${st.running}</span>
            <span class="small muted">容器 ${cs.length} 个 · 镜像 ${imgs.length} 个 · v${esc(st.version || '?')}</span>
            <span class="small muted">数据目录 <code class="mono small">${esc(st.rootDir || '?')}</code></span>
            <span class="small muted">镜像源 ${(st.mirrors || []).length}</span>
          </div>
          <div class="dk-actions">
            <button class="btn sm" data-dk="pull" title="从镜像仓库拉取镜像">下载镜像</button>
            <button class="btn sm" data-dk="migrate" title="把 Docker 与 containerd 数据目录迁移到数据盘等新位置">迁移数据目录</button>
            <button class="btn sm" data-dk="mirror" title="设置 registry-mirrors 加速拉取镜像">设置镜像源</button>
            <button class="btn sm" data-dk="restart" title="重启 Docker 守护进程">重启 Docker</button>
            <button class="btn sm" data-dk="prune">清理悬空镜像</button>
          </div>
        </div>
        <div class="card" style="margin-bottom:14px"><div class="card-head"><h3>容器</h3><span class="hint">${cs.length}</span></div>
          ${cs.length ? `<div class="table-wrap"><table><thead><tr><th>名称</th><th>镜像</th><th>状态</th><th>端口</th><th class="r">操作</th></tr></thead><tbody>${rows}</tbody></table></div>` : '<div class="card-body muted small">没有容器</div>'}
        </div>
        <div class="card" style="margin-bottom:14px"><div class="card-head"><h3>镜像</h3><span class="hint">${imgs.length}</span></div>
          ${imgs.length ? `<div class="table-wrap"><table><thead><tr><th>镜像</th><th class="num">大小</th><th>创建</th><th>ID</th><th class="r"></th></tr></thead><tbody>
            ${imgs.map((im) => `<tr>
              <td class="small mono">${esc((im.repository || '') + ':' + (im.tag || ''))}</td>
              <td class="small num">${esc(im.size || '')}</td>
              <td class="small muted">${esc(im.created || '')}</td>
              <td class="small mono">${esc((im.id || '').replace('sha256:', '').slice(0, 12))}</td>
              <td class="r"><button class="btn sm" data-dk="rmi" data-id="${im.id}">删除</button></td></tr>`).join('')}
          </tbody></table></div>` : '<div class="card-body muted small">没有镜像</div>'}
        </div>
        <div class="card" style="margin-bottom:14px"><div class="card-head"><h3>卷</h3><span class="hint">${vols.length}</span><span class="grow"></span><button class="btn sm" data-dvolnew="1">新建卷</button></div>
          ${vols.length ? `<div class="table-wrap"><table><thead><tr><th>名称</th><th>驱动</th><th>挂载点</th><th class="r">操作</th></tr></thead><tbody>
            ${vols.map((v) => `<tr>
              <td class="mono small">${esc(v.name)}</td>
              <td class="small">${esc(v.driver || '—')}</td>
              <td class="small mono">${esc(v.mountpoint || '—')}</td>
              <td class="r"><button class="btn sm" data-dvol="${esc(v.name)}">删除</button></td></tr>`).join('')}
          </tbody></table></div>` : '<div class="card-body muted small">没有卷</div>'}
        </div>
        <div class="card"><div class="card-head"><h3>网络</h3><span class="hint">${nets.length}</span><span class="grow"></span><button class="btn sm" data-dnetnew="1">新建网络</button></div>
          ${nets.length ? `<div class="table-wrap"><table><thead><tr><th>名称</th><th>驱动</th><th>范围</th><th class="r">操作</th></tr></thead><tbody>
            ${nets.map((n) => `<tr>
              <td class="mono small">${esc(n.name)}</td>
              <td class="small">${esc(n.driver || '—')}</td>
              <td class="small">${esc(n.scope || '—')}</td>
              <td class="r">${['bridge','host','none'].includes(n.name) ? '<span class="small muted">内置</span>' : `<button class="btn sm" data-dnet="${esc(n.name)}">删除</button>`}</td></tr>`).join('')}
          </tbody></table></div>` : '<div class="card-body muted small">没有网络</div>'}
        </div>`;
    } catch (e) {
      body.innerHTML = `<span class="badge bad">读取失败</span> <span class="small muted">${esc(e.message)}</span>`;
    }
  };

  let dkMenu = null;
  const closeDkMenu = () => { if (dkMenu) { dkMenu.remove(); dkMenu = null; } };
  const openDockerMenu = (anchor, items) => {
    closeDkMenu();
    dkMenu = document.createElement('div');
    dkMenu.className = 'menu-pop';
    items.forEach(([label, fn, danger, disabled, title]) => {
      const b = document.createElement('button');
      b.className = 'menu-item' + (danger ? ' danger' : '');
      b.textContent = label;
      if (disabled) { b.disabled = true; b.title = title || ''; }
      b.onclick = () => { closeDkMenu(); fn(); };
      dkMenu.appendChild(b);
    });
    document.body.appendChild(dkMenu);
    const r = anchor.getBoundingClientRect();
    const w = dkMenu.offsetWidth || 150;
    dkMenu.style.top = (r.bottom + 6) + 'px';
    dkMenu.style.left = Math.max(8, Math.min(r.right - w, window.innerWidth - w - 8)) + 'px';
    requestAnimationFrame(() => { if (dkMenu) dkMenu.classList.add('on'); });
    const off = (ev) => {
      if (!dkMenu || dkMenu.contains(ev.target) || ev.target.closest('[data-cmenu]')) return;
      closeDkMenu();
    };
    document.addEventListener('mousedown', off, true);
  };

  const doDk = async (op, id) => {
    try {
      if (op === 'pull') {
        const img = await askModal({ title: '下载镜像', label: '镜像名', value: 'nginx:latest', okText: '开始拉取', hint: '例如 nginx:latest、gitea/gitea:1.22.3；会走当前配置的镜像源。' });
        if (img === null) return;
        const name = img.trim();
        if (!name) { toast('镜像名不能为空', 'bad'); return; }
        const res = await api(`/hosts/${host.id}/docker/pull`, { method: 'POST', body: { passphrase: pp, image: name } });
        openTaskTerminal(res.taskId, '拉取镜像 ' + name, () => refresh());
        return;
      }
      if (op === 'restart' && !id) {
        if (!await confirmModal('重启 Docker', '重启期间容器会短暂中断（约几秒），确定重启？', '重启', true)) return;
        const r = await api(`/hosts/${host.id}/docker/restart`, { method: 'POST', body: { passphrase: pp } });
        toast(r.output || 'Docker 已重启', 'ok');
        await refresh();
        return;
      } else if (op === 'mirror') {
        const cur = await askModal({ title: '设置镜像源', label: '镜像地址（一行一个，留空清除）', value: (mirrors || []).join('\n'), okText: '保存并重启', multiline: true, hint: '每行一个 https:// 地址；保存后会重启 Docker，容器会短暂中断。' });
        if (cur === null) return;
        const list = cur.split(/\r?\n/).map((x) => x.trim()).filter(Boolean);
        const r = await api(`/hosts/${host.id}/docker/mirror`, { method: 'POST', body: { passphrase: pp, mirrors: list } });
        toast((r.mirrors || []).length ? `已保存 ${r.mirrors.length} 个镜像源` : '已清除镜像源', 'ok');
        await refresh();
        return;
      } else if (op === 'migrate') {
        const cur = await askModal({ title: '迁移容器数据目录', label: '目标目录（建议在数据盘上）', value: '/data/docker', okText: '下一步', hint: '会同时迁移 Docker 数据目录和 containerd 数据目录（<目标>/containerd）；期间会停止 Docker 与 containerd，完成后自动启动原运行中的容器，旧数据保留。' });
        if (cur === null) return;
        const tgt = cur.trim();
        if (!tgt.startsWith('/')) { toast('目标目录必须是绝对路径', 'bad'); return; }
        if (!await confirmModal('迁移数据目录', `将 Docker 与 containerd 数据迁移到 ${tgt}，期间容器会停止。继续？`, '开始迁移', true)) return;
        const res = await api(`/hosts/${host.id}/docker/migrate`, { method: 'POST', body: { passphrase: pp, target: tgt } });
        openTaskTerminal(res.taskId, '迁移容器数据目录', () => { refresh(); loadHostInfo(host.id, false, true, pp); });
        return;
      }
      if (op === 'prune') {
        if (!await confirmModal('清理镜像', '删除所有未使用的悬空镜像？', '清理', true)) return;
        const r = await api(`/hosts/${host.id}/docker/action`, { method: 'POST', body: { passphrase: pp, op: 'prune' } });
        toast(r.output || '已清理', 'ok');
      } else if (op === 'logs') {
        const r = await api(`/hosts/${host.id}/docker/action`, { method: 'POST', body: { passphrase: pp, op: 'logs', id } });
        openModal({ title: '容器日志 · ' + String(id).slice(0, 12), wide: true,
          body: `<pre class="small" style="max-height:60vh;overflow:auto;white-space:pre-wrap;margin:0">${esc(r.output || '(空)')}</pre>`,
          footer: '<button class="btn" data-close>关闭</button>' });
        return;
      } else {
        if (op === 'rm' || op === 'rmi') {
          const label = op === 'rm' ? '容器' : '镜像';
          if (!await confirmModal('删除' + label, `删除${label} ${String(id).slice(0, 12)}？此操作不可恢复。`, '删除', true)) return;
        }
        await api(`/hosts/${host.id}/docker/action`, { method: 'POST', body: { passphrase: pp, op, id } });
        toast(op === 'start' ? '已启动' : op === 'stop' ? '已停止' : op === 'restart' ? '已重启' : '操作完成', 'ok');
      }
      await refresh();
    } catch (err) { toast(err.message, 'bad'); }
  };

  mask.addEventListener('click', async (e) => {
    const cm = e.target.closest('[data-cmenu]');
    if (cm) {
      const c = containers.find((x) => x.id === cm.dataset.id);
      if (!c) return;
      const name = (c.names || '').replace(/^\//, '');
      const managed = name.startsWith('opsbox-');
      openDockerMenu(cm, [
        ['重启', () => doDk('restart', c.id)],
        ['日志', () => doDk('logs', c.id)],
        ['删除', () => doDk('rm', c.id), true, managed, managed ? '由 OpsBox 管理的容器不能从面板删除' : ''],
      ]);
      return;
    }
    const volNew = e.target.closest('[data-dvolnew]');
    if (volNew) {
      const name = await askModal({ title: '新建卷', label: '卷名', placeholder: '例如 db-data', okText: '创建' });
      if (!name) return;
      try {
        await api(`/hosts/${host.id}/docker/volumes`, { method: 'POST', body: { passphrase: pp, op: 'create', name } });
        toast('卷已创建', 'ok');
        await refresh();
      } catch (err) { toast(err.message, 'bad'); }
      return;
    }
    const vol = e.target.closest('[data-dvol]');
    if (vol) {
      if (!await confirmModal('删除卷', `删除卷 ${vol.dataset.dvol}？数据会一并删除且不可恢复。`, '删除', true)) return;
      try {
        await api(`/hosts/${host.id}/docker/volumes`, { method: 'POST', body: { passphrase: pp, op: 'rm', name: vol.dataset.dvol } });
        toast('卷已删除', 'ok');
        await refresh();
      } catch (err) { toast(err.message, 'bad'); }
      return;
    }
    const netNew = e.target.closest('[data-dnetnew]');
    if (netNew) {
      const name = await askModal({ title: '新建网络', label: '网络名', placeholder: '例如 app-net', okText: '创建' });
      if (!name) return;
      try {
        await api(`/hosts/${host.id}/docker/networks`, { method: 'POST', body: { passphrase: pp, op: 'create', name, driver: 'bridge' } });
        toast('网络已创建', 'ok');
        await refresh();
      } catch (err) { toast(err.message, 'bad'); }
      return;
    }
    const net = e.target.closest('[data-dnet]');
    if (net) {
      if (!await confirmModal('删除网络', `删除网络 ${net.dataset.dnet}？`, '删除', true)) return;
      try {
        await api(`/hosts/${host.id}/docker/networks`, { method: 'POST', body: { passphrase: pp, op: 'rm', name: net.dataset.dnet } });
        toast('网络已删除', 'ok');
        await refresh();
      } catch (err) { toast(err.message, 'bad'); }
      return;
    }
    const el = e.target.closest('[data-dk]');
    if (!el) return;
    await doDk(el.dataset.dk, el.dataset.id || '');
  });

  await refresh();
}

async function openDisks(hostId, mount) {
  const host = S.hosts.find((h) => h.id === hostId) || await api('/hosts/' + hostId);
  if (!S.keys.length) S.keys = await api('/keys').catch(() => []);
  let pp = '';
  if (needsPassphraseFor(host)) { pp = await askPassphrase(); if (pp === null) return; }
  let mask;
  if (mount) {
    mount.innerHTML = '<div id="dkBody" class="muted small">正在读取…</div>';
    mask = mount;
  } else {
    mask = openModal({
      title: '磁盘 · ' + host.alias,
      wide: true,
      body: '<div id="dkBody" class="muted small">正在读取…</div>',
      footer: '<button class="btn" data-close>关闭</button>',
    });
  }
  const body = mask.querySelector('#dkBody');
  let devs = [];
  let swaps = [];

  const renderList = () => {
    const mounted = devs.filter((d) => d.mountpoint && d.mountpoint !== '[SWAP]' && ['part', 'lvm', 'disk'].includes(d.type));
    const expandable = (d) => ['ext2', 'ext3', 'ext4', 'xfs', 'btrfs'].includes(d.fstype) || d.type === 'lvm' || d.fstype === 'LVM2_member';
    const free = devs.filter((d) => !d.mountpoint && d.size >= 64 * 1024 * 1024
      && (d.type === 'part' || d.type === 'lvm' || d.type === 'disk')
      && (d.type === 'lvm' || d.children === 0)
      && !['swap', 'LVM2_member', 'iso9660'].includes(d.fstype));
    body.innerHTML = `
      <div class="card" style="margin-bottom:14px"><div class="card-head"><h3>已挂载</h3><span class="hint">${mounted.length}</span></div>
        ${mounted.length ? `<div class="table-wrap"><table><thead><tr><th>挂载点</th><th>设备</th><th>类型</th><th class="num">总大小</th><th class="num">已用</th><th class="num">可用</th><th>使用率</th><th class="r">操作</th></tr></thead><tbody>
          ${mounted.map((d) => `<tr>
            <td class="mono small">${esc(d.mountpoint)}</td>
            <td class="small mono">${esc(d.path)}</td>
            <td class="small">${esc(d.fstype || '—')}</td>
            <td class="small num">${fmtBytes(d.size)}</td>
            <td class="small num">${d.hasUsage ? fmtBytes(d.used) : '—'}</td>
            <td class="small num">${d.hasUsage ? fmtBytes(d.avail) : '—'}</td>
            <td style="width:150px;min-width:130px">${d.hasUsage ? `<div class="bar ${barClass(d.usedPct)}"><i style="width:${pct(d.usedPct)}%"></i></div><span class="small muted num">${(d.usedPct || 0).toFixed(0)}%</span>` : '<span class="small muted">—</span>'}</td>
            <td class="r" style="white-space:nowrap"><button class="btn sm" data-dsk="expand" data-dev="${esc(d.path)}" ${(expandable(d) && d.canExpand) ? '' : `disabled title="${expandable(d) ? '磁盘已无未分配空间，请先在云控制台扩容云盘' : '该文件系统不支持在线扩容'}"`}>扩容</button> <button class="btn sm" data-dsk="remount" data-dev="${esc(d.path)}" data-cur="${esc(d.mountpoint)}" ${['/', '/boot', '/boot/efi', '/usr', '/var', '/etc', '/opt/opsbox', '/tmp', '/root', '/home'].includes(d.mountpoint) ? 'disabled title="系统目录不允许重新挂载"' : ''}>重新挂载</button> <button class="btn sm" data-dsk="unmount" data-dev="${esc(d.path)}" data-cur="${esc(d.mountpoint)}" ${['/', '/boot', '/boot/efi', '/usr', '/var', '/etc', '/opt/opsbox', '/tmp', '/root', '/home'].includes(d.mountpoint) ? 'disabled title="系统目录不允许卸载"' : ''}>卸载</button></td></tr>`).join('')}
        </tbody></table></div>` : '<div class="card-body muted small">没有已挂载磁盘</div>'}
      </div>
      <div class="card" style="margin-bottom:14px"><div class="card-head"><h3>交换区</h3><span class="hint">${swaps.length}</span><span class="grow"></span><button class="btn sm" data-dsk="swapAdd">添加交换区</button></div>
        ${swaps.length ? `<div class="table-wrap"><table><thead><tr><th>设备</th><th>类型</th><th class="num">总大小</th><th class="num">已用</th><th>使用率</th><th class="num">优先级</th></tr></thead><tbody>
          ${swaps.map((sp) => { const u = sp.size ? (sp.used / sp.size) * 100 : 0; return `<tr>
            <td class="small mono">${esc(sp.name)}</td>
            <td class="small">${esc(sp.type || '—')}</td>
            <td class="small num">${fmtBytes(sp.size)}</td>
            <td class="small num">${fmtBytes(sp.used)}</td>
            <td style="width:150px;min-width:130px">${sp.size ? `<div class="bar ${barClass(u)}"><i style="width:${pct(u)}%"></i></div><span class="small muted num">${u.toFixed(0)}%</span>` : '<span class="small muted">—</span>'}</td>
            <td class="small num">${sp.prio}</td>
            <td class="r"><button class="btn sm" data-dsk="swapRm" data-name="${esc(sp.name)}" ${sp.type === 'file' ? '' : 'disabled title="分区交换区请通过分区管理移除"'}>删除</button></td></tr>`; }).join('')}
        </tbody></table></div>` : '<div class="card-body muted small">未启用交换区（没有 swap 分区或 swap 文件）</div>'}
      </div>
      <div class="card"><div class="card-head"><h3>可挂载设备</h3><span class="hint">${free.length}</span></div>
        ${free.length ? `<div class="table-wrap"><table><thead><tr><th>设备</th><th>类型</th><th class="num">大小</th><th>文件系统</th><th>型号</th><th class="r"></th></tr></thead><tbody>
          ${free.map((d) => `<tr>
            <td class="small mono">${esc(d.path)}</td>
            <td class="small">${esc(d.type)}</td>
            <td class="small num">${fmtBytes(d.size)}</td>
            <td class="small">${esc(d.fstype || '未格式化')}</td>
            <td class="small muted">${esc(d.model || '—')}</td>
            <td class="r"><button class="btn sm pri" data-dsk="mount" data-dev="${esc(d.path)}">挂载</button></td></tr>`).join('')}
        </tbody></table></div>` : '<div class="card-body muted small">没有可挂载的空闲设备</div>'}
      </div>
      <div class="small muted" style="margin-top:10px">扩容流程：growpart 扩分区 → resize2fs / xfs_growfs / btrfs resize；LVM 先 lvextend 扩逻辑卷。前提是已在云控制台把云盘扩大。</div>`;
  };

  const mountForm = (dev) => {
    body.innerHTML = `
      <div class="small muted" style="margin-bottom:12px">挂载 ${esc(dev.path)}（${fmtBytes(dev.size)}，${esc(dev.fstype || '未格式化')}）</div>
      <div class="grid2">
        <div><label>挂载点</label><input id="dMnt" value="/data" placeholder="/data"></div>
        <div><label>文件系统</label><select id="dFs"><option value="ext4">ext4</option><option value="xfs">xfs</option></select></div>
      </div>
      <div class="list-row" style="margin-top:10px"><div class="grow"><b class="small">格式化设备</b>
        <div class="small muted">${dev.fstype ? '已有文件系统，不允许格式化' : '设备未格式化，需要先格式化才能挂载'}</div></div>
        <input type="checkbox" id="dFmt" ${dev.fstype ? 'disabled' : 'checked'}></div>
      <div class="list-row"><div class="grow"><b class="small">写入 /etc/fstab</b>
        <div class="small muted">使用 UUID 挂载，带 nofail，重启自动挂载</div></div>
        <input type="checkbox" id="dFstab" checked></div>
      <div style="display:flex;gap:8px;justify-content:flex-end;margin-top:14px">
        <button class="btn" data-dsk="cancel">返回</button>
        <button class="btn pri" data-dsk="submitMount" data-dev="${esc(dev.path)}">确认挂载</button>
      </div>`;
  };

  const remountForm = (d) => {
    body.innerHTML = `
      <div class="small muted" style="margin-bottom:12px">把 ${esc(d.path)} 从 ${esc(d.mountpoint)} 卸载，再挂载到新位置；挂载期间使用该目录的服务会短暂中断。</div>
      <div class="grid2">
        <div><label>新挂载点</label><input id="dNewMnt" value="${esc(d.mountpoint)}" placeholder="/data"></div>
        <div><label>当前挂载点</label><input value="${esc(d.mountpoint)}" disabled></div>
      </div>
      <div class="list-row" style="margin-top:10px"><div class="grow"><b class="small">更新 /etc/fstab</b>
        <div class="small muted">按 UUID 把自动挂载位置改成新的挂载点</div></div>
        <input type="checkbox" id="dNewFstab" checked></div>
      <div class="list-row"><div class="grow"><b class="small">强制卸载</b>
        <div class="small muted">设备仍被进程占用时也继续；可能导致数据损坏，确认后再勾选</div></div>
        <input type="checkbox" id="dForce"></div>
      <div style="display:flex;gap:8px;justify-content:flex-end;margin-top:14px">
        <button class="btn" data-dsk="cancel">返回</button>
        <button class="btn pri" data-dsk="submitRemount" data-dev="${esc(d.path)}">确认重新挂载</button>
      </div>`;
  };

  const unmountForm = (d) => {
    body.innerHTML = `
      <div class="small muted" style="margin-bottom:12px">将卸载 ${esc(d.path)}（当前挂载在 ${esc(d.mountpoint)}）。磁盘上的数据不会删除，但正在使用该目录的程序会立即失去数据。</div>
      <div class="list-row"><div class="grow"><b class="small">同时移除 /etc/fstab 自动挂载项</b>
        <div class="small muted">移除后重启不会自动挂载；以后可在「可挂载设备」里重新挂载</div></div>
        <input type="checkbox" id="dUnFstab" checked></div>
      <div class="list-row"><div class="grow"><b class="small">强制（lazy）卸载</b>
        <div class="small muted">设备被占用时也继续，目录会稍后才真正释放；可能导致数据损坏</div></div>
        <input type="checkbox" id="dUnForce"></div>
      <div style="display:flex;gap:8px;justify-content:flex-end;margin-top:14px">
        <button class="btn" data-dsk="cancel">返回</button>
        <button class="btn pri" data-dsk="submitUnmount" data-dev="${esc(d.path)}" data-cur="${esc(d.mountpoint)}">确认卸载</button>
      </div>`;
  };

  const showOutput = (title, text) => {
    body.innerHTML = `<div class="card"><div class="card-head"><h3>${esc(title)}</h3></div>
      <div class="card-body"><pre class="small" style="max-height:50vh;overflow:auto;white-space:pre-wrap;margin:0">${esc(text || '(无输出)')}</pre></div></div>
      <div style="display:flex;gap:8px;justify-content:flex-end;margin-top:12px">
        <button class="btn" data-dsk="back">返回</button>
        <button class="btn pri" data-dsk="reload">刷新列表</button></div>`;
  };

  const refresh = async () => {
    body.innerHTML = '<div class="muted small">读取中…</div>';
    try {
      const r = await api(`/hosts/${host.id}/disks`, { method: 'POST', body: { passphrase: pp } });
      devs = r.devices || [];
      swaps = r.swap || [];
      renderList();
    } catch (e) {
      body.innerHTML = `<span class="badge bad">读取失败</span> <span class="small muted">${esc(e.message)}</span>`;
    }
  };

  mask.addEventListener('click', async (e) => {
    const el = e.target.closest('[data-dsk]');
    if (!el) return;
    const op = el.dataset.dsk;
    const devPath = el.dataset.dev || '';
    try {
      if (op === 'mount') {
        const dev = devs.find((d) => d.path === devPath);
        if (dev) mountForm(dev);
        return;
      }
      if (op === 'cancel' || op === 'back') { renderList(); return; }
      if (op === 'reload') { await refresh(); loadHostInfo(host.id, false, true, pp); return; }
      if (op === 'unmount') {
        const d = devs.find((x) => x.path === devPath);
        if (!d) { toast('设备不存在，请刷新', 'bad'); return; }
        unmountForm(d);
        return;
      }
      if (op === 'submitUnmount') {
        if (!await confirmModal('卸载磁盘', `确定卸载 ${devPath}？正在使用该目录的程序会立即失去数据。`, '确认卸载', true)) return;
        el.disabled = true;
        el.textContent = '卸载中…';
        toast('正在卸载，请稍候…');
        try {
          const r = await api(`/hosts/${host.id}/disks/unmount`, { method: 'POST', body: {
            passphrase: pp, device: devPath,
            force: mask.querySelector('#dUnForce').checked,
            removeFstab: mask.querySelector('#dUnFstab').checked,
          } });
          showOutput('卸载完成', r.output);
          loadHostInfo(host.id, false, true, pp);
        } catch (err) {
          el.disabled = false;
          el.textContent = '确认卸载';
          if (err.payload && err.payload.output) showOutput('卸载失败', err.payload.output);
          else toast(err.message, 'bad');
        }
        return;
      }
      if (op === 'remount') {
        const d = devs.find((x) => x.path === devPath);
        if (!d) { toast('设备不存在，请刷新', 'bad'); return; }
        remountForm(d);
        return;
      }
      if (op === 'submitRemount') {
        const newEl = mask.querySelector('#dNewMnt');
        if (!newEl) { toast('表单已失效，请关闭面板后重新打开', 'bad'); return; }
        const mnt = newEl.value.trim();
        if (!mnt.startsWith('/')) { toast('挂载点必须是绝对路径', 'bad'); return; }
        const ok = await confirmModal('重新挂载', `将卸载 ${devPath} 并挂载到 ${mnt}，使用该目录的服务会中断。继续？`, '确认重新挂载', true);
        if (!ok) return;
        el.disabled = true;
        el.textContent = '重新挂载中…';
        toast('正在重新挂载，请稍候…');
        try {
          const r = await api(`/hosts/${host.id}/disks/remount`, { method: 'POST', body: {
            passphrase: pp, device: devPath, mountpoint: mnt,
            addFstab: mask.querySelector('#dNewFstab').checked, force: mask.querySelector('#dForce').checked,
          } });
          showOutput('重新挂载完成', r.output);
          loadHostInfo(host.id, false, true, pp);
        } catch (err) {
          el.disabled = false;
          el.textContent = '确认重新挂载';
          if (err.payload && err.payload.output) showOutput('重新挂载失败', err.payload.output);
          else toast(err.message, 'bad');
        }
        return;
      }
      if (op === 'submitMount') {
        const mntEl = mask.querySelector('#dMnt');
        if (!mntEl) { toast('表单已失效，请关闭面板后重新打开', 'bad'); return; }
        const mnt = mntEl.value.trim();
        const fs = mask.querySelector('#dFs').value;
        const fmt = mask.querySelector('#dFmt').checked;
        const fstab = mask.querySelector('#dFstab').checked;
        if (!mnt.startsWith('/')) { toast('挂载点必须是绝对路径', 'bad'); return; }
        const dev = devs.find((d) => d.path === devPath);
        if (!dev) { toast('设备不存在，请刷新', 'bad'); return; }
        if (!dev.fstype && !fmt) { toast('设备未格式化，请勾选格式化', 'bad'); return; }
        if (fmt) {
          if (!await confirmModal('格式化并挂载', `将把 ${devPath} 格式化为 ${fs}，原有数据会全部丢失。继续？`, '格式化并挂载', true)) return;
        }
        el.disabled = true;
        el.textContent = '挂载中…';
        toast('正在挂载，请稍候…');
        try {
          const r = await api(`/hosts/${host.id}/disks/mount`, { method: 'POST', body: { passphrase: pp, device: devPath, mountpoint: mnt, fstype: fs, format: fmt, addFstab: fstab } });
          showOutput('挂载完成', r.output);
          loadHostInfo(host.id, false, true, pp);
        } catch (err) {
          el.disabled = false;
          el.textContent = '确认挂载';
          if (err.payload && err.payload.output) showOutput('挂载失败', err.payload.output);
          else toast(err.message, 'bad');
        }
        return;
      }
      if (op === 'swapAdd') {
        const v = await askModal({ title: '添加交换区', label: '大小（MB）', value: '2048', placeholder: '64–65536，建议 1024–4096', okText: '创建' });
        if (v === null) return;
        const mb = parseInt(v, 10);
        if (!mb || mb < 64 || mb > 65536) { toast('大小需在 64–65536 MB 之间', 'bad'); return; }
        const r = await api(`/hosts/${host.id}/swap/apply`, { method: 'POST', body: { action: 'add', sizeMb: mb, passphrase: pp } });
        toast('交换区已添加', 'ok');
        showOutput('交换区已添加', r.output || '');
        loadHostInfo(host.id, false, true, pp);
        return;
      }
      if (op === 'swapRm') {
        const name = el.dataset.name || '';
        if (!await confirmModal('删除交换区', `关闭并删除 ${name}？删除后可用内存会减少，请确认当前内存充足。`, '删除', true)) return;
        await api(`/hosts/${host.id}/swap/apply`, { method: 'POST', body: { action: 'remove', name, passphrase: pp } });
        toast('已删除 ' + name, 'ok');
        loadHostInfo(host.id, false, true, pp);
        return;
      }
      if (op === 'expand') {
        const dev = devs.find((d) => d.path === devPath);
        if (!dev) { toast('设备不存在，请刷新', 'bad'); return; }
        if (dev.type === 'lvm' && dev.expandMax >= 1024 * 1024 * 1024) {
          const maxGb = Math.max(1, Math.floor(dev.expandMax / (1024 * 1024 * 1024)));
          const curGb = dev.size / (1024 * 1024 * 1024);
          const m = openModal({
            title: '扩容磁盘',
            body: `<p class="small muted">${esc(devPath)} · 当前 ${fmtBytes(dev.size)}，最多可扩 ${fmtBytes(dev.expandMax)}</p>
              <input type="range" id="exRange" min="1" max="${maxGb}" step="1" value="${maxGb}" style="width:100%">
              <div class="small" style="margin-top:10px">选择扩容 <b id="exVal">${maxGb} GB</b>，扩后约 <b id="exTotal">${(curGb + maxGb).toFixed(1)} GB</b></div>`,
            footer: '<button class="btn" data-close>取消</button><button class="btn pri" id="exOk">开始扩容</button>',
          });
          const range = m.querySelector('#exRange');
          range.addEventListener('input', () => {
            const v = parseInt(range.value, 10);
            m.querySelector('#exVal').textContent = v + ' GB';
            m.querySelector('#exTotal').textContent = (curGb + v).toFixed(1) + ' GB';
          });
          m.querySelector('#exOk').onclick = async () => {
            const gb = parseInt(range.value, 10);
            try {
              const r = await api(`/hosts/${host.id}/disks/expand`, { method: 'POST', body: { device: devPath, amountMb: gb * 1024, passphrase: pp } });
              closeModal();
              showOutput('扩容完成', r.output);
              loadHostInfo(host.id, false, true, pp);
            } catch (err) { toast(err.message, 'bad'); }
          };
          return;
        }
        const how = dev.type === 'lvm' ? 'lvextend + 文件系统扩容' : 'growpart + 文件系统扩容';
        const confirmMsg = `对 ${devPath} 执行 ${how}？当前大小 ${fmtBytes(dev.size)}。请先在云控制台扩大云盘。`;
        if (!await confirmModal('扩容磁盘', confirmMsg, '开始扩容', true)) return;
        const r = await api(`/hosts/${host.id}/disks/expand`, { method: 'POST', body: { passphrase: pp, device: devPath } });
        showOutput('扩容完成', r.output);
        loadHostInfo(host.id, false, true, pp);
        return;
      }
    } catch (err) { toast(err.message, 'bad'); }
  });

  await refresh();
}

async function openFTPFiles(hostId, mount) {
  const host = (S.hosts || []).find((x) => x.id === hostId) || await api('/hosts/' + hostId);
  const main = mount || $('#hostMain');
  if (!main) return;
  const proto = host.protocol === 'ftps' ? 'FTPS' : 'FTP';
  let cur = '/';
  let curRaw = '';
  let parentPath = '/';
  let parentRaw = '';
  let root = '';
  let rootRaw = '';
  const norm = (p) => String(p || '').replace(/\/+$/, '') || '/';
  const sel = (raw, p) => (raw ? { raw, path: p } : { path: p });
  const openEditor = async (raw, p) => {
    let r;
    try { r = await api(`/hosts/${hostId}/ftp/read`, { method: 'POST', body: sel(raw, p) }); } catch (e) { toast(e.message, 'bad'); return; }
    const mask = openModal({
      title: '编辑 · ' + esc(p),
      wide: true,
      body: `<div class="small muted" style="margin-bottom:6px">${fmtBytes(r.size)} · ${r.encoding === 'gbk' ? 'GBK' : 'UTF-8'} · Ctrl/Cmd+S 保存</div>
        <textarea id="ftpEditor" spellcheck="false" style="width:100%;height:58vh;font-family:ui-monospace,Menlo,monospace;font-size:13px;line-height:1.5;resize:vertical"></textarea>`,
      footer: `<button class="btn" data-close>关闭</button><button class="btn pri" id="ftpSave">保存</button>`,
    });
    const ta = mask.querySelector('#ftpEditor');
    ta.value = r.content || '';
    let cm = null;
    const save = async () => {
      try { await api(`/hosts/${hostId}/ftp/write`, { method: 'POST', body: { ...sel(raw, p), content: cm ? cm.getValue() : ta.value, encoding: r.encoding || 'utf8' } }); toast('已保存', 'ok'); }
      catch (e) { toast(e.message, 'bad'); }
    };
    cm = cmEditor(ta, { mode: cmMode(p), onSave: save });
    mask.querySelector('#ftpSave').onclick = save;
    mask.addEventListener('keydown', (ev) => { if ((ev.metaKey || ev.ctrlKey) && String(ev.key).toLowerCase() === 's') { ev.preventDefault(); save(); } });
  };

  const bind = () => {
    main.querySelectorAll('[data-ftp-enter]').forEach((a) => (a.onclick = (ev) => { ev.preventDefault(); paint(a.dataset.ftpRaw, a.dataset.ftpEnter); }));
    const upBtn = main.querySelector('[data-ftp-up]');
    if (upBtn) upBtn.onclick = () => { if (norm(cur) !== norm(root)) paint(parentRaw, parentPath); };
    main.querySelector('[data-ftp-refresh]').onclick = () => paint(curRaw, cur, true);
    main.querySelector('[data-ftp-newfile]').onclick = async () => {
      const name = await askModal({ title: '新建文件', label: '文件名（含扩展名）', value: '', okText: '创建' });
      if (!name) return;
      try {
        const r = await api(`/hosts/${hostId}/ftp/create`, { method: 'POST', body: { ...sel(curRaw, cur), name } });
        toast('已创建', 'ok');
        await openEditor(r.raw, r.path);
        paint(curRaw, cur, true);
      } catch (e) { toast(e.message, 'bad'); }
    };
    main.querySelector('[data-ftp-mkdir]').onclick = async () => {
      const name = await askModal({ title: '新建文件夹', label: '文件夹名称', value: '', okText: '创建' });
      if (!name) return;
      try { await api(`/hosts/${hostId}/ftp/mkdir`, { method: 'POST', body: { ...sel(curRaw, cur), name } }); toast('已创建', 'ok'); paint(curRaw, cur, true); } catch (e) { toast(e.message, 'bad'); }
    };
    main.querySelectorAll('[data-ftp-edit]').forEach((a) => (a.onclick = (ev) => { ev.preventDefault(); openEditor(a.dataset.ftpRaw, a.dataset.ftpEdit); }));
    main.querySelectorAll('[data-ftp-chmod]').forEach((b) => (b.onclick = async () => {
      const cur = String(b.dataset.perm || '644').replace(/^0+/, '') || '644';
      const mode = await askModal({ title: '修改权限', label: '权限（如 644、755）', value: cur.length >= 3 ? cur : '644', okText: '确定' });
      if (!mode) return;
      if (!/^[0-7]{3,4}$/.test(mode)) { toast('权限格式不对，示例：644、755', 'bad'); return; }
      let recursive = false;
      if (b.dataset.type === 'dir') {
        recursive = await confirmModal('递归修改', `同时应用到 <b>${esc(b.dataset.ftpPath)}</b> 下所有子目录和文件？`, '递归修改', false);
      }
      try {
        await api(`/hosts/${hostId}/ftp/chmod`, { method: 'POST', body: { raw: b.dataset.ftpRaw, path: b.dataset.ftpPath, mode, recursive } });
        toast('权限已修改', 'ok'); paint(curRaw, cur, true);
      } catch (e) { toast(e.message, 'bad'); }
    }));

    main.querySelectorAll('[data-ftp-copy],[data-ftp-move]').forEach((b) => (b.onclick = async () => {
      const move = !!b.dataset.ftpMove;
      const dir = await askModal({ title: move ? '移动到目录' : '复制到目录', label: '目标目录（绝对路径）', value: cur, okText: '确定' });
      if (!dir) return;
      try {
        await api(`/hosts/${hostId}/ftp/${move ? 'move' : 'copy'}`, { method: 'POST', body: { raw: b.dataset.ftpRaw, path: b.dataset.ftpPath, dirPath: dir } });
        toast(move ? '已移动' : '已复制', 'ok'); paint(curRaw, cur, true);
      } catch (e) { toast(e.message, 'bad'); }
    }));

    main.querySelectorAll('[data-ftp-dl]').forEach((b) => (b.onclick = () => {
      const q = new URLSearchParams({ token: S.token, path: b.dataset.ftpDl });
      if (b.dataset.ftpRaw) q.set('raw', b.dataset.ftpRaw);
      const a = document.createElement('a');
      a.href = `/api/hosts/${hostId}/ftp/download?` + q.toString();
      document.body.appendChild(a); a.click(); a.remove();
    }));
    main.querySelectorAll('[data-ftp-del]').forEach((b) => (b.onclick = async () => {
      const ok = await confirmModal('删除', `确定删除 ${esc(b.dataset.ftpDel)}？此操作不可恢复。`, '删除', true);
      if (!ok) return;
      try { await api(`/hosts/${hostId}/ftp/rm`, { method: 'POST', body: { ...sel(b.dataset.ftpRaw, b.dataset.ftpDel), type: b.dataset.type } }); toast('已删除', 'ok'); paint(curRaw, cur, true); } catch (e) { toast(e.message, 'bad'); }
    }));
    main.querySelectorAll('[data-ftp-rename]').forEach((b) => (b.onclick = async () => {
      const name = await askModal({ title: '重命名', label: '新名称', value: b.dataset.name || '', okText: '保存' });
      if (!name) return;
      try { await api(`/hosts/${hostId}/ftp/rename`, { method: 'POST', body: { ...sel(b.dataset.ftpRaw, b.dataset.ftpRename), name } }); toast('已重命名', 'ok'); paint(curRaw, cur, true); } catch (e) { toast(e.message, 'bad'); }
    }));
    const upDir = main.querySelector('[data-ftp-uploaddir]');
    if (upDir) upDir.onclick = () => {
      const inp = document.createElement('input');
      inp.type = 'file'; inp.webkitdirectory = true; inp.multiple = true;
      inp.onchange = async () => {
        const files = Array.from(inp.files || []);
        if (!files.length) return;
        const dirs = new Map([['', { raw: curRaw, path: cur }]]);
        const relOf = (f) => (f.webkitRelativePath || f.name).split('/');
        // 先按层级建目录
        const rels = files.map(relOf);
        rels.sort((a, b) => a.length - b.length);
        for (const parts of rels) {
          let acc = '';
          for (let i = 0; i < parts.length - 1; i++) {
            const seg = parts[i]; if (!seg) continue;
            const parent = dirs.get(acc) || dirs.get('');
            acc = acc ? acc + '/' + seg : seg;
            if (dirs.has(acc)) continue;
            try {
              const r = await api(`/hosts/${hostId}/ftp/mkdir`, { method: 'POST', body: { ...sel(parent.raw, parent.path), name: seg } });
              dirs.set(acc, { raw: r.raw, path: r.path });
            } catch (e) {
              dirs.set(acc, { raw: parent.raw ? parent.raw + '/' + seg : '', path: parent.path.replace(/\/$/, '') + '/' + seg });
            }
          }
        }
        let okN = 0, badN = 0;
        for (const f of files) {
          const parts = relOf(f); const dirRel = parts.slice(0, -1).join('/');
          const d = dirs.get(dirRel) || dirs.get('');
          const fd = new FormData();
          fd.append('dir', d.path); if (d.raw) fd.append('dirRaw', d.raw); fd.append('file', f, f.name);
          try {
            const res = await fetch(`/api/hosts/${hostId}/ftp/upload`, { method: 'POST', headers: { 'X-OpsBox-Token': S.token }, body: fd });
            const data = await res.json().catch(() => ({}));
            if (!res.ok) throw new Error(data.error || '上传失败');
            okN++;
          } catch (e) { badN++; toast(f.webkitRelativePath || f.name, 'bad'); }
        }
        toast(`文件夹上传完成：成功 ${okN} 个${badN ? '，失败 ' + badN + ' 个' : ''}`, badN ? 'warn' : 'ok');
        paint(curRaw, cur, true);
      };
      inp.click();
    };

    const up = main.querySelector('[data-ftp-upload]');
    if (up) up.onclick = () => {
      const inp = document.createElement('input');
      inp.type = 'file'; inp.multiple = true;
      inp.onchange = async () => {
        for (const f of Array.from(inp.files || [])) {
          const fd = new FormData(); fd.append('dir', cur); if (curRaw) fd.append('dirRaw', curRaw); fd.append('file', f, f.name);
          try {
            const res = await fetch(`/api/hosts/${hostId}/ftp/upload`, { method: 'POST', headers: { 'X-OpsBox-Token': S.token }, body: fd });
            const data = await res.json().catch(() => ({}));
            if (!res.ok) throw new Error(data.error || '上传失败');
          } catch (e) { toast(f.name + '：' + e.message, 'bad'); }
        }
        toast('上传完成', 'ok'); paint(curRaw, cur, true);
      };
      inp.click();
    };
  };
  const paint = async (pRaw, pPath, silent) => {
    let r;
    try { r = await api(`/hosts/${hostId}/ftp/list`, { method: 'POST', body: { raw: pRaw || '', path: pPath || '' } }); }
    catch (e) { if (!silent) toast('读取目录失败：' + e.message, 'bad'); return; }
    cur = r.path || pPath || '/';
    curRaw = r.raw || pRaw || '';
    parentPath = r.parentPath || '/';
    parentRaw = r.parentRaw || '';
    if (!root) { root = cur; rootRaw = curRaw; }
    const rows = (r.entries || []).map((e) => {
      const isDir = e.type === 'dir';
      const raw = esc(e.raw || '');
      const nameCell = isDir
        ? `<a href="javascript:void 0" data-ftp-enter="${esc(e.path)}" data-ftp-raw="${raw}">📁 ${esc(e.name)}</a>`
        : (isTextFile(e.name) ? `<a href="javascript:void 0" data-ftp-edit="${esc(e.path)}" data-ftp-raw="${raw}" title="点击在线编辑">${esc(e.name)}</a>` : esc(e.name));
      return `<tr><td>${nameCell}</td>
        <td class="mono small">${isDir ? '<span class="muted">DIR</span>' : fmtBytes(e.size)}</td>
        <td class="mono small">${esc(e.perm || '')}</td>
        <td class="mono small">${e.modTime ? new Date(e.modTime * 1000).toLocaleString() : ''}</td>
        <td style="text-align:right;white-space:nowrap">${isDir ? '' : `<button class="btn sm" data-ftp-dl="${esc(e.path)}" data-ftp-raw="${raw}">下载</button> `}<button class="btn sm" data-ftp-chmod="${esc(e.path)}" data-ftp-raw="${raw}" data-ftp-path="${esc(e.path)}" data-type="${e.type}" data-perm="${esc(e.perm || '')}">权限</button> <button class="btn sm" data-ftp-copy="${esc(e.path)}" data-ftp-raw="${raw}" data-ftp-path="${esc(e.path)}">复制</button> <button class="btn sm" data-ftp-move="${esc(e.path)}" data-ftp-raw="${raw}" data-ftp-path="${esc(e.path)}">移动</button> <button class="btn sm" data-ftp-rename="${esc(e.path)}" data-ftp-raw="${raw}" data-name="${esc(e.name)}">重命名</button> <button class="btn sm danger" data-ftp-del="${esc(e.path)}" data-ftp-raw="${raw}" data-type="${e.type}">删除</button></td></tr>`;
    }).join('');
    main.innerHTML = `<div class="card"><div class="card-head"><h3>文件管理 · ${proto}</h3>
      <div class="row-actions"><button class="btn" data-ftp-up${norm(cur) === norm(root) ? ' disabled' : ''}>上一级</button><button class="btn" data-ftp-refresh>刷新</button><button class="btn" data-ftp-newfile>新建文件</button><button class="btn" data-ftp-mkdir>新建文件夹</button><button class="btn" data-ftp-uploaddir>上传文件夹</button><button class="btn pri" data-ftp-upload>上传文件</button></div></div>
      <div class="card-body"><div class="pathline mono small" style="margin-bottom:8px">${esc(cur)}${norm(cur) === norm(root) ? ' <span class="muted">（登录目录，已锁定不可向上）</span>' : ''}</div>
        <div class="table-wrap"><table class="table"><thead><tr><th>名称</th><th>大小</th><th>权限</th><th>修改时间</th><th></th></tr></thead>
        <tbody>${rows || '<tr><td colspan="5" class="muted">空目录</td></tr>'}</tbody></table></div>
        <div class="small muted" style="margin-top:8px">${proto} hosts support browsing, uploading, downloading, renaming and deleting; SSH-only modules are hidden for FTP hosts. 文件浏览锁定在登录目录，不能向上越界。</div></div></div>`;
    bind();
  };
  main.innerHTML = '<div class="card"><div class="card-body muted small">正在读取 FTP 目录…</div></div>';
  await paint('', '');
}

async function openFiles(hostId, mount) {
  const host = S.hosts.find((h) => h.id === hostId) || await api('/hosts/' + hostId);
  if (!S.keys.length) S.keys = await api('/keys').catch(() => []);
  let pp = '';
  if (needsPassphraseFor(host)) { pp = await askPassphrase(); if (pp === null) return; }
  let mask;
  if (mount) {
    mount.innerHTML = '<div id="fileBody" class="muted small">正在读取…</div>';
    mask = mount;
  } else {
    mask = openModal({
      title: '文件 · ' + host.alias,
      wide: true,
      body: '<div id="fileBody" class="muted small">正在读取…</div>',
      footer: '<button class="btn" data-close>关闭</button>',
    });
  }
  const body = mask.querySelector('#fileBody');
  let cur = '';
  let entries = [];
  let homeDir = '';
  let rendered = false;
  const uploadTasks = new Map();
  let taskSeq = 0;
  let loadSeq = 0;
  const treeCache = new Map();
  const treeOpen = new Set();
  let defaultPath = '';
  let autoExpanded = false;
  let rsyncCaps = false;
  api(`/hosts/${host.id}/transfer-caps?passphrase=${encodeURIComponent(pp)}`)
    .then((c) => { rsyncCaps = !!c.canRsync; })
    .catch(() => {});

  const loadTreeDir = async (p) => {
    const r = await api(`/hosts/${host.id}/files/list`, { method: 'POST', body: { path: p, passphrase: pp } });
    const dirs = (r.entries || []).filter((e) => e.type === 'dir');
    treeCache.set(p, dirs);
    return dirs;
  };

  const ensureTreePath = async (p) => {
    if (p) treeOpen.add(p);
    const parts = p.split('/').filter(Boolean);
    let acc = '';
    for (const seg of parts) {
      acc += '/' + seg;
      treeOpen.add(acc);
      if (!treeCache.has(acc)) {
        try { await loadTreeDir(acc); } catch (e) { /* 目录不可读则忽略 */ }
      }
    }
  };

  const setBusy = (on) => {
    const main = mask.querySelector('.files-main');
    if (main) main.classList.toggle('loading', on);
    const b = mask.querySelector('#fBusy');
    if (b) b.hidden = !on;
  };

  const load = async (p) => {
    const seq = ++loadSeq;
    if (!rendered) body.innerHTML = '<div class="muted small"><span class="spin"></span> 读取中…</div>';
    else setBusy(true);
    try {
      const r = await api(`/hosts/${host.id}/files/list`, { method: 'POST', body: { path: p || '', passphrase: pp } });
      if (seq !== loadSeq) return;
      cur = r.path;
      entries = r.entries || [];
      if (r.home) homeDir = r.home;
      treeCache.set(cur, entries.filter((e) => e.type === 'dir'));
      await ensureTreePath(cur);
      if (seq !== loadSeq) return;
      render(homeDir);
      if (!autoExpanded) {
        autoExpanded = true;
        if (defaultPath && homeDir && defaultPath === homeDir) expandTree(homeDir, 0, 0).catch(() => {});
        else if (homeDir) { treeOpen.delete(homeDir); renderTree(); }
        if ((homeDir || '/') !== '/') expandTree('/', 0, 0).catch(() => {});
      }
      return true;
    } catch (e) {
      if (seq !== loadSeq) return false;
      if (rendered) { setBusy(false); toast('读取失败：' + e.message, 'bad'); }
      else body.innerHTML = `<span class="badge bad">读取失败</span> <span class="small muted">${esc(e.message)}</span>`;
      return false;
    }
  };

  const render = (home) => {
    closeRowMenu();
    const rows = entries.map((f) => {
      const isDir = f.type === 'dir';
      return `<tr>
        <td>${isDir ? `<span class="file-name mono" data-file="enter" data-path="${esc(f.path)}">${esc(f.name)}/</span>`
          : (isTextFile(f.name) ? `<span class="file-name mono" data-file="openfile" data-path="${esc(f.path)}">${esc(f.name)}</span>` : `<span class="mono">${esc(f.name)}</span>`)}${f.protected ? `<span class="shield" title="系统保护：禁止改名/删除/写入/改权限">${SHIELD_ICON}</span>` : ''}</td>
        <td class="num small">${isDir ? '—' : fmtBytes(f.size)}</td>
        <td class="small muted mono">${esc(f.mode)}</td>
        <td class="small muted">${new Date(f.modTime * 1000).toLocaleString()}</td>
        <td class="r cell-actions"><button class="btn sm menu-btn" data-menu="1" data-menu-path="${esc(f.path)}" aria-haspopup="menu">更多 ▾</button></td></tr>`;
    }).join('');
    body.innerHTML = `
      <div class="files-layout">
      <aside class="file-tree" id="fTree"></aside>
      <div class="files-main">
      <div class="file-bar">
        <input id="fPath" class="mono" value="${esc(cur)}" placeholder="输入绝对路径，回车前往">
        <span class="file-busy" id="fBusy" hidden><span class="spin"></span>加载中…</span>
        <span class="up-split">
          <button class="btn sm pri" data-file="upload">上传</button>
          <button class="btn sm pri up-caret" data-upmenu="1" aria-haspopup="menu" title="选择上传方式">▾</button>
        </span>
        <span class="up-split">
          <button class="btn sm" data-new-menu="1" aria-haspopup="menu">新建</button>
          <button class="btn sm up-caret" data-new-menu="1" aria-haspopup="menu" title="新建文件或文件夹">▾</button>
        </span>
        <button class="btn sm" data-file="refresh">刷新</button>
        <button class="btn sm" data-file="setdefault" title="设置每次打开文件管理时进入的目录">默认路径</button>
      </div>
      <div class="file-progress-list" id="fProgList" hidden></div>
      <input type="file" id="fInput" multiple hidden>
      <input type="file" id="fDirInput" webkitdirectory multiple hidden>
      <input type="file" id="fRsyncInput" hidden>
      <div class="table-wrap"><table><thead><tr><th>名称</th><th class="num">大小</th><th>权限</th><th>修改时间</th><th class="r"></th></tr></thead><tbody>
        ${rows || '<tr><td colspan="5" class="muted small">空目录</td></tr>'}
      </tbody></table></div>
      <div class="small muted" style="margin-top:8px">当前显示 ${esc(cur)}；上传是浏览器 → 控制端 → 目标机的直传（SFTP），单文件上限 512 MB。</div>
      </div></div>`;
    rendered = true;
    renderTree();
    const pathIn = mask.querySelector('#fPath');
    if (pathIn) pathIn.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') { e.preventDefault(); load(pathIn.value.trim()); }
    });
    const inp = mask.querySelector('#fInput');
    const dirInp = mask.querySelector('#fDirInput');
    const CHUNK_SIZE = 2 << 20;
    const BIG_FILE = 64 << 20;
    const MAX_PARALLEL = 3;

    const statRemote = async (path2, signal) => {
      const q = new URLSearchParams({ path: path2, passphrase: pp });
      return await api(`/hosts/${host.id}/files/stat?` + q.toString(), { signal });
    };

    const paintTasks = () => {
      const list = mask.querySelector('#fProgList');
      if (!list) return;
      const items = [...uploadTasks.values()];
      list.hidden = items.length === 0;
      list.innerHTML = items.map((t) => `
        <div class="file-progress" data-task="${t.id}">
          <div class="fp-bar"><i style="width:${Math.max(0, Math.min(100, t.pct))}%"></i></div>
          <span class="fp-name" title="${esc(t.name)}">${esc(t.name)}</span>
          <span class="fp-meta">${t.pct}% · ${fmtBytes(t.off)} / ${fmtBytes(t.size)}${t.text ? ' · ' + esc(t.text) : ''}</span>
          <button class="btn sm" data-task-cancel="${t.id}">取消</button>
        </div>`).join('');
      list.querySelectorAll('[data-task-cancel]').forEach((b) => {
        b.onclick = () => { const t = uploadTasks.get(Number(b.dataset.taskCancel)); if (t && t.ac) t.ac.abort(); };
      });
      const busy = items.length > 0;
      mask.querySelectorAll('[data-file="upload"], [data-file="uploaddir"]').forEach((b) => {
        b.disabled = busy;
        b.title = busy ? '有上传任务进行中，完成或取消后可继续上传' : '';
      });
    };

    const newTask = (name, size) => {
      const t = { id: ++taskSeq, name, size: Math.max(1, size), off: 0, pct: 0, text: '', ac: null };
      uploadTasks.set(t.id, t);
      paintTasks();
      return t;
    };

    const uploadOne = async (t, fn) => {
      t.ac = new AbortController();
      paintTasks();
      try {
        await fn(t.ac.signal, (off, speed) => {
          t.off = off;
          t.pct = Math.floor((off * 100) / t.size);
          t.text = speed ? fmtBytes(speed) + '/s' : '';
          paintTasks();
        });
      } catch (e) {
        if (e.name === 'AbortError') toast('已取消：' + t.name, 'warn');
        else toast('上传失败：' + t.name + ' · ' + e.message, 'bad');
      } finally {
        uploadTasks.delete(t.id);
        paintTasks();
      }
    };

    const uploadBig = async (file, dir, t) => {
      await uploadOne(t, async (signal, report) => {
        const target = (dir.replace(/\/$/, '') || '') + '/' + file.name;
        report(0, 0);
        const remote = await statRemote(target, signal).catch((e) => {
          if (e.name === 'AbortError') throw e;
          return { exists: false };
        });
        let off = 0;
        if (remote.exists && !remote.isDir && remote.size > 0 && remote.size < file.size) {
          off = remote.size;
          toast(`检测到远端已有 ${fmtBytes(off)}，从断点继续上传 ${file.name}`, 'warn');
        } else if (remote.exists && !remote.isDir && remote.size >= file.size) {
          toast(`远端已有同名文件（${fmtBytes(remote.size)}），将覆盖上传 ${file.name}`, 'warn');
        }
        report(off, 0);
        const t0 = Date.now();
        const b0 = off;
        while (off < file.size) {
          const blob = file.slice(off, Math.min(file.size, off + CHUNK_SIZE));
          const fd = new FormData();
          fd.append('dir', dir);
          fd.append('name', file.name);
          fd.append('offset', String(off));
          fd.append('passphrase', pp);
          fd.append('file', blob, file.name);
          const res = await fetch(`/api/hosts/${host.id}/files/upload-chunk`, { method: 'POST', headers: { 'X-OpsBox-Token': S.token }, body: fd, signal });
          const data = await res.json().catch(() => ({}));
          if (!res.ok) throw new Error(data.error || ('HTTP ' + res.status));
          off += blob.size;
          const speed = (off - b0) / ((Date.now() - t0) / 1000 + 0.001);
          report(off, speed);
        }
        const check = await statRemote(target).catch(() => ({ exists: false }));
        if (!check.exists || check.size !== file.size) {
          throw new Error(`上传不完整：远端 ${check.exists ? fmtBytes(check.size) : '无文件'}，本地 ${fmtBytes(file.size)}`);
        }
      });
    };

    const uploadSmallBatch = async (files, dir) => {
      const total = files.reduce((a, f) => a + f.size, 0);
      const t = newTask(`${files.length} 个小文件`, total);
      await uploadOne(t, async (signal, report) => {
        const fd = new FormData();
        fd.append('dir', dir);
        fd.append('passphrase', pp);
        files.forEach((f) => fd.append('file', f));
        const res = await fetch(`/api/hosts/${host.id}/files/upload`, { method: 'POST', headers: { 'X-OpsBox-Token': S.token }, body: fd, signal });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) throw new Error(data.error || '上传失败');
        report(total, 0);
      });
    };

    const runPool = async (items, limit, worker) => {
      let i = 0;
      const runners = Array.from({ length: Math.min(limit, items.length) }, async () => {
        while (i < items.length) {
          const item = items[i++];
          await worker(item);
        }
      });
      await Promise.all(runners);
    };

    if (dirInp) dirInp.onchange = async () => {
      const files = Array.from(dirInp.files || []);
      dirInp.value = '';
      if (!files.length) return;
      const groups = new Map();
      for (const f of files) {
        const rel = (f.webkitRelativePath || f.name).split('/');
        rel.pop();
        const sub = rel.join('/');
        const target = sub ? cur.replace(/\/$/, '') + '/' + sub : cur;
        if (!groups.has(target)) groups.set(target, []);
        groups.get(target).push(f);
      }
      try {
        const dirs = [...groups.keys()].filter((d) => d !== cur);
        for (let i = 0; i < dirs.length; i += 20) {
          await api(`/hosts/${host.id}/files/mkdir`, { method: 'POST', body: { paths: dirs.slice(i, i + 20), passphrase: pp } });
        }
        const jobs = [];
        for (const [dir, list] of groups) {
          const small = list.filter((f) => f.size < BIG_FILE);
          const big = list.filter((f) => f.size >= BIG_FILE);
          if (small.length) jobs.push(() => uploadSmallBatch(small, dir));
          big.forEach((f) => jobs.push(() => uploadBig(f, dir, newTask(f.name, f.size))));
        }
        await runPool(jobs, MAX_PARALLEL, (job) => job());
        toast(`上传完成：${files.length} 个文件`, 'ok');
        await load(cur);
      } catch (e) {
        toast('上传失败：' + e.message, 'bad');
        await load(cur);
      }
    };

    inp.onchange = async () => {
      try {
      const files = Array.from(inp.files || []);
      inp.value = '';
      if (!files.length) return;
      const small = files.filter((f) => f.size < BIG_FILE);
      const big = files.filter((f) => f.size >= BIG_FILE);
      const jobs = [];
      if (small.length) jobs.push(() => uploadSmallBatch(small, cur));
      big.forEach((f) => jobs.push(() => uploadBig(f, cur, newTask(f.name, f.size))));
      await runPool(jobs, MAX_PARALLEL, (job) => job());
      toast(`上传完成：${files.length} 个文件`, 'ok');
      await load(cur);
      } catch (e) {
        toast('上传失败：' + e.message, 'bad');
      }
    };

    paintTasks();

  };

  const expandTree = async (p, depth, limit) => {
    if (!p || depth > limit || treeCache.size > 160) return;
    let kids = treeCache.get(p);
    if (!kids) {
      try { kids = await loadTreeDir(p); } catch (e) { return; }
      treeCache.set(p, kids);
    }
    treeOpen.add(p);
    renderTree();
    if (depth === limit) return;
    await Promise.all(kids.map((d) => expandTree(d.path, depth + 1, limit)));
  };

  const renderTree = () => {
    const el = mask.querySelector('#fTree');
    if (!el) return;
    const row = (path, name, depth) => {
      const open = treeOpen.has(path);
      const kids = open ? (treeCache.get(path) || []) : [];
      return `<div class="tree-row ${cur === path ? 'on' : ''}" data-tree="${esc(path)}" style="padding-left:${8 + depth * 14}px" title="${esc(path)}">
          <span class="tw" data-tw="${esc(path)}">${open ? '▾' : '▸'}</span><span class="tname">${esc(name)}</span></div>`
        + kids.map((d) => row(d.path, d.name, depth + 1)).join('');
    };
    const roots = [];
    if (homeDir) roots.push({ path: homeDir, name: '主目录' });
    if (homeDir !== '/') roots.push({ path: '/', name: '根目录 /' });
    el.innerHTML = roots.map((r) => row(r.path, r.name, 0)).join('') || '<div class="muted small">未能读取目录</div>';
  };

  const openTextEditor = async (p) => {
    if (!isTextFile(p)) { toast('该文件类型不支持在线编辑', 'bad'); return; }
    let d;
    try {
      d = await api(`/hosts/${host.id}/files/read?path=${encodeURIComponent(p)}&passphrase=${encodeURIComponent(pp)}`);
    } catch (e) { toast('读取失败：' + e.message, 'bad'); return; }
    const readOnly = d.binary || d.truncated;
    const hint = d.binary ? '二进制文件，仅可查看，不能在线编辑。'
      : d.truncated ? '文件超过 1 MB，只显示前 1 MB，已禁止保存。'
      : `大小 ${fmtBytes(d.size)} · 按 Ctrl/Cmd+S 保存`;
    const m2 = openModal({
      title: '查看 / 编辑 · ' + p,
      wide: true,
      body: `<div class="small muted" style="margin-bottom:8px">${hint}</div><textarea id="edText" class="file-editor" spellcheck="false" ${readOnly ? 'readonly' : ''}></textarea>`,
      footer: `<button class="btn" data-close>关闭</button>${readOnly ? '' : '<button class="btn pri" id="edSave">保存</button>'}`,
    });
    const ta = m2.querySelector('#edText');
    ta.value = d.binary ? '' : d.content;
    let cm = null;
    const doSave = async () => {
      try {
        await api(`/hosts/${host.id}/files/write`, { method: 'POST', body: { path: p, content: cm ? cm.getValue() : ta.value, passphrase: pp } });
        toast('已保存 ' + p, 'ok');
        closeModal();
        load(cur);
      } catch (e) { toast('保存失败：' + e.message, 'bad'); }
    };
    cm = cmEditor(ta, { mode: cmMode(p), readOnly, onSave: readOnly ? null : doSave });
    const saveBtn = m2.querySelector('#edSave');
    if (saveBtn) saveBtn.onclick = doSave;
    if (!cm) {
      ta.addEventListener('keydown', (e) => {
        if ((e.metaKey || e.ctrlKey) && (e.key === 's' || e.key === 'S')) { e.preventDefault(); if (!readOnly) doSave(); }
      });
    }
  };

  let menuEl = null, menuOff = null;
  const closeRowMenu = () => {
    if (menuEl) { menuEl.remove(); menuEl = null; }
    if (menuOff) { document.removeEventListener('mousedown', menuOff, true); menuOff = null; }
  };
  const openSimpleMenu = (anchor, items) => {
    closeRowMenu();
    menuEl = document.createElement('div');
    menuEl.className = 'menu-pop';
    items.forEach(([label, fn]) => {
      const b = document.createElement('button');
      b.className = 'menu-item';
      b.textContent = label;
      b.onclick = () => { closeRowMenu(); fn(); };
      menuEl.appendChild(b);
    });
    document.body.appendChild(menuEl);
    const r = anchor.getBoundingClientRect();
    const w = menuEl.offsetWidth || 150;
    menuEl.style.top = (r.bottom + 6) + 'px';
    menuEl.style.left = Math.max(8, Math.min(r.right - w, window.innerWidth - w - 8)) + 'px';
    requestAnimationFrame(() => { if (menuEl) menuEl.classList.add('on'); });
    const off = (ev) => {
      if (!menuEl || menuEl.contains(ev.target) || ev.target.closest('[data-upmenu]') || ev.target.closest('[data-new-menu]')) return;
      closeRowMenu();
    };
    menuOff = off;
    document.addEventListener('mousedown', off, true);
  };

  const newFilePrompt = async () => {
    const name = await askModal({ title: '新建文件', label: '文件名', placeholder: '例如 README.md', okText: '创建' });
    if (name === null) return;
    const n = (name || '').trim();
    if (!n || n.includes('/') || n === '.' || n === '..') { toast('文件名不合法：不能包含 /', 'bad'); return; }
    if (n.length > 200) { toast('文件名过长', 'bad'); return; }
    const full = (cur === '/' ? '' : cur) + '/' + n;
    if (entries.some((x) => x.path === full)) { toast('已存在同名文件或文件夹', 'bad'); return; }
    try {
      await api(`/hosts/${host.id}/files/write`, { method: 'POST', body: { path: full, content: '', passphrase: pp } });
      toast('已创建 ' + full, 'ok');
      load(cur);
    } catch (e) { toast('创建失败：' + e.message, 'bad'); }
  };

  const symlinkPrompt = async () => {
    const mask2 = openModal({
      title: '新建软链接',
      body: `<label>链接名称</label><input id="slName" placeholder="例如 current" autocomplete="off">
        <label style="margin-top:10px">指向路径</label><input id="slTarget" placeholder="例如 /opt/apps/releases/v1.2" autocomplete="off">
        <div class="small muted" style="margin-top:6px">在 ${esc(cur)} 下创建；目标可以是文件或目录，也可以尚不存在（dangling 链接）。</div>`,
      footer: `<button class="btn" data-no>取消</button><button class="btn pri" data-yes>创建</button>`,
    });
    const nameEl = mask2.querySelector('#slName');
    const tgtEl = mask2.querySelector('#slTarget');
    mask2.querySelector('[data-no]').onclick = () => closeModal();
    mask2.querySelector('[data-yes]').onclick = async () => {
      const name = nameEl.value.trim();
      const target = tgtEl.value.trim();
      if (!name) { toast('请填写链接名称', 'bad'); return; }
      if (name.includes('/') || name === '.' || name === '..') { toast('链接名称不能包含 /', 'bad'); return; }
      if (!target) { toast('请填写指向路径', 'bad'); return; }
      try {
        const r = await api(`/hosts/${host.id}/files/symlink`, { method: 'POST', body: { dir: cur, name, target, passphrase: pp } });
        toast('已创建软链接：' + r.path, 'ok');
        closeModal();
        load(cur);
      } catch (e) { toast(e.message, 'bad'); }
    };
    setTimeout(() => nameEl.focus(), 40);
  };

  const showRowMenu = (anchor, entry) => {
    closeRowMenu();
    const items = entry.type === 'dir'
      ? [['打包下载', 'archive'], ['权限', 'chmod'], ['改名', 'rename'], ['移动', 'move'], ['复制', 'copy'], ['删除', 'del', true]]
      : [['下载', 'download'], ...(isTextFile(entry.name) ? [['编辑', 'editor']] : []), ['权限', 'chmod'], ['改名', 'rename'], ['移动', 'move'], ['复制', 'copy'], ['删除', 'del', true]];
    if (entry.type !== 'dir' && ARCHIVE_RE.test(entry.name)) items.splice(1, 0, ['解压到目录', 'extract']);
    menuEl = document.createElement('div');
    menuEl.className = 'menu-pop';
    const locked = ['editor', 'chmod', 'rename', 'move', 'del'];
    items.forEach(([label, op, danger]) => {
      const b = document.createElement('button');
      b.className = 'menu-item' + (danger ? ' danger' : '');
      b.textContent = label;
      if (entry.protected && locked.includes(op)) {
        b.disabled = true;
        b.title = '系统保护目录内的文件，禁止修改';
      }
      b.onclick = () => {
        closeRowMenu();
        handleFileAction({ dataset: { file: op, path: entry.path, name: entry.name, type: entry.type, perm: entry.perm, mode: entry.mode } });
      };
      menuEl.appendChild(b);
    });
    document.body.appendChild(menuEl);
    const r = anchor.getBoundingClientRect();
    const w = 152;
    menuEl.style.left = Math.max(8, Math.min(r.right - w, window.innerWidth - w - 8)) + 'px';
    menuEl.style.top = Math.min(r.bottom + 6, window.innerHeight - 250) + 'px';
    requestAnimationFrame(() => { if (menuEl) menuEl.classList.add('on'); });
    menuOff = (ev) => {
      if (menuEl && !menuEl.contains(ev.target) && !ev.target.closest('[data-menu]')) closeRowMenu();
    };
    document.addEventListener('mousedown', menuOff, true);
  };

  const openMkdirModal = () => {
    const m = openModal({
      title: '新建文件夹',
      body: `<label>路径（可多行，支持 a/b/c 这类子路径）</label>
        <textarea id="mkPaths" class="mono" rows="5" placeholder="logs&#10;logs/nginx&#10;backups/2026-12" style="width:100%;min-height:110px;resize:vertical"></textarea>
        <div class="small muted" style="margin-top:6px">相对路径基于当前目录解析：${esc(cur)}；已存在的目录会跳过。</div>`,
      footer: '<button class="btn" data-close>取消</button><button class="btn pri" id="mkSave">创建</button>',
    });
    const ta = m.querySelector('#mkPaths');
    setTimeout(() => ta.focus(), 40);
    m.querySelector('#mkSave').onclick = async () => {
      const raw = ta.value.split('\n').map((x) => x.trim()).filter(Boolean);
      if (!raw.length) { toast('请输入至少一个路径', 'bad'); return; }
      const paths = raw.map((p) => p.startsWith('/') ? p : cur.replace(/\/$/, '') + '/' + p);
      try {
        const r = await api(`/hosts/${host.id}/files/mkdir`, { method: 'POST', body: { paths, passphrase: pp } });
        const okN = (r.created || []).length;
        const skipN = (r.skipped || []).length;
        const bad = r.errors || [];
        if (bad.length) toast(`已创建 ${okN} 个，已存在 ${skipN} 个；失败 ${bad.length} 个：${bad[0].path}（${bad[0].error}）`, 'bad');
        else toast(`已创建 ${okN} 个文件夹${skipN ? `，${skipN} 个已存在` : ''}`, 'ok');
        closeModal();
        load(cur);
      } catch (e) { toast(e.message, 'bad'); }
    };
  };

  const openPermModal = (entry) => {
    const isDir = entry.type === 'dir';
    const current = entry.perm || (isDir ? '755' : '644');
    const m = openModal({
      title: '修改权限 · ' + entry.path,
      body: `<label>权限（八进制）</label><input id="permInput" class="mono" value="${esc(current)}" autocomplete="off">
        <div class="perm-presets">
          <button class="btn sm" data-perm="644">644 普通文件</button>
          <button class="btn sm" data-perm="755">755 可执行/目录</button>
          <button class="btn sm" data-perm="600">600 仅属主读写</button>
          <button class="btn sm" data-perm="700">700 仅属主</button>
        </div>
        ${isDir ? '<label class="checkbox"><input type="checkbox" id="permRec"> 递归应用到目录内所有内容</label>' : ''}
        <div class="small muted" style="margin-top:6px">当前：${esc(entry.mode || '')}（${esc(entry.perm || '')}）</div>`,
      footer: '<button class="btn" data-close>取消</button><button class="btn pri" id="permSave">保存</button>',
    });
    const inp = m.querySelector('#permInput');
    m.querySelectorAll('[data-perm]').forEach((b) => { b.onclick = () => { inp.value = b.dataset.perm; }; });
    setTimeout(() => { inp.focus(); inp.select(); }, 30);
    inp.addEventListener('keydown', (e) => { if (e.key === 'Enter') m.querySelector('#permSave').click(); });
    m.querySelector('#permSave').onclick = async () => {
      const mode = inp.value.trim();
      if (!/^[0-7]{3,4}$/.test(mode)) { toast('请输入 3–4 位八进制，例如 644', 'bad'); return; }
      try {
        const recEl = m.querySelector('#permRec');
        await api(`/hosts/${host.id}/files/chmod`, { method: 'POST', body: { path: entry.path, mode, recursive: !!(isDir && recEl && recEl.checked), passphrase: pp } });
        toast('权限已更新为 ' + mode, 'ok');
        closeModal();
        load(cur);
      } catch (err) { toast(err.message, 'bad'); }
    };
  };

  const openDefaultModal = async () => {
    const v = await askModal({
      title: '文件管理默认路径',
      label: '打开文件管理时进入的目录（留空恢复主目录）',
      value: defaultPath,
      placeholder: '/root',
      hint: '只对当前主机生效，保存后下次打开即生效；目录不存在时会自动回到主目录。',
    });
    if (v === null) return;
    const d = String(v).trim();
    if (d && !d.startsWith('/')) { toast('请输入绝对路径', 'bad'); return; }
    try {
      const r = await api(`/hosts/${host.id}/files/default`, { method: 'POST', body: { path: d } });
      defaultPath = r.path || '';
      toast(defaultPath ? '默认路径已设为 ' + defaultPath : '已恢复主目录', 'ok');
    } catch (e) { toast(e.message, 'bad'); }
  };

  const openExtractModal = async (p, name) => {
    const dir = p.slice(0, p.lastIndexOf('/')) || '/';
    const dest = await askModal({
      title: '解压 · ' + name,
      label: '解压到目录（绝对路径，不存在会创建）',
      value: dir,
      placeholder: dir,
      okText: '开始解压',
      hint: '支持 zip / tar / tar.gz / tgz / tar.bz2 / tar.xz / gz / bz2 / xz / 7z / rar；写入受系统保护目录会被拒绝。',
    });
    if (dest === null) return;
    const d = String(dest || '').trim();
    if (!d.startsWith('/')) { toast('目录必须是绝对路径', 'bad'); return; }
    toast('正在解压 ' + name + ' …');
    try {
      const r = await api(`/hosts/${host.id}/files/extract`, { method: 'POST', body: { path: p, dest: d, passphrase: pp } });
      toast('已解压到 ' + (r.extracted || d), 'ok');
      await load(d);
    } catch (e) { toast('解压失败：' + e.message, 'bad'); }
  };

  const handleFileAction = async (el) => {
    const op = el.dataset.file;
    const p = el.dataset.path || '';
    try {
      if (op === 'enter') return load(p);
      if (op === 'go') { const v = mask.querySelector('#fPath').value.trim(); return load(v); }
      if (op === 'up') { const up = cur.replace(/\/[^/]+$/, '') || '/'; return load(up); }
      if (op === 'home') return load('');
      if (op === 'refresh') return load(cur);
      if (op === 'upload') { mask.querySelector('#fInput').click(); return; }
      if (op === 'uploaddir') { mask.querySelector('#fDirInput').click(); return; }
      if (op === 'extract') { await openExtractModal(p, el.dataset.name || p.split('/').pop()); return; }
      if (op === 'setdefault') { await openDefaultModal(); return; }
      if (op === 'mkdir') { openMkdirModal(); return; }
      if (op === 'download') {
        const a = document.createElement('a');
        a.href = `/api/hosts/${host.id}/files/download?token=${encodeURIComponent(S.token)}&passphrase=${encodeURIComponent(pp)}&path=${encodeURIComponent(p)}`;
        a.download = '';
        document.body.appendChild(a);
        a.click();
        a.remove();
        return;
      }
      if (op === 'openfile') { if (isTextFile(p)) await openTextEditor(p); else handleFileAction({ dataset: { file: 'download', path: p } }); return; }
      if (op === 'editor') { await openTextEditor(p); return; }
      if (op === 'chmod') { openPermModal({ path: p, type: el.dataset.type, perm: el.dataset.perm, mode: el.dataset.mode }); return; }
      if (op === 'archive') {
        const a = document.createElement('a');
        a.href = `/api/hosts/${host.id}/files/archive?token=${encodeURIComponent(S.token)}&passphrase=${encodeURIComponent(pp)}&path=${encodeURIComponent(p)}`;
        a.download = '';
        document.body.appendChild(a);
        a.click();
        a.remove();
        toast('开始打包下载 ' + p);
        return;
      }
      if (op === 'move' || op === 'copy') {
        const label = op === 'move' ? '移动' : '复制';
        const dst = await askModal({ title: `${label}到目录`, label: '目标目录（绝对路径）', value: cur, okText: label, hint: `源：${p}` });
        if (dst === null) return;
        const dir = dst.trim();
        if (!dir.startsWith('/')) { toast('目标目录必须是绝对路径', 'bad'); return; }
        toast(`正在${label}到 ${dir} …`);
        await api(`/hosts/${host.id}/files/transfer`, { method: 'POST', body: { src: p, dstDir: dir, mode: op, passphrase: pp } });
        toast(`${label}完成`, 'ok');
        return load(cur);
      }
      if (op === 'rename') {
        const oldName = el.dataset.name || p.split('/').pop();
        const name = await askModal({ title: '重命名', label: '新名称', value: oldName, okText: '重命名' });
        if (name === null) return;
        if (!name || name === oldName) return;
        if (name.includes('/')) { toast('名称不能包含 /', 'bad'); return; }
        await api(`/hosts/${host.id}/files/rename`, { method: 'POST', body: { path: p, name, passphrase: pp } });
        toast('已重命名：' + name, 'ok');
        return load(cur);
      }
      if (op === 'del') {
        const recursive = el.dataset.type === 'dir';
        if (!await confirmModal('删除', `删除 ${p}${recursive ? '（含目录内所有内容）' : ''}？`, '删除', true)) return;
        await api(`/hosts/${host.id}/files/rm`, { method: 'POST', body: { path: p, recursive, passphrase: pp } });
        toast('已删除 ' + p, 'ok');
        return load(cur);
      }
    } catch (err) { toast(err.message, 'bad'); }
  };

  mask.addEventListener('click', async (e) => {
    const tw = e.target.closest('[data-tw]');
    if (tw) {
      const p = tw.dataset.tw;
      if (treeOpen.has(p)) treeOpen.delete(p);
      else {
        treeOpen.add(p);
        if (!treeCache.has(p)) { try { await loadTreeDir(p); } catch (err) { toast(err.message, 'bad'); } }
      }
      renderTree();
      return;
    }
    const tr = e.target.closest('[data-tree]');
    if (tr) { await load(tr.dataset.tree); return; }
    const mb = e.target.closest('[data-menu]');
    if (mb) {
      const entry = entries.find((x) => x.path === mb.dataset.menuPath);
      if (entry) showRowMenu(mb, entry);
      return;
    }
    const nm = e.target.closest('[data-new-menu]');
    if (nm) {
      openSimpleMenu(nm, [
        ['新建文件', () => newFilePrompt()],
        ['新建文件夹', () => handleFileAction({ dataset: { file: 'mkdir' } })],
        ['新建软链接', () => symlinkPrompt()],
      ]);
      return;
    }
    const um = e.target.closest('[data-upmenu]');
    if (um) {
      const upItems = [
        ['上传文件', () => handleFileAction({ dataset: { file: 'upload' } })],
        ['上传文件夹', () => handleFileAction({ dataset: { file: 'uploaddir' } })],
      ];
      if (rsyncCaps) upItems.push(['用 rsync 上传（大文件/断点续传）', () => mask.querySelector('#fRsyncInput').click()]);
      openSimpleMenu(um, upItems);
      return;
    }
    const el = e.target.closest('[data-file]');
    if (el) handleFileAction(el);
  });

  const rsyncInp = mask.querySelector('#fRsyncInput');
  if (rsyncInp) rsyncInp.onchange = async () => {
    const f = rsyncInp.files[0];
    rsyncInp.value = '';
    if (!f) return;
    const nameB64 = btoa(unescape(encodeURIComponent(f.name)));
    toast(`正在把 ${f.name}（${fmtBytes(f.size)}）发送到控制端…`);
    try {
      const res = await fetch(`/api/hosts/${host.id}/rsync-upload?dir=${encodeURIComponent(cur)}&passphrase=${encodeURIComponent(pp)}`, {
        method: 'POST', headers: { 'X-OpsBox-Token': S.token, 'X-File-Name': nameB64 }, body: f,
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(data.error || ('HTTP ' + res.status));
      openTaskTerminal(data.taskId, `rsync 上传 ${f.name}`, () => paint(curRaw, cur));
    } catch (e) { toast('rsync 上传失败：' + e.message, 'bad'); }
  };

  try { defaultPath = (await api(`/hosts/${host.id}/files/default`)).path || ''; } catch (e) { defaultPath = ''; }
  if (defaultPath) {
    const ok = await load(defaultPath);
    if (!ok) { toast('默认路径不可用，已回到主目录', 'warn'); await load(''); }
  } else {
    await load('');
  }
}


async function openSiteLog(hostId, domain, pp) {
  const m = openModal({
    title: '访问日志 · ' + domain,
    wide: true,
    body: '<div class="muted small">读取中…</div>',
    footer: '<button class="btn" data-log="refresh">刷新</button><button class="btn danger" data-log="clear">清空</button><button class="btn" data-close>关闭</button>',
  });
  const body = m.querySelector('.modal-body');
  const load = async () => {
    body.innerHTML = '<div class="muted small">读取中…</div>';
    try {
      const r = await api(`/hosts/${hostId}/sites/log`, { method: 'POST', body: { domain, passphrase: pp } });
      body.innerHTML = `<div class="small muted" style="margin-bottom:8px">${esc(r.path)} · ${r.size} 字节（最近 300 行）</div>
        <pre class="mono small" style="max-height:56vh;overflow:auto;white-space:pre-wrap;margin:0">${esc(r.content || '（暂无日志）')}</pre>`;
    } catch (e) {
      body.innerHTML = `<span class="badge bad">读取失败</span> <span class="small muted">${esc(e.message)}</span>`;
    }
  };
  m.addEventListener('click', async (e) => {
    const b = e.target.closest('[data-log]');
    if (!b) return;
    if (b.dataset.log === 'clear') {
      if (!await confirmModal('清空日志', `清空 ${domain} 的访问日志？`, '清空', true)) return;
      try {
        await api(`/hosts/${hostId}/sites/log`, { method: 'POST', body: { domain, passphrase: pp, clear: true } });
        toast('日志已清空', 'ok');
        openSiteLog(hostId, domain, pp);
      } catch (err) { toast('清空失败：' + err.message, 'bad'); }
      return;
    }
    load();
  });
  await load();
}

async function checkSiteGlobal(hostId, domain) {
  const host = (S.hosts || []).find((h) => h.id === hostId) || await api('/hosts/' + hostId);
  if (!S.keys.length) S.keys = await api('/keys').catch(() => []);
  let pp = '';
  if (needsPassphraseFor(host)) { pp = await askPassphrase(); if (pp === null) return; }
  try {
    const r = await api(`/hosts/${hostId}/sites/check`, { method: 'POST', body: { domain, passphrase: pp } });
    toast(`https://${domain} 返回 ${r.statusCode || '无响应'}`, r.ok ? 'ok' : 'bad');
  } catch (e) { toast(e.message, 'bad'); }
}

async function openSites(hostId, mount) {
  const host = S.hosts.find((h) => h.id === hostId) || await api('/hosts/' + hostId);
  if (!S.keys.length) S.keys = await api('/keys').catch(() => []);
  let pp = '';
  if (needsPassphraseFor(host)) { pp = await askPassphrase(); if (pp === null) return; }
  let mask;
  if (mount) {
    mount.innerHTML = '<div id="siteBody" class="muted small">正在读取…</div>';
    mask = mount;
  } else {
    mask = openModal({
      title: '站点 · ' + host.alias,
      wide: true,
      body: '<div id="siteBody" class="muted small">正在读取…</div>',
      footer: '<button class="btn" data-close>关闭</button>',
    });
  }
  const body = mask.querySelector('#siteBody');
  let sites = [];
  let caddy = 'none';
  let caddyName = '';
  let siteDir = '/opt/opsbox/edge/apps';
  let editDomain = '';

  const render = () => {
    const kindText = caddy === 'container' ? ('容器 ' + (caddyName || 'opsbox-caddy')) : caddy === 'host' ? '宿主机 caddy' : '未安装';
    body.innerHTML = `
      <div style="display:flex;justify-content:space-between;align-items:center;gap:10px;margin-bottom:10px">
        <div class="small muted">Caddy 网关：<b>${esc(kindText)}</b> · 站点文件 ${esc(siteDir)}/*.caddy</div>
        <button class="btn sm" data-site="sync">按 UFW 同步端口</button>
      </div>
      <div class="table-wrap"><table><thead><tr><th>域名</th><th>类型</th><th>目标</th><th class="r">操作</th></tr></thead><tbody>
      ${sites.length ? sites.map((st) => `<tr><td class="mono small">${esc(st.domain)}<div class="site-open-wrap"><a class="site-open" href="${esc(siteURL(st.domain))}" target="_blank" rel="noopener">新窗口打开 ↗</a></div></td>
        <td>${st.type === 'legacy' ? '<span class="badge">Caddyfile</span>' : `<span class="badge ${st.type === 'static' ? 'ok' : 'warn'}">${st.type === 'static' ? '静态' : '反代'}</span>`}</td>
        <td class="mono small">${st.type === 'legacy' ? '<span class="muted">Caddyfile 原有站点（只读）</span>' : esc(st.type === 'static' ? (st.root || '—') : (st.upstream || '—'))}${st.allowed && st.allowed.length ? `<div class="small muted">来源：${esc(st.allowed.join(', '))}</div>` : ''}${st.browse ? '<div class="small muted">可浏览目录</div>' : ''}${(st.encode || st.stream || st.maxBody) ? `<div class="small muted">${[st.encode ? '压缩' : '', st.stream ? 'SSE' : '', st.maxBody ? 'max_size ' + esc(st.maxBody) : ''].filter(Boolean).join(' · ')}</div>` : ''}</td>
        <td class="r"><span class="row-actions" style="justify-content:flex-end">${st.type === 'legacy' ? '' : '<button class="btn sm" data-site="log" data-domain="' + esc(st.domain) + '">日志</button><button class="btn sm" data-site="edit" data-domain="' + esc(st.domain) + '">编辑</button>'}<button class="btn sm" data-site="check" data-domain="${esc(st.domain)}">检查 HTTPS</button>${st.type === 'legacy' ? '' : '<button class="btn sm danger" data-site="del" data-name="' + esc(st.name) + '" data-domain="' + esc(st.domain) + '">删除</button>'}</span></td></tr>`).join('')
        : '<tr><td colspan="4" class="muted small">还没有站点。可以反代已有服务，或添加静态站点并上传 zip。</td></tr>'}
      </tbody></table></div>
      <div class="hr"></div>
      <div class="grid2">
        <div><label>域名 / IP:端口</label><input id="sDomain" placeholder="ops.example.com 或 203.0.113.10:8080"></div>
        <div><label>类型</label><select id="sType"><option value="proxy">反向代理</option><option value="static">静态站点</option></select></div>
      </div>
      <div class="grid2" id="sProxyWrap" style="margin-top:10px">
        <div><label>上游</label><input id="sUp" value="127.0.0.1:3000" placeholder="127.0.0.1:3000"></div>
        <div></div>
      </div>
      <div class="grid2" id="sStaticWrap" style="margin-top:10px;display:none">
        <div><label>内容目录</label><input id="sRoot" placeholder="默认 /opt/opsbox/static/域名"></div>
        <div><label>上传 zip（可选）</label>
          <span class="file-pick">
            <button type="button" class="btn sm" onclick="document.getElementById('sZip').click()">选择文件</button>
            <span class="small muted" id="sZipName">未选择任何文件</span>
            <input type="file" id="sZip" accept=".zip,application/zip" hidden onchange="var n=document.getElementById('sZipName'); n.textContent = this.files && this.files[0] ? this.files[0].name : '未选择任何文件';">
          </span>
        </div>
        <div style="grid-column:1/-1;margin-top:2px"><label style="display:flex;align-items:center;gap:8px;font-weight:400;cursor:pointer">
          <input type="checkbox" id="sBrowse" style="width:auto;margin:0"> 允许浏览目录（没有 index.html 时显示文件列表）</label></div>
      </div>
      <div style="margin-top:10px"><label>来源 IP / CIDR（可选，仅对带端口的地址生效）</label>
        <input id="sAllow" placeholder="留空=公网可访问；多个用逗号分隔，如 1.2.3.4,10.0.0.0/8"></div>
      <details style="margin-top:10px"><summary class="small muted" style="cursor:pointer">高级选项：压缩 / SSE / 请求体上限 / 跨域 / 附加指令</summary>
        <div class="grid2" style="margin-top:8px">
          <label style="display:flex;align-items:center;gap:8px;font-weight:400;cursor:pointer"><input type="checkbox" id="sEncode" style="width:auto;margin:0"> 压缩（zstd + gzip）</label>
          <label style="display:flex;align-items:center;gap:8px;font-weight:400;cursor:pointer"><input type="checkbox" id="sStream" style="width:auto;margin:0"> 流式转发（SSE：关闭缓冲、超时 1h）</label>
        </div>
        <div style="margin-top:8px"><label>请求体上限 max_size（可选，如 100GB）</label><input id="sMaxBody" placeholder="留空表示不限制"></div>
        <div style="margin-top:8px"><label>跨域 CORS（可选，自动加响应头与 OPTIONS 预检）</label>
          <div style="display:flex;gap:10px;align-items:center;flex-wrap:wrap">
            <input id="sCorsOrigin" placeholder="留空=关闭；* 或 https://app.example.com" style="flex:1;min-width:240px">
            <label style="display:flex;align-items:center;gap:6px;font-weight:400;white-space:nowrap;margin:0"><input type="checkbox" id="sCorsCred" style="width:auto;margin:0"> 允许凭据</label>
          </div>
          <div class="small muted" style="margin-top:4px">填 * 时不能勾允许凭据；多个来源请分多次或改用「附加指令」。</div>
        </div>
        <div style="margin-top:8px"><label>附加指令（追加到站点块内，每行一条 Caddy 指令）</label><textarea id="sExtra" rows="4" placeholder='header X-Frame-Options "DENY"'></textarea></div>
      </details>
      <div class="small muted" style="margin:8px 0 12px">域名需已解析到这台 VPS，且 80/443 已放行，Caddy 会自动申请证书；也可用 IP:端口（如 203.0.113.10:8080）走明文 HTTP，端口会自动开在 Caddy 容器上，记得在防火墙/云安全组放行。静态站点：zip 会解压到内容目录，index.html 放在根目录即可访问。</div>
      <div style="display:flex;justify-content:flex-end;gap:8px">
        <button class="btn" id="sCancel" data-site="cancel" style="display:none">取消编辑</button>
        <button class="btn pri" data-site="save">添加 / 更新站点</button>
      </div>`;
  };

  const refresh = async () => {
    body.innerHTML = '<div class="muted small">读取中…</div>';
    try {
      const r = await api(`/hosts/${host.id}/sites`, { method: 'POST', body: { passphrase: pp } });
      sites = r.sites || [];
      caddy = r.caddy || 'none';
      caddyName = r.container || '';
      siteDir = r.siteDir || siteDir;
      render();
    } catch (e) {
      body.innerHTML = `<span class="badge bad">读取失败</span> <span class="small muted">${esc(e.message)}</span>`;
    }
  };

  mask.addEventListener('change', (e) => {
    if (e.target.id !== 'sType') return;
    const stat = e.target.value === 'static';
    const pw = mask.querySelector('#sProxyWrap');
    const sw = mask.querySelector('#sStaticWrap');
    if (pw) pw.style.display = stat ? 'none' : '';
    if (sw) sw.style.display = stat ? '' : 'none';
  });

  mask.addEventListener('click', async (e) => {
    const el = e.target.closest('[data-site]');
    if (!el) return;
    const op = el.dataset.site;
    try {
      if (op === 'edit') {
        const st = sites.find((x) => x.domain === el.dataset.domain);
        if (!st) return;
        editDomain = st.domain;
        mask.querySelector('#sDomain').value = st.domain;
        mask.querySelector('#sType').value = st.type === 'static' ? 'static' : 'proxy';
        mask.querySelector('#sUp').value = st.upstream || '';
        mask.querySelector('#sRoot').value = st.root || '';
        mask.querySelector('#sAllow').value = (st.allowed || []).join(',');
        mask.querySelector('#sEncode').checked = !!st.encode;
        mask.querySelector('#sStream').checked = !!st.stream;
        mask.querySelector('#sMaxBody').value = st.maxBody || '';
        mask.querySelector('#sExtra').value = st.extra || '';
        mask.querySelector('#sCorsOrigin').value = st.corsOrigin || '';
        mask.querySelector('#sCorsCred').checked = !!st.corsCredentials;
        mask.querySelector('#sBrowse').checked = !!st.browse;
        const stat = st.type === 'static';
        mask.querySelector('#sProxyWrap').style.display = stat ? 'none' : '';
        mask.querySelector('#sStaticWrap').style.display = stat ? '' : 'none';
        const cancelBtn = mask.querySelector('#sCancel');
        const saveBtn = mask.querySelector('[data-site="save"]');
        if (cancelBtn) cancelBtn.style.display = '';
        if (saveBtn) saveBtn.textContent = '更新站点';
        mask.querySelector('#sDomain').scrollIntoView({ block: 'center' });
        toast('已载入站点信息，修改后点下方「更新站点」');
        return;
      }
      if (op === 'cancel') {
        editDomain = '';
        const cancelBtn = mask.querySelector('#sCancel');
        const saveBtn = mask.querySelector('[data-site="save"]');
        if (cancelBtn) cancelBtn.style.display = 'none';
        if (saveBtn) saveBtn.textContent = '添加 / 更新站点';
        for (const id of ['#sDomain', '#sUp', '#sRoot', '#sAllow', '#sMaxBody', '#sExtra', '#sCorsOrigin']) {
          const node = mask.querySelector(id);
          if (node) node.value = '';
        }
        mask.querySelector('#sType').value = 'proxy';
        mask.querySelector('#sBrowse').checked = false;
        mask.querySelector('#sEncode').checked = false;
        mask.querySelector('#sStream').checked = false;
        mask.querySelector('#sCorsCred').checked = false;
        mask.querySelector('#sProxyWrap').style.display = '';
        mask.querySelector('#sStaticWrap').style.display = 'none';
        render();
        toast('已取消编辑');
        return;
      }
      if (op === 'log') {
        openSiteLog(host.id, el.dataset.domain, pp);
        return;
      }
      if (op === 'sync') {
        const r = await api(`/hosts/${host.id}/sites/sync`, { method: 'POST', body: { passphrase: pp } });
        toast((r.output || '已同步').slice(0, 200));
        sites = (await api(`/hosts/${host.id}/sites`, { method: 'POST', body: { passphrase: pp } })).sites || [];
        caddy = (await api(`/hosts/${host.id}/sites`, { method: 'POST', body: { passphrase: pp } })).caddy || caddy;
        render();
        return;
      }
      if (op === 'save') {
        const domain = mask.querySelector('#sDomain').value.trim();
        const typ = mask.querySelector('#sType').value;
        const up = mask.querySelector('#sUp').value.trim();
        const root = mask.querySelector('#sRoot').value.trim();
        const zipEl = mask.querySelector('#sZip');
        const zip = typ === 'static' && zipEl && zipEl.files ? zipEl.files[0] : null;
        const allow = mask.querySelector('#sAllow').value.trim();
        const extra = mask.querySelector('#sExtra').value;
        const maxBody = mask.querySelector('#sMaxBody').value.trim();
        const encode = mask.querySelector('#sEncode').checked;
        const stream = mask.querySelector('#sStream').checked;
        const corsOrigin = mask.querySelector('#sCorsOrigin').value.trim();
        const corsCredentials = mask.querySelector('#sCorsCred').checked;
        const browse = mask.querySelector('#sBrowse').checked;
        if (!domain) { toast('请输入域名', 'bad'); return; }
        if (typ === 'proxy' && !up) { toast('请输入上游地址', 'bad'); return; }
        if (corsOrigin === '*' && corsCredentials) { toast('允许凭据时来源不能是 *，请填具体域名', 'bad'); return; }
        const r = await api(`/hosts/${host.id}/sites/save`, { method: 'POST', body: { domain, type: typ, upstream: up, root, allowed: allow, browse, encode, stream, maxBody, extra, corsOrigin, corsCredentials, oldDomain: editDomain, passphrase: pp } });
        sites = r.sites || [];
        editDomain = '';
        render();
        if (zip) {
          toast('站点已保存，正在上传 zip …');
          const fd = new FormData();
          fd.append('domain', domain);
          fd.append('root', root);
          fd.append('passphrase', pp);
          fd.append('file', zip);
          const res = await fetch(`/api/hosts/${host.id}/sites/static/upload`, { method: 'POST', headers: { 'X-OpsBox-Token': S.token }, body: fd });
          const data = await res.json().catch(() => ({}));
          if (!res.ok) throw new Error(data.error || '上传 zip 失败');
          sites = data.sites || sites;
          render();
          toast('静态文件已上传并解压', 'ok');
        } else {
          toast('站点已保存并重载 Caddy', 'ok');
        }
        return;
      }
      if (op === 'download') {
        const a = document.createElement('a');
        a.href = `/api/hosts/${host.id}/files/download?token=${encodeURIComponent(S.token)}&passphrase=${encodeURIComponent(pp)}&path=${encodeURIComponent(p)}`;
        a.download = '';
        document.body.appendChild(a);
        a.click();
        a.remove();
        return;
      }
      if (op === 'editor') { await openTextEditor(p); return; }
      if (op === 'chmod') { openPermModal({ path: p, type: el.dataset.type, perm: el.dataset.perm, mode: el.dataset.mode }); return; }
      if (op === 'archive') {
        const a = document.createElement('a');
        a.href = `/api/hosts/${host.id}/files/archive?token=${encodeURIComponent(S.token)}&passphrase=${encodeURIComponent(pp)}&path=${encodeURIComponent(p)}`;
        a.download = '';
        document.body.appendChild(a);
        a.click();
        a.remove();
        toast('开始打包下载 ' + p);
        return;
      }
      if (op === 'move' || op === 'copy') {
        const label = op === 'move' ? '移动' : '复制';
        const dst = await askModal({ title: `${label}到目录`, label: '目标目录（绝对路径）', value: cur, okText: label, hint: `源：${p}` });
        if (dst === null) return;
        const dir = dst.trim();
        if (!dir.startsWith('/')) { toast('目标目录必须是绝对路径', 'bad'); return; }
        toast(`正在${label}到 ${dir} …`);
        await api(`/hosts/${host.id}/files/transfer`, { method: 'POST', body: { src: p, dstDir: dir, mode: op, passphrase: pp } });
        toast(`${label}完成`, 'ok');
        return load(cur);
      }
      if (op === 'rename') {
        const oldName = el.dataset.name || p.split('/').pop();
        const name = await askModal({ title: '重命名', label: '新名称', value: oldName, okText: '重命名' });
        if (name === null) return;
        if (!name || name === oldName) return;
        if (name.includes('/')) { toast('名称不能包含 /', 'bad'); return; }
        await api(`/hosts/${host.id}/files/rename`, { method: 'POST', body: { path: p, name, passphrase: pp } });
        toast('已重命名：' + name, 'ok');
        return load(cur);
      }
      if (op === 'del') {
        const name = el.dataset.name;
        const delDomain = el.dataset.domain || '';
        if (!await confirmModal('删除站点', `删除 ${delDomain || name} 的 Caddy 站点文件并重载？`, '删除', true)) return;
        const r = await api(`/hosts/${host.id}/sites/delete`, { method: 'POST', body: { name, domain: delDomain, passphrase: pp } });
        sites = r.sites || [];
        render();
        toast('站点已删除', 'ok');
        return;
      }
      if (op === 'check') {
        const domain = el.dataset.domain;
        el.disabled = true;
        el.textContent = '检查中…';
        try {
          const r = await api(`/hosts/${host.id}/sites/check`, { method: 'POST', body: { domain, passphrase: pp } });
          toast(`https://${domain} 返回 ${r.statusCode || '无响应'}`, r.ok ? 'ok' : 'bad');
        } finally {
          el.disabled = false;
          el.textContent = '检查 HTTPS';
        }
        return;
      }
    } catch (err) { toast(err.message, 'bad'); }
  });

  await refresh();
}

async function editTimezone(hostId) {
  const host = S.hosts.find((h) => h.id === hostId) || await api('/hosts/' + hostId);
  if (!S.keys.length) S.keys = await api('/keys').catch(() => []);
  const info = S.infoCache[hostId] || {};
  const cur = (info.time && info.time.timezone) || '';
  const groups = {
    '亚洲': ['Asia/Shanghai', 'Asia/Hong_Kong', 'Asia/Macau', 'Asia/Taipei', 'Asia/Singapore', 'Asia/Tokyo', 'Asia/Seoul', 'Asia/Bangkok', 'Asia/Jakarta', 'Asia/Kuala_Lumpur', 'Asia/Manila', 'Asia/Dubai', 'Asia/Kolkata'],
    '欧洲': ['Europe/London', 'Europe/Paris', 'Europe/Berlin', 'Europe/Frankfurt', 'Europe/Amsterdam', 'Europe/Madrid', 'Europe/Rome', 'Europe/Moscow'],
    '美洲': ['America/New_York', 'America/Chicago', 'America/Denver', 'America/Los_Angeles', 'America/Sao_Paulo', 'America/Toronto', 'America/Mexico_City'],
    '大洋洲': ['Australia/Sydney', 'Australia/Melbourne', 'Australia/Perth', 'Pacific/Auckland'],
    '其他': ['UTC', 'Etc/UTC', 'Etc/GMT-8'],
  };
  const all = Object.values(groups).flat();
  const hasCur = all.includes(cur);
  const opts = Object.entries(groups).map(([label, list]) => `<optgroup label="${label}">${list.map((z) => `<option value="${z}" ${z === cur ? 'selected' : ''}>${z}</option>`).join('')}</optgroup>`).join('');
  const curOpt = cur && !hasCur ? `<option value="${cur}" selected>${esc(cur)}（当前）</option>` : '';
  const defSel = !cur ? 'selected' : '';
  const mask = openModal({
    title: '设置时区 · ' + host.alias,
    body: `
      <p class="small muted">当前时区：<b>${esc(cur || '未知')}</b>。修改立即生效，会改变系统与容器日志的时间。</p>
      <select id="tzIn">${curOpt}${opts}</select>
      <div class="small muted" style="margin-top:8px">常用：Asia/Shanghai、Asia/Singapore、UTC、Europe/Frankfurt</div>`,
    footer: '<button class="btn" data-close>取消</button><button class="btn pri" id="tzGo">保存</button>',
  });
  const sel = mask.querySelector('#tzIn');
  if (defSel) sel.value = 'Asia/Shanghai';
  mask.querySelector('#tzGo').onclick = async () => {
    const tz = sel.value.trim();
    if (!tz) { toast('请选择时区', 'bad'); return; }
    let pp = '';
    if (needsPassphraseFor(host)) { pp = await askPassphrase(); if (pp === null) return; }
    try {
      await api(`/hosts/${host.id}/time/set`, { method: 'POST', body: { timezone: tz, passphrase: pp } });
      closeModal();
      toast('时区已设置为 ' + tz, 'ok');
      loadHostInfo(host.id, false, true, pp);
    } catch (e) { toast(e.message, 'bad'); }
  };
}

async function editHostname(hostId) {
  const host = S.hosts.find((h) => h.id === hostId) || await api('/hosts/' + hostId);
  if (!S.keys.length) S.keys = await api('/keys').catch(() => []);
  const info = S.infoCache[hostId] || {};
  const cur = info.hostname || '';
  const mask = openModal({
    title: '设置主机名 · ' + host.alias,
    body: `
      <p class="small muted">当前主机名：<b>${esc(cur || '未知')}</b>。只影响本机 hostname，不改 DNS 记录。</p>
      <input id="hnIn" placeholder="例如 web-sg-01" value="${esc(cur)}">
      <div class="small muted" style="margin-top:8px">仅允许字母、数字、连字符；不能以连字符开头或结尾，最长 63 字符。</div>`,
    footer: '<button class="btn" data-close>取消</button><button class="btn pri" id="hnGo">保存</button>',
  });
  mask.querySelector('#hnGo').onclick = async () => {
    const hn = mask.querySelector('#hnIn').value.trim();
    if (!/^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$/.test(hn)) { toast('主机名不合法', 'bad'); return; }
    let pp = '';
    if (needsPassphraseFor(host)) { pp = await askPassphrase(); if (pp === null) return; }
    try {
      await api(`/hosts/${host.id}/hostname`, { method: 'POST', body: { hostname: hn, passphrase: pp } });
      closeModal();
      toast('主机名已设置为 ' + hn, 'ok');
      loadHostInfo(host.id, false, true, pp);
    } catch (e) { toast(e.message, 'bad'); }
  };
}

async function bootstrapHost(id) {
  const host = S.hosts.find((h) => h.id === id) || await api('/hosts/' + id);
  if (!S.keys.length) S.keys = await api('/keys').catch(() => []);
  const mask = openModal({
    title: '部署基础环境 · ' + host.alias,
    body: `
      <div class="list-row"><div class="grow"><b class="small">容器引擎 + Compose 插件</b>
        <div class="small muted">应用部署必需；Ubuntu 官方 apt 源，幂等，可重复执行</div></div>
        <input type="checkbox" checked disabled title="必装"></div>
      <div class="list-row"><div class="grow"><b class="small">基础工具</b>
        <div class="small muted">git / unzip / zip / curl / wget / rsync / jq / p7zip 等，缺什么装什么</div></div>
        <input type="checkbox" id="bTools" checked></div>
      <div class="list-row"><div class="grow"><b class="small">Caddy 网关</b>
        <div class="small muted">占用 80/443，给需要域名的应用自动申请 HTTPS 证书</div></div>
        <input type="checkbox" id="bCaddy" checked></div>
      <div class="list-row"><div class="grow"><b class="small">UFW 防火墙</b>
        <div class="small muted">放行 SSH(${host.port})、80、443 后启用；云厂商安全组仍需另行放行</div></div>
        <input type="checkbox" id="bFw" checked></div>
      <p class="small muted" style="margin:14px 0 0">需要 root 或免密 sudo；不会改动已有业务。Caddy 依赖容器引擎，会一并安装。</p>`,
    footer: '<button class="btn" data-close>取消</button><button class="btn pri" id="bGo">开始安装</button>',
  });
  mask.querySelector('#bGo').onclick = async () => {
    const opts = {
      docker: true,
      caddy: mask.querySelector('#bCaddy').checked,
      firewall: mask.querySelector('#bFw').checked,
      tools: mask.querySelector('#bTools').checked,
    };
    closeModal();
    let pp = '';
    if (needsPassphraseFor(host)) { pp = await askPassphrase(); if (pp === null) return; }
    try {
      const res = await api(`/hosts/${id}/bootstrap`, { method: 'POST', body: Object.assign({ passphrase: pp }, opts) });
      openTaskTerminal(res.taskId, '安装基础环境', () => route());
    } catch (e) { toast(e.message, 'bad'); }
  };
}

async function installTools(id) {
  const host = S.hosts.find((h) => h.id === id) || await api('/hosts/' + id);
  const ok = await confirmModal('安装基础工具', '在 ' + host.alias + ' 上通过 apt 安装缺失的 git / unzip / zip / curl / wget / rsync / jq / p7zip 等工具。需要 root 或免密 sudo。', '开始安装', false);
  if (!ok) return;
  if (!S.keys.length) S.keys = await api('/keys').catch(() => []);
  let pp = '';
  if (needsPassphraseFor(host)) { pp = await askPassphrase(); if (pp === null) return; }
  try {
    const res = await api(`/hosts/${id}/bootstrap`, { method: 'POST', body: { passphrase: pp, docker: false, caddy: false, firewall: false, tools: true } });
    openTaskTerminal(res.taskId, '安装基础工具', () => loadHostInfo(id, false, true, pp));
  } catch (e) { toast(e.message, 'bad'); }
}

function deployPkg(pkg) {
  if (!S.hosts.length) { toast('先添加主机', 'bad'); return; }
  const host = S.hosts.length === 1 ? S.hosts[0].id : '';
  go(`#/deploy/${pkg}${host ? '?host=' + host : ''}`);
}

async function setDeploymentPort(depId) {
  const v = await askModal('设置访问端口', 'SSH 隧道会转发到主机 127.0.0.1 的这个端口（host 网络容器填服务实际监听端口）。', '如 9119');
  if (v === null) return;
  const port = parseInt(v.trim(), 10);
  if (!port || port < 1 || port > 65535) return toast('端口需在 1–65535 之间', 'err');
  try {
    await api('/deployments/' + depId, { method: 'PATCH', body: JSON.stringify({ port }) });
    toast('已设置端口 ' + port);
    viewAppDetail(depId);
  } catch (e) { toast('设置失败：' + e.message, 'err'); }
}


async function bindDeploymentDomain(depId) {
  let data;
  try { data = await api('/deployments/' + depId); } catch (e) { return toast(e.message, 'err'); }
  const d = data.deployment;
  if (!d.port || d.port < 1) return toast('请先设置访问端口', 'err');
  const host = S.hosts.find((h) => h.id === d.hostId) || await api('/hosts/' + d.hostId).catch(() => null);
  let pp = '';
  if (host && needsPassphraseFor(host)) { pp = await askPassphrase(host); if (pp === null) return; }
  const v = await askModal(d.domain ? '更换域名' : '绑定域名', '域名需已解析到这台主机（A/AAAA 记录），保存后 Caddy 会自动申请 HTTPS 证书。', '如 app.example.com');
  if (v === null) return;
  const domain = v.trim();
  if (!domain) return toast('请填写域名', 'err');
  try {
    await api('/deployments/' + depId, { method: 'PATCH', body: JSON.stringify({ domain, passphrase: pp }) });
    toast('域名已绑定，证书签发可能需要几十秒');
    viewAppDetail(depId);
  } catch (e) { toast('绑定失败：' + e.message, 'err'); }
}


async function syncProjectConfig(id) {
  let pp = '';
  try {
    const data = await api('/deployments/' + id);
    const host = data.deployment ? await api('/hosts/' + data.deployment.hostId).catch(() => null) : null;
    if (needsPassphraseFor(host)) { pp = await askPassphrase(host); if (pp === null) return; }
  } catch (e) { return toast(e.message, 'err'); }
  try {
    const r = await api('/deployments/' + id + '/config/sync', { method: 'POST', body: JSON.stringify({ passphrase: pp }) });
    const dir = r.meta && r.meta.archiveDir ? '：' + r.meta.archiveDir : '';
    toast('配置已同步到本地' + dir);
    viewAppDetail(id);
  } catch (e) { toast('同步失败：' + e.message, 'err'); }
}

async function syncHostProjects(id) {
  let host = S.hosts.find((h) => h.id === id) || null;
  if (!host) host = await api('/hosts/' + id).catch(() => null);
  let pp = '';
  if (host && needsPassphraseFor(host)) { pp = await askPassphrase(host); if (pp === null) return; }
  try {
    const r = await api('/hosts/' + id + '/projects/sync', { method: 'POST', body: JSON.stringify({ passphrase: pp }) });
    toast('同步完成：新增 ' + r.added + '、更新 ' + r.updated + '（共 ' + r.projects + ' 个项目）');
    const cur = location.hash.replace(/^#\//, '');
    if (cur.startsWith('hosts/' + id)) viewHost(id, cur.split('/')[2] || 'overview');
  } catch (e) { toast('同步失败：' + e.message, 'bad'); }
}

async function viewProjectConfig(id) {
  try {
    const m = await api('/deployments/' + id + '/config');
    if (!m.compose) return toast('还没有同步过配置', 'err');
    openModal({
      title: '项目配置 · ' + (m.project || ''),
      body: `<div class="small muted" style="margin-bottom:8px">来源 ${esc(m.configFile || '')}<br>VPS 归档 ${esc(m.archiveDir || '')}</div><pre class="mono small" style="max-height:52vh;overflow:auto;background:#f7f9fc;border:1px solid var(--line);border-radius:8px;padding:12px">${esc(m.compose)}</pre>`,
      footer: '<button class="btn" data-close>关闭</button>',
    });
  } catch (e) { toast(e.message, 'err'); }
}

async function openTunnelApp(depId) {
  const data = await api('/deployments/' + depId);
  const d = data.deployment;
  let host = S.hosts.find((h) => h.id === d.hostId) || null;
  if (!host) host = await api('/hosts/' + d.hostId).catch(() => null);
  let pp = '';
  if (host && needsPassphraseFor(host)) pp = (await askPassphrase(host)) || '';
  toast('正在建立 SSH 隧道…');
  const res = await api('/deployments/' + depId + '/tunnel', { method: 'POST', body: JSON.stringify({ passphrase: pp }) });
  window.open(res.url, '_blank');
  const mins = Math.max(1, Math.round((res.idleSeconds || 1800) / 60));
  toast('隧道已建立：' + res.url + '（空闲 ' + mins + ' 分钟自动关闭）');
}

async function restartDeployment(id) {
  const ok = await confirmModal('重启应用', '对容器执行 docker compose restart，并等待健康检查通过。', '重启', false);
  if (!ok) return;
  let pp = '';
  try {
    const data = await api('/deployments/' + id);
    const host = data.deployment ? await api('/hosts/' + data.deployment.hostId).catch(() => null) : null;
    if (!S.keys.length) S.keys = await api('/keys').catch(() => []);
    if (needsPassphraseFor(host)) { pp = await askPassphrase(); if (pp === null) return; }
  } catch (e) { toast(e.message, 'bad'); return; }
  try {
    const res = await api(`/deployments/${id}/restart`, { method: 'POST', body: { passphrase: pp } });
    openTaskTerminal(res.taskId, '重启应用', () => route());
  } catch (e) { toast(e.message, 'bad'); }
}

async function upgradeDeployment(id) {
  let data, host = null;
  try {
    data = await api('/deployments/' + id);
    host = data.deployment && data.deployment.hostId ? await api('/hosts/' + data.deployment.hostId).catch(() => null) : null;
  } catch (e) { toast(e.message, 'bad'); return; }
  const d = data.deployment;
  const projectKind = d.kind === 'project' || d.kind === 'adopted';
  const cur = (data.package && data.package.image) || '';
  const mask = openModal({
    title: '升级 ' + pt(d.pkgTitle),
    body: projectKind
      ? `<p class="small muted" style="margin-top:0">按 compose 拉取镜像并重建容器；升级前自动保存 compose 快照，可在版本历史里回滚。</p>
        <label>目标镜像（可选）</label><input class="input" id="upImage" placeholder="留空 = 按现有 compose 的镜像 tag 拉取最新" autocomplete="off">
        <div class="small muted" style="margin-top:8px">多镜像项目只能留空；指定镜像会替换 compose 中唯一的 image 行。当前版本 v${esc(d.version || '')}。</div>`
      : `<p class="small muted" style="margin-top:0">替换容器镜像并重建容器。升级前会自动保存 compose 快照，健康检查失败会自动恢复旧版本。</p>
        <label>目标镜像</label><input class="input" id="upImage" placeholder="${esc(cur || '例如 gitea/gitea:1.23.0')}" autocomplete="off">
        <div class="small muted" style="margin-top:8px">当前版本 v${esc(d.version || '')}${cur ? ' · 当前镜像 ' + esc(cur) : ''}；数据库类应用升级后通常无法降级回退。</div>`,
    footer: '<button class="btn" data-close>取消</button><button class="btn pri" id="upGo">开始升级</button>',
  });
  mask.querySelector('#upGo').onclick = async () => {
    const image = mask.querySelector('#upImage').value.trim();
    if (!image && !projectKind) { toast('请填写目标镜像', 'bad'); return; }
    let pp = '';
    if (needsPassphraseFor(host)) { pp = await askPassphrase(host); if (pp === null) return; }
    try {
      const res = await api('/deployments/' + id + '/upgrade', { method: 'POST', body: { image, passphrase: pp } });
      closeModal();
      openTaskTerminal(res.taskId, '升级应用', () => route());
    } catch (e) { toast(e.message, 'bad'); }
  };
}

async function rustDeskInfoDialog(id) {
  let data, host = null;
  try {
    data = await api('/deployments/' + id);
    host = data.deployment && data.deployment.hostId ? await api('/hosts/' + data.deployment.hostId).catch(() => null) : null;
  } catch (e) { toast(e.message, 'bad'); return; }
  let pp = '';
  if (needsPassphraseFor(host)) { pp = await askPassphrase(host); if (pp === null) return; }
  let info;
  try {
    info = await api('/deployments/' + id + '/rustdesk/info', { method: 'POST', body: { passphrase: pp } });
  } catch (e) { toast(e.message, 'bad'); return; }
  const text = `ID 服务器: ${info.host}\n中继服务器: ${info.host}\nKey: ${info.key || ''}`;
  const mask = openModal({
    title: 'RustDesk 客户端连接信息',
    body: `<p class="small muted" style="margin-top:0">在 RustDesk 客户端「设置 → 网络 → ID/中继服务器」中填写；Key 为空说明密钥尚未生成，稍等几秒重试。</p>
      <div style="display:grid;grid-template-columns:110px 1fr;gap:10px;align-items:center">
        <div class="small muted">ID 服务器</div><div class="mono">${esc(info.host)}</div>
        <div class="small muted">中继服务器</div><div class="mono">${esc(info.host)}</div>
        <div class="small muted">Key</div><div class="mono" style="word-break:break-all">${esc(info.key || '（尚未生成）')}</div>
      </div>`,
    footer: '<button class="btn" data-close>关闭</button><button class="btn pri" id="rsCopy">复制全部</button>',
  });
  mask.querySelector('#rsCopy').onclick = async () => {
    await copyText(text);
    toast('已复制中继信息');
  };
}

// depParamsDialog 查看部署时保存的应用参数（含自动生成的密码/密钥）。
async function depParamsDialog(id) {
  let data;
  try { data = await api('/deployments/' + id + '/params'); } catch (e) { toast(e.message, 'bad'); return; }
  const rows = (data.params || []).map((p) => `<tr>
      <td>${esc(pt(p.label || p.key))}<div class="small muted mono">${esc(p.key)}</div></td>
      <td class="mono small" style="word-break:break-all">${esc(p.value)} <span class="copy" data-copy="${esc(p.value)}">复制</span></td>
    </tr>`).join('');
  const emptyMsg = data.project
    ? '该应用是 Compose 项目记录（由 project.json 同步），OpsBox 没有保存它的部署参数。'
    : '该应用没有保存可显示的参数';
  openModal({
    title: '部署参数',
    wide: true,
    body: rows
      ? `<div class="small muted" style="margin-bottom:10px">以下为部署时保存的参数，包含自动生成的密码/密钥，请妥善保管。</div>
         <div class="table-wrap"><table><thead><tr><th>参数</th><th>值</th></tr></thead><tbody>${rows}</tbody></table></div>`
      : `<div class="empty">${esc(emptyMsg)}</div>`,
    footer: `<button class="btn" data-close>关闭</button>`,
  });
}

async function vpnConfigDialog(id) {
  let cfg;
  try { cfg = await api('/deployments/' + id + '/vpn/config', { method: 'POST', body: {} }); }
  catch (e) { toast(e.message, 'bad'); return; }
  const users = cfg.users || [];
  const text = [
    '服务器: ' + cfg.server,
    '预共享密钥: ' + cfg.psk,
    ...users.map((u) => `用户名: ${u.username}  密码: ${u.password}`),
  ].join('\n');
  const mask = openModal({
    title: 'L2TP/IPsec 连接配置',
    body: `<p class="small muted" style="margin-top:0">手机/电脑新建 L2TP/IPsec VPN：服务器填下面的 IP，预共享密钥填 PSK，用户名密码选下面任一账号；加密方式用默认（MSCHAPv2）即可。</p>
      <div style="display:grid;grid-template-columns:120px 1fr;gap:10px;align-items:center">
        <div class="small muted">服务器</div><div class="mono">${esc(cfg.server)}</div>
        <div class="small muted">预共享密钥（PSK）</div><div class="mono" style="word-break:break-all">${esc(cfg.psk || '')}</div>
        <div class="small muted">网段 / 地址池</div><div class="mono small">${esc(cfg.net || '')} <span class="muted">· ${esc(cfg.pool || '')}</span></div>
      </div>
      <div class="hr"></div>
      <div class="small muted" style="margin-bottom:8px">拨号账号</div>
      <div class="table-wrap"><table><thead><tr><th>用户名</th><th>密码</th></tr></thead>
        <tbody>${users.map((u) => `<tr><td class="mono">${esc(u.username)}</td><td class="mono">${esc(u.password)}</td></tr>`).join('')}</tbody></table></div>
      <div class="hint small muted" style="margin-top:10px">IKEv2 客户端同样可使用上面的用户名/密码（服务器填同一 IP）；L2TP 需要放行 UDP 500/4500 与 TCP/UDP 1701。</div>`,
    footer: '<button class="btn" data-close>关闭</button><button class="btn pri" id="vpnCopyCfg">复制配置</button>',
  });
  mask.querySelector('#vpnCopyCfg').onclick = async () => {
    await copyText(text);
    toast('连接配置已复制');
  };
}

async function vpnUsersDialog(id) {
  let data, dep, host = null;
  try {
    data = await api('/deployments/' + id);
    dep = data.deployment;
    host = dep && dep.hostId ? await api('/hosts/' + dep.hostId).catch(() => null) : null;
  } catch (e) { toast(e.message, 'bad'); return; }
  if (!dep || dep.pkg !== 'l2tp') return;
  let users;
  try { users = (await api('/deployments/' + id + '/vpn/users')).users || []; }
  catch (e) { toast(e.message, 'bad'); return; }
  const rowHtml = (u) => `<div class="vpn-user-row" style="display:flex;gap:8px;margin-bottom:8px;align-items:center">
      <input class="input" data-vu-user placeholder="用户名" value="${esc(u.username || '')}" autocomplete="off">
      <input class="input" data-vu-pass type="password" placeholder="密码（留空保持不变）" autocomplete="new-password">
      <button class="btn sm" data-vu-del title="移除">✕</button>
    </div>`;
  const mask = openModal({
    title: 'VPN 用户',
    body: `<p class="small muted" style="margin-top:0">修改保存后会自动重建 L2TP 容器使配置生效；已有用户的密码留空表示保持不变。</p>
      <div id="vpnRows">${users.map(rowHtml).join('')}</div>
      <button class="btn sm" id="vpnAdd">＋ 添加用户</button>
      <div class="hint small muted" style="margin-top:8px">用户名：字母/数字/下划线/点/短横线；密码 6-64 位，不能含空格、引号、反斜杠。</div>`,
    footer: '<button class="btn" data-close>取消</button><button class="btn pri" id="vpnSave">保存</button>',
  });
  const rows = mask.querySelector('#vpnRows');
  mask.querySelector('#vpnAdd').onclick = () => { rows.insertAdjacentHTML('beforeend', rowHtml({})); };
  rows.addEventListener('click', (ev) => {
    const btn = ev.target.closest('[data-vu-del]');
    if (btn) btn.closest('.vpn-user-row').remove();
  });
  mask.querySelector('#vpnSave').onclick = async () => {
    const list = [];
    rows.querySelectorAll('.vpn-user-row').forEach((row) => {
      const username = row.querySelector('[data-vu-user]').value.trim();
      const password = row.querySelector('[data-vu-pass]').value;
      if (username || password) list.push({ username, password });
    });
    if (!list.length) { toast('至少需要一个 VPN 用户', 'bad'); return; }
    let pp = '';
    if (needsPassphraseFor(host)) {
      pp = await askPassphrase(host.alias + ' 的私钥密码');
      if (pp === null) return;
    }
    const btn = mask.querySelector('#vpnSave');
    btn.disabled = true; btn.textContent = '保存中…';
    try {
      await api('/deployments/' + id + '/vpn/users', { method: 'PUT', body: { users: list, passphrase: pp } });
      closeModal();
      toast('VPN 用户已更新');
    } catch (e) {
      toast(e.message, 'bad');
      btn.disabled = false; btn.textContent = '保存';
    }
  };
}


async function svnUsersDialog(id) {
  let data, dep, host = null;
  try {
    data = await api('/deployments/' + id);
    dep = data.deployment;
    host = dep && dep.hostId ? await api('/hosts/' + dep.hostId).catch(() => null) : null;
  } catch (e) { toast(e.message, 'bad'); return; }
  if (!dep || dep.pkg !== 'svn') return;
  let pp = '';
  if (needsPassphraseFor(host)) {
    pp = await askPassphrase(host.alias + ' 的私钥密码');
    if (pp === null) return;
  }
  const q = (repo) => '/deployments/' + id + '/svn?repo=' + encodeURIComponent(repo || '') + (pp ? '&passphrase=' + encodeURIComponent(pp) : '');
  const state = { repos: [], repo: 'repo', users: [], loaded: false };
  const rowHtml = (u) => `<div class="vpn-user-row" style="display:flex;gap:8px;margin-bottom:8px;align-items:center">
      <input class="input" data-su-user placeholder="用户名" value="${esc(u.username || '')}" autocomplete="off">
      <input class="input" data-su-pass type="password" placeholder="密码（留空保持不变）" autocomplete="new-password">
      <button class="btn sm" data-su-del title="移除">✕</button>
    </div>`;
  const mask = openModal({
    title: 'SVN 用户',
    body: `<div id="svnBody"><div class="small muted">加载中…</div></div>`,
    footer: '<button class="btn" data-close>关闭</button><button class="btn pri" id="svnSave">保存</button>',
    wide: true,
  });
  function render() {
    const body = mask.querySelector('#svnBody');
    if (!body) return;
    const repoOpts = state.repos.length ? state.repos.slice() : ['repo'];
    if (!repoOpts.includes(state.repo)) repoOpts.push(state.repo);
    body.innerHTML = `<div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap;margin-bottom:10px">
        <span class="small muted">仓库</span>
        <select class="input" id="svnRepo" style="max-width:220px">${repoOpts.map((r) => `<option value="${esc(r)}" ${r === state.repo ? 'selected' : ''}>${esc(r)}</option>`).join('')}</select>
        <button class="btn sm" id="svnNewRepo">＋ 新建仓库</button>
        <button class="btn sm" id="svnDelRepo">删除仓库</button>
      </div>
      <div id="svnRows">${state.users.map(rowHtml).join('')}</div>
      <button class="btn sm" id="svnAdd">＋ 添加用户</button>
      <div class="hint small muted" style="margin-top:8px"><span>访问地址：</span><code>http://${esc(host && host.ip ? host.ip : '服务器IP')}:${esc(String(dep.port || '8080'))}/repos/${esc(state.repo)}/</code> <span>保存后立即生效；用户为全局账号，对所有仓库生效。</span></div>`;
    mask.querySelector('#svnRepo').onchange = (ev) => load(ev.target.value);
    mask.querySelector('#svnAdd').onclick = () => mask.querySelector('#svnRows').insertAdjacentHTML('beforeend', rowHtml({}));
    mask.querySelector('#svnRows').addEventListener('click', (ev) => {
      const b = ev.target.closest('[data-su-del]');
      if (b) b.closest('.vpn-user-row').remove();
    });
    mask.querySelector('#svnNewRepo').onclick = async () => {
      const name = await askModal({ title: '新建仓库', label: '仓库名', placeholder: '例如 project', okText: '创建' });
      if (!name || !name.trim()) return;
      try {
        await api('/deployments/' + id + '/svn/repos', { method: 'POST', body: { name: name.trim(), passphrase: pp } });
        toast('仓库已创建');
        await load(name.trim());
      } catch (e) { toast(e.message, 'bad'); }
    };
    mask.querySelector('#svnDelRepo').onclick = async () => {
      const repo = state.repo;
      const ok = await confirmModal('删除仓库', `确定删除仓库 ${repo}？仓库内所有版本历史都会永久删除。`, '删除', true);
      if (!ok) return;
      try {
        await api('/deployments/' + id + '/svn/repos?name=' + encodeURIComponent(repo) + '&passphrase=' + encodeURIComponent(pp), { method: 'DELETE' });
        toast('仓库已删除');
        await load('repo');
      } catch (e) { toast(e.message, 'bad'); }
    };
  }
  async function load(repo) {
    try {
      const res = await api(q(repo));
      state.repos = res.repos || [];
      state.repo = res.repo || 'repo';
      state.users = res.users || [];
      state.loaded = true;
      render();
    } catch (e) {
      const body = mask.querySelector('#svnBody');
      if (body) body.innerHTML = `<div class="empty">${esc(e.message)}</div>`;
    }
  }
  mask.querySelector('#svnSave').onclick = async () => {
    if (!state.loaded) return;
    const rowsEl = mask.querySelector('#svnRows');
    const list = [];
    rowsEl.querySelectorAll('.vpn-user-row').forEach((row) => {
      const username = row.querySelector('[data-su-user]').value.trim();
      const password = row.querySelector('[data-su-pass]').value;
      if (username || password) list.push({ username, password });
    });
    if (!list.length) { toast('至少需要一个 SVN 用户', 'bad'); return; }
    let p2 = pp;
    if (needsPassphraseFor(host)) {
      p2 = await askPassphrase(host.alias + ' 的私钥密码');
      if (p2 === null) return;
    }
    const btn = mask.querySelector('#svnSave');
    btn.disabled = true; btn.textContent = '保存中…';
    try {
      await api('/deployments/' + id + '/svn/users', { method: 'PUT', body: { repo: state.repo, users: list, passphrase: p2 } });
      toast('SVN 用户已更新');
      pp = p2;
      await load(state.repo);
    } catch (e) { toast(e.message, 'bad'); }
    btn.disabled = false; btn.textContent = '保存';
  };
  load('repo');
}

async function deploymentVersions(id) {
  let list = [], d = null;
  try {
    list = await api('/deployments/' + id + '/versions');
    d = (await api('/deployments/' + id)).deployment;
  } catch (e) { toast(e.message, 'bad'); return; }
  const rows = list.length ? list.map((v) => `<div class="list-row"><div class="grow"><b class="small mono">${esc(v.image || '未知镜像')}</b>
      <div class="small muted">${esc(new Date(v.createdAt * 1000).toLocaleString())} · v${esc(v.version || '')} · ${esc(v.note || '')}</div></div>
      <button class="btn sm" data-ver="${esc(v.id)}">回滚</button></div>`).join('') : '<div class="empty">还没有快照，升级一次后会自动生成。</div>';
  const mask = openModal({
    title: '版本历史',
    body: `<div class="small muted" style="margin-bottom:10px">回滚只恢复镜像与 compose 配置，不会回滚数据；数据库已迁移过的应用可能无法回退。</div>${rows}`,
    footer: '<button class="btn" data-close>关闭</button>',
  });
  mask.querySelectorAll('[data-ver]').forEach((btn) => {
    btn.onclick = async () => {
      const ok = await confirmModal('回滚版本', '将恢复该快照的镜像与 compose 并重建容器。数据不会回滚，可能因数据库版本不兼容而失败。', '回滚', true);
      if (!ok) return;
      let pp = '';
      try {
        const host = d && d.hostId ? await api('/hosts/' + d.hostId).catch(() => null) : null;
        if (needsPassphraseFor(host)) { pp = await askPassphrase(host); if (pp === null) return; }
        const res = await api('/deployments/' + id + '/rollback', { method: 'POST', body: { versionId: btn.dataset.ver, passphrase: pp } });
        closeModal();
        openTaskTerminal(res.taskId, '回滚应用', () => route());
      } catch (e) { toast(e.message, 'bad'); }
    };
  });
}

async function containerLogs(pkg) {
  if (!S.hosts.length) return;
  // 通过任务接口取容器日志：这里直接创建一个轻量任务不方便，改为跳到最近任务
  toast('容器日志请用「容器管理」里的日志按钮查看');
}

async function editKey(id) {
  const k = S.keys.find((x) => x.id === id);
  const mask = openModal({
    title: '私钥备注', body: `<label>备注</label><input id="kRemark" value="${esc(k.remark || '')}" placeholder="如：生产环境主密钥">`,
    footer: '<button class="btn" data-close>取消</button><button class="btn pri" id="kSave">保存</button>',
  });
  $('#kSave').onclick = async () => {
    try { await api('/keys/' + id, { method: 'PATCH', body: { remark: $('#kRemark').value } }); closeModal(); toast('已保存', 'ok'); route(); }
    catch (e) { toast(e.message, 'bad'); }
  };
}


async function clearKeys() {
  const ok = await confirmModal({ title: '清除私钥记录', message: '将从本地数据库删除全部私钥记录（不会删除磁盘上的私钥文件）。引用这些私钥的主机需要重新选择私钥。', danger: true, okText: '清除' });
  if (!ok) return;
  try {
    const res = await api('/keys', { method: 'DELETE' });
    toast(`已清除 ${res.deleted || 0} 条记录`, 'ok');
    route();
  } catch (e) { toast(e.message, 'bad'); }
}

async function scanKeys() {
  const raw = $('#scanDirs') ? $('#scanDirs').value.trim() : '';
  const dirs = raw.split(/[,，]/).map((s) => s.trim()).filter(Boolean);
  try {
    const res = await api('/keys/scan', { method: 'POST', body: { dirs } });
    S.settings.scan_dirs = dirs.join(',');
    const errs = res.errors || [];
    toast(`扫描完成：${(res.keys || []).length} 把私钥` + (errs.length ? `，${errs.length} 个错误` : ''), errs.length ? 'bad' : 'ok');
    if (errs.length) console.warn('扫描错误', errs);
    route();
  } catch (e) { toast(e.message, 'bad'); }
}

async function saveSettings() {
  const body = { caddy_email: $('#sEmail').value.trim(), scan_dirs: $('#sDirs').value.trim(), ssh_proxy: $('#sProxy').value.trim(), caddy_image: $('#sCaddyImage') ? $('#sCaddyImage').value.trim() : '' };
  try { await api('/settings', { method: 'PUT', body }); toast('已保存', 'ok'); route(); }
  catch (e) { toast(e.message, 'bad'); }
}

/* ============ 事件委托 ============ */
async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    try {
      const ta = document.createElement('textarea');
      ta.value = text;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      const ok = document.execCommand('copy');
      ta.remove();
      return ok;
    } catch { return false; }
  }
}

document.addEventListener('click', async (e) => {
  const copyEl = e.target.closest('[data-copy]');
  if (copyEl) {
    const val = copyEl.dataset.copy;
    const ok = await copyText(val);
    toast(ok ? '已复制 ' + val : '复制失败，请手动选择', ok ? 'ok' : 'bad');
    return;
  }
  const el = e.target.closest('[data-act]');
  if (!el) return;
  const act = el.dataset.act;
  const id = el.dataset.id;
  try {
    switch (act) {
      case 'copyToken':
        await copyText(S.token);
        toast('令牌已复制', 'ok');
        return;
      case 'rotateToken': {
        const ok = await confirmModal('轮换访问令牌', '轮换后旧令牌立即失效，所有已打开的页面都需要用新链接重新进入。确定继续？', '轮换', true);
        if (!ok) return;
        const res = await api('/token/rotate', { method: 'POST' });
        S.token = res.token;
        sessionStorage.setItem('opsbox_token', res.token);
        try { history.replaceState(null, '', location.pathname + '?token=' + encodeURIComponent(res.token) + (location.hash || '')); } catch (e) {}
        await viewSettings();
        toast('已轮换，新令牌已写入地址栏', 'ok');
        return;
      }
      case 'importHosts': {
        const inp = document.createElement('input');
        inp.type = 'file';
        inp.accept = '.json,application/json';
        inp.onchange = async () => {
          const f = inp.files[0];
          if (!f) return;
          try {
            const text = await f.text();
            const parsed = JSON.parse(text);
            const res = await api('/hosts/import', { method: 'POST', body: parsed });
            toast(`已导入 ${res.imported} 台，跳过 ${res.skipped} 台`, res.skipped ? 'warn' : 'good');
            if (res.warnings && res.warnings.length) {
              openModal({
                title: '导入结果',
                wide: true,
                body: `<div class="small">${res.warnings.map((w) => `<div style="margin:4px 0">• ${esc(w)}</div>`).join('')}</div>`,
                footer: '<button class="btn" data-close>知道了</button>',
              });
            }
            go('#/hosts');
          } catch (e) { toast('导入失败：' + e.message, 'bad'); }
        };
        inp.click();
        return;
      }
      case 'exportHosts': {
        const m = openModal({
          title: '导出主机',
          body: `<p class="small muted" style="margin-top:0">选择要导出的主机，用于备份或迁移到另一台 OpsBox。</p>
            <div style="border:1px solid var(--line);border-radius:10px;max-height:260px;overflow:auto;margin:8px 0">
              <label style="display:flex;gap:8px;align-items:center;padding:8px 12px;border-bottom:1px solid var(--line);position:sticky;top:0;background:#fff;z-index:1">
                <input type="checkbox" id="expAll" checked> <b>全选</b>
                <span class="muted small" id="expCount" style="margin-left:auto"></span>
              </label>
              ${S.hosts.map((h) => `<label style="display:flex;gap:8px;align-items:center;padding:8px 12px;border-bottom:1px solid var(--line)">
                <input type="checkbox" class="exp-host" value="${h.id}" checked>
                <span>${esc(h.alias)}</span><span class="muted small" style="margin-left:auto">${esc(h.ip)}:${h.port}</span>
              </label>`).join('') || '<div class="muted small" style="padding:12px">没有可导出的主机</div>'}
            </div>
            <label style="display:flex;gap:8px;align-items:center;margin:10px 0"><input type="checkbox" id="expSecrets"> 包含明文密码（不推荐）</label>
            <p class="small muted" style="margin-bottom:0">开启后 JSON 中会写入密码明文，请只在可信环境下使用；私钥本身不会导出，只带指纹。</p>`,
          footer: '<button class="btn" data-close>取消</button><button class="btn pri" id="expGo">导出 JSON</button>',
        });
        const syncCount = () => {
          const all = [...m.querySelectorAll('.exp-host')];
          const sel = all.filter((x) => x.checked).length;
          m.querySelector('#expAll').checked = sel === all.length && all.length > 0;
          m.querySelector('#expCount').textContent = sel === all.length ? `已选 ${sel} 台` : `已选 ${sel} / ${all.length} 台`;
        };
        m.querySelector('#expAll').onchange = (e) => {
          m.querySelectorAll('.exp-host').forEach((x) => { x.checked = e.target.checked; });
          syncCount();
        };
        m.querySelectorAll('.exp-host').forEach((x) => { x.onchange = syncCount; });
        syncCount();
        m.querySelector('#expGo').onclick = async () => {
          const sec = m.querySelector('#expSecrets').checked;
          const ids = [...m.querySelectorAll('.exp-host:checked')].map((x) => x.value);
          if (!ids.length) { toast('请至少选择一台主机', 'warn'); return; }
          try {
            const res = await fetch('/api/hosts/export?secrets=' + (sec ? '1' : '0') + '&ids=' + encodeURIComponent(ids.join(',')), { headers: { 'X-OpsBox-Token': S.token } });
            if (!res.ok) throw new Error('HTTP ' + res.status);
            const blob = await res.blob();
            const a = document.createElement('a');
            a.href = URL.createObjectURL(blob);
            a.download = 'opsbox-hosts-' + Date.now() + '.json';
            a.click();
            setTimeout(() => URL.revokeObjectURL(a.href), 5000);
            closeModal();
            toast('已导出主机列表');
          } catch (e) { toast('导出失败：' + e.message, 'bad'); }
        };
        return;
      }
      case 'importDeployments': {
        const inp = document.createElement('input');
        inp.type = 'file';
        inp.accept = '.json,application/json';
        inp.onchange = async () => {
          const f = inp.files[0];
          if (!f) return;
          try {
            const text = await f.text();
            const parsed = JSON.parse(text);
            const res = await api('/deployments/import', { method: 'POST', body: parsed });
            toast(`已导入 ${res.imported} 条，跳过 ${res.skipped} 条`, res.skipped ? 'warn' : 'good');
            if (res.warnings && res.warnings.length) {
              openModal({
                title: '导入结果',
                wide: true,
                body: `<div class="small">${res.warnings.map((w) => `<div style="margin:4px 0">• ${esc(w)}</div>`).join('')}</div>`,
                footer: '<button class="btn" data-close>知道了</button>',
              });
            }
            S.appsTab = 'deployed';
            viewApps();
          } catch (e) { toast('导入失败：' + e.message, 'bad'); }
        };
        inp.click();
        return;
      }
      case 'exportDeployments': {
        const deps = S.deployments || [];
        if (!deps.length) { toast('还没有可导出的部署记录', 'warn'); return; }
        const m = openModal({
          title: '导出已部署应用配置',
          wide: true,
          body: `<p class="small muted" style="margin-top:0">选择要导出的应用配置，用于备份或迁移到另一台 OpsBox。导入后需要服务器上存在对应的应用目录/容器，OpsBox 只恢复记录与配置，不会自动在服务器上创建容器。</p>
            <div style="border:1px solid var(--line);border-radius:10px;max-height:280px;overflow:auto;margin:8px 0">
              <label style="display:flex;gap:8px;align-items:center;padding:8px 12px;border-bottom:1px solid var(--line);position:sticky;top:0;background:#fff;z-index:1">
                <input type="checkbox" id="expDepAll" checked> <b>全选</b>
                <span class="muted small" id="expDepCount" style="margin-left:auto"></span>
              </label>
              ${deps.map((d) => {
                const h = (S.hosts || []).find((x) => x.id === d.hostId);
                return `<label style="display:flex;gap:8px;align-items:center;padding:8px 12px;border-bottom:1px solid var(--line)">
                  <input type="checkbox" class="exp-dep" value="${d.id}" checked>
                  <span>${esc(pt(d.pkgTitle))}</span>
                  <span class="muted small" style="margin-left:auto">${esc(h ? h.alias : '—')} · ${esc(d.domain || '无域名')} · ${esc(d.kind || 'native')}</span>
                </label>`;
              }).join('')}
            </div>
            <label style="display:flex;gap:8px;align-items:center;margin:10px 0"><input type="checkbox" id="expDepSecrets" checked> 包含密钥/密码等敏感配置（完整迁移需要）</label>
            <p class="small muted" style="margin-bottom:0">开启后 JSON 中会写入部署参数明文（含自动生成的密码、数据库口令）以及项目/接管应用的 compose 配置；不开启时这些记录无法完整恢复。</p>`,
          footer: '<button class="btn" data-close>取消</button><button class="btn pri" id="expDepGo">导出 JSON</button>',
        });
        const syncDepCount = () => {
          const all = [...m.querySelectorAll('.exp-dep')];
          const sel = all.filter((x) => x.checked).length;
          m.querySelector('#expDepAll').checked = sel === all.length && all.length > 0;
          m.querySelector('#expDepCount').textContent = sel === all.length ? `已选 ${sel} 条` : `已选 ${sel} / ${all.length} 条`;
        };
        m.querySelector('#expDepAll').onchange = (e) => {
          m.querySelectorAll('.exp-dep').forEach((x) => { x.checked = e.target.checked; });
          syncDepCount();
        };
        m.querySelectorAll('.exp-dep').forEach((x) => { x.onchange = syncDepCount; });
        syncDepCount();
        m.querySelector('#expDepGo').onclick = async () => {
          const sec = m.querySelector('#expDepSecrets').checked;
          const ids = [...m.querySelectorAll('.exp-dep:checked')].map((x) => x.value);
          if (!ids.length) { toast('请至少选择一条部署记录', 'warn'); return; }
          try {
            const res = await fetch('/api/deployments/export?secrets=' + (sec ? '1' : '0') + '&ids=' + encodeURIComponent(ids.join(',')), { headers: { 'X-OpsBox-Token': S.token } });
            if (!res.ok) throw new Error('HTTP ' + res.status);
            const blob = await res.blob();
            const a = document.createElement('a');
            a.href = URL.createObjectURL(blob);
            a.download = 'opsbox-apps-' + Date.now() + '.json';
            a.click();
            setTimeout(() => URL.revokeObjectURL(a.href), 5000);
            closeModal();
            toast('已导出已部署应用配置');
          } catch (e) { toast('导出失败：' + e.message, 'bad'); }
        };
        return;
      }
      case 'addHost': return addHostDialog(null);
      case 'showFirewall': await openFirewall(id); return;
      case 'showDocker': await openDocker(id); return;
      case 'showDisks': await openDisks(id); return;
      case 'showSites': await openSites(id); return;
      case 'showFiles': await openFiles(id); return;
      case 'refreshSites': return viewSites();
      case 'siteOpen': await openSites(id); return;
      case 'siteCheck': return checkSiteGlobal(id, el.dataset.domain);
      case 'editTz': await editTimezone(id); return;
      case 'editHostname': await editHostname(id); return;
      case 'refreshHosts': toast('正在刷新主机列表…'); await viewHosts(); toast('已刷新', 'ok'); return;
      case 'shellRun': return runShell();
      case 'cronRefresh': return loadCron(S.cronHost);
      case 'cronAdd': return openCronAdd();
      case 'cronToggle': return cronAction('toggle', id);
      case 'cronDel':
        if (!(await confirmModal('删除这条计划任务？', '删除后无法恢复。'))) return;
        return cronAction('delete', id);
      case 'shellMax': return toggleShellMax();
      case 'termFont': return applyTermFont(parseInt(e.target.dataset.delta || '0', 10));
      case 'shellClear': { const t = S.curShell && S.curShell.term; if (t) { t.clear(); t.focus(); } return; }
      case 'termOpen': { const id = e.target.dataset.id; go('#/hosts/' + id + '/shell'); return; }
      case 'termKill': {
        const id = e.target.dataset.id;
        disconnectShell(id);
        toast('终端已断开', 'ok');
        if ((location.hash || '').indexOf('#/terminals') === 0) viewTerminals();
        return;
      }
      case 'termKillAll': {
        Object.keys(S.shells || {}).forEach((id) => disconnectShell(id));
        toast('已断开全部终端', 'ok');
        if ((location.hash || '').indexOf('#/terminals') === 0) viewTerminals();
        return;
      }
      case 'shellClose': {
        const st = S.curShell;
        if (!st) return;
        const hid = st.hostId;
        closeTerm(hid);
        const main = $('#hostMain');
        if (main) {
          main.innerHTML = `<div class="card shell-card" style="padding:34px;text-align:center">
            <div style="font-size:15px;font-weight:600">终端已断开</div>
            <div class="muted" style="margin:6px 0 16px">${esc(hid)} 的 SSH 会话已关闭</div>
            <button class="btn primary" data-act="shellReconnect" data-id="${esc(hid)}">重新连接</button>
          </div>`;
        }
        return;
      }
      case 'shellReconnect': {
        const id = e.target.dataset.id;
        const host = (S.hosts || []).find((h) => h.id === id);
        if (!host) { toast('主机不存在，请刷新后重试', 'bad'); return; }
        const main = $('#hostMain');
        if (main) viewHostShell(host, main);
        return;
      }
      case 'shellCopy': {
        const t0 = S.curShell && S.curShell.term;
        const txt = t0 && t0.hasSelection() ? t0.getSelection() : '';
        if (!txt) { toast('先在终端里选中文本再复制', 'bad'); return; }
        copyText(txt).then(() => toast('已复制选中内容', 'ok')).catch(() => toast('复制失败', 'bad'));
        return;
      }
      case 'refreshHost': toast('正在刷新…'); await viewHost(id); return;
      case 'editHost': return addHostDialog(S.hosts.find((h) => h.id === id));
      case 'rebootHost': return rebootHost(id);
      case 'retrust': return retrustHost(id);
      case 'refreshRegion': return refreshHostRegion(id);
      case 'openHost': return go('#/hosts/' + id);
      case 'appsTab': S.appsTab = el.dataset.tab; return viewApps();
      case 'pkgViewMode': S.pkgView = el.dataset.mode === 'list' ? 'list' : 'grid'; try { localStorage.setItem('opsbox.pkgView', S.pkgView); } catch (e) {} return viewApps();
      case 'adoptService': return adoptDialog();
      case 'adoptProjectPick': return adoptProjectPrompt(e.target.closest('[data-act]'));
      case 'openApp': return go('#/apps/' + id);
      case 'openHost': return go('#/hosts/' + id);
      case 'openTask': return go('#/tasks/' + id);
      case 'deployPkg': return deployPkg(el.dataset.pkg);
      case 'editPkg': return openPkgEditor(el.dataset.pkg);
      case 'exportPkg': return exportPackage(el.dataset.pkg);
      case 'delPkg': return deletePackage(el.dataset.pkg);
      case 'importPkg': return importPackage();
      case 'delDep': return removeDeploymentRecord(id);
      case 'rmDep': return removeDeploymentRecord(id);
      case 'clearDeps': return clearDeploymentRecords();
      case 'testHost': return testHostDialog(id);
      case 'hostInfo': return loadHostInfo(id, true);
      case 'bootstrap': return bootstrapHost(id);
      case 'installTools': return installTools(id);
      case 'upgradeDep': return upgradeDeployment(id);
      case 'rsInfo': return rustDeskInfoDialog(id);
      case 'vpnUsers': return vpnUsersDialog(id);
      case 'svnUsers': return svnUsersDialog(id);
      case 'vpnConfig': return vpnConfigDialog(id);
      case 'depVersions': return deploymentVersions(id);
      case 'depParams': return depParamsDialog(id);
      case 'restartDep': return restartDeployment(id);
      case 'openTunnel': return openTunnelApp(id);
      case 'setDepPort': return setDeploymentPort(id);
      case 'bindDomain': return bindDeploymentDomain(id);
      case 'syncProjectConfig': return syncProjectConfig(id);
      case 'syncHostProjects': return syncHostProjects(id);
      case 'viewProjectConfig': return viewProjectConfig(id);
      case 'depTasks': return go('#/tasks');
      case 'containerLogs': return containerLogs(el.dataset.pkg);
      case 'editKey': return editKey(id);
      case 'scanKeys': return scanKeys();
      case 'clearKeys': return clearKeys();
      case 'saveSettings': return saveSettings();
      case 'qcAdd': return openQuickCmdForm(null);
      case 'qcEdit': return openQuickCmdForm((S.shellCommands || [])[Number(el.dataset.i)]);
      case 'qcDel': return deleteQuickCmd(Number(el.dataset.i));
      case 'deployHint': return go('#/apps');
      case 'delHost': {
        const ok = await confirmModal('删除主机', '仅删除本地记录，不会动 VPS 上的任何东西。', '删除', true);
        if (!ok) return;
        await api('/hosts/' + id, { method: 'DELETE' });
        S.hosts = S.hosts.filter((x) => x.id !== id);
        toast('已删除', 'ok');
        const h = location.hash;
        if (!h || h === '#/' || h === '#/hosts') { await viewHosts(); updateSideStats(); }
        else go('#/hosts');
        return;
      }
    }
  } catch (err) {
    toast(err.message || String(err), 'bad');
  }
});

document.addEventListener('keydown', (e) => { if (e.key === 'Escape') closeModal(); });
document.addEventListener('submit', (e) => e.preventDefault());
window.addEventListener('hashchange', () => route().catch((err) => toast(err.message, 'bad')));

/* ============ 启动 ============ */
function showGate() {
  $('#gate').hidden = false;
  $('#gateToken').focus();
}
async function enterApp(token) {
  token = String(token || '').trim();
  const m = token.match(/[?&]token=([^&\s]+)/);
  if (m) token = decodeURIComponent(m[1]);
  if (!token) { toast('请输入 token', 'bad'); return; }
  S.token = token;
  sessionStorage.setItem('opsbox_token', token);
  try { history.replaceState(null, '', location.pathname + location.hash); } catch (e) {}
  $('#gate').hidden = true;
  try {
    const h = await api('/healthz');
    S.version = h.version || '';
    $('#ver').textContent = (h.version || '').replace(/^v/, '').split('-')[0] || '';
    S.deployments = await api('/deployments').catch(() => []);
    await route();
  } catch (e) { toast(e.message, 'bad'); showGate(); }
}
async function updateSideStats() {
  try {
    if (!S.hosts.length) S.hosts = await api('/hosts').catch(() => []);
    const deps = S.deployments.length ? S.deployments : await api('/deployments').catch(() => []);
    $('#hostCount').textContent = S.hosts.length;
    $('#appCount').textContent = deps.length;
  } catch (e) {}
}

(function boot() {
  $('#gateEnter').onclick = () => enterApp($('#gateToken').value);
  $('#gateToken').addEventListener('keydown', (e) => { if (e.key === 'Enter') $('#gateEnter').click(); });
  const q = new URLSearchParams(location.search).get('token');
  const saved = q || sessionStorage.getItem('opsbox_token') || '';
  if (!saved) { showGate(); return; }
  enterApp(saved);
})();

/* ============ FTP 用户管理 ============ */
async function viewHostFTPUsers(host, main, dep) {
  if (!dep) { main.innerHTML = '<div class="card"><div class="card-body muted small">这台主机还没有部署 FTP 服务</div></div>'; return; }
  let users = [];
  try { users = (await api('/deployments/' + dep.id + '/ftp/users')).users || []; }
  catch (e) { main.innerHTML = '<div class="card"><div class="card-body"><span class="badge bad">读取失败</span> ' + esc(e.message) + '</div></div>'; return; }
  const rows = users.map((u) => '<tr><td class="mono">' + esc(u.username) + '</td><td class="mono small">' + esc(u.folder) + '</td><td class="r"><button class="btn sm" data-ftpuser-edit="' + esc(u.username) + '">修改</button> <button class="btn sm danger" data-ftpuser-del="' + esc(u.username) + '">删除</button></td></tr>').join('');
  main.innerHTML = '<div class="card"><div class="card-head"><h3>FTP 用户</h3><span class="hint">' + esc(pt(dep.pkgTitle)) + ' · 端口 ' + dep.port + '</span></div>' +
    '<div class="card-body">' +
      '<div class="small muted" style="margin-bottom:12px">保存后会重建容器，FTP 连接会短暂中断；用户目录必须在 /ftp/ 下才会持久化，删除用户不会删除其文件。</div>' +
      '<div class="table-wrap"><table class="table"><thead><tr><th>用户名</th><th>用户目录</th><th></th></tr></thead><tbody>' + (rows || '<tr><td colspan="3" class="muted">还没有用户</td></tr>') + '</tbody></table></div>' +
      '<div style="margin-top:12px"><button class="btn pri" data-ftpuser-add>添加用户</button></div>' +
    '</div></div>';
  const refresh = () => viewHostFTPUsers(host, main, dep);
  main.querySelector('[data-ftpuser-add]').onclick = () => openFTPUserModal(dep, users, null, refresh);
  main.querySelectorAll('[data-ftpuser-edit]').forEach((b) => { b.onclick = () => openFTPUserModal(dep, users, users.find((x) => x.username === b.dataset.ftpuserEdit), refresh); });
  main.querySelectorAll('[data-ftpuser-del]').forEach((b) => {
    b.onclick = async () => {
      const u = users.find((x) => x.username === b.dataset.ftpuserDel);
      if (!(await confirmModal('删除用户', '确定删除 FTP 用户 ' + u.username + '？目录 ' + u.folder + ' 里的文件不会被删除。', '删除', true))) return;
      try {
        await api('/deployments/' + dep.id + '/ftp/users', { method: 'PUT', body: { users: users.filter((x) => x.username !== u.username) } });
        toast('用户已删除', 'ok');
        refresh();
      } catch (e) { toast(e.message, 'bad'); }
    };
  });
}

function openFTPUserModal(dep, users, existing, done) {
  const isNew = !existing;
  const mask = openModal({
    title: isNew ? '添加 FTP 用户' : '修改 FTP 用户',
    body: '<div class="field"><label>用户名</label><input id="fuName" value="' + esc(isNew ? '' : existing.username) + '"' + (isNew ? '' : ' disabled') + ' placeholder="字母开头，可含 ._-"></div>' +
      '<div class="field"><label>密码</label><input id="fuPass" type="password" placeholder="' + (isNew ? '至少 6 位' : '留空保持不变') + '"></div>' +
      '<div class="field"><label>用户目录</label><input id="fuFolder" value="' + esc(isNew ? '' : existing.folder) + '" placeholder="/ftp/用户名"><div class="hint" style="margin-top:4px">必须在 /ftp/ 下；多个用户可指向同一目录共享文件</div></div>',
    footer: '<button class="btn" data-no>取消</button><button class="btn pri" id="fuSave">保存</button>',
  });
  const nameEl = $('#fuName', mask), passEl = $('#fuPass', mask), folderEl = $('#fuFolder', mask);
  if (isNew) {
    nameEl.addEventListener('input', () => { if (!folderEl.dataset.touched) folderEl.value = '/ftp/' + nameEl.value.trim(); });
    folderEl.addEventListener('input', () => { folderEl.dataset.touched = '1'; });
  }
  mask.querySelector('[data-no]').onclick = closeModal;
  $('#fuSave', mask).onclick = async () => {
    const username = nameEl.value.trim();
    const password = passEl.value;
    const folder = folderEl.value.trim() || ('/ftp/' + username);
    if (!username) return toast('请填写用户名', 'bad');
    if (isNew && password.length < 6) return toast('密码至少 6 位', 'bad');
    if (!folder.startsWith('/ftp/')) return toast('用户目录必须在 /ftp/ 下', 'bad');
    const next = users.slice();
    if (isNew) next.push({ username, password, folder });
    else {
      const i = next.findIndex((x) => x.username === existing.username);
      if (i >= 0) next[i] = { username, password, folder };
    }
    try {
      await api('/deployments/' + dep.id + '/ftp/users', { method: 'PUT', body: { users: next } });
      toast('已保存，容器正在重建…', 'ok');
      closeModal();
      done();
    } catch (e) { toast(e.message, 'bad'); }
  };
}

/* 所有密码框加「眼睛」：点击切换明文/密文 */
(function setupPasswordEyes() {
  if (window.__pwEyesReady) return;
  window.__pwEyesReady = true;
  const tr = window.opsboxT || ((s) => s);
  const EYE_ON = '<svg class="eye-on" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3.6-7 10-7 10 7 10 7-3.6 7-10 7S2 12 2 12z"/><circle cx="12" cy="12" r="3"/></svg>';
  const EYE_OFF = '<svg class="eye-off" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3.6-7 10-7 10 7 10 7-3.6 7-10 7S2 12 2 12z"/><circle cx="12" cy="12" r="3"/><path d="M3 3l18 18"/></svg>';
  const enhance = (input) => {
    if (!input || input.dataset.pwEye) return;
    input.dataset.pwEye = '1';
    const wrap = document.createElement('span');
    wrap.className = 'pw-wrap';
    input.parentNode.insertBefore(wrap, input);
    wrap.appendChild(input);
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'pw-eye';
    btn.title = tr('显示密码');
    btn.setAttribute('aria-label', tr('显示密码'));
    btn.innerHTML = EYE_ON + EYE_OFF;
    btn.onclick = (ev) => {
      ev.preventDefault();
      const show = input.type === 'password';
      input.type = show ? 'text' : 'password';
      btn.classList.toggle('on', show);
      btn.title = show ? tr('隐藏密码') : tr('显示密码');
      btn.setAttribute('aria-label', btn.title);
    };
    wrap.appendChild(btn);
  };
  const apply = (root) => {
    if (!root || root.nodeType !== 1) return;
    if (root.matches && root.matches('input[type="password"]')) enhance(root);
    if (root.querySelectorAll) root.querySelectorAll('input[type="password"]').forEach(enhance);
  };
  apply(document.body);
  new MutationObserver((muts) => {
    for (const m of muts) for (const n of m.addedNodes) { if (n.nodeType === 1) apply(n); }
  }).observe(document.body, { childList: true, subtree: true });
})();
