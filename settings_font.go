package main

import (
	"strings"
	"syscall"
	"unsafe"

	"claunch-search/libs/win"
)

// comdlg32 的 ChooseFont 对话框（lxn/win 没封装，自己声明）。
// 用来弹系统标准字体选择对话框，字号和字体合并成一个入口。
var procChooseFontW = syscall.NewLazyDLL("comdlg32.dll").NewProc("ChooseFontW")

var procEnumFontFamiliesEx = syscall.NewLazyDLL("gdi32.dll").NewProc("EnumFontFamiliesExW")

type chooseFont struct {
	LStructSize      uint32
	HwndOwner        win.HWND
	HDC              win.HDC
	LpLogFont        *win.LOGFONT
	IPointSize       uint32 // 返回字号×10（0.1pt 单位）
	Flags            uint32
	RgbColors        win.COLORREF
	LCustData        uintptr
	LpfnHook         uintptr
	LpszTemplateName *uint16
	HInstance        win.HINSTANCE
	LpszStyle        *uint16
	NFontType        uint16
	_                uint16 // 对齐
	NSizeMin         int32
	NSizeMax         int32
}

const (
	cfScreenFonts         = 0x00000001
	cfInitToLogFontStruct = 0x00000040
	cfForceFontExist      = 0x00010000
	cfNoScriptSel         = 0x00800000
)

// openFontDialog 弹出系统字体对话框，返回新字体名/字号/是否确认。
func openFontDialog(owner win.HWND, name string, size int) (string, int, bool) {
	if name == "" {
		// 空名（未设置过字体）预选会空白：兜底为实际渲染用的默认字体，
		// 与 applyAppearance / fontDesc 的兜底一致（见 gui.go / settings_general.go）。
		name = "Microsoft YaHei UI"
	}
	// 对话框初始化按「字面名 + 字重」整体匹配字体：确认选择后写回的
	// lfFaceName 可能是带字重后缀的 GDI 字面名（如「Microsoft YaHei UI Bold」，
	// 字重 700），恒传 FW_NORMAL(400) 会因字重对不上而家族预选空白。
	// 这里用 GDI 枚举取该名字的真实字重。
	weight := fontFaceWeight(name)
	var lf win.LOGFONT
	rn := []rune(name)
	for i := 0; i < len(rn) && i < win.LF_FACESIZE-1; i++ {
		lf.LfFaceName[i] = uint16(rn[i])
	}
	// LfHeight 负值表示按字号指定；dpi≈96，height = -size*96/72 = -size*4/3
	lf.LfHeight = -int32(size) * 4 / 3
	lf.LfWeight = 400 // FW_NORMAL
	if weight > 0 {
		lf.LfWeight = weight
	}
	lf.LfCharSet = 1 // DEFAULT_CHARSET

	var cf chooseFont
	cf.LStructSize = uint32(unsafe.Sizeof(cf))
	cf.HwndOwner = owner
	cf.LpLogFont = &lf
	cf.Flags = cfScreenFonts | cfInitToLogFontStruct | cfForceFontExist | cfNoScriptSel
	cf.NSizeMin = 7
	cf.NSizeMax = 36

	r, _, _ := procChooseFontW.Call(uintptr(unsafe.Pointer(&cf)))
	if r == 0 {
		return "", 0, false
	}
	newName := syscall.UTF16ToString(lf.LfFaceName[:])
	newSize := int(int32(cf.IPointSize) / 10)
	if newSize <= 0 {
		newSize = size
	}
	return newName, newSize, true
}

// 包级一次性创建的枚举回调（理由同 theme.go：syscall.NewCallback 的槽位
// 永不释放，函数体里建回调会随每次打开字体对话框累积）；收集缓冲同放包级，
// 仅在 UI 线程使用，调用前重置。
type fontFaceItem struct {
	name   string
	weight int32
}

var (
	fontFaces   []fontFaceItem
	fontFacesCB = syscall.NewCallback(func(lf *win.LOGFONT, _ *win.TEXTMETRIC, _, _ uintptr) uintptr {
		fontFaces = append(fontFaces, fontFaceItem{
			name:   syscall.UTF16ToString(lf.LfFaceName[:]),
			weight: lf.LfWeight,
		})
		return 1 // 继续枚举
	})
)

// fontFaceWeight 用 GDI 枚举取字体名的真实字重（EnumFontFamiliesEx 不做
// 替换糊弄，枚举为空 = 字体未安装，返回 0 走调用方兜底）。
//
// 优先取与名字精确匹配的字面（家族名与粗体字面同名的常规/粗体场景下，
// 取字重最接近 400 的那个，即常规体）；无精确匹配时取枚举首项。
func fontFaceWeight(name string) int32 {
	if name == "" {
		return 0
	}
	var flt win.LOGFONT
	rn := []rune(name)
	for i := 0; i < len(rn) && i < win.LF_FACESIZE-1; i++ {
		flt.LfFaceName[i] = uint16(rn[i])
	}
	flt.LfCharSet = 1 // DEFAULT_CHARSET

	hdc := win.CreateCompatibleDC(0)
	if hdc == 0 {
		return 0
	}
	defer win.DeleteDC(hdc)

	fontFaces = fontFaces[:0]
	procEnumFontFamiliesEx.Call(uintptr(hdc), uintptr(unsafe.Pointer(&flt)), fontFacesCB, 0, 0)
	if len(fontFaces) == 0 {
		return 0
	}
	want := strings.ToLower(name)
	best, bestDist := int32(0), int32(1<<30)
	for _, f := range fontFaces {
		if strings.ToLower(f.name) != want {
			continue
		}
		d := f.weight - 400
		if d < 0 {
			d = -d
		}
		if d < bestDist {
			best, bestDist = f.weight, d
		}
	}
	if best != 0 {
		return best
	}
	return fontFaces[0].weight
}
