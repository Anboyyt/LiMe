// 条目详情、子项列表、复制/下载/本地播放
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, LOCAL_PLAYERS, TYPE_LABEL, api, esc, fmtBytes, fmtTicks, state, store, toast } from './core.js';
import { itemCard } from './libraries.js';

// ---------- 条目详情 ----------
export async function renderItem(id) {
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
    const diag = [];
    const streams = (s.MediaStreams || []).map((m) => {
      const parts = [m.Type, m.Codec];
      if (m.Width) parts.push(`${m.Width}x${m.Height}`);
      if (m.Channels) parts.push(`${m.Channels}ch`);
      const vrt = String(m.VideoRangeType || '').toUpperCase();
      if (vrt.startsWith('DOVI')) parts.push(m.VideoDoViTitle || 'Dolby Vision');
      else if (vrt === 'HDR10PLUS') parts.push('HDR10+');
      else if (m.VideoRange && m.VideoRange !== 'SDR') parts.push(m.VideoRange);
      // 媒体信息诊断：杜比视界轨道展示库里的原始字段 + 两种协议口径的输出，
      // 下次某播放器显示不对时能直接对照是数据还是口径问题。
      if (m.Type === 'Video' && (vrt.startsWith('DOVI') || String(m.VideoRange || '').toUpperCase().includes('DOVI'))) {
        const raw = m.VideoRange || '∅';
        const embyRange = vrt.startsWith('DOVI') ? 'DOVI' : raw;
        const db = [
          `video_range=${raw}`,
          `range_type=${m.VideoRangeType || '∅'}`,
          `dv_profile=${m.DvProfile ?? '∅'}`,
          `compat=${m.DvBlSignalCompatibilityId ?? '∅'}`,
          `rpu=${m.RpuPresentFlag ?? '∅'}`,
          `bl=${m.BlPresentFlag ?? '∅'}`,
          `transfer=${m.ColorTransfer || '∅'}`,
        ].join(' ');
        diag.push(`<div class="muted" style="font-size:11px;margin-top:4px;word-break:break-all">诊断：${esc(db)}；Jellyfin=${esc(`${raw}/${m.VideoRangeType || '∅'}`)}；Emby=${esc(`${embyRange}/${m.VideoRangeType || '∅'}`)}；标题=${esc(m.VideoDoViTitle || '∅')}</div>`);
      }
      return parts.filter(Boolean).join(' ');
    }).join(' · ');
    return `<tr>
      <td>${esc(s.Name || 'Default')}<div class="muted" style="font-size:11px;word-break:break-all">${esc(s.Path)}</div></td>
      <td>${esc(s.Container || '—')}<div class="muted" style="font-size:11px">${fmtBytes(s.Size)}</div></td>
      <td class="muted" style="max-width:260px">${esc(streams)}${diag.join('')}</td>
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
      decoding="async">`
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

export function renderChildren(title, items) {
  if (!items.length) return '';
  return `<div class="panel">
    <h3>${title}</h3>
    <div class="grid">${items.map(itemCard).join('')}</div>
  </div>`;
}

export function showPlayer(url, container) {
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

export async function copyText(text, message = '已复制') {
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
export async function downloadSource(el) {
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
export async function playWithLocalPlayer(itemId, sourceId) {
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

export async function downloadPlaylist(itemId, sourceId) {
  const sel = $('#localPlayer');
  const player = (sel && sel.value) || store.get('lime.localPlayer.v2') || 'potplayer';
  store.set('lime.localPlayer.v2', player);
  const r = await api(`/web/api/play-target?itemId=${encodeURIComponent(itemId)}` +
    `&sourceId=${encodeURIComponent(sourceId)}&player=${encodeURIComponent(player)}`);
  window.location.href = r.M3uUrl;
}