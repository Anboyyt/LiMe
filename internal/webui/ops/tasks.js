// 待处理页与任务面板（扫描/刮削进度、轮询）
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, FAILURE_KIND, TYPE_LABEL, api, esc, fmtNextRun, fmtUnix, rt, state, toast } from './core.js';

// ---------- 待处理 ----------
export async function renderAttention(force) {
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
export async function ensureAttentionList(kind, force) {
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

export function mergeAttentionList(kind, data) {
  if (!data) return;
  if (data.Counts) state.attention.Counts = data.Counts;
  if (kind === 'notmdb') state.attention.NoTmdb = data.NoTmdb || [];
  else if (kind === 'failures') state.attention.Failures = data.Failures || [];
  else if (kind === 'missing') state.attention.MissingArt = data.MissingArt || [];
  else if (kind === 'dups') state.attention.Duplicates = data.Duplicates || [];
}

export function paintAttention() {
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

export async function retryAttention(ids) {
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

export const TASK_STATE_LABEL = {
  running: '运行中', queued: '排队中', paused: '已暂停', idle: '空闲', partial: '未跑完', error: '出错', off: '未启用',
};
export const TASK_PHASE_LABEL = {
  walk: '遍历目录', apply: '写库', commit: '提交事务', index: '建索引',
  prune: '清理', cleanup: '清理空壳', optimize: '优化数据库',
};
export const TASK_POST_PHASE = { index: true, prune: true, cleanup: true, optimize: true };

export function taskDot(st) {
  return st === 'running' ? 'running'
    : st === 'error' ? 'fail'
      : st === 'partial' ? 'partial'
        : st === 'queued' ? '' : st === 'paused' ? '' : st === 'off' ? '' : 'done';
}
export function fmtCount(n) {
  n = n || 0;
  if (n >= 100000000) return (n / 100000000).toFixed(1) + '亿';
  if (n >= 10000) return (n / 10000).toFixed(1) + '万';
  return String(n);
}
export function pctLabel(cur, total) {
  if (!total || total <= 0) return '0';
  const p = (cur * 100) / total;
  return p > 0 && p < 10 ? p.toFixed(1) : String(Math.round(p));
}
export function determinateBar(cur, total, label) {
  // 宽度用小数，29 万条里前几百条的进度也能看到一条细线；
  // 文案的百分比同样保留小数（<10% 时），不再四舍五入成 0。
  const pct = Math.min(100, total > 0 ? (cur * 100) / total : 0);
  return `<div class="task-bar"><div class="play-bar"><i style="width:${pct.toFixed(2)}%"></i></div>
    <span class="muted">${label || `${fmtCount(cur)}/${fmtCount(total)}（${pctLabel(cur, total)}%）`}</span></div>`;
}
export function indeterminateBar(label) {
  return `<div class="task-bar"><div class="play-bar indeterminate"><i></i></div>
    <span class="muted">${label}</span></div>`;
}

// 扫描的进度按阶段分三种：
//   1. 收尾阶段（建索引/清理/优化）有独立计数就画独立进度；
//   2. 遍历结束、写库总数已知才画真实百分比；
//   3. 遍历中分母未知，只画不确定条 + 已遍历数，绝不拿旧库片源数硬算。
export function scanProgressHTML(t) {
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
export const FAILURE_LABEL = {
  strm_empty: 'STRM 为空', strm_missing: '文件不存在',
  strm_permission: '无读权限', strm_read: 'STRM 读取失败',
  nfo_read: 'NFO 读取失败', nfo_encoding: 'NFO 编码非 UTF-8',
  nfo_xml: 'NFO 解析失败', img_missing: 'NFO 声明图片缺失',
  dir_unreadable: '目录不可读', db_write: '写库失败', other: '其他',
};

// 失败原因默认折叠在扫描卡片下面，点开能看到类别、数量和样例路径。
// 数据来自 Status（已持久化），日志轮转掉也还能查。
export function failureReasonsHTML(t) {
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

// 任务卡片的元信息一行（详情 / 排队 / 阶段 / 空转 / 定时）。整块渲染与增量更新共用。
export function taskMeta(t) {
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
  return meta.join(' · ') || '—';
}

// 进度条形态：形态变化才重绘整行，形态没变只就地更新宽度与文字。
export function taskBarMode(t) {
  if (t.State !== 'running' || t.GateQueued) return 'none';
  if (t.Key === 'scan') {
    if (t.Phase && TASK_POST_PHASE[t.Phase]) return t.PhaseTotal > 0 ? 'det' : 'ind';
    return t.WalkDone && t.Total > 0 ? 'det' : 'ind';
  }
  return t.Total > 0 ? 'det' : 'ind';
}

export function taskBarHTML(t) {
  const mode = taskBarMode(t);
  if (mode === 'none') return '';
  if (t.Key === 'scan') return scanProgressHTML(t);
  if (mode === 'det') {
    return determinateBar(t.Processed || 0, t.Total,
      `${fmtCount(t.Processed || 0)}/${fmtCount(t.Total)}（${pctLabel(t.Processed || 0, t.Total)}%）`);
  }
  return indeterminateBar(t.Key === 'segment' ? '分析中' : '处理中');
}

export function renderTaskRows(taskAct) {
  return ((taskAct && taskAct.Tasks) || []).map((t) => {
    const actions = (t.Actions || []).map((a) =>
      `<button class="task-btn${a.Key === 'stop' || a.Key === 'disable' ? ' danger' : ''}"
         data-action="task-ctrl" data-key="${esc(t.Key)}" data-ctrl="${esc(a.Key)}">${esc(a.Label)}</button>`).join('');
    return `<div class="task-row" data-task-key="${esc(t.Key)}">
      <span class="dot ${taskDot(t.State)}"></span>
      <div class="task-main">
        <div class="task-title">${esc(t.Title)}
          <span class="task-state state-${esc(t.State)}">${esc(TASK_STATE_LABEL[t.State] || t.State)}</span></div>
        <div class="task-meta muted">${taskMeta(t)}</div>
        ${taskBarHTML(t)}
        ${failureReasonsHTML(t)}
      </div>
      ${actions ? `<div class="task-actions">${actions}</div>` : ''}
    </div>`;
  }).join('') || '<p class="muted" style="margin:0">没有后台任务</p>';
}

// 结构签名：只有任务集合/按钮/失败原因/进度条形态变化才整块重绘；
// 否则只更新状态文字、进度条与元信息，保住悬停与键盘焦点。
export function taskPanelSignature(data) {
  const tasks = (data && data.Tasks) || [];
  return JSON.stringify([
    data && data.Running ? 1 : 0,
    tasks.map((t) => [
      t.Key, t.Title,
      (t.Actions || []).map((a) => a.Key + ':' + a.Label),
      t.GateQueued ? 1 : 0,
      (t.FailedReasons || []).length,
      taskBarMode(t),
    ]),
  ]);
}

export function taskPanelHTML(data) {
  return `<h3>后台任务 ${data && data.Running
    ? `<span class="task-running-tag">${data.Running} 个进行中</span>` : ''}</h3>
    <div class="task-list">${renderTaskRows(data)}</div>`;
}

export function updateTaskPanel(panel, data) {
  const tasks = (data && data.Tasks) || [];
  const sig = taskPanelSignature(data);
  const rows = panel.querySelectorAll('.task-row');
  if (panel.dataset.taskSig === sig && rows.length === tasks.length) {
    tasks.forEach((t, i) => {
      const row = rows[i];
      const dot = row.querySelector('.dot');
      if (dot) dot.className = 'dot ' + taskDot(t.State);
      const state = row.querySelector('.task-state');
      if (state) {
        state.className = 'task-state state-' + String(t.State || '').replace(/[^a-zA-Z_-]/g, '');
        state.textContent = TASK_STATE_LABEL[t.State] || t.State || '';
      }
      const meta = row.querySelector('.task-meta');
      const metaHTML = taskMeta(t);
      if (meta && meta.innerHTML !== metaHTML) meta.innerHTML = metaHTML;
      // 进度条只换自己的 DOM（里面没有可交互元素），按钮与焦点不受影响。
      const barHTML = taskBarHTML(t);
      if (row.dataset.barHtml !== barHTML) {
        const bar = row.querySelector('.task-bar');
        if (bar && barHTML) bar.outerHTML = barHTML;
        row.dataset.barHtml = barHTML;
      }
    });
    return;
  }
  panel.dataset.taskSig = sig;
  panel.innerHTML = taskPanelHTML(data);
  panel.querySelectorAll('.task-row').forEach((row, i) => {
    if (tasks[i]) row.dataset.barHtml = taskBarHTML(tasks[i]);
  });
}

// 轮询节奏：有任务在跑 5 秒一轮（落盘/推进要跟手）；全部空闲改 30 秒，避免空刷接口。
// setTimeout 串行调度：这一轮返回后再排下一轮，慢请求不会堆积。
export const TASK_POLL_BUSY_MS = 5000;
export const TASK_POLL_IDLE_MS = 30000;

export function isOverviewHash() {
  const hash = location.hash || '#/overview';
  return hash === '#/' || hash === '#/overview';
}

export function startTaskPolling() {
  if (rt.taskPollTimer) clearTimeout(rt.taskPollTimer);
  // 刚路由到总览或刚点过任务按钮：很快拉一次，拿到真实状态后再决定节奏。
  rt.taskPollTimer = setTimeout(taskPollTick, 300);
}

export async function taskPollTick() {
  rt.taskPollTimer = null;
  let busy = false;
  if (!document.hidden && isOverviewHash()) {
    const panel = $('#taskPanel');
    if (panel) {
      try {
        const data = await api('/web/api/tasks/active');
        if (panel.isConnected) {
          updateTaskPanel(panel, data);
          busy = !!((data && data.Running) || 0);
        }
      } catch (e) {
        // 路由切走后旧请求按 stale 失败，忽略即可。
      }
    }
  }
  if (isOverviewHash()) {
    rt.taskPollTimer = setTimeout(taskPollTick, busy ? TASK_POLL_BUSY_MS : TASK_POLL_IDLE_MS);
  }
}