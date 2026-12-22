package main

import (
	"fmt"
	"strings"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
)

// hotkeySlotRow 是一个功能里一个快捷键行的控件（只读输入框 + 删除按钮 + 加号按钮）。
type hotkeySlotRow struct {
	row    *walk.Composite    // 行容器（HBox）
	edit   *walk.LineEdit     // 只读，显示快捷键文本；点击后录入
	delBtn *walk.CustomWidget // 自绘红色 × 删除按钮（无按钮框）
	addBtn *walk.PushButton   // 追加新快捷键（仅最后一行显示）
}

// hotkeyFeature 是设置页「快捷键」页一个功能的多快捷键 UI 状态。
// 行采用懒创建：初始只建已有快捷键数量的行（或空功能 1 行占位），
// 点「+」时按需追加新行，避免 15 功能×5 行=75 个 Composite 一次性创建导致卡顿。
type hotkeyFeature struct {
	slot     int
	labelW   *walk.Label       // 功能名 Label
	host     walk.Container    // 父容器（用于懒创建行）
	get      func() *HotkeySet // 读写 sd.new* 字段
	rows     []*hotkeySlotRow  // 懒创建的行（len <= maxHotkeysPerSlot）
	pending  bool              // 已点「+」、出现待录空行
	disabled bool              // 整功能置灰
	sd       *settingsDialog   // 回引用（懒创建行时需要）
	slotName string            // 功能名（错误提示用）
}

func (f *hotkeyFeature) setEnabled(enabled bool) {
	f.disabled = !enabled
	f.refresh()
}

// ensureRows 确保 rows 至少有 n 个元素，不足则懒创建。
func (f *hotkeyFeature) ensureRows(n int) {
	for len(f.rows) < n && len(f.rows) < maxHotkeysPerSlot {
		i := len(f.rows)
		row := f.createRow(i)
		f.rows = append(f.rows, row)
	}
}

// createRow 创建第 i 行控件并绑定事件。
func (f *hotkeyFeature) createRow(i int) *hotkeySlotRow {
	row, _ := walk.NewComposite(f.host)
	hb := walk.NewHBoxLayout()
	hb.SetMargins(walk.Margins{HNear: 8, VNear: 1, HFar: 8, VFar: 0})
	// 间距收到 1px：删除 × 与输入框之间的空隙从默认 6px 缩到 1px，让 × 更贴
	// 近输入框（用户要求）；末尾 HSpacer 吸收多余空白，不影响布局。
	hb.SetSpacing(1)
	row.SetLayout(hb)

	edit, _ := walk.NewLineEdit(row)
	edit.SetReadOnly(true)
	// 输入框宽度 220→154（减少约 30%，用户要求）；只读框显示
	// "Ctrl+Shift+Alt+Win+D" 等文本，154px 足够容纳常见组合。
	fixedW := walk.Size{Width: 154, Height: 0}
	edit.SetMinMaxSize(fixedW, fixedW)

	// 删除按钮：自绘控件画纯红色 ×（无按钮框），点击即删除。
	// walk 的 PushButton 走视觉主题绘制，文字色无法改成红色（WM_CTLCOLORBTN
	// 对按钮文字无效，之前「关主题 + 改文字色」的办法在深/浅色下都不生效），
	// 所以用 CustomWidget 自绘：背景与行容器同色，中间画红色（禁用时灰色）×。
	var del *walk.CustomWidget
	del, _ = walk.NewCustomWidgetPixels(row, 0,
		func(canvas *walk.Canvas, updateBounds walk.Rectangle) error {
			// updateBounds 只是本次失效区域——滚动时是窄条，不是整个控件。
			// 若把 × 画在 updateBounds 中央，每滚一格都会在露出的条带中央
			// 再画一个 ×，与未重绘区残留的旧 × 叠加成无数残影。
			// 所以背景和 × 都用整个控件客户区定位（实际绘制仍受失效剪裁限制）。
			bounds := del.ClientBoundsPixels()
			if bounds.Width <= 0 || bounds.Height <= 0 {
				bounds = updateBounds
			}
			brush, err := walk.NewSolidColorBrush(themeFor(f.sd.newDark).WindowBG)
			if err != nil {
				return err
			}
			defer brush.Dispose()
			if err := canvas.FillRectanglePixels(brush, bounds); err != nil {
				return err
			}
			textColor := walk.RGB(220, 0, 0)
			if !del.Enabled() {
				textColor = walk.RGB(128, 128, 128)
			}
			// 红色 × 左对齐 + 2px 左内边距：把 × 往左贴，更靠近输入框
			// （用户要求）。控件宽度保持 16px，点击区域不受影响。
			textRect := bounds
			textRect.X += 2
			return canvas.DrawTextPixels("\u00D7", del.Font(), textColor, textRect,
				walk.TextLeft|walk.TextVCenter|walk.TextSingleLine)
		})
	// 删除按钮宽度 26→16：自绘 × 居中位置随宽度收窄继续左移，更贴近输入框
	// （用户要求）；16px 仍保留足够点击区域（配合 1px 行间距，× 与输入框
	// 净距约 5px）。
	del.SetMinMaxSize(walk.Size{Width: 16, Height: 0}, walk.Size{Width: 16, Height: 0})

	add, _ := walk.NewPushButton(row)
	add.SetText("+")
	add.SetMinMaxSize(walk.Size{Width: 26, Height: 0}, walk.Size{Width: 26, Height: 0})

	walk.NewHSpacer(row)

	r := &hotkeySlotRow{row: row, edit: edit, delBtn: del, addBtn: add}

	// 把新行登记进主题系统（formBGWndProc 子类化），使背景 / 文字 / 编辑框
	// 底色与首次构建的行一致。否则懒创建的新行 Composite 用 walk 默认的
	// COLOR_BTNFACE 灰擦背景，只读输入框也会被 walk 涂成灰底（点「+」新出的
	// 输入框灰背景的根因）。
	if sd := f.sd; sd != nil {
		th := themeFor(sd.newDark)
		setFormBackground(row.Handle(), th.WindowBG, true)
		if sd.newDark {
			setFormTextColor(row.Handle(), th.WindowFG)
		}
	}

	del.MouseDown().Attach(func(x, y int, button walk.MouseButton) {
		if button != walk.LeftButton {
			return
		}
		if i < f.get().Count() {
			f.get().RemoveAt(i)
		}
		f.pending = false
		f.refresh()
	})

	add.Clicked().Attach(func() {
		set := f.get()
		if set.Count() >= maxHotkeysPerSlot {
			walk.MsgBox(f.sd.dlg, "快捷键已满",
				fmt.Sprintf("「%s」最多设置 %d 个快捷键。", f.slotName, maxHotkeysPerSlot),
				walk.MsgBoxIconWarning)
			return
		}
		f.pending = true
		f.refresh()
		// 确保待录行已创建后设焦点
		f.ensureRows(set.Count() + 1)
		f.rows[set.Count()].edit.SetFocus()
	})

	return r
}

func (f *hotkeyFeature) refresh() {
	set := f.get()
	count := set.Count()
	total := count
	if f.pending {
		total = count + 1
	}
	if total == 0 {
		total = 1 // 空功能：一行占位保证「+」可点
	}
	if total > maxHotkeysPerSlot {
		total = maxHotkeysPerSlot
	}

	// 懒创建到 total 行
	f.ensureRows(total)

	enabled := !f.disabled
	for i := 0; i < len(f.rows); i++ {
		r := f.rows[i]
		if i < total {
			r.row.SetVisible(true)
			if i < count {
				r.edit.SetText(set.List()[i].Display())
			} else {
				r.edit.SetText("")
			}
		} else {
			r.row.SetVisible(false)
		}
		r.edit.SetEnabled(enabled)
		r.delBtn.SetEnabled(enabled)
		showAdd := enabled && !f.pending && count < maxHotkeysPerSlot && i == total-1
		r.addBtn.SetVisible(showAdd)
		r.addBtn.SetEnabled(enabled)
	}
	if f.labelW != nil {
		f.labelW.SetEnabled(enabled)
	}
}

func (f *hotkeyFeature) handleKey(row int, vk uint16, mods uint32) string {
	set := f.get()
	count := set.Count()
	if vk == uint16(win.VK_BACK) {
		if row < count {
			set.RemoveAt(row)
		}
		f.pending = false
		f.refresh()
		return ""
	}
	if mods == 0 && !isFunctionKey(vk) {
		return ""
	}
	h := Hotkey{Mods: mods, VK: vk}
	if row < count {
		(*set)[row] = h
		f.refresh()
		return ""
	}
	if !set.Add(h) {
		f.refresh()
		if set.Contains(h) {
			return "该快捷键已设置于此功能。"
		}
		return fmt.Sprintf("每个功能最多设置 %d 个快捷键。", maxHotkeysPerSlot)
	}
	f.pending = false
	f.refresh()
	return ""
}

// hotkeySlotCount 是快捷键页功能槽总数：0-9=序号1-10, 10=父文件夹, 11=运行级别,
// 12=复制名称, 13=复制描述, 14=仅Everything。每功能最多 maxHotkeysPerSlot 个快捷键。
const hotkeySlotCount = 15

// hotkeyBuildChunk 是快捷键页分片预构建每片构建的功能槽数（3 个 ≈ 1/5 页）。
const hotkeyBuildChunk = 3

// hotkeySlotName 返回功能槽的显示名。
func hotkeySlotName(slot int) string {
	switch {
	case slot < 10:
		return fmt.Sprintf("序号 %d", slot+1)
	case slot == 10:
		return "打开父文件夹"
	case slot == 11:
		return runLevelActionName()
	case slot == 12:
		return "复制名称"
	case slot == 13:
		return "复制描述"
	default:
		return "仅Everything"
	}
}

// hotkeySlotSet 返回功能槽对应的 HotkeySet 指针（读写 sd.new* 字段）。
func (sd *settingsDialog) hotkeySlotSet(slot int) *HotkeySet {
	switch {
	case slot < 10:
		return &sd.newNumHotkeys[slot]
	case slot == 10:
		return &sd.newParent
	case slot == 11:
		return &sd.newAdmin
	case slot == 12:
		return &sd.newCopyName
	case slot == 13:
		return &sd.newCopyTip
	default:
		return &sd.newEvMode
	}
}

// buildHotkeysChunk 分片构建「快捷键」页：每次最多建 n 个功能槽，返回是否已全部建完。
//
// 首次调用时初始化 hotkeyFeatures 并创建整页说明文字，之后从 hotkeyBuildNext
// 继续构建剩余槽位。分片而非一次性整页构建：整页建上百控件实测约 120ms，会冻结
// 消息循环（用户切页/交互时卡顿）；每片只建 3 个槽（约 25ms），穿插在消息循环
// 空闲时执行，单次阻塞可忽略。
func (sd *settingsDialog) buildHotkeysChunk(n int) bool {
	if sd.hotkeyFeatures == nil {
		sd.hotkeyFeatures = make([]*hotkeyFeature, hotkeySlotCount)
		// 说明文字（整页只建一次）。
		hint, _ := walk.NewLabel(sd.hotkeysHost)
		hint.SetText("快捷键必须包含 Ctrl / Win / Alt / Shift 至少一个修饰键（F1-24 功能键可单键）")
		sd.dlgLabels = append(sd.dlgLabels, hint)
	}
	end := sd.hotkeyBuildNext + n
	if end > hotkeySlotCount {
		end = hotkeySlotCount
	}
	for s := sd.hotkeyBuildNext; s < end; s++ {
		sd.buildHotkeySlot(s)
	}
	sd.hotkeyBuildNext = end
	return end >= hotkeySlotCount
}

// buildHotkeySlot 构建第 s 个功能槽的控件并绑定事件。
func (sd *settingsDialog) buildHotkeySlot(s int) {
	// 每个功能一个独立 VBox 容器：headRow 与所有行都放进它，
	// 这样点「+」新增的行会插到「当前功能内部、已有行下方」，
	// 而不是整页最底部（之前所有功能共用 hotkeysHost 导致新行被追加到末尾）。
	feat, _ := walk.NewComposite(sd.hotkeysHost)
	fv := walk.NewVBoxLayout()
	fv.SetMargins(walk.Margins{HNear: 0, VNear: 0, HFar: 0, VFar: 0})
	fv.SetSpacing(0)
	feat.SetLayout(fv)
	f := &hotkeyFeature{
		slot:     s,
		host:     feat,
		get:      func() *HotkeySet { return sd.hotkeySlotSet(s) },
		sd:       sd,
		slotName: hotkeySlotName(s),
		rows:     make([]*hotkeySlotRow, 0, 1),
	}
	sd.hotkeyFeatures[s] = f

	// 功能名行：Label + HSpacer 左对齐。
	headRow, _ := walk.NewComposite(feat)
	hbHead := walk.NewHBoxLayout()
	hbHead.SetMargins(walk.Margins{HNear: 8, VNear: 3, HFar: 8, VFar: 0})
	headRow.SetLayout(hbHead)
	l, _ := walk.NewLabel(headRow)
	l.SetText(hotkeySlotName(s))
	l.SetMinMaxSize(walk.Size{Width: 130, Height: 0}, walk.Size{Width: 130, Height: 0})
	walk.NewHSpacer(headRow) // 推挤 Label 左对齐
	sd.dlgLabels = append(sd.dlgLabels, l)
	f.labelW = l

	if s == 11 && !runLevelEnabled() {
		f.disabled = true
	}
	if s == 14 && !sd.newEvForceModeEnabled {
		f.disabled = true
	}
	f.refresh() // 触发懒创建首行
}

// finishHotkeysBuild 快捷键页全部槽位构建完成后收尾：安装录入钩子 + 套页面外观。
// 钩子只装一次（capture 非空即跳过），页面外观只在整页建完后套一次（避免分片
// 中间状态被主题遍历）。
func (sd *settingsDialog) finishHotkeysBuild() {
	if sd.capture == nil {
		// 低级键盘钩子。onKey：录入完成回调；onPreview：修饰键实时预览回调。
		sd.capture = beginHotkeyCapture(
			func(vk uint16, mods uint32) {
				focus := win.GetFocus()
				for _, f := range sd.hotkeyFeatures {
					for i, r := range f.rows {
						if r.edit.Handle() == focus {
							if msg := f.handleKey(i, vk, mods); msg != "" {
								walk.MsgBox(sd.dlg, "快捷键", msg, walk.MsgBoxIconWarning)
							}
							return
						}
					}
				}
			},
			func(mods uint32) {
				focus := win.GetFocus()
				for _, f := range sd.hotkeyFeatures {
					for i, r := range f.rows {
						if r.edit.Handle() == focus {
							f.updatePreview(i, mods)
							return
						}
					}
				}
				// 焦点已不在快捷键输入框（按住修饰键期间点走了）：清残留预览。
				if mods == 0 {
					sd.clearHotkeyPreviews()
				}
			},
		)
	}
	sd.applyPageLook(sd.hotkeysHost)
	sd.builtHotkeys = true
}

// updatePreview 根据当前修饰键掩码实时刷新第 i 行输入框的预览文本。
// 修饰键非 0 时拼 "Ctrl+Shift+Alt+Win+" 形式前缀（固定顺序，与 Display 一致）；
// 修饰键全松开（mods==0）时恢复该行已录入的快捷键文本（待录行则清空）。
// 在低级键盘钩子回调里同步调用、直接更新控件，无可感知延迟。
func (f *hotkeyFeature) updatePreview(i int, mods uint32) {
	if i < 0 || i >= len(f.rows) {
		return
	}
	r := f.rows[i]
	if mods == 0 {
		if i < f.get().Count() {
			r.edit.SetText(f.get().List()[i].Display())
		} else {
			r.edit.SetText("")
		}
		return
	}
	// 固定顺序：Ctrl + Shift + Alt + Win（与 Hotkey.Display 一致）。
	var parts []string
	if mods&modControl != 0 {
		parts = append(parts, "Ctrl")
	}
	if mods&modShift != 0 {
		parts = append(parts, "Shift")
	}
	if mods&modAlt != 0 {
		parts = append(parts, "Alt")
	}
	if mods&modWin != 0 {
		parts = append(parts, "Win")
	}
	r.edit.SetText(strings.Join(parts, "+") + "+")
}

// clearHotkeyPreviews 清理所有行残留的预览文本。预览文本以「+」结尾，
// 与已录入的 "Ctrl+A" 类文本天然区分，不会误清已保存的快捷键。
func (sd *settingsDialog) clearHotkeyPreviews() {
	for _, f := range sd.hotkeyFeatures {
		if f == nil {
			continue
		}
		for i, r := range f.rows {
			if !strings.HasSuffix(r.edit.Text(), "+") {
				continue
			}
			if i < f.get().Count() {
				r.edit.SetText(f.get().List()[i].Display())
			} else {
				r.edit.SetText("")
			}
		}
	}
}

// buildHotkeys 同步构建整个「快捷键」页：分片预构建尚未完成就切到该页时的回退
// 路径（setupLazyLoading 一次性建完剩余槽位并收尾）。
func (sd *settingsDialog) buildHotkeys() {
	sd.buildHotkeysChunk(hotkeySlotCount)
	sd.finishHotkeysBuild()
}
