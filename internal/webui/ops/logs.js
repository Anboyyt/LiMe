// 日志与播放记录页
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, api, esc, fmtTicks, rt, state, toast } from './core.js';

// ---------- 日志 ----------
// 过滤（级别/功能/关键词）全部交给服务端 /web/api/logs 的查询参数，面板不再
// 拉 1000 条到浏览器里再过滤；「自动跟随」用 after 做增量拉取，只取新日志。

export function logsURL(extra) {
  const p = new URLSearchParams();
  p.set('limit', String((extra && extra.limit) || 1000));
  if (state.logLevel) p.set('level', state.logLevel);
  if (state.logComponent) p.set('component', state.logComponent);
  const q = (state.logQuery || '').trim();
  if (q) p.set('q', q);
  if (extra && extra.after) p.set('after', extra.after);
  return '/web/api/logs?' + p.toString();
}

export function logHasFilter() {
  return !!(state.logLevel || state.logComponent || (state.logQuery || '').trim());
}

export function logRowHTML(e) {
  const attrs = Object.entries(e.Attrs || {}).map(([k, v]) => `${k}=${v}`).join(' ');
  return `<tr>
    <td class="muted" style="white-space:nowrap">${e.Time ? new Date(e.Time).toLocaleString('zh-CN', { hour12: false }) : '—'}</td>
    <td>${esc(e.Level || '')}</td>
    <td>${esc(e.Message || '')}${attrs ? `<div class="muted" style="font-size:11px;word-break:break-all">${esc(attrs)}</div>` : ''}</td>
  </tr>`;
}

export function setLogFollowBtn(btn) {
  const b = btn || $('#logFollowBtn');
  if (!b) return;
  b.textContent = `自动跟随：${state.logFollow ? '开' : '关'}`;
  b.classList.toggle('primary', !!state.logFollow);
}

export function stopLogFollow() {
  if (rt.logFollowTimer) clearInterval(rt.logFollowTimer);
  rt.logFollowTimer = null;
  setLogFollowBtn();
}

export function startLogFollow() {
  if (rt.logFollowTimer) clearInterval(rt.logFollowTimer);
  rt.logFollowTimer = null;
  if (!state.logFollow || !document.getElementById('logBody')) return;
  rt.logFollowTimer = setInterval(logFollowTick, 2000);
}

export function paintLogRows() {
  const tbody = $('#logBody');
  if (!tbody) return;
  const list = state.logs || [];
  tbody.innerHTML = list.map(logRowHTML).join('') ||
    `<tr><td colspan="3" class="muted">${logHasFilter() ? '没有匹配的日志' : '还没有日志'}</td></tr>`;
  const counter = $('#logCount');
  if (counter) counter.textContent = `${list.length} 条`;
}

// 过滤条件变了只重拉表体，不重建上方控件（打字时输入框焦点、下拉选择都保留）。
export async function reloadLogRows() {
  if (!document.getElementById('logBody')) return;
  const seq = ++rt.logFetchSeq;
  try {
    const data = await api(logsURL());
    if (seq !== rt.logFetchSeq || !document.getElementById('logBody')) return;
    state.logs = data.Entries || [];
    state.logLevelNow = data.Level || '';
    state.logDebugUntil = data.DebugUntil || 0;
    paintLogRows();
  } catch (e) {
    if (e && !e.stale) toast(e.message || '加载日志失败', true);
  }
}

// 自动跟随即「追新」：每 2 秒用最后一条的 Time 增量拉，新日志插到表格最前面。
// 用户往上翻看旧日志（不在顶部）时把新增行的高度补进 scrollTop，画面不跳。
export async function logFollowTick() {
  if (!state.logFollow || document.hidden) return;
  const body = $('#logBody');
  if (!body || !body.isConnected) return;
  const list = state.logs || [];
  const newest = list.length ? (list[0].Time || '') : '';
  try {
    const data = await api(logsURL({ limit: 200, after: newest }));
    const fresh = data.Entries || [];
    if (!fresh.length || !body.isConnected) return;
    const view = $('#view');
    const beforeH = view ? view.scrollHeight : 0;
    const beforeTop = view ? view.scrollTop : 0;
    const empty = body.querySelector('td[colspan="3"]');
    if (empty) empty.remove();
    body.insertAdjacentHTML('afterbegin', fresh.map(logRowHTML).join(''));
    while (body.rows.length > 1000) body.deleteRow(body.rows.length - 1);
    state.logs = fresh.concat(list).slice(0, 1000);
    if (view && beforeTop > 8) {
      view.scrollTop = beforeTop + (view.scrollHeight - beforeH);
    }
    const counter = $('#logCount');
    if (counter) counter.textContent = `${state.logs.length} 条`;
  } catch (e) {
    // 跟随失败不打扰用户，下一轮再试。
  }
}

export async function renderLogs() {
  $('#crumb').textContent = '日志';
  // 组件下拉的候选来自一次未过滤的全量列表，只在进入页面时取一次（刷新按钮会重置）。
  const [data, base] = await Promise.all([
    api(logsURL()),
    state.logComponents ? Promise.resolve(null) : api('/web/api/logs?limit=1000'),
  ]);
  state.logs = data.Entries || [];
  state.logLevelNow = data.Level || '';
  state.logDebugUntil = data.DebugUntil || 0;
  const baseEntries = (base && base.Entries) || [];
  state.logComponents = base
    ? [...new Set(baseEntries.map((e) => (e.Attrs && e.Attrs.component) || '').filter(Boolean))].sort()
    : state.logComponents;

  const levels = ['', 'DEBUG', 'INFO', 'WARN', 'ERROR'];
  const opts = levels.map((v) =>
    `<option value="${v}" ${(state.logLevel || '') === v ? 'selected' : ''}>${v || '全部级别'}</option>`
  ).join('');
  const compOpts = ['', ...state.logComponents].map((v) =>
    `<option value="${v}" ${(state.logComponent || '') === v ? 'selected' : ''}>${v || '全部功能'}</option>`
  ).join('');

  $('#view').innerHTML = `<div class="panel">
    <h3>运行日志（最近 1000 条，当前级别 ${esc(state.logLevelNow || 'INFO')}）</h3>
    <div class="row" style="margin-bottom:10px">
      <select id="logLevel" style="max-width:130px">${opts}</select>
      <select id="logComponent" style="max-width:150px">${compOpts}</select>
      <input id="logSearch" placeholder="搜索关键词" style="max-width:220px" value="${esc(state.logQuery || '')}">
      <button data-action="refresh-logs">刷新</button>
      <button id="logFollowBtn" data-action="toggle-log-follow">自动跟随：${state.logFollow ? '开' : '关'}</button>
      <button data-action="export-logs">下载诊断包</button>
      <button data-action="enable-debug-logs">诊断模式 30 分钟</button>
      <button data-action="disable-debug-logs">关闭诊断</button>
      <span class="muted" id="logCount"></span>
    </div>
    <table>
      <thead><tr><th>时间</th><th>级别</th><th>内容</th></tr></thead>
      <tbody id="logBody"></tbody>
    </table>
    <p class="muted" style="margin:8px 0 0">诊断包包含日志、版本、脱敏配置和任务状态；日志文件在 ${esc(data.LogDir || '/data/logs')}，重启后仍保留。</p>
  </div>`;
  setLogFollowBtn();
  paintLogRows();
  if (state.logFollow) startLogFollow();
}

// ---------- 播放记录 ----------
export async function renderHistory() {
  $('#crumb').textContent = '播放记录';
  const list = await api('/web/api/playback-history?limit=300');
  const label = { start: '开始', pause: '暂停', unpause: '继续', stop: '停止' };
  const rows = (list || []).map((h) => `
    <tr>
      <td class="muted" style="white-space:nowrap">${h.CreatedAt ? new Date(h.CreatedAt * 1000).toLocaleString('zh-CN', { hour12: false }) : '—'}</td>
      <td>${esc(h.UserName || '—')}</td>
      <td>${esc(h.DeviceName || '—')}</td>
      <td>${esc(h.ItemName || '—')}<div class="muted" style="font-size:11px">${esc(h.ItemType || '')}</div></td>
      <td>${esc(label[h.Event] || h.Event)}</td>
      <td>${h.PositionTicks ? fmtTicks(h.PositionTicks) : '—'}</td>
      <td style="white-space:nowrap"><button data-action="delete-history" data-id="${h.Id}">删除</button></td>
    </tr>`).join('') || '<tr><td colspan="7" class="muted">最近一周没有播放记录</td></tr>';

  $('#view').innerHTML = `<div class="panel">
    <h3>播放记录（最近 7 天，最多 300 条）</h3>
    <div class="row" style="margin-bottom:10px">
      <button class="danger" data-action="clear-history" ${list && list.length ? '' : 'disabled'}>清空全部</button>
      <span class="muted">只删除记录，不影响观看进度和已看状态</span>
    </div>
    <table>
      <thead><tr><th>时间</th><th>用户</th><th>设备</th><th>条目</th><th>事件</th><th>进度</th><th></th></tr></thead>
      <tbody>${rows}</tbody>
    </table>
  </div>`;
}