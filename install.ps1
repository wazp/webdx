<#
.SYNOPSIS
    Install or uninstall webdx on Windows.

.DESCRIPTION
    Downloads a release archive from GitHub, verifies its SHA-256 checksum and
    copies webdx.exe into %LOCALAPPDATA%\Programs\webdx (or -InstallDir).
    Requires no administrator rights, never modifies PATH or your profile, and
    never overwrites a file that is not webdx unless -Force is given.
    Works in Windows PowerShell 5.1 and PowerShell 7+.

.EXAMPLE
    irm https://raw.githubusercontent.com/wazp/webdx/main/install.ps1 | iex

.EXAMPLE
    .\install.ps1 -Version v0.3.0 -InstallDir "$HOME\bin"

.EXAMPLE
    .\install.ps1 -Uninstall
#>
[CmdletBinding()]
param(
    [string]$Version = '',
    [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'Programs\webdx'),
    [switch]$Force,
    [switch]$Uninstall
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$Repo = 'wazp/webdx'
$Target = Join-Path $InstallDir 'webdx.exe'
# For testing against a local mirror of release assets (requires -Version).
$Base = $env:WEBDX_DOWNLOAD_BASE

function Test-Webdx([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return $false }
    try {
        $out = & $Path version 2>$null
        return ($LASTEXITCODE -eq 0) -and ("$out" -like 'webdx *')
    } catch {
        return $false
    }
}

if ($Uninstall) {
    if (-not (Test-Path -LiteralPath $Target)) {
        Write-Host "Nothing to remove: $Target does not exist."
        return
    }
    if (-not (Test-Webdx $Target)) {
        throw "$Target is not webdx; refusing to remove it."
    }
    Remove-Item -LiteralPath $Target -Force
    if (-not (Get-ChildItem -LiteralPath $InstallDir -Force | Select-Object -First 1)) {
        Remove-Item -LiteralPath $InstallDir -Force
    }
    Write-Host "Removed $Target."
    return
}

# Windows PowerShell 5.1 may default to TLS 1.0/1.1.
if ($PSVersionTable.PSVersion.Major -lt 6) {
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
}

switch ($env:PROCESSOR_ARCHITECTURE) {
    'AMD64' { $Arch = 'amd64' }
    'ARM64' { $Arch = 'arm64' }
    default { throw "Unsupported architecture: $env:PROCESSOR_ARCHITECTURE" }
}

if (-not $Version) {
    if ($Base) { throw 'Specify -Version when WEBDX_DOWNLOAD_BASE is set.' }
    try {
        $latest = Invoke-RestMethod -UseBasicParsing -Uri "https://api.github.com/repos/$Repo/releases/latest"
    } catch {
        throw "Could not query the latest release (is one published?): $($_.Exception.Message)"
    }
    $Version = $latest.tag_name
}
if (-not $Version.StartsWith('v')) { $Version = "v$Version" }
$Num = $Version.Substring(1)
$Archive = "webdx_${Num}_windows_${Arch}.zip"
if (-not $Base) { $Base = "https://github.com/$Repo/releases/download/$Version" }

$Tmp = Join-Path ([IO.Path]::GetTempPath()) ("webdx-install-" + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $Tmp | Out-Null
try {
    Write-Host "Downloading webdx $Version (windows/$Arch)..."
    $zip = Join-Path $Tmp $Archive
    $sums = Join-Path $Tmp 'checksums.txt'
    Invoke-WebRequest -UseBasicParsing -Uri "$Base/$Archive" -OutFile $zip
    Invoke-WebRequest -UseBasicParsing -Uri "$Base/checksums.txt" -OutFile $sums

    $expected = $null
    foreach ($line in Get-Content -LiteralPath $sums) {
        $parts = $line -split '\s+', 2
        if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $Archive) { $expected = $parts[0].ToLowerInvariant() }
    }
    if (-not $expected) { throw "No checksum listed for $Archive." }
    $actual = (Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actual -ne $expected) { throw "Checksum mismatch for $Archive." }

    $extract = Join-Path $Tmp 'x'
    Expand-Archive -LiteralPath $zip -DestinationPath $extract
    $exe = Join-Path $extract 'webdx.exe'
    if (-not (Test-Webdx $exe)) { throw 'The downloaded binary did not run on this system.' }

    if ((Test-Path -LiteralPath $Target) -and -not (Test-Webdx $Target) -and -not $Force) {
        throw "$Target exists and is not webdx; rerun with -Force to replace it."
    }
    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
    Copy-Item -LiteralPath $exe -Destination $Target -Force
    Write-Host "Installed $(& $Target version) to $Target"
} finally {
    Remove-Item -LiteralPath $Tmp -Recurse -Force -ErrorAction SilentlyContinue
}

$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
$onPath = ($env:Path -split ';') + ($userPath -split ';') | Where-Object { $_ -and ($_.TrimEnd('\') -ieq $InstallDir.TrimEnd('\')) }
if (-not $onPath) {
    Write-Host ''
    Write-Host "Note: $InstallDir is not on your PATH. To add it for your user account, run:"
    Write-Host "  [Environment]::SetEnvironmentVariable('Path', [Environment]::GetEnvironmentVariable('Path', 'User') + ';$InstallDir', 'User')"
    Write-Host 'Then open a new terminal.'
}
