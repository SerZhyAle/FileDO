#Requires -Version 7.0
<#
.SYNOPSIS
    Speed budget of small FileDO calls against the native calls of the same run (FILEDO-1638).

.DESCRIPTION
    Builds filedo.exe from the current source into temp\speedgate (or takes -Exe) and runs
    tests\speedgate: one-shot starts, one `filedo mcp` and one `filedo engine serve` session,
    each row beside its native equivalent, judged against tests\speed-budget.json.
    Runs on the real host only: a measurement on a stage machine says nothing.
    FILEDO_STATE_DIR points into the scratch folder, so the owner's history is untouched.

.PARAMETER Short
    The form of a few seconds for ordinary edits. Without it, the release form (about a minute at most).

.PARAMETER Exe
    A filedo.exe to measure instead of building one.

.PARAMETER ProveFailure
    Proves the gate catches a slow call: builds with the tag `speedproof` (a 20 ms delay in the
    session read) and expects the gate to fail that build.

.OUTPUTS
    One table row per measurement, then one verdict line. Exit 0 - within budget (with -ProveFailure:
    the delayed build was refused); 1 - over budget (or the delayed build was accepted);
    2 - inconclusive or could not verify.
#>
[CmdletBinding()]
param([switch]$Short, [string]$Exe, [switch]$ProveFailure)

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
if ($env:COMPUTERNAME -match '^STAGING') {
    Write-Host 'speed-budget: could not verify: times are measured on the real host only'
    exit 2
}
if ($ProveFailure -and $Exe) {
    Write-Host 'speed-budget: could not verify: -ProveFailure builds its own exe, drop -Exe'
    exit 2
}

$saved = @{}; foreach ($k in 'GOTOOLCHAIN', 'GOOS', 'GOARCH', 'CGO_ENABLED', 'FILEDO_STATE_DIR') { $saved[$k] = [Environment]::GetEnvironmentVariable($k) }
$code = 2
Push-Location $root
try {
    if ((Get-Content -LiteralPath "$root\go.mod" -Raw) -match '(?m)^toolchain\s+(go\S+)\s*$') { $env:GOTOOLCHAIN = $Matches[1] }
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
    $out = Join-Path $root 'temp\speedgate'
    $gate = Join-Path $out 'speedgate.exe'
    & go build -o $gate ./tests/speedgate
    if ($LASTEXITCODE -ne 0) { throw 'tests\speedgate does not build' }
    if (-not $Exe) {
        $name = if ($ProveFailure) { 'filedo-delayed.exe' } else { 'filedo.exe' }
        $tags = if ($ProveFailure) { @('-tags', 'speedproof') } else { @() }
        $Exe = Join-Path $out $name
        & go build @tags -o $Exe ./cmd/filedo
        if ($LASTEXITCODE -ne 0) { throw 'filedo.exe does not build' }
    }
    $gateArgs = @('-exe', (Resolve-Path -LiteralPath $Exe).Path, '-budget', (Join-Path $root 'tests\speed-budget.json'), '-work', $out)
    if ($Short) { $gateArgs += '-short' }
    & $gate @gateArgs
    $code = $LASTEXITCODE
    if ($ProveFailure) {
        if ($code -eq 1) {
            Write-Host 'speed-budget proof: PASS (the delayed build was refused)'
            $code = 0
        } elseif ($code -eq 0) {
            Write-Host 'speed-budget proof: FAIL (the delayed build passed the gate)'
            $code = 1
        } else {
            Write-Host 'speed-budget proof: could not verify'
        }
    }
} catch {
    Write-Host "speed-budget: could not verify: $_"
    $code = 2
} finally {
    Pop-Location
    foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k]) }
}
exit $code
