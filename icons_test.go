package main

import (
	"encoding/binary"
	"image"
	"testing"

	"golang.org/x/image/draw"
)

// mkDIB 把一张 RGBA 图编码成 ClIcons.bin 里的一条记录（40 字节 BITMAPINFOHEADER
// + 32bpp BGRA 颜色面 + 40 字节掩码头 + 1bpp AND 掩码）。
//
// 返回值前面补 4 字节（相当于 bin 里的记录长度字段），记录头偏移因此是 4，
// 不是 0——IconLayer 用 0 表示「没有这条记录」，测试里不能拿 0 当偏移。
//
// 颜色面按 DIB 约定自下而上存放；掩码全 0（不透明），alpha 全 255，
// 这样 decodeIconAt 会走 alpha 路径。
func mkDIB(img *image.RGBA) []byte {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	maskRow := ((w + 31) / 32) * 4
	buf := make([]byte, 0, 4+40+w*h*4+40+maskRow*h)
	buf = append(buf, 0, 0, 0, 0) // 记录长度字段占位，让头部偏移=4
	head := make([]byte, 40)
	binary.LittleEndian.PutUint32(head[0:], 40)
	binary.LittleEndian.PutUint32(head[4:], uint32(w))
	binary.LittleEndian.PutUint32(head[8:], uint32(2*h)) // 2×行数：颜色面 + 掩码面
	binary.LittleEndian.PutUint16(head[12:], 1)
	binary.LittleEndian.PutUint16(head[14:], 32)
	binary.LittleEndian.PutUint32(head[20:], uint32(w*h*4))
	buf = append(buf, head...)
	for row := h - 1; row >= 0; row-- { // 自下而上
		for x := 0; x < w; x++ {
			c := img.RGBAAt(img.Rect.Min.X+x, img.Rect.Min.Y+row)
			buf = append(buf, c.B, c.G, c.R, c.A)
		}
	}
	maskHead := make([]byte, 40)
	binary.LittleEndian.PutUint32(maskHead[0:], 40)
	binary.LittleEndian.PutUint32(maskHead[4:], uint32(w))
	binary.LittleEndian.PutUint32(maskHead[8:], uint32(h))
	binary.LittleEndian.PutUint16(maskHead[12:], 1)
	binary.LittleEndian.PutUint16(maskHead[14:], 1)
	buf = append(buf, maskHead...)
	buf = append(buf, make([]byte, maskRow*h)...) // 掩码全 0
	return buf
}

// solidIcon 造一张 w×h 的全不透明纯色图。
func solidIcon(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(image.White), image.Point{}, draw.Src)
	return img
}

// opaqueBBox 返回非透明像素的包围盒（找不到时返回空矩形）。
func opaqueBBox(img *image.RGBA, minA uint8) image.Rectangle {
	bb := image.Rectangle{}
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			if img.Pix[y*img.Stride+x*4+3] >= minA {
				bb = bb.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return bb
}

func diffF(a, b float64) float64 {
	if a > b {
		return a - b
	}
	return b - a
}

func TestFitIcon(t *testing.T) {
	cases := []struct {
		name               string
		sw, sh, maxW, maxH int
		up                 bool
		w, h               int
	}{
		// CLaunch 4.25 最常见的两种源：256 方图缩进 35×53 的菜单格子
		// → 35×35（不再被拉成 35×53 的竖条）。
		{"256方图进菜单格", 256, 256, 35, 53, false, 35, 35},
		{"32方图小于格子不放大", 32, 32, 35, 53, false, 32, 32},
		{"56方图进菜单格", 56, 56, 35, 53, false, 35, 35},
		// 非方图（实测 bin 里存在 135×132、32×31）
		{"135x132保持比例", 135, 132, 35, 53, false, 35, 34},
		{"32x31保持比例", 32, 31, 35, 53, false, 32, 31},
		// 按钮套：允许放大，方图铺满 cell
		{"方图铺满cell", 56, 56, 56, 56, true, 56, 56},
		{"小方图放大到cell", 32, 32, 56, 56, true, 56, 56},
		{"非方图铺满cell保持比例", 135, 132, 56, 56, true, 56, 55},
		// 退化输入
		{"零尺寸", 0, 0, 35, 53, false, 0, 0},
		{"上限为0时取源尺寸", 64, 64, 0, 0, true, 64, 64},
	}
	for _, c := range cases {
		w, h := fitIcon(c.sw, c.sh, c.maxW, c.maxH, c.up)
		if w != c.w || h != c.h {
			t.Errorf("%s: fitIcon(%d,%d,%d,%d,%v)=%d×%d，期望 %d×%d",
				c.name, c.sw, c.sh, c.maxW, c.maxH, c.up, w, h, c.w, c.h)
		}
		if c.sw > 0 && c.sh > 0 && w > 0 && h > 0 {
			aw, ah := float64(w)/float64(h), float64(c.sw)/float64(c.sh)
			if diffF(aw, ah) > 0.05*ah {
				t.Errorf("%s: 宽高比被破坏 %d×%d（源 %d×%d）", c.name, w, h, c.sw, c.sh)
			}
		}
	}
}

// TestRenderMenuKeepsAspect 是「上下拉抻」的回归测试：
//
// CLaunch 4.25 起菜单套记录是源尺寸（常为 256×256 方图），格子却是
// cell × (cell+2×padY) 这种竖长矩形；旧实现把宽 clip 到 cell、高 clip 到
// 行高，方图就被拉成竖条。这里断言：方图源画出来的可见区域仍是正方形。
func TestRenderMenuKeepsAspect(t *testing.T) {
	const cell, cellH = 35, 53
	data := mkDIB(solidIcon(256, 256))
	got := renderLayer(data, IconLayer{Main: 4, NoScale: true}, cell, cellH, 168)
	if got == nil {
		t.Fatal("renderLayer 返回 nil")
	}
	if got.Bounds().Dx() != cell || got.Bounds().Dy() != cellH {
		t.Fatalf("画布应为 %d×%d，实际 %d×%d", cell, cellH, got.Bounds().Dx(), got.Bounds().Dy())
	}
	bb := opaqueBBox(got, 128)
	if bb.Empty() {
		t.Fatal("解码结果全透明")
	}
	if bb.Dx() != bb.Dy() {
		t.Errorf("方图源被拉伸：可见区域 %d×%d（应宽高相等）", bb.Dx(), bb.Dy())
	}
	if bb.Dx() != cell {
		t.Errorf("长边应贴到 cell=%d，实际 %d", cell, bb.Dx())
	}
	if bb.Min.Y != (cellH-cell)/2 {
		t.Errorf("应垂直居中：top=%d，期望 %d", bb.Min.Y, (cellH-cell)/2)
	}
}

// TestRenderSmallSourceNotUpscaled 断言源图比格子小时菜单套保持原尺寸
// （不放大）：CLaunch ≤4.21 的 28×28、4.25 常见的 32×32 都属此类。
func TestRenderSmallSourceNotUpscaled(t *testing.T) {
	const cell, cellH = 35, 53
	data := mkDIB(solidIcon(32, 32))
	got := renderLayer(data, IconLayer{Main: 4, NoScale: true}, cell, cellH, 168)
	if got == nil {
		t.Fatal("renderLayer 返回 nil")
	}
	bb := opaqueBBox(got, 128)
	if bb.Dx() != 32 || bb.Dy() != 32 {
		t.Errorf("应为 32×32 原尺寸，实际 %d×%d", bb.Dx(), bb.Dy())
	}
}

// TestRenderButtonFillsCell 断言按钮套仍等比铺满 cell（56×56）。
func TestRenderButtonFillsCell(t *testing.T) {
	const cell, cellH = 56, 74
	for _, srcSize := range []int{56, 32, 256} {
		data := mkDIB(solidIcon(srcSize, srcSize))
		got := renderLayer(data, IconLayer{Main: 4}, cell, cellH, 168)
		if got == nil {
			t.Fatal("renderLayer 返回 nil")
		}
		bb := opaqueBBox(got, 128)
		if bb.Dx() != cell || bb.Dy() != cell {
			t.Errorf("源 %d：按钮套应铺满 %d×%d，实际 %d×%d", srcSize, cell, cell, bb.Dx(), bb.Dy())
		}
		if bb.Min.Y != (cellH-cell)/2 {
			t.Errorf("源 %d：应垂直居中 top=%d，期望 %d", srcSize, bb.Min.Y, (cellH-cell)/2)
		}
	}
}

// TestRenderNonSquareSource 断言非方图源（4.25 实测 135×132）等比内缩、不拉伸。
func TestRenderNonSquareSource(t *testing.T) {
	const cell, cellH = 35, 53
	data := mkDIB(solidIcon(135, 132))
	got := renderLayer(data, IconLayer{Main: 4, NoScale: true}, cell, cellH, 168)
	if got == nil {
		t.Fatal("renderLayer 返回 nil")
	}
	bb := opaqueBBox(got, 128)
	if bb.Dx() != 35 || bb.Dy() != 34 {
		t.Errorf("135×132 源应内缩为 35×34，实际 %d×%d", bb.Dx(), bb.Dy())
	}
}
