package main

import (
	"syscall"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
)


func attachMainWndProc(mw *walk.MainWindow) {
	if mw == nil {
		return
	}
	hwnd := mw.Handle()
	if _, ok := mwWndProcs[hwnd]; ok {
		return
	}
	orig := win.SetWindowLongPtr(hwnd, win.GWLP_WNDPROC, uintptr(mwWndProcCb))
	mwWndProcs[hwnd] = uintptr(orig)
}

func mwWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	if keyMsgHotkey(msg, wp, lp) {
		return 0 // 已处理，不再转发
	}
	// 失去焦点/失活立即收起悬停气泡（用户选定，事件驱动不依赖 Poll 轮询）：
	// 系统报错弹窗（如「Windows 找不到文件」）弹出时主窗口会失焦/失活，而此刻
	// 主线程可能正阻塞在 ShellExecuteEx 里，后台轮询经 Synchronize 回主线程
	// 根本跑不起来，置顶气泡就会一直盖在弹窗上。窗口消息由弹窗的模态循环分派，
	// 这里收到即可立刻隐藏。
	switch msg {
	case win.WM_SIZE, win.WM_MOVE:
		// 死链选择弹窗与主窗口绑定：拖拽/移动/缩放时一同变化（见 evdeadpick.go）。
		evDeadPickSyncPos()
	case win.WM_KILLFOCUS:
		if hoverRef != nil {
			hoverRef.hide()
		}
	case win.WM_ACTIVATE, win.WM_NCACTIVATE, win.WM_ACTIVATEAPP:
		if wp == 0 && hoverRef != nil { // WA_INACTIVE / 取消激活
			hoverRef.hide()
		}
	}
	// 主窗口自身聚焦（点击空白处）时 ESC 同样生效。
	if msg == win.WM_KEYDOWN && wp == win.VK_ESCAPE && escKeyFunc != nil {
		if escKeyFunc() {
			return 0
		}
	}
	// 双击标题栏切换置顶；返回 0 吞掉消息，替代系统默认的「双击最大化」。
	if msg == win.WM_NCLBUTTONDBLCLK && wp == htCaption && topmostMW != nil {
		toggleTopmost(topmostMW)
		return 0
	}
	// 跨屏 DPI 变化：先让 walk 完成重排（FormBase 内置 WM_DPICHANGED——按新
	// DPI 重挂全部字体、applyDPIToDescendants 重排布局、套用系统建议矩形、
	// 重建 ImageList），再执行应用层补充刷新（悬停气泡字体 / 图标几何重渲染 /
	// 标题栏图标 / 固定序号盖板，见 gui.go 的 dpiChangedFunc）。
	if msg == win.WM_DPICHANGED {
		ret := uintptr(0)
		if orig, ok := mwWndProcs[hwnd]; ok {
			ret = win.CallWindowProc(orig, hwnd, msg, wp, lp)
		} else {
			ret = win.DefWindowProc(hwnd, msg, wp, lp)
		}
		if dpiChangedFunc != nil {
			dpiChangedFunc()
		}
		return ret
	}
	if orig, ok := mwWndProcs[hwnd]; ok {
		return win.CallWindowProc(orig, hwnd, msg, wp, lp)
	}
	return win.DefWindowProc(hwnd, msg, wp, lp)
}

// dpiChangedFunc 由 runGUI 赋值：主窗口跨屏 DPI 变化（WM_DPICHANGED，上方
// 分支）后 walk 已完成字体/布局重排，这里补应用层随 DPI 的部分（gui.go）。
var dpiChangedFunc func()

// forcePaintTree 同步绘制 hwnd 及其全部子窗口（EnumChildWindows + UpdateWindow）。
// 消息循环未跑时 WM_PAINT 只在队列里排队，窗口虽已 SetVisible 但画面不出现；
// 本函数绕开队列直接绘制，用于启动期「窗口尽快完整可见」（不闪半成品）。
func forcePaintTree(hwnd win.HWND) {
	win.EnumChildWindows(hwnd, paintChildCb, 0)
	win.UpdateWindow(hwnd)
}

var paintChildCb = syscall.NewCallback(func(hwnd win.HWND, lParam uintptr) uintptr {
	win.UpdateWindow(hwnd)
	return 1 // 继续枚举
})

// clearListViewScrollbars 清除 walk TableView 内层所有 SysListView32 的
// WS_HSCROLL/WS_VSCROLL 样式位。
//
// walk 创建的内层 SysListView32（frozen + normal 两个）即使列表为空也自带
// 两个滚动条样式，启动首帧会把空滚动条画出来闪一下；等空模型设置后控件
// 才评估并清除样式——表现为「滚动条出现又消失」。在首帧绘制前清掉样式位，
// 内容为空的启动阶段本来就不该有滚动条；之后内容出现时由控件自行管理。
//
// 注意必须清「全部」：findListViews 收集 frozen 与 normal 两个（hover 气泡
// 复用同一批句柄），漏掉 normal（真正显示滚动条的主列表）则首帧照画。
func clearListViewScrollbars(tv *walk.TableView) {
	for _, lv := range findListViews(tv.Handle()) {
		style := win.GetWindowLong(lv, win.GWL_STYLE)
		win.SetWindowLong(lv, win.GWL_STYLE, int32(uint32(style)&^(uint32(win.WS_HSCROLL|win.WS_VSCROLL))))
	}
}

// htCaption 是非客户区命中码 HT_CAPTION（lxn/win 未导出，直接定义）。
const htCaption = 2

// isWindowTopmost 判断窗口是否处于置顶状态（WS_EX_TOPMOST 扩展样式）。
func isWindowTopmost(hwnd win.HWND) bool {
	return win.GetWindowLong(hwnd, win.GWL_EXSTYLE)&win.WS_EX_TOPMOST != 0
}

// toggleTopmost 切换窗口置顶/取消置顶，并同步更新标题栏（置顶时显示 [置顶]）
// 与右键菜单「置顶」项的勾选状态（复选框形式，文案固定「置顶」，见 topmostChecked）。
func toggleTopmost(mw *walk.MainWindow) {
	if mw == nil || mw.IsDisposed() {
		return
	}
	h := mw.Handle()
	after := win.HWND_NOTOPMOST
	if !isWindowTopmost(h) {
		after = win.HWND_TOPMOST
	}
	win.SetWindowPos(h, after, 0, 0, 0, 0, win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_NOACTIVATE)
	updateWindowTitle(mw)
	// 同步主窗口/状态栏右键菜单的「置顶」项勾选状态（空白处右键菜单是
	// 弹出时动态构建的，无需更新）。
	if ctxTopAction != nil {
		_ = ctxTopAction.SetChecked(isWindowTopmost(h))
	}
}

// updateWindowTitle 按当前状态设置标题：仅Everything时显示
// 「CLaunch-search <仅Everything>」，置顶时追加「 [置顶]」。
func updateWindowTitle(mw *walk.MainWindow) {
	if mw == nil || mw.IsDisposed() {
		return
	}
	title := "CLaunch-search"
	if evForceMode {
		title = "CLaunch-search <仅Everything>"
	}
	if isWindowTopmost(mw.Handle()) {
		title += " [置顶]"
	}
	mw.SetTitle(title)
}

// attachTvWndProc 子类化结果列表容器：容器自身聚焦时窗口内热键 / ESC 仍可用，
// 其余按键原样交给 walk。注意：焦点在内部 SysListView32 时 WM_KEYDOWN 只发给
// 列表本身（容器收不到），该场景的键盘拦截在 lvClickWndProc（见 hover.go）——
// 这里仅兜底容器自身聚焦的罕见情况。
func attachTvWndProc(tv *walk.TableView) {
	if tv == nil {
		return
	}
	hwnd := tv.Handle()
	if _, ok := tvWndProcs[hwnd]; ok {
		return
	}
	orig := win.SetWindowLongPtr(hwnd, win.GWLP_WNDPROC, uintptr(tvWndProcCb))
	tvWndProcs[hwnd] = uintptr(orig)
}

var (
	tvWndProcCb = syscall.NewCallback(tvWndProc)
	tvWndProcs  = map[win.HWND]uintptr{}
)

func tvWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	if keyMsgHotkey(msg, wp, lp) {
		return 0
	}
	// 结果列表聚焦时 ESC 同样生效（与搜索框一致的拦截与吞消息逻辑）。
	if msg == win.WM_KEYDOWN && wp == win.VK_ESCAPE && escKeyFunc != nil {
		if escKeyFunc() {
			return 0
		}
	}
	if orig, ok := tvWndProcs[hwnd]; ok {
		return win.CallWindowProc(orig, hwnd, msg, wp, lp)
	}
	return win.DefWindowProc(hwnd, msg, wp, lp)
}


