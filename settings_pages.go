package main

import (
	"strings"

	"claunch-search/libs/walk"
	"claunch-search/libs/win"
	"golang.org/x/sys/windows"
)

const (
	aboutGitHubLabel = "GitHub："
	aboutGitHubURL   = "https://github.com/dsqm/CLaunch-search"
	projectLicense   = "GPL-3.0-or-later"
	aboutLicenseText = "开源许可：" + projectLicense
	icons8URL        = "https://icons8.com"
)

// aboutGitHubLinkMarkup 返回关于页的 GitHub 链接标记，仅地址作为超链接文本。
func aboutGitHubLinkMarkup() string {
	return `<a href="` + aboutGitHubURL + `">` + aboutGitHubURL + `</a>`
}

// icons8AttributionMarkup 返回 Icons8 图标署名链接，供用户查阅素材来源。
func icons8AttributionMarkup() string {
	return `<a href="` + icons8URL + `">Icons by icons8.com</a>`
}

// buildAbout 构建「关于」页（懒加载：首次切到该页时调用）。
func (sd *settingsDialog) buildAbout() {
	pageAbout := sd.pageAbout

	aboutLayout := pageAbout.Layout().(*walk.BoxLayout)
	aboutLayout.SetMargins(walk.Margins{HNear: 12, VNear: 12, HFar: 12, VFar: 12})

	lAboutTitle, _ := walk.NewLabel(pageAbout)
	lAboutTitle.SetText("CLaunch-search")
	if f, err := walk.NewFont("Microsoft YaHei UI", 14, walk.FontBold); err == nil {
		lAboutTitle.SetFont(f)
	}
	sd.dlgLabels = append(sd.dlgLabels, lAboutTitle)

	// 版本号（由 build.ps1 通过 -ldflags -X main.Version=... 注入；
	// 未注入时为占位值 "dev"）
	lAboutVersion, _ := walk.NewLabel(pageAbout)
	lAboutVersion.SetText("版本 " + Version)
	sd.dlgLabels = append(sd.dlgLabels, lAboutVersion)

	// 构建时间（由 build.ps1 通过 -ldflags -X main.BuildTime=... 注入；
	// 用 T 分隔符避免 ldflags 空格问题，显示时替换回空格；
	// 未注入时为 "未编译"）
	lAboutBuildTime, _ := walk.NewLabel(pageAbout)
	lAboutBuildTime.SetText("构建 " + strings.Replace(BuildTime, "T", " ", 1))
	sd.dlgLabels = append(sd.dlgLabels, lAboutBuildTime)

	lAboutDesc, _ := walk.NewLabel(pageAbout)
	lAboutDesc.SetText("CLaunch 快速启动器的搜索扩展工具")
	sd.dlgLabels = append(sd.dlgLabels, lAboutDesc)

	// GitHub 仓库链接：前缀为普通文字，仅地址使用超链接样式
	githubRow, _ := walk.NewComposite(pageAbout)
	githubLayout := walk.NewHBoxLayout()
	githubLayout.SetMargins(walk.Margins{})
	githubLayout.SetSpacing(0)
	githubRow.SetLayout(githubLayout)

	lAboutGitHubLabel, _ := walk.NewLabel(githubRow)
	lAboutGitHubLabel.SetText(aboutGitHubLabel)
	sd.dlgLabels = append(sd.dlgLabels, lAboutGitHubLabel)

	lAboutGitHub, _ := walk.NewLinkLabel(githubRow)
	_ = lAboutGitHub.SetText(aboutGitHubLinkMarkup())
	lAboutGitHub.LinkActivated().Attach(func(link *walk.LinkLabelLink) {
		if link == nil || link.URL() != aboutGitHubURL {
			return
		}
		openURL(aboutGitHubURL)
	})
	_, _ = walk.NewHSpacer(githubRow)

	// 捐赠入口紧跟 GitHub 链接，保持醒目的字号与点击区域
	lAboutDonate, _ := walk.NewLinkLabel(pageAbout)
	lAboutDonate.SetText(`<a href="https://docs.qq.com/aio/DRWtMY3FQS0ZHRGRG">捐赠支持</a>`)
	if f, err := walk.NewFont("Microsoft YaHei UI", 13, walk.FontBold); err == nil {
		lAboutDonate.SetFont(f)
	}
	// 隐藏 SysLink 获得焦点后绘制的虚线焦点框（即用户看到的「外框」）：
	// 把该控件的 UISF_HIDEFOCUS「隐藏焦点」UI 状态置位，使其永不绘制焦点虚框。
	win.SendMessage(lAboutDonate.Handle(), win.WM_UPDATEUISTATE,
		uintptr(win.UIS_SET)|(uintptr(win.UISF_HIDEFOCUS)<<16), 0)
	lAboutDonate.LinkActivated().Attach(func(link *walk.LinkLabelLink) {
		url := link.URL()
		if url == "" {
			return
		}
		if err := windows.ShellExecute(0, windows.StringToUTF16Ptr("open"),
			windows.StringToUTF16Ptr(url), nil, nil, windows.SW_SHOWNORMAL); err != nil {
			walk.MsgBox(nil, "无法打开链接", "打开捐赠链接失败：\n"+err.Error(), walk.MsgBoxIconError)
		}
	})

	lAboutLicense, _ := walk.NewLabel(pageAbout)
	lAboutLicense.SetText(aboutLicenseText)
	sd.dlgLabels = append(sd.dlgLabels, lAboutLicense)

	_, _ = walk.NewVSpacer(pageAbout)

	// 免费版 Icons8 图标须在界面保留署名与可点击的来源链接
	lAboutIcons8, _ := walk.NewLinkLabel(pageAbout)
	_ = lAboutIcons8.SetText(icons8AttributionMarkup())
	lAboutIcons8.LinkActivated().Attach(func(link *walk.LinkLabelLink) {
		if link == nil || link.URL() != icons8URL {
			return
		}
		openURL(icons8URL)
	})
}

// buildHelp 构建「说明」页（懒加载：首次切到该页时调用）。
func (sd *settingsDialog) buildHelp() {
	pageHelp := sd.pageHelp

	helpLayout := pageHelp.Layout().(*walk.BoxLayout)
	helpLayout.SetMargins(walk.Margins{HNear: 12, VNear: 12, HFar: 12, VFar: 12})

	// 说明文本用只读 TextEdit 承载：原生自动换行 + 自带滚动条；
	// 深色下由对话框 WM_CTLCOLOREDIT 统一刷成深底浅字（与快捷键页只读
	// 输入框同一套机制），无需加入 dlgLabels。
	// 注意：Windows 多行编辑控件以 \r\n 作为换行符；用 strings.Join 拼接
	// 可保证段落与空行都正确断行，避免「堆在一起、没有换行」的问题。
	// 加 WS_VSCROLL 让内容超出页高时出现垂直滚动条，避免底部被挡住。
	helpEdit, _ := walk.NewTextEditWithStyle(pageHelp, win.WS_VSCROLL)
	helpEdit.SetReadOnly(true)
	helpEdit.SetText(strings.Join([]string{
		"CLaunch-search 说明",
		"",
		"CLaunch-search 是 CLaunch 的搜索增强工具，主要能力与兼容性如下：",
		"",
		"· 兼容启动：理论上只要 CLaunch 能启动，本程序就能启动，且兼容其「参数」与「权限级别」字段。",
		"· 死链探测：兼容 UWP 等特殊程序，可准确识别失效项。",
		"· 拼音搜索：可修改 pinyin.txt，并在「常规」页点击「重建拼音表」重新编译，以支持双拼、五笔等输入方案。",
		"· 缩写搜索：支持英文缩写，例如输入 H8 即可搜到 Hujik8。",
		"· 多程序合并：同一程序在 CLaunch 中存在多条时，搜索结果会自动合并为一条。",
		"· 图标来源：软件图标直接取自 CLaunch 的数据文件 ClIcons.bin。",
		"",
		"未兼容字段（不常用或复现难度过大）",
		"",
		"以下 CLaunch 字段本程序暂未兼容，不影响正常启动与搜索：",
		"· 窗口状态：正常、最小化、最大化",
		"· 优先级：实时、高、高于正常、正常、低于正常、低",
		"· 附加选项(O) / 如程序已在运行则执行操作：默认、激活、关闭、不执行任何操作",
		"· 附加选项(O) /【高级选项】",
		"",
		"软件特性",
		"",
		"1. 双击标题栏可切换窗口置顶。",
		"2. 输入 ?* 可列出所有死链（失效程序）。",
		"3. 输入 !?* 可列出所有非死链（有效程序）。",
		"\r\n",
		"描述中由<>包裹，且内容包含.的项将会判定为链接",
	}, "\r\n"))

	// 进入页面时编辑框默认会全选文本；在初始化和每次获得焦点时把光标
	// 收回到开头、取消选择，避免一进来整段高亮（仅聚焦时处理，失焦不动）。
	helpEdit.SetTextSelection(0, 0)
	helpEdit.FocusedChanged().Attach(func() {
		if helpEdit.Focused() {
			helpEdit.SetTextSelection(0, 0)
		}
	})
}
