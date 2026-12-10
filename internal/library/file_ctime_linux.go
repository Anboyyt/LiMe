//go:build linux

package library

import (
	"io/fs"
	"syscall"
	"time"
)

// FileCTime 返回文件的 inode change time（UnixNano）。
// 用户态只能改 atime/mtime，ctime 改不回去，因此能兜住
// 「同步工具保留 mtime + 文件大小不变」的同路径替换。
func FileCTime(info fs.FileInfo) int64 {
	if info == nil {
		return 0
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return int64(st.Ctim.Sec)*int64(time.Second) + int64(st.Ctim.Nsec)
	}
	return info.ModTime().UnixNano()
}
