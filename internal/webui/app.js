(() => {
  'use strict';

  const $ = (sel, root = document) => root.querySelector(sel);
  // 已配置的密钥在输入框里回显这个占位值；保存时原样带回会被前后端一起跳过。
  const SECRET_MASK = '********';
  let routeSeq = 0;
  let taskPollTimer = null;
  const boot = $('#boot');
  const hideBoot = () => { if (boot) boot.remove(); };

  // 部分 WebView 关闭了 DOM Storage，直接访问 localStorage 会抛异常，
  // 整份脚本会停在初始化阶段，页面永远卡在启动图。这里统一兜底。
  const store = {
    get(k) { try { return localStorage.getItem(k) || ''; } catch (e) { return ''; } },
    set(k, v) { try { localStorage.setItem(k, v); } catch (e) {} },
    del(k) { try { localStorage.removeItem(k); } catch (e) {} },
  };
  function readStoredUser() {
    try { return JSON.parse(store.get('lime.user') || 'null'); } catch (e) { return null; }
  }

  // #view 是滚动容器：记录离开页面时的位置，返回时恢复；新页面从顶部开始。
  const viewScroll = new Map();
  let lastViewHash = location.hash || '#/overview';

  const state = {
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
  const opsLazyImgs = ('IntersectionObserver' in window)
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

  // ---------- 主题 ----------
  // 图标用内联 SVG，避免部分安卓机型缺少 ☀/☾ 字形显示成方块。
  const ICON_SUN = '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/></svg>';
  const ICON_MOON = '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z"/></svg>';

  function applyTheme(theme) {
    document.documentElement.dataset.theme = theme;
    store.set('lime.theme', theme);
    const btn = $('#themeBtn');
    if (btn) btn.innerHTML = theme === 'light' ? ICON_MOON : ICON_SUN;
  }

  function initTheme() {
    const saved = store.get('lime.theme');
    const light = window.matchMedia && window.matchMedia('(prefers-color-scheme: light)').matches;
    applyTheme(saved || (light ? 'light' : 'dark'));
  }
  initTheme();

  // ---------- 工具 ----------
  const esc = (s) => String(s === undefined || s === null ? '' : s).replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[c]));

  const TYPE_LABEL = { Movie: '电影', Series: '剧集', Season: '季', Episode: '单集' };
  const FAILURE_KIND = {
    not_found: 'TMDB ID 失效', api_error: '接口错误',
    poster: '海报下载失败', backdrop: '背景图下载失败', logo: '标题图下载失败',
  };
  // 与后端 localPlayers 保持一致；新增播放器两边都要改。
  const LOCAL_PLAYERS = [
    ['vlc', 'VLC'],
    ['potplayer', 'PotPlayer'],
    ['mpv', 'MPV'],
    ['iina', 'IINA（macOS）'],
    ['infuse', 'Infuse（iOS / macOS）'],
  ];

  function fmtTicks(t) {
    if (!t) return '0:00';
    const total = Math.floor(t / 10000000);
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const s = total % 60;
    return h > 0
      ? `${h}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
      : `${m}:${String(s).padStart(2, '0')}`;
  }

  function fmtBytes(n) {
    if (!n) return '—';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    let i = 0;
    while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
    return `${n.toFixed(i > 0 ? 1 : 0)} ${units[i]}`;
  }

  function fmtUnix(t) {
    return t ? new Date(t * 1000).toLocaleString('zh-CN', { hour12: false }) : '—';
  }

  function fmtUptime(sec) {
    const d = Math.floor(sec / 86400);
    const h = Math.floor((sec % 86400) / 3600);
    const m = Math.floor((sec % 3600) / 60);
    if (d) return `${d} 天 ${h} 小时`;
    if (h) return `${h} 小时 ${m} 分`;
    return `${m} 分`;
  }

  // 任务耗时：一分钟内用秒，长任务按分/时/天降级，零头为 0 时省略。
  function fmtDuration(sec) {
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
  function fmtNextRun(ts) {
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

  let toastTimer = 0;
  function toast(msg, isErr = false) {
    const el = $('#toast');
    el.textContent = msg;
    el.className = 'toast' + (isErr ? ' err' : '');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.classList.add('hidden'), 3000);
  }

  // ---------- API ----------
  async function api(path, opts = {}) {
    const seq = routeSeq;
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
    if (seq !== routeSeq) {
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

  // ---------- 登录 ----------
  function isAdmin() {
    return !!(state.user && state.user.Policy && state.user.Policy.IsAdministrator);
  }

  function applyRoleUI() {
    const admin = isAdmin();
    const nu = $('#navUsers');
    const nk = $('#navKeys');
    const nl = $('#navLibraries');
    const nh = $('#navHistory');
    const nn = $('#navNotify');
    if (nu) nu.classList.toggle('hidden', !admin);
    if (nk) nk.classList.toggle('hidden', !admin);
    if (nl) nl.classList.toggle('hidden', !admin);
    if (nh) nh.classList.toggle('hidden', !admin);
    if (nn) nn.classList.toggle('hidden', !admin);
  }

  function showLogin() {
    // 登录成功时卡片带着 leaving（opacity:0 的退场动画）被隐藏了，
    // 退出登录时去掉这些状态类，否则重新显示出来是一块空白。
    hideBoot();
    const card = $('#loginForm');
    if (card) card.classList.remove('leaving', 'authing', 'shake');
    $('#app').classList.add('hidden');
    $('#login').classList.remove('hidden');
    $('#luser').focus();
  }

  function logout() {
    if (userDetail) closeUserDetail();
    const token = state.token;
    if (token) {
      // 吊销服务端 token；失败也不影响本地退出
      fetch('/Sessions/Logout', { method: 'POST', headers: { 'X-Emby-Token': token } })
        .catch(() => {});
    }
    state.token = '';
    state.user = null;
    store.del('lime.token');
    store.del('lime.user');
    showLogin();
  }

  async function doLogin(ev) {
    ev.preventDefault();
    const err = $('#loginErr');
    const btn = $('#loginBtn');
    const card = $('#loginForm');
    if (btn.disabled) return;
    err.classList.add('hidden');
    const username = $('#luser').value.trim();
    const pw = $('#lpass').value;
    // 点了就立刻给反馈：禁用按钮 + 文案 + 转圈，避免看起来没反应又连点。
    btn.disabled = true;
    btn.classList.add('busy');
    btn.textContent = '登录中…';
    card.classList.add('authing');
    try {
      const res = await fetch('/Users/AuthenticateByName', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'Authorization': 'MediaBrowser Client="LiMe Web", Device="Browser", DeviceId="lime-web", Version="1.0"',
        },
        body: JSON.stringify({ Username: username, Pw: pw }),
      });
      if (!res.ok) throw new Error(res.status === 401 ? '用户名或密码错误' : `登录失败（${res.status}）`);
      const data = await res.json();
      state.token = data.AccessToken;
      state.user = data.User;
      store.set('lime.token', state.token);
      store.set('lime.user', JSON.stringify(state.user));
      $('#lpass').value = '';
      card.classList.remove('authing');
      card.classList.add('leaving');
      if (!matchMedia('(prefers-reduced-motion: reduce)').matches) {
        await new Promise((r) => setTimeout(r, 260));
      }
      await enterApp();
    } catch (e) {
      card.classList.remove('authing', 'leaving');
      err.textContent = e.message;
      err.classList.remove('hidden');
      card.classList.add('shake');
      setTimeout(() => card.classList.remove('shake'), 460);
    } finally {
      btn.disabled = false;
      btn.classList.remove('busy');
      btn.textContent = '登录';
    }
  }

  // ---------- 启动 ----------
  async function enterApp() {
    // 校验 token 并刷新用户信息
    const me = await api('/Users/Me');
    // 运维面板只对管理员开放，普通用户直接回媒体库。
    if (!(me.Policy && me.Policy.IsAdministrator)) {
      location.replace('/');
      return;
    }
    $('#login').classList.add('hidden');
    $('#app').classList.remove('hidden');
    hideBoot();
    state.user = me;
    store.set('lime.user', JSON.stringify(me));
    $('#userName').textContent = me.Name;
    applyRoleUI();
    await ensureStats();
    if (!location.hash) {
      location.hash = '#/overview'; // 触发 hashchange → route
    } else {
      await route();
    }
  }

  const STATS_TTL = 15000;
  let statsPromise = null;
  let statsPromiseSeq = -1;

  // 概览、媒体库、系统页都会用到统计。统计要扫全库，跨页面来回切时
  // 没必要每次都重算：15 秒内复用，库有增删改时强制刷新。
  // 并发调用共享同一个 in-flight 请求，避免概览页路由和 renderOverview
  // 各发一次 /web/api/stats。
  // 只共享同一路由代次的请求：切页后旧请求会按 stale 失败，不能把
  // 这个 rejected promise 交给新页面，否则新页面会直接不渲染。
  async function ensureStats(force = false) {
    if (!force && state.stats && state.statsAt && Date.now() - state.statsAt < STATS_TTL) {
      renderAlerts(state.stats);
      return state.stats;
    }
    if (!force && statsPromise && statsPromiseSeq === routeSeq) return statsPromise;
    const seq = routeSeq;
    const p = (async () => {
      const data = await api('/web/api/stats');
      if (seq !== routeSeq) return null;
      state.stats = data;
      state.statsAt = Date.now();
      renderSideFoot();
      renderAlerts(data);
      return data;
    })();
    statsPromise = p;
    statsPromiseSeq = seq;
    // Promise.finally 是 ES2018；老 WebView 用 then 的两种结局代替。
    const clearStatsPromise = () => {
      if (statsPromise === p) {
        statsPromise = null;
        statsPromiseSeq = -1;
      }
    };
    p.then(clearStatsPromise, clearStatsPromise);
    return p;
  }

  // ---------- 说明文字折叠 ----------
  // 同一个面板里连续的说明合成一个折叠块：显示第一段 + 一个「展开」，
  // 点开才看到全部，避免每段都挂一个按钮。太短的说明保持原样。
  const HINT_MIN_TOTAL = 80;

  function foldHints(root) {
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

  function watchHints() {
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
  function renderAlerts(stats) {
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

  function toggleAlerts() {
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

  function renderSideFoot() {
    const s = state.stats;
    if (!s) return;
    const scan = s.Scan || {};
    const dot = scan.Running ? 'running' : (scan.LastError ? 'fail' : 'done');
    $('#sideFoot').innerHTML =
      `${esc(s.ServerName)} <span class="muted">${esc(s.ProductVersion || 'dev')}</span><br>
       已运行 ${fmtUptime(s.UptimeSec || 0)}<br>
       <span class="dot ${dot}"></span> ${scan.Running ? '扫描中' : '空闲'}`;
  }

  function markActiveNav() {
    const hash = location.hash || '#/overview';
    document.querySelectorAll('#nav a').forEach((a) => {
      a.classList.toggle('active', a.getAttribute('href') === hash);
    });
  }

  // ---------- 路由 ----------
  async function route() {
    routeSeq++;
    const restoreViewScroll = viewScroll.get(location.hash || '#/overview') || 0;
    // 部分 WebView 重绘后会丢焦点，空格/删除键落到页面上会滚动或后退。
    const searchEl = $('#search');
    const keepSearchFocus = document.activeElement === searchEl;
    if (taskPollTimer) { clearInterval(taskPollTimer); taskPollTimer = null; }
    stopUserPolling();
    if (userDetail) closeUserDetail();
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

  // ---------- 待处理 ----------
  async function renderAttention(force) {
    $('#crumb').textContent = '待处理';
    // 首屏只拉计数（很快），具体列表按当前标签页再请求，切标签时按需加载。
    const stale = !state.attentionAt || Date.now() - state.attentionAt > 60000;
    if (force || stale || !state.attention) {
      state.attention = await api('/web/api/attention');
      state.attentionAt = Date.now();
      state.attentionList = {};
    }
    if (!state.attentionTab) state.attentionTab = 'notmdb';
    await ensureAttentionList(state.attentionTab, force);
    paintAttention();
  }

  // 单类列表最多缓存 60 秒；切回同一个标签不再请求。
  async function ensureAttentionList(kind, force) {
    state.attentionList = state.attentionList || {};
    const hit = state.attentionList[kind];
    if (!force && hit && Date.now() - hit.at < 60000) {
      mergeAttentionList(kind, hit.data);
      return;
    }
    const data = await api(`/web/api/attention?kind=${encodeURIComponent(kind)}`);
    state.attentionList[kind] = { at: Date.now(), data };
    mergeAttentionList(kind, data);
  }

  function mergeAttentionList(kind, data) {
    if (!data) return;
    if (data.Counts) state.attention.Counts = data.Counts;
    if (kind === 'notmdb') state.attention.NoTmdb = data.NoTmdb || [];
    else if (kind === 'failures') state.attention.Failures = data.Failures || [];
    else if (kind === 'missing') state.attention.MissingArt = data.MissingArt || [];
    else if (kind === 'dups') state.attention.Duplicates = data.Duplicates || [];
  }

  function paintAttention() {
    const d = state.attention || {};
    const c = d.Counts || {};
    const tab = state.attentionTab || 'notmdb';
    const n = (k) => Number(c[k] || 0);
    const tabs = [
      ['notmdb', '待识别', n('NoTmdb')],
      ['failures', '刮削失败', n('Failures')],
      ['missing', '缺图', n('MissingArtwork')],
      ['dups', '重复条目', n('Duplicates')],
    ];
    const tabHTML = tabs.map(([k, label, count]) =>
      `<button data-action="attention-tab" data-tab="${k}" class="${tab === k ? 'active' : ''}">${label} <span class="muted">${count}</span></button>`).join('');

    let body = '';
    if (tab === 'failures') {
      const failName = (f) => ((f.Type === 'Season' || f.Type === 'Episode') && f.SeriesName
        ? `${f.SeriesName} · ${f.Name}` : f.Name);
      const rows = (d.Failures || []).map((f) => {
        const gone = !f.Name && !f.Type;
        return `<tr>
        <td><input type="checkbox" class="attn-check" value="${esc(f.ItemId)}"></td>
        <td>${gone
          ? `<span class="muted">条目已不存在</span><br><code>${esc(f.ItemId)}</code>`
          : `<a href="/#/item/${encodeURIComponent(f.ItemId)}" target="_blank">${esc(failName(f))}</a>`}</td>
        <td>${esc(TYPE_LABEL[f.Type] || f.Type || '—')}</td>
        <td>${esc(FAILURE_KIND[f.Kind] || f.Kind)}</td>
        <td class="muted" style="max-width:360px;word-break:break-all">${esc(f.Detail || '')}</td>
        <td class="muted" style="max-width:360px;word-break:break-all">${esc(f.Path || '')}</td>
        <td>${gone ? '<span class="muted">—</span>' : `<button data-action="retry-one" data-id="${esc(f.ItemId)}">重试</button>`}</td>
      </tr>`;
      }).join('') || '<tr><td colspan="7" class="muted">没有刮削失败</td></tr>';
      body = `<table><thead><tr><th></th><th>名称</th><th>类型</th><th>问题</th><th>详情</th><th>路径</th><th></th></tr></thead><tbody>${rows}</tbody></table>`;
    } else if (tab === 'missing') {
      const rows = (d.MissingArt || []).map((it) => {
        const miss = [it.MissingPoster ? '缺海报' : '', it.MissingBackdrop ? '缺背景图' : ''].filter(Boolean).join(' / ');
        return `<tr>
          <td><input type="checkbox" class="attn-check" value="${esc(it.Id)}"></td>
          <td><a href="/#/item/${encodeURIComponent(it.Id)}" target="_blank">${esc(it.Name)}</a></td>
          <td>${esc(TYPE_LABEL[it.Type] || it.Type)}${it.ProductionYear ? ' · ' + it.ProductionYear : ''}</td>
          <td>${esc(miss)}</td>
          <td class="muted" style="max-width:420px;word-break:break-all">${esc(it.Path || '')}</td>
          <td><button data-action="retry-one" data-id="${esc(it.Id)}">重试</button></td>
        </tr>`;
      }).join('') || '<tr><td colspan="6" class="muted">没有缺图条目</td></tr>';
      const noArt = n('NoArtwork');
      body = `${noArt > 0
        ? `<p class="muted" style="margin:0 0 8px">另有 ${noArt} 条经 TMDB 确认本身没有图，已从列表忽略，一个月后自动复查。</p>` : ''}
        <table><thead><tr><th></th><th>名称</th><th>类型</th><th>缺失</th><th>路径</th><th></th></tr></thead><tbody>${rows}</tbody></table>`;
    } else if (tab === 'dups') {
      const groups = (d.Duplicates || []).map((g) => `<div class="panel" style="margin-top:10px">
        <h3>TMDB ${esc(g.TmdbId)} · ${esc(TYPE_LABEL[g.Type] || g.Type)}</h3>
        <table><thead><tr><th>名称</th><th>路径</th><th></th></tr></thead><tbody>
        ${(g.Items || []).map((it) => `<tr>
          <td><a href="/#/item/${encodeURIComponent(it.Id)}" target="_blank">${esc(it.Name)}</a></td>
          <td class="muted" style="word-break:break-all">${esc(it.Path || '')}</td>
          <td><a class="btn" href="/#/item/${encodeURIComponent(it.Id)}" target="_blank">详情</a></td>
        </tr>`).join('')}
        </tbody></table></div>`).join('') || '<div class="empty">没有重复条目</div>';
      body = `<p class="muted" style="margin:0 0 8px">同一 TMDB ID 对应多个条目。分属不同媒体库的，通常是同一部片放在不同分类下的正常情况，不需要处理；只有同一媒体库内出现重复才需要检查。这里只做提示，不会自动合并或删除。</p>${groups}`;
    } else {
      const rows = (d.NoTmdb || []).map((it) => `<tr>
        <td><a href="/#/item/${encodeURIComponent(it.Id)}" target="_blank">${esc(it.Name)}</a></td>
        <td>${esc(TYPE_LABEL[it.Type] || it.Type)}${it.ProductionYear ? ' · ' + it.ProductionYear : ''}</td>
        <td class="muted" style="max-width:520px;word-break:break-all">${esc(it.Path || '')}</td>
        <td><a class="btn" href="/#/item/${encodeURIComponent(it.Id)}" target="_blank">去识别</a></td>
      </tr>`).join('') || '<tr><td colspan="4" class="muted">没有待识别的条目；已有本地 .nfo 元数据的条目不会列在这里</td></tr>';
      body = `<table><thead><tr><th>名称</th><th>类型</th><th>路径</th><th></th></tr></thead><tbody>${rows}</tbody></table>`;
    }

    const canRetry = tab === 'failures' || tab === 'missing';
    const disabledTip = '当前没有可重试的条目';
    const oneClick = tab === 'failures'
      ? `<button data-action="retry-all-failures"${n('Failures') > 0 ? '' : ` disabled title="${disabledTip}"`}>一键重试</button>`
      : tab === 'missing'
        ? `<button data-action="art-backfill"${n('MissingArtwork') > 0 ? '' : ` disabled title="${disabledTip}"`}>一键补齐缺图</button>`
        : '';
    const hint = tab === 'failures'
      ? '「一键重试」会在后台重新刮削全部失败条目，完成后刷新列表；ID 失效的条目重试仍会失败，请打开详情页使用「手动识别」。'
      : tab === 'missing'
        ? '「一键补齐缺图」会按 TMDB 重新下载缺失的海报/背景图；已确认 TMDB 本身没有图的条目会自动忽略。'
        : tab === 'dups'
          ? '跨媒体库重复通常是同一部片放在不同分类下的正常情况，不需要处理；只有同一媒体库内出现重复才需要检查。'
          : '待识别条目没有 TMDB ID，也没有本地 .nfo 元数据；已有本地 .nfo 的条目不会列在这里。';
    $('#view').innerHTML = `
      <div class="panel">
        <div class="tabs">${tabHTML}</div>
        <div class="row" style="margin:10px 0">
          ${canRetry ? '<button class="primary" data-action="retry-selected">重试选中</button>' : ''}
          ${oneClick}
          <button data-action="attention-refresh">刷新</button>
          <span class="muted">${hint}</span>
        </div>
        ${body}
      </div>`;
  }

  async function retryAttention(ids) {
    const list = (ids || []).filter(Boolean);
    if (!list.length) return toast('先勾选要重试的条目', true);
    try {
      const r = await api('/web/api/attention/retry', {
        method: 'POST',
        body: JSON.stringify({ ItemIds: list }),
      });
      toast(`已提交 ${r.Items || list.length} 条，后台重新刮削中`);
      setTimeout(() => renderAttention(true), 4000);
    } catch (e) {
      toast(e.message, true);
    }
  }

  const TASK_STATE_LABEL = {
    running: '运行中', queued: '排队中', paused: '已暂停', idle: '空闲', partial: '未跑完', error: '出错', off: '未启用',
  };
  const TASK_PHASE_LABEL = {
    walk: '遍历目录', apply: '写库', commit: '提交事务', index: '建索引',
    prune: '清理', cleanup: '清理空壳', optimize: '优化数据库',
  };
  const TASK_POST_PHASE = { index: true, prune: true, cleanup: true, optimize: true };

  function taskDot(st) {
    return st === 'running' ? 'running'
      : st === 'error' ? 'fail'
        : st === 'partial' ? 'partial'
          : st === 'queued' ? '' : st === 'paused' ? '' : st === 'off' ? '' : 'done';
  }
  function fmtCount(n) {
    n = n || 0;
    if (n >= 100000000) return (n / 100000000).toFixed(1) + '亿';
    if (n >= 10000) return (n / 10000).toFixed(1) + '万';
    return String(n);
  }
  function pctLabel(cur, total) {
    if (!total || total <= 0) return '0';
    const p = (cur * 100) / total;
    return p > 0 && p < 10 ? p.toFixed(1) : String(Math.round(p));
  }
  function determinateBar(cur, total, label) {
    // 宽度用小数，29 万条里前几百条的进度也能看到一条细线；
    // 文案的百分比同样保留小数（<10% 时），不再四舍五入成 0。
    const pct = Math.min(100, total > 0 ? (cur * 100) / total : 0);
    return `<div class="task-bar"><div class="play-bar"><i style="width:${pct.toFixed(2)}%"></i></div>
      <span class="muted">${label || `${fmtCount(cur)}/${fmtCount(total)}（${pctLabel(cur, total)}%）`}</span></div>`;
  }
  function indeterminateBar(label) {
    return `<div class="task-bar"><div class="play-bar indeterminate"><i></i></div>
      <span class="muted">${label}</span></div>`;
  }

  // 扫描的进度按阶段分三种：
  //   1. 收尾阶段（建索引/清理/优化）有独立计数就画独立进度；
  //   2. 遍历结束、写库总数已知才画真实百分比；
  //   3. 遍历中分母未知，只画不确定条 + 已遍历数，绝不拿旧库片源数硬算。
  function scanProgressHTML(t) {
    // Processed 已经包含失败数（后端 Current = 成功 + 失败），不能再加一次。
    const done = t.Processed || 0;
    const failed = t.Failed ? ` · 失败 ${fmtCount(t.Failed)}` : '';
    const phaseLabel = TASK_PHASE_LABEL[t.Phase] || t.Phase || '';
    if (t.Phase && TASK_POST_PHASE[t.Phase]) {
      if (t.PhaseTotal > 0) {
        return determinateBar(t.PhaseCurrent || 0, t.PhaseTotal,
          `${phaseLabel} ${fmtCount(t.PhaseCurrent || 0)}/${fmtCount(t.PhaseTotal)}（${pctLabel(t.PhaseCurrent || 0, t.PhaseTotal)}%）`);
      }
      return indeterminateBar(`${phaseLabel || '收尾'}中${failed}`);
    }
    if (t.WalkDone && t.Total > 0) {
      const prefix = t.Mode === 'fast' ? '本次变更' : '';
      return determinateBar(done, t.Total,
        `${prefix}${prefix ? ' ' : ''}${fmtCount(done)}/${fmtCount(t.Total)}（${pctLabel(done, t.Total)}%）${failed}`);
    }
    const walked = t.Walked || 0;
    const parts = [walked > 0 ? `已遍历 ${fmtCount(walked)} 个文件` : '准备中'];
    if (done > 0) parts.push(`已处理 ${fmtCount(done)} 条`);
    return indeterminateBar(parts.join(' · ') + failed);
  }

  // 扫描失败分类的中文名。分类是后端固定枚举，不是自由文本。
  const FAILURE_LABEL = {
    strm_empty: 'STRM 为空', strm_missing: '文件不存在',
    strm_permission: '无读权限', strm_read: 'STRM 读取失败',
    nfo_read: 'NFO 读取失败', nfo_encoding: 'NFO 编码非 UTF-8',
    nfo_xml: 'NFO 解析失败', img_missing: 'NFO 声明图片缺失',
    dir_unreadable: '目录不可读', db_write: '写库失败', other: '其他',
  };

  // 失败原因默认折叠在扫描卡片下面，点开能看到类别、数量和样例路径。
  // 数据来自 Status（已持久化），日志轮转掉也还能查。
  function failureReasonsHTML(t) {
    const rs = t.FailedReasons || [];
    if (!rs.length) return '';
    const rows = rs.map((r) => {
      const label = FAILURE_LABEL[r.Category] || r.Category;
      const sample = r.SamplePath
        ? `<span class="task-reason-sample">${esc(r.SamplePath)}${r.SampleErr ? ' — ' + esc(r.SampleErr) : ''}</span>`
        : '';
      return `<div class="task-reason"><b>${esc(label)}</b><span class="task-reason-count">${fmtCount(r.Count)}</span>${sample}</div>`;
    }).join('');
    return `<details class="task-reasons"><summary>失败原因 ${rs.length} 类</summary>${rows}</details>`;
  }

  function renderTaskRows(taskAct) {
    return ((taskAct && taskAct.Tasks) || []).map((t) => {
      const meta = [];
      if (t.Detail) meta.push(esc(t.Detail));
      if (t.GateQueued) meta.push(`排队中${t.QueuePosition ? `（第 ${t.QueuePosition} 位）` : ''}`);
      if (t.Phase) meta.push(`阶段 ${esc(TASK_PHASE_LABEL[t.Phase] || t.Phase)}`);
      if (t.IdleSeconds > 45) meta.push(`无进度 ${t.IdleSeconds}s`);
      if (t.Schedule) {
        meta.push(`定时 ${esc(t.Schedule)}${t.NextRunAt ? `，下次 ${esc(fmtNextRun(t.NextRunAt))}` : ''}`);
      } else if (t.State !== 'running' && t.LastFinished) {
        meta.push(`上次 ${esc(fmtUnix(t.LastFinished))}`);
      }
      const actions = (t.Actions || []).map((a) =>
        `<button class="task-btn${a.Key === 'stop' || a.Key === 'disable' ? ' danger' : ''}"
           data-action="task-ctrl" data-key="${esc(t.Key)}" data-ctrl="${esc(a.Key)}">${esc(a.Label)}</button>`).join('');
      let bar = '';
      if (t.State === 'running' && !t.GateQueued) {
        if (t.Key === 'scan') {
          bar = scanProgressHTML(t);
        } else if (t.Total > 0) {
          bar = determinateBar(t.Processed || 0, t.Total,
            `${fmtCount(t.Processed || 0)}/${fmtCount(t.Total)}（${pctLabel(t.Processed || 0, t.Total)}%）`);
        } else {
          bar = indeterminateBar(t.Key === 'segment' ? '分析中' : '处理中');
        }
      }
      return `<div class="task-row">
        <span class="dot ${taskDot(t.State)}"></span>
        <div class="task-main">
          <div class="task-title">${esc(t.Title)}
            <span class="task-state state-${esc(t.State)}">${esc(TASK_STATE_LABEL[t.State] || t.State)}</span></div>
          <div class="task-meta muted">${meta.join(' · ') || '—'}</div>
          ${bar}
          ${failureReasonsHTML(t)}
        </div>
        ${actions ? `<div class="task-actions">${actions}</div>` : ''}
      </div>`;
    }).join('') || '<p class="muted" style="margin:0">没有后台任务</p>';
  }

  function startTaskPolling() {
    if (taskPollTimer) clearInterval(taskPollTimer);
    taskPollTimer = setInterval(refreshTaskPanel, 5000);
  }

  async function refreshTaskPanel() {
    if (document.hidden) return;
    const hash = location.hash || '#/overview';
    if (hash !== '#/' && hash !== '#/overview') return;
    const panel = $('#taskPanel');
    if (!panel) return;
    try {
      const data = await api('/web/api/tasks/active');
      if (!panel.isConnected) return;
      panel.innerHTML = `<h3>后台任务 ${data && data.Running
        ? `<span class="task-running-tag">${data.Running} 个进行中</span>` : ''}</h3>
        <div class="task-list">${renderTaskRows(data)}</div>`;
    } catch (e) {
      // 路由切走后旧请求按 stale 失败，忽略即可。
    }
  }

  // ---------- 正在播放卡片 ----------
  // 时长：0:00 / 22:20；超过 1 小时才带小时段。
  function fmtClockTicks(ticks) {
    const sec = Math.max(0, Math.round((ticks || 0) / 10000000));
    const h = Math.floor(sec / 3600);
    const m = Math.floor((sec % 3600) / 60);
    const s = sec % 60;
    return h > 0
      ? `${h}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
      : `${m}:${String(s).padStart(2, '0')}`;
  }

  function channelLabel(n) {
    if (n === 6) return '5.1';
    if (n === 8) return '7.1';
    if (n === 2) return '2.0';
    return n ? `${n}ch` : '';
  }

  function nowRow(k, v) {
    return `<div class="now-row"><span class="now-k">${k}</span><span class="now-v">${v || '—'}</span></div>`;
  }

  // 一个会话一张紧凑卡：竖版海报 + 标题/进度 + 两列设备/媒体信息，
  // 所有信息保持可见，多会话自动并排成网格。
  // detail 来自 /Items/{id}，用来补 MediaSources（/Sessions 不保证带）。
  function nowPlayingCard(x, detail) {
    const it = x.NowPlayingItem || {};
    const isEp = it.Type === 'Episode';
    const title = it.SeriesName || it.Name || '—';
    let sub = '';
    if (isEp) {
      const se = (it.ParentIndexNumber != null ? `S${it.ParentIndexNumber}` : '') +
        (it.IndexNumber != null ? `E${it.IndexNumber}` : '');
      sub = [se, it.Name].filter(Boolean).join(' - ');
    } else {
      sub = [it.ProductionYear, it.OfficialRating].filter(Boolean).join(' · ');
    }

    const tags = it.ImageTags || {};
    let posterId = it.Id;
    let posterTag = tags.Primary || (detail && detail.ImageTags && detail.ImageTags.Primary) || '';
    // 单集在竖版海报位一律用剧集海报（单集 Primary 现在是 16:9 横图），
    // 没有剧集海报时才退回单集自己的图，避免卡片空一块。
    if (isEp && it.SeriesPrimaryImageTag) {
      posterId = it.SeriesPrimaryImageItemId || it.SeriesId;
      posterTag = it.SeriesPrimaryImageTag;
    } else if (!posterTag && it.SeriesPrimaryImageTag) {
      posterId = it.SeriesPrimaryImageItemId || it.SeriesId;
      posterTag = it.SeriesPrimaryImageTag;
    }
    const poster = posterTag
      ? `<img alt="" src="/Items/${encodeURIComponent(posterId)}/Images/Primary?tag=${encodeURIComponent(posterTag)}&maxWidth=240">`
      : `<span class="now-poster-empty">${esc((title || '?').slice(0, 1))}</span>`;

    const src = (detail && detail.MediaSources && detail.MediaSources[0]) || null;
    const streams = (src && src.MediaStreams) || [];
    let video = null;
    let audio = null;
    for (const s of streams) {
      if (s.Type === 'Video' && !video) video = s;
      if (s.Type === 'Audio' && (!audio || (s.IsDefault && !audio.IsDefault))) audio = s;
    }

    const container = src && src.Container ? src.Container.toUpperCase() : '';
    const mbps = src && src.Bitrate ? Math.round(src.Bitrate / 1e6) : 0;
    const mediaBits = [container, mbps ? `(${mbps} mbps)` : ''].filter(Boolean).join(' ');
    const mediaLine = (mediaBits ? mediaBits + ' → ' : '') + '直接播放';

    let videoLine = '—';
    let videoShort = '';
    if (video) {
      const res = video.Height ? (video.Height >= 2000 ? '2160p' : `${video.Height}p`) : '';
      videoShort = [res, (video.Codec || '').toUpperCase()].filter(Boolean).join(' ');
      videoLine = (videoShort || '—') + ' → 直接播放';
    }

    let audioLine = '—';
    let audioShort = '';
    if (audio) {
      audioShort = audio.DisplayTitle ||
        [audio.Language, (audio.Codec || '').toUpperCase(), channelLabel(audio.Channels)].filter(Boolean).join(' ');
      audioLine = (audioShort || '—') + (audio.IsDefault ? ' (默认)' : '') + ' → 直接播放';
    }

    const client = [x.Client, x.ApplicationVersion].filter(Boolean).join(' ');
    const clientLine = [client, x.DeviceName, x.RemoteEndPoint].filter(Boolean).join(' · ');
    const activeAt = x.LastActivityDate && !isNaN(new Date(x.LastActivityDate).getTime())
      ? new Date(x.LastActivityDate).toLocaleString('zh-CN', { hour12: false })
      : '—';

    const pos = (x.PlayState && x.PlayState.PositionTicks) || 0;
    const paused = !!(x.PlayState && x.PlayState.IsPaused);
    const total = it.RunTimeTicks || (detail && detail.RunTimeTicks) ||
      (src && src.RunTimeTicks) || 0;
    const pct = total > 0 ? Math.min(100, Math.round((pos * 100) / total)) : 0;
    const stop = `<button class="now-stop" data-action="stop-session" data-id="${esc(x.Id)}" data-name="${esc(title)}">停止</button>`;

    return `<div class="now-card">
      <div class="now-head">
        <div class="now-poster">${poster}</div>
        <div class="now-main">
          <div class="now-top">
            <div class="now-title-block">
              <div class="now-title">${esc(title)}</div>
              <div class="now-sub muted" title="${esc(sub)}">${esc(sub) || '&nbsp;'}</div>
            </div>
            ${stop}
          </div>
          <div class="now-progress">
            <div class="now-bar"><i style="width:${pct}%"></i></div>
            <span class="now-time${paused ? ' is-paused' : ''}">${fmtClockTicks(pos)} / ${total ? fmtClockTicks(total) : '—'}${total ? ` · ${pct}%` : ''}${paused ? ' · 已暂停' : ''}</span>
          </div>
        </div>
      </div>
      <div class="now-rows">
        ${nowRow('客户端', esc(clientLine))}
        ${nowRow('流媒体', esc(mediaLine))}
        ${nowRow('视频', esc(videoLine))}
        ${nowRow('音频', esc(audioLine))}
        ${nowRow('用户', esc(`${x.UserName || '—'} · 最后活跃 ${activeAt}`))}
      </div>
    </div>`;
  }

  // ---------- 概览 ----------
  async function renderOverview() {
    const [s, sessions, attention, taskAct] = await Promise.all([
      ensureStats(),
      api('/web/api/sessions').catch(() => []),
      api('/web/api/attention').catch(() => null),
      api('/web/api/tasks/active').catch(() => null),
    ]);
    renderSideFoot();
    $('#crumb').textContent = '概览';

    const st = s.Stats || {};
    const byType = st.ItemsByType || {};

    // 待处理合计：没 TMDB ID、未刮削、缺图、失败。
    // 重复条目单独提示、不计入：跨库同一部片是正常情况，算进来会虚高。
    const ac = (attention && attention.Counts) || {};
    const attentionTotal = (ac.NoTmdb || 0) + (ac.Unscraped || 0) +
      (ac.MissingArtwork || 0) + (ac.Failures || 0);
    const attentionParts = [
      ac.NoTmdb ? `缺 ID ${ac.NoTmdb}` : '',
      ac.Unscraped ? `未刮 ${ac.Unscraped}` : '',
      ac.MissingArtwork ? `缺图 ${ac.MissingArtwork}` : '',
      ac.Failures ? `失败 ${ac.Failures}` : '',
    ].filter(Boolean);
    let attentionSub = attentionParts.join(' · ') || '点开查看明细';
    if (ac.Duplicates) attentionSub += `<br>重复 ${ac.Duplicates}（不计入）`;

    const playing = (sessions || []).filter((x) => x.NowPlayingItem);
    // /Sessions 只带基础 DTO；卡片要的 MediaSources（容器/码率/轨道）从详情补。
    const playingDetails = await Promise.all(playing.map((x) =>
      api(`/Items/${encodeURIComponent(x.NowPlayingItem.Id)}`).catch(() => null)));

    const rows = (st.Libraries || []).map((l) => `
      <tr>
        <td><a href="#/library/${encodeURIComponent(l.ID)}">${esc(l.Name)}</a></td>
        <td>${esc(l.Kind)}</td>
        <td class="muted" style="word-break:break-all">${esc(l.Path)}</td>
        <td>${l.Items}</td>
      </tr>`).join('') || `<tr><td colspan="4" class="muted">没有媒体库</td></tr>`;

    const playingCards = playing.map((x, i) => nowPlayingCard(x, playingDetails[i])).join('');
    const nowPanel = playing.length
      ? `<div class="panel now-panel">
          <h3>正在播放 <span class="now-count">${playing.length}</span></h3>
          <div class="now-list">${playingCards}</div>
        </div>`
      : `<div class="panel now-panel is-empty">
          <h3>正在播放</h3>
          <span class="now-empty-text">当前没有正在播放的会话</span>
        </div>`;

    const memMB = Math.round((s.MemAllocBytes || 0) / 1048576);
    const diskPct = s.DiskTotalBytes > 0
      ? Math.round(((s.DiskTotalBytes - s.DiskFreeBytes) * 100) / s.DiskTotalBytes) : 0;
    // 分盘展示：数据盘（DB/图片/缓存）、媒体盘、备份盘。
    // 老版本后端没有 Disks，退回原来的单一数据盘。
    const disks = s.Disks || [];
    const dataDisk = disks.find((d) => d.Name === '数据盘');
    const otherDisks = disks.filter((d) => d.Name !== '数据盘');
    const diskFree = dataDisk ? dataDisk.FreeBytes : (s.DiskFreeBytes || 0);
    const diskSub = otherDisks.length
      ? otherDisks.map((d) => `${esc(d.Name)} ${fmtBytes(d.FreeBytes)}`).join('<br>')
      : `已用 ${diskPct}%`;

    const taskRows = renderTaskRows(taskAct);
    const taskPanel = `<div class="panel" id="taskPanel">
        <h3>后台任务 ${taskAct && taskAct.Running
          ? `<span class="task-running-tag">${taskAct.Running} 个进行中</span>` : ''}</h3>
        <div class="task-list">${taskRows}</div>
      </div>`;

    $('#view').innerHTML = `
      <div class="cards">
        <div class="card"><div class="k">媒体库</div><div class="v">${(st.Libraries || []).length}</div></div>
        <div class="card"><div class="k">条目</div><div class="v">${fmtCount(st.TotalItems || 0)}</div>
          <div class="card-sub">电影 ${fmtCount(byType.Movie || 0)} · 剧集 ${fmtCount(byType.Series || 0)}<br>单集 ${fmtCount(byType.Episode || 0)} · 片源 ${fmtCount(st.MediaSources || 0)}</div></div>
        <div class="card"><div class="k">正在播放</div><div class="v">${playing.length}</div></div>
        <a class="card card-link" href="#/attention"><div class="k">待处理</div>
          <div class="v${attentionTotal ? ' warn' : ''}">${attentionTotal}</div>
          <div class="card-sub">${attentionSub}</div></a>
        <div class="card"><div class="k">数据盘剩余</div><div class="v">${fmtBytes(diskFree)}</div>
          <div class="card-sub">${diskSub}</div></div>
      </div>

      ${nowPanel}

      ${taskPanel}

      <div class="health-line">
        <span>片源 ${fmtCount(st.MediaSources || 0)}</span>
        <span>监控 ${fmtCount(s.WatchDirs || 0)} 目录</span>
        <span>用户 ${st.Users || 0}</span>
        <span>DB ${s.DBLatencyMs || 0}ms</span>
        <span>goroutine ${s.Goroutines || 0}</span>
        <span>内存 ${memMB}MB</span>
        <span>已运行 ${fmtUptime(s.UptimeSec || 0)}</span>
        <span>v${esc(s.ProductVersion || '')}</span>
      </div>

      <div class="panel quick-panel">
        <h3>常用操作</h3>
        <div class="row">
          <button data-action="backup-now">备份数据库</button>
          <button data-action="cleanup-storage">清理无引用图片</button>
        </div>
      </div>

      <details class="panel fold-panel">
        <summary><span>媒体库</span><span class="muted">${(st.Libraries || []).length} 个</span></summary>
        <table>
          <thead><tr><th>名称</th><th>类型</th><th>路径</th><th>条目</th></tr></thead>
          <tbody>${rows}</tbody>
        </table>
      </details>`;

    // 后台任务进度交给全局 5 秒轮询（startTaskPolling → refreshTaskPanel）
    // 局部刷新；这里不再整页 route()，避免每 3 秒闪一次、打断选中和悬停。
  }

  // ---------- 媒体库管理 ----------
  const KIND_LABEL = { movies: '电影', tvshows: '剧集', mixed: '混合', auto: '自动识别' };
  const COVER_STYLE_LABEL = { collage: '斜角海报墙', minimal: '简约模糊', latest: '库内最新背景图' };

  // 点「编辑」后表单在页面顶部、按钮在底部表格，重新渲染后视线还留在原处。
  // 这里把表单滚进视野并闪一下边框，再聚焦名称输入框。
  function focusLibForm() {
    const panel = $('#libEditForm');
    if (!panel) return;
    const reduce = window.matchMedia && matchMedia('(prefers-reduced-motion: reduce)').matches;
    panel.scrollIntoView({ behavior: reduce ? 'auto' : 'smooth', block: 'start' });
    panel.classList.remove('flash');
    void panel.offsetWidth; // 重启动画
    panel.classList.add('flash');
    const name = $('#libName');
    if (name) name.focus({ preventScroll: true });
  }

  // 浏览目录会重渲染表单，先把名称/类型收回 state，避免输入丢失。
  function collectLibDraft() {
    const name = $('#libName');
    const kind = $('#libKind');
    if (name && kind) {
      state.libDraft = { name: name.value, kind: kind.value };
    }
  }

  async function renderLibraries() {
    $('#crumb').textContent = '媒体库管理';
    const admin = isAdmin();
    // 三个接口互不依赖，并行拉取；公网访问时少两次串行往返。
    const [libs, covers, roots] = await Promise.all([
      api('/web/api/libraries'),
      admin ? api('/web/api/library-covers').catch(() => null) : Promise.resolve(null),
      admin ? api('/web/api/library-roots').catch(() => []) : Promise.resolve([]),
    ]);
    state.libCache = libs || [];
    state.libRoots = (roots || []).filter((r) => r && r.Path);
    const edit = state.libEdit
      ? ((libs || []).find((l) => l.ID === state.libEdit.ID) || state.libEdit)
      : null;
    const draft = state.libDraft || {};
    const nameVal = draft.name !== undefined ? draft.name : (edit ? edit.Name : '');
    const kindVal = draft.kind || (edit ? edit.Kind : 'auto');
    const editPaths = edit
      ? ((edit.Paths && edit.Paths.length ? edit.Paths : [edit.Path]).filter(Boolean))
      : [];
    const kindOptions = ['movies', 'tvshows', 'mixed', 'auto']
      .map((k) => `<option value="${k}" ${kindVal === k ? 'selected' : ''}>${KIND_LABEL[k]}</option>`)
      .join('');
    const rootOptions = state.libRoots
      .map((r) => `<option value="${esc(r.Path)}">${esc(r.Path)}</option>`)
      .join('');

    // 目录浏览器：当前目录就是选中的路径，下拉框进入下一级。
    if (!state.libPaths) {
      state.libPaths = edit
        ? ((edit.Paths && edit.Paths.length ? edit.Paths : [edit.Path]).filter(Boolean).slice())
        : [];
    }

    const rows = (libs || []).map((l) => `
      <tr data-id="${esc(l.ID)}" data-sort-row>
        <td>${esc(l.Name)}</td>
        <td>${esc(KIND_LABEL[l.Kind] || l.Kind)}</td>
        <td class="muted" style="word-break:break-all">${esc((l.Paths && l.Paths.length ? l.Paths : [l.Path]).join(' / '))}</td>
        <td>${l.Items || 0}</td>
        ${admin ? `<td style="white-space:nowrap">
          <button data-action="scan-lib" data-id="${esc(l.ID)}" data-name="${esc(l.Name)}">扫描</button>
          <button data-action="edit-lib" data-id="${esc(l.ID)}" data-name="${esc(l.Name)}" data-path="${esc(l.Path)}" data-kind="${esc(l.Kind)}">编辑</button>
          <button class="danger" data-action="delete-lib" data-id="${esc(l.ID)}" data-name="${esc(l.Name)}">删除</button>
        </td>` : ''}
      </tr>`).join('') || `<tr><td colspan="${admin ? 5 : 4}" class="muted">还没有媒体库</td></tr>`;

    const form = admin ? `
      <div class="panel" id="libEditForm">
        <h3>${edit ? '编辑媒体库：' + esc(edit.Name) : '添加媒体库'}</h3>
        <div class="row">
          <input id="libName" placeholder="媒体库名称，如 电影" style="max-width:180px" value="${esc(nameVal)}">
          <select id="libKind" style="max-width:160px">${kindOptions}</select>
          <button class="primary" data-action="save-lib">${edit ? '保存' : '创建媒体库'}</button>
          ${edit ? '<button data-action="cancel-lib">关闭</button>' : ''}
        </div>
        ${state.libRoots.length ? `
        <div class="row" style="margin-top:10px">
          <span class="muted">已挂载的文件夹</span>
          <select id="libRootPick" style="max-width:360px">${rootOptions}</select>
          <button data-action="add-lib-root">添加</button>
        </div>` : ''}
        <div class="lib-folders">
          <div class="folders-head">
            <span class="muted">媒体文件夹</span>
            <button data-action="open-dir-picker">+ 添加文件夹</button>
          </div>
          <div class="path-list" id="libPathList"></div>
        </div>
        <p class="muted" style="margin-bottom:0">
          下拉里是容器内已挂载的目录，选一个点「添加」即可；也能进入子目录或手动输入路径。
          新目录要先在 docker-compose 的 volumes 里挂载。
        </p>
      </div>` : '';

    const coverPanel = admin && covers ? `
      <div class="panel">
        <h3>库封面</h3>
        <div class="kv">
          <div><b>当前样式</b><span>${COVER_STYLE_LABEL[covers.Style] || esc(covers.Style)}</span></div>
          <div><b>自定义封面</b><span>${covers.CustomCount ? `${covers.CustomCount} 个库（优先于自动封面）` : '无'}</span></div>
        </div>
        <div class="row" style="margin-top:12px">
          <select id="coverStyle" style="max-width:200px">
            ${['collage', 'minimal', 'latest'].map((k) =>
              `<option value="${k}" ${covers.Style === k ? 'selected' : ''}>${COVER_STYLE_LABEL[k]}</option>`).join('')}
          </select>
          <button class="primary" data-action="save-cover-style">保存样式</button>
          ${covers.CustomCount ? '<button data-action="use-auto-covers" title="把自定义封面备份为 .bak，改为使用自动封面">停用自定义封面</button>' : ''}
        </div>
        <div class="row cover-text-row">
          <label class="check-field">
            <input type="checkbox" id="coverText" ${covers.Text ? 'checked' : ''}>
            封面上烧录库名文字
          </label>
          <button data-action="save-cover-text">保存</button>
        </div>
        <details class="cover-preview" ${state.coverPreviewOpen ? 'open' : ''}>
          <summary>封面预览 <span class="muted">${(covers.Libraries || []).length} 个</span></summary>
          <div class="cover-grid">
            ${(covers.Libraries || []).map((l) => `
              <figure class="cover-tile">
                <img loading="lazy" alt="${esc(l.Name)}" src="/Items/${encodeURIComponent(l.ID)}/Images/Primary?tag=${encodeURIComponent(l.Tag || covers.Style)}&v=${encodeURIComponent(covers.Style)}&still=1&maxWidth=480"
                  decoding="async" onerror="this.style.display='none'">
                <figcaption><span>${esc(l.Name)}</span><em>${l.Custom ? '自定义' : (COVER_STYLE_LABEL[covers.Style] || '')}</em></figcaption>
              </figure>`).join('') || '<p class="muted">还没有媒体库</p>'}
          </div>
        </details>
        <p class="muted" style="margin:8px 0 0">
          默认生成纯图封面，不再把库名烧进图片；库名由客户端和网页自行显示。
          勾选「封面上烧录库名文字」可恢复旧效果（标题 + 英文副标题 + 背景色）。
          「停用自定义封面」会把自定义封面改名成 *.bak 备份，不会删除，可随时改回。
        </p>
      </div>` : '';

    $('#view').innerHTML = `${form}
      <div class="panel">
        <h3>媒体库</h3>
        <table>
          <thead><tr><th>名称</th><th>类型</th><th>路径</th><th>条目</th>${admin ? '<th></th>' : ''}</tr></thead>
          <tbody id="libTableBody">${rows}</tbody>
        </table>
        <p class="muted" style="margin:8px 0 0">按住任意一行拖动可调整顺序（手机长按），松手自动保存。</p>
      </div>${coverPanel}`;

    renderLibPathList();
    // 保存样式/文字会整块重渲染，折叠状态放 state 里，重渲染后还能保持。
    const coverPreview = $('.cover-preview');
    if (coverPreview) {
      coverPreview.addEventListener('toggle', () => {
        state.coverPreviewOpen = coverPreview.open;
      });
    }
  }

  // ---------- 通用拖动排序（整行按住拖：鼠标 / 触摸长按 / 触控笔） ----------
  // 不再需要单独的拖动把手：鼠标按住行拖动，手机长按 450ms 后拖动。
  // 按钮、勾选框、输入框、链接上的按下不做拖动，避免抢点击。
  let sortDrag = null;    // 正在拖
  let sortPending = null; // 已按下，等待鼠标移动阈值 / 手机长按
  let sortLongPress = 0;
  const SORT_SKIP = 'button, a, input, select, textarea, [data-action], [contenteditable="true"]';

  function clearSortPending() {
    if (sortLongPress) {
      clearTimeout(sortLongPress);
      sortLongPress = 0;
    }
    sortPending = null;
  }

  // 拖动时按最近的内部滚动容器（#view）自动滚动；window 本身通常不滚动。
  function sortScroller(el) {
    for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
      const cs = getComputedStyle(p);
      if (/(auto|scroll)/.test(cs.overflowY) && p.scrollHeight > p.clientHeight) return p;
    }
    return null;
  }

  function beginSortDrag(pending) {
    const row = pending.row;
    const container = row.parentElement;
    if (!container) return;
    // 横向标签流（片源优先 / 片源名称）按左右判定插入位置，纵向列表/表格仍按上下。
    const cs = getComputedStyle(container);
    sortDrag = {
      pointerId: pending.pointerId,
      row,
      container,
      scroller: sortScroller(row),
      moved: false,
      horizontal: cs.display.indexOf('flex') >= 0 && cs.flexWrap !== 'nowrap' &&
        cs.flexDirection.indexOf('column') < 0,
      startX: pending.startX,
      startY: pending.startY,
    };
    try { row.setPointerCapture(pending.pointerId); } catch (err) {}
    row.classList.add('sort-dragging');
    document.body.classList.add('sorting');
    const sel = window.getSelection && window.getSelection();
    if (sel) sel.removeAllRanges();
    // 拖动结束后浏览器会补一个 click，可能误触行内勾选框/链接，先吞掉。
    const swallow = (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
      document.removeEventListener('click', swallow, true);
    };
    document.addEventListener('click', swallow, true);
    setTimeout(() => document.removeEventListener('click', swallow, true), 400);
  }

  function finishSortDrag(e) {
    if (!e) return;
    if (sortDrag && e.pointerId === sortDrag.pointerId) {
      const state = sortDrag;
      sortDrag = null;
      state.row.classList.remove('sort-dragging');
      document.body.classList.remove('sorting');
      try { state.row.releasePointerCapture(state.pointerId); } catch (err) {}
      if (state.moved) {
        state.container.dispatchEvent(new CustomEvent('sortchange', { bubbles: true }));
      }
    }
    if (sortPending && e.pointerId === sortPending.pointerId) clearSortPending();
  }

  document.addEventListener('pointerdown', (e) => {
    if (sortDrag || e.isPrimary === false) return;
    if (e.pointerType === 'mouse' && e.button !== 0) return;
    if (e.target.closest(SORT_SKIP)) return;
    const row = e.target.closest('[data-sort-row]');
    if (!row || !row.parentElement) return;
    const pointerType = e.pointerType || 'mouse';
    sortPending = {
      pointerId: e.pointerId,
      pointerType,
      row,
      startX: e.clientX,
      startY: e.clientY,
    };
    clearTimeout(sortLongPress);
    sortLongPress = 0;
    if (pointerType !== 'mouse') {
      // 手机/触控笔：按住不动 450ms 再进入拖动；先让页面正常滚动。
      sortLongPress = setTimeout(() => {
        sortLongPress = 0;
        if (sortPending) {
          const pending = sortPending;
          sortPending = null;
          beginSortDrag(pending);
        }
      }, 450);
    }
  });

  document.addEventListener('pointermove', (e) => {
    if (sortPending && !sortDrag && e.pointerId === sortPending.pointerId) {
      const dist = Math.max(
        Math.abs(e.clientX - sortPending.startX),
        Math.abs(e.clientY - sortPending.startY),
      );
      if (sortPending.pointerType === 'mouse') {
        if (dist > 4) {
          const pending = sortPending;
          clearSortPending();
          beginSortDrag(pending);
        }
      } else if (dist > 10) {
        // 长按前就滑动了：按页面滚动处理，放弃这次拖动。
        clearSortPending();
      }
    }
    if (!sortDrag || e.pointerId !== sortDrag.pointerId) return;
    if (!sortDrag.moved &&
      (Math.abs(e.clientX - sortDrag.startX) > 4 || Math.abs(e.clientY - sortDrag.startY) > 4)) {
      sortDrag.moved = true;
    }
    if (!sortDrag.moved) return;
    e.preventDefault();
    // 靠近滚动容器上下边缘时自动滚动，长列表能拖到屏幕外。
    const edge = 48;
    const box = sortDrag.scroller
      ? sortDrag.scroller.getBoundingClientRect()
      : { top: 0, bottom: window.innerHeight };
    if (e.clientY < box.top + edge) {
      (sortDrag.scroller || window).scrollBy(0, -12);
    } else if (e.clientY > box.bottom - edge) {
      (sortDrag.scroller || window).scrollBy(0, 12);
    }
    const under = document.elementFromPoint(e.clientX, e.clientY);
    const target = under && under.closest('[data-sort-row]');
    if (!target || target === sortDrag.row || target.parentElement !== sortDrag.container) return;
    const rect = target.getBoundingClientRect();
    let before;
    if (sortDrag.horizontal) {
      // 同一行内按左右；跨到其他行按上下。
      before = e.clientY < rect.top ? true
        : e.clientY > rect.bottom ? false
          : e.clientX < rect.left + rect.width / 2;
    } else {
      before = e.clientY < rect.top + rect.height / 2;
    }
    sortDrag.container.insertBefore(sortDrag.row, before ? target : target.nextSibling);
  });

  // 长按进入拖动后，touchmove 必须阻止默认行为，否则页面会跟着滚。
  document.addEventListener('touchmove', (e) => {
    if (sortDrag) e.preventDefault();
  }, { passive: false });

  document.addEventListener('pointerup', finishSortDrag);
  document.addEventListener('pointercancel', finishSortDrag);

  async function saveLibraryOrder(container) {
    const ids = Array.prototype.map.call(
      container.querySelectorAll('tr[data-id]'),
      (tr) => tr.dataset.id,
    );
    if (!ids.length) return;
    try {
      await api('/web/api/libraries/reorder', {
        method: 'POST',
        body: JSON.stringify({ Ids: ids }),
      });
      await ensureStats(true);
      await renderLibraries();
      toast('顺序已保存');
    } catch (err) {
      toast(err.message || '排序失败', true);
      await renderLibraries();
    }
  }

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
      } else if (prefix === 'up' && userDetail) {
        // 用户主动拖顺序就是要覆盖全局，先把“继承”关掉。
        const inherit = document.getElementById('upInherit');
        if (inherit && inherit.checked) {
          inherit.checked = false;
          const editor = document.getElementById('upEditor');
          if (editor) editor.style.opacity = '1';
        }
        saveSourcePreference('user', userDetail.id).catch((err) => toast(err.message || '保存失败', true));
      }
    }
  });

  // ---------- 文件夹选择弹窗（Emby 式） ----------
  let dirState = null;

  async function openDirPicker(start) {
    // 不传起始路径时由后端选第一个已挂载目录；也可以直接从根目录开始浏览。
    dirState = { path: start || '', dirs: [] };
    $('#dirModal').classList.remove('hidden');
    await loadDirPicker();
    const focusEl = $('#dirPick') || $('#dirManual');
    if (focusEl) focusEl.focus();
  }

  async function loadDirPicker() {
    if (!dirState) return;
    try {
      const url = dirState.path
        ? '/web/api/browse?path=' + encodeURIComponent(dirState.path)
        : '/web/api/browse';
      const b = await api(url);
      dirState.path = b.Path || dirState.path || '/';
      dirState.dirs = b.Dirs || [];
    } catch (e) {
      toast(e.message || '读取目录失败', true);
      return;
    }
    renderDirPicker();
  }

  function renderDirPicker() {
    $('#dirCurrent').textContent = dirState.path;
    const manual = $('#dirManual');
    if (manual && document.activeElement !== manual) manual.value = dirState.path;
    const rootsSel = $('#dirRoots');
    if (rootsSel) {
      rootsSel.innerHTML = '<option value="">选择已挂载的文件夹…</option>' +
        (state.libRoots || []).map((r) =>
          `<option value="${esc(r.Path)}" ${r.Path === dirState.path ? 'selected' : ''}>${esc(r.Path)}</option>`
        ).join('');
    }
    const list = $('#dirList');
    list.innerHTML = dirState.dirs.length
      ? dirState.dirs.map((d) => `<div class="dir-row">
          <button class="dir-open" data-path="${esc(d.Path)}">📁 ${esc(d.Name)}</button>
          <button class="dir-choose" data-path="${esc(d.Path)}">选择</button>
        </div>`).join('')
      : '<div class="muted">没有子目录，可直接选择当前文件夹</div>';
    list.querySelectorAll('.dir-open').forEach((b) => {
      b.onclick = async () => {
        dirState.path = b.dataset.path;
        await loadDirPicker();
      };
    });
    list.querySelectorAll('.dir-choose').forEach((b) => {
      b.onclick = () => addLibPath(b.dataset.path);
    });
  }

  function addLibPath(p) {
    if (!state.libPaths) state.libPaths = [];
    if (!state.libPaths.includes(p)) state.libPaths.push(p);
    $('#dirModal').classList.add('hidden');
    renderLibPathList();
    toast('已添加：' + p);
  }

  function renderLibPathList() {
    const list = $('#libPathList');
    if (!list) return;
    const paths = state.libPaths || [];
    list.innerHTML = paths.length
      ? paths.map((p, i) => `<div class="path-item">
          <code>${esc(p)}</code>
          <button data-action="remove-lib-path" data-idx="${i}">移除</button>
        </div>`).join('')
      : '<span class="muted">还没有文件夹，点「+ 添加文件夹」</span>';
  }

  // ---------- 媒体库 / 搜索 ----------
  function defaultType(lib) {
    if (!lib) return 'Movie';
    return lib.Kind === 'tvshows' ? 'Series' : 'Movie';
  }

  async function renderLibrary(id) {
    await ensureStats();
    const lib = (state.stats.Stats.Libraries || []).find((l) => l.ID === id);
    if (!lib) {
      $('#view').innerHTML = '<div class="empty">媒体库不存在</div>';
      return;
    }
    $('#crumb').textContent = lib.Name;
    state.list = { mode: 'library', libId: id, type: defaultType(lib), term: '', scrapeState: '', items: [], total: 0 };
    renderListShell(lib.Name, lib);
    await fetchPage(true);
  }

  async function renderSearch(term) {
    await ensureStats();
    $('#crumb').textContent = `搜索：${term}`;
    state.list = { mode: 'search', libId: '', type: '', term, scrapeState: '', items: [], total: 0 };
    renderListShell('', null);
    await fetchPage(true);
  }

  function renderListShell(title, lib) {
    const tabs = [];
    if (lib) {
      const kinds = lib.Kind === 'tvshows'
        ? [['Series', '剧集'], ['Season', '季'], ['Episode', '单集']]
        : lib.Kind === 'movies'
          ? [['Movie', '电影']]
          : [['Movie', '电影'], ['Series', '剧集'], ['Episode', '单集']];
      for (const [type, label] of kinds) {
        tabs.push(`<button data-action="set-type" data-type="${type}"
          class="${state.list.type === type ? 'active' : ''}">${label}</button>`);
      }
    }
    const scrapeOpts = [
      ['', '全部刮削状态'],
      ['none', '没 TMDB ID'],
      ['unscraped', '有 ID 未刮削'],
      ['missing_poster', '缺海报'],
      ['missing_backdrop', '缺背景图'],
    ].map(([v, label]) =>
      `<option value="${v}" ${state.list && state.list.scrapeState === v ? 'selected' : ''}>${label}</option>`).join('');
    $('#view').innerHTML = `
      ${tabs.length ? `<div class="tabs">${tabs}</div>` : ''}
      <div class="row" style="margin-bottom:10px">
        <select id="scrapeState" style="max-width:180px">${scrapeOpts}</select>
        <span class="muted">只影响当前列表，用来快速筛出没刮好的条目</span>
      </div>
      <div id="listMeta" class="muted" style="margin-bottom:10px"></div>
      <div class="grid" id="itemGrid"></div>
      <div class="more" id="moreWrap"></div>`;
    const scrapeSel = $('#scrapeState');
    if (scrapeSel) {
      scrapeSel.onchange = () => {
        state.list.scrapeState = scrapeSel.value;
        fetchPage(true);
      };
    }
  }

  async function fetchPage(reset) {
    const list = state.list;
    if (!list) return;
    if (reset) {
      const v = $('#view');
      if (v) v.scrollTop = 0;
    }
    const p = new URLSearchParams();
    if (list.mode === 'library') {
      p.set('ParentId', list.libId);
      p.set('Recursive', 'true');
      if (list.type) p.set('IncludeItemTypes', list.type);
    } else {
      p.set('SearchTerm', list.term);
      p.set('Recursive', 'true');
      p.set('IncludeItemTypes', 'Movie,Series,Episode');
    }
    p.set('SortBy', list.mode === 'search' ? 'SortName' : 'SortName');
    p.set('SortOrder', 'Ascending');
    if (list.scrapeState) p.set('ScrapeState', list.scrapeState);
    p.set('Limit', '40');
    p.set('StartIndex', String(reset ? 0 : list.items.length));

    const data = await api('/Items?' + p.toString());
    if (reset) list.items = [];
    list.items.push(...(data.Items || []));
    list.total = data.TotalRecordCount || 0;
    paintList();
  }

  function paintList() {
    const list = state.list;
    if (!list) return;
    const grid = $('#itemGrid');
    if (!grid) return;
    if (!list.items.length) {
      grid.innerHTML = '<div class="empty" style="grid-column:1/-1">没有条目</div>';
    } else {
      grid.innerHTML = list.items.map(itemCard).join('');
    }
    const meta = $('#listMeta');
    if (meta) meta.textContent = `共 ${list.total} 条，已加载 ${list.items.length} 条`;
    const more = $('#moreWrap');
    if (more) {
      more.innerHTML = list.items.length < list.total
        ? '<button data-action="more">加载更多</button>' : '';
    }
  }

  function itemCard(it) {
    const ud = it.UserData || {};
    const badges = [];
    if (ud.Played) badges.push('<span class="badge ok">已看</span>');
    if (ud.PlaybackPositionTicks) badges.push(`<span class="badge warn">${fmtTicks(ud.PlaybackPositionTicks)}</span>`);
    if (ud.IsFavorite) badges.push('<span class="badge">★</span>');
    if (ud.UnplayedItemCount) badges.push(`<span class="badge">${ud.UnplayedItemCount} 未看</span>`);
    const ep = it.Type === 'Episode' && it.ParentIndexNumber != null
      ? ` S${String(it.ParentIndexNumber).padStart(2, '0')}E${String(it.IndexNumber || 0).padStart(2, '0')}` : '';
    const pct = ud.PlayedPercentage || 0;

    const showPoster = it.Type === 'Movie' || it.Type === 'Series' || it.Type === 'Season';
    const tag = it.ImageTags && it.ImageTags.Primary;
    const srcset = tag
      ? [200, 300, 400].map((w) =>
        `/Items/${esc(it.Id)}/Images/Primary?tag=${esc(tag)}&maxWidth=${w} ${w}w`).join(', ')
      : '';
    const poster = !showPoster ? ''
      : tag
        ? `<img class="poster" loading="lazy" alt=""
             src="/Items/${esc(it.Id)}/Images/Primary?tag=${esc(tag)}&maxWidth=400"
             srcset="${srcset}" sizes="(max-width: 640px) 108px, 168px"
             decoding="async" onerror="this.style.display='none'">`
        : `<div class="poster placeholder">${esc((it.Name || '?').slice(0, 1))}</div>`;

    const canPlay = it.Type === 'Movie' || it.Type === 'Episode';
    const seriesTotal = it.Type === 'Series' && it.RecursiveItemCount > 0
      ? ` · 共 ${it.RecursiveItemCount} 集` : '';
    return `<div class="item-card" data-action="open-item" data-id="${esc(it.Id)}">
      ${canPlay ? `<button class="card-play" title="用本地播放器播放"
        data-action="play-local" data-item="${esc(it.Id)}">▶</button>` : ''}
      ${poster}
      <div class="name">${esc(it.Name)}</div>
      <div class="meta">${it.ProductionYear ? it.ProductionYear + ' · ' : ''}${TYPE_LABEL[it.Type] || it.Type}${ep}${seriesTotal}</div>
      <div class="badges">${badges.join('')}</div>
      ${pct ? `<div class="progress"><i style="width:${pct}%"></i></div>` : ''}
    </div>`;
  }

  // ---------- 条目详情 ----------
  async function renderItem(id) {
    const it = await api('/Items/' + encodeURIComponent(id));
    $('#crumb').textContent = it.Name;
    const ud = it.UserData || {};
    const sources = it.MediaSources || [];
    const curPlayer = store.get('lime.localPlayer.v2') || 'potplayer';

    let children = '';
    if (it.Type === 'Series') {
      const seasons = await api(`/Shows/${encodeURIComponent(id)}/Seasons`);
      children = renderChildren('季', seasons.Items || []);
    } else if (it.Type === 'Season') {
      // 服务端按 SeasonId 过滤，避免把整部剧所有季的集都拉下来再前端 filter。
      const eps = await api(`/Shows/${encodeURIComponent(it.SeriesId)}/Episodes?SeasonId=${encodeURIComponent(it.Id)}&Limit=500`);
      children = renderChildren('单集', eps.Items || []);
    }

    const sourceRows = sources.map((s) => {
      const streams = (s.MediaStreams || []).map((m) => {
        const parts = [m.Type, m.Codec];
        if (m.Width) parts.push(`${m.Width}x${m.Height}`);
        if (m.Channels) parts.push(`${m.Channels}ch`);
        const vrt = String(m.VideoRangeType || '').toUpperCase();
        if (vrt.startsWith('DOVI')) parts.push(m.VideoDoViTitle || 'Dolby Vision');
        else if (vrt === 'HDR10PLUS') parts.push('HDR10+');
        else if (m.VideoRange && m.VideoRange !== 'SDR') parts.push(m.VideoRange);
        return parts.filter(Boolean).join(' ');
      }).join(' · ');
      return `<tr>
        <td>${esc(s.Name || 'Default')}<div class="muted" style="font-size:11px;word-break:break-all">${esc(s.Path)}</div></td>
        <td>${esc(s.Container || '—')}<div class="muted" style="font-size:11px">${fmtBytes(s.Size)}</div></td>
        <td class="muted" style="max-width:260px">${esc(streams)}</td>
        <td style="white-space:nowrap">
          <button class="primary" data-action="play-local" data-item="${esc(it.Id)}" data-source="${esc(s.Id)}">播放</button>
          <button data-action="playlist" data-item="${esc(it.Id)}" data-source="${esc(s.Id)}">播放列表</button>
          <button data-action="download" data-item="${esc(it.Id)}" data-source="${esc(s.Id)}"
            data-title="${esc(it.Name)}" data-container="${esc(s.Container || '')}">下载</button>
          <button data-action="copy" data-path="${esc(s.Path)}">复制直链</button>
          <button data-action="play" data-path="${esc(s.Path)}" data-container="${esc(s.Container)}">网页播放</button>
        </td>
      </tr>`;
    }).join('') || '<tr><td colspan="4" class="muted">没有片源</td></tr>';

    const playLine = ud.Played
      ? '<span class="badge ok">已看</span>'
      : ud.PlaybackPositionTicks
        ? `<span class="badge warn">看到 ${fmtTicks(ud.PlaybackPositionTicks)}</span>`
        : '<span class="badge">未看</span>';

    const links = [];
    if (it.SeriesId) links.push(`<a href="#/item/${encodeURIComponent(it.SeriesId)}">所属剧集</a>`);
    if (it.SeasonId) links.push(`<a href="#/item/${encodeURIComponent(it.SeasonId)}">所属季</a>`);

    // 单集 Primary 是 16:9 横图，竖版海报位改用剧集海报（SeriesPrimaryImageTag）。
    let posterId = it.Id;
    let posterTag = it.ImageTags && it.ImageTags.Primary;
    if (it.Type === 'Episode' && it.SeriesPrimaryImageTag) {
      posterId = it.SeriesPrimaryImageItemId || it.SeriesId;
      posterTag = it.SeriesPrimaryImageTag;
    }
    const posterHTML = posterTag
      ? `<img class="detail-poster" alt="" src="/Items/${esc(posterId)}/Images/Primary?tag=${esc(posterTag)}&maxWidth=700"
        decoding="async" onerror="this.style.display='none'">`
      : '';
    const logoTag = it.ImageTags && it.ImageTags.Logo;
    const logoHTML = logoTag
      ? `<img class="detail-logo" alt="" src="/Items/${esc(it.Id)}/Images/Logo?tag=${esc(logoTag)}">`
      : '';

    $('#view').innerHTML = `
      <div class="row" style="margin-bottom:14px">
        <button data-action="back">← 返回</button>
        <span class="muted">${links.join(' · ')}</span>
      </div>

      <div class="panel">
        <div class="detail-head">
          ${posterHTML}
          <div class="detail-body">
            ${logoHTML}
            <h3>${esc(it.Name)}</h3>
            ${it.OriginalTitle && it.OriginalTitle !== it.Name
              ? `<div class="muted" style="margin:-6px 0 8px">${esc(it.OriginalTitle)}</div>` : ''}
            <div class="kv">
              <div><b>类型</b><span>${TYPE_LABEL[it.Type] || it.Type}</span></div>
              <div><b>年份</b><span>${it.ProductionYear || '—'}</span></div>
              <div><b>TMDB</b><span>${esc(it.TmdbId || '—')}</span></div>
              <div><b>时长</b><span>${it.RunTimeTicks ? fmtTicks(it.RunTimeTicks) : '未知'}</span></div>
              ${it.PremiereDate ? `<div><b>首播</b><span>${esc(it.PremiereDate)}</span></div>` : ''}
              ${it.CommunityRating ? `<div><b>评分</b><span>${it.CommunityRating.toFixed(1)}</span></div>` : ''}
              <div><b>状态</b><span>${playLine}${ud.IsFavorite ? ' <span class="badge">★ 已收藏</span>' : ''}</span></div>
              ${it.Overview ? `<div><b>简介</b><span>${esc(it.Overview)}</span></div>` : ''}
            </div>
            <div class="row" style="margin-top:14px">
              ${sources.length ? `<button class="primary" data-action="play-local"
                data-item="${esc(it.Id)}">▶ 播放</button>` : ''}
              <button data-action="toggle-played" data-id="${esc(it.Id)}" data-played="${ud.Played ? '1' : '0'}">
                ${ud.Played ? '标记未看' : '标记已看'}</button>
              <button data-action="toggle-fav" data-id="${esc(it.Id)}" data-fav="${ud.IsFavorite ? '1' : '0'}">
                ${ud.IsFavorite ? '取消收藏' : '收藏'}</button>
              ${(it.Type === 'Movie' || it.Type === 'Series') ? `<button data-action="cover-manage"
                data-id="${esc(it.Id)}" data-name="${esc(it.Name)}">更换封面</button>` : ''}
              <button class="danger" data-action="delete-item" data-id="${esc(it.Id)}"
                data-name="${esc(it.Name)}" data-type="${esc(it.Type)}">从库中移除</button>
            </div>
          </div>
        </div>
      </div>

      <div class="panel">
        <h3>片源</h3>
        <div class="row" style="margin-bottom:8px;align-items:center">
          <span class="muted">本地播放器</span>
          <select id="localPlayer" style="max-width:200px">
            ${LOCAL_PLAYERS.map(([k, l]) =>
              `<option value="${k}" ${curPlayer === k ? 'selected' : ''}>${l}</option>`).join('')}
          </select>
          <span class="muted">选择会记在这台设备；点「播放」直接唤起，不生效就用「播放列表」</span>
        </div>
        <table class="sources">
          <thead><tr><th>名称 / 直链</th><th>容器 / 大小</th><th>流</th><th></th></tr></thead>
          <tbody>${sourceRows}</tbody>
        </table>
      </div>

      <div id="playerSlot"></div>
      ${children}`;
  }

  function renderChildren(title, items) {
    if (!items.length) return '';
    return `<div class="panel">
      <h3>${title}</h3>
      <div class="grid">${items.map(itemCard).join('')}</div>
    </div>`;
  }

  function showPlayer(url, container) {
    const slot = $('#playerSlot');
    if (!slot) return;
    const ok = ['mp4', 'm4v', 'webm'].includes(String(container || '').toLowerCase());
    slot.innerHTML = `<div class="panel player-wrap">
      <h3>浏览器播放</h3>
      ${ok ? '' : `<p class="muted">容器 ${esc(container || '未知')} 浏览器多半播不了（服务端不转码）。
        播不出来就点「复制直链」，交给 VLC / PotPlayer。</p>`}
      <video controls autoplay src="${esc(url)}"></video>
    </div>`;
    const reduce = window.matchMedia && matchMedia('(prefers-reduced-motion: reduce)').matches;
    slot.scrollIntoView({ behavior: reduce ? 'auto' : 'smooth', block: 'start' });
  }

  async function copyText(text, message = '已复制') {
    try {
      await navigator.clipboard.writeText(text);
    } catch (e) {
      // http 页面没有 clipboard API，退回 execCommand
      const ta = document.createElement('textarea');
      ta.value = text;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      document.execCommand('copy');
      ta.remove();
    }
    toast(message);
  }

  // 下载/离线缓存：Android App 里交给原生下载器，浏览器直接走下载链接。
  async function downloadSource(el) {
    const itemId = el.dataset.item;
    const sourceId = el.dataset.source || '';
    const title = el.dataset.title || 'download';
    const container = String(el.dataset.container || '').replace(/^\./, '');
    let filename = title;
    if (container && !filename.toLowerCase().endsWith('.' + container.toLowerCase())) {
      filename += '.' + container;
    }

    const params = new URLSearchParams();
    if (sourceId) params.set('MediaSourceId', sourceId);
    if (state.token) params.set('api_key', state.token);
    const url = `${location.origin}/Items/${encodeURIComponent(itemId)}/Download?${params.toString()}`;

    const native = window.NativeInterface;
    if (native && typeof native.downloadFiles === 'function') {
      native.downloadFiles(JSON.stringify([{ url, title, filename }]));
      toast('已交给客户端下载');
      return;
    }

    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    toast('已开始下载');
  }

  // 唤起本地播放器。直接跳协议，不碰剪贴板；协议没注册时用「播放列表」回退。
  async function playWithLocalPlayer(itemId, sourceId) {
    const sel = $('#localPlayer');
    const player = (sel && sel.value) || store.get('lime.localPlayer.v2') || 'potplayer';
    store.set('lime.localPlayer.v2', player);
    let target = `/web/api/play-target?itemId=${encodeURIComponent(itemId)}` +
      `&player=${encodeURIComponent(player)}`;
    if (sourceId) target += `&sourceId=${encodeURIComponent(sourceId)}`;
    const r = await api(target);
    window.location.href = r.ProtocolUrl;
    setTimeout(() => toast(`正在用 ${r.PlayerLabel} 打开；没反应就点「播放列表」`), 1200);
  }

  async function downloadPlaylist(itemId, sourceId) {
    const sel = $('#localPlayer');
    const player = (sel && sel.value) || store.get('lime.localPlayer.v2') || 'potplayer';
    store.set('lime.localPlayer.v2', player);
    const r = await api(`/web/api/play-target?itemId=${encodeURIComponent(itemId)}` +
      `&sourceId=${encodeURIComponent(sourceId)}&player=${encodeURIComponent(player)}`);
    window.location.href = r.M3uUrl;
  }

  // ---------- 用户 ----------
  const PROVINCES = [
    '北京', '天津', '河北', '山西', '内蒙古', '辽宁', '吉林', '黑龙江',
    '上海', '江苏', '浙江', '安徽', '福建', '江西', '山东', '河南',
    '湖北', '湖南', '广东', '广西', '海南', '重庆', '四川', '贵州',
    '云南', '西藏', '陕西', '甘肃', '青海', '宁夏', '新疆',
    '台湾', '香港', '澳门',
  ];

  const RATING_LABELS = {
    0: '不限制',
    1: '1 级 · G/TV-Y',
    2: '2 级 · PG',
    3: '3 级 · PG-13/TV-14',
    4: '4 级 · R/15',
    5: '5 级 · 18+/TV-MA',
  };

  function ratingLabel(v) { return RATING_LABELS[v] || RATING_LABELS[0]; }

  function ratingOptions(current) {
    return Object.entries(RATING_LABELS).map(([v, label]) =>
      `<option value="${v}"${Number(current) === Number(v) ? ' selected' : ''}>${esc(label)}</option>`
    ).join('');
  }

  const USER_DAY_LABELS = ['一', '二', '三', '四', '五', '六', '日'];

  function parsePlayWindow(raw) {
    try {
      const w = raw ? JSON.parse(raw) : {};
      if (w && w.Start && w.End) return w;
    } catch (e) {
      // 旧数据损坏时按「不限」处理，不影响页面渲染。
    }
    return null;
  }

  function playWindowText(raw) {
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

  function relTime(iso) {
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
  function lastActiveHTML(u) {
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
  const SESSION_LIVE_MS = 5 * 60 * 1000;

  function recentSessions(userId) {
    const now = Date.now();
    return (state.sessions || []).filter((s) => {
      if (s.UserId !== userId || !s.NowPlayingItem) return false;
      if (s.PlayState && s.PlayState.IsPaused) return true;
      const t = new Date(s.LastActivityDate || 0).getTime();
      return !Number.isFinite(t) || now - t <= SESSION_LIVE_MS;
    });
  }

  function sessionPaused(s) {
    return !!(s.PlayState && s.PlayState.IsPaused);
  }

  function presenceHTML(u) {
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

  function updatePresenceCells() {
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
  let userPollTimer = null;

  function stopUserPolling() {
    if (userPollTimer) {
      clearInterval(userPollTimer);
      userPollTimer = null;
    }
  }

  function startUserPolling() {
    stopUserPolling();
    userPollTimer = setInterval(async () => {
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

  async function renderUsers() {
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
  function accessSummary(cfg) {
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

  function provSummaryText() {
    const n = document.querySelectorAll('.prov-chip.on').length;
    return n ? `已选 ${n} 个` : '未选择';
  }

  function renderAccessPanel(ac) {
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

  function readAccessForm() {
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

  function renderVerdict(st) {
    const el = $('#acVerdict');
    if (!el) return;
    el.innerHTML = st.ClientAllow
      ? `<span class="badge ok">放行</span> <span class="muted">${esc(st.ClientReason || '')}</span>`
      : `<span class="badge warn">拒绝</span> <span class="muted">${esc(st.ClientReason || '')}</span>`;
  }

  // ---------- 日志 ----------
  async function renderLogs() {
    $('#crumb').textContent = '日志';
    const data = await api('/web/api/logs?limit=1000');
    state.logs = data.Entries || [];
    state.logLevelNow = data.Level || '';
    state.logDebugUntil = data.DebugUntil || 0;

    const levels = ['', 'DEBUG', 'INFO', 'WARN', 'ERROR'];
    const opts = levels.map((v) =>
      `<option value="${v}" ${(state.logLevel || '') === v ? 'selected' : ''}>${v || '全部级别'}</option>`
    ).join('');
    const components = [...new Set((state.logs || [])
      .map((e) => (e.Attrs && e.Attrs.component) || '')
      .filter(Boolean))].sort();
    const compOpts = ['', ...components].map((v) =>
      `<option value="${v}" ${(state.logComponent || '') === v ? 'selected' : ''}>${v || '全部功能'}</option>`
    ).join('');

    $('#view').innerHTML = `<div class="panel">
      <h3>运行日志（最近 1000 条，当前级别 ${esc(state.logLevelNow || 'INFO')}）</h3>
      <div class="row" style="margin-bottom:10px">
        <select id="logLevel" style="max-width:130px">${opts}</select>
        <select id="logComponent" style="max-width:150px">${compOpts}</select>
        <input id="logSearch" placeholder="搜索关键词" style="max-width:220px" value="${esc(state.logQuery || '')}">
        <button data-action="refresh-logs">刷新</button>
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
    paintLogRows();
  }

  function paintLogRows() {
    const tbody = $('#logBody');
    if (!tbody) return;
    const level = (state.logLevel || '').toUpperCase();
    const component = (state.logComponent || '').toLowerCase();
    const q = (state.logQuery || '').trim().toLowerCase();
    const all = state.logs || [];
    const list = all.filter((e) => {
      if (level && String(e.Level || '').toUpperCase() !== level) return false;
      if (component && String((e.Attrs && e.Attrs.component) || '').toLowerCase() !== component) return false;
      if (!q) return true;
      const attrs = Object.entries(e.Attrs || {}).map(([k, v]) => `${k}=${v}`).join(' ');
      return (String(e.Message || '') + ' ' + attrs).toLowerCase().includes(q);
    });

    tbody.innerHTML = list.map((e) => {
      const attrs = Object.entries(e.Attrs || {}).map(([k, v]) => `${k}=${v}`).join(' ');
      return `<tr>
        <td class="muted" style="white-space:nowrap">${e.Time ? new Date(e.Time).toLocaleString('zh-CN', { hour12: false }) : '—'}</td>
        <td>${esc(e.Level || '')}</td>
        <td>${esc(e.Message || '')}${attrs ? `<div class="muted" style="font-size:11px;word-break:break-all">${esc(attrs)}</div>` : ''}</td>
      </tr>`;
    }).join('') || `<tr><td colspan="3" class="muted">${all.length ? '没有匹配的日志' : '还没有日志'}</td></tr>`;

    const counter = $('#logCount');
    if (counter) counter.textContent = `${list.length} / ${all.length} 条`;
  }

  // ---------- 播放记录 ----------
  async function renderHistory() {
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

  // ---------- API Key ----------
  function shortKey(token) {
    const s = String(token || '');
    return s.length > 12 ? `${s.slice(0, 6)}…${s.slice(-4)}` : s;
  }

  function keyExpiryCell(k) {
    if (!k.ExpiresAt) return '<span class="muted">永久</span>';
    const t = new Date(k.ExpiresAt).getTime();
    if (!Number.isFinite(t)) return '<span class="muted">—</span>';
    if (t <= Date.now()) return '<span class="badge warn">已过期</span>';
    return `<span class="muted">${new Date(t).toLocaleDateString('zh-CN')}</span>`;
  }

  function keyOwner() {
    const id = $('#keyUser') ? $('#keyUser').value : '';
    return (state.keyUsers || []).find((u) => u.Id === id) || null;
  }

  function renderKeyPrivilege() {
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

  async function renderKeys() {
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

  function segmentModeLabel(v) {
    return ({ auto: '自动', fixed: '固定', off: '关闭' })[v] || v || '自动';
  }

  function renderSegmentLibraryRules(segLibs) {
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

  // ---------- 片头片尾精准提取队列 ----------
  const SEG_TARGET_STATUS = {
    queued: ['待跑', 'warn'],
    running: ['分析中', 'info'],
    done: ['完成', 'ok'],
    failed: ['失败', 'danger'],
  };

  function segTargetSummaryText(r) {
    if (!r) return '读取中…';
    return `${r.Queued || 0} 待跑 · ${r.Running || 0} 分析中 · ${r.Done || 0} 完成 · ${r.Failed || 0} 失败`;
  }

  function segmentExternalText(s) {
    if (!s || !s.SegmentExternalEnabled) return '已关闭';
    const e = s.SegmentExternal || {};
    const mode = e.Keyed ? 'API Key' : '匿名额度';
    let out = `TheIntroDB · ${mode} · 今日 ${e.RequestsToday || 0}/${e.DailyLimit || 0} · 命中 ${e.Hits || 0} · 无数据 ${e.Misses || 0} · 失败 ${e.Errors || 0}`;
    if (e.BackoffSeconds > 0) out += ` · 退避 ${e.BackoffSeconds}s`;
    return out;
  }

  let segTargetsOpen = false;
  function segTargetRowsHTML(r) {
    const list = (r && r.Targets) || [];
    if (!list.length) return '<span class="muted">还没有加入提取的季，搜索剧名后勾选加入</span>';
    const rows = list.map((t) => {
      const [label, cls] = SEG_TARGET_STATUS[t.Status] || [t.Status || '未知', ''];
      const name = t.SeriesName || t.SeriesId;
      const note = t.Note ? `<span class="seg-target-note" title="${esc(t.Note)}">${esc(t.Note)}</span>` : '';
      const time = t.UpdatedAt ? `<span class="muted seg-target-time">${fmtUnix(t.UpdatedAt)}</span>` : '';
      return `<div class="seg-target-row">
        <span class="badge ${cls}">${esc(label)}</span>
        <span class="seg-target-name">${esc(name)}</span>
        <span class="muted">第 ${esc(String(t.Season || ''))} 季</span>
        ${note}${time}
      </div>`;
    }).join('');
    return `<details class="seg-targets-fold"${segTargetsOpen ? ' open' : ''}>
      <summary>已加入的季（最近 ${list.length} 条）</summary>
      <div class="seg-target-list">${rows}</div>
    </details>`;
  }

  let segTargetPollTimer = 0;
  function scheduleSegTargetPoll(r) {
    clearTimeout(segTargetPollTimer);
    if (!r || !((r.Queued || 0) + (r.Running || 0))) return;
    segTargetPollTimer = setTimeout(() => {
      if (!$('#segmentTargets')) return;
      refreshSegmentTargets().catch(() => {});
    }, 4000);
  }

  async function refreshSegmentTargets() {
    const r = await api('/web/api/segments/targets');
    const sum = $('#segmentTargetSummary');
    if (sum) sum.textContent = segTargetSummaryText(r);
    const box = $('#segmentTargets');
    if (box) {
      const prev = box.querySelector('details.seg-targets-fold');
      if (prev) segTargetsOpen = prev.open;
      box.innerHTML = segTargetRowsHTML(r);
    }
    scheduleSegTargetPoll(r);
    return r;
  }

  // ---------- 片源优先 ----------
  const SOURCE_RANGE_LABELS = {
    dv: 'DV',
    'hdr10+': 'HDR10+',
    hdr10: 'HDR10',
    hlg: 'HLG',
    hdr: 'HDR',
    sdr: 'SDR',
  };
  const SOURCE_RANGE_DEFAULT = ['dv', 'hdr10+', 'hdr10', 'hlg', 'hdr', 'sdr'];
  const SOURCE_PRESETS = {
    quality: { order: ['dv', 'hdr10+', 'hdr10', 'hlg', 'hdr', 'sdr'], resolution: 'first' },
    sdr: { order: ['sdr', 'dv', 'hdr10+', 'hdr10', 'hlg', 'hdr'], resolution: 'range' },
    hdr: { order: ['hdr10+', 'hdr10', 'hlg', 'hdr', 'dv', 'sdr'], resolution: 'range' },
    dv: { order: ['dv', 'hdr10+', 'hdr10', 'hlg', 'hdr', 'sdr'], resolution: 'range' },
  };

  function normalizeSourceOrder(order) {
    const out = [];
    const seen = {};
    (order || []).forEach((raw) => {
      const key = String(raw || '').toLowerCase();
      if (!SOURCE_RANGE_LABELS[key] || seen[key]) return;
      seen[key] = 1;
      out.push(key);
    });
    SOURCE_RANGE_DEFAULT.forEach((key) => {
      if (!seen[key]) out.push(key);
    });
    return out;
  }

  function sourceOrderRowsHTML(order) {
    return normalizeSourceOrder(order).map((tier) => `
      <div class="pref-row" data-pref-tier="${esc(tier)}" data-sort-row>
        <span class="pref-name">${esc(SOURCE_RANGE_LABELS[tier] || tier)}</span>
      </div>`).join('');
  }

  function sourcePrefEditorHTML(prefix, pref, opts) {
    const p = pref || {};
    const order = normalizeSourceOrder(p.RangeOrder);
    const resolution = p.Resolution === 'range' ? 'range' : 'first';
    const maxHeight = Number(p.MaxHeight) || 0;
    const maxOptions = [[0, '不限'], [2160, '2160p'], [1080, '1080p'], [720, '720p']];
    return `
      <div class="source-pref" data-prefix="${esc(prefix)}">
        <div class="row pref-toolbar">
          <span class="muted">按住卡片拖动排序（手机长按），松手自动保存，越靠前越优先</span>
          <button type="button" data-pref-preset="quality">画质优先</button>
          <button type="button" data-pref-preset="dv">DV 优先</button>
          <button type="button" data-pref-preset="hdr">HDR 优先</button>
          <button type="button" data-pref-preset="sdr">SDR 优先</button>
        </div>
        <div class="pref-order" id="${esc(prefix)}Order">${sourceOrderRowsHTML(order)}</div>
        <div class="row pref-options">
          <label class="check-field">
            <span>分辨率与动态范围</span>
            <select id="${esc(prefix)}Resolution">
              <option value="first" ${resolution === 'first' ? 'selected' : ''}>先比分辨率</option>
              <option value="range" ${resolution === 'range' ? 'selected' : ''}>先比动态范围</option>
            </select>
          </label>
          <label class="check-field">
            <span>最高分辨率</span>
            <select id="${esc(prefix)}MaxHeight">
              ${maxOptions.map(([v, label]) =>
                `<option value="${v}" ${maxHeight === v ? 'selected' : ''}>${label}</option>`).join('')}
            </select>
          </label>
        </div>
        <p class="muted" style="margin:8px 0 0">最高分辨率只把超过上限的片源降权，不会隐藏；没有符合上限的版本时仍会回退到可用片源。</p>
      </div>`;
  }

  function sourceOrderLabel(pref) {
    const p = pref || {};
    const order = normalizeSourceOrder(p.RangeOrder).map((tier) => SOURCE_RANGE_LABELS[tier] || tier).join(' > ');
    const mode = p.Resolution === 'range' ? '动态范围优先' : '分辨率优先';
    return order + ' · ' + mode + (Number(p.MaxHeight) ? ` · 最高 ${Number(p.MaxHeight)}p` : '');
  }

  function readSourcePref(prefix) {
    const root = document.querySelector('.source-pref[data-prefix="' + prefix + '"]');
    if (!root) return null;
    const order = Array.prototype.map.call(root.querySelectorAll('[data-pref-tier]'), (el) => el.getAttribute('data-pref-tier'));
    const res = (document.getElementById(prefix + 'Resolution') || {}).value;
    const mh = parseInt((document.getElementById(prefix + 'MaxHeight') || {}).value || '0', 10);
    return {
      RangeOrder: normalizeSourceOrder(order),
      Resolution: res === 'range' ? 'range' : 'first',
      MaxHeight: isFinite(mh) ? mh : 0,
    };
  }

  function applySourcePreset(root, name) {
    const preset = SOURCE_PRESETS[name];
    if (!root || !preset) return;
    const prefix = root.getAttribute('data-prefix');
    const box = document.getElementById(prefix + 'Order');
    if (box) box.innerHTML = sourceOrderRowsHTML(preset.order);
    const res = document.getElementById(prefix + 'Resolution');
    if (res) res.value = preset.resolution;
  }

  async function saveSourcePreference(scope, userId) {
    const prefix = scope === 'global' ? 'gp' : 'up';
    let pref = readSourcePref(prefix);
    if (scope === 'user') {
      const inherit = document.getElementById('upInherit');
      if (inherit && inherit.checked) pref = null;
    }
    if (!pref && scope === 'global') throw new Error('没有找到片源顺序设置');
    const body = { Scope: scope, Preference: pref };
    if (scope === 'user') body.UserId = userId;
    await api('/web/api/source-preference', { method: 'PUT', body: JSON.stringify(body) });
    toast(scope === 'global' ? '片源优先已保存' : '播放偏好已保存');
    if (scope === 'user' && userDetail) await paintUserTab('playback');
  }

  // ---------- 片源名称格式 ----------
  const SOURCE_NAME_FIELDS = [
    ['part', '分盘 CD'],
    ['range', '动态范围'],
    ['resolution', '分辨率'],
    ['fps', '帧率'],
    ['size', '大小'],
    ['bitrate', '码率'],
    ['codec', '编码'],
    ['container', '容器'],
    ['source', '来源'],
    ['platform', '平台'],
    ['group', '发布组'],
  ];
  const SOURCE_NAME_SAMPLE = {
    part: 'CD1',
    range: 'SDR',
    resolution: '1080p',
    fps: '24fps',
    size: '638MB',
    bitrate: '5.9 Mbps',
    codec: 'H.264',
    container: 'MKV',
    source: 'WEB-DL',
    platform: 'Netflix',
    group: 'LAZY',
  };
  let sourceNamePresets = {};

  function sourceNameFieldLabel(key) {
    const hit = SOURCE_NAME_FIELDS.find(([k]) => k === key);
    return hit ? hit[1] : key;
  }

  function sourceNameRowHTML(key, checked) {
    return `<div class="pref-row" data-sn-field-row="${esc(key)}" data-sort-row>
      <label class="check-field">
        <input type="checkbox" data-sn-field="${esc(key)}" ${checked ? 'checked' : ''}>
        <span>${esc(sourceNameFieldLabel(key))}</span>
      </label>
    </div>`;
  }

  function sourceNameEditorHTML(data) {
    const fallback = {
      Fields: ['part', 'range', 'resolution', 'fps', 'size', 'bitrate', 'platform', 'group'],
      Separator: ' · ',
      Compact: false,
    };
    const fmt = (data && data.Format) || fallback;
    sourceNamePresets = (data && data.Presets) || {};
    const selected = {};
    (fmt.Fields || []).forEach((k) => { selected[k] = true; });
    const order = [];
    (fmt.Fields || []).forEach((k) => {
      if (SOURCE_NAME_FIELDS.some(([f]) => f === k) && order.indexOf(k) < 0) order.push(k);
    });
    SOURCE_NAME_FIELDS.forEach(([k]) => { if (order.indexOf(k) < 0) order.push(k); });
    const rows = order.map((k) => sourceNameRowHTML(k, !!selected[k])).join('');
    const sep = fmt.Separator || ' · ';
    const sepOptions = [[' · ', '·'], [' | ', '|'], [' / ', '/'], [' ', '空格']];
    return `
      <div class="source-name-editor">
        <div class="row pref-toolbar">
          <span class="muted">预设</span>
          <button type="button" data-sn-preset="full">完整</button>
          <button type="button" data-sn-preset="standard">标准</button>
          <button type="button" data-sn-preset="compact">紧凑</button>
          <button type="button" data-sn-preset="minimal">极简</button>
        </div>
        <div class="pref-order" id="snFields">${rows}</div>
        <div class="row pref-options">
          <label class="check-field">
            <span>分隔符</span>
            <select id="snSeparator">
              ${sepOptions.map(([v, label]) =>
                `<option value="${esc(v)}" ${sep === v ? 'selected' : ''}>${esc(label)}</option>`).join('')}
            </select>
          </label>
          <label class="check-field">
            <input type="checkbox" id="snCompact" ${fmt.Compact ? 'checked' : ''}>
            <span>紧凑单位（638M / 5.9M）</span>
          </label>
        </div>
        <p class="muted pref-preview">预览：<b id="snPreview"></b></p>
      </div>`;
  }

  function sourceNameSelectedFields() {
    return Array.prototype.map.call(
      document.querySelectorAll('.source-name-editor [data-sn-field]'),
      (el) => (el.checked ? el.getAttribute('data-sn-field') : ''),
    ).filter(Boolean);
  }

  function paintSourceNamePreview() {
    const out = document.getElementById('snPreview');
    if (!out) return;
    const compact = !!(document.getElementById('snCompact') || {}).checked;
    const sep = (document.getElementById('snSeparator') || {}).value || ' · ';
    const sample = Object.assign({}, SOURCE_NAME_SAMPLE);
    if (compact) {
      sample.size = '638M';
      sample.bitrate = '5.9M';
    }
    const parts = sourceNameSelectedFields().map((k) => sample[k]).filter(Boolean);
    out.textContent = parts.length ? parts.join(sep) : '默认（文件名）';
  }

  function applySourceNamePreset(name) {
    const preset = sourceNamePresets[name];
    const box = document.getElementById('snFields');
    if (!preset || !box) return;
    const selected = {};
    (preset.Fields || []).forEach((k) => { selected[k] = true; });
    const order = [];
    (preset.Fields || []).forEach((k) => {
      if (SOURCE_NAME_FIELDS.some(([f]) => f === k) && order.indexOf(k) < 0) order.push(k);
    });
    SOURCE_NAME_FIELDS.forEach(([k]) => { if (order.indexOf(k) < 0) order.push(k); });
    box.innerHTML = order.map((k) => sourceNameRowHTML(k, !!selected[k])).join('');
    const sep = document.getElementById('snSeparator');
    if (sep) sep.value = preset.Separator || ' · ';
    const compact = document.getElementById('snCompact');
    if (compact) compact.checked = !!preset.Compact;
    paintSourceNamePreview();
  }

  async function saveSourceNameFormat() {
    const format = {
      Fields: sourceNameSelectedFields(),
      Separator: (document.getElementById('snSeparator') || {}).value || ' · ',
      Compact: !!(document.getElementById('snCompact') || {}).checked,
    };
    await api('/web/api/source-name-format', {
      method: 'PUT',
      body: JSON.stringify({ Format: format }),
    });
    toast('片源名称格式已保存');
  }

  // ---------- 合集管理 ----------
  // 合集可达上千个，列表走服务端分页（默认 50 / 页）+ 名称/TMDB ID 搜索 + 来源筛选。
  function scrollToCollectionsList() {
    const panel = document.getElementById('colListPanel');
    const view = $('#view');
    if (!panel || !view) return;
    const top = panel.getBoundingClientRect().top - view.getBoundingClientRect().top + view.scrollTop - 12;
    view.scrollTop = Math.max(0, top);
  }

  function reloadCollections() {
    return renderCollections().then(scrollToCollectionsList).catch((err) => toast(err.message, true));
  }

  async function renderCollections() {
    $('#crumb').textContent = '合集管理';
    closeCollectionEditor();
    const limit = state.colLimit || 50;
    const start = Math.max(0, state.colStart || 0);
    const kw = (state.colSearch || '').trim();
    const qs = ['limit=' + encodeURIComponent(limit), 'start=' + encodeURIComponent(start)];
    if (kw) qs.push('search=' + encodeURIComponent(kw));
    if (state.colSource) qs.push('source=' + encodeURIComponent(state.colSource));
    if (state.colLibrary) qs.push('library=' + encodeURIComponent(state.colLibrary));
    const [data, taskAct, libs] = await Promise.all([
      api('/web/api/collections?' + qs.join('&')),
      api('/web/api/tasks/active').catch(() => null),
      api('/web/api/libraries').catch(() => []),
    ]);
    const items = data.Items || [];
    const total = data.TotalRecordCount != null ? data.TotalRecordCount : items.length;
    // 当前页被删空/筛选后越界：退回最后一页重新拉，避免停在空页。
    if (items.length === 0 && total > 0 && start > 0) {
      state.colStart = Math.max(0, Math.floor((total - 1) / limit) * limit);
      return renderCollections();
    }
    const enabled = data.CollectionsEnabled !== false;
    const autoEnabled = data.CollectionsAutoEnabled !== false;
    const groupEnabled = data.CollectionsGroupInLibrary !== false;
    const backfill = ((taskAct && taskAct.Tasks) || []).find((t) => t.Key === 'collection');
    const filtered = !!(kw || state.colSource || state.colLibrary);
    const movieLibs = (libs || []).filter((l) => l && l.Kind !== 'tvshows');
    const sizes = [50, 100, 200];
    if (sizes.indexOf(limit) < 0) sizes.push(limit);

    const rows = items.map((c) => {
      const poster = c.PosterTag
        ? `/Items/${encodeURIComponent(c.Id)}/Images/Primary?tag=${encodeURIComponent(c.PosterTag)}&maxWidth=160`
        : '';
      const thumb = poster
        ? `<img class="col-thumb" loading="lazy" decoding="async" src="${esc(poster)}" alt="">`
        : `<span class="col-thumb col-thumb-ph">${esc((c.Name || '?').slice(0, 1))}</span>`;
      const count = c.MemberCount || 0;
      const clientVisible = c.ClientVisible === true;
      const why = c.Hidden
        ? '已隐藏，客户端不显示'
        : count < 2
          ? '少于 2 部的合集只在后台展示，客户端列表和详情都会隐藏'
          : '合集总开关或自动合集开关已关闭，客户端不显示';
      const name = clientVisible
        ? `<a href="/#/item/${encodeURIComponent(c.Id)}" target="_blank" rel="noopener">${esc(c.Name)}</a>`
        : `<span title="${esc(why)}">${esc(c.Name)}</span>`;
      return `<tr>
        <td>${thumb}</td>
        <td>
          ${name}
          ${c.Hidden ? '<span class="badge">已隐藏</span>' : ''}
          ${!clientVisible && !c.Hidden ? `<span class="badge warn" title="${esc(why)}">客户端不显示</span>` : ''}
          ${c.Overview ? `<div class="muted mini col-ov" title="${esc(c.Overview)}">${esc(c.Overview)}</div>` : ''}
        </td>
        <td><span class="badge">${c.Source === 'tmdb' ? 'TMDB 自动' : '手动'}</span></td>
        <td>${c.MemberCount || 0} 部</td>
        <td class="muted">${c.Source === 'manual' ? '可编辑' : (c.MetadataChecked ? '已同步' : '待同步')}</td>
        <td class="col-actions">
          <button data-action="collection-edit" data-id="${esc(c.Id)}">编辑</button>
          <button data-action="collection-toggle" data-id="${esc(c.Id)}" data-hidden="${c.Hidden ? '0' : '1'}">${c.Hidden ? '显示' : '隐藏'}</button>
          ${c.Source === 'manual' ? `<button class="danger" data-action="collection-delete" data-id="${esc(c.Id)}" data-name="${esc(c.Name)}">删除</button>` : ''}
        </td>
      </tr>`;
    }).join('') || `<tr><td colspan="6" class="muted">${filtered
      ? '没有符合筛选条件的合集'
      : '还没有合集。开启「自动生成 TMDB 合集」后运行合集回填，或点「新建合集」手动创建。'}</td></tr>`;

    const pager = total > 0 ? `
        <div class="col-pager">
          <span class="muted mini">第 ${start + 1}–${start + items.length} 个，共 ${total} 个</span>
          <span class="col-pager-btns">
            <button data-action="collection-page" data-start="${Math.max(0, start - limit)}" ${start <= 0 ? 'disabled' : ''}>上一页</button>
            <button data-action="collection-page" data-start="${start + limit}" ${start + items.length >= total ? 'disabled' : ''}>下一页</button>
            <select id="colPageSize" aria-label="每页条数">
              ${sizes.map((n) => `<option value="${n}" ${n === limit ? 'selected' : ''}>每页 ${n} 个</option>`).join('')}
            </select>
          </span>
        </div>` : '';

    $('#view').innerHTML = `
      <div class="panel">
        <h3>合集开关</h3>
        <div class="row">
          <label class="check-field"><input type="checkbox" id="colEnabled" ${enabled ? 'checked' : ''}><span>启用合集功能（总开关）</span></label>
          <label class="check-field"><input type="checkbox" id="colAuto" ${autoEnabled ? 'checked' : ''}><span>自动生成 TMDB 合集</span></label>
          <label class="check-field"><input type="checkbox" id="colGroup" ${groupEnabled ? 'checked' : ''}><span>电影库内分组显示合集</span></label>
          <button class="primary" data-action="collection-save-settings">保存开关</button>
        </div>
        <p class="muted" style="margin:8px 0 0">总开关关闭后，所有客户端（Jellyfin / Emby 客户端和 LiMe WebUI）都不再显示合集入口，已有合集数据保留，重新开启即恢复。关闭自动合集只隐藏 TMDB 合集，手动合集不受影响。「电影库内分组显示合集」开启时，浏览电影媒体库会把合集内影片折叠成合集封面（与 Jellyfin「Group movies into collections」/ Emby「Group items into collections」一致，未显式传参的客户端默认按此生效）；关闭后电影库始终列出全部单部影片。客户端显式传 <code>collapseBoxSetItems=false</code> / <code>GroupItemsIntoCollections=false</code> 时以客户端为准。</p>
        <div class="kv" style="margin-top:12px">
          <div><b>自动合集</b><span>${data.AutoCount || 0} 个</span></div>
          <div><b>手动合集</b><span>${data.ManualCount || 0} 个</span></div>
          <div><b>已隐藏</b><span>${data.HiddenCount || 0} 个</span></div>
        </div>
      </div>
      <div class="panel">
        <h3>合集回填</h3>
        <div class="task-list">${renderTaskRows({ Tasks: backfill ? [backfill] : [] })}</div>
        <p class="muted" style="margin:8px 0 0">存量电影不需要重新刮削：回填会逐部查询 TMDB 所属合集并补齐合集简介与海报/背景图（图片中文优先），可随时停止、下次继续（约每万部 8–10 分钟）。默认每天 05:00 自动增量回填，可在「系统 → 定时任务」修改时间或关闭；新刮削的电影会自动归入合集。</p>
      </div>
      <div class="panel" id="colListPanel">
        <h3>合集列表 <span class="muted mini">共 ${total} 个${filtered ? '（已筛选）' : ''}</span></h3>
        <div class="row" style="margin-bottom:12px">
          <input id="colSearch" placeholder="搜索合集名称 / TMDB ID（回车）" style="max-width:260px" value="${esc(state.colSearch || '')}">
          <select id="colSource" style="max-width:160px">
            <option value="" ${state.colSource ? '' : 'selected'}>全部来源</option>
            <option value="tmdb" ${state.colSource === 'tmdb' ? 'selected' : ''}>TMDB 自动</option>
            <option value="manual" ${state.colSource === 'manual' ? 'selected' : ''}>手动</option>
          </select>
          <select id="colLibrary" style="max-width:180px">
            <option value="" ${state.colLibrary ? '' : 'selected'}>全部媒体库</option>
            ${movieLibs.map((l) => `<option value="${esc(l.ID)}" ${state.colLibrary === l.ID ? 'selected' : ''}>${esc(l.Name)}</option>`).join('')}
          </select>
          <button data-action="collection-filter">筛选</button>
          <button class="primary" data-action="collection-new">新建合集</button>
        </div>
        <table>
          <thead><tr><th>封面</th><th>名称</th><th>来源</th><th>成员</th><th>状态</th><th>操作</th></tr></thead>
          <tbody>${rows}</tbody>
        </table>
        <p class="muted mini" style="margin:8px 0 0">客户端（WebUI / Jellyfin / Emby）只展示至少 2 部且未隐藏的合集；少于 2 部的单部/空合集只在后台管理，名称不可点击预览。</p>
        ${pager}
      </div>`;
  }

  async function openCollectionEditor(id) {
    let meta = null;
    let members = [];
    if (id) {
      const res = await api('/web/api/collections/' + encodeURIComponent(id));
      meta = res.Item;
      members = res.Items || [];
    }
    state.colEdit = {
      id: id || '',
      source: meta ? meta.Source : 'manual',
      name: meta ? meta.Name : '',
      overview: meta ? (meta.Overview || '') : '',
      hidden: !!(meta && meta.Hidden),
      members: members.map((m) => ({
        Id: m.Id, Name: m.Name, ProductionYear: m.ProductionYear, ImageTags: m.ImageTags || {},
      })),
      results: [],
      searched: false,
    };
    paintCollectionEditor();
  }

  function closeCollectionEditor() {
    state.colEdit = null;
    const el = document.getElementById('colModal');
    if (el) el.remove();
  }

  function paintCollectionEditor() {
    const ed = state.colEdit;
    if (!ed) return;
    let el = document.getElementById('colModal');
    if (!el) {
      el = document.createElement('div');
      el.id = 'colModal';
      el.className = 'modal';
      document.body.appendChild(el);
    }
    const manual = ed.source === 'manual';
    el.innerHTML = `<div class="modal-card col-modal-card" role="dialog" aria-modal="true" aria-label="编辑合集">
      <div class="col-modal-head">
        <h3>${ed.id ? '编辑合集' : '新建合集'}</h3>
        <button type="button" data-action="collection-close">关闭</button>
      </div>
      <label class="field"><span>名称</span>
        <input id="colName" maxlength="120" value="${esc(ed.name || '')}" placeholder="例如：哈利·波特系列"></label>
      <label class="field"><span>简介（可选）</span>
        <textarea id="colOverview" rows="2" placeholder="合集简介">${esc(ed.overview || '')}</textarea></label>
      ${ed.id ? `<label class="check-field"><input type="checkbox" id="colHidden" ${ed.hidden ? 'checked' : ''}><span>隐藏该合集（客户端不显示）</span></label>` : ''}
      ${manual ? `
        <div class="col-pick">
          <div class="row">
            <input id="colMovieSearch" placeholder="搜索电影片名，回车或点搜索" style="flex:1">
            <button type="button" data-action="collection-movie-search">搜索</button>
          </div>
          <div id="colResults" class="col-results"></div>
          <div class="col-sel-head">已选影片 <span id="colSelCount">${ed.members.length}</span> 部</div>
          <div id="colSelected" class="col-selected"></div>
        </div>` : '<p class="muted">自动合集的成员由 TMDB 同步，这里只能修改名称、简介和隐藏状态；要调整成员请重新刮削对应电影。</p>'}
      <div class="modal-actions">
        <button type="button" data-action="collection-close">取消</button>
        <button type="button" class="primary" data-action="collection-save">保存</button>
      </div>
    </div>`;
    paintCollectionSelected();
    paintCollectionResults();
    const input = document.getElementById('colMovieSearch');
    if (input) {
      input.addEventListener('keydown', (e) => {
        if (e.key !== 'Enter') return;
        e.preventDefault();
        searchCollectionMovies().catch((err) => toast(err.message, true));
      });
    }
  }

  function paintCollectionSelected() {
    const ed = state.colEdit;
    const box = document.getElementById('colSelected');
    if (!ed || !box) return;
    const count = document.getElementById('colSelCount');
    if (count) count.textContent = String(ed.members.length);
    box.innerHTML = ed.members.length
      ? ed.members.map((m) => `<span class="col-chip">${esc(m.Name)}${m.ProductionYear ? ` <em>${m.ProductionYear}</em>` : ''}
          <button type="button" data-action="collection-remove-movie" data-id="${esc(m.Id)}" aria-label="移除">×</button></span>`).join('')
      : '<span class="muted mini">还没有选择影片（至少 2 部才会在客户端显示）</span>';
  }

  function paintCollectionResults() {
    const ed = state.colEdit;
    const box = document.getElementById('colResults');
    if (!ed || !box) return;
    const results = ed.results || [];
    if (!results.length) {
      box.innerHTML = ed.searched ? '<span class="muted mini">没有找到匹配的电影</span>' : '';
      return;
    }
    const chosen = new Set(ed.members.map((m) => m.Id));
    box.innerHTML = results.map((m) => `<button type="button" class="col-res" data-action="collection-add-movie"
        data-id="${esc(m.Id)}" ${chosen.has(m.Id) ? 'disabled' : ''}>
        <span>${esc(m.Name)}${m.ProductionYear ? ` <em>${m.ProductionYear}</em>` : ''}</span>
        <span class="muted mini">${chosen.has(m.Id) ? '已加入' : '+ 加入'}</span>
      </button>`).join('');
  }

  async function searchCollectionMovies() {
    const ed = state.colEdit;
    const input = document.getElementById('colMovieSearch');
    if (!ed || !input) return;
    const term = (input.value || '').trim();
    if (!term) return;
    ed.searched = true;
    ed.results = [];
    paintCollectionResults();
    try {
      const data = await api('/Items?' + new URLSearchParams({
        Recursive: 'true', IncludeItemTypes: 'Movie', SearchTerm: term,
        Limit: '20', SortBy: 'SortName', SortOrder: 'Ascending',
      }));
      if (state.colEdit !== ed) return;
      ed.results = data.Items || [];
    } catch (e) {
      toast(e.message, true);
    }
    paintCollectionResults();
  }

  function addCollectionMovie(id) {
    const ed = state.colEdit;
    if (!ed || ed.members.some((m) => m.Id === id)) return;
    const m = (ed.results || []).find((x) => x.Id === id);
    if (!m) return;
    ed.members.push({ Id: m.Id, Name: m.Name, ProductionYear: m.ProductionYear, ImageTags: m.ImageTags || {} });
    paintCollectionSelected();
    paintCollectionResults();
  }

  function removeCollectionMovie(id) {
    const ed = state.colEdit;
    if (!ed) return;
    ed.members = ed.members.filter((m) => m.Id !== id);
    paintCollectionSelected();
    paintCollectionResults();
  }

  async function saveCollectionEditor() {
    const ed = state.colEdit;
    if (!ed) return;
    const isNew = !ed.id;
    const nameEl = document.getElementById('colName');
    const ovEl = document.getElementById('colOverview');
    const hiddenEl = document.getElementById('colHidden');
    const name = ((nameEl && nameEl.value) || '').trim();
    if (!name) { toast('请填写合集名称', true); return; }
    const body = { Name: name, Overview: ((ovEl && ovEl.value) || '').trim() };
    if (ed.id) body.Hidden = !!(hiddenEl && hiddenEl.checked);
    if (ed.source === 'manual') body.ItemIds = ed.members.map((m) => m.Id);
    if (ed.id) {
      await api('/web/api/collections/' + encodeURIComponent(ed.id), { method: 'PUT', body: JSON.stringify(body) });
      toast('合集已保存');
    } else {
      if ((body.ItemIds || []).length < 2 &&
        !confirm('少于 2 部影片的合集不会在客户端显示。仍然创建？')) return;
      await api('/web/api/collections', { method: 'POST', body: JSON.stringify(body) });
      toast('合集已创建');
      // 新建后回到第一页并清掉筛选，避免新建的合集被旧筛选/页码藏起来。
      state.colStart = 0;
      state.colSearch = '';
      state.colSource = '';
      state.colLibrary = '';
    }
    closeCollectionEditor();
    await renderCollections();
    if (isNew) scrollToCollectionsList();
  }

  // ---------- 系统 ----------
  // ---------- 封面管理（电影/剧集自定义封面） ----------
  let coverChanged = false;

  function closeCoverModal() {
    const m = $('#coverModal');
    if (!m || m.classList.contains('hidden')) return;
    m.classList.add('hidden');
    if (coverChanged) {
      coverChanged = false;
      route();
    }
  }

  async function renderCovers() {
    $('#crumb').textContent = '封面管理';
    const q = (state.coverQuery || '').trim();
    let custom = { Items: [] };
    try {
      custom = await api('/web/api/covers');
    } catch (e) {
      toast(e.message, true);
    }
    let results = [];
    if (q) {
      const params = new URLSearchParams({
        SearchTerm: q, Recursive: 'true', IncludeItemTypes: 'Movie,Series', Limit: '30', SortBy: 'SortName',
      });
      try {
        const data = await api('/Items?' + params.toString());
        results = data.Items || [];
      } catch (e) {
        toast(e.message, true);
      }
    }
    const list = custom.Items || [];
    const posterURLOf = (it) => {
      const tag = it.ImageTags && it.ImageTags.Primary;
      return tag ? `/Items/${encodeURIComponent(it.Id)}/Images/Primary?tag=${encodeURIComponent(tag)}&maxWidth=160` : '';
    };
    const cardHTML = (c) => `
      <div class="cv-row">
        <div class="cv-thumb">${c.PosterUrl ? `<img loading="lazy" decoding="async" alt="" src="${esc(c.PosterUrl + '&maxWidth=200')}">` : ''}</div>
        <div class="cv-meta">
          <div class="cv-name" title="${esc(c.Name)}">${esc(c.Name)}</div>
          <div class="muted cv-sub">${esc(TYPE_LABEL[c.Type] || c.Type)}${c.ProductionYear ? ` · ${c.ProductionYear}` : ''}
            ${c.PosterLocked ? ' <span class="badge ok">封面</span>' : ''}${c.BackdropLocked ? ' <span class="badge ok">背景图</span>' : ''}</div>
          <div class="cv-actions">
            <button data-action="cover-manage" data-id="${esc(c.ItemId)}" data-name="${esc(c.Name)}">更换</button>
            <a class="btn" href="#/item/${encodeURIComponent(c.ItemId)}">详情</a>
          </div>
        </div>
      </div>`;
    const resultHTML = (it) => {
      const poster = posterURLOf(it);
      return `<div class="cv-row">
        <div class="cv-thumb">${poster ? `<img loading="lazy" decoding="async" alt="" src="${esc(poster)}">` : ''}</div>
        <div class="cv-meta">
          <div class="cv-name">${esc(it.Name)}</div>
          <div class="muted cv-sub">${esc(TYPE_LABEL[it.Type] || it.Type)}${it.ProductionYear ? ` · ${it.ProductionYear}` : ''}${it.TmdbId ? ` · TMDB ${esc(it.TmdbId)}` : ''}</div>
        </div>
        <button data-action="cover-manage" data-id="${esc(it.Id)}" data-name="${esc(it.Name)}">更换封面</button>
      </div>`;
    };
    $('#view').innerHTML = `
      <div class="panel">
        <h3>已自定义封面 ${list.length ? `<span class="muted">${list.length} 部</span>` : ''}</h3>
        <p class="muted" style="margin:0 0 8px">管理员手工上传的电影/剧集封面和背景图。上传后会加锁：重新扫描、刮削、手动识别、海报/背景图回填都不会覆盖；点「更换」可重新上传或恢复默认。</p>
        ${list.length
          ? `<div class="cv-grid" style="grid-template-columns:repeat(auto-fill,minmax(300px,1fr))">${list.map(cardHTML).join('')}</div>`
          : '<div class="empty">还没有自定义封面。在下方搜索电影或剧集开始设置。</div>'}
      </div>
      <div class="panel">
        <h3>搜索电影 / 剧集</h3>
        <div class="row" style="align-items:center">
          <input id="coverSearch" placeholder="输入片名搜索电影或剧集" value="${esc(q)}" style="max-width:360px;flex:1">
          <button class="primary" data-action="cover-search">搜索</button>
        </div>
        <div id="coverResults" style="margin-top:10px">
          ${q ? (results.length ? results.map(resultHTML).join('') : '<div class="empty">没有找到匹配的条目</div>') : ''}
        </div>
      </div>`;
    const inp = $('#coverSearch');
    if (inp) {
      inp.addEventListener('keydown', (e) => {
        if (e.key !== 'Enter') return;
        e.preventDefault();
        handleAction('cover-search', inp).catch((err) => toast(err.message, true));
      });
    }
  }

  async function openCoverModal(id, name) {
    const modal = $('#coverModal');
    const body = $('#coverBody');
    if (!modal || !body) return;
    // coverChanged 只在关闭弹窗后由 closeCoverModal 重置：连续打开多个条目时
    // 不丢前面已经做过的修改提示。
    $('#coverModalTitle').textContent = '更换封面' + (name ? ' · ' + name : '');
    body.innerHTML = '<div class="muted">加载中…</div>';
    modal.classList.remove('hidden');
    try {
      const st = await api('/web/api/covers/' + encodeURIComponent(id));
      paintCoverBody(st);
    } catch (e) {
      body.innerHTML = `<div class="empty">${esc(e.message)}</div>`;
    }
  }

  function paintCoverBody(st) {
    const body = $('#coverBody');
    if (!body) return;
    const SOURCE_LABEL = { custom: '自定义', tmdb: 'TMDB 自动', local: '本地海报', none: '无图' };
    const rows = [
      { kind: 'poster', label: '竖版封面', cls: '', hint: '2:3 竖图，用于海报卡片。支持 JPG / PNG / WebP / GIF，最大 64MB。',
        url: st.PosterUrl, locked: st.PosterLocked, source: st.PosterSource },
      { kind: 'backdrop', label: '背景图', cls: ' cv-wide', hint: '16:9 横图，用于详情页大图。',
        url: st.BackdropUrl, locked: st.BackdropLocked, source: st.BackdropSource },
    ];
    body.innerHTML = rows.map((r) => `
      <div class="cv-row">
        <div class="cv-thumb${r.cls}">${r.url ? `<img alt="" decoding="async" src="${esc(r.url)}">` : '<span>暂无</span>'}</div>
        <div class="cv-meta">
          <div class="cv-name">${r.label} <span class="badge${r.locked ? ' ok' : ''}">${esc(SOURCE_LABEL[r.source] || r.source || '')}</span></div>
          <div class="muted cv-sub">${r.hint}</div>
          <div class="cv-actions">
            <input type="file" accept="image/jpeg,image/png,image/webp,image/gif" hidden data-cv-file="${r.kind}">
            <button class="primary" data-cv-pick="${r.kind}">上传${r.kind === 'poster' ? '封面' : '背景图'}</button>
            ${r.locked && st.CanReset ? `<button data-cv-reset="${r.kind}">恢复默认</button>` : ''}
          </div>
        </div>
      </div>`).join('') + (st.CanReset ? '' : `<div class="muted cv-sub">${st.TmdbId ? '未配置 TMDB Key' : '该条目没有 TMDB ID'}，恢复默认不可用；上传自定义封面不受影响。</div>`);

    body.querySelectorAll('[data-cv-pick]').forEach((btn) => {
      btn.onclick = () => {
        const input = body.querySelector(`[data-cv-file="${btn.dataset.cvPick}"]`);
        if (input) input.click();
      };
    });
    body.querySelectorAll('[data-cv-file]').forEach((input) => {
      input.onchange = async () => {
        const file = input.files && input.files[0];
        if (!file) return;
        if (file.size > 64 * 1024 * 1024) {
          input.value = '';
          return toast('图片太大（上限 64MB）', true);
        }
        const kind = input.dataset.cvFile;
        const imageType = kind === 'backdrop' ? 'Backdrop' : 'Primary';
        try {
          const fd = new FormData();
          fd.append('file', file);
          const res = await fetch(`/Items/${encodeURIComponent(st.ItemId)}/Images/${imageType}`, {
            method: 'POST',
            headers: { 'X-Emby-Token': state.token },
            body: fd,
          });
          if (res.status === 401) { logout(); throw new Error('登录已失效'); }
          if (!res.ok) throw new Error((await res.text().catch(() => '')) || `上传失败（${res.status}）`);
          coverChanged = true;
          const next = await api('/web/api/covers/' + encodeURIComponent(st.ItemId));
          paintCoverBody(next);
          toast(kind === 'poster' ? '封面已更新' : '背景图已更新');
        } catch (e) {
          input.value = '';
          toast(e.message || '上传失败', true);
        }
      };
    });
    body.querySelectorAll('[data-cv-reset]').forEach((btn) => {
      btn.onclick = async () => {
        btn.disabled = true;
        try {
          const next = await api(`/web/api/covers/${encodeURIComponent(st.ItemId)}/reset?kind=${btn.dataset.cvReset}`, { method: 'POST' });
          coverChanged = true;
          paintCoverBody(next);
          toast(btn.dataset.cvReset === 'poster' ? '已恢复默认封面' : '已恢复默认背景图');
        } catch (e) {
          btn.disabled = false;
          toast(e.message || '恢复失败', true);
        }
      };
    });
  }

  async function renderSystem() {
    $('#crumb').textContent = '系统';
    const [info, cfg, scan, settings, backdrops, posters, stills, failures, tasks, stats, segLibs, segTargets, sourcePref, sourceName] = await Promise.all([
      api('/System/Info'),
      api('/System/Configuration'),
      api('/web/api/scan'),
      api('/web/api/settings'),
      api('/web/api/images/backdrops'),
      api('/web/api/images/posters'),
      api('/web/api/images/stills'),
      api('/web/api/scrape/failures?limit=1'),
      api('/web/api/tasks/history?limit=10'),
      ensureStats(),
      api('/web/api/segments/libraries').catch(() => null),
      api('/web/api/segments/targets').catch(() => null),
      api('/web/api/source-preference').catch(() => null),
      api('/web/api/source-name-format').catch(() => null),
    ]);
    const fc = (k) => (failures.Counts && failures.Counts[k]) || 0;
    // 版本检查要请求 GitHub，首次打开会额外等一会；先渲染「检查中…」，
    // 结果回来再补那一行，别把整个系统页卡住。
    const infoRows = [
      ['服务器名', info.ServerName],
      ['LiMe 版本', stats.ProductVersion || 'dev'],
      ['最新版本', null],
      ['服务器 ID', info.Id],
      ['地址', info.LocalAddress],
      ['数据目录', info.ProgramDataPath],
      ['架构', info.SystemArchitecture],
    ].map(([k, v]) => v === null
      ? `<div><b>${k}</b><span id="latestVer">检查中…</span></div>`
      : `<div><b>${k}</b><span>${esc(v || '—')}</span></div>`).join('');

    const cfgRows = Object.entries(cfg || {}).map(([k, v]) =>
      `<div><b>${esc(k)}</b><span>${esc(Array.isArray(v) ? v.join(', ') : v)}</span></div>`).join('');

    const TASK_LABEL = { scan: '扫描', scrape: '刮削', avatar: '演员头像', backup: '备份' };
    const TASK_STATUS = { ok: '成功', error: '失败', partial: '未跑完' };
    const taskRows = (tasks || []).map((t) => {
      const dur = Math.max(0, (t.FinishedAt || 0) - (t.StartedAt || 0));
      return `<tr>
        <td>${esc(TASK_LABEL[t.Kind] || t.Kind)}</td>
        <td class="muted">${fmtUnix(t.StartedAt)}</td>
        <td>${fmtDuration(dur)}</td>
        <td>${esc(TASK_STATUS[t.Status] || t.Status)}</td>
        <td class="muted" style="max-width:520px;word-break:break-all">${esc(t.Detail || '')}</td>
      </tr>`;
    }).join('') || '<tr><td colspan="5" class="muted">还没有执行记录</td></tr>';

    const scanRows = [
      ['状态', scan.Running ? '扫描中' : '空闲'],
      ['上次开始', fmtUnix(scan.LastStarted)],
      ['上次结束', fmtUnix(scan.LastFinished)],
      ['上次条数', String(scan.LastCount || 0)],
      ['上次错误', scan.LastError || '—'],
    ].map(([k, v]) => `<div><b>${k}</b><span>${esc(v)}</span></div>`).join('');

    // 单次刮削时长上限：预设常用值，非预设值（环境变量配置的）也原样显示。
    const curTimeout = settings.ScrapeTimeoutSeconds || 0;
    const presetTimeouts = [3600, 10800, 21600, 43200, 86400, 172800, 0];
    let timeoutOptions = presetTimeouts.map((v) =>
      `<option value="${v}" ${curTimeout === v ? 'selected' : ''}>${scrapeTimeoutLabel(v)}</option>`);
    if (!presetTimeouts.includes(curTimeout)) {
      timeoutOptions.unshift(`<option value="${curTimeout}" selected>${scrapeTimeoutLabel(curTimeout)}（当前）</option>`);
    }

    $('#view').innerHTML = `
      <div class="sys-tabs">
        <button data-action="sys-tab" data-tab="basic" class="active">常规</button>
        <button data-action="sys-tab" data-tab="scrape">刮削与图片</button>
        <button data-action="sys-tab" data-tab="playback">播放</button>
        <button data-action="sys-tab" data-tab="advanced">高级</button>
      </div>
      <div class="panel" data-sys="basic"><h3>服务器</h3><div class="kv">${infoRows}</div></div>
      <div class="panel" data-sys="basic"><h3>扫描</h3><div class="kv">${scanRows}</div>
        <div class="row" style="margin-top:12px"><button data-action="scan">立即全量扫描</button></div></div>
      <div class="panel" data-sys="scrape"><h3>TMDB 刮削</h3>
        <div class="kv">
          <div><b>API Key</b><span>${settings.TMDBKeyCount
            ? `${settings.TMDBKeyCount} 个：${esc((settings.TMDBKeyHints || []).join('、'))}`
            : '未配置'}</span></div>
          <div><b>代理</b><span>${esc(settings.TMDBProxy || '—')}</span></div>
          <div><b>状态</b><span>${settings.ScrapeEnabled ? '已启用' : '未启用'}</span></div>
          <div><b>单次上限</b><span>${scrapeTimeoutLabel(curTimeout)}</span></div>
        </div>
        <div class="row" style="margin-top:12px">
          <input id="tmdbKey" placeholder="添加一个 API Key（留空不改）" style="max-width:320px">
          <input id="tmdbProxy" placeholder="代理，如 http://192.0.2.10:7890"
            style="max-width:320px" value="${esc(settings.TMDBProxy || '')}">
          <button class="primary" data-action="save-settings" data-save-group="scrape">保存 TMDB 设置</button>
          ${settings.TMDBKeyCount ? '<button data-action="clear-tmdb-keys">清空 Key</button>' : ''}
        </div>
        <div class="row" style="margin-top:12px">
          <select id="scrapeTimeout" style="max-width:160px">${timeoutOptions.join('')}</select>
          <button class="primary" data-action="save-settings" data-save-group="scrape">保存上限</button>
          <span class="muted">单次刮削上限，到点自动暂停，剩余条目下次继续；选「不限」则一次跑完</span>
        </div>
        <p class="muted" style="margin:8px 0 0">支持多个 Key，刮削时自动轮询；遇到 429 会换下一个。</p>
      </div>
      <div class="panel" data-sys="basic"><h3>实时监控</h3>
        <div class="row">
          <label class="check-field">
            <input type="checkbox" id="realtimeMonitor" ${settings.RealtimeMonitor ? 'checked' : ''}>
            <span>实时监控媒体库目录</span>
          </label>
          <button class="primary" data-action="save-settings" data-save-group="basic">保存监控</button>
        </div>
        <p class="muted" style="margin:8px 0 0">新 .strm 出现后立即增量解析并补刮削，等价于 Emby 的实时监控；关闭后只靠定时或手动扫描。</p>
      </div>
      <div class="panel" data-sys="basic"><h3>搜索</h3>
        <div class="row">
          <span class="muted">演员作品兜底</span>
          <select id="searchPersonMatch" style="max-width:180px">
            ${[['off', '关闭'], ['exact', '完全相等'], ['prefix', '开头匹配'], ['contains', '包含']].map(([v, label]) =>
              `<option value="${v}" ${(settings.SearchPersonMatch || 'exact') === v ? 'selected' : ''}>${label}</option>`).join('')}
          </select>
          <span class="muted">搜索结果顺序</span>
          <select id="searchMatchOrder" style="max-width:180px">
            <option value="title" ${settings.SearchMatchOrder === 'person' ? '' : 'selected'}>片名优先（推荐）</option>
            <option value="person" ${settings.SearchMatchOrder === 'person' ? 'selected' : ''}>演员作品优先</option>
          </select>
          <button class="primary" data-action="save-settings" data-save-group="basic">保存搜索</button>
        </div>
        <div class="row" style="margin-top:10px">
          <label class="check-field">
            <input type="checkbox" id="searchPersonActorOnly" ${settings.SearchPersonActorOnly === false ? '' : 'checked'}>
            <span>兜底只匹配演员署名（不含导演/编剧）</span>
          </label>
        </div>
        <p class="muted" style="margin:8px 0 0">给没有人物搜索入口的客户端（爆米花、Infuse）用：搜索词命中演员名时，把他的作品附在结果里。默认「完全相等 + 片名优先 + 只认演员」；前缀/包含会带出更多作品，可能明显变多。</p>
      </div>
      <div class="panel" data-sys="basic"><h3>接下来观看</h3>
        <div class="row">
          <span class="muted">回看时间窗</span>
          <select id="nextupLookbackDays" style="max-width:180px">
            ${[[365, '最近 365 天'], [90, '最近 90 天'], [30, '最近 30 天'], [0, '不限']].map(([v, label]) =>
              `<option value="${v}" ${Number(settings.NextUpLookbackDays) === v ? 'selected' : ''}>${label}</option>`).join('')}
          </select>
          <button class="primary" data-action="save-settings" data-save-group="basic">保存接下来观看</button>
        </div>
        <div class="row" style="margin-top:10px">
          <label class="check-field">
            <input type="checkbox" id="nextupIncludeResumable" ${settings.NextUpIncludeResumable ? 'checked' : ''}>
            <span>包含看到一半的本集（会和「继续观看」重复）</span>
          </label>
        </div>
        <p class="muted" style="margin:8px 0 0">默认不包含没看完的本集：「接下来观看」只显示上一集已看完、下一集还没开始的剧；看到一半的剧只留在「继续观看」。客户端显式传 EnableResumable 时以客户端为准。</p>
      </div>
      <div class="panel" data-sys="basic"><h3>剧集显示</h3>
        <div class="kv">
          <div><b>剧集详情默认视图</b><span>${settings.SeriesView === 'episodes' ? '显示全部集数' : '按季显示'}</span></div>
        </div>
        <div class="row" style="margin-top:12px">
          <select id="seriesView" style="max-width:240px">
            <option value="seasons" ${settings.SeriesView === 'episodes' ? '' : 'selected'}>按季显示（先列季，点进去看集）</option>
            <option value="episodes" ${settings.SeriesView === 'episodes' ? 'selected' : ''}>显示全部集数（按季分组）</option>
          </select>
          <button class="primary" data-action="save-settings" data-save-group="basic">保存显示</button>
        </div>
        <p class="muted" style="margin:8px 0 0">只影响 LiMe 自带 WebUI 的剧集详情页，保存后刷新页面生效。Jellyfin 客户端（SenPlayer / VidHub / Infuse / Flow）的界面由客户端自己渲染，服务端只提供总集数和未看集数字段。</p>
      </div>
      <div class="panel" data-sys="basic"><h3>合集</h3>
        <div class="kv">
          <div><b>合集功能</b><span>${settings.CollectionsEnabled === false ? '已关闭' : '已启用'}</span></div>
          <div><b>TMDB 自动合集</b><span>${settings.CollectionsAutoEnabled === false ? '已关闭' : '已启用'}</span></div>
          <div><b>电影库内分组显示合集</b><span>${settings.CollectionsGroupInLibrary === false ? '已关闭' : '已启用'}</span></div>
          <div><b>合集数量</b><span>自动 ${settings.CollectionAutoCount || 0} 个 · 手动 ${settings.CollectionManualCount || 0} 个 · 隐藏 ${settings.CollectionHiddenCount || 0} 个</span></div>
        </div>
        <div class="row" style="margin-top:12px">
          <label class="check-field"><input type="checkbox" id="collectionsEnabled" ${settings.CollectionsEnabled === false ? '' : 'checked'}><span>启用合集功能（总开关）</span></label>
          <label class="check-field"><input type="checkbox" id="collectionsAutoEnabled" ${settings.CollectionsAutoEnabled === false ? '' : 'checked'}><span>自动生成 TMDB 合集</span></label>
          <label class="check-field"><input type="checkbox" id="collectionsGroupInLibrary" ${settings.CollectionsGroupInLibrary === false ? '' : 'checked'}><span>电影库内分组显示合集</span></label>
          <button class="primary" data-action="save-settings" data-save-group="collection">保存合集设置</button>
          <a href="#/collections">合集管理 →</a>
        </div>
        <p class="muted" style="margin:8px 0 0">总开关关闭后，客户端不再显示合集入口，已有数据保留；重新开启即恢复。「电影库内分组显示合集」开启后，Jellyfin / Emby 客户端浏览电影媒体库时会把合集内影片折叠成合集封面（相当于 Jellyfin 的「Group movies into collections」/ Emby 的「Group items into collections」，客户端显式传 false 时以客户端为准）；关闭后电影库始终显示全部单部影片。自动合集依赖 TMDB：存量电影不用重新刮削，在「合集管理」运行一次合集回填即可补齐，之后新刮削的电影会自动归入合集。手动合集也在「合集管理」里创建和编辑。</p>
      </div>
      <div class="panel" data-sys="basic"><h3>定时任务</h3>
        <div class="kv">
          <div><b>每日增量扫描</b><span>${settings.ScanDailyAt ? esc(settings.ScanDailyAt) : '未启用'}</span></div>
          <div><b>每日刮削</b><span>${settings.ScrapeDailyAt ? esc(settings.ScrapeDailyAt) : '未启用'}</span></div>
          <div><b>封面预生成</b><span>${settings.CoverDailyAt && settings.CoverDailyAt !== 'off' ? `每天 ${esc(settings.CoverDailyAt)}` : '已关闭'}</span></div>
          <div><b>合集自动回填</b><span>${settings.CollectionDailyAt && settings.CollectionDailyAt !== 'off' ? `每天 ${esc(settings.CollectionDailyAt)}` : '已关闭'}</span></div>
          <div><b>数据库备份</b><span>${settings.BackupDailyAt ? `每天 ${esc(settings.BackupDailyAt)}，保留 ${settings.BackupKeep} 份${settings.BackupCompress ? '（gzip 压缩）' : ''}，存放于 ${esc(settings.BackupDirEffective || '')}` : '未启用'}</span></div>
        </div>
        <div class="row" style="margin-top:12px">
          <input id="scanDailyAt" placeholder="扫描 HH:MM，留空关闭" style="max-width:200px"
            value="${esc(settings.ScanDailyAt || '')}">
          <input id="scrapeDailyAt" placeholder="刮削 HH:MM，留空关闭" style="max-width:200px"
            value="${esc(settings.ScrapeDailyAt || '')}">
          <input id="colDailyAt" placeholder="合集回填 HH:MM，off=关闭" style="max-width:220px"
            value="${esc(settings.CollectionDailyAt || 'off')}">
          <input id="backupDailyAt" placeholder="备份 HH:MM，off=关闭" style="max-width:200px"
            value="${esc(settings.BackupDailyAt || 'off')}">
          <input id="backupKeep" type="number" min="1" max="30" placeholder="保留份数" style="max-width:120px"
            value="${settings.BackupKeep || 3}">
          <input id="backupDir" placeholder="备份目录（默认 ${esc(settings.BackupDirEffective || '')}）" style="min-width:260px"
            value="${esc(settings.BackupDir || '')}">
          <button class="primary" data-action="save-settings" data-save-group="basic">保存定时</button>
        </div>
        <div class="row" style="margin-top:12px">
          <label class="check-field"><input type="checkbox" id="backupCompress" ${settings.BackupCompress ? 'checked' : ''}><span>备份 gzip 压缩（.db.gz，体积约降 70–80%，恢复前先 gunzip）</span></label>
          <button data-action="backup-now">立即备份</button>
        </div>
        <p class="muted" style="margin:8px 0 0">扫描、刮削、封面、合集和备份按各自时间独立触发；刮削结束后会自动串行执行缺图回填与已到点的封面/合集任务，同一时刻的其它任务按队列先后排队执行。数据库每天自动备份，保留最近几份；备份目录留空则写在数据目录（/data），改到别的挂载点前先确认容器里已挂载该路径。</p>
        ${(settings.ScheduleHints || []).map((x) => `<p class="muted" style="margin:6px 0 0">${esc(x)}</p>`).join('')}
      </div>
      <div class="panel" data-sys="basic"><h3>最近任务</h3>
        <table>
          <thead><tr><th>任务</th><th>开始</th><th>耗时</th><th>结果</th><th>说明</th></tr></thead>
          <tbody>${taskRows}</tbody>
        </table>
        <p class="muted" style="margin:8px 0 0">扫描、刮削和备份完成后自动记录，保留最近 200 条。</p>
      </div>
      <div class="panel" data-sys="playback"><h3>起播加速</h3>
        <div class="sys-form">
          <label class="field">
            <span>服务端跟跳</span>
            <select id="resolveMode">
              <option value="auto" ${settings.ResolveMode === 'auto' ? 'selected' : ''}>自动（推荐）</option>
              <option value="strict" ${settings.ResolveMode === 'strict' ? 'selected' : ''}>强制解析</option>
              <option value="off" ${settings.ResolveMode === 'off' ? 'selected' : ''}>关闭</option>
            </select>
          </label>
          <label class="field">
            <span>DirectStreamUrl</span>
            <select id="directMode">
              <option value="auto" ${settings.PlaybackDirectMode === 'auto' ? 'selected' : ''}>自动</option>
              <option value="strict" ${settings.PlaybackDirectMode === 'strict' ? 'selected' : ''}>强制</option>
              <option value="off" ${settings.PlaybackDirectMode === 'off' ? 'selected' : ''}>关闭</option>
            </select>
          </label>
          <label class="field check">
            <input type="checkbox" id="streamRequireAuth" ${settings.StreamRequireAuth ? 'checked' : ''}>
            <span>播放端点校验 token</span>
          </label>
        </div>
        <div class="sys-actions">
          <button class="primary" data-action="save-settings" data-save-group="playback">保存起播</button>
        </div>
        <p class="muted" style="margin:8px 0 0">跟跳 auto 最多等 500ms，成功直接给 CDN 地址，失败/超时回退原 302，连续失败 3 次熔断 5 分钟。走 PanSave 反代且开启多人同播时，这里会被同播逻辑接管，DirectStreamUrl 保持反代地址。保存即时生效，不用重启。</p>
      </div>
      <div class="panel" data-sys="playback"><h3>片源优先</h3>
        <p class="muted" style="margin:0 0 10px">同一部片有 SDR / HDR / DV 多个版本时，决定客户端自动选哪个。用户可以在「用户 → 播放」里单独覆盖，这里是没有单独配置时的全局默认。</p>
        ${sourcePrefEditorHTML('gp', sourcePref && (sourcePref.Global || sourcePref.Default))}
        <div class="sys-actions">
          <button class="primary" data-action="save-source-pref-global">保存片源优先</button>
        </div>
        <p class="muted" style="margin:8px 0 0">只影响客户端自动选第一个版本；手动选版本的客户端仍以用户选择为准。服务端不做转码。</p>
      </div>
      <div class="panel" data-sys="playback"><h3>片源名称</h3>
        <p class="muted" style="margin:0 0 10px">控制版本选择器里显示哪些字段。按住卡片拖动排序（手机长按），松手自动保存；播放器放不下时用「紧凑」或「极简」，发布组默认放最后。</p>
        ${sourceNameEditorHTML(sourceName)}
        <div class="sys-actions">
          <button class="primary" data-action="save-source-name-format">保存片源名称</button>
        </div>
      </div>
      <div class="panel" data-sys="playback"><h3>并发与播放保护</h3>
        <div class="kv">
          <div><b>当前状态</b><span>${settings.PlaybackActive ? '播放中，后台任务会降速' : '空闲，后台任务可全速'}</span></div>
          <div><b>115 上游占用</b><span>${settings.UpstreamActive || 0} / ${settings.UpstreamConcurrency || 6}${settings.UpstreamWaiting ? `，排队 ${settings.UpstreamWaiting}` : ''}</span></div>
        </div>
        <div class="sys-form compact">
          <label class="field">
            <span>115 总并发</span>
            <input id="upstreamConcurrency" type="number" min="1" max="8" value="${settings.UpstreamConcurrency || 6}">
          </label>
          <label class="field">
            <span>直链预热并发</span>
            <input id="directURLConcurrency" type="number" min="1" max="6" value="${settings.DirectURLConcurrency || 4}">
          </label>
          <label class="field">
            <span>后台并发</span>
            <input id="backgroundConcurrency" type="number" min="1" max="6" value="${settings.BackgroundConcurrency || 4}">
          </label>
          <label class="field">
            <span>播放预留</span>
            <input id="playbackReserve" type="number" min="0" max="8"
              value="${settings.PlaybackReserve == null ? 2 : settings.PlaybackReserve}">
          </label>
        </div>
        <div class="sys-actions">
          <button class="primary" data-action="save-settings" data-save-group="concurrency">保存并发</button>
        </div>
        <p class="muted" style="margin:8px 0 0">115 总并发是所有直链预热、探测、片头片尾和播放解析共用的硬上限，建议 6，最多 8。直链/后台是分类子上限，实际不会超过总并发。播放中后台会再让出预留槽位，停止 90 秒后恢复。</p>
      </div>
      <div class="panel" data-sys="playback"><h3>多人同播（115 复制）</h3>
        <div class="sys-form">
          <label class="field">
            <span>模式</span>
            <select id="sameStreamMode">
              <option value="auto" ${settings.SameStreamMode !== 'on' && settings.SameStreamMode !== 'off' ? 'selected' : ''}>自动（推荐）</option>
              <option value="on" ${settings.SameStreamMode === 'on' ? 'selected' : ''}>强制开启</option>
              <option value="off" ${settings.SameStreamMode === 'off' ? 'selected' : ''}>关闭</option>
            </select>
          </label>
          <div class="field">
            <span>PanSave 反代</span>
            <input id="sameStreamEntries" placeholder="http://192.0.2.10:1886"
              value="${esc(settings.SameStreamEntries || '')}">
            <button data-action="test-same-entry">测试</button>
          </div>
          <label class="field">
            <span>对外域名</span>
            <input id="sameStreamHosts" placeholder="ps.example.com"
              value="${esc(settings.SameStreamHosts || '')}">
          </label>
          <div class="field">
            <span>公网测试地址</span>
            <input id="sameStreamProbeUrl" placeholder="https://ps.example.com:50021"
              value="${esc(settings.SameStreamProbeURL || '')}">
            <button data-action="test-same-host">测试公网</button>
          </div>
        </div>
        <div class="sys-actions">
          <button class="primary" data-action="save-settings" data-save-group="same">保存同播</button>
        </div>
        <p class="muted" style="margin:10px 0 0;line-height:1.6">
          <b>复制不是在 LiMe 里做的。</b>LiMe 只负责把 <code>DirectStreamUrl</code> 指向 PanSave 的
          Emby 反代（如 1886/1888），由 PanSave 按设备分配网盘副本。所以这里要填
          <b>PanSave 的反代地址</b>，填成 LiMe 自己的 886/888 不会生效。
        </p>
        <p class="muted" style="margin:6px 0 0;line-height:1.6">
          · 留空 = 关闭复制：第二台设备播同一文件会因 115 并发限制返回 403<br>
          · 只有外网客户端才需要填「对外域名」，内网直接走反代地址<br>
          · 第二台首次起播要等副本创建，约 1~2 秒
        </p>
        <p class="muted" style="margin:6px 0 0">最近检测到 —— 内网：${esc((settings.SameStreamSeenPrivate || []).join('、') || '无')}；公网：${esc((settings.SameStreamSeenPublic || []).join('、') || '无')}</p>
        <p class="muted" style="margin:6px 0 0">环境变量 ${esc(settings.SameStreamEnvEntry || 'LIME_INTERNAL_URL')} / ${esc((settings.SameStreamEnvHosts || []).join(',') || 'LIME_PROXY_HOSTS')} 已设置时优先于这里。</p>
      </div>
      <div class="panel" data-sys="playback"><h3>片源探测</h3>
        <div class="kv">
          <div><b>夜间状态</b><span>${settings.ProbeWarmup ? '已启用' : '已关闭'}${settings.ProbeFull ? ' · 全量已登记' : ''}</span></div>
          <div><b>待探测</b><span>收藏 ${settings.ProbePendingFavorites || 0} / 收藏+在追 ${settings.ProbePendingWatching || 0} / 收藏+在追+入库 ${settings.ProbePendingWatchingRecent || 0} / 全部 ${settings.ProbePendingTotal || 0}</span></div>
        </div>
        <div class="sys-form">
          <label class="field check">
            <input type="checkbox" id="probeWarmup" ${settings.ProbeWarmup ? 'checked' : ''}>
            <span>启用夜间探测</span>
          </label>
          <label class="field">
            <span>范围</span>
            <select id="probeScope">
              <option value="watching_recent" ${settings.ProbeScope === 'watching_recent' ? 'selected' : ''}>收藏 + 在追 + 最近入库</option>
              <option value="watching" ${settings.ProbeScope === 'watching' ? 'selected' : ''}>收藏 + 在追</option>
              <option value="favorites" ${settings.ProbeScope === 'favorites' ? 'selected' : ''}>只探测收藏</option>
              <option value="recent" ${settings.ProbeScope === 'recent' ? 'selected' : ''}>最近 30 天 + 观看进度</option>
              <option value="all" ${settings.ProbeScope === 'all' ? 'selected' : ''}>全库</option>
            </select>
          </label>
          <label class="field short">
            <span>时间窗</span>
            <input id="probeWindow" placeholder="03:00-09:00 / all"
              value="${esc(settings.ProbeWindow || '03:00-09:00')}">
          </label>
          <label class="field short">
            <span>单次最长</span>
            <input id="probeMaxRun" placeholder="0=不限" value="${esc(settings.ProbeMaxRun || '0')}">
          </label>
          <label class="field short">
            <span>即时上限</span>
            <input id="probeIngestMax" type="number" min="0" placeholder="0=不限"
              value="${settings.ProbeIngestMax == null ? 0 : settings.ProbeIngestMax}">
          </label>
          <label class="field short">
            <span>最近天数</span>
            <input id="probeRecentDays" type="number" min="1" value="${settings.ProbeRecentDays || 30}">
          </label>
        </div>
        <div class="sys-actions">
          <button class="primary" data-action="save-settings" data-save-group="probe">保存探测设置</button>
        </div>
        <p class="muted" style="margin:8px 0 0">即时探测处理播放、详情页、小批量入库，最近 7 天入库的片源也会定时补探测（不依赖监控和夜间时间窗）；夜间探测在时间窗内批量补历史片源，09:00 停止并保留进度。概览「后台任务」可点「立即全量」马上开始，或点「夜间全量」只在时间窗内执行。</p>
      </div>
      <div class="panel" data-sys="playback"><h3>片头片尾</h3>
        <div class="kv">
          <div><b>状态</b><span>${settings.SegmentExtract ? '已启用' : '已关闭'}</span></div>
          <div><b>待分析</b><span title="全库还没有片头片尾分析结果的条目，不受上面「回填范围」限制">${settings.SegmentPending || 0} 个条目（全库）</span></div>
          <div><b>精准队列</b><span id="segmentTargetSummary">${segTargets ? segTargetSummaryText(segTargets) : `${settings.SegmentTargetQueued || 0} 待跑 · ${settings.SegmentTargetRunning || 0} 分析中 · ${settings.SegmentTargetDone || 0} 完成 · ${settings.SegmentTargetFailed || 0} 失败`}</span></div>
          <div><b>外部库</b><span>${esc(segmentExternalText(settings))}</span></div>
        </div>
        <div class="sys-form">
          <label class="field check">
            <input type="checkbox" id="segmentExtract" ${settings.SegmentExtract ? 'checked' : ''}>
            <span>启用提取</span>
          </label>
          <label class="field">
            <span>回填范围</span>
            <select id="segmentScope">
              <option value="active" ${settings.SegmentScope === 'active' ? 'selected' : ''}>最近在看 ≥10 分钟（推荐）</option>
              <option value="watching" ${settings.SegmentScope === 'watching' ? 'selected' : ''}>收藏 + 在追</option>
              <option value="favorites" ${settings.SegmentScope === 'favorites' ? 'selected' : ''}>只回填收藏</option>
              <option value="recent" ${settings.SegmentScope === 'recent' ? 'selected' : ''}>最近 7 天 + 观看进度</option>
              <option value="all" ${settings.SegmentScope === 'all' ? 'selected' : ''}>全库</option>
            </select>
          </label>
          <label class="field short" title="单集观看多久后自动补齐整剧；0=关闭">
            <span>自动触发</span>
            <input id="segmentAutoAfter" placeholder="5m / 0=关闭"
              value="${esc(settings.SegmentAutoAfter || '10m')}">
          </label>
          <label class="field" title="同时下载几集头尾音频；越小越省带宽">
            <span>并发</span>
            <input type="number" id="segmentConcurrency" min="1" max="8" step="1"
              value="${settings.SegmentConcurrency || 2}">
          </label>
          <label class="field check">
            <input type="checkbox" id="segmentPreferLowBitrate" ${settings.SegmentPreferLowBitrate ? 'checked' : ''}>
            <span>低码率优先</span>
          </label>
          <label class="field check">
            <input type="checkbox" id="segmentExternalEnabled" ${settings.SegmentExternalEnabled ? 'checked' : ''}>
            <span>外部片头片尾库</span>
          </label>
          <label class="field short" title="外部标记保留天数；0=永久缓存（不再自动刷新）">
            <span>缓存刷新</span>
            <input type="number" id="segmentExternalRefreshDays" min="0" max="365" step="1"
              value="${settings.SegmentExternalRefreshDays == null ? 30 : settings.SegmentExternalRefreshDays}">
          </label>
          <div class="field wide">
            <span>TheIntroDB Key</span>
            <input id="segmentExternalKey" type="password" autocomplete="off"
              placeholder="${settings.SegmentExternalKeySet ? '已设置，留空不改' : '选填，留空使用匿名额度'}"
              value="${settings.SegmentExternalKeySet ? SECRET_MASK : ''}"
              style="flex:1 1 300px;max-width:380px">
            ${settings.SegmentExternalKeySet ? '<button data-action="clear-segment-external-key">清空 Key</button>' : ''}
          </div>
        </div>
        <div class="sys-actions">
          <button class="primary" data-action="save-settings" data-save-group="segment">保存片头片尾</button>
          <button data-action="scan-segments">立即提取一批</button>
          <button data-action="scan-fingerprints">补齐缺失指纹</button>
        </div>
        <div class="seg-search">
          <span class="muted">搜索剧集</span>
          <input id="segmentSearch" placeholder="剧名关键词，如 庆余年">
          <button data-action="segment-search">搜索</button>
          <button data-action="segment-add">加入提取</button>
        </div>
        <div id="segmentSearchResults" class="seg-results"></div>
        <div id="segmentTargets" class="seg-targets">${segTargetRowsHTML(segTargets)}</div>
        <p class="muted" style="margin:8px 0 0">章节随探测顺手获取，零额外流量；没有标准章节的剧会在夜间探测时间窗内自动跑音频指纹，一次只跑一季。并发数控制同时下载几集头尾音频，低码率优先会挑体积最小的片源做指纹。精准提取可搜索剧名，把整部剧缺片头片尾的季直接排进队列；已完整识别片头片尾的季不会重复分析。外部库按 TMDB ID 预取时间轴，未命中再回退本地分析。</p>
        <div class="muted" style="margin:6px 0 0;font-size:12px">外部时间轴数据来源 <a href="https://theintrodb.org" target="_blank" rel="noopener">TheIntroDB</a>；API Key 注册/获取：<a href="https://theintrodb.org/sign-up" target="_blank" rel="noopener">https://theintrodb.org/sign-up</a>（登录后在 Dashboard 复制，选填；文档 <a href="https://theintrodb.org/docs" target="_blank" rel="noopener">theintrodb.org/docs</a>）。仅用于个人媒体库本机缓存；缓存刷新设 0 表示永久保留。</div>
      </div>
      <div class="panel" data-sys="playback"><h3>按媒体库规则</h3>
        <p class="muted" style="margin:0 0 8px">没有单独配置的库跟随上面的全局设置。规则只影响自动识别结果和返回给客户端的片段，不会删除已有片段；手动标记始终优先。</p>
        <div id="segmentLibraryRules">${renderSegmentLibraryRules(segLibs)}</div>
      </div>
      <div class="panel" data-sys="playback"><h3>卡顿告警</h3>
        <div class="sys-form">
          <label class="field short">
            <span>判定阈值</span>
            <input id="stallAfterMin" type="number" min="1" max="60" title="进度多久不动告警（分钟）"
              value="${Math.max(1, Math.round((settings.StallAlertSeconds || 120) / 60))}">
          </label>
          <label class="field short">
            <span>冷却时间</span>
            <input id="stallCooldownMin" type="number" min="1" max="1440" title="同一会话冷却（分钟）"
              value="${Math.max(1, Math.round((settings.StallCooldownSeconds || 600) / 60))}">
          </label>
        </div>
        <div class="sys-actions">
          <button class="primary" data-action="save-settings" data-save-group="stall">保存告警</button>
        </div>
        <p class="muted" style="margin:8px 0 0">暂停、切后台或系统挂起期间客户端会停止上报，这段时间不会算作卡顿；只有持续收到进度心跳但位置不动才会告警。</p>
      </div>
      <div class="panel" data-sys="scrape"><h3>背景图清晰度</h3>
        <div class="kv">
          <div><b>下载尺寸</b><span>${esc(settings.BackdropSize || 'original')}</span></div>
          <div><b>状态</b><span>${backdrops.Running
            ? `回填中 ${backdrops.Processed || 0}/${backdrops.Total || '?'}`
            : (backdrops.LastFinished
              ? `上次完成 ${fmtUnix(backdrops.LastFinished)}，处理 ${backdrops.Processed || 0} 张`
              : '未运行')}</span></div>
          ${backdrops.LastError ? `<div><b>上次错误</b><span>${esc(backdrops.LastError)}</span></div>` : ''}
        </div>
        <div class="row" style="margin-top:12px">
          <select id="backdropSize" style="max-width:200px">
            <option value="w780" ${settings.BackdropSize === 'w780' ? 'selected' : ''}>w780 · 约 1280×720</option>
            <option value="w1280" ${settings.BackdropSize === 'w1280' ? 'selected' : ''}>w1280 · 约 1920×1080</option>
            <option value="original" ${(settings.BackdropSize || 'original') === 'original' ? 'selected' : ''}>original · 原图</option>
          </select>
          <button class="primary" data-action="save-settings" data-save-group="scrape">保存尺寸</button>
          <button data-action="refresh-backdrops" ${backdrops.Running ? 'disabled' : ''}>按当前尺寸重新下载</button>
        </div>
        <p class="muted" style="margin:8px 0 0">尺寸只影响之后的新刮削和下次重新下载，已有图不会自动替换。w780 省空间，w1280 在 1080p 屏上够用，original 最清晰。重新下载是小时级任务，期间可正常播放。</p>
      </div>
      <div class="panel" data-sys="scrape"><h3>海报清晰度</h3>
        <div class="kv">
          <div><b>下载尺寸</b><span>${esc(settings.PosterSize || 'w780')}</span></div>
          <div><b>状态</b><span>${posters.Running
            ? `回填中 ${posters.Processed || 0}/${posters.Total || '?'}`
            : (posters.LastFinished
              ? `上次完成 ${fmtUnix(posters.LastFinished)}，处理 ${posters.Processed || 0} 张`
              : '未运行')}</span></div>
          ${posters.LastError ? `<div><b>上次错误</b><span>${esc(posters.LastError)}</span></div>` : ''}
        </div>
        <div class="row" style="margin-top:12px">
          <select id="posterSize" style="max-width:200px">
            <option value="w342" ${settings.PosterSize === 'w342' ? 'selected' : ''}>w342（小，省空间）</option>
            <option value="w500" ${settings.PosterSize === 'w500' ? 'selected' : ''}>w500（中）</option>
            <option value="w780" ${(!settings.PosterSize || settings.PosterSize === 'w780') ? 'selected' : ''}>w780（大，推荐）</option>
            <option value="original" ${settings.PosterSize === 'original' ? 'selected' : ''}>original（原图，最大）</option>
          </select>
          <button class="primary" data-action="save-settings" data-save-group="scrape">保存尺寸</button>
          <button data-action="refresh-posters" ${posters.Running ? 'disabled' : ''}>重新下载海报（${esc(settings.PosterSize || 'w780')}）</button>
        </div>
        <p class="muted" style="margin:8px 0 0">新刮削的电影/剧集/季海报按所选尺寸下载。改尺寸不会自动重下存量，点「重新下载海报」才会按新尺寸替换电影/剧集海报（季海报随整季刮削更新）；约 2.2 万张，w780 约 3GB，original 视原图大小可能几十 GB。不会覆盖面板里手工上传的封面。</p>
      </div>
      <div class="panel" data-sys="scrape"><h3>单集封面</h3>
        <div class="kv">
          <div><b>当前方式</b><span>${settings.EpisodeStills ? 'TMDB 剧照（16:9）' : '继承剧集大海报'}</span></div>
          <div><b>剧照尺寸</b><span>${esc(settings.StillSize || 'w185')}</span></div>
          <div><b>下载状态</b><span>${stills.Running
            ? `回填中 ${stills.Processed || 0}/${stills.Total || '?'} 季`
            : (stills.LastFinished
              ? `上次完成 ${fmtUnix(stills.LastFinished)}，处理 ${stills.Processed || 0} 季`
              : '未运行')}</span></div>
          ${stills.LastError ? `<div><b>上次错误</b><span>${esc(stills.LastError)}</span></div>` : ''}
        </div>
        <div class="row" style="margin-top:12px">
          <select id="episodeStills" style="max-width:280px">
            <option value="0" ${!settings.EpisodeStills ? 'selected' : ''}>继承剧集海报（不下载剧照）</option>
            <option value="1" ${settings.EpisodeStills ? 'selected' : ''}>下载 TMDB 剧照</option>
          </select>
          <select id="stillSize" style="max-width:180px">
            <option value="w92" ${settings.StillSize === 'w92' ? 'selected' : ''}>w92（小）</option>
            <option value="w185" ${(!settings.StillSize || settings.StillSize === 'w185') ? 'selected' : ''}>w185（推荐）</option>
            <option value="w300" ${settings.StillSize === 'w300' ? 'selected' : ''}>w300（清晰）</option>
            <option value="original" ${settings.StillSize === 'original' ? 'selected' : ''}>original（原图）</option>
          </select>
          <button class="primary" data-action="save-settings" data-save-group="scrape">保存封面</button>
        </div>
        <div class="row" style="margin-top:12px">
          <button data-action="refresh-stills" ${(!settings.EpisodeStills || stills.Running) ? 'disabled' : ''}>重新下载单集剧照（${esc(settings.StillSize || 'w185')}）</button>
          <button data-action="cleanup-stills">清理单集封面</button>
        </div>
        <p class="muted" style="margin:8px 0 0">继承模式直接用剧集大海报，省空间也省 TMDB 请求。剧照模式按所选尺寸下载；重新下载会替换旧图并删除旧尺寸文件，每个单集只保留一个版本。清理会把存量单集改回剧集海报并删除剧照文件，面板上传的封面和本地 poster.jpg 不受影响。</p>
      </div>
      <div class="panel" data-sys="scrape"><h3>刮削失败报告</h3>
        <div class="kv">
          <div><b>TMDB ID 失效</b><span>${fc('not_found')} 条</span></div>
          <div><b>接口错误</b><span>${fc('api_error')} 条</span></div>
          <div><b>海报下载失败</b><span>${fc('poster')} 条</span></div>
          <div><b>背景图下载失败</b><span>${fc('backdrop')} 条</span></div>
          <div><b>标题图下载失败</b><span>${fc('logo')} 条</span></div>
        </div>
        <div class="kv" style="margin-top:8px">
          <div><b>存量：没 TMDB ID</b><span>${failures.Health.NoTmdbId || 0}</span></div>
          <div><b>存量：有 ID 但没刮过</b><span>${failures.Health.Unscraped || 0}</span></div>
          <div><b>存量：缺海报 / 缺背景图</b><span>${failures.Health.MissingPoster || 0} / ${failures.Health.MissingBackdrop || 0}</span></div>
          <div><b>TMDB 确认无图</b><span>${failures.Health.NoArtwork || 0} 条</span></div>
        </div>
        <div class="row" style="margin-top:12px">
          <button data-action="download-failures">下载 CSV</button>
        </div>
        <p class="muted" style="margin:8px 0 0">刮削/回填过程中失败过的条目会记在这里，修好后自动消失。「缺背景图」多半是 TMDB 本身只有海报、没有背景图，不是下载失败。</p>
      </div>
      <div class="panel" data-sys="advanced"><h3>图片与缓存</h3>
        <div class="kv" id="storageRows">${storageRowsHTML(state.storage)}</div>
        <div class="row" style="margin-top:12px">
          <button data-action="refresh-storage">刷新统计</button>
          <button data-action="cleanup-storage">清理无引用图片和缓存</button>
        </div>
        <p class="muted" style="margin:8px 0 0">只删除 data/images 下已经没有任何条目引用的文件；缩放缓存只清 10 分钟前的，避免影响正在加载的图片。面板上传的封面和本地 poster.jpg 不会被清理。</p>
      </div>
      <div class="panel" data-sys="advanced"><h3>运行诊断</h3>
        <div class="kv">
          <div><b>运行时长</b><span>${fmtUptime(stats.UptimeSec || 0)}</span></div>
          <div><b>数据库延迟</b><span>${stats.DBLatencyMs == null ? '—' : stats.DBLatencyMs + ' ms'}</span></div>
          <div><b>Goroutine</b><span>${stats.Goroutines || 0}</span></div>
          <div><b>磁盘可用</b><span>${fmtBytes(stats.DiskFreeBytes)} / ${fmtBytes(stats.DiskTotalBytes)}</span></div>
          <div><b>监控目录</b><span>${stats.WatchDirs || 0}</span></div>
        </div>
      </div>
      <div class="panel" data-sys="advanced"><h3>原始配置</h3>
        <details>
          <summary class="muted">展开查看 /System/Configuration 原始字段</summary>
          <div class="kv" style="margin-top:10px">${cfgRows}</div>
        </details>
      </div>`;
    applySystemTab();
    paintSourceNamePreview();
    loadStoragePanel(true);
    scheduleSegTargetPoll(segTargets);
    const paintUpdate = (u, tries) => {
      const el = $('#latestVer');
      if (!el || !u) return;
      // 后端改为后台检查后，第一次请求先返回空壳；稍等再取一次结果。
      if (!u.Error && !u.Latest && tries < 6) {
        el.textContent = '正在检查更新…';
        setTimeout(() => {
          api('/web/api/update-check').then((next) => paintUpdate(next, tries + 1)).catch(() => {});
        }, 1200);
        return;
      }
      el.textContent = u.Error
        ? `检查失败（${u.Error}）`
        : !u.Latest
          ? '—'
          : (u.HasUpdate ? `${u.Latest} · 有新版本` : `${u.Latest} · 已是最新`);
    };
    api('/web/api/update-check').then((u) => paintUpdate(u, 0)).catch(() => {});
  }

  function storageRowsHTML(s) {
    if (!s) return '<div><b>状态</b><span>正在加载图片统计…</span></div>';
    return [
      ['图片文件', `${s.Images || 0} 个 · ${fmtBytes(s.ImageBytes)}`],
      ['无引用图片', `${s.Orphans || 0} 个 · ${fmtBytes(s.OrphanBytes)}`],
      ['缩放缓存', `${s.Cache || 0} 个 · ${fmtBytes(s.CacheBytes)}`],
    ].map(([k, v]) => `<div><b>${k}</b><span>${esc(v)}</span></div>`).join('');
  }

  async function loadStoragePanel(refresh) {
    if (!refresh && state.storage) {
      updateStorageRows(state.storage);
      return;
    }
    try {
      state.storage = await api('/web/api/storage');
    } catch (e) {
      state.storage = null;
    }
    updateStorageRows(state.storage);
  }

  function updateStorageRows(s) {
    const el = $('#storageRows');
    if (el) el.innerHTML = storageRowsHTML(s);
  }

  function applySystemTab() {
    const tab = state.systemTab || 'basic';
    document.querySelectorAll('[data-sys]').forEach((el) => {
      el.classList.toggle('sys-active', el.dataset.sys === tab);
    });
    document.querySelectorAll('[data-action="sys-tab"]').forEach((el) => {
      el.classList.toggle('active', el.dataset.tab === tab);
    });
  }

  // 保存某个面板后 route() 会整页重绘；先把其他面板还没保存的表单值快照下来，
  // 重绘后再填回去，避免「保存 A 面板顺手丢掉 B 面板的输入」。
  // 无 id 的源名称字段/片头片尾规则字段用 data 属性拼出稳定 key。
  function formFieldKey(el) {
    if (!el) return '';
    if (el.id) return 'id:' + el.id;
    if (el.dataset && el.dataset.snField) return 'sn:' + el.dataset.snField;
    if (el.dataset && el.dataset.f) {
      const box = el.closest ? el.closest('.seg-lib') : null;
      const lid = box && box.dataset ? (box.dataset.libId || '') : '';
      return 'seg:' + lid + ':' + el.dataset.f;
    }
    return '';
  }

  function snapshotFormValues(root, skipPanel) {
    if (!root) return [];
    const snap = [];
    root.querySelectorAll('input, select, textarea').forEach((el) => {
      if (skipPanel && skipPanel.contains(el)) return;
      if (el.type === 'file' || el.type === 'hidden') return;
      const key = formFieldKey(el);
      if (!key) return;
      snap.push({ key, type: el.type, value: el.value, checked: !!el.checked });
    });
    return snap;
  }

  function restoreFormValues(snap) {
    if (!snap || !snap.length) return;
    const root = $('#view') || document;
    const byKey = new Map();
    root.querySelectorAll('input, select, textarea').forEach((el) => {
      const key = formFieldKey(el);
      if (key && !byKey.has(key)) byKey.set(key, el);
    });
    snap.forEach((item) => {
      const el = byKey.get(item.key);
      if (!el || el.type === 'file') return;
      if (item.type === 'checkbox' || item.type === 'radio') {
        if (el.checked === item.checked) return;
        el.checked = item.checked;
        try { el.dispatchEvent(new Event('change', { bubbles: true })); } catch (e) {}
        return;
      }
      if (el.value === item.value) return;
      el.value = item.value;
      try { el.dispatchEvent(new Event('change', { bubbles: true })); } catch (e) {}
    });
  }

  // ---------- 通知 ----------
  async function renderNotify() {
    $('#crumb').textContent = '通知';
    const settings = await api('/web/api/settings');

    // TGEvents：'' 或 all 表示全开，none 表示全关。
    const tgEvents = (settings.TGEvents || '').split(',').filter(Boolean);
    const tgAllOn = !settings.TGEvents || settings.TGEvents === 'all';
    const tgChecked = (e) => (tgAllOn || tgEvents.includes(e)) ? 'checked' : '';

    const hookEvents = (settings.WebhookEvents || '').split(',').filter(Boolean);
    const hookAllOn = !settings.WebhookEvents || settings.WebhookEvents === 'all';
    const hookChecked = (e) => (hookAllOn || hookEvents.includes(e)) ? 'checked' : '';

    $('#view').innerHTML = `
      <div class="panel"><h3>Telegram 播放通知</h3>
        <div class="kv">
          <div><b>状态</b><span>${settings.TGEnabled
            ? (settings.TGReady ? '已启用' : '已启用，但 Token / Chat ID 不完整')
            : '已关闭'}</span></div>
          <div><b>Bot Token</b><span>${settings.TGBotTokenSet ? esc(settings.TGBotTokenHint) : '未配置'}</span></div>
          <div><b>Chat ID</b><span>${esc(settings.TGChatID || '未配置')}</span></div>
          <div><b>推送事件</b><span>${tgEventsLabel(settings.TGEvents)}</span></div>
        </div>
        <div class="row" style="margin-top:12px">
          <input id="tgToken" type="password" placeholder="Bot Token（留空不改）" autocomplete="new-password"
            value="${settings.TGBotTokenSet ? SECRET_MASK : ''}" style="max-width:340px">
          <input id="tgChatId" placeholder="Chat ID，群组为负数" style="max-width:220px"
            value="${esc(settings.TGChatID || '')}">
          <input id="tgProxy" placeholder="代理，如 http://192.0.2.10:7890" style="max-width:300px"
            value="${esc(settings.TGProxy || '')}">
        </div>
        <div class="row" style="margin-top:12px">
          <label class="check-field">
            <input type="checkbox" id="tgEnabled" ${settings.TGEnabled ? 'checked' : ''}>
            <span>启用通知</span>
          </label>
          <label class="check-field"><input type="checkbox" class="tg-event" value="start" ${tgChecked('start')}><span>开始</span></label>
          <label class="check-field"><input type="checkbox" class="tg-event" value="pause" ${tgChecked('pause')}><span>暂停</span></label>
          <label class="check-field"><input type="checkbox" class="tg-event" value="resume" ${tgChecked('resume')}><span>继续</span></label>
          <label class="check-field"><input type="checkbox" class="tg-event" value="stop" ${tgChecked('stop')}><span>停止</span></label>
          <label class="check-field"><input type="checkbox" class="tg-event" value="stall" ${tgChecked('stall')}><span>卡顿</span></label>
          <label class="check-field"><input type="checkbox" class="tg-event" value="health" ${tgChecked('health')}><span>健康告警</span></label>
          <button class="primary" data-action="save-settings">保存</button>
          <button data-action="tg-test">发送测试消息</button>
        </div>
        <p class="muted" style="margin:8px 0 0">把播放、暂停、继续、停止、卡顿和磁盘/DB 健康告警推送到 Telegram；消息包含用户、设备、片名、进度和 16:9 背景图（没有则用竖版海报）。Token 找 @BotFather 要，Chat ID 找 @userinfobot。NAS 直连 api.telegram.org 不通时填代理。</p>
      </div>
      <div class="panel"><h3>Telegram 入库通知</h3>
        <div class="kv">
          <div><b>状态</b><span>${settings.IngestTGEnabled
            ? (settings.IngestTGReady ? '已启用' : '已启用，但 Bot 配置不完整')
            : '已关闭'}</span></div>
          <div><b>Bot 来源</b><span>${settings.IngestTGMode === 'custom' ? '独立 Bot' : '复用播放通知 Bot'}</span></div>
          <div><b>Bot Token</b><span>${settings.IngestTGMode === 'custom'
            ? (settings.IngestTGBotTokenSet ? esc(settings.IngestTGBotTokenHint) : '未配置')
            : (settings.TGBotTokenSet ? '复用 ' + esc(settings.TGBotTokenHint) : '复用播放通知 Bot（未配置）')}</span></div>
          <div><b>Chat ID</b><span>${esc(settings.IngestTGChatID || '未配置')}</span></div>
          <div><b>待通知</b><span>${settings.IngestTGPending || 0} 条</span></div>
          <div><b>合并延迟</b><span>${esc(settings.IngestTGDelay || '3m')}</span></div>
          <div><b>批量阈值</b><span>${settings.IngestTGBulkLimit || 200} 条</span></div>
        </div>
        <div class="row" style="margin-top:12px">
          <label class="check-field">
            <input type="checkbox" id="ingestTGEnabled" ${settings.IngestTGEnabled ? 'checked' : ''}>
            <span>启用入库通知</span>
          </label>
          <label class="check-field">
            <span>Bot</span>
            <select id="ingestTGMode" style="margin-left:6px">
              <option value="playback" ${settings.IngestTGMode !== 'custom' ? 'selected' : ''}>复用播放通知 Bot</option>
              <option value="custom" ${settings.IngestTGMode === 'custom' ? 'selected' : ''}>使用独立 Bot</option>
            </select>
          </label>
        </div>
        <div class="row" id="ingestCustomRow" style="margin-top:12px;display:${settings.IngestTGMode === 'custom' ? 'flex' : 'none'}">
          <input id="ingestTGToken" type="password" placeholder="独立 Bot Token（留空不改）" autocomplete="new-password"
            value="${settings.IngestTGBotTokenSet ? SECRET_MASK : ''}" style="max-width:340px">
          <input id="ingestTGChatId" placeholder="Chat ID，群组为负数" style="max-width:220px"
            value="${esc(settings.IngestTGChatID || '')}">
          <input id="ingestTGProxy" placeholder="代理，如 http://192.0.2.10:7890" style="max-width:300px"
            value="${esc(settings.IngestTGProxy || '')}">
        </div>
        <div class="row" style="margin-top:12px">
          <label class="check-field">
            <span>合并延迟</span>
            <input id="ingestTGDelay" style="max-width:100px;margin-left:6px"
              value="${esc(settings.IngestTGDelay || '3m')}">
          </label>
          <label class="check-field">
            <span>最长等待</span>
            <input id="ingestTGMaxWait" style="max-width:100px;margin-left:6px"
              value="${esc(settings.IngestTGMaxWait || '30m')}">
          </label>
          <label class="check-field">
            <span>批量阈值</span>
            <input id="ingestTGBulkLimit" type="number" min="1" max="5000" style="max-width:100px;margin-left:6px"
              value="${settings.IngestTGBulkLimit || 200}">
          </label>
          <button class="primary" data-action="save-settings">保存</button>
          <button data-action="ingest-tg-test">发送测试消息</button>
        </div>
        <p class="muted" style="margin:8px 0 0">新入库条目刮削完成后推送，剧集同季多集合并成一条，电影每部单独一条；图片优先 16:9 背景图，没有则用竖版海报。Bot 可以和播放通知共用，也可以单独配置。</p>
      </div>
      <details class="panel">
        <summary style="cursor:pointer"><h3 style="display:inline">Webhook（出站）</h3>
          <span class="muted" style="margin-left:8px">${settings.WebhookEnabled ? (settings.WebhookURL ? '已启用' : '已启用，地址为空') : '未启用'}${settings.WebhookURL ? ' · ' + esc(settings.WebhookURL) : ''}${settings.WebhookSecretSet ? ' · 已设置签名密钥' : ''}</span>
        </summary>
        <p class="muted" style="margin:10px 0 0">事件格式兼容 Emby：<code>Event</code> / <code>Item</code> / <code>User</code> / <code>Server</code>。异步发送，失败重试 3 次。</p>
        ${settings.WebhookLastAt ? `<p class="muted" style="margin:6px 0 0">最近投递：${settings.WebhookLastOK ? '成功' : '失败'}${settings.WebhookLastStatus ? ' · HTTP ' + settings.WebhookLastStatus : ''} · ${esc(settings.WebhookLastAt)}${settings.WebhookLastError ? ' · ' + esc(String(settings.WebhookLastError).slice(0, 160)) : ''}</p>` : ''}
        <div class="row" style="margin-top:10px">
          <input id="webhookUrl" placeholder="https://example.com/webhook" style="max-width:460px"
            value="${esc(settings.WebhookURL || '')}">
          <label class="check-field">
            <input type="checkbox" id="webhookEnabled" ${settings.WebhookEnabled ? 'checked' : ''}>
            <span>启用</span>
          </label>
        </div>
        <div class="row" style="margin-top:10px">
          <label class="check-field"><input type="checkbox" class="hook-event" value="start" ${hookChecked('start')}><span>开始播放</span></label>
          <label class="check-field"><input type="checkbox" class="hook-event" value="pause" ${hookChecked('pause')}><span>暂停</span></label>
          <label class="check-field"><input type="checkbox" class="hook-event" value="resume" ${hookChecked('resume')}><span>继续</span></label>
          <label class="check-field"><input type="checkbox" class="hook-event" value="stop" ${hookChecked('stop')}><span>停止</span></label>
          <label class="check-field"><input type="checkbox" class="hook-event" value="stall" ${hookChecked('stall')}><span>卡顿</span></label>
          <label class="check-field"><input type="checkbox" class="hook-event" value="health" ${hookChecked('health')}><span>健康</span></label>
          <label class="check-field"><input type="checkbox" class="hook-event" value="ingest" ${hookChecked('ingest')}><span>新片入库</span></label>
          <label class="check-field"><input type="checkbox" class="hook-event" value="scan_done" ${hookChecked('scan_done')}><span>扫描完成</span></label>
        </div>
        <div class="row" style="margin-top:10px">
          <details style="width:100%">
            <summary class="muted" style="cursor:pointer">高级：HMAC 签名密钥（可选）</summary>
            <input id="webhookSecret" type="password" placeholder="留空不改；配置后带 X-LiMe-Signature" autocomplete="new-password"
              value="${settings.WebhookSecretSet ? SECRET_MASK : ''}"
              style="max-width:380px;margin-top:8px">
          </details>
        </div>
        <div class="row" style="margin-top:10px">
          <button class="primary" data-action="save-settings">保存</button>
          <button data-action="webhook-test">发送测试</button>
        </div>
      </details>
      <details class="panel">
        <summary style="cursor:pointer"><h3 style="display:inline">入库 Webhook（入站）</h3>
          <span class="muted" style="margin-left:8px">${settings.WebhookToken ? '已有 token' : '未生成'}</span>
        </summary>
        <p class="muted" style="margin:10px 0 0">给 PanSave / mdc_ng 这类系统回调：
          <code>POST /api/webhook/ingest?token=…</code>，body 用
          <code>{"Updates":[{"Path":"…"}]}</code> 或 <code>{"paths":["…"]}</code>。</p>
        <div class="row" style="margin-top:10px">
          <input id="webhookToken" style="max-width:420px" value="${esc(settings.WebhookToken || '')}" placeholder="还没有生成 token">
          <button data-action="copy-webhook-token">复制</button>
          <button data-action="webhook-rotate">生成 / 重置</button>
        </div>
      </details>
      <div class="panel"><h3>消息预览</h3>
        <pre style="white-space:pre-wrap;line-height:1.7;margin:0">▶️ 开始播放
👤 Lime · 客厅电视 (Android TV)
📺 三体 S01E03 · 第 3 集
⏱ 12:34 / 45:30 (27%)
🕐 11-10 21:34</pre>
        <pre style="white-space:pre-wrap;line-height:1.7;margin:14px 0 0">✅ 入库通知：女神配对计划 (2025) S02 E11
🌟 主演：梁敏巧 / 叶蒨文 / 关嘉敏 / 罗毓仪 / 李芷晴 等
🆔 影号：TMDB-293060
📋 规则：115
☁️ 来源：115网盘
🧱 分类：综艺 / 华语综艺
🎞️ 版本：1080p WEB-DL SDR 25fps
🧾 文件：1个
💾 大小：1.26G
📺 平台：MyTVSuper
👥 组名：ADWeb
🧮 本季：S02 共10集
⏱️ 时间：2026-11-15 22:35:32</pre>
      </div>`;
    const modeEl = $('#ingestTGMode');
    if (modeEl) modeEl.addEventListener('change', toggleIngestCustom);
    toggleIngestCustom();
  }

  function toggleIngestCustom() {
    const mode = $('#ingestTGMode');
    const row = $('#ingestCustomRow');
    if (!mode || !row) return;
    row.style.display = mode.value === 'custom' ? 'flex' : 'none';
  }

  function scrapeTimeoutLabel(sec) {
    if (!sec) return '不限';
    if (sec % 3600 === 0) return `${sec / 3600} 小时`;
    if (sec % 60 === 0) return `${sec / 60} 分钟`;
    return `${sec} 秒`;
  }

  function tgEventsLabel(raw) {
    if (!raw || raw === 'all') return '全部事件';
    if (raw === 'none') return '未选择';
    const labels = { start: '开始', pause: '暂停', resume: '继续', stop: '停止', stall: '卡顿', health: '健康告警' };
    return raw.split(',').filter(Boolean).map((e) => labels[e] || esc(e)).join('、');
  }

  // ---------- 动作 ----------
  async function handleAction(action, el) {
    switch (action) {
      case 'open-item':
        location.hash = '#/item/' + encodeURIComponent(el.dataset.id);
        break;
      case 'back':
        history.length > 1 ? history.back() : (location.hash = '#/overview');
        break;
      case 'sys-tab':
        state.systemTab = el.dataset.tab || 'basic';
        applySystemTab();
        break;
      case 'collection-save-settings': {
        const enEl = $('#colEnabled');
        const autoEl = $('#colAuto');
        const groupEl = $('#colGroup');
        const body = {};
        if (enEl) body.CollectionsEnabled = enEl.checked;
        if (autoEl) body.CollectionsAutoEnabled = autoEl.checked;
        if (groupEl) body.CollectionsGroupInLibrary = groupEl.checked;
        await api('/web/api/settings', { method: 'PUT', body: JSON.stringify(body) });
        toast('合集开关已保存');
        await renderCollections();
        break;
      }
      case 'collection-filter':
        state.colSearch = (($('#colSearch') && $('#colSearch').value) || '').trim();
        state.colSource = ($('#colSource') && $('#colSource').value) || '';
        state.colLibrary = ($('#colLibrary') && $('#colLibrary').value) || '';
        state.colStart = 0;
        await renderCollections();
        scrollToCollectionsList();
        break;
      case 'collection-page':
        state.colStart = Math.max(0, parseInt(el.dataset.start || '0', 10) || 0);
        await renderCollections();
        scrollToCollectionsList();
        break;
      case 'collection-new':
        await openCollectionEditor('');
        break;
      case 'collection-edit':
        await openCollectionEditor(el.dataset.id);
        break;
      case 'collection-close':
        closeCollectionEditor();
        break;
      case 'collection-save':
        await saveCollectionEditor();
        break;
      case 'collection-movie-search':
        await searchCollectionMovies();
        break;
      case 'collection-add-movie':
        addCollectionMovie(el.dataset.id);
        break;
      case 'collection-remove-movie':
        removeCollectionMovie(el.dataset.id);
        break;
      case 'collection-toggle': {
        const hidden = el.dataset.hidden === '1';
        await api('/web/api/collections/' + encodeURIComponent(el.dataset.id), {
          method: 'PUT', body: JSON.stringify({ Hidden: hidden }),
        });
        toast(hidden ? '已隐藏合集' : '已显示合集');
        await renderCollections();
        break;
      }
      case 'collection-delete': {
        if (!confirm(`确定删除手动合集「${el.dataset.name || ''}」？合集内的电影不会被删除。`)) break;
        await api('/web/api/collections/' + encodeURIComponent(el.dataset.id), { method: 'DELETE' });
        toast('合集已删除');
        await renderCollections();
        break;
      }
      case 'attention-tab':
        state.attentionTab = el.dataset.tab || 'notmdb';
        paintAttention();
        ensureAttentionList(state.attentionTab).then(paintAttention);
        break;
      case 'attention-refresh':
        await renderAttention(true);
        break;
      case 'retry-one':
        await retryAttention([el.dataset.id]);
        break;
      case 'retry-selected': {
        const ids = Array.from(document.querySelectorAll('.attn-check:checked')).map((x) => x.value);
        await retryAttention(ids);
        break;
      }
      case 'art-backfill': {
        await api('/web/api/artwork/backfill', { method: 'POST' });
        toast('已开始补齐缺图，进度见概览「后台任务」');
        setTimeout(() => renderAttention(true), 3000);
        break;
      }
      case 'retry-all-failures': {
        await api('/web/api/scrape/retry-failed', { method: 'POST' });
        toast('已开始重试全部失败条目，进度见概览「后台任务」');
        setTimeout(() => renderAttention(true), 3000);
        break;
      }
      case 'test-same-entry': {
        const url = ($('#sameStreamEntries').value || '').trim();
        if (!url) throw new Error('先填 PanSave 反代地址');
        const r = await api('/web/api/same-stream/probe',
          { method: 'POST', body: JSON.stringify({ Url: url }) });
        if (r.Ok) {
          toast(`反代可达（HTTP ${r.Status}）`);
        } else {
          toast(`反代不可达：${r.Error || ('HTTP ' + r.Status)}`, true);
        }
        break;
      }
      case 'test-same-host': {
        let url = ($('#sameStreamProbeUrl') && $('#sameStreamProbeUrl').value || '').trim();
        if (!url) {
          const hosts = ($('#sameStreamHosts') && $('#sameStreamHosts').value || '').split(',')[0].trim();
          if (!hosts) throw new Error('先填公网测试地址或对外域名');
          url = 'https://' + hosts;
        }
        if (!/^https?:\/\//i.test(url)) url = 'https://' + url;
        const r = await api('/web/api/same-stream/probe-host',
          { method: 'POST', body: JSON.stringify({ Url: url }) });
        if (!r.Ok) {
          toast(`公网不可达：${r.Error || ('HTTP ' + r.Status)}`, true);
          break;
        }
        let msg = `公网可达（HTTP ${r.Status}，LiMe ${r.Version || ''}）`;
        msg += r.Proxied ? ' · 反代特征：有（通常是 PanSave）' : ' · 反代特征：无（可能是直连 LiMe）';
        if (r.HostMatches === false) msg += `\nLocalAddress 不一致：${r.LocalAddress}`;
        toast(msg.trim());
        break;
      }
      case 'save-settings': {
        // 同一套保存逻辑被多个页面复用，读不到的字段就跳过。
        const val = (sel) => {
          const el = $(sel);
          return el ? (el.value || '').trim() : undefined;
        };
        const body = {};
        // 系统页每个保存按钮带 data-save-group，只提交自己面板的播放类设置。
        // 否则在「并发」点保存会把「多人同播」一起带上，还会弹出无关的确认框。
        const saveGroup = (el && el.dataset && el.dataset.saveGroup) || '';
        const want = (g) => !saveGroup || saveGroup === g;
        const key = val('#tmdbKey');
        const proxy = val('#tmdbProxy');
        if (proxy !== undefined) body.Proxy = proxy;
        const scanDailyAt = val('#scanDailyAt');
        if (scanDailyAt !== undefined) body.ScanDailyAt = scanDailyAt;
        const scrapeDailyAt = val('#scrapeDailyAt');
        if (scrapeDailyAt !== undefined) body.ScrapeDailyAt = scrapeDailyAt;
        const colDailyAt = val('#colDailyAt');
        if (colDailyAt !== undefined) body.CollectionDailyAt = colDailyAt;
        const scrapeTimeoutEl = $('#scrapeTimeout');
        if (scrapeTimeoutEl) body.ScrapeTimeoutSeconds = parseInt(scrapeTimeoutEl.value || '21600', 10);
        const posterSizeEl = $('#posterSize');
        if (posterSizeEl) body.PosterSize = posterSizeEl.value;
        const backdropSizeEl = $('#backdropSize');
        if (backdropSizeEl) body.BackdropSize = backdropSizeEl.value;
        const episodeStillsEl = $('#episodeStills');
        if (episodeStillsEl) body.EpisodeStills = episodeStillsEl.value === '1';
        const stillSizeEl = $('#stillSize');
        if (stillSizeEl) body.StillSize = stillSizeEl.value;
        const stallAfterEl = $('#stallAfterMin');
        if (want('stall') && stallAfterEl) {
          body.StallAlertSeconds = Math.max(1, parseInt(stallAfterEl.value || '2', 10)) * 60;
          const cooldownEl = $('#stallCooldownMin');
          body.StallCooldownSeconds = Math.max(1, parseInt((cooldownEl && cooldownEl.value) || '10', 10)) * 60;
        }
        const realtimeEl = $('#realtimeMonitor');
        if (realtimeEl) body.RealtimeMonitor = realtimeEl.checked;
        const personMatchEl = $('#searchPersonMatch');
        if (personMatchEl) body.SearchPersonMatch = personMatchEl.value;
        const matchOrderEl = $('#searchMatchOrder');
        if (matchOrderEl) body.SearchMatchOrder = matchOrderEl.value;
        const actorOnlyEl = $('#searchPersonActorOnly');
        if (actorOnlyEl) body.SearchPersonActorOnly = actorOnlyEl.checked;
        const nextUpIncludeEl = $('#nextupIncludeResumable');
        if (nextUpIncludeEl) body.NextUpIncludeResumable = nextUpIncludeEl.checked;
        const nextUpLookbackEl = $('#nextupLookbackDays');
        if (nextUpLookbackEl) body.NextUpLookbackDays = parseInt(nextUpLookbackEl.value || '365', 10);
        const seriesViewEl = $('#seriesView');
        if (seriesViewEl) body.SeriesView = seriesViewEl.value;
        const colEnabledEl = $('#collectionsEnabled');
        if (want('collection') && colEnabledEl) {
          body.CollectionsEnabled = colEnabledEl.checked;
          const colAutoEl = $('#collectionsAutoEnabled');
          if (colAutoEl) body.CollectionsAutoEnabled = colAutoEl.checked;
          const colGroupEl = $('#collectionsGroupInLibrary');
          if (colGroupEl) body.CollectionsGroupInLibrary = colGroupEl.checked;
        }
        const resolveModeEl = $('#resolveMode');
        if (want('playback') && resolveModeEl) {
          body.ResolveMode = resolveModeEl.value;
          const directModeEl = $('#directMode');
          if (directModeEl) body.DirectMode = directModeEl.value;
          const authEl = $('#streamRequireAuth');
          if (authEl) body.StreamRequireAuth = authEl.checked;
        }
        const sameModeEl = $('#sameStreamMode');
        if (want('same') && sameModeEl) {
          const mode = sameModeEl.value;
          const entry = ($('#sameStreamEntries').value || '').trim();
          body.SameStreamMode = mode;
          body.SameStreamEntries = entry;
          body.SameStreamHosts = ($('#sameStreamHosts').value || '').trim();
          const sameProbeEl = $('#sameStreamProbeUrl');
          if (sameProbeEl) body.SameStreamProbeURL = (sameProbeEl.value || '').trim();

          // 填错不会报错、只会静默不复制，所以保存前拦一下。
          if (mode !== 'off') {
            if (!entry) {
              if (!confirm('没有填 PanSave 反代地址，保存后复制同播不会生效。\n\n第二台设备播放同一文件会因 115 并发限制返回 403。仍然保存？')) break;
            } else {
              // 只拦「同一台机器 + 同一端口」：填公网域名时端口撞上 443 是正常的。
              const m = entry.match(/^https?:\/\/([^/:]+)(?::(\d+))?/);
              const myPort = String(location.port || (location.protocol === 'https:' ? '443' : '80'));
              if (m) {
                const host = m[1].toLowerCase();
                const port = m[2] || (entry.startsWith('https') ? '443' : '80');
                const sameHost = host === location.hostname.toLowerCase() ||
                  host === '127.0.0.1' || host === 'localhost';
                if (sameHost && port === myPort) {
                  if (!confirm(`反代地址指向 ${host}:${port}，就是当前这台 LiMe 自己，不是 PanSave 的反代。\n\n继续保存会让复制同播静默失效。仍然保存？`)) break;
                }
              }
            }
          }
        }
        const probeWarmupEl = $('#probeWarmup');
        if (want('probe') && probeWarmupEl) {
          body.ProbeWarmup = probeWarmupEl.checked;
          body.ProbeScope = $('#probeScope').value;
          body.ProbeWindow = ($('#probeWindow').value || '').trim();
          body.ProbeMaxRun = ($('#probeMaxRun').value || '').trim();
          const ingestEl = $('#probeIngestMax');
          if (ingestEl) body.ProbeIngestMax = parseInt(ingestEl.value || '0', 10);
          const recentEl = $('#probeRecentDays');
          if (recentEl) body.ProbeRecentDays = parseInt(recentEl.value || '30', 10);
        }
        const upstreamConcEl = $('#upstreamConcurrency');
        if (want('concurrency') && upstreamConcEl) body.UpstreamConcurrency = parseInt(upstreamConcEl.value || '6', 10);
        const directConcEl = $('#directURLConcurrency');
        if (want('concurrency') && directConcEl) body.DirectURLConcurrency = parseInt(directConcEl.value || '4', 10);
        const bgConcEl = $('#backgroundConcurrency');
        if (want('concurrency') && bgConcEl) body.BackgroundConcurrency = parseInt(bgConcEl.value || '4', 10);
        const reserveEl = $('#playbackReserve');
        if (want('concurrency') && reserveEl) body.PlaybackReserve = parseInt(reserveEl.value || '2', 10);
        const segmentExtractEl = $('#segmentExtract');
        if (want('segment') && segmentExtractEl) {
          body.SegmentExtract = segmentExtractEl.checked;
          body.SegmentScope = $('#segmentScope').value;
          body.SegmentAutoAfter = ($('#segmentAutoAfter').value || '0').trim();
          const segmentConcEl = $('#segmentConcurrency');
          if (segmentConcEl) body.SegmentConcurrency = parseInt(segmentConcEl.value || '2', 10);
          const segmentLowEl = $('#segmentPreferLowBitrate');
          if (segmentLowEl) body.SegmentPreferLowBitrate = segmentLowEl.checked;
          const extEnabledEl = $('#segmentExternalEnabled');
          if (extEnabledEl) body.SegmentExternalEnabled = extEnabledEl.checked;
          const extDaysEl = $('#segmentExternalRefreshDays');
          if (extDaysEl) body.SegmentExternalRefreshDays = parseInt(extDaysEl.value || '30', 10);
          const extKeyEl = $('#segmentExternalKey');
          if (extKeyEl) {
            const extKey = (extKeyEl.value || '').trim();
            if (extKey && extKey !== SECRET_MASK) body.SegmentExternalKey = extKey;
          }
        }
        const backupAtEl = $('#backupDailyAt');
        if (backupAtEl) {
          body.BackupDailyAt = (backupAtEl.value || 'off').trim();
          body.BackupKeep = parseInt($('#backupKeep').value || '3', 10);
          const backupDirEl = $('#backupDir');
          if (backupDirEl) body.BackupDir = (backupDirEl.value || '').trim();
          const backupCompressEl = $('#backupCompress');
          if (backupCompressEl) body.BackupCompress = backupCompressEl.checked;
        }
        const tgEnabledEl = $('#tgEnabled');
        if (tgEnabledEl) {
          body.TGEnabled = tgEnabledEl.checked;
          body.TGChatID = ($('#tgChatId').value || '').trim();
          body.TGProxy = ($('#tgProxy').value || '').trim();
          const tgToken = ($('#tgToken').value || '').trim();
          if (tgToken && tgToken !== SECRET_MASK) body.TGBotToken = tgToken;
          const tgAllEvents = document.querySelectorAll('.tg-event');
          const events = Array.from(tgAllEvents).filter((el) => el.checked).map((el) => el.value);
          body.TGEvents = events.length === tgAllEvents.length ? 'all' : (events.length === 0 ? 'none' : events.join(','));
        }
        const ingestEnabledEl = $('#ingestTGEnabled');
        if (ingestEnabledEl) {
          body.IngestTGEnabled = ingestEnabledEl.checked;
          body.IngestTGMode = $('#ingestTGMode').value;
          const ingestToken = ($('#ingestTGToken').value || '').trim();
          if (ingestToken && ingestToken !== SECRET_MASK) body.IngestTGBotToken = ingestToken;
          body.IngestTGChatID = ($('#ingestTGChatId').value || '').trim();
          body.IngestTGProxy = ($('#ingestTGProxy').value || '').trim();
          body.IngestTGDelay = ($('#ingestTGDelay').value || '3m').trim();
          body.IngestTGMaxWait = ($('#ingestTGMaxWait').value || '30m').trim();
          body.IngestTGBulkLimit = parseInt($('#ingestTGBulkLimit').value || '200', 10);
        }
        const hookEnabledEl = $('#webhookEnabled');
        if (hookEnabledEl) {
          body.WebhookEnabled = hookEnabledEl.checked;
          body.WebhookURL = ($('#webhookUrl').value || '').trim();
          const hookSecret = ($('#webhookSecret').value || '').trim();
          if (hookSecret && hookSecret !== SECRET_MASK) body.WebhookSecret = hookSecret;
          const hookAllEvents = document.querySelectorAll('.hook-event');
          const hookEv = Array.from(hookAllEvents).filter((el) => el.checked).map((el) => el.value);
          body.WebhookEvents = hookEv.length === hookAllEvents.length ? 'all' : (hookEv.length === 0 ? 'none' : hookEv.join(','));
          const hookToken = ($('#webhookToken').value || '').trim();
          if (hookToken) body.WebhookToken = hookToken;
        }
        if (key) body.ApiKey = key;
        // 保存后 route() 会整页重绘；长页面（系统 → 播放）在底部点保存时
        // 不能把滚动位置弹回顶部，否则每改一项都要重新滚一遍。
        // 同时保留其他面板未保存的编辑（当前按钮所在面板以服务端结果为准）。
        const viewEl = $('#view');
        const keepScroll = viewEl ? viewEl.scrollTop : 0;
        const savedPanel = el && el.closest ? el.closest('.panel') : null;
        const formSnap = snapshotFormValues(viewEl, savedPanel);
        await api('/web/api/settings', { method: 'PUT', body: JSON.stringify(body) });
        toast('配置已保存');
        await route();
        restoreFormValues(formSnap);
        requestAnimationFrame(() => {
          const v = $('#view');
          if (v) v.scrollTop = keepScroll;
        });
        break;
      }
      case 'clear-segment-external-key': {
        if (!confirm('清空 TheIntroDB API Key？清空后按匿名额度查询。')) break;
        await api('/web/api/settings', { method: 'PUT', body: JSON.stringify({ ClearSegmentExternalKey: true }) });
        toast('已清空外部库 API Key');
        await route();
        break;
      }
      case 'clear-tmdb-keys': {
        if (!confirm('清空所有 TMDB API Key？')) break;
        await api('/web/api/settings', { method: 'PUT', body: JSON.stringify({ ClearKeys: true }) });
        toast('已清空 TMDB Key');
        await route();
        break;
      }
      case 'refresh-logs': {
        await renderLogs();
        break;
      }
      case 'save-segment-library': {
        const id = el.dataset.id;
        const box = Array.from(document.querySelectorAll('details.seg-lib')).find((x) => x.dataset.libId === id);
        if (!box) break;
        const get = (f) => box.querySelector(`[data-f="${f}"]`);
        const num = (f) => parseInt((get(f) && get(f).value) || '0', 10) || 0;
        const body = {
          Extract: get('Extract').value,
          IntroMode: get('IntroMode').value,
          IntroStartOffsetSec: num('IntroStartOffsetSec'),
          IntroEndOffsetSec: num('IntroEndOffsetSec'),
          IntroFixedStartSec: num('IntroFixedStartSec'),
          IntroFixedEndSec: num('IntroFixedEndSec'),
          OutroMode: get('OutroMode').value,
          OutroStartOffsetSec: num('OutroStartOffsetSec'),
          OutroEndOffsetSec: num('OutroEndOffsetSec'),
          OutroFixedSec: num('OutroFixedSec'),
        };
        try {
          await api(`/web/api/segments/libraries/${encodeURIComponent(id)}`, {
            method: 'PUT', body: JSON.stringify(body),
          });
          toast('本库片头片尾规则已保存');
          await route();
        } catch (e) {
          toast('保存失败：' + e.message, true);
        }
        break;
      }
      case 'reset-segment-library': {
        if (!confirm('恢复这个媒体库的默认片头片尾规则？不会删除已有片段。')) break;
        try {
          await api(`/web/api/segments/libraries/${encodeURIComponent(el.dataset.id)}`, { method: 'DELETE' });
          toast('已恢复默认规则');
          await route();
        } catch (e) {
          toast('恢复失败：' + e.message, true);
        }
        break;
      }
      case 'scan-segments': {
        const r = await api('/web/api/segments/scan?limit=50', { method: 'POST' });
        if (r.Queued > 0) toast(`已排队 ${r.Queued} 个条目，进度见概览「后台任务」`);
        else toast('当前范围没有待分析的条目');
        break;
      }
      case 'scan-fingerprints': {
        const r = await api('/web/api/segments/fingerprint/backfill?limit=10', { method: 'POST' });
        if (r.Started) toast('已开始分析一季缺失的片头片尾，完成后会自动继续下一季');
        else if (r.Running) toast('已有指纹分析在跑，稍后再试');
        else toast('当前范围没有待补的季');
        break;
      }
      case 'segment-search': {
        const q = (($('#segmentSearch') || {}).value || '').trim();
        const box = $('#segmentSearchResults');
        if (!q) { toast('先输入剧名关键词'); break; }
        if (box) box.textContent = '搜索中…';
        const r = await api('/web/api/segments/series?q=' + encodeURIComponent(q) + '&limit=30');
        const list = r.Series || [];
        if (!box) break;
        if (list.length === 0) {
          box.innerHTML = '<span class="muted">没有匹配的剧集</span>';
          break;
        }
        box.innerHTML = list.map((s) => {
          const pending = s.PendingSeasons || 0;
          const badge = pending > 0
            ? `<span class="badge ok">${pending} 季待提取</span>`
            : '<span class="badge" title="已有片头片尾，或可播放集数不足 2 集">无需提取</span>';
          const hint = pending > 0 ? '' : ' title="已有片头片尾，或可播放集数不足 2 集"';
          return `<label class="seg-hit${pending > 0 ? '' : ' disabled'}"${hint}>
            <input type="checkbox" class="seg-series" value="${esc(s.Id)}" ${pending > 0 ? '' : 'disabled'}>
            <span class="seg-hit-name">${esc(s.Name)}${s.Year ? ' (' + s.Year + ')' : ''}</span>
            <span class="seg-hit-meta">${s.Seasons || 0} 季 / ${s.Episodes || 0} 集</span>
            ${badge}
          </label>`;
        }).join('');
        break;
      }
      case 'segment-add': {
        const ids = Array.from(document.querySelectorAll('.seg-series:checked')).map((el) => el.value);
        if (ids.length === 0) { toast('先勾选要提取的剧集'); break; }
        const r = await api('/web/api/segments/targets', {
          method: 'POST',
          body: JSON.stringify({ SeriesIds: ids }),
        });
        if (!r.Added) {
          const skipped = r.Skipped || 0;
          toast(`没有可提取的季：${skipped ? skipped + ' 部剧' : '所选剧集'}已有片头片尾或可播放集数不足 2 集`);
        } else if (r.Enabled) {
          toast(`已加入 ${r.Added} 季（${r.Series} 部剧），后台会按顺序分析`);
        } else {
          toast(`已加入 ${r.Added} 季（${r.Series} 部剧），需先勾选「启用提取」才会开始`);
        }
        await refreshSegmentTargets().catch(() => {});
        break;
      }
      case 'enable-debug-logs': {
        await api('/web/api/logs/debug', { method: 'POST', body: JSON.stringify({ Minutes: 30 }) });
        toast('诊断日志已开启，30 分钟后自动恢复');
        await renderLogs();
        break;
      }
      case 'disable-debug-logs': {
        await api('/web/api/logs/debug', { method: 'DELETE' });
        toast('诊断日志已关闭');
        await renderLogs();
        break;
      }
      case 'export-logs': {
        const res = await fetch('/web/api/logs/export', {
          headers: state.token ? { 'X-Emby-Token': state.token } : {},
        });
        if (!res.ok) { toast('导出失败：HTTP ' + res.status); break; }
        const blob = await res.blob();
        const a = document.createElement('a');
        a.href = URL.createObjectURL(blob);
        a.download = 'lime-diagnostics-' + new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-') + '.zip';
        document.body.appendChild(a);
        a.click();
        a.remove();
        setTimeout(() => URL.revokeObjectURL(a.href), 5000);
        break;
      }
      case 'tg-test': {
        try {
          await api('/web/api/notify/test', { method: 'POST' });
          toast('测试消息已发送，去 Telegram 看看');
        } catch (e) {
          toast('发送失败：' + (e.message || e));
        }
        break;
      }
      case 'ingest-tg-test': {
        try {
          await api('/web/api/notify/ingest-test', { method: 'POST' });
          toast('入库通知测试消息已发送，去 Telegram 看看');
        } catch (e) {
          toast('发送失败：' + (e.message || e));
        }
        break;
      }
      case 'webhook-test': {
        try {
          const res = await api('/web/api/notify/webhook-test', { method: 'POST' });
          const status = res && res.Status ? `HTTP ${res.Status}` : '';
          const body = res && res.Body ? String(res.Body).slice(0, 240) : '';
          if (res && res.OK === false) {
            toast('发送失败：' + (res.Error || body || '接收方未接受事件'));
          } else {
            toast(`接收方返回 ${status || '成功'}${body ? '：' + body : ''}`);
          }
        } catch (e) {
          toast('发送失败：' + (e.message || e));
        }
        break;
      }
      case 'webhook-rotate': {
        if (!confirm('重新生成入库 token？旧 token 会立即失效。')) break;
        const res = await api('/web/api/webhook/rotate', { method: 'POST' });
        const input = $('#webhookToken');
        if (input && res) input.value = res.Token || '';
        toast('新的入库 token 已生成');
        break;
      }
      case 'copy-webhook-token': {
        const input = $('#webhookToken');
        if (input && input.value) await copyText(input.value);
        break;
      }
      case 'copy-user-id':
        await copyText(el.dataset.id, '用户 ID 已复制');
        break;
      case 'refresh-backdrops': {
        const sizeEl = $('#backdropSize');
        const size = sizeEl ? sizeEl.value : 'original';
        if (!confirm(`按 ${size} 重新下载约 2.1 万张背景图，预计多占 15GB，期间会持续请求 TMDB。确定开始？`)) break;
        // 下拉框改了但没点保存时，以这次选择为准一起存下去。
        if (sizeEl) {
          await api('/web/api/settings', { method: 'PUT', body: JSON.stringify({ BackdropSize: size }) });
        }
        await api('/web/api/images/backdrops', { method: 'POST' });
        toast(`已开始按 ${size} 回填背景图，稍后刷新本页查看进度`);
        setTimeout(route, 1500);
        break;
      }
      case 'refresh-posters': {
        const sizeEl = $('#posterSize');
        const size = sizeEl ? sizeEl.value : 'w780';
        if (!confirm(`按 ${size} 重新下载约 2.2 万张电影/剧集海报，确定开始？`)) break;
        // 下拉框改了但没点保存时，以这次选择为准一起存下去。
        if (sizeEl) {
          await api('/web/api/settings', { method: 'PUT', body: JSON.stringify({ PosterSize: size }) });
        }
        await api('/web/api/images/posters', { method: 'POST' });
        toast('已开始回填海报，稍后刷新本页查看进度');
        setTimeout(route, 1500);
        break;
      }
      case 'refresh-stills': {
        const sizeEl = $('#stillSize');
        const size = sizeEl ? sizeEl.value : 'w185';
        if (!confirm(`按 ${size} 重新下载单集剧照，旧尺寸文件会被删除，确定开始？`)) break;
        await api('/web/api/settings', {
          method: 'PUT',
          body: JSON.stringify({ StillSize: size, EpisodeStills: true }),
        });
        await api('/web/api/images/stills', { method: 'POST' });
        toast('已开始回填单集剧照，稍后刷新本页查看进度');
        setTimeout(route, 1500);
        break;
      }
      case 'cleanup-stills': {
        if (!confirm('删除已下载的单集剧照文件，并把单集封面改回剧集海报？此操作不可撤销。')) break;
        const res = await api('/web/api/images/stills', { method: 'DELETE' });
        toast(`已清理 ${res.Removed || 0} 个剧照文件`);
        await route();
        break;
      }
      case 'refresh-storage':
        await loadStoragePanel(true);
        break;
      case 'cleanup-storage': {
        if (!confirm('删除没有任何条目引用的图片文件，并清理缩放缓存？')) break;
        const res = await api('/web/api/storage', { method: 'POST' });
        toast(`已删除 ${res.RemovedFiles || 0} 张图片、${res.CacheFiles || 0} 个缓存文件`);
        await loadStoragePanel(true);
        break;
      }
      case 'download-failures': {
        const res = await fetch('/web/api/scrape/failures?format=csv', {
          headers: state.token ? { 'X-Emby-Token': state.token } : {},
        });
        if (!res.ok) { toast('下载失败：HTTP ' + res.status); break; }
        const blob = await res.blob();
        const a = document.createElement('a');
        a.href = URL.createObjectURL(blob);
        a.download = 'scrape-failures-' + new Date().toISOString().slice(0, 10) + '.csv';
        document.body.appendChild(a);
        a.click();
        a.remove();
        setTimeout(() => URL.revokeObjectURL(a.href), 5000);
        break;
      }
      case 'backup-now': {
        const r = await api('/web/api/backup', { method: 'POST' });
        if (r && r.Queued) {
          toast(r.AlreadyQueued ? '已有备份在排队等待执行' : '有后台任务正在运行，备份已排队等待执行');
          break;
        }
        toast(`备份完成：${r.File}（${r.MB} MB）→ ${r.Dir || ''}`);
        break;
      }
      case 'task-ctrl': {
        const key = el.dataset.key;
        const ctrl = el.dataset.ctrl;
        const labels = {
          start: '开始', run: '执行', stop: '停止', disable: '关闭',
          pause: '暂停', resume: '继续', enable: '开启',
        };
        if (ctrl === 'stop' || ctrl === 'disable') {
          const names = {
            scan: '扫描', scrape: '刮削', backup: '定时备份', covers: '定时封面预生成',
            artwork: '缺图回填', retry: '刮削重试', backdrop: '背景图回填',
            poster: '海报回填', still: '剧照回填', realtime: '实时监控',
            segment: '片头片尾分析', collection: '合集回填',
          };
          if (!confirm(`确定${labels[ctrl]}${names[key] || '该任务'}？`)) break;
        }
        if (ctrl === 'probe-full-now' &&
            !confirm('立即全量探测会马上占用后台并发处理所有未探测片源，可能持续较长时间。确定现在开始？')) break;
        if (ctrl === 'probe-full-start' &&
            !confirm('登记夜间全量探测？会在夜间时间窗内处理所有未探测片源。')) break;
        await api('/web/api/tasks/action', {
          method: 'POST', body: JSON.stringify({ Key: key, Action: ctrl }),
        });
        const done = {
          'probe-full-now': '立即全量探测已开始',
          'probe-full-start': '已登记夜间全量探测，将在时间窗内开始',
          'probe-full-cancel': '已取消全量探测',
        };
        toast(done[ctrl] || `已${labels[ctrl] || '执行'}`);
        setTimeout(route, key === 'scan' || key === 'scrape' ? 800 : 0);
        break;
      }
      case 'scan': {
        const r = await api('/web/api/scan', { method: 'POST' });
        toast('扫描已开始');
        if (state.stats) state.stats.Scan = r.Scan || state.stats.Scan;
        setTimeout(route, 800);
        break;
      }
      case 'scrape-avatars': {
        await api('/web/api/scrape?mode=avatars', { method: 'POST' });
        toast('已开始补演员头像');
        await route();
        break;
      }
      case 'scrape': {
        await api('/web/api/scrape', { method: 'POST' });
        toast('刮削已开始');
        setTimeout(route, 800);
        break;
      }
      case 'set-type':
        state.list.type = el.dataset.type;
        document.querySelectorAll('.tabs button').forEach((b) =>
          b.classList.toggle('active', b.dataset.type === el.dataset.type));
        state.list.items = [];
        state.list.total = 0;
        await fetchPage(true);
        break;
      case 'more':
        await fetchPage(false);
        break;
      case 'toggle-played': {
        const id = el.dataset.id;
        const on = el.dataset.played === '1';
        await api(`/Users/${encodeURIComponent(state.user.Id)}/PlayedItems/${encodeURIComponent(id)}`,
          { method: on ? 'DELETE' : 'POST' });
        toast(on ? '已标记为未看' : '已标记为已看');
        await route();
        break;
      }
      case 'toggle-fav': {
        const id = el.dataset.id;
        const on = el.dataset.fav === '1';
        await api(`/Users/${encodeURIComponent(state.user.Id)}/FavoriteItems/${encodeURIComponent(id)}`,
          { method: on ? 'DELETE' : 'POST' });
        toast(on ? '已取消收藏' : '已收藏');
        await route();
        break;
      }
      case 'save-cover-style': {
        await api('/web/api/library-covers', {
          method: 'POST',
          body: JSON.stringify({ Style: $('#coverStyle').value }),
        });
        toast('库封面样式已保存');
        await renderLibraries();
        break;
      }
      case 'save-cover-text': {
        await api('/web/api/library-covers', {
          method: 'POST',
          body: JSON.stringify({ Text: $('#coverText').checked }),
        });
        toast('封面文字设置已保存，后台重新生成中');
        await renderLibraries();
        break;
      }
      case 'use-auto-covers': {
        if (!confirm('停用全部自定义封面？\n封面文件会改名成 *.bak 备份（不会删除），之后显示自动生成的封面。')) break;
        const r = await api('/web/api/library-covers', {
          method: 'POST',
          body: JSON.stringify({ UseAuto: true }),
        });
        toast(`已停用 ${(r && r.BackedUp) || 0} 个自定义封面，文件已备份为 *.bak`);
        await renderLibraries();
        break;
      }
      case 'save-lib': {
        const name = ($('#libName').value || '').trim();
        const kind = $('#libKind').value;
        const paths = (state.libPaths || []).slice();
        if (!name) throw new Error('库名称不能为空');
        if (!paths.length) throw new Error('请先添加至少一个文件夹');
        if (state.libEdit) {
          const oldPaths = (state.libEdit.Paths && state.libEdit.Paths.length
            ? state.libEdit.Paths : [state.libEdit.Path]).filter(Boolean);
          const removed = oldPaths.filter((p) => !paths.includes(p));
          if (removed.length && !confirm(
            `移除 ${removed.length} 个文件夹后，扫描时会删除这些目录下的条目和播放记录（收藏也会一起删除）。继续保存？`)) {
            break;
          }
          const res = await api(`/web/api/libraries/${encodeURIComponent(state.libEdit.ID)}`,
            { method: 'PUT', body: JSON.stringify({ Name: name, Paths: paths, Kind: kind }) });
          if (res && res.ScanStarted) {
            toast(removed.length
              ? '已保存，正在扫描；移除目录的条目会在扫描完成后清理'
              : '已保存，正在扫描新增的文件夹');
          } else if (removed.length) {
            toast('已保存；扫描进行中，移除目录的条目将在下次全量扫描后清理');
          } else {
            toast('已保存');
          }
        } else {
          const lib = await api('/web/api/libraries',
            { method: 'POST', body: JSON.stringify({ Name: name, Paths: paths, Kind: kind }) });
          await api(`/web/api/libraries/${encodeURIComponent(lib.ID)}/scan`, { method: 'POST' });
          toast('媒体库已创建，开始扫描');
        }
        state.libEdit = null;
        state.libPaths = null;
        state.libDraft = null;
        await ensureStats(true);
        await route();
        break;
      }
      case 'open-dir-picker':
        await openDirPicker();
        break;
      case 'add-lib-root': {
        const p = $('#libRootPick') ? $('#libRootPick').value : '';
        if (!p) break;
        if (!state.libPaths) state.libPaths = [];
        if (!state.libPaths.includes(p)) state.libPaths.push(p);
        renderLibPathList();
        toast('已添加：' + p);
        break;
      }
      case 'remove-lib-path':
        state.libPaths = (state.libPaths || []).filter((_, i) => i !== Number(el.dataset.idx));
        renderLibPathList();
        break;
      case 'edit-lib': {
        const lib = (state.libCache || []).find((l) => l.ID === el.dataset.id);
        if (!lib) break;
        state.libEdit = lib;
        state.libDraft = null;
        state.libPaths = (lib.Paths && lib.Paths.length ? lib.Paths : [lib.Path]).filter(Boolean).slice();
        await renderLibraries();
        focusLibForm();
        break;
      }
      case 'cancel-lib':
        state.libEdit = null;
        state.libDraft = null;
        state.libPaths = null;
        await renderLibraries();
        break;
      case 'scan-lib':
        await api(`/web/api/libraries/${encodeURIComponent(el.dataset.id)}/scan`, { method: 'POST' });
        toast(`开始扫描：${el.dataset.name}`);
        setTimeout(route, 800);
        break;
      case 'delete-lib': {
        if (!confirm(`删除媒体库“${el.dataset.name}”？库内条目和播放记录会一起删除，不可恢复。`)) break;
        await api(`/web/api/libraries/${encodeURIComponent(el.dataset.id)}`, { method: 'DELETE' });
        toast('媒体库已删除');
        state.libEdit = null;
        await ensureStats(true);
        await route();
        break;
      }
      case 'create-user': {
        const name = ($('#newUserName').value || '').trim();
        const pw = $('#newUserPass').value || '';
        if (!name) throw new Error('用户名不能为空');
        if (!pw) throw new Error('密码不能为空；如需无密码请先建号再在详情里开启');
        await api('/Users/New', { method: 'POST', body: JSON.stringify({ Name: name, Password: pw }) });
        toast('用户已创建');
        await route();
        break;
      }
      case 'rename-user': {
        const name = prompt('新用户名：', el.dataset.name);
        if (name === null) break;
        const trimmed = name.trim();
        if (!trimmed) throw new Error('用户名不能为空');
        await api(`/Users/${encodeURIComponent(el.dataset.id)}`,
          { method: 'POST', body: JSON.stringify({ Name: trimmed }) });
        if (userDetail) closeUserDetail();
        toast('用户名已修改');
        await route();
        break;
      }
      case 'reset-pw':
        openPwModal(el.dataset.id, el.dataset.name, el.dataset.id === state.user.Id);
        break;
      case 'save-passwordless': {
        if (!userDetail) break;
        const u = cachedUser(userDetail.id);
        if (!u) throw new Error('用户信息已过期，请刷新页面');
        const want = $('#ctlPasswordless').checked;
        if (want === !!u.Passwordless) {
          toast('登录方式没有变化');
          break;
        }
        if (want) {
          if (!confirm(`开启后「${u.Name}」无需密码即可登录，但只允许 IPv4 局域网来源。\n\n确认开启？`)) {
            $('#ctlPasswordless').checked = false;
            break;
          }
          await api(`/web/api/users/${encodeURIComponent(u.Id)}/passwordless`, {
            method: 'POST',
            body: JSON.stringify({ Enabled: true }),
          });
          closeUserDetail();
          toast('已开启无密码登录（仅 IPv4 局域网）');
          await route();
        } else {
          openPwModal(u.Id, u.Name, false, 'passwordless-off');
        }
        break;
      }
      case 'user-detail':
        await openUserDetail(el.dataset.id);
        break;
      case 'user-ctl':
        await openUserDetail(el.dataset.id, 'policy');
        break;
      case 'user-libs':
        await openUserDetail(el.dataset.id, 'libraries');
        break;
      case 'user-devices':
        await openUserDetail(el.dataset.id, 'devices');
        break;
      case 'user-logins':
        await openUserDetail(el.dataset.id, 'logins');
        break;
      case 'save-user-policy':
        await saveUserPolicy();
        break;
      case 'save-source-pref-global':
        await saveSourcePreference('global', '');
        break;
      case 'save-source-pref-user':
        if (!userDetail) throw new Error('用户信息已过期，请重新打开');
        await saveSourcePreference('user', userDetail.id);
        break;
      case 'save-source-name-format':
        await saveSourceNameFormat();
        break;
      case 'delete-item': {
        const type = el.dataset.type || '';
        const scope = type === 'Series'
          ? '整部剧的所有季和单集'
          : type === 'Season'
            ? '整季的所有单集'
            : '该条目';
        if (!confirm(`确定从 LiMe 删除「${el.dataset.name}」？\n将删除${scope}。\n\n只删除 LiMe 条目，不会删除 STRM/网盘文件；下次扫描会重新识别入库。`)) break;
        await api('/web/api/items/' + encodeURIComponent(el.dataset.id), { method: 'DELETE' });
        toast('已从 LiMe 删除');
        if (history.length > 1) history.back();
        else location.hash = '#/libraries';
        break;
      }
      case 'cover-search':
        state.coverQuery = (($('#coverSearch') && $('#coverSearch').value) || '').trim();
        await renderCovers();
        break;
      case 'cover-manage':
        await openCoverModal(el.dataset.id, el.dataset.name || '');
        break;
      case 'save-user-libs':
        await saveUserLibraries();
        break;
      case 'stop-session': {
        if (!confirm(`停止播放「${el.dataset.name}」？`)) break;
        await api(`/web/api/sessions/${encodeURIComponent(el.dataset.id)}`, { method: 'DELETE' });
        state.sessions = (state.sessions || []).filter((s) => s.Id !== el.dataset.id);
        updatePresenceCells();
        toast('已停止该会话');
        if (userDetail) await paintUserTab(userDetail.tab);
        else await route();
        break;
      }
      case 'kick-device': {
        const active = el.dataset.active !== '0';
        const tip = active
          ? '确定让这台设备下线？该设备需要重新登录。'
          : '确定移除这条已失效的设备记录？';
        if (!confirm(tip)) break;
        await api(`/web/api/users/${encodeURIComponent(el.dataset.user)}/devices/${encodeURIComponent(el.dataset.device)}`,
          { method: 'DELETE' });
        state.sessions = await api('/web/api/sessions').catch(() => state.sessions);
        updatePresenceCells();
        toast(active ? '设备已下线' : '设备记录已移除');
        if (userDetail) await paintUserTab('devices');
        else await route();
        break;
      }
      case 'save-ac': {
        const cfg = readAccessForm();
        const preview = await api('/web/api/access-control',
          { method: 'PUT', body: JSON.stringify(Object.assign({}, cfg, { DryRun: true })) });
        if (!preview.ClientAllow &&
          !confirm(`保存后当前 IP（${preview.ClientIP}）会被拒绝：${preview.ClientReason}\n\n仍然保存？`)) {
          break;
        }
        const saved = await api('/web/api/access-control',
          { method: 'PUT', body: JSON.stringify(cfg) });
        renderVerdict(saved);
        const stateEl = document.querySelector('.ac-state');
        if (stateEl) stateEl.textContent = accessSummary(saved.Config || {});
        toast('访问规则已保存');
        break;
      }
      case 'allow-my-ip': {
        const ip = ($('#acClientIP') || {}).textContent || '';
        if (!ip || ip === '—') throw new Error('拿不到当前 IP');
        const box = $('#acIPAllow');
        const list = box.value.split(/[\n,]/).map((s) => s.trim()).filter(Boolean);
        if (!list.includes(ip)) list.push(ip);
        box.value = list.join('\n');
        toast('已写入白名单，记得点保存');
        break;
      }
      case 'download-geoip': {
        await api('/web/api/access-control/geoip', { method: 'POST' });
        toast('已开始下载地理库，完成后会自动刷新');
        pollGeoDownload();
        break;
      }
      case 'toggle-disabled': {
        const wasDisabled = el.dataset.disabled === '1';
        if (!wasDisabled && !confirm('禁用该用户？禁用后无法登录和播放，可随时重新启用。')) break;
        await api(`/Users/${encodeURIComponent(el.dataset.id)}/Policy`,
          { method: 'POST', body: JSON.stringify({ IsDisabled: !wasDisabled }) });
        closeUserDetail();
        toast(wasDisabled ? '已启用' : '已禁用');
        await route();
        break;
      }
      case 'delete-user': {
        if (!confirm(`确定删除用户「${el.dataset.name}」？该用户的设备登录、播放进度和媒体库权限会一并删除。`)) break;
        await api(`/Users/${encodeURIComponent(el.dataset.id)}`, { method: 'DELETE' });
        closeUserDetail();
        toast('用户已删除');
        await route();
        break;
      }
      case 'create-key': {
        const app = (($('#keyApp') || {}).value || '').trim();
        if (!app) throw new Error('请填写用途名称');
        if (app.length > 60) throw new Error('用途名称不能超过 60 个字符');
        const owner = (($('#keyUser') || {}).value || '').trim();
        if (!owner) throw new Error('请选择归属用户');
        const days = Number((($('#keyExpire') || {}).value || '0'));
        if ((state.apiKeys || []).some((k) => k.AppName === app && k.UserId === owner) &&
          !confirm(`已存在同名 Key「${app}」，仍要创建？`)) break;

        const old = el.textContent;
        el.disabled = true;
        el.textContent = '生成中…';
        try {
          const created = await api('/web/api/api-keys', {
            method: 'POST',
            body: JSON.stringify({ AppName: app, UserId: owner, ExpiresInDays: days }),
          });
          state.newKey = created;
          await copyText(created.Token, 'API Key 已生成，Token 已复制');
          await route();
        } finally {
          if (document.body.contains(el)) {
            el.disabled = false;
            el.textContent = old;
          }
        }
        break;
      }
      case 'test-key': {
        const key = el.dataset.key;
        const old = el.textContent;
        el.disabled = true;
        el.textContent = '测试中…';
        try {
          const res = await fetch('/Users/Me', { headers: { 'X-Emby-Token': key } });
          if (!res.ok) {
            throw new Error(res.status === 401
              ? 'Key 无效、已过期或归属用户已禁用'
              : `测试失败（${res.status}）`);
          }
          const me = await res.json();
          const isAdmin = !!(me.Policy && me.Policy.IsAdministrator);
          let extra = '';
          try {
            const vr = await fetch(`/Users/${encodeURIComponent(me.Id)}/Views`, {
              headers: { 'X-Emby-Token': key },
            });
            if (vr.ok) {
              const vd = await vr.json();
              extra = ` · 可见 ${(vd.Items || []).length} 个媒体库`;
            }
          } catch (e) {
            // 媒体库数量只是附加信息，取不到不影响 Key 有效性判断。
          }
          toast(`Key 有效：${me.Name}（${isAdmin ? '管理员' : '普通用户'}）${extra}`);
        } finally {
          if (document.body.contains(el)) {
            el.disabled = false;
            el.textContent = old;
          }
        }
        break;
      }
      case 'rotate-key': {
        if (!confirm('轮换会立即生成新 Token 并删除旧 Key，使用旧 Key 的客户端会掉线。确定？')) break;
        const oldKey = el.dataset.key;
        let days = 0;
        if (el.dataset.expires) {
          const t = new Date(el.dataset.expires).getTime();
          if (Number.isFinite(t)) days = Math.max(1, Math.ceil((t - Date.now()) / 86400000));
        }
        const old = el.textContent;
        el.disabled = true;
        el.textContent = '轮换中…';
        try {
          const created = await api('/web/api/api-keys', {
            method: 'POST',
            body: JSON.stringify({
              AppName: el.dataset.app || 'API Key',
              UserId: el.dataset.user || '',
              ExpiresInDays: days,
            }),
          });
          state.newKey = created;
          let delErr = null;
          try {
            await api('/Auth/Keys/' + encodeURIComponent(oldKey), { method: 'DELETE' });
          } catch (e) {
            delErr = e;
          }
          await copyText(created.Token, '新 Token 已复制');
          await route();
          if (delErr) throw new Error('新 Key 已生成，但旧 Key 删除失败：' + delErr.message);
        } finally {
          if (document.body.contains(el)) {
            el.disabled = false;
            el.textContent = old;
          }
        }
        break;
      }
      case 'delete-key': {
        if (!confirm('删除这个 API Key？使用它的客户端/脚本会立即失去访问权限，且无法恢复。')) break;
        const old = el.textContent;
        el.disabled = true;
        el.textContent = '删除中…';
        try {
          await api('/Auth/Keys/' + encodeURIComponent(el.dataset.key), { method: 'DELETE' });
          toast('API Key 已删除');
          await route();
        } finally {
          if (document.body.contains(el)) {
            el.disabled = false;
            el.textContent = old;
          }
        }
        break;
      }
      case 'delete-history': {
        await api('/web/api/playback-history/' + encodeURIComponent(el.dataset.id), { method: 'DELETE' });
        toast('记录已删除');
        await route();
        break;
      }
      case 'clear-history': {
        if (!confirm('清空全部播放记录？只删除记录，不影响观看进度和已看状态。')) break;
        await api('/web/api/playback-history?all=1&confirm=1', { method: 'DELETE' });
        toast('播放记录已清空');
        await route();
        break;
      }
      case 'copy-key':
        await copyText(el.dataset.key, 'Token 已复制');
        break;
      case 'copy':
        await copyText(el.dataset.path, '直链已复制');
        break;
      case 'download':
        await downloadSource(el);
        break;
      case 'play-local':
        await playWithLocalPlayer(el.dataset.item, el.dataset.source);
        break;
      case 'playlist':
        await downloadPlaylist(el.dataset.item, el.dataset.source);
        break;
      case 'play':
        showPlayer(el.dataset.path, el.dataset.container);
        break;
    }
  }

  // ---------- 用户详情（权限 / 媒体库 / 设备 / 登录记录） ----------
  let userDetail = null;

  // 权限预设，点一下把常用组合填进表单，仍可手动改。
  const USER_TEMPLATES = {
    kid: { sessions: 1, download: false, playback: true, win: { start: '18:00', end: '22:00', days: [] } },
    family: { sessions: 2, download: true, playback: true, win: null },
    guest: { sessions: 1, download: false, playback: true, win: null },
  };

  function applyTemplate(key) {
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

  function cachedUser(id) {
    return (state.userCache || []).find((x) => x.Id === id);
  }

  async function openUserDetail(id, tab = 'policy') {
    const u = cachedUser(id);
    if (!u) throw new Error('用户信息已过期，请刷新页面');
    userDetail = { id, tab };
    $('#userModalTitle').textContent = u.Name;
    $('#userModalSub').textContent = `${u.Id} · ${u.IsAdmin ? '管理员' : '普通用户'}`;
    $('#userTabs').classList.toggle('hidden', !isAdmin());
    $('#userModal').classList.remove('hidden');
    await paintUserTab(isAdmin() ? tab : 'policy');
  }

  function closeUserDetail() {
    userDetail = null;
    $('#userModal').classList.add('hidden');
  }

  async function paintUserTab(tab) {
    if (!userDetail) return;
    const id = userDetail.id;
    userDetail.tab = tab;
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
        if (!userDetail || userDetail.id !== id || userDetail.tab !== tab) return;
        body.innerHTML = userPlaybackTabHTML(u, data);
      } else if (tab === 'libraries') {
        const data = await api(`/web/api/users/${encodeURIComponent(id)}/libraries`);
        if (!userDetail || userDetail.id !== id || userDetail.tab !== tab) return;
        body.innerHTML = userLibrariesTabHTML(data);
      } else if (tab === 'devices') {
        const [data, sessions] = await Promise.all([
          api(`/web/api/users/${encodeURIComponent(id)}/devices`),
          api('/web/api/sessions').catch(() => state.sessions || []),
        ]);
        state.sessions = sessions || [];
        if (!userDetail || userDetail.id !== id || userDetail.tab !== tab) return;
        body.innerHTML = userDevicesTabHTML(u, data.Devices || []);
      } else if (tab === 'logins') {
        const list = await api(`/web/api/login-log?userId=${encodeURIComponent(id)}&limit=100`);
        if (!userDetail || userDetail.id !== id || userDetail.tab !== tab) return;
        body.innerHTML = userLoginsTabHTML(list || []);
      }
    } catch (e) {
      if (!userDetail || userDetail.id !== id || userDetail.tab !== tab) return;
      body.innerHTML = `<p class="err">加载失败：${esc(e.message)}</p>`;
    }
  }

  function userPolicyTabHTML(u) {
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

  async function saveUserPolicy() {
    if (!userDetail) return;
    const u = cachedUser(userDetail.id);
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

  function userPlaybackTabHTML(u, data) {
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

  function userLibrariesTabHTML(data) {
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

  async function saveUserLibraries() {
    if (!userDetail) return;
    const mode = (document.querySelector('input[name="userLibMode"]:checked') || {}).value || 'all';
    let ids = [];
    if (mode === 'some') {
      ids = Array.from(document.querySelectorAll('#userLibList input[type=checkbox]'))
        .filter((b) => b.checked && !b.disabled)
        .map((b) => b.value);
      if (!ids.length) throw new Error('至少选择一个媒体库，或改选「全部媒体库」');
    }
    await api(`/web/api/users/${encodeURIComponent(userDetail.id)}/libraries`, {
      method: 'PUT',
      body: JSON.stringify({ LibraryIds: ids }),
    });
    toast('媒体库权限已保存');
    closeUserDetail();
    await route();
  }

  function userDevicesTabHTML(u, devices) {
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

  function userLoginsTabHTML(list) {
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

  // ---------- 地理库下载轮询 ----------
  async function pollGeoDownload() {
    for (let i = 0; i < 240; i++) {
      await new Promise((r) => setTimeout(r, 5000));
      if (!location.hash.startsWith('#/users')) return;
      let st;
      try {
        st = await api('/web/api/access-control');
      } catch (e) {
        return;
      }
      if (!st.Download || !st.Download.Running) {
        toast(st.GeoReady ? '地理库已就绪' : '地理库下载失败，请查看日志');
        await route();
        return;
      }
    }
  }

  // ---------- 密码弹窗 ----------
  let pwTarget = null;

  function openPwModal(id, name, self, mode = 'password') {
    pwTarget = { id, name, self, mode };
    $('#pwTitle').textContent = mode === 'passwordless-off'
      ? `关闭「${name}」的无密码登录并设置新密码`
      : (self ? '修改我的密码' : `重置「${name}」的密码`);
    $('#pwCurrent').classList.toggle('hidden', !self);
    $('#pwCurrent').value = '';
    $('#pwNew').value = '';
    $('#pwConfirm').value = '';
    $('#pwErr').classList.add('hidden');
    $('#pwModal').classList.remove('hidden');
    (self ? $('#pwCurrent') : $('#pwNew')).focus();
  }

  function closePwModal() {
    pwTarget = null;
    $('#pwModal').classList.add('hidden');
  }

  async function submitPwModal(ev) {
    ev.preventDefault();
    if (!pwTarget) return;
    const err = $('#pwErr');
    err.classList.add('hidden');

    const current = $('#pwCurrent').value;
    const next = $('#pwNew').value;
    const confirm = $('#pwConfirm').value;
    if (next !== confirm) {
      err.textContent = '两次输入的新密码不一致';
      err.classList.remove('hidden');
      return;
    }
    if (next === '') {
      err.textContent = '新密码不能为空';
      err.classList.remove('hidden');
      return;
    }

    try {
      if (pwTarget.mode === 'passwordless-off') {
        await api(`/web/api/users/${encodeURIComponent(pwTarget.id)}/passwordless`, {
          method: 'POST',
          body: JSON.stringify({ Enabled: false, Password: next }),
        });
        closePwModal();
        closeUserDetail();
        toast('已关闭无密码登录并设置新密码');
        await route();
        return;
      }
      const body = pwTarget.self
        ? { CurrentPw: current, NewPw: next }
        : { NewPw: next, ResetPassword: true };
      await api(`/Users/${encodeURIComponent(pwTarget.id)}/Password`,
        { method: 'POST', body: JSON.stringify(body) });
      const msg = pwTarget.self ? '密码已修改' : '密码已重置';
      closePwModal();
      toast(msg);
    } catch (e) {
      const text = String(e.message || '');
      err.textContent = text.includes('current password') ? '当前密码不正确' : text;
      err.classList.remove('hidden');
    }
  }

  // ---------- 事件绑定 ----------
  document.addEventListener('toggle', (e) => {
    const d = e.target;
    if (d && d.classList && d.classList.contains('seg-targets-fold')) segTargetsOpen = d.open;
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
      paintLogRows();
      return;
    }
    if (e.target.id === 'logComponent') {
      state.logComponent = e.target.value;
      paintLogRows();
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

  // 日志页最多 1000 行，逐字重绘会明显卡顿；输入停顿 180ms 再过滤。
  let logSearchTimer = 0;
  document.addEventListener('input', (e) => {
    if (e.target.id === 'logSearch') {
      state.logQuery = e.target.value;
      clearTimeout(logSearchTimer);
      logSearchTimer = setTimeout(paintLogRows, 180);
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
    if (v && lastViewHash !== h) viewScroll.set(lastViewHash, v.scrollTop);
    lastViewHash = h;
    route();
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
    if (pwTarget) {
      closePwModal();
      return;
    }
    if (userDetail) closeUserDetail();
  });
  $('#logout').addEventListener('click', logout);
  $('#pwForm').addEventListener('submit', submitPwModal);
  $('#pwCancel').addEventListener('click', closePwModal);
  $('#dirPick').addEventListener('click', () => {
    if (dirState && dirState.path) addLibPath(dirState.path);
  });
  $('#dirUp').addEventListener('click', async () => {
    if (!dirState) return;
    // 一直可以退到根目录，方便选择 /资料库 这类自定义挂载点。
    dirState.path = dirState.path.replace(/\/+$/, '').replace(/\/[^/]+$/, '') || '/';
    await loadDirPicker();
  });
  const goManualDir = async () => {
    if (!dirState) return;
    const p = ($('#dirManual').value || '').trim();
    if (!p) return;
    dirState.path = p;
    await loadDirPicker();
  };
  $('#dirGo').addEventListener('click', goManualDir);
  $('#dirRoots').addEventListener('change', async (e) => {
    if (!dirState) return;
    const p = (e.target.value || '').trim();
    if (!p) return;
    dirState.path = p;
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
  function loadBootstrapHint() {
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
})();
