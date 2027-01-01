// 基础工具：DOM/存储/全局状态(state, rt)/格式化/toast 与确认弹层/API 请求/主题
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { logout } from './auth.js';

export const $ = (sel, root = document) => root.querySelector(sel);
// 已配置的密钥在输入框里回显这个占位值；保存时原样带回会被前后端一起跳过。
export const SECRET_MASK = '********';
export const boot = $('#boot');
export const hideBoot = () => { if (boot) boot.remove(); };

// 部分 WebView 关闭了 DOM Storage，直接访问 localStorage 会抛异常，
// 整份脚本会停在初始化阶段，页面永远卡在启动图。这里统一兜底。
export const store = {
  get(k) { try { return localStorage.getItem(k) || ''; } catch (e) { return ''; } },
  set(k, v) { try { localStorage.setItem(k, v); } catch (e) {} },
  del(k) { try { localStorage.removeItem(k); } catch (e) {} },
};
export function readStoredUser() {
  try { return JSON.parse(store.get('lime.user') || 'null'); } catch (e) { return null; }
}

// #view 是滚动容器：记录离开页面时的位置，返回时恢复；新页面从顶部开始。
export const viewScroll = new Map();

export const state = {
  token: store.get('lime.token') || '',
  user: readStoredUser(),
  stats: null,
  statsAt: 0,
  systemTab: 'basic',
  storage: null,
  attention: null,
  attentionTab: 'notmdb',
  list: null,
  libEdit: null,
  libModal: false,
  libGlobal: null,
  libSnapshot: '',
  libAdvOpen: null,
  libScanTimer: 0,
  libBrowsePath: '',
  libPaths: null,
  libDraft: null,
  libCache: [],
  libRoots: [],
  coverPreviewOpen: false,
  apiKeys: [],
  keyUsers: [],
  newKey: null,
  // 合集管理页的筛选、分页条件与编辑草稿。
  colSearch: '',
  colSource: '',
  colLibrary: '',
  colStart: 0,
  colLimit: 50,
  colEdit: null,
};

// 视口外海报卸载：长列表滚动时释放看不到的位图，回来再从 7 天 HTTP 缓存恢复。
export const opsLazyImgs = ('IntersectionObserver' in window)
  ? new IntersectionObserver((entries) => {
    entries.forEach((en) => {
      const img = en.target;
      if (en.isIntersecting) {
        if (!img.dataset.src) return;
        img.setAttribute('src', img.dataset.src);
        if (img.dataset.srcset) img.setAttribute('srcset', img.dataset.srcset);
        delete img.dataset.src;
        delete img.dataset.srcset;
      } else if (!img.dataset.src) {
        const src = img.getAttribute('src');
        if (!src) return;
        img.dataset.src = src;
        const set = img.getAttribute('srcset');
        if (set) img.dataset.srcset = set;
        img.removeAttribute('src');
        img.removeAttribute('srcset');
      }
    });
  }, { rootMargin: '200% 0px' })
  : null;

// ---------- 主题 ----------
// 图标用内联 SVG，避免部分安卓机型缺少 ☀/☾ 字形显示成方块。
export const ICON_SUN = '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/></svg>';
export const ICON_MOON = '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z"/></svg>';

export function applyTheme(theme) {
  document.documentElement.dataset.theme = theme;
  store.set('lime.theme', theme);
  const btn = $('#themeBtn');
  if (btn) btn.innerHTML = theme === 'light' ? ICON_MOON : ICON_SUN;
}

export function initTheme() {
  const saved = store.get('lime.theme');
  const light = window.matchMedia && window.matchMedia('(prefers-color-scheme: light)').matches;
  applyTheme(saved || (light ? 'light' : 'dark'));
}

// ---------- 工具 ----------
export const esc = (s) => String(s === undefined || s === null ? '' : s).replace(/[&<>"']/g, (c) => ({
  '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
}[c]));

export const TYPE_LABEL = { Movie: '电影', Series: '剧集', Season: '季', Episode: '单集' };
export const FAILURE_KIND = {
  not_found: 'TMDB ID 失效', api_error: '接口错误',
  poster: '海报下载失败', backdrop: '背景图下载失败', logo: '标题图下载失败',
};
// 与后端 localPlayers 保持一致；新增播放器两边都要改。
export const LOCAL_PLAYERS = [
  ['vlc', 'VLC'],
  ['potplayer', 'PotPlayer'],
  ['mpv', 'MPV'],
  ['iina', 'IINA（macOS）'],
  ['infuse', 'Infuse（iOS / macOS）'],
];

export function fmtTicks(t) {
  if (!t) return '0:00';
  const total = Math.floor(t / 10000000);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  return h > 0
    ? `${h}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
    : `${m}:${String(s).padStart(2, '0')}`;
}

export function fmtBytes(n) {
  if (!n) return '—';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return `${n.toFixed(i > 0 ? 1 : 0)} ${units[i]}`;
}

export function fmtUnix(t) {
  return t ? new Date(t * 1000).toLocaleString('zh-CN', { hour12: false }) : '—';
}

export function fmtUptime(sec) {
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d) return `${d} 天 ${h} 小时`;
  if (h) return `${h} 小时 ${m} 分`;
  return `${m} 分`;
}

// 任务耗时：一分钟内用秒，长任务按分/时/天降级，零头为 0 时省略。
export function fmtDuration(sec) {
  sec = Math.max(0, Math.floor(Number(sec) || 0));
  if (sec < 60) return `${sec} 秒`;
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  if (d) return h ? `${d} 天 ${h} 小时` : `${d} 天`;
  if (h) return m ? `${h} 小时 ${m} 分` : `${h} 小时`;
  return s ? `${m} 分 ${s} 秒` : `${m} 分`;
}

// 定时任务下次运行：显示「今天/明天 HH:MM（约 x 小时后）」。
export function fmtNextRun(ts) {
  if (!ts) return '';
  const d = new Date(ts * 1000);
  const now = new Date();
  const hhmm = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
  const sameDay = d.toDateString() === now.toDateString();
  const mins = Math.round((ts * 1000 - Date.now()) / 60000);
  let rel = '';
  if (mins >= 0 && mins < 60) rel = `${mins} 分钟后`;
  else if (mins >= 60 && mins < 1440) rel = `${Math.round(mins / 60)} 小时后`;
  return `${sameDay ? '今天' : '明天'} ${hhmm}${rel ? `（${rel}）` : ''}`;
}
export function toast(msg, isErr = false) {
  const el = $('#toast');
  el.textContent = msg;
  el.className = 'toast' + (isErr ? ' err' : '');
  clearTimeout(rt.toastTimer);
  rt.toastTimer = setTimeout(() => el.classList.add('hidden'), 3000);
}

// 高危操作统一确认弹层：样式和页面一致、能展示多行影响说明、确认后立即锁按钮。
// 返回 Promise<boolean>；用 await confirmDialog('...', { title, danger: true }) 调用。
// 原生 confirm() 无法带多行说明、不能防连点，也不跟随主题，所以高危操作不再用它。
export function confirmDialog(message, opts) {
  const o = opts || {};
  return new Promise((resolve) => {
    const overlay = document.createElement('div');
    overlay.className = 'modal';
    overlay.setAttribute('role', 'alertdialog');
    overlay.setAttribute('aria-modal', 'true');
    overlay.innerHTML = `<div class="modal-card confirm-card">
      <h3>${esc(o.title || '请确认')}</h3>
      <p class="confirm-msg">${esc(message)}</p>
      <div class="modal-actions">
        <button type="button" class="ghost" data-cf="cancel">取消</button>
        <button type="button" class="${o.danger ? 'danger' : 'primary'}" data-cf="ok">${esc(o.okLabel || '确定')}</button>
      </div>
    </div>`;
    let done = false;
    const onKey = (e) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        close(false);
      }
    };
    const close = (result) => {
      if (done) return;
      done = true;
      document.removeEventListener('keydown', onKey, true);
      overlay.remove();
      resolve(result);
    };
    overlay.addEventListener('click', (e) => {
      if (e.target === overlay) { close(false); return; }
      const btn = e.target.closest('[data-cf]');
      if (!btn || btn.disabled) return;
      if (btn.dataset.cf === 'cancel') { close(false); return; }
      // 立刻禁用两个按钮再关闭，连点只会得到一次 true。
      overlay.querySelectorAll('[data-cf]').forEach((b) => { b.disabled = true; });
      close(true);
    });
    document.addEventListener('keydown', onKey, true);
    document.body.appendChild(overlay);
    const ok = overlay.querySelector('[data-cf="ok"]');
    if (ok) ok.focus();
  });
}

// ---------- API ----------
export async function api(path, opts = {}) {
  const seq = rt.routeSeq;
  const headers = Object.assign({ 'Content-Type': 'application/json' }, opts.headers || {});
  if (state.token) headers['X-Emby-Token'] = state.token;
  // 老 WebView 可能没有 AbortController：没有就退化成普通请求，不影响业务。
  const ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null;
  const timer = setTimeout(() => { if (ctrl) ctrl.abort(); }, 20000);
  let res;
  try {
    const init = Object.assign({}, opts, { headers: headers });
    if (ctrl) init.signal = ctrl.signal;
    res = await fetch(path, init);
  } catch (e) {
    if (e && e.name === 'AbortError') throw new Error('请求超时，请检查网络');
    throw e;
  } finally {
    clearTimeout(timer);
  }
  // 页面已经切走：慢请求的结果不能再覆盖当前页面。
  if (seq !== rt.routeSeq) {
    const e = new Error('请求已取消');
    e.stale = true;
    throw e;
  }
  if (res.status === 401) {
    logout();
    throw new Error('登录已失效，请重新登录');
  }
  if (!res.ok) {
    const text = await res.text().catch(() => '');
    throw new Error(text || `HTTP ${res.status}`);
  }
  if (res.status === 204) return null;
  const ct = res.headers.get('content-type') || '';
  return ct.includes('application/json') ? res.json() : res.text();
}

// rt 收拢原先散落的模块级可变变量（原 let），跨模块通过 rt.xxx 读写。
export const rt = {
  routeSeq: 0,
  taskPollTimer: null,
  lastViewHash: location.hash || '#/overview',
  toastTimer: 0,
  statsPromise: null,
  statsPromiseSeq: -1,
  formBaseline: null, // Map<字段 key, 值|勾选状态>
  renderedHash: '', // 当前实际渲染的 hash，取消离开时用它把地址栏改回来
  sortDrag: null, // 正在拖
  sortPending: null, // 已按下，等待鼠标移动阈值 / 手机长按
  sortLongPress: 0,
  dirState: null,
  userPollTimer: null,
  logFollowTimer: null,
  logFetchSeq: 0,
  segTargetsOpen: false,
  segTargetPollTimer: 0,
  sourceNamePresets: {},
  coverChanged: false,
  userDetail: null,
  pwTarget: null,
  logSearchTimer: 0,
};
