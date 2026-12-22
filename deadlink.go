package main

import (
	"encoding/hex"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
)

// 死链检测：目标文件/应用已不存在的按钮，名称/提示信息两列文字置灰、
// 悬停气泡追加警告（见 evtip.go 的 tipTextFor），但仍可搜索、启动。
// 搜索框输入 ?* 可只看全部失效项，输入 !?* 只看全部可用项（?* 的反向），
// 两者都保持 CLaunch 原始槽位顺序（见 gui.go 的 update）。
// 检测在启动加载与 CLaunch 热重载时批量执行（checkDeadLinks），
// 运行中不实时复查——按用户选定方案，文件被删需等重载/重启才更新。

// checkDeadLinks 批量检测 buttons 的目标是否仍存在，结果写入 b.Dead（先全部清零）。
// 按按钮类型分几种情况：
//   - 普通文件按钮：ResolvedFile 用 os.Stat 判定存在性；
//   - UWP/现代应用（specialAppID / specialPIDL）：取 AppUserModelID
//     （Type 7 明文直接是 File；Type 6 的 File 是 hex blob，从里提取），
//     查 AppModel StateRepository 的包索引判定是否仍已安装；
//   - URL/协议、无 AUMID 的 PIDL（控制面板类）、CSIDL 等其它特殊项：
//     没有可检测的真实目标，跳过（不标死链）。
//
// 只做轻量只读检查（约 300 个按钮毫秒级），在加载/重载的后台路径里调用。
// 检测按 CPU 分片并行（与 buildSearchKeys 同款分片；每个按钮恰由一个
// worker 处理，Dead 写入无竞争）：本地磁盘收益有限，按钮目标在网络路径
// （NAS/网盘）上时并行 stat 提速明显。
func checkDeadLinks(buttons []*Button) {
	for _, b := range buttons {
		b.Dead = false
	}
	n := len(buttons)
	if n == 0 {
		return
	}
	workers := runtime.NumCPU()
	if workers > n {
		workers = n
	}
	if workers < 1 {
		workers = 1
	}
	var wg sync.WaitGroup
	chunk := (n + workers - 1) / workers
	for w := 0; w < workers; w++ {
		start := w * chunk
		end := start + chunk
		if start >= n {
			break
		}
		if end > n {
			end = n
		}
		wg.Add(1)
		go func(lo, hi int) {
			defer wg.Done()
			for i := lo; i < hi; i++ {
				checkDeadLink(buttons[i])
			}
		}(start, end)
	}
	wg.Wait()
}

// checkDeadLink 检测单个按钮的目标是否仍存在（规则见 checkDeadLinks）。
func checkDeadLink(b *Button) {
	switch {
	case b.IsSpecialFolder:
		// UWP 应用才有「是否仍安装」可言；取 AUMID 后查注册表。
		aumid := ""
		switch b.SpecialKind {
		case specialAppID:
			aumid = b.File // Type 7：明文 AppUserModelID
		case specialPIDL:
			aumid = extractAUMID(b.File) // Type 6：hex blob 内嵌
		}
		if aumid != "" {
			b.Dead = !appInstalled(aumid)
		}
	case b.IsURL:
		// 协议按钮（https://、myapp:// 等）没有文件可查。
	case b.ResolvedFile == "":
		// 仅参数类（%ComSpec% 命令串等）：目标可执行程序无法可靠解析。
	default:
		_, err := os.Stat(b.ResolvedFile)
		b.Dead = err != nil
	}
}

// appInstalled 判断 UWP/现代应用（按 AUMID）是否仍已安装：查
// HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\AppModel\StateRepository\
// Cache\PackageFamily\Index\PackageFamilyName\<family>
// （family = AUMID 按 '!' 切分的前半，不带版本号，应用升级不影响判定）。
// StateRepository 是 Win10 1703+ 维护的 AppX 包数据库索引。
// 索引路径本身不存在（老系统没有 StateRepository）时保守视为已安装
// （不标死链，避免误报）；family 键不存在 = 包已卸载。
func appInstalled(aumid string) bool {
	family, _, ok := strings.Cut(aumid, "!")
	if !ok || family == "" {
		return false
	}
	const indexBase = `SOFTWARE\Microsoft\Windows\CurrentVersion\AppModel\StateRepository\Cache\PackageFamily\Index\PackageFamilyName`

	// family 子键直接可打开 = 已安装。
	if keyExists(indexBase + `\` + family) {
		return true
	}
	// 索引目录本身打不开 = 检测不可用（老系统），保守不标死链。
	if !keyExists(indexBase) {
		return true
	}
	return false // 索引在、family 不在 = 已卸载
}

// keyExists 判断 HKLM 下注册表子键是否存在（只读打开）。
func keyExists(subkey string) bool {
	subPtr, err := syscall.UTF16PtrFromString(subkey)
	if err != nil {
		return false
	}
	var h windows.Handle
	if err := windows.RegOpenKeyEx(windows.HKEY_LOCAL_MACHINE, subPtr, 0, windows.KEY_READ, &h); err != nil {
		return false
	}
	_ = windows.RegCloseKey(h)
	return true
}

// extractAUMID 从 CLaunch 的 Type=6 hex blob 里提取 UWP 应用的 AppUserModelID。
// blob 是 AppsFolder 项或快捷方式的序列化数据，AUMID 以 UTF-16LE 字符串
// 内嵌其中，字符串起始字节对齐不固定（不同按钮偶/奇都有），两种对齐都扫描。
// blob 里可能还有偶发的单个 '!'、路径串等垃圾段（控制面板类快捷方式序列化），
// 只接受通过 validAUMID 格式校验的段；提取不到（无 AUMID）返回空串。
func extractAUMID(hexStr string) string {
	raw, err := hex.DecodeString(hexStr)
	if err != nil {
		return ""
	}
	for off := 0; off <= 1; off++ {
		if id := scanAUMID(raw, off); id != "" {
			return id
		}
	}
	return ""
}

// validAUMID 校验候选段是否符合 AppUserModelID 格式（family!appid）：
//   - family 与 appid 都非空（排除偶发的单个 '!' 段）；
//   - family 含 '.' 与 '_'（包家族名格式 Publisher.Name_hash，微软规定必含；
//     排除 =!perfmon 这类垃圾段）；
//   - 两侧都不含空格与路径分隔符（排除路径串）。
func validAUMID(s string) bool {
	family, appid, ok := strings.Cut(s, "!")
	if !ok || family == "" || appid == "" {
		return false
	}
	for _, part := range []string{family, appid} {
		if strings.ContainsAny(part, " \\/:\t") {
			return false
		}
	}
	return strings.Contains(family, ".") && strings.Contains(family, "_")
}

// scanAUMID 按 UTF-16LE 从 raw 的 off 字节偏移扫描可打印串段，
// 返回第一个通过 validAUMID 校验的段。
func scanAUMID(raw []byte, off int) string {
	var sb strings.Builder
	flush := func() string {
		s := sb.String()
		sb.Reset()
		if validAUMID(s) {
			return s
		}
		return ""
	}
	for i := off; i+1 < len(raw); i += 2 {
		ch := uint16(raw[i]) | uint16(raw[i+1])<<8
		if ch >= 0x20 && ch <= 0x7E { // 可打印 ASCII（AUMID 由字母/数字/._! 组成）
			sb.WriteByte(byte(ch))
		} else if sb.Len() > 0 {
			if s := flush(); s != "" {
				return s
			}
		}
	}
	if sb.Len() > 0 {
		if s := flush(); s != "" {
			return s
		}
	}
	return ""
}
