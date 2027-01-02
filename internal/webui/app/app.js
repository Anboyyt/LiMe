(() => {
  'use strict';

  const $ = (sel, root = document) => root.querySelector(sel);
  const view = $('#view');
  const app = $('#app');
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
    try { return JSON.parse(store.get('lime.app.user') || 'null'); } catch (e) { return null; }
  }

  const state = {
    token: store.get('lime.app.token') || '',
    user: readStoredUser(),
    views: [],
    list: null,
    loadingMore: false,
    // 合集开关（/web/api/ui-config）：总开关关闭时不显示合集入口。
    // aiEnabled 控制搜索页是否显示「AI 找片」（管理员配置好接口才为 true）。
    ui: { collectionsEnabled: true, collectionsAutoEnabled: true, aiEnabled: false },
    // 我的收藏：影片列表与合集列表分开分页。
    fav: null,
    favCols: null,
  };

  // 返回上一页时恢复滚动位置：详情页打开前停在列表中部，
  // 浏览器返回不该跳回顶部再重新拉一遍。
  const scrollPos = new Map();
  let lastHash = location.hash || '#/';
  let restoreScrollY = 0;
  if ('scrollRestoration' in history) history.scrollRestoration = 'manual';

  const LOCAL_PLAYERS = [
    ['potplayer', 'PotPlayer'],
    ['vlc', 'VLC'],
    ['mpv', 'MPV'],
    ['iina', 'IINA（macOS）'],
    ['infuse', 'Infuse'],
  ];

  const TYPE = { Movie: '电影', Series: '剧集', Season: '季', Episode: '单集', BoxSet: '合集' };

  // 产品版本（/health 公开接口，不依赖登录）
  fetch('/health').then((r) => r.json()).then((d) => {
    const el = $('#brandVer');
    if (el && d && d.productVersion) el.textContent = ' ' + d.productVersion;
  }).catch(() => {});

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

  // ---------- 主题 ----------
  // 图标用内联 SVG，避免部分安卓机型缺少 ☀/☾ 字体字形显示成方块。
  const ICON_SUN = '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/></svg>';
  const ICON_MOON = '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z"/></svg>';

  function applyTheme(theme) {
    document.documentElement.dataset.theme = theme;
    store.set('lime.theme', theme);
    const btn = $('#themeBtn');
    if (btn) btn.innerHTML = theme === 'light' ? ICON_MOON : ICON_SUN;
    const meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.content = theme === 'light' ? '#f4f0e7' : '#0b0a08';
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

  // 平滑滚动统一入口：系统开启「减少动态」时降级为瞬时跳转。
  const reduceMotionQuery = window.matchMedia ? window.matchMedia('(prefers-reduced-motion: reduce)') : null;
  const motionReduced = () => !!(reduceMotionQuery && reduceMotionQuery.matches);
  const scrollBehavior = () => (motionReduced() ? 'auto' : 'smooth');

  function fmtTicks(t) {
    if (!t) return '';
    const s = Math.floor(t / 10000000);
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    return h ? `${h}:${String(m).padStart(2, '0')}:${String(s % 60).padStart(2, '0')}`
             : `${m}:${String(s % 60).padStart(2, '0')}`;
  }

  // 杂志感的时长写法：8 分钟 / 1 小时 12 分
  function fmtMinutes(t) {
    if (!t) return '';
    const total = Math.round(t / 600000000);
    if (total < 60) return `${total} 分钟`;
    const h = Math.floor(total / 60);
    const m = total % 60;
    return m ? `${h} 小时 ${m} 分` : `${h} 小时`;
  }

  let toastTimer = 0;
  function toast(msg, isErr = false) {
    const el = $('#toast');
    el.textContent = msg;
    el.className = 'toast' + (isErr ? ' err' : '');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.classList.add('hidden'), 2800);
  }

  // ---------- API ----------
  let pending = 0;

  function setPending(delta) {
    pending = Math.max(0, pending + delta);
    const bar = $('#loadingBar');
    if (bar) bar.classList.toggle('active', pending > 0);
  }

  async function api(path, opts = {}) {
    const headers = Object.assign({ 'Content-Type': 'application/json' }, opts.headers || {});
    if (state.token) headers['X-Emby-Token'] = state.token;
    setPending(1);
    // 老 WebView 可能没有 AbortController：没有就退化成普通请求，不影响业务。
    const ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null;
    const timer = setTimeout(() => { if (ctrl) ctrl.abort(); }, 20000);
    try {
      const init = Object.assign({}, opts, { headers: headers });
      if (ctrl) init.signal = ctrl.signal;
      const res = await fetch(path, init);
      if (res.status === 401) {
        logout();
        throw new Error('登录已失效');
      }
      if (!res.ok) {
        const text = await res.text().catch(() => '');
        throw new Error(text || `HTTP ${res.status}`);
      }
      if (res.status === 204) return null;
      const ct = res.headers.get('content-type') || '';
      return ct.includes('json') ? res.json() : res.text();
    } catch (e) {
      if (e && e.name === 'AbortError') throw new Error('请求超时，请检查网络');
      throw e;
    } finally {
      clearTimeout(timer);
      setPending(-1);
    }
  }

  // ---------- 登录 ----------
  function showLogin() {
    hideBoot();
    $('#app').classList.add('hidden');
    $('#login').classList.remove('hidden');
    $('#luser').focus();
  }

  function logout() {
    const token = state.token;
    if (token) {
      fetch('/Sessions/Logout', { method: 'POST', headers: { 'X-Emby-Token': token } }).catch(() => {});
    }
    state.token = '';
    state.user = null;
    store.del('lime.app.token');
    store.del('lime.app.user');
    showLogin();
  }

  async function doLogin(ev) {
    ev.preventDefault();
    const err = $('#loginErr');
    err.classList.add('hidden');
    const username = $('#luser').value.trim();
    const pw = $('#lpass').value;
    try {
      const res = await fetch('/Users/AuthenticateByName', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'Authorization': 'MediaBrowser Client="LiMe Web", Device="Browser", DeviceId="lime-app", Version="1.0"',
        },
        body: JSON.stringify({ Username: username, Pw: pw }),
      });
      if (!res.ok) throw new Error(res.status === 401 ? '用户名或密码错误' : `登录失败（${res.status}）`);
      const data = await res.json();
      state.token = data.AccessToken;
      state.user = data.User;
      store.set('lime.app.token', state.token);
      store.set('lime.app.user', JSON.stringify(state.user));
      $('#lpass').value = '';
      await enterApp();
    } catch (e) {
      err.textContent = e.message;
      err.classList.remove('hidden');
    }
  }

  async function enterApp() {
    $('#login').classList.add('hidden');
    $('#app').classList.remove('hidden');
    hideBoot();
    state.user = await api('/Users/Me');
    store.set('lime.app.user', JSON.stringify(state.user));
    $('#userName').textContent = state.user.Name;
    await loadUIConfig();
    await loadViews();
    if (!location.hash) location.hash = '#/';
    else await route();
  }

  // 展示类开关（合集总开关等）：/web/api/ui-config 普通账号也能读。
  async function loadUIConfig() {
    try {
      const cfg = await api('/web/api/ui-config', { cache: 'no-store' });
      state.ui = {
        collectionsEnabled: !cfg || cfg.CollectionsEnabled !== false,
        collectionsAutoEnabled: !cfg || cfg.CollectionsAutoEnabled !== false,
        aiEnabled: !!(cfg && cfg.AISearchEnabled),
      };
    } catch (e) {
      state.ui = { collectionsEnabled: true, collectionsAutoEnabled: true, aiEnabled: false };
    }
  }

  async function loadViews() {
    try {
      const data = await api(`/Users/${state.user.Id}/Views`);
      // 「合集」视图（boxsets）是给 Jellyfin 客户端用的虚拟收藏夹，
      // Web UI 用独立的合集页展示，这里滤掉避免当成媒体库卡片/最新入库。
      state.views = (data.Items || []).filter((v) => v.Id !== 'collections' && v.CollectionType !== 'boxsets');
    } catch (e) {
      state.views = [];
    }
    renderNav();
  }

  function renderNav() {
    const hash = location.hash || '#/';
    // 媒体库不再挤在顶栏，统一放到首页的封面卡片区。
    const links = [`<a href="#/" class="${hash === '#/' ? 'active' : ''}">首页</a>`];
    // #/collections/<库ID> 是按媒体库筛选后的合集页，导航仍高亮「合集」。
    const onCollections = hash === '#/collections' || hash.startsWith('#/collections/');
    if (state.ui.collectionsEnabled) {
      links.push(`<a href="#/collections" class="${onCollections ? 'active' : ''}">合集</a>`);
    }
    links.push(`<a href="#/calendar" class="${hash.startsWith('#/calendar') ? 'active' : ''}">追剧</a>`);
    links.push(`<a href="#/report" class="${hash.startsWith('#/report') ? 'active' : ''}">年度</a>`);
    links.push(`<a href="#/favorites" class="${hash === '#/favorites' ? 'active' : ''}">收藏</a>`);
    $('#nav').innerHTML = links.join('');

    // 移动端底部导航的选中态与合集入口显隐。
    const mCol = $('[data-mnav="collections"]');
    if (mCol) mCol.classList.toggle('hidden', !state.ui.collectionsEnabled);
    document.querySelectorAll('[data-mnav]').forEach((el) => {
      const key = el.dataset.mnav;
      const active = key === 'home' ? hash === '#/' || hash === '#'
        : key === 'collections' ? onCollections
        : key === 'favorites' ? hash === '#/favorites'
        : key === 'search' ? hash.startsWith('#/search') : false;
      el.classList.toggle('active', active);
    });
  }

  // ---------- 图片 ----------
  function imageUrl(it, kind = 'Primary', width) {
    let tag = '';
    if (kind === 'Primary') tag = it.ImageTags && it.ImageTags.Primary;
    else if (kind === 'Logo') tag = it.ImageTags && it.ImageTags.Logo;
    else tag = (it.BackdropImageTags || [])[0];
    if (!tag) return '';
    // logo 是透明 PNG，服务端不做缩放（缩放会转 JPEG 丢 alpha）。
    if (kind === 'Logo') {
      return `/Items/${encodeURIComponent(it.Id)}/Images/Logo?tag=${encodeURIComponent(tag)}`;
    }
    // 让服务端按用途缩放，手机不必下载原图。
    // 海报卡片最宽 168px，DPR 2 也就 336px；600 会多解码一倍多的像素，
    // 滚动时明显抢主线程。
    const w = width || (kind === 'Primary' ? 400 : 1600);
    return `/Items/${encodeURIComponent(it.Id)}/Images/${kind}?tag=${encodeURIComponent(tag)}&maxWidth=${w}`;
  }

  // 海报按设备 DPR 取图：电视盒子/低端浏览器 DPR=1 时只要 200px，
  // 不再为 168px 的卡片解码 400px 位图。
  const POSTER_WIDTHS = [200, 300, 400];

  function imageSrcset(it, kind = 'Primary', widths) {
    let tag = '';
    if (kind === 'Primary') tag = it.ImageTags && it.ImageTags.Primary;
    else if (kind === 'Logo') tag = it.ImageTags && it.ImageTags.Logo;
    else tag = (it.BackdropImageTags || [])[0];
    if (!tag || kind === 'Logo') return '';
    return (widths || POSTER_WIDTHS).map((w) =>
      `/Items/${encodeURIComponent(it.Id)}/Images/${kind}?tag=${encodeURIComponent(tag)}` +
      `&maxWidth=${w} ${w}w`).join(', ');
  }

  // 媒体库封面支持动态 GIF：服务端对 .gif 直接发原文件，静态图仍按 maxWidth 缩放。
  function libraryCoverUrl(lib) {
    const tag = lib.ImageTags && lib.ImageTags.Primary;
    if (!tag) return '';
    return `/Items/${encodeURIComponent(lib.Id)}/Images/Primary?tag=${encodeURIComponent(tag)}&maxWidth=400`;
  }

  // 单集自己的 Primary 是 16:9 截图，放进 2:3 卡片会被裁得乱七八糟。
  // 有剧集海报时一律用剧集海报（包含「继续观看」里的单集）。
  function seriesPosterUrl(it) {
    if (it.Type !== 'Episode' || !it.SeriesPrimaryImageTag) return '';
    const id = it.SeriesPrimaryImageItemId || it.SeriesId;
    if (!id) return '';
    return `/Items/${encodeURIComponent(id)}/Images/Primary?tag=` +
      `${encodeURIComponent(it.SeriesPrimaryImageTag)}&maxWidth=400`;
  }

  function seriesPosterSrcset(it) {
    if (it.Type !== 'Episode' || !it.SeriesPrimaryImageTag) return '';
    const id = it.SeriesPrimaryImageItemId || it.SeriesId;
    if (!id) return '';
    return POSTER_WIDTHS.map((w) =>
      `/Items/${encodeURIComponent(id)}/Images/Primary?tag=` +
      `${encodeURIComponent(it.SeriesPrimaryImageTag)}&maxWidth=${w} ${w}w`).join(', ');
  }

  function posterHTML(it) {
    const url = seriesPosterUrl(it) || imageUrl(it);
    const srcset = seriesPosterSrcset(it) || imageSrcset(it);
    const playable = it.Type === 'Movie' || it.Type === 'Episode';
    const hint = playable ? '<div class="play-hint"><span>▶</span></div>' : '';
    // 进度条压在海报底部，比卡片下方单独一条更直观（Emby/Plex 的常见做法）。
    const pct = Math.min(100, Math.max(0, (it.UserData && it.UserData.PlayedPercentage) || 0));
    const progress = pct > 0
      ? `<div class="poster-progress" aria-hidden="true"><i style="width:${pct}%"></i></div>`
      : '';
    if (url) {
      const fallback = esc((it.Name || '?').slice(0, 1));
      return `<div class="poster" data-fallback="${fallback}"><img class="poster-img" loading="lazy" decoding="async" src="${esc(url)}"${srcset
        ? ` srcset="${esc(srcset)}" sizes="(max-width: 720px) 108px, 168px"` : ''} alt="">${hint}${progress}</div>`;
    }
    return `<div class="poster"><div class="placeholder">${esc((it.Name || '?').slice(0, 1))}</div>${hint}${progress}</div>`;
  }

  function card(it, opts = {}) {
    const meta = cardMeta(it);
    // 续播里的单集显示剧名，再配合 SxxExx，比只显示「第 N 集」更好认。
    const title = opts.seriesTitle && it.Type === 'Episode'
      ? (it.SeriesName || it.Name)
      : it.Name;
    return `<a class="card" href="#/item/${encodeURIComponent(it.Id)}">
      ${posterHTML(it)}
      <div class="card-title">${esc(title)}</div>
      <div class="card-meta">${meta || ''}</div>
    </a>`;
  }

  // 继续观看用 16:9 横版卡片：背景图 + 集号角标 + 压在海报底部的进度。
  function resumeCard(it) {
    const ud = it.UserData || {};
    const pct = Math.min(100, Math.max(0, ud.PlayedPercentage || 0));
    const pos = ud.PlaybackPositionTicks || 0;
    const run = it.RunTimeTicks || 0;
    const bg = imageUrl(it, 'Backdrop', 800) || seriesPosterUrl(it) || imageUrl(it);
    const bgSet = imageSrcset(it, 'Backdrop', [480, 800, 1200]) ||
      seriesPosterSrcset(it) || imageSrcset(it);
    const fallback = esc((it.Name || '?').slice(0, 1));
    const badge = epLabel(it) || TYPE[it.Type] || '';
    const title = it.Type === 'Episode' ? (it.SeriesName || it.Name) : it.Name;
    const seen = pos ? `看到 ${fmtMinutes(pos)}` : '上次看到这里';
    const left = run > pos ? ` · 剩余 ${fmtMinutes(run - pos)}` : '';
    const epName = it.Type === 'Episode' && it.Name
      ? `第 ${it.IndexNumber || '?'} 集 ${it.Name} · `
      : '';
    const media = bg
      ? `<img class="lcard-img" loading="lazy" decoding="async" src="${esc(bg)}"${bgSet
        ? ` srcset="${esc(bgSet)}" sizes="(max-width: 720px) 86vw, 380px"` : ''} alt="">`
      : `<div class="lcard-fallback">${fallback}</div>`;
    return `<a class="card lcard" href="#/item/${encodeURIComponent(it.Id)}">
      <div class="lcard-media">
        ${badge ? `<span class="lcard-badge">${esc(badge)}</span>` : ''}
        ${media}
        ${pct > 0 ? `<div class="progress" aria-hidden="true"><i style="width:${pct}%"></i></div>` : ''}
      </div>
      <div class="lcard-title">${esc(title)}</div>
      <div class="lcard-sub">${esc(epName + seen + left)}</div>
    </a>`;
  }

  // CSP 禁止内联事件属性（onload/onerror）：图片加载状态改由文档级监听统一处理。
  // load 不冒泡，但捕获阶段能收到；失败时隐藏图片并给容器加 img-failed，
  // .poster.img-failed 会显示首字占位。选中海报加水印的 loaded 类也在这里补上。
  document.addEventListener('load', (e) => {
    const img = e.target;
    if (img && img.tagName === 'IMG' && img.classList.contains('poster-img')) {
      img.classList.add('loaded');
    }
  }, true);
  document.addEventListener('error', (e) => {
    const img = e.target;
    if (!img || img.tagName !== 'IMG') return;
    img.style.display = 'none';
    if (img.parentElement) img.parentElement.classList.add('img-failed');
  }, true);

  // 视口外图片卸载：长列表翻到后面时，释放前面已看不到的海报位图。
  // 卡片有 aspect-ratio 占位，不会造成布局跳动；图片 HTTP 缓存 7 天，回来恢复很快。
  const lazyImgs = ('IntersectionObserver' in window)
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

  if (lazyImgs) {
    new MutationObserver((muts) => {
      muts.forEach((m) => {
        m.addedNodes.forEach((n) => {
          if (!n || n.nodeType !== 1) return;
          if (n.matches && n.matches('img.poster-img, img.lcard-img')) lazyImgs.observe(n);
          if (n.querySelectorAll) {
            n.querySelectorAll('img.poster-img, img.lcard-img').forEach((img) => lazyImgs.observe(img));
          }
        });
        // 旧页面整块替换时要 unobserve，避免 observer 拽住已经离开 DOM 的图片。
        m.removedNodes.forEach((n) => {
          if (!n || n.nodeType !== 1) return;
          if (n.matches && n.matches('img.poster-img, img.lcard-img')) lazyImgs.unobserve(n);
          if (n.querySelectorAll) {
            n.querySelectorAll('img.poster-img, img.lcard-img').forEach((img) => lazyImgs.unobserve(img));
          }
        });
      });
    }).observe(view, { childList: true, subtree: true });
  }

  // 卡片第二行：年份单独一行；剧集补集号、未看集数和已看状态。
  function cardMeta(it) {
    const bits = [];
    if (it.ProductionYear) bits.push(`<span class="year">${it.ProductionYear}</span>`);
    const ep = epLabel(it);
    if (ep) {
      bits.push(`<span>${ep}</span>`);
    } else if (it.Type === 'Series') {
      if (it.RecursiveItemCount > 0) bits.push(`<span>${it.RecursiveItemCount} 集</span>`);
      if (it.UserData && it.UserData.UnplayedItemCount > 0) {
        bits.push(`<span>${it.UserData.UnplayedItemCount} 集未看</span>`);
      }
    }
    if (it.Type === 'BoxSet') {
      if (it.ChildCount > 0) bits.push(`<span>${it.ChildCount} 部</span>`);
      if (it.UserData && it.UserData.IsFavorite) bits.push('<span class="seen">★ 已收藏</span>');
    }
    if (it.UserData && it.UserData.Played) bits.push('<span class="seen">已看</span>');
    return bits.join('<span class="dot">·</span>');
  }

  function epLabel(it) {
    if (it.Type !== 'Episode' || it.ParentIndexNumber == null) return '';
    return 'S' + String(it.ParentIndexNumber).padStart(2, '0') +
      'E' + String(it.IndexNumber || 0).padStart(2, '0');
  }

  // 首页大图：服务端候选池里全是带背景图的条目，本会话固定一条，
  // 换会话才重新随机；从详情页退回首页不会换片。
  function pickHero(pool) {
    if (!pool.length) return null;
    let id = '';
    try { id = sessionStorage.getItem('lime.hero.pick') || ''; } catch (e) {}
    const found = id && pool.find((it) => it.Id === id);
    if (found) return found;
    const pick = pool[Math.floor(Math.random() * pool.length)];
    try { sessionStorage.setItem('lime.hero.pick', pick.Id); } catch (e) {}
    return pick;
  }

  // 手机不需要 1920 的原图，省一半流量。
  function heroBgUrl(h) {
    const bgW = window.matchMedia('(max-width: 720px)').matches ? 1280 : 1920;
    return imageUrl(h, 'Backdrop', bgW);
  }

  function heroHTML(h) {
    const bg = heroBgUrl(h);
    const typeLabel = TYPE[h.Type] || h.Type || '影片';
    const genres = (h.Genres || []).slice(0, 2).join(' / ');
    const meta = [
      h.ProductionYear ? `<span>${h.ProductionYear}</span>` : '',
      `<span>${esc(typeLabel)}</span>`,
      genres ? `<span>${esc(genres)}</span>` : '',
      h.CommunityRating ? `<span class="star">★ ${h.CommunityRating.toFixed(1)}</span>` : '',
      h.RunTimeTicks ? `<span>${fmtMinutes(h.RunTimeTicks)}</span>` : '',
    ].filter(Boolean).join('<span class="dot"></span>');
    const original = h.OriginalTitle && h.OriginalTitle !== h.Name
      ? `<p class="orig">${esc(h.OriginalTitle)}</p>` : '';
    const canPlay = h.Type === 'Movie' || h.Type === 'Episode';
    return `<div class="hero-stage">
      <section class="hero" id="homeHero">
        <img class="hero-bg" src="${esc(bg)}" alt="" decoding="async" fetchpriority="high">
        <div class="hero-fog"></div>
        <div class="hero-inner">
          <p class="hero-eyebrow">本期精选 · ${esc(typeLabel)}</p>
          <h1 class="hero-title">${esc(h.Name)}</h1>
          ${original}
          <div class="hero-meta">${meta}</div>
          ${h.Overview ? `<p class="hero-overview">${esc(h.Overview)}</p>` : ''}
          <div class="hero-actions">
            ${canPlay ? `<button class="btn primary" data-hero-play="${esc(h.Id)}">开始观看</button>` : ''}
            <a class="btn ${canPlay ? 'ghost' : 'primary'}" href="#/item/${encodeURIComponent(h.Id)}">更多信息</a>
          </div>
        </div>
        ${h.ProductionYear ? `<div class="hero-folio">N° ${h.ProductionYear}</div>` : ''}
      </section>
    </div>`;
  }

  // ---------- 滚动视差控制器 ----------
  // 首页 hero 与常驻磨砂层都要按滚动进度写 CSS 变量。以前各自绑一份 scroll/resize，
  // 两个 rAF 回调里交替「写样式 → 读 offsetHeight」会触发强制同步布局。
  // 这里合并成唯一入口：高度只在 resize 时测量缓存，回调内只写变量不读布局；
  // 没有订阅者时自动摘掉监听；用户开启「减少动态」时不写视差变量（顶栏显隐仍保留）。
  const scrollMotion = (() => {
    const reduceQuery = window.matchMedia ? window.matchMedia('(prefers-reduced-motion: reduce)') : null;
    const reduced = () => !!(reduceQuery && reduceQuery.matches);
    const drivers = new Set(); // { el, measure, factor, varName, range }
    let heroTop = null;        // { app, enabled }
    let listening = false;
    let raf = 0;

    const measure = () => {
      drivers.forEach((d) => {
        const target = d.measure();
        d.range = Math.max(1, (target ? target.offsetHeight : 0) * d.factor);
      });
    };
    const apply = () => {
      raf = 0;
      const y = Math.max(0, window.scrollY);
      if (heroTop && heroTop.enabled) {
        heroTop.app.classList.toggle('hero-top', y < 40);
      }
      if (reduced()) return;
      drivers.forEach((d) => {
        if (!d.el.isConnected) return;
        d.el.style.setProperty(d.varName, Math.min(1, y / d.range).toFixed(3));
      });
    };
    const schedule = () => { if (!raf) raf = requestAnimationFrame(apply); };
    const onResize = () => { measure(); schedule(); };
    const sync = () => {
      const need = drivers.size > 0 || !!(heroTop && heroTop.enabled);
      if (need && !listening) {
        window.addEventListener('scroll', schedule, { passive: true });
        window.addEventListener('resize', onResize);
        listening = true;
      } else if (!need && listening) {
        window.removeEventListener('scroll', schedule);
        window.removeEventListener('resize', onResize);
        listening = false;
        if (raf) { cancelAnimationFrame(raf); raf = 0; }
      }
    };

    return {
      add(driver) {
        drivers.add(driver);
        measure();
        sync();
        schedule();
        return () => { drivers.delete(driver); sync(); };
      },
      setHeroTop(target, enabled) {
        heroTop = enabled ? { app: target, enabled: true } : null;
        sync();
        schedule();
      },
    };
  })();

  let heroMotionCleanup = null;

  function teardownHeroMotion() {
    if (heroMotionCleanup) {
      heroMotionCleanup();
      heroMotionCleanup = null;
    }
    if (ambientMotionCleanup) {
      ambientMotionCleanup();
      ambientMotionCleanup = null;
    }
    app.classList.remove('home-hero', 'hero-top');
  }

  function wireHeroPlay() {
    view.querySelectorAll('[data-hero-play]').forEach((b) => {
      b.onclick = () => playById(b.dataset.heroPlay);
    });
  }

  // 滚动视差：背景按滚动进度轻微放大下沉，和正文形成一点纵深；
  // 顶栏在首屏透明、滚过 40px 变回毛玻璃。实际计算统一交给 scrollMotion。
  // 首页大图：把当前大图换成候选池里的下一部（轮播与加载失败兜底共用）。
  function swapHero(next, pool) {
    teardownHeroMotion();
    const amb = view.querySelector('.ambient-layer');
    if (amb) amb.style.backgroundImage = `url('${heroBgUrl(next)}')`;
    const stage = view.querySelector('.hero-stage');
    if (!stage) return;
    stage.outerHTML = heroHTML(next);
    wireHeroPlay();
    setupHeroMotion(next, pool);
  }

  function setupHeroMotion(h, pool) {
    const stage = view.querySelector('.hero-stage');
    const hero = stage && stage.querySelector('.hero');
    if (!hero) return;
    const img = hero.querySelector('.hero-bg');
    const canOverlay = window.matchMedia('(min-width: 721px)').matches;
    // 背景图 404 时换候选池里的下一条；全部失败就把整块收掉，
    // 不要留一块空图压着首页。
    const onError = () => {
      const idx = pool.findIndex((it) => it.Id === h.Id);
      const next = pool[idx + 1] || pool.find((it) => it.Id !== h.Id);
      if (!next) {
        teardownHeroMotion();
        stage.remove();
        return;
      }
      try { sessionStorage.setItem('lime.hero.pick', next.Id); } catch (e) {}
      swapHero(next, pool);
    };
    if (img) img.addEventListener('error', onError);
    app.classList.add('home-hero');

    // 手机顶栏不悬浮，不做滚动联动，保持整块大图。
    let stopDriver = null;
    if (canOverlay) {
      stopDriver = scrollMotion.add({
        el: hero,
        measure: () => hero,
        factor: .8,
        varName: '--hero-p',
      });
      scrollMotion.setHeroTop(app, true);
    }

    // 自动轮播：候选池多于一条且未开启「减少动态」时每 9 秒换下一部。
    // 提前预加载下一张背景图避免切换时闪白；鼠标悬停在 Hero 上时暂停轮播。
    let rotateTimer = 0;
    let heroHover = false;
    const onHeroEnter = () => { heroHover = true; };
    const onHeroLeave = () => { heroHover = false; };
    const preloadHero = (it) => {
      const u = it && heroBgUrl(it);
      if (u) { const im = new Image(); im.src = u; }
    };
    if (pool.length > 1 && !motionReduced()) {
      const start = Math.max(0, pool.findIndex((it) => it.Id === h.Id));
      let step = 1;
      hero.addEventListener('mouseenter', onHeroEnter);
      hero.addEventListener('mouseleave', onHeroLeave);
      preloadHero(pool[(start + 1) % pool.length]);
      rotateTimer = setInterval(() => {
        if (document.hidden || heroHover || !hero.isConnected) return;
        const next = pool[(start + step) % pool.length];
        step++;
        if (!next || next.Id === h.Id) return;
        swapHero(next, pool);
      }, 9000);
    }

    heroMotionCleanup = () => {
      clearInterval(rotateTimer);
      if (img) img.removeEventListener('error', onError);
      hero.removeEventListener('mouseenter', onHeroEnter);
      hero.removeEventListener('mouseleave', onHeroLeave);
      if (stopDriver) stopDriver();
      scrollMotion.setHeroTop(null);
    };
  }

  // ---------- 路由 ----------
  let routeSeq = 0;
  let routeTimer = 0;

  function skeletonHTML() {
    const card = '<div class="skeleton-card"><div class="skeleton-poster"></div><div class="skeleton-line"></div></div>';
    return `<div class="page"><div class="skeleton-rail">${card.repeat(6)}</div>
      <div class="skeleton-rail">${card.repeat(6)}</div></div>`;
  }

  async function route() {
    const seq = ++routeSeq;
    // 有的 WebView 在 #view 重绘后会丢焦点，空格/删除键就落到页面上
    // （空格滚一屏、Backspace 走历史），看起来像「一直往上滚动」。
    // 路由前记下搜索框是否聚焦，渲染完再恢复，且不触发滚动。
    const searchEl = $('#search');
    const keepSearchFocus = document.activeElement === searchEl;
    teardownHeroMotion();
    closeTogether();
    closeRoulette();
    restoreScrollY = scrollPos.get(location.hash || '#/') || 0;
    if (homeObserver) {
      homeObserver.disconnect();
      homeObserver = null;
    }
    document.querySelectorAll('.identify-overlay').forEach((el) => el.remove());
    renderNav();

    // 慢请求超过 180ms 才显示骨架，避免快速切换时闪一下。
    clearTimeout(routeTimer);
    routeTimer = setTimeout(() => {
      if (seq === routeSeq) view.innerHTML = skeletonHTML();
    }, 180);

    const raw = (location.hash || '#/').replace(/^#\/?/, '');
    const [name, ...rest] = raw.split('/');
    const arg = rest.join('/');
    // 直接进入/刷新/返回搜索页时把关键词写回顶栏搜索框，避免页面显示
    // 「搜索：测试」而输入框还是占位文字。
    if (searchEl && name === 'search') {
      const term = decodeURIComponent(arg);
      if (searchEl.value !== term) searchEl.value = term;
    }
    try {
      switch (name) {
        case 'library': await renderLibrary(decodeURIComponent(arg), undefined, seq); break;
        case 'item': await renderItem(decodeURIComponent(arg), seq); break;
        case 'search': await renderSearch(decodeURIComponent(arg), seq); break;
        case 'ai': await renderAIPage(decodeURIComponent(arg), seq); break;
        case 'genre': await renderBrowse('genre', decodeURIComponent(arg), seq); break;
        case 'person': await renderBrowse('person', decodeURIComponent(arg), seq); break;
        case 'favorites': await renderFavorites(seq); break;
        case 'collections': await renderCollections(seq, decodeURIComponent(arg)); break;
        case 'calendar': await renderCalendar(seq); break;
        case 'report': await renderReport(seq); break;
        case 'together': await renderTogether(decodeURIComponent(arg), seq); break;
        default: await renderHome(seq);
      }
    } catch (e) {
      if (seq !== routeSeq) return;
      const raw = String((e && e.message) || '');
      // 单部合集、已隐藏合集或已删除条目直接访问会 404，给用户可读提示。
      const message = /^item not found$/i.test(raw.trim()) ? '内容不存在或未对外展示' : raw;
      view.innerHTML = `<div class="empty">加载失败：${esc(message)}<br><br>
        <button class="btn" id="retryBtn">重试</button></div>`;
      const btn = $('#retryBtn');
      if (btn) btn.onclick = () => route();
    } finally {
      clearTimeout(routeTimer);
      // 有保存位置（浏览器后退）就恢复；新打开搜索/详情时明确回顶部。
      // 之前只处理 restoreScrollY > 0，新页面会沿用旧滚动位置，结果页
      // 变短时浏览器再向上夹紧，看起来像画面自己往上跑。
      requestAnimationFrame(() => {
        window.scrollTo({ top: restoreScrollY || 0 });
        // 只恢复「路由前本来就在输入框里」的焦点（输入后按回车或手机点搜索按钮）：
        // WebView 重绘后可能丢焦点，空格/删除键会落到页面上；从详情返回搜索页
        // 或直接打开搜索链接时不自动聚焦，避免手机端弹起键盘挡住结果。
        if (searchEl && keepSearchFocus) {
          try { searchEl.focus({ preventScroll: true }); } catch (e) { searchEl.focus(); }
        }
      });
    }
  }

  // ---------- 首页 ----------
  const HOME_RAIL_BATCH = 6;
  let homeRailCursor = 0;
  let homeRailSeq = -1;
  let homeRailLoading = false;
  let homeObserver = null;

  async function renderHome(seq) {
    if (homeObserver) {
      homeObserver.disconnect();
      homeObserver = null;
    }
    const uid = state.user.Id;
    if (!state.views.length) await loadViews();
    if (seq !== undefined && seq !== routeSeq) return;

    // 首页先只拉前 6 个库的最新入库，其余滚到底部再加载，
    // 避免 16 个库一次发 16 个 /Items/Latest 请求。
    const initialViews = state.views.slice(0, HOME_RAIL_BATCH);
    const libRequests = initialViews.map((v) =>
      api(`/Items/Latest?ParentId=${encodeURIComponent(v.Id)}&Limit=12`).catch(() => ({ Items: [] })));
    // 合集开关打开时才拉合集行；关闭或没有合集时返回空。
    const collectionsReq = state.ui.collectionsEnabled
      ? api('/Items?' + new URLSearchParams({
          Recursive: 'true', IncludeItemTypes: 'BoxSet',
          SortBy: 'DateCreated', SortOrder: 'Descending', Limit: '12',
        })).catch(() => ({ Items: [] }))
      : Promise.resolve({ Items: [] });
    const [hero, resume, latest, collectionsRes, ...libLatest] = await Promise.all([
      api('/web/api/featured?limit=20').catch(() => ({ Items: [] })),
      api(`/Users/${uid}/Items/Resume?Limit=12`).catch(() => ({ Items: [] })),
      api('/Items?Recursive=true&IncludeItemTypes=Movie,Series&SortBy=DateCreated&SortOrder=Descending&Limit=12').catch(() => ({ Items: [] })),
      collectionsReq,
      ...libRequests,
    ]);
    if (seq !== undefined && seq !== routeSeq) return;

    // 服务端已经只返回带背景图的条目；这里再过滤一次，防止旧响应或
    // 客户端缓存里混进只有竖版海报的条目。
    const heroItems = (hero.Items || []).filter((i) => i.BackdropImageTags && i.BackdropImageTags.length);
    const h = pickHero(heroItems);

    let html = '';
    if (h) html += heroHTML(h);
    html += funShelf();

    // 章节编号跟随实际渲染顺序，空区块不占号。
    let sec = 0;
    const nextSec = () => String(++sec).padStart(2, '0');

    const resumeItems = resume.Items || [];
    if (resumeItems.length) {
      html += rail('继续观看', resumeItems, resumeCard, {
        index: nextSec(), sub: '上次看到这里', cls: 'resume-rail',
      });
    }
    const latestItems = latest.Items || [];
    if (latestItems.length) {
      html += posterSection('最近添加', latestItems, { index: nextSec(), sub: '近期入库' });
    }
    const collectionItems = (collectionsRes && collectionsRes.Items) || [];
    if (collectionItems.length) {
      html += rail('合集', collectionItems, card, {
        index: nextSec(), sub: '系列电影', href: '#/collections',
      });
    }

    // 首页「放映室」：用封面卡片展示所有媒体库，替代顶栏的一排文字链接。
    if (state.views.length) html += libraryShelf(state.views, nextSec());

    // 每个媒体库单独一行「最新入库」。Jellyfin 的 /Items/Latest 返回的是
    // 数组本身（不是 {Items:[]}），两种形态都兼容一下。
    initialViews.forEach((v, i) => {
      const res = libLatest[i];
      const items = Array.isArray(res) ? res : (res && res.Items) || [];
      if (!items.length) return;
      html += rail(`${v.Name} · 最新`, items, card, {
        index: nextSec(),
        href: `#/library/${encodeURIComponent(v.Id)}`,
      });
    });

    homeRailCursor = initialViews.length;
    homeRailSeq = seq === undefined ? routeSeq : seq;
    if (state.views.length > homeRailCursor) {
      html += `<div class="home-rails-more" id="homeRailMore" style="text-align:center;margin:20px 0 8px">
        <button class="btn" id="homeRailMoreBtn">加载更多媒体库</button></div>`;
    }

    if (!html) html = '<div class="empty">媒体库还是空的</div>';
    if (seq !== undefined && seq !== routeSeq) return;
    const heroBg = h ? heroBgUrl(h) : '';
    view.innerHTML = `<div class="home-view ambient-view">
      ${heroBg ? `<div class="ambient-layer" aria-hidden="true" style="background-image:url('${esc(heroBg)}')"></div>` : ''}
      ${html}
    </div>`;
    if (h) app.classList.add('home-hero');
    wireHeroPlay();
    wireFunShelf();
    view.querySelectorAll('.rail-wrap').forEach(wireRail);
    setupHomeMore(homeRailSeq);
    window.scrollTo({ top: restoreScrollY || 0 });
    setupAmbientMotion();
    if (h) setupHeroMotion(h, heroItems);
  }

  // 滚到首页底部再加载下一批媒体库的最新入库。
  function setupHomeMore(seq) {
    if (homeObserver) {
      homeObserver.disconnect();
      homeObserver = null;
    }
    const more = $('#homeRailMore');
    if (!more) return;
    const btn = $('#homeRailMoreBtn');
    if (btn) btn.onclick = () => loadMoreHomeRails(seq);
    if (!('IntersectionObserver' in window)) return;
    homeObserver = new IntersectionObserver((entries) => {
      if (!entries.some((e) => e.isIntersecting)) return;
      if (homeObserver) {
        homeObserver.disconnect();
        homeObserver = null;
      }
      loadMoreHomeRails(seq);
    }, { rootMargin: '600px' });
    homeObserver.observe(more);
  }

  async function loadMoreHomeRails(seq) {
    if (homeRailLoading || seq !== routeSeq || seq !== homeRailSeq) return;
    const batch = state.views.slice(homeRailCursor, homeRailCursor + HOME_RAIL_BATCH);
    if (!batch.length) return;
    homeRailLoading = true;
    try {
      const results = await Promise.all(batch.map((v) =>
        api(`/Items/Latest?ParentId=${encodeURIComponent(v.Id)}&Limit=12`).catch(() => ({ Items: [] }))));
      if (seq !== routeSeq || seq !== homeRailSeq) return;
      let html = '';
      let sec = view.querySelectorAll('.section-index').length;
      batch.forEach((v, i) => {
        const res = results[i];
        const items = Array.isArray(res) ? res : (res && res.Items) || [];
        if (!items.length) return;
        html += rail(`${v.Name} · 最新`, items, card, {
          index: String(++sec).padStart(2, '0'),
          href: `#/library/${encodeURIComponent(v.Id)}`,
        });
      });
      const more = $('#homeRailMore');
      if (html && more) {
        more.insertAdjacentHTML('beforebegin', html);
        view.querySelectorAll('.rail-wrap').forEach(wireRail);
      }
      homeRailCursor += batch.length;
      if (homeRailCursor >= state.views.length) {
        if (more) more.remove();
      } else {
        setupHomeMore(seq);
      }
    } finally {
      homeRailLoading = false;
    }
  }

  // 区块标题：空一格编号，衬线标题，右侧可选「查看全部」。
  function sectionHead(title, opts = {}) {
    const idx = opts.index ? `<span class="section-index">${esc(opts.index)}</span>` : '';
    const sub = opts.sub ? `<span class="section-sub">${esc(opts.sub)}</span>` : '';
    const more = opts.href
      ? `<a class="section-link" href="${esc(opts.href)}">${esc(opts.moreLabel || '查看全部')} <span aria-hidden="true">→</span></a>`
      : '';
    return `<div class="section-head">${idx}<h2 class="section-title">${esc(title)}</h2>${sub}${more}</div>`;
  }

  function rail(title, items, cardFn = card, opts = {}) {
    return `<section class="rail${opts.cls ? ' ' + opts.cls : ''}">
      ${sectionHead(title, opts)}
      <div class="rail-wrap">
        <button class="rail-arrow prev" type="button" aria-label="向左滚动">‹</button>
        <div class="rail-scroll">${items.map(cardFn).join('')}</div>
        <button class="rail-arrow next" type="button" aria-label="向右滚动">›</button>
      </div>
    </section>`;
  }

  // 海报栅格区块：最近添加 / 相似推荐。
  function posterSection(title, items, opts = {}) {
    return `<section class="section">
      ${sectionHead(title, opts)}
      <div class="pgrid">${items.map(card).join('')}</div>
    </section>`;
  }

  // 横向列表的左右按钮：滚到边界时禁用对应方向。
  function wireRail(wrap) {
    if (wrap.dataset.wired) return;
    wrap.dataset.wired = '1';
    const scroller = wrap.querySelector('.rail-scroll');
    const prev = wrap.querySelector('.rail-arrow.prev');
    const next = wrap.querySelector('.rail-arrow.next');
    if (!scroller || !prev || !next) return;
    const update = () => {
      const max = scroller.scrollWidth - scroller.clientWidth - 2;
      prev.disabled = scroller.scrollLeft <= 2;
      next.disabled = scroller.scrollLeft >= max;
    };
    prev.onclick = () => scroller.scrollBy({ left: -scroller.clientWidth * 0.8, behavior: scrollBehavior() });
    next.onclick = () => scroller.scrollBy({ left: scroller.clientWidth * 0.8, behavior: scrollBehavior() });
    scroller.addEventListener('scroll', update, { passive: true });
    window.addEventListener('resize', update, { passive: true });
    update();
  }

  // 首页「放映室」：三联纯图封面，名称与数量排在图下。
  function libraryShelf(views, index) {
    if (!views || !views.length) return '';
    return `<section class="section libs-section">
      ${sectionHead('放映室', { index, sub: '按分类浏览' })}
      <div class="libs">${views.map(libraryTile).join('')}</div>
    </section>`;
  }

  function libraryTile(v) {
    const url = libraryCoverUrl(v);
    const fallback = esc((v.Name || '?').slice(0, 1));
    const cover = url
      ? `<img class="lib-img" loading="lazy" decoding="async" src="${esc(url)}" alt="">`
      : `<div class="lib-fallback">${fallback}</div>`;
    const kind = v.CollectionType === 'tvshows' ? '剧集' : v.CollectionType === 'movies' ? '电影' : '';
    const count = v.ChildCount > 0
      ? `${kind ? kind + ' · ' : ''}${v.ChildCount} 部`
      : (kind || '媒体库');
    return `<a class="lib" href="#/library/${encodeURIComponent(v.Id)}" aria-label="${esc(v.Name)}">
      <div class="lib-media">${cover}</div>
      <div class="lib-text">
        <div class="lib-name">${esc(v.Name)}</div>
        <div class="lib-count">${esc(count)}</div>
      </div>
    </a>`;
  }

  // ---------- 合集 ----------
  // 合集页「只看收藏」开关：本次会话内保留，切换媒体库筛选不丢。
  let collectionsFavOnly = false;
  // libId 可选：从媒体库页点「本库合集」进来时按该库过滤，只显示库里可见成员
  // ≥2 的合集（服务端按 ParentId=库ID 过滤）；也可以用页头下拉切换媒体库。
  async function renderCollections(seq, libId) {
    if (!state.ui.collectionsEnabled) {
      view.innerHTML = '<div class="empty">合集功能已在运维面板关闭</div>';
      return;
    }
    if (!state.views.length) await loadViews();
    if (seq !== undefined && seq !== routeSeq) return;
    const movieLibs = state.views.filter((v) => v.CollectionType !== 'tvshows');
    const activeLib = libId && movieLibs.some((v) => v.Id === libId) ? libId : '';
    const params = new URLSearchParams({
      Recursive: 'true',
      IncludeItemTypes: 'BoxSet',
      SortBy: 'SortName',
      SortOrder: 'Ascending',
      Limit: '300',
    });
    if (activeLib) params.set('ParentId', activeLib);
    if (collectionsFavOnly) params.set('IsFavorite', 'true');
    const data = await api('/Items?' + params);
    if (seq !== undefined && seq !== routeSeq) return;
    const items = data.Items || [];
    const total = data.TotalRecordCount || items.length;
    const libSelect = movieLibs.length > 1
      ? `<select id="colLibFilter" aria-label="按媒体库筛选">
          <option value="">全部媒体库</option>
          ${movieLibs.map((v) => `<option value="${esc(v.Id)}" ${v.Id === activeLib ? 'selected' : ''}>${esc(v.Name)}</option>`).join('')}
        </select>`
      : '';
    const favToggle = `<button type="button" class="btn${collectionsFavOnly ? ' primary' : ''}" id="colFavOnly" aria-pressed="${collectionsFavOnly}">只看收藏</button>`;
    const emptyHTML = collectionsFavOnly
      ? '<div class="empty">还没有收藏的合集<br><span class="muted">在合集详情页点「加入收藏」后会出现在这里</span></div>'
      : activeLib
        ? '<div class="empty">这个媒体库里还没有合集<br><span class="muted">合集至少需要 2 部同系列电影，且未被隐藏</span></div>'
        : '<div class="empty">还没有合集<br><span class="muted">在运维面板「合集」里可以手动创建；也可以在设置里开启 TMDB 自动合集后运行合集回填</span></div>';
    view.innerHTML = `<div class="page">
      <div class="page-head"><h1>合集</h1><span class="muted">共 ${total} 个</span>${favToggle}${libSelect}</div>
      ${items.length ? `<div class="grid">${items.map(card).join('')}</div>` : emptyHTML}
    </div>`;
    const favBtn = $('#colFavOnly');
    if (favBtn) {
      favBtn.onclick = () => {
        collectionsFavOnly = !collectionsFavOnly;
        renderCollections(++routeSeq, activeLib);
      };
    }
    const sel = $('#colLibFilter');
    if (sel) {
      sel.onchange = () => {
        const v = sel.value;
        location.hash = v ? `#/collections/${encodeURIComponent(v)}` : '#/collections';
      };
    }
    window.scrollTo({ top: restoreScrollY || 0 });
  }

  // ---------- 媒体库 ----------
  function librarySorts(type) {
    const sorts = [
      { key: 'SortName', label: '名称' },
      { key: 'ProductionYear', label: '年份' },
    ];
    if (type === 'Series') sorts.push({ key: 'LatestEpisode', label: '最新一集' });
    sorts.push({ key: 'DateCreated', label: '最近添加' });
    return sorts;
  }

  function sortOrder(sort) {
    return sort === 'SortName' ? 'Ascending' : 'Descending';
  }

  // 媒体库大海报：优先自定义封面，其次第一部带背景图的条目，最后退回竖版海报。
  // 缓存一次，切换排序时背景不跟着跳。
  const libraryHeroCache = new Map();
  function libraryHeroImage(lib, items) {
    if (lib && libraryHeroCache.has(lib.Id)) return libraryHeroCache.get(lib.Id);
    let url = '';
    let soft = false;
    const coverTag = lib && lib.ImageTags && lib.ImageTags.Primary;
    const first = (items || []).find((it) => it.BackdropImageTags && it.BackdropImageTags.length) || (items || [])[0];
    if (coverTag) {
      url = `/Items/${encodeURIComponent(lib.Id)}/Images/Primary?tag=${encodeURIComponent(coverTag)}&maxWidth=1600`;
    } else if (first && first.BackdropImageTags && first.BackdropImageTags.length) {
      url = imageUrl(first, 'Backdrop', 1920);
    } else if (first) {
      url = imageUrl(first, 'Primary', 1000);
      soft = !!url;
    }
    const out = { url, soft };
    if (lib && url) libraryHeroCache.set(lib.Id, out);
    return out;
  }

  // 首页 / 详情 / 媒体库共用：滚动时更新背景进度 --amb-p，
  // 驱动顶部大图和常驻磨砂层的缓慢放大、提亮（统一走 scrollMotion）。
  let ambientMotionCleanup = null;
  function setupAmbientMotion() {
    if (ambientMotionCleanup) {
      ambientMotionCleanup();
      ambientMotionCleanup = null;
    }
    const wrap = view.querySelector('.ambient-view');
    const hero = wrap && wrap.querySelector('.library-hero, .detail-hero, .hero-stage');
    if (!wrap || !hero) return;
    ambientMotionCleanup = scrollMotion.add({
      el: wrap,
      measure: () => hero,
      factor: .85,
      varName: '--amb-p',
    });
  }

  // 媒体库列表缓存：从详情返回时直接用上次已加载的条目复原，
  // 否则只重新拉第一页，滚动位置被夹回顶部。3 分钟过期，最多留 3 个库，
  // 过期后重新拉取，新入库的条目不会被长时间挡住。
  const LIST_CACHE_TTL = 3 * 60 * 1000;
  const LIST_CACHE_MAX = 3;
  const listCache = new Map();

  function listCacheGet(key) {
    const e = listCache.get(key);
    if (!e) return null;
    if (Date.now() - e.ts > LIST_CACHE_TTL) {
      listCache.delete(key);
      return null;
    }
    return e;
  }

  function listCacheSet(key, value) {
    listCache.delete(key); // 重新插入，Map 的顺序即最近使用顺序
    listCache.set(key, Object.assign({ ts: Date.now() }, value));
    while (listCache.size > LIST_CACHE_MAX) {
      listCache.delete(listCache.keys().next().value);
    }
  }

  async function renderLibrary(id, sort = 'SortName', seq) {
    if (!state.views.length) await loadViews();
    const lib = state.views.find((v) => v.Id === id);
    const type = lib && lib.CollectionType === 'tvshows' ? 'Series' : 'Movie';
    const title = lib ? lib.Name : '媒体库';
    const order = sortOrder(sort);
    const cacheKey = id + '|' + sort;

    const cached = listCacheGet(cacheKey);
    let items;
    let total;
    if (cached) {
      items = cached.items.slice();
      total = cached.total;
    } else {
      const data = await api('/Items?' + new URLSearchParams({
        ParentId: id,
        Recursive: 'true',
        IncludeItemTypes: type,
        SortBy: sort,
        SortOrder: order,
        Limit: '40',
        StartIndex: '0',
      }));
      items = data.Items || [];
      total = data.TotalRecordCount || 0;
      listCacheSet(cacheKey, { items: items.slice(), total, id, type, sort, order });
    }

    state.list = { id, type, sort, order, items, total, cacheKey };

    const sortButtons = librarySorts(type).map((s) => `
      <button class="btn ${sort === s.key ? 'primary' : ''}" data-sort="${s.key}">${s.label}</button>`).join('');
    const heroImg = libraryHeroImage(lib, items);
    const typeLabel = type === 'Series' ? '剧集' : '电影';

    if (seq !== undefined && seq !== routeSeq) return;
    view.innerHTML = `<div class="library-view ambient-view">
      ${heroImg.url ? `<div class="ambient-layer" aria-hidden="true" style="background-image:url('${esc(heroImg.url)}')"></div>` : ''}
      <section class="library-hero${heroImg.soft ? ' soft' : ''}${heroImg.url ? '' : ' no-bg'}">
        ${heroImg.url ? `<img class="library-hero-bg" src="${esc(heroImg.url)}" alt="" decoding="async" fetchpriority="high">` : ''}
        <div class="library-hero-inner">
          <p class="hero-eyebrow">媒体库 · ${esc(typeLabel)}</p>
          <h1>${esc(title)}</h1>
        </div>
      </section>
      <div class="page library-page">
        <div class="page-head library-toolbar">
          ${sortButtons}
          ${type === 'Movie' && state.ui.collectionsEnabled
            ? `<a class="btn" href="#/collections/${encodeURIComponent(id)}">本库合集</a>` : ''}
          <span class="muted" id="listMeta"></span>
        </div>
        <div class="grid" id="grid"></div>
        <div style="text-align:center;margin-top:24px" id="moreWrap"></div>
      </div>
    </div>`;

    view.querySelectorAll('[data-sort]').forEach((b) => {
      b.onclick = () => renderLibrary(id, b.dataset.sort, ++routeSeq);
    });
    paintGrid();
    window.scrollTo({ top: restoreScrollY || 0 });
    setupAmbientMotion();
  }

  function updateListFooter() {
    const list = state.list;
    const meta = $('#listMeta');
    if (meta && list) meta.textContent = `共 ${list.total} 条，已加载 ${list.items.length} 条`;
    const more = $('#moreWrap');
    if (more) {
      if (list && list.items.length < list.total) {
        more.innerHTML = '<button class="btn" id="loadMore">加载更多</button>';
        $('#loadMore').onclick = loadMore;
      } else {
        more.innerHTML = '';
      }
    }
  }

  function paintGrid() {
    const list = state.list;
    const grid = $('#grid');
    if (!list || !grid) return;
    grid.innerHTML = list.items.length
      ? list.items.map(card).join('')
      : '<div class="empty" style="grid-column:1/-1">没有条目</div>';
    updateListFooter();
  }

  // 加载更多期间禁用按钮：手机上连点两下会用同一个 StartIndex 取两页，
  // 结果重复追加、之后的偏移也错位。
  function setLoadingMore(on) {
    state.loadingMore = on;
    const btn = $('#loadMore');
    if (!btn) return;
    btn.disabled = on;
    btn.textContent = on ? '加载中…' : '加载更多';
  }

  async function loadMore() {
    const list = state.list;
    if (!list || state.loadingMore) return;
    state.loadingMore = true;
    setLoadingMore(true);
    try {
      const before = list.items.length;
      const data = await api('/Items?' + new URLSearchParams({
        ParentId: list.id,
        Recursive: 'true',
        IncludeItemTypes: list.type,
        SortBy: list.sort,
        SortOrder: list.order || sortOrder(list.sort),
        Limit: '40',
        StartIndex: String(before),
      }));
      const newItems = data.Items || [];
      list.items.push(...newItems);
      list.total = data.TotalRecordCount || list.total;
      // 追加的页也写回缓存，从详情返回时已加载的页数和滚动位置都还在。
      if (list.cacheKey) {
        listCacheSet(list.cacheKey, {
          items: list.items, total: list.total,
          id: list.id, type: list.type, sort: list.sort, order: list.order,
        });
      }
      // 只追加新卡片，避免整块网格重绘导致图片闪烁和滚动跳动。
      const grid = $('#grid');
      if (grid && newItems.length) grid.insertAdjacentHTML('beforeend', newItems.map(card).join(''));
    } finally {
      state.loadingMore = false;
      updateListFooter();
    }
  }

  // ---------- 搜索 ----------
  const SEARCH_SORTS = {
    recent: ['DateCreated', 'Descending'],
    name: ['SortName', 'Ascending'],
    year: ['ProductionYear', 'Descending'],
    rating: ['CommunityRating', 'Descending'],
  };

  async function renderSearch(term, seq) {
    if (!state.genres) {
      try {
        const g = await api('/Genres');
        state.genres = (g.Items || []).map((x) => x.Name).filter(Boolean).sort();
      } catch (e) {
        state.genres = [];
      }
    }
    const f = state.searchFilters || (state.searchFilters = { type: 'Movie,Series,Episode', genre: '', year: '', sort: 'recent' });
    const [sortBy, sortOrder] = SEARCH_SORTS[f.sort] || SEARCH_SORTS.recent;
    const params = new URLSearchParams({
      Recursive: 'true',
      SearchTerm: term,
      IncludeItemTypes: f.type,
      SortBy: sortBy,
      SortOrder: sortOrder,
      Limit: '40',
    });
    if (f.genre) params.set('Genres', f.genre);
    if (f.year) params.set('Years', f.year);
    const data = await api('/Items?' + params);

    const typeOpts = [
      ['Movie,Series,Episode', '全部类型'],
      ['Movie', '电影'],
      ['Series', '剧集'],
      ['Episode', '单集'],
    ].map(([v, label]) => `<option value="${v}" ${f.type === v ? 'selected' : ''}>${label}</option>`).join('');
    const genreOpts = ['<option value="">全部分类</option>']
      .concat(state.genres.map((g) => `<option value="${esc(g)}" ${f.genre === g ? 'selected' : ''}>${esc(g)}</option>`))
      .join('');

    if (seq !== undefined && seq !== routeSeq) return;
    state.search = { term, items: data.Items || [], total: data.TotalRecordCount || 0 };

    view.innerHTML = `<div class="page">
      <div class="page-head"><h1>搜索：${esc(term)}</h1>
        <span class="muted">共 ${data.TotalRecordCount || 0} 条</span></div>
      <div class="filters">
        <select id="fType">${typeOpts}</select>
        <select id="fGenre">${genreOpts}</select>
        <input id="fYear" type="number" min="1900" max="2100" placeholder="年份" value="${esc(f.year)}">
        <select id="fSort">
          <option value="recent" ${f.sort === 'recent' || !f.sort ? 'selected' : ''}>最近添加</option>
          <option value="name" ${f.sort === 'name' ? 'selected' : ''}>名称</option>
          <option value="year" ${f.sort === 'year' ? 'selected' : ''}>年份</option>
          <option value="rating" ${f.sort === 'rating' ? 'selected' : ''}>评分</option>
        </select>
        <button class="btn" id="fReset"${(f.type !== 'Movie,Series,Episode' || f.genre || f.year || (f.sort && f.sort !== 'recent')) ? '' : ' hidden'}>清除筛选</button>
      </div>
      ${state.ui.aiEnabled ? `<div class="ai-search-row"><button class="btn" id="aiSearchBtn" type="button">AI 找片</button><span class="muted">让 AI 把「${esc(term)}」理解成类型、年份、评分等条件再找</span></div><div id="aiResults"></div>` : ''}
      <div class="grid" id="searchGrid">${(data.Items || []).map(card).join('') || '<div class="empty" style="grid-column:1/-1">没有结果</div>'}</div>
      <div style="text-align:center;margin-top:24px" id="searchMore"></div>
    </div>`;

    // 筛选条件变化时重新搜索：先把视口回顶部，避免沿用旧结果/旧页面的滚动位置。
    const rerender = () => {
      window.scrollTo(0, 0);
      renderSearch(term, ++routeSeq);
    };
    $('#fType').onchange = (e) => { f.type = e.target.value; rerender(); };
    $('#fGenre').onchange = (e) => { f.genre = e.target.value; rerender(); };
    $('#fYear').onchange = (e) => { f.year = e.target.value.trim(); rerender(); };
    $('#fSort').onchange = (e) => { f.sort = e.target.value; rerender(); };
    $('#fReset').onclick = () => {
      f.type = 'Movie,Series,Episode';
      f.genre = '';
      f.year = '';
      f.sort = 'recent';
      rerender();
    };
    paintSearchMore();
    const aiBtn = $('#aiSearchBtn');
    if (aiBtn) aiBtn.onclick = () => runAISearch(term);
  }

  function paintSearchMore() {
    const s = state.search;
    const more = $('#searchMore');
    if (!more || !s) return;
    if (s.items.length < s.total) {
      more.innerHTML = '<button class="btn" id="searchLoadMore">加载更多</button>';
      $('#searchLoadMore').onclick = loadSearchMore;
    } else {
      more.innerHTML = '';
    }
  }

  async function loadSearchMore() {
    const s = state.search;
    const f = state.searchFilters || {};
    if (!s || state.loadingMore) return;
    state.loadingMore = true;
    try {
      const [sortBy, sortOrder] = SEARCH_SORTS[f.sort] || SEARCH_SORTS.recent;
      const params = new URLSearchParams({
        Recursive: 'true',
        SearchTerm: s.term,
        IncludeItemTypes: f.type || 'Movie,Series,Episode',
        SortBy: sortBy,
        SortOrder: sortOrder,
        Limit: '40',
        StartIndex: String(s.items.length),
      });
      if (f.genre) params.set('Genres', f.genre);
      if (f.year) params.set('Years', f.year);
      const data = await api('/Items?' + params);
      const newItems = data.Items || [];
      s.items.push(...newItems);
      s.total = data.TotalRecordCount || s.total;
      // 只追加新卡片，避免整块搜索结果重绘。
      const grid = $('#searchGrid');
      if (grid && newItems.length) grid.insertAdjacentHTML('beforeend', newItems.map(card).join(''));
    } finally {
      state.loadingMore = false;
      paintSearchMore();
    }
  }

  // ---------- 收藏 ----------
  async function renderFavorites(seq) {
    const itemParams = new URLSearchParams({
      Recursive: 'true',
      IsFavorite: 'true',
      IncludeItemTypes: 'Movie,Series,Episode',
      SortBy: 'DateCreated',
      SortOrder: 'Descending',
      Limit: '40',
    });
    const colParams = new URLSearchParams({
      IsFavorite: 'true',
      IncludeItemTypes: 'BoxSet',
      SortBy: 'DateCreated',
      SortOrder: 'Descending',
      Limit: '60',
    });
    const [data, colData] = await Promise.all([
      api('/Items?' + itemParams),
      state.ui.collectionsEnabled
        ? api('/Items?' + colParams).catch(() => ({ Items: [] }))
        : Promise.resolve({ Items: [] }),
    ]);
    if (seq !== undefined && seq !== routeSeq) return;
    const items = data.Items || [];
    const cols = colData.Items || [];
    state.fav = { items, total: data.TotalRecordCount || items.length };
    state.favCols = { items: cols, total: colData.TotalRecordCount || cols.length };
    const hasCols = state.ui.collectionsEnabled && state.favCols.total > 0;
    const colSection = hasCols
      ? `<section class="fav-cols">
          ${sectionHead('收藏的合集', { sub: `共 ${state.favCols.total} 个`, href: '#/collections' })}
          <div class="grid" id="favColGrid">${state.favCols.items.map(card).join('')}</div>
          <div style="text-align:center;margin-top:16px" id="favColMore"></div>
        </section>`
      : '';
    const emptyHTML = hasCols
      ? '<div class="empty" style="grid-column:1/-1">还没有收藏的影片或剧集</div>'
      : '<div class="empty" style="grid-column:1/-1">还没有收藏，详情页或合集里点「加入收藏」即可</div>';
    view.innerHTML = `<div class="page">
      <div class="page-head"><h1>我的收藏</h1>
        <span class="muted" id="favMeta"></span></div>
      ${colSection}
      <div class="grid" id="favGrid">${items.map(card).join('') || emptyHTML}</div>
      <div style="text-align:center;margin-top:24px" id="favMore"></div>
    </div>`;
    paintFavMore();
    paintFavColMore();
    window.scrollTo({ top: restoreScrollY || 0 });
  }

  function paintFavMore() {
    const f = state.fav;
    const meta = $('#favMeta');
    const more = $('#favMore');
    if (!f || !more) return;
    if (meta) meta.textContent = `共 ${f.total} 条，已加载 ${f.items.length} 条`;
    if (f.items.length < f.total) {
      more.innerHTML = '<button class="btn" id="favLoadMore">加载更多</button>';
      $('#favLoadMore').onclick = loadFavMore;
    } else {
      more.innerHTML = '';
    }
  }

  async function loadFavMore() {
    const f = state.fav;
    if (!f || state.loadingMore) return;
    state.loadingMore = true;
    const btn = $('#favLoadMore');
    if (btn) {
      btn.disabled = true;
      btn.textContent = '加载中…';
    }
    try {
      const data = await api('/Items?' + new URLSearchParams({
        Recursive: 'true',
        IsFavorite: 'true',
        IncludeItemTypes: 'Movie,Series,Episode',
        SortBy: 'DateCreated',
        SortOrder: 'Descending',
        Limit: '40',
        StartIndex: String(f.items.length),
      }));
      const newItems = data.Items || [];
      f.items.push(...newItems);
      f.total = data.TotalRecordCount || f.total;
      const grid = $('#favGrid');
      if (grid && newItems.length) {
        if (f.items.length === newItems.length) grid.innerHTML = newItems.map(card).join('');
        else grid.insertAdjacentHTML('beforeend', newItems.map(card).join(''));
      }
    } finally {
      state.loadingMore = false;
      paintFavMore();
    }
  }

  function paintFavColMore() {
    const c = state.favCols;
    const more = $('#favColMore');
    if (!c || !more) return;
    if (c.items.length < c.total) {
      more.innerHTML = '<button class="btn" id="favColLoadMore">加载更多合集</button>';
      $('#favColLoadMore').onclick = loadFavColsMore;
    } else {
      more.innerHTML = '';
    }
  }

  async function loadFavColsMore() {
    const c = state.favCols;
    if (!c || state.loadingMore) return;
    state.loadingMore = true;
    const btn = $('#favColLoadMore');
    if (btn) {
      btn.disabled = true;
      btn.textContent = '加载中…';
    }
    try {
      const data = await api('/Items?' + new URLSearchParams({
        IsFavorite: 'true',
        IncludeItemTypes: 'BoxSet',
        SortBy: 'DateCreated',
        SortOrder: 'Descending',
        Limit: '60',
        StartIndex: String(c.items.length),
      }));
      const newItems = data.Items || [];
      c.items.push(...newItems);
      c.total = data.TotalRecordCount || c.total;
      const grid = $('#favColGrid');
      if (grid && newItems.length) grid.insertAdjacentHTML('beforeend', newItems.map(card).join(''));
    } finally {
      state.loadingMore = false;
      paintFavColMore();
    }
  }

  // ---------- 类型 / 演员浏览 ----------
  async function renderBrowse(kind, value, seq) {
    const params = new URLSearchParams({
      Recursive: 'true',
      IncludeItemTypes: 'Movie,Series',
      Limit: '40',
      StartIndex: '0',
      SortBy: 'DateCreated',
      SortOrder: 'Descending',
    });
    if (kind === 'genre') params.set('Genres', value);
    else params.set('Person', value);

    const data = await api('/Items?' + params);
    if (seq !== undefined && seq !== routeSeq) return;
    state.browse = { kind, value, items: data.Items || [], total: data.TotalRecordCount || 0 };
    const title = kind === 'genre' ? `类型：${value}` : `演员：${value}`;

    view.innerHTML = `<div class="page">
      <div class="page-head"><h1>${esc(title)}</h1>
        <span class="muted">共 ${data.TotalRecordCount || 0} 条</span></div>
      <div class="grid" id="browseGrid">${(data.Items || []).map(card).join('') || '<div class="empty" style="grid-column:1/-1">没有结果</div>'}</div>
      <div style="text-align:center;margin-top:24px" id="browseMore"></div>
    </div>`;
    paintBrowseMore();
    window.scrollTo({ top: restoreScrollY || 0 });
  }

  function paintBrowseMore() {
    const b = state.browse;
    const more = $('#browseMore');
    if (!b || !more) return;
    if (b.items.length < b.total) {
      more.innerHTML = '<button class="btn" id="browseLoadMore">加载更多</button>';
      $('#browseLoadMore').onclick = loadBrowseMore;
    } else {
      more.innerHTML = '';
    }
  }

  async function loadBrowseMore() {
    const b = state.browse;
    if (!b || state.loadingMore) return;
    state.loadingMore = true;
    try {
      const params = new URLSearchParams({
        Recursive: 'true',
        IncludeItemTypes: 'Movie,Series',
        Limit: '40',
        StartIndex: String(b.items.length),
        SortBy: 'DateCreated',
        SortOrder: 'Descending',
      });
      if (b.kind === 'genre') params.set('Genres', b.value);
      else params.set('Person', b.value);

      const data = await api('/Items?' + params);
      b.items.push(...(data.Items || []));
      b.total = data.TotalRecordCount || b.total;
      const grid = $('#browseGrid');
      if (grid) grid.innerHTML = b.items.map(card).join('');
    } finally {
      state.loadingMore = false;
      paintBrowseMore();
    }
  }

  // ---------- 详情 ----------
  // ---------- 媒体信息卡片 ----------
  const STREAM_LANG = {
    chi: '中文', zho: '中文', eng: '英语', jpn: '日语', kor: '韩语', yue: '粤语',
    fre: '法语', fra: '法语', ger: '德语', deu: '德语', spa: '西班牙语',
    ita: '意大利语', por: '葡萄牙语', rus: '俄语', tha: '泰语', vie: '越南语',
    ara: '阿拉伯语', hin: '印地语', und: '未标注',
  };

  function streamCodec(codec) {
    const c = String(codec || '').toLowerCase();
    const map = {
      h264: 'H.264', avc: 'H.264', h265: 'HEVC', hevc: 'HEVC',
      av1: 'AV1', vp9: 'VP9', mpeg2: 'MPEG-2', vc1: 'VC-1',
      eac3: 'EAC3', ac3: 'AC3', aac: 'AAC', dts: 'DTS', truehd: 'TrueHD',
      flac: 'FLAC', opus: 'OPUS', mp3: 'MP3', pcm: 'PCM', lpcm: 'LPCM',
      subrip: 'SUBRIP', srt: 'SUBRIP', ass: 'ASS', ssa: 'SSA',
      pgs: 'PGS', vobsub: 'VOBSUB', mov_text: 'MOV_TEXT', webvtt: 'WEBVTT',
    };
    return map[c] || (c ? c.toUpperCase() : '');
  }

  function streamRange(st) {
    const t = String(st.VideoRangeType || '').toUpperCase();
    if (t.startsWith('DOVI')) return st.VideoDoViTitle || 'Dolby Vision';
    if (t === 'HDR10PLUS' || t === 'HDR10+') return 'HDR10+';
    if (t === 'HDR10') return 'HDR10';
    if (t === 'HLG') return 'HLG';
    const r = String(st.VideoRange || '').toUpperCase();
    if (r === 'DOVI' || r === 'DV') return st.VideoDoViTitle || 'Dolby Vision';
    return r || '';
  }

  function streamLang(code) {
    const c = String(code || '').toLowerCase();
    return STREAM_LANG[c] || code || '';
  }

  function streamBool(v) { return v ? '是' : '否'; }

  function streamBitrate(n) {
    if (!n) return '';
    if (n >= 1e6) return (n / 1e6).toFixed(1).replace(/\.0$/, '') + ' mbps';
    return Math.round(n / 1e3) + ' kbps';
  }

  function streamFrameRate(n) {
    if (!n) return '';
    return Number.isInteger(n) ? String(n) : String(Number(n.toFixed(3)));
  }

  function streamSampleRate(n) {
    if (!n) return '';
    return String(n).replace(/\B(?=(\d{3})+(?!\d))/g, ',') + ' Hz';
  }

  function streamRows(pairs) {
    return pairs.filter(([, v]) => v !== '' && v !== null && v !== undefined)
      .map(([k, v]) => `<div class="stream-row"><span>${esc(k)}</span><b>${esc(String(v))}</b></div>`)
      .join('');
  }

  const STREAM_ICON = {
    Video: '<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.6"><rect x="3" y="5" width="18" height="14" rx="2"/><path d="m10 9 5 3-5 3z"/></svg>',
    Audio: '<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"><path d="M4 10v4M8 7v10M12 5v14M16 8v8M20 10v4"/></svg>',
    Subtitle: '<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.6"><rect x="3" y="5" width="18" height="14" rx="2"/><path d="M6 14h5M13 14h5M6 17h8"/></svg>',
  };

  function streamCard(st) {
    const type = st.Type === 'Audio' ? 'Audio' : (st.Type === 'Subtitle' ? 'Subtitle' : 'Video');
    const label = { Video: '视频', Audio: '音频', Subtitle: '字幕' }[type];
    const title = st.DisplayTitle || st.Title || '';
    let pairs;
    if (type === 'Video') {
      pairs = [
        ['标题', title],
        ['编码器', streamCodec(st.Codec)],
        ['用户配置', st.Profile],
        ['等级', st.Level ? Math.round(st.Level) : ''],
        ['分辨率', st.Width && st.Height ? `${st.Width}×${st.Height}` : ''],
        ['长宽比', st.AspectRatio],
        ['交错', streamBool(st.IsInterlaced)],
        ['帧率', streamFrameRate(st.AverageFrameRate || st.RealFrameRate)],
        ['比特率', streamBitrate(st.BitRate)],
        ['视频范围', streamRange(st)],
        ['位深度', st.BitDepth ? `${st.BitDepth} bit` : ''],
        ['像素格式', st.PixelFormat],
        ['色彩原色', st.ColorPrimaries],
        ['色彩传输', st.ColorTransfer],
      ];
    } else if (type === 'Audio') {
      pairs = [
        ['标题', title],
        ['内嵌标题', st.Title && st.Title !== title ? st.Title : ''],
        ['语言', streamLang(st.Language)],
        ['编码器', streamCodec(st.Codec)],
        ['配置', st.Profile],
        ['布局', st.ChannelLayout],
        ['频道', st.Channels ? `${st.Channels} ch` : ''],
        ['比特率', streamBitrate(st.BitRate)],
        ['采样率', streamSampleRate(st.SampleRate)],
        ['默认', streamBool(st.IsDefault)],
      ];
    } else {
      pairs = [
        ['标题', title],
        ['内嵌标题', st.Title && st.Title !== title ? st.Title : ''],
        ['语言', streamLang(st.Language)],
        ['编码器', streamCodec(st.Codec)],
        ['默认', streamBool(st.IsDefault)],
        ['强制', streamBool(st.IsForced)],
        ['听力障碍', streamBool(st.IsHearingImpaired)],
        ['外部', streamBool(st.IsExternal)],
      ];
    }
    return `<div class="stream-card">
      <div class="stream-card-head"><span class="stream-card-icon">${STREAM_ICON[type]}</span><span>${label}</span></div>
      ${streamRows(pairs)}
    </div>`;
  }

  function mediaStreamCardsHTML(source) {
    if (!source) return '';
    const streams = source.MediaStreams || [];
    const cards = [];
    ['Video', 'Audio', 'Subtitle'].forEach((type) => {
      streams.forEach((st) => { if (st.Type === type) cards.push(streamCard(st)); });
    });
    return cards.length
      ? cards.join('')
      : '<p class="muted">这个片源还没有探测到媒体信息，稍后刷新再看。</p>';
  }

  function mediaInfoSectionHTML(sources) {
    const list = (sources || []).filter((s) => (s.MediaStreams || []).length);
    if (!list.length) return '';
    const picker = list.length > 1 ? `<div class="stream-toolbar">
      <span class="muted">片源</span>
      <select id="mediaInfoSource">${list.map((s, i) =>
        `<option value="${i}">${esc(s.Name || ('片源 ' + (i + 1)))}</option>`).join('')}</select>
    </div>` : '';
    return `<section class="detail-section" id="mediaInfoSection">
      <h2>媒体信息</h2>
      ${picker}
      <div class="stream-carousel">
        <button type="button" class="stream-nav stream-prev" id="streamPrev" aria-label="上一张">‹</button>
        <div id="streamCards" class="stream-cards">${mediaStreamCardsHTML(list[0])}</div>
        <button type="button" class="stream-nav stream-next" id="streamNext" aria-label="下一张">›</button>
      </div>
    </section>`;
  }

  function setupStreamCarousel() {
    const track = $('#streamCards');
    const prev = $('#streamPrev');
    const next = $('#streamNext');
    if (!track || !prev || !next) return null;
    const update = () => {
      const canScroll = track.scrollWidth > track.clientWidth + 2;
      prev.classList.toggle('hidden', !canScroll || track.scrollLeft <= 2);
      next.classList.toggle('hidden', !canScroll ||
        track.scrollLeft >= track.scrollWidth - track.clientWidth - 2);
    };
    const step = () => Math.max(260, Math.floor(track.clientWidth * .8));
    prev.onclick = () => track.scrollBy({ left: -step(), behavior: scrollBehavior() });
    next.onclick = () => track.scrollBy({ left: step(), behavior: scrollBehavior() });
    track.onscroll = update;
    requestAnimationFrame(update);
    return update;
  }

  function setupMediaInfo(sources) {
    const sel = $('#mediaInfoSource');
    const box = $('#streamCards');
    if (!box) return;
    const update = setupStreamCarousel();
    if (!sel) return;
    const list = (sources || []).filter((s) => (s.MediaStreams || []).length);
    sel.onchange = () => {
      const s = list[parseInt(sel.value, 10)] || list[0];
      box.innerHTML = mediaStreamCardsHTML(s);
      box.scrollLeft = 0;
      if (update) requestAnimationFrame(update);
    };
  }

  async function renderItem(id, seq) {
    const it = await api('/Items/' + encodeURIComponent(id));
    const ud = it.UserData || {};
    const playable = it.Type === 'Movie' || it.Type === 'Episode';
    const isAdmin = !!(state.user && state.user.Policy && state.user.Policy.IsAdministrator);
    const canIdentify = isAdmin && (it.Type === 'Movie' || it.Type === 'Series');
    const canCover = canIdentify;

    // 相似推荐和季/集查询互不依赖，先发出去并行跑，别串在详情页瀑布末尾。
    const similarPromise = ['Movie', 'Series', 'Episode', 'Season'].includes(it.Type)
      ? api(`/Items/${encodeURIComponent(id)}/Similar?Limit=12`).catch(() => ({ Items: [] }))
      : Promise.resolve({ Items: [] });
    // 电影详情展示「所属合集」入口（合集开关关闭时接口返回空）。
    const collectionsPromise = it.Type === 'Movie' && state.ui.collectionsEnabled
      ? api(`/Items/${encodeURIComponent(id)}/Collections`).catch(() => ({ Items: [] }))
      : Promise.resolve({ Items: [] });

    let childrenHTML = '';
    let nextItem = null;
    let isContinue = false;
    if (it.Type === 'BoxSet') {
      // 合集成员：按上映日期升序（服务端已排序）。
      const members = await api('/Items?' + new URLSearchParams({
        ParentId: id, Recursive: 'true', Limit: '300',
      }));
      const list = members.Items || [];
      childrenHTML = `<section class="detail-section">
        <h2>合集影片${list.length ? ` · ${list.length} 部` : ''}</h2>
        ${list.length
          ? `<div class="pgrid">${list.map(card).join('')}</div>`
          : '<div class="empty">合集里还没有影片</div>'}
      </section>`;
    } else if (it.Type === 'Series') {
      const [seasons, nextUp, mode] = await Promise.all([
        api(`/Shows/${encodeURIComponent(id)}/Seasons`),
        api(`/Shows/NextUp?SeriesId=${encodeURIComponent(id)}&Limit=1&EnableResumable=true`),
        seriesViewMode(it.ParentId || ''),
      ]);
      const seasonItems = seasons.Items || [];
      childrenHTML = mode === 'episodes'
        ? await allEpisodesSection(it, seasonItems)
        : seasonsSection(seasonItems);
      nextItem = (nextUp.Items || [])[0] || null;
      isContinue = !!nextItem;
      if (!nextItem) {
        // 没看过：回退到第一季第一集，提供「开始观看」。
        // 全部集数模式已经拉过整部剧，直接复用，不再多打一次接口。
        if (mode === 'episodes') {
          nextItem = (state.allEpisodes && state.allEpisodes.items[0]) || null;
        } else {
          const firstSeason = seasonItems[0];
          if (firstSeason) {
            const eps = await api(`/Shows/${encodeURIComponent(id)}/Episodes?SeasonId=${encodeURIComponent(firstSeason.Id)}&Limit=500`);
            nextItem = (eps.Items || [])[0] || null;
          }
        }
      }
    } else if (it.Type === 'Season') {
      const eps = await api(`/Shows/${encodeURIComponent(it.SeriesId)}/Episodes?SeasonId=${encodeURIComponent(it.Id)}&Limit=500`);
      childrenHTML = episodeSection(eps.Items || [], seasonEpisodeSub(it));
    } else if (it.Type === 'Episode' && it.SeriesId) {
      // NextUp 直接给出「下一集未看」，比拉整部剧所有集再排序便宜得多，
      // 长剧也不会因为服务端默认分页截断而找不到下一集。
      const nextUp = await api(`/Shows/NextUp?SeriesId=${encodeURIComponent(it.SeriesId)}&Limit=3&EnableResumable=true`)
        .catch(() => ({ Items: [] }));
      nextItem = (nextUp.Items || []).find((e) => e.Id !== it.Id) || null;
    }

    // 同上：有 backdrop 用宽图，没有就用海报 + CSS 模糊暗化兜底。
    const hasBackdrop = !!(it.BackdropImageTags && it.BackdropImageTags.length);
    const bg = hasBackdrop ? imageUrl(it, 'Backdrop') : imageUrl(it);
    const poster = imageUrl(it);
    const logo = imageUrl(it, 'Logo');
    const overview = it.Overview || '';
    const overviewLong = overview.length > 260;
    const typeLabel = TYPE[it.Type] || it.Type;
    const meta = [
      it.ProductionYear ? `<span>${it.ProductionYear}</span>` : '',
      typeLabel ? `<span>${esc(typeLabel)}</span>` : '',
      it.Type === 'BoxSet' && it.ChildCount ? `<span>${it.ChildCount} 部</span>` : '',
      it.CommunityRating ? `<span class="star">★ ${it.CommunityRating.toFixed(1)}</span>` : '',
      it.RunTimeTicks ? `<span>${fmtMinutes(it.RunTimeTicks)}</span>` : '',
      it.OfficialRating ? `<span>${esc(it.OfficialRating)}</span>` : '',
    ].filter(Boolean).join('<span class="dot"></span>');
    const progress = ud.Played
      ? '<span class="badge ok">已看</span>'
      : ud.PlaybackPositionTicks ? `<span class="badge warn">看到 ${fmtMinutes(ud.PlaybackPositionTicks)}</span>` : '';

    const genres = (it.Genres || []).map((g) =>
      `<a class="genre" href="#/genre/${encodeURIComponent(g)}">${esc(g)}</a>`).join('');
    const people = it.People || [];
    const directors = people.filter((p) => p.Type === 'Director').slice(0, 2).map((p) => p.Name).join(' / ');
    const cast = people.filter((p) => p.Type !== 'Director').slice(0, 12).map((p) =>
      `<li><a class="cast-name" href="#/person/${encodeURIComponent(p.Name)}">${esc(p.Name)}${p.Role ? `<em>${esc(p.Role)}</em>` : ''}</a></li>`).join('');
    const original = it.OriginalTitle && it.OriginalTitle !== it.Name
      ? `<p class="orig">${esc(it.OriginalTitle)}</p>` : '';

    const parents = [];
    if (it.SeriesId) parents.push(`<a class="btn" href="#/item/${encodeURIComponent(it.SeriesId)}">所属剧集</a>`);
    if (it.SeasonId) parents.push(`<a class="btn" href="#/item/${encodeURIComponent(it.SeasonId)}">所属季</a>`);
    if (it.Type === 'Movie') {
      const cols = ((await collectionsPromise).Items || []).slice(0, 3);
      cols.forEach((c) => parents.push(`<a class="btn" href="#/item/${encodeURIComponent(c.Id)}">合集 · ${esc(c.Name)}</a>`));
    }

    const similarItems = (await similarPromise).Items || [];
    const isBoxSet = it.Type === 'BoxSet';

    const sources = it.MediaSources || [];
    const curPlayer = store.get('lime.localPlayer.v2') || 'potplayer';
    const sourceHTML = sources.length ? `<section class="detail-section">
      <h2>片源</h2>
      <div class="source-toolbar">
        <span class="badge">本地播放器</span>
        <select id="localPlayer">${LOCAL_PLAYERS.map(([k, l]) =>
          `<option value="${k}" ${curPlayer === k ? 'selected' : ''}>${l}</option>`).join('')}</select>
      </div>
      <div class="sources">${sources.map((s) => {
        const subs = (s.MediaStreams || []).filter((m) => m.Type === 'Subtitle').length;
        return `
        <div class="source-row">
          <div class="path" title="${esc(s.Path)}"><b>${esc(s.Name || 'Default')}</b><span class="path-url">${esc(s.Path)}</span></div>
          <span class="badge">${esc(s.Container || '—')}</span>
          ${subs ? `<span class="badge">${subs} 字幕</span>` : ''}
          <button class="btn primary" data-local="${esc(s.Id)}" data-item="${esc(it.Id)}">播放</button>
          <button class="btn" data-playlist="${esc(s.Id)}" data-item="${esc(it.Id)}">播放列表</button>
          <button class="btn" data-copy="${esc(s.Path)}">复制直链</button>
          <button class="btn" data-play="${esc(s.Path)}" data-container="${esc(s.Container)}">网页播放</button>
        </div>`;
      }).join('')}
      </div></section>` : '';

    // 简介下方的硬信息栏：只用真实字段，取不到就不显示。
    const facts = [];
    if (directors) facts.push(['导演', directors]);
    if (it.PremiereDate) facts.push(['首播', it.PremiereDate.slice(0, 10)]);
    if (it.RunTimeTicks) facts.push(['片长', fmtMinutes(it.RunTimeTicks)]);
    if (sources.length) facts.push(['片源', `${sources.length} 个 · ${sources[0].Container || '—'}`]);
    try {
      const host = sources[0] && sources[0].Path ? new URL(sources[0].Path).hostname.replace(/^www\./, '') : '';
      if (host) facts.push(['来源', host]);
    } catch (e) {}
    const factsHTML = facts.length
      ? `<div class="facts">${facts.map(([k, v]) => `<div class="fact">${esc(k)}<b>${esc(v)}</b></div>`).join('')}</div>`
      : '';

    if (seq !== undefined && seq !== routeSeq) return;
    view.innerHTML = `
      <div class="detail-view ambient-view">
      ${bg ? `<div class="ambient-layer" aria-hidden="true" style="background-image:url('${esc(bg)}')"></div>` : ''}
      <section class="detail-hero${hasBackdrop ? '' : ' no-backdrop'}">
        ${bg ? `<div class="detail-bg" style="background-image:url('${esc(bg)}')"></div>` : ''}
        <div class="detail-fog"></div>
        <button class="btn ghost back-btn" id="backBtn">← 返回</button>
        <div class="detail-layout">
          <div class="detail-poster">${poster ? `<img src="${esc(poster)}" alt="">` : ''}</div>
          <div class="detail-info">
            ${logo ? `<img class="detail-logo" src="${esc(logo)}" alt="">` : ''}
            <h1>${esc(it.Name)}</h1>
            ${original}
            <div class="meta">${meta}${progress ? `<span class="dot"></span>${progress}` : ''}${ud.IsFavorite ? '<span class="dot"></span><span class="badge">★ 收藏</span>' : ''}</div>
            ${collectionStats(it)}
            ${genres ? `<div class="genre-row">${genres}</div>` : ''}
            <div class="detail-actions">
              ${playable ? `<button class="btn primary" id="playBtn">${ud.PlaybackPositionTicks ? '继续观看' : '开始观看'}</button>` : ''}
              ${nextItem ? `<button class="btn ${playable ? '' : 'primary'}" id="nextBtn">${it.Type === 'Series' ? (isContinue ? '继续观看' : '开始观看') : '下一集'} ${epLabel(nextItem)}</button>` : ''}
              ${isBoxSet ? '' : `<button class="btn" id="playedBtn">${ud.Played ? '标记未看' : '标记已看'}</button>`}
              <button class="btn" id="favBtn">${ud.IsFavorite ? '取消收藏' : '加入收藏'}</button>
              ${playable ? '<button class="btn" id="togetherBtn">一起看</button>' : ''}
              ${isBoxSet ? '' : '<button class="btn" id="shareBtn">分享</button>'}
              ${canIdentify ? '<button class="btn" id="identifyBtn">手动识别</button>' : ''}
              ${canCover ? '<button class="btn" id="coverBtn">更换封面</button>' : ''}
              ${isAdmin && !isBoxSet ? '<button class="btn danger" id="deleteBtn">从库中移除</button>' : ''}
              ${parents.join('')}
            </div>
          </div>
        </div>
      </section>
      <div class="detail-body">
        ${overview ? `<section class="detail-section">
          <h2>简介</h2>
          <p class="prose${overviewLong ? ' clamped' : ''}" id="overviewText">${esc(overview)}</p>
          ${overviewLong ? '<button type="button" class="overview-toggle" id="overviewToggle">展开简介</button>' : ''}
          ${factsHTML}
        </section>` : ''}
        ${cast ? `<section class="detail-section"><h2>演员</h2><ul class="cast">${cast}</ul></section>` : ''}
        ${sourceHTML}
        ${mediaInfoSectionHTML(sources)}
        ${childrenHTML}
        ${similarItems.length ? `<section class="detail-section">
          <h2>相似推荐</h2>
          <div class="pgrid">${similarItems.map(card).join('')}</div>
        </section>` : ''}
      </div>
      </div>`;

    setupMediaInfo(sources);
    setupAmbientMotion();
    if (playable) $('#playBtn').onclick = () => playItem(it);
    if (nextItem) $('#nextBtn').onclick = () => playById(nextItem.Id);
    const ovBtn = $('#overviewToggle');
    if (ovBtn) {
      ovBtn.onclick = () => {
        const ov = $('#overviewText');
        if (!ov) return;
        const clamped = ov.classList.toggle('clamped');
        ovBtn.textContent = clamped ? '展开简介' : '收起简介';
      };
    }
    if (!isBoxSet) $('#playedBtn').onclick = () => togglePlayed(it, ud);
    $('#favBtn').onclick = () => toggleFavorite(it, ud);
    if (canIdentify) $('#identifyBtn').onclick = () => openIdentify(it);
    if (canCover) $('#coverBtn').onclick = () => openCoverDialog(it);
    const togetherBtn = $('#togetherBtn');
    if (togetherBtn) togetherBtn.onclick = () => startTogether(it);
    const shareBtn = $('#shareBtn');
    if (shareBtn) shareBtn.onclick = () => shareItem(it);
    if (isAdmin && !isBoxSet) $('#deleteBtn').onclick = () => deleteEntry(it);
    $('#backBtn').onclick = () => history.back();

    // 桌面端让详情大图垫到顶栏下面：首屏顶栏透明，滚过 40px 变回玻璃。
    if (window.matchMedia('(min-width: 721px)').matches) {
      const onScroll = () => app.classList.toggle('hero-top', window.scrollY < 40);
      window.addEventListener('scroll', onScroll, { passive: true });
      heroMotionCleanup = () => window.removeEventListener('scroll', onScroll);
      onScroll();
      requestAnimationFrame(onScroll);
    }

    const playerSel = $('#localPlayer');
    if (playerSel) {
      playerSel.onchange = () => store.set('lime.localPlayer.v2', playerSel.value);
    }
    view.querySelectorAll('[data-copy]').forEach((b) => {
      b.onclick = () => copyText(b.dataset.copy);
    });
    view.querySelectorAll('[data-local]').forEach((b) => {
      b.onclick = () => playLocal(b.dataset.item, b.dataset.local);
    });
    view.querySelectorAll('[data-playlist]').forEach((b) => {
      b.onclick = () => playPlaylist(b.dataset.item, b.dataset.playlist);
    });
    view.querySelectorAll('[data-play]').forEach((b) => {
      b.onclick = () => {
        const idx = sources.findIndex((s) => s.Path === b.dataset.play);
        const src = idx >= 0 ? sources[idx] : null;
        playSource(it, b.dataset.play, b.dataset.container,
          ud.PlaybackPositionTicks || 0, src ? src.MediaStreams : [], sources, idx);
      };
    });
    bindEpisodeSection(view);
    window.scrollTo({ top: restoreScrollY || 0 });
  }

  // 手动识别：搜索 TMDB，选中后改 ID 并重新刮削。
  function openIdentify(it) {
    const kind = it.Type === 'Movie' ? 'movie' : 'series';
    const overlay = document.createElement('div');
    overlay.className = 'identify-overlay';
    overlay.innerHTML = `
      <div class="identify-card">
        <div class="identify-head">
          <h2>手动识别 · ${esc(it.Name)}</h2>
          <button class="btn ghost" data-close>关闭</button>
        </div>
        <div class="identify-row">
          <input id="identifyQuery" placeholder="输入片名搜索 TMDB" value="${esc(it.Name)}">
          <input id="identifyYear" placeholder="年份（可选）" style="max-width:120px" value="${it.ProductionYear || ''}">
          <button class="btn primary" id="identifySearchBtn">搜索</button>
        </div>
        <div class="identify-row">
          <input id="identifyTmdb" placeholder="或直接输入 TMDB ID" style="max-width:220px" inputmode="numeric">
          <button class="btn" id="identifyUseBtn">使用这个 ID</button>
        </div>
        <div class="identify-results" id="identifyResults">
          <div class="identify-empty">输入片名后点搜索，选中正确的结果即可重新刮削。</div>
        </div>
      </div>`;
    document.body.appendChild(overlay);

    const close = () => {
      overlay.remove();
      document.removeEventListener('keydown', onKey);
    };
    const onKey = (e) => { if (e.key === 'Escape') close(); };
    document.addEventListener('keydown', onKey);
    overlay.addEventListener('click', (e) => { if (e.target === overlay) close(); });
    overlay.querySelector('[data-close]').onclick = close;

    const results = overlay.querySelector('#identifyResults');
    const query = overlay.querySelector('#identifyQuery');
    const year = overlay.querySelector('#identifyYear');

    const doSearch = async () => {
      const q = query.value.trim();
      if (!q) return toast('请输入片名', true);
      results.innerHTML = '<div class="identify-empty">搜索中…</div>';
      try {
        const data = await api(`/web/api/identify/search?type=${kind}` +
          `&query=${encodeURIComponent(q)}&year=${encodeURIComponent(year.value.trim())}`);
        const list = data.Results || [];
        if (!list.length) {
          results.innerHTML = '<div class="identify-empty">没有找到匹配结果。</div>';
          return;
        }
        results.innerHTML = list.map((r) => `
          <div class="identify-result">
            ${r.PosterUrl ? `<img src="${esc(r.PosterUrl)}" alt="" loading="lazy">` : ''}
            <div class="identify-meta">
              <div class="identify-title">${esc(r.Title)}
                ${r.Year ? `<span class="badge">${r.Year}</span>` : ''}
                ${r.Rating ? `<span class="badge">★ ${r.Rating.toFixed(1)}</span>` : ''}
              </div>
              ${r.OriginalTitle && r.OriginalTitle !== r.Title
                ? `<div class="identify-original">${esc(r.OriginalTitle)}</div>` : ''}
              ${r.Overview ? `<div class="identify-ov">${esc(r.Overview)}</div>` : ''}
            </div>
            <button class="btn primary" data-tmdb="${esc(r.TmdbId)}">使用</button>
          </div>`).join('');
        results.querySelectorAll('[data-tmdb]').forEach((b) => {
          b.onclick = () => applyIdentify(it, b.dataset.tmdb, close);
        });
      } catch (e) {
        results.innerHTML = `<div class="identify-empty">${esc(e.message)}</div>`;
      }
    };

    overlay.querySelector('#identifySearchBtn').onclick = doSearch;
    query.addEventListener('keydown', (e) => { if (e.key === 'Enter') doSearch(); });
    overlay.querySelector('#identifyUseBtn').onclick = () => {
      const id = overlay.querySelector('#identifyTmdb').value.trim();
      if (!id) return toast('请输入 TMDB ID', true);
      applyIdentify(it, id, close);
    };
    query.focus();
    query.select();
  }

  // 更换封面：管理员给电影/剧集上传自定义竖版封面/背景图，或恢复 TMDB 默认图。
  // 上传走标准写回接口（服务端置锁并级联剧集的季/单集继承图），换图后 ImageTag 变客户端自动刷新。
  function openCoverDialog(it) {
    const overlay = document.createElement('div');
    overlay.className = 'identify-overlay';
    overlay.innerHTML = `
      <div class="identify-card cover-card">
        <div class="identify-head">
          <h2>更换封面 · ${esc(it.Name)}</h2>
          <button class="btn ghost" data-close>关闭</button>
        </div>
        <div class="cover-body" id="coverBody"><div class="identify-empty">加载中…</div></div>
      </div>`;
    document.body.appendChild(overlay);
    let changed = false;
    const close = () => {
      overlay.remove();
      document.removeEventListener('keydown', onKey);
      if (changed) route();
    };
    const onKey = (e) => { if (e.key === 'Escape') close(); };
    document.addEventListener('keydown', onKey);
    overlay.addEventListener('click', (e) => { if (e.target === overlay) close(); });
    overlay.querySelector('[data-close]').onclick = close;
    const body = overlay.querySelector('#coverBody');

    const SOURCE_LABEL = { custom: '自定义', tmdb: 'TMDB 自动', local: '本地海报', none: '无图' };
    const rowsOf = (st) => [
      { kind: 'poster', label: '竖版封面', thumbClass: '',
        hint: '2:3 竖图，用于海报卡片。支持 JPG / PNG / WebP / GIF，最大 64MB。',
        url: st.PosterUrl, locked: st.PosterLocked, source: st.PosterSource },
      { kind: 'backdrop', label: '背景图', thumbClass: ' wide',
        hint: '16:9 横图，用于详情页大图。',
        url: st.BackdropUrl, locked: st.BackdropLocked, source: st.BackdropSource },
    ];

    const render = (st) => {
      body.innerHTML = rowsOf(st).map((r) => `
        <div class="cover-row">
          <div class="cover-thumb${r.thumbClass}">${r.url
            ? `<img src="${esc(r.url)}" alt="" decoding="async">` : '<span>暂无</span>'}</div>
          <div class="cover-meta">
            <div class="cover-title">${r.label}
              <span class="badge${r.locked ? ' ok' : ''}">${SOURCE_LABEL[r.source] || r.source || ''}</span>
            </div>
            <div class="muted cover-hint">${r.hint}</div>
            <div class="cover-actions">
              <input type="file" accept="image/jpeg,image/png,image/webp,image/gif" hidden data-file="${r.kind}">
              <button class="btn primary" data-pick="${r.kind}">上传${r.kind === 'poster' ? '封面' : '背景图'}</button>
              ${r.locked && st.CanReset ? `<button class="btn" data-reset="${r.kind}">恢复默认</button>` : ''}
            </div>
          </div>
        </div>`).join('') + (st.CanReset ? '' :
        `<div class="cover-hint muted">${st.TmdbId ? '未配置 TMDB Key' : '该条目没有 TMDB ID'}，恢复默认不可用；上传自定义封面不受影响。</div>`);

      body.querySelectorAll('[data-pick]').forEach((btn) => {
        btn.onclick = () => {
          const input = body.querySelector(`[data-file="${btn.dataset.pick}"]`);
          if (input) input.click();
        };
      });
      body.querySelectorAll('[data-file]').forEach((input) => {
        input.onchange = async () => {
          const file = input.files && input.files[0];
          if (!file) return;
          if (file.size > 64 * 1024 * 1024) {
            input.value = '';
            return toast('图片太大（上限 64MB）', true);
          }
          const kind = input.dataset.file;
          const imageType = kind === 'backdrop' ? 'Backdrop' : 'Primary';
          try {
            const fd = new FormData();
            fd.append('file', file);
            const res = await fetch(`/Items/${encodeURIComponent(it.Id)}/Images/${imageType}`, {
              method: 'POST',
              headers: { 'X-Emby-Token': state.token },
              body: fd,
            });
            if (res.status === 401) { logout(); throw new Error('登录已失效'); }
            if (!res.ok) throw new Error((await res.text().catch(() => '')) || `上传失败（${res.status}）`);
            changed = true;
            close();
            toast(kind === 'poster' ? '封面已更新' : '背景图已更新');
          } catch (e) {
            input.value = '';
            toast(e.message || '上传失败', true);
          }
        };
      });
      body.querySelectorAll('[data-reset]').forEach((btn) => {
        btn.onclick = async () => {
          btn.disabled = true;
          try {
            const next = await api(`/web/api/covers/${encodeURIComponent(it.Id)}/reset?kind=${btn.dataset.reset}`, { method: 'POST' });
            changed = true;
            render(next);
            toast(btn.dataset.reset === 'poster' ? '已恢复默认封面' : '已恢复默认背景图');
          } catch (e) {
            btn.disabled = false;
            toast(e.message || '恢复失败', true);
          }
        };
      });
    };

    api(`/web/api/covers/${encodeURIComponent(it.Id)}`)
      .then(render)
      .catch((e) => { body.innerHTML = `<div class="identify-empty">${esc(e.message)}</div>`; });
  }

  async function applyIdentify(it, tmdbId, close) {
    try {
      await api('/web/api/identify', {
        method: 'POST',
        body: JSON.stringify({ ItemId: it.Id, TmdbId: String(tmdbId) }),
      });
      close();
      toast('已提交识别，正在重新刮削…');
      setTimeout(() => route(), 5000);
    } catch (e) {
      toast(e.message, true);
    }
  }

  // 运维面板里配置的剧集默认视图（可按媒体库覆盖）；按库缓存，改设置需要刷新页面。
  const seriesViewCache = { __proto__: null };
  async function seriesViewMode(libraryId) {
    const key = libraryId || '';
    if (Object.prototype.hasOwnProperty.call(seriesViewCache, key)) return seriesViewCache[key];
    try {
      const qs = key ? '?libraryId=' + encodeURIComponent(key) : '';
      const cfg = await api('/web/api/ui-config' + qs, { cache: 'no-store' });
      seriesViewCache[key] = cfg && cfg.SeriesView === 'episodes' ? 'episodes' : 'seasons';
    } catch (e) {
      return 'seasons';
    }
    return seriesViewCache[key];
  }

  // 「24 集 · 还剩 5 集未看」，Series / Season 的聚合角标共用。
  function aggregateSub(it) {
    if (!it) return '';
    const total = it.Type === 'Season'
      ? (it.RecursiveItemCount || it.ChildCount || 0)
      : (it.ChildCount || 0);
    const ud = it.UserData || {};
    const unplayed = typeof ud.UnplayedItemCount === 'number' ? ud.UnplayedItemCount : null;
    const bits = [];
    if (total) bits.push(`${total} 集`);
    if (unplayed === 0 && total) bits.push('已看完');
    else if (unplayed > 0) bits.push(`还剩 ${unplayed} 集未看`);
    return bits.join(' · ');
  }

  // 详情页标题下的总集数统计。
  function collectionStats(it) {
    if (it.Type !== 'Series' && it.Type !== 'Season') return '';
    const seasons = it.Type === 'Series' ? (it.ChildCount || 0) : 0;
    const total = it.Type === 'Series'
      ? (it.RecursiveItemCount || 0)
      : (it.RecursiveItemCount || it.ChildCount || 0);
    if (!seasons && !total) return '';
    const ud = it.UserData || {};
    const unplayed = typeof ud.UnplayedItemCount === 'number' ? ud.UnplayedItemCount : null;
    const bits = [];
    if (seasons) bits.push(`共 ${seasons} 季`);
    if (total) bits.push(`共 ${total} 集`);
    if (unplayed === 0 && total) bits.push('已全部看完');
    else if (unplayed > 0) bits.push(`还有 ${unplayed} 集未看`);
    return `<div class="collection-stats">${bits.join('<span class="dot"></span>')}</div>`;
  }

  function seasonEpisodeSub(season) {
    const sub = aggregateSub(season);
    return sub || '';
  }

  // 剧集详情里的季列表：按选集行的样式排，点进去看这一季的单集。
  function seasonsSection(items) {
    if (!items.length) return '';
    const rows = items.map((s) => {
      const no = s.IndexNumber != null
        ? (s.IndexNumber === 0 ? 'SP' : String(s.IndexNumber).padStart(2, '0'))
        : '';
      const count = aggregateSub(s);
      return `<div class="ep" data-episode="${esc(s.Id)}">
        <span class="ep-no">${no}</span>
        <span class="ep-name">${esc(s.Name)}${count ? `<small>${esc(count)}</small>` : ''}</span>
        <span class="ep-state"></span>
        <span class="ep-time"></span>
      </div>`;
    }).join('');
    return `<section class="detail-section">
      <h2>季</h2>
      <div class="eps">${rows}</div>
    </section>`;
  }

  function episodeRow(e) {
    const ud = e.UserData || {};
    const pct = Math.min(100, Math.max(0, ud.PlayedPercentage || 0));
    const playing = !ud.Played && pct > 0;
    const no = e.IndexNumber != null ? String(e.IndexNumber).padStart(2, '0') : '';
    const state = ud.Played ? '已看' : (playing ? '播放中' : '');
    const sub = playing ? `<small>看到 ${fmtMinutes(ud.PlaybackPositionTicks || 0)}</small>` : '';
    const bar = playing ? `<span class="ep-bar" aria-hidden="true"><i style="width:${pct}%"></i></span>` : '';
    return `<div class="ep" data-episode="${esc(e.Id)}">
      <span class="ep-no">${no}</span>
      <span class="ep-name">${esc(e.Name)}${sub}${bar}</span>
      <span class="ep-state${ud.Played ? ' done' : ''}">${state}</span>
      <span class="ep-time">${e.RunTimeTicks ? fmtMinutes(e.RunTimeTicks) : ''}</span>
    </div>`;
  }

  function episodeSection(items, sub) {
    if (!items.length) return '';
    const label = sub || `${items.length} 集`;
    return `<section class="detail-section">
      <h2>选集 <span class="section-sub">${esc(label)}</span></h2>
      <div class="eps">${items.map(episodeRow).join('')}</div>
    </section>`;
  }

  // ---------- 剧集详情：全部集数 ----------
  const EPISODE_PAGE = 300;

  async function allEpisodesSection(series, seasons) {
    const data = await api(
      `/Shows/${encodeURIComponent(series.Id)}/Episodes?Limit=${EPISODE_PAGE}&StartIndex=0`);
    const items = data.Items || [];
    state.allEpisodes = {
      seriesId: series.Id,
      items,
      total: data.TotalRecordCount || series.RecursiveItemCount || items.length,
      seasons: seasons || [],
      loading: false,
    };
    return renderAllEpisodes(state.allEpisodes);
  }

  function renderAllEpisodes(b) {
    if (!b || !b.items.length) return '';
    const groups = new Map();
    b.items.forEach((e) => {
      const no = e.ParentIndexNumber == null ? -1 : e.ParentIndexNumber;
      if (!groups.has(no)) groups.set(no, []);
      groups.get(no).push(e);
    });
    const infoByNo = new Map((b.seasons || []).map((s) =>
      [s.IndexNumber == null ? -1 : s.IndexNumber, s]));
    const groupsHTML = Array.from(groups.keys()).sort((x, y) => x - y).map((no) => {
      const info = infoByNo.get(no);
      const sub = aggregateSub(info) || `${groups.get(no).length} 集`;
      const label = no < 0 ? '其他' : (no === 0 ? '特别篇' : `第 ${no} 季`);
      return `<div class="season-group">
        <h3 class="season-head">${esc(label)}<span class="section-sub">${esc(sub)}</span></h3>
        <div class="eps">${groups.get(no).map(episodeRow).join('')}</div>
      </div>`;
    }).join('');
    const more = b.items.length < b.total
      ? `<div class="more-wrap"><button class="btn" id="epsMore">加载更多（已加载 ${b.items.length}/${b.total}）</button></div>`
      : '';
    return `<section class="detail-section" data-all-eps>
      <h2>全部集数 <span class="section-sub">共 ${b.total} 集</span></h2>
      ${groupsHTML}${more}
    </section>`;
  }

  function bindEpisodeSection(root) {
    root.querySelectorAll('[data-episode]').forEach((el) => {
      el.onclick = () => { location.hash = `#/item/${encodeURIComponent(el.dataset.episode)}`; };
    });
    const more = root.querySelector('#epsMore');
    if (more) more.onclick = () => loadMoreAllEpisodes(root);
  }

  async function loadMoreAllEpisodes(sectionEl) {
    const b = state.allEpisodes;
    if (!b || b.loading) return;
    b.loading = true;
    const btn = sectionEl.querySelector('#epsMore');
    if (btn) { btn.disabled = true; btn.textContent = '加载中…'; }
    let data;
    try {
      data = await api(`/Shows/${encodeURIComponent(b.seriesId)}/Episodes` +
        `?Limit=${EPISODE_PAGE}&StartIndex=${b.items.length}`);
    } catch (e) {
      if (btn) { btn.disabled = false; btn.textContent = '加载失败，点此重试'; }
      b.loading = false;
      return;
    }
    b.items.push(...(data.Items || []));
    if (data.TotalRecordCount) b.total = data.TotalRecordCount;
    b.loading = false;
    // 重渲染整段：新集可能属于后面的季，直接复用分组逻辑最稳。
    const wrap = document.createElement('div');
    wrap.innerHTML = renderAllEpisodes(b);
    const fresh = wrap.firstElementChild;
    if (!fresh) return;
    sectionEl.replaceWith(fresh);
    bindEpisodeSection(fresh);
  }

  // ---------- 操作 ----------
  async function togglePlayed(it, ud) {
    const id = encodeURIComponent(it.Id);
    const on = !!ud.Played;
    await api(`/Users/${state.user.Id}/PlayedItems/${id}`, { method: on ? 'DELETE' : 'POST' });
    toast(on ? '已标记为未看' : '已标记为已看');
    await route();
  }

  async function toggleFavorite(it, ud) {
    const id = encodeURIComponent(it.Id);
    const on = !!ud.IsFavorite;
    await api(`/Users/${state.user.Id}/FavoriteItems/${id}`, { method: on ? 'DELETE' : 'POST' });
    toast(on ? '已取消收藏' : '已收藏');
    await route();
  }

  async function deleteEntry(it) {
    const type = it.Type || '';
    const scope = type === 'Series'
      ? '整部剧的所有季和单集'
      : type === 'Season'
        ? '整季的所有单集'
        : '该条目';
    if (!confirm(`确定从 LiMe 删除「${it.Name}」？\n将删除${scope}。\n\n只删除 LiMe 条目，不会删除 STRM/网盘文件；下次扫描会重新识别入库。`)) return;
    await api('/web/api/items/' + encodeURIComponent(it.Id), { method: 'DELETE' });
    toast('已从 LiMe 删除');
    if (history.length > 1) history.back();
    else location.hash = '#/';
  }

  async function copyText(text) {
    try {
      await navigator.clipboard.writeText(text);
    } catch (e) {
      const ta = document.createElement('textarea');
      ta.value = text;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      document.execCommand('copy');
      ta.remove();
    }
    toast('已复制直链');
  }

  // ---------- 播放 ----------
  let session = null;

  async function playById(id) {
    const it = await api('/Items/' + encodeURIComponent(id));
    await playItem(it);
  }

  // 手机/平板浏览器没有 PotPlayer 协议处理器，主「播放」直接进内置
  // 播放器；桌面端仍默认唤起本地播放器。
  function preferInternalPlayer() {
    return /Mobi|Android|iPhone|iPad|iPod/i.test(navigator.userAgent);
  }

  async function playItem(it) {
    if (!it.MediaSources || !it.MediaSources.length) {
      const full = await api('/Items/' + encodeURIComponent(it.Id));
      it = full;
    }
    const src = (it.MediaSources || [])[0];
    if (!src) return toast('没有片源', true);
    if (preferInternalPlayer()) {
      return playSource(it, src.DirectStreamUrl || src.Path, src.Container,
        0, src.MediaStreams || [], it.MediaSources || [], 0);
    }
    return playLocal(it.Id, src.Id);
  }

  // 唤起系统播放器。默认 PotPlayer，选择记在这台设备。
  async function playLocal(itemId, sourceId) {
    const player = store.get('lime.localPlayer.v2') || 'potplayer';
    let path = `/web/api/play-target?itemId=${encodeURIComponent(itemId)}` +
      `&player=${encodeURIComponent(player)}`;
    if (sourceId) path += `&sourceId=${encodeURIComponent(sourceId)}`;
    const r = await api(path);
    location.href = r.ProtocolUrl;
    setTimeout(() => toast(`正在用 ${r.PlayerLabel} 打开；没反应就用「播放列表」`), 1200);
  }

  async function playPlaylist(itemId, sourceId) {
    const player = store.get('lime.localPlayer.v2') || 'potplayer';
    const r = await api(`/web/api/play-target?itemId=${encodeURIComponent(itemId)}` +
      `&sourceId=${encodeURIComponent(sourceId)}&player=${encodeURIComponent(player)}`);
    location.href = r.M3uUrl;
  }

  function playSource(it, url, container, startTicks, streams, sources, sourceIdx) {
    const c = String(container || '').toLowerCase();
    if (!['mp4', 'm4v', 'webm'].includes(c)) {
      copyText(url);
      toast(`浏览器播不了 ${c || '该容器'}，已复制直链，交给 VLC / 官方客户端`);
      return;
    }
    openPlayer(it, url, startTicks, streams || [], sources || [], sourceIdx || 0);
  }

  function sessionID() {
    const bytes = new Uint8Array(16);
    if (window.crypto && crypto.getRandomValues) crypto.getRandomValues(bytes);
    return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  }

  function savedPlaybackRate() {
    const rate = parseFloat(store.get('lime.rate') || '1');
    return [0.75, 1, 1.25, 1.5, 2].includes(rate) ? rate : 1;
  }

  // 结束当前会话：停心跳并上报 Stopped。切片源/重试/关闭都先走它，
  // 否则旧的 10 秒心跳会一直用旧 sid 上报，形成幽灵会话。
  function stopSession(video) {
    if (!session) return;
    const cur = session;
    session = null;
    if (cur.timer) clearInterval(cur.timer);
    if (video) {
      api('/Sessions/Playing/Stopped', {
        method: 'POST',
        body: JSON.stringify({
          ItemId: cur.itemID,
          PlaySessionId: cur.id,
          PositionTicks: Math.round((video.currentTime || 0) * 10000000),
        }),
      }).catch(() => {});
    }
  }

  function openPlayer(it, url, startTicks, streams, sources, sourceIdx) {
    const player = $('#player');
    const video = $('#video');
    // 切片源/重试会再次进来：先把上一个会话收尾，避免心跳泄漏。
    stopSession(video);
    $('#playerTitle').textContent = it.Name;
    $('#playerHint').textContent = '浏览器直接播放，失败请用官方客户端';
    player.classList.remove('hidden');
    $('#playerClose').focus();
    video.src = url;
    const rate = savedPlaybackRate();
    video.playbackRate = rate;
    $('#playerRate').value = String(rate);
    setupSubtitles(video, streams || []);
    setupSourceSelect(it, sources || [], sourceIdx || 0);

    const sid = sessionID();
    session = { id: sid, itemID: it.Id, timer: 0, sent: false };

    const send = (path, extra = {}) => {
      // 会话已经被下一次 openPlayer 替换时，旧监听器不许再上报。
      if (!session || session.id !== sid) return;
      api(path, {
        method: 'POST',
        body: JSON.stringify(Object.assign({
          ItemId: it.Id,
          PlaySessionId: sid,
          PositionTicks: Math.round((video.currentTime || 0) * 10000000),
          IsPaused: video.paused,
        }, extra)),
      }).catch(() => {});
    };

    video.onloadedmetadata = () => {
      if (startTicks > 0 && startTicks < video.duration * 10000000 * 0.95) {
        video.currentTime = startTicks / 10000000;
      }
      send('/Sessions/Playing');
      if (session && session.id === sid) {
        session.timer = setInterval(() => {
          if (!video.paused) send('/Sessions/Playing/Progress');
        }, 10000);
      }
    };
    video.onwaiting = () => {
      $('#playerHint').textContent = '缓冲中…';
    };
    video.onplaying = () => {
      $('#playerHint').textContent = '浏览器直接播放，失败请用官方客户端';
    };
    // 用 on* 赋值而不是 addEventListener：openPlayer 会重复进入，
    // addEventListener 会越叠越多，旧闭包也跟着上报。
    video.onplay = () => send('/Sessions/Playing/Progress');
    video.onpause = () => {
      if (!video.ended) send('/Sessions/Playing/Progress');
    };
    video.onerror = () => {
      $('#playerHint').innerHTML = '播放失败，<a href="#" id="playerRetry">重试</a>，或复制直链用 VLC / 官方客户端';
      const retry = $('#playerRetry');
      if (retry) {
        retry.onclick = (ev) => {
          ev.preventDefault();
          const pos = Math.round((video.currentTime || 0) * 10000000) || startTicks;
          openPlayer(it, url, pos, streams || [], sources || [], sourceIdx || 0);
        };
      }
    };
    video.onended = async () => {
      stopSession(video);
      const moved = await playNextInPlayer(it);
      if (!moved) closePlayer();
    };
    setupSkipSegments(it, video);
  }

  // 片头/片尾跳过：服务端已经算好 MediaSegments，内置播放器直接消费。
  // 每集只拉一次，切换片源时重新绑定 timeupdate。
  let segmentCache = { itemID: '', items: [] };
  async function setupSkipSegments(it, video) {
    const btn = $('#skipSeg');
    if (btn) { btn.classList.add('hidden'); btn.onclick = null; }
    let segs = [];
    if (segmentCache.itemID === it.Id) {
      segs = segmentCache.items;
    } else {
      try {
        const r = await api('/MediaSegments/' + encodeURIComponent(it.Id));
        segs = (r.Items || []).filter((s) => s.Type === 'Intro' || s.Type === 'Outro');
        segmentCache = { itemID: it.Id, items: segs };
      } catch (e) { segs = []; }
    }
    if (!segs.length || !btn) return;
    const label = { Intro: '跳过片头', Outro: '跳过片尾' };
    video.ontimeupdate = () => {
      const t = video.currentTime * 10000000;
      const active = segs.find((s) => t >= s.StartTicks && t < s.EndTicks);
      if (!active) { btn.classList.add('hidden'); return; }
      btn.textContent = label[active.Type] || '跳过';
      btn.classList.remove('hidden');
      btn.onclick = () => { video.currentTime = active.EndTicks / 10000000; };
    };
  }

  // 播放器内切换片源（多版本）。
  function setupSourceSelect(it, sources, sourceIdx) {
    const sel = $('#playerSrc');
    if (!sel) return;
    sel.innerHTML = sources.map((s, i) =>
      `<option value="${i}">${esc(s.Name || ('片源 ' + (i + 1)))}</option>`).join('');
    sel.disabled = sources.length < 2;
    sel.value = String(sourceIdx || 0);
    sel.onchange = () => {
      const i = parseInt(sel.value, 10);
      const s = sources[i];
      if (!s) return;
      const posTicks = Math.round(($('#video').currentTime || 0) * 10000000);
      playSource(it, s.Path, s.Container, posTicks, s.MediaStreams || [], sources, i);
    };
  }

  // ---------- 字幕 ----------
  let subObjectURL = '';

  function setupSubtitles(video, streams) {
    const select = $('#playerSub');
    const subs = streams.filter((s) => s.Type === 'Subtitle' && s.DeliveryUrl);
    select.innerHTML = '<option value="">关闭</option>' + subs.map((s, i) => {
      const label = s.Title || s.DisplayTitle || s.Language || ('字幕 ' + (i + 1));
      return `<option value="${i}">${esc(label)}</option>`;
    }).join('');
    select.disabled = !subs.length;
    select.value = '';
    clearSubtitle(video);

    select.onchange = async () => {
      clearSubtitle(video);
      const idx = select.value === '' ? -1 : parseInt(select.value, 10);
      if (idx < 0 || !subs[idx]) return;
      const s = subs[idx];
      try {
        const text = await loadSubtitleText(s);
        subObjectURL = URL.createObjectURL(new Blob([text], { type: 'text/vtt' }));
        const track = document.createElement('track');
        track.kind = 'subtitles';
        track.label = s.Title || '字幕';
        track.srclang = s.Language || 'zh';
        track.src = subObjectURL;
        track.default = true;
        video.appendChild(track);
        const tracks = video.textTracks;
        if (tracks && tracks.length) tracks[tracks.length - 1].mode = 'showing';
      } catch (e) {
        toast(e.message || '字幕加载失败', true);
        select.value = '';
      }
    };
  }

  function clearSubtitle(video) {
    video.querySelectorAll('track').forEach((t) => t.remove());
    if (subObjectURL) {
      URL.revokeObjectURL(subObjectURL);
      subObjectURL = '';
    }
  }

  async function loadSubtitleText(s) {
    const fmt = String(s.Codec || '').toLowerCase();
    if (fmt === 'ass' || fmt === 'ssa') {
      throw new Error('ASS/SSA 字幕暂不支持浏览器渲染，请用官方客户端');
    }
    const res = await fetch(s.DeliveryUrl);
    if (!res.ok) throw new Error('字幕请求失败');
    const raw = await res.text();
    if (fmt === 'srt' || /-->\s*\d{2}:\d{2}:\d{2},\d{3}/.test(raw)) {
      return 'WEBVTT\n\n' + raw.replace(/\r+/g, '').replace(/(\d{2}:\d{2}:\d{2}),(\d{3})/g, '$1.$2');
    }
    return /^\s*WEBVTT/.test(raw) ? raw : 'WEBVTT\n\n' + raw;
  }

  // 播完自动下一集：继续用内置播放器，而不是去唤起 PotPlayer。
  // 手机/远程浏览器没有协议处理器，之前的表现就是「自动下一集没反应」。
  async function playNextInPlayer(it) {
    if (!it.SeriesId) return false;
    try {
      const r = await api(`/Shows/NextUp?SeriesId=${encodeURIComponent(it.SeriesId)}&Limit=5`);
      const next = (r.Items || []).find((e) => e.Id !== it.Id);
      if (!next) return false;
      const full = await api('/Items/' + encodeURIComponent(next.Id));
      const src = (full.MediaSources || [])[0];
      if (!src) return false;
      toast('下一集：' + (full.Name || ''));
      playSource(full, src.DirectStreamUrl || src.Path, src.Container,
        0, src.MediaStreams || [], full.MediaSources || [], 0);
      return true;
    } catch (e) {
      return false;
    }
  }

  function closePlayer() {
    const video = $('#video');
    clearSubtitle(video);
    video.ontimeupdate = null;
    const skip = $('#skipSeg');
    if (skip) { skip.classList.add('hidden'); skip.onclick = null; }
    // 先清 session 再 pause：pause 监听看到 session 为空就不会再补发 Progress。
    stopSession(video);
    video.pause();
    video.removeAttribute('src');
    video.load();
    $('#player').classList.add('hidden');
  }

  // ---------- 玩法入口（抽片机 / 追剧日历 / 观影年报） ----------
  function funShelf() {
    const aiCard = state.ui.aiEnabled ? `
        <a class="fun-card" href="#/ai">
          <span class="fun-kicker">AI 找片</span>
          <b>说一句，帮你找</b>
          <em>把一句话需求变成类型、年份、评分条件再查片库</em>
        </a>` : '';
    const tip = state.ui.aiEnabled
      ? '分享卡片、一起看：在任意影片详情页里使用。'
      : '分享卡片、一起看：在任意影片详情页里使用；AI 找片在运维面板「设置 → AI 找片」开启后出现在这里。';
    return `<section class="section fun-section">
      ${sectionHead('玩法', { sub: '今晚看什么' })}
      <div class="fun-grid${aiCard ? ' cols-4' : ''}">
        <button type="button" class="fun-card fun-roulette" id="openRoulette">
          <span class="fun-kicker">抽片机 · 盲盒</span>
          <b>今晚看什么</b>
          <em>滚动海报随机决定一部；盲盒模式先看后揭晓</em>
        </button>
        <a class="fun-card" href="#/calendar">
          <span class="fun-kicker">追剧日历</span>
          <b>下一集何时来</b>
          <em>在追剧集的更新日历，可订阅到手机日历</em>
        </a>
        <a class="fun-card" href="#/report">
          <span class="fun-kicker">观影年报</span>
          <b>这一年看了什么</b>
          <em>热力图、类型口味、徽章，可导出海报</em>
        </a>${aiCard}
      </div>
      <p class="fun-tip muted">${esc(tip)}</p>
    </section>`;
  }

  function wireFunShelf() {
    const btn = $('#openRoulette');
    if (btn) btn.onclick = () => openRoulette();
  }

  // ---------- 抽片机 / 盲盒 ----------
  let rouletteOverlay = null;
  let rouletteTimer = 0;

  function closeRoulette() {
    clearTimeout(rouletteTimer);
    if (rouletteOverlay) {
      rouletteOverlay.remove();
      rouletteOverlay = null;
    }
  }

  async function openRoulette() {
    closeRoulette();
    if (!state.genres) {
      try {
        const g = await api('/Genres');
        state.genres = (g.Items || []).map((x) => x.Name).filter(Boolean).sort();
      } catch (e) {
        state.genres = [];
      }
    }
    const libOpts = ['<option value="all">全部媒体库</option>']
      .concat(state.views.map((v) => `<option value="${esc(v.Id)}">${esc(v.Name)}</option>`)).join('');
    const genreOpts = ['<option value="">不限类型</option>']
      .concat((state.genres || []).map((g) => `<option value="${esc(g)}">${esc(g)}</option>`)).join('');
    const overlay = document.createElement('div');
    overlay.className = 'roulette-overlay';
    overlay.id = 'rouletteOverlay';
    overlay.innerHTML = `<div class="roulette-card" role="dialog" aria-modal="true" aria-label="今晚看什么">
      <div class="roulette-head">
        <h2>今晚看什么</h2>
        <button class="icon-btn" id="rouletteClose" aria-label="关闭">✕</button>
      </div>
      <div class="roulette-filters">
        <select id="rType" aria-label="类型">
          <option value="">电影 + 剧集</option>
          <option value="Movie">只看电影</option>
          <option value="Series">只看剧集</option>
        </select>
        <select id="rLib" aria-label="媒体库">${libOpts}</select>
        <select id="rGenre" aria-label="分类">${genreOpts}</select>
        <select id="rYear" aria-label="年份">
          <option value="">不限年份</option>
          <option value="1990">1990 年代</option>
          <option value="2000">2000 年以后</option>
          <option value="2010">2010 年以后</option>
          <option value="2020">2020 年以后</option>
        </select>
        <select id="rRating" aria-label="评分">
          <option value="">不限评分</option>
          <option value="7.5">7.5 分以上</option>
          <option value="8">8 分以上</option>
          <option value="8.5">8.5 分以上</option>
        </select>
        <label class="check-field"><input type="checkbox" id="rBlind"><span>盲盒模式（先不显示片名）</span></label>
      </div>
      <div class="roulette-stage" id="rStage"><div class="roulette-empty">选好条件，点下面的按钮转起来。</div></div>
      <div class="roulette-actions">
        <button class="btn primary" id="rRoll" type="button">抽一部</button>
      </div>
    </div>`;
    document.body.appendChild(overlay);
    rouletteOverlay = overlay;
    overlay.tabIndex = -1;
    try { overlay.focus({ preventScroll: true }); } catch (e) { overlay.focus(); }
    overlay.addEventListener('click', (e) => { if (e.target === overlay) closeRoulette(); });
    overlay.addEventListener('keydown', (e) => { if (e.key === 'Escape') closeRoulette(); });
    overlay.querySelector('#rouletteClose').onclick = closeRoulette;
    overlay.querySelector('#rRoll').onclick = () => rollRoulette(overlay, true);
  }

  function rouletteReadSeen() {
    try {
      const arr = JSON.parse(store.get('lime.roulette.seen') || '[]');
      return Array.isArray(arr) ? arr.filter((x) => typeof x === 'string').slice(-20) : [];
    } catch (e) {
      return [];
    }
  }

  function rouletteRemember(id) {
    const seen = rouletteReadSeen().filter((x) => x !== id);
    seen.push(id);
    store.set('lime.roulette.seen', JSON.stringify(seen.slice(-20)));
  }

  function roulettePoster(it) {
    return seriesPosterUrl(it) || imageUrl(it, 'Primary', 400) || '';
  }

  async function rollRoulette(overlay, fresh) {
    if (!overlay || !overlay.isConnected) return;
    const stage = overlay.querySelector('#rStage');
    const rollBtn = overlay.querySelector('#rRoll');
    if (!stage) return;
    clearTimeout(rouletteTimer);
    const params = new URLSearchParams({ limit: '9' });
    const type = overlay.querySelector('#rType').value;
    const lib = overlay.querySelector('#rLib').value;
    const genre = overlay.querySelector('#rGenre').value;
    const year = overlay.querySelector('#rYear').value;
    const rating = overlay.querySelector('#rRating').value;
    if (type) params.set('type', type);
    if (lib && lib !== 'all') params.set('libraryId', lib);
    if (genre) params.set('genre', genre);
    if (year) params.set('yearFrom', year);
    if (rating) params.set('minRating', rating);
    const seen = rouletteReadSeen();
    if (seen.length) params.set('exclude', seen.join(','));
    if (rollBtn) { rollBtn.disabled = true; rollBtn.textContent = '转动中…'; }
    stage.innerHTML = '<div class="roulette-empty">正在翻找片库…</div>';
    let res;
    try {
      res = await api('/web/api/random?' + params);
    } catch (e) {
      stage.innerHTML = `<div class="roulette-empty">抽片失败：${esc(e.message || '请稍后再试')}</div>`;
      if (rollBtn) { rollBtn.disabled = false; rollBtn.textContent = '抽一部'; }
      return;
    }
    if (!overlay.isConnected) return;
    const items = (res && res.Items) || [];
    if (!items.length) {
      stage.innerHTML = '<div class="roulette-empty">没有符合条件的片子，放宽一点条件再试试。</div>';
      if (rollBtn) { rollBtn.disabled = false; rollBtn.textContent = '抽一部'; }
      return;
    }
    // 预加载全部候选海报（包括最终落定的第一条），老虎机滚动与结果都直接出图。
    items.forEach((it) => {
      const u = roulettePoster(it);
      if (u) { const im = new Image(); im.src = u; }
    });
    const finalIt = items[0];
    const blind = overlay.querySelector('#rBlind').checked;
    const renderFinal = () => {
      if (!overlay.isConnected) return;
      rouletteRemember(finalIt.Id);
      const poster = roulettePoster(finalIt);
      const meta = [
        finalIt.ProductionYear ? `${finalIt.ProductionYear}` : '',
        TYPE[finalIt.Type] || finalIt.Type || '',
        finalIt.CommunityRating ? `★ ${Number(finalIt.CommunityRating).toFixed(1)}` : '',
        finalIt.Genres && finalIt.Genres.length ? finalIt.Genres.slice(0, 2).join(' / ') : '',
      ].filter(Boolean).join(' · ');
      stage.innerHTML = `<div class="roulette-result${blind ? ' blind' : ''}" id="rResult">
        <div class="roulette-poster">${poster ? `<img src="${esc(poster)}" alt="">` : `<div class="roulette-ph">${esc((finalIt.Name || '?').slice(0, 1))}</div>`}</div>
        <div class="roulette-info">
          <h3 class="r-title">${esc(finalIt.Name || '')}</h3>
          <div class="r-meta">${esc(meta)}</div>
          <p class="r-overview">${esc(finalIt.Overview || '暂无简介')}</p>
          <div class="r-btns">
            <button class="btn primary" id="rOpen" type="button">就它了，看详情</button>
            <button class="btn" id="rAgain" type="button">再来一部</button>
          </div>
        </div>
        ${blind ? '<button class="roulette-reveal" id="rReveal" type="button">点击揭晓</button>' : ''}
      </div>`;
      const open = () => { closeRoulette(); location.hash = '#/item/' + encodeURIComponent(finalIt.Id); };
      const openBtn = stage.querySelector('#rOpen');
      if (openBtn) openBtn.onclick = open;
      const againBtn = stage.querySelector('#rAgain');
      if (againBtn) againBtn.onclick = () => rollRoulette(overlay, false);
      const reveal = stage.querySelector('#rReveal');
      if (reveal) reveal.onclick = () => { stage.querySelector('#rResult').classList.remove('blind'); reveal.remove(); };
      if (rollBtn) { rollBtn.disabled = false; rollBtn.textContent = '再抽一部'; }
    };
    // 老虎机动画：候选海报快速轮播，约 1.4 秒后落定在第一条。
    const finish = () => { if (overlay.isConnected) renderFinal(); };
    if (motionReduced() || items.length < 2 || !fresh) {
      finish();
      return;
    }
    let frame = 0;
    const totalFrames = 16;
    const tick = () => {
      if (!overlay.isConnected) return;
      if (frame >= totalFrames) { finish(); return; }
      const it = items[1 + (frame % Math.max(1, items.length - 1))];
      const poster = roulettePoster(it);
      stage.innerHTML = `<div class="roulette-result rolling">
        <div class="roulette-poster">${poster ? `<img src="${esc(poster)}" alt="">` : `<div class="roulette-ph">?</div>`}</div>
        <div class="roulette-info"><h3 class="r-title">${esc(it.Name || '')}</h3><div class="r-meta">…</div></div>
      </div>`;
      frame++;
      rouletteTimer = setTimeout(tick, 70 + frame * 6);
    };
    tick();
  }

  // ---------- 追剧日历 ----------
  let calendarRetryTimer = 0;

  function calPoster(e) {
    const it = e.Item || {};
    const url = seriesPosterUrl(it) || imageUrl(it, 'Primary', 300);
    return url ? `<img loading="lazy" decoding="async" src="${esc(url)}" alt="">` : '<div class="cal-ph"></div>';
  }

  function calCard(e, today, mode) {
    const se = String(e.NextSeason || 0).padStart(2, '0') + 'E' + String(e.NextEpisode || 0).padStart(2, '0');
    const le = String(e.LastSeason || 0).padStart(2, '0') + 'E' + String(e.LastEpisode || 0).padStart(2, '0');
    const isUpcoming = mode === 'upcoming';
    const dateText = isUpcoming ? e.NextAirDate : (e.LastAirDate || '暂无播出信息');
    const epName = isUpcoming ? e.NextName : e.LastName;
    let when = '';
    if (isUpcoming && e.NextAirDate) {
      const days = Math.round((Date.parse(e.NextAirDate + 'T00:00:00') - Date.parse(today + 'T00:00:00')) / 86400000);
      when = days <= 0 ? '今天' : (days === 1 ? '明天' : `${days} 天后`);
    }
    const badges = [];
    if (e.Fresh) badges.push('<span class="badge fresh">新到货</span>');
    if (isUpcoming && e.NextEpisode > 0) {
      badges.push(e.NextArrived ? '<span class="badge ok">已可看</span>' : '<span class="badge">未播</span>');
    }
    if (!isUpcoming && e.LastAirDate) {
      if (e.Arrived) badges.push('<span class="badge ok">已入库</span>');
      else badges.push('<span class="badge warn">未入库</span>');
    }
    return `<a class="cal-card${e.Fresh ? ' is-fresh' : ''}" href="#/item/${encodeURIComponent(e.SeriesId)}">
      <div class="cal-poster">${calPoster(e)}</div>
      <div class="cal-body">
        <div class="cal-date"><b>${esc(dateText)}</b>${when ? `<em>${esc(when)}</em>` : ''}</div>
        <div class="cal-name">${esc(e.Name || '')}</div>
        <div class="cal-ep">${isUpcoming && e.NextEpisode > 0 ? `<span class="cal-code">${se}</span>` : ''}${!isUpcoming && e.LastEpisode > 0 ? `<span class="cal-code">${le}</span>` : ''} ${esc(epName || '')}</div>
        <div class="cal-badges">${badges.join('')}</div>
      </div>
    </a>`;
  }

  async function renderCalendar(seq, keepScroll) {
    clearTimeout(calendarRetryTimer);
    const data = await api('/web/api/calendar', { cache: 'no-store' });
    if (seq !== undefined && seq !== routeSeq) return;
    if (data.Refreshing) {
      calendarRetryTimer = setTimeout(() => {
        if (seq !== undefined && seq !== routeSeq) return;
        renderCalendar(seq, true).catch(() => {});
      }, 3000);
    }
    const prevScroll = keepScroll ? window.scrollY : 0;
    const entries = data.Entries || [];
    const nowD = new Date();
    const today = data.Today || `${nowD.getFullYear()}-${String(nowD.getMonth() + 1).padStart(2, '0')}-${String(nowD.getDate()).padStart(2, '0')}`;
    const upcoming = entries.filter((e) => e.NextAirDate && e.NextAirDate >= today && e.NextEpisode > 0);
    const recent = entries.filter((e) => !(e.NextAirDate && e.NextAirDate >= today && e.NextEpisode > 0))
      .sort((a, b) => String(b.LastAirDate || '').localeCompare(String(a.LastAirDate || '')));
    const fresh = entries.filter((e) => e.Fresh);
    view.innerHTML = `<div class="page cal-page">
      <div class="page-head">
        <h1>追剧日历</h1>
        <span class="muted">${entries.length ? `${entries.length} 部在追${data.Refreshing ? ' · 正在刷新播出信息…' : ''}` : ''}</span>
        <button class="btn" id="calIcs" type="button">订阅到手机日历 (.ics)</button>
      </div>
      ${fresh.length ? `<div class="cal-banner"><b>新到货</b>${fresh.slice(0, 4).map((e) =>
        `<a href="#/item/${encodeURIComponent(e.SeriesId)}">《${esc(e.Name)}》S${String(e.LastSeason || 0).padStart(2, '0')}E${String(e.LastEpisode || 0).padStart(2, '0')} 已入库</a>`).join('<span class="dot"></span>')}</div>` : ''}
      ${entries.length === 0 ? '<div class="empty">还没有在追的剧集。<br>收藏一部剧，或者随便看一集，这里就会自动列出它的更新日历。</div>' : `
        ${upcoming.length ? `<section class="detail-section"><h2>即将播出 · ${upcoming.length}</h2><div class="cal-list">${upcoming.map((e) => calCard(e, today, 'upcoming')).join('')}</div></section>` : ''}
        ${recent.length ? `<section class="detail-section"><h2>最近播出 · ${recent.length}</h2><div class="cal-list">${recent.map((e) => calCard(e, today, 'recent')).join('')}</div></section>` : ''}
      `}
      <p class="muted cal-tip">在追 = 收藏的剧集 + 看过至少一集的剧集。订阅链接包含你的登录凭据，请勿发给别人；播出日期来自 TMDB，国产剧/综艺可能不全。</p>
    </div>`;
    // 后台刷新时只是原地更新页面，不能把正在看列表的用户拽回顶部。
    if (keepScroll) {
      const y = prevScroll;
      requestAnimationFrame(() => window.scrollTo(0, y));
    }
    const ics = $('#calIcs');
    if (ics) {
      ics.onclick = () => {
        const url = `${location.origin}/web/api/calendar.ics?api_key=${encodeURIComponent(state.token)}`;
        copyWithToast(url, '订阅链接已复制，粘贴到手机日历的「添加日历账户 / 订阅」里');
      };
    }
  }

  // ---------- 观影年报 ----------
  function fmtWatch(sec) {
    sec = Math.round(sec || 0);
    if (sec < 60) return sec > 0 ? `${sec} 秒` : '0 分钟';
    const h = Math.floor(sec / 3600);
    const m = Math.round((sec % 3600) / 60);
    if (h <= 0) return `${m} 分钟`;
    return m ? `${h} 小时 ${m} 分` : `${h} 小时`;
  }

  function reportHeatmap(rep) {
    const year = rep.Year;
    const map = {};
    (rep.Daily || []).forEach((d) => { map[d.Day] = d.Seconds || 0; });
    const start = new Date(year, 0, 1);
    const end = new Date(year, 11, 31);
    const cells = [];
    for (let i = 0; i < start.getDay(); i++) cells.push('<span class="hm blank"></span>');
    const todayD = new Date();
    const todayStr = `${todayD.getFullYear()}-${String(todayD.getMonth() + 1).padStart(2, '0')}-${String(todayD.getDate()).padStart(2, '0')}`;
    for (let d = new Date(start); d <= end; d.setDate(d.getDate() + 1)) {
      const key = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
      const sec = map[key] || 0;
      const lv = sec <= 0 ? 0 : (sec < 1800 ? 1 : (sec < 5400 ? 2 : (sec < 10800 ? 3 : 4)));
      const future = key > todayStr ? ' future' : '';
      cells.push(`<span class="hm lv${lv}${future}" title="${key} · ${esc(fmtWatch(sec))}"></span>`);
    }
    return cells.join('');
  }

  function reportBars(rep) {
    const hours = rep.Hours || [];
    const max = Math.max(1, ...hours);
    return hours.map((sec, h) => {
      const pct = Math.round((sec / max) * 100);
      const cls = h < 6 ? ' night' : '';
      const label = h % 3 === 0 ? `<i>${h}</i>` : '<i></i>';
      return `<div class="rep-hour${cls}" title="${h}:00 · ${esc(fmtWatch(sec))}"><span style="height:${pct}%"></span>${label}</div>`;
    }).join('');
  }

  function reportHTML(rep) {
    const thisYear = new Date().getFullYear();
    // 观影数据从 v1.25（2026 年）开始累计；列出起始年以来所有年份，
    // 并兜底包含当前查看的年份，避免旧年份请求后下拉框没有选中项。
    const minYear = Math.min(thisYear, 2026, rep.Year || thisYear);
    const years = [];
    for (let y = thisYear; y >= minYear; y--) years.push(y);
    if (rep.Year && !years.includes(rep.Year)) years.unshift(rep.Year);
    const yearOpts = years.map((y) => `<option value="${y}" ${rep.Year === y ? 'selected' : ''}>${y} 年</option>`).join('');
    const genres = rep.Genres || [];
    const topGenre = Math.max(1, ...genres.map((g) => g.Seconds));
    const decades = rep.Decades || [];
    const stats = [
      ['总观看时长', fmtWatch(rep.TotalSeconds)],
      ['观看天数', `${rep.DaysWatched} 天`],
      ['看完', `${rep.Plays} 次`],
      ['最长连看', `${rep.LongestStreak} 天`],
    ];
    const badges = (rep.Badges || []).map((b) => `<div class="badge-card${b.Earned ? ' earned' : ''}">
      <b>${esc(b.Name)}</b><span>${esc(b.Desc)}</span><em>${esc(b.Detail || '')}</em></div>`).join('');
    const topItems = rep.TopItems || [];
    const maxSec = Math.max(1, ...topItems.map((t) => t.Seconds));
    return `<div class="page report-page">
      <div class="page-head">
        <h1>观影年报</h1>
        <span class="muted">数据从 v1.25 起逐次累计</span>
        <select id="reportYear" aria-label="年份">${yearOpts}</select>
        <button class="btn primary" id="reportPosterBtn" type="button">导出海报 (PNG)</button>
      </div>
      ${rep.TotalSeconds <= 0 ? '<div class="empty">这一年还没有观看记录。<br>用客户端或网页播放器看几部，这里就会开始积累你的年度数据。</div>' : ''}
      <div class="rep-stats">${stats.map(([k, v]) => `<div class="rep-stat"><span>${esc(k)}</span><b>${esc(v)}</b></div>`).join('')}</div>
      <section class="detail-section"><h2>观看热力图</h2>
        <div class="hm-wrap"><div class="hm-grid">${reportHeatmap(rep)}</div>
        <div class="hm-legend"><span>少</span><i class="hm lv1"></i><i class="hm lv2"></i><i class="hm lv3"></i><i class="hm lv4"></i><span>多</span></div></div>
      </section>
      <div class="rep-cols">
        <section class="detail-section"><h2>一天里什么时候看</h2>
          <div class="rep-hours">${reportBars(rep)}</div>
          <p class="muted">凌晨 0–6 点共 ${esc(fmtWatch(rep.NightSeconds))}${rep.NightSeconds >= 3600 * 5 ? ' · 夜猫子认证' : ''}</p>
        </section>
        <section class="detail-section"><h2>口味</h2>
          ${genres.length ? `<div class="rep-bars">${genres.map((g) => `<div class="rep-bar"><span>${esc(g.Name)}</span><i><b style="width:${Math.max(4, Math.round((g.Seconds / topGenre) * 100))}%"></b></i><em>${esc(fmtWatch(g.Seconds))}</em></div>`).join('')}</div>` : '<p class="muted">还没有类型数据</p>'}
          ${decades.length ? `<div class="rep-decades">${decades.map((d) => `<span class="badge">${esc(d.Name)} · ${esc(fmtWatch(d.Seconds))}</span>`).join('')}</div>` : ''}
        </section>
      </div>
      ${topItems.length ? `<section class="detail-section"><h2>看得最多</h2>
        <div class="rep-top">${topItems.map((t) => `<div class="rep-top-row">
          <span class="rep-top-name">${t.Item ? esc(t.Item.Name || '') : ''}</span>
          <i><b style="width:${Math.max(4, Math.round((t.Seconds / maxSec) * 100))}%"></b></i>
          <em>${esc(fmtWatch(t.Seconds))}${t.Plays ? ` · 看完 ${t.Plays} 次` : ''}</em>
        </div>`).join('')}</div>
      </section>` : ''}
      <section class="detail-section"><h2>徽章</h2><div class="badge-grid">${badges}</div></section>
    </div>`;
  }

  async function renderReport(seq) {
    const year = Number(store.get('lime.report.year')) || new Date().getFullYear();
    const rep = await api('/web/api/report?year=' + year, { cache: 'no-store' });
    if (seq !== undefined && seq !== routeSeq) return;
    state.report = rep;
    view.innerHTML = reportHTML(rep);
    const yearSel = $('#reportYear');
    if (yearSel) {
      yearSel.onchange = () => {
        store.set('lime.report.year', yearSel.value);
        window.scrollTo(0, 0);
        renderReport(++routeSeq).catch((e) => toast(e.message || '加载失败', true));
      };
    }
    const posterBtn = $('#reportPosterBtn');
    if (posterBtn) posterBtn.onclick = () => exportReportPoster(rep);
  }

  // 把年度报告画成 1080×1920 的分享海报（纯文字 + 徽章，不依赖外部图片）。
  function exportReportPoster(rep) {
    const W = 1080, H = 1920;
    const cv = document.createElement('canvas');
    cv.width = W; cv.height = H;
    const ctx = cv.getContext('2d');
    const bg = ctx.createLinearGradient(0, 0, 0, H);
    bg.addColorStop(0, '#0b0a08');
    bg.addColorStop(1, '#1d1812');
    ctx.fillStyle = bg;
    ctx.fillRect(0, 0, W, H);
    ctx.strokeStyle = 'rgba(214,178,110,0.55)';
    ctx.lineWidth = 3;
    ctx.strokeRect(48, 48, W - 96, H - 96);
    const sans = '"PingFang SC","Microsoft YaHei","Noto Sans CJK SC",sans-serif';
    const serif = '"Songti SC","SimSun","Noto Serif CJK SC",serif';
    ctx.textAlign = 'center';
    ctx.fillStyle = '#d6b26e';
    ctx.font = `28px ${sans}`;
    ctx.fillText('LiMe · 私人放映室', W / 2, 160);
    ctx.fillStyle = '#f4f0e7';
    ctx.font = `900 210px ${serif}`;
    ctx.fillText(String(rep.Year), W / 2, 420);
    ctx.font = `44px ${sans}`;
    ctx.fillStyle = 'rgba(244,240,231,0.82)';
    ctx.fillText('观 影 年 报', W / 2, 500);
    ctx.strokeStyle = 'rgba(214,178,110,0.5)';
    ctx.beginPath(); ctx.moveTo(380, 548); ctx.lineTo(W - 380, 548); ctx.stroke();

    const stats = [
      ['总观看时长', fmtWatch(rep.TotalSeconds)],
      ['观看天数', `${rep.DaysWatched} 天`],
      ['看完', `${rep.Plays} 次`],
      ['最长连看', `${rep.LongestStreak} 天`],
    ];
    ctx.textAlign = 'left';
    stats.forEach(([k, v], i) => {
      const col = i % 2, row = Math.floor(i / 2);
      const x = 110 + col * 440, y = 660 + row * 150;
      ctx.fillStyle = 'rgba(244,240,231,0.6)';
      ctx.font = `30px ${sans}`;
      ctx.fillText(k, x, y);
      ctx.fillStyle = '#f4f0e7';
      ctx.font = `700 56px ${sans}`;
      ctx.fillText(v, x, y + 66);
    });

    let y = 1010;
    const genres = (rep.Genres || []).slice(0, 5);
    if (genres.length) {
      ctx.fillStyle = '#d6b26e';
      ctx.font = `30px ${sans}`;
      ctx.fillText('今 年 的 口 味', 110, y);
      y += 60;
      ctx.fillStyle = '#f4f0e7';
      ctx.font = `40px ${sans}`;
      ctx.fillText(truncateCanvas(ctx, genres.map((g) => g.Name).join('  ·  '), W - 220), 110, y);
      y += 90;
    }
    const tops = (rep.TopItems || []).slice(0, 5);
    if (tops.length) {
      ctx.fillStyle = '#d6b26e';
      ctx.font = `30px ${sans}`;
      ctx.fillText('看 得 最 多', 110, y);
      y += 62;
      tops.forEach((t, i) => {
        const name = (t.Item && t.Item.Name) || '';
        ctx.fillStyle = '#f4f0e7';
        ctx.font = `38px ${sans}`;
        ctx.fillText(`${i + 1}. ${truncateCanvas(ctx, name, 560)}`, 110, y);
        ctx.textAlign = 'right';
        ctx.fillStyle = 'rgba(244,240,231,0.62)';
        ctx.font = `30px ${sans}`;
        ctx.fillText(fmtWatch(t.Seconds), W - 110, y);
        ctx.textAlign = 'left';
        y += 62;
      });
      y += 20;
    }
    const earned = (rep.Badges || []).filter((b) => b.Earned);
    ctx.fillStyle = '#d6b26e';
    ctx.font = `30px ${sans}`;
    ctx.fillText('徽 章', 110, y);
    y += 66;
    if (earned.length) {
      ctx.font = `36px ${sans}`;
      earned.forEach((b, i) => {
        const col = i % 2, row = Math.floor(i / 2);
        ctx.fillStyle = '#f4f0e7';
        ctx.fillText(`◆ ${b.Name}`, 110 + col * 450, y + row * 64);
      });
    } else {
      ctx.fillStyle = 'rgba(244,240,231,0.55)';
      ctx.font = `34px ${sans}`;
      ctx.fillText('还没有解锁徽章，明年继续', 110, y);
    }
    ctx.textAlign = 'center';
    ctx.fillStyle = 'rgba(244,240,231,0.45)';
    ctx.font = `28px ${sans}`;
    ctx.fillText('LiMe · 轻量媒体服务器', W / 2, H - 110);

    cv.toBlob((blob) => {
      if (!blob) { toast('导出失败', true); return; }
      const a = document.createElement('a');
      const url = URL.createObjectURL(blob);
      a.href = url;
      a.download = `lime-report-${rep.Year}.png`;
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 4000);
      toast('海报已导出');
    }, 'image/png');
  }

  function truncateCanvas(ctx, text, maxW) {
    if (ctx.measureText(text).width <= maxW) return text;
    let out = text;
    while (out.length > 1 && ctx.measureText(out + '…').width > maxW) out = out.slice(0, -1);
    return out + '…';
  }

  // ---------- 分享 / 复制 ----------
  function copyWithToast(text, msg) {
    const done = () => toast(msg || '已复制');
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done).catch(() => fallbackCopy(text, done));
      return;
    }
    fallbackCopy(text, done);
  }

  function fallbackCopy(text, done) {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    try { document.execCommand('copy'); } catch (e) {}
    ta.remove();
    done();
  }

  async function shareItem(it) {
    try {
      const r = await api('/web/api/share/' + encodeURIComponent(it.Id), { method: 'POST' });
      const url = r.Url || (location.origin + (r.Path || ''));
      copyWithToast(url, '分享链接已复制：发给好友，聊天里会显示海报卡片');
    } catch (e) {
      toast(e.message || '生成分享链接失败', true);
    }
  }

  // ---------- AI 找片 ----------
  async function runAISearch(term) {
    const box = $('#aiResults');
    if (!box) return;
    box.innerHTML = '<div class="ai-panel"><div class="muted">AI 正在理解你的描述…</div></div>';
    try {
      const r = await api('/web/api/ai/search', { method: 'POST', body: JSON.stringify({ Query: term }) });
      const f = r.Filter || {};
      const chips = [];
      if (f.type) chips.push(f.type === 'Movie' ? '电影' : '剧集');
      (f.genres || []).forEach((g) => chips.push(g));
      if (f.year_from) chips.push(`${f.year_from} 年起`);
      if (f.year_to) chips.push(`至 ${f.year_to} 年`);
      if (f.min_rating) chips.push(`≥ ${f.min_rating} 分`);
      if (f.person) chips.push(`人物：${f.person}`);
      (f.keywords || []).forEach((k) => chips.push(`关键词：${k}`));
      const items = r.Items || [];
      box.innerHTML = `<div class="ai-panel">
        <div class="ai-head"><b>AI 理解成</b><div class="ai-chips">${chips.map((c) => `<span class="badge">${esc(c)}</span>`).join('') || '<span class="muted">没有提取到明确条件</span>'}</div></div>
        ${items.length ? `<div class="grid">${items.map(card).join('')}</div>` : '<div class="empty">没有找到匹配的片子，换个说法试试。</div>'}
      </div>`;
    } catch (e) {
      box.innerHTML = `<div class="ai-panel"><div class="err">${esc((e && e.message) || 'AI 找片失败')}</div></div>`;
    }
  }

  // ---------- AI 找片页面（#/ai，可选带关键词：可直接从首页进入） ----------
  async function renderAIPage(term, seq) {
    if (seq !== undefined && seq !== routeSeq) return;
    if (!state.ui.aiEnabled) {
      view.innerHTML = `<div class="page">
        <div class="page-head"><h1>AI 找片</h1></div>
        <div class="empty">AI 找片还没开启。<br>管理员可在运维面板「设置 → AI 找片」配置接口地址、Key 与模型，保存后这里就能用。</div>
      </div>`;
      return;
    }
    term = String(term || '').trim();
    view.innerHTML = `<div class="page ai-page">
      <div class="page-head"><h1>AI 找片</h1>
        <span class="muted">用一句话描述想看什么，AI 把它变成条件再查本地片库</span></div>
      <form class="ai-form" id="aiForm">
        <input id="aiInput" maxlength="300" placeholder="比如：2020 年以后的高分科幻电影，或者 诺兰导演的片子" autocomplete="off" value="${esc(term)}">
        <button class="btn primary" type="submit">开始找片</button>
      </form>
      <div id="aiResults"></div>
    </div>`;
    const form = $('#aiForm');
    const input = $('#aiInput');
    if (form) {
      form.onsubmit = (e) => {
        e.preventDefault();
        const q = (input.value || '').trim();
        if (!q) { toast('先说说想看什么', true); return; }
        const target = '#/ai/' + encodeURIComponent(q);
        if (location.hash === target) runAISearch(q);
        else location.hash = target;
      };
    }
    if (term) runAISearch(term);
    else if (input) { try { input.focus({ preventScroll: true }); } catch (e) { input.focus(); } }
  }

  // ---------- 一起看（网页观影室） ----------
  let togetherWS = null;
  let togetherState = null;
  let togetherPing = 0;
  let togetherSyncTimer = 0;
  let togetherVideo = null;
  let togetherLoadedItem = '';
  let togetherGen = 0;
  let togetherReconnectTimer = 0;
  let togetherReconnectAttempt = 0;

  function closeTogether() {
    togetherGen++;
    clearTimeout(togetherReconnectTimer);
    togetherReconnectTimer = 0;
    togetherReconnectAttempt = 0;
    clearInterval(togetherPing);
    clearInterval(togetherSyncTimer);
    togetherPing = 0;
    togetherSyncTimer = 0;
    if (togetherWS) {
      const ws = togetherWS;
      togetherWS = null;
      try { ws.onclose = null; ws.close(); } catch (e) {}
    }
    togetherVideo = null;
    togetherState = null;
    togetherLoadedItem = '';
  }

  async function startTogether(it) {
    try {
      const r = await api('/web/api/together/rooms', { method: 'POST', body: JSON.stringify({ itemId: it.Id }) });
      location.hash = '#/together/' + encodeURIComponent(r.Code);
    } catch (e) {
      toast(e.message || '创建观影室失败', true);
    }
  }

  function togetherIsHost() {
    return !!(togetherState && togetherState.hostId === state.user.Id);
  }

  function togetherHostSync() {
    const v = togetherVideo;
    if (!v || !togetherWS || togetherWS.readyState !== 1 || !togetherIsHost()) return;
    togetherWS.send(JSON.stringify({
      type: 'sync',
      playing: !v.paused,
      positionTicks: Math.round((v.currentTime || 0) * 10000000),
    }));
  }

  // 成员跟随主持人：按房间状态推算当前应播位置，偏差超过 1.5 秒就跳过去。
  function togetherApplyState(st) {
    const v = togetherVideo;
    if (!v || !st) return;
    if (st.hostId === state.user.Id) return;
    const target = (st.positionTicks || 0) + (st.playing ? (Date.now() - (st.updatedAt || 0)) * 10000 : 0);
    const cur = (v.currentTime || 0) * 10000000;
    if (Math.abs(target - cur) > 1.5e7) {
      try { v.currentTime = Math.max(0, target / 10000000); } catch (e) {}
    }
    if (st.playing) {
      if (v.paused && v.readyState >= 1) {
        const p = v.play();
        if (p && p.catch) p.catch(() => { const hint = $('#tgNeedTap'); if (hint) hint.classList.remove('hidden'); });
      }
      const hint = $('#tgNeedTap');
      if (hint && !v.paused) hint.classList.add('hidden');
    } else if (!v.paused) {
      v.pause();
    }
  }

  function togetherRenderRoomUI(st) {
    const members = st.members || [];
    const hostId = st.hostId || '';
    const isHost = hostId === state.user.Id;
    const codeEl = $('#tgCode');
    if (codeEl && st.code) codeEl.textContent = st.code;
    const memEl = $('#tgMembers');
    if (memEl) {
      memEl.innerHTML = members.map((m) => `<span class="tg-member${m.userId === hostId ? ' host' : ''}">${esc(m.name || '')}${m.userId === hostId ? ' · 主持人' : ''}</span>`).join('') +
        `<span class="tg-me">${isHost ? '你是主持人，播放/暂停/拖动会同步给所有人' : (st.hostName ? `跟随 ${esc(st.hostName)} 观看` : '等待主持人')}</span>`;
    }
    const titleEl = $('#tgTitle');
    if (titleEl) titleEl.textContent = `${st.itemName || ''}${isHost ? ' · 由你控制播放' : ' · 跟随主持人播放'}`;
    const statusEl = $('#tgStatus');
    if (statusEl) statusEl.textContent = st.playing ? '播放中' : '已暂停';
  }

  // 房间聊天气泡只保留最近这么多条，长时间挂着也不会把 DOM 撑爆。
  const togetherChatMaxRows = 200;

  function togetherAppendChat(m) {
    const list = $('#tgChatList');
    if (!list) return;
    const row = document.createElement('div');
    row.className = 'tg-chat-row' + (m.userId === state.user.Id ? ' me' : '');
    row.innerHTML = `<b>${esc(m.name || '')}</b><span>${esc(m.text || '')}</span>`;
    list.appendChild(row);
    while (list.children.length > togetherChatMaxRows) list.removeChild(list.firstChild);
    list.scrollTop = list.scrollHeight;
  }

  async function togetherLoadItem(st) {
    const v = togetherVideo;
    if (!v || !st) return;
    if (togetherLoadedItem === st.itemId) return;
    togetherLoadedItem = st.itemId;
    const note = $('#tgNote');
    let it;
    try {
      it = await api('/Items/' + encodeURIComponent(st.itemId));
    } catch (e) {
      // 不锁死已加载标记：网络恢复后下一次状态推送还能重试。
      togetherLoadedItem = '';
      if (note) { note.textContent = '加载片源失败：' + (e.message || ''); note.classList.remove('hidden'); }
      return;
    }
    const src = (it.MediaSources || [])[0];
    const container = String((src && src.Container) || '').toLowerCase();
    const playable = src && ['mp4', 'm4v', 'webm'].includes(container);
    const titleEl = $('#tgTitle');
    if (titleEl) titleEl.textContent = `${it.Name || st.itemName || ''}`;
    if (!playable) {
      if (note) {
        note.textContent = src
          ? `浏览器播不了 ${container || '该'} 容器，请改用官方客户端观看《${it.Name}》；房间仍可聊天，进度同步继续。`
          : `《${it.Name}》没有可用片源`;
        note.classList.remove('hidden');
      }
      v.removeAttribute('src');
      v.load();
      return;
    }
    if (note) note.classList.add('hidden');
    v.dataset.itemId = it.Id;
    v.src = src.DirectStreamUrl || src.Path;
  }

  function togetherConnect(code) {
    const gen = togetherGen;
    const setConn = (text) => { const conn = $('#tgConn'); if (conn) conn.textContent = text; };
    const connect = () => {
      if (gen !== togetherGen) return;
      const proto = location.protocol === 'https:' ? 'wss://' : 'ws://';
      const url = `${proto}${location.host}/web/api/together/ws?room=${encodeURIComponent(code)}&token=${encodeURIComponent(state.token)}`;
      let ws;
      try {
        ws = new WebSocket(url);
      } catch (e) {
        setConn('无法连接');
        return;
      }
      togetherWS = ws;
      setConn('连接中…');
      ws.onopen = () => {
        if (gen !== togetherGen || togetherWS !== ws) return;
        togetherReconnectAttempt = 0;
        setConn('已连接');
        // 重连后服务端会补发最近聊天记录，先清空旧列表避免重复。
        const list = $('#tgChatList');
        if (list) list.innerHTML = '';
      };
      ws.onmessage = (ev) => {
        if (gen !== togetherGen) return;
        let m = null;
        try { m = JSON.parse(ev.data); } catch (e) { return; }
        if (!m || !m.type) return;
        if (m.type === 'state') {
          const prev = togetherState;
          togetherState = m;
          togetherRenderRoomUI(m);
          if (!prev || prev.itemId !== m.itemId) togetherLoadItem(m);
          if (prev && prev.itemId === m.itemId) togetherApplyState(m);
          else if (togetherVideo) setTimeout(() => togetherApplyState(m), 60);
        } else if (m.type === 'chat') {
          togetherAppendChat(m);
        } else if (m.type === 'error') {
          toast(m.message || '房间错误', true);
        }
      };
      ws.onclose = () => {
        if (togetherWS !== ws || gen !== togetherGen) return;
        togetherWS = null;
        // 手机切后台 / 网络波动断开时自动退避重连；连续失败多次说明房间
        // 可能已结束（比如服务重启），停止重试并给出明确提示。
        if (togetherReconnectAttempt >= 6) {
          setConn('连接已断开，房间可能已结束');
          return;
        }
        const delay = Math.min(15000, 1000 * Math.pow(2, togetherReconnectAttempt));
        togetherReconnectAttempt++;
        setConn(`连接已断开，第 ${togetherReconnectAttempt} 次重连…`);
        clearTimeout(togetherReconnectTimer);
        togetherReconnectTimer = setTimeout(connect, delay);
      };
    };
    clearInterval(togetherPing);
    togetherPing = setInterval(() => {
      if (togetherWS && togetherWS.readyState === 1) togetherWS.send(JSON.stringify({ type: 'ping' }));
    }, 20000);
    connect();
  }

  async function renderTogether(code, seq) {
    code = String(code || '').trim().toUpperCase();
    closeTogether();
    if (!code) {
      view.innerHTML = '<div class="empty">缺少房间号</div>';
      return;
    }
    let room;
    try {
      room = await api('/web/api/together/rooms/' + encodeURIComponent(code), { cache: 'no-store' });
    } catch (e) {
      view.innerHTML = '<div class="empty">房间不存在或已结束<br><br><a class="btn" href="#/">回首页</a></div>';
      return;
    }
    if (seq !== undefined && seq !== routeSeq) return;
    view.innerHTML = `<div class="page together-page">
      <div class="page-head">
        <h1>一起看 <span class="tg-code" id="tgCode">${esc(code)}</span></h1>
        <span class="muted" id="tgConn">连接中…</span>
        <button class="btn" id="tgCopy" type="button">复制房间号</button>
        <button class="btn" id="tgLeave" type="button">离开房间</button>
      </div>
      <div class="tg-layout">
        <div class="tg-main">
          <div class="tg-video-wrap">
            <video id="tgVideo" playsinline controls preload="metadata"></video>
            <div class="tg-video-note hidden" id="tgNote"></div>
            <button class="btn primary hidden" id="tgNeedTap" type="button">点我一键同步播放</button>
          </div>
          <div class="tg-bar">
            <span id="tgStatus" class="badge">等待同步</span>
            <span id="tgTitle" class="tg-title"></span>
            <button class="btn" id="tgResync" type="button">同步到主持人进度</button>
          </div>
          <div class="tg-members" id="tgMembers"></div>
          <p class="muted tg-tip">主持人：播放、暂停、拖动进度都会同步给所有人；成员可以聊天，点「同步到主持人进度」立刻跟上。网页播放器只支持 mp4 / webm，其它格式请用官方客户端观看；房间与聊天仍然可用。</p>
        </div>
        <aside class="tg-chat">
          <div class="tg-chat-list" id="tgChatList"></div>
          <form class="tg-chat-form" id="tgChatForm">
            <input id="tgChatInput" maxlength="300" placeholder="说点什么…" autocomplete="off">
            <button class="btn primary" type="submit">发送</button>
          </form>
        </aside>
      </div>
    </div>`;

    togetherState = room;
    togetherVideo = $('#tgVideo');
    togetherRenderRoomUI(room);
    const v = togetherVideo;
    v.addEventListener('play', () => { if (togetherIsHost()) togetherHostSync(); });
    v.addEventListener('pause', () => { if (togetherIsHost()) togetherHostSync(); });
    v.addEventListener('seeked', () => {
      if (togetherIsHost()) togetherHostSync();
      else if (togetherState) setTimeout(() => togetherApplyState(togetherState), 0);
    });
    v.addEventListener('loadedmetadata', () => {
      const st = togetherState;
      if (!st) return;
      if (togetherIsHost()) {
        const t = (st.positionTicks || 0) / 1e7;
        if (t > 0.5) { try { v.currentTime = t; } catch (e) {} }
        if (st.playing) { const p = v.play(); if (p && p.catch) p.catch(() => {}); }
      } else {
        setTimeout(() => togetherState && togetherApplyState(togetherState), 50);
      }
    });
    // 成员未经主持人允许的播放/暂停/拖动会被拉回房间进度。
    ['play', 'pause'].forEach((evName) => v.addEventListener(evName, () => {
      if (togetherIsHost() || !togetherState) return;
      setTimeout(() => togetherState && togetherApplyState(togetherState), 0);
    }));

    const copyBtn = $('#tgCopy');
    if (copyBtn) copyBtn.onclick = () => copyWithToast(code, '房间号已复制，发给好友一起来看');
    const leaveBtn = $('#tgLeave');
    if (leaveBtn) leaveBtn.onclick = () => { closeTogether(); location.hash = '#/'; };
    const resync = $('#tgResync');
    if (resync) resync.onclick = () => {
      if (togetherWS && togetherWS.readyState === 1) togetherWS.send(JSON.stringify({ type: 'resync' }));
      else if (togetherState) togetherApplyState(togetherState);
    };
    const needTap = $('#tgNeedTap');
    if (needTap) needTap.onclick = () => { needTap.classList.add('hidden'); if (togetherState) togetherApplyState(togetherState); };
    const chatForm = $('#tgChatForm');
    if (chatForm) chatForm.onsubmit = (e) => {
      e.preventDefault();
      const input = $('#tgChatInput');
      const text = (input.value || '').trim();
      if (!text || !togetherWS || togetherWS.readyState !== 1) return;
      togetherWS.send(JSON.stringify({ type: 'chat', text }));
      input.value = '';
    };

    togetherLoadItem(room);
    togetherConnect(code);
    clearInterval(togetherSyncTimer);
    togetherSyncTimer = setInterval(() => {
      if (togetherVideo && togetherIsHost() && !togetherVideo.paused) togetherHostSync();
    }, 3000);
  }

  // ---------- 事件 ----------
  window.addEventListener('hashchange', () => {
    // hash 已经变了，先记下「离开的页面」当时的滚动位置。
    if (lastHash !== (location.hash || '#/')) {
      scrollPos.set(lastHash, window.scrollY);
    }
    lastHash = location.hash || '#/';
    route();
  });
  $('#loginForm').addEventListener('submit', doLogin);
  $('#logout').addEventListener('click', logout);
  $('#themeBtn').addEventListener('click', () => {
    applyTheme(document.documentElement.dataset.theme === 'light' ? 'dark' : 'light');
  });
  $('#playerClose').addEventListener('click', closePlayer);
  $('#player').addEventListener('click', (e) => { if (e.target.id === 'player') closePlayer(); });
  $('#playerRate').addEventListener('change', (e) => {
    const rate = parseFloat(e.target.value) || 1;
    $('#video').playbackRate = rate;
    store.set('lime.rate', String(rate));
  });
  // 停止老内核/部分 WebView 的「Backspace = 后退」：焦点不在输入框时
  // 按删除键会直接换页，配合滚动恢复看起来像页面一直往上跑。
  window.addEventListener('keydown', (e) => {
    if (e.key !== 'Backspace') return;
    const t = e.target || {};
    const tag = (t.tagName || '').toUpperCase();
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || t.isContentEditable) return;
    e.preventDefault();
  });
  window.addEventListener('keydown', (e) => {
    if ($('#player').classList.contains('hidden')) return;
    const tag = (e.target.tagName || '').toUpperCase();
    if (tag === 'SELECT' || tag === 'INPUT' || tag === 'TEXTAREA') return;
    const video = $('#video');
    switch (e.key) {
      case ' ':
        e.preventDefault();
        video.paused ? video.play() : video.pause();
        break;
      case 'ArrowLeft':
        video.currentTime = Math.max(0, video.currentTime - 10);
        break;
      case 'ArrowRight':
        video.currentTime = Math.min(video.duration || Infinity, video.currentTime + 10);
        break;
      case 'f':
      case 'F':
        if (video.requestFullscreen) video.requestFullscreen();
        break;
      case 'Escape':
        closePlayer();
        break;
    }
  });
  $('#search').addEventListener('keydown', (e) => {
    if (e.key !== 'Enter') return;
    clearTimeout(searchDebounce);
    const term = e.target.value.trim();
    if (term) location.hash = '#/search/' + encodeURIComponent(term);
  });
  // 搜索即时化：手机键盘上不用再按一次搜索键。输入停顿 300ms 且至少 2 个字
  // 自动进结果页；中文输入法组词期间（isComposing）不触发，避免拿拼音去搜。
  let searchDebounce = 0;
  const scheduleSearch = () => {
    const term = ($('#search').value || '').trim();
    clearTimeout(searchDebounce);
    if (term.length < 2) return;
    searchDebounce = setTimeout(() => {
      const target = '#/search/' + encodeURIComponent(term);
      if (location.hash !== target) location.hash = target;
    }, 300);
  };
  $('#search').addEventListener('input', (e) => {
    if (e.isComposing) return;
    scheduleSearch();
  });
  $('#search').addEventListener('compositionend', scheduleSearch);
  // 手机底部导航的「搜索」：回到顶部并聚焦搜索框，键盘可以直接打字。
  $('#mobileSearchBtn').addEventListener('click', () => {
    window.scrollTo({ top: 0, behavior: scrollBehavior() });
    const input = $('#search');
    input.focus();
    input.select();
  });

  // PWA：注册 Service Worker（只用于「添加到主屏幕」，不做离线缓存）。
  if ('serviceWorker' in navigator) {
    navigator.serviceWorker.register('/sw.js').catch(() => {});
  }

  (async () => {
    if (!state.token) return showLogin();
    try {
      await enterApp();
    } catch (e) {
      showLogin();
    }
  })();
})();
