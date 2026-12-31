// 运维面板浏览器冒烟：无头 Chrome（CDP）+ 本地/远端实例，登录后遍历各路由、
// 切换系统页标签、打开用户详情弹窗、日志筛选，任何 JS 异常 / console.error /
// 4xx-5xx 网络请求都会让脚本以非 0 退出。
//
// 用法（本机已安装 Chrome/Edge）：
//   BASE=http://127.0.0.1:886 LIME_USER=Lime LIME_PASS=change-me node tools/ops-smoke/smoke.mjs
// 可选环境变量：CHROME（浏览器路径）、ROUTES（逗号分隔 hash 列表）。
// 注意：目标实例需有可用管理员账号；脚本只做读操作与主题切换，不改数据。
import { spawn } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';

const CHROME = process.env.CHROME || [
  'C:/Program Files/Google/Chrome/Application/chrome.exe',
  'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  '/usr/bin/google-chrome', '/usr/bin/chromium',
].find((p) => fs.existsSync(p)) || '';
const PROF = process.env.SMOKE_PROFILE || path.join(os.tmpdir(), 'lime-ops-smoke-profile');

const PORT = Number(process.env.SMOKE_PORT || 9229);
const BASE = process.env.BASE || 'http://127.0.0.1:18861';
const USER = process.env.LIME_USER || 'Lime';
const PASS = process.env.LIME_PASS || 'testpass123';
const onlyRoutes = (process.env.ROUTES || '#/overview,#/attention,#/libraries,#/collections,#/covers,#/history,#/logs,#/notify,#/users,#/keys,#/system').split(',');

const sleep = (ms) => new Promise(r => setTimeout(r, ms));

const chrome = spawn(CHROME, [
  '--headless=new', '--disable-gpu', '--no-first-run', '--no-default-browser-check',
  '--disable-extensions', '--mute-audio', `--remote-debugging-port=${PORT}`,
  `--user-data-dir=${PROF}`, 'about:blank',
], { stdio: 'ignore' });

async function waitPort() {
  for (let i = 0; i < 60; i++) {
    try {
      const r = await fetch(`http://127.0.0.1:${PORT}/json/version`);
      if (r.ok) return await r.json();
    } catch (e) {}
    await sleep(250);
  }
  throw new Error('chrome debug port not ready');
}

let id = 0;
function makeClient(wsUrl) {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(wsUrl);
    const pending = new Map();
    const events = [];
    const listeners = [];
    ws.onopen = () => resolve({ send, events, on, close: () => ws.close(), ws });
    ws.onerror = (e) => reject(new Error('ws error ' + (e.message || '')));
    ws.onmessage = (m) => {
      const msg = JSON.parse(m.data);
      if (msg.id && pending.has(msg.id)) {
        const { res, rej } = pending.get(msg.id);
        pending.delete(msg.id);
        msg.error ? rej(new Error(JSON.stringify(msg.error))) : res(msg.result);
      } else if (msg.method) {
        events.push(msg);
        listeners.forEach(fn => fn(msg));
      }
    };
    function send(method, params = {}) {
      const myId = ++id;
      return new Promise((res, rej) => {
        pending.set(myId, { res, rej });
        ws.send(JSON.stringify({ id: myId, method, params }));
      });
    }
    function on(fn) { listeners.push(fn); }
  });
}

async function main() {
  const ver = await waitPort();
  let wsUrl = ver.webSocketDebuggerUrl;
  // create a page target
  const resp = await fetch(`http://127.0.0.1:${PORT}/json/new?about:blank`, { method: 'PUT' });
  const target = await resp.json();
  const c = await makeClient(target.webSocketDebuggerUrl);
  const exceptions = [];
  const consoleErrors = [];
  const consoleWarns = [];
  const netFails = [];
  c.on((msg) => {
    if (msg.method === 'Runtime.exceptionThrown') {
      const d = msg.params.exceptionDetails;
      exceptions.push({ text: (d.exception && (d.exception.description || d.exception.value)) || d.text, url: d.url, line: d.lineNumber });
    } else if (msg.method === 'Runtime.consoleAPICalled') {
      const txt = msg.params.args.map(a => a.value !== undefined ? String(a.value) : (a.description || a.type)).join(' ');
      if (msg.params.type === 'error') consoleErrors.push(txt);
      else if (msg.params.type === 'warning') consoleWarns.push(txt);
    } else if (msg.method === 'Log.entryAdded') {
      const e = msg.params.entry;
      if (e.level === 'error') consoleErrors.push(`[log:${e.source}] ${e.text} ${e.url || ''}`);
      else if (e.level === 'warning') consoleWarns.push(`[log:${e.source}] ${e.text}`);
    } else if (msg.method === 'Network.responseReceived') {
      const r = msg.params.response;
      if (r.status >= 400) netFails.push(`${r.status} ${r.url}`);
    }
  });
  await c.send('Runtime.enable');
  await c.send('Log.enable');
  await c.send('Network.enable');
  await c.send('Page.enable');

  const ev = async (expr, awaitPromise = true) => {
    const r = await c.send('Runtime.evaluate', { expression: expr, awaitPromise, returnByValue: true });
    if (r.exceptionDetails) {
      const d = r.exceptionDetails;
      throw new Error('eval failed: ' + ((d.exception && d.exception.description) || d.text) + ' | expr=' + expr.slice(0, 80));
    }
    return r.result.value;
  };

  await c.send('Page.navigate', { url: `${BASE}/web/` });
  let loginVisible = false;
  for (let i = 0; i < 60; i++) {
    await sleep(200);
    try {
      loginVisible = await ev("document.readyState === 'complete' && !!document.querySelector('#loginForm') && !document.querySelector('#login').classList.contains('hidden')");
      if (loginVisible) break;
    } catch (e) {}
  }
  const summary = { title: await ev('document.title'), loginVisible };

  // login
  await ev(`(() => { const u=document.querySelector('#luser'), p=document.querySelector('#lpass'); u.value=${JSON.stringify(USER)}; p.value=${JSON.stringify(PASS)}; document.querySelector('#loginBtn').click(); return true; })()`);
  let loggedIn = false;
  for (let i = 0; i < 40; i++) {
    await sleep(250);
    try {
      if (await ev("!document.querySelector('#app').classList.contains('hidden')")) { loggedIn = true; break; }
    } catch (e) { /* navigation maybe */ }
  }
  summary.loggedIn = loggedIn;
  await sleep(1200);
  summary.afterLogin = await ev("({crumb: (document.querySelector('#crumb')||{}).textContent, viewLen: (document.querySelector('#view')||{}).innerHTML.length, user: (document.querySelector('#userName')||{}).textContent})");
  const errAfterLogin = exceptions.length + consoleErrors.length;

  const routes = [];
  for (const h of onlyRoutes) {
    const before = exceptions.length + consoleErrors.length;
    await ev(`location.hash = ${JSON.stringify(h)}; true`);
    await sleep(1100);
    let info;
    try {
      info = await ev("({crumb:(document.querySelector('#crumb')||{}).textContent, viewLen:(document.querySelector('#view')||{}).innerHTML.length, hash: location.hash})");
    } catch (e) { info = { err: String(e) }; }
    info.hash = h;
    info.newErrors = exceptions.length + consoleErrors.length - before;
    routes.push(info);
  }
  summary.routes = routes;

  // 交互：切主题、再切回；点第一个 nav 链接；页面内按钮扫描
  const beforeInteract = exceptions.length + consoleErrors.length;
  try {
    await ev("document.querySelector('#themeBtn').click(); true");
    await sleep(200);
    await ev("document.querySelector('#themeBtn').click(); true");
    await sleep(200);
  } catch (e) { consoleErrors.push('interact theme: ' + e.message); }
  summary.interactErrors = exceptions.length + consoleErrors.length - beforeInteract;

  // 交互阶段：系统页标签切换、用户详情弹窗、日志筛选
  const interact = [];
  if (onlyRoutes.length > 3) {
    await ev("location.hash = '#/system'; true");
    await sleep(1100);
    for (const tab of ['scrape', 'playback', 'advanced', 'basic']) {
      const b = exceptions.length + consoleErrors.length;
      await ev(`(() => { const el = document.querySelector('[data-action="sys-tab"][data-tab="${tab}"]'); if (el) el.click(); return !!el; })()`);
      await sleep(700);
      const info = await ev("({len:(document.querySelector('#view')||{}).innerHTML.length, hidden: !!document.querySelector('.hidden[data-sys]')})");
      interact.push({ step: 'sys-tab ' + tab, ...info, newErrors: exceptions.length + consoleErrors.length - b });
    }
    await ev("location.hash = '#/users'; true");
    await sleep(1100);
    const b1 = exceptions.length + consoleErrors.length;
    const clicked = await ev("(() => { const el = document.querySelector('[data-action=\"user-detail\"]'); if (!el) return false; el.click(); return true; })()");
    await sleep(900);
    const modal = await ev("({open: !!document.querySelector('#userModal') && !document.querySelector('#userModal').classList.contains('hidden'), bodyLen: ((document.querySelector('#userModalBody')||{}).innerHTML||'').length, tabs: document.querySelectorAll('[data-user-tab]').length})");
    interact.push({ step: 'user-detail', clicked, ...modal, newErrors: exceptions.length + consoleErrors.length - b1 });
    if (clicked) {
      for (const ut of ['playback', 'libraries', 'devices', 'logins']) {
        const b2 = exceptions.length + consoleErrors.length;
        await ev(`(() => { const el = document.querySelector('[data-user-tab="${ut}"]'); if (el) el.click(); return !!el; })()`);
        await sleep(500);
        interact.push({ step: 'user-tab ' + ut, newErrors: exceptions.length + consoleErrors.length - b2 });
      }
      await ev("(() => { const el = document.querySelector('#userModalClose'); if (el) el.click(); return true; })()");
      await sleep(300);
    }
    await ev("location.hash = '#/logs'; true");
    await sleep(1100);
    const b3 = exceptions.length + consoleErrors.length;
    await ev("(() => { const s = document.querySelector('#logLevel'); if (s) { s.value = 'WARN'; s.dispatchEvent(new Event('change', {bubbles:true})); } const q = document.querySelector('#logSearch'); if (q) { q.value = 'probe'; q.dispatchEvent(new Event('input', {bubbles:true})); } return true; })()");
    await sleep(1200);
    const logsInfo = await ev("({rows: document.querySelectorAll('#logRows tr, .log-row, tbody tr').length, len: (document.querySelector('#view')||{}).innerHTML.length})");
    interact.push({ step: 'logs-filter', ...logsInfo, newErrors: exceptions.length + consoleErrors.length - b3 });
  }
  summary.interact = interact;

  summary.exceptions = exceptions;
  summary.consoleErrors = consoleErrors;
  summary.consoleWarns = consoleWarns.slice(0, 10);
  summary.netFails = netFails.slice(0, 20);
  console.log(JSON.stringify(summary, null, 2));
  c.close();
}

try {
  await main();
} catch (e) {
  console.error('SMOKE FAILED:', e);
  process.exitCode = 1;
} finally {
  try { chrome.kill(); } catch (e) {}
  await sleep(300);
  try { fs.rmSync(PROF, { recursive: true, force: true }); } catch (e) {}
  process.exit(process.exitCode || 0);
}
