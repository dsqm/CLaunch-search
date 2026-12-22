package main

// 右键菜单（自 gui.go 拆出，逻辑不变）：
//
//	onLinkAt       提示信息列蓝色链接的命中测试（Ctrl+左键 / 右键菜单复用同一套）
//	onContext      列表右键的按行动态菜单（原生 TrackPopupMenu：打开/权限运行/
//	               打开父文件夹/复制/设置...；空白处与主窗口菜单共用同一构建）
//	makeCtx        主窗口/状态栏的 walk 右键菜单（置顶、设置、仅Everything）
//	applyCtxMenus  重建并替换主窗口/状态栏菜单（配置变化后调用）
//
// 依赖说明：控件引用与配置读取（activeCfg，与 runGUI 的 cfg 恒为同一对象）
// 走包级（见 gui_state.go）；结果集与启动/设置闭包经 uiDeps 传入，由
// gui.go 的 uiDepsNow() 在每次事件时惰性构造（保证 filtered 为最新值）。

import (
	"fmt"
	"syscall"
	"unsafe"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
)

// onLinkAt Ctrl+左键：仅当点击「提示信息」列（subitem==2）上的链接文字时才打开网站，
// 返回该链接 URL（非空表示已处理，跳过启动）；点其它地方仍正常启动该行。
// 右键菜单的链接探测复用同一路径（保证行为一致）。
func (d uiDeps) onLinkAt(lv win.HWND, row, subitem int, px, py int32) string {
	if subitem != 2 { // 仅提示信息列
		return ""
	}
	if row < 0 || row >= len(d.filtered) {
		return ""
	}
	tip := d.filtered[row].Tip
	disp, links, urls := parseTip(tip)
	if len(links) == 0 {
		return ""
	}
	// 该子项的 label 矩形，用于把点击坐标换算到链接像素区间。
	var rc win.RECT
	rc.Top = 2               // 子项序号（提示信息列，0 起算 = 2）
	rc.Left = win.LVIR_LABEL // 取 label 区域矩形
	win.SendMessage(lv, win.LVM_GETSUBITEMRECT, uintptr(row), uintptr(unsafe.Pointer(&rc)))
	return tipLinkAt(lv, disp, links, rc, urls, px, py)
}

// onContext 在搜索结果行（row>=0）或空白（row<0）处弹出右键菜单。
// 用原生 TrackPopupMenu 弹出，按行号做动态菜单（walk 的 SetContextMenu 是静态的）。
// subitem 是右键命中的列（0=序号 1=名称 2=提示信息），据此追加「复制」类菜单项；
// 若右键直接点在提示信息列的蓝色链接上，则菜单只保留「打开/复制」两项（针对该链接）。
func (d uiDeps) onContext(row, subitem int, lv win.HWND, pt win.POINT) {
	if hover != nil {
		hover.hide()
	}
	hmenu := win.CreatePopupMenu()
	if hmenu == 0 {
		return
	}
	defer win.DestroyMenu(hmenu)
	var items []menuItem
	// menuURLs 供「复制网站N / 复制链接」菜单项取 URL：1005/1006 取 [0]，
	// 1009+i 取 [i]（两个场景不会同时出现，见下方构造逻辑）。
	var menuURLs []string
	if row >= 0 && row < len(d.filtered) {
		b := d.filtered[row]
		// 命中提示信息列时先探测是否点在蓝色链接上（是则只给打开+复制）。
		// 复用 onLinkAt（与 Ctrl+点击同一套命中测试），保证行为一致。
		var linkURL string
		if subitem == 2 && lv != 0 {
			cp := pt // WM_CONTEXTMENU 消息自带的右键屏幕坐标（最准确）
			win.ScreenToClient(lv, &cp)
			linkURL = d.onLinkAt(lv, row, subitem, cp.X, cp.Y)
		}
		if linkURL != "" {
			// 蓝色链接上：菜单只有「打开链接」和「复制链接」（都是针对该链接）。
			items = append(items, menuItem{id: 1005, text: "打开链接", enabled: true})
			items = append(items, menuItem{id: 1006, text: "复制链接", enabled: true})
			menuURLs = []string{linkURL}
		} else {
			// 有快捷键的菜单项在右侧显示快捷键（原生 AppendMenuW 的 \t 右对齐区）。
			// 运行级别操作：程序是管理员时变「以标准用户身份运行」（降权），
			// 系统全管理员（无法降权）时不显示该项；特殊文件夹/URL 按钮没有
			// 权限运行概念，同样不显示（避免误导）。
			var adminText string
			if runLevelEnabled() && hasRunLevelOps(b) {
				adminText = runLevelActionName()
				if s := activeCfg.RunLevelHotkeys.Display(); s != "" {
					adminText += "\t" + s
				}
			}
			parentText := "打开父文件夹"
			if s := activeCfg.ParentHotkeys.Display(); s != "" {
				parentText += "\t" + s
			}
			items = append(items, menuItem{id: 1001, text: "打开", enabled: true})
			if adminText != "" {
				items = append(items, menuItem{id: 1002, text: adminText, enabled: true})
				// 「以管理员身份运行」与「打开父文件夹」之间的分隔线
				// （用户选定）：没有管理员项时（无法降权/特殊项）不加。
				items = append(items, menuItem{sep: true})
			}
			items = append(items, menuItem{id: 1003, text: parentText, enabled: true})
			// 按右键命中的列追加复制项；设置了快捷键的项在右侧显示快捷键
			// （与「打开父文件夹」同一模式）。
			copyNameText := "复制名称"
			if s := activeCfg.CopyNameHotkeys.Display(); s != "" {
				copyNameText += "\t" + s
			}
			copyTipText := "复制描述"
			if s := activeCfg.CopyTipHotkeys.Display(); s != "" {
				copyTipText += "\t" + s
			}
			switch subitem {
			case 1: // 名称列
				items = append(items, menuItem{id: 1007, text: copyNameText, enabled: true})
			case 2: // 提示信息列
				items = append(items, menuItem{id: 1008, text: copyTipText, enabled: true})
				if _, links, urls := parseTip(b.Tip); len(links) > 0 {
					// 只有一个链接时显示「复制链接」，多个才带编号（复制链接1、复制链接2……）。
					for i, u := range urls {
						label := "复制链接"
						if len(urls) > 1 {
							label = fmt.Sprintf("复制链接%d", i+1)
						}
						items = append(items, menuItem{id: uint16(1009 + i),
							text: label, enabled: true})
						menuURLs = append(menuURLs, u)
					}
				}
			}
			items = append(items, menuItem{sep: true})
			items = append(items, menuItem{id: 1004, text: "设置...", enabled: true})
		}
	} else {
		// 空白处菜单：与主窗口/状态栏右键菜单（walkMenuFromItems）共用
		// 同一份构建代码 topmostSettingsItems（置顶/取消置顶、分隔线、
		// 设置...）——改动一处即各处同步生效。
		items = append(items, topmostSettingsItems()...)
	}
	for _, it := range items {
		if it.sep {
			procAppendMenuW.Call(uintptr(hmenu), uintptr(win.MF_SEPARATOR), 0, 0)
			continue
		}
		flags := uint32(win.MF_STRING)
		if !it.enabled {
			flags |= win.MF_DISABLED | win.MF_GRAYED
		}
		if it.checked {
			flags |= win.MF_CHECKED
		}
		procAppendMenuW.Call(uintptr(hmenu), uintptr(flags), uintptr(it.id),
			uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(it.text))))
	}
	id := uint16(win.TrackPopupMenuEx(hmenu, win.TPM_RETURNCMD|win.TPM_LEFTBUTTON,
		int32(pt.X), int32(pt.Y), mw.Handle(), nil))
	switch id {
	case 1001:
		d.launchRow(row)
	case 1002:
		if row >= 0 && row < len(d.filtered) {
			b := d.filtered[row]
			d.hideHoverForLaunch()
			if currentRunMode == runModeDelevate {
				_ = launchWithStdUser(b) // 程序是管理员：强制降权启动
			} else {
				_ = launchWithVerb(b, "runas") // 程序是标准用户：强制提权，且保持工作目录
			}
			if activeCfg.recordLaunchCount() {
				if cerr := incrementRunLog(runLogPath, b); cerr != nil {
					reportRunLogError(cerr)
				}
			}
		}
	case 1003:
		if row >= 0 && row < len(d.filtered) {
			openParentFolder(d.filtered[row]) // 标准 open 动词，不硬编码 explorer
		}
	case 1004:
		d.openSettings()
	case 1100: // 空白处菜单：置顶 / 取消置顶（与双击标题栏同一操作）
		toggleTopmost(mw)
	case menuEvModeID: // 空白处菜单：进入 / 退出仅Everything
		d.toggleEvForce()
	case 1005: // 打开蓝色链接
		if len(menuURLs) > 0 {
			openURL(menuURLs[0])
		}
	case 1006: // 复制蓝色链接
		if len(menuURLs) > 0 {
			_ = walk.Clipboard().SetText(menuURLs[0])
		}
	case 1007: // 复制名称
		if row >= 0 && row < len(d.filtered) {
			_ = walk.Clipboard().SetText(d.filtered[row].Name)
		}
	case 1008: // 复制描述（即提示信息列内容）
		if row >= 0 && row < len(d.filtered) {
			_ = walk.Clipboard().SetText(d.filtered[row].Tip)
		}
	default:
		// 复制网站N：id = 1009+i，URL 在 menuURLs[i]。
		if id >= 1009 {
			if i := int(id - 1009); i < len(menuURLs) {
				_ = walk.Clipboard().SetText(menuURLs[i])
			}
		}
	}
}

// makeCtx 各控件各自持有一份菜单实例（walk 的菜单句柄不能多个控件共用同一份）。
// 右键仅提供「设置...」进入设置对话框；深色外观开关放在设置对话框内。
// 主窗口 / 状态栏右键菜单（walk ContextMenu）：「置顶/取消置顶、设置...」，
// 与空白处右键菜单（onContext 空白分支）共用 topmostSettingsItems 构建
// ——内容永远一致，改动一处即全部生效。
// walk ContextMenu 由 walk 弹出；置顶项（ctxTopAction）由 toggleTopmost
// 同步动态文案。
func (d uiDeps) makeCtx() *walk.Menu {
	return walkMenuFromItems(topmostSettingsItems(), func(id uint16) {
		switch id {
		case menuTopmostID:
			toggleTopmost(mw)
		case menuSettingsID:
			d.openSettings()
		case menuEvModeID:
			d.toggleEvForce()
		}
	})
}

// applyCtxMenus 重建并替换主窗口/状态栏的 walk 右键菜单。旧菜单先 Dispose
// （释放 HMENU 与 action）再换上新建的——菜单内容随配置变化（如 Everything
// 模式项随总开关显隐）后需要整体重建；ctxTopAction / ctxEvModeAction 在
// walkMenuFromItems 里指向新菜单的 action，供动态更新文案/勾选状态。
func (d uiDeps) applyCtxMenus() {
	if m := d.makeCtx(); m != nil {
		if old := status.ContextMenu(); old != nil {
			old.Dispose()
		}
		status.SetContextMenu(m)
	}
	if m := d.makeCtx(); m != nil {
		if old := mw.ContextMenu(); old != nil {
			old.Dispose()
		}
		mw.SetContextMenu(m)
	}
	// 列表(搜索结果)的右键菜单改为「按行号动态弹出」（见 onContext /
	// attachListClick），不再用 walk 的静态菜单，故不给 tv 设 SetContextMenu。
}
