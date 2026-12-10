//go:build !linux

package library

import "io/fs"

// FileCTime 在非 Linux 平台没有可靠的 ctime，退回 mtime。
// 生产环境是 Linux NAS；Windows 主要跑单元测试和本地演示。
func FileCTime(info fs.FileInfo) int64 {
	if info == nil {
		return 0
	}
	return info.ModTime().UnixNano()
}
