package store

import (
	"strings"
	"time"
)

// retryBusy 在 SQLITE_BUSY 时重试整个写操作。
//
// busy_timeout 只负责等锁，不负责锁升级死锁；_txlock=immediate 已经把
// 大部分场景挡在 BEGIN，但 WAL checkpoint、长事务仍可能返回 BUSY。
// 探测/入库这类可重入的单条写操作，重试比直接丢弃更划算。
func retryBusy(fn func() error) error {
	delay := 100 * time.Millisecond
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err = fn(); err == nil || !isBusyError(err) {
			return err
		}
		if attempt < 2 {
			time.Sleep(delay)
			delay *= 2
		}
	}
	return err
}

func isBusyError(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "SQLITE_BUSY") || strings.Contains(s, "database is locked")
}
