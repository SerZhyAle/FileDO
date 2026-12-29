#Requires -Version 7.0
<#
.SYNOPSIS
  Builds the standalone FileDOServ WiX v5 MSI and its .sha256 sidecar into dist\.

.DESCRIPTION
  Builds dist\FileDOServ-<version>-x64.msi and dist\FileDOServ-<version>-x64.msi.sha256
  from scripts\build-filedoserv.ps1 output (or an existing -ServiceExe). Validates the
  yyMMddHHmm version stamp, maps it to MSI ProductVersion (yy.M.minuteOfMonth, the same
  formula build.ps1 uses), runs wix build with WixToolset.UI.wixext and
  WixToolset.Util.wixext, verifies the written ProductVersion by reading it back through
  packaging\wix\installer-version.ps1, and only then writes the .sha256 sidecar.

  Exit code: 0 = built and verified, 1 = wix build or ProductVersion mismatch failed,
  2 = could not build or verify (invalid version, missing input/WiX/extension, unreadable MSI).
#>
[CmdletBinding()]
param(
    # Version stamp yyMMddHHmm; defaults to the current local time when omitted.
    [string]$Version,
    # Optional path to an already built filedoserv.exe. When omitted, scripts\build-filedoserv.ps1 runs.
    [string]$ServiceExe,
    # Destination directory for the MSI and its .sha256 sidecar. Default: dist\.
    [string]$OutDir
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0

$root = Split-Path $PSScriptRoot -Parent
. (Join-Path $PSScriptRoot 'filedo-cli.ps1')
. (Join-Path $root 'packaging/wix/installer-version.ps1')

if (-not $Version) { $Version = (Get-Date).ToString('yyMMddHHmm') }
$stampDate = [datetime]::MinValue
if ($Version -notmatch '^\d{10}$' -or -not [datetime]::TryParseExact(
        $Version, 'yyMMddHHmm',
        [Globalization.CultureInfo]::InvariantCulture,
        [Globalization.DateTimeStyles]::None,
        [ref]$stampDate)) {
    Write-Host "build-filedoserv-installer: COULD NOT BUILD (version '$Version' is not a valid yyMMddHHmm stamp)" -ForegroundColor Yellow
    exit 2
}

$productVersion = "{0}.{1}.{2}" -f ($stampDate.Year % 100), $stampDate.Month, (
    ($stampDate.Day - 1) * 1440 + $stampDate.Hour * 60 + $stampDate.Minute)

if (-not (Get-Command wix -ErrorAction SilentlyContinue)) {
    Write-Host 'build-filedoserv-installer: COULD NOT BUILD (wix is not on PATH: dotnet tool install --global wix --version 5.0.2)' -ForegroundColor Yellow
    exit 2
}

$wixVersion = ((& wix --version) | Select-Object -First 1) -replace '\+.*', ''
$extList = & wix extension list --global 2>&1 | Out-String
foreach ($ext in @('WixToolset.UI.wixext', 'WixToolset.Util.wixext')) {
    if ($extList -match "(?m)^\s*$([regex]::Escape($ext))\s+$([regex]::Escape($wixVersion))(\s|$)") { continue }
    Write-Host "Adding $ext/$wixVersion ..." -NoNewline
    & wix extension add --global "$ext/$wixVersion" 2>&1 | Out-Null
    if ($LASTEXITCODE -ne 0) {
        Write-Host ' FAILED'
        Write-Host "build-filedoserv-installer: COULD NOT BUILD ($ext/$wixVersion could not be added)" -ForegroundColor Yellow
        exit 2
    }
    Write-Host ' OK'
}

$wxsPath = Join-Path $root 'packaging/filedoserv/FileDOServ.wxs'
$wxlPath = Join-Path $root 'packaging/filedoserv/FileDOServ.en-us.wxl'
$iconFile = Join-Path $root 'cmd/filedoserv/filedoserv.ico'
$licenseRtf = Join-Path $root 'packaging/wix/License.rtf'
$bannerBmp = Join-Path $root 'packaging/wix/banner.bmp'
$dialogBmp = Join-Path $root 'packaging/wix/dialog.bmp'
$licenseTxt = Join-Path $root 'LICENSE'
$noticesTxt = Join-Path $root 'THIRD-PARTY-NOTICES.txt'

$missingInputs = @(Get-FileDoMissingPath -Path @($wxsPath, $wxlPath, $iconFile, $licenseRtf, $bannerBmp, $dialogBmp, $licenseTxt, $noticesTxt))
if ($missingInputs.Count -gt 0) {
    Write-Host "build-filedoserv-installer: COULD NOT BUILD (missing input: $($missingInputs -join ', '))" -ForegroundColor Yellow
    exit 2
}

if (-not $ServiceExe) {
    $buildScript = Join-Path $PSScriptRoot 'build-filedoserv.ps1'
    & $buildScript -Version $Version
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    $ServiceExe = Join-Path $root 'dist/filedoserv/filedoserv.exe'
}
if (-not (Test-FileDoPath -Path $ServiceExe -PathType Leaf)) {
    Write-Host "build-filedoserv-installer: COULD NOT BUILD (service exe not found: $ServiceExe)" -ForegroundColor Yellow
    exit 2
}
$serviceExeFull = (Resolve-Path -LiteralPath $ServiceExe).ProviderPath

if (-not $OutDir) { $OutDir = Join-Path $root 'dist' }
New-FileDoDirectory -Path $OutDir
$outDirFull = (Resolve-Path -LiteralPath $OutDir).ProviderPath

$msiName = "FileDOServ-$Version-x64.msi"
$msiPath = Join-Path $outDirFull $msiName
$shaPath = "$msiPath.sha256"

Write-Host "wix build -> $msiPath ..." -NoNewline
$wixOut = & wix build $wxsPath `
    -arch x64 `
    -ext WixToolset.UI.wixext `
    -ext WixToolset.Util.wixext `
    -d "ProductVersion=$productVersion" `
    -d "ServiceExe=$serviceExeFull" `
    -d "IconFile=$iconFile" `
    -d "LicenseRtf=$licenseRtf" `
    -d "BannerBmp=$bannerBmp" `
    -d "DialogBmp=$dialogBmp" `
    -d "LicenseTxt=$licenseTxt" `
    -d "NoticesTxt=$noticesTxt" `
    -loc $wxlPath `
    -pdbtype none `
    -o $msiPath 2>&1 | Out-String
if ($LASTEXITCODE -ne 0) {
    Write-Host ' FAILED' -ForegroundColor Red
    Write-Host $wixOut.Trim()
    Write-Host "build-filedoserv-installer: FAIL (wix build exited $LASTEXITCODE)" -ForegroundColor Red
    exit 1
}
Write-Host ' OK'

# Read back ProductVersion from the written MSI database (PACKAGE-VERSIONING P5 / W4).
$want = ConvertTo-FourFieldVersion $productVersion
$got = $null
try {
    $got = ConvertTo-FourFieldVersion (Get-MsiProductVersion $msiPath)
} catch {
    Write-Host "build-filedoserv-installer: COULD NOT VERIFY (cannot read ProductVersion from ${msiName}: $($_.Exception.Message))" -ForegroundColor Yellow
    exit 2
}
if ($got -ne $want) {
    Write-Host "build-filedoserv-installer: FAIL ($msiName carries ProductVersion $got, expected $want)" -ForegroundColor Red
    exit 1
}

$sha = Get-FileDoSha256 -Path $msiPath -Upper
"$sha  $msiName" | Out-File -FilePath $shaPath -Encoding ascii
Write-Host "build-filedoserv-installer: PASS ($msiName, ProductVersion $productVersion, SHA256 $sha)" -ForegroundColor Green
exit 0
