package main

import (
	"testing"
)

// 复现用户场景：名称完整输入却被埋在第 5 位。
// 模拟：ZioKop（精确匹配）+ 几个“名称里能模糊命中 ziokop”的条目。
func TestRelevanceExactFirst(t *testing.T) {
	mk := func(index int, name, nk, tk, nab, tab string) *Button {
		return &Button{Index: index, Name: name, NameKey: nk, TipKey: tk, NameAbbr: nab, TipAbbr: tab, SearchKey: nk + " " + tk}
	}
	// ZioKop：名称精确匹配 ziokop -> tier 6
	target := mk(20, "ZioKop", "ziokop ", "", "zk", "")
	// 中文程序“子哦阔普”，拼音码里 ziokop 是子序列 -> tier 2
	zh := mk(1, "子哦阔普", "zi o kuo pu zio kop ", "", "zokp", "")
	// 另一个无关名称的程序（不命中）
	other := mk(2, "LkjiQwe", "lkjiqwe ", "", "lq", "")
	// 备注里含 zi 的程序 -> 仅备注命中
	tip := mk(3, "Xyz", "xyz ", "ziokop helper", "x", "zh")

	buttons := []*Button{other, zh, tip, target}

	for _, q := range []string{"ziokop", "zio", "zi"} {
		res := filterForTest(buttons, q)
		sortResults(res)
		if len(res) == 0 || res[0] != target {
			t.Errorf("query %q: 期望 ZioKop 首位，实际首位=%s (共%d条)",
				q, firstName(res), len(res))
		}
	}

	// 仅提示信息命中也应能搜到（回归防护：3f3e5a2 曾把 -1~-5 的备注命中当
	// 未命中剔除，导致搜提示信息里的词完全无结果）。
	if res := filterForTest(buttons, "helper"); len(res) != 1 || res[0] != tip {
		t.Errorf("query %q: 期望仅命中提示信息的 Xyz 出现在结果中，实际=%s (共%d条)",
			"helper", firstName(res), len(res))
	}
}

func filterForTest(buttons []*Button, q string) []*Button {
	kws := splitKw(q)
	var res []*Button
	for _, b := range buttons {
		best := 6
		sum := 0
		ok := true
		for _, kw := range kws {
			t := keywordTier(b, kw)
			if t == -100 { // 只有 -100 是未命中；负数是备注/兜底/位置命中要保留
				ok = false
				break
			}
			sum += t
			if t < best {
				best = t
			}
		}
		if ok {
			b.score = best
			b.scoreSum = sum
			b.nameHit = best >= 0
			res = append(res, b)
		}
	}
	return res
}

func splitKw(q string) []string { return []string{q} }

func firstName(res []*Button) string {
	if len(res) == 0 {
		return "(空)"
	}
	return res[0].Name
}

// TestSearchByPosition 验证「按位置搜索」：页面名/子菜单名/网格坐标等位置文本
// 可作为关键词命中（tier -7），且优先级最低——排在名称/备注/跨字段命中之后。
func TestSearchByPosition(t *testing.T) {
	mk := func(index int, name, posKey string) *Button {
		return &Button{Index: index, Name: name, PositionKey: posKey}
	}
	onText := mk(0, "记事本", "文本 → [2,3]")  // 位置命中：页面「文本」
	other := mk(1, "计算器", "工具 → [1,1]")   // 位置不匹配
	named := mk(2, "文本编辑器", "工具 → [1,2]") // 名称命中，应排在位置命中之前

	// 位置命中层级必须是 -7（最低，但不是未命中）
	if tier := keywordTier(onText, "文本"); tier != -7 {
		t.Errorf("位置命中层级期望 -7，实际 %d", tier)
	}
	// 位置不匹配的按钮不进入结果
	if res := filterForTest([]*Button{other}, "文本"); len(res) != 0 {
		t.Errorf("位置不含关键词的按钮不应被搜到，实际=%d 条", len(res))
	}
	// 同时命中时，名称命中排前、位置命中排后（最低优先级）
	buttons := []*Button{onText, other, named}
	res := filterForTest(buttons, "文本")
	sortResults(res)
	if len(res) != 2 {
		t.Fatalf("期望 2 条结果，实际 %d 条", len(res))
	}
	if res[0] != named {
		t.Errorf("期望名称命中的「文本编辑器」排第一，实际首位=%s", firstName(res))
	}
	if res[1] != onText {
		t.Errorf("期望位置命中的「记事本」排第二，实际=%s", firstName(res[1:]))
	}
}

// TestWordBoundaryRank 验证词边界匹配（tier 4）的排序与大小写门控：
// 驼峰名（MokPunj）的词首拼接需要关键词含大写（MPunj），小写 mpunj 不再
// 命中（空格不豁免，规则与符号分隔名一致，见 keywordTier）；含空格的
// Campunj O 依旧被子串命中。排序上 MPunj 的词边界命中(4)压过子串命中(3)。
// 用户反馈演变：驼峰词首输入原本小写可用，后收紧为缩写式匹配需大写。
func TestWordBoundaryRank(t *testing.T) {
	btns := []*Button{
		{Index: 5, Name: "MokPunj"},  // 词边界命中：[mok punj]，"MPunj" = m+punj
		{Index: 0, Name: "Campunj O"}, // 子串命中："mpunj" 在 campunj 里
		{Index: 9, Name: "Qwerty"},    // 不命中
	}
	buildSearchKeys(btns)
	boundary, sub, other := btns[0], btns[1], btns[2]

	// 层级断言：词边界(4) > 名称子串(3)；小写 mpunj 对驼峰名不再命中
	if tier := keywordTier(boundary, "MPunj"); tier != 4 {
		t.Errorf("MokPunj 搜 MPunj 应为词边界层级 4，实际 %d", tier)
	}
	if tier := keywordTier(boundary, "mpunj"); tier != -100 {
		t.Errorf("MokPunj 搜 mpunj（小写）不应命中，实际层级 %d", tier)
	}
	if tier := keywordTier(sub, "mpunj"); tier != 3 {
		t.Errorf("Campunj O 搜 mpunj 应为子串层级 3，实际 %d", tier)
	}
	// 词边界负面样本：Campunj 的词表拼不出 mpunj（c 开头）
	if isPrefixConcat(sub.NameWords, "mpunj") {
		t.Errorf("Campunj O 的词表不应拼出 mpunj")
	}
	// 排序断言：MPunj 查询下 MokPunj 首位（词边界 4 压子串 3），Campunj O
	// 次之，Qwerty 不在结果；mpunj 查询下 MokPunj 不再出现。
	res := filterForTest([]*Button{sub, boundary, other}, "MPunj")
	sortResults(res)
	if len(res) != 2 {
		t.Fatalf("期望 2 条结果，实际 %d 条", len(res))
	}
	if res[0] != boundary {
		t.Errorf("期望 MokPunj 排第一，实际首位=%s", firstName(res))
	}
	if res[1] != sub {
		t.Errorf("期望 Campunj O 排第二，实际=%s", firstName(res[1:]))
	}
	if res := filterForTest([]*Button{sub, boundary, other}, "mpunj"); len(res) != 1 || res[0] != sub {
		t.Errorf("小写 mpunj 应仅命中 Campunj O，实际 %d 条", len(res))
	}
}

// TestFileNameSearch 验证目标文件基名参与匹配（用户放宽：不限 exe，仅排除
// 特殊程序串）：标签是中文、目标是英文名时（「截图工具」→ AaaBbb.exe），本地
// 搜文件名应命中；文件夹/lnk 等真实路径也参与；URL/AppID 形态不参与。
func TestFileNameSearch(t *testing.T) {
	btns := []*Button{
		{Name: "截图工具", ResolvedFile: `D:\Tools\AaaBbb.exe`},
		{Name: "官网", ResolvedFile: "https://example.com/Setup.exe"}, // URL 即使 .exe 结尾也不参与
		{Name: "文档", ResolvedFile: `D:\Docs\doc`},                   // 文件夹也参与（用户放宽）
		{Name: "商店应用", ResolvedFile: ""},                            // UWP/AppID：ResolvedFile 恒为空
	}
	buildSearchKeys(btns)

	// 文件名（不带/带扩展名）都能命中「截图工具」（层级 >= 1）
	if tier := keywordTier(btns[0], "aaabbb"); tier < 1 {
		t.Errorf("搜 aaabbb 应命中「截图工具」的文件名键，实际层级 %d（FileKey=%q）", tier, btns[0].FileKey)
	}
	if tier := keywordTier(btns[0], "aaabbb.exe"); tier < 1 {
		t.Errorf("搜 aaabbb.exe 应命中「截图工具」的文件名键，实际层级 %d", tier)
	}
	// 文件夹目标参与：搜 doc 命中「文档」
	if tier := keywordTier(btns[2], "doc"); tier < 1 {
		t.Errorf("搜 doc 应命中「文档」的文件名键（文件夹参与），实际层级 %d", tier)
	}
	// 排除项：URL 与空目标（UWP/AppID）不参与文件名匹配
	if tier := keywordTier(btns[1], "setup"); tier != -100 {
		t.Errorf("URL 目标不应参与文件名匹配，实际层级 %d", tier)
	}
	if tier := keywordTier(btns[3], "immersive"); tier != -100 {
		t.Errorf("空目标（UWP/AppID）不应参与文件名匹配，实际层级 %d", tier)
	}
	// fileSearchKey 直接断言：无分隔符的裸串（AppID/PIDL 防御）返回空
	if got := fileSearchKey("FakeApp.ZzzYyy_0123456789abc!Fake.App"); got != "" {
		t.Errorf("AppUserModelID 形态不应产出搜索键，实际 %q", got)
	}
	if got := fileSearchKey("14001f706806"); got != "" {
		t.Errorf("十六进制 PIDL 形态不应产出搜索键，实际 %q", got)
	}
}

// TestFileKeyNoSubsequenceLeak 复现用户反馈的误匹配：搜 "qtlefg" 命中
// abcdEfgHij（虚构名，复现原报告形态）。根因是 exe 基名曾拼进
// NameKey，同一字母序列在键里重复三次，子序列层（tier -1）跨段拼凑出
// 垃圾匹配。FileKey 独立字段只做前缀/子串后，该误匹配必须消失。
func TestFileKeyNoSubsequenceLeak(t *testing.T) {
	btns := []*Button{
		{Name: "abcdEfgHij", ResolvedFile: `D:\Tools\abcdEfgHij.exe`},
		{Name: "Qtlefg", ResolvedFile: `C:\Tools\qtlefg.exe`},
	}
	buildSearchKeys(btns)

	// 负面断言：qtlefg 不是 abcdEfgHij 的任何命中
	if tier := keywordTier(btns[0], "qtlefg"); tier != -100 {
		t.Errorf("搜 qtlefg 不应命中 abcdEfgHij（子序列跨段泄漏），实际层级 %d（NameKey=%q FileKey=%q）",
			tier, btns[0].NameKey, btns[0].FileKey)
	}
	// 正面断言：真正的 Qtlefg 仍命中（名称精确 tier 6）
	if tier := keywordTier(btns[1], "qtlefg"); tier != 6 {
		t.Errorf("搜 qtlefg 应命中 Qtlefg 名称精确（tier 6），实际 %d", tier)
	}
	// FileKey 自身功能不回退：文件名子串仍命中（tier 1）——标签=文件名时
	// 纯文件名查询走更高的名称层（如 abcdefghij = 名称前缀 5），用带
	// 扩展名的查询隔离出 FileKey 层（名称不含 ".exe"）。
	if tier := keywordTier(btns[0], "efghij.exe"); tier != 1 {
		t.Errorf("搜 efghij.exe 应命中文件名子串（tier 1），实际 %d", tier)
	}
}

// TestSortScoreSumTiebreak 验证次级评分：主评分（最弱关键词层级）相同时，
// 层级之和高的（词词都强命中）排前；主评分高者无论和多少都排最前。
func TestSortScoreSumTiebreak(t *testing.T) {
	mk := func(min, sum int) *Button {
		return &Button{score: min, scoreSum: sum}
	}
	higherMin := mk(5, 5) // 主评分 5：压过一切主评分 4
	strong := mk(4, 9)    // 主评分 4，和 9（词词都强，如 4+5）
	weak := mk(4, 5)      // 主评分 4，和 5（一个强其余弱）
	res := []*Button{weak, strong, higherMin}
	sortResults(res)
	if res[0] != higherMin {
		t.Errorf("主评分 5 应排第一，实际 %v", res[0])
	}
	if res[1] != strong || res[2] != weak {
		t.Errorf("同主评分应按层级之和降序（strong→weak），实际顺序错乱")
	}
}
