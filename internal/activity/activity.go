// Package activity 记录最近一次播放上报时间，供后台任务判断是否有人在看剧。
// 不落库，进程重启后从空闲开始；90 秒内有过进度上报就算播放中。
package activity

import (
	"sync/atomic"
	"time"
)

const PlaybackTTL = 90 * time.Second

var lastPlayback atomic.Int64

// Mark 记录一次播放活动。Sessions/Playing、Progress、Stopped 都可以调用。
func Mark() {
	lastPlayback.Store(time.Now().UnixNano())
}

// Active 表示最近 PlaybackTTL 内有过播放上报。
func Active() bool {
	last := lastPlayback.Load()
	if last <= 0 {
		return false
	}
	return time.Since(time.Unix(0, last)) < PlaybackTTL
}

// Reset 清空活动状态，供测试和进程级重置使用。
func Reset() {
	lastPlayback.Store(0)
}

// Last 返回最近一次播放活动时间，没有活动时为零值。
func Last() time.Time {
	last := lastPlayback.Load()
	if last <= 0 {
		return time.Time{}
	}
	return time.Unix(0, last)
}
