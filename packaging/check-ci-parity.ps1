#Requires -Version 7.0
<#
.SYNOPSIS
  CI parity before the tag (FILEDO-0375): run the build and packaging steps of
  .github\workflows\release.yml, read from the file itself, on a clean clone of the commit to be tagged.

.DESCRIPTION
  The local gate builds from the working tree with the local environment; the tagged run builds from a
  checkout with the step environment the workflow sets. A difference between the two - a file the
  checkout does not have, a step variable that changes what a tool does (VERSION read by dotnet publish
  as the package version, 2026-12-16) - surfaced only after the one irreversible step. This script
  clones the commit into a temporary folder and runs the build job's own `run:` blocks there, in
  workflow order, with the job and step `env:` of the file, `${{ steps.<id>.outputs.<name> }}` resolved
  from the outputs the earlier steps wrote, and the GitHub pwsh wrapper (stop on error, exit with the
  last native exit code).

  Not run, each for its stated reason (the table below): the checkout and tool set-up actions (the
  clone is the checkout; the local Go is checked against the pin by the toolchain step that does run),
  "Resolve version" (it needs the pushed tag; its outputs are derived here with the same arithmetic),
  "Bind the tag to the release gate" (the manifest is committed after the gate), "Install goversioninfo"
  and "Install WiX" (they would install tools on this machine; build.ps1 checks both pins), "Go test gate"
  (the local gate runs the same tests) and the artifact hand-over. A step of the build job that this
  script does not know is a COULD NOT VERIFY until it is classified here.

  Exit codes: 0 every run step passed; 1 a step failed (the tagged run would fail there);
  2 could not verify (no clone, a missing tool, an unknown step or expression).
  The last stdout line is the verdict: ci-parity <stamp>: PASS|FAIL|COULD NOT VERIFY (..).

.EXAMPLE
  pwsh -NoProfile -File packaging\check-ci-parity.ps1 -Version 2612171200
  pwsh -NoProfile -File packaging\check-ci-parity.ps1 -Version 2612171200 -ListOnly
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidatePattern('^\d{10}$')][string]$Version,
    # The commit to clone; the release passes nothing and gets HEAD, the commit it would tag.
    [string]$Ref = 'HEAD',
    # Keep the clone afterwards (for a look at a failure).
    [switch]$Keep,
    # Read release.yml and print what would run and what not, then stop: no clone, no build.
    [switch]$ListOnly
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0
$root = Split-Path $PSScriptRoot -Parent
$started = Get-Date

function Done([int]$code, [string]$text) {
    $color = switch ($code) { 0 { 'Green' } 1 { 'Red' } default { 'Yellow' } }
    $verdict = switch ($code) { 0 { 'PASS' } 1 { 'FAIL' } default { 'COULD NOT VERIFY' } }
    Write-Host "ci-parity ${Version}: $verdict ($text; $([int]((Get-Date) - $started).TotalSeconds) s)" -ForegroundColor $color
    exit $code
}

# The build job's steps and what this script does with each. A step missing here stops the check.
$runSteps = @(
    'Check the toolchain pin', 'Build binaries', 'govulncheck', 'Build GUI', 'Build FileDOShell.dll', 'Build filedo_thin.exe', 'Smoke staged release artifacts',
    'Check the staged files carry no index service (FILEDO-1011)', 'Package zip', 'Build MSI', 'Build setup EXE', 'Build filedoserv MSI', 'Verify .sha256 sidecars')
$notRun = [ordered]@{
    'Checkout'                        = 'the clean clone is the checkout'
    'Set up Go'                       = 'the local Go; the toolchain pin step checks it'
    'Set up .NET'                     = 'the local .NET SDK'
    'Resolve version'                 = 'needs the pushed tag; its outputs are derived here'
    'Bind the tag to the release gate' = 'the manifest is committed after the gate'
    'Install goversioninfo'           = 'would install a tool here; build.ps1 checks its pin'
    'Go test gate (as build.ps1)'     = 'the local gate runs the same tests'
    'Install WiX'                     = 'would install a tool here; wix must be on PATH'
    'Hand the assets to the publish job' = 'an upload action'
}

# ---- read the build job of release.yml ---------------------------------------------------------
. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')
$workflowPath = Join-Path $root '.github\workflows\release.yml'
if (-not (Test-FileDoPath -Path $workflowPath)) { Done 2 'release.yml is missing' }
$lines = Get-Content -LiteralPath $workflowPath
$jobEnv = [ordered]@{}
$steps = [System.Collections.Generic.List[object]]::new()
$inBuild = $false; $section = ''; $cur = $null; $inRun = $false; $inStepEnv = $false
foreach ($raw in $lines) {
    $line = $raw.TrimEnd()
    if ($line -match '^  (\S[^:]*):\s*$') { $inBuild = ($Matches[1] -eq 'build'); $section = ''; $inRun = $false; continue }
    if ($line -match '^\S') { $inBuild = $false; continue }
    if (-not $inBuild) { continue }
    if ($inRun) {
        if ($line -eq '' -or $line -match '^ {10}') { $cur.Run.Add($(if ($line.Length -ge 10) { $line.Substring(10) } else { '' })); continue }
        $inRun = $false
    }
    if ($line -match '^    (env|steps):\s*$') { $section = $Matches[1]; continue }
    if ($line -match '^    \S') { $section = ''; continue }
    if ($section -eq 'env' -and $line -match '^      ([A-Za-z_][A-Za-z0-9_]*):\s*(.*)$') { $jobEnv[$Matches[1]] = $Matches[2].Trim().Trim("'", '"'); continue }
    if ($section -ne 'steps') { continue }
    if ($line -match '^      - name:\s*(.+)$') {
        $cur = [pscustomobject]@{ Name = $Matches[1].Trim(); Id = ''; Shell = ''; Uses = ''; Env = [ordered]@{}; Run = [System.Collections.Generic.List[string]]::new() }
        $steps.Add($cur); $inStepEnv = $false; continue
    }
    if (-not $cur) { continue }
    if ($line -match '^        (id|shell|uses):\s*(.+)$') { $cur.($(if ($Matches[1] -eq 'id') { 'Id' } elseif ($Matches[1] -eq 'shell') { 'Shell' } else { 'Uses' })) = $Matches[2].Trim(); $inStepEnv = $false; continue }
    if ($line -match '^        env:\s*$') { $inStepEnv = $true; continue }
    if ($line -match '^        run:\s*\|\s*$') { $inRun = $true; $inStepEnv = $false; continue }
    if ($inStepEnv -and $line -match '^          ([A-Za-z_][A-Za-z0-9_]*):\s*(.*)$') { $cur.Env[$Matches[1]] = $Matches[2].Trim().Trim("'", '"'); continue }
    if ($line -match '^        \S') { $inStepEnv = $false }
}
if ($steps.Count -eq 0) { Done 2 'no step found in the build job of release.yml' }
$unknown = @($steps | Where-Object { $_.Name -notin $runSteps -and -not $notRun.Contains($_.Name) } | ForEach-Object Name)
if ($unknown.Count) { Done 2 "release.yml has build step(s) this check does not classify: $($unknown -join ', ') - add each to packaging\check-ci-parity.ps1" }
$missing = @($runSteps | Where-Object { $_ -notin @($steps | ForEach-Object Name) })
if ($missing.Count) { Done 2 "release.yml no longer has step(s): $($missing -join ', ') - update packaging\check-ci-parity.ps1" }
foreach ($s in $steps | Where-Object { $_.Name -in $runSteps }) {
    if ($s.Shell -ne 'pwsh' -or $s.Run.Count -eq 0) { Done 2 "step '$($s.Name)' is not a pwsh run block" }
}

if ($ListOnly) {
    foreach ($s in $steps) {
        if ($s.Name -in $runSteps) { Write-Host ("  run     : {0} (env {1}; {2} script lines)" -f $s.Name, ((@($jobEnv.Keys) + @($s.Env.Keys)) -join ", "), $s.Run.Count) }
        else { Write-Host "  not run : $($s.Name) - $($notRun[$s.Name])" }
    }
    Done 0 "listed $(@($steps | Where-Object { $_.Name -in $runSteps }).Count) of $($steps.Count) build steps to run, nothing run (-ListOnly)"
}

# ---- tools the skipped install steps would have provided ---------------------------------------
foreach ($t in 'git', 'go', 'dotnet', 'goversioninfo', 'wix') {
    if (-not (Get-Command $t -ErrorAction SilentlyContinue)) { Done 2 "$t is not on PATH" }
}

# ---- the outputs of "Resolve version", with release.yml's arithmetic ---------------------------
$when = [datetime]::ParseExact($Version, 'yyMMddHHmm', [Globalization.CultureInfo]::InvariantCulture)
$vMaj = $when.Year % 100; $vMin = $when.Month; $vPat = $when.Day; $vBld = $when.Hour * 100 + $when.Minute
$outputs = @{ ver = @{
    tag = "v$Version"; version = $Version; peVersion = "$vMaj.$vMin.$vPat.$vBld"
    vMaj = "$vMaj"; vMin = "$vMin"; vPat = "$vPat"; vBld = "$vBld"
    installerVersion = '{0}.{1}.{2}' -f $vMaj, $vMin, (($when.Day - 1) * 1440 + $when.Hour * 60 + $when.Minute)
} }
function Resolve-Expr([string]$text, [string]$where) {
    [regex]::Replace($text, '\$\{\{\s*([^}]+?)\s*\}\}', {
        param($m)
        $e = $m.Groups[1].Value
        if ($e -match '^steps\.([A-Za-z0-9_-]+)\.outputs\.([A-Za-z0-9_]+)$' -and $outputs.ContainsKey($Matches[1]) -and $outputs[$Matches[1]].ContainsKey($Matches[2])) {
            return [string]$outputs[$Matches[1]][$Matches[2]]
        }
        # A repository secret is never read here: the step gets what the runner gives for an unset one, an empty
        # string, so the build is proven without it.
        if ($e -match '^secrets\.[A-Z0-9_]+$') { return '' }
        throw "unresolvable expression '$e' in $where"
    })
}

# ---- the clean clone ------------------------------------------------------------------------------
$sha = (& git -C $root rev-parse --verify "$Ref^{commit}" 2>$null | Out-String).Trim()
if ($LASTEXITCODE -ne 0 -or -not $sha) { Done 2 "cannot resolve $Ref" }
$ws = Join-Path ([IO.Path]::GetTempPath()) "filedo-ci-parity-$Version"
if (Test-FileDoPath -Path $ws) { Remove-FileDoItem -Path $ws -Permanent -IgnoreErrors }
$evidenceDir = Join-Path $root 'temp\evidence'
New-FileDoDirectory -Path $evidenceDir
$log = Join-Path $evidenceDir ("ci-parity-$Version-" + (Get-Date -Format 'yyyyMMdd-HHmmss') + '.log')
& git clone --quiet --no-hardlinks --no-checkout -- $root $ws 2>&1 | Out-Null
if ($LASTEXITCODE -ne 0) { Done 2 "git clone failed (exit $LASTEXITCODE)" }
& git -C $ws checkout --quiet --detach $sha 2>&1 | Out-Null
if ($LASTEXITCODE -ne 0) { Done 2 "git checkout $sha in the clone failed (exit $LASTEXITCODE)" }
"clone of $sha at $ws" | Set-Content -LiteralPath $log -Encoding utf8NoBOM
Write-Host "  clone   : $($sha.Substring(0, 7)) -> $ws"

# ---- run the steps ----------------------------------------------------------------------------------
$runner = Join-Path $ws '.ci-parity'
New-FileDoDirectory -Path $runner
$pathAdd = [System.Collections.Generic.List[string]]::new()
$wixTools = Join-Path $env:USERPROFILE '.dotnet\tools'
if (Test-FileDoPath -Path $wixTools) { $pathAdd.Add($wixTools) }
# setup-go is not run here, and the job sets GOTOOLCHAIN=local, so the installed Go would be the one every step
# uses. The runner has the version release.yml asks setup-go for: the same one is put first on PATH, from the
# module cache the local gate already uses. The pin step still proves that it is the version go.mod names.
$askedGo = [regex]::Match((Get-Content -LiteralPath (Join-Path $ws '.github\workflows\release.yml') -Raw), "(?m)^\s*go-version:\s*['""]?(\d+\.\d+(?:\.\d+)?)['""]?\s*(?:#.*)?$")
if ($askedGo.Success) {
    $savedToolchain = $env:GOTOOLCHAIN
    try { $env:GOTOOLCHAIN = "go$($askedGo.Groups[1].Value)"; $goRoot = (& go env GOROOT 2>$null | Out-String).Trim(); $goCode = $LASTEXITCODE }
    finally { $env:GOTOOLCHAIN = $savedToolchain }
    if ($goCode -ne 0 -or -not $goRoot) { Done 2 "Go $($askedGo.Groups[1].Value), which release.yml asks setup-go for, could not be started here" }
    $pathAdd.Add((Join-Path $goRoot 'bin'))
}
$code = 0; $ran = 0; $failedStep = ''
$savedPath = $env:Path
$logEntries = [System.Collections.Generic.List[string]]::new()
$catchErr = ''
try {
    $n = 0
    foreach ($s in $steps) {
        if ($s.Name -notin $runSteps) { continue }
        $n++
        $stepEnv = [ordered]@{}
        foreach ($k in $jobEnv.Keys) { $stepEnv[$k] = Resolve-Expr $jobEnv[$k] "job env $k" }
        foreach ($k in $s.Env.Keys) { $stepEnv[$k] = Resolve-Expr $s.Env[$k] "env $k of '$($s.Name)'" }
        $body = ($s.Run -join "`n")
        if ($body -match '\$\{\{') { $body = Resolve-Expr $body "the script of '$($s.Name)'" }
        $outFile = Join-Path $runner "output-$n.txt"; $pathFile = Join-Path $runner "path-$n.txt"
        New-Item -ItemType File -Force -Path $outFile, $pathFile | Out-Null
        $stepEnv['GITHUB_WORKSPACE'] = $ws; $stepEnv['GITHUB_OUTPUT'] = $outFile; $stepEnv['GITHUB_PATH'] = $pathFile
        $stepEnv['RUNNER_TEMP'] = $runner; $stepEnv['CI'] = 'true'
        # The GitHub pwsh wrapper: stop on the first error, exit with the last native exit code.
        $script = Join-Path $runner "step-$n.ps1"
        @('$ErrorActionPreference = ''stop''', $body, 'if ((Test-Path -LiteralPath variable:\LASTEXITCODE)) { exit $LASTEXITCODE }') -join "`n" |
            Set-Content -LiteralPath $script -Encoding utf8NoBOM
        $saved = @{}
        foreach ($k in $stepEnv.Keys) { $saved[$k] = [Environment]::GetEnvironmentVariable($k, 'Process'); [Environment]::SetEnvironmentVariable($k, [string]$stepEnv[$k], 'Process') }
        if ($pathAdd.Count) { $env:Path = (@($pathAdd) + $savedPath) -join ';' }
        $clock = [Diagnostics.Stopwatch]::StartNew()
        Push-Location $ws
        try {
            $stepOut = & pwsh -NoProfile -NonInteractive -Command ". '$script'" 2>&1 | Out-String
            $stepCode = $LASTEXITCODE
        } finally {
            Pop-Location
            foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k], 'Process') }
            $env:Path = $savedPath
        }
        $ran++
        $logEntries.Add("== STEP $n $($s.Name) (exit $stepCode)`n$stepOut")
        if ($stepCode -ne 0) {
            Write-Host ("STEP {0} {1}: FAIL ({2:N0} s, exit {3})" -f $n, $s.Name, $clock.Elapsed.TotalSeconds, $stepCode) -ForegroundColor Red
            ($stepOut.TrimEnd() -split "`r?`n" | Select-Object -Last 30) | ForEach-Object { Write-Host "    $_" }
            $code = 1; $failedStep = $s.Name
            break
        }
        Write-Host ("STEP {0} {1}: PASS ({2:N0} s)" -f $n, $s.Name, $clock.Elapsed.TotalSeconds)
        if ($s.Id) {
            $o = @{}
            foreach ($l in Get-Content -LiteralPath $outFile) { if ($l -match '^([^=]+)=(.*)$') { $o[$Matches[1].Trim()] = $Matches[2] } }
            $outputs[$s.Id] = $o
        }
        foreach ($l in Get-Content -LiteralPath $pathFile) { if ($l.Trim()) { $pathAdd.Insert(0, $l.Trim()) } }
    }
} catch {
    $catchErr = $_.Exception.Message
    $logEntries.Add("error: $catchErr")
} finally {
    if ($logEntries.Count -gt 0) { Add-FileDoLine -Path $log -Text ($logEntries -join "`n"); $logEntries.Clear() }
}
if ($catchErr) {
    if (-not $Keep) { Remove-FileDoItem -Path $ws -Permanent -IgnoreErrors }
    Done 2 $catchErr
}
if (-not $Keep) { Remove-FileDoItem -Path $ws -Permanent -IgnoreErrors }
$logRel = [IO.Path]::GetRelativePath($root, $log)
if ($code -ne 0) { Done 1 "step '$failedStep' failed; the tagged run would stop there; log $logRel" }
Done 0 "ran $ran of $($steps.Count) build steps on a clean clone of $($sha.Substring(0, 7)), not run $($steps.Count - $ran) by design; log $logRel"
