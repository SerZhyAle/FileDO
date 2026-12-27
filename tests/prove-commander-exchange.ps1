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
  refusal and PIN authorization. The self-test uses a scratch folder
  and a scratch HKCU key and removes both; this script checks the real store key was not created.

  Evidence (the self-test log) goes to temp\evidence\commander-exchange-<id>\ (git-ignored).
  Exit code: 0 every row passed and the server rows ran; 1 a row failed; 2 could not verify (no Go, no fixture
  source, no Commander, no log, or the server rows did not run).
#>
param(
  [string]$Commander = '',
  [string]$FmsRoot = 'P:\WINDOWS\FastMediaSorter_Lite'
)

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
. (Join-Path $root 'scripts\filedo-cli.ps1')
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
$lines = Get-Content -LiteralPath $log
$exch = @($lines | Where-Object { $_ -match '^(PASS|FAIL)\s+exch:' })
$server = @($exch | Where-Object { $_ -match 'exch:(server|fixture)-' })
$exch | ForEach-Object { Write-Host "  $_" }
$realKeyAfter = [bool][Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Software\FileDO\Commander\Exchange')
if ($realKeyAfter -and -not $realKeyBefore) { Write-Host 'prove-commander-exchange: FAIL (the self-test created the real store key)'; exit 1 }
if (@($exch | Where-Object { $_ -like 'FAIL*' }).Count -gt 0 -or $test.ExitCode -ne 0) {
  $lines | Where-Object { $_ -like 'FAIL*' } | ForEach-Object { Write-Host "  $_" }
  Write-Host "prove-commander-exchange: FAIL (self-test exit $($test.ExitCode); log $log)"; exit 1
}
if ($server.Count -lt 21) { Write-Host "prove-commander-exchange: COULD NOT VERIFY (only $($server.Count) server rows ran)"; exit 2 }
$requiredFolders = @('peer','directory','direct-list','tunnel-list','copy-out','copy-in','archive-bridge','mkdir-delete','rename','stop',
  'dropped-copy','reconnect','direct-key-refused','tunnel-key-refused','unsupported','wrong-pin','pin-once',
  'temporary-copy','credentials-not-stored','removed-forgets-pin')
$missingFolders = @($requiredFolders | Where-Object { "PASS  exch:server-folder-$_" -notin $server })
if ($missingFolders.Count -gt 0) {
  Write-Host "prove-commander-exchange: COULD NOT VERIFY (missing folder rows: $($missingFolders -join ', '))"; exit 2
}
$requiredPublish = @('on-starts-worker','list','pin-refused-without-pin','pin-allowed-with-pin','unpublish-one','unpublish-all','off-stops-worker','pin-not-stored')
$missingPublish = @($requiredPublish | Where-Object { "PASS  exch:server-publish-$_" -notin $server })
if ($missingPublish.Count -gt 0) {
  Write-Host "prove-commander-exchange: COULD NOT VERIFY (missing publish rows: $($missingPublish -join ', '))"; exit 2
}
Write-Host "prove-commander-exchange: PASS ($($exch.Count) exchange rows, $($server.Count) against the server; log $log)"
exit 0
