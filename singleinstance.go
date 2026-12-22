package main

// 单实例保护（常驻工具标配）：双开会导致全局热键第二次注册失败、低级键盘
// 钩子重复挂载、两个窗口并存行为混乱。方案（Windows 标准）：
//
//   - 命名互斥体 Local\CLaunch-search_...（Local\ 前缀按登录会话隔离，
//     同用户远程会话各自可开一个；进程退出句柄自动释放，无残留）；
//   - 已有实例时：枚举顶层窗口找到旧实例的主窗口（walk 所有 MainWindow
//     共用同一类名，须再校验窗口属于本 exe 进程，复用 evPeerImagePath），
//     还原 / 激活到前台后退出本次启动；
//   - 互斥体创建失败（极端场景）放行启动：保护是尽力而为，不阻塞可用性。
//
// -dump 调试模式不驻留（打印即退出、不注册热键），main 里跳过本保护。

import (
	"os"
	"strings"
	"syscall"
	"unsafe"

	"claunch-search/libs/win"
)

// walk 主窗口类名（walk/mainwindow.go 的 mainWindowWindowClass，所有 walk
// 程序共用）：只作初筛，命中后还须校验进程映像是本 exe。
const walkMainWindowClass = `\o/ Walk_MainWindow_Class \o/`

// siErrAlreadyExists 是 GetLastError 的 ERROR_ALREADY_EXISTS(183)：
// 互斥体已存在时 CreateMutexW 返回非空句柄 + 该错误码。
const siErrAlreadyExists = 183

var (
	procCreateMutexW = dllKernel32.NewProc("CreateMutexW")
	procEnumWindows  = dllUser32.NewProc("EnumWindows")
)

// ensureSingleInstance 保证本进程是唯一常驻实例；已有实例时激活其主窗口
// 并退出。必须在创建任何窗口之前调用（main 里位于 runGUI 前）。
func ensureSingleInstance() {
	name, _ := syscall.UTF16PtrFromString(`Local\CLaunch-search_SingleInstance`)
	// bInitialOwner=false：首个实例也无需持有所有权（进程退出自动释放）。
	h, _, e := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return // 创建失败：放行（保护尽力而为，见文件头注释）
	}
	if errno, ok := e.(syscall.Errno); !ok || errno != siErrAlreadyExists {
		return // 首个实例：句柄保持到进程结束（不 CloseHandle），继续启动
	}
	// 已有实例：找到并激活它的主窗口，随后退出本次启动。
	if hwnd := findPrevMainWindow(); hwnd != 0 {
		activateWindow(hwnd)
	}
	os.Exit(0)
}

// findPrevMainWindow 枚举顶层窗口，返回旧实例的主窗口（类名匹配且窗口
// 所属进程映像与本 exe 相同，大小写不敏感）。找不到返回 0（旧实例窗口
// 尚未建成的毫秒级窗口期等）：静默退出即可，旧实例会正常显示。
func findPrevMainWindow() win.HWND {
	self, err := os.Executable()
	if err != nil {
		return 0
	}
	var found win.HWND
	cb := syscall.NewCallback(func(hwnd win.HWND, _ uintptr) uintptr {
		var buf [64]uint16
		if n, _ := win.GetClassName(hwnd, &buf[0], int(len(buf))); n == 0 {
			return 1 // 继续枚举
		}
		if syscall.UTF16ToString(buf[:]) != walkMainWindowClass {
			return 1
		}
		img := evPeerImagePath(hwnd)
		if img == "" || !strings.EqualFold(img, self) {
			return 1 // 其它 walk 程序的主窗口
		}
		found = hwnd
		return 0 // 找到，停止枚举
	})
	_, _, _ = procEnumWindows.Call(cb, 0)
	return found
}

// activateWindow 把旧实例窗口还原（若最小化）并抢到前台。最小化还原用
// SetWindowPlacement 而非 ShowWindow(SW_RESTORE)：后者会播放系统最小化/
// 还原动画（约 200ms，是整条链路最慢的一步），前者直接设置窗口状态、不播
// 动画，双击 exe 后窗口立即出现（GetWindowPlacement 失败退回 ShowWindow）。
// 跨进程直接 SetForegroundWindow 受 Windows 前台锁限制（只有前台进程有权
// 把别人提到前台），AttachThreadInput 附着到目标窗口线程后调用即可（标准做法）。
func activateWindow(hwnd win.HWND) {
	if win.IsIconic(hwnd) {
		var wp win.WINDOWPLACEMENT
		wp.Length = uint32(unsafe.Sizeof(wp))
		if win.GetWindowPlacement(hwnd, &wp) {
			wp.ShowCmd = win.SW_SHOWNORMAL
			win.SetWindowPlacement(hwnd, &wp)
		} else {
			win.ShowWindow(hwnd, win.SW_RESTORE)
		}
	} else {
		win.ShowWindow(hwnd, win.SW_SHOW)
	}
	var pid uint32
	tid := win.GetWindowThreadProcessId(hwnd, &pid)
	cur := win.GetCurrentThreadId()
	if tid != 0 && tid != cur {
		win.AttachThreadInput(int32(cur), int32(tid), true)
		defer win.AttachThreadInput(int32(cur), int32(tid), false)
	}
	win.SetForegroundWindow(hwnd)
}
