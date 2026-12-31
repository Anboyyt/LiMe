// 首次绘制前应用亮/暗主题，避免页面先亮后暗闪烁。
// 原来是 index.html 里的内联脚本，为满足 CSP script-src 'self' 拆成外部文件；
// 两套界面（/app/ 与 /web/）共用这一份。
(function () {
  try {
    var t = localStorage.getItem('lime.theme');
    if (!t) t = matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
    document.documentElement.dataset.theme = t;
  } catch (e) {}
})();
