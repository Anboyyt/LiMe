// Package nightly 提供夜间维护任务的进程内互斥锁。
//
// 扫描、备份、刮削、封面和片源探测都跑在同一个进程里；用一把锁让它们
// 顺序执行，避免大库上扫描和探测同时抢 CPU、磁盘和 115/123 CDN。
package nightly

import "sync"

// Mu 是夜间维护任务共享锁。探测每批结束时释放，其他任务可以插队。
var Mu sync.Mutex
