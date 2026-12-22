package main

import (
	"image"
	"syscall"
	"unsafe"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
)

// ---------------------------------------------------------------------------
// 外观主题（浅色 / 深色）
//
// 设计原则：
//   - 浅色 = 系统原生外观。不覆盖任何控件配色，全部交回 Windows 主题绘制。
//     这样在不同 Windows 版本、高对比度模式下都不会跑偏。它也是默认值。
//   - 深色 = 显式指定每个可见面的颜色，再「尽力」打开系统级 Dark Mode
//     （标题栏、表头、滚动条、下拉框）。系统级那部分依赖未公开 API，
//     任何一步失败都只是少一点润色，主体配色照常生效。
//
// 新增主题：写一份 Theme 字面量，挂进 themeFor 即可。
// ---------------------------------------------------------------------------

type Theme struct {
	Dark bool

	WindowBG walk.Color // 窗口 / 对话框底色
	WindowFG walk.Color // 窗口上的普通文字（状态栏、设置项标签）

	EditBG walk.Color // 搜索框底色
	EditFG walk.Color // 搜索框文字

	ListBG      walk.Color // 结果列表底色（含最后一行以下的空白区）
	ListFG      walk.Color // 结果列表文字
	AltRowBG    walk.Color // 交错行底色（设置页「交错行颜色」开关，奇数行用；关闭时不用）
	SelBG       walk.Color // 选中行底色（列表持有焦点时）
	SelFG       walk.Color // 选中行文字
	SelBGBlured walk.Color // 选中行底色（焦点在搜索框时——本程序的常态）

	TipBG   walk.Color // 悬停气泡底色
	TipFG   walk.Color // 悬停气泡文字
	TipLine walk.Color // 悬停气泡边框
}

// 浅色主题只需要给「自绘」的悬停气泡配色，其余留空——applyTheme 会把控件
// 恢复成系统默认，不使用这些字段。
var themeLight = Theme{
	Dark:     false,
	WindowBG: walk.RGB(0xFF, 0xFF, 0xFF), // 浅色默认白色（用户要求「默认白色」）
	WindowFG: walk.RGB(0x00, 0x00, 0x00),
	AltRowBG: walk.RGB(0xF0, 0xF0, 0xF0), // 交错行浅灰（白底列表上的第二行）
	TipBG:    walk.RGB(0xFF, 0xFF, 0xFF),
	TipFG:    walk.RGB(0x00, 0x00, 0x00),
	TipLine:  walk.RGB(0x76, 0x76, 0x76),
}

var themeDark = Theme{
	Dark:        true,
	WindowBG:    walk.RGB(0x2D, 0x2D, 0x30), // 窗体/对话框底色（偏灰，避免纯黑「阴间」感）
	WindowFG:    walk.RGB(0xD8, 0xD8, 0xD8), // 普通文字（浅灰，非纯白更护眼）
	EditBG:      walk.RGB(0x3F, 0x3F, 0x46), // 搜索框底色
	EditFG:      walk.RGB(0xF0, 0xF0, 0xF0),
	ListBG:      walk.RGB(0x25, 0x25, 0x26), // 列表底色
	ListFG:      walk.RGB(0xD8, 0xD8, 0xD8),
	AltRowBG:    walk.RGB(0x30, 0x30, 0x33), // 交错行底色（比列表底略浅一档）
	SelBG:       walk.RGB(0x0E, 0x63, 0x9C), // 选中行（焦点在列表时）—— VS Code 风格蓝
	SelFG:       walk.RGB(0xFF, 0xFF, 0xFF),
	SelBGBlured: walk.RGB(0x3A, 0x3A, 0x3D), // 选中行（焦点在搜索框时——本程序常态）
	TipBG:       walk.RGB(0x3F, 0x3F, 0x46),
	TipFG:       walk.RGB(0xF0, 0xF0, 0xF0),
	TipLine:     walk.RGB(0x55, 0x55, 0x5A),
}

func themeFor(dark bool) *Theme {
	if dark {
		return &themeDark
	}
	return &themeLight
}

// ---------------------------------------------------------------------------
// 原生 API：lxn/win 没封装的几个，按项目既有做法用 LazyDLL 自己声明
// ---------------------------------------------------------------------------

var (
	dllUxtheme  = syscall.NewLazyDLL("uxtheme.dll")
	dllDwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	dllNtdll    = syscall.NewLazyDLL("ntdll.dll")
	dllKernel32 = syscall.NewLazyDLL("kernel32.dll")
	dllGdi32    = syscall.NewLazyDLL("gdi32.dll")
	dllUser32   = syscall.NewLazyDLL("user32.dll")

	procDwmSetWindowAttribute  = dllDwmapi.NewProc("DwmSetWindowAttribute")
	procRtlGetNtVersionNumbers = dllNtdll.NewProc("RtlGetNtVersionNumbers")
	procGetProcAddress         = dllKernel32.NewProc("GetProcAddress")
	procCreateSolidBrush       = dllGdi32.NewProc("CreateSolidBrush")
	procFillRect               = dllUser32.NewProc("FillRect")
	procFrameRect              = dllUser32.NewProc("FrameRect")
)

// createSolidBrush 建纯色 GDI 画刷；失败返回 0（调用方需判空）。
func createSolidBrush(c win.COLORREF) win.HBRUSH {
	if procCreateSolidBrush.Find() != nil {
		return 0
	}
	h, _, _ := procCreateSolidBrush.Call(uintptr(c))
	return win.HBRUSH(h)
}

func fillRect(hdc win.HDC, rc *win.RECT, br win.HBRUSH) {
	if br == 0 || procFillRect.Find() != nil {
		return
	}
	procFillRect.Call(uintptr(hdc), uintptr(unsafe.Pointer(rc)), uintptr(br))
}

func frameRect(hdc win.HDC, rc *win.RECT, br win.HBRUSH) {
	if br == 0 || procFrameRect.Find() != nil {
		return
	}
	procFrameRect.Call(uintptr(hdc), uintptr(unsafe.Pointer(rc)), uintptr(br))
}

// ---------------------------------------------------------------------------
// 系统级 Dark Mode（Win10 1809+ 的未公开 uxtheme 序号导出）
//
// 这套 API 微软从未公开，只能按序号取地址，且序号含义随版本变化。
// 全程「失败即静默跳过」：拿不到就当没有，深色主题的主体配色不依赖它。
// ---------------------------------------------------------------------------

// winBuild 返回 Windows 内部版本号（如 Win10 1809 = 17763），取不到返回 0。
func winBuild() uint32 {
	if procRtlGetNtVersionNumbers.Find() != nil {
		return 0
	}
	var major, minor, build uint32
	procRtlGetNtVersionNumbers.Call(
		uintptr(unsafe.Pointer(&major)),
		uintptr(unsafe.Pointer(&minor)),
		uintptr(unsafe.Pointer(&build)))
	return build & 0x0FFFFFFF // 高 4 位是校验标志，要掩掉
}

// uxthemeOrdinal 按序号取 uxtheme.dll 的导出函数地址。
// GetProcAddress 的 lpProcName 高位为 0 时按序号解析，正好用来取未命名导出。
func uxthemeOrdinal(ordinal uintptr) uintptr {
	if dllUxtheme.Load() != nil || procGetProcAddress.Find() != nil {
		return 0
	}
	addr, _, _ := procGetProcAddress.Call(dllUxtheme.Handle(), ordinal)
	return addr
}

// appDarkModeState 记录已应用的状态，避免重复调用：-1 未设置 / 0 浅色 / 1 深色。
var appDarkModeState = -1

// enableAppDarkMode 打开/关闭进程级 Dark Mode，影响表头、滚动条、下拉框等系统绘制部分。
func enableAppDarkMode(dark bool) {
	want := 0
	if dark {
		want = 1
	}
	if appDarkModeState == want {
		return
	}
	build := winBuild()
	if build < 17763 { // Win10 1809 之前没有这套私有 API
		return
	}
	fn := uxthemeOrdinal(135)
	if fn == 0 {
		return
	}
	var arg uintptr
	if build >= 18362 {
		// 1903+ 序号 135 = SetPreferredAppMode(0 默认 / 1 跟随系统 / 2 强制深 / 3 强制浅)
		if dark {
			arg = 2
		} else {
			arg = 3
		}
	} else {
		// 1809 序号 135 = AllowDarkModeForApp(BOOL)
		if dark {
			arg = 1
		}
	}
	syscall.SyscallN(fn, arg)
	if refresh := uxthemeOrdinal(104); refresh != 0 { // RefreshImmersiveColorPolicyState
		syscall.SyscallN(refresh)
	}
	if build >= 18362 {
		// FlushMenuThemes（序号 136）：刷新已缓存的菜单主题。切换深浅后若不
		// 调它，右键菜单仍用旧主题，直到进程重启才恢复（与 SetPreferredAppMode
		// 配套的标准用法）。仅 1903+ 存在，拿不到就静默跳过。
		if flush := uxthemeOrdinal(136); flush != 0 {
			syscall.SyscallN(flush)
		}
	}
	appDarkModeState = want
}

// allowDarkModeForWindow 让单个窗口参与 Dark Mode（uxtheme 序号 133）。
func allowDarkModeForWindow(hwnd win.HWND, dark bool) {
	fn := uxthemeOrdinal(133)
	if fn == 0 || hwnd == 0 {
		return
	}
	var b uintptr
	if dark {
		b = 1
	}
	syscall.SyscallN(fn, uintptr(hwnd), b)
}

// DWMWA_USE_IMMERSIVE_DARK_MODE：Win10 2004 之后是 20，1809~1909 是 19。
const (
	dwmwaDarkModeLegacy = 19
	dwmwaDarkMode       = 20
)

// applyDarkTitleBar 切换窗口标题栏的深浅（这个是有文档的 DWM 接口，老系统上只会返回错误码）。
func applyDarkTitleBar(hwnd win.HWND, dark bool) {
	if hwnd == 0 || procDwmSetWindowAttribute.Find() != nil {
		return
	}
	var v int32
	if dark {
		v = 1
	}
	r, _, _ := procDwmSetWindowAttribute.Call(
		uintptr(hwnd), dwmwaDarkMode, uintptr(unsafe.Pointer(&v)), 4)
	if r != 0 { // 非 S_OK：老版本不认 20，退回 19 再试一次
		procDwmSetWindowAttribute.Call(
			uintptr(hwnd), dwmwaDarkModeLegacy, uintptr(unsafe.Pointer(&v)), 4)
	}
}

// ---------------------------------------------------------------------------
// 标题栏图标：深色模式下反色
//
// 应用图标来自 exe 资源 #7（winres 的 icon16/48.png），是纯黑图标——深色
// 标题栏（0x2D2D30）上看不清。这里在运行时把图标 RGB 反色（黑→白），只改
// 标题栏小图标（WM_SETICON ICON_SMALL）；任务栏大图标保持原样——任务栏
// 底色不跟随程序主题，反色白图标在浅色任务栏反而看不清。
// ---------------------------------------------------------------------------

// hiconToRGBA 把 HICON 画进 32bpp top-down DIB section 再转成 image.RGBA
// （DIB 是 BGRA，转成 RGBA 返回）。
func hiconToRGBA(h win.HICON, size int32) *image.RGBA {
	if h == 0 {
		return nil
	}
	hdc := win.GetDC(0)
	defer win.ReleaseDC(0, hdc)
	memDC := win.CreateCompatibleDC(hdc)
	defer win.DeleteDC(memDC)

	var bi win.BITMAPINFOHEADER
	bi.BiSize = uint32(unsafe.Sizeof(bi))
	bi.BiWidth = size
	bi.BiHeight = -size // 负值=自上而下
	bi.BiPlanes = 1
	bi.BiBitCount = 32
	bi.BiCompression = win.BI_RGB
	var bits unsafe.Pointer
	hbm := win.CreateDIBSection(memDC, &bi, win.DIB_RGB_COLORS, &bits, 0, 0)
	if hbm == 0 {
		return nil
	}
	if bits == nil {
		win.DeleteObject(win.HGDIOBJ(hbm))
		return nil
	}
	defer win.DeleteObject(win.HGDIOBJ(hbm))
	old := win.SelectObject(memDC, win.HGDIOBJ(hbm))
	defer win.SelectObject(memDC, old)

	// DIB section 内容未定义，先清零，保证透明像素 RGB 为 0。
	src := (*[1 << 28]byte)(bits)
	for i := 0; i < int(size)*int(size)*4; i++ {
		src[i] = 0
	}

	win.DrawIconEx(memDC, 0, 0, h, size, size, 0, 0, win.DI_NORMAL)

	// BGRA → RGBA
	img := image.NewRGBA(image.Rect(0, 0, int(size), int(size)))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = src[i+2]   // R
		img.Pix[i+1] = src[i+1] // G
		img.Pix[i+2] = src[i]   // B
		img.Pix[i+3] = src[i+3] // A
	}
	return img
}

// invertIcon 把图标的 RGB 反色（保留 alpha，跳过透明像素）。
// 资源图标是纯黑，反色后为纯白，深色标题栏上清晰可见。
func invertIcon(img *image.RGBA) {
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i+3] == 0 {
			continue
		}
		img.Pix[i] = 255 - img.Pix[i]
		img.Pix[i+1] = 255 - img.Pix[i+1]
		img.Pix[i+2] = 255 - img.Pix[i+2]
	}
}

// darkTitleIcons 按窗口句柄跟踪各窗口当前被 WM_SETICON 引用的深色反色图标
// （WM_SETICON 后窗口持有该句柄，但系统不负责销毁——替换或回退浅色时必须
// DestroyIcon，否则每次切主题泄漏 1 个 HICON）。
// 必须按窗口分别跟踪：主窗口与设置对话框可能同时各持一个深色图标，销毁时
// 只能动本窗口自己的（旧实现用单一全局变量，深色下打开设置对话框会销毁
// 主窗口仍引用的图标，标题栏图标随之变空白）。
// 只在 UI 线程读写（applyWindowIcon 与对话框 WM_NCDESTROY 都在主线程）。
var darkTitleIcons = map[win.HWND]win.HICON{}

// releaseDarkTitleIcon 销毁并清除指定窗口跟踪的深色标题栏图标。
func releaseDarkTitleIcon(hwnd win.HWND) {
	if h, ok := darkTitleIcons[hwnd]; ok {
		if h != 0 {
			win.DestroyIcon(h)
		}
		delete(darkTitleIcons, hwnd)
	}
}

// applyWindowIcon 深色模式下把窗口标题栏左上角图标反色；浅色恢复资源原图
// （显式重设同尺寸资源图标——WM_SETICON 传 0 回退类图标时，标题栏/任务栏的
// 图标缓存有时不立即刷新，直到重启才恢复）。
// HICON 生命周期：WM_SETICON 只是让窗口引用该句柄、不复制也不销毁；
// LoadImage（未用 LR_SHARED）创建的图标用后即毁，CreateIconIndirect 创建
// 的图标按窗口由 darkTitleIcons 跟踪、替换/回退时销毁（对话框窗口在其
// WM_NCDESTROY 中释放，见 dlgThemeWndProc）；LR_SHARED 的资源图标由
// 系统缓存管理，不需要销毁。
func applyWindowIcon(f walk.Form, dark bool) {
	if f == nil {
		return
	}
	hwnd := f.Handle()
	if hwnd == 0 {
		return
	}
	if !dark {
		// 显式设回资源原图标（同深色分支的尺寸/资源 #7），强制刷新图标缓存；
		// 加载失败（h==0）时 WM_SETICON 传 0 即回退窗口类图标。
		hInst := win.GetModuleHandle(nil)
		size := int32(win.GetSystemMetricsForDpi(win.SM_CXSMICON, uint32(f.DPI())))
		h := win.HICON(0)
		if hInst != 0 && size > 0 {
			h = win.HICON(win.LoadImage(hInst, win.MAKEINTRESOURCE(7),
				win.IMAGE_ICON, size, size, win.LR_SHARED))
		}
		win.SendMessage(hwnd, win.WM_SETICON, 0, uintptr(h))
		releaseDarkTitleIcon(hwnd)
		return
	}
	hInst := win.GetModuleHandle(nil)
	if hInst == 0 {
		return
	}
	size := int32(win.GetSystemMetricsForDpi(win.SM_CXSMICON, uint32(f.DPI())))
	if size <= 0 {
		return
	}
	hIcon := win.HICON(win.LoadImage(hInst, win.MAKEINTRESOURCE(7), win.IMAGE_ICON, size, size, 0))
	if hIcon == 0 {
		return
	}
	img := hiconToRGBA(hIcon, size)
	win.DestroyIcon(hIcon) // 像素已拷入 img，原图标立即释放
	if img == nil {
		return
	}
	invertIcon(img)
	hbm := rgbaToHBITMAP(img)
	if hbm == 0 {
		return
	}
	defer win.DeleteObject(win.HGDIOBJ(hbm))
	// alpha 图标的单色 mask 必须与图标同尺寸（CreateIconIndirect 对尺寸不匹配
	// 的 mask 会直接返回 NULL）；内容不参与裁剪（与 walk 的
	// createAlphaCursorOrIconFromBitmap 同一做法）。
	mask := win.CreateBitmap(size, size, 1, 1, nil)
	if mask == 0 {
		return
	}
	defer win.DeleteObject(win.HGDIOBJ(mask))
	var ii win.ICONINFO
	ii.FIcon = 1
	ii.HbmColor = hbm
	ii.HbmMask = mask
	hNew := win.CreateIconIndirect(&ii)
	if hNew == 0 {
		return
	}
	win.SendMessage(hwnd, win.WM_SETICON, 0, uintptr(hNew))
	// 本窗口旧的深色图标已不再被窗口引用，销毁释放（见 darkTitleIcons）。
	releaseDarkTitleIcon(hwnd)
	darkTitleIcons[hwnd] = hNew
}

// windowClassName 取窗口类名（"SysListView32" / "Edit" / "Button" …）。
func windowClassName(hwnd win.HWND) string {
	buf := make([]uint16, 64)
	n, err := win.GetClassName(hwnd, &buf[0], len(buf))
	if err != nil || n <= 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

// themeNameFor 按控件类名给出要套用的视觉样式名。深色下统一用 "DarkMode_Explorer"
// （表头/列表/下拉框/编辑框都支持原生深色，含滚动条），让系统把空白区、滚动条、
// 表头、下拉列表画成深色。浅色下列表回 "Explorer"（walk 创建时就是这个），
// 其余交回系统默认（nil）。
//
// 重要：绝不能给表头用 "DarkMode_ItemsView" 之类的不存在名称——SetWindowTheme 收到
// 无效名会直接关掉该控件的视觉样式，表头回退成经典浅色（白底黑字），正是之前
// 「深色下名称/备注仍是黑字、且整片发白」的根因。
func themeNameFor(class string, dark bool) *uint16 {
	if !dark {
		if class == "SysListView32" {
			return syscall.StringToUTF16Ptr("Explorer")
		}
		return nil
	}
	return syscall.StringToUTF16Ptr("DarkMode_Explorer")
}

// applyChildWindowTheme 递归给窗口下的所有子控件套/撤 Dark Mode 视觉样式。
// 只处理子控件：顶层窗口的非客户区由 applyDarkTitleBar 负责，套 DarkMode_Explorer
// 反而可能把边框画歪。
func applyChildWindowTheme(parent win.HWND, dark bool) {
	if parent == 0 {
		return
	}
	for h := win.GetWindow(parent, win.GW_CHILD); h != 0; h = win.GetWindow(h, win.GW_HWNDNEXT) {
		allowDarkModeForWindow(h, dark)
		win.SetWindowTheme(h, themeNameFor(windowClassName(h), dark), nil)
		applyChildWindowTheme(h, dark) // TableView 的表头是 ListView 的子窗口，必须递归
	}
}

// ---------------------------------------------------------------------------
// Form（MainWindow / Dialog）的底色
//
// walk 把所有窗口类都注册成 HbrBackground = COLOR_BTNFACE+1，而且它的
// WM_ERASEBKGND 处理只对 Widget 生效（见 window.go 的 WM_ERASEBKGND 分支），
// 所以对 Form 调 SetBackground 是没用的 —— 只能子类化窗口自己擦背景。
// ---------------------------------------------------------------------------

type formBGState struct {
	orig      uintptr
	brush     win.HBRUSH
	textColor win.COLORREF // 按钮/勾选框文字色；0 = 系统默认（浅色）
	editBrush win.HBRUSH   // 编辑框（LineEdit/NumberEdit）底色刷；0 = 系统默认
	editBG    win.COLORREF // 编辑框底色（与 editBrush 配套）
}

var (
	formBGStates = map[win.HWND]*formBGState{}
	formBGProcCb = syscall.NewCallback(formBGWndProc)
)

// setFormBackground 让 Form 用指定颜色擦背景；enabled=false 时恢复系统默认。
func setFormBackground(hwnd win.HWND, c walk.Color, enabled bool) {
	if hwnd == 0 {
		return
	}
	st := formBGStates[hwnd]
	if st == nil {
		if !enabled {
			return // 从没子类化过又要恢复默认，什么都不用做
		}
		orig := win.SetWindowLongPtr(hwnd, win.GWLP_WNDPROC, uintptr(formBGProcCb))
		st = &formBGState{orig: uintptr(orig)}
		formBGStates[hwnd] = st
	}
	if st.brush != 0 {
		win.DeleteObject(win.HGDIOBJ(st.brush))
		st.brush = 0
	}
	if enabled {
		st.brush = createSolidBrush(win.COLORREF(c))
	}
	// 异步重绘（无 RDW_UPDATENOW）：不阻塞调用线程等整窗重绘完成，
	// 启动套色时窗口首帧更快可交互；重绘随消息循环立即排队执行。
	win.RedrawWindow(hwnd, nil, 0, win.RDW_INVALIDATE|win.RDW_ERASE|win.RDW_ALLCHILDREN)
}

// ensureClipChildren 给窗口加 WS_CLIPCHILDREN（没有才加）。父窗口擦背景时不再
// 擦到子控件区域，避免子控件被二次擦除造成的闪烁——切页签（tw.Invalidate()
// 整窗失效）时尤为明显。无副作用：已有则跳过。
func ensureClipChildren(hwnd win.HWND) {
	if hwnd == 0 {
		return
	}
	if cur := win.GetWindowLong(hwnd, win.GWL_STYLE); cur != 0 && cur&int32(win.WS_CLIPCHILDREN) == 0 {
		win.SetWindowLong(hwnd, win.GWL_STYLE, int32(cur|win.WS_CLIPCHILDREN))
	}
}

// setFormTextColor 设置子类化窗口下子控件（按钮/勾选框/静态文本）的文字色。
// 0 表示恢复系统默认。仅在深色模式下需要调用。
func setFormTextColor(hwnd win.HWND, c walk.Color) {
	if st := formBGStates[hwnd]; st != nil {
		st.textColor = win.COLORREF(c)
	}
}

// setFormEditBackground 设置子类化窗口下编辑框（LineEdit/NumberEdit）的底色刷，
// 供 WM_CTLCOLOREDIT 返回。c 传 0 恢复系统默认（浅色模式）。
func setFormEditBackground(hwnd win.HWND, c walk.Color) {
	st := formBGStates[hwnd]
	if st == nil {
		return
	}
	if st.editBrush != 0 {
		win.DeleteObject(win.HGDIOBJ(st.editBrush))
		st.editBrush = 0
	}
	st.editBG = 0
	if c != 0 {
		st.editBrush = createSolidBrush(win.COLORREF(c))
		st.editBG = win.COLORREF(c)
	}
}

func formBGWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	st := formBGStates[hwnd]
	if st == nil {
		return win.DefWindowProc(hwnd, msg, wp, lp)
	}
	// brush==0 表示当前是浅色，直接放行给 walk 原窗口过程，保持原生外观。
	if st.brush != 0 {
		switch msg {
		case win.WM_ERASEBKGND:
			var rc win.RECT
			win.GetClientRect(hwnd, &rc)
			fillRect(win.HDC(wp), &rc, st.brush)
			return 1
		case win.WM_CTLCOLORSTATIC:
			// Composite 内的 Label / GroupBox 等静态控件发 WM_CTLCOLORSTATIC 给
			// 父窗口（Composite）。walk 的 handleWMCTLCOLOR 对没设 background 的
			// Label 返回 0 → DefWindowProc 返回 COLOR_BTNFACE 灰刷，这就是设置页
			// 标签「浅色灰底、深色白底」的根因。先让 walk 原过程设文字色，再用
			// 主题色刷覆盖底色。
			win.CallWindowProc(st.orig, hwnd, msg, wp, lp)
			if st.textColor != 0 {
				win.SetTextColor(win.HDC(wp), st.textColor)
			}
			win.SetBkMode(win.HDC(wp), win.TRANSPARENT)
			return uintptr(st.brush)
		case win.WM_CTLCOLORBTN:
			// Composite 内的 CheckBox / PushButton 发 WM_CTLCOLORBTN 给父窗口
			// （Composite），不是发给 Dialog。之前只在 Dialog 上处理 → 收不到。
			// 这里在 Composite 上接管：设文字色 + 透明背景 + 返回主题色刷。
			// 注意：对主题化的 CheckBox，SetTextColor 在此不生效（系统会用主题色
			// 画文字），需配合下面的 WM_NOTIFY/NM_CUSTOMDRAW 才能真正改文字色。
			win.CallWindowProc(st.orig, hwnd, msg, wp, lp)
			if st.textColor != 0 {
				win.SetTextColor(win.HDC(wp), st.textColor)
			}
			win.SetBkMode(win.HDC(wp), win.TRANSPARENT)
			return uintptr(st.brush)
		case win.WM_CTLCOLOREDIT:
			// Composite 内的 LineEdit / NumberEdit（只读或可编辑）发
			// WM_CTLCOLOREDIT 给父窗口（Composite）。walk 对只读框返回
			// COLOR_BTNFACE、可编辑返回 COLOR_WINDOW（白底黑字）——深色下
			// 快捷键页输入框「白底黑字」的根因。这里接管：浅色文字 + 深色
			// 编辑框底色刷（与主窗口搜索框同一套 EditBG）。
			win.CallWindowProc(st.orig, hwnd, msg, wp, lp)
			if st.textColor != 0 {
				win.SetTextColor(win.HDC(wp), st.textColor)
			}
			win.SetBkMode(win.HDC(wp), win.TRANSPARENT)
			if st.editBrush != 0 {
				win.SetBkColor(win.HDC(wp), st.editBG)
				return uintptr(st.editBrush)
			}
			return uintptr(st.brush)
		case win.WM_NOTIFY:
			// CheckBox / RadioButton 的文字色：主题化按钮在 WM_CTLCOLORBTN 里
			// SetTextColor 无效（系统用主题色画文字）。唯一可靠的办法是在
			// NM_CUSTOMDRAW 的 CDDS_PREPAINT 阶段自己画文字，返回 CDRF_SKIPDEFAULT
			// 跳过系统默认的文字绘制（系统的勾选符号仍由默认绘制完成）。
			if st.textColor != 0 {
				if r := drawButtonTextCustom(hwnd, wp, lp, st.textColor); r != ^uintptr(0) {
					return r
				}
			}
		}
	}
	ret := win.CallWindowProc(st.orig, hwnd, msg, wp, lp)
	if msg == win.WM_NCDESTROY {
		if st.brush != 0 {
			win.DeleteObject(win.HGDIOBJ(st.brush))
		}
		// 编辑框底色刷（setFormEditBackground 创建）与主题刷同生命周期，
		// 一并释放，否则每次销毁带编辑框的子类化窗口泄漏 1 个 HBRUSH。
		if st.editBrush != 0 {
			win.DeleteObject(win.HGDIOBJ(st.editBrush))
		}
		delete(formBGStates, hwnd)
	}
	return ret
}

// drawButtonTextCustom 在 Composite（父窗口）收到子按钮的 NM_CUSTOMDRAW 时，
// 对 CheckBox/RadioButton 在 CDDS_PREPAINT 阶段自绘文字并返回 CDRF_SKIPDEFAULT，
// 跳过系统默认的文字绘制（保留系统对勾选符号的绘制）。
// 返回 ^uintptr(0) 表示本次通知不属于按钮 customdraw，调用方应继续走默认处理。
func drawButtonTextCustom(parent win.HWND, wp, lp uintptr, textColor win.COLORREF) uintptr {
	nm := (*win.NMHDR)(unsafe.Pointer(lp))
	if nm.Code != win.NM_CUSTOMDRAW {
		return ^uintptr(0)
	}
	// 仅处理 Button 类子控件。
	btnHwnd := nm.HwndFrom
	if btnHwnd == 0 || windowClassName(btnHwnd) != "Button" {
		return ^uintptr(0)
	}
	// 仅处理 CheckBox / RadioButton（BS_AUTOCHECKBOX / BS_RADIOBUTTON / BS_AUTO3STATE）。
	style := uint32(win.GetWindowLong(btnHwnd, win.GWL_STYLE))
	bs := style & 0x0000000F
	if bs != win.BS_AUTOCHECKBOX && bs != win.BS_RADIOBUTTON && bs != win.BS_AUTO3STATE {
		return ^uintptr(0)
	}
	nmcd := (*win.NMCUSTOMDRAW)(unsafe.Pointer(lp))
	if nmcd.DwDrawStage != win.CDDS_PREPAINT {
		return ^uintptr(0)
	}
	hdc := nmcd.Hdc
	// ① 取勾选符号宽度（用主题测量；主题不可用时回退到系统复选框度量）。
	cbW := int32(16)
	if hTheme := win.OpenThemeData(btnHwnd, syscall.StringToUTF16Ptr("Button")); hTheme != 0 {
		var sz win.SIZE
		if !win.FAILED(win.GetThemePartSize(hTheme, hdc, win.BP_CHECKBOX, win.CBS_UNCHECKEDNORMAL, nil, win.TS_DRAW, &sz)) {
			cbW = sz.CX
		}
		win.CloseThemeData(hTheme)
	}
	// ② 取按钮文字。
	textLen := int32(win.SendMessage(btnHwnd, win.WM_GETTEXTLENGTH, 0, 0))
	if textLen <= 0 {
		return win.CDRF_DODEFAULT
	}
	buf := make([]uint16, textLen+1)
	win.SendMessage(btnHwnd, win.WM_GETTEXT, uintptr(textLen+1), uintptr(unsafe.Pointer(&buf[0])))
	// ③ 计算文字矩形：默认勾选符号在左，文字在右。
	rc := nmcd.Rc
	rc.Left += cbW + int32(6)
	// ④ 画文字。
	hfont := win.HFONT(win.SendMessage(btnHwnd, win.WM_GETFONT, 0, 0))
	if hfont != 0 {
		old := win.SelectObject(hdc, win.HGDIOBJ(hfont))
		if old != 0 {
			defer win.SelectObject(hdc, old)
		}
	}
	win.SetTextColor(hdc, textColor)
	win.SetBkMode(hdc, win.TRANSPARENT)
	tf := uint32(win.DT_LEFT | win.DT_VCENTER | win.DT_SINGLELINE | win.DT_END_ELLIPSIS)
	// cchText 传 -1：自动按 0 结尾计算长度。
	win.DrawTextEx(hdc, &buf[0], -1, &rc, tf, nil)
	// ⑤ 跳过默认文字绘制；勾选符号由系统默认绘制完成。
	return win.CDRF_SKIPDEFAULT
}

// ---------------------------------------------------------------------------
// 把主题套到主界面
// ---------------------------------------------------------------------------

// appWidgets 汇总需要跟随主题变色的主界面控件。
type appWidgets struct {
	mw     *walk.MainWindow
	le     *walk.LineEdit
	tv     *walk.TableView
	status *walk.Label
}

// themeBrushes 保存本次主题创建的 walk 画刷，切主题时统一释放，避免 GDI 句柄泄漏。
var themeBrushes []walk.Brush

func newThemeBrush(c walk.Color) walk.Brush {
	b, err := walk.NewSolidColorBrush(c)
	if err != nil {
		return nil
	}
	themeBrushes = append(themeBrushes, b)
	return b
}

// compositeWndClass 是 walk Composite 控件的窗口类名。
// walk 把所有 Composite 的 HbrBackground 注册成 COLOR_BTNFACE+1，
// 且 Composite 的 background 默认为 nil（透明），于是 WM_ERASEBKGND 会走
// DefWindowProc → 用类背景 COLOR_BTNFACE 擦背景。深色下这层浅灰会盖住
// Form 的深色底，这就是「深色下整个窗口发白」的根因。
// 修复：递归找出所有 Composite 子窗口，用 setFormBackground 子类化它们，
// 让 WM_ERASEBKGND 也用主题色擦背景。
const compositeWndClass = `\o/ Walk_Composite_Class \o/`

// tabPageWndClass 是 walk TabPage 的窗口类名（设置对话框每个页签）。
// TabPage 不是 Composite 类，内部控件（如说明页的只读 TextEdit）的
// WM_CTLCOLOREDIT/STATIC 发给 TabPage 而不是子类化的行容器——不处理就会
// 走 walk 默认的浅色底，深色下页签内容发白。
const tabPageWndClass = `\o/ Walk_TabPage_Class \o/`

// isThemeContainer 判断窗口是否为需要套主题底色的容器类（Composite / TabPage）。
func isThemeContainer(class string) bool {
	return class == compositeWndClass || class == tabPageWndClass
}

// applyCompositeBackgrounds 递归遍历 parent 的所有后代，对 Composite/TabPage 类窗口
// 套/撤主题色擦背景。和 setFormBackground 配合：enabled=true 时建深/浅色画刷，
// enabled=false 时清画刷（WM_ERASEBKGND 放行给 walk 原过程，回退到 COLOR_BTNFACE）。
func applyCompositeBackgrounds(parent win.HWND, c walk.Color, enabled bool) {
	if parent == 0 {
		return
	}
	for h := win.GetWindow(parent, win.GW_CHILD); h != 0; h = win.GetWindow(h, win.GW_HWNDNEXT) {
		if isThemeContainer(windowClassName(h)) {
			setFormBackground(h, c, enabled)
		}
		applyCompositeBackgrounds(h, c, enabled)
	}
}

// applyCompositeTextColors 递归遍历 parent 的所有后代，对已子类化的 Composite
// 窗口设置文字色（用于 WM_CTLCOLORBTN/WM_CTLCOLORSTATIC 给按钮/勾选框/标签上色）。
// dark=false 时清零（恢复系统默认）。
func applyCompositeTextColors(parent win.HWND, c walk.Color, dark bool) {
	if parent == 0 {
		return
	}
	for h := win.GetWindow(parent, win.GW_CHILD); h != 0; h = win.GetWindow(h, win.GW_HWNDNEXT) {
		if isThemeContainer(windowClassName(h)) {
			if dark {
				setFormTextColor(h, c)
			} else {
				setFormTextColor(h, 0)
			}
		}
		applyCompositeTextColors(h, c, dark)
	}
}

// applyCompositeEditBackgrounds 递归遍历 parent 的所有后代，对已子类化的
// Composite 窗口设置编辑框底色刷（WM_CTLCOLOREDIT 用）。dark=false 时清零。
func applyCompositeEditBackgrounds(parent win.HWND, c walk.Color, dark bool) {
	if parent == 0 {
		return
	}
	for h := win.GetWindow(parent, win.GW_CHILD); h != 0; h = win.GetWindow(h, win.GW_HWNDNEXT) {
		if isThemeContainer(windowClassName(h)) {
			if dark {
				setFormEditBackground(h, c)
			} else {
				setFormEditBackground(h, 0)
			}
		}
		applyCompositeEditBackgrounds(h, c, dark)
	}
}

// ---------------------------------------------------------------------------
// 下拉框（DropDownBox）下拉列表的深色底色
//
// 下拉列表的 WM_CTLCOLORLISTBOX 发给 ComboBox 自身（不是父级 Composite），
// 常规 WM_CTLCOLOR 路径收不到；且列表项文字色不受父级 SetTextColor 影响。
// 只能直接子类化 ComboBox 窗口，在 WM_CTLCOLORLISTBOX 里返回深色刷 + 浅色字。
// ---------------------------------------------------------------------------

type comboSubState struct {
	orig   uintptr      // 原 wndproc（= walk 的）
	brush  win.HBRUSH   // 下拉列表底色刷；0 = 浅色（交回系统）
	text   win.COLORREF // 下拉列表文字色
	svHwnd win.HWND     // 所在 ScrollView 句柄（用于未聚焦时转交滚轮滚动页面）
}

var (
	comboSubStates = map[win.HWND]*comboSubState{}
	comboSubProc   = syscall.NewCallback(comboWndProc)
)

func comboWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	st := comboSubStates[hwnd]
	if st == nil {
		// 子类化设置后、映射写入前有消息到达（SendMessage 可同步投递）：
		// 无状态可查，直接交还系统默认处理，避免空指针。
		return win.DefWindowProc(hwnd, msg, wp, lp)
	}
	if msg == win.WM_MOUSEWHEEL {
		// 下拉框（CBS_DROPDOWNLIST）原生会在光标划过、甚至仅因「自动获得焦点」
		// 时就响应滚轮切换选项，下翻页面时极易误切（图标大小框是设置页首个控件，
		// 打开即被自动聚焦，滚轮翻页必误切）。按用户要求：彻底去掉该机制——
		// 滚轮一律转交所在 ScrollView 滚动页面，下拉框本身永不因滚轮改值
		// （选项只能点击展开后选择）。找不到 ScrollView 则直接吞掉。
		if st != nil && st.svHwnd != 0 {
			win.SendMessage(st.svHwnd, msg, wp, lp)
		}
		return 0
	}
	if msg == win.WM_CTLCOLORLISTBOX && st != nil && st.brush != 0 {
		win.SetTextColor(win.HDC(wp), st.text)
		win.SetBkMode(win.HDC(wp), win.TRANSPARENT)
		return uintptr(st.brush)
	}
	ret := win.CallWindowProc(st.orig, hwnd, msg, wp, lp)
	if msg == win.WM_NCDESTROY && st != nil {
		if st.brush != 0 {
			win.DeleteObject(win.HGDIOBJ(st.brush))
		}
		delete(comboSubStates, hwnd)
	}
	return ret
}

// subclassComboDropdown 给下拉框套/撤深色下拉列表底色（dark=false 交回系统默认），
// 同时记录所在 ScrollView 句柄（未聚焦滚轮转交滚动用）。两者共用同一子类链，互不干扰。
func subclassComboDropdown(combo *walk.ComboBox, dark bool, sv *walk.ScrollView) {
	if combo == nil {
		return
	}
	hwnd := combo.Handle()
	if hwnd == 0 {
		return
	}
	st := comboSubStates[hwnd]
	if st == nil {
		orig := win.SetWindowLongPtr(hwnd, win.GWLP_WNDPROC, uintptr(comboSubProc))
		st = &comboSubState{orig: uintptr(orig)}
		comboSubStates[hwnd] = st
	}
	// 记录所在 ScrollView（用于未聚焦滚轮转交滚动）；主题切换时重设无副作用。
	if sv != nil {
		st.svHwnd = sv.Handle()
	}
	if st.brush != 0 {
		win.DeleteObject(win.HGDIOBJ(st.brush))
		st.brush = 0
	}
	if dark {
		th := themeFor(true)
		st.text = win.COLORREF(th.WindowFG)
		st.brush = createSolidBrush(win.COLORREF(th.EditBG))
	}
	win.InvalidateRect(hwnd, nil, true)
}

// ---------------------------------------------------------------------------
// 数字输入框（NumberEdit）滚轮焦点闸门
// ---------------------------------------------------------------------------
// walk 的 NumberEdit 内层 EDIT 在鼠标悬停、未聚焦时也会响应滚轮改值，下翻页面时
// 易误改。这里子类化该内层 EDIT：未聚焦时把滚轮转交所在 ScrollView 滚动页面，
// 仅聚焦时才改值（交给 walk 原 wndproc 处理）。

type neWheelState struct {
	orig   uintptr
	svHwnd win.HWND
}

var (
	neWheelStates = map[win.HWND]*neWheelState{}
	neWheelProc   = syscall.NewCallback(neWheelWndProc)
)

func neWheelWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	st := neWheelStates[hwnd]
	if st == nil {
		// 同 comboWndProc：子类化后、映射写入前到达的消息直接交还系统。
		return win.DefWindowProc(hwnd, msg, wp, lp)
	}
	if msg == win.WM_MOUSEWHEEL && st != nil && win.GetFocus() != hwnd {
		// 未聚焦：转交 ScrollView 滚动页面（找不到则吞掉），不改动数值。
		if st.svHwnd != 0 {
			win.SendMessage(st.svHwnd, msg, wp, lp)
		}
		return 0
	}
	ret := win.CallWindowProc(st.orig, hwnd, msg, wp, lp)
	if msg == win.WM_NCDESTROY && st != nil {
		delete(neWheelStates, hwnd)
	}
	return ret
}

// syscall.NewCallback 每次调用都会分配一个永不释放的槽位（进程内上限
// 2000，超出直接 panic），因此回调一律包级只建一次；枚举结果也放包级变量
// （EnumChildWindows 同步返回，且仅在 UI 线程调用，无并发）。
var (
	enumEditChildHwnd win.HWND
	enumEditChildCB   = syscall.NewCallback(func(h win.HWND, _ uintptr) uintptr {
		buf := make([]uint16, 64)
		n, _ := win.GetClassName(h, &buf[0], len(buf))
		if n > 0 && syscall.UTF16ToString(buf[:n]) == "Edit" {
			enumEditChildHwnd = h
			return 0 // 停止枚举
		}
		return 1
	})
)

// findChildEdit 在给定窗口下找第一个 EDIT 类子窗口（NumberEdit 的内层编辑框）。
func findChildEdit(hwnd win.HWND) win.HWND {
	enumEditChildHwnd = 0
	win.EnumChildWindows(hwnd, enumEditChildCB, 0)
	return enumEditChildHwnd
}

// subclassNumberEditWheelGate 给数字输入框套滚轮焦点闸门。
func subclassNumberEditWheelGate(ne *walk.NumberEdit, sv *walk.ScrollView) {
	if ne == nil || sv == nil {
		return
	}
	hwnd := ne.Handle()
	if hwnd == 0 {
		return
	}
	editHwnd := findChildEdit(hwnd)
	if editHwnd == 0 {
		return
	}
	if _, ok := neWheelStates[editHwnd]; ok {
		return // 已套过，避免重复替换覆盖 orig
	}
	orig := win.SetWindowLongPtr(editHwnd, win.GWLP_WNDPROC, uintptr(neWheelProc))
	neWheelStates[editHwnd] = &neWheelState{orig: uintptr(orig), svHwnd: sv.Handle()}
}

// ---------------------------------------------------------------------------
// 数字输入框（NumberEdit）深色着色
// ---------------------------------------------------------------------------
// NumberEdit 的内层 Edit 发 WM_CTLCOLOREDIT 给 NumberEdit（父级），由 NumberEdit
// 自身 WndProc 接管（见 walk 的 numberedit.go），Composite 级的 formBGWndProc
// 收不到。walk 默认返回 COLOR_WINDOW 白刷 + COLOR_WINDOWTEXT 黑字，深色下不可读。
// 这里子类化 NumberEdit：拦截 WM_CTLCOLOREDIT，先让 walk 原过程跑，再用深色
// 文字 + 深色编辑框底刷覆盖返回值（与 formBGWndProc 处理 LineEdit 同款手法）。

type neDarkState struct {
	orig      uintptr
	textColor win.COLORREF // 0 = 系统默认（浅色）
	editBrush win.HBRUSH   // 编辑框底色刷；0 = 系统默认
	editBG    win.COLORREF // 编辑框底色（与 editBrush 配套）
}

var (
	neDarkStates = map[win.HWND]*neDarkState{}
	neDarkProcCb = syscall.NewCallback(neDarkWndProc)
)

func neDarkWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	st := neDarkStates[hwnd]
	if st == nil {
		return win.DefWindowProc(hwnd, msg, wp, lp)
	}
	if st.textColor != 0 {
		switch msg {
		case win.WM_CTLCOLOREDIT, win.WM_CTLCOLORSTATIC:
			// 先让 walk 原过程跑（它设默认色 + 返回 COLOR_WINDOW 白刷），
			// 再用深色文字 + 深色底刷覆盖返回值。
			win.CallWindowProc(st.orig, hwnd, msg, wp, lp)
			win.SetTextColor(win.HDC(wp), st.textColor)
			win.SetBkMode(win.HDC(wp), win.TRANSPARENT)
			if st.editBrush != 0 {
				win.SetBkColor(win.HDC(wp), st.editBG)
				return uintptr(st.editBrush)
			}
		}
	}
	ret := win.CallWindowProc(st.orig, hwnd, msg, wp, lp)
	if msg == win.WM_NCDESTROY {
		if st.editBrush != 0 {
			win.DeleteObject(win.HGDIOBJ(st.editBrush))
		}
		delete(neDarkStates, hwnd)
	}
	return ret
}

// subclassNumberEditDark 给 NumberEdit 套深色着色。dark=false 时清零恢复系统默认。
func subclassNumberEditDark(ne *walk.NumberEdit, dark bool) {
	if ne == nil {
		return
	}
	hwnd := ne.Handle()
	if hwnd == 0 {
		return
	}
	st := neDarkStates[hwnd]
	if st == nil {
		if !dark {
			return // 从没子类化过又要恢复默认，什么都不用做
		}
		orig := win.SetWindowLongPtr(hwnd, win.GWLP_WNDPROC, uintptr(neDarkProcCb))
		st = &neDarkState{orig: uintptr(orig)}
		neDarkStates[hwnd] = st
	}
	if st.editBrush != 0 {
		win.DeleteObject(win.HGDIOBJ(st.editBrush))
		st.editBrush = 0
	}
	st.editBG = 0
	st.textColor = 0
	if dark {
		th := themeFor(true)
		st.textColor = win.COLORREF(th.WindowFG)
		st.editBG = win.COLORREF(th.EditBG)
		st.editBrush = createSolidBrush(st.editBG)
	}
	win.RedrawWindow(hwnd, nil, 0, win.RDW_INVALIDATE|win.RDW_ERASE|win.RDW_ALLCHILDREN)
}

// applyTheme 把浅色/深色套到主界面全部可见面上。可反复调用（切换主题即重调一次）。
func applyTheme(w appWidgets, dark bool) {
	th := themeFor(dark)

	// ① 系统绘制的部分：标题栏、表头、滚动条、下拉框。未公开 API，失败即忽略。
	enableAppDarkMode(th.Dark)
	if w.mw != nil {
		hwnd := w.mw.Handle()
		allowDarkModeForWindow(hwnd, th.Dark)
		applyDarkTitleBar(hwnd, th.Dark)
		applyWindowIcon(w.mw, th.Dark) // 深色下标题栏图标反色（资源图标是纯黑）
		applyChildWindowTheme(hwnd, th.Dark)
		// 始终用实色擦背景：浅色=白、深色=深。这样列表/搜索框底色与窗体一致，
		// 任何重绘间隙都不会出现灰白闪烁；同时落实「浅色默认白色」。
		if th.WindowBG != 0 {
			setFormBackground(hwnd, th.WindowBG, true)
			// clientComposite 等 Composite 子窗口的类背景是 COLOR_BTNFACE，
			// 会盖住 Form 的深色底——一并子类化，让它们也用主题色擦背景。
			applyCompositeBackgrounds(hwnd, th.WindowBG, true)
		}
	}

	// ② walk 控件配色。旧画刷等新画刷装上后再释放，避免中途出现悬空 HBRUSH。
	old := themeBrushes
	themeBrushes = nil

	if th.Dark {
		if b := newThemeBrush(th.EditBG); b != nil && w.le != nil {
			w.le.SetBackground(b)
		}
		if b := newThemeBrush(th.WindowBG); b != nil && w.status != nil {
			w.status.SetBackground(b)
		}
		if w.le != nil {
			w.le.SetTextColor(th.EditFG)
		}
		if w.status != nil {
			w.status.SetTextColor(th.WindowFG)
		}
		if w.tv != nil {
			w.tv.SetThemeColors(th.ListBG, th.ListFG, th.SelBG, th.SelFG, th.SelBGBlured)
			// 列头（SysHeader32）文字/底色靠沉浸式主题经常不生效，这里显式用
			// NM_CUSTOMDRAW 上色，保证深色下「名称/备注」文字为浅色、底色为深色。
			subclassListView(w.tv.Handle(), th.Dark,
				win.COLORREF(th.WindowFG), win.COLORREF(th.WindowBG))
		}
	} else {
		// 传 nil / 0 即「交回系统默认」。
		if w.le != nil {
			w.le.SetBackground(nil)
			w.le.SetTextColor(0)
		}
		if w.status != nil {
			// 状态栏不用系统默认：Label 的类背景是 COLOR_BTNFACE 浅灰，
			// 与窗体白底不一致。浅色下也显式用窗体底色（白）擦背景。
			if b := newThemeBrush(th.WindowBG); b != nil {
				w.status.SetBackground(b)
			}
			w.status.SetTextColor(0)
		}
		if w.tv != nil {
			w.tv.ApplySysColors() // 重新从系统 Listview 主题读回配色
			// 撤列头的深色自绘（清自绘色 + 恢复视觉样式）：从深色切回浅色时
			// 若不撤，子类化的 headerWndProc 仍按深色自绘，列头直到重启都是深色。
			subclassListView(w.tv.Handle(), false, 0, 0)
		}
	}

	// 交错行（设置页「交错行颜色」开关）：开启时奇数行用主题交错底色，文字色沿用
	// 普通行（浅色=黑字、深色=ListFG），保证与选中/死链/候补的现有配色一致。
	// 必须放在上方 ApplySysColors / SetThemeColors 之后（浅色分支会重置交错色）。
	if w.tv != nil {
		alt := activeCfg != nil && activeCfg.AltRows
		w.tv.SetAlternatingRowBG(alt)
		if alt {
			w.tv.SetAlternatingRowBGColor(th.AltRowBG, th.ListFG)
		}
	}

	for _, b := range old {
		b.Dispose()
	}

	setHoverTheme(th)

	if w.mw != nil {
		win.RedrawWindow(w.mw.Handle(), nil, 0,
			win.RDW_INVALIDATE|win.RDW_ERASE|win.RDW_ALLCHILDREN)
	}
}

// ---------------------------------------------------------------------------
// 列表视图列头（SysHeader32）深色自绘
//
// 根因（之前几轮都不生效的原因）：
//   1. walk 的 TableView 在创建时已经子类化了 SysHeader32（tableview.go 的
//      tableViewHdrWndProcPtr），并保存了原始系统 wndproc 到
//      normalHdrOrigWndProcPtr。NM_CUSTOMDRAW 通知在 ListView 的 WM_NOTIFY
//      里被 walk 的 tableViewNormalLVWndProc 拦截，直接转给
//      tableViewHdrWndProc —— 我们在 ListView 上做的 WM_NOTIFY 拦截虽然
//      在 walk 之前，但返回 CDRF_SKIPDEFAULT 对 SysHeader32 的 item draw
//      不起作用（系统仍会画默认白底），因为 SysHeader32 的 NM_CUSTOMDRAW
//      语义和 ListView 不同。
//   2. SetWindowTheme(header,"",nil) 关掉视觉样式后，SysHeader32 回退到
//      经典外观，用 COLOR_BTNFACE 画底色 —— 仍然是浅色。
//
// 彻底解法：直接子类化 SysHeader32 自身（叠在 walk 的子类化之上），
// 深色模式下完全自绘 WM_PAINT —— 画底色 + 逐项画文字，然后 return 0
// 不再调用原始 wndproc，从根上杜绝系统画白底。WM_ERASEBKGND 也一并接管，
// 消除擦背景间隙的白闪。
// ---------------------------------------------------------------------------

type lvSubState struct {
	header      win.HWND     // 列头窗口句柄
	hdrOrig     uintptr      // 子类化时拿到的原 wndproc（= walk 的 tableViewHdrWndProcPtr）
	fg          win.COLORREF // 列头文字色；0 = 浅色（交回原生）
	bg          win.COLORREF // 列头底色
	hdrSubclass bool         // 是否已子类化列头
}

var (
	lvSubStates   = map[win.HWND]*lvSubState{}
	headerByLV    = map[win.HWND]win.HWND{} // header hwnd → lvSubState 所属的 lv hwnd
	headerSubProc = syscall.NewCallback(headerWndProc)
	emptyUTF16    = syscall.StringToUTF16Ptr("")
)

// enumListViewHWNDs 枚举 TableView 容器下的 SysListView32 子窗口。
func enumListViewHWNDs(parent win.HWND) []win.HWND {
	var out []win.HWND
	cb := syscall.NewCallback(func(hwnd, lparam uintptr) uintptr {
		if windowClassName(win.HWND(hwnd)) == "SysListView32" {
			out = append(out, win.HWND(hwnd))
		}
		return 1
	})
	win.EnumChildWindows(parent, cb, 0)
	return out
}

// getHeaderItemText 取第 idx 个列头的文字。失败返回空串。
func getHeaderItemText(hdr win.HWND, idx int32) string {
	if hdr == 0 {
		return ""
	}
	buf := make([]uint16, 256)
	var hdi win.HDITEM
	hdi.Mask = win.HDI_TEXT
	hdi.PszText = &buf[0]
	hdi.CchTextMax = int32(len(buf))
	r := win.SendMessage(hdr, win.HDM_GETITEM, uintptr(idx), uintptr(unsafe.Pointer(&hdi)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

// subclassListView 给 TableView 内部真正的 SysListView32 的列头套/撤深色自绘。
// 注意：不子类化 ListView 本身（避免和 walk 的 tableViewNormalLVWndProc 冲突），
// 只子类化列头窗口 SysHeader32。
func subclassListView(hwnd win.HWND, dark bool, fg, bg win.COLORREF) {
	if hwnd == 0 {
		return
	}
	lvs := enumListViewHWNDs(hwnd)
	for _, lv := range lvs {
		hdr := win.HWND(win.SendMessage(lv, win.LVM_GETHEADER, 0, 0))
		if hdr == 0 {
			continue
		}
		st := lvSubStates[lv]
		if st == nil {
			st = &lvSubState{header: hdr}
			lvSubStates[lv] = st
		}
		if !st.hdrSubclass {
			orig := win.SetWindowLongPtr(hdr, win.GWLP_WNDPROC, headerSubProc)
			st.hdrOrig = uintptr(orig)
			st.hdrSubclass = true
			headerByLV[hdr] = lv
		}
		if dark {
			st.fg = fg
			st.bg = bg
			// 关掉视觉样式，避免系统用主题色（白）画底。
			win.SetWindowTheme(hdr, emptyUTF16, nil)
		} else {
			st.fg = 0
			st.bg = 0
			win.SetWindowTheme(hdr, nil, nil)
		}
		// 让列头重画一次，使新主题立即生效。
		win.InvalidateRect(hdr, nil, true)
	}
}

// headerWndProc 子类化 SysHeader32：深色模式下完全自绘，
// 浅色模式下放行给原 wndproc（walk 的 tableViewHdrWndProc → 系统）。
func headerWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	lv := headerByLV[hwnd]
	if lv != 0 {
		st := lvSubStates[lv]
		if st != nil && st.fg != 0 { // 深色模式
			switch msg {
			case win.WM_ERASEBKGND:
				var rc win.RECT
				win.GetClientRect(hwnd, &rc)
				br := createSolidBrush(st.bg)
				fillRect(win.HDC(wp), &rc, br)
				win.DeleteObject(win.HGDIOBJ(br))
				return 1
			case win.WM_PAINT:
				paintHeaderDark(hwnd, st)
				return 0
			}
		}
	}
	if lv != 0 {
		st := lvSubStates[lv]
		if st != nil && st.hdrOrig != 0 {
			return win.CallWindowProc(st.hdrOrig, hwnd, msg, wp, lp)
		}
	}
	return win.DefWindowProc(hwnd, msg, wp, lp)
}

// paintHeaderDark 完全自绘深色列头：填底色 + 逐项画文字。
// 不调用系统默认绘制，从根本上避免白底。
func paintHeaderDark(hwnd win.HWND, st *lvSubState) {
	var ps win.PAINTSTRUCT
	hdc := win.BeginPaint(hwnd, &ps)
	if hdc == 0 {
		return
	}
	defer win.EndPaint(hwnd, &ps)

	var client win.RECT
	win.GetClientRect(hwnd, &client)

	// ① 整片底色（含最后一列右侧的空白区）。
	br := createSolidBrush(st.bg)
	fillRect(hdc, &client, br)
	win.DeleteObject(win.HGDIOBJ(br))

	// ② 逐项画文字。
	count := int32(win.SendMessage(hwnd, win.HDM_GETITEMCOUNT, 0, 0))
	hfont := win.HFONT(win.SendMessage(hwnd, win.WM_GETFONT, 0, 0))
	if hfont != 0 {
		win.SelectObject(hdc, win.HGDIOBJ(hfont))
	}
	win.SetTextColor(hdc, st.fg)
	win.SetBkMode(hdc, win.TRANSPARENT)

	for i := int32(0); i < count; i++ {
		var rc win.RECT
		if 0 == win.SendMessage(hwnd, win.HDM_GETITEMRECT, uintptr(i), uintptr(unsafe.Pointer(&rc))) {
			continue
		}
		text := getHeaderItemText(hwnd, i)
		if text == "" {
			continue
		}
		// 内边距，与原生表头观感一致。
		rc.Left += 6
		rc.Right -= 6
		tf := uint32(win.DT_LEFT | win.DT_VCENTER | win.DT_SINGLELINE | win.DT_END_ELLIPSIS)
		// cchText 传 -1：DrawTextEx 会自动按以 0 结尾的字符串计算长度。
		win.DrawTextEx(hdc, syscall.StringToUTF16Ptr(text), -1, &rc, tf, nil)
	}
}

// ---------------------------------------------------------------------------
// 设置对话框主题
//
// 对话框是独立窗口，打开时按其当前主题套一次（深色外观要「确定」后才在主窗口
// 生效，这里只反映打开瞬间的 cfg.DarkMode）。浅色=白底+原生控件；深色=深底+浅色
// 文字+原生控件走系统 Dark Mode。
//
// 难点：walk 的 CheckBox / PushButton 没有 SetTextColor 方法，无法给按钮/勾选框
// 改文字色。只能子类化对话框窗口过程，在 WM_CTLCOLORBTN 里把文字刷成浅色，
// 否则深色对话框里黑字看不清。
// ---------------------------------------------------------------------------

var (
	dlgThemeStates = map[win.HWND]*dlgThemeState{}
	dlgThemeProcCb = syscall.NewCallback(dlgThemeWndProc)
)

type dlgThemeState struct {
	orig      uintptr
	textColor win.COLORREF // 按钮/勾选框文字色；0 = 系统默认（浅色）
	bgBrush   walk.Brush   // Label/行容器统一使用的窗体底色画刷（纯色），nil = 浅色还原
	composited   bool      // 打开瞬间是否开启 WS_EX_COMPOSITED（瞬时双缓冲，首帧后关闭）
	uncomposited bool      // 是否已关闭上述瞬时双缓冲（仅一次）
}

func applyDialogTheme(d *walk.Dialog, labels []*walk.Label, dark bool) {
	if d == nil {
		return
	}
	hwnd := d.Handle()
	th := themeFor(dark)

	// 防闪烁：对话框也加 WS_CLIPCHILDREN。
	if cur := win.GetWindowLong(hwnd, win.GWL_STYLE); cur != 0 && cur&int32(win.WS_CLIPCHILDREN) == 0 {
		win.SetWindowLong(hwnd, win.GWL_STYLE, int32(cur|win.WS_CLIPCHILDREN))
	}

	// 表单底色（浅色白、深色深）。同时把 Dialog 的 clientComposite 等
	// Composite 子窗口一并子类化——它们的类背景是 COLOR_BTNFACE，深色下会
	// 盖住 Dialog 的深色底，露出白块（与主界面 applyTheme 同样的根因）。
	if th.WindowBG != 0 {
		setFormBackground(hwnd, th.WindowBG, true)
		applyCompositeBackgrounds(hwnd, th.WindowBG, true)
	}

	// 系统级 Dark Mode（标题栏 / 控件走原生深色）。
	allowDarkModeForWindow(hwnd, th.Dark)
	applyDarkTitleBar(hwnd, th.Dark)
	applyWindowIcon(d, th.Dark) // 深色下标题栏图标反色（资源图标是纯黑）
	applyChildWindowTheme(hwnd, th.Dark)

	// 按钮 / 勾选框文字：靠 WM_CTLCOLORBTN 子类化着色（深色下显示浅色文字）。
	st := dlgThemeStates[hwnd]
	if st == nil {
		orig := win.SetWindowLongPtr(hwnd, win.GWLP_WNDPROC, uintptr(dlgThemeProcCb))
		st = &dlgThemeState{orig: uintptr(orig)}
		dlgThemeStates[hwnd] = st
	}
	if th.Dark {
		st.textColor = win.COLORREF(th.WindowFG)
	} else {
		st.textColor = 0
	}

	// 把文字色也下发到所有已子类化的 Composite（Dialog 上的 rowIcon/rowDark/... 行容器）。
	// CheckBox / PushButton 的 WM_CTLCOLORBTN 是发给「直接父级 Composite」而非 Dialog，
	// 之前只在 Dialog 上处理 → 收不到 → 「使用深色主题」文字仍是黑色。这里一并修掉。
	setFormTextColor(hwnd, th.WindowFG)
	applyCompositeTextColors(hwnd, th.WindowFG, th.Dark)

	// ------------------------------------------------------------------
	// 显式给每个 Label 设置底色画刷（核心修复）。
	// 之前只靠 WM_CTLCOLORSTATIC / Composite 子类化不靠谱：因为 Label
	// 的 WM_CTLCOLORSTATIC 是发给「直接父级」（行 Composite），不是发给 Dialog。
	// 而 walk 的 handleWMCTLCOLOR 对 background==nil 的 Label 返回 0，
	// DefWindowProc 就用 COLOR_BTNFACE/COLOR_WINDOW 的灰/白底了，始终跟
	// 窗体底色对不齐。直接 SetBackground 让 walk 的内部逻辑绝对返回对应
	// 的画刷，100% 跟窗体底色一致。
	// ------------------------------------------------------------------

	// 先释放上一轮的画刷（切主题时要换新的，旧的必须 Dispose 避免 GDI 泄漏）。
	if st.bgBrush != nil {
		st.bgBrush.Dispose()
		st.bgBrush = nil
	}
	// 浅色也「显式」给 WindowBG（白）画刷。这样就不会有默认灰底的差异。
	if th.WindowBG != 0 {
		if br, err := walk.NewSolidColorBrush(th.WindowBG); err == nil {
			st.bgBrush = br
		}
	}

	for _, l := range labels {
		if l == nil {
			continue
		}
		if st.bgBrush != nil {
			l.SetBackground(st.bgBrush)
		} else {
			l.SetBackground(nil)
		}
		if th.Dark {
			l.SetTextColor(th.WindowFG)
		} else {
			l.SetTextColor(0)
		}
	}

	// 可见时同步重绘（切主题立即生效）；窗口尚未显示（首次打开设置）时只异步
	// 失效即可——显示时的首帧绘制会完成着色，避免对不可见窗口做全量同步重绘
	// 拖慢打开速度（设置页有上百个子控件，同步刷一遍耗时明显）。
	flags := uint32(win.RDW_INVALIDATE | win.RDW_ERASE | win.RDW_ALLCHILDREN)
	if win.IsWindowVisible(hwnd) {
		flags |= win.RDW_UPDATENOW
	}
	win.RedrawWindow(hwnd, nil, 0, flags)
}

// deferBuildOnce 保存「延迟到消息循环空闲时执行一次」的回调（按窗口句柄），
// 由 scheduleDeferredBuild 投递的自定义消息触发。用于把耗时构建推迟到当前
// 消息（如页签切换）返回之后再执行，避免首次切页卡顿（见 settings_dialog.go
// 的 scheduleHeavyPageBuilds）。
var deferBuildOnce = map[win.HWND]func(){}

// deferBuildMsg 是延迟构建消息（WM_APP 私用段，不与 walk 冲突）。
const deferBuildMsg = win.WM_APP + 0x210

// dlgUncompositeMsg 在对话框首帧绘制完成后移除瞬时 WS_EX_COMPOSITED，避免其
// 常驻导致切页多帧闪烁（仅打开时使用，见 settings_dialog.go 的 run()）。
const dlgUncompositeMsg = win.WM_APP + 0x211

// scheduleDeferredBuild 把 fn 注册到 hwnd 的延迟队列并投递消息；消息循环处理
// 到该消息时执行一次 fn（仅一次）。已有待执行任务时合并（只保留最新回调）。
func scheduleDeferredBuild(hwnd win.HWND, fn func()) {
	if hwnd == 0 || fn == nil {
		return
	}
	if _, ok := deferBuildOnce[hwnd]; ok {
		deferBuildOnce[hwnd] = fn
		return
	}
	deferBuildOnce[hwnd] = fn
	win.PostMessage(hwnd, deferBuildMsg, 0, 0)
}

func dlgThemeWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	// 延迟构建消息：先于主题处理，且不依赖 dlgThemeStates（仅在子类化已安装
	// 时才可能收到，正是对话框打开后必然成立的场景）。
	if msg == deferBuildMsg {
		if fn, ok := deferBuildOnce[hwnd]; ok {
			delete(deferBuildOnce, hwnd)
			fn()
		}
		return 0
	}
	if msg == dlgUncompositeMsg {
		// 首帧已画完且 DWM 已揭示（themed），此刻关闭瞬时双缓冲：仅动 NC 样式，
		// 不重绘客户区，故不会引入新的闪烁；后续切页不再受 WS_EX_COMPOSITED 影响。
		if ex := win.GetWindowLongPtr(hwnd, win.GWL_EXSTYLE); ex != 0 && ex&win.WS_EX_COMPOSITED != 0 {
			win.SetWindowLongPtr(hwnd, win.GWL_EXSTYLE, ex&^win.WS_EX_COMPOSITED)
			win.SetWindowPos(hwnd, 0, 0, 0, 0, 0,
				win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_NOZORDER|win.SWP_NOACTIVATE|win.SWP_FRAMECHANGED)
		}
		return 0
	}
	st := dlgThemeStates[hwnd]
	if st == nil {
		return win.DefWindowProc(hwnd, msg, wp, lp)
	}
	// 窗口尺寸完全交给 walk 处理：settings_dialog.go 的 SetMinMaxSize(586×514, 0×0) 设
	// 定下限（宽>=586、高>=514，确保确定/取消按钮不被拖没），上限不设——允许像
	// 主窗口一样四向拖拽加宽加高。内容已在 ScrollView 内滚动，startLayout 不会因
	// 切页内容更宽/更高而自动撑大窗口，故无需在此钳制最大尺寸。
	// 深色模式：把对话框里所有子控件（按钮/勾选框/下拉框/编辑框/静态文本/列表框）
	// 的底色刷成表单深色、文字刷成浅色。这些 WM_CTLCOLOR* 都由子控件发到对话框，
	// lp 是子控件句柄、wp 是 HDC；统一返回表单深色画刷即可，避免任何白色块。
	if st.textColor != 0 {
		switch msg {
		case win.WM_CTLCOLORBTN, win.WM_CTLCOLOREDIT,
			win.WM_CTLCOLORLISTBOX, win.WM_CTLCOLORSTATIC:
			hdc := win.HDC(wp)
			win.SetTextColor(hdc, st.textColor)
			win.SetBkMode(hdc, win.TRANSPARENT)
			if fb, ok := formBGStates[hwnd]; ok && fb.brush != 0 {
				return uintptr(fb.brush)
			}
			return uintptr(win.GetSysColorBrush(win.COLOR_BTNFACE))
		}
	}
	ret := win.CallWindowProc(st.orig, hwnd, msg, wp, lp)
	if msg == win.WM_PAINT && st.composited && !st.uncomposited {
		// 首帧绘制完成：延迟到下一轮消息循环再关双缓冲，确保 DWM 已揭示
		// 这帧 themed 像素（含所有控件文字着色），关闭后再无中间态可闪。
		st.uncomposited = true
		win.PostMessage(hwnd, dlgUncompositeMsg, 0, 0)
	}
	if msg == win.WM_NCDESTROY {
		if st.bgBrush != nil {
			st.bgBrush.Dispose()
			st.bgBrush = nil
		}
		releaseDarkTitleIcon(hwnd) // 对话框自己的深色标题栏图标（见 applyWindowIcon）
		delete(dlgThemeStates, hwnd)
		delete(deferBuildOnce, hwnd)
	}
	return ret
}
