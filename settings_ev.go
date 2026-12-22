package main

import (
	"fmt"
	"strings"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
)

// evBuildState 是「Everything」页分片构建的中间状态：保存各分组控件引用，
// 供跨分片创建与收尾的灰态联动使用。整页建完留在 sd.evBuild（之后不再使用，
// 仅作为已建控件引用的持有者，随对话框一起释放）。
type evBuildState struct {
	// ---- 第 1 片：总开关 + 悬停时间 + 条目颜色 + 屏蔽路径 ----
	cbEvEnable     *walk.CheckBox
	cbEvTipSize    *walk.CheckBox
	cbEvTipMod     *walk.CheckBox
	cbEvTipCre     *walk.CheckBox
	lEvColor       *walk.Label
	leEvColor      *walk.LineEdit
	btnEvColorDef  *walk.PushButton
	lblEvColorDesc *walk.Label
	edEvBlock      *walk.TextEdit
	lEvBlock       *walk.Label
	lblEvBlockHint *walk.Label

	// ---- 第 2 片：搜索候补分组 ----
	lSubHead                                 *walk.Label
	cbEvSub                                  *walk.CheckBox
	lEvTh, lEvMax, lEvExts                   *walk.Label
	spEvTh, spEvMax                          *walk.NumberEdit
	leEvExts                                 *walk.LineEdit
	lblEvThDesc, lblEvMaxDesc, lblEvExtsDesc *walk.Label

	// ---- 第 3 片：死链自动寻找分组 ----
	lDeadHead      *walk.Label
	cbDead         *walk.CheckBox
	lDeadMax       *walk.Label
	spDeadMax      *walk.NumberEdit
	cbDeadParam    *walk.CheckBox
	lblDeadMaxDesc *walk.Label

	// ---- 第 4 片：仅Everything分组 ----
	lEvForceHead                          *walk.Label
	cbForceMode                           *walk.CheckBox
	lEvForceMax, lEvForceExts             *walk.Label
	spEvForceMax                          *walk.NumberEdit
	leEvForceExts                         *walk.LineEdit
	lblEvForceMaxDesc, lblEvForceExtsDesc *walk.Label

	// ---- 第 5 片（收尾）定义的灰态联动 ----
	applyEvEnabled, applyEvSub, applyDead, applyEvForce func()
}

// buildEvChunk 分片构建「Everything」页：每次调用建下一片，返回是否全部建完。
// 与快捷键页 buildHotkeysChunk 同理：整页一次性建实测约 106ms，会冻结消息循环
// （用户切页/交互时卡顿）；拆成 5 片（每片约 20-30ms），穿插在消息循环空闲时
// 执行，单次阻塞可忽略。
//
// 控件引用按分组存入 sd.evBuild；灰态联动与各勾选框回调推迟到收尾片定义
// （此时所有控件已建完，回调只在用户交互时才触发，顺序无影响）。
func (sd *settingsDialog) buildEvChunk() bool {
	cfg := sd.cfg
	evHost := sd.evHost
	svEv := sd.svEv
	st := sd.evBuild
	if st == nil {
		st = &evBuildState{}
		sd.evBuild = st
	}
	switch sd.evBuildStep {
	case 0:
		// ---- 总开关行：勾选 = 启用 Everything 功能（默认）；取消后整页置灰。----
		rowEvEnable, _ := walk.NewComposite(evHost)
		hbEvE := walk.NewHBoxLayout()
		hbEvE.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowEvEnable.SetLayout(hbEvE)
		st.cbEvEnable, _ = walk.NewCheckBox(rowEvEnable)
		st.cbEvEnable.SetText("启用 Everything 功能")
		st.cbEvEnable.SetChecked(cfg.EvEnabled)
		// 行尾 greedy spacer：复选框独占一行时左对齐（与常规页的复选框行同一手法）。
		_, _ = walk.NewHSpacer(rowEvEnable)

		// 启用功能的说明：紧跟在「启用 Everything 功能」下方。
		lblEvEnableDesc, _ := walk.NewLabel(evHost)
		lblEvEnableDesc.SetText("勾选时校验 Everything 1.5 运行与 dll；之后不可用则静默跳过。")
		sd.dlgLabels = append(sd.dlgLabels, lblEvEnableDesc)

		// ev 结果悬停提示的行开关（通用功能，用户选定放页面顶部）：
		// 作用于候补 / 仅Everything / 死链自动寻找弹窗的悬停（见 evtip.go 的
		// buildEvTipText）。显示顺序：大小（默认隐藏）→ 修改时间（默认显示）→
		// 创建时间（默认隐藏）。
		rowEvTipSize, _ := walk.NewComposite(evHost)
		hbETS := walk.NewHBoxLayout()
		hbETS.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowEvTipSize.SetLayout(hbETS)
		st.cbEvTipSize, _ = walk.NewCheckBox(rowEvTipSize)
		st.cbEvTipSize.SetText("悬停提示显示大小")
		st.cbEvTipSize.SetChecked(cfg.EvTipShowSize)
		st.cbEvTipSize.CheckStateChanged().Attach(func() { sd.newEvTipSize = st.cbEvTipSize.Checked() })
		_, _ = walk.NewHSpacer(rowEvTipSize)

		rowEvTipMod, _ := walk.NewComposite(evHost)
		hbETM := walk.NewHBoxLayout()
		hbETM.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowEvTipMod.SetLayout(hbETM)
		st.cbEvTipMod, _ = walk.NewCheckBox(rowEvTipMod)
		st.cbEvTipMod.SetText("悬停提示显示修改时间")
		st.cbEvTipMod.SetChecked(cfg.EvTipShowModified)
		st.cbEvTipMod.CheckStateChanged().Attach(func() { sd.newEvTipMod = st.cbEvTipMod.Checked() })
		_, _ = walk.NewHSpacer(rowEvTipMod)

		rowEvTipCre, _ := walk.NewComposite(evHost)
		hbETC := walk.NewHBoxLayout()
		hbETC.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowEvTipCre.SetLayout(hbETC)
		st.cbEvTipCre, _ = walk.NewCheckBox(rowEvTipCre)
		st.cbEvTipCre.SetText("悬停提示显示创建时间")
		st.cbEvTipCre.SetChecked(cfg.EvTipShowCreated)
		st.cbEvTipCre.CheckStateChanged().Attach(func() { sd.newEvTipCre = st.cbEvTipCre.Checked() })
		_, _ = walk.NewHSpacer(rowEvTipCre)
		// 描述：Everything 未索引的属性（如创建日期）在查询时需实时读取，可能拖慢。
		// 与上方「需要 Everything 正在运行…」说明同为整页说明文字，直接挂容器左对齐。
		lblEvTipDesc, _ := walk.NewLabel(evHost)
		lblEvTipDesc.SetText("提示：Everything 未索引时，查询需实时读取文件属性，可能拖慢速度。")
		sd.dlgLabels = append(sd.dlgLabels, lblEvTipDesc)

		// 条目颜色行：Everything 结果的文字颜色（列表两列 + 悬停气泡标记 + 死链
		// 选择窗共用，见 hover.go 的 evTextColor）。输入框直接填色值（格式见下方
		// 提示），「重置」按钮恢复默认橙色；随总开关置灰。确定时解析（parseEvColor）。
		rowEvColor, _ := walk.NewComposite(evHost)
		hbEvC := walk.NewHBoxLayout()
		hbEvC.SetMargins(walk.Margins{HNear: 8, VNear: 12, HFar: 8, VFar: 0})
		rowEvColor.SetLayout(hbEvC)
		st.lEvColor, _ = walk.NewLabel(rowEvColor)
		st.lEvColor.SetText("条目颜色")
		st.lEvColor.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
		sd.dlgLabels = append(sd.dlgLabels, st.lEvColor)
		sd.leEvColor, _ = walk.NewLineEdit(rowEvColor)
		sd.leEvColor.SetText(fmt.Sprintf("%06X", cfg.EvTextColor))
		// 固定窄宽度：6 位色值用不了整行空间（LineEdit 默认会横向拉伸）。
		sd.leEvColor.SetMinMaxSize(walk.Size{Width: 100, Height: 0}, walk.Size{Width: 100, Height: 0})
		// 恢复默认（橙色）按钮：收紧到文字所需宽度，避免过大。
		st.btnEvColorDef, _ = walk.NewPushButton(rowEvColor)
		st.btnEvColorDef.SetText("重置")
		st.btnEvColorDef.SetMinMaxSize(walk.Size{Width: 0, Height: 0}, walk.Size{Width: 60, Height: 0})
		st.btnEvColorDef.Clicked().Attach(func() {
			sd.leEvColor.SetText(fmt.Sprintf("%06X", defEvTextColor))
		})
		// 行尾 greedy spacer：空白留给右侧。
		_, _ = walk.NewHSpacer(rowEvColor)
		// 格式提示放输入框下方（用户选定），整页说明统一左对齐直挂。
		st.lblEvColorDesc, _ = walk.NewLabel(evHost)
		st.lblEvColorDesc.SetText("颜色格式：RRGGBB 十六进制（如 F45F01 = 橙色），非法输入忽略")
		sd.dlgLabels = append(sd.dlgLabels, st.lblEvColorDesc)

		// ---- 屏蔽路径（通用设置，两种模式共用，挪到页面最上方——用户选定）----
		rowEvBlock, _ := walk.NewComposite(evHost)
		hbEvB := walk.NewHBoxLayout()
		hbEvB.SetMargins(walk.Margins{HNear: 8, VNear: 12, HFar: 8, VFar: 0})
		rowEvBlock.SetLayout(hbEvB)
		st.lEvBlock, _ = walk.NewLabel(rowEvBlock)
		st.lEvBlock.SetText("屏蔽路径")
		st.lEvBlock.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
		sd.dlgLabels = append(sd.dlgLabels, st.lEvBlock)
		// 多行编辑框：可滚动，固定高度；内容 = 屏蔽项每行一个。
		sd.edEvBlock, _ = walk.NewTextEditWithStyle(rowEvBlock, win.WS_VSCROLL)
		sd.edEvBlock.SetMinMaxSize(walk.Size{Width: 0, Height: 90}, walk.Size{Width: 0, Height: 90})
		sd.edEvBlock.SetText(strings.Join(cfg.EvBlockPaths, "\r\n"))
		// 去掉 walk 的交互/焦点效果：输入框重绘与容器 doPaint 不再遍历绘制
		// 效果层（对话框打开期间切换标签页/调整尺寸时容器重绘，减少开销），
		// 对输入框本身无视觉影响。
		_ = sd.edEvBlock.GraphicsEffects().Clear()
		// 文本变化后强制失效并立即重绘：部分环境（walk 对话框模态循环与
		// 深色/浅色主题子类化组合）下 Edit 内容已更新但客户区未安排重绘，
		// 表现为「退格/删除后文字不变，做其它操作后才刷新」。EN_CHANGE 后
		// 显式 InvalidateRect + UpdateWindow 保证输入/删除即时可见。
		sd.edEvBlock.TextChanged().Attach(func() {
			if h := sd.edEvBlock.Handle(); h != 0 {
				win.InvalidateRect(h, nil, true)
				win.UpdateWindow(h)
			}
		})
		// 屏蔽路径提示行：下边距留白，避免 ScrollView 的横向滚动条紧贴/遮挡
		// 提示文字（提示是页内最后一行，滚动到底时贴滚动条）；整页说明左对齐直挂。
		st.lblEvBlockHint, _ = walk.NewLabel(evHost)
		st.lblEvBlockHint.SetText("路径包含任一屏蔽项（每行一个）的 Everything 结果不显示")
		sd.dlgLabels = append(sd.dlgLabels, st.lblEvBlockHint)

	case 1:
		// ---- 「搜索候补」分组（粗体分组标题，仿常规页「启动次数」）----
		rowSubHead, _ := walk.NewComposite(evHost)
		hbSH := walk.NewHBoxLayout()
		hbSH.SetMargins(walk.Margins{HNear: 8, VNear: 12, HFar: 8, VFar: 0})
		rowSubHead.SetLayout(hbSH)
		st.lSubHead, _ = walk.NewLabel(rowSubHead)
		st.lSubHead.SetText("搜索候补")
		if f, err := walk.NewFont("Microsoft YaHei UI", 9, walk.FontBold); err == nil {
			st.lSubHead.SetFont(f)
		}
		sd.dlgLabels = append(sd.dlgLabels, st.lSubHead)
		_, _ = walk.NewHSpacer(rowSubHead)

		// 「启用搜索候补」子开关：总开关开启时再控制候补是否生效（默认开启）。
		rowEvSub, _ := walk.NewComposite(evHost)
		hbEvS := walk.NewHBoxLayout()
		hbEvS.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowEvSub.SetLayout(hbEvS)
		st.cbEvSub, _ = walk.NewCheckBox(rowEvSub)
		st.cbEvSub.SetText("启用搜索候补")
		st.cbEvSub.SetChecked(cfg.EvSubEnabled)
		_, _ = walk.NewHSpacer(rowEvSub)

		// 阈值行：本地结果 <= N 条时触发候补（0 = 仅本地结果为空时）。
		rowEvTh, _ := walk.NewComposite(evHost)
		hbEvTh := walk.NewHBoxLayout()
		hbEvTh.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowEvTh.SetLayout(hbEvTh)
		st.lEvTh, _ = walk.NewLabel(rowEvTh)
		st.lEvTh.SetText("候补阈值")
		st.lEvTh.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
		sd.dlgLabels = append(sd.dlgLabels, st.lEvTh)
		boxEvTh, _ := walk.NewComposite(rowEvTh)
		hbNeTh := walk.NewHBoxLayout()
		boxEvTh.SetLayout(hbNeTh)
		boxEvTh.SetMinMaxSize(walk.Size{Width: 64, Height: 0}, walk.Size{Width: 64, Height: 0})
		st.spEvTh, _ = walk.NewNumberEdit(boxEvTh)
		st.spEvTh.SetRange(0, float64(maxEvThreshold))
		st.spEvTh.SetValue(float64(cfg.EvThreshold))
		sd.dlgNumberEdits = append(sd.dlgNumberEdits, st.spEvTh)
		// 数字输入框未聚焦时不应响应滚轮（下翻页面易误改值）；聚焦时才改值。
		subclassNumberEditWheelGate(st.spEvTh, svEv)
		st.spEvTh.ValueChanged().Attach(func() {
			sd.newEvThreshold = int(st.spEvTh.Value())
		})
		// 行尾 greedy spacer：空白留给右侧。
		_, _ = walk.NewHSpacer(rowEvTh)
		// 描述文字放输入框下方（用户选定），整页说明统一左对齐直挂。
		st.lblEvThDesc, _ = walk.NewLabel(evHost)
		st.lblEvThDesc.SetText("本地结果少于等于该值条时用 Everything 补充（0 = 仅空结果时）")
		sd.dlgLabels = append(sd.dlgLabels, st.lblEvThDesc)

		// 上限行：候补结果最多 N 条。
		rowEvMax, _ := walk.NewComposite(evHost)
		hbEvM := walk.NewHBoxLayout()
		hbEvM.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowEvMax.SetLayout(hbEvM)
		st.lEvMax, _ = walk.NewLabel(rowEvMax)
		st.lEvMax.SetText("结果上限")
		st.lEvMax.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
		sd.dlgLabels = append(sd.dlgLabels, st.lEvMax)
		boxEvMax, _ := walk.NewComposite(rowEvMax)
		hbNeMax := walk.NewHBoxLayout()
		boxEvMax.SetLayout(hbNeMax)
		boxEvMax.SetMinMaxSize(walk.Size{Width: 64, Height: 0}, walk.Size{Width: 64, Height: 0})
		st.spEvMax, _ = walk.NewNumberEdit(boxEvMax)
		st.spEvMax.SetRange(1, float64(maxEvMax))
		st.spEvMax.SetValue(float64(cfg.EvMax))
		sd.dlgNumberEdits = append(sd.dlgNumberEdits, st.spEvMax)
		subclassNumberEditWheelGate(st.spEvMax, svEv)
		st.spEvMax.ValueChanged().Attach(func() {
			sd.newEvMax = int(st.spEvMax.Value())
		})
		_, _ = walk.NewHSpacer(rowEvMax)
		// 描述文字放输入框下方（用户选定），整页说明统一左对齐直挂。
		st.lblEvMaxDesc, _ = walk.NewLabel(evHost)
		st.lblEvMaxDesc.SetText("候补结果最多条数")
		sd.dlgLabels = append(sd.dlgLabels, st.lblEvMaxDesc)

		// 扩展名行：候补搜索限定的扩展名（逗号/分号分隔，留空 = 不限定搜全部）。
		// 解析与规范化见 config 的 normalizeEvExts（确定时写回）。
		rowEvExts, _ := walk.NewComposite(evHost)
		hbEvX := walk.NewHBoxLayout()
		hbEvX.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowEvExts.SetLayout(hbEvX)
		st.lEvExts, _ = walk.NewLabel(rowEvExts)
		st.lEvExts.SetText("搜索扩展名")
		st.lEvExts.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
		sd.dlgLabels = append(sd.dlgLabels, st.lEvExts)
		sd.leEvExts, _ = walk.NewLineEdit(rowEvExts)
		sd.leEvExts.SetText(strings.Join(cfg.EvExts, ", "))
		// 行尾 greedy spacer：空白留给右侧。
		_, _ = walk.NewHSpacer(rowEvExts)
		// 描述文字放输入框下方（用户选定），整页说明统一左对齐直挂。
		st.lblEvExtsDesc, _ = walk.NewLabel(evHost)
		st.lblEvExtsDesc.SetText("逗号或分号分隔；留空 = 搜全部")
		sd.dlgLabels = append(sd.dlgLabels, st.lblEvExtsDesc)

	case 2:
		// ---- 「死链自动寻找」分组（粗体分组标题）----
		rowDeadHead, _ := walk.NewComposite(evHost)
		hbDH := walk.NewHBoxLayout()
		hbDH.SetMargins(walk.Margins{HNear: 8, VNear: 12, HFar: 8, VFar: 0})
		rowDeadHead.SetLayout(hbDH)
		st.lDeadHead, _ = walk.NewLabel(rowDeadHead)
		st.lDeadHead.SetText("死链自动寻找")
		if f, err := walk.NewFont("Microsoft YaHei UI", 9, walk.FontBold); err == nil {
			st.lDeadHead.SetFont(f)
		}
		sd.dlgLabels = append(sd.dlgLabels, st.lDeadHead)
		_, _ = walk.NewHSpacer(rowDeadHead)

		// 「启用死链自动寻找」开关：死链按钮点击后自动搜索同名程序弹窗选择（默认开启）。
		rowDead, _ := walk.NewComposite(evHost)
		hbDead := walk.NewHBoxLayout()
		hbDead.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowDead.SetLayout(hbDead)
		st.cbDead, _ = walk.NewCheckBox(rowDead)
		st.cbDead.SetText("启用死链自动寻找")
		st.cbDead.SetChecked(cfg.DeadFixEnabled)
		_, _ = walk.NewHSpacer(rowDead)

		// 死链说明行：描述模式行为。
		rowDeadHint, _ := walk.NewComposite(evHost)
		hbDeadH := walk.NewHBoxLayout()
		hbDeadH.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowDeadHint.SetLayout(hbDeadH)
		lblDeadHint, _ := walk.NewLabel(rowDeadHint)
		lblDeadHint.SetText("死链程序点击后自动搜索同名程序，弹窗选择新路径启动。")
		sd.dlgLabels = append(sd.dlgLabels, lblDeadHint)
		_, _ = walk.NewHSpacer(rowDeadHint)

		// 死链上限行：死链搜索结果最多 N 条。
		rowDeadMax, _ := walk.NewComposite(evHost)
		hbDM := walk.NewHBoxLayout()
		hbDM.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowDeadMax.SetLayout(hbDM)
		st.lDeadMax, _ = walk.NewLabel(rowDeadMax)
		st.lDeadMax.SetText("结果上限")
		st.lDeadMax.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
		sd.dlgLabels = append(sd.dlgLabels, st.lDeadMax)
		boxDeadMax, _ := walk.NewComposite(rowDeadMax)
		hbNeDM := walk.NewHBoxLayout()
		boxDeadMax.SetLayout(hbNeDM)
		boxDeadMax.SetMinMaxSize(walk.Size{Width: 64, Height: 0}, walk.Size{Width: 64, Height: 0})
		st.spDeadMax, _ = walk.NewNumberEdit(boxDeadMax)
		st.spDeadMax.SetRange(1, float64(maxDeadFixMax))
		st.spDeadMax.SetValue(float64(cfg.DeadFixMax))
		sd.dlgNumberEdits = append(sd.dlgNumberEdits, st.spDeadMax)
		subclassNumberEditWheelGate(st.spDeadMax, svEv)
		st.spDeadMax.ValueChanged().Attach(func() {
			sd.newDeadFixMax = int(st.spDeadMax.Value())
		})
		_, _ = walk.NewHSpacer(rowDeadMax)
		// 描述文字放输入框下方（用户选定），整页说明统一左对齐直挂。
		st.lblDeadMaxDesc, _ = walk.NewLabel(evHost)
		st.lblDeadMaxDesc.SetText("死链搜索结果最多条数")
		sd.dlgLabels = append(sd.dlgLabels, st.lblDeadMaxDesc)

		// 「继承参数/权限级别」行：ev 结果启动时继承原按钮「参数」与「权限级别」
		// （管理员/降权运行，用户选定，默认勾选）。
		rowDeadParam, _ := walk.NewComposite(evHost)
		hbDeadP := walk.NewHBoxLayout()
		hbDeadP.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowDeadParam.SetLayout(hbDeadP)
		st.cbDeadParam, _ = walk.NewCheckBox(rowDeadParam)
		st.cbDeadParam.SetText("启动时保留原按钮「参数」「权限级别」")
		st.cbDeadParam.SetChecked(cfg.DeadFixParam)
		// 行尾 greedy spacer：复选框独占一行时左对齐。
		_, _ = walk.NewHSpacer(rowDeadParam)

	case 3:
		// ---- 「仅Everything」分组（粗体分组标题）----
		// 独立开关（关闭后右键菜单不显示该项、快捷键不再生效）+ 独立结果上限与
		// 独立搜索扩展名（用户选定）；仅受总开关控制，不受「搜索候补」子开关影响。
		rowForceHead, _ := walk.NewComposite(evHost)
		hbFH := walk.NewHBoxLayout()
		hbFH.SetMargins(walk.Margins{HNear: 8, VNear: 12, HFar: 8, VFar: 0})
		rowForceHead.SetLayout(hbFH)
		st.lEvForceHead, _ = walk.NewLabel(rowForceHead)
		st.lEvForceHead.SetText("仅Everything")
		if f, err := walk.NewFont("Microsoft YaHei UI", 9, walk.FontBold); err == nil {
			st.lEvForceHead.SetFont(f)
		}
		sd.dlgLabels = append(sd.dlgLabels, st.lEvForceHead)
		_, _ = walk.NewHSpacer(rowForceHead)

		// 开关行：关闭后右键菜单不显示「仅Everything」项、快捷键不再生效
		// （设置页快捷键页对应槽位置灰）；关闭时若正处于该模式会立即退出
		// （gui.go 的 settingsHandler 处理，与总开关关闭同款）。
		// 跨页联动 / 同页置灰在收尾片统一绑定（见 case 4 的 applyEvForce）。
		rowForceEnable, _ := walk.NewComposite(evHost)
		hbFEn := walk.NewHBoxLayout()
		hbFEn.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowForceEnable.SetLayout(hbFEn)
		st.cbForceMode, _ = walk.NewCheckBox(rowForceEnable)
		st.cbForceMode.SetText("启用仅Everything模式")
		st.cbForceMode.SetChecked(cfg.EvForceModeEnabled)
		_, _ = walk.NewHSpacer(rowForceEnable)

		// 结果上限行：仅Everything下最多显示条数（独立于候补 EvMax，默认 50）。
		rowEvForceMax, _ := walk.NewComposite(evHost)
		hbEFM := walk.NewHBoxLayout()
		hbEFM.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowEvForceMax.SetLayout(hbEFM)
		st.lEvForceMax, _ = walk.NewLabel(rowEvForceMax)
		st.lEvForceMax.SetText("结果上限")
		st.lEvForceMax.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
		sd.dlgLabels = append(sd.dlgLabels, st.lEvForceMax)
		boxEvForceMax, _ := walk.NewComposite(rowEvForceMax)
		hbNeFM := walk.NewHBoxLayout()
		boxEvForceMax.SetLayout(hbNeFM)
		boxEvForceMax.SetMinMaxSize(walk.Size{Width: 64, Height: 0}, walk.Size{Width: 64, Height: 0})
		st.spEvForceMax, _ = walk.NewNumberEdit(boxEvForceMax)
		st.spEvForceMax.SetRange(1, float64(maxEvMax))
		st.spEvForceMax.SetValue(float64(cfg.EvForceMax))
		sd.dlgNumberEdits = append(sd.dlgNumberEdits, st.spEvForceMax)
		subclassNumberEditWheelGate(st.spEvForceMax, svEv)
		st.spEvForceMax.ValueChanged().Attach(func() {
			sd.newEvForceMax = int(st.spEvForceMax.Value())
		})
		_, _ = walk.NewHSpacer(rowEvForceMax)
		// 描述文字放输入框下方（用户选定），整页说明统一左对齐直挂。
		st.lblEvForceMaxDesc, _ = walk.NewLabel(evHost)
		st.lblEvForceMaxDesc.SetText("快捷键 / 右键菜单进入「仅Everything」时最多显示条数")
		sd.dlgLabels = append(sd.dlgLabels, st.lblEvForceMaxDesc)

		// 搜索扩展名行：仅Everything独立限定的扩展名（逗号/分号分隔，留空 =
		// 不限定搜全部）。不复用候补的 EvExts（用户选定），默认与候补一致（exe;lnk）。
		rowEvForceExts, _ := walk.NewComposite(evHost)
		hbEFX := walk.NewHBoxLayout()
		hbEFX.SetMargins(walk.Margins{HNear: 8, VNear: 4, HFar: 8, VFar: 0})
		rowEvForceExts.SetLayout(hbEFX)
		st.lEvForceExts, _ = walk.NewLabel(rowEvForceExts)
		st.lEvForceExts.SetText("搜索扩展名")
		st.lEvForceExts.SetMinMaxSize(walk.Size{Width: 72, Height: 0}, walk.Size{Width: 72, Height: 0})
		sd.dlgLabels = append(sd.dlgLabels, st.lEvForceExts)
		sd.leEvForceExts, _ = walk.NewLineEdit(rowEvForceExts)
		sd.leEvForceExts.SetText(strings.Join(cfg.EvForceExts, ", "))
		// 行尾 greedy spacer：空白留给右侧。
		_, _ = walk.NewHSpacer(rowEvForceExts)
		// 描述文字放输入框下方（用户选定），整页说明统一左对齐直挂。
		st.lblEvForceExtsDesc, _ = walk.NewLabel(evHost)
		st.lblEvForceExtsDesc.SetText("逗号或分号分隔，留空 = 搜全部")
		sd.dlgLabels = append(sd.dlgLabels, st.lblEvForceExtsDesc)

	case 4:
		// ---- 收尾：灰态联动（用户选定）+ 勾选框回调统一绑定 ----
		// 总开关取消 -> 整页所有选项置灰；总开关开启 -> 各分组由子开关独立控制，
		// 屏蔽路径（通用）不归属分组，总开关开启即可用。
		st.applyEvSub = func() {
			en := st.cbEvEnable.Checked() && st.cbEvSub.Checked()
			st.lEvTh.SetEnabled(en)
			st.spEvTh.SetEnabled(en)
			st.lEvMax.SetEnabled(en)
			st.spEvMax.SetEnabled(en)
			st.lEvExts.SetEnabled(en)
			sd.leEvExts.SetEnabled(en)
			st.lblEvThDesc.SetEnabled(en)
			st.lblEvMaxDesc.SetEnabled(en)
			st.lblEvExtsDesc.SetEnabled(en)
		}
		st.applyDead = func() {
			en := st.cbEvEnable.Checked() && st.cbDead.Checked()
			st.lDeadMax.SetEnabled(en)
			st.spDeadMax.SetEnabled(en)
			st.cbDeadParam.SetEnabled(en)
			st.lblDeadMaxDesc.SetEnabled(en)
		}
		st.applyEvForce = func() {
			en := st.cbEvEnable.Checked() && st.cbForceMode.Checked()
			st.lEvForceMax.SetEnabled(en)
			st.spEvForceMax.SetEnabled(en)
			st.lEvForceExts.SetEnabled(en)
			sd.leEvForceExts.SetEnabled(en)
			st.lblEvForceMaxDesc.SetEnabled(en)
			st.lblEvForceExtsDesc.SetEnabled(en)
		}
		st.applyEvEnabled = func() {
			en := st.cbEvEnable.Checked()
			// 总开关状态影响一切：子开关、分组控件、屏蔽路径、仅Everything。
			st.cbEvSub.SetEnabled(en)
			st.lSubHead.SetEnabled(en)
			st.cbDead.SetEnabled(en)
			st.lDeadHead.SetEnabled(en)
			sd.edEvBlock.SetEnabled(en)
			st.lEvBlock.SetEnabled(en)
			st.lblEvBlockHint.SetEnabled(en)
			st.lEvForceHead.SetEnabled(en)
			st.cbForceMode.SetEnabled(en) // 子开关自身也随总开关置灰（与 cbEvSub/cbDead 同款）
			st.cbEvTipMod.SetEnabled(en)
			st.cbEvTipCre.SetEnabled(en)
			st.cbEvTipSize.SetEnabled(en)
			// 条目颜色行随总开关置灰。
			st.lEvColor.SetEnabled(en)
			sd.leEvColor.SetEnabled(en)
			st.btnEvColorDef.SetEnabled(en)
			st.lblEvColorDesc.SetEnabled(en)
			st.applyEvSub()
			st.applyDead()
			st.applyEvForce()
		}
		st.cbEvEnable.CheckStateChanged().Attach(func() {
			if st.cbEvEnable.Checked() {
				// 勾选时校验 Everything 可用性（dll / 运行 / 1.5 版本，见
				// evCheckEnable）：任一不通过则自动取消勾选并弹窗提示。
				// 先回退勾选（触发下方 CheckStateChanged(false) 正常路径），
				// 再弹窗，避免弹窗期间勾选状态悬空。
				if err := evCheckEnable(); err != nil {
					st.cbEvEnable.SetChecked(false)
					walk.MsgBox(sd.dlg, "Everything 搜索不可用", err.Error(), walk.MsgBoxIconWarning)
					return
				}
			}
			sd.newEvEnabled = st.cbEvEnable.Checked()
			st.applyEvEnabled()
		})
		st.cbEvSub.CheckStateChanged().Attach(func() {
			sd.newEvSubEnabled = st.cbEvSub.Checked()
			st.applyEvSub()
		})
		st.cbDead.CheckStateChanged().Attach(func() {
			sd.newDeadFixEnabled = st.cbDead.Checked()
			st.applyDead()
		})
		st.cbForceMode.CheckStateChanged().Attach(func() {
			sd.newEvForceModeEnabled = st.cbForceMode.Checked()
			// 跨页联动：快捷键页「仅Everything」槽位随开关置灰/恢复（与运行级别
			// 槽的 i==11 置灰同款：label 与输入框同步，已保存的快捷键值照常显示灰色）。
			// 快捷键页懒加载：未切到过该页时 hotkeyFeatures 为 nil，
			// 先判长度再取槽位，避免越界 panic。
			if len(sd.hotkeyFeatures) > 14 && sd.hotkeyFeatures[14] != nil {
				sd.hotkeyFeatures[14].setEnabled(sd.newEvForceModeEnabled)
			}
			// 同页联动：本分组的结果上限 / 扩展名随开关置灰（见 applyEvForce）。
			st.applyEvForce()
		})
		// 打开对话框时按当前配置设置初始灰态（配置里保存过「关闭」时进入即置灰）。
		st.applyEvEnabled()
	}
	sd.evBuildStep++
	return sd.evBuildStep > 4
}

// finishEvBuild Everything 页全部片建完后收尾：套页面外观（字体 + 深浅主题）。
func (sd *settingsDialog) finishEvBuild() {
	sd.applyPageLook(sd.evHost)
	sd.builtEv = true
}
