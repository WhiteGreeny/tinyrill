'use strict';
const $ = id => document.getElementById(id);
const fragment = new URLSearchParams(location.hash.slice(1));
if (fragment.has('token')) sessionStorage.setItem('tinyrill-token', fragment.get('token'));
const initialConnection = fragment.get('connection');
history.replaceState(null, '', location.pathname);
const token = sessionStorage.getItem('tinyrill-token');
let snapshot = {connections: [], groups: []}, currentTab = 'connections', refreshing = false, activeChallenge = null, authConnection = '', points = [], ruleRows = [];
const states = {stopped:'已停止', starting:'正在启动', idle:'初始化', connecting:'正在连接', authenticating:'正在认证', waiting_auth:'等待认证', ready:'已就绪', failed:'失败', stopping:'正在停止', reconnecting:'正在重连', listening:'正在监听', listener_error:'监听失败'};
function node(tag, text, className) { const n = document.createElement(tag); if (text !== undefined) n.textContent = text; if (className) n.className = className; return n; }
function notice(text, error = false) { $('notice').textContent = text; $('notice').className = error ? 'notice error' : 'notice'; }
async function api(path, body) {
  if (!token) throw Error('请运行 tinyrill manager ui，或从托盘打开管理界面。');
  const response = await fetch('/api/' + path, {method: body === undefined ? 'GET' : 'POST', headers: {'Authorization':'Bearer '+token, ...(body === undefined ? {} : {'Content-Type':'application/json'})}, body: body === undefined ? undefined : JSON.stringify(body)});
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw Error(data.error || (response.status === 401 ? '管理器已经重新启动，请从托盘重新打开页面。' : '请求失败：' + response.status));
  return data;
}
function button(text, fn, className) { const b = node('button', text, className); b.type = 'button'; b.onclick = async () => { b.disabled = true; try { await fn(); } catch (e) { notice(e.message, true); } finally { b.disabled = false; } }; return b; }
function options(select, choices, selected) { select.replaceChildren(); for (const [value, label] of choices) { const o = node('option', label); o.value = value; select.append(o); } if (choices.some(([v]) => v === selected)) select.value = selected; }
async function connectionAction(id, action, extra = {}) { await api('connection-action', {id, action, ...extra}); await refresh(); }
async function groupAction(id, action) { await api('group-action', {id, action}); await refresh(); }
function renderConnections() {
  const root = $('connection-list'); root.replaceChildren();
  if (!snapshot.connections.length) root.append(node('p', '还没有登记连接。添加现有客户 YAML，即可由后台管理器启动和认证。'));
  for (const c of snapshot.connections) {
    const card = node('article', undefined, 'card'), title = node('div', undefined, 'card-title');
    title.append(node('h3', c.config.id), node('span', states[c.status.state] || c.status.state, 'badge '+c.status.state));
    card.append(title, node('p', c.protocol || '尚未加载协议', 'detail'), node('p', c.config.config, 'detail'));
    const memberships = snapshot.groups.filter(g => (g.config.members || []).includes(c.config.id)).map(g => g.config.id);
    card.append(node('p', '所属组：'+(memberships.join('、') || '尚未加入连接组'), 'detail'));
    if (c.error) card.append(node('p', c.error, 'error'));
    if (c.manually_stopped && c.config.auto_connect) card.append(node('p', '已手动停止，自动连接暂停。启动此连接可恢复。', 'detail'));
    const auto = node('label', undefined, 'check'), check = document.createElement('input'); check.type = 'checkbox'; check.checked = c.config.auto_connect;
    check.onchange = () => connectionAction(c.config.id, 'auto-connect', {auto_connect: check.checked}).catch(e => notice(e.message, true)); auto.append(check, document.createTextNode('管理器启动时自动连接')); card.append(auto);
    const actions = node('div', undefined, 'actions');
    actions.append(button('启动', () => connectionAction(c.config.id, 'start')), button('停止', () => connectionAction(c.config.id, 'stop')), button('重新连接', () => connectionAction(c.config.id, 'restart')));
    if (c.pending_auth) actions.append(button('完成认证', () => openAuth(c.config.id), 'primary'));
    actions.append(button('日志', () => { switchTab('logs'); $('log-connection').value = c.config.id; return loadLogs(); }), button('移除登记', async () => { if (confirm('停止此连接并移除登记及相关组规则？客户文件和保存的凭据会保留。')) await connectionAction(c.config.id, 'remove'); }));
    card.append(actions); root.append(card);
  }
}
function renderGroups() {
  const root = $('group-list'); root.replaceChildren();
  for (const g of snapshot.groups) {
    const card = node('article', undefined, 'card'), title = node('div', undefined, 'card-title');
    title.append(node('h3', g.config.id), node('span', states[g.state] || g.state, 'badge '+g.state)); card.append(title);
    card.append(node('p', 'SOCKS5：'+(g.config.listen.socks5 || '关闭')), node('p', 'HTTP：'+(g.config.listen.http || '关闭')), node('p', '成员：'+((g.config.members || []).join('、') || '暂无成员'), 'detail'), node('p', '规则 '+(g.config.rules || []).length+' 条 · 默认 '+g.config.default, 'detail'));
    if (g.error) card.append(node('p', g.error, 'error'));
    const actions = node('div', undefined, 'actions'); actions.append(button('编辑', () => editGroup(g.config)), button('启动入口', () => groupAction(g.config.id, 'start')), button('停止入口', () => groupAction(g.config.id, 'stop')));
    if (g.config.id !== 'default') actions.append(button('移除组', async () => { if (confirm('移除此组及其入口？成员连接会继续运行。')) await groupAction(g.config.id, 'remove'); }));
    card.append(actions); root.append(card);
  }
}
async function refresh() {
  if (refreshing) return;
  refreshing = true;
  try {
    snapshot = await api('status');
    const ready = snapshot.connections.filter(c => c.status.state === 'ready').length, pending = snapshot.connections.filter(c => c.pending_auth).length;
    $('summary').textContent = ready+' / '+snapshot.connections.length+' 个连接就绪'+(pending ? ' · '+pending+' 个等待认证' : '');
    renderConnections(); renderGroups();
    options($('add-group'), snapshot.groups.map(g => [g.config.id, g.config.id]), $('add-group').value || 'default');
    options($('log-connection'), [['','全部连接'], ...snapshot.connections.map(c => [c.config.id,c.config.id])], $('log-connection').value);
    options($('log-group'), [['','全部连接组'], ...snapshot.groups.map(g => [g.config.id,g.config.id])], $('log-group').value);
    if ($('auth-dialog').open) await updateAuth();
  } catch (e) { notice(e.message, true); $('summary').textContent = '管理器暂时不可用'; }
  finally { refreshing = false; }
}
function switchTab(tab) { currentTab = tab; document.querySelectorAll('.panel').forEach(p => p.hidden = p.id !== tab); document.querySelectorAll('nav button').forEach(b => b.classList.toggle('selected', b.dataset.tab === tab)); if (tab === 'logs') loadLogs().catch(e => notice(e.message, true)); }
document.querySelectorAll('nav button').forEach(b => b.onclick = () => switchTab(b.dataset.tab));
$('refresh').onclick = refresh;
$('start-all').onclick = () => connectionAction('all','start').catch(e => notice(e.message,true));
$('stop-all').onclick = () => { if (confirm('停止全部连接？组代理入口会保留。')) connectionAction('all','stop').catch(e => notice(e.message,true)); };
$('stop-manager').onclick = async () => { if (!confirm('停止后台管理器，并关闭所有连接和组入口？')) return; try { await api('stop',{}); notice('后台管理器正在停止。'); } catch(e) { notice(e.message,true); } };
$('add-connection').onsubmit = async e => { e.preventDefault(); const f = e.target, b = f.querySelector('button'); b.disabled = true; try { const result = await api('connections',{config:f.elements.config.value.trim(), group:f.elements.group.value, migrate:f.elements.migrate.checked, auto_connect:f.elements.auto_connect.checked}); notice('已登记连接 '+result.id+'。'); f.elements.config.value = ''; await refresh(); } catch(e) { notice(e.message,true); } finally { b.disabled = false; } };
function targetChoices() { const selected = [...$('group-members').querySelectorAll('input:checked')].map(e => e.value); return [...selected.map(id => [id,id]), ['DIRECT','直连（DIRECT）'], ['REJECT','拒绝（REJECT）']]; }
function updateTargets() { const choices = targetChoices(), keep = value => choices.some(([id]) => id === value) ? value : 'REJECT'; options($('group-default'),choices,keep($('group-default').value)); for (const row of ruleRows) options(row.target,choices,keep(row.target.value)); }
function addRule(rule = {}) {
  const root = node('div', undefined, 'rule');
  const type = document.createElement('select');
  const value = document.createElement('input');
  const ports = document.createElement('input');
  const target = document.createElement('select');
  const kind = rule.domain_suffix ? 'domain_suffix' : rule.cidr ? 'cidr' : rule.domain || !rule.ports ? 'domain' : 'ports';
  options(type, [['domain', '精确域名'], ['domain_suffix', '域名后缀'], ['cidr', 'IPv4 网段'], ['ports', '仅匹配端口']], kind);
  value.placeholder = '域名或网段';
  value.value = rule.domain || rule.domain_suffix || rule.cidr || '';
  ports.placeholder = '端口，如 80,443';
  ports.value = (rule.ports || []).join(',');
  options(target, targetChoices(), rule.target || $('group-default').value);
  type.onchange = () => { value.disabled = type.value === 'ports'; };
  type.onchange();
  const row = {root, type, value, ports, target, name: rule.name || ''};
  ruleRows.push(row);
  root.append(type, value, ports, target, button('删除', () => {
    root.remove();
    ruleRows = ruleRows.filter(r => r !== row);
  }));
  $('rule-list').append(root);
}

function editGroup(group = {id: '', listen: {}, members: [], rules: [], default: 'REJECT', disabled: false}) {
  const form = $('group-form');
  form.reset();
  form.elements.id.value = group.id;
  form.elements.id.readOnly = !!group.id;
  form.elements.socks5.value = group.listen.socks5 || '';
  form.elements.http.value = group.listen.http || '';
  form.elements.disabled.checked = group.disabled;
  $('group-title').textContent = group.id ? '编辑连接组 ' + group.id : '新建连接组';
  $('group-error').textContent = '';
  $('group-members').replaceChildren();
  for (const connection of snapshot.connections) {
    const label = node('label'), input = document.createElement('input');
    input.type = 'checkbox';
    input.value = connection.config.id;
    input.checked = (group.members || []).includes(connection.config.id);
    input.onchange = updateTargets;
    label.append(input, document.createTextNode(connection.config.id));
    $('group-members').append(label);
  }
  ruleRows = [];
  $('rule-list').replaceChildren();
  options($('group-default'), targetChoices(), group.default || 'REJECT');
  for (const rule of group.rules || []) addRule(rule);
  $('group-dialog').showModal();
}

$('new-group').onclick = () => editGroup();
$('add-rule').onclick = () => addRule();
$('group-form').onsubmit = async event => {
  event.preventDefault();
  const form = event.target;
  try {
    const rules = ruleRows.map(row => {
      const rule = {name: row.name, domain: '', domain_suffix: '', cidr: '', ports: [], target: row.target.value};
      if (row.type.value !== 'ports') rule[row.type.value] = row.value.value.trim();
      if (row.ports.value.trim()) {
        rule.ports = row.ports.value.split(',').map(port => Number(port.trim()));
        if (rule.ports.some(port => !Number.isInteger(port) || port < 1 || port > 65535)) {
          throw Error('端口必须为 1–65535 的整数，以逗号分隔。');
        }
      }
      return rule;
    });
    await api('groups', {
      id: form.elements.id.value,
      listen: {socks5: form.elements.socks5.value.trim(), http: form.elements.http.value.trim()},
      members: [...$('group-members').querySelectorAll('input:checked')].map(input => input.value),
      rules,
      default: form.elements.default.value,
      disabled: form.elements.disabled.checked
    });
    $('group-dialog').close();
    notice('连接组已保存，请查看入口状态。');
    await refresh();
  } catch (error) {
    $('group-error').textContent = error.message;
  }
};

document.querySelectorAll('[data-close]').forEach(button => {
  button.onclick = () => $(button.dataset.close).close();
});

async function openAuth(id) {
  authConnection = id;
  activeChallenge = null;
  $('auth-error').textContent = '';
  await updateAuth();
  if (!activeChallenge) {
    notice('此连接目前没有等待处理的认证请求，请查看连接状态。');
    return;
  }
  if (!$('auth-dialog').open) $('auth-dialog').showModal();
}

function renderPoints() {
  const root = $('captcha-points'), image = $('captcha-image');
  root.replaceChildren();
  points.forEach((point, index) => {
    const dot = node('span', String(index + 1), 'point');
    dot.style.left = (point.x / image.naturalWidth * 100) + '%';
    dot.style.top = (point.y / image.naturalHeight * 100) + '%';
    root.append(dot);
  });
  $('point-count').textContent = '已选择 ' + points.length + ' 个点，请按图片要求的顺序点击。';
}

async function updateAuth() {
  const challenge = await api('auth?id=' + encodeURIComponent(authConnection));
  if (!challenge) {
    activeChallenge = null;
    if ($('auth-dialog').open) {
      $('auth-dialog').close();
      notice('当前认证请求已结束，请查看连接状态。');
    }
    return;
  }
  if (activeChallenge && activeChallenge.meta.id === challenge.meta.id) return;
  activeChallenge = challenge;
  points = [];
  $('auth-title').textContent = '认证 · ' + challenge.meta.customer;
  $('auth-meta').textContent = '会话 ' + challenge.meta.generation + ' · 有效至 ' + new Date(challenge.meta.expires).toLocaleTimeString();
  $('auth-message').textContent = challenge.message;
  $('auth-error').textContent = '';
  $('auth-value').value = '';
  $('auth-value').type = challenge.kind === 'secret' ? 'password' : 'text';
  $('auth-value-label').hidden = challenge.kind === 'click-captcha';
  $('captcha-wrap').hidden = !challenge.image;
  for (const id of ['point-count', 'undo-point', 'refresh-captcha']) {
    $(id).hidden = challenge.kind !== 'click-captcha';
  }
  $('skip-label').hidden = !challenge.can_skip_secondary_auth;
  $('skip-auth').checked = false;
  $('auth-link').hidden = true;
  $('auth-link').removeAttribute('href');
  if (challenge.image) {
    const mime = challenge.image.startsWith('/9j/') ? 'image/jpeg' : challenge.image.startsWith('R0lG') ? 'image/gif' : 'image/png';
    $('captcha-image').src = 'data:' + mime + ';base64,' + challenge.image;
  } else {
    $('captcha-image').removeAttribute('src');
  }
  if (challenge.url) {
    try {
      const link = new URL(challenge.url);
      if (link.protocol === 'https:' && !link.username && !link.password) {
        $('auth-link').href = link.href;
        $('auth-link').hidden = false;
      }
    } catch { /* Invalid links remain hidden. */ }
  }
  renderPoints();
}

$('captcha-image').onclick = event => {
  if (!activeChallenge || activeChallenge.kind !== 'click-captcha' || points.length >= 16) return;
  const image = event.target, rect = image.getBoundingClientRect();
  if (!image.naturalWidth || !image.naturalHeight || !rect.width || !rect.height) return;
  points.push({
    x: Math.min(image.naturalWidth - 1, Math.max(0, Math.floor((event.clientX - rect.left) * image.naturalWidth / rect.width))),
    y: Math.min(image.naturalHeight - 1, Math.max(0, Math.floor((event.clientY - rect.top) * image.naturalHeight / rect.height)))
  });
  renderPoints();
};
$('undo-point').onclick = () => { points.pop(); renderPoints(); };

async function submitAuth(refreshCaptcha = false) {
  if (!activeChallenge) return;
  const submit = $('auth-submit');
  submit.disabled = true;
  try {
    const image = $('captcha-image');
    await api('auth', {
      response: {
        meta: activeChallenge.meta,
        value: $('auth-value').value,
        click: {points, width: image.naturalWidth || 0, height: image.naturalHeight || 0},
        skip_secondary_auth: $('skip-auth').checked
      },
      refresh: refreshCaptcha
    });
    $('auth-dialog').close();
    notice(refreshCaptcha ? '已请求新验证码，请等待新的认证提示。' : '认证内容已提交，请查看连接状态。');
    await refresh();
  } catch (error) {
    $('auth-error').textContent = error.message;
  } finally {
    submit.disabled = false;
  }
}

$('auth-form').onsubmit = event => { event.preventDefault(); submitAuth(); };
$('refresh-captcha').onclick = () => submitAuth(true);
$('auth-dialog').addEventListener('close', () => {
  activeChallenge = null;
  $('auth-value').value = '';
  $('captcha-image').removeAttribute('src');
  $('auth-link').removeAttribute('href');
  points = [];
});

async function loadLogs() {
  const query = new URLSearchParams({connection: $('log-connection').value, group: $('log-group').value});
  const records = await api('logs?' + query);
  $('log-output').textContent = records.map(record => [
    new Date(record.at).toLocaleString(),
    record.connection && '连接=' + record.connection,
    record.group && '组=' + record.group,
    record.rule && '规则=' + record.rule,
    record.target && '目标=' + record.target,
    record.message
  ].filter(Boolean).join('  ')).join('\n') || '暂无日志';
}
$('refresh-logs').onclick = () => loadLogs().catch(error => notice(error.message, true));
$('log-connection').onchange = $('log-group').onchange = $('refresh-logs').onclick;
refresh().then(() => {
  if (initialConnection) openAuth(initialConnection).catch(error => notice(error.message, true));
});
setInterval(() => {
  if (document.visibilityState === 'visible') {
    refresh();
    if (currentTab === 'logs') loadLogs().catch(error => notice(error.message, true));
  }
}, 2500);
