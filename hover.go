package main

import (
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
	"golang.org/x/sys/windows"
)

// 自绘悬停气泡 + 轮询驱动。
//
// 不用 comctl32 tooltip（TrackMouseEvent/WM_MOUSELEAVE 会因气泡遮挡触发循环），
// 不子类化 ListView（会拖慢列表消息处理，导致选中高亮卡顿）。
// 改成：自绘 WS_EX_TRANSPARENT 顶层窗口 + 4~16ms 自适应轮询（跟随系统刷新率，
// 见 hoverPollIntervalMS；坐标判断鼠标在哪一行）。
// 鼠标坐标 vs ListView 的 GetWindowRect 比对，不依赖 WindowFromPoint 的 z-order。
type hoverTip struct {
	hwnd       win.HWND
	lvs        []win.HWND
	textOf     func(row int) string
	onHoverRow func(row int) // 鼠标悬停到某行时回调（用于「悬停选中」）
	curRow     int
	curLV      win.HWND
	curText    string // 当前气泡文本：同行内移动时内容不变，只移位置不重测
	tipX, tipY int    // 气泡当前屏幕位置（moveTip 用于跳过无变化的位置更新）
	visible    bool
	paused     bool // 暂停轮询（打开设置对话框等模态窗口时置 true）
}

// SetPaused 暂停/恢复悬停轮询。打开模态对话框时应暂停，避免气泡穿透到对话框上。
func (h *hoverTip) SetPaused(p bool) {
	if h == nil {
		return
	}
	h.paused = p
	if p {
		h.hide()
	}
}

var (
	hoverClassRegistered bool
	hoverProcCb          = syscall.NewCallback(hoverWndProc)
	hoverFont            win.HFONT
	hoverText            string
	hoverTextMu          sync.Mutex

	// 悬停气泡配色（随主题变化）：深浅色由 setHoverTheme 设置。
	hoverTextColor win.COLORREF = win.RGB(0, 0, 0)   // 文字色；浅色默认黑
	hoverLinkColor win.COLORREF = win.RGB(0, 0, 200) // 链接色；浅色用标准蓝，深色调亮蓝
	hoverBkBrush   win.HBRUSH   = 0                  // 底色画刷；0 表示用类默认白底（浅色）
	hoverLineBrush win.HBRUSH   = 0                  // 边框画刷；仅深色模式创建

	// 死链行的文字置灰色（结果列表的名称/提示信息列用，见 containerWndProc）。
	// 随主题切换：浅色用中灰、深色用暗灰，都能在各自底色上明显区分于正常文字。
	deadTextColor win.COLORREF = win.RGB(150, 150, 150)

	// Everything 候补行的文字色（名称/提示信息列用，见 containerWndProc）：
	// 与本地搜索结果明显区分。两种主题下通用。颜色来自配置 EvTextColor
	// （默认橙色 0xF45F01），由 applyEvTextColor 在启动/设置变更后刷新。
	evTextColor win.COLORREF = win.RGB(0xF4, 0x5F, 0x01)

	// hoverEvLine 是气泡文本中需要标橙的行号（0 基，-1=无），行内
	// hoverEvMark 子串由 drawRichTip 做局部橙色着色。旧版用于气泡的
	// 「位置：Everything」行，该行随 ev 悬停新格式（buildEvTipText）移除后
	// 机制已停用（恒置 -1/""，见 gui.go 的 tipTextFn），保留备将来复用。
	// 与 hoverText 同在 UI 线程维护（tipTextFn / show / WM_PAINT 都在主线程）。
	hoverEvLine = -1
	hoverEvMark = ""
)

// rgbToEvColor 把用户序 RGB（0x00RRGGBB，配置/设置页存这个）转成 win32
// COLORREF（0x00BBGGRR）。这是唯一需要转换的边界：绘制接口（SetTextColor /
// ClrText）都按 COLORREF 解释，而用户填的是 RRGGBB。
func rgbToEvColor(rgb uint32) win.COLORREF {
	return win.COLORREF(uint8(rgb>>16)) | win.COLORREF(uint8(rgb>>8))<<8 | win.COLORREF(uint8(rgb))<<16
}

// applyEvTextColor 把配置的条目颜色刷到全局绘制色（列表两列 / 悬停气泡标记
// / 死链选择窗共用，见 evTextColor）。由 main 在启动与设置变更后调用。
func applyEvTextColor(rgb uint32) {
	evTextColor = rgbToEvColor(rgb)
}

// setHoverTheme 让自绘气泡跟随深浅主题。th.Dark 时改用深色底+深色边框；
// 浅色时清空画刷，气泡退回类默认白底（与旧行为一致）。
// 旧画刷先释放，避免 GDI 句柄泄漏。
func setHoverTheme(th *Theme) {
	hoverTextColor = win.COLORREF(th.TipFG)
	if hoverBkBrush != 0 {
		win.DeleteObject(win.HGDIOBJ(hoverBkBrush))
		hoverBkBrush = 0
	}
	if hoverLineBrush != 0 {
		win.DeleteObject(win.HGDIOBJ(hoverLineBrush))
		hoverLineBrush = 0
	}
	if th.Dark {
		hoverBkBrush = createSolidBrush(win.COLORREF(th.TipBG))
		hoverLineBrush = createSolidBrush(win.COLORREF(th.TipLine))
		// 深底用亮蓝，保证链接可读
		hoverLinkColor = win.RGB(90, 160, 255)
		deadTextColor = win.RGB(120, 120, 120)
	} else {
		hoverLinkColor = win.RGB(0, 0, 200)
		deadTextColor = win.RGB(150, 150, 150)
	}
}

func registerHoverClass() {
	if hoverClassRegistered {
		return
	}
	var wc win.WNDCLASSEX
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	wc.Style = win.CS_DROPSHADOW // 系统投影阴影（常见软件样式）
	wc.LpfnWndProc = hoverProcCb
	wc.HInstance = win.GetModuleHandle(nil)
	wc.HbrBackground = win.HBRUSH(uintptr(win.COLOR_WINDOW + 1)) // 白底
	wc.LpszClassName = syscall.StringToUTF16Ptr("CLaunchSearchHoverTip")
	win.RegisterClassEx(&wc)
	hoverFont = win.HFONT(win.GetStockObject(win.DEFAULT_GUI_FONT))
	hoverClassRegistered = true
}

func hoverWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case win.WM_ERASEBKGND:
		// 深色模式：自己填底色，覆盖类默认白底，避免白底闪一下。
		if hoverBkBrush != 0 {
			var rc win.RECT
			win.GetClientRect(hwnd, &rc)
			fillRect(win.HDC(wp), &rc, hoverBkBrush)
			return 1
		}
		return win.DefWindowProc(hwnd, msg, wp, lp)
	case win.WM_PAINT:
		var ps win.PAINTSTRUCT
		hdc := win.BeginPaint(hwnd, &ps)
		if hdc != 0 {
			var rc win.RECT
			win.GetClientRect(hwnd, &rc)
			if hoverBkBrush != 0 {
				fillRect(hdc, &rc, hoverBkBrush)
			}
			hoverTextMu.Lock()
			t := hoverText
			hoverTextMu.Unlock()
			old := win.SelectObject(hdc, win.HGDIOBJ(hoverFont))
			win.SetTextColor(hdc, hoverTextColor)
			win.SetBkMode(hdc, win.TRANSPARENT)
			trc := rc
			trc.Left += 7
			trc.Top += 4
			trc.Right -= 7
			trc.Bottom -= 4
			if t != "" {
				// 提示信息里的 <http(s)://...> 链接渲染成蓝色（去 <>），
				// Ctrl+左键点击该链接由列表子类化处理（见 lvClickWndProc）。
				// 传参的橙色行内标记已随 ev 位置行移除而停用（恒 -1/""，
				// 见 hoverEvLine）。
				disp, links, _ := parseTip(t)
				drawRichTip(hdc, trc, disp, links, hoverTextColor, hoverLinkColor, hoverEvLine, hoverEvMark)
			}
			if old != 0 {
				win.SelectObject(hdc, old)
			}
			// 边框（仅深色模式创建画刷，提升气泡辨识度）
			if hoverLineBrush != 0 {
				frameRect(hdc, &rc, hoverLineBrush)
			}
			win.EndPaint(hwnd, &ps)
		}
		return 0
	}
	return win.DefWindowProc(hwnd, msg, wp, lp)
}

func findListViews(parent win.HWND) []win.HWND {
	var out []win.HWND
	buf := make([]uint16, 64)
	for h := win.GetWindow(parent, win.GW_CHILD); h != 0; h = win.GetWindow(h, win.GW_HWNDNEXT) {
		n, err := win.GetClassName(h, &buf[0], len(buf))
		if err != nil || n <= 0 {
			continue
		}
		if syscall.UTF16ToString(buf[:n]) == "SysListView32" {
			out = append(out, h)
		}
	}
	return out
}

// scrollDataLV 把 LVM_SCROLL 发给承载数据列的那个 LV，返回该 LV（取不到返回 0）。
//
// walk 的 TableView 内部有两个 SysListView32：frozen（冻结列，本应用无冻结列
// 时恒为 0 列）与 normal（承载序号/名称/提示信息）。滚动任一者都会经 walk 的
// LVN_BEGINSCROLL 把位移镜像给另一个（tableview.go：LVM_SCROLL(0, Dy*行高)），
// 所以**只能发一个**，两个都发会滚两倍。
//
// 仅剩的调用点是 Shift+滚轮的横向滚动。注意 LVM_SCROLL 在
// LVS_EX_DOUBLEBUFFER 下会让旧内容留在新露出的条带里（纵向滚轮曾因此拖影，
// 已改走 WM_VSCROLL，见 scrollLinesBy）；横向若也出现拖影，按同样方式换成
// WM_HSCROLL 的 SB_LINELEFT/SB_LINERIGHT。
func scrollDataLV(cx, dy int) win.HWND {
	lv := dataLV()
	if lv == 0 {
		return 0
	}
	win.SendMessage(lv, win.LVM_SCROLL, uintptr(cx), uintptr(dy))
	return lv
}

// remarkFollowStretch 在「提示信息宽度跟随窗口」开启时重算最后一列（提示
// 信息）宽度——walk 原生拉伸（StretchLastColumn）自动吃掉剩余宽度、让位纵
// 向滚动条，事件钩子里调用它即可；未开启时零开销直接返回。
//
// remarkFollowBusy 防重入：StretchLastColumn 的 LVM_SETCOLUMNWIDTH 会让列表
// 反射 HDN_ITEMCHANGING/CHANGED 回到 lvClickWndProc 再次触发本函数——不加
// 防重入会无限嵌套递归（栈溢出，进程启动即闪退）。全部调用点都在 UI 线程，
// 普通 bool 即可。
var remarkFollowBusy bool

func remarkFollowStretch() {
	if remarkFollowBusy || activeCfg == nil || !activeCfg.RemarkFollow || tv == nil {
		return
	}
	remarkFollowBusy = true
	defer func() { remarkFollowBusy = false }()
	_ = tv.StretchLastColumn()
}

// invalidateResultList 强制失效并立即重绘结果列表的两个 SysListView32。
// walk 的 SetModel 用 LVSICF_NOINVALIDATEALL 不会失效客户区（旧行残留），
// 必须显式重绘。不依赖 hover 实例（hover 为 nil 或 lvs 为空时也能刷新），
// 避免「内容已更新但画面不刷新」的列表失灵。
//
// 擦除标志传 false：列表已开 LVS_EX_DOUBLEBUFFER，WM_PAINT 会把整块客户区
// （含末行以下空白）画进内存位图再一次上屏；若让 WM_ERASEBKGND 先把纯底色
// 画到屏幕，刷新瞬间会先闪一下（开交错行后尤其明显）。
func invalidateResultList(tv *walk.TableView) {
	if tv == nil {
		return
	}
	for _, lv := range findListViews(tv.Handle()) {
		win.InvalidateRect(lv, nil, false)
	}
	win.UpdateWindow(tv.Handle())
	// 固定序号：列表内容/主题变化后同步盖板（同步在绘制过程之外，见 fixedno.go）
	if activeCfg != nil && activeCfg.FixedNo {
		fixedNoSyncMain()
	}
}

func newHoverTip(tv *walk.TableView, textOf func(row int) string) *hoverTip {
	registerHoverClass()
	lvs := findListViews(tv.Handle())
	if len(lvs) == 0 {
		return nil
	}
	hwnd := win.CreateWindowEx(
		win.WS_EX_TOPMOST|win.WS_EX_TOOLWINDOW|win.WS_EX_TRANSPARENT,
		syscall.StringToUTF16Ptr("CLaunchSearchHoverTip"),
		(*uint16)(nil),
		win.WS_POPUP,
		0, 0, 0, 0,
		0, 0, win.GetModuleHandle(nil), nil)
	if hwnd == 0 {
		return nil
	}
	h := &hoverTip{hwnd: hwnd, lvs: lvs, textOf: textOf, curRow: -1}
	return h
}

// Poll 必须在 UI 线程调用（通过 mw.Synchronize）。坐标判断鼠标在哪一行。
func (h *hoverTip) Poll(mwHwnd win.HWND) {
	if h.paused {
		return
	}
	// 主窗口不在前台时隐藏气泡，避免切到别的程序后气泡还浮在最前
	if win.GetForegroundWindow() != mwHwnd {
		h.hide()
		return
	}
	var pt win.POINT
	if !win.GetCursorPos(&pt) {
		return
	}
	// 用 GetWindowRect 坐标比对，不用 WindowFromPoint（后者受 z-order 干扰）
	var lv win.HWND
	for _, x := range h.lvs {
		var r win.RECT
		win.GetWindowRect(x, &r)
		if int(pt.X) >= int(r.Left) && int(pt.X) < int(r.Right) &&
			int(pt.Y) >= int(r.Top) && int(pt.Y) < int(r.Bottom) {
			lv = x
			break
		}
	}
	if lv == 0 {
		h.hide()
		return
	}
	cp := pt
	win.ScreenToClient(lv, &cp)
	var hti win.LVHITTESTINFO
	hti.Pt = cp
	row := int(int32(win.SendMessage(lv, win.LVM_SUBITEMHITTEST, 0, uintptr(unsafe.Pointer(&hti)))))
	if row == h.curRow && lv == h.curLV {
		// 同行内鼠标移动：气泡内容不变，只跟随位置（不重测文本、不重绘），
		// 保证气泡贴着光标上下移动流畅，而不是跨行时才跳过去。
		if h.visible {
			dx, dy := h.cursorOffset()
			h.moveTip(int(pt.X)+dx, int(pt.Y)+dy)
		}
		return
	}
	h.curRow, h.curLV = row, lv
	if row >= 0 && h.onHoverRow != nil {
		h.onHoverRow(row) // 悬停选中：把当前行高亮出来
	}
	if row < 0 {
		h.hide()
		return
	}
	// Ctrl 按住时不展示长预览条（避免遮挡）
	if int32(win.GetKeyState(win.VK_CONTROL))&0x8000 != 0 {
		h.hide()
		return
	}
	text := h.textOf(row)
	if text == "" {
		h.hide()
		return
	}
	dx, dy := h.cursorOffset()
	h.show(text, int(pt.X)+dx, int(pt.Y)+dy)
}

// clampTipPos 把气泡左上角限制在锚点 (x,y) 所在显示器的工作区内
// （MONITORINFO.RcWork，已扣除任务栏）。多屏时副屏坐标可为负（屏在主屏
// 左侧/上方）或超出主屏尺寸，按主屏 SM_CXSCREEN/SM_CYSCREEN 夹取会把气泡
// 错误弹回主屏边缘或夹到错误边界。取显示器失败时退回主屏尺寸兜底。
func clampTipPos(x, y, w, h int) (int, int) {
	wx, wy, ww, wh := workRectAt(int32(x), int32(y))
	if ww <= 0 || wh <= 0 {
		wx, wy = 0, 0
		ww = int(win.GetSystemMetrics(win.SM_CXSCREEN))
		wh = int(win.GetSystemMetrics(win.SM_CYSCREEN))
	}
	return clampIntoRect(wx, wy, ww, wh, x, y, w, h)
}

// cursorOffset 光标到气泡左上角的偏移（96 DPI 基准 16/22，按气泡所在屏
// DPI 缩放，高 DPI 屏上与光标保持同等视觉间距）。
func (h *hoverTip) cursorOffset() (int, int) {
	dpi := int(win.GetDpiForWindow(h.hwnd))
	return int(win.MulDiv(16, int32(dpi), 96)), int(win.MulDiv(22, int32(dpi), 96))
}

func (h *hoverTip) show(text string, x, y int) {
	// 文本没变且气泡已显示（同行内鼠标移动）：只移位置，跳过测量与重绘。
	if h.visible && h.curText == text {
		h.moveTip(x, y)
		return
	}
	// 测量上限与内边距按气泡所在屏 DPI 缩放（96 DPI 基准 500×400 / 14 / 8，
	// 高 DPI 屏上维持同等视觉比例；GetDpiForWindow 自带 96 回退）。
	dpi := int(win.GetDpiForWindow(h.hwnd))
	marginsX := int(win.MulDiv(14, int32(dpi), 96))
	marginsY := int(win.MulDiv(8, int32(dpi), 96))
	hdc := win.GetDC(h.hwnd)
	old := win.SelectObject(hdc, win.HGDIOBJ(hoverFont))
	var rc win.RECT
	rc.Right = int32(win.MulDiv(500, int32(dpi), 96))
	rc.Bottom = int32(win.MulDiv(400, int32(dpi), 96))
	// 尺寸按「去 <> 后的显示文本」、用与绘制一致的逐字排版测量，使气泡恰好容纳实际可见文字。
	disp, links, _ := parseTip(text)
	_, cw, ch := tipLayoutCached(hdc, int(rc.Right)-marginsX, disp, links, hoverEvLine, hoverEvMark) // 可用宽度 = 测量上限-左右内边距
	win.SelectObject(hdc, old)
	win.ReleaseDC(h.hwnd, hdc)
	// 内容尺寸 + 内边距(左右 marginsX、上下 marginsY) = 气泡尺寸
	w := cw + marginsX
	hh := ch + marginsY
	x, y = clampTipPos(x, y, w, hh)
	hoverTextMu.Lock()
	hoverText = text
	hoverTextMu.Unlock()
	h.curText = text
	h.tipX, h.tipY = x, y
	win.SetWindowPos(h.hwnd, win.HWND_TOPMOST, int32(x), int32(y), int32(w), int32(hh), win.SWP_NOACTIVATE|win.SWP_SHOWWINDOW)
	win.InvalidateRect(h.hwnd, nil, true)
	win.UpdateWindow(h.hwnd)
	h.visible = true
}

// moveTip 只移动气泡位置（内容不变，不重绘内容；移动后由系统重绘）。
// 60fps 轮询下鼠标静止时位置反复相同，位置没变就跳过，避免无谓的 SetWindowPos。
func (h *hoverTip) moveTip(x, y int) {
	var r win.RECT
	win.GetWindowRect(h.hwnd, &r)
	x, y = clampTipPos(x, y, int(r.Right-r.Left), int(r.Bottom-r.Top))
	if h.tipX == x && h.tipY == y {
		return
	}
	h.tipX, h.tipY = x, y
	win.SetWindowPos(h.hwnd, win.HWND_TOPMOST, int32(x), int32(y), 0, 0,
		win.SWP_NOACTIVATE|win.SWP_NOSIZE|win.SWP_SHOWWINDOW)
}

func (h *hoverTip) hide() {
	if !h.visible {
		return
	}
	win.ShowWindow(h.hwnd, win.SW_HIDE)
	h.visible = false
	h.curRow = -1
	h.curLV = 0
}

// screenRefreshRate 返回主显示器刷新率（Hz）；读不到或值异常时返回 60。
// 用 GetDeviceCaps(VREFRESH)：240Hz 屏返回 240；个别驱动/Windows 8.1+ 下
// 可能返回 0 或不准，兜底 60 即可。
func screenRefreshRate() int {
	hdc := win.GetDC(0)
	if hdc == 0 {
		return 60
	}
	fps := int(win.GetDeviceCaps(hdc, win.VREFRESH))
	win.ReleaseDC(0, hdc)
	if fps < 30 || fps > 1000 {
		return 60
	}
	return fps
}

// hoverPollIntervalMS 计算悬停轮询间隔（毫秒）：自动跟随屏幕刷新率
// （240Hz 屏 → 4ms，60Hz 屏 → 16ms），夹在 [4,16]ms，防止读到异常值导致 CPU 空转。
func hoverPollIntervalMS() int {
	ms := 1000 / screenRefreshRate()
	if ms < 4 {
		ms = 4
	}
	if ms > 16 {
		ms = 16
	}
	return ms
}

// SetHoverRow 设置「鼠标悬停到某行」的回调（用于悬停即选中该行）。
func (h *hoverTip) SetHoverRow(fn func(row int)) {
	if h != nil {
		h.onHoverRow = fn
	}
}

// ListViews 返回内部 SysListView32 句柄列表（供单击启动子类化使用）。
func (h *hoverTip) ListViews() []win.HWND {
	if h == nil {
		return nil
	}
	return h.lvs
}

// ---------------------------------------------------------------------------
// 单击启动：子类化内部 SysListView32，在 WM_LBUTTONDOWN 命中行后启动该行。
// walk 的 TableView 没有 ItemClicked 事件，子类化列表是唯一可靠的单击行号来源
// （与悬停气泡的命中测试同源）。先让 walk 原有窗口过程处理（选中/焦点），再启动。
// ---------------------------------------------------------------------------

type lvClickState struct {
	origProc  uintptr
	onRow     func(row int)                                     // 左键单击：启动该行
	onContext func(row, subitem int, lv win.HWND, pt win.POINT) // 右键：在该行（row<0 表示空白处）弹出菜单；subitem=右键命中的列（0=序号 1=名称 2=提示信息）；lv=触发右键的列表；pt=右键屏幕坐标（消息自带）
	// Ctrl+左键：命中提示信息列的链接时返回该链接 URL（非空表示已处理，跳过启动）
	onLinkAt func(lv win.HWND, row, subitem int, px, py int32) string
	onDrop   func(row int, files []string) // 拖放：把外部文件拖到某行上，以文件为参数启动
}

var (
	lvClickProcs = map[win.HWND]*lvClickState{}
	lvClickCb    = syscall.NewCallback(lvClickWndProc)
	// wmMouseHWheel 横向滚轮消息（0x020E，libs/win 未定义，直接声明）：
	// 触控板/倾斜滚轮的横向滚动走它，需同步固定序号盖板（见 lvClickWndProc）。
	wmMouseHWheel uint32 = 0x020E
	// lvWheelAcc 滚轮累积器（UI 线程读写），单位 1/120「格」：一次滚轮消息换算
	// 出的行数取整后余下的部分留在这里跨消息累积，触控板的零碎小 delta 不丢步
	// （见 lvWheelScrollLines）。
	lvWheelAcc int
	// DragQueryPoint 不在 lxn/win 里，shell32 手工绑定（用于取拖放落点坐标）
	dragQueryPoint = windows.NewLazySystemDLL("shell32").NewProc("DragQueryPoint")
)

// lvWheelScrollLines 把一次滚轮 delta 换算成「整行数」（正=向下滚动）。
//
// 换算规则与原生一致：鼠标滚轮一格（delta=±120）滚系统设置的「每次滚动行数」；
// 精密触控板的零碎小 delta（±1~±40）按 delta×行数/120 累积，攒够整行才滚，
// 轻扫也跟手（原生会把这些小数直接丢掉，所以用原生路径时轻扫不动）。不足一行
// 的余数留在 lvWheelAcc 里跨消息累积，不丢步。
func lvWheelScrollLines(delta int32) int {
	if delta == 0 || len(lvClickProcs) == 0 {
		return 0
	}
	lines := wheelScrollLines()
	if lines == 0 {
		return 0
	}
	lvWheelAcc += int(delta) * lines
	n := lvWheelAcc / 120
	if n > maxScrollRowsPerEvent {
		n = maxScrollRowsPerEvent
	} else if n < -maxScrollRowsPerEvent {
		n = -maxScrollRowsPerEvent
	}
	if n != 0 {
		lvWheelAcc -= n * 120
	}
	return -n // 滚轮正 delta = 向上滚
}

// wheelScrollLines 返回系统设置的「每次滚动行数」（SPI_GETWHEELSCROLLLINES）：
// 返回 0 表示用户把「滚轮滚动行数」设成了「无」；系统值为负（「滚动一屏」）
// 时按 10 行近似。
func wheelScrollLines() int {
	lines := 3 // Windows 默认「每次滚动 3 行」
	var spi int32
	if win.SystemParametersInfo(104 /*SPI_GETWHEELSCROLLLINES*/, 0, unsafe.Pointer(&spi), 0) {
		switch {
		case spi == 0:
			return 0
		case spi < 0:
			lines = 10
		default:
			lines = int(spi)
		}
	}
	return lines
}

// maxScrollRowsPerEvent 单次滚轮消息最多滚多少行（超出部分留在累积器里）。
const maxScrollRowsPerEvent = 32

// dataLV 返回承载数据列的那个 LV：walk 的 TableView 内部有 frozen/normal 两个
// SysListView32（无冻结列时 frozen 为 0 宽）。取不到返回 0。
func dataLV() win.HWND {
	for lv := range lvClickProcs {
		hdr := win.HWND(win.SendMessage(lv, win.LVM_GETHEADER, 0, 0))
		if hdr != 0 && win.SendMessage(hdr, win.HDM_GETITEMCOUNT, 0, 0) > 0 {
			return lv
		}
	}
	return 0
}

// scrollLinesBy 用**控件自己的滚动路径**滚 N 行（正=向下），返回实际滚过的行数
// （按顶部行号核对，用于呼叫方判断控件是否吃下了这次滚动）。
//
// 为什么不用 LVM_SCROLL（用户的对照实验是判据）：拖右侧滚动条不掉帧、滚轮滚动
// 就拖影，两者唯一的差别就是滚动路径——拖滚动条走的是控件内部的 WM_VSCROLL
// 滚动（内部状态与 LVS_EX_DOUBLEBUFFER 的离屏缓冲一致），而 LVM_SCROLL 是外部
// 下命令，控件只做「位块搬移旧像素 + 重画新露出的那一条带」，离屏缓冲不跟着
// 搬移，于是新露出的条带反复显示搬移前的旧内容——正是拖影（快滚时连续多帧
// 叠加最明显，停下后整表重画一次即恢复，与录屏现象一致）。
//
// 因此改为按行发 WM_VSCROLL（SB_LINEUP/SB_LINEDOWN）：与拖滚动条完全同一条
// 路径，且依旧整行滚动。
func scrollLinesBy(lv win.HWND, lines int) int {
	if lv == 0 || lines == 0 {
		return 0
	}
	code := uintptr(win.SB_LINEDOWN)
	if lines < 0 {
		code = uintptr(win.SB_LINEUP)
		lines = -lines
	}
	if lines > maxScrollRowsPerEvent {
		lines = maxScrollRowsPerEvent
	}
	before := int32(win.SendMessage(lv, win.LVM_GETTOPINDEX, 0, 0))
	for i := 0; i < lines; i++ {
		win.SendMessage(lv, win.WM_VSCROLL, code, 0)
	}
	after := int32(win.SendMessage(lv, win.LVM_GETTOPINDEX, 0, 0))
	moved := int(after - before)
	if moved < 0 {
		moved = -moved
	}
	return moved
}

// attachListClick 子类化给定的 SysListView32：
//   - onRow：左键单击某行时调用（启动该行）；
//   - onContext：右键时调用（在该行弹出菜单，row<0 表示空白处，subitem=命中的列，
//     lv=触发右键的列表，pt=右键屏幕坐标）；
//   - onLinkAt：Ctrl+左键时调用；命中提示信息列的链接则返回其 URL（非空即已处理，跳过启动）；
//   - onDrop：拖放文件到某行时调用（files=拖入的文件路径列表，行为与资源管理器拖到程序上一致）。
//
// 同时禁用 LVS_EX_LABELTIP：文本被列宽截断时系统会弹原生 tooltip 显示完整文本，
// 与自绘悬停气泡叠加（悬停"变长"）；链接/长提示只需自绘气泡即可。
func attachListClick(lvs []win.HWND, onRow func(row int), onContext func(row, subitem int, lv win.HWND, pt win.POINT), onLinkAt func(lv win.HWND, row, subitem int, px, py int32) string, onDrop func(row int, files []string)) {
	for _, lv := range lvs {
		if lv == 0 {
			continue
		}
		if ex := win.SendMessage(lv, win.LVM_GETEXTENDEDLISTVIEWSTYLE, 0, 0); ex&win.LVS_EX_LABELTIP != 0 {
			win.SendMessage(lv, win.LVM_SETEXTENDEDLISTVIEWSTYLE, 0, ex&^win.LVS_EX_LABELTIP)
		}
		orig := win.SetWindowLongPtr(lv, win.GWLP_WNDPROC, uintptr(lvClickCb))
		lvClickProcs[lv] = &lvClickState{
			origProc:  uintptr(orig),
			onRow:     onRow,
			onContext: onContext,
			onLinkAt:  onLinkAt,
			onDrop:    onDrop,
		}
		// 接受文件拖放：WM_DROPFILES 会发到列表窗口，由 lvClickWndProc 拦截处理
		win.DragAcceptFiles(lv, true)
	}
}

// hitTestRow 返回鼠标当前位置所在的列表行号（不在行上返回 -1）。
func hitTestRow(lv win.HWND) int {
	var pt win.POINT
	if !win.GetCursorPos(&pt) {
		return -1
	}
	cp := pt
	win.ScreenToClient(lv, &cp)
	var hti win.LVHITTESTINFO
	hti.Pt = cp
	return int(int32(win.SendMessage(lv, win.LVM_SUBITEMHITTEST, 0, uintptr(unsafe.Pointer(&hti)))))
}

// hitTestRowSub 返回鼠标当前位置所在的列表行号、子项序号与客户区坐标（不在行上 row=-1）。
func hitTestRowSub(lv win.HWND) (row, subitem int, pt win.POINT) {
	if !win.GetCursorPos(&pt) {
		return -1, -1, pt
	}
	cp := pt
	win.ScreenToClient(lv, &cp)
	var hti win.LVHITTESTINFO
	hti.Pt = cp
	row = int(int32(win.SendMessage(lv, win.LVM_SUBITEMHITTEST, 0, uintptr(unsafe.Pointer(&hti)))))
	subitem = int(hti.ISubItem)
	pt = cp
	return
}

// nmHeaderItem 是 HDN_* 通知携带的 NMHEADER 结构（libs/win 未定义）：
// x64 下 NMHDR 24 字节（Code 后有 4 字节尾部对齐），iItem 紧随其后。
type nmHeaderItem struct {
	Hdr   win.NMHDR
	IItem int32
	_     int32
	Item  uintptr
}

func lvClickWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	st := lvClickProcs[hwnd]
	if st == nil {
		return win.DefWindowProc(hwnd, msg, wp, lp)
	}
	// 我们自己改选中态期间（setListHighlight），吞掉反射过来的 LVN_ITEMCHANGED：
	// walk 收到它就会 copySelectedIndexes，用 SETITEMSTATE(iItem=-1) 把状态
	// 整表拷到另一个列表——实测每次悬停往可见列表打 2 次整表清，于是每次
	// 悬停重画约 9 行；光标从上扫到下时这些大块重画扫过整页 = 整个页面闪。
	// 详见 setListHighlight 的注释。
	if lvSilenceItemChanged && msg == win.LVN_ITEMCHANGED {
		return 0
	}
	// 不擦背景：列表已开 LVS_EX_DOUBLEBUFFER，WM_PAINT 会先把整块客户区
	// （含空白区）画进内存位图再一次上屏；若让 WM_ERASEBKGND 把底色先直接
	// 画到屏幕，输入刷新 / 滚动 / 选中变化时就会闪一下纯底色（开交错行后
	// 尤其明显）。跳过擦除后，唯一一次上屏就是双缓冲的完整重绘。
	// 但「提示信息宽度跟随窗口」的重拉伸以 WM_ERASEBKGND 为触发点（walk
	// 的 lvWndProc 同款），吞掉消息前先执行一次，拖列头时提示信息列才能
	// 实时跟随（未开启时零开销）。
	if msg == win.WM_ERASEBKGND {
		remarkFollowStretch()
		return 1
	}
	// 空列表滚动条压制（前置）：未开「输入框为空时显示全部程序」时启动态
	// 列表为空，SysListView32 会在布局/尺寸评估中自发把横竖滚动条样式位加
	// 回来，某帧画出后表现为闪一下横竖滚动条（宽度明明足够；首帧推迟到布局
	// 落定后的改动让这段期间的加回第一次被画出来）。WM_NCCALCSIZE 先于非
	// 客户区（滚动条）绘制：列表为空 = 必无合法滚动条，先清位再交给原过程；
	// 非空列表不碰，合法的纵向滚动条不受影响。
	if msg == win.WM_NCCALCSIZE && win.SendMessage(hwnd, lvmGetItemCount, 0, 0) == 0 {
		clearEmptyLVScrollbars(hwnd)
	}
	// 文件拖放：自己收集文件并定位落点行后返回 0，不传给原过程
	// （避免 walk/DefWindowProc 再次释放 hDrop）。
	if msg == win.WM_DROPFILES {
		return handleDropFiles(hwnd, wp)
	}
	// 右键菜单：Windows 把 WM_CONTEXTMENU 发给列表控件自身（光标所在窗口）。
	// 按光标位置命中行，row<0 表示点到空白处；菜单由 onContext 用原生 TrackPopupMenu 弹出。
	if msg == win.WM_CONTEXTMENU {
		var pt win.POINT
		if lp != 0 {
			pt.X = win.GET_X_LPARAM(lp)
			pt.Y = win.GET_Y_LPARAM(lp)
		} else {
			win.GetCursorPos(&pt)
		}
		cp := pt
		win.ScreenToClient(hwnd, &cp)
		var hti win.LVHITTESTINFO
		hti.Pt = cp
		row := int(int32(win.SendMessage(hwnd, win.LVM_SUBITEMHITTEST, 0, uintptr(unsafe.Pointer(&hti)))))
		if st.onContext != nil {
			st.onContext(row, int(hti.ISubItem), hwnd, pt)
		}
		return 0 // 自己处理了菜单，避免 walk 再弹默认菜单
	}
	// Shift+滚轮：横向滚动，吃掉消息；普通滚轮交给 walk 原过程（竖向滚动）。
	if msg == win.WM_MOUSEWHEEL {
		// 列表滚动了：内容版本 +1，悬停轮询空闲跳帧时也能感知（见 hoverListVer）。
		hoverListVer.Add(1)
		if int32(win.GetKeyState(win.VK_SHIFT))&0x8000 != 0 {
			delta := int32(int16(uint16(wp >> 16))) // 有符号滚轮增量
			const step = int32(60)                  // 每格滚动像素
			cx := -(delta / 120) * step             // 上滚向左、下滚向右（与水平滚动条方向惯例一致）
			// 只发给承载列的 normal LV，frozen 侧由 walk 的镜像同步
			// （两个都发会滚两倍，见 scrollDataLV）。
			// 注：横向仍用 LVM_SCROLL，与纵向同一类风险（离屏缓冲不跟着搬移）；
			// 目前没收到横向拖影反馈，先不动，若出现按 scrollLinesBy 的
			// WM_HSCROLL 方案改。
			scrollDataLV(int(cx), 0)
			// 横向滚动后序号列随之偏移：立即同步固定序号盖板的 x（与纵向滚动
			// 的同步同款），数字跟随序号列移动而不是叠在滚动后的其他列上。
			if activeCfg != nil && activeCfg.FixedNo {
				fixedNoSyncMain()
			}
			return 0
		}
		// 普通滚轮：改用控件自己的整行滚动路径（见 scrollLinesBy——原先发
		// LVM_SCROLL 会在 LVS_EX_DOUBLEBUFFER 下把旧内容留在新露出的条带里，
		// 即拖影）。只发给承载列的 normal LV，frozen 侧由 walk 的镜像同步。
		if n := lvWheelScrollLines(int32(int16(uint16(wp >> 16)))); n != 0 {
			lv := dataLV()
			if lv == 0 || scrollLinesBy(lv, n) == 0 {
				// 控件没吃下 WM_VSCROLL（例如纵向滚动条没显示）：交回原生滚轮
				// 处理，保证还能滚。
				return win.CallWindowProc(st.origProc, hwnd, msg, wp, lp)
			}
			// 固定序号：滚到列表末尾时最底部数字随可视行数增减，滚完同步一次
			// （其余滚动全程盖板内容不变，签名校验后零提交；见 fixedno.go）
			if activeCfg != nil && activeCfg.FixedNo {
				fixedNoSyncMain()
			}
		}
		return 0
	}
	// 键盘：焦点在列表时窗口内热键 / ESC 同样生效。WM_KEYDOWN/WM_SYSKEYDOWN
	// 只发给焦点窗口（内部 SysListView32），容器（tvWndProc 挂载处）收不到——
	// 这里在列表自身的子类化里拦截，与 leWndProc / mwWndProc 的模式一致。
	// 热键命中直接吞掉消息，不传给 walk 的默认处理（方向键导航等未命中时
	// 照常走原过程，不受影响）。
	if msg == win.WM_KEYDOWN || msg == win.WM_SYSKEYDOWN {
		if keyMsgHotkey(msg, wp, lp) {
			return 0
		}
		// 列表聚焦时 ESC 同样生效（与搜索框/主窗口一致的拦截与吞消息逻辑）。
		if msg == win.WM_KEYDOWN && wp == win.VK_ESCAPE && escKeyFunc != nil {
			if escKeyFunc() {
				return 0
			}
		}
	}
	// 列头拖宽（HDN_ITEMCHANGED，列头是列表的子窗口，通知发给列表）与滚动条
	// 滚动：完成后同步固定序号盖板。同步做窗口操作，放在绘制过程之外避免与
	// 列表绘制争抢（见 fixedno.go）。
	if msg == win.WM_NOTIFY {
		code := (*win.NMHDR)(unsafe.Pointer(lp)).Code
		// 勾选「提示信息宽度跟随窗口」时拒绝拖动提示信息列（最后一列）的
		// 列宽：HDN_BEGINTRACK 返回非零即阻止进入拖宽。
		if activeCfg != nil && activeCfg.RemarkFollow && code == win.HDN_BEGINTRACK {
			if int((*nmHeaderItem)(unsafe.Pointer(lp)).IItem) == tv.Columns().Len()-1 {
				return 1 // 阻止进入拖宽
			}
		}
		ret := win.CallWindowProc(st.origProc, hwnd, msg, wp, lp)
		// 拖动序号/名称列边界：ITEMCHANGING 在拖动过程中连续到达（ITEMCHANGED
		// 在每步变化后也到达），两种都重算「提示信息」列宽实现实时跟随。
		if code == win.HDN_ITEMCHANGED || code == win.HDN_ITEMCHANGING {
			if activeCfg != nil && activeCfg.FixedNo && code == win.HDN_ITEMCHANGED {
				fixedNoSyncMain()
			}
			remarkFollowStretch()
		}
		return ret
	}
	if msg == win.WM_VSCROLL || msg == win.WM_HSCROLL {
		ret := win.CallWindowProc(st.origProc, hwnd, msg, wp, lp)
		if activeCfg != nil && activeCfg.FixedNo {
			fixedNoSyncMain()
		}
		return ret
	}
	// 触控板/横向滚轮的专用消息（0x020E，libs/win 未定义，直接声明）：原生
	// 横向滚动后同样同步固定序号盖板（与上方 WM_HSCROLL 同款）。
	if msg == wmMouseHWheel {
		ret := win.CallWindowProc(st.origProc, hwnd, msg, wp, lp)
		if activeCfg != nil && activeCfg.FixedNo {
			fixedNoSyncMain()
		}
		return ret
	}
	// 先让 walk 原有窗口过程处理（选中、焦点等），再判断是否单击启动
	ret := win.CallWindowProc(st.origProc, hwnd, msg, wp, lp)
	if msg == win.WM_LBUTTONDOWN {
		// 用消息自带坐标做命中测试（而非 GetCursorPos），避免 CallWindowProc
		// 处理后光标/列表内部状态变化导致命中失败。
		x := win.GET_X_LPARAM(lp)
		y := win.GET_Y_LPARAM(lp)
		var hti win.LVHITTESTINFO
		hti.Pt.X = x
		hti.Pt.Y = y
		row := int(int32(win.SendMessage(hwnd, win.LVM_SUBITEMHITTEST, 0, uintptr(unsafe.Pointer(&hti)))))
		sub := int(hti.ISubItem)
		if row >= 0 {
			if sub == 2 && st.onLinkAt != nil && int32(win.GetKeyState(win.VK_CONTROL))&0x8000 != 0 {
				// 提示信息列：仅 Ctrl+点击链接时打开网站，不启动程序
				if url := st.onLinkAt(hwnd, row, sub, x, y); url != "" {
					openURL(url)
				}
			} else if sub == 0 || sub == 1 {
				// 序号列 / 名称列：单击启动该行
				st.onRow(row)
			}
		}
	}
	// 空列表滚动条压制（后置）：控件可能在刚处理的消息里重新加回样式位，
	// 消息处理完再清一次。LVM_GETITEMCOUNT 由本块自己发送，跳过该消息避免
	// 递归重入。
	if msg != lvmGetItemCount && win.SendMessage(hwnd, lvmGetItemCount, 0, 0) == 0 {
		clearEmptyLVScrollbars(hwnd)
	}
	return ret
}

// clearEmptyLVScrollbars 清掉列表的横竖滚动条样式位（幂等；仅在列表为空时
// 由 lvClickWndProc 调用——空列表必无合法滚动条，见其内注释）。
func clearEmptyLVScrollbars(hwnd win.HWND) {
	style := win.GetWindowLong(hwnd, win.GWL_STYLE)
	if style&(win.WS_HSCROLL|win.WS_VSCROLL) != 0 {
		win.SetWindowLong(hwnd, win.GWL_STYLE, int32(uint32(style)&^(uint32(win.WS_HSCROLL|win.WS_VSCROLL))))
	}
}

// handleDropFiles 处理 WM_DROPFILES：取落点、命中行，收集拖入的文件路径后交给 onDrop。
// 必须自行 DragFinish，且不把消息传给原窗口过程（hDrop 只允许释放一次）。
func handleDropFiles(hwnd win.HWND, hDrop uintptr) uintptr {
	st := lvClickProcs[hwnd]
	var files []string
	n := win.DragQueryFile(win.HDROP(hDrop), 0xFFFFFFFF, nil, 0)
	for i := uint(0); i < n; i++ {
		cch := win.DragQueryFile(win.HDROP(hDrop), i, nil, 0)
		buf := make([]uint16, cch+1)
		win.DragQueryFile(win.HDROP(hDrop), i, &buf[0], cch+1)
		files = append(files, windows.UTF16ToString(buf))
	}
	row := -1
	var pt win.POINT
	if r, _, _ := dragQueryPoint.Call(hDrop, uintptr(unsafe.Pointer(&pt))); r != 0 {
		// DragQueryPoint 返回的是客户区坐标（BOOL 表示是否落在客户区内），直接喂给命中测试
		var hti win.LVHITTESTINFO
		hti.Pt = pt
		row = int(int32(win.SendMessage(hwnd, win.LVM_SUBITEMHITTEST, 0, uintptr(unsafe.Pointer(&hti)))))
	}
	win.DragFinish(win.HDROP(hDrop))
	if row >= 0 && st != nil && st.onDrop != nil && len(files) > 0 {
		st.onDrop(row, files)
	}
	return 0
}

// setHoverFont 更换气泡绘制用的字体（跟随主界面字号/字体设置）。
// makeHFONT 每次新建 HFONT，替换前须释放旧值（库存对象 DEFAULT_GUI_FONT
// 由系统所有、不可删除）。
func setHoverFont(f win.HFONT) {
	if f == 0 || f == hoverFont {
		return
	}
	if hoverFont != 0 && hoverFont != win.HFONT(win.GetStockObject(win.DEFAULT_GUI_FONT)) {
		win.DeleteObject(win.HGDIOBJ(hoverFont))
	}
	hoverFont = f
}

// makeHFONT 用 win32 CreateFontIndirect 按「字体名+字号+dpi」造一个 HFONT，
// 与 walk 的 createForDPI 用同一套 MulDiv 计算，保证气泡字号和主界面一致。
func makeHFONT(name string, size, dpi int) win.HFONT {
	var lf win.LOGFONT
	rn := []rune(name)
	for i := 0; i < len(rn) && i < win.LF_FACESIZE-1; i++ {
		lf.LfFaceName[i] = uint16(rn[i])
	}
	if dpi <= 0 {
		dpi = 96
	}
	lf.LfHeight = -win.MulDiv(int32(size), int32(dpi), 72) // 与 walk 一致
	lf.LfWeight = 400                                      // FW_NORMAL
	lf.LfCharSet = 1                                       // DEFAULT_CHARSET
	return win.CreateFontIndirect(&lf)
}

// ---------------------------------------------------------------------------
// 提示信息里的链接：解析 + 蓝色绘制 + Ctrl+左键打开
// ---------------------------------------------------------------------------

// linkSpan 是链接在「显示文本」中的 rune 区间 [start, end)（<> 已去除）。
type linkSpan struct {
	start, end int
}

// parseTip 把提示文本里的 <链接> 解析出来：
//   - disp：去除 <> 后的纯显示文本（链接只留内容本体）；
//   - links：每个链接在 disp 中的 rune 区间（用于绘制蓝色）；
//   - urls：每个链接的内容文本（不含 <>，已去首尾空格），按顺序；点击/右键时取用。
//
// 链接判定：被 <> 包裹，且内容去掉首尾空格后「含 .」且点不在开头/结尾
// （如 <qq.com>；<qq.com.>、<qq.com. >、<.qq.com>、< .qq.com> 不是链接）。
// 其它 <> 原样保留。
func parseTip(tip string) (disp string, links []linkSpan, urls []string) {
	src := []rune(tip)
	n := len(src)
	var out []rune
	for i := 0; i < n; i++ {
		if src[i] == '<' {
			end := -1
			for j := i + 1; j < n; j++ {
				if src[j] == '>' {
					end = j
					break
				}
			}
			if end != -1 {
				inner := string(src[i+1 : end])
				// 链接判定：<> 包裹的内容去掉首尾空格后，含「.」且点不在开头/结尾。
				// 例如 <qq.com> 是链接；<qq.com.>、<qq.com. >、<.qq.com>、< .qq.com> 不是。
				trimmed := strings.TrimSpace(inner)
				tr := []rune(trimmed)
				if len(tr) > 0 && strings.Contains(trimmed, ".") &&
					tr[0] != '.' && tr[len(tr)-1] != '.' {
					start := len(out)
					out = append(out, tr...)
					links = append(links, linkSpan{start, len(out)})
					urls = append(urls, trimmed)
					i = end
					continue
				}
			}
		}
		out = append(out, src[i])
	}
	return string(out), links, urls
}

// firstLink 返回提示文本里第一个链接的 URL（不含 <>），没有则返回 ""。
func firstLink(tip string) string {
	_, _, urls := parseTip(tip)
	if len(urls) == 0 {
		return ""
	}
	return urls[0]
}

// buttonTip 返回按钮提示文本的解析结果，缓存于按钮上（Tip 在按钮加载后不变；
// 列表 NM_CUSTOMDRAW 每格每帧都会调用，缓存避免反复 parseTip 的 rune 转换
// 与子串扫描；热重载换新按钮对象自动失效）。只在 UI 线程读写。
func buttonTip(b *Button) (string, []linkSpan, []string) {
	if !b.tipParsed {
		b.tipDisp, b.tipLinks, b.tipURLs = parseTip(b.Tip)
		b.tipParsed = true
	}
	return b.tipDisp, b.tipLinks, b.tipURLs
}

// tipGlyph 是气泡文本排版后的一个绘制单元：单字符或整段链接，位置已定。
// u16 是预编码的 UTF-16（重绘零分配）；code 决定颜色（0=默认 1=链接 2=标记橙）。
type tipGlyph struct {
	x, y int32
	u16  []uint16
	code int
}

// 气泡排版缓存：测量（GetTextExtentPoint32 逐字符）只在键变化时做一次，
// 同行内移动触发的 SetWindowPos 重绘直接复用（见 tipLayoutCached）。
// 键含文本/字体/标记行与子串；颜色不参与键（glyph 只存颜色代号，绘制时
// 取当前主题色，切主题后重绘自动用新色）。全部在 UI 线程访问，无需加锁。
var (
	tipGlyphCache   []tipGlyph
	tipGlyphKeyText string
	tipGlyphKeyFont win.HFONT
	tipGlyphKeyLine int
	tipGlyphKeyMark string
	tipGlyphCacheW  int
	tipGlyphCacheH  int
)

// tipLayout 用与旧逐字符算法完全一致的测量与换行逻辑（支持中文按字换行、
// 链接整段处理避免断链；软换行不改变逻辑行号，标记只按 \n 分行判定），
// 一次性产出可绘制 glyph 列表与内容尺寸 (w,h)。宽度以 0 为原点。
func tipLayout(hdc win.HDC, maxWidth int, disp string, links []linkSpan, evLine int, evMark string) (glyphs []tipGlyph, w, h int) {
	var tm win.TEXTMETRIC
	win.GetTextMetrics(hdc, &tm)
	lineH := int(tm.TmHeight) + int(tm.TmExternalLeading)
	if lineH <= 0 {
		lineH = 16
	}
	runes := []rune(disp)
	n := len(runes)
	evMarkRunes := []rune(evMark)
	// markRange 返回从 runes[from] 开始的当前逻辑行内 evMark 的全局索引区间
	// （-1,0 表示本行没有标记）。仅当 evLine 命中时使用。
	markRange := func(from int) (int, int) {
		if len(evMarkRunes) == 0 {
			return -1, 0
		}
		for j := from; j < n; j++ {
			if runes[j] == '\n' {
				break
			}
			if j+len(evMarkRunes) <= n {
				ok := true
				for k, mr := range evMarkRunes {
					if runes[j+k] != mr {
						ok = false
						break
					}
				}
				if ok {
					return j, j + len(evMarkRunes)
				}
			}
		}
		return -1, 0
	}
	// linkEndAt 返回 i 是否为某链接起点，并返回该链接终点（不含）。
	linkEndAt := func(i int) (int, bool) {
		for _, s := range links {
			if i == s.start {
				return s.end, true
			}
		}
		return 0, false
	}
	x, y := 0, 0
	maxW, lines := 0, 1
	curLine := 0
	markStart, markEnd := -1, 0
	if evLine == 0 {
		markStart, markEnd = markRange(0)
	}
	// wrap 软换行：记最大行宽、回到行首（与 measureRichTip 的尺寸语义一致）。
	wrap := func() {
		if x > maxW {
			maxW = x
		}
		x = 0
		y += lineH
		lines++
	}
	for i := 0; i < n; i++ {
		if runes[i] == '\n' {
			wrap()
			curLine++
			markStart, markEnd = -1, 0
			if curLine == evLine {
				markStart, markEnd = markRange(i + 1)
			}
			continue
		}
		if end, ok := linkEndAt(i); ok {
			seg := string(runes[i:end])
			var sz win.SIZE
			win.GetTextExtentPoint32(hdc, syscall.StringToUTF16Ptr(seg), int32(utf16UnitLen(seg)), &sz)
			if x+int(sz.CX) > maxWidth && x > 0 {
				wrap()
			}
			glyphs = append(glyphs, tipGlyph{x: int32(x), y: int32(y), u16: utf16.Encode([]rune(seg)), code: 1})
			x += int(sz.CX)
			i = end - 1 // for 循环末尾会 +1
			continue
		}
		r := runes[i]
		// 单 rune → UTF-16（辅助平面字符占 2 单元；旧逐字符代码对这类字符
		// 传 cch=1 会量错/画残，这里按实际单元数处理）。
		var ru16 [2]uint16
		cnt := 1
		if r < 0x10000 {
			ru16[0] = uint16(r)
		} else {
			r1, r2 := utf16.EncodeRune(r)
			ru16[0], ru16[1] = uint16(r1), uint16(r2)
			cnt = 2
		}
		var sz win.SIZE
		win.GetTextExtentPoint32(hdc, &ru16[0], int32(cnt), &sz)
		if x+int(sz.CX) > maxWidth && x > 0 {
			wrap()
		}
		code := 0
		if i >= markStart && i < markEnd {
			code = 2 // 标记橙（evTextColor）
		}
		g := tipGlyph{x: int32(x), y: int32(y), code: code}
		g.u16 = append(g.u16, ru16[:cnt]...)
		glyphs = append(glyphs, g)
		x += int(sz.CX)
	}
	if x > maxW {
		maxW = x
	}
	return glyphs, maxW, lines * lineH
}

// tipLayoutCached 返回 (glyphs, w, h)：键未变直接复用缓存，否则重算并更新。
// 宽度满足性：排版在宽度 ≥ 实际行宽时结果不变（不会再产生换行），故新的
// maxWidth ≥ 缓存布局的实际宽度即可复用（show 用 486 测、绘制用实际客户区
// 宽度，两者结果必然一致）。
func tipLayoutCached(hdc win.HDC, maxWidth int, disp string, links []linkSpan, evLine int, evMark string) ([]tipGlyph, int, int) {
	if tipGlyphCache != nil && tipGlyphKeyText == disp &&
		tipGlyphKeyFont == hoverFont && tipGlyphKeyLine == evLine && tipGlyphKeyMark == evMark &&
		maxWidth >= tipGlyphCacheW {
		return tipGlyphCache, tipGlyphCacheW, tipGlyphCacheH
	}
	glyphs, w, h := tipLayout(hdc, maxWidth, disp, links, evLine, evMark)
	tipGlyphCache = glyphs
	tipGlyphKeyText = disp
	tipGlyphKeyFont = hoverFont
	tipGlyphKeyLine = evLine
	tipGlyphKeyMark = evMark
	tipGlyphCacheW = w
	tipGlyphCacheH = h
	return glyphs, w, h
}

// drawRichTip 在自绘气泡里绘制排版好的文本（排版见 tipLayout/tipLayoutCached）：
// 链接用 linkColor（不含 <>）、标记区间用 evTextColor，其余 defColor。
// 测量在 tipLayoutCached 内按需做一次，重绘只做 TextOut，同行内鼠标移动
// 触发的逐帧重绘不再有逐字符测量开销。
func drawRichTip(hdc win.HDC, rc win.RECT, disp string, links []linkSpan, defColor, linkColor win.COLORREF, evLine int, evMark string) {
	glyphs, _, _ := tipLayoutCached(hdc, int(rc.Right-rc.Left), disp, links, evLine, evMark)
	for _, g := range glyphs {
		switch g.code {
		case 1:
			win.SetTextColor(hdc, linkColor)
		case 2:
			win.SetTextColor(hdc, evTextColor)
		default:
			win.SetTextColor(hdc, defColor)
		}
		win.TextOut(hdc, int32(rc.Left)+g.x, int32(rc.Top)+g.y, &g.u16[0], int32(len(g.u16)))
	}
}

// ---------------------------------------------------------------------------
// 提示信息列自绘：链接渲染为蓝色（去 <>），其余文字用 walk 在该阶段设好的前景色。
//
// 列表体的 NM_CUSTOMDRAW 通知发往「容器」（TableView），而非列表自身，
// 所以这里子类化容器来拦截子项绘制阶段；列表自身的子类（lvClickWndProc）
// 只负责 Ctrl+左键的链接命中测试。
// ---------------------------------------------------------------------------

const tipPadX = 2 // 单元格文字相对 label 矩形左缘的内边距（绘制与命中测试共用，保证一致）

// utf16UnitLen 返回 s 编码为 UTF-16 后的码元数。GetTextExtentPoint32W /
// TextOutW 的 cch 参数按 UTF-16 码元计数，不是 rune 数：BMP 字符（≤0xFFFF）
// 1 个码元、辅助平面字符（如 𰻝 U+30EDD，4 字节 UTF-8）2 个码元。
// 直接用 len([]rune(s)) 会对辅助平面字符少算一半，导致测量/绘制残缺。
func utf16UnitLen(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 && r <= 0x10FFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// tipSeg 是提示信息单元格里的一段文字（普通文本或链接），x 为起点像素（相对列表客户区）。
type tipSeg struct {
	link    bool
	text    string
	x       int32
	w       int32
	linkIdx int // link==true 时对应 urls 的下标
}

// tipSegmentsIn 用给定 hdc（列表的 NM_CUSTOMDRAW 通知 DC，绘制热路径免去
// 每格 GetDC/ReleaseDC）量出每段文字的像素位置（含链接区间），供绘制与
// 命中测试共用，保证「画在哪里、点哪里」完全一致。rc 为子项的 label 矩形。
func tipSegmentsIn(hdc win.HDC, lv win.HWND, disp string, links []linkSpan, rc win.RECT) (segs []tipSeg, yTop, lineH int32) {
	font := win.HFONT(win.SendMessage(lv, win.WM_GETFONT, 0, 0))
	old := win.HGDIOBJ(0)
	if font != 0 {
		old = win.SelectObject(hdc, win.HGDIOBJ(font))
	}
	defer func() {
		if old != 0 {
			win.SelectObject(hdc, old)
		}
	}()
	var tm win.TEXTMETRIC
	win.GetTextMetrics(hdc, &tm)
	lineH = int32(tm.TmHeight) + int32(tm.TmExternalLeading)
	if lineH <= 0 {
		lineH = 16
	}
	cellH := rc.Bottom - rc.Top
	if cellH < lineH {
		cellH = lineH
	}
	yTop = rc.Top + (cellH-lineH)/2
	runes := []rune(disp)
	n := len(runes)
	x := rc.Left + tipPadX
	linkEndAt := func(i int) (int, bool) {
		for _, s := range links {
			if i == s.start {
				return s.end, true
			}
		}
		return 0, false
	}
	var buf []rune
	li := 0
	flush := func() {
		if len(buf) == 0 {
			return
		}
		t := string(buf)
		var sz win.SIZE
		win.GetTextExtentPoint32(hdc, syscall.StringToUTF16Ptr(t), int32(utf16UnitLen(t)), &sz)
		segs = append(segs, tipSeg{link: false, text: t, x: x, w: sz.CX, linkIdx: -1})
		x += sz.CX
		buf = buf[:0]
	}
	for i := 0; i < n; i++ {
		if end, ok := linkEndAt(i); ok {
			flush()
			seg := string(runes[i:end])
			var sz win.SIZE
			win.GetTextExtentPoint32(hdc, syscall.StringToUTF16Ptr(seg), int32(utf16UnitLen(seg)), &sz)
			segs = append(segs, tipSeg{link: true, text: seg, x: x, w: sz.CX, linkIdx: li})
			li++
			x += sz.CX
			i = end - 1
			continue
		}
		buf = append(buf, runes[i])
	}
	flush()
	return segs, yTop, lineH
}

// tipSegments 是 tipSegmentsIn 的便捷包装：自行 GetDC/ReleaseDC（命中测试等
// 非绘制热路径用；绘制热路径直接传 NM_CUSTOMDRAW 的通知 DC）。
func tipSegments(lv win.HWND, disp string, links []linkSpan, rc win.RECT) (segs []tipSeg, yTop, lineH int32) {
	hdc := win.GetDC(lv)
	defer win.ReleaseDC(lv, hdc)
	return tipSegmentsIn(hdc, lv, disp, links, rc)
}

// drawTipCell 自绘提示信息子项：不涂背景（行背景已由 walk 在 item pre-paint
// 阶段画好），逐段画文字，链接段用链接色。调用方随后应返回 CDRF_SKIPDEFAULT
// 跳过默认绘制。

// drawNoCell 自绘序号列（第 0 列）的数字。
// 原生 SysListView32 的第一列不支持 LVCFMT_RIGHT（walk 的 AlignFar 对第 0 列
// 不生效、数字始终靠左），这里自绘实现右对齐：数字贴列右缘、垂直居中，
// 拖动列宽时位置跟随变化。只画文字、不涂背景——行背景（选中/深色/交错行）
// 已由 walk 在 item pre-paint 阶段画好，ClrTextBk 与实际背景色并不总一致，
// 再填充会产生色块；文字色用 walk 设好的（含选中/深色主题），与列表一致。
func drawNoCell(hdc win.HDC, lv win.HWND, row int, fg win.COLORREF) {
	var rc win.RECT
	rc.Top = 0               // 子项序号（第 0 列）
	rc.Left = win.LVIR_LABEL // 取 label 区域矩形
	win.SendMessage(lv, win.LVM_GETSUBITEMRECT, uintptr(row), uintptr(unsafe.Pointer(&rc)))

	font := win.HFONT(win.SendMessage(lv, win.WM_GETFONT, 0, 0))
	old := win.HGDIOBJ(0)
	if font != 0 {
		old = win.SelectObject(hdc, win.HGDIOBJ(font))
	}
	win.SetBkMode(hdc, win.TRANSPARENT)
	win.SetTextColor(hdc, fg)

	// 序号：从 1 起按数据行号递增（跟随结果项滚动）。「固定序号」开启时本函数
	// 不再被调用（容器过程改走 fixedNoOverlaySync，数字画在列表外的盖板上，
	// 见 fixedno.go——列表内数字要跟滚动位块传输赛跑，是闪烁的根源）。
	text := strconv.Itoa(row + 1)
	var sz win.SIZE
	win.GetTextExtentPoint32(hdc, syscall.StringToUTF16Ptr(text), int32(len(text)), &sz)
	// 右对齐：贴列右缘（留 6px 边距），垂直居中。
	x := rc.Right - int32(sz.CX) - 6
	y := rc.Top + (rc.Bottom-rc.Top-int32(sz.CY))/2
	win.TextOut(hdc, x, y, syscall.StringToUTF16Ptr(text), int32(len(text)))

	if old != 0 {
		win.SelectObject(hdc, old)
	}
}

func drawTipCell(hdc win.HDC, lv win.HWND, rc win.RECT, disp string, links []linkSpan,
	defColor, linkColor win.COLORREF) {
	// 不涂背景：行背景（选中/深色/交错行）已由 walk 在 item pre-paint 阶段画好，
	// ClrTextBk 与实际背景色并不总一致，填充会产生色块（与 drawNoCell 同理）。
	// hdc 是 NM_CUSTOMDRAW 的通知 DC：直接测量+绘制，免去每格 GetDC。
	segs, yTop, _ := tipSegmentsIn(hdc, lv, disp, links, rc)
	font := win.HFONT(win.SendMessage(lv, win.WM_GETFONT, 0, 0))
	old := win.HGDIOBJ(0)
	if font != 0 {
		old = win.SelectObject(hdc, win.HGDIOBJ(font))
	}
	win.SetBkMode(hdc, win.TRANSPARENT)
	for _, s := range segs {
		if s.link {
			win.SetTextColor(hdc, linkColor)
		} else {
			win.SetTextColor(hdc, defColor)
		}
		win.TextOut(hdc, s.x, yTop, syscall.StringToUTF16Ptr(s.text), int32(utf16UnitLen(s.text)))
	}
	if old != 0 {
		win.SelectObject(hdc, old)
	}
}

// tipLinkAt 判断点 (px,py) 是否落在提示信息单元格的某个链接上；是则返回该链接 URL。
// 用于 Ctrl+左键点击提示信息列的链接时打开网站。
func tipLinkAt(lv win.HWND, disp string, links []linkSpan, rc win.RECT, urls []string, px, py int32) string {
	if len(links) == 0 {
		return ""
	}
	segs, yTop, lineH := tipSegments(lv, disp, links, rc)
	if py < yTop || py > yTop+lineH {
		return ""
	}
	for _, s := range segs {
		if s.link && px >= s.x && px <= s.x+s.w {
			if s.linkIdx >= 0 && s.linkIdx < len(urls) {
				return urls[s.linkIdx]
			}
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// 悬停高亮（选中态）写入
//
// 光标在列表内外来回移动 / 从上扫到下时整个列表页面闪烁，四个必须避开的坑
// （前三个是抖动，第 4 个才是「整页闪」的真正元凶，实测每次悬停重画约 9 行）：
//
//  1. 只写「有列」的那个列表。walk 的 TableView 内部有两个 SysListView32：
//     零列的 frozen（不可见，实测宽 0）+ 承载列的 normal。两侧都写会让 frozen
//     侧触发下面 2 的自动滚动，再经 walk 的 LVN_BEGINSCROLL 以「Dy × 行高」
//     镜像回可见列表（tableview.go：LVM_SCROLL(0, Dy*rowH)）。
//  2. SETITEMSTATE 带 LVIS_FOCUSED 会把半露行自动滚进可视区（MSDN）。半露行
//     （首/末行被切一半）因此只设 SELECTED，滚动不再发生；保险起见仍保留
//     【像素级】回位——列表可能因拖动滚动条等原因落在半行位置，按「行高 ×
//     顶部行差」回位会偏一截。
//  3. 别用 SETITEMSTATE(iItem=-1) 全清，那会让整表失效重画。
//  4. 改选中态期间吞掉 LVN_ITEMCHANGED（lvSilenceItemChanged）。否则 walk 会
//     copySelectedIndexes，把一个列表的状态整表拷到另一个（tableview.go:
//     2391 / 1445），形成 normal → frozen → normal 的来回拷贝：可见列表每次
//     悬停被整表清 2 次，重画约 9 行。光标扫过全表时这些大块重画扫过整页。
//     （只做 1 不够，walk 会从 frozen 绕回来再打一次可见列表。）
// ---------------------------------------------------------------------------

const lvStateBoth = win.LVIS_SELECTED | win.LVIS_FOCUSED

// lvSilenceItemChanged 在我们自己改选中态期间置位：walk 的 TableView 一收到
// LVN_ITEMCHANGED 就会 copySelectedIndexes，用 SETITEMSTATE(iItem=-1) 把状态
// 整表拷到另一个列表（tableview.go:2391 / 1445）。对两个列表都写的后果是：
// normal → frozen → normal，可见列表每次悬停被整表清 2 次，重画约 9 行。
// 光标从上扫到下，这些大块重画连续扫过整页，就是「整个页面闪」。
// 置位期间吞掉该通知，walk 不再拷贝，可见列表只剩我们失效的两行需要重画。
var lvSilenceItemChanged bool

// highlightListViews 从 findListViews 的结果里挑出真正承载列的可见列表
// （判据与 fixedNoSyncMain 一致：列头有项）。一个都没识别到时原样返回，
// 退化为旧行为，保证功能不丢。
func highlightListViews(lvs []win.HWND) []win.HWND {
	var out []win.HWND
	for _, lv := range lvs {
		hdr := win.HWND(win.SendMessage(lv, win.LVM_GETHEADER, 0, 0))
		if hdr != 0 && win.SendMessage(hdr, win.HDM_GETITEMCOUNT, 0, 0) > 0 {
			out = append(out, lv)
		}
	}
	if len(out) == 0 {
		return lvs
	}
	return out
}

// lvItemTopY 指定行的像素顶边（相对客户区）。自动滚动的回位必须前后两次测量
// 【同一行】取差值：列表停在半行位置时行号差值量不出那半行；
// 而前后各取一次「当时的顶部行」会在自动滚动改了顶部行后量到两个不同的行，
// 差值毫无意义（comctl32 对任意合法行号都能算出矩形，不要求该行可见）。
func lvItemTopY(lv win.HWND, item int32) (int32, bool) {
	if item < 0 {
		return 0, false
	}
	var rc win.RECT
	rc.Left = win.LVIR_BOUNDS
	if win.SendMessage(lv, win.LVM_GETITEMRECT, uintptr(item), uintptr(unsafe.Pointer(&rc))) == 0 {
		return 0, false
	}
	return rc.Top, true
}

// lvRowFullyVisible 判断行是否完整落在「行区」内（行区顶 = 列头底）。
// 量不到时返回 true，即保守地沿用旧行为。
func lvRowFullyVisible(lv win.HWND, row int) bool {
	var rc win.RECT
	rc.Left = win.LVIR_BOUNDS
	if win.SendMessage(lv, win.LVM_GETITEMRECT, uintptr(row), uintptr(unsafe.Pointer(&rc))) == 0 {
		return true
	}
	var cli win.RECT
	if !win.GetClientRect(lv, &cli) {
		return true
	}
	var top int32
	if hdr := win.HWND(win.SendMessage(lv, win.LVM_GETHEADER, 0, 0)); hdr != 0 {
		var hr win.RECT
		if win.GetWindowRect(hdr, &hr) {
			top = hr.Bottom - hr.Top
		}
	}
	return rc.Top >= top && rc.Bottom <= cli.Bottom
}

// setListHighlight 只高亮指定行。
//
// 半露行（首/末行被切一半）只设 LVIS_SELECTED，不设 LVIS_FOCUSED：
// SETITEMSTATE 带 LVIS_FOCUSED 会把半露行自动滚进可视区（MSDN 写明），
// comctl32 为此整表重画一次，回位再整表重画一次——实测正常行只重画
// 94px（两行），触发自动滚动的行重画 655px（整页）。两帧内容错开一个行高，
// 就是「整个列表页面闪烁」。从搜索框/状态栏进出时落点恰好是那半露的首/末行，
// 所以只有这个手势会闪。半露行不设 FOCUSED 后滚动不再发生，也就没有整页重画。
//
// 保险起见仍保留像素级回位（万一还有别的原因触发滚动），且整段操作关掉重绘：
// 即使真滚了，中间那帧也不会被画出来。
func setListHighlight(lv win.HWND, row int) {
	if lv == 0 || row < 0 {
		return
	}
	want := uint32(win.LVIS_SELECTED)
	if lvRowFullyVisible(lv, row) {
		want |= win.LVIS_FOCUSED
	}
	// 已是这一行：直接返回。光标在列表内外来回移动时不再反复「清 + 设 + 回位」。
	if win.SendMessage(lv, win.LVM_GETSELECTEDCOUNT, 0, 0) == 1 &&
		uint32(win.SendMessage(lv, win.LVM_GETITEMSTATE, uintptr(row), uintptr(want)))&want == want {
		return
	}
	top := int32(win.SendMessage(lv, win.LVM_GETTOPINDEX, 0, 0))
	yBefore, ok := lvItemTopY(lv, top)
	nextRow := int32(win.SendMessage(lv, win.LVM_GETNEXTITEM, ^uintptr(0), win.LVNI_SELECTED))

	// 吞掉 LVN_ITEMCHANGED：阻断 walk 的整表状态拷贝（见变量注释）
	lvSilenceItemChanged = true
	defer func() { lvSilenceItemChanged = false }()

	win.SendMessage(lv, win.WM_SETREDRAW, 0, 0) // 关重绘：中间帧不上屏
	// 只清旧的选中行：iItem=-1 全清会让整表失效重画（悬停行变化频繁，代价高）。
	clearListHighlightExcept(lv, row)
	var s win.LVITEM
	s.StateMask = lvStateBoth
	s.State = want
	win.SendMessage(lv, win.LVM_SETITEMSTATE, uintptr(row), uintptr(unsafe.Pointer(&s)))
	// 按像素回位：LVM_SCROLL 正值为「向下滚」= 内容上移 = 行的 y 减小，
	// 所以 y 增大多少就回滚多少（与旧的 (before-after)*rowH 在整数行时同值）。
	scrolled := false
	if ok {
		if yAfter, ok2 := lvItemTopY(lv, top); ok2 && yAfter != yBefore {
			win.SendMessage(lv, win.LVM_SCROLL, 0, uintptr(yAfter-yBefore))
			scrolled = true
		}
	}
	win.SendMessage(lv, win.WM_SETREDRAW, 1, 0) // 恢复重绘（不自动失效）

	// 回位是否被首尾夹住：夹住时位置回不去，画面确实整体错位，只能整表失效；
	// 回正了就只失效改动的两行。整表失效在双缓冲下会整页重画一次，那正是
	// 「第一个/最后一个（半露行）还在闪」的原因——滚动本身没关系，整页重画才有。
	exact := true
	if scrolled {
		y2, ok3 := lvItemTopY(lv, top)
		exact = ok3 && y2 == yBefore
	}
	// 关重绘期间的变化不会自动失效，这里补失效真正改动的两行。
	if scrolled && !exact {
		win.InvalidateRect(lv, nil, false)
		if activeCfg != nil && activeCfg.FixedNo {
			fixedNoSyncMain() // 固定序号盖板按滚动位置算可视槽位
		}
		return
	}
	invalidateLVRows(lv, []int{int(nextRow), row})
}

// invalidateLVRows 只失效给定行（行号 <0 跳过），避免整表重画。
func invalidateLVRows(lv win.HWND, rows []int) {
	for _, r := range rows {
		if r < 0 {
			continue
		}
		var rc win.RECT
		rc.Left = win.LVIR_BOUNDS
		if win.SendMessage(lv, win.LVM_GETITEMRECT, uintptr(r), uintptr(unsafe.Pointer(&rc))) == 0 {
			continue
		}
		win.InvalidateRect(lv, &rc, false)
	}
}

// clearListHighlightExcept 清掉除 keep 之外所有行的选中/焦点态：逐项清，
// 不让整表失效重画。仍有多个选中残留（walk 多选态）时才退化成全清。
func clearListHighlightExcept(lv win.HWND, keep int) {
	if lv == 0 {
		return
	}
	var s win.LVITEM
	s.StateMask = lvStateBoth
	s.State = 0
	cleared := 0
	// wParam = 起始项，从 -1 开始表示从表头找起；找到后以该项为起点继续往后找。
	for j := int32(-1); ; {
		j = int32(win.SendMessage(lv, win.LVM_GETNEXTITEM, uintptr(j), win.LVNI_SELECTED))
		if j < 0 {
			break
		}
		if int(j) == keep {
			continue // 跳过目标行，搜索从其之后继续（不会死循环）
		}
		win.SendMessage(lv, win.LVM_SETITEMSTATE, uintptr(j), uintptr(unsafe.Pointer(&s)))
		cleared++
	}
	if cleared > 0 && win.SendMessage(lv, win.LVM_GETSELECTEDCOUNT, 0, 0) > 1 {
		win.SendMessage(lv, win.LVM_SETITEMSTATE, ^uintptr(0), uintptr(unsafe.Pointer(&s)))
	}
}

// clearListHighlight 清除全部行的选中/焦点态（热键启动闪烁的“暗”半拍用）。
// 全清是刻意的：闪烁要的就是整行变暗，且清除态不会触发自动滚动，无需回位。
func clearListHighlight(lv win.HWND) {
	if lv == 0 {
		return
	}
	var s win.LVITEM
	s.StateMask = lvStateBoth
	s.State = 0
	win.SendMessage(lv, win.LVM_SETITEMSTATE, ^uintptr(0), uintptr(unsafe.Pointer(&s)))
}

// InvalidateList 强制重绘内部列表（解决 walk 用 LVSICF_NOINVALIDATEALL 设空模型后旧行残留）。
func (h *hoverTip) InvalidateList() {
	if h == nil {
		return
	}
	for _, lv := range h.lvs {
		win.InvalidateRect(lv, nil, true)
	}
}

// ---------------------------------------------------------------------------
// 提示信息列自绘：子类化 TableView 容器，拦截列表体 NM_CUSTOMDRAW 的子项绘制阶段。
// ---------------------------------------------------------------------------

type tipDrawState struct {
	origProc uintptr
	btnOf    func(row int) *Button // 行的按钮对象（tip 解析结果缓存在按钮上，见 buttonTip）
	deadOf   func(row int) bool
	evOf     func(row int) bool
}

var (
	tipDrawStates = map[win.HWND]*tipDrawState{}
	tipDrawCb     = syscall.NewCallback(containerWndProc)
)

// attachContainerDraw 子类化 TableView 容器，使提示信息列的链接渲染成蓝色。
// btnOf 返回指定行的按钮对象（nil 表示越界）；返回空 Tip 的行无需特殊处理。
// deadOf 返回指定行是否为死链（目标已丢失），死链行的名称/提示信息列文字置灰。
// evOf 返回指定行是否为 Everything 候补结果（见 everything.go），
// 候补行的名称/提示信息列文字用橙色 evTextColor 区分。
func attachContainerDraw(tv *walk.TableView, btnOf func(row int) *Button, deadOf func(row int) bool, evOf func(row int) bool) {
	if tv == nil {
		return
	}
	hwnd := tv.Handle()
	if st, ok := tipDrawStates[hwnd]; ok {
		st.btnOf = btnOf // 已子类化，仅刷新回调（filtered 重建后）
		st.deadOf = deadOf
		st.evOf = evOf
		return
	}
	orig := win.SetWindowLongPtr(hwnd, win.GWLP_WNDPROC, uintptr(tipDrawCb))
	tipDrawStates[hwnd] = &tipDrawState{origProc: orig, btnOf: btnOf, deadOf: deadOf, evOf: evOf}
}

func containerWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	st := tipDrawStates[hwnd]
	if st == nil {
		return win.DefWindowProc(hwnd, msg, wp, lp)
	}
	// 尺寸变化：布局移动了内部列表，同步固定序号盖板几何（见 fixedno.go），
	// 并按需重算「提示信息宽度跟随窗口」的列宽。
	if msg == win.WM_SIZE {
		ret := win.CallWindowProc(st.origProc, hwnd, msg, wp, lp)
		if activeCfg != nil && activeCfg.FixedNo {
			fixedNoSyncMain()
		}
		remarkFollowStretch()
		return ret
	}
	// 窗口/列表尺寸变化的主路径：walk 在本消息处理里 updateLVSizes 重排
	// 内部两个 LV（tableview.go），原过程返回后几何已是最新，立即同步盖板。
	// 缺此钩子时（上面的 WM_SIZE 收不到），拉窗口后盖板停在旧几何——拉长
	// 后下方行没有序号，重开窗口才恢复。
	if msg == win.WM_WINDOWPOSCHANGED {
		ret := win.CallWindowProc(st.origProc, hwnd, msg, wp, lp)
		if activeCfg != nil && activeCfg.FixedNo {
			fixedNoSyncMain()
		}
		remarkFollowStretch()
		return ret
	}
	if msg == win.WM_NOTIFY {
		nm := (*win.NMHDR)(unsafe.Pointer(lp))
		// 同上：我们改选中态期间吞掉 LVN_ITEMCHANGED，阻断 walk 的整表状态拷贝。
		// 本过程装在容器上、先于 walk 的分发，所以这里拦得住。
		if lvSilenceItemChanged && nm.Code == win.LVN_ITEMCHANGED {
			return 0
		}
		// 仅处理列表体（SysListView32）的自定义绘制；表头交给 walk 原过程。
		if nm.Code == win.NM_CUSTOMDRAW && nm.HwndFrom != 0 &&
			windowClassName(nm.HwndFrom) == "SysListView32" {
			nmlvcd := (*win.NMLVCUSTOMDRAW)(unsafe.Pointer(lp))
			// 子项绘制阶段：0 = 序号列（自绘右对齐），1 = 名称列，2 = 提示信息列（链接自绘）。
			if nmlvcd.Nmcd.DwDrawStage == (win.CDDS_ITEMPREPAINT | win.CDDS_SUBITEM) {
				// 死链行：名称/提示信息两列文字无条件置灰（序号列与图标保持不变）。
				// 注意不能「选中时不置灰」：本应用的悬停/搜索会自动选中行
				// （setListHighlight / SetCurrentIndex(0)），用户查看死链行时
				// 恰恰是选中态，那样永远看不到灰色。
				// Everything 候补行（见 everything.go）：两列文字用橙色区分，
				// 优先级低于死链置灰（ev 行不会被标死链，实际不冲突）。
				row := int(nmlvcd.Nmcd.DwItemSpec)
				dead := st.deadOf != nil && st.deadOf(row)
				ev := !dead && st.evOf != nil && st.evOf(row)
				// 覆写颜色要等 walk 处理完该阶段（它会在子项阶段选字体、返回
				// CDRF_NEWFONT），随后改 ClrText 列表就按新颜色画。
				overrideColor := func(r uintptr) uintptr {
					switch {
					case dead:
						nmlvcd.ClrText = deadTextColor
					case ev:
						nmlvcd.ClrText = evTextColor
					}
					return r
				}
				switch nmlvcd.ISubItem {
				case 0:
					if activeCfg != nil && activeCfg.FixedNo {
						// 固定序号：数字画在列表外的盖板上（fixedno.go），列表内
						// 留空——行背景仍由 walk 在 item pre-paint 阶段照常填充，
						// 透过盖板透明像素显示。数字不进列表绘制管线，滚动位块
						// 传输不携带序号，从原理上消除闪烁。
					} else {
						// 序号列：原生第一列不支持右对齐，自绘数字（见 drawNoCell）。
						drawNoCell(nmlvcd.Nmcd.Hdc, nm.HwndFrom, row,
							win.COLORREF(nmlvcd.ClrText))
						fixedNoOverlayHide()
					}
					return win.CDRF_SKIPDEFAULT
				case 1:
					// 名称列：walk 默认绘制，死链/候补时把文字色覆写。
					return overrideColor(win.CallWindowProc(st.origProc, hwnd, msg, wp, lp))
				case 2:
					// Everything 候补行不画链接（描述列是文件路径），走默认绘制。
					b := st.btnOf(row)
					if b != nil && b.Tip != "" && !ev {
						disp, links, _ := buttonTip(b) // 解析结果缓存在按钮上（见 buttonTip）
						if len(links) > 0 {
							lv := nm.HwndFrom
							var rc win.RECT
							rc.Top = 2               // 子项序号（提示信息列，0 起算 = 2）
							rc.Left = win.LVIR_LABEL // 取 label 区域矩形
							win.SendMessage(lv, win.LVM_GETSUBITEMRECT, uintptr(row), uintptr(unsafe.Pointer(&rc)))
							// 前景色用 walk 在 item pre-paint 阶段设好的（含选中/主题），保证完全一致。
							defColor, linkColor := win.COLORREF(nmlvcd.ClrText), hoverLinkColor
							if dead {
								// 死链行提示信息整列置灰，链接也不画蓝。
								defColor, linkColor = deadTextColor, deadTextColor
							}
							drawTipCell(nmlvcd.Nmcd.Hdc, lv, rc, disp, links, defColor, linkColor)
							return win.CDRF_SKIPDEFAULT
						}
					}
					// 无链接：walk 默认绘制，死链/候补时把文字色覆写。
					return overrideColor(win.CallWindowProc(st.origProc, hwnd, msg, wp, lp))
				}
			}
		}
		// 其它阶段（prepaint / itemprepaint / 其它子项 / 表头）交给 walk 处理。
		return win.CallWindowProc(st.origProc, hwnd, msg, wp, lp)
	}
	return win.CallWindowProc(st.origProc, hwnd, msg, wp, lp)
}
