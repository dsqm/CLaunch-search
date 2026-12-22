package main

import (
	"fmt"

	"claunch-search/libs/walk"
)

// buildGeneral 构建「常规」页（默认页签，打开对话框即构建）。
//
// 以后新增设置项时：① Config 加字段 ② 这里加一行控件 ③ main 的 applyAppearance 处理。
func (sd *settingsDialog) buildGeneral() {
	cfg := sd.cfg
	generalHost := sd.generalHost
	svGeneral := sd.svGeneral

	// 图标来源：0=菜单图标（小，CLaunch 列表用的小图标） 1=按钮图标（大）。
	// sd.sizes = [菜单套缓存尺寸, 按钮套缓存尺寸]（由 gui 侧 entrySizes 统计），
	// 选项文本带上实际尺寸便于辨识两套图标的差异。
	// 显示大小不在这里选——始终跟随 CLaunch 配置（[SubMenu]IconSize / IconSizeDisp）。
	// newIconSource 在 sd 上声明，供下方「确定」写回 cfg。
	if len(sd.sizes) == 2 {
		rowIcon, _ := walk.NewComposite(generalHost)
		hbI := walk.NewHBoxLayout()
		hbI.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowIcon.SetLayout(hbI)
		lI, _ := walk.NewLabel(rowIcon)
		lI.SetText("图标")
		lI.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
		sd.dlgLabels = append(sd.dlgLabels, lI)
		// 只能从下拉框选预设项，不能手动输入：用 NewDropDownBox（CBS_DROPDOWNLIST）。
		// 选项文案只区分大小/小图标，不带缓存尺寸数字（56/28 是 DPI 缩放后的
		// 实际像素，容易让人误以为和 CLaunch 里的设置不一致）。
		sd.combo, _ = walk.NewDropDownBox(rowIcon)
		items := []string{
			iconSourceLabel("小图标", 0),
			iconSourceLabel("大图标", 0),
		}
		sd.combo.SetModel(items)
		sel := 0
		if cfg.IconSource == iconSourceButton {
			sel = 1
		}
		sd.combo.SetCurrentIndex(sel)
		sd.combo.CurrentIndexChanged().Attach(func() {
			if i := sd.combo.CurrentIndex(); i >= 0 {
				sd.newIconSource = i
			}
		})
		// 下拉列表的 WM_CTLCOLORLISTBOX 发给 ComboBox 自身，深色下需要子类化
		// 才能把白底黑字改成深底浅字（见 theme.go 的 subclassComboDropdown）。
		subclassComboDropdown(sd.combo, cfg.DarkMode, svGeneral)
	}

	// 深色外观行：勾选即切换为程序级深色主题（默认白色/浅色）。
	// 勾选状态实时写回 newDark，并在右侧菜单外也即时预览主窗口与对话框深浅。
	rowDark, _ := walk.NewComposite(generalHost)
	hbD := walk.NewHBoxLayout()
	hbD.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowDark.SetLayout(hbD)
	cbDark, _ := walk.NewCheckBox(rowDark)
	cbDark.SetText("使用深色主题")
	cbDark.SetChecked(cfg.DarkMode)
	cbDark.CheckStateChanged().Attach(func() {
		sd.newDark = cbDark.Checked()
		// 实时预览：主窗口（外）与设置对话框（内）同步切换深浅，关闭后再打开也保持。
		if sd.onTheme != nil {
			sd.onTheme(sd.newDark)
		}
		applyDialogTheme(sd.dlg, sd.dlgLabels, sd.newDark)
		sd.applyTabsBG(sd.newDark)
		sd.applyNumberEditColors(sd.newDark)
		subclassComboDropdown(sd.combo, sd.newDark, svGeneral)
		subclassComboDropdown(sd.escCombo, sd.newDark, svGeneral)
		subclassComboDropdown(sd.posCombo, sd.newDark, svGeneral)
	})
	// 行尾 greedy spacer：复选框独占一行时，多余横向空间会被当成它前面的
	// 间距把勾选框挤向中间/右侧；塞一个 greedy spacer 到行尾，把空白留给
	// 右侧，复选框左对齐，与上面「标签+输入框」行风格一致。
	_, _ = walk.NewHSpacer(rowDark)

	// 交错行颜色行：勾选后结果列表与死链选择窗的奇数行使用交错底色
	// （浅色=浅灰、深色=比列表底略浅，见 theme.go 的 AltRowBG）。
	rowAlt, _ := walk.NewComposite(generalHost)
	hbAlt := walk.NewHBoxLayout()
	hbAlt.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowAlt.SetLayout(hbAlt)
	cbAlt, _ := walk.NewCheckBox(rowAlt)
	cbAlt.SetText("使用交错行颜色")
	cbAlt.SetChecked(cfg.AltRows)
	cbAlt.CheckStateChanged().Attach(func() {
		sd.newAltRows = cbAlt.Checked()
	})
	// 同深色主题行：行尾 greedy spacer 把空白留给右侧，复选框左对齐。
	_, _ = walk.NewHSpacer(rowAlt)

	// 固定序号行：勾选后序号钉在可视行位上（可视区第一行恒为 1），内容正常
	// 滚动而数字不动；快捷键「打开序号 N」跟随屏幕显示的序号（= 可视区第
	// N 行，固定序号盖板绘制见 fixedno.go 的 fixedNoVisibleSlots、分发见
	// gui.go hotkeyDispatch；未开固定序号时序号由 hover.go drawNoCell 跟随
	// 结果项绘制）。默认关闭（序号跟随结果项滚动）。
	rowFixedNo, _ := walk.NewComposite(generalHost)
	hbFixedNo := walk.NewHBoxLayout()
	hbFixedNo.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowFixedNo.SetLayout(hbFixedNo)
	cbFixedNo, _ := walk.NewCheckBox(rowFixedNo)
	cbFixedNo.SetText("固定序号")
	cbFixedNo.SetChecked(cfg.FixedNo)
	cbFixedNo.CheckStateChanged().Attach(func() {
		sd.newFixedNo = cbFixedNo.Checked()
	})
	// 同深色主题行：行尾 greedy spacer 把空白留给右侧，复选框左对齐。
	_, _ = walk.NewHSpacer(rowFixedNo)

	// 启动后清空搜索框行：勾选=启动程序后清空输入框（默认），取消=保留搜索词
	rowClear, _ := walk.NewComposite(generalHost)
	hbClr := walk.NewHBoxLayout()
	hbClr.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowClear.SetLayout(hbClr)
	cbClear, _ := walk.NewCheckBox(rowClear)
	cbClear.SetText("启动程序后清空搜索框")
	cbClear.SetChecked(cfg.ClearAfterLaunch)
	cbClear.CheckStateChanged().Attach(func() {
		sd.newClear = cbClear.Checked()
	})
	// 同深色主题行：行尾 greedy spacer 把空白留给右侧，复选框左对齐。
	_, _ = walk.NewHSpacer(rowClear)

	// 记忆置顶选项行：勾选后退出程序时保存置顶状态，下次启动恢复（默认不记忆）
	rowRem, _ := walk.NewComposite(generalHost)
	hbREM := walk.NewHBoxLayout()
	hbREM.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowRem.SetLayout(hbREM)
	cbRem, _ := walk.NewCheckBox(rowRem)
	cbRem.SetText("记忆置顶选项")
	cbRem.SetChecked(cfg.RememberTopmost)
	cbRem.CheckStateChanged().Attach(func() {
		sd.newRemember = cbRem.Checked()
	})
	// 同深色主题行：行尾 greedy spacer 把空白留给右侧，复选框左对齐。
	_, _ = walk.NewHSpacer(rowRem)

	// 搜索历史开关行：关闭后不记录、不显示搜索框右侧下拉按钮，已存历史保留
	// （重新开启后恢复；见 history.go）。
	rowHist, _ := walk.NewComposite(generalHost)
	hbHist := walk.NewHBoxLayout()
	hbHist.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowHist.SetLayout(hbHist)
	cbHist, _ := walk.NewCheckBox(rowHist)
	cbHist.SetText("启用搜索历史记录")
	cbHist.SetChecked(cfg.SearchHistoryEnabled)
	cbHist.CheckStateChanged().Attach(func() {
		sd.newHistory = cbHist.Checked()
	})
	_, _ = walk.NewHSpacer(rowHist)

	// 空输入框显示全部程序行：勾选后输入框为空时显示所有程序（等同输入 *，
	// 含按启动次数排序）；启动时同样生效，图标仍懒加载不拖慢启动。
	rowShowAll, _ := walk.NewComposite(generalHost)
	hbShowAll := walk.NewHBoxLayout()
	hbShowAll.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowShowAll.SetLayout(hbShowAll)
	cbShowAll, _ := walk.NewCheckBox(rowShowAll)
	cbShowAll.SetText("输入框为空时显示全部程序")
	cbShowAll.SetChecked(cfg.ShowAllOnEmpty)
	cbShowAll.CheckStateChanged().Attach(func() {
		sd.newShowAll = cbShowAll.Checked()
	})
	_, _ = walk.NewHSpacer(rowShowAll)

	// 提示信息宽度跟随窗口行：勾选后提示信息列吃掉窗口剩余宽度（恒无横向
	// 滚动条、该列不可拖宽）；取消后恢复勾选前记忆的宽度。
	rowRemarkFollow, _ := walk.NewComposite(generalHost)
	hbRemarkFollow := walk.NewHBoxLayout()
	hbRemarkFollow.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowRemarkFollow.SetLayout(hbRemarkFollow)
	cbRemarkFollow, _ := walk.NewCheckBox(rowRemarkFollow)
	cbRemarkFollow.SetText("提示信息宽度跟随窗口")
	cbRemarkFollow.SetChecked(cfg.RemarkFollow)
	cbRemarkFollow.CheckStateChanged().Attach(func() {
		sd.newRemarkFollow = cbRemarkFollow.Checked()
	})
	_, _ = walk.NewHSpacer(rowRemarkFollow)

	// 英文模糊搜索行：勾选（默认）后英文名称可用词边界拼接（MK→MinaKorti）、
	// 大小写敏感缩写（CRh→Cuf-Rhp）、去分隔符连打（cufrhp→cuf-rhp）、
	// 子串（korti→MinaKorti）等模糊方式；取消后英文名称只保留前缀匹配
	// （mi→MinaKorti，korti/MK 等不再命中），中文名称的拼音搜索不受影响。
	rowFuzzy, _ := walk.NewComposite(generalHost)
	hbFuzzy := walk.NewHBoxLayout()
	hbFuzzy.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowFuzzy.SetLayout(hbFuzzy)
	cbFuzzy, _ := walk.NewCheckBox(rowFuzzy)
	cbFuzzy.SetText("英文模糊搜索")
	cbFuzzy.SetChecked(cfg.EngFuzzy)
	cbFuzzy.CheckStateChanged().Attach(func() {
		sd.newEngFuzzy = cbFuzzy.Checked()
	})
	_, _ = walk.NewHSpacer(rowFuzzy)

	// ESC 行为行：下拉框选择「搜索框为空时按 ESC」的动作（无 / 最小化窗口 / 关闭窗口，默认无）
	rowEsc, _ := walk.NewComposite(generalHost)
	hbEsc := walk.NewHBoxLayout()
	hbEsc.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowEsc.SetLayout(hbEsc)
	lEsc, _ := walk.NewLabel(rowEsc)
	lEsc.SetText("ESC 行为")
	lEsc.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
	sd.dlgLabels = append(sd.dlgLabels, lEsc)
	sd.escCombo, _ = walk.NewDropDownBox(rowEsc)
	escItems := []string{"无", "最小化窗口", "关闭窗口"}
	sd.escCombo.SetModel(escItems)
	sd.escCombo.SetCurrentIndex(cfg.EscAction)
	sd.escCombo.CurrentIndexChanged().Attach(func() {
		if i := sd.escCombo.CurrentIndex(); i >= 0 && i < len(escItems) {
			sd.newEscAction = i
		}
	})
	subclassComboDropdown(sd.escCombo, cfg.DarkMode, svGeneral)

	// 窗口打开位置行：主下拉框选模式（上个位置/屏幕中心位置/指定坐标/
	// 光标周围）。右侧随模式互斥显示：仅「指定坐标」显示固定坐标 X/Y
	// 输入框、仅「光标周围」显示偏移 X/Y 输入框（同一槽位，另一模式时
	// 都隐藏）；修改重启后生效（当前会话位置不变，与热键设置一致）。
	rowPos, _ := walk.NewComposite(generalHost)
	hbPos := walk.NewHBoxLayout()
	hbPos.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowPos.SetLayout(hbPos)
	lPos, _ := walk.NewLabel(rowPos)
	lPos.SetText("窗口位置")
	lPos.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
	sd.dlgLabels = append(sd.dlgLabels, lPos)
	sd.posCombo, _ = walk.NewDropDownBox(rowPos)
	posItems := []string{"上个位置", "屏幕中心位置", "指定坐标", "光标周围"}
	sd.posCombo.SetModel(posItems)
	sd.posCombo.SetCurrentIndex(cfg.WinPosMode)
	subclassComboDropdown(sd.posCombo, cfg.DarkMode, svGeneral)
	_, _ = walk.NewHSpacerFixed(rowPos, 12)
	// 「光标周围」偏移 X/Y 输入框：与「指定坐标」的 X/Y 输入框同一槽位
	// 互斥显示（xyBox 隐藏时才显示）。窗口中心 = 光标 + (X,Y) 偏移，
	// (0,0)=光标居中；正值往右/下移、负值往左/上移。单位逻辑像素：按
	// 光标所在屏缩放折算（100% 屏 1:1，150% 屏 ×1.5），换屏/换电脑视觉
	// 距离一致；可覆盖旧版九预设（计算见 config.go 的 cursorOffsetPos）。
	curBox, _ := walk.NewComposite(rowPos)
	hbCur := walk.NewHBoxLayout()
	curBox.SetLayout(hbCur)
	lCurDX, _ := walk.NewLabel(curBox)
	lCurDX.SetText("X")
	sd.dlgLabels = append(sd.dlgLabels, lCurDX)
	boxCurDX, _ := walk.NewComposite(curBox)
	hbCurDX := walk.NewHBoxLayout()
	boxCurDX.SetLayout(hbCurDX)
	boxCurDX.SetMinMaxSize(walk.Size{Width: 64, Height: 0}, walk.Size{Width: 64, Height: 0})
	neCurDX, _ := walk.NewNumberEdit(boxCurDX)
	neCurDX.SetRange(float64(minPosXY), float64(maxPosXY))
	neCurDX.SetValue(float64(cfg.WinPosCursorDX))
	sd.dlgNumberEdits = append(sd.dlgNumberEdits, neCurDX)
	subclassNumberEditWheelGate(neCurDX, svGeneral)
	neCurDX.ValueChanged().Attach(func() {
		sd.newWinPosCursorDX = int(neCurDX.Value())
	})
	_, _ = walk.NewHSpacerFixed(curBox, 6)
	lCurDY, _ := walk.NewLabel(curBox)
	lCurDY.SetText("Y")
	sd.dlgLabels = append(sd.dlgLabels, lCurDY)
	boxCurDY, _ := walk.NewComposite(curBox)
	hbCurDY := walk.NewHBoxLayout()
	boxCurDY.SetLayout(hbCurDY)
	boxCurDY.SetMinMaxSize(walk.Size{Width: 64, Height: 0}, walk.Size{Width: 64, Height: 0})
	neCurDY, _ := walk.NewNumberEdit(boxCurDY)
	neCurDY.SetRange(float64(minPosXY), float64(maxPosXY))
	neCurDY.SetValue(float64(cfg.WinPosCursorDY))
	sd.dlgNumberEdits = append(sd.dlgNumberEdits, neCurDY)
	subclassNumberEditWheelGate(neCurDY, svGeneral)
	neCurDY.ValueChanged().Attach(func() {
		sd.newWinPosCursorDY = int(neCurDY.Value())
	})
	// X/Y 标签与输入框装进独立容器 xyBox：整组一起显示/隐藏（组内间距
	// 也随容器隐藏，不在行里残留空白）。
	xyBox, _ := walk.NewComposite(rowPos)
	hbXY := walk.NewHBoxLayout()
	xyBox.SetLayout(hbXY)
	lPosXY, _ := walk.NewLabel(xyBox)
	lPosXY.SetText("X")
	sd.dlgLabels = append(sd.dlgLabels, lPosXY)
	boxPosXY, _ := walk.NewComposite(xyBox)
	hbPosXY := walk.NewHBoxLayout()
	boxPosXY.SetLayout(hbPosXY)
	boxPosXY.SetMinMaxSize(walk.Size{Width: 64, Height: 0}, walk.Size{Width: 64, Height: 0})
	nePosX, _ := walk.NewNumberEdit(boxPosXY)
	nePosX.SetRange(float64(minPosXY), float64(maxPosXY))
	nePosX.SetValue(float64(cfg.WinPosX))
	sd.dlgNumberEdits = append(sd.dlgNumberEdits, nePosX)
	subclassNumberEditWheelGate(nePosX, svGeneral)
	nePosX.ValueChanged().Attach(func() {
		sd.newWinPosX = int(nePosX.Value())
	})
	_, _ = walk.NewHSpacerFixed(xyBox, 6)
	lPosYY, _ := walk.NewLabel(xyBox)
	lPosYY.SetText("Y")
	sd.dlgLabels = append(sd.dlgLabels, lPosYY)
	boxPosYY, _ := walk.NewComposite(xyBox)
	hbPosYY := walk.NewHBoxLayout()
	boxPosYY.SetLayout(hbPosYY)
	boxPosYY.SetMinMaxSize(walk.Size{Width: 64, Height: 0}, walk.Size{Width: 64, Height: 0})
	nePosY, _ := walk.NewNumberEdit(boxPosYY)
	nePosY.SetRange(float64(minPosXY), float64(maxPosXY))
	nePosY.SetValue(float64(cfg.WinPosY))
	sd.dlgNumberEdits = append(sd.dlgNumberEdits, nePosY)
	subclassNumberEditWheelGate(nePosY, svGeneral)
	nePosY.ValueChanged().Attach(func() {
		sd.newWinPosY = int(nePosY.Value())
	})
	// X/Y 组随模式互斥显示/隐藏：仅「指定坐标」显示固定坐标 X/Y、仅
	//「光标周围」显示偏移 X/Y（两组输入框同一槽位、绑定不同字段——
	// 绝对坐标与偏移语义不同，不共用；隐藏的控件不占空间，布局自然切换）。
	applyPosWidgets := func() {
		xyBox.SetVisible(sd.newWinPosMode == posFixed)
		curBox.SetVisible(sd.newWinPosMode == posCursor)
	}
	sd.posCombo.CurrentIndexChanged().Attach(func() {
		if i := sd.posCombo.CurrentIndex(); i >= 0 && i < len(posItems) {
			sd.newWinPosMode = i
		}
		applyPosWidgets()
	})
	applyPosWidgets()
	// 行尾 greedy spacer：空白留给右侧。
	_, _ = walk.NewHSpacer(rowPos)

	// ---- 启动次数三开关（默认全开；三者相互独立）----
	// 分组小标题：粗体，与上方各行为一组区分开。
	rowLC, _ := walk.NewComposite(generalHost)
	hbLC := walk.NewHBoxLayout()
	hbLC.SetMargins(walk.Margins{HNear: 8, VNear: 12, HFar: 8, VFar: 0})
	rowLC.SetLayout(hbLC)
	lLC, _ := walk.NewLabel(rowLC)
	lLC.SetText("启动次数")
	if f, err := walk.NewFont("Microsoft YaHei UI", 9, walk.FontBold); err == nil {
		lLC.SetFont(f)
	}
	sd.dlgLabels = append(sd.dlgLabels, lLC)
	_, _ = walk.NewHSpacer(rowLC)

	// 记录启动次数：关闭后不再写 RunLog.ini，内存计数也冻结（历史记录不变）
	rowRec, _ := walk.NewComposite(generalHost)
	hbRec := walk.NewHBoxLayout()
	hbRec.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowRec.SetLayout(hbRec)
	cbRec, _ := walk.NewCheckBox(rowRec)
	cbRec.SetText("记录启动次数")
	cbRec.SetChecked(cfg.RecordLaunchCount)
	cbRec.CheckStateChanged().Attach(func() {
		sd.newRecord = cbRec.Checked()
	})
	_, _ = walk.NewHSpacer(rowRec)

	// 显示启动次数：关闭后悬停气泡与状态栏都不显示次数
	rowShow, _ := walk.NewComposite(generalHost)
	hbShow := walk.NewHBoxLayout()
	hbShow.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowShow.SetLayout(hbShow)
	cbShow, _ := walk.NewCheckBox(rowShow)
	cbShow.SetText("显示启动次数")
	cbShow.SetChecked(cfg.ShowLaunchCount)
	cbShow.CheckStateChanged().Attach(func() {
		sd.newShow = cbShow.Checked()
	})
	_, _ = walk.NewHSpacer(rowShow)

	// 按启动次数排序：关闭后次数仅作记录、不参与排序
	rowSort, _ := walk.NewComposite(generalHost)
	hbSort := walk.NewHBoxLayout()
	hbSort.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowSort.SetLayout(hbSort)
	cbSort, _ := walk.NewCheckBox(rowSort)
	cbSort.SetText("按启动次数排序")
	cbSort.SetChecked(cfg.SortByLaunchCount)
	cbSort.CheckStateChanged().Attach(func() {
		sd.newSort = cbSort.Checked()
	})
	_, _ = walk.NewHSpacer(rowSort)

	// 字体行（字号+字体合并，用系统字体对话框）
	row2, _ := walk.NewComposite(generalHost)
	hb2 := walk.NewHBoxLayout()
	hb2.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	row2.SetLayout(hb2)
	l2, _ := walk.NewLabel(row2)
	l2.SetText("字体")
	l2.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
	sd.dlgLabels = append(sd.dlgLabels, l2)
	lblFont, _ := walk.NewLabel(row2)
	fontDesc := func() string {
		n := sd.newName
		if n == "" {
			n = "Microsoft YaHei UI"
		}
		return fmt.Sprintf("%s  %dpt", n, sd.newSize)
	}
	lblFont.SetText(fontDesc())
	sd.dlgLabels = append(sd.dlgLabels, lblFont) // 字体描述 Label 也要跟随底色，否则残留白块
	_, _ = walk.NewHSpacerFixed(row2, 12)
	btnFont, _ := walk.NewPushButton(row2)
	btnFont.SetText("选择...")
	// 收紧到文字所需宽度：PushButton 是 GrowableHorz，行尾没有 greedy spacer
	// 时会吃满整行剩余空间（与「重置」按钮同一手法，见 settings_ev.go）。
	btnFont.SetMinMaxSize(walk.Size{Width: 0, Height: 0}, walk.Size{Width: 72, Height: 0})
	btnFont.Clicked().Attach(func() {
		if n, s, ok := openFontDialog(sd.owner.Handle(), sd.newName, sd.newSize); ok {
			sd.newName = n
			sd.newSize = s
			lblFont.SetText(fontDesc())
		}
	})
	// 行尾 greedy spacer：空白留给右侧，按钮保持收紧后的宽度。
	_, _ = walk.NewHSpacer(row2)

	// 状态栏字号行：独立于主界面字号，默认 8pt（比主界面小、不抢眼）。
	rowSF, _ := walk.NewComposite(generalHost)
	hbSF := walk.NewHBoxLayout()
	hbSF.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowSF.SetLayout(hbSF)
	lSF, _ := walk.NewLabel(rowSF)
	lSF.SetText("状态栏字号")
	lSF.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
	sd.dlgLabels = append(sd.dlgLabels, lSF)
	// NumberEdit 包进固定宽度 Composite 再限宽：walk 的 NumberEdit 自定义布局项
	// 的几何不跟随 SetMinMaxSize（其 CreateLayoutItem 返回独立布局项），直接设
	// 输入框宽度无效；Composite 的布局项走统一 geometry 通道，固定 64 宽必生效，
	// NumberEdit 在容器内再贪婪也被钉死。
	boxSF, _ := walk.NewComposite(rowSF)
	hbNe := walk.NewHBoxLayout()
	boxSF.SetLayout(hbNe)
	boxSF.SetMinMaxSize(walk.Size{Width: 64, Height: 0}, walk.Size{Width: 64, Height: 0})
	neSF, _ := walk.NewNumberEdit(boxSF)
	neSF.SetRange(float64(minFont), float64(maxFont))
	neSF.SetValue(float64(cfg.StatusFontSize))
	sd.dlgNumberEdits = append(sd.dlgNumberEdits, neSF)
	// 数字输入框未聚焦时不应响应滚轮（下翻页面易误改值）；聚焦时才改值。
	subclassNumberEditWheelGate(neSF, svGeneral)
	neSF.ValueChanged().Attach(func() {
		sd.newStatusFontSize = int(neSF.Value())
	})
	// 输入框与单位之间留 6px 固定间距，避免贴死。
	_, _ = walk.NewHSpacerFixed(rowSF, 6)
	lblSFpt, _ := walk.NewLabel(rowSF)
	lblSFpt.SetText("pt")
	sd.dlgLabels = append(sd.dlgLabels, lblSFpt)
	// 关键：greedy spacer 放到行尾（单位之后），让「标签+输入框+单位」整体
	// 靠左、紧贴排列，多余空间全部留给右侧，而非挤在输入框与单位之间（之前
	// 把 greedy spacer 放在标签后，导致空白落在中间）。Greedy 优先于 boxSF
	// 的 Growable 抢 excess，故 boxSF 不会被撑宽，固定 64 宽生效。
	_, _ = walk.NewHSpacer(rowSF)

	// 悬停气泡字号行：独立于主界面字号，默认 10pt（与主界面一致）。
	// 模式与状态栏字号行完全相同（见上方注释）。
	rowHF, _ := walk.NewComposite(generalHost)
	hbHF := walk.NewHBoxLayout()
	hbHF.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowHF.SetLayout(hbHF)
	lHF, _ := walk.NewLabel(rowHF)
	lHF.SetText("气泡字号")
	lHF.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
	sd.dlgLabels = append(sd.dlgLabels, lHF)
	boxHF, _ := walk.NewComposite(rowHF)
	hbNeHF := walk.NewHBoxLayout()
	boxHF.SetLayout(hbNeHF)
	boxHF.SetMinMaxSize(walk.Size{Width: 64, Height: 0}, walk.Size{Width: 64, Height: 0})
	neHF, _ := walk.NewNumberEdit(boxHF)
	neHF.SetRange(float64(minFont), float64(maxFont))
	neHF.SetValue(float64(cfg.HoverFontSize))
	sd.dlgNumberEdits = append(sd.dlgNumberEdits, neHF)
	subclassNumberEditWheelGate(neHF, svGeneral)
	neHF.ValueChanged().Attach(func() {
		sd.newHoverFontSize = int(neHF.Value())
	})
	_, _ = walk.NewHSpacerFixed(rowHF, 6)
	lblHFpt, _ := walk.NewLabel(rowHF)
	lblHFpt.SetText("pt")
	sd.dlgLabels = append(sd.dlgLabels, lblHFpt)
	_, _ = walk.NewHSpacer(rowHF)

	// 行内留白行：列表行高 = 图标高 + 2×该值（逻辑像素），图标上下不顶边。
	// 范围与 config.go 的校验一致（0~maxRowPad），越界输入由确定时的 normalize 兜底。
	rowPad, _ := walk.NewComposite(generalHost)
	hbPad := walk.NewHBoxLayout()
	hbPad.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	rowPad.SetLayout(hbPad)
	lPad, _ := walk.NewLabel(rowPad)
	lPad.SetText("行内留白")
	lPad.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
	sd.dlgLabels = append(sd.dlgLabels, lPad)
	boxPad, _ := walk.NewComposite(rowPad)
	hbNePad := walk.NewHBoxLayout()
	boxPad.SetLayout(hbNePad)
	boxPad.SetMinMaxSize(walk.Size{Width: 64, Height: 0}, walk.Size{Width: 64, Height: 0})
	nePad, _ := walk.NewNumberEdit(boxPad)
	nePad.SetRange(0, float64(maxRowPad))
	nePad.SetValue(float64(cfg.RowPadding))
	sd.dlgNumberEdits = append(sd.dlgNumberEdits, nePad)
	// 数字输入框未聚焦时不应响应滚轮（下翻页面易误改值）；聚焦时才改值。
	subclassNumberEditWheelGate(nePad, svGeneral)
	nePad.ValueChanged().Attach(func() {
		sd.newRowPad = int(nePad.Value())
	})
	// 输入框与单位之间留 6px 固定间距，避免贴死。
	_, _ = walk.NewHSpacerFixed(rowPad, 6)
	lblPadpx, _ := walk.NewLabel(rowPad)
	lblPadpx.SetText("px")
	sd.dlgLabels = append(sd.dlgLabels, lblPadpx)
	// 同状态栏字号行：greedy spacer 放到行尾，空白留给右侧。
	_, _ = walk.NewHSpacer(rowPad)

	// 拼音表行：修改 pinyin.txt 后点「重建拼音表」重新编译并刷新搜索键。
	row3, _ := walk.NewComposite(generalHost)
	hb3 := walk.NewHBoxLayout()
	hb3.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
	row3.SetLayout(hb3)
	l3, _ := walk.NewLabel(row3)
	l3.SetText("拼音表")
	l3.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
	sd.dlgLabels = append(sd.dlgLabels, l3)
	_, _ = walk.NewHSpacerFixed(row3, 0)
	btnRebuild, _ := walk.NewPushButton(row3)
	btnRebuild.SetText("重建拼音表")
	// 收紧到文字所需宽度：同「选择...」按钮，避免 GrowableHorz 吃满整行。
	btnRebuild.SetMinMaxSize(walk.Size{Width: 0, Height: 0}, walk.Size{Width: 96, Height: 0})
	btnRebuild.Clicked().Attach(func() {
		if sd.rebuildPinyin != nil {
			sd.rebuildPinyin()
		}
	})
	// 行尾 greedy spacer：空白留给右侧。
	_, _ = walk.NewHSpacer(row3)
}

// iconSourceLabel 生成「图标来源」下拉框选项文本；size<=0（该套在 bin 里缺失）时不显示数字。
func iconSourceLabel(name string, size int) string {
	if size > 0 {
		return fmt.Sprintf("%s（%d）", name, size)
	}
	return name
}
