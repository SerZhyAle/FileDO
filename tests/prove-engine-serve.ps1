#Requires -Version 7.0
<#
.SYNOPSIS
    Live conformance of engineclient against a real `filedo.exe engine serve` (WINDOWS-FILE-ENGINE E7-E13).

.DESCRIPTION
    Builds filedo.exe into temp\prove-engine-serve (or takes -Exe) and runs the TestLiveEngine_* tests of engineclient
    against it. release.ps1 runs it on the shipped filedo.exe before the tag (FILEDO-1568); by hand it runs when engine
    serve or engineclient changes. The E7 line of the output carries the elapsed time and the working sets of the small-call run.

.PARAMETER Exe
    A filedo.exe to test instead of building one.

.PARAMETER Calls
    Number of sequential small calls in E7.

.OUTPUTS
    The go test log, then one verdict line: prove-engine-serve: PASS|FAIL. Exit 0 - green; 1 - a build or test failed.
#>
[CmdletBinding()]
param([string]$Exe, [ValidateRange(1, 100000)][int]$Calls = 1000)

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$saved = @{}; foreach ($k in 'GOTOOLCHAIN', 'GOOS', 'GOARCH', 'CGO_ENABLED', 'FILEDO_LIVE_EXE', 'FILEDO_LIVE_CALLS') { $saved[$k] = [Environment]::GetEnvironmentVariable($k) }
$code = 1
Push-Location $root
try {
    if ((Get-Content -LiteralPath "$root\go.mod" -Raw) -match '(?m)^toolchain\s+(go\S+)\s*$') { $env:GOTOOLCHAIN = $Matches[1] }
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
    if (-not $Exe) {
        $Exe = Join-Path $root 'temp\prove-engine-serve\filedo.exe'
        & go build -o $Exe ./cmd/filedo
        if ($LASTEXITCODE -ne 0) { throw 'filedo.exe does not build' }
    }
    $env:FILEDO_LIVE_EXE = (Resolve-Path -LiteralPath $Exe).Path
    $env:FILEDO_LIVE_CALLS = "$Calls"
    & go test -count=1 -vet=off -timeout 120s -run '^TestLiveEngine_' -v ./engineclient
    $code = [int]($LASTEXITCODE -ne 0)
} catch {
    Write-Host $_
} finally {
    Pop-Location
    foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k]) }
}
Write-Host "prove-engine-serve: $(if ($code) { 'FAIL' } else { 'PASS' })"
exit $code
