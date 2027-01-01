// 入口：模块加载后的初始化、事件绑定与启动流程
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, applyTheme, initTheme, opsLazyImgs, rt, state, toast, viewScroll } from './core.js';
import { handleAction } from './actions.js';
import { doLogin, enterApp, logout, showLogin } from './auth.js';
import { reloadCollections } from './collections.js';
import { closeCoverModal } from './covers.js';
import { closePwModal, submitPwModal } from './dialogs.js';
import { renderKeyPrivilege } from './keys.js';
import { SORT_SKIP, addLibPath, beginSortDrag, clearSortPending, closeLibModal, finishSortDrag, loadDirPicker, saveLibraryOrder } from './libraries.js';
import { reloadLogRows } from './logs.js';
import { applySourceNamePreset, applySourcePreset, paintSourceNamePreview, saveSourceNameFormat, saveSourcePreference } from './segments.js';
import { formDirty, route, toggleAlerts } from './shell.js';
import { isOverviewHash, taskPollTick } from './tasks.js';
import { applyTemplate, closeUserDetail, paintUserTab } from './userdetail.js';
import { provSummaryText } from './users.js';

if (opsLazyImgs) {
  const root = $('#view');
  if (root) {
    new MutationObserver((muts) => {
      muts.forEach((m) => {
        m.addedNodes.forEach((n) => {
          if (!n || n.nodeType !== 1) return;
          if (n.matches && n.matches('img.poster')) opsLazyImgs.observe(n);
          if (n.querySelectorAll) n.querySelectorAll('img.poster').forEach((img) => opsLazyImgs.observe(img));
        });
        m.removedNodes.forEach((n) => {
          if (!n || n.nodeType !== 1) return;
          if (n.matches && n.matches('img.poster')) opsLazyImgs.unobserve(n);
          if (n.querySelectorAll) n.querySelectorAll('img.poster').forEach((img) => opsLazyImgs.unobserve(img));
        });
      });
    }).observe(root, { childList: true, subtree: true });
  }
}
initTheme();

// 标签页切回前台立刻补一次，不等空闲档的 30 秒。
document.addEventListener('visibilitychange', () => {
  if (!document.hidden && isOverviewHash() && rt.taskPollTimer) {
    clearTimeout(rt.taskPollTimer);
    rt.taskPollTimer = setTimeout(taskPollTick, 0);
  }
});

document.addEventListener('pointerdown', (e) => {
  if (rt.sortDrag || e.isPrimary === false) return;
  if (e.pointerType === 'mouse' && e.button !== 0) return;
  if (e.target.closest(SORT_SKIP)) return;
  const row = e.target.closest('[data-sort-row]');
  if (!row || !row.parentElement) return;
  const pointerType = e.pointerType || 'mouse';
  rt.sortPending = {
    pointerId: e.pointerId,
    pointerType,
    row,
    startX: e.clientX,
    startY: e.clientY,
  };
  clearTimeout(rt.sortLongPress);
  rt.sortLongPress = 0;
  if (pointerType !== 'mouse') {
    // 手机/触控笔：按住不动 450ms 再进入拖动；先让页面正常滚动。
    rt.sortLongPress = setTimeout(() => {
      rt.sortLongPress = 0;
      if (rt.sortPending) {
        const pending = rt.sortPending;
        rt.sortPending = null;
        beginSortDrag(pending);
      }
    }, 450);
  }
});

document.addEventListener('pointermove', (e) => {
  if (rt.sortPending && !rt.sortDrag && e.pointerId === rt.sortPending.pointerId) {
    const dist = Math.max(
      Math.abs(e.clientX - rt.sortPending.startX),
      Math.abs(e.clientY - rt.sortPending.startY),
    );
    if (rt.sortPending.pointerType === 'mouse') {
      if (dist > 4) {
        const pending = rt.sortPending;
        clearSortPending();
        beginSortDrag(pending);
      }
    } else if (dist > 10) {
      // 长按前就滑动了：按页面滚动处理，放弃这次拖动。
      clearSortPending();
    }
  }
  if (!rt.sortDrag || e.pointerId !== rt.sortDrag.pointerId) return;
  if (!rt.sortDrag.moved &&
    (Math.abs(e.clientX - rt.sortDrag.startX) > 4 || Math.abs(e.clientY - rt.sortDrag.startY) > 4)) {
    rt.sortDrag.moved = true;
  }
  if (!rt.sortDrag.moved) return;
  e.preventDefault();
  // 靠近滚动容器上下边缘时自动滚动，长列表能拖到屏幕外。
  const edge = 48;
  const box = rt.sortDrag.scroller
    ? rt.sortDrag.scroller.getBoundingClientRect()
    : { top: 0, bottom: window.innerHeight };
  if (e.clientY < box.top + edge) {
    (rt.sortDrag.scroller || window).scrollBy(0, -12);
  } else if (e.clientY > box.bottom - edge) {
    (rt.sortDrag.scroller || window).scrollBy(0, 12);
  }
  const under = document.elementFromPoint(e.clientX, e.clientY);
  const target = under && under.closest('[data-sort-row]');
  if (!target || target === rt.sortDrag.row || target.parentElement !== rt.sortDrag.container) return;
  const rect = target.getBoundingClientRect();
  let before;
  if (rt.sortDrag.horizontal) {
    // 同一行内按左右；跨到其他行按上下。
    before = e.clientY < rect.top ? true
      : e.clientY > rect.bottom ? false
        : e.clientX < rect.left + rect.width / 2;
  } else {
    before = e.clientY < rect.top + rect.height / 2;
  }
  rt.sortDrag.container.insertBefore(rt.sortDrag.row, before ? target : target.nextSibling);
});

// 长按进入拖动后，touchmove 必须阻止默认行为，否则页面会跟着滚。
document.addEventListener('touchmove', (e) => {
  if (rt.sortDrag) e.preventDefault();
}, { passive: false });

document.addEventListener('pointerup', finishSortDrag);
document.addEventListener('pointercancel', finishSortDrag);

document.addEventListener('sortchange', (e) => {
  const el = e.target;
  if (el.id === 'libTableBody') {
    saveLibraryOrder(el);
    return;
  }
  if (el.id === 'snFields') {
    paintSourceNamePreview();
    // 拖完立即保存，避免用户以为拖动已经生效但没点保存。
    saveSourceNameFormat().catch((err) => toast(err.message || '保存失败', true));
    return;
  }
  const prefRoot = el.closest && el.closest('.source-pref');
  if (prefRoot && el.classList.contains('pref-order')) {
    const prefix = prefRoot.getAttribute('data-prefix');
    if (prefix === 'gp') {
      saveSourcePreference('global', '').catch((err) => toast(err.message || '保存失败', true));
    } else if (prefix === 'up' && rt.userDetail) {
      // 用户主动拖顺序就是要覆盖全局，先把“继承”关掉。
      const inherit = document.getElementById('upInherit');
      if (inherit && inherit.checked) {
        inherit.checked = false;
        const editor = document.getElementById('upEditor');
        if (editor) editor.style.opacity = '1';
      }
      saveSourcePreference('user', rt.userDetail.id).catch((err) => toast(err.message || '保存失败', true));
    }
  }
});

// ---------- 事件绑定 ----------
// CSP 禁止内联事件属性：头像/海报/封面预览图加载失败时统一隐藏，
// 替代原来的 onerror="this.style.display='none'"（捕获阶段才能收到 img 的 error）。
document.addEventListener('error', (e) => {
  const img = e.target;
  if (img && img.tagName === 'IMG') img.style.display = 'none';
}, true);
document.addEventListener('toggle', (e) => {
  const d = e.target;
  if (d && d.classList && d.classList.contains('seg-targets-fold')) rt.segTargetsOpen = d.open;
}, true);
document.addEventListener('click', (e) => {
  const chip = e.target.closest('.prov-chip');
  if (chip) {
    e.preventDefault();
    chip.classList.toggle('on');
    const hint = $('#acProvSummary');
    if (hint) hint.textContent = provSummaryText();
    return;
  }
  const wk = e.target.closest('.wk-chip');
  if (wk) {
    e.preventDefault();
    wk.classList.toggle('on');
    return;
  }
  const userTab = e.target.closest('[data-user-tab]');
  if (userTab) {
    e.preventDefault();
    paintUserTab(userTab.dataset.userTab).catch((err) => toast(err.message, true));
    return;
  }
  const tpl = e.target.closest('[data-template]');
  if (tpl) {
    e.preventDefault();
    applyTemplate(tpl.dataset.template);
    return;
  }
  const prefPreset = e.target.closest('[data-pref-preset]');
  if (prefPreset) {
    e.preventDefault();
    applySourcePreset(prefPreset.closest('.source-pref'), prefPreset.getAttribute('data-pref-preset'));
    return;
  }
  const snPreset = e.target.closest('[data-sn-preset]');
  if (snPreset) {
    e.preventDefault();
    applySourceNamePreset(snPreset.getAttribute('data-sn-preset'));
    return;
  }
  const el = e.target.closest('[data-action]');
  if (!el) return;
  if (el.tagName === 'SELECT') return; // select 交给 change 处理
  e.preventDefault();
  handleAction(el.dataset.action, el).catch((err) => toast(err.message, true));
});

document.addEventListener('change', (e) => {
  if (e.target.id === 'logLevel') {
    state.logLevel = e.target.value;
    reloadLogRows();
    return;
  }
  if (e.target.id === 'logComponent') {
    state.logComponent = e.target.value;
    reloadLogRows();
    return;
  }
  if (e.target.id === 'upInherit') {
    const editor = document.getElementById('upEditor');
    if (editor) editor.style.opacity = e.target.checked ? '.45' : '1';
    return;
  }
  if (e.target.id === 'snSeparator' || e.target.id === 'snCompact' ||
    e.target.hasAttribute('data-sn-field')) {
    paintSourceNamePreview();
    return;
  }
  if (e.target.name === 'userLibMode') {
    const all = e.target.value === 'all';
    const list = $('#userLibList');
    if (list) {
      list.classList.toggle('disabled', all);
      list.querySelectorAll('input[type=checkbox]').forEach((box) => {
        box.disabled = all;
        if (all) box.checked = true;
      });
    }
    return;
  }
  if (e.target.id === 'keyUser') {
    renderKeyPrivilege();
    return;
  }
  if (e.target.id === 'colSource') {
    state.colSource = e.target.value || '';
    state.colStart = 0;
    reloadCollections();
    return;
  }
  if (e.target.id === 'colLibrary') {
    state.colLibrary = e.target.value || '';
    state.colStart = 0;
    reloadCollections();
    return;
  }
  if (e.target.id === 'colPageSize') {
    const n = parseInt(e.target.value, 10) || 50;
    state.colLimit = n;
    state.colStart = 0;
    reloadCollections();
    return;
  }
});
// 日志过滤已改到服务端，输入停顿 250ms 再发请求，避免逐字打接口。
document.addEventListener('input', (e) => {
  if (e.target.id === 'logSearch') {
    state.logQuery = e.target.value;
    clearTimeout(rt.logSearchTimer);
    rt.logSearchTimer = setTimeout(reloadLogRows, 250);
  }
});

// 合集搜索框回车直接筛选（与「筛选」按钮等价）。
document.addEventListener('keydown', (e) => {
  if (e.key !== 'Enter' || !e.target || e.target.id !== 'colSearch') return;
  e.preventDefault();
  state.colSearch = (e.target.value || '').trim();
  state.colSource = ($('#colSource') && $('#colSource').value) || '';
  state.colStart = 0;
  reloadCollections();
});

// 焦点不在输入框时，阻止老内核的 Backspace 后退行为。
window.addEventListener('keydown', (e) => {
  if (e.key !== 'Backspace') return;
  const t = e.target || {};
  const tag = (t.tagName || '').toUpperCase();
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || t.isContentEditable) return;
  e.preventDefault();
});
window.addEventListener('hashchange', () => {
  const v = $('#view');
  const h = location.hash || '#/overview';
  if (v && rt.lastViewHash !== h) viewScroll.set(rt.lastViewHash, v.scrollTop);
  rt.lastViewHash = h;
  route();
});
// 关标签/刷新时设置页还有没保存的改动：让浏览器弹原生的离开确认。
window.addEventListener('beforeunload', (e) => {
  if (!formDirty()) return;
  e.preventDefault();
  e.returnValue = '';
});

$('#loginForm').addEventListener('submit', doLogin);
$('#alertBtn').addEventListener('click', (e) => {
  e.stopPropagation();
  toggleAlerts();
});
$('#navToggle').addEventListener('click', (e) => {
  e.stopPropagation();
  const nav = $('#nav');
  if (!nav.classList.toggle('nav-open')) return;
  const bar = document.querySelector('.topbar');
  const r = bar ? bar.getBoundingClientRect() : $('#navToggle').getBoundingClientRect();
  nav.style.top = r.bottom + 6 + 'px';
  nav.style.left = Math.max(8, r.left) + 'px';
});
$('#nav').addEventListener('click', (e) => {
  if (e.target.closest('a')) $('#nav').classList.remove('nav-open');
});
document.addEventListener('click', (e) => {
  if (!e.target.closest('#navToggle') && !e.target.closest('#nav')) {
    const nav = $('#nav');
    if (nav) nav.classList.remove('nav-open');
  }
  if (e.target.closest('#alertPop')) return;
  const pop = $('#alertPop');
  if (pop) pop.classList.add('hidden');
});
$('#themeBtn').addEventListener('click', () => {
  applyTheme(document.documentElement.dataset.theme === 'light' ? 'dark' : 'light');
});
document.addEventListener('keydown', (e) => {
  if (e.key !== 'Escape') return;
  const coverModal = $('#coverModal');
  if (coverModal && !coverModal.classList.contains('hidden')) {
    closeCoverModal();
    return;
  }
  const dir = $('#dirModal');
  if (dir && !dir.classList.contains('hidden')) {
    dir.classList.add('hidden');
    return;
  }
  const libModal = $('#libModal');
  if (libModal && !libModal.classList.contains('hidden')) {
    closeLibModal();
    return;
  }
  if (rt.pwTarget) {
    closePwModal();
    return;
  }
  if (rt.userDetail) closeUserDetail();
});
$('#logout').addEventListener('click', logout);
$('#pwForm').addEventListener('submit', submitPwModal);
$('#pwCancel').addEventListener('click', closePwModal);
$('#dirPick').addEventListener('click', () => {
  if (rt.dirState && rt.dirState.path) addLibPath(rt.dirState.path);
});
const dirPickContinue = $('#dirPickContinue');
if (dirPickContinue) {
  dirPickContinue.addEventListener('click', () => {
    if (rt.dirState && rt.dirState.path) addLibPath(rt.dirState.path, { keepOpen: true });
  });
}
$('#dirUp').addEventListener('click', async () => {
  if (!rt.dirState) return;
  // 一直可以退到根目录，方便选择 /资料库 这类自定义挂载点。
  rt.dirState.path = rt.dirState.path.replace(/\/+$/, '').replace(/\/[^/]+$/, '') || '/';
  await loadDirPicker();
});
export const goManualDir = async () => {
  if (!rt.dirState) return;
  const p = ($('#dirManual').value || '').trim();
  if (!p) return;
  rt.dirState.path = p;
  await loadDirPicker();
};
$('#dirGo').addEventListener('click', goManualDir);
$('#dirRoots').addEventListener('change', async (e) => {
  if (!rt.dirState) return;
  const p = (e.target.value || '').trim();
  if (!p) return;
  rt.dirState.path = p;
  await loadDirPicker();
});
$('#dirManual').addEventListener('keydown', (e) => {
  if (e.key === 'Enter') {
    e.preventDefault();
    goManualDir();
  }
});
$('#dirCancel').addEventListener('click', () => $('#dirModal').classList.add('hidden'));
$('#dirModal').addEventListener('click', (e) => {
  if (e.target.id === 'dirModal') $('#dirModal').classList.add('hidden');
});
$('#userModalClose').addEventListener('click', closeUserDetail);
$('#coverClose').addEventListener('click', closeCoverModal);
$('#coverModal').addEventListener('click', (e) => {
  if (e.target.id === 'coverModal') closeCoverModal();
});
$('#userModal').addEventListener('click', (e) => {
  if (e.target.id === 'userModal') closeUserDetail();
});
$('#scanBtn').addEventListener('click', () => {
  handleAction('scan', $('#scanBtn')).catch((err) => toast(err.message, true));
});
$('#search').addEventListener('keydown', (e) => {
  if (e.key !== 'Enter') return;
  const term = e.target.value.trim();
  if (!term) return;
  location.hash = '#/search/' + encodeURIComponent(term);
});

// 初始管理员仍是默认密码时提示改密；改过密码后接口不再返回该标记。
export function loadBootstrapHint() {
  fetch('/System/Info/Public').then((r) => r.json()).then((d) => {
    if (!d || !d.BootstrapDefaultAdmin) return;
    const text = `首次登录默认账号 ${d.BootstrapAdminName || 'Lime'} / change-me，登录后请立即修改`;
    const hint = $('#loginHint');
    if (hint) {
      hint.textContent = text;
      hint.classList.remove('hidden');
    }
    const banner = $('#bootstrapBanner');
    if (banner) {
      banner.textContent = text;
      banner.classList.remove('hidden');
    }
  }).catch(() => {});
}
loadBootstrapHint();

// 启动：有 token 先试，失效则回登录页
(async () => {
  if (!state.token) {
    showLogin();
    return;
  }
  try {
    await enterApp();
  } catch (e) {
    showLogin();
  }
})();