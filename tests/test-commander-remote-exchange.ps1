#Requires -Version 7.0
<#
.SYNOPSIS
  Reusable verification harness for FileDO Commander's remote exchange device folders (FILEDO-1624).

.DESCRIPTION
  Supports two modes:
    -UseFixture : runs tests/prove-commander-exchange.ps1 against FMS_Win's loopback exchange-fault-fixture
                  and parses every exch:server-folder-* row into per-step PASS/FAIL/COULD NOT VERIFY output.
    Live (default) : invokes filedo_commander.exe --probe-remote-exchange against a real signed-in exchange
                  account and online published remote folder, creating and cleaning up an isolated scratch
                  subfolder to verify browse, mkdir, copy-in, rename, copy-out (SHA-256), error handling,
                  delete cleanup, PIN gate, and zero secret/PIN leakage.

  Protected folder PINs are accepted only via -PinFile or -PinEnv and passed solely through the
  FILEDO_REMOTE_PROBE_PIN environment variable (scrubbed in finally). Nothing secret is written to logs
  or evidence reports.

  Exit codes: 0 PASS, 1 FAIL, 2 COULD NOT VERIFY.
#>
[CmdletBinding()]
param(
    [switch]$UseFixture,
    [string]$Commander = '',
    [string]$FmsRoot = 'P:\WINDOWS\FastMediaSorter_Lite',
    [string]$DeviceName = '',
    [string]$ResourceName = '',
    [string]$PinFile = '',
    [string]$PinEnv = '',
    [string]$ScratchPrefix = '_filedo_remote_probe_',
    [switch]$ReadOnly,
    [switch]$TestWrongPin,
    [ValidateRange(10, 300)][int]$TimeoutSeconds = 45,
    [string]$EvidenceDir = '',
    [switch]$Json
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
. (Join-Path $root 'scripts\filedo-cli.ps1')

if (-not $Commander) { $Commander = Join-Path $root 'dist\bin\filedo_commander.exe' }
if (-not $EvidenceDir) {
    $stamp = (Get-Date).ToString('yyMMdd-HHmmss')
    $id = [guid]::NewGuid().ToString('N').Substring(0, 6)
    $EvidenceDir = Join-Path $root "temp\evidence\commander-remote-exchange-$stamp-$id"
}
New-FileDoDirectory -Path $EvidenceDir
$reportPath = Join-Path $EvidenceDir 'report.json'

function Test-EvidenceSecrets([string]$Dir, [string]$PinNeedle) {
    $hits = [System.Collections.Generic.List[string]]::new()
    if (-not (Test-FileDoPath -Path $Dir)) { return $hits }
    $files = @(Get-FileDoListing -Path $Dir -Recurse -Type file)
    foreach ($f in $files) {
        try {
            $item = Get-Item -LiteralPath $f -ErrorAction Stop
            if ($item.Length -gt 8MB) { continue }
            $content = [IO.File]::ReadAllText($f)
        } catch {
            continue
        }
        if ($PinNeedle -and $content.Contains($PinNeedle, [StringComparison]::Ordinal)) {
            $hits.Add("$(Split-Path $f -Leaf): matched supplied PIN")
        }
        if ($content.Contains('fmsexch1:', [StringComparison]::Ordinal)) {
            $hits.Add("$(Split-Path $f -Leaf): contained fmsexch1: connection string")
        }
        if ($content -match '(?i)Bearer\s+[A-Za-z0-9._\-]{12,}') {
            $hits.Add("$(Split-Path $f -Leaf): contained Bearer token")
        }
        if ($content -match '(?i)"password"\s*:\s*"[^"]+"') {
            $hits.Add("$(Split-Path $f -Leaf): contained non-empty password field")
        }
    }
    return $hits
}

function Emit-Report($ReportObj) {
    $jsonText = $ReportObj | ConvertTo-Json -Depth 6
    [IO.File]::WriteAllText($reportPath, $jsonText, [Text.UTF8Encoding]::new($false))
    if ($Json) {
        Write-Output $jsonText
    } else {
        foreach ($s in @($ReportObj.steps)) {
            Write-Host ("  [{0}] {1} - {2}" -f $s.status, $s.id, $s.detail)
        }
        Write-Host ("test-commander-remote-exchange: {0} (mode={1}, pass={2}, fail={3}, cnv={4}, exempt={5}; report={6})" -f
            $ReportObj.verdict, $ReportObj.mode, $ReportObj.counts.pass, $ReportObj.counts.fail,
            $ReportObj.counts.couldNotVerify, $ReportObj.counts.exempt, $reportPath)
    }
    switch ($ReportObj.verdict) {
        'PASS' { exit 0 }
        'FAIL' { exit 1 }
        default { exit 2 }
    }
}

function New-Step([string]$Id, [string]$Status, [string]$Detail, [long]$ElapsedMs = 0) {
    return [ordered]@{
        id = $Id
        status = $Status
        detail = $Detail
        elapsedMs = $ElapsedMs
    }
}

function Build-SummaryReport([string]$Mode, [array]$Steps, $TargetObj = $null) {
    $passCount = @($Steps | Where-Object { $_.status -eq 'PASS' }).Count
    $failCount = @($Steps | Where-Object { $_.status -eq 'FAIL' }).Count
    $cnvCount = @($Steps | Where-Object { $_.status -eq 'COULD NOT VERIFY' }).Count
    $exemptCount = @($Steps | Where-Object { $_.status -eq 'EXEMPT' }).Count
    $verdict = if ($failCount -gt 0) { 'FAIL' } elseif ($cnvCount -gt 0) { 'COULD NOT VERIFY' } else { 'PASS' }
    return [ordered]@{
        schemaVersion = 1
        mode = $Mode
        verdict = $verdict
        target = $TargetObj
        counts = [ordered]@{
            pass = $passCount
            fail = $failCount
            couldNotVerify = $cnvCount
            exempt = $exemptCount
        }
        steps = @($Steps)
    }
}

if (-not (Test-FileDoPath -Path $Commander -PathType Leaf)) {
    $modeName = if ($UseFixture) { 'fixture' } else { 'live' }
    $missing = @(New-Step -Id 'commander-binary' -Status 'COULD NOT VERIFY' -Detail "Commander binary not found: $Commander")
    Emit-Report (Build-SummaryReport -Mode $modeName -Steps $missing)
}

if ($UseFixture) {
    $fixtureScript = Join-Path $PSScriptRoot 'prove-commander-exchange.ps1'
    if (-not (Test-FileDoPath -Path $fixtureScript -PathType Leaf)) {
        Emit-Report (Build-SummaryReport -Mode 'fixture' -Steps @(New-Step -Id 'fixture-script' -Status 'COULD NOT VERIFY' -Detail "Missing $fixtureScript"))
    }
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $output = & pwsh -NoProfile -File $fixtureScript -Commander $Commander -FmsRoot $FmsRoot 2>&1
    $exitCode = $LASTEXITCODE
    $sw.Stop()
    $outText = ($output | ForEach-Object { [string]$_ }) -join "`n"
    $fixtureLog = Join-Path $EvidenceDir 'fixture-output.log'
    [IO.File]::WriteAllText($fixtureLog, $outText, [Text.UTF8Encoding]::new($false))

    $steps = [System.Collections.Generic.List[object]]::new()
    foreach ($line in ($outText -split "`r?`n")) {
        if ($line -match '^\s*(PASS|FAIL)\s+(exch:[^\s]+)(?:\s+-\s+(.*))?$') {
            $steps.Add((New-Step -Id $Matches[2] -Status $Matches[1] -Detail ([string]$Matches[3])))
        }
    }
    if ($steps.Count -eq 0) {
        $st = if ($exitCode -eq 1) { 'FAIL' } else { 'COULD NOT VERIFY' }
        $steps.Add((New-Step -Id 'fixture-run' -Status $st -Detail "prove-commander-exchange exited $exitCode" -ElapsedMs $sw.ElapsedMilliseconds))
    } elseif ($exitCode -ne 0 -and @($steps | Where-Object { $_.status -eq 'FAIL' }).Count -eq 0) {
        $st = if ($exitCode -eq 1) { 'FAIL' } else { 'COULD NOT VERIFY' }
        $steps.Add((New-Step -Id 'fixture-exit' -Status $st -Detail "prove-commander-exchange exited $exitCode" -ElapsedMs $sw.ElapsedMilliseconds))
    }
    $leaks = Test-EvidenceSecrets -Dir $EvidenceDir -PinNeedle ''
    if ($leaks.Count -gt 0) {
        $steps.Add((New-Step -Id 'no-secret-leak' -Status 'FAIL' -Detail ($leaks -join '; ')))
    } else {
        $steps.Add((New-Step -Id 'no-secret-leak' -Status 'PASS' -Detail 'no secret/PIN patterns found in evidence'))
    }
    Emit-Report (Build-SummaryReport -Mode 'fixture' -Steps $steps.ToArray())
}

# Live mode: read PIN only from -PinFile or -PinEnv (never a CLI arg).
$pin = ''
if ($PinFile) {
    if (-not (Test-FileDoPath -Path $PinFile -PathType Leaf)) {
        Emit-Report (Build-SummaryReport -Mode 'live' -Steps @(New-Step -Id 'pin-input' -Status 'COULD NOT VERIFY' -Detail "PinFile not found: $PinFile"))
    }
    $pin = ([IO.File]::ReadAllText($PinFile)).Trim()
} elseif ($PinEnv) {
    $envVal = [Environment]::GetEnvironmentVariable($PinEnv)
    if ($null -eq $envVal) {
        Emit-Report (Build-SummaryReport -Mode 'live' -Steps @(New-Step -Id 'pin-input' -Status 'COULD NOT VERIFY' -Detail "PinEnv variable is not set: $PinEnv"))
    }
    $pin = $envVal.Trim()
}

$probeReportPath = Join-Path $EvidenceDir 'probe-report.json'
$probeArgs = [System.Collections.Generic.List[string]]::new()
$probeArgs.Add('--probe-remote-exchange')
$probeArgs.Add('--out')
$probeArgs.Add($probeReportPath)
if ($DeviceName) { $probeArgs.Add('--device'); $probeArgs.Add($DeviceName) }
if ($ResourceName) { $probeArgs.Add('--resource'); $probeArgs.Add($ResourceName) }
if ($ScratchPrefix) { $probeArgs.Add('--scratch-prefix'); $probeArgs.Add($ScratchPrefix) }
if ($ReadOnly) { $probeArgs.Add('--read-only') }
if ($TestWrongPin) { $probeArgs.Add('--test-wrong-pin') }
$probeArgs.Add('--timeout')
$probeArgs.Add([string]$TimeoutSeconds)

$savedPinEnv = [Environment]::GetEnvironmentVariable('FILEDO_REMOTE_PROBE_PIN')
$proc = $null
try {
    if ($pin) {
        [Environment]::SetEnvironmentVariable('FILEDO_REMOTE_PROBE_PIN', $pin)
    } else {
        [Environment]::SetEnvironmentVariable('FILEDO_REMOTE_PROBE_PIN', $null)
    }
    $proc = Start-Process -FilePath $Commander -ArgumentList $probeArgs -PassThru -Wait -WindowStyle Hidden
} finally {
    [Environment]::SetEnvironmentVariable('FILEDO_REMOTE_PROBE_PIN', $savedPinEnv)
}

if (-not (Test-FileDoPath -Path $probeReportPath -PathType Leaf)) {
    $code = if ($null -ne $proc) { $proc.ExitCode } else { -1 }
    Emit-Report (Build-SummaryReport -Mode 'live' -Steps @(New-Step -Id 'probe-report' -Status 'COULD NOT VERIFY' -Detail "Probe wrote no report (exit=$code)"))
}

try {
    $probeReport = Get-Content -LiteralPath $probeReportPath -Raw | ConvertFrom-Json
} catch {
    Emit-Report (Build-SummaryReport -Mode 'live' -Steps @(New-Step -Id 'probe-report' -Status 'FAIL' -Detail 'Probe report JSON could not be parsed'))
}

$steps = [System.Collections.Generic.List[object]]::new()
foreach ($s in @($probeReport.steps)) {
    $steps.Add((New-Step -Id ([string]$s.id) -Status ([string]$s.status) -Detail ([string]$s.detail) -ElapsedMs ([long]$s.elapsedMs)))
}
$leaks = Test-EvidenceSecrets -Dir $EvidenceDir -PinNeedle $pin
if ($leaks.Count -gt 0) {
    $steps.Add((New-Step -Id 'harness-secret-scan' -Status 'FAIL' -Detail ($leaks -join '; ')))
} else {
    $steps.Add((New-Step -Id 'harness-secret-scan' -Status 'PASS' -Detail 'no secret/PIN patterns found in evidence'))
}
Emit-Report (Build-SummaryReport -Mode 'live' -Steps $steps.ToArray() -TargetObj $probeReport.target)
