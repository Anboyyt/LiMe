// 全局动作分发 handleAction（按钮/[data-action] 的增删改查操作）
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, SECRET_MASK, api, confirmDialog, esc, rt, state, toast } from './core.js';
import { ensureStats, isAdmin } from './auth.js';
import { addCollectionMovie, closeCollectionEditor, openCollectionEditor, removeCollectionMovie, renderCollections, saveCollectionEditor, scrollToCollectionsList, searchCollectionMovies } from './collections.js';
import { openCoverModal, renderCovers } from './covers.js';
import { openPwModal, pollGeoDownload } from './dialogs.js';
import { copyText, downloadPlaylist, downloadSource, playWithLocalPlayer, showPlayer } from './items.js';
import { closeLibModal, fetchPage, focusLibForm, KIND_DESC, KIND_LABEL, libSettingsPayloadFromForm, openDirPicker, openLibraryEditor, openNewLibrary, renderLibPathList, renderLibraries, resetLibSettingsForm } from './libraries.js';
import { reloadLogRows, renderLogs, setLogFollowBtn, startLogFollow, stopLogFollow } from './logs.js';
import { refreshSegmentTargets, saveSourceNameFormat, saveSourcePreference } from './segments.js';
import { route } from './shell.js';
import { applySystemTab, loadStoragePanel, restoreFormValues, snapshotFormValues } from './system.js';
import { ensureAttentionList, paintAttention, renderAttention, retryAttention } from './tasks.js';
import { cachedUser, closeUserDetail, openUserDetail, paintUserTab, saveUserLibraries, saveUserPolicy } from './userdetail.js';
import { accessSummary, readAccessForm, renderVerdict, updatePresenceCells } from './users.js';

// ---------- 动作 ----------
export async function handleAction(action, el) {
  switch (action) {
    case 'open-item':
      location.hash = '#/item/' + encodeURIComponent(el.dataset.id);
      break;
    case 'back':
      history.length > 1 ? history.back() : (location.hash = '#/overview');
      break;
    case 'sys-tab':
      state.systemTab = el.dataset.tab || 'basic';
      applySystemTab();
      break;
    case 'collection-save-settings': {
      const enEl = $('#colEnabled');
      const autoEl = $('#colAuto');
      const groupEl = $('#colGroup');
      const body = {};
      if (enEl) body.CollectionsEnabled = enEl.checked;
      if (autoEl) body.CollectionsAutoEnabled = autoEl.checked;
      if (groupEl) body.CollectionsGroupInLibrary = groupEl.checked;
      await api('/web/api/settings', { method: 'PUT', body: JSON.stringify(body) });
      toast('合集开关已保存');
      await renderCollections();
      break;
    }
    case 'collection-filter':
      state.colSearch = (($('#colSearch') && $('#colSearch').value) || '').trim();
      state.colSource = ($('#colSource') && $('#colSource').value) || '';
      state.colLibrary = ($('#colLibrary') && $('#colLibrary').value) || '';
      state.colStart = 0;
      await renderCollections();
      scrollToCollectionsList();
      break;
    case 'collection-page':
      state.colStart = Math.max(0, parseInt(el.dataset.start || '0', 10) || 0);
      await renderCollections();
      scrollToCollectionsList();
      break;
    case 'collection-new':
      await openCollectionEditor('');
      break;
    case 'collection-edit':
      await openCollectionEditor(el.dataset.id);
      break;
    case 'collection-close':
      closeCollectionEditor();
      break;
    case 'collection-save':
      await saveCollectionEditor();
      break;
    case 'collection-movie-search':
      await searchCollectionMovies();
      break;
    case 'collection-add-movie':
      addCollectionMovie(el.dataset.id);
      break;
    case 'collection-remove-movie':
      removeCollectionMovie(el.dataset.id);
      break;
    case 'collection-toggle': {
      const hidden = el.dataset.hidden === '1';
      await api('/web/api/collections/' + encodeURIComponent(el.dataset.id), {
        method: 'PUT', body: JSON.stringify({ Hidden: hidden }),
      });
      toast(hidden ? '已隐藏合集' : '已显示合集');
      await renderCollections();
      break;
    }
    case 'collection-delete': {
      if (!confirm(`确定删除手动合集「${el.dataset.name || ''}」？合集内的电影不会被删除。`)) break;
      await api('/web/api/collections/' + encodeURIComponent(el.dataset.id), { method: 'DELETE' });
      toast('合集已删除');
      await renderCollections();
      break;
    }
    case 'attention-tab':
      state.attentionTab = el.dataset.tab || 'notmdb';
      paintAttention();
      ensureAttentionList(state.attentionTab).then(paintAttention);
      break;
    case 'attention-refresh':
      await renderAttention(true);
      break;
    case 'retry-one':
      await retryAttention([el.dataset.id]);
      break;
    case 'retry-selected': {
      const ids = Array.from(document.querySelectorAll('.attn-check:checked')).map((x) => x.value);
      await retryAttention(ids);
      break;
    }
    case 'art-backfill': {
      await api('/web/api/artwork/backfill', { method: 'POST' });
      toast('已开始补齐缺图，进度见概览「后台任务」');
      setTimeout(() => renderAttention(true), 3000);
      break;
    }
    case 'retry-all-failures': {
      await api('/web/api/scrape/retry-failed', { method: 'POST' });
      toast('已开始重试全部失败条目，进度见概览「后台任务」');
      setTimeout(() => renderAttention(true), 3000);
      break;
    }
    case 'test-same-entry': {
      const url = ($('#sameStreamEntries').value || '').trim();
      if (!url) throw new Error('先填 PanSave 反代地址');
      const r = await api('/web/api/same-stream/probe',
        { method: 'POST', body: JSON.stringify({ Url: url }) });
      if (r.Ok) {
        toast(`反代可达（HTTP ${r.Status}）`);
      } else {
        toast(`反代不可达：${r.Error || ('HTTP ' + r.Status)}`, true);
      }
      break;
    }
    case 'test-same-host': {
      let url = ($('#sameStreamProbeUrl') && $('#sameStreamProbeUrl').value || '').trim();
      if (!url) {
        const hosts = ($('#sameStreamHosts') && $('#sameStreamHosts').value || '').split(',')[0].trim();
        if (!hosts) throw new Error('先填公网测试地址或对外域名');
        url = 'https://' + hosts;
      }
      if (!/^https?:\/\//i.test(url)) url = 'https://' + url;
      const r = await api('/web/api/same-stream/probe-host',
        { method: 'POST', body: JSON.stringify({ Url: url }) });
      if (!r.Ok) {
        toast(`公网不可达：${r.Error || ('HTTP ' + r.Status)}`, true);
        break;
      }
      let msg = `公网可达（HTTP ${r.Status}，LiMe ${r.Version || ''}）`;
      msg += r.Proxied ? ' · 反代特征：有（通常是 PanSave）' : ' · 反代特征：无（可能是直连 LiMe）';
      if (r.HostMatches === false) msg += `\nLocalAddress 不一致：${r.LocalAddress}`;
      toast(msg.trim());
      break;
    }
    case 'save-settings': {
      // 同一套保存逻辑被多个页面复用，读不到的字段就跳过。
      const val = (sel) => {
        const el = $(sel);
        return el ? (el.value || '').trim() : undefined;
      };
      const body = {};
      // 系统页每个保存按钮带 data-save-group，只提交自己面板的播放类设置。
      // 否则在「并发」点保存会把「多人同播」一起带上，还会弹出无关的确认框。
      const saveGroup = (el && el.dataset && el.dataset.saveGroup) || '';
      const want = (g) => !saveGroup || saveGroup === g;
      const key = val('#tmdbKey');
      const proxy = val('#tmdbProxy');
      if (proxy !== undefined) body.Proxy = proxy;
      const scanDailyAt = val('#scanDailyAt');
      if (scanDailyAt !== undefined) body.ScanDailyAt = scanDailyAt;
      const scrapeDailyAt = val('#scrapeDailyAt');
      if (scrapeDailyAt !== undefined) body.ScrapeDailyAt = scrapeDailyAt;
      const colDailyAt = val('#colDailyAt');
      if (colDailyAt !== undefined) body.CollectionDailyAt = colDailyAt;
      const scrapeTimeoutEl = $('#scrapeTimeout');
      if (scrapeTimeoutEl) body.ScrapeTimeoutSeconds = parseInt(scrapeTimeoutEl.value || '21600', 10);
      const posterSizeEl = $('#posterSize');
      if (posterSizeEl) body.PosterSize = posterSizeEl.value;
      const backdropSizeEl = $('#backdropSize');
      if (backdropSizeEl) body.BackdropSize = backdropSizeEl.value;
      const episodeStillsEl = $('#episodeStills');
      if (episodeStillsEl) body.EpisodeStills = episodeStillsEl.value === '1';
      const stillSizeEl = $('#stillSize');
      if (stillSizeEl) body.StillSize = stillSizeEl.value;
      const stallAfterEl = $('#stallAfterMin');
      if (want('stall') && stallAfterEl) {
        body.StallAlertSeconds = Math.max(1, parseInt(stallAfterEl.value || '2', 10)) * 60;
        const cooldownEl = $('#stallCooldownMin');
        body.StallCooldownSeconds = Math.max(1, parseInt((cooldownEl && cooldownEl.value) || '10', 10)) * 60;
      }
      if (want('lang')) {
        const metaLang = val('#globalMetaLang');
        if (metaLang !== undefined) body.MetadataLanguage = metaLang;
        const posterMode = val('#globalPosterMode');
        if (posterMode !== undefined) {
          if (posterMode === 'original' || posterMode === 'textless') {
            body.PosterLanguage = posterMode;
          } else {
            const codes = [1, 2, 3]
              .map((i) => val('#globalPosterLang' + i))
              .filter(Boolean)
              .filter((c, i, arr) => arr.indexOf(c) === i);
            body.PosterLanguage = codes.join(',');
          }
        }
      }
      const realtimeEl = $('#realtimeMonitor');
      if (realtimeEl) body.RealtimeMonitor = realtimeEl.checked;
      const personMatchEl = $('#searchPersonMatch');
      if (personMatchEl) body.SearchPersonMatch = personMatchEl.value;
      const matchOrderEl = $('#searchMatchOrder');
      if (matchOrderEl) body.SearchMatchOrder = matchOrderEl.value;
      const actorOnlyEl = $('#searchPersonActorOnly');
      if (actorOnlyEl) body.SearchPersonActorOnly = actorOnlyEl.checked;
      const nextUpIncludeEl = $('#nextupIncludeResumable');
      if (nextUpIncludeEl) body.NextUpIncludeResumable = nextUpIncludeEl.checked;
      const nextUpLookbackEl = $('#nextupLookbackDays');
      if (nextUpLookbackEl) body.NextUpLookbackDays = parseInt(nextUpLookbackEl.value || '365', 10);
      const seriesViewEl = $('#seriesView');
      if (seriesViewEl) body.SeriesView = seriesViewEl.value;
      const colEnabledEl = $('#collectionsEnabled');
      if (want('collection') && colEnabledEl) {
        body.CollectionsEnabled = colEnabledEl.checked;
        const colAutoEl = $('#collectionsAutoEnabled');
        if (colAutoEl) body.CollectionsAutoEnabled = colAutoEl.checked;
        const colGroupEl = $('#collectionsGroupInLibrary');
        if (colGroupEl) body.CollectionsGroupInLibrary = colGroupEl.checked;
      }
      const resolveModeEl = $('#resolveMode');
      if (want('playback') && resolveModeEl) {
        body.ResolveMode = resolveModeEl.value;
        const directModeEl = $('#directMode');
        if (directModeEl) body.DirectMode = directModeEl.value;
        const authEl = $('#streamRequireAuth');
        if (authEl) body.StreamRequireAuth = authEl.checked;
        const doviRangeEl = $('#doviRangeMode');
        if (doviRangeEl) body.DoviRangeMode = doviRangeEl.value;
      }
      const sameModeEl = $('#sameStreamMode');
      if (want('same') && sameModeEl) {
        const mode = sameModeEl.value;
        const entry = ($('#sameStreamEntries').value || '').trim();
        body.SameStreamMode = mode;
        body.SameStreamEntries = entry;
        body.SameStreamHosts = ($('#sameStreamHosts').value || '').trim();
        const sameProbeEl = $('#sameStreamProbeUrl');
        if (sameProbeEl) body.SameStreamProbeURL = (sameProbeEl.value || '').trim();

        // 填错不会报错、只会静默不复制，所以保存前拦一下。
        if (mode !== 'off') {
          if (!entry) {
            if (!confirm('没有填 PanSave 反代地址，保存后复制同播不会生效。\n\n第二台设备播放同一文件会因 115 并发限制返回 403。仍然保存？')) break;
          } else {
            // 只拦「同一台机器 + 同一端口」：填公网域名时端口撞上 443 是正常的。
            const m = entry.match(/^https?:\/\/([^/:]+)(?::(\d+))?/);
            const myPort = String(location.port || (location.protocol === 'https:' ? '443' : '80'));
            if (m) {
              const host = m[1].toLowerCase();
              const port = m[2] || (entry.startsWith('https') ? '443' : '80');
              const sameHost = host === location.hostname.toLowerCase() ||
                host === '127.0.0.1' || host === 'localhost';
              if (sameHost && port === myPort) {
                if (!confirm(`反代地址指向 ${host}:${port}，就是当前这台 LiMe 自己，不是 PanSave 的反代。\n\n继续保存会让复制同播静默失效。仍然保存？`)) break;
              }
            }
          }
        }
      }
      const probeWarmupEl = $('#probeWarmup');
      if (want('probe') && probeWarmupEl) {
        body.ProbeWarmup = probeWarmupEl.checked;
        body.ProbeScope = $('#probeScope').value;
        body.ProbeWindow = ($('#probeWindow').value || '').trim();
        body.ProbeMaxRun = ($('#probeMaxRun').value || '').trim();
        const ingestEl = $('#probeIngestMax');
        if (ingestEl) body.ProbeIngestMax = parseInt(ingestEl.value || '0', 10);
        const recentEl = $('#probeRecentDays');
        if (recentEl) body.ProbeRecentDays = parseInt(recentEl.value || '30', 10);
      }
      const upstreamConcEl = $('#upstreamConcurrency');
      if (want('concurrency') && upstreamConcEl) body.UpstreamConcurrency = parseInt(upstreamConcEl.value || '6', 10);
      const directConcEl = $('#directURLConcurrency');
      if (want('concurrency') && directConcEl) body.DirectURLConcurrency = parseInt(directConcEl.value || '4', 10);
      const bgConcEl = $('#backgroundConcurrency');
      if (want('concurrency') && bgConcEl) body.BackgroundConcurrency = parseInt(bgConcEl.value || '4', 10);
      const reserveEl = $('#playbackReserve');
      if (want('concurrency') && reserveEl) body.PlaybackReserve = parseInt(reserveEl.value || '2', 10);
      const segmentExtractEl = $('#segmentExtract');
      if (want('segment') && segmentExtractEl) {
        body.SegmentExtract = segmentExtractEl.checked;
        body.SegmentScope = $('#segmentScope').value;
        body.SegmentAutoAfter = ($('#segmentAutoAfter').value || '0').trim();
        const segmentConcEl = $('#segmentConcurrency');
        if (segmentConcEl) body.SegmentConcurrency = parseInt(segmentConcEl.value || '2', 10);
        const segmentLowEl = $('#segmentPreferLowBitrate');
        if (segmentLowEl) body.SegmentPreferLowBitrate = segmentLowEl.checked;
        const extEnabledEl = $('#segmentExternalEnabled');
        if (extEnabledEl) body.SegmentExternalEnabled = extEnabledEl.checked;
        const extDaysEl = $('#segmentExternalRefreshDays');
        if (extDaysEl) body.SegmentExternalRefreshDays = parseInt(extDaysEl.value || '30', 10);
        const extKeyEl = $('#segmentExternalKey');
        if (extKeyEl) {
          const extKey = (extKeyEl.value || '').trim();
          if (extKey && extKey !== SECRET_MASK) body.SegmentExternalKey = extKey;
        }
      }
      const backupAtEl = $('#backupDailyAt');
      if (backupAtEl) {
        body.BackupDailyAt = (backupAtEl.value || 'off').trim();
        body.BackupKeep = parseInt($('#backupKeep').value || '3', 10);
        const backupDirEl = $('#backupDir');
        if (backupDirEl) body.BackupDir = (backupDirEl.value || '').trim();
        const backupCompressEl = $('#backupCompress');
        if (backupCompressEl) body.BackupCompress = backupCompressEl.checked;
      }
      const tgEnabledEl = $('#tgEnabled');
      if (tgEnabledEl) {
        body.TGEnabled = tgEnabledEl.checked;
        body.TGChatID = ($('#tgChatId').value || '').trim();
        body.TGProxy = ($('#tgProxy').value || '').trim();
        const tgToken = ($('#tgToken').value || '').trim();
        if (tgToken && tgToken !== SECRET_MASK) body.TGBotToken = tgToken;
        const tgAllEvents = document.querySelectorAll('.tg-event');
        const events = Array.from(tgAllEvents).filter((el) => el.checked).map((el) => el.value);
        body.TGEvents = events.length === tgAllEvents.length ? 'all' : (events.length === 0 ? 'none' : events.join(','));
      }
      const ingestEnabledEl = $('#ingestTGEnabled');
      if (ingestEnabledEl) {
        body.IngestTGEnabled = ingestEnabledEl.checked;
        body.IngestTGMode = $('#ingestTGMode').value;
        const ingestToken = ($('#ingestTGToken').value || '').trim();
        if (ingestToken && ingestToken !== SECRET_MASK) body.IngestTGBotToken = ingestToken;
        body.IngestTGChatID = ($('#ingestTGChatId').value || '').trim();
        body.IngestTGProxy = ($('#ingestTGProxy').value || '').trim();
        body.IngestTGDelay = ($('#ingestTGDelay').value || '3m').trim();
        body.IngestTGMaxWait = ($('#ingestTGMaxWait').value || '30m').trim();
        body.IngestTGBulkLimit = parseInt($('#ingestTGBulkLimit').value || '200', 10);
      }
      const hookEnabledEl = $('#webhookEnabled');
      if (hookEnabledEl) {
        body.WebhookEnabled = hookEnabledEl.checked;
        body.WebhookURL = ($('#webhookUrl').value || '').trim();
        const hookSecret = ($('#webhookSecret').value || '').trim();
        if (hookSecret && hookSecret !== SECRET_MASK) body.WebhookSecret = hookSecret;
        const hookAllEvents = document.querySelectorAll('.hook-event');
        const hookEv = Array.from(hookAllEvents).filter((el) => el.checked).map((el) => el.value);
        body.WebhookEvents = hookEv.length === hookAllEvents.length ? 'all' : (hookEv.length === 0 ? 'none' : hookEv.join(','));
        const hookToken = ($('#webhookToken').value || '').trim();
        if (hookToken) body.WebhookToken = hookToken;
      }
      const aiEnabledEl = $('#aiSearchEnabled');
      if (want('ai') && aiEnabledEl) {
        body.AISearchEnabled = aiEnabledEl.checked;
        body.AISearchBaseURL = ($('#aiSearchBaseURL').value || '').trim();
        body.AISearchModel = ($('#aiSearchModel').value || '').trim();
        const aiKey = ($('#aiSearchAPIKey').value || '').trim();
        if (aiKey && aiKey !== SECRET_MASK) body.AISearchAPIKey = aiKey;
      }
      if (key) body.ApiKey = key;
      // 保存后 route() 会整页重绘；长页面（系统 → 播放）在底部点保存时
      // 不能把滚动位置弹回顶部，否则每改一项都要重新滚一遍。
      // 同时保留其他面板未保存的编辑（当前按钮所在面板以服务端结果为准）。
      const viewEl = $('#view');
      const keepScroll = viewEl ? viewEl.scrollTop : 0;
      const savedPanel = el && el.closest ? el.closest('.panel') : null;
      const formSnap = snapshotFormValues(viewEl, savedPanel);
      await api('/web/api/settings', { method: 'PUT', body: JSON.stringify(body) });
      toast('配置已保存');
      await route();
      restoreFormValues(formSnap);
      requestAnimationFrame(() => {
        const v = $('#view');
        if (v) v.scrollTop = keepScroll;
      });
      break;
    }
    case 'clear-segment-external-key': {
      if (!confirm('清空 TheIntroDB API Key？清空后按匿名额度查询。')) break;
      await api('/web/api/settings', { method: 'PUT', body: JSON.stringify({ ClearSegmentExternalKey: true }) });
      toast('已清空外部库 API Key');
      await route();
      break;
    }
    case 'clear-tmdb-keys': {
      if (!(await confirmDialog('清空所有 TMDB API Key？清空后刮削会停用，直到重新填入。', {
        title: '清空 TMDB API Key', danger: true, okLabel: '清空',
      }))) break;
      await api('/web/api/settings', { method: 'PUT', body: JSON.stringify({ ClearKeys: true }) });
      toast('已清空 TMDB Key');
      await route();
      break;
    }
    case 'toggle-log-follow': {
      state.logFollow = !state.logFollow;
      setLogFollowBtn(el);
      if (state.logFollow) {
        await reloadLogRows();
        startLogFollow();
      } else {
        stopLogFollow();
      }
      break;
    }
    case 'refresh-logs': {
      state.logComponents = null; // 顺手刷新组件下拉候选
      await renderLogs();
      break;
    }
    case 'save-segment-library': {
      const id = el.dataset.id;
      const box = Array.from(document.querySelectorAll('details.seg-lib')).find((x) => x.dataset.libId === id);
      if (!box) break;
      const get = (f) => box.querySelector(`[data-f="${f}"]`);
      const num = (f) => parseInt((get(f) && get(f).value) || '0', 10) || 0;
      const body = {
        Extract: get('Extract').value,
        IntroMode: get('IntroMode').value,
        IntroStartOffsetSec: num('IntroStartOffsetSec'),
        IntroEndOffsetSec: num('IntroEndOffsetSec'),
        IntroFixedStartSec: num('IntroFixedStartSec'),
        IntroFixedEndSec: num('IntroFixedEndSec'),
        OutroMode: get('OutroMode').value,
        OutroStartOffsetSec: num('OutroStartOffsetSec'),
        OutroEndOffsetSec: num('OutroEndOffsetSec'),
        OutroFixedSec: num('OutroFixedSec'),
      };
      try {
        await api(`/web/api/segments/libraries/${encodeURIComponent(id)}`, {
          method: 'PUT', body: JSON.stringify(body),
        });
        toast('本库片头片尾规则已保存');
        await route();
      } catch (e) {
        toast('保存失败：' + e.message, true);
      }
      break;
    }
    case 'reset-segment-library': {
      if (!confirm('恢复这个媒体库的默认片头片尾规则？不会删除已有片段。')) break;
      try {
        await api(`/web/api/segments/libraries/${encodeURIComponent(el.dataset.id)}`, { method: 'DELETE' });
        toast('已恢复默认规则');
        await route();
      } catch (e) {
        toast('恢复失败：' + e.message, true);
      }
      break;
    }
    case 'scan-segments': {
      const r = await api('/web/api/segments/scan?limit=50', { method: 'POST' });
      if (r.Queued > 0) toast(`已排队 ${r.Queued} 个条目，进度见概览「后台任务」`);
      else toast('当前范围没有待分析的条目');
      break;
    }
    case 'scan-fingerprints': {
      const r = await api('/web/api/segments/fingerprint/backfill?limit=10', { method: 'POST' });
      if (r.Started) toast('已开始分析一季缺失的片头片尾，完成后会自动继续下一季');
      else if (r.Running) toast('已有指纹分析在跑，稍后再试');
      else toast('当前范围没有待补的季');
      break;
    }
    case 'segment-search': {
      const q = (($('#segmentSearch') || {}).value || '').trim();
      const box = $('#segmentSearchResults');
      if (!q) { toast('先输入剧名关键词'); break; }
      if (box) box.textContent = '搜索中…';
      const r = await api('/web/api/segments/series?q=' + encodeURIComponent(q) + '&limit=30');
      const list = r.Series || [];
      if (!box) break;
      if (list.length === 0) {
        box.innerHTML = '<span class="muted">没有匹配的剧集</span>';
        break;
      }
      box.innerHTML = list.map((s) => {
        const pending = s.PendingSeasons || 0;
        const badge = pending > 0
          ? `<span class="badge ok">${pending} 季待提取</span>`
          : '<span class="badge" title="已有片头片尾，或可播放集数不足 2 集">无需提取</span>';
        const hint = pending > 0 ? '' : ' title="已有片头片尾，或可播放集数不足 2 集"';
        return `<label class="seg-hit${pending > 0 ? '' : ' disabled'}"${hint}>
          <input type="checkbox" class="seg-series" value="${esc(s.Id)}" ${pending > 0 ? '' : 'disabled'}>
          <span class="seg-hit-name">${esc(s.Name)}${s.Year ? ' (' + s.Year + ')' : ''}</span>
          <span class="seg-hit-meta">${s.Seasons || 0} 季 / ${s.Episodes || 0} 集</span>
          ${badge}
        </label>`;
      }).join('');
      break;
    }
    case 'segment-add': {
      const ids = Array.from(document.querySelectorAll('.seg-series:checked')).map((el) => el.value);
      if (ids.length === 0) { toast('先勾选要提取的剧集'); break; }
      const r = await api('/web/api/segments/targets', {
        method: 'POST',
        body: JSON.stringify({ SeriesIds: ids }),
      });
      if (!r.Added) {
        const skipped = r.Skipped || 0;
        toast(`没有可提取的季：${skipped ? skipped + ' 部剧' : '所选剧集'}已有片头片尾或可播放集数不足 2 集`);
      } else if (r.Enabled) {
        toast(`已加入 ${r.Added} 季（${r.Series} 部剧），后台会按顺序分析`);
      } else {
        toast(`已加入 ${r.Added} 季（${r.Series} 部剧），需先勾选「启用提取」才会开始`);
      }
      await refreshSegmentTargets().catch(() => {});
      break;
    }
    case 'enable-debug-logs': {
      await api('/web/api/logs/debug', { method: 'POST', body: JSON.stringify({ Minutes: 30 }) });
      toast('诊断日志已开启，30 分钟后自动恢复');
      await renderLogs();
      break;
    }
    case 'disable-debug-logs': {
      await api('/web/api/logs/debug', { method: 'DELETE' });
      toast('诊断日志已关闭');
      await renderLogs();
      break;
    }
    case 'export-logs': {
      const res = await fetch('/web/api/logs/export', {
        headers: state.token ? { 'X-Emby-Token': state.token } : {},
      });
      if (!res.ok) { toast('导出失败：HTTP ' + res.status); break; }
      const blob = await res.blob();
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob);
      a.download = 'lime-diagnostics-' + new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-') + '.zip';
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(a.href), 5000);
      break;
    }
    case 'tg-test': {
      try {
        await api('/web/api/notify/test', { method: 'POST' });
        toast('测试消息已发送，去 Telegram 看看');
      } catch (e) {
        toast('发送失败：' + (e.message || e));
      }
      break;
    }
    case 'ingest-tg-test': {
      try {
        await api('/web/api/notify/ingest-test', { method: 'POST' });
        toast('入库通知测试消息已发送，去 Telegram 看看');
      } catch (e) {
        toast('发送失败：' + (e.message || e));
      }
      break;
    }
    case 'webhook-test': {
      try {
        const res = await api('/web/api/notify/webhook-test', { method: 'POST' });
        const status = res && res.Status ? `HTTP ${res.Status}` : '';
        const body = res && res.Body ? String(res.Body).slice(0, 240) : '';
        if (res && res.OK === false) {
          toast('发送失败：' + (res.Error || body || '接收方未接受事件'));
        } else {
          toast(`接收方返回 ${status || '成功'}${body ? '：' + body : ''}`);
        }
      } catch (e) {
        toast('发送失败：' + (e.message || e));
      }
      break;
    }
    case 'webhook-rotate': {
      if (!confirm('重新生成入库 token？旧 token 会立即失效。')) break;
      const res = await api('/web/api/webhook/rotate', { method: 'POST' });
      const input = $('#webhookToken');
      if (input && res) input.value = res.Token || '';
      toast('新的入库 token 已生成');
      break;
    }
    case 'copy-webhook-token': {
      const input = $('#webhookToken');
      if (input && input.value) await copyText(input.value);
      break;
    }
    case 'copy-user-id':
      await copyText(el.dataset.id, '用户 ID 已复制');
      break;
    case 'refresh-backdrops': {
      const sizeEl = $('#backdropSize');
      const size = sizeEl ? sizeEl.value : 'original';
      if (!confirm(`按 ${size} 重新下载约 2.1 万张背景图，预计多占 15GB，期间会持续请求 TMDB。确定开始？`)) break;
      // 下拉框改了但没点保存时，以这次选择为准一起存下去。
      if (sizeEl) {
        await api('/web/api/settings', { method: 'PUT', body: JSON.stringify({ BackdropSize: size }) });
      }
      await api('/web/api/images/backdrops', { method: 'POST' });
      toast(`已开始按 ${size} 回填背景图，稍后刷新本页查看进度`);
      setTimeout(route, 1500);
      break;
    }
    case 'refresh-posters': {
      const sizeEl = $('#posterSize');
      const size = sizeEl ? sizeEl.value : 'w780';
      if (!confirm(`按 ${size} 重新下载约 2.2 万张电影/剧集海报，确定开始？`)) break;
      // 下拉框改了但没点保存时，以这次选择为准一起存下去。
      if (sizeEl) {
        await api('/web/api/settings', { method: 'PUT', body: JSON.stringify({ PosterSize: size }) });
      }
      await api('/web/api/images/posters', { method: 'POST' });
      toast('已开始回填海报，稍后刷新本页查看进度');
      setTimeout(route, 1500);
      break;
    }
    case 'refresh-stills': {
      const sizeEl = $('#stillSize');
      const size = sizeEl ? sizeEl.value : 'w185';
      if (!confirm(`按 ${size} 重新下载单集剧照，旧尺寸文件会被删除，确定开始？`)) break;
      await api('/web/api/settings', {
        method: 'PUT',
        body: JSON.stringify({ StillSize: size, EpisodeStills: true }),
      });
      await api('/web/api/images/stills', { method: 'POST' });
      toast('已开始回填单集剧照，稍后刷新本页查看进度');
      setTimeout(route, 1500);
      break;
    }
    case 'cleanup-stills': {
      if (!(await confirmDialog('删除已下载的单集剧照文件，并把单集封面改回剧集海报？此操作不可撤销。', {
        title: '删除单集剧照', danger: true, okLabel: '删除',
      }))) break;
      const res = await api('/web/api/images/stills', { method: 'DELETE' });
      toast(`已清理 ${res.Removed || 0} 个剧照文件`);
      await route();
      break;
    }
    case 'refresh-storage':
      await loadStoragePanel(true);
      break;
    case 'cleanup-storage': {
      if (!confirm('删除没有任何条目引用的图片文件，并清理缩放缓存？')) break;
      const res = await api('/web/api/storage', { method: 'POST' });
      toast(`已删除 ${res.RemovedFiles || 0} 张图片、${res.CacheFiles || 0} 个缓存文件`);
      await loadStoragePanel(true);
      break;
    }
    case 'download-failures': {
      const res = await fetch('/web/api/scrape/failures?format=csv', {
        headers: state.token ? { 'X-Emby-Token': state.token } : {},
      });
      if (!res.ok) { toast('下载失败：HTTP ' + res.status); break; }
      const blob = await res.blob();
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob);
      a.download = 'scrape-failures-' + new Date().toISOString().slice(0, 10) + '.csv';
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(a.href), 5000);
      break;
    }
    case 'backup-now': {
      const r = await api('/web/api/backup', { method: 'POST' });
      if (r && r.Queued) {
        toast(r.AlreadyQueued ? '已有备份在排队等待执行' : '有后台任务正在运行，备份已排队等待执行');
        break;
      }
      toast(`备份完成：${r.File}（${r.MB} MB）→ ${r.Dir || ''}`);
      break;
    }
    case 'task-ctrl': {
      const key = el.dataset.key;
      const ctrl = el.dataset.ctrl;
      const labels = {
        start: '开始', run: '执行', stop: '停止', disable: '关闭',
        pause: '暂停', resume: '继续', enable: '开启',
      };
      if (ctrl === 'stop' || ctrl === 'disable') {
        const names = {
          scan: '扫描', scrape: '刮削', backup: '定时备份', covers: '定时封面预生成',
          artwork: '缺图回填', retry: '刮削重试', backdrop: '背景图回填',
          poster: '海报回填', still: '剧照回填', realtime: '实时监控',
          segment: '片头片尾分析', collection: '合集回填',
        };
        if (!confirm(`确定${labels[ctrl]}${names[key] || '该任务'}？`)) break;
      }
      if (ctrl === 'probe-full-now' &&
          !confirm('立即全量探测会马上占用后台并发处理所有未探测片源，可能持续较长时间。确定现在开始？')) break;
      if (ctrl === 'probe-full-start' &&
          !confirm('登记夜间全量探测？会在夜间时间窗内处理所有未探测片源。')) break;
      await api('/web/api/tasks/action', {
        method: 'POST', body: JSON.stringify({ Key: key, Action: ctrl }),
      });
      const done = {
        'probe-full-now': '立即全量探测已开始',
        'probe-full-start': '已登记夜间全量探测，将在时间窗内开始',
        'probe-full-cancel': '已取消全量探测',
      };
      toast(done[ctrl] || `已${labels[ctrl] || '执行'}`);
      setTimeout(route, key === 'scan' || key === 'scrape' ? 800 : 0);
      break;
    }
    case 'scan': {
      const r = await api('/web/api/scan', { method: 'POST' });
      toast('扫描已开始');
      if (state.stats) state.stats.Scan = r.Scan || state.stats.Scan;
      setTimeout(route, 800);
      break;
    }
    case 'scrape-avatars': {
      await api('/web/api/scrape?mode=avatars', { method: 'POST' });
      toast('已开始补演员头像');
      await route();
      break;
    }
    case 'scrape': {
      await api('/web/api/scrape', { method: 'POST' });
      toast('刮削已开始');
      setTimeout(route, 800);
      break;
    }
    case 'set-type':
      state.list.type = el.dataset.type;
      document.querySelectorAll('.tabs button').forEach((b) =>
        b.classList.toggle('active', b.dataset.type === el.dataset.type));
      state.list.items = [];
      state.list.total = 0;
      await fetchPage(true);
      break;
    case 'more':
      await fetchPage(false);
      break;
    case 'toggle-played': {
      const id = el.dataset.id;
      const on = el.dataset.played === '1';
      await api(`/Users/${encodeURIComponent(state.user.Id)}/PlayedItems/${encodeURIComponent(id)}`,
        { method: on ? 'DELETE' : 'POST' });
      toast(on ? '已标记为未看' : '已标记为已看');
      await route();
      break;
    }
    case 'toggle-fav': {
      const id = el.dataset.id;
      const on = el.dataset.fav === '1';
      await api(`/Users/${encodeURIComponent(state.user.Id)}/FavoriteItems/${encodeURIComponent(id)}`,
        { method: on ? 'DELETE' : 'POST' });
      toast(on ? '已取消收藏' : '已收藏');
      await route();
      break;
    }
    case 'save-cover-style': {
      await api('/web/api/library-covers', {
        method: 'POST',
        body: JSON.stringify({ Style: $('#coverStyle').value }),
      });
      toast('库封面样式已保存');
      await renderLibraries();
      break;
    }
    case 'save-cover-text': {
      await api('/web/api/library-covers', {
        method: 'POST',
        body: JSON.stringify({ Text: $('#coverText').checked }),
      });
      toast('封面文字设置已保存，后台重新生成中');
      await renderLibraries();
      break;
    }
    case 'use-auto-covers': {
      if (!confirm('停用全部自定义封面？\n封面文件会改名成 *.bak 备份（不会删除），之后显示自动生成的封面。')) break;
      const r = await api('/web/api/library-covers', {
        method: 'POST',
        body: JSON.stringify({ UseAuto: true }),
      });
      toast(`已停用 ${(r && r.BackedUp) || 0} 个自定义封面，文件已备份为 *.bak`);
      await renderLibraries();
      break;
    }
    case 'new-lib':
      await openNewLibrary();
      break;
    case 'lib-kind': {
      const kind = el.dataset.kind || 'movies';
      const hidden = $('#libKind');
      if (hidden) hidden.value = kind;
      document.querySelectorAll('#libKindGrid .lib-kind-card').forEach((b) => {
        b.classList.toggle('is-active', b.dataset.kind === kind);
      });
      const desc = $('#libKindDesc');
      if (desc) desc.textContent = KIND_DESC[kind] || '';
      const nameEl = $('#libName');
      if (nameEl && !state.libEdit) {
        const cur = (nameEl.value || '').trim();
        if (!cur || Object.values(KIND_LABEL).includes(cur)) nameEl.value = KIND_LABEL[kind] || '';
      }
      break;
    }
    case 'close-lib-modal':
    case 'cancel-lib':
      await closeLibModal();
      break;
    case 'save-lib': {
      const name = ($('#libName').value || '').trim();
      const kind = $('#libKind').value;
      const paths = (state.libPaths || []).slice();
      if (!name) throw new Error('库名称不能为空');
      if (!paths.length) throw new Error('请先添加至少一个文件夹');
      const settings = libSettingsPayloadFromForm();
      const saveBtn = $('#libSaveBtn') || el;
      if (saveBtn && saveBtn.disabled) break;
      if (saveBtn) {
        saveBtn.disabled = true;
        saveBtn.textContent = '保存中…';
      }
      try {
        const editing = state.libEdit;
        if (editing) {
          const oldPaths = (editing.Paths && editing.Paths.length
            ? editing.Paths : [editing.Path]).filter(Boolean);
          const removed = oldPaths.filter((p) => !paths.includes(p));
          if (removed.length && !confirm(
            `移除 ${removed.length} 个文件夹后，扫描时会删除这些目录下的条目和播放记录（收藏也会一起删除）。继续保存？`)) {
            break;
          }
          const kindChanged = editing.Kind !== kind;
          if (kindChanged && (editing.Items || 0) > 0 && !confirm(
            `内容类型从「${KIND_LABEL[editing.Kind] || editing.Kind}」改为「${KIND_LABEL[kind] || kind}」。\n\n`
            + '已有条目的类型不会自动改变（识别结果以文件名/目录结构为准），此设置影响默认浏览页与合集折叠；\n'
            + '保存后会重新扫描一次媒体库。\n\n继续保存？')) {
            break;
          }
          const oldSettings = editing.Settings || {};
          const langChanged = (oldSettings.MetadataLanguage || '') !== settings.MetadataLanguage
            || (oldSettings.PosterLanguage || '') !== settings.PosterLanguage;
          const res = await api(`/web/api/libraries/${encodeURIComponent(editing.ID)}`,
            { method: 'PUT', body: JSON.stringify({ Name: name, Paths: paths, Kind: kind }) });
          await api(`/web/api/libraries/${encodeURIComponent(editing.ID)}/settings`,
            { method: 'PUT', body: JSON.stringify(settings) });
          if (res && res.ScanStarted) {
            toast(removed.length
              ? '已保存，正在扫描；移除目录的条目会在扫描完成后清理'
              : (res.KindChanged ? '已保存内容类型，正在重新扫描' : '已保存，正在扫描新增的文件夹'));
          } else if (res && res.KindChanged) {
            toast('已保存内容类型；扫描进行中，稍后可手动点「扫描」');
          } else if (removed.length) {
            toast('已保存；扫描进行中，移除目录的条目将在下次全量扫描后清理');
          } else {
            toast('设置已保存');
          }
          if (langChanged) {
            const go = confirm('语言设置已变更（元数据语言或海报语言）。\n\n已刮削的条目标题/简介/海报需要重新刮削本库后才会更新，现在开始重新刮削？');
            if (go) {
              try {
                await api(`/web/api/libraries/${encodeURIComponent(editing.ID)}/scrape`, { method: 'POST' });
                toast('已开始按新语言重新刮削本库，进度见概览');
              } catch (e) {
                toast('重新刮削未启动：' + (e.message || '请稍后手动重试'), true);
              }
            } else {
              toast('语言变更已保存；需要重新刮削本库后生效');
            }
          }
        } else {
          const lib = await api('/web/api/libraries',
            { method: 'POST', body: JSON.stringify({ Name: name, Paths: paths, Kind: kind }) });
          // 新建库若所有高级设置都跟随全局，就不再发一次空的 settings PUT。
          if (Object.values(settings).some((v) => v !== '' && v != null)) {
            await api(`/web/api/libraries/${encodeURIComponent(lib.ID)}/settings`,
              { method: 'PUT', body: JSON.stringify(settings) });
          }
          await api(`/web/api/libraries/${encodeURIComponent(lib.ID)}/scan`, { method: 'POST' });
          toast('媒体库已创建，开始扫描');
        }
        state.libModal = false;
        state.libEdit = null;
        state.libPaths = null;
        state.libDraft = null;
        state.libSnapshot = '';
        state.libAdvOpen = null;
        await ensureStats(true);
        await route();
      } finally {
        if (saveBtn && document.body.contains(saveBtn)) {
          saveBtn.disabled = false;
          saveBtn.textContent = state.libEdit ? '保存' : '创建并扫描';
        }
      }
      break;
    }
    case 'reset-lib-settings':
      resetLibSettingsForm();
      break;
    case 'open-dir-picker':
      await openDirPicker((state.libPaths && state.libPaths[0]) || '');
      break;
    case 'add-lib-root': {
      const p = $('#libRootPick') ? $('#libRootPick').value : '';
      if (!p) break;
      if (!state.libPaths) state.libPaths = [];
      if (!state.libPaths.includes(p)) state.libPaths.push(p);
      renderLibPathList();
      toast('已添加：' + p);
      break;
    }
    case 'remove-lib-path':
      state.libPaths = (state.libPaths || []).filter((_, i) => i !== Number(el.dataset.idx));
      renderLibPathList();
      break;
    case 'edit-lib':
      await openLibraryEditor(el.dataset.id);
      break;
    case 'fill-lib-missing': {
      if (!state.libEdit) break;
      if (!confirm('补全本库缺失信息？\n\n只处理缺简介、海报、背景图、类型或评分的电影/剧集/季，已有完整信息的条目不会重新请求 TMDB。')) break;
      await api(`/web/api/libraries/${encodeURIComponent(state.libEdit.ID)}/scrape?missing=1`, { method: 'POST' });
      if (el) {
        el.disabled = true;
        el.textContent = '补全中…';
      }
      const st = $('#libMaintStatus');
      if (st) st.textContent = '补全缺失进行中…';
      toast('已开始补全本库缺失信息，进度见概览');
      break;
    }
    case 'refresh-lib-posters': {
      if (!state.libEdit) break;
      if (!confirm('按当前海报语言设置重新下载本库海报？\n\n只替换 TMDB 海报：手动上传的封面不会动，也不会改文字元数据。')) break;
      await api(`/web/api/libraries/${encodeURIComponent(state.libEdit.ID)}/posters/refresh`, { method: 'POST' });
      if (el) {
        el.disabled = true;
        el.textContent = '下载中…';
      }
      const st = $('#libMaintStatus');
      if (st) st.textContent = '海报下载中…';
      toast('已开始重下本库海报，进度见「概览 → 后台任务」');
      break;
    }
    case 'rescrape-lib': {
      if (!state.libEdit) break;
      if (!confirm('重新刮削本库？\n\n会按本库当前的元数据语言与海报语言重新获取电影/剧集/季的文字和海报；手动上传的封面不会动。')) break;
      await api(`/web/api/libraries/${encodeURIComponent(state.libEdit.ID)}/scrape`, { method: 'POST' });
      if (el) {
        el.disabled = true;
        el.textContent = '刮削中…';
      }
      const st = $('#libMaintStatus');
      if (st) st.textContent = '刮削进行中…';
      toast('已开始重新刮削本库，进度见概览');
      break;
    }
    case 'scan-lib':
      if (el && el.disabled) break;
      await api(`/web/api/libraries/${encodeURIComponent(el.dataset.id)}/scan`, { method: 'POST' });
      if (el) {
        el.disabled = true;
        el.textContent = '扫描中…';
      }
      toast(`开始扫描：${el.dataset.name}`);
      setTimeout(route, 800);
      break;
    case 'delete-lib': {
      if (!(await confirmDialog(`删除媒体库“${el.dataset.name}”？\n库内条目和播放记录会一起删除，不可恢复。`, {
        title: '删除媒体库', danger: true, okLabel: '删除',
      }))) break;
      await api(`/web/api/libraries/${encodeURIComponent(el.dataset.id)}`, { method: 'DELETE' });
      toast('媒体库已删除');
      state.libEdit = null;
      await ensureStats(true);
      await route();
      break;
    }
    case 'create-user': {
      const name = ($('#newUserName').value || '').trim();
      const pw = $('#newUserPass').value || '';
      if (!name) throw new Error('用户名不能为空');
      if (!pw) throw new Error('密码不能为空；如需无密码请先建号再在详情里开启');
      await api('/Users/New', { method: 'POST', body: JSON.stringify({ Name: name, Password: pw }) });
      toast('用户已创建');
      await route();
      break;
    }
    case 'rename-user': {
      const name = prompt('新用户名：', el.dataset.name);
      if (name === null) break;
      const trimmed = name.trim();
      if (!trimmed) throw new Error('用户名不能为空');
      await api(`/Users/${encodeURIComponent(el.dataset.id)}`,
        { method: 'POST', body: JSON.stringify({ Name: trimmed }) });
      if (rt.userDetail) closeUserDetail();
      toast('用户名已修改');
      await route();
      break;
    }
    case 'reset-pw':
      openPwModal(el.dataset.id, el.dataset.name, el.dataset.id === state.user.Id);
      break;
    case 'save-passwordless': {
      if (!rt.userDetail) break;
      const u = cachedUser(rt.userDetail.id);
      if (!u) throw new Error('用户信息已过期，请刷新页面');
      const want = $('#ctlPasswordless').checked;
      if (want === !!u.Passwordless) {
        toast('登录方式没有变化');
        break;
      }
      if (want) {
        if (!confirm(`开启后「${u.Name}」无需密码即可登录，但只允许 IPv4 局域网来源。\n\n确认开启？`)) {
          $('#ctlPasswordless').checked = false;
          break;
        }
        await api(`/web/api/users/${encodeURIComponent(u.Id)}/passwordless`, {
          method: 'POST',
          body: JSON.stringify({ Enabled: true }),
        });
        closeUserDetail();
        toast('已开启无密码登录（仅 IPv4 局域网）');
        await route();
      } else {
        openPwModal(u.Id, u.Name, false, 'passwordless-off');
      }
      break;
    }
    case 'user-detail':
      await openUserDetail(el.dataset.id);
      break;
    case 'user-ctl':
      await openUserDetail(el.dataset.id, 'policy');
      break;
    case 'user-libs':
      await openUserDetail(el.dataset.id, 'libraries');
      break;
    case 'user-devices':
      await openUserDetail(el.dataset.id, 'devices');
      break;
    case 'user-logins':
      await openUserDetail(el.dataset.id, 'logins');
      break;
    case 'save-user-policy':
      await saveUserPolicy();
      break;
    case 'save-source-pref-global':
      await saveSourcePreference('global', '');
      break;
    case 'save-source-pref-user':
      if (!rt.userDetail) throw new Error('用户信息已过期，请重新打开');
      await saveSourcePreference('user', rt.userDetail.id);
      break;
    case 'save-source-name-format':
      await saveSourceNameFormat();
      break;
    case 'delete-item': {
      const type = el.dataset.type || '';
      const scope = type === 'Series'
        ? '整部剧的所有季和单集'
        : type === 'Season'
          ? '整季的所有单集'
          : '该条目';
      if (!(await confirmDialog(`确定从 LiMe 删除「${el.dataset.name}」？\n将删除${scope}。\n\n只删除 LiMe 条目，不会删除 STRM/网盘文件；下次扫描会重新识别入库。`, {
        title: '从 LiMe 删除条目', danger: true, okLabel: '删除',
      }))) break;
      await api('/web/api/items/' + encodeURIComponent(el.dataset.id), { method: 'DELETE' });
      toast('已从 LiMe 删除');
      if (history.length > 1) history.back();
      else location.hash = '#/libraries';
      break;
    }
    case 'cover-search':
      state.coverQuery = (($('#coverSearch') && $('#coverSearch').value) || '').trim();
      await renderCovers();
      break;
    case 'cover-manage':
      await openCoverModal(el.dataset.id, el.dataset.name || '');
      break;
    case 'save-user-libs':
      await saveUserLibraries();
      break;
    case 'stop-session': {
      if (!confirm(`停止播放「${el.dataset.name}」？`)) break;
      await api(`/web/api/sessions/${encodeURIComponent(el.dataset.id)}`, { method: 'DELETE' });
      state.sessions = (state.sessions || []).filter((s) => s.Id !== el.dataset.id);
      updatePresenceCells();
      toast('已停止该会话');
      if (rt.userDetail) await paintUserTab(rt.userDetail.tab);
      else await route();
      break;
    }
    case 'kick-device': {
      const active = el.dataset.active !== '0';
      const tip = active
        ? '确定让这台设备下线？该设备需要重新登录。'
        : '确定移除这条已失效的设备记录？';
      if (!confirm(tip)) break;
      await api(`/web/api/users/${encodeURIComponent(el.dataset.user)}/devices/${encodeURIComponent(el.dataset.device)}`,
        { method: 'DELETE' });
      state.sessions = await api('/web/api/sessions').catch(() => state.sessions);
      updatePresenceCells();
      toast(active ? '设备已下线' : '设备记录已移除');
      if (rt.userDetail) await paintUserTab('devices');
      else await route();
      break;
    }
    case 'save-ac': {
      const cfg = readAccessForm();
      const preview = await api('/web/api/access-control',
        { method: 'PUT', body: JSON.stringify(Object.assign({}, cfg, { DryRun: true })) });
      if (!preview.ClientAllow &&
        !confirm(`保存后当前 IP（${preview.ClientIP}）会被拒绝：${preview.ClientReason}\n\n仍然保存？`)) {
        break;
      }
      const saved = await api('/web/api/access-control',
        { method: 'PUT', body: JSON.stringify(cfg) });
      renderVerdict(saved);
      const stateEl = document.querySelector('.ac-state');
      if (stateEl) stateEl.textContent = accessSummary(saved.Config || {});
      toast('访问规则已保存');
      break;
    }
    case 'allow-my-ip': {
      const ip = ($('#acClientIP') || {}).textContent || '';
      if (!ip || ip === '—') throw new Error('拿不到当前 IP');
      const box = $('#acIPAllow');
      const list = box.value.split(/[\n,]/).map((s) => s.trim()).filter(Boolean);
      if (!list.includes(ip)) list.push(ip);
      box.value = list.join('\n');
      toast('已写入白名单，记得点保存');
      break;
    }
    case 'download-geoip': {
      await api('/web/api/access-control/geoip', { method: 'POST' });
      toast('已开始下载地理库，完成后会自动刷新');
      pollGeoDownload();
      break;
    }
    case 'toggle-disabled': {
      const wasDisabled = el.dataset.disabled === '1';
      if (!wasDisabled && !confirm('禁用该用户？禁用后无法登录和播放，可随时重新启用。')) break;
      await api(`/Users/${encodeURIComponent(el.dataset.id)}/Policy`,
        { method: 'POST', body: JSON.stringify({ IsDisabled: !wasDisabled }) });
      closeUserDetail();
      toast(wasDisabled ? '已启用' : '已禁用');
      await route();
      break;
    }
    case 'delete-user': {
      if (!(await confirmDialog(`确定删除用户「${el.dataset.name}」？\n该用户的设备登录、播放进度和媒体库权限会一并删除。`, {
        title: '删除用户', danger: true, okLabel: '删除',
      }))) break;
      await api(`/Users/${encodeURIComponent(el.dataset.id)}`, { method: 'DELETE' });
      closeUserDetail();
      toast('用户已删除');
      await route();
      break;
    }
    case 'create-key': {
      const app = (($('#keyApp') || {}).value || '').trim();
      if (!app) throw new Error('请填写用途名称');
      if (app.length > 60) throw new Error('用途名称不能超过 60 个字符');
      const owner = (($('#keyUser') || {}).value || '').trim();
      if (!owner) throw new Error('请选择归属用户');
      const days = Number((($('#keyExpire') || {}).value || '0'));
      if ((state.apiKeys || []).some((k) => k.AppName === app && k.UserId === owner) &&
        !confirm(`已存在同名 Key「${app}」，仍要创建？`)) break;

      const old = el.textContent;
      el.disabled = true;
      el.textContent = '生成中…';
      try {
        const created = await api('/web/api/api-keys', {
          method: 'POST',
          body: JSON.stringify({ AppName: app, UserId: owner, ExpiresInDays: days }),
        });
        state.newKey = created;
        await copyText(created.Token, 'API Key 已生成，Token 已复制');
        await route();
      } finally {
        if (document.body.contains(el)) {
          el.disabled = false;
          el.textContent = old;
        }
      }
      break;
    }
    case 'test-key': {
      const key = el.dataset.key;
      const old = el.textContent;
      el.disabled = true;
      el.textContent = '测试中…';
      try {
        const res = await fetch('/Users/Me', { headers: { 'X-Emby-Token': key } });
        if (!res.ok) {
          throw new Error(res.status === 401
            ? 'Key 无效、已过期或归属用户已禁用'
            : `测试失败（${res.status}）`);
        }
        const me = await res.json();
        const isAdmin = !!(me.Policy && me.Policy.IsAdministrator);
        let extra = '';
        try {
          const vr = await fetch(`/Users/${encodeURIComponent(me.Id)}/Views`, {
            headers: { 'X-Emby-Token': key },
          });
          if (vr.ok) {
            const vd = await vr.json();
            extra = ` · 可见 ${(vd.Items || []).length} 个媒体库`;
          }
        } catch (e) {
          // 媒体库数量只是附加信息，取不到不影响 Key 有效性判断。
        }
        toast(`Key 有效：${me.Name}（${isAdmin ? '管理员' : '普通用户'}）${extra}`);
      } finally {
        if (document.body.contains(el)) {
          el.disabled = false;
          el.textContent = old;
        }
      }
      break;
    }
    case 'rotate-key': {
      if (!confirm('轮换会立即生成新 Token 并删除旧 Key，使用旧 Key 的客户端会掉线。确定？')) break;
      const oldKey = el.dataset.key;
      let days = 0;
      if (el.dataset.expires) {
        const t = new Date(el.dataset.expires).getTime();
        if (Number.isFinite(t)) days = Math.max(1, Math.ceil((t - Date.now()) / 86400000));
      }
      const old = el.textContent;
      el.disabled = true;
      el.textContent = '轮换中…';
      try {
        const created = await api('/web/api/api-keys', {
          method: 'POST',
          body: JSON.stringify({
            AppName: el.dataset.app || 'API Key',
            UserId: el.dataset.user || '',
            ExpiresInDays: days,
          }),
        });
        state.newKey = created;
        let delErr = null;
        try {
          await api('/Auth/Keys/' + encodeURIComponent(oldKey), { method: 'DELETE' });
        } catch (e) {
          delErr = e;
        }
        await copyText(created.Token, '新 Token 已复制');
        await route();
        if (delErr) throw new Error('新 Key 已生成，但旧 Key 删除失败：' + delErr.message);
      } finally {
        if (document.body.contains(el)) {
          el.disabled = false;
          el.textContent = old;
        }
      }
      break;
    }
    case 'delete-key': {
      if (!confirm('删除这个 API Key？使用它的客户端/脚本会立即失去访问权限，且无法恢复。')) break;
      const old = el.textContent;
      el.disabled = true;
      el.textContent = '删除中…';
      try {
        await api('/Auth/Keys/' + encodeURIComponent(el.dataset.key), { method: 'DELETE' });
        toast('API Key 已删除');
        await route();
      } finally {
        if (document.body.contains(el)) {
          el.disabled = false;
          el.textContent = old;
        }
      }
      break;
    }
    case 'delete-history': {
      await api('/web/api/playback-history/' + encodeURIComponent(el.dataset.id), { method: 'DELETE' });
      toast('记录已删除');
      await route();
      break;
    }
    case 'clear-history': {
      if (!(await confirmDialog('清空全部播放记录？只删除记录，不影响观看进度和已看状态。', {
        title: '清空播放记录', danger: true, okLabel: '清空',
      }))) break;
      await api('/web/api/playback-history?all=1&confirm=1', { method: 'DELETE' });
      toast('播放记录已清空');
      await route();
      break;
    }
    case 'copy-key':
      await copyText(el.dataset.key, 'Token 已复制');
      break;
    case 'copy':
      await copyText(el.dataset.path, '直链已复制');
      break;
    case 'download':
      await downloadSource(el);
      break;
    case 'play-local':
      await playWithLocalPlayer(el.dataset.item, el.dataset.source);
      break;
    case 'playlist':
      await downloadPlaylist(el.dataset.item, el.dataset.source);
      break;
    case 'play':
      showPlayer(el.dataset.path, el.dataset.container);
      break;
  }
}