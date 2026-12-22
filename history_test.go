package main

// 搜索历史功能测试：去重置顶、上限裁剪、特殊查询过滤、开关、配置往返。

import (
	"fmt"
	"testing"
)

// pushSearchHistory：基本顺序（新记录在最前）
func TestPushSearchHistory_Basic(t *testing.T) {
	got := pushSearchHistory(nil, "a")
	got = pushSearchHistory(got, "b")
	got = pushSearchHistory(got, "c")
	want := []string{"c", "b", "a"}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d (%v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

// pushSearchHistory：重复词去重置顶（大小写不敏感）
func TestPushSearchHistory_Dedup(t *testing.T) {
	got := pushSearchHistory(nil, "Chrome")
	got = pushSearchHistory(got, "VS Code")
	got = pushSearchHistory(got, "chrome") // 同词（不同大小写）：删除旧位置、置顶
	want := []string{"chrome", "VS Code"}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d (%v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

// pushSearchHistory：超过 50 条删最旧的
func TestPushSearchHistory_Cap50(t *testing.T) {
	var got []string
	for i := 0; i < 55; i++ {
		got = pushSearchHistory(got, fmt.Sprintf("词%d", i)) // 55 个互不相同的词
	}
	if len(got) != maxSearchHistory {
		t.Fatalf("len = %d, want %d", len(got), maxSearchHistory)
	}
	// 最新 = 词54；最旧的 5 条（词0-词4）被删，最旧保留 = 词5
	if got[0] != "词54" || got[len(got)-1] != "词5" {
		t.Fatalf("首尾 = %q..%q, want 词54..词5", got[0], got[len(got)-1])
	}
}

// isSpecialQuery：* / ?* / !?* 是特殊查询，其余不是
func TestIsSpecialQuery(t *testing.T) {
	cases := map[string]bool{
		"*":       true,
		"?*":      true,
		"!?*":     true,
		"chrome":  false,
		"*a":      false, // 通配符中间态不是特殊命令
		"":        false,
	}
	for q, want := range cases {
		if got := isSpecialQuery(q); got != want {
			t.Fatalf("isSpecialQuery(%q) = %v, want %v", q, got, want)
		}
	}
}

// addSearchHistory：开关关闭 / 空串 / 特殊查询不记录
func TestAddSearchHistory_Filters(t *testing.T) {
	dir := t.TempDir()
	cachedDataDir = dir
	defer func() { cachedDataDir = "" }()

	cfg := defaultConfig()
	// 空串不记录
	addSearchHistory(cfg, "   ")
	if len(cfg.SearchHistory) != 0 {
		t.Fatalf("空串不应记录, got %v", cfg.SearchHistory)
	}
	// 特殊查询不记录
	addSearchHistory(cfg, "*")
	addSearchHistory(cfg, "?*")
	if len(cfg.SearchHistory) != 0 {
		t.Fatalf("特殊查询不应记录, got %v", cfg.SearchHistory)
	}
	// 普通词记录（且已落盘：加载回读一致）
	addSearchHistory(cfg, "chrome")
	if len(cfg.SearchHistory) != 1 || cfg.SearchHistory[0] != "chrome" {
		t.Fatalf("应记录 chrome, got %v", cfg.SearchHistory)
	}
	// 开关关闭不记录（已有数据保留）
	cfg.SearchHistoryEnabled = false
	addSearchHistory(cfg, "VS Code")
	if len(cfg.SearchHistory) != 1 || cfg.SearchHistory[0] != "chrome" {
		t.Fatalf("关闭后不应记录且数据保留, got %v", cfg.SearchHistory)
	}
}

// 配置 Save -> Load 往返：开关与历史列表一致
func TestConfigSaveLoad_History(t *testing.T) {
	dir := t.TempDir()
	cachedDataDir = dir
	defer func() { cachedDataDir = "" }()

	c := defaultConfig()
	c.SearchHistory = []string{"最近", "较早的搜索", "最早"}
	c.Save()

	got := LoadConfig()
	if !got.SearchHistoryEnabled {
		t.Error("SearchHistoryEnabled 往返后应为 true（默认开启）")
	}
	if len(got.SearchHistory) != 3 {
		t.Fatalf("历史条数 = %d, want 3 (%v)", len(got.SearchHistory), got.SearchHistory)
	}
	for i, want := range []string{"最近", "较早的搜索", "最早"} {
		if got.SearchHistory[i] != want {
			t.Fatalf("History%d = %q, want %q", i+1, got.SearchHistory[i], want)
		}
	}

	// 关闭开关往返
	c2 := defaultConfig()
	c2.SearchHistoryEnabled = false
	c2.Save()
	if got := LoadConfig(); got.SearchHistoryEnabled {
		t.Error("关闭开关后往返应为 false")
	}
}

// removeSearchHistory / clearSearchHistory：删除与清空落盘
func TestHistoryRemoveClear(t *testing.T) {
	dir := t.TempDir()
	cachedDataDir = dir
	defer func() { cachedDataDir = "" }()

	cfg := defaultConfig()
	cfg.SearchHistory = []string{"a", "b", "c"}
	cfg.Save()

	removeSearchHistory(cfg, 1) // 删 "b"
	if len(cfg.SearchHistory) != 2 || cfg.SearchHistory[0] != "a" || cfg.SearchHistory[1] != "c" {
		t.Fatalf("删除后 = %v, want [a c]", cfg.SearchHistory)
	}
	got := LoadConfig()
	if len(got.SearchHistory) != 2 {
		t.Fatalf("删除未落盘: %v", got.SearchHistory)
	}
	// 越界删除不 panic、不清数据
	removeSearchHistory(cfg, 99)
	if len(cfg.SearchHistory) != 2 {
		t.Fatalf("越界删除不应改变数据: %v", cfg.SearchHistory)
	}

	clearSearchHistory(cfg)
	if len(cfg.SearchHistory) != 0 {
		t.Fatalf("清空后应无数据: %v", cfg.SearchHistory)
	}
	if got := LoadConfig(); len(got.SearchHistory) != 0 {
		t.Fatalf("清空未落盘: %v", got.SearchHistory)
	}
}
