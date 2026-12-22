package main

import (
	"os"
	"path/filepath"
	"testing"
)

// 普通程序：键应按 CLaunch.ini 的原始 File（不解析绝对路径）+ 参数，
// 且不受 ResolvedFile 影响（跨设备时绝对路径会变，但 ini 原值不变）。
func TestRunLogKeyUsesRawFileNotResolved(t *testing.T) {
	b := &Button{
		Name:         "记事本",
		File:         "..\\Hujik\\hujik.exe", // ini 原始相对路径
		Parameter:    "/a",
		ResolvedFile: "C:\\CLaunch\\Hujik\\hujik.exe", // 运行时绝对路径（应被忽略）
	}
	got := runLogKey(b)
	want := "..\\Hujik\\hujik.exe\t/a"
	if got != want {
		t.Errorf("runLogKey 普通程序键应为 %q，实际 %q（不应含绝对路径）", want, got)
	}
	// 换个绝对路径，键必须不变（跨设备/挪目录稳定）
	b.ResolvedFile = "D:\\other\\CLaunch\\Hujik\\hujik.exe"
	if runLogKey(b) != want {
		t.Errorf("改绝对路径后键变化了，跨设备会丢计数：%q", runLogKey(b))
	}
}

// URL 按钮：File 是协议串，原样作键，能正常计数。
func TestRunLogKeyURL(t *testing.T) {
	b := &Button{Name: "MyGame", File: "mygame://run/12345678", Parameter: ""}
	if got := runLogKey(b); got != "mygame://run/12345678\t" {
		t.Errorf("URL 键应为 %q，实际 %q", "mygame://run/12345678\t", got)
	}
}

// 特殊文件夹(6/7)：File 为 PIDL/AppID，天然唯一，应各自独立计数
// （原来 ResolvedFile 留空会塌成同一个键，导致“特殊程序不记录”）。
func TestRunLogKeySpecialFolderUnique(t *testing.T) {
	cp := &Button{Name: "控制面板", File: "1E1F000000000000C00000...", Parameter: ""}
	pc := &Button{Name: "此电脑-特殊", File: "20D04FE0...", Parameter: ""}
	if runLogKey(cp) == runLogKey(pc) {
		t.Errorf("两个特殊文件夹键相同，会塌成一个计数：%q", runLogKey(cp))
	}
}

// CSIDL 类（File 为空）：退回用 Type 作稳定标识，彼此独立。
func TestRunLogKeyCSIDLFallbackType(t *testing.T) {
	thisPC := &Button{Name: "此电脑", File: "", Parameter: "", Type: "00002011"}
	net := &Button{Name: "网络", File: "", Parameter: "", Type: "00002012"}
	if runLogKey(thisPC) == runLogKey(net) {
		t.Errorf("两个 CSIDL 键相同，会塌成一个计数：%q", runLogKey(thisPC))
	}
	if got := runLogKey(thisPC); got != "type:00002011" {
		t.Errorf("CSIDL 键应为 %q，实际 %q", "type:00002011", got)
	}
}

// 带参数的程序：落盘应为 `次数\tFile\t参数`，且读回计数正确。
func TestRunLogWriteFormatCountFirst(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "RunLog.ini")
	b := &Button{Name: "MyApp", File: `C:\Program Files\MyApp\myapp.exe`, Parameter: "--shortcut=1"}
	if err := incrementRunLog(p, b); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	want := "1\tC:\\Program Files\\MyApp\\myapp.exe\t--shortcut=1\n"
	if got := string(mustRead(t, p)); got != want {
		t.Errorf("落盘格式应为 %q，实际 %q", want, got)
	}
	// 再 +1，验证读回正确（计数前置、首个 tab 切分）
	if err := incrementRunLog(p, b); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	m, err := loadRunLog(p)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if m[runLogKey(b)] != 2 {
		t.Errorf("计数应为 2，实际 %d（key=%q）", m[runLogKey(b)], runLogKey(b))
	}
}

// 参数含空格也不影响解析（key 是不透明整串，不二次拆分）。
func TestRunLogParamWithSpaces(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "RunLog.ini")
	b := &Button{Name: "x", File: `C:\a\b.exe`, Parameter: `--name "My App"`}
	if err := incrementRunLog(p, b); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	m, err := loadRunLog(p)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if m[runLogKey(b)] != 1 {
		t.Errorf("带空格参数计数应为 1，实际 key=%q m=%v", runLogKey(b), m)
	}
}

// 空参数：key 以 tab 结尾（File\t），应能与 runLogKey 精确对上、不丢计数。
func TestRunLogEmptyParamTrailingTab(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "RunLog.ini")
	b := &Button{Name: "y", File: `C:\c\d.exe`, Parameter: ""}
	if err := incrementRunLog(p, b); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if err := incrementRunLog(p, b); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	m, err := loadRunLog(p)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if m[runLogKey(b)] != 2 {
		t.Errorf("空参数计数应为 2，实际 %d（key=%q）", m[runLogKey(b)], runLogKey(b))
	}
}

// 旧格式 `key=count`（无前置 tab）应直接报错，不在代码里兼容/静默忽略
// （用户会自行删除旧 RunLog.ini；手动改坏则报错暴露问题）。
func TestRunLogOldFormatErrors(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "RunLog.ini")
	old := "C:\\old\\app.exe=5\nanother=99\n"
	if err := os.WriteFile(p, []byte(old), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadRunLog(p); err == nil {
		t.Errorf("旧格式应报错（不静默忽略），实际未报错")
	}
}

// 行格式损坏（无前置 tab / 计数非数字）应报错，而不是悄悄跳过。
func TestRunLogMalformedErrors(t *testing.T) {
	cases := []string{
		"no-tab-here\n",    // 缺计数前置 tab
		"abc\tC:\\x.exe\n", // 计数不是数字
		"\tC:\\x.exe\n",    // 计数部分为空
	}
	for _, c := range cases {
		dir := t.TempDir()
		p := filepath.Join(dir, "RunLog.ini")
		if err := os.WriteFile(p, []byte(c), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := loadRunLog(p); err == nil {
			t.Errorf("损坏行 %q 应报错，实际未报错", c)
		}
	}
}

// 读取损坏的 RunLog.ini 时，incrementRunLog 应报错且「不改写」文件，
// 避免把原计数覆盖清空（健壮性底线）。
func TestIncrementRunLogPreservesCorruptFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "RunLog.ini")
	orig := "this is a broken line without tab\n"
	if err := os.WriteFile(p, []byte(orig), 0644); err != nil {
		t.Fatal(err)
	}
	b := &Button{Name: "x", File: `C:\a\b.exe`, Parameter: ""}
	if err := incrementRunLog(p, b); err == nil {
		t.Fatal("损坏的 RunLog.ini 应报错")
	}
	// 文件必须原样保留，不能被覆盖清空
	if got := string(mustRead(t, p)); got != orig {
		t.Errorf("incrementRunLog 不应改写损坏文件，期望原样 %q，实际 %q", orig, got)
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
