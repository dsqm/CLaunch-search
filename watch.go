package main

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ---------------------------------------------------------------------------
// CLaunch.ini / ClIcons.bin 变更监控与热重载。
//
// CLaunch 会随时改写 Data\CLaunch.ini（增删改按钮）和 Data\ClIcons.bin（图标），
// 而本程序只在启动时读取一次——挂后台后新加的程序就搜不到了。
//
// 监控用 ReadDirectoryChangesW（内核在文件写入/替换的瞬间推送事件）：
// 无变化时零系统调用（监控线程阻塞在内核里，不占 CPU、不让处理器离开
// 低功耗状态），变化毫秒级感知；定时 stat 轮询则每秒固定唤醒、最坏要
// 1 秒才发现变化（Everything 自身也是这套内核通知机制）。
// 同步阻塞模式（不传 OVERLAPPED）：每个目标目录一个监控 goroutine，
// 与 gui.go 里悬停轮询同一套安全模式（stopped 标志 + goroutine + mw.Synchronize）。
//
// 事件不直接触发重载：CLaunch 写文件可能分多段/连写两个文件，每个事件
// 重置 500ms 安静期定时器，安静期结束（最后一个事件后 500ms 无新事件 =
// 写完了）才回调 reload 一次。
// ---------------------------------------------------------------------------

// watchQuiet 是事件防抖的安静期：最后一个文件事件之后静默这么久才重载。
const watchQuiet = 500 * time.Millisecond

// watchHub 汇聚各目录监控线程的事件并做无损合并：
// pendIni/pendIcons 记录「有待重载的文件」，sig（容量 1）只当唤醒信号——
// 事件风暴时信号可合并、标记不丢失（比直接发结构体的 channel 稳：
// 永远不会满、不会丢标记）。
type watchHub struct {
	mu                 sync.Mutex
	pendIni, pendIcons bool
	sig                chan struct{}
}

func (h *watchHub) trigger(ini, icons bool) {
	h.mu.Lock()
	if ini {
		h.pendIni = true
	}
	if icons {
		h.pendIcons = true
	}
	h.mu.Unlock()
	select {
	case h.sig <- struct{}{}:
	default:
	}
}

// take 取走并清零待重载标记。
func (h *watchHub) take() (ini, icons bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ini, icons = h.pendIni, h.pendIcons
	h.pendIni, h.pendIcons = false, false
	return
}

// 当前已打开的监控句柄（消息循环结束后 watchCancelAll 取消阻塞用）。
var (
	watchHandlesMu sync.Mutex
	watchHandles   []windows.Handle
)

// watchCancelAll 取消所有监控：阻塞中的 ReadDirectoryChangesW 以
// ERROR_OPERATION_ABORTED 返回、监控 goroutine 检测 stopped 后退出并自行
// 关闭句柄（只取消、不关闭——句柄由 watchDir 独占持有，避免双重 CloseHandle
// 在句柄值被系统复用后误伤其他对象）。runGUI 消息循环结束后调用。
func watchCancelAll() {
	watchHandlesMu.Lock()
	defer watchHandlesMu.Unlock()
	for _, h := range watchHandles {
		_ = windows.CancelIoEx(h, nil)
	}
}

func watchReg(h windows.Handle) {
	watchHandlesMu.Lock()
	watchHandles = append(watchHandles, h)
	watchHandlesMu.Unlock()
}

// watchUnreg 把已关闭的句柄从注册表移除（watchDir 重开循环里旧句柄会被
// 关闭，留着会被 watchCancelAll 误取消）。
func watchUnreg(h windows.Handle) {
	watchHandlesMu.Lock()
	for i, x := range watchHandles {
		if x == h {
			watchHandles = append(watchHandles[:i], watchHandles[i+1:]...)
			break
		}
	}
	watchHandlesMu.Unlock()
}

// watchConfigFiles 监控 p.Ini / p.Icons 变化并回调 reload。reload 在后台
// goroutine 里调用（读盘/解析不卡 UI），UI 更新由 reload 内部自行 Synchronize。
// 两文件通常同在 Data 目录（一个监控线程）；-ini 指到别的目录时各自监控。
// 调用方负责先等启动加载完成（buildSearchKeys 依赖拼音表，见 runGUI 调用处）。
func watchConfigFiles(p appPaths, reload func(ini, icons bool)) {
	// 按目录分组目标文件：目录 → {监控 ini?, 监控 icons?}。
	type targets struct{ ini, icons bool }
	dirs := map[string]*targets{}
	for _, t := range []struct {
		path string
		ini  bool
	}{{p.Ini, true}, {p.Icons, false}} {
		d := filepath.Dir(t.path)
		dt := dirs[d]
		if dt == nil {
			dt = &targets{}
			dirs[d] = dt
		}
		if t.ini {
			dt.ini = true
		} else {
			dt.icons = true
		}
	}
	hub := &watchHub{sig: make(chan struct{}, 1)}
	iniName := strings.ToLower(filepath.Base(p.Ini))
	iconsName := strings.ToLower(filepath.Base(p.Icons))
	for dir, dt := range dirs {
		go watchDir(dir, dt.ini, dt.icons, iniName, iconsName, hub)
	}
	// 防抖循环：事件 → 启动/重置安静期定时器；安静期结束才重载一次
	// （take 为空说明是循环里残留的空触发，跳过）。
	fire := make(chan struct{}, 1)
	var timer *time.Timer
	for atomic.LoadInt32(&stopped) == 0 {
		select {
		case <-hub.sig:
			if timer != nil {
				timer.Stop()
			}
			timer = time.AfterFunc(watchQuiet, func() {
				select {
				case fire <- struct{}{}:
				default:
				}
			})
		case <-fire:
			timer = nil
			if ini, icons := hub.take(); ini || icons {
				func() {
					defer func() { _ = recover() }() // 重载异常不拖垮监控
					reload(ini, icons)
				}()
			}
		}
	}
	if timer != nil {
		timer.Stop()
	}
}

// watchDir 阻塞监控单个目录：ReadDirectoryChangesW 同步模式（不传
// OVERLAPPED），调用线程睡在内核里直到有事件/被取消，无变化零开销。
// 只监控直接子文件（watchSubTree=false），事件按文件名过滤——Data 目录里
// RunLog.ini（本程序写）等无关写入不触发重载。
// 目录打开失败（暂时不可用）退避重开；ReadDirectoryChangesW 出错（目录
// 被删/替换等）同样重开；事件缓冲区溢出按「两文件都可能变化」兜底。
func watchDir(dir string, wantIni, wantIcons bool, iniName, iconsName string, hub *watchHub) {
	defer func() { _ = recover() }() // 监控循环异常不拖垮进程
	mask := uint32(windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_LAST_WRITE |
		windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_CREATION)
	for atomic.LoadInt32(&stopped) == 0 {
		h, err := windows.CreateFile(
			windows.StringToUTF16Ptr(dir),
			windows.FILE_LIST_DIRECTORY,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_BACKUP_SEMANTICS,
			0,
		)
		if err != nil {
			time.Sleep(time.Second) // 目录暂时打不开（被锁/暂时不存在）：退避重试
			continue
		}
		watchReg(h)
		// ReadDirectoryChangesW 要求缓冲区按 DWORD（4 字节）对齐，否则立即
		// 返回 ERROR_NOACCESS(998)「Invalid access to memory location」。
		// Go 的 []byte 无对齐保证（栈/堆摆放全看运气），用 []uint32 拿到
		// 保证对齐的缓冲，再转成字节视图交给 API 与解析器。
		wbuf := make([]uint32, 64*1024/4)
		buf := unsafe.Slice((*byte)(unsafe.Pointer(&wbuf[0])), len(wbuf)*4)
		for {
			var ret uint32
			err := windows.ReadDirectoryChanges(h, &buf[0], uint32(len(buf)), false, mask, &ret, nil, 0)
			if atomic.LoadInt32(&stopped) != 0 {
				break
			}
			if err != nil {
				if errors.Is(err, windows.ERROR_NOTIFY_ENUM_DIR) {
					// 事件缓冲区溢出：丢了哪些事件不可知，按两文件都可能变化兜底。
					hub.trigger(true, true)
					continue
				}
				break // 句柄失效（目录被删/替换等）：重开
			}
			ini, icons := false, false
			for _, name := range fniNames(buf[:], ret) {
				if wantIni && name == iniName {
					ini = true
				}
				if wantIcons && name == iconsName {
					icons = true
				}
			}
			if ini || icons {
				hub.trigger(ini, icons)
			}
		}
		watchUnreg(h)
		_ = windows.CloseHandle(h)
		time.Sleep(200 * time.Millisecond) // 重开前小退避，防错误风暴空转
	}
}

// fniNames 解析 ReadDirectoryChangesW 输出缓冲里的全部文件名（已小写）。
// FILE_NOTIFY_INFORMATION 是变长记录链：NextEntryOffset（4 字节对齐）步进，
// 0 表示结束；FileNameLength 按字节计（UTF-16 每字符 2 字节）。
// 记录不完整（截断）时放弃剩余部分——正常不会发生，防御性兜底。
func fniNames(buf []byte, ret uint32) []string {
	const hdr = 12 // NextEntryOffset + Action + FileNameLength（三个 uint32）
	var names []string
	off := 0
	for off+hdr <= int(ret) {
		fni := (*windows.FileNotifyInformation)(unsafe.Pointer(&buf[off]))
		n := int(fni.FileNameLength) / 2
		if off+hdr+2*n > int(ret) {
			break
		}
		us := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[off+hdr])), n)
		names = append(names, strings.ToLower(windows.UTF16ToString(us)))
		if fni.NextEntryOffset == 0 {
			break
		}
		off += int(fni.NextEntryOffset)
	}
	return names
}

// loadSearchData 重新解析 CLaunch.ini 并重建搜索索引，供热重载使用。
// CLaunch.ini 与 RunLog.ini 并行读（互不依赖）；拼音表启动时已加载
//（重建拼音表会原地换新表），这里不重读。buildSearchKeys 与 checkDeadLinks
// 写不同字段，同样并行——总耗时从串行四步降为两步取最大值。
// 注意：调用前须保证拼音表已加载（buildSearchKeys 依赖 pinyinCodes）。
func loadSearchData(p appPaths) ([]*Button, int, error) {
	type iniResult struct {
		buttons   []*Button
		slotCount int
		err       error
	}
	iniCh := make(chan iniResult, 1)
	go func() {
		b, sc, _, err := LoadCLaunch(p.Ini, p.ClaunchExeDir)
		iniCh <- iniResult{b, sc, err}
	}()
	var counts map[string]int
	var runLogErr error
	var wgRL sync.WaitGroup
	wgRL.Add(1)
	go func() { defer wgRL.Done(); counts, runLogErr = loadRunLog(p.RunLog) }()

	ir := <-iniCh
	if ir.err != nil {
		return nil, 0, ir.err
	}
	// 死链标记（热重载时同步刷新，目标文件/应用是否仍存在）与搜索键
	// 构建并行：两者写不同字段，互不依赖。
	var wgDead sync.WaitGroup
	wgDead.Add(1)
	go func() { defer wgDead.Done(); checkDeadLinks(ir.buttons) }()
	buildSearchKeys(ir.buttons)
	wgDead.Wait()
	wgRL.Wait()
	if runLogErr != nil {
		return nil, 0, runLogErr
	}
	for _, bb := range ir.buttons {
		bb.Count = counts[runLogKey(bb)]
	}
	return ir.buttons, ir.slotCount, nil
}
