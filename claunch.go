package main

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"claunch-search/libs/walk"
)

// Button 对应 CLaunch.ini 里的一个 [BtnNNN] 节区。
// 顺序即为它在文件中的出现顺序，与 ClIcons.bin 的槽位一一对应（已验证）。
type Button struct {
	Index int

	Name      string
	Tip       string
	File      string
	Parameter string
	Directory string
	IconFile  string
	IconIndex int

	// 覆盖图标（Overlay）：CLaunch 可为按钮叠加一个小图标（如「结束PS」上的红 X）。
	// bin 里叠加图是独立的一条记录，显示时按这些参数合成到主图标上，不预先合并。
	// Overlay1* = 按钮套（大图标），Overlay2* = 菜单套（列表小图标），两组参数互相独立。
	// OverlayIcon 为空表示未启用。
	// 参数语义与定位公式见 _re/CLaunch_图标渲染规格_语言无关.md。
	OverlayIcon     string
	OverlayIdx      int
	Overlay1Size    int
	Overlay1BasePos int
	Overlay1OffsetX int
	Overlay1OffsetY int
	Overlay2Size    int
	Overlay2BasePos int
	Overlay2OffsetX int
	Overlay2OffsetY int

	Type string

	IsSubMenu bool
	IsAdmin   bool
	// IsStandardUser 表示 CLaunch2 级别：以标准用户身份运行
	// （Type 第 3 个字符 == '2'，如 00200001）。程序本体是管理员时，
	// 连带启动的程序也降权到标准用户（见 privilege.go 的 launchStandardUser）。
	IsStandardUser bool

	// IsURL 表示 CLaunch 的「URL / 协议」按钮（Type 低半字节 == 4，如 https://...、
	// myapp://...）。File 不是文件系统路径，不能当相对路径
	// 解析；启动时原串交给 ShellExecute 按协议打开（见 launch.go）。
	IsURL bool

	// IsSpecialFolder 表示 CLaunch 的「特殊文件夹 / 商店应用」类按钮
	// （Type 低半字节 == 6 或 7：6=十六进制 PIDL，如控制面板 / 我的电脑；
	// 7=AppUserModelID 文本，如 pkgfamily!appid）。
	// 它的 File 字段不是真实文件路径，不能当相对路径解析。
	// 这类按钮要可搜索、可启动：启动走 launchSpecial（见 special.go）按 shell 项方式拉起，
	// 路径不解析、悬停气泡也不显示路径。
	IsSpecialFolder bool

	// SpecialKind 标记 File 的具体格式，决定 launchSpecial 用哪种方式启动：
	//   1=specialPIDL（十六进制 ITEMIDLIST，如 14001f7068...）
	//   2=specialAppID（AppUserModelID，如 pkgfamily!appid）
	//   3=specialOther（其它，兜底按原串/shell 协议启动）
	//   4=specialCSIDL（Type 高字节 0x20，低字节是 CSIDL 值，File 为空）
	// 因为 CLaunch.ini 里 Type 常排在 File 之前，SpecialKind 在解析完成后统一计算。
	SpecialKind int

	// CSIDL 特殊文件夹：Type 含 0x2000 标志（CSIDL_FLAG_DONT_UNEXPAND，如 00002011），
	// 低字节 xx 即 Windows CSIDL 值（如 0x00 桌面、0x11 此电脑、0x0a 回收站）。
	// 这类按钮 File/Parameter/Directory 全空，没有真实路径，启动走 launchSpecial
	// 的 specialCSIDL 分支（见 special.go）。-1 表示不是 CSIDL 类。
	CSIDL int

	// 所属标签页名称（如 Home、Page2），用于悬停提示显示「按钮位置」
	Page string
	// 按钮位置描述，如 "Home → [1,3]"（v4.20 用 ViewMode1Pos 坐标 +1）
	Position string

	// InSubMenu 标记该按钮位于某个子菜单内部（而非标签页主网格）。
	// SubMenuName 是该子菜单的名称（如 "Word"），用于悬停提示标注「子菜单：Word」。
	// 子菜单内的按钮自身没有网格坐标，位置由所属子菜单按钮的位置 + 子菜单名拼成，
	// 例如 "Home → [1,3]  | 子菜单：Word"（与 CLsearch 的解析行为一致）。
	InSubMenu   bool
	SubMenuName string
	// 合并「同一程序放在多个位置」后，这里保存全部位置；悬停气泡用「；」分隔展示。
	Positions []string

	// 相对 CLaunch.exe 目录解析后的绝对路径
	ResolvedFile string
	ResolvedDir  string

	// 搜索用：名称 + 全拼 + 简拼 + 备注 的小写组合串（用于命中判断，兼容旧行为）
	SearchKey string

	// 名称 / 备注 分开建索引，用于「命中名称的排在命中备注之前」的排序：
	//   NameKey / TipKey 是小写 + 拼音码串（子串匹配）；
	//   NameAbbr / TipAbbr 是各自的英文缩写（子序列匹配）。
	NameKey  string
	TipKey   string
	NameAbbr string
	TipAbbr  string
	// FileKey 是目标文件基名的搜索键（"aaabbb aaabbb.exe"，见 search.go 的
	// fileSearchKey）：标签是中文、目标是英文名时供文件名前缀/子串命中
	// （tier 2/1）。不限 exe，仅排除特殊程序串（UWP / AppID / PIDL / URL，
	// 见 fileSearchKey 注释）。独立字段、不拼进 NameKey——NameKey 的子序列层
	// （tier -1）对键长敏感，追加基名会让同一字母序列重复三次，跨段拼出垃圾
	// 匹配（qtlefg 命中 abcdEfgHij：q-t-l 走名称段、e-f-g 走基名段）。
	// FileKey 只做前缀/子串匹配，无子序列层。
	FileKey string
	// NameWords 是名称按驼峰/数字/符号切出的英文单词列表（小写，见 pinyin.go
	// 的 nameWords）：AaaBbb -> [aaa bbb]，Abc Def -> [abc def]。
	// 供 keywordTier 的词边界匹配（tier 4："ABbb" = a+bbb 命中 AaaBbb——
	// 需关键词含大写，空格不豁免，见 keywordTier）使用；
	// buildSearchKeys 一次性生成。汉字不进词表（拼音码层级已覆盖）。
	NameWords []string
	// NameStrip 是名称去掉全部非字母数字字符（符号/空白）后的小写串
	// （Z-Abc_x64 -> zabcx64），供 keywordTier 的「去分隔符连打前缀」
	// （tier 4，小写可用：za / zab / zabcx64 命中 Z-Abc_x64——符号不好打，
	// 用户跳过分隔符连打名称算强信号）使用；buildSearchKeys 一次性生成。
	NameStrip string
	// PositionKey 是位置搜索串（小写，见 search.go 的 positionSearchKey）：页面名 /
	// 网格坐标 / 子菜单名。供 keywordTier 的位置命中（tier -7，相关度最低）使用；
	// 由 buildSearchKeys 一次性生成，位置未知（"(未知)"）时为空串（不参与位置匹配）。
	PositionKey string

	// 预计算的小写名称/备注：搜索热路径按按键触发，避免 keywordTier 里
	// 每按钮每关键词都做 strings.ToLower 分配。buildSearchKeys 一次性生成，
	// 按钮生命周期内不变（热重载换新按钮对象，自然重建）。
	NameLower string
	TipLower  string

	// 提示文本的 parseTip 解析缓存（见 hover.go buttonTip）：Tip 在按钮加载
	// 后不变，列表 NM_CUSTOMDRAW 每格每帧调用，避免反复解析（rune 转换 +
	// 子串扫描）；热重载换新按钮对象自动失效。只在 UI 线程读写。
	tipParsed bool
	tipDisp   string
	tipLinks  []linkSpan
	tipURLs   []string

	// nameHit 是搜索时的临时标记：本次查询的关键词是否全部命中名称。
	// 用于排序——命中名称的排在仅命中备注之前。它随按钮一起被排序，不会错位。
	nameHit bool

	// score 是搜索时的相关性评分（瞬态）：越高表示与查询越匹配。
	// 评分层级：6=名称精确 5=名称前缀 4=词边界前缀拼接 3=名称子串
	// 2=名称键前缀 1=名称键子串 0=名称缩写子序列 -1=名称键子序列
	// -2~-5=备注命中 -6=跨字段兜底 -7=位置命中 -100=未命中。
	// 主评分 = 全部关键词中最弱一级的层级（木桶原则），排序时优先降序。
	score int
	// scoreSum 是搜索时的次级评分（瞬态）：全部关键词命中层级之和。
	// 主评分相同（最弱层级一致）时按它降序——多个关键词都强命中的排前
	// （如 5+4 压过 5+3），见 sortResults。
	scoreSum int

	// 图标位图（由 ClIcons.bin 解码得到；nil 表示无）
	Bitmap  *walk.Bitmap
	IconImg *image.RGBA // 缩放后的原图，用于自建大 ImageList（walk 默认 ImageList 是 16px 系统小图标）

	// 启动次数（来自本地 RunLog）
	Count int

	// Dead 是死链检测结果：目标文件/应用已不存在（检测见 deadlink.go，
	// 在启动加载与热重载时批量计算）。死链按钮的名称/提示信息两列文字置灰、
	// 悬停气泡追加警告行，但仍可正常搜索与启动（灰色只是警告，不拦截行为）。
	Dead bool

	// Ev 标记 Everything 候补结果（见 everything.go）：名称/提示信息两列
	// 用橙色（evTextColor，见 hover.go）与普通结果区分；不参与死链检测。
	Ev bool

	// 连锁启动（CLaunch「同時起動アイテム」，解析见 LoadCLaunch 的 Chain* 键）：
	// ChainBoot 为 ini 原值（目标条数，仅存档，实际目标列表以 Chain 键为准）；
	// Chain 为各目标，启动时按 DelayMS（相对主按钮启动的毫秒偏移，可为负）
	// 时间线依次启动（见 gui_launch.go 的 fireChainLaunch / chainTimeline）。
	ChainBoot int
	Chain     []ChainTarget

	// 以下字段仅 ev 结果按钮使用（悬停提示新格式，见 buildEvTipText）：
	// lnk 结果的指向路径（「目标」行；非 lnk 为空则目标=路径本身）、
	// 修改时间/创建时间（Everything 查询请求 DATE_MODIFIED/DATE_CREATED）
	// 与文件大小字节数（SIZE；目录/未知为 0，悬停「大小」行按未知处理）。
	EvTarget      string
	EvModTime     time.Time
	EvCreatedTime time.Time
	EvSize        uint64
}

// ChainTarget 是连锁启动的一个目标。PageIdx/BtnIdx 为 ini 中 ChainNNN=PPPPBBBB
// 拆出的页号与页内按钮号（4 位 hex），解析期据此在 chainSlots 中定位目标按钮；
// Target 为定位结果，nil 表示引用失效（CLaunch 删除按钮时会同步清理连锁引用，
// 悬空概率极小），启动时跳过。DelayMS 是相对主按钮启动时刻的毫秒偏移，可为负
// （负值先于主按钮启动——官方帮助 dlgItemProp 页明文）。
type ChainTarget struct {
	PageIdx int
	BtnIdx  int
	Target  *Button
	DelayMS int
}

// decodeUTF16 把 CLaunch.ini（UTF-16 LE，可能带 BOM）解码为 Go 字符串。
func decodeUTF16(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		b = b[2:]
	}
	u16 := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u16 = append(u16, uint16(b[i])|(uint16(b[i+1])<<8))
	}
	return string(utf16.Decode(u16))
}

// atoiSafe 容错解析整数：支持正负号与前导数字（"123abc"→123、"-4"→-4），
// 失败返回 0。之前不处理负号导致 Overlay1OffsetX=-4 这类负数配置被读成 0，
// 红X覆盖图标位置偏移全部丢失。
// 数字超过 int 表示范围时钳制到 maxInt（不回绕）——ini 是外部输入，损坏/
// 恶意的超长数字不该被静默回绕成负数再流入尺寸计算。
func atoiSafe(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	neg := false
	if s[0] == '-' || s[0] == '+' {
		neg = s[0] == '-'
		s = s[1:]
	}
	const maxInt = int(^uint(0) >> 1)
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		if d := int(c - '0'); n > (maxInt-d)/10 {
			n = maxInt
			break
		} else {
			n = n*10 + d
		}
	}
	if neg {
		n = -n
	}
	return n
}

// subMenuSectionIndex 从 "[SubMenuN]" 这样的节区标题中提取 N（整数）。
// 不是子菜单节区（如 [BtnNNN]、[PageNNN]、[General]）返回 -1。
// 用整数而非原串做 key，可忽略 CLaunch 写出时可能带的前导零（SubMenuIdx=0 与 [SubMenu0] 等价）。
func subMenuSectionIndex(line string) int {
	if !strings.HasPrefix(line, "[SubMenu") || !strings.HasSuffix(line, "]") {
		return -1
	}
	s := strings.TrimSuffix(strings.TrimPrefix(line, "[SubMenu"), "]")
	if s == "" {
		return -1
	}
	return atoiSafe(s)
}

// sectionOrdinal 从 "[PageNNN]" / "[BtnNNN]" 这类节区标题中提取十进制序号，
// 供连锁启动按「页号+页内按钮号」定位目标（ChainNNN=PPPPBBBB）。中间必须是
// 纯数字，否则返回 -1——[Pages] 等前缀撞车的节区不会误配。
func sectionOrdinal(line, prefix string) int {
	if !strings.HasPrefix(line, prefix) || !strings.HasSuffix(line, "]") {
		return -1
	}
	s := strings.TrimSuffix(strings.TrimPrefix(line, prefix), "]")
	if s == "" {
		return -1
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return -1
		}
	}
	return atoiSafe(s)
}

// unescapeCLaunch 还原 CLaunch.ini 值里的转义。CLaunch 写盘时凡「[」一律写成
// 「[\」（在其后插入反斜杠，即使后面没有别的字符），所以反转义只需把
// 「[」后紧跟的反斜杠删掉：
//   - [\Group 01] -> [Group 01]
//   - [\             -> [（「只有 [」的转义形态）
//
// 其余反斜杠原样保留——它们是字面路径分隔符（D:\Tools\MyTool\码表 不变），
// CLaunch 不转义路径。Name/Tip/File/Directory/Parameter/IconFile 全部适用
// （路径字段里的 [ 同样被转义，如 ...\[\Group 01] 还原为 ...\[Group 01]）。
func unescapeCLaunch(s string) string {
	rs := []rune(s)
	var b strings.Builder
	b.Grow(len(rs))
	for i := 0; i < len(rs); i++ {
		b.WriteRune(rs[i])
		if rs[i] == '[' && i+1 < len(rs) && rs[i+1] == '\\' {
			i++ // 跳过 [ 后紧跟的转义反斜杠
		}
	}
	return b.String()
}

// LoadCLaunch 解析 CLaunch.ini，返回有序的按钮数组。
// claunchExeDir 是 CLaunch.exe 所在目录，用于把相对路径（..\）解析为绝对路径。
// 返回的 slotCount 是合并前的按钮总数（= ClIcons.bin 图标槽位数），供图标解码与
// 「整套图标尺寸」判定使用；合并重复位置后的按钮列表通过第一个返回值返回。
func LoadCLaunch(iniPath, claunchExeDir string) ([]*Button, int, []*Button, error) {
	raw, err := os.ReadFile(iniPath)
	if err != nil {
		return nil, 0, nil, err
	}
	txt := decodeUTF16(raw)

	var buttons []*Button
	var cur *Button
	inBtn := false
	inPage := false
	pageName := ""
	// 当前 [PageNNN] 的十进制序号：连锁目标 ChainNNN=PPPPBBBB 按「页号+页内
	// 按钮号」定位，节区头解析时记录（[Pages] 等非页节区为 -1）。
	pageOrd := -1
	// chainSlots 连锁目标定位表：键 = 页号<<16|页内按钮号，值 = 按钮。仅注册
	// 页面级按钮（子菜单节区内的按钮不注册——连锁选不了它们的网格位次）。
	// CLaunch 删除按钮时会同步清理连锁引用，查不到的键按失效处理（启动跳过）。
	chainSlots := make(map[int]*Button)

	// ensureChain 保证 b.Chain 有下标 idx 的槽位（ChainNNNDelay 可能先于
	// ChainNNN 出现、条目编号也可能有洞，统一安全补位；未填的引用位以
	// PageIdx=-1 标记）。idx 上限同 CLaunch 单按钮连锁条目的合理范围。
	ensureChain := func(b *Button, idx int) bool {
		if idx < 0 || idx >= 1000 {
			return false
		}
		for len(b.Chain) <= idx {
			b.Chain = append(b.Chain, ChainTarget{PageIdx: -1, BtnIdx: -1})
		}
		return true
	}

	// 子菜单位置映射：子菜单索引(N) -> 该子菜单按钮的位置 + 名称。
	// 数据来自顶层「子菜单按钮」的 SubMenuIdx 键（与 CLsearch 同款逻辑）。
	// 子菜单内的子按钮自身没有网格坐标，位置回退为「子菜单按钮的位置 + 子菜单名」，
	// 例如 "Home → [1,3]  | 子菜单：Word"。
	type subMenuInfo struct{ pos, name string }
	subMenuMap := make(map[string]subMenuInfo)
	// 当前是否处于某个 [SubMenuN] 节区内，及其子菜单位置串 / 名称。
	curSubMenuPos := ""
	curSubMenuName := ""

	// finalize 收尾当前按钮：子菜单内的按钮若自身无位置，则回填子菜单位置。
	finalize := func() {
		if cur == nil {
			return
		}
		if curSubMenuPos != "" && cur.Position == "" {
			cur.Position = curSubMenuPos
			cur.InSubMenu = true
			cur.SubMenuName = curSubMenuName
		}
		buttons = append(buttons, cur)
		cur = nil
	}

	for _, line := range strings.Split(txt, "\n") {
		line = strings.TrimRight(line, "\r")

		// [SubMenuN]：进入子菜单节区，查表回填子菜单位置。
		if n := subMenuSectionIndex(line); n >= 0 {
			finalize()
			if info, ok := subMenuMap[strconv.Itoa(n)]; ok {
				curSubMenuPos = info.pos
				curSubMenuName = info.name
			} else {
				// 找不到对应子菜单按钮（异常 ini），保守置空，让子按钮位置落回 (未知)。
				curSubMenuPos = ""
				curSubMenuName = ""
			}
			inBtn = false
			inPage = false
			continue
		}
		// [PageNNN]：进入标签页节区，记住标签页名（用于悬停提示显示位置）。
		// 序号记录进 pageOrd 供连锁定位（[Pages] 等非页节区不匹配）。
		if n := sectionOrdinal(line, "[Page"); n >= 0 {
			finalize()
			inPage = true
			inBtn = false
			// 离开子菜单区域（子菜单节区总是位于所有标签页之后）
			curSubMenuPos = ""
			curSubMenuName = ""
			pageName = ""
			pageOrd = n
			continue
		}
		// [BtnNNN]：进入按钮节区，归属到最近一个标签页
		if strings.HasPrefix(line, "[Btn") && strings.HasSuffix(line, "]") {
			finalize()
			cur = &Button{Page: pageName, CSIDL: -1}
			// 处于子菜单内时，子按钮不归属任何标签页网格
			if curSubMenuPos != "" {
				cur.Page = ""
			}
			inBtn = true
			inPage = false
			// 连锁定位表：仅页面级按钮参与（子菜单节区内的按钮不注册）。
			if n := sectionOrdinal(line, "[Btn"); n >= 0 && pageOrd >= 0 && curSubMenuPos == "" {
				chainSlots[pageOrd<<16|n] = cur
			}
			continue
		}
		// 其它节区（[General]、[ScrollStat]…）既不是按钮也不是标签页/子菜单
		if !inBtn && !inPage {
			continue
		}
		eq := strings.Index(line, "=")
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])

		if inPage {
			if key == "Name" {
				pageName = val
			}
			continue
		}

		// inBtn
		switch key {
		case "Name":
			cur.Name = unescapeCLaunch(val)
		case "Tip":
			cur.Tip = unescapeCLaunch(val)
		case "File":
			// CLaunch 对路径字段里的 [ 同样转义（...\[\Group 01]），须一并还原；
			// 路径分隔符 \ 不在 [ 后，不受影响。特殊文件夹的 PIDL/AppUserModelID 不含 [。
			cur.File = unescapeCLaunch(val)
		case "Parameter":
			cur.Parameter = unescapeCLaunch(val)
		case "Directory":
			cur.Directory = unescapeCLaunch(val)
		case "IconFile":
			cur.IconFile = unescapeCLaunch(val)
		case "IconIndex":
			cur.IconIndex = atoiSafe(val)
		case "OverlayIcon":
			cur.OverlayIcon = unescapeCLaunch(val)
		case "OverlayIdx":
			cur.OverlayIdx = atoiSafe(val)
		case "Overlay1Size":
			cur.Overlay1Size = atoiSafe(val)
		case "Overlay1BasePos":
			cur.Overlay1BasePos = atoiSafe(val)
		case "Overlay1OffsetX":
			cur.Overlay1OffsetX = atoiSafe(val)
		case "Overlay1OffsetY":
			cur.Overlay1OffsetY = atoiSafe(val)
		case "Overlay2Size":
			cur.Overlay2Size = atoiSafe(val)
		case "Overlay2BasePos":
			cur.Overlay2BasePos = atoiSafe(val)
		case "Overlay2OffsetX":
			cur.Overlay2OffsetX = atoiSafe(val)
		case "Overlay2OffsetY":
			cur.Overlay2OffsetY = atoiSafe(val)
		case "ViewMode1Pos":
			// v4.20 布局坐标：ViewMode1Pos=行,列（0 基，显示 +1）
			if parts := strings.SplitN(val, ",", 2); len(parts) == 2 {
				r := atoiSafe(parts[0])
				c := atoiSafe(parts[1])
				if cur.Page != "" {
					cur.Position = fmt.Sprintf("%s → [%d,%d]", cur.Page, r+1, c+1)
				} else {
					cur.Position = fmt.Sprintf("[%d,%d]", r+1, c+1)
				}
			} else if cur.Page != "" {
				cur.Position = cur.Page
			}
		case "Type":
			cur.Type = val
			// CLsearch 解析规则：
			//   第 7 个字符(0-based index 6)=='1' -> 子菜单
			//   第 3 个字符(0-based index 2)=='4' -> 以管理员身份运行
			//   第 3 个字符(0-based index 2)=='2' -> 以标准用户身份运行（CLaunch2）
			if len(val) >= 7 && val[6] == '1' {
				cur.IsSubMenu = true
			}
			if len(val) >= 3 && val[2] == '4' {
				cur.IsAdmin = true
			}
			if len(val) >= 3 && val[2] == '2' {
				cur.IsStandardUser = true
			}
			// CLaunch 的 Type 低半字节是「按钮种类」：1=程序 2=文件 3=文件夹
			// 4=URL/协议 6=特殊文件夹(PIDL 十六进制) 7=特殊文件夹(AppUserModelID 文本)。
			// 4/6/7 的 File 都不是文件系统路径，不能当相对路径解析，但按钮要
			// 可搜索、可启动：4 走 ShellExecute 原串（见 launch.go），6/7 走
			// launchSpecial 逆向启动（见 special.go）。
			if len(val) >= 1 {
				c := val[len(val)-1]
				if c == '4' {
					cur.IsURL = true
				}
				if c == '6' || c == '7' {
					cur.IsSpecialFolder = true
				}
			}
			// CSIDL 特殊文件夹：Type 含 0x2000 标志（如 00002011=此电脑，第 3 字节 0x20），
			// 低字节即 CSIDL 值，File 为空，启动走 launchSpecial（见 special.go）。
			if len(val) >= 8 && val[4:6] == "20" {
				if n, err := strconv.ParseUint(val[6:8], 16, 8); err == nil {
					cur.CSIDL = int(n)
				}
			}
		case "SubMenuIdx":
			// 子菜单引用键：记录当前子菜单按钮的位置 + 名称，
			// 供后续 [SubMenuN] 节区内的子按钮回填空位置（CLsearch 同款逻辑）。
			// 此时 Name / ViewMode1Pos 均已解析（CLaunch.ini 中它们排在 SubMenuIdx 之前）。
			n := atoiSafe(val)
			pos := cur.Position
			if pos == "" && cur.Page != "" {
				pos = cur.Page
			}
			subMenuMap[strconv.Itoa(n)] = subMenuInfo{
				pos:  pos + "  | 子菜单：" + cur.Name,
				name: cur.Name,
			}
		default:
			// 连锁启动（CLaunch「同時起動アイテム」，官方帮助 extChainLaunch 页）：
			//   ChainBoot=<条数>        仅存档，实际目标列表以 ChainNNN 键为准
			//   ChainNNN=PPPPBBBB       4 位 hex 页号 + 4 位 hex 页内按钮号
			//   ChainNNNDelay=<毫秒>    相对主按钮启动时刻的偏移，可为负（负值
			//                           先于主按钮启动——官方帮助 dlgItemProp 页明文）
			if !strings.HasPrefix(key, "Chain") {
				break // 其余未知键：静默丢弃（现状）
			}
			rest := key[len("Chain"):]
			if rest == "Boot" {
				cur.ChainBoot = atoiSafe(val)
				break
			}
			idx := 0
			isNum := rest != ""
			for _, c := range rest {
				if c < '0' || c > '9' {
					isNum = false
					break
				}
			}
			isDelay := false
			if isNum {
				idx = atoiSafe(rest)
			} else if strings.HasSuffix(rest, "Delay") {
				idx = atoiSafe(strings.TrimSuffix(rest, "Delay"))
				isDelay = true
			} else {
				break // Chain 前缀的其它键：不认识，丢弃
			}
			if !ensureChain(cur, idx) {
				break
			}
			if isDelay {
				if d, err := strconv.Atoi(strings.TrimSpace(val)); err == nil {
					cur.Chain[idx].DelayMS = d
				}
				break
			}
			// ChainNNN=PPPPBBBB：8 位 hex 拆页号/按钮号；格式不对按失效引用
			// 处理（PageIdx 保持 -1，启动时跳过）。
			if len(val) == 8 {
				page, err1 := strconv.ParseUint(val[:4], 16, 32)
				btn, err2 := strconv.ParseUint(val[4:], 16, 32)
				if err1 == nil && err2 == nil {
					cur.Chain[idx].PageIdx = int(page)
					cur.Chain[idx].BtnIdx = int(btn)
				}
			}
		}
	}
	finalize()

	for i, b := range buttons {
		b.Index = i
		// 特殊文件夹的 File 是十六进制 PIDL / AppUserModelID 或为空（CSIDL 类），
		// 没有真实路径可解析；直接留空，避免 resolvePath 把它当成相对路径拼出乱码。
		// 启动走 launchSpecial。CSIDL 类（Type 高字节 0x20）优先判定，
		// 避免低字节恰以 6/7 结尾的按钮被上面的末字符规则误判为 PIDL/AppID。
		if b.CSIDL >= 0 {
			b.IsSpecialFolder = true
			b.SpecialKind = specialCSIDL
		} else if b.IsSpecialFolder {
			b.SpecialKind = detectSpecialKind(b.File)
		} else if b.IsURL {
			// URL/协议按钮（Type 低字节 4）：File 是 https://...、myapp://... 原串，
			// 不能 resolvePath（会拼成乱码路径），原样保留交给 ShellExecute 按协议打开。
			b.ResolvedFile = b.File
		} else {
			b.ResolvedFile = resolvePath(b.File, claunchExeDir)
			b.ResolvedDir = resolvePath(b.Directory, claunchExeDir)
		}
		if b.Name == "" {
			b.Name = b.Tip
		}
		if b.Name == "" {
			b.Name = "(未命名)"
		}
	}

	// 回填连锁目标：ChainNNN 按「页号+页内按钮号」在 chainSlots 中定位原始
	// 按钮（合并前指针——重复按钮 File/Parameter 相同、ResolvedFile 已在此
	// 循环解析完，启动等价）。查不到（悬空引用）保持 nil，启动时跳过、
	// 提示中省略。
	for _, b := range buttons {
		for i := range b.Chain {
			t := &b.Chain[i]
			if t.PageIdx < 0 || t.BtnIdx < 0 {
				continue
			}
			t.Target = chainSlots[t.PageIdx<<16|t.BtnIdx]
		}
	}

	// 记录合并前的按钮数（= ClIcons.bin 图标槽位数）。合并重复位置后列表变短，
	// 但每个保留下来的按钮仍用原始 Index（槽位）去取图标，槽位映射不被打乱。
	slotCount := len(buttons)
	// 保存合并前快照：ClIcons.bin 的记录与合并前的按钮一一对应
	// （含被合并掉的重复位置），图标解析必须用它（见 ParseIconTable）。
	all := make([]*Button, len(buttons))
	copy(all, buttons)
	buttons = mergeButtons(buttons)
	return buttons, slotCount, all, nil
}

// mergeButtons 把「同一程序放在多个位置」的重复按钮合并成一个。
//
// 判定为同一程序的依据：Name、File、Parameter、Directory、Type 全部相同，仅位置不同。
// 合并后保留首个出现的按钮（其 Index 即 ClIcons.bin 图标槽位，图标照常用），
// 后续出现的位置追加到 Positions，悬停气泡用「；」分隔展示所有位置。
func mergeButtons(list []*Button) []*Button {
	type mkey struct {
		name, file, param, dir, typ string
	}
	seen := make(map[mkey]*Button, len(list))
	out := make([]*Button, 0, len(list))
	for _, b := range list {
		k := mkey{b.Name, b.File, b.Parameter, b.Directory, b.Type}
		if prev, ok := seen[k]; ok {
			if b.Position != "" {
				dup := false
				for _, p := range prev.Positions {
					if p == b.Position {
						dup = true
						break
					}
				}
				if !dup {
					prev.Positions = append(prev.Positions, b.Position)
				}
			}
			continue
		}
		b.Positions = append(b.Positions, b.Position)
		seen[k] = b
		out = append(out, b)
	}
	return out
}

// resolvePath 把可能相对 CLaunch.exe 目录的路径解析为绝对路径。
// 环境变量（%AppData%\Rime、%windir%\system32\mstsc.exe 等）先展开——
// 否则它们不以盘符开头，会被当字面目录名拼进绝对路径，启动/死链检测/
// 气泡显示全部拿到乱码路径。展开后未定义变量保持原样（与系统一致，
// 系统同样无法展开，原样保留即真实语义）。
func resolvePath(p, base string) string {
	if p == "" {
		return ""
	}
	p = expandEnvVars(p)
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Clean(filepath.Join(base, p))
}

// expandEnvVars 展开 Windows 风格的 %VAR% 环境变量。
// os.LookupEnv 在 Windows 下大小写不敏感（%AppData% 与 %appdata% 等价）。
// 未定义或空名（%%）的片段保持原样——与 ExpandEnvironmentStringsW 一致，
// 系统也无法展开，原样保留即真实语义（如路径真的不存在，死链检测会如实标出）。
func expandEnvVars(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '%' {
			if j := strings.IndexByte(s[i+1:], '%'); j > 0 {
				if v, ok := os.LookupEnv(s[i+1 : i+1+j]); ok {
					b.WriteString(v)
					i += j + 2
					continue
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// 覆盖图标（Overlay）辅助
//
// CLaunch 可为按钮叠加一个小图标（如「结束PS」上的红 X）。叠加图在 ClIcons.bin
// 里是独立的一条记录，显示时按 ini 参数合成到主图标上，bin 内不预先合并。
// 参数语义与定位公式见 _re/CLaunch_图标渲染规格_语言无关.md。
// ---------------------------------------------------------------------------

// OverlayParams 是某一套（按钮套 / 菜单套）的覆盖图标定位参数。
// Size 是 96 DPI 下的逻辑边长；BasePos 为锚点（1左上 2右上 3左下 4右下，
// 其他值退化为左上）；OffsetX/Y 是 96 DPI 下的逻辑偏移，可为负。
type OverlayParams struct {
	Size    int
	BasePos int
	OffsetX int
	OffsetY int
}

// HasOverlay 报告该按钮是否启用了覆盖图标。
// bin 中启用者占 4 条记录、未启用者占 2 条——解析必须据此消费，见 icons.go。
func (b *Button) HasOverlay() bool {
	return b != nil && b.OverlayIcon != ""
}

// Overlay1 返回按钮套（大图标）的覆盖图标参数。
func (b *Button) Overlay1() OverlayParams {
	if b == nil {
		return OverlayParams{}
	}
	return OverlayParams{Size: b.Overlay1Size, BasePos: b.Overlay1BasePos,
		OffsetX: b.Overlay1OffsetX, OffsetY: b.Overlay1OffsetY}
}

// Overlay2 返回菜单套（列表小图标）的覆盖图标参数。
func (b *Button) Overlay2() OverlayParams {
	if b == nil {
		return OverlayParams{}
	}
	return OverlayParams{Size: b.Overlay2Size, BasePos: b.Overlay2BasePos,
		OffsetX: b.Overlay2OffsetX, OffsetY: b.Overlay2OffsetY}
}
