// 片头片尾队列/规则、片源优先与片源名称格式设置
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, api, esc, fmtUnix, rt, toast } from './core.js';
import { paintUserTab } from './userdetail.js';

// ---------- 片头片尾精准提取队列 ----------
export const SEG_TARGET_STATUS = {
  queued: ['待跑', 'warn'],
  running: ['分析中', 'info'],
  done: ['完成', 'ok'],
  failed: ['失败', 'danger'],
};

export function segTargetSummaryText(r) {
  if (!r) return '读取中…';
  return `${r.Queued || 0} 待跑 · ${r.Running || 0} 分析中 · ${r.Done || 0} 完成 · ${r.Failed || 0} 失败`;
}

export function segmentExternalText(s) {
  if (!s || !s.SegmentExternalEnabled) return '已关闭';
  const e = s.SegmentExternal || {};
  const mode = e.Keyed ? 'API Key' : '匿名额度';
  let out = `TheIntroDB · ${mode} · 今日 ${e.RequestsToday || 0}/${e.DailyLimit || 0} · 命中 ${e.Hits || 0} · 无数据 ${e.Misses || 0} · 失败 ${e.Errors || 0}`;
  if (e.BackoffSeconds > 0) out += ` · 退避 ${e.BackoffSeconds}s`;
  return out;
}
export function segTargetRowsHTML(r) {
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
  return `<details class="seg-targets-fold"${rt.segTargetsOpen ? ' open' : ''}>
    <summary>已加入的季（最近 ${list.length} 条）</summary>
    <div class="seg-target-list">${rows}</div>
  </details>`;
}
export function scheduleSegTargetPoll(r) {
  clearTimeout(rt.segTargetPollTimer);
  if (!r || !((r.Queued || 0) + (r.Running || 0))) return;
  rt.segTargetPollTimer = setTimeout(() => {
    if (!$('#segmentTargets')) return;
    refreshSegmentTargets().catch(() => {});
  }, 4000);
}

export async function refreshSegmentTargets() {
  const r = await api('/web/api/segments/targets');
  const sum = $('#segmentTargetSummary');
  if (sum) sum.textContent = segTargetSummaryText(r);
  const box = $('#segmentTargets');
  if (box) {
    const prev = box.querySelector('details.seg-targets-fold');
    if (prev) rt.segTargetsOpen = prev.open;
    box.innerHTML = segTargetRowsHTML(r);
  }
  scheduleSegTargetPoll(r);
  return r;
}

// ---------- 片源优先 ----------
export const SOURCE_RANGE_LABELS = {
  dv: 'DV',
  'hdr10+': 'HDR10+',
  hdr10: 'HDR10',
  hlg: 'HLG',
  hdr: 'HDR',
  sdr: 'SDR',
};
export const SOURCE_RANGE_DEFAULT = ['dv', 'hdr10+', 'hdr10', 'hlg', 'hdr', 'sdr'];
export const SOURCE_PRESETS = {
  quality: { order: ['dv', 'hdr10+', 'hdr10', 'hlg', 'hdr', 'sdr'], resolution: 'first' },
  sdr: { order: ['sdr', 'dv', 'hdr10+', 'hdr10', 'hlg', 'hdr'], resolution: 'range' },
  hdr: { order: ['hdr10+', 'hdr10', 'hlg', 'hdr', 'dv', 'sdr'], resolution: 'range' },
  dv: { order: ['dv', 'hdr10+', 'hdr10', 'hlg', 'hdr', 'sdr'], resolution: 'range' },
};

export function normalizeSourceOrder(order) {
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

export function sourceOrderRowsHTML(order) {
  return normalizeSourceOrder(order).map((tier) => `
    <div class="pref-row" data-pref-tier="${esc(tier)}" data-sort-row>
      <span class="pref-name">${esc(SOURCE_RANGE_LABELS[tier] || tier)}</span>
    </div>`).join('');
}

export function sourcePrefEditorHTML(prefix, pref, opts) {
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

export function sourceOrderLabel(pref) {
  const p = pref || {};
  const order = normalizeSourceOrder(p.RangeOrder).map((tier) => SOURCE_RANGE_LABELS[tier] || tier).join(' > ');
  const mode = p.Resolution === 'range' ? '动态范围优先' : '分辨率优先';
  return order + ' · ' + mode + (Number(p.MaxHeight) ? ` · 最高 ${Number(p.MaxHeight)}p` : '');
}

export function readSourcePref(prefix) {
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

export function applySourcePreset(root, name) {
  const preset = SOURCE_PRESETS[name];
  if (!root || !preset) return;
  const prefix = root.getAttribute('data-prefix');
  const box = document.getElementById(prefix + 'Order');
  if (box) box.innerHTML = sourceOrderRowsHTML(preset.order);
  const res = document.getElementById(prefix + 'Resolution');
  if (res) res.value = preset.resolution;
}

export async function saveSourcePreference(scope, userId) {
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
  if (scope === 'user' && rt.userDetail) await paintUserTab('playback');
}

// ---------- 片源名称格式 ----------
export const SOURCE_NAME_FIELDS = [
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
export const SOURCE_NAME_SAMPLE = {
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

export function sourceNameFieldLabel(key) {
  const hit = SOURCE_NAME_FIELDS.find(([k]) => k === key);
  return hit ? hit[1] : key;
}

export function sourceNameRowHTML(key, checked) {
  return `<div class="pref-row" data-sn-field-row="${esc(key)}" data-sort-row>
    <label class="check-field">
      <input type="checkbox" data-sn-field="${esc(key)}" ${checked ? 'checked' : ''}>
      <span>${esc(sourceNameFieldLabel(key))}</span>
    </label>
  </div>`;
}

export function sourceNameEditorHTML(data) {
  const fallback = {
    Fields: ['part', 'range', 'resolution', 'fps', 'size', 'bitrate', 'platform', 'group'],
    Separator: ' · ',
    Compact: false,
  };
  const fmt = (data && data.Format) || fallback;
  rt.sourceNamePresets = (data && data.Presets) || {};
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

export function sourceNameSelectedFields() {
  return Array.prototype.map.call(
    document.querySelectorAll('.source-name-editor [data-sn-field]'),
    (el) => (el.checked ? el.getAttribute('data-sn-field') : ''),
  ).filter(Boolean);
}

export function paintSourceNamePreview() {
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

export function applySourceNamePreset(name) {
  const preset = rt.sourceNamePresets[name];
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

export async function saveSourceNameFormat() {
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