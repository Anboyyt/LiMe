// 概览页与正在播放卡片
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, api, esc, fmtBytes, fmtUptime } from './core.js';
import { ensureStats } from './auth.js';
import { renderSideFoot } from './shell.js';
import { fmtCount, renderTaskRows } from './tasks.js';

// ---------- 正在播放卡片 ----------
// 时长：0:00 / 22:20；超过 1 小时才带小时段。
export function fmtClockTicks(ticks) {
  const sec = Math.max(0, Math.round((ticks || 0) / 10000000));
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  return h > 0
    ? `${h}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
    : `${m}:${String(s).padStart(2, '0')}`;
}

export function channelLabel(n) {
  if (n === 6) return '5.1';
  if (n === 8) return '7.1';
  if (n === 2) return '2.0';
  return n ? `${n}ch` : '';
}

export function nowRow(k, v) {
  return `<div class="now-row"><span class="now-k">${k}</span><span class="now-v">${v || '—'}</span></div>`;
}

// 一个会话一张紧凑卡：竖版海报 + 标题/进度 + 两列设备/媒体信息，
// 所有信息保持可见，多会话自动并排成网格。
// detail 来自 /Items/{id}，用来补 MediaSources（/Sessions 不保证带）。
export function nowPlayingCard(x, detail) {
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
export async function renderOverview() {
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

  // 后台任务进度交给全局轮询（startTaskPolling → taskPollTick，跑任务 5 秒/空闲 30 秒）
  // 局部刷新；这里不再整页 route()，避免每 3 秒闪一次、打断选中和悬停。
}