// 封面管理页与更换封面弹窗
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, TYPE_LABEL, api, esc, rt, state, toast } from './core.js';
import { handleAction } from './actions.js';
import { logout } from './auth.js';
import { route } from './shell.js';

// ---------- 系统 ----------
// ---------- 封面管理（电影/剧集自定义封面） ----------

export function closeCoverModal() {
  const m = $('#coverModal');
  if (!m || m.classList.contains('hidden')) return;
  m.classList.add('hidden');
  if (rt.coverChanged) {
    rt.coverChanged = false;
    route();
  }
}

export async function renderCovers() {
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

export async function openCoverModal(id, name) {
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

export function paintCoverBody(st) {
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
        rt.coverChanged = true;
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
        rt.coverChanged = true;
        paintCoverBody(next);
        toast(btn.dataset.cvReset === 'poster' ? '已恢复默认封面' : '已恢复默认背景图');
      } catch (e) {
        btn.disabled = false;
        toast(e.message || '恢复失败', true);
      }
    };
  });
}