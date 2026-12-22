package main

import "testing"

// TestEvDeadSearchPattern 验证死链搜索串构造（主串 + 备用串）。
// Everything 1.5 实测语义（引号内整体匹配、* 通配生效）：
//   - Windows\*\cmd.exe 命中 System32/SysWOW64（* 占位一级目录）；
//   - System32\*\cmd.exe 为 0（* 不匹配空段）；
//   - My Copy - 2\*\MyApp.exe 无引号时 0 结果（空格分词 + - 前缀破坏
//     语法，曾致主串误判无结果而触发备用串），加引号后正常命中。
func TestEvDeadSearchPattern(t *testing.T) {
	cases := []struct {
		name             string
		path             string
		wantPri, wantFbk string
	}{
		{"普通目录", `D:\MyApp\MyApp.exe`,
			`"MyApp\MyApp.exe"`, `"MyApp.exe"`},
		{"版本号目录", `D:\My App Suite\1.0.2.310\MyApp.exe`,
			`"My App Suite\*\MyApp.exe"`, `"MyApp.exe"`},
		{"v前缀版本目录", `C:\Program Files\App\v1.2\app.exe`,
			`"App\*\app.exe"`, `"app.exe"`},
		{"纯数字目录", `C:\Tools\123\tool.exe`,
			`"Tools\*\tool.exe"`, `"tool.exe"`},
		{"版本目录在盘根", `D:\1.0.2\app.exe`,
			`"app.exe"`, ``}, // 无上级可用：仅文件名即全局搜索，无需备用串
		{"名字内含引号", `C:\Pro"gram\app.exe`,
			`"Program\app.exe"`, `"app.exe"`}, // " 剔除，防截断引号
		{"无目录层级", `app.exe`, ``, ``},
	}
	for _, c := range cases {
		pri, fbk := evDeadSearchPattern(c.path)
		if pri != c.wantPri || fbk != c.wantFbk {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", c.name, pri, fbk, c.wantPri, c.wantFbk)
		}
	}
	// 含空格目录（版本号上级）：不加引号时主串 0 结果（空格分词 + -
	// 前缀破坏语法，实测曾因此误触发备用串全局搜索多返回条目）。
	pri, fbk := evDeadSearchPattern(`D:\MyData\Temp2\My Copy - 2\200\MyApp.exe`)
	if want := `"My Copy - 2\*\MyApp.exe"`; pri != want {
		t.Errorf("含空格版本目录: got %q, want %q", pri, want)
	}
	if want := `"MyApp.exe"`; fbk != want {
		t.Errorf("含空格版本目录备用串: got %q, want %q", fbk, want)
	}
}

// TestEvIsVersionDir 验证版本号目录判定。
func TestEvIsVersionDir(t *testing.T) {
	yes := []string{"1.0.2.310", "v1.2", "V2.0", ".1", "1", "2023.05", "1_0_2"}
	no := []string{"Program Files", "App", "---", "...", "v", "abc", "1.0-beta"}
	for _, s := range yes {
		if !evIsVersionDir(s) {
			t.Errorf("%q 应判定为版本号目录", s)
		}
	}
	for _, s := range no {
		if evIsVersionDir(s) {
			t.Errorf("%q 不应判定为版本号目录", s)
		}
	}
}
