// 通知页
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, SECRET_MASK, api, esc } from './core.js';

// ---------- 通知 ----------
export async function renderNotify() {
  $('#crumb').textContent = '通知';
  const settings = await api('/web/api/settings');

  // TGEvents：'' 或 all 表示全开，none 表示全关。
  const tgEvents = (settings.TGEvents || '').split(',').filter(Boolean);
  const tgAllOn = !settings.TGEvents || settings.TGEvents === 'all';
  const tgChecked = (e) => (tgAllOn || tgEvents.includes(e)) ? 'checked' : '';

  const hookEvents = (settings.WebhookEvents || '').split(',').filter(Boolean);
  const hookAllOn = !settings.WebhookEvents || settings.WebhookEvents === 'all';
  const hookChecked = (e) => (hookAllOn || hookEvents.includes(e)) ? 'checked' : '';

  $('#view').innerHTML = `
    <div class="panel"><h3>Telegram 播放通知</h3>
      <div class="kv">
        <div><b>状态</b><span>${settings.TGEnabled
          ? (settings.TGReady ? '已启用' : '已启用，但 Token / Chat ID 不完整')
          : '已关闭'}</span></div>
        <div><b>Bot Token</b><span>${settings.TGBotTokenSet ? esc(settings.TGBotTokenHint) : '未配置'}</span></div>
        <div><b>Chat ID</b><span>${esc(settings.TGChatID || '未配置')}</span></div>
        <div><b>推送事件</b><span>${tgEventsLabel(settings.TGEvents)}</span></div>
      </div>
      <div class="row" style="margin-top:12px">
        <input id="tgToken" type="password" placeholder="Bot Token（留空不改）" autocomplete="new-password"
          value="${settings.TGBotTokenSet ? SECRET_MASK : ''}" style="max-width:340px">
        <input id="tgChatId" placeholder="Chat ID，群组为负数" style="max-width:220px"
          value="${esc(settings.TGChatID || '')}">
        <input id="tgProxy" placeholder="代理，如 http://192.0.2.10:7890" style="max-width:300px"
          value="${esc(settings.TGProxy || '')}">
      </div>
      <div class="row" style="margin-top:12px">
        <label class="check-field">
          <input type="checkbox" id="tgEnabled" ${settings.TGEnabled ? 'checked' : ''}>
          <span>启用通知</span>
        </label>
        <label class="check-field"><input type="checkbox" class="tg-event" value="start" ${tgChecked('start')}><span>开始</span></label>
        <label class="check-field"><input type="checkbox" class="tg-event" value="pause" ${tgChecked('pause')}><span>暂停</span></label>
        <label class="check-field"><input type="checkbox" class="tg-event" value="resume" ${tgChecked('resume')}><span>继续</span></label>
        <label class="check-field"><input type="checkbox" class="tg-event" value="stop" ${tgChecked('stop')}><span>停止</span></label>
        <label class="check-field"><input type="checkbox" class="tg-event" value="stall" ${tgChecked('stall')}><span>卡顿</span></label>
        <label class="check-field"><input type="checkbox" class="tg-event" value="health" ${tgChecked('health')}><span>健康告警</span></label>
        <button class="primary" data-action="save-settings">保存</button>
        <button data-action="tg-test">发送测试消息</button>
      </div>
      <p class="muted" style="margin:8px 0 0">把播放、暂停、继续、停止、卡顿和磁盘/DB 健康告警推送到 Telegram；消息包含用户、设备、片名、进度和 16:9 背景图（没有则用竖版海报）。Token 找 @BotFather 要，Chat ID 找 @userinfobot。NAS 直连 api.telegram.org 不通时填代理。</p>
    </div>
    <div class="panel"><h3>Telegram 入库通知</h3>
      <div class="kv">
        <div><b>状态</b><span>${settings.IngestTGEnabled
          ? (settings.IngestTGReady ? '已启用' : '已启用，但 Bot 配置不完整')
          : '已关闭'}</span></div>
        <div><b>Bot 来源</b><span>${settings.IngestTGMode === 'custom' ? '独立 Bot' : '复用播放通知 Bot'}</span></div>
        <div><b>Bot Token</b><span>${settings.IngestTGMode === 'custom'
          ? (settings.IngestTGBotTokenSet ? esc(settings.IngestTGBotTokenHint) : '未配置')
          : (settings.TGBotTokenSet ? '复用 ' + esc(settings.TGBotTokenHint) : '复用播放通知 Bot（未配置）')}</span></div>
        <div><b>Chat ID</b><span>${esc(settings.IngestTGChatID || '未配置')}</span></div>
        <div><b>待通知</b><span>${settings.IngestTGPending || 0} 条</span></div>
        <div><b>合并延迟</b><span>${esc(settings.IngestTGDelay || '3m')}</span></div>
        <div><b>批量阈值</b><span>${settings.IngestTGBulkLimit || 200} 条</span></div>
      </div>
      <div class="row" style="margin-top:12px">
        <label class="check-field">
          <input type="checkbox" id="ingestTGEnabled" ${settings.IngestTGEnabled ? 'checked' : ''}>
          <span>启用入库通知</span>
        </label>
        <label class="check-field">
          <span>Bot</span>
          <select id="ingestTGMode" style="margin-left:6px">
            <option value="playback" ${settings.IngestTGMode !== 'custom' ? 'selected' : ''}>复用播放通知 Bot</option>
            <option value="custom" ${settings.IngestTGMode === 'custom' ? 'selected' : ''}>使用独立 Bot</option>
          </select>
        </label>
      </div>
      <div class="row" id="ingestCustomRow" style="margin-top:12px;display:${settings.IngestTGMode === 'custom' ? 'flex' : 'none'}">
        <input id="ingestTGToken" type="password" placeholder="独立 Bot Token（留空不改）" autocomplete="new-password"
          value="${settings.IngestTGBotTokenSet ? SECRET_MASK : ''}" style="max-width:340px">
        <input id="ingestTGChatId" placeholder="Chat ID，群组为负数" style="max-width:220px"
          value="${esc(settings.IngestTGChatID || '')}">
        <input id="ingestTGProxy" placeholder="代理，如 http://192.0.2.10:7890" style="max-width:300px"
          value="${esc(settings.IngestTGProxy || '')}">
      </div>
      <div class="row" style="margin-top:12px">
        <label class="check-field">
          <span>合并延迟</span>
          <input id="ingestTGDelay" style="max-width:100px;margin-left:6px"
            value="${esc(settings.IngestTGDelay || '3m')}">
        </label>
        <label class="check-field">
          <span>最长等待</span>
          <input id="ingestTGMaxWait" style="max-width:100px;margin-left:6px"
            value="${esc(settings.IngestTGMaxWait || '30m')}">
        </label>
        <label class="check-field">
          <span>批量阈值</span>
          <input id="ingestTGBulkLimit" type="number" min="1" max="5000" style="max-width:100px;margin-left:6px"
            value="${settings.IngestTGBulkLimit || 200}">
        </label>
        <button class="primary" data-action="save-settings">保存</button>
        <button data-action="ingest-tg-test">发送测试消息</button>
      </div>
      <p class="muted" style="margin:8px 0 0">新入库条目刮削完成后推送，剧集同季多集合并成一条，电影每部单独一条；图片优先 16:9 背景图，没有则用竖版海报。Bot 可以和播放通知共用，也可以单独配置。</p>
    </div>
    <details class="panel">
      <summary style="cursor:pointer"><h3 style="display:inline">Webhook（出站）</h3>
        <span class="muted" style="margin-left:8px">${settings.WebhookEnabled ? (settings.WebhookURL ? '已启用' : '已启用，地址为空') : '未启用'}${settings.WebhookURL ? ' · ' + esc(settings.WebhookURL) : ''}${settings.WebhookSecretSet ? ' · 已设置签名密钥' : ''}</span>
      </summary>
      <p class="muted" style="margin:10px 0 0">事件格式兼容 Emby：<code>Event</code> / <code>Item</code> / <code>User</code> / <code>Server</code>。异步发送，失败重试 3 次。</p>
      ${settings.WebhookLastAt ? `<p class="muted" style="margin:6px 0 0">最近投递：${settings.WebhookLastOK ? '成功' : '失败'}${settings.WebhookLastStatus ? ' · HTTP ' + settings.WebhookLastStatus : ''} · ${esc(settings.WebhookLastAt)}${settings.WebhookLastError ? ' · ' + esc(String(settings.WebhookLastError).slice(0, 160)) : ''}</p>` : ''}
      <div class="row" style="margin-top:10px">
        <input id="webhookUrl" placeholder="https://example.com/webhook" style="max-width:460px"
          value="${esc(settings.WebhookURL || '')}">
        <label class="check-field">
          <input type="checkbox" id="webhookEnabled" ${settings.WebhookEnabled ? 'checked' : ''}>
          <span>启用</span>
        </label>
      </div>
      <div class="row" style="margin-top:10px">
        <label class="check-field"><input type="checkbox" class="hook-event" value="start" ${hookChecked('start')}><span>开始播放</span></label>
        <label class="check-field"><input type="checkbox" class="hook-event" value="pause" ${hookChecked('pause')}><span>暂停</span></label>
        <label class="check-field"><input type="checkbox" class="hook-event" value="resume" ${hookChecked('resume')}><span>继续</span></label>
        <label class="check-field"><input type="checkbox" class="hook-event" value="stop" ${hookChecked('stop')}><span>停止</span></label>
        <label class="check-field"><input type="checkbox" class="hook-event" value="stall" ${hookChecked('stall')}><span>卡顿</span></label>
        <label class="check-field"><input type="checkbox" class="hook-event" value="health" ${hookChecked('health')}><span>健康</span></label>
        <label class="check-field"><input type="checkbox" class="hook-event" value="ingest" ${hookChecked('ingest')}><span>新片入库</span></label>
        <label class="check-field"><input type="checkbox" class="hook-event" value="scan_done" ${hookChecked('scan_done')}><span>扫描完成</span></label>
      </div>
      <div class="row" style="margin-top:10px">
        <details style="width:100%">
          <summary class="muted" style="cursor:pointer">高级：HMAC 签名密钥（可选）</summary>
          <input id="webhookSecret" type="password" placeholder="留空不改；配置后带 X-LiMe-Signature" autocomplete="new-password"
            value="${settings.WebhookSecretSet ? SECRET_MASK : ''}"
            style="max-width:380px;margin-top:8px">
        </details>
      </div>
      <div class="row" style="margin-top:10px">
        <button class="primary" data-action="save-settings">保存</button>
        <button data-action="webhook-test">发送测试</button>
      </div>
    </details>
    <details class="panel">
      <summary style="cursor:pointer"><h3 style="display:inline">入库 Webhook（入站）</h3>
        <span class="muted" style="margin-left:8px">${settings.WebhookToken ? '已有 token' : '未生成'}</span>
      </summary>
      <p class="muted" style="margin:10px 0 0">给 PanSave / mdc_ng 这类系统回调：
        <code>POST /api/webhook/ingest?token=…</code>，body 用
        <code>{"Updates":[{"Path":"…"}]}</code> 或 <code>{"paths":["…"]}</code>。</p>
      <div class="row" style="margin-top:10px">
        <input id="webhookToken" style="max-width:420px" value="${esc(settings.WebhookToken || '')}" placeholder="还没有生成 token">
        <button data-action="copy-webhook-token">复制</button>
        <button data-action="webhook-rotate">生成 / 重置</button>
      </div>
    </details>
    <div class="panel"><h3>消息预览</h3>
      <pre style="white-space:pre-wrap;line-height:1.7;margin:0">▶️ 开始播放
👤 Lime · 客厅电视 (Android TV)
📺 三体 S01E03 · 第 3 集
⏱ 12:34 / 45:30 (27%)
🕐 11-10 21:34</pre>
      <pre style="white-space:pre-wrap;line-height:1.7;margin:14px 0 0">✅ 入库通知：女神配对计划 (2025) S02 E11
🌟 主演：梁敏巧 / 叶蒨文 / 关嘉敏 / 罗毓仪 / 李芷晴 等
🆔 影号：TMDB-293060
📋 规则：115
☁️ 来源：115网盘
🧱 分类：综艺 / 华语综艺
🎞️ 版本：1080p WEB-DL SDR 25fps
🧾 文件：1个
💾 大小：1.26G
📺 平台：MyTVSuper
👥 组名：ADWeb
🧮 本季：S02 共10集
⏱️ 时间：2026-11-15 22:35:32</pre>
    </div>`;
  const modeEl = $('#ingestTGMode');
  if (modeEl) modeEl.addEventListener('change', toggleIngestCustom);
  toggleIngestCustom();
}

export function toggleIngestCustom() {
  const mode = $('#ingestTGMode');
  const row = $('#ingestCustomRow');
  if (!mode || !row) return;
  row.style.display = mode.value === 'custom' ? 'flex' : 'none';
}

export function scrapeTimeoutLabel(sec) {
  if (!sec) return '不限';
  if (sec % 3600 === 0) return `${sec / 3600} 小时`;
  if (sec % 60 === 0) return `${sec / 60} 分钟`;
  return `${sec} 秒`;
}

export function tgEventsLabel(raw) {
  if (!raw || raw === 'all') return '全部事件';
  if (raw === 'none') return '未选择';
  const labels = { start: '开始', pause: '暂停', resume: '继续', stop: '停止', stall: '卡顿', health: '健康告警' };
  return raw.split(',').filter(Boolean).map((e) => labels[e] || esc(e)).join('、');
}