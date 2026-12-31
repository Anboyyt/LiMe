// 外框：提示折叠、告警、侧栏、路由与未保存改动检测
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, confirmDialog, esc, fmtUptime, rt, state, viewScroll } from './core.js';
import { ensureStats } from './auth.js';
import { renderCollections } from './collections.js';
import { renderCovers } from './covers.js';
import { renderItem } from './items.js';
import { renderKeys } from './keys.js';
import { renderLibraries, renderLibrary, renderSearch } from './libraries.js';
import { renderHistory, renderLogs, stopLogFollow } from './logs.js';
import { renderNotify } from './notify.js';
import { renderOverview } from './overview.js';
import { renderSystem, snapshotFormValues } from './system.js';
import { renderAttention, startTaskPolling } from './tasks.js';
import { closeUserDetail } from './userdetail.js';
import { renderUsers, stopUserPolling } from './users.js';

// ---------- 说明文字折叠 ----------
// 同一个面板里连续的说明合成一个折叠块：显示第一段 + 一个「展开」，
// 点开才看到全部，避免每段都挂一个按钮。太短的说明保持原样。
export const HINT_MIN_TOTAL = 80;

export function foldHints(root) {
  if (!root) return;
  root.querySelectorAll('.panel:not([data-hint-done])').forEach((panel) => {
    panel.dataset.hintDone = '1';

    // 收集直接子级里连续的 p.muted
    const groups = [];
    let cur = [];
    for (const child of Array.from(panel.children)) {
      if (child.tagName === 'P' && child.classList.contains('muted')) {
        cur.push(child);
      } else if (cur.length) {
        groups.push(cur);
        cur = [];
      }
    }
    if (cur.length) groups.push(cur);

    for (const group of groups) {
      const total = group.reduce((n, p) => n + p.textContent.trim().length, 0);
      if (total < HINT_MIN_TOTAL) continue;

      const box = document.createElement('details');
      box.className = 'hint';

      const summary = document.createElement('summary');
      const text = document.createElement('span');
      text.className = 'hint-text';
      text.innerHTML = group[0].innerHTML;
      const more = document.createElement('span');
      more.className = 'hint-more';
      more.textContent = '展开';
      summary.append(text, more);
      box.append(summary);

      const body = document.createElement('div');
      body.className = 'hint-body';
      for (const p of group) {
        const line = document.createElement('div');
        line.innerHTML = p.innerHTML;
        body.append(line);
      }
      box.append(body);

      group[0].replaceWith(box);
      for (let i = 1; i < group.length; i++) group[i].remove();

      box.addEventListener('toggle', () => {
        more.textContent = box.open ? '收起' : '展开';
      });
    }
  });
}

export function watchHints() {
  const view = $('#view');
  if (!view || view.dataset.hintWatch) return;
  view.dataset.hintWatch = '1';
  let timer = 0;
  const mo = new MutationObserver(() => {
    clearTimeout(timer);
    timer = setTimeout(() => foldHints(view), 30);
  });
  mo.observe(view, { childList: true, subtree: true });
  foldHints(view);
}

// 顶栏告警：有磁盘/DB/扫描/刮削异常时显示一个红点。
export function renderAlerts(stats) {
  const btn = $('#alertBtn');
  if (!btn) return;
  const alerts = (stats && stats.Alerts) || [];
  btn.classList.toggle('hidden', alerts.length === 0);
  btn.dataset.alerts = JSON.stringify(alerts);
  const n = $('#alertCount');
  if (n) n.textContent = String(alerts.length);
  const pop = $('#alertPop');
  if (pop && !pop.classList.contains('hidden')) {
    if (alerts.length === 0) {
      pop.classList.add('hidden');
    } else {
      pop.innerHTML = alerts.map((a) => `<div class="alert-row">${esc(a)}</div>`).join('');
    }
  }
}

export function toggleAlerts() {
  let pop = $('#alertPop');
  if (!pop) {
    pop = document.createElement('div');
    pop.id = 'alertPop';
    pop.className = 'alert-pop hidden';
    document.body.appendChild(pop);
  }
  if (!pop.classList.contains('hidden')) {
    pop.classList.add('hidden');
    return;
  }
  let alerts = [];
  try {
    alerts = JSON.parse((($('#alertBtn') || {}).dataset || {}).alerts || '[]');
  } catch (e) {
    alerts = [];
  }
  if (alerts.length === 0) return;
  pop.innerHTML = alerts.map((a) => `<div class="alert-row">${esc(a)}</div>`).join('');
  const r = $('#alertBtn').getBoundingClientRect();
  pop.style.top = r.bottom + 8 + 'px';
  pop.style.right = Math.max(8, window.innerWidth - r.right) + 'px';
  pop.classList.remove('hidden');
}

export function renderSideFoot() {
  const s = state.stats;
  if (!s) return;
  const scan = s.Scan || {};
  const dot = scan.Running ? 'running' : (scan.LastError ? 'fail' : 'done');
  $('#sideFoot').innerHTML =
    `${esc(s.ServerName)} <span class="muted">${esc(s.ProductVersion || 'dev')}</span><br>
     已运行 ${fmtUptime(s.UptimeSec || 0)}<br>
     <span class="dot ${dot}"></span> ${scan.Running ? '扫描中' : '空闲'}`;
}

export function markActiveNav() {
  const hash = location.hash || '#/overview';
  document.querySelectorAll('#nav a').forEach((a) => {
    a.classList.toggle('active', a.getAttribute('href') === hash);
  });
}
// ---------- 路由 ----------
// 未保存更改检测：设置类页面（带「保存设置」按钮）渲染完成后记下所有表单字段
// 的快照，离开路由/关闭标签页前比对；有改动先确认，避免误切页丢配置。

export function formBaselineTake() {
  const root = $('#view');
  if (!root || !root.querySelector('[data-action="save-settings"]')) {
    rt.formBaseline = null;
    return;
  }
  const map = new Map();
  snapshotFormValues(root).forEach((f) => {
    map.set(f.key, f.type === 'checkbox' || f.type === 'radio' ? (f.checked ? '1' : '0') : f.value);
  });
  rt.formBaseline = map;
}

export function formDirty() {
  if (!rt.formBaseline) return false;
  const root = $('#view');
  if (!root || !root.querySelector('[data-action="save-settings"]')) return false;
  for (const f of snapshotFormValues(root)) {
    if (!rt.formBaseline.has(f.key)) continue;
    const cur = f.type === 'checkbox' || f.type === 'radio' ? (f.checked ? '1' : '0') : f.value;
    if (rt.formBaseline.get(f.key) !== cur) return true;
  }
  return false;
}

export async function route() {
  // 设置页有未保存的改动：离开前确认；取消就把地址栏改回当前页并保持页面不动。
  if (formDirty() && location.hash !== rt.renderedHash) {
    const pendingHash = location.hash;
    const leave = await confirmDialog('当前页面有未保存的设置，离开后这些修改会丢弃。', {
      title: '未保存的设置', danger: true, okLabel: '放弃修改并离开',
    });
    if (!leave) {
      // hashchange 处理器已经把「待离开页面」的滚动位置记下来了，删掉这条脏记录。
      viewScroll.delete(pendingHash);
      history.replaceState(null, '', rt.renderedHash || '#/overview');
      rt.lastViewHash = rt.renderedHash || '#/overview';
      markActiveNav();
      return;
    }
  }
  rt.routeSeq++;
  const restoreViewScroll = viewScroll.get(location.hash || '#/overview') || 0;
  // 部分 WebView 重绘后会丢焦点，空格/删除键落到页面上会滚动或后退。
  const searchEl = $('#search');
  const keepSearchFocus = document.activeElement === searchEl;
  if (rt.taskPollTimer) { clearTimeout(rt.taskPollTimer); rt.taskPollTimer = null; }
  stopUserPolling();
  stopLogFollow();
  if (rt.userDetail) closeUserDetail();
  markActiveNav();
  watchHints();
  // 顶栏告警在所有页面都要刷新；有缓存时不会多发请求。
  ensureStats().catch(() => {});
  const raw = (location.hash || '#/overview').replace(/^#\/?/, '');
  const [name, ...rest] = raw.split('/');
  const arg = rest.join('/');
  if (name !== 'libraries') state.libEdit = null;
  try {
    switch (name) {
      case 'attention': await renderAttention(); break;
      case 'library': await renderLibrary(decodeURIComponent(arg)); break;
      case 'libraries': await renderLibraries(); break;
      case 'collections': await renderCollections(); break;
      case 'covers': await renderCovers(); break;
      case 'item': await renderItem(decodeURIComponent(arg)); break;
      case 'search': await renderSearch(decodeURIComponent(arg)); break;
      case 'history': await renderHistory(); break;
      case 'logs': await renderLogs(); break;
      case 'notify': await renderNotify(); break;
      case 'users': await renderUsers(); break;
      case 'keys': await renderKeys(); break;
      case 'system': await renderSystem(); break;
      default: await renderOverview();
    }
    if (!name || name === 'overview') startTaskPolling();
    rt.renderedHash = location.hash || '#/overview';
    formBaselineTake();
    // 有记录（后退）就恢复；新页面明确回到顶部，避免沿用旧滚动位置。
    requestAnimationFrame(() => {
      const v = $('#view');
      if (v) v.scrollTop = restoreViewScroll;
      const active = document.activeElement;
      const lostFocus = !active || active === document.body || active === document.documentElement;
      if (searchEl && (keepSearchFocus || (name === 'search' && lostFocus))) {
        try { searchEl.focus({ preventScroll: true }); } catch (e) { searchEl.focus(); }
      }
    });
  } catch (e) {
    if (e && e.stale) return;
    $('#view').innerHTML = `<div class="empty">加载失败：${esc(e.message)}<br><br>
      <button class="primary" id="routeRetry">重试</button></div>`;
    const btn = $('#routeRetry');
    if (btn) btn.onclick = () => route();
  }
}