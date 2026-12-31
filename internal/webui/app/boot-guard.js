// 旧浏览器内核不认新语法时 app.js 会整份不执行，启动图会一直转圈。
// 8 秒后仍没被移除就换成可见提示，避免无限加载。
// 原来是 index.html 里的内联脚本，为满足 CSP script-src 'self' 拆成外部文件；
// 两套界面（/app/ 与 /web/）共用这一份。
setTimeout(function () {
  var boot = document.getElementById('boot');
  if (!boot) return;
  boot.innerHTML = '<div style="text-align:center;font:14px/1.9 system-ui,-apple-system,sans-serif;color:#8b867c;padding:0 24px">' +
    '页面脚本没能加载<br><span style="font-size:12px;opacity:.75">请升级浏览器，或换 Chrome / Safari 打开</span>' +
    '<br><a href="" style="color:#6f7c46">重试</a></div>';
}, 8000);
