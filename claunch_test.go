package main

import (
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

// TestUnescapeCLaunch 验证 CLaunch.ini 转义还原规则：
// CLaunch 写盘时凡「[」写成「[\」，反转义只删 [ 后紧跟的反斜杠，
// 其余反斜杠（路径分隔符）原样保留。
func TestUnescapeCLaunch(t *testing.T) {
	cases := map[string]string{
		`[\Group 01] Anime [\02][\x265_flac]`: `[Group 01] Anime [02][x265_flac]`,
		`[\`:                                  `[`,                  // 「只有 [」的转义形态
		`D:\Tools\MyTool\码表`:                  `D:\Tools\MyTool\码表`, // 路径分隔符保留
		`%Appdata%\Rime`:                      `%Appdata%\Rime`,
		`%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup`: `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup`,
		`D:\MyData\App\[\Group 01]`:                               `D:\MyData\App\[Group 01]`,    // File：分隔符+转义 [ 并存
		`普通文本`:                                                    `普通文本`,
		``:                                                        ``,
	}
	for in, want := range cases {
		if got := unescapeCLaunch(in); got != want {
			t.Errorf("unescapeCLaunch(%q)=%q want %q", in, got, want)
		}
	}
}

// utf16leBytes 把文本编码为 CLaunch.ini 的 UTF-16 LE（带 BOM）字节。
func utf16leBytes(s string) []byte {
	b := []byte{0xFF, 0xFE}
	for _, c := range utf16.Encode([]rune(s)) {
		b = append(b, byte(c), byte(c>>8))
	}
	return b
}

// TestLoadCLaunch_CSIDL 验证 CSIDL 特殊文件夹（Type=000020xx，File 为空）的解析：
// 识别为特殊文件夹并归类 specialCSIDL；PIDL / AppID 类回归不变。
func TestLoadCLaunch_CSIDL(t *testing.T) {
	ini := `[Page000]
Count=4
[Btn000]
Type=00002000
Name=桌面
[Btn001]
Type=00002011
Name=此电脑
[Btn002]
Type=00000006
Name=PIDL项
File=14001f706806
[Btn003]
Type=00000007
Name=App项
File=windows.foo_cw5n1h2txyewy!app
`
	dir := t.TempDir()
	p := filepath.Join(dir, "CLaunch.ini")
	if err := os.WriteFile(p, utf16leBytes(ini), 0644); err != nil {
		t.Fatal(err)
	}
	buttons, _, _, err := LoadCLaunch(p, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(buttons) != 4 {
		t.Fatalf("按钮数=%d, want 4", len(buttons))
	}
	cases := []struct {
		name        string
		csidl, kind int
	}{
		{"桌面", 0x00, specialCSIDL},
		{"此电脑", 0x11, specialCSIDL},
		{"PIDL项", -1, specialPIDL},
		{"App项", -1, specialAppID},
	}
	for _, c := range cases {
		var b *Button
		for _, x := range buttons {
			if x.Name == c.name {
				b = x
				break
			}
		}
		if b == nil {
			t.Fatalf("找不到按钮 %q", c.name)
		}
		if !b.IsSpecialFolder {
			t.Errorf("%s: IsSpecialFolder=false, want true", c.name)
		}
		if b.CSIDL != c.csidl {
			t.Errorf("%s: CSIDL=%d, want %d", c.name, b.CSIDL, c.csidl)
		}
		if b.SpecialKind != c.kind {
			t.Errorf("%s: SpecialKind=%d, want %d", c.name, b.SpecialKind, c.kind)
		}
	}
}

// TestLoadCLaunch_URL 验证 URL/协议按钮（Type 低字节 4）的解析：
// 识别为 IsURL，File 原样保留不拼路径；普通文件按钮路径拼接回归不变。
func TestLoadCLaunch_URL(t *testing.T) {
	ini := `[Page000]
Count=3
[Btn000]
Type=00000004
Name=Abc-site
File=https://abc-site.net/
[Btn001]
Type=00000004
Name=雾港
File=mygame://rungameid/12345678
[Btn002]
Type=00000001
Name=mn-op
File=..\Program Files\Mn Op\mn-op.exe
`
	dir := t.TempDir()
	p := filepath.Join(dir, "CLaunch.ini")
	if err := os.WriteFile(p, utf16leBytes(ini), 0644); err != nil {
		t.Fatal(err)
	}
	buttons, _, _, err := LoadCLaunch(p, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(buttons) != 3 {
		t.Fatalf("按钮数=%d, want 3", len(buttons))
	}
	var web, game, exe *Button
	for _, b := range buttons {
		switch b.Name {
		case "Abc-site":
			web = b
		case "雾港":
			game = b
		case "mn-op":
			exe = b
		}
	}
	if web == nil || game == nil || exe == nil {
		t.Fatal("按钮解析缺失")
	}
	if !web.IsURL {
		t.Error("Abc-site: IsURL=false, want true")
	}
	if web.ResolvedFile != "https://abc-site.net/" {
		t.Errorf("Abc-site: ResolvedFile=%q, want 原串不拼接", web.ResolvedFile)
	}
	if !game.IsURL {
		t.Error("mygame 按钮: IsURL=false, want true")
	}
	if game.ResolvedFile != "mygame://rungameid/12345678" {
		t.Errorf("mygame 按钮: ResolvedFile=%q, want 原串不拼接", game.ResolvedFile)
	}
	if exe.IsURL {
		t.Error("mn-op: IsURL=true, want false")
	}
	if want := filepath.Clean(filepath.Join(dir, "..", "Program Files", "Mn Op", "mn-op.exe")); exe.ResolvedFile != want {
		t.Errorf("mn-op: ResolvedFile=%q, want %q", exe.ResolvedFile, want)
	}
}
