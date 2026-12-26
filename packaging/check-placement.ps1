#Requires -Version 7.0
<#
.SYNOPSIS
  Validates FileDO's CHECK-PLACEMENT registry in both directions.

.DESCRIPTION
  The JSON Lines registry records each check's runner class, owner ticket and
  reason. This check proves every record still names a real runner that invokes
  it, and every check script under packaging\, tests\ and msix\test-* has a record.

  Exit code: 0 = pass, 1 = placement defect, 2 = could not verify.
#>
[CmdletBinding()]
param(
    [string]$Registry = (Join-Path $PSScriptRoot 'check-placement.jsonl')
)

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')
if (-not (Test-FileDoPath -Path $Registry)) {
    Write-Host "check-placement: COULD NOT VERIFY (registry is missing: $Registry)" -ForegroundColor Yellow
    exit 2
}

$records = @()
try {
    $records = @(Get-Content $Registry | Where-Object { $_.Trim() } | ForEach-Object { $_ | ConvertFrom-Json })
} catch {
    Write-Host "check-placement: COULD NOT VERIFY (registry is unreadable: $($_.Exception.Message))" -ForegroundColor Yellow
    exit 2
}

$failures = [System.Collections.Generic.List[string]]::new()
$requiredFields = 'check', 'class', 'date', 'ticket', 'state', 'reason', 'runnerFile', 'runnerToken'
$seen = @{}
# One `filedo exists` call for every runner the registry names (FILEDO-1445).
$runnerPaths = [string[]]@($records | ForEach-Object { if ($_.PSObject.Properties['runnerFile'] -and $_.runnerFile) { Join-Path $root $_.runnerFile } } | Sort-Object -Unique)
$absentRunners = if ($runnerPaths.Count) { @(Get-FileDoMissingPath -Path $runnerPaths) } else { @() }
foreach ($record in $records) {
    $names = @($record.PSObject.Properties.Name)
    $missing = @($requiredFields | Where-Object { $_ -notin $names -or -not [string]$record.$_ })
    if ($missing.Count) { $failures.Add("record is missing $($missing -join ', ')"); continue }
    if ($seen[$record.check]) { $failures.Add("duplicate record for $($record.check)") }
    $seen[$record.check] = $true
    if ($record.state -ne 'judged') { $failures.Add("$($record.check) is $($record.state), not judged") }
    $runnerPath = Join-Path $root $record.runnerFile
    if ($runnerPath -in $absentRunners) { $failures.Add("$($record.check) runner is missing: $($record.runnerFile)"); continue }
    $runnerText = Get-Content $runnerPath -Raw
    if (-not $runnerText.Contains([string]$record.runnerToken)) {
        $failures.Add("$($record.check) is not invoked by $($record.runnerFile) (token '$($record.runnerToken)')")
    }
}

$scriptLists = Get-FileDoListingSet -Query @(
    @{ Path = $PSScriptRoot; Name = '*.ps1' }
    @{ Path = (Join-Path $root 'tests'); Name = '*.ps1' }
    @{ Path = (Join-Path $root 'msix'); Name = 'test-*.ps1' }
)
$declaredScripts = @(
    $scriptLists[0] | ForEach-Object { "packaging/$([IO.Path]::GetFileName($_))" }
    $scriptLists[1] | ForEach-Object { "tests/$([IO.Path]::GetFileName($_))" }
    $scriptLists[2] | ForEach-Object { "msix/$([IO.Path]::GetFileName($_))" }
)
foreach ($scriptPath in $declaredScripts) {
    if (-not $seen[$scriptPath]) { $failures.Add("unrecorded check script: $scriptPath") }
}

if ($failures.Count) {
    $failures | ForEach-Object { Write-Host "  FAIL  $_" -ForegroundColor Red }
    Write-Host "check-placement: FAIL ($($failures.Count) problems)" -ForegroundColor Red
    exit 1
}
Write-Host "check-placement: PASS ($($records.Count) records)" -ForegroundColor Green
exit 0
