package main

// 快捷键（窗口内热键）支持。
//
// walk 的 Shortcut.Modifiers 只有 Shift/Ctrl/Alt 三个位、没有 Win 键，
// 所以这里自定义 Hotkey（修饰键位掩码 + 虚拟键码）。
// 热键不做系统级 RegisterHotKey 注册（挂后台会占用其它软件的快捷键），
// 只在主窗口激活时由主窗口/搜索框/列表的窗口过程拦截
// WM_KEYDOWN/WM_SYSKEYDOWN 匹配生效，后台完全不影响其它程序。
// 注意：含 Win 键的组合会被系统截走（Win+1 切换任务栏等），窗口内收不到，
// 录入时仍允许但运行时基本无效。
//
// 设置界面录入快捷键时用 WH_KEYBOARD_LL 低级键盘钩子捕获组合键
// （Win 组合键不会被普通 WM_KEYDOWN/WM_SYSKEYDOWN 发给焦点窗口，
// 只有低级钩子能拿到），Backspace 删除。组合键必须含至少一个修饰键，
// 例外：F 区功能键（F1-F24）可单独作为快捷键——这类键不参与文字输入、
// 也无系统级默认行为，窗口内单键触发不会与其它程序冲突。

import (
	"fmt"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
)

// RegisterHotKey 的修饰键位掩码（winuser.h MOD_*；lxn/win 未导出）。
const (
	modAlt     uint32 = 0x0001
	modControl uint32 = 0x0002
	modShift   uint32 = 0x0004
	modWin     uint32 = 0x0008
)

// 全局热键 id 分配：1-10 = 序号 1-10，11 = 打开父文件夹，
// 12 = 运行级别操作（程序是标准用户时=以管理员身份运行，是管理员时=以标准
// 用户身份运行；系统全管理员、无法降权时不响应），
// 13 = 复制名称，14 = 复制描述，15 = 仅Everything切换。
const (
	hotkeyIDNumBase  = 1
	hotkeyIDParent   = 11
	hotkeyIDAdmin    = 12
	hotkeyIDCopyName = 13
	hotkeyIDCopyTip  = 14
	hotkeyIDEvMode   = 15
	hotkeyIDMax      = 15
)

// vkF1 / vkF24 是功能键区起止虚拟键码（VK_F1=0x70，VK_F24=0x87）。
const (
	vkF1  = 0x70
	vkF24 = 0x87
)

// isFunctionKey 判断虚拟键码是否属于 F 区功能键（F1-F24）。
// F 区单键允许作为无修饰键的快捷键（见 Display / 设置页录入校验）。
func isFunctionKey(vk uint16) bool {
	return vk >= vkF1 && vk <= vkF24
}

// isModifierKey 判断虚拟键码是否属于修饰键（Ctrl/Shift/Alt/Win，含左右变体）。
// 低级键盘钩子对修饰键报的是左右变体（VK_LCONTROL=0xA2 等），需一并识别：
// 修饰键按下/释放只用于实时预览，不作为「要录入的组合键」。
func isModifierKey(vk uint16) bool {
	switch vk {
	case uint16(win.VK_SHIFT), uint16(win.VK_CONTROL), uint16(win.VK_MENU),
		uint16(win.VK_LWIN), uint16(win.VK_RWIN),
		uint16(win.VK_LSHIFT), uint16(win.VK_RSHIFT),
		uint16(win.VK_LCONTROL), uint16(win.VK_RCONTROL),
		uint16(win.VK_LMENU), uint16(win.VK_RMENU):
		return true
	}
	return false
}

// Hotkey 表示一个快捷键：修饰键掩码 + 虚拟键码。VK==0 表示未设置。
type Hotkey struct {
	Mods uint32 // modAlt|modControl|modShift|modWin 的组合
	VK   uint16 // 虚拟键码（win.VK_* / walk.Key）
}

// maxHotkeysPerSlot 每个功能最多可设置的快捷键数量。
const maxHotkeysPerSlot = 5

// HotkeySet 是一个功能的一组快捷键（最多 maxHotkeysPerSlot 个）。
// 固定槽数组，空槽 VK==0；有效槽从 0 起连续排列（Add/RemoveAt 维护无空洞），
// 因此「删除任意一个」只需 RemoveAt 前移，顺序无关、不受添加顺序影响。
type HotkeySet [maxHotkeysPerSlot]Hotkey

// Count 返回已设置的快捷键数量（有效槽连续，遇空槽即止）。
func (s HotkeySet) Count() int {
	for i, h := range s {
		if h.Empty() {
			return i
		}
	}
	return maxHotkeysPerSlot
}

// List 返回已设置的快捷键切片（按槽序，长度 0..maxHotkeysPerSlot）。
func (s HotkeySet) List() []Hotkey {
	return s[:s.Count()]
}

// Display 返回逗号连接的显示文本（如 "Alt+1, Ctrl+1"）；空返回 ""。
func (s HotkeySet) Display() string {
	parts := make([]string, 0, s.Count())
	for _, h := range s.List() {
		if d := h.Display(); d != "" {
			parts = append(parts, d)
		}
	}
	return strings.Join(parts, ", ")
}

// Contains 判断是否已含相同的快捷键（Mods 与 VK 均相等）。
func (s HotkeySet) Contains(h Hotkey) bool {
	for _, x := range s.List() {
		if x.Equal(h) {
			return true
		}
	}
	return false
}

// Add 追加一个快捷键：空键 / 重复 / 已满时返回 false，成功返回 true。
func (s *HotkeySet) Add(h Hotkey) bool {
	if h.Empty() || s.Contains(h) {
		return false
	}
	n := s.Count()
	if n >= maxHotkeysPerSlot {
		return false
	}
	s[n] = h
	return true
}

// RemoveAt 删除第 i 个已设快捷键（0<=i<Count），后续槽前移、末尾清空。
func (s *HotkeySet) RemoveAt(i int) {
	n := s.Count()
	if i < 0 || i >= n {
		return
	}
	copy(s[i:], s[i+1:n])
	s[n-1] = Hotkey{}
}

// encode 序列化为 INI 值：逗号分隔 "Mods:VK"（如 "1:49,2:66"）；空返回 ""。
func (s HotkeySet) encode() string {
	parts := make([]string, 0, s.Count())
	for _, h := range s.List() {
		parts = append(parts, fmt.Sprintf("%d:%d", h.Mods, h.VK))
	}
	return strings.Join(parts, ",")
}

// Empty 判断快捷键是否未设置。
func (h Hotkey) Empty() bool { return h.VK == 0 }

// Equal 判断两个快捷键是否相同（用于重复检测）。
func (h Hotkey) Equal(o Hotkey) bool { return h.Mods == o.Mods && h.VK == o.VK }

// Display 返回可读文本（如 "Ctrl+Shift+Alt+Win+D"、"Alt+-"、"F1"）。
// 未设置返回空串；无修饰键时仅 F 区功能键（F1-F24）有效并显示键名，
// 其它无修饰键组合视为无效（不允许保存，也不显示）。
func (h Hotkey) Display() string {
	if h.VK == 0 {
		return ""
	}
	var parts []string
	if h.Mods&modControl != 0 {
		parts = append(parts, "Ctrl")
	}
	if h.Mods&modShift != 0 {
		parts = append(parts, "Shift")
	}
	if h.Mods&modAlt != 0 {
		parts = append(parts, "Alt")
	}
	if h.Mods&modWin != 0 {
		parts = append(parts, "Win")
	}
	if len(parts) == 0 && !isFunctionKey(h.VK) {
		return "" // 无修饰键且非 F 区：无效组合，不显示
	}
	parts = append(parts, keyName(h.VK))
	return strings.Join(parts, "+")
}

// keyName 把虚拟键码转成显示名。常用键用友好名（Backspace/方向箭头/标点），
// 其余回退到 walk 的 Key.String()（A-Z、0-9、F1-F24 等）。
func keyName(vk uint16) string {
	switch vk {
	case uint16(win.VK_BACK):
		return "Backspace"
	case uint16(win.VK_RETURN):
		return "Enter"
	case uint16(win.VK_ESCAPE):
		return "Esc"
	case uint16(win.VK_SPACE):
		return "Space"
	case uint16(win.VK_TAB):
		return "Tab"
	case uint16(win.VK_PRIOR):
		return "PageUp"
	case uint16(win.VK_NEXT):
		return "PageDown"
	case uint16(win.VK_END):
		return "End"
	case uint16(win.VK_HOME):
		return "Home"
	case uint16(win.VK_LEFT):
		return "←"
	case uint16(win.VK_UP):
		return "↑"
	case uint16(win.VK_RIGHT):
		return "→"
	case uint16(win.VK_DOWN):
		return "↓"
	case uint16(win.VK_DELETE):
		return "Delete"
	case uint16(win.VK_INSERT):
		return "Insert"
	case uint16(win.VK_SNAPSHOT):
		return "PrtScn"
	case uint16(win.VK_CAPITAL):
		return "CapsLock"
	case uint16(win.VK_OEM_PLUS):
		return "+"
	case uint16(win.VK_OEM_MINUS):
		return "-"
	case uint16(win.VK_OEM_COMMA):
		return ","
	case uint16(win.VK_OEM_PERIOD):
		return "."
	case uint16(win.VK_OEM_2):
		return "/"
	case uint16(win.VK_OEM_1):
		return ";"
	case uint16(win.VK_OEM_3):
		return "`"
	case uint16(win.VK_OEM_4):
		return "["
	case uint16(win.VK_OEM_5):
		return "\\"
	case uint16(win.VK_OEM_6):
		return "]"
	case uint16(win.VK_OEM_7):
		return "'"
	case uint16(win.VK_OEM_102):
		return "\\"
	case uint16(win.VK_SHIFT), uint16(win.VK_LSHIFT), uint16(win.VK_RSHIFT):
		return "Shift"
	case uint16(win.VK_CONTROL), uint16(win.VK_LCONTROL), uint16(win.VK_RCONTROL):
		return "Ctrl"
	case uint16(win.VK_MENU), uint16(win.VK_LMENU), uint16(win.VK_RMENU):
		return "Alt"
	case uint16(win.VK_LWIN), uint16(win.VK_RWIN):
		return "Win"
	}
	if s := walk.Key(vk).String(); s != "" {
		return s
	}
	return fmt.Sprintf("VK_%X", vk)
}

// ---------------------------------------------------------------------------
// 窗口内热键匹配：各窗口过程在 WM_KEYDOWN/WM_SYSKEYDOWN 时调用。
// 按键消息只发给焦点窗口，因此仅当本程序窗口激活时才可能命中，
// 不占用其它程序的快捷键。
// ---------------------------------------------------------------------------

var (
	hotkeyUser32   = syscall.NewLazyDLL("user32.dll")
	procSetHook    = hotkeyUser32.NewProc("SetWindowsHookExW")
	procUnhook     = hotkeyUser32.NewProc("UnhookWindowsHookEx")
	procCallNext   = hotkeyUser32.NewProc("CallNextHookEx")
	procGetAsyncKS = hotkeyUser32.NewProc("GetAsyncKeyState") // lxn/win 未封装
)

// keyAsyncDown 判断虚拟键当前是否按下（GetAsyncKeyState 返回值的最高位）。
func keyAsyncDown(vk int32) bool {
	r, _, _ := procGetAsyncKS.Call(uintptr(vk))
	return uint16(r)&0x8000 != 0
}

// matchHotkeyID 在配置里查找与 (vk, mods) 匹配的快捷键，返回其分发 id
// （hotkeyIDNumBase..hotkeyIDMax，见 gui.go 的 hotkeyDispatch）；无匹配返回 0。
// 每次按键时从 cfg 实时读取，设置对话框保存后立即生效。
func matchHotkeyID(cfg *Config, vk uint16, mods uint32) int {
	if cfg == nil {
		return 0
	}
	key := Hotkey{Mods: mods, VK: vk}
	for i := 0; i < 10; i++ {
		if cfg.NumHotkeys[i].Contains(key) {
			return hotkeyIDNumBase + i
		}
	}
	if cfg.ParentHotkeys.Contains(key) {
		return hotkeyIDParent
	}
	if cfg.RunLevelHotkeys.Contains(key) {
		return hotkeyIDAdmin
	}
	if cfg.CopyNameHotkeys.Contains(key) {
		return hotkeyIDCopyName
	}
	if cfg.CopyTipHotkeys.Contains(key) {
		return hotkeyIDCopyTip
	}
	if cfg.EvModeHotkeys.Contains(key) {
		return hotkeyIDEvMode
	}
	return 0
}

// ---------------------------------------------------------------------------
// WH_KEYBOARD_LL 低级键盘钩子：设置界面录入快捷键用。
// 低级钩子能捕获 Win 组合键（Win+D 等系统组合不会发给焦点窗口的普通按键消息）。
// 钩子回调运行在安装钩子的线程（= 设置对话框的消息循环线程），可直接更新控件。
// ---------------------------------------------------------------------------

const (
	whKeyboardLL = 13 // WH_KEYBOARD_LL
	hcAction     = 0  // HC_ACTION
)

// kbdLLHookStruct 对应 Win32 KBDLLHOOKSTRUCT（x64 下 24 字节）。
type kbdLLHookStruct struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

// hotkeyCapture 是一次快捷键录入会话（设置对话框生命周期内）。
type hotkeyCapture struct {
	hook      uintptr
	onKey     func(vk uint16, mods uint32)
	onPreview func(mods uint32) // 修饰键状态变化时回调（实时预览）
	curMods   uint32            // 当前修饰键掩码（按下置位、释放清零）
	lastVK    uint16            // 防长按自动重复触发
	lastMod   uint32
	lastAt    time.Time
}

var (
	kbdLLCb    = syscall.NewCallback(kbdLLProc)
	curCapture *hotkeyCapture // 同一时刻只有一个设置对话框在捕获
)

// beginHotkeyCapture 开始捕获：onKey 在捕获到组合键时回调
// （vk=虚拟键码、mods=修饰键掩码；vk 为 VK_BACK 表示用户按退格要删除）；
// onPreview 在修饰键按下/释放、状态变化时回调（mods=当前修饰键掩码，实时预览用）。
func beginHotkeyCapture(onKey func(vk uint16, mods uint32), onPreview func(mods uint32)) *hotkeyCapture {
	if curCapture != nil {
		curCapture.end()
	}
	c := &hotkeyCapture{onKey: onKey, onPreview: onPreview}
	curCapture = c
	// WH_KEYBOARD_LL 的 lpfn 是当前进程回调，hMod 传 0 即可（dwThreadId=0 全系统捕获）。
	c.hook, _, _ = procSetHook.Call(whKeyboardLL, kbdLLCb, 0, 0)
	// 录制期间抑制对话框的系统键“叮”声（Alt 组合键经 IsDialogMessage 找不到
	// 助记键会播放系统提示音，见 walk/dialog.go 的 SuppressDialogSysKey）。
	// 钩子安装成功才置位；end 里随钩子卸载统一清回。
	if c.hook != 0 {
		walk.SuppressDialogSysKey = true
	}
	return c
}

func (c *hotkeyCapture) end() {
	if c.hook != 0 {
		procUnhook.Call(c.hook)
		c.hook = 0
	}
	if curCapture == c {
		curCapture = nil
	}
	walk.SuppressDialogSysKey = false
}

// asyncMods 读取当前按下的修饰键（钩子回调里用 GetAsyncKeyState，实时准确）。
func asyncMods() uint32 {
	var m uint32
	if keyAsyncDown(win.VK_SHIFT) {
		m |= modShift
	}
	if keyAsyncDown(win.VK_CONTROL) {
		m |= modControl
	}
	if keyAsyncDown(win.VK_MENU) {
		m |= modAlt
	}
	if keyAsyncDown(win.VK_LWIN) || keyAsyncDown(win.VK_RWIN) {
		m |= modWin
	}
	return m
}

// setMod 按下（down=true）/释放（down=false）修饰键时更新当前修饰键掩码。
// 仅在实际状态变化时才触发预览回调，修饰键长按的自动重复不会反复刷新 UI。
// 用事件驱动的方式维护 curMods（而非 GetAsyncKeyState）：WM_KEYUP 处理时
// GetAsyncKeyState 可能仍把刚释放的键报为按下，事件流则无此时序问题。
func (c *hotkeyCapture) setMod(vk uint16, down bool) {
	bit := uint32(0)
	switch vk {
	case uint16(win.VK_SHIFT), uint16(win.VK_LSHIFT), uint16(win.VK_RSHIFT):
		bit = modShift
	case uint16(win.VK_CONTROL), uint16(win.VK_LCONTROL), uint16(win.VK_RCONTROL):
		bit = modControl
	case uint16(win.VK_MENU), uint16(win.VK_LMENU), uint16(win.VK_RMENU):
		bit = modAlt
	case uint16(win.VK_LWIN), uint16(win.VK_RWIN):
		bit = modWin
	default:
		return
	}
	if down {
		if c.curMods&bit != 0 {
			return
		}
		c.curMods |= bit
	} else {
		if c.curMods&bit == 0 {
			return
		}
		c.curMods &^= bit
	}
	if c.onPreview != nil {
		c.onPreview(c.curMods)
	}
}

func kbdLLProc(nCode int32, wParam uintptr, lParam uintptr) uintptr {
	if nCode == hcAction && curCapture != nil {
		msg := uint32(wParam)
		kb := (*kbdLLHookStruct)(unsafe.Pointer(lParam))
		vk := uint16(kb.VkCode)

		// 修饰键按下/释放只更新实时预览（不构成「要录入的组合键」）。
		if msg == win.WM_KEYUP || msg == win.WM_SYSKEYUP {
			if isModifierKey(vk) {
				curCapture.setMod(vk, false)
			}
			return callNextHook(nCode, wParam, lParam)
		}
		if msg == win.WM_KEYDOWN || msg == win.WM_SYSKEYDOWN {
			if isModifierKey(vk) {
				// 纯修饰键按下不算完成，等下一个键（Alt+Q 时先按 Alt 再按 Q）。
				curCapture.setMod(vk, true)
				return callNextHook(nCode, wParam, lParam)
			}
			mods := asyncMods()
			// 长按自动重复：短时间内相同组合只报一次。
			now := time.Now()
			if vk == curCapture.lastVK && mods == curCapture.lastMod &&
				now.Sub(curCapture.lastAt) < 400*time.Millisecond {
				return callNextHook(nCode, wParam, lParam)
			}
			curCapture.lastVK, curCapture.lastMod, curCapture.lastAt = vk, mods, now
			// 回调里会操作 UI 控件（更新输入框文本），系统钩子回调中 panic
			// 会直接崩掉消息循环，这里兜底。
			func() {
				defer func() { _ = recover() }()
				curCapture.onKey(vk, mods)
			}()
		}
	}
	return callNextHook(nCode, wParam, lParam)
}

func callNextHook(nCode int32, wParam, lParam uintptr) uintptr {
	r, _, _ := procCallNext.Call(0, uintptr(nCode), wParam, lParam)
	return r
}
