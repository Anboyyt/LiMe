// API Key 管理
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, api, esc, state } from './core.js';
import { relTime } from './users.js';

// ---------- API Key ----------
export function shortKey(token) {
  const s = String(token || '');
  return s.length > 12 ? `${s.slice(0, 6)}…${s.slice(-4)}` : s;
}

export function keyExpiryCell(k) {
  if (!k.ExpiresAt) return '<span class="muted">永久</span>';
  const t = new Date(k.ExpiresAt).getTime();
  if (!Number.isFinite(t)) return '<span class="muted">—</span>';
  if (t <= Date.now()) return '<span class="badge warn">已过期</span>';
  return `<span class="muted">${new Date(t).toLocaleDateString('zh-CN')}</span>`;
}

export function keyOwner() {
  const id = $('#keyUser') ? $('#keyUser').value : '';
  return (state.keyUsers || []).find((u) => u.Id === id) || null;
}

export function renderKeyPrivilege() {
  const el = $('#keyPrivilege');
  if (!el) return;
  const u = keyOwner();
  if (!u) {
    el.textContent = '';
    return;
  }
  if (u.IsDisabled) {
    el.innerHTML = '<span class="badge warn">已禁用</span> 该用户的 Key 不会生效。';
  } else if (u.IsAdmin) {
    el.innerHTML = '<span class="badge warn">管理员 · 完全权限</span> 该 Key 可调用管理接口，等同于管理员登录态。';
  } else {
    el.innerHTML = '<span class="badge">普通用户</span> 只能访问该用户可见的媒体库，受分级、并发和播放时段限制。';
  }
}

export async function renderKeys() {
  $('#crumb').textContent = 'API Key';
  let keys;
  let users = [];
  try {
    [keys, users] = await Promise.all([
      api('/Auth/Keys'),
      api('/web/api/users').catch(() => []),
    ]);
  } catch (e) {
    const msg = String(e.message || '');
    const hint = /Forbidden|403/.test(msg) ? '只有管理员可以管理 API Key。' : '加载失败，请检查网络后重试。';
    $('#view').innerHTML = `<div class="empty">${esc(msg)}<br>${hint}</div>`;
    return;
  }
  state.apiKeys = keys || [];
  state.keyUsers = users || [];
  if (!state.keyUsers.length && state.user) {
    state.keyUsers = [{ Id: state.user.Id, Name: state.user.Name, IsAdmin: true, IsDisabled: false }];
  }

  const selfId = state.user ? state.user.Id : '';
  const owners = [...state.keyUsers].sort((a, b) => {
    if ((a.Id === selfId) !== (b.Id === selfId)) return a.Id === selfId ? -1 : 1;
    if (a.IsAdmin !== b.IsAdmin) return a.IsAdmin ? -1 : 1;
    return String(a.Name).localeCompare(String(b.Name), 'zh-CN');
  });
  const ownerOpts = owners.map((u) => {
    const tags = [u.IsAdmin ? '管理员' : '普通用户'];
    if (u.Id === selfId) tags.push('当前');
    if (u.IsDisabled) tags.push('已禁用');
    return `<option value="${esc(u.Id)}" ${u.Id === selfId ? 'selected' : ''} ${u.IsDisabled ? 'disabled' : ''}>${esc(u.Name)}（${esc(tags.join(' · '))}）</option>`;
  }).join('');

  const userMap = new Map((state.keyUsers || []).map((u) => [u.Id, u]));
  const rows = (state.apiKeys || []).map((k) => {
    const owner = userMap.get(k.UserId);
    let role = '<span class="badge">普通用户</span>';
    if (owner && owner.IsDisabled) role = '<span class="badge warn">已禁用</span>';
    else if (owner && owner.IsAdmin) role = '<span class="badge ok">管理员</span>';
    const created = k.DateCreated ? new Date(k.DateCreated) : null;
    const createdText = created && Number.isFinite(created.getTime())
      ? `<span title="${esc(created.toLocaleString('zh-CN', { hour12: false }))}">${esc(relTime(k.DateCreated))}</span>`
      : '—';
    return `<tr>
      <td>${esc(k.AppName)}</td>
      <td>${esc(k.UserName || '—')} ${role}</td>
      <td class="key-token">${esc(shortKey(k.AccessToken))}</td>
      <td>${keyExpiryCell(k)}</td>
      <td class="muted">${createdText}</td>
      <td class="actions">
        <button class="link-btn" data-action="copy-key" data-key="${esc(k.AccessToken)}">复制</button>
        <button class="link-btn" data-action="test-key" data-key="${esc(k.AccessToken)}">测试</button>
        <button class="link-btn" data-action="rotate-key" data-key="${esc(k.AccessToken)}"
          data-app="${esc(k.AppName)}" data-user="${esc(k.UserId)}" data-expires="${esc(k.ExpiresAt || '')}">轮换</button>
        <button class="link-btn danger" data-action="delete-key" data-key="${esc(k.AccessToken)}">删除</button>
      </td>
    </tr>`;
  }).join('') || '<tr><td colspan="6" class="muted">还没有 API Key</td></tr>';

  const created = state.newKey;
  state.newKey = null;
  const createdPanel = created ? `
    <div class="key-created">
      <div>
        <b>已生成：${esc(created.AppName)}</b>
        <span class="muted">归属 ${esc(created.UserName || '')} · ${created.ExpiresAt
          ? '到期 ' + esc(new Date(created.ExpiresAt).toLocaleString('zh-CN', { hour12: false }))
          : '永久有效'}</span>
        <div class="key-token" id="newKeyToken">${esc(created.Token)}</div>
      </div>
      <button type="button" data-action="copy-key" data-key="${esc(created.Token)}">复制 Token</button>
    </div>` : '';

  $('#view').innerHTML = `
    <div class="panel">
      <h3>生成 API Key</h3>
      <div class="key-form">
        <label class="key-field"><span>用途</span>
          <input id="keyApp" maxlength="60" placeholder="如 Infuse / 脚本"></label>
        <label class="key-field"><span>归属用户</span>
          <select id="keyUser">${ownerOpts}</select></label>
        <label class="key-field"><span>有效期</span>
          <select id="keyExpire">
            <option value="0">永久</option>
            <option value="7">7 天</option>
            <option value="30">30 天</option>
            <option value="90">90 天</option>
            <option value="365">1 年</option>
          </select></label>
        <button data-action="create-key" class="primary">生成</button>
      </div>
      <div id="keyPrivilege" class="key-privilege"></div>
      <p class="muted" style="margin:8px 0 0">Key 可直接作为 <code>X-Emby-Token</code> 或 <code>?api_key=</code> 使用；权限等同于归属用户。</p>
      <p class="muted" style="margin:4px 0 0">mdc_ng 这类工具会用一个 Key + <code>userId</code> 查演员；把 Key 归到只允许 AV 库的普通用户，演员范围就只包含该库。</p>
    </div>
    ${createdPanel}
    <div class="panel">
      <h3>现有 Key <span class="user-count">${(state.apiKeys || []).length} 个</span></h3>
      <table>
        <thead><tr><th>用途</th><th>归属用户</th><th>Token</th><th>有效期</th><th>创建时间</th><th></th></tr></thead>
        <tbody>${rows}</tbody>
      </table>
    </div>`;
  renderKeyPrivilege();
}

export function segmentModeLabel(v) {
  return ({ auto: '自动', fixed: '固定', off: '关闭' })[v] || v || '自动';
}

export function renderSegmentLibraryRules(segLibs) {
  const libs = (segLibs && segLibs.Libraries) || [];
  if (!libs.length) return '<p class="muted" style="margin:0">还没有媒体库</p>';
  const modeOptions = (cur) => ['auto', 'fixed', 'off'].map((v) =>
    `<option value="${v}" ${((cur || 'auto') === v) ? 'selected' : ''}>${segmentModeLabel(v)}</option>`).join('');
  const extractOptions = (cur) => [
    ['inherit', '跟随全局'], ['on', '开启'], ['off', '关闭'],
  ].map(([v, label]) =>
    `<option value="${v}" ${((cur || 'inherit') === v) ? 'selected' : ''}>${label}</option>`).join('');
  return libs.map((lib) => {
    const id = esc(lib.LibraryId);
    const num = (v) => esc(String(v == null ? 0 : v));
    const extract = lib.Extract || 'inherit';
    const summary = `提取:${extract === 'inherit' ? '跟随' : (extract === 'on' ? '开' : '关')} · 片头:${segmentModeLabel(lib.IntroMode)} · 片尾:${segmentModeLabel(lib.OutroMode)}`;
    return `<details class="seg-lib" data-lib-id="${id}" style="border:1px solid #ffffff18;border-radius:8px;padding:8px 10px;margin:6px 0">
      <summary style="cursor:pointer"><b>${esc(lib.Name)}</b> <span class="muted">${esc(summary)}</span></summary>
      <div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:8px;margin-top:10px">
        <label>自动提取<select data-f="Extract">${extractOptions(extract)}</select></label>
        <label>片头模式<select data-f="IntroMode">${modeOptions(lib.IntroMode)}</select></label>
        <label>片头开始偏移(秒)<input type="number" data-f="IntroStartOffsetSec" value="${num(lib.IntroStartOffsetSec)}"></label>
        <label>片头结束偏移(秒)<input type="number" data-f="IntroEndOffsetSec" value="${num(lib.IntroEndOffsetSec)}"></label>
        <label>片头固定开始(秒)<input type="number" data-f="IntroFixedStartSec" value="${num(lib.IntroFixedStartSec)}"></label>
        <label>片头固定结束(秒)<input type="number" data-f="IntroFixedEndSec" value="${num(lib.IntroFixedEndSec)}"></label>
        <label>片尾模式<select data-f="OutroMode">${modeOptions(lib.OutroMode)}</select></label>
        <label>片尾开始偏移(秒)<input type="number" data-f="OutroStartOffsetSec" value="${num(lib.OutroStartOffsetSec)}"></label>
        <label>片尾结束偏移(秒)<input type="number" data-f="OutroEndOffsetSec" value="${num(lib.OutroEndOffsetSec)}"></label>
        <label>片尾固定最后(秒)<input type="number" data-f="OutroFixedSec" value="${num(lib.OutroFixedSec)}"></label>
      </div>
      <div class="row" style="margin-top:8px">
        <button class="primary" data-action="save-segment-library" data-id="${id}">保存本库</button>
        <button data-action="reset-segment-library" data-id="${id}">恢复默认</button>
      </div>
    </details>`;
  }).join('');
}