package main

// 死链自动寻找（Everything 第二种接入模式）：CLaunch 按钮目标已丢失（死链）
// 时，点击按钮自动用 Everything 搜索同名/同目录模式的程序，弹出自绘选择窗
// （三列：序号 / 名称 / 路径，滚轮选择、单击或回车启动），选中的新路径直接启动。
//
// 设计约束（用户选定）：
//   - 搜索串取原路径最后两级「文件夹名\文件名」；程序所在文件夹是版本号
//     文件夹（纯数字与 ._- 组合、可带 v 前缀）时主串改用路径通配
//     「上级文件夹\*\文件名」（Everything 1.5 实测支持路径内通配，见
//     evDeadSearchPattern），备用串恒为仅文件名；
//   - 点击后先重新验证死链：文件已恢复则正常启动，仍死链才走搜索弹窗
//     （拦截逻辑在 gui_launch.go 的 launchRowFiles / launchRowHotkey）；
//   - 弹窗无标题栏（没有 X 行）、点击外部即关闭、宽度与主窗口绑定（拖拽
//     主窗口时一同变化）、屏幕居中、滚轮上下选择、单击/回车启动；
//   - 弹窗激活抢焦点：主窗口收不到按键消息，序号快速启动快捷键天然失效；
//   - Everything 未运行 / 没搜到（含超时、结果全被屏蔽）时回主线程弹系统
//     模态框提示（见 gui_launch.go tryDeadFix 的 showNoResult），其余
//     查询失败路径不另报错。

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"claunch-search/libs/win"
)

// ---- 版本号文件夹判定与搜索串构造（纯函数，可单测）----

var evVersionDirRe = regexp.MustCompile(`^[vV]?[0-9._-]+$`)

// evIsVersionDir 判断目录名是否为版本号文件夹：只有纯数字与 ._- 组合
// （可带 v/V 前缀，允许 . 开头如 .1），且至少含一个数字（纯符号串如 --- 不算）。
func evIsVersionDir(name string) bool {
	if !evVersionDirRe.MatchString(name) {
		return false
	}
	s := name
	if s[0] == 'v' || s[0] == 'V' {
		s = s[1:]
	}
	return strings.ContainsAny(s, "0123456789")
}

// evDeadSearchPattern 从死链路径构造 Everything 搜索串（主串 + 备用串）：
//   - 程序所在文件夹非版本号：主串取最后两级「文件夹名\文件名」（Everything
//     按完整路径子串匹配，已实测可靠），如 D:\MyApp\MyApp.exe
//     -> MyApp\MyApp.exe；
//   - 版本号文件夹：主串「上级文件夹\*\文件名」。Everything 1.5 实测支持
//     路径内通配（* 恰好占位一级目录、不匹配空段，见 evdeadpick_test.go），
//     如 ...\My App Suite\1.0.2.310\MyApp.exe -> My App Suite\*\MyApp.exe。
//     版本目录已在盘根（无上级可用）时主串退化为仅文件名（其本身就是全局
//     搜索）；
//   - 备用串恒为仅文件名：主串无结果（程序目录整个被改名/搬家，精确模式
//     匹配不到）时的兜底，由调用方在主串查询为空后再查一次（见
//     gui_launch.go 的 tryDeadFix），结果同样按修改时间倒序、最新在前。
//
// 两串均整串加引号：Everything 语法里空格是分词符、- 是排除前缀等，含
// 「My Copy - 2」这类名字不加引号会被拆解成多 token 导致主串 0 结果
// （实测复现，进而误触发备用串全局搜索）；引号内整体子串匹配、* 通配仍
// 生效（实测 "My Copy - 2\*\MyApp.exe" 正常命中）。名字内的 " 剔除，防止
// 截断引号锚定。
//
// 路径无法解析（无文件夹层级等）主串返回空串（不执行死链寻找）。
func evDeadSearchPattern(path string) (primary, fallback string) {
	dir := filepath.Dir(path)
	file := filepath.Base(path)
	if dir == "." || dir == "" || file == "" || dir == file {
		return "", ""
	}
	q := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, "") + `"` }
	folder := filepath.Base(dir)
	if !evIsVersionDir(folder) {
		return q(folder + "\\" + file), q(file)
	}
	if gp := filepath.Dir(dir); gp != dir {
		if base := filepath.Base(gp); base != "." && base != `\` && base != `/` && !strings.Contains(base, ":") {
			return q(base + `\*\` + file), q(file)
		}
	}
	return q(file), "" // 版本目录在盘根：仅文件名即全局兜底，无需重复备用串
}

// ---------------------------------------------------------------------------
// 死链选择弹窗：自绘无边框 popup（仿 hoverTip 的 RegisterClass/CreateWindowEx
// 模式，不依赖 walk Dialog）。单例：同一时刻只允许一个弹窗。
// ---------------------------------------------------------------------------

const (
	evDeadPickClass  = "CLaunchSearch_EvDeadPick"
	evDeadMaxVisible = 7 // 最多同时显示的行数，超出滚动选择
	// 弹窗宽度相对主窗口客户区的缩进（左右各，用户选定）：主窗口有边框，
	// 弹窗嵌在边框内，同时抵消阴影外扩造成的视觉超宽。
	evDeadPickInset = 8
	// DrawText[Ex] 格式标志（lxn/win 未导出，自声明）。
	dtLeft        = 0x0000
	dtRight       = 0x0002
	dtVCenter     = 0x0004
	dtSingleLine  = 0x0020
	dtEndEllipsis = 0x8000
)

// workAreaOf 返回 hwnd 所在显示器的工作区矩形（排除任务栏，多显示器取
// 最近显示器）。取不到（窗口未创建 / 枚举失败）时回退整个虚拟屏幕矩形，
// 保证返回的坐标值恒可用。弹窗/气泡 clamp 位置都用它，避免被任务栏遮挡。
func workAreaOf(hwnd win.HWND) (x, y, w, h int) {
	if hmon := win.MonitorFromWindow(hwnd, win.MONITOR_DEFAULTTONEAREST); hmon != 0 {
		var mi win.MONITORINFO
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if win.GetMonitorInfo(hmon, &mi) {
			return int(mi.RcWork.Left), int(mi.RcWork.Top),
				int(mi.RcWork.Right - mi.RcWork.Left), int(mi.RcWork.Bottom - mi.RcWork.Top)
		}
	}
	return int(win.GetSystemMetrics(win.SM_XVIRTUALSCREEN)), int(win.GetSystemMetrics(win.SM_YVIRTUALSCREEN)),
		int(win.GetSystemMetrics(win.SM_CXVIRTUALSCREEN)), int(win.GetSystemMetrics(win.SM_CYVIRTUALSCREEN))
}

type evDeadRow struct {
	name    string    // 名称（文件名）
	path    string    // 完整路径
	modTime time.Time // 修改时间（悬停提示用，Everything 查询返回）
	created time.Time // 创建时间（悬停提示用；未请求/失败为零值）
	size    uint64    // 文件大小字节数（悬停「大小」行；目录/未知为 0）
	target  string    // lnk 指向路径（悬停「目标」行；非 lnk 为空则显示路径本身）
	runKey  string    // RunLog 计数键（悬停「启动次数」行 + 启动时计数）
}

type evDeadPick struct {
	hwnd win.HWND
	rows []evDeadRow
	sel  int // 绝对选中索引（悬停直选时 = offset + 悬停行）
	// offset 是显示起点（滚轮选择时 = sel，选中槽固定在第一行）；
	// hoverRow 是当前悬停的视口内行号（-1 = 无悬停；悬停时高亮跟随鼠标、
	// offset 冻结不滚动）。
	offset   int
	hoverRow int
	// wheelAccum 滚轮增量跨消息累积：触控板产生高频小 delta 消息（每条
	// ±20~±60），按条滚一行会过快（用户反馈）；凑满一格（±120）才滚一行。
	wheelAccum int32
	mw         win.HWND // 主窗口（宽度/位置绑定）
	le         win.HWND // 搜索框（关闭后回焦点）
	lv         win.HWND // 结果列表（被点击行定位用）
	row        int      // 被点击的行号（弹窗原位叠在该行上）
	// param / isAdmin / isStdUser 是原死链按钮的参数与权限级别：启动 ev 结果
	// 时继承。开关 DeadFixParam（默认开启）在捕获处判断——gui_launch.go
	// tryDeadFix 组装本结构时按开关决定是否带原按钮参数/权限，这里照收即用。
	param     string
	isAdmin   bool // 原按钮「以管理员身份运行」→ runas 提权启动
	isStdUser bool // 原按钮 CLaunch2 级别 → 降权到标准用户启动
	font      win.HFONT
	rowH      int // 行高（像素，含标题行）：按字号自适应，不跟主列表行高
	noW       int // 序号列宽（逻辑 40px 按 DPI 缩放，与主列表序号列物理宽度对齐）
}

// 半行「上一项」提示区：两条及以上结果时，选中槽上方多露出半个上一条
// （用户选定），避免误以为只有一条。空间在布局/绘制中恒预留。
var (
	evDeadPickClsOnce sync.Once
	evDeadPickCb      = syscall.NewCallback(evDeadPickWndProc)
	evDeadPickWin     *evDeadPick
)

// evDeadPickOpen 打开死链选择弹窗（主线程调用；已有弹窗时先关闭旧的）。
// results 为已过滤的候选；mwHwnd 主窗口句柄（宽度/位置绑定），leHwnd 搜索框
// 句柄（关闭后回焦点），lvHwnd 结果列表句柄与 row 被点击行号（弹窗原位叠在
// 该行上——只搜到 1 个结果时再点同一下即启动）；param 与 isAdmin/isStdUser
// 是原死链按钮的参数与权限级别（启动 ev 结果时继承，见 evDeadPickLaunch）；
// dpi 用于建字体与缩放布局。
func evDeadPickOpen(mwHwnd, leHwnd, lvHwnd win.HWND, row, dpi int, param string, isAdmin, isStdUser bool, results []evResult) {
	evDeadPickClose()
	if len(results) == 0 || mwHwnd == 0 {
		return
	}
	evDeadPickClsOnce.Do(func() {
		hinst := win.GetModuleHandle(nil)
		wc := win.WNDCLASSEX{
			CbSize:        uint32(unsafe.Sizeof(win.WNDCLASSEX{})),
			Style:         win.CS_DROPSHADOW, // 弹窗阴影（与悬停气泡同款），无边框窗口不明显的问题
			LpfnWndProc:   evDeadPickCb,
			HInstance:     hinst,
			LpszClassName: syscall.StringToUTF16Ptr(evDeadPickClass),
			// 系统窗口色背景刷兜底：WM_PAINT 前的擦背景阶段不闪黑底。
			HbrBackground: win.HBRUSH(win.COLOR_WINDOW + 1),
		}
		win.RegisterClassEx(&wc)
	})

	d := &evDeadPick{mw: mwHwnd, le: leHwnd, lv: lvHwnd, row: row, param: param,
		isAdmin: isAdmin, isStdUser: isStdUser, sel: 0, hoverRow: -1}
	for _, r := range results {
		d.rows = append(d.rows, evDeadRow{
			name:    filepath.Base(r.Path),
			path:    r.Path,
			modTime: r.ModTime,
			created: r.CreatedTime,
			size:    r.Size,
			target:  r.Target,
			runKey:  r.Path + "\t", // 与 ev 按钮的 RunLog 键一致（File\tParameter，参数为空）
		})
	}
	// 字体与主窗口一致（makeHFONT 见 hover.go）。
	fn := ""
	size := 10
	if activeCfg != nil {
		fn = activeCfg.FontName
		size = activeCfg.FontSize
	}
	if fn == "" {
		fn = "Microsoft YaHei UI"
	}
	d.font = makeHFONT(fn, size, dpi)

	// 行高与序号列宽按当前 DPI 自适应。弹窗纯文字、没有图标，若沿用主列表
	// 的「图标+留白」行高，100% 缩放下会行高巨大、文字渺小（比例失调；175%
	// 缩放下行高/字高恰好 ≈ 2:1 看着正常）。这里固定为 2×实测字高，任意
	// DPI 下与 175% 的视觉比例一致；序号列宽按逻辑 40px 缩放，与主列表的
	// 序号列（ColNo）物理宽度对齐（悬停/绘制的列定位都用 d.noW）。
	measureDC := win.GetDC(0)
	oldFont := win.SelectObject(measureDC, win.HGDIOBJ(d.font))
	var tm win.TEXTMETRIC
	win.GetTextMetrics(measureDC, &tm)
	win.SelectObject(measureDC, oldFont)
	win.ReleaseDC(0, measureDC)
	if th := int(tm.TmHeight); th > 0 {
		d.rowH = 2 * th
	}
	if d.rowH < 20 {
		d.rowH = 20
	}
	d.noW = int(win.MulDiv(40, int32(dpi), 96))
	if d.noW < 20 {
		d.noW = 20
	}

	// 尺寸与位置：对齐结果列表可视区（排除垂直滚动条，用户选定——弹窗嵌在
	// 主窗口边框内；滚动条在列表右侧，弹窗右缘 = 滚动条左缘 - 缩进）。
	// lv 不可用时回退主窗口客户区。
	var mwrc win.RECT
	win.GetClientRect(mwHwnd, &mwrc)
	pt := win.POINT{}
	win.ClientToScreen(mwHwnd, &pt)
	lvLeft, lvW := int(pt.X), int(mwrc.Right-mwrc.Left)
	if lvHwnd != 0 {
		var lvrc win.RECT
		win.GetWindowRect(lvHwnd, &lvrc)
		if lvrc.Right > lvrc.Left {
			lvLeft, lvW = int(lvrc.Left), int(lvrc.Right-lvrc.Left)
		}
	}
	scrollW := int(win.GetSystemMetrics(win.SM_CXVSCROLL))
	// 左右对称缩进（用户选定）：左缘让出「滚动条宽 + 缩进」，与右侧滚动条
	// 让出量对称，弹窗在列表控件内水平居中——不贴边、不盖滚动条。
	if lvW > 2*(scrollW+evDeadPickInset) {
		lvW = lvW - 2*(scrollW+evDeadPickInset)
	}
	x := lvLeft + scrollW + evDeadPickInset
	w := lvW
	if w < 200 {
		w = 200
	}
	// 高 = 标题行 + 半行上一项提示区 + min(结果数, 可见上限) × 行高。
	// 半行提示区空间恒预留：绘制时第一条永远从 rowH+rowH/2 开始画（两条
	// 及以上时该区域显示上一条的下半截，单条时留背景）。之前只在两条及
	// 以上时加这半行，单条结果时窗口矮半行、第一行下半截被窗口底裁掉。
	vis := len(d.rows)
	if vis > evDeadMaxVisible {
		vis = evDeadMaxVisible
	}
	h := (1+vis)*d.rowH + d.rowH/2

	// 顶部：标题行放在被点击行的上方（弹窗顶 = 行顶 - 标题行高），使第一条
	// 结果正好叠在被点击行上——原地再点一下即启动第一条（双击直接打开）。
	// 再让出半行「上一项」提示区（恒预留，与高度计算一致，见上方 h）。
	y := evDeadRowTop(lvHwnd, row)
	if y == 0 {
		y = pt.Y // 行不可见/异常：兜底主窗口客户区顶部
	}
	y -= int32(d.rowH) // 标题行移到点击行上方
	y -= int32(d.rowH / 2)

	// 超出屏幕工作区时 clamp（至少完整可见；点击行在屏幕最顶部时标题行
	// 放不下，整体下移，第一条结果不再正对点击位置——屏幕边界优先）。
	_, workY, _, workH := workAreaOf(lvHwnd)
	if int(y)+h > workY+workH {
		y = int32(workY + workH - h)
	}
	if y < int32(workY) {
		y = int32(workY)
	}

	hinst := win.GetModuleHandle(nil)
	// WS_EX_TOOLWINDOW：工具窗口不进任务栏 / Alt+Tab（否则弹窗出现时任务栏
	// 多出一个图标；与历史弹窗 / 悬停气泡同款样式）。
	hwnd := win.CreateWindowEx(win.WS_EX_TOOLWINDOW, syscall.StringToUTF16Ptr(evDeadPickClass), nil,
		win.WS_POPUP, int32(x), y, int32(w), int32(h), 0, 0, hinst, nil)
	if hwnd == 0 {
		if d.font != 0 {
			win.DeleteObject(win.HGDIOBJ(d.font))
		}
		return
	}
	d.hwnd = hwnd
	evDeadPickWin = d
	// 激活并抢焦点：主窗口失活收不到按键，序号快捷键天然失效（用户选定）。
	win.ShowWindow(hwnd, win.SW_SHOW)
	win.SetFocus(hwnd)
	win.InvalidateRect(hwnd, nil, true)
	win.UpdateWindow(hwnd)
}

// evDeadRowTop 返回结果列表指定行顶部的屏幕 y 坐标
// （LVM_GETSUBITEMRECT 取客户区行矩形 + ClientToScreen 转屏幕）。
// 行不可见（滚动区外）或参数无效返回 0，调用方自行兜底。
func evDeadRowTop(lv win.HWND, row int) int32 {
	if lv == 0 || row < 0 {
		return 0
	}
	var rc win.RECT
	rc.Top = 0 // 子项 0（行矩形与具体列无关）
	rc.Left = win.LVIR_BOUNDS
	win.SendMessage(lv, win.LVM_GETSUBITEMRECT, uintptr(row), uintptr(unsafe.Pointer(&rc)))
	if rc.Top == 0 && rc.Bottom == 0 {
		return 0
	}
	pt := win.POINT{X: 0, Y: rc.Top}
	win.ClientToScreen(lv, &pt)
	return pt.Y
}

// evDeadPickClose 关闭弹窗并回焦点到搜索框。主线程调用。
func evDeadPickClose() {
	d := evDeadPickWin
	if d == nil {
		evDeadTipHide()
		return
	}
	evDeadPickWin = nil
	evDeadTipHide() // 收起路径悬停气泡
	if d.font != 0 {
		win.DeleteObject(win.HGDIOBJ(d.font))
	}
	if d.hwnd != 0 {
		win.DestroyWindow(d.hwnd)
	}
	// 焦点回搜索框（ESC 关闭时用户继续输入；点击外部时焦点已自然转移，无害）。
	if d.le != 0 {
		r, _, _ := procEvIsWindow.Call(uintptr(d.le))
		if r != 0 {
			win.SetFocus(d.le)
		}
	}
}

var procEvIsWindow = user32Mod.NewProc("IsWindow")

// evDeadPickSyncPos 主窗口移动/缩放时同步弹窗位置与宽度：左边缘始终对齐
// 主窗口客户区、顶部贴住被点击行（行矩形实时重取，滚动/移动后仍贴住）。
// 由 wndproc.go 的 mwWndProc WM_MOVE / WM_SIZE 分支调用。
func evDeadPickSyncPos() {
	d := evDeadPickWin
	if d == nil || d.hwnd == 0 {
		return
	}
	// 左边缘 = 结果列表可视区左（排除滚动条）+ 缩进；宽 = 可视区宽 - 2×缩进
	// （用户选定：嵌在主窗口边框内，滚动条让在弹窗右侧）。
	pt := win.POINT{}
	win.ClientToScreen(d.mw, &pt)
	var mwrc win.RECT
	win.GetClientRect(d.mw, &mwrc)
	lvLeft, lvW := int(pt.X), int(mwrc.Right-mwrc.Left)
	if d.lv != 0 {
		var lvrc win.RECT
		win.GetWindowRect(d.lv, &lvrc)
		if lvrc.Right > lvrc.Left {
			lvLeft, lvW = int(lvrc.Left), int(lvrc.Right-lvrc.Left)
		}
	}
	scrollW := int(win.GetSystemMetrics(win.SM_CXVSCROLL))
	// 左右对称缩进（与 evDeadPickOpen 同款）：左缘让出「滚动条宽 + 缩进」。
	if lvW > 2*(scrollW+evDeadPickInset) {
		lvW = lvW - 2*(scrollW+evDeadPickInset)
	}
	w := lvW
	if w < 200 {
		w = 200
	}
	x := lvLeft + scrollW + evDeadPickInset
	// 高度不变（取当前窗口矩形）。
	var wr win.RECT
	win.GetWindowRect(d.hwnd, &wr)
	h := wr.Bottom - wr.Top
	// 顶部贴住被点击行上方（标题行在行上方、第一条结果正对点击行，见
	// evDeadPickOpen；半行「上一项」提示区恒让出）；行不可见时保持当前 y。
	y := evDeadRowTop(d.lv, d.row)
	if y == 0 {
		y = wr.Top
	} else {
		y -= int32(d.rowH)
		y -= int32(d.rowH / 2)
	}
	// 工作区 clamp（弹窗已存在，用弹窗所在显示器）。
	_, workY, _, workH := workAreaOf(d.hwnd)
	if int(y)+int(h) > workY+workH {
		y = int32(workY + workH - int(h))
	}
	if y < int32(workY) {
		y = int32(workY)
	}
	win.SetWindowPos(d.hwnd, 0, int32(x), y, int32(w), h,
		win.SWP_NOZORDER|win.SWP_NOACTIVATE)
}

// evDeadPickScroll 滚轮/方向键选择（用户选定）：选中槽固定在第一行
// （offset = sel），列表滚动——「第二条滚到第一条的位置」；滚动清除悬停。
func evDeadPickScroll(d *evDeadPick, delta int) {
	n := len(d.rows)
	if n == 0 {
		return
	}
	sel := d.sel + delta
	if sel < 0 {
		sel = 0
	}
	if sel >= n {
		sel = n - 1
	}
	if sel != d.sel || d.hoverRow != -1 {
		evDeadTipHide() // 滚动时收起路径气泡
		d.sel = sel
		d.offset = sel
		d.hoverRow = -1
		win.InvalidateRect(d.hwnd, nil, true)
		// 同步重绘：快速滚动逐格渲染，中间项不会被消息队列吞掉
		// （用户反馈快速滚动会跳格、忽略中间项）。
		win.UpdateWindow(d.hwnd)
	}
}

// evDeadPickHover 鼠标悬停直选（用户选定）：悬停所在行即选中，高亮跟随鼠标，
// offset 冻结不滚动；移出（WM_MOUSELEAVE）后回选中槽。首次悬停时启用
// 鼠标离开通知（TrackMouseEvent，重复调用无害）。
func evDeadPickHover(d *evDeadPick, lp uintptr) {
	x := int32(uint16(lp))
	y := int32(uint16(lp >> 16))
	// 视口内行号（标题行 + 半行提示区之下）。
	k := (int(y) - d.rowH - d.rowH/2) / d.rowH
	if k < 0 || k >= evDeadMaxVisible {
		evDeadTipHide()
		return
	}
	abs := d.offset + k
	if abs < 0 || abs >= len(d.rows) {
		evDeadTipHide() // 空行区（滚到末尾的留白）
		return
	}
	if d.hoverRow != k || d.sel != abs {
		d.hoverRow = k
		d.sel = abs
		win.InvalidateRect(d.hwnd, nil, true)
	}
	// 路径列悬停：显示与 ev 结果同款的多行悬停气泡（用户选定统一：
	// 名称/修改时间/创建时间/启动次数/目标，见 buildEvTipText）。
	// 列布局与绘制一致：序号列 d.noW + 名称列 32%。
	var rc win.RECT
	win.GetClientRect(d.hwnd, &rc)
	noW := d.noW
	nameW := (int(rc.Right-rc.Left) - noW) * 32 / 100
	if int(x) > noW+nameW+6 {
		row := d.rows[abs]
		count := 0
		if runLogCounts != nil {
			count = runLogCounts[row.runKey]
		}
		pt := win.POINT{X: x, Y: y}
		win.ClientToScreen(d.hwnd, &pt)
		evDeadTipShow(buildEvTipText(row.name, row.size, row.modTime, row.created, count,
			evTipTarget(row.path, row.target)), pt.X, pt.Y)
	} else {
		evDeadTipHide()
	}
	var tme win.TRACKMOUSEEVENT
	tme.CbSize = uint32(unsafe.Sizeof(tme))
	tme.DwFlags = win.TME_LEAVE
	tme.HwndTrack = d.hwnd
	win.TrackMouseEvent(&tme)
}

// evDeadPickLaunch 启动选中行（弹窗内单击/回车/右键菜单触发，主线程）。
// 启动时继承原死链按钮的「参数」「权限级别」（用户选定，受设置开关
// DeadFixParam 控制）：<clipboard> 标记与主窗口启动一致地展开
// （expandClipboardParam 见 launch.go）；权限级别与主窗口 launchWithExtra
// 一致——CLaunch2 级别降权启动（launchStandardUser），管理员 runas 提权。
func evDeadPickLaunch(d *evDeadPick, idx int) {
	if idx < 0 || idx >= len(d.rows) {
		return
	}
	path := d.rows[idx].path
	params := ""
	if d.param != "" {
		// 目标可能是 .bat/.cmd：剪贴板文本先转义（见 launch.go 的
		// expandClipboardParamFor / escapeCmdMeta）。
		params = expandClipboardParamFor(d.param, path)
	}
	// 与主列表启动一致：替代程序启动也记录启动次数（RunLog 按路径 key，
	// 悬停「启动次数」行随之增长——incrementRunLog 同步刷新内存映射，
	// 再次悬停即显示新次数）。
	if activeCfg != nil && activeCfg.recordLaunchCount() {
		if cerr := incrementRunLog(runLogPath, &Button{File: path}); cerr != nil {
			reportRunLogError(cerr)
		}
	}
	evDeadPickClose()
	// 失败时系统弹原生报错框（shellLaunch 的默认 UI，见 launch.go）；
	// 降权路径退回普通 open（见 privilege.go，尽力而为不打扰用户）。
	if d.isStdUser {
		_ = launchStandardUser(path, params, "")
		return
	}
	verb := "open"
	if d.isAdmin {
		verb = "runas"
	}
	_ = shellLaunch(verb, path, params, "")
}

// evDeadPickWndProc 弹窗窗口过程：失活关闭、滚轮/键盘/鼠标选择与启动、自绘。
func evDeadPickWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	d := evDeadPickWin
	if d == nil || d.hwnd != hwnd {
		return win.DefWindowProc(hwnd, msg, wp, lp)
	}
	switch msg {
	case win.WM_ERASEBKGND:
		return 1 // 背景在 WM_PAINT 里统一画，防闪烁
	case win.WM_PAINT:
		evDeadPickPaint(d)
		return 0
	case win.WM_ACTIVATE:
		// 点击弹窗外部（主窗口/其它程序）→ 失活 → 关闭（用户选定）。
		if wp == 0 { // WA_INACTIVE
			evDeadPickClose()
			return 0
		}
	case win.WM_MOUSEWHEEL:
		// 滚轮上下滚动选择（wParam 高字是 delta，正 = 向上滚动 = 选上一项）；
		// 选中槽固定在第一行，列表滚动（见 evDeadPickScroll）。
		// delta 跨消息累积，凑满一格（±120 的倍数）才滚相应行数：
		// 触控板高频小 delta 按条滚一行会过快（用户反馈），鼠标滚轮
		// 一格 120 仍滚一行，行为与系统滚轮语义一致。
		delta := int32(int16(uint16(wp >> 16)))
		d.wheelAccum += delta
		for d.wheelAccum >= 120 {
			d.wheelAccum -= 120
			evDeadPickScroll(d, -1) // 上滚：选上一项
		}
		for d.wheelAccum <= -120 {
			d.wheelAccum += 120
			evDeadPickScroll(d, 1) // 下滚：选下一项
		}
		return 0
	case win.WM_MOUSEMOVE:
		// 鼠标悬停直选（用户选定）：悬停所在行即选中，高亮跟随鼠标。
		evDeadPickHover(d, lp)
		return 0
	case win.WM_MOUSELEAVE:
		// 移出弹窗：清除悬停，选中回选中槽；**列表不滚动**（用户选定：
		// 鼠标移动只是预览高亮，滚动只由滚轮/方向键触发）。
		evDeadTipHide()
		if d.hoverRow != -1 {
			d.hoverRow = -1
			d.sel = d.offset
			win.InvalidateRect(d.hwnd, nil, true)
		}
		return 0
	case win.WM_LBUTTONDOWN:
		// 单击行即启动（用户选定：滚轮/悬停选择，鼠标/回车启动）。
		// 命中坐标需偏移标题行与半行提示区。
		y := int32(uint16(lp >> 16))
		k := (int(y) - d.rowH - d.rowH/2) / d.rowH
		if k >= 0 {
			evDeadPickLaunch(d, d.offset+k)
		}
		return 0
	case win.WM_CONTEXTMENU:
		// 右键菜单（用户选定）：仅「打开」与「打开父文件夹」两项。
		evDeadTipHide()
		sx := int32(uint16(lp))
		sy := int32(uint16(lp >> 16))
		if sx == -1 && sy == -1 { // 键盘触发的右键：用当前鼠标位置
			var cp win.POINT
			win.GetCursorPos(&cp)
			sx, sy = cp.X, cp.Y
		}
		hmenu := win.CreatePopupMenu()
		if hmenu != 0 {
			procAppendMenuW.Call(uintptr(hmenu), uintptr(win.MF_STRING), 1001,
				uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr("打开"))))
			procAppendMenuW.Call(uintptr(hmenu), uintptr(win.MF_STRING), 1002,
				uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr("打开父文件夹"))))
			id := uint16(win.TrackPopupMenuEx(hmenu, win.TPM_RETURNCMD|win.TPM_LEFTBUTTON,
				sx, sy, hwnd, nil))
			win.DestroyMenu(hmenu)
			switch id {
			case 1001:
				evDeadPickLaunch(d, d.sel)
			case 1002:
				if d.sel >= 0 && d.sel < len(d.rows) {
					evDeadOpenParentFolder(d.rows[d.sel].path)
				}
			}
		}
		return 0
	case win.WM_KEYDOWN:
		switch wp {
		case win.VK_RETURN:
			evDeadPickLaunch(d, d.sel)
			return 0
		case win.VK_UP:
			evDeadPickScroll(d, -1)
			return 0
		case win.VK_DOWN:
			evDeadPickScroll(d, 1)
			return 0
		case win.VK_ESCAPE:
			evDeadPickClose()
			return 0
		}
	}
	return win.DefWindowProc(hwnd, msg, wp, lp)
}

// evDeadPickColors 弹窗配色。注意：浅色主题 themeLight 只给自绘气泡配了色，
// ListFG/SelBG/SelFG 全是零值（黑色）——直接取用会把选中行画成纯黑块、文字
// 黑底黑字（用户反馈的「纯黑一条」）。浅色改用系统颜色（窗口/文字/高亮），
// 深色用 themeDark 的字段（均有值）。
// 选中行用主窗口列表的实际选中色（用户实测提供）：浅色 #CCE8FF、深色 #2E4A64。
func evDeadPickColors() (bg, fg, selBG, selFG win.COLORREF) {
	if activeCfg != nil && activeCfg.DarkMode {
		th := themeFor(true)
		return win.COLORREF(th.WindowBG), win.COLORREF(th.ListFG),
			win.RGB(0x2E, 0x4A, 0x64), win.COLORREF(th.ListFG)
	}
	return win.COLORREF(win.GetSysColor(win.COLOR_WINDOW)), win.COLORREF(win.GetSysColor(win.COLOR_WINDOWTEXT)),
		win.RGB(0xCC, 0xE8, 0xFF), win.COLORREF(win.GetSysColor(win.COLOR_WINDOWTEXT))
}

// evDeadPickPaint 自绘弹窗内容：底色 + 行列表（选中行高亮）+ 两列文本。
func evDeadPickPaint(d *evDeadPick) {
	var ps win.PAINTSTRUCT
	hdc := win.BeginPaint(d.hwnd, &ps)
	if hdc == 0 {
		return
	}
	defer win.EndPaint(d.hwnd, &ps)

	var rc win.RECT
	win.GetClientRect(d.hwnd, &rc)
	w := int(rc.Right - rc.Left)

	// 双缓冲（用户反馈：滚轮来回滚动有抖动）：所有绘制画到内存 DC，
	// 完成后一次 BitBlt 上屏，消除整窗重绘的闪烁/抖动。
	memDC := win.CreateCompatibleDC(hdc)
	bmp := win.CreateCompatibleBitmap(hdc, rc.Right, rc.Bottom)
	if memDC == 0 || bmp == 0 {
		if memDC != 0 {
			win.DeleteDC(memDC)
		}
		if bmp != 0 {
			win.DeleteObject(win.HGDIOBJ(bmp))
		}
		return
	}
	oldBmp := win.SelectObject(memDC, win.HGDIOBJ(bmp))
	defer func() {
		win.SelectObject(memDC, oldBmp)
		win.DeleteObject(win.HGDIOBJ(bmp))
		win.DeleteDC(memDC)
	}()
	hdc = memDC // 以下全部绘制到内存 DC

	// 结果行文字统一用 ev 结果色（见下方循环），这里只取底色与选中行底色。
	bg, _, selBG, _ := evDeadPickColors()

	// 底色。
	brush := createSolidBrush(bg)
	if brush != 0 {
		fillRect(hdc, &rc, brush)
		win.DeleteObject(win.HGDIOBJ(brush))
	}
	// 四周边框（用户选定：一眼看出是弹窗，与主窗口背景区分）。
	// 颜色与选中行边框一致：浅色深灰黑、深色纯黑；2px 宽。
	var borderColor win.COLORREF
	if activeCfg != nil && activeCfg.DarkMode {
		borderColor = win.RGB(0x00, 0x00, 0x00)
	} else {
		borderColor = win.RGB(0x33, 0x33, 0x33)
	}
	if border := createSolidBrush(borderColor); border != 0 {
		topRC := win.RECT{Left: 0, Top: 0, Right: rc.Right, Bottom: 2}
		fillRect(hdc, &topRC, border)
		bottomRC := win.RECT{Left: 0, Top: rc.Bottom - 2, Right: rc.Right, Bottom: rc.Bottom}
		fillRect(hdc, &bottomRC, border)
		leftRC := win.RECT{Left: 0, Top: 0, Right: 2, Bottom: rc.Bottom}
		fillRect(hdc, &leftRC, border)
		rightRC := win.RECT{Left: rc.Right - 2, Top: 0, Right: rc.Right, Bottom: rc.Bottom}
		fillRect(hdc, &rightRC, border)
		win.DeleteObject(win.HGDIOBJ(border))
	}
	selBrush := createSolidBrush(selBG)
	if selBrush == 0 {
		selBrush = createSolidBrush(win.RGB(0, 120, 215))
	}
	defer func() {
		if selBrush != 0 {
			win.DeleteObject(win.HGDIOBJ(selBrush))
		}
	}()
	// 交错行底色（设置页「交错行颜色」开关）：与主窗口列表同一主题交错色
	// （theme.AltRowBG），奇数行（按绝对行号）涂浅灰/略浅底，滚动时颜色随行移动。
	var altBrush win.HBRUSH
	if activeCfg != nil && activeCfg.AltRows {
		altBrush = createSolidBrush(win.COLORREF(themeFor(activeCfg.DarkMode).AltRowBG))
	}
	if altBrush != 0 {
		defer func() {
			win.DeleteObject(win.HGDIOBJ(altBrush))
		}()
	}

	old := win.SelectObject(hdc, win.HGDIOBJ(d.font))
	defer win.SelectObject(hdc, old)
	win.SetBkMode(hdc, win.TRANSPARENT)

	// 列布局（用户选定：左侧加序号列，与主窗口列表一致）：序号列固定
	// d.noW（逻辑 40px 按 DPI 缩放）右对齐，名称列占剩余空间的 32%，路径列
	// 占剩余。
	noW := d.noW
	nameW := (w - noW) * 32 / 100
	if nameW < 60 {
		nameW = 60
	}
	// 标题行（列头）：# | 名称 | 路径，灰色文字 + 底部 1px 分隔线。
	titleFG := win.COLORREF(win.GetSysColor(win.COLOR_GRAYTEXT))
	lineColor := win.RGB(0xD0, 0xD0, 0xD0)
	if activeCfg != nil && activeCfg.DarkMode {
		titleFG = win.RGB(0x9A, 0x9A, 0x9A)
		lineColor = win.RGB(0x55, 0x55, 0x5A)
	}
	win.SetTextColor(hdc, titleFG)
	titleNo := win.RECT{Left: 6, Top: 0, Right: int32(noW - 6), Bottom: int32(d.rowH)}
	win.DrawTextEx(hdc, syscall.StringToUTF16Ptr("#"), -1, &titleNo,
		dtRight|dtSingleLine|dtVCenter, nil)
	titleName := win.RECT{Left: int32(noW + 10), Top: 0, Right: int32(noW + nameW - 4), Bottom: int32(d.rowH)}
	win.DrawTextEx(hdc, syscall.StringToUTF16Ptr("名称"), -1, &titleName,
		dtLeft|dtSingleLine|dtVCenter, nil)
	titlePath := win.RECT{Left: int32(noW + nameW + 6), Top: 0, Right: int32(w - 10), Bottom: int32(d.rowH)}
	win.DrawTextEx(hdc, syscall.StringToUTF16Ptr("路径"), -1, &titlePath,
		dtLeft|dtSingleLine|dtVCenter, nil)
	lineBrush := createSolidBrush(lineColor)
	if lineBrush != 0 {
		lineRC := win.RECT{Left: 0, Top: int32(d.rowH - 1), Right: rc.Right, Bottom: int32(d.rowH)}
		fillRect(hdc, &lineRC, lineBrush)
		win.DeleteObject(win.HGDIOBJ(lineBrush))
	}

	// 半行「上一项」提示区（用户选定）：两条及以上结果时，选中槽上方露出
	// 半个上一条（offset > 0 时），滚动到第二条也能看到第一条的部分内容，
	// 不会误以为只有一条。文字普通色、不高亮；offset == 0 时留背景。
	// 文字中心对齐半行区顶（只显示下半截），与选中行文字保持正常行距
	// （用户反馈：之前 DT_VCENTER 居中挤压，文字底边贴选中行，像穿模）；
	// 半行区外的上半截用裁剪区裁掉，不污染标题行。
	half := d.rowH / 2
	if d.offset > 0 {
		prev := d.rows[d.offset-1]
		var tm win.TEXTMETRIC
		win.GetTextMetrics(hdc, &tm)
		th := int(tm.TmHeight)
		win.SaveDC(hdc)
		win.IntersectClipRect(hdc, 0, int32(d.rowH), int32(w), int32(d.rowH+half))
		win.SetTextColor(hdc, evTextColor)
		top := d.rowH - th/2
		prevNo := win.RECT{Left: 6, Top: int32(top), Right: int32(noW - 6), Bottom: int32(top + th)}
		win.DrawTextEx(hdc, syscall.StringToUTF16Ptr(strconv.Itoa(d.offset)), -1, &prevNo,
			dtRight|dtSingleLine|dtEndEllipsis, nil)
		prevName := win.RECT{Left: int32(noW + 10), Top: int32(top), Right: int32(noW + nameW - 4), Bottom: int32(top + th)}
		win.DrawTextEx(hdc, syscall.StringToUTF16Ptr(prev.name), -1, &prevName,
			dtLeft|dtSingleLine|dtEndEllipsis, nil)
		prevPath := win.RECT{Left: int32(noW + nameW + 6), Top: int32(top), Right: int32(w - 10), Bottom: int32(top + th)}
		win.DrawTextEx(hdc, syscall.StringToUTF16Ptr(prev.path), -1, &prevPath,
			dtLeft|dtSingleLine|dtEndEllipsis, nil)
		win.RestoreDC(hdc, -1)
	}

	// 结果行：选中槽 = 第一行（offset 处），高亮行 = 悬停行（若有）否则第 0 行。
	// 文字统一用 ev 结果色（evTextColor，与主窗口候补行同色 #f45f01），选中行
	// 底色高亮但文字不变色——与主窗口一致，一眼可辨这些是 Everything 搜出来
	// 的结果（用户选定）。
	// 选中行加 1px 边框：与主窗口列表的普通选中样式一致（用户选定）。
	// 边框加深（用户反馈主窗口的边框更黑）：浅色深灰黑、深色纯黑。
	var selLine win.COLORREF
	if activeCfg != nil && activeCfg.DarkMode {
		selLine = win.RGB(0x00, 0x00, 0x00)
	} else {
		selLine = win.RGB(0x33, 0x33, 0x33)
	}
	lineBrush2 := createSolidBrush(selLine)
	if lineBrush2 != 0 {
		defer func() {
			if lineBrush2 != 0 {
				win.DeleteObject(win.HGDIOBJ(lineBrush2))
			}
		}()
	}
	// 显示窗口从 offset 开始（选中槽固定第一行）；滚到末尾不足部分为背景空行。
	n := len(d.rows)
	vis := n - d.offset
	if vis > evDeadMaxVisible {
		vis = evDeadMaxVisible
	}
	hl := 0
	if d.hoverRow >= 0 && d.hoverRow < vis {
		hl = d.hoverRow
	}
	for k := 0; k < vis; k++ {
		row := d.rows[d.offset+k]
		y := d.rowH + half + k*d.rowH
		if y >= int(rc.Bottom) {
			break
		}
		// 行内容矩形：水平让出 2px 弹窗外边框、底边让出外边框，避免填充把边框
		// 盖掉（交错行开启后奇数行填满全宽会吃掉左右/底部边框，用户反馈）。
		// 顶边行起点恒在标题行之下，不触边框，无需让出。
		rowRC := win.RECT{Left: 2, Top: int32(y), Right: rc.Right - 2, Bottom: int32(y + d.rowH)}
		if rowRC.Bottom > rc.Bottom-2 {
			rowRC.Bottom = rc.Bottom - 2
		}
		if k == hl {
			fillRect(hdc, &rowRC, selBrush)
			// 1px 边框：FrameRect 在行矩形边界上画，与主窗口列表的普通选中
			// 样式一致（frameRect 见 theme.go）。
			if lineBrush2 != 0 {
				frameRect(hdc, &rowRC, lineBrush2)
			}
		} else if altBrush != 0 && (d.offset+k)%2 == 1 {
			// 非选中行的交错底色（选中/悬停行优先于交错色）。
			fillRect(hdc, &rowRC, altBrush)
		}
		win.SetTextColor(hdc, evTextColor)
		// 第一列：序号（右对齐，与主窗口一致）。
		noRC := win.RECT{Left: 6, Top: int32(y), Right: int32(noW - 6), Bottom: int32(y + d.rowH)}
		win.DrawTextEx(hdc, syscall.StringToUTF16Ptr(strconv.Itoa(d.offset+k+1)), -1, &noRC,
			dtRight|dtSingleLine|dtVCenter, nil)
		// 第二列：名称。
		nameRC := win.RECT{Left: int32(noW + 10), Top: int32(y), Right: int32(noW + nameW - 4), Bottom: int32(y + d.rowH)}
		win.DrawTextEx(hdc, syscall.StringToUTF16Ptr(row.name), -1, &nameRC,
			dtLeft|dtSingleLine|dtVCenter|dtEndEllipsis, nil)
		// 第三列：路径。
		pathRC := win.RECT{Left: int32(noW + nameW + 6), Top: int32(y), Right: int32(w - 10), Bottom: int32(y + d.rowH)}
		win.DrawTextEx(hdc, syscall.StringToUTF16Ptr(row.path), -1, &pathRC,
			dtLeft|dtSingleLine|dtVCenter|dtEndEllipsis, nil)
	}

	// 双缓冲收尾：内存内容一次上屏。
	win.BitBlt(ps.Hdc, 0, 0, rc.Right, rc.Bottom, memDC, 0, 0, win.SRCCOPY)
}

// ---------------------------------------------------------------------------
// 路径悬停提示气泡（用户选定）：鼠标悬停路径列时，弹出小气泡显示完整路径
// （路径列文字带省略号截断，气泡显示全量）。自绘小窗、跟随鼠标、不抢焦点。
// ---------------------------------------------------------------------------

const (
	evDeadTipClass = "CLaunchSearch_EvDeadTip"
	evDeadTipPad   = 8 // 气泡内边距（水平）
)

var (
	evDeadTipClsOnce sync.Once
	evDeadTipCb      = syscall.NewCallback(evDeadTipWndProc)
	evDeadTipHwnd    win.HWND
	evDeadTipText    string
)

// evDeadTipFontOf 返回气泡字体：直接复用主窗口悬停气泡的字体（字号跟随设置页
// 「悬停气泡字号」HoverFontSize，用户选定——与主页面悬停气泡完全一致）；
// 未就绪时兜底系统默认 GUI 字体。
func evDeadTipFontOf() win.HFONT {
	if hoverFont != 0 {
		return hoverFont
	}
	return win.HFONT(win.GetStockObject(win.DEFAULT_GUI_FONT))
}

// evDeadTipShow 在鼠标位置下方显示完整路径气泡；text 为空则隐藏。
func evDeadTipShow(text string, screenX, screenY int32) {
	if text == "" {
		evDeadTipHide()
		return
	}
	evDeadTipClsOnce.Do(func() {
		hinst := win.GetModuleHandle(nil)
		wc := win.WNDCLASSEX{
			CbSize:        uint32(unsafe.Sizeof(win.WNDCLASSEX{})),
			Style:         win.CS_DROPSHADOW, // 与主窗口悬停气泡同款阴影
			LpfnWndProc:   evDeadTipCb,
			HInstance:     hinst,
			LpszClassName: syscall.StringToUTF16Ptr(evDeadTipClass),
			HbrBackground: win.HBRUSH(win.COLOR_WINDOW + 1),
		}
		win.RegisterClassEx(&wc)
	})
	// 尺寸：与主窗口悬停气泡复用同一套排版（tipLayoutCached，见 hover.go）——
	// 逐字符测量（中文按字换行、链接高亮），保证两处气泡渲染完全一致。
	// 窗口内容区宽度 = 测量宽度，绘制时 drawRichTip 以该宽度直接命中缓存。
	const maxTipW = 500 // 气泡最大宽度（与主窗口悬停气泡接近）
	tipFont := evDeadTipFontOf()
	hdc := win.GetDC(0)
	old := win.SelectObject(hdc, win.HGDIOBJ(tipFont))
	disp, links, _ := parseTip(text)
	_, w, h := tipLayoutCached(hdc, maxTipW, disp, links, -1, "")
	win.SelectObject(hdc, old)
	win.ReleaseDC(0, hdc)
	w += 2 * evDeadTipPad
	h += 8
	// clamp 到屏幕工作区（气泡悬停在弹窗上，用弹窗所在显示器；弹窗不存在
	// 时 workAreaOf(0) 回退虚拟屏幕矩形，见函数注释）。
	workX, _, workW, _ := workAreaOf(evDeadPickWin.hwnd)
	x := int(screenX)
	y := int(screenY) + 14
	if x+w > workX+workW {
		x = workX + workW - w
	}
	if x < workX {
		x = workX
	}
	// 文本变化才需要强制重绘；仅移动时让系统异步重绘（与主窗口悬停气泡的
	// moveTip 同一策略），避免来回移动时每帧同步重绘造成的闪烁。
	textChanged := evDeadTipText != text
	evDeadTipText = text
	// 句柄失效（弹窗作为 owner 销毁时会连带销毁气泡窗口，用户反馈「气泡
	// 只能显示一次」）时重建；气泡窗口不带 owner，生命周期独立于弹窗。
	if evDeadTipHwnd == 0 || evIsWindow(evDeadTipHwnd) == 0 {
		evDeadTipHwnd = 0
		hinst := win.GetModuleHandle(nil)
		evDeadTipHwnd = win.CreateWindowEx(
			win.WS_EX_TOOLWINDOW|win.WS_EX_NOACTIVATE|win.WS_EX_TOPMOST,
			syscall.StringToUTF16Ptr(evDeadTipClass), nil, win.WS_POPUP,
			int32(x), int32(y), int32(w), int32(h), 0, 0, hinst, nil)
		if evDeadTipHwnd == 0 {
			return
		}
		textChanged = true // 新窗口首帧必须同步绘制
	}
	win.SetWindowPos(evDeadTipHwnd, win.HWND_TOPMOST, int32(x), int32(y), int32(w), int32(h),
		win.SWP_NOACTIVATE)
	win.ShowWindow(evDeadTipHwnd, win.SW_SHOWNOACTIVATE)
	if textChanged {
		win.InvalidateRect(evDeadTipHwnd, nil, true)
		win.UpdateWindow(evDeadTipHwnd)
	}
}

// evDeadTipHide 隐藏气泡（不销毁窗口，下次直接复用）。
func evDeadTipHide() {
	if evDeadTipHwnd != 0 {
		win.ShowWindow(evDeadTipHwnd, win.SW_HIDE)
	}
	evDeadTipText = ""
}

// evIsWindow 判断句柄是否为有效窗口（user32.IsWindow）。
func evIsWindow(hwnd win.HWND) int {
	r, _, _ := procEvIsWindow.Call(uintptr(hwnd))
	return int(r)
}

// evDeadOpenParentFolder 打开选中结果所在文件夹（与主窗口 openParentFolder
// 同款：直接 open 目录，不 /select 定位）。
func evDeadOpenParentFolder(path string) {
	dir := filepath.Dir(path)
	if dir == "" || dir == "." {
		return
	}
	_ = shellLaunch("open", dir, "", "")
}

// evDeadTipWndProc 气泡窗口过程：自绘单行完整路径（配色与主窗口悬停气泡同款）。
func evDeadTipWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case win.WM_ERASEBKGND:
		return 1 // 背景在 WM_PAINT 里画
	case win.WM_PAINT:
		var ps win.PAINTSTRUCT
		hdc := win.BeginPaint(hwnd, &ps)
		if hdc == 0 {
			return 0
		}
		defer win.EndPaint(hwnd, &ps)
		var rc win.RECT
		win.GetClientRect(hwnd, &rc)
		// 双缓冲：所有绘制进内存 DC 后一次 BitBlt 上屏，消除移动重绘的
		// 闪烁（与 evDeadPickPaint 同款；主窗口气泡不强制同步重绘因此无此问题）。
		memDC := win.CreateCompatibleDC(hdc)
		bmp := win.CreateCompatibleBitmap(hdc, rc.Right, rc.Bottom)
		if memDC == 0 || bmp == 0 {
			if memDC != 0 {
				win.DeleteDC(memDC)
			}
			if bmp != 0 {
				win.DeleteObject(win.HGDIOBJ(bmp))
			}
			return 0
		}
		oldBmp := win.SelectObject(memDC, win.HGDIOBJ(bmp))
		defer func() {
			win.SelectObject(memDC, oldBmp)
			win.DeleteObject(win.HGDIOBJ(bmp))
			win.DeleteDC(memDC)
		}()
		hdc = memDC // 以下全部绘制到内存 DC
		th := themeFor(false)
		if activeCfg != nil {
			th = themeFor(activeCfg.DarkMode)
		}
		bg := createSolidBrush(win.COLORREF(th.TipBG))
		if bg != 0 {
			fillRect(hdc, &rc, bg)
			win.DeleteObject(win.HGDIOBJ(bg))
		}
		old := win.SelectObject(hdc, win.HGDIOBJ(evDeadTipFontOf()))
		win.SetTextColor(hdc, win.COLORREF(th.TipFG))
		win.SetBkMode(hdc, win.TRANSPARENT)
		txtRC := win.RECT{Left: int32(evDeadTipPad), Top: 2, Right: rc.Right - int32(evDeadTipPad), Bottom: rc.Bottom - 2}
		// 与主窗口悬停气泡复用同一绘制（drawRichTip，见 hover.go）：
		// 逐字符排版（中文按字换行、链接高亮），渲染完全一致。
		disp, links, _ := parseTip(evDeadTipText)
		drawRichTip(hdc, txtRC, disp, links, win.COLORREF(th.TipFG), hoverLinkColor, -1, "")
		win.SelectObject(hdc, old)
		// 双缓冲收尾：一次性上屏（漏掉这步窗口保持空白）。
		win.BitBlt(ps.Hdc, 0, 0, rc.Right, rc.Bottom, memDC, 0, 0, win.SRCCOPY)
		return 0
	}
	return win.DefWindowProc(hwnd, msg, wp, lp)
}
