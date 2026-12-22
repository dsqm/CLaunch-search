package main

import (
	"fmt"
	"strings"
	"time"
)

// buildEvTipText 生成 ev 结果 / 死链弹窗共用的悬停文本（用户选定新格式）：
//
//	名称：<文件名>
//	大小：<自动可读>                ← EvTipShowSize 开关控制，默认隐藏
//	修改时间：<2006-01-02 15:04>    ← EvTipShowModified 开关控制，默认显示
//	创建时间：<...>                 ← EvTipShowCreated 开关控制，默认隐藏
//	启动次数：<N>                   ← 受现有「显示启动次数」开关控制
//	目标：<lnk 指向路径，否则完整路径>
//
// 大小为零（目录/未知）显示「未知」；时间为零值（请求/解析失败）时显示
// 「未知」；target 为空时整行省略（理论上不会发生：目标行至少是路径本身）。
func buildEvTipText(name string, size uint64, mod, created time.Time, count int, target string) string {
	lines := []string{"名称：" + name}
	// 大小行放在时间行上方（用户选定）；默认关闭，受「悬停提示显示大小」
	// 开关控制。目录/未知大小（0）显示「未知」。
	if activeCfg.evTipShowSize() {
		lines = append(lines, "大小："+formatEvSize(size))
	}
	if activeCfg.evTipShowModified() {
		lines = append(lines, "修改时间："+formatEvTime(mod))
	}
	if activeCfg.evTipShowCreated() {
		lines = append(lines, "创建时间："+formatEvTime(created))
	}
	if activeCfg.showLaunchCount() {
		lines = append(lines, fmt.Sprintf("启动次数：%d", count))
	}
	if target != "" {
		lines = append(lines, "目标："+target)
	}
	return strings.Join(lines, "\n")
}

// formatEvTime 把时间格式化为「2006-01-02 15:04」；零值（未取到）显示「未知」。
func formatEvTime(t time.Time) string {
	if t.IsZero() {
		return "未知"
	}
	return t.Format("2006-01-02 15:04")
}

// formatEvSize 把字节数自动格式化为可读大小（KB/MB/GB/TB/PB…，1024 进制）。
// 0（目录或未取到）显示「未知」，与时间行「未知」语义一致。
func formatEvSize(size uint64) string {
	if size == 0 {
		return "未知"
	}
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div := uint64(unit)
	idx := 0
	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		idx++
		if idx >= len(sizeUnits) {
			break
		}
	}
	// 整数结果去掉小数部分（204.00 KB -> 204 KB）；非整数保留两位小数
	// （1.50 MB 保持原样，不裁 0）。
	if size%div == 0 {
		return fmt.Sprintf("%d %s", size/div, sizeUnits[idx])
	}
	return fmt.Sprintf("%.2f %s", float64(size)/float64(div), sizeUnits[idx])
}

// sizeUnits 是 formatEvSize 的容量单位后缀（顺序对应 1024^1…）。
var sizeUnits = []string{"KB", "MB", "GB", "TB", "PB", "EB"}

// evTipTarget 返回 ev 结果的「目标」显示：lnk 指向路径（解析到时）否则路径本身。
func evTipTarget(path, lnkTarget string) string {
	if lnkTarget != "" {
		return lnkTarget
	}
	return path
}

// tipTextFor 生成悬停气泡里的多行文本（与 CLsearch 的悬停内容一致，并额外补上目标路径）。
func tipTextFor(b *Button) string {
	// ev 结果（Everything 候补 / 仅Everything 模式）：走专用新格式，
	// 名称/修改时间/创建时间/启动次数/目标（见 buildEvTipText）。
	if b.Ev {
		count := 0
		if runLogCounts != nil {
			count = runLogCounts[runLogKey(b)]
		}
		return buildEvTipText(b.Name, b.EvSize, b.EvModTime, b.EvCreatedTime, count, evTipTarget(b.ResolvedFile, b.EvTarget))
	}
	tip := b.Tip
	if tip == "" {
		tip = "(无)"
	}
	pos := joinedPositions(b)
	lines := []string{
		b.Name,
		"提示信息：" + tip,
		"位置：" + pos,
	}
	// 「显示启动次数」开关关闭时不输出这一行（悬停气泡不再显示次数）。
	if activeCfg.showLaunchCount() {
		lines = append(lines, fmt.Sprintf("启动次数：%d", b.Count))
	}
	if b.ResolvedFile != "" {
		lines = append(lines, "目标："+b.ResolvedFile)
	}
	// 连锁启动（CLaunch「同時起動アイテム」）：列出各目标与其启动延时。
	if s := chainLaunchDesc(b); s != "" {
		lines = append(lines, s)
	}
	// 死链按钮：气泡里加一行警告，与结果列表的整行置灰呼应（检测见 deadlink.go）。
	if b.Dead {
		lines = append(lines, "⚠ 目标已丢失，可能无法启动")
	}
	if b.IsSpecialFolder {
		// 特殊文件夹没有真实文件路径可显示，只提示它是系统项、直接启动。
		lines = append(lines, "（系统特殊项，直接启动）")
	}
	if b.Parameter != "" {
		lines = append(lines, "参数："+b.Parameter)
	}
	if b.ResolvedDir != "" {
		lines = append(lines, "工作目录："+b.ResolvedDir)
	}
	if b.IsAdmin {
		lines = append(lines, "（以管理员身份运行）")
	}
	if b.IsStandardUser {
		lines = append(lines, "（以标准用户身份运行）")
	}
	return strings.Join(lines, "\n")
}

// statusTextFor 生成底部状态栏里的单行摘要（悬停气泡万一被系统策略挡住，这里也能看到信息）。
func statusTextFor(b *Button) string {
	parts := []string{}
	// ev 结果（Everything 候补 / 仅Everything 模式）：启动次数不走 b.Count
	// （恒 0——EV 不在 CLaunch 按钮列表、不走启动时的 Count 回填），从
	// runLogCounts 按 runLogKey 现查（与悬停气泡 tipTextFor 的 ev 分支同一
	// 来源）；目标与气泡一致（evTipTarget：lnk 解析到时显示指向路径）。
	// 位置段照常走 joinedPositions——EV 按钮的 Position 是 "Everything"，
	// 状态栏据此标注结果来源。
	if b.Ev {
		if p := joinedPositions(b); p != "(未知)" {
			parts = append(parts, p)
		}
		if activeCfg.showLaunchCount() {
			count := 0
			if runLogCounts != nil {
				count = runLogCounts[runLogKey(b)]
			}
			parts = append(parts, fmt.Sprintf("启动 %d 次", count))
		}
		parts = append(parts, evTipTarget(b.ResolvedFile, b.EvTarget))
		return strings.Join(parts, "  ·  ")
	}
	if p := joinedPositions(b); p != "(未知)" {
		parts = append(parts, p)
	}
	// 「显示启动次数」开关关闭时不输出这一段（状态栏不再显示次数）。
	if activeCfg.showLaunchCount() {
		parts = append(parts, fmt.Sprintf("启动 %d 次", b.Count))
	}
	// 连锁启动：紧凑标记（悬停气泡里有完整目标清单）。
	if n := chainLaunchCount(b); n > 0 {
		parts = append(parts, fmt.Sprintf("▸ 连锁×%d", n))
	}
	if b.Tip != "" {
		parts = append(parts, b.Tip)
	} else if b.ResolvedFile != "" {
		parts = append(parts, b.ResolvedFile)
	}
	return strings.Join(parts, "  ·  ")
}

// chainLaunchDesc 生成连锁启动的悬停提示行，形如
// 「连锁启动：Win→Windows PowerShell、常驻→traynard（0.9s 后）」。
// 悬空引用（CLaunch 删按钮时会清理，概率极小）省略；子菜单本体标注
// 「（子菜单）」（搜索器无子菜单概念，启动时跳过）。无有效目标返回空串。
func chainLaunchDesc(b *Button) string {
	var parts []string
	for i := range b.Chain {
		t := &b.Chain[i]
		if t.Target == nil {
			continue
		}
		name := t.Target.Name
		if t.Target.Page != "" {
			name = t.Target.Page + "→" + name
		}
		if t.Target.IsSubMenu {
			name += "（子菜单）"
		}
		if d := chainDelayText(t.DelayMS); d != "" {
			name += "（" + d + "）"
		}
		parts = append(parts, name)
	}
	if len(parts) == 0 {
		return ""
	}
	return "连锁启动：" + strings.Join(parts, "、")
}

// chainDelayText 把连锁延时（相对主按钮启动的毫秒偏移）转成人类可读文本：
// 0ms 不显示；负值按官方语义「先于主按钮」；正值一律以秒显示。
func chainDelayText(ms int) string {
	switch {
	case ms < 0:
		return fmt.Sprintf("先于主按钮 %dms", -ms)
	case ms == 0:
		return ""
	default:
		return fmt.Sprintf("%.1fs 后", float64(ms)/1000)
	}
}

// chainLaunchCount 返回按钮的有效连锁目标数（悬空引用不计；子菜单本体在
// 配置中存在、仍计入——启动时才跳过）。
func chainLaunchCount(b *Button) int {
	n := 0
	for i := range b.Chain {
		if b.Chain[i].Target != nil {
			n++
		}
	}
	return n
}

// maxStatusRunes 状态栏单行文本的字符上限。
//
// 状态栏已经设了 EllipsisEnd（超出宽度的部分本来就看不见），这里再截一刀纯属防御：
// 既省掉极端长备注在布局测量/DrawText 上的无谓开销，也确保状态栏在任何情况下都不会
// 变成「撑大主窗口」的来源。
const maxStatusRunes = 300

// matchCountText 生成候补模式的状态栏计数文本：分子只数本地匹配（CLaunch
// 按钮），EV 候补（Everything 结果）单独追加「EV N 项」——候补不在
// totalSearchable 分母内，混入分子会误导（如 3 本地 + 2 EV 显示 5/99，
// 看着像 99 里匹配了 5 个）。无候补时不追加，与原格式一致。
func matchCountText(list []*Button, total int) string {
	nEv := 0
	for _, b := range list {
		if b.Ev {
			nEv++
		}
	}
	if nEv > 0 {
		return fmt.Sprintf("%d / %d 项 EV %d 项", len(list)-nEv, total, nEv)
	}
	return fmt.Sprintf("%d / %d 项", len(list), total)
}

// clampStatusText 把状态栏文本截到 maxStatusRunes 个字符以内，超出部分用「…」代替。
func clampStatusText(s string) string {
	r := []rune(s)
	if len(r) <= maxStatusRunes {
		return s
	}
	return string(r[:maxStatusRunes]) + "…"
}

