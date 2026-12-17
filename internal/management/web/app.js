'use strict';

const $ = id => document.getElementById(id);
const escapeHTML = value => String(value ?? '').replace(/[&<>"']/g, ch => ({'&':'&amp;', '<':'&lt;', '>':'&gt;', '"':'&quot;', "'":'&#39;'}[ch]));
const fragment = new URLSearchParams(location.hash.slice(1));
let token = fragment.get('token') || '';
try {
  if (token) sessionStorage.setItem('tinyrill-token', token);
  else token = sessionStorage.getItem('tinyrill-token') || '';
} catch { /* The fragment token also works when browser storage is disabled. */ }
const initialConnection = fragment.get('connection');
history.replaceState(null, '', location.pathname + location.search);

const states = {stopped:'已停止', starting:'正在启动', idle:'初始化', connecting:'正在连接', authenticating:'正在认证', waiting_auth:'等待认证', ready:'已就绪', failed:'失败', stopping:'正在停止', reconnecting:'正在重连', listening:'正在监听', listener_error:'监听失败'};
const svg = (paths, size = 15, stroke = 1.9) => `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="${stroke}" stroke-linecap="round" aria-hidden="true">${paths}</svg>`;
const icons = {
  copy: svg('<rect x="9" y="9" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>', 12, 2),
  trash: svg('<polyline points="3 6 5 6 21 6"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/>', 14),
  moon: svg('<path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/>'),
  sun: svg('<circle cx="12" cy="12" r="4"/><path d="M12 2v2"/><path d="M12 20v2"/><path d="m4.93 4.93 1.41 1.41"/><path d="m17.66 17.66 1.41 1.41"/><path d="M2 12h2"/><path d="M20 12h2"/><path d="m6.34 17.66-1.41 1.41"/><path d="m19.07 4.93-1.41 1.41"/>')
};
let snapshot = {connections: [], groups: []};
let currentView = 'connections', managerState = 'loading', stopRequested = false;
let renderedSnapshot = '', statusRequest = null, modal = null;
let logRecords = [], logFilter = 'all', logRequest = null, logRequestNumber = 0;
let logSelection = '', renderedLogs = '', logsLoaded = false;
const busyResources = new Set();

function node(tag, text, className) {
  const element = document.createElement(tag);
  if (text !== undefined) element.textContent = text;
  if (className) element.className = className;
  return element;
}
function button(action, label, {id = '', icon = '', className = 'btn btn-ghost btn-sm', online = true, resource = ''} = {}) {
  return `<button type="button" class="${className}" data-action="${action}" data-id="${escapeHTML(id)}" data-resource="${escapeHTML(resource)}" ${online ? 'data-online' : ''} title="${escapeHTML(label)}" aria-label="${escapeHTML(label)}">${icon || escapeHTML(label)}</button>`;
}
function setOptions(select, choices, selected = select.value) {
  const html = choices.map(([value, label]) => `<option value="${escapeHTML(value)}">${escapeHTML(label)}</option>`).join('');
  if (select.dataset.options !== html) { select.innerHTML = html; select.dataset.options = html; }
  select.value = choices.some(([value]) => value === selected) ? selected : choices[0]?.[0] || '';
}
function showNotice(message = '', error = false) {
  $('managerNotice').textContent = message;
  $('managerNotice').classList.toggle('error', error);
  $('managerNotice').hidden = !message;
}
function toast(message, error = false) {
  const item = node('div', message, 'toast' + (error ? ' error' : ''));
  $('toastWrap').append(item);
  while ($('toastWrap').children.length > 3) $('toastWrap').firstElementChild.remove();
  setTimeout(() => { item.classList.add('leaving'); setTimeout(() => item.remove(), 160); }, error ? 8000 : 2000);
}
async function api(path, body) {
  if (!token) throw Error('请运行 tinyrill manager ui，或从托盘打开管理页面。');
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), body === undefined ? 12000 : 120000);
  try {
    const response = await fetch('/api/' + path, {
      method: body === undefined ? 'GET' : 'POST', cache: 'no-store', signal: controller.signal,
      headers: {Authorization: 'Bearer ' + token, ...(body === undefined ? {} : {'Content-Type': 'application/json'})},
      body: body === undefined ? undefined : JSON.stringify(body)
    });
    const text = await response.text();
    let data;
    try { data = JSON.parse(text); } catch { data = null; }
    if (!response.ok) {
      if (response.status === 401) throw Error('访问令牌已失效，请从托盘或 tinyrill manager ui 重新打开页面。');
      throw Error(data?.error || '请求失败（HTTP ' + response.status + '）');
    }
    if (text && data === null && text.trim() !== 'null') throw Error('管理器返回了无法识别的响应，请刷新页面。');
    return data;
  } catch (error) {
    if (error.name === 'AbortError') throw Error('请求超时，请刷新状态确认操作结果。');
    if (error instanceof TypeError) throw Error('无法连接后台管理器，请检查是否仍在运行。');
    throw error;
  } finally { clearTimeout(timer); }
}
function stateClass(state) {
  if (state === 'ready' || state === 'listening') return 'dot-ready';
  if (state === 'failed' || state === 'listener_error') return 'dot-failed';
  if (['starting', 'idle', 'connecting', 'authenticating', 'waiting_auth', 'reconnecting', 'stopping'].includes(state)) return 'dot-connecting';
  return 'dot-stopped';
}
function statusHTML(state) {
  return `<span class="status-cell${state === 'stopped' ? ' muted' : ''}"><span class="status-dot ${stateClass(state)}"></span>${escapeHTML(states[state] || state || '未知状态')}</span>`;
}
function syncControls() {
  document.querySelectorAll('[data-online]').forEach(control => {
    const resource = control.dataset.resource;
    control.disabled = managerState !== 'running' || busyResources.has('all') || busyResources.has(resource) || (resource === 'all' && busyResources.size > 0);
  });
}
function renderConnections() {
  $('connectionsList').innerHTML = snapshot.connections.map(connection => {
    const config = connection.config, id = config.id, state = connection.status.state;
    const resource = 'connection:' + id;
    const groups = snapshot.groups.filter(group => (group.config.members || []).includes(id));
    const running = !['stopped', 'failed'].includes(state);
    const protocol = connection.protocol || '未加载';
    return `<article class="conn-row" aria-label="${escapeHTML(id)}">
      <div class="conn-primary">
        <div class="conn-name-line"><span class="conn-name mono">${escapeHTML(id)}</span><span class="proto-tag">${escapeHTML(protocol)}</span></div>
        <button type="button" class="path-copy mono" data-action="copy" data-copy="${escapeHTML(config.config)}" title="点击复制路径"><span>${escapeHTML(config.config)}</span>${icons.copy}</button>
        <div class="connection-tools">
          ${button('connection-resources', '授权资源', {id, resource, className:'group-link'})}
          ${button('connection-settings', '运行设置', {id, resource, className:'group-link'})}
        </div>
        ${connection.error ? `<p class="connection-error">${escapeHTML(connection.error)}</p>` : ''}
        ${connection.manually_stopped && config.auto_connect ? '<p class="connection-note">已手动停止，自动连接暂停；启动此连接可恢复。</p>' : ''}
      </div>
      <div class="conn-groups">${groups.length ? groups.map(group => button('show-groups', group.config.id, {id:group.config.id, className:'group-link mono', online:false})).join('') : '<span class="muted">尚未加入组</span>'}</div>
      <div><label class="switch" title="管理端启动时自动连接"><input type="checkbox" data-action="auto-connect" data-id="${escapeHTML(id)}" data-resource="${escapeHTML(resource)}" data-online aria-label="${escapeHTML(id)} 自动连接" ${config.auto_connect ? 'checked' : ''}><span class="switch-track"><span class="switch-thumb"></span></span></label></div>
      <div${connection.pending_auth ? ' class="auth-inline"' : ''}>${statusHTML(state)}${connection.pending_auth ? button('auth', '认证', {id, className:'btn btn-outline btn-sm', resource}) : ''}</div>
      <div class="row-actions">
        ${button(running ? 'connection-stop' : 'connection-start', running ? '停止' : '启动', {id, className:'btn btn-outline btn-sm', resource})}
        ${button('connection-restart', '重连', {id, resource})}
        ${button('connection-logs', '日志', {id, online:false})}
        ${button('connection-remove', '移除登记', {id, icon:icons.trash, className:'btn-icon btn-danger-ghost row-trash', resource})}
      </div>
    </article>`;
  }).join('') || '<div class="empty-state">暂无已登记的客户连接</div>';
  const proxies = snapshot.groups.filter(group => group.state === 'listening' && (group.config.listen.socks5 || group.config.listen.http)).map(group => {
    const address = group.config.listen.socks5 || group.config.listen.http;
    return `<button type="button" class="proxy-inline-btn mono" data-action="copy" data-copy="${escapeHTML(address)}" title="复制代理地址">${escapeHTML(group.config.id)} (${escapeHTML(address)})</button>`;
  });
  $('activeProxiesStrip').innerHTML = proxies.length ? '<span>活跃代理入口：</span>' + proxies.join('<span class="proxy-separator">·</span>') : '<span>当前无活跃代理入口</span>';
}
function ruleDescription(rule) {
  const address = rule.domain || (rule.domain_suffix ? '*.' + rule.domain_suffix : '') || rule.cidr || '';
  const ports = rule.portsText ?? (rule.ports || []).join(', ');
  return [rule.protocol?.toUpperCase(), address, ports ? '端口 ' + ports : ''].filter(Boolean).join(' · ') || '全部请求';
}
const protocols = [['','不限'],['tcp','TCP'],['udp','UDP']];
const dnsModes = [['off','保留系统 DNS'],['fake-ip','Fake-IP · 虚拟地址'],['redir-host','Redir-Host · 真实地址']];
function renderTUN() {
  const view = snapshot.tun;
  if (!view) return;
  const config = view.config, active = view.state === 'running';
  const pending = ['starting','stopping'].includes(view.state);
  const actions = [button('tun-edit', '编辑设置', {resource:'tun'})];
  if (view.service && !active && !view.service.error) {
    actions.push(view.service.installed
      ? button('tun-uninstall', '卸载系统服务', {resource:'tun'})
      : button('tun-install', '安装系统服务', {resource:'tun'}));
  }
  if (!active) actions.push(button('tun-recover', '检查恢复状态', {resource:'tun'}));
  actions.push(button(active ? 'tun-stop' : 'tun-start', active ? '停止接管' : '开启接管', {resource:'tun', className:'btn btn-primary'}));
  $('tunActions').innerHTML = pending ? '' : actions.join('');
  const panel = $('tunStatus');
  panel.replaceChildren(node('h2', active ? (view.error ? '系统接管异常' : '正在接管 IPv4 流量') : states[view.state] || view.state, 'group-name'));
  if (view.error) panel.append(node('p', view.error, 'inline-error'));
  const row = (label, value) => {
    const line = node('div', undefined, 'kv-row');
    line.append(node('span', label, 'kv-label'), node('span', value, 'kv-value mono'));
    panel.append(line);
  };
  if (view.service) {
    const service = view.service;
    row('Windows 系统服务', service.error || (service.running ? '正在运行' : service.installed ? '已安装，按需启动' : '未安装'));
    if (!service.installed && !service.error) panel.append(node('p', '首次开启时将校验 Wintun 官方压缩包并请求管理员授权。未找到本地压缩包时会自动下载。日常启停无需再次授权。', 'field-help'));
    if (service.installed && (active || config.enabled)) panel.append(node('p', '卸载前请停止接管并关闭随管理器启动选项。', 'field-help'));
  }
  row('直连网卡', view.exit || '—');
  row('DNS 模式', dnsModes.find(([mode]) => mode === config.dns.mode)?.[1] || config.dns.mode);
  row('随管理器启动', config.enabled ? '是' : '否');
  if (view.recovery) row('上次恢复', view.recovery === 'adapter released' ? '临时网卡已释放' : view.recovery);
  const target = id => {
    const g = snapshot.groups.find(g => g.config.id === id);
    return id + '（默认出口 ' + (g?.config.default || 'REJECT') + (g?.config.disabled ? '，组已停用' : '') + '）';
  };
  (config.rules || []).forEach((rule, i) => row((i + 1) + '. ' + (rule.name || '系统规则'),
    [rule.process_name, rule.process_path, ruleDescription(rule)].filter(Boolean).join(' · ') + ' → ' + target(rule.group)));
  row('默认组', target(config.default_group));
  if (view.gateways?.length) {
    panel.append(node('p', '网关路径预览按已读取的配置推算。系统已有路由、实际 DNS 结果和认证后的节点选择可能改变路径。', 'field-help'));
    for (const g of view.gateways) {
      const via = g.group ? g.group + ' → ' + g.target : '等待实际目标地址';
      const warning = g.target === g.connection ? ' · 网关指向自身，请调整规则' : g.error ? ' · ' + g.error : '';
      row(g.connection, g.protocol.toUpperCase() + ' ' + g.address + ' → ' + via + warning);
    }
  }
  panel.append(node('p', '系统规则按顺序选择连接组，再由组内规则选择出口。停用代理端口后，启用的组仍能处理系统流量。', 'field-help'));
}
function editTUN() {
  const config = snapshot.tun.config;
  const groups = snapshot.groups.map(({config:g}) => [g.id, g.id + ' · ' + g.default]);
  const context = openModal({
    type:'tun', title:'系统接管设置',
    body:'<div class="form-grid">' + field('默认组', '<select class="field-select" name="defaultGroup"></select>') +
      field('DNS 模式', '<select class="field-select" name="dnsMode"></select>') + '</div>' +
      check('enabled', '随管理器启动系统接管', config.enabled) +
      '<p class="field-help">更改 DNS 模式前请停止接管。应用识别目前支持 Windows。同一条规则的所有条件都必须满足。</p>' +
      '<div class="rules-list" id="systemRules"></div><button type="button" class="btn btn-outline" id="addSystemRule">添加系统规则</button>',
    submit: async current => {
      const fields = current.form.elements;
      const rules = [...$('systemRules').children].map(el => {
        const rule = {};
        for (const control of el.querySelectorAll('input,select')) {
          rule[control.name] = control.name === 'ports' ? parsePorts(control.value) : control.value.trim();
        }
        return rule;
      });
      await command('tun', 'tun', {action:'save', config:{default_group:fields.defaultGroup.value,
        enabled:fields.enabled.checked, dns:{mode:fields.dnsMode.value}, rules}});
      toast('已保存系统接管设置');
    }
  });
  setOptions(context.form.elements.defaultGroup, groups, config.default_group);
  setOptions(context.form.elements.dnsMode, dnsModes, config.dns.mode);
  const list = $('systemRules');
  function add(rule) {
    const el = node('div', undefined, 'rule-edit-fields');
    const text = (key, label) => field(label, input(key, rule[key] || ''));
    el.innerHTML = '<div class="form-grid">' + text('name','规则名称') +
      field('连接组','<select class="field-select" name="group"></select>') +
      text('process_name','进程名') + text('process_path','程序完整路径') +
      text('domain','精确域名') + text('domain_suffix','域名后缀') +
      text('cidr','IPv4 网段') + field('端口，用逗号分隔', input('ports', (rule.ports || []).join(','))) +
      field('传输协议','<select class="field-select" name="protocol"></select>') + '</div>';
    setOptions(el.querySelector('[name="group"]'), groups, rule.group || config.default_group);
    setOptions(el.querySelector('[name="protocol"]'), protocols, rule.protocol || '');
    const buttons = node('div', undefined, 'rule-edit-actions');
    for (const [label, fn] of [['上移', () => el.previousElementSibling?.before(el)],
      ['下移', () => el.nextElementSibling?.after(el)], ['移除', () => el.remove()]]) {
      const control = node('button', label, 'btn btn-outline btn-sm');
      control.type = 'button'; control.onclick = fn; buttons.append(control);
    }
    el.append(buttons); list.append(el);
  }
  (config.rules || []).forEach(add);
  $('addSystemRule').onclick = () => add({});
}
function renderGroups() {
  $('groupsGrid').innerHTML = snapshot.groups.map(group => {
    const config = group.config, id = config.id, resource = 'group:' + id;
    const rules = config.rules || [];
    return `<article class="group-card" aria-label="${escapeHTML(id)}">
      <div class="group-card-head"><div class="group-title-wrap"><h2 class="group-name mono">${escapeHTML(id)}</h2><span class="group-status"><span class="status-dot ${stateClass(group.state)}"></span>${escapeHTML(group.enabled && group.state === 'stopped' ? '已启用，无代理监听' : states[group.state] || group.state)}${group.tun ? ' · 系统接管' : ''}</span></div>
        <div class="group-actions">${button('group-edit', '编辑', {id, resource})}${button(!group.enabled ? 'group-start' : 'group-stop', !group.enabled ? '启用组' : '停用组', {id, className:'btn btn-outline btn-sm', resource})}${id === 'default' ? '' : button('group-remove', '移除连接组', {id, icon:icons.trash, className:'btn-icon btn-danger-ghost', resource})}</div>
      </div>
      ${group.error ? `<p class="inline-error">${escapeHTML(group.error)}</p>` : ''}
      <div class="kv-list">${['socks5', 'http'].map(kind => `<div class="kv-row"><span class="kv-label">${kind === 'socks5' ? 'SOCKS5' : 'HTTP'} 代理</span><div class="kv-value">${config.listen[kind] ? `<button type="button" class="copyable-addr mono" data-action="copy" data-copy="${escapeHTML(config.listen[kind])}" title="点击复制">${escapeHTML(config.listen[kind])} ${icons.copy}</button>` : '<span class="muted">已关闭</span>'}</div></div>`).join('')}
      <div class="kv-row"><span class="kv-label">成员连接</span><div class="kv-value"><div class="member-pills">${(config.members || []).map(member => {
        const connection = snapshot.connections.find(item => item.config.id === member);
        return `<span class="member-pill mono" title="${escapeHTML(member)} · ${escapeHTML(states[connection?.status.state] || '未知状态')}"><span class="status-dot ${stateClass(connection?.status.state)}"></span>${escapeHTML(member)}</span>`;
      }).join('') || '<span class="muted">暂无成员</span>'}</div></div></div>
      <div class="kv-row policy-row"><div class="policy-summary"><span class="kv-label">分流策略</span><span class="mono policy-value">${rules.length ? rules.length + ' 条规则' : '无自定义规则'} · 默认 ${escapeHTML(config.default || '未指定')}</span></div>
        ${rules.length ? `<div class="rules-compact mono">${rules.map(rule => `<div class="rule-item"><span>${escapeHTML(rule.name ? rule.name + ' · ' : '')}${escapeHTML(ruleDescription(rule))}</span><span class="text-primary">→ ${escapeHTML(rule.target)}</span></div>`).join('')}</div>` : ''}
      </div></div>
    </article>`;
  }).join('') || '<div class="empty-state">尚未配置连接组</div>';
}
function renderSnapshot() {
  $('tabGroupCount').textContent = snapshot.groups.length;
  const ready = snapshot.connections.filter(connection => connection.status.state === 'ready').length;
  const summary = snapshot.summary_state || (ready ? 'ready' : 'stopped');
  const label = summary === 'stopped' ? '暂无活动连接' : states[summary] || '未知状态';
  $('tabConnCount').textContent = `${ready}/${snapshot.connections.length}`;
  $('daemonText').textContent = ['ready', 'stopped'].includes(summary) ? `${ready}/${snapshot.connections.length} 就绪` : label;
  $('daemonText').parentElement.title = `${label} · ${ready} / ${snapshot.connections.length} 个连接已就绪`;
  $('daemonDot').className = 'status-dot ' + stateClass(summary);
  const signature = JSON.stringify([snapshot.connections, snapshot.groups, snapshot.tun]);
  if (signature !== renderedSnapshot) {
    renderedSnapshot = signature;
    renderConnections(); renderGroups(); renderTUN();
    setOptions($('logConnSelect'), [['', '全部连接'], ...snapshot.connections.map(connection => [connection.config.id, connection.config.id])]);
    setOptions($('logGroupSelect'), [['', '全部连接组'], ...snapshot.groups.map(group => [group.config.id, group.config.id])]);
  }
  syncControls();
}
async function refresh(force = false) {
  if (statusRequest) { await statusRequest; if (!force) return; }
  const request = (async () => {
    $('refreshSvg').classList.add('spin');
    try {
      const data = await api('status');
      if (!data || !Array.isArray(data.connections) || !Array.isArray(data.groups)) throw Error('管理器状态格式不正确。');
      if (stopRequested) return; // Keep the last snapshot while waiting for the manager to exit.
      snapshot = data;
      managerState = 'running';
      showNotice();
      renderSnapshot();
      if (modal?.type === 'auth') await updateAuth(modal);
      if (modal?.type === 'resources') updateResources(modal);
    } catch (error) {
      managerState = 'offline';
      if (modal?.type === 'resources') {
        modal.rows = []; modal.updated = ''; modal.message = '后台不可用，暂时无法读取授权资源。';
        renderResources(modal);
      }
      $('daemonText').textContent = stopRequested ? '停止请求已接受' : '后台不可用';
      $('daemonText').parentElement.title = $('daemonText').textContent;
      $('daemonDot').className = 'status-dot dot-stopped';
      if (!stopRequested) showNotice(error.message + (renderedSnapshot ? ' 下方保留最后一次读取的状态。' : ''), true);
      if (!renderedSnapshot) {
        $('connectionsList').innerHTML = '<div class="empty-state">连接列表暂时无法加载</div>';
        $('activeProxiesStrip').textContent = '代理入口状态未知';
      }
      syncControls();
    } finally { $('refreshSvg').classList.remove('spin'); }
  })();
  statusRequest = request;
  try { await request; } finally { if (statusRequest === request) statusRequest = null; }
}
async function command(resource, path, body) {
  if (busyResources.has(resource)) return;
  busyResources.add(resource); syncControls();
  try { return await api(path, body); }
  finally { await refresh(true); busyResources.delete(resource); syncControls(); }
}
function connectionAction(id, action, extra = {}) {
  return command(id === 'all' ? 'all' : 'connection:' + id, 'connection-action', {id, action, ...extra});
}
function groupAction(id, action) { return command('group:' + id, 'group-action', {id, action}); }
function switchView(view) {
  if (!['connections', 'groups', 'tun', 'logs'].includes(view)) return;
  currentView = view;
  document.querySelectorAll('.view-section').forEach(section => section.classList.toggle('active', section.id === 'view-' + view));
  document.querySelectorAll('.nav-tab').forEach(tab => {
    tab.classList.toggle('active', tab.dataset.view === view);
    if (tab.dataset.view === view) tab.setAttribute('aria-current', 'page');
    else tab.removeAttribute('aria-current');
  });
  if (view === 'logs') loadLogs();
}
function setTheme(theme) {
  document.documentElement.dataset.theme = theme;
  $('themeBtn').innerHTML = theme === 'dark' ? icons.sun : icons.moon;
  $('themeBtn').setAttribute('aria-label', theme === 'dark' ? '切换到浅色主题' : '切换到深色主题');
  try { localStorage.setItem('tinyrill-theme', theme); } catch { /* Theme remains usable without storage. */ }
}
async function copyText(text) {
  try {
    if (!navigator.clipboard?.writeText) throw Error('clipboard unavailable');
    await navigator.clipboard.writeText(text);
  } catch {
    const textarea = node('textarea', undefined, 'clipboard-buffer');
    const focused = document.activeElement;
    textarea.value = text;
    (modal ? $('modalDialog') : document.body).append(textarea);
    textarea.select();
    let copied = false;
    try { copied = document.execCommand('copy'); } finally { textarea.remove(); focused?.focus(); }
    if (!copied) throw Error('浏览器未允许复制，请手动选择内容复制。');
  }
  toast('已复制');
}

function field(label, control, help = '') {
  return `<label class="form-field"><span class="form-label">${escapeHTML(label)}</span>${control}${help ? `<span class="field-help">${escapeHTML(help)}</span>` : ''}</label>`;
}
function input(name, value = '', extra = '') {
  return `<input class="field-input mono" name="${name}" value="${escapeHTML(value)}" ${extra}>`;
}
function check(name, label, checked = false) {
  return `<label class="check-row"><input type="checkbox" name="${name}" ${checked ? 'checked' : ''}><span>${escapeHTML(label)}</span></label>`;
}
function modalError(context, message = '') {
  if (modal !== context) return;
  $('modalError').textContent = message;
  $('modalError').hidden = !message;
}
function syncModal(context) {
  if (modal !== context) return;
  $('modalFields').disabled = !!context.busy;
  if (context.restartButton) context.restartButton.disabled = !!context.busy;
  context.form.setAttribute('aria-busy', String(!!context.busy));
  context.form.querySelectorAll('[data-close-modal]').forEach(control => { control.disabled = !!context.busy; });
  $('modalSubmit').disabled = !!context.busy || (context.type === 'auth' && !context.challenge);
}
function openModal({type, title, body, submitLabel = '保存', submit, ...extra}) {
  const context = {type, submit, busy:false, ...extra};
  modal = context;
  $('modalDialog').className = 'modal-dialog';
  $('modalDialog').innerHTML = `<form class="modal-form">
    <div class="modal-head"><h3 class="modal-title" id="modalTitle">${escapeHTML(title)}</h3><button type="button" class="btn-icon" data-close-modal aria-label="关闭">✕</button></div>
    <fieldset class="modal-body" id="modalFields">${body}<p class="inline-error" id="modalError" role="alert" hidden></p></fieldset>
    <div class="modal-foot"><button type="button" class="btn btn-outline" data-close-modal>取消</button><button type="submit" class="btn btn-primary" id="modalSubmit">${escapeHTML(submitLabel)}</button></div>
  </form>`;
  context.form = $('modalDialog').querySelector('form');
  context.form.querySelectorAll('[data-close-modal]').forEach(control => control.addEventListener('click', () => $('modalBackdrop').close()));
  context.form.addEventListener('submit', event => { event.preventDefault(); submitModal(context); });
  syncModal(context);
  if (!$('modalBackdrop').open) $('modalBackdrop').showModal();
  return context;
}
async function submitModal(context, refreshCaptcha = false) {
  if (modal !== context || context.busy) return;
  modalError(context);
  context.busy = true; syncModal(context);
  try {
    const close = await context.submit(context, refreshCaptcha);
    if (modal === context && close !== false) $('modalBackdrop').close();
  } catch (error) { modalError(context, error.message); }
  finally { context.busy = false; syncModal(context); }
}
$('modalBackdrop').addEventListener('cancel', event => { if (modal?.busy) event.preventDefault(); });
$('modalBackdrop').addEventListener('click', event => {
  if (event.target === $('modalBackdrop') && !modal?.busy) $('modalBackdrop').close();
});
$('modalBackdrop').addEventListener('close', () => {
  if ($('modalBackdrop').open) return;
  // Remove passwords and captcha images immediately when leaving authentication.
  modal = null;
  $('modalDialog').replaceChildren();
});
function confirmAction(title, message, submitLabel, action) {
  const content = typeof message === 'string' ? escapeHTML(message) : `${escapeHTML(message.before)}<strong class="mono text-primary">${escapeHTML(message.name)}</strong>${escapeHTML(message.after)}`;
  openModal({type:'confirm', title, body:`<p class="text-secondary">${content}</p>`, submitLabel, submit:action});
  $('modalSubmit').className = 'btn btn-danger-solid';
}
const resourceModes = {full:'完整列表', summary:'摘要（最多 20 条）', none:'不展示'};
const debugLabels = {
  debug:'详细调试日志', auth:'认证诊断报告', resource:'资源字段结构报告', resource_values:'资源原始数据'
};

async function editSettings(id) {
  const view = await api('settings?id=' + encodeURIComponent(id));
  if (modal) return;
  const settings = view.settings;
  const active = view.active;
  const openVPN = view.protocol === 'openvpn';
  const switches = Object.entries(debugLabels).filter(([key]) => !openVPN || !key.startsWith('resource'));
  const enabled = active && switches.filter(([key]) => active[key]).map(([, label]) => label);
  const current = active ? [openVPN ? 'OpenVPN' : resourceModes[active.resources], ...enabled].join(' · ') : '连接未运行';
  const reports = view.reports.map(report => {
    const status = report.error ? '无法读取文件信息' : report.modified ? '更新于 ' + new Date(report.modified).toLocaleString() : '未生成';
    return '<div class="report-item"><span class="field-help">' + status + '</span>' +
      '<button type="button" class="path-copy mono" data-action="copy" title="复制路径" data-copy="' +
      escapeHTML(report.path) + '">' + escapeHTML(report.path) + icons.copy + '</button></div>';
  }).join('');
  const context = openModal({
    type:'settings', title:'运行设置 · ' + id,
    body: '<p class="field-help">当前运行情况　' + escapeHTML(current) + '</p>' +
      (openVPN ? '' : field('配置文件中的资源展示方式', '<select class="field-select" name="resources"></select>')) +
      '<div class="run-switches">' + switches.map(([key, label]) => check(key, label, settings[key])).join('') + '</div>' +
      (openVPN ? '' : '<p class="field-help">保存原始数据会同时生成字段结构报告。原始数据可能含内网地址和鉴权信息，请勿分享。启用后每次连接都会保存，直到关闭。</p>') +
      '<p class="field-help">设置将在下次启动时生效。重新连接会中断此连接上的业务。</p>' +
      '<details class="reports"><summary>本地诊断文件（含以前生成的文件）</summary>' + reports + '</details>',
    submit: async (ctx, restart) => {
      const fields = ctx.form.elements;
      const next = openVPN ? {} : {resources:fields.resources.value};
      for (const [key] of switches) next[key] = fields[key].checked;
      if (next.resource_values && !settings.resource_values && !confirm('确定持续保存可能含有鉴权信息的资源原始数据吗？')) return false;
      const saved = await command('connection:' + id, 'settings', {id, revision:view.revision, settings:next, restart});
      if (!saved?.saved) throw Error('当前连接正在处理其他操作，请稍后保存。');
      toast(restart ? '已保存设置并请求重新连接' : '已保存设置，下次启动时生效');
    }
  });
  if (!openVPN) setOptions(context.form.elements.resources, Object.entries(resourceModes), settings.resources);
  const restart = node('button', active ? '保存并重新连接' : '保存并启动', 'btn btn-primary');
  restart.type = 'button';
  restart.addEventListener('click', () => submitModal(context, true));
  $('modalSubmit').className = 'btn btn-outline';
  $('modalSubmit').after(restart);
  context.restartButton = restart;
}

function openResources(id) {
  const ctx = openModal({
    type:'resources', id, title:'授权资源 · ' + id, submitLabel:'关闭', submit:() => true,
    body: '<div class="resource-filters">' +
      field('搜索资源', input('query', '', 'type="search" autofocus placeholder="名称、描述、域名或 IP"')) +
      field('协议', '<select class="field-select" name="protocol"><option value="">全部</option></select>') +
      field('端口', input('port', '', 'type="number" min="0" max="65535" placeholder="全部"')) + '</div>' +
      '<p id="resourceInfo" class="field-help" role="status">正在读取授权资源…</p>' +
      '<div id="resourceTable" class="resource-table"></div><div class="resource-pages" id="resourcePages"></div>' +
      '<p class="field-help">列表来自网关授权，实际可达性需另行确认。HTTP 和 SOCKS5 代理仅支持 TCP。</p>',
    rows:[], updated:'', page:0
  });
  $('modalDialog').classList.add('resource-dialog');
  ctx.form.querySelector('.modal-foot [data-close-modal]').hidden = true;
  ctx.form.addEventListener('input', () => { ctx.page = 0; renderResources(ctx); });
  ctx.form.addEventListener('keydown', event => { if (event.key === 'Enter' && event.target.tagName === 'INPUT') event.preventDefault(); });
  updateResources(ctx);
}

async function updateResources(ctx) {
  if (ctx.loading || modal !== ctx) return;
  const connection = snapshot.connections.find(item => item.config.id === ctx.id);
  let message = '';
  if (connection?.status.state !== 'ready') message = '连接就绪后可查看授权资源。';
  else if (connection.protocol === 'openvpn') message = 'OpenVPN 使用隧道转发 IPv4 TCP 流量，不提供应用授权列表。';
  else if (connection.resource_mode === 'none') message = '已关闭资源展示。可在运行设置中修改并重新连接。';
  ctx.loading = true;
  try {
    const data = message ? null : await api('resources?' + new URLSearchParams({id:ctx.id, since:ctx.updated}));
    if (modal !== ctx || managerState !== 'running') return;
    if (data?.updated && ctx.updated === data.updated) return;
    ctx.message = message || (data?.updated ? '' : '正在等待资源列表…');
    ctx.rows = data?.rows || [];
    ctx.total = data?.total || 0;
    ctx.updated = data?.updated || '';
    ctx.page = 0;
    const protocols = [...new Set(ctx.rows.map(row => row.protocol))].sort();
    setOptions(ctx.form.elements.protocol, [['', '全部'], ...protocols.map(p => [p, p.toUpperCase()])]);
    modalError(ctx);
    renderResources(ctx);
  } catch (error) {
    if (modal === ctx) {
      ctx.rows = []; ctx.updated = ''; ctx.message = '暂时无法读取资源。';
      renderResources(ctx); modalError(ctx, error.message);
    }
  } finally { ctx.loading = false; }
}

const resourceFields = Object.entries({
  name:'名称', description:'描述', note:'备注', group_name:'分组', group_description:'分组描述'
});

function renderResources(ctx) {
  const fields = ctx.form.elements;
  const query = fields.query.value.trim().toLowerCase(), protocol = fields.protocol.value;
  const port = fields.port.valueAsNumber;
  const rows = ctx.rows.filter(row =>
    (!query || row.target.toLowerCase().includes(query) || resourceFields.some(([key]) => row[key]?.toLowerCase().includes(query))) &&
    (!protocol || protocol === row.protocol) &&
    (Number.isNaN(port) || (row.protocol !== 'icmp' && port >= row.port_min && port <= row.port_max)));
  const size = 50, start = ctx.page * size;
  const summary = ctx.total > ctx.rows.length ? ' · 仅在前 ' + ctx.rows.length + ' 条中筛选' : '';
  $('resourceInfo').textContent = ctx.message || (ctx.updated ?
    '共 ' + ctx.total + ' 条' + summary + ' · 匹配 ' + rows.length + ' 条 · 更新于 ' + new Date(ctx.updated).toLocaleString() : '正在读取资源…');
  const table = $('resourceTable'), pages = $('resourcePages');
  table.replaceChildren(); pages.replaceChildren();
  if (!rows.length) return;
  const body = rows.slice(start, start + size).map(row => {
    const target = escapeHTML(row.target);
    const ports = row.protocol === 'icmp' ? '—' : row.port_min === row.port_max ? row.port_min : row.port_min + '–' + row.port_max;
    const details = resourceFields.filter(([key]) => row[key])
      .map(([key, label]) => label + '　' + escapeHTML(row[key])).join('<br>') || '—';
    return '<tr><td><button type="button" class="path-copy mono" title="复制目标地址" data-action="copy" data-copy="' +
      target + '">' + target + icons.copy + '</button></td><td>' + escapeHTML(row.protocol.toUpperCase()) +
      '</td><td class="mono">' + ports + '</td><td>' + details + '</td></tr>';
  }).join('');
  table.innerHTML = '<table><thead><tr><th>目标地址</th><th>协议</th><th>端口</th><th>资源说明</th></tr></thead><tbody>' + body + '</tbody></table>';
  table.scrollTop = 0;
  if (rows.length <= size) return;
  function pageButton(label, delta, disabled) {
    const control = node('button', label, 'btn btn-outline btn-sm');
    control.type = 'button'; control.disabled = disabled;
    control.onclick = () => { ctx.page += delta; renderResources(ctx); };
    return control;
  }
  pages.append(pageButton('上一页', -1, start === 0), node('span', (ctx.page + 1) + ' / ' + Math.ceil(rows.length / size)),
    pageButton('下一页', 1, start + size >= rows.length));
}

function registerConnection() {
  const context = openModal({
    type:'register', title:'登记客户连接', submitLabel:'登记连接',
    body: field('客户 YAML 文件的完整路径', input('config', '', 'required autofocus placeholder="例如 D:\\tinyrill\\customer-a.yaml"')) +
      field('加入连接组', '<select class="field-select mono" name="group" id="registerGroup"></select>') +
      check('migrate', '迁移并接管，保留原代理端口') +
      check('auto_connect', '管理端启动时自动连接', true),
    submit: async current => {
      const fields = current.form.elements;
      const result = await command('register', 'connections', {config:fields.config.value.trim(), group:fields.group.value, migrate:fields.migrate.checked, auto_connect:fields.auto_connect.checked});
      toast('已登记连接 ' + result.id);
    }
  });
  setOptions($('registerGroup'), snapshot.groups.map(group => [group.config.id, group.config.id + ' (' + (group.config.listen.socks5 || group.config.listen.http || '已关闭') + ')']), 'default');
  context.form.elements.migrate.addEventListener('change', event => {
    $('registerGroup').disabled = event.target.checked;
  });
}
function selectedMembers(context) {
  return [...context.form.querySelectorAll('[name="member"]:checked')].map(control => control.value);
}
function targetChoices(context) {
  return [...selectedMembers(context).map(id => [id, id]), ['DIRECT', '直连（DIRECT）'], ['REJECT', '拒绝（REJECT）']];
}
function updateTargets(context) {
  const choices = targetChoices(context);
  let changed = false;
  const defaultSelect = context.form.elements.default;
  if (!choices.some(([value]) => value === defaultSelect.value)) {
    changed = true; setOptions(defaultSelect, choices, 'REJECT');
  } else setOptions(defaultSelect, choices);
  for (const rule of context.rules) {
    if (!choices.some(([value]) => value === rule.target)) { rule.target = 'REJECT'; changed = true; }
  }
  setOptions($('newRuleTarget'), choices);
  renderRuleList(context);
  if (changed) $('targetNote').hidden = false;
}
function ruleKind(rule) {
  return rule.domain_suffix ? 'domain_suffix' : rule.cidr ? 'cidr' : rule.domain || (!rule.ports?.length && !rule.protocol) ? 'domain' : 'ports';
}
function parsePorts(value) {
  if (!value.trim()) return [];
  const parts = value.split(',').map(part => part.trim());
  if (parts.some(part => !/^\d+$/.test(part) || Number(part) < 1 || Number(part) > 65535)) throw Error('端口必须为 1–65535 的整数，以逗号分隔。');
  return [...new Set(parts.map(Number))];
}
function renderRuleList(context) {
  const list = $('ruleList'); list.replaceChildren();
  if (!context.rules.length) { list.append(node('div', '暂无自定义规则，所有流量将走默认出口。', 'rule-empty')); return; }
  context.rules.forEach((rule, index) => {
    const root = node('div');
    root.innerHTML = `<div class="rule-summary mono"><button type="button" class="rule-summary-text" data-rule-action="edit" title="编辑规则的匹配条件、端口和顺序">${escapeHTML(rule.name ? rule.name + ' · ' : '')}${escapeHTML(ruleDescription(rule))} → ${escapeHTML(rule.target)}</button><button type="button" class="btn-danger-ghost rule-remove" data-rule-action="remove">移除</button></div>`;
    if (context.editingRule === index) {
      const editor = node('div', undefined, 'rule-edit-fields');
      editor.innerHTML = `${field('规则名称（可选）', '<input class="field-input mono" data-field="name">')}
        <div class="form-grid">${field('匹配方式', '<select class="field-select" data-field="type"></select>')}${field('地址条件', '<input class="field-input mono" data-field="value">')}</div>
        <div class="form-grid">${field('端口', '<input class="field-input mono" data-field="ports" placeholder="80,443；留空不限">')}${field('转发目标', '<select class="field-select mono" data-field="target"></select>')}</div>
        ${field('传输协议', '<select class="field-select" data-field="protocol"></select>')}
        <div class="rule-edit-actions"><button type="button" class="btn btn-ghost btn-sm" data-rule-action="up" ${index === 0 ? 'disabled' : ''}>上移</button><button type="button" class="btn btn-ghost btn-sm" data-rule-action="down" ${index === context.rules.length - 1 ? 'disabled' : ''}>下移</button><button type="button" class="btn btn-outline btn-sm" data-rule-action="edit">收起</button></div>`;
      const controls = {};
      for (const key of ['name','type','value','ports','target','protocol']) controls[key] = editor.querySelector(`[data-field="${key}"]`);
      controls.name.value = rule.name || '';
      controls.value.value = rule.domain || rule.domain_suffix || rule.cidr || '';
      controls.ports.value = rule.portsText ?? (rule.ports || []).join(',');
      setOptions(controls.type, [['domain','精确域名'],['domain_suffix','域名后缀'],['cidr','IPv4 网段'],['ports','端口或协议']], rule.editKind || ruleKind(rule));
      setOptions(controls.target, targetChoices(context), rule.target);
      setOptions(controls.protocol, protocols, rule.protocol || '');
      const sync = () => {
        rule.name = controls.name.value;
        rule.protocol = controls.protocol.value;
        rule.domain = ''; rule.domain_suffix = ''; rule.cidr = '';
        const kind = controls.type.value;
        if (kind !== 'ports') rule[kind] = controls.value.value;
        rule.editKind = kind;
        rule.portsText = controls.ports.value;
        rule.target = controls.target.value;
        controls.value.disabled = kind === 'ports';
        controls.value.required = kind !== 'ports';
        controls.ports.required = kind === 'ports' && !rule.protocol;
      };
      editor.addEventListener('input', sync); editor.addEventListener('change', sync);
      sync(); root.append(editor);
    }
    root.addEventListener('click', event => {
      const action = event.target.closest('[data-rule-action]')?.dataset.ruleAction;
      if (!action) return;
      if (action === 'edit') context.editingRule = context.editingRule === index ? -1 : index;
      else if (action === 'remove') { context.rules.splice(index, 1); context.editingRule = -1; }
      else {
        const next = index + (action === 'up' ? -1 : 1);
        if (next < 0 || next >= context.rules.length) return;
        [context.rules[index], context.rules[next]] = [context.rules[next], rule]; context.editingRule = next;
      }
      renderRuleList(context);
    });
    list.append(root);
  });
}
function addQuickRule(context) {
  const match = $('newRuleMatch').value.trim();
  if (!match) { $('newRuleMatch').focus(); return; }
  let number = context.rules.length + 1;
  while (context.rules.some(rule => rule.name === 'rule-' + number)) number++;
  const rule = {name:'rule-' + number, domain:'', domain_suffix:'', cidr:'', ports:[], target:$('newRuleTarget').value};
  if (match.includes('/')) rule.cidr = match;
  else if (match.startsWith('*.')) rule.domain_suffix = match.slice(2);
  else if (/^\d+(\s*,\s*\d+)*$/.test(match)) rule.ports = parsePorts(match);
  else rule.domain = match;
  context.rules.push(rule); $('newRuleMatch').value = ''; renderRuleList(context);
}
function suggestedGroupAddress() {
  const used = new Set(snapshot.groups.flatMap(group => Object.values(group.config.listen)));
  let port = 39902 + snapshot.groups.length;
  while (port < 65535 && used.has('127.0.0.1:' + port)) port++;
  return '127.0.0.1:' + port;
}
function editGroup(id) {
  const group = id ? snapshot.groups.find(item => item.config.id === id)?.config : {id:'', listen:{socks5:suggestedGroupAddress(), http:''}, members:[], rules:[], default:'REJECT', disabled:false};
  if (!group) throw Error('此连接组已被移除，请刷新状态。');
  const context = openModal({
    type:'group', title: id ? '编辑连接组 · ' + id : '新建连接组', rules:structuredClone(group.rules || []), editingRule:-1,
    body: field('连接组名称', input('id', group.id, 'required placeholder="例如 prod-group" ' + (id ? 'readonly' : 'autofocus'))) +
      `<div class="form-grid">${field('SOCKS5 监听地址', input('socks5', group.listen.socks5))}${field('HTTP 监听地址（留空关闭）', input('http', group.listen.http, 'placeholder="已关闭"'))}</div>` +
      `<div class="form-field"><span class="form-label">成员连接</span><div class="member-options">${snapshot.connections.map(connection => `<label class="check-row mono"><input type="checkbox" name="member" value="${escapeHTML(connection.config.id)}" ${(group.members || []).includes(connection.config.id) ? 'checked' : ''}><span>${escapeHTML(connection.config.id)}</span></label>`).join('') || '<span class="field-help">请先登记客户连接。</span>'}</div></div>` +
      field('默认出口连接', '<select class="field-select mono" name="default"></select>') +
      '<p class="field-help" id="targetNote" role="status" hidden>已将指向被取消成员的目标改为拒绝（REJECT），请检查后保存。</p>' +
      '<div class="form-field"><span class="form-label">分流规则（按顺序匹配）</span><div class="rules-list" id="ruleList"></div><div class="rule-add"><input class="field-input mono" id="newRuleMatch" placeholder="CIDR 如 10.200.0.0/16" title="可填写 IPv4 网段、域名、*.域名后缀或逗号分隔的端口"><select class="field-select mono" id="newRuleTarget" aria-label="新规则的目标连接"></select><button type="button" class="btn btn-outline" id="addRule">添加</button></div></div>',
    submit: async current => {
      const fields = current.form.elements;
      const rules = current.rules.map((rule, index) => {
        const kind = rule.editKind || ruleKind(rule);
        const result = {protocol:rule.protocol || '', name:(rule.name || '').trim(), domain:'', domain_suffix:'', cidr:'', ports:parsePorts(rule.portsText ?? (rule.ports || []).join(',')), target:rule.target};
        if (kind !== 'ports') result[kind] = (rule[kind] || '').trim();
        if (kind !== 'ports' && !result[kind]) throw Error('规则 ' + (index + 1) + ' 需要填写地址条件。');
        if (kind === 'ports' && !result.ports.length && !result.protocol) throw Error('规则 ' + (index + 1) + ' 需要至少一个端口。');
        return result;
      });
      await command('group:' + fields.id.value, 'groups', {id:fields.id.value.trim(), listen:{socks5:fields.socks5.value.trim(), http:fields.http.value.trim()}, members:selectedMembers(current), rules, default:fields.default.value, disabled:group.disabled});
      toast('连接组已保存，请查看入口状态。');
    }
  });
  setOptions(context.form.elements.default, targetChoices(context), group.default || 'REJECT');
  setOptions($('newRuleTarget'), targetChoices(context));
  renderRuleList(context);
  context.form.querySelectorAll('[name="member"]').forEach(control => control.addEventListener('change', () => updateTargets(context)));
  $('addRule').addEventListener('click', () => { try { addQuickRule(context); modalError(context); } catch (error) { modalError(context, error.message); } });
}

function challengeKey(challenge) {
  return JSON.stringify([challenge.meta.customer, challenge.meta.generation, challenge.meta.id]);
}
function timeText(value) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return String(value || '');
  const pad = number => String(number).padStart(2, '0');
  return `${date.getFullYear()}/${pad(date.getMonth() + 1)}/${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}
function showAuthWaiting(context, message) {
  if (modal !== context) return;
  context.challenge = null; context.points = [];
  $('authContent').replaceChildren(node('p', message, 'field-help'));
  syncModal(context);
}
function openAuth(id) {
  const context = openModal({
    type:'auth', id, challenge:null, points:[], authLoading:false, consumedKey:'',
    title:'完成认证 · ' + id, submitLabel:'提交认证',
    body:'<div id="authContent"><p class="field-help">正在读取认证请求…</p></div>',
    submit:submitAuth
  });
  updateAuth(context);
}
function renderPoints(context) {
  if (modal !== context || !context.challenge || context.challenge.kind !== 'click-captcha') return;
  const image = $('captchaImage'), overlay = $('captchaPoints');
  if (!image || !overlay) return;
  overlay.replaceChildren();
  if (!image.naturalWidth || !image.naturalHeight) return;
  context.points.forEach((point, index) => {
    const x = point.x / image.naturalWidth * 100 + '%', y = point.y / image.naturalHeight * 100 + '%';
    const circle = document.createElementNS('http://www.w3.org/2000/svg', 'circle');
    circle.setAttribute('cx', x); circle.setAttribute('cy', y); circle.setAttribute('r', '11'); circle.setAttribute('class', 'captcha-point');
    const number = document.createElementNS('http://www.w3.org/2000/svg', 'text');
    number.setAttribute('x', x); number.setAttribute('y', y); number.setAttribute('class', 'captcha-number'); number.textContent = String(index + 1);
    overlay.append(circle, number);
  });
  $('pointCount').textContent = '已选择 ' + context.points.length + ' 个点，请按图片要求的顺序点击。';
}
function renderChallenge(context, challenge) {
  context.challenge = challenge; context.points = [];
  const click = challenge.kind === 'click-captcha';
  const secret = challenge.kind === 'secret';
  const label = secret ? '密码' : ['sms', 'totp', 'text-captcha'].includes(challenge.kind) ? '验证码' : '认证响应';
  $('authContent').innerHTML = `<p class="field-help">会话 ${escapeHTML(challenge.meta.generation)} · 有效至 ${escapeHTML(timeText(challenge.meta.expires))}</p>
    <p class="auth-message">${escapeHTML(challenge.message)}</p>
    ${challenge.image ? `<div class="auth-image-wrap${click ? ' clickable' : ''}"><img id="captchaImage" alt="${click ? '请按照认证提示点选图片' : '图片验证码'}"><svg class="captcha-points" id="captchaPoints" aria-hidden="true"></svg></div>` : ''}
    ${click ? '<p class="field-help" id="pointCount">请按图片要求的顺序点击。</p><div class="auth-actions"><button type="button" class="btn btn-outline btn-sm" id="undoPoint">撤销最后一点</button><button type="button" class="btn btn-outline btn-sm" id="refreshCaptcha">换一张图片</button></div>' : field(label, `<input class="field-input" id="authValue" type="${secret ? 'password' : 'text'}" maxlength="4096" autocomplete="off" autocapitalize="off" spellcheck="false" ${secret ? '' : 'required'}>`, secret ? '按认证提示填写；证书密码为空时可直接提交。' : '')}
    <a class="auth-link" id="authLink" target="_blank" rel="noopener noreferrer" hidden>打开外部认证页面</a>
    ${challenge.can_skip_secondary_auth ? check('skip_secondary_auth', '跳过之后的二次认证') : ''}`;
  if (challenge.url) {
    try {
      const link = new URL(challenge.url);
      if (link.protocol === 'https:' && !link.username && !link.password) {
        $('authLink').href = link.href; $('authLink').hidden = false;
      }
    } catch { /* Invalid or non-HTTPS authentication links are not activated. */ }
  }
  if (challenge.image) {
    const image = $('captchaImage');
    image.addEventListener('load', () => renderPoints(context));
    image.addEventListener('error', () => modalError(context, '验证码图片无法显示，请刷新验证码或重新连接。'));
    const mime = challenge.image.startsWith('/9j/') ? 'image/jpeg' : challenge.image.startsWith('R0lG') ? 'image/gif' : 'image/png';
    image.src = 'data:' + mime + ';base64,' + challenge.image;
    if (click) image.addEventListener('click', event => {
      if (context.busy || modal !== context || context.points.length >= 16) return;
      const rect = image.getBoundingClientRect();
      if (!image.naturalWidth || !image.naturalHeight || !rect.width || !rect.height) return;
      context.points.push({
        x:Math.min(image.naturalWidth - 1, Math.max(0, Math.floor((event.clientX - rect.left) * image.naturalWidth / rect.width))),
        y:Math.min(image.naturalHeight - 1, Math.max(0, Math.floor((event.clientY - rect.top) * image.naturalHeight / rect.height)))
      });
      renderPoints(context);
    });
  }
  if (click) {
    $('undoPoint').addEventListener('click', () => { context.points.pop(); renderPoints(context); });
    $('refreshCaptcha').addEventListener('click', () => submitModal(context, true));
  }
  modalError(context); syncModal(context);
  $('authValue')?.focus();
}
async function updateAuth(context) {
  if (modal !== context || context.busy || context.authLoading) return;
  context.authLoading = true;
  try {
    const challenge = await api('auth?id=' + encodeURIComponent(context.id));
    if (modal !== context || context.busy) return;
    if (challenge && challengeKey(challenge) !== context.consumedKey) {
      if (!context.challenge || challengeKey(context.challenge) !== challengeKey(challenge)) renderChallenge(context, challenge);
      return;
    }
    const connection = snapshot.connections.find(item => item.config.id === context.id);
    if (connection?.status.state === 'ready') {
      $('modalBackdrop').close(); toast(context.id + ' 已就绪');
    } else {
      const state = connection?.status.state;
      const message = connection ? connection.error || '当前状态：' + (states[state] || state) + (['stopped', 'failed'].includes(state) ? '。可关闭窗口，检查连接日志后重新连接。' : '。等待后续认证请求。') : '此连接已被移除。';
      showAuthWaiting(context, message);
    }
  } catch (error) { modalError(context, error.message); }
  finally { context.authLoading = false; }
}
async function submitAuth(context, refreshCaptcha) {
  const challenge = context.challenge;
  if (!challenge) return false;
  if (Date.now() >= new Date(challenge.meta.expires).getTime()) throw Error('认证请求已过期，请等待新的请求或重新连接。');
  const image = $('captchaImage');
  const value = $('authValue')?.value || '';
  if (!refreshCaptcha && challenge.kind === 'click-captcha' && (!context.points.length || !image?.naturalWidth)) throw Error('请先按要求点选验证码图片。');
  if (challenge.kind !== 'click-captcha' && challenge.kind !== 'secret' && !value.trim()) throw Error('请填写认证响应。');
  // Keep the original metadata, including the full-precision expiry, unchanged.
  await api('auth', {response:{meta:challenge.meta, value:challenge.kind === 'secret' ? value : value.trim(), click:{points:context.points, width:image?.naturalWidth || 0, height:image?.naturalHeight || 0}, skip_secondary_auth:context.form.elements.skip_secondary_auth?.checked || false}, refresh:refreshCaptcha});
  context.consumedKey = challengeKey(challenge);
  showAuthWaiting(context, refreshCaptcha ? '已请求新验证码，请稍候…' : '认证内容已提交，正在等待连接状态或下一步认证…');
  await refresh(true);
  return false;
}

function logKey() { return JSON.stringify([$('logConnSelect').value, $('logGroupSelect').value]); }
function errorLog(record) {
  return /(?:(?:^|[^a-z])(?:fail(?:ed|ure)?|error|timeout|timed out|denied|refused|unavailable|expired|invalid|unreachable|rejected)(?=$|[^a-z])|失败|错误|超时|拒绝|不可用)/i.test(record.message || '');
}
function visibleLogs() { return logFilter === 'error' ? logRecords.filter(errorLog) : logRecords; }
function renderLogs() {
  const records = visibleLogs();
  const description = [$('logConnSelect').value || '全部连接', $('logGroupSelect').value || '全部连接组'].join(' · ');
  $('logSummaryBar').textContent = description + ' · 共 ' + records.length + ' 条';
  const signature = JSON.stringify([records, logFilter, logsLoaded]);
  if (signature === renderedLogs) return;
  renderedLogs = signature;
  const root = $('logsBody');
  root.innerHTML = records.map(record => {
    const route = [record.source, record.protocol, record.process, record.system_rule, record.group, record.rule].filter(Boolean).join(' / ') || '—';
    return `<div class="log-line"><span class="log-ts">${escapeHTML(timeText(record.at))}</span><span><span class="log-tag" title="${escapeHTML(record.connection || '后台管理')}">${escapeHTML(record.connection || '后台管理')}</span></span><span class="log-route" title="${escapeHTML(route)}">${escapeHTML(route)}</span><span class="log-target" title="${escapeHTML(record.target || '—')}">${escapeHTML(record.target || '—')}</span><span class="${errorLog(record) ? 'log-msg-err' : /\b(?:ready|listening|opened)\b/.test(record.message) ? 'log-msg-ok' : 'log-msg-info'}">${escapeHTML(record.message)}</span></div>`;
  }).join('') || `<div class="log-empty">${!logsLoaded ? '正在加载日志…' : '暂无匹配的日志记录'}</div>`;
}
async function loadLogs(force = false) {
  const key = logKey();
  if (logRequest?.key === key) { if (!force) return logRequest.promise; await logRequest.promise; }
  if (key !== logSelection) {
    logSelection = key; logRecords = []; logsLoaded = false; renderedLogs = '';
    $('logError').hidden = true; renderLogs();
  }
  const number = ++logRequestNumber;
  const promise = (async () => {
    try {
      const query = new URLSearchParams({connection:$('logConnSelect').value, group:$('logGroupSelect').value});
      const records = await api('logs?' + query);
      if (number !== logRequestNumber || key !== logKey()) return;
      if (records !== null && !Array.isArray(records)) throw Error('管理器日志格式不正确。');
      logRecords = (records || []).slice().sort((a,b) => b.sequence - a.sequence); logsLoaded = true;
      $('logError').hidden = true; renderLogs();
    } catch (error) {
      if (number !== logRequestNumber || key !== logKey()) return;
      $('logError').textContent = error.message + (logsLoaded ? ' 当前显示上次读取的日志。' : '');
      $('logError').hidden = false;
      if (!logsLoaded) $('logsBody').replaceChildren(node('div', '日志暂时无法加载', 'empty-state'));
    }
  })();
  logRequest = {key, promise};
  try { await promise; } finally { if (logRequest?.promise === promise) logRequest = null; }
}
function logsText(records) {
  return records.map(record => [timeText(record.at), record.source, record.protocol, record.process, record.system_rule, record.connection && '连接=' + record.connection, record.group && '组=' + record.group, record.rule && '规则=' + record.rule, record.target && '目标=' + record.target, record.message].filter(Boolean).join('  ')).join('\n');
}

async function handleAction(control) {
  const {action, id} = control.dataset;
  switch (action) {
    case 'view': switchView(control.dataset.view); break;
    case 'theme': setTheme(document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark'); break;
    case 'refresh': await refresh(true); if (currentView === 'logs') await loadLogs(true); break;
    case 'register': registerConnection(); break;
    case 'tun-edit': editTUN(); break;
    case 'tun-install': confirmAction('安装系统服务', '安装程序将校验 Wintun 官方压缩包，将服务副本保存到 Program Files，并请求 Windows 管理员授权。安装后仍需手动开启接管。', '安装', () => command('tun', 'tun', {action:'install'})); break;
    case 'tun-uninstall':
      if (snapshot.tun.config.enabled) throw Error('请先在编辑设置中取消“随管理器启动系统接管”。');
      confirmAction('卸载系统服务', 'Windows 将请求管理员授权以移除 tinyrill 的服务和服务目录。客户配置、代理入口及共享的 Wintun 驱动会保留。', '卸载', () => command('tun', 'tun', {action:'uninstall'})); break;
    case 'tun-start': confirmAction('开启系统接管', (snapshot.tun.service && !snapshot.tun.service.installed ? '首次启用将安装 Windows 系统服务，需要管理员授权。' : '') + '默认组为 ' + snapshot.tun.config.default_group + '。开启后，未设置代理的应用和 VPN 网关也会按系统规则分流，请先确认各组默认出口。', '开启', () => command('tun', 'tun', {action:'start'})); break;
    case 'tun-stop': await command('tun', 'tun', {action:'stop'}); break;
    case 'tun-recover': await command('tun', 'tun', {action:'recover'}); break;
    case 'group-new': editGroup(); break;
    case 'group-edit': editGroup(id); break;
    case 'show-groups': switchView('groups'); break;
    case 'connection-settings': await editSettings(id); break;
    case 'connection-resources': openResources(id); break;
    case 'connection-start': await connectionAction(id, 'start'); break;
    case 'connection-stop': await connectionAction(id, 'stop'); break;
    case 'connection-restart': await connectionAction(id, 'restart'); break;
    case 'connection-remove': confirmAction('移除连接登记', {before:'确定移除「', name:id, after:'」的登记吗？本地 YAML 配置文件不会被删除。'}, '移除', async () => { await connectionAction(id, 'remove'); toast('已移除 ' + id); }); break;
    case 'stop-all': await connectionAction('all', 'stop'); toast('已停止全部连接'); break;
    case 'group-start': await groupAction(id, 'start'); break;
    case 'group-stop': await groupAction(id, 'stop'); break;
    case 'group-remove': confirmAction('移除连接组', {before:'确定移除连接组「', name:id, after:'」吗？该组代理入口将停止监听。'}, '移除', () => groupAction(id, 'remove')); break;
    case 'auth': openAuth(id); break;
    case 'connection-logs': $('logConnSelect').value = id; $('logGroupSelect').value = ''; switchView('logs'); break;
    case 'group-logs': $('logConnSelect').value = ''; $('logGroupSelect').value = id; switchView('logs'); break;
    case 'copy': await copyText(control.dataset.copy); break;
    case 'refresh-logs': await loadLogs(true); break;
    case 'log-filter':
      logFilter = control.dataset.filter;
      document.querySelectorAll('[data-action="log-filter"]').forEach(item => { item.classList.toggle('active', item === control); item.setAttribute('aria-pressed', String(item === control)); });
      renderLogs(); break;
    case 'copy-logs': {
      const records = await api('logs');
      if (!records?.length) { toast('当前没有可复制的日志'); break; }
      await copyText(logsText(records.slice().sort((a,b) => b.sequence - a.sequence))); break;
    }
    case 'stop-manager':
      confirmAction('停止后台管理', '所有组入口将关闭，全部连接将断开，Windows 托盘也会退出。确定继续吗？', '确认停止', async () => {
        await api('stop', {});
        stopRequested = true; managerState = 'stopping'; syncControls();
        $('daemonText').textContent = '正在停止'; $('daemonDot').className = 'status-dot dot-connecting';
        $('daemonText').parentElement.title = '正在停止后台管理器';
        showNotice('停止请求已接受，后台正在关闭连接和组入口。下方保留停止前最后一次读取的状态。');
      }); break;
  }
}
document.addEventListener('click', event => {
  const control = event.target.closest('button[data-action]');
  if (!control || control.disabled) return;
  handleAction(control).catch(error => toast(error.message, true));
});
document.addEventListener('change', async event => {
  const control = event.target;
  if (!control.matches('input[data-action="auto-connect"]')) return;
  const enabled = control.checked, id = control.dataset.id;
  // Until the server confirms the change, retain the last reported value.
  control.checked = !!snapshot.connections.find(connection => connection.config.id === id)?.config.auto_connect;
  try { await connectionAction(id, 'auto-connect', {auto_connect:enabled}); }
  catch (error) { toast(error.message, true); }
});
$('logConnSelect').addEventListener('change', () => loadLogs());
$('logGroupSelect').addEventListener('change', () => loadLogs());
let savedTheme = 'light';
try { if (localStorage.getItem('tinyrill-theme') === 'dark') savedTheme = 'dark'; } catch { /* Use the default theme. */ }
setTheme(savedTheme); syncControls();
refresh().then(() => { if (initialConnection && managerState === 'running') openAuth(initialConnection); });
function poll() {
  if (document.visibilityState !== 'visible' || (stopRequested && managerState === 'offline')) return;
  refresh();
  if (!stopRequested && currentView === 'logs') loadLogs();
}
setInterval(poll, 2500);
document.addEventListener('visibilitychange', poll);
