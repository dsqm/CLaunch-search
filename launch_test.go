package main

import "testing"

func TestAppendArg(t *testing.T) {
	cases := []struct{ s, arg, want string }{
		{"", "a.txt", `"a.txt"`},
		{"-r", "a.txt", `-r "a.txt"`},
		{`-r "x.txt"`, `C:\my docs\a b.txt`, `-r "x.txt" "C:\my docs\a b.txt"`},
	}
	for _, c := range cases {
		if got := appendArg(c.s, c.arg); got != c.want {
			t.Fatalf("appendArg(%q, %q) = %q, want %q", c.s, c.arg, got, c.want)
		}
	}
}

// 多文件拖放：依次拼接，等价于资源管理器把多个文件拖到程序上
func TestAppendArgMulti(t *testing.T) {
	got := appendArg(appendArg("", `C:\a.txt`), `C:\dir b\c.txt`)
	want := `"C:\a.txt" "C:\dir b\c.txt"`
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// <clipboard> 替换：正常文本替换
func TestClipboardReplace_Basic(t *testing.T) {
	got := replaceClipboardMarker("-2 <clipboard>", "123")
	if got != "-2 123" {
		t.Fatalf("got %q, want %q", got, "-2 123")
	}
}

// <clipboard> 替换：剪贴板为空 / 非文本（图片）→ 保留原标记
func TestClipboardReplace_Empty(t *testing.T) {
	for _, text := range []string{"", "   ", "\n\t"} {
		got := replaceClipboardMarker("-2 <clipboard>", text)
		if got != "-2 <clipboard>" {
			t.Fatalf("text=%q: got %q, want 保留原标记", text, got)
		}
	}
}

// <clipboard> 替换：只替换第一个，其余保留原文
func TestClipboardReplace_OnlyFirst(t *testing.T) {
	got := replaceClipboardMarker("-a <clipboard> -b <clipboard>", "123")
	if got != "-a 123 -b <clipboard>" {
		t.Fatalf("got %q, want %q", got, "-a 123 -b <clipboard>")
	}
}

// <clipboard> 替换：多行/制表符/连续空格折叠成单个空格
func TestClipboardReplace_Multiline(t *testing.T) {
	got := replaceClipboardMarker("echo <clipboard>", "line1\nline2\tline3")
	if got != "echo line1 line2 line3" {
		t.Fatalf("got %q, want %q", got, "echo line1 line2 line3")
	}
}

// <clipboard> 替换：参数里没有标记 → 原样返回（不读剪贴板）
func TestClipboardReplace_NoMarker(t *testing.T) {
	got := replaceClipboardMarker("-2 123", "whatever")
	if got != "-2 123" {
		t.Fatalf("got %q, want %q", got, "-2 123")
	}
}
