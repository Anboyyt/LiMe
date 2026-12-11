package library

import (
	"fmt"

	"lime/internal/nfo"
)

// 本地剧集元数据缓存。一次扫描里同一季的每一集都会查同一个 tvshow.nfo
// 和同一组剧集海报；逐集 os.Stat + ReadFile + XML 解析在本地元数据库上
// 会把扫描时间成倍放大。缓存只按「剧集根目录」存（几千条），每轮扫描 /
// 每次精准刷新开始时重置，保证能读到新写入的 NFO。
//
// 并发：12 个解析 worker 同时读。读命中直接返回；未命中时多个 worker
// 可能重复解析同一个文件，最后写入结果一致，不做 singleflight。

func (s *Scanner) resetMetaCaches() {
	s.metaMu.Lock()
	s.seriesNFO = make(map[string]seriesNFOEntry)
	s.seriesArt = make(map[string]seriesArtCache)
	s.metaMu.Unlock()
}

func (s *Scanner) ensureMetaCachesLocked() {
	if s.seriesNFO == nil {
		s.seriesNFO = make(map[string]seriesNFOEntry)
	}
	if s.seriesArt == nil {
		s.seriesArt = make(map[string]seriesArtCache)
	}
}

// seriesNFOEntry 缓存 tvshow.nfo 的解析结果和错误。
// 同一剧集根目录只解析一次，失败也只报一次，避免几百集刷屏。
type seriesNFOEntry struct {
	meta *nfo.Metadata
	err  error
}

// loadSeriesNFO 读取剧集根目录的 tvshow.nfo。
// 同一个剧集根目录下的所有季共享一份结果。
func (s *Scanner) loadSeriesNFO(dir string) (*nfo.Metadata, error) {
	root := seriesRootDir(dir)
	s.metaMu.Lock()
	s.ensureMetaCachesLocked()
	if v, ok := s.seriesNFO[root]; ok {
		s.metaMu.Unlock()
		return v.meta, v.err
	}
	s.metaMu.Unlock()

	// 用实际目录查一次，保留原来的「先本目录、再上一层」语义；
	// 结果按根目录缓存，后续季目录直接复用。
	v, err := nfo.LoadSeries(dir)

	s.metaMu.Lock()
	s.ensureMetaCachesLocked()
	s.seriesNFO[root] = seriesNFOEntry{meta: v, err: err}
	s.metaMu.Unlock()
	return v, err
}

// loadSeriesArt 返回剧集根目录的海报/背景图，按根目录缓存。
// 一季几百集时把每集十几次 stat 降到每剧一次。
func (s *Scanner) loadSeriesArt(root string, show *nfo.Metadata) (poster, backdrop string) {
	s.metaMu.Lock()
	s.ensureMetaCachesLocked()
	if v, ok := s.seriesArt[root]; ok {
		s.metaMu.Unlock()
		return v.poster, v.backdrop
	}
	s.metaMu.Unlock()

	poster = show.PosterFile(root, "tvshow")
	backdrop = show.BackdropFile(root, "tvshow")
	// tvshow.nfo 声明了但实际不存在的图片，按剧集根目录记一次。
	// 这是「有 NFO 却没海报」最常见的静默原因。
	for _, name := range show.MissingImages(root) {
		s.noteFailure(failImgMissing, root,
			fmt.Errorf("nfo declares image %s but file missing", name))
	}

	s.metaMu.Lock()
	s.ensureMetaCachesLocked()
	s.seriesArt[root] = seriesArtCache{poster: poster, backdrop: backdrop}
	s.metaMu.Unlock()
	return poster, backdrop
}
