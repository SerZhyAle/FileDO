<#
.SYNOPSIS
  Proves FileDO Commander's sign-in to the device exchange against the exchange lab's local test server (FILEDO-0451).

.DESCRIPTION
  Builds FMS_Win's exchange-fault-fixture (exchange-server/cmd/exchange-fault-fixture in the FMS_Win checkout, 64-bit
  Go) into a run folder, copies filedo_commander.exe there and runs "filedo_commander.exe --selftest" with
  FILEDO_EXCHANGE_FIXTURE naming the fixture. The self-test starts the fixture on loopback itself (SelfTestExchange.vb):
  sign-in from an invitation file, a QR picture and the connection text; a wrong password; the device list (online
  first, this PC marked); a text search of the settings folder for the device id, login and password; a revoked device
  that asks again; sign-out; and the same address with a new key that asks again. It also sends three files and a
  folder (one zip) to the server's peer device and receives a file the peer sends (FILEDO-0453). FILEDO-0452 adds
  real SFTP resources of that peer, direct and tunnel-only, with copy in and out, Stop, connection loss, host-key
  refusal and PIN authorization. FILEDO-1567 adds personal-mode self-test rows covering linking, linked-device places,
  removal, same-PC auto-join and Undo, personal commands and mode, offered storage, and Recycle Bin deletion. Pass
  -VerifyLog to validate an existing self-test log without building or launching the fixture. The self-test uses a
  scratch folder and a scratch HKCU key and removes both; this script checks the real store key was not created.

  Evidence (the self-test log) goes to temp\evidence\commander-exchange-<id>\ (git-ignored).
  Exit code: 0 every row passed and the server rows ran; 1 a row failed; 2 could not verify (no Go, no fixture
  source, no Commander, no log, or required rows did not run).
#>
param(
  [string]$Commander = '',
  [string]$FmsRoot = 'P:\WINDOWS\FastMediaSorter_Lite',
  [string]$VerifyLog = ''
)

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
. (Join-Path $root 'scripts\filedo-cli.ps1')
$test = $null
$realKeyBefore = $false
$realKeyAfter = $false
if ($VerifyLog) {
  if (-not (Test-FileDoPath -Path $VerifyLog -PathType Leaf)) {
    Write-Host "prove-commander-exchange: COULD NOT VERIFY (no log $VerifyLog)"
    exit 2
  }
  $log = $VerifyLog
} else {
  if (-not $Commander) { $Commander = Join-Path $root 'dist\bin\filedo_commander.exe' }
  $fixtureSource = Join-Path $FmsRoot 'exchange-server'
  if (-not (Test-FileDoPath -Path $Commander -PathType Leaf)) { Write-Host "prove-commander-exchange: COULD NOT VERIFY (no $Commander; run build.ps1 first)"; exit 2 }
  if (-not (Test-FileDoPath -Path (Join-Path $fixtureSource 'cmd\exchange-fault-fixture'))) {
    Write-Host "prove-commander-exchange: COULD NOT VERIFY (no fixture source under $fixtureSource)"; exit 2
  }
  $go = @(@($env:ProgramW6432, $env:ProgramFiles) | Where-Object { $_ } | ForEach-Object { Join-Path $_ 'Go\bin\go.exe' }) +
        @(Get-Command go -All -ErrorAction SilentlyContinue | ForEach-Object Source) |
        Where-Object { (Test-FileDoPath -Path $_) -and ((& $_ env GOHOSTARCH) -eq 'amd64') } | Select-Object -First 1
  if (-not $go) { Write-Host 'prove-commander-exchange: COULD NOT VERIFY (no 64-bit Go toolchain)'; exit 2 }

  $run = Join-Path $root ('temp\evidence\commander-exchange-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
  New-FileDoDirectory -Path $run
  $realKeyBefore = [bool][Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Software\FileDO\Commander\Exchange')

  $saved = @{ GOARCH = $env:GOARCH; CGO_ENABLED = $env:CGO_ENABLED; FIX = $env:FILEDO_EXCHANGE_FIXTURE }
  Push-Location $fixtureSource
  try {
    $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
    & $go build -buildvcs=false -o (Join-Path $run 'fixture.exe') ./cmd/exchange-fault-fixture
    if ($LASTEXITCODE -ne 0) { Write-Host 'prove-commander-exchange: COULD NOT VERIFY (go build of the fixture failed)'; exit 2 }
  } finally {
    Pop-Location
    $env:GOARCH = $saved.GOARCH; $env:CGO_ENABLED = $saved.CGO_ENABLED
  }

  Copy-FileDoItem -Source $Commander -Destination $run -Replace -Permanent
  $schemes = Join-Path (Split-Path $Commander) 'schemes'
  if (Test-FileDoPath -Path $schemes) { Copy-FileDoItem -Source $schemes -Destination (Join-Path $run 'schemes') -Replace -Permanent }
  $worker = Join-Path (Split-Path $Commander) 'fms-share-worker'
  if (-not (Test-FileDoPath -Path (Join-Path $worker 'fms-share-worker.exe') -PathType Leaf)) {
    Write-Host "prove-commander-exchange: COULD NOT VERIFY (no fms-share-worker\fms-share-worker.exe beside $Commander; run build.ps1 first)"
    exit 2
  }
  Copy-FileDoItem -Source $worker -Destination (Join-Path $run 'fms-share-worker') -Replace -Permanent
  $env:FILEDO_EXCHANGE_FIXTURE = Join-Path $run 'fixture.exe'
  try {
    $test = Start-Process (Join-Path $run 'filedo_commander.exe') -ArgumentList '--selftest' -PassThru -Wait -WindowStyle Hidden
  } finally {
    $env:FILEDO_EXCHANGE_FIXTURE = $saved.FIX
  }
  $log = Join-Path $run 'filedo_commander_selftest.log'
  if (-not (Test-FileDoPath -Path $log)) { Write-Host "prove-commander-exchange: COULD NOT VERIFY (no self-test log, exit $($test.ExitCode))"; exit 2 }
}
$lines = Get-Content -LiteralPath $log
$exch = @($lines | Where-Object { $_ -match '^(PASS|FAIL)\s+exch:' })
$server = @($exch | Where-Object { $_ -match 'exch:(server|fixture)-' })
$passedNames = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
$failedLines = [System.Collections.Generic.List[string]]::new()
foreach ($line in $lines) {
  if ($line -match '^PASS\s+(\S+)(?:\s+-\s+.*)?$') {
    [void]$passedNames.Add($Matches[1])
  } elseif ($line -match '^FAIL\s+') {
    $failedLines.Add($line)
  }
}
$exch | ForEach-Object { Write-Host "  $_" }
if (-not $VerifyLog) {
  $realKeyAfter = [bool][Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Software\FileDO\Commander\Exchange')
  if ($realKeyAfter -and -not $realKeyBefore) { Write-Host 'prove-commander-exchange: FAIL (the self-test created the real store key)'; exit 1 }
}
if ($failedLines.Count -gt 0 -or ($null -ne $test -and $test.ExitCode -ne 0)) {
  $failedLines | ForEach-Object { Write-Host "  $_" }
  $exitNote = if ($null -ne $test) { "self-test exit $($test.ExitCode); " } else { '' }
  Write-Host "prove-commander-exchange: FAIL (${exitNote}log $log)"; exit 1
}
if ($server.Count -lt 21) { Write-Host "prove-commander-exchange: COULD NOT VERIFY (only $($server.Count) server rows ran)"; exit 2 }
$requiredFolders = @('peer','directory','direct-list','tunnel-list','copy-out','copy-in','archive-bridge','mkdir-delete','rename','stop',
  'dropped-copy','reconnect','direct-key-refused','tunnel-key-refused','unsupported','wrong-pin','pin-once',
  'temporary-copy','credentials-not-stored','removed-forgets-pin')
$missingFolders = @($requiredFolders | Where-Object { -not $passedNames.Contains("exch:server-folder-$_") })
if ($missingFolders.Count -gt 0) {
  Write-Host "prove-commander-exchange: COULD NOT VERIFY (missing folder rows: $($missingFolders -join ', '))"; exit 2
}
$requiredPublish = @('on-starts-worker','list','pin-refused-without-pin','pin-allowed-with-pin','unpublish-one','unpublish-all','off-stops-worker','pin-not-stored')
$missingPublish = @($requiredPublish | Where-Object { -not $passedNames.Contains("exch:server-publish-$_") })
if ($missingPublish.Count -gt 0) {
  Write-Host "prove-commander-exchange: COULD NOT VERIFY (missing publish rows: $($missingPublish -join ', '))"; exit 2
}
$requiredPersonal = @(
  'circle:unlinked-pc-creates-nothing',
  'circle:snapshot-states-and-ordering',
  'circle:notices-single-coalesced-and-diff',
  'circle:non-owner-blocked',
  'circle:server-without-feature-and-secret-hygiene',
  'link:invite-renew-save-and-close',
  'link:signed-out-join-no-credentials',
  'link:sas-join-and-abort',
  'link:sas-approver-and-dialog',
  'cli-circle:link-out-private-and-removed',
  'cli-circle:link-from-joins-and-erases',
  'linked:unlinked-bar-empty',
  'linked:bar-online-first',
  'linked:root-lists-offered',
  'linked:row-opens-folder',
  'linked:one-storage-at-once',
  'linked:way-back',
  'linked:refusals',
  'linked:other-sign-in-shows-none',
  'mydev:rows-ids-presence-and-live-updates',
  'mydev:open-files-control-and-recent-log',
  'mydev:remove-confirm-rotate-and-account-guards',
  'mydev:main-window-join-notices',
  'cli-circle:devices-rows',
  'cli-circle:device-remove',
  'local-handover:no-sibling-silent-and-later-tick',
  'local-handover:enroll-reuse-and-account-mismatch',
  'local-handover:single-enroll-three-callers',
  'local-handover:undo-persists-stale-guard-and-grants',
  'personal:member-runs-stranger-refused',
  'personal:no-question-while-off',
  'personal:stored-settings-unchanged',
  'personal:grant-survives-round-trip',
  'personal:settings-advanced-choice-and-import-refused',
  'cli-circle:mode-switch-notice-and-t5',
  'offered:before-link-and-strict-no-worker-no-role',
  'offered:share-manager-single-producer-and-withdraw',
  'offered:traversal-secrets-and-real-junction',
  'offered:win-untouched-live-and-no-reset',
  'offered:win-share-manager-handover',
  'devices:delete-question-bin',
  'devices:delete-question-permanent',
  'devices:delete-folder-whole',
  'devices:delete-folder-fallback',
  'circle:vector-07-behind-r50-r52',
  'circle:vector-07-handover-r51',
  'circle:vector-07-older-build-r53',
  'mydev:behind-relink-w38-and-r53',
  'link:behind-join-only-w38-and-r52',
  'local-handover:behind-stops-server-and-epoch-restarts-r52',
  'cli-circle:link-out-behind-refused'
)
$missingPersonal = @($requiredPersonal | Where-Object { -not $passedNames.Contains($_) })
if ($missingPersonal.Count -gt 0) {
  Write-Host "prove-commander-exchange: COULD NOT VERIFY (missing personal-mode rows: $($missingPersonal -join ', '))"; exit 2
}
Write-Host "prove-commander-exchange: PASS ($($exch.Count) exchange rows, $($server.Count) against the server, $($requiredPersonal.Count) personal-mode rows; log $log)"
exit 0
