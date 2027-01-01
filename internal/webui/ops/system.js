// 系统页（基础/存储/刮削等各标签页）
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, SECRET_MASK, api, esc, fmtBytes, fmtDuration, fmtUnix, fmtUptime, state } from './core.js';
import { ensureStats } from './auth.js';
import { renderSegmentLibraryRules } from './keys.js';
import { scrapeTimeoutLabel } from './notify.js';
import { paintSourceNamePreview, scheduleSegTargetPoll, segTargetRowsHTML, segTargetSummaryText, segmentExternalText, sourceNameEditorHTML, sourcePrefEditorHTML } from './segments.js';
import { METADATA_LANGUAGES, POSTER_LANGUAGES, metadataLangLabel, posterCodesOf, posterModeOf, posterPrefLabel } from './langs.js';

export async function renderSystem() {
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
  queueMicrotask(() => {
    const modeEl = $('#globalPosterMode');
    const row = $('#globalPosterLangsRow');
    if (!modeEl || !row) return;
    const sync = () => row.classList.toggle('hidden', modeEl.value !== 'codes');
    modeEl.onchange = sync;
    sync();
  });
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

  const curMetaLang = settings.MetadataLanguage || 'zh-CN';
  const curPosterPref = settings.PosterLanguage || 'zh,en';
  const curPosterMode = posterModeOf(curPosterPref);
  const curPosterCodes = posterCodesOf(curPosterPref);
  const metaLangOpts = METADATA_LANGUAGES.map(([v, label]) =>
    `<option value="${v}" ${v === curMetaLang ? 'selected' : ''}>${esc(label)}（${v}）</option>`).join('');
  const posterModeOpts = [['original', '原语言'], ['textless', '无字优先'], ['codes', '指定语言（按顺序回退）']]
    .map(([v, label]) => `<option value="${v}" ${v === curPosterMode ? 'selected' : ''}>${label}</option>`).join('');
  const posterLangOpts = (idx) => {
    const cur = curPosterCodes[idx] || '';
    return [['', '不选']].concat(POSTER_LANGUAGES).map(([v, label]) =>
      `<option value="${v}" ${v === cur ? 'selected' : ''}>${esc(label)}</option>`).join('');
  };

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
    <div class="panel" data-sys="scrape"><h3>语言与海报</h3>
      <div class="kv">
        <div><b>当前元数据语言</b><span>${esc(metadataLangLabel(curMetaLang))}（${esc(curMetaLang)}）</span></div>
        <div><b>当前默认海报语言</b><span>${esc(posterPrefLabel(curPosterPref))}</span></div>
      </div>
      <div class="row" style="margin-top:12px">
        <span class="muted">元数据语言</span>
        <select id="globalMetaLang" style="max-width:220px">${metaLangOpts}</select>
        <span class="muted">默认海报语言</span>
        <select id="globalPosterMode" style="max-width:220px">${posterModeOpts}</select>
      </div>
      <div class="row" style="margin-top:10px" id="globalPosterLangsRow">
        <span class="muted">首选</span>
        <select id="globalPosterLang1" style="max-width:150px">${posterLangOpts(0)}</select>
        <span class="muted">次选</span>
        <select id="globalPosterLang2" style="max-width:150px">${posterLangOpts(1)}</select>
        <span class="muted">备选</span>
        <select id="globalPosterLang3" style="max-width:150px">${posterLangOpts(2)}</select>
      </div>
      <div class="row" style="margin-top:12px">
        <button class="primary" data-action="save-settings" data-save-group="lang">保存语言设置</button>
      </div>
      <p class="muted" style="margin:8px 0 0">元数据语言影响标题、简介、演员名和类型名；默认海报语言只影响电影 / 剧集海报，两者互相独立，可以在每个媒体库的「编辑 → 高级设置」里单独覆盖（例如日漫库选原语言海报、元数据仍用中文）。回退顺序：目标语言 → 无字 → 原语言 → 英文 → 任意。改完只影响之后的刮削；已有条目在对应媒体库点「重新刮削本库」或「重下本库海报」。</p>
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
    <div class="panel" data-sys="basic"><h3>AI 找片</h3>
      <div class="kv">
        <div><b>AI 找片</b><span>${settings.AISearchEnabled ? '已启用' : '已关闭'}</span></div>
        <div><b>接口地址</b><span>${esc(settings.AISearchBaseURL || '未配置')}</span></div>
        <div><b>模型</b><span>${esc(settings.AISearchModel || '未配置')}</span></div>
        <div><b>API Key</b><span>${settings.AISearchAPIKeySet ? '已设置' : '未设置'}</span></div>
      </div>
      <div class="row" style="margin-top:12px">
        <label class="check-field"><input type="checkbox" id="aiSearchEnabled" ${settings.AISearchEnabled ? 'checked' : ''}><span>启用 AI 找片</span></label>
        <input id="aiSearchBaseURL" placeholder="接口地址，如 https://api.deepseek.com/v1" style="min-width:280px" value="${esc(settings.AISearchBaseURL || '')}">
        <input id="aiSearchModel" placeholder="模型，如 deepseek-chat" style="max-width:200px" value="${esc(settings.AISearchModel || '')}">
        <input id="aiSearchAPIKey" type="password" autocomplete="off" placeholder="${settings.AISearchAPIKeySet ? esc(settings.AISearchAPIKeyHint || '已设置，留空不改') : 'API Key'}" style="max-width:260px">
        <button class="primary" data-action="save-settings" data-save-group="ai">保存 AI 设置</button>
      </div>
      <p class="muted" style="margin:8px 0 0">在媒体端搜索页输入一句话（例如「2010 年后 8 分以上的韩国犯罪片」），由这里配置的 OpenAI 兼容接口解析成筛选条件再查本地库。Key 只存本机数据库、不回显明文；不启用时媒体端不显示入口，不影响其它功能。</p>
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
        <label class="field">
          <span>杜比视界 VideoRange</span>
          <select id="doviRangeMode">
            <option value="auto" ${settings.DoviRangeMode !== 'always' ? 'selected' : ''}>自动（/emby 输出 DOVI）</option>
            <option value="always" ${settings.DoviRangeMode === 'always' ? 'selected' : ''}>全部客户端输出 DOVI</option>
          </select>
        </label>
      </div>
      <div class="sys-actions">
        <button class="primary" data-action="save-settings" data-save-group="playback">保存起播</button>
      </div>
      <p class="muted" style="margin:8px 0 0">跟跳 auto 最多等 500ms，成功直接给 CDN 地址，失败/超时回退原 302，连续失败 3 次熔断 5 分钟。走 PanSave 反代且开启多人同播时，这里会被同播逻辑接管，DirectStreamUrl 保持反代地址。保存即时生效，不用重启。</p>
      <p class="muted" style="margin:6px 0 0">杜比视界 VideoRange：自动时 /emby 前缀按 Emby 老口径写 DOVI，Jellyfin 路径保持 HDR + 细分 VideoRangeType；有只读 VideoRange 的播放器（如部分 Mac 客户端）仍显示 HDR 时改成「全部客户端输出 DOVI」。</p>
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

export function storageRowsHTML(s) {
  if (!s) return '<div><b>状态</b><span>正在加载图片统计…</span></div>';
  return [
    ['图片文件', `${s.Images || 0} 个 · ${fmtBytes(s.ImageBytes)}`],
    ['无引用图片', `${s.Orphans || 0} 个 · ${fmtBytes(s.OrphanBytes)}`],
    ['缩放缓存', `${s.Cache || 0} 个 · ${fmtBytes(s.CacheBytes)}`],
  ].map(([k, v]) => `<div><b>${k}</b><span>${esc(v)}</span></div>`).join('');
}

export async function loadStoragePanel(refresh) {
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

export function updateStorageRows(s) {
  const el = $('#storageRows');
  if (el) el.innerHTML = storageRowsHTML(s);
}

export function applySystemTab() {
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
export function formFieldKey(el) {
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

export function snapshotFormValues(root, skipPanel) {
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

export function restoreFormValues(snap) {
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