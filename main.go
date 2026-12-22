package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
	"golang.org/x/sys/windows"
)

// 虚拟键码（用数值避免依赖 walk 常量名，保证可编译）
const (
	vkReturn walk.Key = 0x0D
	vkEscape walk.Key = 0x1B
	vkUp     walk.Key = 0x26
	vkDown   walk.Key = 0x28
)

// Version 和 BuildTime 由 build.ps1 通过 -ldflags "-X main.Version=... -X main.BuildTime=..." 注入。
// 未注入时（直接 go run / go build）使用占位值，方便开发调试。
var (
	Version   = "dev" // 未注入版本号时的开发占位值
	BuildTime = "未编译"
)

// user32 延迟加载 + AppendMenuW。walk/win 没有导出 AppendMenuW 包装，
// 右键菜单用原生 TrackPopupMenu 弹出时需要它往菜单里加项。
var (
	user32Mod       = windows.NewLazySystemDLL("user32")
	procAppendMenuW = user32Mod.NewProc("AppendMenuW")
)

// activeCfg 是当前生效的配置指针，供 sortResults / tipTextFor / statusTextFor
// 这类包级函数读取「启动次数」三开关。main() 在 LoadConfig 后赋值一次；
// 测试不经过 main，activeCfg 保持 nil，访问器按默认值（三开关全开）返回，
// 既保证既有测试行为不变，也避免给这些纯展示/排序函数强行加 *Config 入参。
var activeCfg *Config

// hoverListVer 是「结果列表内容版本」计数器（悬停轮询空闲跳帧用，见 runGUI）：
// 列表内容或滚动状态变化时 +1（update、候补结果合并、滚轮滚动），悬停轮询
// goroutine 据此判断「光标未动但列表已变」时必须重新派发，光标与列表都未变
// 时才跳过本轮（省去无谓的 Synchronize 往返与命中测试）。
var hoverListVer atomic.Int32

// runLogErrOnce 保证 RunLog.ini 的解析错误在整个进程生命周期内只弹一次窗，
// 避免启动、每次热重载、每次启动程序都重复刷错误弹窗。
var runLogErrOnce sync.Once

// runLogCounts 是启动计数映射（loadRunLog 的结果），包级供 ev 结果按钮与
// 死链弹窗查询「启动次数」——ev 按钮/死链行是动态创建的（不进 buttons），
// 无法在加载时统一赋值，只能按 RunLog 键现查。启动加载完成后在 UI 线程
// 赋值；只读使用（写入由 incrementRunLog 落盘，内存滞后到下次启动，
// 与普通按钮的计数语义一致）。
var runLogCounts map[string]int

// runLogPath 是启动计数文件路径（runGUI 启动时赋值）：evdeadpick.go 的
// 死链弹窗启动替代程序时也要记录次数，包级函数无法访问 runGUI 局部变量。
var runLogPath string

// reportRunLogError 把 RunLog.ini 的读取/解析错误以弹窗暴露给用户（不再静默吞掉）。
// 手动改坏 RunLog.ini 时弹窗即是最直接的健壮性反馈。进程内只弹一次。
func reportRunLogError(err error) {
	if err == nil {
		return
	}
	runLogErrOnce.Do(func() {
		_ = walk.MsgBox(nil, "RunLog.ini 出错",
			fmt.Sprintf("启动计数文件解析失败，计数可能不准：\n\n%v", err),
			walk.MsgBoxIconError)
	})
}

// cfgSaveErrOnce 保证配置写失败只弹一次窗（设置页/历史记录每次变更都会 Save）。
var cfgSaveErrOnce sync.Once

// reportConfigSaveError 把自身配置文件（CLaunch-search.ini）写失败以弹窗暴露
// 给用户，不再静默吞掉——写失败意味着设置、搜索历史、路径缓存全部丢且无感知。
// 仅弹窗提示、不中断：配置读内存值仍有效，本次会话功能不受影响。
func reportConfigSaveError(err error, path string) {
	cfgSaveErrOnce.Do(func() {
		_ = walk.MsgBox(nil, "配置写入失败",
			fmt.Sprintf("保存 CLaunch-search 自身配置失败，设置/历史可能未保存：\n\n%v\n\n文件：%s", err, path),
			walk.MsgBoxIconError)
	})
}

// fatal 在 GUI 模式下把错误以弹窗显示，再退出。
// 这样即使没有控制台，双击运行出问题时也能看到原因，而不是「没反应」。
func fatal(title, format string, args ...interface{}) {
	msg := fmt.Sprintf(format, args...)
	_ = walk.MsgBox(nil, title, msg, walk.MsgBoxIconError)
	os.Exit(1)
}

func main() {
	iniFlag := flag.String("ini", "", "CLaunch.ini 路径")
	iconsFlag := flag.String("icons", "", "ClIcons.bin 路径")
	dump := flag.Bool("dump", false, "仅解析并打印信息后退出（调试用）")
	flag.Parse()

	// 单实例保护最先执行（见 singleinstance.go）：已有实例时激活其窗口并
	// 立即退出——第二个进程不读配置、不探测路径，把「双击 exe 弹出旧窗口」
	// 的响应压到最快（配置加载/路径探测对激活旧窗口毫无用处）。
	// -dump 调试模式不驻留（打印即退出、不注册热键/钩子），跳过本保护。
	if !*dump {
		ensureSingleInstance()
	}

	// 先读配置：里面缓存着上次探测到的 CLaunch 数据文件位置，可跳过目录探测。
	cfg := LoadConfig()
	activeCfg = cfg
	// 首次启动（自身配置不存在）：先落盘默认配置，再去探测 CLaunch 数据文件。
	// 否则 CLaunch 配置缺失时会在生成自身配置之前就报错退出，用户无法在
	// 配置文件里手动指定路径（或备份默认配置）。
	if !pathExists(configPath()) {
		cfg.Save()
	}
	p, cacheDirty := resolvePaths(*iniFlag, *iconsFlag, cfg)

	// 只要探测到了新路径（首次运行或缓存失效），立刻落盘缓存，下次启动直接命中。
	// 放在 dump 分支之前，保证 -dump 自检模式也会把路径写进配置，不再每次重新探测。
	if cacheDirty {
		cfg.Save()
	}

	if *dump {
		runDump(p.Ini, p.Icons, p.ClaunchExeDir)
		return
	}

	// 启动优化的核心：窗口先显示出来，所有重活（读 ini/图标、加载拼音表、
	// 建索引、统计启动次数、算图标尺寸）全部挪到窗口显示后的后台 goroutine，
	// 利用用户还没开始输入的这段时间完成，启动即见窗口。
	runGUI(cfg, p)
}

func runDump(iniPath, iconsPath, claunchExeDir string) {
	buttons, _, allButtons, err := LoadCLaunch(iniPath, claunchExeDir)
	if err != nil {
		fmt.Println("LoadCLaunch err:", err)
		return
	}
	fmt.Printf("按钮总数: %d\n", len(buttons))
	sub, admin, stdUser, special := 0, 0, 0, 0
	for _, b := range buttons {
		if b.IsSubMenu {
			sub++
		}
		if b.IsAdmin {
			admin++
		}
		if b.IsStandardUser {
			stdUser++
		}
		if b.IsSpecialFolder {
			special++
		}
	}
	fmt.Printf("子菜单: %d  需管理员: %d  标准用户身份: %d  特殊文件夹(可搜索可启动): %d\n", sub, admin, stdUser, special)
	searchable := 0
	for _, b := range buttons {
		if isSearchable(b) {
			searchable++
		}
	}
	fmt.Printf("可搜索(会显示在列表): %d  被过滤掉(子菜单/无目标): %d\n", searchable, len(buttons)-searchable)
	fmt.Println("--- 前 10 个按钮 ---")
	for i := 0; i < 10 && i < len(buttons); i++ {
		b := buttons[i]
		fmt.Printf("[%d] %-16s Type=%s File=%q Param=%q Dir=%q admin=%v sub=%v insub=%v subname=%q page=%q pos=%q\n",
			i, b.Name, b.Type, b.ResolvedFile, b.Parameter, b.ResolvedDir, b.IsAdmin, b.IsSubMenu, b.InSubMenu, b.SubMenuName, b.Page, b.Position)
	}

	data, err := LoadIconData(iconsPath)
	if err != nil {
		fmt.Println("LoadIconData err:", err)
		return
	}
	// 按「容器→按钮→2或4条」顺序解析（与运行时同一代码路径）
	entries, perr := ParseIconTable(data, allButtons)
	if perr != nil {
		fmt.Println("ParseIconTable err:", perr)
	}
	big, small := entrySizes(data, entries)
	fmt.Printf("ClIcons.bin 大小=%d  按钮套缓存=%d  菜单套缓存=%d  记录组=%d\n",
		len(data), big, small, len(entries))
	if len(entries) == 0 {
		return
	}
	// ---- dump 验证：指定名称的按钮（解析 + 两套合成图），排查透明/黑色/缺失 ----
	metrics := LoadMetrics(filepath.Dir(iconsPath))
	fmt.Printf("CLaunch 尺寸: dpi=%d 按钮显示=%d 菜单显示=%d -> cell 按钮=%d 菜单=%d\n",
		metrics.DPI, metrics.IconSizeDisp, metrics.SubMenuSize, metrics.CellButton(), metrics.CellMenu())
	// 与 GUI 完全一致的几何：cell = 显示尺寸×dpi/96，行高 = cell + 2×RowPadding
	// （见 gui.go 的 applyAppearance）。早期 dump 用 cell 当行高，行高偏差会掩盖
	// 「源图比 cell 大时按宽高各自 clamp」造成的上下拉伸，这里改成真实行高。
	padY := int(win.MulDiv(int32(defRowPad), int32(metrics.DPI), 96))
	menuCellH := metrics.CellMenu() + 2*padY
	fmt.Printf("行高: 菜单套 cell=%d + 2×%d = %d\n", metrics.CellMenu(), padY, menuCellH)
	dumpScaleRisk(data, entries, allButtons, metrics.CellMenu(), menuCellH)
	// 全量模拟 GUI 的 buildIconImages，统计解析失败（nil）的槽位。
	// 这是定位「某些按钮没图标」最直接的方式。
	imgs := buildIconImages(data, SelectLayers(entries, allButtons, true), len(entries),
		metrics.CellMenu(), menuCellH, metrics.DPI)
	nilCnt := 0
	for i, im := range imgs {
		if im == nil {
			nilCnt++
			if nilCnt <= 12 {
				nm := "(超出按钮列表)"
				if i < len(allButtons) {
					nm = allButtons[i].Name
				}
				fmt.Printf("  nil[槽位%d] %s\n", i, nm)
			}
		}
	}
	fmt.Printf("buildIconImages: nil=%d / 总槽位=%d\n", nilCnt, len(imgs))

	// 模拟 assignAll：遍历「合并后」按钮，按 b.Index 取图，看哪些取不到
	miss := 0
	for _, b := range buttons {
		if b.Index < 0 || b.Index >= len(imgs) || imgs[b.Index] == nil {
			miss++
			if miss <= 10 {
				fmt.Printf("  取不到图标: %s (Index=%d, imgs长度=%d)\n", b.Name, b.Index, len(imgs))
			}
		}
	}
	fmt.Printf("合并后按钮取不到图标=%d / %d\n", miss, len(buttons))

	// 模拟 resultModel.Image：对合并后按钮懒建 walk.Bitmap，统计创建失败。
	bmpFail := 0
	for _, b := range buttons {
		if b.Index < 0 || b.Index >= len(imgs) || imgs[b.Index] == nil {
			continue
		}
		if _, err := walk.NewBitmapFromImage(imgs[b.Index]); err != nil {
			bmpFail++
			if bmpFail <= 12 {
				fmt.Printf("  NewBitmapFromImage 失败: %s (Index=%d, 尺寸=%dx%d) err=%v\n",
					b.Name, b.Index, imgs[b.Index].Bounds().Dx(), imgs[b.Index].Bounds().Dy(), err)
			}
		}
	}
	fmt.Printf("NewBitmapFromImage 失败=%d / %d\n", bmpFail, len(buttons))

	// 模拟 TableView 的 ImageList：把每个按钮的 Bitmap 加进 ImageList，
	// 看哪些加入失败（这一步在 GUI 里如果失败，图标索引就是 -1，列表不显示图标）。
	addFail := 0
	if il, err := walk.NewImageListForDPI(
		walk.Size{Width: metrics.CellMenu(), Height: menuCellH},
		walk.RGB(0, 0, 0), metrics.DPI); err == nil {
		defer il.Dispose()
		for _, b := range buttons {
			if b.Index < 0 || b.Index >= len(imgs) || imgs[b.Index] == nil {
				continue
			}
			bmp, err := walk.NewBitmapFromImage(imgs[b.Index])
			if err != nil {
				continue
			}
			if _, err := il.Add(bmp, nil); err != nil {
				addFail++
				if addFail <= 12 {
					fmt.Printf("  ImageList.Add 失败: %s (Index=%d) err=%v\n", b.Name, b.Index, err)
				}
			}
			bmp.Dispose()
		}
	} else {
		fmt.Printf("NewImageListForDPI 失败: %v\n", err)
	}
	fmt.Printf("ImageList.Add 失败=%d / %d\n", addFail, len(buttons))

	// 全量扫描记录头部：若不显示的图标是特殊 DIB 格式（16bpp/压缩/负高），
	// 这里会直接暴露。
	dumpHeaderStats(data, entries, allButtons)

	names := []string{"结束PS", "NanaZip", "FontCreator", "无人深空", "OneNote",
		"Pain打器", "多多码表编辑器", "泰拉瑞亚", "Excel", "Word", "PowerPoint",
		"clash-verge", "KeePassXC", "锁屏", "弹弹play",
		// CLaunch 4.25 适配时报告过「上下拉抻」的几个（源尺寸远大于 cell）：
		"VeraCrypt", "keyviz", "PeerBanHelper", "时钟", "IME-Indicator", "IMEIndicator"}
	for _, name := range names {
		idx := -1
		for i, b := range allButtons {
			if b.Name == name {
				idx = i
				break
			}
		}
		if idx < 0 || idx >= len(entries) {
			fmt.Printf("%s: 未在合并前列表找到\n", name)
			continue
		}
		e := entries[idx]
		fmt.Printf("=== %s（槽位 %d）main=%s small=%s ovlBig=%s ovlSmall=%s ===\n",
			name, idx, szDesc(data, e.Main), szDesc(data, e.Small),
			szDesc(data, e.OvlBig), szDesc(data, e.OvlSmall))
		// Overlay 定位参数与预测矩形（诊断用：对不上时对照 CLaunch 实际截图）
		if b := allButtons[idx]; b != nil {
			o1 := b.Overlay1()
			o2 := b.Overlay2()
			fmt.Printf("  Overlay1(size=%d pos=%d off=%d,%d) -> button.cell=%d rect=%v\n",
				o1.Size, o1.BasePos, o1.OffsetX, o1.OffsetY, metrics.CellButton(),
				func() [4]int { x, y, s := overlayRect(metrics.CellButton(), metrics.DPI, o1, 0, 0); return [4]int{x, y, s, s} }())
			fmt.Printf("  Overlay2(size=%d pos=%d off=%d,%d) -> menu.cell=%d rect=%v\n",
				o2.Size, o2.BasePos, o2.OffsetX, o2.OffsetY, metrics.CellMenu(),
				func() [4]int { x, y, s := overlayRect(metrics.CellMenu(), metrics.DPI, o2, 0, 0); return [4]int{x, y, s, s} }())
			fmt.Printf("  metrics: dpi=%d IconSizeDisp=%d SubMenuSize=%d\n",
				metrics.DPI, metrics.IconSizeDisp, metrics.SubMenuSize)
		}
		// 原始透明度诊断（掩码/alpha/RGB 各自真实分布）
		dumpRawTransparency(data, e.Main, name+"_main")
		dumpRawTransparency(data, e.Small, name+"_small")
		// 菜单套合成（列表默认：源图只缩不放、等比居中）
		img := renderLayer(data, IconLayer{Main: e.Small, Alt: e.Main, Overlay: e.OvlSmall, Params: allButtons[idx].Overlay2(), NoScale: true},
			metrics.CellMenu(), menuCellH, metrics.DPI)
		if img != nil {
			dumpAlpha(name+"_menu", img)
		}
		// 按钮套合成
		img = renderLayer(data, IconLayer{Main: e.Main, Alt: e.Small, Overlay: e.OvlBig, Params: allButtons[idx].Overlay1()},
			metrics.CellButton(), metrics.CellButton()+2*padY, metrics.DPI)
		if img != nil {
			dumpAlpha(name+"_button", img)
		}
	}
}

// dumpScaleRisk 列出「源尺寸大于 cell」与「非方图」的槽位统计。
//
// CLaunch 4.25 起第二条记录是图标在来源文件里的原生尺寸（16~256 都可能，
// 还可能是 135×132 这种非方图），而 ≤4.21 固定为 28×28 方图。前者一旦被
// 「宽按 cell、高按行高各自裁剪」就会上下拉抻——这里把这类槽位暴露出来，
// 下次 CLaunch 再改缓存尺寸时，跑一次 -dump 就能确认缩放路径是否仍然正确。
func dumpScaleRisk(data []byte, entries []IconEntry, buttons []*Button, cell, cellH int) {
	oversize, nonsquare := 0, 0
	for i, e := range entries {
		if e.Small == 0 {
			continue
		}
		w, h, ok := dibSize(data, e.Small)
		if !ok {
			continue
		}
		nm := "(?)"
		if i < len(buttons) {
			nm = buttons[i].Name
		}
		if w != h {
			nonsquare++
			if nonsquare <= 12 {
				fmt.Printf("  非方图[槽位%d] %s 源=%dx%d\n", i, nm, w, h)
			}
		}
		if w > cell || h > cellH {
			oversize++
			if oversize <= 12 {
				fmt.Printf("  源大于 cell[槽位%d] %s 源=%dx%d cell=%dx%d\n", i, nm, w, h, cell, cellH)
			}
		}
	}
	fmt.Printf("菜单套源尺寸：非方图=%d  超出 cell=%d / 总槽位=%d（需等比缩放，不能宽高各自裁剪）\n",
		nonsquare, oversize, len(entries))
}

// szDesc 描述一条记录的尺寸与 DIB 头部特征（排查非 32bpp/压缩格式等异类）。
func szDesc(data []byte, off int) string {
	if off == 0 {
		return "-"
	}
	if off+40 > len(data) {
		return "越界"
	}
	w := int(int32(binary.LittleEndian.Uint32(data[off+4 : off+8])))
	bh := int(int32(binary.LittleEndian.Uint32(data[off+8 : off+12])))
	planes := int(binary.LittleEndian.Uint16(data[off+12 : off+14]))
	bpp := int(binary.LittleEndian.Uint16(data[off+14 : off+16]))
	comp := int(int32(binary.LittleEndian.Uint32(data[off+16 : off+20])))
	return fmt.Sprintf("%dx%d(%d) p%d b%d c%d", w, bh/2, bh, planes, bpp, comp)
}

// dumpHeaderStats 扫描全部槽位记录的 DIB 头部，统计 bpp/压缩分布并
// 列出异类（非 32bpp 或非 BI_RGB 或 biHeight 非法）。
func dumpHeaderStats(data []byte, entries []IconEntry, buttons []*Button) {
	stat := map[string]int{}
	for i, e := range entries {
		nm := "(?)"
		if i < len(buttons) {
			nm = buttons[i].Name
		}
		for _, off := range []int{e.Main, e.Small, e.OvlBig, e.OvlSmall} {
			if off == 0 {
				continue
			}
			if off+40 > len(data) {
				stat["越界"]++
				fmt.Printf("  异类[槽位%d] %s off=%d 越界\n", i, nm, off)
				continue
			}
			bh := int(int32(binary.LittleEndian.Uint32(data[off+8 : off+12])))
			bpp := int(binary.LittleEndian.Uint16(data[off+14 : off+16]))
			comp := int(int32(binary.LittleEndian.Uint32(data[off+16 : off+20])))
			key := fmt.Sprintf("b%d/c%d", bpp, comp)
			stat[key]++
			if bpp != 32 || comp != 0 || bh <= 0 || bh%2 != 0 {
				fmt.Printf("  异类[槽位%d] %s off=%d %s\n", i, nm, off, szDesc(data, off))
			}
		}
	}
	fmt.Print("记录头部统计: ")
	for k, n := range stat {
		fmt.Printf("%s=%d ", k, n)
	}
	fmt.Println()
}

// dumpAlpha 保存 PNG 并打印 alpha 分布（用于排查透明问题）。
func dumpAlpha(name string, img *image.RGBA) {
	f, err := os.Create(name + ".png")
	if err == nil {
		png.Encode(f, img)
		f.Close()
	}
	// 预乘 alpha 版本（模拟 rgbaToHBITMAP + walk ImageList 实际渲染：BGRA 预乘）。
	// 这一份能直接代表 GUI 窗口里看到的图标——若它仍有黑边/发暗，问题就在
	// walk 渲染路径；若它是干净的，则问题在合成/解码。
	pm := image.NewRGBA(image.Rect(0, 0, img.Bounds().Dx(), img.Bounds().Dy()))
	for i := 0; i+4 <= len(img.Pix); i += 4 {
		r, g, b, a := img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3]
		if a > 0 && a < 255 {
			r = uint8(uint16(r) * uint16(a) / 255)
			g = uint8(uint16(g) * uint16(a) / 255)
			b = uint8(uint16(b) * uint16(a) / 255)
		}
		pm.Pix[i], pm.Pix[i+1], pm.Pix[i+2], pm.Pix[i+3] = r, g, b, a
	}
	f2, err2 := os.Create(name + "_pm.png")
	if err2 == nil {
		png.Encode(f2, pm)
		f2.Close()
	}
	a0, a255, other := 0, 0, 0
	for i := 3; i < len(img.Pix); i += 4 {
		switch img.Pix[i] {
		case 0:
			a0++
		case 255:
			a255++
		default:
			other++
		}
	}
	fmt.Printf("  %s: %dx%d alpha 0/255/其他=%d/%d/%d\n", name, img.Bounds().Dx(), img.Bounds().Dy(), a0, a255, other)
}

// dumpRawTransparency 对一条 bin 记录输出原始透明度诊断（不解码，直接看
// 掩码位与 alpha 的真实分布）：用于定位「该走掩码还是该走 alpha」的误判。
func dumpRawTransparency(data []byte, off int, label string) {
	if off == 0 || off+40 > len(data) {
		fmt.Printf("  %s raw: 无记录或越界\n", label)
		return
	}
	w := int(int32(binary.LittleEndian.Uint32(data[off+4 : off+8])))
	bh := int(int32(binary.LittleEndian.Uint32(data[off+8 : off+12])))
	h := bh / 2
	if w <= 0 || h <= 0 {
		fmt.Printf("  %s raw: 非法尺寸 %dx%d\n", label, w, h)
		return
	}
	maskRow := ((w + 31) / 32) * 4
	pxStart := off + 40
	pxLen := w * h * 4
	maskStart := pxStart + pxLen
	if maskStart+maskRow*h > len(data) {
		fmt.Printf("  %s raw: 数据越界\n", label)
		return
	}
	mask1, mask0 := 0, 0
	for r := 0; r < h; r++ {
		mb := maskStart + r*maskRow
		for x := 0; x < w; x++ {
			if (data[mb+(x>>3)]>>(7-(x&7)))&1 == 1 {
				mask1++
			} else {
				mask0++
			}
		}
	}
	a0, a255, aLow, aMid := 0, 0, 0, 0
	for i := 3; i < pxLen; i += 4 {
		switch v := data[pxStart+i]; {
		case v == 0:
			a0++
		case v == 255:
			a255++
		case v < 32:
			aLow++
		default:
			aMid++
		}
	}
	// RGB 全黑检测（全 0 说明颜色面没写过，是占位空记录）
	allBlack := true
	for i := 0; i+4 <= pxLen; i += 4 {
		if data[pxStart+i] != 0 || data[pxStart+i+1] != 0 || data[pxStart+i+2] != 0 {
			allBlack = false
			break
		}
	}
	fmt.Printf("  %s raw: 掩码1/0=%d/%d alpha 0/低/中/255=%d/%d/%d/%d 全黑RGB=%v\n",
		label, mask1, mask0, a0, aLow, aMid, a255, allBlack)
}

// ---------------------------------------------------------------------------
// 表格模型：三列。第 0 列纯序号（右对齐），第 1 列单元格同时显示图标
// （ImageProvider）与名称（Value），第 2 列提示信息。
// 图标渲染到第 1 列靠 walk.IconColumn=1（见 runGUI 列创建处）。
// ---------------------------------------------------------------------------
