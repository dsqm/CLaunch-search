package main

import (
	"claunch-search/libs/walk"
	"claunch-search/libs/win"
)

// newSettingsDialog 创建设置对话框实例：建对话框与页签、初始化状态、构建
// 默认「常规」页。其余页（快捷键 / Everything / 说明 / 关于）由 setupLazyLoading
// 在首次切到对应页签时构建。
func newSettingsDialog(owner walk.Form, cfg *Config, sizes []int, onTheme func(dark bool), rebuildPinyin func() bool) (*settingsDialog, bool) {
	sd := &settingsDialog{
		owner:         owner,
		cfg:           cfg,
		sizes:         sizes,
		onTheme:       onTheme,
		rebuildPinyin: rebuildPinyin,
	}
	sd.initStateFromCfg()

	dlg, err := walk.NewDialog(owner)
	if err != nil {
		return nil, false
	}
	sd.dlg = dlg
	dlg.SetTitle("设置")
	dlg.SetSize(walk.Size{Width: 586, Height: 514})
	dlg.SetLayout(walk.NewVBoxLayout())

	// 防闪不用「常驻」WS_EX_COMPOSITED：它和项目自绘的页签条 WM_PAINT（离屏
	// bitmap）打架，常驻反而让切页闪烁更严重（v1 教训）。打开瞬间瞬时开启、
	// 首帧后关闭（见 run() 的 dlgUncompositeMsg 处理），消打开白闪且不影响
	// 切页；切页防闪从根上修——给 TabWidget 自身套主题底 + WS_CLIPCHILDREN
	// （见 applyTabsBG）。

	if !sd.setupTabs() {
		return nil, false
	}

	// 字体对象在构造时创建一次，applyLook 反复套用（懒加载页签构建后新控件
	// 用的是父容器默认字体，SetFont 同字体对象是空操作，必须 ForceApplyFont）。
	sd.dlgFont, _ = walk.NewFont(func() string {
		if sd.newName != "" {
			return sd.newName
		}
		return "Microsoft YaHei UI"
	}(), cfg.FontSize, 0)

	sd.setupLazyLoading()

	// 常规页是默认页签，打开对话框即构建；其它页懒加载。
	sd.buildGeneral()

	return sd, true
}

// initStateFromCfg 把 cfg 的当前值拷贝到 sd 的 new* 字段，供对话框控件修改后
// 在 applyChanges 中与 cfg 原值对比、有变化才写回。
func (sd *settingsDialog) initStateFromCfg() {
	cfg := sd.cfg
	// 常规页状态
	sd.newIconSource = cfg.IconSource
	sd.newDark = cfg.DarkMode
	sd.newClear = cfg.ClearAfterLaunch
	sd.newRemember = cfg.RememberTopmost
	sd.newHistory = cfg.SearchHistoryEnabled
	sd.newShowAll = cfg.ShowAllOnEmpty
	sd.newEngFuzzy = cfg.EngFuzzy
	sd.newEscAction = cfg.EscAction
	sd.newRecord = cfg.RecordLaunchCount
	sd.newShow = cfg.ShowLaunchCount
	sd.newSort = cfg.SortByLaunchCount
	sd.newName = cfg.FontName
	sd.newSize = cfg.FontSize
	sd.newStatusFontSize = cfg.StatusFontSize
	sd.newHoverFontSize = cfg.HoverFontSize
	sd.newRowPad = cfg.RowPadding
	sd.newAltRows = cfg.AltRows
	sd.newFixedNo = cfg.FixedNo
	sd.newRemarkFollow = cfg.RemarkFollow
	// 窗口打开位置（config.go 的 posXXX：newWinPosMode 是模式下标、
	// newWinPosCursorDX/DY 是「光标周围」偏移）。
	sd.newWinPosMode = cfg.WinPosMode
	sd.newWinPosCursorDX = cfg.WinPosCursorDX
	sd.newWinPosCursorDY = cfg.WinPosCursorDY
	sd.newWinPosX = cfg.WinPosX
	sd.newWinPosY = cfg.WinPosY
	// 快捷键页状态
	sd.newNumHotkeys = cfg.NumHotkeys
	sd.newParent = cfg.ParentHotkeys
	sd.newAdmin = cfg.RunLevelHotkeys
	sd.newCopyName = cfg.CopyNameHotkeys
	sd.newCopyTip = cfg.CopyTipHotkeys
	sd.newEvMode = cfg.EvModeHotkeys
	// Everything 页状态
	sd.newEvEnabled = cfg.EvEnabled
	sd.newEvSubEnabled = cfg.EvSubEnabled
	sd.newEvThreshold = cfg.EvThreshold
	sd.newEvMax = cfg.EvMax
	sd.newDeadFixEnabled = cfg.DeadFixEnabled
	sd.newDeadFixMax = cfg.DeadFixMax
	sd.newDeadFixParam = cfg.DeadFixParam
	sd.newEvForceMax = cfg.EvForceMax
	sd.newEvForceModeEnabled = cfg.EvForceModeEnabled
	sd.newEvTipMod = cfg.EvTipShowModified
	sd.newEvTipCre = cfg.EvTipShowCreated
	sd.newEvTipSize = cfg.EvTipShowSize
}

// setupTabs 创建 5 个页签：常规 / 快捷键 / Everything / 说明 / 关于。
// 常规 / 快捷键 / Everything 三页内容较多，某些 DPI 缩放下会超出对话框客户区，
// 用 ScrollView 包一层：内容超出时自动出现垂直滚动条，任何 DPI 下都能滚动到达。
// 关键点：必须把滚动容器的 min/max 高度放开（0/unbounded），否则 walk 的
// BoxLayout 会按「整段内容高度」给它分配空间，把它撑到超出父页且不出现滚动条。
func (sd *settingsDialog) setupTabs() bool {
	tab, err := walk.NewTabWidget(sd.dlg)
	if err != nil {
		return false
	}
	sd.tab = tab

	pageGeneral, _ := walk.NewTabPage()
	pageGeneral.SetTitle("常规")
	pageGeneral.SetLayout(walk.NewVBoxLayout())
	tab.Pages().Add(pageGeneral)
	sd.pageGeneral = pageGeneral

	svGeneral, _ := walk.NewScrollView(pageGeneral)
	svGeneral.SetLayout(walk.NewVBoxLayout())
	svGeneral.SetMinMaxSize(walk.Size{Width: 0, Height: 0}, walk.Size{Width: 0, Height: 0})
	sd.generalHost = walk.Container(svGeneral)
	sd.svGeneral = svGeneral

	pageHotkeys, _ := walk.NewTabPage()
	pageHotkeys.SetTitle("快捷键")
	pageHotkeys.SetLayout(walk.NewVBoxLayout())
	tab.Pages().Add(pageHotkeys)
	sd.pageHotkeys = pageHotkeys

	// 快捷键页 12 个槽位同样可能在高 DPI 下超出，用 ScrollView 包一层保证可滚动到达。
	svHotkeys, _ := walk.NewScrollView(pageHotkeys)
	svHotkeys.SetLayout(walk.NewVBoxLayout())
	svHotkeys.SetMinMaxSize(walk.Size{Width: 0, Height: 0}, walk.Size{Width: 0, Height: 0})
	sd.hotkeysHost = walk.Container(svHotkeys)
	sd.svHotkeys = svHotkeys

	// Everything 页放在「快捷键」右侧（用户选定）：通用 / 快捷键 / Everything / 说明 / 关于。
	pageEv, _ := walk.NewTabPage()
	pageEv.SetTitle("Everything")
	pageEv.SetLayout(walk.NewVBoxLayout())
	tab.Pages().Insert(2, pageEv)
	sd.pageEv = pageEv

	// 候补设置行数不多，但同样用 ScrollView 包一层，与其它页一致。
	svEv, _ := walk.NewScrollView(pageEv)
	svEv.SetLayout(walk.NewVBoxLayout())
	svEv.SetMinMaxSize(walk.Size{Width: 0, Height: 0}, walk.Size{Width: 0, Height: 0})
	sd.evHost = walk.Container(svEv)
	sd.svEv = svEv

	pageHelp, _ := walk.NewTabPage()
	pageHelp.SetTitle("说明")
	pageHelp.SetLayout(walk.NewVBoxLayout())
	tab.Pages().Add(pageHelp)
	sd.pageHelp = pageHelp

	pageAbout, _ := walk.NewTabPage()
	pageAbout.SetTitle("关于")
	pageAbout.SetLayout(walk.NewVBoxLayout())
	tab.Pages().Add(pageAbout)
	sd.pageAbout = pageAbout

	return true
}

// applyTabsBG 应用/撤销 Tab 页背景跟随深浅色。
//
// Tab 页背景跟随深浅色（TabPage 不是 Composite 类，applyDialogTheme 管不到，
// 这里自己换背景刷：深色用主题底）。
// 注意：浅色**不**设背景（保持 walk 默认 tabPageBackgroundBrush）——walk 的
// 标签条绘制里，页面背景刷 != 默认刷时会「盖住选中标签项再重画文字」，而
// 重画文字与系统绘制的文字位置不一致，切换标签瞬间文字左右位移（「跳动」）。
// 不设背景则选中项走纯系统绘制，位置统一，不再跳。
// 标签条（SysTabControl32）深色下需要完全自绘（系统画浅色白条带+黑字、
// 选中项被页面深色刷盖成黑块），在这里一起套/撤配色。
func (sd *settingsDialog) applyTabsBG(dark bool) {
	th := themeFor(dark)
	// 关键防闪：给 TabWidget 自身（tw.hWnd，页签条与页面之间的内容区）套主题底。
	// 其 WM_ERASEBKGND 原本 return 1（不画底），后果有二：
	//  ① 打开时内容区是白/未主题——这就是「打开先白闪」的根因；
	//  ② 切页时旧页 SetVisible(false)→新页 SetVisible(true) 之间内容区短暂
	//     未被任何页面覆盖，露出旧像素/未主题区——这就是切页闪的根因。
	// 套上主题刷后，这两处空白都变成主题色（页面自身底色、页签条由子控件
	// SysTabControl32 自绘覆盖，互不影响，也不会触发额外的整窗白底闪烁）。
	if th.WindowBG != 0 {
		setFormBackground(sd.tab.Handle(), th.WindowBG, true)
	}
	// 给 TabWidget 加 WS_CLIPCHILDREN：切页 tw.Invalidate() 整窗失效时，父窗口
	// 擦背景只擦未被子控件覆盖的区域，不再二次擦除子页面，避免闪烁。
	ensureClipChildren(sd.tab.Handle())

	if dark {
		nb, _ := walk.NewSolidColorBrush(th.WindowBG)
		// 先换新刷再释放旧的（与 theme.go 的 applyTheme 同一套生命周期管理）。
		old := sd.tabsBrush
		sd.tabsBrush = nb
		sd.pageGeneral.SetBackground(sd.tabsBrush)
		sd.pageHotkeys.SetBackground(sd.tabsBrush)
		sd.pageEv.SetBackground(sd.tabsBrush)
		sd.pageAbout.SetBackground(sd.tabsBrush)
		sd.pageHelp.SetBackground(sd.tabsBrush)
		if old != nil {
			old.Dispose()
		}
	} else {
		if sd.tabsBrush != nil {
			sd.tabsBrush.Dispose()
			sd.tabsBrush = nil
		}
		sd.pageGeneral.SetBackground(nil)
		sd.pageHotkeys.SetBackground(nil)
		sd.pageEv.SetBackground(nil)
		sd.pageAbout.SetBackground(nil)
		sd.pageHelp.SetBackground(nil)
	}
	if dark {
		sd.tab.SetTabTheme(&walk.TabThemeColors{
			BG:    th.WindowBG, // 条带底色（深灰）
			FG:    th.WindowFG, // 未选中项文字
			SelBG: th.SelBG,    // 选中项高亮（与主窗口列表同一蓝色）
			SelFG: th.SelFG,    // 选中项文字（白）
		})
	} else {
		sd.tab.SetTabTheme(nil) // 浅色交回系统绘制
	}
}

// applyLook 套用字体与深浅主题到整个对话框：仅打开时调用一次（常规页 +
// 确定/取消按钮行已全部构建）。懒加载页构建后改走 applyPageLook 只套新页，
// 不再整窗遍历，避免切页卡顿。
func (sd *settingsDialog) applyLook() {
	if sd.dlgFont != nil {
		sd.dlg.ForceApplyFont(sd.dlgFont)
	}
	applyDialogTheme(sd.dlg, sd.dlgLabels, sd.newDark)
	sd.applyTabsBG(sd.newDark)
	sd.applyNumberEditColors(sd.newDark)
}

// applyNumberEditColors 给所有 NumberEdit 套深色着色（文字 + 底色）。
// NumberEdit 的内部 Edit 由 NumberEdit 自身 WndProc 接管 WM_CTLCOLOREDIT
// （见 walk 的 numberedit.go），对话框级主题（Composite 的 formBGWndProc）收不到
// 该消息，需子类化 NumberEdit 显式着色，否则深色下白底黑字 / 悬停后底色变白。
func (sd *settingsDialog) applyNumberEditColors(dark bool) {
	for _, ne := range sd.dlgNumberEdits {
		if ne != nil {
			subclassNumberEditDark(ne, dark)
		}
	}
}

// setupLazyLoading 注册页签切换回调：非「常规」页首次切到对应页签时才构建
// 内容并套外观，明显加快打开速度。各页构建后仅对该页容器套外观（字体 +
// 深浅主题，见 applyPageLook），不再整窗遍历，避免切页卡顿。
func (sd *settingsDialog) setupLazyLoading() {
	sd.tab.CurrentIndexChanged().Attach(func() {
		switch sd.tab.CurrentIndex() {
		case 1: // 快捷键
			if !sd.builtHotkeys {
				// 预构建未完成就切到该页：同步建完剩余槽位并收尾
				// （buildHotkeysChunk 从 hotkeyBuildNext 继续，不重复建）。
				sd.buildHotkeysChunk(hotkeySlotCount)
				sd.finishHotkeysBuild()
			}
		case 2: // Everything
			if !sd.builtEv {
				// 预构建未完成就切到该页：同步建完剩余片并收尾
				// （buildEvChunk 从 evBuildStep 继续，不重复建）。
				for !sd.buildEvChunk() {
				}
				sd.finishEvBuild()
			}
		case 3: // 说明
			if !sd.builtHelp {
				sd.builtHelp = true
				sd.buildHelp()
				sd.applyPageLook(sd.pageHelp)
			}
		case 4: // 关于
			if !sd.builtAbout {
				sd.builtAbout = true
				sd.buildAbout()
				sd.applyPageLook(sd.pageAbout)
			}
		}
	})
}

// applyPageLook 懒加载页构建后，仅对新页容器套字体与深浅主题，避免切页卡顿。
//
// 原 applyLook 的 sd.dlg.ForceApplyFont / applyDialogTheme 会遍历对话框所有
// 页面（上百个控件）逐个发 WM_SETFONT、子类化并整窗同步重绘（RDW_UPDATENOW），
// 页面越多切页越卡。这里把字体级联、容器底色/文字色、系统深色全部限定在
// 新页子树内完成，Label/NumberEdit 着色是幂等轻量操作可全量调用，并省略
// 整窗同步重绘（新页随页签切换自然重绘），显著加快首次切到每页的速度。
func (sd *settingsDialog) applyPageLook(host walk.Container) {
	th := themeFor(sd.newDark)

	// 字体级联只走新页容器（避免对整窗所有已建页控件发 WM_SETFONT）。
	if sd.dlgFont != nil {
		host.AsWindowBase().ForceApplyFont(sd.dlgFont)
	}

	// 新页容器与子 Composite 登记主题底色/文字色（formBGWndProc 子类化）。
	if th.WindowBG != 0 {
		setFormBackground(host.Handle(), th.WindowBG, true)
		applyCompositeBackgrounds(host.Handle(), th.WindowBG, true)
	}
	if sd.newDark {
		setFormTextColor(host.Handle(), th.WindowFG)
		applyCompositeTextColors(host.Handle(), th.WindowFG, true)
	}

	// 新页控件走系统深色（LineEdit/TextEdit/下拉框的原生深色底与滚动条）。
	applyChildWindowTheme(host.Handle(), sd.newDark)

	// Label 底色/文字、NumberEdit 着色：幂等且不遍历窗口，全量调用无妨。
	sd.applyDialogLabelTheme()
	sd.applyNumberEditColors(sd.newDark)
}

// applyDialogLabelTheme 用对话框级主题画刷给全部 Label 上底色/文字色。
// 只做内存设置（不遍历窗口），懒加载页构建后可安全全量调用。
func (sd *settingsDialog) applyDialogLabelTheme() {
	th := themeFor(sd.newDark)
	var br walk.Brush
	if st := dlgThemeStates[sd.dlg.Handle()]; st != nil {
		br = st.bgBrush
	}
	for _, l := range sd.dlgLabels {
		if l == nil {
			continue
		}
		if br != nil {
			l.SetBackground(br)
		} else {
			l.SetBackground(nil)
		}
		if th.Dark {
			l.SetTextColor(th.WindowFG)
		} else {
			l.SetTextColor(0)
		}
	}
}

// scheduleHeavyPageBuilds 打开对话框后延迟预构建最重的「快捷键 / Everything」页：
// 用 scheduleDeferredBuild 投递消息，等消息循环处理到当前消息返回后再构建
// （不阻塞打开、也不阻塞切页）。用户首次切到这两页时通常已预建好，切页即显，
// 不再卡顿。回调与 setupLazyLoading 共用 builtHotkeys/builtEv 标志：先到先建、
// 另一个跳过，不会重复构建。
func (sd *settingsDialog) scheduleHeavyPageBuilds() {
	dlg := sd.dlg.Handle()
	// 分片预构建：每个消息循环空闲只建一小片，避免一次同步建整页（快捷键 +
	// Everything 实测共约 240ms）冻结消息循环、用户首切页时卡顿。
	// 两页都按片推进：快捷键页每片建 hotkeyBuildChunk 个槽（约 25ms）、
	// Everything 页每片一个分组（约 20-30ms），任何单片都远小于整页，穿插在
	// 消息循环空闲时执行，单次阻塞可忽略。
	var next func()
	next = func() {
		if !sd.builtHotkeys {
			if sd.buildHotkeysChunk(hotkeyBuildChunk) {
				sd.finishHotkeysBuild()
			} else {
				scheduleDeferredBuild(dlg, next)
				return
			}
		}
		if !sd.builtEv {
			if sd.buildEvChunk() {
				sd.finishEvBuild()
			} else {
				scheduleDeferredBuild(dlg, next)
				return
			}
		}
		// 两页都建完后，趁空闲预热一次布局：把各控件的一次性测量开销
		// （LineEdit 字符宽度等）提前付掉，用户首次切到该页时不再支付，
		// 首切更跟手。
		sd.warmupPageLayouts()
	}
	scheduleDeferredBuild(dlg, next)
}

// warmupPageLayouts 预构建完成后预热布局：CreateLayoutItemsForContainer 会触发
// 各控件的一次性测量（如 LineEdit 的 initCharWidth 用 GetDC/GetTextExtentPoint32
// 量字符宽、字体/DPI 缓存等）。walk 的布局树每次布局都重建（不缓存），但一次性
// 测量只在首切页布局时付；这里先付掉，首切只剩增量布局代价。
func (sd *settingsDialog) warmupPageLayouts() {
	if sd.hotkeysHost != nil {
		walk.CreateLayoutItemsForContainer(sd.hotkeysHost)
	}
	if sd.evHost != nil {
		walk.CreateLayoutItemsForContainer(sd.evHost)
	}
	if sd.dlg != nil {
		walk.CreateLayoutItemsForContainer(sd.dlg)
	}
}

// setupButtons 创建右下角确定/取消按钮行（右对齐）并绑定回调。
// 「确定」调用 applyChanges 写回 cfg，全部通过则 dlg.Accept()；否则保持打开
// （如快捷键重复时弹窗提示后返回，用户可修正后再点确定或取消）。
func (sd *settingsDialog) setupButtons() {
	btnRow, _ := walk.NewComposite(sd.dlg)
	hb := walk.NewHBoxLayout()
	hb.SetMargins(walk.Margins{HNear: 8, VNear: 12, HFar: 8, VFar: 8})
	btnRow.SetLayout(hb)
	_, _ = walk.NewHSpacer(btnRow)
	btnOK, _ := walk.NewPushButton(btnRow)
	btnOK.SetText("确定")
	btnCancel, _ := walk.NewPushButton(btnRow)
	btnCancel.SetText("取消")

	btnOK.Clicked().Attach(func() {
		if sd.applyChanges() {
			sd.dlg.Accept()
		}
	})
	btnCancel.Clicked().Attach(func() { sd.dlg.Cancel() })
}

// run 启动对话框模态循环，返回是否有设置变化。
//
// 快捷键录入钩子（如已安装）在对话框关闭时统一卸载。
// 必须先 setupButtons 再 applyLook：按钮行是最后创建的控件，主题套用晚于它
// 就会漏掉（深色下确定/取消行发白的根因）。
func (sd *settingsDialog) run() bool {
	// 快捷键录入钩子在对话框关闭时统一卸载（快捷键页从未打开则从未安装）。
	defer func() {
		if sd.capture != nil {
			sd.capture.end()
		}
	}()

	// 按钮行（最后创建，主题套用晚于它会漏掉——见下方 applyLook 注释）。
	sd.setupButtons()

	// 打开时套一次外观（常规页 + 确定/取消按钮行已全部构建；懒加载页构建后
	// 再由 applyLook 套用，见 setupLazyLoading）。
	sd.applyLook()

	// 设置窗口尺寸：下限 586×514（宽>=586 不让缩太窄、高>=514 确保确定/取消按钮
	// 不被拖没）；上限不设——允许像主窗口一样四向拖拽加宽加高。内容已在 ScrollView
	// 内滚动，任何 DPI 下底部选项（如「重建拼音表」）都能滚动到达，不会被裁切；
	// startLayout 也不会因切页内容更宽/更高而自动撑大窗口。
	// 注：586×514 是逻辑(96DPI)尺寸，175% 缩放下约渲染为 1025×900 物理像素。
	sd.dlg.SetMinMaxSize(walk.Size{Width: 586, Height: 514}, walk.Size{Width: 0, Height: 0})
	sd.dlg.SetSize(walk.Size{Width: 586, Height: 514})

	// 打开后空闲时预构建重页（快捷键 / Everything），首次切页不再卡顿。
	sd.scheduleHeavyPageBuilds()

	// 瞬时双缓冲：打开瞬间开 WS_EX_COMPOSITED，让 DWM 等首帧（含所有控件文字
	// 的 WM_CTLCOLOR* 着色）完整绘制后再揭示，消除「打开时字符先白一下」的闪。
	// 首帧绘制完成后由 dlgUncompositeMsg 关闭（见 theme.go 的 dlgThemeWndProc），
	// 不常驻——避免之前 v1 那样常驻双缓冲导致切页多帧闪烁。
	if hwnd := sd.dlg.Handle(); hwnd != 0 {
		if ex := win.GetWindowLongPtr(hwnd, win.GWL_EXSTYLE); ex != 0 {
			win.SetWindowLongPtr(hwnd, win.GWL_EXSTYLE, ex|win.WS_EX_COMPOSITED)
			if st := dlgThemeStates[hwnd]; st != nil {
				st.composited = true
			}
		}
	}

	sd.dlg.Run()
	return sd.changed
}
