package main

import (
	"os"
	"reflect"
	"testing"

	"claunch-search/libs/win"
)

// TestConfigSaveLoad_Topmost 验证记忆置顶相关字段 Save -> Load 往返一致。
func TestConfigSaveLoad_Topmost(t *testing.T) {
	dir := t.TempDir()
	cachedDataDir = dir
	defer func() { cachedDataDir = "" }()

	c := defaultConfig()
	c.RememberTopmost = true
	c.Topmost = true
	c.Save()

	got := LoadConfig()
	if !got.RememberTopmost {
		t.Errorf("RememberTopmost 往返不一致: got %v, want true", got.RememberTopmost)
	}
	if !got.Topmost {
		t.Errorf("Topmost 往返不一致: got %v, want true", got.Topmost)
	}
}

// TestConfigDefaults_Topmost 验证默认配置：记忆置顶选项默认关闭。
func TestConfigDefaults_Topmost(t *testing.T) {
	c := defaultConfig()
	if c.RememberTopmost {
		t.Error("RememberTopmost 默认应为 false")
	}
	if c.Topmost {
		t.Error("Topmost 默认应为 false")
	}
	if c.EscAction != escNone {
		t.Errorf("EscAction 默认应为 %d（无），got %d", escNone, c.EscAction)
	}
}

// TestConfigSaveLoad_EscAction 验证 ESC 行为字段 Save -> Load 往返一致。
func TestConfigSaveLoad_EscAction(t *testing.T) {
	dir := t.TempDir()
	cachedDataDir = dir
	defer func() { cachedDataDir = "" }()

	c := defaultConfig()
	c.EscAction = escClose
	c.Save()

	got := LoadConfig()
	if got.EscAction != escClose {
		t.Errorf("EscAction 往返不一致: got %d, want %d", got.EscAction, escClose)
	}
}

// TestConfigSaveLoad_WinPos 验证窗口打开位置字段 Save -> Load 往返一致，
// 以及模式下标越界时 normalize 回默认。坐标/偏移不做范围校验
// （由 windowPos 夹回所在屏工作区），负值应原样往返。
func TestConfigSaveLoad_WinPos(t *testing.T) {
	dir := t.TempDir()
	cachedDataDir = dir
	defer func() { cachedDataDir = "" }()

	c := defaultConfig()
	if c.WinPosMode != posLast {
		t.Errorf("WinPosMode 默认应为 %d（上个位置），got %d", posLast, c.WinPosMode)
	}
	if c.WinPosCursorDX != 0 || c.WinPosCursorDY != 0 {
		t.Errorf("WinPosCursorDX/DY 默认应为 (0,0)（光标居中），got (%d,%d)",
			c.WinPosCursorDX, c.WinPosCursorDY)
	}
	c.WinPosMode = posCursor
	c.WinPosCursorDX = -200 // 窗口中心在光标左上 200×100
	c.WinPosCursorDY = 100
	c.WinPosX = -1920 // 副屏在主屏左侧时为负
	c.WinPosY = 300
	c.Save()

	got := LoadConfig()
	if got.WinPosMode != posCursor {
		t.Errorf("WinPosMode 往返不一致: got %d, want %d", got.WinPosMode, posCursor)
	}
	if got.WinPosCursorDX != -200 || got.WinPosCursorDY != 100 {
		t.Errorf("WinPosCursorDX/DY 往返不一致: got (%d,%d), want (-200,100)",
			got.WinPosCursorDX, got.WinPosCursorDY)
	}
	if got.WinPosX != -1920 || got.WinPosY != 300 {
		t.Errorf("WinPosX/Y 往返不一致: got (%d,%d), want (-1920,300)", got.WinPosX, got.WinPosY)
	}

	// 模式越界回默认（上个位置）；偏移无范围校验，原样保留（越界由
	// windowPos 的光标所在屏工作区夹取兜底）。
	c2 := defaultConfig()
	c2.WinPosMode = 99
	c2.WinPosCursorDX = 99999
	c2.normalize()
	if c2.WinPosMode != posLast {
		t.Errorf("WinPosMode 越界应回 %d，got %d", posLast, c2.WinPosMode)
	}
	if c2.WinPosCursorDX != 99999 {
		t.Errorf("WinPosCursorDX 不应被 normalize 改写: got %d, want 99999", c2.WinPosCursorDX)
	}
}

// TestCursorOffsetPos 验证「光标周围」偏移计算（未夹屏）：窗口中心 =
// 光标 + (DX,DY)，(0,0)=光标居中；正值往右/下移、负值往左/上移。
// 光标 (1000,500)、窗口 400×300（旧版九预设的等价偏移见 config.go
// cursorOffsetPos 注释）。
func TestCursorOffsetPos(t *testing.T) {
	const cx, cy, w, h = 1000, 500, 400, 300
	cases := []struct {
		name         string
		dx, dy       int
		wantX, wantY int
	}{
		{"零偏移=光标居中（旧「中心」预设）", 0, 0, 800, 350},
		{"正值往右下移", 100, 50, 900, 400},
		{"负值往左上移", -200, -100, 600, 250},
		{"旧「右下角」预设等价 (w/2,h/2)", 200, 150, 1000, 500},
		{"旧「上方」预设等价 (0,-h/2)", 0, -150, 800, 200},
		{"旧「左上角」预设等价 (-w/2,-h/2)", -200, -150, 600, 200},
	}
	for _, c := range cases {
		gotX, gotY := cursorOffsetPos(cx, cy, w, h, c.dx, c.dy)
		if gotX != c.wantX || gotY != c.wantY {
			t.Errorf("%s: cursorOffsetPos(%d,%d,%dx%d,%d,%d) = (%d,%d), want (%d,%d)",
				c.name, cx, cy, w, h, c.dx, c.dy, gotX, gotY, c.wantX, c.wantY)
		}
	}
}

// TestMonitorDPIAt 验证光标所在屏 DPI 获取：主屏原点处 DPI ≥ 96（100%
// 缩放=96，更高缩放更大）。需真实显示器环境（Windows 桌面会话）。
func TestMonitorDPIAt(t *testing.T) {
	if _, _, ww, wh := workRectAt(0, 0); ww <= 0 || wh <= 0 {
		t.Skip("无显示器环境（GetMonitorInfo 失败），跳过")
	}
	if dpi := monitorDPIAt(0, 0); dpi < 96 {
		t.Errorf("主屏 DPI 应 ≥ 96，got %d", dpi)
	}
}

// TestDpiScaledOffset 验证逻辑像素偏移折算：dpi=96 时 1:1（与旧物理像素
// 行为一致）；常用缩放（125%=120、150%=144）倍率精确；负值同倍率反向。
func TestDpiScaledOffset(t *testing.T) {
	cases := []struct {
		v, dpi, want int
	}{
		{300, 96, 300},
		{300, 120, 375},
		{300, 144, 450},
		{-200, 144, -300},
		{0, 144, 0},
		{100, 150, 156}, // 156.25 → 就近取整 156
	}
	for _, c := range cases {
		if got := dpiScaledOffset(c.v, c.dpi); got != c.want {
			t.Errorf("dpiScaledOffset(%d,%d) = %d, want %d", c.v, c.dpi, got, c.want)
		}
	}
}

// TestClampIntoRect 验证窗口坐标夹取（「光标周围」偏移与指定坐标的共同
// 逻辑）：空间够时保持原位；越界时贴边；窗口比矩形还大时贴左上角。
func TestClampIntoRect(t *testing.T) {
	// 屏幕 1920×1080，窗口 400×300。
	const mx, my, mw, mh = 0, 0, 1920, 1080
	cases := []struct {
		name         string
		x, y, w, h   int
		wantX, wantY int
	}{
		{"完整容纳不动", 100, 100, 400, 300, 100, 100},
		{"右溢出贴右边", 1600, 100, 400, 300, 1520, 100},
		{"下溢出贴底边", 100, 900, 400, 300, 100, 780},
		{"左上负值贴左上", -50, -50, 400, 300, 0, 0},
		{"光标中心在角落", -200, -150, 400, 300, 0, 0},
		{"窗口比屏幕宽", 100, 100, 2000, 300, 0, 100},
		{"窗口比屏幕高", 100, 100, 400, 2000, 100, 0},
		{"窗口比屏幕大", 100, 100, 2000, 2000, 0, 0},
	}
	for _, c := range cases {
		gotX, gotY := clampIntoRect(mx, my, mw, mh, c.x, c.y, c.w, c.h)
		if gotX != c.wantX || gotY != c.wantY {
			t.Errorf("%s: clampIntoRect(%d,%d,%dx%d) = (%d,%d), want (%d,%d)",
				c.name, c.x, c.y, c.w, c.h, gotX, gotY, c.wantX, c.wantY)
		}
	}
	// 负原点屏幕（副屏在主屏左侧，-1920..0）：夹取按该屏幕坐标系。
	gotX, gotY := clampIntoRect(-1920, 0, 1920, 1080, -2500, 900, 400, 300)
	if gotX != -1920 || gotY != 780 {
		t.Errorf("负原点屏幕: got (%d,%d), want (-1920,780)", gotX, gotY)
	}
}

// TestWorkArea 验证工作区获取与主屏工作区居中：workRectAt(0,0) 给出的
// 主屏工作区非空、原点非负、不超主屏全屏（任务栏在任意边、任意尺寸，
// 均由系统 RcWork 动态扣除）；centerOfPrimaryWork 的窗口完整落在工作区
// 内、超大时贴工作区左上角。需真实显示器环境（Windows 桌面会话）。
func TestWorkArea(t *testing.T) {
	wx, wy, ww, wh := workRectAt(0, 0)
	if ww <= 0 || wh <= 0 {
		t.Skipf("无显示器环境（GetMonitorInfo 失败），跳过: (%d,%d,%d,%d)", wx, wy, ww, wh)
	}
	if wx < 0 || wy < 0 {
		t.Errorf("主屏工作区原点应为非负: got (%d,%d)", wx, wy)
	}
	if ww > int(win.GetSystemMetrics(win.SM_CXSCREEN)) ||
		wh > int(win.GetSystemMetrics(win.SM_CYSCREEN)) {
		t.Errorf("主屏工作区大于主屏全屏: work %dx%d", ww, wh)
	}
	x, y := centerOfPrimaryWork(400, 300)
	if x < wx || y < wy || x+400 > wx+ww || y+300 > wy+wh {
		t.Errorf("居中窗口超出主屏工作区: win(%d,%d), work(%d,%d %dx%d)",
			x, y, wx, wy, ww, wh)
	}
	x2, y2 := centerOfPrimaryWork(ww+1000, wh+1000)
	if x2 != wx || y2 != wy {
		t.Errorf("超大窗口应贴工作区左上角: got (%d,%d), want (%d,%d)", x2, y2, wx, wy)
	}
}

// TestConfigSaveLoad_EvForceMode 验证仅Everything相关字段
// （EvForceMax 结果上限、EvForceExts 独立扩展名、EvModeHotkeys 快捷键）Save -> Load 往返一致。
func TestConfigSaveLoad_EvForceMode(t *testing.T) {
	dir := t.TempDir()
	cachedDataDir = dir
	defer func() { cachedDataDir = "" }()

	c := defaultConfig()
	c.EvForceMax = 30
	c.EvForceExts = []string{"exe", "lnk", "bat"}
	c.EvModeHotkeys = HotkeySet{Hotkey{Mods: modControl | modShift, VK: uint16('E')}}
	c.Save()

	got := LoadConfig()
	if got.EvForceMax != 30 {
		t.Errorf("EvForceMax 往返不一致: got %d, want 30", got.EvForceMax)
	}
	if !reflect.DeepEqual(got.EvForceExts, []string{"exe", "lnk", "bat"}) {
		t.Errorf("EvForceExts 往返不一致: got %v", got.EvForceExts)
	}
	if !got.EvModeHotkeys.Contains(Hotkey{Mods: modControl | modShift, VK: uint16('E')}) {
		t.Errorf("EvModeHotkeys 往返不一致: got %+v", got.EvModeHotkeys)
	}
}

// TestConfigSaveLoad_ShowAllOnEmpty 验证「空输入框显示全部程序」字段 Save -> Load 往返一致。
func TestConfigSaveLoad_ShowAllOnEmpty(t *testing.T) {
	dir := t.TempDir()
	cachedDataDir = dir
	defer func() { cachedDataDir = "" }()

	c := defaultConfig()
	c.ShowAllOnEmpty = true
	c.Save()

	got := LoadConfig()
	if !got.ShowAllOnEmpty {
		t.Errorf("ShowAllOnEmpty 往返不一致: got %v, want true", got.ShowAllOnEmpty)
	}
}

// TestConfigDefaults_ShowAllOnEmpty 验证默认配置：空输入框显示空白（不展开全部程序）。
func TestConfigDefaults_ShowAllOnEmpty(t *testing.T) {
	c := defaultConfig()
	if c.ShowAllOnEmpty {
		t.Error("ShowAllOnEmpty 默认应为 false")
	}
}

// TestConfigSaveLoad_AltRows 验证「交错行颜色」字段 Save -> Load 往返一致。
func TestConfigSaveLoad_AltRows(t *testing.T) {
	dir := t.TempDir()
	cachedDataDir = dir
	defer func() { cachedDataDir = "" }()

	c := defaultConfig()
	c.AltRows = true
	c.Save()

	got := LoadConfig()
	if !got.AltRows {
		t.Errorf("AltRows 往返不一致: got %v, want true", got.AltRows)
	}
}

// TestConfigDefaults_AltRows 验证默认配置：交错行关闭（全部行同色）。
func TestConfigDefaults_AltRows(t *testing.T) {
	c := defaultConfig()
	if c.AltRows {
		t.Error("AltRows 默认应为 false")
	}
}

// TestConfigDefaults_EvForceMode 验证默认配置：仅Everything结果上限 50、
// 扩展名默认 exe;lnk、快捷键默认未设置（用户选定：默认快捷键为空）。
func TestConfigDefaults_EvForceMode(t *testing.T) {
	c := defaultConfig()
	if c.EvForceMax != defEvForceMax {
		t.Errorf("EvForceMax 默认应为 %d, got %d", defEvForceMax, c.EvForceMax)
	}
	if !reflect.DeepEqual(c.EvForceExts, []string{"exe", "lnk"}) {
		t.Errorf("EvForceExts 默认应为 exe;lnk, got %v", c.EvForceExts)
	}
	if c.EvModeHotkeys.Count() != 0 {
		t.Errorf("EvModeHotkeys 默认应为未设置, got %+v", c.EvModeHotkeys)
	}
}

// TestConfigDefaults_EvEnabled 验证 Everything 总开关默认关闭（用户选定：勾选时
// 才校验 dll/运行/版本，见 evCheckEnable）。
func TestConfigDefaults_EvEnabled(t *testing.T) {
	c := defaultConfig()
	if c.EvEnabled {
		t.Error("EvEnabled 默认应为 false")
	}
}

// TestConfigSaveLoad_EvTextColor 验证 Everything 条目颜色字段 Save -> Load 往返一致
// （存用户可见 RGB 序 0xRRGGBB，十六进制写盘）。
func TestConfigSaveLoad_EvTextColor(t *testing.T) {
	dir := t.TempDir()
	cachedDataDir = dir
	defer func() { cachedDataDir = "" }()

	c := defaultConfig()
	c.EvTextColor = 0x00AA22
	c.Save()

	got := LoadConfig()
	if got.EvTextColor != 0x00AA22 {
		t.Errorf("EvTextColor 往返不一致: got 0x%06X, want 0x00AA22", got.EvTextColor)
	}
}

// TestConfigDefaults_EvTextColor 验证默认配置：条目颜色为橙色 0xF45F01。
func TestConfigDefaults_EvTextColor(t *testing.T) {
	c := defaultConfig()
	if c.EvTextColor != defEvTextColor {
		t.Errorf("EvTextColor 默认应为 0x%06X, got 0x%06X", defEvTextColor, c.EvTextColor)
	}
}

// TestRGBToEvColor 验证用户序 RGB（0xRRGGBB）到 win32 COLORREF（0x00BBGGRR）的转换。
func TestRGBToEvColor(t *testing.T) {
	cases := []struct {
		rgb, want uint32
	}{
		{0xF45F01, 0x00015FF4}, // 默认橙
		{0x000000, 0x00000000},
		{0xFFFFFF, 0x00FFFFFF},
		{0x123456, 0x00563412},
		{0x00AA22, 0x0022AA00},
	}
	for _, c := range cases {
		if got := uint32(rgbToEvColor(c.rgb)); got != c.want {
			t.Errorf("rgbToEvColor(0x%06X) = 0x%08X, want 0x%08X", c.rgb, got, c.want)
		}
	}
}

// TestParseEvColor 验证设置页「条目颜色」输入解析：仅支持 6 位十六进制
// RRGGBB（大小写均可，容忍首尾空格）；其它一律返回 fallback（保持原值）。
func TestParseEvColor(t *testing.T) {
	cases := []struct {
		in       string
		want     uint32
		hasValue bool
	}{
		{"F45F01", 0xF45F01, true},
		{"f45f01", 0xF45F01, true},
		{"  F45F01  ", 0xF45F01, true},
		{"FFFFFF", 0xFFFFFF, true},
		{"000000", 0x000000, true},
		{"#F45F01", 0, false},  // 带 #：不支持
		{"0xF45F01", 0, false}, // 带 0x：不支持
		{"12345", 0, false},    // 不足 6 位
		{"1000000", 0, false},  // 超过 6 位
		{"red", 0, false},      // 非十六进制
		{"", 0, false},         // 空
	}
	for _, c := range cases {
		got := parseEvColor(c.in, 0x112233)
		if c.hasValue && got != c.want {
			t.Errorf("parseEvColor(%q) = 0x%06X, want 0x%06X", c.in, got, c.want)
		}
		if !c.hasValue && got != 0x112233 {
			t.Errorf("parseEvColor(%q) 应返回 fallback 0x112233, got 0x%06X", c.in, got)
		}
	}
}

// TestConfigLoad_LegacyHotkeyMigration 验证旧格式（每功能单个快捷键，Mods/VK
// 分两键）升级后自动迁移为「该功能第 1 个快捷键」，用户改过的快捷键不丢失。
func TestConfigLoad_LegacyHotkeyMigration(t *testing.T) {
	dir := t.TempDir()
	cachedDataDir = dir
	defer func() { cachedDataDir = "" }()

	// 旧格式：Num1 被用户改成 Ctrl+B（2:66），Parent=Ctrl+F1（2:112），
	// EvMode=Ctrl+Shift+E（3:69）。其余未写，保持默认。
	legacy := "[Hotkeys]\r\n" +
		"Num1Mods=2\r\nNum1VK=66\r\n" +
		"ParentMods=2\r\nParentVK=112\r\n" +
		"EvModeMods=6\r\nEvModeVK=69\r\n"
	if err := os.WriteFile(configPath(), []byte(legacy), 0644); err != nil {
		t.Fatalf("写旧格式配置失败: %v", err)
	}

	got := LoadConfig()
	// 被用户改过的 Num1 应迁移为 Ctrl+B（覆盖默认 Alt+1）。
	if got.NumHotkeys[0].Count() != 1 || !got.NumHotkeys[0].Contains(Hotkey{Mods: modControl, VK: uint16('B')}) {
		t.Errorf("旧格式 Num1(Ctrl+B) 未正确迁移: got %+v", got.NumHotkeys[0])
	}
	// 未写旧键的 Num2 应保持默认 Alt+2。
	if !got.NumHotkeys[1].Contains(Hotkey{Mods: modAlt, VK: uint16('2')}) {
		t.Errorf("Num2 应保持默认 Alt+2: got %+v", got.NumHotkeys[1])
	}
	if !got.ParentHotkeys.Contains(Hotkey{Mods: modControl, VK: uint16(win.VK_F1)}) {
		t.Errorf("旧格式 Parent(Ctrl+F1) 未迁移: got %+v", got.ParentHotkeys)
	}
	if !got.EvModeHotkeys.Contains(Hotkey{Mods: modControl | modShift, VK: uint16('E')}) {
		t.Errorf("旧格式 EvMode(Ctrl+Shift+E) 未迁移: got %+v", got.EvModeHotkeys)
	}
}

// TestConfigSaveLoad_MultiHotkeys 验证新格式「每功能多快捷键」Save -> Load 往返一致。
func TestConfigSaveLoad_MultiHotkeys(t *testing.T) {
	dir := t.TempDir()
	cachedDataDir = dir
	defer func() { cachedDataDir = "" }()

	c := defaultConfig()
	c.NumHotkeys[0] = HotkeySet{
		Hotkey{Mods: modAlt, VK: uint16('1')},
		Hotkey{Mods: modControl, VK: uint16('B')},
		Hotkey{Mods: 0, VK: uint16(win.VK_F3)},
	}
	c.ParentHotkeys = HotkeySet{
		Hotkey{Mods: modControl, VK: uint16(win.VK_F1)},
		Hotkey{Mods: modControl | modShift, VK: uint16('P')},
	}
	c.Save()

	got := LoadConfig()
	if got.NumHotkeys[0] != c.NumHotkeys[0] {
		t.Errorf("NumHotkeys[0] 多快捷键往返不一致: got %+v, want %+v", got.NumHotkeys[0], c.NumHotkeys[0])
	}
	if got.ParentHotkeys != c.ParentHotkeys {
		t.Errorf("ParentHotkeys 多快捷键往返不一致: got %+v, want %+v", got.ParentHotkeys, c.ParentHotkeys)
	}
}
