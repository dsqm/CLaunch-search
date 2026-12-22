package main

// 安全加固相关回归测试：不改变功能，只锁定「恶意/损坏输入必须安全失败」。

import (
	"strings"
	"testing"
)

// ---- decodePinyinBin：表头计数上限，防启动 OOM ----

func TestDecodePinyinBin_CountCap(t *testing.T) {
	// 超大 count：直接拒绝（旧实现会 make(map, 0xFFFFFFFF) 预分配巨量桶 OOM）
	data := append([]byte(pinyinBinMagic), 0xFF, 0xFF, 0xFF, 0xFF)
	if m, ok := decodePinyinBin(data); ok {
		t.Fatalf("count=0xFFFFFFFF: want fail, got map with %d entries", len(m))
	}
	// count 合法上限内但数据不足以容纳（每项至少 6 字节）
	data = append([]byte(pinyinBinMagic), 0xFF, 0xFF, 0x00, 0x00)
	if _, ok := decodePinyinBin(data); ok {
		t.Fatal("count=0xFFFF with empty body: want fail")
	}
	// count=0 是合法空表
	data = []byte(pinyinBinMagic + "\x00\x00\x00\x00")
	m, ok := decodePinyinBin(data)
	if !ok || len(m) != 0 {
		t.Fatalf("count=0: want (empty map, true), got ok=%v len=%d", ok, len(m))
	}
}

// ---- escapeCmdMeta：.bat/.cmd 目标的剪贴板参数转义 ----

func TestEscapeCmdMeta(t *testing.T) {
	cases := map[string]string{
		"":                  "",
		"plain text":        "plain text",
		"a&b":               "a^&b",
		"a|b":               "a^|b",
		"a<b>c":             "a^<b^>c",
		"a^b":               "a^^b",
		`a"b`:               `a^"b`,
		`x & start calc`:    `x ^& start calc`,
		"a&b|c<d>e^f\"g":    "a^&b^|c^<d^>e^^f^\"g",
		"多字节&混合":         "多字节^&混合",
	}
	for in, want := range cases {
		if got := escapeCmdMeta(in); got != want {
			t.Fatalf("escapeCmdMeta(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsBatchTarget(t *testing.T) {
	cases := map[string]bool{
		"a.bat":  true,
		"B.CMD":  true,
		`C:\x\y.bat`: true,
		"a.exe":  false,
		"a.txt":  false,
		"a":      false,
		"":       false,
	}
	for in, want := range cases {
		if got := isBatchTarget(in); got != want {
			t.Fatalf("isBatchTarget(%q) = %v, want %v", in, got, want)
		}
	}
}

// ---- validPIDLSeq：PIDL 结构校验 ----

func TestValidPIDLSeq(t *testing.T) {
	cases := map[string]bool{
		"":                         true, // 调用方会补终止项（旧行为）
		"0200":                     true, // 单 SHITEMID，无终止项（调用方补）
		"02000000":                 true, // 单 SHITEMID + 终止项
		"0000":                     true, // 仅终止项
		"0400aabb0000":             true, // 两项 + 终止项
		"0100":                     false, // cb=1 < 2
		"0300aabb":                 false, // cb=3 越界（长度不够）
		"0500010203":               true, // cb=5 恰占满剩余字节：完整 SHITEMID（无终止项，调用方补）
		"020002000000":             true, // 两个 SHITEMID + 终止项
		"02000200":                 true, // 两个 SHITEMID 无终止项（调用方补）
	}
	for in, want := range cases {
		b := hexBytes(t, in)
		if got := validPIDLSeq(b); got != want {
			t.Fatalf("validPIDLSeq(%q) = %v, want %v", in, got, want)
		}
	}
}

func hexBytes(t *testing.T, s string) []byte {
	t.Helper()
	if s == "" {
		return nil
	}
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		hi := strings.IndexByte("0123456789abcdef", s[i*2])
		lo := strings.IndexByte("0123456789abcdef", s[i*2+1])
		if hi < 0 || lo < 0 {
			t.Fatalf("bad hex %q", s)
		}
		out[i] = byte(hi<<4 | lo)
	}
	return out
}

// initEvDLL：数据目录无 dll 时返回 false（回退手写协议路径）。
// 注意：本测试不复制 dll（复制后加载会锁定文件、TempDir 清理失败），
// 仅验证缺失回退分支；dll 真实查询路径由真机验证。
func TestInitEvDLL_Missing(t *testing.T) {
	dir := t.TempDir()
	cachedDataDir = dir
	defer func() { cachedDataDir = "" }()
	if initEvDLL() {
		t.Fatal("数据目录无 dll 时 initEvDLL 应为 false（回退手写协议）")
	}
}
