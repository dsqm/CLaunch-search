package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setPy(t *testing.T, m map[rune][]string) {
	t.Helper()
	pinyinCodes = m
}

func TestAbbreviate(t *testing.T) {
	cases := map[string]string{
		"RtmOpoXC":  "roxc",
		"JtrdolnXC": "jxc",
		"PqWert":    "pw",
		"Qwer Tupo Lkji": "qtl",
		"mn-op":     "m-o", // 连字符切段并保留
		"行动":        "",
		"3-Abc":     "3-a", // 符号按位置输出（在数字与字母之间），3a 仍可子序列命中
		"Hujik8":    "h8",  // 数字段保留
		"Hujik7":    "h7",
		"Hujik--":   "h--", // 符号段保留
		"Hujik++":   "h++",
		"hujik8":    "h8", // 小写名同样支持
		"Hujik24":   "h24",
		"QazWSX7":   "qwsx7",
	}
	for name, want := range cases {
		got := abbreviate(name)
		if got != want {
			t.Errorf("abbreviate(%q)=%q want %q", name, got, want)
		}
	}
}

func TestIsSubsequence(t *testing.T) {
	if !isSubsequence("roxc", "rx") {
		t.Errorf("rx should be subsequence of roxc")
	}
	if !isSubsequence("qtl", "qt") {
		t.Errorf("qt should be subsequence of qtl")
	}
	if isSubsequence("roxc", "roz") {
		t.Errorf("roz should NOT be subsequence of roxc")
	}
}

// TestIsSubsequenceChineseNoByteCrossMatch 回归：搜「我」不应命中
// 「控制面板>网络连接」。「我」的 UTF-8 字节 E6 88 91 会跨字符出现在
// 该串的字节里（控=E6 8E A7、制=E5 88 B6、网=E7 BD 91），若按字节比较
// 子序列就会误命中（用户实际遇到的 bug：输入“我”搜出“网络连接”）。
func TestIsSubsequenceChineseNoByteCrossMatch(t *testing.T) {
	if isSubsequence("控制面板>网络连接", "我") {
		t.Errorf("「我」不应是「控制面板>网络连接」的子序列（按 rune 比较）")
	}
	// 反向对照：中文子序列按字符比较应正常工作。
	if !isSubsequence("我的世界", "我") {
		t.Errorf("「我」应是「我的世界」的子序列")
	}
	if !isSubsequence("网络连接", "网接") {
		t.Errorf("「网接」应是「网络连接」的子序列")
	}
}

// TestKeywordTierChineseNoFalseTipHit 端到端复现用户场景：名称为「网络连接」、
// 描述为「控制面板>网络连接」的按钮，搜索「我」不得命中（层级必须 -100）。
func TestKeywordTierChineseNoFalseTipHit(t *testing.T) {
	setPy(t, xingdongCodes())
	nk, tk, nab, tab := buildSearchKey("网络连接", "控制面板>网络连接")
	b := &Button{
		Name:      "网络连接",
		Tip:       "控制面板>网络连接",
		NameKey:   nk,
		TipKey:    tk,
		NameAbbr:  nab,
		TipAbbr:   tab,
		SearchKey: nk + " " + tk,
	}
	if tier := keywordTier(b, "我"); tier != -100 {
		t.Errorf("搜「我」不应命中「网络连接」，实际层级 %d", tier)
	}
	// 正向对照：搜「网络」应命中名称（层级 >= 4）。
	if tier := keywordTier(b, "网络"); tier < 4 {
		t.Errorf("搜「网络」应命中名称子串，实际层级 %d", tier)
	}
}

// TestSupplementaryPlane 验证辅助平面（4 字节 UTF-8 / 2 个 UTF-16 码元）
// 字符完整走通：拼音表编译/二进制往返、搜索键、匹配、UTF-16 计数。
// 用 CJK 扩展 G 区的「𰻝」(U+30EDD) 作代表。
func TestSupplementaryPlane(t *testing.T) {
	const c = "𰻝" // U+30EDD，4 字节 UTF-8，2 个 UTF-16 码元
	if got := utf16UnitLen(c); got != 2 {
		t.Fatalf("utf16UnitLen(𰻝)=%d want 2", got)
	}
	if got := utf16UnitLen("𰻝a"); got != 3 {
		t.Fatalf("utf16UnitLen(𰻝a)=%d want 3", got)
	}
	// 拼音表编译 + 二进制往返
	dir := t.TempDir()
	txt := filepath.Join(dir, "pinyin.txt")
	bin := filepath.Join(dir, "pinyin.bin")
	if err := os.WriteFile(txt, []byte(c+"\tbiang\n"), 0644); err != nil {
		t.Fatal(err)
	}
	m, err := compilePinyinTable(txt, bin)
	if err != nil {
		t.Fatal(err)
	}
	r := []rune(c)[0]
	if codes := m[r]; strings.Join(codes, ",") != "biang" {
		t.Fatalf("编译后 𰻝 的码=%v want [biang]", codes)
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	m2, ok := decodePinyinBin(data)
	if !ok || strings.Join(m2[r], ",") != "biang" {
		t.Fatalf("bin 往返失败: ok=%v m2[𰻝]=%v", ok, m2[r])
	}
	// 搜索键 + 匹配（拼音码命名称键、原字命名称子串）
	setPy(t, m2)
	nk, _, _, _ := buildSearchKey(c, "")
	if !strings.Contains(nk, "biang") {
		t.Errorf("名称键应含拼音码 biang，实际 %q", nk)
	}
	if !strings.Contains(nk, c) {
		t.Errorf("名称键应含原字，实际 %q", nk)
	}
	b := &Button{Name: c, NameKey: nk}
	if tier := keywordTier(b, "biang"); tier < 1 {
		t.Errorf("搜 biang 应命中 𰻝 的名称键，实际层级 %d", tier)
	}
	if tier := keywordTier(b, c); tier < 4 {
		t.Errorf("搜原字应命中名称子串，实际层级 %d", tier)
	}
	// isSubsequence 对辅助平面按 rune 工作
	if !isSubsequence(c, c) {
		t.Errorf("𰻝 应是自身的子序列")
	}
}

// 行(hang xing xk hh x h) 动(dong dk d) -> 行动
func xingdongCodes() map[rune][]string {
	return map[rune][]string{
		'行': {"hang", "xing", "xk", "hh", "x", "h"},
		'动': {"dong", "dk", "d"},
	}
}

func TestBuildSearchKeyPinyin(t *testing.T) {
	setPy(t, xingdongCodes())
	nk, tk, _, _ := buildSearchKey("行动", "")
	key := nk + " " + tk
	check := func(q string) {
		if !strings.Contains(key, q) {
			t.Errorf("query %q should be substring of key: %q", q, key)
		}
	}
	check("xing")
	check("hang")
	check("xk")
	check("hh")
	check("x")
	check("xingdong")
	check("hangdong")
	check("xd")   // x(行) + d(动)
	check("hd")   // h(行) + d(动)
	check("xkdk") // 双拼 xk+dk
}

func TestSearchKeyEnglish(t *testing.T) {
	setPy(t, xingdongCodes())
	nk, _, _, _ := buildSearchKey("RtmOpoXC", "")
	// 纯英文名的名称键只含名称小写（紧凑码不再写入，见 buildSearchKey）：
	// 否则小写 roxc 走名称键子串命中，绕过缩写匹配的大小写门控。
	if !strings.Contains(nk, "rtmopoxc") {
		t.Errorf("rtmopoxc should be in key: %q", nk)
	}
	if strings.Contains(nk, "roxc") {
		t.Errorf("纯英文名的名称键不应含紧凑码 roxc（小写缩写须走大小写门控），实际 %q", nk)
	}
	// 端到端：缩写式查询需含大写且大小写敏感（keywordTier 走 Button 全套键）。
	btns := []*Button{{Name: "RtmOpoXC"}, {Name: "mn-op"}}
	buildSearchKeys(btns)
	keep, chve := btns[0], btns[1]
	for _, q := range []string{"ROXC", "ROX", "RO", "RX", "rtm"} {
		if tier := keywordTier(keep, q); tier < 0 {
			t.Errorf("RtmOpoXC 搜 %q 应命中（含大写解锁缩写），实际层级 %d", q, tier)
		}
	}
	for _, q := range []string{"roxc", "rx", "roc", "ROXCx", "ROc"} {
		if tier := keywordTier(keep, q); tier != -100 {
			t.Errorf("RtmOpoXC 搜 %q（大小写错误/跳字）不应命中，实际层级 %d", q, tier)
		}
	}
	// mn-op 全小写名称：词首输入大写可命中（MO = M+O，词首单向折叠）；
	// 小写缩写（mo）不解锁缩写层。
	if tier := keywordTier(chve, "MO"); tier < 0 {
		t.Errorf("mn-op 搜 MO（词首输入大写）应命中，实际层级 %d", tier)
	}
	if tier := keywordTier(chve, "mo"); tier != -100 {
		t.Errorf("mn-op 搜 mo（小写缩写）不应命中，实际层级 %d", tier)
	}
	if tier := keywordTier(chve, "mn"); tier != 5 {
		t.Errorf("mn-op 搜 mn 应前缀命中（tier 5），实际层级 %d", tier)
	}
}

// TestAbbrevDigitSymbolSearch 验证缩写搜索的大小写门控与去分隔符连打前缀
// （keywordTier 全套规则，经 buildSearchKeys 建键）：
//   - 含大写才解锁词边界拼接 / 缩写子序列（ROXC 命中 RtmOpoXC，roxc 不再命中）；
//   - 空格不特殊：与符号一致，QTL 命中 Qwer Tupo Lkji 而 qtl 不命中；
//   - 去分隔符连打前缀小写可用（za/zab 命中 Z-Abc_w11——符号不好打）；
//   - 跳字匹配（名称键子序列）已删除（NP8 不再命中 Hujik8）。
func TestAbbrevDigitSymbolSearch(t *testing.T) {
	setPy(t, xingdongCodes())
	names := []string{
		"Qwer Tupo Lkji", "Hujik8", "Hujik7", "Hujik--", "Hujik++",
		"hujik8", "3-Abc", "RtmOpoXC", "MinaKorti", "Z-Abc_w11", "z-abc",
		"Za-Bcd", "Cuf-Rhp", "mnop-qest", "Lobrux G FED", "RtyuLkjh",
		"abcdEfgHij", "HHmpeg QwerUI.xt8",
	}
	btns := make([]*Button, len(names))
	for i, n := range names {
		btns[i] = &Button{Index: i, Name: n}
	}
	buildSearchKeys(btns)
	byName := func(n string) *Button {
		for _, b := range btns {
			if b.Name == n {
				return b
			}
		}
		t.Fatalf("测试按钮缺失: %s", n)
		return nil
	}
	cases := []struct {
		name    string
		queries []string // 必须命中
		misses  []string // 不得命中
	}{
		// 空格分隔名称：空格不再特殊——缩写大小写敏感（QTL 命中，QTLK/
		// qtl 不命中），连打前缀小写照常
		{"Qwer Tupo Lkji", []string{"QTL", "QTLkji", "QTLk", "QT", "qwertupo", "qwe"},
			[]string{"qtl", "qtlkji", "qt", "qxtl", "QTLK", "QTs"}},
		// 驼峰/数字名：缩写需大写且大小写敏感；前缀/子串不受影响
		{"Hujik8", []string{"h", "H8", "hujik"}, []string{"h8", "HP8", "H9"}},
		{"Hujik7", []string{"H7"}, []string{"h7"}},
		// 全小写名称：词首输入大写可命中（H8 = H+8，词首单向折叠）；
		// 小写缩写不解锁；词内字母（HP8 的 P）仍严格不命中
		{"hujik8", []string{"h", "H8", "hujik"}, []string{"h8", "HP8"}},
		{"RtmOpoXC", []string{"ROXC", "ROX", "RO", "RX", "rtm"}, []string{"roxc", "rx", "Rc", "ROXCx"}},
		// 符号段原样进缩写/子串，无需大写（名称里真有这些符号）
		{"Hujik--", []string{"h-", "h--"}, nil},
		{"Hujik++", []string{"h+", "h++"}, nil},
		// 去分隔符连打前缀：小写可用（3a/za/zab——符号不好打，跳过连打）
		{"3-Abc", []string{"3a", "3-a", "3A"}, nil},
		{"Z-Abc_w11", []string{"za", "zabc", "zabcw11", "ZA"}, nil},
		{"z-abc", []string{"za", "zabc", "ZA"}, nil},
		// 混合分隔：小写连打前缀照常（NameStrip 前缀 zabcd）；跨词缩写需大写
		//（Zb 的子序列需 Z 后小写 b，名称只有大写 B，不命中）
		{"Za-Bcd", []string{"ZA", "zab", "zabc"}, []string{"Zb"}},
		// 符号分隔 + 词内前缀：CR/CRh/CRhp 命中 (C)uf-(Rhp)——首字母大写 +
		// 词内字母按序（Rh = Rhp 的前缀）；大小写敏感（Crh/cR 不命中）；
		// 连打前缀小写照常（cufrhp 命中 cuf-rhp）
		{"Cuf-Rhp", []string{"CR", "CRh", "CRhp", "cufrhp", "cuf", "Cuf"}, []string{"cr", "Crh", "cRh", "CRH"}},
		// 词边界拼接大小写敏感：MK/MKo/MKor/MKort 命中；Mk（k 应为大写 K）、
		// MKR（名称 Korti 无大写 R）、mk 均不命中；前缀小写照常
		{"MinaKorti", []string{"MK", "MKo", "MKor", "MKort", "mina", "Mina"},
			[]string{"mk", "MKa", "Mk", "MKR"}},
		// 首词全小写的驼峰名：词首输入大写可命中（AEH = A+E+H，A 折叠命中
		// abcd 的 a）；词内跳字 vsco 仍不命中
		{"abcdEfgHij", []string{"abcd", "abc", "AEH"}, []string{"vsco"}},
		// 全小写符号分隔名：词首大写缩写命中（MQe = M+Qe，用户报的 bug 回归
		// 用例）；小写缩写（mqe/mq）不解锁；词内大写（MQE 的 E）不命中
		{"mnop-qest", []string{"MQ", "MQe", "mnop", "mnop-qest"}, []string{"mqe", "mq", "MQE", "MQt"}},
		// 双大写词首+词内：HHQwerUI 命中 (HH)mpeg(Qwer)UI.xt8
		{"HHmpeg QwerUI.xt8", []string{"HHQwerUI", "HH", "HQwerUI", "hhmpeg"}, []string{"hhqwerui"}},
		// 子序列删除的回归：tel/vsco 不再跨字符跳字命中
		{"Lobrux G FED", []string{"LGF", "LG"}, []string{"tel", "lgf"}},
		{"RtyuLkjh", nil, []string{"tel"}},
	}
	for _, c := range cases {
		b := byName(c.name)
		for _, q := range c.queries {
			if tier := keywordTier(b, q); tier == -100 {
				t.Errorf("%q should match %q, 实际未命中 (abbr=%q strip=%q)", q, c.name, b.NameAbbr, b.NameStrip)
			}
		}
		for _, q := range c.misses {
			if tier := keywordTier(b, q); tier != -100 {
				t.Errorf("%q should NOT match %q, 实际层级 %d (abbr=%q strip=%q words=%v)",
					q, c.name, tier, b.NameAbbr, b.NameStrip, b.NameWords)
			}
		}
	}
}

func TestPinyinBinRoundTrip(t *testing.T) {
	m := xingdongCodes()
	path := filepath.Join(t.TempDir(), "pinyin.bin")
	if err := encodePinyinBin(path, m); err != nil {
		t.Fatalf("encode: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	m2, ok := decodePinyinBin(data)
	if !ok {
		t.Fatalf("decode failed")
	}
	if len(m2) != len(m) {
		t.Fatalf("len mismatch %d vs %d", len(m2), len(m))
	}
	for r, codes := range m {
		got, ok := m2[r]
		if !ok {
			t.Fatalf("rune %q missing", r)
		}
		if strings.Join(got, ",") != strings.Join(codes, ",") {
			t.Errorf("rune %q codes %v vs %v", r, got, codes)
		}
	}
}

func TestSearchKeyIncludesTip(t *testing.T) {
	setPy(t, xingdongCodes())
	// 名称里没有 "grp"，但备注里有 "[Group 01]"，搜索应命中备注。
	nk, tk, _, _ := buildSearchKey("动作片", "[Group 01] MySeries [01]")
	key := nk + " " + tk
	if !strings.Contains(key, "group 01") {
		t.Errorf("tip english should be in key: %q", key)
	}
	if !strings.Contains(key, "myseries") {
		t.Errorf("tip substring should be in key: %q", key)
	}
	if !strings.Contains(key, "01") {
		t.Errorf("tip digits should be in key: %q", key)
	}
	// 备注里再放一个表里有的汉字「行」，验证备注的中文也能被拼音搜到。
	nk2, tk2, _, _ := buildSearchKey("动作片", "备用入口 [行]")
	key2 := nk2 + " " + tk2
	if !strings.Contains(key2, " x ") && !strings.Contains(key2, "hang") && !strings.Contains(key2, "xing") {
		t.Errorf("tip chinese pinyin should be in key: %q", key2)
	}
}

// TestSortNameBeforeTip 验证排序：运行次数相同时，名称命中的排在仅备注命中的前面；
// 同为名称命中则按原始槽位升序。运行次数不同时次数多的在前。
func TestSortNameBeforeTip(t *testing.T) {
	mk := func(index, count int, nk, tk string) *Button {
		return &Button{
			Index:    index,
			Count:    count,
			NameKey:  nk,
			TipKey:   tk,
			NameAbbr: nk,
			TipAbbr:  tk,
		}
	}
	// 同次数(5)：a/c 名称含"开"，b 仅备注含"开"。
	a := mk(2, 5, "开", "")
	b := mk(0, 5, "", "开")
	c := mk(1, 5, "开", "开")
	a.nameHit, b.nameHit, c.nameHit = true, false, true
	res := []*Button{a, b, c}
	sortResults(res)
	// 期望：名称命中的 c(1)、a(2) 在 b(0) 之前；c、a 同命名称按 Index 升序 -> c, a, b
	if res[0] != c || res[1] != a || res[2] != b {
		t.Errorf("同次数排序应 c,a,b，实际: %d,%d,%d",
			res[0].Index, res[1].Index, res[2].Index)
	}

	// 相关性优先：a 名称命中（相关度高）应排在 b 仅备注命中（相关度低）之前，
	// 即便 b 次数更高。启动次数只在“相关度相同”时才作为次序。
	a2 := mk(2, 5, "开", "")
	b2 := mk(0, 20, "", "开")
	a2.nameHit, b2.nameHit = true, false
	res2 := []*Button{a2, b2}
	sortResults(res2)
	if res2[0] != a2 || res2[1] != b2 {
		t.Errorf("相关性优先应 a2,b2，实际: %d,%d", res2[0].Index, res2[1].Index)
	}

	// 单项查询「开」：名称含开的应在备注含开之前（与上面同次数情形一致）。
	nameOnly := mk(3, 0, "开", "")
	tipOnly := mk(4, 0, "", "开")
	nameOnly.nameHit, tipOnly.nameHit = true, false
	res3 := []*Button{tipOnly, nameOnly}
	sortResults(res3)
	if res3[0] != nameOnly || res3[1] != tipOnly {
		t.Errorf("名称命中应排在备注命中前，实际: %d,%d", res3[0].Index, res3[1].Index)
	}
}

func TestCompilePinyinTable(t *testing.T) {
	dir := t.TempDir()
	txt := filepath.Join(dir, "pinyin.txt")
	bin := filepath.Join(dir, "pinyin.bin")
	// 合法行 + 应被忽略的行（第二列非 ANSI、字段数不为 2、注释、空行）
	body := "# 注释\n" +
		"\n" +
		"行\thang\n" +
		"行\txing\n" +
		"行\txk\n" +
		"动\tdong\n" +
		"动\tdk\n" +
		"bad\t中文码\n" + // 第二列非 ANSI -> 忽略
		"onlyonefield\n" + // 字段数 != 2 -> 忽略
		";分号注释\n"
	if err := os.WriteFile(txt, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	m, err := compilePinyinTable(txt, bin)
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 {
		t.Fatalf("expect 2 hanzi, got %d (%v)", len(m), m)
	}
	want := map[rune][]string{
		'行': {"hang", "xing", "xk"},
		'动': {"dong", "dk"},
	}
	for r, codes := range want {
		got := m[r]
		if strings.Join(got, ",") != strings.Join(codes, ",") {
			t.Errorf("rune %q: got %v want %v", r, got, codes)
		}
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	m2, ok := decodePinyinBin(data)
	if !ok || len(m2) != 2 {
		t.Fatalf("bin decode: ok=%v len=%d", ok, len(m2))
	}
}

// TestClampStatusText 验证状态栏文本截断：短文本原样返回，超长文本截到上限并加省略号。
// 状态栏一旦放进超长文本，walk 的 Label 会把主窗口撑宽，所以这里必须有硬上限。
func TestClampStatusText(t *testing.T) {
	short := "匹配 3/287 项   |   页1-位3  ·  启动 12 次"
	if got := clampStatusText(short); got != short {
		t.Errorf("短文本不应被改动: %q", got)
	}
	long := strings.Repeat("备", maxStatusRunes+50)
	got := clampStatusText(long)
	if r := []rune(got); len(r) != maxStatusRunes+1 || r[len(r)-1] != '…' {
		t.Errorf("超长文本应截到 %d 字符并以 … 结尾，实际长度 %d", maxStatusRunes, len(r))
	}
	// 边界：正好等于上限时不截断。
	exact := strings.Repeat("注", maxStatusRunes)
	if clampStatusText(exact) != exact {
		t.Errorf("正好等于上限的文本不应被截断")
	}
}

// TestHasCJK 验证中英文查询区分：纯英文/数字/符号不走中文防抖，含中文才走。
func TestHasCJK(t *testing.T) {
	no := []string{"", "abcz", "n4", "N+", "qtl", "3-xy", "hello 2024", "!!"}
	yes := []string{"什么", "汉字", "abcz4中文", "中", "A中文B", "𠮷"} // 𠮷 在扩展B区（超 0x9FFF，不判定）
	for _, s := range no {
		if hasCJK(s) {
			t.Errorf("hasCJK(%q) 应为 false", s)
		}
	}
	for _, s := range yes[:len(yes)-1] {
		if !hasCJK(s) {
			t.Errorf("hasCJK(%q) 应为 true", s)
		}
	}
}

// TestPinyinNoImplicitAbbr 回归：拼音简拼不再自动派生——表里只写全拼（无单字母码）
// 时，简拼（首字母连拼）搜不出来；表里显式写了简拼码才可搜。全拼与交叉组合照常。
func TestPinyinNoImplicitAbbr(t *testing.T) {
	// 表里只有全拼：简拼 js 不应命中。
	setPy(t, map[rune][]string{
		'结': {"jie"},
		'束': {"shu"},
	})
	nk, _, nab, _ := buildSearchKey("结束", "")
	b := &Button{Name: "结束", NameKey: nk, NameAbbr: nab}
	if tier := keywordTier(b, "js"); tier != -100 {
		t.Errorf("表里无简拼码时，js 不应命中「结束」，实际层级 %d", tier)
	}
	if tier := keywordTier(b, "jieshu"); tier < 1 {
		t.Errorf("jieshu 应命中「结束」（全拼交叉组合），实际层级 %d", tier)
	}
	if nab != "" {
		t.Errorf("纯汉字名不应再生成派生简拼缩写，实际 NameAbbr=%q", nab)
	}

	// 表里显式写了简拼码：js 经交叉组合命中。
	setPy(t, map[rune][]string{
		'结': {"jie", "j"},
		'束': {"shu", "s"},
	})
	nk2, _, _, _ := buildSearchKey("结束", "")
	b2 := &Button{Name: "结束", NameKey: nk2}
	if tier := keywordTier(b2, "js"); tier < 1 {
		t.Errorf("表里显式写了简拼码时，js 应命中「结束」（交叉组合），实际层级 %d", tier)
	}
}

// TestTipCompactEnglishNotLowercase 回归：备注含中文的条目，其英文缩写
// 不得经键层紧凑码漏出小写命中（用户 bug：小写 lr 搜出
// 「LkjiRasGUI / LkjiRasGUI-视频对比工具」——旧实现把英文段
// lrgui-spdbgj 写进备注键，小写 lr 走键子串绕过了大小写门控）。
func TestTipCompactEnglishNotLowercase(t *testing.T) {
	setPy(t, map[rune][]string{
		'视': {"shi", "s"},
		'频': {"pin", "p"},
		'对': {"dui", "d"},
		'比': {"bi", "b"},
		'工': {"gong", "g"},
		'具': {"ju", "j"},
	})
	nk, tk, nab, tab := buildSearchKey("LkjiRasGUI", "LkjiRasGUI-视频对比工具")
	b := &Button{
		Name: "LkjiRasGUI", Tip: "LkjiRasGUI-视频对比工具",
		NameKey: nk, TipKey: tk, NameAbbr: nab, TipAbbr: tab,
		SearchKey: nk + " " + tk,
	}
	// 键层不含英文段紧凑码、只含中文简拼。
	if strings.Contains(tk, "lrgui") {
		t.Errorf("备注键不应含英文段紧凑码 lrgui，实际: %q", tk)
	}
	if !strings.Contains(tk, "spdbgj") {
		t.Errorf("备注键应含中文简拼 spdbgj，实际: %q", tk)
	}
	// 小写 lr：不得命中（旧 bug 的复现场景）。
	if tier := keywordTier(b, "lr"); tier != -100 {
		t.Errorf("小写 lr 不应命中 LkjiRasGUI，实际层级 %d", tier)
	}
	// 大写 LR：经 NameAbbr 子序列命中。
	if tier := keywordTier(b, "LR"); tier != 0 {
		t.Errorf("大写 LR 应命中 LkjiRasGUI（tier 0），实际层级 %d", tier)
	}
	// 中文简拼小写照常：spdb 经备注键简拼命中。
	if tier := keywordTier(b, "spdb"); tier != -3 {
		t.Errorf("小写 spdb 应经备注键简拼命中（tier -3），实际层级 %d", tier)
	}
}

// TestCrossFieldAbbrOrderNotMatch 回归：名称+备注的缩写拼接子序列已删除
// （用户 bug：小写 tzr 搜出 RTZ / Rtop Telo Zonk——拼接串
// rtzrtz 字母翻倍，子序列跨边界取字变相乱序）。乱序大小写均不得命中，
// 正序大小写照常。
func TestCrossFieldAbbrOrderNotMatch(t *testing.T) {
	nk, tk, nab, tab := buildSearchKey("RTZ", "Rtop Telo Zonk")
	b := &Button{
		Name: "RTZ", Tip: "Rtop Telo Zonk",
		NameKey: nk, TipKey: tk, NameAbbr: nab, TipAbbr: tab,
		SearchKey: nk + " " + tk,
	}
	// 乱序（t-z-r ≠ r-t-z）：小写、大写均不命中。
	if tier := keywordTier(b, "tzr"); tier != -100 {
		t.Errorf("小写 tzr（乱序）不应命中 RTZ，实际层级 %d", tier)
	}
	if tier := keywordTier(b, "TZR"); tier != -100 {
		t.Errorf("大写 TZR（乱序）不应命中 RTZ，实际层级 %d", tier)
	}
	// 正序：名称精确（tier 6）。
	if tier := keywordTier(b, "rtz"); tier != 6 {
		t.Errorf("小写 rtz 应名称精确命中（tier 6），实际层级 %d", tier)
	}
	if tier := keywordTier(b, "RTZ"); tier != 6 {
		t.Errorf("大写 RTZ 应名称精确命中（tier 6），实际层级 %d", tier)
	}
	// 正序子串：TZ 是 rtz 的连续子串，命中 tier 3（优先于子序列层）。
	if tier := keywordTier(b, "TZ"); tier != 3 {
		t.Errorf("大写 TZ 应命中名称子串（tier 3），实际层级 %d", tier)
	}
}

// TestEngFuzzyOff 验证「英文模糊搜索」开关（EngFuzzy=false）：
//   - 纯英文名称只保留前缀类命中（6/5/2）：MinaKorti 只命中 mi/mina/精确，
//     akor 子串、MK 缩写、Kor 子串全部不命中；
//   - 含中文的名称不受影响：拼音简拼/全拼（NameKey 子串层）照常命中。
func TestEngFuzzyOff(t *testing.T) {
	setPy(t, xingdongCodes())
	prev := activeCfg
	activeCfg = &Config{EngFuzzy: false}
	defer func() { activeCfg = prev }()

	btns := []*Button{{Name: "MinaKorti"}, {Name: "行动"}}
	buildSearchKeys(btns)
	mk, act := btns[0], btns[1]

	// 纯英文名：只前缀/精确。
	for _, q := range []string{"m", "mi", "min", "minak", "minakorti", "MinaKorti"} {
		if tier := keywordTier(mk, q); tier == -100 {
			t.Errorf("关闭模糊搜索后 MinaKorti 搜 %q 应前缀命中，实际未命中", q)
		}
	}
	for _, q := range []string{"akor", "MK", "mk", "MKorti", "Mk", "ort", "Kor"} {
		if tier := keywordTier(mk, q); tier != -100 {
			t.Errorf("关闭模糊搜索后 MinaKorti 搜 %q 不应命中（只前缀），实际层级 %d", q, tier)
		}
	}
	// 含中文名称：拼音搜索不受影响（xk 简拼经名称键子串命中）。
	for _, q := range []string{"x", "xing", "xingdong", "xk"} {
		if tier := keywordTier(act, q); tier == -100 {
			t.Errorf("关闭模糊搜索后「行动」搜 %q 应命中（拼音不受影响），实际未命中", q)
		}
	}
	if tier := keywordTier(act, "ab"); tier != -100 {
		t.Errorf("关闭模糊搜索后「行动」搜 ab 不应命中，实际层级 %d", tier)
	}
}
