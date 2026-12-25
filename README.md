# CLaunch-search

CLaunch-search 是面向 Windows 的 CLaunch 快捷启动搜索扩展。程序与 `CLaunch.exe` 位于同一目录，读取 CLaunch 的按钮配置与图标数据，通过独立的搜索窗口提供即时检索和启动功能，不修改 CLaunch 自身的配置。

## 主要功能

- **快速检索**：按名称、备注、所在页面或子菜单位置检索 CLaunch 按钮。支持英文模糊匹配、驼峰与数字分段缩写、拼音全拼与简拼；索引由 `pinyin.txt` 生成，可替换源表以接入双拼、五笔等自定义输入方案。
- **结果排序与合并**：综合匹配强度、命中字段、位置与启动次数排序；同一程序在 CLaunch 中存在多个条目时自动合并显示。启动次数可记录、显示，并参与排序。
- **兼容启动**：支持普通程序、文档、文件夹、快捷方式、URL 与协议、UWP/商店应用等按钮类型，兼容 CLaunch 的参数与权限级别设置，并支持连锁启动。
- **死链探测**：检测目标文件、文件夹或 UWP 应用是否仍可用，在列表中标记失效项。启用 Everything 后，可在启动失效项时自动搜索同名程序作为替代。
- **Everything 候补搜索**：本地结果不足时，可调用 Everything 补充文件结果，也支持仅显示 Everything 结果的模式。该功能为可选项，需要本机运行 Everything 1.5 及以上版本；发布包附带官方 x64 DLL，组件缺失或不可用时自动跳过，不影响本地检索。
- **搜索体验**：提供搜索历史、可选置顶、固定序号、交错行、深色与浅色外观、窗口位置、字体与字号、状态栏与悬停提示等设置。
- **快捷键与右键菜单**：支持窗口内快捷键，用于打开指定序号结果、切换仅 Everything 模式、以管理员或标准用户身份运行、打开父文件夹、复制名称或备注等操作。
- **单实例运行**：重复启动时激活已有窗口，避免创建多个实例。

## 运行与数据目录

发布压缩包可直接解压到 `CLaunch.exe` 所在目录运行。程序使用独立的数据子目录 `CLaunch-search\`，不会在 CLaunch 安装目录中写入其他文件：

```text
<CLaunch 所在目录>\
├─ CLaunch.exe
├─ CLaunch-search.exe
└─ CLaunch-search\
   ├─ CLaunch-search.ini      程序设置、窗口状态、搜索历史与路径缓存
   ├─ RunLog.ini              启动次数统计
   ├─ pinyin.txt              发布包附带：拼音映射源表
   ├─ pinyin.bin              发布包附带：由 pinyin.txt 生成的索引
   └─ Everything3_x64.dll     发布包附带：Everything SDK 3.0.1.12 x64
```

首次运行会自动创建配置并探测 CLaunch 数据文件。设置可在程序内修改，也可直接编辑 `CLaunch-search.ini`。发布包已包含拼音表与 Everything SDK x64 DLL；只复制 exe 时这些组件可以省略，但拼音搜索或 Everything 功能在组件缺失时不会启用。修改 `pinyin.txt` 后，在设置页执行「重建拼音表」即可重新生成 `pinyin.bin`。

程序支持以下调试与路径参数：

```text
CLaunch-search.exe [-ini <CLaunch.ini 路径>] [-icons <ClIcons.bin 路径>] [-dump]
```

- `-ini`、`-icons`：显式指定 CLaunch 配置文件与图标数据文件，也可分别通过环境变量 `CLAUNCH_SEARCH_INI`、`CLAUNCH_SEARCH_ICONS` 指定。
- `-dump`：仅解析配置并输出信息，不创建常驻窗口，适合排查路径或数据读取问题。

## 构建

项目面向 Windows 64 位（`amd64`），需要以下环境：

- Go：版本以 `go.mod` 为准。
- Windows PowerShell 5.1 或更高版本。
- Git：版本号从标签与提交历史推导，需要完整克隆（包含标签）。
- 首次生成资源需要联网获取 `go-winres`（版本由构建脚本固定）。

在项目根目录双击或运行 `build.bat`，默认构建开发版：

```powershell
.\build.bat
.\build.bat -Mode dev -NoPause
.\build.bat -Mode release -NoPause
```

版本号完全由 Git 标签和当前提交决定，构建过程不读取或写回版本文件：

- **开发版**：当前提交干净且正好位于版本标签上时沿用该版本；标签之后的提交或无标签仓库使用 `MAJOR.MINOR.(PATCH+1)-dev.<标签后提交数>.g<短哈希>`，没有可达标签时使用 `0.0.0-dev.<提交总数>.g<短哈希>`。工作区有改动时追加 `.dirty`。例如位于 `v0.2.4` 后两个提交的干净开发构建为 `0.2.5-dev.2.g<短哈希>`。
- **正式版**：`-Mode release` 要求工作区干净，当前 `HEAD` 恰好带有一个 `vMAJOR.MINOR.PATCH` 标签；正式版本号等于去掉前缀 `v` 的标签，例如 `v0.2.5` 对应 `0.2.5`。标签缺失、格式不符、指向其他提交或工作区不干净时构建失败。
- 完整克隆才能看到历史标签；浅克隆请先补齐标签与历史。脱离 Git 的源码压缩包无法推导版本，应先解压到 Git 仓库中构建。

构建脚本生成 `bin\CLaunch-search.exe`，并同时打包 `dist\CLaunch-search-<版本>-win64.zip`。编译时由 `go-winres` 将最终版本号注入 Windows 文件资源（`FileVersion`、`ProductVersion`），同时通过 `-ldflags` 注入 `main.Version` 与 UTC 的 `main.BuildTime`。临时生成的 `rsrc_windows_amd64.syso` 在构建结束后自动删除。`-NoPause` 用于脚本与 CI，构建结束或失败后不等待回车。

开发版与正式版共用同一种直接部署压缩包，解压后将 `CLaunch-search.exe` 放在 `CLaunch.exe` 所在目录即可：

```text
CLaunch-search.exe
LICENSE                        项目许可证全文（GPL-3.0-or-later）
THIRD_PARTY_NOTICES.txt        第三方组件版权与许可声明
CLaunch-search\
├─ Everything3_x64.dll        Everything SDK 3.0.1.12 x64（官方签名版本）
├─ Everything3-LICENSE.txt    Everything SDK 的 MIT 许可文本
├─ pinyin.txt                 仓库维护的拼音源表
└─ pinyin.bin                 构建时从 pinyin.txt 生成的二进制索引
```

压缩包不包含用户配置 `CLaunch-search.ini`、启动统计 `RunLog.ini` 或其他运行数据。仅有 Windows x64 版本，不附带 32 位 DLL。`THIRD_PARTY_NOTICES.txt` 在构建时由仓库内的第三方许可原文汇总生成，随压缩包一同分发。

`fetch-everything3.ps1` 从 `voidtools/everything_sdk3` 官方 Release 获取固定版本 `3.0.1.12` 的发布包，校验 SHA-256 后只提取 x64 DLL，并再次校验 DLL；结果缓存在 `.cache\everything-sdk3`，首次需要联网，之后可离线复用。官方仓库的完整 SDK 包含其他架构，本项目只使用 `Everything3_x64.dll`，第三方许可见 `third_party\everything_sdk3\LICENSE`。

`pinyin.txt` 由仓库维护。每次构建通过 `tools\genpinyin` 调用运行程序共用的 `internal\pinyintable` 编码逻辑生成临时 `pinyin.bin` 并放入压缩包，不在仓库保存生成的二进制文件。运行程序只读取 `CLaunch-search\pinyin.bin`；`pinyin.txt` 仅用于设置页的「重建拼音表」。

运行单元测试：

```powershell
go test -mod=vendor -count=1 ./...
```

## 持续集成与发布

GitHub Actions 工作流位于 `.github/workflows/ci.yml`，在 `windows-latest` 上运行：

- **提交与拉取请求**：每次推送到分支及提交拉取请求时运行测试并构建开发版压缩包。开发版只作为 Actions 构建产物 `CLaunch-search-<版本>-win64.zip` 上传，保持压缩包原样、不二次压缩；不创建 Release，也不更新已有 Release。
- **版本标签**：推送 `vMAJOR.MINOR.PATCH` 标签时校验标签与检出提交、运行测试并构建正式版；随后从 Git 历史生成发布说明，创建或更新 GitHub Release，附带同款的 `CLaunch-search-<版本>-win64.zip` 和发布说明。
- 推送不带 `v` 前缀或格式不规范的标签不会进入发布任务；格式为 `v*` 但不符合三段式版本号的标签会在发布任务中失败。

## 更新记录

GitHub Release 的更新记录由 `tools\gen-release-notes.ps1` 在发布时直接从 Git 历史生成，不维护单独的更新日志文件。取上一个版本标签到当前版本标签之间的非合并提交，按 Conventional Commits 前缀归类为新增功能、修复、性能、文档、CI 等章节，附上两个标签的完整对比链接；仓库尚无上一个版本标签时列出当前版本可达的全部提交。发布说明包含安装步骤、更新记录及相邻版本的完整对比链接，不再附加重复的压缩包下载表，也不生成或上传校验和文件。

## 许可证

Copyright (C) 2026 dsqm。

本项目采用 [GPL-3.0-or-later](LICENSE) 许可证。

## 项目结构

| 路径 | 说明 |
| --- | --- |
| `LICENSE`、`third_party\go\` | GPL-3.0-or-later 项目许可证；Go 运行时与标准库的许可及专利授权文本 |
| `build.bat`、`build.ps1` | 构建入口与 PowerShell 实现；编译程序、生成拼音索引并打包版本化 zip，`build.bat` 仅负责调用 PowerShell 脚本 |
| `fetch-everything3.ps1`、`third_party\everything_sdk3\` | 下载、校验并缓存固定版本 Everything SDK x64 DLL；第三方目录保存官方 MIT 许可文本 |
| `pinyin.txt`、`internal\pinyintable\`、`tools\genpinyin\` | 拼音源表、运行程序与打包工具共用的索引编解码实现、构建期生成工具 |
| `tools\gen-release-notes.ps1` | 在发布时对比相邻版本标签的 Git 提交，生成 Release 安装与更新记录 |
| `.github/workflows/ci.yml` | GitHub Actions 测试、开发版 zip 构建产物与版本标签发布流程 |
| `main.go`、`gui*.go`、`wndproc.go`、`theme.go`、`hover.go`、`fixedno.go`、`icons.go` | 程序入口、主窗口、列表绘制、主题、悬停提示、固定序号与图标处理 |
| `claunch.go`、`config.go`、`paths.go`、`watch.go`、`pinyin.go`、`search.go`、`history.go`、`runlog.go` | CLaunch 配置解析、程序设置与路径探测、拼音索引、搜索排序、历史与启动统计 |
| `everything.go`、`deadlink.go`、`evdeadpick.go`、`evtip.go` | Everything 接口、失效项检测与替代程序选择 |
| `launch.go`、`privilege.go`、`special.go`、`singleinstance.go`、`hotkey.go`、`menu.go` | 程序启动、权限处理、特殊应用启动、单实例、快捷键与菜单 |
| `settings*.go` | 设置对话框各页面、状态管理与写回 |
| `*_test.go` | 各模块的单元测试与回归测试 |
| `winres\` | 应用图标、清单及资源模板；资源中的版本字段在编译时注入 |
| `libs\walk`、`libs\win` | 内置的界面库与 Win32 封装 |
| `libs\govaluate.v3` | 随界面库使用的表达式解析组件 |
| `vendor\` | Go 依赖源码，构建时使用 `-mod=vendor` |

## 第三方组件

项目使用 Go 标准库、`golang.org/x/sys`、`golang.org/x/image` 以及内置的 Walk 界面库等第三方组件，相关版权与许可声明保留在对应目录中。Everything SDK 来自 [`voidtools/everything_sdk3`](https://github.com/voidtools/everything_sdk3) 的官方 `3.0.1.12` 发布包，采用 MIT 许可；其 x64 DLL 由构建脚本按固定来源与校验值获取，仓库保存许可文本并随 zip 附带。界面素材等第三方内容的许可信息见相应目录内的许可文件；程序「关于」页保留 [Icons by icons8.com](https://icons8.com) 署名，并提供 [CLaunch-search 的 GitHub 仓库](https://github.com/dsqm/CLaunch-search)链接与捐赠支持入口。
