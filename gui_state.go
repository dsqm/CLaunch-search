package main

// gui.go 拆分说明（见各文件头注释）：
//   - gui.go          runGUI 主体：控件创建 / 搜索更新 / Everything 候补 / 启动流程
//   - gui_launch.go   启动链路：按行启动 / 死链自动寻找拦截 / 热键启动闪烁 / 复制取行
//   - gui_context.go  右键菜单：列表按行动态菜单 / 链接命中 / 主窗口与状态栏菜单
//
// 本文件承载拆分所需的「包级共享」：主窗口控件引用与少量跨文件状态。
// 大多为 UI 线程读写（事件回调 / mw.Synchronize 回填），无数据竞争；
// 例外是 stopped：UI 线程写、后台 goroutine 一律 atomic 读（见下）。
// 程序单实例常驻（见 singleinstance.go），不存在多窗口并发使用。

import (
	"claunch-search/libs/walk"
)

// 主窗口控件引用：runGUI 创建后赋值（包级声明，拆分文件直接引用）。
var (
	mw     *walk.MainWindow
	le     *walk.LineEdit
	tv     *walk.TableView
	status *walk.Label
	hover  *hoverTip // SetVisible 后创建（见 hover.go 的 newHoverTip；调用点在 gui.go 启动流程）
)

// 跨文件共享状态（原为 runGUI 局部变量，拆分后提升包级）：
var (
	// stopped 退出标记：窗口 Closing / Run 返回后置 1，后台 goroutine
	// （死链搜索 / Everything 查询 / 轮询）据此停止工作。
	stopped int32

	// hoverRow 当前悬停/键盘选中的行（用于回车启动），与 walk 的
	// currentIndex 解耦以避免悬停滚动。
	hoverRow = -1

	// histIdx 历史浏览游标：↑ 回填历史时指向当前加载的 SearchHistory
	// 下标（-1=未在浏览）。会话在按键时自校验（输入框内容必须仍等于该条
	// 历史，被手动编辑即失效），↓/Tab 进入列表导航也会结束会话。
	histIdx = -1

	// lastEvQ 最近一次触发 Everything 候补查询的词：词没变的 update 不
	// 重复触发；启动链路成功启动后重置（同词可重新触发候补）。
	lastEvQ string
)

// uiDeps 承载从 runGUI 闭包世界「外借」给拆分文件的动态依赖：
// 结果集快照与几个仍定义在 runGUI 内的回调（update / 仅Everything切换 /
// 设置入口）。经 uiDepsNow() 在每次事件回调执行时惰性构造，保证取到
// 当时的最新 filtered（不能用方法值固化快照，否则列表更新后引用旧集）。
// 控件引用与配置读取走包级（mw/le/tv/hover/activeCfg），不在此列。
type uiDeps struct {
	filtered      []*Button // 当前搜索结果集（UI 线程同步更新，事件时刻快照）
	update        func()    // 刷新列表（「启动后清空」等场景）
	toggleEvForce func()    // 切换「仅Everything」模式（总开关开启时生效）
	openSettings  func()    // 打开设置对话框（runGUI 的 settingsHandler）
}
