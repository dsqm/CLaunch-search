# CLaunch-search

CLaunch-search 是面向 Windows 的 CLaunch 快捷启动搜索扩展。程序与 `CLaunch.exe` 位于同一目录，读取 CLaunch 的按钮配置与图标数据，通过独立的搜索窗口提供即时检索和启动功能，不修改 CLaunch 自身的配置。

## 主要功能

- **快速检索**：按名称、备注、所在页面或子菜单位置检索 CLaunch 按钮。支持英文模糊匹配、驼峰与数字分段缩写、拼音全拼与简拼；拼音表可由用户提供的 `pinyin.txt` 生成，便于接入双拼、五笔等自定义输入方案。
- **结果排序与合并**：综合匹配强度、命中字段、位置与启动次数排序；同一程序在 CLaunch 中存在多个条目时自动合并显示。启动次数可记录、显示，并参与排序。
- **兼容启动**：支持普通程序、文档、文件夹、快捷方式、URL 与协议、UWP/商店应用等按钮类型，兼容 CLaunch 的参数与权限级别设置，并支持连锁启动。
- **死链探测**：检测目标文件、文件夹或 UWP 应用是否仍可用，在列表中标记失效项。启用 Everything 后，可在启动失效项时自动搜索同名程序作为替代。
- **Everything 候补搜索**：本地结果不足时，可调用 Everything 补充文件结果，也支持仅显示 Everything 结果的模式。该功能为可选项，需要本机运行 Everything 1.5 及以上版本，并由用户提供官方 `Everything3_x64.dll`；组件缺失或不可用时自动跳过，不影响本地检索。
- **搜索体验**：提供搜索历史、可选置顶、固定序号、交错行、深色与浅色外观、窗口位置、字体与字号、状态栏与悬停提示等设置。
- **快捷键与右键菜单**：支持窗口内快捷键，用于打开指定序号结果、切换仅 Everything 模式、以管理员或标准用户身份运行、打开父文件夹、复制名称或备注等操作。
- **单实例运行**：重复启动时激活已有窗口，避免创建多个实例。

## 运行与数据目录

构建完成后，将 `bin\CLaunch-search.exe` 放在 `CLaunch.exe` 所在目录运行。程序会生成独立的数据子目录 `CLaunch-search\`，不会在 CLaunch 安装目录中写入其他文件：

```text
<CLaunch 所在目录>\
├─ CLaunch.exe
├─ CLaunch-search.exe
└─ CLaunch-search\
   ├─ CLaunch-search.ini      程序设置、窗口状态、搜索历史与路径缓存
   ├─ RunLog.ini              启动次数统计
   ├─ pinyin.txt              可选：拼音映射源表，由用户准备
   ├─ pinyin.bin              可选：执行「重建拼音表」后生成的索引
   └─ Everything3_x64.dll     可选：启用 Everything 搜索时由用户准备
```

首次运行会自动创建配置并探测 CLaunch 数据文件。设置可在程序内修改，也可直接编辑 `CLaunch-search.ini`。`pinyin.txt` 与 `Everything3_x64.dll` 不随仓库提供，需要时放入数据目录；放入 `pinyin.txt` 后，在设置页执行「重建拼音表」即可生成 `pinyin.bin`。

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
- 首次生成资源需要联网获取 `go-winres`（版本由构建脚本固定）。

在项目根目录双击或运行 `build.bat`：

```powershell
.\build.bat
```

交互模式如下：

- 直接回车：构建测试版，版本号形如 `1.2.3-dev.20260101.1200`，不修改本地基准版本。
- 输入 `r`：构建正式版，可选择递增主版本、次版本、修订号或不递增，确认后写回本地 `VERSION` 并编译。

构建脚本也可非交互调用：

```powershell
.\build.bat -Mode dev -BaseVersion 1.2.3 -NoPause
.\build.bat -Mode release -Bump patch -Yes -NoPause
```

构建产物为 `bin\CLaunch-search.exe`。基准版本保存在本地忽略文件 `VERSION` 中，不入库，也不写入资源模板；全新克隆未指定 `-BaseVersion` 且没有本地 `VERSION` 时，从 `0.0.0` 开始。编译时由 `go-winres` 将最终版本号注入 Windows 文件资源（`FileVersion`、`ProductVersion`），同时通过 `-ldflags` 注入 `main.Version` 与 `main.BuildTime`。临时生成的 `rsrc_windows_amd64.syso` 在构建结束后自动删除。

运行单元测试：

```powershell
go test ./...
```

## 项目结构

| 路径 | 说明 |
| --- | --- |
| `build.bat`、`build.ps1` | 构建入口与 PowerShell 实现；`build.bat` 仅负责调用 PowerShell 脚本 |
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

项目使用 Go 标准库、`golang.org/x/sys`、`golang.org/x/image` 以及内置的 Walk 界面库等第三方组件，相关版权与许可声明保留在对应目录中。可选的 `Everything3_x64.dll` 不随仓库提供，相关权利归其权利人所有；界面素材等第三方内容的署名见程序「关于」页及相应目录内的许可文件。
