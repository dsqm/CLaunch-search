package main

import (
	"os"
	"path/filepath"
)

// ---------------------------------------------------------------------------
// 数据目录：本程序生成的所有文件都放在 exe 同目录下的 CLaunch-search\ 里，
// 避免把 CLaunch 安装目录搞乱。
//
//	CLaunch.exe
//	CLaunch-search.exe
//	CLaunch-search\
//	    CLaunch-search.ini     配置（窗口几何、字体、路径缓存）
//	    RunLog.ini             启动次数统计
//	    pinyin.txt            拼音映射源表（用户准备，仅在重建时用）
//	    pinyin.bin            编译后的二进制拼音表
// ---------------------------------------------------------------------------

const dataDirName = "CLaunch-search"

const (
	fileConfig    = "CLaunch-search.ini"
	fileRunLog    = "RunLog.ini"
	filePinyinTxt = "pinyin.txt" // 拼音映射源表（用户准备）
	filePinyinBin = "pinyin.bin" // 编译后的二进制拼音表
)

var cachedDataDir string

// dataDir 返回数据目录（必要时创建）。创建失败则退回 exe 同目录。
func dataDir() string {
	if cachedDataDir != "" {
		return cachedDataDir
	}
	d := filepath.Join(exeDirOrDot(), dataDirName)
	if err := os.MkdirAll(d, 0755); err != nil {
		d = exeDirOrDot()
	}
	cachedDataDir = d
	return d
}

func dataPath(name string) string { return filepath.Join(dataDir(), name) }

// ---------------------------------------------------------------------------
// CLaunch 数据文件定位（带缓存）
// ---------------------------------------------------------------------------

// appPaths 是本次运行用到的全部外部路径。
type appPaths struct {
	Ini           string // CLaunch.ini
	Icons         string // ClIcons.bin
	ClaunchExeDir string // CLaunch.exe 所在目录（用于解析 %CLAUNCH% 等相对路径）
	RunLog        string // 本程序的启动计数文件
}

// resolvePaths 定位 CLaunch 的数据文件。
//
// 优先级：命令行参数 > 环境变量 > 配置里的缓存 > 逐个候选目录探测。
// 命中缓存时只需两次 os.Stat，省掉每次启动的目录探测；
// 缓存失效（CLaunch 被移动/删除）会自动回落到探测并刷新缓存。
//
// 返回的 cacheDirty 表示缓存有更新，调用方应在合适时机 cfg.Save()。
func resolvePaths(iniFlag, iconsFlag string, cfg *Config) (p appPaths, cacheDirty bool) {
	exeDir := exeDirOrDot()
	p.RunLog = dataPath(fileRunLog)

	// 1) 显式指定优先，其次缓存
	explicitIni := firstExisting(iniFlag, os.Getenv("CLAUNCH_SEARCH_INI"))
	explicitIcons := firstExisting(iconsFlag, os.Getenv("CLAUNCH_SEARCH_ICONS"))

	// 缓存路径默认是相对 exe 目录的，也可能被用户手动写成绝对路径，统一解析后判断
	if explicitIni == "" && cfg != nil && cfg.PathIni != "" && cfg.PathIcons != "" {
		if iniAbs, iconsAbs := resolveCached(cfg.PathIni), resolveCached(cfg.PathIcons); pathExists(iniAbs) && pathExists(iconsAbs) {
			p.Ini, p.Icons = iniAbs, iconsAbs
			p.ClaunchExeDir = filepath.Dir(filepath.Dir(p.Ini))
			return p, false
		}
	}

	// 2) 探测：CLaunch.ini 固定位于 <CLaunch.exe 目录>\Data\CLaunch.ini
	//    （本程序与 CLaunch.exe 同目录）；不在 Data 根下时在其子文件夹中找
	if explicitIni != "" {
		p.Ini = explicitIni
		p.ClaunchExeDir = filepath.Dir(filepath.Dir(p.Ini))
	} else {
		p.Ini = firstExistingSub(filepath.Join(exeDir, "Data", "CLaunch.ini"))
		p.ClaunchExeDir = exeDir
	}

	if explicitIcons != "" {
		p.Icons = explicitIcons
	} else {
		p.Icons = firstExistingSub(filepath.Join(exeDir, "Data", "ClIcons.bin"))
	}

	// 3) 探测成功则写回缓存（默认存相对 exe 目录的路径，整目录搬家后缓存仍有效；
	//    用户也可在配置文件里手动改成绝对路径）
	if cfg != nil && pathExists(p.Ini) && pathExists(p.Icons) {
		relIni, relIcons := storeRel(p.Ini), storeRel(p.Icons)
		if cfg.PathIni != relIni || cfg.PathIcons != relIcons {
			cfg.PathIni, cfg.PathIcons = relIni, relIcons
			cacheDirty = true
		}
	}
	return p, cacheDirty
}

// firstExistingSub 先在候选路径中找；找不到时再到候选路径所在目录的
// 一级子文件夹（如 Data\*\）里找同名文件。都不存在时返回最后一个非空
// 候选（便于错误提示里展示「我找过哪里」）。
func firstExistingSub(choices ...string) string {
	for _, c := range choices {
		if c != "" && pathExists(c) {
			return c
		}
	}
	for _, c := range choices {
		if c == "" {
			continue
		}
		matches, _ := filepath.Glob(filepath.Join(filepath.Dir(c), "*", filepath.Base(c)))
		for _, m := range matches {
			if pathExists(m) {
				return m
			}
		}
	}
	for i := len(choices) - 1; i >= 0; i-- {
		if choices[i] != "" {
			return choices[i]
		}
	}
	return ""
}

// resolveCached 把配置缓存里的路径解析成绝对路径：
// 相对路径（默认存储形式）按 exe 目录解析，绝对路径（用户手动填写）原样返回。
func resolveCached(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(exeDirOrDot(), p)
}

// storeRel 生成写入缓存的路径：默认存相对 exe 目录的形式（整目录搬家后缓存
// 依然有效）；跨盘等无法相对化时退回绝对路径。
func storeRel(p string) string {
	rel, err := filepath.Rel(exeDirOrDot(), p)
	if err != nil {
		return p
	}
	return rel
}

// firstExisting 返回第一个存在的路径；都不存在时返回最后一个非空候选
// （便于错误提示里展示「我找过哪里」）。
func firstExisting(choices ...string) string {
	for _, c := range choices {
		if c != "" && pathExists(c) {
			return c
		}
	}
	for i := len(choices) - 1; i >= 0; i-- {
		if choices[i] != "" {
			return choices[i]
		}
	}
	return ""
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
