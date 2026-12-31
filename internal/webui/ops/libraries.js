// 媒体库管理、拖动排序、文件夹选择、媒体库/搜索列表
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, TYPE_LABEL, api, esc, fmtTicks, rt, state, toast } from './core.js';
import { ensureStats, isAdmin } from './auth.js';

// ---------- 媒体库管理 ----------
export const KIND_LABEL = { movies: '电影', tvshows: '剧集', mixed: '混合', auto: '自动识别' };
export const COVER_STYLE_LABEL = { collage: '斜角海报墙', minimal: '简约模糊', latest: '库内最新背景图' };

// 点「编辑」后表单在页面顶部、按钮在底部表格，重新渲染后视线还留在原处。
// 这里把表单滚进视野并闪一下边框，再聚焦名称输入框。
export function focusLibForm() {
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
export function collectLibDraft() {
  const name = $('#libName');
  const kind = $('#libKind');
  if (name && kind) {
    state.libDraft = { name: name.value, kind: kind.value };
  }
}

export async function renderLibraries() {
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
                decoding="async">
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
export const SORT_SKIP = 'button, a, input, select, textarea, [data-action], [contenteditable="true"]';

export function clearSortPending() {
  if (rt.sortLongPress) {
    clearTimeout(rt.sortLongPress);
    rt.sortLongPress = 0;
  }
  rt.sortPending = null;
}

// 拖动时按最近的内部滚动容器（#view）自动滚动；window 本身通常不滚动。
export function sortScroller(el) {
  for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
    const cs = getComputedStyle(p);
    if (/(auto|scroll)/.test(cs.overflowY) && p.scrollHeight > p.clientHeight) return p;
  }
  return null;
}

export function beginSortDrag(pending) {
  const row = pending.row;
  const container = row.parentElement;
  if (!container) return;
  // 横向标签流（片源优先 / 片源名称）按左右判定插入位置，纵向列表/表格仍按上下。
  const cs = getComputedStyle(container);
  rt.sortDrag = {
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

export function finishSortDrag(e) {
  if (!e) return;
  if (rt.sortDrag && e.pointerId === rt.sortDrag.pointerId) {
    const state = rt.sortDrag;
    rt.sortDrag = null;
    state.row.classList.remove('sort-dragging');
    document.body.classList.remove('sorting');
    try { state.row.releasePointerCapture(state.pointerId); } catch (err) {}
    if (state.moved) {
      state.container.dispatchEvent(new CustomEvent('sortchange', { bubbles: true }));
    }
  }
  if (rt.sortPending && e.pointerId === rt.sortPending.pointerId) clearSortPending();
}

export async function saveLibraryOrder(container) {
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
// ---------- 文件夹选择弹窗（Emby 式） ----------

export async function openDirPicker(start) {
  // 不传起始路径时由后端选第一个已挂载目录；也可以直接从根目录开始浏览。
  rt.dirState = { path: start || '', dirs: [] };
  $('#dirModal').classList.remove('hidden');
  await loadDirPicker();
  const focusEl = $('#dirPick') || $('#dirManual');
  if (focusEl) focusEl.focus();
}

export async function loadDirPicker() {
  if (!rt.dirState) return;
  try {
    const url = rt.dirState.path
      ? '/web/api/browse?path=' + encodeURIComponent(rt.dirState.path)
      : '/web/api/browse';
    const b = await api(url);
    rt.dirState.path = b.Path || rt.dirState.path || '/';
    rt.dirState.dirs = b.Dirs || [];
  } catch (e) {
    toast(e.message || '读取目录失败', true);
    return;
  }
  renderDirPicker();
}

export function renderDirPicker() {
  $('#dirCurrent').textContent = rt.dirState.path;
  const manual = $('#dirManual');
  if (manual && document.activeElement !== manual) manual.value = rt.dirState.path;
  const rootsSel = $('#dirRoots');
  if (rootsSel) {
    rootsSel.innerHTML = '<option value="">选择已挂载的文件夹…</option>' +
      (state.libRoots || []).map((r) =>
        `<option value="${esc(r.Path)}" ${r.Path === rt.dirState.path ? 'selected' : ''}>${esc(r.Path)}</option>`
      ).join('');
  }
  const list = $('#dirList');
  list.innerHTML = rt.dirState.dirs.length
    ? rt.dirState.dirs.map((d) => `<div class="dir-row">
        <button class="dir-open" data-path="${esc(d.Path)}">📁 ${esc(d.Name)}</button>
        <button class="dir-choose" data-path="${esc(d.Path)}">选择</button>
      </div>`).join('')
    : '<div class="muted">没有子目录，可直接选择当前文件夹</div>';
  list.querySelectorAll('.dir-open').forEach((b) => {
    b.onclick = async () => {
      rt.dirState.path = b.dataset.path;
      await loadDirPicker();
    };
  });
  list.querySelectorAll('.dir-choose').forEach((b) => {
    b.onclick = () => addLibPath(b.dataset.path);
  });
}

export function addLibPath(p) {
  if (!state.libPaths) state.libPaths = [];
  if (!state.libPaths.includes(p)) state.libPaths.push(p);
  $('#dirModal').classList.add('hidden');
  renderLibPathList();
  toast('已添加：' + p);
}

export function renderLibPathList() {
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
export function defaultType(lib) {
  if (!lib) return 'Movie';
  return lib.Kind === 'tvshows' ? 'Series' : 'Movie';
}

export async function renderLibrary(id) {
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

export async function renderSearch(term) {
  await ensureStats();
  $('#crumb').textContent = `搜索：${term}`;
  state.list = { mode: 'search', libId: '', type: '', term, scrapeState: '', items: [], total: 0 };
  renderListShell('', null);
  await fetchPage(true);
}

export function renderListShell(title, lib) {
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

export async function fetchPage(reset) {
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

export function paintList() {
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

export function itemCard(it) {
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
           decoding="async">`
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