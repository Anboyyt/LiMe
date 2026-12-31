// 用户详情弹窗（权限/播放/媒体库/设备/登录记录）
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, api, esc, fmtTicks, rt, state, toast } from './core.js';
import { isAdmin } from './auth.js';
import { sourceOrderLabel, sourcePrefEditorHTML } from './segments.js';
import { route } from './shell.js';
import { parsePlayWindow, ratingOptions, recentSessions, sessionPaused } from './users.js';

// ---------- 用户详情（权限 / 媒体库 / 设备 / 登录记录） ----------

// 权限预设，点一下把常用组合填进表单，仍可手动改。
export const USER_TEMPLATES = {
  kid: { sessions: 1, download: false, playback: true, win: { start: '18:00', end: '22:00', days: [] } },
  family: { sessions: 2, download: true, playback: true, win: null },
  guest: { sessions: 1, download: false, playback: true, win: null },
};

export function applyTemplate(key) {
  const t = USER_TEMPLATES[key];
  if (!t) return;
  $('#ctlSessions').value = t.sessions;
  $('#ctlDownload').checked = t.download;
  $('#ctlPlayback').checked = t.playback;
  $('#ctlWinStart').value = t.win ? t.win.start : '';
  $('#ctlWinEnd').value = t.win ? t.win.end : '';
  document.querySelectorAll('.wk-chip').forEach((b) => {
    b.classList.toggle('on', !!(t.win && t.win.days.includes(Number(b.dataset.day))));
  });
  toast('已套用预设，保存后生效');
}

export function cachedUser(id) {
  return (state.userCache || []).find((x) => x.Id === id);
}

export async function openUserDetail(id, tab = 'policy') {
  const u = cachedUser(id);
  if (!u) throw new Error('用户信息已过期，请刷新页面');
  rt.userDetail = { id, tab };
  $('#userModalTitle').textContent = u.Name;
  $('#userModalSub').textContent = `${u.Id} · ${u.IsAdmin ? '管理员' : '普通用户'}`;
  $('#userTabs').classList.toggle('hidden', !isAdmin());
  $('#userModal').classList.remove('hidden');
  await paintUserTab(isAdmin() ? tab : 'policy');
}

export function closeUserDetail() {
  rt.userDetail = null;
  $('#userModal').classList.add('hidden');
}

export async function paintUserTab(tab) {
  if (!rt.userDetail) return;
  const id = rt.userDetail.id;
  rt.userDetail.tab = tab;
  document.querySelectorAll('#userTabs [data-user-tab]').forEach((b) => {
    b.classList.toggle('active', b.dataset.userTab === tab);
  });
  const body = $('#userModalBody');
  const u = cachedUser(id);
  if (!u) {
    body.innerHTML = '<p class="muted">用户信息已过期，请刷新页面。</p>';
    return;
  }
  if (!isAdmin()) {
    body.innerHTML = userPolicyTabHTML(u);
    return;
  }
  if (tab === 'policy') {
    body.innerHTML = userPolicyTabHTML(u);
    return;
  }

  body.innerHTML = '<p class="muted">加载中…</p>';
  try {
    if (tab === 'playback') {
      const data = await api(`/web/api/source-preference?userId=${encodeURIComponent(id)}`);
      if (!rt.userDetail || rt.userDetail.id !== id || rt.userDetail.tab !== tab) return;
      body.innerHTML = userPlaybackTabHTML(u, data);
    } else if (tab === 'libraries') {
      const data = await api(`/web/api/users/${encodeURIComponent(id)}/libraries`);
      if (!rt.userDetail || rt.userDetail.id !== id || rt.userDetail.tab !== tab) return;
      body.innerHTML = userLibrariesTabHTML(data);
    } else if (tab === 'devices') {
      const [data, sessions] = await Promise.all([
        api(`/web/api/users/${encodeURIComponent(id)}/devices`),
        api('/web/api/sessions').catch(() => state.sessions || []),
      ]);
      state.sessions = sessions || [];
      if (!rt.userDetail || rt.userDetail.id !== id || rt.userDetail.tab !== tab) return;
      body.innerHTML = userDevicesTabHTML(u, data.Devices || []);
    } else if (tab === 'logins') {
      const list = await api(`/web/api/login-log?userId=${encodeURIComponent(id)}&limit=100`);
      if (!rt.userDetail || rt.userDetail.id !== id || rt.userDetail.tab !== tab) return;
      body.innerHTML = userLoginsTabHTML(list || []);
    }
  } catch (e) {
    if (!rt.userDetail || rt.userDetail.id !== id || rt.userDetail.tab !== tab) return;
    body.innerHTML = `<p class="err">加载失败：${esc(e.message)}</p>`;
  }
}

export function userPolicyTabHTML(u) {
  const admin = isAdmin();
  const self = u.Id === state.user.Id;
  const adminCount = (state.userCache || []).filter((x) => x.IsAdmin).length;
  const lastAdmin = u.IsAdmin && adminCount <= 1;
  const win = parsePlayWindow(u.PlayWindow) || {};
  const days = Array.isArray(win.Days) ? win.Days.map(Number) : [];

  if (!admin) {
    return `<p class="muted">普通用户只能修改自己的密码和用户名。</p>
      <div class="row user-account-actions">
        <button type="button" data-action="rename-user" data-id="${esc(u.Id)}" data-name="${esc(u.Name)}">改名</button>
        <button type="button" data-action="reset-pw" data-id="${esc(u.Id)}" data-name="${esc(u.Name)}">修改密码</button>
      </div>`;
  }

  const adminToggle = self ? `
    <p class="muted" style="margin:0">当前登录账号，不能在这里取消自己的管理员权限。</p>` : `
    <label class="ctl-row">
      <input id="ctlAdmin" type="checkbox" ${u.IsAdmin ? 'checked' : ''} ${lastAdmin ? 'disabled' : ''}>
      <span>管理员</span>
    </label>
    <p class="muted" style="margin:-4px 0 4px">${lastAdmin
      ? '至少保留一个管理员，不能取消。'
      : '管理员可以管理媒体库、用户和系统设置；取消后该用户会失去面板访问权限。'}</p>`;

  return `
    <div class="tpl-row">
      <span class="muted">套用</span>
      <button type="button" data-template="kid">小孩</button>
      <button type="button" data-template="family">家人</button>
      <button type="button" data-template="guest">访客</button>
    </div>
    ${adminToggle}
    <label class="ctl-row">
      <span>分级限制</span>
      <select id="ctlRating" ${u.IsAdmin ? 'disabled' : ''}>${ratingOptions(u.MaxParentalRating)}</select>
    </label>
    <p class="muted" style="margin:-4px 0 10px">${u.IsAdmin ? '管理员默认不受分级限制。' : '限制该用户能看到的最高分级。'}</p>
    <label class="ctl-row">
      <span>同时播放数</span>
      <input id="ctlSessions" type="number" min="0" max="100" step="1" value="${u.MaxActiveSessions || 0}" style="max-width:100px">
    </label>
    <p class="muted" style="margin:-4px 0 12px">0 表示不限制；超过上限时新起的播放会被拒绝。</p>
    <label class="ctl-row"><input id="ctlDownload" type="checkbox" ${u.AllowDownload ? 'checked' : ''}><span>允许下载</span></label>
    <label class="ctl-row"><input id="ctlPlayback" type="checkbox" ${u.AllowPlayback ? 'checked' : ''}><span>允许播放</span></label>
    <p class="muted" style="margin:8px 0 0">关闭播放后仍然可以浏览媒体库，但拿不到播放地址。</p>

    <div class="ctl-sep">允许播放时段</div>
    <div class="ctl-grid">
      <div class="ac-field"><label>开始</label><input id="ctlWinStart" type="time" value="${esc(win.Start || '')}"></div>
      <div class="ac-field"><label>结束</label><input id="ctlWinEnd" type="time" value="${esc(win.End || '')}"></div>
    </div>
    <div class="week-grid" id="ctlWinDays">
      <button type="button" class="wk-chip${days.includes(1) ? ' on' : ''}" data-day="1">一</button>
      <button type="button" class="wk-chip${days.includes(2) ? ' on' : ''}" data-day="2">二</button>
      <button type="button" class="wk-chip${days.includes(3) ? ' on' : ''}" data-day="3">三</button>
      <button type="button" class="wk-chip${days.includes(4) ? ' on' : ''}" data-day="4">四</button>
      <button type="button" class="wk-chip${days.includes(5) ? ' on' : ''}" data-day="5">五</button>
      <button type="button" class="wk-chip${days.includes(6) ? ' on' : ''}" data-day="6">六</button>
      <button type="button" class="wk-chip${days.includes(7) ? ' on' : ''}" data-day="7">日</button>
    </div>
    <p class="muted" style="margin:6px 0 0">时间留空表示不限制；星期不选表示每天。结束时间早于开始时按跨夜处理。</p>

    <div class="modal-actions">
      <button type="button" data-action="save-user-policy" class="primary">保存权限</button>
    </div>

    ${u.IsAdmin ? '' : `
    <div class="ctl-sep">无密码登录</div>
    <label class="ctl-row">
      <input id="ctlPasswordless" type="checkbox" ${u.Passwordless ? 'checked' : ''}>
      <span>允许无密码登录（仅 IPv4 局域网）</span>
    </label>
    <p class="muted" style="margin:-4px 0 8px">开启后该账号无需密码即可登录，但只允许 10/8、172.16/12、192.168/16、127/8 的 IPv4 来源；公网和 IPv6 一律拒绝。关闭时必须设置新密码。</p>
    <div class="modal-actions">
      <button type="button" data-action="save-passwordless" class="primary">保存登录方式</button>
    </div>`}

    <div class="ctl-sep">账号操作</div>
    <div class="row user-account-actions">
      <button type="button" data-action="rename-user" data-id="${esc(u.Id)}" data-name="${esc(u.Name)}">改名</button>
      <button type="button" data-action="reset-pw" data-id="${esc(u.Id)}" data-name="${esc(u.Name)}">${self ? '修改密码' : '重置密码'}</button>
      <button type="button" data-action="copy-user-id" data-id="${esc(u.Id)}">复制 ID</button>
      ${self ? '' : `<button type="button" data-action="toggle-disabled" data-id="${esc(u.Id)}" data-disabled="${u.IsDisabled ? '1' : '0'}">${u.IsDisabled ? '启用账号' : '禁用账号'}</button>
      <button type="button" class="danger" data-action="delete-user" data-id="${esc(u.Id)}" data-name="${esc(u.Name)}">删除用户</button>`}
    </div>`;
}

export async function saveUserPolicy() {
  if (!rt.userDetail) return;
  const u = cachedUser(rt.userDetail.id);
  if (!u) throw new Error('用户信息已过期，请刷新页面');
  const n = Number($('#ctlSessions').value);
  if (!Number.isFinite(n) || n < 0 || n > 100) throw new Error('同时播放数需要是 0-100');

  const start = $('#ctlWinStart').value;
  const end = $('#ctlWinEnd').value;
  if ((start && !end) || (!start && end)) throw new Error('播放时段需要同时填写开始和结束');

  const days = Array.from(document.querySelectorAll('.wk-chip.on')).map((b) => Number(b.dataset.day));
  const body = {
    MaxActiveSessions: Math.floor(n),
    EnableContentDownloading: $('#ctlDownload').checked,
    EnableMediaPlayback: $('#ctlPlayback').checked,
    PlayWindow: { Start: start, End: end, Days: days },
  };
  const rating = $('#ctlRating');
  if (rating && !rating.disabled) body.MaxParentalRating = Number(rating.value);
  const adminBox = $('#ctlAdmin');
  if (adminBox && !adminBox.disabled) body.IsAdministrator = adminBox.checked;

  await api(`/Users/${encodeURIComponent(u.Id)}/Policy`, {
    method: 'POST',
    body: JSON.stringify(body),
  });
  toast('权限已保存');
  closeUserDetail();
  await route();
}

export function userPlaybackTabHTML(u, data) {
  const inherit = !data.User;
  const pref = data.User || data.Global || data.Default;
  const globalLabel = data.Global ? sourceOrderLabel(data.Global) : '默认（画质优先）';
  return `
    <p class="muted" style="margin:0 0 10px">只影响这个账号自动选版本；设备能不能播（例如投影仪只支持 SDR/1080p）仍由片源本身和客户端决定。</p>
    <label class="check-field">
      <input type="checkbox" id="upInherit" ${inherit ? 'checked' : ''}>
      <span>继承全局默认：${esc(globalLabel)}</span>
    </label>
    <div id="upEditor" style="margin-top:12px;${inherit ? 'opacity:.45' : ''}">
      ${sourcePrefEditorHTML('up', pref)}
    </div>
    <div class="modal-actions">
      <button type="button" class="primary" data-action="save-source-pref-user">保存播放偏好</button>
    </div>
    <p class="muted" style="margin:8px 0 0">保存后，这个账号在支持自动选集/选版本的客户端里会优先拿排在前面的片源；手动切换版本不受影响。</p>`;
}

export function userLibrariesTabHTML(data) {
  const libs = data.Libraries || [];
  const access = new Set(data.Access || []);
  const all = access.size === 0;
  return `
    <div class="lib-mode">
      <label><input type="radio" name="userLibMode" value="all" ${all ? 'checked' : ''}> 全部媒体库</label>
      <label><input type="radio" name="userLibMode" value="some" ${all ? '' : 'checked'}> 指定媒体库</label>
    </div>
    <div id="userLibList" class="access-list${all ? ' disabled' : ''}">
      ${libs.map((l) => `
        <label class="access-row">
          <input type="checkbox" value="${esc(l.ID)}" ${all || access.has(l.ID) ? 'checked' : ''} ${all ? 'disabled' : ''}>
          <span>${esc(l.Name)}</span>
        </label>`).join('') || '<span class="muted">还没有媒体库</span>'}
    </div>
    <p class="muted" style="margin:8px 0 0">「全部媒体库」表示不限制；选「指定媒体库」后至少勾选一个。</p>
    <div class="modal-actions">
      <button type="button" data-action="save-user-libs" class="primary">保存媒体库</button>
    </div>`;
}

export async function saveUserLibraries() {
  if (!rt.userDetail) return;
  const mode = (document.querySelector('input[name="userLibMode"]:checked') || {}).value || 'all';
  let ids = [];
  if (mode === 'some') {
    ids = Array.from(document.querySelectorAll('#userLibList input[type=checkbox]'))
      .filter((b) => b.checked && !b.disabled)
      .map((b) => b.value);
    if (!ids.length) throw new Error('至少选择一个媒体库，或改选「全部媒体库」');
  }
  await api(`/web/api/users/${encodeURIComponent(rt.userDetail.id)}/libraries`, {
    method: 'PUT',
    body: JSON.stringify({ LibraryIds: ids }),
  });
  toast('媒体库权限已保存');
  closeUserDetail();
  await route();
}

export function userDevicesTabHTML(u, devices) {
  const sessions = recentSessions(u.Id);
  const live = sessions.length ? `
    <div class="ctl-sep">当前会话</div>
    ${sessions.map((s) => {
      const it = s.NowPlayingItem || {};
      const paused = sessionPaused(s);
      return `<div class="device-row">
        <div class="device-info">
          <div><span class="badge${paused ? '' : ' ok'}">${paused ? '已暂停' : '播放中'}</span> ${esc(it.Name || '未知条目')}</div>
          <div class="muted mini">${esc(s.DeviceName || s.Client || '—')} · ${fmtTicks((s.PlayState && s.PlayState.PositionTicks) || 0)}</div>
        </div>
        <button type="button" data-action="stop-session" data-id="${esc(s.Id)}" data-name="${esc(it.Name || '')}">停止</button>
      </div>`;
    }).join('')}` : '';

  const active = devices.filter((d) => d.TokenCount > 0);
  const stale = devices.filter((d) => !d.TokenCount);
  const deviceRow = (d) => `
        <div class="device-row">
          <div class="device-info">
            <div>${esc(d.Name || d.Client || d.DeviceId)}${d.TokenCount ? '' : ' <span class="badge">已失效</span>'}</div>
            <div class="muted mini">
              ${esc(d.Client || '未知客户端')} · ${esc(d.LastIP || '—')} ·
              ${d.LastSeenAt ? '最近活动 ' + new Date(d.LastSeenAt).toLocaleString('zh-CN', { hour12: false }) : '—'}
            </div>
          </div>
          <button type="button" data-action="kick-device" data-user="${esc(u.Id)}" data-user-name="${esc(u.Name)}"
            data-device="${esc(d.DeviceId)}" data-active="${d.TokenCount ? '1' : '0'}">${d.TokenCount ? '下线' : '移除'}</button>
        </div>`;

  return `${live}
    <div class="ctl-sep">登录设备</div>
    <div class="device-list">
      ${active.map(deviceRow).join('') || '<p class="muted">该用户当前没有已登录设备。</p>'}
    </div>
    ${stale.length ? `<details class="ac-fold">
      <summary>已失效设备 <span class="muted">${stale.length} 台</span></summary>
      <div class="device-list">${stale.map(deviceRow).join('')}</div>
    </details>` : ''}
    <p class="muted" style="margin:8px 0 0">下线会立刻吊销该设备的登录凭据，下次打开客户端需要重新登录；已失效设备可移除记录。</p>`;
}

export function userLoginsTabHTML(list) {
  return `<div class="login-list">
    ${(list || []).map((e) => `
      <div class="device-row">
        <div class="device-info">
          <div>${e.Success ? '<span class="badge ok">成功</span>' : '<span class="badge warn">失败</span>'}
            <span class="muted mini">${esc(e.Reason || '')}</span></div>
          <div class="muted mini">
            ${esc(e.IP || '—')} · ${esc(e.Client || '未知客户端')}${e.Device ? ' · ' + esc(e.Device) : ''}
          </div>
        </div>
        <div class="muted mini" style="white-space:nowrap">
          ${e.CreatedAt ? new Date(e.CreatedAt).toLocaleString('zh-CN', { hour12: false }) : '—'}
        </div>
      </div>`).join('') || '<p class="muted">还没有登录记录。</p>'}
  </div>`;
}