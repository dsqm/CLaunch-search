package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
	"golang.org/x/sys/windows"
)

// Shell API 过程声明：打开父文件夹并选中目标使用 SHOpenFolderAndSelectItems +
// SHParseDisplayName（系统 Shell 标准「打开文件夹并选中项」API，不硬编码
// explorer.exe）；procCoInitEx 用于防御性 COM 初始化。
var (
	shell32Mod                     = windows.NewLazySystemDLL("shell32")
	procSHOpenFolderAndSelectItems = shell32Mod.NewProc("SHOpenFolderAndSelectItems")
	procSHParseDisplayName         = shell32Mod.NewProc("SHParseDisplayName")
	ole32Mod                       = windows.NewLazySystemDLL("ole32")
	procCoInitEx                   = ole32Mod.NewProc("CoInitializeEx")
)

// launch 用 ShellExecute 启动按钮目标（与 CLsearch 的 Run 行为一致）。
func launch(b *Button) error {
	return launchWithVerb(b, "")
}

// launchWithVerb 与 launch 相同，但可强制指定 verb（如 "runas" 以管理员身份运行）。
func launchWithVerb(b *Button, forceVerb string) error {
	return launchWithExtra(b, forceVerb, nil)
}

// clipboardMarker 是参数（Parameter）里的剪贴板替换标记：启动时用剪贴板
// 文本替换第一个出现处（见 replaceClipboardMarker）。
const clipboardMarker = "<clipboard>"

// expandClipboardParam 把参数中的第一个 <clipboard> 替换成剪贴板文本。
// 剪贴板为空或非文本（如图片）时保留原标记；多行文本的换行/制表符转成
// 空格（命令行参数不应带控制字符）。替换在参数组装处统一做，普通启动、
// runas 提权、降权启动三条路径都生效。
func expandClipboardParam(params string) string {
	return replaceClipboardMarker(params, clipboardText())
}

// isBatchTarget 判断启动目标是否为 .bat/.cmd（这类目标由 cmd 解释参数，
// 不可信来源的参数须转义，见 escapeCmdMeta）。
func isBatchTarget(file string) bool {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".bat", ".cmd":
		return true
	}
	return false
}

// escapeCmdMeta 对文本做 cmd 元字符转义（在 & | < > ^ " 前加 ^ 前缀），
// 防止剪贴板/拖放内容注入 .bat/.cmd 目标的 cmd /c 命令行（粘贴劫持场景：
// 恶意网页把剪贴板塞成 "x & calc" 之类，用户对批处理按钮按回车即被利用；
// 资源管理器拖放的路径已被引号包裹，引号内的元字符 cmd 不解析，不受影响）。
// 只用于不可信来源（剪贴板）的文本；ini 配置参数按用户本意原样传递。
// 折叠空白后再转义（见 expandClipboardParamFor）：避免给折叠后消失的
// 空白留下孤立 ^。
func escapeCmdMeta(s string) string {
	if !strings.ContainsAny(s, "&|<>^\"") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, c := range s {
		if strings.ContainsRune("&|<>^\"", c) {
			b.WriteByte('^')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// expandClipboardParamFor 是 expandClipboardParam 的批量目标变体：目标为
// .bat/.cmd 时，对剪贴板插入的文本先折叠空白再做 cmd 元字符转义。
func expandClipboardParamFor(params, file string) string {
	text := clipboardText()
	if isBatchTarget(file) {
		text = escapeCmdMeta(strings.Join(strings.Fields(text), " "))
	}
	return replaceClipboardMarker(params, text)
}

// replaceClipboardMarker 是 expandClipboardParam 的纯函数部分（可单测）：
// 把 params 中第一个 <clipboard> 替换为 text；text 为空（空剪贴板/非文本）
// 或清洗后仍为空时保留原标记；只替换第一个出现处，其余保留原文。
// text 的换行/制表符/连续空格统一折叠成单个空格。
func replaceClipboardMarker(params, text string) string {
	if !strings.Contains(params, clipboardMarker) {
		return params
	}
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return params
	}
	return strings.Replace(params, clipboardMarker, text, 1)
}

// clipboardText 读取剪贴板内容用于 <clipboard> 替换，按优先级：
//   - CF_UNICODETEXT：普通文本（复制文本场景）；
//   - CF_HDROP：资源管理器复制的文件 → 文件路径（多文件引号包裹、空格分隔）；
//   - 其它（图片等）/ 空：返回空串（调用方保留 <clipboard> 原标记）。
func clipboardText() string {
	t, err := walk.Clipboard().Text()
	if err == nil && t != "" {
		return t
	}
	return clipboardDropText()
}

// clipboardDropText 读取 CF_HDROP 剪贴板（资源管理器复制的文件）的文件路径
// 列表，返回引号包裹、空格分隔的路径串（与拖放传参一致，路径含空格安全）；
// 剪贴板里没有文件或读取失败返回空串。
func clipboardDropText() string {
	if !win.OpenClipboard(0) {
		return ""
	}
	defer win.CloseClipboard()
	h := win.GetClipboardData(win.CF_HDROP)
	if h == 0 {
		return ""
	}
	// DragQueryFile 的 iFile=0xFFFFFFFF 表示「返回文件数」。
	n := win.DragQueryFile(win.HDROP(h), ^uint(0), nil, 0)
	out := ""
	for i := uint(0); i < n; i++ {
		cch := win.DragQueryFile(win.HDROP(h), i, nil, 0) // 不含终止 NUL
		buf := make([]uint16, cch+1)
		win.DragQueryFile(win.HDROP(h), i, &buf[0], cch+1)
		out = appendArg(out, syscall.UTF16ToString(buf))
	}
	return out
}

// launchWithStdUser 强制以「标准用户身份」运行按钮目标——右键菜单/快捷键在
// 降权模式（程序本身是管理员）下的操作，与 launchWithVerb(b, "runas") 的
// 提权强制对称（无视按钮自身的 CLaunch2/3 级别）。特殊文件夹先分流
// launchSpecial（shell 项没有权限概念，与普通启动一致）；可执行目标走
// privilege.go 的降权启动；其余（lnk/url/文档等）退回普通 open。
func launchWithStdUser(b *Button) error {
	if b.IsSpecialFolder && b.SpecialKind != specialNone {
		return launchSpecial(b)
	}
	file := b.ResolvedFile
	params := expandClipboardParamFor(b.Parameter, file)
	dir := b.ResolvedDir
	if file == "" {
		if params == "" {
			return nil
		}
		file = params
		params = ""
	}
	return launchStandardUser(file, params, dir)
}

// shellLaunch 用 ShellExecuteEx 启动目标。失败时由系统弹出自带报错框
// （「Windows 找不到文件 '...'」，用户选定方案）。
//
// 必须用 ShellExecuteEx 而不是 ShellExecute：后者在现代 Windows 上失败时
// 不会弹错（用户实测）；Explorer / Win+R 的「Windows 找不到文件」弹窗
// 都来自 ShellExecuteEx 的默认错误 UI——不带 SEE_MASK_FLAG_NO_UI 即会显示。
// Hwnd 传主窗口句柄（launchOwnerHwnd，见 menu.go）使弹窗以主窗口为所有者，
// 主窗口置顶时也能盖在上面。
// 返回错误时 errno 即 SE_ERR_*；用户取消 UAC 提权返回 ERROR_CANCELLED(1223)，
// 此时系统不弹窗。
func shellLaunch(verb, file, params, dir string) error {
	sei := &shellExecuteInfo{
		CbSize:       uint32(unsafe.Sizeof(shellExecuteInfo{})),
		Hwnd:         windows.Handle(launchOwnerHwnd), // 系统错误弹窗的所有者
		LpVerb:       windows.StringToUTF16Ptr(verb),
		LpFile:       windows.StringToUTF16Ptr(file),
		LpParameters: windows.StringToUTF16Ptr(params),
		LpDirectory:  windows.StringToUTF16Ptr(dir),
		NShow:        windows.SW_SHOWNORMAL,
	}
	r, _, e := shellExecuteExW.Call(uintptr(unsafe.Pointer(sei)))
	if r == 0 {
		// Call 的第三返回值是 syscall.Errno；为 0 时兜底 EINVAL（与 x/sys 的
		// errnoErr 行为一致），避免返回值为零的错误让调用方误判。
		if errno, ok := e.(syscall.Errno); ok && errno != 0 {
			return errno
		}
		return syscall.EINVAL
	}
	return nil
}

// fireChain 由 runGUI 赋值（实现见 gui_launch.go 的 fireChainLaunch）：按钮
// 正常激活（非拖放）且带连锁配置时，进入「主按钮 + 各目标」的启动时间线。
// 包级函数变量是为了让底层 launch.go 不依赖 mw/stopped 等 UI 设施，
// 与 tabNavFunc/escKeyFunc 同模式；默认 nil（未赋值前/测试中不触发）。
var fireChain func(b *Button, launchMain func() error)

// launchWithExtra 同 launchWithVerb，可再附加拖入的文件路径作为命令行参数
// （行为与资源管理器把文件拖放到目标程序上一致，多文件依次传入）。
// 工作目录（Directory）始终保留——以管理员身份运行时也要在正确的目录里启动，
// 否则部分程序会因找不到相对资源而启动失败。
//
// 带连锁配置的按钮走 fireChain 时间线调度：主按钮在 0 时刻、各目标按各自
// 延时（可为负，负值先于主按钮——官方帮助 dlgItemProp 页明文）。拖放启动
// 不触发连锁（实测 CLaunch 行为一致）。
func launchWithExtra(b *Button, forceVerb string, dropFiles []string) error {
	if dropFiles == nil && fireChain != nil && len(b.Chain) > 0 {
		fireChain(b, func() error { return launchWithExtraNoChain(b, forceVerb, dropFiles) })
		return nil
	}
	return launchWithExtraNoChain(b, forceVerb, dropFiles)
}

// launchWithExtraNoChain 是 launchWithExtra 的本体，不触发连锁——连锁目标
// 一律走这里直启（官方帮助：同時起動されたアイテムからの連鎖起動はできない，
// 防止无限连锁）。
func launchWithExtraNoChain(b *Button, forceVerb string, dropFiles []string) error {
	// 特殊文件夹（控制面板 / 此电脑 / 现代应用等）：File 不是文件路径，
	// 走 launchSpecial 按 shell 项方式启动（PIDL 或 shell:AppsFolder\）。
	if b.IsSpecialFolder && b.SpecialKind != specialNone {
		return launchSpecial(b)
	}

	file := b.ResolvedFile
	params := expandClipboardParamFor(b.Parameter, file) // <clipboard> 剪贴板替换（见 launch.go）
	for _, f := range dropFiles {
		params = appendArg(params, f)
	}
	dir := b.ResolvedDir

	if file == "" {
		if params == "" {
			return nil
		}
		file = params
		params = ""
	}

	verb := "open"
	if forceVerb != "" {
		verb = forceVerb
	} else if b.IsStandardUser {
		// CLaunch2：以标准用户身份运行——程序本体是管理员时，连带启动的
		// 程序也降权到标准用户（见 privilege.go），参数与工作目录照常保留。
		return launchStandardUser(file, params, dir)
	} else if b.IsAdmin {
		verb = "runas"
	}

	return shellLaunch(verb, file, params, dir)
}

// openParentFolder 打开按钮目标的父文件夹，并在其中选中该目标
// （文件或文件夹皆可）。所谓「打开父文件夹」= 打开目标所在目录 + 高亮选中目标：
//   - 文件按钮（如 C:\foo\bar.exe）：打开 C:\foo 并选中 bar.exe；
//   - 文件夹按钮（如 C:\foo\bar）：打开 C:\foo 并选中 bar。
//
// 选中走 Windows Shell 的标准 API SHOpenFolderAndSelectItems（不硬编码
// explorer.exe 路径，走系统 Shell 的文件夹视图：默认 Explorer；若用户把
// 第三方文件管理器设为系统默认并接管文件夹视图，则交由该管理器处理）。
// API 失败则回退为直接打开父目录（不选中），避免完全无响应。
func openParentFolder(b *Button) {
	// URL/协议按钮没有父文件夹可打开（File 是 https://... / myapp://... 原串）。
	if b.IsURL {
		return
	}
	// 要选中的目标对象：文件用 ResolvedFile，文件夹用 ResolvedDir。
	var sel string
	if b.ResolvedFile != "" {
		sel = b.ResolvedFile
	} else if b.ResolvedDir != "" {
		sel = b.ResolvedDir
	} else {
		return // 特殊文件夹等无路径可定位
	}
	// 去掉文件夹路径尾部的反斜杠（否则传入根目录样式 PIDL 行为异常），
	// 但保留盘符根（如 C:\）不受影响。
	if strings.HasSuffix(sel, "\\") && len(sel) > 3 {
		sel = sel[:len(sel)-1]
	}
	if openFolderAndSelect(sel) {
		return
	}
	// 回退：直接打开父目录（不选中）。
	_ = shellLaunch("open", filepath.Dir(sel), "", "")
}

// openFolderAndSelect 用 SHOpenFolderAndSelectItems 打开 path 的父目录并选中 path。
// 成功返回 true；path 无效或 API 失败返回 false（调用方回退为直接打开父目录）。
//
// 文档要求先 CoInitialize；主线程通常已由 walk 初始化，这里防御性再初始化一次
// （同套间重复初始化返回 S_FALSE，可忽略；仅当套间模式冲突才失败，罕见）。
// 用 cidl=0 + apidl=nil 的简写：pidlFolder 直接指向要选中的绝对项，函数自动
// 打开其父目录并选中该项（见 MSDN SHOpenFolderAndSelectItems 备注）。
func openFolderAndSelect(path string) bool {
	// 防御性 COM 初始化（COINIT_APARTMENTTHREADED=2），忽略返回值。
	procCoInitEx.Call(0, 2)

	pidl, err := parsePathPIDL(path)
	if err != nil || pidl == 0 {
		return false
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(pidl))

	hr, _, _ := procSHOpenFolderAndSelectItems.Call(pidl, 0, 0, 0)
	return hr == 0 // S_OK == 0
}

// parsePathPIDL 用 SHParseDisplayName 把路径字符串解析为绝对 PIDL。
// 返回的 PIDL 由调用方用 CoTaskMemFree 释放。
func parsePathPIDL(path string) (uintptr, error) {
	namePtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var pidl uintptr
	hr, _, _ := procSHParseDisplayName.Call(
		uintptr(unsafe.Pointer(namePtr)),
		0, // pbc（绑定上下文，传 NULL）
		uintptr(unsafe.Pointer(&pidl)),
		0, // sfgaoIn
		0, // psfgaoOut
	)
	if hr != 0 {
		return 0, syscall.Errno(hr)
	}
	return pidl, nil
}

// openURL 用系统默认方式打开一个链接（http/https 等），由系统挑选默认程序，
// 绝不硬编码 msedge / explorer 之类的具体程序。
// 无协议前缀的裸域名/路径（如 example.com、example.org/xxx）自动补 https://，
// 否则 ShellExecute 会把它当本地文件/路径处理而打不开。
func openURL(url string) {
	if url == "" {
		return
	}
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		url = "https://" + url
	}
	_ = shellLaunch("open", url, "", "")
}

// appendArg 把单个命令行参数追加到参数字符串末尾；参数用引号包裹，
// 防止路径含空格时被拆成多个参数（与资源管理器拖放的传参一致）。
func appendArg(s, arg string) string {
	if s != "" {
		s += " "
	}
	return s + "\"" + arg + "\""
}
