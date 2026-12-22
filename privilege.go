package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"claunch-search/libs/walk"
	"golang.org/x/sys/windows"
)

// CLaunch2「以标准用户身份运行」支持。
//
// CLaunch 的权限级别是按钮属性（Type 第 3 个字符，见 claunch.go）：
//   - '0' = 默认级别，跟随程序本身（ShellExecute open，现状行为）；
//   - '2' = 标准用户身份：即使程序本体是管理员（elevated），连带启动的
//     程序也仍以用户身份运行（本文件实现）；
//   - '4' = 管理员身份（ShellExecute runas，现状行为）。
//
// 降权机制完全复刻 CLaunch 本体的实现——通过二进制反汇编 CLaunch 的
// ClAdmin.exe（requireAdministrator 清单的管理守护进程：既负责以管理员
// 身份拉起 CLaunch.exe，也内嵌降权启动代码）还原出的调用链；CLaunch.exe
// 自身（/cladmin 模式）也内嵌等价的动态加载实现。用户实测 CLaunch 本体
// 的 CLaunch2 降权正常，验证了这套机制：
//
//	GetShellWindow → GetWindowThreadProcessId → OpenProcess
//	  → OpenProcessToken(TOKEN_DUPLICATE|TOKEN_QUERY)         // explorer 的标准用户令牌
//	  → DuplicateTokenEx(MAXIMUM_ALLOWED, ...TokenPrimary)    // 复制成主令牌
//	  → CreateEnvironmentBlock                                 // 标准用户环境块
//	  → CreateProcessWithTokenW(CREATE_UNICODE_ENVIRONMENT, env)  // 降权启动
//	  → DestroyEnvironmentBlock；失败兜底普通启动
//
// 三个关键点（也是之前几版失败的原因，均已在注释中淘汰记录）：
//  1. DuplicateTokenEx 的 desiredAccess 必须用 MAXIMUM_ALLOWED（0x02000000），
//     手动指定小权限集拿到的句柄权限不全（linked token 复制报 1346 的疑点）；
//  2. 用 CreateProcessWithTokenW 而非 CreateProcessAsUser：前者只需
//     SeImpersonatePrivilege（提权进程天然具备），后者还要求额外特权；
//  3. 传 CreateEnvironmentBlock 构建的标准用户环境块 + CREATE_UNICODE_ENVIRONMENT，
//     而不是 NULL 环境（子进程环境才是标准用户的环境）。
//
// 其它已实测淘汰的方案：CreateProcessWithTokenW + linked token（GetLinkedToken
// 句柄不可复制，267/1346）；runas /trustlevel:0x20000（CreateRestrictedToken
// 不降完整性级别，elevated 调用时目标仍是 High IL 管理员）。

const (
	// maxAllowed = MAXIMUM_ALLOWED（0x02000000）：DuplicateTokenEx 请求源令牌
	// 的全部可用权限（CLaunch 的 ClAdmin.exe 同款用法）
	maxAllowed = 0x02000000
	// createUnicodeEnvironment = CREATE_UNICODE_ENVIRONMENT（0x00000400）：
	// 环境块是 Unicode 格式（CreateEnvironmentBlock 的输出）
	createUnicodeEnvironment = 0x00000400
)

// errNoStandardToken：无法获得标准用户 token（explorer 不可用，或 explorer
// 自身以管理员运行）。调用方退回普通 open 启动（尽力而为，不打扰用户）。
var errNoStandardToken = errors.New("无法获取标准用户 token")

// runMode 是本程序的运行模式（启动时判定一次，见 initRunMode），决定右键
// 菜单/快捷键的「运行级别操作」是提权还是降权——与 CLaunch.exe 一致：
// 程序本身已是管理员时，再提权没有意义，操作自动变为「以标准用户身份运行」。
type runMode int

const (
	// runModeElevate：程序以标准用户运行 → 运行级别操作 = 以管理员身份运行（runas 提权）
	runModeElevate runMode = iota
	// runModeDelevate：程序以管理员运行、explorer 是标准用户 → 操作 = 以标准用户身份运行（降权）
	runModeDelevate
	// runModeNoDelevate：程序以管理员运行、explorer 也是管理员（系统全管理员，
	// 如 UAC 关闭）→ 无法降权：菜单项隐藏、快捷键不响应、设置条目置灰
	runModeNoDelevate
)

// currentRunMode 由 initRunMode 在启动时计算一次；未初始化的场景（如测试）
// 默认 runModeElevate，与旧行为一致。
var currentRunMode = runModeElevate

// initRunMode 计算当前运行模式：
//   - 程序不是管理员 → runModeElevate；
//   - 程序是管理员 → 看 explorer（shell）是否 elevated：否 → runModeDelevate
//     （可降权）；是或拿不到（GetShellWindow 失败等）→ runModeNoDelevate。
// 在 runGUI 启动时调用一次。
func initRunMode() {
	if !isProcessElevated() {
		currentRunMode = runModeElevate
		return
	}
	if shellDelevatable() {
		currentRunMode = runModeDelevate
	} else {
		currentRunMode = runModeNoDelevate
	}
}

// shellDelevatable 判断能否从 explorer 拿到标准用户令牌（降权的前提）：
// explorer 窗口存在、其进程令牌不是 elevated。与 runAsStandardUserToken
// 的定位逻辑一致。
func shellDelevatable() bool {
	shell := windows.GetShellWindow()
	if shell == 0 {
		return false
	}
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(shell, &pid); err != nil || pid == 0 {
		return false
	}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(proc)
	var tok windows.Token
	if err := windows.OpenProcessToken(proc, windows.TOKEN_QUERY, &tok); err != nil {
		return false
	}
	defer tok.Close()
	return !tok.IsElevated()
}

// runLevelActionName 返回「运行级别操作」的显示名：程序是管理员时 = 以标准
// 用户身份运行（降权），否则 = 以管理员身份运行（提权）。菜单与设置共用。
func runLevelActionName() string {
	if currentRunMode == runModeDelevate {
		return "以标准用户身份运行"
	}
	return "以管理员身份运行"
}

// runLevelEnabled 报告运行级别操作当前是否可用：模式 2（系统全管理员、
// 无法降权）时菜单隐藏、快捷键不响应、设置条目置灰。
func runLevelEnabled() bool { return currentRunMode != runModeNoDelevate }

// hasRunLevelOps 报告按钮是否适用运行级别操作（提权/降权）：
// 特殊文件夹（PIDL/AppID/CSIDL，启动走 launchSpecial 的 shell 项）与
// URL/协议按钮没有可执行体，不存在「管理员/标准用户身份运行」的概念，
// 右键菜单不显示运行级别项、运行级别快捷键也不响应，避免误导。
func hasRunLevelOps(b *Button) bool {
	if b.IsSpecialFolder && b.SpecialKind != specialNone {
		return false
	}
	if b.IsURL {
		return false
	}
	return true
}

// advapi32.CreateProcessWithTokenW / userenv.CreateEnvironmentBlock：
// x/sys 未封装，手动声明（与项目现有 NewLazySystemDLL + NewProc 风格一致）。
var (
	advapi32Mod                = windows.NewLazySystemDLL("advapi32")
	procCreateProcessWithToken = advapi32Mod.NewProc("CreateProcessWithTokenW")
	userenvMod                 = windows.NewLazySystemDLL("userenv")
	procCreateEnvironmentBlock = userenvMod.NewProc("CreateEnvironmentBlock")
	procDestroyEnvironmentBlk  = userenvMod.NewProc("DestroyEnvironmentBlock")
)

// isProcessElevated 判断当前进程是否以管理员（UAC 提权）身份运行。
// 拿不到自身 token 时按未提权处理（false 只会让降权路径退回普通启动）。
func isProcessElevated() bool {
	t, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer t.Close()
	return t.IsElevated()
}

// launchStandardUser 以「标准用户身份」启动目标（CLaunch2 级别）。
// 程序本身是标准用户时无需降权，普通 open 启动即可（子进程天然是用户身份）。
func launchStandardUser(file, params, dir string) error {
	if !isProcessElevated() {
		return shellLaunch("open", file, params, dir)
	}

	app, cmdline, ok := stdUserCommand(file, params)
	if !ok {
		// 非可执行目标（lnk/url/文档等）没有可执行体可挂降权 token，退回普通启动。
		return shellLaunch("open", file, params, dir)
	}
	err := runAsStandardUserToken(app, cmdline, dir)
	if err == nil {
		return nil
	}
	if errors.Is(err, errNoStandardToken) {
		// explorer 拿不到标准用户 token：无法降权，退回普通启动（尽力而为）。
		return shellLaunch("open", file, params, dir)
	}
	// CreateProcessWithTokenW 失败没有系统自带弹窗，这里补一个，否则用户只会看到「没反应」。
	_ = walk.MsgBox(nil, "启动失败",
		fmt.Sprintf("以标准用户身份启动失败：\n%s\n\n%v", file, err), walk.MsgBoxIconError)
	return err
}

// stdUserCommand 构造降权启动用的 (lpApplicationName, lpCommandLine)：
//   - .exe：直接启动；
//   - .bat/.cmd：CreateProcess 不能直接执行批处理，经 %ComSpec%（cmd.exe）
//     /c 执行（cmd 的引号规则：整个命令一对引号，内部路径再一对）；
//   - 其它扩展名：返回 ok=false，调用方退回普通 open。
//
// 路径一律用引号包裹（防空格拆参），参数串由调用方按 appendArg 的引号规则拼好。
// 返回前展开环境变量（%VAR%），与 ShellExecute 的行为保持一致
// （CreateProcess 本身不展开，按钮参数里常见 %ComSpec% 之类）。
// 注意必须用 expandEnvVars（%VAR% 语法）：os.ExpandEnv 只认 $VAR，不会展开
// %VAR%，还会把参数里字面的 $xxx 误替换。
func stdUserCommand(file, params string) (app, cmdline string, ok bool) {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".exe":
		return file, expandEnvVars(quoteCmd(file, params)), true
	case ".bat", ".cmd":
		comspec := os.Getenv("ComSpec")
		if comspec == "" {
			comspec = `C:\Windows\System32\cmd.exe`
		}
		// cmd /c 的标准双引号写法：/c ""C:\path\a.bat" args"
		return comspec, expandEnvVars(quoteCmd(comspec, `/c "`+quoteCmd(file, params)+`"`)), true
	}
	return "", "", false
}

// quoteCmd 生成 CreateProcess 命令行：文件路径用引号包裹（防空格拆参），
// 后接可选参数（参数串由调用方按 appendArg 的引号规则拼好）。
func quoteCmd(file, params string) string {
	s := `"` + file + `"`
	if params != "" {
		s += " " + params
	}
	return s
}

// runAsStandardUserToken 降权启动目标（复刻 CLaunch 的 ClAdmin.exe 流程）：
//  1. 定位 explorer：GetShellWindow（任务栏窗口）→ GetWindowThreadProcessId；
//  2. OpenProcess + OpenProcessToken 拿它的进程令牌（explorer 通常以标准用户
//     运行，其令牌即登录用户的标准用户令牌）；
//  3. explorer 自身若是管理员（用户手动以管理员运行 explorer，罕见），
//     复制它等于提权而非降权，返回 errNoStandardToken 交由调用方兜底；
//  4. DuplicateTokenEx 用 MAXIMUM_ALLOWED 复制成 primary token
//     （与 CLaunch 同款，保证句柄权限完整）；
//  5. CreateEnvironmentBlock 构建标准用户环境块（失败则退回继承调用者环境）；
//  6. CreateProcessWithTokenW 启动（失败最多重试 5 次 × 200ms，
//     CLaunch 是 300 秒超时循环，这里适度简化）。
func runAsStandardUserToken(app, cmdline, dir string) error {
	// 1-2. 定位 explorer 并打开其令牌
	shell := windows.GetShellWindow()
	if shell == 0 {
		return errNoStandardToken
	}
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(shell, &pid); err != nil || pid == 0 {
		return errNoStandardToken
	}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return errNoStandardToken
	}
	defer windows.CloseHandle(proc)

	var tok windows.Token
	if err := windows.OpenProcessToken(proc, windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &tok); err != nil {
		return errNoStandardToken
	}
	defer tok.Close()

	// 3. explorer 自己若是管理员，降权无意义，放弃并交由调用方兜底
	if tok.IsElevated() {
		return errNoStandardToken
	}

	// 4. MAXIMUM_ALLOWED 复制成 primary token（CLaunch 同款）
	var dup windows.Token
	if err := windows.DuplicateTokenEx(tok, maxAllowed,
		nil, windows.SecurityImpersonation, windows.TokenPrimary, &dup); err != nil {
		return fmt.Errorf("复制 explorer token 失败: %v", err)
	}
	defer dup.Close()

	// 5. 标准用户环境块；获取失败则退化为继承调用者环境（0 = NULL）
	var env uintptr
	if r, _, _ := procCreateEnvironmentBlock.Call(uintptr(unsafe.Pointer(&env)), uintptr(dup), 0); r == 0 {
		env = 0
	}
	if env != 0 {
		defer procDestroyEnvironmentBlk.Call(env)
	}

	// 6. CreateProcessWithTokenW，失败轻量重试
	var lastErr error
	for i := 0; i < 5; i++ {
		if err := createProcessWithToken(dup, app, cmdline, dir, env); err == nil {
			return nil
		} else {
			lastErr = err
			time.Sleep(200 * time.Millisecond)
		}
	}
	return fmt.Errorf("CreateProcessWithTokenW 失败: %v", lastErr)
}

// createProcessWithToken 用指定令牌启动进程，不等待退出（与 ShellExecute
// 的 fire-and-forget 行为一致）。lpCommandLine 用可写缓冲（CreateProcessW
// 文档要求该参数可修改）；lpEnvironment 是 CreateEnvironmentBlock 的
// Unicode 环境块（配合 CREATE_UNICODE_ENVIRONMENT），为 0 时继承调用者环境。
func createProcessWithToken(token windows.Token, app, cmdline, dir string, env uintptr) error {
	appPtr, err := syscall.UTF16PtrFromString(app)
	if err != nil {
		return err
	}
	cl, err := syscall.UTF16FromString(cmdline) // 可写 []uint16
	if err != nil {
		return err
	}
	var dirPtr *uint16
	if dir != "" {
		dirPtr, err = syscall.UTF16PtrFromString(dir)
		if err != nil {
			return err
		}
	}
	si := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{}))}
	var pi windows.ProcessInformation
	r, _, e := procCreateProcessWithToken.Call(
		uintptr(token),
		0, // dwLogonFlags：0，无需加载用户配置文件
		uintptr(unsafe.Pointer(appPtr)),
		uintptr(unsafe.Pointer(&cl[0])),
		createUnicodeEnvironment, // dwCreationFlags
		env,                      // lpEnvironment（0 = 继承调用者环境）
		uintptr(unsafe.Pointer(dirPtr)),
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	if r == 0 {
		// Call 的第三返回值是 syscall.Errno；为 0 时兜底 EINVAL（与 x/sys 的
		// errnoErr 行为一致），避免返回值为零的错误让调用方误判。
		if errno, ok := e.(syscall.Errno); ok && errno != 0 {
			return errno
		}
		return syscall.EINVAL
	}
	_ = windows.CloseHandle(pi.Process)
	_ = windows.CloseHandle(pi.Thread)
	return nil
}
