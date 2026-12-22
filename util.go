package main

import (
	"strings"
)


// hasCJK 报告字符串是否含 CJK 表意文字。搜索刷新用它区分：
// 纯英文/数字/符号查询逐键立即刷新，含中文的查询才走停顿防抖（防拼音逐字上屏闪现中间态）。
func hasCJK(s string) bool {
	for _, r := range s {
		if r >= 0x3400 && r <= 0x9FFF { // CJK 扩展A + 统一表意文字
			return true
		}
	}
	return false
}
// cleanControlChars 剔除字符串里的控制字符（0x00-0x1F、0x7F 单字节控制
// 与 U+0080-009F 的 C1 控制）。原生 EDIT 的 Ctrl+Backspace 删词时会残留
// 不可见控制字符（如 \x08）：它不是空白，TrimSpace/Fields 都放行，查询串
// 非空却匹配不到任何按钮，搜索结果会静默变空。搜索查询与输入框文本都过
// 一遍它，杜绝这类残留。
//
// 实现按字节复制而非 strings.Map 按 rune 重建，原因：IME 上屏代理对
// emoji（🌿 = D83C DF3F）时 EDIT 先收到半个代理（D83C）就触发 EN_CHANGE，
// le.Text() 把孤立代理读成 WTF-8（非法 UTF-8 字节串）；strings.Map 遍历
// 无效字节会逐个产出 U+FFFD，重建出与原串不同的字符串——TextChanged
// 清理分支据此 SetText 回写，把另一半代理还没到的中间态写坏，emoji 变
// 乱码（粘贴不拆码元所以不受影响）。字节级复制只跳过控制字节（含 C1 的
// C2 80-C2 9F 两字节模式），UTF-8 多字节序列的字节都 >= 0x80 不会与之
// 混淆：既能删控制字符，又绝不触碰 WTF-8 等无效序列；无控制字符时
// 原样返回，第二条 WM_CHAR 到齐后文本自然成为合法 UTF-8。
func cleanControlChars(s string) string {
	// 检测：有控制字节（含 C1 双字节模式）才重建，否则原样返回。
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7F ||
			s[i] == 0xC2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9F {
			return dropControlBytes(s)
		}
	}
	return s
}

// dropControlBytes 复制 s 并剔除全部控制字符（字节级，见 cleanControlChars）。
func dropControlBytes(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] < 0x20 || s[i] == 0x7F: // 单字节控制
		case s[i] == 0xC2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9F:
			i++ // C1 控制（U+0080-009F）占两字节，一并跳过
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
