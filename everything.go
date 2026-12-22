package main

// Everything(ev) 候补搜索通道：通过官方 Everything3_x64.dll（1.5 SDK，文件名
// Everything3_x64.dll）接入正在运行的 Everything，为本地搜索结果不足时提供
// 候补。dll 走其自带 ipc3 协议（命名管道），由用户放入数据目录（见 paths.go 的
// dataDir）；缺失则功能静默禁用（evSearch 返回 nil）。
//
// 设计约束（用户选定）：
//   - 进程内 syscall 加载 dll，不依赖 HTTP 服务、不 spawn 子进程；
//   - 惰性：启动时零连接、零初始化；仅候补搜索触发时才 FindWindow 检测
//     Everything 并加载 dll；
//   - 静默失败：Everything 未运行 / dll 缺失 / 查询超时 -> 返回空结果，不报错。
//
// FindWindow 仅用于检测 Everything 的 IPC 通知窗口（判断是否运行、校验 1.5+
// 版本），不参与查询传输；旧的 1.4 WM_COPYDATA 方案已彻底放弃。
// 另含两个配套能力：快捷方式（.lnk）目标解析（COM IShellLinkW，去重判定用）
// 与候补结果的文件图标提取（SHGetFileInfoW，展示用）。

import (
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"claunch-search/libs/win"
	"golang.org/x/sys/windows"
)

// ---- 常量（Everything3 接入 + 结果解析）----

const (
	// Everything 的 IPC 通知窗口类名：Everything 运行时该窗口总是存在
	// （即使托盘图标隐藏），FindWindow 找到它即代表 Everything 可用。
	evIPCWindowClass = "EVERYTHING_TASKBAR_NOTIFICATION"

	// 查询整体超时：Everything3 Search 同步阻塞（内部等 DB 加载 + 属性收集），
	// 放 goroutine + 超时兜底，超时一律静默返回空。
	evQueryTotal = 1500 * time.Millisecond
)

// evResult 是 Everything 返回的一条候补结果。
type evResult struct {
	Path    string // 完整路径
	ModTime time.Time
	// CreatedTime 是文件的创建时间（仅查询请求了 DATE_CREATED 时有效，
	// 悬停提示「创建时间」行用；请求/解析失败为零值）。
	CreatedTime time.Time
	// Size 是文件大小（字节）。仅查询请求了 SIZE 时有效；目录/未知为 0
	// （Everything 对目录不返回大小），悬停提示「大小」行用。
	Size uint64
	// Target 是快捷方式结果的指向路径（仅无参数时解析，见 triggerEv 的
	// 去重过滤）；非 lnk 结果或 lnk 带参数时为空。
	Target string
}

// evPeerImagePath 返回窗口句柄所属进程的映像完整路径；失败返回空串。
func evPeerImagePath(ehwnd win.HWND) string {
	if ehwnd == 0 {
		return ""
	}
	var pid uint32
	win.GetWindowThreadProcessId(ehwnd, &pid)
	if pid == 0 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil || h == 0 {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

// evPeerIsEverything 校验窗口句柄所属进程的映像文件名是否为 Everything.exe
// （不区分大小写）。EVERYTHING_TASKBAR_NOTIFICATION 类名是全局的：任何本地
// 进程都能注册同名类并创建顶层窗口，若不加校验，恶意进程可伪装成 Everything
// 截获用户的搜索串。校验失败按「Everything 不可用」静默处理。
// （Everything3 dll 走命名管道、无此问题；本函数用于 evRunning 的快速失败
// 与 tryDeadFix 的「未运行」提示。）
func evPeerIsEverything(ehwnd win.HWND) bool {
	path := evPeerImagePath(ehwnd)
	return path != "" && strings.EqualFold(filepath.Base(path), "everything.exe")
}

// evRunning 报告 Everything 是否正在运行（FindWindow 检测 IPC 通知窗口，
// Everything 运行时该窗口总是存在）。供死链自动寻找的无结果提示区分
// 「Everything 未运行」与「确实没搜到」（见 gui_launch.go 的 tryDeadFix）。
// 窗口必须属于真实 Everything 进程才算数（见 evPeerIsEverything）。
func evRunning() bool {
	ehwnd := win.FindWindow(syscall.StringToUTF16Ptr(evIPCWindowClass), nil)
	return ehwnd != 0 && evPeerIsEverything(ehwnd)
}

// ---------------------------------------------------------------------------
// Everything3（1.5 官方 SDK）dll 接入：数据目录放 Everything3_x64.dll
// （仅 64 位，见 paths.go 的 dataDir）。Everything3
// 走官方命名管道协议（ipc3），是 1.5 的推荐接入方式（1.4 的 WM_COPYDATA
// 已彻底放弃，见本文件头注释）。dll 缺失时 ev 搜索功能禁用（evSearch 返回
// nil，静默）；「启用 Everything 功能」勾选时才做完整校验并提示（见
// evCheckEnable）。
// ---------------------------------------------------------------------------

var (
	// evDLL3Procs 保存 Everything3 dll 导出函数；nil 表示 dll 不可用。
	// 读写都必须持 evDLLMu（写入仅发生在 initEvDLLLocked；首调可能来自
	// 查询 goroutine，也可能来自设置页 UI 线程的 evCheckEnable，会并发）。
	evDLL3Procs *evDLL3Set
	// evDLLMu 保护 SDK dll 的进程内全局状态：evDLL3Procs 的初始化，以及
	// 连接/搜索之间不能被其它 goroutine 的查询插队（候补查询与死链查询
	// 可能并发）。
	evDLLMu sync.Mutex
)

// evDLLFile 是 Everything3 官方 SDK 的 64 位 dll 文件名。程序只支持
// 64 位 Everything（不做 32 位兼容），dll 由用户放入数据目录。
const evDLLFile = "Everything3_x64.dll"

// evDLL3Set 是 Everything3_x64.dll 的导出函数集合。
type evDLL3Set struct {
	connect        *syscall.Proc // Everything3_ConnectW（NULL=默认实例）
	shutdown       *syscall.Proc // Everything3_ShutdownClient
	destroyClient  *syscall.Proc // Everything3_DestroyClient
	createState    *syscall.Proc // Everything3_CreateSearchState
	destroyState   *syscall.Proc // Everything3_DestroySearchState
	setText        *syscall.Proc // Everything3_SetSearchTextW
	addProp        *syscall.Proc // Everything3_AddSearchPropertyRequest
	addSort        *syscall.Proc // Everything3_AddSearchSort
	setViewCount   *syscall.Proc // Everything3_SetSearchViewportCount
	search         *syscall.Proc // Everything3_Search（同步阻塞，等 DB 加载+属性收集）
	destroyResults *syscall.Proc // Everything3_DestroyResultList
	getViewCount   *syscall.Proc // Everything3_GetResultListViewportCount
	getPath        *syscall.Proc // Everything3_GetResultFullPathNameW
	getModified    *syscall.Proc // Everything3_GetResultDateModified（返回 UINT64 FILETIME）
	getCreated     *syscall.Proc // Everything3_GetResultDateCreated
	getSize        *syscall.Proc // Everything3_GetResultSize（返回 UINT64；nil=旧版 dll 无此导出）
	getLastError   *syscall.Proc // Everything3_GetLastError
}

// Everything3 属性 ID（Everything3.h，官方保证不变）：
// PATH_AND_NAME=240 完整路径；SIZE=2（UINT64 字节数）；
// DATE_MODIFIED=5 / DATE_CREATED=6（UINT64 FILETIME）。
const (
	ev3PropPathAndName = 240
	ev3PropSize        = 2
	ev3PropDateMod     = 5
	ev3PropDateCreated = 6
	// EVERYTHING3_UINT64_MAX：日期未知/获取失败（Everything3.h 定义）。
	ev3Uint64Max = ^uint64(0)
)

// evFileVersion 读取可执行文件的版本资源（FileVersion 字段），失败返回 (0,0)。
// 用于校验正在运行的 Everything 是否为 1.5（Everything3 dll 只兼容 1.5）。
func evFileVersion(path string) (major, minor uint32) {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 {
		return 0, 0
	}
	buf := make([]byte, size)
	if err := windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&buf[0])); err != nil {
		return 0, 0
	}
	var block unsafe.Pointer
	var n uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&buf[0]), `\`, unsafe.Pointer(&block), &n); err != nil || block == nil {
		return 0, 0
	}
	// VS_FIXEDFILEINFO（版本资源根块，VerQueryValue `\` 返回）：
	// FileVersionMS = 高 16 位主版本号 + 低 16 位次版本号。
	ffi := (*struct {
		Signature        uint32
		StrucVersion     uint32
		FileVersionMS    uint32
		FileVersionLS    uint32
		ProductVersionMS uint32
		ProductVersionLS uint32
		FileFlagsMask    uint32
		FileFlags        uint32
		FileOS           uint32
		FileType         uint32
		FileSubtype      uint32
		FileDateMS       uint32
		FileDateLS       uint32
	})(block)
	return ffi.FileVersionMS >> 16, ffi.FileVersionMS & 0xFFFF
}

// evVersionOK 报告正在运行的 Everything 是否为 1.5 或以上版本（Everything3 dll
// 走 ipc3 协议，只兼容 Everything 1.5；1.4 及更早无法接入）。通过 Everything 的
// IPC 通知窗口找到其进程，读取 Everything.exe 的版本资源判断。
func evVersionOK() bool {
	ehwnd := win.FindWindow(syscall.StringToUTF16Ptr(evIPCWindowClass), nil)
	if ehwnd == 0 {
		return false
	}
	path := evPeerImagePath(ehwnd)
	if path == "" {
		return false
	}
	major, minor := evFileVersion(path)
	if major == 0 && minor == 0 {
		return false // 读不到版本资源：按不通过处理
	}
	return major > 1 || (major == 1 && minor >= 5)
}

// evCheckEnable 在「启用 Everything 功能」勾选时校验 Everything 是否可用
// （UI 线程调用，settings_ev.go 的勾选处理）。校验顺序：
//  1. Everything3 dll 存在且导出函数齐全；
//  2. Everything 正在运行（IPC 窗口 + 真实 Everything 进程校验）；
//  3. Everything 是 1.5 或以上版本。
//
// 任一不通过返回对应错误（弹窗提示用）；通过返回 nil。
// 勾选之后 Everything 退出 / dll 丢失 / 版本不符不再提示：evSearch 静默返回
// 空结果（见 evSearch），与既有语义一致。
func evCheckEnable() error {
	if !initEvDLL() {
		return fmt.Errorf("未找到 %s（请放入数据目录 %s）。", evDLLFile, dataDir())
	}
	if !evRunning() {
		return fmt.Errorf("Everything 未运行，请先启动 Everything。")
	}
	if !evVersionOK() {
		return fmt.Errorf("当前 Everything 不是 1.5 或以上版本。\nEverything3 dll 只兼容 Everything 1.5，请升级后重试。")
	}
	return nil
}

// initEvDLL 加载数据目录的 Everything3 64 位 dll（并发安全：evDLLMu 保护
// evDLL3Procs 的读-写，首调可能来自查询 goroutine 也可能来自 UI 线程）。
// 加载/缺函数失败返回 false（ev 搜索功能禁用；可用性校验见 evCheckEnable）。
func initEvDLL() bool {
	evDLLMu.Lock()
	defer evDLLMu.Unlock()
	return initEvDLLLocked()
}

// initEvDLLLocked 是 initEvDLL 的实现，调用方必须已持有 evDLLMu
// （evSearchDLL3 在持锁状态下也用它做兜底检查）。
func initEvDLLLocked() bool {
	if evDLL3Procs != nil {
		return true
	}
	dll, err := syscall.LoadDLL(filepath.Join(dataDir(), evDLLFile))
	if err != nil {
		return false // 用户未放置 dll：功能禁用
	}
	find := func(n string) *syscall.Proc {
		p, err := dll.FindProc(n)
		if err != nil {
			return nil
		}
		return p
	}
	s := &evDLL3Set{
		connect:        find("Everything3_ConnectW"),
		shutdown:       find("Everything3_ShutdownClient"),
		destroyClient:  find("Everything3_DestroyClient"),
		createState:    find("Everything3_CreateSearchState"),
		destroyState:   find("Everything3_DestroySearchState"),
		setText:        find("Everything3_SetSearchTextW"),
		addProp:        find("Everything3_AddSearchPropertyRequest"),
		addSort:        find("Everything3_AddSearchSort"),
		setViewCount:   find("Everything3_SetSearchViewportCount"),
		search:         find("Everything3_Search"),
		destroyResults: find("Everything3_DestroyResultList"),
		getViewCount:   find("Everything3_GetResultListViewportCount"),
		getPath:        find("Everything3_GetResultFullPathNameW"),
		getModified:    find("Everything3_GetResultDateModified"),
		getCreated:     find("Everything3_GetResultDateCreated"),
		getSize:        find("Everything3_GetResultSize"),
		getLastError:   find("Everything3_GetLastError"),
	}
	if s.connect == nil || s.shutdown == nil || s.destroyClient == nil ||
		s.createState == nil || s.destroyState == nil || s.setText == nil ||
		s.addProp == nil || s.addSort == nil || s.setViewCount == nil ||
		s.search == nil || s.destroyResults == nil || s.getViewCount == nil ||
		s.getPath == nil || s.getModified == nil || s.getCreated == nil {
		return false // 必需函数缺失：功能禁用
	}
	evDLL3Procs = s
	return true
}

// evSearchDLL3 用 Everything3（1.5 官方 SDK）dll 执行一次查询。官方推荐流程
// （Everything 1.5 SDK 文档 Example Usage）：
// Connect(NULL，失败回退 "1.5a" 实例) → CreateSearchState → SetSearchTextW
// （含 ext: 扩展名限定，行为与旧协议一致）→ AddSearchPropertyRequest
// （PATH_AND_NAME/DATE_MODIFIED/DATE_CREATED，dll 支持时另加 SIZE）→
// AddSearchSort(DATE_MODIFIED, 倒序) → SetSearchViewportCount(maxResults) →
// Search（同步阻塞，goroutine+
// 超时兜底）→ GetResultListViewportCount + 逐条读取 → DestroyResultList →
// DestroySearchState → DestroyClient。
func evSearchDLL3(search string, maxResults int, exts []string) []evResult {
	evDLLMu.Lock()
	if !initEvDLLLocked() {
		evDLLMu.Unlock()
		return nil
	}
	s := evDLL3Procs
	full := search
	if len(exts) > 0 {
		full += " ext:" + strings.Join(exts, ";")
	}
	// Search 同步阻塞（内部等 DB 加载 + 属性收集）：goroutine + 超时兜底，
	// 超时后内部 goroutine 挂起不回收（极罕见，Everything 正常时查询毫秒级）。
	done := make(chan []evResult, 1)
	go func() {
		// 连接：先默认实例，失败回退 1.5a 实例（官方示例模式，覆盖 alpha 版）。
		client, _, _ := s.connect.Call(0)
		if client == 0 {
			inst := syscall.StringToUTF16Ptr("1.5a")
			client, _, _ = s.connect.Call(uintptr(unsafe.Pointer(inst)))
		}
		if client == 0 {
			done <- nil
			return
		}
		defer s.shutdown.Call(client)
		defer s.destroyClient.Call(client)
		state, _, _ := s.createState.Call()
		if state == 0 {
			done <- nil
			return
		}
		defer s.destroyState.Call(state)
		s.setText.Call(state, uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(full))))
		s.addProp.Call(state, ev3PropPathAndName)
		if s.getSize != nil {
			s.addProp.Call(state, ev3PropSize)
		}
		s.addProp.Call(state, ev3PropDateMod)
		s.addProp.Call(state, ev3PropDateCreated)
		s.addSort.Call(state, ev3PropDateMod, 0) // ascending=FALSE：修改时间倒序
		s.setViewCount.Call(state, uintptr(maxResults))
		list, _, _ := s.search.Call(client, state)
		if list == 0 {
			done <- nil
			return
		}
		defer s.destroyResults.Call(list)
		n, _, _ := s.getViewCount.Call(list)
		num := int(int64(n))
		if num > maxResults {
			num = maxResults
		}
		out := make([]evResult, 0, num)
		for i := 0; i < num; i++ {
			buf := make([]uint16, 1024)
			if r, _, _ := s.getPath.Call(list, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), 1024); int64(r) <= 0 {
				continue
			}
			var e evResult
			e.Path = syscall.UTF16ToString(buf)
			if m, _, _ := s.getModified.Call(list, uintptr(i)); uint64(m) != ev3Uint64Max {
				e.ModTime = evFiletimeToTime(uint64(m))
			}
			if c, _, _ := s.getCreated.Call(list, uintptr(i)); uint64(c) != ev3Uint64Max {
				e.CreatedTime = evFiletimeToTime(uint64(c))
			}
			// 大小：目录返回 0（Everything 对目录不计大小），未知返回
			// EVERYTHING3_UINT64_MAX；两者统一记 0，悬停「大小」行按未知处理。
			if s.getSize != nil {
				if sz, _, _ := s.getSize.Call(list, uintptr(i)); uint64(sz) != ev3Uint64Max {
					e.Size = uint64(sz)
				}
			}
			out = append(out, e)
		}
		done <- out
	}()
	select {
	case r := <-done:
		evDLLMu.Unlock()
		return r
	case <-time.After(evQueryTotal):
		// 超时兜底：内部 goroutine 可能仍卡在 dll 查询里，此处不能立即放
		// 锁——否则下一次查询会与它并发进 dll（见 evDLLMu 的串行化语义）。
		// 由等待 goroutine 在内部查询写入 done（含各错误分支，必然到达）
		// 之后再放锁，期间新查询在锁上排队。
		go func() {
			<-done
			evDLLMu.Unlock()
		}()
		return nil
	}
}

// evFiletimeUint64 把 Win32 FILETIME 结构转成 uint64（100ns 计数）。
func evFiletimeUint64(ft *win.FILETIME) uint64 {
	if ft == nil {
		return 0
	}
	return uint64(ft.DwHighDateTime)<<32 | uint64(ft.DwLowDateTime)
}

// evSearch 同步（阻塞）执行一次 Everything 查询，返回按修改时间倒序的结果。
// exts 是限定的扩展名列表（小写不带点，如 ["exe","lnk"]）：非空时搜索串
// 追加 " ext:exe;lnk" 限定扩展名；为空时不限定（搜全部文件）。
// 必须在非 UI 线程调用：查询整体同步阻塞（最长 evQueryTotal，内部另用
// goroutine 执行 dll 调用 + 超时兜底，见 evSearchDLL3），不能卡 UI 线程。
// 一切失败路径静默返回 nil，不产生任何报错。
func evSearch(search string, maxResults int, exts []string) []evResult {
	// Everything3（1.5 官方 SDK）dll 接入（用户选定，彻底放弃手写协议）：
	// dll 可用时先做对端身份校验（Everything 未运行/伪窗口快速失败），
	// 再走 dll 查询；dll 缺失时功能静默禁用（返回 nil，不提示——可用性
	// 校验只在「启用 Everything 功能」勾选时做，见 evCheckEnable）。
	if initEvDLL() {
		if !evRunning() {
			return nil // Everything 未运行 / 对端校验失败
		}
		return evSearchDLL3(search, maxResults, exts)
	}
	return nil // dll 缺失：ev 搜索功能静默禁用（与 Everything 未运行同语义）
}

// evFiletimeToTime 把 FILETIME（1601-01-01 起 100ns 间隔）转成 time.Time。
func evFiletimeToTime(ft uint64) time.Time {
	const epochOffset = 116444736000000000 // 1601-01-01 到 1970-01-01 的 100ns 数
	return time.Unix(0, int64(ft-epochOffset)*100)
}

// ---------------------------------------------------------------------------
// 快捷方式目标解析（去重判定用）：COM IShellLinkW + IPersistFile，
// 纯 vtable 调用，无 cgo。解析失败返回空串（按「没有指向路径」处理）。
// ---------------------------------------------------------------------------

var (
	ole32EV                = syscall.NewLazyDLL("ole32.dll")
	procEvCoInitializeEx   = ole32EV.NewProc("CoInitializeEx")
	procEvCoUninitialize   = ole32EV.NewProc("CoUninitialize")
	procEvCoCreateInstance = ole32EV.NewProc("CoCreateInstance")
)

type evGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	clsidShellLink  = evGUID{0x00021401, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIShellLinkW  = evGUID{0x000214F9, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIPersistFile = evGUID{0x0000010B, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
)

// evComCall 调用 COM 对象的 vtable 第 index 个方法（index 0 起算，含 IUnknown）。
func evComCall(obj unsafe.Pointer, index uintptr, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + index*8))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(obj)}, args...)...)
	return r
}

// evResolveLnk 解析快捷方式的目标路径与参数。失败返回空串。
// 仅在后台 goroutine 调用（COM 初始化在线程内进行，不触碰 UI 线程）。
func evResolveLnk(path string) (target, args string) {
	// STA COM 对象与线程绑定：锁线程，防止对象随 goroutine 迁移失效。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := procEvCoInitializeEx.Call(0, 2 /*COINIT_APARTMENTTHREADED*/)
	// 仅 S_OK（本线程首次初始化）时成对 CoUninitialize；S_FALSE（已初始化）
	// 不需要也不应再调（本函数即本线程唯一的初始化方，不存在「由调用者
	// 负责」的路径——与 special.go 的做法一致）
	if int32(hr) == 0 {
		defer procEvCoUninitialize.Call()
	}
	var ppv unsafe.Pointer
	r, _, _ := procEvCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidShellLink)), 0, 1 /*CLSCTX_INPROC_SERVER*/,
		uintptr(unsafe.Pointer(&iidIShellLinkW)), uintptr(unsafe.Pointer(&ppv)))
	if int32(r) < 0 || ppv == nil {
		return "", ""
	}
	defer evComCall(ppv, 2) // Release

	// IShellLinkW::QueryInterface -> IPersistFile::Load(lnk 路径)
	var pf unsafe.Pointer
	if hr := evComCall(ppv, 0, uintptr(unsafe.Pointer(&iidIPersistFile)), uintptr(unsafe.Pointer(&pf))); int32(hr) < 0 || pf == nil {
		return "", ""
	}
	defer evComCall(pf, 2) // Release
	pw := syscall.StringToUTF16Ptr(path)
	if hr := evComCall(pf, 5 /*Load*/, uintptr(unsafe.Pointer(pw)), 0 /*STGM_READ*/); int32(hr) < 0 {
		return "", ""
	}

	// IShellLinkW::GetPath(SLGP_UNCPRIORITY) 与 GetArguments
	buf := make([]uint16, 1024)
	if hr := evComCall(ppv, 3 /*GetPath*/, uintptr(unsafe.Pointer(&buf[0])), 1024, 0, 2 /*SLGP_UNCPRIORITY*/); int32(hr) >= 0 {
		target = syscall.UTF16ToString(buf)
	}
	abuf := make([]uint16, 1024)
	if hr := evComCall(ppv, 10 /*GetArguments*/, uintptr(unsafe.Pointer(&abuf[0])), 1024); int32(hr) >= 0 {
		args = syscall.UTF16ToString(abuf)
	}
	return target, args
}

// ---------------------------------------------------------------------------
// 候补结果图标：从文件系统提取真实图标（SHGetFileInfoW 拿 HICON，再读像素），
// 缩放到当前图标尺寸。提取在后台 goroutine，失败返回 nil（列表无图标不影响使用）。
// ---------------------------------------------------------------------------

var (
	shell32EV          = syscall.NewLazyDLL("shell32.dll")
	procEvSHGetFileInfo = shell32EV.NewProc("SHGetFileInfoW")
	gdi32EV            = syscall.NewLazyDLL("gdi32.dll")
	procEvGetDIBits     = gdi32EV.NewProc("GetDIBits")
)

// evExtractIcon 提取 path 对应文件的图标并缩放到 size×cellH（与列表行高一致）。
func evExtractIcon(path string, size, cellH int) *image.RGBA {
	if path == "" {
		return nil
	}
	var sfi win.SHFILEINFO
	r, _, _ := procEvSHGetFileInfo.Call(
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(path))),
		0,
		uintptr(unsafe.Pointer(&sfi)),
		uintptr(unsafe.Sizeof(sfi)),
		uintptr(win.SHGFI_ICON|win.SHGFI_LARGEICON),
	)
	if r == 0 || sfi.HIcon == 0 {
		return nil
	}
	defer win.DestroyIcon(sfi.HIcon)
	img, err := evIconToRGBA(sfi.HIcon)
	if err != nil {
		return nil
	}
	if size > 0 && (img.Bounds().Dx() != size || cellH > size) {
		img = renderIcon(img, size, cellH)
	}
	return img
}

// evIconToRGBA 把 HICON 转成 *image.RGBA。
// GetDIBits 从图标位图拷出的像素是 BGRA 预乘 alpha，这里转 RGBA 并反预乘
// （walk 的 hBitmapFromImage 按非预乘处理，预乘像素直接交过去会双重预乘、边缘发暗）。
func evIconToRGBA(hicon win.HICON) (*image.RGBA, error) {
	var ii win.ICONINFO
	if !win.GetIconInfo(hicon, &ii) {
		return nil, errors.New("GetIconInfo failed")
	}
	defer func() {
		if ii.HbmColor != 0 {
			win.DeleteObject(win.HGDIOBJ(ii.HbmColor))
		}
		if ii.HbmMask != 0 {
			win.DeleteObject(win.HGDIOBJ(ii.HbmMask))
		}
	}()
	if ii.HbmColor == 0 {
		return nil, errors.New("icon has no color bitmap")
	}
	var bm win.BITMAP
	if win.GetObject(win.HGDIOBJ(ii.HbmColor), uintptr(unsafe.Sizeof(bm)), unsafe.Pointer(&bm)) == 0 {
		return nil, errors.New("GetObject failed")
	}
	w, h := int(bm.BmWidth), int(bm.BmHeight)
	if w <= 0 || h <= 0 || w > 512 || h > 512 {
		return nil, errors.New("bad icon size")
	}

	// GetDIBits 到 32bpp 顶层 DIB（自下而上翻转，负高度即得正立）。
	var bi win.BITMAPINFOHEADER
	bi.BiSize = uint32(unsafe.Sizeof(bi))
	bi.BiWidth = int32(w)
	bi.BiHeight = -int32(h)
	bi.BiPlanes = 1
	bi.BiBitCount = 32
	bi.BiCompression = win.BI_RGB
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	hdc := win.GetDC(0)
	defer win.ReleaseDC(0, hdc)
	if win.GetDIBits(hdc, ii.HbmColor, 0, uint32(h), &img.Pix[0],
		(*win.BITMAPINFO)(unsafe.Pointer(&bi)), win.DIB_RGB_COLORS) == 0 {
		return nil, errors.New("GetDIBits failed")
	}

	for i := 0; i < w*h; i++ {
		si := i * 4
		b, g, r, a := img.Pix[si], img.Pix[si+1], img.Pix[si+2], img.Pix[si+3]
		if a > 0 && a < 255 {
			r = uint8(int(r) * 255 / int(a))
			g = uint8(int(g) * 255 / int(a))
			b = uint8(int(b) * 255 / int(a))
		}
		img.Pix[si], img.Pix[si+1], img.Pix[si+2] = r, g, b
	}
	return img, nil
}

// ---------------------------------------------------------------------------
// 收录判定（去重）辅助：路径归一化与 CLaunch 已收录路径集合。
// ---------------------------------------------------------------------------

// evNormPath 归一化路径用于比较：统一分隔符（filepath.Clean 在 Windows 上
// 把 / 转 \）、解析 . 与 ..、去尾部分隔符、转小写（Windows 路径大小写不敏感）。
func evNormPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return strings.ToLower(filepath.Clean(p))
}

// evPathBlocked 判断路径是否命中屏蔽列表（包含匹配，大小写不敏感）。
// 屏蔽项不做路径归一化（保留 `\temp\` 这类尾斜杠），避免 `\temp\` 误伤
// `\tempfile\` 之类的目录名；匹配目标仅转小写。
func evPathBlocked(p string, blocks []string) bool {
	p = strings.ToLower(strings.TrimSpace(p))
	if p == "" {
		return false
	}
	for _, b := range blocks {
		b = strings.ToLower(strings.TrimSpace(b))
		if b != "" && strings.Contains(p, b) {
			return true
		}
	}
	return false
}

// evPlainKeywords 判断搜索关键词是否全部为普通文本（无 Everything 特殊语法）。
// 特殊语法（ext:/regex:/path: 等函数、通配符 *?、或 |、分组 ()、引号、比较符等）
// 交给 Everything 解析，客户端不做二次校验，避免误杀。
func evPlainKeywords(kws []string) bool {
	for _, kw := range kws {
		if kw == "" {
			continue
		}
		for _, r := range kw {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
				(r >= '0' && r <= '9') || r == '_' {
				continue
			}
			if r >= 0x3400 && r <= 0x9FFF { // CJK 表意文字
				continue
			}
			return false
		}
	}
	return true
}

// evNameMatches 校验文件名是否包含全部关键词（仅在关键词全部为普通文本时
// 调用，见 evPlainKeywords）。候补结果的客户端关键词二次过滤已删除——同义词
// /拼音插件的语义扩展结果文件名不含关键词原文，会被误杀；本函数现仅用于
// 「exe 优先补全」判定（gui.go：无参数 lnk 的目标文件名匹配全部关键词且真实
// 存在时，以目标 exe 替代 lnk 显示）。
func evNameMatches(name string, kws []string) bool {
	name = strings.ToLower(name)
	for _, kw := range kws {
		if kw == "" {
			continue
		}
		if !strings.Contains(name, strings.ToLower(kw)) {
			return false
		}
	}
	return true
}

// evCollectedSet 构建「CLaunch 已收录」路径集合（Everything 结果命中即不显示）。
//
// 收录判定（用户选定）：
//   - 仅无参数按钮构成收录——按钮自身 Parameter 为空，且快捷方式解析出的
//     目标也不带参数（lnk 自身参数也算参数）。带参数的按钮不是「纯路径条目」，
//     Everything 搜到的裸路径仍是独立内容，照常显示；
//   - 路径一致即命中：快捷方式同时以「自身路径」（lnk 文件本身）与
//     「指向路径」（lnk 解析目标）两种形态参与判定；普通按钮用自身路径。
//   - URL/特殊文件夹按钮没有真实文件路径，不参与。
//
// 必须在后台 goroutine 调用（内部做 lnk COM 解析）。
//
// 结果按按钮列表底层数组指针缓存：列表没变（无热重载）时直接复用上次结果，
// 避免每次候补查询都把所有 lnk 按钮重新做一遍 COM 解析（快速输入时是
// 重复的纯后台开销）。热重载换新切片后指针变化，自动重建。
func evCollectedSet(buttons []*Button) map[string]bool {
	ptr := reflect.ValueOf(buttons).Pointer()
	evCollectedMu.Lock()
	defer evCollectedMu.Unlock()
	if evCollectedCached != nil && evCollectedCachedPtr == ptr {
		return evCollectedCached
	}
	set := buildEvCollectedSet(buttons)
	evCollectedCachedPtr = ptr
	evCollectedCached = set
	return set
}

var (
	evCollectedMu     sync.Mutex
	evCollectedCached map[string]bool
	evCollectedCachedPtr uintptr
)

// buildEvCollectedSet 是 evCollectedSet 的实际构建逻辑（见上方注释）。
func buildEvCollectedSet(buttons []*Button) map[string]bool {
	set := make(map[string]bool)
	for _, b := range buttons {
		if b.Parameter != "" || b.IsURL || b.IsSpecialFolder {
			continue
		}
		paths := []string{}
		// 自身路径：解析后的绝对路径（File 相对路径解析后同此）。
		if b.ResolvedFile != "" {
			paths = append(paths, b.ResolvedFile)
		}
		// 快捷方式：解析目标路径；目标带参数则不算纯收录（跳过指向路径，
		// 自身路径已在上方加入）。
		if strings.HasSuffix(strings.ToLower(b.ResolvedFile), ".lnk") {
			if t, args := evResolveLnk(b.ResolvedFile); t != "" && args == "" {
				paths = append(paths, t)
			}
		}
		for _, p := range paths {
			if norm := evNormPath(p); norm != "" {
				set[norm] = true
			}
		}
	}
	return set
}
