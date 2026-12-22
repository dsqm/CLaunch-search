package main

import (
	"syscall"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
)



// ---------------------------------------------------------------------------
// 窗口内热键分发：主窗口 / 搜索框 / 列表的窗口过程在按键消息里匹配配置的
// 快捷键（见 hotkey.go 的 matchHotkeyID）。按键消息只发给焦点控件，因此
// 仅当本程序窗口激活时才可能命中，后台不占用其它程序的快捷键。
// 热键分发逻辑由 runGUI 里的闭包（hotkeyDispatch）实现。
// ---------------------------------------------------------------------------

// menuItem 是右键菜单的动态项（TrackPopupMenu 与 walk ContextMenu 共用
// 同一组构建代码，见 topmostSettingsItems / onContext / walkMenuFromItems）。
// checked 表示勾选状态（如「仅Everything」处于仅Everything时打勾）。
type menuItem struct {
	id      uint16
	text    string
	enabled bool
	checked bool
	sep     bool
}

// 置顶 / 仅Everything / 设置... 菜单项 id：空白处右键菜单（TrackPopupMenu）
// 与主窗口/状态栏的 walk 右键菜单共用，点击分发走同一套 case。1004/1100/1101
// 避开 1009+i 的复制链接区间，取值也与 SC_*（0xF000-0xF0FF）系统命令区间无冲突。
const (
	menuTopmostID  = 1100
	menuSettingsID = 1004
	// 仅Everything菜单项：空白处右键 / 主窗口 / 状态栏右键共用
	// （见 topmostSettingsItems）。1101 紧邻 menuTopmostID，同样避开复制链接区间。
	menuEvModeID = 1101
)

// topmostChecked 返回窗口当前是否置顶（「置顶」菜单项的勾选状态）。
// 置顶项采用复选框形式（用户选定）：文案固定为「置顶」，勾选状态随窗口
// 置顶与否变化，不再用「置顶/取消置顶」切换文案。
func topmostChecked() bool {
	return topmostMW != nil && isWindowTopmost(topmostMW.Handle())
}

// topmostSettingsItems 生成「置顶、（仅Everything、）分隔线、设置...」
// 菜单项列表。空白处右键菜单（onContext 空白分支）与主窗口/状态栏右键菜单
// （walkMenuFromItems）都调用它——各处内容永远一致，改动只在此一处。
// 仅Everything菜单项仅在「启用 Everything 功能」总开关开启时显示（用户选定）；
// 两个勾选项的 checked 反映当前状态（置顶 / 仅Everything）。
func topmostSettingsItems() []menuItem {
	// 置顶始终为第一项（用户选定）；仅Everything 项（若启用）跟在其后。
	items := []menuItem{
		{id: menuTopmostID, text: "置顶", enabled: true, checked: topmostChecked()},
	}
	// 总开关关闭时不显示该项：空白处 TrackPopupMenu 每次弹出动态构建；
	// 主窗口/状态栏的 walk 菜单由 applyCtxMenus 在设置变化后重建（见 runGUI）。
	// 「仅Everything」开关关闭同样不显示（菜单隐藏与快捷键失效，见 toggleEvForceMode）。
	if activeCfg != nil && activeCfg.EvEnabled && activeCfg.EvForceModeEnabled {
		items = append(items,
			menuItem{sep: true},
			menuItem{id: menuEvModeID, text: "仅Everything", enabled: true, checked: evForceMode},
		)
	}
	items = append(items,
		menuItem{sep: true},
		menuItem{id: menuSettingsID, text: "设置...", enabled: true},
	)
	return items
}

// ctxTopAction 是主窗口/状态栏右键菜单（walk ContextMenu）的「置顶」项，
// toggleTopmost 后同步勾选状态（复选框形式，见 topmostChecked）。
var ctxTopAction *walk.Action

// ctxEvModeAction 是 walk 右键菜单的「仅Everything」项：进入/退出
// 仅Everything后同步勾选状态（见 setEvForceMode）。菜单重建（applyCtxMenus）
// 时会被新菜单的 action 覆盖，旧 action 随旧菜单一并释放。
var ctxEvModeAction *walk.Action

// evForceMode 标记当前是否处于「仅Everything」（见 runGUI 的
// setEvForceMode）：进入后只显示 Everything 搜索结果、隐藏 CLaunch 按钮，
// 标题栏显示 <仅Everything>。仅主线程读写；不随配置保存（会话内有效）。
var evForceMode bool

// walkMenuFromItems 把 menuItem 列表构建成 walk 菜单（walk ContextMenu 用）。
// 与原生 TrackPopupMenu 菜单（onContext）共用同一份 topmostSettingsItems
// 定义，避免两处内容漂移。onID 为菜单项点击回调（id 即 menuItem.id）。
func walkMenuFromItems(items []menuItem, onID func(id uint16)) *walk.Menu {
	m, err := walk.NewMenu()
	if err != nil {
		return nil
	}
	for _, it := range items {
		if it.sep {
			m.Actions().Add(walk.NewSeparatorAction())
			continue
		}
		act := walk.NewAction()
		act.SetText(it.text)
		act.SetEnabled(it.enabled)
		act.SetChecked(it.checked)
		if it.id == menuTopmostID {
			// 勾选项：Checkable 让系统绘制勾选标记（点击时 walk 自动翻转
			// checked，与 toggleTopmost 的手动同步结果一致）。
			act.SetCheckable(true)
			ctxTopAction = act // 供 toggleTopmost 同步勾选状态
		}
		if it.id == menuEvModeID {
			// 同置顶项：Checkable 绘制勾选标记，点击时自动翻转 checked。
			act.SetCheckable(true)
			ctxEvModeAction = act // 供 setEvForceMode 同步勾选状态
		}
		id := it.id
		act.Triggered().Attach(func() { onID(id) })
		m.Actions().Add(act)
	}
	return m
}

var (
	mwWndProcCb    = syscall.NewCallback(mwWndProc)
	mwWndProcs     = map[win.HWND]uintptr{}
	topmostMW      *walk.MainWindow    // 双击标题栏切换置顶 + 「置顶」菜单勾选状态用（mwWndProc/menu.go 无 mw 引用）
	hotkeyDispatch func(id int)        // runGUI 中赋值：按热键 id 执行对应操作
	hotkeyMatch    func(vk uint16) int // runGUI 中赋值：按键 -> 匹配的热键 id（0=不匹配）

	// launchOwnerHwnd 是 ShellExecute 错误弹窗的所有者窗口（主窗口句柄），
	// runGUI 里赋值（见 launch.go 的 shellLaunch）。ShellExecute 的 hwnd 参数
	// 就是"用于显示 UI 或错误消息的父窗口"：传主窗口后，系统自带的
	// 「Windows 找不到文件 '...'」弹窗以主窗口为所有者，主窗口置顶时也能
	// 盖在上面（hwnd=0 的无主弹窗会被置顶窗口挡在后面看不见）。
	launchOwnerHwnd win.HWND

	// hoverRef 指向当前悬停气泡实例（runGUI 里赋值），供 mwWndProc 在失去
	// 焦点时立即收起气泡——事件驱动，不依赖 Poll 轮询（主线程阻塞在
	// ShellExecuteEx 里等系统报错弹窗时，轮询跑不了，置顶气泡会把弹窗盖住）。
	hoverRef *hoverTip
)

// keyMsgHotkey 处理一条按键消息：命中窗口内热键则分发并返回 true（已消费）。
// lp 高位的重复标志（长按自动重复）置位时不重复触发。
func keyMsgHotkey(msg uint32, wp, lp uintptr) bool {
	if (msg != win.WM_KEYDOWN && msg != win.WM_SYSKEYDOWN) || hotkeyMatch == nil || hotkeyDispatch == nil {
		return false
	}
	if lp&(1<<30) != 0 {
		return false // 长按重复，跳过
	}
	if id := hotkeyMatch(uint16(wp)); id != 0 {
		hotkeyDispatch(id)
		return true
	}
	return false
}


