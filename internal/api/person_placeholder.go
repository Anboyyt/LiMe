package api

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"sync"
)

// 无头像的演职人员（尤其是导演）返回统一的人形剪影，避免客户端渲染成
// 灰块。导演头像在 TMDB / mdc-ngi 都没有来源，只能给占位图。
var (
	personPlaceholderOnce sync.Once
	personPlaceholderJPEG []byte
)

func personPlaceholder() []byte {
	personPlaceholderOnce.Do(func() {
		const w, h = 300, 450
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		bg := color.RGBA{0x33, 0x33, 0x37, 0xff}
		fg := color.RGBA{0x5c, 0x5c, 0x64, 0xff}

		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				img.Set(x, y, bg)
			}
		}
		// 头
		cx, cy, r := w/2, h*38/100, w/6
		for y := cy - r; y <= cy+r; y++ {
			for x := cx - r; x <= cx+r; x++ {
				if (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r {
					img.Set(x, y, fg)
				}
			}
		}
		// 肩
		top := h * 55 / 100
		for y := top; y < h*88/100; y++ {
			half := w/3 + (y-top)*w/14
			for x := cx - half; x <= cx+half; x++ {
				if x >= 0 && x < w {
					img.Set(x, y, fg)
				}
			}
		}

		var buf bytes.Buffer
		_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85})
		personPlaceholderJPEG = buf.Bytes()
	})
	return personPlaceholderJPEG
}
