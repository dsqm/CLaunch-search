package main

import (
	"os"
	"path/filepath"
	"strings"
)

// 本文件读取 CLaunch 自己的配置文件，取得复刻其图标渲染所需的三项尺度参数。
// 只读取、不写入——本工具是 CLaunch 的只读伴生程序。
//
// 参数语义与定位公式见 _re/CLaunch_图标渲染规格_语言无关.md。

// Metrics 是复刻 CLaunch 图标渲染所需的尺度参数（均为 96 DPI 下的逻辑值）。
type Metrics struct {
	// DPI 是全局缩放基准，来自 CLaunch.ini 的 [Search] DPI。
	DPI int
	// IconSizeDisp 是按钮图标的「显示大小」，来自 Design.ini 的 [ViewMode1] IconSizeDisp。
	IconSizeDisp int
	// SubMenuSize 是菜单图标的「显示大小」，来自 CLaunch.ini 的 [SubMenu] IconSize。
	// 这是独立于 Design.ini 的一个选项。
	SubMenuSize int
}

// CellButton 返回按钮套的 cell（图标格子边长）= IconSizeDisp × dpi/96。
func (m Metrics) CellButton() int { return scaleDPI(m.IconSizeDisp, m.DPI) }

// CellMenu 返回菜单套的 cell = SubMenuSize × dpi/96。
func (m Metrics) CellMenu() int { return scaleDPI(m.SubMenuSize, m.DPI) }

// Cell 按图标来源返回对应 cell：menu=true 取菜单套，否则按钮套。
func (m Metrics) Cell(menu bool) int {
	if menu {
		return m.CellMenu()
	}
	return m.CellButton()
}

// 默认值：与 CLaunch.exe 内的静态默认值一致（反汇编 .data 段确认）。
const (
	defDPI          = 96
	defIconSizeDisp = 32
	defSubMenuSize  = 16
)

// LoadMetrics 从 CLaunch 的数据目录读取三项尺度参数；文件缺失或键缺失时用默认值兜底，
// 保证 CLaunch 未安装/配置异常时本工具仍能启动。

// 尺度上限：ini 是外部输入，损坏/恶意写入的超大值若不做上限，Cell 会按
// 「显示大小×DPI」算出巨型格子，下游按它申请画布（image.NewRGBA）可能 OOM。
// CLaunch 实际界面远用不到这些值（图标解码侧的 512 上限见 icons.go）。
const (
	maxMetricsDPI  = 960 // CLaunch 的 DPI 缩放不会超过 10 倍
	maxMetricsSize = 512 // 图标显示大小，与图标解码的尺寸上限一致
)

func LoadMetrics(claunchDataDir string) Metrics {
	m := Metrics{DPI: defDPI, IconSizeDisp: defIconSizeDisp, SubMenuSize: defSubMenuSize}
	if claunchDataDir == "" {
		return m
	}
	iniPath := filepath.Join(claunchDataDir, "CLaunch.ini")
	if v, ok := readCLIniValue(iniPath, "Search", "DPI"); ok {
		if n := atoiSafe(v); n > 0 && n <= maxMetricsDPI {
			m.DPI = n
		}
	}
	if v, ok := readCLIniValue(iniPath, "SubMenu", "IconSize"); ok {
		if n := atoiSafe(v); n > 0 && n <= maxMetricsSize {
			m.SubMenuSize = n
		}
	}
	if v, ok := readCLIniValue(filepath.Join(claunchDataDir, "Design.ini"), "ViewMode1", "IconSizeDisp"); ok {
		if n := atoiSafe(v); n > 0 && n <= maxMetricsSize {
			m.IconSizeDisp = n
		}
	}
	return m
}

// readCLIniValue 读取 CLaunch 的 ini（UTF-16 LE）中 [section] key 的值。
// 节名与键名不区分大小写；找不到返回 ok=false。
func readCLIniValue(path, section, key string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	cur := ""
	for _, ln := range strings.Split(decodeUTF16(b), "\n") {
		s := strings.TrimSpace(strings.TrimRight(ln, "\r"))
		if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
			cur = s[1 : len(s)-1]
			continue
		}
		if !strings.EqualFold(cur, section) {
			continue
		}
		if i := strings.IndexByte(s, '='); i > 0 {
			if strings.EqualFold(strings.TrimSpace(s[:i]), key) {
				return strings.TrimSpace(s[i+1:]), true
			}
		}
	}
	return "", false
}
