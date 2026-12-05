package logbuf

import (
	"log/slog"
	"strings"
	"sync"
	"time"
)

var (
	levelMu    sync.Mutex
	active     = new(slog.LevelVar)
	baseLevel  = slog.LevelInfo
	debugUntil time.Time
	debugTimer *time.Timer
)

func init() {
	active.Set(baseLevel)
}

// LevelVar 交给 slog.TextHandler，运行时调级别不用重建 logger。
func LevelVar() *slog.LevelVar { return active }

func ParseLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func LevelName(l slog.Level) string {
	switch {
	case l <= slog.LevelDebug:
		return "DEBUG"
	case l <= slog.LevelInfo:
		return "INFO"
	case l <= slog.LevelWarn:
		return "WARN"
	default:
		return "ERROR"
	}
}

// SetBaseLevel 设置默认级别，并清掉临时诊断模式。
func SetBaseLevel(l slog.Level) {
	levelMu.Lock()
	defer levelMu.Unlock()
	baseLevel = l
	debugUntil = time.Time{}
	if debugTimer != nil {
		debugTimer.Stop()
		debugTimer = nil
	}
	active.Set(l)
}

// EnableDebug 临时打开 DEBUG，到时自动回到默认级别。返回结束时间。
func EnableDebug(d time.Duration) time.Time {
	if d <= 0 {
		d = 30 * time.Minute
	}
	levelMu.Lock()
	defer levelMu.Unlock()
	debugUntil = time.Now().Add(d)
	active.Set(slog.LevelDebug)
	if debugTimer != nil {
		debugTimer.Stop()
	}
	debugTimer = time.AfterFunc(d, func() {
		levelMu.Lock()
		defer levelMu.Unlock()
		debugUntil = time.Time{}
		debugTimer = nil
		active.Set(baseLevel)
	})
	return debugUntil
}

// DisableDebug 提前结束临时诊断模式。
func DisableDebug() {
	levelMu.Lock()
	defer levelMu.Unlock()
	debugUntil = time.Time{}
	if debugTimer != nil {
		debugTimer.Stop()
		debugTimer = nil
	}
	active.Set(baseLevel)
}

// LevelState 给面板显示当前级别和诊断模式截止时间。
func LevelState() (string, time.Time) {
	levelMu.Lock()
	defer levelMu.Unlock()
	return LevelName(active.Level()), debugUntil
}
