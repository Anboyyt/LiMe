// 媒体库管理、拖动排序、文件夹选择、媒体库/搜索列表
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, TYPE_LABEL, api, esc, fmtTicks, rt, state, toast } from './core.js';
import { ensureStats, isAdmin } from './auth.js';
import {
  METADATA_LANGUAGES, POSTER_LANGUAGES, metadataLangLabel, posterCodesOf,
  posterModeOf, posterPrefLabel,
} from './langs.js';

// ---------- 媒体库管理 ----------
export const KIND_LABEL = { movies: '电影', tvshows: '剧集', mixed: '混合', auto: '自动识别' };
export const COVER_STYLE_LABEL = { collage: '斜角海报墙', minimal: '简约模糊', latest: '库内最新背景图' };
export const KIND_DESC = {
  movies: '按电影刮削：一个文件夹一部影片，合集可自动折叠',
  tvshows: '按剧集刮削：按季、单集入库，支持追剧日历',
  mixed: '同时收电影和剧集，按内容自动判断类型',
  auto: '按文件夹内容自动识别类型（旧版默认）',
};
const KIND_ORDER = ['movies', 'tvshows', 'mixed', 'auto'];

function optionsHTML(items, value) {
  return items.map(([v, label]) =>
    `<option value="${esc(v)}" ${String(v) === String(value) ? 'selected' : ''}>${esc(label)}</option>`).join('');
}

function libSettingsOf(lib) {
  return (lib && lib.Settings) || {};
}

function hasLibOverrides(lib) {
  const st = libSettingsOf(lib);
  return Object.values(st).some((v) => v !== '' && v != null);
}

function normPath(p) {
  const s = String(p || '').replace(/\\/g, '/').replace(/\/+$/, '');
  return s || '/';
}

// pathOverlap 判断两个文件夹相同或互相包含（父目录 / 子目录）。
function pathOverlap(a, b) {
  a = normPath(a);
  b = normPath(b);
  if (a === b) return true;
  if (a === '/') return true;
  return b.startsWith(a + '/') || a.startsWith(b + '/');
}

function pad2(n) {
  return String(n).padStart(2, '0');
}

function shortTime(unix) {
  if (!unix) return '';
  const d = new Date(unix * 1000);
  return `${d.getMonth() + 1}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

function libScanNote(lib) {
  if (lib.Scanning) return '<div class="lib-scan-note is-on">扫描中…</div>';
  const ls = lib.LastScan;
  if (!ls || (!ls.Finished && !ls.Started)) return '';
  let text = `上次扫描 ${shortTime(ls.Finished || ls.Started)}`;
  if (ls.Count > 0) text += ` · ${ls.Count} 条`;
  if (ls.Canceled) text += ' · 已取消';
  if (ls.Error) text += ` · ${ls.Error}`;
  const title = (ls.Error ? `上次扫描失败：${ls.Error}\n` : '') +
    `开始 ${shortTime(ls.Started)}，结束 ${shortTime(ls.Finished)}`;
  return `<div class="lib-scan-note${ls.Error ? ' is-err' : ''}" title="${esc(title)}">${esc(text)}</div>`;
}

// 点「编辑」后弹窗打开并聚焦名称输入框；旧的表单滚动逻辑保留给外部调用。
export function focusLibForm() {
  const modal = $('#libModal');
  if (!modal) return;
  modal.classList.remove('hidden');
  const name = $('#libName');
  if (name) {
    name.focus({ preventScroll: true });
    name.select && name.select();
  }
}

// 弹窗里改动不需要重渲染整页；保留空实现兼容旧调用方。
export function collectLibDraft() {}

function libKindCards(kind) {
  return KIND_ORDER.map((k) => `
    <button type="button" class="lib-kind-card${kind === k ? ' is-active' : ''}" data-action="lib-kind" data-kind="${k}">
      <b>${esc(KIND_LABEL[k])}</b>
    </button>`).join('');
}

function posterLangSelectsHtml(pref, globalPoster) {
  const stored = String(pref || '').trim();
  const hasCodes = !!stored && posterModeOf(stored) === 'codes';
  const codes = hasCodes ? posterCodesOf(stored) : [];
  // 已有「指定语言」偏好时按原样显示、空位保持「不选」，不再偷偷补英文；
  // 只有原来没设置指定语言、切到「指定语言」时才用全局/默认列表填充。
  const seed = hasCodes ? [codes[0] || '', codes[1] || '', codes[2] || ''] : ['', '', ''];
  const defCodes = posterModeOf(globalPoster) === 'codes' ? posterCodesOf(globalPoster) : [];
  const fallback = defCodes.length ? defCodes : ['zh', 'en'];
  const build = (idx) => {
    const items = [['', '不选']].concat(POSTER_LANGUAGES);
    return `<select id="libPosterLang${idx + 1}" title="第 ${idx + 1} 优先级">${optionsHTML(items, seed[idx])}</select>`;
  };
  return `<div class="lib-poster-langs" id="libPosterLangRow" data-default="${esc(fallback.join(','))}">
    <span class="muted">首选</span>${build(0)}
    <span class="muted">次选</span>${build(1)}
    <span class="muted">备选</span>${build(2)}
  </div>`;
}

function libModalHTML(edit, g) {
  const st = libSettingsOf(edit);
  const eff = (edit && edit.Effective) || {};
  const kindVal = edit ? edit.Kind : 'movies';
  const nameVal = edit ? edit.Name : ((state.libDraft && state.libDraft.name) || KIND_LABEL[kindVal] || '');
  const rawMeta = st.MetadataLanguage || '';
  const rawPoster = st.PosterLanguage || '';
  const rawStill = st.EpisodeStills || '';
  const rawCover = st.CoverStyle || '';
  const rawRealtime = st.RealtimeMonitor || '';
  const rawAuto = st.AutoScrape || '';
  const rawGroup = st.CollectionsGroup || '';
  const rawSeriesView = st.SeriesView || '';
  const posterMode = rawPoster ? posterModeOf(rawPoster) : '';

  const metaOpts = [['', `跟随全局（${metadataLangLabel(g.meta)}）`]]
    .concat(METADATA_LANGUAGES.map(([v, label]) => [v, `${label}（${v}）`]));
  const posterModeOpts = [
    ['', `跟随全局（${posterPrefLabel(g.poster)}）`],
    ['original', '原语言（跟随影片原始语言）'],
    ['textless', '无字优先（极简海报）'],
    ['codes', '指定语言（按顺序回退）'],
  ];
  const stillOpts = [
    ['', `跟随全局（${g.episodeStills ? '剧照' : '继承剧集海报'}）`],
    ['on', '使用单集剧照'],
    ['off', '继承剧集海报'],
  ];
  const coverOpts = [['', `跟随全局（${COVER_STYLE_LABEL[g.cover] || '斜角海报墙'}）`]]
    .concat(['collage', 'minimal', 'latest'].map((k) => [k, COVER_STYLE_LABEL[k]]));
  // 全局实时监控是总开关：全局关闭时单库只能跟随或关闭。
  const realtimeOpts = g.realtime
    ? [
      ['', '跟随全局（开启）'],
      ['on', '开启'],
      ['off', '关闭'],
    ]
    : [
      ['', '跟随全局（关闭）'],
      ['off', '关闭该库'],
    ];
  const realtimeVal = g.realtime ? rawRealtime : (rawRealtime === 'off' ? 'off' : '');
  const autoOpts = [
    ['', '跟随全局（开启）'],
    ['on', '开启（新入库自动刮 TMDB）'],
    ['off', '关闭（新入库不自动刮 TMDB）'],
  ];
  const groupOpts = [
    ['', `跟随全局（${g.collectionsGroup ? '折叠显示合集' : '不折叠'}）`],
    ['on', '折叠显示合集'],
    ['off', '不折叠（显示全部影片）'],
  ];
  const seriesViewOpts = [
    ['', `跟随全局（${g.seriesView === 'episodes' ? '全部集数' : '按季'}）`],
    ['seasons', '按季'],
    ['episodes', '全部集数'],
  ];

  const maintParts = [];
  if (edit && edit.ScrapeRunning) maintParts.push('刮削进行中…');
  if (edit && edit.PosterRunning) maintParts.push('海报下载中…');
  const maintStatus = maintParts.length
    ? esc(maintParts.join(' · '))
    : '补全缺失只补空字段/缺图，不会重写已有完整信息';

  const effectiveLine = edit
    ? `<p class="muted lib-eff-line">当前生效：海报 ${esc(posterPrefLabel(eff.PosterLanguage))} · 元数据 ${esc(metadataLangLabel(eff.MetadataLanguage))} · 自动刮削 ${eff.AutoScrape === false ? '关闭' : '开启'} · 单集封面 ${eff.EpisodeStills ? '剧照' : '继承剧集海报'} · 封面 ${esc(COVER_STYLE_LABEL[eff.CoverStyle] || eff.CoverStyle || '')} · 实时监控 ${eff.RealtimeMonitor ? '开启' : '关闭'} · 合集折叠 ${eff.CollectionsGroup === false ? '关' : '开'} · 剧集视图 ${eff.SeriesView === 'episodes' ? '全部集数' : '按季'}</p>`
    : '';

  return `
  <div id="libModal" class="modal lib-modal${state.libModal ? '' : ' hidden'}" role="dialog" aria-modal="true" aria-label="${edit ? '编辑媒体库' : '添加媒体库'}">
    <div class="modal-card lib-modal-card">
      <div class="lib-modal-head">
        <h3>${edit ? '编辑媒体库：' + esc(edit.Name) : '添加媒体库'}</h3>
        <button type="button" class="lib-modal-close" data-action="close-lib-modal" aria-label="关闭">×</button>
      </div>

      <div class="lib-field">
        <span class="lib-label">内容类型</span>
        <input type="hidden" id="libKind" value="${esc(kindVal)}">
        <div class="lib-kind-grid" id="libKindGrid">${libKindCards(kindVal)}</div>
        <p class="muted lib-hint" id="libKindDesc">${esc(KIND_DESC[kindVal] || '')}</p>
      </div>

      <label class="lib-field">
        <span class="lib-label">显示名称</span>
        <input id="libName" placeholder="媒体库名称，如 电影" value="${esc(nameVal)}">
      </label>

      <div class="lib-field">
        <div class="folders-head">
          <span class="lib-label">文件夹</span>
          <button type="button" data-action="open-dir-picker">+ 添加文件夹</button>
        </div>
        <div class="path-list" id="libPathList"></div>
        <p class="muted lib-hint">下拉里是容器内已挂载的根目录，也可以进入子目录或手动输入路径。新目录要先在 docker-compose 的 volumes 里挂载。</p>
      </div>

      <details class="lib-adv" id="libAdv" ${state.libAdvOpen ? 'open' : ''}>
        <summary class="lib-adv-sum">
          <span class="lib-label">高级设置</span>
          <span class="muted lib-adv-count" id="libOverrideCount"></span>
        </summary>
        <div class="lib-adv-body">
        <div class="lib-adv-tools">
          <span class="muted lib-hint">可选 · 每项都能跟随全局或单独覆盖</span>
          <button type="button" class="link-btn" data-action="reset-lib-settings">全部恢复跟随全局</button>
        </div>
        <div class="lib-adv-grid">
          <label class="lib-field">
            <span class="lib-label">海报语言</span>
            <select id="libPosterMode">${optionsHTML(posterModeOpts, posterMode)}</select>
            ${posterLangSelectsHtml(rawPoster, g.poster)}
            <span class="muted lib-hint">只影响电影 / 剧集海报；回退：目标语言 → 无字 → 原语言 → 英文 → 任意</span>
          </label>
          <label class="lib-field">
            <span class="lib-label">元数据语言</span>
            <select id="libMetaLang">${optionsHTML(metaOpts, rawMeta)}</select>
            <span class="muted lib-hint">标题、简介、演员名、类型名；海报语言不受影响</span>
          </label>
          <label class="lib-field">
            <span class="lib-label">自动刮削</span>
            <select id="libAutoScrape">${optionsHTML(autoOpts, rawAuto)}</select>
            <span class="muted lib-hint">关闭后手动识别、手动重新刮削仍可用</span>
          </label>
          <label class="lib-field">
            <span class="lib-label">单集封面</span>
            <select id="libEpisodeStills">${optionsHTML(stillOpts, rawStill)}</select>
          </label>
          <label class="lib-field">
            <span class="lib-label">封面样式</span>
            <select id="libCoverStyle">${optionsHTML(coverOpts, rawCover)}</select>
          </label>
          <label class="lib-field">
            <span class="lib-label">实时监控</span>
            <select id="libRealtime">${optionsHTML(realtimeOpts, realtimeVal)}</select>
            ${g.realtime ? '' : '<span class="muted lib-hint">全局实时监控已关闭（系统设置 → 基础），单库只能跟随或关闭</span>'}
          </label>
          <label class="lib-field">
            <span class="lib-label">合集折叠</span>
            <select id="libCollectionsGroup">${optionsHTML(groupOpts, rawGroup)}</select>
            <span class="muted lib-hint">电影库内把同系列影片折叠成合集条目</span>
          </label>
          <label class="lib-field">
            <span class="lib-label">默认剧集视图</span>
            <select id="libSeriesView">${optionsHTML(seriesViewOpts, rawSeriesView)}</select>
            <span class="muted lib-hint">打开剧集详情时默认按季还是全部集数</span>
          </label>
        </div>
        ${effectiveLine}
        </div>
      </details>

      ${edit ? `
      <div class="lib-maintenance">
        <span class="muted">维护本库：</span>
        <button type="button" data-action="fill-lib-missing" ${edit.ScrapeRunning ? 'disabled' : ''}>补全缺失</button>
        <button type="button" data-action="refresh-lib-posters" ${edit.PosterRunning ? 'disabled' : ''}>重下本库海报</button>
        <button type="button" data-action="rescrape-lib" ${edit.ScrapeRunning ? 'disabled' : ''}>重新刮削本库</button>
        <span class="muted lib-maint-status" id="libMaintStatus">${maintStatus}</span>
      </div>` : ''}

      <div class="modal-actions lib-modal-actions">
        <button type="button" data-action="close-lib-modal">取消</button>
        <button type="button" class="primary" id="libSaveBtn" data-action="save-lib">${edit ? '保存' : '创建并扫描'}</button>
      </div>
    </div>
  </div>`;
}

// libSettingsPayloadFromForm 从弹窗读取单库覆盖设置；空串表示跟随全局。
// 注意：海报语言模式为「指定语言」时把 3 个下拉按顺序拼成 zh,ja,ko。
export function libSettingsPayloadFromForm() {
  const val = (id) => {
    const el = $('#' + id);
    return el ? (el.value || '').trim() : '';
  };
  const mode = val('libPosterMode');
  let poster = '';
  if (mode === 'original' || mode === 'textless') {
    poster = mode;
  } else if (mode === 'codes') {
    const codes = [1, 2, 3].map((i) => val('libPosterLang' + i)).filter(Boolean);
    poster = codes.filter((c, i) => codes.indexOf(c) === i).slice(0, 3).join(',');
  }
  return {
    MetadataLanguage: val('libMetaLang'),
    PosterLanguage: poster,
    AutoScrape: val('libAutoScrape'),
    EpisodeStills: val('libEpisodeStills'),
    CoverStyle: val('libCoverStyle'),
    RealtimeMonitor: val('libRealtime'),
    CollectionsGroup: val('libCollectionsGroup'),
    SeriesView: val('libSeriesView'),
  };
}

function syncPosterLangRow() {
  const modeEl = $('#libPosterMode');
  const row = $('#libPosterLangRow');
  if (!modeEl || !row) return;
  const show = modeEl.value === 'codes';
  row.classList.toggle('hidden', !show);
  if (!show) return;
  const sels = [1, 2, 3].map((i) => $('#libPosterLang' + i)).filter(Boolean);
  if (sels.length && sels.every((s) => !s.value)) {
    const def = String(row.dataset.default || 'zh,en').split(',').filter(Boolean);
    sels.forEach((s, i) => { if (i < def.length) s.value = def[i]; });
  }
}

// 弹窗里已单独覆盖（非空）的设置项数量，实时显示在「高级设置」标题旁。
export function refreshLibOverrideCount() {
  const el = $('#libOverrideCount');
  if (!el) return;
  const p = libSettingsPayloadFromForm();
  const n = Object.values(p).filter((v) => v !== '' && v != null).length;
  el.textContent = n ? `已单独覆盖 ${n} 项` : '全部跟随全局';
}

export function resetLibSettingsForm() {
  ['#libPosterMode', '#libMetaLang', '#libAutoScrape', '#libEpisodeStills',
    '#libCoverStyle', '#libRealtime', '#libCollectionsGroup', '#libSeriesView'].forEach((sel) => {
    const el = $(sel);
    if (el) el.value = '';
  });
  [1, 2, 3].forEach((i) => { const el = $('#libPosterLang' + i); if (el) el.value = ''; });
  syncPosterLangRow();
  refreshLibOverrideCount();
  toast('已恢复为全部跟随全局，保存后生效');
}

// libFormSnapshot 记录弹窗当前表单，用于关闭时检测未保存改动。
export function libFormSnapshot() {
  if (!state.libModal && !state.libEdit) return '';
  const name = ($('#libName') && $('#libName').value || '').trim();
  const kind = ($('#libKind') && $('#libKind').value) || '';
  return JSON.stringify({ name, kind, paths: state.libPaths || [], settings: libSettingsPayloadFromForm() });
}

export function markLibClean() {
  state.libSnapshot = libFormSnapshot();
}

function libSummary(lib) {
  const eff = lib.Effective || {};
  const bits = [];
  const posterOverridden = lib.Settings && lib.Settings.PosterLanguage;
  const metaOverridden = lib.Settings && lib.Settings.MetadataLanguage;
  bits.push(`<span${posterOverridden ? ' class="is-custom"' : ''}>海报：${esc(posterPrefLabel(eff.PosterLanguage))}</span>`);
  bits.push(`<span${metaOverridden ? ' class="is-custom"' : ''}>元数据：${esc(metadataLangLabel(eff.MetadataLanguage))}</span>`);
  if (eff.AutoScrape === false) bits.push('<span class="is-custom">不自动刮削</span>');
  if (eff.EpisodeStills !== undefined) bits.push(`<span>单集：${eff.EpisodeStills ? '剧照' : '海报'}</span>`);
  if (eff.CoverStyle && eff.CoverStyle !== 'collage') {
    bits.push(`<span${lib.Settings && lib.Settings.CoverStyle ? ' class="is-custom"' : ''}>封面：${esc(COVER_STYLE_LABEL[eff.CoverStyle] || eff.CoverStyle)}</span>`);
  }
  if (eff.RealtimeMonitor === false && lib.Settings && lib.Settings.RealtimeMonitor === 'off') {
    bits.push('<span class="is-custom">监控关</span>');
  }
  if (eff.CollectionsGroup === false) bits.push('<span class="is-custom">不折叠合集</span>');
  if (eff.SeriesView === 'episodes') bits.push('<span class="is-custom">剧集：全部集数</span>');
  return bits.join('');
}

export async function renderLibraries() {
  $('#crumb').textContent = '媒体库管理';
  const admin = isAdmin();
  // 接口互不依赖，并行拉取；公网访问时少几次串行往返。
  const [libs, covers, roots, settings] = await Promise.all([
    api('/web/api/libraries'),
    admin ? api('/web/api/library-covers').catch(() => null) : Promise.resolve(null),
    admin ? api('/web/api/library-roots').catch(() => []) : Promise.resolve([]),
    admin ? api('/web/api/settings').catch(() => null) : Promise.resolve(null),
  ]);
  state.libCache = libs || [];
  state.libRoots = (roots || []).filter((r) => r && r.Path);
  state.libGlobal = {
    meta: (settings && settings.MetadataLanguage) || 'zh-CN',
    poster: (settings && settings.PosterLanguage) || 'zh,en',
    episodeStills: !!(settings && settings.EpisodeStills),
    realtime: !!(settings && settings.RealtimeMonitor),
    cover: (covers && covers.Style) || 'collage',
    collectionsGroup: !(settings && settings.CollectionsGroupInLibrary === false),
    seriesView: (settings && settings.SeriesView === 'episodes') ? 'episodes' : 'seasons',
  };
  const edit = state.libEdit
    ? ((libs || []).find((l) => l.ID === state.libEdit.ID) || state.libEdit)
    : null;
  if (edit) state.libEdit = edit;

  if (!state.libPaths) {
    state.libPaths = edit
      ? ((edit.Paths && edit.Paths.length ? edit.Paths : [edit.Path]).filter(Boolean).slice())
      : [];
  }

  const rows = (libs || []).map((l) => {
    const scanDisabled = l.ScanBusy ? ' disabled' : '';
    const scanLabel = l.Scanning ? '扫描中…' : '扫描';
    const scanTitle = l.ScanBusy && !l.Scanning ? '已有扫描正在进行' : `扫描「${l.Name}」`;
    return `
    <tr data-id="${esc(l.ID)}" data-sort-row>
      <td><div class="lib-name-cell">${esc(l.Name)}</div>${admin ? libScanNote(l) : ''}</td>
      <td>${esc(KIND_LABEL[l.Kind] || l.Kind)}</td>
      <td class="muted lib-path-cell" title="${esc((l.Paths && l.Paths.length ? l.Paths : [l.Path]).join(' / '))}">${esc((l.Paths && l.Paths.length ? l.Paths : [l.Path]).join(' / '))}</td>
      <td>${l.Items || 0}</td>
      ${admin ? `<td><div class="lib-summary">${libSummary(l)}</div></td>
      <td style="white-space:nowrap">
        <button data-action="scan-lib" data-id="${esc(l.ID)}" data-name="${esc(l.Name)}"${scanDisabled} title="${esc(scanTitle)}">${scanLabel}</button>
        <button data-action="edit-lib" data-id="${esc(l.ID)}" data-name="${esc(l.Name)}">编辑</button>
        <button class="danger" data-action="delete-lib" data-id="${esc(l.ID)}" data-name="${esc(l.Name)}">删除</button>
      </td>` : ''}
    </tr>`;
  }).join('');

  const table = (libs || []).length
    ? `<div class="lib-table-wrap"><table>
        <thead><tr><th>名称</th><th>类型</th><th>路径</th><th>条目</th>${admin ? '<th>生效设置</th><th></th>' : ''}</tr></thead>
        <tbody id="libTableBody">${rows}</tbody>
      </table></div>
      <p class="muted" style="margin:8px 0 0">按住任意一行拖动可调整顺序（手机长按），松手自动保存。</p>`
    : admin
      ? `<div class="lib-empty">
          <b>还没有媒体库</b>
          <span class="muted">添加一个文件夹，选择内容类型后会自动扫描入库。</span>
          <button class="primary" data-action="new-lib">创建第一个媒体库</button>
        </div>`
      : '<p class="muted">还没有媒体库</p>';

  const listPanel = `
    <div class="panel">
      <div class="lib-panel-head">
        <h3>媒体库</h3>
        ${admin ? '<button class="primary" data-action="new-lib">+ 添加媒体库</button>' : ''}
      </div>
      ${table}
    </div>`;

  const coverPanel = admin && covers ? `
    <div class="panel">
      <h3>库封面</h3>
      <div class="kv">
        <div><b>默认样式</b><span>${COVER_STYLE_LABEL[covers.Style] || esc(covers.Style)}</span></div>
        <div><b>单库覆盖</b><span>可在各媒体库「编辑 → 封面样式」单独设置</span></div>
        <div><b>自定义封面</b><span>${covers.CustomCount ? `${covers.CustomCount} 个库（优先于自动封面）` : '无'}</span></div>
      </div>
      <div class="row" style="margin-top:12px">
        <select id="coverStyle" style="max-width:200px">
          ${['collage', 'minimal', 'latest'].map((k) =>
            `<option value="${k}" ${covers.Style === k ? 'selected' : ''}>${COVER_STYLE_LABEL[k]}</option>`).join('')}
        </select>
        <button class="primary" data-action="save-cover-style">保存默认样式</button>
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
              <img loading="lazy" alt="${esc(l.Name)}" src="/Items/${encodeURIComponent(l.ID)}/Images/Primary?tag=${encodeURIComponent(l.Tag || covers.Style)}&v=${encodeURIComponent(l.Tag || covers.Style)}&still=1&maxWidth=480"
                decoding="async">
              <figcaption><span>${esc(l.Name)}</span><em>${l.Custom ? '自定义' : (COVER_STYLE_LABEL[covers.Style] || '')}</em></figcaption>
            </figure>`).join('') || '<p class="muted">还没有媒体库</p>'}
        </div>
      </details>
      <p class="muted" style="margin:8px 0 0">
        默认生成纯图封面，不再把库名烧进图片；库名由客户端和网页自行显示。
        勾选「封面上烧录库名文字」可恢复旧效果。单库可在「编辑 → 封面样式」覆盖默认样式。
        「停用自定义封面」会把自定义封面改名成 *.bak 备份，不会删除，可随时改回。
      </p>
    </div>` : '';

  $('#view').innerHTML = `${listPanel}${coverPanel}${admin ? libModalHTML(edit, state.libGlobal) : ''}`;

  renderLibPathList();
  const modeSel = $('#libPosterMode');
  if (modeSel) modeSel.onchange = syncPosterLangRow;
  syncPosterLangRow();
  refreshLibOverrideCount();
  const advEl = $('#libAdv');
  if (advEl) {
    advEl.addEventListener('toggle', () => { state.libAdvOpen = advEl.open; });
  }
  const modalCard = $('#libModal .lib-modal-card');
  if (modalCard) modalCard.addEventListener('change', refreshLibOverrideCount);
  const libModal = $('#libModal');
  if (libModal) {
    libModal.addEventListener('click', (e) => {
      if (e.target.id === 'libModal') closeLibModal();
    });
  }
  // 有库正在扫描时定时刷新列表，直到扫描结束显示结果。
  clearTimeout(rt.libScanTimer);
  if ((libs || []).some((l) => l.Scanning)) {
    rt.libScanTimer = setTimeout(() => {
      if (!state.libModal && location.hash.indexOf('#/libraries') === 0) {
        renderLibraries().catch(() => {});
      }
    }, 4000);
  }
  // 保存样式/文字会整块重渲染，折叠状态放 state 里，重渲染后还能保持。
  const coverPreview = $('.cover-preview');
  if (coverPreview) {
    coverPreview.addEventListener('toggle', () => {
      state.coverPreviewOpen = coverPreview.open;
    });
  }
}

export async function openNewLibrary() {
  state.libModal = true;
  state.libEdit = null;
  state.libAdvOpen = false;
  state.libDraft = { kind: 'movies', name: KIND_LABEL.movies, nameTouched: false };
  state.libPaths = [];
  await renderLibraries();
  focusLibForm();
  markLibClean();
}

export async function openLibraryEditor(id) {
  const lib = (state.libCache || []).find((l) => l.ID === id);
  if (!lib) return;
  state.libModal = true;
  state.libEdit = lib;
  state.libAdvOpen = hasLibOverrides(lib);
  state.libDraft = { kind: lib.Kind, name: lib.Name, nameTouched: true };
  state.libPaths = (lib.Paths && lib.Paths.length ? lib.Paths : [lib.Path]).filter(Boolean).slice();
  await renderLibraries();
  focusLibForm();
  markLibClean();
}

export async function closeLibModal(force) {
  if (!state.libModal && !state.libEdit) return;
  // 表单有改动时关闭（取消/×/Esc/点遮罩）先确认，避免误触丢失。
  if (!force && state.libSnapshot && libFormSnapshot() !== state.libSnapshot) {
    if (!confirm('还有未保存的修改，确定放弃？')) return;
  }
  state.libModal = false;
  state.libEdit = null;
  state.libDraft = null;
  state.libPaths = null;
  state.libSnapshot = '';
  state.libAdvOpen = null;
  await renderLibraries();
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

function parentDir(p) {
  const clean = String(p || '').replace(/\/+$/, '');
  if (!clean || clean === '/') return '/';
  const idx = clean.lastIndexOf('/');
  return idx <= 0 ? '/' : clean.slice(0, idx);
}

export async function openDirPicker(start) {
  // 编辑媒体库时从它的第一个文件夹打开；不传则让后端选第一个已挂载目录。
  rt.dirState = { path: start || '', dirs: [], truncated: false, mediaFiles: 0, fallbackTried: false };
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
    rt.dirState.truncated = !!b.Truncated;
    rt.dirState.mediaFiles = b.MediaFiles || 0;
  } catch (e) {
    if (rt.dirState.path && !rt.dirState.fallbackTried) {
      // 编辑库时首个文件夹可能已经卸载/删除：退回默认起点，不要卡在这里。
      rt.dirState.fallbackTried = true;
      rt.dirState.path = '';
      toast(e.message || '原文件夹不可访问，已回到默认目录', true);
      await loadDirPicker();
      return;
    }
    toast(e.message || '读取目录失败', true);
    return;
  }
  renderDirPicker();
}

function dirBreadcrumbHTML(path) {
  const parts = String(path || '/').split('/').filter(Boolean);
  let acc = '';
  const items = [`<button type="button" class="dir-crumb" data-path="/">根目录</button>`];
  for (const part of parts) {
    acc += '/' + part;
    items.push(`<button type="button" class="dir-crumb" data-path="${esc(acc)}">${esc(part)}</button>`);
  }
  return items.join('<span class="dir-crumb-sep">/</span>');
}

export function renderDirPicker() {
  const cur = rt.dirState.path;
  const crumb = $('#dirCurrent');
  if (crumb) {
    crumb.innerHTML = dirBreadcrumbHTML(cur);
    crumb.querySelectorAll('.dir-crumb').forEach((b) => {
      b.onclick = async () => {
        rt.dirState.path = b.dataset.path;
        await loadDirPicker();
      };
    });
  }
  const manual = $('#dirManual');
  if (manual && document.activeElement !== manual) manual.value = cur;
  const rootsSel = $('#dirRoots');
  if (rootsSel) {
    const roots = state.libRoots || [];
    rootsSel.innerHTML = `<option value="">已挂载的文件夹…</option>` +
      roots.map((r) =>
        `<option value="${esc(r.Path)}" ${r.Path === cur ? 'selected' : ''}>${esc(r.Path)}</option>`
      ).join('');
  }
  const pickBtn = $('#dirPick');
  const already = (state.libPaths || []).some((x) => normPath(x) === normPath(cur));
  if (pickBtn) {
    pickBtn.disabled = already;
    pickBtn.textContent = already ? '当前文件夹已添加' : '选择当前文件夹';
  }
  const contBtn = $('#dirPickContinue');
  if (contBtn) {
    contBtn.disabled = already;
    contBtn.textContent = already ? '当前文件夹已添加' : '选择并继续';
  }
  const upBtn = $('#dirUp');
  if (upBtn) upBtn.onclick = async () => {
    if (!rt.dirState) return;
    rt.dirState.path = parentDir(rt.dirState.path);
    await loadDirPicker();
  };

  const list = $('#dirList');
  const notes = [];
  if (rt.dirState.truncated) notes.push('子目录超过 500 个，只显示前 500 个；可以手动输入路径跳转。');
  if (!rt.dirState.mediaFiles) notes.push('当前文件夹没有直接包含视频文件，可继续进入子目录，或直接选择当前文件夹。');
  const truncatedNote = notes.length
    ? `<div class="muted dir-note">${notes.join(' ')}</div>`
    : '';
  const rows = rt.dirState.dirs.length
    ? rt.dirState.dirs.map((d) => {
      const selected = (state.libPaths || []).some((x) => normPath(x) === normPath(d.Path));
      return `<div class="dir-row">
        <button type="button" class="dir-open" data-path="${esc(d.Path)}">${selected ? '✓ ' : ''}${esc(d.Name)}</button>
        <button type="button" class="dir-choose" data-path="${esc(d.Path)}" ${selected ? 'disabled' : ''}>${selected ? '已选' : '选择'}</button>
      </div>`;
    }).join('')
    : '<div class="muted">没有子目录，可直接选择当前文件夹</div>';
  list.innerHTML = truncatedNote + rows;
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

export function addLibPath(p, opts) {
  p = String(p || '').replace(/\/+$/, '') || '/';
  if (!state.libPaths) state.libPaths = [];
  const dup = state.libPaths.find((x) => normPath(x) === normPath(p));
  if (dup) {
    toast('这个文件夹已经添加过了');
    return;
  }
  const overlapSelf = state.libPaths.find((x) => pathOverlap(x, p));
  if (overlapSelf) {
    toast(`与已添加的文件夹重叠：${overlapSelf}`, true);
    return;
  }
  const other = (state.libCache || []).find((l) => {
    if (state.libEdit && l.ID === state.libEdit.ID) return false;
    const paths = (l.Paths && l.Paths.length ? l.Paths : [l.Path]).filter(Boolean);
    return paths.some((x) => pathOverlap(x, p));
  });
  if (other) {
    const paths = (other.Paths && other.Paths.length ? other.Paths : [other.Path]).filter(Boolean);
    const exact = paths.some((x) => normPath(x) === normPath(p));
    const hit = paths.find((x) => pathOverlap(x, p)) || p;
    toast(exact
      ? `该文件夹已属于媒体库「${other.Name}」`
      : `该文件夹与媒体库「${other.Name}」的文件夹重叠：${hit}`, true);
    return;
  }
  state.libPaths.push(p);
  const keepOpen = !!(opts && opts.keepOpen);
  if (!keepOpen) $('#dirModal').classList.add('hidden');
  renderLibPathList();
  if (keepOpen) renderDirPicker();
  toast('已添加：' + p);
}

export function renderLibPathList() {
  const list = $('#libPathList');
  if (!list) return;
  const paths = state.libPaths || [];
  list.innerHTML = paths.length
    ? paths.map((p, i) => `<div class="path-item">
        <code title="${esc(p)}">${esc(p)}</code>
        <button type="button" data-action="remove-lib-path" data-idx="${i}">移除</button>
      </div>`).join('')
    : '<span class="muted">还没有文件夹，点「+ 添加文件夹」选择（至少需要一个）</span>';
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