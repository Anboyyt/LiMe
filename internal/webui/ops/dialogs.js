// 地理库下载轮询与密码弹窗
// 由 app.js 拆分而来；跨模块共享的可变运行时状态见 core.js 的 rt。

import { $, api, rt, toast } from './core.js';
import { route } from './shell.js';
import { closeUserDetail } from './userdetail.js';

// ---------- 地理库下载轮询 ----------
export async function pollGeoDownload() {
  for (let i = 0; i < 240; i++) {
    await new Promise((r) => setTimeout(r, 5000));
    if (!location.hash.startsWith('#/users')) return;
    let st;
    try {
      st = await api('/web/api/access-control');
    } catch (e) {
      return;
    }
    if (!st.Download || !st.Download.Running) {
      toast(st.GeoReady ? '地理库已就绪' : '地理库下载失败，请查看日志');
      await route();
      return;
    }
  }
}
// ---------- 密码弹窗 ----------

export function openPwModal(id, name, self, mode = 'password') {
  rt.pwTarget = { id, name, self, mode };
  $('#pwTitle').textContent = mode === 'passwordless-off'
    ? `关闭「${name}」的无密码登录并设置新密码`
    : (self ? '修改我的密码' : `重置「${name}」的密码`);
  $('#pwCurrent').classList.toggle('hidden', !self);
  $('#pwCurrent').value = '';
  $('#pwNew').value = '';
  $('#pwConfirm').value = '';
  $('#pwErr').classList.add('hidden');
  $('#pwModal').classList.remove('hidden');
  (self ? $('#pwCurrent') : $('#pwNew')).focus();
}

export function closePwModal() {
  rt.pwTarget = null;
  $('#pwModal').classList.add('hidden');
}

export async function submitPwModal(ev) {
  ev.preventDefault();
  if (!rt.pwTarget) return;
  const err = $('#pwErr');
  err.classList.add('hidden');

  const current = $('#pwCurrent').value;
  const next = $('#pwNew').value;
  const confirm = $('#pwConfirm').value;
  if (next !== confirm) {
    err.textContent = '两次输入的新密码不一致';
    err.classList.remove('hidden');
    return;
  }
  if (next === '') {
    err.textContent = '新密码不能为空';
    err.classList.remove('hidden');
    return;
  }

  try {
    if (rt.pwTarget.mode === 'passwordless-off') {
      await api(`/web/api/users/${encodeURIComponent(rt.pwTarget.id)}/passwordless`, {
        method: 'POST',
        body: JSON.stringify({ Enabled: false, Password: next }),
      });
      closePwModal();
      closeUserDetail();
      toast('已关闭无密码登录并设置新密码');
      await route();
      return;
    }
    const body = rt.pwTarget.self
      ? { CurrentPw: current, NewPw: next }
      : { NewPw: next, ResetPassword: true };
    await api(`/Users/${encodeURIComponent(rt.pwTarget.id)}/Password`,
      { method: 'POST', body: JSON.stringify(body) });
    const msg = rt.pwTarget.self ? '密码已修改' : '密码已重置';
    closePwModal();
    toast(msg);
  } catch (e) {
    const text = String(e.message || '');
    err.textContent = text.includes('current password') ? '当前密码不正确' : text;
    err.classList.remove('hidden');
  }
}