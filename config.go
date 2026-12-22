package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
)

// Config 保存在数据目录 CLaunch-search\CLaunch-search.ini 中。
// 含窗口几何 + 外观设置 + 外部路径缓存；扩展新设置时加字段并在 Load/Save 里处理。
type Config struct {
	// [Window]
	X, Y          int  // 窗口左上角（屏幕像素）；-1 表示未设置 -> 居中
	Width, Height int  // 窗口大小（屏幕像素）
	Maximized     bool // 是否最大化
	// 窗口打开位置模式（见 posXXX 常量）：默认 0=上个位置（X/Y 记忆）。
	// 「指定坐标」模式用 WinPosX/WinPosY 固定坐标；「光标周围」每次启动
	// 按当时光标位置与 WinPosCursorDX/DY 偏移计算。均以工作区（扣除任务栏）
	// 为界，窗口不出所在屏工作区、不被任务栏遮挡（见 windowPos）。
	WinPosMode int
	// 「光标周围」的偏移量（WinPosMode=3 时生效，逻辑像素，可负）：
	// 窗口中心 = 光标 + (DX,DY)，按光标所在屏 DPI 折算物理像素（100%
	// 缩放 1:1）；(0,0)=光标居中（等价旧版「光标的中心」预设；旧版九
	// 预设均为固定偏移，如「右下角」= (w/2,h/2)）。
	WinPosCursorDX int
	WinPosCursorDY int
	// 指定位置的固定坐标（WinPosMode=2 时生效）：窗口左边到虚拟桌面
	// 最左侧 / 窗口上边到虚拟桌面最上方的距离（屏幕像素）。
	WinPosX int
	WinPosY int
	// [Columns]
	ColNo        int  // 「序号」列宽
	ColName      int  // 「名称」列宽
	ColRemark    int  // 「提示信息」列宽（RemarkFollow 开启时不更新，见下）
	RemarkFollow bool // 「提示信息」列宽跟随窗口：提示信息吃掉剩余宽度（无横向滚动条、该列不可拖宽）
	// [Appearance]
	FontName       string // 字体族名；空表示系统默认 GUI 字体
	FontSize       int    // 字号（pt）
	StatusFontSize int    // 状态栏字号（pt）；默认 8，独立于主界面字号
	HoverFontSize  int    // 悬停气泡字号（pt）；默认 10，独立于主界面字号
	RowPadding     int    // 行内上下留白（逻辑像素，单侧）；行高 = 图标 + 2*留白
	AltRows        bool   // 交错行颜色（奇数行用交错底色，结果列表与死链选择窗同步）；默认 false
	// 固定序号：开启后序号钉在可视行位上（可视区第一行恒为 1），内容正常滚动
	// 而数字不动；快捷键「打开序号 N」跟随屏幕显示的序号（即可视区第 N 行，
	// 序号不在可视范围内时不响应）。关闭（默认）时序号跟随结果项滚动。
	FixedNo          bool // 默认 false
	DarkMode         bool // 深色外观（仅本程序，不涉及系统主题）；默认 false = 白色（浅色）
	ClearAfterLaunch bool // 启动程序后是否清空搜索框；默认 true
	RememberTopmost  bool // 记忆置顶选项：开启后退出时保存置顶状态、下次启动恢复；默认 false
	Topmost          bool // 上次的置顶状态（仅 RememberTopmost 开启时有意义）
	EscAction        int  // ESC 行为（搜索框为空时）：0=无 1=最小化窗口 2=关闭窗口；默认 0=无
	// 输入框为空时显示全部程序（效果等同于输入 *，含按启动次数排序）。
	// 启动时同样生效：数据就绪后列表自动填满全部程序（图标仍懒加载）。
	ShowAllOnEmpty bool // 默认 false = 保持空输入显示空白
	// 英文模糊搜索：开启（默认）时英文名称可用词边界拼接（MK 命中
	// MinaKorti）、大小写敏感缩写子序列（CRh 命中 Cuf-Rhp）、去分隔符
	// 连打（cufrhp 命中 cuf-rhp）、子串（Kor 命中 MinaKorti）等模糊
	// 方式；关闭后英文名称只保留前缀匹配（mi 命中 MinaKorti，Kor /
	// MK 等不再命中）。中文名称的拼音简拼/全拼不受影响（见 keywordTier
	// 的 strict 分支——只对纯 ASCII 名称收紧）。
	EngFuzzy bool // 默认 true
	// [History] 搜索历史：记录「启动程序时的搜索词」，最新在前、去重置顶、
	// 上限 50 条（见 history.go）。开关关闭时不记录、不展示下拉按钮，已存
	// 数据保留（重新开启后恢复）。
	SearchHistoryEnabled bool     // 默认 true
	SearchHistory        []string // 最多 50 条，最新在前
	// [LaunchCount] 启动次数相关三开关（均默认开启）。三者相互独立：
	// 记录：关闭后不再写 RunLog.ini，内存计数也随之冻结（历史记录不变）。
	// 显示：关闭后悬停气泡与状态栏都不再显示次数。
	// 排序：关闭后常规搜索不再按次数排序（退回 nameHit→Index）；但输入 *
	// 或「空输入框显示全部」的全量视图仍按次数降序——那是「常用度」视图，
	// 与本开关无关（见 gui.go 的 q=="*" 分支）。
	RecordLaunchCount bool // 默认 true
	ShowLaunchCount   bool // 默认 true
	SortByLaunchCount bool // 默认 true
	// [Hotkeys] 窗口内热键。每个功能一组快捷键（HotkeySet，最多 maxHotkeysPerSlot
	// 个），VK==0 的空槽表示未设置。仅本程序窗口激活时生效（见 hotkey.go）。
	NumHotkeys      [10]HotkeySet // 序号 1-10 的快捷键（默认 Alt+1..Alt+9、Alt+0=序号10）
	ParentHotkeys   HotkeySet     // 打开父文件夹快捷键（默认未设置）
	RunLevelHotkeys HotkeySet     // 运行级别快捷键：程序是标准用户时=以管理员身份运行，是管理员时=以标准用户身份运行（默认未设置）
	CopyNameHotkeys HotkeySet     // 复制名称快捷键（默认未设置；右键菜单对应项同步显示）
	CopyTipHotkeys  HotkeySet     // 复制描述快捷键（默认未设置；右键菜单对应项同步显示）
	// 仅Everything切换快捷键（默认未设置，可在快捷键页配置）。模式只
	// 显示 Everything 搜索结果、隐藏 CLaunch 按钮；仅在「启用 Everything 功能」
	// 总开关开启时生效。
	EvModeHotkeys HotkeySet
	// [Paths] 首次运行探测到的 CLaunch 数据文件位置，之后直接复用，省掉目录探测。
	// 默认存相对 exe 目录的路径（整目录搬家后仍有效），也支持用户手动写成绝对路径。
	PathIni   string // CLaunch.ini
	PathIcons string // ClIcons.bin
	// [Everything] 候补搜索（见 everything.go）：本地结果不足时用 Everything 补充。
	EvEnabled    bool     // Everything 总开关；默认 false（勾选时校验 dll/运行/版本，见 evCheckEnable）
	EvSubEnabled bool     // 「搜索候补」子开关：总开关开启时再控制候补是否生效；默认 true
	EvThreshold  int      // 本地结果 <= 该值(0-10)时触发候补；0=仅本地结果为空时
	EvMax        int      // 候补结果最多条数(1-50)
	EvExts       []string // 候补搜索限定的扩展名（小写、不带点）；空=不限定（搜全部）
	// [Everything] 死链自动寻找（见 evdeadpick.go）：死链按钮点击后自动搜索
	// 同名程序并以弹窗选择新路径启动。
	DeadFixEnabled bool // 死链自动寻找开关；默认 true（总开关开启时才生效）
	DeadFixMax     int  // 死链搜索结果最多条数(1-50)；默认 5
	DeadFixParam   bool // ev 结果启动时继承原按钮「参数」「权限级别」；默认 true
	// 仅Everything结果最多条数(1-50)；默认 50。与候补 EvMax 独立：
	// 仅Everything不做「补齐到阈值」，直接取最多这么多条（见 gui.go 的 evFire）。
	EvForceMax int
	// 仅Everything搜索限定的扩展名（小写、不带点）；空=不限定（搜全部）。
	// 独立于候补 EvExts，设置页在「仅Everything」分组里单独配置。
	EvForceExts []string
	// 仅Everything 模式开关：关闭后右键菜单不显示「仅Everything」项、
	// 快捷键不再生效（设置页热键槽置灰）；默认 true。
	EvForceModeEnabled bool
	// ev 结果悬停提示的时间行开关（普通按钮悬停不受影响）：
	// 修改时间默认显示、创建时间默认隐藏（见 buildEvTipText）。
	EvTipShowModified bool     // 默认 true
	EvTipShowCreated  bool     // 默认 false
	EvTipShowSize     bool     // 默认 false：悬停「大小」行（时间行上方）
	EvBlockPaths      []string // 屏蔽路径（包含匹配，大小写不敏感）：ev 结果的路径或其
	// lnk 指向路径命中任一屏蔽项即不显示（见 evPathBlocked）。默认屏蔽
	// macOS 压缩包残留、Windows 更新残留存根、回收站与临时目录。
	// Everything 结果条目的文字颜色（用户可见 RGB 序 0x00RRGGBB，默认橙色
	// 0xF45F01，见 defEvTextColor）：作用于主窗口 ev 行两列文字、悬停气泡
	// 标记与死链选择窗（见 hover.go 的 evTextColor）。设置页 Everything 页配置。
	EvTextColor uint32

	// IconSource 图标来源：0=菜单图标（小）/ 1=按钮图标（大），由设置页
	// 「图标来源」下拉框选择，持久化在 [Appearance] IconSource。
	//
	// 它同时决定三件事（必须绑在一起切换）：
	//   1. 取 ClIcons.bin 里哪条记录（小图标 / 主图标）
	//   2. 用哪组覆盖图标参数（Overlay2 / Overlay1）
	//   3. 用哪个 cell（图标格子边长）
	//
	// 显示大小不由本工具指定，而是跟随 CLaunch 自己的配置：
	//   菜单 = [CLaunch.ini SubMenu] IconSize，按钮 = [Design.ini] IconSizeDisp
	// 各乘 dpi/96 得到 cell。CLaunch 改了设置，本工具自动同步。
	IconSource int

	// IconSize 旧版「图标大小」（逻辑像素）。新逻辑已改为跟随 CLaunch 配置，
	// 本字段不再驱动渲染，仅保留以兼容旧配置文件。
	IconSize int

	path string
}

// 图标来源取值（Config.IconSource）
const (
	iconSourceMenu   = 0 // 菜单图标（小）：bin 小图标记录 + Overlay2 参数
	iconSourceButton = 1 // 按钮图标（大）：bin 主图标记录 + Overlay1 参数
)

const (
	defWidth           = 1000
	defHeight          = 720
	defColNo           = 40 // 序号列：3 位数字 + 留白
	defColName         = 320
	defColRemark       = 600
	defIconSize        = 32    // 图标大小默认值；不在 ClIcons.bin 可用尺寸内时由 pickDefaultSize 兜底
	defFontSize        = 10    // 默认字号比系统 9pt 稍大
	defStatusFont      = 8     // 状态栏字号默认值（比主界面小 2pt，不抢眼）
	defHoverFont       = 10    // 悬停气泡字号默认值（跟随主界面字号现状）
	defRowPad          = 5     // 行内上下留白（逻辑像素），避免图标顶到行边界
	defAltRows         = false // 默认关闭交错行（全部行同色）
	defFixedNo         = false // 默认序号跟随结果项滚动（不钉在可视行位上）
	defDark            = false // 默认浅色（白色）
	defClear           = true  // 默认启动后清空搜索框
	defRememberTopmost = false // 默认不记忆置顶状态
	defShowAllOnEmpty  = false // 默认空输入框显示空白（不展开全部程序）
	// 英文模糊搜索默认开启（可在设置中关闭）：词边界拼接 / 缩写子序列 /
	// 去分隔符连打 / 子串等英文名称的模糊匹配方式。
	defEngFuzzy = true
	// ESC 行为（搜索框为空时按 ESC）：0=无 1=最小化窗口 2=关闭窗口；默认无
	escNone      = 0
	escMinimize  = 1
	escClose     = 2
	defEscAction = escNone
	// 搜索历史默认开启（可在设置中关闭）。
	defSearchHistory = true
	// 启动次数三开关默认全部开启。
	defRecordLaunch = true
	defShowLaunch   = true
	defSortLaunch   = true
	// Everything 候补默认值（范围见 config normalize 与设置页）。
	// 默认关闭：勾选时才校验 dll/Everything 运行/1.5 版本，见 settings_ev.go 的勾选处理。
	defEvEnabled    = false
	defEvSubEnabled = true
	defEvThreshold  = 10
	defEvMax        = 5
	maxEvThreshold  = 10
	maxEvMax        = 50
	// 死链自动寻找默认值。
	defDeadFixEnabled = true
	defDeadFixMax     = 5
	defDeadFixParam   = true
	maxDeadFixMax     = 50
	// 仅Everything默认值。
	defEvForceMax = 50 // 仅Everything结果上限（1-50），独立于候补 EvMax
	// 仅Everything 模式开关默认开启（关闭后右键菜单不显示该项、快捷键不再生效）。
	defEvForceModeEnabled = true
	// ev 结果悬停提示：修改时间默认显示、创建时间默认隐藏、大小默认隐藏。
	defEvTipShowModified = true
	defEvTipShowCreated  = false
	defEvTipShowSize     = false
	// Everything 结果条目默认文字颜色：橙色 #F45F01（旧版硬编码值，见 hover.go）。
	defEvTextColor = 0xF45F01

	minWidth  = 480
	minHeight = 320
	minIcon   = 16
	maxIcon   = 96
	minFont   = 7
	maxFont   = 36
	maxRowPad = 40
	minColNo  = 24

	// 窗口打开位置模式（[Window] WinPosMode，设置页「窗口位置」下拉框）。
	// 所有模式都以「工作区」（显示器减去任务栏等 AppBar 的区域，见
	// workRectAt）为界：任务栏可在任意边、高度/宽度可变，由系统动态给出，
	// 不用固定值，窗口不会被任务栏遮挡。
	posLast   = 0 // 上个位置（默认）：恢复上次退出时记忆的 X/Y
	posCenter = 1 // 屏幕中心位置：主屏工作区居中（避开任务栏）
	posFixed  = 2 // 指定坐标：WinPosX/WinPosY 固定坐标（夹回所在屏工作区）
	posCursor = 3 // 光标周围：窗口中心 = 光标 + WinPosCursorDX/DY 偏移（(0,0)=居中）
	// 「光标周围」偏移量（[Window] WinPosCursorDX/DY，设置页主下拉框选中
	// 「光标周围」时显示的 X/Y 输入框，可负，逻辑像素）。窗口中心对准
	// 光标 + 偏移：(0,0)=光标居中；正值窗口往右/下移，负值往左/上移。
	// 逻辑像素按光标所在屏 DPI 折算（100% 屏 1:1，150% 屏 ×1.5），换
	// 屏幕/电脑视觉距离一致。先算理想坐标再夹回光标所在屏工作区
	//（见 windowPos 的 posCursor 分支 / monitorDPIAt）。
	// 窗口位置 X/Y 输入框（「指定坐标」固定坐标与「光标周围」偏移共用）的
	// 输入范围（设置页 NumberEdit）：负值合法（副屏在主屏左侧/上方时坐标
	// 为负；偏移向左/上移），最终由 windowPos 夹回所在屏工作区。
	minPosXY = -32768
	maxPosXY = 32767
)

// 默认屏蔽路径（包含匹配，见 evPathBlocked）：macOS 压缩包残留（__MACOSX）、
// Windows 更新残留存根（WindowsApps.tmp）、回收站、临时目录（\temp\ 带尾斜杠，
// 避免误伤 \tempfile\ 之类的目录名）。
var defEvBlockPaths = []string{
	"__MACOSX",
	"WindowsApps.tmp",
	"$RECYCLE.BIN",
	`\temp\`,
}

// 默认候补搜索扩展名（小写、不带点；空=不限定搜全部）。
var defEvExts = []string{"exe", "lnk"}

// defaultNumHotkeys 序号 1-10 的默认快捷键：Alt+1..Alt+9、Alt+0（= 序号 10）。
// 数字键虚拟码 '1'=0x31..'9'=0x39、'0'=0x30（lxn/win 未导出 VK_0..VK_9，直接用字符值）。
func defaultNumHotkeys() [10]HotkeySet {
	var hs [10]HotkeySet
	for i := 0; i < 9; i++ {
		hs[i] = HotkeySet{Hotkey{Mods: modAlt, VK: uint16('1' + i)}}
	}
	hs[9] = HotkeySet{Hotkey{Mods: modAlt, VK: uint16('0')}}
	return hs
}

func defaultConfig() *Config {
	return &Config{
		X: -1, Y: -1,
		Width: defWidth, Height: defHeight,
		ColNo: defColNo, ColName: defColName, ColRemark: defColRemark,
		IconSource:           iconSourceMenu,
		IconSize:             defIconSize,
		FontSize:             defFontSize,
		StatusFontSize:       defStatusFont,
		HoverFontSize:        defHoverFont,
		RowPadding:           defRowPad,
		AltRows:              defAltRows,
		FixedNo:              defFixedNo,
		DarkMode:             defDark,
		ClearAfterLaunch:     defClear,
		RememberTopmost:      defRememberTopmost,
		EscAction:            defEscAction,
		ShowAllOnEmpty:       defShowAllOnEmpty,
		EngFuzzy:             defEngFuzzy,
		SearchHistoryEnabled: defSearchHistory,
		RecordLaunchCount:    defRecordLaunch,
		ShowLaunchCount:      defShowLaunch,
		SortByLaunchCount:    defSortLaunch,
		NumHotkeys:           defaultNumHotkeys(),
		EvEnabled:            defEvEnabled,
		EvSubEnabled:         defEvSubEnabled,
		EvThreshold:          defEvThreshold,
		EvMax:                defEvMax,
		DeadFixEnabled:       defDeadFixEnabled,
		DeadFixMax:           defDeadFixMax,
		DeadFixParam:         defDeadFixParam,
		EvForceMax:           defEvForceMax,
		EvForceModeEnabled:   defEvForceModeEnabled,
		EvTipShowModified:    defEvTipShowModified,
		EvTipShowCreated:     defEvTipShowCreated,
		EvTipShowSize:        defEvTipShowSize,
		EvTextColor:          defEvTextColor,
		// 仅Everything扩展名默认与候补一致（exe;lnk），独立存储、独立配置。
		EvForceExts: append([]string(nil), defEvExts...),
		// 复制一份默认扩展名列表，避免与 defEvExts 共享底层数组。
		EvExts: append([]string(nil), defEvExts...),
		// 复制一份默认屏蔽列表，避免与 defEvBlockPaths 共享底层数组
		// （设置页写回是整体替换，但防御原地修改污染默认值）。
		EvBlockPaths: append([]string(nil), defEvBlockPaths...),
	}
}

func exeDirOrDot() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Dir(exe)
	}
	return "."
}

// configPath 返回配置文件路径（数据目录内）。
// 配置文件统一放在 exe 目录旁的 CLaunch-search\ 数据目录里，不读写 exe 目录。
func configPath() string {
	return dataPath(fileConfig)
}

// LoadConfig 读取配置；文件不存在或损坏时返回默认值（不报错）。
func LoadConfig() *Config {
	c := defaultConfig()
	c.path = configPath()

	data, err := os.ReadFile(c.path)
	if err != nil {
		return c
	}

	// 旧格式快捷键迁移：升级前「每功能单个快捷键，Mods/VK 分两键」，
	// legacyMods 缓存已读到的 XxxMods；sawNewKey 记录哪些功能已通过新键
	// （Xxx=Mods:VK）设置。读到旧键 XxxVK 时，若对应功能的新键未出现，
	// 则迁移为第 1 个快捷键（覆盖默认值，见 switch 里的迁移 case）。
	legacyMods := map[string]uint32{}
	sawNewKey := map[string]bool{}
	applyLegacyHotkey := func(set *HotkeySet, name string, vk uint16) {
		if sawNewKey[name] {
			return
		}
		set[0] = Hotkey{Mods: legacyMods[name], VK: vk}
	}

	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		eq := strings.Index(line, "=")
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		n, _ := strconv.Atoi(val)
		switch key {
		case "X":
			c.X = n
		case "Y":
			c.Y = n
		case "Width":
			c.Width = n
		case "Height":
			c.Height = n
		case "Maximized":
			c.Maximized = n != 0
		case "WinPosMode":
			c.WinPosMode = n
		case "WinPosCursorDX":
			c.WinPosCursorDX = n
		case "WinPosCursorDY":
			c.WinPosCursorDY = n
		case "WinPosX":
			c.WinPosX = n
		case "WinPosY":
			c.WinPosY = n
		case "ColNo":
			c.ColNo = n
		case "ColName":
			c.ColName = n
		case "ColRemark":
			c.ColRemark = n
		case "RemarkFollow":
			c.RemarkFollow = n != 0
		// 快捷键：[Hotkeys] 段。新格式：每功能一个键，值为逗号分隔的
		// "Mods:VK" 对（如 "1:49,2:66" = Alt+1、Ctrl+B，最多 5 个），空值=未设置。
		case "Num1", "Num2", "Num3", "Num4", "Num5",
			"Num6", "Num7", "Num8", "Num9":
			idx := key[3] - '1' // "Num3"[3] == '3'
			c.NumHotkeys[idx] = parseHotkeySet(val)
			sawNewKey[key] = true
		case "Num10":
			c.NumHotkeys[9] = parseHotkeySet(val)
			sawNewKey["Num10"] = true
		case "Parent":
			c.ParentHotkeys = parseHotkeySet(val)
			sawNewKey["Parent"] = true
		case "RunLevel":
			c.RunLevelHotkeys = parseHotkeySet(val)
			sawNewKey["RunLevel"] = true
		case "CopyName":
			c.CopyNameHotkeys = parseHotkeySet(val)
			sawNewKey["CopyName"] = true
		case "CopyTip":
			c.CopyTipHotkeys = parseHotkeySet(val)
			sawNewKey["CopyTip"] = true
		case "EvMode":
			c.EvModeHotkeys = parseHotkeySet(val)
			sawNewKey["EvMode"] = true
		// 旧格式快捷键迁移（升级前「每功能单个快捷键，Mods/VK 分两键」）：
		// 读到 XxxMods 缓存，读到 XxxVK 时若对应功能尚未设置（新键未出现）
		// 则作为第 1 个快捷键填入（applyLegacyHotkey）。
		case "Num1Mods", "Num2Mods", "Num3Mods", "Num4Mods", "Num5Mods",
			"Num6Mods", "Num7Mods", "Num8Mods", "Num9Mods":
			idx := key[3] - '1'
			legacyMods[fmt.Sprintf("Num%d", idx+1)] = uint32(n)
		case "Num10Mods":
			legacyMods["Num10"] = uint32(n)
		case "Num1VK", "Num2VK", "Num3VK", "Num4VK", "Num5VK",
			"Num6VK", "Num7VK", "Num8VK", "Num9VK":
			idx := key[3] - '1'
			applyLegacyHotkey(&c.NumHotkeys[idx], fmt.Sprintf("Num%d", idx+1), uint16(n))
		case "Num10VK":
			applyLegacyHotkey(&c.NumHotkeys[9], "Num10", uint16(n))
		case "ParentMods":
			legacyMods["Parent"] = uint32(n)
		case "ParentVK":
			applyLegacyHotkey(&c.ParentHotkeys, "Parent", uint16(n))
		case "RunLevelMods":
			legacyMods["RunLevel"] = uint32(n)
		case "RunLevelVK":
			applyLegacyHotkey(&c.RunLevelHotkeys, "RunLevel", uint16(n))
		case "CopyNameMods":
			legacyMods["CopyName"] = uint32(n)
		case "CopyNameVK":
			applyLegacyHotkey(&c.CopyNameHotkeys, "CopyName", uint16(n))
		case "CopyTipMods":
			legacyMods["CopyTip"] = uint32(n)
		case "CopyTipVK":
			applyLegacyHotkey(&c.CopyTipHotkeys, "CopyTip", uint16(n))
		case "EvModeMods":
			legacyMods["EvMode"] = uint32(n)
		case "EvModeVK":
			applyLegacyHotkey(&c.EvModeHotkeys, "EvMode", uint16(n))
		case "IconSource":
			c.IconSource = n
		case "IconSize":
			c.IconSize = n
		case "FontName":
			c.FontName = val
		case "FontSize":
			c.FontSize = n
		case "StatusFontSize":
			c.StatusFontSize = n
		case "HoverFontSize":
			c.HoverFontSize = n
		case "RowPadding":
			c.RowPadding = n
		case "AltRows":
			c.AltRows = n != 0
		case "FixedNo":
			c.FixedNo = n != 0
		case "DarkMode":
			c.DarkMode = n != 0
		case "ClearAfterLaunch":
			c.ClearAfterLaunch = n != 0
		case "RememberTopmost":
			c.RememberTopmost = n != 0
		case "Topmost":
			c.Topmost = n != 0
		case "EscAction":
			c.EscAction = n
		case "ShowAllOnEmpty":
			c.ShowAllOnEmpty = n != 0
		case "EngFuzzy":
			c.EngFuzzy = n != 0
		case "SearchHistoryEnabled":
			c.SearchHistoryEnabled = n != 0
		// [History] 段：History1= 是最近一条，序号递增即更旧；按文件出现
		// 顺序全部读入（不做序号断档检测，异常格式最多读入乱序的 50 条，
		// 影响仅限展示顺序）。旧配置无此段时保持默认。
		case "History1", "History2", "History3", "History4", "History5",
			"History6", "History7", "History8", "History9", "History10",
			"History11", "History12", "History13", "History14", "History15",
			"History16", "History17", "History18", "History19", "History20",
			"History21", "History22", "History23", "History24", "History25",
			"History26", "History27", "History28", "History29", "History30",
			"History31", "History32", "History33", "History34", "History35",
			"History36", "History37", "History38", "History39", "History40",
			"History41", "History42", "History43", "History44", "History45",
			"History46", "History47", "History48", "History49", "History50":
			c.SearchHistory = append(c.SearchHistory, val)
		case "RecordLaunchCount":
			c.RecordLaunchCount = n != 0
		case "ShowLaunchCount":
			c.ShowLaunchCount = n != 0
		case "SortByLaunchCount":
			c.SortByLaunchCount = n != 0
		case "EvEnabled":
			c.EvEnabled = n != 0
		case "EvSubEnabled":
			c.EvSubEnabled = n != 0
		case "EvThreshold":
			c.EvThreshold = n
		case "EvMax":
			c.EvMax = n
		case "DeadFixEnabled":
			c.DeadFixEnabled = n != 0
		case "DeadFixMax":
			c.DeadFixMax = n
		case "DeadFixParam":
			c.DeadFixParam = n != 0
		case "EvForceMax":
			c.EvForceMax = n
		case "EvForceExts":
			c.EvForceExts = splitEvList(val)
		case "EvForceModeEnabled":
			c.EvForceModeEnabled = n != 0
		case "EvTipShowModified":
			c.EvTipShowModified = n != 0
		case "EvTipShowCreated":
			c.EvTipShowCreated = n != 0
		case "EvTipShowSize":
			c.EvTipShowSize = n != 0
		case "EvTextColor":
			// 条目颜色：以 0xRRGGBB 或十进制保存，base 0 两种都能解析；
			// 解析失败保持默认（与其它键的静默容错一致）。
			if v, err := strconv.ParseUint(val, 0, 32); err == nil {
				c.EvTextColor = uint32(v)
			}
		case "EvExts":
			c.EvExts = splitEvList(val)
		case "EvBlockPaths":
			c.EvBlockPaths = splitEvList(val)
		case "CLaunchIni":
			c.PathIni = val
		case "ClIcons":
			c.PathIcons = val
		}
	}
	c.normalize()
	return c
}

// normalize 修正明显不合理的值。
func (c *Config) normalize() {
	if c.Width < minWidth {
		c.Width = defWidth
	}
	if c.Height < minHeight {
		c.Height = defHeight
	}
	if c.ColNo < minColNo {
		c.ColNo = defColNo
	}
	if c.ColName < 60 {
		c.ColName = defColName
	}
	if c.ColRemark < 60 {
		c.ColRemark = defColRemark
	}
	// 图标来源只可能是 0/1，越界（含旧配置没有该键时的零值）一律收敛为菜单套。
	if c.IconSource != iconSourceButton {
		c.IconSource = iconSourceMenu
	}
	// IconSize 已不再驱动渲染，仍做范围收敛以免旧配置里留着离谱值。
	if c.IconSize < minIcon || c.IconSize > maxIcon {
		c.IconSize = defIconSize
	}
	if c.FontSize < minFont || c.FontSize > maxFont {
		c.FontSize = defFontSize
	}
	if c.StatusFontSize < minFont || c.StatusFontSize > maxFont {
		c.StatusFontSize = defStatusFont
	}
	if c.HoverFontSize < minFont || c.HoverFontSize > maxFont {
		c.HoverFontSize = defHoverFont
	}
	if c.RowPadding < 0 || c.RowPadding > maxRowPad {
		c.RowPadding = defRowPad
	}
	if c.EscAction < escNone || c.EscAction > escClose {
		c.EscAction = defEscAction
	}
	// 窗口打开位置模式：越界回默认（上个位置）。WinPosX/Y 不做范围校验，
	// 由 windowPos 的所在屏工作区夹取保证窗口可见且不被任务栏遮挡
	//（手改配置允许边缘值）。
	if c.WinPosMode < posLast || c.WinPosMode > posCursor {
		c.WinPosMode = posLast
	}
	// WinPosCursorDX/DY 偏移与 WinPosX/Y 一样不做范围校验：越界值由
	// windowPos 的所在屏工作区夹取兜底（手改配置允许边缘值）；旧配置无
	// 该字段时零值 (0,0) 恰为默认（光标居中），无需特殊处理。
	// 搜索历史：上限 50 条，超出删最旧的（写入路径 pushSearchHistory 已保证，
	// 这里兜底老配置/手工编辑的超长列表）。
	if len(c.SearchHistory) > maxSearchHistory {
		c.SearchHistory = c.SearchHistory[:maxSearchHistory]
	}
	// Everything 候补：阈值 0-10（0=仅本地为空时触发），结果上限 1-50。
	if c.EvThreshold < 0 || c.EvThreshold > maxEvThreshold {
		c.EvThreshold = defEvThreshold
	}
	if c.EvMax < 1 || c.EvMax > maxEvMax {
		c.EvMax = defEvMax
	}
	if c.DeadFixMax < 1 || c.DeadFixMax > maxDeadFixMax {
		c.DeadFixMax = defDeadFixMax
	}
	// 仅Everything结果上限：1-50。
	if c.EvForceMax < 1 || c.EvForceMax > maxEvMax {
		c.EvForceMax = defEvForceMax
	}
	// Everything 条目颜色：24 位 RGB，越界回默认（0=黑色合法，不判零）。
	if c.EvTextColor > 0xFFFFFF {
		c.EvTextColor = defEvTextColor
	}
	// 仅Everything 模式开关：布尔，无需 clamp（解析时已按 0/1 处理）。
	// 仅Everything扩展名：规范化（小写、去点、去空项）。
	c.EvForceExts = normalizeEvExts(c.EvForceExts)
	// 候补扩展名：规范化（小写、去点、去空项）。
	c.EvExts = normalizeEvExts(c.EvExts)
	// 屏蔽路径：清理空项与首尾空白（配置手改可能留下空串）。
	if len(c.EvBlockPaths) > 0 {
		out := make([]string, 0, len(c.EvBlockPaths))
		for _, p := range c.EvBlockPaths {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		c.EvBlockPaths = out
	}

	// 窗口必须至少有一部分落在虚拟桌面内，否则重置为居中
	vx := int(win.GetSystemMetrics(win.SM_XVIRTUALSCREEN))
	vy := int(win.GetSystemMetrics(win.SM_YVIRTUALSCREEN))
	vw := int(win.GetSystemMetrics(win.SM_CXVIRTUALSCREEN))
	vh := int(win.GetSystemMetrics(win.SM_CYVIRTUALSCREEN))
	if vw <= 0 || vh <= 0 {
		return
	}
	if c.X == -1 && c.Y == -1 {
		return
	}
	if c.X+c.Width < vx+80 || c.X > vx+vw-80 || c.Y+40 < vy || c.Y > vy+vh-40 {
		c.X, c.Y = -1, -1
	}
}

// ApplyTo 在窗口显示前套用尺寸与位置。位置按打开位置模式计算（见 windowPos）；
// INI 里的宽高是 96-DPI 逻辑像素，按目标屏 DPI 折算成物理尺寸——窗口在不同
// 缩放率的显示器上打开，视觉大小一致（否则同一物理尺寸忽大忽小）。
func (c *Config) ApplyTo(mw *walk.MainWindow) {
	x, y, dpi := c.windowPos()
	w, h := c.sizeAtDPI(dpi)
	_ = mw.SetBoundsPixels(walk.Rectangle{X: x, Y: y, Width: w, Height: h})
}

// windowPos 按打开位置模式计算窗口左上角坐标，并给出目标屏的有效 DPI
// （INI 宽高为 96-DPI 逻辑像素，ApplyTo 据此折算成目标屏物理尺寸）。
//   - posLast（默认）：上次退出记忆的 X/Y；未记忆时主屏工作区居中。
//   - posCenter：主屏工作区居中。
//   - posFixed：WinPosX/WinPosY 固定坐标，夹回坐标所在屏的工作区
//     （既保证可见，也避开任务栏）。
//   - posCursor：窗口中心 = 光标 + WinPosCursorDX/DY 偏移（逻辑像素，
//     按光标所在屏 DPI 折算，见 cursorOffsetPos / monitorDPIAt），(0,0)=
//     光标居中，夹回光标所在屏工作区。
//
// 各模式获取显示器/光标信息失败时回退主屏工作区居中（稳妥兜底）。
func (c *Config) windowPos() (int, int, int) {
	switch c.WinPosMode {
	case posCenter:
		dpi := monitorDPIAt(0, 0)
		w, h := c.sizeAtDPI(dpi)
		x, y := centerOfPrimaryWork(w, h)
		return x, y, dpi
	case posFixed:
		dpi := monitorDPIAt(int32(c.WinPosX), int32(c.WinPosY))
		w, h := c.sizeAtDPI(dpi)
		if wx, wy, ww, wh := workRectAt(int32(c.WinPosX), int32(c.WinPosY)); ww > 0 && wh > 0 {
			x, y := clampIntoRect(wx, wy, ww, wh, c.WinPosX, c.WinPosY, w, h)
			return x, y, dpi
		}
		x, y := centerOfPrimaryWork(w, h)
		return x, y, dpi
	case posCursor:
		var cp win.POINT
		if win.GetCursorPos(&cp) {
			wx, wy, ww, wh := workRectAt(cp.X, cp.Y)
			if ww > 0 && wh > 0 {
				dpi := monitorDPIAt(cp.X, cp.Y)
				w, h := c.sizeAtDPI(dpi)
				// 偏移按光标所在屏 DPI 折算物理像素（逻辑像素 × dpi / 96）：
				// 换不同缩放的屏幕/电脑时，同一数值的视觉距离一致（100% 缩放
				// 屏上 1:1，与旧物理像素行为相同）。
				dx := dpiScaledOffset(c.WinPosCursorDX, dpi)
				dy := dpiScaledOffset(c.WinPosCursorDY, dpi)
				x, y := cursorOffsetPos(int(cp.X), int(cp.Y), w, h, dx, dy)
				// 夹回光标所在屏工作区：光标贴屏幕边/停在任务栏上、或偏移把
				// 窗口推出屏外时，窗口贴工作区边缘，始终完整可见、不被任务
				// 栏遮挡。
				x, y = clampIntoRect(wx, wy, ww, wh, x, y, w, h)
				return x, y, dpi
			}
		}
		dpi := monitorDPIAt(0, 0)
		w, h := c.sizeAtDPI(dpi)
		x, y := centerOfPrimaryWork(w, h)
		return x, y, dpi
	default: // posLast：上个位置（旧行为——X/Y 记忆，未设置时主屏工作区居中）
		if c.X != -1 || c.Y != -1 {
			return c.X, c.Y, monitorDPIAt(int32(c.X), int32(c.Y))
		}
		dpi := monitorDPIAt(0, 0)
		w, h := c.sizeAtDPI(dpi)
		x, y := centerOfPrimaryWork(w, h)
		return x, y, dpi
	}
}

// sizeAtDPI 把 INI 中以 96-DPI 逻辑像素记录的窗口宽高折算成 dpi 屏的物理像素
// （MulDiv 就近取整；100% 缩放屏上 1:1，与旧物理像素行为一致）。
func (c *Config) sizeAtDPI(dpi int) (int, int) {
	return dpiScaledOffset(c.Width, dpi), dpiScaledOffset(c.Height, dpi)
}

// cursorOffsetPos 计算窗口中心 = 光标点 (cx,cy) + 偏移 (dx,dy) 时的 w×h
// 窗口理想左上角坐标（未夹取屏幕边界，夹取由调用方 clampIntoRect 统一
// 完成；dx/dy 为已按光标所在屏 DPI 折算后的物理像素，折算见 windowPos）。
// (0,0)=光标居中（旧版「光标的中心」预设）；正值窗口往右/下移，负值往
// 左/上移。旧版九个预设的等价偏移（100% 缩放屏）：中心=(0,0)、上方=
// (0,-h/2)、下方=(0,h/2)、右侧=(w/2,0)、左侧=(-w/2,0)、右上=(w/2,-h/2)、
// 右下=(w/2,h/2)、左上=(-w/2,-h/2)、左下=(-w/2,h/2)。
func cursorOffsetPos(cx, cy, w, h, dx, dy int) (int, int) {
	return cx + dx - w/2, cy + dy - h/2
}

// centerOfPrimaryWork 返回主屏工作区（排除任务栏）居中的窗口左上角坐标。
// 主屏原点恒为 (0,0)，取 (0,0) 所在显示器的工作区即主屏工作区；极端情况
// （GetMonitorInfo 失败）兜底退回主屏全屏。
func centerOfPrimaryWork(w, h int) (int, int) {
	wx, wy, ww, wh := workRectAt(0, 0)
	if ww <= 0 || wh <= 0 {
		wx, wy = 0, 0
		ww = int(win.GetSystemMetrics(win.SM_CXSCREEN))
		wh = int(win.GetSystemMetrics(win.SM_CYSCREEN))
	}
	x := wx + (ww-w)/2
	y := wy + (wh-h)/2
	if x < wx { // 窗口比工作区还宽/高：贴左上
		x = wx
	}
	if y < wy {
		y = wy
	}
	return x, y
}

// clampIntoRect 把 w×h 的窗口左上角 (x,y) 夹进矩形 (mx,my,mw,mh) 内：
// 空间不够时贴边（右/下溢出先回退，窗口比矩形还大时贴左/上）。
func clampIntoRect(mx, my, mw, mh, x, y, w, h int) (int, int) {
	if x < mx {
		x = mx
	}
	if y < my {
		y = my
	}
	if x+w > mx+mw {
		x = mx + mw - w
	}
	if y+h > my+mh {
		y = my + mh - h
	}
	if x < mx { // 窗口比矩形还宽/高：贴左/上角
		x = mx
	}
	if y < my {
		y = my
	}
	return x, y
}

// shcore.GetDpiForMonitor（Win8.1+）：permonitorv2 下取指定屏的有效 DPI
// （含用户缩放设置）。Win7 无 shcore，Find 失败走 GetDeviceCaps 回退。
var procGetDpiForMonitor = syscall.NewLazyDLL("shcore.dll").NewProc("GetDpiForMonitor")

// monitorDPIAt 返回坐标 (x,y) 所在显示器的有效 DPI（96=100% 缩放）。
// 取不到时逐级回退：主屏系统 DPI（GetDeviceCaps）→ 96（此时偏移按
// 1:1 处理，与旧物理像素行为一致）。偏移折算见 windowPos 的 posCursor
// 分支；本函数只关心水平 DPI（MDT_EFFECTIVE_DPI 的 X/Y 恒相同）。
func monitorDPIAt(x, y int32) int {
	if r := win.MonitorFromPoint(win.POINT{X: x, Y: y}, win.MONITOR_DEFAULTTONEAREST); r != 0 {
		if err := procGetDpiForMonitor.Find(); err == nil {
			var dpiX, dpiY uint32
			// MDT_EFFECTIVE_DPI=0：manifest 声明 permonitorv2，返回该屏真实缩放。
			if hr, _, _ := procGetDpiForMonitor.Call(uintptr(r), 0,
				uintptr(unsafe.Pointer(&dpiX)), uintptr(unsafe.Pointer(&dpiY))); hr == 0 && dpiX > 0 {
				return int(dpiX)
			}
		}
	}
	hDC := win.GetDC(0)
	defer win.ReleaseDC(0, hDC)
	if d := win.GetDeviceCaps(hDC, win.LOGPIXELSX); d > 0 {
		return int(d)
	}
	return 96
}

// dpiScaledOffset 把逻辑像素偏移 v 按所在屏 DPI 折算成物理像素
// （MulDiv 就近取整；96=100% 缩放时 1:1，即与旧物理像素行为一致）。
func dpiScaledOffset(v, dpi int) int {
	return int(win.MulDiv(int32(v), int32(dpi), 96))
}

// workRectAt 返回坐标 (x,y) 所在显示器的工作区矩形（MONITORINFO.RcWork，
// 系统已扣除任务栏等 AppBar——任务栏可能在任意边、高度/宽度可变，均由
// 系统动态给出，不用固定值；坐标在所有屏之外时取最近屏）。获取失败返回
// 零值，由调用方兜底。
func workRectAt(x, y int32) (left, top, width, height int) {
	r := win.MonitorFromPoint(win.POINT{X: x, Y: y}, win.MONITOR_DEFAULTTONEAREST)
	if r == 0 {
		return 0, 0, 0, 0
	}
	var mi win.MONITORINFO
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	if !win.GetMonitorInfo(win.HMONITOR(r), &mi) {
		return 0, 0, 0, 0
	}
	return int(mi.RcWork.Left), int(mi.RcWork.Top),
		int(mi.RcWork.Right - mi.RcWork.Left), int(mi.RcWork.Bottom - mi.RcWork.Top)
}

// ApplyMaximize 必须在窗口可见之后调用。
func (c *Config) ApplyMaximize(mw *walk.MainWindow) {
	if c.Maximized {
		win.ShowWindow(mw.Handle(), win.SW_MAXIMIZE)
	}
}

// CaptureFrom 在关闭前抓取当前窗口状态。
func (c *Config) CaptureFrom(mw *walk.MainWindow, colNo, colName, colRemark int) {
	if mw == nil || mw.IsDisposed() {
		return
	}
	c.Maximized = win.IsZoomed(mw.Handle())
	// 记忆置顶选项开启时，抓取当前置顶状态供下次启动恢复。
	if c.RememberTopmost {
		c.Topmost = isWindowTopmost(mw.Handle())
	}
	if !c.Maximized {
		b := mw.BoundsPixels()
		if b.Width >= minWidth && b.Height >= minHeight {
			c.X, c.Y = b.X, b.Y
			// 宽高按 96-DPI 逻辑像素落盘（÷ 所在屏 DPI）：下次在任意缩放率
			// 的显示器上打开时由 windowPos/sizeAtDPI 按目标屏折算，视觉大小
			// 一致——否则同一物理尺寸跨缩放屏开一次变一次。
			dpi := int(win.GetDpiForWindow(mw.Handle()))
			if dpi <= 0 {
				dpi = 96
			}
			c.Width = int(win.MulDiv(int32(b.Width), 96, int32(dpi)))
			c.Height = int(win.MulDiv(int32(b.Height), 96, int32(dpi)))
		}
	}
	if colNo >= minColNo {
		c.ColNo = colNo
	}
	if colName >= 60 {
		c.ColName = colName
	}
	// 「提示信息宽度跟随窗口」开启时不更新 ColRemark：保持勾选前记忆的
	// 宽度，取消勾选后恢复（自适应宽度本身不落盘）。
	if !c.RemarkFollow && colRemark >= 60 {
		c.ColRemark = colRemark
	}
}

// Save 以 CRLF 写出 ini（UTF-8，FontName 可能含非 ASCII 字符）。
func (c *Config) Save() {
	if c.path == "" {
		c.path = configPath()
	}
	max := 0
	if c.Maximized {
		max = 1
	}
	darkInt := 0
	if c.DarkMode {
		darkInt = 1
	}
	clearInt := 0
	if c.ClearAfterLaunch {
		clearInt = 1
	}
	altInt := 0
	if c.AltRows {
		altInt = 1
	}
	fixedNoInt := 0
	if c.FixedNo {
		fixedNoInt = 1
	}
	showAllInt := 0
	if c.ShowAllOnEmpty {
		showAllInt = 1
	}
	fuzzyInt := 0
	if c.EngFuzzy {
		fuzzyInt = 1
	}
	rememberInt := 0
	if c.RememberTopmost {
		rememberInt = 1
	}
	topInt := 0
	if c.Topmost {
		topInt = 1
	}
	recordInt := 0
	if c.RecordLaunchCount {
		recordInt = 1
	}
	showInt := 0
	if c.ShowLaunchCount {
		showInt = 1
	}
	sortInt := 0
	if c.SortByLaunchCount {
		sortInt = 1
	}
	evIntVal := 0
	if c.EvEnabled {
		evIntVal = 1
	}
	historyInt := 0
	if c.SearchHistoryEnabled {
		historyInt = 1
	}
	forceModeInt := 0
	if c.EvForceModeEnabled {
		forceModeInt = 1
	}
	evTipModInt := 0
	if c.EvTipShowModified {
		evTipModInt = 1
	}
	evTipCreInt := 0
	if c.EvTipShowCreated {
		evTipCreInt = 1
	}
	evTipSizeInt := 0
	if c.EvTipShowSize {
		evTipSizeInt = 1
	}
	// [History] 段逐行写出：History1=最近一条，序号递增即更旧（normalize 已裁剪 ≤50）。
	var hb strings.Builder
	for i, s := range c.SearchHistory {
		fmt.Fprintf(&hb, "History%d=%s\r\n", i+1, s)
	}
	historyLines := hb.String()
	evSubInt := 0
	if c.EvSubEnabled {
		evSubInt = 1
	}
	remarkFollowInt := 0
	if c.RemarkFollow {
		remarkFollowInt = 1
	}
	deadInt := 0
	if c.DeadFixEnabled {
		deadInt = 1
	}
	deadParamInt := 0
	if c.DeadFixParam {
		deadParamInt = 1
	}
	body := fmt.Sprintf(
		"; CLaunch-search 配置文件（自动生成，可手改）\r\n"+
			"[Window]\r\n"+
			"X=%d\r\n"+
			"Y=%d\r\n"+
			"Width=%d\r\n"+
			"Height=%d\r\n"+
			"Maximized=%d\r\n"+
			"; 窗口打开位置：0=上个位置（默认，X/Y 记忆）1=屏幕中心位置 2=指定坐标 3=光标周围；\r\n"+
			"; 修改后重启程序生效（当前会话位置不变）\r\n"+
			"WinPosMode=%d\r\n"+
			"; 「光标周围」的偏移量（WinPosMode=3 时生效）：窗口中心 = 光标 + (DX,DY)\r\n"+
			"; 偏移（逻辑像素，可负，按光标所在屏缩放折算，100%% 屏 1:1），(0,0)=光标\r\n"+
			"; 居中（默认）；正值窗口往右/下移，负值往左/上移，偏移过大由程序夹回\r\n"+
			"; 光标所在屏工作区\r\n"+
			"WinPosCursorDX=%d\r\n"+
			"WinPosCursorDY=%d\r\n"+
			"; 指定位置的坐标（WinPosMode=2 时生效）：窗口左边到虚拟桌面最左侧 /\r\n"+
			"; 窗口上边到虚拟桌面最上方的距离；负值合法（副屏在主屏左侧/上方时）\r\n"+
			"WinPosX=%d\r\n"+
			"WinPosY=%d\r\n"+
			"\r\n"+
			"[Columns]\r\n"+
			"ColNo=%d\r\n"+
			"ColName=%d\r\n"+
			"ColRemark=%d\r\n"+
			"; 提示信息宽度跟随窗口：1=开 0=关（默认）。开启后提示信息列吃掉窗口剩余宽度\r\n"+
			"; （恒无横向滚动条、该列不可拖宽）；关闭后恢复开启前记忆的宽度\r\n"+
			"RemarkFollow=%d\r\n"+
			"\r\n"+
			"[Appearance]\r\n"+
			"FontName=%s\r\n"+
			"FontSize=%d\r\n"+
			"; 状态栏字号（pt），独立于主界面字号；默认 8（比主界面小 2）\r\n"+
			"StatusFontSize=%d\r\n"+
			"; 悬停气泡字号（pt），独立于主界面字号；默认 10\r\n"+
			"HoverFontSize=%d\r\n"+
			"; 图标来源：0=菜单图标（小，CLaunch 列表用的小图标） 1=按钮图标（大）\r\n"+
			"; 显示大小不在这里指定，始终跟随 CLaunch 配置：\r\n"+
			";   菜单 = [CLaunch.ini SubMenu] IconSize，按钮 = [Design.ini] IconSizeDisp\r\n"+
			"; 各乘以 dpi/96 得到实际绘制尺寸（cell）。改 CLaunch 设置即自动同步。\r\n"+
			"IconSource=%d\r\n"+
			"; 图标大小（旧字段，已不再驱动渲染，保留以兼容旧配置）\r\n"+
			"IconSize=%d\r\n"+
			"; 行内上下留白（逻辑像素，单侧），行高 = 图标高 + 2×该值\r\n"+
			"RowPadding=%d\r\n"+
			"; 交错行颜色：1=开 0=关（默认）；奇数行用交错底色（浅色=浅灰、深色=比列表底略浅），\r\n"+
			"; 结果列表与死链选择窗同步生效\r\n"+
			"AltRows=%d\r\n"+
			"; 固定序号：1=序号钉在可视行位上（可视区第一行恒为 1，内容滚动数字不动），\r\n"+
			"; 快捷键「打开序号 N」跟随屏幕显示的序号 / 0=序号跟随结果项滚动（默认）\r\n"+
			"FixedNo=%d\r\n"+
			"; 深色外观：true=深色 / false=浅色（默认）。仅本程序，不影响系统主题\r\n"+
			"DarkMode=%d\r\n"+
			"; 启动程序后是否清空搜索框：true=清空（默认）/ false=保留\r\n"+
			"ClearAfterLaunch=%d\r\n"+
			"; 记忆置顶选项：true=退出时保存置顶状态并在下次启动恢复 / false=不记忆（默认）\r\n"+
			"RememberTopmost=%d\r\n"+
			"; 上次的置顶状态（仅 RememberTopmost=true 时生效）\r\n"+
			"Topmost=%d\r\n"+
			"; ESC 行为（搜索框为空时按 ESC）：0=无 1=最小化窗口 2=关闭窗口（默认 0=无）\r\n"+
			"EscAction=%d\r\n"+
			"; 搜索历史（启动程序时的搜索词）：1=启用（默认）0=关闭；关闭时不记录、\r\n"+
			"; 不显示下拉按钮，已存历史保留（重新开启后恢复）\r\n"+
			"SearchHistoryEnabled=%d\r\n"+
			"; 输入框为空时显示全部程序（效果等同输入 *）：1=开 0=关（默认）；\r\n"+
			"; 启动时同样生效，图标仍懒加载不拖慢启动\r\n"+
			"ShowAllOnEmpty=%d\r\n"+
			"; 英文模糊搜索：1=开（默认）0=关。关闭后英文名称只保留前缀匹配\r\n"+
			"; （mi 命中 MinaKorti；Kor 子串 / MK 缩写 / cufrhp 连打等不再命中），\r\n"+
			"; 中文名称的拼音简拼/全拼不受影响\r\n"+
			"EngFuzzy=%d\r\n"+
			"\r\n"+
			"; 启动次数三开关（均默认开启）：1=开 0=关。三者相互独立。\r\n"+
			"; 记录启动次数：关闭后不再写 RunLog.ini，内存计数也随之冻结（历史记录不变）\r\n"+
			"RecordLaunchCount=%d\r\n"+
			"; 显示启动次数：关闭后悬停气泡与状态栏都不再显示次数\r\n"+
			"ShowLaunchCount=%d\r\n"+
			"; 按启动次数排序：关闭后常规搜索不按次数排序（输入 * 的全量视图仍按次数降序）\r\n"+
			"SortByLaunchCount=%d\r\n"+
			"\r\n"+
			"; 窗口内热键（仅本程序窗口激活时生效）。每功能一个键，值为逗号分隔的\r\n"+
			"; \"Mods:VK\" 对（最多 5 个）。Mods：1=Alt 2=Ctrl 4=Shift 8=Win（可组合相加）；\r\n"+
			"; VK：虚拟键码（0x30-0x39=0-9、0x41-0x5A=A-Z、0x70-0x87=F1-F24 等），0 表示未设置。\r\n"+
			"; 例：Num1=1:49,2:66 表示 Alt+1 与 Ctrl+B 都触发序号 1。\r\n"+
			"; 修改后需重启程序（或重新打开设置点确定）生效。\r\n"+
			"[Hotkeys]\r\n"+
			"Num1=%s\r\n"+
			"Num2=%s\r\n"+
			"Num3=%s\r\n"+
			"Num4=%s\r\n"+
			"Num5=%s\r\n"+
			"Num6=%s\r\n"+
			"Num7=%s\r\n"+
			"Num8=%s\r\n"+
			"Num9=%s\r\n"+
			"Num10=%s\r\n"+
			"; 打开父文件夹快捷键（右键菜单项也有对应操作），空=未设置\r\n"+
			"Parent=%s\r\n"+
			"; 运行级别快捷键：程序是标准用户时=以管理员身份运行，是管理员时=以标准用户身份运行；空=未设置\r\n"+
			"RunLevel=%s\r\n"+
			"; 复制名称 / 复制描述快捷键（右键菜单对应项同步显示），空=未设置\r\n"+
			"CopyName=%s\r\n"+
			"CopyTip=%s\r\n"+
			"; 仅Everything切换快捷键（仅总开关 EvEnabled 开启时生效），空=未设置\r\n"+
			"EvMode=%s\r\n"+
			"\r\n"+
			"; 首次运行探测到的 CLaunch 数据文件位置，之后直接复用以加快启动。\r\n"+
			"; 移动过 CLaunch 后可删掉这两行（或整个文件）让程序重新探测。\r\n"+
			"[Paths]\r\n"+
			"CLaunchIni=%s\r\n"+
			"ClIcons=%s\r\n"+
			"\r\n"+
			"; Everything 候补搜索：本地结果不足时，用 Everything 搜索做补充。\r\n"+
			"; 需要 Everything 正在运行；不可用时静默跳过，不影响正常搜索。\r\n"+
			"[Everything]\r\n"+
			"; Everything 总开关（默认 0=关闭，1=启用）：关闭后整个页面置灰；\r\n"+
			"; 勾选时校验 dll / Everything 运行 / 1.5 版本，不通过自动取消勾选并提示\r\n"+
			"EvEnabled=%d\r\n"+
			"; 搜索候补子开关（总开关开启时再控制候补是否生效）\r\n"+
			"EvSubEnabled=%d\r\n"+
			"; 本地结果少于等于该值(0-10)时用 Everything 补充；0=仅本地结果为空时\r\n"+
			"EvThreshold=%d\r\n"+
			"; 候补结果最多条数(1-50)\r\n"+
			"EvMax=%d\r\n"+
			"; 候补搜索限定的扩展名(| 分隔,小写不带点;留空=不限定,搜全部)\r\n"+
			"EvExts=%s\r\n"+
			"; 死链自动寻找开关（默认 1=启用）：死链按钮点击后自动搜索同名程序弹窗选择\r\n"+
			"DeadFixEnabled=%d\r\n"+
			"; 死链搜索结果最多条数(1-50)\r\n"+
			"DeadFixMax=%d\r\n"+
			"; ev 结果启动时继承原按钮「参数」「权限级别」（默认 1=启用）\r\n"+
			"DeadFixParam=%d\r\n"+
			"; 仅Everything结果最多条数(1-50)，独立于候补上限\r\n"+
			"EvForceMax=%d\r\n"+
			"; 仅Everything 模式开关：1=启用（默认）0=关闭；关闭后右键菜单不显示\r\n"+
			"; 「仅Everything」项、快捷键不再生效\r\n"+
			"EvForceModeEnabled=%d\r\n"+
			"; ev 结果悬停提示：显示修改时间（默认 1）/ 创建时间（默认 0）/ 大小（默认 0，自动格式 MB/GB 等）\r\n"+
			"EvTipShowModified=%d\r\n"+
			"EvTipShowCreated=%d\r\n"+
			"EvTipShowSize=%d\r\n"+
			"; 仅Everything搜索限定的扩展名(| 分隔,小写不带点;留空=不限定,搜全部)，独立于候补扩展名\r\n"+
			"EvForceExts=%s\r\n"+
			"; Everything 结果条目文字颜色（0xRRGGBB，默认 0xF45F01 橙色）\r\n"+
			"EvTextColor=0x%06X\r\n"+
			"; 屏蔽路径（| 分隔，路径包含即不显示；如 __MACOSX、\\temp\\）\r\n"+
			"EvBlockPaths=%s\r\n"+
			"\r\n"+
			"; 搜索历史（启动程序时的搜索词）：History1=最近一条，序号递增即更旧，最多 50 条\r\n"+
			"[History]\r\n"+
			"%s",
		c.X, c.Y, c.Width, c.Height, max, c.WinPosMode, c.WinPosCursorDX, c.WinPosCursorDY, c.WinPosX, c.WinPosY,
		c.ColNo, c.ColName, c.ColRemark, remarkFollowInt,
		c.FontName, c.FontSize, c.StatusFontSize, c.HoverFontSize, c.IconSource, c.IconSize, c.RowPadding, altInt, fixedNoInt, darkInt, clearInt, rememberInt, topInt, c.EscAction, historyInt, showAllInt, fuzzyInt, recordInt, showInt, sortInt,
		c.NumHotkeys[0].encode(),
		c.NumHotkeys[1].encode(),
		c.NumHotkeys[2].encode(),
		c.NumHotkeys[3].encode(),
		c.NumHotkeys[4].encode(),
		c.NumHotkeys[5].encode(),
		c.NumHotkeys[6].encode(),
		c.NumHotkeys[7].encode(),
		c.NumHotkeys[8].encode(),
		c.NumHotkeys[9].encode(),
		c.ParentHotkeys.encode(),
		c.RunLevelHotkeys.encode(),
		c.CopyNameHotkeys.encode(),
		c.CopyTipHotkeys.encode(),
		c.EvModeHotkeys.encode(),
		c.PathIni, c.PathIcons,
		evIntVal, evSubInt, c.EvThreshold, c.EvMax, strings.Join(c.EvExts, "|"), deadInt, c.DeadFixMax, deadParamInt, c.EvForceMax, forceModeInt, evTipModInt, evTipCreInt, evTipSizeInt, strings.Join(c.EvForceExts, "|"), c.EvTextColor, strings.Join(c.EvBlockPaths, "|"), historyLines)

	if err := os.WriteFile(c.path, []byte(body), 0644); err != nil {
		// 不静默吞掉：写失败（磁盘满/目录只读/文件被占用）意味着设置、搜索
		// 历史、路径缓存全部丢失且用户无感知。进程内只弹一次窗提示。
		reportConfigSaveError(err, c.path)
		return
	}
}

// parseHotkeySet 解析 INI 里的快捷键值：逗号分隔的 "Mods:VK" 对（最多 5 个）。
// Mods/VK 支持十进制或 0x 十六进制（base 0）。非法项静默跳过（与其它键容错一致）。
func parseHotkeySet(val string) HotkeySet {
	var s HotkeySet
	for _, part := range strings.Split(val, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		ci := strings.Index(part, ":")
		if ci < 0 {
			continue
		}
		mods, err1 := strconv.ParseUint(strings.TrimSpace(part[:ci]), 0, 32)
		vk, err2 := strconv.ParseUint(strings.TrimSpace(part[ci+1:]), 0, 16)
		if err1 != nil || err2 != nil {
			continue
		}
		s.Add(Hotkey{Mods: uint32(mods), VK: uint16(vk)})
	}
	return s
}

// splitEvList 解析 INI 里的 | 分隔列表（扩展名 / 屏蔽路径通用），过滤空项。
func splitEvList(val string) []string {
	parts := strings.Split(val, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// normalizeEvExts 规范化扩展名列表：去首尾空白、去前导点、转小写、去空项
// （如 " EXE " / ".lnk" / "Bat" → exe / lnk / bat）。空列表 = 不限定搜全部。
func normalizeEvExts(exts []string) []string {
	out := make([]string, 0, len(exts))
	for _, e := range exts {
		e = strings.ToLower(strings.TrimSpace(e))
		e = strings.TrimPrefix(e, ".")
		if e != "" {
			out = append(out, e)
		}
	}
	return out
}

// 以下三个访问器给 sortResults / tipTextFor / statusTextFor 使用：
// 它们经由包级 activeCfg 读取当前配置，而 activeCfg 在测试中可能为 nil
// （未经过 main 初始化）。nil 时按默认值（三开关全开）返回，保证既有测试
// （如 TestSortNameBeforeTip 期望次数排序生效）行为不变。
func (c *Config) recordLaunchCount() bool { return c == nil || c.RecordLaunchCount }
func (c *Config) showLaunchCount() bool   { return c == nil || c.ShowLaunchCount }
func (c *Config) sortByLaunchCount() bool { return c == nil || c.SortByLaunchCount }

// engFuzzy：英文模糊搜索开关（keywordTier 的 strict 门控用）。nil / 未配置
// 时按默认 true（模糊开启）——单测里常无 activeCfg，保持宽松行为。
func (c *Config) engFuzzy() bool { return c == nil || c.EngFuzzy }

// evTipShowModified / evTipShowCreated / evTipShowSize：ev 结果悬停提示的
// 行开关。修改时间默认显示（nil 时按默认 true）；创建时间、大小默认隐藏。
func (c *Config) evTipShowModified() bool { return c == nil || c.EvTipShowModified }
func (c *Config) evTipShowCreated() bool  { return c != nil && c.EvTipShowCreated }
func (c *Config) evTipShowSize() bool     { return c != nil && c.EvTipShowSize }
