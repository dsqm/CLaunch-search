#requires -Version 5.1
<#
.SYNOPSIS
    CLaunch-search 编译脚本。

.DESCRIPTION
    由 build.bat 调用，也可直接运行。交互方式：
      回车 = 测试版（版本号 = 基准版本-dev.yyyyMMdd.HHmm，不回写 VERSION）
      r    = 正式版（选择递增方式并二次确认，回写本地 VERSION）

    基准版本只保存在本机 VERSION 文件（不入库，也不写入 winres.json）。
    无论测试版还是正式版，版本号都在编译时注入：
      - go-winres 生成资源对象时注入 FileVersion / ProductVersion
      - go build 通过 -ldflags 注入 main.Version / main.BuildTime
    生成的 rsrc_windows_amd64.syso 只是中间产物，编译结束后自动删除。

.PARAMETER Mode
    ask（默认，交互询问）、dev（测试版）或 release（正式版）。

.PARAMETER Bump
    正式版递增方式：patch、minor、major 或 none。未指定时交互询问。

.PARAMETER BaseVersion
    指定本次使用的基准版本（MAJOR.MINOR.PATCH），优先于本地 VERSION 文件。
    未指定且本地没有 VERSION 时从 0.0.0 开始。

.PARAMETER Yes
    正式版跳过最终确认。

.PARAMETER NoPause
    结束或出错后不等待回车（适合脚本/CI 调用）。

.EXAMPLE
    .\build.bat
    .\build.bat -Mode release -Bump patch -Yes -NoPause
    .\build.bat -Mode dev -BaseVersion 1.2.3 -NoPause
#>
[CmdletBinding()]
param(
    [ValidateSet('ask', 'dev', 'release')]
    [string]$Mode = 'ask',

    [ValidateSet('patch', 'minor', 'major', 'none')]
    [string]$Bump,

    [string]$BaseVersion,

    [switch]$Yes,

    [switch]$NoPause
)

$ErrorActionPreference = 'Stop'

$BaseVersionSpecified = $PSBoundParameters.ContainsKey('BaseVersion')
$BumpSpecified = $PSBoundParameters.ContainsKey('Bump')

$Root = $PSScriptRoot
$VersionFile = Join-Path $Root 'VERSION'
$OutDir = Join-Path $Root 'bin'
$OutExe = Join-Path $OutDir 'CLaunch-search.exe'
$SysoFile = Join-Path $Root 'rsrc_windows_amd64.syso'
$GoWinResModule = 'github.com/tc-hib/go-winres@v0.3.3'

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

function ConvertTo-VersionParts {
    param([Parameter(Mandatory = $true)][AllowEmptyString()][string]$Text)

    $trimmed = $Text.Trim()
    $match = [regex]::Match($trimmed, '^(\d+)\.(\d+)\.(\d+)$')
    if (-not $match.Success) {
        throw "VERSION 格式应为 MAJOR.MINOR.PATCH（三段数字），当前：$trimmed"
    }

    $parts = New-Object 'int[]' 3
    for ($i = 0; $i -lt 3; $i++) {
        $value = 0
        if (-not [int]::TryParse($match.Groups[$i + 1].Value, [ref]$value)) {
            throw "VERSION 中的数字过大：$trimmed"
        }
        $parts[$i] = $value
    }
    return ,$parts
}

function Get-BumpedVersion {
    param(
        [Parameter(Mandatory = $true)][int[]]$Parts,
        [Parameter(Mandatory = $true)][string]$Kind
    )

    $major = $Parts[0]
    $minor = $Parts[1]
    $patch = $Parts[2]
    switch ($Kind) {
        'patch' { return "$major.$minor.$($patch + 1)" }
        'minor' { return "$major.$($minor + 1).0" }
        'major' { return "$($major + 1).0.0" }
        'none'  { return "$major.$minor.$patch" }
    }
    throw "不支持的递增方式：$Kind"
}

function Invoke-CLaunchBuild {
    $now = Get-Date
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

    # 基准版本只从本机读取：命令行参数优先，其次是未入库的本地 VERSION。
    if ($BaseVersionSpecified) {
        $baseText = $BaseVersion
        $baseSource = '参数 -BaseVersion'
    } elseif (Test-Path -LiteralPath $VersionFile -PathType Leaf) {
        $baseText = [IO.File]::ReadAllText($VersionFile, [Text.Encoding]::UTF8)
        $baseSource = '本地 VERSION（不入库）'
    } else {
        $baseText = '0.0.0'
        $baseSource = '默认值（本地没有 VERSION）'
    }
    [int[]]$baseParts = ConvertTo-VersionParts -Text $baseText
    $baseVersion = '{0}.{1}.{2}' -f $baseParts[0], $baseParts[1], $baseParts[2]
    Write-Host ''
    Write-Host ("当前基准版本：{0}（来源：{1}）" -f $baseVersion, $baseSource)

    $effectiveMode = $Mode
    if ($effectiveMode -eq 'ask') {
        $choice = Read-Host '回车=测试版  r=正式版'
        if ($null -ne $choice -and $choice.Trim() -match '^[rR]$') {
            $effectiveMode = 'release'
        } else {
            $effectiveMode = 'dev'
        }
    }

    if ($effectiveMode -eq 'release') {
        $bumpKind = $Bump
        if (-not $BumpSpecified) {
            Write-Host ''
            Write-Host '正式版递增方式：'
            Write-Host ("  [1] patch → {0}.{1}.{2}   (回车默认)" -f $baseParts[0], $baseParts[1], ($baseParts[2] + 1))
            Write-Host ("  [2] minor → {0}.{1}.0" -f $baseParts[0], ($baseParts[1] + 1))
            Write-Host ("  [3] major → {0}.0.0" -f ($baseParts[0] + 1))
            Write-Host ("  [4] 不递增，用当前 {0}" -f $baseVersion)
            $bumpChoice = Read-Host '选择'
            if ([string]::IsNullOrWhiteSpace($bumpChoice)) {
                $bumpChoice = '1'
            }
            switch ($bumpChoice.Trim().ToLowerInvariant()) {
                '1' { $bumpKind = 'patch' }
                'patch' { $bumpKind = 'patch' }
                '2' { $bumpKind = 'minor' }
                'minor' { $bumpKind = 'minor' }
                '3' { $bumpKind = 'major' }
                'major' { $bumpKind = 'major' }
                '4' { $bumpKind = 'none' }
                'none' { $bumpKind = 'none' }
                default { throw "无效选择：$bumpChoice" }
            }
        }
        $newVersion = Get-BumpedVersion -Parts $baseParts -Kind $bumpKind

        if (-not $Yes) {
            $confirm = Read-Host ("`n将 VERSION 改为 {0} 并编译正式版？(回车确认)" -f $newVersion)
            if ($null -eq $confirm) {
                $confirm = ''
            }
            $confirm = $confirm.Trim().ToLowerInvariant()
            if ($confirm -ne '' -and $confirm -ne 'y' -and $confirm -ne 'yes') {
                Write-Host '[取消] 已取消，未编译。'
                return
            }
        }

        # VERSION 是本地忽略文件，不入库；仅正式版递增后回写。
        [IO.File]::WriteAllText($VersionFile, ($newVersion + "`n"), (New-Object System.Text.UTF8Encoding($false)))
        Write-Host ("[VERSION] 已写回本地文件：{0}（该文件不入库）" -f $VersionFile)
        $finalVersion = $newVersion
        Write-Host ("[正式版] 版本号：{0}" -f $finalVersion)
    } else {
        $datePart = $now.ToString('yyyyMMdd', $culture)
        $hmPart = $now.ToString('HHmm', $culture)
        $finalVersion = '{0}-dev.{1}.{2}' -f $baseVersion, $datePart, $hmPart
        Write-Host ("[测试版] 版本号：{0}" -f $finalVersion)
    }
    $buildTime = $now.ToString('yyyy-MM-ddTHH:mm:ss', $culture)

    $ldflags = '-H windowsgui -s -w -X main.Version={0} -X main.BuildTime={1}' -f $finalVersion, $buildTime
    if (-not (Test-Path -LiteralPath $OutDir -PathType Container)) {
        [void](New-Item -ItemType Directory -Path $OutDir -Force)
    }
    if (Test-Path -LiteralPath $SysoFile) {
        Remove-Item -LiteralPath $SysoFile -Force
    }

    try {
        Write-Host ''
        Write-Host '[1/2] 生成资源 (manifest + 图标 + 版本信息) ...'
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
        Write-Host ("[2/2] 编译 {0} (windowsgui, 用 vendor) ..." -f $OutExe)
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
    Write-Host ("完成！已生成 {0}" -f $OutExe)
    Write-Host ("  版本号：{0}" -f $finalVersion)
    Write-Host ("  构建时间：{0}" -f $buildTime)
    Write-Host '  用法：把 bin\CLaunch-search.exe 放进 CLaunch.exe 所在目录双击运行。'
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
