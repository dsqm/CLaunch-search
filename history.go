package main

// 搜索历史：记录「启动程序时的搜索词」，存于配置文件 [History] 段
// （见 config.go 的 SearchHistoryEnabled / SearchHistory）。
// 最新在前、去重置顶（大小写不敏感）、上限 50 条（超出删最旧的）；
// * / ?* / !?* 特殊查询与空串不记录。
// 下拉弹窗为自绘 popup（仿 evdeadpick.go 的 evDeadPick 模式）：
// 每行右侧「×」单独删除，底部「清除全部历史记录」按钮，点击外部/失活关闭。
// 所有函数在 UI 线程调用（启动路径与下拉弹窗都在主线程）。

import (
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"claunch-search/libs/win"
)

// maxSearchHistory 是历史记录上限（超出删最旧的）。
const maxSearchHistory = 50

// isSpecialQuery 判断搜索词是否为 * / ?* / !?* 特殊查询（功能命令，
// 不是搜索词，不记录进历史；与 update() 的判定一致）。
func isSpecialQuery(q string) bool {
	return q == "*" || q == "?*" || q == "!?*"
}

// pushSearchHistory 纯逻辑：去重置顶（大小写不敏感）、裁剪到 50 条。
// 返回新列表；不落盘（落盘由 addSearchHistory 负责，便于单测）。
func pushSearchHistory(list []string, q string) []string {
	for i, s := range list {
		if strings.EqualFold(s, q) {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	list = append([]string{q}, list...)
	if len(list) > maxSearchHistory {
		list = list[:maxSearchHistory]
	}
	return list
}

// addSearchHistory 记录一条搜索历史并写回配置文件。
// 开关关闭 / 空串 / 特殊查询时不记录；cfg 为 nil 时静默跳过。
func addSearchHistory(cfg *Config, q string) {
	if cfg == nil || !cfg.SearchHistoryEnabled {
		return
	}
	q = strings.TrimSpace(q)
	if q == "" || isSpecialQuery(q) {
		return
	}
	cfg.SearchHistory = pushSearchHistory(cfg.SearchHistory, q)
	cfg.Save()
}

// removeSearchHistory 删除第 idx 条历史（0=最近一条）并写回配置。
func removeSearchHistory(cfg *Config, idx int) {
	if cfg == nil || idx < 0 || idx >= len(cfg.SearchHistory) {
		return
	}
	cfg.SearchHistory = append(cfg.SearchHistory[:idx], cfg.SearchHistory[idx+1:]...)
	cfg.Save()
}

// clearSearchHistory 清空全部历史并写回配置。
func clearSearchHistory(cfg *Config) {
	if cfg == nil || len(cfg.SearchHistory) == 0 {
		return
	}
	cfg.SearchHistory = nil
	cfg.Save()
}

// ---------------------------------------------------------------------------
// 历史下拉弹窗（自绘 popup，仿 evDeadPick）：
// 行列表（悬停高亮、右侧 × 单独删除、滚轮滚动）+ 底部「清除全部历史记录」。
// ---------------------------------------------------------------------------

const (
	historyPopClass   = "CLaunchSearch_HistoryPop"
	historyMaxVisible = 8      // 最多同时显示的行数，超出滚轮滚动
	historyDelW       = 28     // 每行右侧「×」删除按钮宽度（含边距）
	dtCenter          = 0x0001 // DrawText 水平居中（evdeadpick.go 未定义，自声明）
)

type historyPop struct {
	hwnd   win.HWND
	items  []string // 打开时的历史快照（删除单条后重建）
	sel    int      // 悬停行（-1=无）；-2=悬停底部清除按钮
	offset int      // 滚动偏移（滚轮向下滚动 +1）
	// wheelAccum 滚轮增量跨消息累积：触控板高频小 delta 按条滚一行会
	// 过快（与死链弹窗/主列表同一处理），凑满一格（±120）才滚一行。
	wheelAccum int32
	font       win.HFONT
	rowH       int
	mw         win.HWND // 主窗口（失活关闭用）
	le         win.HWND // 搜索框（回焦点）
}

var (
	historyPopClsOnce sync.Once
	historyPopCb      = syscall.NewCallback(historyPopWndProc)
	historyPopWin     *historyPop

	// historyPopSelect 由 runGUI 赋值：点击历史条目时填入搜索框并立即搜索。
	historyPopSelect func(q string)
)

// historyPopOpen 打开历史下拉弹窗（主线程调用；已打开时先关闭）。
// 历史为空或开关关闭时不打开。le 为搜索框（决定宽度与位置、回焦点）。
func historyPopOpen(mwHwnd, leHwnd win.HWND, dpi int) {
	historyPopClose()
	if mwHwnd == 0 || leHwnd == 0 || activeCfg == nil || !activeCfg.SearchHistoryEnabled {
		return
	}
	if len(activeCfg.SearchHistory) == 0 {
		return
	}
	historyPopClsOnce.Do(func() {
		hinst := win.GetModuleHandle(nil)
		wc := win.WNDCLASSEX{
			CbSize: uint32(unsafe.Sizeof(win.WNDCLASSEX{})),
			// 不用 CS_DROPSHADOW：弹窗紧贴搜索框下方、面积小，系统阴影显得
			// 太重（死链弹窗用阴影是因为它浮在列表行上、需要与内容区分）。
			LpfnWndProc:   historyPopCb,
			HInstance:     hinst,
			LpszClassName: syscall.StringToUTF16Ptr(historyPopClass),
			// 系统窗口色背景刷兜底：WM_PAINT 前的擦背景阶段不闪黑底。
			HbrBackground: win.HBRUSH(win.COLOR_WINDOW + 1),
		}
		win.RegisterClassEx(&wc)
	})

	d := &historyPop{mw: mwHwnd, le: leHwnd, sel: -1}
	d.items = append([]string(nil), activeCfg.SearchHistory...)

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

	// 行高按弹窗字体度量（与自绘气泡一致的行高算法；须先选中字体，
	// 未选字体时 GetTextMetrics 返回的是系统默认字体度量）。
	hdc := win.GetDC(0)
	oldF := win.SelectObject(hdc, win.HGDIOBJ(d.font))
	var tm win.TEXTMETRIC
	win.GetTextMetrics(hdc, &tm)
	if oldF != 0 {
		win.SelectObject(hdc, oldF)
	}
	win.ReleaseDC(0, hdc)
	d.rowH = int(tm.TmHeight) + int(tm.TmExternalLeading) + 6
	if d.rowH < 24 {
		d.rowH = 24
	}

	// 尺寸与位置：宽度 = 搜索框宽度；顶 = 搜索框底 + 2；高度 = 可视行 +
	// 底部清除按钮行。
	var lerc win.RECT
	win.GetWindowRect(leHwnd, &lerc)
	w := int(lerc.Right - lerc.Left)
	if w < 200 {
		w = 200
	}
	vis := len(d.items)
	if vis > historyMaxVisible {
		vis = historyMaxVisible
	}
	h := (vis + 1) * d.rowH // +1 底部「清除全部历史记录」行
	x := int(lerc.Left)
	y := int(lerc.Bottom) + 2
	// 超出屏幕工作区时整体上移（屏幕边界优先；用搜索框所在显示器的工作区，
	// 排除任务栏）。
	_, workY, _, workH := workAreaOf(leHwnd)
	if y+h > workY+workH {
		y = workY + workH - h
	}
	if y < workY {
		y = workY
	}

	hinst := win.GetModuleHandle(nil)
	// WS_EX_TOOLWINDOW：工具窗口不进任务栏 / Alt+Tab（否则展开历史时任务栏
	// 多出一个图标，用户反馈）；与悬停气泡同款样式。
	hwnd := win.CreateWindowEx(win.WS_EX_TOOLWINDOW, syscall.StringToUTF16Ptr(historyPopClass), nil,
		win.WS_POPUP, int32(x), int32(y), int32(w), int32(h), 0, 0, hinst, nil)
	if hwnd == 0 {
		if d.font != 0 {
			win.DeleteObject(win.HGDIOBJ(d.font))
		}
		return
	}
	d.hwnd = hwnd
	historyPopWin = d
	win.ShowWindow(hwnd, win.SW_SHOW)
	win.SetFocus(hwnd) // 抢焦点：主窗口失活收不到按键，关闭路径统一由本弹窗处理
	win.InvalidateRect(hwnd, nil, true)
	win.UpdateWindow(hwnd)
}

// historyPopClose 关闭历史弹窗并回焦点到搜索框（主线程调用，幂等）。
func historyPopClose() {
	d := historyPopWin
	if d == nil {
		return
	}
	historyPopWin = nil
	if d.hwnd != 0 {
		win.DestroyWindow(d.hwnd)
	}
	if d.font != 0 {
		win.DeleteObject(win.HGDIOBJ(d.font))
	}
	if d.le != 0 {
		win.SetFocus(d.le)
	}
}

// historyPopRefresh 删除单条后刷新弹窗内容（items 重建、悬停/偏移修正、重绘）。
func historyPopRefresh() {
	d := historyPopWin
	if d == nil {
		return
	}
	if activeCfg != nil {
		d.items = append([]string(nil), activeCfg.SearchHistory...)
	}
	if len(d.items) == 0 {
		historyPopClose() // 删空了直接关闭
		return
	}
	maxOff := len(d.items) - historyMaxVisible
	if maxOff < 0 {
		maxOff = 0
	}
	if d.offset > maxOff {
		d.offset = maxOff
	}
	d.sel = -1
	win.InvalidateRect(d.hwnd, nil, true)
}

// historyPopHover 处理 WM_MOUSEMOVE：更新悬停行 / 悬停底部清除按钮。
func historyPopHover(d *historyPop, lp uintptr) {
	y := int32(uint16(lp >> 16))
	row := int(y) / d.rowH
	// 行号合法范围：0..可视行-1 是历史条目，最后一行是清除按钮。
	old := d.sel
	if row >= 0 && row < historyMaxVisible && d.offset+row < len(d.items) {
		d.sel = d.offset + row
	} else if row == historyMaxVisible || (len(d.items) <= historyMaxVisible && row == len(d.items)) {
		d.sel = -2 // 底部清除按钮
	} else {
		d.sel = -1
	}
	if d.sel != old {
		win.InvalidateRect(d.hwnd, nil, true)
	}
}

// delLeft 返回行内「×」删除按钮的左缘 x（行宽 - 边距 - 按钮宽）。
func (d *historyPop) delLeft() int32 {
	var rc win.RECT
	win.GetClientRect(d.hwnd, &rc)
	return int32(int(rc.Right-rc.Left) - 6 - historyDelW)
}

// historyPopWndProc 弹窗窗口过程：失活关闭、滚轮滚动、悬停高亮、点击处理、自绘。
func historyPopWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	d := historyPopWin
	if d == nil || d.hwnd != hwnd {
		return win.DefWindowProc(hwnd, msg, wp, lp)
	}
	switch msg {
	case win.WM_ERASEBKGND:
		return 1 // 背景在 WM_PAINT 里统一画，防闪烁
	case win.WM_PAINT:
		historyPopPaint(d)
		return 0
	case win.WM_ACTIVATE:
		// 点击弹窗外部（主窗口/其它程序）→ 失活 → 关闭（与死链弹窗一致）。
		if wp == 0 { // WA_INACTIVE
			historyPopClose()
			return 0
		}
	case win.WM_MOUSEWHEEL:
		// delta 跨消息累积，凑满一格（±120 的倍数）才滚相应行数：
		// 触控板高频小 delta 按条滚一行会过快（与死链弹窗同一处理）。
		delta := int32(int16(uint16(wp >> 16)))
		d.wheelAccum += delta
		maxOff := len(d.items) - historyMaxVisible
		if maxOff < 0 {
			maxOff = 0
		}
		for d.wheelAccum >= 120 {
			d.wheelAccum -= 120
			if d.offset > 0 {
				d.offset--
				win.InvalidateRect(hwnd, nil, true)
			}
		}
		for d.wheelAccum <= -120 {
			d.wheelAccum += 120
			if d.offset < maxOff {
				d.offset++
				win.InvalidateRect(hwnd, nil, true)
			}
		}
		return 0
	case win.WM_MOUSEMOVE:
		historyPopHover(d, lp)
		return 0
	case win.WM_MOUSELEAVE:
		if d.sel != -1 {
			d.sel = -1
			win.InvalidateRect(hwnd, nil, true)
		}
		return 0
	case win.WM_LBUTTONDOWN:
		x := int32(uint16(lp))
		y := int32(uint16(lp >> 16))
		row := int(y) / d.rowH
		// 底部清除按钮行。
		if row == historyMaxVisible || (len(d.items) <= historyMaxVisible && row == len(d.items)) {
			clearSearchHistory(activeCfg)
			historyPopClose()
			return 0
		}
		// 历史条目行：× 区域删除该条，其余区域选中加载。
		if row >= 0 && row < historyMaxVisible && d.offset+row < len(d.items) {
			idx := d.offset + row
			if x >= d.delLeft() && x < d.delLeft()+historyDelW {
				removeSearchHistory(activeCfg, idx)
				historyPopRefresh()
				return 0
			}
			if historyPopSelect != nil {
				historyPopSelect(d.items[idx])
			}
			historyPopClose()
			return 0
		}
		return 0
	case win.WM_KEYDOWN:
		if wp == win.VK_ESCAPE || wp == win.VK_RETURN {
			historyPopClose()
			return 0
		}
	}
	return win.DefWindowProc(hwnd, msg, wp, lp)
}

// historyPopPaint 自绘弹窗：底色 + 历史行（悬停高亮、右侧 ×）+ 底部清除按钮。
func historyPopPaint(d *historyPop) {
	var ps win.PAINTSTRUCT
	hdc := win.BeginPaint(d.hwnd, &ps)
	if hdc == 0 {
		return
	}
	defer win.EndPaint(d.hwnd, &ps)

	var rc win.RECT
	win.GetClientRect(d.hwnd, &rc)

	// 双缓冲：消除整窗重绘的闪烁（与 evDeadPickPaint 同款）。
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

	bg, fg, selBG, selFG := evDeadPickColors()
	delLeft := d.delLeft()

	// 底色 + 细边框（1px 浅灰，用户反馈 2px 深色边框太重——弹窗紧贴搜索框，
	// 边框只用于与主窗口背景轻微区分，不抢眼）。
	brush := createSolidBrush(bg)
	if brush != 0 {
		fillRect(hdc, &rc, brush)
		win.DeleteObject(win.HGDIOBJ(brush))
	}
	var borderColor win.COLORREF
	if activeCfg != nil && activeCfg.DarkMode {
		borderColor = win.RGB(0x5A, 0x5A, 0x5A) // 深色：中灰
	} else {
		borderColor = win.RGB(0xC0, 0xC0, 0xC0) // 浅色：浅灰
	}
	if border := createSolidBrush(borderColor); border != 0 {
		frameRect(hdc, &rc, border) // frameRect 画 1px 矩形边框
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

	old := win.SelectObject(hdc, win.HGDIOBJ(d.font))
	defer win.SelectObject(hdc, old)
	win.SetBkMode(hdc, win.TRANSPARENT)

	// 历史条目行（offset 起最多 historyMaxVisible 行）。
	vis := len(d.items) - d.offset
	if vis > historyMaxVisible {
		vis = historyMaxVisible
	}
	for i := 0; i < vis; i++ {
		idx := d.offset + i
		top := int32(i * d.rowH)
		rowRC := win.RECT{Left: 2, Top: top, Right: rc.Right - 2, Bottom: top + int32(d.rowH)}
		hover := d.sel == idx
		if hover {
			fillRect(hdc, &rowRC, selBrush)
		}
		// 搜索词文本（省略号截断，留出右侧 × 区域）。
		textRC := win.RECT{Left: rowRC.Left + 8, Top: top, Right: delLeft - 4, Bottom: top + int32(d.rowH)}
		if hover {
			win.SetTextColor(hdc, selFG)
		} else {
			win.SetTextColor(hdc, fg)
		}
		win.DrawTextEx(hdc, syscall.StringToUTF16Ptr(d.items[idx]), -1, &textRC,
			dtLeft|dtSingleLine|dtVCenter|dtEndEllipsis, nil)
		// 右侧 × 删除按钮（悬停该行时显示，悬停按钮本身时高亮）。
		delRC := win.RECT{Left: delLeft, Top: top, Right: delLeft + historyDelW, Bottom: top + int32(d.rowH)}
		if hover {
			win.SetTextColor(hdc, selFG)
			win.DrawTextEx(hdc, syscall.StringToUTF16Ptr("×"), -1, &delRC,
				dtCenter|dtSingleLine|dtVCenter, nil)
		}
	}

	// 底部「清除全部历史记录」按钮行：紧跟最后一条历史之后（历史不足
	// 可视上限时按钮行就在末尾，而不是固定画在可视上限处），文字右对齐。
	btnTop := int32(vis * d.rowH)
	btnRC := win.RECT{Left: 2, Top: btnTop, Right: rc.Right - 10, Bottom: btnTop + int32(d.rowH)}
	if d.sel == -2 {
		fillRect(hdc, &btnRC, selBrush)
		win.SetTextColor(hdc, selFG)
	} else {
		win.SetTextColor(hdc, fg)
	}
	win.DrawTextEx(hdc, syscall.StringToUTF16Ptr("清除全部历史记录"), -1, &btnRC,
		dtRight|dtSingleLine|dtVCenter, nil)

	// 双缓冲收尾：一次性 BitBlt 上屏（与 evDeadPickPaint 同款；漏掉这步
	// 全部绘制都留在内存 DC，弹窗显示为空白/透明）。
	win.BitBlt(ps.Hdc, 0, 0, rc.Right, rc.Bottom, memDC, 0, 0, win.SRCCOPY)
}
