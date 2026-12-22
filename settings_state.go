package main

import "claunch-search/libs/walk"

// settingsDialog 持有设置对话框的所有状态与控件引用，方便按页面拆分到多个文件。
//
// 构造时从 cfg 拷贝初值到 new* 字段供控件修改；「确定」时再由 applyChanges
// 把 new* 写回 cfg。非「常规」页首次切到对应页签时才构建（懒加载，见 setupLazyLoading）。
type settingsDialog struct {
	// ---- 入参 ----
	owner         walk.Form
	cfg           *Config
	sizes         []int
	onTheme       func(dark bool)
	rebuildPinyin func() bool

	// ---- 对话框与页签 ----
	dlg         *walk.Dialog
	tab         *walk.TabWidget
	pageGeneral *walk.TabPage
	pageHotkeys *walk.TabPage
	pageEv      *walk.TabPage
	pageHelp    *walk.TabPage
	pageAbout   *walk.TabPage
	generalHost walk.Container
	hotkeysHost walk.Container
	evHost      walk.Container
	svGeneral   *walk.ScrollView
	svHotkeys   *walk.ScrollView
	svEv        *walk.ScrollView

	// ---- 主题相关 ----
	// dlgLabels 收集需要跟随主题变色的文字标签，供 applyDialogTheme 使用。
	dlgLabels []*walk.Label
	// dlgNumberEdits 收集所有 NumberEdit 控件，供 applyNumberEditColors 着色：
	// NumberEdit 的内部 Edit 由自身 WndProc 接管 WM_CTLCOLOREDIT，对话框级
	// 主题（Composite 的 formBGWndProc）收不到，需显式 SetTextColor。
	dlgNumberEdits []*walk.NumberEdit
	// tabsBrush 是 Tab 页深色背景刷（浅色为 nil）；applyTabsBG 创建/释放。
	tabsBrush walk.Brush

	// ---- 常规页控件引用 ----
	// combo 是图标大小下拉框（sizes 为空时为 nil）；主题切换时同步下拉列表底色。
	combo *walk.ComboBox
	// escCombo 是 ESC 行为下拉框；主题切换时同步下拉列表底色。
	escCombo *walk.ComboBox
	// posCombo 是窗口打开位置下拉框；主题切换时同步下拉列表底色。
	posCombo *walk.ComboBox

	// ---- 常规页待写回状态 ----
	// newIconSource 是「图标来源」下拉框的选中项：
	// 0=菜单图标（小）/ 1=按钮图标（大），即 Config.IconSource 的取值。
	// 显示大小不在这里选，始终跟随 CLaunch 配置。
	newIconSource     int
	newDark           bool
	newClear          bool
	newRemember       bool
	newHistory        bool
	newShowAll        bool
	newEngFuzzy       bool
	newEscAction      int
	newRecord         bool
	newShow           bool
	newSort           bool
	newName           string
	newSize           int
	newStatusFontSize int
	newHoverFontSize  int
	newRowPad         int
	newAltRows        bool
	newFixedNo        bool
	newRemarkFollow   bool // 「提示信息宽度跟随窗口」新勾选状态
	// 窗口打开位置（见 config.go 的 posXXX 常量）：
	// newWinPosMode 是模式下标；newWinPosX/Y 是「指定坐标」坐标；
	// newWinPosCursorDX/DY 是「光标周围」偏移（窗口中心=光标+偏移）。
	newWinPosMode     int
	newWinPosCursorDX int
	newWinPosCursorDY int
	newWinPosX        int
	newWinPosY        int

	// ---- 快捷键页待写回状态 ----
	newNumHotkeys [10]HotkeySet
	newParent     HotkeySet
	newAdmin      HotkeySet
	newCopyName   HotkeySet
	newCopyTip    HotkeySet
	newEvMode     HotkeySet
	// hotkeyFeatures 是 15 个功能的 UI 状态（每个功能一组快捷键，最多 5 个，
	// 见 settings_hotkeys.go 的 hotkeyFeature）。「仅Everything」开关跨页置灰
	// 通过 setHotkeySlotEnabled 联动。
	hotkeyFeatures []*hotkeyFeature
	// hotkeyBuildNext 是快捷键页分片构建进度：下一个待构建的功能槽下标
	// （0=未开始，hotkeySlotCount=全部建完）。见 buildHotkeysChunk。
	hotkeyBuildNext int
	// evBuild 是 Everything 页分片构建的中间状态（各分组控件引用 + 灰态联动），
	// evBuildStep 是构建进度：0=未开始，5=全部建完。见 buildEvChunk。
	evBuild     *evBuildState
	evBuildStep int
	// capture 是快捷键录入钩子；快捷键页首次构建时安装（见 buildHotkeys），
	// 对话框关闭时统一卸载（见 run）。
	capture *hotkeyCapture

	// ---- Everything 页待写回状态 ----
	newEvEnabled          bool
	newEvSubEnabled       bool
	newEvThreshold        int
	newEvMax              int
	newDeadFixEnabled     bool
	newDeadFixMax         int
	newDeadFixParam       bool
	newEvForceMax         int
	newEvForceModeEnabled bool
	newEvTipMod           bool
	newEvTipCre           bool
	newEvTipSize          bool
	// 以下控件懒加载：页未构建时为 nil，applyChanges 时跳过写回（配置没动过）。
	leEvColor     *walk.LineEdit
	leEvForceExts *walk.LineEdit
	leEvExts      *walk.LineEdit
	edEvBlock     *walk.TextEdit

	// ---- 懒加载标志（页签首次切到时构建内容并套外观）----
	builtHelp    bool
	builtAbout   bool
	builtHotkeys bool
	builtEv      bool

	// ---- 字体与最终结果 ----
	// dlgFont 在 newSettingsDialog 时创建一次，applyLook 反复套用到懒加载新控件。
	dlgFont *walk.Font
	// changed 在 applyChanges 中置位；run 返回它表示「是否有设置变化」。
	changed bool
}
