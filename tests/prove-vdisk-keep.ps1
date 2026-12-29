<#
.SYNOPSIS
  Live proof of the stale-row cleanup and the keep-alive watcher (`vd mount <file> keep`).

.DESCRIPTION
  Run from an ELEVATED PowerShell. It builds filedo.exe (amd64) from this tree into the run folder
  and uses that copy - the installed one is not touched.

  Part A (only if the registered container -RealName has a mount row whose block server is gone):
    `vd mount <name>` must clear the stale row and mount the disk (exit 0, the letter exists).
    The disk is left mounted.
  Part B (a scratch 64 MB container in the run folder, never a real disk):
    1. `mount keep` starts a resident watcher and the disk comes up
    2. the block server is killed; the watcher must bring the disk back with a new server
    3. the watcher is still running afterwards
    4. a second watcher for the same container exits at once
    5. `unmount` ends the watcher, and nothing remounts the disk

  Evidence (log, watcher output, built exe) goes to temp\evidence\<run-id>\ (git-ignored, private).
  Exit code: 0 all steps passed, 1 a step failed, 2 could not run (not elevated, build failed, no step
  ran, or the run stopped with no step failed).
#>
param(
  [string]$RealName = 'fddtest',
  [switch]$SkipReal
)

$ErrorActionPreference = 'Continue'
$root = Split-Path $PSScriptRoot -Parent
# FILEDO-1154: set-up, clean-up and questions go through the installed filedo; the checks stay native.
. (Join-Path $root 'scripts\filedo-cli.ps1')
$run = 'keep-' + (Get-Date -Format 'yyyyMMdd-HHmmss')
$out = Join-Path $root "temp\evidence\$run"
New-FileDoDirectory -Path $out
$log = Join-Path $out 'proof.log'
$exe = Join-Path $out 'filedo.exe'
$scratch = Join-Path $out 'scratch.fdd'
$stateDir = Join-Path $env:LOCALAPPDATA 'FileDO\state'
$results = [System.Collections.Generic.List[object]]::new()
$logBuf = [System.Collections.Generic.List[string]]::new()
$stopped = ''

function Flush-Log {
  if ($log -and $logBuf -and $logBuf.Count -gt 0) {
    $text = $logBuf -join "`n"
    $logBuf.Clear()
    try { Add-FileDoLine $log $text } catch { }
  }
}

# CHECK-VERDICT 0.14 item A: the run ends in one test verdict line, with no timestamp before the subject.
function Verdict([int]$code, [string]$why = '') {
  $failedN = @($results | Where-Object { -not $_.Pass }).Count
  $word = switch ($code) { 0 { 'PASS' } 1 { 'FAIL' } default { 'COULD NOT VERIFY' } }
  $line = "keep-proof: $word (run=$($results.Count) skipped=0$(if ($code -eq 1) { " failed=$failedN" })$(if ($code -eq 2 -and $why) { ", $why" }))"
  Write-Host $line
  if ($logBuf) { $logBuf.Add($line) }
  Flush-Log
  exit $code
}

function Say([string]$m) { $l = '{0:HH:mm:ss} {1}' -f (Get-Date), $m; Write-Host $l; $logBuf.Add($l) }
function Step([string]$name, [bool]$ok, [string]$detail = '') {
  $results.Add([pscustomobject]@{ Step = $name; Pass = $ok; Detail = $detail })
  Say ('{0}: {1} {2}' -f ($(if ($ok) { 'PASS' } else { 'FAIL' })), $name, $detail)
}
function Filedo([string[]]$a) {
  Say ("filedo " + ($a -join ' '))
  $o = & $exe --no-history @a 2>&1 | Out-String
  $code = $LASTEXITCODE
  $logBuf.Add($o)
  [pscustomobject]@{ Code = $code; Text = $o }
}
function Rows { try { (Get-Content (Join-Path $stateDir 'vdisk-state.json') -Raw | ConvertFrom-Json).mounts } catch { @() } }
function RowOf([string]$path) { Rows | Where-Object { $_.path -ieq $path } | Select-Object -First 1 }
function ServerUp($row) { if (-not $row) { return $false }; $p = Get-Process -Id $row.server_pid -ErrorAction SilentlyContinue; [bool]$p }
function WaitFor([scriptblock]$cond, [int]$sec) {
  $end = (Get-Date).AddSeconds($sec)
  while ((Get-Date) -lt $end) { if (& $cond) { return $true }; Wait-FileDoDelay -For '500ms' }
  return [bool](& $cond)
}

$admin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $admin) { Write-Host 'Run this from an elevated PowerShell.'; Verdict 2 'not elevated' }

Say "run $run, evidence in $out"
Flush-Log
$oldArch = $env:GOARCH
$env:GOARCH = 'amd64'
try {
  $buildCode = Invoke-FileDoRun -Program 'go' -Arguments @('build', '-o', $exe, './cmd/filedo') -LogPath $log -Append -WorkingDirectory $root -Step 'build-filedo'
} finally { $env:GOARCH = $oldArch }
if ($buildCode -ne 0 -or -not (Test-Path $exe)) { Verdict 2 'the build failed' }
Say "built $exe"

$watcher = $null
try {
  # ---------------------------------------------------------------- Part A
  if (-not $SkipReal) {
    $reg = try { (Get-Content (Join-Path $stateDir 'vd-registry.json') -Raw | ConvertFrom-Json).containers | Where-Object { $_.name -ieq $RealName } } catch { $null }
    $row = if ($reg) { RowOf $reg.path } else { $null }
    if ($reg -and $row -and -not (ServerUp $row)) {
      Say "A: $RealName has a stale row (server pid $($row.server_pid) is gone), letter $($row.letter)"
      $r = Filedo @('vd', 'mount', $RealName)
      $now = RowOf $reg.path
      Step 'A1 mount clears the stale row and mounts' ($r.Code -eq 0 -and (ServerUp $now) -and (Test-Path ($now.letter + '\'))) "exit $($r.Code), letter $($now.letter)"
    } else {
      Say "A: skipped - $RealName has no stale mount row now"
    }
  }

  # ---------------------------------------------------------------- Part B
  $r = Filedo @('vd', 'new', $scratch, '64M')
  if ($r.Code -ne 0) { Step 'B0 create the scratch container' $false $r.Text; throw 'no scratch' }

  $watcher = Start-Process -FilePath $exe -ArgumentList @('--no-history', 'vd', 'mount', $scratch, 'keep') -PassThru -WindowStyle Hidden `
    -RedirectStandardOutput (Join-Path $out 'watcher.out.txt') -RedirectStandardError (Join-Path $out 'watcher.err.txt')
  $up = WaitFor { $x = RowOf $scratch; (ServerUp $x) -and (Test-Path ($x.letter + '\')) } 120
  $first = RowOf $scratch
  Step 'B1 keep mounts the disk' $up "server pid $($first.server_pid), letter $($first.letter)"
  if (-not $up) { throw 'not mounted' }

  Stop-FileDoProcess -ProcessId $first.server_pid -Name 'filedo.exe'
  Say "killed the block server pid $($first.server_pid)"
  $back = WaitFor { $x = RowOf $scratch; $x -and $x.server_pid -ne $first.server_pid -and (ServerUp $x) -and (Test-Path ($x.letter + '\')) } 180
  $second = RowOf $scratch
  Step 'B2 the disk comes back with a new server' $back "new pid $($second.server_pid), letter $($second.letter)"

  $watcher.Refresh()
  Step 'B3 the watcher is still running' (-not $watcher.HasExited)

  $w2 = Start-Process -FilePath $exe -ArgumentList @('--no-history', 'vd', 'mount', $scratch, 'keep') -PassThru -WindowStyle Hidden
  $w2Gone = WaitFor { $w2.Refresh(); $w2.HasExited } 30
  Step 'B4 a second watcher exits at once' $w2Gone
  if (-not $w2Gone) { Stop-FileDoProcess -ProcessId $w2.Id -Name 'filedo.exe' }

  $r = Filedo @('vd', 'unmount', $scratch)
  $ended = WaitFor { $watcher.Refresh(); $watcher.HasExited } 60
  Wait-FileDoDelay -For '15s'
  $stayed = -not (RowOf $scratch)
  Step 'B5 unmount ends the watcher and nothing remounts' ($r.Code -eq 0 -and $ended -and $stayed) "unmount exit $($r.Code), watcher ended=$ended, no row=$stayed"
}
catch { $stopped = "$_"; Say "stopped: $_" }
finally {
  if ($watcher -and -not $watcher.HasExited) { Stop-FileDoProcess -ProcessId $watcher.Id -Name 'filedo.exe' }
  if (RowOf $scratch) { Filedo @('vd', 'unmount', $scratch, 'force') | Out-Null }
  Remove-FileDoItem -Path $scratch -Permanent -IgnoreErrors
}

$failed = @($results | Where-Object { -not $_.Pass }).Count
Say "evidence: $out"
# A failed step outranks a run that stopped early; a stop with no failure proved nothing about the rest.
if ($failed) { Verdict 1 }
if ($stopped) { Verdict 2 "stopped: $stopped" }
if ($results.Count -eq 0) { Verdict 2 'no step ran' }
Verdict 0
