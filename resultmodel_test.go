package main

import (
	"image"
	"testing"

	"claunch-search/libs/walk"
)

// TestResultModelImageLazy 验证图标位图按需懒建：Image() 首次调用创建 Bitmap 并
// 缓存到按钮上，再次调用复用同一指针；无 IconImg 时返回 nil 且不 panic。
func TestResultModelImageLazy(t *testing.T) {
	b := &Button{Index: 0, IconImg: image.NewRGBA(image.Rect(0, 0, 32, 32))}
	m := &resultModel{buttons: []*Button{b}}

	got := m.Image(0)
	if got == nil {
		t.Fatal("有 IconImg 时应创建 Bitmap")
	}
	bmp, ok := got.(*walk.Bitmap)
	if !ok {
		t.Fatalf("Image() 应返回 *walk.Bitmap，实际 %T", got)
	}
	if m.Image(0) != bmp {
		t.Error("第二次调用应复用同一 Bitmap 指针")
	}
	if b.Bitmap != bmp {
		t.Error("Bitmap 应缓存到按钮上")
	}
	bmp.Dispose() // 释放测试创建的 GDI 位图

	// 无 IconImg：返回 typed-nil 位图（接口里带类型信息，与既有行为一致，
	// walk 内部安全处理），不 panic
	b2 := &Button{Index: 1}
	m2 := &resultModel{buttons: []*Button{b2}}
	if got := m2.Image(0); got != nil {
		if bmp, ok := got.(*walk.Bitmap); ok && bmp != nil {
			t.Errorf("无 IconImg 时应返回 nil 位图，实际 %v", bmp)
		}
	}
}
