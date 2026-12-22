package main

import (
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// buildSearchKeys 并行为所有按钮生成拼音搜索串。
func buildSearchKeys(buttons []*Button) {
	n := len(buttons)
	if n == 0 {
		return
	}
	workers := runtime.NumCPU()
	if workers > n {
		workers = n
	}
	if workers < 1 {
		workers = 1
	}
	var wg sync.WaitGroup
	chunk := (n + workers - 1) / workers
	for w := 0; w < workers; w++ {
		start := w * chunk
		end := start + chunk
		if start >= n {
			break
		}
		if end > n {
			end = n
		}
		wg.Add(1)
		go func(lo, hi int) {
			defer wg.Done()
			for i := lo; i < hi; i++ {
				nk, tk, nab, tab := buildSearchKey(buttons[i].Name, buttons[i].Tip)
				// 小写名称/备注一并预计算：搜索热路径复用，免去每键重复 ToLower
				// 分配（keywordTier 直接读，见 claunch.go Button.NameLower）。
				buttons[i].NameLower = strings.ToLower(buttons[i].Name)
				buttons[i].TipLower = strings.ToLower(buttons[i].Tip)
				// 去分隔符连打串一并预计算（qd 命中 Q-Dir：见 Button.NameStrip）。
				buttons[i].NameStrip = stripSeparators(buttons[i].Name)
				// 目标文件基名独立成键（不限 exe，仅排除特殊串，见 fileSearchKey）：
				// 标签是中文、目标是英文名时（「截图工具」→ AaaBbb.exe），本地搜
				// 文件名也能命中（层级 2/1，低于标签命中——标签仍是主要识别名）。
				// 不拼进 NameKey：见 Button.FileKey 注释（子序列层误匹配）。
				buttons[i].FileKey = fileSearchKey(buttons[i].ResolvedFile)
				buttons[i].NameKey = nk
				buttons[i].TipKey = tk
				buttons[i].NameAbbr = nab
				buttons[i].TipAbbr = tab
				// 词表（驼峰/符号切词，保留原始大小写）：词边界匹配
				// （tier 4，大小写敏感）使用。
				buttons[i].NameWords = nameWords(buttons[i].Name)
				// 组合键保留，供跨字段子串匹配回退（tier -6，见 keywordTier）。
				buttons[i].SearchKey = nk + " " + tk
				// 位置搜索串（页面名/网格坐标/子菜单名小写，见 positionSearchKey）：
				// 供 keywordTier 的位置命中（tier -7，相关度最低）使用。
				buttons[i].PositionKey = positionSearchKey(buttons[i])
			}
		}(start, end)
	}
	wg.Wait()
}

// fileSearchKey 返回目标文件的搜索键（小写基名两份：含扩展名 + 去扩展名，
// 空格分隔），存入 Button.FileKey 供 keywordTier 的前缀/子串命中（tier 2/1）。
// 目标不限 exe（用户放宽：exe / lnk / 文件夹 / 文档等真实路径都参与），
// 仅排除特殊程序串：
//   - 空串：UWP / AppUserModelID / 十六进制 PIDL / CSIDL 特殊文件夹
//     （见 claunch.go 加载处——它们不 resolvePath，ResolvedFile 恒为空）；
//   - 含 "://"：URL / 协议按钮（https://、myapp:// 等）；
//   - 无路径分隔符：不是文件路径的裸串（防御漏判的 AppID / PIDL 形态）。
func fileSearchKey(file string) string {
	if file == "" {
		return ""
	}
	f := strings.ToLower(file)
	if strings.Contains(f, "://") || !strings.ContainsAny(f, `\/`) {
		return ""
	}
	base := filepath.Base(f)
	if base == "" || base == "." || base == "/" || base == `\` {
		return ""
	}
	if ext := filepath.Ext(base); ext != "" {
		if stem := strings.TrimSuffix(base, ext); stem != "" && stem != "." {
			return base + " " + stem
		}
	}
	return base
}

// isSearchable 判断按钮是否进入搜索/展示列表（与 CLaunch 的显示条件保持
// 一致，只收录「可启动」的按钮）：
//   - 子菜单容器（IsSubMenu）没有可执行目标，不出现在搜索结果里；
//   - 特殊文件夹（IsSpecialFolder，Type 低半字节==6 或 7：6=PIDL、7=AppID）
//     始终显示——File 是十六进制 PIDL / AppUserModelID，没有真实文件路径，
//     但按钮要可搜索、可启动：路径不解析（ResolvedFile 留空）、悬停气泡
//     也不显示路径，启动走 launchSpecial；
//   - 其余必须有解析出的目标文件或参数。
//
// 这里只用于「展示/搜索」过滤；调试解析输出（-dump）见 main.go 的 runDump。
func isSearchable(b *Button) bool {
	if b.IsSubMenu {
		return false
	}
	if b.IsSpecialFolder {
		return true
	}
	return b.ResolvedFile != "" || b.Parameter != ""
}

// sortResults 对搜索结果排序。优先级：
//  1. 相关性评分 score 降序（= 全部关键词中最弱一级的层级；精确 > 前缀 >
//     词边界拼接/连打前缀 > 子串 > 缩写子序列 > 仅备注命中）；
//  2. 同评分（最弱层级相同）按 scoreSum（各关键词层级之和）降序——
//     多个关键词都强命中的排前（5+4 压过 5+3）；
//  3. 命中名称优先于仅命中备注（score 已体现，这里兜底）；
//  4. 「按启动次数排序」开启时，同评分内按运行次数降序；
//  5. 仍相同按原始槽位（Index）升序，保证顺序稳定可预期。
//
// 评分与命中来源存在每个按钮的 score / nameHit 字段上（随元素一起被排序，不会错位）。
//
// 这样即使启动次数都是 0，精确/前缀匹配也总能压过模糊匹配；启动次数只在
// 「相关度相同」时才作为次序（见 Config.sortByLaunchCount）。
func sortResults(res []*Button) {
	sort.SliceStable(res, func(i, j int) bool {
		if res[i].score != res[j].score {
			return res[i].score > res[j].score
		}
		if res[i].scoreSum != res[j].scoreSum {
			return res[i].scoreSum > res[j].scoreSum
		}
		if res[i].nameHit != res[j].nameHit {
			return res[i].nameHit
		}
		if activeCfg.sortByLaunchCount() && res[i].Count != res[j].Count {
			return res[i].Count > res[j].Count
		}
		return res[i].Index < res[j].Index
	})
}

// keywordTier 返回单个关键词 kw 对按钮 b 的命中层级（越高越相关）。
// kw 保留用户输入的原始大小写：含大写字母（keywordHasUpper）才解锁
// 「缩写式」匹配（词边界拼接 / 缩写子序列），小写输入只走前缀 / 子串 /
// 去分隔符连打前缀。空格不特殊：与符号一样只是普通分隔符，带空格的名称
//（Qwer Tupo Lkji）与符号分隔的名称（Z-Abc）规则完全一致。
//
// 缩写式匹配大小写敏感：词首字母允许「输入大写、名称小写」（缩写输入
// 惯例用大写：mnop-qest 的 MQe = M+Qe 命中），词内字母逐字节精确——
// MK 命中 (M)ina(K)orti，Mk（k 应为大写 K）与 MKr（名称 Korti 无大写 R）
// 均不命中；CRh / CRhp 命中 (C)uf-(Rhp)（词首后的词内字母也可按序取）。
//
// 关键设计：干净名称的匹配层级高于「名称键（含拼音码）」匹配，这样
// 像 XyzZip 这种英文程序在搜 "xy"/"xyz" 时，能压过拼音码恰好以 xy 开头的
// 中文程序（后者只命中名称键前缀，层级更低）。
//
//	 6 = 干净名称精确（名称小写 == kw）
//	 5 = 干净名称前缀（名称以 kw 开头）
//	 4 = 词边界前缀拼接（kw 与名称若干连续词的前缀拼接一致，见 isPrefixConcat：
//	      "MKo" = M+Ko 命中 MinaKorti——驼峰词首习惯输入，压过子串命中）
//	      或去分隔符连打前缀（kw 去符号后是 NameStrip 的前缀：za / zab /
//	      cufrhp 命中 Z-Abc / cuf-rhp——符号不好打，跳过分隔符连打名称，
//	      小写可用）
//	 3 = 干净名称子串（名称里包含 kw）
//	 2 = 名称键前缀（NameKey 以 kw 开头，可能是拼音首码）
//	 1 = 名称键子串（NameKey 里包含 kw；中文简拼 xk → xkd 依赖此层）
//	 0 = 名称缩写子序列（需 kw 含大写；纯英文名按完整名称大小写敏感子序
//	      列：MK 命中 MinaKorti；含中文名沿用 NameAbbr 小写子序列——拼音
//	      码天然小写，无法要求用户输入大写）
//	-2 = 备注前缀/备注精确
//	-3 = 备注子串（备注里包含 kw）
//	-4 = 备注缩写子序列（需 kw 含大写）
//	-6 = 跨字段兜底命中（SearchKey 含 kw，仅子串、保序不跳字）
//	-7 = 位置命中（PositionKey 含 kw，相关度最低，仅在名称/备注/兜底都未命中时）
//	-100 = 未命中（该关键词不匹配，整条不参与结果）
//
// 「英文模糊搜索」开关（EngFuzzy，默认开）关闭时：纯 ASCII 名称进入
// strict 模式——名称侧只保留精确/前缀类命中（6/5/2），跳过 4/3/1/0 与
// 跨字段 -6（SearchKey 含小写英文名会泄漏子串）；备注层 -2/-3/-4 与位置
// -7 不受 strict 影响（备注可能是中文，拼音搜索依赖子串层，且相关度低、
// 不干扰前缀优先）。含中文的名称不受影响——拼音简拼（NameKey 子串）与
// 混合缩写（NameAbbr）都依赖子串层。
//
// 已删除的层级：名称键/备注键子序列（原 -1/-5）。子序列允许跨字符跳字
// 拼凑（tel 命中 Lobrux G FED、qtlefg 命中 abcdEfgHij 的根因），
// 缩写场景由 0/-4 的「缩写子序列」（仅词首字母串）覆盖，跳字匹配不再支持。
//
// 名称命中 = 层级 >= 0（含名称缩写子序列）；备注/位置/跨字段命中更低。
func keywordTier(b *Button, kw string) int {
	// 预计算小写（buildSearchKeys 生成）为主；空串兜底现场 ToLower，
	// 覆盖未走 buildSearchKeys 的按钮（如 Everything 候补行，虽不进搜索）。
	name := b.NameLower
	if name == "" {
		name = strings.ToLower(b.Name)
	}
	nk := b.NameKey
	tip := b.TipLower
	if tip == "" {
		tip = strings.ToLower(b.Tip)
	}
	tk := b.TipKey
	// 大小写门控：kw 含大写才解锁缩写式匹配（词边界拼接 / 缩写子序列）。
	lkw := strings.ToLower(kw)
	upper := keywordHasUpper(kw)
	// 英文模糊搜索关闭 + 纯 ASCII 名称 = strict：只保留前缀类命中
	//（6/5/2）。含中文的名称不受影响（拼音简拼写进 NameKey 子串层）。
	strict := !activeCfg.engFuzzy() && !containsNonASCII(b.Name)
	// —— 干净名称匹配（相关度最高）——
	if name == lkw {
		return 6
	}
	if strings.HasPrefix(name, lkw) {
		return 5
	}
	// 词边界前缀拼接：大小写敏感（kw 原样传入，与保留大小写的词表比较）。
	if !strict && upper && len(b.NameWords) > 0 && isPrefixConcat(b.NameWords, kw) {
		return 4
	}
	// 去分隔符连打前缀：跳过符号/空白连打名称（qd 命中 Q-Dir），小写可用。
	// kw 去符号后为空（纯符号查询）不适用，交给子串层。
	if !strict {
		if kws := stripSeparators(kw); kws != "" && strings.HasPrefix(b.NameStrip, kws) {
			return 4
		}
		if strings.Contains(name, lkw) {
			return 3
		}
	}
	// —— 名称键匹配（含拼音码，相关度次之）——
	// FileKey（目标 exe 基名）与名称键并行同层：前缀 tier 2 / 子串 tier 1，
	// 不设子序列层（见 Button.FileKey 注释——避免跨段垃圾子序列匹配）。
	if strings.HasPrefix(nk, lkw) || strings.HasPrefix(b.FileKey, lkw) {
		return 2
	}
	if !strict && (strings.Contains(nk, lkw) || strings.Contains(b.FileKey, lkw)) {
		return 1
	}
	if !strict && upper {
		// 纯英文名：完整名称（保留大小写）的子序列，大小写敏感。
		// 含中文名：NameAbbr（小写缩写 + 拼音混合码）小写子序列（现状）——
		// 拼音码天然小写，无法要求用户输入与名称大小写一致。
		if containsNonASCII(b.Name) {
			if isSubsequence(b.NameAbbr, lkw) {
				return 0
			}
		} else if isSubsequence(b.Name, kw) {
			return 0
		}
	}
	// —— 备注匹配（相关度低；不受英文模糊开关影响——备注可能是中文，
	// 拼音搜索依赖 -3 层，且命中相关度最低不干扰前缀优先）——
	if strings.HasPrefix(tk, lkw) || strings.HasPrefix(tip, lkw) {
		return -2
	}
	if strings.Contains(tk, lkw) || strings.Contains(tip, lkw) {
		return -3
	}
	if upper && isSubsequence(b.TipAbbr, lkw) {
		return -4
	}
	// —— 跨字段兜底（仍算命中，相关度次低）——
	// 只做 SearchKey 子串（连续、保序）；Abbr 子序列层已删除：名称+备注
	// 缩写拼接后字母翻倍，子序列跨边界取字等于变相乱序（小写 rtz 命中
	// RTZ + RtyuTzx 的 rtztzx），与已删的 -1/-5 同属
	// 跳字拼凑垃圾匹配。跨字段缩写场景不再支持，按字段缩写由 0/-4 覆盖。
	// strict（英文模糊关 + 纯英文名）时跳过：SearchKey 含小写英文名，
	// 子串会绕过「只前缀」的限制。
	if !strict && strings.Contains(b.SearchKey, lkw) {
		return -6
	}
	// —— 位置命中（相关度最低）：位置文本（页面名/网格坐标/子菜单名）含 kw ——
	// 名称/备注/跨字段都未命中才到达这里；位置未知（PositionKey 为空）不参与。
	if b.PositionKey != "" && strings.Contains(b.PositionKey, lkw) {
		return -7
	}
	return -100
}

// joinedPositions 把按钮的全部位置用「；」连接成一行。
// 合并「同一程序多个位置」后，一个按钮可能出现在多个位置，这里全部列出。
func joinedPositions(b *Button) string {
	if len(b.Positions) == 0 {
		if b.Position != "" {
			return b.Position
		}
		return "(未知)"
	}
	return strings.Join(b.Positions, "；")
}

// positionSearchKey 生成按钮的「位置搜索串」（页面名 / 网格坐标 / 子菜单名的
// 小写拼接，即 joinedPositions 的显示文本），供 keywordTier 的位置命中
// （tier -7，相关度最低）使用。位置未知（"(未知)"）时不参与位置搜索。
func positionSearchKey(b *Button) string {
	p := joinedPositions(b)
	if p == "(未知)" {
		return ""
	}
	return strings.ToLower(p)
}
