package main

import (
	"bufio"
	"encoding/binary"
	"os"
	"sort"
	"strings"
	"unicode"
)

// pinyinCodes 是「汉字 -> 候选码列表」的映射：全拼 / 简拼 / 双拼都写在同一张表里。
// 由 pinyin.bin（二进制）加载；若没有 pinyin.bin 则不启用拼音搜索（为空 map）。
// 设置里的「重建拼音表」按钮会从 pinyin.txt 编译生成 pinyin.bin。
var pinyinCodes map[rune][]string

// 源文本表与编译后二进制表都在数据目录（CLaunch-search\，由 paths.go 的 dataPath 管理），
// 避免在 CLaunch 安装目录里散落文件；pinyin.txt 由用户准备放进数据目录。
func pinyinTxtPath() string { return dataPath(filePinyinTxt) }
func pinyinBinPath() string { return dataPath(filePinyinBin) }

// pinyinBinMagic 是二进制表的 magic+版本，格式不兼容时整体重新编译。
const pinyinBinMagic = "CLPY1\x00" // 6 字节

// maxPinyinCombos 限制单个连续汉字段的交叉组合数量，防止少数多音字多码汉字
// 把搜索键撑到天大（单字码仍会写入，多字组合超限就放弃，仅个别长名受影响）。
const maxPinyinCombos = 4096

// loadPinyinTable 启动时调用：只读 pinyin.bin（数据目录里的二进制表）。
// 没有该文件（或文件损坏）则拼音搜索直接禁用——不再回退到 pinyin.txt 重新编译，
// 需要拼音时，把 pinyin.txt 放进数据目录后点设置里的「重建拼音表」。
func loadPinyinTable() {
	bin := pinyinBinPath()
	if data, err := os.ReadFile(bin); err == nil {
		if m, ok := decodePinyinBin(data); ok {
			pinyinCodes = m
			return
		}
	}
	// 没有 pinyin.bin：不启用拼音搜索（不回退到 pinyin.txt）。
	pinyinCodes = map[rune][]string{}
}

// compilePinyinTable 读取文本表 txtPath，编译为 map[rune][]string 并写入 binPath。
//
// 文本表格式（每行）：<汉字>\t<码>，例如
//
//	行	hang
//	行	xing
//	行	xk
//	行	hh
//	行	x
//	行	h
//
// 第一列必须是单个汉字；第二列必须全是 ANSI(ASCII) 字符，否则整行忽略。
// 同一汉字可有多行（多音/全拼/简拼/双拼），按出现顺序去重收集。
func compilePinyinTable(txtPath, binPath string) (map[rune][]string, error) {
	data, err := os.ReadFile(txtPath)
	if err != nil {
		return nil, err
	}
	// 去掉 UTF-8 BOM（若有）
	data = stripBOM(data)

	m := map[rune][]string{}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		hz := []rune(fields[0])
		if len(hz) != 1 {
			continue // 第一列必须是单个汉字
		}
		code := fields[1]
		if !isASCII(code) {
			continue // 第二列必须全是 ANSI(ASCII)
		}
		code = strings.ToLower(code)
		r := hz[0]
		dup := false
		for _, c := range m[r] {
			if c == code {
				dup = true
				break
			}
		}
		if !dup {
			m[r] = append(m[r], code)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	// 写缓存失败不静默：调用方（rebuildPinyinKeys）会如实报错。否则用户
	// 以为已重建，但下次启动 loadPinyinTable 只读 pinyin.bin，缺失即禁用。
	if err := encodePinyinBin(binPath, m); err != nil {
		return nil, err
	}
	return m, nil
}

func stripBOM(data []byte) []byte {
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		return data[3:]
	}
	return data
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// encodePinyinBin 把映射写成二进制：magic(6) + uint32 条数 + 每条：
// uint32 rune + uint16 码数 + 每码：uint8 长度 + 字节。条目按 rune 升序，保证稳定。
func encodePinyinBin(path string, m map[rune][]string) error {
	runes := make([]rune, 0, len(m))
	for r := range m {
		runes = append(runes, r)
	}
	sort.Slice(runes, func(i, j int) bool { return runes[i] < runes[j] })

	buf := make([]byte, 0, len(m)*8)
	buf = append(buf, []byte(pinyinBinMagic)...)
	var t [4]byte
	binary.LittleEndian.PutUint32(t[:], uint32(len(runes)))
	buf = append(buf, t[:]...)
	for _, r := range runes {
		binary.LittleEndian.PutUint32(t[:], uint32(r))
		buf = append(buf, t[:]...)
		codes := m[r]
		if len(codes) > 0xFFFF {
			codes = codes[:0xFFFF]
		}
		buf = append(buf, byte(len(codes)>>8), byte(len(codes)))
		for _, c := range codes {
			if len(c) > 0xFF {
				c = c[:0xFF] // 截断超长码（拼音码不应发生）
			}
			buf = append(buf, byte(len(c)))
			buf = append(buf, c...)
		}
	}
	return os.WriteFile(path, buf, 0644)
}

// decodePinyinBin 解码二进制表；magic 不符或数据不完整返回 (nil,false)。
func decodePinyinBin(data []byte) (map[rune][]string, bool) {
	ml := len(pinyinBinMagic)
	if len(data) < ml+4 || string(data[:ml]) != pinyinBinMagic {
		return nil, false
	}
	d := data[ml:]
	count := int(binary.LittleEndian.Uint32(d[:4]))
	d = d[4:]
	// 上限校验：count 来自外部文件（可能被篡改/损坏），超大值会让
	// make(map, count) 预分配巨量桶导致启动 OOM。count ≤ 0xFFFF 是读端
	// 自定的防御上限（写端 encodePinyinBin 截断的是每条目的码数而非条目
	// 总数），且每项至少 6 字节，count 不可能超过 len(d)/6；count == 0 是
	// 合法的空表。
	// 显式 count < 0：count 来自二进制数据（uint32 强转），负值说明文件
	// 损坏/被篡改，直接放弃，避免负值绕过预分配上限检查。
	if count < 0 || count > 0xFFFF || count > len(d)/6 {
		return nil, false
	}
	m := make(map[rune][]string, count)
	for i := 0; i < count; i++ {
		if len(d) < 6 {
			return nil, false
		}
		r := rune(binary.LittleEndian.Uint32(d[:4]))
		n := int(d[4])<<8 | int(d[5])
		d = d[6:]
		codes := make([]string, 0, n)
		for j := 0; j < n; j++ {
			if len(d) < 1 {
				return nil, false
			}
			l := int(d[0])
			d = d[1:]
			if len(d) < l {
				return nil, false
			}
			codes = append(codes, string(d[:l]))
			d = d[l:]
		}
		m[r] = codes
	}
	return m, true
}

// buildSearchKey 为按钮分别生成「名称」与「备注」的小写搜索串，以及各自的英文缩写，
// 返回 (名称键, 备注键, 名称缩写, 备注缩写)。
//
// 名称与备注分开建索引：搜索时即可区分匹配来源——命中名称的程序排在仅命中备注之前。
//   - 名称键 = 名称小写 + 名称里各连续汉字段的「每字全码」+「多字交叉组合」；
//   - 备注键 = 备注小写 + 备注里各连续汉字段的拼音码（备注可能为空）；
//   - 每字全码：支持单字查询（表里写了 xing / xk / x / hh 时，这些码都能命中「行」）；
//   - 多字交叉组合：支持 youxi / xd / xkdk 这类多字查询（全拼/简拼/双拼连续输入）；
//   - 名称/备注小写：支持英文子串（korti 命中 MinaKorti；grp 命中备注里的 [Group 01]）；
//   - 各字段英文缩写走子序列匹配，供 MK 命中 MinaKorti（M 与 K 之间隔了 ina）；
//     数字/符号段也进缩写，H8 可命中 Hujik8、H+ 可命中 Hujik++。
//
// 拼音码不自动派生：全拼/简拼/双拼都以拼音表（pinyinCodes）里的显式码为准，
// 每字全码与多字交叉组合只使用表里写明的码。表里没写单字母简拼（如只有 xk、
// 没有 x），就不会自动生成 x 这样的简拼——简拼要可搜，须在表里显式写 x。
// 英文缩写（NameAbbr/TipAbbr）仍由 abbreviate 独立生成，与拼音码无关。
func buildSearchKey(name, tip string) (nameKey, tipKey, nameAbbr, tipAbbr string) {
	nameAbbr = abbreviate(name)
	tipAbbr = abbreviate(tip)

	var nb, tb strings.Builder
	nb.Grow(128)
	tb.Grow(128)

	// 名称键：名称小写 + 名称里各连续汉字段的拼音码。
	if name != "" {
		nb.WriteString(strings.ToLower(name))
		nb.WriteByte(' ')
		appendPinyinRuns(name, &nb)
	}
	// 备注键：备注小写 + 备注里各连续汉字段的拼音码。
	if tip != "" {
		tb.WriteString(strings.ToLower(tip))
		tb.WriteByte(' ')
		appendPinyinRuns(tip, &tb)
	}
	return nb.String(), tb.String(), nameAbbr, tipAbbr
}

// containsNonASCII 报告 s 是否含 ASCII 以外的字符（汉字等）。
func containsNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

// stripSeparators 返回 s 去掉全部非字母数字字符（符号/空白）后的小写串：
// Z-Abc_x64 -> zabcx64、Qwer Tupo Lkji -> qwertupolkji。
// 汉字是字母（unicode.IsLetter）会保留（截图-工具 -> 截图工具）。
// 供 keywordTier 的「去分隔符连打前缀」使用：查询是名称连打（跳过分隔符）
// 的连续前缀即命中，小写可用——符号不好打，跳过它打名称算强信号。
func stripSeparators(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// keywordHasUpper 报告关键词是否含大写字母 A-Z。含大写 = 用户表达「缩写搜索」
// 意图（MK / MKo），解锁词边界拼接与缩写子序列匹配；匹配本身保留
// 原始大小写逐字符比较（用户输入的每个字母须与名称字母大小写一致：
// MK 命中 MinaKorti，Mk / MKr 不命中）。
func keywordHasUpper(kw string) bool {
	for i := 0; i < len(kw); i++ {
		if kw[i] >= 'A' && kw[i] <= 'Z' {
			return true
		}
	}
	return false
}

// appendPinyinRuns 把 text 里的连续汉字段拆成「每字全码」+「多字交叉组合」写进 b。
// 名称与备注分开调用，避免跨字段误组合出垃圾串（如名称末字 + 备注首字拼在一起）。
func appendPinyinRuns(text string, b *strings.Builder) {
	// 把文本拆成「连续汉字段」：遇到表里有的汉字就并入当前段，非汉字则断段。
	// 这样「微信file」的 pinyin 段就是「微信」，英文部分由名称/备注小写+缩写覆盖。
	runs := [][][]string{} // 每段 = 该段每个汉字的候选码列表
	var cur [][]string
	flush := func() {
		if len(cur) > 0 {
			runs = append(runs, cur)
			cur = nil
		}
	}
	for _, r := range text {
		if codes, ok := pinyinCodes[r]; ok && len(codes) > 0 {
			cur = append(cur, codes)
		} else {
			flush()
		}
	}
	flush()

	// 每字全码（单字查询）
	for _, run := range runs {
		for _, codes := range run {
			for _, c := range codes {
				b.WriteString(c)
				b.WriteByte(' ')
			}
		}
	}
	// 多字交叉组合（多字查询）；单字段无需重复（每字码已覆盖）
	for _, run := range runs {
		if len(run) < 2 {
			continue
		}
		for _, combo := range crossProduct(run, maxPinyinCombos) {
			b.WriteString(combo)
			b.WriteByte(' ')
		}
	}
}

// crossProduct 返回 run（每字候选码列表）的笛卡尔积串：每个串从每字各取一码顺序拼接。
// 总数超过 cap 则返回 nil（放弃多字组合，单字码仍可用）。
func crossProduct(run [][]string, cap int) []string {
	if len(run) == 0 {
		return nil
	}
	total := 1
	for _, c := range run {
		total *= len(c)
		if total > cap {
			return nil
		}
	}
	out := []string{""}
	for _, codes := range run {
		next := make([]string, 0, len(out)*len(codes))
		for _, prefix := range out {
			for _, c := range codes {
				next = append(next, prefix+c)
			}
		}
		out = next
	}
	return out
}

// abbreviate 提取英文名称的缩写：按「大写字母 / 非字母数字分隔符」切段，取每段首字母小写；
// 数字段与 ASCII 符号段原样保留，让英数 / 英符混合名（Hujik8、Hujik++）也可缩写搜索。
//   - RtmOpoXC       -> roxc（R,O,X,C 各为一段首字母）
//   - MyApp          -> ma
//   - Qwer Tupo Lkji -> qtl（空白只切段、不写入）
//   - mn-op          -> m-o（连字符切段并保留）
//   - Hujik8         -> h8（数字段保留）
//   - Hujik--        -> h--（符号段保留）
//   - 3-Abc          -> 3-a
//
// 纯汉字名返回空串（由拼音码覆盖）；空白与非 ASCII 字符（汉字等）只切段、不进入缩写。
func abbreviate(name string) string {
	var b strings.Builder
	runes := []rune(name)
	i := 0
	for i < len(runes) {
		r := runes[i]
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			// 字母段：段首（大写字母，或分隔符/数字之后的小写字母）写入，段内小写字母吞掉
			b.WriteRune(unicode.ToLower(r))
			i++
			for i < len(runes) && runes[i] >= 'a' && runes[i] <= 'z' {
				i++
			}
		case r >= '0' && r <= '9':
			// 数字段：全部保留，Hujik8 -> h8
			for i < len(runes) && runes[i] >= '0' && runes[i] <= '9' {
				b.WriteRune(runes[i])
				i++
			}
		case r < 0x80 && !unicode.IsSpace(r):
			// ASCII 符号段：全部保留，Hujik++ -> h++
			for i < len(runes) && runes[i] < 0x80 && !isASCIIDigitOrLetter(runes[i]) && !unicode.IsSpace(runes[i]) {
				b.WriteRune(runes[i])
				i++
			}
		default:
			i++ // 空白 / 汉字：跳过（汉字由拼音码覆盖）
		}
	}
	return b.String()
}

// nameWords 把名称切成英文单词列表（保留原始大小写），供词边界匹配
// （keywordTier tier 4）。
// 切词规则：驼峰断词（小写/数字后遇大写）、字母段与数字段互断、符号与空白断词。
//   - AaaBbb       -> [Aaa Bbb]      （驼峰）
//   - Abc Def      -> [Abc Def]
//   - Aaa4         -> [Aaa 4]
//   - 3-Bcd        -> [3 Bcd]
//
// 汉字与非 ASCII 字符不进词表（断词但不产出，拼音码层级已覆盖中文场景）。
// 词保留原始大小写：词边界拼接匹配（isPrefixConcat）大小写敏感——MK 命中
// MinaKorti 而 Mk 不命中（用户输入的每个字母须与名称字母大小写一致）。
func nameWords(name string) []string {
	var ws []string
	var cur []rune
	runes := []rune(name)
	flush := func() {
		if len(cur) > 0 {
			ws = append(ws, string(cur))
			cur = nil
		}
	}
	for i, r := range runes {
		switch {
		case r < 0x80 && unicode.IsLetter(r):
			if len(cur) > 0 && unicode.IsUpper(r) {
				// 驼峰断词：小写字母或数字之后的大写字母开启新词
				// （AaaBbb / Hujik8X）。连续大写（ABCdef 的 ABC）不断。
				if p := runes[i-1]; unicode.IsLower(p) || (p >= '0' && p <= '9') {
					flush()
				}
			}
			cur = append(cur, r)
		case r >= '0' && r <= '9':
			if len(cur) > 0 {
				p := runes[i-1]
				if !(p >= '0' && p <= '9') {
					flush() // 字母→数字断词（Hujik8 -> hujik|8）
				}
			}
			cur = append(cur, r)
		default:
			flush() // 符号 / 空白 / 汉字：断词
		}
	}
	flush()
	return ws
}

// isPrefixConcat 报告 kw 能否由 words 里连续若干词（可从任意词起）的前缀
// 依次拼接而成，每词至少消费 1 个字符。kw 与 words 均保留原始大小写，
// 词首字母允许「输入大写、名称小写」（缩写输入惯例用大写：mnop-qest 的
// MQe = M+Qe 命中），词内字母严格大小写（名称 Korti 的 MKr 不命中——r 应
// 为小写 o）：
//
//	[Mina Korti] + "MK"  = M + K    ✓（词首习惯输入）
//	[Mina Korti] + "MKo" = M + Ko   ✓（词首+词内前缀，o 小写与名称一致）
//	[Mina Korti] + "Mk"  = ✗（k 应为大写 K）
//	[mnop qest] + "MQe" = M + Qe    ✓（词首 M/Q 输入大写、名称小写均可）
//	[abc defg] + "Df" = ✗（abc 开头拼不出 D）
//
// 起点任意：[My Mina Korti] 的 "MKo" 也命中（从 Mina 起）。回溯尝试各前缀长度。
func isPrefixConcat(words []string, kw string) bool {
	for s := range words {
		if prefixConcatFrom(words, s, kw) {
			return true
		}
	}
	return false
}

func prefixConcatFrom(words []string, idx int, kw string) bool {
	if kw == "" {
		return true
	}
	if idx >= len(words) {
		return false
	}
	w := words[idx]
	n := len(kw)
	if len(w) < n {
		n = len(w)
	}
	for l := n; l >= 1; l-- {
		if wordPrefixEq(w[:l], kw[:l]) && prefixConcatFrom(words, idx+1, kw[l:]) {
			return true
		}
	}
	return false
}

// wordPrefixEq 比较词前缀 pre（名称侧）与输入前缀 kw（等长、均非空）：
// 首字符是词首位置——允许「输入大写、名称小写」（mnop-qest 的 Q 命中
// qest 的 q），输入小写不命中名称大写（名称 Korti 的 Mk 不命中 K）；
// 其余字符是词内位置——逐字节精确（名称 Korti 的 MKr 的 R 不命中 o）。
// 非字母字符两种位置都精确比较。
func wordPrefixEq(pre, kw string) bool {
	if pre[0] != kw[0] {
		// 仅 ASCII 字母且输入大写 vs 名称小写折叠相等。
		if !(kw[0] >= 'A' && kw[0] <= 'Z' && pre[0] >= 'a' && pre[0] <= 'z' && kw[0]|0x20 == pre[0]) {
			return false
		}
	}
	return pre[1:] == kw[1:]
}

func isASCIIDigitOrLetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// isSubsequence 报告 sub 是否为 s 的子序列（大小写敏感，调用前都应已小写）。
// 用于英文缩写匹配：查询是名称缩写（NameAbbr）的子序列即可命中
// （MK 命中 MinaKorti）。
// 按 rune 比较而非字节：UTF-8 中文字符若按字节比较，会在键串的汉字字节里
// 跨字符凑出伪子序列（搜「我」的字节 E6 88 91 会命中「控制面板>网络连接」
// 中 控(…E6…)、制(…88…)、网(…91…) 三个字的字节，造成无关结果）。
func isSubsequence(s, sub string) bool {
	if sub == "" {
		return true
	}
	// sub 纯 ASCII 时，字节比较与 rune 比较等价（s 里的非 ASCII 字节 >= 0x80
	// 永远不可能等于 sub 的 ASCII 字节），保留无分配快路径（搜索热路径）。
	asciiSub := true
	for i := 0; i < len(sub); i++ {
		if sub[i] >= 0x80 {
			asciiSub = false
			break
		}
	}
	if asciiSub {
		si := 0
		for i := 0; i < len(s) && si < len(sub); i++ {
			if s[i] == sub[si] {
				si++
			}
		}
		return si == len(sub)
	}
	// sub 含非 ASCII（中文查询词）：按 rune 比较，避免跨字符字节误配。
	sr, subr := []rune(s), []rune(sub)
	si := 0
	for _, r := range sr {
		if r == subr[si] {
			si++
			if si == len(subr) {
				return true
			}
		}
	}
	return false
}

// rebuildPinyinKeys 重新编译拼音表并重建全部按钮的搜索键，返回汉字数与是否成功。
// 由设置对话框的「重建拼音表」按钮调用。
func rebuildPinyinKeys(buttons []*Button) (int, error) {
	m, err := compilePinyinTable(pinyinTxtPath(), pinyinBinPath())
	if err != nil {
		return 0, err
	}
	pinyinCodes = m
	buildSearchKeys(buttons)
	return len(m), nil
}
