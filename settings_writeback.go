package main

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"claunch-search/libs/walk"
)

// parseEvColor 解析设置页「条目颜色」输入：仅支持一种格式——6 位十六进制
// RRGGBB（大小写均可，如 F45F01）。其它一律返回 fallback（保持原值）。
func parseEvColor(s string, fallback uint32) uint32 {
	s = strings.TrimSpace(s)
	if len(s) != 6 {
		return fallback
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return fallback
	}
	return uint32(v)
}

// applyChanges 是「确定」按钮的写回逻辑：把 sd.new* 与各控件文本写回 cfg，
// 并做快捷键重复校验。返回 true 表示校验通过、调用方应 Accept 对话框；
// 返回 false 表示校验失败（已弹窗提示）、保持对话框打开供用户修正。
//
// 注意：本方法按字段顺序逐项写回，越界输入由 cfg.normalize() 兜底修正。
// 快捷键重复检查在所有字段写回之后；若重复则 return false，但此前已写入的
// cfg 字段保持已修改状态（与原实现一致）。
func (sd *settingsDialog) applyChanges() bool {
	cfg := sd.cfg

	if sd.newIconSource != cfg.IconSource {
		cfg.IconSource = sd.newIconSource
		sd.changed = true
	}
	if sd.newName != cfg.FontName || sd.newSize != cfg.FontSize {
		cfg.FontName = sd.newName
		cfg.FontSize = sd.newSize
		cfg.normalize()
		sd.changed = true
	}
	if sd.newStatusFontSize != cfg.StatusFontSize {
		cfg.StatusFontSize = sd.newStatusFontSize
		cfg.normalize() // 越界输入（超出 7-36）会被修正回默认值
		sd.changed = true
	}
	if sd.newHoverFontSize != cfg.HoverFontSize {
		cfg.HoverFontSize = sd.newHoverFontSize
		cfg.normalize() // 越界输入（超出 7-36）会被修正回默认值
		sd.changed = true
	}
	if sd.newRowPad != cfg.RowPadding {
		cfg.RowPadding = sd.newRowPad
		cfg.normalize() // 越界输入（超出 0-40）会被修正回默认值
		sd.changed = true
	}
	if sd.newAltRows != cfg.AltRows {
		cfg.AltRows = sd.newAltRows
		sd.changed = true
	}
	if sd.newFixedNo != cfg.FixedNo {
		cfg.FixedNo = sd.newFixedNo
		sd.changed = true
	}
	if sd.newRemarkFollow != cfg.RemarkFollow {
		cfg.RemarkFollow = sd.newRemarkFollow
		sd.changed = true
	}
	if sd.newDark != cfg.DarkMode {
		cfg.DarkMode = sd.newDark
		sd.changed = true
	}
	if sd.newClear != cfg.ClearAfterLaunch {
		cfg.ClearAfterLaunch = sd.newClear
		sd.changed = true
	}
	if sd.newRemember != cfg.RememberTopmost {
		cfg.RememberTopmost = sd.newRemember
		sd.changed = true
	}
	if sd.newHistory != cfg.SearchHistoryEnabled {
		cfg.SearchHistoryEnabled = sd.newHistory
		sd.changed = true
	}
	if sd.newShowAll != cfg.ShowAllOnEmpty {
		cfg.ShowAllOnEmpty = sd.newShowAll
		sd.changed = true
	}
	if sd.newEngFuzzy != cfg.EngFuzzy {
		cfg.EngFuzzy = sd.newEngFuzzy
		sd.changed = true
	}
	if sd.newEscAction != cfg.EscAction {
		cfg.EscAction = sd.newEscAction
		sd.changed = true
	}
	// 窗口打开位置：模式下标、光标偏移与指定坐标（坐标/偏移越界由
	// windowPos 的工作区夹取兜底；模式越界由 normalize 兜底）。重启后生效。
	if sd.newWinPosMode != cfg.WinPosMode {
		cfg.WinPosMode = sd.newWinPosMode
		cfg.normalize()
		sd.changed = true
	}
	if sd.newWinPosCursorDX != cfg.WinPosCursorDX {
		cfg.WinPosCursorDX = sd.newWinPosCursorDX
		sd.changed = true
	}
	if sd.newWinPosCursorDY != cfg.WinPosCursorDY {
		cfg.WinPosCursorDY = sd.newWinPosCursorDY
		sd.changed = true
	}
	if sd.newWinPosX != cfg.WinPosX {
		cfg.WinPosX = sd.newWinPosX
		sd.changed = true
	}
	if sd.newWinPosY != cfg.WinPosY {
		cfg.WinPosY = sd.newWinPosY
		sd.changed = true
	}
	if sd.newRecord != cfg.RecordLaunchCount {
		cfg.RecordLaunchCount = sd.newRecord
		sd.changed = true
	}
	if sd.newShow != cfg.ShowLaunchCount {
		cfg.ShowLaunchCount = sd.newShow
		sd.changed = true
	}
	if sd.newSort != cfg.SortByLaunchCount {
		cfg.SortByLaunchCount = sd.newSort
		sd.changed = true
	}
	// Everything 设置。
	if sd.newEvEnabled != cfg.EvEnabled {
		cfg.EvEnabled = sd.newEvEnabled
		sd.changed = true
	}
	if sd.newEvSubEnabled != cfg.EvSubEnabled {
		cfg.EvSubEnabled = sd.newEvSubEnabled
		sd.changed = true
	}
	if sd.newEvThreshold != cfg.EvThreshold {
		cfg.EvThreshold = sd.newEvThreshold
		cfg.normalize() // 越界输入（超出 0-10）会被修正回默认值
		sd.changed = true
	}
	if sd.newEvMax != cfg.EvMax {
		cfg.EvMax = sd.newEvMax
		cfg.normalize() // 越界输入（超出 1-50）会被修正回默认值
		sd.changed = true
	}
	if sd.newEvForceMax != cfg.EvForceMax {
		cfg.EvForceMax = sd.newEvForceMax
		cfg.normalize() // 越界输入（超出 1-50）会被修正回默认值
		sd.changed = true
	}
	if sd.newEvForceModeEnabled != cfg.EvForceModeEnabled {
		cfg.EvForceModeEnabled = sd.newEvForceModeEnabled
		sd.changed = true
	}
	if sd.newEvTipMod != cfg.EvTipShowModified {
		cfg.EvTipShowModified = sd.newEvTipMod
		sd.changed = true
	}
	if sd.newEvTipCre != cfg.EvTipShowCreated {
		cfg.EvTipShowCreated = sd.newEvTipCre
		sd.changed = true
	}
	if sd.newEvTipSize != cfg.EvTipShowSize {
		cfg.EvTipShowSize = sd.newEvTipSize
		sd.changed = true
	}
	if sd.leEvColor != nil { // 懒加载：页未构建时控件为 nil，配置没动过，跳过写回
		// 条目颜色：解析输入框，非法或越界保持原值（见 parseEvColor）。
		newEvColor := parseEvColor(sd.leEvColor.Text(), cfg.EvTextColor)
		if newEvColor != cfg.EvTextColor {
			cfg.EvTextColor = newEvColor
			sd.changed = true
		}

	}
	if sd.leEvForceExts != nil { // 懒加载：页未构建时控件为 nil，配置没动过，跳过写回
		// 仅Everything扩展名：与候补同一套解析（逗号/分号分割 + 规范化）。
		newForceExts := normalizeEvExts(strings.FieldsFunc(sd.leEvForceExts.Text(), func(r rune) bool {
			return r == ',' || r == ';'
		}))
		if !reflect.DeepEqual(newForceExts, cfg.EvForceExts) {
			cfg.EvForceExts = newForceExts
			sd.changed = true
		}

	}
	// 死链自动寻找设置。
	if sd.newDeadFixEnabled != cfg.DeadFixEnabled {
		cfg.DeadFixEnabled = sd.newDeadFixEnabled
		sd.changed = true
	}
	if sd.newDeadFixMax != cfg.DeadFixMax {
		cfg.DeadFixMax = sd.newDeadFixMax
		cfg.normalize() // 越界输入（超出 1-50）会被修正回默认值
		sd.changed = true
	}
	if sd.newDeadFixParam != cfg.DeadFixParam {
		cfg.DeadFixParam = sd.newDeadFixParam
		sd.changed = true
	}
	if sd.leEvExts != nil { // 懒加载：页未构建时控件为 nil，配置没动过，跳过写回
		// 搜索扩展名：按逗号/分号分割 + 规范化（去点/小写/去空）后整体替换。
		newExts := normalizeEvExts(strings.FieldsFunc(sd.leEvExts.Text(), func(r rune) bool {
			return r == ',' || r == ';'
		}))
		if !reflect.DeepEqual(newExts, cfg.EvExts) {
			cfg.EvExts = newExts
			sd.changed = true
		}

	}
	if sd.edEvBlock != nil { // 懒加载：页未构建时控件为 nil，配置没动过，跳过写回
		// 屏蔽路径：按行拆分、去首尾空白、去空项后整体替换。
		newBlocks := make([]string, 0, 8)
		for _, line := range strings.Split(sd.edEvBlock.Text(), "\n") {
			if line = strings.TrimSpace(strings.TrimRight(line, "\r")); line != "" {
				newBlocks = append(newBlocks, line)
			}
		}
		if !reflect.DeepEqual(newBlocks, cfg.EvBlockPaths) {
			cfg.EvBlockPaths = newBlocks
			sd.changed = true
		}

	}

	// 快捷键：先查重复（含未设置的跳过），再写回 cfg。
	// 每个功能一组快捷键（HotkeySet），逐组展开比较，跨功能与同功能内都查重。
	type hkItem struct {
		label string
		h     Hotkey
	}
	var all []hkItem
	addSet := func(label string, set HotkeySet) {
		for _, h := range set.List() {
			all = append(all, hkItem{label, h})
		}
	}
	for i := 0; i < 10; i++ {
		addSet(fmt.Sprintf("序号 %d", i+1), sd.newNumHotkeys[i])
	}
	addSet("打开父文件夹", sd.newParent)
	addSet(runLevelActionName(), sd.newAdmin)
	addSet("复制名称", sd.newCopyName)
	addSet("复制描述", sd.newCopyTip)
	addSet("仅Everything", sd.newEvMode)
	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			if all[i].h.Equal(all[j].h) {
				walk.MsgBox(sd.dlg, "快捷键重复",
					fmt.Sprintf("「%s」与「%s」使用了相同的快捷键：%s",
						all[i].label, all[j].label, all[i].h.Display()),
					walk.MsgBoxIconWarning)
				return false
			}
		}
	}
	if sd.newNumHotkeys != cfg.NumHotkeys || sd.newParent != cfg.ParentHotkeys || sd.newAdmin != cfg.RunLevelHotkeys ||
		sd.newCopyName != cfg.CopyNameHotkeys || sd.newCopyTip != cfg.CopyTipHotkeys || sd.newEvMode != cfg.EvModeHotkeys {
		cfg.NumHotkeys = sd.newNumHotkeys
		cfg.ParentHotkeys = sd.newParent
		cfg.RunLevelHotkeys = sd.newAdmin
		cfg.CopyNameHotkeys = sd.newCopyName
		cfg.CopyTipHotkeys = sd.newCopyTip
		cfg.EvModeHotkeys = sd.newEvMode
		sd.changed = true
	}
	return true
}
