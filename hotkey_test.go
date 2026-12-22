package main

import (
	"testing"

	"claunch-search/libs/win"
)

// 构造不带任何热键的配置（defaultConfig 自带 Alt+1..Alt+10，测试需要干净底子）。
func emptyHotkeyConfig() *Config {
	c := defaultConfig()
	for i := range c.NumHotkeys {
		c.NumHotkeys[i] = HotkeySet{}
	}
	c.ParentHotkeys = HotkeySet{}
	c.RunLevelHotkeys = HotkeySet{}
	return c
}

// 构造带一个数字热键的配置。
func cfgWithNumHotkey(h Hotkey) *Config {
	c := emptyHotkeyConfig()
	c.NumHotkeys[0] = HotkeySet{h}
	return c
}

// matchHotkeyID：Alt+1 命中序号 1
func TestMatchHotkeyID_NumHit(t *testing.T) {
	cfg := cfgWithNumHotkey(Hotkey{Mods: modAlt, VK: uint16('1')})
	if got := matchHotkeyID(cfg, uint16('1'), modAlt); got != hotkeyIDNumBase {
		t.Fatalf("Alt+1 应命中 id %d, got %d", hotkeyIDNumBase, got)
	}
}

// matchHotkeyID：修饰键组合不一致不命中
func TestMatchHotkeyID_ModMismatch(t *testing.T) {
	cfg := cfgWithNumHotkey(Hotkey{Mods: modAlt, VK: uint16('1')})
	if got := matchHotkeyID(cfg, uint16('1'), modControl); got != 0 {
		t.Fatalf("Ctrl+1 不应命中 Alt+1 配置, got %d", got)
	}
}

// matchHotkeyID：键码不一致不命中；未设置的槽位跳过
func TestMatchHotkeyID_VKMismatch(t *testing.T) {
	cfg := cfgWithNumHotkey(Hotkey{Mods: modAlt, VK: uint16('1')})
	if got := matchHotkeyID(cfg, uint16('2'), modAlt); got != 0 {
		t.Fatalf("Alt+2 不应命中 Alt+1 配置, got %d", got)
	}
}

// matchHotkeyID：父文件夹 / 管理员热键的 id
func TestMatchHotkeyID_ParentAndAdmin(t *testing.T) {
	cfg := emptyHotkeyConfig()
	cfg.ParentHotkeys = HotkeySet{Hotkey{Mods: modControl, VK: uint16(win.VK_F1)}}
	cfg.RunLevelHotkeys = HotkeySet{Hotkey{Mods: modControl, VK: uint16(win.VK_F2)}}
	if got := matchHotkeyID(cfg, uint16(win.VK_F1), modControl); got != hotkeyIDParent {
		t.Fatalf("父文件夹热键应命中 id %d, got %d", hotkeyIDParent, got)
	}
	if got := matchHotkeyID(cfg, uint16(win.VK_F2), modControl); got != hotkeyIDAdmin {
		t.Fatalf("管理员热键应命中 id %d, got %d", hotkeyIDAdmin, got)
	}
}

// matchHotkeyID：nil 配置不 panic，返回 0
func TestMatchHotkeyID_NilCfg(t *testing.T) {
	if got := matchHotkeyID(nil, uint16('1'), modAlt); got != 0 {
		t.Fatalf("nil 配置应返回 0, got %d", got)
	}
}

// matchHotkeyID：仅Everything热键的 id
func TestMatchHotkeyID_EvMode(t *testing.T) {
	cfg := emptyHotkeyConfig()
	cfg.EvModeHotkeys = HotkeySet{Hotkey{Mods: modControl | modShift, VK: uint16('E')}}
	if got := matchHotkeyID(cfg, uint16('E'), modControl|modShift); got != hotkeyIDEvMode {
		t.Fatalf("仅Everything热键应命中 id %d, got %d", hotkeyIDEvMode, got)
	}
	// 修饰键不一致不命中
	if got := matchHotkeyID(cfg, uint16('E'), modAlt); got != 0 {
		t.Fatalf("Alt+E 不应命中 Ctrl+Shift+E 配置, got %d", got)
	}
}

// matchHotkeyID：复制名称 / 复制描述热键的 id（含 F 区单键：Mods=0 精确匹配）
func TestMatchHotkeyID_CopyNameAndTip(t *testing.T) {
	cfg := emptyHotkeyConfig()
	cfg.CopyNameHotkeys = HotkeySet{Hotkey{Mods: modControl, VK: uint16(win.VK_F5)}}
	cfg.CopyTipHotkeys = HotkeySet{Hotkey{Mods: 0, VK: uint16(win.VK_F6)}} // F 区单键
	if got := matchHotkeyID(cfg, uint16(win.VK_F5), modControl); got != hotkeyIDCopyName {
		t.Fatalf("复制名称热键应命中 id %d, got %d", hotkeyIDCopyName, got)
	}
	if got := matchHotkeyID(cfg, uint16(win.VK_F6), 0); got != hotkeyIDCopyTip {
		t.Fatalf("复制描述（F6 单键）应命中 id %d, got %d", hotkeyIDCopyTip, got)
	}
	// F 单键带修饰键时不命中（Mods 精确匹配）
	if got := matchHotkeyID(cfg, uint16(win.VK_F6), modAlt); got != 0 {
		t.Fatalf("Alt+F6 不应命中 F6 单键配置, got %d", got)
	}
}

// matchHotkeyID：一个功能多个快捷键均命中（顺序无关）
func TestMatchHotkeyID_MultiHotkeys(t *testing.T) {
	cfg := emptyHotkeyConfig()
	cfg.NumHotkeys[0] = HotkeySet{
		Hotkey{Mods: modAlt, VK: uint16('1')},
		Hotkey{Mods: modControl, VK: uint16('A')},
		Hotkey{Mods: 0, VK: uint16(win.VK_F3)},
	}
	if got := matchHotkeyID(cfg, uint16('1'), modAlt); got != hotkeyIDNumBase {
		t.Fatalf("Alt+1 应命中序号 1, got %d", got)
	}
	if got := matchHotkeyID(cfg, uint16('A'), modControl); got != hotkeyIDNumBase {
		t.Fatalf("Ctrl+A 应命中序号 1, got %d", got)
	}
	if got := matchHotkeyID(cfg, uint16(win.VK_F3), 0); got != hotkeyIDNumBase {
		t.Fatalf("F3 单键应命中序号 1, got %d", got)
	}
}

// isFunctionKey：F 区（0x70-F1 .. 0x87-F24）边界
func TestIsFunctionKey(t *testing.T) {
	cases := map[uint16]bool{
		0x6F:                  false, // F1 前一键
		vkF1:                  true,
		0x7B:                  true, // F12
		vkF24:                 true,
		0x88:                  false, // F24 后一键
		0x41:                  false, // 'A'
		uint16(win.VK_ESCAPE): false,
	}
	for vk, want := range cases {
		if got := isFunctionKey(vk); got != want {
			t.Fatalf("isFunctionKey(%#x) = %v, want %v", vk, got, want)
		}
	}
}

// Display：F 区单键可显示；无修饰键的非 F 键仍视为无效返回空串
func TestHotkeyDisplay_FunctionKey(t *testing.T) {
	cases := map[Hotkey]string{
		{Mods: 0, VK: uint16(win.VK_F1)}:      "F1",
		{Mods: 0, VK: 0x7B}:                   "F12",
		{Mods: 0, VK: 0x41}:                   "", // 无修饰键的普通键（'A'）：无效
		{Mods: 0, VK: 0}:                      "", // 未设置
		{Mods: modAlt, VK: uint16(win.VK_F5)}: "Alt+F5",
		{Mods: modControl, VK: 0x41}:          "Ctrl+A",
	}
	for h, want := range cases {
		if got := h.Display(); got != want {
			t.Fatalf("Display(%+v) = %q, want %q", h, got, want)
		}
	}
}

// HotkeySet：Add / Count / RemoveAt / Contains 与上限、删除任意位置。
func TestHotkeySet_AddRemoveLimit(t *testing.T) {
	var s HotkeySet
	for i := 0; i < maxHotkeysPerSlot; i++ {
		if !s.Add(Hotkey{Mods: modAlt, VK: uint16('0' + i)}) {
			t.Fatalf("第 %d 个快捷键应添加成功", i+1)
		}
	}
	if s.Count() != maxHotkeysPerSlot {
		t.Fatalf("Count 应为 %d, got %d", maxHotkeysPerSlot, s.Count())
	}
	if s.Add(Hotkey{Mods: modAlt, VK: uint16('9')}) {
		t.Fatal("第 6 个快捷键应添加失败（上限 5）")
	}
	if s.Add(Hotkey{Mods: modAlt, VK: uint16('0')}) {
		t.Fatal("重复快捷键应添加失败")
	}
	// 删除中间一个（第 2 个，idx=1），后续前移，顺序无关
	s.RemoveAt(1)
	if s.Count() != maxHotkeysPerSlot-1 {
		t.Fatalf("删除后 Count 应为 %d, got %d", maxHotkeysPerSlot-1, s.Count())
	}
	if !s.Contains(Hotkey{Mods: modAlt, VK: uint16('0')}) {
		t.Fatal("删除中间项后首项应保留")
	}
	if s.Contains(Hotkey{Mods: modAlt, VK: uint16('1')}) {
		t.Fatal("被删除的快捷键不应再命中")
	}
	if !s.Add(Hotkey{Mods: modAlt, VK: uint16('8')}) {
		t.Fatal("删除后应能再加回一个")
	}
	if s.Count() != maxHotkeysPerSlot {
		t.Fatalf("加回后 Count 应为 %d, got %d", maxHotkeysPerSlot, s.Count())
	}
}

// HotkeySet：encode / parseHotkeySet 往返一致。
func TestHotkeySet_EncodeParse(t *testing.T) {
	var s HotkeySet
	s.Add(Hotkey{Mods: modAlt, VK: uint16('1')})
	s.Add(Hotkey{Mods: modControl | modShift, VK: uint16('E')})
	s.Add(Hotkey{Mods: 0, VK: uint16(win.VK_F3)})
	got := parseHotkeySet(s.encode())
	if got != s {
		t.Fatalf("encode/parse 往返不一致: %q -> %+v, want %+v", s.encode(), got, s)
	}
}

// HotkeySet：Display 逗号连接。
func TestHotkeySet_Display(t *testing.T) {
	var s HotkeySet
	if got := s.Display(); got != "" {
		t.Fatalf("空集合 Display 应为空, got %q", got)
	}
	s.Add(Hotkey{Mods: modAlt, VK: uint16('1')})
	s.Add(Hotkey{Mods: modControl, VK: uint16('A')})
	if got := s.Display(); got != "Alt+1, Ctrl+A" {
		t.Fatalf("Display 逗号连接错误, got %q", got)
	}
}
