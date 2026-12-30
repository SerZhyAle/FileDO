#Requires -Version 7.0
<#
.SYNOPSIS
  Runs tests/prove-commander-stage.ps1 on the stage machine through windows-stage.ps1, phase by phase, and pulls
  its results into temp\evidence\commander-stage-<version>\.

.DESCRIPTION
  Pushes only what the suite needs: the three programs and the schemes of dist\bin (never dist\bin\settings or any
  other file of a person), the suite, its library and inventory, and the four Commander sources the action sweep
  reads its keys and captions from. Each phase runs as its own stage call in one named work folder, so a phase that
  hangs is stopped at its own time limit and the next phase still runs:

    setup (elevated) -> selftests -> engine -> live -> sweep -> leaks + lifecycle -> jobs (many, ui, lists, jobs, tools, updates [elevated, -WithInstaller], pkgmgr, disk [elevated], headless: one stage call each) -> dpi at 150 % -> installer
    (elevated, -WithInstaller) -> report

  Before the report the host's coverage gate (check-commander-stage-coverage.ps1 -Json, release tier) is saved as
  static-guards.json in the evidence folder and handed to the report, which judges the static: detectors with it.

  The dpi phase switches the stage to 150 % (windows-stage setup -Scale 150, a reboot of the stage) and back;
  -SkipScale leaves it out (its check then reports NOT-RUN). -Phase runs a subset, -Quick smaller loads.

  Exit codes: 0 PASS, 1 FAIL (the report found failing checks), 2 COULD NOT VERIFY (no stage tool, no build, the
  stage did not answer, or no report came back).
#>
[CmdletBinding()]
param(
    [string]$Version = (Get-Date -Format 'yyMMddHHmm'),
    [string[]]$Phase = @('all'),
    [switch]$WithInstaller,
    [switch]$SkipScale,
    [switch]$Quick,
    [string]$Work = 'fdcstage'
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$repo = Split-Path $PSScriptRoot -Parent
. (Join-Path $repo 'scripts\filedo-cli.ps1')
$bin = Join-Path $repo 'dist\bin'
foreach ($f in 'filedo.exe', 'filedo_commander.exe', 'filedo_win.exe') {
    if (-not (Test-FileDoPath -Path (Join-Path $bin $f) -PathType Leaf)) {
        Write-Host "run-commander-stage: COULD NOT VERIFY (no dist\bin\$f; run build.ps1 first)" -ForegroundColor Yellow
        exit 2
    }
}

$stageScript = $null
$candidates = [System.Collections.Generic.List[string]]::new()
if ($env:CLAUDE_PLUGIN_ROOT) { $candidates.Add((Join-Path $env:CLAUDE_PLUGIN_ROOT 'tools\harness\devices\windows-stage.ps1')) }
$cache = Join-Path $env:USERPROFILE '.claude\plugins\cache\sza-unified-rules\sza'
$versions = @(if (Test-FileDoPath -Path $cache) { Get-FileDoListing -Path $cache -Type dir | ForEach-Object { [IO.DirectoryInfo]$_ } })
$newest = $versions | Where-Object { $_.Name -match '^\d+(\.\d+)+$' } | Sort-Object { [version]$_.Name } | Select-Object -Last 1
if ($newest) { $candidates.Add((Join-Path $newest.FullName 'tools\harness\devices\windows-stage.ps1')) }
$candidates.Add('P:\WEB\sza-unified-rules\tools\harness\devices\windows-stage.ps1')
foreach ($c in $candidates) { if (Test-FileDoPath -Path $c) { $stageScript = $c; break } }
if (-not $stageScript) {
    Write-Host 'run-commander-stage: COULD NOT VERIFY (windows-stage.ps1 not found in the sza plugin or the canon checkout)' -ForegroundColor Yellow
    exit 2
}

$pushList = @(
    'dist\bin\filedo.exe', 'dist\bin\filedo_commander.exe', 'dist\bin\filedo_win.exe', 'dist\bin\schemes',
    'tests\prove-commander-stage.ps1', 'tests\commander-stage-lib.ps1', 'tests\commander-stage-inventory.json', 'tests\commander-stage-jobs.ps1',
    'docs\help\help-map.json', 'docs\help\en\commander-jobs-strip.html',
    'packaging\update-scoop-bucket.ps1', 'winget',
    'filedo_commander\KeySchemes.vb', 'filedo_commander\CommanderActions.vb', 'filedo_commander\ActionTexts.vb', 'filedo_commander\CommanderText.vb'
)
# the starter column add-ons ship beside the exe, and a self-test row reads their manifests there
if (Test-FileDoPath -Path (Join-Path $bin 'addons') -PathType Container) { $pushList += 'dist\bin\addons' }
# companion exes let the local winget manifest keep every frozen alias intact
foreach ($extraExe in 'filedo_check.exe', 'filedo_fill.exe', 'filedo_test.exe') {
    if (Test-FileDoPath -Path (Join-Path $bin $extraExe) -PathType Leaf) { $pushList += "dist\bin\$extraExe" }
}
# the disk-drop rows of the jobs phase load the tray's JobHost class from this build's assembly
$jobHostArg = ''
foreach ($dir in 'filedo_wpf\bin\Release\net10.0-windows\win-x64', 'temp\compile-check\window\net10.0-windows') {
    if (Test-FileDoPath -Path (Join-Path $repo "$dir\filedo_win.dll")) {
        $pushList += "$dir\filedo_win.dll"
        $pushList += @(Get-FileDoListing -Path (Join-Path $repo $dir) -Name 'Sza.*.dll' | ForEach-Object { "$dir\$([IO.Path]::GetFileName([string]$_))" })
        $jobHostArg = " -JobHostDll .\$dir\filedo_win.dll"
        break
    }
}
$setupExes = @(if (Test-FileDoPath -Path (Join-Path $repo 'dist')) { Get-FileDoListing -Path (Join-Path $repo 'dist') -Name 'FileDO-*-setup.exe' | ForEach-Object { [IO.FileInfo]$_ } | Sort-Object Name })
$msiFiles = @(if (Test-FileDoPath -Path (Join-Path $repo 'dist')) { Get-FileDoListing -Path (Join-Path $repo 'dist') -Name 'FileDO-*-windows-x64.msi' | ForEach-Object { [IO.FileInfo]$_ } | Sort-Object Name })
$installerArg = ''
$updateArgs = ''
if ($WithInstaller) {
    if ($setupExes.Count -ge 1) {
        $setupExe = $setupExes[-1]
        $pushList += "dist\$($setupExe.Name)"
        $installerArg = " -InstallerExe .\dist\$($setupExe.Name)"
        $updateArgs += " -InstallerExe .\dist\$($setupExe.Name)"
    }
    if ($setupExes.Count -ge 2) {
        $prevSetup = $setupExes[-2]
        $pushList += "dist\$($prevSetup.Name)"
        $updateArgs += " -PrevInstallerExe .\dist\$($prevSetup.Name)"
    }
    if ($msiFiles.Count -ge 1) {
        $msiFile = $msiFiles[-1]
        $pushList += "dist\$($msiFile.Name)"
        $updateArgs += " -MsiPath .\dist\$($msiFile.Name)"
    }
    if ($msiFiles.Count -ge 2) {
        $prevMsi = $msiFiles[-2]
        $pushList += "dist\$($prevMsi.Name)"
        $updateArgs += " -PrevMsiPath .\dist\$($prevMsi.Name)"
    }
}

$evidence = Join-Path $repo "temp\evidence\commander-stage-$Version"
New-FileDoDirectory -Path $evidence
$quickArg = if ($Quick) { ' -Quick' } else { '' }
$log = Join-Path $evidence 'run-commander-stage.log'
# the stage keeps its work folder and an older pull of this version may lie here: neither may join this report
$runStamp = Get-Date -Format 'yyyyMMddHHmmssfff'
$oldOut = Join-Path $evidence 'out'
if (Test-FileDoPath -Path $oldOut) { Move-FileDoItem -Source $oldOut -Destination "$oldOut.before-$runStamp" -Permanent }

function Invoke-Stage([string]$Name, [string]$SuitePhase, [int]$Timeout, [switch]$Elevated, [switch]$Push, [string[]]$ExtraPush = @(), [string]$ExtraArgs = '') {
    $cmd = "& .\tests\prove-commander-stage.ps1 -BinDir .\dist\bin -OutDir out -RunStamp $runStamp -Phase $SuitePhase$quickArg$ExtraArgs"
    $a = @('-NoProfile', '-File', $stageScript, 'run', '-Base', $repo, '-Work', $Work, '-Command', $cmd, '-Pull', 'out', '-Out', $evidence, '-TimeoutSeconds', $Timeout, '-Reason', "commander-stage $Name")
    $items = @($(if ($Push) { $pushList }) + $ExtraPush | Where-Object { $_ })
    if ($items.Count) { $a += @('-Push', ($items -join ',')) }
    if ($Elevated) { $a += '-Elevated' }
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $code = Invoke-FileDoRun -Program 'pwsh' -Arguments $a -LogPath $log -Append -Step 'commander-stage'
    $line = "run-commander-stage: phase $Name exit=$code in $([int]$sw.Elapsed.TotalSeconds) s"
    # Single summary line per multi-minute VM phase; appended right after the phase log for chronological order.
    Add-FileDoLine -Path $log -Text $line
    Write-Host $line -ForegroundColor $(if ($code -eq 0) { 'Green' } elseif ($code -eq 1) { 'Red' } else { 'Yellow' })
    return $code
}

$Phase = @($Phase | ForEach-Object { $_ -split '[,;\s]+' } | Where-Object { $_ })   # pwsh -File hands "a,b" as one word
$want = if ($Phase -contains 'all') { @('setup', 'selftests', 'engine', 'live', 'sweep', 'leaks', 'jobs', 'dpi', 'installer', 'report') } else { @($Phase) + @('report') | Select-Object -Unique }
Write-Host "Commander STAGING suite $Version via $stageScript (phases: $($want -join ', '))"
$codes = [ordered]@{}
$first = $true
foreach ($ph in $want) {
    switch ($ph) {
        'setup' { $codes[$ph] = Invoke-Stage 'setup' 'setup' 600 -Elevated -Push:$first }
        'selftests' { $codes[$ph] = Invoke-Stage 'selftests' 'selftests' 7200 -Push:$first }
        'engine' { $codes[$ph] = Invoke-Stage 'engine' 'engine' 3600 -Push:$first }
        'live' { $codes[$ph] = Invoke-Stage 'live' 'live' 3600 -Push:$first }
        'sweep' { $codes[$ph] = Invoke-Stage 'sweep' 'sweep' 7200 -Push:$first }
        'leaks' { $codes[$ph] = Invoke-Stage 'leaks+lifecycle' 'leaks,lifecycle' 3600 -Push:$first }
        'jobs' {
            # one stage call per part, so a part that hangs stops at its own time limit
            foreach ($part in 'many', 'ui', 'lists', 'jobs', 'tools', 'updates', 'pkgmgr', 'disk', 'headless') {
                switch ($part) {
                    'updates' { $codes["jobs-$part"] = Invoke-Stage "jobs-$part" "jobs-$part" 1800 -Elevated -Push:$first -ExtraArgs $updateArgs }
                    'disk' { $codes["jobs-$part"] = Invoke-Stage "jobs-$part" "jobs-$part" 900 -Elevated -Push:$first }
                    'headless' { $codes["jobs-$part"] = Invoke-Stage "jobs-$part" "jobs-$part" 900 -Push:$first -ExtraArgs $jobHostArg }
                    default { $codes["jobs-$part"] = Invoke-Stage "jobs-$part" "jobs-$part" 900 -Push:$first }
                }
                $first = $false
            }
        }
        'dpi' {
            if ($SkipScale) { Write-Host 'run-commander-stage: dpi phase skipped (-SkipScale)'; continue }
            & pwsh -NoProfile -File $stageScript setup -Scale 150 -Reason 'commander-stage dpi' 2>&1 | Out-Host
            if ($LASTEXITCODE -eq 0) { $codes[$ph] = Invoke-Stage 'dpi' 'dpi' 900 -Push:$first } else { $codes[$ph] = 2 }
            & pwsh -NoProfile -File $stageScript setup -Reason 'commander-stage dpi back to 100 %' 2>&1 | Out-Host
        }
        'installer' {
            if (-not $WithInstaller -or -not $installerArg) { continue }
            $codes[$ph] = Invoke-Stage 'installer' 'installer' 1800 -Elevated -Push:$first -ExtraArgs $installerArg
        }
        'report' {
            # the static detectors are judged here on the host (release tier) and handed to the report on the stage
            $static = Join-Path $evidence 'static-guards.json'
            & pwsh -NoProfile -File (Join-Path $PSScriptRoot 'check-commander-stage-coverage.ps1') -Json 2>$null | Set-Content -LiteralPath $static -Encoding UTF8
            $rel = [IO.Path]::GetRelativePath($repo, $static)
            $codes[$ph] = Invoke-Stage 'report' 'report' 600 -Push:$first -ExtraPush @($rel) -ExtraArgs " -StaticFile .\$rel"
        }
        default { Write-Host "run-commander-stage: unknown phase $ph" -ForegroundColor Yellow; continue }
    }
    $first = $false
}

$findings = Join-Path $evidence 'out\findings.md'
$summary = ($codes.Keys | ForEach-Object { "$_=$($codes[$_])" }) -join ' '
if (-not (Test-FileDoPath -Path $findings)) {
    Write-Host "run-commander-stage: COULD NOT VERIFY (no findings report came back; $summary; log $log)" -ForegroundColor Yellow
    exit 2
}
$reportCode = if ($codes.Contains('report')) { $codes['report'] } else { 2 }
Write-Host "run-commander-stage: $(if ($reportCode -eq 0) { 'PASS' } elseif ($reportCode -eq 1) { 'FAIL' } else { 'COULD NOT VERIFY' }) ($summary) - $findings"
exit $(if ($reportCode -in 0, 1) { $reportCode } else { 2 })
