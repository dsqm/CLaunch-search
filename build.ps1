#requires -Version 5.1
<#
.SYNOPSIS
    CLaunch-search 编译脚本。

.DESCRIPTION
    版本号由 Git 标签推导，构建过程不修改任何版本文件：
      - release：当前提交必须干净，并且恰好带有一个 vMAJOR.MINOR.PATCH 标签；
      - dev：当前提交是干净且带版本标签的提交时沿用标签版本；否则以最近可达的
        版本标签为基准，下一个修订号加 -dev.<标签后提交数>.g<短哈希>。
        没有可达版本标签时使用 0.0.0-dev.<提交总数>.g<短哈希>；工作区有改动时
        追加 .dirty。
    最终版本同时写入 Windows 文件资源与 main.Version。

.PARAMETER Mode
    dev（默认）构建开发版；release 构建正式版。

.PARAMETER NoPause
    结束或出错后不等待回车，供脚本与 CI 使用。

.EXAMPLE
    .\build.bat
    .\build.bat -Mode dev -NoPause
    .\build.bat -Mode release -NoPause
#>
[CmdletBinding()]
param(
    [ValidateSet('dev', 'release')]
    [string]$Mode = 'dev',

    [switch]$NoPause
)

$ErrorActionPreference = 'Stop'

$Root = $PSScriptRoot
$OutDir = Join-Path $Root 'bin'
$OutExe = Join-Path $OutDir 'CLaunch-search.exe'
$DistDir = Join-Path $Root 'dist'
$PinyinSource = Join-Path $Root 'pinyin.txt'
$SdkFetcher = Join-Path $Root 'fetch-everything3.ps1'
$SysoFile = Join-Path $Root 'rsrc_windows_amd64.syso'
$GoWinResModule = 'github.com/tc-hib/go-winres@v0.3.3'
$VersionTagPattern = '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
$script:GitExe = $null

function Wait-BeforeExit {
    if (-not $NoPause) {
        Write-Host ''
        try {
            [void](Read-Host '按回车退出...')
        } catch {
            # 没有交互输入（如重定向）时直接退出。
        }
    }
}

function Invoke-Git {
    param([Parameter(Mandatory = $true)][string[]]$Arguments)

    $output = & $script:GitExe -C $Root @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "Git 命令失败：git $($Arguments -join ' ')"
    }
    return @($output)
}

function Convert-TagToVersionInfo {
    param([string]$Tag)

    $text = $Tag.Trim()
    if ($text -notmatch $VersionTagPattern) {
        return $null
    }
    return [pscustomobject]@{
        Tag   = $text
        Major = [int]$Matches[1]
        Minor = [int]$Matches[2]
        Patch = [int]$Matches[3]
    }
}

function Get-VersionTagInfo {
    param([Parameter(Mandatory = $true)][string[]]$GitArguments)

    $tags = @()
    foreach ($line in @(Invoke-Git -Arguments $GitArguments)) {
        $info = Convert-TagToVersionInfo -Tag ([string]$line)
        if ($null -ne $info) {
            $tags += $info
        }
    }
    return @($tags)
}

function Get-VersionInfo {
    $inside = @(Invoke-Git -Arguments @('rev-parse', '--is-inside-work-tree'))
    if ($inside.Count -eq 0 -or ([string]$inside[0]).Trim() -ne 'true') {
        throw '构建版本需要 Git 仓库及其标签；请在完整克隆的项目目录中运行构建脚本。'
    }

    $head = ([string](@(Invoke-Git -Arguments @('rev-parse', 'HEAD')))[0]).Trim()
    $short = ([string](@(Invoke-Git -Arguments @('rev-parse', '--short=7', 'HEAD')))[0]).Trim()
    $statusLines = @(Invoke-Git -Arguments @('status', '--porcelain', '--untracked-files=normal'))
    $dirty = $statusLines.Count -gt 0

    $headTags = @(Get-VersionTagInfo -GitArguments @('tag', '--list', 'v*', '--points-at', 'HEAD'))
    $headTags = @($headTags | Sort-Object -Descending -Property Major, Minor, Patch)

    $reachableTags = @(Get-VersionTagInfo -GitArguments @('tag', '--list', 'v*', '--merged', 'HEAD'))
    $reachableTags = @($reachableTags | Sort-Object -Descending -Property Major, Minor, Patch)
    $latestTag = $null
    if ($reachableTags.Count -gt 0) {
        $latestTag = $reachableTags[0]
    }

    $distance = 0
    if ($null -ne $latestTag) {
        $distance = [int](([string](@(Invoke-Git -Arguments @('rev-list', '--count', ($latestTag.Tag + '..HEAD'))))[0]).Trim())
    }

    if ($Mode -eq 'release') {
        if ($headTags.Count -eq 0) {
            throw '当前提交没有 vMAJOR.MINOR.PATCH 形式的版本标签，不能构建正式版。'
        }
        if ($headTags.Count -gt 1) {
            throw ("当前提交带有多个版本标签（{0}），无法确定正式版本号。" -f (($headTags | ForEach-Object { $_.Tag }) -join '、'))
        }
        if ($dirty) {
            throw '工作区存在未提交改动或未跟踪文件，不能构建正式版。'
        }

        $tagInfo = $headTags[0]
        $finalVersion = '{0}.{1}.{2}' -f $tagInfo.Major, $tagInfo.Minor, $tagInfo.Patch
        return [pscustomobject]@{
            Head         = $head
            Short        = $short
            Dirty        = $dirty
            LatestTag    = $latestTag
            Distance     = $distance
            FinalVersion = $finalVersion
        }
    }

    $dirtySuffix = ''
    if ($dirty) {
        $dirtySuffix = '.dirty'
    }

    if ($null -eq $latestTag) {
        $commitCount = [int](([string](@(Invoke-Git -Arguments @('rev-list', '--count', 'HEAD')))[0]).Trim())
        $finalVersion = '0.0.0-dev.{0}.g{1}{2}' -f $commitCount, $short, $dirtySuffix
    } elseif ($distance -eq 0 -and -not $dirty) {
        $finalVersion = '{0}.{1}.{2}' -f $latestTag.Major, $latestTag.Minor, $latestTag.Patch
    } else {
        $finalVersion = '{0}.{1}.{2}-dev.{3}.g{4}{5}' -f $latestTag.Major, $latestTag.Minor, ($latestTag.Patch + 1), $distance, $short, $dirtySuffix
    }

    return [pscustomobject]@{
        Head         = $head
        Short        = $short
        Dirty        = $dirty
        LatestTag    = $latestTag
        Distance     = $distance
        FinalVersion = $finalVersion
    }
}

function New-ReleasePackage {
    param(
        [Parameter(Mandatory = $true)][string]$Version,
        [Parameter(Mandatory = $true)][string]$GoExe,
        [Parameter(Mandatory = $true)][string]$SdkDll,
        [Parameter(Mandatory = $true)][string]$SdkLicense
    )

    $noticeSections = @(
        @{ Name = 'Walk (libs/walk)'; Files = @('libs\walk\LICENSE', 'libs\walk\AUTHORS') },
        @{ Name = 'win (libs/win)'; Files = @('libs\win\LICENSE', 'libs\win\AUTHORS') },
        @{ Name = 'govaluate.v3 (libs/govaluate.v3)'; Files = @('libs\govaluate.v3\LICENSE') },
        @{ Name = 'golang.org/x/sys (vendor/golang.org/x/sys)'; Files = @('vendor\golang.org\x\sys\LICENSE', 'vendor\golang.org\x\sys\PATENTS') },
        @{ Name = 'golang.org/x/image (vendor/golang.org/x/image)'; Files = @('vendor\golang.org\x\image\LICENSE', 'vendor\golang.org\x\image\PATENTS') },
        @{ Name = 'Go runtime and standard library'; Files = @('third_party\go\LICENSE', 'third_party\go\PATENTS') },
        @{ Name = 'Everything SDK 3.0.1.12 (third_party/everything_sdk3)'; Files = @('third_party\everything_sdk3\LICENSE') }
    )

    foreach ($required in @($OutExe, $PinyinSource, $SdkDll, $SdkLicense, (Join-Path $Root 'LICENSE'))) {
        if (-not (Test-Path -LiteralPath $required -PathType Leaf)) {
            throw "打包缺少必要文件：$required"
        }
    }
    foreach ($section in $noticeSections) {
        foreach ($relative in $section.Files) {
            $source = Join-Path $Root $relative
            if (-not (Test-Path -LiteralPath $source -PathType Leaf)) {
                throw "打包缺少第三方许可声明源文件：$source"
            }
        }
    }

    if (-not (Test-Path -LiteralPath $DistDir -PathType Container)) {
        [void](New-Item -ItemType Directory -Path $DistDir -Force)
    }
    $zipName = "CLaunch-search-$Version-win64.zip"
    $zipPath = Join-Path $DistDir $zipName
    $stage = Join-Path $DistDir ('.stage-' + [Guid]::NewGuid().ToString('N'))
    $dataStage = Join-Path $stage 'CLaunch-search'

    try {
        [void](New-Item -ItemType Directory -Path $dataStage -Force)
        Copy-Item -LiteralPath $OutExe -Destination (Join-Path $stage 'CLaunch-search.exe')
        Copy-Item -LiteralPath $SdkDll -Destination (Join-Path $dataStage 'Everything3_x64.dll')
        Copy-Item -LiteralPath $SdkLicense -Destination (Join-Path $dataStage 'Everything3-LICENSE.txt')
        Copy-Item -LiteralPath $PinyinSource -Destination (Join-Path $dataStage 'pinyin.txt')
        Copy-Item -LiteralPath (Join-Path $Root 'LICENSE') -Destination (Join-Path $stage 'LICENSE')

        $noticeBuilder = New-Object System.Text.StringBuilder
        [void]$noticeBuilder.AppendLine('CLaunch-search')
        [void]$noticeBuilder.AppendLine('Copyright (C) 2026 dsqm')
        [void]$noticeBuilder.AppendLine('Licensed under the GNU General Public License, version 3 or later (GPL-3.0-or-later).')
        [void]$noticeBuilder.AppendLine('The full license text is provided in LICENSE alongside this file.')
        [void]$noticeBuilder.AppendLine('')
        [void]$noticeBuilder.AppendLine('This file contains the copyright and license notices for third-party components distributed with the program.')
        foreach ($section in $noticeSections) {
            [void]$noticeBuilder.AppendLine('')
            [void]$noticeBuilder.AppendLine(('=' * 72))
            [void]$noticeBuilder.AppendLine($section.Name)
            [void]$noticeBuilder.AppendLine(('=' * 72))
            foreach ($relative in $section.Files) {
                $content = [IO.File]::ReadAllText((Join-Path $Root $relative), (New-Object System.Text.UTF8Encoding($false)))
                [void]$noticeBuilder.AppendLine('')
                [void]$noticeBuilder.AppendLine(('--- {0} ---' -f $relative))
                [void]$noticeBuilder.AppendLine($content.TrimEnd())
            }
        }
        [IO.File]::WriteAllText(
            (Join-Path $stage 'THIRD_PARTY_NOTICES.txt'),
            $noticeBuilder.ToString(),
            (New-Object System.Text.UTF8Encoding($false))
        )

        $pinyinBin = Join-Path $dataStage 'pinyin.bin'
        $genArgs = @('run', '-mod=vendor', './tools/genpinyin', '-input', $PinyinSource, '-output', $pinyinBin)
        & $GoExe @genArgs
        if ($LASTEXITCODE -ne 0) {
            throw '生成拼音索引失败。'
        }
        if (-not (Test-Path -LiteralPath $pinyinBin -PathType Leaf)) {
            throw '拼音索引未生成。'
        }

        if (Test-Path -LiteralPath $zipPath) {
            Remove-Item -LiteralPath $zipPath -Force
        }
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        [IO.Compression.ZipFile]::CreateFromDirectory(
            $stage,
            $zipPath,
            [IO.Compression.CompressionLevel]::Optimal,
            $false
        )
    } finally {
        if (Test-Path -LiteralPath $stage) {
            Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue
        }
    }

    return [pscustomobject]@{
        Name = $zipName
        Path = $zipPath
    }
}

function Invoke-CLaunchBuild {
    $culture = [Globalization.CultureInfo]::InvariantCulture

    Write-Host ('=' * 48)
    Write-Host '  CLaunch-search 编译脚本'
    Write-Host ('=' * 48)

    $goCommand = Get-Command go -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($null -eq $goCommand) {
        throw '未找到 go 命令，请先安装 Go 并加入 PATH。'
    }
    & $goCommand.Source version
    if ($LASTEXITCODE -ne 0) {
        throw 'go 命令无法正常运行。'
    }

    $gitCommand = Get-Command git -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($null -eq $gitCommand) {
        throw '未找到 git 命令，请先安装 Git 并加入 PATH；版本号由 Git 标签推导。'
    }
    $script:GitExe = $gitCommand.Source

    $info = Get-VersionInfo
    $finalVersion = $info.FinalVersion
    $buildTime = [DateTime]::UtcNow.ToString('yyyy-MM-ddTHH:mm:ssZ', $culture)

    Write-Host ''
    Write-Host ("构建模式：{0}" -f $Mode)
    Write-Host ("Git HEAD：{0}{1}" -f $info.Short, $(if ($info.Dirty) { '（工作区有改动）' } else { '' }))
    if ($null -ne $info.LatestTag) {
        Write-Host ("最近可达版本标签：{0}（之后 {1} 个提交）" -f $info.LatestTag.Tag, $info.Distance)
    } else {
        Write-Host '最近可达版本标签：无'
    }
    if ($Mode -eq 'release') {
        Write-Host ("[正式版] 版本号：{0}" -f $finalVersion)
    } else {
        Write-Host ("[开发版] 版本号：{0}" -f $finalVersion)
    }

    $sdk = & $SdkFetcher
    if ($null -eq $sdk -or -not (Test-Path -LiteralPath ([string]$sdk.DllPath) -PathType Leaf)) {
        throw '未能取得 Everything SDK x64 DLL。'
    }

    $ldflags = '-H windowsgui -s -w -X main.Version={0} -X main.BuildTime={1}' -f $finalVersion, $buildTime
    if (-not (Test-Path -LiteralPath $OutDir -PathType Container)) {
        [void](New-Item -ItemType Directory -Path $OutDir -Force)
    }
    if (Test-Path -LiteralPath $SysoFile) {
        Remove-Item -LiteralPath $SysoFile -Force
    }

    try {
        Write-Host ''
        Write-Host '[1/3] 生成资源 (manifest + 图标 + 版本信息) ...'
        $winresArgs = @(
            'run', $GoWinResModule, 'make', '--arch', 'amd64',
            '--file-version', $finalVersion,
            '--product-version', $finalVersion
        )
        & $goCommand.Source @winresArgs
        if ($LASTEXITCODE -ne 0) {
            throw '资源生成失败（首次使用需要联网下载 go-winres）。'
        }
        if (-not (Test-Path -LiteralPath $SysoFile -PathType Leaf)) {
            throw "资源生成后未找到 $SysoFile。"
        }
        Write-Host ("[资源] FileVersion / ProductVersion = {0}" -f $finalVersion)

        Write-Host ''
        Write-Host ("[2/3] 编译 {0} (windowsgui, 用 vendor) ..." -f $OutExe)
        $goBuildArgs = @('build', '-mod=vendor', '-ldflags', $ldflags, '-o', $OutExe, '.')
        & $goCommand.Source @goBuildArgs
        if ($LASTEXITCODE -ne 0) {
            throw '编译出错，请查看上方错误信息。'
        }
    } finally {
        # 资源对象仅是本次编译的中间产物，版本已嵌入 exe，不留在工作区。
        if (Test-Path -LiteralPath $SysoFile) {
            Remove-Item -LiteralPath $SysoFile -Force -ErrorAction SilentlyContinue
        }
    }

    Write-Host ''
    Write-Host '[3/3] 生成部署压缩包 (可执行文件、Everything SDK x64 与拼音表) ...'
    $package = New-ReleasePackage -Version $finalVersion -GoExe $goCommand.Source -SdkDll ([string]$sdk.DllPath) -SdkLicense ([string]$sdk.LicensePath)
    $zipInfo = Get-Item -LiteralPath $package.Path

    Write-Host ''
    Write-Host ("完成！已生成 {0}" -f $OutExe)
    Write-Host ("  压缩包：{0}（{1:N0} 字节）" -f $package.Path, $zipInfo.Length)
    Write-Host ("  版本号：{0}" -f $finalVersion)
    Write-Host ("  构建时间（UTC）：{0}" -f $buildTime)
    Write-Host '  用法：将压缩包解压到 CLaunch.exe 所在目录后运行 CLaunch-search.exe。'
}

$exitCode = 0
Push-Location -LiteralPath $Root
try {
    Invoke-CLaunchBuild
} catch {
    Write-Host ''
    Write-Host ("[失败] " + $_.Exception.Message) -ForegroundColor Red
    $exitCode = 1
} finally {
    Pop-Location
}
Wait-BeforeExit
exit $exitCode
