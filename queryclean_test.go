package main

import "testing"

// TestCleanControlChars 验证 cleanControlChars 剔除控制字符：
// 原生 EDIT 的 Ctrl+Backspace 会残留 \x08 这类不可见字符，必须清掉，
// 否则查询串非空却匹配不到任何按钮（搜索静默变空）。正常文本原样保留。
func TestCleanControlChars(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		// 纯残留控制字符
		{"\x08", ""},
		// 尾部 / 头部 / 中间残留
		{"abc\x08", "abc"},
		{"\x08abc", "abc"},
		{"abc\x08def", "abcdef"},
		// 多种控制字符
		{"\x00\x1b\x7f", ""},
		// C1 控制（U+0080-009F，UTF-8 里是 C2 80-C2 9F 两字节）同样剔除
		{"\u0080\u009f", ""},
		{"a\u0085b", "ab"},
		// 正常英文 / 中文与空格 / 符号与数字原样保留
		{"hello world", "hello world"},
		{"中文测试 abc", "中文测试 abc"},
		{"mn-op.exe 123", "mn-op.exe 123"},
	}
	for _, c := range cases {
		if got := cleanControlChars(c.in); got != c.want {
			t.Errorf("cleanControlChars(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestCleanControlCharsSurrogateHalf 回归：IME 上屏代理对 emoji（🌿 = D83C DF3F）
// 时 EDIT 先收到半个代理就触发 EN_CHANGE，le.Text() 把孤立代理读成 WTF-8
// （非法 UTF-8 字节串）。cleanControlChars 必须原样返回这种中间态：
// 旧实现用 strings.Map 遍历，无效字节逐个变 U+FFFD，产出与原串不同的
// 字符串 → TextChanged 清理分支 SetText 回写，把另一半代理还没到的
// 中间态写坏（emoji 输入变乱码；粘贴不拆码元所以不受影响）。
func TestCleanControlCharsSurrogateHalf(t *testing.T) {
	// D83C 的 WTF-8 编码（UTF16ToString 对孤立高代理的实际输出）。
	const half = "\xed\xa0\xbc"
	if got := cleanControlChars(half); got != half {
		t.Errorf("cleanControlChars(孤立代理) = %q, want 原样 %q", got, half)
	}
	// 孤立代理混在正常文本中：同样不得改变。
	withText := "ab" + half + "cd"
	if got := cleanControlChars(withText); got != withText {
		t.Errorf("cleanControlChars(正常文本+孤立代理) = %q, want 原样 %q", got, withText)
	}
	// 孤立代理 + 控制字符：控制字符仍须清掉（清理语义不回归），
	// 孤立代理字节按原样保留（不追求去 U+FFFD，只求不破坏中间态）。
	mixed := half + "x\x08y"
	got := cleanControlChars(mixed)
	if got != half+"xy" {
		t.Errorf("cleanControlChars(孤立代理+控制字符) = %q, want %q", got, half+"xy")
	}
}

// TestWordDeleteStart 验证 Ctrl+Backspace 删词起点计算（字节坐标）：
// 词 = 连续非空白，词间空白一并删除；中文按连续汉字成词。
func TestWordDeleteStart(t *testing.T) {
	cases := []struct {
		txt       string
		caretByte int
		want      int
	}{
		{"", 0, 0},
		// 光标在开头：无可删
		{"hello", 0, 0},
		// 越界按末尾：删整词
		{"abc", 99, 0},
		// 删后一个词
		{"abc def", 7, 4},
		// 光标在词中：删到开头
		{"abc def", 3, 0},
		// 词尾空白一并删除
		{"abc def ", 8, 4},
		// 删「abc」，词前空白保留
		{"  abc", 5, 2},
		// 中文整体成词
		{"中文测试", 12, 0},
		// 中英混排：删后一个「词」
		{"中a 文b", 9, 5},
		// 符号/扩展名算词内字符
		{"mn-op.exe 123", 14, 10},
	}
	for _, c := range cases {
		if got := wordDeleteStart(c.txt, c.caretByte); got != c.want {
			t.Errorf("wordDeleteStart(%q, %d) = %d, want %d", c.txt, c.caretByte, got, c.want)
		}
	}
}

// TestUtf16CaretToByte 验证 EM_GETSEL 的 UTF-16 光标位置 → 字节位置换算。
func TestUtf16CaretToByte(t *testing.T) {
	cases := []struct {
		txt  string
		u16  int
		want int
	}{
		{"中文abc", 0, 0},
		// 光标在「中」后（1 个 UTF-16 单元 = 3 字节）
		{"中文abc", 1, 3},
		// 光标在「文」后
		{"中文abc", 2, 6},
		// 光标在「b」后
		{"中文abc", 4, 8},
		// 末尾
		{"中文abc", 5, 9},
		// 补充平面字符：1 单元 = 1 字节
		{"a😀b", 1, 1},
		// 光标在 😀 后（3 单元 = 5 字节）
		{"a😀b", 3, 5},
		// 末尾
		{"a😀b", 4, 6},
		// 越界按末尾
		{"abc", 99, 3},
	}
	for _, c := range cases {
		if got := utf16CaretToByte(c.txt, c.u16); got != c.want {
			t.Errorf("utf16CaretToByte(%q, %d) = %d, want %d", c.txt, c.u16, got, c.want)
		}
	}
}

// TestUtf16Len 验证字符串的 UTF-16 单元数（EM_SETSEL 的位置单位）。
func TestUtf16Len(t *testing.T) {
	cases := []struct {
		txt  string
		want int
	}{
		{"", 0},
		{"abc", 3},
		// 两个 BMP 汉字各 1 单元
		{"中文", 2},
		// 补充平面字符占 2 单元
		{"a😀b", 4},
		// 4 汉字 + 1 空格 + 3 字母 = 4 + 1 + 3
		{"中文测试 abc", 8},
	}
	for _, c := range cases {
		if got := utf16Len(c.txt); got != c.want {
			t.Errorf("utf16Len(%q) = %d, want %d", c.txt, got, c.want)
		}
	}
}
