package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"lime/internal/store"
)

// maxUploadImage 限制单张上传图片大小。
// 动态封面是 APNG：320x180、24fps、8 秒实测 27MB，base64 后约 36MB，
// 所以不能按静态图的几 MB 来卡。
const maxUploadImage = 64 << 20

// uploadItemImage 处理 Emby 的写回图片接口：
//
//	POST /Items/{id}/Images/{type}
//	POST /Items/{id}/Images/{type}/{index}
//
// 目标既可能是媒体条目，也可能是媒体库（生成器给库换封面时用库 ID）、
// 「合集」视图（id=collections）或单个合集（BoxSet，图写 collections 表并加锁）。
// Emby 约定成功返回 204，响应体为空。
func (h *Handler) uploadItemImage(w http.ResponseWriter, r *http.Request) {
	// 图片写回会改所有用户共享的元数据，且 APNG 转换会调用 ffmpeg；
	// 和人物头像写回保持一致，只允许管理员/管理员 API Key 调用。
	user, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}

	id := r.PathValue("itemId")
	imageType := strings.ToLower(r.PathValue("imageType"))
	if id == collectionsViewID && imageType == "thumb" {
		// 「合集」视图的 Thumb 与 Primary 同图（serveCollectionsViewImage 口径）。
		imageType = "primary"
	}

	it, itemErr := h.db.GetItem(r.Context(), id)
	var lib *store.Library
	var col *store.Collection
	if itemErr != nil {
		l, err := h.db.GetLibrary(r.Context(), id)
		switch {
		case err == nil:
			lib = l
		case id == collectionsViewID:
			// 「合集」视图（CollectionFolder）在 /Views 里与媒体库同级，封面同样写 library-images。
			lib = &store.Library{ID: collectionsViewID, Name: "合集", Kind: "boxsets"}
		default:
			// 合集（BoxSet）不是 items 行，封面写回 collections 表并加锁。
			if c, cerr := h.db.GetCollection(r.Context(), id); cerr == nil && c != nil {
				col = c
			} else {
				// 演员头像写回：mdc_ng 等刮削器按 Emby 习惯用人物 ID 调这里。
				p, perr := h.db.PersonImageByID(r.Context(), id)
				if perr != nil {
					p, perr = h.db.PersonImageByName(r.Context(), id)
				}
				if perr == nil && p != nil {
					h.savePersonImage(w, r, user, p, imageType)
					return
				}
				writeError(w, http.StatusNotFound, "item not found")
				return
			}
		}
	}
	libID := ""
	if it != nil {
		libID = it.LibraryID
	}
	if lib != nil {
		libID = lib.ID
	}
	// 合集跨库，没有单一 library_id；能走到这里的只有管理员（requireAdmin）。
	if col == nil && !h.canAccessLibrary(r.Context(), user, libID) {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}

	body, err := readUploadedImage(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid image body")
		return
	}
	// 部分工具（TgtoDrive 就是）把图片 base64 后再 POST，原样落盘客户端解不出来。
	body = normalizeImageBody(body)

	if len(body) == 0 {
		writeError(w, http.StatusBadRequest, "empty image body")
		return
	}
	if len(body) > maxUploadImage {
		writeError(w, http.StatusRequestEntityTooLarge, "image too large")
		return
	}
	// 动态封面生成器输出的是 APNG。SenPlayer 这类客户端只认 GIF 动图，
	// APNG 只会显示第一帧，而且 28MB 太大。这里统一转成 GIF（约 2MB）。
	// 转码单次 5–13 秒，不能阻塞上传请求：先原样保存 APNG 立即返回 204，
	// 再交给后台单 worker 串行转换；队列满时才退回同步转换。
	// 转换失败保留 APNG（至少能显示首帧），不影响上传成功。
	apng := isAnimatedPNG(body)
	ext, okExt := imageExtFor(body, r.Header.Get("Content-Type"))
	if !okExt {
		writeError(w, http.StatusBadRequest, "unsupported image format")
		return
	}

	absData, err := filepath.Abs(h.cfg.DataDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	if col != nil {
		h.saveCollectionImage(r.Context(), w, absData, col, imageType, ext, apng, body)
		return
	}

	if lib != nil {
		suffix := ""
		switch imageType {
		case "primary", "":
		case "backdrop":
			suffix = "backdrop"
		default:
			writeError(w, http.StatusBadRequest, "unsupported image type")
			return
		}
		base := lib.ID + "-custom"
		if suffix != "" {
			base += "-" + suffix
		}
		if apng {
			rel, err := writeImageFile(absData, "library-images", base, ext, body)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "save image failed")
				return
			}
			if h.enqueueAPNGConvert(absData, "library-images", base, rel, func(apngLen, gifLen int) error {
				h.log.Info("animated cover transcoded", "apng_bytes", apngLen, "gif_bytes", gifLen)
				return nil
			}) {
				h.log.Info("library image uploaded", "library", lib.Name, "type", imageType, "bytes", len(body))
				w.WriteHeader(http.StatusNoContent)
				return
			}
			body = transcodeAPNGSync(body, h.log)
			if convertedExt, ok := imageExtFor(body, r.Header.Get("Content-Type")); ok {
				ext = convertedExt
			}
		}
		if _, err := writeImageFile(absData, "library-images", base, ext, body); err != nil {
			writeError(w, http.StatusInternalServerError, "save image failed")
			return
		}
		h.log.Info("library image uploaded", "library", lib.Name, "type", imageType, "bytes", len(body))
		w.WriteHeader(http.StatusNoContent)
		return
	}

	switch imageType {
	case "primary", "backdrop", "logo":
	default:
		writeError(w, http.StatusBadRequest, "unsupported image type")
		return
	}
	// 文件名带纳秒时间戳：换图后路径和 ImageTag 都会变，客户端不会继续用旧缓存；
	// 连续快速上传也不会同秒互相覆盖。
	base := fmt.Sprintf("%s-%s-%d", it.ID, imageType, time.Now().UnixNano())
	if apng {
		rel, err := writeImageFile(absData, "images", base, ext, body)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "save image failed")
			return
		}
		if err := h.setUploadedItemImage(r.Context(), it, imageType, rel); err != nil {
			writeError(w, http.StatusInternalServerError, "save image failed")
			return
		}
		gifRel := filepath.ToSlash(filepath.Join("images", base+".gif"))
		if h.enqueueAPNGConvert(absData, "images", base, rel, func(apngLen, gifLen int) error {
			h.log.Info("animated cover transcoded", "apng_bytes", apngLen, "gif_bytes", gifLen)
			// 转换是后台串行跑的：期间可能又上传了新图，只有条目仍指向这张 APNG
			// 才替换成转换后的 GIF，避免旧任务把新图覆盖回去。
			// 回调在后台队列里异步执行，不能用 r.Context()（请求早已结束、ctx 已取消）。
			cur, err := h.db.GetItem(context.Background(), it.ID)
			if err != nil || itemArtworkPath(cur, imageType) != rel {
				return nil
			}
			if err := h.setUploadedItemImage(r.Context(), cur, imageType, gifRel); err != nil {
				h.log.Warn("update image path after apng convert failed", "item", it.ID, "err", err)
				return err
			}
			return nil
		}) {
			h.log.Info("item image uploaded", "item", it.Name, "type", imageType, "bytes", len(body))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		body = transcodeAPNGSync(body, h.log)
		if convertedExt, ok := imageExtFor(body, r.Header.Get("Content-Type")); ok {
			ext = convertedExt
		}
	}
	rel, err := writeImageFile(absData, "images", base, ext, body)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "save image failed")
		return
	}
	if err := h.setUploadedItemImage(r.Context(), it, imageType, rel); err != nil {
		writeError(w, http.StatusInternalServerError, "save image failed")
		return
	}
	h.log.Info("item image uploaded", "item", it.Name, "type", imageType, "bytes", len(body))
	w.WriteHeader(http.StatusNoContent)
}

// setUploadedItemImage 保存管理员手工上传的条目图片：
// 电影/剧集的海报、背景图置锁（防刮削/回填覆盖）并级联剧集的季/单集继承图；
// logo 以及季/单集维持原逻辑（不置锁），避免影响客户端写回单集剧照的旧行为。
func (h *Handler) setUploadedItemImage(ctx context.Context, it *store.Item, imageType, rel string) error {
	if imageType != "logo" && (it.Type == store.TypeMovie || it.Type == store.TypeSeries) {
		oldRel, err := h.db.ReplaceArtwork(ctx, it.ID, imageType, rel, true)
		if err != nil {
			return err
		}
		// 换图/APNG 转 GIF 后旧文件没人引用就及时回收（被其它条目或合集共用则保留）。
		if absData, aerr := filepath.Abs(h.cfg.DataDir); aerr == nil {
			h.removeUnreferencedImage(ctx, absData, imageType, oldRel)
		}
		return nil
	}
	return h.db.SetItemImage(ctx, it.ID, imageType, rel)
}

// itemArtworkPath 返回条目当前某类图片的路径。
func itemArtworkPath(it *store.Item, imageType string) string {
	switch imageType {
	case "primary":
		return it.ImagePath
	case "backdrop":
		return it.BackdropPath
	case "logo":
		return it.LogoPath
	}
	return ""
}

// deleteItemImage 处理 DELETE /Items/{id}/Images/{type}[/{index}]。
// 生成器替换封面前可能先删旧图；删完 GET 会回落到自动生成的库封面。
func (h *Handler) deleteItemImage(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	id := r.PathValue("itemId")
	imageType := strings.ToLower(r.PathValue("imageType"))
	if id == collectionsViewID && imageType == "thumb" {
		imageType = "primary"
	}

	it, itemErr := h.db.GetItem(r.Context(), id)
	var lib *store.Library
	var col *store.Collection
	if itemErr != nil {
		l, err := h.db.GetLibrary(r.Context(), id)
		switch {
		case err == nil:
			lib = l
		case id == collectionsViewID:
			lib = &store.Library{ID: collectionsViewID, Name: "合集", Kind: "boxsets"}
		default:
			if c, cerr := h.db.GetCollection(r.Context(), id); cerr == nil && c != nil {
				col = c
			} else {
				// 演员头像写回：mdc_ng 等刮削器按 Emby 习惯用人物 ID 调这里。
				p, perr := h.db.PersonImageByID(r.Context(), id)
				if perr != nil {
					p, perr = h.db.PersonImageByName(r.Context(), id)
				}
				if perr == nil && p != nil {
					h.savePersonImage(w, r, user, p, imageType)
					return
				}
				writeError(w, http.StatusNotFound, "item not found")
				return
			}
		}
	}
	libID := ""
	if it != nil {
		libID = it.LibraryID
	}
	if lib != nil {
		libID = lib.ID
	}
	if col == nil && !h.canAccessLibrary(r.Context(), user, libID) {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}

	absData, err := filepath.Abs(h.cfg.DataDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	if col != nil {
		field, ok := collectionImageField(imageType)
		if !ok {
			writeError(w, http.StatusBadRequest, "unsupported image type")
			return
		}
		oldRel := col.PosterPath
		if field == "backdrop" {
			oldRel = col.BackdropPath
		}
		if err := h.db.SetCollectionImage(r.Context(), col.ID, field, ""); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		removeOldCollectionImage(absData, oldRel, "")
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if lib != nil {
		base := lib.ID + "-custom"
		if imageType == "backdrop" {
			base += "-backdrop"
		} else if imageType != "primary" && imageType != "" {
			writeError(w, http.StatusBadRequest, "unsupported image type")
			return
		}
		for _, ext := range []string{".png", ".jpg", ".jpeg", ".webp", ".gif"} {
			_ = os.Remove(filepath.Join(absData, "library-images", base+ext))
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	var rel string
	switch imageType {
	case "primary", "backdrop":
		oldRel, err := h.db.ReplaceArtwork(r.Context(), it.ID, imageType, "", false)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		// 删除/换图后及时回收旧文件；仍被其它条目或合集引用时保留，
		// 无人引用的 TMDB 图留给图片清理任务统一处理。
		h.removeUnreferencedImage(r.Context(), absData, imageType, oldRel)
	case "logo":
		rel = it.LogoPath
		if rel != "" {
			full := filepath.Join(absData, filepath.FromSlash(rel))
			if strings.HasPrefix(full, absData+string(os.PathSeparator)) {
				_ = os.Remove(full)
			}
		}
		if err := h.db.SetItemImage(r.Context(), it.ID, imageType, ""); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "unsupported image type")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// removeUnreferencedImage 删除 images/ 下已无任何条目/合集引用的旧图（手工上传的
// 自定义图在替换/删除后由这里及时回收；TMDB 图若仍被其它条目引用则保留）。
func (h *Handler) removeUnreferencedImage(ctx context.Context, absData, imageType, rel string) {
	if rel == "" || !strings.HasPrefix(rel, "images/") {
		return
	}
	n, err := h.db.CountArtworkRefs(ctx, imageType, rel)
	if err != nil || n > 0 {
		return
	}
	full := filepath.Join(absData, filepath.FromSlash(rel))
	if strings.HasPrefix(full, absData+string(os.PathSeparator)) {
		_ = os.Remove(full)
	}
}

// collectionImageField 把合集图片类型归一为存储字段：primary 存海报，backdrop/thumb 存背景图。
// 与 serveCollectionImage 口径一致：合集 Thumb 走背景图（没有背景图时再退回海报）。
func collectionImageField(imageType string) (string, bool) {
	switch strings.ToLower(imageType) {
	case "primary", "":
		return "primary", true
	case "backdrop", "thumb":
		return "backdrop", true
	default:
		return "", false
	}
}

// saveCollectionImage 保存客户端（封面生成器）上传的合集自定义封面。
// 图落 data/collection-images，路径写回 collections.poster_path / backdrop_path 并加锁，
// 防止 TMDB 回填/重刮覆盖上传的封面。成功按 Emby 约定返回 204。
func (h *Handler) saveCollectionImage(ctx context.Context, w http.ResponseWriter, absData string, col *store.Collection, imageType, ext string, apng bool, body []byte) {
	field, ok := collectionImageField(imageType)
	if !ok {
		writeError(w, http.StatusBadRequest, "unsupported image type")
		return
	}
	oldRel := col.PosterPath
	if field == "backdrop" {
		oldRel = col.BackdropPath
	}
	// 文件名带纳秒时间戳：路径变、imageTag 跟着变，客户端不会继续用旧缓存；
	// 批量连续上传也不会互相覆盖。
	base := fmt.Sprintf("%s-%s-%d", col.ID, field, time.Now().UnixNano())
	if apng {
		rel, err := writeImageFile(absData, "collection-images", base, ext, body)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "save image failed")
			return
		}
		if err := h.db.SetCollectionImage(ctx, col.ID, field, rel); err != nil {
			writeError(w, http.StatusInternalServerError, "save image failed")
			return
		}
		gifRel := filepath.ToSlash(filepath.Join("collection-images", base+".gif"))
		if h.enqueueAPNGConvert(absData, "collection-images", base, rel, func(apngLen, gifLen int) error {
			h.log.Info("collection cover transcoded", "apng_bytes", apngLen, "gif_bytes", gifLen)
			if err := h.db.SetCollectionImage(ctx, col.ID, field, gifRel); err != nil {
				h.log.Warn("update collection cover path after apng convert failed", "collection", col.ID, "err", err)
				return err
			}
			removeOldCollectionImage(absData, rel, gifRel)
			return nil
		}) {
			removeOldCollectionImage(absData, oldRel, rel)
			h.log.Info("collection image uploaded", "collection", col.Name, "type", field, "bytes", len(body))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		body = transcodeAPNGSync(body, h.log)
		if convertedExt, ok := imageExtFor(body, ""); ok {
			ext = convertedExt
		}
	}
	rel, err := writeImageFile(absData, "collection-images", base, ext, body)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "save image failed")
		return
	}
	if err := h.db.SetCollectionImage(ctx, col.ID, field, rel); err != nil {
		writeError(w, http.StatusInternalServerError, "save image failed")
		return
	}
	removeOldCollectionImage(absData, oldRel, rel)
	h.log.Info("collection image uploaded", "collection", col.Name, "type", field, "bytes", len(body))
	w.WriteHeader(http.StatusNoContent)
}

// removeOldCollectionImage 删除被替换或删除的旧自定义合集封面。
// 只动 collection-images 目录：TMDB 下载到 images/ 的旧图交给清理任务按引用回收。
func removeOldCollectionImage(absData, oldRel, newRel string) {
	if oldRel == "" || oldRel == newRel || !strings.HasPrefix(oldRel, "collection-images/") {
		return
	}
	full := filepath.Join(absData, filepath.FromSlash(oldRel))
	if strings.HasPrefix(full, absData+string(os.PathSeparator)) {
		_ = os.Remove(full)
	}
}

// readUploadedImage 兼容两种写回方式：Emby 原始的二进制 body，
// 以及部分工具用的 multipart/form-data 文件字段。
// uploadPersonImage 处理 /Persons/{name}/Images/Primary 的写回。
func (h *Handler) uploadPersonImage(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	p, err := h.lookupPerson(r.Context(), r.PathValue("name"))
	if err != nil {
		writeError(w, http.StatusNotFound, "person not found")
		return
	}
	h.savePersonImage(w, r, user, p, strings.ToLower(r.PathValue("imageType")))
}

// savePersonImage 把上传的头像写到 data/persons/<id>.jpg 并更新人物记录。
// 只允许管理员：人物是全库共享数据，和 MediaBrowser 的权限模型一致。
func (h *Handler) savePersonImage(w http.ResponseWriter, r *http.Request, user *store.User, p *store.PersonImage, imageType string) {
	if !user.IsAdmin {
		writeError(w, http.StatusForbidden, "Forbidden")
		return
	}
	if imageType != "primary" {
		writeError(w, http.StatusNotFound, "image type not supported")
		return
	}
	body, err := readUploadedImage(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid image body")
		return
	}
	body = normalizeImageBody(body)
	if len(body) == 0 {
		writeError(w, http.StatusBadRequest, "empty image body")
		return
	}
	dir := filepath.Join(h.cfg.DataDir, "persons")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "save image failed")
		return
	}
	dest := filepath.Join(dir, p.ID+".jpg")
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		writeError(w, http.StatusInternalServerError, "save image failed")
		return
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		writeError(w, http.StatusInternalServerError, "save image failed")
		return
	}
	if err := h.db.SetPersonImage(r.Context(), p.ID, "uploaded:"+p.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "save person failed")
		return
	}
	h.log.Info("person image uploaded", "person", p.Name)
	w.WriteHeader(http.StatusNoContent)
}

func readUploadedImage(r *http.Request) ([]byte, error) {
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		if err := r.ParseMultipartForm(maxUploadImage); err != nil {
			return nil, err
		}
		if r.MultipartForm == nil {
			return nil, errors.New("empty form")
		}
		for _, files := range r.MultipartForm.File {
			for _, fh := range files {
				f, err := fh.Open()
				if err != nil {
					continue
				}
				b, rerr := io.ReadAll(io.LimitReader(f, maxUploadImage+1))
				_ = f.Close()
				if rerr != nil {
					return nil, rerr
				}
				if len(b) > 0 {
					return b, nil
				}
			}
		}
		return nil, errors.New("no file in form")
	}
	return io.ReadAll(io.LimitReader(r.Body, maxUploadImage+1))
}

// isAnimatedPNG 判断是否为 APNG（PNG 里带 acTL 动画控制块）。
func isAnimatedPNG(b []byte) bool {
	if len(b) < 8 || b[0] != 0x89 || string(b[1:4]) != "PNG" {
		return false
	}
	n := len(b)
	if n > 1<<20 {
		n = 1 << 20
	}
	return bytes.Contains(b[:n], []byte("acTL"))
}

// apngConvertSlots 限制 APNG→GIF 同时只跑一个 ffmpeg，避免并发上传把 CPU 占满。
var apngConvertSlots = make(chan struct{}, 1)

// apngConvertJob 是后台 APNG→GIF 任务。任务只存路径不存图片字节，
// 连续上传 8 个 28MB APNG 也不会把内存撑爆。
type apngConvertJob struct {
	pngPath string
	absData string
	dir     string
	base    string
	size    int64
	modTime time.Time
	log     *slog.Logger
	onDone  func(apngLen, gifLen int) error
}

var (
	apngConvertQueue = make(chan apngConvertJob, 32)
	apngWorkerOnce   sync.Once
	// convertAPNG 单独提出来方便测试替换（本地测试环境不一定有 ffmpeg）。
	convertAPNG = apngToGIF
)

// enqueueAPNGConvert 把已落盘的 APNG 交给后台 worker。队列满返回 false，
// 调用方走同步转码兜底。
func (h *Handler) enqueueAPNGConvert(absData, dir, base, rel string, onDone func(apngLen, gifLen int) error) bool {
	pngPath := filepath.Join(absData, filepath.FromSlash(rel))
	st, err := os.Stat(pngPath)
	if err != nil {
		return false
	}
	job := apngConvertJob{
		pngPath: pngPath,
		absData: absData,
		dir:     dir,
		base:    base,
		size:    st.Size(),
		modTime: st.ModTime(),
		log:     h.log,
		onDone:  onDone,
	}
	apngWorkerOnce.Do(func() { go apngConvertWorker() })
	select {
	case apngConvertQueue <- job:
		return true
	default:
		return false
	}
}

func apngConvertWorker() {
	for job := range apngConvertQueue {
		// 转换期间如果同路径被新上传替换/删除，旧任务直接作废，
		// 避免把新 APNG 写成旧任务的 GIF 或更新错 DB 路径。
		if !sameAPNGFile(job.pngPath, job.size, job.modTime) {
			continue
		}
		body, err := os.ReadFile(job.pngPath)
		if err != nil {
			if job.log != nil {
				job.log.Warn("apng read failed", "err", err)
			}
			continue
		}
		apngLen := len(body)
		gif, err := convertAPNG(body)
		if err != nil {
			if job.log != nil {
				job.log.Warn("apng to gif failed; keep apng", "err", err)
			}
			continue
		}
		if !sameAPNGFile(job.pngPath, job.size, job.modTime) {
			continue
		}
		if _, err := writeImageFile(job.absData, job.dir, job.base, ".gif", gif); err != nil {
			if job.log != nil {
				job.log.Warn("apng save gif failed; keep apng", "err", err)
			}
			continue
		}
		if job.onDone != nil {
			if err := job.onDone(apngLen, len(gif)); err != nil && job.log != nil {
				job.log.Warn("apng post-convert callback failed", "err", err)
			}
		}
	}
}

func sameAPNGFile(path string, size int64, modTime time.Time) bool {
	st, err := os.Stat(path)
	return err == nil && st.Size() == size && st.ModTime().Equal(modTime)
}

func transcodeAPNGSync(body []byte, log *slog.Logger) []byte {
	apngLen := len(body)
	gif, err := convertAPNG(body)
	if err != nil {
		log.Warn("apng to gif failed; keep apng", "err", err)
		return body
	}
	log.Info("animated cover transcoded", "apng_bytes", apngLen, "gif_bytes", len(gif))
	return gif
}

// apngToGIF 用容器里的 ffmpeg 把 APNG 转成 GIF。
// 12fps / 128 色 / bayer 抖动：实测 28MB APNG -> 1.9MB GIF，10 秒左右。
func apngToGIF(body []byte) ([]byte, error) {
	select {
	case apngConvertSlots <- struct{}{}:
		defer func() { <-apngConvertSlots }()
	case <-time.After(30 * time.Second):
		return nil, errors.New("apng conversion busy")
	}
	dir, err := os.MkdirTemp("", "apng-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	in := filepath.Join(dir, "in.png")
	out := filepath.Join(dir, "out.gif")
	if err := os.WriteFile(in, body, 0o644); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "apng", "-i", in,
		"-vf", "fps=12,split[a][b];[a]palettegen=max_colors=128[p];[b][p]paletteuse=dither=bayer:bayer_scale=3",
		"-loop", "0", out,
	)
	if b, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(string(b)))
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("empty gif")
	}
	return data, nil
}

// normalizeImageBody 兼容工具把图片 base64 后上传的情况：
// 常见形态是裸 base64、data URL（data:image/png;base64,xxx），
// 也有包在 JSON 字段里的。能解出真实图片头才替换，否则原样返回。
func normalizeImageBody(b []byte) []byte {
	if looksLikeImage(b) {
		return b
	}
	s := strings.TrimSpace(string(b))

	// JSON 包装：{"image": "<base64>", ...}
	if strings.HasPrefix(s, "{") {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err == nil {
			for _, v := range m {
				if str, ok := v.(string); ok {
					if d := decodeImageBase64(str); d != nil {
						return d
					}
				}
			}
		}
	}
	if d := decodeImageBase64(s); d != nil {
		return d
	}
	return b
}

func decodeImageBase64(s string) []byte {
	if i := strings.Index(s, "base64,"); i >= 0 {
		s = s[i+len("base64,"):]
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\n', '\r', ' ', '\t':
		default:
			sb.WriteRune(r)
		}
	}
	s = sb.String()
	if s == "" {
		return nil
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	} {
		if d, err := enc.DecodeString(s); err == nil && looksLikeImage(d) {
			return d
		}
	}
	return nil
}

func looksLikeImage(b []byte) bool {
	if len(b) < 12 {
		return false
	}
	switch {
	case b[0] == 0x89 && b[1] == 'P' && b[2] == 'N' && b[3] == 'G':
		return true
	case b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return true
	case string(b[:3]) == "GIF":
		return true
	case string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return true
	}
	return false
}

// imageExtFor 以文件头为准判断格式，Content-Type 只在识别不出来时兜底。
func imageExtFor(body []byte, declared string) (string, bool) {
	switch http.DetectContentType(body) {
	case "image/png":
		return ".png", true
	case "image/jpeg":
		return ".jpg", true
	case "image/gif":
		return ".gif", true
	case "image/webp":
		return ".webp", true
	}
	if len(body) > 12 && string(body[0:4]) == "RIFF" && string(body[8:12]) == "WEBP" {
		return ".webp", true
	}
	ct := strings.ToLower(declared)
	switch {
	case strings.Contains(ct, "png"):
		return ".png", true
	case strings.Contains(ct, "jpeg"), strings.Contains(ct, "jpg"):
		return ".jpg", true
	case strings.Contains(ct, "webp"):
		return ".webp", true
	case strings.Contains(ct, "gif"):
		return ".gif", true
	}
	return "", false
}

// writeImageFile 原子写入 data/<dir>/<base><ext>，并清掉同 base 的其他扩展名，
// 避免换格式后旧文件残留。返回相对 data 目录的路径。
func writeImageFile(absData, dir, base, ext string, body []byte) (string, error) {
	fullDir := filepath.Join(absData, dir)
	if err := os.MkdirAll(fullDir, 0o755); err != nil {
		return "", err
	}
	rel := filepath.ToSlash(filepath.Join(dir, base+ext))
	full := filepath.Join(absData, filepath.FromSlash(rel))
	if !strings.HasPrefix(full, absData+string(os.PathSeparator)) {
		return "", os.ErrPermission
	}

	tmp, err := os.CreateTemp(fullDir, ".up-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := os.Rename(tmpName, full); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	for _, e := range []string{".png", ".jpg", ".jpeg", ".webp", ".gif"} {
		if e != ext {
			_ = os.Remove(filepath.Join(fullDir, base+e))
		}
	}
	return rel, nil
}
