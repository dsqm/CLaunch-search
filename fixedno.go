package main

// 「固定序号」盖板：画在列表控件外的透明子窗口（开关见 config.go FixedNo）。
//
// 列表（SysListView32）滚动是位块传输搬移旧像素、只重绘新露出的条带，数字
// 画在列表内部就必须跟滚动赛跑——旧序号先上屏、整表重绘才纠正，闪烁/残影
// 的根源。盖板把数字挪到控件外：WS_EX_LAYERED 分层子窗口盖在「序号」列上，
// 在固定行槽位（行区顶起第 k 格画 k+1）绘制数字。列表滚动时盖板内容不变
// （仅滚到列表末尾时最底部数字随可视行数增减），数字像素不进列表绘制管线，
// 原理上无闪烁。行背景/选中色/交错条纹仍由列表自己画并透过盖板的透明像素
// 显示，无需复制配色。
//
// 提交时机：同步刻意不挂在列表的绘制过程（NM_CUSTOMDRAW）里——绘制中做
// 窗口操作会与列表绘制争抢，产生文字残影——全部走事件钩子（滚轮/滚动条/
// 列头拖宽/窗口尺寸/列表重建/选中变化，见 fixedNoSyncMain 的调用点），仅
// 当签名（槽位数/几何/文字色/字体/行高）变化才重建提交，滚动全程零提交。
// 快捷键「打开序号 N」按顶行取行（gui.go hotkeyDispatch），N 的有效范围与
// 盖板槽位数一致（fixedNoVisibleSlots）。
//
// 鼠标：WM_NCHITTEST 恒返回 HTTRANSPARENT，点击/右键/滚轮/悬停全部穿透到
// 下层列表，交互行为与无盖板时一致。需要 Win8+（分层子窗口），本程序要求
// Win10+，满足。

import (
	"strconv"
	"syscall"
	"unsafe"

	"claunch-search/libs/win"
	"golang.org/x/sys/windows"
)

const (
	fixedNoClassName = "CLaunchSearchFixedNo"
	// 数字右缘留白（与 drawNoCell 的右对齐边距一致，列内视觉位置不变）
	fixedNoMargin = 6
	ulwAlpha      = 0x02 // ULW_ALPHA（lxn/win 未定义）
	acSrcOver     = 0x00 // AC_SRC_OVER（lxn/win 未定义）
	// LVM_GETITEMCOUNT（lxn/win 未定义）
	lvmGetItemCount = win.LVM_FIRST + 4
)

var (
	fixedNoClassCb  = syscall.NewCallback(fixedNoWndProc)
	fixedNoClassOk  bool
	fixedNoHwnd     win.HWND
	fixedNoShown    bool
	fixedNoSig      fixedNoSignature
	fixedNoSigValid bool
	// UpdateLayeredWindow 不在 lxn/win 里，user32 手工绑定（同 dragQueryPoint 模式）
	updateLayeredWindowProc = windows.NewLazySystemDLL("user32").NewProc("UpdateLayeredWindow")
)

// 签名 = 盖板内容的全部决定因素。列表滚动的位块传输不改变其中任何一项
// （槽位固定钉在行区顶，数字 1..N 与滚动位置无关），所以滚动中零提交；
// 滚到列表末尾（行数变）/横向滚动/列宽/主题/字体/行高变化才重建。
type fixedNoSignature struct {
	shown bool
	x, y  int32
	w, h  int32
	slots int
	rowH  int32
	fg    win.COLORREF
	font  win.HFONT
}

// fixedNoVisibleSlots 行区可视槽位数（含底部半露槽）：与盖板绘制的数字个数
// 一致，「打开序号 N」的 N 必须落在这些槽位内才算「屏幕上有这个数字」。
func fixedNoVisibleSlots(lv win.HWND) int {
	var cli win.RECT
	if lv == 0 || !win.GetClientRect(lv, &cli) {
		return 0
	}
	hdr := win.HWND(win.SendMessage(lv, win.LVM_GETHEADER, 0, 0))
	var hdrRc win.RECT
	if hdr == 0 || !win.GetWindowRect(hdr, &hdrRc) {
		return 0
	}
	rowsH := int32(cli.Bottom-cli.Top) - int32(hdrRc.Bottom-hdrRc.Top)
	var itemRc win.RECT
	itemRc.Left = win.LVIR_BOUNDS
	if rowsH <= 0 ||
		win.SendMessage(lv, win.LVM_GETITEMRECT, 0, uintptr(unsafe.Pointer(&itemRc))) == 0 {
		return 0
	}
	rowH := int32(itemRc.Bottom - itemRc.Top)
	if rowH <= 0 {
		return 0
	}
	return int((rowsH + rowH - 1) / rowH)
}

// fixedNoOverlaySync 与列表状态同步盖板：从事件钩子调用（滚轮/滚动条/列头
// 拖宽/窗口尺寸/列表重建/选中变化，见 fixedNoSyncMain）。签名未变（含滚动
// 全程）时零开销。
func fixedNoOverlaySync(lv win.HWND) {
	if activeCfg == nil || !activeCfg.FixedNo || tv == nil || lv == 0 {
		fixedNoOverlayHide()
		return
	}
	count := int(win.SendMessage(lv, lvmGetItemCount, 0, 0))
	if count <= 0 {
		fixedNoOverlayHide()
		return
	}
	top := int(win.SendMessage(lv, win.LVM_GETTOPINDEX, 0, 0))
	if top < 0 || top >= count {
		fixedNoOverlayHide()
		return
	}
	slots := fixedNoVisibleSlots(lv)
	if slots > count-top {
		slots = count - top
	}
	if slots <= 0 {
		fixedNoOverlayHide()
		return
	}
	// 行高
	var itemRc win.RECT
	itemRc.Left = win.LVIR_BOUNDS
	win.SendMessage(lv, win.LVM_GETITEMRECT, 0, uintptr(unsafe.Pointer(&itemRc)))
	rowH := int32(itemRc.Bottom - itemRc.Top)
	if rowH <= 0 {
		return
	}
	// 序号列真实几何：x 用首个可视行（LVIR_BOUNDS）行矩形的左缘——LV 客户
	// 坐标实时反映横向滚动（滚多少左缘就偏多少）。列头第 0 项的
	// HDM_GETITEMRECT 返回的是未含滚动偏移的列头客户坐标，x 恒定、盖板不
	// 跟手（横向滚动时数字叠在滚动后的其他列上）；这里只取它的列宽（宽不
	// 受滚动影响）。不用 GETSUBITEMRECT 的 label 矩形——它不含首列的状态
	// 图标缩进，窄列时盖板比实际列窄，右对齐数字会被截尾（用户反馈的对齐问题）。
	hdr := win.HWND(win.SendMessage(lv, win.LVM_GETHEADER, 0, 0))
	var colRc win.RECT
	if hdr == 0 || win.SendMessage(hdr, win.HDM_GETITEMRECT, 0, uintptr(unsafe.Pointer(&colRc))) == 0 {
		return
	}
	if colRc.Right <= colRc.Left {
		return // 序号列被拖没/横向滚出：不动盖板
	}
	var rowRc win.RECT
	rowRc.Left = win.LVIR_BOUNDS
	if win.SendMessage(lv, win.LVM_GETITEMRECT, uintptr(top), uintptr(unsafe.Pointer(&rowRc))) == 0 {
		return
	}
	// 盖板定位到容器客户坐标（父窗口 = TableView 容器，位于两个 LV 之上）。
	// 列头铺在列表客户区顶部，与列表客户坐标同源。
	var org win.POINT
	win.ClientToScreen(lv, &org)
	win.ScreenToClient(tv.Handle(), &org)
	var hdrRc win.RECT
	win.GetWindowRect(hdr, &hdrRc)
	headerH := int32(hdrRc.Bottom - hdrRc.Top) // 行区顶 = 列头底
	var cli win.RECT
	win.GetClientRect(lv, &cli)

	sig := fixedNoSignature{
		shown: true,
		x:     org.X + rowRc.Left,
		y:     org.Y + headerH,
		w:     int32(colRc.Right - colRc.Left),
		h:     int32(cli.Bottom-cli.Top) - headerH,
		slots: slots,
		rowH:  rowH,
		fg:    fixedNoFG(),
		font:  win.HFONT(win.SendMessage(lv, win.WM_GETFONT, 0, 0)),
	}
	if fixedNoSigValid && sig == fixedNoSig && fixedNoHwnd != 0 {
		return
	}
	fixedNoSig = sig
	fixedNoSigValid = true

	if fixedNoHwnd == 0 {
		fixedNoCreate()
	}
	if fixedNoHwnd == 0 {
		return
	}
	win.SetWindowPos(fixedNoHwnd, win.HWND_TOP, sig.x, sig.y, sig.w, sig.h, win.SWP_NOACTIVATE)
	fixedNoRender(sig.w, sig.h, sig.slots, sig.rowH, sig.fg, sig.font)
	if !fixedNoShown {
		win.ShowWindow(fixedNoHwnd, win.SW_SHOWNA)
		fixedNoShown = true
	}
}

// fixedNoSyncMain 从主列表的事件钩子同步盖板（滚轮/滚动条/列头拖宽/窗口
// 尺寸/列表重建/选中变化的调用点散布在 hover.go / gui.go / theme.go）。
// 开关关闭时不做任何事。
//
// 注意必须挑「有列」的列表：walk 的 TableView 内部有两个 SysListView32
// （frozen 零列 + normal），findListViews 的第一个是 frozen——它的列头没有
// 项，几何查询全部落空，盖板会永远不显示（「序号不可见」回归的根源）。
// 这里按列头项数选出承载序号列的 normal 列表。
func fixedNoSyncMain() {
	if activeCfg == nil || !activeCfg.FixedNo || tv == nil {
		return
	}
	for _, lv := range findListViews(tv.Handle()) {
		hdr := win.HWND(win.SendMessage(lv, win.LVM_GETHEADER, 0, 0))
		if hdr != 0 && win.SendMessage(hdr, win.HDM_GETITEMCOUNT, 0, 0) > 0 {
			fixedNoOverlaySync(lv)
			return
		}
	}
}

// fixedNoOverlayHide 关闭/清空列表时隐藏盖板（幂等；开关关闭时由列表的
// 序号列自绘路径在每轮重绘调用，已隐藏时零开销）。
func fixedNoOverlayHide() {
	if fixedNoHwnd != 0 && fixedNoShown {
		win.ShowWindow(fixedNoHwnd, win.SW_HIDE)
		fixedNoShown = false
	}
	fixedNoSigValid = false
}

// fixedNoFG 数字文字色：跟随主题的列表文字色（浅色=黑、深色=ListFG）。
// 数字恒用普通文字色，不随选中变色——盖板不参与列表的选中重绘，保持恒定
// 也是「固定」语义的一部分。
func fixedNoFG() win.COLORREF {
	return win.COLORREF(themeFor(activeCfg.DarkMode).ListFG)
}

func fixedNoCreate() {
	if !fixedNoClassOk {
		var wc win.WNDCLASSEX
		wc.CbSize = uint32(unsafe.Sizeof(wc))
		wc.LpfnWndProc = fixedNoClassCb
		wc.HInstance = win.GetModuleHandle(nil)
		// 不设背景刷：盖板内容全部经 UpdateLayeredWindow 提交
		wc.LpszClassName = syscall.StringToUTF16Ptr(fixedNoClassName)
		win.RegisterClassEx(&wc)
		fixedNoClassOk = true
	}
	fixedNoHwnd = win.CreateWindowEx(
		win.WS_EX_LAYERED,
		syscall.StringToUTF16Ptr(fixedNoClassName),
		(*uint16)(nil),
		win.WS_CHILD, // 不加 WS_CLIPSIBLINGS：列表要能照常重绘序号列的行背景
		0, 0, 0, 0,
		tv.Handle(), 0, 0, nil)
}

func fixedNoWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case win.WM_NCHITTEST:
		// 全部穿透：点击/右键/滚轮/悬停都交给下层的列表
		// （HTTRANSPARENT = -1，uintptr 按项目惯例写 ^uintptr(0)）
		return ^uintptr(0)
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_PAINT:
		// 内容经 UpdateLayeredWindow 提交，仅验证更新区域
		var ps win.PAINTSTRUCT
		win.BeginPaint(hwnd, &ps)
		win.EndPaint(hwnd, &ps)
		return 0
	}
	return win.DefWindowProc(hwnd, msg, wp, lp)
}

// fixedNoRender 重建盖板表面：清零 → 白字画数字（灰度 AA）→ 以亮度为覆盖度
// 预乘主题色写入 alpha → UpdateLayeredWindow 一次原子提交。
func fixedNoRender(w, h int32, slots int, rowH int32, fg win.COLORREF, font win.HFONT) {
	hdc := win.GetDC(0)
	defer win.ReleaseDC(0, hdc)
	memDC := win.CreateCompatibleDC(hdc)
	if memDC == 0 {
		return
	}
	defer win.DeleteDC(memDC)

	var bi win.BITMAPINFOHEADER
	bi.BiSize = uint32(unsafe.Sizeof(bi))
	bi.BiWidth = w
	bi.BiHeight = -h // 负值=自上而下（同 theme.go）
	bi.BiPlanes = 1
	bi.BiBitCount = 32
	bi.BiCompression = win.BI_RGB
	var bits unsafe.Pointer
	hbm := win.CreateDIBSection(memDC, &bi, win.DIB_RGB_COLORS, &bits, 0, 0)
	if hbm == 0 || bits == nil {
		if hbm != 0 {
			win.DeleteObject(win.HGDIOBJ(hbm))
		}
		return
	}
	oldBmp := win.SelectObject(memDC, win.HGDIOBJ(hbm))
	// DIB 内容未定义：先清零（透明黑，见 theme.go 同款处理）
	buf := unsafe.Slice((*uint32)(bits), int(w)*int(h))
	clear(buf)

	// 文字字体：沿用列表字体（随主题/DPI），强制灰度抗锯齿——ClearType 的
	// 彩色子像素会污染「亮度=覆盖度」的 alpha 通道
	created := win.HFONT(0)
	if font == 0 {
		font = win.HFONT(win.GetStockObject(win.DEFAULT_GUI_FONT))
	}
	var lf win.LOGFONT
	if win.GetObject(win.HGDIOBJ(font), unsafe.Sizeof(lf), unsafe.Pointer(&lf)) != 0 {
		lf.LfQuality = win.ANTIALIASED_QUALITY
		created = win.CreateFontIndirect(&lf)
		if created != 0 {
			font = created
		}
	}
	oldFont := win.SelectObject(memDC, win.HGDIOBJ(font))
	win.SetBkMode(memDC, win.TRANSPARENT)
	win.SetTextColor(memDC, 0xFFFFFF) // 白字：亮度即覆盖度

	for k := 0; k < slots; k++ {
		text := strconv.Itoa(k + 1)
		p := syscall.StringToUTF16Ptr(text)
		var sz win.SIZE
		win.GetTextExtentPoint32(memDC, p, int32(len(text)), &sz)
		x := w - int32(sz.CX) - fixedNoMargin
		if x < 0 {
			x = 0 // 列宽被拖得过窄：贴左
		}
		y := int32(k)*rowH + (rowH-int32(sz.CY))/2
		if y < 0 {
			y = 0
		}
		win.TextOut(memDC, x, y, p, int32(len(text)))
	}
	if created != 0 {
		win.SelectObject(memDC, oldFont) // 先恢复再删：选入 DC 的对象不能删
		win.DeleteObject(win.HGDIOBJ(created))
	}

	// alpha 通道：GDI 不写 alpha。白字灰度 AA 的像素 R=G=B=覆盖度，
	// 以亮度为 alpha、按主题色预乘（UpdateLayeredWindow 要求预乘格式）
	rr := uint32(fg) & 0xFF
	gg := (uint32(fg) >> 8) & 0xFF
	bb := (uint32(fg) >> 16) & 0xFF
	for i, px := range buf {
		a := px & 0xFF
		if a == 0 {
			buf[i] = 0
			continue
		}
		buf[i] = a<<24 | ((bb * a / 255) << 16) | ((gg * a / 255) << 8) | (rr * a / 255)
	}

	var blend win.BLENDFUNCTION
	blend.BlendOp = acSrcOver
	blend.SourceConstantAlpha = 255
	blend.AlphaFormat = win.AC_SRC_ALPHA
	var srcPt win.POINT
	var size win.SIZE
	size.CX = w
	size.CY = h
	updateLayeredWindowProc.Call(
		uintptr(fixedNoHwnd),
		0, // hdcDst：屏幕
		0, // pptDst：位置由 SetWindowPos 管理
		uintptr(unsafe.Pointer(&size)),
		uintptr(memDC),
		uintptr(unsafe.Pointer(&srcPt)),
		0, // crKey：不用色键
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
	win.SelectObject(memDC, oldFont)
	win.SelectObject(memDC, oldBmp)
	win.DeleteObject(win.HGDIOBJ(hbm))
}
