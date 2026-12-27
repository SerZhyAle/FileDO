#Requires -Version 7.0
<#
.SYNOPSIS
  Render the FileDO Chocolatey package (packaging\chocolatey) for a published release, pack it, and push it
  only when the owner said so (FILEDO-0380).

.DESCRIPTION
      pwsh -NoProfile -File packaging\update-chocolatey-package.ps1 -Version 2612161400            # render + pack
      pwsh -NoProfile -File packaging\update-chocolatey-package.ps1 -Version 2612161400 -RenderOnly # no choco needed
      pwsh -NoProfile -File packaging\update-chocolatey-package.ps1 -Version 2612161400 -Push

  1. Version mapping: the ten-digit stamp YYMMDDHHMM becomes the NuGet version YY.MMDD.HHMM (2612161400 ->
     26.1216.1400). Every part stays under 65535 and the order of stamps is kept.
  2. The SHA256 of the release's x64 zip is read from the .sha256 file published beside it and from GitHub's
     own digest of the asset; the two must agree.
  3. The package source is rendered into a fresh directory under temp\chocolatey\<stamp>\.
  4. With choco on PATH (and no -RenderOnly) the copy is packed to filedo.<nuget>.nupkg.
  5. -Push sends that nupkg to the community feed. It is one-way and public: release.ps1 passes it only on
     -ChocolateyPush, which the owner gives per release. Chocolatey reads its configured key for the feed.

  Exit codes (CHECK-VERDICT): 0 = rendered (and packed / pushed as asked); 1 = refused or failed;
  2 = could not verify (gh or choco missing, the release or its asset could not be read).
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidatePattern('^\d{10}$')][string]$Version,
    [switch]$RenderOnly,
    [switch]$Push
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
. (Join-Path $root 'scripts\filedo-cli.ps1')

if ($RenderOnly -and $Push) { Write-Host 'Choose either -RenderOnly or -Push.'; exit 1 }
$stampDate = [datetime]::MinValue
if (-not [datetime]::TryParseExact("20$Version", 'yyyyMMddHHmm', [cultureinfo]::InvariantCulture,
        [Globalization.DateTimeStyles]::None, [ref]$stampDate)) {
    Write-Host "Invalid release stamp: $Version"
    exit 1
}

function ConvertTo-ChocoVersion([string]$Stamp) {
    $yy = [int]$Stamp.Substring(0, 2); $mmdd = [int]$Stamp.Substring(2, 4); $hhmm = [int]$Stamp.Substring(6, 4)
    "$yy.$mmdd.$hhmm"
}

# choco.exe from PATH, else from its default folder: a session started before the install has no PATH entry.
function Find-Choco {
    $onPath = Get-Command choco -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($onPath) { return $onPath.Source }
    foreach ($base in @($env:ChocolateyInstall, $(if ($env:ProgramData) { Join-Path $env:ProgramData 'chocolatey' }))) {
        if (-not $base) { continue }
        $exe = Join-Path $base 'bin\choco.exe'
        if ([IO.File]::Exists($exe)) { return $exe }
    }
    return $null
}

$nuget = ConvertTo-ChocoVersion $Version
$zip = "FileDO-$Version-windows-x64.zip"
$url = "https://github.com/SerZhyAle/FileDO/releases/download/v$Version/$zip"
Write-Host "Chocolatey: release $Version -> package version $nuget"

if (-not (Get-Command gh -ErrorAction SilentlyContinue)) { Write-Host "gh not found"; exit 2 }
$releaseJson = gh release view "v$Version" --repo SerZhyAle/FileDO --json assets 2>$null
if ($LASTEXITCODE -ne 0 -or -not $releaseJson) { Write-Host "release v$Version could not be read"; exit 2 }
$assets = $releaseJson | ConvertFrom-Json
$asset = @($assets.assets | Where-Object name -ceq $zip)
if ($asset.Count -ne 1) { Write-Host "expected one release asset named $zip"; exit 2 }
try { $sidecar = Get-FileDoUrlText -Url "$url.sha256" } catch { $sidecar = $null }
$sideHash = (([string]$sidecar).Trim() -split '\s+')[0].ToUpperInvariant()
$digest = [string]$asset[0].digest
if ($sideHash -notmatch '^[0-9A-F]{64}$' -or $digest -notmatch '^sha256:[0-9A-F]{64}$') {
    Write-Host "SHA256 unreadable for $zip"
    exit 2
}
$ghHash = $digest.Substring(7).ToUpperInvariant()
if ($sideHash -ne $ghHash) { Write-Host "hash mismatch: sidecar $sideHash, github $ghHash"; exit 1 }

$source = Join-Path $PSScriptRoot 'chocolatey'
$out = Join-Path $root "temp\chocolatey\$Version\$([guid]::NewGuid().ToString('N'))"
New-FileDoDirectory -Path (Join-Path $out 'tools')
$map = @{ '__NUGET_VERSION__' = $nuget; '__STAMP__' = $Version; '__URL64__' = $url; '__SHA256__' = $sideHash }
foreach ($file in @('filedo.nuspec', 'tools\chocolateyinstall.ps1')) {
    $text = [IO.File]::ReadAllText((Join-Path $source $file))
    foreach ($k in $map.Keys) { $text = $text.Replace($k, $map[$k]) }
    if ($text -match '__[A-Z0-9_]+__') { Write-Host "placeholder left in ${file}: $($Matches[0])"; exit 1 }
    [IO.File]::WriteAllText((Join-Path $out $file), $text)
}
Write-Host "  rendered: $out (sha256 $sideHash)"
if ($RenderOnly) { exit 0 }

$choco = Find-Choco
if (-not $choco) { Write-Host "choco not found - rendered only"; exit 2 }
Push-Location $out
try {
    & $choco pack filedo.nuspec | Out-Host
    if ($LASTEXITCODE -ne 0) { Write-Host "choco pack exited $LASTEXITCODE"; exit 1 }
} finally { Pop-Location }
$nupkg = Join-Path $out "filedo.$nuget.nupkg"
if (-not (Test-FileDoPath -Path $nupkg)) { Write-Host "missing $nupkg"; exit 1 }
# PACKAGE-VERSIONING 0.13 B (P5, W4): read the version back from the produced package's own metadata.
$nupkgEntries = @(Get-FileDoZipEntry -Path $nupkg)
$nuspecText = Get-FileDoZipEntryText -Path $nupkg -Entry 'filedo.nuspec' -IgnoreCase -Listed $nupkgEntries
if ($null -eq $nuspecText) { Write-Host "filedo.nuspec missing inside $nupkg"; exit 1 }
[xml]$packed = $nuspecText
$packedVersion = $packed.package.metadata.version
if ($packedVersion -ne $nuget) { Write-Host "read-back mismatch: package says $packedVersion, expected $nuget"; exit 1 }
Write-Host "  packed: $nupkg (read-back version $packedVersion)"
if (-not $Push) { exit 0 }

# PACKAGE-VERSIONING 0.13 B (W2): refuse a pin that does not strictly exceed the last version on this channel.
$feed = 'https://community.chocolatey.org/api/v2/'
$listed = & $choco search filedo --exact --all-versions --limit-output --source $feed 2>&1
if ($LASTEXITCODE -ne 0) { Write-Host "community feed could not be read (exit $LASTEXITCODE)"; exit 2 }
$published = @($listed | ForEach-Object { if ("$_" -match '^filedo\|(\d+(\.\d+){1,3})$') { [version]$Matches[1] } })
if ($published.Count -gt 0) {
    $last = ($published | Sort-Object -Descending)[0]
    if ([version]$nuget -le $last) { Write-Host "refused: $nuget does not exceed published $last"; exit 1 }
}

& $choco push $nupkg --source https://push.chocolatey.org/ | Out-Host
if ($LASTEXITCODE -ne 0) { Write-Host "choco push exited $LASTEXITCODE"; exit 1 }
Write-Host "  pushed $nupkg (moderation follows on chocolatey.org)"
exit 0
