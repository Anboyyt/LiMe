// 用户列表、访问控制面板
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, api, esc, rt, state } from './core.js';
import { isAdmin, showLogin } from './auth.js';

// ---------- 用户 ----------
export const PROVINCES = [
  '北京', '天津', '河北', '山西', '内蒙古', '辽宁', '吉林', '黑龙江',
  '上海', '江苏', '浙江', '安徽', '福建', '江西', '山东', '河南',
  '湖北', '湖南', '广东', '广西', '海南', '重庆', '四川', '贵州',
  '云南', '西藏', '陕西', '甘肃', '青海', '宁夏', '新疆',
  '台湾', '香港', '澳门',
];

export const RATING_LABELS = {
  0: '不限制',
  1: '1 级 · G/TV-Y',
  2: '2 级 · PG',
  3: '3 级 · PG-13/TV-14',
  4: '4 级 · R/15',
  5: '5 级 · 18+/TV-MA',
};

export function ratingLabel(v) { return RATING_LABELS[v] || RATING_LABELS[0]; }

export function ratingOptions(current) {
  return Object.entries(RATING_LABELS).map(([v, label]) =>
    `<option value="${v}"${Number(current) === Number(v) ? ' selected' : ''}>${esc(label)}</option>`
  ).join('');
}

export const USER_DAY_LABELS = ['一', '二', '三', '四', '五', '六', '日'];

export function parsePlayWindow(raw) {
  try {
    const w = raw ? JSON.parse(raw) : {};
    if (w && w.Start && w.End) return w;
  } catch (e) {
    // 旧数据损坏时按「不限」处理，不影响页面渲染。
  }
  return null;
}

export function playWindowText(raw) {
  const w = parsePlayWindow(raw);
  if (!w) return '';
  const days = Array.isArray(w.Days)
    ? w.Days.filter((d) => Number.isInteger(Number(d)) && d >= 1 && d <= 7).map(Number)
    : [];
  const dayText = days.length === 0 || days.length === 7
    ? '每天'
    : days.map((d) => '周' + USER_DAY_LABELS[d - 1]).join(' ');
  return `${w.Start}–${w.End} · ${dayText}`;
}

export function relTime(iso) {
  if (!iso) return '从未登录';
  const t = new Date(iso).getTime();
  if (!Number.isFinite(t)) return '—';
  const diff = Date.now() - t;
  if (diff < 60000) return '刚刚';
  if (diff < 3600000) return `${Math.floor(diff / 60000)} 分钟前`;
  if (diff < 86400000) return `${Math.floor(diff / 3600000)} 小时前`;
  if (diff < 30 * 86400000) return `${Math.floor(diff / 86400000)} 天前`;
  return new Date(t).toLocaleDateString('zh-CN');
}

// 最近活动。Jellyfin / Emby 客户端登录一次后会长期复用 token，
// 播放、浏览都不再走认证接口，所以「最后登录」可能停在几周前；
// 这里优先显示带 token 的最近活动，登录日期缩成次要行。
export function lastActiveHTML(u) {
  const login = u.LastLoginAt ? new Date(u.LastLoginAt) : null;
  const active = u.LastActiveAt ? new Date(u.LastActiveAt) : null;
  const latest = active && (!login || active.getTime() > login.getTime()) ? active : login;
  if (!latest) return '从未活动';
  const title = latest.toLocaleString('zh-CN', { hour12: false });
  const showLogin = login && active && active.getTime() - login.getTime() > 2 * 60 * 1000;
  return `<span title="${esc(title)}">${esc(relTime(latest))}</span>` +
    (showLogin ? `<div class="muted mini">登录 ${esc(relTime(login))}</div>` : '');
}

// 播放中的会话按最后心跳过滤：客户端崩溃/被杀时可能来不及发 Stopped，
// 服务端会话要留到 TTL 才消失，不能一直当成「播放中」。
// 已暂停的会话保留到服务端 TTL，面板上单独标「已暂停」。
export const SESSION_LIVE_MS = 5 * 60 * 1000;

export function recentSessions(userId) {
  const now = Date.now();
  return (state.sessions || []).filter((s) => {
    if (s.UserId !== userId || !s.NowPlayingItem) return false;
    if (s.PlayState && s.PlayState.IsPaused) return true;
    const t = new Date(s.LastActivityDate || 0).getTime();
    return !Number.isFinite(t) || now - t <= SESSION_LIVE_MS;
  });
}

export function sessionPaused(s) {
  return !!(s.PlayState && s.PlayState.IsPaused);
}

export function presenceHTML(u) {
  const sessions = recentSessions(u.Id);
  const devices = `<span class="muted mini">${u.DeviceCount ? `${u.DeviceCount} 台设备` : '无设备'}</span>`;
  if (!sessions.length) return devices;
  const line = (label, list, cls) => {
    if (!list.length) return '';
    const names = list.map((s) => (s.NowPlayingItem || {}).Name).filter(Boolean).join('、');
    return `<div><span class="badge${cls ? ' ' + cls : ''}">${label}</span> <span class="mini">${esc(names)}</span></div>`;
  };
  const playing = sessions.filter((s) => !sessionPaused(s));
  const paused = sessions.filter((s) => sessionPaused(s));
  return line('播放中', playing, 'ok') + line('已暂停', paused, '') + devices;
}

export function updatePresenceCells() {
  document.querySelectorAll('[data-presence-cell]').forEach((cell) => {
    const u = (state.userCache || []).find((x) => x.Id === cell.dataset.presenceCell);
    if (u) cell.innerHTML = presenceHTML(u);
  });
  document.querySelectorAll('[data-last-active-cell]').forEach((cell) => {
    const u = (state.userCache || []).find((x) => x.Id === cell.dataset.lastActiveCell);
    if (u) cell.innerHTML = lastActiveHTML(u);
  });
}
// 在线状态与用户统计每 15 秒刷新一次；只在用户页且标签页可见时请求。
// 必须走 /web/api/ 下的接口：/web/api/* 不计入用户活动，避免管理员
// 开着面板轮询就把自己刷成「刚刚活动」。

export function stopUserPolling() {
  if (rt.userPollTimer) {
    clearInterval(rt.userPollTimer);
    rt.userPollTimer = null;
  }
}

export function startUserPolling() {
  stopUserPolling();
  rt.userPollTimer = setInterval(async () => {
    if (document.visibilityState !== 'visible' || !location.hash.startsWith('#/users')) return;
    try {
      const [sessions, list] = await Promise.all([
        api('/web/api/sessions'),
        api('/web/api/users'),
      ]);
      state.sessions = sessions || [];
      if (Array.isArray(list)) state.userCache = list;
      updatePresenceCells();
    } catch (e) {
      // 轮询失败不打扰用户，下次再试。
    }
  }, 15000);
}

export async function renderUsers() {
  $('#crumb').textContent = '用户';
  const admin = isAdmin();

  let users;
  let ac = null;
  if (admin) {
    const [list, access, sessions] = await Promise.all([
      api('/web/api/users'),
      api('/web/api/access-control'),
      api('/web/api/sessions').catch(() => []),
    ]);
    users = list;
    ac = access;
    state.sessions = sessions || [];
  } else {
    const all = await api('/Users');
    users = all.filter((u) => u.Id === state.user.Id).map((u) => ({
      Id: u.Id,
      Name: u.Name,
      IsAdmin: (u.Policy || {}).IsAdministrator,
      IsDisabled: (u.Policy || {}).IsDisabled,
      MaxParentalRating: (u.Policy || {}).MaxParentalRating || 0,
      MaxActiveSessions: 0,
      AllowDownload: true,
      AllowPlayback: true,
      PlayWindow: '',
      LastLoginAt: u.LastLoginDate,
      LastActiveAt: null,
      DeviceCount: 0,
    }));
    state.sessions = [];
  }

  state.userCache = users;

  const rows = users.map((u) => {
    const self = u.Id === state.user.Id;

    const ratingCell = u.MaxParentalRating
      ? `<span class="muted">${esc(ratingLabel(u.MaxParentalRating))}</span>`
      : '<span class="muted">不限制</span>';

    // 角色和状态合成一列，正常状态不再单独占一格。
    const role = u.IsAdmin
      ? (u.IsDisabled
        ? '<span class="badge warn">管理员 · 已禁用</span>'
        : '<span class="badge ok">管理员</span>')
      : (u.IsDisabled
        ? '<span class="badge warn">普通 · 已禁用</span>'
        : '<span class="badge">普通用户</span>');

    let limits = '<span class="muted">—</span>';
    if (admin) {
      const parts = [u.MaxActiveSessions ? `并发 ${u.MaxActiveSessions}` : '并发不限'];
      if (!u.AllowPlayback) parts.push('禁播');
      if (!u.AllowDownload) parts.push('禁下载');
      const warn = !u.AllowPlayback || !u.AllowDownload;
      const win = playWindowText(u.PlayWindow);
      limits = `<div class="${warn ? 'warn-text' : 'muted'}">${esc(parts.join(' · '))}</div>
        <div class="muted mini">${win ? '时段 ' + esc(win) : '时段不限'}</div>`;
    }

    return `<tr>
      <td>
        <button class="link-btn user-name-btn" data-action="user-detail" data-id="${esc(u.Id)}">${esc(u.Name)}</button>
        ${self ? ' <span class="badge">当前</span>' : ''}
        ${u.Passwordless ? ' <span class="badge warn">无密码 · 仅 IPv4 内网</span>' : ''}
        <div class="muted mini user-id-line">${esc(u.Id.slice(0, 8))}…
          <button class="link-btn" data-action="copy-user-id" data-id="${esc(u.Id)}">复制 ID</button>
        </div>
      </td>
      <td>${role}</td>
      <td>${ratingCell}</td>
      <td>${limits}</td>
      <td data-presence-cell="${esc(u.Id)}">${presenceHTML(u)}</td>
      <td data-last-active-cell="${esc(u.Id)}">${lastActiveHTML(u)}</td>
      <td class="actions">
        <button class="link-btn" data-action="user-detail" data-id="${esc(u.Id)}">详情</button>
      </td>
    </tr>`;
  }).join('') || '<tr><td colspan="7" class="muted">没有用户</td></tr>';

  const admins = users.filter((u) => u.IsAdmin).length;
  const tablePanel = `
    <div class="panel">
      <h3>用户 <span class="user-count">${users.length} 人 · ${admins} 个管理员</span></h3>
      <table class="user-table">
        <thead><tr><th>用户</th><th>角色</th><th>分级限制</th><th>播放限制</th><th>设备与状态</th><th>最后活动</th><th></th></tr></thead>
        <tbody>${rows}</tbody>
      </table>
      <p class="muted" style="margin:8px 0 0">「设备与状态」只统计仍持有有效登录凭据的设备；改密码或开关无密码后旧设备会变成已失效，可在详情里移除。「最后活动」包括播放、浏览等带凭据的请求；客户端登录一次后会长期复用凭据，播放不会重新登录，所以登录时间可能比最近活动早很多。</p>
    </div>`;

  const createPanel = admin ? `
    <div class="panel">
      <h3>新建用户</h3>
      <div class="row">
        <input id="newUserName" placeholder="用户名" style="max-width:180px">
        <input id="newUserPass" type="password" placeholder="密码（必填）" required style="max-width:220px">
        <button data-action="create-user">创建</button>
      </div>
      <p class="muted" style="margin-bottom:0">普通用户可以浏览和播放，不能改配置、管理用户或生成 API Key。创建后如需无密码登录，在用户详情「权限」里开启（仅 IPv4 局域网可用）。</p>
    </div>` : `
    <div class="panel"><p class="muted" style="margin:0">普通用户只能修改自己的密码和用户名。</p></div>`;

  const accessPanel = admin ? renderAccessPanel(ac) : '';

  // 新建用户放最前面，进页面就能直接建号；非管理员只保留自己的说明和列表。
  $('#view').innerHTML = admin
    ? `${createPanel}${tablePanel}${accessPanel}`
    : `${createPanel}${tablePanel}`;
  if (admin) startUserPolling();
}

// ---------- 访问控制 ----------
// 手机上这块内容最多，默认整块收起，标题行只显示一行摘要。
export function accessSummary(cfg) {
  const parts = [cfg.Enabled ? '已启用' : '未启用'];
  parts.push(cfg.Mode === 'blacklist' ? '黑名单' : '白名单');
  const prov = cfg.Provinces || [];
  if (prov.length === 0) {
    parts.push('不限省份');
  } else if (prov.length <= 3) {
    parts.push(prov.join('、'));
  } else {
    parts.push(`${prov.slice(0, 2).join('、')} 等 ${prov.length} 个`);
  }
  return parts.join(' · ');
}

export function provSummaryText() {
  const n = document.querySelectorAll('.prov-chip.on').length;
  return n ? `已选 ${n} 个` : '未选择';
}

export function renderAccessPanel(ac) {
  if (!ac) return '';
  const cfg = ac.Config || {};
  const selected = new Set(cfg.Provinces || []);
  const chips = PROVINCES.map((p) =>
    `<button type="button" class="prov-chip${selected.has(p) ? ' on' : ''}" data-prov="${p}">${p}</button>`
  ).join('');

  const geo = ac.GeoReady
    ? '<span class="badge ok">已就绪</span>'
    : `<span class="badge warn">未安装</span><span class="muted">缺 ${esc((ac.GeoMissing || []).join('、'))}</span>`;
  const dl = ac.Download || {};
  const dlText = dl.Running ? '<span class="muted">正在下载…</span>'
    : (dl.Error ? `<span class="err">${esc(dl.Error)}</span>` : '');
  const provText = selected.size ? `已选 ${selected.size} 个` : '未选择';

  return `<details class="panel ac-panel">
    <summary class="ac-summary">
      <span class="ac-title">访问控制</span>
      <span class="ac-state">${esc(accessSummary(cfg))}</span>
      <span class="ac-caret">▾</span>
    </summary>

    <div class="ac-inner">
      <p class="muted ac-hint">按省份或 IP 限制谁能访问。只影响接口和播放地址，已拿到 CDN 直链的会话不受影响。</p>

      <label class="ctl-row ac-enable">
        <input id="acEnabled" type="checkbox" ${cfg.Enabled ? 'checked' : ''}>
        <span>启用访问限制</span>
      </label>

      <div class="ctl-grid">
        <div class="ac-field">
          <label>模式</label>
          <select id="acMode">
            <option value="whitelist"${cfg.Mode !== 'blacklist' ? ' selected' : ''}>白名单</option>
            <option value="blacklist"${cfg.Mode === 'blacklist' ? ' selected' : ''}>黑名单</option>
          </select>
        </div>
        <div class="ac-field">
          <label>国家</label>
          <input id="acCountries" value="${esc((cfg.Countries || []).join(','))}" placeholder="中国">
        </div>
        <div class="ac-field">
          <label>查不到归属地</label>
          <select id="acUnknown">
            <option value="allow"${cfg.UnknownPolicy !== 'deny' ? ' selected' : ''}>放行</option>
            <option value="deny"${cfg.UnknownPolicy === 'deny' ? ' selected' : ''}>拒绝</option>
          </select>
        </div>
      </div>

      <details class="ac-fold">
        <summary>省份 <span class="muted" id="acProvSummary">${provText}</span></summary>
        <div class="prov-grid">${chips}</div>
      </details>

      <details class="ac-fold">
        <summary>IP / CIDR 名单</summary>
        <div class="ac-field">
          <label>白名单</label>
          <textarea id="acIPAllow" rows="2" placeholder="1.2.3.4 / 10.0.0.0/8">${esc((cfg.IPAllow || []).join('\n'))}</textarea>
        </div>
        <div class="ac-field">
          <label>黑名单</label>
          <textarea id="acIPDeny" rows="2" placeholder="5.6.7.8">${esc((cfg.IPDeny || []).join('\n'))}</textarea>
        </div>
      </details>

      <div class="ac-checks">
        <label class="ctl-row"><input id="acLAN" type="checkbox" ${cfg.AllowLAN ? 'checked' : ''}><span>内网放行</span></label>
        <label class="ctl-row"><input id="acAdmins" type="checkbox" ${cfg.AllowAdmins ? 'checked' : ''}><span>管理员不受限</span></label>
      </div>

      <div class="ac-status">
        <div class="ac-line">
          <span class="muted">当前</span>
          <code id="acClientIP">${esc(ac.ClientIP || '—')}</code>
          <span class="muted">${esc(ac.ClientRegion || '未知归属地')}</span>
        </div>
        <div class="ac-line" id="acVerdict">
          ${ac.ClientAllow ? '<span class="badge ok">放行</span>' : '<span class="badge warn">拒绝</span>'}
          <span class="muted">${esc(ac.ClientReason || '')}</span>
        </div>
      </div>

      <div class="ac-actions">
        <button data-action="save-ac" class="primary">保存</button>
        <button data-action="allow-my-ip">当前 IP 加白</button>
        <button data-action="download-geoip">更新地理库</button>
      </div>

      <div class="ac-geo">
        <span class="muted">地理库</span> ${geo} ${dlText}
      </div>
    </div>
  </details>`;
}

export function readAccessForm() {
  const lines = (v) => String(v || '').split(/[\n,]/).map((s) => s.trim()).filter(Boolean);
  return {
    Enabled: $('#acEnabled').checked,
    Mode: $('#acMode').value,
    Countries: lines($('#acCountries').value),
    Provinces: Array.from(document.querySelectorAll('.prov-chip.on')).map((b) => b.dataset.prov),
    IPAllow: lines($('#acIPAllow').value),
    IPDeny: lines($('#acIPDeny').value),
    AllowLAN: $('#acLAN').checked,
    AllowAdmins: $('#acAdmins').checked,
    UnknownPolicy: $('#acUnknown').value,
  };
}

export function renderVerdict(st) {
  const el = $('#acVerdict');
  if (!el) return;
  el.innerHTML = st.ClientAllow
    ? `<span class="badge ok">放行</span> <span class="muted">${esc(st.ClientReason || '')}</span>`
    : `<span class="badge warn">拒绝</span> <span class="muted">${esc(st.ClientReason || '')}</span>`;
}