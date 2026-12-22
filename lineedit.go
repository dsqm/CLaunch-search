package main

import (
	"syscall"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
)


// subclassLineEdit 子类化搜索框，拦截 WM_GETDLGCODE：对回车/ESC 返回
// DLGC_WANTALLKEYS，确保这两条键被当成「控件想要自行处理」而非「对话框默认按钮激活」。
// 配合主消息循环跳过 IsDialogMessage 对回车/ESC 的处理，彻底消除按回车时的系统报错声。
func subclassLineEdit(le *walk.LineEdit) {
	if le == nil {
		return
	}
	hwnd := le.Handle()
	orig := win.SetWindowLongPtr(hwnd, win.GWLP_WNDPROC, uintptr(leWndProcCb))
	leWndProcs[hwnd] = uintptr(orig)
}

var (
	leWndProcCb = syscall.NewCallback(leWndProc)
	leWndProcs  = map[win.HWND]uintptr{}
	// swallowCBChar 标记「刚在 WM_KEYDOWN 吞掉一次 Ctrl+Backspace」：
	// 紧随其后的 WM_CHAR 0x08（TranslateMessage 为 VK_BACK 生成）需一并吞掉，
	// 避免原生 EDIT 二次处理；下一个 WM_CHAR 无论是什么都清除标记。
	swallowCBChar bool
	// tabNavFunc 由 runGUI 赋值：Tab/Shift+Tab 在搜索结果中上/下切换选中行。
	// Tab 的 WM_KEYDOWN 会被 walk 消息循环的 IsDialogMessage 转成焦点导航，
	// le.KeyDown 收不到，只能在子类化里拦截。
	tabNavFunc func(shift bool)
	// arrowNavFunc 由 runGUI 赋值：↑/↓ 导航（历史回填 / 列表上下移）。在子类化
	// 里拦截而不是用 le.KeyDown：walk 只在 lParam 位 30（前次键态，按住连发
	// 时为 1）为 0 时才发布 KeyDown（见 walk window.go 的 handleKeyDown），
	// 长按产生的重复 WM_KEYDOWN 全部收不到——曾表现为按住方向键列表只动一格。
	// repeat 表示本次是连发，是否响应由处理逻辑决定（历史翻页拒绝连发）。
	arrowNavFunc func(up, repeat bool)
	// escKeyFunc 由 runGUI 赋值：ESC 统一处理（搜索框/列表/主窗口聚焦都生效），
	// 返回 true 表示已消费，调用方吞掉按键消息（避免系统默认提示音）。
	escKeyFunc func() bool
)

func leWndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	if keyMsgHotkey(msg, wp, lp) {
		return 0 // 搜索框聚焦时窗口内热键（如 Alt+1）优先
	}
	if msg == win.WM_GETDLGCODE {
		switch wp {
		case win.VK_RETURN, win.VK_ESCAPE:
			return win.DLGC_WANTALLKEYS
		case win.VK_TAB:
			// Tab 也声明「控件想自己处理」：否则 IsDialogMessage 会把 Tab 转成
			// 焦点导航（输入框 ↔ 列表项），下面的 WM_KEYDOWN 拦截根本收不到。
			return win.DLGC_WANTALLKEYS
		case win.VK_UP, win.VK_DOWN, win.VK_LEFT, win.VK_RIGHT:
			// 方向键同理：否则 IsDialogMessage 把方向键当对话框导航键处理
			// （焦点在控件间乱跳，输入框光标随之消失/重现），按键流也不稳定。
			return win.DLGC_WANTARROWS
		}
	}
	switch msg {
	case win.WM_SETFOCUS:
		// 原生 EDIT 重新创建并显示光标（旧光标连同隐藏计数一并作废）：复位
		// 标记保持 hide/show 配对，见 editCaretHide。
		editCaretHidden = false
	case win.WM_LBUTTONDOWN:
		// 点击输入框 = 要编辑文本：光标若被列表导航折叠则恢复，否则点击后
		// 看不见光标。
		editCaretShow()
	}
	if msg == win.WM_KEYDOWN && wp == win.VK_ESCAPE && escKeyFunc != nil {
		// 拦截 ESC：已处理（清空/最小化/关闭）时吞掉消息，避免消息继续
		// 传播触发系统的默认提示音；「无」且无输入时 escKeyFunc 返回 false。
		if escKeyFunc() {
			return 0
		}
	}
	if msg == win.WM_KEYDOWN && wp == win.VK_TAB && tabNavFunc != nil {
		// Shift 按住 = 向上切换，否则向下。
		tabNavFunc(int32(win.GetKeyState(win.VK_SHIFT))&0x8000 != 0)
		return 0 // 吞掉 Tab，避免焦点被 IsDialogMessage 移走
	}
	if msg == win.WM_KEYDOWN && (wp == win.VK_UP || wp == win.VK_DOWN) && arrowNavFunc != nil {
		// ↑/↓ 导航（历史回填 / 列表移动）。吞掉消息：单行 EDIT 本就不处理
		// 这两个键；按住连发的重复消息（lp 位 30 = 前次键态）也逐条到这里，
		// 是否响应连发由 arrowNavFunc 的 repeat 参数决定。
		arrowNavFunc(wp == win.VK_UP, lp&(1<<30) != 0)
		return 0
	}
	// Ctrl+Backspace 的应用层实现：原生 EDIT 对它的处理会残留不可见控制
	// 字符（删词后 WM_CHAR 0x08 被当字面字符插入文本框，搜索静默变空；
	// TextChanged 清理时 SetText 又把光标重置到开头）。这里自己做删词
	// （有选区删选区，无选区删光标前一个词），并吞掉 TranslateMessage
	// 紧随其后生成的 WM_CHAR 0x08，原生控件不再二次处理。
	// 修饰键用 asyncMods()（GetAsyncKeyState 读物理键态）：GetKeyState 依赖
	// 消息队列时序，极快按键时可能读到旧状态导致拦截漏过。
	if msg == win.WM_KEYDOWN && wp == win.VK_BACK && asyncMods()&modControl != 0 {
		deleteWordBeforeCaret(hwnd)
		swallowCBChar = true
		return 0
	}
	if msg == win.WM_CHAR {
		// Ctrl+Backspace 的字符消息（TranslateMessage 为 VK_BACK 生成 0x08）
		// 一律吞掉：原生 EDIT 会把它当字面字符插入（残留不可见字符 → 搜索
		// 变空、清理时光标被重置）。swallowCBChar 覆盖「KEYDOWN 已被应用层
		// 接管」的按键（任何 WM_CHAR 都会清掉该标记，避免残留误吞普通退格）；
		// asyncMods 兜底 KEYDOWN 未被接管的情况（读物理键态，不依赖消息
		// 队列时序）。普通退格（无 Ctrl）不受影响。
		if swallowCBChar {
			swallowCBChar = false
			if wp == 0x08 || asyncMods()&modControl != 0 {
				return 0
			}
		} else if wp == 0x08 && asyncMods()&modControl != 0 {
			return 0
		}
	}
	if orig, ok := leWndProcs[hwnd]; ok {
		return win.CallWindowProc(orig, hwnd, msg, wp, lp)
	}
	return win.DefWindowProc(hwnd, msg, wp, lp)
}

// deleteWordBeforeCaret 实现 Ctrl+Backspace 的「删除光标前一个词」：
// 有选区删选区，无选区删光标前一个词。走 EM_SETSEL + WM_CLEAR 原生删除
// （保留撤销栈），光标停在删除区起点。调用方（leWndProc）随后吞掉
// TranslateMessage 生成的 WM_CHAR 0x08，避免原生控件二次处理。
func deleteWordBeforeCaret(hwnd win.HWND) {
	selStart, selEnd := int32(0), int32(0)
	win.SendMessage(hwnd, win.EM_GETSEL, uintptr(unsafe.Pointer(&selStart)), uintptr(unsafe.Pointer(&selEnd)))
	if selStart == selEnd {
		// 无选区：取文本框内容（WM_GETTEXT），按光标位置算删词起点。
		n := int(win.SendMessage(hwnd, win.WM_GETTEXTLENGTH, 0, 0))
		buf := make([]uint16, n+1)
		win.SendMessage(hwnd, win.WM_GETTEXT, uintptr(n+1), uintptr(unsafe.Pointer(&buf[0])))
		txt := syscall.UTF16ToString(buf)
		bytePos := utf16CaretToByte(txt, int(selStart))
		selStart = int32(utf16Len(txt[:wordDeleteStart(txt, bytePos)]))
	}
	win.SendMessage(hwnd, win.EM_SETSEL, uintptr(selStart), uintptr(selEnd))
	win.SendMessage(hwnd, win.WM_CLEAR, 0, 0)
}

// wordDeleteStart 返回「删除光标前一个词」的删除起点（字节坐标）：
// 从光标处先跳过词尾空白，再跳过词本身（词 = 连续非空白，中文按连续汉字
// 成词；词与词之间的空白一并删除，与原生 EDIT 的 Ctrl+Backspace 一致）。
// caretByte 越界时按末尾处理；返回 0 表示光标前无可删内容。输入按 UTF-8
// 逐 rune 扫描，不会切开多字节字符。
func wordDeleteStart(txt string, caretByte int) int {
	if caretByte > len(txt) {
		caretByte = len(txt)
	}
	pos := caretByte
	for pos > 0 {
		r, size := utf8.DecodeLastRuneInString(txt[:pos])
		if !unicode.IsSpace(r) {
			break
		}
		pos -= size
	}
	for pos > 0 {
		r, size := utf8.DecodeLastRuneInString(txt[:pos])
		if unicode.IsSpace(r) {
			break
		}
		pos -= size
	}
	return pos
}

// utf16CaretToByte 把 EM_GETSEL 返回的 UTF-16 光标位置换算成 Go 字符串的
// 字节位置（EM_GETSEL 按 UTF-16 单元计数，与 UTF-8 字节数不同）。光标
// 落在某 rune 中间（正常不会发生）时按该 rune 起点处理，越界按末尾。
func utf16CaretToByte(txt string, u16 int) int {
	if u16 <= 0 {
		return 0
	}
	off := 0
	for i, r := range txt {
		w := 1
		if r > 0xFFFF {
			w = 2 // 补充平面字符占 2 个 UTF-16 单元
		}
		if off+w > u16 {
			return i
		}
		off += w
		if off == u16 {
			return i + utf8.RuneLen(r)
		}
	}
	return len(txt)
}

// utf16Len 返回字符串的 UTF-16 单元数（EM_SETSEL 的位置单位）。
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r > 0xFFFF {
			n++
		}
	}
	return n
}

// imeComposing 报告输入框当前是否有 IME 组合串（如中文拼音尚未上屏）。
// 用 imm32 的 ImmGetContext / ImmGetCompositionStringW 查询；搜索防抖回调里调用，
// 中文逐字上屏时若检测到用户还在打拼音，就顺延刷新，避免闪现中间态结果。
// LazyDLL 的加载与 Proc 查找是并发安全的，首次调用时才加载 imm32.dll。
func imeComposing(hwnd win.HWND) bool {
	ctx, _, _ := procImmGetContext.Call(uintptr(hwnd))
	if ctx == 0 {
		return false
	}
	defer procImmReleaseContext.Call(uintptr(hwnd), ctx)
	// GCS_COMPSTR = 0x0008：lpBuf 传 NULL 时返回值为组合串所需的字节数
	// （UTF-16 含终止符，故 >0），0 = 未在组合
	n, _, _ := procImmGetCompositionStringW.Call(ctx, 0x0008, 0, 0)
	return n > 0
}

var (
	imm32                        = syscall.NewLazyDLL("imm32.dll")
	procImmGetContext            = imm32.NewProc("ImmGetContext")
	procImmGetCompositionStringW = imm32.NewProc("ImmGetCompositionStringW")
	procImmReleaseContext        = imm32.NewProc("ImmReleaseContext")
)

// ---------------------------------------------------------------------------
// 输入框光标显隐：搜索框始终持有真实 Win32 焦点（点击列表即启动、方向键与
// 窗口内热键都依赖这一点），「焦点在列表」时只能用 HideCaret 折叠光标，回到
// 输入框再用 ShowCaret 恢复。两者按引用计数配对，而原生 EDIT 会在 SETFOCUS
// （重建光标）/鼠标拖选/输入等时机自行增减计数，故用 editCaretHidden 记账，
// 并在 leWndProc 的对应消息里复位，保证 hide/show 恰好成对、计数不漏。

// editCaretHidden 输入框光标当前是否被折叠（true 时必须先恢复才允许再次
// 折叠，避免 HideCaret 计数只增不减导致光标永久消失）。
var editCaretHidden bool

var (
	// HideCaret/ShowCaret lxn/win 未封装，自行声明。
	caretUser32   = syscall.NewLazyDLL("user32.dll")
	procHideCaret = caretUser32.NewProc("HideCaret")
	procShowCaret = caretUser32.NewProc("ShowCaret")
)

// editCaretHide 折叠输入框光标（进入/持续列表键盘导航时调用）。输入框不持有
// 焦点时不折叠（无光标可折叠，也避免计数错位）。
func editCaretHide() {
	if editCaretHidden || win.GetFocus() != le.Handle() {
		return
	}
	if r, _, _ := procHideCaret.Call(uintptr(le.Handle())); r != 0 {
		editCaretHidden = true
	}
}

// editCaretShow 恢复输入框光标（顶部 ↑ 跳回输入框 / 文本变化等时机调用）。
func editCaretShow() {
	if !editCaretHidden {
		return
	}
	editCaretHidden = false
	if win.GetFocus() == le.Handle() {
		procShowCaret.Call(uintptr(le.Handle()))
	}
}

