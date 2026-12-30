#Requires -Version 7.0
<#
.SYNOPSIS
  Fails when a Go package that carries tests is run by no release gate and is not on a reasoned exemption list.

.DESCRIPTION
  build.ps1 and the release workflow name their test packages one by one, so a package added later is silently
  ungated: fmsworker was linked into filedo.exe and had forty tests that ran nowhere (AUD-92-F1). This check lists
  the root module's packages that have _test.go files (go list) and requires each one to be either

    - gated: build.ps1 AND .github\workflows\release.yml both run `go test ./<package>/`, or
    - exempt: named below with the reason it is not a per-build gate.

  A package that is neither fails the gate, and so does a gated package one of the two runners does not call.

  Exit code: 0 = pass, 1 = an ungated package, 2 = could not verify.
#>
[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent

# Every package build.ps1 and the release workflow run.
$gated = @('cmd/filedo', 'fdsec', 'vdisk', 'fmsworker', 'backupzip', 'inspectrule', 'diskindex', 'diskvolume', 'diskfollow', 'rehash', 'servwire', 'histstore', 'cmdmask', 'syswatch', 'drivehealth', 'procinfo', 'fileholders', 'shadowcopy', 'callstat', 'regread', 'backupset', 'fileident', 'procstop', 'supervise', 'sizehist', 'dirwatch', 'logtail', 'coordlock', 'procwatch', 'netdiag', 'prune', 'structdata', 'hvguests', 'engineclient', 'lazyre', 'sysfolders', 'sessionhost', 'sandbox', 'gateway', 'privops', 'shellops', 'cmd/filedoserv')

# Not per-build gates, each with its reason. A package leaves this list by being gated, never by being
# deleted from it.
$exempt = [ordered]@{
    'fileduplicates' = 'duplicate-finder library; its tests are run by hand (research/01 records it as ungated)'
    'helpers'        = 'shared helper library; its tests are run by hand (research/01 records it as ungated)'
    'callstat/report' = 'the report of the call statistics, a development tool outside the product; its tests are run by hand'
    'fsx'            = 'path-identity library; its tests are run by hand (research/01 records it as ungated)'
    'statedir'       = 'runtime-state library; exercised through cmd/filedo, whose gated tests use it on every run'
    'tests'          = 'the SP-0121 joint regression: it skips without an installed FMS for Windows worker and an elevated mounting session, so a per-build run would pass vacuously; it is the release-time proof of SP-0121 S4'
}

. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')
Push-Location $root
try {
    $env:GOARCH = 'amd64'
    # Avoid walking git-ignored scratch trees (temp\, PLAN\, dist\, dot-dirs): leftover scratch .go
    # files under temp\ otherwise make `go list ./...` abort before any package filter runs.
    $skipDirs = @('temp', 'PLAN', 'dist')
    $patterns = [System.Collections.Generic.List[string]]::new()
    $rootFull = [IO.Path]::GetFullPath($root).TrimEnd('\', '/')
    $tops = [System.Collections.Generic.SortedSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    $rootHasGo = $false
    foreach ($file in @(Get-FileDoListing -Path $rootFull -Name '*.go' -Recurse)) {
        $parts = $file.Substring($rootFull.Length + 1) -split '[\\/]'
        if ($parts.Count -eq 1) { $rootHasGo = $true; continue }
        if ($parts[0].StartsWith('.') -or $parts[0] -in $skipDirs) { continue }
        [void]$tops.Add($parts[0])
    }
    if ($rootHasGo) { $patterns.Add('.') }
    foreach ($top in $tops) { $patterns.Add("./$top/...") }
    if (-not $patterns.Count) {
        Write-Host 'check-gated-packages: COULD NOT VERIFY (no Go directories found under repository root)' -ForegroundColor Yellow
        exit 2
    }
    $all = go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' @patterns 2>&1
    if ($LASTEXITCODE -ne 0) {
        Write-Host "check-gated-packages: COULD NOT VERIFY (go list failed: $($all -join ' '))" -ForegroundColor Yellow
        exit 2
    }
    # Only standard output names packages. On a machine with an empty module cache (a CI runner) go also
    # writes "go: downloading <module>" lines to standard error; merged by 2>&1 they were read as package
    # names and failed the release gate there, while it passed on every machine that had the modules.
    $listed = @($all | Where-Object { $_ -isnot [System.Management.Automation.ErrorRecord] -and "$_" -match '^\S+$' })
} finally {
    Pop-Location
}

# Packages under the git-ignored temp\ folder are working material, not part of the product.
$packages = @($listed | Where-Object { $_ -and $_ -notmatch '^filedo/temp/' } | ForEach-Object { $_ -replace '^filedo/', '' })
if (-not $packages.Count) {
    Write-Host 'check-gated-packages: COULD NOT VERIFY (go list found no package with tests)' -ForegroundColor Yellow
    exit 2
}

$build = Get-Content (Join-Path $root 'build.ps1') -Raw
$workflowPath = Join-Path $root '.github\workflows\release.yml'
if (-not (Test-FileDoPath -Path $workflowPath)) {
    Write-Host 'check-gated-packages: COULD NOT VERIFY (the release workflow is missing)' -ForegroundColor Yellow
    exit 2
}
$workflow = Get-Content $workflowPath -Raw

$failures = [System.Collections.Generic.List[string]]::new()
foreach ($p in $packages) {
    if ($p -in $gated) { continue }
    if ($exempt.Contains($p)) { continue }
    $failures.Add("package $p has tests that no gate runs: gate it in build.ps1 and release.yml, or exempt it here with a reason")
}
foreach ($p in $gated) {
    $needle = "go test ./$p/"
    if (-not $build.Contains($needle)) { $failures.Add("$p is gated here but build.ps1 does not run '$needle'") }
    if (-not $workflow.Contains($needle)) { $failures.Add("$p is gated here but release.yml does not run '$needle'") }
}
foreach ($p in $exempt.Keys) {
    if ($p -in $gated) { $failures.Add("$p is both gated and exempt") }
    if ($p -notin $packages) { $failures.Add("exempt package $p has no tests any more: remove it from the exemption list") }
}

if ($failures.Count) {
    $failures | ForEach-Object { Write-Host "  FAIL  $_" -ForegroundColor Red }
    Write-Host "check-gated-packages: FAIL ($($failures.Count) problems)" -ForegroundColor Red
    exit 1
}
Write-Host "check-gated-packages: PASS ($($gated.Count) gated, $($exempt.Count) exempt, $($packages.Count) with tests)" -ForegroundColor Green
exit 0
