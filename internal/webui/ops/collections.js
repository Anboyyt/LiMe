// 合集管理页
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, api, esc, state, toast } from './core.js';
import { renderTaskRows } from './tasks.js';

// ---------- 合集管理 ----------
// 合集可达上千个，列表走服务端分页（默认 50 / 页）+ 名称/TMDB ID 搜索 + 来源筛选。
export function scrollToCollectionsList() {
  const panel = document.getElementById('colListPanel');
  const view = $('#view');
  if (!panel || !view) return;
  const top = panel.getBoundingClientRect().top - view.getBoundingClientRect().top + view.scrollTop - 12;
  view.scrollTop = Math.max(0, top);
}

export function reloadCollections() {
  return renderCollections().then(scrollToCollectionsList).catch((err) => toast(err.message, true));
}

export async function renderCollections() {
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

export async function openCollectionEditor(id) {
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

export function closeCollectionEditor() {
  state.colEdit = null;
  const el = document.getElementById('colModal');
  if (el) el.remove();
}

export function paintCollectionEditor() {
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

export function paintCollectionSelected() {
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

export function paintCollectionResults() {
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

export async function searchCollectionMovies() {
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

export function addCollectionMovie(id) {
  const ed = state.colEdit;
  if (!ed || ed.members.some((m) => m.Id === id)) return;
  const m = (ed.results || []).find((x) => x.Id === id);
  if (!m) return;
  ed.members.push({ Id: m.Id, Name: m.Name, ProductionYear: m.ProductionYear, ImageTags: m.ImageTags || {} });
  paintCollectionSelected();
  paintCollectionResults();
}

export function removeCollectionMovie(id) {
  const ed = state.colEdit;
  if (!ed) return;
  ed.members = ed.members.filter((m) => m.Id !== id);
  paintCollectionSelected();
  paintCollectionResults();
}

export async function saveCollectionEditor() {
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