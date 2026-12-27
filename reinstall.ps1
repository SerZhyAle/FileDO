#Requires -Version 7.0
# ============================================================================
#  FileDO - fast local reinstall: build and install, NO tests.
#
#  For putting already-verified changes to work on this PC: FileDO (CLI and
#  window), FileDO Commander and the FileDO service. It runs no smoke test, no
#  go test and no self-test - the gate stays in `build.ps1 -Test` and
#  release.ps1. It commits, tags and publishes nothing.
#
#  Usage:
#    reinstall.bat               # build, then install over the current copy
#    reinstall.bat -SkipBuild    # install the newest setup already in dist\
#    reinstall.bat -NoService    # leave the FileDOServ service as it is
#
#  Exit codes: 0 = installed, 1 = build or install failed, 2 = could not start
#  (nothing was installed).
# ============================================================================
[CmdletBinding()]
param(
    [switch]$SkipBuild,
    [switch]$NoService
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0
$root = $PSScriptRoot
Set-Location $root

$programDir = Join-Path $env:ProgramFiles 'FileDO'
$commanderDir = Join-Path $env:ProgramFiles 'FileDO Commander'
$serviceExe = Join-Path $root 'dist\filedoserv\filedoserv.exe'
$clock = [System.Diagnostics.Stopwatch]::StartNew()

$stamp = Get-Date -Format 'yyMMddHHmm'
$logDir = Join-Path $root "temp\evidence\reinstall-$stamp"
New-Item -ItemType Directory -Force $logDir | Out-Null

function Stop-Reinstall([int]$Code, [string]$Message) {
    Write-Host "reinstall: FAILED - $Message" -ForegroundColor Red
    Write-Host "  logs: $logDir"
    exit $Code
}

# Runs one build script under the shared build lock; its output goes to a log.
function Invoke-BuildStep([string]$Name, [string[]]$ScriptArgs) {
    $log = Join-Path $logDir "$Name.log"
    Write-Host "Building $Name (log: $log) ..."
    if (Get-Command filedo -ErrorAction SilentlyContinue) {
        & filedo run --lock (Join-Path $root 'temp\build.filedo.lock') --lock-wait 20m --log $log -- pwsh -NoProfile -File @ScriptArgs
    } else {
        & pwsh -NoProfile -File @ScriptArgs *> $log
    }
    if ($LASTEXITCODE -ne 0) { Stop-Reinstall 1 "$Name build failed, see $log" }
}

$serviceInstalled = [bool](Get-Service FileDOServ -ErrorAction SilentlyContinue)
$withService = $serviceInstalled -and -not $NoService

if (-not $SkipBuild) {
    Invoke-BuildStep 'filedo' @((Join-Path $root 'build.ps1'), '-Msi', '-Version', $stamp)
    if ($withService) {
        Invoke-BuildStep 'filedoserv' @((Join-Path $root 'scripts\build-filedoserv.ps1'), '-Version', $stamp)
    }
    $setup = Join-Path $root "dist\FileDO-$stamp-setup.exe"
} else {
    $setup = Get-ChildItem (Join-Path $root 'dist') -Filter 'FileDO-*-setup.exe' -ErrorAction SilentlyContinue |
        Sort-Object Name | Select-Object -Last 1 -ExpandProperty FullName
}
if (-not $setup -or -not (Test-Path -LiteralPath $setup)) { Stop-Reinstall 2 'no setup EXE in dist\' }
if ($withService -and -not (Test-Path -LiteralPath $serviceExe)) { Stop-Reinstall 2 "$serviceExe is not built" }

# ---- Close the installed windows, remembering what to start again ------------
function Get-InstalledProcess([string]$Name, [string]$Dir) {
    @(Get-Process -Name $Name -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -and $_.Path.StartsWith("$Dir\", [StringComparison]::OrdinalIgnoreCase) })
}

$gui = @(Get-InstalledProcess 'filedo_win' $programDir)
$guiInTray = [bool]($gui | Where-Object { $_.CommandLine -match '--tray' })
$commander = @(Get-InstalledProcess 'filedo_commander' $commanderDir)

if ($gui.Count) {
    Write-Host 'Closing FileDO (running jobs stop at a safe point) ...'
    $p = Start-Process (Join-Path $programDir 'filedo_win.exe') -ArgumentList '--safe-exit', '--wait', '45' -PassThru -Wait
    if ($p.ExitCode -ne 0) { Stop-Reinstall 2 'FileDO did not close' }
}
if ($commander.Count) {
    Write-Host 'Closing FileDO Commander ...'
    foreach ($c in $commander) { [void]$c.CloseMainWindow() }
    $commander | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue
    if (@(Get-InstalledProcess 'filedo_commander' $commanderDir).Count) {
        Stop-Reinstall 2 'FileDO Commander is still open (it may be asking about running jobs)'
    }
}

# ---- One elevated step: setup, then the service -------------------------------
Write-Host "Installing $(Split-Path $setup -Leaf) ..."
$resultFile = Join-Path $logDir 'install.result.txt'
$elevated = Join-Path $logDir 'install-elevated.ps1'
$q = { param($s) "'" + $s.Replace("'", "''") + "'" }
$lines = @(
    '$p = Start-Process ' + (& $q $setup) + " -ArgumentList '/quiet', '/norestart', '/log', " +
        (& $q "`"$(Join-Path $logDir 'setup.log')`"") + ' -PassThru -Wait'
    'Set-Content ' + (& $q $resultFile) + ' "setup=$($p.ExitCode)"'
)
if ($withService) {
    $lines += 'if ($p.ExitCode -in 0, 3010) {'
    $lines += '    & ' + (& $q $serviceExe) + ' install *> ' + (& $q (Join-Path $logDir 'filedoserv-install.log'))
    $lines += '    Add-Content ' + (& $q $resultFile) + ' "service=$LASTEXITCODE"'
    $lines += '}'
}
Set-Content -LiteralPath $elevated -Value $lines
Start-Process pwsh -Verb RunAs -Wait -WindowStyle Hidden -ArgumentList '-NoProfile', '-File', "`"$elevated`""

if (-not (Test-Path -LiteralPath $resultFile)) { Stop-Reinstall 1 'the elevated step reported nothing' }
$result = @{}
foreach ($line in Get-Content -LiteralPath $resultFile) { $k, $v = $line -split '=', 2; $result[$k] = [int]$v }
if ($result['setup'] -notin 0, 3010) { Stop-Reinstall 1 "setup exit code $($result['setup']), see setup.log" }
if ($withService -and $result['service'] -ne 0) { Stop-Reinstall 1 'the service was not reinstalled, see filedoserv-install.log' }

# ---- Start again what was running, and show what is installed now -------------
if ($gui.Count) {
    $exe = Join-Path $programDir 'filedo_win.exe'
    if ($guiInTray) { Start-Process $exe -ArgumentList '--startup', '--tray' } else { Start-Process $exe }
}
if ($commander.Count) { Start-Process (Join-Path $commanderDir 'filedo_commander.exe') }

Write-Host ''
$installed = @(
    Join-Path $programDir 'filedo.exe'
    Join-Path $programDir 'filedo_win.exe'
    Join-Path $commanderDir 'filedo_commander.exe'
    Join-Path $env:ProgramFiles 'FileDO Service\filedoserv.exe'
)
foreach ($file in $installed) {
    if (Test-Path -LiteralPath $file) {
        Write-Host ('  {0,-22} {1}' -f (Split-Path $file -Leaf), (Get-Item -LiteralPath $file).VersionInfo.FileVersion)
    }
}
if (-not $serviceInstalled) { Write-Host '  FileDOServ is not installed here - left alone.' }
if ($result['setup'] -eq 3010) { Write-Host 'Windows wants a restart to finish (exit 3010).' -ForegroundColor Yellow }
Write-Host ('reinstall: OK in {0:N0} s (not tested)' -f $clock.Elapsed.TotalSeconds) -ForegroundColor Green
exit 0
