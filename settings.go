package main

import "claunch-search/libs/walk"

// openSettingsDialog 打开设置对话框，五个页签：常规 / 快捷键 / Everything / 说明 / 关于。
// 用户点「确定」且设置有变化时修改 cfg 并返回 true；取消则返回 false。
// sizes 是两套图标的实际缓存尺寸 [菜单套, 按钮套]（设置里「图标来源」的选项文本用它标注）。
// rebuildPinyin 是「重建拼音表」按钮回调：重新编译 pinyin.txt 并重建搜索键。
//
// 实现拆分到多个文件（settings_*.go），由 settingsDialog 结构体承载所有状态：
//   - settings_dialog.go ：构造、页签、主题、懒加载、按钮、模态循环
//   - settings_general.go ：常规页（默认页，打开即构建）
//   - settings_hotkeys.go ：快捷键页（懒加载）
//   - settings_ev.go ：Everything 页（懒加载）
//   - settings_pages.go ：说明 / 关于页（懒加载）
//   - settings_writeback.go：「确定」写回逻辑（含 parseEvColor 颜色解析）
//   - settings_font.go ：系统字体对话框辅助
//
// 注意：热键是窗口内的（见 hotkey.go），对话框为模态、打开期间主窗口收不到
// 按键消息，不存在录入被热键抢先的问题；保存后 cfg 已更新，下次按键即生效。
func openSettingsDialog(owner walk.Form, cfg *Config, sizes []int, onTheme func(dark bool), rebuildPinyin func() bool) bool {
	sd, ok := newSettingsDialog(owner, cfg, sizes, onTheme, rebuildPinyin)
	if !ok {
		return false
	}
	return sd.run()
}
