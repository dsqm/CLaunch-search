# 从 Git 历史生成 GitHub Release 说明（下载、安装与更新记录）。
#
# 更新记录取上一个版本标签到本次标签之间的提交，按 Conventional Commits
# 前缀分组。仓库没有上一个版本标签时列出本次标签可达的全部提交。
# 不维护单独的更新日志文件。
#
# 用法：
#   .\tools\gen-release-notes.ps1 -Tag v0.2.5 -Repo dsqm/CLaunch-search -OutFile dist\release-notes.md

[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$Tag,
    [string]$Repo = '',
    [Parameter(Mandatory = $true)][string]$OutFile
)

$ErrorActionPreference = 'Stop'

# PowerShell 7.4+ 可能把原生命令的非零退出码当异常；这里按退出码处理
# “没有上一个标签”等正常分支。
if (Test-Path variable:PSNativeCommandUseErrorActionPreference) {
    $PSNativeCommandUseErrorActionPreference = $false
}

# Windows PowerShell 5.1 默认按控制台代码页解码原生命令输出，中文提交信息会乱码。
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8

if ($Tag -notmatch '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$') {
    throw "版本标签格式应为 vMAJOR.MINOR.PATCH：$Tag"
}

$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    $previous = ''
    $lineage = @(& git rev-list --parents -n 1 $Tag)
    if ($LASTEXITCODE -ne 0 -or $lineage.Count -eq 0) {
        throw "无法读取版本标签的提交关系：$Tag"
    }
    $commits = ([string]$lineage[0]).Trim() -split '\s+'
    if ($commits.Count -gt 1) {
        $parent = $commits[1]
        $candidates = @(& git tag --merged $parent --list 'v*' --sort=-version:refname)
        if ($LASTEXITCODE -ne 0) {
            throw "无法读取 $Tag 之前的版本标签。"
        }
        foreach ($candidate in $candidates) {
            $text = ([string]$candidate).Trim()
            if ($text -match '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$') {
                $previous = $text
                break
            }
        }
    }

    $range = if ($previous) { "$previous..$Tag" } else { $Tag }
    $subjects = @(& git log --no-merges --pretty=format:%s $range)
    if ($LASTEXITCODE -ne 0) {
        throw "git log 失败：$range"
    }

    $order = @('feat', 'fix', 'perf', 'refactor', 'docs', 'style', 'build', 'ci', 'chore', 'test', 'other')
    $titles = @{
        feat = '新功能'; fix = '修复'; perf = '性能'; refactor = '重构'; docs = '文档'
        style = '样式'; build = '构建'; ci = 'CI'; chore = '杂项'; test = '测试'; other = '其他'
    }

    $buckets = @{}
    foreach ($subject in $subjects) {
        $line = "$subject".Trim()
        if (-not $line) {
            continue
        }

        $match = [regex]::Match($line, '^(?<type>[A-Za-z]+)(\([^)]*\))?!?:\s*(?<text>.+)$')
        if ($match.Success) {
            $type = $match.Groups['type'].Value.ToLowerInvariant()
            $text = $match.Groups['text'].Value
        } else {
            $type = 'other'
            $text = $line
        }
        if (-not $titles.ContainsKey($type)) {
            $type = 'other'
        }

        if (-not $buckets.ContainsKey($type)) {
            $buckets[$type] = New-Object System.Collections.Generic.List[string]
        }
        $buckets[$type].Add($text)
    }

    $version = $Tag.Substring(1)
    $sb = New-Object System.Text.StringBuilder
    [void]$sb.AppendLine('## 下载')
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('| 包 | 内容 |')
    [void]$sb.AppendLine('| --- | --- |')
    [void]$sb.AppendLine("| ``CLaunch-search-$version-win64.zip`` | ``CLaunch-search.exe`` + ``CLaunch-search\`` 数据目录，内含 Everything SDK 3.0.1.12 x64、拼音源表与索引 |")
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('## 安装')
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('- 解压到 `CLaunch.exe` 所在目录，确认 `CLaunch-search.exe` 与 `CLaunch.exe` 同级后运行。')
    [void]$sb.AppendLine('- Everything 功能需要本机运行 Everything 1.5 及以上版本；缺失或不可用时不影响本地检索。')
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('## 更新记录')
    [void]$sb.AppendLine('')
    if ($previous) {
        [void]$sb.AppendLine("自 ``$previous`` 以来的提交：")
    } else {
        [void]$sb.AppendLine('仓库首个版本，包含全部提交：')
    }
    [void]$sb.AppendLine('')

    $any = $false
    foreach ($type in $order) {
        if (-not $buckets.ContainsKey($type)) {
            continue
        }
        $any = $true
        [void]$sb.AppendLine("### $($titles[$type])")
        foreach ($text in $buckets[$type]) {
            [void]$sb.AppendLine("- $text")
        }
        [void]$sb.AppendLine('')
    }
    if (-not $any) {
        [void]$sb.AppendLine('本次发布没有新的提交。')
        [void]$sb.AppendLine('')
    }

    if ($previous -and $Repo) {
        [void]$sb.AppendLine("完整对比：https://github.com/$Repo/compare/$previous...$Tag")
    }

    $notes = $sb.ToString()
    $outputPath = if ([IO.Path]::IsPathRooted($OutFile)) { $OutFile } else { Join-Path $root $OutFile }
    $parent = Split-Path -Parent $outputPath
    if (-not [string]::IsNullOrEmpty($parent) -and -not (Test-Path -LiteralPath $parent -PathType Container)) {
        [void](New-Item -ItemType Directory -Path $parent -Force)
    }
    [IO.File]::WriteAllText($outputPath, $notes, (New-Object System.Text.UTF8Encoding($false)))
    Write-Output $notes
} finally {
    Pop-Location
}
