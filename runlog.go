package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// runLogKey 用 CLaunch.ini 的「原始字段」作启动计数键，而非运行时解析出的绝对路径，
// 这样同一程序在 CLaunch 被搬到别的盘/目录、或跨设备同步后，计数键保持一致
// （完全跟随 CLaunch.ini，而非跟随 exe 所在位置）：
//   - 普通/URL/特殊文件夹(6/7)：用原始 File（不解析绝对路径）+ 参数；
//     特殊文件夹的 File 即 PIDL 十六进制 / AppUserModelID，天然唯一，
//     自动解决「特殊程序不记录」的问题（原先 ResolvedFile 留空会让它们塌进同一个键）。
//   - CSIDL 等特殊类 File 为空：退回用 Type（含 CSIDL 值）作稳定标识，
//     也保证彼此独立计数。
func runLogKey(b *Button) string {
	if b.File != "" || b.Parameter != "" {
		return b.File + "\t" + b.Parameter
	}
	return "type:" + b.Type
}

// loadRunLog 读取本地启动计数文件；返回 计数映射 与 可能的解析错误。
// 行格式（计数前置、tab 分隔）：`次数\tFile\t参数`
//
//	C:\Program Files\MyApp\myapp.exe	--shortcut=1
//
// 计数在行首、用首个 tab 切分，彻底避免「--shortcut=1=3」这类计数粘在参数上的歧义；
// 因不再依赖 "=" 切分，路径里含 "=" 也不会解析错乱。
//
// 错误处理（健壮性，不静默吞掉）：
//   - 文件不存在（首次运行）返回空映射且 err=nil，属正常情况；
//   - 其它读取错误（权限等）返回 err；
//   - 任一非空行不符合 `数字\tkey` 格式即返回 err（例如手动改坏、或旧的 key=count 格式），
//     让错误暴露出来而不是默默忽略。空行（含仅空白行，如文件末尾换行）跳过不报错。
func loadRunLog(path string) (map[string]int, error) {
	m := map[string]int{}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return m, nil // 首次运行，没有计数文件，正常
		}
		return nil, fmt.Errorf("读取 RunLog.ini 失败: %w", err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		raw := strings.TrimRight(line, "\r")
		if strings.TrimSpace(raw) == "" {
			continue // 空行跳过
		}
		tab := strings.Index(raw, "\t")
		if tab <= 0 {
			return nil, fmt.Errorf("RunLog.ini 第 %d 行格式错误（缺少计数前置 tab）：%q", i+1, raw)
		}
		n, err := strconv.Atoi(strings.TrimSpace(raw[:tab]))
		if err != nil {
			return nil, fmt.Errorf("RunLog.ini 第 %d 行计数不是数字：%q", i+1, raw)
		}
		m[raw[tab+1:]] = n
	}
	return m, nil
}

// incrementRunLog 给某按钮的启动计数 +1 并写回。返回可能的错误。
// 落盘格式为 `次数\tkey`（`key` 由 runLogKey 给出，即 `File\t参数`）。
// 注意：若读取 RunLog.ini 出错（损坏/手动改坏），直接返回错误且不改写文件，
// 以免把原有计数覆盖清空。
// 成功时同步更新内存：runLogCounts 映射与 b.Count——状态栏 / 悬停气泡
// （本地按钮走 b.Count，ev 结果与死链弹窗走 runLogCounts 现查）立即显示
// 新次数，不必等 CLaunch.ini 热重载或程序重启。调用方全在 UI 线程
// （单击/热键/右键菜单/死链弹窗启动），与 runLogCounts 的读写同线程，无并发。
func incrementRunLog(path string, b *Button) error {
	m, err := loadRunLog(path)
	if err != nil {
		return err
	}
	k := runLogKey(b)
	m[k]++
	if runLogCounts != nil {
		runLogCounts[k] = m[k]
	}
	b.Count = m[k]
	var sb strings.Builder
	for kk, vv := range m {
		sb.WriteString(strconv.Itoa(vv))
		sb.WriteString("\t")
		sb.WriteString(kk)
		sb.WriteString("\n")
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0644); err != nil {
		return fmt.Errorf("写入 RunLog.ini 失败: %w", err)
	}
	return nil
}
