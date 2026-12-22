package main

import "testing"

// TestFontFaceWeight 验证字体名 → GDI 真实字重（使用 Windows 自带字体）：
// 常规体为 400，带 Bold 后缀的粗体字面为 700。
func TestFontFaceWeight(t *testing.T) {
	if w := fontFaceWeight("Microsoft YaHei UI"); w != 400 {
		t.Errorf("YaHei UI 常规字重: got %d, want 400", w)
	}
	if w := fontFaceWeight("Microsoft YaHei UI Bold"); w != 700 {
		t.Errorf("YaHei UI Bold 字重: got %d, want 700", w)
	}

	// 未安装的字体：0（调用方走 FW_NORMAL 兜底）
	if w := fontFaceWeight("NoSuchFontXYZ"); w != 0 {
		t.Errorf("未安装字体: got %d, want 0", w)
	}
	if w := fontFaceWeight(""); w != 0 {
		t.Errorf("空名: got %d, want 0", w)
	}
}
