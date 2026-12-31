// LiMe Service Worker：只让站点可安装（「添加到主屏幕」），不做离线缓存。
// 发版后用户刷新即可拿到新静态资源，不会被旧缓存卡住。
self.addEventListener('install', () => {
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim());
});

// 透传所有请求（不调用 respondWith，浏览器走默认网络请求）。
self.addEventListener('fetch', () => {});
