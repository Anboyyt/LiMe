package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"lime/internal/store"
)

type libraryPayload struct {
	Name  string   `json:"Name"`
	Path  string   `json:"Path"`  // 兼容旧客户端：单路径
	Paths []string `json:"Paths"` // 推荐：多个文件夹
	Kind  string   `json:"Kind"`
}

// libraryUpdateResponse 在库对象上附带路径变更/扫描状态，旧客户端忽略即可。
type libraryUpdateResponse struct {
	*store.Library
	PathsChanged bool `json:"PathsChanged"`
	KindChanged  bool `json:"KindChanged"`
	ScanStarted  bool `json:"ScanStarted"`
}

// writeLibraryConflict 把路径冲突换成 409 文案；不是冲突错误时返回 false。
func writeLibraryConflict(w http.ResponseWriter, err error) bool {
	var ov *store.LibraryPathOverlapError
	if errors.As(err, &ov) {
		writeError(w, http.StatusConflict, ov.Error())
		return true
	}
	if errors.Is(err, store.ErrLibraryPathExists) {
		writeError(w, http.StatusConflict, "这个路径已经是一个媒体库")
		return true
	}
	return false
}

// sameLibraryPaths 判断保存前后的路径集合是否一致（顺序无关）。
func sameLibraryPaths(a, b []string) bool {
	set := make(map[string]struct{}, len(a))
	for _, p := range a {
		p = filepath.Clean(strings.TrimSpace(p))
		if p == "" || p == "." {
			continue
		}
		set[p] = struct{}{}
	}
	seen := make(map[string]struct{}, len(b))
	for _, p := range b {
		p = filepath.Clean(strings.TrimSpace(p))
		if p == "" || p == "." {
			continue
		}
		if _, ok := set[p]; !ok {
			return false
		}
		seen[p] = struct{}{}
	}
	return len(seen) == len(set)
}

// webLibraries 是面板的媒体库列表/新建接口。
func (h *Handler) webLibraries(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if _, ok := h.requireUser(w, r); !ok {
			return
		}
		stats, err := h.cachedStats()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "load libraries failed")
			return
		}
		writeJSON(w, http.StatusOK, h.libraryWebViews(r, stats.Libraries))
		return
	}

	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	var p libraryPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name, paths, kind, err := h.validateLibraryPayload(p)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	lib, err := h.db.CreateLibrary(r.Context(), name, paths, kind)
	if writeLibraryConflict(w, err) {
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create library failed")
		return
	}
	h.invalidateStats()
	go h.reloadRealtime()
	writeJSON(w, http.StatusCreated, lib)
}

// webLibraryByID 处理改名/改路径/改类型和删除。
func (h *Handler) webLibraryByID(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	oldLib, err := h.db.GetLibrary(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "library not found")
		return
	}

	switch r.Method {
	case http.MethodPut:
		var p libraryPayload
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		name, paths, kind, err := h.validateLibraryPayload(p)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		pathsChanged := !sameLibraryPaths(oldLib.Paths, paths)
		kindChanged := oldLib.Kind != kind
		// 空库改类型不必重扫；已有条目时重新扫一次（auto 会重新推断，其它类型刷新展示）。
		kindNeedsScan := false
		if kindChanged {
			if n, err := h.db.CountLibraryItems(r.Context(), id); err == nil {
				kindNeedsScan = n > 0
			}
		}
		if err := h.db.UpdateLibrary(r.Context(), id, name, paths, kind); err != nil {
			if writeLibraryConflict(w, err) {
				return
			}
			writeError(w, http.StatusInternalServerError, "update library failed")
			return
		}
		// 增删文件夹要重新遍历一次：新增的目录要入库；移除的目录靠全量扫描
		// 结束时的 pruneOutsidePaths 清掉。改内容类型也重新扫描一次（auto 会重新推断，
		// 其它类型影响默认浏览页/合集折叠；已有条目的类型不会自动改写）。
		// 扫描进行中就等下一次全量扫描。
		scanStarted := false
		if pathsChanged || kindNeedsScan {
			if h.scanner.Status().Running {
				h.log.Info("library changed during scan; scan deferred", "library", name,
					"paths_changed", pathsChanged, "kind_changed", kindChanged)
			} else {
				scanStarted = true
				go func(libID, libName string) {
					n, err := h.scanner.ScanLibrary(libID)
					if err != nil {
						h.log.Error("library scan failed", "library", libName, "err", err)
						return
					}
					h.log.Info("library scan done", "library", libName, "strm", n)
					h.invalidateFilterCache()
					h.notifyScanDone(libName, n)
				}(id, name)
			}
		}
		if pathsChanged {
			h.invalidateFilterCache()
			go h.reloadRealtime()
		}
		h.invalidateStats()
		lib, _ := h.db.GetLibrary(r.Context(), id)
		writeJSON(w, http.StatusOK, libraryUpdateResponse{
			Library:      lib,
			PathsChanged: pathsChanged,
			KindChanged:  kindChanged,
			ScanStarted:  scanStarted,
		})

	case http.MethodDelete:
		if h.scanner.Status().Running {
			writeError(w, http.StatusConflict, "扫描进行中，稍后再删除")
			return
		}
		if err := h.db.DeleteLibrary(r.Context(), id); err != nil {
			writeError(w, http.StatusInternalServerError, "delete library failed")
			return
		}
		if h.scanner != nil {
			h.scanner.ForgetLibrary(id)
		}
		h.invalidateStats()
		h.invalidateFilterCache()
		go h.reloadRealtime()
		w.WriteHeader(http.StatusNoContent)

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// webLibraryScan 只扫描指定库。
func (h *Handler) webLibraryScan(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	lib, err := h.db.GetLibrary(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "library not found")
		return
	}
	if h.scanner.Status().Running {
		writeError(w, http.StatusConflict, "扫描进行中")
		return
	}
	go func() {
		n, err := h.scanner.ScanLibrary(id)
		if err != nil {
			h.log.Error("library scan failed", "library", lib.Name, "err", err)
			return
		}
		h.log.Info("library scan done", "library", lib.Name, "strm", n)
		h.invalidateFilterCache()
		h.notifyScanDone(lib.Name, n)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"Started": true})
}

type browseEntry struct {
	Name string `json:"Name"`
	Path string `json:"Path"`
}

type libraryRootEntry struct {
	Name string `json:"Name"`
	Path string `json:"Path"`
}

// webLibraryRoots 给面板的「已挂载文件夹」下拉框返回候选路径。
func (h *Handler) webLibraryRoots(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	seen := make(map[string]bool)
	out := make([]libraryRootEntry, 0, 8)
	for _, p := range h.libraryRoots() {
		st, err := os.Stat(p)
		if err != nil || !st.IsDir() {
			continue
		}
		p = filepath.ToSlash(filepath.Clean(p))
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, libraryRootEntry{Name: filepath.Base(p), Path: p})
	}
	writeJSON(w, http.StatusOK, out)
}

// browseMediaExts 用于目录选择器提示当前目录里有没有视频文件（只看直接子文件）。
var browseMediaExts = map[string]bool{
	".strm": true, ".mp4": true, ".mkv": true, ".avi": true, ".mov": true,
	".wmv": true, ".flv": true, ".ts": true, ".m2ts": true, ".mts": true,
	".mpg": true, ".mpeg": true, ".m4v": true, ".webm": true, ".rmvb": true,
	".rm": true, ".asf": true, ".f4v": true, ".3gp": true, ".ogv": true,
	".vob": true,
}

// webBrowseDirs 给面板的路径下拉框列出某个目录下的子目录。
func (h *Handler) webBrowseDirs(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		path = h.browseStart()
	}
	clean, err := h.checkLibraryDir(path)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	entries, err := os.ReadDir(clean)
	if err != nil {
		writeError(w, http.StatusBadRequest, "读取目录失败："+err.Error())
		return
	}
	dirs := make([]browseEntry, 0, len(entries))
	truncated := false
	mediaFiles := 0
	for _, e := range entries {
		if !e.IsDir() {
			if browseMediaExts[strings.ToLower(filepath.Ext(e.Name()))] {
				mediaFiles++
			}
			continue
		}
		if len(dirs) >= 500 {
			truncated = true
			continue
		}
		dirs = append(dirs, browseEntry{Name: e.Name(), Path: filepath.ToSlash(filepath.Join(clean, e.Name()))})
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].Name < dirs[j].Name })

	writeJSON(w, http.StatusOK, map[string]any{
		"Path":       filepath.ToSlash(clean),
		"Dirs":       dirs,
		"Truncated":  truncated,
		"MediaFiles": mediaFiles,
	})
}

// browseStart 返回目录选择器的默认起点：第一个存在的已注册库路径，
// 否则 /strm、/media，都没有就从根目录开始。
func (h *Handler) browseStart() string {
	for _, p := range h.libraryRoots() {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
	}
	// 容器内是 Linux，根目录就是 "/"；Windows 本地运行时 "/" 不算绝对
	// 路径，回退到当前盘根（如 C:\），否则目录浏览器打不开。
	if st, err := os.Stat(string(filepath.Separator)); err == nil && st.IsDir() && filepath.IsAbs(string(filepath.Separator)) {
		return string(filepath.Separator)
	}
	if wd, err := os.Getwd(); err == nil {
		if vol := filepath.VolumeName(wd); vol != "" {
			return vol + string(filepath.Separator)
		}
	}
	return "."
}

// libraryRoots 返回面板目录选择器的候选根路径。显式配置 LIME_LIBRARY_ROOTS
// 时它同时作为白名单；没配时只用于给出默认起点，不代表其它目录不能选。
func (h *Handler) libraryRoots() []string {
	if len(h.cfg.LibraryRoots) > 0 {
		return h.cfg.LibraryRoots
	}
	var roots []string
	seen := make(map[string]bool)
	add := func(p string) {
		p = filepath.Clean(p)
		if p == "" || p == "." || seen[p] {
			return
		}
		seen[p] = true
		roots = append(roots, p)
	}
	if libs, err := h.db.ListLibraries(context.Background()); err == nil {
		for _, l := range libs {
			if len(l.Paths) > 0 {
				for _, p := range l.Paths {
					add(p)
				}
			} else if l.Path != "" {
				add(l.Path)
			}
		}
	}
	for _, d := range []string{"/media", "/strm"} {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			add(d)
		}
	}
	// 容器里挂载进来的盘（/资料库、/动画库…）直接列出来，面板不用手输。
	for _, d := range h.mountedLibraryRoots() {
		add(d)
	}
	if len(roots) == 0 {
		roots = []string{"/media", "/strm"}
	}
	return roots
}

// mountedLibraryRoots 从 /proc/self/mountinfo 里挑出看起来像媒体目录的挂载点：
// 真实文件系统、目录、非系统路径。Windows 本地运行时没有这个文件，返回空。
func (h *Handler) mountedLibraryRoots() []string {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	defer f.Close()

	var out []string
	seen := make(map[string]bool)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		mp, fs, ok := parseMountInfoLine(sc.Text())
		if !ok || mp == "/" || pseudoFilesystems[fs] {
			continue
		}
		if h.reservedLibraryPath(mp) {
			continue
		}
		st, err := os.Stat(mp)
		if err != nil || !st.IsDir() {
			continue
		}
		mp = filepath.Clean(mp)
		if seen[mp] {
			continue
		}
		seen[mp] = true
		out = append(out, mp)
	}
	sort.Strings(out)
	return out
}

// parseMountInfoLine 解析 mountinfo 的一行，返回挂载点和文件系统类型。
// 格式：id parent major:minor root mountpoint options - fstype source ...
func parseMountInfoLine(line string) (mountPoint, fstype string, ok bool) {
	parts := strings.SplitN(line, " - ", 2)
	if len(parts) != 2 {
		return "", "", false
	}
	left := strings.Fields(parts[0])
	right := strings.Fields(parts[1])
	if len(left) < 5 || len(right) < 1 {
		return "", "", false
	}
	return unescapeMountPath(left[4]), right[0], true
}

// mountinfo 里的空格、制表符、换行、反斜杠会被转义成 \040 这类八进制。
func unescapeMountPath(p string) string {
	return strings.NewReplacer(
		`\040`, " ",
		`\011`, "\t",
		`\012`, "\n",
		`\134`, `\`,
	).Replace(p)
}

var pseudoFilesystems = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true,
	"tmpfs": true, "ramfs": true, "mqueue": true, "shm": true,
	"cgroup": true, "cgroup2": true, "overlay": true, "nsfs": true,
	"securityfs": true, "debugfs": true, "tracefs": true, "configfs": true,
	"fusectl": true, "efivarfs": true, "bpf": true, "pstore": true,
	"autofs": true, "hugetlbfs": true,
}

func (h *Handler) checkLibraryDir(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("路径不能为空")
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("路径必须是绝对路径，例如 /strm/电影")
	}
	path = filepath.Clean(path)

	// 显式配了 LIME_LIBRARY_ROOTS 就按白名单限制；没配时允许任意已存在的
	// 绝对路径（和 Emby/Jellyfin 一致），只排除程序、数据目录和系统目录。
	if len(h.cfg.LibraryRoots) > 0 {
		allowed := false
		for _, root := range h.cfg.LibraryRoots {
			root = filepath.Clean(root)
			if path == root || strings.HasPrefix(path, root+string(filepath.Separator)) {
				allowed = true
				break
			}
		}
		if !allowed {
			return "", fmt.Errorf("路径必须在这些目录下：%s", strings.Join(h.cfg.LibraryRoots, ", "))
		}
	} else if h.reservedLibraryPath(path) {
		return "", fmt.Errorf("不能把系统目录或数据目录设为媒体库：%s", path)
	}

	st, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("路径不存在或容器未挂载：%s", path)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("路径不是目录：%s", path)
	}
	return path, nil
}

// reservedLibraryPath 判断路径是否属于程序、数据或系统目录。只在没有
// 显式配置 LIME_LIBRARY_ROOTS、允许任意路径时生效，避免管理员误选。
func (h *Handler) reservedLibraryPath(path string) bool {
	reserved := []string{
		"/proc", "/sys", "/dev", "/etc", "/boot", "/run",
		"/app", "/usr", "/bin", "/sbin", "/lib", "/lib64",
		"/backup",
	}
	if h.cfg.DataDir != "" {
		reserved = append(reserved, h.cfg.DataDir)
	}
	if h.cfg.BackupDir != "" {
		reserved = append(reserved, h.cfg.BackupDir)
	}
	for _, r := range reserved {
		r = filepath.Clean(r)
		if r == "" || r == "." || r == string(filepath.Separator) {
			continue
		}
		if path == r || strings.HasPrefix(path, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (h *Handler) validateLibraryPayload(p libraryPayload) (name string, paths []string, kind string, err error) {
	name = strings.TrimSpace(p.Name)
	if name == "" {
		return "", nil, "", fmt.Errorf("库名称不能为空")
	}
	if len([]rune(name)) > 60 {
		return "", nil, "", fmt.Errorf("库名称太长")
	}

	raw := p.Paths
	if len(raw) == 0 && strings.TrimSpace(p.Path) != "" {
		raw = []string{p.Path}
	}
	if len(raw) == 0 {
		return "", nil, "", fmt.Errorf("至少需要一个文件夹路径")
	}
	seen := make(map[string]bool, len(raw))
	for _, rp := range raw {
		cp, cerr := h.checkLibraryDir(rp)
		if cerr != nil {
			return "", nil, "", cerr
		}
		if !seen[cp] {
			seen[cp] = true
			paths = append(paths, cp)
		}
	}

	switch strings.ToLower(strings.TrimSpace(p.Kind)) {
	case "movies", "movie":
		kind = "movies"
	case "tvshows", "tv", "series":
		kind = "tvshows"
	case "mixed":
		kind = "mixed"
	case "auto", "":
		kind = "auto"
	default:
		return "", nil, "", fmt.Errorf("类型只能是 movies / tvshows / mixed / auto")
	}
	return name, paths, kind, nil
}

// webLibraryMove 上移/下移媒体库，用于自定义导航顺序。
func (h *Handler) webLibraryMove(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	dir := r.URL.Query().Get("dir")
	if dir != "up" && dir != "down" {
		writeError(w, http.StatusBadRequest, "dir must be up or down")
		return
	}
	if err := h.db.MoveLibrary(r.Context(), r.PathValue("id"), dir == "up"); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "library not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "move library failed")
		return
	}
	h.invalidateStats()
	w.WriteHeader(http.StatusNoContent)
}

// webLibraryReorder 按前端拖拽后的顺序批量重排媒体库。
func (h *Handler) webLibraryReorder(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	var p struct {
		Ids []string `json:"Ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(p.Ids) == 0 {
		writeError(w, http.StatusBadRequest, "ids is required")
		return
	}
	if err := h.db.ReorderLibraries(r.Context(), p.Ids); err != nil {
		writeError(w, http.StatusInternalServerError, "reorder libraries failed")
		return
	}
	h.invalidateStats()
	w.WriteHeader(http.StatusNoContent)
}
