<#
.SYNOPSIS
  Build the FileDO Microsoft Store package (MSIX).

.DESCRIPTION
  version -> build filedo.exe + filedo_win.exe -> stage -> logos -> fill manifest ->
  makeappx pack -> read the packed manifest back and assert it.

  Three modes, and the mode decides what the output may be used for:

  STORE (default)  Unsigned package for Partner Center. Needs the reserved identity: pass
                   -IdentityName (Partner Center > Product > Product identity) or record it
                   once in msix\identity.json. Publisher and PublisherDisplayName default to
                   the SZA account values, which are the same for every SZA product.
                   Output: out\FileDO_<ver>.msix. Microsoft re-signs it at certification.

  -SelfSign        Local sideload test. Fixed TEST identity, signed with a self-signed cert.
                   Output: out\FileDO_<ver>_LOCALTEST.msix. NEVER upload this.

  -Register        Local test without any certificate: registers the staged loose layout for
                   the current user (needs Developer Mode). Same TEST identity as -SelfSign.
                   The only switch here that changes the machine; undo with
                   Get-AppxPackage SZA.FileDO.LocalTest | Remove-AppxPackage

.PARAMETER IdentityName
  Package/Identity/Name reserved in Partner Center (e.g. SZA.FileDO). Per product.

.PARAMETER Stamp
  The release stamp yyMMddHHmm (the git tag without the v). Required for a Store package
  (-IdentityName); release.ps1 passes the tag's stamp so the exes inside the package carry the
  tag's version: filedo.exe prints it, and filedo_win.exe has it as its PE version (yy.M.d.HHmm)
  and BuildStamp. In -SelfSign or -Register local test mode, defaults to now.

.PARAMETER Cli
  visible (default)  the console tool is a second, visible Start-menu app with the `filedo`
                     alias. hidden = AppListEntry="none": the Store rejects that shape at
                     upload unless the account holds the HeadlessAppBypass waiver.
                     none = ship the GUI only (the fallback if the Store rejects the CLI app).

.PARAMETER ExplorerCommand
  Default-ON (FILEDO-0875, after live Windows 11 verification in FILEDO-0874): build
  shellext\FileDOShell.dll, stage it, and keep the packaged Explorer command of SP-0020 /
  FILEDO-0873 in the manifest - the desktop4:FileExplorerContextMenus verbs across '*',
  'Directory', 'Directory\Background', and 'Drive' (desktop10:ItemType) and the three
  com:SurrogateServer classes that load the DLL. Pass -ExplorerCommand:$false only to build a
  test package without Explorer entries or FileDOShell.dll; the packed-manifest check enforces
  whichever choice was made. Explicit -ExplorerCommand remains accepted for compatibility.

.EXAMPLE
  .\msix\build-msix.ps1 -IdentityName "SZA.FileDO" -Stamp "2612071149"   # Store package (Explorer menu ON)
.EXAMPLE
  .\msix\build-msix.ps1 -Register                            # local run under MSIX, no cert
.EXAMPLE
  .\msix\build-msix.ps1 -SelfSign -ExplorerCommand           # local test WITH the Explorer command
.EXAMPLE
  .\msix\build-msix.ps1 -SelfSign -ExplorerCommand:$false    # local test WITHOUT the Explorer command
.NOTES
  Needs Go, goversioninfo, .NET 10 SDK (`dotnet`), the Windows SDK (makeappx), and - unless
  -ExplorerCommand:$false is passed - the VS C++ x64 tools (MSVC, for shellext\FileDOShell.dll -
  component Microsoft.VisualStudio.Component.VC.Tools.x86.x64).
    winget install Microsoft.WindowsSDK.10.0.26100
    go install github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.4.1
#>
[CmdletBinding()]
param(
    [string]$IdentityName,
    # Account-wide for the SZA publisher; identical for every SZA product.
    [string]$Publisher = "CN=F98ACEDB-1E22-4C39-AF63-F9FCFE807DCD",
    [string]$PublisherDisplayName = "SZA",
    [ValidatePattern('^\d{10}$')]
    [string]$Stamp,
    [ValidateSet('visible', 'hidden', 'none')]
    [string]$Cli = 'visible',
    [switch]$SelfSign,
    [switch]$Register,
    [switch]$ExplorerCommand = $true
)

$ErrorActionPreference = "Stop"
$msix      = $PSScriptRoot
. (Join-Path $msix "msix-manifest.ps1")
$root      = Split-Path $msix -Parent
# File steps go through FileDO (FILEDO-1140), natively when it is absent (CI, a PC without it).
. (Join-Path $root 'scripts\filedo-cli.ps1')
$stage     = Join-Path $msix "stage"
$outDir    = Join-Path $msix "out"
$assetsOut = Join-Path $stage "Assets"

# The identity a local test package carries. It must never equal the reserved Store identity:
# a different package family is what lets a test build sit beside (or before) the real one.
$TestIdentity  = "SZA.FileDO.LocalTest"
$TestPublisher = "CN=SZA-LocalTest"
$TestDisplay   = "SZA (local test)"

function Fail([string]$m) { throw "build-msix: $m" }

# --- mode + identity ---------------------------------------------------------
$testMode = $SelfSign -or $Register
if ($testMode) {
    foreach ($p in 'IdentityName', 'Publisher', 'PublisherDisplayName') {
        if ($PSBoundParameters.ContainsKey($p)) { Fail "-$p makes no sense with -SelfSign/-Register: a test build always carries the fixed test identity, so it can never pass for a Store package." }
    }
    $IdentityName = $TestIdentity; $Publisher = $TestPublisher; $PublisherDisplayName = $TestDisplay
} else {
    # The recorded reservation, if any. Two sources that disagree are an error, never a guess.
    $idFile = Join-Path $msix "identity.json"
    if (Test-FileDoPath $idFile) {
        $rec = Get-Content $idFile -Raw | ConvertFrom-Json
        $pairs = @(
            @{ Param = 'IdentityName';         Key = 'IdentityName' },
            @{ Param = 'Publisher';            Key = 'Publisher' },
            @{ Param = 'PublisherDisplayName'; Key = 'PublisherDisplayName' })
        foreach ($p in $pairs) {
            $recorded = $rec.($p.Key)
            if (-not $recorded) { continue }
            if ($PSBoundParameters.ContainsKey($p.Param)) {
                if ((Get-Variable $p.Param -ValueOnly) -cne $recorded) { Fail "-$($p.Param) '$((Get-Variable $p.Param -ValueOnly))' disagrees with msix\identity.json ('$recorded'). One of them is wrong; the Partner Center Product identity page decides." }
            } else {
                Set-Variable $p.Param $recorded
            }
        }
    }
    if (-not $IdentityName) {
        Fail "no Store identity. Reserve the app name in Partner Center (Create a new product > MSIX or PWA app), read Product > Product identity, then pass -IdentityName '<Package/Identity/Name>' or record it in msix\identity.json (see msix\README.md). For a local test use -Register."
    }
    if ($IdentityName -notmatch '^[A-Za-z0-9][A-Za-z0-9.\-]{2,49}$') { Fail "IdentityName '$IdentityName' is not a valid MSIX identity name (3-50 chars: letters, digits, '.', '-')." }
    if ($IdentityName -match 'LocalTest') { Fail "IdentityName '$IdentityName' is the local-test identity; a Store package cannot carry it." }
    # The placeholder Publisher ('CN=SerZhyAle') is exactly what once produced a Store-invalid
    # package from a bare build, so refuse anything that is not a Partner Center publisher id.
    if ($Publisher -notmatch '^CN=[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$') { Fail "Publisher '$Publisher' is not a Partner Center publisher id (CN=<GUID>); a Store package signed for anything else is rejected at upload." }
    if (-not $PublisherDisplayName) { Fail "PublisherDisplayName is empty." }
}

# --- version -----------------------------------------------------------------
# The stamp is the truth (yyMMddHHmm, the tag without the v). It is parsed as a REAL date, then
# remapped mechanically: YY.(M*100+D).HHmm.0. The Store reserves the revision (0), each part is
# <= 65535, and the MSIX schema forbids leading zeros, so HHmm goes through an int cast.
# T3-F2 / AUD-68-F1 (owner decision 2026-10-01): a Store package that carries a release stamp is
# built only from sources equal to that release's tag - HEAD's tree equals v<Stamp> outside winget\,
# docs\releases\, and dev\releases\ (the manifests and the release ledger) and nothing is changed or untracked outside them. Otherwise it would ship, under the tag's version, code no gate judged and that differs
# from GitHub's build of it. release.ps1 checks the same before it calls this script. A test
# package (-SelfSign/-Register) never ships and is not held to it. To rebuild an older release
# after main moved on: git worktree add ..\FileDO-v<Stamp> v<Stamp>, and run this script there.
if (-not $testMode -and -not $PSBoundParameters.ContainsKey('Stamp')) {
    Fail "a Store package requires -Stamp <yyMMddHHmm> matching a release tag; for a local test build use -SelfSign or -Register."
}
if ($PSBoundParameters.ContainsKey('Stamp') -and -not $testMode) {
    $relTag = "v$Stamp"
    $null = git -C $root rev-parse -q --verify "refs/tags/$relTag^{commit}" 2>$null
    if ($LASTEXITCODE -ne 0) { Fail "-Stamp $Stamp names a release, but $relTag is not a local tag (git fetch origin refs/tags/${relTag}:refs/tags/${relTag}). A Store package with a release stamp is built only from that tag's sources." }
    git -C $root diff --quiet $relTag HEAD -- . ':!winget' ':!docs/releases' ':!dev/releases'
    $diffCode = $LASTEXITCODE
    if ($diffCode -eq 1) { Fail "HEAD's sources differ from $relTag outside winget\, docs\releases\, and dev\releases\ (git diff --stat $relTag HEAD -- . ':!winget' ':!docs/releases' ':!dev/releases'). Build the Store package for $Stamp from the tagged sources: git worktree add ..\FileDO-$relTag $relTag, and run this script there." }
    if ($diffCode -ne 0) { Fail "could not compare HEAD with $relTag (git diff exit $diffCode)." }
    $tagDirty = @(git -C $root status --porcelain --untracked-files=all -- . ':!winget' ':!docs/releases' ':!dev/releases')
    if ($LASTEXITCODE -ne 0) { Fail "git status failed (exit $LASTEXITCODE)." }
    if ($tagDirty.Count) {
        $tagDirty | Select-Object -First 20 | ForEach-Object { Write-Host "    $_" -ForegroundColor Red }
        Fail "the working tree has $($tagDirty.Count) change(s) outside winget\, docs\releases\, and dev\releases\ - a Store package for $Stamp is built only from the sources of $relTag. Commit or remove them, or use a worktree of $relTag."
    }
    Write-Host "  sources     : equal to $relTag (outside winget\, docs\releases\, and dev\releases\)"
}
if (-not $Stamp) { $Stamp = Get-Date -Format "yyMMddHHmm" }
try { $when = [datetime]::ParseExact($Stamp, 'yyMMddHHmm', [Globalization.CultureInfo]::InvariantCulture) }
catch { Fail "stamp '$Stamp' is not a real yyMMddHHmm date." }
$vMaj = [int]$when.ToString('yy'); $vMin = [int]$when.ToString('MM'); $vPat = [int]$when.ToString('dd'); $vBld = [int]$when.ToString('HHmm')
$storeVer = "{0}.{1}.{2}.0" -f $vMaj, ($vMin * 100 + $vPat), $vBld
foreach ($part in $storeVer.Split('.')) {
    if ([int]$part -gt 65535) { Fail "version part '$part' of $storeVer exceeds 65535." }
    if ($part.Length -gt 1 -and $part.StartsWith('0')) { Fail "version part '$part' of $storeVer has a leading zero." }
}
if (-not $storeVer.EndsWith('.0')) { Fail "revision of $storeVer is not 0." }

# FILEDO-1569: resolve Commander's Google Drive client pair from the same sources build.ps1 uses
# (env vars or secrets JSON, plus legacy CommanderDriveClientId/_Secret fallback). Release-stamped
# Store packages refuse early if missing; local test builds warn plainly and continue.
try {
    $driveClient = Resolve-CommanderDriveClient -RequireForRelease:(-not $testMode)
} catch {
    Fail $_.Exception.Message
}

$modeName = if ($testMode) { "LOCAL TEST (never upload)" } else { "STORE" }
Write-Host "FileDO MSIX build - $modeName" -ForegroundColor Cyan
Write-Host "  stamp       : $Stamp   (the exe inside prints this)"
Write-Host "  store ver   : $storeVer"
Write-Host "  identity    : $IdentityName"
Write-Host "  publisher   : $Publisher"
Write-Host "  display name: $PublisherDisplayName"
Write-Host "  CLI app     : $Cli"
Write-Host "  Explorer cmd: $(if ($ExplorerCommand) { 'ON (default; FileDOShell.dll + 3 COM classes + 5 verbs)' } else { 'off (-ExplorerCommand:$false; no Explorer entries, no FileDOShell.dll)' })"
if (-not $ExplorerCommand -and -not $testMode) {
    Write-Host "  WARNING: a Store package WITHOUT the Explorer command (-ExplorerCommand:`$false). The listing" -ForegroundColor Yellow
    Write-Host "           and docs advertise the Windows 11 top-level Explorer menu; this variant is test-only." -ForegroundColor Yellow
}
Write-Host "  Drive client: $($driveClient.Status)"
if (-not $driveClient.Configured) {
    Write-Host "  WARNING: Google Drive client credentials are not set; FileDO Commander will hide the Google Drive place." -ForegroundColor Yellow
}
Write-Host ""

# --- tools -------------------------------------------------------------------
function Find-SdkTool([string]$name) {
    $kit = Join-Path ${env:ProgramFiles(x86)} "Windows Kits\10\bin"
    if (-not (Test-FileDoPath $kit)) { Fail "Windows SDK not found under $kit. Install: winget install Microsoft.WindowsSDK.10.0.26100" }
    $dirs = Get-FileDoListing -Path $kit -Type dir | ForEach-Object { Get-Item -LiteralPath $_ } | Where-Object { $_.Name -match '^10\.' } | Sort-Object Name -Descending
    $cands = @($dirs | ForEach-Object { Join-Path $_.FullName "x64\$name" })
    if ($cands.Count) {
        $absent = @(Get-FileDoMissingPath -Path $cands)
        foreach ($cand in $cands) { if ($absent -notcontains $cand) { return $cand } }
    }
    Fail "$name not found in any Windows SDK bin\x64 folder."
}
foreach ($t in 'go', 'goversioninfo', 'dotnet') {
    if (-not (Get-Command $t -ErrorAction SilentlyContinue)) {
        Fail "'$t' is not on PATH.$(if ($t -eq 'goversioninfo') { ' Install: go install github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.4.1' })"
    }
}
$pinnedGo = if ((Get-Content (Join-Path $root "go.mod") -Raw) -match '(?m)^toolchain\s+(go\S+)\s*$') { $Matches[1] } else { $null }
if (-not $pinnedGo) { Fail "go.mod has no 'toolchain goX.Y.Z' line - the release toolchain is not pinned." }
$savedToolchain = $env:GOTOOLCHAIN
$env:GOTOOLCHAIN = $pinnedGo
try { $localGo = (& go env GOVERSION | Out-String).Trim(); $goEnvExit = $LASTEXITCODE } finally { $env:GOTOOLCHAIN = $savedToolchain }
if ($goEnvExit -ne 0) { Fail "go could not start the pinned $pinnedGo ('go env GOVERSION' exit $goEnvExit). go fetches it into the module cache on first use - check the network and GOPROXY, or install it." }
if ($localGo -ne $pinnedGo) { Fail "GOTOOLCHAIN=$pinnedGo still runs $localGo, but every channel builds with $pinnedGo (go.mod toolchain). Install it." }
$makeappx = Find-SdkTool "makeappx.exe"
$makepri  = Find-SdkTool "makepri.exe"
try { Add-Type -AssemblyName System.Drawing -ErrorAction Stop } catch { Add-Type -AssemblyName System.Drawing.Common }

if ($Register) {
    $unlockKey = 'SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock'
    $res = Invoke-FileDoJson -Operation 'query registry' -Arguments @('query', 'registry', "HKLM\$unlockKey", '--value', 'AllowDevelopmentWithoutDevLicense') -AllowExitCodes @(0, 11)
    if ($res.Ok) {
        $devMode = if ($res.ExitCode -eq 0) { $res.Json.data.values[0].value }
    } else {
        $devMode = (Get-ItemProperty "HKLM:\$unlockKey" -ErrorAction SilentlyContinue).AllowDevelopmentWithoutDevLicense
    }
    if ($devMode -ne 1) { Fail "-Register needs Developer Mode (Settings > System > For developers). Use -SelfSign instead, or turn it on." }
}

# A test package registered by an earlier -Register run lives IN stage\, which this run is about
# to rebuild: unregister that one (ours, test-only, and only when it points into stage\) instead
# of failing on locked files or leaving a registration whose files are gone.
$stale = @(Get-AppxPackage $TestIdentity -ErrorAction SilentlyContinue | Where-Object { $_.InstallLocation -like "$stage*" })
if ($stale.Count) {
    Write-Host "Unregistering the previous local-test package (its files are in stage\)..." -ForegroundColor DarkGray
    $stale | Remove-AppxPackage
}

# --- clean stage -------------------------------------------------------------
Remove-FileDoItem -Path $stage -Permanent
foreach ($d in $stage, $assetsOut, $outDir) { New-FileDoDirectory -Path $d }

# --- filedo.exe: built the way the release workflow builds it ----------------
# goversioninfo embeds the PE version info AND cmd\filedo\app.manifest (UTF-8 code page,
# long paths). A plain `go build` embeds neither, which would make the Store copy behave
# differently from the zip and the MSI. -trimpath, CGO off, -s -w (FILEDO-1643: the engine is
# stripped for size) - all as in release.yml.
Write-Host "Building filedo.exe..." -NoNewline
$saved = @{ GOOS = $env:GOOS; GOARCH = $env:GOARCH; CGO_ENABLED = $env:CGO_ENABLED; GOTOOLCHAIN = $env:GOTOOLCHAIN }
Push-Location (Join-Path $root "cmd\filedo")
try {
    $fv = "$vMaj.$vMin.$vPat.$vBld"
    goversioninfo -64 -ver-major $vMaj -ver-minor $vMin -ver-patch $vPat -ver-build $vBld `
        -product-ver-major $vMaj -product-ver-minor $vMin -product-ver-patch $vPat -product-ver-build $vBld `
        -file-version $fv -product-version $fv -o resource.syso versioninfo.json
    if ($LASTEXITCODE -ne 0) { Fail "goversioninfo failed ($LASTEXITCODE)" }
    $env:GOOS = "windows"; $env:GOARCH = "amd64"; $env:CGO_ENABLED = "0"; $env:GOTOOLCHAIN = $pinnedGo
    $goOut = & go build -trimpath -ldflags "-s -w -X main.version=$Stamp" -o (Join-Path $stage "filedo.exe") . 2>&1
    if ($LASTEXITCODE -ne 0) { Write-Host ""; Write-Host ($goOut | Out-String); Fail "go build failed ($LASTEXITCODE)" }
} finally {
    Remove-FileDoItem -Path "resource.syso" -Permanent -IgnoreErrors
    foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k], 'Process') }
    Pop-Location
}
Write-Host " OK"

# The freshly built exe must print the stamp it was built with (the same smoke as build.ps1).
$smoke = & (Join-Path $stage "filedo.exe") "-?" 2>&1 | Out-String
if ($smoke -notmatch [regex]::Escape($Stamp)) { Fail "the built filedo.exe does not print the stamp $Stamp - the version wiring is broken." }

# --- filedo_win.exe (WPF .NET 10 GUI, loose self-contained win-x64) -----------
# Stamped the way build.ps1 and release.yml stamp it (PKG-03): BuildStamp is the release stamp
# About and Send logs print, AssemblyVersion the PE version yy.M.d.HHmm.
Write-Host "Building filedo_win.exe (GUI)..." -NoNewline
$guiVersion = "$vMaj.$vMin.$vPat.$vBld"
$guiPubDir = Join-Path $outDir "gui-publish"
Remove-FileDoItem -Path $guiPubDir -Permanent
New-FileDoDirectory -Path $guiPubDir
$guiOut = & dotnet publish (Join-Path $root "filedo_wpf\FileDOWpf.vbproj") `
    -c Release -r win-x64 --self-contained true `
    --configfile (Join-Path $root "filedo_wpf\nuget.config") `
    -p:PublishSingleFile=false `
    "-p:SatelliteResourceLanguages=en%3Bru%3Buk%3Bde%3Bfr" `
    -p:DebugType=None -p:DebugSymbols=false `
    "-p:BuildStamp=$Stamp" "-p:AssemblyVersion=$guiVersion" `
    -o $guiPubDir 2>&1
if ($LASTEXITCODE -ne 0) { Write-Host ""; Write-Host ($guiOut | Out-String); Fail "GUI publish failed ($LASTEXITCODE)" }
foreach ($pdb in Find-FileDoFile -Root $guiPubDir -Name '*.pdb') { Remove-FileDoItem -Path $pdb -Permanent -IgnoreErrors }
$badSatellites = @(Get-FileDoListing -Path $guiPubDir -Type dir | ForEach-Object { Get-Item -LiteralPath $_ } | Where-Object { $_.Name -notin @('en','ru','uk','de','fr') })
if ($badSatellites.Count -gt 0) { Fail "GUI publish contains unexpected satellite folders: $($badSatellites.Name -join ', ')" }
$absent = @(Get-FileDoMissingPath -Path @('filedo_win.exe', 'filedo_win.dll', 'coreclr.dll' | ForEach-Object { Join-Path $guiPubDir $_ }))
if ($absent.Count) { Fail "GUI publish missing $(Split-Path $absent[0] -Leaf)" }
Copy-FileDoItem -Source $guiPubDir -Destination $stage -Replace -Permanent
Remove-FileDoItem -Path $guiPubDir -Permanent -IgnoreErrors
$guiFileVersion = Get-FileDoFileVersion -Path (Join-Path $stage "filedo_win.exe")
if ($guiFileVersion -ne $guiVersion) { Fail "the staged filedo_win.exe has PE version '$guiFileVersion', want '$guiVersion' - the GUI build ignored the stamp." }
Write-Host " OK"

# --- filedo_commander.exe (FileDO Commander, FILEDO-0509) ---------------------
# Single-file, self-contained, stamped exactly as build.ps1 builds it; its colour schemes go beside it.
# FILEDO-1413 / FILEDO-1429: no bundle compression. A compressed bundle unpacks every assembly into
# private memory (+67 MB at start); uncompressed ones are mapped from the exe. The MSIX container is
# zip-compressed, so the package grows only slightly (cf. zip delta ~2 MB in FILEDO-1413).
Write-Host "Building filedo_commander.exe (Commander)..." -NoNewline
$cmdPubDir = Join-Path $outDir "commander-publish"
Remove-FileDoItem -Path $cmdPubDir -Permanent
New-FileDoDirectory -Path $cmdPubDir
$cmdDriveWord = if ($driveClient.Configured) { 'Drive client: set' } else { 'Drive client: none, Drive channel hidden' }
$priorCmdDriveId = [Environment]::GetEnvironmentVariable('CommanderDriveClientId', 'Process')
$priorCmdDriveSecret = [Environment]::GetEnvironmentVariable('CommanderDriveClientSecret', 'Process')
try {
    if ($driveClient.Configured) {
        [Environment]::SetEnvironmentVariable('CommanderDriveClientId', $driveClient.ClientId, 'Process')
        [Environment]::SetEnvironmentVariable('CommanderDriveClientSecret', $driveClient.ClientSecret, 'Process')
    } else {
        [Environment]::SetEnvironmentVariable('CommanderDriveClientId', $null, 'Process')
        [Environment]::SetEnvironmentVariable('CommanderDriveClientSecret', $null, 'Process')
    }
    # FILEDO-1987: PublishReadyToRun cuts Commander start time and first-5s UI stalls.
    $cmdOut = & dotnet publish (Join-Path $root "filedo_commander\FileDOCommander.vbproj") `
        -c Release -r win-x64 --self-contained true `
        --configfile (Join-Path $root "filedo_commander\nuget.config") `
        -p:PublishSingleFile=true -p:EnableCompressionInSingleFile=false -p:IncludeNativeLibrariesForSelfExtract=true `
        -p:PublishReadyToRun=true `
        "-p:SatelliteResourceLanguages=en%3Bru%3Buk%3Bde%3Bfr" `
        -p:DebugType=None -p:DebugSymbols=false `
        "-p:BuildStamp=$Stamp" "-p:AssemblyVersion=$guiVersion" `
        -o $cmdPubDir 2>&1
    $cmdPublishExit = $LASTEXITCODE
} finally {
    [Environment]::SetEnvironmentVariable('CommanderDriveClientId', $priorCmdDriveId, 'Process')
    [Environment]::SetEnvironmentVariable('CommanderDriveClientSecret', $priorCmdDriveSecret, 'Process')
    $driveClient.ClientId = ''
    $driveClient.ClientSecret = ''
    $priorCmdDriveId = $null
    $priorCmdDriveSecret = $null
}
if ($cmdPublishExit -ne 0) { Write-Host ""; Write-Host ($cmdOut | Out-String); Fail "Commander publish failed ($cmdPublishExit)" }
if (-not (Test-FileDoPath (Join-Path $cmdPubDir 'filedo_commander.exe'))) { Fail "Commander publish missing filedo_commander.exe" }
Copy-FileDoItem -Source (Join-Path $cmdPubDir 'filedo_commander.exe') -Destination (Join-Path $stage 'filedo_commander.exe') -Replace -Permanent
Copy-FileDoItem -Source (Join-Path $cmdPubDir 'schemes') -Destination (Join-Path $stage 'schemes') -Replace -Permanent
# FILEDO-1534: starter out-of-process column add-on manifests beside the exe.
Copy-FileDoItem -Source (Join-Path $cmdPubDir 'addons') -Destination (Join-Path $stage 'addons') -Replace -Permanent
# FILEDO-1432: the exchange kit's share worker and its .sha256, beside the exe (WORKER-LAUNCH).
Copy-FileDoItem -Source (Join-Path $cmdPubDir 'fms-share-worker') -Destination (Join-Path $stage 'fms-share-worker') -Replace -Permanent
$absent = @(Get-FileDoMissingPath -Path @('fms-share-worker.exe', 'fms-share-worker.exe.sha256' | ForEach-Object { Join-Path $stage "fms-share-worker\$_" }))
if ($absent.Count) { Fail "the stage is missing fms-share-worker\$(Split-Path $absent[0] -Leaf)" }
Remove-FileDoItem -Path $cmdPubDir -Permanent -IgnoreErrors
$cmdFileVersion = Get-FileDoFileVersion -Path (Join-Path $stage "filedo_commander.exe")
if ($cmdFileVersion -ne $guiVersion) { Fail "the staged filedo_commander.exe has PE version '$cmdFileVersion', want '$guiVersion'." }
Write-Host " OK ($cmdDriveWord)"

# --- FileDOShell.dll (the first-level Explorer command, SP-0020 / FILEDO-0875) -
# Default-ON after live Windows 11 verification (FILEDO-0874). When enabled the manifest declares
# the command, and a package that declares a COM class and lacks the DLL installs fine and then
# shows nothing, so the DLL is built and asserted in the package below. Pass
# -ExplorerCommand:$false to omit both the DLL and the declaration for testing.
if ($ExplorerCommand) {
    Write-Host "Building FileDOShell.dll (Explorer command)..." -NoNewline
    $shellOut = Join-Path $outDir "shellext"
    & (Join-Path $root "shellext\build-shellext.ps1") -OutDir $shellOut -FileVersion "$vMaj.$vMin.$vPat.$vBld" | Out-Null
    Copy-FileDoItem -Source (Join-Path $shellOut "FileDOShell.dll") -Destination (Join-Path $stage "FileDOShell.dll") -Replace -Permanent
    Write-Host " OK"
}

Copy-FileDoItem -Source (Join-Path $root "LICENSE") -Destination (Join-Path $stage "LICENSE.txt") -Replace -Permanent
Copy-FileDoItem -Source (Join-Path $root "THIRD-PARTY-NOTICES.txt") -Destination (Join-Path $stage "THIRD-PARTY-NOTICES.txt") -Replace -Permanent
# The in-app help (SP-0168): the pages, their pictures and the help map, beside the exe in help\. A
# packaged run copies them out of the package folder to a readable one before it opens a page, because
# the browser may not read the package's own folder (Help.vb, ReadableCopyOf).
Copy-FileDoItem -Source (Join-Path $root "docs\help") -Destination (Join-Path $stage "help") -Replace -Permanent

# --- logos -------------------------------------------------------------------
function New-Logo([string]$src, [string]$dst, [int]$size) {
    $img = [System.Drawing.Image]::FromFile($src)
    try {
        $bmp = New-Object System.Drawing.Bitmap($size, $size)
        $g = [System.Drawing.Graphics]::FromImage($bmp)
        $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
        $g.SmoothingMode     = [System.Drawing.Drawing2D.SmoothingMode]::HighQuality
        $g.PixelOffsetMode   = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
        $g.Clear([System.Drawing.Color]::Transparent)
        $g.DrawImage($img, 0, 0, $size, $size)
        $g.Dispose()
        $bmp.Save($dst, [System.Drawing.Imaging.ImageFormat]::Png)
        $bmp.Dispose()
    } finally { $img.Dispose() }
}
Write-Host "Generating logos..." -NoNewline
# The product's logos are renditions of the one mark (PRODUCT-IDENTITY): assets\make-product-icons.ps1
# writes them into assets\identity\renditions\msix with their SHA-256 in the identity manifest, and the
# package carries those files byte for byte - nothing here draws or scales the mark, so the tiles cannot
# drift from the MSI, the exes and the site.
$logoSrc = Join-Path $root "assets\identity\renditions\msix"
function Copy-Logo([string]$leaf) {
    $src = Join-Path $logoSrc $leaf
    Copy-FileDoItem -Source $src -Destination (Join-Path $assetsOut $leaf) -Replace -Permanent
}
$baseLogoLeaves = @("Square44x44Logo.png", "Square71x71Logo.png", "Square150x150Logo.png", "StoreLogo.png")
$sizedLogoLeaves = @(foreach ($size in 16, 24, 32, 48, 256) { foreach ($form in '', '_altform-unplated', '_altform-lightunplated') { "Square44x44Logo.targetsize-$size$form.png" } })
# FILEDO-0509: FileDO Commander's own tiles, renditions of its mark, under Assets\Commander\.
$cmdLogoSrc = Join-Path $root "assets\identity\renditions\msix-commander"
$cmdLogoLeaves = @("Square44x44Logo.png", "Square71x71Logo.png", "Square150x150Logo.png") + $sizedLogoLeaves
# Every rendition of both marks is asked for in one call, before the first copy.
$absent = @(Get-FileDoMissingPath -Path @(
    @($baseLogoLeaves + $sizedLogoLeaves | ForEach-Object { Join-Path $logoSrc $_ }) +
    @($cmdLogoLeaves | ForEach-Object { Join-Path $cmdLogoSrc $_ })))
if ($absent.Count) {
    Fail "assets\identity\renditions\$(Split-Path (Split-Path $absent[0] -Parent) -Leaf)\$(Split-Path $absent[0] -Leaf) is missing - run assets\make-product-icons.ps1"
}
foreach ($leaf in $baseLogoLeaves) { Copy-Logo $leaf }

# Windows selects target-size and unplated logo variants only when resources.pri indexes them.
$logoVariants = New-Object System.Collections.Generic.List[string]
foreach ($leaf in $sizedLogoLeaves) {
    Copy-Logo $leaf
    $logoVariants.Add("Assets\$leaf")
}

$cmdAssetsOut = Join-Path $assetsOut "Commander"
New-FileDoDirectory -Path $cmdAssetsOut
foreach ($leaf in $cmdLogoLeaves) {
    $src = Join-Path $cmdLogoSrc $leaf
    Copy-FileDoItem -Source $src -Destination (Join-Path $cmdAssetsOut $leaf) -Replace -Permanent
    if ($leaf -like '*targetsize*') { $logoVariants.Add("Assets\Commander\$leaf") }
}

# The .fd-sec and .fdd file types show their ICON-SET meanings (content.secret-file,
# content.disk-container), not the product mark (SP-0016 T8, ICON-SET rule 7; SP-0004 T6.27): their
# PNGs are cut from the same .ico files the MSI and the classic registration use, so the three
# channels show one picture. The Explorer command (FileDOShell.dll) reads the menu icons from icons\
# beside it, as the classic registration does. The folder holds 9 icons: the 8 mono meanings and
# app.disk-manager (the Disk Manager's plated picture), which the package carries but no manifest entry
# names - the MSIX has no Disk Manager tile - so it is staged and presence-checked like the rest.
$menuIconsSrc = Join-Path $root "assets\menu-icons"
$menuIconsOut = Join-Path $stage "icons"
New-FileDoDirectory -Path $menuIconsOut
foreach ($ico in Get-FileDoListing -Path $menuIconsSrc -Name '*.ico') { Copy-FileDoItem -Source $ico -Destination $menuIconsOut -Replace -Permanent }
$menuIconEntries = @(Get-FileDoListing -Path $menuIconsOut -Name '*.ico' | ForEach-Object { "icons\$(Split-Path $_ -Leaf)" })
if ($menuIconEntries.Count -ne 9) { Fail "assets\menu-icons holds $($menuIconEntries.Count) icons, expected 9 - run filedo_win.exe --write-menu-icons assets\menu-icons" }
function New-TypeLogo([string]$icoPath, [string]$dst, [int]$size) {
    $ico = New-Object System.Drawing.Icon($icoPath, $size, $size)
    try {
        $bmp = $ico.ToBitmap()
        try {
            if ($bmp.Width -ne $size) { Fail "$(Split-Path $icoPath -Leaf) has no $size px image" }
            $bmp.Save($dst, [System.Drawing.Imaging.ImageFormat]::Png)
        } finally { $bmp.Dispose() }
    } finally { $ico.Dispose() }
}
# One logo set per file type: <Base>.png (the name the manifest gives) and <Base>.targetsize-N.png.
# The 256 px image is a PNG inside the .ico, which System.Drawing.Icon skips; it is copied out
# byte for byte. The unqualified 44 px asset the manifest names is scaled from it (the .ico has
# no 44): Windows picks a targetsize form whenever one fits, so that one is the fallback only.
foreach ($type in @(@{ Ico = "content.secret-file.ico"; Base = "SecretFile" },
                    @{ Ico = "content.disk-container.ico"; Base = "DiskContainer" })) {
    $icoPath = Join-Path $menuIconsSrc $type.Ico
    $big = Join-Path $assetsOut "$($type.Base).targetsize-256.png"
    $icoBytes = [System.IO.File]::ReadAllBytes($icoPath)
    $png = $null
    for ($i = 0; $i -lt [BitConverter]::ToUInt16($icoBytes, 4); $i++) {
        $at = 6 + 16 * $i
        if ($icoBytes[$at] -eq 0) {
            $len = [BitConverter]::ToInt32($icoBytes, $at + 8); $off = [BitConverter]::ToInt32($icoBytes, $at + 12)
            $png = New-Object byte[] $len
            [Array]::Copy($icoBytes, $off, $png, 0, $len)
        }
    }
    if (-not $png -or $png[1] -ne 0x50) { Fail "$($type.Ico) carries no 256 px PNG image" }
    [System.IO.File]::WriteAllBytes($big, $png)
    New-Logo $big (Join-Path $assetsOut "$($type.Base).png") 44
    $logoVariants.Add("Assets\$($type.Base).png")
    foreach ($size in 16, 24, 32, 48, 256) {
        $leaf = "$($type.Base).targetsize-$size.png"
        if ($size -ne 256) { New-TypeLogo $icoPath (Join-Path $assetsOut $leaf) $size }
        $logoVariants.Add("Assets\$leaf")
    }
}
foreach ($entry in $menuIconEntries) { $logoVariants.Add($entry) }
Write-Host " OK"

# --- manifest ----------------------------------------------------------------
# msix-manifest.ps1 fills the template and shapes it: the CLI application (-Cli) and the packaged
# Explorer command (default-ON; pass -ExplorerCommand:$false to drop it from the staged manifest).
try {
    $xml = New-FileDOManifest -TemplatePath (Join-Path $msix "AppxManifest.xml") -IdentityName $IdentityName `
        -Publisher $Publisher -PublisherDisplayName $PublisherDisplayName -Version $storeVer -Cli $Cli `
        -ExplorerCommand:$ExplorerCommand
} catch { Fail $_.Exception.Message }
$ns = New-FileDOManifestNs $xml
[System.IO.File]::WriteAllText((Join-Path $stage "AppxManifest.xml"), $xml.OuterXml, (New-Object System.Text.UTF8Encoding($false)))

# A PRI is not cosmetic: without it Windows ignores the targetsize-* and unplated forms above.
# Generate the config on every build (the SDK owns its schema), then index the final staged manifest
# and assets. The manifest remains the Store's language declaration, so assert all five shipped
# languages before and after packing rather than assuming a resource index cannot narrow them.
$expectedResourceLanguages = @('en-us', 'ru', 'uk', 'de', 'fr')
$manifestResourceLanguages = @($xml.SelectNodes('/m:Package/m:Resources/m:Resource', $ns) | ForEach-Object { $_.GetAttribute('Language') })
if (($manifestResourceLanguages -join ',') -cne ($expectedResourceLanguages -join ',')) {
    Fail "manifest Resource languages are '$($manifestResourceLanguages -join ',')', expected '$($expectedResourceLanguages -join ',')'. The PRI must not narrow Store listing reach."
}
$priConfig = Join-Path $outDir 'resources.priconfig.xml'
$priFile = Join-Path $stage 'resources.pri'
# The .fd-sec and .fdd type names (ms-resource in the manifest) come from Strings\<lang>\Resources.resw.
Copy-FileDoItem -Source (Join-Path $msix 'Strings') -Destination (Join-Path $stage 'Strings') -Replace -Permanent
Write-Host "Indexing logo and string resources..." -NoNewline
$priOut = & $makepri createconfig /cf $priConfig /dq en-US /pv 10.0.0 /o 2>&1
if ($LASTEXITCODE -ne 0) { Write-Host ""; Write-Host ($priOut | Out-String); Fail "makepri createconfig failed ($LASTEXITCODE)" }
Remove-FileDOPriPackaging -ConfigPath $priConfig
$priOut = & $makepri new /pr $stage /cf $priConfig /mn (Join-Path $stage 'AppxManifest.xml') /of $priFile /o 2>&1
if ($LASTEXITCODE -ne 0) { Write-Host ""; Write-Host ($priOut | Out-String); Fail "makepri new failed ($LASTEXITCODE)" }
if (-not (Test-FileDoPath $priFile) -or (Get-FileDoFileSize -Path $priFile) -eq 0) { Fail "makepri did not produce a non-empty resources.pri." }
$priDump = Join-Path $outDir 'resources.pridump.xml'
$priOut = & $makepri dump /if $priFile /of $priDump /o 2>&1
if ($LASTEXITCODE -ne 0) { Write-Host ""; Write-Host ($priOut | Out-String); Fail "makepri dump failed ($LASTEXITCODE)" }
$priProblems = @(Test-TypeNamePri -DumpPath $priDump -StringsDir (Join-Path $msix 'Strings'))
if ($priProblems.Count) { Fail "resources.pri: $($priProblems -join '; ')" }
Write-Host " OK"

# --- pack --------------------------------------------------------------------
$suffix  = if ($testMode) { "_LOCALTEST" } else { "" }
$outMsix = Join-Path $outDir "FileDO_$storeVer$suffix.msix"
# FILEDO-1011: the index service never reaches a package; the staged folder is checked before makeappx packs it.
& (Join-Path $root "packaging\check-no-filedoserv.ps1") -Path $stage
if ($LASTEXITCODE -ne 0) { Fail "the index service is in the stage ($stage) - the MSIX must not carry it ($LASTEXITCODE)." }
Write-Host "Packing $outMsix..." -NoNewline
$packOut = & $makeappx pack /o /d $stage /p $outMsix 2>&1
if ($LASTEXITCODE -ne 0) { Write-Host ""; Write-Host ($packOut | Out-String); Fail "makeappx failed ($LASTEXITCODE)" }
Write-Host " OK"

# --- read the packed package back and assert it ------------------------------
# What was asked for is not what was packed until the packed manifest says so.
Write-Host "Verifying the packed manifest..." -NoNewline
$zipEntries = @(Get-FileDoZipEntry -Path $outMsix)
$entries = @($zipEntries | ForEach-Object { [uri]::UnescapeDataString($_.Name).Replace('/', '\') })
$manifestXml = Get-FileDoZipEntryText -Path $outMsix -Entry 'AppxManifest.xml' -Listed $zipEntries
if ($null -eq $manifestXml) { Fail "the package has no AppxManifest.xml." }
$packed = [xml]$manifestXml

$pns = New-Object System.Xml.XmlNamespaceManager($packed.NameTable)
$pns.AddNamespace('m',      'http://schemas.microsoft.com/appx/manifest/foundation/windows10')
$pns.AddNamespace('uap5', 'http://schemas.microsoft.com/appx/manifest/uap/windows10/5')
$pns.AddNamespace('desktop4', 'http://schemas.microsoft.com/appx/manifest/desktop/windows10/4')
$pns.AddNamespace('uap',    'http://schemas.microsoft.com/appx/manifest/uap/windows10')
$pns.AddNamespace('rescap', 'http://schemas.microsoft.com/appx/manifest/foundation/windows10/restrictedcapabilities')
$id = $packed.SelectSingleNode('/m:Package/m:Identity', $pns)
$problems = New-Object System.Collections.ArrayList
if ($id.GetAttribute('Name')      -cne $IdentityName) { [void]$problems.Add("Identity Name is '$($id.GetAttribute('Name'))', expected '$IdentityName'") }
if ($id.GetAttribute('Publisher') -cne $Publisher)    { [void]$problems.Add("Identity Publisher is '$($id.GetAttribute('Publisher'))', expected '$Publisher'") }
if ($id.GetAttribute('Version')   -cne $storeVer)     { [void]$problems.Add("Identity Version is '$($id.GetAttribute('Version'))', expected '$storeVer'") }
if ($id.GetAttribute('ProcessorArchitecture') -ne 'x64') { [void]$problems.Add("ProcessorArchitecture is not x64") }
$pdn = $packed.SelectSingleNode('/m:Package/m:Properties/m:PublisherDisplayName', $pns).InnerText
if ($pdn -cne $PublisherDisplayName) { [void]$problems.Add("PublisherDisplayName is '$pdn', expected '$PublisherDisplayName'") }
$caps = @($packed.SelectNodes('/m:Package/m:Capabilities/*', $pns) | ForEach-Object { $_.GetAttribute('Name') })
if (($caps -join ',') -cne 'runFullTrust') { [void]$problems.Add("capabilities are '$($caps -join ',')', expected exactly runFullTrust (one restricted capability to justify)") }
$apps = @($packed.SelectNodes('/m:Package/m:Applications/m:Application', $pns))
$expectApps = if ($Cli -eq 'none') { 2 } else { 3 }
if ($apps.Count -ne $expectApps) { [void]$problems.Add("$($apps.Count) applications packed, expected $expectApps") }
foreach ($a in $apps) {
    $exe = $a.GetAttribute('Executable')
    if ($entries -notcontains $exe) { [void]$problems.Add("Application $($a.GetAttribute('Id')) names $exe, which is not in the package") }
    $ve = $a.SelectSingleNode('uap:VisualElements', $pns)
    $hiddenApp = $ve.GetAttribute('AppListEntry') -eq 'none'
    if ($hiddenApp -and $Cli -ne 'hidden') { [void]$problems.Add("Application $($a.GetAttribute('Id')) is hidden, which the Store rejects as a headless app") }
    foreach ($attr in 'Square150x150Logo', 'Square44x44Logo') {
        if ($entries -notcontains $ve.GetAttribute($attr)) { [void]$problems.Add("Application $($a.GetAttribute('Id')) references a missing $attr") }
    }
}
foreach ($p in (Test-ApplicationStartup -Manifest $packed)) { [void]$problems.Add($p) }
$fdsecTypes = @($packed.SelectNodes('/m:Package/m:Applications/m:Application[@Id="FileDOGui"]/m:Extensions/uap:Extension[@Category="windows.fileTypeAssociation"]/uap:FileTypeAssociation[@Name="filedo.securecontainer"]/uap:SupportedFileTypes/uap:FileType', $pns) | ForEach-Object { $_.InnerText })
if (($fdsecTypes -join ',') -cne '.fd-sec') {
    [void]$problems.Add("FileDOGui .fd-sec association is '$($fdsecTypes -join ',')', expected .fd-sec")
}
# SP-0004 T6.27: .fdd once, for the GUI app, its logo packed, and no verb - this build cannot mount.
foreach ($p in (Test-DiskContainerAssociation -Manifest $packed -Entries $entries)) { [void]$problems.Add($p) }
foreach ($p in (Test-TypeDisplayName -Manifest $packed)) { [void]$problems.Add($p) }
# SP-0020 / FILEDO-0873 / FILEDO-0875: the Explorer command matches the parameter (default-ON).
# Enabled (default): three distinct CLSIDs ('*' FileDO, 'Directory' FileDOFolder, and Commander on
# 'Directory', 'Directory\Background', and 'Drive'), each agreeing across verb(s), COM class, and
# the DLL's source, with the DLL in the package. Disabled (-ExplorerCommand:$false): neither the
# fileExplorerContextMenus nor the comServer extension, and no FileDOShell.dll.
$shellCpp = Join-Path $root "shellext\FileDOShell.cpp"
$srcClsid = if ($ExplorerCommand) { Get-FileDOShellClsid $shellCpp } else { $null }
$srcFolderClsid = if ($ExplorerCommand) { Get-FileDOShellFolderClsid $shellCpp } else { $null }
$srcCommanderClsid = if ($ExplorerCommand) { Get-FileDOShellCommanderClsid $shellCpp } else { $null }
foreach ($p in (Test-ExplorerCommand -Manifest $packed -Entries $entries -ExplorerCommand ([bool]$ExplorerCommand) -SourceClsid $srcClsid -SourceFolderClsid $srcFolderClsid -SourceCommanderClsid $srcCommanderClsid)) { [void]$problems.Add($p) }
foreach ($need in 'filedo_win.dll', 'coreclr.dll', 'LICENSE.txt', 'THIRD-PARTY-NOTICES.txt', 'Assets\StoreLogo.png', 'help\help-map.json', 'help\en\index.html') {
    if ($entries -notcontains $need) { [void]$problems.Add("$need is not in the package") }
}
foreach ($need in @('resources.pri') + $logoVariants) {
    if ($entries -notcontains $need) { [void]$problems.Add("$need is not in the package") }
}
$packedResourceLanguages = @($packed.SelectNodes('/m:Package/m:Resources/m:Resource', $pns) | ForEach-Object { $_.GetAttribute('Language') })
if (($packedResourceLanguages -join ',') -cne ($expectedResourceLanguages -join ',')) {
    [void]$problems.Add("packed Resource languages are '$($packedResourceLanguages -join ',')', expected '$($expectedResourceLanguages -join ',')'; resources.pri must not narrow Store listing reach")
}
if (-not $testMode -and ($IdentityName -match 'LocalTest' -or $Publisher -match 'LocalTest')) { [void]$problems.Add("a Store package carries the local-test identity") }
# WINDOWS-STORE rule 2 / rung 3: the file offered for upload is unsigned (Microsoft signs at certification).
# A -SelfSign package is signed only after this check, so the entries read here are the unsigned pack in
# every mode; the assertion is made for the Store build, the one that is uploaded.
if (-not $testMode) { foreach ($p in (Test-UnsignedStorePackage -Entries $entries)) { [void]$problems.Add($p) } }
if ($problems.Count) {
    Write-Host " FAILED" -ForegroundColor Red
    $problems | ForEach-Object { Write-Host "  - $_" -ForegroundColor Red }
    Fail "$($problems.Count) problem(s) in the packed manifest; $outMsix must not be uploaded."
}
Write-Host " OK" -ForegroundColor Green

# Signing changes the package bytes. Finish it before writing the integrity sidecar.
if ($SelfSign) {
    $signtool = Find-SdkTool "signtool.exe"
    $friendly = "FileDO MSIX local test (never upload)"
    $cert = Get-ChildItem "Cert:\CurrentUser\My" | Where-Object { $_.Subject -eq $Publisher -and $_.FriendlyName -eq $friendly } | Sort-Object NotAfter | Select-Object -Last 1
    if (-not $cert) {
        $cert = New-SelfSignedCertificate -Type Custom -Subject $Publisher -KeyUsage DigitalSignature -FriendlyName $friendly `
                    -CertStoreLocation "Cert:\CurrentUser\My" `
                    -TextExtension @("2.5.29.37={text}1.3.6.1.5.5.7.3.3", "2.5.29.19={text}")
    }
    & $signtool sign /fd SHA256 /sha1 $cert.Thumbprint $outMsix
    if ($LASTEXITCODE -ne 0) { Fail "signtool failed ($LASTEXITCODE)" }
    $cer = Join-Path $outDir "filedo-localtest.cer"
    Export-Certificate -Cert $cert -FilePath $cer | Out-Null
}

$sha = Get-FileDoSha256 -Path $outMsix -Upper
[System.IO.File]::WriteAllText("$outMsix.sha256", "$sha  $(Split-Path $outMsix -Leaf)`n", [System.Text.Encoding]::ASCII)
Write-Host ("  packed: {0}  ({1:N1} MB)" -f (Split-Path $outMsix -Leaf), ((Get-FileDoFileSize -Path $outMsix) / 1MB))
Write-Host "  sha256: $sha"

# RELEASE-LEDGER 0.5 rule 1/4: the last step of a successful build records it (dev\releases\builds.json). A Store
# package built for a release stamp from its tag with the default Explorer command enabled is a release build;
# the local-test, registered and -ExplorerCommand:$false variants never ship and are test builds. The ledger never
# fails a build, and the exit code release.ps1 reads after this script is left as it was.
$ledgerKind = if (-not $testMode -and $ExplorerCommand -and $PSBoundParameters.ContainsKey('Stamp')) { 'release' } else { 'test' }
$ledgerArtifact = [IO.Path]::GetRelativePath($root, $outMsix).Replace('\', '/')
$ledgerSavedExit = if (Test-Path variable:global:LASTEXITCODE) { $global:LASTEXITCODE } else { 0 }
try {
    $ledgerOut = @(& pwsh -NoProfile -File (Join-Path $root 'packaging\release-ledger.ps1') build -Package filedo-msix -Kind $ledgerKind -Version $storeVer -Artifact $ledgerArtifact 2>&1)
    if ($LASTEXITCODE -eq 0) { Write-Host "  ledger      : $ledgerKind build $storeVer recorded (dev\releases)" }
    else { Write-Host "  ledger      : not recorded (exit $LASTEXITCODE): $($ledgerOut | Select-Object -Last 1)" -ForegroundColor Yellow }
} catch {
    Write-Host "  ledger      : not recorded ($($_.Exception.Message))" -ForegroundColor Yellow
} finally {
    $global:LASTEXITCODE = $ledgerSavedExit
}

# --- what to do with it ------------------------------------------------------
if ($SelfSign) {
    Write-Host ""
    Write-Host "Signed for LOCAL TEST only. To trust + install:" -ForegroundColor Yellow
    Write-Host "  # 1) in an ADMIN PowerShell:"
    Write-Host "  Import-Certificate -FilePath `"$cer`" -CertStoreLocation Cert:\LocalMachine\TrustedPeople"
    Write-Host "  # 2) then:"
    Write-Host "  Add-AppxPackage -Path `"$outMsix`""
    Write-Host "Remove:  Get-AppxPackage $TestIdentity | Remove-AppxPackage"
} elseif ($Register) {
    Get-AppxPackage $TestIdentity -ErrorAction SilentlyContinue | Remove-AppxPackage -ErrorAction SilentlyContinue
    Add-AppxPackage -Register (Join-Path $stage "AppxManifest.xml")
    $pkg = Get-AppxPackage $TestIdentity
    Write-Host ""
    Write-Host "Registered for this user (loose layout, no certificate): $($pkg.PackageFullName)" -ForegroundColor Yellow
    Write-Host "  GUI  : explorer.exe shell:AppsFolder\$($pkg.PackageFamilyName)!FileDOGui   (Add-AppxPackage does not launch)"
    Write-Host "  CLI  : open a NEW terminal and run: filedo -?"
    Write-Host "  Remove: Get-AppxPackage $TestIdentity | Remove-AppxPackage"
} elseif (-not $ExplorerCommand) {
    Write-Host ""
    Write-Host "Unsigned Store package WITHOUT the Explorer command (-ExplorerCommand:`$false) - test build only;" -ForegroundColor Yellow
    Write-Host "do NOT upload it because the listing and docs advertise the Windows 11 Explorer menu:" -ForegroundColor Yellow
    Write-Host "  $outMsix"
} else {
    Write-Host ""
    Write-Host "Unsigned Store package - upload to Partner Center (Microsoft re-signs at certification):" -ForegroundColor Green
    Write-Host "  $outMsix"
    Write-Host "Next: msix\README.md, sections 3-5 (listing import, screenshots, submission)." -ForegroundColor DarkGray
}
