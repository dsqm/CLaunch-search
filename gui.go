package main

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
)

func runGUI(cfg *Config, p appPaths) {
	// 启动优化的核心：这些重数据（按钮/图标/拼音索引/图标尺寸）原本在 main 里同步加载，
	// 会阻塞窗口显示。现在改为局部变量，由下方后台 goroutine 加载完毕后经
	// mw.Synchronize 回填；窗口先以「正在加载…」状态秒开，利用用户还没输入的时间完成加载。
	var (
		buttons []*Button
		// allButtons 是与 ClIcons.bin 槽位一一对应的「合并前」按钮列表
		// （含被合并掉的重复位置）。图标记录分组（ParseIconTable）与
		// 覆盖图标参数（SelectLayers）都必须用它，用合并后的 buttons 会错位。
		allButtons []*Button
		// iconEntries 是按「容器→按钮→2或4条记录」顺序解析出的图标记录组，
		// 取代了原先按尺寸分组的 byWidth（那样无法区分主/小图标、遇覆盖图标会错位）。
		iconEntries []IconEntry
		iconData    []byte
		// metrics 是从 CLaunch 配置读到的尺度参数（dpi / 按钮显示大小 / 菜单显示大小），
		// 决定图标实际绘制尺寸（cell）与覆盖图标定位。
		metrics   Metrics
		dataReady int32 // 0=后台加载中（update 只显示「正在加载…」），1=完成可搜索
	)
	runLogPath = p.RunLog // 包级：死链弹窗启动替代程序时记录次数用（见 evdeadpick.go）
	// 后台数据回填提交到 UI 线程的闸门：首帧绘制完成、结果列表创建并套色后再放开。
	// 避免字体计算与模型刷新排在显示窗口之前，拖慢搜索框出现。
	uiBackfillGate := make(chan struct{})
	// 捕获任何运行时 panic，以弹窗形式暴露，而不是「没反应」。
	defer func() {
		if r := recover(); r != nil {
			_ = walk.MsgBox(nil, "CLaunch-search 崩溃",
				fmt.Sprintf("运行出错：\n%v", r), walk.MsgBoxIconError)
		}
	}()

	// 运行模式（提权/降权/无法降权）启动时判定一次：决定右键菜单与快捷键的
	// 「运行级别操作」显示与行为（见 privilege.go 的 initRunMode）。
	initRunMode()

	// mw/le/tv/status/hover 为包级控件引用（见 gui_state.go）：拆分出去的
	// 启动链 / 右键菜单文件（gui_launch.go / gui_context.go）直接引用。
	var err error
	mw, err = walk.NewMainWindow()
	if err != nil {
		fatal("初始化失败", "创建主窗口失败：%v", err)
	}
	// 自动聚焦推迟到首帧与后台回填之后由本程序显式执行：
	// walk 默认在首次布局时聚焦首个可聚焦控件，会触发输入法初始化并阻塞
	// 消息循环，使搜索框出现后长时间无法响应。这里关闭该自动路径。
	mw.SetAutoFocusOnLayout(false)
	updateWindowTitle(mw)
	cfg.ApplyTo(mw)
	// 子类化主窗口：接收窗口内热键（按键消息，仅窗口激活时生效）。
	attachMainWndProc(mw)
	topmostMW = mw
	// ShellExecute 错误弹窗的所有者：传主窗口句柄，系统弹窗置顶时也能盖在上面。
	launchOwnerHwnd = mw.Handle()
	// 连锁启动调度器（CLaunch「同時起動アイテム」）：launchWithExtra 检测到
	// 连锁配置时经此进入「主按钮+目标」启动时间线（见 gui_launch.go）。
	fireChain = fireChainLaunch

	// 防闪烁：主窗口加 WS_CLIPCHILDREN，擦背景时不画到子控件（搜索框/列表/状态栏）
	// 下面，否则打字/删除触发重绘时子控件会一闪一闪。
	if mwStyle := win.GetWindowLong(mw.Handle(), win.GWL_STYLE); mwStyle != 0 {
		win.SetWindowLong(mw.Handle(), win.GWL_STYLE, int32(mwStyle|win.WS_CLIPCHILDREN))
	}

	vlayout := walk.NewVBoxLayout()
	vlayout.SetMargins(walk.Margins{HNear: 8, VNear: 8, HFar: 8, VFar: 8})
	vlayout.SetSpacing(6)
	mw.SetLayout(vlayout)

	// 搜索框 + 右侧历史下拉按钮（▾）：包进一行 HBox。历史开关关闭时不创建
	// 按钮（见下方），布局里只有搜索框。
	var btnHistory *walk.PushButton
	searchRow, _ := walk.NewComposite(mw)
	hbSearch := walk.NewHBoxLayout()
	hbSearch.SetMargins(walk.Margins{})
	hbSearch.SetSpacing(4)
	searchRow.SetLayout(hbSearch)

	le, err = walk.NewLineEdit(searchRow)
	if err != nil {
		fatal("初始化失败", "创建搜索框失败：%v", err)
	}
	// 拦截 WM_GETDLGCODE，配合主循环跳过 IsDialogMessage，消除回车/ESC 的报错声。
	subclassLineEdit(le)

	if cfg.SearchHistoryEnabled {
		btnHistory, err = walk.NewPushButton(searchRow)
		if err == nil {
			btnHistory.SetText("▾")
			btnHistory.SetToolTipText("搜索历史")
			btnHistory.SetMinMaxSize(walk.Size{Width: 30, Height: 0}, walk.Size{Width: 30, Height: 0})
		}
	}

	// 结果列表的创建成本高（内部要创建 frozen/normal 两套 SysListView32 并读主题配色）。
	// 先用轻量 Composite 占住可伸缩区域，首帧显示后再在其中创建 TableView。
	tableHost, err := walk.NewComposite(mw)
	if err != nil {
		fatal("初始化失败", "创建结果列表容器失败：%v", err)
	}
	vlayout.SetStretchFactor(tableHost, 1)
	var colNo, colName, colRemark *walk.TableViewColumn

	status, err = walk.NewLabel(mw)
	if err != nil {
		fatal("初始化失败", "创建状态标签失败：%v", err)
	}
	// 【窗口不随内容变大】walk 的 Label 默认 EllipsisNone，此时 static.shrinkable()
	// 返回 false，布局项的 MinSize 直接等于「整行文本的完整宽度」。而 SetText 内部会
	// 调 RequestLayout()，FormBase.startLayout() 发现窗口客户区比布局最小宽度还窄时，
	// 会主动 SetSizePixels 把主窗口撑大。于是鼠标悬停到备注很长的行时（悬停会选中该行 ->
	// CurrentIndexChanged -> updateStatus -> status.SetText(长文本)），窗口就被拉宽了。
	// 设成 EllipsisEnd 后 Label 变为 ShrinkableHorz，最小宽度归零，超长文本以「…」截断，
	// 窗口尺寸不再随状态栏内容自动变化。
	_ = status.SetEllipsisMode(walk.EllipsisEnd)

	// 初始主题（浅色/深色）：套色有 RedrawWindow(RDW_ALLCHILDREN) 等重型操作，
	// 挪到 SetVisible 后再做，不阻塞窗口首次绘制。见下方「套色 + 悬浮」段。

	var filtered []*Button
	matchText := ""
	// hoverRow / lastEvQ / stopped 原为局部变量，拆分后提升为包级（见 gui_state.go）。
	// uiDepsNow（赋值见下方 makeCtx 原位置）：惰性构造拆分文件（gui_launch.go /
	// gui_context.go）所需的动态依赖快照——每次事件回调执行时调用，保证
	// filtered 取到当时的最新值（不能用方法值固化快照，否则列表更新后仍
	// 引用旧集）。
	var uiDepsNow func() uiDeps
	// statusNoticeUntil 状态栏提示保活截止（UI 线程读写）：「Everything
	// 未运行」类提示的防挤掉窗口（见 updateStatus 开头与 setEvForceMode）。
	var statusNoticeUntil time.Time
	// update 结果去重：上次 SetModel 时的查询词与按钮列表底层数组指针（均在 UI 线程读写）。
	// 两者都没变说明结果集相同，跳过模型重建（避免尾随防抖的重复 update 销毁重建 ImageList）。
	var (
		lastQ          string
		lastButtonsPtr uintptr // 热重载换新按钮列表时必然变化
		lastStatus     string  // 状态栏上次显示的文本，未变则跳过 SetText
		iconsRefresh   bool    // 图标已更新，需重绘列表（懒建 Bitmap 进 ImageList），但无需重建模型
		lastForce      bool    // 上次模型重建时的仅Everything状态：切换模式时强制重建（见 update）

		// Everything 候补状态（见 everything.go）：totalSearchable 是可搜索程序
		// 总数（状态栏分母）；evApplied 在有候补结果应用后 +1，update 据此强制
		// 重建模型——filtered 已被候补结果扩展，重算后需恢复纯本地视图。
		// totalSearchable 只在按钮列表变更处重算（启动加载/热重载），
		// 不在每次 update 里 O(N) 重数。
		totalSearchable int
		evApplied       int
		lastEvApplied   int
	)
	// recountSearchable 重算可搜索程序总数（按钮列表换新时调用一次）。
	recountSearchable := func() {
		n := 0
		for _, b := range buttons {
			if isSearchable(b) {
				n++
			}
		}
		totalSearchable = n
	}

	// ---- 图标解码状态（延迟到首次搜索时，避免启动即解码全部图标拖慢启动）----
	var (
		iconsReady int32 // 图标已解码完成
		decoding   int32 // 正在后台解码（防重入）
		iconNative int   // 当前图标绘制尺寸（= CLaunch 的 cell，非 bin 缓存尺寸）
		iconCellH  int   // 行高（图标尺寸 + 上下留白）
		// iconLayers 是每槽位要渲染的素材（主图 + 可选覆盖图 + 定位参数），
		// 由 SelectLayers 按图标来源从 iconEntries 里挑出。
		iconLayers []IconLayer
		iconDPI    int // 覆盖图标定位用的 dpi（取自 CLaunch 配置）
		// iconGeomChanged：图标几何参数（尺寸/行高）变了，需销毁重建 ImageList。
		// walk 的 ImageList 只在 SetModel/Dispose 时销毁，几何变了若不重建，
		// 新尺寸位图会被塞进旧尺寸的 ImageList，超出的部分直接裁剪（图标显示不全）。
		iconGeomChanged bool
	)
	// decodeAll 在后台 goroutine 里做纯 CPU 解码（不碰 GDI）。
	decodeAll := func() []*image.RGBA {
		return buildIconImages(iconData, iconLayers, len(iconLayers), iconNative, iconCellH, iconDPI)
	}
	// assignAll 在主线程把解码结果赋给各按钮（GDI 调用须在主线程）。
	// 只存解码后的原图 IconImg，不创建 Bitmap——位图由 resultModel.Image
	// 按可见行懒建，避免一次性创建 287 个位图阻塞主线程。
	// 图标按「槽位」(b.Index) 取，因为合并重复位置后 buttons 的长度已不等于槽位数，
	// 但每个保留按钮的 Index 仍是它在 ClIcons.bin 里的原始槽位。
	assignAll := func(imgs []*image.RGBA) {
		for _, b := range buttons {
			// 先释放旧位图（walk.Bitmap 无 finalizer、ImageList 只复制不持有，
			// 直接置 nil 会泄漏 HBITMAP），再换新图标强制懒建。
			if b.Bitmap != nil {
				b.Bitmap.Dispose()
				b.Bitmap = nil
			}
			b.IconImg = nil
			if b.Index >= 0 && b.Index < len(imgs) && imgs[b.Index] != nil {
				b.IconImg = imgs[b.Index]
			}
		}
		atomic.StoreInt32(&iconsReady, 1)
		iconsRefresh = true // 让 update 触发一次重绘，懒建位图并进 ImageList
	}
	// ensureIcons 首次需要图标时后台解码；解码完成后刷新列表使其带上图标。
	var ensureIcons func()
	var update func()
	var updateStatus func()
	var setupHover func()
	// hover 已提升为包级（见 gui_state.go）：ensureIcons 完成回调要重绘列表
	// （newHoverTip 仍在 SetVisible 后创建）。
	// 仅Everything切换（赋值见 update 定义下方）：setEvForceMode 是幂等
	// 设置器，toggleEvForceMode 供热键/右键菜单调用（总开关开启时生效）。
	var setEvForceMode func(on bool)
	var toggleEvForceMode func()
	// Everything 候补（见 everything.go）：triggerEv 由 update 触发、在后台查询，
	// 结果回主线程补齐；evSeq 是查询代际（快速输入时丢弃过期结果），
	// UI 线程写 / 查询 goroutine 读，用 atomic 避免数据竞争。
	// stopped（退出标记）已提升为包级（见 gui_state.go）。
	var evSeq atomic.Int32
	var triggerEv func(q string, localCount int, force bool)
	ensureIcons = func() {
		if atomic.LoadInt32(&iconsReady) == 1 {
			return
		}
		// 图标数据未就绪（启动时通道 B 未完成、iconEntries==nil）：跳过解码，
		// 等 applyAppearance 拿到 iconEntries 后由 update 再次触发。否则会用空
		// iconData 解码出空图并把 iconsReady 置 1，后续真实图标永远不显示
		// （「空输入显示全部」/启动时快速输入 * 都会踩中）。
		if iconEntries == nil {
			return
		}
		if !atomic.CompareAndSwapInt32(&decoding, 0, 1) {
			return
		}
		go func() {
			imgs := decodeAll()
			atomic.StoreInt32(&decoding, 0)
			mw.Synchronize(func() {
				if mw.IsDisposed() {
					return
				}
				assignAll(imgs)
				// 模型未变：只需重绘（Image 懒建 Bitmap 并进 ImageList），不必重建模型。
				// 必须立即失效主列表，否则 ListView 会缓存旧的 IImage=-1，导致图标
				// 解码完成后仍不显示，直到用户触发滚动/搜索等刷新事件。
				invalidateResultList(tv)
				if hover != nil {
					hover.InvalidateList()
				}
				updateStatus()
			})
		}()
	}

	// 悬停提示：newHoverTip 内部有 RegisterClassEx + CreateWindowEx，挪到 SetVisible
	// 后再创建，不阻塞窗口首次绘制。这里先声明变量和文本回调闭包。
	tipTextFn := func(row int) string {
		if row < 0 || row >= len(filtered) {
			return ""
		}
		// ev 结果悬停走新格式（名称/修改时间/创建时间/启动次数/目标，见
		// buildEvTipText），不再有「位置：Everything」行——橙色标记
		// （hoverEvLine/hoverEvMark）随之停用（普通按钮本就不设置）。
		hoverEvLine = -1
		hoverEvMark = ""
		return tipTextFor(filtered[row])
	}

	// 选中项变化时，底部状态栏同步显示该项摘要。
	updateStatus = func() {
		// 固定序号：键盘/选中变化可能引发滚动（SetCurrentIndex 的
		// ENSUREVISIBLE），在此同步盖板（签名未变时零开销；同步刻意不挂在
		// 列表绘制过程里，见 fixedno.go）
		if activeCfg != nil && activeCfg.FixedNo {
			fixedNoSyncMain()
		}
		// 提示保活期内不做常规刷新：setEvForceMode 的「Everything 未运行」
		// 提示曾毫秒级被挤掉——evSearch 对未运行的 Everything 立即返回空
		// （everything.go），evFire 的 force 分支随之 updateStatus 显示
		// 「0 项」，提示根本来不及被看到。保活截止后首个 updateStatus
		// 经下方 lastStatus 重设恢复常规文本。
		if time.Now().Before(statusNoticeUntil) {
			lastStatus = ""
			return
		}
		if atomic.LoadInt32(&dataReady) == 0 {
			status.SetText("正在加载…")
			lastStatus = ""
			return
		}
		idx := tv.CurrentIndex()
		var text string
		if idx >= 0 && idx < len(filtered) {
			text = clampStatusText(matchText + " | " + statusTextFor(filtered[idx]))
		} else {
			text = clampStatusText(matchText)
		}
		// 文本没变就不重设，避免每次按键都触发 Label 布局重排
		if text != lastStatus {
			lastStatus = text
			status.SetText(text)
		}
	}

	// initResultTable 在首帧绘制后创建结果列表及列。此前仅由 tableHost 占位，
	// 窗口与搜索框无需等待两套 SysListView32 初始化即可显示。
	initResultTable := func() {
		inner := walk.NewVBoxLayout()
		inner.SetMargins(walk.Margins{})
		inner.SetSpacing(0)
		tableHost.SetLayout(inner)
		var tableErr error
		tv, tableErr = walk.NewTableView(tableHost)
		if tableErr != nil {
			fatal("初始化失败",
				"创建结果列表失败：%v\n\n这通常是因为缺少 manifest（未启用 comctl32 v6）。\n请使用 build.bat 重新编译，编译时会自动生成资源并嵌入程序。", tableErr)
		}
		// 结果列表也接窗口内热键：列表聚焦（方向键浏览）时 Alt+1 等仍可用。
		attachTvWndProc(tv)
		// 列表容器同样加 WS_CLIPCHILDREN，避免擦背景画到内部 SysListView32 下面造成闪烁。
		if tvStyle := win.GetWindowLong(tv.Handle(), win.GWL_STYLE); tvStyle != 0 {
			win.SetWindowLong(tv.Handle(), win.GWL_STYLE, int32(tvStyle|win.WS_CLIPCHILDREN))
		}
		// 列：序号（最左，数字右对齐，宽度记忆）| 图标+名称 | 提示信息。
		// 图标渲染到「名称」列：walk 的 ImageList 机制把图标画在固定列
		// （walk.IconColumn，默认 0），这里设为 1 让图标跟名称列同格，
		// 图标尺寸变化时列表仍自动跟随（ImageList 机制，无需自绘）。
		walk.IconColumn = 1
		colNo = walk.NewTableViewColumn()
		colNo.SetTitle("#")               // 序号列（列头用 #）
		colNo.SetAlignment(walk.AlignFar) // 数字右对齐（LVCFMT_RIGHT，列头生效；单元格自绘见 hover.go drawNoCell）
		colNo.SetWidth(cfg.ColNo)
		tv.Columns().Add(colNo)
		colName = walk.NewTableViewColumn()
		colName.SetTitle("名称")
		colName.SetWidth(cfg.ColName)
		tv.Columns().Add(colName)
		colRemark = walk.NewTableViewColumn()
		colRemark.SetTitle("提示信息")
		colRemark.SetWidth(cfg.ColRemark)
		tv.Columns().Add(colRemark)
		// 「提示信息宽度跟随窗口」：开启时最后一列（提示信息）吃掉窗口剩余宽度。
		// 滚动条方向设为仅纵向：StretchLastColumn 走精确物理像素分支（客户宽 −
		// 其他列 − 纵向滚动条），且 walk 会在每条消息后压掉横向滚动条样式位，
		// 恒无横向滚动条；该列的拖宽由 lvClickWndProc 的 HDN_BEGINTRACK 拦截。
		if cfg.RemarkFollow {
			tv.SetLastColumnStretched(true)
			tv.SetScrollbarOrientation(walk.Vertical)
		}
		inner.SetStretchFactor(tv, 1)
		tv.CurrentIndexChanged().Attach(updateStatus)
	}

	update = func() {
		// 列表内容版本 +1：悬停轮询据此判断「光标未动但列表已变」需重新派发
		// （空闲跳帧，见 hoverListVer）。
		hoverListVer.Add(1)
		// 后台数据未就绪：只显示「正在加载…」，不动模型（避免用错的图标尺寸建 ImageList）。
		if atomic.LoadInt32(&dataReady) == 0 {
			status.SetText("正在加载…")
			filtered = nil
			return
		}
		// 查询词保留原始大小写：keywordTier 据此区分「缩写搜索」意图
		// （含大写才解锁词边界拼接/缩写子序列，见 search.go keywordTier）。
		// Everything 查询大小写不敏感，原样传词无影响。
		q := strings.TrimSpace(cleanControlChars(le.Text()))
		// 输入内容变化才作废在途 Everything 查询：清空输入框、删字、改词
		// 等不再触发新查询的路径，旧查询结果经 seq 校验被丢弃（否则快速
		// 删空输入框后旧结果仍会显示）；图标刷新 / 热重载等非输入 update
		// 保持代际，已触发查询的结果仍然有效。lastEvQ 同步重置：同词
		// 重新输入要重新查询。
		if q != lastQ {
			evSeq.Add(1)
			lastEvQ = ""
		}
		var res []*Button
		if evForceMode {
			// 仅Everything：跳过本地 CLaunch 搜索，输入词直接交给
			// Everything（结果异步到达后整体替换 filtered，见 evFire 的 force
			// 分支）。列表完全由 evFire 结果驱动，这里提前返回，不再走统一的
			// res 构建 / filtered 替换 / 模型重建逻辑：
			//   - 新查询词：触发查询并显示「正在搜索…」（结果到达后由 evFire 回填）；
			//   - 同词 update（回车 / 防抖尾随 / 图标刷新 / 热重载等）：不重复
			//     查询、也不清空现有结果——列表保持到新结果到达（曾因统一逻辑
			//     把 filtered 换成空 res，导致回车时列表先被清空、选中行失效、
			//     无法启动，且状态卡在「正在搜索…」）；
			//   - 空输入框：与普通模式一致，清空列表保持空白。
			if q != "" {
				if q != lastEvQ {
					lastEvQ = q
					triggerEv(q, 0, true)
					matchText = "正在搜索…"
				}
			} else {
				lastEvQ = ""
				matchText = ""
				// 空输入：清空当前 ev 结果（Dispose 懒建位图，与统一逻辑同款）。
				for _, b := range filtered {
					if b.Ev && b.Bitmap != nil {
						b.Bitmap.Dispose()
						b.Bitmap = nil
					}
				}
				filtered = nil
				hoverRow = -1
				if m := tv.Model(); m != nil {
					if rm, ok := m.(*resultModel); ok && rm.RowCount() != 0 {
						setResultModel(&resultModel{buttons: nil})
						invalidateResultList(tv)
					}
				}
			}
			updateStatus()
			return
		} else if q == "*" || (q == "" && cfg.ShowAllOnEmpty) {
			// 输入单个 *，或开启「空输入框显示全部程序」时空输入：
			// 显示全部程序，按启动次数降序排列
			// （次数相同按原始槽位升序，顺序稳定可预期）。
			// 空输入下执行到此分支意味着 evForceMode 为 false
			// （仅Everything的空输入在 force 分支提前返回，不显示本地按钮）。
			for _, b := range buttons {
				if isSearchable(b) {
					res = append(res, b)
				}
			}
			sort.SliceStable(res, func(i, j int) bool {
				if res[i].Count != res[j].Count {
					return res[i].Count > res[j].Count
				}
				return res[i].Index < res[j].Index
			})
		} else if q == "?*" {
			// 输入 ?* 只显示「目标已丢失」的失效项（灰色行，检测见 deadlink.go）。
			// 与 * 一样保持 CLaunch 原始槽位顺序；死链标记在加载/热重载时刷新。
			for _, b := range buttons {
				if b.Dead && isSearchable(b) {
					res = append(res, b)
				}
			}
		} else if q == "!?*" {
			// 输入 !?* 显示所有「目标仍存在」的可用项（?* 的反向版本）。
			// 与 * / ?* 一样保持 CLaunch 原始槽位顺序。
			for _, b := range buttons {
				if !b.Dead && isSearchable(b) {
					res = append(res, b)
				}
			}
		} else if q != "" {
			kws := strings.Fields(q)
			for _, b := range buttons {
				if !isSearchable(b) {
					continue
				}
				// 逐个关键词算命中层级：主评分取最弱一级（木桶原则，任一关键词
				// 完全不命中则整条不参与结果），次级评分取层级之和（词词都强命中
				// 的排前，见 sortResults）。评分层级见 keywordTier：
				// 负数 -2~-7 是备注（提示信息）/跨字段/位置命中，是合法结果，只有
				// -100 才表示未命中——注意不能写成 t < 0，否则提示信息搜索会失效。
				best := 6
				sum := 0
				ok := true
				for _, kw := range kws {
					t := keywordTier(b, kw)
					if t == -100 {
						ok = false
						break
					}
					sum += t
					if t < best {
						best = t
					}
				}
				if ok {
					b.score = best        // 主评分 = 最弱关键词层级
					b.scoreSum = sum      // 次级评分 = 层级之和
					b.nameHit = best >= 0 // 名称层级(>=0，含名称缩写子序列)才算“命中名称”
					res = append(res, b)
				}
			}
			// 排序（完整优先级见 sortResults）：评分降序 → 评分和降序 →
			// 命中名称优先 → 运行次数（受开关控制）→ 原始槽位升序
			sortResults(res)
		}
		// 搜索框为空（刚启动 / 清空输入框 / 运行软件后清空）时：默认保持空白
		// ——回到「刚进来时那样的空白」状态；若开启「空输入框显示全部程序」，
		// 则在上面 q=="" && ShowAllOnEmpty 分支已填满全部程序（等同输入 *，
		// 图标仍懒加载：ensureIcons 后台解码，不阻塞启动）。
		// 空白阶段不解码图标，图标渲染是启动慢的主因。
		// 旧候补按钮（Ev）随本次重建被丢弃：释放其懒建的位图。候补按钮每次
		// 查询新建、只进 filtered 不进 buttons（热重载/assignAll 的遍历覆盖
		// 不到），walk.Bitmap 无 finalizer、ImageList 只复制不持有，不释放
		// 会按查询次数累积 GDI 句柄。非 Ev 按钮是 buttons 的共享指针，由
		// assignAll/热重载统一管理，这里不动。
		for _, b := range filtered {
			if b.Ev && b.Bitmap != nil {
				b.Bitmap.Dispose()
				b.Bitmap = nil
			}
		}
		if q == lastQ && q == lastEvQ {
			// 查询没变且候补已为当前词出过结果：把上一轮列表里的候补行并回结果集
			// （丢弃会让用户正选中的候补行在回车/刷新时从列表消失——列表变空白、
			// 启动目标行号失效；曾表现为「Everything 结果回车后空白、无法启动」）。
			for _, b := range filtered {
				if b.Ev {
					res = append(res, b)
				}
			}
		}
		filtered = res
		if q == lastQ {
			// 查询词没变（Everything 候补到达/图标刷新等触发的 update）：
			// 保留键盘/悬停选中的行号，不被重建重置（曾表现为方向键选中后
			// 回车仍启动第一项）；行号越界（候补行被丢弃等）则失效。
			if hoverRow >= len(filtered) {
				hoverRow = -1
			}
		} else {
			hoverRow = -1 // 列表内容变了，悬停行失效
		}
		if len(res) > 0 {
			// 有结果且图标尚未就绪：后台解码，解码完成后会再次刷新出图标。
			ensureIcons()
		}
		// Everything 候补：本地结果不足阈值时后台查询，结果到达后补齐
		// （见 triggerEv；Everything 未运行/失败静默跳过，不影响搜索）。
		// 特殊查询（* / ?* / !?*）与空查询不触发；词没变（防抖尾随、
		// 图标刷新、热重载触发的 update）不重复触发——已触发查询的结果
		// 仍然有效，避免 Everything 侧重复请求。
		// 总开关与「启用搜索候补」子开关都开启才生效。
		// 清空搜索框（如启动软件后）时重置 lastEvQ：否则重新输入相同
		// 关键词不会再次触发候补（用户反馈：启动软件后 ev 候补结果消失）。
		// 候补触发仅在普通模式进行：仅Everything下查询已由 evForceMode 分支直接触发。
		if !evForceMode && q == "" {
			lastEvQ = ""
		} else if !evForceMode && cfg.EvEnabled && cfg.EvSubEnabled && q != "*" && q != "?*" && q != "!?*" && len(res) <= cfg.EvThreshold {
			if q != lastEvQ {
				lastEvQ = q
				triggerEv(q, len(res), false)
			}
		}
		// 结果集未变（同查询 + 同按钮列表 + 候补未新增）时跳过模型重建：尾随防抖的重复
		// update 不再销毁重建 ImageList / 全表重绘 / 选中跳回第 0 行。
		// 按钮列表引用变化（热重载换新列表）或候补新增（evApplied 变化）时自动强制重建。
		// 自愈兜底：当前模型的行数与本次结果不一致时也强制重建——SetModel 偶发
		// 失败或历史遗留的不同步状态（曾表现为「搜索后列表不更新、要等挺久」），
		// 下次 update 自动检测并重建恢复。
		prevSel := tv.CurrentIndex() // SetModel 会把选中清空，先记下以决定重建后恢复还是回第 0 行
		modelChanged := q != lastQ || reflect.ValueOf(buttons).Pointer() != lastButtonsPtr || evApplied != lastEvApplied || evForceMode != lastForce || iconGeomChanged
		if !modelChanged {
			if m := tv.Model(); m != nil {
				if rm, ok := m.(*resultModel); ok && rm.RowCount() != len(res) {
					modelChanged = true
				}
			}
		}
		if modelChanged {
			setResultModel(&resultModel{buttons: res})
			if len(res) > 0 {
				if q == lastQ && prevSel >= 0 && prevSel < len(res) {
					// 查询词没变（Everything 候补到达/图标刷新等触发的重建）：
					// 保持用户选中的行，回车才启动选中的项而不是跳回第 0 行。
					_ = tv.SetCurrentIndex(prevSel)
				} else {
					_ = tv.SetCurrentIndex(0)
				}
			}
			lastQ, lastButtonsPtr = q, reflect.ValueOf(buttons).Pointer()
			lastEvApplied = evApplied
			lastForce = evForceMode
		}
		// 几何变化已随模型重建消费（SetModel 会销毁旧 ImageList，setResultModel
		// 随即按新的 walk.IconSize 在绘制之外重建，新尺寸位图完整显示）。
		iconGeomChanged = false
		// 内容增减会让纵向滚动条出现/消失：「提示信息宽度跟随窗口」开启时
		// 让位/收回其宽度，恒不产生横向滚动条（未开启时零开销）。
		remarkFollowStretch()
		// 图标刷新（懒建 Bitmap 后需重绘显示新图标）或模型变化都需要重绘；
		// walk 用 LVSICF_NOINVALIDATEALL 设空模型不会重绘客户区，旧行会残留直到下次滚动；
		// 这里直接失效两个 SysListView32 并立即重绘（不依赖 hover 实例——
		// hover 为 nil 或 lvs 为空时列表同样能刷新），清空搜索框后立即变空白。
		if modelChanged || iconsRefresh {
			iconsRefresh = false
			invalidateResultList(tv)
		}
		// 分母用可搜索程序总数（排除子菜单等不可搜索项）：输入 * 显示全部时恰好是满的。
		// 该计数在按钮列表换新时重算（recountSearchable），此处只读缓存。
		// 分子只数本地匹配；res 里并回的上一轮 EV 候补单独追加「EV N 项」
		// （见 matchCountText）——候补不在分母内，混入分子会误导。
		// 仅Everything下没有本地分母：保持 evForceMode 分支（「正在搜索…」）与
		// evFire 回填（「N 项」）的文本。
		if !evForceMode {
			matchText = matchCountText(res, totalSearchable)
		}
		updateStatus()
	}

	// 合并节流状态（见下方「Everything 候补」注释）：声明提前到 setEvForceMode
	// 之前——模式切换时要取消待发查询（Go 局部变量作用域从声明点开始，不能前向引用）。
	const evThrottleInterval = 250 * time.Millisecond
	var (
		evThrottleTimer *time.Timer
		evPendingQ      string
		evPendingCount  int
		evPendingForce  bool // 登记时的模式（强制/候补），到点按原模式派发
		evPendingGen    int  // 登记代际：过期定时器回调据此作废
		evLastFire      time.Time
	)

	// 仅Everything切换（见本文件顶部 evForceMode 说明）。
	// setEvForceMode 不做总开关校验：设置页关闭「启用 Everything 功能」时用它
	// 强制退出仅Everything；toggleEvForceMode 才校验总开关（用户选定：关闭时快捷键
	// 与右键菜单都不能进入，菜单项本身也不显示）。
	setEvForceMode = func(on bool) {
		if evForceMode == on {
			return
		}
		evForceMode = on
		// 作废在途 Everything 查询：切换瞬间旧查询结果不得显示到新模式列表
		// （进入/退出都经 update 重建模型，靠 evSeq 代际丢弃过期结果）。
		evSeq.Add(1)
		// 作废节流中的待发查询：模式已切换，pending 登记的 force/候补语义
		// 过期——取消定时器并 bump 代际，已注册的定时器回调经 gen 检查作废
		// （否则到点会以过期的 force 语义替换新模式列表）。
		if evThrottleTimer != nil {
			evThrottleTimer.Stop()
			evThrottleTimer = nil
		}
		evPendingGen++
		lastEvQ = ""
		updateWindowTitle(mw)
		// 同步 walk 右键菜单（主窗口/状态栏）的勾选状态；空白处 TrackPopupMenu
		// 每次弹出动态构建（topmostSettingsItems 读 evForceMode），无需同步。
		if ctxEvModeAction != nil {
			_ = ctxEvModeAction.SetChecked(on)
		}
		le.SetFocus()
		update() // 进入：按当前输入词立即查询；退出：恢复本地列表
		// 进入且 Everything 未运行：状态栏提示（update 之后设置，避免被覆盖），
		// 让用户知道不是搜索出错而是 Everything 没在运行。保活 3 秒：
		// 查询毫秒级返回空结果，evFire 随即 updateStatus（「0 项」），不保活
		// 提示瞬间被挤掉；到期由定时器经 updateStatus 恢复常规文本。
		if on && !evRunning() {
			lastStatus = ""
			statusNoticeUntil = time.Now().Add(3 * time.Second)
			status.SetText("Everything 未运行，无法搜索")
			time.AfterFunc(3*time.Second, func() {
				if mw.IsDisposed() {
					return
				}
				mw.Synchronize(updateStatus)
			})
		}
	}
	toggleEvForceMode = func() {
		if !cfg.EvEnabled || !cfg.EvForceModeEnabled {
			return // 总开关或「仅Everything」开关关闭：快捷键/菜单不可进入（用户选定）
		}
		setEvForceMode(!evForceMode)
	}

	// ---- Everything 候补（见 everything.go）----
	// 触发：本地结果 <= 阈值（update 里判断）；查询在后台 goroutine 执行
	// （Everything 未运行 / 超时 / 拒收一律静默返回空，不报错）。
	// 结果回主线程后：按「CLaunch 已收录」过滤（含快捷方式自身/指向两种路径、
	// 带参数按钮不算收录，见 evCollectedSet）、与当前列表按路径去重、
	// 补齐到阈值（min(ev上限, 阈值-本地条数)），追加到 filtered 并重建模型。
	// 快速输入时靠 evSeq 代际丢弃过期结果（每次触发 +1，只接受最新代际）。
	// 合并节流：快速输入时每个按键都触发一次 IPC 查询（在途查询不可取消、
	// 各跑至多 1.5s）形成浪费；距上次实际派发不足 evThrottleInterval 时只
	// 登记最新查询并重启定时器，到点派发最新一条——输入停顿后最终查询必然
	// 发出（最多延迟 250ms），慢速/单次输入行为与原先完全一致。
	// 节流状态只在 UI 线程读写：triggerEv 与定时器回调（经 Synchronize 回
	// 主线程）都在主线程执行，无需加锁（声明见 setEvForceMode 上方）。
	// evFire 实际派发一条查询（后台 goroutine 执行，见 triggerEv 注释）。
	// force=true 为仅Everything：不做阈值补齐、不按 CLaunch 已收录去重，
	// 结果整体替换列表（只显示 ev 结果）；force=false 为候补模式（补齐到阈值）。
	evFire := func(q string, localCount int, force bool) {
		seq := int(evSeq.Add(1))
		maxN := cfg.EvMax
		if force {
			// 仅Everything：独立结果上限（默认 50，见 config 的 EvForceMax），不做阈值补齐。
			maxN = cfg.EvForceMax
		}
		threshold := cfg.EvThreshold
		if maxN < 1 {
			maxN = 1
		}
		if threshold < 0 {
			threshold = 0
		}
		if threshold > maxEvThreshold {
			threshold = maxEvThreshold
		}
		// 快照：cfg 与 buttons 之后可能被设置对话框 / 热重载修改（主线程写），
		// 查询 goroutine 只读快照，避免数据竞争。
		snap := buttons
		// 屏蔽路径快照（见 evPathBlocked）：设置页修改后下次触发才生效。
		blocks := cfg.EvBlockPaths
		// 扩展名限定快照（见 evSearch）：空 = 不限定搜全部。
		// 仅Everything用独立扩展名（EvForceExts），不复用候补的 EvExts。
		exts := cfg.EvExts
		if force {
			exts = cfg.EvForceExts
		}
		// 当前列表快照：结果到达后与「当前已显示的按钮」按同一套收录规则去重
		// （带参数按钮不挡 ev 裸结果，见 evCollectedSet）。
		snapFiltered := append([]*Button(nil), filtered...)
		iconSize, iconH := iconNative, iconCellH
		if iconSize == 0 {
			iconSize = cfg.IconSize
		}
		if iconH < iconSize {
			iconH = iconSize
		}
		go func() {
			// 发送前检查：期间已有更新的查询触发（用户又输入了），本查询
			// 直接放弃，不给 Everything 添排队负担（Everything 处理串行，
			// 堆积的请求会让最新查询的结果变慢）。
			if int32(seq) != evSeq.Load() {
				return
			}
			results := evSearch(q, maxN, exts)
			if len(results) == 0 && !force {
				// 候补模式：无结果直接返回（不动现状）。仅Everything必须走到末尾的
				// Synchronize 回调，把列表重建为空并更新状态（清掉「正在搜索…」）。
				return
			}
			// 不做客户端关键词二次过滤：Everything 的同义词 / 拼音插件等语义
			// 扩展结果，文件名不含关键词原文，按「文件名包含全部关键词」过滤
			// 会误杀（如「安装」匹配 install.exe、youku 匹配 优酷.lnk）。
			// 无关结果/伪造包的防线由磁盘存在性校验与屏蔽路径承担。
			// kws/plainKws 仅供下方 Synchronize 内的「exe 优先补全」判定复用。
			kws := strings.Fields(q)
			plainKws := evPlainKeywords(kws)
			// 结果存在性校验（安全）：Everything 索引可能过期（文件已删），
			// 伪造结果包更不会通过——只有磁盘上真实存在的文件才进入候补列表。
			// 放在 lnk 解析之前：已删除的 lnk 不再做 COM 解析，省掉无用开销。
			{
				kept := results[:0]
				for _, r := range results {
					if _, err := os.Stat(r.Path); err == nil {
						kept = append(kept, r)
					}
				}
				results = kept
			}
			if len(results) == 0 && !force {
				return
			}
			// 快捷方式结果的指向路径解析（去重判定用）：ev 搜到的是 lnk 时，
			// 若它指向的目标恰为 CLaunch 已收录的按钮，同样要去重。带参数的
			// lnk 是独立条目（与按钮侧「带参数不算收录」的规则对称），不解析。
			for i := range results {
				if strings.HasSuffix(strings.ToLower(results[i].Path), ".lnk") {
					if t, args := evResolveLnk(results[i].Path); t != "" && args == "" {
						results[i].Target = t
					}
				}
			}
			// lnk 目标解析是 COM 调用，在后台做，不卡 UI。
			var collected, seen map[string]bool
			if !force {
				// CL 已收录去重仅在候补模式生效；仅Everything关闭（用户选定）——
				// 列表只显示 ev 结果，不按 CLaunch 已收录/当前列表过滤路径。
				collected = evCollectedSet(snap) // 全部按钮：按列表指针缓存，避免重复解析
				// 当前列表已显示的按钮按同一套收录规则参与去重（带参数的按钮
				// 不构成收录，不挡 ev 结果——见 evCollectedSet 的注释）。
				// 列表每次都新建快照切片，不走缓存（行数少，开销可忽略）。
				seen = buildEvCollectedSet(snapFiltered)
			}
			mw.Synchronize(func() {
				if mw.IsDisposed() || atomic.LoadInt32(&stopped) != 0 || int32(seq) != evSeq.Load() {
					return
				}
				need := maxN
				if !force {
					// 候补：补齐到阈值（用户选定）min(ev上限, 阈值-本地条数)。
					need = threshold - localCount
					if need > maxN {
						need = maxN
					}
					if need < 0 {
						need = 0
					}
				}
				// ev 结果内部去重:lnk 指向的目标同在 ev 结果中时,丢弃 lnk,
				// 显示 exe 本身(用户选定:exe 优先)。带参数的 lnk 是独立
				// 条目(Target 不解析),不受影响。
				allPaths := make(map[string]bool, len(results))
				for _, r := range results {
					if p := evNormPath(r.Path); p != "" {
						allPaths[p] = true
					}
				}
				// 已保留结果的指向目标集合:多条 lnk 指向同一目标(自身路径
				// 不同)时只保留第一条,其余丢弃——否则「两个名称相同、指向
				// 相同、都无参数的快捷方式」会重复显示。
				// 本次查询内同路径只显示一条（两种模式一致；Everything 一般不会
				// 返回重复路径，防御性兜底）。
				pathSeen := make(map[string]bool, len(results))
				seenTargets := make(map[string]bool, len(results))
				var newOnes []*Button
				for _, r := range results {
					if len(newOnes) >= need {
						break
					}
					// 屏蔽路径（包含匹配，见 evPathBlocked）：结果自身路径与
					// lnk 指向路径任一命中即不显示（两种模式都生效）。
					if evPathBlocked(r.Path, blocks) {
						continue
					}
					if r.Target != "" && evPathBlocked(r.Target, blocks) {
						continue
					}
					norm := evNormPath(r.Path)
					if norm == "" {
						continue
					}
					// CL 已收录 / 与当前列表重复的去重仅在候补模式生效
					// （用户选定：仅Everything关闭）。
					if !force && (collected[norm] || seen[norm]) {
						continue
					}
					if pathSeen[norm] {
						continue
					}
					pathSeen[norm] = true
					// 快捷方式结果的指向路径同样参与去重：ev 内部去重依旧生效
					// （用户选定）——目标同在结果中时 exe 优先（allPaths）；多条
					// lnk 指向同一目标时只保留第一条（seenTargets）。候补模式
					// 额外按 CL 收录/当前列表过滤指向路径（见 evCollectedSet）。
					if r.Target != "" {
						tn := evNormPath(r.Target)
						if allPaths[tn] || seenTargets[tn] {
							continue
						}
						if !force && (collected[tn] || seen[tn]) {
							continue
						}
						seenTargets[tn] = true
					}
					// exe 优先补全（用户反馈：去重后留下的竟是快捷方式）：
					// Everything 按修改时间倒序只返回前 maxN 条，lnk 通常比
					// exe 新，exe 易被截断而缺席结果集——上方 allPaths 判定
					// 便命不中，lnk 漏网显示。这里补上：无参数 lnk 的目标文件名
					// 同样匹配全部关键词（纯文本场景）且磁盘上真实存在时，直接
					// 以目标（exe 本身）替代 lnk 显示，与「目标在结果中时丢 lnk
					// 留 exe」同一语义：exe 优先。
					dispPath := r.Path
					dispMod, dispCre := r.ModTime, r.CreatedTime
					dispSize := r.Size
					evTarget := r.Target
					if r.Target != "" && plainKws && evNameMatches(filepath.Base(r.Target), kws) {
						if fi, err := os.Stat(r.Target); err == nil {
							dispPath = r.Target
							// 修改/创建时间都用 exe 的真实值：Windows 下 Stat 的
							// Sys() 自带 Win32FileAttributeData（GetFileAttributesEx
							// 一次调用全拿到，无额外开销），创建时间不再显示「未知」。
							dispMod = fi.ModTime()
							// 大小同样用 exe 的真实字节数（lnk 自身大小无意义）。
							if sz := fi.Size(); sz >= 0 {
								dispSize = uint64(sz)
							}
							if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
								// Filetime.Time() 在新版 Go 已移除，按 evFiletimeToTime
								// 同款换算（time.Unix 返回本地时区，与 Everything 结果一致）。
								nsec := d.CreationTime.Nanoseconds()
								dispCre = time.Unix(nsec/1e9, nsec%1e9)
							} else {
								dispCre = time.Time{}
							}
							evTarget = "" // 自身已是 exe，悬停「目标」行回退显示自身路径（evTipTarget）
						}
					}
					b := &Button{
						Ev:            true,
						Name:          filepath.Base(dispPath),
						Tip:           dispPath, // 描述列显示完整路径
						File:          dispPath,
						ResolvedFile:  dispPath,
						Position:      "Everything", // 状态栏来源标注（悬停已走新格式）
						EvTarget:      evTarget,
						EvModTime:     dispMod,
						EvCreatedTime: dispCre,
						EvSize:        dispSize,
					}
					newOnes = append(newOnes, b)
					if !force {
						filtered = append(filtered, b)
					}
				}
				// 候补模式无新结果：保持现状返回。仅Everything必须走到末尾——
				// 即便 0 结果也要重建空模型、清掉上一轮结果（列表随查询变化）。
				if len(newOnes) == 0 && !force {
					return
				}
				if force {
					// 整体替换：仅Everything列表只显示本次 ev 结果。先释放上一轮 ev
					// 行的懒建位图（walk.Bitmap 无 finalizer，见 update 注释）。
					for _, b := range filtered {
						if b.Ev && b.Bitmap != nil {
							b.Bitmap.Dispose()
							b.Bitmap = nil
						}
					}
					filtered = newOnes
					hoverRow = -1
				}
				evApplied++
				hoverListVer.Add(1)          // 列表内容变了：悬停轮询需重新派发（见 hoverListVer）
				prevSel := tv.CurrentIndex() // SetModel 会清空选中，先记下
				setResultModel(&resultModel{buttons: filtered})
				if force && len(filtered) > 0 {
					_ = tv.SetCurrentIndex(0)
				} else if prevSel >= 0 && prevSel < len(filtered) {
					// 候补结果只追加到列表末尾，原选中行号仍然有效：
					// 恢复选中，避免用户方向键选中的行被到达的候补结果重置
					// （曾表现为选中候补行后回车启动不了）。
					_ = tv.SetCurrentIndex(prevSel)
				} else if len(filtered) > 0 {
					// 原本没有选中（候补到达前列表为空/未选中行）：默认选中
					// 第一行，回车才能启动（曾表现为候补结果回车无反应）。
					_ = tv.SetCurrentIndex(0)
				}
				if force {
					// 无本地分母：直接显示结果条数（0 条也在此更新，清掉「正在搜索…」）。
					matchText = fmt.Sprintf("%d 项", len(filtered))
				} else {
					// 分子只数本地匹配，EV 候补单独追加（见 matchCountText）。
					matchText = matchCountText(filtered, totalSearchable)
				}
				updateStatus()
				if hover != nil {
					hover.InvalidateList()
				}
				// 图标后台提取（尺寸跟随当前图标设置）：全部提取完一次性回主线程
				// 赋值 + 一次整表重绘。逐条 Synchronize 会在打字过程中频繁
				// InvalidateList 全表重绘，造成展示卡顿（曾逐条实现）。
				sz, ch := iconSize, iconH
				go func() {
					imgs := make([]*image.RGBA, len(newOnes))
					for i, b := range newOnes {
						imgs[i] = evExtractIcon(b.ResolvedFile, sz, ch)
					}
					mw.Synchronize(func() {
						if mw.IsDisposed() || atomic.LoadInt32(&stopped) != 0 {
							return
						}
						any := false
						for i, b := range newOnes {
							if imgs[i] != nil {
								b.IconImg = imgs[i]
								b.Bitmap = nil // 强制懒建（resultModel.Image）
								any = true
							}
						}
						if any && hover != nil {
							hover.InvalidateList()
						}
					})
				}()
			})
		}()
	}
	// triggerEv 入口：合并节流 + 派发。force 为仅Everything标记
	// （true=仅Everything / false=候补），随查询登记一并保存，到点按原模式派发。
	triggerEv = func(q string, localCount int, force bool) {
		if !evLastFire.Add(evThrottleInterval).After(time.Now()) {
			// 距上次派发已超过间隔：立即派发。
			evLastFire = time.Now()
			evFire(q, localCount, force)
			return
		}
		// 节流窗口内：登记最新查询，重启定时器到点派发。
		evPendingQ = q
		evPendingCount = localCount
		evPendingForce = force
		evPendingGen++
		gen := evPendingGen
		if evThrottleTimer != nil {
			evThrottleTimer.Stop()
		}
		evThrottleTimer = time.AfterFunc(evThrottleInterval, func() {
			if mw.IsDisposed() {
				return
			}
			mw.Synchronize(func() {
				if mw.IsDisposed() || atomic.LoadInt32(&stopped) != 0 {
					return
				}
				if gen != evPendingGen { // 期间又有新登记，本回调作废
					return
				}
				evLastFire = time.Now()
				evFire(evPendingQ, evPendingCount, evPendingForce)
			})
		})
	}

	// hideHoverForLaunch / tryDeadFix / launchRowFiles / launchRow 已拆分到
	// gui_launch.go（经 uiDeps 取 filtered / update 等动态依赖）。

	// Tab / Shift+Tab：在搜索结果中向下/向上切换选中行（与上下键同语义，
	// 由 leWndProc 拦截 WM_KEYDOWN 调用，避免焦点被 Tab 导航移走）。
	tabNavFunc = func(shift bool) {
		// 与 ↓/↑ 同语义：进入列表导航即结束历史浏览会话并折叠输入框光标。
		histIdx = -1
		if len(filtered) == 0 {
			return
		}
		i := tv.CurrentIndex()
		if i < 0 {
			i = 0
		}
		if shift {
			if i > 0 {
				_ = tv.SetCurrentIndex(i - 1)
				hoverRow = i - 1
				editCaretHide()
			} else {
				// 顶部再上：跳回输入框（同 ↑ 顶部行为），恢复光标。
				hoverRow = -1
				editCaretShow()
			}
		} else if i < len(filtered)-1 {
			_ = tv.SetCurrentIndex(i + 1)
			hoverRow = i + 1
			editCaretHide()
		}
	}

	// flashRow / launchRowHotkey 已拆分到 gui_launch.go（热键启动链路，
	// flashGen/flashTimer 闪烁状态亦随迁为包级）。

	// 窗口内热键分发：id 1-10 打开序号 id 的项（「固定序号」开启时为可视区第
	// id 行，见分支内注释）；11 打开选中项父文件夹；12 管理员运行选中项；
	// 13/14 复制选中项的名称 / 描述。由各窗口过程（keyMsgHotkey）在按键消息时调用，
	// 均在主线程，可直接操作 UI。
	// 每次按键从 cfg 实时匹配，设置对话框保存后立即生效。
	hotkeyMatch = func(vk uint16) int { return matchHotkeyID(cfg, vk, asyncMods()) }
	hotkeyDispatch = func(id int) {
		switch {
		case id >= hotkeyIDNumBase && id < hotkeyIDNumBase+10:
			n := id - hotkeyIDNumBase + 1 // 序号 1-10
			// 「固定序号」开启时快捷键跟随盖板显示的数字：Alt+N 启动可视区
			// 第 N 行（顶行 = LVM_GETTOPINDEX，与盖板第 N 槽位同基准）。N 超出
			// 可视槽位数（fixedNoVisibleSlots，与盖板数字个数一致）说明屏幕上
			// 没有这个数字，不响应。顶行取 ListViews()[0]（与 launchRowHotkey
			// 的 lvHwnd 同源；两 LV 垂直滚动恒同步）。hover 未就绪时保持全局
			// 序号（此时列表尚无内容）。
			row := n - 1
			if cfg.FixedNo && hover != nil {
				if lvs := hover.ListViews(); len(lvs) > 0 {
					top := int(win.SendMessage(lvs[0], win.LVM_GETTOPINDEX, 0, 0))
					if n <= fixedNoVisibleSlots(lvs[0]) {
						row = top + n - 1
					} else {
						row = -1 // 序号不在可视范围内：不响应
					}
				}
			}
			if row >= 0 && row < len(filtered) {
				uiDepsNow().launchRowHotkey(row)
			}
		case id == hotkeyIDCopyName:
			if row := uiDepsNow().copyRow(); row >= 0 && row < len(filtered) {
				_ = walk.Clipboard().SetText(filtered[row].Name)
			}
		case id == hotkeyIDCopyTip:
			if row := uiDepsNow().copyRow(); row >= 0 && row < len(filtered) {
				_ = walk.Clipboard().SetText(filtered[row].Tip)
			}
		case id == hotkeyIDParent:
			row := hoverRow
			if row < 0 || row >= len(filtered) {
				row = tv.CurrentIndex()
			}
			if row >= 0 && row < len(filtered) {
				openParentFolder(filtered[row]) // 标准 open 动词，不硬编码 explorer
			}
		case id == hotkeyIDAdmin:
			// 运行级别操作：模式 2（系统全管理员、无法降权）时快捷键不响应。
			if !runLevelEnabled() {
				break
			}
			row := hoverRow
			if row < 0 || row >= len(filtered) {
				row = tv.CurrentIndex()
			}
			if row >= 0 && row < len(filtered) {
				b := filtered[row]
				// 特殊文件夹/URL 没有运行级别概念（与右键菜单一致），快捷键不响应。
				if !hasRunLevelOps(b) {
					break
				}
				uiDepsNow().hideHoverForLaunch()
				if currentRunMode == runModeDelevate {
					_ = launchWithStdUser(b) // 程序是管理员：强制降权启动
				} else {
					_ = launchWithVerb(b, "runas") // 程序是标准用户：强制提权，且保持工作目录
				}
				if activeCfg.recordLaunchCount() {
					if cerr := incrementRunLog(runLogPath, b); cerr != nil {
						reportRunLogError(cerr)
					}
				}
			}
		case id == hotkeyIDEvMode:
			// 仅Everything切换：总开关关闭时不响应（用户选定：
			// 关闭时右键菜单项也不显示，快捷键同样无法启动）。
			toggleEvForceMode()
		}
	}

	// settingsHandler 在下方定义（依赖 rebuildPinyin 等），经 uiDeps.openSettings
	// 供拆分出去的右键菜单（gui_context.go）与主窗口/状态栏菜单复用；
	// onLinkAt / onContext / makeCtx / applyCtxMenus 已拆分到 gui_context.go。
	var settingsHandler func()

	// 搜索刷新：纯英文/数字/符号查询逐键立即刷新（即时反馈，无停顿延迟）；
	// 含中文的查询走 80ms 停顿防抖——中文拼音逐字上屏（什→什么）时不会闪现
	// 中间态结果，防抖到期时若 IME 还在组合（拼音未上屏）则顺延，等上屏后再刷新。
	// 非追加变化（清空 / 删字 / 替换）意图已变，也立即刷新。
	// time.AfterFunc 回调在后台 goroutine，刷新列表须回到主线程（mw.Synchronize）；
	// 窗口销毁后不再调度（IsDisposed 防护，与悬停轮询同一套安全模式）。
	// debounce / lastQ（复用上方 update 的 lastQ，见 556 行）只在主线程读写，
	// TextChanged / KeyDown / Synchronize 回调，无数据竞争。
	var debounce *time.Timer
	le.TextChanged().Attach(func() {
		// 文本任何变化（输入 / 清空 / 历史回填）= 回到了输入框：恢复被列表
		// 导航折叠的光标（未折叠时零开销）。
		editCaretShow()
		if debounce != nil {
			debounce.Stop()
		}
		// 清掉原生 EDIT 残留的不可见控制字符（如 Ctrl+Backspace 的 \x08）：
		// 不清理的话查询串非空却永远匹配不到按钮，搜索静默变空（按退格删掉
		// 该字符才恢复）。SetText 会再次触发本回调，下一轮按干净文本处理。
		txt := le.Text()
		if cleaned := cleanControlChars(txt); cleaned != txt {
			// SetText 会把光标重置到开头：先记光标位置（EM_GETSEL，UTF-16
			// 单元），清理后按「光标前被删字符数」换算新位置再还原。
			var cs, ce int32
			win.SendMessage(le.Handle(), win.EM_GETSEL, uintptr(unsafe.Pointer(&cs)), uintptr(unsafe.Pointer(&ce)))
			le.SetText(cleaned)
			newCaret := utf16Len(cleanControlChars(txt[:utf16CaretToByte(txt, int(ce))]))
			win.SendMessage(le.Handle(), win.EM_SETSEL, uintptr(newCaret), uintptr(newCaret))
			return
		}
		q := strings.ToLower(strings.TrimSpace(le.Text()))
		if !hasCJK(q) || !strings.HasPrefix(q, lastQ) {
			// 纯英文/数字（逐键即时），或非追加变化（清空 / 删字 / 替换 / 纠错）：立即刷新
			update()
			return
		}
		// 中文追加输入：等停顿。防抖到期时若 IME 还在组合（中文拼音未上屏）则顺延。
		var fire func()
		fire = func() {
			if mw.IsDisposed() {
				return
			}
			mw.Synchronize(func() {
				if imeComposing(le.Handle()) {
					debounce = time.AfterFunc(80*time.Millisecond, fire)
					return
				}
				update()
			})
		}
		debounce = time.AfterFunc(80*time.Millisecond, fire)
	})
	le.KeyDown().Attach(func(key walk.Key) {
		switch key {
		case vkReturn:
			// 防抖未触发时回车：先取消延迟、立即用最新输入刷新，再启动选中行，
			// 避免防抖间隙启动到旧结果。
			if debounce != nil {
				debounce.Stop()
			}
			// 先锁定要启动的行再刷新：update() 可能因 Everything 候补结果到达
			// （evApplied 变化）重建模型并把选中重置到第 0 行——若先刷新再取行，
			// 回车就会启动重建后的第 0 行（曾表现为「方向键选其他行后回车仍
			// 启动第一项、Everything 结果无法用回车启动」）。
			row := hoverRow
			if row < 0 || row >= len(filtered) {
				row = tv.CurrentIndex()
			}
			update()
			uiDepsNow().launchRow(row)
		}
	})
	// ↑/↓ 导航改由 leWndProc 拦截 WM_KEYDOWN 调用（连发逐条到达）：walk 的
	// KeyDown 事件不发布按住连发的重复按键（见 lineedit.go），长按快速移动
	// 必须走子类化拦截。进入列表导航（↓/↑移动/Tab）即结束历史浏览会话并
	// 折叠输入框光标；跳回输入框（顶部↑）时恢复。
	arrowNavFunc = func(up, repeat bool) {
		if !up {
			// ↓ 列表下移。锚点优先用 hoverRow（鼠标悬停/键盘选中行，键盘从
			// 悬停处接着走），无则用 currentIndex（初始为第 0 行）。
			histIdx = -1
			row := hoverRow
			if row < 0 {
				row = tv.CurrentIndex()
			}
			if row < 0 {
				row = 0
			}
			if row < len(filtered)-1 {
				_ = tv.SetCurrentIndex(row + 1)
				hoverRow = row + 1
			}
			if len(filtered) > 0 {
				editCaretHide()
			}
			return
		}
		// ① 历史浏览会话中（上次 ↑ 填入的历史词未被手动改动）：继续向更早
		//    一条翻页，到最早一条停住。曾表现为永远只加载 SearchHistory[0]、
		//    连按 ↑ 翻不到上上次搜索词。连发不响应：每条历史回填都会触发
		//    一次搜索刷新，长按会把整段历史高速刷过。
		if histIdx >= 0 && activeCfg != nil && activeCfg.SearchHistoryEnabled &&
			histIdx < len(activeCfg.SearchHistory) &&
			le.Text() == activeCfg.SearchHistory[histIdx] {
			if !repeat && histIdx+1 < len(activeCfg.SearchHistory) {
				histIdx++
				le.SetText(activeCfg.SearchHistory[histIdx])
				update()
			}
			return
		}
		// ② 焦点已在列表（↓/Tab 导航进入，或鼠标悬停高亮着某行——鼠标离开
		//    后假高亮按设计保留，见 hover.go）：↑ 在列表内上移；已在顶部则
		//    跳回输入框（清除选中态、恢复光标），下一次 ↑（空框时）才会加载
		//    历史词。曾表现为空框 + 显示全部程序时在列表里按 ↑ 突然跳出
		//    历史词、列表选中态被重建摧毁。
		if hoverRow >= 0 {
			if i := hoverRow; i > 0 {
				_ = tv.SetCurrentIndex(i - 1)
				hoverRow = i - 1
				editCaretHide()
			} else {
				hoverRow = -1
				histIdx = -1
				editCaretShow()
			}
			return
		}
		// ③ 空输入框 + 历史开启（且未在列表中）：开启历史浏览，加载最近一条；
		//    之后单按 ↑ 走分支①逐条前翻。
		if le.Text() == "" && activeCfg != nil && activeCfg.SearchHistoryEnabled &&
			len(activeCfg.SearchHistory) > 0 {
			histIdx = 0
			le.SetText(activeCfg.SearchHistory[0])
			update()
			return
		}
		// ④ 兜底：列表上移（与原有行为一致）。
		if i := tv.CurrentIndex(); i > 0 {
			_ = tv.SetCurrentIndex(i - 1)
			hoverRow = i - 1
			editCaretHide()
		}
	}
	// 历史下拉：▾ 按钮打开/关闭历史弹窗（开关关闭时按钮不存在）；
	// 选择条目 = 填入搜索框并立即搜索（见 history.go 的 historyPopSelect）。
	if btnHistory != nil {
		btnHistory.Clicked().Attach(func() {
			if historyPopWin != nil {
				historyPopClose()
				return
			}
			historyPopOpen(mw.Handle(), le.Handle(), tv.DPI())
		})
	}
	historyPopSelect = func(q string) {
		le.SetText(q)
		update() // 按历史词立即搜索（与手动输入同效果）
		le.SetFocus()
	}
	// ESC 统一处理：搜索框 / 结果列表 / 主窗口聚焦时都走这里（见 leWndProc /
	// tvWndProc / mwWndProc 的 WM_KEYDOWN 拦截）。输入框有内容先清空；无内容时
	// 按设置执行（0=无 1=最小化窗口 2=关闭窗口，默认无）。返回 true 表示已消费，
	// 调用方吞掉按键消息避免系统默认提示音；「无」时返回 false 保持原行为。
	escKeyFunc = func() bool {
		if le.Text() != "" {
			le.SetText("")
			update()
			return true
		}
		switch cfg.EscAction {
		case escMinimize:
			win.ShowWindow(mw.Handle(), win.SW_MINIMIZE)
			return true
		case escClose:
			mw.Close()
			return true
		}
		return false
	}
	// 注：双击不再启动（避免与单击重复触发）；双击等价于两次单击。

	// uiFontName 解析界面字体名（cfg 未配置时用默认字体）。
	uiFontName := func() string {
		if cfg.FontName == "" {
			return "Microsoft YaHei UI"
		}
		return cfg.FontName
	}
	// refreshHoverFont 按 cfg 与 tv 所在屏 DPI 重建悬停气泡字体：气泡是独立
	// WS_POPUP 窗口，字体不随主窗口自动重挂，跨屏 DPI 变化后需显式重调
	// （wndproc.go 的 WM_DPICHANGED → dpiChangedFunc）。
	refreshHoverFont := func() {
		setHoverFont(makeHFONT(uiFontName(), cfg.HoverFontSize, tv.DPI()))
	}

	// applyAppearance：应用字体 + 按用户选的原生尺寸重设图标几何参数，刷新列表。
	// 启动阶段图标数据未就绪（iconEntries==nil）时，仅设字体跳过图标；图标数据到位后再
	// 完整调用一次，届时列表自动刷新带上图标。设置对话框里改了尺寸/字体后也会调用。
	applyAppearance := func() {
		// Everything 条目颜色（设置页可改）：刷到全局绘制色，列表/悬停/死链窗
		// 三处共用（见 hover.go 的 applyEvTextColor）。与主题无关，启动即生效。
		applyEvTextColor(cfg.EvTextColor)
		fontName := uiFontName()
		if f, err := walk.NewFont(fontName, cfg.FontSize, 0); err == nil {
			// 状态栏字号独立设置（设置页「状态栏字号」），默认 8pt 比主界面小、不抢眼。
			// 先单独设置状态栏：它的字体对象非空后，主窗口的字号级联会跳过它，
			// 避免先按主字号刷新一遍再按状态栏字号刷新。搜索框与列表不再单独
			// SetFont——mw.SetFont 已级联到全部后代，重复设置只会重发 WM_SETFONT
			// 并触发额外的列表重排。
			if sf, serr := walk.NewFont(fontName, cfg.StatusFontSize, 0); serr == nil {
				status.SetFont(sf)
			} else {
				status.SetFont(f)
			}
			mw.SetFont(f)
		}
		refreshHoverFont()

		// 图标数据未就绪：仅设字体后刷新列表（此时列表无图标，用户已可搜索）
		if iconEntries == nil {
			update()
			return
		}

		dpi := tv.DPI()
		// 图标绘制尺寸 = CLaunch 对应套别的 cell（显示大小 × dpi/96），
		// 而不是 bin 缓存尺寸——缓存只有 28 也要拉伸到 35 显示，这是 CLaunch 的行为。
		menu := cfg.IconSource == iconSourceMenu
		nativeSize := metrics.Cell(menu)
		padY := int(win.MulDiv(int32(cfg.RowPadding), int32(dpi), 96))
		cellH := nativeSize + 2*padY

		// 几何参数（尺寸或行距）变了：标记强制重建模型，销毁旧尺寸的
		// ImageList（否则新尺寸位图进旧 ImageList 被裁剪，图标显示不全）。
		if iconNative != nativeSize || iconCellH != cellH {
			iconGeomChanged = true
		}
		iconNative = nativeSize
		iconCellH = cellH
		iconLayers = SelectLayers(iconEntries, allButtons, menu)
		iconDPI = metrics.DPI

		walk.IconSize = nativeSize
		walk.IconSizeH = cellH
		update()
	}

	// dpiChangedFunc：主窗口跨屏 DPI 变化（WM_DPICHANGED，见 wndproc.go）后的
	// 应用层补充刷新。walk 已按新 DPI 重挂字体、重排布局、套用系统建议矩形、
	// 重建 ImageList；这里补齐不随 walk 自动更新的部分：图标几何（padY/cellH
	// 按所在屏 DPI 折算）、标题栏图标尺寸、固定序号盖板。瞬时弹窗（历史/死链）
	// 按打开瞬间的 DPI 构建规模，跨屏后直接关闭，下次打开按新 DPI 重建。
	dpiChangedFunc = func() {
		historyPopClose()
		evDeadPickClose()
		applyAppearance()
		// 图标数据已就绪：按新几何重新解码渲染全部图标（与设置页「确定」同款
		// 同步路径；buildIconImages 内部多核并行，万级图标为一次性数百毫秒停顿）。
		if iconEntries != nil {
			assignAll(decodeAll())
			update()
		}
		applyWindowIcon(mw, cfg.DarkMode)
		fixedNoSyncMain()
	}

	// 「重建拼音表」：重新编译 pinyin.txt -> pinyin.bin，重载映射并重建全部搜索键。
	// 修改 pinyin.txt 后点一次即可生效，无需重启程序。
	rebuildPinyin := func() bool {
		if atomic.LoadInt32(&dataReady) == 0 {
			walk.MsgBox(mw, "重建拼音表", "数据仍在加载，请稍后再试。", walk.MsgBoxIconWarning)
			return false
		}
		n, err := rebuildPinyinKeys(buttons)
		if err != nil {
			walk.MsgBox(mw, "重建拼音表", fmt.Sprintf("重建失败：\n%v\n\n请把 pinyin.txt 放在程序同目录。", err),
				walk.MsgBoxIconError)
			return false
		}
		update() // 搜索键已变，按新键重新过滤当前列表
		walk.MsgBox(mw, "重建拼音表", fmt.Sprintf("拼音表已重建，共 %d 个汉字。", n),
			walk.MsgBoxIconInformation)
		return true
	}

	// 右键菜单：状态栏 / 列表空白处 / 主窗口空白处 右键即可进入设置、切换深色。
	// 不再用菜单栏「设置...」——避免浅色下多一行与窗口风格不一致的菜单，且更顺手。
	// pollIntervalMS 为悬停轮询间隔（毫秒），自动跟随屏幕刷新率（见 hoverPollIntervalMS）。
	var pollIntervalMS int32 = 16
	settingsHandler = func() {
		if hover != nil {
			hover.SetPaused(true)
		}
		// 设置对话框为模态，期间主窗口收不到按键消息，窗口内热键自然停用；
		// 保存后 cfg 已更新，热键匹配下次按键即用新配置。
		// 固定序号切换前记下旧值：序号是绘制时按 cfg 计算的，仅改开关时
		// update 的模型去重会跳过重建、不触发重绘，需显式失效列表。
		prevFixedNo := cfg.FixedNo
		changed := openSettingsDialog(mw, cfg, iconSourceSizes(iconData, iconEntries),
			func(dark bool) { applyTheme(appWidgets{mw, le, tv, status}, dark) }, rebuildPinyin)
		if hover != nil {
			hover.SetPaused(false)
		}
		if changed {
			// 历史开关变了：同步下拉按钮显隐（关闭时不展示按钮，见 history.go）。
			if btnHistory != nil {
				btnHistory.SetVisible(cfg.SearchHistoryEnabled)
			}
			if cfg.FixedNo != prevFixedNo {
				invalidateResultList(tv)
			}
			applyAppearance()
			// 「提示信息宽度跟随窗口」开关变了：勾选时启用 walk 原生最后一列
			// 拉伸（滚动条方向设为仅纵向 → 精确物理像素分支 + 压掉横向滚动
			// 条）；取消时恢复双向滚动条方向并还原勾选前记忆的宽度（INI 的
			// ColRemark 在勾选期间不更新，见 CaptureFrom）。
			if cfg.RemarkFollow {
				tv.SetScrollbarOrientation(walk.Vertical)
				tv.SetLastColumnStretched(true)
			} else {
				tv.SetScrollbarOrientation(walk.Horizontal | walk.Vertical)
				tv.SetLastColumnStretched(false)
				colRemark.SetWidth(cfg.ColRemark)
			}
			// 尺寸/字体变了：按新尺寸重新解码全部图标（同步，设置对话框已关闭，
			// 短暂停顿可接受）；随后刷新列表。
			if atomic.LoadInt32(&iconsReady) == 1 || len(filtered) > 0 {
				assignAll(decodeAll())
				update()
			}
			// 深浅色可能也变了：重套主题（含系统级 Dark Mode 尽力开启）。
			applyTheme(appWidgets{mw, le, tv, status}, cfg.DarkMode)
			// 「启用 Everything 功能」总开关或「仅Everything」开关被关闭时强制
			// 退出仅Everything（用户选定：开关关闭时模式不可用；setEvForceMode
			// 不做开关校验，可无条件退出）。
			if !cfg.EvEnabled || !cfg.EvForceModeEnabled {
				setEvForceMode(false)
			}
			// 右键菜单内容随配置变化（仅Everything 菜单项随总开关显隐）：重建。
			uiDepsNow().applyCtxMenus()
			cfg.Save()
		}
	}
	// uiDepsNow 赋值（见上方声明）：此刻 update / toggleEvForceMode /
	// settingsHandler 均已定义，拆分文件经它取动态依赖（filtered 每次
	// 调用取最新值）。makeCtx / applyCtxMenus 已拆分到 gui_context.go。
	uiDepsNow = func() uiDeps {
		return uiDeps{
			filtered:      filtered,
			update:        update,
			toggleEvForce: toggleEvForceMode,
			openSettings:  settingsHandler,
		}
	}
	// 列表(搜索结果)的右键菜单改为「按行号动态弹出」（见 gui_context.go
	// 的 onContext / attachListClick），不再用 walk 的静态菜单，故这里不给
	// tv 设 SetContextMenu。
	uiDepsNow().applyCtxMenus()

	// 启动不检查 Everything dll/运行/版本（用户选定）：Everything 可用性校验只在
	// 设置里「启用 Everything 功能」勾选时做（见 evCheckEnable）；之后 Everything
	// 退出 / dll 缺失 / 版本不符一律静默，evSearch 返回空结果，不影响正常搜索。

	// 启动即显示窗口：update 在 dataReady=0 时只设状态「正在加载…」、不动模型，
	// 故此刻窗口不带任何列表/图标，瞬时出现。
	update()

	// 后台加载：分两条并发通道。
	//
	// 通道 A（快速·搜索就绪）：LoadCLaunch ∥ loadPinyinTable ∥ loadRunLog
	//（三份独立文件全程并行读）→ buildSearchKeys ∥ checkDeadLinks（写不同
	// 字段，互不依赖）→ 设 dataReady=1 → applyAppearance(无图标)。
	// 窗口立即可搜索，图标暂时为空。
	//
	// 通道 B（慢速·图标就绪）：LoadIconData → LoadCLaunch（合并前列表）→
	// ParseIconTable → 回填 iconEntries/iconData → applyAppearance(有图标)。
	// 图标加载完全不阻塞搜索可用性，快了多少就提前多少。
	go func() {
		type iniResult struct {
			buttons    []*Button
			allButtons []*Button
			err        error
		}
		iniCh := make(chan iniResult, 1)
		go func() {
			b, _, all, e := LoadCLaunch(p.Ini, p.ClaunchExeDir)
			iniCh <- iniResult{b, all, e}
		}()
		// 拼音表（只有 buildSearchKeys 用）与运行计数（最后合并用）和
		// CLaunch.ini 同时开读：旧顺序要等 ini 读完才并行读这两份，现在
		// 三者全程重叠，耗时从 ini+max(拼音,计数) 降为三者最大值。
		var counts map[string]int
		var runLogErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); loadPinyinTable() }()
		go func() { defer wg.Done(); counts, runLogErr = loadRunLog(p.RunLog) }()

		ir := <-iniCh
		if ir.err != nil {
			e := ir.err
			mw.Synchronize(func() {
				fatal("无法读取 CLaunch.ini",
					"读取 CLaunch.ini 失败：\n%s\n\n解析路径：\n  %s\n\n请确认 CLaunch-search.exe 放在 CLaunch.exe 同目录，\n（CLaunch.ini 也可位于 Data 的子文件夹）或用 -ini 指定 CLaunch.ini 的绝对路径。", e, p.Ini)
			})
			return
		}
		loaded := ir.buttons

		// 死链检测（目标文件/UWP 应用是否仍存在）与 buildSearchKeys 并行：
		// 两者写不同字段（Dead vs 搜索键）互不依赖，checkDeadLinks 内部还
		// 按 CPU 分片并行 stat，网络路径收益明显。
		var wgDead sync.WaitGroup
		wgDead.Add(1)
		go func() { defer wgDead.Done(); checkDeadLinks(loaded) }()

		wg.Wait() // 拼音表 + 运行计数（buildSearchKeys 依赖拼音表）
		if runLogErr != nil {
			reportRunLogError(runLogErr)
		}

		buildSearchKeys(loaded)
		wgDead.Wait() // Dead 标记就绪才放开 dataReady（?*/!?* 查询与灰显依赖）

		for _, b := range loaded {
			b.Count = counts[runLogKey(b)]
		}

		// 数据可以先行算完，回填 UI 必须等首帧与结果列表就绪。
		<-uiBackfillGate
		mw.Synchronize(func() {
			if mw.IsDisposed() {
				return
			}
			buttons = loaded
			allButtons = ir.allButtons
			recountSearchable()
			// 启动计数映射包级化：ev 结果按钮 / 死链弹窗悬停「启动次数」现查用
			// （UI 线程赋值，只读使用）。
			runLogCounts = counts
			atomic.StoreInt32(&dataReady, 1)
			// 预构建 Everything 收录集合（后台 goroutine）：候选首次触发即命中
			// 缓存，不在查询链路上做 lnk COM 解析（见 evCollectedSet）。
			go evCollectedSet(loaded)
			applyAppearance() // iconEntries 未就绪 → 仅设字体，用户已可搜索
		})
	}()

	// 通道 B：图标加载完全不阻塞搜索就绪
	go func() {
		iconBytes, err := LoadIconData(p.Icons)
		if err != nil {
			e := err
			mw.Synchronize(func() {
				fatal("无法读取 ClIcons.bin",
					"读取 ClIcons.bin 失败：\n%s\n\n解析路径：\n  %s", e, p.Icons)
			})
			return
		}
		// ParseIconTable 需要与 bin 槽位一一对应的「合并前」按钮列表
		// （含被合并掉的重复位置——合并后的列表缺槽位会整体错位），
		// 直接在这里解析，不依赖通道 A 的合并后列表。
		// 注意：LoadCLaunch 第 1 个返回值是「合并后」列表（比槽位少），
		// 必须取第 3 个返回值；曾误取第 1 个导致尾部槽位（idx≥合并数）
		// 永远解析不到图标（Excel/无人深空等不显示）。
		_, _, preButtons, _ := LoadCLaunch(p.Ini, p.ClaunchExeDir)
		entries, perr := ParseIconTable(iconBytes, preButtons)
		clMetrics := LoadMetrics(filepath.Dir(p.Icons))

		<-uiBackfillGate
		mw.Synchronize(func() {
			if mw.IsDisposed() {
				return
			}
			if perr != nil {
				e := perr
				fatal("ClIcons.bin 解析异常",
					"按 ini 顺序解析 ClIcons.bin 失败（bin 可能与 CLaunch.ini 不同步，\n"+
						"请在 CLaunch 里刷新图标缓存后重试）：\n%v", e)
			}
			iconEntries = entries
			iconData = iconBytes
			metrics = clMetrics
			applyAppearance() // 现在有 iconEntries，设图标参数 + 刷新列表
		})
	}()

	// 关闭时把窗口大小/位置/列宽写回数据目录里的配置文件。
	mw.Closing().Attach(func(canceled *bool, reason walk.CloseReason) {
		atomic.StoreInt32(&stopped, 1)
		if hover != nil {
			hover.hide()
		}
		cfg.CaptureFrom(mw, colNo.Width(), colName.Width(), colRemark.Width())
		cfg.Save()
	})

	// walk 的 NewMainWindow 不会自动显示窗口，Run() 也只跑消息循环；
	// 必须显式 SetVisible(true)，否则进程在、窗口不出现。
	// 但这里刻意【不在 Run 前显示】：startup 期间 SetFont/SetModel 触发的
	// walk 布局是异步的，Run() 进入消息循环后才 apply（searchRow 用真实字体
	// 度量重排、下移约 13px）。若在 Run 前显示窗口，用户先看到未落定布局、
	// Run 后被向下推——就是启动时列表“下沉一下”。显示动作推迟到 Run 后的
	// Synchronize 闭包（见下方 forcePaintTree 处），彼时布局已落定。
	// mw.SetVisible(true)
	cfg.ApplyMaximize(mw)
	// 记忆置顶选项开启时恢复上次的置顶状态，并统一刷新标题（置顶时显示 [置顶]）。
	if cfg.RememberTopmost && cfg.Topmost {
		win.SetWindowPos(mw.Handle(), win.HWND_TOPMOST, 0, 0, 0, 0,
			win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_NOACTIVATE)
	}
	updateWindowTitle(mw)
	// 恢复置顶后同步右键菜单「置顶」项的勾选状态（菜单在启动时已构建，
	// 而置顶恢复发生在其后）。
	if ctxTopAction != nil {
		_ = ctxTopAction.SetChecked(isWindowTopmost(mw.Handle()))
	}

	// 窗口内热键无需注册：主窗口/搜索框/列表的窗口过程在按键消息里匹配
	// （见 hotkey.go），仅窗口激活时生效，不占用其它程序的快捷键。

	// 首帧前先做不依赖结果列表的主题设置（窗口标题栏、背景、搜索框、状态栏），
	// 让窗口第一次呈现就是目标明暗外观。结果列表尚未创建，传 nil 跳过列表部分；
	// 列表创建后再完整套色一次，避免默认白色列表闪现。
	applyTheme(appWidgets{mw, le, nil, status}, cfg.DarkMode)
	// 悬停气泡创建、消息钩子安装与轮询线程启动均推迟到首帧绘制之后，
	// 不再占用搜索框首次出现前的时间。
	setupHover = func() {
		hover = newHoverTip(tv, tipTextFn)
		hoverRef = hover // mwWndProc 失焦/失活事件用它立即收起气泡
		if hover != nil {
			hover.SetHoverRow(func(row int) {
				if row < 0 || row >= len(filtered) {
					return
				}
				hoverRow = row
				// 只写有列的可见列表：对零列 frozen 列表写入会让 walk 把状态整表
				// 拷回可见列表（整表重画），进出列表时就是那一下闪烁（见 hover.go）
				for _, lv := range highlightListViews(hover.ListViews()) {
					setListHighlight(lv, row)
				}
				lastStatus = "" // 直接改文本后让 updateStatus 强制重设，避免被去重逻辑吞掉
				status.SetText(clampStatusText(matchText + " | " + statusTextFor(filtered[row])))
			})
			// 启动 / 右键菜单回调经 uiDepsNow() 惰性取依赖：不能用方法值直接传
			// （会固化 filtered 快照，列表更新后仍引用旧集）。
			attachListClick(hover.ListViews(),
				func(row int) { uiDepsNow().launchRow(row) },
				func(row, subitem int, lv win.HWND, pt win.POINT) {
					uiDepsNow().onContext(row, subitem, lv, pt)
				},
				func(lv win.HWND, row, subitem int, px, py int32) string {
					return uiDepsNow().onLinkAt(lv, row, subitem, px, py)
				},
				func(row int, files []string) {
					uiDepsNow().launchRowFiles(row, files)
				})
			attachContainerDraw(tv, func(row int) *Button {
				if row < 0 || row >= len(filtered) {
					return nil
				}
				return filtered[row]
			}, func(row int) bool {
				if row < 0 || row >= len(filtered) {
					return false
				}
				return filtered[row].Dead
			}, func(row int) bool {
				if row < 0 || row >= len(filtered) {
					return false
				}
				// Everything 候补行（见 everything.go）：名称/提示信息两列用橙色区分。
				return filtered[row].Ev
			})
		}

		// 悬停轮询：气泡跟随鼠标移动。GetForegroundWindow 是线程安全的轻量调用，
		// 直接在后台 goroutine 检查，按窗口激活状态分级调度：
		//   - 窗口不在前台：失焦瞬间投递一次（让 Poll 隐藏气泡），此后 500ms 低频检查、零投递
		//   - 前台激活：按屏幕刷新率无条件轮询（60Hz≈16ms，240Hz≈4ms），与原版行为一致
		// 不做「光标静止降频」：缓慢移动鼠标时两次位置采样可能相同，会被误判为静止，
		// 导致气泡跳帧式跟随（表现为卡顿）。
		// 气泡同行内移动只 SetWindowPos（见 moveTip），高频下开销可忽略。
		// 不子类化 ListView（会拖慢列表重绘导致高亮卡顿），
		// 不用 TrackMouseEvent（气泡遮挡会触发 LEAVE 循环）。
		if hover != nil {
			atomic.StoreInt32(&pollIntervalMS, int32(hoverPollIntervalMS()))
			mwHwnd := mw.Handle()
			go func() {
				defer func() { _ = recover() }() // 轮询循环异常不拖垮进程
				poll := func() {
					mw.Synchronize(func() {
						defer func() { _ = recover() }()
						if mw.IsDisposed() || atomic.LoadInt32(&stopped) != 0 {
							return
						}
						hover.Poll(mwHwnd)
					})
				}
				fast := time.Duration(atomic.LoadInt32(&pollIntervalMS)) * time.Millisecond
				wasForeground := true
				// 空闲跳帧：光标位置与列表内容版本（hoverListVer）都未变时跳过
				// 本轮派发——位置没变则气泡无可跟随内容、高亮无需刷新，省去每帧
				// 的 Synchronize 往返与命中测试（鼠标静止时省去 ~95% 的唤醒）。
				// 列表内容/滚动变化会 +1 版本号：内容变了即使光标不动也必须重新
				// 派发（重测行/刷新高亮），不会出现「打字或滚轮后高亮滞留」。
				var lastPt win.POINT
				var lastVer int32 = -1
				haveLast := false
				for atomic.LoadInt32(&stopped) == 0 {
					if win.GetForegroundWindow() != mwHwnd {
						// 失焦瞬间投递一次，Poll 内部会隐藏气泡；之后后台零投递
						if wasForeground {
							wasForeground = false
							poll()
						}
						time.Sleep(500 * time.Millisecond)
						continue
					}
					wasForeground = true
					var pt win.POINT
					if !win.GetCursorPos(&pt) {
						pt = lastPt
					}
					ver := hoverListVer.Load()
					if haveLast && pt == lastPt && ver == lastVer {
						time.Sleep(fast)
						continue
					}
					lastPt, lastVer, haveLast = pt, ver, true
					time.Sleep(fast)
					poll()
				}
			}()
		}
	}

	// CLaunch 配置热重载：ReadDirectoryChangesW 监控 CLaunch.ini / ClIcons.bin
	// （见 watch.go 的 watchConfigFiles）——内核在写入瞬间推送事件、无变化时
	// 零开销；500ms 安静期防抖（等 CLaunch 写完）后重载。reload 在监控
	// goroutine 调用（后台线程，读盘/解析不卡 UI），UI 更新经 Synchronize。
	// 先等启动加载完成再开始监控（buildSearchKeys 依赖拼音表，避免与初始
	// 加载竞争）。
	go func() {
		for atomic.LoadInt32(&dataReady) == 0 && atomic.LoadInt32(&stopped) == 0 {
			time.Sleep(100 * time.Millisecond)
		}
		if atomic.LoadInt32(&stopped) != 0 {
			return
		}
		watchConfigFiles(p, func(iniChanged, iconsChanged bool) {
			// 后台重读（解析/读盘不卡 UI）
			var loaded []*Button
			if iniChanged {
				b, _, err := loadSearchData(p)
				if err != nil {
					reportRunLogError(err)
					iniChanged = false
				} else {
					loaded = b
				}
			}
			var iconBytes []byte
			var entries2 []IconEntry
			if iconsChanged {
				bytes2, err := LoadIconData(p.Icons)
				if err != nil {
					iconsChanged = false
				} else {
					iconBytes = bytes2
					// 用与 bin 槽位对应的合并前按钮列表解析（合并后的列表缺槽位会错位）。
					// 只存局部变量：allButtons 是 UI 线程变量，监控 goroutine 直接
					// 赋值会构成数据竞争（真正的换新在下方 Synchronize 内做）。
					_, _, preB, _ := LoadCLaunch(p.Ini, p.ClaunchExeDir)
					entries2, _ = ParseIconTable(iconBytes, preB)
					if entries2 == nil {
						iconsChanged = false
					}
				}
			}
			if !iniChanged && !iconsChanged {
				return
			}
			mw.Synchronize(func() {
				defer func() { _ = recover() }()
				if mw.IsDisposed() {
					return
				}
				// 合并前列表只在这里解析一次，allButtons 换新与下方图标记录
				// 重新分组共用（此前的实现重复调了两次 LoadCLaunch，白白拖慢
				// UI 线程）。
				var preButtons []*Button
				if iniChanged {
					// 旧按钮对象整体换新：先释放已建的位图（walk.Bitmap 无
					// finalizer、ImageList 只复制不持有，不释放会累积 GDI 句柄）。
					for _, b := range buttons {
						if b.Bitmap != nil {
							b.Bitmap.Dispose()
						}
					}
					// 同步刷新启动计数映射（UI 线程；loadSearchData 内部加载过
					// 一份，但那是后台 goroutine 的局部值，不能直接取用）。
					// 出错不静默：与 loadSearchData 同款弹窗上报（once 保护）。
					counts, runLogErr := loadRunLog(p.RunLog)
					if runLogErr != nil {
						reportRunLogError(runLogErr)
					}
					runLogCounts = counts
					buttons = loaded
					// 合并前列表同步换新（bin 槽位分组与覆盖图参数都依赖它）
					_, _, preButtons, _ = LoadCLaunch(p.Ini, p.ClaunchExeDir)
					allButtons = preButtons
					recountSearchable()
					// 按钮列表换新：预构建收录集合（后台），候补触发即命中缓存。
					go evCollectedSet(loaded)
				}
				if iconsChanged {
					iconEntries = entries2
					iconData = iconBytes
					// ini 与 bin 同时变化：合并前按钮已换新，用上面刚解析的合并
					// 前列表重新解析记录分组（与通道 B 同理：必须用合并前列表，
					// 合并后列表缺槽位会导致尾部槽位解析不到图标）；仅 bin 变化
					// 时 entries2 已按监控 goroutine 解析的合并前列表算好，直接用。
					if iniChanged {
						iconEntries, _ = ParseIconTable(iconData, preButtons)
					}
				}
				applyAppearance() // 内部 update()：当前搜索词自动重跑
				if iconEntries != nil {
					// 按钮对象已整体换新，图标字段全空：强制重新解码并挂上
					atomic.StoreInt32(&iconsReady, 0)
					ensureIcons()
				}
				// 重载完成不做状态栏提示（用户选定）：列表内容本身已说明结果，
				// update 会经 updateStatus 恢复常规状态栏文本。
			})
		})
	}()

	// 窗口显示推迟到 Run() 之后的消息循环：walk 的布局由消息循环中的
	// RunSynchronized 应用，此时搜索行等轻量骨架已经落定。
	// 显示并同步绘制骨架后，才创建结果列表、套用列表主题和初始化悬停；
	// 这些工作都在搜索框已经呈现在屏幕上之后进行。
	mw.Synchronize(func() {
		if !mw.IsDisposed() {
			mw.SetVisible(true)
			// 先把窗口骨架（搜索框、占位区域、状态栏）同步画到屏幕，
			// 确保后续创建结果列表的耗时发生在窗口可见之后。
			forcePaintTree(mw.Handle())
			initResultTable()
			applyTheme(appWidgets{mw, le, tv, status}, cfg.DarkMode)
			// 清掉内层 ListView 的滚动条样式位：空列表不应在首次绘制时闪出
			// 横竖滚动条；此时列表已套色、尚未同步绘制最终画面。
			clearListViewScrollbars(tv)
			if setupHover != nil {
				setupHover()
			}
			forcePaintTree(mw.Handle())
			// 放开后台回填：此前的字体计算与模型刷新不会排在显示窗口之前。
			close(uiBackfillGate)
			// 首次聚焦会触发输入法（TSF/IME）初始化，同步占用约 170ms。
			// 延后 1ms 投递，给已经算完的后台回填让出消息循环；窗口与搜索框
			// 此时已完整可见。若后台尚未完成，则不等待它，按时聚焦搜索框。
			time.AfterFunc(time.Millisecond, func() {
				if mw.IsDisposed() || atomic.LoadInt32(&stopped) != 0 {
					return
				}
				mw.Synchronize(func() {
					if !mw.IsDisposed() {
						le.SetFocus()
					}
				})
			})
		}
	})

	mw.Run()
	atomic.StoreInt32(&stopped, 1)
	watchCancelAll() // 解除监控线程的阻塞（CancelIoEx），让它们随 stopped 退出
}
