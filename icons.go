package main

import (
	"encoding/binary"
	"errors"
	"image"
	"math"
	"os"
	"runtime"
	"sync"
	"unsafe"

	"claunch-search/libs/win"
	"golang.org/x/image/draw"
)

// errIconShort 表示图标数据不完整。
var errIconShort = errors.New("icon data too short")

// errIconEmpty 表示空占位记录（alpha 全 0 且掩码全 0，颜色面没写过）：
// CLaunch 未给该按钮缓存这套图标，应回退用另一套。
var errIconEmpty = errors.New("icon record is empty placeholder")

// IconEntry 是一个按钮在 ClIcons.bin 中占用的记录组（偏移；未用者为 0）。
//
// CLaunch 为每个按钮缓存两套图标，并可为每套单独叠加一个覆盖图标：
//   - 未启用覆盖图标：占 2 条 [主图标][小图标]
//   - 启用覆盖图标  ：占 4 条 [主图标][叠加图大][小图标][叠加图小]
//
// 主图标=按钮套（大），小图标=菜单套（列表用）。
// bin 自身不含任何类型标记，必须结合 ini（见 Button.HasOverlay）才能区分。
//
// ★两套记录的「尺寸语义」在 CLaunch 4.25 变过（详见 _re/CLaunch425_图标缓存变更.md）：
//   - ≤4.21：固定 [显示尺寸 56][小图标 28]，两套都是方图且都小于等于 cell；
//   - 4.25+：第二条改用「按内部取图尺寸去来源里挑」——反汇编确认走
//     CreateIconFromResourceEx(cxDesired=尺寸)，它只选**最接近的图标资源、不重采样**，
//     所以记录的最终尺寸 = 来源里最接近请求尺寸的那张的实际尺寸：16/24/28/32/36/40/
//     48/50/56/64/96/128/256 都可能，还可能是 135×132、32×31 这种非方图，且可远大于 cell。
//
// 因此下游渲染**必须按记录头的实际宽高做等比缩放**，不能假定「方图」「小于等于 cell」
// 或「固定 28」。
type IconEntry struct {
	Main     int // 按钮套主图标（大）
	OvlBig   int // 按钮套叠加图，0=无
	Small    int // 菜单套小图标
	OvlSmall int // 菜单套叠加图，0=无
}

// ParseIconTable 按「容器 → 按钮 → 2 或 4 条记录」的顺序扫描 ClIcons.bin，
// 返回按槽位（按钮在 ini 中的出现顺序）排列的记录组。
//
// 为什么必须顺序遍历而不能按尺寸分组：同一尺寸的主图标与小图标在 bin 里无法区分，
// 且覆盖图标会打乱节奏；按尺寸分组在有覆盖图标时必然错位。
//
// bin 结构与 ini 容器的对应关系：区块数 = ini 非空容器数（Page###/SubMenu###），
// 空容器不占区块。区块 1 的记录数在文件头，其余区块各有 8 字节块头 [blockSize][count]。
func ParseIconTable(data []byte, buttons []*Button) ([]IconEntry, error) {
	if len(data) < 24 {
		return nil, errIconShort
	}
	entries := make([]IconEntry, 0, len(buttons))
	pos := 20
	remaining := int(binary.LittleEndian.Uint32(data[16:20])) // 区块1 记录数

	for bi := 0; bi < len(buttons); bi++ {
		if remaining <= 0 {
			// 当前区块已消费完，越过 8 字节块头进入下一区块
			if pos+8 > len(data) {
				return entries, errIconShort
			}
			remaining = int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
			pos += 8
			if remaining <= 0 {
				return entries, errIconShort
			}
		}
		n := 2
		if buttons[bi].HasOverlay() {
			n = 4
		}
		if n > remaining {
			// 按钮数与该区块记录数对不上：ini 与 bin 不同步，停止解析
			return entries, errIconShort
		}
		offs := make([]int, 0, 4)
		for k := 0; k < n; k++ {
			if pos+4 > len(data) {
				return entries, errIconShort
			}
			size := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
			if size < 44 || pos+4+size > len(data) {
				return entries, errIconShort
			}
			offs = append(offs, pos+4)
			pos += 4 + size
		}
		e := IconEntry{Main: offs[0], Small: offs[1]}
		if n == 4 {
			e.OvlBig = offs[1]
			e.Small = offs[2]
			e.OvlSmall = offs[3]
		}
		entries = append(entries, e)
		remaining -= n
	}
	return entries, nil
}

// scaleDPI 按 dpi/96 缩放，向零截断（与 CLaunch 的 magic 除法一致）。
// dpi<=96 时不缩放。Go 的整数除法本身就向零截断，直接写即可（Python 的 // 是 floor，不适用）。
func scaleDPI(v, dpi int) int {
	if dpi <= 96 {
		return v
	}
	return v * dpi / 96
}

// overlayRect 计算覆盖图标在画布内的目标矩形（相对画布左上角）。
//
// 公式与 CLaunch 一致（见 _re/CLaunch_图标渲染规格_语言无关.md）：
//
//	s = trunc(Size × dpi / 96)
//	基准 = 主图标左上角 (iconX, iconY)：按钮套主图铺满 cell 时即 (0,0)；
//	      菜单套主图原样居中时是画布内的居中偏移。
//	BasePos 2/4 → x += cell - s
//	BasePos 3/4 → y += cell - s
//	再各加 trunc(Offset × dpi / 96)
func overlayRect(cell, dpi int, ov OverlayParams, iconX, iconY int) (x, y, s int) {
	s = scaleDPI(ov.Size, dpi)
	x, y = iconX, iconY
	if ov.BasePos == 2 || ov.BasePos == 4 {
		x += cell - s
	}
	if ov.BasePos == 3 || ov.BasePos == 4 {
		y += cell - s
	}
	x += scaleDPI(ov.OffsetX, dpi)
	y += scaleDPI(ov.OffsetY, dpi)
	return x, y, s
}

// IconLayer 是单个槽位要渲染的图标素材：主图 + 可选覆盖图及其定位参数。
type IconLayer struct {
	Main    int           // 主图标偏移
	Alt     int           // 备用图标偏移（另一套）：主记录是空占位时回退用
	Overlay int           // 覆盖图偏移，0 = 无
	Params  OverlayParams // 覆盖图定位参数
	NoScale bool          // 只缩不放（源图小于 cell 时按原尺寸绘制）：菜单套用
}

// SelectLayers 按图标来源套别，从记录组里挑出每槽位要用的主图与覆盖图。
// menu=true 取菜单套（Overlay2 参数），false 取按钮套（Overlay1 参数）。
//
// 菜单套 NoScale：源图只缩不放——比 cell 大（4.25 起常见：源尺寸可达 256）
// 就等比缩进 cell，比 cell 小（如 32）就原尺寸居中，避免放大变糊；
// 按钮套等比铺满 cell。overlay 定位基准随主图位置，两套参数互相独立。
func SelectLayers(entries []IconEntry, buttons []*Button, menu bool) []IconLayer {
	n := len(entries)
	if len(buttons) < n {
		n = len(buttons)
	}
	layers := make([]IconLayer, n)
	for i := 0; i < n; i++ {
		e, b := entries[i], buttons[i]
		if menu {
			layers[i] = IconLayer{Main: e.Small, Alt: e.Main, Overlay: e.OvlSmall, Params: b.Overlay2(), NoScale: true}
		} else {
			layers[i] = IconLayer{Main: e.Main, Alt: e.Small, Overlay: e.OvlBig, Params: b.Overlay1()}
		}
	}
	return layers
}

// entrySizes 统计两套图标的实际缓存尺寸（取众数），供设置页显示选项文本。
// 返回 (按钮套尺寸, 菜单套尺寸)；任一套缺失则为 0。
func entrySizes(data []byte, entries []IconEntry) (int, int) {
	bigN := map[int]int{}
	smallN := map[int]int{}
	for _, e := range entries {
		if e.Main != 0 {
			if w, _, ok := dibSize(data, e.Main); ok {
				bigN[w]++
			}
		}
		if e.Small != 0 {
			if w, _, ok := dibSize(data, e.Small); ok {
				smallN[w]++
			}
		}
	}
	return modeOf(bigN), modeOf(smallN)
}

// iconSourceSizes 返回设置页「图标来源」选项用的两套缓存尺寸 [菜单套, 按钮套]，
// 与 sd.sizes 的下标约定一致（0=菜单 / 1=按钮，对应 Config.IconSource 取值）。
func iconSourceSizes(data []byte, entries []IconEntry) []int {
	big, small := entrySizes(data, entries)
	return []int{small, big}
}

// dibSize 读一条记录的宽高（只解头，不读像素）。
func dibSize(data []byte, off int) (w, h int, ok bool) {
	if off+40 > len(data) {
		return 0, 0, false
	}
	w = int(int32(binary.LittleEndian.Uint32(data[off+4 : off+8])))
	bh := int(int32(binary.LittleEndian.Uint32(data[off+8 : off+12])))
	if w <= 0 || w > 512 || bh <= 0 {
		return 0, 0, false
	}
	return w, bh / 2, true
}

// modeOf 返回计数最多的键，空表返回 0。
func modeOf(m map[int]int) int {
	best, bestN := 0, 0
	for k, n := range m {
		if n > bestN {
			best, bestN = k, n
		}
	}
	return best
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// LoadIconData 读取 ClIcons.bin 全部内容。
func LoadIconData(binPath string) ([]byte, error) {
	return os.ReadFile(binPath)
}

// decodeIconAt 把 data 中 off 处的图标解码为 *image.RGBA（正立、RGBA 顺序）。
//
// CLaunch 的 DIB 是标准 BITMAPINFOHEADER：32bpp BGRA，biHeight 为**实际行数的 2 倍**
// （前半是颜色面，后半是 1bpp AND 掩码面）。因此：
//   - 实际高 h = biHeight / 2，不能假定正方形（旧实现假定 h==w，遇非正方形会越界）；
//   - 掩码面每行 maskRow = ((w+31)/32)*4 字节；
//   - 颜色面自下而上存储，需翻转行序。
//
// AND 掩码语义：**bit = 1 表示透明**。仅在像素 alpha 缺失（==0）时用于补全：
// 掩码位为 0 说明该像素不透明，补 alpha=255；为 1 则保持透明。
// 旧实现完全忽略掩码，导致 alpha 全 0 的图标解码后完全透明（看起来是空白）。
func decodeIconAt(data []byte, off int) (*image.RGBA, error) {
	if off+40 > len(data) {
		return nil, errIconShort
	}
	w := int(int32(binary.LittleEndian.Uint32(data[off+4 : off+8])))
	bh := int(int32(binary.LittleEndian.Uint32(data[off+8 : off+12])))
	if w <= 0 || w > 512 {
		return nil, errIconShort
	}
	h := bh / 2
	if h <= 0 || h > 512 {
		return nil, errIconShort
	}
	maskRow := ((w + 31) / 32) * 4
	pxStart := off + 40
	pxLen := w * h * 4
	maskStart := pxStart + pxLen
	if maskStart+maskRow*h > len(data) {
		return nil, errIconShort
	}

	// ---------------------------------------------------------------------
	// 透明信息判定 = Windows DrawIconEx 的官方双路径（MSDN）：
	//
	//   ClIcons.bin 的每条记录就是标准 ICO 内嵌 DIB（32bpp XOR 颜色面 +
	//   1bpp AND 掩码面），CLaunch 拿它当 HICON 绘制。绘制规则如下：
	//
	//   ① 颜色面含非零 alpha → 32bpp alpha 图标，用 AC_SRC_OVER 混合，
	//      忽略掩码。alpha 是无损保留的渐变（泰拉瑞亚背景半透明、NanaZip
	//      圆角、结束PS 红X 边缘都属此类；无人深空/多多码表编辑器 small
	//      alpha 全 255 → 也走此路径，显示为不透明）
	//   ② alpha 全 0       → 传统图标，掩码路径（SRCAND/SRCINVERT）：
	//      bit=1 透明、bit=0 不透明显示颜色面。结束PS/Excel 等老式源图标。
	//      掩码也全 0 → 全不透明（但若颜色面也是空占位则上层回退另一套）。
	//
	// 之前按「掩码数量 vs alpha 数量」猜形态的方向是错的：官方语义里
	// 掩码是否生效只看「alpha 是否为全 0」这一个条件。
	// ---------------------------------------------------------------------
	maskTransparent := 0
	for r := 0; r < h; r++ {
		mb := maskStart + r*maskRow
		for x := 0; x < w; x++ {
			if (data[mb+(x>>3)]>>(7-(x&7)))&1 == 1 {
				maskTransparent++
			}
		}
	}
	alphaZero := 0
	for i := 3; i < pxLen; i += 4 {
		if data[pxStart+i] == 0 {
			alphaZero++
		}
	}

	total := w * h
	if maskTransparent == 0 && alphaZero == total {
		// 颜色面从未写过（alpha 与掩码全空）：空占位记录，上层回退另一套
		return nil, errIconEmpty
	}
	useAlpha := alphaZero < total && total > 0 // 存在非零 alpha → alpha 路径

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	stride := img.Stride
	for y := 0; y < h; y++ {
		srcRow := h - 1 - y // DIB 自下而上：内存第 0 行是图像底行
		srcBase := pxStart + srcRow*w*4
		maskBase := maskStart + srcRow*maskRow
		dstRow := y * stride
		for x := 0; x < w; x++ {
			i := srcBase + x*4
			b := data[i]
			g := data[i+1]
			r := data[i+2]
			a := data[i+3]
			switch {
			case useAlpha:
				// alpha 路径（AC_SRC_OVER）：alpha 原样保留（上层写入 DIB 时
				// 会做预乘），alpha==0 的像素 RGB 是垃圾，置 0。
				if a == 0 {
					b, g, r = 0, 0, 0
				}
			default:
				// 掩码路径（SRCAND/SRCINVERT）：bit=1 透明，bit=0 不透明，
				// 显示颜色面；颜色面 alpha 通道是垃圾（全 0），忽略。
				mbit := (data[maskBase+(x>>3)]>>(7-(x&7))) & 1
				if mbit == 1 {
					a = 0
					b, g, r = 0, 0, 0
				} else {
					a = 255
				}
			}
			d := dstRow + x*4
			img.Pix[d] = r
			img.Pix[d+1] = g
			img.Pix[d+2] = b
			img.Pix[d+3] = a
		}
	}
	return img, nil
}

// renderIcon 把源图标缩放到 size×size，并放进 size×cellH 的透明画布中垂直居中。
//
// cellH 比 size 大出来的部分就是「行内留白」——ImageList 的单元格高度决定
// TableView 行高，所以这里加高画布 = 加大行距，同时图标不会顶到行边界被裁切。
// 缩放用 CatmullRom（比双线性锐利）。
func renderIcon(src *image.RGBA, size, cellH int) *image.RGBA {
	if src == nil {
		return nil
	}
	if size <= 0 {
		size = src.Bounds().Dx()
	}
	if cellH < size {
		cellH = size
	}
	sw := src.Bounds().Dx()
	if sw == size && cellH == size {
		return src // 尺寸完全一致且无留白，直接复用，省一次分配+缩放
	}
	dst := image.NewRGBA(image.Rect(0, 0, size, cellH))
	top := (cellH - size) / 2
	area := image.Rect(0, top, size, top+size)
	if sw == size {
		draw.Draw(dst, area, src, src.Bounds().Min, draw.Src)
	} else {
		draw.CatmullRom.Scale(dst, area, src, src.Bounds(), draw.Src, nil)
	}
	return dst
}

// renderLayer 解码一个槽位的图标（主记录缺失/空占位时回退备用记录），
// 按 CLaunch 规则排版主图与覆盖图到 cell×cellH 画布。
func renderLayer(data []byte, l IconLayer, size, cellH, dpi int) *image.RGBA {
	if l.Main != 0 {
		if main, err := decodeIconAt(data, l.Main); err == nil {
			return renderLayerDone(data, l, main, size, cellH, dpi)
		}
	}
	if l.Alt != 0 {
		if main, err := decodeIconAt(data, l.Alt); err == nil {
			return renderLayerDone(data, l, main, size, cellH, dpi)
		}
	}
	return nil
}

// fitIcon 计算把 sw×sh 的源图标**等比**缩放后的目标尺寸（w,h），并保证：
//   - w/h 与 sw/sh 同比例（最多差 1 像素的取整误差）——绝不出现宽、高各自
//     独立裁剪导致的畸形拉伸；
//   - 长边贴合 maxW/maxH 中先到顶的那个，短边留白（contain 语义）；
//   - upscale=false 时只缩不放（源图本来就比目标小时保持原尺寸）。
//
// 这是 CLaunch 4.25 适配的关键：4.25 起第二条记录是「源尺寸」，
// 可能远大于 cell（如 256×256），也可能是 135×132 这样的非方图。
func fitIcon(sw, sh, maxW, maxH int, upscale bool) (w, h int) {
	if sw <= 0 || sh <= 0 {
		return 0, 0
	}
	if maxW <= 0 {
		maxW = sw
	}
	if maxH <= 0 {
		maxH = sh
	}
	s := math.Min(float64(maxW)/float64(sw), float64(maxH)/float64(sh))
	if !upscale && s > 1 {
		s = 1
	}
	w = int(math.Round(float64(sw) * s))
	h = int(math.Round(float64(sh) * s))
	// 取整可能因 +0.5 进位越过上限，这里夹回来（下游按此尺寸建目标矩形，
	// 越过画布会被 draw 裁掉一条边）。
	if w > maxW {
		w = maxW
	}
	if h > maxH {
		h = maxH
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return w, h
}

// renderLayerDone 把主图放入 cell×cellH 画布（按钮套铺满 / 菜单套等比内缩），
// 再以主图左上角为基准叠加覆盖图标（定位公式见 overlayRect）。
func renderLayerDone(data []byte, l IconLayer, main *image.RGBA, size, cellH, dpi int) *image.RGBA {
	if dpi <= 0 {
		dpi = 96
	}
	// 主图在最终画布内的目标矩形：一律等比（见 fitIcon），水平、垂直居中。
	//
	// 注意不要退回「宽 clip 到 size、高 clip 到 cellH」的写法：CLaunch ≤4.21
	// 的两套记录都是方图且不超过 cell，那种写法当时无害；4.25 起源尺寸可达
	// 256×256，宽高各自 clamp 会把方图拉成 size×cellH 的竖条（图标上下拉抻）。
	//
	// 与 CLaunch 对齐：反汇编确认它绘制图标时用的是**方框**——GDI 路径
	// DrawIconEx(..., cx=ebp, cy=ebp, ...)、GDI+ 路径 GdipDrawImageRectI(..., w=ebp, h=ebp)，
	// 宽高都等于同一个图标尺寸（不是「宽=cell、高=行高」）。行高只影响行的留白。
	srcW, srcH := main.Bounds().Dx(), main.Bounds().Dy()
	var mw, mh int
	if l.NoScale {
		// 菜单套：只缩不放，等比缩进 cell×cellH。
		mw, mh = fitIcon(srcW, srcH, size, cellH, false)
	} else {
		// 按钮套：等比铺满 cell（源图比 cell 小才放大）。
		mw, mh = fitIcon(srcW, srcH, size, size, true)
		if mh > cellH {
			// 行高被配得比 cell 还小：再按行高收一次，避免画到画布外被裁。
			mw, mh = fitIcon(srcW, srcH, size, cellH, true)
		}
	}
	mx, my := (size-mw)/2, (cellH-mh)/2

	dst := image.NewRGBA(image.Rect(0, 0, size, cellH))
	target := image.Rect(mx, my, mx+mw, my+mh)
	if mw == srcW && mh == srcH {
		draw.Draw(dst, target, main, main.Bounds().Min, draw.Src)
	} else {
		draw.CatmullRom.Scale(dst, target, main, main.Bounds(), draw.Src, nil)
	}

	// 覆盖图：以主图左上角 (mx,my) 为基准定位；公式里的 cell 是主图标
	// 绘制尺寸（按钮套=cell 铺满，菜单套=等比内缩后的边长），不是画布格子
	// 尺寸——用格子尺寸会让「右下」偏得更右下（红X贴到格子角而非主图角）。
	if l.Overlay != 0 {
		if ovl, err := decodeIconAt(data, l.Overlay); err == nil {
			iconW := mw
			if iconW <= 0 {
				iconW = size
			}
			ov := l.Params
			if l.NoScale && size > 0 {
				// 菜单套主图可能内缩到远小于格子（源 32 而格子 35，或源 256
				// 缩到 35）：红X按 Size×dpi/96 会占主图过大比例，先按
				// 主图/格子 等比缩小 Size，再走 scaleDPI，与主图协调。
				ov.Size = (ov.Size*mw + size/2) / size
			}
			x, y, s := overlayRect(iconW, dpi, ov, mx, my)
			r := image.Rect(x, y, x+s, y+s).Intersect(dst.Bounds())
			if !r.Empty() {
				draw.CatmullRom.Scale(dst, r, ovl, ovl.Bounds(), draw.Over, nil)
			}
		}
	}
	return dst
}

// buildIconImages 并行解码 + 合成 + 缩放全部图标。
//
// 单线程逐个 CatmullRom 缩放近 300 个图标是启动耗时的大头（数百毫秒），
// 这里按 CPU 核数分片并行处理。纯 CPU 运算、各自写独立下标，无需加锁。
// 返回切片长度为 count，下标与按钮槽位一一对应；越界或解码失败处为 nil。
func buildIconImages(data []byte, layers []IconLayer, count, size, cellH, dpi int) []*image.RGBA {
	out := make([]*image.RGBA, count)
	n := len(layers)
	if n > count {
		n = count
	}
	if n == 0 {
		return out
	}
	workers := runtime.NumCPU()
	if workers > n {
		workers = n
	}
	if workers < 1 {
		workers = 1
	}
	var wg sync.WaitGroup
	chunk := (n + workers - 1) / workers
	for w := 0; w < workers; w++ {
		start := w * chunk
		end := start + chunk
		if start >= n {
			break
		}
		if end > n {
			end = n
		}
		wg.Add(1)
		go func(lo, hi int) {
			defer wg.Done()
			for i := lo; i < hi; i++ {
				out[i] = renderLayer(data, layers[i], size, cellH, dpi)
			}
		}(start, end)
	}
	wg.Wait()
	return out
}

// rgbaToHBITMAP 把 *image.RGBA 转成 32bpp 顶层 DIB 的 HBITMAP（预乘 alpha），
// 用于自建 ImageList 加大图标——walk 默认 ImageList 用系统小图标尺寸(16px)，
// 会把图标缩成 16，这里绕过它自己建大 ImageList。
func rgbaToHBITMAP(img *image.RGBA) win.HBITMAP {
	if img == nil {
		return 0
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	var bi win.BITMAPINFOHEADER
	bi.BiSize = uint32(unsafe.Sizeof(bi))
	bi.BiWidth = int32(w)
	bi.BiHeight = -int32(h) // 负值=自上而下
	bi.BiPlanes = 1
	bi.BiBitCount = 32
	bi.BiCompression = win.BI_RGB
	var bits unsafe.Pointer
	hdc := win.GetDC(0)
	hb := win.CreateDIBSection(hdc, &bi, win.DIB_RGB_COLORS, &bits, 0, 0)
	win.ReleaseDC(0, hdc)
	if hb == 0 {
		return 0
	}
	if bits == nil {
		win.DeleteObject(win.HGDIOBJ(hb)) // 位图已建但拿不到像素：释放防泄漏
		return 0
	}
	dst := (*[1 << 28]byte)(bits)
	for i := 0; i < w*h; i++ {
		si := i * 4
		a := uint16(img.Pix[si+3])
		// BGRA + 预乘 alpha
		dst[si] = uint8(uint16(img.Pix[si+2]) * a / 255)
		dst[si+1] = uint8(uint16(img.Pix[si+1]) * a / 255)
		dst[si+2] = uint8(uint16(img.Pix[si]) * a / 255)
		dst[si+3] = byte(a)
	}
	return hb
}
