package main

import (
	"claunch-search/libs/walk"
)

type resultModel struct {
	walk.TableModelBase
	buttons []*Button
}

// setResultModel 重建结果列表模型，并立刻在【绘制之外】建立并安装 ImageList。
//
// 为什么必须显式建：walk 只在 LVN_GETDISPINFO（控件布局/绘制回调）里懒建
// ImageList 并 LVM_SETIMAGELIST，而该消息会让控件按新 ImageList 的单元格高度
// 重算行高——绘制中途改行高会留下「半旧半新」的行几何。SetModel 之后抢先建好
// （hIml != 0），懒建分支就不会在绘制中被触发。见 walk.EnsureImageList。
//
// 所有重建结果模型的地方都走本函数，不要再直接调用 tv.SetModel。
func setResultModel(model *resultModel) {
	if tv == nil {
		return
	}
	_ = tv.SetModel(model)
	_ = tv.EnsureImageList()
}

func (m *resultModel) RowCount() int { return len(m.buttons) }

func (m *resultModel) Value(row, col int) interface{} {
	b := m.buttons[row]
	switch col {
	case 0:
		// 序号：从 1 递增（快捷键「打开序号 N」按此序号取行）。仅喂给 walk 的
		// 默认绘制路径——「固定序号」关闭时显示序号由 drawNoCell 自绘；开启时
		// 数字画在列表外的盖板上（fixedno.go），本值不参与显示。
		return row + 1
	case 1:
		return b.Name
	case 2:
		// 提示信息：只显示 CLaunch 里填的备注（Tip）。
		// 提示信息为空就留空，不拿路径顶替——路径在悬停气泡里已经有了。
		return b.Tip
	}
	return ""
}

// Image 让 TableView 在第 1 列（名称列）绘制图标
// （模型实现 ImageProvider 后自动启用；渲染列由 walk.IconColumn 指定）。
// 位图按需懒创建并缓存在按钮上：重绘只涉及可见行，滚动时按需补建，
// 避免一次性创建全部位图（CreateDIBSection）阻塞主线程。
func (m *resultModel) Image(row int) interface{} {
	if row < 0 || row >= len(m.buttons) {
		return nil
	}
	b := m.buttons[row]
	if b == nil {
		return nil
	}
	if b.Bitmap == nil && b.IconImg != nil {
		if bmp, err := walk.NewBitmapFromImage(b.IconImg); err == nil {
			b.Bitmap = bmp
		}
	}
	return b.Bitmap
}
