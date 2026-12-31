// 登录、退出、会话恢复与统计缓存
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, api, hideBoot, rt, state, store } from './core.js';
import { renderAlerts, renderSideFoot, route } from './shell.js';
import { closeUserDetail } from './userdetail.js';

// ---------- 登录 ----------
export function isAdmin() {
  return !!(state.user && state.user.Policy && state.user.Policy.IsAdministrator);
}

export function applyRoleUI() {
  const admin = isAdmin();
  const nu = $('#navUsers');
  const nk = $('#navKeys');
  const nl = $('#navLibraries');
  const nh = $('#navHistory');
  const nn = $('#navNotify');
  if (nu) nu.classList.toggle('hidden', !admin);
  if (nk) nk.classList.toggle('hidden', !admin);
  if (nl) nl.classList.toggle('hidden', !admin);
  if (nh) nh.classList.toggle('hidden', !admin);
  if (nn) nn.classList.toggle('hidden', !admin);
}

export function showLogin() {
  // 登录成功时卡片带着 leaving（opacity:0 的退场动画）被隐藏了，
  // 退出登录时去掉这些状态类，否则重新显示出来是一块空白。
  hideBoot();
  const card = $('#loginForm');
  if (card) card.classList.remove('leaving', 'authing', 'shake');
  $('#app').classList.add('hidden');
  $('#login').classList.remove('hidden');
  $('#luser').focus();
}

export function logout() {
  if (rt.userDetail) closeUserDetail();
  const token = state.token;
  if (token) {
    // 吊销服务端 token；失败也不影响本地退出
    fetch('/Sessions/Logout', { method: 'POST', headers: { 'X-Emby-Token': token } })
      .catch(() => {});
  }
  state.token = '';
  state.user = null;
  store.del('lime.token');
  store.del('lime.user');
  showLogin();
}

export async function doLogin(ev) {
  ev.preventDefault();
  const err = $('#loginErr');
  const btn = $('#loginBtn');
  const card = $('#loginForm');
  if (btn.disabled) return;
  err.classList.add('hidden');
  const username = $('#luser').value.trim();
  const pw = $('#lpass').value;
  // 点了就立刻给反馈：禁用按钮 + 文案 + 转圈，避免看起来没反应又连点。
  btn.disabled = true;
  btn.classList.add('busy');
  btn.textContent = '登录中…';
  card.classList.add('authing');
  try {
    const res = await fetch('/Users/AuthenticateByName', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'Authorization': 'MediaBrowser Client="LiMe Web", Device="Browser", DeviceId="lime-web", Version="1.0"',
      },
      body: JSON.stringify({ Username: username, Pw: pw }),
    });
    if (!res.ok) throw new Error(res.status === 401 ? '用户名或密码错误' : `登录失败（${res.status}）`);
    const data = await res.json();
    state.token = data.AccessToken;
    state.user = data.User;
    store.set('lime.token', state.token);
    store.set('lime.user', JSON.stringify(state.user));
    $('#lpass').value = '';
    card.classList.remove('authing');
    card.classList.add('leaving');
    if (!matchMedia('(prefers-reduced-motion: reduce)').matches) {
      await new Promise((r) => setTimeout(r, 260));
    }
    await enterApp();
  } catch (e) {
    card.classList.remove('authing', 'leaving');
    err.textContent = e.message;
    err.classList.remove('hidden');
    card.classList.add('shake');
    setTimeout(() => card.classList.remove('shake'), 460);
  } finally {
    btn.disabled = false;
    btn.classList.remove('busy');
    btn.textContent = '登录';
  }
}

// ---------- 启动 ----------
export async function enterApp() {
  // 校验 token 并刷新用户信息
  const me = await api('/Users/Me');
  // 运维面板只对管理员开放，普通用户直接回媒体库。
  if (!(me.Policy && me.Policy.IsAdministrator)) {
    location.replace('/');
    return;
  }
  $('#login').classList.add('hidden');
  $('#app').classList.remove('hidden');
  hideBoot();
  state.user = me;
  store.set('lime.user', JSON.stringify(me));
  $('#userName').textContent = me.Name;
  applyRoleUI();
  await ensureStats();
  if (!location.hash) {
    location.hash = '#/overview'; // 触发 hashchange → route
  } else {
    await route();
  }
}

export const STATS_TTL = 15000;

// 概览、媒体库、系统页都会用到统计。统计要扫全库，跨页面来回切时
// 没必要每次都重算：15 秒内复用，库有增删改时强制刷新。
// 并发调用共享同一个 in-flight 请求，避免概览页路由和 renderOverview
// 各发一次 /web/api/stats。
// 只共享同一路由代次的请求：切页后旧请求会按 stale 失败，不能把
// 这个 rejected promise 交给新页面，否则新页面会直接不渲染。
export async function ensureStats(force = false) {
  if (!force && state.stats && state.statsAt && Date.now() - state.statsAt < STATS_TTL) {
    renderAlerts(state.stats);
    return state.stats;
  }
  if (!force && rt.statsPromise && rt.statsPromiseSeq === rt.routeSeq) return rt.statsPromise;
  const seq = rt.routeSeq;
  const p = (async () => {
    const data = await api('/web/api/stats');
    if (seq !== rt.routeSeq) return null;
    state.stats = data;
    state.statsAt = Date.now();
    renderSideFoot();
    renderAlerts(data);
    return data;
  })();
  rt.statsPromise = p;
  rt.statsPromiseSeq = seq;
  // Promise.finally 是 ES2018；老 WebView 用 then 的两种结局代替。
  const clearStatsPromise = () => {
    if (rt.statsPromise === p) {
      rt.statsPromise = null;
      rt.statsPromiseSeq = -1;
    }
  };
  p.then(clearStatsPromise, clearStatsPromise);
  return p;
}