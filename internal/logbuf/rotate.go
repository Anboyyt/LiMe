package logbuf

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// RotatingWriter 是按大小轮转的日志文件。运维面板导出的诊断包会读取它，
// 这样进程重启后仍然能拿到上一次运行的日志。
type RotatingWriter struct {
	mu       sync.Mutex
	dir      string
	path     string
	maxBytes int64
	keep     int
	file     *os.File
	size     int64
}

func NewRotatingWriter(dir string, maxBytes int64, keep int) (*RotatingWriter, error) {
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	if keep < 1 {
		keep = 5
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	w := &RotatingWriter{
		dir:      dir,
		path:     filepath.Join(dir, "lime.log"),
		maxBytes: maxBytes,
		keep:     keep,
	}
	if err := w.open(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *RotatingWriter) open() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	w.file = f
	w.size = st.Size()
	return nil
}

func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		if err := w.open(); err != nil {
			return 0, err
		}
	}
	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotateLocked(); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *RotatingWriter) rotateLocked() error {
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	// lime.log.5 先删，再把 .4→.5、.3→.4 … .1 依次后移。
	oldest := fmt.Sprintf("%s.%d", w.path, w.keep)
	_ = os.Remove(oldest)
	for i := w.keep - 1; i >= 1; i-- {
		from := fmt.Sprintf("%s.%d", w.path, i)
		to := fmt.Sprintf("%s.%d", w.path, i+1)
		if _, err := os.Stat(from); err == nil {
			_ = os.Rename(from, to)
		}
	}
	if _, err := os.Stat(w.path); err == nil {
		_ = os.Rename(w.path, w.path+".1")
	}
	return w.open()
}

func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

// Tail 读取最近 maxBytes 的日志，按时间正序拼接。读不到文件时返回空串。
func Tail(dir string, maxBytes int64) string {
	if dir == "" {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = 2 << 20
	}
	base := filepath.Join(dir, "lime.log")
	// 当前文件最新，.1 次之，.2 更旧。先读新的，预算用完就停。
	candidates := []string{base}
	for i := 1; i <= 20; i++ {
		p := fmt.Sprintf("%s.%d", base, i)
		if _, err := os.Stat(p); err != nil {
			break
		}
		candidates = append(candidates, p)
	}

	remaining := maxBytes
	parts := make([]string, 0, len(candidates))
	for _, p := range candidates {
		if remaining <= 0 {
			break
		}
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		st, err := f.Stat()
		if err != nil || st.Size() == 0 {
			_ = f.Close()
			continue
		}
		n := st.Size()
		if n > remaining {
			n = remaining
		}
		if _, err := f.Seek(st.Size()-n, 0); err == nil {
			buf := make([]byte, n)
			if _, err := f.Read(buf); err == nil {
				parts = append(parts, string(buf))
				remaining -= n
			}
		}
		_ = f.Close()
	}
	// candidates 是从新到旧，输出按时间正序。
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, "")
}
