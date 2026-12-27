#Requires -Version 7.0
<#
.SYNOPSIS
  Fast self-test for scripts/loadtest (FILEDO-0731, FILEDO-0857, FILEDO-0858, FILEDO-0859).

.DESCRIPTION
  Verifies unsafe-target refusal (exit 2), forbidden-verb and schema v1/v2
  workload refusal (exit 2), target selection and missing-exe refusals (exit 2),
  Commander argument building, profile item scaling, JSON measurement parsing,
  selftest log cleanup, CLI smoke runs producing all raw and report artifacts
  with per-target metrics and isolated FILEDO_STATE_DIR, multi-target and legacy
  v1 run-to-run comparison output, portable ZIP packaging with manifest and
  schemes verification, and PS 5.1 syntax parse of all scripts/loadtest/*.ps1 files.
  Intended to finish in <= 5 seconds between releases.
#>
[CmdletBinding()]
param(
    [string]$Exe = ''
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$root = Split-Path $PSScriptRoot -Parent
$ltDir = Join-Path $root 'scripts\loadtest'
$runner = Join-Path $ltDir 'run-loadtest.ps1'
$comparer = Join-Path $ltDir 'compare-runs.ps1'
$packager = Join-Path $ltDir 'build-loadtest-zip.ps1'
$workloadPath = Join-Path $ltDir 'workload.json'
if (-not $Exe) {
    $Exe = Join-Path $root 'dist\bin\filedo.exe'
}

. (Join-Path $root 'scripts\filedo-cli.ps1')

$failures = New-Object System.Collections.Generic.List[string]
function Assert-True([bool]$Cond, [string]$Label) {
    if (-not $Cond) {
        $failures.Add($Label)
        Write-Host "  FAIL  $Label" -ForegroundColor Red
    } else {
        Write-Host "  PASS  $Label" -ForegroundColor Green
    }
}

$testRoot = Join-Path $root ("temp\test-loadtest-" + [guid]::NewGuid().ToString('N').Substring(0, 8))
New-FileDoDirectory -Path $testRoot
try {
    # 0. Workload schema v2 structural checks (in-process, instant).
    $wlObj = Get-FileDoText $workloadPath | ConvertFrom-Json
    Assert-True ($wlObj.schemaVersion -eq 2) "workload.json schemaVersion is 2 (got $($wlObj.schemaVersion))"
    Assert-True ((@($wlObj.operations)).Count -eq 13) "workload.json keeps 13 top-level CLI operations"
    $winTarget = $wlObj.targets.win
    $winOpNames = @($winTarget.operations | ForEach-Object { [string]$_.name })
    $winSelftestOp = @($winTarget.operations | Where-Object { $_.name -eq 'win-selftest' })[0]
    $winUiDriveOp = @($winTarget.operations | Where-Object { $_.name -eq 'win-ui-drive' })[0]
    Assert-True ($null -ne $wlObj.targets.cli -and $wlObj.targets.cli.operationsFrom -eq 'operations') "workload.json targets.cli references top-level operations"
    Assert-True (($winOpNames -contains 'win-selftest') -and ($winOpNames -contains 'win-ui-drive')) "workload.json targets.win defines win-selftest and win-ui-drive"
    Assert-True ($winSelftestOp.interactive -eq $false -and $winUiDriveOp.interactive -eq $true) "workload.json win-selftest is headless and win-ui-drive is opt-in interactive"
    $cmdTarget = $wlObj.targets.commander
    $cmdOpNames = @($cmdTarget.operations | ForEach-Object { [string]$_.name })
    $cmdCommandsOp = @($cmdTarget.operations | Where-Object { $_.name -eq 'commander-commands' })[0]
    $cmdSelftestOp = @($cmdTarget.operations | Where-Object { $_.name -eq 'commander-selftest' })[0]
    $cmdStartOp = @($cmdTarget.operations | Where-Object { $_.name -eq 'commander-measure-start' })[0]
    $cmdMeasureOp = @($cmdTarget.operations | Where-Object { $_.name -eq 'commander-measure' })[0]
    Assert-True ($wlObj.profiles.smoke.commanderItems -eq 5000 -and $wlObj.profiles.standard.commanderItems -eq 50000 -and $wlObj.profiles.heavy.commanderItems -eq 100000) "workload.json commanderItems scale smoke=5000 standard=50000 heavy=100000"
    Assert-True (($cmdOpNames -contains 'commander-commands') -and ($cmdOpNames -contains 'commander-selftest') -and ($cmdOpNames -contains 'commander-measure-start') -and ($cmdOpNames -contains 'commander-measure')) "workload.json targets.commander defines all 4 operations"
    Assert-True ($cmdCommandsOp.interactive -eq $false -and $cmdSelftestOp.interactive -eq $false -and $cmdStartOp.interactive -eq $true -and $cmdMeasureOp.interactive -eq $true) "workload.json commander headless vs interactive flags correct"

    # 0b. Load pure helper functions from run-loadtest.ps1 via AST for fast in-process verification.
    $script:Utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    $script:InvariantCulture = [System.Globalization.CultureInfo]::InvariantCulture
    $script:TargetExeNames = @{ cli = 'filedo.exe'; win = 'filedo_win.exe'; commander = 'filedo_commander.exe' }
    $parseTokens = $null
    $parseErrors = $null
    $runnerAst = [System.Management.Automation.Language.Parser]::ParseFile($runner, [ref]$parseTokens, [ref]$parseErrors)
    Assert-True ($null -eq $parseErrors -or $parseErrors.Count -eq 0) 'run-loadtest.ps1 AST parsed cleanly'
    $helperNames = @(
        'Get-Percentile', 'Get-CommanderItems', 'Resolve-OperationArgs', 'Resolve-TargetExe',
        'Parse-FileDoJson', 'Parse-CommanderCommandsJson', 'Get-CommanderSeriesSummary',
        'Parse-CommanderMeasureStartJson', 'Parse-CommanderMeasureJson',
        'New-CommanderMetricsState', 'Add-CommanderSeriesSample', 'Aggregate-CommanderSeries',
        'Build-CommanderMetricsSummary', 'Backup-SelftestLogs', 'Restore-SelftestLogs',
        'Test-SelftestLogChanged', 'Save-FailingSelftestLog',
        'Backup-CommanderSelftestLogs', 'Backup-WinSelftestLogs', 'Resolve-SelftestSummary',
        'New-LtDirectory', 'Copy-LtFile', 'Remove-LtItem', 'Test-LoadPath'
    )
    foreach ($fnAst in $runnerAst.FindAll({ param($n) $n -is [System.Management.Automation.Language.FunctionDefinitionAst] }, $false)) {
        if ($helperNames -contains $fnAst.Name) {
            Invoke-Expression $fnAst.Extent.Text
        }
    }
    Assert-True ((Get-CommanderItems $wlObj.profiles.smoke 'smoke') -eq 5000 -and (Get-CommanderItems $wlObj.profiles.standard 'standard') -eq 50000 -and (Get-CommanderItems $wlObj.profiles.heavy 'heavy') -eq 100000) 'Get-CommanderItems returns profile-scaled counts'
    Assert-True ((Get-CommanderItems $null 'heavy') -eq 100000 -and (Get-CommanderItems $null 'smoke') -eq 5000) 'Get-CommanderItems falls back cleanly when property absent'

    $builtCmdArgs = Resolve-OperationArgs -RawArgs @($cmdMeasureOp.args) -Tokens @{
        '{SRC}'                    = 'C:\tmp\src dir'
        '{COMMANDER_MEASURE_JSON}' = 'C:\tmp\out.json'
        '{COMMANDER_ITEMS}'        = '5000'
    }
    Assert-True (($builtCmdArgs -join '|') -eq '--measure|C:\tmp\out.json|--items|5000|--folder|C:\tmp\src dir') "Resolve-OperationArgs builds commander --measure args (got $($builtCmdArgs -join '|'))"
    $builtStartArgs = Resolve-OperationArgs -RawArgs @($cmdStartOp.args) -Tokens @{ '{COMMANDER_START_JSON}' = 'C:\tmp\start.json' }
    Assert-True (($builtStartArgs -join '|') -eq '--measure-start|C:\tmp\start.json') "Resolve-OperationArgs builds commander --measure-start args (got $($builtStartArgs -join '|'))"

    $cmdValidOut = @'
{
  "schemaVersion": 1,
  "product": "FileDO Commander",
  "commands": [
    { "name": "commands" },
    { "name": "version" }
  ]
}
'@
    $cmdOk = Parse-CommanderCommandsJson -Stdout $cmdValidOut
    $cmdBad = Parse-CommanderCommandsJson -Stdout '{"schemaVersion":1,"commands":[]}'
    $cmdMissing = Parse-CommanderCommandsJson -Stdout 'not json'
    Assert-True ($cmdOk.ok -eq $true -and $cmdOk.commandCount -eq 2 -and $cmdOk.product -eq 'FileDO Commander') 'Parse-CommanderCommandsJson parses valid manifest'
    Assert-True ($cmdBad.ok -eq $false -and $cmdBad.verdict -eq 'EmptyCommands') 'Parse-CommanderCommandsJson rejects empty commands array'
    Assert-True ($cmdMissing.ok -eq $false -and $cmdMissing.verdict -eq 'InvalidJson') 'Parse-CommanderCommandsJson rejects invalid JSON'

    $utf8 = [System.Text.UTF8Encoding]::new($false)
    $utf8Bom = [System.Text.UTF8Encoding]::new($true)
    $startJsonPath = Join-Path $testRoot 'cmd-start.json'
    Set-FileDoText $startJsonPath '{"startToFirstFrameMs":412.5}' -NoNewline -Bom
    $startBadPath = Join-Path $testRoot 'cmd-start-bad.json'
    Set-FileDoText $startBadPath '{"startToFirstFrameMs":-5}' -NoNewline
    $startErrPath = Join-Path $testRoot 'cmd-start-err.json'
    Set-FileDoText $startErrPath '{"error":"boom"}' -NoNewline
    $msOk = Parse-CommanderMeasureStartJson -JsonPath $startJsonPath
    $msBad = Parse-CommanderMeasureStartJson -JsonPath $startBadPath
    $msErr = Parse-CommanderMeasureStartJson -JsonPath $startErrPath
    $msMiss = Parse-CommanderMeasureStartJson -JsonPath (Join-Path $testRoot 'no-such-start.json')
    Assert-True ($msOk.ok -eq $true -and $msOk.startToFirstFrameMs -eq 412.5) 'Parse-CommanderMeasureStartJson parses valid startToFirstFrameMs'
    Assert-True ($msBad.ok -eq $false -and $msErr.ok -eq $false -and $msMiss.ok -eq $false -and $msMiss.verdict -eq 'NoResult') 'Parse-CommanderMeasureStartJson rejects negative, error, and missing outputs'

    $measureJsonPath = Join-Path $testRoot 'cmd-measure.json'
    $measureSample = @'
{
  "ticket": "FILEDO-0400",
  "language": "en",
  "items": 5000,
  "scalePercent": 125,
  "renderTier": "2",
  "scrollFrameMs":  { "count": 300, "p50": 6.123, "p95": 11.456, "max": 18.9, "samples": [6.1] },
  "scrollRenderMs": { "count": 300, "p50": 2.345, "p95": 4.567,  "max": 8.1,  "samples": [2.3] },
  "pageDownMs":     { "count": 60,  "p50": 10.2,  "p95": 19.8,   "max": 27.4, "samples": [10.2] },
  "folderReadMs":   { "count": 3,   "p50": 45.0,  "p95": 52.5,   "max": 60.0, "samples": [40.0, 45.0, 60.0] },
  "folderShowMs":   { "count": 3,   "p50": 88.2,  "p95": 95.1,   "max": 102.0, "samples": [80.0, 88.2, 102.0] }
}
'@
    Set-FileDoText $measureJsonPath $measureSample -NoNewline
    $mOk = Parse-CommanderMeasureJson -JsonPath $measureJsonPath
    Assert-True ($mOk.ok -eq $true -and $mOk.items -eq 5000 -and $mOk.scalePercent -eq 125 -and $mOk.frameMs.p95 -eq 11.456 -and $mOk.renderMs.p50 -eq 2.345 -and $mOk.pageMs.max -eq 27.4 -and $mOk.folderReadMs.p50 -eq 45.0 -and $mOk.folderShowMs.p95 -eq 95.1) 'Parse-CommanderMeasureJson parses all 5 MeasureScene series and metadata'

    $measureNoSamplesPath = Join-Path $testRoot 'cmd-measure-empty.json'
    Set-FileDoText $measureNoSamplesPath '{"scrollFrameMs":{"count":0,"p50":null,"p95":null,"max":null},"pageDownMs":{"count":0},"folderShowMs":{"count":0}}' -NoNewline
    $mEmpty = Parse-CommanderMeasureJson -JsonPath $measureNoSamplesPath
    $measureErrPath = Join-Path $testRoot 'cmd-measure-err.json'
    Set-FileDoText $measureErrPath '{"error":"crash"}' -NoNewline
    $mErr = Parse-CommanderMeasureJson -JsonPath $measureErrPath
    Assert-True ($mEmpty.ok -eq $false -and $mEmpty.verdict -eq 'NoSamples' -and $mErr.ok -eq $false -and $mErr.verdict -eq 'MeasureError') 'Parse-CommanderMeasureJson rejects empty samples and error field'

    $cmState = New-CommanderMetricsState -Items 5000
    $cmState.startToFirstFrameMs.Add(400.0)
    $cmState.startToFirstFrameMs.Add(500.0)
    Add-CommanderSeriesSample -TargetBucket $cmState.frameMs -Series $mOk.frameMs
    Add-CommanderSeriesSample -TargetBucket $cmState.renderMs -Series $mOk.renderMs
    Add-CommanderSeriesSample -TargetBucket $cmState.pageMs -Series $mOk.pageMs
    Add-CommanderSeriesSample -TargetBucket $cmState.folderReadMs -Series $mOk.folderReadMs
    Add-CommanderSeriesSample -TargetBucket $cmState.folderShowMs -Series $mOk.folderShowMs
    $cmSummary = Build-CommanderMetricsSummary -State $cmState
    Assert-True ($cmSummary.startToFirstFrameMs.count -eq 2 -and $cmSummary.startToFirstFrameMs.p50 -eq 450 -and $cmSummary.startToFirstFrameMs.max -eq 500 -and $cmSummary.frameMs.p95 -eq 11.456 -and $cmSummary.folderShowMs.max -eq 102.0) 'Build-CommanderMetricsSummary aggregates start and list series'

    # Selftest log backup/restore cleans up newly created log and preserves pre-existing log.
    $cmdLogDir = Join-Path $testRoot 'cmd-log-dir'
    $cmdLogBak = Join-Path $testRoot 'cmd-log-bak'
    $cmdLogNewDir = Join-Path $testRoot 'cmd-log-new-dir'
    New-FileDoDirectory -Path $cmdLogDir
    New-FileDoDirectory -Path $cmdLogNewDir
    $existingLog = Join-Path $cmdLogDir 'filedo_commander_selftest.log'
    Set-FileDoText $existingLog 'ORIGINAL' -NoNewline
    $newLog = Join-Path $cmdLogNewDir 'filedo_commander_selftest.log'
    $logState = Backup-SelftestLogs -LogFileName 'filedo_commander_selftest.log' -CandidateDirs @($cmdLogDir, $cmdLogNewDir) -BackupDir $cmdLogBak
    Set-FileDoText $existingLog 'OVERWRITTEN' -NoNewline
    Set-FileDoText $newLog 'CREATED' -NoNewline
    Restore-SelftestLogs -LogState $logState -ExtraLogPath ''
    Assert-True (((Get-FileDoText $existingLog) -ceq 'ORIGINAL') -and (-not (Test-Path -LiteralPath $newLog))) 'Restore-SelftestLogs preserves pre-existing log and deletes harness-created log'

    # Failing selftest log preservation copies full log (including FAIL rows past 3) before cleanup.
    $svExeDir = Join-Path $testRoot 'sv-exe'
    $svTempDir = Join-Path $testRoot 'sv-temp'
    $svBakDir = Join-Path $testRoot 'sv-bak'
    $svOutFallback = Join-Path $testRoot 'sv-out-fallback'
    $svOutExe = Join-Path $testRoot 'sv-out-exe'
    $svOutPass = Join-Path $testRoot 'sv-out-pass'
    $svOutUntouched = Join-Path $testRoot 'sv-out-untouched'
    foreach ($d in @($svExeDir, $svTempDir, $svBakDir, $svOutFallback, $svOutExe, $svOutPass, $svOutUntouched)) {
        New-FileDoDirectory -Path $d
    }
    $svCmdExeLog = Join-Path $svExeDir 'filedo_commander_selftest.log'
    $svCmdTmpLog = Join-Path $svTempDir 'filedo_commander_selftest.log'
    Set-FileDoText $svCmdExeLog 'ORIGINAL-EXE' -NoNewline
    $fiveFailText = @(
        'PASS init'
        'FAIL one   - long detail padding 012345678901234567890123456789012345678901234567890123456789'
        'FAIL two   - long detail padding 012345678901234567890123456789012345678901234567890123456789'
        'FAIL three - long detail padding 012345678901234567890123456789012345678901234567890123456789'
        'FAIL four  - long detail padding 012345678901234567890123456789012345678901234567890123456789'
        'FAIL five  - long detail padding 012345678901234567890123456789012345678901234567890123456789'
        'selftest: 1 passed, 5 failed'
    ) -join "`r`n"

    $svState1 = Backup-SelftestLogs -LogFileName 'filedo_commander_selftest.log' -CandidateDirs @($svExeDir, $svTempDir) -BackupDir $svBakDir
    Set-FileDoText $svCmdTmpLog $fiveFailText -NoNewline
    $saved1 = Save-FailingSelftestLog -IsOk $false -LogState $svState1 -ExtraLogPath '' -OutDir $svOutFallback -Cycle 2 -StepIndex 3 -OpName 'commander-selftest'
    Restore-SelftestLogs -LogState $svState1 -ExtraLogPath ''
    $saved1Full = Join-Path $svOutFallback $saved1
    $saved1Text = if ($saved1 -and (Test-Path -LiteralPath $saved1Full)) { Get-FileDoText $saved1Full } else { '' }
    Assert-True ($saved1 -eq 'selftest-logs\cycle2-step3-commander-selftest.log' -and $saved1Text.Contains('FAIL four') -and $saved1Text.Contains('FAIL five') -and ((Get-FileDoText $svCmdExeLog) -ceq 'ORIGINAL-EXE') -and (-not (Test-Path -LiteralPath $svCmdTmpLog))) "Save-FailingSelftestLog copies failing TEMP fallback log and restores/deletes originals (got '$saved1')"

    $svWinExeLog = Join-Path $svExeDir 'filedo_win_selftest.log'
    Set-FileDoText $svWinExeLog 'ORIGINAL-WIN' -NoNewline
    $svState2 = Backup-SelftestLogs -LogFileName 'filedo_win_selftest.log' -CandidateDirs @($svExeDir, $svTempDir) -BackupDir $svBakDir
    Set-FileDoText $svWinExeLog $fiveFailText -NoNewline
    $saved2 = Save-FailingSelftestLog -IsOk $false -LogState $svState2 -ExtraLogPath '' -OutDir $svOutExe -Cycle 1 -StepIndex 2 -OpName 'win-selftest'
    Restore-SelftestLogs -LogState $svState2 -ExtraLogPath ''
    $saved2Full = Join-Path $svOutExe $saved2
    $saved2Text = if ($saved2 -and (Test-Path -LiteralPath $saved2Full)) { Get-FileDoText $saved2Full } else { '' }
    Assert-True ($saved2 -eq 'selftest-logs\cycle1-step2-win-selftest.log' -and $saved2Text.Contains('FAIL one') -and $saved2Text.Contains('FAIL five') -and ((Get-FileDoText $svWinExeLog) -ceq 'ORIGINAL-WIN')) "Save-FailingSelftestLog copies failing exe-beside overwrite and restores pre-existing log (got '$saved2')"

    $svState3 = Backup-SelftestLogs -LogFileName 'filedo_commander_selftest.log' -CandidateDirs @($svExeDir, $svTempDir) -BackupDir $svBakDir
    Set-FileDoText $svCmdTmpLog "PASS a`r`nselftest: 1 passed, 0 failed`r`n" -NoNewline
    $saved3 = Save-FailingSelftestLog -IsOk $true -LogState $svState3 -ExtraLogPath '' -OutDir $svOutPass -Cycle 1 -StepIndex 1 -OpName 'commander-selftest'
    Restore-SelftestLogs -LogState $svState3 -ExtraLogPath ''
    Assert-True ($saved3 -eq '' -and (-not (Test-Path -LiteralPath (Join-Path $svOutPass 'selftest-logs'))) -and (-not (Test-Path -LiteralPath $svCmdTmpLog))) 'Save-FailingSelftestLog does not copy passing selftest log and deletes temp log'

    $svState4 = Backup-SelftestLogs -LogFileName 'filedo_win_selftest.log' -CandidateDirs @($svExeDir, $svTempDir) -BackupDir $svBakDir
    $saved4 = Save-FailingSelftestLog -IsOk $false -LogState $svState4 -ExtraLogPath '' -OutDir $svOutUntouched -Cycle 1 -StepIndex 1 -OpName 'win-selftest'
    Restore-SelftestLogs -LogState $svState4 -ExtraLogPath ''
    Assert-True ($saved4 -eq '' -and (-not (Test-Path -LiteralPath (Join-Path $svOutUntouched 'selftest-logs'))) -and ((Get-FileDoText $svWinExeLog) -ceq 'ORIGINAL-WIN')) 'Save-FailingSelftestLog skips untouched pre-existing log on failure'

    # Backup-WinSelftestLogs targets $ExeDir and isolated $AppDataDir, never %LOCALAPPDATA%\FileDO.
    $winBakExeDir = Join-Path $testRoot 'wb-exe'
    $winBakAppDir = Join-Path $testRoot 'wb-appdata'
    $winBakStoreDir = Join-Path $testRoot 'wb-store'
    $winBakOutDir = Join-Path $testRoot 'wb-out'
    foreach ($d in @($winBakExeDir, $winBakAppDir, $winBakStoreDir, $winBakOutDir)) {
        New-FileDoDirectory -Path $d
    }
    $wbState = Backup-WinSelftestLogs -ExeDir $winBakExeDir -BackupDir $winBakStoreDir -AppDataDir $winBakAppDir
    $wbPaths = @($wbState | ForEach-Object { [System.IO.Path]::GetFullPath([string]$_.path) })
    $wbExpectedExe = [System.IO.Path]::GetFullPath((Join-Path $winBakExeDir 'filedo_win_selftest.log'))
    $wbExpectedApp = [System.IO.Path]::GetFullPath((Join-Path $winBakAppDir 'filedo_win_selftest.log'))
    $wbForbiddenLocal = if ($env:LOCALAPPDATA) { [System.IO.Path]::GetFullPath((Join-Path (Join-Path $env:LOCALAPPDATA 'FileDO') 'filedo_win_selftest.log')) } else { '' }
    Assert-True (($wbPaths -contains $wbExpectedExe) -and ($wbPaths -contains $wbExpectedApp) -and (-not $wbForbiddenLocal -or ($wbPaths -notcontains $wbForbiddenLocal))) 'Backup-WinSelftestLogs uses isolated AppDataDir instead of %LOCALAPPDATA%\FileDO'
    Set-FileDoText $wbExpectedApp $fiveFailText -NoNewline
    $wbSaved = Save-FailingSelftestLog -IsOk $false -LogState $wbState -ExtraLogPath '' -OutDir $winBakOutDir -Cycle 1 -StepIndex 1 -OpName 'win-selftest'
    Restore-SelftestLogs -LogState $wbState -ExtraLogPath ''
    $wbSavedFull = Join-Path $winBakOutDir $wbSaved
    $wbSavedText = if ($wbSaved -and (Test-Path -LiteralPath $wbSavedFull)) { Get-FileDoText $wbSavedFull } else { '' }
    Assert-True ($wbSaved -eq 'selftest-logs\cycle1-step1-win-selftest.log' -and $wbSavedText.Contains('FAIL five') -and (-not (Test-Path -LiteralPath $wbExpectedApp))) 'Backup-WinSelftestLogs copies failing isolated AppDataDir log and deletes it on restore'

    function Get-DirTreeSnapshot([string]$RootDir) {
        if (-not (Test-Path -LiteralPath $RootDir)) { return '<MISSING>' }
        $fullRoot = [System.IO.Path]::GetFullPath($RootDir).TrimEnd('\')
        $items = New-Object System.Collections.Generic.List[string]
        foreach ($d in [System.IO.Directory]::EnumerateDirectories($fullRoot, '*', [System.IO.SearchOption]::AllDirectories)) {
            $rel = $d.Substring($fullRoot.Length).TrimStart('\')
            $items.Add("D|$rel")
        }
        foreach ($f in [System.IO.Directory]::EnumerateFiles($fullRoot, '*', [System.IO.SearchOption]::AllDirectories)) {
            $rel = $f.Substring($fullRoot.Length).TrimStart('\')
            $fi = New-Object System.IO.FileInfo($f)
            $items.Add("F|$rel|$($fi.Length)|$($fi.LastWriteTimeUtc.Ticks)")
        }
        $items.Sort([System.StringComparer]::OrdinalIgnoreCase)
        return ($items -join "`n")
    }

    # A stdout summary without a log path still yields FAIL lines from the log beside the exe (FILEDO-0894).
    $snipDir = Join-Path $testRoot 'cmd-snippet'
    New-FileDoDirectory -Path $snipDir
    Set-FileDoText (Join-Path $snipDir 'filedo_commander_selftest.log') "PASS a`r`nFAIL one`r`nFAIL two`r`nFAIL three`r`nFAIL four`r`nselftest: 1 passed, 4 failed`r`n" -NoNewline
    $snip = Resolve-SelftestSummary -Stdout 'selftest: 1 passed, 4 failed' -ExeDir $snipDir -LogName 'filedo_commander_selftest.log' -LogBackup $null
    Assert-True ($snip.matched -and $snip.failed -eq 4 -and $snip.failSnippet -eq 'FAIL one | FAIL two | FAIL three') "Resolve-SelftestSummary takes 3 FAIL lines beside a path-less stdout summary (got '$($snip.failSnippet)')"

    # Resolve-TargetExe prefers beside-script, then dist/bin, then dist/commander fallback.
    $resolveFnText = ($runnerAst.FindAll({ param($n) $n -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq 'Resolve-TargetExe' }, $false))[0].Extent.Text
    $resolveFnScoped = $resolveFnText.Replace('$PSScriptRoot', ("'" + $ltDir.Replace("'", "''") + "'"))
    $besideCmdExe = Join-Path $ltDir 'filedo_commander.exe'
    $distBinCmdExe = Join-Path $root 'dist\bin\filedo_commander.exe'
    $distCmdExe = Join-Path $root 'dist\commander\filedo_commander.exe'
    $expectedCmdExe = $null
    if (Test-FileDoPath -Path $besideCmdExe) {
        $expectedCmdExe = [System.IO.Path]::GetFullPath($besideCmdExe)
    } elseif (Test-FileDoPath -Path $distBinCmdExe) {
        $expectedCmdExe = [System.IO.Path]::GetFullPath($distBinCmdExe)
    } elseif (Test-FileDoPath -Path $distCmdExe) {
        $expectedCmdExe = [System.IO.Path]::GetFullPath($distCmdExe)
    }
    $resolveProbe = & ([scriptblock]::Create("`$script:TargetExeNames = @{ cli='filedo.exe'; win='filedo_win.exe'; commander='filedo_commander.exe' }; $resolveFnScoped; Resolve-TargetExe -TargetName 'commander' -Requested ''"))
    Assert-True ($resolveProbe -eq $expectedCmdExe) "Resolve-TargetExe resolves commander exe in priority order (got $resolveProbe)"

    $fakeRepo = Join-Path $testRoot 'fake-repo'
    $fakeLtDir = Join-Path $fakeRepo 'scripts\loadtest'
    $fakeCmdDir = Join-Path $fakeRepo 'dist\commander'
    New-FileDoDirectory -Path $fakeLtDir
    New-FileDoDirectory -Path $fakeCmdDir
    $fakeCmdExe = Join-Path $fakeCmdDir 'filedo_commander.exe'
    Set-FileDoText $fakeCmdExe 'stub' -NoNewline
    $resolveFnFake = $resolveFnText.Replace('$PSScriptRoot', ("'" + $fakeLtDir.Replace("'", "''") + "'"))
    $resolveFallback = & ([scriptblock]::Create("`$script:TargetExeNames = @{ cli='filedo.exe'; win='filedo_win.exe'; commander='filedo_commander.exe' }; $resolveFnFake; Resolve-TargetExe -TargetName 'commander' -Requested ''"))
    Assert-True ($resolveFallback -eq [System.IO.Path]::GetFullPath($fakeCmdExe)) 'Resolve-TargetExe falls back to dist/commander/filedo_commander.exe when dist/bin absent'

    # Build temporary bad/legacy workloads for validation checks.
    $badV1Wl = Join-Path $testRoot 'bad-v1-workload.json'
    $badV1Obj = Get-FileDoText $workloadPath | ConvertFrom-Json
    $badV1Obj.operations += [pscustomobject]@{ name = 'bad-wipe'; verb = 'wipe'; args = @('{SRC}', 'wipe', '--yes'); bytesSource = 'none' }
    Set-FileDoText $badV1Wl ($badV1Obj | ConvertTo-Json -Depth 10) -NoNewline

    $badV2Wl = Join-Path $testRoot 'bad-v2-target-workload.json'
    $badV2Obj = Get-FileDoText $workloadPath | ConvertFrom-Json
    $badV2Obj.targets.win.operations += [pscustomobject]@{ name = 'bad-win-wipe'; verb = '--selftest'; args = @('wipe'); bytesSource = 'none'; interactive = $false }
    Set-FileDoText $badV2Wl ($badV2Obj | ConvertTo-Json -Depth 10) -NoNewline

    $badCmdWl = Join-Path $testRoot 'bad-v2-commander-workload.json'
    $badCmdObj = Get-FileDoText $workloadPath | ConvertFrom-Json
    $badCmdObj.targets.commander.operations += [pscustomobject]@{ name = 'bad-cmd-wipe'; verb = '--selftest'; args = @('wipe'); bytesSource = 'none'; interactive = $false }
    Set-FileDoText $badCmdWl ($badCmdObj | ConvertTo-Json -Depth 10) -NoNewline

    $emptyCmdWl = Join-Path $testRoot 'empty-commander-workload.json'
    $emptyCmdObj = Get-FileDoText $workloadPath | ConvertFrom-Json
    $emptyCmdObj.targets.commander.operations = @()
    Set-FileDoText $emptyCmdWl ($emptyCmdObj | ConvertTo-Json -Depth 10) -NoNewline

    $badVerWl = Join-Path $testRoot 'bad-schema-workload.json'
    $badVerObj = Get-FileDoText $workloadPath | ConvertFrom-Json
    $badVerObj.schemaVersion = 99
    Set-FileDoText $badVerWl ($badVerObj | ConvertTo-Json -Depth 10) -NoNewline

    $legacyV1Wl = Join-Path $testRoot 'legacy-v1-workload.json'
    $legacyV1Obj = Get-FileDoText $workloadPath | ConvertFrom-Json
    $legacyV1Obj.schemaVersion = 1
    $legacyV1Obj.workloadId = 'non-destructive-synthetic-v1'
    $legacyV1Obj.PSObject.Properties.Remove('targets')
    Set-FileDoText $legacyV1Wl ($legacyV1Obj | ConvertTo-Json -Depth 10) -NoNewline

    $fakeCmdDir = Join-Path $testRoot 'fake-commander'
    $fakeCmdSchemes = Join-Path $fakeCmdDir 'schemes'
    New-FileDoDirectory -Path $fakeCmdSchemes
    $fakeCmdExe = Join-Path $fakeCmdDir 'filedo_commander.exe'
    Set-FileDoText $fakeCmdExe 'stub-commander' -NoNewline
    $fakeSchemePath = Join-Path $fakeCmdSchemes 'test-scheme.json'
    Set-FileDoText $fakeSchemePath '{"name":"test-scheme"}' -NoNewline
    $fakeWinExe = Join-Path $testRoot 'filedo_win.exe'
    Set-FileDoText $fakeWinExe 'stub-win' -NoNewline

    $missingWinExe = Join-Path $testRoot 'missing_filedo_win.exe'
    $missingCmdExe = Join-Path $testRoot 'missing_filedo_commander.exe'

    $run1Out = Join-Path $testRoot 'run1'
    $run1Work = Join-Path ([System.IO.Path]::GetTempPath()) ("FileDO_LT_SelfTest1_" + [guid]::NewGuid().ToString('N').Substring(0, 8))
    $run2Out = Join-Path $testRoot 'run2'
    $run2Work = Join-Path ([System.IO.Path]::GetTempPath()) ("FileDO_LT_SelfTest2_" + [guid]::NewGuid().ToString('N').Substring(0, 8))
    $runV1Out = Join-Path $testRoot 'run-v1'
    $runV1Work = Join-Path ([System.IO.Path]::GetTempPath()) ("FileDO_LT_SelfTestV1_" + [guid]::NewGuid().ToString('N').Substring(0, 8))
    $runWinFailOut = Join-Path $testRoot 'run-win-fail'
    $runWinFailWork = Join-Path ([System.IO.Path]::GetTempPath()) ("FileDO_LT_SelfTestWinFail_" + [guid]::NewGuid().ToString('N').Substring(0, 8))
    $runCmdPassOut = Join-Path $testRoot 'run-cmd-pass'
    $runCmdPassWork = Join-Path ([System.IO.Path]::GetTempPath()) ("FileDO_LT_SelfTestCmdPass_" + [guid]::NewGuid().ToString('N').Substring(0, 8))

    # Synthetic LOCALAPPDATA roots for separate CLI-only and desktop-target isolation checks.
    $cliFakeLocalAppData = Join-Path $testRoot 'fake-localappdata-cli'
    $cliFakeLocalFileDo = Join-Path $cliFakeLocalAppData 'FileDO'
    New-FileDoDirectory -Path $cliFakeLocalFileDo
    Set-FileDoText (Join-Path $cliFakeLocalFileDo 'sentinel.txt') 'KEEP-CLI-SENTINEL' -NoNewline
    $cliLocalBefore = Get-DirTreeSnapshot -RootDir $cliFakeLocalFileDo

    $deskFakeLocalAppData = Join-Path $testRoot 'fake-localappdata-desk'
    $deskFakeLocalFileDo = Join-Path $deskFakeLocalAppData 'FileDO'
    New-FileDoDirectory -Path $deskFakeLocalFileDo
    Set-FileDoText (Join-Path $deskFakeLocalFileDo 'sentinel.txt') 'KEEP-DESK-SENTINEL' -NoNewline
    Set-FileDoText (Join-Path $deskFakeLocalFileDo 'filedo_win_selftest.log') 'KEEP-LOCAL-LOG' -NoNewline
    $deskLocalBefore = Get-DirTreeSnapshot -RootDir $deskFakeLocalFileDo

    $deskIsoEnvDir = Join-Path $testRoot 'desk-iso-env'
    $deskWinStubDir = Join-Path $testRoot 'stub-desk-win'
    $deskCmdStubDir = Join-Path $testRoot 'stub-desk-cmd'
    foreach ($d in @($deskIsoEnvDir, $deskWinStubDir, $deskCmdStubDir)) {
        New-FileDoDirectory -Path $d
    }
    $deskWinEnvFile = Join-Path $deskIsoEnvDir 'win-env.txt'
    $deskCmdCommandsEnvFile = Join-Path $deskIsoEnvDir 'commander-commands-env.txt'
    $deskCmdSelftestEnvFile = Join-Path $deskIsoEnvDir 'commander-selftest-env.txt'
    $deskWinStubCmd = Join-Path $deskWinStubDir 'filedo_win.cmd'
    $deskWinCmdText = @(
        '@echo off'
        "> `"$deskWinEnvFile`" echo FILEDO_STATE_DIR=%FILEDO_STATE_DIR%"
        ">> `"$deskWinEnvFile`" echo FILEDO_STATE_LEGACY=%FILEDO_STATE_LEGACY%"
        ">> `"$deskWinEnvFile`" echo FILEDO_CALL_STATISTICS=%FILEDO_CALL_STATISTICS%"
        ">> `"$deskWinEnvFile`" echo FILEDO_APP_DATA_DIR=%FILEDO_APP_DATA_DIR%"
        ">> `"$deskWinEnvFile`" echo FILEDO_COMMANDER_SETTINGS=%FILEDO_COMMANDER_SETTINGS%"
        ">> `"$deskWinEnvFile`" echo FILEDO_COMMANDER_RUNS=%FILEDO_COMMANDER_RUNS%"
        ">> `"$deskWinEnvFile`" echo FILEDO_FDSEC_REVEAL_ROOT=%FILEDO_FDSEC_REVEAL_ROOT%"
        'if not exist "%FILEDO_APP_DATA_DIR%" mkdir "%FILEDO_APP_DATA_DIR%"'
        '> "%FILEDO_APP_DATA_DIR%\win-session.log" echo session-ok'
        '> "%FILEDO_APP_DATA_DIR%\filedo_win_selftest.log" echo PASS isolated'
        '>> "%FILEDO_APP_DATA_DIR%\filedo_win_selftest.log" echo selftest: 1 passed, 0 failed'
        'echo selftest: 1 passed, 0 failed (%FILEDO_APP_DATA_DIR%\filedo_win_selftest.log)'
        'exit /b 0'
    ) -join "`r`n"
    Set-FileDoText $deskWinStubCmd ($deskWinCmdText + "`r`n") -NoNewline

    $deskCmdStubCmd = Join-Path $deskCmdStubDir 'filedo_commander.cmd'
    $deskCmdCmdText = @(
        '@echo off'
        'if /I "%~1"=="commands" ('
        "  > `"$deskCmdCommandsEnvFile`" echo FILEDO_STATE_DIR=%FILEDO_STATE_DIR%"
        "  >> `"$deskCmdCommandsEnvFile`" echo FILEDO_STATE_LEGACY=%FILEDO_STATE_LEGACY%"
        "  >> `"$deskCmdCommandsEnvFile`" echo FILEDO_CALL_STATISTICS=%FILEDO_CALL_STATISTICS%"
        "  >> `"$deskCmdCommandsEnvFile`" echo FILEDO_APP_DATA_DIR=%FILEDO_APP_DATA_DIR%"
        "  >> `"$deskCmdCommandsEnvFile`" echo FILEDO_COMMANDER_SETTINGS=%FILEDO_COMMANDER_SETTINGS%"
        "  >> `"$deskCmdCommandsEnvFile`" echo FILEDO_COMMANDER_RUNS=%FILEDO_COMMANDER_RUNS%"
        "  >> `"$deskCmdCommandsEnvFile`" echo FILEDO_FDSEC_REVEAL_ROOT=%FILEDO_FDSEC_REVEAL_ROOT%"
        '  echo {"schemaVersion":1,"product":"FileDO Commander","commands":[{"name":"commands"},{"name":"version"}]}'
        '  exit /b 0'
        ')'
        "> `"$deskCmdSelftestEnvFile`" echo FILEDO_STATE_DIR=%FILEDO_STATE_DIR%"
        ">> `"$deskCmdSelftestEnvFile`" echo FILEDO_STATE_LEGACY=%FILEDO_STATE_LEGACY%"
        ">> `"$deskCmdSelftestEnvFile`" echo FILEDO_CALL_STATISTICS=%FILEDO_CALL_STATISTICS%"
        ">> `"$deskCmdSelftestEnvFile`" echo FILEDO_APP_DATA_DIR=%FILEDO_APP_DATA_DIR%"
        ">> `"$deskCmdSelftestEnvFile`" echo FILEDO_COMMANDER_SETTINGS=%FILEDO_COMMANDER_SETTINGS%"
        ">> `"$deskCmdSelftestEnvFile`" echo FILEDO_COMMANDER_RUNS=%FILEDO_COMMANDER_RUNS%"
        ">> `"$deskCmdSelftestEnvFile`" echo FILEDO_FDSEC_REVEAL_ROOT=%FILEDO_FDSEC_REVEAL_ROOT%"
        'if not exist "%FILEDO_COMMANDER_SETTINGS%" mkdir "%FILEDO_COMMANDER_SETTINGS%"'
        'if not exist "%FILEDO_COMMANDER_RUNS%" mkdir "%FILEDO_COMMANDER_RUNS%"'
        'if not exist "%FILEDO_FDSEC_REVEAL_ROOT%" mkdir "%FILEDO_FDSEC_REVEAL_ROOT%"'
        '> "%FILEDO_COMMANDER_SETTINGS%\commander.json" echo {}'
        '> "%FILEDO_COMMANDER_RUNS%\run1.json" echo {}'
        '> "%FILEDO_FDSEC_REVEAL_ROOT%\rev.txt" echo ok'
        '> "%~dp0filedo_commander_selftest.log" echo PASS a'
        '>> "%~dp0filedo_commander_selftest.log" echo PASS b'
        '>> "%~dp0filedo_commander_selftest.log" echo selftest: 2 passed, 0 failed'
        'echo selftest: 2 passed, 0 failed'
        'exit /b 0'
    ) -join "`r`n"
    Set-FileDoText $deskCmdStubCmd ($deskCmdCmdText + "`r`n") -NoNewline

    $runDeskIsoOut = Join-Path $testRoot 'run-desk-iso'
    $runDeskIsoWork = Join-Path ([System.IO.Path]::GetTempPath()) ("FileDO_LT_SelfTestDeskIso_" + [guid]::NewGuid().ToString('N').Substring(0, 8))

    $winFailStubDir = Join-Path $testRoot 'stub-win-fail'
    New-FileDoDirectory -Path $winFailStubDir
    $winFailPreLog = Join-Path $winFailStubDir 'filedo_win_selftest.log'
    Set-FileDoText $winFailPreLog 'ORIGINAL-WIN' -NoNewline
    $winFailStubCmd = Join-Path $winFailStubDir 'filedo_win.cmd'
    $winFailCmdText = @(
        '@echo off'
        '> "%~dp0filedo_win_selftest.log" echo PASS ok'
        '>> "%~dp0filedo_win_selftest.log" echo FAIL row-1 long failure detail 012345678901234567890123456789012345678901234567890123456789'
        '>> "%~dp0filedo_win_selftest.log" echo FAIL row-2 long failure detail 012345678901234567890123456789012345678901234567890123456789'
        '>> "%~dp0filedo_win_selftest.log" echo FAIL row-3 long failure detail 012345678901234567890123456789012345678901234567890123456789'
        '>> "%~dp0filedo_win_selftest.log" echo FAIL row-4 long failure detail 012345678901234567890123456789012345678901234567890123456789'
        '>> "%~dp0filedo_win_selftest.log" echo FAIL row-5 long failure detail 012345678901234567890123456789012345678901234567890123456789'
        '>> "%~dp0filedo_win_selftest.log" echo selftest: 1 passed, 5 failed'
        'echo selftest: 1 passed, 5 failed'
        'exit /b 1'
    ) -join "`r`n"
    Set-FileDoText $winFailStubCmd ($winFailCmdText + "`r`n") -NoNewline

    $cmdPassStubDir = Join-Path $testRoot 'stub-cmd-pass'
    New-FileDoDirectory -Path $cmdPassStubDir
    $cmdPassLog = Join-Path $cmdPassStubDir 'filedo_commander_selftest.log'
    $cmdPassStubCmd = Join-Path $cmdPassStubDir 'filedo_commander.cmd'
    $cmdPassCmdText = @(
        '@echo off'
        'if /I "%~1"=="commands" ('
        '  echo {"schemaVersion":1,"product":"FileDO Commander","commands":[{"name":"commands"},{"name":"version"}]}'
        '  exit /b 0'
        ')'
        '> "%~dp0filedo_commander_selftest.log" echo PASS a'
        '>> "%~dp0filedo_commander_selftest.log" echo PASS b'
        '>> "%~dp0filedo_commander_selftest.log" echo selftest: 2 passed, 0 failed'
        'echo selftest: 2 passed, 0 failed'
        'exit /b 0'
    ) -join "`r`n"
    Set-FileDoText $cmdPassStubCmd ($cmdPassCmdText + "`r`n") -NoNewline

    $zipPath = Join-Path $testRoot 'loadtest-test.zip'
    $zipStubPath = Join-Path $testRoot 'loadtest-stub-mt.zip'

    $allPsScripts = @(Get-FileDoListing -Path $ltDir -Name '*.ps1')

    # Prepare synthetic legacy v1 CLI-only and multi-target summary.json fixtures for compare-runs checks.
    $legacyBaseDir = Join-Path $testRoot 'cmp-legacy-base'
    $legacyCandDir = Join-Path $testRoot 'cmp-legacy-cand'
    $mtBaseDir = Join-Path $testRoot 'cmp-mt-base'
    $mtCandDir = Join-Path $testRoot 'cmp-mt-cand'
    foreach ($d in @($legacyBaseDir, $legacyCandDir, $mtBaseDir, $mtCandDir)) {
        New-FileDoDirectory -Path $d
    }
    $legacyBaseSum = [ordered]@{
        schemaVersion     = 1
        runId             = 'run-v1-base'
        label             = 'v1-base'
        workloadId        = 'non-destructive-synthetic-v1'
        workloadSha256    = 'abc123'
        profile           = 'smoke'
        filedoVersion     = '2612010000'
        actualDurationSec = 10.0
        completedCycles   = 1
        totalOps          = 1
        failedOps         = 0
        failureRatePct    = 0.0
        memoryStats       = [ordered]@{
            peakProcessWorkingSetMB = 40.0
            peakProcessPrivateMB    = 20.0
            stateGrowthMBPerHour    = 0.1
        }
        perOperation      = @(
            [ordered]@{ opName = 'info'; verb = 'info'; count = 1; ok = 1; failed = 0; avgMs = 100.0; p50Ms = 100.0; p95Ms = 100.0; maxMs = 100.0; avgMBps = 0.0 }
        )
    }
    $legacyCandSum = [ordered]@{
        schemaVersion     = 1
        runId             = 'run-v1-cand'
        label             = 'v1-cand'
        workloadId        = 'non-destructive-synthetic-v1'
        workloadSha256    = 'abc123'
        profile           = 'smoke'
        filedoVersion     = '2612020000'
        actualDurationSec = 9.5
        completedCycles   = 1
        totalOps          = 1
        failedOps         = 0
        failureRatePct    = 0.0
        memoryStats       = [ordered]@{
            peakProcessWorkingSetMB = 42.0
            peakProcessPrivateMB    = 21.0
            stateGrowthMBPerHour    = 0.2
        }
        perOperation      = @(
            [ordered]@{ opName = 'info'; verb = 'info'; count = 1; ok = 1; failed = 0; avgMs = 80.0; p50Ms = 80.0; p95Ms = 80.0; maxMs = 80.0; avgMBps = 0.0 }
        )
    }
    Set-FileDoText (Join-Path $legacyBaseDir 'summary.json') ($legacyBaseSum | ConvertTo-Json -Depth 6) -NoNewline
    Set-FileDoText (Join-Path $legacyCandDir 'summary.json') ($legacyCandSum | ConvertTo-Json -Depth 6) -NoNewline

    $mtBaseSum = [ordered]@{
        schemaVersion     = 1
        runId             = 'run-mt-base'
        label             = 'mt-base'
        workloadId        = 'non-destructive-synthetic-v2'
        workloadSha256    = 'def456'
        profile           = 'smoke'
        targets           = @('cli', 'win', 'commander')
        filedoVersion     = '2612210000'
        filedoWinVersion  = '2612210033'
        commanderVersion  = '2612210044'
        actualDurationSec = 30.0
        completedCycles   = 1
        totalOps          = 3
        failedOps         = 0
        skippedOps        = 0
        failureRatePct    = 0.0
        memoryStats       = [ordered]@{
            peakProcessWorkingSetMB = 120.0
            peakProcessPrivateMB    = 80.0
            stateGrowthMBPerHour    = 1.25
        }
        commanderMetrics  = [ordered]@{
            items               = 5000
            commandCount        = 12
            scalePercent        = 100
            startToFirstFrameMs = [ordered]@{ count = 1; p50 = 500.0; p95 = 500.0; max = 500.0 }
            frameMs             = [ordered]@{ count = 1; p50 = 10.0;  p95 = 20.0;  max = 30.0 }
            renderMs            = [ordered]@{ count = 1; p50 = 4.0;   p95 = 8.0;   max = 12.0 }
            pageMs              = [ordered]@{ count = 1; p50 = 15.0;  p95 = 25.0;  max = 35.0 }
            folderReadMs        = [ordered]@{ count = 1; p50 = 40.0;  p95 = 50.0;  max = 60.0 }
            folderShowMs        = [ordered]@{ count = 1; p50 = 80.0;  p95 = 90.0;  max = 100.0 }
        }
        perTarget         = [ordered]@{
            cli       = [ordered]@{ target = 'cli'; version = '2612210000'; totalOps = 1; okOps = 1; failedOps = 0; skippedOps = 0; peakWsMB = 40.0; peakPrivMB = 20.0; maxHandles = 120; totalWallMs = 100.0 }
            win       = [ordered]@{ target = 'win'; version = '2612210033'; totalOps = 1; okOps = 1; failedOps = 0; skippedOps = 0; peakWsMB = 95.0; peakPrivMB = 60.0; maxHandles = 350; totalWallMs = 5000.0 }
            commander = [ordered]@{ target = 'commander'; version = '2612210044'; totalOps = 1; okOps = 1; failedOps = 0; skippedOps = 0; peakWsMB = 120.0; peakPrivMB = 80.0; maxHandles = 420; totalWallMs = 2500.0 }
        }
        perOperation      = @(
            [ordered]@{ target = 'cli'; opName = 'info'; verb = 'info'; count = 1; ok = 1; failed = 0; skipped = 0; avgMs = 100.0; p50Ms = 100.0; p95Ms = 100.0; maxMs = 100.0; avgMBps = 0.0; peakWsMB = 40.0; peakPrivMB = 20.0; maxHandles = 120 },
            [ordered]@{ target = 'win'; opName = 'win-selftest'; verb = '--selftest'; count = 1; ok = 1; failed = 0; skipped = 0; avgMs = 5000.0; p50Ms = 5000.0; p95Ms = 5000.0; maxMs = 5000.0; avgMBps = 0.0; peakWsMB = 95.0; peakPrivMB = 60.0; maxHandles = 350 },
            [ordered]@{ target = 'commander'; opName = 'commander-selftest'; verb = '--selftest'; count = 1; ok = 1; failed = 0; skipped = 0; avgMs = 2500.0; p50Ms = 2500.0; p95Ms = 2500.0; maxMs = 2500.0; avgMBps = 0.0; peakWsMB = 120.0; peakPrivMB = 80.0; maxHandles = 420 }
        )
    }
    $mtCandSum = [ordered]@{
        schemaVersion     = 1
        runId             = 'run-mt-cand'
        label             = 'mt-cand'
        workloadId        = 'non-destructive-synthetic-v2'
        workloadSha256    = 'def456'
        profile           = 'smoke'
        targets           = @('cli', 'win', 'commander')
        filedoVersion     = '2612220000'
        filedoWinVersion  = '2612220033'
        commanderVersion  = '2612220044'
        actualDurationSec = 28.0
        completedCycles   = 1
        totalOps          = 3
        failedOps         = 1
        skippedOps        = 0
        failureRatePct    = 33.333
        memoryStats       = [ordered]@{
            peakProcessWorkingSetMB = 110.0
            peakProcessPrivateMB    = 75.0
            stateGrowthMBPerHour    = 0.75
        }
        commanderMetrics  = [ordered]@{
            items               = 5000
            commandCount        = 12
            scalePercent        = 100
            startToFirstFrameMs = [ordered]@{ count = 1; p50 = 400.0; p95 = 400.0; max = 400.0 }
            frameMs             = [ordered]@{ count = 1; p50 = 10.0;  p95 = 16.0;  max = 24.0 }
            renderMs            = [ordered]@{ count = 1; p50 = 4.0;   p95 = 8.0;   max = 12.0 }
            pageMs              = [ordered]@{ count = 1; p50 = 18.0;  p95 = 30.0;  max = 42.0 }
            folderReadMs        = [ordered]@{ count = 1; p50 = 40.0;  p95 = 50.0;  max = 60.0 }
            folderShowMs        = [ordered]@{ count = 1; p50 = 80.0;  p95 = 90.0;  max = 100.0 }
        }
        perTarget         = [ordered]@{
            cli       = [ordered]@{ target = 'cli'; version = '2612220000'; totalOps = 1; okOps = 1; failedOps = 0; skippedOps = 0; peakWsMB = 38.0; peakPrivMB = 19.0; maxHandles = 115; totalWallMs = 95.0 }
            win       = [ordered]@{ target = 'win'; version = '2612220033'; totalOps = 1; okOps = 0; failedOps = 1; skippedOps = 0; peakWsMB = 100.0; peakPrivMB = 65.0; maxHandles = 380; totalWallMs = 5200.0 }
            commander = [ordered]@{ target = 'commander'; version = '2612220044'; totalOps = 1; okOps = 1; failedOps = 0; skippedOps = 0; peakWsMB = 110.0; peakPrivMB = 75.0; maxHandles = 400; totalWallMs = 2200.0 }
        }
        perOperation      = @(
            [ordered]@{ target = 'cli'; opName = 'info'; verb = 'info'; count = 1; ok = 1; failed = 0; skipped = 0; avgMs = 95.0; p50Ms = 95.0; p95Ms = 95.0; maxMs = 95.0; avgMBps = 0.0; peakWsMB = 38.0; peakPrivMB = 19.0; maxHandles = 115 },
            [ordered]@{ target = 'win'; opName = 'win-selftest'; verb = '--selftest'; count = 1; ok = 0; failed = 1; skipped = 0; avgMs = 5200.0; p50Ms = 5200.0; p95Ms = 5200.0; maxMs = 5200.0; avgMBps = 0.0; peakWsMB = 100.0; peakPrivMB = 65.0; maxHandles = 380 },
            [ordered]@{ target = 'commander'; opName = 'commander-selftest'; verb = '--selftest'; count = 1; ok = 1; failed = 0; skipped = 0; avgMs = 2200.0; p50Ms = 2200.0; p95Ms = 2200.0; maxMs = 2200.0; avgMBps = 0.0; peakWsMB = 110.0; peakPrivMB = 75.0; maxHandles = 400 }
        )
    }
    Set-FileDoText (Join-Path $mtBaseDir 'summary.json') ($mtBaseSum | ConvertTo-Json -Depth 8) -NoNewline
    Set-FileDoText (Join-Path $mtCandDir 'summary.json') ($mtCandSum | ConvertTo-Json -Depth 8) -NoNewline
    $cmpLegacyOut = Join-Path $testRoot 'cmp-legacy'
    $cmpMtOut = Join-Path $testRoot 'cmp-mt'

    # 1. Run independent process checks in parallel (isolated OutDir/WorkDir per task;
    #    place slower smoke runs first so they start immediately in wave 1).
    $tasks = @(
        @{ kind = 'expect'; expected = 0; label = 'smoke run 1 (cli) exited 0'; script = $runner; args = @('-Targets', 'cli', '-Profile', 'smoke', '-MaxCycles', '1', '-Label', 'baseline', '-Exe', $Exe, '-WorkDir', $run1Work, '-OutDir', $run1Out); env = @{ LOCALAPPDATA = $cliFakeLocalAppData; FILEDO_CLI_DISABLE = '1' } }
        @{ kind = 'expect'; expected = 0; label = 'desktop-target env isolation run (win,commander) exited 0'; script = $runner; args = @('-Targets', 'win,commander', '-WinExe', $deskWinStubCmd, '-CommanderExe', $deskCmdStubCmd, '-Profile', 'smoke', '-MaxCycles', '1', '-WorkDir', $runDeskIsoWork, '-OutDir', $runDeskIsoOut); env = @{ LOCALAPPDATA = $deskFakeLocalAppData; FILEDO_CLI_DISABLE = '1' } }
        @{ kind = 'expect'; expected = 0; label = 'smoke run 2 (cli) exited 0'; script = $runner; args = @('-Targets', 'cli', '-Profile', 'smoke', '-MaxCycles', '1', '-Label', 'candidate', '-Exe', $Exe, '-WorkDir', $run2Work, '-OutDir', $run2Out) }
        @{ kind = 'expect'; expected = 0; label = 'legacy v1 workload smoke run exited 0'; script = $runner; args = @('-WorkloadFile', $legacyV1Wl, '-Targets', 'cli', '-Profile', 'smoke', '-MaxCycles', '1', '-Exe', $Exe, '-WorkDir', $runV1Work, '-OutDir', $runV1Out) }
        @{ kind = 'expect'; expected = 1; label = 'failing win-selftest stub run exited 1'; script = $runner; args = @('-Targets', 'win', '-WinExe', $winFailStubCmd, '-Profile', 'smoke', '-MaxCycles', '1', '-WorkDir', $runWinFailWork, '-OutDir', $runWinFailOut) }
        @{ kind = 'expect'; expected = 0; label = 'passing commander-selftest stub run exited 0'; script = $runner; args = @('-Targets', 'commander', '-CommanderExe', $cmdPassStubCmd, '-Profile', 'smoke', '-MaxCycles', '1', '-WorkDir', $runCmdPassWork, '-OutDir', $runCmdPassOut) }
        @{ kind = 'ps5'; label = "PS 5.1 syntax parse clean ($($allPsScripts.Count) scripts)"; files = $allPsScripts }
        @{ kind = 'expect'; expected = 0; label = 'build-loadtest-zip -SkipExe exited 0'; script = $packager; args = @('-SkipExe', '-OutZip', $zipPath) }
        @{ kind = 'expect'; expected = 0; label = 'build-loadtest-zip stub win+commander+schemes exited 0'; script = $packager; args = @('-Targets', 'win,commander', '-WinExe', $fakeWinExe, '-CommanderExe', $fakeCmdExe, '-OutZip', $zipStubPath) }
        @{ kind = 'expect'; expected = 2; label = 'build-loadtest-zip refuses unknown target (exit 2)'; script = $packager; args = @('-Targets', 'bogus', '-OutZip', (Join-Path $testRoot 'bad-zip.zip')) }
        @{ kind = 'expect'; expected = 2; label = 'build-loadtest-zip refuses missing -CommanderExe (exit 2)'; script = $packager; args = @('-Targets', 'commander', '-CommanderExe', $missingCmdExe, '-OutZip', (Join-Path $testRoot 'miss-cmd-zip.zip')) }
        @{ kind = 'expect'; expected = 0; label = 'compare-runs legacy v1 exited 0'; script = $comparer; args = @($legacyBaseDir, $legacyCandDir, '-OutDir', $cmpLegacyOut) }
        @{ kind = 'expect'; expected = 0; label = 'compare-runs multi-target exited 0'; script = $comparer; args = @($mtBaseDir, $mtCandDir, '-OutDir', $cmpMtOut) }
        @{ kind = 'expect'; expected = 2; label = "refuses unsafe target 'drive-root' (exit 2)"; script = $runner; args = @('-WorkDir', 'C:\', '-Targets', 'cli', '-Profile', 'smoke', '-MaxCycles', '1', '-Exe', $Exe) }
        @{ kind = 'expect'; expected = 2; label = "refuses unsafe target 'system-dir' (exit 2)"; script = $runner; args = @('-WorkDir', $env:SystemRoot, '-Targets', 'cli', '-Profile', 'smoke', '-MaxCycles', '1', '-Exe', $Exe) }
        @{ kind = 'expect'; expected = 2; label = "refuses unsafe target 'unc-share' (exit 2)"; script = $runner; args = @('-WorkDir', '\\server\share\filedo', '-Targets', 'cli', '-Profile', 'smoke', '-MaxCycles', '1', '-Exe', $Exe) }
        @{ kind = 'expect'; expected = 2; label = "refuses unsafe target 'non-temp-without-optin' (exit 2)"; script = $runner; args = @('-WorkDir', (Join-Path $testRoot 'outside'), '-Targets', 'cli', '-Profile', 'smoke', '-MaxCycles', '1', '-Exe', $Exe) }
        @{ kind = 'expect'; expected = 2; label = 'refuses destructive CLI workload verb (exit 2)'; script = $runner; args = @('-WorkloadFile', $badV1Wl, '-Targets', 'cli', '-Profile', 'smoke', '-MaxCycles', '1', '-Exe', $Exe, '-OutDir', (Join-Path $testRoot 'bad-v1-out')) }
        @{ kind = 'expect'; expected = 2; label = 'refuses forbidden token in v2 win target (exit 2)'; script = $runner; args = @('-WorkloadFile', $badV2Wl, '-Targets', 'cli', '-Profile', 'smoke', '-MaxCycles', '1', '-Exe', $Exe, '-OutDir', (Join-Path $testRoot 'bad-v2-out')) }
        @{ kind = 'expect'; expected = 2; label = 'refuses forbidden token in v2 commander target (exit 2)'; script = $runner; args = @('-WorkloadFile', $badCmdWl, '-Targets', 'cli', '-Profile', 'smoke', '-MaxCycles', '1', '-Exe', $Exe, '-OutDir', (Join-Path $testRoot 'bad-cmd-out')) }
        @{ kind = 'expect'; expected = 2; label = 'refuses unsupported schemaVersion 99 (exit 2)'; script = $runner; args = @('-WorkloadFile', $badVerWl, '-Targets', 'cli', '-Profile', 'smoke', '-MaxCycles', '1', '-Exe', $Exe, '-OutDir', (Join-Path $testRoot 'bad-ver-out')) }
        @{ kind = 'expect'; expected = 2; label = "refuses unknown target 'bogus' (exit 2)"; script = $runner; args = @('-Targets', 'bogus', '-Profile', 'smoke', '-MaxCycles', '1', '-Exe', $Exe, '-OutDir', (Join-Path $testRoot 'bad-tgt-out')) }
        @{ kind = 'expect'; expected = 2; label = 'refuses missing explicit -WinExe (exit 2)'; script = $runner; args = @('-Targets', 'win', '-WinExe', $missingWinExe, '-Profile', 'smoke', '-MaxCycles', '1', '-OutDir', (Join-Path $testRoot 'miss-win-out')) }
        @{ kind = 'expect'; expected = 2; label = 'refuses missing explicit -CommanderExe (exit 2)'; script = $runner; args = @('-Targets', 'commander', '-CommanderExe', $missingCmdExe, '-Profile', 'smoke', '-MaxCycles', '1', '-OutDir', (Join-Path $testRoot 'miss-cmd-out')) }
        @{ kind = 'expect'; expected = 2; label = 'refuses explicit commander target with no ops (exit 2)'; script = $runner; args = @('-WorkloadFile', $emptyCmdWl, '-Targets', 'commander', '-CommanderExe', $fakeCmdExe, '-Profile', 'smoke', '-MaxCycles', '1', '-OutDir', (Join-Path $testRoot 'empty-cmd-out')) }
    )

    $results = @($tasks | ForEach-Object -ThrottleLimit 12 -Parallel {
        $t = $_
        if ($t.kind -eq 'expect') {
            if ($t.ContainsKey('env') -and $null -ne $t.env) {
                $psi = [System.Diagnostics.ProcessStartInfo]::new((Get-Process -Id $PID).Path)
                $psi.UseShellExecute = $false
                $psi.CreateNoWindow = $true
                $psi.RedirectStandardOutput = $true
                $psi.RedirectStandardError = $true
                $psi.ArgumentList.Add('-NoProfile')
                $psi.ArgumentList.Add('-File')
                $psi.ArgumentList.Add([string]$t.script)
                foreach ($a in @($t.args)) {
                    $psi.ArgumentList.Add([string]$a)
                }
                foreach ($ek in $t.env.Keys) {
                    $psi.EnvironmentVariables[[string]$ek] = [string]$t.env[$ek]
                }
                $proc = [System.Diagnostics.Process]::Start($psi)
                try {
                    $outTask = $proc.StandardOutput.ReadToEndAsync()
                    $errTask = $proc.StandardError.ReadToEndAsync()
                    $proc.WaitForExit()
                    $null = $outTask.GetAwaiter().GetResult()
                    $null = $errTask.GetAwaiter().GetResult()
                    $exitCode = $proc.ExitCode
                } finally {
                    $proc.Dispose()
                }
            } else {
                $null = & pwsh -NoProfile -File $t.script @($t.args) 2>&1
                $exitCode = $LASTEXITCODE
            }
            [pscustomobject]@{
                label    = $t.label
                ok       = ($exitCode -eq $t.expected)
                detail   = "got $exitCode"
            }
        } elseif ($t.kind -eq 'ps5') {
            if (-not (Get-Command powershell.exe -ErrorAction SilentlyContinue)) {
                [pscustomobject]@{
                    label  = $t.label
                    ok     = $true
                    detail = 'powershell.exe absent'
                }
            } else {
                $quoted = ($t.files | ForEach-Object { "'" + $_.Replace("'", "''") + "'" }) -join ', '
                $ps5Cmd = "`$errs = @(); foreach (`$f in @($quoted)) { `$tok = `$null; `$pe = `$null; [void][System.Management.Automation.Language.Parser]::ParseFile(`$f, [ref]`$tok, [ref]`$pe); if (`$pe -and `$pe.Count -gt 0) { `$errs += (`"`${f}: `$(`$pe[0].Message)`") } }; if (`$errs.Count -gt 0) { `$errs -join '; '; exit 1 } else { 'OK' }"
                $ps5Out = (& powershell.exe -NoProfile -Command $ps5Cmd 2>&1 | Out-String).Trim()
                [pscustomobject]@{
                    label  = $t.label
                    ok     = ($LASTEXITCODE -eq 0)
                    detail = $ps5Out
                }
            }
        }
    })

    foreach ($r in $results) {
        Assert-True $r.ok "$($r.label) ($($r.detail))"
    }

    # 2. Verify smoke run 1 artifacts and per-target fields.
    foreach ($artifact in @('run-meta.json', 'events.jsonl', 'memory.csv', 'summary.json', 'report.txt')) {
        Assert-True (Test-Path -LiteralPath (Join-Path $run1Out $artifact)) "run 1 produced $artifact"
    }
    Assert-True (-not (Test-Path -LiteralPath $run1Work)) 'run 1 cleaned up owned WorkDir by default'
    $cliLocalAfter = Get-DirTreeSnapshot -RootDir $cliFakeLocalFileDo
    Assert-True ($cliLocalAfter -ceq $cliLocalBefore) 'CLI-only smoke run left synthetic %LOCALAPPDATA%\FileDO untouched'
    $meta1 = Get-FileDoText (Join-Path $run1Out 'run-meta.json') | ConvertFrom-Json
    $expectedRun1State = [System.IO.Path]::GetFullPath((Join-Path $run1Work 'filedo_state'))
    $expectedRun1AppData = [System.IO.Path]::GetFullPath((Join-Path $run1Work 'appdata'))
    Assert-True (([System.IO.Path]::GetFullPath([string]$meta1.stateDir)).Equals($expectedRun1State, [System.StringComparison]::OrdinalIgnoreCase) -and ([System.IO.Path]::GetFullPath([string]$meta1.appDataDir)).Equals($expectedRun1AppData, [System.StringComparison]::OrdinalIgnoreCase)) 'run 1 run-meta.json records isolated stateDir and appDataDir'

    # 2z. Verify desktop-target (win,commander) env isolation leaves synthetic %LOCALAPPDATA%\FileDO untouched.
    $deskLocalAfter = Get-DirTreeSnapshot -RootDir $deskFakeLocalFileDo
    $deskLocalLogKept = (Get-FileDoText (Join-Path $deskFakeLocalFileDo 'filedo_win_selftest.log')) -ceq 'KEEP-LOCAL-LOG'
    Assert-True (($deskLocalAfter -ceq $deskLocalBefore) -and $deskLocalLogKept) 'desktop-target (win,commander) run left synthetic %LOCALAPPDATA%\FileDO untouched'
    $metaDesk = Get-FileDoText (Join-Path $runDeskIsoOut 'run-meta.json') | ConvertFrom-Json
    $sumDesk = Get-FileDoText (Join-Path $runDeskIsoOut 'summary.json') | ConvertFrom-Json
    $expectedDeskState = [System.IO.Path]::GetFullPath((Join-Path $runDeskIsoWork 'filedo_state'))
    $expectedDeskAppData = [System.IO.Path]::GetFullPath((Join-Path $runDeskIsoWork 'appdata'))
    $expectedDeskCmdDir = Join-Path $expectedDeskAppData 'Commander'
    $expectedDeskEnv = [ordered]@{
        FILEDO_STATE_DIR          = $expectedDeskState
        FILEDO_STATE_LEGACY       = '0'
        FILEDO_CALL_STATISTICS    = '0'
        FILEDO_APP_DATA_DIR       = $expectedDeskAppData
        FILEDO_COMMANDER_SETTINGS = (Join-Path $expectedDeskCmdDir 'settings')
        FILEDO_COMMANDER_RUNS     = (Join-Path $expectedDeskCmdDir 'runs')
        FILEDO_FDSEC_REVEAL_ROOT  = (Join-Path $expectedDeskAppData 'reveal')
    }
    Assert-True (([System.IO.Path]::GetFullPath([string]$metaDesk.stateDir)).Equals($expectedDeskState, [System.StringComparison]::OrdinalIgnoreCase) -and ([System.IO.Path]::GetFullPath([string]$metaDesk.appDataDir)).Equals($expectedDeskAppData, [System.StringComparison]::OrdinalIgnoreCase)) 'desktop-target run-meta.json records isolated stateDir and appDataDir'
    Assert-True ($sumDesk.verdict -eq 'PASS' -and $sumDesk.failedOps -eq 0 -and $sumDesk.perTarget.win.okOps -eq 1 -and $sumDesk.perTarget.commander.okOps -eq 2) "desktop-target summary PASS (win=1, commander=2; got verdict=$($sumDesk.verdict), failed=$($sumDesk.failedOps))"
    foreach ($envPair in @(
        @{ name = 'win-selftest'; file = $deskWinEnvFile },
        @{ name = 'commander-commands'; file = $deskCmdCommandsEnvFile },
        @{ name = 'commander-selftest'; file = $deskCmdSelftestEnvFile }
    )) {
        $parsedEnv = @{}
        if (Test-Path -LiteralPath $envPair.file) {
            foreach ($line in ((Get-FileDoText $envPair.file) -split "`r?`n")) {
                $idx = $line.IndexOf('=')
                if ($idx -gt 0) {
                    $parsedEnv[$line.Substring(0, $idx).Trim()] = $line.Substring($idx + 1).Trim()
                }
            }
        }
        $envMismatch = New-Object System.Collections.Generic.List[string]
        foreach ($ek in $expectedDeskEnv.Keys) {
            $actualVal = if ($parsedEnv.ContainsKey($ek)) { [string]$parsedEnv[$ek] } else { '<MISSING>' }
            if (-not $actualVal.Equals([string]$expectedDeskEnv[$ek], [System.StringComparison]::OrdinalIgnoreCase)) {
                $envMismatch.Add("$ek expected='$($expectedDeskEnv[$ek])' got='$actualVal'")
            }
        }
        Assert-True ($envMismatch.Count -eq 0) "desktop-target $($envPair.name) received all 7 isolated env vars ($($envMismatch -join '; '))"
    }
    Assert-True (-not (Test-Path -LiteralPath $runDeskIsoWork)) 'desktop-target run cleaned up owned WorkDir including appdata'
    $sum1 = Get-FileDoText (Join-Path $run1Out 'summary.json') | ConvertFrom-Json
    Assert-True ($sum1.schemaVersion -eq 1 -and $sum1.verdict -eq 'PASS' -and $sum1.failedOps -eq 0 -and $sum1.totalOps -eq 13) "run 1 summary PASS with 13/13 ops (got verdict=$($sum1.verdict), total=$($sum1.totalOps), failed=$($sum1.failedOps))"
    Assert-True ((@($sum1.targets) -contains 'cli') -and $null -ne $sum1.perTarget.cli -and $sum1.perTarget.cli.totalOps -eq 13) 'run 1 summary includes perTarget.cli with 13 ops'
    Assert-True ((@($sum1.perOperation | Where-Object { $_.target -eq 'cli' })).Count -eq 13) 'run 1 perOperation rows carry target=cli'
    $memHeader = ((Get-FileDoText (Join-Path $run1Out 'memory.csv')) -split "`n")[0].Trim()
    Assert-True ($memHeader.EndsWith(',target,opName')) "memory.csv header ends with ,target,opName (got $memHeader)"
    $evLines = @((Get-FileDoText (Join-Path $run1Out 'events.jsonl')) -split "`r?`n" | Where-Object { $_.Trim().Length -gt 0 })
    $evFirst = $evLines[0] | ConvertFrom-Json
    Assert-True ($evLines.Count -eq 13 -and $evFirst.target -eq 'cli' -and $evFirst.skipped -eq $false) 'events.jsonl records 13 cli events with target and skipped fields'
    $rep1 = Get-FileDoText (Join-Path $run1Out 'report.txt')
    Assert-True (($rep1 -match 'Targets\s+: cli') -and ($rep1 -match 'Per-target summary')) 'report.txt includes Targets line and Per-target summary section'
    Assert-True (-not (Test-Path -LiteralPath $runV1Work)) 'legacy v1 run cleaned up owned WorkDir'

    # 2a. Verify end-to-end failing win-selftest log preservation and passing commander-selftest silence.
    $winFailRelLog = 'selftest-logs\cycle1-step1-win-selftest.log'
    $winFailSavedPath = Join-Path $runWinFailOut $winFailRelLog
    $winFailSavedText = if (Test-Path -LiteralPath $winFailSavedPath) { Get-FileDoText $winFailSavedPath } else { '' }
    $winFailEv = ((Get-FileDoText (Join-Path $runWinFailOut 'events.jsonl')) -split "`r?`n" | Where-Object { $_.Trim().Length -gt 0 } | Select-Object -First 1) | ConvertFrom-Json
    $winFailRep = Get-FileDoText (Join-Path $runWinFailOut 'report.txt')
    $winFailEvLogProp = if ($null -ne $winFailEv.details) { $winFailEv.details.PSObject.Properties['selftestLog'] } else { $null }
    Assert-True ($winFailSavedText.Contains('FAIL row-4') -and $winFailSavedText.Contains('FAIL row-5')) 'failing win-selftest run preserved full log including FAIL row-4 and row-5'
    Assert-True ($null -ne $winFailEvLogProp -and $winFailEvLogProp.Value -eq $winFailRelLog -and $winFailEv.details.selftestFailed -eq 5) "failing win-selftest event records details.selftestLog=$winFailRelLog and selftestFailed=5"
    Assert-True (($winFailRep -match 'Preserved failing selftest logs') -and $winFailRep.Contains($winFailRelLog)) 'failing win-selftest report.txt lists preserved log path'
    Assert-True (((Get-FileDoText $winFailPreLog) -ceq 'ORIGINAL-WIN') -and (-not (Test-Path -LiteralPath $runWinFailWork))) 'failing win-selftest run restored pre-existing exe log and cleaned WorkDir'

    $cmdPassEvLines = @((Get-FileDoText (Join-Path $runCmdPassOut 'events.jsonl')) -split "`r?`n" | Where-Object { $_.Trim().Length -gt 0 } | ForEach-Object { $_ | ConvertFrom-Json })
    $cmdPassSelfEv = @($cmdPassEvLines | Where-Object { $_.opName -eq 'commander-selftest' })[0]
    $cmdPassRep = Get-FileDoText (Join-Path $runCmdPassOut 'report.txt')
    Assert-True (-not (Test-Path -LiteralPath (Join-Path $runCmdPassOut 'selftest-logs'))) 'passing commander-selftest run does not create selftest-logs folder'
    Assert-True ($cmdPassSelfEv.ok -eq $true -and $null -eq $cmdPassSelfEv.details.PSObject.Properties['selftestLog']) 'passing commander-selftest event has ok=true and no details.selftestLog'
    Assert-True ($cmdPassRep -notmatch 'Preserved failing selftest logs') 'passing commander-selftest report.txt omits preserved log section'
    Assert-True ((-not (Test-Path -LiteralPath $cmdPassLog)) -and (-not (Test-Path -LiteralPath $runCmdPassWork))) 'passing commander-selftest run cleaned exe log and WorkDir'

    Assert-True (Test-Path -LiteralPath $zipPath) 'build-loadtest-zip -SkipExe created ZIP'
    Assert-True (Test-Path -LiteralPath $zipStubPath) 'build-loadtest-zip multi-target stub created ZIP'

    # 2b. Verify ZIP entries and manifest.json schema v2 for both -SkipExe and stub multi-target ZIPs.
    & {
        $listed = @(Get-FileDoZipEntry -Path $zipPath)
        $skipNames = @($listed | ForEach-Object { $_.Name })
        $hasAllHarness = $true
        foreach ($req in @('run-loadtest.ps1', 'compare-runs.ps1', 'workload.json', 'START.cmd', 'COMPARE.cmd', 'README.txt', 'manifest.json')) {
            if ($skipNames -notcontains $req) { $hasAllHarness = $false }
        }
        $hasNoExe = (@($skipNames | Where-Object { $_ -like '*.exe' })).Count -eq 0
        $mSkip = Get-FileDoZipEntryText -Path $zipPath -Entry 'manifest.json' -Listed $listed | ConvertFrom-Json
        $allSha64 = (@($mSkip.files | Where-Object { ([string]$_.sha256) -notmatch '^[0-9a-f]{64}$' })).Count -eq 0
        Assert-True ($hasAllHarness -and $hasNoExe) 'SkipExe ZIP contains all harness files, manifest.json, and no exes'
        Assert-True ($mSkip.schemaVersion -eq 2 -and $mSkip.includesExe -eq $false -and (@($mSkip.bundledTargets)).Count -eq 0 -and $mSkip.workloadSchemaVersion -eq 2 -and $allSha64) 'SkipExe manifest v2 records includesExe=false, empty bundledTargets, and 64-hex SHA-256 hashes'
    }

    & {
        $listed = @(Get-FileDoZipEntry -Path $zipStubPath)
        $stubNames = @($listed | ForEach-Object { $_.Name })
        $mStub = Get-FileDoZipEntryText -Path $zipStubPath -Entry 'manifest.json' -Listed $listed | ConvertFrom-Json
        Assert-True (($stubNames -contains 'filedo_win.exe') -and ($stubNames -contains 'filedo_commander.exe') -and ($stubNames -contains 'schemes/test-scheme.json') -and ($stubNames -notcontains 'filedo.exe')) 'multi-target stub ZIP bundles win, commander, and schemes/test-scheme.json with forward slash'
        Assert-True ($mStub.includesExe -eq $true -and ((@($mStub.bundledTargets) -join ',') -eq 'win,commander') -and $mStub.targets.win.included -eq $true -and $mStub.targets.commander.included -eq $true -and $mStub.targets.commander.schemesCount -eq 1 -and $mStub.targets.cli.included -eq $false) 'multi-target stub manifest v2 records per-target metadata and schemesCount=1'
    }

    # 3. Verify compare-runs against real CLI smoke runs, legacy v1 runs, and multi-target runs.
    $cmpOut = Join-Path $testRoot 'cmp'
    $null = & pwsh -NoProfile -File $comparer $run1Out $run2Out -OutDir $cmpOut 2>&1
    Assert-True ($LASTEXITCODE -eq 0) "compare-runs exited 0 (got $LASTEXITCODE)"
    $cmpJson = Get-FileDoText (Join-Path $cmpOut 'compare.json') | ConvertFrom-Json
    Assert-True ($cmpJson.comparable -eq $true -and (@($cmpJson.operations)).Count -eq 13) 'compare.json comparable=true with 13 operations'
    Assert-True (Test-Path -LiteralPath (Join-Path $cmpOut 'compare-report.txt')) 'compare-report.txt created'

    $cmpLegacyJson = Get-FileDoText (Join-Path $cmpLegacyOut 'compare.json') | ConvertFrom-Json
    Assert-True ($cmpLegacyJson.comparable -eq $true -and ((@($cmpLegacyJson.baseline.targets) -join ',') -eq 'cli') -and $cmpLegacyJson.targets.cli.comparable -eq $true -and $cmpLegacyJson.operations[0].status -eq 'FASTER' -and $null -eq $cmpLegacyJson.commanderDelta) 'compare-runs handles legacy v1 CLI-only runs with comparable=true and zero warnings'
    Assert-True (Test-Path -LiteralPath (Join-Path $cmpLegacyOut 'compare-report.txt')) 'legacy v1 compare-report.txt created'

    $cmpMtJson = Get-FileDoText (Join-Path $cmpMtOut 'compare.json') | ConvertFrom-Json
    $cmpMtRep = Get-FileDoText (Join-Path $cmpMtOut 'compare-report.txt')
    $cmStartRow = @($cmpMtJson.commanderDelta.series | Where-Object { $_.metric -eq 'startToFirstFrameMs' })[0]
    $cmFrameRow = @($cmpMtJson.commanderDelta.series | Where-Object { $_.metric -eq 'frameMs' })[0]
    $cmPageRow = @($cmpMtJson.commanderDelta.series | Where-Object { $_.metric -eq 'pageMs' })[0]
    Assert-True ($cmpMtJson.comparable -eq $true -and $cmpMtJson.targets.cli.status -eq 'COMPARED' -and $cmpMtJson.targets.win.status -eq 'REGRESSED_ERRORS' -and $cmpMtJson.targets.commander.status -eq 'COMPARED') 'multi-target compare.json compares cli, win, and commander statuses'
    Assert-True ($cmpMtJson.memoryDelta.maxHandlesDelta -eq -20 -and $cmpMtJson.memoryDelta.stateGrowthDeltaHr -eq -0.5) 'multi-target compare.json computes handle and state-growth deltas'
    Assert-True ($cmStartRow.status -eq 'FASTER' -and $cmFrameRow.status -eq 'FASTER' -and $cmPageRow.status -eq 'SLOWER') 'multi-target compare.json computes Commander startup/frame/page deltas'
    Assert-True (($cmpMtRep -match 'Per-target comparison') -and ($cmpMtRep -match 'Commander benchmark comparison') -and ($cmpMtRep -match 'Peak process handles')) 'multi-target compare-report.txt includes per-target, handle, and Commander sections'
} finally {
    if (Test-FileDoPath -Path $testRoot) {
        Remove-FileDoItem -Path $testRoot -Permanent -IgnoreErrors
    }
}

if ($failures.Count -gt 0) {
    Write-Host "test-loadtest: FAIL ($($failures.Count) failures)" -ForegroundColor Red
    exit 1
}
Write-Host "test-loadtest: PASS" -ForegroundColor Green
exit 0
