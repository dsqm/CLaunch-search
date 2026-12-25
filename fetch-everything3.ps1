#requires -Version 5.1
<#
.SYNOPSIS
    获取固定版本的 Everything SDK x64 DLL。

.DESCRIPTION
    从 voidtools/everything_sdk3 官方 GitHub Release 下载固定版本的 SDK 压缩包，
    校验整个发布包的 SHA-256 后只提取 Everything3_x64.dll，并再次校验 DLL。
    下载包与提取结果缓存在 .cache/everything-sdk3（不入库）；缓存命中时不联网。
    第三方组件的 MIT 许可文本随仓库保存在 third_party/everything_sdk3/LICENSE。

.PARAMETER CacheDir
    可选缓存目录，默认为项目根目录下的 .cache\everything-sdk3。
#>
[CmdletBinding()]
param(
    [string]$CacheDir
)

$ErrorActionPreference = 'Stop'

$SdkVersion = '3.0.1.12'
$SdkArchiveUrl = 'https://github.com/voidtools/everything_sdk3/releases/download/3.0.1.12/Everything-SDK-3.0.1.12.zip'
$SdkArchiveSha256 = 'd35ed05f339d82b9e7add43fda82efc497ee5b09818b8fe0152fd90737b614fc'
$DllFileName = 'Everything3_x64.dll'
$DllSha256 = '450faf011103c7dce6049fdb7c8851e26578ac5d3a404a02e759529939d6f289'

function Get-Sha256Lower {
    param([Parameter(Mandatory = $true)][string]$Path)

    $sha = [Security.Cryptography.SHA256]::Create()
    $stream = [IO.File]::OpenRead($Path)
    try {
        $digest = $sha.ComputeHash($stream)
        return [BitConverter]::ToString($digest).Replace('-', '').ToLowerInvariant()
    } finally {
        $stream.Dispose()
        $sha.Dispose()
    }
}

if ([string]::IsNullOrWhiteSpace($CacheDir)) {
    $CacheDir = Join-Path $PSScriptRoot '.cache\everything-sdk3'
}
$cacheRoot = [IO.Path]::GetFullPath($CacheDir)
$versionDir = Join-Path $cacheRoot $SdkVersion
$cachedDll = Join-Path $versionDir $DllFileName
$archivePath = Join-Path $cacheRoot ("Everything-SDK-$SdkVersion.zip")
$licensePath = Join-Path $PSScriptRoot 'third_party\everything_sdk3\LICENSE'

if (-not (Test-Path -LiteralPath $licensePath -PathType Leaf)) {
    throw "缺少 Everything SDK 许可文本：$licensePath"
}

if (Test-Path -LiteralPath $cachedDll -PathType Leaf) {
    if ((Get-Sha256Lower -Path $cachedDll) -eq $DllSha256) {
        Write-Host ("[SDK] 使用缓存：Everything SDK {0} x64" -f $SdkVersion)
        return [pscustomobject]@{
            Version     = $SdkVersion
            DllPath     = $cachedDll
            Sha256      = $DllSha256
            LicensePath = $licensePath
        }
    }
    Remove-Item -LiteralPath $cachedDll -Force
}

if (-not (Test-Path -LiteralPath $cacheRoot -PathType Container)) {
    [void](New-Item -ItemType Directory -Path $cacheRoot -Force)
}

$archiveValid = $false
if (Test-Path -LiteralPath $archivePath -PathType Leaf) {
    $archiveValid = ((Get-Sha256Lower -Path $archivePath) -eq $SdkArchiveSha256)
    if (-not $archiveValid) {
        Remove-Item -LiteralPath $archivePath -Force
    }
}

if (-not $archiveValid) {
    Write-Host ("[SDK] 下载官方 Everything SDK {0} ..." -f $SdkVersion)
    if (-not (Test-Path -LiteralPath $cacheRoot -PathType Container)) {
        [void](New-Item -ItemType Directory -Path $cacheRoot -Force)
    }
    $downloadPath = $archivePath + '.download'
    if (Test-Path -LiteralPath $downloadPath) {
        Remove-Item -LiteralPath $downloadPath -Force
    }

    $client = $null
    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
        $client = New-Object Net.WebClient
        $client.Headers.Add('User-Agent', 'CLaunch-search-build')
        $client.DownloadFile($SdkArchiveUrl, $downloadPath)
    } finally {
        if ($null -ne $client) {
            $client.Dispose()
        }
    }

    $actualArchiveHash = Get-Sha256Lower -Path $downloadPath
    if ($actualArchiveHash -ne $SdkArchiveSha256) {
        Remove-Item -LiteralPath $downloadPath -Force -ErrorAction SilentlyContinue
        throw "Everything SDK 发布包 SHA-256 不匹配：期望 $SdkArchiveSha256，实际 $actualArchiveHash。"
    }
    Move-Item -LiteralPath $downloadPath -Destination $archivePath -Force
}

$extractDir = Join-Path $cacheRoot ("extract-" + [Guid]::NewGuid().ToString('N'))
try {
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [void](New-Item -ItemType Directory -Path $extractDir -Force)
    [IO.Compression.ZipFile]::ExtractToDirectory($archivePath, $extractDir)
    $dllFiles = @(Get-ChildItem -LiteralPath $extractDir -Recurse -File | Where-Object { $_.Name -eq $DllFileName })
    if ($dllFiles.Count -ne 1) {
        throw "Everything SDK {0} 发布包中应恰好有一个 {1}，实际找到 {2} 个。" -f $SdkVersion, $DllFileName, $dllFiles.Count
    }
    $extractedHash = Get-Sha256Lower -Path $dllFiles[0].FullName
    if ($extractedHash -ne $DllSha256) {
        throw "Everything SDK x64 DLL SHA-256 不匹配：期望 $DllSha256，实际 $extractedHash。"
    }
    if (-not (Test-Path -LiteralPath $versionDir -PathType Container)) {
        [void](New-Item -ItemType Directory -Path $versionDir -Force)
    }
    Copy-Item -LiteralPath $dllFiles[0].FullName -Destination $cachedDll -Force
} finally {
    if (Test-Path -LiteralPath $extractDir) {
        Remove-Item -LiteralPath $extractDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}

if ((Get-Sha256Lower -Path $cachedDll) -ne $DllSha256) {
    throw 'Everything SDK x64 DLL 缓存校验失败。'
}
Write-Host ("[SDK] 已缓存 Everything SDK {0} x64" -f $SdkVersion)

return [pscustomobject]@{
    Version     = $SdkVersion
    DllPath     = $cachedDll
    Sha256      = $DllSha256
    LicensePath = $licensePath
}
