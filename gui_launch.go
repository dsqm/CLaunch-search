package main

// 启动链路（自 gui.go 拆出，逻辑不变）：
//
//	hideHoverForLaunch  启动前收起悬停气泡并暂停 1.5s（防置顶气泡盖住系统报错框）
//	tryDeadFix          死链按钮启动前拦截：后台 Everything 搜索替代程序并弹窗选择
//	launchRowFiles      按行号启动（可附带拖入文件作为参数）
//	launchRow           单击启动（委托 launchRowFiles，不带拖入文件）
//	flashRow            热键启动的行闪烁反馈（结束才执行「启动后清空」）
//	launchRowHotkey     窗口内热键启动（与单击同流程，成功时闪两下执行行）
//	copyRow             复制类操作的目标行（悬停行优先，否则当前选中行）
//
// 依赖说明：控件引用（mw/le/tv/hover）与配置读取（activeCfg，与 runGUI 的
// cfg 参数恒为同一对象——main 里 activeCfg = cfg 后才调用 runGUI，此后指针
// 不再变）走包级（见 gui_state.go）；结果集与 update 等闭包经 uiDeps 传入，
// 由 gui.go 的 uiDepsNow() 在每次事件时惰性构造（保证 filtered 为最新值）。

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
)

// hideHoverForLaunch 启动前收起悬停气泡并暂停悬停约 1.5s：系统报错弹窗
// （「Windows 找不到文件」）在启动调用期间出现，此时主线程可能阻塞在
// ShellExecuteEx 里，Poll 轮询跑不了，置顶气泡会把弹窗盖住；先藏起来，
// 到期后由 Poll 的弹窗探测（前景/禁用/所有者）继续把关。成功启动无弹窗，
// 1.5s 后恢复正常悬停。
func (d uiDeps) hideHoverForLaunch() {
	if hover == nil {
		return
	}
	hover.hide()
	hover.SetPaused(true)
	time.AfterFunc(1500*time.Millisecond, func() {
		if mw.IsDisposed() {
			return
		}
		mw.Synchronize(func() {
			if mw.IsDisposed() || hover == nil {
				return
			}
			hover.SetPaused(false)
		})
	})
}

// tryDeadFix 死链自动寻找（见 evdeadpick.go）：死链按钮启动前拦截。先重新验证死链
// （文件已恢复则返回 false 走正常启动）；仍死链则后台 ev 搜索，结果回主
// 线程弹窗选择新路径启动。弹窗原位叠在被点击的行上（row/lvHwnd 定位）。
// Everything 未运行 / 没搜到（含超时、结果全被屏蔽）时回主线程弹系统模态框
// 提示（下方 showNoResult，用户选定）；其余失败路径静默。
// 返回 true 表示本次启动已被接管。
func (d uiDeps) tryDeadFix(b *Button, row int, lvHwnd win.HWND) bool {
	if !activeCfg.EvEnabled || !activeCfg.DeadFixEnabled {
		return false
	}
	if !b.Dead || b.IsURL {
		return false
	}
	// UWP/特殊程序（没有真实文件路径）：不执行 Everything 搜索，
	// 点击时直接提示（用户选定），不再走系统「找不到文件」报错。
	if b.IsSpecialFolder || b.ResolvedFile == "" {
		walk.MsgBox(mw, "无法自动寻找",
			"该程序是 UWP/特殊应用，不支持 Everything 搜索替代程序。\n请确认该应用是否仍已安装。",
			walk.MsgBoxIconInformation)
		return true
	}
	// 再次验证死链：目标已恢复则直接走正常启动（用户选定）。
	if _, err := os.Stat(b.ResolvedFile); err == nil {
		return false
	}
	pattern, fallback := evDeadSearchPattern(b.ResolvedFile)
	if pattern == "" {
		return false
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(b.ResolvedFile)), ".")
	if ext == "" {
		ext = "exe"
	}
	maxN := activeCfg.DeadFixMax
	if maxN < 1 {
		maxN = 1
	}
	if maxN > maxDeadFixMax {
		maxN = maxDeadFixMax
	}
	blocks := append([]string(nil), activeCfg.EvBlockPaths...) // 快照，查询线程只读
	origNorm := evNormPath(b.ResolvedFile)
	// ev 结果启动时继承原按钮「参数」「权限级别」（用户选定，受设置开关
	// DeadFixParam 控制）：参数 + CLaunch2 降权/管理员 runas 级别。
	param := ""
	isAdmin, isStdUser := false, false
	if activeCfg.DeadFixParam {
		param = b.Parameter
		isAdmin, isStdUser = b.IsAdmin, b.IsStandardUser
	}
	// dpi 不在此处捕获：搜索是异步的，点击时捕获的 DPI 在跨屏拖动后会过期，
	// 弹出瞬间在 Synchronize 回调里现取（见下方 evDeadPickOpen 调用）。
	mwHwnd := mw.Handle()
	leHwnd := le.Handle()
	go func() {
		// 无结果提示（用户选定，区分未运行/没搜到）：Everything 未运行
		// 时提示启动 Everything；运行了但没搜到（含超时/全部被屏蔽）提示
		// 无替代程序。提示回主线程弹系统模态框（无遮挡）。
		showNoResult := func(running bool) {
			mw.Synchronize(func() {
				if mw.IsDisposed() || atomic.LoadInt32(&stopped) != 0 {
					return
				}
				if !running {
					walk.MsgBox(mw, "Everything 未运行",
						"Everything 未在运行，无法搜索替代程序。\n请先启动 Everything 后重试。",
						walk.MsgBoxIconInformation)
					return
				}
				walk.MsgBox(mw, "未找到替代程序",
					fmt.Sprintf("未在 Everything 中搜索到「%s」的替代程序。",
						filepath.Base(b.ResolvedFile)),
					walk.MsgBoxIconInformation)
			})
		}
		if !evRunning() {
			showNoResult(false)
			return
		}
		results := evSearch(pattern, maxN, []string{ext})
		if len(results) == 0 && fallback != "" {
			// 主串（精确路径/通配版本目录）无结果：退化为仅文件名全局兜底
			// （程序目录整个被改名/搬家的场景），排序仍按修改时间倒序。
			results = evSearch(fallback, maxN, []string{ext})
		}
		if len(results) == 0 {
			showNoResult(true)
			return
		}
		// 过滤：屏蔽路径（通用，两种模式共用）+ 排除原死链路径本身
		// （Everything 索引可能残留已删文件）+ 存在性校验（只有真实
		// 存在的文件才可作替代程序，防索引残留/伪造包）。
		kept := results[:0]
		for _, r := range results {
			if evPathBlocked(r.Path, blocks) || evPathBlocked(r.Target, blocks) {
				continue
			}
			if evNormPath(r.Path) == origNorm {
				continue
			}
			if _, err := os.Stat(r.Path); err != nil {
				continue
			}
			kept = append(kept, r)
		}
		if len(kept) == 0 {
			showNoResult(true)
			return
		}
		mw.Synchronize(func() {
			if mw.IsDisposed() || atomic.LoadInt32(&stopped) != 0 {
				return
			}
			// DPI 弹出瞬间现取：搜索是异步的，点击时捕获的 DPI 在跨屏拖动后
			// 会过期（弹窗字体/行高按所在屏构建，见 evdeadpick.go）。
			evDeadPickOpen(mwHwnd, leHwnd, lvHwnd, row, tv.DPI(), param, isAdmin, isStdUser, kept)
		})
	}()
	return true
}

// launchRowFiles 直接按行号启动，可附带外部拖入的文件路径作为参数传给
// 目标程序（行为与资源管理器拖放一致）；拖到 URL/特殊文件夹上无意义，忽略。
// 启动失败时系统会弹「Windows 找不到文件」原生报错框（见 launch.go
// shellLaunch，hwnd 传主窗口保证置顶时可见），这里保留当前查询不清空，
// 方便重试。
func (d uiDeps) launchRowFiles(row int, files []string) {
	if row < 0 || row >= len(d.filtered) {
		return
	}
	d.hideHoverForLaunch()
	b := d.filtered[row]
	// 死链自动寻找：弹窗原位叠在被点击的行上（见 evdeadpick.go）。
	var lvHwnd win.HWND
	if hover != nil {
		if lvs := hover.ListViews(); len(lvs) > 0 {
			lvHwnd = lvs[0]
		}
	}
	if d.tryDeadFix(b, row, lvHwnd) {
		return // 死链自动寻找：已接管（搜索中或弹窗），不继续原启动
	}
	var err error
	if len(files) > 0 {
		if b.IsURL || b.IsSpecialFolder {
			return
		}
		err = launchWithExtra(b, "", files)
	} else {
		err = launch(b)
	}
	if activeCfg.recordLaunchCount() {
		if cerr := incrementRunLog(runLogPath, b); cerr != nil {
			reportRunLogError(cerr)
		}
	}
	if err != nil {
		// 启动失败：系统已弹原生报错框（见 shellLaunch），保留当前查询方便重试。
		le.SetFocus()
		return
	}
	// 启动成功：记录当前搜索词进历史（开关关闭/特殊查询由 addSearchHistory 内部过滤）。
	// 在清空输入框之前取词（ClearAfterLaunch 开启时随后才清空）。
	addSearchHistory(activeCfg, le.Text())
	if activeCfg.ClearAfterLaunch {
		le.SetText("")
	}
	// 启动后重置候补触发记忆：保留搜索词（未清空）时，下次 update 重新
	// 触发候补并重建模型——否则候补结果只存在于旧模型、filtered 已换回
	// 纯本地结果，列表与实际不一致（用户反馈：启动软件后候补结果消失）。
	lastEvQ = ""
	d.update()
	le.SetFocus()
}

// launchRow 单击启动：委托 launchRowFiles（不带拖入文件）。
func (d uiDeps) launchRow(row int) {
	d.launchRowFiles(row, nil)
}

// chainEvent 是连锁启动时间线上的一个事件。Target==nil 表示主按钮本体
// （固定 0 时刻），其余为连锁目标。
type chainEvent struct {
	DelayMS int
	Target  *Button
}

// chainTimeline 把按钮的连锁配置展开为按延时升序的启动时间线。主按钮固定
// 0 时刻、各目标取自身 DelayMS（相对主按钮启动的毫秒偏移，可为负——官方
// 帮助 dlgItemProp 页明文，负值先于主按钮）；官方同时明文「表示順に起動さ
// れることは保証されません」，故顺序只由延时决定（同延时保持列表顺序）。
// 悬空引用（Target==nil，CLaunch 删按钮时会清理，概率极小）与子菜单本体
// （搜索器无子菜单概念、CLaunch 也无可调子菜单的命令行）跳过。
func chainTimeline(b *Button) []chainEvent {
	events := []chainEvent{{DelayMS: 0}}
	for i := range b.Chain {
		t := &b.Chain[i]
		if t.Target == nil || t.Target.IsSubMenu {
			continue
		}
		events = append(events, chainEvent{DelayMS: t.DelayMS, Target: t.Target})
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].DelayMS < events[j].DelayMS })
	return events
}

// fireChainLaunch 连锁启动调度（由 launchWithExtra 经 fireChain 进入）：后台
// goroutine 沿时间线逐事件睡到点后经 mw.Synchronize 在 UI 线程启动。行为决策：
//
//   - 目标不做死链检测/拦截，直接启动，文件缺失由 ShellExecuteEx 系统报错
//     弹窗处理——与 CLaunch 行为统一；也不计入 RunLog。
//   - 主按钮在时间线 0 时刻启动（有负延时目标时自然被排到其后），启动失败
//     照常连锁（连锁是激活的附属动作）。
//   - 连锁目标经 launchWithExtraNoChain 直启，不再触发自身连锁（官方帮助：
//     無限連鎖防止のため、同時起動されたアイテムからの連鎖起動はできない）。
//   - 窗口销毁（stopped / mw.IsDisposed）后中止剩余时间线。
func fireChainLaunch(b *Button, launchMain func() error) {
	events := chainTimeline(b)
	go func() {
		clock := 0 // 时间线上已睡到的位置（毫秒）
		for _, ev := range events {
			if ev.DelayMS > clock {
				time.Sleep(time.Duration(ev.DelayMS-clock) * time.Millisecond)
				clock = ev.DelayMS
			}
			if atomic.LoadInt32(&stopped) != 0 {
				return
			}
			if ev.Target == nil {
				// 主按钮本体（0 时刻；有负延时目标时实际在此刻才启动）
				mw.Synchronize(func() {
					if mw.IsDisposed() {
						return
					}
					_ = launchMain()
				})
				continue
			}
			t := ev.Target
			mw.Synchronize(func() {
				if mw.IsDisposed() {
					return
				}
				_ = launchWithExtraNoChain(t, "", nil)
			})
		}
	}()
}

// 热键启动闪烁的自有状态（原 runGUI 局部变量，仅 flashRow 使用）：
// flashGen 代际使旧轮尚未执行的步骤作废（连续按多个热键只保留最后一轮
// 的闪烁，清空也只落定一次）；flashTimer 当前定时器（新一轮开始时停旧）。
var (
	flashGen   int
	flashTimer *time.Timer
)

// flashRow 热键启动的行闪烁反馈：执行行闪两下（亮→暗→亮，共约 0.6s），复用
// setListHighlight 的主题选中色，让后台运行/慢启动的程序也有“按中了”的确认。
// 闪烁期间禁用搜索框：「启动后清空」推迟到闪烁结束才执行，禁用期内无法输入，
// 不存在“清空误删新输入”的竞争（这是用户选定的方案，见闪烁中打字一问）。
// 每步经 Synchronize 回主线程；flashGen 代际使旧轮尚未执行的步骤作废
// （连续按多个热键只保留最后一轮的闪烁，清空也只落定一次）。
func (d uiDeps) flashRow(row int) {
	if mw.IsDisposed() {
		return
	}
	if flashTimer != nil {
		flashTimer.Stop()
	}
	flashGen++
	gen := flashGen
	if hover != nil {
		hover.hide()
		hover.SetPaused(true) // 闪烁期间悬停高亮让位，不覆盖闪烁行
	}
	le.SetEnabled(false)
	lvs := []win.HWND{}
	if hover != nil {
		// 同 gui.go 的悬停高亮：只写有列的可见列表，避免零列 frozen 列表
		// 触发 walk 的整表状态拷贝（见 hover.go 的 highlightListViews 注释）
		lvs = highlightListViews(hover.ListViews())
	}
	// 各步骤自闪烁开始的时间：0=亮 150ms=暗 300ms=亮 600ms=结束。
	delays := [...]time.Duration{0, 150 * time.Millisecond, 300 * time.Millisecond, 600 * time.Millisecond}
	var fire func(int)
	fire = func(step int) {
		flashTimer = time.AfterFunc(delays[step], func() {
			if mw.IsDisposed() || gen != flashGen {
				return
			}
			mw.Synchronize(func() {
				if mw.IsDisposed() || gen != flashGen {
					return
				}
				switch step {
				case 0, 2: // 亮
					for _, lv := range lvs {
						setListHighlight(lv, row)
					}
					fire(step + 1)
				case 1: // 暗
					for _, lv := range lvs {
						clearListHighlight(lv)
					}
					fire(step + 1)
				case 3: // 结束：恢复悬停轮询与输入框，开了「启动后清空」才清空，再聚焦
					if hover != nil {
						hover.SetPaused(false)
					}
					le.SetEnabled(true)
					if activeCfg.ClearAfterLaunch {
						le.SetText("")
						d.update()
					}
					le.SetFocus()
				}
			})
		})
	}
	fire(0)
}

// launchRowHotkey 热键启动行：与 launchRowFiles 相同的启动/计数流程，但成功时闪两下执行行
// （见 flashRow，闪烁结束才清空/聚焦）；失败不闪行，状态栏显示失败原因，
// 并保留当前查询方便重试。
func (d uiDeps) launchRowHotkey(row int) {
	if row < 0 || row >= len(d.filtered) {
		return
	}
	d.hideHoverForLaunch()
	b := d.filtered[row]
	// 死链自动寻找：弹窗原位叠在被点击的行上（见 evdeadpick.go）。
	var lvHwnd win.HWND
	if hover != nil {
		if lvs := hover.ListViews(); len(lvs) > 0 {
			lvHwnd = lvs[0]
		}
	}
	if d.tryDeadFix(b, row, lvHwnd) {
		return // 死链自动寻找：已接管（搜索中或弹窗），不继续原启动
	}
	err := launch(b)
	if activeCfg.recordLaunchCount() {
		if cerr := incrementRunLog(runLogPath, b); cerr != nil {
			reportRunLogError(cerr)
		}
	}
	if err != nil {
		// 失败不闪行，系统会弹原生报错框（见 shellLaunch）；保留当前查询。
		le.SetFocus()
		return
	}
	// 启动成功：记录当前搜索词进历史（与 launchRowFiles 同一条路径）。
	addSearchHistory(activeCfg, le.Text())
	// 同 launchRowFiles：启动后重置候补触发记忆（见 launchRowFiles 注释）。
	lastEvQ = ""
	d.flashRow(row)
}

// copyRow 返回复制操作的目标行：悬停行优先，否则当前选中行（与打开父文件夹同款取行逻辑）。
func (d uiDeps) copyRow() int {
	row := hoverRow
	if row < 0 || row >= len(d.filtered) {
		row = tv.CurrentIndex()
	}
	return row
}
